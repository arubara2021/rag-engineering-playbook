package canary

import (
	"testing"
)

func TestNewValidatesRolloutInputs(t *testing.T) {
	if _, err := New(2, 2, nil, 60); err == nil {
		t.Fatal("expected error when target <= current")
	}
	if _, err := New(1, 2, []float64{10, 5}, 60); err == nil {
		t.Fatal("expected error for decreasing rings")
	}
	if _, err := New(1, 2, []float64{0, 10}, 60); err == nil {
		t.Fatal("expected error for zero ring")
	}
	state, err := New(1, 2, nil, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(state.Plan.Rings) != len(DefaultRings) || state.Plan.RollbackSeconds != 60 || state.Plan.Status != "planned" {
		t.Fatalf("unexpected defaults: %+v", state.Plan)
	}
}

func TestAdvanceAndRollbackLifecycle(t *testing.T) {
	state, err := New(1, 2, []float64{10, 50, 100}, 30)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if err := Advance(&state); err != nil {
		t.Fatalf("advance 1: %v", err)
	}
	if state.Plan.Status != "in_progress" || state.Plan.CurrentIndexVersion != 1 || CurrentRingPercent(&state) != 50 {
		t.Fatalf("after advance 1: %+v", state)
	}
	if err := Advance(&state); err != nil {
		t.Fatalf("advance 2: %v", err)
	}
	if state.Plan.Status != "completed" || state.Plan.CurrentIndexVersion != 2 || CurrentRingPercent(&state) != 100 {
		t.Fatalf("after advance 2: %+v", state)
	}
	if err := Advance(&state); err == nil {
		t.Fatal("advancing a completed rollout should fail")
	}

	if err := Rollback(&state); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if state.Plan.Status != "rolled_back" || state.Plan.CurrentIndexVersion != 1 {
		t.Fatalf("after rollback: %+v", state)
	}
	if err := Rollback(&state); err == nil {
		t.Fatal("double rollback should fail")
	}
	if err := Advance(&state); err == nil {
		t.Fatal("advancing a rolled-back rollout should fail")
	}
}
