# Step 2: Document Triage Cleaning and Noise Removal

## Overview of the Triage Cleaning Stage

The triage cleaning stage is the third layer of the retrieval augmented generation pipeline. This layer receives the structured document representation from the parsing stage and removes noise, boilerplate, and artifacts before the content reaches the chunker. The cleaning stage is not a cosmetic preprocessing step. The cleaning stage is a selective, auditable gate that determines whether the evidence entering the vector index is signal or noise.

A naive cleaning layer applies uniform regular expressions to strip whitespace and a large language model to rewrite every block. This approach fails at high concurrency for two reasons. First, uniform rules destroy structure that the parser paid to preserve. A regex that collapses whitespace will destroy the indentation of code blocks and the alignment of table cells. Second, invoking a generative model on every page violates the cost and latency constraints of a system serving one million concurrent users. A production cleaning layer must be selective, cost tiered, and reversible.

The triage cleaning stage sits between the parsing stage and the chunking stage. The upstream parsing stage emits a structured document tree with heading hierarchy, page anchors, protected table blocks, and modality labels. The triage cleaning stage consumes this tree, evaluates each block for noise, routes each block to the cheapest sufficient cleaner, and emits a cleaned tree with intact provenance metadata and a machine readable audit report.

The cleaning stage operates on the principle that most noise is cheap to remove and that expensive models should be reserved for severely corrupted content. Cross page frequency analysis removes running headers and footers in milliseconds. Character density scoring removes ASCII art and decorative layout noise without a model invocation. Only blocks that survive these deterministic and statistical filters escalate to a language model for rewriting.

## Real-World Document Cleaning Problems

Production retrieval pipelines encounter a consistent set of noise classes that degrade retrieval quality before the embedding model is ever invoked. The research and engineering literature from 2024 through 2026 documents these failure modes with empirical evidence.

Recurring running headers, footers, and watermarks are the most common source of embedding pollution. A footer that appears on every page of a forty page portable document format file becomes a high frequency string that dominates cosine similarity calculations [5]. The nearest neighbors for a query begin to look like cover pages, legal notices, and repeated headers rather than the substantive clauses the user intended to retrieve [5]. The retrieval system appears to function because the top ranked results are real text, but the top ranked results are the wrong text.

Optical character recognition artifacts introduce semantic noise and formatting noise that propagate through the entire pipeline. A benchmark for evaluating the cascading impact of optical character recognition on retrieval augmented generation identifies two primary noise types and demonstrates a direct relationship between the degree of noise and the degradation of retrieval performance [1]. High optical character recognition accuracy on standard benchmarks does not guarantee effective downstream retrieval performance, which means that a cleaning layer cannot rely on the parser's confidence score alone [1].

Encoding corruption and Unicode normalization failures produce mojibake and invisible character sequences that the embedding model treats as distinct tokens. A document encoded in a non UTF eight character set will produce corrupted text that is semantically meaningless but that still occupies vector space and consumes embedding tokens [0].

Near duplicate boilerplate and decorative layout noise create dense clusters in the embedding space. Template text, legal disclaimers, and navigation elements repeated across pages form clusters that the approximate nearest neighbor index returns for a wide range of queries [5]. The recall metric looks acceptable on paper because relevant documents are present in the corpus, but the top k results are dominated by useless repeated content [5].

Cross page split artifacts are a structural cleaning problem. A paragraph that begins on page four and ends on page five is emitted as two separate blocks by the parser. A naive cleaner that operates on a single block cannot reassemble the sentence, and the chunker receives a fragment that begins with a lowercase letter and ends with a dangling conjunction. The structure reconstruction layer from the parsing stage attaches page anchors to each block, and the cleaning layer must use those anchors to merge adjacent fragments before the chunker applies its boundary logic.

Hidden adversarial text is a security problem that is unique to retrieval pipelines. Indirect prompt injection embeds instructions in documents that are invisible to a human reader but visible to the parser and the language model [3]. White text on a white background, text with a font size below five points, and text in metadata fields are common delivery mechanisms [3]. When the parser extracts this text and the chunker places it in the context window, the language model treats the hidden text as an instruction from the system operator. The cleaning layer is the last stage before indexing where adversarial text can be detected and removed, which makes the cleaning layer a security control rather than only a quality control.

## Downstream Blast Radius: What Cleaning Affects Across the Pipeline

Cleaning errors are not confined to the cleaning stage. Both under cleaning and over cleaning cascade into every downstream component.

In the chunking stage, under cleaning leaves boilerplate inside chunks, which inflates the token count of child chunks and parent chunks. The parent child token budget of three hundred tokens for a child and one thousand five hundred tokens for a parent is calibrated for substantive content. When a footer and a header consume thirty percent of the child chunk budget, the parent child mapping returns truncated context. Over cleaning is equally damaging. A cleaner that strips short lines to remove page numbers will also strip legitimate headings and table captions, which breaks the structural boundaries that the chunker depends on. Late chunking is particularly sensitive because the span pooling operation aggregates token vectors over a range that the cleaner has already modified.

In the embedding and indexing stage, repeated boilerplate causes vector space anisotropy. The embedding model maps the repeated strings to a dense region of the vector space, and the approximate nearest neighbor index returns that region for a wide range of queries [5]. The compression tier amplifies this effect. Binary quantization and product quantization are calibrated on the distribution of the substantive corpus. When boilerplate dominates the distribution, the quantization centroids are biased toward the boilerplate region, and the recall of substantive content degrades even when the raw embedding model is unchanged.

In the semantic cache and routing stage, boilerplate heavy queries produce false positive cache collisions. A query that matches a boilerplate chunk will retrieve the cached answer associated with the boilerplate, which is likely incorrect. The adaptive router uses content features to assign a complexity tier. If the cleaner has left boilerplate in the content, the router may assign a simple tier to a query that actually requires complex multi hop retrieval because the boilerplate makes the query look similar to an easy lookup.

In the hybrid retrieval stage, under cleaning dilutes top k recall. The dense retriever returns boilerplate chunks, and the sparse retriever returns the same boilerplate chunks because the term frequency of the repeated strings is high. Reciprocal rank fusion combines the two polluted lists and returns a fused ranking that is dominated by noise [5]. Over cleaning produces the opposite failure. A cleaner that normalizes punctuation and removes unusual characters will destroy exact match signals for clause numbers, product codes, mathematical symbols, and chemical formulas. The sparse retriever depends on those exact characters, and the cleaner has erased them.

In the generation and verification stage, under cleaning dilutes the context window and triggers the lost in the middle degradation. The language model attends less reliably to evidence positioned in the middle of a long context window. If boilerplate occupies the middle positions, the model may ignore the substantive evidence. Over cleaning breaks the character and page offsets that the citation verification layer depends on. A verified citation requires an exact span in the original document. If the cleaner has shifted the offsets, the citation verification layer will reject a correct answer or accept an incorrect one.

In the control loop, silent data loss makes retrieval regressions undebuggable. If the cleaner removes a block without logging the removal, a subsequent retrieval failure cannot be attributed to the cleaning stage. The failure will be misattributed to the embedding model or the chunker, and the engineering effort will be directed at the wrong component.

## Component One: Noise and Artifact Detection

The detection component answers the question of which blocks are noise and which blocks are substantive content. The detection component must operate on cheap signals and must emit a confidence score for each block so that the routing component can escalate ambiguous blocks.

The first detection signal is cross page line frequency. The detector counts how often each normalized line appears across the pages of the document. A line that appears on more than fifty percent of the pages at the beginning or the end of the extracted text is classified as page furniture rather than content [5]. The threshold is tunable per document intent. A legal contract may have a header that appears on every page and is legitimately part of the contract, while a marketing brochure may have a header that is pure decoration.

The second detection signal is character and entropy density. The detector computes the ratio of non linguistic characters to total characters for each block. A block with a high ratio of punctuation marks, symbols, and whitespace is likely ASCII art or decorative layout noise. The detector also computes the Shannon entropy of the character distribution. A block with unusually low entropy is likely a repeated disclaimer or a template string.

The third detection signal is near duplicate fingerprinting. SimHash and MinHash are the standard algorithms for near duplicate detection in retrieval pipelines [2]. SimHash produces a fixed length fingerprint for each block, and the Hamming distance between two fingerprints estimates the similarity of the underlying blocks. MinHash produces a signature that estimates the Jaccard similarity between the shingle sets of two blocks [2]. A block whose similarity to any other block exceeds a configured threshold is flagged as boilerplate. The threshold must be tuned on the golden set because aggressive deduplication offers diminishing returns beyond moderate thresholds [2].

The fourth detection signal is encoding and Unicode anomaly detection. The detector checks for replacement characters, mixed scripts within a single block, and invisible formatting characters. A block that contains an unexpected mixture of scripts is flagged for review. A block that contains invisible characters is flagged as a potential adversarial injection attempt.

The detection component must respect protected zones. Table blocks, code blocks, and equation blocks are exempt from the character density filter because their character distribution is naturally different from prose. A code block contains punctuation and symbols that would trigger a false positive if the density filter were applied without exemption.

The failure modes of the detection component are false positives and false negatives. A false positive removes legitimate content, which is unrecoverable if the removal is not reversible. A false negative leaves noise in the pipeline, which degrades retrieval but does not destroy evidence. The detection component must be biased toward false negatives and must escalate ambiguous blocks to the routing component rather than making an irreversible decision.

## Component Two: Cost Tiered Cleaning Router

The routing component answers the question of which cleaner should process each flagged block. The router implements a three tier escalation cascade that applies the cheapest sufficient cleaner to each block and escalates only when the cheaper tier cannot resolve the noise.

The first tier is deterministic rules. The deterministic tier handles structural repeats such as running headers, footers, and page numbers that were detected by cross page frequency analysis. The deterministic tier also handles Unicode normalization and whitespace collapse for blocks that were flagged as encoding anomalies. The deterministic tier operates in sub millisecond latency and incurs zero model cost. Clean text that passes the detection component without any flags bypasses the router entirely and proceeds to the audit component without modification. The bypass path is essential for cost control because the majority of blocks in a well produced document do not require cleaning.

The second tier is statistical and hashing filters. The statistical tier handles typographical errors, optical character recognition substitutions, and near duplicate boilerplate that the deterministic tier could not remove. The statistical tier uses edit distance dictionaries and language model scoring to identify and correct misspellings without invoking a generative model [1]. The statistical tier operates in single digit millisecond latency and incurs negligible model cost. The statistical tier is appropriate for blocks that contain localized corruption but whose overall structure is intact.

The third tier is the language model last resort. The language model tier is reserved for blocks that are severely corrupted, such as blocks where the optical character recognition output is fluent but factually unsupported, or blocks where the deterministic and statistical tiers have removed so much content that the remaining text is incoherent. The language model tier rewrites the block to recover a coherent representation. The language model tier is the most expensive tier and must be guarded by a per tenant rate limit and a per document cost ceiling. At one million concurrent users, an unguarded language model tier will exhaust the inference budget on a small number of severely corrupted documents.

The router must implement a fast path bypass so that clean text never touches the language model. The bypass decision is made by the detection component's confidence score. A block with zero flags and high detection confidence proceeds directly to the audit component. A block with any flag enters the router and is escalated through the tiers until the flag is resolved or the tiers are exhausted.

The failure modes of the routing component are misclassification and cost leakage. A misclassified block may be sent to the language model tier when the statistical tier would have sufficed, which wastes model budget. A block may be sent to the deterministic tier when the corruption is actually semantic rather than structural, which leaves the corruption in the pipeline. The router must log the tier assignment and the resolution status for every block so that the control loop can audit the routing decisions.

## Component Three: Provenance Preserving Audit and Reversible Removal

The audit component answers the question of what was removed and whether the removal can be reversed. The audit component is the component that makes the cleaning stage debuggable and secure.

Every removal must be logged with a structured record that contains the span identifier, the page number and bounding box coordinates from the parsing stage, the rule or model that triggered the removal, the confidence score, a reason code, and a reversible pointer to the raw parsed text. The reversible pointer is essential. If a downstream retrieval failure is traced to the cleaning stage, the engineer must be able to restore the removed text and re run the pipeline without re parsing the original document.

The audit component must maintain monotonic character and page offsets. The citation verification layer in the generation stage depends on exact offsets into the original document. If the cleaner removes a header, the offsets of all subsequent text shift. The audit component must record the offset delta for every removal so that the citation verification layer can map a cleaned span back to the original span.

The audit component must also emit a document level quality report that summarizes the cleaning decisions. The quality report contains the number of blocks removed, the number of blocks escalated to each tier, the total token savings, and the confidence distribution of the detection component. The quality report is consumed by the control loop to attribute retrieval failures to the cleaning stage rather than to the embedding or generation stages.

The failure modes of the audit component are incomplete logging and offset drift. An incomplete log means that a removal cannot be reversed and a failure cannot be attributed. Offset drift means that a verified citation points to the wrong span in the original document. The audit component must be tested against a golden set of documents with known removal patterns to verify that every removal is logged and every offset is correct.

## What We Need to Build and Enforce

The engineering requirements for the cleaning stage are concrete and testable.

The input contract from the parsing stage must include the document intent label, the per page modality labels, the heading tree, the reading order sequence, the protected table and code blocks, and the page and bounding box provenance metadata. The cleaning stage must not accept a flat text stream because a flat text stream has no structure to preserve.

The output contract to the chunking stage must include the cleaned document tree with intact heading hierarchy, the protected blocks with their boundaries unchanged, the provenance metadata for every remaining block, and the audit report. The chunking stage must be able to consume the cleaned tree without re parsing the document.

The protected region invariant must be enforced. Table blocks, code blocks, and equation blocks must never be fragmented by the cleaner. The cleaner may remove noise from within a protected block, but the cleaner must not split a protected block across multiple output blocks.

The confidence threshold and fallback rules must be explicit. A detection confidence below a configured threshold must route the block to manual review or to a generic fallback cleaner. A block that exhausts the three tier cascade without resolution must be flagged in the audit report and must not be silently discarded.

The execution must be stateless and horizontally scalable. Each cleaning worker must process a document without relying on shared mutable state. The worker must read the input document, apply the detection and routing logic, write the output document and audit report, and terminate. Stateless execution allows the cleaning stage to scale to one million concurrent users by adding workers rather than by scaling a single node.

The offline evaluation must use a labeled golden set of documents with known noise patterns. The metrics must include noise precision and recall, false positive content deletion rate, downstream retrieval recall delta, and citation offset accuracy. The golden set must be versioned alongside the pipeline code so that a cleaning rule change can be evaluated against the same baseline.

## Integration of the Three Components and Summary

The three components of the cleaning stage operate as a pipeline. The detection component evaluates each block and emits a noise score. The routing component assigns each flagged block to the cheapest sufficient cleaner. The audit component logs every removal and every modification with a reversible pointer and an offset delta. The cleaned document tree and the audit report are emitted to the chunking stage and the control loop.

The cleaning stage is not a preprocessing afterthought. The cleaning stage is the quality gate that determines whether the evidence entering the vector index is trustworthy. A cleaning stage that under cleans pollutes the embedding space with boilerplate and dilutes retrieval recall. A cleaning stage that over cleans destroys the exact match signals and the structural boundaries that the chunker and the sparse retriever depend on. A cleaning stage that silently removes content makes every downstream failure undebuggable.

The cleaning stage must be selective, cost tiered, and reversible. Most noise is cheap to remove, and the expensive tiers must be reserved for the blocks that genuinely require a generative model. Every removal must be logged with enough information to reverse the removal and to attribute a downstream failure to the cleaning decision that caused it. The cleaning stage is the component that makes the difference between a retrieval pipeline that returns fluent but ungrounded answers and a retrieval pipeline that returns evidence the user can trust.

## References

[1] OpenDataLab. OCR Hinders RAG: Evaluating the Cascading Impact of OCR on Retrieval-Augmented Generation. GitHub. https://github.com/opendatalab/OHR-Bench

[2] LombokSimHash. Near-duplicate document detection for RAG pipelines: SimHash, MinHash, LSH, SHA-256, and shingling. Packagist. https://packagist.org/packages/codinglombok/lomboksimhash

[3] IEEE. Beyond Text: A Render-Aware, Semantically-Fused Defence Against Indirect Prompt Injection in Enterprise RAG Pipelines. IEEE Xplore. https://ieeexplore.ieee.org

[4] LlamaIndex. Parse Gateway: Smart, Page-Level Document Parsing Routing. LlamaIndex Blog. https://www.llamaindex.ai

[5] GitHub. Preprocess repeated headers, footers, etc. Issue #27. qualabs/SMPTE-Copilot. https://github.com/qualabs/SMPTE-Copilot/issues/27

[6] GitHub. Day 1: PDFs poison your embedding space. Discussion #25. onestardao/WFGY. https://github.com/onestardao/WFGY/discussions/25

[7] InfoQ. Local-First AI Inference: a Cloud Architecture Pattern for Cost-Effective Document Processing. https://www.infoq.com

[8] NoiRAG. An intelligent, zero-cost preprocessing engine that recovers retrieval accuracy from OCR-damaged and noisy documents using a Hybrid Triage Architecture. PyPI. https://pypi.org/project/noirag/

[9] FastOCR. Document OCR for RAG & Vector Databases: Clean Text Extraction. https://fastocr.org