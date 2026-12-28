// Package feedback records user quality signals against stored traces.
package feedback

import (
	"errors"
	"strings"
	"time"

	"ragplatform/internal/contracts"
)

func Apply(event *contracts.ControlTraceEvent, verdict, note string, now time.Time) error {
	normalized := strings.ToLower(strings.TrimSpace(verdict))
	var metric string
	switch normalized {
	case "positive":
		metric = "feedback_positive"
	case "negative":
		metric = "feedback_negative"
	default:
		return errors.New("verdict must be positive or negative")
	}
	if len(note) > 1000 {
		return errors.New("note exceeds 1000 characters")
	}
	if event.FeedbackTimestamps == nil {
		event.FeedbackTimestamps = map[string]string{}
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	event.FeedbackTimestamps["feedback_at"] = stamp
	if event.FeedbackTimestamps["first_feedback_at"] == "" {
		event.FeedbackTimestamps["first_feedback_at"] = stamp
	}
	if event.StageMetrics == nil {
		event.StageMetrics = map[string]float64{}
	}
	event.StageMetrics[metric] = 1
	return nil
}
