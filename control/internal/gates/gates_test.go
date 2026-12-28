package gates

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ragplatform/internal/contracts"
)

func writeGolden(t *testing.T, dir string, spec GoldenSpec) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "documents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "documents", "doc.md"), []byte("# Doc\n\nBody text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "queries.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func goldenFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "golden")
	writeGolden(t, dir, GoldenSpec{
		TenantID:  "t_golden",
		Documents: []string{"documents/doc.md"},
		Queries: []QuerySpec{
			{QueryID: "q_uptime", Query: "What is the uptime SLA?", ExpectedContains: []string{"99.95"}, Slice: "text_factoid"},
			{QueryID: "q_cert", Query: "What certification does it hold?", ExpectedContains: []string{"SOC 2"}, Slice: "text_factoid"},
		},
	})
	return dir
}

func fakeGateway(t *testing.T, mode string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/query" {
			http.NotFound(w, r)
			return
		}
		var request contracts.QueryRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		response := contracts.VerifiedGenerationResponse{
			RequestID:   "req_test",
			QueryID:     "qry_test",
			TenantID:    request.TenantID,
			IndexGen:    1,
			CacheStatus: "miss",
			TraceID:     "tr_test",
		}
		switch mode {
		case "pass":
			if request.TenantID != "t_golden" {
				response.Abstention = true
				response.Answer = "I don't have enough verified evidence in the indexed documents to answer that question."
				response.Claims = []contracts.Claim{}
				break
			}
			answer := "The uptime SLA is 99.95 percent."
			if strings.Contains(request.Query, "certification") {
				answer = "Acme Cloud holds SOC 2 Type II certification."
			}
			response.Answer = answer
			response.Claims = []contracts.Claim{{
				ClaimID:         "clm_1",
				ClaimText:       answer,
				Verdict:         "entailed",
				EntailmentScore: 0.95,
				Citations: []contracts.Citation{{
					DocumentID: "doc_golden",
					ChunkID:    "chk_1",
					Page:       1,
					QuoteSpan:  "0:10",
					QuoteText:  answer,
				}},
			}}
		case "leak":
			response.Answer = "The uptime SLA is 99.95 percent."
			response.Claims = []contracts.Claim{{
				ClaimID:         "clm_1",
				ClaimText:       response.Answer,
				Verdict:         "entailed",
				EntailmentScore: 0.95,
				Citations:       []contracts.Citation{{ChunkID: "chk_1", QuoteSpan: "0:5", QuoteText: response.Answer}},
			}}
		case "wrong":
			response.Abstention = true
			response.Answer = "I don't have enough verified evidence in the indexed documents to answer that question."
			response.Claims = []contracts.Claim{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	return server
}

func fakeIngestion(t *testing.T, calls *int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/documents" {
			http.NotFound(w, r)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		*calls = *calls + 1
		if payload["tenant_id"] != "t_golden" || payload["filename"] != "doc.md" {
			http.Error(w, "unexpected payload", http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"indexed"}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestRunnerPassesWithGroundedAnswersAndTenantIsolation(t *testing.T) {
	dir := goldenFixture(t)
	gateway := fakeGateway(t, "pass")
	ingestCalls := 0
	ingestion := fakeIngestion(t, &ingestCalls)
	runner := NewRunner(gateway.URL, ingestion.URL, dir, 5*time.Second)
	runner.Ingest = true

	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !summary.Passed {
		raw, _ := json.MarshalIndent(summary, "", "  ")
		t.Fatalf("expected passing gates, got %s", raw)
	}
	if ingestCalls != 1 {
		t.Fatalf("ingest calls = %d, want 1", ingestCalls)
	}
	if summary.Metrics["recall_at_k"] != 1 || summary.Metrics["faithfulness"] != 1 || summary.Metrics["citation_coverage"] != 1 {
		t.Fatalf("unexpected metrics: %v", summary.Metrics)
	}
	if summary.Metrics["tenant_leak"] != 0 || summary.TenantProbe == nil || summary.TenantProbe.Leaked {
		t.Fatalf("unexpected tenant probe: %+v metrics=%v", summary.TenantProbe, summary.Metrics)
	}
	if len(summary.Gates) != 4 {
		t.Fatalf("gate count = %d, want 4", len(summary.Gates))
	}
	for _, gate := range summary.Gates {
		if !gate.Passed {
			t.Fatalf("gate %s failed: %v", gate.GateID, gate.Failures)
		}
		if gate.Failures == nil {
			t.Fatalf("gate %s has nil failures", gate.GateID)
		}
	}
	if len(summary.Queries) != 2 || summary.Queries[0].TraceID != "tr_test" || !summary.Queries[0].Passed {
		t.Fatalf("unexpected query outcomes: %+v", summary.Queries)
	}
}

func TestRunnerFailsTenantIsolationOnLeak(t *testing.T) {
	dir := goldenFixture(t)
	gateway := fakeGateway(t, "leak")
	runner := NewRunner(gateway.URL, "", dir, 5*time.Second)
	runner.Ingest = false

	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if summary.Passed {
		t.Fatal("expected gates to fail on cross-tenant leak")
	}
	if summary.Metrics["tenant_leak"] != 1 || summary.TenantProbe == nil || !summary.TenantProbe.Leaked {
		t.Fatalf("expected tenant leak signal, got %+v metrics=%v", summary.TenantProbe, summary.Metrics)
	}
	tenantGate := findGate(t, summary, "tenant_isolation")
	if tenantGate.Passed || len(tenantGate.Failures) == 0 {
		t.Fatalf("tenant_isolation gate should fail: %+v", tenantGate)
	}
}

func TestRunnerFailsGoldenSetOnWrongAnswers(t *testing.T) {
	dir := goldenFixture(t)
	gateway := fakeGateway(t, "wrong")
	runner := NewRunner(gateway.URL, "", dir, 5*time.Second)
	runner.Ingest = false

	summary, err := runner.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if summary.Passed {
		t.Fatal("expected gates to fail on wrong answers")
	}
	if summary.Metrics["recall_at_k"] != 0 || len(summary.Metrics) == 0 {
		t.Fatalf("unexpected metrics: %v", summary.Metrics)
	}
	goldenGate := findGate(t, summary, "golden_set")
	if goldenGate.Passed || len(goldenGate.Failures) != 2 {
		t.Fatalf("golden_set gate should report 2 failures: %+v", goldenGate)
	}
	faithGate := findGate(t, summary, "citation_faithfulness")
	if faithGate.Passed {
		t.Fatalf("citation_faithfulness should fail when all answers abstain: %+v", faithGate)
	}
}

func TestLoadSpecRejectsMissingFile(t *testing.T) {
	if _, err := LoadSpec(t.TempDir()); err == nil {
		t.Fatal("expected error for missing queries.json")
	}
}

func findGate(t *testing.T, summary Summary, gateID string) contracts.GateResult {
	t.Helper()
	for _, gate := range summary.Gates {
		if gate.GateID == gateID {
			return gate
		}
	}
	t.Fatalf("gate %q not found", gateID)
	return contracts.GateResult{}
}
