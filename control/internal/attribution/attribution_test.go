package attribution

import (
	"testing"
	"time"

	"ragplatform/internal/contracts"
)

func hasFlag(flags []string, flag string) bool {
	for _, value := range flags {
		if value == flag {
			return true
		}
	}
	return false
}

func TestEnrichHealthyTraceEnrichesMetadataAndFlags(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	event := contracts.ControlTraceEvent{TraceID: "tr_1", TenantID: "t", StageMetrics: map[string]float64{"candidates": 2, "verified": 1, "missing_citations": 1, "unverified_claims": 1}}
	Enrich(&event, "rel_0001", now)
	if event.ReleaseManifestID != "rel_0001" || event.CreatedAt != now.Format(time.RFC3339Nano) {
		t.Fatalf("metadata not filled: %+v", event)
	}
	if event.AttributionVerdict != "healthy" {
		t.Fatalf("verdict = %q, want healthy", event.AttributionVerdict)
	}
	if !hasFlag(event.SilentGateFlags, "missing_citation") || !hasFlag(event.SilentGateFlags, "unverified_claim") {
		t.Fatalf("missing silent gate flags: %v", event.SilentGateFlags)
	}
	if event.FeedbackTimestamps["stored_at"] == "" {
		t.Fatalf("stored_at timestamp missing: %v", event.FeedbackTimestamps)
	}
}

func TestEnrichClassifiesRetrievalAndGenerationFailures(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name     string
		metrics  map[string]float64
		verdict  string
		wantFlag string
	}{
		{"cache", map[string]float64{"cache_hit": 1}, "cache_hit", ""},
		{"miss", map[string]float64{"candidates": 0}, "retrieval_miss", "no_evidence"},
		{"abstain", map[string]float64{"candidates": 3, "abstention": 1}, "generation_abstained", "abstained_with_evidence"},
		{"low", map[string]float64{"candidates": 3, "top_score": 0.1, "verified": 1}, "low_retrieval_confidence", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := contracts.ControlTraceEvent{TraceID: "tr", TenantID: "t", StageMetrics: tc.metrics}
			Enrich(&event, "rel_0001", now)
			if event.AttributionVerdict != tc.verdict {
				t.Fatalf("verdict = %q, want %q", event.AttributionVerdict, tc.verdict)
			}
			if tc.wantFlag != "" && !hasFlag(event.SilentGateFlags, tc.wantFlag) {
				t.Fatalf("missing flag %q in %v", tc.wantFlag, event.SilentGateFlags)
			}
		})
	}
}
