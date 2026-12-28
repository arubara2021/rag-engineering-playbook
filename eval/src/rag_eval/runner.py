"""Golden-set runner: ingest fixtures, query the gateway, score the results."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import httpx

from rag_eval.metrics import expected_match, summarize


def load_spec(golden_dir: Path) -> dict[str, Any]:
    return json.loads((golden_dir / "queries.json").read_text(encoding="utf-8"))


def ingest_documents(
    ingestion_url: str,
    golden_dir: Path,
    spec: dict[str, Any],
    tenant_override: str | None = None,
) -> list[dict[str, Any]]:
    results = []
    tenant_id = tenant_override or spec["tenant_id"]
    with httpx.Client(base_url=ingestion_url.rstrip("/"), timeout=30.0) as client:
        for relative in spec.get("documents", []):
            path = golden_dir / relative
            response = client.post(
                "/v1/documents",
                json={
                    "tenant_id": tenant_id,
                    "filename": path.name,
                    "content_type": "text/markdown",
                    "text": path.read_text(encoding="utf-8"),
                },
            )
            response.raise_for_status()
            results.append(response.json())
    return results


def run_golden(
    gateway_url: str,
    golden_dir: Path,
    ingestion_url: str | None = None,
    tenant_override: str | None = None,
) -> dict[str, Any]:
    spec = load_spec(golden_dir)
    tenant_id = tenant_override or spec["tenant_id"]
    ingested = (
        ingest_documents(ingestion_url, golden_dir, spec, tenant_override)
        if ingestion_url
        else []
    )

    results: list[dict[str, Any]] = []
    with httpx.Client(base_url=gateway_url.rstrip("/"), timeout=30.0) as client:
        for item in spec["queries"]:
            response = client.post(
                "/v1/query",
                json={"tenant_id": tenant_id, "query": item["query"]},
            )
            response.raise_for_status()
            payload = response.json()
            claims = payload.get("claims", [])
            claim_texts = [claim.get("claim_text", "") for claim in claims]
            passed = expected_match(
                payload.get("answer", ""),
                claim_texts,
                item.get("expected_contains", []),
            )
            results.append(
                {
                    "query_id": item["query_id"],
                    "query": item["query"],
                    "slice": item.get("slice", "unstratified"),
                    "expected_contains": item.get("expected_contains", []),
                    "passed": passed,
                    "answer": payload.get("answer", ""),
                    "claims": claims,
                    "abstention": payload.get("abstention", False),
                    "cache_status": payload.get("cache_status", "miss"),
                    "trace_id": payload.get("trace_id", ""),
                }
            )

    return {
        "metrics": summarize(results),
        "queries": results,
        "ingested": ingested,
    }
