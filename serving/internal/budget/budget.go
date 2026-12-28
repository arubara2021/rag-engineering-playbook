// Package budget bounds prompt and generation token usage for the orchestrator.
package budget

import "unicode/utf8"

const (
	// SystemPromptTokens is the fixed instruction budget for the skeleton prompt.
	SystemPromptTokens = 140
	// EvidenceTokenBudget caps evidence text forwarded into the generator.
	EvidenceTokenBudget = 6000
)

// EstimateTokens mirrors rag_contracts.text.estimate_tokens (char/4 estimate).
func EstimateTokens(text string) int {
	n := utf8.RuneCountInString(text)
	estimate := (n + 3) / 4
	if estimate < 1 {
		return 1
	}
	return estimate
}
