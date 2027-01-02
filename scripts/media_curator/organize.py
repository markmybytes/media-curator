"""Staging, NFO generation, library organization and local verification."""

from __future__ import annotations

import os
import re
import shutil
import xml.etree.ElementTree as ET
from collections.abc import Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Literal
from xml.sax.saxutils import escape

from media_curator import job
from media_curator.fileops import FileOps, atomic_write_text
from media_curator.mapping import EpisodeMap, EpisodeMapping, SeriesIdentity
from media_curator.media import (
    MediaRole,
    classify_extension,
    is_subtitle_candidate,
    is_video,
    probe_role,
    subtitle_track_state,
)
from media_curator.subtitles import (
    MappedSubtitleResult,
    normalized_subtitle_name_with_notes,
    pairs_with_stem,
    place_episode_subtitles,
)

type TransferMode = Literal["move", "hardlink", "copy"]

PART_SUFFIX = ".part"
SUBS_DIR = "subs"
EXTRA_DIR = "EXTRA"
ARTWORK_STEMS = frozenset({"poster", "fanart", "backdrop", "logo", "clearlogo", "folder", "thumb"})
IMAGE_SUFFIXES = frozenset({".jpg", ".jpeg", ".png", ".webp"})
_RESERVED_CHARS = frozenset('<>:"|?*')
_SEPARATORS = frozenset({"/", "\\"})
_DEVICE_NAMES = (
    frozenset({"CON", "PRN", "AUX", "NUL"})
    | {f"COM{index}" for index in range(1, 10)}
    | {f"LPT{index}" for index in range(1, 10)}
)
_EMBEDDED_COUNT_PREFIX = "embedded streams: "


def is_part_file(path: Path) -> bool:
    """Whether ``path`` is a staging temporary part file."""
    return Path(path).name.endswith(PART_SUFFIX)


def part_file_block_error(relative: Path) -> str:
    """Explain why a leftover ``*.part`` blocks organize and how to unblock it."""
    name = relative.as_posix()
    return (
        f"Partial staging file blocks organize: {name}. Treated as an interrupted "
        "staging transfer; inspect it, then delete it or rename it explicitly if it is "
        "a legitimately named file."
    )


@dataclass(slots=True)
class StageResult:
    """Outcome of a staging copy."""

    placed: list[tuple[Path, Path]] = field(default_factory=list)
    skipped: list[tuple[Path, Path]] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)


def existing_ancestor(path: Path) -> Path:
    """Return ``path`` or its nearest existing ancestor for disk usage queries."""
    while not path.exists() and path.parent != path:
        path = path.parent
    return path


def _collision_errors(pairs: list[tuple[Path, Path]], dst_root: Path) -> list[str]:
    errors: list[str] = []
    seen: dict[str, Path] = {}
    for _src, dst in pairs:
        key = str(dst).casefold()
        previous = seen.get(key)
        if previous is not None:
            errors.append(f"Destination case-fold collision: {previous} and {dst}")
        else:
            seen[key] = dst
    if dst_root.exists():
        existing = {str(path).casefold(): path for path in dst_root.rglob("*") if path.is_file()}
        for _src, dst in pairs:
            existing_path = existing.get(str(dst).casefold())
            if existing_path is not None and str(existing_path) != str(dst):
                errors.append(
                    f"Destination case-fold collision with existing file: {dst} vs {existing_path}"
                )
    return errors


def stage_copy(
    source: Path,
    staging_root: Path,
    *,
    dry_run: bool = False,
    job_path: Path | None = None,
) -> StageResult:
    """Copy qBittorrent content into staging atomically, leaving sources in place."""
    src_root = Path(source)
    dst_root = Path(staging_root)
    result = StageResult()
    if src_root.is_symlink():
        result.errors.append(f"Symlink source not staged: {src_root}")
        return result
    if not src_root.exists():
        result.errors.append(f"Source not found: {src_root}")
        return result
    pairs: list[tuple[Path, Path]] = []
    if src_root.is_dir():
        for path in sorted(src_root.rglob("*")):
            if path.is_symlink():
                result.errors.append(f"Symlink not staged: {path}")
            elif path.is_file():
                pairs.append((path, dst_root / path.relative_to(src_root)))
    else:
        pairs = [(src_root, dst_root / src_root.name)]
    collisions = _collision_errors(pairs, dst_root)
    if collisions:
        result.errors.extend(collisions)
        return result
    to_copy: list[tuple[Path, Path]] = []
    for src, dst in pairs:
        if not dst.exists():
            to_copy.append((src, dst))
            continue
        src_size, dst_size = src.stat().st_size, dst.stat().st_size
        if src_size == dst_size:
            result.skipped.append((src, dst))
        else:
            result.errors.append(
                f"Destination exists with different size: {dst} "
                f"(source {src_size}, destination {dst_size})"
            )
    if to_copy:
        total = sum(src.stat().st_size for src, _ in to_copy)
        free = shutil.disk_usage(existing_ancestor(dst_root)).free
        if free < total:
            result.errors.append(
                f"Insufficient disk space at {dst_root}: need {total} bytes, {free} free"
            )
            return result
    for src, dst in to_copy:
        part = dst.with_name(dst.name + PART_SUFFIX)
        try:
            if not dry_run:
                dst.parent.mkdir(parents=True, exist_ok=True)
                part.unlink(missing_ok=True)
                shutil.copy2(src, part)
                os.replace(part, dst)
            result.placed.append((src, dst))
        except OSError as exc:
            if not dry_run:
                part.unlink(missing_ok=True)
            result.errors.append(f"Failed to copy {src} -> {dst}: {exc}")
    if job_path is not None and not dry_run and not result.errors:
        job.set_stage(job_path, "stage")
        job.update(job_path, source_path=str(src_root))
    return result


@dataclass(slots=True)
class MappedNFOResult:
    """Result of NFO generation from an explicit episode map."""

    created: list[Path]
    updated: list[Path]
    skipped: list[Path]
    errors: list[str]


def generate_nfo_content(
    title: str,
    season: int,
    episode: int,
    *,
    tmdb_episode_id: int | None = None,
    episode_end: int | None = None,
) -> str:
    """Generate escaped Kodi episode NFO content."""
    unique_id = (
        f'<uniqueid type="tmdb">{tmdb_episode_id}</uniqueid>' if tmdb_episode_id is not None else ""
    )
    end = f"<episodenumberend>{episode_end}</episodenumberend>" if episode_end is not None else ""
    return (
        '<?xml version="1.0" encoding="utf-8" standalone="yes"?><episodedetails>'
        f"<title>{escape(title)}</title><episode>{episode}</episode>{end}"
        f"<season>{season}</season>{unique_id}</episodedetails>"
    )


def write_episode_nfo(
    video: Path,
    episode: EpisodeMapping,
    *,
    dry_run: bool = False,
    force: bool = False,
) -> Literal["created", "updated", "skipped"]:
    """Write one episode NFO and report the action taken."""
    if not video.is_file():
        raise FileNotFoundError(f"video not found: {video}")
    nfo_path = video.with_suffix(".nfo")
    exists = nfo_path.exists()
    if exists and not force:
        return "skipped"
    if episode.title is None or episode.season is None or episode.episode is None:
        raise ValueError(f"Episode mapping is incomplete: {episode.file}")
    content = generate_nfo_content(
        episode.title,
        episode.season,
        episode.episode,
        tmdb_episode_id=episode.tmdb_episode_id,
        episode_end=episode.episode_end,
    )
    if not dry_run:
        atomic_write_text(nfo_path, content)
    return "updated" if exists else "created"


def generate_mapped_episode_nfos(
    root: Path,
    episode_map: EpisodeMap,
    *,
    dry_run: bool = False,
    force: bool = False,
) -> MappedNFOResult:
    """Generate one authoritative NFO per mapped video file."""
    root = root.resolve()
    created: list[Path] = []
    updated: list[Path] = []
    skipped: list[Path] = []
    errors: list[str] = []
    for episode in episode_map.episodes:
        if episode.extra:
            continue
        video = (root / episode.file).resolve()
        nfo_path = video.with_suffix(".nfo")
        try:
            video.relative_to(root)
            action = write_episode_nfo(video, episode, dry_run=dry_run, force=force)
        except (OSError, ValueError) as exc:
            errors.append(f"{episode.file}: {exc}")
            continue
        {"created": created, "updated": updated}.get(action, skipped).append(nfo_path)
    return MappedNFOResult(created=created, updated=updated, skipped=skipped, errors=errors)


def is_artwork(path: Path) -> bool:
    """Whether a file is Jellyfin artwork (poster/fanart/... image)."""
    return path.stem.lower() in ARTWORK_STEMS and path.suffix.lower() in IMAGE_SUFFIXES


def under_subs(relative: Path) -> bool:
    """Whether a source-relative path sits inside a ``subs`` directory."""
    return any(part.lower() == SUBS_DIR for part in relative.parts[:-1])


def folder_name_error(folder_name: str) -> str | None:
    """Return an error message unless the name is one safe path component."""
    invalid = not folder_name.strip() or folder_name in {".", ".."}
    invalid = invalid or folder_name != folder_name.rstrip(" .")
    invalid = invalid or folder_name.split(".")[0].upper() in _DEVICE_NAMES
    invalid = invalid or "\x00" in folder_name
    invalid = invalid or any(c in _RESERVED_CHARS or c in _SEPARATORS for c in folder_name)
    return f"Invalid folder name: {folder_name!r}" if invalid else None


def _files(root: Path) -> list[Path]:
    return sorted(path for path in root.rglob("*") if path.is_file())


def existing_destination(destination: Path) -> Path | None:
    """Return an existing path matching ``destination`` with names case-folded."""
    if destination.exists():
        return destination
    parent = destination.parent
    if not parent.is_dir():
        return None
    folded = destination.name.casefold()
    return next((e for e in sorted(parent.iterdir()) if e.name.casefold() == folded), None)


def partial_staging_errors(source_root: Path) -> list[str]:
    """Organize pre-flight errors for partial staging files left in the tree."""
    return [
        part_file_block_error(path.relative_to(source_root))
        for path in _files(source_root)
        if is_part_file(path)
    ]


def has_subtitle_sidecar(video: Path, subtitle_destinations: Sequence[Path] = ()) -> bool:
    """Whether a subtitle pairs with ``video`` beside it or in planned destinations."""
    if any(
        destination.parent == video.parent and pairs_with_stem(destination, video.stem)
        for destination in subtitle_destinations
    ):
        return True
    return video.parent.is_dir() and any(
        entry.is_file() and is_subtitle_candidate(entry) and pairs_with_stem(entry, video.stem)
        for entry in video.parent.iterdir()
    )


def _embedded_count(reason: str) -> int | None:
    if reason.startswith(_EMBEDDED_COUNT_PREFIX):
        try:
            return int(reason[len(_EMBEDDED_COUNT_PREFIX) :])
        except ValueError:
            return None
    return None


def subtitle_state_label(probe: Path, *, has_sidecar: bool) -> str:
    """Report-only subtitle label for one video."""
    if has_sidecar:
        return "verified"
    try:
        track = subtitle_track_state(probe)
    except Exception:
        return "uninferable"
    match track.state:
        case "inferred":
            return "inferred"
        case "verified" if (count := _embedded_count(track.reason)) is not None:
            return "verified" if count > 0 else "absent"
        case _:
            return "uninferable"


@dataclass(frozen=True, slots=True)
class MovieOrganizeResult:
    """Result of movie placement."""

    files_placed: list[tuple[Path, Path]]
    extras: list[tuple[Path, Path]]
    errors: list[str]
    skipped: list[Path] = field(default_factory=list)
    subtitles_placed: list[tuple[Path, Path]] = field(default_factory=list)
    subtitles_unpaired: list[Path] = field(default_factory=list)
    subtitle_errors: list[str] = field(default_factory=list)
    movie_root: Path | None = None
    subtitle_states: list[tuple[Path, str]] = field(default_factory=list)
    subtitle_collisions: list[dict[str, object]] = field(default_factory=list)
    subtitle_locale_notes: list[dict[str, object]] = field(default_factory=list)
    extra_videos: list[str] = field(default_factory=list)
    extras_subtitles: list[tuple[Path, Path]] = field(default_factory=list)
    warnings: list[str] = field(default_factory=list)


def _subs_warning(source_root: Path) -> list[str]:
    count = sum(1 for path in _files(source_root) if under_subs(path.relative_to(source_root)))
    return [f"{count} files under subs/ await task subtitles"] if count else []


def _provided_subtitles(video: Path) -> list[Path]:
    if not video.parent.is_dir():
        return []
    return sorted(
        path for path in video.parent.iterdir() if path.is_file() and is_subtitle_candidate(path)
    )


def _movie_error(errors: list[str]) -> MovieOrganizeResult:
    return MovieOrganizeResult(files_placed=[], extras=[], errors=errors)


def organize_movie(
    source_root: Path,
    library_root: Path,
    folder_name: str,
    *,
    dry_run: bool = False,
    place_subtitles: bool = True,
    main_video: str | None = None,
) -> MovieOrganizeResult:
    """Place one movie video into ``library_root/folder_name``."""
    if error := folder_name_error(folder_name):
        return _movie_error([error])
    source_root = source_root.resolve()
    library_root = library_root.resolve()
    if part_errors := partial_staging_errors(source_root):
        return _movie_error(part_errors)
    files = _files(source_root)
    videos = [path for path in files if is_video(path)]
    if not videos:
        return _movie_error(["Expected exactly one video, no main video found"])
    extra_videos: list[Path] = []
    match videos:
        case [only]:
            video = only
        case _:
            matches = [path for path in videos if path.name == main_video]
            match main_video, matches:
                case None, _:
                    detail = ", ".join(
                        f"{path.name} ({path.stat().st_size} bytes)" for path in videos
                    )
                    return _movie_error(
                        [
                            "Multiple videos found and no main video was designated: "
                            f"{detail} — decide which is the main video (tokens, runtime, "
                            "user preference) and pass it via --main-video; the other "
                            "videos go to EXTRA"
                        ]
                    )
                case _, [chosen]:
                    video = chosen
                    extra_videos = [path for path in videos if path != video]
                case _:
                    known = ", ".join(path.name for path in videos)
                    return _movie_error(
                        [
                            f"--main-video {main_video!r} does not match exactly one "
                            f"video in the source tree; videos present: {known}"
                        ]
                    )
    movie_dir = library_root / folder_name
    destination_video = movie_dir / video.name
    result = MovieOrganizeResult(
        [],
        [],
        [],
        movie_root=movie_dir,
        extra_videos=[path.name for path in extra_videos],
        warnings=_subs_warning(source_root),
    )
    existing_video = existing_destination(destination_video)
    if existing_video is not None and not video.samefile(existing_video):
        result.errors.append(f"Destination conflict: {existing_video}")
        return result
    file_ops = FileOps(dry_run=dry_run, transfer_mode="move", logger=lambda _line: None)
    if existing_video is None:
        try:
            file_ops.move_file(video, destination_video)
        except OSError as exc:
            result.errors.append(f"{video.name}: {exc}")
            return result
    result.files_placed.append((video, destination_video))
    subtitles = _provided_subtitles(video) if place_subtitles else []
    paired: list[tuple[Path, str]] = []
    for subtitle in subtitles:
        if not pairs_with_stem(subtitle, video.stem):
            result.subtitles_unpaired.append(subtitle)
            relative = subtitle.relative_to(source_root)
            destination = movie_dir / EXTRA_DIR / relative
            if destination.exists():
                result.skipped.append(subtitle)
                continue
            try:
                file_ops.move_file(subtitle, destination)
                result.extras_subtitles.append((subtitle, destination))
            except OSError as exc:
                result.subtitle_errors.append(f"{relative}: {exc}")
            continue
        name, notes = normalized_subtitle_name_with_notes(
            subtitle, video.stem, original_language=None
        )
        paired.append((subtitle, name))
        for note in notes:
            entry: dict[str, object] = {"video": destination_video, "note": note}
            if entry not in result.subtitle_locale_notes:
                result.subtitle_locale_notes.append(entry)
    sources_by_name: dict[str, list[Path]] = {}
    for subtitle, name in paired:
        sources_by_name.setdefault(name, []).append(subtitle)
    result.subtitle_collisions.extend(
        {"video": destination_video, "sources": list(sources), "normalized": name}
        for name, sources in sorted(sources_by_name.items())
        if len(sources) > 1
    )
    claimed: set[str] = set()
    for subtitle, name in paired:
        if name in claimed:
            result.skipped.append(subtitle)
            continue
        claimed.add(name)
        destination = movie_dir / name
        if destination.exists() and not subtitle.samefile(destination):
            result.subtitle_errors.append(f"Subtitle destination conflict: {destination}")
            continue
        try:
            if not destination.exists():
                file_ops.move_file(subtitle, destination)
            result.subtitles_placed.append((subtitle, destination))
        except OSError as exc:
            result.subtitle_errors.append(f"{subtitle.name}: {exc}")
    for path in files:
        if path == video or path in subtitles:
            continue
        if not place_subtitles and is_subtitle_candidate(path):
            continue
        relative = path.relative_to(source_root)
        if under_subs(relative):
            result.skipped.append(path)
            continue
        destination = (
            movie_dir / path.name if is_artwork(path) else movie_dir / EXTRA_DIR / relative
        )
        if destination.exists():
            result.skipped.append(path)
            continue
        try:
            file_ops.move_file(path, destination)
            result.extras.append((path, destination))
        except OSError as exc:
            result.errors.append(f"{relative}: {exc}")
    probe = destination_video if destination_video.is_file() else video
    placed = [destination for _source, destination in result.subtitles_placed]
    state = subtitle_state_label(probe, has_sidecar=has_subtitle_sidecar(destination_video, placed))
    result.subtitle_states.append((destination_video, state))
    return result


@dataclass(frozen=True, slots=True)
class MappedOrganizeResult:
    """Result of mapping-aware media placement."""

    files_placed: list[tuple[Path, Path]]
    subtitles: MappedSubtitleResult
    nfos: MappedNFOResult
    errors: list[str]
    extras: list[tuple[Path, Path]] = field(default_factory=list)
    series_root: Path | None = None
    already_placed: list[tuple[Path, Path]] = field(default_factory=list)
    subtitle_states: list[tuple[Path, str]] = field(default_factory=list)
    subtitle_collisions: list[dict[str, object]] = field(default_factory=list)
    subtitle_locale_notes: list[dict[str, object]] = field(default_factory=list)
    warnings: list[str] = field(default_factory=list)


@dataclass(frozen=True, slots=True)
class _PlacedEpisode:
    source: Path
    destination: Path
    episode: EpisodeMapping


def _safe_component(value: str) -> str:
    cleaned = re.sub(r'[<>:"/\\|?*\x00-\x1f]', "_", value).strip(" .")
    if not cleaned:
        raise ValueError(f"series.title {value!r} produces an empty path component")
    return cleaned


def series_directory_name(series: SeriesIdentity) -> str:
    """Return the canonical series directory name: the safe series title."""
    return _safe_component(series.title)


def _unmapped_video_errors(source_root: Path, episode_map: EpisodeMap) -> list[str]:
    mapped = {(source_root / episode.file).resolve() for episode in episode_map.episodes}
    unmapped = [
        path.relative_to(source_root).as_posix()
        for path in sorted(source_root.rglob("*"))
        if path.is_file() and is_video(path) and path.resolve() not in mapped
    ]
    if not unmapped:
        return []
    return [
        f"Unmapped video blocks organize: {', '.join(unmapped)}. "
        "Add every video to the episode map or remove it from staging; "
        "only mapped videos are touched."
    ]


def _validate_video(source: Path) -> None:
    role = classify_extension(source).role
    unknown = role is MediaRole.UNKNOWN and probe_role(source) is not MediaRole.VIDEO
    if unknown or (role is not MediaRole.UNKNOWN and role is not MediaRole.VIDEO):
        raise ValueError(f"Mapped file is not a video: {source.name}")


def _plan_episodes(
    source_root: Path,
    library_root: Path,
    episode_map: EpisodeMap,
) -> tuple[list[_PlacedEpisode], list[_PlacedEpisode], list[str]]:
    planned: list[_PlacedEpisode] = []
    already_placed: list[_PlacedEpisode] = []
    errors: list[str] = []
    series_dir = library_root / series_directory_name(episode_map.series)
    claimed: dict[tuple[str, str], Path] = {}
    for episode in episode_map.episodes:
        if episode.extra:
            continue
        if episode.season is None:
            errors.append(f"Incomplete episode entry: {episode.file}")
            continue
        source = (source_root / episode.file).resolve()
        try:
            source.relative_to(source_root)
        except ValueError:
            errors.append(f"Mapped file escapes source root: {episode.file}")
            continue
        destination = series_dir / f"Season {episode.season:02d}" / source.name
        key = (str(destination.parent).casefold(), destination.name.casefold())
        if key in claimed:
            errors.append(f"Destination conflict: {claimed[key]}")
            continue
        existing = existing_destination(destination)
        if not source.is_file():
            if existing is None:
                errors.append(f"Mapped video does not exist: {episode.file}")
            elif existing.is_file():
                claimed[key] = existing
                already_placed.append(
                    _PlacedEpisode(source=source, destination=existing, episode=episode)
                )
            else:
                errors.append(f"Destination conflict: {existing}")
            continue
        try:
            _validate_video(source)
        except (OSError, ValueError) as exc:
            errors.append(f"{episode.file}: {exc}")
            continue
        if existing is not None:
            if not source.samefile(existing):
                errors.append(f"Destination conflict: {existing}")
                continue
            destination = existing
        claimed[key] = destination
        planned.append(_PlacedEpisode(source=source, destination=destination, episode=episode))
    return planned, already_placed, errors


def _episode_subtitle_state(
    item: _PlacedEpisode,
    subtitle_destinations: list[Path],
) -> tuple[Path, str]:
    sidecar = has_subtitle_sidecar(item.destination, subtitle_destinations)
    probe = item.destination if item.destination.is_file() else item.source
    return item.destination, subtitle_state_label(probe, has_sidecar=sidecar)


def extra_season(episode_map: EpisodeMap, episode: EpisodeMapping | None = None) -> int | None:
    """Season attribution for an extra: explicit extra season, else single-season release."""
    if episode is not None and episode.extra and episode.season is not None:
        return episode.season
    seasons = {item.season for item in episode_map.episodes if not item.extra}
    return next(iter(seasons)) if len(seasons) == 1 else None


def extra_directory(root: Path, season: int | None) -> Path:
    """EXTRA root for a season-attributed or show-level extra."""
    if season is None:
        return root / EXTRA_DIR
    return root / EXTRA_DIR / f"Season {season:02d}"


def _archive_extras(
    source_root: Path,
    series_dir: Path,
    episode_map: EpisodeMap,
    placed: list[_PlacedEpisode],
    subtitles_placed: list[tuple[Path, Path]],
    *,
    dry_run: bool,
    exclude_subtitles: bool = False,
) -> tuple[list[tuple[Path, Path]], list[str]]:
    file_ops = FileOps(dry_run=dry_run, transfer_mode="move", logger=lambda _line: None)
    excluded = {item.source for item in placed} | {src for src, _dst in subtitles_placed}
    episode_nfos = {
        item.source.with_suffix(".nfo"): item.destination.with_suffix(".nfo") for item in placed
    }
    explicit_extra_seasons = {
        source_root / item.file: item.season
        for item in episode_map.episodes
        if item.extra and item.season is not None
    }
    default_extra_season = extra_season(episode_map)
    stems_by_parent: dict[Path, set[str]] = {}
    for item in placed:
        stems_by_parent.setdefault(item.source.parent, set()).add(item.source.stem)
    extras: list[tuple[Path, Path]] = []
    errors: list[str] = []
    for path in sorted(source_root.rglob("*")):
        if not path.is_file() or path in excluded:
            continue
        relative = path.relative_to(source_root)
        if under_subs(relative) or (exclude_subtitles and is_subtitle_candidate(path)):
            continue
        if is_subtitle_candidate(path) and any(
            pairs_with_stem(path, stem) for stem in stems_by_parent.get(path.parent, ())
        ):
            continue
        if is_artwork(path):
            destination = series_dir / path.name
        elif path in episode_nfos:
            destination = episode_nfos[path]
        else:
            season = explicit_extra_seasons.get(path, default_extra_season)
            destination = extra_directory(series_dir, season) / relative
        if destination.exists():
            continue
        try:
            file_ops.move_file(path, destination)
            extras.append((path, destination))
        except OSError as exc:
            errors.append(f"{relative}: {exc}")
    return extras, errors


def organize_mapped_series(
    source_root: Path,
    library_root: Path,
    episode_map: EpisodeMap,
    *,
    dry_run: bool = False,
    transfer_mode: TransferMode = "move",
    force_nfo: bool = False,
    generate_nfo: bool = True,
    place_subtitles: bool = True,
) -> MappedOrganizeResult:
    """Place mapped episodes, subtitles and authoritative NFO files."""
    source_root = source_root.resolve()
    library_root = library_root.resolve()
    series_dir = library_root / series_directory_name(episode_map.series)
    original_language = episode_map.series.original_language
    subtitles = MappedSubtitleResult(placed=[], errors=[])
    nfos = MappedNFOResult(created=[], updated=[], skipped=[], errors=[])

    def early_error(error_list: list[str]) -> MappedOrganizeResult:
        return MappedOrganizeResult(
            [],
            subtitles,
            nfos,
            error_list,
            series_root=series_dir,
            warnings=_subs_warning(source_root),
        )

    if part_errors := partial_staging_errors(source_root):
        return early_error(part_errors)
    if unmapped_errors := _unmapped_video_errors(source_root, episode_map):
        return early_error(unmapped_errors)
    planned, already_placed, errors = _plan_episodes(source_root, library_root, episode_map)
    if errors:
        return early_error(errors)
    file_ops = FileOps(dry_run=dry_run, transfer_mode=transfer_mode, logger=lambda _line: None)
    files_placed: list[tuple[Path, Path]] = []
    placed: list[_PlacedEpisode] = []
    repaired_pairs: list[tuple[Path, Path]] = []
    subtitle_states: list[tuple[Path, str]] = []
    collisions: list[dict[str, object]] = []
    locale_notes: list[dict[str, object]] = []

    def attach_subtitles(item: _PlacedEpisode) -> list[Path]:
        subtitle_result = place_episode_subtitles(
            item.source,
            item.destination,
            dry_run=dry_run,
            transfer_mode=transfer_mode,
            original_language=original_language,
        )
        subtitles.placed.extend(subtitle_result.placed)
        subtitles.errors.extend(subtitle_result.errors)
        subtitles.unpaired.extend(subtitle_result.unpaired)
        collisions.extend(subtitle_result.subtitle_collisions)
        locale_notes.extend(subtitle_result.subtitle_locale_notes)
        return [destination for _source, destination in subtitle_result.placed]

    for item in planned:
        try:
            if not item.destination.exists():
                file_ops.move_file(item.source, item.destination)
            files_placed.append((item.source, item.destination))
            subtitle_destinations = attach_subtitles(item) if place_subtitles else []
            placed.append(item)
            subtitle_states.append(_episode_subtitle_state(item, subtitle_destinations))
        except (OSError, ValueError) as exc:
            errors.append(f"{item.episode.file}: {exc}")
    for item in already_placed:
        repaired_pairs.append((item.source, item.destination))
        subtitle_destinations = []
        if place_subtitles and item.source.parent.is_dir():
            try:
                subtitle_destinations = attach_subtitles(item)
            except (OSError, ValueError) as exc:
                errors.append(f"{item.episode.file}: {exc}")
        subtitle_states.append(_episode_subtitle_state(item, subtitle_destinations))
    extras, extra_errors = _archive_extras(
        source_root,
        series_dir,
        episode_map,
        placed + already_placed,
        subtitles.placed,
        dry_run=dry_run,
        exclude_subtitles=not place_subtitles,
    )
    errors.extend(extra_errors)
    for item in (placed + already_placed) if generate_nfo else []:
        try:
            nfo = item.destination.with_suffix(".nfo")
            if dry_run:
                if nfo.exists() and not force_nfo:
                    action = "skipped"
                else:
                    action = "updated" if nfo.exists() else "created"
            else:
                action = write_episode_nfo(item.destination, item.episode, force=force_nfo)
            {"created": nfos.created, "updated": nfos.updated}.get(action, nfos.skipped).append(nfo)
        except (OSError, ValueError) as exc:
            errors.append(f"{item.episode.file}: {exc}")
    errors.extend(subtitles.errors)
    return MappedOrganizeResult(
        files_placed,
        subtitles,
        nfos,
        errors,
        extras,
        series_dir,
        repaired_pairs,
        subtitle_states,
        collisions,
        locale_notes,
        warnings=_subs_warning(source_root),
    )


@dataclass(slots=True)
class VerificationResult:
    """Result of verifying one mapped library."""

    checked: list[str]
    errors: list[str]


def _episode_end_error(nfo: Path, end: int | None, text: str | None) -> str | None:
    if end is None:
        return (
            f"NFO mismatch {nfo}: episodenumberend={text!r}, expected no tag"
            if text is not None
            else None
        )
    if text is None:
        return f"NFO mismatch {nfo}: episodenumberend missing, expected {end!r}"
    try:
        parsed = int(text.strip())
    except ValueError:
        return f"NFO mismatch {nfo}: episodenumberend={text!r}, expected integer"
    if parsed != end:
        return f"NFO mismatch {nfo}: episodenumberend={parsed!r}, expected {end!r}"
    return None


def verify_mapped_library(candidate_root: Path, episode_map: EpisodeMap) -> VerificationResult:
    """Verify expected video paths and NFO contents in one series candidate root."""
    candidate_root = candidate_root.resolve()
    series_dir = candidate_root
    checked: list[str] = []
    errors: list[str] = []
    for episode in episode_map.episodes:
        if episode.extra:
            continue
        if episode.season is None or episode.episode is None or episode.title is None:
            errors.append(f"Incomplete episode entry: {episode.file}")
            continue
        video = series_dir / f"Season {episode.season:02d}" / Path(episode.file).name
        checked.append(str(video))
        if not video.is_file():
            errors.append(f"Missing video: {video}")
            continue
        nfo = video.with_suffix(".nfo")
        if not nfo.is_file():
            errors.append(f"Missing NFO: {nfo}")
            continue
        try:
            root = ET.parse(nfo).getroot()
        except (ET.ParseError, OSError) as exc:
            errors.append(f"Invalid NFO {nfo}: {exc}")
            continue
        expected = {
            "title": episode.title,
            "season": str(episode.season),
            "episode": str(episode.episode),
        }
        for tag, value in expected.items():
            if root.findtext(tag) != value:
                errors.append(
                    f"NFO mismatch {nfo}: {tag}={root.findtext(tag)!r}, expected {value!r}"
                )
        end_error = _episode_end_error(nfo, episode.episode_end, root.findtext("episodenumberend"))
        if end_error is not None:
            errors.append(end_error)
        if episode.tmdb_episode_id is not None:
            unique_id = root.find("uniqueid[@type='tmdb']")
            expected_id = str(episode.tmdb_episode_id)
            found_id = unique_id.text if unique_id is not None else None
            if found_id != expected_id:
                errors.append(
                    f"NFO mismatch {nfo}: tmdb episode id {found_id!r}, expected {expected_id!r}"
                )
    return VerificationResult(checked=checked, errors=errors)


def verify_movie(candidate_root: Path, folder_name: str) -> VerificationResult:
    """Verify one organized movie folder holds exactly one video."""
    if (error := folder_name_error(folder_name)) is not None:
        return VerificationResult(checked=[], errors=[error])
    movie_dir = candidate_root.resolve() / folder_name
    errors: list[str] = []
    checked: list[str] = []
    if not movie_dir.is_dir():
        errors.append(f"Missing movie folder: {movie_dir}")
    else:
        videos = [path for path in movie_dir.iterdir() if path.is_file() and is_video(path)]
        checked.extend(str(path) for path in videos)
        if len(videos) != 1:
            errors.append(f"Expected exactly one movie video, found {len(videos)}")
    return VerificationResult(checked=checked, errors=errors)
