"""Command-line interface for media-curator."""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import tempfile
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from media_curator import __version__, config, job, output, preflight
from media_curator import init as init_mod
from media_curator.deploy import (
    MERGE_COLLISION_PREVIEW,
    PURE_ADD_NOTE,
    inspect_deploy_state,
    merge_candidate,
    promote_candidate,
    replace_candidate,
)
from media_curator.fileops import atomic_write_bytes
from media_curator.inspect_diff import diff_trees
from media_curator.mapping import MappingError, load
from media_curator.media import InspectError, classify_extension, frames, probe
from media_curator.organize import (
    generate_mapped_episode_nfos,
    organize_mapped_series,
    organize_movie,
    stage_copy,
    verify_mapped_library,
    verify_movie,
)
from media_curator.services import (
    NotionClient,
    NotionConfig,
    NotionError,
    QBitClient,
    QBitError,
    number,
    qbit_config_from_env,
    select,
    selected_summary,
    title,
)
from media_curator.split import SplitPlanError, load_split_plan, split_staging
from media_curator.status import NOTION_READ_PROPERTIES, collect_status, normalize_notion_page
from media_curator.subtitles import (
    apply_subtitle_renames,
    place_movie_subtitles,
    place_staged_subtitles,
)
from media_curator.sync import sync_status

type CLIArgs = Sequence[str] | None
type Handler = Callable[[argparse.Namespace], int]

NOTION_STATUS_CHOICES = ("Downloading", "Organizing", "Blocked")
JOB_SUFFIX_PATTERN = re.compile(r"^[a-z0-9]{1,8}(-[a-z0-9]{1,8})*$")
JOB_SUFFIX_MAX_LENGTH = 16


@dataclass(frozen=True)
class Argument:
    """One argparse argument declaration."""

    flags: tuple[str, ...]
    kwargs: dict[str, Any]


@dataclass(frozen=True)
class Command:
    """A leaf command: parser help text, arguments and handler."""

    name: str
    help: str
    handler: Handler
    arguments: tuple[Argument, ...] = ()


@dataclass(frozen=True)
class Group:
    """A command group with required nested subcommands."""

    name: str
    help: str
    dest: str
    children: tuple[Command | Group, ...]


type Entry = Command | Group


def _arg(*flags: str, **kwargs: Any) -> Argument:
    return Argument(flags, kwargs)


def _positive_int(value: str) -> int:
    parsed = int(value)
    if parsed < 1:
        raise argparse.ArgumentTypeError(f"must be a positive integer: {value}")
    return parsed


def _job_suffix(value: str) -> str:
    if len(value) > JOB_SUFFIX_MAX_LENGTH or not JOB_SUFFIX_PATTERN.fullmatch(value):
        raise argparse.ArgumentTypeError(
            "job suffix must be lowercase letters/digits separated by hyphens, max 16 characters"
        )
    return value


def _frame_positions(value: str) -> list[float]:
    """Parse comma-separated percentages into 0-1 frame positions."""
    try:
        numbers = [float(part.strip()) for part in value.split(",") if part.strip()]
    except ValueError as exc:
        raise argparse.ArgumentTypeError(f"invalid frame positions: {value}") from exc
    if not numbers or any(not 0 < percent <= 100 for percent in numbers):
        raise argparse.ArgumentTypeError(f"frame percentages must be positive and <= 100: {value}")
    return [percent / 100.0 for percent in numbers]


def _non_empty(value: str) -> str:
    if not value.strip():
        raise argparse.ArgumentTypeError("must not be empty")
    return value


def _normalized_path(value: str) -> Path:
    return Path(config.normalize_path(value))


def _qbit_root_path(value: str) -> str:
    return config.strip_trailing_separators(_non_empty(value))


_RUNTIME_ROOT = _arg(
    "--runtime-root", type=_normalized_path, help="Runtime data root directory (optional)"
)
_DRY_RUN = _arg("--dry-run", action="store_true", help="Print the plan without writing (optional)")
_JOB_OPTIONAL = _arg("--job", type=Path, help="Job JSON file (optional)")
_JOB_REQUIRED = _arg("--job", type=Path, required=True, help="Job JSON file (required)")


def _add_entry(subparsers: Any, entry: Entry) -> None:
    parser = subparsers.add_parser(
        entry.name, help=entry.help, description=entry.help, allow_abbrev=False
    )
    if isinstance(entry, Command):
        for argument in entry.arguments:
            parser.add_argument(*argument.flags, **dict(argument.kwargs))
        parser.set_defaults(handler=entry.handler)
        return
    nested = parser.add_subparsers(dest=entry.dest, required=True)
    for child in entry.children:
        _add_entry(nested, child)


def build_parser() -> argparse.ArgumentParser:
    """Build the command-line parser."""
    parser = argparse.ArgumentParser(
        prog="media-curator",
        description="Deterministic media organization worker",
        allow_abbrev=False,
    )
    parser.add_argument(
        "--version", action="version", version=__version__, help="Show the version and exit"
    )
    subparsers = parser.add_subparsers(dest="command")
    for entry in _COMMANDS:
        _add_entry(subparsers, entry)
    return parser


def _load_share_env(runtime_root: str | None) -> None:
    """Load <runtime_root>/.media-curator/.env without overriding real env."""
    if not runtime_root:
        return
    root = Path(runtime_root)
    if not root.is_dir():
        return
    config.read_env_text(root / ".media-curator" / ".env")
    config.load_share_env(runtime_root)


def notion_client() -> NotionClient:
    """Build a Notion client from the environment."""
    token = os.environ.get("MC_NOTION_TOKEN")
    if not token:
        raise ValueError("MC_NOTION_TOKEN is required")
    return NotionClient(NotionConfig(token=token))


def qbit_client() -> QBitClient:
    """Build a qBittorrent client from the environment."""
    return QBitClient(qbit_config_from_env())


def notion_data_source_id() -> str:
    """Read the Notion data source id from the environment."""
    value = os.environ.get("MC_NOTION_DATA_SOURCE_ID")
    if not value:
        raise ValueError("MC_NOTION_DATA_SOURCE_ID is required")
    return value


def _emit_job(payload: dict[str, Any], job_path: Path | None) -> None:
    """Emit a payload, naming the job when one was supplied."""
    if job_path is not None:
        payload["job"] = str(job_path)
    output.emit(payload)


def _record_history(job_path: Path, task: str, detail: str) -> None:
    """Append an ok history entry and stamp the host on the job."""
    job.append_history(job_path, task=task, detail=detail, outcome="ok")
    job.stamp_host(job_path)


def _runtime_root(args: argparse.Namespace) -> Path | None:
    root, _source = config.runtime_root_from(args.runtime_root)
    return Path(root) if root is not None else None


def _require_job(path: Path) -> dict[str, Any]:
    """Load, validate and host-guard a required job before the operation runs."""
    return job.guard_host(path)


def _stage_at_least(current: str, target: str) -> str:
    """Return the later of two stages, so a job update never regresses."""
    return target if job.STAGE_RANKS[target] > job.STAGE_RANKS[current] else current


def _require_verified(state: dict[str, Any]) -> None:
    """Refuse deployment until verification passed."""
    if state.get("verify_status") != "passed":
        found = state.get("verify_status")
        raise ValueError(f"Job verify_status must be 'passed' before deploy, found {found!r}")


def _locale_note_payload(entries: Sequence[dict[str, object]]) -> list[dict[str, str]]:
    """Make locale note entries JSON-safe by stringifying their path values."""
    return [{"video": str(entry.get("video")), "note": str(entry.get("note"))} for entry in entries]


def _collision_payload(entries: Sequence[dict[str, object]]) -> list[dict[str, object]]:
    """Make collision entries JSON-safe by stringifying their path values."""
    payload: list[dict[str, object]] = []
    for entry in entries:
        sources = entry.get("sources")
        payload.append(
            {
                "video": str(entry.get("video")),
                "sources": [str(source) for source in sources] if isinstance(sources, list) else [],
                "normalized": entry.get("normalized"),
            }
        )
    return payload


def _run_qbit_list(args: argparse.Namespace) -> int:
    torrents = qbit_client().torrents(args.hash or None)
    if args.complete:
        torrents = [torrent for torrent in torrents if torrent.is_complete]
    output.emit(
        {
            "torrents": [
                {
                    "hash": torrent.hash,
                    "name": torrent.name,
                    "state": torrent.state,
                    "progress": torrent.progress,
                    "completion_on": torrent.completion_on,
                    "content_path": torrent.content_path,
                    "save_path": torrent.save_path,
                    "size": torrent.size,
                    "complete": torrent.is_complete,
                }
                for torrent in torrents
            ]
        }
    )
    return 0


def _run_qbit_export(args: argparse.Namespace) -> int:
    archive_path: Path | None = None
    if args.archive_dir is not None:
        archive_path = args.archive_dir / f"{args.hash[:12]}.torrent"
    if args.dry_run:
        planned: dict[str, Any] = {"exported": str(args.destination)}
        if archive_path is not None:
            planned["archived"] = str(archive_path)
        output.emit({"dry_run": True, "hash": args.hash, "planned": planned})
        return 0
    qbit_client().export_torrent(args.hash, args.destination)
    payload: dict[str, Any] = {"exported": str(args.destination), "hash": args.hash}
    if archive_path is not None:
        atomic_write_bytes(archive_path, args.destination.read_bytes())
        payload["archived"] = str(archive_path)
    output.emit(payload)
    return 0


def _run_qbit_files(args: argparse.Namespace) -> int:
    files = qbit_client().torrent_files(args.hash)
    output.emit({"hash": args.hash, "files": files, "summary": selected_summary(files)})
    return 0


def _notion_filter(args: argparse.Namespace) -> dict[str, Any] | None:
    property_name = args.destination
    conditions: list[dict[str, Any]] = []
    if args.status:
        conditions.append({"property": "Status", "select": {"equals": args.status}})
    if property_name:
        conditions.append({"property": "Destination", "select": {"equals": property_name}})
    if not conditions:
        return None
    if len(conditions) == 1:
        return conditions[0]
    return {"and": conditions}


def _run_notion_list(args: argparse.Namespace) -> int:
    client = notion_client()
    data_source_id = notion_data_source_id()
    filter_value = _notion_filter(args)
    limit: int | None = args.limit
    rows: list[dict[str, Any]] = []
    cursor: str | None = None
    limited = False
    while True:
        page_size = 100 if limit is None else max(1, min(limit - len(rows), 100))
        response = client.query_data_source(
            data_source_id,
            filter_value=filter_value,
            start_cursor=cursor,
            page_size=page_size,
            property_names=list(NOTION_READ_PROPERTIES),
        )
        results = response.get("results", [])
        rows.extend(normalize_notion_page(page) for page in results if isinstance(page, dict))
        has_more = bool(response.get("has_more"))
        cursor = response.get("next_cursor")
        if limit is not None and len(rows) >= limit:
            if len(rows) > limit or has_more:
                limited = True
            rows = rows[:limit]
            break
        if not has_more or not cursor:
            break
    output.emit({"rows": rows, "limited": limited})
    return 0


def _run_notion_set_status(args: argparse.Namespace) -> int:
    properties = {"Status": select(args.status)}
    if args.dry_run:
        output.emit(
            {"dry_run": True, "page_id": args.page_id, "planned": {"properties": properties}}
        )
        return 0
    page = notion_client().update_page_properties(args.page_id, properties)
    output.emit({"page_id": args.page_id, "status": args.status, "updated": page.get("id")})
    return 0


def _run_notion_row_create(args: argparse.Namespace) -> int:
    properties: dict[str, Any] = {
        "Name": title(args.title),
        "Destination": select(args.destination),
        "Status": select("Todo"),
    }
    if args.season is not None:
        properties["Season"] = number(args.season)
    if args.year is not None:
        properties["Release Year"] = number(args.year)
    if args.tmdb_id is not None:
        properties["TMDB ID"] = number(args.tmdb_id)
    if args.dry_run:
        output.emit({"dry_run": True, "planned": {"properties": properties}})
        return 0
    page = notion_client().create_page(notion_data_source_id(), properties)
    output.emit({"page_id": page.get("id"), "url": page.get("url")})
    return 0


def _run_diff(args: argparse.Namespace) -> int:
    for root in (args.a_root, args.b_root):
        if not root.is_dir():
            raise NotADirectoryError(root)
    output.emit(diff_trees(args.a_root, args.b_root))
    return 0


def _run_probe(args: argparse.Namespace) -> int:
    output.emit(probe(args.file))
    return 0


def _run_frames(args: argparse.Namespace) -> int:
    path: Path = args.file
    out_dir: Path = (
        args.out
        if args.out is not None
        else Path(tempfile.gettempdir()) / "media-curator-frames" / path.stem
    )
    runtime: float | None = args.runtime
    if runtime is None:
        info = probe(path)
        runtime_value = info.get("runtime_seconds")
        runtime = runtime_value if isinstance(runtime_value, float) else None
    outputs = frames(path, args.at, out_dir, runtime_seconds=runtime)
    output.emit({"frames": output.path_list(outputs)})
    return 0


def _run_context_init(args: argparse.Namespace) -> int:
    """Fill, append notes to, or refuse CONTEXT.md through ``context init``."""
    result = init_mod.fill_context_file(args.file, args.note, dry_run=args.dry_run)
    if args.dry_run:
        result["planned"] = {"file": result["file"], "content": result["content"]}
    output.emit(result)
    return 0


def _run_status(args: argparse.Namespace) -> int:
    notion = None
    data_source_id = None
    qbit = None
    source_errors: list[str] = []
    if args.source in ("all", "notion"):
        try:
            notion = notion_client()
            data_source_id = notion_data_source_id()
        except ValueError as exc:
            notion = None
            data_source_id = None
            source_errors.append(str(exc))
    if args.source in ("all", "qbittorrent"):
        try:
            qbit = qbit_client()
        except ValueError as exc:
            source_errors.append(str(exc))

    runtime_root = _runtime_root(args)
    if args.source in ("all", "job") and args.job is None and runtime_root is None:
        source_errors.append(
            "job source requires --job, --runtime-root or runtime_root in config.json"
        )

    status_args: dict[str, Any] = {
        "runtime_root": runtime_root,
        "job_path": args.job,
        "stage": args.stage,
        "notion_status": args.notion_status,
        "qbit_state": args.qbit_state,
        "notion_client": notion,
        "qbit_client": qbit,
        "include_notion": args.source in ("all", "notion"),
        "include_qbit": args.source in ("all", "qbittorrent"),
        "include_jobs": args.source in ("all", "job"),
    }
    if data_source_id is not None:
        status_args["data_source_id"] = data_source_id
    report = collect_status(**status_args)
    payload = report.to_dict()
    payload["errors"] = [*(payload.get("errors") or []), *source_errors]
    output.emit(payload)
    return 1 if payload["errors"] else 0


def _run_preflight(args: argparse.Namespace) -> int:
    payload = preflight.run_preflight(runtime_root_flag=args.runtime_root, live=args.live)
    output.emit(payload)
    contract = payload.get("config")
    config_missing = bool(contract and contract.get("missing"))
    return 0 if payload["state"] == "ready" and not config_missing and not payload["errors"] else 1


def _run_init(args: argparse.Namespace) -> int:
    notion = None
    qbit = None
    build_errors: list[str] = []
    if args.live:
        if os.environ.get("MC_NOTION_TOKEN"):
            try:
                notion = notion_client()
            except ValueError as exc:
                notion = None
                build_errors.append(f"Notion client not built: {exc}")
        if os.environ.get("MC_QBIT_URL"):
            try:
                qbit = qbit_client()
            except ValueError as exc:
                qbit = None
                build_errors.append(f"qBittorrent client not built: {exc}")
    runtime_root, _source = config.runtime_root_from(args.runtime_root)
    if runtime_root is None:
        raise ValueError(
            "runtime_root is not set: pass --runtime-root <path> or set runtime_root in config.json"
        )
    report = init_mod.run_init(
        Path(runtime_root),
        live=args.live,
        notion_client=notion,
        qbit_client=qbit,
        qbit_mount=args.qbit_mount,
        qbit_root=args.qbit_root,
    )
    report.errors.extend(build_errors)
    output.emit(report.to_dict())
    return 1 if report.errors else 0


def _sync_job_paths(job_path: Path | None, runtime_root: Path | None) -> list[Path]:
    if job_path is not None:
        return [job_path] if job_path.is_file() else []
    if runtime_root is None:
        return []
    directory = job.jobs_dir(runtime_root)
    if not directory.is_dir():
        return []
    return sorted(path for path in directory.glob("*.json") if path.is_file())


def _run_task_sync(args: argparse.Namespace) -> int:
    source_errors = [
        f"{name} is required" for name in config.REQUIRED_SECRETS if not os.environ.get(name)
    ]
    runtime_root = _runtime_root(args)
    if args.job is None and runtime_root is None:
        source_errors.append(
            "job source requires --job, --runtime-root or runtime_root in config.json"
        )
    if source_errors:
        output.emit({"errors": source_errors})
        return 1

    job_paths = _sync_job_paths(args.job, runtime_root)
    for path in job_paths:
        try:
            job.guard_host(path)
        except ValueError as exc:
            if "was last mutated" in str(exc):
                output.emit({"errors": [str(exc)]})
                return 1

    notion = notion_client()
    data_source_id = notion_data_source_id()
    qbit = qbit_client()
    report = collect_status(
        runtime_root=runtime_root,
        job_path=args.job,
        notion_client=notion,
        qbit_client=qbit,
        data_source_id=data_source_id,
    )
    if report.errors:
        output.emit(report.to_dict())
        return 1

    result = sync_status(report, notion, dry_run=args.dry_run)
    if not args.dry_run:
        for path in job_paths:
            if path.is_file():
                try:
                    job.stamp_host(path)
                except OSError, ValueError:
                    continue
    output.emit(result.to_dict())
    return 1 if result.errors else 0


def _run_subtitles(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    _require_job(job_path)
    episode_map = load(args.mapping)
    result = place_staged_subtitles(
        args.staging_root,
        args.candidate_root,
        episode_map,
        dry_run=args.dry_run,
    )
    payload: dict[str, Any] = {
        "placed": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.placed
        ],
        "skipped": output.path_list(result.skipped),
        "unpaired": output.path_list(result.unpaired),
        "subtitle_collisions": _collision_payload(result.subtitle_collisions),
        "subtitle_locale_notes": _locale_note_payload(result.subtitle_locale_notes),
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    if result.errors or result.unpaired:
        return 1
    if not args.dry_run:
        job.update(
            job_path,
            subtitle_status="complete",
            episode_map_path=str(args.mapping.resolve()),
        )
        _record_history(job_path, "subtitles", f"{args.staging_root} -> {args.candidate_root}")
    return 0


def _run_split(args: argparse.Namespace) -> int:
    try:
        plan = load_split_plan(args.plan)
    except SplitPlanError as exc:
        output.emit({"errors": [str(exc)]})
        return 1
    result = split_staging(
        args.staging_root,
        plan,
        dry_run=args.dry_run,
        copy=args.copy,
    )
    output.emit(result.to_dict())
    return 1 if result.errors else 0


def _run_subtitles_resolve(args: argparse.Namespace) -> int:
    try:
        value: object = json.loads(args.plan.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        output.emit({"errors": [f"cannot read rename plan {args.plan}: {exc}"]})
        return 1
    renames = value.get("renames") if isinstance(value, dict) else None
    if not isinstance(renames, list):
        output.emit({"errors": ["rename plan must be an object with a renames array"]})
        return 1
    result = apply_subtitle_renames(args.staging_root, renames, dry_run=args.dry_run)
    output.emit(result)
    return 1 if result["errors"] else 0


def _run_subtitles_movie(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    _require_job(job_path)
    result = place_movie_subtitles(
        args.staging_root,
        args.candidate_root,
        args.folder_name,
        dry_run=args.dry_run,
    )
    payload: dict[str, Any] = {
        "placed": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.placed
        ],
        "skipped": output.path_list(result.skipped),
        "unpaired": output.path_list(result.unpaired),
        "subtitle_collisions": _collision_payload(result.subtitle_collisions),
        "subtitle_locale_notes": _locale_note_payload(result.subtitle_locale_notes),
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    if result.errors or result.unpaired:
        return 1
    if not args.dry_run:
        job.update(job_path, subtitle_status="complete")
        _record_history(job_path, "subtitles", f"{args.staging_root} -> {args.candidate_root}")
    return 0


def _run_stage(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    job.ensure_root(state, "staging_root", args.staging_root)
    result = stage_copy(
        args.source_path,
        args.staging_root,
        dry_run=args.dry_run,
        job_path=job_path,
    )
    payload: dict[str, Any] = {
        "placed": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.placed
        ],
        "skipped": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.skipped
        ],
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    if not args.dry_run and not result.errors:
        _record_history(job_path, "stage", f"{args.source_path} -> {args.staging_root}")
    return 1 if result.errors else 0


def _validate_bind_args(args: argparse.Namespace) -> None:
    """Reject wrong-syntax values and missing host paths before any bind write."""
    values = (
        ("--runtime-root", args.runtime_root),
        ("--library-root", args.library_root),
        ("--source-path", args.source_path),
    )
    for flag, value in values:
        if value is not None and "=" in str(value):
            raise ValueError(f"{flag} must be a plain path for task bind (got {value!r})")
    if not str(args.library_root).strip():
        raise ValueError("library_root must not be empty")
    library_root = Path(args.library_root).expanduser()
    if not library_root.is_dir():
        raise ValueError(
            f"--library-root does not exist or is not a directory: {args.library_root}"
        )
    if args.source_path is not None:
        if not str(args.source_path).strip():
            raise ValueError("source_path must not be empty")
        source_path = Path(args.source_path).expanduser()
        if not source_path.exists():
            raise ValueError(f"--source-path does not exist on this host: {args.source_path}")


def _run_bind(args: argparse.Namespace) -> int:
    _validate_bind_args(args)
    job_id = job.job_id_for(args.qbit_hash, args.job_suffix)
    resolved_runtime_root = Path(args.runtime_root).expanduser().resolve()
    job_path: Path | None = args.job
    if job_path is None:
        job_path = job.job_path(resolved_runtime_root, job_id)
    staging_root: Path | None = args.staging_root
    if staging_root is None:
        staging_root = job.staging_dir(resolved_runtime_root, job_id)
    if job_path.exists():
        job.guard_host(job_path)
    fields: dict[str, Any] = {
        "notion_page_id": args.notion_page,
        "qbit_hash": args.qbit_hash,
        "runtime_root": args.runtime_root,
        "staging_root": staging_root,
        "library_root": args.library_root,
        "qbit_name": args.qbit_name,
        "source_path": args.source_path,
        "tmdb_id": args.tmdb_id,
        "job_id": job_id,
    }
    if args.dry_run:
        state = job.merge(job_path, **fields)
    else:
        state = job.bind(job_path, **fields)
        _record_history(job_path, "bind", f"qbit_hash={args.qbit_hash} job_id={job_id}")
    output.emit({**state, "job_path": str(job_path), "dry_run": args.dry_run})
    return 0


def _run_promote(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    _require_verified(state)
    result = promote_candidate(args.candidate_root, args.destination_root, dry_run=args.dry_run)
    payload: dict[str, Any] = {
        "destination": str(result.destination),
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    if result.errors:
        return 1
    if not args.dry_run:
        job.update(
            job_path,
            destination_root=str(result.destination),
            stage=_stage_at_least(state["stage"], "done"),
        )
        _record_history(job_path, "deploy_new", f"promoted into {result.destination}")
    return 0


def _run_replace(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    _require_verified(state)
    result = replace_candidate(
        args.candidate_root,
        args.target_root,
        scope=args.scope,
        season=args.season,
        dry_run=args.dry_run,
        delete=args.delete,
    )
    payload: dict[str, Any] = {
        "inherited": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.inherited
        ],
        "backup": str(result.backup) if result.backup is not None else None,
        "destination": str(result.destination),
        "missing_files": output.path_list(result.missing_files),
        "notes": result.notes,
        "stays_in_place": output.path_list(result.stays_in_place),
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    if result.errors:
        return 1
    if not args.dry_run:
        job.update(
            job_path,
            target_root=str(args.target_root),
            stage=_stage_at_least(state["stage"], "done"),
        )
        pure_add = args.scope == "season" and PURE_ADD_NOTE in result.notes
        task = "deploy_replace_pure_add" if pure_add else "deploy_replace"
        _record_history(job_path, task, f"promoted into {result.destination}")
    return 0


def _run_merge(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    _require_verified(state)
    result = merge_candidate(
        args.candidate_root,
        args.target_root,
        args.season,
        dry_run=args.dry_run,
    )
    payload: dict[str, Any] = {
        "destination": str(result.destination),
        "counts": {
            "move": len(result.moves),
            "skip_same_size": len(result.skipped),
            "collision": len(result.collisions),
        },
        "moves": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.moves
        ],
        "skipped_same_size": output.path_list(result.skipped),
        "collision_paths": output.path_list(result.collisions[:MERGE_COLLISION_PREVIEW]),
        "notes": result.notes,
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    if result.errors:
        return 1
    if not args.dry_run:
        job.update(
            job_path,
            target_root=str(args.target_root),
            stage=_stage_at_least(state["stage"], "done"),
        )
        _record_history(job_path, "deploy_merge", f"merged into {result.destination}")
    return 0


def _run_deploy_finalize(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    evidence = inspect_deploy_state(args.candidate_root, args.destination_root, job_data=state)
    gate_passed = (
        evidence["state"] in ("promoted", "promoted_pure_add", "promoted_unrecorded")
        and job.STAGE_RANKS[state["stage"]] >= job.STAGE_RANKS["verify"]
        and state.get("verify_status") == "passed"
    )
    payload: dict[str, Any] = {
        **evidence,
        "gate_passed": gate_passed,
        "dry_run": args.dry_run,
    }
    if gate_passed:
        payload["planned"] = {"stage": "done"}
    if args.dry_run or not gate_passed:
        _emit_job(payload, job_path)
        return 0 if gate_passed else 1
    if evidence["state"] == "promoted_unrecorded":
        job.update(
            job_path,
            destination_root=str(args.destination_root),
            stage=_stage_at_least(state["stage"], "done"),
        )
        _record_history(job_path, "deploy_new", f"promoted into {args.destination_root}")
    else:
        job.set_stage(job_path, "done")
    payload["stage"] = "done"
    _record_history(job_path, "deploy_finalize", f"finalized {args.destination_root}")
    _emit_job(payload, job_path)
    return 0


def _run_inventory(args: argparse.Namespace) -> int:
    root = args.path.resolve()
    if not root.is_dir():
        raise NotADirectoryError(root)

    files: list[dict[str, object]] = []
    for path in sorted(root.rglob("*")):
        if not path.is_file() or path.is_symlink():
            continue
        classification = classify_extension(path)
        files.append(
            {
                "path": path.relative_to(root).as_posix(),
                "size": path.stat().st_size,
                "role": classification.role.value,
                "method": classification.method,
            }
        )

    output.emit({"root": str(root), "files": files})
    return 0


def _run_nfo(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    episode_map = load(args.mapping)
    result = generate_mapped_episode_nfos(
        args.candidate_root,
        episode_map,
        dry_run=args.dry_run,
        force=args.force,
    )
    rewritten = bool(result.created or result.updated)
    stale_verify = rewritten and state.get("verify_status") == "passed"
    payload: dict[str, Any] = {
        "created": output.path_list(result.created),
        "updated": output.path_list(result.updated),
        "skipped": output.path_list(result.skipped),
        "errors": result.errors,
    }
    if stale_verify:
        payload["messages"] = ["NFO rewritten — re-verify required before deploy"]
        if args.dry_run:
            payload["planned"] = {"clear_verify_status": True}
    _emit_job(payload, job_path)
    if result.errors:
        return 1
    if not args.dry_run:
        fields: dict[str, Any] = {
            "nfo_status": "complete",
            "episode_map_path": str(args.mapping.resolve()),
        }
        if stale_verify:
            fields["verify_status"] = None
        job.update(job_path, **fields)
        _record_history(
            job_path,
            "nfo",
            f"{args.candidate_root} created={len(result.created)} updated={len(result.updated)}",
        )
    return 0


def _run_organize(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    episode_map = load(args.mapping)
    result = organize_mapped_series(
        args.staging_root,
        args.organize_root,
        episode_map,
        dry_run=args.dry_run,
        transfer_mode=args.transfer,
        force_nfo=args.force_nfo,
        generate_nfo=not args.no_nfo,
    )
    payload: dict[str, Any] = {
        "files_placed": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.files_placed
        ],
        "already_placed": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.already_placed
        ],
        "subtitles": {
            "placed": [
                {"source": str(source), "destination": str(destination)}
                for source, destination in result.subtitles.placed
            ],
            "errors": result.subtitles.errors,
        },
        "subtitle_states": [
            {"path": str(path), "state": label} for path, label in result.subtitle_states
        ],
        "subtitle_collisions": _collision_payload(result.subtitle_collisions),
        "subtitle_locale_notes": _locale_note_payload(result.subtitle_locale_notes),
        "extras": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.extras
        ],
        "nfos": {
            "created": output.path_list(result.nfos.created),
            "updated": output.path_list(result.nfos.updated),
            "skipped": output.path_list(result.nfos.skipped),
            "errors": result.nfos.errors,
        },
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    if result.errors or result.nfos.errors:
        return 1
    if not args.dry_run:
        fields: dict[str, Any] = {
            "media_type": "劇集",
            "episode_map_path": str(args.mapping.resolve()),
            "organize_output_root": str(args.organize_root.resolve()),
            "verify_status": None,
            "stage": _stage_at_least(state["stage"], "organize"),
        }
        if result.series_root is not None:
            fields["candidate_root"] = str(result.series_root)
        job.update(job_path, **fields)
        _record_history(
            job_path,
            "organize",
            f"{args.staging_root} -> {result.series_root or args.organize_root}",
        )
    return 0


def _run_organize_movie(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    result = organize_movie(
        args.staging_root,
        args.candidate_root,
        args.folder_name,
        dry_run=args.dry_run,
        main_video=args.main_video,
    )
    payload: dict[str, Any] = {
        "files_placed": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.files_placed
        ],
        "extras": [
            {"source": str(source), "destination": str(destination)}
            for source, destination in result.extras
        ],
        "subtitles": {
            "placed": [
                {"source": str(source), "destination": str(destination)}
                for source, destination in result.subtitles_placed
            ],
            "unpaired": output.path_list(result.subtitles_unpaired),
            "errors": result.subtitle_errors,
        },
        "subtitle_states": [
            {"path": str(path), "state": label} for path, label in result.subtitle_states
        ],
        "subtitle_collisions": _collision_payload(result.subtitle_collisions),
        "subtitle_locale_notes": _locale_note_payload(result.subtitle_locale_notes),
        "extra_videos": list(result.extra_videos),
        "skipped": output.path_list(result.skipped),
        "errors": result.errors,
    }
    _emit_job(payload, job_path)
    # Collision losers are skipped and reported, never failures.
    subtitle_failure = bool(result.subtitle_errors or result.subtitles_unpaired)
    if result.errors or subtitle_failure:
        return 1
    if not args.dry_run:
        fields: dict[str, Any] = {
            "media_type": "電影",
            "folder_name": args.folder_name,
            "verify_status": None,
            "stage": _stage_at_least(state["stage"], "organize"),
        }
        if result.movie_root is not None:
            fields["candidate_root"] = str(result.movie_root)
        job.update(job_path, **fields)
        _record_history(
            job_path,
            "organize",
            f"{args.staging_root} -> {result.movie_root or args.candidate_root}",
        )
    return 0


def _run_verify(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    episode_map = load(args.mapping)
    result = verify_mapped_library(args.candidate_root, episode_map)
    payload: dict[str, Any] = {"checked": result.checked, "errors": result.errors}
    _emit_job(payload, job_path)
    if result.errors:
        return 1
    job.update(
        job_path,
        verify_status="passed",
        stage=_stage_at_least(state["stage"], "verify"),
    )
    _record_history(job_path, "verify", f"{args.candidate_root} checked={len(result.checked)}")
    return 0


def _run_verify_movie(args: argparse.Namespace) -> int:
    job_path: Path = args.job
    state = _require_job(job_path)
    result = verify_movie(args.candidate_root, args.folder_name)
    _emit_job({"checked": result.checked, "errors": result.errors}, job_path)
    if result.errors:
        return 1
    job.update(
        job_path,
        verify_status="passed",
        stage=_stage_at_least(state["stage"], "verify"),
    )
    movie_dir = args.candidate_root.resolve() / args.folder_name
    _record_history(job_path, "verify", str(movie_dir))
    return 0


_COMMANDS: tuple[Entry, ...] = (
    Command(
        "preflight",
        "Check this host's runtime data root setup (read-only)",
        _run_preflight,
        (
            _RUNTIME_ROOT,
            _arg(
                "--live",
                action="store_true",
                help="Run live Notion and qBittorrent pings (optional)",
            ),
        ),
    ),
    Command(
        "status",
        "Show job and source status",
        _run_status,
        (
            _JOB_OPTIONAL,
            _RUNTIME_ROOT,
            _arg("--stage", help="Filter jobs by stage (optional)"),
            _arg("--notion-status", help="Filter Notion rows by Status value (optional)"),
            _arg("--qbit-state", help="Filter torrents by qBittorrent state (optional)"),
            _arg(
                "--source",
                choices=("all", "notion", "qbittorrent", "job"),
                default="all",
                help="Sources to query: all, notion, qbittorrent, or job (default: all, optional)",
            ),
        ),
    ),
    Command(
        "init",
        "Set up and verify the workspace environment",
        _run_init,
        (
            _arg(
                "--runtime-root",
                type=_normalized_path,
                help=(
                    "Runtime data root directory (optional; defaults to config.json runtime_root; "
                    "recommended: the library root, holding .media-curator/)"
                ),
            ),
            _arg(
                "--live",
                action="store_true",
                help="Run live Notion and qBittorrent pings (optional)",
            ),
            _arg(
                "--qbit-mount",
                type=_normalized_path,
                help="This host's mount path of the qBittorrent download root (optional)",
            ),
            _arg(
                "--qbit-root",
                type=_qbit_root_path,
                help="qBittorrent-side download root path, e.g. /downloads (optional)",
            ),
        ),
    ),
    Group(
        "context",
        "Initialize or fill CONTEXT.md",
        "action",
        (
            Command(
                "init",
                "Fill a missing or template CONTEXT.md",
                _run_context_init,
                (
                    _arg(
                        "--file",
                        type=_normalized_path,
                        required=True,
                        help="CONTEXT.md file path (required)",
                    ),
                    _arg(
                        "--note",
                        action="append",
                        default=[],
                        help="Dated note line to append, repeatable (optional)",
                    ),
                    _arg(
                        "--dry-run",
                        action="store_true",
                        help="Print the planned content without writing (optional)",
                    ),
                ),
            ),
        ),
    ),
    Command(
        "inventory",
        "List files and detected roles",
        _run_inventory,
        (_arg("path", type=Path, help="Directory to inventory (required)"),),
    ),
    Command(
        "diff",
        "Diff two directory trees as JSON",
        _run_diff,
        (
            _arg("a_root", type=Path, help="First directory tree (required)"),
            _arg("b_root", type=Path, help="Second directory tree (required)"),
        ),
    ),
    Command(
        "probe",
        "Probe a media file",
        _run_probe,
        (_arg("file", type=Path, help="Media file to probe (required)"),),
    ),
    Command(
        "frames",
        "Extract JPEG frames from a video",
        _run_frames,
        (
            _arg("file", type=Path, help="Video file to extract frames from (required)"),
            _arg(
                "--at",
                type=_frame_positions,
                default=_frame_positions("25,50,75"),
                help="Comma-separated frame percentages, 1-100 (default: 25,50,75, optional)",
            ),
            _arg(
                "--out",
                type=Path,
                help="JPEG output directory (optional; defaults to a temp dir)",
            ),
            _arg(
                "--runtime",
                type=float,
                help="Runtime in seconds to override probe (optional)",
            ),
        ),
    ),
    Group(
        "qbittorrent",
        "qBittorrent source commands",
        "action",
        (
            Command(
                "list",
                "List torrents as JSON",
                _run_qbit_list,
                (
                    _arg(
                        "--hash",
                        action="append",
                        default=[],
                        help="Torrent info hash to match, repeatable (optional)",
                    ),
                    _arg(
                        "--complete",
                        action="store_true",
                        help="Only complete torrents (optional)",
                    ),
                ),
            ),
            Command(
                "export",
                "Export a .torrent file",
                _run_qbit_export,
                (
                    _arg("hash", help="Torrent info hash (required)"),
                    _arg("destination", type=Path, help="Output .torrent file path (required)"),
                    _arg(
                        "--archive-dir",
                        type=Path,
                        help="Also archive identical bytes to <dir>/<hash12>.torrent (optional)",
                    ),
                    _DRY_RUN,
                ),
            ),
            Command(
                "files",
                "List a torrent's files as JSON",
                _run_qbit_files,
                (_arg("hash", help="Torrent info hash (required)"),),
            ),
        ),
    ),
    Group(
        "notion",
        "Notion source commands",
        "action",
        (
            Command(
                "list",
                "List Notion rows as JSON",
                _run_notion_list,
                (
                    _arg("--status", help="Filter rows by Status value (optional)"),
                    _arg(
                        "--destination",
                        type=_non_empty,
                        help="Filter rows by Destination value (optional)",
                    ),
                    _arg(
                        "--limit",
                        type=_positive_int,
                        default=None,
                        help="Maximum rows to return (default: all, optional)",
                    ),
                ),
            ),
            Command(
                "set-status",
                "Set the Status select property",
                _run_notion_set_status,
                (
                    _arg("page_id", help="Notion page id (required)"),
                    _arg(
                        "status",
                        choices=NOTION_STATUS_CHOICES,
                        help="New Status value (required)",
                    ),
                    _DRY_RUN,
                ),
            ),
            Command(
                "row-create",
                "Create a row in the data source (Status defaults to Todo)",
                _run_notion_row_create,
                (
                    _arg("--title", required=True, help="Row title (required)"),
                    _arg(
                        "--destination",
                        type=_non_empty,
                        required=True,
                        help="Destination select value (required)",
                    ),
                    _arg("--season", type=int, help="Season number (optional)"),
                    _arg("--year", type=int, help="Release year (optional)"),
                    _arg("--tmdb-id", type=int, help="TMDB id (optional)"),
                    _DRY_RUN,
                ),
            ),
        ),
    ),
    Group(
        "task",
        "Curation task steps",
        "action",
        (
            Command(
                "sync",
                "Sync Notion status from jobs",
                _run_task_sync,
                (_JOB_OPTIONAL, _RUNTIME_ROOT, _DRY_RUN),
            ),
            Command(
                "stage",
                "Copy qBit content to media staging",
                _run_stage,
                (
                    _arg(
                        "--source-path",
                        type=Path,
                        required=True,
                        help="CLI-readable source path to stage from (required)",
                    ),
                    _arg(
                        "--staging-root",
                        type=Path,
                        required=True,
                        help="Media-side staging root (required)",
                    ),
                    _JOB_REQUIRED,
                    _DRY_RUN,
                ),
            ),
            Command(
                "bind",
                "Bind a job to its sources and roots",
                _run_bind,
                (
                    _arg("--notion-page", required=True, help="Notion page id (required)"),
                    _arg(
                        "--qbit-hash",
                        required=True,
                        help="qBittorrent info hash (required)",
                    ),
                    _arg(
                        "--runtime-root",
                        type=_normalized_path,
                        required=True,
                        help="Runtime data root directory (required)",
                    ),
                    _arg(
                        "--staging-root",
                        type=Path,
                        help="Media-side staging root (optional; derives under the runtime root)",
                    ),
                    _arg(
                        "--library-root",
                        type=Path,
                        required=True,
                        help="Library parent directory (required)",
                    ),
                    _arg("--qbit-name", help="Torrent name (optional)"),
                    _arg(
                        "--source-path",
                        help="CLI-readable source path for staging (optional)",
                    ),
                    _arg("--tmdb-id", type=int, help="TMDB id (optional)"),
                    _arg(
                        "--job-suffix",
                        type=_job_suffix,
                        help="Job id suffix, lowercase letters/digits with hyphens, "
                        "max 16 chars (optional)",
                    ),
                    _arg(
                        "--job",
                        type=Path,
                        help="Job JSON file (optional; defaults under the runtime root)",
                    ),
                    _DRY_RUN,
                ),
            ),
            Command(
                "nfo",
                "Generate NFO files from an episode map",
                _run_nfo,
                (
                    _arg("candidate_root", type=Path, help="Candidate directory (required)"),
                    _arg(
                        "--mapping",
                        type=Path,
                        required=True,
                        help="Episode map JSON file (required)",
                    ),
                    _JOB_REQUIRED,
                    _DRY_RUN,
                    _arg(
                        "--force",
                        action="store_true",
                        help="Overwrite existing NFO files (optional)",
                    ),
                ),
            ),
            Command(
                "split",
                "Split a multi-item staging root into per-item directories",
                _run_split,
                (
                    _arg(
                        "staging_root",
                        type=Path,
                        help="Staging root to split (required)",
                    ),
                    _arg(
                        "--plan",
                        type=Path,
                        required=True,
                        help="Split plan JSON file (required)",
                    ),
                    _arg(
                        "--copy",
                        action="store_true",
                        help="Copy files instead of moving them (optional)",
                    ),
                    _DRY_RUN,
                ),
            ),
            Group(
                "organize",
                "Place a release into a library",
                "kind",
                (
                    Command(
                        "series",
                        "Place mapped episodes",
                        _run_organize,
                        (
                            _arg(
                                "staging_root",
                                type=Path,
                                help="Staging root to organize (required)",
                            ),
                            _arg(
                                "organize_root",
                                type=Path,
                                help="Series output parent directory (required)",
                            ),
                            _arg(
                                "--mapping",
                                type=Path,
                                required=True,
                                help="Episode map JSON file (required)",
                            ),
                            _JOB_REQUIRED,
                            _DRY_RUN,
                            _arg(
                                "--force-nfo",
                                action="store_true",
                                help="Regenerate existing NFO files (optional)",
                            ),
                            _arg(
                                "--no-nfo",
                                action="store_true",
                                help="Skip NFO generation (optional)",
                            ),
                            _arg(
                                "--transfer",
                                choices=("move", "copy"),
                                default="move",
                                help="Transfer mode: move or copy (default: move, optional)",
                            ),
                        ),
                    ),
                    Command(
                        "movie",
                        "Place one movie release",
                        _run_organize_movie,
                        (
                            _arg(
                                "staging_root",
                                type=Path,
                                help="Staging root to organize (required)",
                            ),
                            _arg(
                                "candidate_root",
                                type=Path,
                                help="Movie organize output root (the folder is created inside it) "
                                "(required)",
                            ),
                            _arg(
                                "--folder-name",
                                required=True,
                                help="Movie folder name (required)",
                            ),
                            _JOB_REQUIRED,
                            _arg(
                                "--main-video",
                                default=None,
                                help="exact filename of the main video; required when the staging "
                                "tree holds several videos, ignored with a single video (optional)",
                            ),
                            _DRY_RUN,
                        ),
                    ),
                ),
            ),
            Group(
                "subtitles",
                "Place staged subtitle sidecars",
                "kind",
                (
                    Command(
                        "series",
                        "Place staged subtitle sidecars",
                        _run_subtitles,
                        (
                            _arg(
                                "staging_root",
                                type=Path,
                                help="Staging root with subtitle sidecars (required)",
                            ),
                            _arg(
                                "candidate_root",
                                type=Path,
                                help="Organized candidate directory (required)",
                            ),
                            _arg(
                                "--mapping",
                                type=Path,
                                required=True,
                                help="Episode map JSON file (required)",
                            ),
                            _JOB_REQUIRED,
                            _DRY_RUN,
                        ),
                    ),
                    Command(
                        "movie",
                        "Place staged movie subtitle sidecars",
                        _run_subtitles_movie,
                        (
                            _arg(
                                "staging_root",
                                type=Path,
                                help="Staging root with subtitle sidecars (required)",
                            ),
                            _arg(
                                "candidate_root",
                                type=Path,
                                help="Movie candidate folder (required)",
                            ),
                            _arg(
                                "--folder-name",
                                required=True,
                                help="Movie folder name (required)",
                            ),
                            _JOB_REQUIRED,
                            _DRY_RUN,
                        ),
                    ),
                    Command(
                        "resolve",
                        "Apply a subtitle rename plan under staging",
                        _run_subtitles_resolve,
                        (
                            _arg(
                                "staging_root",
                                type=Path,
                                help="Staging root holding the subtitles (required)",
                            ),
                            _arg(
                                "--plan",
                                type=Path,
                                required=True,
                                help="Rename plan JSON file (required)",
                            ),
                            _DRY_RUN,
                        ),
                    ),
                ),
            ),
            Group(
                "verify",
                "Verify library contents",
                "kind",
                (
                    Command(
                        "series",
                        "Verify mapped paths and NFO contents",
                        _run_verify,
                        (
                            _arg(
                                "candidate_root",
                                type=Path,
                                help="Candidate directory (required)",
                            ),
                            _arg(
                                "--mapping",
                                type=Path,
                                required=True,
                                help="Episode map JSON file (required)",
                            ),
                            _JOB_REQUIRED,
                        ),
                    ),
                    Command(
                        "movie",
                        "Verify one organized movie",
                        _run_verify_movie,
                        (
                            _arg(
                                "candidate_root",
                                type=Path,
                                help="Movie candidate folder (the organized item directory) "
                                "(required)",
                            ),
                            _arg(
                                "--folder-name",
                                required=True,
                                help="Movie folder name (required)",
                            ),
                            _JOB_REQUIRED,
                        ),
                    ),
                ),
            ),
            Group(
                "deploy",
                "Publish a candidate",
                "kind",
                (
                    Command(
                        "new",
                        "Move a new candidate into a library",
                        _run_promote,
                        (
                            _arg(
                                "--candidate-root",
                                type=Path,
                                required=True,
                                help="Candidate directory (required)",
                            ),
                            _arg(
                                "--destination-root",
                                type=Path,
                                required=True,
                                help="Library destination (required)",
                            ),
                            _JOB_REQUIRED,
                            _DRY_RUN,
                        ),
                    ),
                    Command(
                        "replace",
                        "Replace an existing show or season",
                        _run_replace,
                        (
                            _arg(
                                "--candidate-root",
                                type=Path,
                                required=True,
                                help="Candidate directory (required)",
                            ),
                            _arg(
                                "--target-root",
                                type=Path,
                                required=True,
                                help="Existing show directory (required)",
                            ),
                            _arg(
                                "--scope",
                                choices=("series", "season"),
                                required=True,
                                help="Replacement scope (required)",
                            ),
                            _arg(
                                "--season",
                                type=int,
                                help="Season number for season scope (optional)",
                            ),
                            _arg(
                                "--delete",
                                action="store_true",
                                help="--delete deletes nothing; target-unique files are moved into "
                                "the backup (optional)",
                            ),
                            _JOB_REQUIRED,
                            _DRY_RUN,
                        ),
                    ),
                    Command(
                        "merge",
                        "Merge missing season files into an existing show",
                        _run_merge,
                        (
                            _arg(
                                "--candidate-root",
                                type=Path,
                                required=True,
                                help="Candidate item directory (required)",
                            ),
                            _arg(
                                "--target-root",
                                type=Path,
                                required=True,
                                help="Existing show directory (required)",
                            ),
                            _arg(
                                "--season",
                                type=int,
                                required=True,
                                help="Season number (required)",
                            ),
                            _JOB_REQUIRED,
                            _DRY_RUN,
                        ),
                    ),
                    Command(
                        "finalize",
                        "Finalize a completed deploy",
                        _run_deploy_finalize,
                        (
                            _JOB_REQUIRED,
                            _arg(
                                "--candidate-root",
                                type=Path,
                                required=True,
                                help="Candidate directory (required)",
                            ),
                            _arg(
                                "--destination-root",
                                type=Path,
                                required=True,
                                help="Library destination (required)",
                            ),
                            _arg(
                                "--dry-run",
                                action="store_true",
                                help="Print the state without writing (optional)",
                            ),
                        ),
                    ),
                ),
            ),
        ),
    ),
)


def _force_utf8_stdio() -> None:
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if callable(reconfigure):
            try:
                reconfigure(encoding="utf-8")
            except OSError, ValueError, AttributeError:
                pass


def main(argv: CLIArgs = None) -> int:
    """Run the command-line interface."""
    _force_utf8_stdio()
    parser = build_parser()
    args = parser.parse_args(argv)
    handler: Handler | None = getattr(args, "handler", None)
    # preflight resolves env sources itself without mutating the environment.
    if getattr(args, "command", None) != "preflight":
        runtime_root, _source = config.runtime_root_from(getattr(args, "runtime_root", None))
        try:
            _load_share_env(runtime_root)
        except (OSError, UnicodeDecodeError) as exc:
            output.emit({"errors": [f"Failed to read .env: {exc}"]})
            return 1
    if handler is None:
        parser.print_help()
        return 0

    try:
        return handler(args)
    except (InspectError, MappingError, NotionError, OSError, QBitError, ValueError) as exc:
        output.emit({"errors": [str(exc)]})
        return 1
