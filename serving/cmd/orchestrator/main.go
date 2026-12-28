package main

import (
	"log"
	"time"

	"ragplatform/internal/servicehost"
	"ragplatform/internal/telemetry"
	"ragplatform/serving/internal/clients"
	"ragplatform/serving/internal/generation"
	"ragplatform/serving/internal/verify"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	timeout := time.Duration(servicehost.EnvInt("HTTP_TIMEOUT_SECONDS", 15)) * time.Second
	metrics := telemetry.New("orchestrator")
	ml := clients.NewMLClient(servicehost.Env("ML_API_URL", "http://127.0.0.1:8085"), timeout)
	generator := &generation.Generator{
		Verifier:         &verify.Verifier{ML: ml},
		MinEvidenceScore: servicehost.EnvFloat("MIN_EVIDENCE_SCORE", generation.DefaultMinScore),
	}
	service := &generation.Service{Generator: generator, Metrics: metrics}
	if err := servicehost.Run(servicehost.Spec{
		Name:     "orchestrator",
		Addr:     servicehost.Env("ORCHESTRATOR_ADDR", ":8082"),
		Metrics:  metrics,
		Register: service.Register,
	}); err != nil {
		log.Fatal(err)
	}
}
