package feedback

import (
	"testing"
	"time"

	"ragplatform/internal/contracts"
)

func TestApplyRecordsFeedbackTimestampsAndMetrics(t *testing.T) {
	first := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	second := first.Add(time.Minute)
	event := contracts.ControlTraceEvent{TraceID: "tr_1"}
	if err := Apply(&event, "positive", "helpful", first); err != nil {
		t.Fatalf("apply positive: %v", err)
	}
	if event.StageMetrics["feedback_positive"] != 1 {
		t.Fatalf("positive metric not set: %v", event.StageMetrics)
	}
	firstStamp := event.FeedbackTimestamps["first_feedback_at"]
	if firstStamp == "" || event.FeedbackTimestamps["feedback_at"] == "" {
		t.Fatalf("feedback timestamps missing: %v", event.FeedbackTimestamps)
	}
	if err := Apply(&event, "negative", "", second); err != nil {
		t.Fatalf("apply negative: %v", err)
	}
	if event.StageMetrics["feedback_negative"] != 1 {
		t.Fatalf("negative metric not set: %v", event.StageMetrics)
	}
	if event.FeedbackTimestamps["first_feedback_at"] != firstStamp {
		t.Fatal("first_feedback_at should be preserved")
	}
	if event.FeedbackTimestamps["feedback_at"] == firstStamp {
		t.Fatal("feedback_at should update")
	}
}

func TestApplyRejectsInvalidInput(t *testing.T) {
	event := contracts.ControlTraceEvent{}
	if err := Apply(&event, "maybe", "", time.Now()); err == nil {
		t.Fatal("expected invalid verdict error")
	}
	if err := Apply(&event, "positive", string(make([]byte, 1001)), time.Now()); err == nil {
		t.Fatal("expected note length error")
	}
}
