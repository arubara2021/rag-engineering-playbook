package main

import (
	"log"
	"time"

	"ragplatform/control/internal/api"
	"ragplatform/control/internal/state"
	"ragplatform/internal/servicehost"
	"ragplatform/internal/telemetry"
	"ragplatform/internal/versions"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	store, err := state.Open(servicehost.Env("CONTROL_STATE_FILE", "data/control/state.json"))
	if err != nil {
		log.Fatalf("open control state: %v", err)
	}
	metrics := telemetry.New("control-api")
	handler := api.New(api.Config{
		Store:        store,
		Versions:     versions.FromEnv(),
		Metrics:      metrics,
		GatewayURL:   servicehost.Env("GATEWAY_URL", "http://127.0.0.1:8080"),
		IngestionURL: servicehost.Env("INGESTION_URL", "http://127.0.0.1:8084"),
		GoldenDir:    servicehost.Env("EVAL_GOLDEN_DIR", "eval/golden"),
		HTTPTimeout:  time.Duration(servicehost.EnvInt("GATE_TIMEOUT_SECONDS", 30)) * time.Second,
	})
	if err := handler.EnsureDefaultManifest(servicehost.EnvInt("INDEX_VERSION", 1)); err != nil {
		log.Fatalf("bootstrap release manifest: %v", err)
	}
	if err := servicehost.Run(servicehost.Spec{
		Name:     "control-api",
		Addr:     servicehost.Env("CONTROL_ADDR", ":8083"),
		Metrics:  metrics,
		Register: handler.Register,
	}); err != nil {
		log.Fatal(err)
	}
}
