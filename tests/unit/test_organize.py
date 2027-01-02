"""Tests for staging, NFO generation, organization and verification."""

from __future__ import annotations

from pathlib import Path
from typing import Any

import pytest

import media_curator.organize as organize
from media_curator import job as job_state
from media_curator.mapping import from_dict
from media_curator.media import SubtitleState
from media_curator.organize import (
    EXTRA_DIR,
    PART_SUFFIX,
    generate_mapped_episode_nfos,
    generate_nfo_content,
    organize_mapped_series,
    organize_movie,
    partial_staging_errors,
    series_directory_name,
    stage_copy,
    verify_mapped_library,
    verify_movie,
    write_episode_nfo,
)


def _episode_map(
    *,
    episode_end: int | None = None,
    original_language: str | None = "zh",
    files: list[str] | None = None,
) -> Any:
    names = files or ["Show - 01.mkv"]
    episodes: list[dict[str, object]] = []
    for index, name in enumerate(names, start=1):
        episode: dict[str, object] = {
            "file": name,
            "season": 1,
            "episode": index,
            "title": f"Episode {index}",
            "tmdb_episode_id": 400 + index,
        }
        if episode_end is not None:
            episode["episode_end"] = episode_end
        episodes.append(episode)
    series: dict[str, object] = {"title": "Show", "year": 2026, "tmdb_id": 123}
    if original_language is not None:
        series["original_language"] = original_language
    return from_dict({"series": series, "episodes": episodes})


def _write_job(path: Path, staging_root: Path) -> Path:
    data: dict[str, object] = {
        "job_id": "job-1",
        "stage": "download",
        "runtime_root": str(path.parent),
        "staging_root": str(staging_root),
        "library_root": str(path.parent / "library"),
        "notion_page_id": "page-1",
        "qbit_hash": "abc123",
    }
    job_state.save(path, data)
    return path


def test_stage_copy_copies_and_updates_job(tmp_path: Path) -> None:
    source = tmp_path / "download"
    source.mkdir()
    (source / "episode.mkv").write_bytes(b"video")
    staging = tmp_path / "staging"
    job_path = _write_job(tmp_path / "job.json", staging)

    dry = stage_copy(source, staging, dry_run=True, job_path=job_path)
    assert dry.placed == [(source / "episode.mkv", staging / "episode.mkv")]
    assert not (staging / "episode.mkv").exists()
    assert job_state.load(job_path)["stage"] == "download"

    result = stage_copy(source, staging, job_path=job_path)
    assert result.errors == []
    assert (staging / "episode.mkv").read_bytes() == b"video"
    assert job_state.load(job_path)["stage"] == "stage"


def test_stage_copy_skips_same_size_and_rejects_different_size(tmp_path: Path) -> None:
    source = tmp_path / "download"
    source.mkdir()
    (source / "episode.mkv").write_bytes(b"video")
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "episode.mkv").write_bytes(b"video")

    result = stage_copy(source, staging)
    assert result.placed == []
    assert result.skipped == [(source / "episode.mkv", staging / "episode.mkv")]

    (staging / "episode.mkv").write_bytes(b"x")
    result = stage_copy(source, staging)
    assert result.errors == [
        f"Destination exists with different size: {staging / 'episode.mkv'} "
        "(source 5, destination 1)"
    ]


def test_stage_copy_rejects_symlink_source_and_missing_source(tmp_path: Path) -> None:
    source = tmp_path / "missing"
    result = stage_copy(source, tmp_path / "staging")
    assert result.errors == [f"Source not found: {source}"]


def test_nfo_content_is_byte_stable() -> None:
    content = generate_nfo_content(title="T & U", season=1, episode=2)
    assert content == (
        '<?xml version="1.0" encoding="utf-8" standalone="yes"?>'
        "<episodedetails><title>T &amp; U</title><episode>2</episode>"
        "<season>1</season></episodedetails>"
    )
    ranged = generate_nfo_content(title="T", season=1, episode=2, episode_end=4)
    assert "<episode>2</episode><episodenumberend>4</episodenumberend>" in ranged


def test_write_episode_nfo_created_skipped_and_force(tmp_path: Path) -> None:
    video = tmp_path / "Show - 01.mkv"
    video.write_bytes(b"v")
    episode = _episode_map(episode_end=4).episodes[0]

    assert write_episode_nfo(video, episode, dry_run=True) == "created"
    assert not video.with_suffix(".nfo").exists()
    assert write_episode_nfo(video, episode) == "created"
    text = video.with_suffix(".nfo").read_text(encoding="utf-8")
    assert "<episodenumberend>4</episodenumberend>" in text
    assert write_episode_nfo(video, episode) == "skipped"
    assert write_episode_nfo(video, episode, force=True) == "updated"


def test_generate_mapped_episode_nfos_reports_actions(tmp_path: Path) -> None:
    video = tmp_path / "Show - 01.mkv"
    video.write_bytes(b"v")
    episode_map = _episode_map()

    dry = generate_mapped_episode_nfos(tmp_path, episode_map, dry_run=True)
    assert dry.created == [video.with_suffix(".nfo")]
    assert not video.with_suffix(".nfo").exists()

    created = generate_mapped_episode_nfos(tmp_path, episode_map)
    assert created.created == [video.with_suffix(".nfo")]
    skipped = generate_mapped_episode_nfos(tmp_path, episode_map)
    assert skipped.skipped == [video.with_suffix(".nfo")]
    missing = generate_mapped_episode_nfos(tmp_path, _episode_map(files=["missing.mkv"]))
    assert missing.errors and "missing.mkv" in missing.errors[0]


def test_organize_mapped_series_apply_places_video_nfo_subtitles_extras(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(
        organize, "subtitle_track_state", lambda _p: SubtitleState("uninferable", "no tag evidence")
    )
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    (staging / "Show - 01.cht.srt").write_bytes(b"sub")
    (staging / "poster.jpg").write_bytes(b"art")
    (staging / "notes.txt").write_bytes(b"extra")
    library = tmp_path / "library"
    episode_map = _episode_map()

    dry = organize_mapped_series(staging, library, episode_map, dry_run=True)
    assert dry.errors == []
    assert not (library / series_directory_name(episode_map.series)).exists()

    result = organize_mapped_series(staging, library, episode_map)
    series_dir = library / "Show"
    assert result.errors == []
    assert (series_dir / "Season 01" / "Show - 01.mkv").read_bytes() == b"video"
    assert (series_dir / "Season 01" / "Show - 01.nfo").is_file()
    assert (series_dir / "Season 01" / "Show - 01.zh-hant.srt").is_file()
    assert (series_dir / "poster.jpg").is_file()
    assert (series_dir / EXTRA_DIR / "Season 01" / "notes.txt").is_file()
    assert result.subtitle_states == [(series_dir / "Season 01" / "Show - 01.mkv", "verified")]


def test_organize_series_extra_video_lands_in_extra_without_nfo(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    (staging / "Extras").mkdir(parents=True)
    (staging / "Show - 01.mkv").write_bytes(b"video")
    (staging / "Extras" / "NCOP01.mkv").write_bytes(b"junk")
    library = tmp_path / "library"
    episode_map = from_dict(
        {
            "series": {"title": "Show"},
            "episodes": [
                {"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"},
                {"file": "Extras/NCOP01.mkv", "extra": True},
            ],
        }
    )

    result = organize_mapped_series(staging, library, episode_map)
    series_dir = library / "Show"

    assert result.errors == []
    assert (series_dir / "Season 01" / "Show - 01.mkv").is_file()
    assert (series_dir / EXTRA_DIR / "Season 01" / "Extras" / "NCOP01.mkv").read_bytes() == b"junk"
    assert not (series_dir / "Season 01" / "NCOP01.mkv").exists()
    assert not (series_dir / EXTRA_DIR / "Season 01" / "Extras" / "NCOP01.nfo").exists()
    verify = verify_mapped_library(series_dir, episode_map)
    assert verify.errors == []
    assert len(verify.checked) == 1
    nfo_root = tmp_path / "nfo"
    (nfo_root / "Extras").mkdir(parents=True)
    (nfo_root / "Show - 01.mkv").write_bytes(b"video")
    (nfo_root / "Extras" / "NCOP01.mkv").write_bytes(b"junk")
    nfos = generate_mapped_episode_nfos(nfo_root, episode_map)
    assert nfos.errors == []
    assert nfos.created == [nfo_root / "Show - 01.nfo"]
    assert all("NCOP" not in str(path) for path in nfos.created + nfos.updated)


def test_organize_series_extra_season_attribution_cases(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    (staging / "SPs").mkdir(parents=True)
    (staging / "Show - 01.mkv").write_bytes(b"video1")
    (staging / "Show - 02.mkv").write_bytes(b"video2")
    (staging / "SPs" / "NCOP.mkv").write_bytes(b"junk")
    (staging / "notes.txt").write_bytes(b"text")
    library = tmp_path / "library"
    episode_map = from_dict(
        {
            "series": {"title": "Show"},
            "episodes": [
                {"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"},
                {"file": "Show - 02.mkv", "season": 2, "episode": 1, "title": "Two"},
                {"file": "SPs/NCOP.mkv", "extra": True, "season": 2},
            ],
        }
    )

    result = organize_mapped_series(staging, library, episode_map)
    series_dir = library / "Show"

    assert result.errors == []
    assert (series_dir / EXTRA_DIR / "Season 02" / "SPs" / "NCOP.mkv").is_file()
    assert (series_dir / EXTRA_DIR / "notes.txt").is_file()
    assert not (series_dir / EXTRA_DIR / "Season 01").exists()


def test_organize_series_part_file_blocks_before_any_move(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    (staging / f"Show - 01.mkv{PART_SUFFIX}").write_bytes(b"partial")
    library = tmp_path / "library"

    result = organize_mapped_series(staging, library, _episode_map())

    assert result.files_placed == []
    assert result.errors
    assert "Partial staging file blocks organize: Show - 01.mkv.part" in result.errors[0]
    assert "inspect it, then delete it" in result.errors[0]
    assert (staging / "Show - 01.mkv").exists()


def test_organize_series_unmapped_video_blocks(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    (staging / "stray.mkv").write_bytes(b"video")
    result = organize_mapped_series(staging, tmp_path / "library", _episode_map())
    assert result.files_placed == []
    assert result.errors == [
        "Unmapped video blocks organize: stray.mkv. "
        "Add every video to the episode map or remove it from staging; "
        "only mapped videos are touched."
    ]


def test_organize_series_repairs_already_placed_episode(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    library = tmp_path / "library"
    existing = library / "Show" / "Season 01"
    existing.mkdir(parents=True)
    (existing / "Show - 01.mkv").write_bytes(b"video")

    result = organize_mapped_series(staging, library, _episode_map())

    assert result.files_placed == []
    assert result.already_placed == [(staging / "Show - 01.mkv", existing / "Show - 01.mkv")]
    assert result.errors == []
    assert (existing / "Show - 01.nfo").is_file()


def test_organize_movie_places_video_artwork_and_extras(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Movie.mkv").write_bytes(b"m")
    (staging / "trailer.mkv").write_bytes(b"t")
    (staging / "poster.jpg").write_bytes(b"art")
    (staging / "Movie.en.srt").write_bytes(b"sub")
    library = tmp_path / "library"

    result = organize_movie(staging, library, "Movie (2026)", main_video="Movie.mkv", dry_run=True)
    assert result.errors == []
    assert result.extra_videos == ["trailer.mkv"]
    assert not (library / "Movie (2026)").exists()

    applied = organize_movie(staging, library, "Movie (2026)", main_video="Movie.mkv")
    movie_dir = library / "Movie (2026)"
    assert applied.errors == []
    assert (movie_dir / "Movie.mkv").is_file()
    assert (movie_dir / "poster.jpg").is_file()
    assert (movie_dir / EXTRA_DIR / "trailer.mkv").is_file()
    assert (movie_dir / "Movie.en.srt").is_file()


def test_organize_movie_moves_unpaired_subtitles_to_extra_and_warns_subs(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    (staging / "subs").mkdir(parents=True)
    (staging / "Movie.mkv").write_bytes(b"m")
    (staging / "Movie.en.srt").write_bytes(b"sub")
    (staging / "Orphan.zh-hant.srt").write_bytes(b"o")
    (staging / "subs" / "pending.ass").write_bytes(b"p")
    library = tmp_path / "library"

    result = organize_movie(staging, library, "Movie (2026)")
    movie_dir = library / "Movie (2026)"

    assert result.errors == []
    assert result.subtitles_unpaired == [staging / "Orphan.zh-hant.srt"]
    assert result.extras_subtitles == [
        (staging / "Orphan.zh-hant.srt", movie_dir / EXTRA_DIR / "Orphan.zh-hant.srt")
    ]
    assert (movie_dir / EXTRA_DIR / "Orphan.zh-hant.srt").read_bytes() == b"o"
    assert not (movie_dir / "Orphan.zh-hant.srt").exists()
    assert result.warnings == ["1 files under subs/ await task subtitles"]
    assert (staging / "subs" / "pending.ass").is_file()
    assert not (movie_dir / EXTRA_DIR / "subs").exists()


def test_organize_series_warns_files_under_subs_without_moving_them(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    (staging / "subs").mkdir(parents=True)
    (staging / "Show - 01.mkv").write_bytes(b"video")
    (staging / "subs" / "pending.ass").write_bytes(b"p")
    library = tmp_path / "library"

    result = organize_mapped_series(staging, library, _episode_map())

    assert result.errors == []
    assert result.warnings == ["1 files under subs/ await task subtitles"]
    assert (staging / "subs" / "pending.ass").is_file()
    assert not (library / "Show" / EXTRA_DIR / "subs").exists()


def test_organize_movie_folder_name_and_ambiguity_errors(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "one.mkv").write_bytes(b"1")
    (staging / "two.mkv").write_bytes(b"2")

    bad = organize_movie(staging, tmp_path / "library", "../bad")
    assert bad.errors == ["Invalid folder name: '../bad'"]

    ambiguous = organize_movie(staging, tmp_path / "library", "Movie")
    assert ambiguous.errors
    assert "Multiple videos found and no main video was designated" in ambiguous.errors[0]
    assert "--main-video" in ambiguous.errors[0]


def test_verify_mapped_library_checks_nfo_numbers(tmp_path: Path) -> None:
    candidate = tmp_path / "Show"
    season = candidate / "Season 01"
    season.mkdir(parents=True)
    (season / "Show - 01.mkv").write_bytes(b"video")
    (season / "Show - 01.nfo").write_text(
        "<episodedetails><title>Episode 1</title><season>1</season>"
        "<episode>99</episode></episodedetails>",
        encoding="utf-8",
    )
    result = verify_mapped_library(candidate, _episode_map())
    assert result.errors
    assert any("episode='99'" in error for error in result.errors)
    assert any("tmdb episode id" in error for error in result.errors)


def test_verify_mapped_library_accepts_organized_tree(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    library = tmp_path / "library"
    episode_map = _episode_map(episode_end=2)
    organize_mapped_series(staging, library, episode_map)
    candidate = library / series_directory_name(episode_map.series)
    result = verify_mapped_library(candidate, episode_map)
    assert result.errors == []
    assert len(result.checked) == 1


def test_verify_movie_states(tmp_path: Path) -> None:
    library = tmp_path / "library"
    movie = library / "Movie (2026)"
    movie.mkdir(parents=True)
    (movie / "Movie.mkv").write_bytes(b"v")

    ok = verify_movie(library, "Movie (2026)")
    assert ok.errors == []
    assert ok.checked == [str(movie / "Movie.mkv")]

    missing = verify_movie(library, "Other")
    assert missing.errors == [f"Missing movie folder: {library / 'Other'}"]

    (movie / "Extra.mkv").write_bytes(b"v")
    count = verify_movie(library, "Movie (2026)")
    assert count.errors == ["Expected exactly one movie video, found 2"]

    invalid = verify_movie(library, "bad/name")
    assert invalid.errors == ["Invalid folder name: 'bad/name'"]


def test_partial_staging_errors_lists_part_files(tmp_path: Path) -> None:
    (tmp_path / "sub").mkdir()
    part = tmp_path / "sub" / "a.mkv.part"
    part.write_bytes(b"x")
    errors = partial_staging_errors(tmp_path)
    assert errors and "sub/a.mkv.part" in errors[0]
