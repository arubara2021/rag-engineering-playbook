"""FastAPI entrypoint for the ingestion plane."""

from __future__ import annotations

import time

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import PlainTextResponse

from rag_contracts import models as m
from rag_contracts.telemetry import Metrics
from rag_ingest.config import Settings, load_settings
from rag_ingest.embedding import build_embedder
from rag_ingest.indexing import DocumentRegistry, build_index_store
from rag_ingest.intake import IntakeRejected
from rag_ingest.pipeline import IngestionPipeline


def create_app(settings: Settings | None = None) -> FastAPI:
    resolved = settings or load_settings()
    pipeline = IngestionPipeline(
        settings=resolved,
        embedder=build_embedder(resolved.ml_api_url),
        store=build_index_store(resolved),
        registry=DocumentRegistry(resolved.registry_file),
    )
    metrics = Metrics("ingestion-api")

    app = FastAPI(title="rag-ingestion", version="0.1.0")
    app.state.pipeline = pipeline

    @app.middleware("http")
    async def record_metrics(request: Request, call_next):
        start = time.perf_counter()
        response = await call_next(request)
        elapsed_ms = (time.perf_counter() - start) * 1000.0
        metrics.inc("rag_http_requests_total")
        metrics.observe_ms("rag_http_request_duration", elapsed_ms)
        response.headers["X-Service"] = "ingestion-api"
        return response

    @app.get("/healthz")
    def healthz() -> dict[str, str]:
        return {"status": "ok", "service": "ingestion-api"}

    @app.get("/metrics", response_class=PlainTextResponse)
    def get_metrics() -> str:
        return metrics.render()

    @app.post("/v1/documents", response_model=m.IngestResponse)
    def ingest(document: m.RawDocument) -> m.IngestResponse:
        try:
            return pipeline.ingest(document)
        except IntakeRejected as error:
            raise HTTPException(status_code=422, detail=str(error)) from error

    @app.get("/v1/documents/{document_id}")
    def get_document(document_id: str, tenant_id: str) -> dict:
        record = pipeline.registry.get(tenant_id, document_id)
        if record is None:
            raise HTTPException(status_code=404, detail="document not found")
        return record

    return app


app = create_app()
