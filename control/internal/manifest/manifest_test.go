package manifest

import (
	"strings"
	"testing"
	"time"

	"ragplatform/internal/versions"
)

func TestDefaultAndSignatureAreDeterministicAndFieldBound(t *testing.T) {
	v := versions.Set{Embedding: "e1", Reranker: "r1", Generator: "g1", Prompt: "p1", Routing: "rt1"}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	base := Default(1, 0, v, now)
	if base.ManifestID != "rel_0001" || base.IndexVersion != 1 || base.CreatedAt == "" {
		t.Fatalf("unexpected default manifest: %+v", base)
	}
	signed := Signed(base)
	if len(signed.Signature) != 64 {
		t.Fatalf("signature length = %d, want 64", len(signed.Signature))
	}
	if Signed(base).Signature != signed.Signature {
		t.Fatal("signature is not deterministic")
	}
	changed := base
	changed.GeneratorModelVersion = "g2"
	if Sign(changed) == Sign(base) {
		t.Fatal("signature does not bind generator version")
	}

	applied := Apply(base, Spec{IndexVersion: 3, PromptVersion: "grounded-v2"})
	if applied.IndexVersion != 3 || applied.PromptVersion != "grounded-v2" || applied.GeneratorModelVersion != "g1" {
		t.Fatalf("unexpected applied manifest: %+v", applied)
	}
	if applied.Signature == "" || applied.Signature == signed.Signature {
		t.Fatal("apply did not re-sign the manifest")
	}
	if !strings.HasPrefix(applied.Signature, Sign(applied)) {
		t.Fatal("apply signature mismatch")
	}
}
