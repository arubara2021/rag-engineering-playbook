"""Deterministic identifiers for the walking skeleton."""

from __future__ import annotations

import hashlib
import secrets


def stable_id(prefix: str, *parts: str, length: int = 16) -> str:
    """Return a deterministic, prefixed identifier from the given parts."""
    payload = "|".join(parts).encode("utf-8")
    digest = hashlib.sha256(payload).hexdigest()
    return f"{prefix}_{digest[:length]}"


def new_id(prefix: str, length: int = 12) -> str:
    """Return a random identifier for request/trace scoped objects."""
    return f"{prefix}_{secrets.token_hex(length // 2)}"
