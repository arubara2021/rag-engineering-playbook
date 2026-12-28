"""Stage 01 — structure-preserving parsing for the walking skeleton.

The production parser routes pages across layout/OCR/VLM models (stage 01).
This adapter handles the baseline markdown/text fixture and produces the exact
same ``DocumentTree`` contract: heading tree, reading order, protected tables,
and page/bounding-box provenance for every block.
"""

from __future__ import annotations

from rag_contracts import models as m


def detect_intent(text: str) -> str:
    lowered = text.lower()
    if any(word in lowered for word in ("agreement", "clause", "liability", "termination", "party")):
        return "legal_contract"
    if any(word in lowered for word in ("revenue", "fiscal", "ebitda", "quarter", "balance sheet")):
        return "financial_report"
    if any(word in lowered for word in ("install", "configure", "procedure", "step 1")):
        return "technical_manual"
    return "general"


def table_to_markdown(headers: list[str], rows: list[list[str]]) -> str:
    lines = ["| " + " | ".join(headers) + " |"]
    lines.append("|" + "|".join(["---"] * len(headers)) + "|")
    for row in rows:
        padded = row + [""] * max(0, len(headers) - len(row))
        lines.append("| " + " | ".join(padded[: len(headers)]) + " |")
    return "\n".join(lines)


def _split_row(line: str) -> list[str]:
    inner = line.strip()
    if inner.startswith("|"):
        inner = inner[1:]
    if inner.endswith("|"):
        inner = inner[:-1]
    return [cell.strip() for cell in inner.split("|")]


def _is_separator(line: str) -> bool:
    stripped = line.strip()
    if not (stripped.startswith("|") and stripped.endswith("|")):
        return False
    return set(stripped) <= {"|", "-", ":", " ", "\t"} and "-" in stripped


def parse_document(intake: m.IntakeResult, text: str) -> m.DocumentTree:
    lines = text.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    blocks: list[m.Block] = []
    tables: list[m.TableBlock] = []
    roots: list[m.HeadingNode] = []
    stack: list[m.HeadingNode] = []
    cursor_y = 72.0
    page = 1

    def next_bbox(height: float) -> m.BBox:
        nonlocal cursor_y
        bbox = m.BBox(x0=72.0, y0=cursor_y, x1=540.0, y1=cursor_y + height)
        cursor_y += height + 10.0
        return bbox

    def add_block(kind: str, block_text: str, protected: bool = False, height: float = 18.0) -> m.Block:
        block = m.Block(
            block_id=f"b{len(blocks) + 1}",
            kind=kind,
            text=block_text,
            page=page,
            bbox=next_bbox(height),
            heading_path=[node.text for node in stack],
            protected=protected,
        )
        blocks.append(block)
        return block

    index = 0
    total = len(lines)
    while index < total:
        raw = lines[index]
        stripped = raw.strip()
        if not stripped:
            index += 1
            continue

        if stripped.startswith("#"):
            level = len(stripped) - len(stripped.lstrip("#"))
            title = stripped[level:].strip()
            if title:
                node = m.HeadingNode(id=f"h{len(blocks) + 1}", level=min(level, 6), text=title)
                while stack and stack[-1].level >= node.level:
                    stack.pop()
                if stack:
                    stack[-1].children.append(node)
                else:
                    roots.append(node)
                stack.append(node)
                add_block("heading", title, height=22.0)
            index += 1
            continue

        if stripped.startswith("|") and index + 1 < total and _is_separator(lines[index + 1]):
            headers = _split_row(stripped)
            index += 2
            rows: list[list[str]] = []
            while index < total and lines[index].strip().startswith("|"):
                rows.append(_split_row(lines[index]))
                index += 1
            height = 16.0 + 14.0 * max(1, len(rows))
            markdown = table_to_markdown(headers, rows)
            block = add_block("table", markdown, protected=True, height=height)
            tables.append(
                m.TableBlock(
                    table_id=f"t{len(tables) + 1}",
                    page=block.page,
                    bbox=block.bbox,
                    caption="",
                    headers=headers,
                    rows=rows,
                    heading_path=list(block.heading_path),
                )
            )
            continue

        if stripped.startswith("```"):
            index += 1
            code_lines: list[str] = []
            while index < total and not lines[index].strip().startswith("```"):
                code_lines.append(lines[index])
                index += 1
            index += 1
            add_block("code", "\n".join(code_lines), protected=True, height=20.0 + 14.0 * len(code_lines))
            continue

        paragraph = [stripped]
        index += 1
        while index < total:
            following = lines[index].strip()
            if not following or following.startswith("#") or following.startswith("```"):
                break
            if following.startswith("|") and index + 1 < total and _is_separator(lines[index + 1]):
                break
            paragraph.append(following)
            index += 1
        add_block("paragraph", " ".join(paragraph))

    page_modality = {page: "table_heavy" if tables else "text_native"}
    provenance = {
        "filename": intake.filename,
        "parser": "markdown-skeleton@v1",
        "detected_format": intake.detected_format,
    }
    return m.DocumentTree(
        tenant_id=intake.tenant_id,
        document_id=intake.document_id,
        document_version=intake.document_version,
        filename=intake.filename,
        intent=detect_intent(text),
        heading_tree=roots,
        blocks=blocks,
        tables=tables,
        page_modality=page_modality,
        reading_order=[block.block_id for block in blocks],
        provenance=provenance,
    )
