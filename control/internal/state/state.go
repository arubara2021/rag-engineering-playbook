// Package state persists control-plane data (releases, traces, gate summaries,
// rollout state) to a single JSON file with atomic replacement.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"ragplatform/control/internal/canary"
	"ragplatform/internal/contracts"
)

const maxStoredTraces = 500

type Data struct {
	Current        *contracts.ReleaseManifest             `json:"current,omitempty"`
	Releases       []contracts.ReleaseManifest            `json:"releases"`
	NextReleaseSeq int                                    `json:"next_release_seq"`
	Traces         map[string]contracts.ControlTraceEvent `json:"traces"`
	TraceOrder     []string                               `json:"trace_order"`
	LastGate       json.RawMessage                        `json:"last_gate,omitempty"`
	Rollout        *canary.RolloutState                   `json:"rollout,omitempty"`
}

type Store struct {
	mu   sync.RWMutex
	path string
	data Data
}

func Open(path string) (*Store, error) {
	store := &Store{
		path: path,
		data: Data{
			Releases:       []contracts.ReleaseManifest{},
			NextReleaseSeq: 1,
			Traces:         map[string]contracts.ControlTraceEvent{},
			TraceOrder:     []string{},
		},
	}
	if path == "" {
		return store, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read control state: %w", err)
	}
	if err := json.Unmarshal(raw, &store.data); err != nil {
		return nil, fmt.Errorf("parse control state %s: %w", path, err)
	}
	if store.data.Traces == nil {
		store.data.Traces = map[string]contracts.ControlTraceEvent{}
	}
	if store.data.Releases == nil {
		store.data.Releases = []contracts.ReleaseManifest{}
	}
	if store.data.TraceOrder == nil {
		store.data.TraceOrder = []string{}
	}
	if store.data.NextReleaseSeq <= 0 {
		store.data.NextReleaseSeq = len(store.data.Releases) + 1
	}
	return store, nil
}

// View runs fn against the current data under a read lock. fn must not mutate
// the data or retain pointers after returning.
func (s *Store) View(fn func(*Data)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(&s.data)
}

// Update runs fn under a write lock and persists the result atomically.
func (s *Store) Update(fn func(*Data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := fn(&s.data); err != nil {
		return err
	}
	return s.persistLocked()
}

func (s *Store) persistLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("encode control state: %w", err)
	}
	temp := s.path + ".tmp"
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		return fmt.Errorf("write control state: %w", err)
	}
	if err := os.Rename(temp, s.path); err != nil {
		return fmt.Errorf("replace control state: %w", err)
	}
	return nil
}

// PutTrace stores a trace event in data (callers hold the write lock via
// Update) and bounds the history to maxStoredTraces.
func (s *Store) PutTrace(data *Data, event contracts.ControlTraceEvent) {
	if _, exists := data.Traces[event.TraceID]; !exists {
		data.TraceOrder = append(data.TraceOrder, event.TraceID)
	}
	data.Traces[event.TraceID] = event
	for len(data.TraceOrder) > maxStoredTraces {
		oldest := data.TraceOrder[0]
		data.TraceOrder = data.TraceOrder[1:]
		delete(data.Traces, oldest)
	}
}
