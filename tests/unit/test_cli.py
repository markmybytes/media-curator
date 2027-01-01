"""Focused CLI command tests covering the non-golden contract surface."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest

import media_curator.cli as cli
import media_curator.config as config
from media_curator.cli import main
from media_curator.media import InspectError
from media_curator.services import NotionError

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


def _job_file(tmp_path: Path, *, stage: str = "download", **fields: Any) -> Path:
    path = tmp_path / "job.json"
    path.parent.mkdir(parents=True, exist_ok=True)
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
    path.write_text(json.dumps(data), encoding="utf-8")
    return path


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
    ["context", "init"],
    ["inventory"],
    ["diff"],
    ["probe"],
    ["frames"],
    ["qbittorrent", "list"],
    ["qbittorrent", "export"],
    ["qbittorrent", "files"],
    ["notion", "list"],
    ["notion", "set-status"],
    ["notion", "row-create"],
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
    ["context"],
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


# --- context / inventory / diff / frames ------------------------------------


def test_context_init_cli_dry_run_append_and_refusal(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    target = tmp_path / "CONTEXT.md"
    assert (
        main(
            [
                "context",
                "init",
                "--file",
                str(target),
                "--note",
                "NAS mount is Z:",
                "--dry-run",
            ]
        )
        == 0
    )
    payload = json.loads(capsys.readouterr().out)
    assert payload["dry_run"] is True
    assert payload["written"] is False
    assert payload["planned"]["content"] == payload["content"]
    assert "NAS mount is Z:" in payload["content"]
    assert not target.exists()

    assert main(["context", "init", "--file", str(target), "--note", "line one"]) == 0
    capsys.readouterr()
    assert "line one" in target.read_text(encoding="utf-8")

    filled = tmp_path / "filled.md"
    original = "# media-curator context\n\n## Notes\n\n- old note\n"
    filled.write_text(original, encoding="utf-8")
    assert main(["context", "init", "--file", str(filled)]) == 1
    error = json.loads(capsys.readouterr().out)["errors"][0]
    assert "CONTEXT.md is filled" in error
    assert "never overwrite" in error
    assert filled.read_text(encoding="utf-8") == original
    assert main(["context", "init", "--file", str(filled), "--note", "new fact"]) == 0
    capsys.readouterr()
    assert "new fact" in filled.read_text(encoding="utf-8")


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


def test_frames_success_defaults_and_runtime_from_probe(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    movie = tmp_path / "movies" / "ep.mkv"
    captured: dict[str, Any] = {}

    def fake_frames(
        path: Path,
        positions: list[float],
        out_dir: Path,
        runtime_seconds: float | None = None,
    ) -> list[Path]:
        captured.update(
            {"path": path, "positions": positions, "out_dir": out_dir, "runtime": runtime_seconds}
        )
        return [out_dir / "frame_25.jpg", out_dir / "frame_50.jpg", out_dir / "frame_75.jpg"]

    monkeypatch.setattr(cli, "frames", fake_frames)
    monkeypatch.setattr(cli, "probe", lambda _path: pytest.fail("probe requested"))
    monkeypatch.setattr(cli.tempfile, "gettempdir", lambda: str(tmp_path))

    assert main(["frames", str(movie), "--runtime", "100"]) == 0
    expected = tmp_path / "media-curator-frames" / movie.stem
    assert json.loads(capsys.readouterr().out) == {
        "frames": [
            str(expected / name) for name in ("frame_25.jpg", "frame_50.jpg", "frame_75.jpg")
        ],
        "errors": [],
    }
    assert captured["positions"] == [0.25, 0.5, 0.75]
    assert captured["out_dir"] == expected
    assert captured["runtime"] == 100

    out_dir = tmp_path / "shots"
    monkeypatch.setattr(cli, "probe", lambda _path: {"runtime_seconds": 200.0})
    monkeypatch.setattr(
        cli, "frames", lambda path, positions, out, runtime_seconds=None: [out / "frame_50.jpg"]
    )
    assert main(["frames", str(movie), "--at", "50", "--out", str(out_dir)]) == 0
    assert json.loads(capsys.readouterr().out) == {
        "frames": [str(out_dir / "frame_50.jpg")],
        "errors": [],
    }

    def fail(_path: Path) -> dict[str, object]:
        raise InspectError("ffprobe failed")

    monkeypatch.setattr(cli, "probe", fail)
    assert main(["frames", str(movie)]) == 1
    assert "ffprobe failed" in json.loads(capsys.readouterr().out)["errors"][0]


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
    series_dir = library / "Show (2026) [tmdbid-123]"
    assert (series_dir / "Season 01" / "Show - 01.mkv").is_file()
    assert (series_dir / "Season 01" / "Show - 01.nfo").is_file()
    state = _state(job_path)
    assert state["stage"] == "organize"
    assert state["media_type"] == "劇集"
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


def test_task_sync_apply_writes_and_reopens_done_row(
    tmp_path: Path, capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    for name, value in (
        ("MC_NOTION_TOKEN", "token"),
        ("MC_NOTION_DATA_SOURCE_ID", "data-source-1"),
        ("MC_QBIT_URL", "http://localhost:8080"),
    ):
        monkeypatch.setenv(name, value)
    root = tmp_path / "root"
    jobs = root / ".media-curator" / "jobs"
    jobs.mkdir(parents=True)
    old = jobs / "old.json"
    old.write_text(
        json.dumps(
            {
                "job_id": "old",
                "stage": "done",
                "runtime_root": str(root),
                "staging_root": str(root / "staging"),
                "library_root": str(root / "library"),
                "notion_page_id": "page-1",
                "qbit_hash": "oldhash000000",
                "verify_status": "passed",
            }
        ),
        encoding="utf-8",
    )
    new = jobs / "new.json"
    new.write_text(
        json.dumps(
            {
                "job_id": "new",
                "stage": "download",
                "runtime_root": str(root),
                "staging_root": str(root / "staging"),
                "library_root": str(root / "library"),
                "notion_page_id": "page-1",
                "qbit_hash": "newhashabcdef123456",
                "qbit_name": "Release Two",
            }
        ),
        encoding="utf-8",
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
    root = tmp_path / "root"
    jobs = root / ".media-curator" / "jobs"
    jobs.mkdir(parents=True)
    (jobs / "job-1.json").write_text(
        json.dumps(
            {
                "job_id": "job-1",
                "stage": "download",
                "runtime_root": str(root),
                "staging_root": str(root / "staging"),
                "library_root": str(root / "library"),
                "notion_page_id": "page-1",
                "qbit_hash": "abc123",
            }
        ),
        encoding="utf-8",
    )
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
