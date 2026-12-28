package generation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/serving/internal/clients"
	"ragplatform/serving/internal/verify"
)

const feeChunk = "The customer is billed monthly in advance for the selected plan.\n\n" +
	"| Plan | Monthly price | Annual discount | Single sign-on | Support |\n" +
	"|---|---|---|---|---|\n" +
	"| Starter | $99 | 10% | No | Email, business hours |\n" +
	"| Enterprise | $1,999 | 10% | Yes | Dedicated team, 24/7 |\n\n" +
	"Annual billing receives a 10% discount on the monthly price."

func newGenerator(t *testing.T, decide func(contracts.NLIRequest) contracts.NLIResponse) *Generator {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/nli" {
			http.NotFound(w, r)
			return
		}
		var request contracts.NLIRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(decide(request))
	}))
	t.Cleanup(server.Close)
	return &Generator{
		Verifier:         &verify.Verifier{ML: clients.NewMLClient(server.URL, 2*time.Second)},
		MinEvidenceScore: 0.05,
	}
}

func candidate(chunkID, tenantID, text string, score float64) contracts.Candidate {
	return contracts.Candidate{
		ChunkID:            chunkID,
		ParentID:           "par_" + chunkID,
		TenantID:           tenantID,
		DocumentID:         "doc_fees",
		DocumentVersion:    2,
		IndexGen:           3,
		RerankerScore:      score,
		SufficiencySignal:  score,
		Modality:           "prose",
		ChildText:          text,
		ParentText:         text,
		PageAnchors:        []int{2},
		BBoxes:             []contracts.BBox{{X0: 10, Y0: 20, X1: 300, Y1: 80}},
		ChannelAttribution: []string{"dense", "sparse"},
	}
}

func planFor(query string) contracts.QueryExecutionPlan {
	return contracts.QueryExecutionPlan{
		QueryID:        "qry_test",
		TenantID:       "t_demo",
		OriginalQuery:  query,
		ComplexityTier: 1,
		TopK:           10,
		IndexGen:       3,
		CacheStatus:    "miss",
	}
}

func TestSplitSentencesProtectsDecimalsAndAbbreviations(t *testing.T) {
	text := "Acme Cloud commits to 99.95 percent. The Service stays available. Acme Cloud Inc. and affiliates agree."
	got := SplitSentences(text)
	want := []string{
		"Acme Cloud commits to 99.95 percent.",
		"The Service stays available.",
		"Acme Cloud Inc. and affiliates agree.",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d sentences %q, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sentence %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestSplitSegmentsEmitsTableRowsWithHeaderContext(t *testing.T) {
	segments := SplitSegments(feeChunk)
	tableSegments := 0
	for _, segment := range segments {
		if segment.Kind == "table" {
			tableSegments++
			if !strings.Contains(segment.QuoteText, "| Plan | Monthly price |") {
				t.Fatalf("table quote missing header: %q", segment.QuoteText)
			}
		}
	}
	if tableSegments != 2 {
		t.Fatalf("expected 2 table row segments, got %d", tableSegments)
	}
	foundEnterprise := false
	for _, segment := range segments {
		if strings.Contains(segment.ClaimText, "Plan: Enterprise") && strings.Contains(segment.ClaimText, "Monthly price: $1,999") {
			foundEnterprise = true
		}
	}
	if !foundEnterprise {
		t.Fatalf("expected flattened Enterprise row segment, got %+v", segments)
	}
}

func TestGenerateSelectsTableRowAndCitesIt(t *testing.T) {
	generator := newGenerator(t, func(request contracts.NLIRequest) contracts.NLIResponse {
		if strings.Contains(request.Hypothesis, "1,999") {
			return contracts.NLIResponse{Model: "fake", Verdict: "entailed", Score: 0.97}
		}
		return contracts.NLIResponse{Model: "fake", Verdict: "neutral", Score: 0.2}
	})
	request := contracts.GenerateRequest{
		Plan:    planFor("What is the monthly price of the Enterprise plan?"),
		TraceID: "tr_test",
		Evidence: contracts.RankedEvidenceSet{
			QueryID:  "qry_test",
			TenantID: "t_demo",
			TopScore: 0.9,
			Candidates: []contracts.Candidate{
				candidate("chk_fees", "t_demo", feeChunk, 0.9),
			},
		},
	}
	response, err := generator.Generate(context.Background(), request)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if response.Abstention {
		t.Fatalf("unexpected abstention: %+v", response)
	}
	if !strings.Contains(response.Answer, "1,999") {
		t.Fatalf("answer missing expected value: %q", response.Answer)
	}
	if len(response.Claims) != 1 {
		t.Fatalf("expected 1 claim, got %d", len(response.Claims))
	}
	claim := response.Claims[0]
	if claim.Verdict != "entailed" || claim.EntailmentScore != 0.97 {
		t.Fatalf("unexpected claim verdict: %+v", claim)
	}
	if len(claim.Citations) != 1 {
		t.Fatalf("expected 1 citation")
	}
	citation := claim.Citations[0]
	if citation.DocumentID != "doc_fees" || citation.ChunkID != "chk_fees" || citation.Page != 2 {
		t.Fatalf("unexpected citation provenance: %+v", citation)
	}
	if citation.BBox == nil || citation.BBox.X1 != 300 {
		t.Fatalf("citation bbox missing: %+v", citation.BBox)
	}
	if !strings.Contains(citation.QuoteText, "| Enterprise | $1,999 |") {
		t.Fatalf("citation quote missing table row: %q", citation.QuoteText)
	}
	if !strings.Contains(citation.QuoteSpan, ":") || citation.QuoteSpan == "0:0" {
		t.Fatalf("quote span not resolved: %q", citation.QuoteSpan)
	}
	if response.DocumentVersion != 2 || response.IndexGen != 3 || response.TraceID != "tr_test" {
		t.Fatalf("response metadata wrong: %+v", response)
	}
	if response.TokenUsage.System == 0 || response.TokenUsage.Output == 0 || response.TokenUsage.Evidence == 0 {
		t.Fatalf("token usage not populated: %+v", response.TokenUsage)
	}
	if !contains(response.EscalationPath, "verified:"+ModelTierPrimary) {
		t.Fatalf("escalation path missing verification: %v", response.EscalationPath)
	}
}

func TestGenerateEscalatesWhenPrimaryRejected(t *testing.T) {
	generator := newGenerator(t, func(request contracts.NLIRequest) contracts.NLIResponse {
		if strings.Contains(request.Hypothesis, "forty-two") {
			return contracts.NLIResponse{Model: "fake", Verdict: "entailed", Score: 0.91}
		}
		return contracts.NLIResponse{Model: "fake", Verdict: "neutral", Score: 0.1}
	})
	request := contracts.GenerateRequest{
		Plan: planFor("What is the answer?"),
		Evidence: contracts.RankedEvidenceSet{
			QueryID:  "qry_test",
			TenantID: "t_demo",
			TopScore: 0.8,
			Candidates: []contracts.Candidate{
				candidate("chk_primary", "t_demo", "Reject me please.", 0.8),
				candidate("chk_secondary", "t_demo", "The answer is forty-two.", 0.7),
			},
		},
	}
	response, err := generator.Generate(context.Background(), request)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if response.Abstention || len(response.Claims) != 1 {
		t.Fatalf("expected escalated verified answer, got %+v", response)
	}
	if response.Claims[0].Citations[0].ChunkID != "chk_secondary" {
		t.Fatalf("expected citation from secondary candidate, got %+v", response.Claims[0].Citations)
	}
	if len(response.ModelTiersUsed) != 2 || response.ModelTiersUsed[1] != ModelTierEscalated {
		t.Fatalf("expected both tiers used, got %v", response.ModelTiersUsed)
	}
	if !contains(response.EscalationPath, "rejected:"+ModelTierPrimary) || !contains(response.EscalationPath, "verified:"+ModelTierEscalated) {
		t.Fatalf("unexpected escalation path: %v", response.EscalationPath)
	}
}

func TestGenerateAbstainsWithoutUsableEvidence(t *testing.T) {
	generator := newGenerator(t, func(contracts.NLIRequest) contracts.NLIResponse {
		return contracts.NLIResponse{Model: "fake", Verdict: "entailed", Score: 1.0}
	})

	empty, err := generator.Generate(context.Background(), contracts.GenerateRequest{
		Plan:     planFor("What is the uptime SLA?"),
		Evidence: contracts.RankedEvidenceSet{QueryID: "qry_test", TenantID: "t_demo", Candidates: []contracts.Candidate{}},
	})
	if err != nil {
		t.Fatalf("generate empty: %v", err)
	}
	if !empty.Abstention || len(empty.Claims) != 0 || !strings.Contains(empty.Answer, "verified evidence") {
		t.Fatalf("expected abstention, got %+v", empty)
	}
	if !contains(empty.EscalationPath, "abstain:insufficient_evidence") {
		t.Fatalf("unexpected empty escalation path: %v", empty.EscalationPath)
	}

	lowScore, err := generator.Generate(context.Background(), contracts.GenerateRequest{
		Plan: planFor("What is the uptime SLA?"),
		Evidence: contracts.RankedEvidenceSet{
			QueryID:  "qry_test",
			TenantID: "t_demo",
			TopScore: 0.01,
			Candidates: []contracts.Candidate{
				candidate("chk_weak", "t_demo", "The uptime SLA is 99.95 percent.", 0.01),
			},
		},
	})
	if err != nil {
		t.Fatalf("generate low score: %v", err)
	}
	if !lowScore.Abstention {
		t.Fatalf("expected abstention for low top score, got %+v", lowScore)
	}

	// Defense in depth: another tenant's candidate must never be used.
	foreign, err := generator.Generate(context.Background(), contracts.GenerateRequest{
		Plan: planFor("What is the uptime SLA?"),
		Evidence: contracts.RankedEvidenceSet{
			QueryID:  "qry_test",
			TenantID: "t_other",
			TopScore: 0.9,
			Candidates: []contracts.Candidate{
				candidate("chk_foreign", "t_other", "The uptime SLA is 99.95 percent.", 0.9),
			},
		},
	})
	if err != nil {
		t.Fatalf("generate foreign: %v", err)
	}
	if !foreign.Abstention {
		t.Fatalf("foreign tenant candidate was used: %+v", foreign)
	}
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
