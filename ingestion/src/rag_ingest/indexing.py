"""Stage 04 — index writers: local JSON snapshot (dev) and Qdrant (scale path)."""

from __future__ import annotations

import json
import os
import threading
import uuid
from datetime import UTC, datetime
from pathlib import Path
from typing import Protocol

import httpx

from rag_contracts import models as m
from rag_ingest.config import Settings


class IndexStore(Protocol):
    def current_index_gen(self) -> int: ...

    def upsert(
        self,
        tenant_id: str,
        document_id: str,
        document_version: int,
        chunks: list[m.IndexedChunk],
        parents: list[m.ParentUnit],
    ) -> None: ...


class DocumentRegistry:
    """Version tracking for idempotent re-ingestion of the same filename."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self._lock = threading.Lock()

    def _load(self) -> dict[str, dict]:
        if not self.path.exists():
            return {}
        try:
            return json.loads(self.path.read_text(encoding="utf-8"))
        except (json.JSONDecodeError, OSError):
            return {}

    def get(self, tenant_id: str, document_id: str) -> dict | None:
        return self._load().get(f"{tenant_id}:{document_id}")

    def get_version(self, tenant_id: str, document_id: str) -> int:
        record = self.get(tenant_id, document_id)
        return int(record.get("document_version", 0)) if record else 0

    def record(self, tenant_id: str, document_id: str, record: dict) -> None:
        with self._lock:
            data = self._load()
            data[f"{tenant_id}:{document_id}"] = record
            self.path.parent.mkdir(parents=True, exist_ok=True)
            temp = self.path.with_name(self.path.name + ".tmp")
            temp.write_text(json.dumps(data, indent=2), encoding="utf-8")
            os.replace(temp, self.path)


class FileIndexStore:
    """Single-node snapshot index. Fine for the walking skeleton and tests."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self._lock = threading.Lock()

    def load(self) -> m.IndexSnapshot:
        if not self.path.exists():
            return m.IndexSnapshot()
        try:
            return m.IndexSnapshot.model_validate_json(self.path.read_text(encoding="utf-8"))
        except (ValueError, OSError):
            return m.IndexSnapshot()

    def current_index_gen(self) -> int:
        # An absent or unreadable snapshot is generation 0 so the first
        # ingestion lands on generation 1 (or settings.index_gen if higher).
        if not self.path.exists():
            return 0
        try:
            snapshot = m.IndexSnapshot.model_validate_json(self.path.read_text(encoding="utf-8"))
        except (ValueError, OSError):
            return 0
        return snapshot.index_gen

    def upsert(
        self,
        tenant_id: str,
        document_id: str,
        document_version: int,
        chunks: list[m.IndexedChunk],
        parents: list[m.ParentUnit],
    ) -> None:
        with self._lock:
            snapshot = self.load()
            removed_parents = {
                item.chunk.parent_id
                for item in snapshot.chunks
                if item.chunk.tenant_id == tenant_id and item.chunk.document_id == document_id
            }
            snapshot.chunks = [
                item
                for item in snapshot.chunks
                if not (
                    item.chunk.tenant_id == tenant_id and item.chunk.document_id == document_id
                )
            ]
            referenced = {item.chunk.parent_id for item in snapshot.chunks}
            for parent_id in list(snapshot.parents):
                if parent_id in removed_parents and parent_id not in referenced:
                    snapshot.parents.pop(parent_id, None)

            snapshot.chunks.extend(chunks)
            for parent in parents:
                snapshot.parents[parent.parent_id] = parent
            snapshot.index_gen = max(
                snapshot.index_gen, max((item.chunk.index_gen for item in chunks), default=1)
            )
            snapshot.updated_at = datetime.now(UTC).isoformat()
            snapshot.documents[f"{tenant_id}:{document_id}"] = {
                "tenant_id": tenant_id,
                "document_id": document_id,
                "document_version": document_version,
                "chunks": len(chunks),
                "updated_at": snapshot.updated_at,
            }
            self.path.parent.mkdir(parents=True, exist_ok=True)
            temp = self.path.with_name(self.path.name + ".tmp")
            temp.write_text(snapshot.model_dump_json(), encoding="utf-8")
            os.replace(temp, self.path)


class QdrantIndexStore:
    """Qdrant adapter: one point per child with named dense + sparse vectors.

    Dense and sparse live on the same point, so the stage-04 dual-write is a
    single atomic upsert and the chunk identifier cannot drift between channels.
    """

    def __init__(self, url: str, collection: str, timeout: float = 5.0) -> None:
        self.client = httpx.Client(base_url=url.rstrip("/"), timeout=timeout)
        self.collection = collection
        self._ensured = False
        self._lock = threading.Lock()

    def _ensure_collection(self, dimension: int) -> None:
        if self._ensured:
            return
        with self._lock:
            if self._ensured:
                return
            response = self.client.get(f"/collections/{self.collection}")
            if response.status_code == 404:
                create = self.client.put(
                    f"/collections/{self.collection}",
                    json={
                        "vectors": {"dense": {"size": dimension, "distance": "Cosine"}},
                        "sparse_vectors": {"sparse": {}},
                    },
                )
                create.raise_for_status()
                for field_name, schema in (
                    ("tenant_id", {"type": "keyword", "is_tenant": True}),
                    ("document_id", {"type": "keyword"}),
                ):
                    index = self.client.put(
                        f"/collections/{self.collection}/index",
                        params={"wait": "true"},
                        json={"field_name": field_name, "field_schema": schema},
                    )
                    index.raise_for_status()
            else:
                response.raise_for_status()
            self._ensured = True

    def current_index_gen(self) -> int:
        # Qdrant deployments advance generations by bumping INDEX_GEN at deploy
        # time; the local snapshot store tracks it per ingestion instead.
        return 0

    def upsert(
        self,
        tenant_id: str,
        document_id: str,
        document_version: int,
        chunks: list[m.IndexedChunk],
        parents: list[m.ParentUnit],
    ) -> None:
        self._ensure_collection(len(chunks[0].dense_vector) if chunks else 256)
        filt = {
            "must": [
                {"key": "tenant_id", "match": {"value": tenant_id}},
                {"key": "document_id", "match": {"value": document_id}},
            ]
        }
        delete = self.client.post(
            f"/collections/{self.collection}/points/delete",
            params={"wait": "true"},
            json={"filter": filt},
        )
        delete.raise_for_status()

        points = []
        for item in chunks:
            chunk = item.chunk
            points.append(
                {
                    "id": str(uuid.uuid5(uuid.NAMESPACE_URL, chunk.chunk_id)),
                    "vector": {
                        "dense": item.dense_vector,
                        "sparse": {
                            "indices": item.sparse_indices,
                            "values": item.sparse_values,
                        },
                    },
                    "payload": {
                        "chunk_id": chunk.chunk_id,
                        "parent_id": chunk.parent_id,
                        "tenant_id": chunk.tenant_id,
                        "document_id": chunk.document_id,
                        "document_version": chunk.document_version,
                        "index_gen": chunk.index_gen,
                        "modality": chunk.modality,
                        "child_text": chunk.payload_text,
                        "index_text": chunk.index_text,
                        "parent_text": item.parent.text,
                        "page_anchors": chunk.page_anchors,
                        "bboxes": [bbox.model_dump() for bbox in chunk.bboxes],
                    },
                }
            )
        if points:
            upsert = self.client.put(
                f"/collections/{self.collection}/points",
                params={"wait": "true"},
                json={"points": points},
            )
            upsert.raise_for_status()


def build_index_store(settings: Settings) -> IndexStore:
    if settings.index_backend == "qdrant":
        return QdrantIndexStore(
            settings.qdrant_url,
            settings.qdrant_collection,
            settings.request_timeout_seconds,
        )
    return FileIndexStore(settings.index_file)
