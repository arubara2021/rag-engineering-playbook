# ADR-004: Polyglot Python (Ingestion and ML) + Go (Serving and Control) Split

| Field | Value |
| :--- | :--- |
| **ADR ID** | 004 |
| **Status** | Accepted |
| **Architecture Plane** | Cross-plane implementation (Stages 00–08) |
| **Scale Target** | Single-User Baseline (5 PDFs × 40 Pages) → 1M Concurrent Tenants |

---

## 1. Context and Problem Statement

The architecture defined in `docs/00-intake.md` through `docs/08-control-loop.md` has two halves with very different runtime profiles.

The **offline and model half** (stages 00–04 plus the ML endpoints consumed by stages 01, 06, and 07) is document-centric and model-centric. Intake, parsing, cleaning, chunking, embedding orchestration, sparse vectorization, reranking, NLI verification, and evaluation metrics live in an ecosystem where Python dominates: PDF/layout parsers, OCR wrappers, tokenizers, embedding servers, cross-encoders, NLI models, and evaluation libraries are published as Python packages first. These workloads run asynchronously or as stateless model endpoints; their performance is dominated by model inference and batching, not by HTTP routing overhead.

The **online serving and control half** (stages 05–08) is request-centric and concurrency-centric. It performs tenant validation, query normalization, cache lookups with millisecond budgets, fan-out retrieval against dense and sparse channels, RRF fusion, reranking orchestration, claim-level verification, token-budget enforcement, trace publication, gate execution, and canary rollout control. At 1M tenants this is a latency-sensitive, high-fan-out service fleet with strict tail-latency and memory-footprint requirements.

Forcing both halves into one language creates a structural compromise. An all-Python stack pays for the GIL, per-worker memory, and interpreter cold starts on the hot request path. An all-Go stack gives up mature document parsing and ML library access, forcing the ingestion and model team to rebuild the ecosystem or shell out to Python subprocesses anyway. The repository needs one explicit, reversible decision that keeps each half in its strongest ecosystem while preserving a single contract between them.

## 2. Decision Drivers

**Driver 1: Ecosystem fit per workload.** Document parsing, OCR, layout analysis, tokenization, and model serving have first-class Python support. High-concurrency HTTP serving, tight cache and router budgets, and low-overhead controllable services have first-class Go support.

**Driver 2: One source of truth for every boundary.** A polyglot system fails when the two languages drift on field names, required identifiers, or enum values. Every crossing message must be defined once and generated or mirrored deterministically on both sides.

**Driver 3: Sub-millisecond serving budgets.** Stage 05 requires a semantic cache lookup under 5 ms P50 and the router under 10 ms P50. Stage 06 requires hybrid scatter-gather under 25 ms P50. Go provides predictable scheduling, compact memory layout, and cheap goroutine fan-out without tuning a separate Python runtime.

**Driver 4: Operational simplicity for the walking skeleton.** The skeleton must run end to end on a developer laptop with no Docker, no GPU, no external model APIs, and no code-generation toolchain (no `buf`). Language boundaries must therefore be runnable as plain local processes over a transport that needs no protobuf regeneration.

**Driver 5: Testability at every boundary.** Each language must carry its own unit tests, and the combined system must have one end-to-end integration test and one live smoke path exercising the real HTTP contracts.

**Driver 6: Production migration path.** The skeleton must use the same wire shapes and stage ownership as the production target so that replacing a fake model server, a JSON snapshot store, or an HTTP transport with Qdrant, real models, or gRPC is a local substitution rather than a redesign.

## 3. Considered Options and Comparative Trade-Off Analysis

### Option A: All Python

Every stage is a Python package or service. Parsing and ML integration are simple and one process model fits all stages. However, the online path inherits interpreter memory overhead, GIL contention on CPU-bound fusion and verification, and higher tail latency under concurrent fan-out. Deploying the control plane in the same runtime couples release-gate execution to the serving process family and makes independent scaling and binary distribution harder. Rejected.

### Option B: All Go

Every stage is Go. Serving latency, binary deployment, and concurrency are excellent. However, stage 01 parsing, stage 02 cleaning heuristics, stage 03 semantic chunking, and the model clients in stages 04, 06, and 07 depend on the Python ML ecosystem. Rebuilding them in Go would either delay the architecture indefinitely or force Python sidecars back in, defeating the purpose. Rejected.

### Option C: JVM or Rust Serving Plane

A JVM or Rust serving plane would also meet the latency goals, and both have mature gRPC and HTTP stacks. Neither matches the team's operational context for this repository as closely as Go: Go produces small static binaries, has a standard-library HTTP server sufficient for the walking skeleton (zero third-party dependencies), and keeps the service code readable in a single module. JVM adds runtime and memory overhead; Rust adds development and compile-time friction for a skeleton whose main goal is architectural clarity. Rejected.

### Option D (Selected): Python Ingestion + ML, Go Serving + Control, Contracts as Source of Truth

Stages 00–04 and the ML endpoints are Python. Stages 05–08 are Go. The `contracts/` directory defines every crossing message once: protobuf files under `contracts/proto/rag/v1/` freeze the production gRPC transport, while `contracts/python/rag_contracts` (Pydantic) and `internal/contracts` (Go structs) mirror the exact field names for the zero-codegen JSON transport used by the skeleton.

### Comparative Trade-Off Matrix

| Criterion | Option A (All Python) | Option B (All Go) | Option C (JVM/Rust) | Option D (Selected) |
| :--- | :--- | :--- | :--- | :--- |
| **Document/ML ecosystem access** | High | Low | Medium | High |
| **Serving latency and fan-out** | Medium | High | High | High |
| **Operational footprint** | Medium | High | Medium | High |
| **Contract drift risk** | Low | Low | Low | Medium (mitigated by mirrored schemas and integration tests) |
| **Skeleton setup cost** | Low | Medium | High | Medium |
| **Production migration path** | Medium | Low | Medium | High |
| **Independent scaling by plane** | Medium | High | High | High |

## 4. The Decision and End-to-End Architectural Mechanics

### 4.1 Plane ownership

| Plane | Language | Stages | Processes |
| :--- | :--- | :--- | :--- |
| Ingestion | Python 3.12 | 00 intake, 01 parsing, 02 cleaning, 03 chunking, 04 embedding + indexing | `ingestion-api` (`POST /v1/documents`, `GET /v1/documents/{id}`) |
| ML endpoints | Python 3.12 | Shared models for 01/02, 04, 06, 07 | `ml-api` (`/v1/embed`, `/v1/sparse`, `/v1/rerank`, `/v1/nli`, `/v1/parse-route`) |
| Serving | Go | 05 cache/route, 06 retrieval, 07 generation/verify | `gateway`, `retrieval`, `orchestrator` |
| Control | Go | 08 attribution, silent gates, rollout, feedback, golden gate | `control-api`, `gate-runner`, `rollout-controller` |
| Evaluation | Python 3.12 | Offline metrics and golden-set fixtures | `eval` package + `eval/golden/` |

Each process owns exactly one bounded context and communicates over HTTP with JSON bodies whose shapes match `contracts/proto/rag/v1/*.proto`.

### 4.2 Contracts as the single source of truth

1. **Frozen proto surface.** `contracts/proto/rag/v1/` contains messages for documents, chunks, queries, retrieval, generation, control, and services. It is the schema of record for the production gRPC transport.
2. **Mirrored JSON models.** `contracts/python/rag_contracts/models.py` (Pydantic) and `internal/contracts/models.go` (Go structs) carry the same field names and required invariants.
3. **Shared deterministic helpers.** Tokenization and lexical scoring rules that must agree across the language boundary (stopword handling, plural normalization, identifier-preserving tokens, cache-key inputs) are implemented on both sides and pinned by unit tests in `internal/query/query_test.go` and `ml/tests/test_models.py`.
4. **Wire-format choice.** The skeleton uses JSON over HTTP because `buf`/protoc is not required on the developer machine. Moving to gRPC later replaces the transport layer behind the same generated models; no stage logic changes.

### 4.3 Multi-tenant invariants across the boundary

- `tenant_id` is present on every request, stored record, chunk, candidate, claim, trace, and gate probe.
- Retrieval pushes the tenant filter into the index backend and re-checks it on returned payloads as defense in depth.
- The gateway rejects a request whose `X-Tenant-ID` header disagrees with the body `tenant_id`.
- The control-plane tenant-isolation gate probes the gateway with a tenant that owns no documents and fails if the answer does not abstain.
- The control plane's golden-set runner counts `tenant_leak` independently from retrieval.

### 4.4 Storage strategy in the skeleton

| Concern | Skeleton default | Production substitution |
| :--- | :--- | :--- |
| Index | `FileIndexStore` JSON snapshot (`data/index.json`) | `QdrantStore` dual-vector collection, selected by `INDEX_BACKEND=qdrant` |
| Document registry | JSON file (`data/documents.json`) | Postgres / metadata service |
| Control state | JSON file (`data/control/state.json`) | Postgres with optimistic concurrency |
| Cache | In-process TTL + LRU keyed by tenant, normalized query, plan, and version set | Valkey/Redis behind the same cache interface |
| Raw/normalized documents | In-memory request payload | MinIO/S3 |

The Qdrant adapter is already wired through the same `index.Store` interface and the ingestion `IndexStore` protocol. It creates one collection with named `dense` and `sparse` vectors, creates keyword payload indexes for `tenant_id` and `document_id`, and issues tenant-filtered hybrid queries. The adapter exists in both the Python ingestion store and the Go retrieval store.

### 4.5 Versioning and signature

`internal/versions` and `control/internal/manifest` define the version set carried in the gateway cache key and in release manifests: embedding model, reranker, generator model, prompt, and routing policy. Ingestion bumps `index_gen` on every accepted document in file mode, and the gateway resolves the current generation from `GET /v1/index/meta` on each query so re-ingestion invalidates cached answers deterministically.

## 5. Consequences

### Positive

- Each stage is implemented in the language with the best ecosystem fit.
- The Go serving binary has zero third-party dependencies and a tiny static footprint.
- Contract drift is contained by mirrored schemas, shared normalization tests, and an end-to-end integration test covering all six services.
- The production stores (Qdrant, Postgres, Valkey, S3) map one-to-one onto interfaces already present in the skeleton.
- Both planes can be built, tested, and deployed independently.

### Negative and Mitigations

- **Two toolchains in one repository.** Mitigation: `scripts/build.ps1`, `Taskfile.yml`, and CI workflows install and drive both `uv` and Go; the integration test builds the Go binaries itself.
- **JSON payloads are larger and slower than protobuf.** Mitigation: the proto contract is frozen and ready for a gRPC swap; JSON keeps the skeleton runnable without code generation.
- **Some normalization logic is duplicated.** Mitigation: tokenizer and stopword rules are mirrored explicitly and pinned by parity tests; future shared logic moves into generated code or a tiny shared spec.
- **The control and ML fakes are deterministic lexical stand-ins.** Mitigation: every fake lives behind the same endpoint or interface as its production counterpart, so replacing it does not touch stage logic; `IMPLEMENTATION.md` lists each substitution point.

## 6. Verification

- Go: `go vet ./...` and `go test ./...` cover query normalization, cache keys/TTL, routing tiers, file-store tenant filtering, generation citation spans, attribution, canary rings, feedback lag, manifest defaults, and gate threshold logic.
- Python: `uv run pytest` covers ML request contracts, deterministic text helpers, intake validation, the full ingestion pipeline, and evaluation metrics.
- Integration: `tests/integration/test_walking_skeleton.py` compiles the Go binaries, boots all six processes on ephemeral ports with a temporary data directory, ingests the golden document, queries the gateway, checks cache behavior and tenant abstention, validates trace attribution, and runs the release gates.
- Live smoke: `scripts/smoke.ps1` (wrapping `scripts/smoke.py`) drives the same path against the developer stack started by `scripts/dev.ps1`.

## 7. Related Documents

- [ADR-001: Why Parent–Child Hierarchical Chunking](001-why-parent-child-chunking.md)
- [ADR-002: Why Dual-Channel Hybrid Retrieval](002-why-hybrid-retrieval.md)
- [ADR-003: Why Late Chunking via Token-Level Span Pooling](003-why-late-chunking.md)
- [Implementation guide](../IMPLEMENTATION.md)
- [Contracts README](../contracts/README.md)
