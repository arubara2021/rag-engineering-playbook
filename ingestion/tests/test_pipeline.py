from pathlib import Path

from fastapi.testclient import TestClient

from rag_contracts import models as m
from rag_ingest.api import create_app
from rag_ingest.chunking import chunk_document
from rag_ingest.cleaning import clean_document
from rag_ingest.config import Settings
from rag_ingest.embedding import LocalEmbedder
from rag_ingest.indexing import DocumentRegistry, FileIndexStore
from rag_ingest.intake import IntakeRejected, run_intake
from rag_ingest.parsing import parse_document
from rag_ingest.pipeline import IngestionPipeline

REPO_ROOT = Path(__file__).resolve().parents[2]
GOLDEN_DOC = REPO_ROOT / "eval" / "golden" / "documents" / "acme_service_agreement.md"


def make_settings(tmp_path: Path) -> Settings:
    return Settings(
        index_backend="file",
        index_file=tmp_path / "index.json",
        registry_file=tmp_path / "documents.json",
        ml_api_url="",
        index_gen=1,
        max_document_bytes=1_000_000,
        child_token_target=300,
        parent_token_target=1500,
    )


def make_pipeline(tmp_path: Path) -> IngestionPipeline:
    settings = make_settings(tmp_path)
    return IngestionPipeline(
        settings=settings,
        embedder=LocalEmbedder(),
        store=FileIndexStore(settings.index_file),
        registry=DocumentRegistry(settings.registry_file),
    )


def raw_doc(text: str, filename: str = "doc.md", tenant_id: str = "t_demo") -> m.RawDocument:
    return m.RawDocument(
        tenant_id=tenant_id,
        filename=filename,
        content_type="text/markdown",
        text=text,
    )


def test_intake_rejects_unsupported_format_empty_text_and_oversize():
    unsupported = run_intake(
        raw_doc("hello", filename="archive.bin"), existing_version=0, index_gen=1, max_document_bytes=1024
    )
    assert unsupported.accepted is False
    assert "unsupported" in unsupported.reason

    empty = run_intake(raw_doc("   \n"), existing_version=0, index_gen=1, max_document_bytes=1024)
    assert empty.accepted is False

    oversize = run_intake(raw_doc("x" * 2048), existing_version=0, index_gen=1, max_document_bytes=1024)
    assert oversize.accepted is False
    assert "limit" in oversize.reason


def test_parse_clean_chunk_preserves_structure_and_provenance():
    document = raw_doc(GOLDEN_DOC.read_text(encoding="utf-8"), filename="acme_service_agreement.md")
    intake = run_intake(document, existing_version=0, index_gen=1, max_document_bytes=1_000_000)
    assert intake.accepted is True
    assert intake.modality == "tabular"

    tree = parse_document(intake, document.text)
    assert len(tree.heading_tree) == 1
    assert len(tree.heading_tree[0].children) == 9
    assert len(tree.tables) == 1
    assert any(block.protected for block in tree.blocks if block.kind == "table")
    assert tree.reading_order == [block.block_id for block in tree.blocks]
    assert all(block.page == 1 for block in tree.blocks)

    cleaned = clean_document(tree)
    assert cleaned.audit.blocks_in == len(tree.blocks)
    assert cleaned.audit.blocks_out == len(tree.blocks)
    assert cleaned.audit.removed == []

    parents, chunks = chunk_document(
        cleaned.document, child_token_target=300, parent_token_target=1500, index_gen=1
    )
    assert parents and chunks
    assert all(parent.parent_id.startswith("par_") for parent in parents)
    assert all(chunk.chunk_id.startswith("chk_") for chunk in chunks)
    table_chunks = [chunk for chunk in chunks if chunk.modality == "table"]
    assert len(table_chunks) == 1
    table_chunk = table_chunks[0]
    assert "Columns: Plan, Monthly price" in table_chunk.index_text
    assert "| Enterprise | $1,999 |" in table_chunk.payload_text
    assert table_chunk.page_anchors and table_chunk.bboxes
    assert ">" in table_chunk.index_text

    _, chunks_again = chunk_document(
        cleaned.document, child_token_target=300, parent_token_target=1500, index_gen=1
    )
    assert [chunk.chunk_id for chunk in chunks] == [chunk.chunk_id for chunk in chunks_again]


def test_cleaning_removes_page_furniture_and_records_audit():
    document = raw_doc("# Policy\n\n42\n\nThe real policy text stays.")
    intake = run_intake(document, existing_version=0, index_gen=1, max_document_bytes=1000)
    tree = parse_document(intake, document.text)
    cleaned = clean_document(tree)
    assert cleaned.audit.blocks_in == 3
    assert cleaned.audit.blocks_out == 2
    assert len(cleaned.audit.removed) == 1
    removed = cleaned.audit.removed[0]
    assert removed.rule == "page_number_regex"
    assert removed.reason_code == "PAGE_FURNITURE"
    assert removed.reversible_pointer.startswith("block:")
    assert removed.offset_delta < 0


def test_pipeline_ingest_versions_bumps_index_gen_and_writes_snapshot(tmp_path: Path):
    pipeline = make_pipeline(tmp_path)
    text = GOLDEN_DOC.read_text(encoding="utf-8")
    first = pipeline.ingest(raw_doc(text, filename="acme_service_agreement.md"))
    assert first.status == "indexed"
    assert first.document_version == 1
    assert first.index_gen == 1
    assert first.chunks >= 1 and first.parents >= 1

    snapshot = FileIndexStore(tmp_path / "index.json").load()
    assert len(snapshot.chunks) == first.chunks
    assert all(item.chunk.tenant_id == "t_demo" for item in snapshot.chunks)
    assert all(item.chunk.index_gen == 1 for item in snapshot.chunks)
    assert len(snapshot.parents) == first.parents

    # Deterministic chunk ids: an identical fresh run yields the same ids.
    fresh_pipeline = make_pipeline(tmp_path / "fresh")
    fresh_pipeline.ingest(raw_doc(text, filename="acme_service_agreement.md"))
    fresh_snapshot = FileIndexStore(tmp_path / "fresh" / "index.json").load()
    assert sorted(item.chunk.chunk_id for item in snapshot.chunks) == sorted(
        item.chunk.chunk_id for item in fresh_snapshot.chunks
    )

    # Re-ingestion replaces prior chunks and advances both generations.
    second = pipeline.ingest(raw_doc(text, filename="acme_service_agreement.md"))
    assert second.document_version == 2
    assert second.index_gen == 2
    snapshot_second = FileIndexStore(tmp_path / "index.json").load()
    assert snapshot_second.index_gen == 2
    assert len(snapshot_second.chunks) == second.chunks
    assert all(item.chunk.document_version == 2 for item in snapshot_second.chunks)
    assert {item.chunk.chunk_id for item in snapshot_second.chunks}.isdisjoint(
        {item.chunk.chunk_id for item in snapshot.chunks}
    )

    with_raises = []
    for bad in (raw_doc("hello", filename="archive.bin"), raw_doc("   \n", filename="empty.md")):
        try:
            pipeline.ingest(bad)
        except IntakeRejected as error:
            with_raises.append(str(error))
    assert len(with_raises) == 2


def test_ingestion_api_roundtrip(tmp_path: Path):
    app = create_app(make_settings(tmp_path))
    client = TestClient(app)
    assert client.get("/healthz").json()["status"] == "ok"

    doc = raw_doc("# Title\n\nBody text with SLA 99.95 percent.\n", filename="note.md", tenant_id="t_api")
    response = client.post("/v1/documents", json=doc.model_dump())
    assert response.status_code == 200
    body = response.json()
    assert body["status"] == "indexed"
    assert body["tenant_id"] == "t_api"

    fetched = client.get(f"/v1/documents/{body['document_id']}", params={"tenant_id": "t_api"})
    assert fetched.status_code == 200
    assert fetched.json()["chunks"] == body["chunks"]
    other_tenant = client.get(f"/v1/documents/{body['document_id']}", params={"tenant_id": "t_other"})
    assert other_tenant.status_code == 404

    rejected = client.post("/v1/documents", json=raw_doc("hello", filename="bad.bin").model_dump())
    assert rejected.status_code == 422
    assert "rag_http_requests_total" in client.get("/metrics").text
