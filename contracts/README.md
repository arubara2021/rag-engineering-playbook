# Contracts

This directory is the **single source of truth** for every message that crosses a
stage boundary or a language boundary.

- `proto/rag/v1/*.proto` — frozen gRPC/protobuf contract (the production transport).
- `python/rag_contracts/` — Pydantic models and pure deterministic helpers used by
  the Python plane. Their JSON field names are identical to the proto field names.
- `gen/` — reserved for `buf generate` output once the gRPC upgrade lands.

The walking skeleton speaks **JSON over HTTP** so it runs with zero code
generation. The wire shapes are identical to the protos, so switching the
transport to gRPC is a mechanical change behind the same models.

## Stage ownership

| Proto | Messages | Produced by | Consumed by |
| :--- | :--- | :--- | :--- |
| `common.proto` | `BBox`, `PageAnchor`, `TokenSpan`, `TokenUsage` | all | all |
| `document.proto` | `RawDocument`, `IntakeResult`, `DocumentTree`, `AuditRecord`, `CleanedDocument` | 00–02 | 03, 08 |
| `chunk.proto` | `ChunkUnit`, `ParentUnit`, `IndexedChunk` | 03 | 04, 06 |
| `query.proto` | `QueryRequest`, `QueryExecutionPlan` | 05 | 06, 07 |
| `retrieval.proto` | `Candidate`, `RankedEvidenceSet` | 06 | 07, 08 |
| `generation.proto` | `Claim`, `Citation`, `VerifiedGenerationResponse` | 07 | 05 (cache admission), 08 |
| `control.proto` | `ReleaseManifest`, `GateResult`, `ControlTraceEvent` | 08 | all |
| `services.proto` | ML RPC messages (`Embed*`, `Sparse*`, `Rerank*`, `NLI*`, `ParseRoute*`) | ML | 01–07 |

## Invariants

1. `tenant_id` is present on every message and every stored record.
2. `chunk_id` is deterministic: `sha256(tenant|doc|version|parent|child_index|span)`.
3. `index_gen` travels with every chunk and every candidate.
4. Every citation resolves to a `document_id`, `chunk_id`, `page`, `bbox`, and quote.
