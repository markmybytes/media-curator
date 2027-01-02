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

    (candidate / "EXTRA").mkdir()
    (candidate / "EXTRA" / "menu.mkv").write_bytes(b"menu")

    result = replace_candidate(candidate, show, scope="season", season=3)

    assert result.notes == [PURE_ADD_NOTE]
    assert result.backup is None
    assert (show / "Season 03" / "Show - 03.mkv").read_bytes() == b"new"
    assert (show / "EXTRA" / "menu.mkv").read_bytes() == b"menu"


def test_replace_season_carries_extras_and_skips_existing(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    season = show / "Season 02"
    season.mkdir(parents=True)
    (season / "Show - 02.mkv").write_bytes(b"old")
    target_extra = show / "EXTRA" / "sub" / "existing.txt"
    target_extra.parent.mkdir(parents=True)
    target_extra.write_bytes(b"keep")
    candidate = tmp_path / "candidate"
    (candidate / "Season 02").mkdir(parents=True)
    (candidate / "Season 02" / "Show - 02.mkv").write_bytes(b"new")
    carried_src = candidate / "EXTRA" / "sub" / "NCOP.mkv"
    carried_src.parent.mkdir(parents=True)
    carried_src.write_bytes(b"junk")
    collision_src = candidate / "EXTRA" / "sub" / "existing.txt"
    collision_src.write_bytes(b"replace-me")
    carried_dst = show / "EXTRA" / "sub" / "NCOP.mkv"

    dry = replace_candidate(candidate, show, scope="season", season=2, dry_run=True)

    assert dry.errors == []
    assert dry.extras == [(carried_src, carried_dst)]
    assert dry.extras_skipped == [target_extra]
    assert carried_src.exists()
    assert not carried_dst.exists()

    result = replace_candidate(candidate, show, scope="season", season=2)

    assert result.errors == []
    assert result.extras == [(carried_src, carried_dst)]
    assert result.extras_skipped == [target_extra]
    assert carried_dst.read_bytes() == b"junk"
    assert not carried_src.exists()
    assert target_extra.read_bytes() == b"keep"
    assert collision_src.read_bytes() == b"replace-me"


def test_replace_season_swaps_season_extras_with_backup_and_carries_show_level(
    tmp_path: Path,
) -> None:
    show = tmp_path / "library" / "Show"
    season = show / "Season 02"
    season.mkdir(parents=True)
    (season / "Show - 02.mkv").write_bytes(b"old")
    old_extra = show / "EXTRA" / "Season 02" / "SPs" / "NCOP.mkv"
    old_extra.parent.mkdir(parents=True)
    old_extra.write_bytes(b"old-extra")
    old_only = show / "EXTRA" / "Season 02" / "old-only.txt"
    old_only.write_bytes(b"old-only")
    show_level_target = show / "EXTRA" / "existing.txt"
    show_level_target.write_bytes(b"keep")
    candidate = tmp_path / "candidate"
    (candidate / "Season 02").mkdir(parents=True)
    (candidate / "Season 02" / "Show - 02.mkv").write_bytes(b"new")
    new_extra = candidate / "EXTRA" / "Season 02" / "SPs" / "NCOP.mkv"
    new_extra.parent.mkdir(parents=True)
    new_extra.write_bytes(b"new-extra")
    show_level_src = candidate / "EXTRA" / "notes.txt"
    show_level_src.write_bytes(b"notes")

    dry = replace_candidate(candidate, show, scope="season", season=2, dry_run=True)

    assert dry.errors == []
    assert dry.extras_backup is not None
    assert dry.extras_backup.name.startswith("Season 02.backup-")
    assert (new_extra, show / "EXTRA" / "Season 02" / "SPs" / "NCOP.mkv") in dry.extras
    assert (show_level_src, show / "EXTRA" / "notes.txt") in dry.extras
    assert old_extra.exists()
    assert not dry.extras_backup.exists()

    result = replace_candidate(candidate, show, scope="season", season=2)

    assert result.errors == []
    assert result.extras_backup is not None and result.extras_backup.is_dir()
    assert (result.extras_backup / "SPs" / "NCOP.mkv").read_bytes() == b"old-extra"
    assert (result.extras_backup / "old-only.txt").read_bytes() == b"old-only"
    assert (show / "EXTRA" / "Season 02" / "SPs" / "NCOP.mkv").read_bytes() == b"new-extra"
    assert not (show / "EXTRA" / "Season 02" / "old-only.txt").exists()
    assert (show / "EXTRA" / "notes.txt").read_bytes() == b"notes"


def test_replace_season_pure_add_creates_season_extras_and_carries_show_level(
    tmp_path: Path,
) -> None:
    show = tmp_path / "library" / "Show"
    show.mkdir(parents=True)
    candidate = tmp_path / "candidate"
    (candidate / "Season 03").mkdir(parents=True)
    (candidate / "Season 03" / "Show - 03.mkv").write_bytes(b"new")
    season_extra = candidate / "EXTRA" / "Season 03" / "SPs" / "NCOP.mkv"
    season_extra.parent.mkdir(parents=True)
    season_extra.write_bytes(b"extra")
    show_extra = candidate / "EXTRA" / "menu.mkv"
    show_extra.write_bytes(b"menu")

    dry = replace_candidate(candidate, show, scope="season", season=3, dry_run=True)
    assert dry.errors == []
    assert dry.extras_backup is None
    assert (
        season_extra,
        show / "EXTRA" / "Season 03" / "SPs" / "NCOP.mkv",
    ) in dry.extras
    assert (show_extra, show / "EXTRA" / "menu.mkv") in dry.extras

    result = replace_candidate(candidate, show, scope="season", season=3)

    assert result.errors == []
    assert result.extras_backup is None
    assert (show / "EXTRA" / "Season 03" / "SPs" / "NCOP.mkv").read_bytes() == b"extra"
    assert (show / "EXTRA" / "menu.mkv").read_bytes() == b"menu"


def test_merge_season_extras_skip_existing_and_move_new(tmp_path: Path) -> None:
    candidate = tmp_path / "candidate"
    (candidate / "Season 02").mkdir(parents=True)
    (candidate / "Season 02" / "Show - 02.mkv").write_bytes(b"new")
    candidate_extra = candidate / "EXTRA" / "Season 02" / "NCOP.mkv"
    candidate_extra.parent.mkdir(parents=True)
    candidate_extra.write_bytes(b"candidate")
    new_extra = candidate / "EXTRA" / "Season 02" / "new.txt"
    new_extra.write_bytes(b"new")
    show = tmp_path / "show"
    (show / "Season 02").mkdir(parents=True)
    taken = show / "EXTRA" / "Season 02" / "NCOP.mkv"
    taken.parent.mkdir(parents=True)
    taken.write_bytes(b"existing")

    result = merge_candidate(candidate, show, 2)

    assert result.errors == []
    assert not list((show / "EXTRA").glob("*.backup-*"))
    assert result.extras == [(new_extra, show / "EXTRA" / "Season 02" / "new.txt")]
    assert result.extras_skipped == [taken]
    assert taken.read_bytes() == b"existing"
    assert (show / "EXTRA" / "Season 02" / "new.txt").read_bytes() == b"new"
    assert candidate_extra.exists()


def test_pure_add_matches_unpadded_show_season_and_extra_padding(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    (show / "Season 1").mkdir(parents=True)
    candidate = tmp_path / "candidate"
    (candidate / "Season 02").mkdir(parents=True)
    (candidate / "Season 02" / "Show - 02.mkv").write_bytes(b"video")
    extra = candidate / "EXTRA" / "Season 02" / "SPs" / "NCOP.mkv"
    extra.parent.mkdir(parents=True)
    extra.write_bytes(b"extra")

    result = replace_candidate(candidate, show, scope="season", season=2)

    assert result.errors == []
    assert (show / "Season 2" / "Show - 02.mkv").read_bytes() == b"video"
    assert not (show / "Season 02").exists()
    assert (show / "EXTRA" / "Season 2" / "SPs" / "NCOP.mkv").read_bytes() == b"extra"
    assert not (show / "EXTRA" / "Season 02").exists()


def test_pure_add_matches_padded_show_season_and_extra_padding(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    (show / "Season 01").mkdir(parents=True)
    candidate = tmp_path / "candidate"
    (candidate / "Season 02").mkdir(parents=True)
    (candidate / "Season 02" / "Show - 02.mkv").write_bytes(b"video")
    extra = candidate / "EXTRA" / "Season 02" / "NCOP.mkv"
    extra.parent.mkdir(parents=True)
    extra.write_bytes(b"extra")

    result = replace_candidate(candidate, show, scope="season", season=2)

    assert result.errors == []
    assert (show / "Season 02" / "Show - 02.mkv").read_bytes() == b"video"
    assert (show / "EXTRA" / "Season 02" / "NCOP.mkv").read_bytes() == b"extra"


def test_pure_add_without_existing_seasons_uses_padded_default(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    show.mkdir(parents=True)
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "Show - 01.mkv").write_bytes(b"video")

    result = replace_candidate(candidate, show, scope="season", season=1)

    assert result.errors == []
    assert (show / "Season 01" / "Show - 01.mkv").read_bytes() == b"video"


def test_pure_add_padding_tie_uses_sorted_first_season_dir(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    (show / "Season 1").mkdir(parents=True)
    (show / "Season 02").mkdir(parents=True)
    candidate = tmp_path / "candidate"
    (candidate / "Season 03").mkdir(parents=True)
    (candidate / "Season 03" / "Show - 03.mkv").write_bytes(b"video")

    result = replace_candidate(candidate, show, scope="season", season=3)

    assert result.errors == []
    assert (show / "Season 03" / "Show - 03.mkv").read_bytes() == b"video"


def test_replace_and_merge_follow_unpadded_show_extra_padding(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    (show / "Season 1").mkdir(parents=True)
    (show / "Season 1" / "Show - 01.mkv").write_bytes(b"old")
    old_extra = show / "EXTRA" / "Season 1" / "NCOP.mkv"
    old_extra.parent.mkdir(parents=True)
    old_extra.write_bytes(b"old-extra")
    candidate = tmp_path / "candidate"
    (candidate / "Season 1").mkdir(parents=True)
    (candidate / "Season 1" / "Show - 01.mkv").write_bytes(b"new")
    new_extra = candidate / "EXTRA" / "Season 01" / "NCOP.mkv"
    new_extra.parent.mkdir(parents=True)
    new_extra.write_bytes(b"new-extra")

    result = replace_candidate(candidate, show, scope="season", season=1)

    assert result.errors == []
    assert result.extras_backup is not None
    assert result.extras_backup.name.startswith("Season 1.backup-")
    assert (result.extras_backup / "NCOP.mkv").read_bytes() == b"old-extra"
    assert (show / "EXTRA" / "Season 1" / "NCOP.mkv").read_bytes() == b"new-extra"
    assert not (show / "EXTRA" / "Season 01").exists()

    merge_candidate_root = tmp_path / "merge-candidate"
    (merge_candidate_root / "Season 1").mkdir(parents=True)
    (merge_candidate_root / "Season 1" / "new.mkv").write_bytes(b"new-file")
    merge_extra = merge_candidate_root / "EXTRA" / "Season 01" / "added.txt"
    merge_extra.parent.mkdir(parents=True)
    merge_extra.write_bytes(b"added")
    merged = merge_candidate(merge_candidate_root, show, 1)

    assert merged.errors == []
    assert (show / "EXTRA" / "Season 1" / "added.txt").read_bytes() == b"added"
    assert not (show / "EXTRA" / "Season 01").exists()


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


def test_merge_carries_extras_skips_collisions_and_plans_dry_run(tmp_path: Path) -> None:
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "new.mkv").write_bytes(b"new")
    carried_src = candidate / "EXTRA" / "NCOP.mkv"
    carried_src.parent.mkdir(parents=True)
    carried_src.write_bytes(b"junk")
    collision_src = candidate / "EXTRA" / "taken.txt"
    collision_src.write_bytes(b"candidate")
    show = tmp_path / "show"
    (show / "Season 01").mkdir(parents=True)
    taken = show / "EXTRA" / "taken.txt"
    taken.parent.mkdir(parents=True)
    taken.write_bytes(b"existing")
    carried_dst = show / "EXTRA" / "NCOP.mkv"

    dry = merge_candidate(candidate, show, 1, dry_run=True)

    assert dry.errors == []
    assert dry.extras == [(carried_src, carried_dst)]
    assert dry.extras_skipped == [taken]
    assert carried_src.exists()
    assert not carried_dst.exists()

    result = merge_candidate(candidate, show, 1)

    assert result.errors == []
    assert result.extras == [(carried_src, carried_dst)]
    assert result.extras_skipped == [taken]
    assert carried_dst.read_bytes() == b"junk"
    assert not carried_src.exists()
    assert taken.read_bytes() == b"existing"
    assert collision_src.read_bytes() == b"candidate"


def _stub_nfo(title: str, season: int, episode: int) -> str:
    return (
        "<episodedetails>"
        f"<title>{title}</title><episode>{episode}</episode><season>{season}</season>"
        "</episodedetails>"
    )


def _rich_nfo(title: str, season: int, episode: int, plot: str) -> str:
    return (
        "<episodedetails>"
        f"<title>{title}</title><season>{season}</season><episode>{episode}</episode>"
        f"<plot>{plot}</plot>"
        "</episodedetails>"
    )


def test_replace_season_inherits_rich_target_nfo_over_candidate_stub(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    season = show / "Season 01"
    season.mkdir(parents=True)
    (season / "Show - 01.mkv").write_bytes(b"old")
    target_nfo = season / "Show - 01.nfo"
    target_nfo.write_text(_rich_nfo("TMM Title", 1, 1, "rich target plot"), encoding="utf-8")
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "Show - 01.mkv").write_bytes(b"new")
    candidate_nfo = candidate / "Season 01" / "Show - 01.nfo"
    candidate_nfo.write_text(_stub_nfo("Stub Title", 1, 1), encoding="utf-8")

    dry = replace_candidate(candidate, show, scope="season", season=1, dry_run=True)

    assert dry.errors == []
    assert dry.inherited_overwrites == [(target_nfo, candidate_nfo)]
    assert "Stub Title" in candidate_nfo.read_text(encoding="utf-8")

    result = replace_candidate(candidate, show, scope="season", season=1)

    assert result.errors == []
    assert result.inherited_overwrites == [(target_nfo, candidate_nfo)]
    final = (show / "Season 01" / "Show - 01.nfo").read_text(encoding="utf-8")
    assert "rich target plot" in final


def test_replace_season_both_stub_keeps_candidate_nfo(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    season = show / "Season 01"
    season.mkdir(parents=True)
    (season / "Show - 01.mkv").write_bytes(b"old")
    (season / "Show - 01.nfo").write_text(_stub_nfo("Old", 1, 1), encoding="utf-8")
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "Show - 01.mkv").write_bytes(b"new")
    (candidate / "Season 01" / "Show - 01.nfo").write_text(_stub_nfo("New", 1, 1), encoding="utf-8")

    result = replace_candidate(candidate, show, scope="season", season=1)

    assert result.errors == []
    assert result.inherited_overwrites == []
    final = (show / "Season 01" / "Show - 01.nfo").read_text(encoding="utf-8")
    assert "New" in final


def test_replace_season_candidate_rich_kept_over_target_stub(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    season = show / "Season 01"
    season.mkdir(parents=True)
    (season / "Show - 01.mkv").write_bytes(b"old")
    (season / "Show - 01.nfo").write_text(_stub_nfo("Target Stub", 1, 1), encoding="utf-8")
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "Show - 01.mkv").write_bytes(b"new")
    (candidate / "Season 01" / "Show - 01.nfo").write_text(
        _rich_nfo("Candidate Rich", 1, 1, "candidate plot"), encoding="utf-8"
    )

    result = replace_candidate(candidate, show, scope="season", season=1)

    assert result.errors == []
    assert result.inherited_overwrites == []
    final = (show / "Season 01" / "Show - 01.nfo").read_text(encoding="utf-8")
    assert "candidate plot" in final


def test_merge_skips_candidate_nfo_when_episode_exists_at_destination(tmp_path: Path) -> None:
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "Show - 01.mkv").write_bytes(b"video")
    candidate_nfo = candidate / "Season 01" / "Show - 01.nfo"
    candidate_nfo.write_text(_stub_nfo("Candidate", 1, 1), encoding="utf-8")
    show = tmp_path / "show"
    destination = show / "Season 01"
    destination.mkdir(parents=True)
    target_nfo = destination / "Show - 01 (TMM).nfo"
    target_nfo.write_text(_rich_nfo("Library", 1, 1, "library plot"), encoding="utf-8")

    result = merge_candidate(candidate, show, 1)

    assert result.errors == []
    assert result.skipped == [target_nfo]
    assert result.collisions == []
    assert candidate_nfo.is_file()
    assert "library plot" in target_nfo.read_text(encoding="utf-8")
    assert not (destination / "Show - 01.nfo").exists()
    assert (destination / "Show - 01.mkv").is_file()


def test_replace_nfo_parse_failure_is_tolerated_and_noted(tmp_path: Path) -> None:
    show = tmp_path / "library" / "Show"
    season = show / "Season 01"
    season.mkdir(parents=True)
    (season / "Show - 01.mkv").write_bytes(b"old")
    (season / "Show - 01.nfo").write_text("<episodedetails><title>Broken", encoding="utf-8")
    candidate = tmp_path / "candidate"
    (candidate / "Season 01").mkdir(parents=True)
    (candidate / "Season 01" / "Show - 01.mkv").write_bytes(b"new")
    (candidate / "Season 01" / "Show - 01.nfo").write_text(
        _stub_nfo("Candidate", 1, 1), encoding="utf-8"
    )

    result = replace_candidate(candidate, show, scope="season", season=1)

    assert result.errors == []
    assert result.inherited_overwrites == []
    assert any("Unparseable NFO ignored" in note for note in result.notes)
    final = (show / "Season 01" / "Show - 01.nfo").read_text(encoding="utf-8")
    assert "Candidate" in final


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
