# Step 7: Orchestrated Generation, Escalation Ladder, and Verified Citations

## Overview of the Generation and Verification Stage

The generation stage is the eighth layer of the retrieval augmented generation pipeline. This layer receives the calibrated, provenance-anchored evidence set from the hybrid retrieval stage and produces the final answer that the user sees. The retrieval stage decided which chunks are relevant. The generation stage decides which claims the answer will make, which evidence supports each claim, and whether the evidence is sufficient to make the claim at all.

A naive generation layer stuffs the top-k retrieved chunks into a single prompt and trusts the language model to produce a grounded answer with inline bracket citations. This approach fails at the target scale for four reasons. First, the model hallucinates when the context is insufficient. The RAGTruth corpus shows that GPT-4-0613 hallucinates in 9.3 percent of responses despite having the context [6]. Second, the model ignores the retrieved evidence when its parametric knowledge is stronger. The FACTUM analysis reframes citation hallucination as a coordination failure between the attention pathway that reads the context and the feed-forward pathway that recalls parametric knowledge [9]. Third, the model attaches citations that do not support the claim. A study of citation fidelity coins the term attribution laundering to describe the gap between a citation that points to a real document and a citation that actually entails the generated sentence [6]. Fourth, the model's attention decays across long contexts. The lost-in-the-middle phenomenon causes the model to under-attend to evidence positioned in the middle of a long context window [4].

The generation stage must therefore be orchestrated rather than single-shot. The stage performs three functions in sequence. The orchestrator evaluates whether the retrieved evidence is sufficient to answer the query, and escalates through a ladder of retrieval strategies when it is not. The claim-level verifier decomposes the generated answer into atomic claims and checks each claim against its cited source span using an entailment model. The token budgeting and model-tier component assigns each request a deterministic token budget and routes the request to the appropriate model tier so that a simple lookup does not consume a frontier model's reasoning budget and a complex reconciliation does not run on a lightweight model that cannot handle it.

## Real-World Generation, Grounding, and Citation Problems

The research and production literature from 2024 through 2026 documents a consistent set of failure modes in RAG generation.

Parametric knowledge override is the foundational grounding failure. The model answers from its training data rather than from the retrieved evidence, and the citation that it attaches is a post-hoc annotation rather than a causal dependency [10]. The TREC BioGen analysis describes post-hoc rationalization as the phenomenon where the model generates an answer from internal pre-trained knowledge and subsequently attaches citations that appear relevant without genuinely synthesizing the retrieved text [10]. The consequence is an illusion of verification: the answer looks grounded because it carries citations, but the citations did not drive the generation.

Lost-in-the-middle attention decay is the long-context failure. The model attends reliably to evidence at the beginning and the end of the context window, but it under-attends to evidence in the middle [4]. A pipeline that packs twenty parent chunks into a single prompt places ten of them in the middle, and those ten are the ones the model is least likely to use. The 2026 long-context benchmarks show twenty-point accuracy drops as distractor tokens increase, and the effect is not eliminated by increasing the context window size [4].

Citation theater is the verification failure. The model attaches a plausible-looking chunk identifier to a claim, but the cited span does not entail the claim. The ALCE benchmark separates citation recall, which measures whether the concatenation of all cited sources fully supports the citing sentence, from citation precision, which detects irrelevant citations by checking whether the sentence is still supported after removing one of the sources [3]. A system that attaches five citations to every sentence may have high recall and low precision, because four of the five citations are irrelevant. The citation fidelity study reports that the best systems on the ELI5 dataset lack complete support fifty percent of the time [6].

Multi-hop bridge failures are the retrieval-generation interaction failure. A query that requires two pieces of evidence, such as a comparison between two contracts, cannot be answered from a single retrieval pass if the two pieces are in different documents. The model produces a partial answer or a hallucinated bridge. The escalation ladder exists to detect this failure and to issue an additional targeted retrieval hop rather than accepting the partial answer.

Runaway token spend and tail-latency spikes are the economic failure. A pipeline that invokes a frontier reasoning model on every query, including simple clause lookups, pays the frontier model's cost and latency for work that a lightweight model could handle. The VikingRAG adaptive escalation study shows that an adaptive strategy consumes only 49.8 to 81.1 percent of the tokens and 73.1 to 89.8 percent of the latency of a non-adaptive pipeline while preserving accuracy [8].

Noisy-neighbor token exhaustion is the multi-tenant fairness failure. A single tenant that submits a burst of complex queries can exhaust the shared inference pool and starve the other tenants. The per-tenant token bucket exists to prevent this, and the admission control layer must enforce it before the request reaches the model.

Indirect prompt injection through retrieved text is the security failure. A malicious document can contain instructions that the model interprets as system-level commands. The generation stage must maintain a strict structural separation between trusted system instructions and untrusted retrieved content, and it must apply output redaction to prevent the model from leaking secrets that appear in the retrieved text.

## Downstream Blast Radius

Generation and verification decisions cascade into adjacent stages.

In the semantic cache and routing stage, the verification gates prevent ungrounded or abstained answers from poisoning the cache. The cache admission policy accepts an answer only after the claim-level verifier has confirmed that every core claim is entailed by its cited span. An answer that carries an unsupported claim or an abstention flag is not cached, because caching it would serve the same error to every subsequent user who asks a similar question. The escalation callbacks also refine the router's calibration over time: a query that the router classified as simple but that triggered two escalation rungs is a signal that the router's complexity classifier under-estimated the query, and the control loop uses that signal to retune the classifier.

In the hybrid retrieval stage, the escalation ladder invokes widened top-k retrieval, full-document parent assembly, or targeted extra-hop sub-queries when the initial evidence fails the sufficiency check. The retrieval stage must therefore support a callback interface that accepts a follow-up query and a retrieval scope, and it must return the new evidence with the same provenance metadata as the initial retrieval. A retrieval stage that cannot accept a callback forces the orchestrator to re-run the entire pipeline, which doubles the latency and cost of every escalated query.

In the control loop, the claim-level verification failures, the sufficiency abstentions, and the escalation frequency feed the failure attribution. A release that increases the unsupported-claim rate on the golden set fails the gate. A release that increases the escalation frequency without a corresponding accuracy improvement indicates that the sufficiency checker has become too conservative. The control loop uses these signals to attribute the regression to the generation stage rather than to the retrieval stage, and it triggers a rollback or a retuning of the sufficiency threshold.

## Component One: Orchestrator and Escalation Ladder

The orchestrator answers the question of whether the retrieved evidence is sufficient to answer the query, and if not, which escalation strategy to apply. The orchestrator is a state machine with four rungs, and it transitions from one rung to the next only when the current rung fails the sufficiency check.

The first rung is the sufficient-context check. The orchestrator evaluates the calibrated reranker scores, the lexical entity coverage, and a fast pre-generation sufficiency classifier before committing any generation tokens. The check distinguishes three states: sufficient, ambiguous or partial, and insufficient or unanswerable. The insufficient state triggers a calibrated abstention when the evidence does not exist anywhere in the tenant's corpus. The ambiguous state triggers the next rung of the ladder. The VikingRAG study shows that the key challenge in adaptive escalation is evidence-sufficiency judgment, and that a constraint-aware adequacy checker achieves a substantially higher correct-decision rate than a naive prompt [8].

The second rung is low-cost retrieval synthesis. The orchestrator packs the deduplicated, relevance-ordered parent chunks and intact tables into a single prompt. The packing must mitigate the lost-in-the-middle effect by anchoring the highest-salience evidence at the edges of the context window and placing the lower-salience evidence in the middle [4]. The fast path completes within the first-token latency budget and serves the majority of queries.

The third rung is the full-document read escalation. When the query requires global summarization, cross-section reconciliation, or table-wide aggregation, and the chunk-level evidence is insufficient, the orchestrator retrieves the full canonical parsed document and runs a long-context generation pass. The prefix caching infrastructure can cache the document representation across queries from the same tenant, which amortizes the cost of the full-document read across the tenant's session.

The fourth rung is the extra-hop iterative retrieval. The orchestrator performs a bounded gap analysis, formulates targeted follow-up sub-queries for the missing bridge entities or clauses, invokes the hybrid retrieval stage, merges the new evidence with the existing evidence, and re-runs the synthesis. The maximum hop count is strictly enforced to prevent infinite escalation loops.

The failure modes of the orchestrator are infinite escalation loops, runaway tail latency from cascading rungs, and prompt-cache thrashing across tenants. The maximum hop count and the wall-clock timeout are hard limits, and the orchestrator must return the best available answer with an uncertainty flag rather than failing when the limits are reached.

## Component Two: Claim-Level Citation Verification

The claim-level verifier answers the question of whether each claim in the generated answer is actually entailed by its cited source span. The verifier enforces the distinction between an attached citation and a verified citation.

Attached is not verified. The TREC BioGen analysis describes post-hoc rationalization as the model generating an answer from parametric knowledge and subsequently attaching citations that appear relevant [10]. The citation fidelity study documents attribution laundering, where the citation points to a real document but the document does not support the claim [6]. The verifier exists to catch these failures before the answer reaches the user.

The verifier architecture has three stages. The first stage is atomic claim decomposition. The verifier segments the generated prose and table cells into atomic verifiable claims, and it binds each claim to the candidate chunk identifiers, page anchors, and bounding-box coordinates that the model cited. The second stage is entailment verification. The verifier runs a fast natural language inference model over the premise, which is the cited source span, and the hypothesis, which is the atomic claim. The model returns one of three verdicts: entailed, contradicted, or neutral or unsupported. The third stage is the remediation policy. The verifier strips or hedges neutral and unsupported claims, rejects contradicted claims, and triggers a targeted escalation retry when core claims fail verification. The verifier renders the UI-ready provenance pointer only for entailed claims.

The verifier must use a model that is calibrated for the entailment task. The prompt-based abstention study shows that small frozen models abstain reliably when the evidence is missing but still answer 41.6 percent of misleading questions under explicit abstention prompting [7]. The verifier is not a substitute for a well-calibrated sufficiency check; it is a post-generation safety net that catches the claims that the sufficiency check missed.

The failure modes of the verifier are latency bottlenecks on long multi-paragraph answers, false-negative rejections on valid arithmetic or unit conversions across table cells, and broken bounding-box mapping after parent-child merging. The verifier must run in parallel across claims, and it must have a fallback that accepts a claim when the entailment model's confidence is below a configured threshold rather than rejecting every ambiguous claim.

## Component Three: Token Budgeting and Dynamic Model Tier Selection

The token budgeting and model-tier component answers the question of how much compute each request deserves and which model should serve it. The component guarantees predictable unit economics and strict multi-tenant fairness.

The per-request token budget is a knapsack allocation across four buckets: system instructions, packed evidence context, optional reasoning or scratchpad tokens, and maximum output tokens. The allocation is deterministic, and when the retrieved tables and parent chunks exceed the request ceiling, the component applies a deterministic truncation or summarization fallback rather than silently dropping evidence.

The per-tenant quota is a distributed token-bucket rate limiter that tracks input tokens, cached-prefix tokens, and output tokens per minute and per day for each tenant. The admission control layer rejects requests that exceed the tenant's quota before they reach the model, and it applies graceful degradation under burst load so that a single large tenant cannot starve the shared pool.

The dynamic model-tier selection routes each synthesis or escalation step across a heterogeneous fleet. Lightweight small language models handle sufficiency checks, simple single-chunk factoids, and claim verification. Mid-tier workhorse models handle standard multi-chunk synthesis. Frontier reasoning models handle multi-hop synthesis, complex financial or legal reconciliation, and full-document analysis. The routing decision is a function of the complexity tier from the execution plan, the context size, the latency service level agreement, and the remaining tenant budget.

The failure modes of the token budgeting component are model-tier oscillation during escalation, overly tight request budgets truncating critical evidence tails, and distributed rate-limiter hot-key contention at high query-per-second rates. The model-tier selection must be monotonic across the escalation ladder, so that a rung never downgrades to a cheaper model when the evidence is already insufficient. The request budget must reserve a minimum evidence tail budget so that the truncation fallback does not remove the evidence that the sufficiency check approved.

## What We Need to Build and Enforce

The generation stage must enforce a set of architectural contracts and invariants.

The input contract from the hybrid retrieval stage must include the `RankedEvidenceSet` with the query identifier, the tenant identifier, the candidate array with the chunk identifier, the parent identifier, the reranker score, the resolved payload, the page anchors, and the bounding-box list. The input must also include the `QueryExecutionPlan` with the complexity tier, the hop count, the budget policy, and the fallback rules.

The output contract to the client and to the control loop must include the `VerifiedGenerationResponse` with the request identifier, the tenant identifier, the document version, the answer text, the claim array, the escalation path taken, the model tiers used, the token usage breakdown, and the abstention flag. Each claim must carry the claim identifier, the claim text, the verdict, the entailment score, and the citation array with the document identifier, the chunk identifier, the page number, the bounding box, and the quote span.

The security and prompt-injection invariants must maintain a strict structural separation between trusted system instructions and untrusted retrieved content. The generation stage must use XML or role delimiters and instruction-hierarchy hardening, and it must apply output redaction to prevent the model from leaking secrets that appear in the retrieved text.

The latency and circuit-breaker budgets must be explicit. The sufficiency check must complete within forty milliseconds. The first-token latency on the fast path must complete within four hundred milliseconds. The claim verification must complete within eighty milliseconds per claim. The escalation ladder must have a hard wall-clock timeout, and the circuit breaker must open when a model tier's error rate or latency exceeds a configured threshold.

The offline and online evaluation gates must measure the sufficient-context detection F1, the unanswerable abstention accuracy, the ALCE citation precision and recall, the claim entailment faithfulness rate, the escalation cost-versus-recall Pareto curve, and the token-budget compliance under a one-million-concurrent load simulation. A release that reduces the claim entailment faithfulness rate below ninety-eight percent on the golden set fails the gate. A release that increases the escalation frequency without improving the end-to-end accuracy fails the gate, because the escalation is consuming budget without producing a better answer.

## Integration of the Three Components and Summary

The three components of the generation stage operate as a coordinated synthesis and verification pipeline. The orchestrator evaluates sufficiency and escalates through the ladder. The claim-level verifier checks every claim against its cited span. The token budgeting and model-tier component assigns the budget and selects the model for each step.

The integration trace for a user query proceeds as follows. The evidence set arrives from the retrieval stage. The orchestrator runs the sufficiency check and determines that the evidence is ambiguous because the query requires a cross-section reconciliation. The orchestrator escalates to the full-document read rung and retrieves the canonical parsed document. The generation pass produces an answer with inline citations. The claim verifier decomposes the answer into atomic claims and runs the entailment model over each claim and its cited span. Two claims are entailed, one claim is neutral because the cited table cell does not support the claim, and the verifier hedges that claim. The token budgeting component records the token usage and returns the verified response with the hedged claim and the provenance pointers for the entailed claims. The cache admission gate accepts the response because the core claims are entailed, and the control loop records the escalation path and the verification verdicts.

The generation stage is not a text-completion service that appends citations to whatever the model produces. The generation stage is the component that determines whether the answer is grounded, whether the evidence is sufficient, and whether the cost of the answer is proportionate to the query's complexity. A stage that trusts inline brackets without verification produces attribution laundering. A stage that generates without a sufficiency check hallucinates when the context is missing. A stage that uses a frontier model for every query wastes budget on simple lookups. The stage must be sufficiency-aware, verification-aware, and budget-aware, and it must emit enough telemetry for the control loop to attribute a correctness or cost regression to the component that caused it.

## References

[1] Setiawan, Y. A. Prompt-Based Abstention Fails Under Misleading Context: A Controlled Study of Small Frozen RAG Models. AACL-IJCNLP 2026, pages 3368–3386. https://aclanthology.org/2026.aacl-long.153/

[2] VikingRAG: Accurate and Token-efficient Retrieval-augmented Generation over Structured Documents. arXiv:2609.11390. https://arxiv.org/html/2609.11390v2

[3] Gao, T., Yen, H., Yu, J., and Chen, D. Enabling Large Language Models to Generate Text with Citations. EMNLP 2023, pages 6465–6488. https://aclanthology.org/2023.emnlp-main.398.pdf

[4] Query-Guided RoPE Modulation for Lost-in-the-Middle Mitigation in Long-Context LLMs. arXiv, 2026. https://export.arxiv.org

[5] Dassen, M., Kotula, R., Murray, K., Yates, A., Lawrie, D., Kayi, E., Mayfield, J., and Duh, K. FACTUM: Mechanistic Detection of Citation Hallucination in Long-Form RAG. Advances in Information Retrieval, 2026. https://dl.acm.org/doi/abs/10.1007/978-3-032-21289-4_18

[6] Citation fidelity in enterprise RAG: why retrieving a passage is not supporting it and why the attached citation raises reader trust before it raises answer correctness. Zenodo, 2026. https://zenodo.org/records/23699682

[7] TREC 2025 BioGen Track: GE HealthCare Submission. NIST TREC, 2025. https://trec.nist.gov/pubs/trec34/papers/GEHC-HTIC.biogen.pdf

[8] Self-Route: Escalating to Full-Context Reading When Retrieved Chunks Are Insufficient. Google Research, 2026. https://aiwiki.ai

[9] Mody, D. The attribution-compression frontier in retrieval-augmented generation. arXiv:2609.14245, 2026. https://arxiv.org/abs/2609.14245

[10] Seeing Through the MiRAGE: Evaluating Multimodal Retrieval Augmented Generation. arXiv, 2025. https://arxiv.org