"""Stage 00 — document intake, validation, and modality classification."""

from __future__ import annotations

from pathlib import Path

from rag_contracts import models as m
from rag_contracts.ids import stable_id

FORMAT_BY_EXTENSION = {
    ".md": "markdown",
    ".markdown": "markdown",
    ".txt": "text",
    ".json": "json",
    ".csv": "csv",
    ".html": "html",
    ".htm": "html",
}


FORMAT_BY_CONTENT_TYPE = {
    "text/markdown": "markdown",
    "text/x-markdown": "markdown",
    "text/plain": "text",
    "application/json": "json",
    "text/csv": "csv",
    "text/html": "html",
}


class IntakeRejected(ValueError):
    """Raised when a document fails an intake invariant."""


def classify_format(filename: str, content_type: str) -> str:
    """Resolve the document format, letting an explicit file extension win.

    A known extension is authoritative; a content type is only consulted when
    the filename carries no extension, so ``archive.bin`` with a generic
    ``text/plain`` header is still rejected as unsupported.
    """
    suffix = Path(filename).suffix.lower()
    if suffix:
        return FORMAT_BY_EXTENSION.get(suffix, "unknown")
    media_type = content_type.split(";", 1)[0].strip().lower()
    return FORMAT_BY_CONTENT_TYPE.get(media_type, "unknown")


def classify_modality(text: str) -> str:
    lines = [line.strip() for line in text.splitlines() if line.strip()]
    has_table_rows = any(line.startswith("|") and line.endswith("|") for line in lines)
    has_separator = any(
        line.startswith("|") and set(line) <= {"|", "-", ":", " "} and "-" in line
        for line in lines
    )
    if has_table_rows and has_separator:
        return "tabular"
    if "```" in text:
        return "mixed"
    return "text_native"


def document_id_for(tenant_id: str, filename: str) -> str:
    return stable_id("doc", tenant_id, filename, length=12)


def run_intake(
    document: m.RawDocument,
    existing_version: int,
    index_gen: int,
    max_document_bytes: int,
) -> m.IntakeResult:
    document_id = document_id_for(document.tenant_id, document.filename)
    detected_format = classify_format(document.filename, document.content_type)
    size_bytes = len(document.text.encode("utf-8"))

    if detected_format == "unknown":
        return m.IntakeResult(
            tenant_id=document.tenant_id,
            document_id=document_id,
            filename=document.filename,
            detected_format=detected_format,
            modality="unknown",
            encoding="utf-8",
            size_bytes=size_bytes,
            accepted=False,
            reason="unsupported file format",
            document_version=existing_version + 1,
            index_gen=index_gen,
        )
    if size_bytes > max_document_bytes:
        return m.IntakeResult(
            tenant_id=document.tenant_id,
            document_id=document_id,
            filename=document.filename,
            detected_format=detected_format,
            modality="unknown",
            encoding="utf-8",
            size_bytes=size_bytes,
            accepted=False,
            reason=f"file exceeds {max_document_bytes} byte limit",
            document_version=existing_version + 1,
            index_gen=index_gen,
        )
    if not document.text.strip():
        return m.IntakeResult(
            tenant_id=document.tenant_id,
            document_id=document_id,
            filename=document.filename,
            detected_format=detected_format,
            modality="unknown",
            encoding="utf-8",
            size_bytes=size_bytes,
            accepted=False,
            reason="document has no extractable text",
            document_version=existing_version + 1,
            index_gen=index_gen,
        )

    return m.IntakeResult(
        tenant_id=document.tenant_id,
        document_id=document_id,
        filename=document.filename,
        detected_format=detected_format,
        modality=classify_modality(document.text),
        encoding="utf-8",
        size_bytes=size_bytes,
        accepted=True,
        reason="",
        document_version=max(1, existing_version + 1),
        index_gen=index_gen,
    )
