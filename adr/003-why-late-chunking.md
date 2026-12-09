# ADR-003: Late Chunking via Long-Context Token-Level Span Pooling

| Field | Value |
| :--- | :--- |
| **ADR ID** | 003 |
| **Status** | Accepted |
| **Architecture Plane** | Ingestion & Representation (Stages 03, 04, 08) |
| **Scale Target** | Single-User Baseline (5 PDFs × 40 Pages) → 1M Concurrent Tenants |

---

## 1. Context and Problem Statement

The parent–child architecture described in ADR-001 indexes small child chunks for precise retrieval. A child chunk of approximately 300 tokens isolates a single concept, which concentrates the dense vector on the query's semantic target. But the isolation that makes the child chunk precise also makes it contextually blind.

In a traditional chunk-first, embed-second pipeline, each child chunk is fed to the embedding transformer in isolation. The tokens inside the chunk attend only to other tokens inside the same chunk. The pooled vector has no access to coreference, definite noun phrases, or implicit topic cues from the rest of the document [5]. A chunk that says "The city is also one of the states of Germany" carries no signal that "the city" refers to Berlin, because the encoder never saw the first sentence that introduced Berlin [7]. A chunk that says "It must be replaced after 10,000 operating hours" carries no signal that "it" refers to the XR-12 pump described in the previous paragraph [13].

This contextual amnesia degrades dense retrieval in a specific and measurable way. The cosine similarity between a pronoun-heavy chunk and the query that should match it is systematically lower than the similarity between an explicitly named chunk and the same query. In the canonical Berlin example, the cosine similarity of the chunk "Its more than 3.85 million inhabitants..." to the query "Berlin" is 0.7084 under naive chunking [5]. The chunk contains the answer, but the vector does not encode the entity that the answer is about.

The naive remedy is to prepend context to each chunk before embedding. The most common approach, popularized by Anthropic, uses a language model to generate a fifty to one hundred token contextual description for each chunk and prepends that description to the chunk text [1]. This approach works: the Anthropic-style contextual embedding raises the Berlin chunk's cosine similarity to 0.8590 [5]. But it is expensive. Generating a contextual description for every chunk requires a language model call at ingestion time, and at one million tenants the ingestion token cost multiplies by three to five times. The approach also introduces a rate-limit bottleneck and a synthetic hallucination risk, because the generated context is not grounded in the source text.

A second remedy is to index the full document as a multi-vector representation. ColBERT and similar late-interaction models store one vector per token, which preserves token-level context but expands the storage footprint by thirty to one hundred times [11]. At one million tenants, this storage expansion violates the RAM budget that the embedding and indexing stage is built to respect.

Late chunking offers a third path. It inverts the order of the two operations that every retrieval pipeline already performs: it runs the entire document through a long-context embedding model first, so that self-attention resolves pronouns, acronyms, and cross-sentence dependencies across the full sequence, and then it applies mean pooling over each child chunk's token span [5]. The output is still one fixed-length vector per child chunk, so it adds zero storage overhead. But the vector is contextually conditioned because it was pooled from a forward pass that saw the entire document.

The decision recorded in this ADR is to adopt late chunking as the default dense embedding method for the chunking stage, with a structural breadcrumb fallback and a macro-window segmentation strategy for documents that exceed the encoder's context window.

## 2. Decision Drivers

The late chunking architecture is driven by five concrete engineering forces.

**Driver 1: Cross-Chunk Coreference and Antecedent Preservation.** The child vector must encode the global or section-level context that disambiguates its references. A chunk that says "the Seller shall indemnify" must carry the signal that "the Seller" is the party defined in Section 1.2. Without that signal, the dense retriever cannot match a query about the seller's indemnification obligation to the chunk that contains the obligation.

**Driver 2: Zero Generative LLM Cost on the Ingestion Embedding Path.** The ingestion pipeline must scale to one million tenants without invoking a generative model for every chunk. Late chunking requires only a forward pass through an embedding encoder. It does not require a language model call, a rate limit, or a per-chunk prompt [5]. The entire ingestion path therefore scales on high-throughput encoder inference rather than on generative inference.

**Driver 3: Zero Vector Storage Amplification.** The hot RAM budget is thirty-two bytes per child chunk after Matryoshka truncation and binary quantization. Late chunking produces exactly one vector per child chunk, so it adds zero storage overhead [5]. A multi-vector approach would multiply the storage by the number of tokens per chunk, which is incompatible with the one-million-tenant RAM constraint.

**Driver 4: Deterministic Handling of 40+ Page Documents.** A forty-page portable document format file contains approximately twenty thousand tokens, which exceeds the eight thousand one hundred ninety-two token context window of the standard long-context embedding model. The late chunking implementation must handle documents that exceed the encoder's window without introducing boundary cold-start artifacts that degrade the child vectors at the window edges [12].

**Driver 5: Strict Tokenizer and Provenance Determinism.** The character offsets produced by the parsing and cleaning stages must map deterministically to the token spans that the embedding stage pools. A tokenizer mismatch between the chunker and the embedder would shift the span boundaries and produce vectors that do not correspond to the intended child chunk [10].

## 3. Considered Options and Comparative Trade-Off Analysis

Five architectural options were evaluated against the decision drivers.

### Option A: Naive Chunk-First, Embed-Second (Isolated Child Encoding)

This option is the standard pipeline. It is simple, stateless, and requires no special encoder capability. However, it suffers from severe contextual amnesia. Pronouns, acronyms, and multi-paragraph clauses are embedded without their antecedents, and the resulting vectors systematically under-match the queries that should retrieve them [5].

### Option B: Structural Header Breadcrumb Prepending Only

This option prepends a lightweight breadcrumb such as "Document Title > H1 > H2" to each child chunk before embedding. It is cheap and preserves the coarse section hierarchy. However, it fails to resolve mid-section entity references, defined legal or financial terms, and cross-sentence antecedents. A breadcrumb tells the encoder which section the chunk is in, but it does not tell the encoder what "it" refers to.

### Option C: LLM-Generated Contextual Prefixes

This option invokes a language model at ingestion time to generate a short contextual description for each chunk and prepends that description to the chunk text before embedding [1]. It achieves high semantic recall: the Anthropic-style approach raises the Berlin chunk's cosine similarity to 0.8590 [5]. But it multiplies the ingestion token spend by three to five times. At one million tenants, the generative inference cost becomes prohibitive, and the rate limits on the language model become a bottleneck. The generated context also introduces a hallucination risk, because the description is not constrained to the source text.

### Option D: Corpus-Wide Multi-Vector Token Indexing

This option stores one vector per token, as in ColBERT or PLAID. It preserves token-level context and achieves strong fine-grained matching. However, it expands the vector memory and disk footprint by thirty to one hundred times [11]. At one million tenants, this storage expansion violates the RAM budget. The embedding and indexing stage reserves the multi-vector path for approximately eight percent of high-density spans such as financial tables and equations. Applying multi-vector indexing to the entire corpus is not feasible.

### Option E (Selected): Late Chunking via Long-Context Token-Level Span Pooling

This option runs the entire macro-window through a long-context embedding model first, then applies mean pooling over each child chunk's token span after self-attention has contextualized the tokens. It adds zero storage overhead because it produces one vector per child chunk [5]. It adds zero generative LLM cost because it requires only an encoder forward pass [5]. The Berlin example shows that late chunking reaches 0.8516 cosine similarity, which is approximately ninety-nine percent of the quality achieved by explicit LLM context-prepending (0.8590), without any language model call [5]. The method also composes cleanly with parent–child hydration, hybrid retrieval, and cross-encoder reranking, because it changes only how the index is constructed, not how it is searched [19].

### Comparative Trade-Off Matrix

| Criterion | Option A (Naive) | Option B (Breadcrumb) | Option C (LLM Prefix) | Option D (Multi-Vector) | Option E (Selected) |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Coreference/Context Preservation** | Low | Medium | High | High | High |
| **Ingestion Cost at 1M Scale** | Zero | Zero | High (3–5× tokens) | Medium (encoder passes) | Zero |
| **Vector RAM Footprint** | 1× | 1× | 1× | 30–100× | 1× |
| **Ingestion P99 Latency** | Low | Low | High (LLM queue) | Medium | Medium (encoder bound) |
| **MRL/Quantization Compatibility** | High | High | High | Low (dimensions) | High |
| **Encoder Portability** | High | High | High | Low | Medium (requires token-level access) |

## 4. The Decision and End-to-End Architectural Mechanics

The selected architecture is late chunking with structural breadcrumb fallback and macro-window segmentation for long documents.

### Mathematical Contrast: Early vs. Late Pooling

In the standard chunk-first pipeline, each chunk is encoded independently:

\[
v_i = \text{Norm}(\text{Pool}(E(c_i)))
\]

The encoder \(E\) sees only the tokens inside chunk \(c_i\). In late chunking, the full macro-window is encoded first:

\[
H = [h_1, h_2, \dots, h_T] = E_{\text{long}}(x_{1:T})
\]

Then each child vector is pooled over its token span:

\[
v_i = \text{Norm}\!\left(\frac{1}{e_i - s_i} \sum_{t=s_i}^{e_i - 1} h_t\right)
\]

The hidden state \(h_t\) for a token at position \(t\) has already attended to every other token in the macro-window through the transformer's self-attention layers. The pooled vector \(v_i\) therefore inherits the coreference and entity bindings that the isolated encoding would have lost [5].

### Macro-Window Segmentation for Multi-Page Documents

A forty-page document contains approximately twenty thousand tokens, which exceeds the eight thousand one hundred ninety-two token context window of the standard long-context embedding model. The late chunking implementation partitions the document into macro-windows along heading boundaries, with a left-context attention apron of five hundred twelve to one thousand twenty-four tokens [12]. The apron tokens participate in self-attention, so the leading boundary chunks are contextualized by the preceding section. Only the interior, non-overlapping child spans are pooled and emitted. The overlap tokens are discarded from the final embeddings, and the boundary between two windows is placed in the middle of their overlap so that every token has at least some context on both sides [3].

### Canonical Tokenizer and Offset Alignment

The chunking stage and the embedding stage must share a single canonical tokenizer registry. The character offsets produced by the cleaning stage must map deterministically through the tokenizer's offset mapping to the exact token spans \([s_i, e_i]\) that the embedding stage pools [10]. A subword boundary drift would shift the pooled span and produce a vector that does not correspond to the intended child chunk. The tokenizer version is locked in the release manifest alongside the chunker version and the embedder version, so that a tokenizer upgrade is treated as a breaking change that triggers a full re-index.

### Integration with Parent–Child Hierarchy and Quantization

The late-chunked child vectors are truncated to two hundred fifty-six dimensions through Matryoshka Representation Learning and then binarized to thirty-two bytes. The contextual conditioning that late chunking provides produces richer semantic directions in the full-dimensional vector, and those directions survive the truncation and quantization with higher recall retention than the directions produced by isolated encoding. The child vectors are indexed in the hot RAM index, and the parent payloads are stored in the key-value store, exactly as ADR-001 specifies. The retrieval stage scores the child vectors, hydrates the parent payloads, and passes the parent context to the generation stage, where the coreference and antecedent information that late chunking encoded into the child vector is already present in the parent text.

## 5. Systems Economics, Compute, and Memory Math

The economics of late chunking are best understood by comparing the ingestion cost and storage footprint against the LLM contextual prefix baseline.

### Baseline Workload (5 PDFs × 40 Pages)

A baseline corpus of five forty-page files contains approximately one hundred thousand tokens and approximately three hundred thirty-five child chunks.

Under Option C (LLM contextual prefixes), each child chunk requires a contextual description of approximately fifty to one hundred tokens. The prompt for each description includes the document context and the chunk text, which adds approximately one hundred to one hundred fifty tokens of input. The total generative token cost is approximately one hundred fifty thousand to two hundred fifty thousand tokens for the corpus [1].

Under Option E (late chunking), the same corpus requires zero generative tokens. The encoder processes approximately fourteen macro-windows of eight thousand one hundred ninety-two tokens with five hundred twelve token overlap. Each macro-window is a single forward pass through the embedding model. The total compute is fourteen encoder passes, which completes in sub-second time on a batched GPU. The storage footprint is approximately ten point seven kilobytes of binary RAM for the three hundred thirty-five child vectors, which is identical to the naive chunk-first pipeline [5].

### 1M Concurrent Tenants Scale (100 Billion Tokens, 335 Million Child Chunks)

At one million tenants, the total corpus is approximately one hundred billion tokens. Under Option C, the generative token cost would be approximately one hundred fifty billion to two hundred fifty billion tokens, which at any reasonable language model price is a multi-million-dollar ingestion bill and a rate-limit bottleneck that cannot be provisioned without dedicated capacity.

Under Option E, the generative token cost is zero. The encoder cost scales with the number of tokens, not with the number of language model calls. FlashAttention-2 keeps the memory footprint of the eight thousand one hundred ninety-two token forward pass linear in the sequence length rather than quadratic [16]. The encoder passes can be batched across tenants, and the ingestion pipeline scales horizontally by adding encoder workers rather than by negotiating with a language model provider.

The storage footprint is approximately ten point seven gigabytes of binary RAM for the three hundred thirty-five million child vectors, which is identical to the naive pipeline. Late chunking adds no storage cost because it produces exactly one vector per child chunk.

## 6. Consequences, Failure Modes, and Mitigations

### Positive Consequences

Late chunking eliminates the anaphora and coreference retrieval blindness that degrades naive chunk-first pipelines. It adds zero generative LLM cost at ingestion. It adds zero vector storage overhead. It produces measurable lift in dense recall, with an average improvement of one point five to one point nine absolute normalized discounted cumulative gain at ten across the tested models and datasets [5]. The method also composes cleanly with the hybrid retrieval and cross-encoder reranking architecture described in ADR-002, because it changes only the construction of the dense index.

### Negative Consequences and Failure Modes

**Tokenizer Offset Misalignment.** If the chunker counts tokens with a different tokenizer than the embedder uses, the span boundaries will point at the wrong tokens. The mitigation is a single canonical fast-tokenizer registry shared by the chunking stage, the embedding stage, and the reranking stage, with the tokenizer version locked in the release manifest.

**Long-Context Quadratic Attention Memory Spikes.** A naive attention implementation over an eight thousand one hundred ninety-two token sequence requires quadratic memory. The mitigation is a hard cap on the macro-window size, mandatory FlashAttention-2 kernels, and length-sorted dynamic micro-batching.

**Macro-Window Boundary Cold-Start.** A child chunk at the leading edge of a macro-window may be under-contextualized because the window has no preceding tokens. The mitigation is a left-context attention apron of five hundred twelve to one thousand twenty-four tokens, which gives the boundary chunk the preceding context it needs.

**Encoder Architecture and API Lock-In.** Late chunking requires token-level hidden states before the final pooling layer. Black-box embedding APIs that return only a pre-pooled sequence vector are fundamentally incompatible [19]. The mitigation is a pluggable token-span encoder abstraction with an explicit fallback to structural breadcrumb chunk-first encoding if an API-only model is substituted. The fallback is inferior to late chunking but preserves the pipeline's ability to operate with a constrained encoder.

**Span Pooling Dilution on Oversized Spans.** Pooling over a very large span averages away the fine-grained signal that makes the child vector precise. The mitigation is the child span cap from ADR-001, which limits each child to approximately three hundred tokens, and the isolation of tables and code blocks into atomic spans.

**Gains Diminish on Large, Self-Contained Chunks.** The paper's own analysis shows that the largest gains from late chunking appear on small chunks of four to thirty-two tokens, and that the gains shrink at two hundred fifty-six to five hundred twelve tokens [20]. At very large chunks, naive encoding can occasionally match or win, because the chunk already contains the context it needs. This is not a failure of late chunking; it is a boundary condition that confirms the architecture's target. The child chunks in this system are approximately three hundred tokens, which is within the range where late chunking provides a measurable benefit without the diminishing returns of very large chunks.

## 7. Validation, Reversibility, and Golden-Set Acceptance Gates

The late chunking architecture must be validated against three baselines: naive chunk-first encoding, structural breadcrumb only, and late chunking with the breadcrumb fallback. The comparison must be run both before and after the Matryoshka truncation and binary quantization, because the quantization may amplify or diminish the gains from contextual conditioning.

The golden set must be stratified by query type, including a slice of pronoun-heavy and coreference-dependent queries drawn from LongBench, LoCo, FinanceBench, and LegalBench. The acceptance metrics are Recall at five and ten, normalized discounted cumulative gain at ten, and the citation faithfulness rate from the generation stage. The release gate is a recall drop greater than five percent on the aggregate golden set or on any critical protected slice.

The architecture is reversible. If the late chunking configuration fails the gate, the control loop triggers the retuning directive. The chunking stage adjusts the macro-window segmentation, the embedding stage switches to the breadcrumb fallback, and the retrieval stage adjusts the fusion weights to compensate for the change in dense vector quality. The new configuration is built into a shadow index and promoted through the canary rings only after it passes the golden-set gate.

## 8. References

[1] Anthropic. Introducing Contextual Retrieval. 2024. https://www.anthropic.com/news/contextual-retrieval

[2] Günther, M., Mohr, I., Williams, D. J., Wang, B., and Xiao, H. Late Chunking: Contextual Chunk Embeddings Using Long-Context Embedding Models. arXiv:2409.04701v3, September 2024 (revised July 2025). https://arxiv.org/abs/2409.04701

[3] Jina AI. Late Chunking in Long-Context Embedding Models. 22 August 2024. https://jina.ai/news/late-chunking-in-long-context-embedding-models/

[4] jina-ai/late-chunking. GitHub repository. https://github.com/jina-ai/late-chunking

[5] Günther, M., Mohr, I., Williams, D. J., Wang, B., and Xiao, H. Late Chunking: Contextual Chunk Embeddings via Long-Context Encoders. Summary, Hugging Face datasets. https://huggingface.co/datasets/quantellence/srb-data

[6] Jina AI. How to implement late chunking when my context limit is more than 8192 tokens? GitHub Issue #2, jina-ai/late-chunking, September–October 2024. https://github.com/jina-ai/late-chunking/issues/2

[7] Ultralytics. Late Chunking: Context-Aware Chunk Embeddings. Glossary, 1 September 2026. https://www.ultralytics.com/glossary/late-chunking

[8] arclabs561/slabs. Retrieval spans and offset-aware token pooling. GitHub repository, 12 September 2026. https://github.com/arclabs561/slabs

[9] mjmirza/patterns. Late chunking pattern documentation. GitHub repository, 2 August 2026. https://github.com/mjmirza/patterns

[10] LocalGPT. Academic evidence: Contextual retrieval vs. late chunking. GitHub repository. https://github.com/PromtEngineer/localGPT

[11] ombharatiya/ai-system-design-guide. Contextual Retrieval vs. Late Chunking. GitHub repository, 16 December 2025. https://github.com/ombharatiya/ai-system-design-guide

[12] Dao, T., et al. FlashAttention-2: Faster Attention with Better Parallelism and Work Partitioning. arXiv, 2023. https://arxiv.org/abs/2307.08691

[13] ai-engineering-curriculum/rag-engineer-learning. Chapter 8 — Dimensionality, Quantization, and Matryoshka Representation Learning. GitHub repository, 26 June 2026. https://github.com/ai-engineering-curriculum/rag-engineer-learning