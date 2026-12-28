// Package canary tracks staged index rollouts and instant rollback state.
package canary

import (
	"errors"
	"fmt"

	"ragplatform/internal/contracts"
)

var DefaultRings = []float64{0.1, 1, 10, 50, 100}

type RolloutState struct {
	Plan                 contracts.RolloutPlan `json:"plan"`
	PreviousIndexVersion int                   `json:"previous_index_version"`
	RingIndex            int                   `json:"ring_index"`
}

func New(current, target int, rings []float64, rollbackSeconds int) (RolloutState, error) {
	if target <= current {
		return RolloutState{}, fmt.Errorf("target index version %d must exceed current version %d", target, current)
	}
	resolved := rings
	if len(resolved) == 0 {
		resolved = append([]float64(nil), DefaultRings...)
	}
	previous := 0.0
	for _, ring := range resolved {
		if ring <= 0 || ring > 100 {
			return RolloutState{}, fmt.Errorf("ring percentage %v must be in (0, 100]", ring)
		}
		if ring < previous {
			return RolloutState{}, errors.New("ring percentages must be non-decreasing")
		}
		previous = ring
	}
	if rollbackSeconds <= 0 {
		rollbackSeconds = 60
	}
	plan := contracts.RolloutPlan{
		CurrentIndexVersion: current,
		TargetIndexVersion:  target,
		Rings:               append([]float64(nil), resolved...),
		RollbackSeconds:     rollbackSeconds,
		Status:              "planned",
	}
	return RolloutState{Plan: plan, PreviousIndexVersion: current, RingIndex: 0}, nil
}

func Advance(state *RolloutState) error {
	if state == nil {
		return errors.New("no rollout in progress")
	}
	switch state.Plan.Status {
	case "planned", "in_progress":
	case "rolled_back":
		return errors.New("rollout was rolled back and cannot advance")
	case "completed":
		return errors.New("rollout already completed")
	default:
		return fmt.Errorf("rollout in status %q cannot advance", state.Plan.Status)
	}
	last := len(state.Plan.Rings) - 1
	if state.RingIndex >= last {
		state.RingIndex = last
		state.Plan.CurrentIndexVersion = state.Plan.TargetIndexVersion
		state.Plan.Status = "completed"
		return nil
	}
	state.RingIndex++
	state.Plan.Status = "in_progress"
	if state.RingIndex == last {
		state.Plan.CurrentIndexVersion = state.Plan.TargetIndexVersion
		state.Plan.Status = "completed"
	}
	return nil
}

func Rollback(state *RolloutState) error {
	if state == nil {
		return errors.New("no rollout in progress")
	}
	if state.Plan.Status == "rolled_back" {
		return errors.New("rollout already rolled back")
	}
	state.Plan.Status = "rolled_back"
	state.Plan.CurrentIndexVersion = state.PreviousIndexVersion
	return nil
}

// CurrentRingPercent reports the traffic percentage currently being served.
func CurrentRingPercent(state *RolloutState) float64 {
	if state == nil || len(state.Plan.Rings) == 0 {
		return 0
	}
	index := state.RingIndex
	if index >= len(state.Plan.Rings) {
		index = len(state.Plan.Rings) - 1
	}
	if index < 0 {
		return 0
	}
	return state.Plan.Rings[index]
}
