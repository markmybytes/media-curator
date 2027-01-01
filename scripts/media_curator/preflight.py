"""Read-only host preflight: resolve the runtime data root and report its setup state."""

from __future__ import annotations

import os
from collections.abc import Callable
from pathlib import Path
from typing import Any

from media_curator import config, media
from media_curator import init as init_mod
from media_curator.services import (
    NotionClient,
    NotionConfig,
    QBitClient,
    qbit_config_from_env,
)

_NO_RUNTIME_ROOT_MESSAGE = (
    "runtime_root is not set in config.json on this host. Ask the user: set up a new runtime "
    "data root, or use an existing one. Recommended default: place .media-curator/ under the "
    "library root (the media share root), e.g. <library root>/.media-curator/. Then ask "
    "for the share root path as this host mounts it. Then run: "
    "init --runtime-root <path>. Never guess the path. Point the user at the share env file "
    "and line; the user types each secret there."
)
_RUNTIME_ROOT_MISSING_MESSAGE = (
    "runtime_root={path} (from {source}) is not an existing directory on this host. "
    "Ask the user to confirm this host's mount path. Do not run init or any task until "
    "it exists."
)
_NEEDS_INIT_MESSAGE = (
    "{path} has no .media-curator/ directory. Ask the user: create a new runtime data root at "
    "this path, or use another path. Recommended default: place .media-curator/ under the "
    "library root (the media share root), e.g. <library root>/.media-curator/. Create only "
    "after the user confirms: run init --runtime-root {path}."
)
_NEEDS_CONTEXT_MESSAGE = (
    "CONTEXT.md at {context_file} is missing or still has the STATUS: template line. "
    "Ask the user about any names to add under Ignored and any notes to add under Notes; "
    "remove the STATUS: template line only after the user approves. "
    "Missing file: run init --runtime-root {path} first. Start no task before this is done."
)
_READY_MESSAGE = (
    "Host is ready. Report the observed state and suggest one next step. Write nothing "
    "before the user approves."
)
_SETUP_INCOMPLETE_SUFFIX = " Setup incomplete. Ask the user for: {items} before any task."


def _with_setup_block(message: str, missing: list[str]) -> str:
    if not missing:
        return message
    return message + _SETUP_INCOMPLETE_SUFFIX.format(items=", ".join(missing))


def _resolve_runtime_root(flag: Path | None = None) -> tuple[str | None, str | None]:
    """Resolve the runtime root: --runtime-root flag > config.json."""
    return config.runtime_root_from(flag)


def _read_share_env(runtime_root: str | None) -> tuple[str | None, bool]:
    """Return (share env text or None, unreadable); a missing file reads as empty text."""
    if runtime_root is None:
        return None, False
    path = Path(runtime_root) / ".media-curator" / ".env"
    try:
        return config.read_env_text(path) or "", False
    except OSError, UnicodeDecodeError:
        return None, True


def _resolve_env_source(name: str, share_text: str | None) -> str | None:
    """Resolve a secret key: real environment > share env."""
    if os.environ.get(name):
        return "environment"
    if share_text:
        value = config.env_value(share_text, name)
        if value:
            return "share env"
    return None


def _secret_resolver(share_text: str | None) -> Callable[[str], str | None]:
    def resolve(name: str) -> str | None:
        if os.environ.get(name):
            return os.environ[name]
        if share_text:
            value = config.env_value(share_text, name)
            if value:
                return value
        return None

    return resolve


def _context_ready(path: Path) -> bool:
    try:
        text = path.read_text(encoding="utf-8")
    except OSError, UnicodeDecodeError:
        return False
    return not any("STATUS: template" in line for line in text.splitlines())


def _ffmpeg_capability() -> dict[str, Any]:
    ok, detail = media.ffmpeg_status()
    return {"ok": True} if ok else {"ok": False, "detail": detail}


def _notion_ping(secret: Callable[[str], str | None]) -> str:
    token = secret("MC_NOTION_TOKEN")
    if not token:
        raise ValueError("MC_NOTION_TOKEN is required")
    data_source_id = secret("MC_NOTION_DATA_SOURCE_ID")
    if not data_source_id:
        raise ValueError("MC_NOTION_DATA_SOURCE_ID is required")
    NotionClient(NotionConfig(token=token)).query_data_source(data_source_id, page_size=1)
    return "data source query ok"


def _qbit_ping(secret: Callable[[str], str | None]) -> str:
    base_url = secret("MC_QBIT_URL")
    if not base_url:
        raise ValueError("MC_QBIT_URL is required")
    torrents = QBitClient(qbit_config_from_env(secret)).torrents()
    return f"{len(torrents)} torrent(s) listed"


def _capability(
    ping: Callable[[Callable[[str], str | None]], str], secret: Callable[[str], str | None]
) -> dict[str, Any]:
    """Run one live ping, reporting ok or the failure detail."""
    try:
        ping(secret)
    except Exception as exc:
        return {"ok": False, "detail": str(exc)}
    return {"ok": True}


def _capabilities(live: bool, share_text: str | None) -> dict[str, Any]:
    caps: dict[str, Any] = {"ffmpeg": _ffmpeg_capability()}
    if live:
        secret = _secret_resolver(share_text)
        caps["notion"] = _capability(_notion_ping, secret)
        caps["qbittorrent"] = _capability(_qbit_ping, secret)
    return caps


def _config_missing(
    data: dict[str, Any], share_text: str | None, share_unreadable: bool
) -> list[str]:
    missing: list[str] = []
    for name in config.REQUIRED_SECRETS:
        if _resolve_env_source(name, share_text) is None:
            item = f"{name} (real env or share env)"
            if share_unreadable:
                item += ": share env unreadable"
            missing.append(item)
    mount_value = data.get("qbit_mount")
    if not isinstance(mount_value, str) or not mount_value:
        missing.append("qbit_mount (config.json)")
    elif not Path(mount_value).expanduser().is_dir():
        missing.append(f"qbit_mount (config.json): not a directory: {mount_value}")
    qbit_root = data.get("qbit_root")
    if not isinstance(qbit_root, str) or not qbit_root:
        missing.append("qbit_root (config.json)")
    return missing


def run_preflight(*, runtime_root_flag: Path | None = None, live: bool = False) -> dict[str, Any]:
    raw_root, source = _resolve_runtime_root(runtime_root_flag)
    config_data, config_error = config.read_config()
    errors = [config_error] if config_error is not None else []
    share_text, share_unreadable = _read_share_env(raw_root)
    capabilities = _capabilities(live, share_text)
    if raw_root is None or source is None:
        return {
            "state": "no_runtime_root",
            "message": _NO_RUNTIME_ROOT_MESSAGE,
            "runtime_root": None,
            "runtime_root_source": None,
            "context": None,
            "top_level_dirs": [],
            "config": None,
            "capabilities": capabilities,
            "errors": errors,
        }
    root = Path(raw_root)
    runtime_root = config.normalize_path(raw_root)
    context_file = root / ".media-curator" / "CONTEXT.md"
    if not root.is_dir():
        missing = _config_missing(config_data, share_text, share_unreadable)
        return {
            "state": "runtime_root_missing",
            "message": _with_setup_block(
                _RUNTIME_ROOT_MISSING_MESSAGE.format(path=runtime_root, source=source), missing
            ),
            "runtime_root": runtime_root,
            "runtime_root_source": source,
            "context": None,
            "top_level_dirs": [],
            "config": {"ok": not missing, "missing": missing},
            "capabilities": capabilities,
            "errors": errors,
        }
    if not (root / ".media-curator").is_dir():
        missing = _config_missing(config_data, share_text, share_unreadable)
        return {
            "state": "needs_init",
            "message": _with_setup_block(_NEEDS_INIT_MESSAGE.format(path=runtime_root), missing),
            "runtime_root": runtime_root,
            "runtime_root_source": source,
            "context": {
                "path": config.normalize_path(context_file),
                "filled": False,
            },
            "top_level_dirs": [],
            "config": {"ok": not missing, "missing": missing},
            "capabilities": capabilities,
            "errors": errors,
        }
    top_level_dirs = init_mod._top_level_dirs(root)
    if not _context_ready(context_file):
        missing = _config_missing(config_data, share_text, share_unreadable)
        return {
            "state": "needs_context",
            "message": _with_setup_block(
                _NEEDS_CONTEXT_MESSAGE.format(
                    context_file=config.normalize_path(context_file), path=runtime_root
                ),
                missing,
            ),
            "runtime_root": runtime_root,
            "runtime_root_source": source,
            "context": {
                "path": config.normalize_path(context_file),
                "filled": False,
            },
            "top_level_dirs": top_level_dirs,
            "config": {"ok": not missing, "missing": missing},
            "capabilities": capabilities,
            "errors": errors,
        }
    missing = _config_missing(config_data, share_text, share_unreadable)
    return {
        "state": "ready",
        "message": _with_setup_block(_READY_MESSAGE, missing),
        "runtime_root": runtime_root,
        "runtime_root_source": source,
        "context": {"path": config.normalize_path(context_file), "filled": True},
        "top_level_dirs": top_level_dirs,
        "config": {"ok": not missing, "missing": missing},
        "capabilities": capabilities,
        "errors": errors,
    }
