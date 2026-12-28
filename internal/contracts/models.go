// Package contracts defines the Go wire models shared by every Go binary.
//
// Field names and JSON tags mirror contracts/python/rag_contracts/models.py and
// contracts/proto/rag/v1/*.proto exactly, so the same payloads cross the
// Python and Go boundary without translation.
package contracts

// --------------------------------------------------------------------------- //
// Common
// --------------------------------------------------------------------------- //

type BBox struct {
	X0 float64 `json:"x0"`
	Y0 float64 `json:"y0"`
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
}

type TokenSpan struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type TokenUsage struct {
	System    int `json:"system"`
	Evidence  int `json:"evidence"`
	Reasoning int `json:"reasoning"`
	Output    int `json:"output"`
}

// --------------------------------------------------------------------------- //
// Stored index records
// --------------------------------------------------------------------------- //

type ParentUnit struct {
	ParentID        string   `json:"parent_id"`
	TenantID        string   `json:"tenant_id"`
	DocumentID      string   `json:"document_id"`
	DocumentVersion int      `json:"document_version"`
	IndexGen        int      `json:"index_gen"`
	HeadingPath     []string `json:"heading_path"`
	Text            string   `json:"text"`
	PageAnchors     []int    `json:"page_anchors"`
	BBoxes          []BBox   `json:"bboxes"`
	Modality        string   `json:"modality"`
}

type ChunkUnit struct {
	ChunkID         string    `json:"chunk_id"`
	ParentID        string    `json:"parent_id"`
	TenantID        string    `json:"tenant_id"`
	DocumentID      string    `json:"document_id"`
	DocumentVersion int       `json:"document_version"`
	IndexGen        int       `json:"index_gen"`
	Modality        string    `json:"modality"`
	ChildIndex      int       `json:"child_index"`
	TokenSpan       TokenSpan `json:"token_span"`
	IndexText       string    `json:"index_text"`
	PayloadText     string    `json:"payload_text"`
	PageAnchors     []int     `json:"page_anchors"`
	BBoxes          []BBox    `json:"bboxes"`
}

type IndexedChunk struct {
	Chunk         ChunkUnit  `json:"chunk"`
	Parent        ParentUnit `json:"parent"`
	DenseVector   []float64  `json:"dense_vector"`
	SparseIndices []int      `json:"sparse_indices"`
	SparseValues  []float64  `json:"sparse_values"`
}

type IndexSnapshot struct {
	IndexGen  int                   `json:"index_gen"`
	UpdatedAt string                `json:"updated_at"`
	Documents map[string]any        `json:"documents"`
	Chunks    []IndexedChunk        `json:"chunks"`
	Parents   map[string]ParentUnit `json:"parents"`
}

// --------------------------------------------------------------------------- //
// Stage 05 — Query routing
// --------------------------------------------------------------------------- //

type QueryRequest struct {
	TenantID     string           `json:"tenant_id"`
	Query        string           `json:"query"`
	Conversation []map[string]any `json:"conversation,omitempty"`
	TopK         *int             `json:"top_k,omitempty"`
}

type QueryExecutionPlan struct {
	QueryID            string   `json:"query_id"`
	TenantID           string   `json:"tenant_id"`
	OriginalQuery      string   `json:"original_query"`
	TransformedQueries []string `json:"transformed_queries"`
	CacheStatus        string   `json:"cache_status"`
	ComplexityTier     int      `json:"complexity_tier"`
	TopK               int      `json:"top_k"`
	MMRLambda          float64  `json:"mmr_lambda"`
	HopCount           int      `json:"hop_count"`
	DenseWeight        float64  `json:"dense_weight"`
	SparseWeight       float64  `json:"sparse_weight"`
	FallbackPolicy     string   `json:"fallback_policy"`
	IndexGen           int      `json:"index_gen"`
}

// --------------------------------------------------------------------------- //
// Stage 06 — Hybrid retrieval
// --------------------------------------------------------------------------- //

type Candidate struct {
	ChunkID            string   `json:"chunk_id"`
	ParentID           string   `json:"parent_id"`
	TenantID           string   `json:"tenant_id"`
	DocumentID         string   `json:"document_id"`
	DocumentVersion    int      `json:"document_version"`
	IndexGen           int      `json:"index_gen"`
	DenseRank          *int     `json:"dense_rank"`
	SparseRank         *int     `json:"sparse_rank"`
	RRFScore           float64  `json:"rrf_score"`
	RerankerScore      float64  `json:"reranker_score"`
	Modality           string   `json:"modality"`
	ChildText          string   `json:"child_text"`
	ParentText         string   `json:"parent_text"`
	PageAnchors        []int    `json:"page_anchors"`
	BBoxes             []BBox   `json:"bboxes"`
	ChannelAttribution []string `json:"channel_attribution"`
	SufficiencySignal  float64  `json:"sufficiency_signal"`
}

type RankedEvidenceSet struct {
	QueryID           string             `json:"query_id"`
	TenantID          string             `json:"tenant_id"`
	Candidates        []Candidate        `json:"candidates"`
	TopScore          float64            `json:"top_score"`
	ScoreDistribution map[string]float64 `json:"score_distribution"`
}

type RetrieveRequest struct {
	Plan QueryExecutionPlan `json:"plan"`
}

// --------------------------------------------------------------------------- //
// Stage 07 — Generation and verification
// --------------------------------------------------------------------------- //

type Citation struct {
	DocumentID string `json:"document_id"`
	ChunkID    string `json:"chunk_id"`
	Page       int    `json:"page"`
	BBox       *BBox  `json:"bbox"`
	QuoteSpan  string `json:"quote_span"`
	QuoteText  string `json:"quote_text"`
}

type Claim struct {
	ClaimID         string     `json:"claim_id"`
	ClaimText       string     `json:"claim_text"`
	Verdict         string     `json:"verdict"`
	EntailmentScore float64    `json:"entailment_score"`
	Citations       []Citation `json:"citations"`
}

type VerifiedGenerationResponse struct {
	RequestID       string     `json:"request_id"`
	QueryID         string     `json:"query_id"`
	TenantID        string     `json:"tenant_id"`
	DocumentVersion int        `json:"document_version"`
	IndexGen        int        `json:"index_gen"`
	Answer          string     `json:"answer"`
	Claims          []Claim    `json:"claims"`
	EscalationPath  []string   `json:"escalation_path"`
	ModelTiersUsed  []string   `json:"model_tiers_used"`
	TokenUsage      TokenUsage `json:"token_usage"`
	Abstention      bool       `json:"abstention"`
	CacheStatus     string     `json:"cache_status"`
	TraceID         string     `json:"trace_id"`
}

type GenerateRequest struct {
	Plan     QueryExecutionPlan `json:"plan"`
	Evidence RankedEvidenceSet  `json:"evidence"`
	TraceID  string             `json:"trace_id"`
}

// --------------------------------------------------------------------------- //
// Stage 08 — Control loop
// --------------------------------------------------------------------------- //

type ReleaseManifest struct {
	ManifestID            string `json:"manifest_id"`
	CreatedAt             string `json:"created_at"`
	IndexVersion          int    `json:"index_version"`
	EmbeddingModelVersion string `json:"embedding_model_version"`
	RerankerVersion       string `json:"reranker_version"`
	GeneratorModelVersion string `json:"generator_model_version"`
	PromptVersion         string `json:"prompt_version"`
	RoutingPolicyVersion  string `json:"routing_policy_version"`
	Signature             string `json:"signature"`
}

type GateResult struct {
	GateID     string             `json:"gate_id"`
	Passed     bool               `json:"passed"`
	Metrics    map[string]float64 `json:"metrics"`
	Thresholds map[string]float64 `json:"thresholds"`
	Failures   []string           `json:"failures"`
	CreatedAt  string             `json:"created_at"`
}

type ControlTraceEvent struct {
	TraceID            string             `json:"trace_id"`
	TenantID           string             `json:"tenant_id"`
	ReleaseManifestID  string             `json:"release_manifest_id"`
	QueryID            string             `json:"query_id"`
	StageMetrics       map[string]float64 `json:"stage_metrics"`
	AttributionVerdict string             `json:"attribution_verdict"`
	SilentGateFlags    []string           `json:"silent_gate_flags"`
	FeedbackTimestamps map[string]string  `json:"feedback_timestamps"`
	CreatedAt          string             `json:"created_at"`
}

type RolloutPlan struct {
	CurrentIndexVersion int       `json:"current_index_version"`
	TargetIndexVersion  int       `json:"target_index_version"`
	Rings               []float64 `json:"rings"`
	RollbackSeconds     int       `json:"rollback_seconds"`
	Status              string    `json:"status"`
}

// --------------------------------------------------------------------------- //
// ML service contracts
// --------------------------------------------------------------------------- //

type EmbedRequest struct {
	TenantID string   `json:"tenant_id"`
	Texts    []string `json:"texts"`
}

type EmbedResponse struct {
	Model   string      `json:"model"`
	Vectors [][]float64 `json:"vectors"`
}

type SparseRequest struct {
	Texts []string `json:"texts"`
}

type SparseVector struct {
	Indices []int     `json:"indices"`
	Values  []float64 `json:"values"`
}

type SparseResponse struct {
	Model   string         `json:"model"`
	Vectors []SparseVector `json:"vectors"`
}

type RerankDocument struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type RerankRequest struct {
	Query     string           `json:"query"`
	Documents []RerankDocument `json:"documents"`
}

type RerankResponse struct {
	Model  string    `json:"model"`
	Scores []float64 `json:"scores"`
}

type NLIRequest struct {
	Premise    string `json:"premise"`
	Hypothesis string `json:"hypothesis"`
}

type NLIResponse struct {
	Model   string  `json:"model"`
	Verdict string  `json:"verdict"`
	Score   float64 `json:"score"`
}

// IndexMeta is served by retrieval at GET /v1/index/meta.
type IndexMeta struct {
	IndexGen  int    `json:"index_gen"`
	UpdatedAt string `json:"updated_at"`
	Chunks    int    `json:"chunks"`
	Documents int    `json:"documents"`
	Backend   string `json:"backend"`
}
