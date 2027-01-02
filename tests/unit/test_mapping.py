"""Episode mapping validation tests."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest

from media_curator.mapping import EpisodeMapping, MappingError, from_dict, load, to_dict


def _episode(
    file: str = "Show - 01.mkv",
    season: int = 1,
    episode: int = 1,
    title: str = "One",
    **extra: Any,
) -> dict[str, Any]:
    return {"file": file, "season": season, "episode": episode, "title": title, **extra}


def _valid_map() -> dict[str, Any]:
    return {
        "series": {"title": "Show", "year": 2026, "tmdb_id": 123},
        "episodes": [_episode(), _episode("Show - SP01.mkv", 0, 2, "Special")],
    }


def test_valid_map_round_trip() -> None:
    episode_map = from_dict(_valid_map())

    assert episode_map.series.title == "Show"
    assert episode_map.episodes[1].season == 0
    assert to_dict(episode_map) == _valid_map()


def test_extra_entry_round_trip_omits_absent_optional_fields() -> None:
    mapping = {
        "series": {"title": "Show"},
        "episodes": [{"file": "Extras/NCOP01.mkv", "extra": True}],
    }

    assert to_dict(from_dict(mapping)) == mapping


def test_load_json(tmp_path: Path) -> None:
    path = tmp_path / "episode-map.json"
    path.write_text(json.dumps(_valid_map()), encoding="utf-8")

    assert load(path).series.tmdb_id == 123


def test_original_language_round_trip() -> None:
    value = _valid_map()
    value["series"]["original_language"] = "ja"

    episode_map = from_dict(value)

    assert episode_map.series.original_language == "ja"
    assert to_dict(episode_map)["series"] == {
        "title": "Show",
        "year": 2026,
        "tmdb_id": 123,
        "original_language": "ja",
    }


def test_original_language_absent_is_valid() -> None:
    episode_map = from_dict(_valid_map())

    assert episode_map.series.original_language is None
    series = to_dict(episode_map)["series"]
    assert isinstance(series, dict)
    assert "original_language" not in series


@pytest.mark.parametrize("value", ["JA", "jpn", "j", "", 12])
def test_invalid_original_language_rejected(value: object) -> None:
    mapping = _valid_map()
    mapping["series"]["original_language"] = value

    with pytest.raises(MappingError, match="series.original_language"):
        from_dict(mapping)


@pytest.mark.parametrize(
    ("index", "override", "match"),
    [
        (1, _episode("Show - SP01.mkv", 1, 1, "Duplicate"), "season/episode pairs must be unique"),
        (0, _episode("/outside/Show.mkv"), "safe relative path"),
        (
            1,
            _episode("nested/Show - 01.mkv", 0, 2, "Duplicate basename"),
            "basenames must be unique",
        ),
        (0, _episode(title="   "), "title must be a non-empty string"),
        (0, _episode(episode_end=0), "episode_end must be >= episode"),
        (0, _episode(episode_end=-1), "non-negative integer"),
    ],
)
def test_episode_validation_rejections(index: int, override: dict[str, Any], match: str) -> None:
    value = _valid_map()
    value["episodes"][index] = override

    with pytest.raises(MappingError, match=match):
        from_dict(value)


def test_extra_entry_allows_missing_episode_fields() -> None:
    value = {
        "series": {"title": "Show"},
        "episodes": [
            _episode(),
            {"file": "Extras/NCOP01.mkv", "extra": True},
            {"file": "Extras/menu.mkv", "extra": True, "title": "Menu"},
        ],
    }

    episode_map = from_dict(value)

    extra = episode_map.episodes[1]
    assert extra.extra is True
    assert extra.season is None
    assert extra.episode is None
    assert extra.title is None
    assert to_dict(episode_map) == value


def test_extra_entry_does_not_participate_in_episode_number_uniqueness() -> None:
    value = _valid_map()
    value["episodes"].append({"file": "Extras/copy.mkv", "extra": True, "season": 1, "episode": 1})

    episode_map = from_dict(value)

    assert len(episode_map.episodes) == 3


@pytest.mark.parametrize("bad", ["yes", 1, {}])
def test_invalid_extra_value_rejected(bad: object) -> None:
    value = _valid_map()
    value["episodes"][0]["extra"] = bad

    with pytest.raises(MappingError, match=r"episodes\[0\]\.extra must be a boolean: "):
        from_dict(value)


def test_episode_end_defaults_to_none() -> None:
    mapping = EpisodeMapping(file="Show - 01.mkv", season=1, episode=1, title="One")

    assert mapping.episode_end is None


def test_episode_end_round_trip() -> None:
    value = _valid_map()
    value["episodes"][0]["episode_end"] = 3

    episode_map = from_dict(value)

    assert episode_map.episodes[0].episode_end == 3
    assert episode_map.episodes[1].episode_end is None
    assert to_dict(episode_map) == value


@pytest.mark.parametrize(
    "episodes",
    [
        [
            _episode("Show - 01-03.mkv", episode_end=3, title="Batch one"),
            _episode("Show - 03-04.mkv", 1, 3, "Batch two", episode_end=4),
        ],
        [
            _episode("Show - 01-02.mkv", episode_end=2, title="Batch"),
            _episode("Show - 02.mkv", 1, 2, "Single"),
        ],
    ],
)
def test_overlapping_episode_ranges_rejected(episodes: list[dict[str, Any]]) -> None:
    value = _valid_map()
    value["episodes"] = episodes

    with pytest.raises(MappingError, match="episode ranges must not overlap"):
        from_dict(value)


def test_adjacent_ranges_and_other_seasons_allowed() -> None:
    value = {
        "series": {"title": "Show"},
        "episodes": [
            _episode("Show - 01-02.mkv", episode_end=2, title="Batch one"),
            _episode("Show - 03-04.mkv", 1, 3, "Batch two", episode_end=4),
            _episode("Show - S00E01.mkv", 0, 1, "Special", episode_end=2),
        ],
    }

    episode_map = from_dict(value)

    assert len(episode_map.episodes) == 3
