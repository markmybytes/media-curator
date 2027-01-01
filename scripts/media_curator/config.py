"""Per-host config.json, dotenv parsing and runtime-root resolution."""

from __future__ import annotations

import json
import os
import re
from collections.abc import MutableMapping
from pathlib import Path
from typing import Any

_DRIVE_PATH = re.compile(r"^[A-Za-z]:[\\/]")
REQUIRED_SECRETS = ("MC_NOTION_TOKEN", "MC_NOTION_DATA_SOURCE_ID", "MC_QBIT_URL")
_CONFIG_PATH_KEYS = ("runtime_root", "qbit_mount")
_CONFIG_TRAILING_SEPARATOR_KEYS = ("qbit_root",)


def normalize_path(value: str | Path) -> str:
    """Normalize path text: forward slashes, forward-slash UNC, no trailing separator."""
    text = str(value)
    if not text:
        return text
    if text.startswith("\\\\") or text.startswith("//"):
        body = text.lstrip("\\/").replace("\\", "/").rstrip("/")
        return f"//{body}" if body else text
    if text.startswith("\\") and ("\\" in text[1:] or "/" in text[1:]):
        body = text.replace("\\", "/").lstrip("/").rstrip("/")
        return f"//{body}" if body else text
    if _DRIVE_PATH.match(text):
        normalized = text.replace("\\", "/").rstrip("/")
        return normalized if len(normalized) > 2 else f"{normalized}/"
    if "\\" in text:
        text = text.replace("\\", "/")
    if text.rstrip("/") == "":
        return "/"
    return text.rstrip("/")


def strip_trailing_separators(value: str) -> str:
    """Strip trailing path separators without changing the path style."""
    stripped = value.rstrip("/\\")
    return stripped or value[:1]


def config_path() -> Path | None:
    """Per-host config location: ~/.config/media-curator/config.json on all platforms."""
    try:
        return Path.home() / ".config" / "media-curator" / "config.json"
    except RuntimeError:
        return None


def read_config() -> tuple[dict[str, Any], str | None]:
    """Return (config dict, error detail); a missing file is an empty config."""
    path = config_path()
    if path is None:
        return {}, "home directory could not be resolved"
    try:
        text = path.read_text(encoding="utf-8-sig")
    except FileNotFoundError:
        return {}, None
    except (OSError, UnicodeDecodeError) as exc:
        return {}, f"cannot read {path}: {exc}"
    try:
        data = json.loads(text)
    except json.JSONDecodeError as exc:
        return {}, f"cannot parse {path}: {exc}"
    if not isinstance(data, dict):
        return {}, f"cannot parse {path}: not a JSON object"
    normalized = dict(data)
    for key in _CONFIG_PATH_KEYS:
        value = normalized.get(key)
        if isinstance(value, str) and value:
            normalized[key] = normalize_path(value)
    for key in _CONFIG_TRAILING_SEPARATOR_KEYS:
        value = normalized.get(key)
        if isinstance(value, str) and value:
            normalized[key] = strip_trailing_separators(value)
    return normalized, None


def load_config() -> dict[str, Any]:
    """Read config.json; missing or invalid files read as an empty config."""
    return read_config()[0]


def runtime_root_from(flag: Path | None) -> tuple[str | None, str | None]:
    """Resolve the runtime root from the --runtime-root flag or config.json."""
    if flag is not None:
        return normalize_path(flag), "flag"
    value = load_config().get("runtime_root")
    if isinstance(value, str) and value:
        return normalize_path(value), "config"
    return None, None


def parse_env_assignment(line: str) -> tuple[str, str] | None:
    """Parse one dotenv assignment line into a key/value pair."""
    stripped = line.strip()
    if not stripped or stripped.startswith("#"):
        return None
    if stripped.startswith("export "):
        stripped = stripped[len("export ") :].strip()
    key, separator, value = stripped.partition("=")
    if not separator:
        return None
    key = key.strip()
    if not key:
        return None
    value = value.strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
        value = value[1:-1]
    return key, value


def env_value(text: str, name: str) -> str | None:
    """Return the first value assigned to ``name`` in dotenv text."""
    for line in text.splitlines():
        parsed = parse_env_assignment(line)
        if parsed is not None and parsed[0] == name:
            return parsed[1]
    return None


def read_env_text(path: Path) -> str | None:
    """Read dotenv text BOM-safe; a missing file reads as None."""
    try:
        return Path(path).read_text(encoding="utf-8-sig")
    except FileNotFoundError:
        return None


def read_env_file(path: Path) -> dict[str, str]:
    """Parse a dotenv file into a dict; a missing file reads as empty."""
    text = read_env_text(path) or ""
    values: dict[str, str] = {}
    for line in text.splitlines():
        parsed = parse_env_assignment(line)
        if parsed is not None:
            values.setdefault(parsed[0], parsed[1])
    return values


def load_share_env(
    runtime_root: str | None, environ: MutableMapping[str, str] | None = None
) -> None:
    """Load <runtime_root>/.media-curator/.env without overriding real env."""
    if not runtime_root:
        return
    root = Path(runtime_root)
    if not root.is_dir():
        return
    target = environ if environ is not None else os.environ
    for key, value in read_env_file(root / ".media-curator" / ".env").items():
        target.setdefault(key, value)
