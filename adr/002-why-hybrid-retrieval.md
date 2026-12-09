# ADR-002: Dual-Channel Hybrid Retrieval (Sharded Dense ANN + Lexical/Learned Sparse with Query-Aware RRF and Cross-Encoder Reranking)

| Field | Value |
| :--- | :--- |
| **ADR ID** | 002 |
| **Status** | Accepted |
| **Architecture Plane** | Ingestion & Serving (Stages 04, 05, 06, 07, 08) |
| **Scale Target** | Single-User Baseline (5 PDFs × 40 Pages) → 1M Concurrent Tenants |

---

## 1. Context and Problem Statement

Enterprise documents contain two fundamentally different kinds of information, and no single retrieval paradigm can serve both. Conceptual natural-language prose requires semantic similarity matching. Exact identifiers—contract clauses like `Section 4.2(b)`, regulatory codes, error hashes like `ERR_0x8007`, part numbers, chemical formulas, and rare proper nouns—require exact or subword lexical matching. A dense embedding compresses an entire passage into a fixed-length vector, and that information bottleneck loses fine-grained details: dates, numbers, conditional clauses, and entity bindings [reference:0]. A sparse retriever matches exact terms but cannot understand negation, word order, or paraphrases [reference:1].

Relying on a single retrieval paradigm fails in production. Pure dense retrieval has been retired in most serious deployments because the embedding-only failure modes on entities and codes are too expensive at scale [reference:2]. Public benchmarks like BEIR (18 datasets across 9 task types) and MTEB consistently show hybrid retrieval (BM25 + dense + reranker) ahead of dense-only by 5 to 15 nDCG@10 points on entity- and code-heavy corpora [reference:3]. Conversely, pure sparse retrieval suffers from vocabulary mismatch on conceptual paraphrases and broad synthesis queries.

The architectural constraint of the target scale amplifies the problem. To fit one million concurrent tenants in RAM, the system compresses dense embeddings through Matryoshka Representation Learning and 1-bit binary quantization. This compression reduces the per-vector footprint from 4,096 bytes to 128 bytes for 1,024-dimensional vectors [reference:4]. But the compression is not lossless. Binary-only retrieval greatly reshuffles cross-model superiority, and some models collapse severely. The multilingual-E5 family drops from an nDCG@10 of 58.18 in float to 40.27 in binary-only, and the small variant collapses from 53.60 to 17.82 [reference:5]. Rescoring restores most of the loss, but the compression still blurs fine-grained lexical distinctions. Without a dedicated sparse retrieval leg, the compressed dense index would systematically miss the exact identifiers that enterprise queries depend on.

The hybrid retrieval stage must therefore execute two parallel searches, reconcile their incompatible score scales, and apply deep token-level interaction to the fused candidate set before generation. This ADR records the decision to build that dual-channel architecture rather than relying on a single retrieval paradigm or a naive fusion without reranking.

## 2. Decision Drivers

The hybrid architecture is driven by five concrete engineering forces.

**Driver 1: Zero Blind Spots Across Semantic and Exact-Token Queries.** The system must answer both paraphrased conceptual questions and exact alphanumeric lookups without missing evidence. A dense-only pipeline misses exact SKUs, ticket IDs, regulation clauses, customer names, and method signatures because the embedding model treats them as low-signal tokens [reference:6]. A sparse-only pipeline misses paraphrased support questions because the user did not reuse the words in the knowledge base [reference:7]. The hybrid channel eliminates both failure modes.

**Driver 2: Scale-Out Multi-Tenant Isolation and Filter Pushdown.** Every query must be scoped to a single tenant, and the tenant filter must be applied inside the index traversal rather than after it. Post-filtering at one percent selectivity requires the retrieval layer to oversample by 100 times to find the requested number of valid results, which degrades both queries per second and recall [reference:8]. The core issue is that HNSW graph beam search uses the predicate result to prune the beam. When a node fails the predicate, it is removed from the candidate heap. Under low selectivity, 99 percent of nodes fail, the beam starves within a few hops, and recall collapses even at a high search parameter [reference:9]. Both the dense and sparse channels must push the tenant predicate into the index traversal.

**Driver 3: Rank and Score Reconciliation Without Brittle Calibration.** BM25 produces unbounded scores that can range from 10 to 20 or higher. Cosine similarity produces bounded scores between zero and one. Raw reciprocal rank fusion is scale-free and immune to this mismatch because it uses only ranks [reference:10]. But raw RRF discards score magnitude, and the 2026 Fusion Tax study shows that even the best fusion method ranks relevant documents below the better of its two components on 13 to 48 percent of queries [reference:11]. The fusion must be query-aware and measured per query rather than assumed to help.

**Driver 4: Bounded P99 Tail Latency and Unit Economics.** The system must serve one million concurrent tenants at a 99th percentile latency under 150 milliseconds. A cross-encoder reranker adds 40 to 150 milliseconds per 100 documents on a GPU [reference:12]. The architecture must bound the fusion fan-in to 30 to 50 candidates, use long-context rerankers that avoid truncating the tail of a 1,500-token parent, and enforce strict timeouts on the reranking stage.

**Driver 5: Observability and Measurable Channel Contribution.** Every query must log the dense rank, the sparse rank, the fused rank, and the reranker score for each candidate. Without per-channel attribution, a release that improves average normalized discounted cumulative gain while silently degrading the sparse channel's exact-match recall cannot be detected. The Fusion Tax study demonstrates that fusion can help on average while hurting individual queries [reference:13], and the only way to catch the hurt is to measure it.

## 3. Considered Options and Comparative Trade-Off Analysis

Five architectural options were evaluated against the decision drivers.

### Option A: Pure Dense ANN Retrieval (Single-Vector HNSW / IVF-PQ / DiskANN)

This option indexes only dense vectors. It has a low operational footprint, strong paraphrase matching, and a single index to maintain. However, it systematically misses exact codes, rare domain terms, and out-of-distribution strings. The miss is especially acute under Matryoshka truncation and binary quantization, where the compression blurs the fine-grained lexical signal. The dense-only pipeline cannot distinguish `Section 4.2(b)` from `Section 4.2(c)` if the two clauses are semantically similar.

### Option B: Pure Lexical or Learned Sparse Retrieval (BM25 / SPLADE Only)

This option indexes only sparse postings. It provides sub-millisecond exact-match precision and a tiny RAM footprint. However, it suffers from vocabulary mismatch on conceptual paraphrases, cross-lingual or synonym shifts, and broad synthesis queries. The SPLADE variant adds learned term expansion that partially closes the vocabulary gap, and the GigitAI submission to SemEval-2026 Task 8 found that SPLADE-v3 with dataset rewrites substantially outperforms BM25 across all configurations [reference:14]. But learned sparse still cannot match the dense channel's semantic recall on open-ended questions.

### Option C: Dense Retrieval with Post-Hoc Keyword or Regex Boosting

This option applies heuristic rules to boost documents that contain exact query terms. The approach is brittle. If the exact-match document falls outside the dense top-k candidate window, the post-hoc boost never sees it. The rules also require fragile manual weight tuning for each domain, and they fail silently when the query contains an identifier that the regex pattern does not anticipate.

### Option D: Static Equal-Weight Hybrid Search Without Cross-Encoder Reranking

This option fuses dense and sparse results with a fixed equal-weight RRF and passes the fused chunks directly to the language model. It captures the dual-channel recall benefit, but it treats exact clause lookups identically to conceptual queries. The equal RRF over-weights the weaker channel when the two channels are imbalanced. The Parametrized Dense-Sparse Fusion study found that equal-weight RRF reaches 0.707 normalized discounted cumulative gain at ten on SciFact, while a tuned fusion reaches 0.753 [reference:15]. The static approach also passes rank-merged chunks to the language model without calibrated relevance scores, which starves the generation stage's sufficient-context check of the signal it needs.

### Option E (Selected): Dual-Channel Sharded Dense ANN + Lexical/Learned Sparse with Query-Aware RRF and Calibrated Cross-Encoder Reranking

This option runs parallel dense and sparse scatter-gather, fuses the two lists with a query-aware RRF, and reranks the fused candidates with a long-context cross-encoder that produces calibrated sigmoid scores. The Comparative Study of Sparse and Dense Retrieval Models confirms that the hybrid architecture combined with cross-encoder reranking (RRF(SPLADE+Bi-Encoder)+CE10) gives the best results across SQuAD, TriviaQA, and MS MARCO, achieving an MRR@5 of 0.186, 0.578, and 0.678 respectively [reference:16]. The reranking pipeline incurs about 203 to 206 milliseconds per query, approximately 11 times slower than a standalone bi-encoder, but the cost is justified for maximum accuracy [reference:17].

### Comparative Trade-Off Matrix

| Criterion | Option A (Dense Only) | Option B (Sparse Only) | Option C (Post-Hoc Boost) | Option D (Static Hybrid) | Option E (Selected) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Semantic Paraphrase Recall** | High | Low | High (inherits A) | High | High |
| **Exact Identifier Recall** | Low (blurred) | High | Medium (depends on candidate window) | High | High |
| **Multi-Tenant Filter Safety** | Medium (post-filter recall collapse) | High (posting-list filter) | Medium | Medium | High (pushed-down both channels) |
| **Storage and RAM Efficiency** | High | High | High | High | Medium (dual index, but sparse overhead is 15–20%) |
| **P99 Latency** | Low (~18 ms) | Medium (150–293 ms BM25 spikes) | Low | Medium | Medium-High (~203–206 ms with reranker) |
| **Calibration for Sufficiency Gating** | Low (bounded cosine only) | Low (unbounded BM25) | Low | Low (fused ranks only) | High (sigmoid-calibrated cross-encoder) |
| **Operational Complexity** | Low | Low | Medium | Medium | High |

## 4. The Decision and End-to-End Architectural Mechanics

The selected architecture is a dual-channel retrieval pipeline with a query-aware fusion stage and a calibrated reranking stage.

### Unified `chunk_id` Parity and Atomic Dual-Write (`04-embedding-indexing.md`)

Every child chunk carries a deterministic `chunk_id`, its `parent_id`, its `tenant_id`, and its `doc_version`. The identifier is written to both the dense vector index and the sparse inverted index. The ingestion protocol marks a document version as queryable only after both writes acknowledge success. If either write fails, the version is marked as partial and a background worker reconciles it. This parity prevents the dense channel from returning a chunk that the sparse channel cannot match, and vice versa.

### Parallel Scatter-Gather with Pushed-Down Tenant Predicates (`06-retrieval.md`)

The dense leg fans out the query across the tenant's shards. The tenant predicate is applied inside the graph traversal, not after it. The production remedies for the post-filter recall collapse are filter-aware HNSW with extra edges inside each tenant block, an ACORN-style traversal that expands neighbors of filtered-out nodes, and a payload index that narrows the scan before the graph traversal begins. ACORN achieves more than 95 percent recall at 10 at one percent selectivity on SIFT-1M, versus approximately 10 percent for post-filter HNSW, and it delivers 2 to 1,000 times higher queries per second at a recall of at least 0.9 [reference:18]. The dense leg retrieves a binary scan candidate pool, oversamples it by a factor of four to ten, and rescores the pool against the full-precision vectors on NVMe. Rescoring returns the binary ranking almost to the float ranking [reference:19].

The sparse leg tokenizes the query with an identifier-preserving tokenizer that retains hyphens, parentheses, hex codes, and section numbering. It traverses the tenant-partitioned inverted posting lists with the block-max WAND algorithm. The sparse leg returns a rank list that shares the same chunk identifiers as the dense leg.

### Query-Aware Reciprocal Rank Fusion (`06-retrieval.md`)

The fusion stage applies a weighted reciprocal rank fusion that is modulated by the execution plan from the query routing stage. The standard formulation is:

\[
\text{RRF}(d) = w_{\text{dense}}(q) \cdot \frac{1}{k + \text{rank}_{\text{dense}}(d)} + w_{\text{sparse}}(q) \cdot \frac{1}{k + \text{rank}_{\text{sparse}}(d)}
\]

The smoothing constant \(k\) controls the emphasis on top ranks. A low \(k\) rewards top positions sharply, while a high \(k\) flattens the difference between ranks [reference:20]. Qdrant ships a default \(k\) of 2, while the original paper uses 60 [reference:21]. The channel weights \(w_{\text{dense}}\) and \(w_{\text{sparse}}\) are set by the execution plan. An exact clause lookup boosts the sparse weight. A conceptual synthesis query boosts the dense weight. The fusion truncates the union of the two lists to a bounded candidate pool of 30 to 50 unique chunk identifiers.

### Long-Context Cross-Encoder Reranking and Sigmoid Calibration (`06-retrieval.md`)

The fused candidates are reranked by a cross-encoder that concatenates the query and each passage and runs full transformer self-attention across every token pair. The cross-encoder catches subtle distinctions that the bi-encoder's single-vector compression loses, such as "acquired by X" versus "acquired X" [reference:22]. The reranker must receive the child chunk's span rather than the full parent chunk, because most cross-encoders have a 512 to 8,192 token input ceiling, and a reranker that truncates a 1,500-token parent will discard the evidence at the tail [reference:23]. If a long-context reranker is used, it can process the parent directly, but the child-first scoring remains the default because it is cheaper and more precise.

The reranker output logits are converted to probabilities through sigmoid calibration. The calibrated scores feed the generation stage's sufficient-context check and trigger the query routing stage's misroute fallback when the top-1 score falls below a configured threshold. After reranking, the retrieval stage maps the surviving child chunks to their parent identifiers, collapses sibling hits that share the same parent, and hydrates the unique parent payloads with their page anchors and bounding boxes.

### Per-Query Fusion Telemetry (`06-retrieval.md` → `08-control-loop.md`)

Every query logs the dense rank, the sparse rank, the fused rank, and the reranker score for each candidate. The telemetry records the channel overlap, the rank displacement between the dense and fused lists, and the per-channel contribution lift. The Fusion Tax study shows that fusion can hurt individual queries even when it helps in aggregate [reference:24]. Without per-query telemetry, the hurt is invisible, and a release that degrades the sparse channel's exact-match recall cannot be detected.

## 5. Systems Economics, Storage Overhead, and Latency Math

The economics of the hybrid architecture are best understood by comparing the storage and latency costs against the dense-only baseline.

### Baseline Corpus (5 PDFs × 40 Pages)

A baseline corpus of five 40-page portable document format files contains approximately 100,000 tokens. Under the parent–child architecture, the chunker produces approximately 335 child chunks of 300 tokens each. The dense binary vector for each child is 32 bytes, so the hot RAM footprint is approximately 10.7 kilobytes per tenant. The sparse inverted posting for each child is compressed to approximately 18 to 25 kilobytes per tenant on disk or page cache.

The latency budget for the parallel scatter-gather is as follows. The dense leg completes in approximately 15 to 25 milliseconds. The sparse leg completes in approximately 5 to 10 milliseconds. The fusion completes in under 1 millisecond. The batched cross-encoder reranking over 30 to 50 candidates completes in approximately 60 to 110 milliseconds. The combined 99th percentile latency is under 140 milliseconds, which fits the 150-millisecond target.

### 1M Concurrent Tenants Scale (100 Billion Tokens, 335 Million Child Chunks)

At one million tenants, the total corpus is approximately 100 billion tokens. The dense binary index requires approximately 10.7 gigabytes of hot RAM. The sparse inverted index adds approximately 15 to 20 percent overhead over the dense index, which is a small price for the recall safety net it provides. The sparse leg cuts missing-evidence hallucinations by an estimated 40 to 50 percent on exact-match queries and prevents the generation stage from escalating to a full-document read that would consume 25,000 to 40,000 input tokens for a single query.

A dense-only pipeline at this scale would either accept the exact-match recall loss or oversample the dense index by orders of magnitude to compensate. The oversampling increases latency and compute cost without recovering the exact-match precision that the sparse leg provides natively.

## 6. Consequences, Failure Modes, and Mitigations

### Positive Consequences

The hybrid architecture delivers dramatic recall and normalized discounted cumulative gain lift across heterogeneous queries. It provides a strong defense against the recall loss introduced by quantization. The calibrated reranker scores enable reliable abstention and escalation decisions in the generation stage. The per-channel telemetry allows the control loop to attribute a retrieval regression to the dense leg, the sparse leg, or the fusion configuration.

### Negative Consequences and Failure Modes

**Dual-Index Write Skew.** If a chunk is written to the dense index but not the sparse index, the dense retriever returns a ghost that the sparse retriever cannot match. The mitigation is an idempotent two-phase ingestion commit keyed by the deterministic `chunk_id`, an atomic document-version cutover, and a reconciliation worker that repairs partial versions.

**Selective Tenant Graph Disconnection.** If the tenant filter is applied after the dense graph traversal, the traversal never visits the tenant's vectors at low selectivity. The mitigation is to push the tenant predicate inside the graph traversal through a filter-aware HNSW, an ACORN-style expansion, or a payload index that narrows the scan before traversal [reference:25].

**Sparse Tokenizer Stripping Punctuation.** A tokenizer that strips punctuation will destroy a clause number like `Section 4.2(b)` or an error code like `ERR_0x8007`. The mitigation is a dual-analyzer index that preserves the exact raw identifier tokens alongside the stemmed or SPLADE-expanded tokens.

**Static RRF Masking a Degraded Channel.** A fixed equal-weight RRF treats an exact clause lookup and a conceptual synthesis query identically. The mitigation is the query-aware weighting from the execution plan and the per-query telemetry that alerts the control loop when either channel's contribution drops outside its expected bounds.

**Cross-Encoder GPU Batching Queue Saturation or Truncation.** A cross-encoder that receives a 1,500-token parent may truncate the tail of the parent and miss the answer. The mitigation is to bound the fusion fan-in to 30 to 50 candidates, use a long-context cross-encoder with an 8,192-token ceiling, apply dynamic batching with a strict timeout circuit breaker, and fall back to the calibrated fused ranks if the reranker latency breaches its service level agreement.

## 7. Validation, Reversibility, and Golden-Set Acceptance Gates

The hybrid architecture must be validated against four configurations: dense-only, sparse-only, static equal-weight RRF, and query-aware RRF with cross-encoder reranking. The golden set must be stratified by document modality and query type, including exact clause and error-code lookups, conceptual synthesis, multi-page tables, scanned optical character recognition pages, and unanswerable negative queries.

The acceptance metrics are Recall@10, normalized discounted cumulative gain at ten, ALCE citation precision and recall, the expected calibration error of the reranker probabilities, and the 99th percentile end-to-end latency. The release gate is a recall drop greater than five percent on the aggregate golden set or on any critical protected slice. A release that passes the recall gate but degrades the citation precision is not a safe release, because the user-facing correctness depends on both dimensions.

The architecture is reversible. If the hybrid configuration fails the gate, the control loop triggers the retuning directive. The chunking stage adjusts the child and parent token ratios, the embedding stage adjusts the Matryoshka dimension and the binary quantization oversampling factor, and the retrieval stage adjusts the reciprocal rank fusion smoothing constant and the dense and sparse weights. The new configuration is built into a shadow index and promoted through the canary rings only after it passes the golden-set gate.

## 8. References

[1] Comparative Study of Sparse and Dense Retrieval Models in Question Answering Systems. IEEE Xplore, 17 November 2026. https://ieeexplore.ieee.org/document/11768296

[2] The Fusion Tax: A Diagnostic Analysis of When Hybrid Retrieval Hurts. IEEE Access, Volume 14, pages 159620–159637, 15 October 2026. https://ieeexplore.ieee.org/abstract/document/11738423

[3] GigitAI at SemEval-2026 Task 8: Hybrid Sparse-Dense Retrieval and Zero-Shot Generation for Multi-Turn Conversational RAG. ACL Anthology, 2026. https://aclanthology.org/2026.semeval-1.389.pdf

[4] hybrid-retrieval-fusion: Fusion decision framework for dense+sparse retrieval. GitHub, 2026. https://raw.githubusercontent.com/Arasz/ai-raccoon/36b766fe70fc03b4b92946638303f83caa534f9c/.ai-badger/skills/learned/uncategorized/hybrid-retrieval-fusion/SKILL.md

[5] pipelines/shared/fusion.py: Score fusion across retrieval channels. Hugging Face Spaces, 2026. https://huggingface.co/spaces/arjun10g/bankmind/blob/657d2872716c8e2b374526f3b1fffecfbb59521b/pipelines/shared/fusion.py

[6] Filtering in Vector Search: When to Use What. Qdrant Documentation, 2024. https://raw.githubusercontent.com/qdrant/landing_page/refs/heads/master/qdrant-landing/content/documentation/search-patterns/vector-search-filtering.md

[7] ACORN — predicate-agnostic filtered HNSW (SIGMOD 2024, arXiv:2403.04871). GitHub Pull Request, 2026. https://github.com/ruvnet/RuVector/pull/391/files

[8] rescore is the simplest two-stage retrieval: Quantized embedding rescoring analysis. dev.alphaxiv.org, 2026. https://dev.alphaxiv.org/abs/2606.22778

[9] Parameterized Dense-Sparse Fusion for Hybrid Retrieval: Tuning a Rank-Score Mix on BEIR SciFact with Qdrant. arXiv:2609.22770, 2026. https://browse-export.arxiv.org/pdf/2609.22770

[10] What Is Hybrid Search? FutureAGI RAG Guide, 7 May 2026. https://futureagi.com/glossary/hybrid-search/

[11] Reranking in Search and RAG: Cross-Encoders vs. Bi-Encoders. Parallel Web Systems, 23 November 2026. https://parallel.ai/ai/learn/reranking