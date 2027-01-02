"""Tests for subtitle naming, placement and rename plans."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from media_curator.mapping import from_dict
from media_curator.subtitles import (
    apply_subtitle_renames,
    normalize_locale_token,
    normalized_subtitle_name,
    normalized_subtitle_name_with_notes,
    pairs_with_stem,
    place_movie_subtitles,
    place_staged_subtitles,
    resolve_subtitle_locale,
)


def _mapping() -> Any:
    return from_dict(
        {
            "series": {"title": "Show", "year": 2026, "tmdb_id": 123, "original_language": "zh"},
            "episodes": [
                {"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"},
            ],
        }
    )


def test_locale_normalization_and_pairing() -> None:
    assert normalize_locale_token("CHT") == "zh-hant"
    assert normalize_locale_token("eng") == "en"
    assert normalize_locale_token("zh-TW") == "zh-tw"
    assert pairs_with_stem(Path("Show - 01.zh-hant.srt"), "Show - 01")
    assert not pairs_with_stem(Path("Other.srt"), "Show - 01")


def test_resolve_subtitle_locale_rules() -> None:
    assert resolve_subtitle_locale(["zh-hant"], original_language="zh") == (
        "zh-hant",
        ["native_only_possible_sdh"],
    )
    assert resolve_subtitle_locale(["en", "zh-hant"], original_language="zh") == ("en", [])
    assert resolve_subtitle_locale(["zh-cn", "zh-tw"], original_language=None) == ("zh-hant", [])
    assert resolve_subtitle_locale(["en", "ja"], original_language=None) == (
        "en",
        ["ambiguous_multi_language"],
    )


def test_normalized_subtitle_name_keeps_flags_rightmost() -> None:
    name, notes = normalized_subtitle_name_with_notes(
        Path("Show - 01.cht.sdh.srt"), "Show - 01", "zh"
    )
    assert name == "Show - 01.zh-hant.sdh.srt"
    assert notes == ["native_only_possible_sdh"]
    assert normalized_subtitle_name(Path("Show - 01.en.srt"), "Show - 01") == "Show - 01.en.srt"


def test_place_staged_subtitles_dry_run_and_apply(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.mkv").write_bytes(b"video")
    (staging / "Show - 01.cht.srt").write_bytes(b"s1")
    (staging / "Show - 01.zh-hant.srt").write_bytes(b"s2")
    candidate = tmp_path / "candidate"

    result = place_staged_subtitles(staging, candidate, _mapping(), dry_run=True)

    dest = candidate / "Season 01" / "Show - 01.zh-hant.srt"
    assert result.placed == [(staging / "Show - 01.cht.srt", dest)]
    assert result.skipped == [staging / "Show - 01.zh-hant.srt"]
    assert result.subtitle_collisions == [
        {
            "video": dest.with_name("Show - 01.mkv"),
            "sources": [staging / "Show - 01.cht.srt", staging / "Show - 01.zh-hant.srt"],
            "normalized": "Show - 01.zh-hant.srt",
        }
    ]
    assert result.errors == []
    assert not dest.exists()

    applied = place_staged_subtitles(staging, candidate, _mapping())
    assert applied.errors == []
    assert dest.read_bytes() == b"s1"


def test_place_staged_subtitles_extra_entry_uses_season_grammar(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    (staging / "Extras").mkdir(parents=True)
    (staging / "Extras" / "NCOP.mkv").write_bytes(b"video")
    (staging / "Extras" / "NCOP.en.srt").write_bytes(b"sub")
    candidate = tmp_path / "candidate"
    mapping = from_dict(
        {
            "series": {"title": "Show"},
            "episodes": [
                {"file": "Show - 01.mkv", "season": 1, "episode": 1, "title": "One"},
                {"file": "Extras/NCOP.mkv", "extra": True, "season": 2},
            ],
        }
    )

    result = place_staged_subtitles(staging, candidate, mapping)

    dest = candidate / "EXTRA" / "Season 02" / "Extras" / "NCOP.en.srt"
    assert result.errors == []
    assert result.placed == [(staging / "Extras" / "NCOP.en.srt", dest)]
    assert dest.is_file()


def test_place_movie_subtitles_validates_movie_folder(tmp_path: Path) -> None:
    missing = place_movie_subtitles(tmp_path, tmp_path / "Absent")
    assert missing.errors == [f"Missing movie folder: {(tmp_path / 'Absent').resolve()}"]

    movie = tmp_path / "library" / "Movie (2026)"
    movie.mkdir(parents=True)
    (movie / "Movie.mkv").write_bytes(b"v")
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Movie.en.zh.srt").write_bytes(b"sub")

    result = place_movie_subtitles(staging, movie, dry_run=True)
    assert result.placed == [(staging / "Movie.en.zh.srt", movie / "Movie.en.srt")]
    assert result.subtitle_locale_notes == [
        {"video": movie / "Movie.mkv", "note": "ambiguous_multi_language"}
    ]


def test_apply_subtitle_renames_validates_all_or_nothing(tmp_path: Path) -> None:
    staging = tmp_path / "staging"
    staging.mkdir()
    (staging / "Show - 01.cht.srt").write_bytes(b"s")
    (staging / "Existing.srt").write_bytes(b"e")

    planned = apply_subtitle_renames(
        staging,
        [{"file": "Show - 01.cht.srt", "to": "Show - 01.zh-hant.srt"}],
        dry_run=True,
    )
    assert planned["renamed"] == [
        {
            "source": str((staging / "Show - 01.cht.srt").resolve()),
            "destination": str((staging / "Show - 01.zh-hant.srt").resolve()),
        }
    ]
    assert not (staging / "Show - 01.zh-hant.srt").exists()

    batch = apply_subtitle_renames(
        staging,
        [
            {"file": "Show - 01.cht.srt", "to": "Show - 01.zh-hant.srt"},
            {"file": "missing.srt", "to": "x.srt"},
        ],
    )
    assert batch["renamed"] == []
    assert batch["errors"] == ["renames[1].file not found: missing.srt"]
    assert (staging / "Show - 01.cht.srt").exists()

    collision = apply_subtitle_renames(
        staging, [{"file": "Show - 01.cht.srt", "to": "existing.srt"}]
    )
    assert collision["errors"] == ["renames[0].to collides with existing sibling: Existing.srt"]

    unchanged = apply_subtitle_renames(
        staging, [{"file": "Show - 01.cht.srt", "to": "Show - 01.cht.srt"}]
    )
    assert unchanged["errors"] == ["renames[0].to is unchanged: 'Show - 01.cht.srt'"]
