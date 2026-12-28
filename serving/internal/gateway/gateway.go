// Package gateway implements the serving entrypoint: tenancy validation,
// stage-05 planning and caching, and orchestration of retrieval + generation
// with trace publication to the control plane.
package gateway

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/internal/httputil"
	"ragplatform/internal/ids"
	"ragplatform/internal/query"
	"ragplatform/internal/telemetry"
	"ragplatform/internal/tenancy"
	"ragplatform/internal/versions"
	"ragplatform/serving/internal/cache"
	"ragplatform/serving/internal/router"
)

type Handler struct {
	Retrieval       *httputil.JSONClient
	Orchestrator    *httputil.JSONClient
	Control         *httputil.JSONClient
	Cache           *cache.Cache
	Router          *router.Router
	Versions        versions.Set
	Metrics         *telemetry.Metrics
	DefaultIndexGen int
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/query", h.handleQuery)
}

func (h *Handler) handleQuery(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var request contracts.QueryRequest
	if err := httputil.DecodeJSON(r, &request); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tenantID, err := tenancy.Validate(request.TenantID)
	if err != nil {
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !tenancy.HeaderMatches(r, tenantID) {
		httputil.WriteError(w, http.StatusForbidden, "X-Tenant-ID does not match tenant_id")
		return
	}
	request.Query = strings.TrimSpace(request.Query)
	if request.Query == "" {
		httputil.WriteError(w, http.StatusUnprocessableEntity, "query is required")
		return
	}
	request.TenantID = tenantID

	routerStart := time.Now()
	indexGen := h.resolveIndexGen(r.Context())
	plan := h.Router.BuildPlan(request, indexGen)
	cacheKey := query.CacheKey(tenantID, query.Normalize(request.Query), plan, h.Versions)
	routerMs := elapsedMs(routerStart)

	requestID := ids.New("req", 8)
	traceID := ids.New("tr", 12)

	if cached, ok := h.Cache.Get(cacheKey); ok {
		cached.RequestID = requestID
		cached.QueryID = plan.QueryID
		cached.TraceID = traceID
		cached.CacheStatus = "hit"
		h.Metrics.Inc("rag_cache_hits_total")
		totalMs := elapsedMs(start)
		h.Metrics.ObserveMs("rag_query_duration", totalMs)
		h.recordTrace(r.Context(), traceID, tenantID, plan.QueryID, map[string]float64{
			"router_ms":  routerMs,
			"total_ms":   totalMs,
			"cache_hit":  1,
			"claims":     float64(len(cached.Claims)),
			"abstention": 0,
		})
		httputil.WriteJSON(w, http.StatusOK, cached)
		return
	}

	h.Metrics.Inc("rag_cache_misses_total")
	plan.CacheStatus = "miss"

	retrievalStart := time.Now()
	var evidence contracts.RankedEvidenceSet
	if err := h.Retrieval.PostJSON(r.Context(), "/v1/retrieve", contracts.RetrieveRequest{Plan: plan}, &evidence); err != nil {
		log.Printf("retrieval failed trace=%s tenant=%s: %v", traceID, tenantID, err)
		h.Metrics.Inc("rag_upstream_errors_total")
		httputil.WriteError(w, http.StatusBadGateway, "retrieval service unavailable")
		return
	}
	retrievalMs := elapsedMs(retrievalStart)

	generationStart := time.Now()
	var response contracts.VerifiedGenerationResponse
	generateRequest := contracts.GenerateRequest{Plan: plan, Evidence: evidence, TraceID: traceID}
	if err := h.Orchestrator.PostJSON(r.Context(), "/v1/generate", generateRequest, &response); err != nil {
		log.Printf("orchestrator failed trace=%s tenant=%s: %v", traceID, tenantID, err)
		h.Metrics.Inc("rag_upstream_errors_total")
		httputil.WriteError(w, http.StatusBadGateway, "orchestrator service unavailable")
		return
	}
	generationMs := elapsedMs(generationStart)

	response.RequestID = requestID
	response.QueryID = plan.QueryID
	response.TenantID = tenantID
	response.TraceID = traceID
	response.CacheStatus = "miss"
	if response.Claims == nil {
		response.Claims = []contracts.Claim{}
	}
	if response.EscalationPath == nil {
		response.EscalationPath = []string{}
	}
	if response.ModelTiersUsed == nil {
		response.ModelTiersUsed = []string{}
	}
	verified := verifiedAnswer(response)
	if verified {
		h.Cache.Set(cacheKey, response)
	} else {
		h.Metrics.Inc("rag_abstentions_total")
	}

	totalMs := elapsedMs(start)
	h.Metrics.Inc("rag_queries_total")
	h.Metrics.ObserveMs("rag_query_duration", totalMs)

	stageMetrics := map[string]float64{
		"router_ms":         routerMs,
		"retrieval_ms":      retrievalMs,
		"generation_ms":     generationMs,
		"total_ms":          totalMs,
		"candidates":        float64(len(evidence.Candidates)),
		"top_score":         evidence.TopScore,
		"abstention":        boolFloat(response.Abstention),
		"cache_hit":         0,
		"claims":            float64(len(response.Claims)),
		"entailed_claims":   float64(countEntailed(response.Claims)),
		"verified":          boolFloat(verified),
		"missing_citations": boolFloat(!response.Abstention && missingCitations(response.Claims)),
		"unverified_claims": boolFloat(hasUnverified(response.Claims)),
	}
	h.recordTrace(r.Context(), traceID, tenantID, plan.QueryID, stageMetrics)
	httputil.WriteJSON(w, http.StatusOK, response)
}

func (h *Handler) resolveIndexGen(ctx context.Context) int {
	if h.Retrieval != nil && h.Retrieval.BaseURL != "" {
		var meta contracts.IndexMeta
		if err := h.Retrieval.GetJSON(ctx, "/v1/index/meta", &meta); err == nil && meta.IndexGen > 0 {
			return meta.IndexGen
		}
	}
	if h.DefaultIndexGen > 0 {
		return h.DefaultIndexGen
	}
	return 1
}

func (h *Handler) recordTrace(ctx context.Context, traceID, tenantID, queryID string, stageMetrics map[string]float64) {
	if h.Control == nil || h.Control.BaseURL == "" {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	event := contracts.ControlTraceEvent{
		TraceID:            traceID,
		TenantID:           tenantID,
		QueryID:            queryID,
		StageMetrics:       stageMetrics,
		SilentGateFlags:    []string{},
		FeedbackTimestamps: map[string]string{"requested_at": now},
		CreatedAt:          now,
	}
	traceCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := h.Control.PostJSON(traceCtx, "/v1/traces", event, nil); err != nil {
		log.Printf("trace publish failed trace=%s: %v", traceID, err)
		h.Metrics.Inc("rag_trace_publish_errors_total")
		return
	}
	h.Metrics.Inc("rag_traces_published_total")
}

func verifiedAnswer(response contracts.VerifiedGenerationResponse) bool {
	if response.Abstention || len(response.Claims) == 0 {
		return false
	}
	for _, claim := range response.Claims {
		if claim.Verdict == "entailed" && len(claim.Citations) > 0 {
			return true
		}
	}
	return false
}

func countEntailed(claims []contracts.Claim) int {
	count := 0
	for _, claim := range claims {
		if claim.Verdict == "entailed" {
			count++
		}
	}
	return count
}

func hasUnverified(claims []contracts.Claim) bool {
	for _, claim := range claims {
		if claim.Verdict != "entailed" {
			return true
		}
	}
	return false
}

func missingCitations(claims []contracts.Claim) bool {
	if len(claims) == 0 {
		return true
	}
	for _, claim := range claims {
		if len(claim.Citations) == 0 {
			return true
		}
	}
	return false
}

func boolFloat(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

func elapsedMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}
