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


@dataclass
class StageResult:
    """Outcome of a staging copy."""

    placed: list[tuple[Path, Path]] = field(default_factory=list)
    skipped: list[tuple[Path, Path]] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)


def _existing_ancestor(path: Path) -> Path:
    """Return ``path`` or its nearest existing ancestor for disk usage queries."""
    current = path
    while not current.exists() and current.parent != current:
        current = current.parent
    return current


def _collision_errors(pairs: list[tuple[Path, Path]], dst_root: Path) -> list[str]:
    """Report planned destinations that collide case-insensitively with each other or disk."""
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
                continue
            if path.is_file():
                pairs.append((path, dst_root / path.relative_to(src_root)))
    else:
        pairs = [(src_root, dst_root / src_root.name)]

    collisions = _collision_errors(pairs, dst_root)
    if collisions:
        result.errors.extend(collisions)
        return result

    to_copy: list[tuple[Path, Path]] = []
    for src, dst in pairs:
        if dst.exists():
            src_size = src.stat().st_size
            dst_size = dst.stat().st_size
            if src_size == dst_size:
                result.skipped.append((src, dst))
            else:
                result.errors.append(
                    f"Destination exists with different size: {dst} "
                    f"(source {src_size}, destination {dst_size})"
                )
            continue
        to_copy.append((src, dst))

    if to_copy:
        total = sum(src.stat().st_size for src, _ in to_copy)
        free = shutil.disk_usage(_existing_ancestor(dst_root)).free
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


@dataclass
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
    episode_end_tag = (
        f"<episodenumberend>{episode_end}</episodenumberend>" if episode_end is not None else ""
    )
    return (
        '<?xml version="1.0" encoding="utf-8" standalone="yes"?>'
        "<episodedetails>"
        f"<title>{escape(title)}</title>"
        f"<episode>{episode}</episode>"
        f"{episode_end_tag}"
        f"<season>{season}</season>"
        f"{unique_id}"
        "</episodedetails>"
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
        raise FileNotFoundError(video)

    nfo_path = video.with_suffix(".nfo")
    exists = nfo_path.exists()
    if exists and not force:
        return "skipped"

    content = generate_nfo_content(
        title=episode.title,
        season=episode.season,
        episode=episode.episode,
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
        video = (root / episode.file).resolve()
        nfo_path = video.with_suffix(".nfo")
        try:
            video.relative_to(root)
            action = write_episode_nfo(video, episode, dry_run=dry_run, force=force)
        except (OSError, ValueError) as exc:
            errors.append(f"{episode.file}: {exc}")
            continue

        if action == "created":
            created.append(nfo_path)
        elif action == "updated":
            updated.append(nfo_path)
        else:
            skipped.append(nfo_path)

    return MappedNFOResult(created=created, updated=updated, skipped=skipped, errors=errors)


def is_artwork(path: Path) -> bool:
    """Whether a file is Jellyfin artwork (poster/fanart/... image)."""
    return path.stem.lower() in ARTWORK_STEMS and path.suffix.lower() in IMAGE_SUFFIXES


def under_subs(relative: Path) -> bool:
    """Whether a source-relative path sits inside a ``subs`` directory."""
    return any(part.lower() == SUBS_DIR for part in relative.parts[:-1])


def folder_name_error(folder_name: str) -> str | None:
    """Return an error message unless the name is one safe path component."""
    if not folder_name.strip() or folder_name in {".", ".."}:
        return f"Invalid movie folder name: {folder_name!r}"
    if folder_name != folder_name.rstrip(" ."):
        return f"Invalid movie folder name: {folder_name!r}"
    if folder_name.split(".")[0].upper() in _DEVICE_NAMES:
        return f"Invalid movie folder name: {folder_name!r}"
    if "\x00" in folder_name or any(
        char in _RESERVED_CHARS or char in _SEPARATORS for char in folder_name
    ):
        return f"Invalid movie folder name: {folder_name!r}"
    return None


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
    for entry in sorted(parent.iterdir()):
        if entry.name.casefold() == folded:
            return entry
    return None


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
    if not video.parent.is_dir():
        return False
    return any(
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
    if track.state == "inferred":
        return "inferred"
    if track.state == "verified":
        count = _embedded_count(track.reason)
        if count is not None:
            return "verified" if count > 0 else "absent"
    return "uninferable"


@dataclass(frozen=True)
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


def _provided_subtitles(video: Path) -> list[Path]:
    """Torrent-native subtitles beside the main video; the ``subs`` tree is ignored."""
    if not video.parent.is_dir():
        return []
    return sorted(
        path for path in video.parent.iterdir() if path.is_file() and is_subtitle_candidate(path)
    )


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
    error = folder_name_error(folder_name)
    if error is not None:
        return MovieOrganizeResult(files_placed=[], extras=[], errors=[error])

    source_root = source_root.resolve()
    library_root = library_root.resolve()
    part_errors = partial_staging_errors(source_root)
    if part_errors:
        return MovieOrganizeResult(files_placed=[], extras=[], errors=part_errors)

    files = _files(source_root)
    videos = [path for path in files if is_video(path)]
    if not videos:
        return MovieOrganizeResult(
            files_placed=[],
            extras=[],
            errors=["Expected exactly one video, no main video found"],
        )

    extra_videos: list[Path] = []
    if len(videos) == 1:
        video = videos[0]
    elif main_video is None:
        detail = ", ".join(f"{path.name} ({path.stat().st_size} bytes)" for path in videos)
        return MovieOrganizeResult(
            files_placed=[],
            extras=[],
            errors=[
                "Multiple videos found and no main video was designated: "
                f"{detail} — decide which is the main video (tokens, runtime, "
                "user preference) and pass it via --main-video; the other "
                "videos go to EXTRA"
            ],
        )
    else:
        matches = [path for path in videos if path.name == main_video]
        if len(matches) != 1:
            known = ", ".join(path.name for path in videos)
            return MovieOrganizeResult(
                files_placed=[],
                extras=[],
                errors=[
                    f"--main-video {main_video!r} does not match exactly one "
                    f"video in the source tree; videos present: {known}"
                ],
            )
        video = matches[0]
        extra_videos = [path for path in videos if path != video]

    movie_dir = library_root / folder_name
    destination_video = movie_dir / video.name
    result = MovieOrganizeResult(
        files_placed=[],
        extras=[],
        errors=[],
        movie_root=movie_dir,
        extra_videos=[path.name for path in extra_videos],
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
    sidecar = has_subtitle_sidecar(
        destination_video, [destination for _source, destination in result.subtitles_placed]
    )
    result.subtitle_states.append(
        (destination_video, subtitle_state_label(probe, has_sidecar=sidecar))
    )
    return result


@dataclass(frozen=True)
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


@dataclass(frozen=True)
class _PlacedEpisode:
    source: Path
    destination: Path
    episode: EpisodeMapping


def _safe_component(value: str) -> str:
    cleaned = re.sub(r'[<>:"/\\|?*\x00-\x1f]', "_", value).strip(" .")
    if not cleaned:
        raise ValueError("series title produces an empty path component")
    return cleaned


def series_directory_name(series: SeriesIdentity) -> str:
    """Build the canonical series directory name."""
    title = _safe_component(series.title)
    if series.year is not None:
        title = f"{title} ({series.year})"
    if series.tmdb_id is not None:
        title = f"{title} [tmdbid-{series.tmdb_id}]"
    return title


def _unmapped_video_errors(source_root: Path, episode_map: EpisodeMap) -> list[str]:
    """Refuse staging trees holding videos outside the episode map (fail-closed)."""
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
    classification = classify_extension(source)
    if classification.role is MediaRole.UNKNOWN:
        if probe_role(source) is not MediaRole.VIDEO:
            raise ValueError(f"mapped file is not a video: {source.name}")
    elif classification.role is not MediaRole.VIDEO:
        raise ValueError(f"mapped file is not a video: {source.name}")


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


def _record_nfo_action(
    result: MappedNFOResult,
    video: Path,
    action: Literal["created", "updated", "skipped"],
) -> None:
    nfo = video.with_suffix(".nfo")
    if action == "created":
        result.created.append(nfo)
    elif action == "updated":
        result.updated.append(nfo)
    else:
        result.skipped.append(nfo)


def _place_nfo(
    video: Path,
    episode: EpisodeMapping,
    *,
    dry_run: bool,
    force: bool,
) -> Literal["created", "updated", "skipped"]:
    """Write an episode NFO, predicting the action without touching disk on dry run."""
    if dry_run:
        nfo = video.with_suffix(".nfo")
        if nfo.exists() and not force:
            return "skipped"
        return "updated" if nfo.exists() else "created"
    return write_episode_nfo(video, episode, dry_run=dry_run, force=force)


def _episode_subtitle_state(
    item: _PlacedEpisode,
    subtitle_destinations: list[Path],
) -> tuple[Path, str]:
    sidecar = has_subtitle_sidecar(item.destination, subtitle_destinations)
    probe = item.destination if item.destination.is_file() else item.source
    return item.destination, subtitle_state_label(probe, has_sidecar=sidecar)


def _archive_extras(
    source_root: Path,
    series_dir: Path,
    placed: list[_PlacedEpisode],
    subtitles_placed: list[tuple[Path, Path]],
    *,
    dry_run: bool,
    exclude_subtitles: bool = False,
) -> tuple[list[tuple[Path, Path]], list[str]]:
    """Move leftover source files into the series tree."""
    file_ops = FileOps(dry_run=dry_run, transfer_mode="move", logger=lambda _line: None)
    excluded = {item.source for item in placed}
    excluded.update(source for source, _destination in subtitles_placed)
    episode_nfos = {
        item.source.with_suffix(".nfo"): item.destination.with_suffix(".nfo") for item in placed
    }
    stems_by_parent: dict[Path, set[str]] = {}
    for item in placed:
        stems_by_parent.setdefault(item.source.parent, set()).add(item.source.stem)

    extras: list[tuple[Path, Path]] = []
    errors: list[str] = []
    for path in sorted(source_root.rglob("*")):
        if not path.is_file() or path in excluded:
            continue
        relative = path.relative_to(source_root)
        if under_subs(relative):
            continue
        if exclude_subtitles and is_subtitle_candidate(path):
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
            destination = series_dir / EXTRA_DIR / relative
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
    part_errors = partial_staging_errors(source_root)
    if part_errors:
        return MappedOrganizeResult(
            files_placed=[],
            subtitles=subtitles,
            nfos=nfos,
            errors=part_errors,
            series_root=series_dir,
        )

    unmapped_errors = _unmapped_video_errors(source_root, episode_map)
    if unmapped_errors:
        return MappedOrganizeResult(
            files_placed=[],
            subtitles=subtitles,
            nfos=nfos,
            errors=unmapped_errors,
            series_root=series_dir,
        )

    planned, already_placed, errors = _plan_episodes(source_root, library_root, episode_map)
    if errors:
        return MappedOrganizeResult(
            files_placed=[],
            subtitles=subtitles,
            nfos=nfos,
            errors=errors,
            series_root=series_dir,
        )

    file_ops = FileOps(dry_run=dry_run, transfer_mode=transfer_mode, logger=lambda _line: None)
    files_placed: list[tuple[Path, Path]] = []
    placed: list[_PlacedEpisode] = []
    repaired_pairs: list[tuple[Path, Path]] = []
    subtitle_states: list[tuple[Path, str]] = []
    collisions: list[dict[str, object]] = []
    locale_notes: list[dict[str, object]] = []

    for item in planned:
        try:
            if not item.destination.exists():
                file_ops.move_file(item.source, item.destination)
            files_placed.append((item.source, item.destination))
            subtitle_destinations: list[Path] = []
            if place_subtitles:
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
                subtitle_destinations = [
                    destination for _source, destination in subtitle_result.placed
                ]
            placed.append(item)
            subtitle_states.append(_episode_subtitle_state(item, subtitle_destinations))
        except (OSError, ValueError) as exc:
            errors.append(f"{item.episode.file}: {exc}")

    for item in already_placed:
        repaired_pairs.append((item.source, item.destination))
        subtitle_destinations = []
        if place_subtitles and item.source.parent.is_dir():
            try:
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
                subtitle_destinations = [
                    destination for _source, destination in subtitle_result.placed
                ]
            except (OSError, ValueError) as exc:
                errors.append(f"{item.episode.file}: {exc}")
        subtitle_states.append(_episode_subtitle_state(item, subtitle_destinations))

    extras, extra_errors = _archive_extras(
        source_root,
        series_dir,
        placed + already_placed,
        subtitles.placed,
        dry_run=dry_run,
        exclude_subtitles=not place_subtitles,
    )
    errors.extend(extra_errors)

    for item in (placed + already_placed) if generate_nfo else []:
        try:
            action = _place_nfo(item.destination, item.episode, dry_run=dry_run, force=force_nfo)
            _record_nfo_action(nfos, item.destination, action)
        except (OSError, ValueError) as exc:
            errors.append(f"{item.episode.file}: {exc}")

    errors.extend(subtitles.errors)
    return MappedOrganizeResult(
        files_placed=files_placed,
        subtitles=subtitles,
        nfos=nfos,
        errors=errors,
        extras=extras,
        series_root=series_dir,
        already_placed=repaired_pairs,
        subtitle_states=subtitle_states,
        subtitle_collisions=collisions,
        subtitle_locale_notes=locale_notes,
    )


@dataclass
class VerificationResult:
    """Result of verifying one mapped library."""

    checked: list[str]
    errors: list[str]


def verify_mapped_library(candidate_root: Path, episode_map: EpisodeMap) -> VerificationResult:
    """Verify expected video paths and NFO contents in one series candidate root."""
    candidate_root = candidate_root.resolve()
    series_dir = candidate_root
    checked: list[str] = []
    errors: list[str] = []

    for episode in episode_map.episodes:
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

        episode_end_text = root.findtext("episodenumberend")
        if episode.episode_end is None:
            if episode_end_text is not None:
                errors.append(
                    f"NFO mismatch {nfo}: episodenumberend={episode_end_text!r}, expected no tag"
                )
        elif episode_end_text is None:
            errors.append(
                f"NFO mismatch {nfo}: episodenumberend missing, expected {episode.episode_end!r}"
            )
        else:
            try:
                parsed_end = int(episode_end_text.strip())
            except ValueError:
                errors.append(
                    f"NFO mismatch {nfo}: episodenumberend={episode_end_text!r}, expected integer"
                )
            else:
                if parsed_end != episode.episode_end:
                    errors.append(
                        f"NFO mismatch {nfo}: episodenumberend={parsed_end!r}, "
                        f"expected {episode.episode_end!r}"
                    )

        if episode.tmdb_episode_id is not None:
            unique_id = root.find("uniqueid[@type='tmdb']")
            if unique_id is None or unique_id.text != str(episode.tmdb_episode_id):
                errors.append(f"NFO mismatch {nfo}: tmdb episode id")

    return VerificationResult(checked=checked, errors=errors)


def verify_movie(candidate_root: Path, folder_name: str) -> VerificationResult:
    """Verify one organized movie folder holds exactly one video."""
    error = folder_name_error(folder_name)
    if error is not None:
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
