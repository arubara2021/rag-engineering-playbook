// Package query holds deterministic query normalization, tokenization, and the
// versioned cache-key construction for stage 05.
package query

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"

	"ragplatform/internal/contracts"
	"ragplatform/internal/versions"
)

// TokenPattern matches the Python tokenizer in rag_contracts.text.TOKEN_RE so
// sparse tokens and overlap scores agree on both sides of the boundary.
var TokenPattern = regexp.MustCompile(`[a-z0-9][a-z0-9_/-]*(?:\.[a-z0-9][a-z0-9_/-]*)*`)

func Normalize(text string) string {
	return strings.Join(strings.Fields(strings.ToLower(text)), " ")
}

func Tokenize(text string) []string {
	return TokenPattern.FindAllString(strings.ToLower(text), -1)
}

func TokenSet(text string) map[string]struct{} {
	tokens := Tokenize(text)
	set := make(map[string]struct{}, len(tokens))
	for _, token := range tokens {
		set[token] = struct{}{}
	}
	return set
}

// Stopwords mirrors rag_contracts.text.STOPWORDS so segment ranking ignores the
// same English function words as the Python ML fakes. Negations and modal
// "may" are intentionally kept.
var Stopwords = map[string]struct{}{
	"a": {}, "an": {}, "and": {}, "are": {}, "as": {}, "at": {}, "be": {},
	"been": {}, "but": {}, "by": {}, "can": {}, "could": {}, "did": {},
	"do": {}, "does": {}, "for": {}, "from": {}, "had": {}, "has": {},
	"have": {}, "how": {}, "i": {}, "if": {}, "in": {}, "into": {}, "is": {},
	"it": {}, "its": {}, "me": {}, "might": {}, "more": {}, "most": {},
	"must": {}, "my": {}, "of": {}, "on": {}, "or": {}, "our": {},
	"should": {}, "so": {}, "some": {}, "such": {}, "than": {},
	"that": {}, "the": {}, "their": {}, "them": {}, "then": {}, "there": {},
	"these": {}, "they": {}, "this": {}, "those": {}, "to": {}, "was": {},
	"we": {}, "were": {}, "what": {}, "when": {}, "where": {}, "which": {},
	"who": {}, "whom": {}, "why": {}, "will": {}, "with": {}, "would": {},
	"you": {}, "your": {},
}

// normalizeContentToken applies the same light plural stemming as
// rag_contracts.text.normalize_token.
func normalizeContentToken(token string) string {
	if len(token) > 3 && strings.HasSuffix(token, "s") && !strings.HasSuffix(token, "ss") {
		return token[:len(token)-1]
	}
	return token
}

// ContentTokens returns identifier-preserving tokens with English function
// words removed and light plural normalization applied.
func ContentTokens(text string) []string {
	tokens := Tokenize(text)
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if _, stop := Stopwords[token]; stop {
			continue
		}
		out = append(out, normalizeContentToken(token))
	}
	return out
}

// ContentTokenSet is the set form of ContentTokens.
func ContentTokenSet(text string) map[string]struct{} {
	tokens := ContentTokens(text)
	set := make(map[string]struct{}, len(tokens))
	for _, token := range tokens {
		set[token] = struct{}{}
	}
	return set
}

// CacheKey binds a cached answer to the tenant, normalized query, index
// generation, retrieval shape, and every model/prompt/policy version that can
// change the answer.
func CacheKey(tenantID, normalizedQuery string, plan contracts.QueryExecutionPlan, v versions.Set) string {
	parts := []string{
		tenantID,
		normalizedQuery,
		strconv.Itoa(plan.IndexGen),
		strconv.Itoa(plan.TopK),
		strconv.Itoa(plan.ComplexityTier),
		strconv.Itoa(plan.HopCount),
		v.Embedding,
		v.Reranker,
		v.Generator,
		v.Prompt,
		v.Routing,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}
