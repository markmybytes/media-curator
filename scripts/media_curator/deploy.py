"""Replace, merge, promote and finalize library deployments."""

from __future__ import annotations

import os
import shutil
import xml.etree.ElementTree as ET
from dataclasses import dataclass, field
from datetime import datetime
from enum import StrEnum
from pathlib import Path
from typing import Any, Literal

from media_curator import job as job_state
from media_curator.organize import EXTRA_DIR, existing_ancestor, is_artwork

PURE_ADD_NOTE = "pure add, no backup"
MERGE_NOTE = "no backup; nothing deleted or overwritten"
MERGE_COLLISION_PREVIEW = 5
_STUB_NFO_TAGS = frozenset({"title", "season", "episode", "episodenumberend", "uniqueid"})


class DeployState(StrEnum):
    """Filesystem state classification for a deploy attempt."""

    INTACT = "intact"
    BACKED_UP = "backed_up"
    PROMOTED = "promoted"
    PROMOTED_PURE_ADD = "promoted_pure_add"
    PROMOTED_UNRECORDED = "promoted_unrecorded"
    AMBIGUOUS = "ambiguous"


@dataclass(slots=True)
class ReplaceResult:
    """Outcome of a candidate replacement."""

    destination: Path
    inherited: list[tuple[Path, Path]] = field(default_factory=list)
    inherited_overwrites: list[tuple[Path, Path]] = field(default_factory=list)
    backup: Path | None = None
    missing_files: list[Path] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)
    notes: list[str] = field(default_factory=list)
    stays_in_place: list[Path] = field(default_factory=list)
    extras: list[tuple[Path, Path]] = field(default_factory=list)
    extras_skipped: list[Path] = field(default_factory=list)
    extras_backup: Path | None = None


@dataclass(slots=True)
class MergeResult:
    """Outcome of a season merge into an existing destination season."""

    destination: Path
    moves: list[tuple[Path, Path]] = field(default_factory=list)
    skipped: list[Path] = field(default_factory=list)
    collisions: list[Path] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)
    notes: list[str] = field(default_factory=list)
    extras: list[tuple[Path, Path]] = field(default_factory=list)
    extras_skipped: list[Path] = field(default_factory=list)


def _season_of_extra_relative(rel: Path) -> int | None:
    if len(rel.parts) < 2:
        return None
    name = rel.parts[0].lower()
    digits = name[7:].strip() if name.startswith("season ") else ""
    return int(digits) if digits.isdigit() else None


def _season_folder_padded(root: Path) -> bool:
    if not root.is_dir():
        return True
    votes: list[bool] = []
    for child in sorted(root.iterdir(), key=lambda path: path.name.casefold()):
        if not child.is_dir():
            continue
        name = child.name
        if not name.casefold().startswith("season "):
            continue
        digits = name[7:].strip()
        if digits.isdigit():
            votes.append(len(digits) > 1)
    if not votes:
        return True
    padded = sum(votes)
    if padded * 2 != len(votes):
        return padded * 2 > len(votes)
    return votes[0]


def _season_folder_name(root: Path, season: int) -> str:
    if _season_folder_padded(root):
        return f"Season {season:02d}"
    return f"Season {season}"


def _extra_relative(rel: Path, target_root: Path) -> Path:
    season = _season_of_extra_relative(rel)
    if season is None:
        return rel
    return Path(_season_folder_name(target_root, season), *rel.parts[1:])


def _carry_extras(
    candidate_root: Path,
    target_root: Path,
    *,
    dry_run: bool,
    exclude_season: int | None = None,
) -> tuple[list[tuple[Path, Path]], list[Path], list[str]]:
    source = candidate_root / EXTRA_DIR
    if not source.is_dir():
        return [], [], []
    destination_root = target_root / EXTRA_DIR
    moved: list[tuple[Path, Path]] = []
    skipped: list[Path] = []
    errors: list[str] = []
    for src in sorted(source.rglob("*")):
        if not src.is_file():
            continue
        rel = src.relative_to(source)
        if exclude_season is not None and _season_of_extra_relative(rel) == exclude_season:
            continue
        dst = destination_root / _extra_relative(rel, target_root)
        if dst.exists():
            skipped.append(dst)
            continue
        if dry_run:
            moved.append((src, dst))
            continue
        try:
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.move(str(src), str(dst))
        except OSError as exc:
            errors.append(f"EXTRA move failed: {src} -> {dst}: {exc}")
            continue
        moved.append((src, dst))
    return moved, skipped, errors


def _season_extras_transfer(
    candidate_root: Path,
    target_root: Path,
    season: int,
    *,
    replace: bool,
    dry_run: bool,
) -> tuple[Path | None, list[tuple[Path, Path]], list[Path], list[str]]:
    source = _season_dir(candidate_root / EXTRA_DIR, season)
    if not source.is_dir():
        return None, [], [], []
    destination = target_root / EXTRA_DIR / _season_folder_name(target_root, season)
    backup: Path | None = None
    moved: list[tuple[Path, Path]] = []
    skipped: list[Path] = []
    errors: list[str] = []
    if replace and destination.exists():
        backup = _backup_path(destination)
        if not dry_run:
            try:
                destination.rename(backup)
            except OSError as exc:
                return (
                    None,
                    [],
                    [],
                    [f"EXTRA backup rename failed: {destination} -> {backup}: {exc}"],
                )
    for src in sorted(source.rglob("*")):
        if not src.is_file():
            continue
        dst = destination / src.relative_to(source)
        if not replace and dst.exists():
            skipped.append(dst)
            continue
        if dry_run:
            moved.append((src, dst))
            continue
        try:
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.move(str(src), str(dst))
        except OSError as exc:
            errors.append(f"EXTRA move failed: {src} -> {dst}: {exc}")
            continue
        moved.append((src, dst))
    return backup, moved, skipped, errors


def _require_dir(path: Path, label: str) -> None:
    if not path.is_dir():
        raise ValueError(f"{label} is not a directory: {path}")


def _season_dir(root: Path, season: int) -> Path:
    padded = root / f"Season {season:02d}"
    return padded if padded.is_dir() else root / f"Season {season}"


def _is_season_named(path: Path) -> bool:
    name = path.name.lower()
    return name.startswith("season ") and name[7:].strip().isdigit()


def _is_inheritable(rel: Path) -> bool:
    return is_artwork(rel) or rel.name.lower().endswith(".nfo")


def _parse_episode_nfo(path: Path) -> tuple[tuple[int, int, bool] | None, bool]:
    """Return ((season, episode, rich), malformed) from an episode NFO's content."""
    try:
        root = ET.parse(path).getroot()
    except OSError, ET.ParseError:
        return None, True
    if root.tag.lower() != "episodedetails":
        return None, False
    season_text = root.findtext("season")
    episode_text = root.findtext("episode")
    if season_text is None or episode_text is None:
        return None, True
    try:
        season = int(season_text.strip())
        episode = int(episode_text.strip())
    except ValueError:
        return None, True
    rich = any(child.tag.lower() not in _STUB_NFO_TAGS for child in root)
    return (season, episode, rich), False


def _inherit(
    src_root: Path,
    dst_root: Path,
    result: ReplaceResult,
    *,
    dry_run: bool,
) -> None:
    target_rich: dict[tuple[int, int], Path] = {}
    for src in sorted(src_root.rglob("*")):
        rel = src.relative_to(src_root)
        if not src.is_file():
            continue
        if rel.name.lower().endswith(".nfo"):
            details, malformed = _parse_episode_nfo(src)
            if malformed:
                result.notes.append(f"Unparseable NFO ignored: {src}")
            elif details is not None and details[2]:
                target_rich[(details[0], details[1])] = src
        if not _is_inheritable(rel):
            continue
        dst = dst_root / rel
        if dst.exists():
            continue
        result.inherited.append((src, dst))
        if dry_run:
            continue
        try:
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(src, dst)
        except OSError as e:
            result.inherited.pop()
            result.errors.append(f"Inherit failed: {src} -> {dst}: {e}")

    for dst in sorted(dst_root.rglob("*")):
        if not dst.is_file() or dst.suffix.lower() != ".nfo":
            continue
        details, malformed = _parse_episode_nfo(dst)
        if malformed:
            result.notes.append(f"Unparseable NFO ignored: {dst}")
            continue
        if details is None or details[2]:
            continue
        target = target_rich.get((details[0], details[1]))
        if target is None:
            continue
        result.inherited_overwrites.append((target, dst))
        if dry_run:
            continue
        try:
            shutil.copy2(target, dst)
        except OSError as e:
            result.inherited_overwrites.pop()
            result.errors.append(f"Inherit overwrite failed: {target} -> {dst}: {e}")


def _blocking_missing(source: Path, destination: Path) -> list[Path]:
    if not destination.is_dir():
        return []
    missing: list[Path] = []
    for path in sorted(destination.rglob("*")):
        if not path.is_file():
            continue
        rel = path.relative_to(destination)
        if _is_inheritable(rel) or (source / rel).exists():
            continue
        missing.append(path)
    return missing


def ensure_same_device(candidate: Path, destination: Path) -> None:
    """Refuse a deploy whose candidate and destination are not on one device."""
    candidate_probe = existing_ancestor(candidate)
    destination_probe = existing_ancestor(destination)
    candidate_dev = os.stat(candidate_probe).st_dev
    destination_dev = os.stat(destination_probe).st_dev
    if candidate_dev == destination_dev:
        return
    candidate_anchor = candidate_probe.resolve().anchor
    destination_anchor = destination_probe.resolve().anchor
    if candidate_anchor != destination_anchor:
        raise ValueError(
            f"Cross-device deploy refused: candidate {candidate} ({candidate_anchor}) and "
            f"destination {destination} ({destination_anchor}) are on different roots"
        )
    raise ValueError(
        f"Ambiguous device check refused: candidate {candidate} and destination {destination} "
        f"report different devices ({candidate_dev} vs {destination_dev}) on the same root "
        f"{candidate_anchor}"
    )


def _backup_path(destination: Path) -> Path:
    return destination.with_name(f"{destination.name}.backup-{datetime.now():%Y%m%d-%H%M%S}")


def _collect_stays_in_place(candidate_root: Path, source: Path, result: ReplaceResult) -> None:
    requested = source.resolve()
    for child in sorted(candidate_root.iterdir()):
        if not child.is_dir() or not _is_season_named(child):
            continue
        if child.resolve() == requested:
            continue
        result.stays_in_place.append(child)
        result.notes.append(f"{child} stays in place (not moved)")


def replace_candidate(
    candidate_root: Path,
    target_root: Path,
    *,
    scope: Literal["series", "season"],
    season: int | None = None,
    dry_run: bool = False,
    delete: bool = False,
) -> ReplaceResult:
    """Promote a candidate show/season over the existing target."""
    _require_dir(candidate_root, "Candidate")
    _require_dir(target_root, "Target")

    source: Path
    pure_add = False
    match scope:
        case "season":
            if season is None or season < 0:
                raise ValueError("Season scope requires season >= 0")
            source = _season_dir(candidate_root, season)
            if not source.is_dir():
                raise ValueError(f"Candidate season directory missing: {source}")
            existing = _season_dir(target_root, season)
            if existing.is_dir():
                destination = existing
            else:
                destination = target_root / _season_folder_name(target_root, season)
                pure_add = True
        case "series":
            source = candidate_root
            destination = target_root
        case _:
            raise ValueError(f"Unknown scope: {scope}")

    ensure_same_device(source, destination)

    result = ReplaceResult(destination=destination)
    result.missing_files = _blocking_missing(source, destination)
    if result.missing_files and not delete:
        names = ", ".join(path.name for path in result.missing_files[:5])
        more = " ..." if len(result.missing_files) > 5 else ""
        result.errors.append(
            f"Candidate is missing {len(result.missing_files)} target file(s): {names}{more}; "
            "pass --delete to replace anyway (--delete deletes nothing; "
            "target-unique files are moved into the backup)"
        )
        return result
    if pure_add:
        result.notes.append(PURE_ADD_NOTE)
    else:
        _inherit(destination, source, result, dry_run=dry_run)
        if result.errors:
            return result

    if dry_run:
        if scope == "season":
            assert season is not None
            _collect_stays_in_place(candidate_root, source, result)
            _plan_season_extras(
                candidate_root, target_root, season, pure_add=pure_add, result=result
            )
        if pure_add:
            return result
        result.backup = _backup_path(destination)
        return result

    if pure_add:
        try:
            source.rename(destination)
        except OSError as e:
            result.errors.append(f"Promote rename failed: {source} -> {destination}: {e}")
            return result
        if scope == "season":
            assert season is not None
            _apply_season_extras(candidate_root, target_root, season, pure_add=True, result=result)
        return result

    backup = _backup_path(destination)
    result.backup = backup

    try:
        destination.rename(backup)
    except OSError as e:
        result.backup = None
        result.errors.append(f"Backup rename failed: {destination} -> {backup}: {e}")
        return result

    try:
        source.rename(destination)
    except OSError as e:
        result.errors.append(f"Promote rename failed: {source} -> {destination}: {e}")
        try:
            backup.rename(destination)
        except OSError as rollback_error:
            result.errors.append(f"Rollback failed: {backup} -> {destination}: {rollback_error}")
        else:
            result.backup = None
    else:
        if scope == "season":
            assert season is not None
            _apply_season_extras(candidate_root, target_root, season, pure_add=False, result=result)

    return result


def _season_extras_plan(
    candidate_root: Path,
    target_root: Path,
    season: int,
    *,
    pure_add: bool,
    dry_run: bool,
) -> tuple[Path | None, list[tuple[Path, Path]], list[Path], list[str]]:
    backup, season_moves, season_skipped, transfer_errors = _season_extras_transfer(
        candidate_root, target_root, season, replace=not pure_add, dry_run=dry_run
    )
    carry_moves, carry_skipped, carry_errors = _carry_extras(
        candidate_root, target_root, dry_run=dry_run, exclude_season=season
    )
    return (
        backup,
        season_moves + carry_moves,
        season_skipped + carry_skipped,
        transfer_errors + carry_errors,
    )


def _plan_season_extras(
    candidate_root: Path,
    target_root: Path,
    season: int,
    *,
    pure_add: bool,
    result: ReplaceResult,
) -> None:
    backup, moved, skipped, errors = _season_extras_plan(
        candidate_root, target_root, season, pure_add=pure_add, dry_run=True
    )
    result.extras_backup = backup
    result.extras.extend(moved)
    result.extras_skipped.extend(skipped)
    result.errors.extend(errors)


def _apply_season_extras(
    candidate_root: Path,
    target_root: Path,
    season: int,
    *,
    pure_add: bool,
    result: ReplaceResult,
) -> None:
    backup, moved, skipped, errors = _season_extras_plan(
        candidate_root, target_root, season, pure_add=pure_add, dry_run=False
    )
    result.extras_backup = backup
    result.extras.extend(moved)
    result.extras_skipped.extend(skipped)
    result.errors.extend(errors)


def promote_candidate(
    candidate_root: Path,
    destination: Path,
    *,
    dry_run: bool = False,
) -> ReplaceResult:
    """Move a new candidate into a library path that does not exist yet."""
    _require_dir(candidate_root, "Candidate")
    if destination.exists():
        raise ValueError(f"Destination already exists: {destination}")

    ensure_same_device(candidate_root, destination)

    result = ReplaceResult(destination=destination)
    if dry_run:
        return result

    try:
        destination.parent.mkdir(parents=True, exist_ok=True)
        candidate_root.rename(destination)
    except OSError as exc:
        result.errors.append(f"Promote rename failed: {candidate_root} -> {destination}: {exc}")
    return result


def merge_candidate(
    candidate_root: Path,
    target_root: Path,
    season: int,
    *,
    dry_run: bool = False,
) -> MergeResult:
    """Merge files the destination season lacks from a candidate season folder."""
    _require_dir(candidate_root, "Candidate")
    _require_dir(target_root, "Target")
    if season < 0:
        raise ValueError("Season must be >= 0")
    source = _season_dir(candidate_root, season)
    if not source.is_dir():
        raise ValueError(f"Candidate season directory missing: {source}")
    destination = _season_dir(target_root, season)
    if not destination.is_dir():
        raise ValueError(
            f"Destination season directory missing: {destination}; "
            "use `deploy replace` for a pure add"
        )

    ensure_same_device(source, destination)

    result = MergeResult(destination=destination)
    result.notes.append(MERGE_NOTE)
    destination_nfo_keys: dict[tuple[int, int], Path] = {}
    for path in sorted(destination.rglob("*.nfo")):
        if not path.is_file():
            continue
        details, malformed = _parse_episode_nfo(path)
        if malformed:
            result.notes.append(f"Unparseable NFO ignored: {path}")
        elif details is not None:
            destination_nfo_keys[(details[0], details[1])] = path
    for src in sorted(source.rglob("*")):
        if not src.is_file():
            continue
        rel = src.relative_to(source)
        dst = destination / rel
        if rel.name.lower().endswith(".nfo"):
            details, malformed = _parse_episode_nfo(src)
            if malformed:
                result.notes.append(f"Unparseable NFO ignored: {src}")
            elif details is not None and (details[0], details[1]) in destination_nfo_keys:
                result.skipped.append(destination_nfo_keys[(details[0], details[1])])
                continue
        if not dst.exists():
            result.moves.append((src, dst))
        elif dst.stat().st_size == src.stat().st_size:
            result.skipped.append(dst)
        else:
            result.collisions.append(dst)

    if result.collisions:
        names = ", ".join(
            str(path.relative_to(destination))
            for path in result.collisions[:MERGE_COLLISION_PREVIEW]
        )
        more = " ..." if len(result.collisions) > MERGE_COLLISION_PREVIEW else ""
        result.errors.append(
            f"Destination collision with different size ({len(result.collisions)}): "
            f"{names}{more}; merge aborted before any write"
        )
        return result

    if dry_run:
        result.extras, result.extras_skipped, extra_errors = _carry_extras(
            candidate_root, target_root, dry_run=True
        )
        result.errors.extend(extra_errors)
        return result

    for src, dst in result.moves:
        try:
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.move(str(src), str(dst))
        except OSError as exc:
            result.errors.append(f"Merge move failed: {src} -> {dst}: {exc}")
    result.extras, result.extras_skipped, extra_errors = _carry_extras(
        candidate_root, target_root, dry_run=False
    )
    result.errors.extend(extra_errors)
    return result


def _backups_for(destination: Path) -> list[Path]:
    parent = destination.parent
    if not parent.is_dir():
        return []
    prefix = f"{destination.name}.backup-"
    return sorted(child for child in parent.iterdir() if child.name.startswith(prefix))


def _path_key(value: str | Path) -> str:
    try:
        resolved = Path(value).expanduser().resolve(strict=False)
    except OSError, RuntimeError:
        resolved = Path(value)
    return os.path.normcase(str(resolved)).replace("\\", "/").rstrip("/")


def _same_or_nested_path(left: str, right: str) -> bool:
    left_key = _path_key(left)
    right_key = _path_key(right)
    return (
        left_key == right_key
        or left_key.startswith(right_key + "/")
        or right_key.startswith(left_key + "/")
    )


def _history_references_task(job_data: dict[str, Any], destination: Path, task: str) -> bool:
    entries = job_data.get("history")
    if not isinstance(entries, list):
        return False
    for entry in entries:
        match entry:
            case {"task": entry_task, "detail": str() as detail} if entry_task == task:
                recorded = (
                    detail.split("promoted into ", 1)[1].strip()
                    if "promoted into " in detail
                    else detail
                )
                if recorded and _same_or_nested_path(recorded, str(destination)):
                    return True
    return False


def _history_references_pure_add(job_data: dict[str, Any], destination: Path) -> bool:
    return _history_references_task(job_data, destination, "deploy_replace_pure_add")


def inspect_deploy_state(
    candidate_root: Path | str,
    destination_root: Path | str,
    *,
    job_data: dict[str, Any],
) -> dict[str, Any]:
    """Classify the filesystem state left by a deploy attempt."""
    candidate = Path(candidate_root)
    destination = Path(destination_root)
    candidate_exists = candidate.exists()
    destination_exists = destination.exists()
    backups = _backups_for(destination)
    backup_exists = bool(backups)
    pure_add_history = _history_references_pure_add(job_data, destination)
    deploy_new_history = _history_references_task(job_data, destination, "deploy_new")
    gate_fields_ok = (
        job_state.STAGE_RANKS.get(str(job_data.get("stage")), -1) >= job_state.STAGE_RANKS["verify"]
        and job_data.get("verify_status") == "passed"
    )

    match candidate_exists, destination_exists, backup_exists:
        case _, True, False if pure_add_history:
            state = DeployState.PROMOTED_PURE_ADD
        case False, True, False if deploy_new_history:
            state = DeployState.PROMOTED
        case False, True, False if gate_fields_ok:
            state = DeployState.PROMOTED_UNRECORDED
        case True, True, _:
            state = DeployState.INTACT
        case True, False, True:
            state = DeployState.BACKED_UP
        case False, True, True:
            state = DeployState.PROMOTED
        case _:
            state = DeployState.AMBIGUOUS

    return {
        "state": state,
        "candidate_root": str(candidate),
        "destination_root": str(destination),
        "candidate_exists": candidate_exists,
        "destination_exists": destination_exists,
        "backup_exists": backup_exists,
        "backups": [str(path) for path in backups],
        "pure_add_history": pure_add_history,
    }
