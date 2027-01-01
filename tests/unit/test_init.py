"""Tests for init setup and CONTEXT.md initialization."""

from __future__ import annotations

import json
from datetime import date
from pathlib import Path
from typing import Any

import pytest

import media_curator.config as config
import media_curator.init as init_mod
from media_curator.init import fill_context_file, run_init

_MC_ENV = (
    "MC_QBIT_URL",
    "MC_QBIT_API_KEY",
    "MC_QBIT_AUTH",
    "MC_QBIT_USER",
    "MC_QBIT_PASSWORD",
    "MC_QBIT_PROXY_USER",
    "MC_QBIT_PROXY_PASSWORD",
    "MC_NOTION_TOKEN",
    "MC_NOTION_DATA_SOURCE_ID",
    "MC_RUNTIME_ROOT",
    "MC_QBIT_MOUNT",
    "MC_ENV_FILE",
)


@pytest.fixture(autouse=True)
def _isolated_media_env(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    for name in _MC_ENV:
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setattr(
        config, "config_path", lambda: tmp_path / "home" / "media-curator" / "config.json"
    )
    monkeypatch.chdir(tmp_path)


def _set_env(monkeypatch: pytest.MonkeyPatch) -> None:
    for name, value in (
        ("MC_NOTION_TOKEN", "token"),
        ("MC_NOTION_DATA_SOURCE_ID", "data-source-1"),
        ("MC_QBIT_URL", "http://localhost:8080"),
    ):
        monkeypatch.setenv(name, value)


def _runtime_root(tmp_path: Path) -> Path:
    root = tmp_path / "media"
    root.mkdir()
    return root


def _checks(report: dict[str, Any]) -> dict[str, dict[str, Any]]:
    return {check["name"]: check for check in report["checks"]}


class FakeNotion:
    def __init__(self, error: Exception | None = None) -> None:
        self.error = error
        self.calls: list[dict[str, Any]] = []

    def query_data_source(
        self, data_source_id: str, *, page_size: int = 100, **kwargs: Any
    ) -> dict[str, Any]:
        if self.error is not None:
            raise self.error
        self.calls.append({"data_source_id": data_source_id, "page_size": page_size, **kwargs})
        return {"results": [], "has_more": False, "next_cursor": None}


class FakeQBit:
    def __init__(self, error: Exception | None = None) -> None:
        self.error = error
        self.calls = 0

    def torrents(self) -> list[Any]:
        self.calls += 1
        if self.error is not None:
            raise self.error
        return []


def test_creates_dirs_idempotently(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)

    first = run_init(root, ffmpeg_check=False).to_dict()
    assert first["errors"] == []
    checks = _checks(first)
    assert checks["jobs_dir"]["detail"].startswith("created")
    assert checks["staging_dir"]["detail"].startswith("created")
    assert (root / ".media-curator" / "jobs").is_dir()
    assert (root / ".media-curator" / "staging").is_dir()

    second = run_init(root, ffmpeg_check=False).to_dict()
    checks = _checks(second)
    assert checks["jobs_dir"]["detail"].startswith("already present")
    assert checks["staging_dir"]["detail"].startswith("already present")


def test_missing_runtime_root_reports_error(tmp_path: Path) -> None:
    missing = tmp_path / "absent"
    report = run_init(missing, ffmpeg_check=False)
    assert report.errors
    assert "runtime_root" in report.errors[0]
    assert str(missing) in report.errors[0]
    assert _checks(report.to_dict())["runtime_root"]["ok"] is False
    assert report.layout["top_level_dirs"] == []


def test_context_file_created_from_template_and_never_overwritten(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    target = root / ".media-curator" / "CONTEXT.md"

    first = run_init(root, ffmpeg_check=False).to_dict()
    assert _checks(first)["context_file"]["detail"].startswith("created")
    assert target.read_text(encoding="utf-8") == init_mod._CONTEXT_TEMPLATE.read_text(
        encoding="utf-8"
    )

    target.write_text("user-written entry\n", encoding="utf-8")
    second = run_init(root, ffmpeg_check=False).to_dict()
    assert _checks(second)["context_file"]["detail"].startswith("already present")
    assert target.read_text(encoding="utf-8") == "user-written entry\n"


def test_seeds_config_and_share_env_files_never_overwrite(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    config_file = tmp_path / "home" / "media-curator" / "config.json"
    share = root / ".media-curator" / ".env"

    run_init(root, ffmpeg_check=False)
    assert json.loads(config_file.read_text(encoding="utf-8")) == {
        "runtime_root": config.normalize_path(root.resolve())
    }
    share_text = share.read_text(encoding="utf-8")
    assert "MC_NOTION_TOKEN=" in share_text
    assert "MC_RUNTIME_ROOT=" not in share_text

    # A second run preserves an edited share env and seeded config verbatim.
    share.write_text("MC_NOTION_TOKEN=keep\n", encoding="utf-8")
    run_init(root, ffmpeg_check=False)
    assert share.read_text(encoding="utf-8") == "MC_NOTION_TOKEN=keep\n"
    assert json.loads(config_file.read_text(encoding="utf-8")) == {
        "runtime_root": config.normalize_path(root.resolve())
    }


def test_config_existing_mismatch_is_report_only(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    config_file = tmp_path / "home" / "media-curator" / "config.json"
    config_file.parent.mkdir(parents=True)
    original = json.dumps({"runtime_root": "/elsewhere", "custom": "keep"})
    config_file.write_text(original, encoding="utf-8")

    report = run_init(root, ffmpeg_check=False).to_dict()
    assert _checks(report)["runtime_root"]["detail"] == "differs: /elsewhere"
    assert report["errors"] == []
    assert config_file.read_text(encoding="utf-8") == original


def test_config_merge_preserves_unknown_keys_and_seeds_mounts(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    mount = tmp_path / "downloads"
    config_file = tmp_path / "home" / "media-curator" / "config.json"
    config_file.parent.mkdir(parents=True)
    config_file.write_text(json.dumps({"custom": "keep"}), encoding="utf-8")

    report = run_init(root, ffmpeg_check=False, qbit_mount=mount, qbit_root="/downloads/").to_dict()

    assert json.loads(config_file.read_text(encoding="utf-8")) == {
        "custom": "keep",
        "runtime_root": config.normalize_path(root.resolve()),
        "qbit_mount": config.normalize_path(mount.resolve()),
        "qbit_root": "/downloads",
    }
    assert _checks(report)["qbit_mount"]["ok"] is True
    assert _checks(report)["qbit_root"]["ok"] is True


def test_share_env_with_runtime_root_is_report_only(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    share = root / ".media-curator" / ".env"
    share.parent.mkdir(parents=True)
    share.write_text("MC_NOTION_TOKEN=keep\nMC_RUNTIME_ROOT=/elsewhere\n", encoding="utf-8")

    report = run_init(root, ffmpeg_check=False).to_dict()
    check = _checks(report)["env_runtime_root_in_share"]
    assert check["ok"] is False
    assert check["detail"] == "runtime_root belongs in config.json, not the share env"
    assert report["errors"] == []
    assert share.read_text(encoding="utf-8") == "MC_NOTION_TOKEN=keep\nMC_RUNTIME_ROOT=/elsewhere\n"


def test_share_env_bad_encoding_reports_without_crashing(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    share = root / ".media-curator" / ".env"
    share.parent.mkdir(parents=True)
    share.write_bytes(b"\xff\xfe\x00bad")

    report = run_init(root, ffmpeg_check=False).to_dict()
    check = _checks(report)["env_share"]
    assert check["ok"] is False
    assert "cannot read" in check["detail"]


def test_layout_and_top_level_dirs(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    for name in ("zeta", "Alpha", ".secret"):
        (root / name).mkdir()

    report = run_init(root, ffmpeg_check=False).to_dict()
    assert report["layout"]["top_level_dirs"] == ["Alpha", "zeta"]
    assert Path(report["layout"]["job_files"]) == (root / ".media-curator" / "jobs").resolve()


def test_missing_env_lists_all_names(tmp_path: Path) -> None:
    root = _runtime_root(tmp_path)
    report = run_init(root, ffmpeg_check=False).to_dict()
    for name in ("MC_NOTION_TOKEN", "MC_NOTION_DATA_SOURCE_ID", "MC_QBIT_URL"):
        assert any(name in error for error in report["errors"])
        assert _checks(report)[f"env:{name}"]["ok"] is False


def test_live_ping_success_and_failure(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    notion = FakeNotion()
    qbit = FakeQBit()
    report = run_init(
        root,
        live=True,
        notion_client=notion,  # ty: ignore[invalid-argument-type]
        qbit_client=qbit,  # ty: ignore[invalid-argument-type]
        ffmpeg_check=False,
    ).to_dict()
    checks = _checks(report)
    assert report["errors"] == []
    assert checks["notion_ping"]["ok"] is True
    assert checks["qbit_ping"]["ok"] is True
    assert notion.calls[0]["page_size"] == 1
    assert qbit.calls == 1

    failed = run_init(
        root,
        live=True,
        notion_client=FakeNotion(RuntimeError("notion unreachable")),  # ty: ignore[invalid-argument-type]
        qbit_client=FakeQBit(RuntimeError("qbit refused")),  # ty: ignore[invalid-argument-type]
        ffmpeg_check=False,
    ).to_dict()
    errors = failed["errors"]
    assert any("notion unreachable" in error for error in errors)
    assert any("qbit refused" in error for error in errors)
    assert _checks(failed)["notion_ping"]["ok"] is False
    assert _checks(failed)["qbit_ping"]["ok"] is False


def test_ffmpeg_check_exact_strings_and_skip(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _set_env(monkeypatch)
    root = _runtime_root(tmp_path)
    monkeypatch.setattr(init_mod, "probe_available", lambda: False)
    report = run_init(root).to_dict()
    assert report["errors"] == []
    check = _checks(report)["ffmpeg"]
    assert check == {"name": "ffmpeg", "ok": False, "detail": "missing (ffprobe not on PATH)"}

    skipped = run_init(root, ffmpeg_check=False).to_dict()
    assert "ffmpeg" not in _checks(skipped)


def test_context_init_dry_run_and_notes(tmp_path: Path) -> None:
    target = tmp_path / "CONTEXT.md"
    today = date.today().isoformat()

    dry = fill_context_file(target, ["NAS mount is Z:"], dry_run=True)
    assert dry["dry_run"] is True
    assert dry["written"] is False
    assert "STATUS: template" in dry["content"]
    assert f"- {today}: NAS mount is Z:" in dry["content"]
    assert not target.exists()

    filled = fill_context_file(target, ["line one"])
    assert filled["written"] is True
    text = target.read_text(encoding="utf-8")
    assert f"- {today}: line one" in text


def test_context_init_refuses_filled_file_and_appends_notes(tmp_path: Path) -> None:
    target = tmp_path / "CONTEXT.md"
    original = "# media-curator context\n\n## Notes\n\n- old note\n"
    target.write_text(original, encoding="utf-8")

    with pytest.raises(ValueError) as exc_info:
        fill_context_file(target, [])
    message = str(exc_info.value)
    assert "CONTEXT.md is filled" in message
    assert "append via dated entries instead" in message
    assert "never overwrite" in message
    assert target.read_text(encoding="utf-8") == original

    result = fill_context_file(target, ["new fact"])
    today = date.today().isoformat()
    text = target.read_text(encoding="utf-8")
    assert f"- {today}: new fact" in text
    assert text.index("- old note") < text.index("new fact")
    assert result["appended"] == [f"- {today}: new fact"]
