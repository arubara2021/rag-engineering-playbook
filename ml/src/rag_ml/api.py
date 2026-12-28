"""ML service endpoints.

In production this process is replaced by GPU model servers (embedding model,
cross-encoder reranker, NLI model, VLM parse router) behind the same contract.
The skeleton keeps the HTTP shapes and the batching boundary intact while using
deterministic lexical implementations.
"""

from __future__ import annotations

import time

from fastapi import FastAPI, Request
from fastapi.responses import PlainTextResponse

from rag_contracts import models as m
from rag_contracts.telemetry import Metrics
from rag_contracts.text import (
    EMBEDDING_MODEL,
    NLI_MODEL,
    PARSE_ROUTER_MODEL,
    RERANKER_MODEL,
    deterministic_embedding,
    nli_verdict,
    rerank_score,
    route_modality,
    sparse_vector,
)

app = FastAPI(title="rag-ml", version="0.1.0")
metrics = Metrics("ml-api")


@app.middleware("http")
async def record_metrics(request: Request, call_next):
    start = time.perf_counter()
    response = await call_next(request)
    elapsed_ms = (time.perf_counter() - start) * 1000.0
    metrics.inc("rag_http_requests_total")
    metrics.observe_ms("rag_http_request_duration", elapsed_ms)
    response.headers["X-Service"] = "ml-api"
    return response


@app.get("/healthz")
def healthz() -> dict[str, str]:
    return {"status": "ok", "service": "ml-api"}


@app.get("/metrics", response_class=PlainTextResponse)
def get_metrics() -> str:
    return metrics.render()


@app.post("/v1/embed", response_model=m.EmbedResponse)
def embed(request: m.EmbedRequest) -> m.EmbedResponse:
    return m.EmbedResponse(
        model=EMBEDDING_MODEL,
        vectors=[deterministic_embedding(text) for text in request.texts],
    )


@app.post("/v1/sparse", response_model=m.SparseResponse)
def sparse(request: m.SparseRequest) -> m.SparseResponse:
    vectors: list[m.SparseVector] = []
    for text in request.texts:
        indices, values = sparse_vector(text)
        vectors.append(m.SparseVector(indices=indices, values=values))
    return m.SparseResponse(model="fnv1a-tf@v1", vectors=vectors)


@app.post("/v1/rerank", response_model=m.RerankResponse)
def rerank(request: m.RerankRequest) -> m.RerankResponse:
    return m.RerankResponse(
        model=RERANKER_MODEL,
        scores=[rerank_score(request.query, document.text) for document in request.documents],
    )


@app.post("/v1/nli", response_model=m.NLIResponse)
def nli(request: m.NLIRequest) -> m.NLIResponse:
    verdict, score = nli_verdict(request.premise, request.hypothesis)
    return m.NLIResponse(model=NLI_MODEL, verdict=verdict, score=score)


@app.post("/v1/parse-route", response_model=m.ParseRouteResponse)
def parse_route(request: m.ParseRouteRequest) -> m.ParseRouteResponse:
    modality, confidence = route_modality(request.text)
    return m.ParseRouteResponse(
        model=PARSE_ROUTER_MODEL,
        modality=modality,
        confidence=confidence,
    )
