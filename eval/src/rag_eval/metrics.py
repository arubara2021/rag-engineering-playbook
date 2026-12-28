"""Golden-set metrics for the walking skeleton."""

from __future__ import annotations

from typing import Any


def expected_match(answer: str, claim_texts: list[str], expected: list[str]) -> bool:
    haystack = " ".join([answer, *claim_texts]).lower()
    return any(needle.lower() in haystack for needle in expected)


def summarize(results: list[dict[str, Any]]) -> dict[str, float]:
    total = len(results)
    if total == 0:
        return {
            "recall_at_k": 0.0,
            "faithfulness": 0.0,
            "citation_coverage": 0.0,
            "abstention_rate": 0.0,
        }
    passed = sum(1 for result in results if result.get("passed"))
    claims = [claim for result in results for claim in result.get("claims", [])]
    entailed = sum(1 for claim in claims if claim.get("verdict") == "entailed")
    cited = sum(
        1
        for result in results
        if not result.get("abstention")
        and any(claim.get("citations") for claim in result.get("claims", []))
    )
    abstained = sum(1 for result in results if result.get("abstention"))
    return {
        "recall_at_k": round(passed / total, 4),
        "faithfulness": round(entailed / len(claims), 4) if claims else 0.0,
        "citation_coverage": round(cited / total, 4),
        "abstention_rate": round(abstained / total, 4),
    }
