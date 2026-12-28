// Package versions holds the default version identifiers that make up a
// cache key and a release manifest.
package versions

import "os"

type Set struct {
	Embedding string
	Reranker  string
	Generator string
	Prompt    string
	Routing   string
}

func FromEnv() Set {
	return Set{
		Embedding: env("EMBEDDING_MODEL_VERSION", "hash-embed-256@v1"),
		Reranker:  env("RERANKER_MODEL_VERSION", "token-overlap@v1"),
		Generator: env("GENERATOR_MODEL_VERSION", "template-generator@v1"),
		Prompt:    env("PROMPT_VERSION", "grounded-v1"),
		Routing:   env("ROUTING_POLICY_VERSION", "router-v1"),
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
