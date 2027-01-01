"""Tests for splitting a multi-item staging root."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from media_curator.split import SplitPlanError, load_split_plan, split_staging


def _staging(tmp_path: Path) -> Path:
    root = tmp_path / "staging"
    root.mkdir()
    (root / "a.mkv").write_bytes(b"video")
    (root / "a.en.srt").write_bytes(b"sub")
    (root / "b.mkv").write_bytes(b"video")
    return root


def test_split_dry_run_and_apply(tmp_path: Path) -> None:
    root = _staging(tmp_path)
    plan = {
        "items": [
            {"name": "Movie A", "files": ["a.mkv", "a.en.srt"]},
            {"name": "Movie B", "files": ["b.mkv"]},
        ]
    }

    dry = split_staging(root, plan, dry_run=True)
    assert dry.errors == []
    assert dry.planned == 3
    assert [item.name for item in dry.items] == ["Movie A", "Movie B"]
    assert not (root / "_items").exists()

    applied = split_staging(root, plan)
    assert applied.errors == []
    assert (root / "_items" / "Movie A" / "a.mkv").read_bytes() == b"video"
    assert (root / "_items" / "Movie A" / "a.en.srt").is_file()
    assert (root / "_items" / "Movie B" / "b.mkv").is_file()
    assert not (root / "a.mkv").exists()


def test_split_validation_errors(tmp_path: Path) -> None:
    root = _staging(tmp_path)
    missing = split_staging(root, {"items": [{"name": "A", "files": ["a.mkv", "nope.mkv"]}]})
    assert "Planned file not found: nope.mkv" in missing.errors

    no_video = split_staging(root, {"items": [{"name": "A", "files": ["a.en.srt"]}]})
    assert no_video.errors == ["Item has no video file: A"]

    duplicate = split_staging(
        root,
        {
            "items": [
                {"name": "A", "files": ["a.mkv"]},
                {"name": "B", "files": ["a.mkv"]},
            ]
        },
    )
    assert any("Duplicate file in split plan: a.mkv" in error for error in duplicate.errors)


def test_split_namespace_collision_and_load_plan(tmp_path: Path) -> None:
    root = _staging(tmp_path)
    (root / "_items").mkdir()
    result = split_staging(root, {"items": [{"name": "A", "files": ["a.mkv"]}]})
    assert result.errors == [f"Staging namespace collision: {root / '_items'}"]

    plan_path = tmp_path / "plan.json"
    plan_path.write_text(
        json.dumps({"items": [{"name": "A", "files": ["a.mkv"]}]}), encoding="utf-8"
    )
    assert load_split_plan(plan_path)["items"][0]["name"] == "A"

    bad = tmp_path / "bad.json"
    bad.write_text(json.dumps({"items": []}), encoding="utf-8")
    with pytest.raises(SplitPlanError, match="items must be a non-empty array"):
        load_split_plan(bad)
