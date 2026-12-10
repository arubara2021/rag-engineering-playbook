# High-Scale Production RAG Architecture

[![Pipeline Overview](assets/00-pipeline-overview.svg)](assets/00-pipeline-overview.svg)

A production **Retrieval-Augmented Generation (RAG)** system blueprint designed around a baseline of **5 PDFs x 40 pages** and engineered to scale cleanly to **1M concurrent tenants** across offline ingestion, online serving, and closed-loop control.

---

## Why Naive RAG Fails at Scale

Most production RAG pipelines degrade silently because they treat documents and retrieval as static, single-pass text operations:

- **Flattened document structure:** Multi-column layouts lose reading order, merged or multi-page tables lose row, column, and header context, and broken heading trees corrupt hierarchical boundaries.
- **Unchecked noise and hidden instructions:** Repeated headers and footers bias embeddings and sparse scoring, while invisible or low-contrast text can act as prompt injection if not stripped with reversible audit logs and monotonic offset tracking.
- **Isolated chunk embeddings:** Embedding chunks independently drops cross-sentence coreference and surrounding context, while mismatched tokenizers between chunker, embedder, and reranker cause silent truncation.
- **Single-mode or unfiltered search:** Dense-only search misses exact codes, clause numbers, and identifiers. Sparse-only search misses paraphrases. Post-filtering shatters low-selectivity tenant graphs.
- **Unverified citations and open-loop drift:** An attached citation does not guarantee entailment (Attached is not Verified), and unmonitored changes to prompts, models, chunks, or indexes cause silent regressions without root-cause attribution.

This repository documents the corrective architecture stage by stage, with the trade-off analysis captured in dedicated Architecture Decision Records.

---

## System Architecture

The architecture is organized into **three planes** across **nine stages (00 through 08)**:

### 1. Ingestion Plane (00 to 04) - Offline and Asynchronous

- **Intake (00):** Validates file types, MIME and content mismatches, size limits, and UTF-8 encoding before routing to modality-specific parsers.
- **Parsing (01):** Classifies document intent once per file, routes pages selectively across text, OCR, layout, and multimodal parsers, and reconstructs reading order, heading trees, intact tables, and page plus bounding-box provenance.
- **Cleaning (02):** Detects cross-page repetition, low-entropy or decorative noise, near-duplicates, and hidden injections. Routes only flagged blocks through deterministic, statistical, or LLM tiers, with clean text bypassing. Preserves protected regions and logs reversible removals with monotonic offset deltas.
- **Chunking (03):** Applies intent-driven structural boundaries with a bounded semantic fallback, pairs approximately 300-token child retrieval units with approximately 1500-token parent synthesis payloads, indexes table summaries alongside full table payloads, and applies late chunking over long-context token hidden states.
- **Embedding and Indexing (04):** Uses single-vector embeddings by default with a gated multi-vector path for high-density content. Applies Matryoshka Representation Learning truncation, 1-bit binary quantization in RAM, and NVMe high-precision rescoring across tenant-tiered HNSW, IVF-PQ, and DiskANN shards, alongside synchronized BM25 and SPLADE sparse indexes sharing unified chunk identifiers.

### 2. Serving Plane (05 to 07) - Online Query Path

- **Cache, Understand, and Route (05):** Checks a tenant and version scoped semantic cache with a sub-five-millisecond P50 lookup, guarded by equivalence, entity, lexical, and support checks with a fast-path hit bypass. Gates query rewriting, expansion, and bounded decomposition to four sub-queries or fewer. Routes queries across complexity tiers for top-k, MMR, and hop count with explicit misroute fallbacks.
- **Hybrid Retrieval (06):** Executes pushed-down tenant-filtered dense and sparse searches in parallel, merges candidates with query-aware Reciprocal Rank Fusion, applies calibrated cross-encoder reranking over the top 30 to 50 candidates with MMR diversity, and hydrates parent context and intact tables with provenance.
- **Generation and Verification (07):** Evaluates context sufficiency and escalates through a bounded ladder from low-cost retrieval to full-document read to extra hop. Verifies atomic claims against cited spans through natural language inference (Attached is not Verified), isolates untrusted context from system instructions, and enforces per-request and per-tenant token budgets and model tiers.

### 3. Control Loop Plane (08) - Closed-Loop Governance

- **Stage Attribution:** Traces failures to exact stages from 01 through 07 and validates root causes via counterfactual replay.
- **Silent Gates:** Monitors retrieval, context, and citation drift asynchronously without adding synchronous query latency.
- **Versioned Rollout:** Ships immutable signed bundles of index, model, and prompt versions with automated rollback under sixty seconds and cache invalidation.
- **Feedback and Golden Set Gate:** Tracks explicit and implicit signals with measured correction lag, enforces a stratified golden-set gate where a recall drop greater than five percent fails the release, and feeds retuning directives back into chunking, embedding, and indexing.

---

## Latency and Release Targets

| Metric or Guardrail | Target |
| :--- | :--- |
| Semantic cache lookup | Less than 5 ms P50 / Less than 20 ms P99 |
| Gate and adaptive router | Less than 10 ms P50 / Less than 30 ms P99 |
| Hybrid dense and sparse scatter-gather | Less than 25 ms P50 / Less than 80 ms P99 |
| Fast-path time-to-first-token | Less than 400 ms |
| Claim-level NLI verification | Less than 80 ms per claim |
| Canary automated rollback | Less than 60 seconds |
| NLI claim faithfulness gate | Greater than 98 percent |
| Golden-set recall drop gate | Fails release if drop exceeds 5 percent |

---

## Documentation and Decisions

### Stage Specifications (`docs/`)

| Stage | Document | Diagram |
| :--- | :--- | :--- |
| 00 | [Intake](docs/00-intake.md) | [overview](assets/00-pipeline-overview.svg) |
| 01 | [Parsing](docs/01-parsing.md) | [diagram](assets/01-parsing.svg) |
| 02 | [Cleaning](docs/02-cleaning.md) | [diagram](assets/02-cleaning.svg) |
| 03 | [Chunking](docs/03-chunking.md) | [diagram](assets/03-chunking.svg) |
| 04 | [Embedding and Indexing](docs/04-embedding-indexing.md) | [diagram](assets/04-embedding-indexing.svg) |
| 05 | [Query Routing](docs/05-query-routing.md) | [diagram](assets/05-query-routing.svg) |
| 06 | [Hybrid Retrieval](docs/06-retrieval.md) | [diagram](assets/06-retrieval.svg) |
| 07 | [Generation](docs/07-generation.md) | [diagram](assets/07-generation.svg) |
| 08 | [Control Loop](docs/08-control-loop.md) | [diagram](assets/08-control-loop.svg) |

### Architecture Decision Records (`adr/`)

- [ADR-001: Why Parent-Child Hierarchical Chunking](adr/001-why-parent-child-chunking.md)
- [ADR-002: Why Dual-Channel Hybrid Retrieval](adr/002-why-hybrid-retrieval.md)
- [ADR-003: Why Late Chunking via Token-Level Span Pooling](adr/003-why-late-chunking.md)

---

## Repository Structure

```text
rag-engineering-playbook/
├── README.md
├── RAG.SVG
├── RAGPIPELINE.SVG
├── adr/
│   ├── 001-why-parent-child-chunking.md
│   ├── 002-why-hybrid-retrieval.md
│   └── 003-why-late-chunking.md
├── assets/
│   ├── 00-pipeline-overview.svg
│   ├── 01-parsing.svg
│   ├── 02-cleaning.svg
│   ├── 03-chunking.svg
│   ├── 04-embedding-indexing.svg
│   ├── 05-query-routing.svg
│   ├── 06-retrieval.svg
│   ├── 07-generation.svg
│   ├── 08-control-loop.svg
│   └── RAGPIPELINE.SVG
└── docs/
    ├── 00-intake.md
    ├── 01-parsing.md
    ├── 02-cleaning.md
    ├── 03-chunking.md
    ├── 04-embedding-indexing.md
    ├── 05-query-routing.md
    ├── 06-retrieval.md
    ├── 07-generation.md
    └── 08-control-loop.md