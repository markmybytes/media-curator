"""Stdout JSON envelope shared by every CLI command."""

from __future__ import annotations

import json
from collections.abc import Sequence
from pathlib import Path
from typing import Any


def emit(value: dict[str, Any]) -> None:
    """Print one JSON payload to stdout; ``errors`` is always present."""
    payload: dict[str, Any] = {**value, "errors": list(value.get("errors") or [])}
    print(json.dumps(payload, ensure_ascii=False, indent=2))


def path_list(paths: Sequence[Path]) -> list[str]:
    """Render paths as plain strings for JSON payloads."""
    return [str(path) for path in paths]
