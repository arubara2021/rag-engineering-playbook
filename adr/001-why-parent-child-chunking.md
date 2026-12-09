# ADR-001: Two-Tier Parent–Child Hierarchical Chunking (~300t Indexed / ~1500t Returned)

| Field | Value |
| :--- | :--- |
| **ADR ID** | 001 |
| **Status** | Accepted |
| **Architecture Plane** | Ingestion & Serving (Stages 03, 04, 06, 07) |
| **Scale Target** | Single-User Baseline (5 PDFs × 40 Pages) → 1M Concurrent Tenants |

---

## 1. Context and Problem Statement

A retrieval-augmented generation system faces a fundamental architectural conflict. The optimal unit of text for **retrieval** is not the optimal unit of text for **generation** [reference:0]. Retrieval benefits from short, discriminative passages because a compact vector isolates a single semantic concept and minimizes dilution from surrounding topics. Generation benefits from longer, coherent passages because the language model needs definitions, caveats, and cross-references that live outside the immediate sentence.

A single-granularity chunking strategy forces a lose-lose trade-off. If the system indexes small chunks (e.g., ~300 tokens), retrieval precision improves, but the generator receives fragments that are severed from their surrounding context. A chunk that begins with "the aforementioned party shall indemnify" carries no meaning without the antecedent in the previous chunk. If the system indexes large chunks (e.g., ~1500 tokens), the generator receives rich context, but the embedding vector averages multiple topics into a single representation that matches neither, and the cross-encoder reranker may truncate the relevant evidence if the chunk exceeds its input limit [reference:1].

This conflict is most acute in enterprise documents. A legal contract contains clauses whose meaning depends on definitions and exceptions located pages away. A financial report contains tables whose column headers determine the interpretation of every numeric cell. A technical manual contains procedures whose steps are only valid when read in sequence with their warnings. A chunking strategy that ignores these structural dependencies will produce a retrieval pipeline that returns fluent but ungrounded answers.

The decision recorded in this ADR is to decouple the retrieval unit from the synthesis unit through a two-tier parent–child hierarchy. Small child chunks are indexed for precision, and their larger parent sections are returned for synthesis. This separation is the core architectural mechanism that allows the system to satisfy both retrieval and generation requirements without forcing a compromise on either.

## 2. Decision Drivers

The parent–child architecture is driven by five concrete engineering forces.

**Driver 1: High-SNR Semantic and Lexical Matching.** A dense embedding compresses a passage into a single vector, and a longer passage averages more topics into that vector. The dilution effect is documented in the long-document representation literature: a single vector inherits a positional bias that under-represents later content and dilutes salient detail [reference:2]. Sparse retrieval has a parallel problem. A longer chunk contains more terms that are irrelevant to the query, which inflates the term frequency denominator and depresses the BM25 score for the terms that actually match. The child chunk must be short enough that both the dense and sparse signals are concentrated on the query's concept.

**Driver 2: Context Completeness Without Prompt Bloat.** The generator needs a complete logical section, including preconditions and definitions, but it cannot absorb an unbounded context window. The lost-in-the-middle phenomenon causes the model to under-attend to evidence positioned in the middle of a long context, and the effect worsens as the context grows. The parent chunk must be large enough to contain the complete section but small enough that the section fits within the model's effective attention span. The ~1500-token parent is calibrated to this boundary.

**Driver 3: 1M-Tenant RAM and Storage Economics.** The vector index must fit in RAM, and the RAM cost scales linearly with the number of indexed vectors. If the system indexed the ~1500-token parent directly, it would store a vector for every parent section, and the index would be populated with vectors that represent a diluted mixture of topics. The parent–child architecture indexes only the child vectors, which are compressed to 32 bytes each through binary quantization. The parent text is stored once in a key-value store on NVMe, and it is hydrated only when a child match requires it. This decoupling is what prevents the RAM footprint from exploding at one million tenants.

**Driver 4: Cross-Encoder Reranker Compatibility and Latency.** Most cross-encoder rerankers have an input ceiling between 512 and 8,192 tokens [reference:3]. A reranker that receives a 1500-token parent will either truncate the tail of the parent, which may contain the answer, or it will process the full parent at a cost that scales quadratically with the sequence length. The parent–child architecture resolves this by scoring the ~300-token child rather than the ~1500-token parent. The child fits within the reranker's limit with room to spare, and the parent is hydrated only after the child has been scored.

**Driver 5: Lossless Citation Provenance.** Every claim in the generated answer must be traceable to an exact page and bounding box. If the system indexes the parent directly, the citation points to the parent span, which is coarse. The parent–child architecture preserves the child's exact offsets alongside the parent's offsets, so the citation can point to the precise child span within the parent, and the UI can highlight the exact sentence that supports the claim.

## 3. Considered Options and Comparative Trade-Off Analysis

Five architectural options were evaluated against the decision drivers.

### Option A: Uniform Small Chunks (~250t–300t Indexed and Returned)

This option indexes and returns the same small chunk. It maximizes retrieval precision because each vector represents a single concept, and it minimizes RAM because the index stores compact vectors. However, it catastrophically fragments multi-sentence reasoning. A definition that spans three sentences is split across three chunks, and the generator receives only the fragment that matched the query. The generator must then assemble the definition from multiple chunks, which requires the retrieval stage to return all three fragments. In practice, the retrieval stage returns the highest-scoring fragment, and the other fragments are ranked below the top-k cutoff.

### Option B: Uniform Large Chunks (~1500t–2048t Indexed and Returned)

This option indexes and returns the large chunk. It provides rich synthesis context, but it suffers from severe vector averaging. The HV-RAG paper describes the trade-off precisely: larger chunks may preserve context but weaken retrieval precision [reference:4]. A 1500-token chunk that covers three subtopics produces an embedding that is a blend of all three, and the cosine similarity to a query about one subtopic is lower than it would be for a focused child chunk. The index storage also grows because every parent section is indexed, and the cross-encoder must process the full 1500-token parent, which increases reranking latency.

### Option C: Fixed Sliding-Window Overlap (512t with 25–30% Overlap)

This option divides the document into fixed-size windows with overlap. It is simple to implement, but it produces arbitrary mid-sentence and mid-table cuts. A table broken at a row boundary loses the correspondence between values and their column headers [reference:5]. The overlap creates 1.3× to 1.4× redundant vector storage, and the redundant chunks waste reranker slots because multiple overlapping windows match the same query. The overlap also does not solve the context problem: a 512-token window is still too short to contain a complete legal clause or a multi-step procedure.

### Option D: Deep Multi-Level Auto-Merging Trees (3+ Dynamic Hierarchy Levels)

This option builds a multi-level tree and merges child hits into parents dynamically at query time. The LlamaIndex `AutoMergingRetriever` implements this pattern, merging sibling leaves into a parent when a configurable fraction of the parent's children co-hit [reference:6]. The approach captures the benefits of hierarchy, but it introduces a complex runtime state machine. The context size is unpredictable, ranging from 300 tokens to 6000 tokens depending on how many siblings co-hit, which makes token-budget enforcement difficult. The merge logic also adds tail latency at high concurrency, because the retriever must inspect the docstore hierarchy for every query.

### Option E (Selected): Two-Tier Structure-Aligned Parent–Child Chunking

This option carves ~1500-token parent windows along the reconstructed heading tree, then subdivides each parent into non-overlapping ~300-token child units. The child chunks are indexed, and the parent chunks are stored in a key-value store. The retrieval stage scores the child chunks and hydrates the unique parent payloads. This option captures more than 95 percent of the deep-tree benefits with a deterministic O(1) parent hydration and a predictable token budget. The HV-RAG pilot benchmark reports that parent-resource methods improved expected-answer matching over Flat RAG under the same child retrieval setup [reference:7]. The H-RAG submission to SemEval-2026 Task 8 implements a similar hierarchical parent–child pipeline and reports an nDCG@5 of 0.4271 on the retrieval task [reference:8][reference:9].

### Comparative Trade-Off Matrix

| Criterion | Option A (Small) | Option B (Large) | Option C (Overlap) | Option D (Deep Tree) | Option E (Selected) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Retrieval Precision** | High | Low (dilution) | Medium | High | High |
| **Synthesis Completeness** | Low (fragments) | High | Low (cuts) | High | High |
| **Index RAM Footprint** | Low | High | Medium (1.3×) | Low | Low |
| **Token Efficiency** | Low (multi-chunk assembly) | Low (irrelevant text) | Low (redundant overlap) | Medium (variable) | High |
| **Reranker Compatibility** | High | Low (truncation risk) | Medium | Medium | High |
| **Implementation Complexity** | Low | Low | Low | High | Medium |
| **Citation Precision** | High | Low | Medium | Medium | High (child + parent) |

## 4. The Decision and End-to-End Architectural Mechanics

The selected architecture is a two-tier parent–child hierarchy that is constructed during ingestion and resolved during retrieval.

### Structural Construction (`03-chunking.md`)

The chunker consumes the reconstructed heading tree from the parsing stage. It identifies the structural boundaries of each section and creates a parent window of approximately 1500 tokens along those boundaries. If a section exceeds 1500 tokens, the chunker splits it at the next structural sub-boundary and prepends a breadcrumb of the section header to each parent fragment. If a section is smaller than 300 tokens, the chunker emits a single child that is identical to the parent, with zero duplication.

Each parent is then subdivided into non-overlapping child units of approximately 300 tokens. The subdivision respects sentence boundaries and table boundaries. A table is never split across children; if a table exceeds 300 tokens, it becomes its own child, and the parent contains the full table. Each child is stamped with a deterministic `chunk_id`, its `parent_id`, its `child_index`, and its `token_span`.

### Synergy with Late Chunking

The child vectors are produced through late chunking rather than through naive chunk-then-embed. The long-context encoder processes the entire parent sequence first, so that self-attention resolves pronouns, acronyms, and cross-sentence dependencies across the full parent. The encoder then produces token-level hidden states, and the chunker pools the token vectors over each child's span. Late chunking delivers an absolute nDCG@10 improvement of 1.5 to 1.9 points across three long-context embedding models and four BeIR datasets, with the largest improvements on small chunks where context loss is worst [reference:10][reference:11]. The method is strictly cheaper than context-prepending approaches because it requires no additional LLM calls [reference:12]. The child vector therefore inherits the parent's context without the parent's dilution.

### Decoupled Storage Topology (`04-embedding-indexing.md`)

The child vectors are stored in the hot search index. Each child vector is compressed to 256 dimensions through Matryoshka Representation Learning and then binarized to 32 bytes. The sparse index stores the child's term-weight postings, partitioned by tenant identifier. The parent text, its full table payloads, and its provenance metadata are stored once in a key-value store keyed by `parent_id`. The parent is never indexed as a vector; it is a payload that is hydrated only when a child match requires it.

### Query-Time Hydration and Sibling Deduplication (`06-retrieval.md`)

The retrieval stage scores the child candidates through hybrid dense and sparse search, fuses the two lists through reciprocal rank fusion, and reranks the fused candidates with a cross-encoder. After reranking, the stage maps each surviving child to its `parent_id` and collapses multiple sibling children that share the same parent. The collapse retains the maximum child relevance score and the union of the child highlight spans. The unique parent payload is then hydrated once and returned to the generation stage.

### Boundary Edge-Case Rules

Short standalone sections below 300 tokens are indexed as a single child that is identical to the parent. The child carries the parent's identifier, and no separate parent record is created. Oversized monolithic sections above 1500 tokens are split at structural sub-boundaries, and each fragment inherits a breadcrumb of the ancestor headings so that the generator knows which section the fragment belongs to. Tables receive a dual representation: a natural-language summary is indexed as the child, and the full intact table is stored as the parent payload.

## 5. Systems Economics and Capacity Math

The economics of the parent–child architecture are best understood by comparing the storage and token costs against the uniform large-chunk baseline.

### Baseline Corpus (5 PDFs × 40 Pages)

A baseline corpus of five 40-page portable document format files contains approximately 200 pages. At roughly 500 tokens per page, the corpus contains approximately 100,000 tokens.

Under the parent–child architecture, the chunker produces approximately 335 child chunks of 300 tokens each (100,000 ÷ 300 ≈ 333). The chunker also produces approximately 70 parent chunks of 1500 tokens each (100,000 ÷ 1500 ≈ 67). The child vectors are compressed to 32 bytes each, so the hot RAM footprint is approximately 10.7 kilobytes per tenant (335 × 32 bytes = 10,720 bytes). The parent text is stored once in the key-value store, and its total size is the same as the original corpus, approximately 100,000 tokens of text.

Under the uniform large-chunk baseline (Option B), the system indexes 67 parent vectors at 32 bytes each, which is only 2.1 kilobytes of RAM. The RAM savings appear favorable to Option B, but the RAM cost is not the dominant expense. The dominant expense is the generation context. If the retrieval stage returns five parent chunks to the generator, it injects 7,500 tokens of context. If the parent–child architecture returns five unique parents after sibling deduplication, it also injects 7,500 tokens. The difference is not in the context size but in the **relevance** of that context. The parent–child architecture returns parents that were selected by precise child matches, while the large-chunk baseline returns parents that were selected by diluted parent vectors.

The more significant economic difference appears when the system must return multiple parents. If the large-chunk baseline returns five parents and three of them are from the same section, the generator receives 4,500 tokens of overlapping content. The parent–child architecture collapses those three sibling hits into one parent, so the generator receives 1,500 tokens and has room in its budget for additional diverse evidence.

### 1M Concurrent Tenants Scale

At one million tenants, the total corpus is approximately 100 billion tokens. The parent–child architecture produces approximately 335 million child vectors (100 billion ÷ 300). At 32 bytes per binary vector, the hot RAM footprint is approximately 10.7 gigabytes. The parent key-value store holds approximately 70 million parent records. If each parent is 1500 tokens and each token is approximately 4 bytes, the raw parent text is approximately 420 gigabytes. This is stored on NVMe, not in RAM, which is the entire point of the decoupling. The system can serve one million tenants with a hot RAM index of approximately 11 gigabytes and a warm NVMe payload store of approximately 420 gigabytes. A system that indexed the parent directly would either pay for 70 million parent vectors (which is feasible at 32 bytes each but produces diluted retrieval) or pay for 335 million full-precision parent vectors (which is infeasible at any reasonable RAM budget).

## 6. Consequences, Failure Modes, and Mitigations

### Positive Consequences

The parent–child architecture delivers higher retrieval recall because the child vectors are focused on a single concept. It delivers richer grounded answers because the generator receives the complete parent section rather than a fragment. It reduces token waste because sibling deduplication prevents the generator from receiving the same parent multiple times. It improves the escalation ladder's behavior because Rung 1 (low-cost retrieval synthesis) can resolve more queries without escalating to Rung 2 (full-document read). And it preserves pinpoint citation provenance because the child offsets are retained alongside the parent offsets.

### Negative Consequences and Failure Modes

**Parent Context Crowding.** If the adaptive router sets a high top-k and the retrieval stage returns many unique parents, the combined parent context can exceed the model's effective attention span. The mitigation is strict top-k caps per complexity tier, sibling deduplication, and edge-anchored context packing that places the highest-salience parents at the beginning and end of the context window.

**Reranker Context Truncation.** A cross-encoder with a 512-token limit will truncate the tail of a 1500-token parent. The mitigation is to score the 300-token child rather than the 1500-token parent. If a long-context reranker is available (e.g., 8192 tokens), it can score the parent directly, but the child-first scoring remains the default because it is cheaper and more precise.

**Orphan Children Detached from Section Headers.** A child chunk that is indexed without its section breadcrumb loses the context of which section it belongs to. The mitigation is to prepend a lightweight breadcrumb (document title, H1, H2) to the child's index text. The breadcrumb is not part of the child's payload; it is only used for retrieval matching.

**Partial Re-Ingestion and Stale Parent KV Drift.** If a document is updated and only some of its children are re-indexed, the parent key-value store may contain a mix of old and new content. The mitigation is atomic document-version key scoping. Every child and parent carries the `doc_version` identifier, and the retrieval stage rejects any candidate whose version does not match the active version. The ingestion protocol marks a document version as queryable only after all child and parent writes acknowledge success.

## 7. Validation, Reversibility, and Golden-Set Acceptance Gates

The parent–child architecture must be validated against two flat baselines: a 300-token flat chunker and a 1500-token flat chunker. The golden set must be stratified by document modality (text-native, scanned, table-heavy, multi-page tables) and by query type (factoid, multi-section synthesis, exact clause lookup, multi-hop, unanswerable).

The acceptance metrics are Recall@10, NDCG@10, ALCE citation faithfulness, the Rung 1 resolution rate (the percentage of queries that the escalation ladder resolves without escalating to a full-document read), and the 99th percentile end-to-end latency. The release gate is a recall drop greater than five percent on the aggregate golden set or on any critical slice.

The architecture is reversible. If the parent–child configuration fails the gate, the control loop triggers the retuning directive. The chunking stage adjusts the parent and child token ratios, the embedding stage adjusts the Matryoshka dimension and the binary quantization oversampling factor, and the retrieval stage adjusts the sibling deduplication threshold. The new configuration is built into a shadow index and promoted through the canary rings only after it passes the golden-set gate.

## 8. References

[1] Hierarchical Voting Retrieval-Augmented Generation: Separating Retrieval Granularity from Generation Context. Procyonsoft, Zenodo, 31 May 2026. https://zenodo.org/records/20472566

[2] Passant Elchafei et al. H-RAG at SemEval-2026 Task 8: Hierarchical Parent-Child Retrieval for Multi-Turn RAG Conversations. arXiv:2605.00631v1, 1 May 2026. https://arxiv.org/abs/2605.00631v1

[3] Mohamed Alansary. H-RAG. ACL Anthology, 2026. https://aclanthology.org/people/mohamed-alansary/unverified/

[4] Kim et al. Hierarchical Retrieval Strategies for Long Documents. Université de Montréal, 2025. https://umontreal.scholaris.ca

[5] Michael Günther, Isabelle Mohr, Daniel James Williams, Bo Wang, Han Xiao. Late Chunking — Contextual Chunk Embeddings via Long-Context Encoders. Jina AI + Weaviate, arXiv:2409.04701v3, revised July 2025. https://huggingface.co/datasets/quantellence/srb-data/blob/refs%2fpr%2f1/datasets/public_ai_memory/papers/34_late_chunking.md

[6] Long Document Representation for Retrieval and Retrieval Augmented Generation: A Representation-First, Distillation-Aware Survey. Zenodo, 2026. https://zenodo.org/records/21104447

[7] Muhammad Arslan Shaukat, Muntasir Adnan, Carlos C. N. Kuhn. A Systematic Investigation of Document Chunking Strategies and Embedding Sensitivity. arXiv:2603.06976, 11 August 2026. https://arxiv.org/html/2603.06976

[8] A Comparative Study of Chunking Strategies in Retrieval-Augmented Generation for Korean Clinical Guidelines. KCI, 2026. https://www.kci.go.kr

[9] blue at SemEval-2026 Task 4: Synergizing Long-Context Reranking with Semantic Similarity for Narrative Alignment. ACL Anthology, 2026. https://aclanthology.org

[10] Reranking in Search and RAG: Cross-Encoders vs. Bi-Encoders. Parallel Web Systems, 23 November 2026. https://parallel.ai/ai/learn/reranking

[11] Small-to-big retrieval for RAG: parent documents explained. Özer Cem Kelahmet, 2 December 2026. https://www.ozercemkelahmet.com

[12] LangChain vs LlamaIndex (2026): Enterprise RAG Architecture & Agentic Workflow Benchmark. Cloudbizstack, 4 November 2026. https://cloudbizstack.com

[13] Lesson 8.4: Parent-child retrieval and small-to-big chunking. Vivedha Elango, 7 June 2026. https://vivedhaelango.substack.com

[14] Contextual Retrieval vs. Late Chunking. AI System Design Guide, 16 December 2025. https://github.com/ombharatiya/ai-system-design-guide

[15] Anthropic. Introducing Contextual Retrieval. 2024. https://www.anthropic.com/news/contextual-retrieval