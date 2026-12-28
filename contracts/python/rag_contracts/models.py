"""Pydantic models for every stage boundary in the RAG pipeline.

Field names are the wire contract and match ``contracts/proto/rag/v1/*.proto``.
All models are strict about the multi-tenant invariants: ``tenant_id`` is
mandatory wherever a record can cross a tenant boundary.
"""

from __future__ import annotations

from typing import Any, Literal

from pydantic import BaseModel, Field

# --------------------------------------------------------------------------- #
# Common
# --------------------------------------------------------------------------- #


class BBox(BaseModel):
    x0: float
    y0: float
    x1: float
    y1: float


class PageAnchor(BaseModel):
    page: int
    bbox: BBox


class TokenSpan(BaseModel):
    start: int
    end: int


class TokenUsage(BaseModel):
    system: int = 0
    evidence: int = 0
    reasoning: int = 0
    output: int = 0


# --------------------------------------------------------------------------- #
# Stage 00 — Intake
# --------------------------------------------------------------------------- #


class RawDocument(BaseModel):
    tenant_id: str = Field(min_length=1)
    filename: str = Field(min_length=1)
    content_type: str = "text/markdown"
    text: str = Field(min_length=1)
    metadata: dict[str, Any] = Field(default_factory=dict)


class IntakeResult(BaseModel):
    tenant_id: str
    document_id: str
    filename: str
    detected_format: str
    modality: str
    encoding: str
    size_bytes: int
    accepted: bool
    reason: str = ""
    document_version: int = 1
    index_gen: int = 1


# --------------------------------------------------------------------------- #
# Stage 01 — Parsing
# --------------------------------------------------------------------------- #


class HeadingNode(BaseModel):
    id: str
    level: int
    text: str
    children: list[HeadingNode] = Field(default_factory=list)


class Block(BaseModel):
    block_id: str
    kind: Literal["paragraph", "heading", "table", "code", "equation"]
    text: str
    page: int
    bbox: BBox
    heading_path: list[str] = Field(default_factory=list)
    protected: bool = False


class TableBlock(BaseModel):
    table_id: str
    page: int
    bbox: BBox
    caption: str = ""
    headers: list[str]
    rows: list[list[str]]
    heading_path: list[str] = Field(default_factory=list)


class DocumentTree(BaseModel):
    tenant_id: str
    document_id: str
    document_version: int
    filename: str
    intent: str
    heading_tree: list[HeadingNode] = Field(default_factory=list)
    blocks: list[Block] = Field(default_factory=list)
    tables: list[TableBlock] = Field(default_factory=list)
    page_modality: dict[int, str] = Field(default_factory=dict)
    reading_order: list[str] = Field(default_factory=list)
    provenance: dict[str, Any] = Field(default_factory=dict)


# --------------------------------------------------------------------------- #
# Stage 02 — Cleaning
# --------------------------------------------------------------------------- #


class RemovalRecord(BaseModel):
    span_id: str
    page: int
    bbox: BBox | None = None
    rule: str
    confidence: float
    reason_code: str
    reversible_pointer: str
    offset_delta: int


class AuditRecord(BaseModel):
    tenant_id: str
    document_id: str
    document_version: int
    removed: list[RemovalRecord] = Field(default_factory=list)
    blocks_in: int = 0
    blocks_out: int = 0
    quality: dict[str, Any] = Field(default_factory=dict)


class CleanedDocument(BaseModel):
    document: DocumentTree
    audit: AuditRecord


# --------------------------------------------------------------------------- #
# Stage 03 — Chunking
# --------------------------------------------------------------------------- #


class ParentUnit(BaseModel):
    parent_id: str
    tenant_id: str
    document_id: str
    document_version: int
    index_gen: int = 1
    heading_path: list[str] = Field(default_factory=list)
    text: str
    page_anchors: list[int] = Field(default_factory=list)
    bboxes: list[BBox] = Field(default_factory=list)
    modality: str = "prose"


class ChunkUnit(BaseModel):
    chunk_id: str
    parent_id: str
    tenant_id: str
    document_id: str
    document_version: int
    index_gen: int = 1
    modality: str
    child_index: int
    token_span: TokenSpan
    index_text: str
    payload_text: str
    page_anchors: list[int] = Field(default_factory=list)
    bboxes: list[BBox] = Field(default_factory=list)


# --------------------------------------------------------------------------- #
# Stage 04 — Embedding and indexing
# --------------------------------------------------------------------------- #


class IndexedChunk(BaseModel):
    chunk: ChunkUnit
    parent: ParentUnit
    dense_vector: list[float]
    sparse_indices: list[int]
    sparse_values: list[float]


class IndexSnapshot(BaseModel):
    index_gen: int = 1
    updated_at: str = ""
    documents: dict[str, dict[str, Any]] = Field(default_factory=dict)
    chunks: list[IndexedChunk] = Field(default_factory=list)
    parents: dict[str, ParentUnit] = Field(default_factory=dict)


# --------------------------------------------------------------------------- #
# ML service contracts
# --------------------------------------------------------------------------- #


class EmbedRequest(BaseModel):
    tenant_id: str = "system"
    texts: list[str]


class EmbedResponse(BaseModel):
    model: str
    vectors: list[list[float]]


class SparseRequest(BaseModel):
    texts: list[str]


class SparseVector(BaseModel):
    indices: list[int]
    values: list[float]


class SparseResponse(BaseModel):
    model: str
    vectors: list[SparseVector]


class RerankDocument(BaseModel):
    id: str
    text: str


class RerankRequest(BaseModel):
    query: str
    documents: list[RerankDocument]


class RerankResponse(BaseModel):
    model: str
    scores: list[float]


class NLIRequest(BaseModel):
    premise: str
    hypothesis: str


class NLIResponse(BaseModel):
    model: str
    verdict: Literal["entailed", "neutral", "contradicted"]
    score: float


class ParseRouteRequest(BaseModel):
    text: str


class ParseRouteResponse(BaseModel):
    model: str
    modality: str
    confidence: float


# --------------------------------------------------------------------------- #
# Stage 05 — Serving entry
# --------------------------------------------------------------------------- #


class QueryRequest(BaseModel):
    tenant_id: str = Field(min_length=1)
    query: str = Field(min_length=1)
    conversation: list[dict[str, Any]] = Field(default_factory=list)
    top_k: int | None = None


class QueryExecutionPlan(BaseModel):
    query_id: str
    tenant_id: str
    original_query: str
    transformed_queries: list[str]
    cache_status: Literal["miss", "hit", "bypass"] = "miss"
    complexity_tier: int = 1
    top_k: int = 20
    mmr_lambda: float = 0.5
    hop_count: int = 1
    dense_weight: float = 0.6
    sparse_weight: float = 0.4
    fallback_policy: str = "escalate_on_low_score"
    index_gen: int = 1


# --------------------------------------------------------------------------- #
# Stage 06 — Hybrid retrieval
# --------------------------------------------------------------------------- #


class Candidate(BaseModel):
    chunk_id: str
    parent_id: str
    tenant_id: str
    document_id: str
    document_version: int = 1
    index_gen: int = 1
    dense_rank: int | None = None
    sparse_rank: int | None = None
    rrf_score: float = 0.0
    reranker_score: float = 0.0
    modality: str = "prose"
    child_text: str
    parent_text: str = ""
    page_anchors: list[int] = Field(default_factory=list)
    bboxes: list[BBox] = Field(default_factory=list)
    channel_attribution: list[str] = Field(default_factory=list)
    sufficiency_signal: float = 0.0


class RankedEvidenceSet(BaseModel):
    query_id: str
    tenant_id: str
    candidates: list[Candidate] = Field(default_factory=list)
    top_score: float = 0.0
    score_distribution: dict[str, float] = Field(default_factory=dict)


class RetrieveRequest(BaseModel):
    plan: QueryExecutionPlan


# --------------------------------------------------------------------------- #
# Stage 07 — Generation and verification
# --------------------------------------------------------------------------- #


class Citation(BaseModel):
    document_id: str
    chunk_id: str
    page: int
    bbox: BBox | None = None
    quote_span: str
    quote_text: str


class Claim(BaseModel):
    claim_id: str
    claim_text: str
    verdict: Literal["entailed", "neutral", "contradicted"]
    entailment_score: float
    citations: list[Citation] = Field(default_factory=list)


class VerifiedGenerationResponse(BaseModel):
    request_id: str
    query_id: str
    tenant_id: str
    document_version: int = 0
    index_gen: int = 0
    answer: str
    claims: list[Claim] = Field(default_factory=list)
    escalation_path: list[str] = Field(default_factory=list)
    model_tiers_used: list[str] = Field(default_factory=list)
    token_usage: TokenUsage = Field(default_factory=TokenUsage)
    abstention: bool = False
    cache_status: str = "miss"
    trace_id: str = ""


class GenerateRequest(BaseModel):
    plan: QueryExecutionPlan
    evidence: RankedEvidenceSet
    trace_id: str = ""


# --------------------------------------------------------------------------- #
# Stage 08 — Control loop
# --------------------------------------------------------------------------- #


class ReleaseManifest(BaseModel):
    manifest_id: str
    created_at: str
    index_version: int
    embedding_model_version: str
    reranker_version: str
    generator_model_version: str
    prompt_version: str
    routing_policy_version: str
    signature: str


class GateResult(BaseModel):
    gate_id: str
    passed: bool
    metrics: dict[str, float] = Field(default_factory=dict)
    thresholds: dict[str, float] = Field(default_factory=dict)
    failures: list[str] = Field(default_factory=list)
    created_at: str = ""


class ControlTraceEvent(BaseModel):
    trace_id: str
    tenant_id: str
    release_manifest_id: str = ""
    query_id: str = ""
    stage_metrics: dict[str, float] = Field(default_factory=dict)
    attribution_verdict: str = "none"
    silent_gate_flags: list[str] = Field(default_factory=list)
    feedback_timestamps: dict[str, str] = Field(default_factory=dict)
    created_at: str = ""


class RolloutPlan(BaseModel):
    current_index_version: int
    target_index_version: int
    rings: list[float] = Field(default_factory=lambda: [0.1, 1.0, 10.0, 50.0, 100.0])
    rollback_seconds: int = 60
    status: str = "planned"


# --------------------------------------------------------------------------- #
# Ingestion API responses
# --------------------------------------------------------------------------- #


class IngestResponse(BaseModel):
    tenant_id: str
    document_id: str
    document_version: int
    index_gen: int
    status: str
    chunks: int
    parents: int
    audit: AuditRecord
    intake: IntakeResult


HeadingNode.model_rebuild()
