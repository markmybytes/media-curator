"""Tests for the deterministic Notion status sync engine."""

from __future__ import annotations

from datetime import date
from pathlib import Path
from typing import Any

import pytest

from media_curator import job as job_state
from media_curator import sync as sync_module
from media_curator.services import NotionError, rich_text
from media_curator.status import StatusReport
from media_curator.sync import SyncReport, sync_status


class FakeNotion:
    def __init__(
        self,
        fail_pages: set[str] | None = None,
        *,
        torrent_names: str = "",
        fail_get_pages: set[str] | None = None,
        fail_torrent_pages: set[str] | None = None,
    ) -> None:
        self.updates: list[dict[str, Any]] = []
        self.fail_pages = fail_pages or set()
        self.torrent_names = torrent_names
        self.fail_get_pages = fail_get_pages or set()
        self.fail_torrent_pages = fail_torrent_pages or set()

    def get_page(self, page_id: str) -> dict[str, Any]:
        if page_id in self.fail_get_pages:
            raise NotionError(f"read denied {page_id}")
        items = [{"plain_text": self.torrent_names}] if self.torrent_names else []
        return {"id": page_id, "properties": {"Torrent Name": {"rich_text": items}}}

    def update_page_properties(self, page_id: str, properties: dict[str, Any]) -> dict[str, Any]:
        if page_id in self.fail_pages:
            raise NotionError(f"denied {page_id}")
        if page_id in self.fail_torrent_pages and "Torrent Name" in properties:
            raise NotionError(f"torrent name denied {page_id}")
        self.updates.append({"page_id": page_id, "properties": properties})
        return {"id": page_id}


def _job(
    job_id: str = "c1",
    *,
    stage: str = "download",
    page_id: str | None = "p1",
    torrent_hash: str | None = "h1",
    verify_status: str | None = None,
    qbit_name: str | None = None,
    runtime_root: str = "/media",
) -> dict[str, Any]:
    data: dict[str, Any] = {
        "job_id": job_id,
        "stage": stage,
        "runtime_root": runtime_root,
        "notion_page_id": page_id,
        "qbit_hash": torrent_hash,
        "verify_status": verify_status,
    }
    if qbit_name is not None:
        data["qbit_name"] = qbit_name
    return data


def _write_job(
    root: Path,
    job_id: str,
    *,
    page_id: str = "p1",
    torrent_hash: str = "h1",
    stage: str = "download",
    verify_status: str | None = None,
    qbit_name: str | None = None,
) -> tuple[dict[str, Any], Path]:
    data: dict[str, Any] = {
        "job_id": job_id,
        "stage": stage,
        "runtime_root": str(root),
        "staging_root": str(root / "staging"),
        "library_root": str(root / "library"),
        "notion_page_id": page_id,
        "qbit_hash": torrent_hash,
    }
    if verify_status is not None:
        data["verify_status"] = verify_status
    if qbit_name is not None:
        data["qbit_name"] = qbit_name
    path = job_state.job_path(root, job_id)
    job_state.save(path, data)
    return job_state.load(path), path


def _row(page_id: str = "p1", status: str | None = "Downloading") -> dict[str, Any]:
    return {"page_id": page_id, "status": status}


def _torrent(
    torrent_hash: str = "h1",
    *,
    name: str = "Release",
    state: str = "uploading",
    complete: bool = True,
) -> dict[str, Any]:
    return {
        "hash": torrent_hash,
        "name": name,
        "state": state,
        "progress": 1.0 if complete else 0.2,
        "completion_on": 1 if complete else 0,
        "content_path": "/downloads/Release",
        "size": 10,
        "complete": complete,
    }


def _report(
    *,
    jobs: list[dict[str, Any]] | None = None,
    rows: list[dict[str, Any]] | None = None,
    torrents: list[dict[str, Any]] | None = None,
    mismatches: list[dict[str, Any]] | None = None,
) -> StatusReport:
    return StatusReport(
        jobs=list(jobs or []),
        notion_rows=list(rows or []),
        torrents=list(torrents or []),
        mismatches=list(mismatches or []),
    )


@pytest.mark.parametrize("current", ["Todo", "Downloading"])
def test_complete_torrent_marks_downloaded(current: str) -> None:
    client = FakeNotion()
    report = _report(jobs=[_job()], rows=[_row(status=current)], torrents=[_torrent()])
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert [write["to"] for write in result.applied] == ["Downloaded"]
    assert client.updates[0]["properties"] == {"Status": {"select": {"name": "Downloaded"}}}


def test_done_stage_marks_complete_only_when_verified() -> None:
    client = FakeNotion()
    verified = sync_status(
        _report(
            jobs=[_job(stage="done", verify_status="passed")],
            rows=[_row(status="Downloaded")],
            torrents=[_torrent()],
        ),
        client,  # ty: ignore[invalid-argument-type]
    )
    assert [write["to"] for write in verified.applied] == ["Done"]

    unverified = sync_status(
        _report(
            jobs=[_job(stage="done", verify_status=None)],
            rows=[_row(status="Downloaded")],
            torrents=[_torrent()],
        ),
        FakeNotion(),  # ty: ignore[invalid-argument-type]
    )
    assert unverified.planned == []
    assert unverified.skipped[0]["reason"] == "no_transition"


@pytest.mark.parametrize("state", ["error", "missingFiles"])
def test_error_torrent_marks_blocked(state: str) -> None:
    client = FakeNotion()
    report = _report(
        jobs=[_job()],
        rows=[_row(status="Downloading")],
        torrents=[_torrent(state=state, complete=False)],
    )
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert [write["to"] for write in result.applied] == ["Blocked"]


def test_blocked_recovers_and_broken_does_nothing() -> None:
    client = FakeNotion()
    result = sync_status(
        _report(jobs=[_job()], rows=[_row(status="Blocked")], torrents=[_torrent(complete=True)]),
        client,  # ty: ignore[invalid-argument-type]
    )
    assert [write["to"] for write in result.applied] == ["Downloaded"]

    broken = sync_status(
        _report(
            jobs=[_job()],
            rows=[_row(status="Downloading")],
            torrents=[_torrent(state="broken", complete=False)],
        ),
        FakeNotion(),  # ty: ignore[invalid-argument-type]
    )
    assert broken.planned == []
    assert broken.skipped[0]["reason"] == "no_transition"


@pytest.mark.parametrize(
    ("stage", "state", "complete"),
    [("done", "uploading", True), ("stage", "error", False), ("verify", "uploading", True)],
)
def test_complete_is_never_overwritten(stage: str, state: str, complete: bool) -> None:
    client = FakeNotion()
    report = _report(
        jobs=[_job(stage=stage, verify_status="passed")],
        rows=[_row(status="Done")],
        torrents=[_torrent(state=state, complete=complete)],
    )
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert result.planned == []
    assert client.updates == []
    assert result.skipped[0]["reason"] == "terminal"


def test_unmatched_notion_row_writes_nothing() -> None:
    client = FakeNotion()
    report = _report(
        jobs=[_job(page_id="p9")],
        rows=[_row(page_id="p1", status="Downloading")],
        torrents=[_torrent()],
    )
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert result.planned == []
    assert client.updates == []
    assert result.skipped[0]["reason"] == "unmatched_notion"


def test_missing_torrent_blocks_with_reason() -> None:
    client = FakeNotion()
    report = _report(
        jobs=[_job(torrent_hash="h9")],
        rows=[_row(status="Downloading")],
        torrents=[_torrent()],
    )
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert result.planned == [
        {
            "job_id": "c1",
            "notion_page_id": "p1",
            "from": "Downloading",
            "to": "Blocked",
            "reason": "torrent no longer in qBit",
        }
    ]
    assert [write["to"] for write in result.applied] == ["Blocked"]

    dry = sync_status(
        _report(jobs=[_job(torrent_hash="h9")], rows=[_row()], torrents=[]),
        FakeNotion(),  # ty: ignore[invalid-argument-type]
        dry_run=True,
    )
    assert [write["to"] for write in dry.planned] == ["Blocked"]
    assert dry.applied == []


def test_failed_patch_continues_remaining_writes() -> None:
    client = FakeNotion(fail_pages={"p1"})
    report = _report(
        jobs=[
            _job("c1", page_id="p1", torrent_hash="h1"),
            _job("c2", page_id="p2", torrent_hash="h2"),
        ],
        rows=[_row("p1", "Downloading"), _row("p2", "Downloading")],
        torrents=[_torrent("h1"), _torrent("h2")],
    )
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert [write["notion_page_id"] for write in result.applied] == ["p2"]
    assert len(result.errors) == 1
    assert "p1" in result.errors[0]


def test_torrent_name_fill_append_noop_and_failure() -> None:
    client = FakeNotion()
    result = sync_status(
        _report(
            jobs=[_job(qbit_name="Release One")],
            rows=[_row(status="Downloading")],
            torrents=[_torrent()],
        ),
        client,  # ty: ignore[invalid-argument-type]
    )
    assert result.errors == []
    assert client.updates[1]["properties"] == {"Torrent Name": rich_text("Release One")}

    append_client = FakeNotion(torrent_names="Release One")
    sync_status(
        _report(
            jobs=[_job(qbit_name="Release Two")],
            rows=[_row(status="Downloaded")],
            torrents=[_torrent()],
        ),
        append_client,  # ty: ignore[invalid-argument-type]
    )
    assert append_client.updates == [
        {"page_id": "p1", "properties": {"Torrent Name": rich_text("Release One\nRelease Two")}}
    ]

    failure = sync_status(
        _report(
            jobs=[_job(qbit_name="Release One")],
            rows=[_row(status="Downloading")],
            torrents=[_torrent()],
        ),
        FakeNotion(fail_get_pages={"p1"}),  # ty: ignore[invalid-argument-type]
    )
    assert [write["to"] for write in failure.applied] == ["Downloaded"]
    assert len(failure.errors) == 1
    assert "Torrent Name" in failure.errors[0]


def _reopen_jobs(tmp_path: Path) -> tuple[list[dict[str, Any]], Path]:
    old_job, _ = _write_job(
        tmp_path,
        "old",
        page_id="p1",
        torrent_hash="oldhash000000000000000",
        stage="done",
        verify_status="passed",
    )
    new_job, new_path = _write_job(
        tmp_path,
        "new",
        page_id="p1",
        torrent_hash="newhashabcdef123456",
        qbit_name="Release Two",
    )
    return [old_job, new_job], new_path


def test_done_reopen_incomplete_marks_downloading_and_records_history(tmp_path: Path) -> None:
    client = FakeNotion()
    jobs, new_path = _reopen_jobs(tmp_path)
    new_hash = "newhashabcdef123456"
    report = _report(
        jobs=jobs,
        rows=[_row(status="Done")],
        torrents=[_torrent(new_hash, name="Release Two", state="downloading", complete=False)],
    )

    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]

    assert result.errors == []
    assert result.planned == [
        {"job_id": "new", "notion_page_id": "p1", "from": "Done", "to": "Downloading"}
    ]
    assert result.applied == result.planned
    assert client.updates[0]["properties"] == {"Status": {"select": {"name": "Downloading"}}}
    history = job_state.load(new_path)["history"]
    assert history[-1]["task"] == "row_reopened"
    assert history[-1]["detail"] == (
        f"[{date.today().isoformat()}] re-open: Done row received new hash "
        "newhashabcde (Release Two)"
    )


def test_done_reopen_complete_marks_downloaded(tmp_path: Path) -> None:
    client = FakeNotion()
    jobs, new_path = _reopen_jobs(tmp_path)
    new_hash = "newhashabcdef123456"
    report = _report(
        jobs=jobs,
        rows=[_row(status="Done")],
        torrents=[_torrent(new_hash, name="Release Two", complete=True)],
    )
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert [write["to"] for write in result.applied] == ["Downloaded"]
    assert job_state.load(new_path)["history"][-1]["task"] == "row_reopened"


def test_done_reopen_dry_run_and_history_failure(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    client = FakeNotion()
    jobs, new_path = _reopen_jobs(tmp_path)
    new_hash = "newhashabcdef123456"
    report = _report(
        jobs=jobs,
        rows=[_row(status="Done")],
        torrents=[_torrent(new_hash, complete=False)],
    )
    dry = sync_status(report, client, dry_run=True)  # ty: ignore[invalid-argument-type]
    assert [write["to"] for write in dry.planned] == ["Downloading"]
    assert dry.applied == []
    assert "history" not in job_state.load(new_path)

    def fail_history(*_args: Any, **_kwargs: Any) -> None:
        raise OSError("history locked")

    monkeypatch.setattr(sync_module.job_state, "append_history", fail_history)
    result = sync_status(report, client)  # ty: ignore[invalid-argument-type]
    assert [write["to"] for write in result.applied] == ["Downloading"]
    assert len(result.errors) == 1
    assert "history" in result.errors[0]


def test_multi_job_page_aggregation() -> None:
    h1, h2 = "hash-one" + "0" * 8, "hash-two" + "0" * 8
    jobs = [
        _job("j1", page_id="p1", torrent_hash=h1),
        _job("j2", page_id="p1", torrent_hash=h2),
    ]
    partial = sync_status(
        _report(
            jobs=jobs,
            rows=[_row(status="Downloading")],
            torrents=[
                _torrent(h1, complete=True),
                _torrent(h2, state="downloading", complete=False),
            ],
        ),
        FakeNotion(),  # ty: ignore[invalid-argument-type]
    )
    assert partial.planned == []

    both = sync_status(
        _report(
            jobs=jobs,
            rows=[_row(status="Downloading")],
            torrents=[_torrent(h1, complete=True), _torrent(h2, complete=True)],
        ),
        FakeNotion(),  # ty: ignore[invalid-argument-type]
    )
    assert [write["to"] for write in both.applied] == ["Downloaded"]


def test_report_to_dict_is_json_serializable() -> None:
    result = sync_status(
        _report(jobs=[_job()], rows=[_row(status="Downloading")], torrents=[_torrent()]),
        FakeNotion(),  # ty: ignore[invalid-argument-type]
        dry_run=True,
    )
    payload = result.to_dict()
    assert isinstance(result, SyncReport)
    assert payload["planned"] == result.planned
    assert payload["applied"] == []
