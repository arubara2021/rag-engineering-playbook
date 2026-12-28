"""Stage 02 — selective, auditable cleaning (tier 1 deterministic rules)."""

from __future__ import annotations

import re

from rag_contracts import models as m

_PAGE_NUMBER = re.compile(r"^\s*\d{1,4}\s*$")


def clean_document(tree: m.DocumentTree) -> m.CleanedDocument:
    kept: list[m.Block] = []
    removed: list[m.RemovalRecord] = []
    offset_delta = 0

    for block in tree.blocks:
        if block.protected:
            # Protected regions (tables, code, equations) are never fragmented.
            kept.append(block)
            continue

        collapsed = " ".join(block.text.split())
        if _PAGE_NUMBER.match(collapsed):
            removed.append(
                m.RemovalRecord(
                    span_id=block.block_id,
                    page=block.page,
                    bbox=block.bbox,
                    rule="page_number_regex",
                    confidence=0.95,
                    reason_code="PAGE_FURNITURE",
                    reversible_pointer=f"block:{block.block_id}",
                    offset_delta=-len(block.text),
                )
            )
            offset_delta -= len(block.text)
            continue

        if collapsed != block.text:
            kept.append(block.model_copy(update={"text": collapsed}))
        else:
            kept.append(block)

    cleaned_tree = tree.model_copy(
        update={
            "blocks": kept,
            "reading_order": [block.block_id for block in kept],
        }
    )
    audit = m.AuditRecord(
        tenant_id=tree.tenant_id,
        document_id=tree.document_id,
        document_version=tree.document_version,
        removed=removed,
        blocks_in=len(tree.blocks),
        blocks_out=len(kept),
        quality={
            "removed": float(len(removed)),
            "offset_delta": float(offset_delta),
            "protected_blocks": float(sum(1 for block in kept if block.protected)),
        },
    )
    return m.CleanedDocument(document=cleaned_tree, audit=audit)
