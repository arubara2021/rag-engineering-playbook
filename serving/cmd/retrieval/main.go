package main

import (
	"log"
	"time"

	"ragplatform/internal/servicehost"
	"ragplatform/internal/telemetry"
	"ragplatform/serving/internal/clients"
	"ragplatform/serving/internal/index"
	"ragplatform/serving/internal/retrieval"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	timeout := time.Duration(servicehost.EnvInt("HTTP_TIMEOUT_SECONDS", 15)) * time.Second
	metrics := telemetry.New("retrieval")
	store := index.Build(index.Config{
		Backend:          servicehost.Env("INDEX_BACKEND", "file"),
		IndexFile:        servicehost.Env("INDEX_FILE", "data/index.json"),
		QdrantURL:        servicehost.Env("QDRANT_URL", "http://127.0.0.1:6333"),
		QdrantCollection: servicehost.Env("QDRANT_COLLECTION", "rag_chunks"),
		IndexGen:         servicehost.EnvInt("INDEX_GEN", 1),
		Timeout:          timeout,
	})
	service := &retrieval.Service{
		Store:   store,
		ML:      clients.NewMLClient(servicehost.Env("ML_API_URL", "http://127.0.0.1:8085"), timeout),
		Metrics: metrics,
	}
	if err := servicehost.Run(servicehost.Spec{
		Name:     "retrieval",
		Addr:     servicehost.Env("RETRIEVAL_ADDR", ":8081"),
		Metrics:  metrics,
		Register: service.Register,
	}); err != nil {
		log.Fatal(err)
	}
}
