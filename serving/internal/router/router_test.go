package router

import (
	"testing"

	"ragplatform/internal/contracts"
	"ragplatform/internal/query"
	"ragplatform/internal/versions"
)

func TestBuildPlanClassifiesComplexityTiers(t *testing.T) {
	r := New()
	cases := []struct {
		query string
		tier  int
		topK  int
	}{
		{"What is the monthly uptime SLA?", 1, 10},
		{"Summarize the fees and termination terms", 2, 15},
		{"Compare the Enterprise and Starter plans", 3, 20},
		{"What is the SLA? What is the uptime?", 3, 20},
	}
	for _, tc := range cases {
		plan := r.BuildPlan(contracts.QueryRequest{TenantID: "t", Query: tc.query}, 4)
		if plan.ComplexityTier != tc.tier {
			t.Fatalf("query %q: tier = %d, want %d", tc.query, plan.ComplexityTier, tc.tier)
		}
		if plan.TopK != tc.topK {
			t.Fatalf("query %q: topK = %d, want %d", tc.query, plan.TopK, tc.topK)
		}
		if plan.IndexGen != 4 || plan.TenantID != "t" || plan.QueryID == "" {
			t.Fatalf("query %q: plan metadata wrong: %+v", tc.query, plan)
		}
		if len(plan.TransformedQueries) != 1 || plan.TransformedQueries[0] != query.Normalize(tc.query) {
			t.Fatalf("query %q: transformed queries = %v", tc.query, plan.TransformedQueries)
		}
		if plan.CacheStatus != "miss" || plan.FallbackPolicy != "escalate_on_low_score" {
			t.Fatalf("query %q: defaults wrong: %+v", tc.query, plan)
		}
	}
}

func TestBuildPlanHonorsTopKOverrideAndIndexGenDefault(t *testing.T) {
	r := New()
	override := 100
	plan := r.BuildPlan(contracts.QueryRequest{TenantID: "t", Query: "What is the SLA?", TopK: &override}, 0)
	if plan.TopK != 50 {
		t.Fatalf("top_k override not capped: %d", plan.TopK)
	}
	if plan.IndexGen != 1 {
		t.Fatalf("index gen default = %d, want 1", plan.IndexGen)
	}

	small := 3
	plan = r.BuildPlan(contracts.QueryRequest{TenantID: "t", Query: "What is the SLA?", TopK: &small}, 2)
	if plan.TopK != 3 {
		t.Fatalf("top_k override not honored: %d", plan.TopK)
	}
}

func TestCacheKeyBindsVersionsTenantAndIndexGen(t *testing.T) {
	r := New()
	plan := r.BuildPlan(contracts.QueryRequest{TenantID: "t_a", Query: "What is the SLA?"}, 1)
	v := versions.Set{Embedding: "e1", Reranker: "r1", Generator: "g1", Prompt: "p1", Routing: "rt1"}
	base := query.CacheKey("t_a", "what is the sla?", plan, v)

	if base != query.CacheKey("t_a", "what is the sla?", plan, v) {
		t.Fatal("cache key is not deterministic")
	}
	if base == query.CacheKey("t_b", "what is the sla?", plan, v) {
		t.Fatal("cache key does not bind tenant")
	}
	v2 := v
	v2.Prompt = "p2"
	if base == query.CacheKey("t_a", "what is the sla?", plan, v2) {
		t.Fatal("cache key does not bind prompt version")
	}
	plan2 := plan
	plan2.IndexGen = 2
	if base == query.CacheKey("t_a", "what is the sla?", plan2, v) {
		t.Fatal("cache key does not bind index generation")
	}
}
