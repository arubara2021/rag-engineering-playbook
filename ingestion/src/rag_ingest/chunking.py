"""Stage 03 — structure-aware parent/child chunking with table dual representation."""

from __future__ import annotations

from dataclasses import dataclass

from rag_contracts import models as m
from rag_contracts.ids import stable_id
from rag_contracts.text import estimate_tokens


@dataclass(frozen=True)
class Unit:
    text: str
    index_text: str
    modality: str
    protected: bool
    page: int
    bbox: m.BBox


def table_summary(table: m.TableBlock) -> str:
    """Deterministic natural-language summary for the table index path."""
    parts = [f"Table {table.table_id}.", f"Columns: {', '.join(table.headers)}.", f"Rows: {len(table.rows)}."]
    for row in table.rows[:8]:
        cells = [f"{header}: {value}" for header, value in zip(table.headers, row, strict=False) if value]
        if cells:
            parts.append("; ".join(cells) + ".")
    return " ".join(parts)


def _sections(tree: m.DocumentTree) -> list[tuple[list[str], list[Unit]]]:
    sections: list[tuple[list[str], list[Unit]]] = []
    heading_path: list[str] = ["Document"]
    units: list[Unit] = []
    tables = iter(tree.tables)

    def flush() -> None:
        nonlocal units
        if units:
            sections.append((heading_path, units))
            units = []

    for block in tree.blocks:
        if block.kind == "heading":
            flush()
            heading_path = block.heading_path or [block.text]
            continue
        if block.kind == "table":
            table = next(tables, None)
            if table is not None:
                units.append(
                    Unit(
                        text=block.text,
                        index_text=table_summary(table),
                        modality="table",
                        protected=True,
                        page=block.page,
                        bbox=block.bbox,
                    )
                )
            else:
                units.append(
                    Unit(
                        text=block.text,
                        index_text=block.text,
                        modality="table",
                        protected=True,
                        page=block.page,
                        bbox=block.bbox,
                    )
                )
            continue
        if block.kind == "code":
            units.append(
                Unit(
                    text=block.text,
                    index_text=block.text,
                    modality="code",
                    protected=True,
                    page=block.page,
                    bbox=block.bbox,
                )
            )
            continue
        if block.text.strip():
            units.append(
                Unit(
                    text=block.text,
                    index_text=block.text,
                    modality="prose",
                    protected=False,
                    page=block.page,
                    bbox=block.bbox,
                )
            )
    flush()
    return sections


def _tokens(unit: Unit) -> int:
    return max(estimate_tokens(unit.text), estimate_tokens(unit.index_text))


def _group(units: list[Unit], budget: int) -> list[list[Unit]]:
    groups: list[list[Unit]] = []
    current: list[Unit] = []
    current_tokens = 0
    for unit in units:
        unit_tokens = _tokens(unit)
        if current and current_tokens + unit_tokens > budget:
            groups.append(current)
            current = []
            current_tokens = 0
        current.append(unit)
        current_tokens += unit_tokens
        if unit.protected and current_tokens >= budget:
            groups.append(current)
            current = []
            current_tokens = 0
    if current:
        groups.append(current)
    return groups


def chunk_document(
    tree: m.DocumentTree,
    child_token_target: int = 300,
    parent_token_target: int = 1500,
    index_gen: int = 1,
) -> tuple[list[m.ParentUnit], list[m.ChunkUnit]]:
    parents: list[m.ParentUnit] = []
    chunks: list[m.ChunkUnit] = []

    for section_index, (heading_path, units) in enumerate(_sections(tree)):
        for parent_index, parent_units in enumerate(_group(units, parent_token_target)):
            parent_id = stable_id(
                "par",
                tree.tenant_id,
                tree.document_id,
                str(tree.document_version),
                str(section_index),
                str(parent_index),
                length=16,
            )
            parent = m.ParentUnit(
                parent_id=parent_id,
                tenant_id=tree.tenant_id,
                document_id=tree.document_id,
                document_version=tree.document_version,
                index_gen=index_gen,
                heading_path=heading_path,
                text="\n\n".join(unit.text for unit in parent_units),
                page_anchors=sorted({unit.page for unit in parent_units}),
                bboxes=[unit.bbox for unit in parent_units],
                modality="mixed" if any(unit.modality == "table" for unit in parent_units) else "prose",
            )
            parents.append(parent)

            running_tokens = 0
            breadcrumb = " > ".join(heading_path)
            for child_index, child_units in enumerate(_group(parent_units, child_token_target)):
                body = "\n\n".join(unit.text for unit in child_units)
                index_body = "\n\n".join(unit.index_text for unit in child_units)
                span_tokens = max(1, estimate_tokens(index_body))
                start = running_tokens
                end = running_tokens + span_tokens
                running_tokens = end
                modalities = {unit.modality for unit in child_units}
                modality = "table" if "table" in modalities else ("code" if "code" in modalities else "prose")
                chunk_id = stable_id(
                    "chk",
                    tree.tenant_id,
                    tree.document_id,
                    str(tree.document_version),
                    parent_id,
                    str(child_index),
                    f"{start}:{end}",
                    length=20,
                )
                chunks.append(
                    m.ChunkUnit(
                        chunk_id=chunk_id,
                        parent_id=parent_id,
                        tenant_id=tree.tenant_id,
                        document_id=tree.document_id,
                        document_version=tree.document_version,
                        index_gen=index_gen,
                        modality=modality,
                        child_index=child_index,
                        token_span=m.TokenSpan(start=start, end=end),
                        index_text=f"{breadcrumb}\n\n{index_body}" if breadcrumb else index_body,
                        payload_text=body,
                        page_anchors=sorted({unit.page for unit in child_units}),
                        bboxes=[unit.bbox for unit in child_units],
                    )
                )

    return parents, chunks
