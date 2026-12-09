# Step 1: Document Parsing and Structural Understanding

## Overview

The parsing stage receives validated files from the intake layer and transforms visual layout artifacts into structured, machine-readable representations. A portable document format file is not a text file. The file is a visual canvas where text blocks, tables, images, and equations are placed at absolute coordinates by drawing commands, and the order of those commands in the byte stream often reflects how the file was generated rather than how a human reads the page[reference:0]. The parsing stage must reconstruct the logical document structure from the physical layout before any cleaning or chunking occurs.

A naive parsing layer extracts raw text using a single text extractor and passes the result to the chunker. This approach fails at the target scale for three reasons. First, the extractor discards reading order. A two-column page whose content stream emits the left column before the right column produces text that jumps between columns, silently changing cross-column relationships without hiding any token[reference:1]. Second, the extractor flattens tables into meaningless character sequences, destroying the row and column relationships that retrieval and generation depend on. Third, the extractor ignores heading hierarchy entirely, leaving the chunker with no structural signal to apply parent-child boundaries.

The parsing stage bridges the intake layer and the cleaning stage. The intake layer classifies the file by format and modality and enforces size and encoding constraints. The parsing stage produces the structured document representation that the cleaning stage consumes: a heading tree, a per-page modality map, a reading-order sequence, protected table and code blocks, and provenance metadata that anchors every element to a page number and bounding box. The cleaning stage cannot remove noise from a structure that does not exist, and the chunker cannot apply structure-aware boundaries to a flat string. The parsing stage is therefore the first point in the pipeline where the quality ceiling of the entire system is set.

## Real-World Parsing Problems

The research and production literature from 2024 through 2026 documents a consistent set of parsing failure modes that degrade retrieval quality before the embedding model is invoked.

Multi-column reading-order inversion is the most insidious failure because it produces text that looks fluent while being semantically scrambled. Pulse AI describes reading order as the silent failure mode: it breaks whenever models process pages in raster order, and enterprise documents treat pages as physical constraints rather than logical boundaries[reference:2]. A two-column layout whose content stream emits A, C, E before B, D, F produces a sequence that an LLM will treat as coherent prose unless the pipeline explicitly reconstructs column boundaries[reference:3]. The same source notes that a page can have perfect optical character recognition accuracy but a broken reading order that renders the text incoherent to any retrieval system[reference:4].

Flattened or merged-cell tables are the second major failure. Table-as-Text approaches flatten tables for language models but lose structural cues, while Table-as-Image methods preserve structure yet struggle with fine-grained semantics[reference:5]. A table with merged cells that is flattened into a word sequence destroys the header-to-data relationships that a query like "what was the year-over-year change in segment revenue" depends on. A table that spans a page break and is split into two fragments is worse than useless because the second fragment lacks a header row.

Broken heading trees are a structural failure that cascades into the chunker. Many systems expose only page-local heading roles, assume shallow hierarchies, or depend on reliable PDF tags or outline metadata[reference:6]. As a result, downstream systems can access the text but not the structure that makes the document navigable and citable. When the heading tree is malformed, the parent-child chunking strategy groups unrelated content under the same parent, and the retriever returns context that does not match the query's scope.

Scanned pages with invisible or garbled text layers are a modality failure. A page that contains a scanned image with an invisible text layer is classified as text-native by a naive extractor, and the digital parser returns empty or garbled text. Font-decoding failures compound this problem: a Type 3 font without a Unicode mapping can render visible string ABC while an extractor that falls back to glyph-name lookup returns CAB, a permutation that is invisible to any diff-based integrity check[reference:7].

Formula and chart loss is a semantic failure. A formula that is rendered as an image and discarded by a text extractor is evidence the retrieval system can never surface. A chart whose axis labels are preserved but whose data points are lost is a block that the generation stage will cite without being able to support the claim.

## Downstream Blast Radius

Parsing errors are not confined to the parsing stage. Every structural defect cascades into the cleaning, chunking, embedding, retrieval, generation, and control loop stages.

In the cleaning stage, a malformed heading tree causes false deletions. A cleaner that uses heading boundaries to identify boilerplate regions will remove legitimate content when the heading tree is inverted. A table that the parser flattened into prose will be treated as ordinary text by the cleaner, and a character-density filter may flag it as noise and delete it entirely.

In the chunking stage, a broken reading order produces chunks that begin in the middle of a sentence from column one and end in the middle of a sentence from column two. A malformed heading tree breaks the parent-child mapping: the three-hundred-token child and fifteen-hundred-token parent budgets are calibrated for coherent structural units, and when the heading tree is wrong, the parent that is returned to the generator does not contain the context the child chunk matched. Late chunking is particularly sensitive because the span pooling operation aggregates token vectors over a range that the parser has already scrambled.

In the embedding and indexing stage, a flattened table produces a vector that is close to generic prose and far from the structured query that should have matched it. A multi-column inversion produces a vector that mixes concepts from two unrelated sections, which increases vector-space crowding and degrades the recall of the compression tier. The binary quantization and product quantization centroids are computed over the distribution of the parsed corpus; a corpus dominated by reading-order inversions produces centroids that do not represent any coherent semantic region.

In the hybrid retrieval stage, a table that the parser flattened will never match a sparse query containing an exact cell value or a column header. A clause number that was fragmented across a page boundary will not match an exact-match query. The dense retriever may still return a nearby chunk, but the evidence will be incomplete.

In the generation stage, a chunk that begins in the middle of a sentence forces the language model to infer context that is not present. A citation anchored to a bounding box that the parser computed incorrectly will point to the wrong region of the page, and the citation verification layer will either reject a correct answer or accept an unsupported one. A table that was flattened cannot support a numeric claim, and the generator will either refuse to answer or produce an ungrounded value.

In the control loop, a parsing failure that is not recorded in a quality report cannot be attributed to the parser. A retrieval miss caused by a malformed table will be misattributed to the embedding model or the chunker, and the engineering effort will be directed at the wrong component.

## Component One: Document Intent

The document intent component answers the question of what the document is and what domain it belongs to. The classification is performed once per file, not once per page, because the purpose and domain of a document are properties of the whole document rather than of individual pages.

The classification operates on cheap signals before invoking any expensive model. The first signal is file metadata: the extension, the author field, the creating application, and the title provide strong priors about document type. The second signal is first-page content: the title, abstract, table of contents, or cover letter typically contains domain-specific keywords and structural markers. The third signal is structural density: the ratio of tables to prose, the presence of numbered headings, and the frequency of legal citations are fingerprints that distinguish document categories.

The output of the intent component is a taxonomy label. Production systems use domain-specific taxonomies that include categories such as financial reports, legal contracts, technical manuals, policy documents, academic papers, and marketing materials. The OmniDoc RAG framework uses a six-type intent taxonomy (metric, table, process, value proposition, heading, narrative) and maps each intent to a token budget: a heading chunk receives sixty tokens, a metric chunk one hundred fifty tokens, a table chunk two hundred tokens, a process chunk four hundred tokens[reference:8][reference:9]. The intent label is not a passive tag; it determines the chunking strategy, the retrieval weighting, and the generation prompt template.

The failure modes of the intent component are silent misclassification, taxonomy drift, and expensive classification. A low-confidence label that is not recorded will cause the pipeline to apply the wrong strategy without any signal to the control loop. A document from a new domain that does not fit the taxonomy will be forced into the nearest incorrect category unless the classifier supports open-set recognition. A classifier that invokes a large language model on every document violates the cost constraints of high concurrency; the component must use metadata priors and lightweight heuristics before escalating.

## Component Two: Page Modality Routing

The page modality routing component answers the question of what kind of content is present on each individual page. A single forty-page file often contains a mixture of text-native pages, scanned pages, table-heavy pages, image-heavy pages, and pages that combine all three modalities. The router classifies each page and assigns it to the correct extraction model.

The modality categories are text-native, scanned, table-heavy, image-heavy, and mixed. Text-native pages contain machine-readable characters that a digital parser can extract directly. Scanned pages require optical character recognition. Table-heavy pages require a table-aware parser that preserves grid topology. Image-heavy pages require a vision-language model that can interpret visual content. Mixed pages require a parser that can handle multiple element types within a single page.

The router must implement selective escalation rather than blanket escalation. A cheap modality classifier based on text density, image ratio, and ruling-line detection assigns a preliminary label. If the confidence is high and the modality is simple, the page proceeds to the appropriate specialized parser. If the confidence is low or the page contains a complex mix, the page escalates to a more capable model. The 2026 state of the art provides specialized models for each modality. MinerU2.5 employs a coarse-to-fine two-stage strategy: it performs layout analysis on downsampled images to identify structural elements, then performs targeted content recognition on native-resolution crops extracted from the original image, preserving fine-grained details in dense text, complex formulas, and tables[reference:10]. On the OmniDocBench v1.6 benchmark, MinerU2.5-Pro achieves an overall score of 95.69 with a table TEDS of 93.42 and a reading-order edit score of 0.120[reference:11]. TableDART introduces a lightweight 2.59-million-parameter gating network that dynamically selects the optimal path (text-only, image-only, or fusion) for each table-query pair, and it surpasses the strongest open-source baseline by an average of 4.02 percent across seven benchmarks[reference:12].

The routing component must also respect cost guardrails. At one million concurrent users, routing every page to the most capable vision-language model exhausts the inference budget on a small number of complex documents. The router must apply the cheapest model capable of handling the detected modality and must escalate only when the cheaper model's output fails a verification step.

The failure modes of the routing component are false-negative scanning (a scanned page with an invisible text layer classified as text-native), table fragmentation (a table routed to a text parser and flattened), and over-escalation (every page sent to the most expensive model). The router must log the modality label, the chosen model, and the confidence score for every page so that the control loop can audit routing decisions.

## Component Three: Structure Reconstruction

The structure reconstruction component answers the question of how the extracted elements relate to each other. The heading tree, the reading order, the table blocks, and the provenance metadata are all produced by this component.

Heading hierarchy reconstruction must determine which text blocks are headings and how those headings nest. Font size, font weight, indentation, and vertical spacing are the primary signals. The level-wise multimodal memory approach retains the most recent heading at each observed level as compact visual and structural context, and it achieves 83.89 percent parent accuracy with predicted memory and 88.73 percent with ground-truth historical state on the CLDoc-HHRBench benchmark[reference:13]. The heading tree is critical for the parent-child chunking strategy: if the tree is inverted, the parent chunk that is returned to the generator will not contain the context the child chunk matched.

Reading-order determination must establish the sequence in which a human would read the page. The PDF specification does not require content-stream order to correspond to spatial reading order, so the reconstruction layer must use glyph coordinates to sort text blocks into the correct sequence[reference:14]. A four-stage reading-order subsystem begins with pre-segmentation to identify blocks, figures, tables, headers, and footers; constructs a column graph that encodes containment and adjacency; links cross-page context such as section titles and table headers; and stitches blocks into paragraphs while preserving hierarchy[reference:15]. Scroll-Net maps page-local coordinates into a unified scroll-space coordinate frame, which restores geometric continuity across page boundaries and enables direct comparison of cross-page elements[reference:16]. The scroll-space mapping yields the largest single ablation gain, and removing it causes the largest component drop of 7.7 Link F1[reference:17].

Table block preservation must ensure that tables are not fragmented during extraction. A table that spans a page break must be reassembled. A table that contains merged cells must preserve the rowspan and colspan attributes. The structure reconstruction layer must represent tables as structured tree objects rather than plain text, and it must attach a page anchor and bounding box to every fragment so that the chunker can recognize the table as a protected region.

Provenance metadata must be attached to every extracted element. Each block carries the page number and bounding box coordinates from which it was extracted, and each table fragment carries a table identifier and a sequence position. The provenance metadata enables the cleaner to merge cross-page fragments and the generator to cite the exact page and location of the evidence.

The failure modes of the reconstruction component are flat extraction (no structural markers), incorrect heading levels (a level-three heading promoted to level one), table loss (a table flattened into prose), and reading-order inversion (text from a two-column page returned in the wrong sequence). Each failure mode must be detected by the quality report and routed to the control loop for attribution.

## What We Need to Build and Enforce

The input contract from the intake layer must include the file bytes, the detected format, the encoding, and the file size. The parsing layer must reject files whose format does not match the detected modality and must normalize the encoding to UTF-8 before extraction.

The output contract to the cleaning stage must include the document intent label, the per-page modality map, the heading tree, the reading-order sequence, the protected table and code blocks, and the page and bounding-box provenance metadata for every element. The output must be a structured tree, not a flat string.

Protected-region invariants must be enforced. Table blocks, code blocks, and equation blocks must not be fragmented by the parser. The parser may represent a table as a structured object, but it must not flatten the table into a word sequence that the chunker cannot reconstruct.

Confidence thresholds and fallback routes must be explicit. A modality classification below a configured threshold must route the page to manual review or to a generic parser. A heading-tree reconstruction below a configured threshold must flag the document for review rather than silently emitting an inverted tree. A table extraction that fails the structural validation must be flagged in the quality report and must not be passed to the chunker as prose.

Execution must be stateless and horizontally scalable. Each parsing worker reads one document, applies the three components, writes the structured output and the quality report, and terminates. The parsing layer scales to one million concurrent users by adding workers rather than by scaling a single node.

Offline evaluation must use a labeled golden set of documents with known layouts and structures. The metrics must include intent classification accuracy, per-page modality routing accuracy, heading-tree parent accuracy, reading-order accuracy measured as minimum edit distance over block sequences, and table structural accuracy measured as tree edit distance or TEDS. The golden set must be versioned alongside the parsing code so that a model upgrade or a rule change can be evaluated against the same baseline. A parsing change that improves average accuracy but degrades parent accuracy on deeply nested headings must be blocked, because the parent-child chunking strategy depends on the tree rather than on the average.

## Integration and Summary

The three components of the parsing stage operate as a pipeline that shares metadata. The intent classifier produces a domain label that influences the modality routing thresholds; a legal document may require stricter table preservation than a marketing brochure. The modality router produces per-page labels that influence the structure reconstruction priorities; a page with a complex table layout requires more aggressive table detection than a page with simple prose. The structure reconstruction layer produces the heading tree and provenance metadata that the cleaning stage and the chunker consume.

The parsing stage is not a preprocessing step that can be simplified. Every downstream stage inherits the structure and metadata produced by the parser. A parser that discards headings, flattens tables, and ignores provenance will produce a retrieval pipeline that returns fluent but ungrounded answers. The parsing stage must therefore be evaluated independently with labeled metrics for intent accuracy, modality routing accuracy, heading hierarchy accuracy, reading-order accuracy, and table preservation accuracy. The quality report emitted by the parsing stage is the input to the control loop's failure attribution, and without it, a retrieval regression cannot be distinguished from a parsing defect.

## References

[1] Tao Chu. MinerU2.5: A 1.2B-Parameter Document Parsing Vision-Language Model. ACL Anthology, 2026. https://aclanthology.org/people/tao-chu/unverified/

[2] MinerU2.5-Pro: Pushing the Limits of Data-Centric Document Parsing at Scale. arXiv, 2026. https://arxiv.org/html/2604.04771v2

[3] ParseBench-2: Severity-Aware Evaluation of Document Parsing. arXiv, 2026. https://arxiv.org/html/2611.17400

[4] Xiaobo Xing et al. TableDART: Dynamic Adaptive Multi-Modal Routing for Table Understanding. arXiv, 2025. https://web3.arxiv.org/abs/2509.14671

[5] Pulse AI. Evaluating Document Extraction: Why Accuracy Alone Misleads. Pulse AI Blog, 2025. https://www.runpulse.com/blog/evaluating-document-extraction

[6] Semantic Integrity Failures in Document-to-LLM Supply Chains. arXiv, 2026. https://arxiv.org/html/2606.15020v1

[7] Scroll-Net: Geometry-Aware Constrained Decoding for Multi-Page Document Hierarchy Parsing. ACL Anthology, 2026. https://aclanthology.org/2026.emnlp-main.1483.pdf

[8] Heading Hierarchy Reconstruction for Complex and Long Documents with Level-Wise Multimodal Memory. arXiv, 2026. https://arxiv.org/html/2610.18238

[9] omnidoc-rag: Intent-aware RAG pipeline for the OmniDoc document intelligence ecosystem. PyPI, 2026. https://pypi.org/project/omnidoc-rag/0.1.3/

[10] UniDocVerse: A Multi-Tenant, Multi-Vertical Document Intelligence Platform with ReAct Agents and Hybrid Retrieval. Zenodo, 2026. https://zenodo.org

[11] HiPS: Hierarchical PDF Segmentation of Doctrinal Legal Books. arXiv, 2026. https://arxiv.org

[12] TETHER: Training-Free, Elastic, ToC-Anchored Hierarchy Extraction and Recovery in Design-Driven Long Documents. ACL Anthology, 2026. https://aclanthology.org

[13] ParseBench: A Document Parsing Benchmark for AI Agents. arXiv, 2026. https://arxiv.org