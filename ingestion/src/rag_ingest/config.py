"""Environment-driven configuration for the ingestion plane."""

from __future__ import annotations

import os
from dataclasses import dataclass
from pathlib import Path


@dataclass(frozen=True)
class Settings:
    index_backend: str = "file"
    index_file: Path = Path("data/index.json")
    registry_file: Path = Path("data/documents.json")
    qdrant_url: str = "http://127.0.0.1:6333"
    qdrant_collection: str = "rag_chunks"
    ml_api_url: str = "http://127.0.0.1:8085"
    index_gen: int = 1
    max_document_bytes: int = 50 * 1024 * 1024
    child_token_target: int = 300
    parent_token_target: int = 1500
    request_timeout_seconds: float = 15.0


def load_settings() -> Settings:
    return Settings(
        index_backend=os.getenv("INDEX_BACKEND", "file"),
        index_file=Path(os.getenv("INDEX_FILE", "data/index.json")),
        registry_file=Path(os.getenv("DOCUMENT_REGISTRY_FILE", "data/documents.json")),
        qdrant_url=os.getenv("QDRANT_URL", "http://127.0.0.1:6333"),
        qdrant_collection=os.getenv("QDRANT_COLLECTION", "rag_chunks"),
        ml_api_url=os.getenv("ML_API_URL", ""),
        index_gen=int(os.getenv("INDEX_GEN", "1")),
        max_document_bytes=int(os.getenv("MAX_DOCUMENT_BYTES", str(50 * 1024 * 1024))),
        child_token_target=int(os.getenv("CHILD_TOKEN_TARGET", "300")),
        parent_token_target=int(os.getenv("PARENT_TOKEN_TARGET", "1500")),
    )
