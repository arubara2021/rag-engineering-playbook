// Package manifest builds and signs immutable ReleaseManifest records.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/internal/versions"
)

type Spec struct {
	IndexVersion          int    `json:"index_version"`
	EmbeddingModelVersion string `json:"embedding_model_version"`
	RerankerVersion       string `json:"reranker_version"`
	GeneratorModelVersion string `json:"generator_model_version"`
	PromptVersion         string `json:"prompt_version"`
	RoutingPolicyVersion  string `json:"routing_policy_version"`
}

func Default(seq, indexVersion int, v versions.Set, now time.Time) contracts.ReleaseManifest {
	if indexVersion <= 0 {
		indexVersion = 1
	}
	return contracts.ReleaseManifest{
		ManifestID:            fmt.Sprintf("rel_%04d", seq),
		CreatedAt:             now.UTC().Format(time.RFC3339Nano),
		IndexVersion:          indexVersion,
		EmbeddingModelVersion: v.Embedding,
		RerankerVersion:       v.Reranker,
		GeneratorModelVersion: v.Generator,
		PromptVersion:         v.Prompt,
		RoutingPolicyVersion:  v.Routing,
	}
}

// Sign computes the deterministic digest of every release-defining field.
func Sign(m contracts.ReleaseManifest) string {
	parts := []string{
		m.ManifestID,
		m.CreatedAt,
		strconv.Itoa(m.IndexVersion),
		m.EmbeddingModelVersion,
		m.RerankerVersion,
		m.GeneratorModelVersion,
		m.PromptVersion,
		m.RoutingPolicyVersion,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}

// Signed returns a copy of the manifest with its Signature populated.
func Signed(m contracts.ReleaseManifest) contracts.ReleaseManifest {
	m.Signature = Sign(m)
	return m
}

// Apply overlays non-empty spec fields onto a base manifest and signs it.
func Apply(base contracts.ReleaseManifest, spec Spec) contracts.ReleaseManifest {
	if spec.IndexVersion > 0 {
		base.IndexVersion = spec.IndexVersion
	}
	if spec.EmbeddingModelVersion != "" {
		base.EmbeddingModelVersion = spec.EmbeddingModelVersion
	}
	if spec.RerankerVersion != "" {
		base.RerankerVersion = spec.RerankerVersion
	}
	if spec.GeneratorModelVersion != "" {
		base.GeneratorModelVersion = spec.GeneratorModelVersion
	}
	if spec.PromptVersion != "" {
		base.PromptVersion = spec.PromptVersion
	}
	if spec.RoutingPolicyVersion != "" {
		base.RoutingPolicyVersion = spec.RoutingPolicyVersion
	}
	return Signed(base)
}
