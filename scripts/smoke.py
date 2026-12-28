"""End-to-end smoke test for the walking skeleton.

Drives the live services over their public HTTP contracts:

1. ingest the golden document through ingestion-api;
2. query the gateway and assert a cited, verified answer;
3. repeat the query and assert the stage-05 cache returns a fresh trace id;
4. probe the gateway with a tenant that owns no documents and assert abstention;
5. read the control-plane trace and its attribution verdict;
6. run the release gates through control-api (unless --skip-gates).

Exits non-zero on the first failed assertion.
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Any

import httpx

REPO_ROOT = Path(__file__).resolve().parents[1]
DEFAULT_GOLDEN_DIR = REPO_ROOT / "eval" / "golden"


def fail(message: str) -> None:
    print(f"[FAIL] {message}", file=sys.stderr)
    raise SystemExit(1)


def post(client: httpx.Client, url: str, payload: dict[str, Any]) -> dict[str, Any]:
    try:
        response = client.post(url, json=payload)
    except httpx.HTTPError as error:
        fail(f"POST {url} failed: {error}")
    if response.status_code >= 400:
        fail(f"POST {url} returned {response.status_code}: {response.text}")
    return response.json()


def get(client: httpx.Client, url: str) -> dict[str, Any]:
    try:
        response = client.get(url)
    except httpx.HTTPError as error:
        fail(f"GET {url} failed: {error}")
    if response.status_code >= 400:
        fail(f"GET {url} returned {response.status_code}: {response.text}")
    return response.json()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--gateway-url", default="http://127.0.0.1:8080")
    parser.add_argument("--ingestion-url", default="http://127.0.0.1:8084")
    parser.add_argument("--control-url", default="http://127.0.0.1:8083")
    parser.add_argument("--golden-dir", type=Path, default=DEFAULT_GOLDEN_DIR)
    parser.add_argument("--skip-gates", action="store_true")
    args = parser.parse_args()

    spec = json.loads((args.golden_dir / "queries.json").read_text(encoding="utf-8"))
    tenant_id: str = spec["tenant_id"]
    print("== walking skeleton smoke ==")

    with httpx.Client(timeout=60.0) as client:
        for relative in spec["documents"]:
            document_path = args.golden_dir / relative
            if not document_path.exists():
                fail(f"golden document not found at {document_path}")
            ingested = post(
                client,
                f"{args.ingestion_url}/v1/documents",
                {
                    "tenant_id": tenant_id,
                    "filename": document_path.name,
                    "content_type": "text/markdown",
                    "text": document_path.read_text(encoding="utf-8"),
                    "metadata": {"source": "smoke"},
                },
            )
            print(
                f"[ingest] {ingested['status']} doc={ingested['document_id']} "
                f"v{ingested['document_version']} gen={ingested['index_gen']} "
                f"chunks={ingested['chunks']} parents={ingested['parents']}"
            )

        first_query = spec["queries"][0]
        query_body = {"tenant_id": tenant_id, "query": first_query["query"]}
        answer = post(client, f"{args.gateway_url}/v1/query", query_body)
        if answer["abstention"]:
            fail(f"first golden query abstained: {first_query['query']}")
        if not answer["claims"]:
            fail("answer returned no verified claims")
        claim = answer["claims"][0]
        if not claim["citations"]:
            fail("claim returned no citations")
        citation = claim["citations"][0]
        print(f"[query]  {first_query['query']}")
        print(f"         answer: {answer['answer']}")
        print(
            f"         cache={answer['cache_status']} verdict={claim['verdict']} "
            f"score={claim['entailment_score']} trace={answer['trace_id']}"
        )
        quote = citation["quote_text"].replace("\n", " / ")
        print(
            f"         cite: doc={citation['document_id']} chunk={citation['chunk_id']} "
            f"page={citation['page']} span={citation['quote_span']}"
        )
        print(f"         quote: {quote}")

        repeat = post(client, f"{args.gateway_url}/v1/query", query_body)
        if repeat["cache_status"] != "hit":
            fail(f"second identical query expected cache_status=hit, got {repeat['cache_status']}")
        if repeat["trace_id"] == answer["trace_id"]:
            fail("cache hit reused the previous trace_id")
        print(f"[cache]  second call cache_status={repeat['cache_status']} trace={repeat['trace_id']}")

        probe_tenant = "t_smoke_probe"
        if probe_tenant == tenant_id:
            probe_tenant = "t_smoke_probe_alt"
        probe = post(
            client,
            f"{args.gateway_url}/v1/query",
            {"tenant_id": probe_tenant, "query": first_query["query"]},
        )
        if not probe["abstention"]:
            fail(f"tenant probe returned a non-abstained answer for {probe_tenant}")
        print(f"[tenant] probe tenant={probe_tenant} abstention={probe['abstention']}")

        try:
            trace = get(client, f"{args.control_url}/v1/traces/{answer['trace_id']}")
            flags = ", ".join(trace.get("silent_gate_flags") or [])
            print(
                f"[trace]  id={trace['trace_id']} verdict={trace['attribution_verdict']} "
                f"flags=[{flags}] manifest={trace['release_manifest_id']}"
            )
        except SystemExit:
            print("[warn] trace not found in control plane")

        if not args.skip_gates:
            summary = post(client, f"{args.control_url}/v1/gates/run", {"ingest": False})
            metrics = summary["metrics"]
            print(
                f"[gates]  passed={summary['passed']} recall_at_k={metrics['recall_at_k']} "
                f"faithfulness={metrics['faithfulness']} "
                f"citation_coverage={metrics['citation_coverage']} "
                f"p95_ms={metrics['p95_latency_ms']} tenant_leak={metrics['tenant_leak']}"
            )
            for gate in summary["gates"]:
                status = "PASS" if gate["passed"] else "FAIL"
                print(f"         [{status}] {gate['gate_id']}")
                for failure in gate.get("failures") or []:
                    print(f"                - {failure}")
            if not summary["passed"]:
                fail("release gates failed")

    print("== smoke passed ==")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
