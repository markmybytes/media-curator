"""Tests for read-only tree diffing."""

from __future__ import annotations

from pathlib import Path

from media_curator.inspect_diff import diff_trees


def _make(root: Path, files: dict[str, int]) -> Path:
    root.mkdir(parents=True, exist_ok=True)
    for rel, size in files.items():
        target = root / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(b"x" * size)
    return root


def _entry(result: dict[str, object], path: str) -> dict[str, object]:
    files = result["files"]
    assert isinstance(files, list)
    for item in files:
        assert isinstance(item, dict)
        if item["path"] == path:
            return item
    raise AssertionError(f"missing entry {path}")


def test_identical_trees_are_duplicate_with_roles(tmp_path: Path) -> None:
    files = {
        "Show S01E01.mkv": 100,
        "Show S01E01.srt": 10,
        "Show S01E01.nfo": 5,
        "poster.jpg": 20,
        "notes.txt": 3,
    }
    result = diff_trees(_make(tmp_path / "a", files), _make(tmp_path / "b", files))
    assert result["verdict"] == "duplicate"
    assert _entry(result, "Show S01E01.mkv")["role"] == "video"
    assert _entry(result, "Show S01E01.srt")["role"] == "subtitle"
    assert _entry(result, "Show S01E01.nfo")["role"] == "nfo"
    assert _entry(result, "poster.jpg")["role"] == "artwork"
    assert _entry(result, "notes.txt")["role"] == "other"


def test_size_difference_vs_extra_main_video_verdicts(tmp_path: Path) -> None:
    a = _make(tmp_path / "a", {"Show S01E01.mkv": 100})
    b = _make(tmp_path / "b", {"Show S01E01.mkv": 200})
    result = diff_trees(a, b)
    assert result["verdict"] == "different_release"
    entry = _entry(result, "Show S01E01.mkv")
    assert entry["status"] == "diff"

    wide = _make(tmp_path / "wide", {"Show S01E01.mkv": 100, "Show S01E02.mkv": 100})
    narrow = _make(tmp_path / "narrow", {"Show S01E01.mkv": 100})
    assert diff_trees(wide, narrow)["verdict"] == "superset"
    assert diff_trees(narrow, wide)["verdict"] == "subset"


def test_disjoint_main_videos_are_incomparable_and_non_video_ignored(tmp_path: Path) -> None:
    a = _make(tmp_path / "a", {"Show S01E01.mkv": 100})
    b = _make(tmp_path / "b", {"Show S02E01.mkv": 100})
    result = diff_trees(a, b)
    assert result["verdict"] == "incomparable"
    assert _entry(result, "Show S01E01.mkv")["status"] == "only_a"
    assert _entry(result, "Show S02E01.mkv")["status"] == "only_b"

    same_video = _make(tmp_path / "sv", {"Show S01E01.mkv": 100, "Show S01E01.nfo": 5})
    plain = _make(tmp_path / "plain", {"Show S01E01.mkv": 100})
    result = diff_trees(same_video, plain)
    assert result["verdict"] == "duplicate"
    assert _entry(result, "Show S01E01.nfo")["status"] == "only_a"
