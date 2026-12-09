# Step 3: Document Chunking and Context Preservation

## Overview of the Chunking Stage

The chunking stage is the fourth layer of the retrieval augmented generation pipeline. This layer receives the cleaned, structure-preserved document tree from the cleaning stage and transforms it into discrete retrieval and synthesis units. The chunking stage is the structural-to-semantic bridge between the cleaning stage and the embedding and indexing stage. A document tree with headings, tables, and provenance metadata is not yet searchable. The chunking stage decides which spans of that tree become vectors, which spans become payloads, and how the two are linked.

A naive chunking layer splits the document into fixed-size windows of a configured token count with a fixed overlap. This approach fails at the target scale for five reasons. First, fixed windows sever cross-sentence coreferences. A pronoun whose antecedent appears in the previous sentence is isolated when the boundary falls between the two sentences, and the child chunk becomes semantically ambiguous. Second, fixed windows ampute multi-page clauses and procedures. A warranty clause that begins on page twelve and ends on page thirteen is split into two chunks, and the second chunk lacks the subject of the obligation. Third, fixed windows flatten tables. A twenty-row table that is split across four chunks delivers partial rows and columns to the language model, and the column headers that give the numbers meaning are separated from the data rows [10]. Fourth, fixed windows impose a single granularity on every document regardless of its intent. A legal contract requires clause-level boundaries, a technical manual requires procedure-level boundaries, and a narrative report requires paragraph-level boundaries. Fifth, overlap redundancy inflates index storage without proportional recall benefit, which matters when the index must be partitioned across tenants at one million concurrent users.

The chunking stage must therefore be intent-driven, structure-aware, and budget-aware. It consumes the document intent label from the parsing stage to select a boundary strategy. It consumes the heading tree and reading order from the parsing stage to place boundaries at authored structural edges rather than at arbitrary character counts. It consumes the protected table and code blocks from the parsing stage to ensure that atomic content is never bisected. And it emits a hierarchy of retrieval and synthesis units that the embedding stage, the retrieval stage, and the generation stage can use without re-parsing the document.

## Real-World Document Chunking Problems

The research and production literature from 2024 through 2026 documents a consistent set of chunking failure modes that degrade retrieval and generation quality even when parsing and cleaning are perfect.

Anaphora and pronoun isolation across chunk boundaries is the most common semantic failure. A chunk that begins with the phrase "this obligation" or "the aforementioned party" carries no meaning without the antecedent that appeared in the previous chunk. Late chunking research demonstrates that this loss of global context is a distinct problem from boundary detection, and that the two issues are almost orthogonal [7]. A pipeline that optimizes boundary detection but still embeds each chunk in isolation leaves the pronoun unresolved.

Structural amputation of multi-page clauses and procedures is the second failure mode. A fixed window does not know that a numbered clause extends beyond the page boundary. When the window cuts through the middle of clause 4.2, the first fragment contains the obligation and the second fragment contains the conditions, and neither fragment is complete. The cleaning stage preserves the page anchors that would allow reassembly, but the chunker must use those anchors rather than ignoring them.

Flattened or split tables losing column-header context are the third failure mode. A standard pipeline converts tables to Markdown or HTML and then applies a size-based chunker. For any table taller than the chunk size, the header row ends up in one chunk and the data rows land in others, and no row is ever orphaned from its headers [3]. The language model then sees a numeric value like 95.2 without knowing whether it represents accuracy, precision, or F1, and without knowing which model or dataset the row belongs to [10]. Vector embeddings capture semantic meaning, but table queries often require exact-match operations, and the embedding may not rank the table chunk highly enough for retrieval [10].

Semantic chunking latency spikes and unpredictable chunk sizes are the fourth failure mode. A 2026 comparative study on the SQuALITY dataset found that semantic segmentation based on a language model demonstrates competitive results but does not show a consistent advantage over fixed windows of 512 to 1024 tokens, and that larger segments actually reduce retrieval latency because the vector index density is lower [9]. Semantic chunking is not a universal upgrade; it is a tool that must be applied conditionally, and every invocation is an additional model call on the ingestion path.

Tokenizer mismatches between the chunker, the embedding model, and the cross-encoder reranker are the fifth failure mode. A chunk that is 247 tokens under one vocabulary may be 310 tokens under another, and the counting surface must travel with the model identity it was resolved from [4]. A pipeline that counts chunks with a tiktoken vocabulary but embeds them with a BERT WordPiece vocabulary can produce chunks that exceed the embedding model's maximum sequence length and are silently truncated at embed time [4]. A cross-encoder reranker with a 512-token combined query and passage limit will truncate the tail of a chunk that the chunker believed was within budget, and the answer that was located near the end of the chunk scores as if it does not exist [11].

Overlap redundancy inflating index storage is the sixth failure mode. A twenty percent overlap on every chunk increases the vector count by twenty percent and increases the storage cost by twenty percent, but the recall benefit is often marginal because the overlapping regions are rarely the regions that match a query. At one million concurrent users with multi-tenant indexes, this overhead compounds across every tenant's corpus.

## Downstream Blast Radius

Chunking decisions and chunking errors cascade into every downstream stage.

In the embedding and indexing stage, an oversized chunk dilutes the semantic signal. When a child chunk contains two topics, the mean-pooled embedding lands between the two topics and matches neither. An undersized chunk loses contextual antecedents, and the embedding of the isolated fragment is biased toward the literal tokens rather than toward the meaning the tokens would carry in context. Late chunking mitigates this loss by pooling token vectors from a document-level forward pass, but the chunk boundary offsets must still be correct for the pooling to work [7]. The compression tier is also affected. Matryoshka Representation Learning and binary quantization are calibrated on the distribution of chunk vectors, and a chunking strategy that produces wildly varying chunk lengths will produce a distribution that quantizes poorly.

In the semantic cache and routing stage, chunk granularity dictates the adaptive router's complexity tiers. A router that assigns a simple tier to a query that matches a short child chunk will under-retrieve, while a router that assigns a complex tier to a query that matches a long parent chunk will over-retrieve. The top-k count, the MMR diversity threshold, and the multi-hop budget are all functions of the chunk sizes that the chunker produced.

In the hybrid retrieval stage, dense and sparse scoring skew when chunk lengths vary wildly. BM25 penalizes long chunks through its length normalization factor, while dense cosine similarity is length-invariant. When the chunker emits a mixture of three-hundred-token children and fifteen-hundred-token parents into the same index, the sparse and dense retrievers rank the same chunks differently, and Reciprocal Rank Fusion must reconcile lists that were never comparable. The cross-encoder reranker adds a second truncation risk: a reranker with a 512-token combined query and passage limit will discard the tail of every chunk that exceeds that limit, and the tail is where the answer often lives [11].

In the generation and verification stage, chunk granularity determines whether the language model sees the evidence it needs. A parent chunk that is too broad crowds the context window and triggers the lost-in-the-middle degradation. A child chunk that is too narrow lacks the surrounding context the language model needs to verify a claim. Every claim must carry a verified citation, and the citation anchors are page and bounding-box offsets that the chunker must preserve across parent-child merges and table reassembly.

In the control loop, a retrieval miss caused by a boundary defect must be distinguishable from a retrieval miss caused by an embedding defect. If the chunker does not record boundary alignment telemetry, the control loop cannot attribute the miss to the chunking stage, and the engineering effort is directed at the wrong component.

## Component One: Boundary Detection

The boundary detection component answers the question of where one chunk ends and the next chunk begins. The component is intent-driven: it consumes the document intent label from the parsing stage and selects a boundary strategy that matches the document's purpose.

For a legal contract, the boundary strategy is clause-level. The chunker splits along the reconstructed heading tree and along numbered clause markers, and it never splits inside a clause. For a technical manual, the boundary strategy is procedure-level. The chunker keeps each numbered step together with its warning and its expected output. For a financial report, the boundary strategy is section-level with table exemptions. The chunker splits along headings but treats tables as atomic blocks. For a narrative report, the boundary strategy is paragraph-level with a semantic fallback when paragraphs are exceptionally long.

The primary boundary path is structural. The chunker reads the heading tree from the parsing stage and places boundaries at heading edges and paragraph breaks. The chunker also reads the protected block list from the cleaning stage and refuses to place a boundary inside a table, a code block, or an equation block. This structural path is deterministic and cheap: it does not require a model call, and it scales to one million concurrent users without adding inference cost.

The fallback boundary path is semantic. The fallback is triggered only when the document contains unstructured walls of text that lack headings and clear paragraph markers. In that case, the chunker computes cosine similarity between adjacent sentence groups and places a boundary where the similarity drops below a configured threshold. The fallback is bounded by a maximum number of sentences per window and a maximum latency budget so that a single pathological document cannot consume the chunking worker's time budget. The 2026 evidence suggests that the semantic path is competitive with fixed windows but not consistently superior, which is why the structural path is primary and the semantic path is a fallback rather than a default [9].

The failure modes of the boundary component are over-fragmentation on deep heading trees, unbounded giant sections when headings are missing, and semantic-splitter latency spikes. Over-fragmentation occurs when a document has many heading levels and the chunker emits a separate child chunk for every minor heading. Unbounded giant sections occur when a document has no headings at all and the semantic fallback fails to find a boundary. Latency spikes occur when the semantic fallback invokes a model on a document that is much larger than the worker's budget.

## Component Two: Parent-Child Hierarchical Chunking

The parent-child component answers the question of how to decouple the retrieval unit from the synthesis unit. Small chunks are better for finding the right passage, and large chunks are better for giving the language model enough context to synthesize a correct answer. A single chunk size cannot satisfy both objectives.

The parent-child architecture indexes small child chunks for precise matching and returns the larger parent chunk to the language model for synthesis. Child chunks are typically in the range of three hundred tokens, and parent chunks are in the range of one thousand five hundred tokens. The child chunk is the search key; the parent chunk is the context payload. This removes the trade-off between a precise hit and enough surrounding text, because the small child gives precision and the parent expansion gives context [1].

The component must handle sections that are smaller than the child budget and sections that are larger than the parent budget. A section smaller than three hundred tokens becomes a single child chunk and a single parent chunk. A section larger than one thousand five hundred tokens is partitioned into multiple parent chunks, and each parent chunk receives its own set of child chunks. The sibling deduplication logic ensures that when multiple child hits map to the same parent, the parent is injected into the prompt only once [1].

The provenance metadata must survive the parent-child linkage. Every child chunk carries the page and bounding-box offsets of its own span, and every parent chunk carries the page and bounding-box offsets of the section it covers. When the generation stage verifies a citation, it must be able to trace a claim back to the exact child span even though the language model saw the parent span.

The failure modes of the parent-child component are parent context overflow, orphan children detached from parent headers, and duplicate parent injection. Parent context overflow occurs when the parent chunk is too large and crowds the language model's context window. Orphan children occur when a child chunk is indexed without its parent identifier and the retrieval stage cannot hydrate it. Duplicate parent injection occurs when multiple child hits map to the same parent and the retrieval stage does not deduplicate, which wastes token budget and triggers the lost-in-the-middle degradation.

## Component Three: Table Path

The table path component answers the question of how to make tables retrievable without destroying their structure. A raw Markdown table performs poorly in dense vector search because the embedding of a grid of numbers does not align with the embedding of a natural-language question. A raw table also explodes the token budget when chunked naively, because a table with hundreds of rows cannot fit into a single child chunk or a single parent chunk.

The table path uses a dual representation. For indexing, the component generates a concise natural-language summary that captures the table title, the column headers, the units, the time range, and the key extrema or aggregates. This summary is embedded and indexed like a prose chunk, and it is what the dense and sparse retrievers match against. For generation, the component stores the complete, intact canonical table payload in a key-value store, and the retrieval stage returns the full table to the language model when the summary matches. This approach is described in the table-first RAG literature as treating tables as first-class citizens rather than afterthoughts, preserving them in their entirety and indexing them with their structure intact [10].

For tables that span multiple pages, the parsing stage's page anchors and table identifiers allow the chunker to reassemble the fragments into a single table object before generating the summary. For massive tables that exceed the single-request token budget, the component partitions the table into row groups, repeats the column headers in each group, and shares the table provenance across all groups. This ensures that every row group carries its own headers and that a query about a specific row can retrieve a group that fits within the generation budget.

The failure modes of the table path are hallucinated or lossy table summaries, sparse exact-match misses on rare cell codes, and oversized tables exceeding single-request budgets. A summary that omits a specific cell value will not match a query about that value. A summary that is generated by a language model may hallucinate a value that does not exist in the table. The component must generate summaries using deterministic extraction rules rather than generative models, and it must validate the summary against the table payload before indexing.

## Component Four: Late Chunking

The late chunking component answers the question of how to embed chunks without losing the global context of the document. In a traditional chunk-then-embed pipeline, each chunk is embedded in isolation, and the embedding of a chunk that says "it doubled year over year" has no knowledge of what "it" refers to. Late chunking solves this by running the long-context embedding model over the entire document first, so that self-attention can resolve pronouns, acronyms, and cross-sentence dependencies across the full sequence, and then applying span pooling over each chunk's token offsets [7].

The mechanics are precise. The document, or a macro-section within the embedding model's context window, is passed through the transformer encoder once. The encoder produces token-level hidden states for every token in the sequence. The chunker's boundary offsets are then used to extract the token spans that correspond to each child chunk, and mean pooling is applied strictly within each span. The result is one fixed-size vector per child chunk, but the vector is contextually richer because it was pooled from a forward pass that saw the entire document [7].

Late chunking requires a model that supports token-level output and mean pooling. Models that use CLS or max pooling are not compatible, and the latest Jina v5 models dropped late chunking because of their last-token pooling method [7]. The component must therefore pin the embedding model version and validate that the model's pooling method is compatible with span pooling before enabling late chunking in production.

Late chunking also interacts with the compression tier. The pooled vectors can be truncated with Matryoshka Representation Learning and quantized with binary quantization in the embedding stage, but the pooling must happen before the truncation and quantization. The component must emit the token spans alongside the chunk vectors so that the embedding stage can apply the compression in the correct order.

The failure modes of late chunking are tokenizer offset misalignment, context-window boundary degradation, and memory spikes from long-sequence attention. Tokenizer offset misalignment occurs when the chunker counts tokens with a different tokenizer than the embedding model, which causes the span boundaries to point at the wrong tokens. Context-window boundary degradation occurs when the document exceeds the embedding model's maximum sequence length and the macro-windows are not reconciled. Memory spikes occur when a forty-page document is passed through a long-context encoder without batching.

## What We Need to Build and Enforce

The chunking stage must enforce a set of architectural contracts and invariants.

The input contract from the cleaning stage must include the document intent label, the per-page modality labels, the heading tree, the reading-order sequence, the protected table and code blocks, and the page and bounding-box provenance metadata for every element. The chunking stage must reject a flat text stream because a flat text stream has no structure to preserve.

The output contract to the embedding stage must include a `ChunkUnit` schema with the chunk identifier, the parent identifier, the tenant identifier, the document identifier, the document version, the modality type, the token span, the text for indexing, the payload for generation, the page anchors, and the bounding-box list. The chunk identifier must be deterministic and must be identical across the dense vector index and the sparse lexical index. The parent identifier must be resolvable without a second full-document pass.

The tokenizer alignment invariant must be enforced. A single canonical tokenizer registry must be shared across the chunking stage, the embedding stage, and the reranking stage. The chunker must count tokens with the same tokenizer that the embedding model uses, and the reranker's token limit must be checked against the chunk size before the chunk is sent to the reranker. A chunk that exceeds the reranker's combined query and passage limit must be flagged and handled rather than silently truncated [11].

The multi-tenant isolation invariant must be enforced. Chunking workers must be stateless and must not share mutable state across tenants. The chunk identifier hash must include the tenant identifier so that re-ingestion is idempotent and cache invalidation is scoped to the tenant. The parent payload store must be partitioned by tenant so that a retrieval request for one tenant cannot resolve a parent identifier from another tenant [12].

The offline evaluation must use a labeled golden set of documents with known boundary structures. The metrics must include boundary alignment F1, child-to-parent Recall@k delta, late chunking versus naive chunking NDCG@10 gain on coreference-heavy queries, table retrieval Recall@k, and citation provenance offset accuracy. A chunking change that improves average recall but degrades boundary alignment on legal or technical documents must be blocked, because the parent-child strategy depends on structural boundaries rather than on average recall.

## Integration of the Four Components and Summary

The four components of the chunking stage operate as a coordinated pipeline. Boundary detection consumes the intent label and the heading tree to place structural boundaries. Parent-child chunking groups the resulting spans into retrieval units and synthesis units. The table path extracts tables as protected blocks and generates dual representations for indexing and generation. Late chunking pools token vectors from a document-level forward pass so that the child vectors carry context from outside their own boundaries.

The integration trace for a mixed forty-page document proceeds as follows. The boundary component reads the intent label and selects clause-level boundaries for the legal sections and procedure-level boundaries for the technical sections. The parent-child component emits three-hundred-token child chunks for the prose and one-thousand-five-hundred-token parent chunks for the sections. The table path extracts the six tables in the document, reassembles the two that span page breaks, generates deterministic summaries for indexing, and stores the full table payloads for generation. The late chunking component passes the document through the long-context encoder and pools the token vectors over each child chunk's span.

The cleaned and chunked output is handed to the embedding and indexing stage with unified chunk identifiers, token spans, parent identifiers, and provenance metadata. The same output is handed to the control loop with a chunking quality report that records the boundary strategy, the token counts, the parent-child linkage, and the table summary generation status. Without this report, a retrieval regression caused by a boundary defect cannot be distinguished from a regression caused by the embedding model.

The chunking stage is not a preprocessing step that can be simplified to a fixed window. The chunking stage is the component that determines whether the evidence entering the vector index is precise enough to find and rich enough to synthesize. A chunker that ignores structure produces chunks that are semantically ambiguous, tables that are unreadable, and citations that cannot be verified. A chunker that respects structure, intent, and tokenizer alignment produces retrieval units that match the user's question and synthesis units that support a grounded answer.

## References

[1] Daxamite. rag_hier.py: hierarchical semantic RAG with parent-child chunking. Hugging Face Spaces, 2026. https://huggingface.co/spaces/Daxamite/eMOE/blob/91fca1df8f01389b7e5860102909ff2830e3131d/rag_hier.py

[2] table2rules: table-aware chunking for RAG pipelines. PyPI, 2026. https://pypi.org/project/table2rules

[3] D. Yu Yuvzhenko and S. H. Stirenko. A Comparative Study of Chunking Strategies for Retrieval-augmented Generation. Cybernetics and Systems Analysis, 2026. https://dl.acm.org/doi/10.1007/s10559-026-00874-3

[4] Tokenizer alignment for chunking and embedding in RAG pipelines. University of Málaga, 2026. https://riuma.uma.es

[5] Cross-Encoder Reranker max_length=512: Half My Chunk Was Never Read. DEV Community, 2026. https://dev.to/ji_ai/cross-encoder-reranker-maxlength512-half-my-chunk-was-never-read-g20

[6] Han Xiao. What Late Chunking Really Is and What It Is Not: Part II. Jina AI, 2024. https://jina.ai/news/what-late-chunking-really-is-and-what-its-not-part-ii/

[7] Tablemind. A Table-First Approach to RAG: Querying Documents Beyond Text. United Nations University, 2025. https://c3.unu.edu/projects/ai/tablemind/blog_article.html

[8] O. Mbharatiya. Production RAG at Scale. GitHub, 2026. https://raw.githubusercontent.com/ombharatiya/ai-system-design-guide/refs/heads/main/06-retrieval-systems/14-production-rag-at-scale.md

[9] Jina AI. Late Chunking in Long-Context Embedding Models. Jina AI Blog, 2024. https://jina.ai/news/late-chunking-in-long-context-embedding-models

[10] table-aware-chunking: structure-aware chunking for RAG. PyPI, 2026. https://pypi.org/project/table-aware-chunking

[11] LangChain. Parent Document Retriever. LangChain Documentation, 2026. https://python.langchain.com/docs/how_to/parent_document_retriever

[12] LlamaIndex. Small-to-Big Retrieval. LlamaIndex Documentation, 2026. https://docs.llamaindex.ai/en/stable/examples/retrieval/small-to-big