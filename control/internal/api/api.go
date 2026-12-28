// Package api exposes the stage-08 control plane over HTTP: release manifests,
// gate runs, trace lookup, feedback capture, and rollout control.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"ragplatform/control/internal/attribution"
	"ragplatform/control/internal/canary"
	"ragplatform/control/internal/feedback"
	"ragplatform/control/internal/gates"
	"ragplatform/control/internal/manifest"
	"ragplatform/control/internal/state"
	"ragplatform/internal/contracts"
	"ragplatform/internal/httputil"
	"ragplatform/internal/telemetry"
	"ragplatform/internal/tenancy"
	"ragplatform/internal/versions"
)

type Config struct {
	Store        *state.Store
	Versions     versions.Set
	Metrics      *telemetry.Metrics
	GatewayURL   string
	IngestionURL string
	GoldenDir    string
	HTTPTimeout  time.Duration
}

type API struct {
	cfg Config
}

func New(cfg Config) *API {
	if cfg.Metrics == nil {
		cfg.Metrics = telemetry.New("control-api")
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 30 * time.Second
	}
	return &API{cfg: cfg}
}

var (
	errNotFound = errors.New("not found")
	errConflict = errors.New("conflict")
	errInvalid  = errors.New("invalid request")
)

type rolloutView struct {
	contracts.RolloutPlan
	RingIndex   int     `json:"ring_index"`
	RingPercent float64 `json:"ring_percent"`
}

func newRolloutView(st canary.RolloutState) rolloutView {
	return rolloutView{
		RolloutPlan: st.Plan,
		RingIndex:   st.RingIndex,
		RingPercent: canary.CurrentRingPercent(&st),
	}
}

func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/releases/current", a.handleCurrentRelease)
	mux.HandleFunc("GET /v1/releases", a.handleListReleases)
	mux.HandleFunc("POST /v1/releases", a.handleCreateRelease)
	mux.HandleFunc("POST /v1/gates/run", a.handleRunGates)
	mux.HandleFunc("GET /v1/gates/latest", a.handleLatestGate)
	mux.HandleFunc("POST /v1/traces", a.handlePostTrace)
	mux.HandleFunc("GET /v1/traces/{id}", a.handleGetTrace)
	mux.HandleFunc("POST /v1/traces/{id}/feedback", a.handleFeedback)
	mux.HandleFunc("GET /v1/rollout", a.handleGetRollout)
	mux.HandleFunc("POST /v1/rollout", a.handlePlanRollout)
	mux.HandleFunc("POST /v1/rollout/advance", a.handleAdvanceRollout)
	mux.HandleFunc("POST /v1/rollout/rollback", a.handleRollbackRollout)
}

// EnsureDefaultManifest bootstraps the initial release manifest on first start.
func (a *API) EnsureDefaultManifest(indexVersion int) error {
	return a.cfg.Store.Update(func(data *state.Data) error {
		if data.Current != nil {
			return nil
		}
		seq := data.NextReleaseSeq
		if seq <= 0 {
			seq = 1
		}
		created := manifest.Signed(manifest.Default(seq, indexVersion, a.cfg.Versions, time.Now()))
		data.Current = &created
		data.Releases = append(data.Releases, created)
		data.NextReleaseSeq = seq + 1
		return nil
	})
}

func (a *API) handleCurrentRelease(w http.ResponseWriter, _ *http.Request) {
	var current *contracts.ReleaseManifest
	a.cfg.Store.View(func(data *state.Data) {
		if data.Current != nil {
			copied := *data.Current
			current = &copied
		}
	})
	if current == nil {
		httputil.WriteError(w, http.StatusNotFound, "no release manifest registered")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, current)
}

func (a *API) handleListReleases(w http.ResponseWriter, _ *http.Request) {
	releases := []contracts.ReleaseManifest{}
	a.cfg.Store.View(func(data *state.Data) {
		releases = append(releases, data.Releases...)
	})
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"releases": releases})
}

func (a *API) handleCreateRelease(w http.ResponseWriter, r *http.Request) {
	var spec manifest.Spec
	if err := httputil.DecodeJSON(r, &spec); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	var created contracts.ReleaseManifest
	err := a.cfg.Store.Update(func(data *state.Data) error {
		seq := data.NextReleaseSeq
		if seq <= 0 {
			seq = len(data.Releases) + 1
		}
		base := manifest.Default(seq, spec.IndexVersion, a.cfg.Versions, time.Now())
		if spec.IndexVersion <= 0 && data.Current != nil {
			base.IndexVersion = data.Current.IndexVersion
		}
		created = manifest.Apply(base, spec)
		copied := created
		data.Current = &copied
		data.Releases = append(data.Releases, created)
		data.NextReleaseSeq = seq + 1
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, created)
}

func (a *API) handleRunGates(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Ingest *bool `json:"ingest"`
	}
	if err := decodeOptionalJSON(r, &request); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	ingest := a.cfg.IngestionURL != ""
	if request.Ingest != nil {
		ingest = *request.Ingest
	}
	runner := gates.NewRunner(a.cfg.GatewayURL, a.cfg.IngestionURL, a.cfg.GoldenDir, a.cfg.HTTPTimeout)
	runner.Ingest = ingest
	summary, err := runner.Run(r.Context())
	a.cfg.Metrics.Inc("rag_gate_runs_total")
	if err != nil {
		log.Printf("gate run failed: %v", err)
		a.cfg.Metrics.Inc("rag_gate_errors_total")
		httputil.WriteError(w, http.StatusBadGateway, "gate run failed: "+err.Error())
		return
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "encode gate summary")
		return
	}
	if err := a.cfg.Store.Update(func(data *state.Data) error {
		data.LastGate = raw
		return nil
	}); err != nil {
		log.Printf("persist gate summary failed: %v", err)
		httputil.WriteError(w, http.StatusInternalServerError, "persist gate summary")
		return
	}
	if summary.Passed {
		a.cfg.Metrics.Inc("rag_gate_passes_total")
	} else {
		a.cfg.Metrics.Inc("rag_gate_failures_total")
	}
	httputil.WriteJSON(w, http.StatusOK, summary)
}

func (a *API) handleLatestGate(w http.ResponseWriter, _ *http.Request) {
	var raw json.RawMessage
	a.cfg.Store.View(func(data *state.Data) {
		raw = append(raw, data.LastGate...)
	})
	if len(raw) == 0 {
		httputil.WriteError(w, http.StatusNotFound, "no gate run recorded")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (a *API) handlePostTrace(w http.ResponseWriter, r *http.Request) {
	var event contracts.ControlTraceEvent
	if err := httputil.DecodeJSON(r, &event); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	event.TraceID = strings.TrimSpace(event.TraceID)
	if event.TraceID == "" {
		httputil.WriteError(w, http.StatusUnprocessableEntity, "trace_id is required")
		return
	}
	tenantID, err := tenancy.Validate(event.TenantID)
	if err != nil {
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	event.TenantID = tenantID

	manifestID := ""
	a.cfg.Store.View(func(data *state.Data) {
		if data.Current != nil {
			manifestID = data.Current.ManifestID
		}
	})
	attribution.Enrich(&event, manifestID, time.Now())
	if err := a.cfg.Store.Update(func(data *state.Data) error {
		a.cfg.Store.PutTrace(data, event)
		return nil
	}); err != nil {
		writeStoreError(w, err)
		return
	}
	a.cfg.Metrics.Inc("rag_traces_ingested_total")
	httputil.WriteJSON(w, http.StatusOK, event)
}

func (a *API) handleGetTrace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var event *contracts.ControlTraceEvent
	a.cfg.Store.View(func(data *state.Data) {
		if stored, ok := data.Traces[id]; ok {
			copied := stored
			event = &copied
		}
	})
	if event == nil {
		httputil.WriteError(w, http.StatusNotFound, "trace not found")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, event)
}

func (a *API) handleFeedback(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var request struct {
		Verdict string `json:"verdict"`
		Note    string `json:"note"`
	}
	if err := httputil.DecodeJSON(r, &request); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	var updated contracts.ControlTraceEvent
	err := a.cfg.Store.Update(func(data *state.Data) error {
		stored, ok := data.Traces[id]
		if !ok {
			return fmt.Errorf("%w: trace %s", errNotFound, id)
		}
		if err := feedback.Apply(&stored, request.Verdict, request.Note, time.Now()); err != nil {
			return fmt.Errorf("%w: %v", errInvalid, err)
		}
		a.cfg.Store.PutTrace(data, stored)
		updated = stored
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	a.cfg.Metrics.Inc("rag_feedback_total")
	httputil.WriteJSON(w, http.StatusOK, updated)
}

func (a *API) handleGetRollout(w http.ResponseWriter, _ *http.Request) {
	var view *rolloutView
	a.cfg.Store.View(func(data *state.Data) {
		if data.Rollout != nil {
			copied := newRolloutView(*data.Rollout)
			view = &copied
		}
	})
	if view == nil {
		httputil.WriteError(w, http.StatusNotFound, "no rollout recorded")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, view)
}

func (a *API) handlePlanRollout(w http.ResponseWriter, r *http.Request) {
	var request struct {
		TargetIndexVersion int       `json:"target_index_version"`
		Rings              []float64 `json:"rings"`
		RollbackSeconds    int       `json:"rollback_seconds"`
	}
	if err := httputil.DecodeJSON(r, &request); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	var view rolloutView
	err := a.cfg.Store.Update(func(data *state.Data) error {
		if data.Rollout != nil && (data.Rollout.Plan.Status == "planned" || data.Rollout.Plan.Status == "in_progress") {
			return fmt.Errorf("%w: rollout already in progress", errConflict)
		}
		current := 1
		if data.Current != nil && data.Current.IndexVersion > current {
			current = data.Current.IndexVersion
		}
		if data.Rollout != nil && data.Rollout.Plan.CurrentIndexVersion > current {
			current = data.Rollout.Plan.CurrentIndexVersion
		}
		next, err := canary.New(current, request.TargetIndexVersion, request.Rings, request.RollbackSeconds)
		if err != nil {
			return fmt.Errorf("%w: %v", errInvalid, err)
		}
		copied := next
		data.Rollout = &copied
		view = newRolloutView(next)
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, view)
}

func (a *API) handleAdvanceRollout(w http.ResponseWriter, _ *http.Request) {
	var view rolloutView
	err := a.cfg.Store.Update(func(data *state.Data) error {
		if data.Rollout == nil {
			return fmt.Errorf("%w: no rollout recorded", errNotFound)
		}
		if err := canary.Advance(data.Rollout); err != nil {
			return fmt.Errorf("%w: %v", errConflict, err)
		}
		view = newRolloutView(*data.Rollout)
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, view)
}

func (a *API) handleRollbackRollout(w http.ResponseWriter, _ *http.Request) {
	var view rolloutView
	err := a.cfg.Store.Update(func(data *state.Data) error {
		if data.Rollout == nil {
			return fmt.Errorf("%w: no rollout recorded", errNotFound)
		}
		if err := canary.Rollback(data.Rollout); err != nil {
			return fmt.Errorf("%w: %v", errConflict, err)
		}
		view = newRolloutView(*data.Rollout)
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, view)
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotFound):
		httputil.WriteError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errConflict):
		httputil.WriteError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errInvalid):
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		log.Printf("control-api state error: %v", err)
		httputil.WriteError(w, http.StatusInternalServerError, "control state error")
	}
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}
