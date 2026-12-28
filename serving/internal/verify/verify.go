// Package verify runs claim-level NLI verification against cited evidence.
package verify

import (
	"context"
	"fmt"

	"ragplatform/serving/internal/clients"
)

type Result struct {
	Verdict string
	Score   float64
}

type Verifier struct {
	ML *clients.MLClient
}

// Check asks the NLI model whether the premise (cited quote) entails the
// hypothesis (claim text). Transport errors are returned, not silently treated
// as unverified: a broken verifier must not yield a confident answer.
func (v *Verifier) Check(ctx context.Context, premise, hypothesis string) (Result, error) {
	response, err := v.ML.NLI(ctx, premise, hypothesis)
	if err != nil {
		return Result{}, fmt.Errorf("nli verification: %w", err)
	}
	switch response.Verdict {
	case "entailed", "neutral", "contradicted":
	default:
		return Result{}, fmt.Errorf("nli verification: unexpected verdict %q", response.Verdict)
	}
	return Result{Verdict: response.Verdict, Score: response.Score}, nil
}

func Entailed(result Result) bool {
	return result.Verdict == "entailed"
}
