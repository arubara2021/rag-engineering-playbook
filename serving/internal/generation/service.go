package generation

import (
	"log"
	"net/http"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/internal/httputil"
	"ragplatform/internal/telemetry"
	"ragplatform/internal/tenancy"
)

type Service struct {
	Generator *Generator
	Metrics   *telemetry.Metrics
}

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/generate", s.handleGenerate)
}

func (s *Service) handleGenerate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var request contracts.GenerateRequest
	if err := httputil.DecodeJSON(r, &request); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tenantID, err := tenancy.Validate(request.Plan.TenantID)
	if err != nil {
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	evidenceTenant, err := tenancy.Validate(request.Evidence.TenantID)
	if err != nil {
		httputil.WriteError(w, http.StatusUnprocessableEntity, "evidence.tenant_id is required")
		return
	}
	if evidenceTenant != tenantID {
		httputil.WriteError(w, http.StatusForbidden, "tenant mismatch between plan and evidence")
		return
	}
	request.Plan.TenantID = tenantID

	response, err := s.Generator.Generate(r.Context(), request)
	if err != nil {
		log.Printf("generation failed query_id=%s tenant=%s: %v", request.Plan.QueryID, tenantID, err)
		s.Metrics.Inc("rag_generate_errors_total")
		httputil.WriteError(w, http.StatusBadGateway, "generation dependency failed")
		return
	}
	s.Metrics.Inc("rag_generate_requests_total")
	if response.Abstention {
		s.Metrics.Inc("rag_generate_abstentions_total")
	}
	s.Metrics.ObserveMs("rag_generate_duration", elapsedMs(start))
	httputil.WriteJSON(w, http.StatusOK, response)
}

func elapsedMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}
