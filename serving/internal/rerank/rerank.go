// Package rerank applies the stage-06 cross-encoder rerank with a graceful
// degradation path: if the reranker is unavailable, fused RRF order is kept.
package rerank

import (
	"context"
	"sort"

	"ragplatform/internal/contracts"
)

type Scorer interface {
	Rerank(ctx context.Context, queryText string, documents []contracts.RerankDocument) ([]float64, error)
}

type Scorable struct {
	ID        string
	Text      string
	RRFScore  float64
	Candidate contracts.Candidate
}

// Apply scores, sorts, and truncates candidates. It never fails a request: a
// reranker error falls back to the RRF score, which is logged by the caller.
func Apply(ctx context.Context, scorer Scorer, queryText string, items []Scorable, limit int, logf func(string, ...any)) []Scorable {
	if len(items) == 0 {
		return nil
	}
	documents := make([]contracts.RerankDocument, len(items))
	for i, item := range items {
		documents[i] = contracts.RerankDocument{ID: item.ID, Text: item.Text}
	}
	scores, err := scorer.Rerank(ctx, queryText, documents)
	if err != nil || len(scores) != len(items) {
		if logf != nil {
			if err != nil {
				logf("rerank degraded to RRF order: %v", err)
			} else {
				logf("rerank degraded to RRF order: score count mismatch")
			}
		}
		scores = make([]float64, len(items))
		for i, item := range items {
			scores[i] = item.RRFScore
		}
	}
	for i := range items {
		score := scores[i]
		items[i].Candidate.RerankerScore = score
		items[i].Candidate.SufficiencySignal = score
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Candidate.RerankerScore != items[j].Candidate.RerankerScore {
			return items[i].Candidate.RerankerScore > items[j].Candidate.RerankerScore
		}
		if items[i].RRFScore != items[j].RRFScore {
			return items[i].RRFScore > items[j].RRFScore
		}
		return items[i].Candidate.ChunkID < items[j].Candidate.ChunkID
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}
