// Package attribution classifies control traces and raises silent-gate flags
// from per-stage metrics (stage 08).
package attribution

import (
	"time"

	"ragplatform/internal/contracts"
)

func Enrich(event *contracts.ControlTraceEvent, manifestID string, now time.Time) {
	if event.ReleaseManifestID == "" {
		event.ReleaseManifestID = manifestID
	}
	if event.CreatedAt == "" {
		event.CreatedAt = now.UTC().Format(time.RFC3339Nano)
	}
	if event.StageMetrics == nil {
		event.StageMetrics = map[string]float64{}
	}
	if event.FeedbackTimestamps == nil {
		event.FeedbackTimestamps = map[string]string{}
	}
	event.FeedbackTimestamps["stored_at"] = now.UTC().Format(time.RFC3339Nano)
	if event.SilentGateFlags == nil {
		event.SilentGateFlags = []string{}
	}

	metrics := event.StageMetrics
	if event.AttributionVerdict == "" {
		switch {
		case metrics["cache_hit"] >= 1:
			event.AttributionVerdict = "cache_hit"
		case metrics["candidates"] == 0:
			event.AttributionVerdict = "retrieval_miss"
		case metrics["abstention"] >= 1:
			event.AttributionVerdict = "generation_abstained"
		case metrics["top_score"] > 0 && metrics["top_score"] < 0.2:
			event.AttributionVerdict = "low_retrieval_confidence"
		case metrics["verified"] >= 1:
			event.AttributionVerdict = "healthy"
		default:
			event.AttributionVerdict = "unattributed"
		}
	}

	if metrics["candidates"] == 0 {
		event.SilentGateFlags = addUnique(event.SilentGateFlags, "no_evidence")
	}
	if metrics["missing_citations"] >= 1 {
		event.SilentGateFlags = addUnique(event.SilentGateFlags, "missing_citation")
	}
	if metrics["unverified_claims"] >= 1 {
		event.SilentGateFlags = addUnique(event.SilentGateFlags, "unverified_claim")
	}
	if metrics["abstention"] >= 1 && metrics["candidates"] > 0 {
		event.SilentGateFlags = addUnique(event.SilentGateFlags, "abstained_with_evidence")
	}
}

func addUnique(values []string, item string) []string {
	for _, existing := range values {
		if existing == item {
			return values
		}
	}
	return append(values, item)
}
