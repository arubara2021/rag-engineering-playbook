// Package generation implements stage 07 in the walking skeleton:
// extractive grounded drafting, claim-level NLI verification, a two-tier
// escalation ladder, token budgets, and an abstention path.
//
// The draft step is a deterministic extractive generator: it selects the
// evidence segment with the strongest query-token overlap (flattening table
// rows into "Column: value" statements) and cites it verbatim. Every claim is
// then checked by the NLI service before it can be returned. Swapping in a real
// LLM only changes the drafting step; verification and contracts stay intact.
package generation

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"ragplatform/internal/contracts"
	"ragplatform/internal/query"
	"ragplatform/serving/internal/budget"
	"ragplatform/serving/internal/verify"
)

const (
	ModelTierPrimary   = "tier-1:small-skeleton"
	ModelTierEscalated = "tier-2:large-skeleton"
	DefaultMinScore    = 0.05
	abstentionAnswer   = "I don't have enough verified evidence in the indexed documents to answer that question."
)

type Generator struct {
	Verifier         *verify.Verifier
	MinEvidenceScore float64
}

type Segment struct {
	Kind      string // prose | table
	ClaimText string
	QuoteText string
}

// Generate produces a verified answer or an explicit abstention. Transport
// errors from the NLI verifier are returned so the caller can surface a 502
// rather than emitting an unchecked answer.
func (g *Generator) Generate(ctx context.Context, request contracts.GenerateRequest) (contracts.VerifiedGenerationResponse, error) {
	plan := request.Plan
	evidence := request.Evidence

	// Defense in depth: only evidence for the plan's tenant may be used.
	candidates := make([]contracts.Candidate, 0, len(evidence.Candidates))
	for _, candidate := range evidence.Candidates {
		if candidate.TenantID == plan.TenantID {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) > 2 {
		candidates = candidates[:2]
	}

	// Token budget: keep the highest-ranked candidates that fit.
	usage := contracts.TokenUsage{System: budget.SystemPromptTokens}
	budgeted := make([]contracts.Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		cost := budget.EstimateTokens(candidate.ParentText) + budget.EstimateTokens(candidate.ChildText)
		if len(budgeted) > 0 && usage.Evidence+cost > budget.EvidenceTokenBudget {
			break
		}
		budgeted = append(budgeted, candidate)
		usage.Evidence += cost
	}
	candidates = budgeted

	escalation := []string{}
	tiersUsed := []string{}
	threshold := g.MinEvidenceScore
	if threshold <= 0 {
		threshold = DefaultMinScore
	}
	topScore := evidence.TopScore
	if topScore == 0 && len(candidates) > 0 {
		topScore = candidates[0].RerankerScore
	}
	if len(candidates) == 0 || topScore < threshold {
		escalation = append(escalation, "abstain:insufficient_evidence")
		usage.Output = budget.EstimateTokens(abstentionAnswer)
		return abstain(plan, request.TraceID, escalation, tiersUsed, usage), nil
	}

	type attempt struct {
		tier        string
		candidate   int
		segmentSkip int
	}
	attempts := []attempt{{tier: ModelTierPrimary, candidate: 0, segmentSkip: 0}}
	if len(candidates) > 1 {
		attempts = append(attempts, attempt{tier: ModelTierEscalated, candidate: 1, segmentSkip: 0})
	} else {
		attempts = append(attempts, attempt{tier: ModelTierEscalated, candidate: 0, segmentSkip: 1})
	}

	queryTokens := query.ContentTokenSet(plan.OriginalQuery)
	for _, planAttempt := range attempts {
		tiersUsed = append(tiersUsed, planAttempt.tier)
		candidate := candidates[planAttempt.candidate]
		segments := SplitSegments(candidate.ChildText)
		if len(segments) == 0 {
			text := strings.TrimSpace(candidate.ChildText)
			if text == "" {
				text = strings.TrimSpace(candidate.ParentText)
			}
			segments = []Segment{{Kind: "prose", ClaimText: text, QuoteText: text}}
		}
		ranked := rankSegments(segments, queryTokens)
		if planAttempt.segmentSkip >= len(ranked) {
			escalation = append(escalation, "skipped:"+planAttempt.tier)
			continue
		}
		segment := ranked[planAttempt.segmentSkip]
		if strings.TrimSpace(segment.ClaimText) == "" || strings.TrimSpace(segment.QuoteText) == "" {
			escalation = append(escalation, "skipped:"+planAttempt.tier)
			continue
		}
		verdict, err := g.Verifier.Check(ctx, segment.QuoteText, segment.ClaimText)
		if err != nil {
			return contracts.VerifiedGenerationResponse{}, err
		}
		usage.Reasoning += budget.EstimateTokens(segment.QuoteText) + budget.EstimateTokens(segment.ClaimText)
		if !verify.Entailed(verdict) {
			escalation = append(escalation, "rejected:"+planAttempt.tier)
			continue
		}

		claim := contracts.Claim{
			ClaimID:         "clm_1",
			ClaimText:       segment.ClaimText,
			Verdict:         verdict.Verdict,
			EntailmentScore: verdict.Score,
			Citations:       []contracts.Citation{buildCitation(candidate, segment)},
		}
		claims := []contracts.Claim{claim}
		answer := buildAnswer(claims)
		usage.Output = budget.EstimateTokens(answer)
		escalation = append(escalation, "verified:"+planAttempt.tier)
		return contracts.VerifiedGenerationResponse{
			QueryID:         plan.QueryID,
			TenantID:        plan.TenantID,
			DocumentVersion: candidate.DocumentVersion,
			IndexGen:        plan.IndexGen,
			Answer:          answer,
			Claims:          claims,
			EscalationPath:  escalation,
			ModelTiersUsed:  tiersUsed,
			TokenUsage:      usage,
			Abstention:      false,
			CacheStatus:     plan.CacheStatus,
			TraceID:         request.TraceID,
		}, nil
	}

	escalation = append(escalation, "abstain:unverified")
	usage.Output = budget.EstimateTokens(abstentionAnswer)
	return abstain(plan, request.TraceID, escalation, tiersUsed, usage), nil
}

func abstain(
	plan contracts.QueryExecutionPlan,
	traceID string,
	escalation []string,
	tiersUsed []string,
	usage contracts.TokenUsage,
) contracts.VerifiedGenerationResponse {
	return contracts.VerifiedGenerationResponse{
		QueryID:        plan.QueryID,
		TenantID:       plan.TenantID,
		IndexGen:       plan.IndexGen,
		Answer:         abstentionAnswer,
		Claims:         []contracts.Claim{},
		EscalationPath: escalation,
		ModelTiersUsed: tiersUsed,
		TokenUsage:     usage,
		Abstention:     true,
		CacheStatus:    plan.CacheStatus,
		TraceID:        traceID,
	}
}

func buildAnswer(claims []contracts.Claim) string {
	parts := make([]string, 0, len(claims))
	for _, claim := range claims {
		parts = append(parts, claim.ClaimText)
	}
	return strings.Join(parts, " ")
}

func buildCitation(candidate contracts.Candidate, segment Segment) contracts.Citation {
	page := 1
	if len(candidate.PageAnchors) > 0 && candidate.PageAnchors[0] > 0 {
		page = candidate.PageAnchors[0]
	}
	var bbox *contracts.BBox
	if len(candidate.BBoxes) > 0 {
		value := candidate.BBoxes[0]
		bbox = &value
	}
	span := resolveQuoteSpan(candidate.ChildText, segment.QuoteText)
	return contracts.Citation{
		DocumentID: candidate.DocumentID,
		ChunkID:    candidate.ChunkID,
		Page:       page,
		BBox:       bbox,
		QuoteSpan:  span,
		QuoteText:  segment.QuoteText,
	}
}

// resolveQuoteSpan maps a citation quote back to byte offsets in the chunk
// payload. Table quotes combine a header row and a data row that are separated
// by a markdown separator line, so the exact quote is not contiguous; in that
// case the span covers the raw region from the header row through the data row.
func resolveQuoteSpan(text, quote string) string {
	if start := strings.Index(text, quote); start >= 0 {
		return fmt.Sprintf("%d:%d", start, start+len(quote))
	}
	lines := strings.Split(quote, "\n")
	if len(lines) > 1 {
		first := strings.TrimSpace(lines[0])
		last := strings.TrimSpace(lines[len(lines)-1])
		if first != "" && last != "" {
			if start := strings.Index(text, first); start >= 0 {
				if rel := strings.Index(text[start:], last); rel >= 0 {
					return fmt.Sprintf("%d:%d", start, start+rel+len(last))
				}
			}
		}
	}
	if line := strings.TrimSpace(lines[len(lines)-1]); line != "" {
		if start := strings.Index(text, line); start >= 0 {
			return fmt.Sprintf("%d:%d", start, start+len(line))
		}
	}
	return "0:0"
}

// SplitSegments turns a chunk payload into sentence-level and table-row-level
// units that can be individually cited.
func SplitSegments(text string) []Segment {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	segments := make([]Segment, 0, 8)
	var prose strings.Builder

	flushProse := func() {
		block := strings.TrimSpace(prose.String())
		prose.Reset()
		if block == "" {
			return
		}
		for _, sentence := range SplitSentences(block) {
			segments = append(segments, Segment{Kind: "prose", ClaimText: sentence, QuoteText: sentence})
		}
	}

	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			flushProse()
			i++
			continue
		}
		if strings.HasPrefix(line, "|") {
			flushProse()
			tableLines := make([]string, 0, 4)
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
				tableLines = append(tableLines, strings.TrimSpace(lines[i]))
				i++
			}
			segments = append(segments, parseTableBlock(tableLines)...)
			continue
		}
		prose.WriteString(line)
		prose.WriteString(" ")
		i++
	}
	flushProse()
	return segments
}

func parseTableBlock(lines []string) []Segment {
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" || isTableSeparator(line) {
			continue
		}
		cleaned = append(cleaned, line)
	}
	if len(cleaned) == 0 {
		return nil
	}
	headerLine := cleaned[0]
	headers := parseTableRow(headerLine)
	if len(cleaned) == 1 {
		return []Segment{{Kind: "table", ClaimText: headerLine, QuoteText: headerLine}}
	}
	segments := make([]Segment, 0, len(cleaned)-1)
	for _, rowLine := range cleaned[1:] {
		row := parseTableRow(rowLine)
		claim := flattenTableRow(headers, row)
		if claim == "" {
			claim = rowLine
		}
		segments = append(segments, Segment{
			Kind:      "table",
			ClaimText: claim,
			QuoteText: headerLine + "\n" + rowLine,
		})
	}
	return segments
}

func isTableSeparator(line string) bool {
	if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
		return false
	}
	hasDash := false
	for _, ch := range line {
		switch ch {
		case '|', '-', ':', ' ', '\t':
			if ch == '-' {
				hasDash = true
			}
		default:
			return false
		}
	}
	return hasDash
}

func parseTableRow(line string) []string {
	inner := strings.TrimSpace(line)
	inner = strings.TrimPrefix(inner, "|")
	inner = strings.TrimSuffix(inner, "|")
	parts := strings.Split(inner, "|")
	cells := make([]string, len(parts))
	for i, part := range parts {
		cells[i] = strings.TrimSpace(part)
	}
	return cells
}

func flattenTableRow(headers, row []string) string {
	parts := make([]string, 0, len(headers))
	for i, header := range headers {
		if i >= len(row) || strings.TrimSpace(row[i]) == "" {
			continue
		}
		parts = append(parts, header+": "+row[i])
	}
	return strings.Join(parts, "; ")
}

// SplitSentences splits prose at sentence boundaries using a small,
// deterministic state machine. It avoids splitting decimals (99.95) and
// lowercase continuations (Acme Cloud Inc. and ...).
func SplitSentences(text string) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	runes := []rune(trimmed)
	sentences := make([]string, 0, 4)
	start := 0
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if ch != '.' && ch != '!' && ch != '?' {
			continue
		}
		j := i + 1
		for j < len(runes) && (runes[j] == ' ' || runes[j] == '\t' || runes[j] == '\n') {
			j++
		}
		if j >= len(runes) || j == i+1 {
			continue
		}
		next := runes[j]
		boundary := unicode.IsUpper(next)
		if (next == '"' || next == '\'' || next == '(') && j+1 < len(runes) && unicode.IsUpper(runes[j+1]) {
			boundary = true
		}
		if !boundary {
			continue
		}
		sentence := strings.TrimSpace(string(runes[start : i+1]))
		if sentence != "" {
			sentences = append(sentences, sentence)
		}
		start = j
		i = j - 1
	}
	tail := strings.TrimSpace(string(runes[start:]))
	if tail != "" {
		sentences = append(sentences, tail)
	}
	return sentences
}

func rankSegments(segments []Segment, queryTokens map[string]struct{}) []Segment {
	type scored struct {
		segment  Segment
		matched  int
		coverage float64
		order    int
	}
	items := make([]scored, 0, len(segments))
	for i, segment := range segments {
		tokens := query.ContentTokenSet(segment.ClaimText)
		matched := 0
		for token := range queryTokens {
			if _, ok := tokens[token]; ok {
				matched++
			}
		}
		coverage := 0.0
		if len(queryTokens) > 0 {
			coverage = float64(matched) / float64(len(queryTokens))
		}
		items = append(items, scored{segment: segment, matched: matched, coverage: coverage, order: i})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].matched != items[j].matched {
			return items[i].matched > items[j].matched
		}
		if items[i].coverage != items[j].coverage {
			return items[i].coverage > items[j].coverage
		}
		return items[i].order < items[j].order
	})
	out := make([]Segment, len(items))
	for i, item := range items {
		out[i] = item.segment
	}
	return out
}
