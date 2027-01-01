"""Subtitle naming rules, sidecar placement and rename-plan application."""

from __future__ import annotations

import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Literal

from media_curator.fileops import FileOps
from media_curator.mapping import EpisodeMap
from media_curator.media import VOBSUB_EXTENSIONS, is_subtitle_candidate

type TransferMode = Literal["move", "hardlink", "copy"]

# Tier 1: explicit regional tags pass through as lowercase canonical tags.
_EXPLICIT_REGIONAL = {"zh-cn", "zh-tw", "zh-hk"}
_SCRIPT_GENERAL = {"zh-hans", "zh-hant"}
_DOTTED_TAG = re.compile(r"^[a-z]{2}-[a-z]{2,4}$")
_TWO_LETTER = re.compile(r"^[a-z]{2}$")

# Tier 2: generic markers collapse to script-general Chinese or other languages.
_SIMPLIFIED = {"chs", "sc", "gb", "gbk", "gb2312"}
_TRADITIONAL = {"cht", "tc", "big5", "繁"}
_OTHER_LANGUAGES = {"eng": "en", "jpn": "ja", "jp": "ja"}

_CHINESE_FAMILY = _EXPLICIT_REGIONAL | _SCRIPT_GENERAL
_TRADITIONAL_FAMILY = {"zh-hant", "zh-tw", "zh-hk"}
_CANONICAL_LANGUAGES = _CHINESE_FAMILY | set(_OTHER_LANGUAGES.values())
FLAG_TOKENS = {"forced", "sdh", "signs", "hi", "cc", "sub", "subs", "foreign", "default"}


def pairs_with_stem(subtitle: Path, video_stem: str) -> bool:
    """Whether a subtitle filename is prefixed by the video stem."""
    return subtitle.name.startswith((f"{video_stem}.", f"{video_stem}_", f"{video_stem} -"))


def normalize_locale_token(token: str) -> str:
    """Normalize one locale token through the explicit-regional and generic tiers."""
    lowered = token.lower().strip()
    if lowered in _EXPLICIT_REGIONAL or lowered in _SCRIPT_GENERAL:
        return lowered
    if _DOTTED_TAG.fullmatch(lowered):
        return lowered
    if lowered in _SIMPLIFIED:
        return "zh-hans"
    if lowered in _TRADITIONAL:
        return "zh-hant"
    if lowered in _OTHER_LANGUAGES:
        return _OTHER_LANGUAGES[lowered]
    return token


def _is_language_token(token: str) -> bool:
    lowered = token.lower()
    if not lowered or lowered in FLAG_TOKENS:
        return False
    if (
        lowered in _EXPLICIT_REGIONAL
        or lowered in _SCRIPT_GENERAL
        or lowered in _SIMPLIFIED
        or lowered in _TRADITIONAL
        or lowered in _OTHER_LANGUAGES
    ):
        return True
    return bool(_DOTTED_TAG.fullmatch(lowered) or _TWO_LETTER.fullmatch(lowered))


def _split_language_token(token: str) -> list[str] | None:
    parts = [part for part in re.split(r"[&+]", token) if part]
    if not parts or not all(_is_language_token(part) for part in parts):
        return None
    return parts


def is_recognized_language_token(token: str) -> bool:
    """Whether locale normalization recognizes a token as a language tag."""
    normalized = normalize_locale_token(token)
    lowered = normalized.lower()
    return (
        normalized != token
        or lowered in _CANONICAL_LANGUAGES
        or bool(_DOTTED_TAG.fullmatch(lowered))
    )


def _is_native(token: str, original_language: str | None) -> bool:
    """Whether a normalized locale token belongs to the original language family."""
    if original_language is None:
        return False
    if token == original_language:
        return True
    if original_language == "zh":
        return token == "zh" or token in _CHINESE_FAMILY or token.startswith("zh-")
    return False


def resolve_subtitle_locale(
    tokens: list[str], *, original_language: str | None
) -> tuple[str, list[str]]:
    """Resolve filename language tokens, applying the non-native and family rules."""
    normalized: list[str] = []
    for token in tokens:
        parts = _split_language_token(token) or [token]
        for part in parts:
            normalized.append(normalize_locale_token(part))
    distinct = list(dict.fromkeys(normalized))
    if not distinct:
        return "", []

    if len(distinct) == 1:
        tag = distinct[0]
        if original_language is not None and all(
            _is_native(item, original_language) for item in distinct
        ):
            return tag, ["native_only_possible_sdh"]
        return tag, []

    candidates = distinct
    if original_language is not None:
        candidates = [item for item in distinct if not _is_native(item, original_language)]
        if not candidates:
            return distinct[0], ["native_only_possible_sdh"]

    if len(candidates) == 1:
        return candidates[0], []
    if all(item in _CHINESE_FAMILY for item in candidates):
        if any(item in _TRADITIONAL_FAMILY for item in candidates):
            return "zh-hant", []
        return "zh-hans", []
    return candidates[0], ["ambiguous_multi_language"]


def normalized_subtitle_name_with_notes(
    subtitle: Path, video_stem: str, original_language: str | None = None
) -> tuple[str, list[str]]:
    """Rebuild a subtitle name with locale tokens normalized, plus locale notes."""
    suffix = subtitle.stem[len(video_stem) :].lstrip(" ._-")
    raw_tokens = [token for token in suffix.split(".") if token]
    language_tokens: list[str] = []
    non_language: list[str] = []
    for token in raw_tokens:
        parts = _split_language_token(token)
        if parts is None:
            non_language.append(token)
            continue
        language_tokens.extend(parts)

    if not language_tokens:
        stem = ".".join((video_stem, *non_language))
        return f"{stem}{subtitle.suffix.lower()}", []

    resolved, notes = resolve_subtitle_locale(language_tokens, original_language=original_language)
    flags = [token for token in non_language if token.lower() in FLAG_TOKENS]
    kept = [token for token in non_language if token.lower() not in FLAG_TOKENS]
    stem = ".".join((video_stem, *kept, resolved, *flags))
    return f"{stem}{subtitle.suffix.lower()}", notes


def normalized_subtitle_name(
    subtitle: Path, video_stem: str, original_language: str | None = None
) -> str:
    """Rebuild a subtitle name with locale tokens normalized and combined."""
    name, _notes = normalized_subtitle_name_with_notes(subtitle, video_stem, original_language)
    return name


@dataclass
class MappedSubtitleResult:
    """Result of subtitle sidecar placement."""

    placed: list[tuple[Path, Path]]
    errors: list[str]
    skipped: list[Path] = field(default_factory=list)
    unpaired: list[Path] = field(default_factory=list)
    subtitle_collisions: list[dict[str, object]] = field(default_factory=list)
    subtitle_locale_notes: list[dict[str, object]] = field(default_factory=list)


@dataclass(frozen=True)
class _SubtitleUnit:
    """One placement unit: a single subtitle or a same-stem .idx/.sub pair."""

    paths: tuple[Path, ...]


def _group_units(paths: list[Path]) -> tuple[list[_SubtitleUnit], list[Path]]:
    """Group same-stem .idx/.sub pairs; return units in input order plus lone files."""
    order = {path: index for index, path in enumerate(paths)}
    vobsub_groups: dict[tuple[Path, str], dict[str, Path]] = {}
    units: list[_SubtitleUnit] = []
    for path in paths:
        suffix = path.suffix.lower()
        if suffix in VOBSUB_EXTENSIONS:
            key = (path.parent, path.stem.casefold())
            vobsub_groups.setdefault(key, {})[suffix] = path
        else:
            units.append(_SubtitleUnit((path,)))
    lone: list[Path] = []
    for ext_map in vobsub_groups.values():
        if all(ext in ext_map for ext in VOBSUB_EXTENSIONS):
            pair = tuple(sorted(ext_map.values(), key=lambda path: path.suffix.lower()))
            units.append(_SubtitleUnit(pair))
        else:
            lone.extend(ext_map.values())
    units.sort(key=lambda unit: min(order[path] for path in unit.paths))
    lone.sort(key=lambda path: order[path])
    return units, lone


def _normalized_unit_names(
    unit: _SubtitleUnit, video_stem: str, original_language: str | None
) -> tuple[tuple[str, ...], list[str]]:
    results = [
        normalized_subtitle_name_with_notes(path, video_stem, original_language)
        for path in unit.paths
    ]
    return tuple(name for name, _notes in results), results[0][1]


def _record_locale_notes(result: MappedSubtitleResult, video: Path, notes: list[str]) -> None:
    for note in notes:
        entry: dict[str, object] = {"video": video, "note": note}
        if entry not in result.subtitle_locale_notes:
            result.subtitle_locale_notes.append(entry)


def _record_collision(
    result: MappedSubtitleResult,
    *,
    video: Path,
    previous: tuple[Path, ...],
    current: _SubtitleUnit,
    normalized: str,
) -> None:
    for entry in result.subtitle_collisions:
        if entry["video"] == video and entry["normalized"] == normalized:
            sources = entry["sources"]
            if isinstance(sources, list):
                entry["sources"] = [*sources, *current.paths]
            return
    result.subtitle_collisions.append(
        {
            "video": video,
            "sources": [*previous, *current.paths],
            "normalized": normalized,
        }
    )


def _place_unit(
    file_ops: FileOps,
    unit: _SubtitleUnit,
    *,
    destination_dir: Path,
    names: tuple[str, ...],
    result: MappedSubtitleResult,
) -> None:
    destinations = [destination_dir / name for name in names]
    for src, dest in zip(unit.paths, destinations, strict=True):
        if dest.exists() and not src.samefile(dest):
            result.errors.append(f"Subtitle destination conflict: {dest}")
            return
    existing = [
        dest
        for src, dest in zip(unit.paths, destinations, strict=True)
        if dest.exists() and src.samefile(dest)
    ]
    if existing:
        result.skipped.extend(existing)
        return
    for src, dest in zip(unit.paths, destinations, strict=True):
        try:
            file_ops.move_file(src, dest)
        except OSError as exc:
            result.errors.append(f"{src.name}: {exc}")
            return
        result.placed.append((src, dest))


def place_episode_subtitles(
    source_video: Path,
    destination_video: Path,
    *,
    dry_run: bool = False,
    transfer_mode: TransferMode = "move",
    original_language: str | None = None,
) -> MappedSubtitleResult:
    """Place subtitles beside one source video stem, normalized by locale tag."""
    file_ops = FileOps(dry_run=dry_run, transfer_mode=transfer_mode, logger=lambda _line: None)
    placed: list[tuple[Path, Path]] = []
    errors: list[str] = []
    if not source_video.parent.is_dir():
        return MappedSubtitleResult(placed=placed, errors=errors)

    candidates = sorted(
        path
        for path in source_video.parent.iterdir()
        if path.is_file() and is_subtitle_candidate(path)
    )
    units, lone = _group_units(candidates)
    result = MappedSubtitleResult(placed=placed, errors=errors, unpaired=list(lone))
    claimed: dict[tuple[str, ...], tuple[Path, ...]] = {}
    for unit in units:
        if not pairs_with_stem(unit.paths[0], source_video.stem):
            continue
        names, notes = _normalized_unit_names(unit, source_video.stem, original_language)
        _record_locale_notes(result, destination_video, notes)
        if names in claimed:
            _record_collision(
                result,
                video=destination_video,
                previous=claimed[names],
                current=unit,
                normalized=names[0],
            )
            result.skipped.extend(unit.paths)
            continue
        claimed[names] = unit.paths
        _place_unit(
            file_ops,
            unit,
            destination_dir=destination_video.parent,
            names=names,
            result=result,
        )

    return result


def place_staged_subtitles(
    staging_root: Path,
    candidate_root: Path,
    episode_map: EpisodeMap,
    *,
    dry_run: bool = False,
) -> MappedSubtitleResult:
    """Move staged subtitles beside their mapped videos."""
    from media_curator.organize import series_directory_name, under_subs

    file_ops = FileOps(dry_run=dry_run, transfer_mode="move", logger=lambda _line: None)
    result = MappedSubtitleResult(placed=[], errors=[])
    subtitles = sorted(
        path for path in staging_root.rglob("*") if path.is_file() and is_subtitle_candidate(path)
    )
    subtitles.sort(key=lambda path: not under_subs(path.relative_to(staging_root)))
    units, _lone = _group_units(subtitles)
    handled: set[Path] = set()
    claimed: dict[tuple[Path, tuple[str, ...]], tuple[Path, ...]] = {}
    series_dir = candidate_root / series_directory_name(episode_map.series)
    original_language = episode_map.series.original_language

    for episode in episode_map.episodes:
        source_video = staging_root / episode.file
        destination_video = series_dir / f"Season {episode.season:02d}" / source_video.name
        for unit in units:
            if any(path in handled for path in unit.paths):
                continue
            if not pairs_with_stem(unit.paths[0], source_video.stem):
                continue
            names, notes = _normalized_unit_names(unit, source_video.stem, original_language)
            _record_locale_notes(result, destination_video, notes)
            key = (destination_video, names)
            handled.update(unit.paths)
            if key in claimed:
                _record_collision(
                    result,
                    video=destination_video,
                    previous=claimed[key],
                    current=unit,
                    normalized=names[0],
                )
                result.skipped.extend(unit.paths)
                continue
            claimed[key] = unit.paths
            _place_unit(
                file_ops,
                unit,
                destination_dir=destination_video.parent,
                names=names,
                result=result,
            )

    result.unpaired = [subtitle for subtitle in subtitles if subtitle not in handled]
    return result


def place_movie_subtitles(
    staging_root: Path,
    library_root: Path,
    folder_name: str,
    *,
    dry_run: bool = False,
) -> MappedSubtitleResult:
    """Move staged subtitles beside one already placed movie video."""
    from media_curator.media import is_video
    from media_curator.organize import folder_name_error, under_subs

    error = folder_name_error(folder_name)
    if error is not None:
        return MappedSubtitleResult(placed=[], errors=[error])

    staging_root = staging_root.resolve()
    movie_dir = library_root.resolve() / folder_name
    if not movie_dir.is_dir():
        return MappedSubtitleResult(placed=[], errors=[f"Missing movie folder: {movie_dir}"])
    videos = [path for path in sorted(movie_dir.iterdir()) if path.is_file() and is_video(path)]
    if len(videos) != 1:
        detail = "no main video found" if not videos else f"{len(videos)} videos found"
        return MappedSubtitleResult(placed=[], errors=[f"Expected exactly one video, {detail}"])

    video = videos[0]
    file_ops = FileOps(dry_run=dry_run, transfer_mode="move", logger=lambda _line: None)
    result = MappedSubtitleResult(placed=[], errors=[])
    subtitles = sorted(
        path for path in staging_root.rglob("*") if path.is_file() and is_subtitle_candidate(path)
    )
    subtitles.sort(key=lambda path: not under_subs(path.relative_to(staging_root)))
    units, _lone = _group_units(subtitles)
    handled: set[Path] = set()
    claimed: dict[tuple[str, ...], tuple[Path, ...]] = {}
    for unit in units:
        if not pairs_with_stem(unit.paths[0], video.stem):
            continue
        names, notes = _normalized_unit_names(unit, video.stem, None)
        _record_locale_notes(result, video, notes)
        handled.update(unit.paths)
        if names in claimed:
            _record_collision(
                result,
                video=video,
                previous=claimed[names],
                current=unit,
                normalized=names[0],
            )
            result.skipped.extend(unit.paths)
            continue
        claimed[names] = unit.paths
        _place_unit(
            file_ops,
            unit,
            destination_dir=movie_dir,
            names=names,
            result=result,
        )

    result.unpaired = [subtitle for subtitle in subtitles if subtitle not in handled]
    return result


def _relative_path_error(value: object) -> str | None:
    if not isinstance(value, str) or not value.strip():
        return "file must be a non-empty string"
    if "\x00" in value:
        return f"file must be a safe relative path: {value!r}"
    if (
        value.startswith(("/", "\\"))
        or Path(value).is_absolute()
        or ".." in Path(value).parts
        or "\\" in value
        or (len(value) >= 2 and value[1] == ":")
    ):
        return f"file must be a safe relative path: {value!r}"
    return None


def _bare_name_error(value: object) -> str | None:
    if not isinstance(value, str) or not value.strip():
        return "to must be a non-empty string"
    if (
        value in {".", ".."}
        or "\x00" in value
        or "/" in value
        or "\\" in value
        or Path(value).name != value
    ):
        return f"to must be a bare filename: {value!r}"
    return None


def _language_position_error(name: str) -> str | None:
    """Require a recognized language token to sit rightmost before flags."""
    tokens = [token for token in Path(name).stem.split(".") if token]
    while tokens and tokens[-1].lower() in FLAG_TOKENS:
        tokens.pop()
    recognized = [
        index for index, token in enumerate(tokens) if is_recognized_language_token(token)
    ]
    if recognized and recognized[-1] != len(tokens) - 1:
        return f"language token must sit rightmost before flags: {name}"
    return None


def _sibling_collision(source: Path, target_name: str) -> Path | None:
    """Return a sibling matching ``target_name`` case-folded, excluding source."""
    folded = target_name.casefold()
    for entry in sorted(source.parent.iterdir()):
        if entry.name.casefold() == folded and entry != source:
            return entry
    return None


def apply_subtitle_renames(
    staging_root: Path,
    renames: Sequence[Mapping[str, str]],
    *,
    dry_run: bool = False,
) -> dict[str, object]:
    """Rename staged files according to ``[{"file": rel, "to": name}]`` entries."""
    errors: list[str] = []
    root = Path(staging_root)
    planned = len(renames)
    if not root.is_dir():
        return {
            "renamed": [],
            "errors": [f"Staging root not found: {root}"],
            "planned": planned,
        }
    root = root.resolve()

    operations: list[tuple[Path, Path]] = []
    seen_sources: set[str] = set()
    claimed_targets: set[tuple[Path, str]] = set()

    for index, entry in enumerate(renames):
        label = f"renames[{index}]"
        if not isinstance(entry, Mapping):
            errors.append(f"{label} must be an object")
            continue
        file_value = entry.get("file")
        file_error = _relative_path_error(file_value)
        if file_error is not None:
            errors.append(f"{label}.{file_error}")
            continue
        assert isinstance(file_value, str)
        source = (root / file_value).resolve()
        if not source.is_relative_to(root):
            errors.append(f"{label}.file escapes staging root: {file_value}")
            continue
        if not source.is_file():
            errors.append(f"{label}.file not found: {file_value}")
            continue
        source_key = str(source).casefold()
        if source_key in seen_sources:
            errors.append(f"{label}.file duplicated in batch: {file_value}")
            continue

        to_value = entry.get("to")
        to_error = _bare_name_error(to_value)
        if to_error is not None:
            errors.append(f"{label}.{to_error}")
            continue
        assert isinstance(to_value, str)
        if to_value == source.name:
            errors.append(f"{label}.to is unchanged: {to_value!r}")
            continue
        language_error = _language_position_error(to_value)
        if language_error is not None:
            errors.append(f"{label}.{language_error}")
            continue

        target_key = (source.parent, to_value.casefold())
        if target_key in claimed_targets:
            errors.append(f"{label}.to duplicates a batch target: {to_value!r}")
            continue
        collision = _sibling_collision(source, to_value)
        if collision is not None:
            errors.append(f"{label}.to collides with existing sibling: {collision.name}")
            continue

        seen_sources.add(source_key)
        claimed_targets.add(target_key)
        operations.append((source, source.parent / to_value))

    if errors:
        return {"renamed": [], "errors": errors, "planned": planned}

    renamed: list[dict[str, str]] = []
    for source, destination in operations:
        if not dry_run:
            try:
                source.rename(destination)
            except OSError as exc:
                errors.append(f"Failed to rename {source.name} -> {destination.name}: {exc}")
                continue
        renamed.append({"source": str(source), "destination": str(destination)})
    return {"renamed": renamed, "errors": errors, "planned": planned}
