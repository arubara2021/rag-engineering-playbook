"""Pure deterministic substitutes for the ML services in the walking skeleton.

These are intentionally lexical and dependency-free. Each function has a real
production counterpart behind the same interface (embedding model, cross-encoder,
NLI model) and is replaced in Phase 2 without touching any contract.
"""

from __future__ import annotations

import math
import re
from collections import Counter

# Tokens are lowercase and identifier-preserving: dots, slashes, hyphens and
# underscores survive inside identifiers ("4.2", "2.0", "ERR_0x8007", "sign-on")
# while sentence-final periods are dropped because a dot must be followed by an
# alphanumeric to continue a token.
TOKEN_RE = re.compile(r"[a-z0-9][a-z0-9_/-]*(?:\.[a-z0-9][a-z0-9_/-]*)*")

# English function words ignored by the lexical fakes (embedding, sparse index,
# reranker, NLI, and the Go extractive generator). Negations ("no", "not") and
# modal "may" stay in: they carry meaning in contracts and policy documents.
STOPWORDS = frozenset(
    {
        "a", "an", "and", "are", "as", "at", "be", "been", "but", "by", "can",
        "could", "did", "do", "does", "for", "from", "had", "has", "have", "how",
        "i", "if", "in", "into", "is", "it", "its", "me", "might", "more", "most",
        "must", "my", "of", "on", "or", "our", "should", "so", "some", "such",
        "than", "that", "the", "their", "them", "then", "there", "these", "they",
        "this", "those", "to", "was", "we", "were", "what", "when", "where",
        "which", "who", "whom", "why", "will", "with", "would", "you", "your",
    }
)

_FNV_OFFSET = 2166136261
_FNV_PRIME = 16777619
_INDEX_MASK = 0x7FFFFFFF

EMBEDDING_DIM = 256
EMBEDDING_MODEL = "hash-embed-256@v1"
RERANKER_MODEL = "token-overlap@v1"
NLI_MODEL = "token-coverage@v1"
PARSE_ROUTER_MODEL = "heuristic-router@v1"


def tokenize(text: str) -> list[str]:
    """Lowercase and split into identifier-preserving tokens.

    Preserves dots, slashes, hyphens and underscores so clause numbers and error
    codes survive tokenization (stage 06 sparse-path requirement).
    """
    return TOKEN_RE.findall(text.lower())


def normalize_token(token: str) -> str:
    """Light plural stemming: strip one trailing ``s`` from longer words.

    Keeps ``ss`` endings ("access", "business") and short tokens ("sla", "tls")
    intact. Mirrors ``query.normalizeContentToken`` in the Go serving plane.
    """
    if len(token) > 3 and token.endswith("s") and not token.endswith("ss"):
        return token[:-1]
    return token


def content_tokens(text: str) -> list[str]:
    """Return identifier-preserving tokens with function words removed.

    Mirrors ``query.ContentTokens`` in the Go serving plane so both sides of the
    boundary score the same terms.
    """
    tokens: list[str] = []
    for token in tokenize(text):
        if token in STOPWORDS:
            continue
        tokens.append(normalize_token(token))
    return tokens


def fnv1a(token: str) -> int:
    """32-bit FNV-1a hash, masked to a positive 31-bit sparse index."""
    value = _FNV_OFFSET
    for byte in token.encode("utf-8"):
        value ^= byte
        value = (value * _FNV_PRIME) & 0xFFFFFFFF
    return value & _INDEX_MASK


def sparse_vector(text: str) -> tuple[list[int], list[float]]:
    """Return a normalized term-frequency sparse vector as (indices, values)."""
    counts = Counter(fnv1a(token) for token in content_tokens(text))
    if not counts:
        return [], []
    max_tf = max(counts.values())
    items = sorted(counts.items())
    indices = [index for index, _ in items]
    values = [round(count / max_tf, 6) for _, count in items]
    return indices, values


def deterministic_embedding(text: str, dim: int = EMBEDDING_DIM) -> list[float]:
    """Signed hashing-trick bag-of-words embedding with unit L2 norm.

    Identical text yields an identical vector; texts sharing tokens have positive
    cosine similarity. This is a lexical stand-in, not a semantic model.
    """
    vector = [0.0] * dim
    for token in content_tokens(text):
        hashed = fnv1a(token)
        index = hashed % dim
        sign = 1.0 if ((hashed >> 8) & 1) == 0 else -1.0
        vector[index] += sign
    norm = math.sqrt(sum(value * value for value in vector))
    if norm == 0.0:
        return vector
    return [round(value / norm, 6) for value in vector]


def _bigrams(tokens: list[str]) -> set[tuple[str, str]]:
    return {(tokens[index], tokens[index + 1]) for index in range(len(tokens) - 1)}


def rerank_score(query: str, document: str) -> float:
    """Blend Jaccard, query-term coverage, and phrase overlap into [0, 1].

    Token overlap is necessary but not sufficient for lexical relevance: two
    documents can share the same query words in unrelated places. A small
    adjacent-bigram term rewards documents where query words appear together as
    phrases (e.g. "data residency"), which breaks those ties toward the passage
    that actually answers the question.
    """
    query_tokens = content_tokens(query)
    doc_tokens = content_tokens(document)
    query_terms = set(query_tokens)
    doc_terms = set(doc_tokens)
    if not query_terms or not doc_terms:
        return 0.0
    union = len(query_terms | doc_terms)
    jaccard = len(query_terms & doc_terms) / union if union else 0.0
    coverage = len(query_terms & doc_terms) / len(query_terms)
    query_bigrams = _bigrams(query_tokens)
    if not query_bigrams:
        return round(0.5 * jaccard + 0.5 * coverage, 6)
    doc_bigrams = _bigrams(doc_tokens)
    phrase = len(query_bigrams & doc_bigrams) / len(query_bigrams)
    return round(0.45 * jaccard + 0.45 * coverage + 0.10 * phrase, 6)


def nli_verdict(premise: str, hypothesis: str) -> tuple[str, float]:
    """Token-coverage entailment check. Returns (verdict, coverage)."""
    premise_terms = set(content_tokens(premise))
    hypothesis_terms = set(content_tokens(hypothesis))
    if not hypothesis_terms:
        return "neutral", 0.0
    coverage = len(hypothesis_terms & premise_terms) / len(hypothesis_terms)
    if coverage >= 0.6:
        return "entailed", round(coverage, 4)
    return "neutral", round(coverage, 4)


def route_modality(text: str) -> tuple[str, float]:
    """Heuristic page-modality classifier used by the parse router."""
    if "```" in text:
        return "code_heavy", 0.9
    lines = [line.strip() for line in text.splitlines() if line.strip()]
    pipe_rows = sum(1 for line in lines if line.startswith("|") and line.endswith("|"))
    if pipe_rows >= 2:
        return "table_heavy", 0.9
    if text.strip():
        return "text_native", 0.95
    return "scanned", 0.5


def estimate_tokens(text: str) -> int:
    """Cheap char/4 token estimate used until the canonical tokenizer registry lands."""
    return max(1, (len(text) + 3) // 4)
