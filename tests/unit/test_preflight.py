"""Tests for the read-only preflight report."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest

import media_curator.config as config
import media_curator.media as media
import media_curator.preflight as preflight

_ALL_ITEMS = (
    "MC_NOTION_TOKEN (real env or share env)",
    "MC_NOTION_DATA_SOURCE_ID (real env or share env)",
    "MC_QBIT_URL (real env or share env)",
    "qbit_mount (config.json)",
    "qbit_root (config.json)",
)
_ENV = (
    "MC_NOTION_TOKEN",
    "MC_NOTION_DATA_SOURCE_ID",
    "MC_QBIT_URL",
    "MC_QBIT_AUTH",
    "MC_QBIT_API_KEY",
    "MC_QBIT_USER",
    "MC_QBIT_PASSWORD",
    "MC_QBIT_PROXY_USER",
    "MC_QBIT_PROXY_PASSWORD",
    "MC_RUNTIME_ROOT",
    "MC_QBIT_MOUNT",
    "MC_ENV_FILE",
)


@pytest.fixture(autouse=True)
def _isolated(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    for name in _ENV:
        monkeypatch.delenv(name, raising=False)
    (tmp_path / "cwd").mkdir()
    monkeypatch.chdir(tmp_path / "cwd")
    monkeypatch.setattr(
        config, "config_path", lambda: tmp_path / "home" / "media-curator" / "config.json"
    )
    monkeypatch.setattr(media.shutil, "which", lambda _name: None)


def _write_config(tmp_path: Path, data: dict[str, Any]) -> Path:
    path = tmp_path / "home" / "media-curator" / "config.json"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data), encoding="utf-8")
    return path


def _ready_root(tmp_path: Path) -> Path:
    root = tmp_path / "media"
    meta = root / ".media-curator"
    meta.mkdir(parents=True)
    (meta / "CONTEXT.md").write_text("# media-curator context\n\n## Notes\n", encoding="utf-8")
    return root


def test_no_runtime_root_payload(tmp_path: Path) -> None:
    payload = preflight.run_preflight()
    assert payload["state"] == "no_runtime_root"
    assert payload["runtime_root"] is None
    assert payload["config"] is None
    assert payload["capabilities"] == {
        "ffmpeg": {"ok": False, "detail": "missing: ffprobe, ffmpeg"}
    }
    assert payload["errors"] == []
    assert "share env" in payload["message"]
    assert "--qbit-root <path> --qbit-mount <path>" in payload["message"]


def test_corrupt_config_error_surfaces(tmp_path: Path) -> None:
    path = tmp_path / "home" / "media-curator" / "config.json"
    path.parent.mkdir(parents=True)
    path.write_text("{not json", encoding="utf-8")

    payload = preflight.run_preflight()

    assert payload["state"] == "no_runtime_root"
    assert payload["errors"]
    assert "cannot parse" in payload["errors"][0]


def test_flag_overrides_config_and_missing_root(tmp_path: Path) -> None:
    missing = tmp_path / "missing"
    _write_config(tmp_path, {"runtime_root": str(missing)})
    payload = preflight.run_preflight()
    assert payload["state"] == "runtime_root_missing"
    assert payload["runtime_root_source"] == "config"
    assert payload["message"].endswith(
        " Setup incomplete. Ask the user for: " + ", ".join(_ALL_ITEMS) + " before any task."
    )

    flagged = tmp_path / "flagged"
    flagged.mkdir()
    payload = preflight.run_preflight(runtime_root_flag=flagged)
    assert payload["runtime_root_source"] == "flag"
    assert payload["runtime_root"] == config.normalize_path(flagged)


def test_needs_init_and_needs_context(tmp_path: Path) -> None:
    root = tmp_path / "media"
    root.mkdir()
    for name in ("zeta", "Alpha", ".hidden"):
        (root / name).mkdir()
    _write_config(tmp_path, {"runtime_root": str(root)})

    payload = preflight.run_preflight()
    assert payload["state"] == "needs_init"
    assert payload["config"]["ok"] is False
    assert payload["config"]["missing"] == list(_ALL_ITEMS)
    assert payload["context"] == {
        "path": config.normalize_path(root / ".media-curator" / "CONTEXT.md"),
        "filled": False,
    }

    meta = root / ".media-curator"
    meta.mkdir()
    (meta / "CONTEXT.md").write_text(
        "# context\nSTATUS: template — fill this in\n", encoding="utf-8"
    )
    payload = preflight.run_preflight()
    assert payload["state"] == "needs_context"
    assert payload["top_level_dirs"] == ["Alpha", "zeta"]
    assert payload["context"]["filled"] is False
    assert "init --runtime-root" in payload["message"]


def test_ready_payload_and_missing_items(tmp_path: Path) -> None:
    root = _ready_root(tmp_path)
    mount = tmp_path / "downloads"
    mount.mkdir()
    _write_config(
        tmp_path,
        {"runtime_root": str(root), "qbit_mount": str(mount), "qbit_root": "/downloads"},
    )
    (root / ".media-curator" / ".env").write_text(
        "MC_NOTION_TOKEN=t\nMC_NOTION_DATA_SOURCE_ID=d\nMC_QBIT_URL=http://qb:8080\n",
        encoding="utf-8",
    )

    payload = preflight.run_preflight()
    assert payload["state"] == "ready"
    assert payload["config"] == {"ok": True, "missing": []}
    assert payload["errors"] == []
    assert payload["context"]["filled"] is True
    assert payload["message"] == (
        "Host is ready. Report the observed state and suggest one next step. Write "
        "nothing before the user approves."
    )


def test_share_env_unreadable_detail(tmp_path: Path) -> None:
    root = _ready_root(tmp_path)
    (root / ".media-curator" / ".env").mkdir()
    _write_config(tmp_path, {"runtime_root": str(root)})
    payload = preflight.run_preflight()
    assert payload["config"]["missing"] == [
        "MC_NOTION_TOKEN (real env or share env): share env unreadable",
        "MC_NOTION_DATA_SOURCE_ID (real env or share env): share env unreadable",
        "MC_QBIT_URL (real env or share env): share env unreadable",
        "qbit_mount (config.json)",
        "qbit_root (config.json)",
    ]


def test_ffmpeg_capability_requires_both_binaries(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    root = tmp_path / "media"
    root.mkdir()
    _write_config(tmp_path, {"runtime_root": str(root)})
    monkeypatch.setattr(
        media.shutil,
        "which",
        lambda name: f"/usr/bin/{name}" if name == "ffprobe" else None,
    )
    payload = preflight.run_preflight()
    assert payload["capabilities"]["ffmpeg"] == {"ok": False, "detail": "missing: ffmpeg"}


def test_live_capabilities_and_failure_detail(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    root = _ready_root(tmp_path)
    mount = tmp_path / "downloads"
    mount.mkdir()
    _write_config(
        tmp_path,
        {"runtime_root": str(root), "qbit_mount": str(mount), "qbit_root": "/downloads"},
    )
    (root / ".media-curator" / ".env").write_text(
        "MC_NOTION_TOKEN=t\nMC_NOTION_DATA_SOURCE_ID=d\nMC_QBIT_URL=http://qb:8080\n",
        encoding="utf-8",
    )
    monkeypatch.setattr(preflight, "_notion_ping", lambda _secret: "ok")
    monkeypatch.setattr(preflight, "_qbit_ping", lambda _secret: "ok")
    payload = preflight.run_preflight(live=True)
    assert set(payload["capabilities"]) == {"ffmpeg", "notion", "qbittorrent"}
    assert payload["capabilities"]["notion"] == {"ok": True}

    def fail(_secret: object) -> str:
        raise ValueError("401 Unauthorized")

    monkeypatch.setattr(preflight, "_notion_ping", fail)
    payload = preflight.run_preflight(live=True)
    assert payload["capabilities"]["notion"] == {"ok": False, "detail": "401 Unauthorized"}
