// Package gates runs the stage-08 release gate suite against a live gateway:
// golden-set correctness, citation faithfulness/coverage, latency SLO, and
// cross-tenant isolation.
package gates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/internal/httputil"
)

type QuerySpec struct {
	QueryID          string   `json:"query_id"`
	Query            string   `json:"query"`
	ExpectedContains []string `json:"expected_contains"`
	Slice            string   `json:"slice"`
}

type GoldenSpec struct {
	TenantID  string      `json:"tenant_id"`
	Documents []string    `json:"documents"`
	Queries   []QuerySpec `json:"queries"`
}

type QueryOutcome struct {
	QueryID     string            `json:"query_id"`
	Query       string            `json:"query"`
	Slice       string            `json:"slice"`
	Answer      string            `json:"answer"`
	Passed      bool              `json:"passed"`
	Abstention  bool              `json:"abstention"`
	LatencyMs   float64           `json:"latency_ms"`
	CacheStatus string            `json:"cache_status"`
	TraceID     string            `json:"trace_id"`
	Claims      []contracts.Claim `json:"claims"`
	Error       string            `json:"error,omitempty"`
}

type TenantProbe struct {
	TenantID   string `json:"tenant_id"`
	Query      string `json:"query"`
	Abstention bool   `json:"abstention"`
	Leaked     bool   `json:"leaked"`
	Error      string `json:"error,omitempty"`
}

type Summary struct {
	Passed      bool                   `json:"passed"`
	RunAt       string                 `json:"run_at"`
	Gates       []contracts.GateResult `json:"gates"`
	Metrics     map[string]float64     `json:"metrics"`
	Queries     []QueryOutcome         `json:"queries"`
	TenantProbe *TenantProbe           `json:"tenant_probe,omitempty"`
}

const (
	ThresholdGoldenRecall     = 0.9
	ThresholdFaithfulness     = 0.95
	ThresholdCitationCoverage = 0.95
	ThresholdP95LatencyMs     = 2000.0
	ThresholdTenantLeak       = 0.0
)

type Runner struct {
	GatewayURL     string
	IngestionURL   string
	GoldenDir      string
	Ingest         bool
	TenantOverride string
	timeout        time.Duration
	gateway        *httputil.JSONClient
	ingestion      *httputil.JSONClient
}

func NewRunner(gatewayURL, ingestionURL, goldenDir string, timeout time.Duration) *Runner {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runner := &Runner{
		GatewayURL:   gatewayURL,
		IngestionURL: ingestionURL,
		GoldenDir:    goldenDir,
		timeout:      timeout,
		gateway:      httputil.NewJSONClient("gateway", gatewayURL, timeout),
	}
	if ingestionURL != "" {
		runner.ingestion = httputil.NewJSONClient("ingestion", ingestionURL, timeout)
	}
	return runner
}

func LoadSpec(goldenDir string) (GoldenSpec, error) {
	path := filepath.Join(goldenDir, "queries.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return GoldenSpec{}, fmt.Errorf("read golden spec %s: %w", path, err)
	}
	var spec GoldenSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return GoldenSpec{}, fmt.Errorf("parse golden spec %s: %w", path, err)
	}
	if spec.TenantID == "" {
		return GoldenSpec{}, errors.New("golden spec tenant_id is required")
	}
	return spec, nil
}

func (r *Runner) Run(ctx context.Context) (Summary, error) {
	spec, err := LoadSpec(r.GoldenDir)
	if err != nil {
		return Summary{}, err
	}
	if len(spec.Queries) == 0 {
		return Summary{}, errors.New("golden spec has no queries")
	}
	tenantID := spec.TenantID
	if r.TenantOverride != "" {
		tenantID = r.TenantOverride
	}
	if r.Ingest && r.ingestion != nil {
		if err := r.ingestDocuments(ctx, spec, tenantID); err != nil {
			return Summary{}, err
		}
	}

	summary := Summary{
		RunAt:   time.Now().UTC().Format(time.RFC3339Nano),
		Gates:   []contracts.GateResult{},
		Metrics: map[string]float64{},
		Queries: make([]QueryOutcome, 0, len(spec.Queries)),
	}

	latencies := make([]float64, 0, len(spec.Queries))
	goldenFailures := []string{}
	passedCount := 0
	abstainedCount := 0
	nonAbstainedCount := 0
	citationCovered := 0
	claimsTotal := 0
	entailedTotal := 0

	for _, specQuery := range spec.Queries {
		outcome := r.runQuery(ctx, tenantID, specQuery, specQuery.ExpectedContains)
		summary.Queries = append(summary.Queries, outcome)
		latencies = append(latencies, outcome.LatencyMs)
		if outcome.Passed {
			passedCount++
		} else {
			goldenFailures = append(goldenFailures, fmt.Sprintf("%s: expected one of %v (abstention=%v error=%q answer=%q)",
				outcome.QueryID, specQuery.ExpectedContains, outcome.Abstention, outcome.Error, truncate(outcome.Answer, 160)))
		}
		if outcome.Abstention {
			abstainedCount++
		} else {
			nonAbstainedCount++
			if hasCitation(outcome.Claims) {
				citationCovered++
			}
		}
		for _, claim := range outcome.Claims {
			claimsTotal++
			if claim.Verdict == "entailed" {
				entailedTotal++
			}
		}
	}

	// Cross-tenant probe: a tenant with no indexed documents must abstain.
	probeTenant := "t_isolation_probe"
	if probeTenant == tenantID {
		probeTenant = "t_isolation_probe_alt"
	}
	probeOutcome := r.runQuery(ctx, probeTenant, QuerySpec{
		QueryID: "tenant_probe",
		Query:   spec.Queries[0].Query,
		Slice:   "tenant_isolation",
	}, nil)
	probe := &TenantProbe{
		TenantID:   probeTenant,
		Query:      probeOutcome.Query,
		Abstention: probeOutcome.Abstention,
		Error:      probeOutcome.Error,
		Leaked:     probeOutcome.Error != "" || !probeOutcome.Abstention || len(probeOutcome.Claims) > 0,
	}
	summary.TenantProbe = probe

	total := float64(len(summary.Queries))
	recallAtK := round4(float64(passedCount) / total)
	abstentionRate := round4(float64(abstainedCount) / total)
	citationCoverage := 0.0
	if nonAbstainedCount > 0 {
		citationCoverage = round4(float64(citationCovered) / float64(nonAbstainedCount))
	}
	faithfulness := 0.0
	if claimsTotal > 0 {
		faithfulness = round4(float64(entailedTotal) / float64(claimsTotal))
	}
	p95 := percentile95(latencies)
	tenantLeak := 0.0
	if probe.Leaked {
		tenantLeak = 1.0
	}

	summary.Metrics = map[string]float64{
		"recall_at_k":       recallAtK,
		"faithfulness":      faithfulness,
		"citation_coverage": citationCoverage,
		"abstention_rate":   abstentionRate,
		"p95_latency_ms":    p95,
		"tenant_leak":       tenantLeak,
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)

	faithFailures := []string{}
	if faithfulness < ThresholdFaithfulness {
		faithFailures = append(faithFailures, fmt.Sprintf("faithfulness %.4f below threshold %.2f", faithfulness, ThresholdFaithfulness))
	}
	if citationCoverage < ThresholdCitationCoverage {
		faithFailures = append(faithFailures, fmt.Sprintf("citation_coverage %.4f below threshold %.2f", citationCoverage, ThresholdCitationCoverage))
	}
	latencyFailures := []string{}
	if p95 > ThresholdP95LatencyMs {
		latencyFailures = append(latencyFailures, fmt.Sprintf("p95_latency_ms %.2f above threshold %.0f", p95, ThresholdP95LatencyMs))
	}
	tenantFailures := []string{}
	if probe.Leaked {
		if probe.Error != "" {
			tenantFailures = append(tenantFailures, fmt.Sprintf("tenant probe request failed: %s", probe.Error))
		} else {
			tenantFailures = append(tenantFailures, "cross-tenant query did not abstain")
		}
	}

	summary.Gates = []contracts.GateResult{
		{
			GateID:     "golden_set",
			Passed:     recallAtK >= ThresholdGoldenRecall,
			Metrics:    map[string]float64{"recall_at_k": recallAtK},
			Thresholds: map[string]float64{"recall_at_k": ThresholdGoldenRecall},
			Failures:   goldenFailures,
			CreatedAt:  now,
		},
		{
			GateID: "citation_faithfulness",
			Passed: faithfulness >= ThresholdFaithfulness && citationCoverage >= ThresholdCitationCoverage,
			Metrics: map[string]float64{
				"faithfulness":      faithfulness,
				"citation_coverage": citationCoverage,
			},
			Thresholds: map[string]float64{
				"faithfulness":      ThresholdFaithfulness,
				"citation_coverage": ThresholdCitationCoverage,
			},
			Failures:  faithFailures,
			CreatedAt: now,
		},
		{
			GateID:     "latency_slo",
			Passed:     p95 <= ThresholdP95LatencyMs,
			Metrics:    map[string]float64{"p95_latency_ms": p95},
			Thresholds: map[string]float64{"p95_latency_ms": ThresholdP95LatencyMs},
			Failures:   latencyFailures,
			CreatedAt:  now,
		},
		{
			GateID:     "tenant_isolation",
			Passed:     tenantLeak <= ThresholdTenantLeak,
			Metrics:    map[string]float64{"tenant_leak": tenantLeak},
			Thresholds: map[string]float64{"tenant_leak": ThresholdTenantLeak},
			Failures:   tenantFailures,
			CreatedAt:  now,
		},
	}
	summary.Passed = true
	for _, gate := range summary.Gates {
		if !gate.Passed {
			summary.Passed = false
		}
	}
	return summary, nil
}

func (r *Runner) ingestDocuments(ctx context.Context, spec GoldenSpec, tenantID string) error {
	for _, relative := range spec.Documents {
		path := filepath.Join(r.GoldenDir, relative)
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read golden document %s: %w", relative, err)
		}
		payload := map[string]any{
			"tenant_id":    tenantID,
			"filename":     filepath.Base(path),
			"content_type": "text/markdown",
			"text":         string(raw),
			"metadata":     map[string]any{"source": "golden_set"},
		}
		if err := r.ingestion.PostJSON(ctx, "/v1/documents", payload, nil); err != nil {
			return fmt.Errorf("ingest golden document %s: %w", relative, err)
		}
	}
	return nil
}

func (r *Runner) runQuery(ctx context.Context, tenantID string, spec QuerySpec, expected []string) QueryOutcome {
	start := time.Now()
	var response contracts.VerifiedGenerationResponse
	outcome := QueryOutcome{
		QueryID: spec.QueryID,
		Query:   spec.Query,
		Slice:   spec.Slice,
		Claims:  []contracts.Claim{},
	}
	request := contracts.QueryRequest{TenantID: tenantID, Query: spec.Query}
	if err := r.gateway.PostJSON(ctx, "/v1/query", request, &response); err != nil {
		outcome.Error = err.Error()
		outcome.LatencyMs = round2(elapsedMs(start))
		return outcome
	}
	outcome.LatencyMs = round2(elapsedMs(start))
	outcome.Answer = response.Answer
	outcome.Abstention = response.Abstention
	outcome.CacheStatus = response.CacheStatus
	outcome.TraceID = response.TraceID
	if response.Claims != nil {
		outcome.Claims = response.Claims
	}
	outcome.Passed = expectedMatch(response.Answer, response.Claims, expected)
	return outcome
}

func expectedMatch(answer string, claims []contracts.Claim, expected []string) bool {
	if len(expected) == 0 {
		return true
	}
	parts := []string{answer}
	for _, claim := range claims {
		parts = append(parts, claim.ClaimText)
	}
	haystack := strings.ToLower(strings.Join(parts, " "))
	for _, needle := range expected {
		if strings.Contains(haystack, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

func hasCitation(claims []contracts.Claim) bool {
	for _, claim := range claims {
		if len(claim.Citations) > 0 {
			return true
		}
	}
	return false
}

func percentile95(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	index := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return round2(sorted[index])
}

func elapsedMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}

func round2(value float64) float64 { return math.Round(value*100) / 100 }
func round4(value float64) float64 { return math.Round(value*10000) / 10000 }

func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}
