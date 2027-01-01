"""Tests for the read-only cross-source status report."""

from __future__ import annotations

from pathlib import Path
from typing import Any

import pytest

from media_curator import job
from media_curator.services import TorrentStatus
from media_curator.status import collect_status, normalize_notion_page, plain_text


class FakeNotion:
    def __init__(self, pages: list[dict[str, Any]], error: Exception | None = None) -> None:
        self.pages = pages
        self.error = error
        self.calls: list[dict[str, Any]] = []

    def query_data_source(self, data_source_id: str, **kwargs: Any) -> dict[str, Any]:
        self.calls.append({"data_source_id": data_source_id, **kwargs})
        if self.error is not None:
            raise self.error
        return {"results": self.pages, "has_more": False}


class FakeQBit:
    def __init__(self, torrents: list[TorrentStatus], error: Exception | None = None) -> None:
        self._torrents = torrents
        self.error = error

    def torrents(self, hashes: list[str] | None = None) -> list[TorrentStatus]:
        del hashes
        if self.error is not None:
            raise self.error
        return list(self._torrents)


def _page(page_id: str, **properties: Any) -> dict[str, Any]:
    return {"id": page_id, "properties": properties}


def _select(name: str) -> dict[str, Any]:
    return {"select": {"name": name}}


def _torrent(torrent_hash: str, **overrides: object) -> TorrentStatus:
    value: dict[str, object] = {
        "hash": torrent_hash,
        "name": "Release",
        "state": "uploading",
        "progress": 1.0,
        "completion_on": 1,
        "content_path": "/downloads/Release",
        "size": 10,
    }
    value.update(overrides)
    return TorrentStatus.from_dict(value)


def _write_job(root: Path, name: str, **fields: Any) -> Path:
    path = root / ".media-curator" / "jobs" / f"{name}.json"
    data: dict[str, Any] = {
        "job_id": name,
        "stage": "download",
        "runtime_root": "/m",
        "staging_root": "/s",
        "library_root": "/l",
        "notion_page_id": "page-1",
        "qbit_hash": "h1",
    }
    data.update(fields)
    job.save(path, data)
    return path


def test_plain_text_honors_plain_text_and_text_content() -> None:
    items = [{"plain_text": "a"}, {"text": {"content": "b"}}, {"plain_text": 3}]
    assert plain_text(items) == "ab"
    assert plain_text("nope") == ""


def test_normalize_flattens_properties_and_text_content() -> None:
    page = _page(
        "p1",
        **{
            "Name": {"title": [{"text": {"content": "Frieren"}}]},
            "Destination": _select("劇集"),
            "Status": _select("Downloading"),
            "TMDB ID": {"number": 209867},
            "Notes": {"rich_text": [{"plain_text": "user note"}]},
        },
    )
    row = normalize_notion_page(page)
    assert row["title"] == "Frieren"
    assert row["destination"] == "劇集"
    assert row["tmdb_id"] == 209867
    assert row["notes"] == "user note"
    assert row["season"] is None


def test_filters_only_shape_output_but_joins_use_snapshot(tmp_path: Path) -> None:
    root = tmp_path / "jobs"
    _write_job(root, "one", stage="done", notion_page_id="p1", qbit_hash="h1")
    notion = FakeNotion(
        [
            _page("p1", **{"Status": _select("Done")}),
            _page("p2", **{"Status": _select("Downloading")}),
        ]
    )
    qbit = FakeQBit(
        [_torrent("h1"), _torrent("h2", state="downloading", completion_on=0, progress=0.4)]
    )

    report = collect_status(
        runtime_root=root,
        notion_client=notion,  # ty: ignore[invalid-argument-type]
        qbit_client=qbit,  # ty: ignore[invalid-argument-type]
        notion_status="Downloading",
        qbit_state="downloading",
        data_source_id="custom-source",
    )

    assert notion.calls[0]["data_source_id"] == "custom-source"
    assert notion.calls[0]["filter_value"] is None
    assert [row["page_id"] for row in report.notion_rows] == ["p2"]
    assert [torrent["hash"] for torrent in report.torrents] == ["h2"]
    assert report.mismatches == []
    assert [row["page_id"] for row in report.unmatched_notion] == ["p2"]


def test_job_loading_errors_and_warnings(tmp_path: Path) -> None:
    path = tmp_path / "job.json"
    path.write_text("{not json", encoding="utf-8")
    report = collect_status(job_path=path)
    assert report.jobs == []
    assert len(report.errors) == 1

    root = tmp_path / "jobs"
    _write_job(root, "good")
    bad = root / ".media-curator" / "jobs" / "bad.json"
    bad.write_text("{not json", encoding="utf-8")
    report = collect_status(runtime_root=root)
    assert [item["job_id"] for item in report.jobs] == ["good"]
    assert any("bad" in warning for warning in report.warnings)
    assert report.errors == []


def test_missing_jobs_directory_is_an_error(tmp_path: Path) -> None:
    root = tmp_path / "wrong-root"
    root.mkdir()
    report = collect_status(runtime_root=root)
    assert len(report.errors) == 1
    assert str(root / ".media-curator" / "jobs") in report.errors[0]


def test_empty_jobs_with_notion_rows_is_an_error(tmp_path: Path) -> None:
    root = tmp_path / "root"
    (root / ".media-curator" / "jobs").mkdir(parents=True)
    report = collect_status(
        runtime_root=root,
        notion_client=FakeNotion([_page("p1"), _page("p2")]),  # ty: ignore[invalid-argument-type]
    )
    assert report.errors == [
        f"2 Notion rows but no job records under {root} — bind or pass --runtime-root"
    ]


def test_join_uses_stored_ids_and_mismatches(tmp_path: Path) -> None:
    root = tmp_path / "jobs"
    _write_job(root, "one", notion_page_id="p1", qbit_hash="h1")
    notion = FakeNotion([_page("p1", **{"Status": _select("Downloading")})])
    qbit = FakeQBit([_torrent("h1")])
    report = collect_status(
        runtime_root=root,
        notion_client=notion,  # ty: ignore[invalid-argument-type]
        qbit_client=qbit,  # ty: ignore[invalid-argument-type]
    )
    assert [item["kind"] for item in report.mismatches] == ["qbit_complete_notion_downloading"]

    notion2 = FakeNotion([_page("p2", **{"Status": _select("Done")})])
    qbit2 = FakeQBit([_torrent("h2")])
    report = collect_status(
        runtime_root=root,
        notion_client=notion2,  # ty: ignore[invalid-argument-type]
        qbit_client=qbit2,  # ty: ignore[invalid-argument-type]
    )
    assert sorted(item["kind"] for item in report.mismatches) == [
        "missing_notion_page",
        "missing_qbit_torrent",
    ]


@pytest.mark.parametrize(
    ("stage", "notion_status", "complete", "expected"),
    [
        ("download", "Downloading", True, "qbit_complete_notion_downloading"),
        ("download", "Downloaded", False, "notion_complete_qbit_incomplete"),
        ("download", "Done", True, "notion_complete_job_not_done"),
        ("done", "Organizing", True, "job_done_notion_incomplete"),
    ],
)
def test_mismatch_kinds(
    tmp_path: Path,
    stage: str,
    notion_status: str,
    complete: bool,
    expected: str,
) -> None:
    root = tmp_path / "jobs"
    _write_job(root, "one", stage=stage, notion_page_id="p1", qbit_hash="h1")
    report = collect_status(
        runtime_root=root,
        notion_client=FakeNotion([_page("p1", **{"Status": _select(notion_status)})]),  # ty: ignore[invalid-argument-type]
        qbit_client=FakeQBit(
            [
                _torrent(
                    "h1",
                    state="uploading" if complete else "downloading",
                    progress=1.0 if complete else 0.2,
                    completion_on=1 if complete else 0,
                )
            ]
        ),  # ty: ignore[invalid-argument-type]
    )
    assert expected in [item["kind"] for item in report.mismatches]


def test_partial_failure_and_missing_clients() -> None:
    report = collect_status(
        notion_client=FakeNotion([], error=RuntimeError("notion down")),  # ty: ignore[invalid-argument-type]
        qbit_client=FakeQBit([_torrent("h1")]),  # ty: ignore[invalid-argument-type]
    )
    assert report.errors == ["Notion query failed: notion down"]
    assert report.torrents

    warnings = collect_status()
    assert warnings.errors == []
    assert warnings.warnings == [
        "Notion client not supplied; notion_rows unavailable",
        "qBittorrent client not supplied; torrents unavailable",
    ]
