# Implementation Guide: Walking Skeleton

This document maps the architecture in `docs/00-intake.md` through
`docs/08-control-loop.md` onto the runnable code in this repository. It covers
what is real, what is a deterministic stand-in, how to run and test everything
locally, and what changes when the skeleton is promoted to production.

- Architecture decisions: `adr/` (see especially
  [ADR-004](adr/004-polyglot-python-go.md))
- Wire contracts: `contracts/README.md` and `contracts/proto/rag/v1/*.proto`
- Visual overview: `assets/00-pipeline-overview.svg`

---

## 1. What works end to end

An ingested document travels through all nine stages and produces a verified,
cited answer:

```text
POST /v1/documents (ingestion-api :8084)
  -> stage 00 intake        validate size, format, encoding, tenant
  -> stage 01 parsing       heading tree, sections, intact markdown tables, page/bbox
  -> stage 02 cleaning      whitespace + protected regions + reversible audit log
  -> stage 03 chunking      parent (~1500t) / child (~300t) units, table rows kept whole
  -> stage 04 embedding     dense hash-embed-256 vector + FNV-1a sparse TF vector
  -> FileIndexStore/Qdrant  atomic snapshot upsert, index_gen bumped

POST /v1/query (gateway :8080)
  -> stage 05 gateway       tenant check, normalization, cache key, heuristic route tier
  -> stage 06 retrieval     tenant-filtered dense + sparse search, RRF, rerank
  -> stage 07 orchestrator  insufficient-evidence check, extractive answer, NLI verify,
                            citation span resolution, bounded escalation, abstention
  -> control trace publish  attribution verdict + silent-gate flags
  -> cache admission        only verified, non-abstained answers with citations

POST /v1/gates/run (control-api :8083)
  -> golden-set queries, faithfulness/citation coverage, latency SLO, tenant probe
```

The repository ships a golden fixture (`eval/golden/documents/acme_service_agreement.md`
and `eval/golden/queries.json`) with twelve queries across prose and table
slices. On the local stack all twelve pass (`recall_at_k = 1.0`), all four
release gates pass, and the tenant probe abstains.

---

## 2. Service topology

| Service | Language | Port | Endpoints | Source |
| :--- | :--- | :--- | :--- | :--- |
| `ml-api` | Python (FastAPI) | 8085 | `GET /healthz`, `GET /metrics`, `POST /v1/embed`, `/v1/sparse`, `/v1/rerank`, `/v1/nli`, `/v1/parse-route` | `ml/src/rag_ml/api.py` |
| `ingestion-api` | Python (FastAPI) | 8084 | `POST /v1/documents`, `GET /v1/documents/{id}?tenant_id=`, `/healthz`, `/metrics` | `ingestion/src/rag_ingest/api.py` |
| `retrieval` | Go (stdlib) | 8081 | `POST /v1/retrieve`, `GET /v1/index/meta`, `/healthz`, `/metrics` | `serving/cmd/retrieval/main.go`, `serving/internal/retrieval` |
| `orchestrator` | Go (stdlib) | 8082 | `POST /v1/generate`, `/healthz`, `/metrics` | `serving/cmd/orchestrator/main.go`, `serving/internal/generation` |
| `gateway` | Go (stdlib) | 8080 | `POST /v1/query`, `/healthz`, `/metrics` | `serving/cmd/gateway/main.go`, `serving/internal/gateway` |
| `control-api` | Go (stdlib) | 8083 | Releases, gates, traces, feedback, rollout, `/healthz`, `/metrics` | `control/cmd/control-api/main.go`, `control/internal/api` |

Additional Go entrypoints:

- `control/cmd/gate-runner` — standalone gate runner that executes the golden
  suite directly against the gateway and ingestion services (flags for
  `-no-ingest`, `-tenant`, `-out`) and exits non-zero when any gate fails;
  usable from CI or cron without the control plane running.
- `control/cmd/rollout-controller` — drives rollout `advance` / `rollback`
  against `control-api` so canary rings can be scripted without the HTTP API
  being called by hand.

All Go services share `internal/servicehost` (health, metrics, graceful
shutdown), `internal/httputil` (JSON encode/decode/client), `internal/telemetry`
(Prometheus text metrics), `internal/tenancy`, `internal/ids`, and
`internal/versions`. Python services share `contracts/python/rag_contracts`
(Pydantic wire models, deterministic text helpers, metrics helper).

---

## 3. Stage-by-stage code map

| Stage | Doc | Code | Skeleton behavior | Production swap |
| :--- | :--- | :--- | :--- | :--- |
| 00 Intake | `docs/00-intake.md` | `ingestion/src/rag_ingest/intake.py` | Rejects empty/oversized docs, unsupported extensions, MIME/content mismatches (extension wins; content-type fallback only when the filename has no suffix), invalid UTF-8; computes deterministic `document_id`; returns `IntakeResult` + `AuditRecord`. | Streaming upload to object storage, AV scan, malware/content policy hooks. |
| 01 Parsing | `docs/01-parsing.md` | `ingestion/src/rag_ingest/parsing.py` | Markdown-aware structural parser: heading tree, heading paths, intact pipe tables (never split), stable block IDs with page/bbox provenance, `blocks_to_markdown` round trip. | Layout/OCR/VLM parse router behind `ml-api /v1/parse-route`; PDF/Office parsers. |
| 02 Cleaning | `docs/02-cleaning.md` | `ingestion/src/rag_ingest/cleaning.py` | Normalizes whitespace, preserves protected blocks/tables/fenced code, records reversible removal spans with monotonic offset deltas and reason codes. | Repetition/near-duplicate detectors, statistical and LLM cleaning tiers for flagged blocks only. |
| 03 Chunking | `docs/03-chunking.md` | `ingestion/src/rag_ingest/chunking.py` | Parent (~1500 target) and child (~300 target) units aligned to sections; child inherits parent/tenant/doc/version; deterministic `chunk_id`; breadcrumb prefixed to index text; table payload tracked as modality `table`. | Late chunking over token hidden states, semantic boundary fallback, table summaries. |
| 04 Embedding + indexing | `docs/04-embedding-indexing.md` | `ingestion/src/rag_ingest/embedding.py`, `indexing.py` | Calls `ml-api /v1/embed` and `/v1/sparse` in batches; `FileIndexStore` atomic JSON snapshot with tenant/document metadata; `QdrantIndexStore` dual-write of named `dense` + `sparse` vectors with keyword payload indexes. | Real embedding model, binary quantization + rescoring, HNSW/IVF-PQ/DiskANN shards, BM25/SPLADE. |
| 05 Cache + route | `docs/05-query-routing.md` | `serving/internal/cache`, `router`, `internal/query`, `gateway` | Tenant validation; query normalization; cache key = hash(tenant, normalized query, plan fields, embedding/reranker/generator/prompt/routing versions); in-process TTL+LRU cache; lexical complexity classifier (tier 1/2/3) sets top-k, dense/sparse weights, MMR lambda, hop count; index gen resolved via retrieval `/v1/index/meta`. | Valkey-backed semantic cache with equivalence checks; learned/adaptive router; bounded query expansion/decomposition. |
| 06 Retrieval | `docs/06-retrieval.md` | `serving/internal/retrieval`, `rerank`, `index`, `clients` | Embed + sparse query via `ml-api`; tenant-filtered dense and sparse candidate lists; RRF fusion; cross-encoder rerank via `ml-api /v1/rerank` with graceful fallback to RRF on error; parent hydration; provenance fields (`page_anchors`, `bboxes`, `heading_path`). The plan carries `mmr_lambda` and `hop_count`, but MMR diversification and second-hop retrieval are not executed yet. | Parallel shard scatter-gather in Qdrant with server-side hybrid query, production reranker, MMR diversity, tuned fusion weights. |
| 07 Generation + verify | `docs/07-generation.md` | `serving/internal/generation`, `verify`, `budget` | Evidence sufficiency threshold (`MIN_EVIDENCE_SCORE`, default 0.05); extractive template answer built from top passages/table rows; atomic claim segmentation; per-claim citations; NLI entailment via `ml-api /v1/nli` (threshold 0.6); quote-span and bbox resolution; two-tier extractive escalation ladder (`tier-1:small-skeleton` reads the top-ranked segment of the best candidate, `tier-2:large-skeleton` retries with the next candidate/segment when the first claim fails verification); abstains when no candidates, low score, or unverified claims; token budget accounting. | Real LLM with prompt registry, claim-level NLI model, full-document read and extra-hop escalation, prompt-injection isolation. |
| 08 Control loop | `docs/08-control-loop.md` | `control/internal/{manifest,attribution,gates,feedback,canary,state,api}` | Bootstraps immutable `rel_0001` manifest on start; stores traces + stage metrics and computes attribution verdicts (`healthy`, `cache_hit`, `retrieval_miss`, `generation_abstained`, `low_retrieval_confidence`, `unattributed`) and silent-gate flags (`no_evidence`, `missing_citation`, `unverified_claim`, `abstained_with_evidence`); gate runner executes golden queries plus tenant probe and persists the summary; feedback endpoint records verdicts/timestamps; rollout endpoints plan/advance/rollback canary rings `[0.1, 1, 10, 50, 100]` with a 60s rollback budget. | Postgres state, async trace pipeline, OpenTelemetry export, automated canary controller driven by live SLIs. |

### Release-gate thresholds

Defined in `control/internal/gates/gates.go`:

| Gate | Metric | Threshold |
| :--- | :--- | :--- |
| `golden_set` | `recall_at_k` over `eval/golden/queries.json` | `>= 0.90` |
| `citation_faithfulness` | `faithfulness` (entailed claims / claims) and `citation_coverage` (claims with citations / claims) | both `>= 0.95` |
| `latency_slo` | `p95_latency_ms` across golden queries | `<= 2000` |
| `tenant_isolation` | `tenant_leak` from querying with a foreign tenant | `== 0` |

---

## 4. Deterministic stand-ins (fakes)

All fakes are deterministic, dependency-free, and live behind the same HTTP or
package interface as the production component. They exist so the entire system
runs with no GPU, no model downloads, and no API keys.

| Production component | Skeleton implementation | Location | Replacement contract |
| :--- | :--- | :--- | :--- |
| Dense embedding model | Signed hashing-trick bag-of-words, 256-dim, L2-normalized (`hash-embed-256@v1`) | `contracts/python/rag_contracts/text.py` | `POST /v1/embed` |
| Sparse encoder (SPLADE/BM25) | FNV-1a term-frequency sparse vector with function words removed and light plural normalization | same | `POST /v1/sparse` |
| Cross-encoder reranker | 0.45 Jaccard + 0.45 query-term coverage + 0.10 adjacent-bigram phrase overlap (`token-overlap@v1`) | same | `POST /v1/rerank` |
| NLI verifier | Token-coverage entailment: `entailed` when hypothesis terms covered by premise `>= 0.60` (`token-coverage@v1`) | same | `POST /v1/nli` |
| VLM parse router | Keyword/extension heuristic (`heuristic-router@v1`) | same (`route_modality`) | `POST /v1/parse-route` |
| LLM generator | Extractive template answer over ranked evidence, table rows flattened as `Column: value; ...` (`template-generator@v1`) | `serving/internal/generation/generation.go` | `POST /v1/generate` implementation swap |
| Reranker failure behavior | Falls back to RRF score and logs | `serving/internal/rerank/rerank.go` | — |

Shared lexical rules (tokenization, stopwords, plural normalization) are
mirrored in `internal/query/query.go` and `contracts/python/rag_contracts/text.py`
and pinned by tests so both sides of the Python/Go boundary score identically.

---

## 5. Key runtime mechanics

### Index generations and cache invalidation

- File mode: `FileIndexStore.current_index_gen()` returns `0` when no snapshot
  exists, so the first ingestion writes `index_gen = 1` and each subsequent
  ingestion bumps it by one.
- Qdrant mode: `current_index_gen()` returns `0`; deployments advance
  generations by bumping `INDEX_GEN` at release time.
- The gateway calls `GET /v1/index/meta` on retrieval for every query and puts
  the current generation in the cache key. Re-ingesting a document therefore
  invalidates stale cached answers without explicit purge calls.

### Cache admission and keying

- Key: SHA-256 over tenant, normalized query, plan (top-k, complexity tier,
  dense/sparse weights, MMR lambda, hop count, index generation), and the
  version set (embedding, reranker, generator, prompt, routing).
- Admission: only non-abstained responses with at least one entailed claim
  carrying a citation are stored.
- A cache hit still generates fresh `request_id`, `query_id`, and `trace_id`
  values and publishes a trace with `cache_hit = 1`.

### Multi-tenant enforcement

1. Gateway validates tenant ID syntax and rejects `X-Tenant-ID` header mismatch.
2. Ingestion stores `tenant_id` on every chunk, parent, and registry record.
3. File index and Qdrant adapter both filter candidates by tenant; the Qdrant
   adapter re-checks `payload.tenant_id` after the server-side filter.
4. `GET /v1/documents/{id}` requires `tenant_id` and returns `404` for another
   tenant's document.
5. The golden-gate tenant probe queries with `t_golden_probe` (a tenant with
   no documents) and fails the release if the answer does not abstain.

### Idempotency and determinism

- Chunk IDs are deterministic (`stable_id` over tenant, document, version,
  parent, child index, and span), so re-ingesting the same document replaces
  the same points/records rather than duplicating them.
- Embedding, sparse, rerank, NLI, and routing outputs are pure functions of
  their inputs.
- Golden fixtures produce stable answers across runs.

---

## 6. Running locally (Windows PowerShell)

Prerequisites:

- Python 3.12+ and [`uv`](https://docs.astral.sh/uv/) on `PATH`
- Go 1.24+ on `PATH`, in `GOROOT`, or at `%USERPROFILE%\.local\go-sdk\go`

```powershell
# 1. Sync Python deps and build Go binaries into bin/
.\scripts\build.ps1

# 2. Start all six services with fresh data/ (logs in logs/, pids in logs/*.pid)
.\scripts\dev.ps1 -Fresh

# 3. Check status / health
.\scripts\dev.ps1 -Action status

# 4. Run the smoke test + release gates
.\scripts\smoke.ps1

# 5. Stop everything
.\scripts\dev.ps1 -Action stop
```

`scripts/dev.ps1` accepts `-Action start|stop|restart|status`,
`-Fresh` (delete `data/` before starting), and `-HealthTimeoutSeconds`.
`scripts/smoke.ps1` wraps `scripts/smoke.py`, which drives the live HTTP
contracts: ingest, query, cache hit, cross-tenant abstention, trace lookup,
and gate run.

Manual query example:

```powershell
$body = @{ tenant_id = 't_demo'; query = 'What is the monthly uptime SLA?' } | ConvertTo-Json -Compress
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8080/v1/query -ContentType 'application/json' -Body $body
```

### Running without PowerShell

Any shell can run the services directly. For example, with the Python
environment synced and Go binaries built:

```bash
# Run from the repository root after `uv sync` and a Go build into bin/.
export PYTHONPATH="$PWD/contracts/python:$PWD/ingestion/src:$PWD/ml/src:$PWD/eval/src"
mkdir -p data logs
uv run uvicorn rag_ml.api:app --app-dir ml/src --host 127.0.0.1 --port 8085 &
ML_API_URL=http://127.0.0.1:8085 INDEX_BACKEND=file INDEX_FILE=data/index.json \
  DOCUMENT_REGISTRY_FILE=data/documents.json INDEX_GEN=1 \
  uv run uvicorn rag_ingest.api:app --app-dir ingestion/src --host 127.0.0.1 --port 8084 &
RETRIEVAL_ADDR=127.0.0.1:8081 INDEX_BACKEND=file INDEX_FILE=data/index.json INDEX_GEN=1 \
  ML_API_URL=http://127.0.0.1:8085 ./bin/retrieval &
ORCHESTRATOR_ADDR=127.0.0.1:8082 ML_API_URL=http://127.0.0.1:8085 MIN_EVIDENCE_SCORE=0.05 \
  ./bin/orchestrator &
CONTROL_ADDR=127.0.0.1:8083 CONTROL_STATE_FILE=data/control/state.json \
  GATEWAY_URL=http://127.0.0.1:8080 INGESTION_URL=http://127.0.0.1:8084 \
  EVAL_GOLDEN_DIR=eval/golden INDEX_VERSION=1 ./bin/control-api &
GATEWAY_ADDR=127.0.0.1:8080 RETRIEVAL_URL=http://127.0.0.1:8081 \
  ORCHESTRATOR_URL=http://127.0.0.1:8082 CONTROL_URL=http://127.0.0.1:8083 \
  INDEX_GEN=1 CACHE_TTL_SECONDS=300 CACHE_MAX_ENTRIES=2048 ./bin/gateway &
# wait for /healthz on 8085, 8084, 8081, 8082, 8083, then:
uv run python scripts/smoke.py
```

`.github/workflows/golden-gate.yml` contains the complete Linux command
sequence, including the required environment variables per service.

---

## 7. Tests and verification

| Layer | Command | Coverage |
| :--- | :--- | :--- |
| Python unit tests | `uv run pytest ingestion/tests ml/tests eval/tests` | ML request/response contracts, tokenizer and lexical fakes, intake rejection paths, full ingestion pipeline, evaluation metrics |
| Go unit tests | `go test ./...` | Query normalization and cache keys, cache TTL/LRU, router tiers, file index tenant filtering and ranks, generation citations/spans/abstention, manifest defaults, attribution, feedback lag, canary rings, gate thresholds |
| Integration (all 6 services) | `uv run pytest tests/integration` | Builds Go binaries, boots all services on ephemeral ports with a temp data dir, ingests the golden doc, checks verification and cache, tenant isolation, table answers, abstention, metrics endpoints, trace attribution, release manifest, and all four gates |
| Static checks | `uv run ruff check .`, `go vet ./...`, `gofmt -l internal serving control` | Lint and formatting |
| Live smoke | `scripts/smoke.ps1` | Same end-to-end path against the developer stack on ports 8080–8085 |
| CI | `.github/workflows/ci.yml`, `golden-gate.yml`, `release.yml` | Lint/test, scheduled/manual golden gate, tag release artifacts and container images |

The integration test is self-contained and skips only if no Go toolchain is
available. It does not require Docker or a running local stack.

---

## 8. Docker Compose and Kubernetes

### Docker Compose (`infra/compose/docker-compose.yml`)

- Builds two images from `infra/docker/`:
  - `python.Dockerfile` — Python plane, default `CMD` serves `ml-api` on 8085
    (compose overrides the command for `ingestion-api` on 8084).
  - `go.Dockerfile` — multi-stage build of all six Go binaries into
    `/app/bin`, runtime based on `alpine` with `wget` for health checks.
- Default stack runs all six services with `INDEX_BACKEND=qdrant` against the
  `qdrant/qdrant:v1.12.5` service and persists ingestion registry + control
  state in named volumes.
- Optional profiles:
  - `--profile observability` adds an OTLP collector using
    `infra/observability/otel-collector.yaml` (debug exporter; services expose
    Prometheus `/metrics` today and will export OTLP once instrumented).
  - `--profile roadmap` adds Postgres, Valkey, and MinIO, reserved for later
    phases and not wired into the skeleton services.

```bash
docker compose -f infra/compose/docker-compose.yml up --build
uv run python scripts/smoke.py
docker compose -f infra/compose/docker-compose.yml down -v
```

> Docker was not installed in the development environment where this skeleton
> was authored, so the images and compose stack were validated by YAML/schema
> checks and review, not by a live `docker compose up`. The local
> `scripts/dev.ps1` path is the fully executed and verified end-to-end path.

### Kubernetes (`infra/k8s/`)

Minimal kustomize manifests deploy the six services with readiness/liveness
probes on `/healthz` and single-writer PVCs for `ingestion-api` and
`control-api`. See `infra/k8s/README.md` for prerequisites, deliberate gaps,
and the Qdrant dependency.

### Terraform (`infra/terraform/`)

Intentionally notes-only: `infra/terraform/README.md` describes the target
cloud topology, suggested module layout, and the architecture constraints any
managed infrastructure must preserve.

---

## 9. Configuration reference

All variables have working defaults for local development; `.env.example`
lists them with comments.

| Variable | Used by | Default | Purpose |
| :--- | :--- | :--- | :--- |
| `ML_API_URL` | ingestion, retrieval, orchestrator | `http://127.0.0.1:8085` | ML endpoint base URL |
| `INDEX_BACKEND` | ingestion, retrieval | `file` | `file` (JSON snapshot) or `qdrant` |
| `INDEX_FILE` | ingestion, retrieval | `data/index.json` | Snapshot path in file mode |
| `DOCUMENT_REGISTRY_FILE` | ingestion | `data/documents.json` | Document registry path |
| `QDRANT_URL` / `QDRANT_COLLECTION` | ingestion, retrieval | `http://127.0.0.1:6333` / `rag_chunks` | Qdrant endpoint and collection |
| `INDEX_GEN` | ingestion, retrieval, gateway | `1` | Generation baseline; ingested docs advance it in file mode |
| `RETRIEVAL_ADDR` | retrieval | `:8081` | Listen address |
| `ORCHESTRATOR_ADDR` | orchestrator | `:8082` | Listen address |
| `GATEWAY_ADDR` | gateway | `:8080` | Listen address |
| `CONTROL_ADDR` | control-api | `:8083` | Listen address |
| `RETRIEVAL_URL` / `ORCHESTRATOR_URL` / `CONTROL_URL` | gateway | localhost ports | Upstream base URLs |
| `GATEWAY_URL` / `INGESTION_URL` | control-api | localhost ports | Gate runner targets |
| `CONTROL_STATE_FILE` | control-api | `data/control/state.json` | Control-plane JSON state |
| `EVAL_GOLDEN_DIR` | control-api | `eval/golden` | Golden fixture directory |
| `INDEX_VERSION` | control-api | `1` | Index version in default release manifest |
| `CACHE_TTL_SECONDS` / `CACHE_MAX_ENTRIES` | gateway | `300` / `2048` | In-process TTL cache bounds |
| `MIN_EVIDENCE_SCORE` | orchestrator | `0.05` | Abstention threshold when top evidence is below |
| `HTTP_TIMEOUT_SECONDS` | Go services | `20` (gateway) / `15` (others) | Upstream HTTP timeout |
| `GATE_TIMEOUT_SECONDS` | control-api | `30` | Gate run upstream timeout |
| `MAX_DOCUMENT_BYTES` | ingestion | `52428800` | Intake size limit |
| `CHILD_TOKEN_TARGET` / `PARENT_TOKEN_TARGET` | ingestion | `300` / `1500` | Chunk sizing targets |
| `EMBEDDING_MODEL_VERSION`, `RERANKER_MODEL_VERSION`, `GENERATOR_MODEL_VERSION`, `PROMPT_VERSION`, `ROUTING_POLICY_VERSION` | gateway, control-api | `@v1` defaults | Version set in cache keys and manifests |

---

## 10. Repository layout

```text
rag-engineering-playbook/
├── adr/                       architecture decision records (001–004)
├── assets/                    SVG stage diagrams
├── contracts/
│   ├── proto/rag/v1/          frozen protobuf/gRPC contract
│   └── python/rag_contracts/  Pydantic wire models + deterministic text helpers
├── docs/                      stage specifications 00–08
├── eval/
│   ├── golden/                golden document + 12 queries
│   ├── src/rag_eval/          offline metrics and runner
│   └── tests/
├── ingestion/
│   ├── src/rag_ingest/        stages 00–04 pipeline + FastAPI app
│   └── tests/
├── ml/
│   ├── src/rag_ml/            deterministic ML HTTP service
│   └── tests/
├── serving/
│   ├── cmd/                   gateway, retrieval, orchestrator entrypoints
│   └── internal/              cache, router, gateway, retrieval, index, rerank, generation, verify, budget, clients
├── control/
│   ├── cmd/                   control-api, gate-runner, rollout-controller entrypoints
│   └── internal/              api, state, manifest, gates, attribution, feedback, canary
├── internal/                  shared Go packages (contracts, query, tenancy, versions, httputil, servicehost, telemetry, ids)
├── infra/
│   ├── docker/                Python and Go Dockerfiles
│   ├── compose/               docker-compose stack (Qdrant backend)
│   ├── k8s/                   kustomize manifests
│   ├── observability/         OTLP collector config
│   └── terraform/             cloud topology notes
├── scripts/                   build.ps1, dev.ps1, stop.ps1, smoke.ps1, smoke.py
├── tests/integration/         self-contained end-to-end test
├── .github/workflows/         ci, golden-gate, release
├── pyproject.toml / uv.lock   Python workspace
└── go.mod                     single Go module `ragplatform` (stdlib only)
```

---

## 11. Known limitations and production roadmap

The skeleton is deliberately small but architecturally complete. The gaps are
intentional and ordered by migration value:

1. **Deterministic lexical fakes.** Embedding, sparse, reranking, NLI, parse
   routing, and generation are lexical stand-ins, not semantic models. Replace
   them behind the existing `ml-api` endpoints and the orchestrator generator
   without changing any stage boundary. Keep the version strings in
   `EMBEDDING_MODEL_VERSION`, `RERANKER_MODEL_VERSION`,
   `GENERATOR_MODEL_VERSION`, `PROMPT_VERSION`, and `ROUTING_POLICY_VERSION`
   in sync with the replacement release manifest.
2. **Transport.** Services speak JSON over HTTP with protobuf-identical field
   names. Generating stubs with `buf` and switching to gRPC is a transport
   change behind `contracts/`; it has not been done because `buf` is not part
   of the local toolchain.
3. **Markdown-only parsing.** The skeleton parses Markdown/plain text with
   intact tables. PDF layout/OCR/VLM routing, Office formats, and multimodal
   pages described in `docs/01-parsing.md` are not implemented; only the
   `IntakeResult`, `Block`, heading-tree, and provenance contracts are.
4. **Cleaning.** Whitespace normalization and protected-region preservation
   are real; cross-page repetition detection, near-duplicate clustering,
   hidden-text/injection detection, and tiered LLM cleaning are not.
5. **Chunking.** Parent/child structure, deterministic IDs, table-modality
   preservation, and breadcrumbed index text are implemented; semantic
   fallback boundaries and token-level late chunking hidden-state pooling are
   not.
6. **Index backend.** `FileIndexStore` rewrites a full JSON snapshot per
   ingestion and is single-writer by design. The `QdrantStore` adapter is
   implemented against Qdrant's hybrid query API but was not exercised against
   a live Qdrant instance in the authoring environment (no Docker available).
7. **Cache.** The gateway cache is in-process TTL+LRU. Multi-replica
   deployments need the Valkey-backed implementation; key construction and
   admission rules are already isolated in `internal/query` and
   `serving/internal/cache`.
8. **MMR and multi-hop.** The router emits `mmr_lambda` and `hop_count` into
   each `QueryExecutionPlan` (and they participate in the cache key), and the
   contracts carry `transformed_queries`, but the skeleton retrieval and
   orchestration services do not yet apply MMR sibling suppression, query
   rewriting/decomposition, or an extra retrieval hop.
9. **Control state.** `control-api` persists releases, gate summaries, traces,
   feedback, and rollout state in one JSON file with a process mutex, so it
   runs as a single replica. Postgres is the intended replacement.
10. **Observability.** All services expose Prometheus text at `/metrics` and
    `/healthz`; OpenTelemetry trace/metric export, dashboards, and alerts are
    not wired (the collector config is staged under `infra/observability/`).
11. **Security.** There is no authentication/authorization, rate limiting, or
    request signing beyond the `X-Tenant-ID` consistency check. The tenant
    identifier is trusted request input and is not a security boundary yet.
12. **Rollout execution.** Rollout endpoints track canary ring state and
    rollback, but an automated controller that watches live SLIs and triggers
    rollback within 60 seconds is not implemented; `rollout-controller` is a
    manual/scripted driver.
13. **Unverified infra.** Docker Compose, Kubernetes manifests, and container
    builds were syntax-validated only; run them in an environment with Docker
    and a cluster before treating them as production ready.

---

## 12. Verification checklist

Use this sequence after any change:

```powershell
# Python unit + integration tests (integration builds Go binaries and boots all services)
uv run pytest

# Python lint
uv run ruff check .

# Go format, vet, tests, build (if Go is not on PATH, add $env:GOROOT\bin first)
gofmt -l internal serving control
go vet ./...
go test ./...
.\scripts\build.ps1 -SkipPython
.\scripts\dev.ps1 -Action restart -Fresh
.\scripts\smoke.ps1
```

Expected: all tests pass, `gofmt -l` prints nothing, `scripts/smoke.ps1` exits
0 with `[gates] passed=True` and all four gates `PASS`.
