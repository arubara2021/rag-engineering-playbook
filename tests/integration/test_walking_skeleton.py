"""End-to-end test for the walking skeleton.

Builds the Go binaries into a temporary directory, boots all six services on
ephemeral local ports with an isolated data directory, and drives the full
nine-stage path over the public HTTP contracts:

* stage 00-04: ingest the golden document and index it;
* stage 05-07: query the gateway, verify citations and the answer cache;
* stage 06: verify tenant isolation on both the registry and retrieval;
* stage 08: inspect traces, release manifests, and run the release gates.

The whole test is self-contained: no running stack, Docker, or external model
API is required. Go is the only external toolchain dependency.
"""

from __future__ import annotations

import json
import os
import re
import shutil
import socket
import subprocess
import sys
import time
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import httpx
import pytest

REPO_ROOT = Path(__file__).resolve().parents[2]
GOLDEN_DIR = REPO_ROOT / "eval" / "golden"
STARTUP_TIMEOUT_SECONDS = 45.0
QUOTE_SPAN_PATTERN = re.compile(r"^\d+:\d+$")
EXE_SUFFIX = ".exe" if os.name == "nt" else ""


@dataclass
class RunningService:
    name: str
    process: subprocess.Popen[bytes]
    url: str
    log_path: Path


@dataclass
class Stack:
    client: httpx.Client
    data_dir: Path
    ml_url: str
    ingestion_url: str
    retrieval_url: str
    orchestrator_url: str
    gateway_url: str
    control_url: str

    @property
    def service_urls(self) -> dict[str, str]:
        return {
            "ml-api": self.ml_url,
            "ingestion-api": self.ingestion_url,
            "retrieval": self.retrieval_url,
            "orchestrator": self.orchestrator_url,
            "gateway": self.gateway_url,
            "control-api": self.control_url,
        }


def _go_executable() -> str | None:
    candidates = [
        os.environ.get("GO_EXECUTABLE", ""),
        shutil.which("go") or "",
        str(Path.home() / ".local" / "go-sdk" / "go" / "bin" / f"go{EXE_SUFFIX}"),
        str(Path(os.environ.get("GOROOT", "")) / "bin" / f"go{EXE_SUFFIX}"),
    ]
    for candidate in candidates:
        if candidate and Path(candidate).is_file():
            return candidate
    return None


def _go_env(go_executable: str) -> dict[str, str]:
    env = os.environ.copy()
    env.setdefault("GOTOOLCHAIN", "local")
    go_root = Path(go_executable).resolve().parents[1]
    if "GOROOT" not in env and (go_root / "src" / "runtime").is_dir():
        env["GOROOT"] = str(go_root)
    return env


def _build_binaries(go_executable: str, bin_dir: Path) -> None:
    result = subprocess.run(
        [
            go_executable,
            "build",
            "-o",
            str(bin_dir) + os.sep,
            "./serving/cmd/...",
            "./control/cmd/...",
        ],
        cwd=REPO_ROOT,
        env=_go_env(go_executable),
        capture_output=True,
        text=True,
        timeout=300,
        check=False,
    )
    if result.returncode != 0:
        raise RuntimeError(f"go build failed:\n{result.stdout}\n{result.stderr}")


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _tail(path: Path, max_chars: int = 4000) -> str:
    if not path.exists():
        return "<no log>"
    text = path.read_text(encoding="utf-8", errors="replace")
    return text[-max_chars:]


def _wait_healthy(service: RunningService, timeout: float) -> None:
    deadline = time.monotonic() + timeout
    last_error = "no response"
    while time.monotonic() < deadline:
        exit_code = service.process.poll()
        if exit_code is not None:
            raise RuntimeError(
                f"{service.name} exited with code {exit_code}:\n{_tail(service.log_path)}"
            )
        try:
            response = httpx.get(f"{service.url}/healthz", timeout=1.0)
            if response.status_code == 200:
                return
            last_error = f"status {response.status_code}"
        except httpx.HTTPError as error:
            last_error = str(error)
        time.sleep(0.2)
    raise RuntimeError(
        f"{service.name} did not become healthy in {timeout:.0f}s "
        f"({last_error}):\n{_tail(service.log_path)}"
    )


def _stop_process(process: subprocess.Popen[bytes]) -> None:
    if process.poll() is not None:
        return
    if os.name == "nt":
        subprocess.run(
            ["taskkill", "/PID", str(process.pid), "/T", "/F"],
            capture_output=True,
            check=False,
            timeout=20,
        )
    else:
        process.terminate()
    try:
        process.wait(timeout=10)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)


@pytest.fixture(scope="session")
def stack(tmp_path_factory: pytest.TempPathFactory) -> Iterator[Stack]:
    go_executable = _go_executable()
    if go_executable is None:
        pytest.skip("Go toolchain not found; integration test needs `go` to build the services")

    work_dir = tmp_path_factory.mktemp("walking-skeleton")
    bin_dir = work_dir / "bin"
    log_dir = work_dir / "logs"
    data_dir = work_dir / "data"
    for directory in (bin_dir, log_dir, data_dir):
        directory.mkdir(parents=True, exist_ok=True)

    _build_binaries(go_executable, bin_dir)

    python_path = os.pathsep.join(
        str(REPO_ROOT / relative)
        for relative in ("contracts/python", "ingestion/src", "ml/src", "eval/src")
    )
    names = ("ml-api", "ingestion-api", "retrieval", "orchestrator", "gateway", "control-api")
    ports = {name: _free_port() for name in names}
    urls = {name: f"http://127.0.0.1:{ports[name]}" for name in names}

    base_env = os.environ.copy()
    base_env["PYTHONPATH"] = python_path
    base_env["PYTHONUNBUFFERED"] = "1"

    services: list[RunningService] = []
    log_handles: list[Any] = []

    def binary(name: str) -> str:
        path = bin_dir / f"{name}{EXE_SUFFIX}"
        if not path.exists():
            raise RuntimeError(f"expected Go binary at {path}")
        return str(path)

    def launch(name: str, command: list[str], env_overrides: dict[str, str]) -> None:
        env = base_env.copy()
        env.update(env_overrides)
        log_path = log_dir / f"{name}.log"
        handle = log_path.open("wb")
        log_handles.append(handle)
        kwargs: dict[str, Any] = {}
        if os.name == "nt":
            kwargs["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP
        process = subprocess.Popen(
            command,
            cwd=REPO_ROOT,
            env=env,
            stdout=handle,
            stderr=subprocess.STDOUT,
            **kwargs,
        )
        service = RunningService(name=name, process=process, url=urls[name], log_path=log_path)
        services.append(service)
        _wait_healthy(service, STARTUP_TIMEOUT_SECONDS)

    def uvicorn(module: str, app_dir: str, port: int) -> list[str]:
        return [
            sys.executable,
            "-m",
            "uvicorn",
            module,
            "--app-dir",
            str(REPO_ROOT / app_dir),
            "--host",
            "127.0.0.1",
            "--port",
            str(port),
        ]

    index_file = str(data_dir / "index.json")
    registry_file = str(data_dir / "documents.json")
    control_state = str(data_dir / "control" / "state.json")
    client = httpx.Client(timeout=30.0)

    try:
        launch("ml-api", uvicorn("rag_ml.api:app", "ml/src", ports["ml-api"]), {})
        launch(
            "ingestion-api",
            uvicorn("rag_ingest.api:app", "ingestion/src", ports["ingestion-api"]),
            {
                "ML_API_URL": urls["ml-api"],
                "INDEX_BACKEND": "file",
                "INDEX_FILE": index_file,
                "DOCUMENT_REGISTRY_FILE": registry_file,
                "INDEX_GEN": "1",
            },
        )
        launch(
            "retrieval",
            [binary("retrieval")],
            {
                "RETRIEVAL_ADDR": f"127.0.0.1:{ports['retrieval']}",
                "INDEX_BACKEND": "file",
                "INDEX_FILE": index_file,
                "INDEX_GEN": "1",
                "ML_API_URL": urls["ml-api"],
            },
        )
        launch(
            "orchestrator",
            [binary("orchestrator")],
            {
                "ORCHESTRATOR_ADDR": f"127.0.0.1:{ports['orchestrator']}",
                "ML_API_URL": urls["ml-api"],
                "MIN_EVIDENCE_SCORE": "0.05",
            },
        )
        launch(
            "control-api",
            [binary("control-api")],
            {
                "CONTROL_ADDR": f"127.0.0.1:{ports['control-api']}",
                "CONTROL_STATE_FILE": control_state,
                "GATEWAY_URL": urls["gateway"],
                "INGESTION_URL": urls["ingestion-api"],
                "EVAL_GOLDEN_DIR": str(GOLDEN_DIR),
                "INDEX_VERSION": "1",
            },
        )
        launch(
            "gateway",
            [binary("gateway")],
            {
                "GATEWAY_ADDR": f"127.0.0.1:{ports['gateway']}",
                "RETRIEVAL_URL": urls["retrieval"],
                "ORCHESTRATOR_URL": urls["orchestrator"],
                "CONTROL_URL": urls["control-api"],
                "INDEX_GEN": "1",
                "CACHE_TTL_SECONDS": "300",
                "CACHE_MAX_ENTRIES": "2048",
            },
        )
        yield Stack(
            client=client,
            data_dir=data_dir,
            ml_url=urls["ml-api"],
            ingestion_url=urls["ingestion-api"],
            retrieval_url=urls["retrieval"],
            orchestrator_url=urls["orchestrator"],
            gateway_url=urls["gateway"],
            control_url=urls["control-api"],
        )
    finally:
        client.close()
        for service in reversed(services):
            _stop_process(service.process)
        for handle in log_handles:
            handle.close()


@pytest.fixture(scope="session")
def golden() -> dict[str, Any]:
    return json.loads((GOLDEN_DIR / "queries.json").read_text(encoding="utf-8"))


@pytest.fixture(scope="session")
def ingested(stack: Stack, golden: dict[str, Any]) -> dict[str, Any]:
    assert golden["documents"], "golden spec must list at least one document"
    document_path = GOLDEN_DIR / golden["documents"][0]
    response = stack.client.post(
        f"{stack.ingestion_url}/v1/documents",
        json={
            "tenant_id": golden["tenant_id"],
            "filename": document_path.name,
            "content_type": "text/markdown",
            "text": document_path.read_text(encoding="utf-8"),
            "metadata": {"source": "integration-test"},
        },
    )
    assert response.status_code == 200, response.text
    return response.json()


def _query(stack: Stack, tenant_id: str, query_text: str) -> dict[str, Any]:
    response = stack.client.post(
        f"{stack.gateway_url}/v1/query",
        json={"tenant_id": tenant_id, "query": query_text},
    )
    assert response.status_code == 200, response.text
    return response.json()


def _golden_query(golden: dict[str, Any], query_id: str) -> dict[str, Any]:
    return next(query for query in golden["queries"] if query["query_id"] == query_id)


def test_ingest_indexes_document_and_bumps_generation(
    ingested: dict[str, Any], golden: dict[str, Any]
) -> None:
    assert ingested["status"] == "indexed"
    assert ingested["tenant_id"] == golden["tenant_id"]
    assert ingested["document_id"].startswith("doc_")
    assert ingested["document_version"] == 1
    assert ingested["index_gen"] == 1
    assert ingested["chunks"] > 0
    assert ingested["parents"] > 0
    assert ingested["intake"]["accepted"] is True
    assert ingested["intake"]["detected_format"] == "markdown"
    assert ingested["intake"]["tenant_id"] == golden["tenant_id"]


def test_document_registry_enforces_tenant_isolation(
    stack: Stack, ingested: dict[str, Any], golden: dict[str, Any]
) -> None:
    document_id = ingested["document_id"]
    own = stack.client.get(
        f"{stack.ingestion_url}/v1/documents/{document_id}",
        params={"tenant_id": golden["tenant_id"]},
    )
    assert own.status_code == 200, own.text
    assert own.json()["document_id"] == document_id

    other = stack.client.get(
        f"{stack.ingestion_url}/v1/documents/{document_id}",
        params={"tenant_id": "t_integration_probe"},
    )
    assert other.status_code == 404


def test_query_returns_verified_cited_answer_and_caches(
    stack: Stack, ingested: dict[str, Any], golden: dict[str, Any]
) -> None:
    tenant_id = golden["tenant_id"]
    query = golden["queries"][0]
    first = _query(stack, tenant_id, query["query"])

    assert first["abstention"] is False
    assert first["cache_status"] == "miss"
    assert "99.95" in first["answer"]
    assert first["trace_id"].startswith("tr_")
    assert first["claims"], "verified answers must carry at least one claim"

    claim = first["claims"][0]
    assert claim["verdict"] == "entailed"
    assert claim["entailment_score"] >= 0.6
    assert claim["citations"], "claims must carry citations"

    citation = claim["citations"][0]
    assert citation["document_id"] == ingested["document_id"]
    assert citation["chunk_id"].startswith("chk_")
    assert citation["page"] >= 1
    assert QUOTE_SPAN_PATTERN.match(citation["quote_span"])
    assert "99.95" in citation["quote_text"]
    assert citation["quote_text"] in first["answer"] or first["answer"] in citation["quote_text"]

    trace_response = stack.client.get(
        f"{stack.control_url}/v1/traces/{first['trace_id']}"
    )
    assert trace_response.status_code == 200, trace_response.text
    trace = trace_response.json()
    assert trace["trace_id"] == first["trace_id"]
    assert trace["tenant_id"] == tenant_id
    assert trace["release_manifest_id"]
    assert trace["attribution_verdict"] == "healthy"
    assert trace["stage_metrics"]["total_ms"] >= 0

    repeat = _query(stack, tenant_id, query["query"])
    assert repeat["cache_status"] == "hit"
    assert repeat["trace_id"] != first["trace_id"]
    assert repeat["request_id"] != first["request_id"]
    assert repeat["answer"] == first["answer"]
    assert len(repeat["claims"]) == len(first["claims"])

    cached_trace = stack.client.get(f"{stack.control_url}/v1/traces/{repeat['trace_id']}")
    assert cached_trace.status_code == 200, cached_trace.text
    assert cached_trace.json()["stage_metrics"]["cache_hit"] == 1


def test_other_tenant_abstains(
    stack: Stack, ingested: dict[str, Any], golden: dict[str, Any]
) -> None:
    probe = _query(stack, "t_integration_probe", golden["queries"][0]["query"])
    assert probe["abstention"] is True
    assert probe["claims"] == []
    assert probe["answer"]
    assert probe["cache_status"] == "miss"


def test_table_lookup_returns_enterprise_price(
    stack: Stack, ingested: dict[str, Any], golden: dict[str, Any]
) -> None:
    query = _golden_query(golden, "q_enterprise_price")
    answer = _query(stack, golden["tenant_id"], query["query"])
    assert answer["abstention"] is False
    for expected in query["expected_contains"]:
        assert expected.lower() in answer["answer"].lower()
    assert answer["claims"][0]["citations"][0]["document_id"] == ingested["document_id"]


def test_unanswerable_query_abstains(
    stack: Stack, ingested: dict[str, Any], golden: dict[str, Any]
) -> None:
    answer = _query(stack, golden["tenant_id"], "What is the airspeed velocity of an unladen swallow?")
    assert answer["abstention"] is True
    assert answer["claims"] == []
    assert answer["answer"]


def test_release_manifest_is_bootstrapped(stack: Stack) -> None:
    current = stack.client.get(f"{stack.control_url}/v1/releases/current")
    assert current.status_code == 200, current.text
    manifest = current.json()
    assert manifest["manifest_id"] == "rel_0001"
    assert manifest["index_version"] == 1
    assert manifest["embedding_model_version"]
    assert manifest["reranker_version"]
    assert manifest["generator_model_version"]
    assert manifest["prompt_version"]
    assert manifest["routing_policy_version"]
    assert manifest["signature"]

    releases = stack.client.get(f"{stack.control_url}/v1/releases")
    assert releases.status_code == 200, releases.text
    assert any(item["manifest_id"] == manifest["manifest_id"] for item in releases.json()["releases"])


def test_health_and_metrics_endpoints(stack: Stack) -> None:
    for name, url in stack.service_urls.items():
        health = stack.client.get(f"{url}/healthz")
        assert health.status_code == 200, f"{name} /healthz: {health.text}"
        assert health.json()["status"] == "ok"

        metrics = stack.client.get(f"{url}/metrics")
        assert metrics.status_code == 200, f"{name} /metrics: {metrics.text}"
        assert "rag_" in metrics.text


def test_release_gates_pass(
    stack: Stack, ingested: dict[str, Any], golden: dict[str, Any]
) -> None:
    response = stack.client.post(
        f"{stack.control_url}/v1/gates/run",
        json={"ingest": False},
    )
    assert response.status_code == 200, response.text
    summary = response.json()

    assert summary["passed"] is True, json.dumps(summary["gates"], indent=2)
    metrics = summary["metrics"]
    assert metrics["recall_at_k"] >= 0.9
    assert metrics["faithfulness"] >= 0.95
    assert metrics["citation_coverage"] >= 0.95
    assert metrics["p95_latency_ms"] <= 2000
    assert metrics["tenant_leak"] == 0

    gates = {gate["gate_id"]: gate for gate in summary["gates"]}
    assert set(gates) == {
        "golden_set",
        "citation_faithfulness",
        "latency_slo",
        "tenant_isolation",
    }
    for gate_id, gate in gates.items():
        assert gate["passed"] is True, f"{gate_id} failed: {gate['failures']}"
        assert gate["failures"] == []

    latest = stack.client.get(f"{stack.control_url}/v1/gates/latest")
    assert latest.status_code == 200, latest.text
    assert latest.json()["passed"] is True
    assert latest.json()["run_at"] == summary["run_at"]
