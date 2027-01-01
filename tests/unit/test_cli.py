"""Focused CLI command tests covering the non-golden contract surface."""

from __future__ import annotations

import json
import os
import re
import time
from pathlib import Path
from typing import Any

import pytest

import media_curator.cli as cli
import media_curator.config as config
from media_curator.cli import main
from media_curator.services import NotionError, TorrentStatus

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
)


@pytest.fixture(autouse=True)
def _isolated_env(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    for name in _MC_ENV:
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setattr(
        config, "config_path", lambda: tmp_path / "home" / "media-curator" / "config.json"
    )


def _raw_job(path: Path, **fields: Any) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(fields), encoding="utf-8")
    return path


def _job_file(tmp_path: Path, *, stage: str = "download", **fields: Any) -> Path:
    data: dict[str, Any] = {
        "job_id": "job-1",
        "stage": stage,
        "runtime_root": str(tmp_path / "job"),
        "staging_root": str(tmp_path / "staging"),
        "library_root": str(tmp_path / "library"),
        "notion_page_id": "page-1",
        "qbit_hash": "abc123",
    }
    data.update(fields)
    return _raw_job(tmp_path / "job.json", **data)


def _state(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def _mapping(tmp_path: Path, files: list[str] | None = None) -> Path:
    names = files or ["Show - 01.mkv"]
    mapping = tmp_path / "episode-map.json"
    mapping.write_text(
        json.dumps(
            {
                "series": {"title": "Show", "year": 2026, "tmdb_id": 123},
                "episodes": [
                    {"file": name, "season": 1, "episode": index, "title": f"Episode {index}"}
                    for index, name in enumerate(names, start=1)
                ],
            }
        ),
        encoding="utf-8",
    )
    return mapping


# --- usage / argparse -------------------------------------------------------


_LEAF_COMMANDS = (
    ["preflight"],
    ["status"],
    ["init"],
    ["inventory"],
    ["diff"],
    ["probe"],
    ["qbittorrent", "list"],
    ["qbittorrent", "export"],
    ["qbittorrent", "files"],
    ["notion", "list"],
    ["notion", "set-status"],
    ["notion", "row-create"],
    ["task", "note"],
    ["task", "prune"],
    ["task", "sync"],
    ["task", "stage"],
    ["task", "bind"],
    ["task", "nfo"],
    ["task", "split"],
    ["task", "organize", "series"],
    ["task", "organize", "movie"],
    ["task", "subtitles", "series"],
    ["task", "subtitles", "movie"],
    ["task", "subtitles", "resolve"],
    ["task", "verify", "series"],
    ["task", "verify", "movie"],
    ["task", "deploy", "new"],
    ["task", "deploy", "replace"],
    ["task", "deploy", "merge"],
    ["task", "deploy", "finalize"],
)
_GROUPS = (
    ["qbittorrent"],
    ["notion"],
    ["task"],
    ["task", "organize"],
    ["task", "subtitles"],
    ["task", "verify"],
    ["task", "deploy"],
)


@pytest.mark.parametrize("prefix", [*_LEAF_COMMANDS, *_GROUPS])
def test_help_exits_zero_for_every_command(
    prefix: list[str], capsys: pytest.CaptureFixture[str]
) -> None:
    with pytest.raises(SystemExit) as exc_info:
        main([*prefix, "--help"])
    assert exc_info.value.code == 0
    assert capsys.readouterr().out


def test_version_flag_exits_zero(capsys: pytest.CaptureFixture[str]) -> None:
    with pytest.raises(SystemExit) as exc_info:
        main(["--version"])
    assert exc_info.value.code == 0
    assert "0.2.0" in capsys.readouterr().out


def test_bad_flag_and_bad_command_exit_two(capsys: pytest.CaptureFixture[str]) -> None:
    with pytest.raises(SystemExit) as exc_info:
        main(["status", "--nope"])
    assert exc_info.value.code == 2
    assert capsys.readouterr().err

    with pytest.raises(SystemExit) as exc_info:
        main(["frobnicate"])
    assert exc_info.value.code == 2

    with pytest.raises(SystemExit) as exc_info:
        main(["qbittorrent", "files"])
    assert exc_info.value.code == 2

    with pytest.raises(SystemExit) as exc_info:
        main(["notion", "set-status", "page-1", "Done"])
    assert exc_info.value.code == 2
    assert "invalid choice" in capsys.readouterr().err


# --- notion / qbittorrent ---------------------------------------------------


class RecordingNotion:
    def __init__(self) -> None:
        self.writes: list[tuple[str, dict[str, Any]]] = []

    def update_page_properties(self, page_id: str, properties: dict[str, Any]) -> dict[str, Any]:
        self.writes.append((page_id, properties))
        return {"id": page_id}


def test_notion_set_status_writes_and_dry_run(
    capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    fake = RecordingNotion()
    monkeypatch.setattr(cli, "notion_client", lambda: fake)
    assert main(["notion", "set-status", "page-1", "Blocked"]) == 0
    assert fake.writes == [("page-1", {"Status": {"select": {"name": "Blocked"}}})]
    assert json.loads(capsys.readouterr().out)["status"] == "Blocked"

    monkeypatch.setattr(cli, "notion_client", lambda: pytest.fail("client requested"))
    assert main(["notion", "set-status", "page-1", "Organizing", "--dry-run"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["dry_run"] is True
    assert payload["planned"] == {"properties": {"Status": {"select": {"name": "Organizing"}}}}


def test_notion_row_create_dry_run_and_real(
    capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(cli, "notion_client", lambda: pytest.fail("client requested"))
    assert (
        main(
            [
                "notion",
                "row-create",
                "--title",
                "Frieren",
                "--destination",
                "劇集",
                "--season",
                "1",
                "--year",
                "2023",
                "--tmdb-id",
                "4242",
                "--dry-run",
            ]
        )
        == 0
    )
    properties = json.loads(capsys.readouterr().out)["planned"]["properties"]
    assert properties == {
        "Name": {"title": [{"text": {"content": "Frieren"}}]},
        "Destination": {"select": {"name": "劇集"}},
        "Status": {"select": {"name": "Todo"}},
        "Season": {"number": 1},
        "Release Year": {"number": 2023},
        "TMDB ID": {"number": 4242},
    }

    calls: dict[str, Any] = {}

    class FakeClient:
        def create_page(self, data_source_id: str, properties: dict[str, Any]) -> dict[str, Any]:
            calls.update({"data_source_id": data_source_id, "properties": properties})
            return {"id": "page-9", "url": "https://notion.so/page-9"}

    monkeypatch.setenv("MC_NOTION_TOKEN", "token")
    monkeypatch.setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
    monkeypatch.setattr(cli, "notion_client", lambda: FakeClient())

    assert main(["notion", "row-create", "--title", "Film", "--destination", "電影"]) == 0
    assert json.loads(capsys.readouterr().out) == {
        "page_id": "page-9",
        "url": "https://notion.so/page-9",
        "errors": [],
    }
    assert calls["data_source_id"] == "data-source-1"
    assert calls["properties"]["Status"] == {"select": {"name": "Todo"}}


def test_notion_row_create_real_run_requires_token(
    capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
    assert main(["notion", "row-create", "--title", "Film", "--destination", "電影"]) == 1
    assert "MC_NOTION_TOKEN" in json.loads(capsys.readouterr().out)["errors"][0]


def test_qbittorrent_files_and_export(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    files = [
        {"index": 0, "path": "a.mkv", "size": 10, "priority": 1},
        {"index": 1, "path": "b.txt", "size": 2, "priority": 0},
    ]

    class FakeClient:
        def torrent_files(self, torrent_hash: str) -> list[dict[str, Any]]:
            assert torrent_hash == "abc123"
            return files

        def export_torrent(self, torrent_hash: str, output: Path) -> None:
            output.write_bytes(f"torrent:{torrent_hash}".encode())

    monkeypatch.setenv("MC_QBIT_URL", "http://localhost:8080")
    monkeypatch.setattr(cli, "qbit_client", lambda: FakeClient())

    assert main(["qbittorrent", "files", "abc123"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["files"] == files
    assert payload["summary"] == {"selected": 1, "total": 2}

    destination = tmp_path / "release.torrent"
    archive_dir = tmp_path / "runtime" / ".media-curator" / "torrents"
    torrent_hash = "0123456789abcdef"
    assert (
        main(
            [
                "qbittorrent",
                "export",
                torrent_hash,
                str(destination),
                "--archive-dir",
                str(archive_dir),
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    archived = archive_dir / "0123456789ab.torrent"
    assert payload["exported"] == str(destination)
    assert payload["archived"] == str(archived)
    assert archived.read_bytes() == destination.read_bytes()

    monkeypatch.setattr(cli, "qbit_client", lambda: pytest.fail("client requested"))
    assert main(["qbittorrent", "export", "abc", str(tmp_path / "x.torrent"), "--dry-run"]) == 0
    assert json.loads(capsys.readouterr().out)["planned"] == {
        "exported": str(tmp_path / "x.torrent")
    }


def test_qbittorrent_files_requires_url(capsys: pytest.CaptureFixture[str]) -> None:
    assert main(["qbittorrent", "files", "abc123"]) == 1
    assert "MC_QBIT_URL" in json.loads(capsys.readouterr().out)["errors"][0]


def test_qbittorrent_list_counts_limit_and_complete(
    capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    torrents = [
        TorrentStatus(
            hash="abc",
            name="Done",
            state="uploading",
            progress=1.0,
            completion_on=1,
            content_path="/downloads/Done",
            size=10,
        ),
        TorrentStatus(
            hash="def",
            name="Busy",
            state="downloading",
            progress=0.5,
            completion_on=0,
            content_path="/downloads/Busy",
            size=20,
        ),
    ]

    class FakeQBit:
        def torrents(self, hashes: list[str] | None = None) -> list[TorrentStatus]:
            del hashes
            return list(torrents)

    monkeypatch.setattr(cli, "qbit_client", lambda: FakeQBit())
    assert main(["qbittorrent", "list", "--limit", "1"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["counts"] == {"torrents": 2, "complete": 1}
    assert payload["limited"] is True
    assert [row["hash"] for row in payload["torrents"]] == ["abc"]

    assert main(["qbittorrent", "list", "--complete", "--limit", "1"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["counts"] == {"torrents": 2, "complete": 1}
    assert payload["limited"] is False
    assert [row["hash"] for row in payload["torrents"]] == ["abc"]

    assert main(["qbittorrent", "list"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["limited"] is False
    assert len(payload["torrents"]) == 2


def test_status_limit_counts_and_job_summaries(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    root = tmp_path / "root"
    jobs = root / ".media-curator" / "jobs"
    base = {
        "stage": "organize",
        "runtime_root": str(root),
        "staging_root": str(root / "staging"),
        "library_root": str(root / "library"),
        "notion_page_id": "page-1",
        "qbit_hash": "abc123",
        "qbit_name": "Release",
        "verify_status": "passed",
        "history": [{"task": "organize", "detail": "ok", "outcome": "ok", "ts": "ts"}],
    }
    one = _raw_job(jobs / "one.json", job_id="one", **base)
    _raw_job(jobs / "two.json", job_id="two", **base)
    _raw_job(jobs / "done.json", job_id="done", **{**base, "stage": "done"})
    stale = _raw_job(jobs / "stale.json", job_id="stale", **{**base, "stage": "done"})
    old = time.time() - 31 * 86400
    os.utime(stale, (old, old))

    base_args = ["status", "--source", "job", "--runtime-root", str(root)]
    assert main([*base_args, "--limit", "1"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert set(payload) == {"count", "jobs", "mismatches", "warnings", "errors"}
    assert payload["count"] == {
        "notion": {},
        "torrent": {"complete": 0, "incomplete": 0},
        "jobs": {"organize": 2, "done": 2},
        "unmatched": {"notion": 0, "torrent": 0},
        "prunable": 1,
    }
    assert payload["jobs"] == [
        {
            "id": "one",
            "stage": "organize",
            "verify_status": "passed",
            "torrent": "abc123",
            "title": "Release",
            "notion_page": "page-1",
        }
    ]

    assert main(base_args) == 0
    payload = json.loads(capsys.readouterr().out)
    assert [item["id"] for item in payload["jobs"]] == ["one", "two"]
    assert "history" not in payload["jobs"][0]

    assert main(["status", "--source", "job", "--job", str(one)]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["count"]["jobs"] == {"organize": 1}
    assert payload["jobs"][0]["notion_page_id"] == "page-1"
    assert payload["jobs"][0]["history"][0]["task"] == "organize"


def test_status_count_histograms_from_sources(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    root = tmp_path / "root"
    jobs = root / ".media-curator" / "jobs"
    _raw_job(
        jobs / "one.json",
        job_id="one",
        stage="organize",
        runtime_root=str(root),
        staging_root=str(root / "staging"),
        library_root=str(root / "library"),
        notion_page_id="page-1",
        qbit_hash="abc123",
    )
    pages = [_page("page-1", "Downloading"), _page("page-2", "Done"), _page("page-3", "Done")]
    monkeypatch.setenv("MC_NOTION_TOKEN", "token")
    monkeypatch.setenv("MC_NOTION_DATA_SOURCE_ID", "data-source-1")
    monkeypatch.setattr(cli, "notion_client", lambda: SyncNotion(pages))
    monkeypatch.setattr(
        cli,
        "qbit_client",
        lambda: SyncQBit([_torrent("abc123", complete=True), _torrent("def456", complete=False)]),
    )

    assert main(["status", "--runtime-root", str(root)]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["count"]["notion"] == {"Downloading": 1, "Done": 2}
    assert payload["count"]["torrent"] == {"complete": 1, "incomplete": 1}
    assert payload["count"]["unmatched"] == {"notion": 2, "torrent": 1}


# --- inventory / diff -------------------------------------------------------


def test_inventory_edges(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    nested = tmp_path / "sub"
    nested.mkdir()
    (nested / "ep.mkv").write_bytes(b"v")
    (tmp_path / "note.txt").write_bytes(b"n")
    (tmp_path / "poster.jpg").write_bytes(b"p")

    assert main(["inventory", str(tmp_path)]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["root"] == str(tmp_path.resolve())
    roles = {item["path"]: item["role"] for item in payload["files"]}
    assert roles == {"sub/ep.mkv": "video", "note.txt": "unknown", "poster.jpg": "unknown"}

    missing = tmp_path / "absent"
    assert main(["inventory", str(missing)]) == 1
    assert str(missing) in json.loads(capsys.readouterr().out)["errors"][0]


def test_diff_cli_and_missing_root(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    a_root = tmp_path / "a"
    b_root = tmp_path / "b"
    a_root.mkdir()
    b_root.mkdir()
    (a_root / "ep.mkv").write_bytes(b"123")
    (b_root / "ep.mkv").write_bytes(b"123456")
    (b_root / "only.mkv").write_bytes(b"x")

    assert main(["diff", str(a_root), str(b_root)]) == 0
    payload = json.loads(capsys.readouterr().out)
    statuses = {entry["path"]: entry["status"] for entry in payload["files"]}
    assert statuses == {"ep.mkv": "diff", "only.mkv": "only_b"}
    assert payload["verdict"] == "subset"

    assert main(["diff", str(tmp_path / "absent"), str(tmp_path)]) == 1
    assert json.loads(capsys.readouterr().out)["errors"]


# --- preflight / init -------------------------------------------------------


def test_preflight_corrupt_config_exits_one(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    config_file = tmp_path / "home" / "media-curator" / "config.json"
    config_file.parent.mkdir(parents=True)
    config_file.write_text("{oops", encoding="utf-8")
    monkeypatch.setattr("media_curator.media.shutil.which", lambda _name: None)

    assert main(["preflight"]) == 1
    payload = json.loads(capsys.readouterr().out)
    assert payload["state"] == "no_runtime_root"
    assert payload["errors"] and "cannot parse" in payload["errors"][0]


# --- task nfo / organize / verify -------------------------------------------


class PruneNotion:
    def __init__(self, statuses: dict[str, Any]) -> None:
        self.statuses = statuses

    def get_page(self, page_id: str) -> dict[str, Any]:
        value = self.statuses[page_id]
        if isinstance(value, Exception):
            raise value
        return {"id": page_id, "properties": {"Status": {"select": {"name": value}}}}


def _stale_job(root: Path, job_id: str, **fields: Any) -> Path:
    path = _raw_job(
        root / ".media-curator" / "jobs" / f"{job_id}.json",
        job_id=job_id,
        runtime_root=str(root),
        staging_root=str(root / "staging"),
        library_root=str(root / "library"),
        notion_page_id=f"page-{job_id}",
        qbit_hash=f"hash-{job_id}",
        **fields,
    )
    old = time.time() - 31 * 86400
    os.utime(path, (old, old))
    return path


def test_task_prune_dry_run_and_delete(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    root = tmp_path / "root"
    done = {"stage": "done", "verify_status": "passed"}
    stale_done = _stale_job(root, "stale-done", **done)
    not_done_row = _stale_job(root, "not-done-row", **done)
    notion_error = _stale_job(root, "notion-error", **done)
    fresh = _raw_job(
        root / ".media-curator" / "jobs" / "fresh.json",
        job_id="fresh",
        runtime_root=str(root),
        staging_root=str(root / "staging"),
        library_root=str(root / "library"),
        notion_page_id="page-fresh",
        qbit_hash="hash-fresh",
        **done,
    )
    unverified = _stale_job(root, "unverified", stage="done", verify_status=None)
    active = _stale_job(root, "active", stage="organize", verify_status="passed")
    statuses = {
        "page-stale-done": "Done",
        "page-not-done-row": "Downloading",
        "page-notion-error": NotionError("denied"),
        "page-fresh": "Done",
        "page-unverified": "Done",
        "page-active": "Done",
    }
    monkeypatch.setattr(cli, "notion_client", lambda: PruneNotion(statuses))
    args = ["task", "prune", "--runtime-root", str(root)]

    assert main([*args, "--dry-run"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["dry_run"] is True
    assert payload["candidates"] == [{"id": "stale-done", "path": str(stale_done)}]
    assert {item["id"] for item in payload["kept"]} == {"not-done-row", "notion-error"}
    reasons = {item["id"]: item["reason"] for item in payload["kept"]}
    assert "Downloading" in reasons["not-done-row"]
    assert "denied" in reasons["notion-error"]
    assert stale_done.exists()

    assert main(args) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["pruned"] == [{"id": "stale-done", "path": str(stale_done)}]
    assert payload["errors"] == []
    assert {item["id"] for item in payload["kept"]} == {"not-done-row", "notion-error"}
    assert not stale_done.exists()
    for path in (not_done_row, notion_error, fresh, unverified, active):
        assert path.exists()

    monkeypatch.setattr(
        cli, "notion_client", lambda: (_ for _ in ()).throw(ValueError("MC_NOTION_TOKEN"))
    )
    assert main([*args, "--dry-run"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["candidates"] == []
    assert {item["id"] for item in payload["kept"]} == {"not-done-row", "notion-error"}


def test_task_note_append_dry_run_and_unknown_job(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    root = tmp_path / "root"
    job_path = _raw_job(
        root / ".media-curator" / "jobs" / "job-1.json",
        job_id="job-1",
        stage="download",
        runtime_root=str(root),
        staging_root=str(root / "staging"),
        library_root=str(root / "library"),
        notion_page_id="page-1",
        qbit_hash="abc123",
    )
    args = ["task", "note", "--job", "job-1", "--runtime-root", str(root)]

    assert main([*args, "--dry-run", "wait", "for", "user"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["dry_run"] is True
    assert re.fullmatch(r"\[\d{4}-\d{2}-\d{2}\] wait for user", payload["planned"]["note"])
    assert "notes" not in _state(job_path)

    assert main([*args, "wait", "for", "user"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["errors"] == []
    assert payload["notes"] == [payload["appended"]]
    assert payload["appended"].endswith("] wait for user")
    assert _state(job_path)["notes"] == [payload["appended"]]

    assert main([*args, "second"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert len(payload["notes"]) == 2
    assert _state(job_path)["notes"] == payload["notes"]

    assert main(["task", "note", "--job", "absent", "--runtime-root", str(root), "x"]) == 1
    assert "Unknown job" in json.loads(capsys.readouterr().out)["errors"][0]


def test_task_nfo_stale_verify_dry_run_and_apply(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    video = tmp_path / "Show - 01.mkv"
    video.write_bytes(b"video")
    mapping = _mapping(tmp_path)
    plan_job = _job_file(tmp_path, stage="verify", verify_status="passed")

    assert (
        main(
            [
                "task",
                "nfo",
                str(tmp_path),
                "--mapping",
                str(mapping),
                "--job",
                str(plan_job),
                "--dry-run",
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["planned"] == {"clear_verify_status": True}
    assert "NFO rewritten — re-verify required before deploy" in payload["messages"]
    assert _state(plan_job)["verify_status"] == "passed"
    assert not video.with_suffix(".nfo").exists()

    assert (
        main(["task", "nfo", str(tmp_path), "--mapping", str(mapping), "--job", str(plan_job)]) == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert "NFO rewritten — re-verify required before deploy" in payload["messages"]
    state = _state(plan_job)
    assert state["verify_status"] is None
    assert state["nfo_status"] == "complete"
    assert video.with_suffix(".nfo").is_file()

    assert (
        main(["task", "nfo", str(tmp_path), "--mapping", str(mapping), "--job", str(plan_job)]) == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["skipped"]
    assert "messages" not in payload


def test_task_organize_series_apply_updates_job(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(
        "media_curator.organize.subtitle_track_state",
        lambda _p: __import__("media_curator.media", fromlist=["SubtitleState"]).SubtitleState(
            "uninferable", "no tag evidence"
        ),
    )
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    library = tmp_path / "library"
    mapping = _mapping(tmp_path)
    job_path = _job_file(tmp_path)

    assert (
        main(
            [
                "task",
                "organize",
                "series",
                str(staging),
                str(library),
                "--mapping",
                str(mapping),
                "--job",
                str(job_path),
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["errors"] == []
    series_dir = library / "Show"
    assert (series_dir / "Season 01" / "Show - 01.mkv").is_file()
    assert (series_dir / "Season 01" / "Show - 01.nfo").is_file()
    state = _state(job_path)
    assert state["stage"] == "organize"
    assert state["media_type"] == "tvshows"
    assert state["candidate_root"] == str(series_dir)
    assert state["organize_output_root"] == str(library.resolve())
    assert state["verify_status"] is None
    assert state["history"][-1]["task"] == "organize"


def test_verify_movie_success_and_failure(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    movie = tmp_path / "Movie (2026)"
    movie.mkdir()
    (movie / "Movie.mkv").touch()
    extra = movie / "EXTRA"
    extra.mkdir()
    (extra / "trailer.mkv").touch()
    job_path = _job_file(tmp_path, stage="organize")

    assert (
        main(
            [
                "task",
                "verify",
                "movie",
                str(tmp_path),
                "--folder-name",
                "Movie (2026)",
                "--job",
                str(job_path),
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["checked"] == [str(movie / "Movie.mkv")]
    assert payload["errors"] == []
    state = _state(job_path)
    assert state["stage"] == "verify"
    assert state["verify_status"] == "passed"

    failed_job = _job_file(tmp_path / "failed", stage="organize")
    assert (
        main(
            [
                "task",
                "verify",
                "movie",
                str(tmp_path),
                "--folder-name",
                "Absent (2026)",
                "--job",
                str(failed_job),
            ]
        )
        == 1
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["errors"] == [f"Missing movie folder: {(tmp_path / 'Absent (2026)').resolve()}"]
    assert _state(failed_job)["stage"] == "organize"


# --- task sync --------------------------------------------------------------


class SyncNotion:
    def __init__(
        self, pages: list[dict[str, Any]], *, torrent_name: str = "", fail: bool = False
    ) -> None:
        self.pages = pages
        self.torrent_name = torrent_name
        self.fail = fail
        self.updates: list[dict[str, Any]] = []
        self.data_source_ids: list[str] = []

    def query_data_source(self, data_source_id: str, **kwargs: Any) -> dict[str, Any]:
        self.data_source_ids.append(data_source_id)
        return {"results": self.pages, "has_more": False}

    def get_page(self, page_id: str) -> dict[str, Any]:
        items = [{"plain_text": self.torrent_name}] if self.torrent_name else []
        return {"id": page_id, "properties": {"Torrent Name": {"rich_text": items}}}

    def update_page_properties(self, page_id: str, properties: dict[str, Any]) -> dict[str, Any]:
        if "Status" in properties and self.fail:
            raise NotionError(f"denied {page_id}")
        self.updates.append({"page_id": page_id, "properties": properties})
        return {"id": page_id}


class SyncQBit:
    def __init__(self, statuses: list[Any]) -> None:
        self._statuses = statuses

    def torrents(self, hashes: list[str] | None = None) -> list[Any]:
        del hashes
        return list(self._statuses)


def _page(page_id: str, status: str) -> dict[str, Any]:
    return {
        "id": page_id,
        "properties": {
            "Name": {"title": [{"plain_text": "Show"}]},
            "Status": {"select": {"name": status}},
        },
    }


def _torrent(status_hash: str, *, complete: bool) -> Any:
    from media_curator.services import TorrentStatus

    return TorrentStatus(
        hash=status_hash,
        name="Release",
        state="uploading" if complete else "downloading",
        progress=1.0 if complete else 0.2,
        completion_on=1 if complete else 0,
        content_path="/downloads/Release",
        size=10,
    )


def test_task_sync_rejects_missing_env(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    assert main(["task", "sync", "--runtime-root", str(tmp_path)]) == 1
    errors = json.loads(capsys.readouterr().out)["errors"]
    for name in config.REQUIRED_SECRETS:
        assert any(name in error for error in errors)


def _sync_root(tmp_path: Path) -> Path:
    root = tmp_path / "root"
    (root / ".media-curator" / "jobs").mkdir(parents=True)
    return root


def _job_fields(root: Path, job_id: str, **extra: Any) -> dict[str, Any]:
    return {
        "job_id": job_id,
        "stage": "download",
        "runtime_root": str(root),
        "staging_root": str(root / "staging"),
        "library_root": str(root / "library"),
        "notion_page_id": "page-1",
        "qbit_hash": "abc123",
        **extra,
    }


def test_task_sync_apply_writes_and_reopens_done_row(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    for name, value in (
        ("MC_NOTION_TOKEN", "token"),
        ("MC_NOTION_DATA_SOURCE_ID", "data-source-1"),
        ("MC_QBIT_URL", "http://localhost:8080"),
    ):
        monkeypatch.setenv(name, value)
    root = _sync_root(tmp_path)
    jobs = root / ".media-curator" / "jobs"
    _raw_job(
        jobs / "old.json",
        **_job_fields(root, "old", stage="done", qbit_hash="oldhash000000", verify_status="passed"),
    )
    new = _raw_job(
        jobs / "new.json",
        **_job_fields(root, "new", qbit_hash="newhashabcdef123456", qbit_name="Release Two"),
    )
    notion = SyncNotion([_page("page-1", "Done")])
    qbit = SyncQBit([_torrent("newhashabcdef123456", complete=False)])
    monkeypatch.setattr(cli, "notion_client", lambda: notion)
    monkeypatch.setattr(cli, "qbit_client", lambda: qbit)

    assert main(["task", "sync", "--runtime-root", str(root)]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["applied"] == [
        {"job_id": "new", "notion_page_id": "page-1", "from": "Done", "to": "Downloading"}
    ]
    assert notion.updates[0] == {
        "page_id": "page-1",
        "properties": {"Status": {"select": {"name": "Downloading"}}},
    }
    assert notion.updates[1] == {
        "page_id": "page-1",
        "properties": {"Torrent Name": {"rich_text": [{"text": {"content": "Release Two"}}]}},
    }
    reopened = _state(new)
    assert reopened["history"][-1]["task"] == "row_reopened"
    assert "newhashabcde" in reopened["history"][-1]["detail"]
    assert reopened["last_host"]


def test_task_sync_failed_update_reports_error(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    for name, value in (
        ("MC_NOTION_TOKEN", "token"),
        ("MC_NOTION_DATA_SOURCE_ID", "data-source-1"),
        ("MC_QBIT_URL", "http://localhost:8080"),
    ):
        monkeypatch.setenv(name, value)
    root = _sync_root(tmp_path)
    _raw_job(root / ".media-curator" / "jobs" / "job-1.json", **_job_fields(root, "job-1"))
    notion = SyncNotion([_page("page-1", "Downloading")], fail=True)
    qbit = SyncQBit([_torrent("abc123", complete=True)])
    monkeypatch.setattr(cli, "notion_client", lambda: notion)
    monkeypatch.setattr(cli, "qbit_client", lambda: qbit)

    assert main(["task", "sync", "--runtime-root", str(root)]) == 1
    payload = json.loads(capsys.readouterr().out)
    assert "denied page-1" in payload["errors"][0]


# --- deploy merge / finalize ------------------------------------------------


def _merge_tree(tmp_path: Path) -> tuple[Path, Path]:
    candidate = tmp_path / "candidate"
    source = candidate / "Season 01"
    source.mkdir(parents=True)
    (source / "Show - 02.mkv").write_bytes(b"new")
    target = tmp_path / "show"
    destination = target / "Season 01"
    destination.mkdir(parents=True)
    (destination / "Show - 01.mkv").write_bytes(b"old")
    return candidate, target


def test_deploy_merge_apply_and_dry_run(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    candidate, target = _merge_tree(tmp_path)
    job_path = _job_file(tmp_path, stage="verify", verify_status="passed")
    base = [
        "task",
        "deploy",
        "merge",
        "--candidate-root",
        str(candidate),
        "--target-root",
        str(target),
        "--season",
        "1",
        "--job",
        str(job_path),
    ]

    assert main([*base, "--dry-run"]) == 0
    dry = json.loads(capsys.readouterr().out)
    assert dry["counts"] == {"move": 1, "skip_same_size": 0, "collision": 0}
    assert dry["collision_paths"] == []
    assert "no backup; nothing deleted or overwritten" in dry["notes"]
    assert (candidate / "Season 01" / "Show - 02.mkv").is_file()
    assert not (target / "Season 01" / "Show - 02.mkv").exists()
    assert _state(job_path)["stage"] == "verify"

    assert main(base) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["counts"] == {"move": 1, "skip_same_size": 0, "collision": 0}
    assert (target / "Season 01" / "Show - 02.mkv").is_file()
    state = _state(job_path)
    assert state["stage"] == "done"
    assert state["target_root"] == str(target)
    assert state["history"][-1]["task"] == "deploy_merge"

    assert main(base) == 0
    capsys.readouterr()
    assert _state(job_path)["history"][-1]["task"] == "deploy_merge"


def _promoted_roots(tmp_path: Path) -> tuple[Path, Path]:
    candidate = tmp_path / "candidate"
    destination = tmp_path / "destination"
    destination.mkdir(parents=True, exist_ok=True)
    backup = destination.with_name("destination.backup-20261221-000000")
    backup.mkdir()
    return candidate, destination


def _finalize_argv(job: Path, candidate: Path, destination: Path, *extra: str) -> list[str]:
    return [
        "task",
        "deploy",
        "finalize",
        "--job",
        str(job),
        "--candidate-root",
        str(candidate),
        "--destination-root",
        str(destination),
        *extra,
    ]


def test_deploy_finalize_all_states(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    candidate, destination = _promoted_roots(tmp_path)
    job_path = _job_file(tmp_path, stage="verify", verify_status="passed")

    assert main(_finalize_argv(job_path, candidate, destination, "--dry-run")) == 0
    dry = json.loads(capsys.readouterr().out)
    assert dry["state"] == "promoted"
    assert dry["dry_run"] is True
    assert dry["planned"] == {"stage": "done"}
    assert _state(job_path)["stage"] == "verify"

    assert main(_finalize_argv(job_path, candidate, destination)) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["state"] == "promoted"
    assert payload["gate_passed"] is True
    assert payload["stage"] == "done"
    state = _state(job_path)
    assert state["stage"] == "done"
    assert state["history"][-1]["task"] == "deploy_finalize"
    assert state["last_host"]

    # promoted_pure_add
    pure = tmp_path / "pure"
    destination = pure / "Show" / "Season 02"
    destination.mkdir(parents=True)
    pure_job = _job_file(
        pure,
        stage="verify",
        verify_status="passed",
        history=[
            {
                "task": "deploy_replace_pure_add",
                "detail": f"promoted into {destination.as_posix()}",
                "outcome": "ok",
                "ts": "2026-12-21T00:00:00+00:00",
            }
        ],
    )
    assert main(_finalize_argv(pure_job, pure / "candidate", destination)) == 0
    result = json.loads(capsys.readouterr().out)
    assert result["state"] == "promoted_pure_add"
    assert result["gate_passed"] is True
    assert _state(pure_job)["stage"] == "done"

    # promoted_unrecorded
    unrec = tmp_path / "unrec"
    dest = unrec / "destination"
    dest.mkdir(parents=True)
    unrec_job = _job_file(unrec, stage="verify", verify_status="passed")
    assert main(_finalize_argv(unrec_job, unrec / "candidate", dest)) == 0
    result = json.loads(capsys.readouterr().out)
    assert result["state"] == "promoted_unrecorded"
    assert result["gate_passed"] is True
    tasks = [entry["task"] for entry in _state(unrec_job)["history"]]
    assert "deploy_new" in tasks and "deploy_finalize" in tasks

    # ambiguous / intact and failed gates never write
    intact = tmp_path / "intact"
    (intact / "candidate").mkdir(parents=True)
    (intact / "destination").mkdir()
    intact_job = _job_file(intact, stage="verify", verify_status="passed")
    before = intact_job.read_text(encoding="utf-8")
    assert main(_finalize_argv(intact_job, intact / "candidate", intact / "destination")) == 1
    assert json.loads(capsys.readouterr().out)["state"] == "intact"
    assert intact_job.read_text(encoding="utf-8") == before

    missing_gate = _promoted_roots(tmp_path / "gate")
    gate_job = _job_file(missing_gate[0].parent, stage="verify", verify_status=None)
    before = gate_job.read_text(encoding="utf-8")
    assert main(_finalize_argv(gate_job, *missing_gate)) == 1
    assert json.loads(capsys.readouterr().out)["gate_passed"] is False
    assert gate_job.read_text(encoding="utf-8") == before

    low_stage = _promoted_roots(tmp_path / "stage")
    stage_job = _job_file(low_stage[0].parent, stage="organize", verify_status="passed")
    assert main(_finalize_argv(stage_job, *low_stage)) == 1
    assert json.loads(capsys.readouterr().out)["gate_passed"] is False

    ambiguous = tmp_path / "ambiguous"
    ambiguous_dest = ambiguous / "destination"
    ambiguous_dest.mkdir(parents=True)
    # Candidate plus backup but no destination leaves state backed_up -> gate false.
    backup = ambiguous_dest.with_name("destination.backup-20260101-000000")
    backup.mkdir()
    (ambiguous / "candidate").mkdir()
    ambiguous_dest.rmdir()
    amb_job2 = _job_file(ambiguous, stage="verify", verify_status="passed")
    assert main(_finalize_argv(amb_job2, ambiguous / "candidate", ambiguous_dest)) == 1
    assert json.loads(capsys.readouterr().out)["state"] == "backed_up"

    neither = tmp_path / "neither"
    neither.mkdir()
    neither_job = _job_file(neither, stage="verify", verify_status="passed")
    assert main(_finalize_argv(neither_job, neither / "candidate", neither / "destination")) == 1
    assert json.loads(capsys.readouterr().out)["state"] == "ambiguous"


# --- job-derived defaults ----------------------------------------------------


def test_task_stage_defaults_from_job_and_explicit_override(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    source = tmp_path / "download"
    source.mkdir()
    (source / "episode.mkv").write_bytes(b"video")
    staging = tmp_path / "staging"
    job_path = _job_file(tmp_path, source_path=str(source), staging_root=str(staging))

    assert main(["task", "stage", "--job", str(job_path), "--dry-run"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["placed"] == [
        {"source": str(source / "episode.mkv"), "destination": str(staging / "episode.mkv")}
    ]

    other = tmp_path / "other"
    other.mkdir()
    (other / "chosen.mkv").write_bytes(b"video")
    assert (
        main(
            [
                "task",
                "stage",
                "--source-path",
                str(other),
                "--job",
                str(job_path),
                "--dry-run",
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["placed"][0]["source"] == str(other / "chosen.mkv")

    missing_job = _job_file(tmp_path / "missing", staging_root=str(staging))
    assert main(["task", "stage", "--job", str(missing_job), "--dry-run"]) == 1
    errors = json.loads(capsys.readouterr().out)["errors"]
    assert errors == ["--source-path required: job job-1 has no source_path recorded"]


def test_task_nfo_defaults_mapping_and_candidate_from_job(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    candidate = tmp_path / "candidate"
    candidate.mkdir()
    (candidate / "Show - 01.mkv").write_bytes(b"video")
    mapping = _mapping(tmp_path)
    job_path = _job_file(
        tmp_path,
        candidate_root=str(candidate),
        episode_map_path=str(mapping),
    )

    assert main(["task", "nfo", "--job", str(job_path), "--dry-run"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["created"] == [str(candidate / "Show - 01.nfo")]

    no_mapping = _job_file(tmp_path / "no-map", candidate_root=str(candidate))
    assert main(["task", "nfo", "--job", str(no_mapping), "--dry-run"]) == 1
    assert json.loads(capsys.readouterr().out)["errors"] == [
        "--mapping required: job job-1 has no episode_map_path recorded"
    ]

    no_candidate = _job_file(tmp_path / "no-candidate", episode_map_path=str(mapping))
    assert main(["task", "nfo", "--job", str(no_candidate), "--dry-run"]) == 1
    assert json.loads(capsys.readouterr().out)["errors"] == [
        "--candidate-root required: job job-1 has no candidate_root recorded"
    ]


def test_task_verify_series_defaults_from_job(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    candidate = tmp_path / "candidate"
    season = candidate / "Season 01"
    season.mkdir(parents=True)
    (season / "Show - 01.mkv").write_bytes(b"video")
    (season / "Show - 01.nfo").write_text(
        "<episodedetails><title>Episode 1</title><season>1</season>"
        "<episode>1</episode></episodedetails>",
        encoding="utf-8",
    )
    mapping = _mapping(tmp_path)
    job_path = _job_file(
        tmp_path,
        stage="organize",
        candidate_root=str(candidate),
        episode_map_path=str(mapping),
    )

    assert main(["task", "verify", "series", "--job", str(job_path)]) == 0
    assert json.loads(capsys.readouterr().out)["errors"] == []

    no_candidate = _job_file(tmp_path / "no-candidate", episode_map_path=str(mapping))
    assert main(["task", "verify", "series", "--job", str(no_candidate)]) == 1
    assert json.loads(capsys.readouterr().out)["errors"] == [
        "--candidate-root required: job job-1 has no candidate_root recorded"
    ]


def test_task_verify_movie_and_subtitles_movie_default_folder_name(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    library = tmp_path / "library"
    movie = library / "Movie (2026)"
    movie.mkdir(parents=True)
    (movie / "Movie.mkv").write_bytes(b"video")
    folder_job = _job_file(tmp_path, stage="organize", folder_name="Movie (2026)")

    assert (
        main(
            [
                "task",
                "verify",
                "movie",
                str(library),
                "--job",
                str(folder_job),
            ]
        )
        == 0
    )
    assert json.loads(capsys.readouterr().out)["errors"] == []

    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Movie.en.zh.srt").write_bytes(b"subtitle")
    assert (
        main(
            [
                "task",
                "subtitles",
                "movie",
                str(staging),
                str(library),
                "--job",
                str(folder_job),
                "--dry-run",
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["placed"][0]["destination"] == str(movie / "Movie.en.srt")

    no_folder = _job_file(tmp_path / "no-folder", stage="organize")
    assert (
        main(
            [
                "task",
                "verify",
                "movie",
                str(library),
                "--job",
                str(no_folder),
            ]
        )
        == 1
    )
    assert json.loads(capsys.readouterr().out)["errors"] == [
        "--folder-name required: job job-1 has no folder_name recorded"
    ]


def test_task_subtitles_series_defaults_from_job(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    (staging / "Show - 01.cht.srt").write_bytes(b"subtitle")
    candidate = tmp_path / "candidate"
    mapping = _mapping(tmp_path)
    job_path = _job_file(
        tmp_path,
        candidate_root=str(candidate),
        episode_map_path=str(mapping),
    )

    assert (
        main(
            [
                "task",
                "subtitles",
                "series",
                str(staging),
                "--job",
                str(job_path),
                "--dry-run",
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    dest = candidate / "Show" / "Season 01" / "Show - 01.zh-hant.srt"
    assert payload["placed"] == [
        {"source": str(staging / "Show - 01.cht.srt"), "destination": str(dest)}
    ]


def test_task_organize_defaults_staging_and_output_root(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    runtime = tmp_path / "runtime"
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    mapping = _mapping(tmp_path)
    series_job = _job_file(
        tmp_path,
        staging_root=str(staging),
        runtime_root=str(runtime),
        job_id="job-1",
        episode_map_path=str(mapping),
    )

    assert main(["task", "organize", "series", "--job", str(series_job), "--dry-run"]) == 0
    payload = json.loads(capsys.readouterr().out)
    series_dest = (
        runtime / ".media-curator" / "organized" / "job-1" / "Show" / "Season 01" / "Show - 01.mkv"
    )
    assert payload["files_placed"][0]["destination"] == str(series_dest)

    movie_staging = tmp_path / "movie-staging"
    movie_staging.mkdir()
    (movie_staging / "Movie.mkv").write_bytes(b"video")
    movie_job = _job_file(
        tmp_path / "movie",
        staging_root=str(movie_staging),
        runtime_root=str(runtime),
        job_id="job-1",
    )
    assert (
        main(
            [
                "task",
                "organize",
                "movie",
                "--folder-name",
                "Movie (2026)",
                "--job",
                str(movie_job),
                "--dry-run",
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    movie_dest = runtime / ".media-curator" / "organized" / "job-1" / "Movie (2026)" / "Movie.mkv"
    assert payload["files_placed"][0]["destination"] == str(movie_dest)


def test_task_deploy_new_and_finalize_defaults_from_job(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    candidate = tmp_path / "candidate"
    candidate.mkdir()
    (candidate / "Show - 01.mkv").write_bytes(b"video")
    destination = tmp_path / "library" / "Show"
    new_job = _job_file(
        tmp_path,
        stage="verify",
        verify_status="passed",
        candidate_root=str(candidate),
    )
    assert (
        main(
            [
                "task",
                "deploy",
                "new",
                "--destination-root",
                str(destination),
                "--job",
                str(new_job),
                "--dry-run",
            ]
        )
        == 0
    )
    assert json.loads(capsys.readouterr().out)["destination"] == str(destination)

    no_candidate = _job_file(tmp_path / "no-candidate", stage="verify", verify_status="passed")
    assert (
        main(
            [
                "task",
                "deploy",
                "new",
                "--destination-root",
                str(destination),
                "--job",
                str(no_candidate),
                "--dry-run",
            ]
        )
        == 1
    )
    assert json.loads(capsys.readouterr().out)["errors"] == [
        "--candidate-root required: job job-1 has no candidate_root recorded"
    ]

    promoted = tmp_path / "promoted"
    promoted_dest = promoted / "destination"
    promoted_dest.mkdir(parents=True)
    finalize_job = _job_file(
        promoted,
        stage="verify",
        verify_status="passed",
        candidate_root=str(promoted / "candidate"),
        destination_root=str(promoted_dest),
    )
    assert main(["task", "deploy", "finalize", "--job", str(finalize_job)]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["state"] in ("promoted", "promoted_unrecorded")
    assert _state(finalize_job)["stage"] == "done"

    no_dest = _job_file(
        tmp_path / "no-dest",
        stage="verify",
        verify_status="passed",
        candidate_root=str(candidate),
    )
    assert main(["task", "deploy", "finalize", "--job", str(no_dest)]) == 1
    assert json.loads(capsys.readouterr().out)["errors"] == [
        "--destination-root required: job job-1 has no destination_root recorded"
    ]
