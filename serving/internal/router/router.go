// Package router builds a deterministic QueryExecutionPlan (stage 05).
//
// The skeleton heuristic classifier tags simple lookups as tier 1,
// multi-constraint or summarization questions as tier 2, and comparison or
// multi-hop questions as tier 3. Higher tiers widen retrieval and shift weight
// toward the dense channel and a second hop, mirroring the production policy.
package router

import (
	"strconv"
	"strings"

	"ragplatform/internal/contracts"
	"ragplatform/internal/ids"
	"ragplatform/internal/query"
)

type Router struct{}

func New() *Router { return &Router{} }

var (
	complexMarkers = []string{
		"compare", "versus", " vs ", "difference between", "trade-off", "tradeoff",
		" and then", "after that", "reconcile", "conflict between",
	}
	mediumMarkers = []string{
		" and ", " or ", "summarize", "summarise", "explain", "list all",
		"outline", "walk me through", "why ",
	}
)

func classify(queryText string) int {
	lowered := " " + strings.ToLower(strings.TrimSpace(queryText)) + " "
	if strings.Count(lowered, "?") >= 2 {
		return 3
	}
	for _, marker := range complexMarkers {
		if strings.Contains(lowered, marker) {
			return 3
		}
	}
	if len(strings.Fields(queryText)) > 12 {
		return 2
	}
	for _, marker := range mediumMarkers {
		if strings.Contains(lowered, marker) {
			return 2
		}
	}
	return 1
}

type tierPolicy struct {
	topK         int
	hopCount     int
	denseWeight  float64
	sparseWeight float64
	mmrLambda    float64
}

var policies = map[int]tierPolicy{
	1: {topK: 10, hopCount: 1, denseWeight: 0.6, sparseWeight: 0.4, mmrLambda: 0.5},
	2: {topK: 15, hopCount: 1, denseWeight: 0.55, sparseWeight: 0.45, mmrLambda: 0.5},
	3: {topK: 20, hopCount: 2, denseWeight: 0.5, sparseWeight: 0.5, mmrLambda: 0.6},
}

func (r *Router) BuildPlan(req contracts.QueryRequest, indexGen int) contracts.QueryExecutionPlan {
	normalized := query.Normalize(req.Query)
	tier := classify(req.Query)
	policy := policies[tier]

	topK := policy.topK
	if req.TopK != nil && *req.TopK > 0 {
		topK = min(*req.TopK, 50)
	}
	if indexGen <= 0 {
		indexGen = 1
	}
	return contracts.QueryExecutionPlan{
		QueryID:            ids.New("qry", 6),
		TenantID:           req.TenantID,
		OriginalQuery:      strings.TrimSpace(req.Query),
		TransformedQueries: []string{normalized},
		CacheStatus:        "miss",
		ComplexityTier:     tier,
		TopK:               topK,
		MMRLambda:          policy.mmrLambda,
		HopCount:           policy.hopCount,
		DenseWeight:        policy.denseWeight,
		SparseWeight:       policy.sparseWeight,
		FallbackPolicy:     "escalate_on_low_score",
		IndexGen:           indexGen,
	}
}

// PolicySummary is used in logs and tests.
func PolicySummary(tier int) string {
	policy, ok := policies[tier]
	if !ok {
		return "unknown"
	}
	return strconv.Itoa(policy.topK) + "/" + strconv.Itoa(policy.hopCount)
}
