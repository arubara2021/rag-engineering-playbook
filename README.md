# High-Scale Production RAG Architecture

[![Pipeline Overview](assets/00-pipeline-overview.svg)](assets/00-pipeline-overview.svg)

A production **Retrieval-Augmented Generation (RAG)** system blueprint designed around a **5 PDFs × 40 pages** baseline and engineered to scale cleanly to **1M concurrent tenants** across offline ingestion, online serving, and closed-loop control.

---

## Why Naive RAG Fails at Scale

Most production RAG pipelines degrade silently because they treat documents and retrieval as static, single-pass text operations:

* **Flattened document structure:** Multi-column layouts lose reading order, merged or multi-page tables lose row/column and header context, and broken heading trees corrupt hierarchical boundaries.
* **Unchecked noise and hidden instructions:** Repeated headers/footers bias embeddings and sparse scoring, while invisible or low-contrast text can act as prompt injection if not stripped with reversible audit logs and monotonic offset tracking.
* **Isolated chunk embeddings:** Embedding chunks independently drops cross-sentence coreference and surrounding context, while mismatched tokenizers between chunker, embedder, and reranker cause silent truncation.
* **Single-mode or unfiltered search:** Dense-only search misses exact codes, clause numbers, and identifiers; sparse-only search misses paraphrases; post-filtering shatters low-selectivity tenant graphs.
* **Unverified citations and open-loop drift:** Attached citations do not guarantee entailment (`Attached ≠ Verified`), and unmonitored changes to prompts, models, chunks, or indexes cause silent regressions without root-cause attribution.

---

## System Architecture

The architecture is split into **three planes** across **nine stages (`00`–`08`)**:

### 1. Ingestion Plane (`00`–`04`) — Offline & Asynchronous
* **Intake (`00`):** Validates file types, MIME/content mismatches, size limits, and UTF-8 encoding before routing to modality-specific parsers.
* **Parsing (`01`):** Classifies document intent once per file, routes pages selectively across text, OCR, layout, and multimodal parsers, and reconstructs reading order, heading trees, intact tables, and `page + bounding-box` provenance.
* **Cleaning (`02`):** Detects cross-page repetition, low-entropy/decorative noise, near-duplicates, and hidden injections; routes only flagged blocks through deterministic, statistical, or LLM tiers (with clean text bypassing); preserves protected regions and logs reversible removals with monotonic offset deltas.
* **Chunking (`03`):** Applies intent-driven structural boundaries (with bounded semantic fallback), pairs `~300t` child retrieval units with `~1500t` parent synthesis payloads (with sibling deduplication), indexes table summaries alongside full table payloads, and applies late chunking over long-context token hidden states.
* **Embedding & Indexing (`04`):** Uses single-vector embeddings by default with a gated multi-vector path for high-density content; applies `MRL` truncation, `1-bit` binary quantization in RAM, and `NVMe` high-precision rescoring across tenant-tiered `HNSW`, `IVF-PQ`, and `DiskANN` shards alongside synchronized `BM25` / `SPLADE` sparse indexes sharing unified `chunk_id`s.

### 2. Serving Plane (`05`–`07`) — Online Query Path
* **Cache, Understand & Route (`05`):** Checks a tenant- and version-scoped semantic cache (`<5ms` P50 lookup) guarded by equivalence, entity/lexical, and support checks with a fast-path hit bypass; gates query rewriting, expansion, and bounded decomposition (`<=4` sub-queries); routes queries across complexity tiers (`top-k`, `MMR`, hops) with explicit misroute fallbacks.
* **Hybrid Retrieval (`06`):** Executes pushed-down `tenant_id` dense and sparse searches in parallel, merges candidates with query-aware `RRF`, applies calibrated cross-encoder reranking (`top 30–50`) and `MMR` diversity, and hydrates parent context and intact tables with provenance.
* **Generation & Verification (`07`):** Evaluates context sufficiency and escalates through a bounded ladder (`low-cost retrieval → full-document read → extra hop`), verifies atomic claims against cited spans via NLI (`Attached ≠ Verified`), isolates untrusted context from system instructions, and enforces per-request and per-tenant token budgets and model tiers.

### 3. Control Loop Plane (`08`) — Closed-Loop Governance
* **Stage Attribution:** Traces failures to exact stages (`01`–`07`) and validates root causes via counterfactual replay.
* **Silent Gates:** Monitors retrieval, context, and citation drift asynchronously without adding synchronous query latency.
* **Versioned Rollout:** Ships immutable signed `(index · model · prompt)` bundles with automated rollback (`<60s`) and cache invalidation.
* **Feedback & Golden Set Gate:** Tracks explicit and implicit signals with measured correction lag and enforces a stratified golden-set gate where **recall drop > 5% fails the release**, feeding retuning directives back into chunking, embedding, and indexing[cite: 3, 4, 5, 6, 7, 8, 9, 10, 11].

---

## Latency & Release Targets

| Metric / Guardrail | Target |
| :--- | :--- |
| Semantic cache lookup | `<5ms` P50 / `<20ms` P99 |
| Gate & adaptive router | `<10ms` P50 / `<30ms` P99 |
| Hybrid dense + sparse scatter-gather | `<25ms` P50 / `<80ms` P99 |
| Fast-path time-to-first-token (TTFT) | `<400ms` |
| Claim-level NLI verification | `<80ms` per claim |
| Canary automated rollback | `<60s` |
| NLI claim faithfulness gate | `>98%` |
| Golden-set recall drop gate | Fails release if drop `>5%`[cite: 7, 8, 9, 10, 11] |

---

## Documentation & Decisions

### Stage Specifications (`docs/`)
* [00 — Intake](docs/00-intake.md) ([diagram](assets/00-pipeline-overview.svg))
* [01 — Parsing](docs/01-parsing.md) ([diagram](assets/01-parsing.svg))
* [02 — Cleaning](docs/02-cleaning.md) ([diagram](assets/02-cleaning.svg))
* [03 — Chunking](docs/03-chunking.md) ([diagram](assets/03-chunking.svg))
* [04 — Embedding & Indexing](docs/04-embedding-indexing.md) ([diagram](assets/04-embedding-indexing.svg))
* [05 — Query Routing](docs/05-query-routing.md) ([diagram](assets/05-query-routing.svg))
* [06 — Hybrid Retrieval](docs/06-retrieval.md) ([diagram](assets/06-retrieval.svg))
* [07 — Generation](docs/07-generation.md) ([diagram](assets/07-generation.svg))
* [08 — Control Loop](docs/08-control-loop.md) ([diagram](assets/08-control-loop.svg))

### Architecture Decision Records (`adr/`)
* [ADR-001: Parent–Child Chunking](adr/001-why-parent-child-chunking.md)
* [ADR-002: Hybrid Retrieval](adr/002-why-hybrid-retrieval.md)
* [ADR-003: Late Chunking](adr/003-why-late-chunking.md)

---

## Repository Structure

```text
.
├── README.md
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
```[cite: 3, 4, 5, 6, 7, 8, 9, 10, 11]