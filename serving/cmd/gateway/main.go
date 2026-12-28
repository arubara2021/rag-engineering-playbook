package main

import (
	"log"
	"time"

	"ragplatform/internal/httputil"
	"ragplatform/internal/servicehost"
	"ragplatform/internal/telemetry"
	"ragplatform/internal/versions"
	"ragplatform/serving/internal/cache"
	"ragplatform/serving/internal/gateway"
	"ragplatform/serving/internal/router"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	timeout := time.Duration(servicehost.EnvInt("HTTP_TIMEOUT_SECONDS", 20)) * time.Second
	metrics := telemetry.New("gateway")
	cacheTTL := time.Duration(servicehost.EnvInt("CACHE_TTL_SECONDS", 300)) * time.Second
	handler := &gateway.Handler{
		Retrieval:       httputil.NewJSONClient("retrieval", servicehost.Env("RETRIEVAL_URL", "http://127.0.0.1:8081"), timeout),
		Orchestrator:    httputil.NewJSONClient("orchestrator", servicehost.Env("ORCHESTRATOR_URL", "http://127.0.0.1:8082"), timeout),
		Control:         httputil.NewJSONClient("control-api", servicehost.Env("CONTROL_URL", "http://127.0.0.1:8083"), 3*time.Second),
		Cache:           cache.New(cacheTTL, servicehost.EnvInt("CACHE_MAX_ENTRIES", 2048)),
		Router:          router.New(),
		Versions:        versions.FromEnv(),
		Metrics:         metrics,
		DefaultIndexGen: servicehost.EnvInt("INDEX_GEN", 1),
	}
	if err := servicehost.Run(servicehost.Spec{
		Name:     "gateway",
		Addr:     servicehost.Env("GATEWAY_ADDR", ":8080"),
		Metrics:  metrics,
		Register: handler.Register,
	}); err != nil {
		log.Fatal(err)
	}
}
