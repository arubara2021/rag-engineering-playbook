"""End-to-end ingestion pipeline for stages 00–04."""

from __future__ import annotations

import threading
from datetime import UTC, datetime

from rag_contracts import models as m
from rag_ingest.chunking import chunk_document
from rag_ingest.cleaning import clean_document
from rag_ingest.config import Settings
from rag_ingest.embedding import Embedder
from rag_ingest.indexing import DocumentRegistry, IndexStore
from rag_ingest.intake import IntakeRejected, run_intake
from rag_ingest.parsing import parse_document


class IngestionPipeline:
    def __init__(
        self,
        settings: Settings,
        embedder: Embedder,
        store: IndexStore,
        registry: DocumentRegistry,
    ) -> None:
        self.settings = settings
        self.embedder = embedder
        self.store = store
        self.registry = registry
        self._lock = threading.Lock()

    def ingest(self, document: m.RawDocument) -> m.IngestResponse:
        with self._lock:
            existing_version = self.registry.get_version(
                document.tenant_id,
                _document_id(document),
            )
            index_gen = max(self.settings.index_gen, self.store.current_index_gen() + 1)
            intake = run_intake(
                document,
                existing_version,
                index_gen,
                self.settings.max_document_bytes,
            )
            if not intake.accepted:
                raise IntakeRejected(intake.reason)

            tree = parse_document(intake, document.text)
            cleaned = clean_document(tree)
            parents, chunks = chunk_document(
                cleaned.document,
                child_token_target=self.settings.child_token_target,
                parent_token_target=self.settings.parent_token_target,
                index_gen=index_gen,
            )
            if not chunks:
                raise IntakeRejected("document produced no indexable chunks")

            texts = [chunk.index_text for chunk in chunks]
            dense_vectors = self.embedder.embed(document.tenant_id, texts)
            sparse_vectors = self.embedder.sparse(texts)
            parents_by_id = {parent.parent_id: parent for parent in parents}

            indexed = [
                m.IndexedChunk(
                    chunk=chunk,
                    parent=parents_by_id[chunk.parent_id],
                    dense_vector=dense_vector,
                    sparse_indices=sparse_indices,
                    sparse_values=sparse_values,
                )
                for chunk, dense_vector, (sparse_indices, sparse_values) in zip(
                    chunks, dense_vectors, sparse_vectors, strict=True
                )
            ]

            self.store.upsert(
                tenant_id=document.tenant_id,
                document_id=intake.document_id,
                document_version=intake.document_version,
                chunks=indexed,
                parents=parents,
            )
            now = datetime.now(UTC).isoformat()
            self.registry.record(
                document.tenant_id,
                intake.document_id,
                {
                    "tenant_id": document.tenant_id,
                    "document_id": intake.document_id,
                    "filename": document.filename,
                    "document_version": intake.document_version,
                    "index_gen": intake.index_gen,
                    "status": "indexed",
                    "chunks": len(chunks),
                    "parents": len(parents),
                    "updated_at": now,
                },
            )
            return m.IngestResponse(
                tenant_id=document.tenant_id,
                document_id=intake.document_id,
                document_version=intake.document_version,
                index_gen=intake.index_gen,
                status="indexed",
                chunks=len(chunks),
                parents=len(parents),
                audit=cleaned.audit,
                intake=intake,
            )


def _document_id(document: m.RawDocument) -> str:
    from rag_ingest.intake import document_id_for

    return document_id_for(document.tenant_id, document.filename)
