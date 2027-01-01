"""Tests for replace, promote, merge and deploy-state inspection."""

from __future__ import annotations

from pathlib import Path
from typing import Any

import pytest

from media_curator.deploy import (
    MERGE_NOTE,
    PURE_ADD_NOTE,
    inspect_deploy_state,
    merge_candidate,
    promote_candidate,
    replace_candidate,
)


def test_replace_season_dry_run_inherits_artwork_and_reports_stays_in_place(
    tmp_path: Path,
) -> None:
    show = tmp_path / "library" / "Show"
    season = show / "Season 02"
    season.mkdir(parents=True)
    (season / "Show - 02.mkv").write_bytes(b"old")
    (season / "poster.jpg").write_bytes(b"art")
    (season / "extra.txt").write_bytes(b"extra")
    candidate = tmp_path / "candidate"
    (candidate / "Season 02").mkdir(parents=True)
    (candidate / "Season 02" / "Show - 02.mkv").write_bytes(b"new")
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "Show - 01.mkv").write_bytes(b"keep")

    result = replace_candidate(candidate, show, scope="season", season=2, dry_run=True, delete=True)

    assert result.errors == []
    assert result.inherited == [(season / "poster.jpg", candidate / "Season 02" / "poster.jpg")]
    assert result.backup is not None
    assert result.backup.name.startswith("Season 02.backup-")
    assert result.stays_in_place == [candidate / "Season 01"]
    assert result.notes == [f"{candidate / 'Season 01'} stays in place (not moved)"]
    assert result.missing_files == [season / "extra.txt"]
    assert not result.backup.exists()


def test_replace_refuses_missing_target_files_with_message(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    show.mkdir(parents=True)
    (show / "only-here.txt").write_bytes(b"x")
    candidate = tmp_path / "candidate"
    candidate.mkdir()

    result = replace_candidate(candidate, show, scope="series")

    assert result.errors == [
        "Candidate is missing 1 target file(s): only-here.txt; "
        "pass --delete to replace anyway (--delete deletes nothing; "
        "target-unique files are moved into the backup)"
    ]


def test_replace_apply_moves_target_to_backup_and_promotes_candidate(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    show.mkdir(parents=True)
    (show / "Show - 01.mkv").write_bytes(b"old")
    candidate = tmp_path / "candidate"
    candidate.mkdir()
    (candidate / "Show - 01.mkv").write_bytes(b"new")

    result = replace_candidate(candidate, show, scope="series")

    assert result.errors == []
    assert result.backup is not None and result.backup.is_dir()
    assert (result.backup / "Show - 01.mkv").read_bytes() == b"old"
    assert (show / "Show - 01.mkv").read_bytes() == b"new"


def test_replace_season_pure_add_has_no_backup(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    show.mkdir(parents=True)
    candidate = tmp_path / "candidate"
    (candidate / "Season 03").mkdir(parents=True)
    (candidate / "Season 03" / "Show - 03.mkv").write_bytes(b"new")

    result = replace_candidate(candidate, show, scope="season", season=3)

    assert result.notes == [PURE_ADD_NOTE]
    assert result.backup is None
    assert (show / "Season 03" / "Show - 03.mkv").read_bytes() == b"new"


def test_promote_candidate_and_existing_destination(tmp_path: Path) -> None:
    candidate = tmp_path / "candidate"
    candidate.mkdir()
    (candidate / "Movie.mkv").write_bytes(b"v")
    destination = tmp_path / "library" / "Movie"

    dry = promote_candidate(candidate, destination, dry_run=True)
    assert dry.errors == []
    assert candidate.is_dir()
    assert not destination.exists()

    result = promote_candidate(candidate, destination)
    assert result.errors == []
    assert (destination / "Movie.mkv").is_file()

    second = tmp_path / "second"
    second.mkdir()
    with pytest.raises(ValueError, match="Destination already exists"):
        promote_candidate(second, destination)


def test_merge_candidate_skips_moves_and_collision_aborts(tmp_path: Path) -> None:
    candidate = tmp_path / "candidate"
    source = candidate / "Season 01"
    source.mkdir(parents=True)
    (source / "same.mkv").write_bytes(b"same")
    (source / "new.mkv").write_bytes(b"new")
    show = tmp_path / "show"
    destination = show / "Season 01"
    destination.mkdir(parents=True)
    (destination / "same.mkv").write_bytes(b"same")

    result = merge_candidate(candidate, show, 1, dry_run=True)
    assert result.errors == []
    assert result.notes == [MERGE_NOTE]
    assert result.moves == [(source / "new.mkv", destination / "new.mkv")]
    assert result.skipped == [destination / "same.mkv"]

    (destination / "new.mkv").write_bytes(b"different-size")
    collision = merge_candidate(candidate, show, 1)
    assert collision.errors == [
        "Destination collision with different size (1): new.mkv; merge aborted before any write"
    ]
    assert (source / "new.mkv").exists()


def test_merge_candidate_apply_moves_missing_files(tmp_path: Path) -> None:
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "new.mkv").write_bytes(b"new")
    show = tmp_path / "show"
    (show / "Season 01").mkdir(parents=True)

    result = merge_candidate(candidate, show, 1)

    assert result.errors == []
    assert (show / "Season 01" / "new.mkv").read_bytes() == b"new"


def _job(**fields: Any) -> dict[str, Any]:
    data: dict[str, Any] = {"stage": "verify", "verify_status": "passed"}
    data.update(fields)
    return data


def test_inspect_deploy_state_all_states(tmp_path: Path) -> None:
    candidate = tmp_path / "candidate"
    destination = tmp_path / "library" / "Show"
    candidate.mkdir()
    destination.mkdir(parents=True)

    intact = inspect_deploy_state(candidate, destination, job_data=_job())
    assert intact["state"] == "intact"
    assert intact["candidate_exists"] is True

    backup = destination.with_name("Show.backup-20260101-000000")
    backup.mkdir()
    destination.rmdir()
    backed_up = inspect_deploy_state(candidate, destination, job_data=_job())
    assert backed_up["state"] == "backed_up"
    assert backed_up["backups"] == [str(backup)]

    destination.mkdir()
    candidate.rmdir()
    promoted_backup = inspect_deploy_state(candidate, destination, job_data=_job())
    assert promoted_backup["state"] == "promoted"

    backup.rmdir()
    promoted = inspect_deploy_state(
        candidate,
        destination,
        job_data=_job(history=[{"task": "deploy_new", "detail": f"promoted into {destination}"}]),
    )
    assert promoted["state"] == "promoted"

    unrecorded = inspect_deploy_state(candidate, destination, job_data=_job())
    assert unrecorded["state"] == "promoted_unrecorded"

    gate_failed = inspect_deploy_state(candidate, destination, job_data=_job(verify_status=None))
    assert gate_failed["state"] == "ambiguous"

    pure_add = inspect_deploy_state(
        candidate,
        destination,
        job_data=_job(
            history=[{"task": "deploy_replace_pure_add", "detail": f"promoted into {destination}"}]
        ),
    )
    assert pure_add["state"] == "promoted_pure_add"
    assert pure_add["pure_add_history"] is True

    destination.rmdir()
    neither = inspect_deploy_state(candidate, destination, job_data=_job())
    assert neither["state"] == "ambiguous"
