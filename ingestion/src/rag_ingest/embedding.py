"""Stage 04 — embedding client (local deterministic fallback or ML service)."""

from __future__ import annotations

from typing import Protocol

import httpx

from rag_contracts.text import deterministic_embedding, sparse_vector


class Embedder(Protocol):
    def embed(self, tenant_id: str, texts: list[str]) -> list[list[float]]: ...

    def sparse(self, texts: list[str]) -> list[tuple[list[int], list[float]]]: ...


class LocalEmbedder:
    """In-process deterministic embedder used for unit tests and offline runs."""

    def embed(self, tenant_id: str, texts: list[str]) -> list[list[float]]:
        return [deterministic_embedding(text) for text in texts]

    def sparse(self, texts: list[str]) -> list[tuple[list[int], list[float]]]:
        return [sparse_vector(text) for text in texts]


class HTTPEmbedder:
    """Calls the Python ML plane over the stage-04 contract."""

    def __init__(self, base_url: str, timeout: float = 15.0) -> None:
        self._client = httpx.Client(base_url=base_url.rstrip("/"), timeout=timeout)

    def embed(self, tenant_id: str, texts: list[str]) -> list[list[float]]:
        response = self._client.post("/v1/embed", json={"tenant_id": tenant_id, "texts": texts})
        response.raise_for_status()
        return response.json()["vectors"]

    def sparse(self, texts: list[str]) -> list[tuple[list[int], list[float]]]:
        response = self._client.post("/v1/sparse", json={"texts": texts})
        response.raise_for_status()
        return [
            (vector["indices"], vector["values"]) for vector in response.json()["vectors"]
        ]


def build_embedder(ml_api_url: str) -> Embedder:
    if not ml_api_url:
        return LocalEmbedder()
    return HTTPEmbedder(ml_api_url)
