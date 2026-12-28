// Package retrieval implements stage 06 as an HTTP service:
// tenant-filtered hybrid search (dense + sparse, RRF fusion), cross-encoder
// rerank, provenance attachment, and a ranked evidence set.
package retrieval

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/internal/httputil"
	"ragplatform/internal/telemetry"
	"ragplatform/internal/tenancy"
	"ragplatform/serving/internal/clients"
	"ragplatform/serving/internal/index"
	"ragplatform/serving/internal/rerank"
)

type Service struct {
	Store   index.Store
	ML      *clients.MLClient
	Metrics *telemetry.Metrics
}

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/index/meta", s.handleMeta)
	mux.HandleFunc("POST /v1/retrieve", s.handleRetrieve)
}

func (s *Service) handleMeta(w http.ResponseWriter, r *http.Request) {
	meta, err := s.Store.Meta(r.Context())
	if err != nil {
		log.Printf("index meta failed: %v", err)
		httputil.WriteError(w, http.StatusBadGateway, "index metadata unavailable")
		return
	}
	if meta.IndexGen <= 0 {
		meta.IndexGen = 1
	}
	httputil.WriteJSON(w, http.StatusOK, meta)
}

func (s *Service) handleRetrieve(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var request contracts.RetrieveRequest
	if err := httputil.DecodeJSON(r, &request); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tenantID, err := tenancy.Validate(request.Plan.TenantID)
	if err != nil {
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if strings.TrimSpace(request.Plan.OriginalQuery) == "" {
		httputil.WriteError(w, http.StatusUnprocessableEntity, "plan.original_query is required")
		return
	}
	request.Plan.TenantID = tenantID

	evidence, err := s.Retrieve(r.Context(), request.Plan)
	if err != nil {
		log.Printf("retrieve failed query_id=%s tenant=%s: %v", request.Plan.QueryID, tenantID, err)
		s.Metrics.Inc("rag_retrieve_errors_total")
		httputil.WriteError(w, http.StatusBadGateway, "retrieval dependency failed")
		return
	}
	s.Metrics.Inc("rag_retrieve_requests_total")
	s.Metrics.ObserveMs("rag_retrieve_duration", elapsedMs(start))
	httputil.WriteJSON(w, http.StatusOK, evidence)
}

// Retrieve executes the full stage-06 path for one plan.
func (s *Service) Retrieve(ctx context.Context, plan contracts.QueryExecutionPlan) (contracts.RankedEvidenceSet, error) {
	queryText := plan.OriginalQuery
	embeddings, err := s.ML.Embed(ctx, plan.TenantID, []string{queryText})
	if err != nil {
		return contracts.RankedEvidenceSet{}, fmt.Errorf("embed query: %w", err)
	}
	sparseVectors, err := s.ML.Sparse(ctx, []string{queryText})
	if err != nil {
		return contracts.RankedEvidenceSet{}, fmt.Errorf("sparse query: %w", err)
	}
	dense := embeddings[0]
	sparse := sparseVectors[0]

	searchRequest := index.SearchRequest{
		TenantID:      plan.TenantID,
		IndexGen:      plan.IndexGen,
		DenseVector:   dense,
		SparseIndices: sparse.Indices,
		SparseValues:  sparse.Values,
		TopK:          plan.TopK,
		DenseWeight:   plan.DenseWeight,
		SparseWeight:  plan.SparseWeight,
	}
	scored, err := s.Store.Search(ctx, searchRequest)
	if err != nil {
		return contracts.RankedEvidenceSet{}, fmt.Errorf("index search: %w", err)
	}

	items := make([]rerank.Scorable, 0, len(scored))
	for _, hit := range scored {
		chunk := hit.Chunk
		modality := chunk.Modality
		if modality == "" {
			modality = "prose"
		}
		candidate := contracts.Candidate{
			ChunkID:            chunk.ChunkID,
			ParentID:           chunk.ParentID,
			TenantID:           chunk.TenantID,
			DocumentID:         chunk.DocumentID,
			DocumentVersion:    chunk.DocumentVersion,
			IndexGen:           chunk.IndexGen,
			DenseRank:          hit.DenseRank,
			SparseRank:         hit.SparseRank,
			RRFScore:           hit.RRFScore,
			Modality:           modality,
			ChildText:          chunk.PayloadText,
			ParentText:         hit.Parent.Text,
			PageAnchors:        nonNilInts(chunk.PageAnchors),
			BBoxes:             nonNilBBoxes(chunk.BBoxes),
			ChannelAttribution: nonNilStrings(hit.ChannelAttribution),
		}
		rerankText := chunk.IndexText
		if strings.TrimSpace(rerankText) == "" {
			rerankText = chunk.PayloadText
		}
		items = append(items, rerank.Scorable{
			ID:        chunk.ChunkID,
			Text:      rerankText,
			RRFScore:  hit.RRFScore,
			Candidate: candidate,
		})
	}

	limit := plan.TopK
	if limit <= 0 {
		limit = 20
	}
	ranked := rerank.Apply(ctx, s.ML, queryText, items, limit, func(format string, args ...any) {
		log.Printf("retrieval query_id=%s: "+format, append([]any{plan.QueryID}, args...)...)
	})

	candidates := make([]contracts.Candidate, 0, len(ranked))
	for _, item := range ranked {
		candidates = append(candidates, item.Candidate)
	}
	evidence := contracts.RankedEvidenceSet{
		QueryID:           plan.QueryID,
		TenantID:          plan.TenantID,
		Candidates:        candidates,
		ScoreDistribution: map[string]float64{},
	}
	if len(candidates) > 0 {
		top := candidates[0].RerankerScore
		lowest := top
		sum := 0.0
		for _, candidate := range candidates {
			score := candidate.RerankerScore
			if score > top {
				top = score
			}
			if score < lowest {
				lowest = score
			}
			sum += score
		}
		top = candidates[0].RerankerScore
		evidence.TopScore = top
		evidence.ScoreDistribution["max"] = top
		evidence.ScoreDistribution["min"] = lowest
		evidence.ScoreDistribution["mean"] = math.Round((sum/float64(len(candidates)))*1e6) / 1e6
	}
	return evidence, nil
}

func elapsedMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}

func nonNilInts(values []int) []int {
	if values == nil {
		return []int{}
	}
	return values
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func nonNilBBoxes(values []contracts.BBox) []contracts.BBox {
	if values == nil {
		return []contracts.BBox{}
	}
	return values
}
