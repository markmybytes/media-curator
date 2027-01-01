"""Command-line interface for media-curator."""

from __future__ import annotations

import argparse
import json
import os
import re
import shlex
import sys
from collections.abc import Callable, Iterable, Sequence
from datetime import datetime, timedelta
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
from media_curator.media import InspectError, classify_extension, probe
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
from media_curator.status import (
    NOTION_READ_PROPERTIES,
    NotionStatus,
    collect_status,
    normalize_notion_page,
)
from media_curator.subtitles import (
    MappedSubtitleResult,
    apply_subtitle_renames,
    place_movie_subtitles,
    place_staged_subtitles,
)
from media_curator.sync import sync_status

type CLIArgs = Sequence[str] | None
type Handler = Callable[[argparse.Namespace], int]
type Entry = tuple[Any, ...]


JOB_SUFFIX_PATTERN = re.compile(r"^[a-z0-9]{1,8}(-[a-z0-9]{1,8})*$")
JOB_SUFFIX_MAX_LENGTH = 16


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


def _non_empty(value: str) -> str:
    if not value.strip():
        raise argparse.ArgumentTypeError("must not be empty")
    return value


def _normalized_path(value: str) -> Path:
    return Path(config.normalize_path(value))


def _qbit_root_path(value: str) -> str:
    return config.strip_trailing_separators(_non_empty(value))


_TYPES: dict[str, Callable[[str], Any]] = {
    "path": Path,
    "npath": _normalized_path,
    "qpath": _qbit_root_path,
    "nonempty": _non_empty,
    "int": int,
    "float": float,
    "jobsuffix": _job_suffix,
    "posint": _positive_int,
}
_ALIASES = {
    "root": "--runtime-root:npath",
    "root!": "--runtime-root:npath!",
    "dry": "--dry-run:flag",
    "job": "--job:path",
    "job!": "--job:path!",
    "mapping": "--mapping:path",
    "mapping!": "--mapping:path!",
    "live": "--live:flag",
}
_ARG_SPEC = re.compile(
    r"^(?P<name>[^:=!?]+)(?::(?P<kind>[a-z]+)(?:\((?P<choices>[^)]*)\))?)?"
    r"(?P<req>!)?(?P<opt>\?)?(?:=(?P<default>.*))?$"
)


def _argument(token: str) -> tuple[tuple[str, ...], dict[str, Any]]:
    raw, _separator, help_text = token.partition("~")
    spec = _ARG_SPEC.fullmatch(_ALIASES.get(raw, raw))
    assert spec is not None, token
    name, kind = spec["name"], spec["kind"]
    kwargs: dict[str, Any] = {"help": help_text}
    if name.endswith("..."):
        name = name[:-3]
        kwargs["nargs"] = "+"
    match kind:
        case "flag":
            kwargs["action"] = "store_true"
        case "append":
            kwargs.update(action="append", default=[])
        case "enum":
            kwargs["choices"] = tuple(spec["choices"].split(","))
        case str() as other:
            kwargs["type"] = _TYPES[other]
    if spec["req"] and name.startswith("-"):
        kwargs["required"] = True
    if spec["opt"]:
        kwargs["nargs"] = "?"
    if spec["default"] is not None:
        kwargs["default"] = spec["default"]
    return (name,), kwargs


def _add_entry(subparsers: Any, entry: Entry) -> None:
    name, help_text, third, fourth = entry
    parser = subparsers.add_parser(name, help=help_text, description=help_text, allow_abbrev=False)
    if callable(third):
        for flags, kwargs in fourth:
            parser.add_argument(*flags, **kwargs)
        parser.set_defaults(handler=third)
        return
    nested = parser.add_subparsers(dest=third, required=True)
    for child in fourth:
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
    if job_path is not None:
        payload["job"] = str(job_path)
    output.emit(payload)


def _record_history(job_path: Path, task: str, detail: str) -> None:
    job.append_history(job_path, task=task, detail=detail, outcome="ok")
    job.stamp_host(job_path)


def _guard_job(args: argparse.Namespace) -> tuple[Path, dict[str, Any]]:
    job_path: Path = args.job
    return job_path, job.guard_host(job_path)


def _job_default(state: dict[str, Any], supplied: Any, flag: str, key: str) -> Any:
    if supplied is not None:
        return supplied
    recorded = state.get(key)
    if isinstance(recorded, str) and recorded.strip():
        return recorded
    raise ValueError(f"{flag} required: job {state.get('job_id')} has no {key} recorded")


def _default_organize_root(state: dict[str, Any]) -> Path:
    return Path(state["runtime_root"]) / ".media-curator" / "organized" / state["job_id"]


def _finish_job(args, job_path, payload, errors, fields=None, task=None, detail=""):
    _emit_job(payload, job_path)
    if errors:
        return 1
    if getattr(args, "dry_run", False):
        return 0
    if fields is not None:
        job.update(job_path, **fields)
    if task is not None:
        _record_history(job_path, task, detail)
    return 0


def _runtime_root(args: argparse.Namespace) -> Path | None:
    root, _source = config.runtime_root_from(args.runtime_root)
    return Path(root) if root is not None else None


def _stage_at_least(current: str, target: str) -> str:
    return target if job.STAGE_RANKS[target] > job.STAGE_RANKS[current] else current


def _require_verified(state: dict[str, Any]) -> None:
    if state.get("verify_status") != "passed":
        found = state.get("verify_status")
        raise ValueError(f"Job verify_status must be 'passed' before deploy, found {found!r}")


def _pairs(items: Iterable[tuple[Path, Path]]) -> list[dict[str, str]]:
    return [
        {"source": str(source), "destination": str(destination)} for source, destination in items
    ]


def _locale_note_payload(entries: Sequence[dict[str, object]]) -> list[dict[str, str]]:
    return [{"video": str(entry.get("video")), "note": str(entry.get("note"))} for entry in entries]


def _collision_payload(entries: Sequence[dict[str, object]]) -> list[dict[str, object]]:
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


def _subtitles_payload(result: MappedSubtitleResult) -> dict[str, Any]:
    return {
        "placed": _pairs(result.placed),
        "skipped": output.path_list(result.skipped),
        "unpaired": output.path_list(result.unpaired),
        "subtitle_collisions": _collision_payload(result.subtitle_collisions),
        "subtitle_locale_notes": _locale_note_payload(result.subtitle_locale_notes),
        "errors": result.errors,
    }


def _run_qbit_list(args: argparse.Namespace) -> int:
    torrents = qbit_client().torrents(args.hash or None)
    counts = {
        "torrents": len(torrents),
        "complete": sum(1 for torrent in torrents if torrent.is_complete),
    }
    if args.complete:
        torrents = [torrent for torrent in torrents if torrent.is_complete]
    limited = args.limit is not None and len(torrents) > args.limit
    if limited:
        torrents = torrents[: args.limit]
    rows = [{**torrent.snapshot(), "save_path": torrent.save_path} for torrent in torrents]
    output.emit({"torrents": rows, "counts": counts, "limited": limited})
    return 0


def _run_qbit_export(args: argparse.Namespace) -> int:
    archive = args.archive_dir / f"{args.hash[:12]}.torrent" if args.archive_dir else None
    if not args.dry_run:
        qbit_client().export_torrent(args.hash, args.destination)
        if archive is not None:
            atomic_write_bytes(archive, args.destination.read_bytes())
    payload: dict[str, Any] = {"exported": str(args.destination)}
    if archive is not None:
        payload["archived"] = str(archive)
    if args.dry_run:
        output.emit({"dry_run": True, "hash": args.hash, "planned": payload})
    else:
        payload["hash"] = args.hash
        output.emit(payload)
    return 0


def _run_qbit_files(args: argparse.Namespace) -> int:
    files = qbit_client().torrent_files(args.hash)
    output.emit({"hash": args.hash, "files": files, "summary": selected_summary(files)})
    return 0


def _notion_filter(args: argparse.Namespace) -> dict[str, Any] | None:
    values = (("Status", args.status), ("Destination", args.destination))
    conditions = [{"property": p, "select": {"equals": v}} for p, v in values if v]
    if not conditions:
        return None
    return conditions[0] if len(conditions) == 1 else {"and": conditions}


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
            limited = len(rows) > limit or has_more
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
    for key, value in (
        ("Season", args.season),
        ("Release Year", args.year),
        ("TMDB ID", args.tmdb_id),
    ):
        if value is not None:
            properties[key] = number(value)
    if args.dry_run:
        output.emit({"dry_run": True, "planned": {"properties": properties}})
        return 0
    page = notion_client().create_page(notion_data_source_id(), properties)
    output.emit({"page_id": page.get("id"), "url": page.get("url")})
    return 0


def _run_diff(args: argparse.Namespace) -> int:
    for root in (args.a_root, args.b_root):
        if not root.is_dir():
            raise NotADirectoryError(f"not an existing directory: {root}")
    output.emit(diff_trees(args.a_root, args.b_root))
    return 0


def _run_probe(args: argparse.Namespace) -> int:
    output.emit(probe(args.file))
    return 0


_STALE_AFTER_DAYS = 30
_STATUS_LIST_KEYS = ("jobs", "mismatches")


def _job_summary(job: dict[str, Any]) -> dict[str, Any]:
    return {
        "id": job.get("job_id"),
        "stage": job.get("stage"),
        "verify_status": job.get("verify_status"),
        "torrent": job.get("qbit_hash"),
        "title": job.get("qbit_name"),
        "notion_page": job.get("notion_page_id"),
    }


def _value_counts(rows: Sequence[dict[str, Any]], key: str) -> dict[str, int]:
    out: dict[str, int] = {}
    for row in rows:
        label = row.get(key)
        if isinstance(label, str):
            out[label] = out.get(label, 0) + 1
    return out


def _is_stale(path: Path) -> bool:
    modified = datetime.fromtimestamp(path.stat().st_mtime)
    return modified < datetime.now() - timedelta(days=_STALE_AFTER_DAYS)


def _stale_done_jobs(runtime_root: Path | None, job_path: Path | None) -> int:
    count = 0
    for path in _sync_job_paths(job_path, runtime_root):
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
            stale = _is_stale(path)
        except OSError, ValueError:
            continue
        if isinstance(data, dict) and data.get("stage") == "done" and stale:
            count += 1
    return count


def _cap_status_list(payload: dict[str, Any], key: str, limit: int | None) -> bool:
    values = payload.get(key)
    if limit is None or not isinstance(values, list) or len(values) <= limit:
        return False
    payload[key] = values[:limit]
    return True


def _run_status(args: argparse.Namespace) -> int:
    notion = data_source_id = None
    qbit = None
    source_errors: list[str] = []
    if args.source in ("all", "notion"):
        try:
            notion, data_source_id = notion_client(), notion_data_source_id()
        except ValueError as exc:
            notion = data_source_id = None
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
    report = collect_status(**status_args).to_dict()
    notion_rows = report.pop("notion_rows") or []
    torrents = report.pop("torrents") or []
    jobs = report.pop("jobs") or []
    unmatched_notion = report.pop("unmatched_notion") or []
    unmatched_torrents = report.pop("unmatched_torrents") or []
    complete = sum(1 for item in torrents if item.get("complete"))
    count = {
        "notion": _value_counts(notion_rows, "status"),
        "torrent": {"complete": complete, "incomplete": len(torrents) - complete},
        "jobs": _value_counts(jobs, "stage"),
        "unmatched": {"notion": len(unmatched_notion), "torrent": len(unmatched_torrents)},
        "prunable": _stale_done_jobs(runtime_root, args.job),
    }
    if args.job is not None:
        job_rows = list(jobs)
    else:
        job_rows = [_job_summary(item) for item in jobs if item.get("stage") != "done"]
    payload: dict[str, Any] = {
        "count": count,
        "jobs": job_rows,
        "mismatches": report.get("mismatches") or [],
        "warnings": report.get("warnings") or [],
        "errors": [*(report.get("errors") or []), *source_errors],
    }
    for key in _STATUS_LIST_KEYS:
        _cap_status_list(payload, key, args.limit)
    output.emit(payload)
    return 1 if payload["errors"] else 0


def _run_note(args: argparse.Namespace) -> int:
    runtime_root = _runtime_root(args)
    if runtime_root is None:
        raise ValueError(
            "runtime_root is not set: pass --runtime-root <path> or set runtime_root in config.json"
        )
    job_path = job.job_path(runtime_root, args.job)
    if not job_path.is_file():
        raise ValueError(f"Unknown job {args.job!r} under {runtime_root}")
    state = job.guard_host(job_path)
    note = f"[{datetime.now().strftime('%Y-%m-%d')}] {' '.join(args.text)}"
    if args.dry_run:
        output.emit({"planned": {"note": note}, "dry_run": True})
        return 0
    raw = state.get("notes")
    notes = [*raw, note] if isinstance(raw, list) else [note]
    updated = job.update(job_path, notes=notes)
    output.emit({"appended": note, "notes": updated["notes"], "errors": []})
    return 0


def _prune_candidates(runtime_root: Path) -> list[tuple[Path, dict[str, Any]]]:
    candidates: list[tuple[Path, dict[str, Any]]] = []
    for path in _sync_job_paths(None, runtime_root):
        try:
            data = job.load(path)
            stale = _is_stale(path)
        except OSError, ValueError:
            continue
        if data.get("stage") == "done" and data.get("verify_status") == "passed" and stale:
            candidates.append((path, data))
    return candidates


def _run_prune(args: argparse.Namespace) -> int:
    runtime_root = _runtime_root(args)
    if runtime_root is None:
        raise ValueError("job source requires --runtime-root or runtime_root in config.json")
    try:
        notion = notion_client()
        client_error = ""
    except ValueError as exc:
        notion = None
        client_error = str(exc)
    candidates: list[dict[str, str]] = []
    kept: list[dict[str, str]] = []
    for path, data in _prune_candidates(runtime_root):
        job_id = str(data.get("job_id"))
        if notion is None:
            kept.append({"id": job_id, "reason": client_error})
            continue
        try:
            page = notion.get_page(str(data.get("notion_page_id")))
            status = normalize_notion_page(page).get("status")
        except Exception as exc:  # external source: fail closed, keep the file
            kept.append({"id": job_id, "reason": f"Notion query failed: {exc}"})
            continue
        if status != NotionStatus.DONE:
            kept.append({"id": job_id, "reason": f"Notion status is {status!r}, not 'Done'"})
            continue
        candidates.append({"id": job_id, "path": str(path)})
    if args.dry_run:
        output.emit({"candidates": candidates, "kept": kept, "dry_run": True})
        return 0
    pruned: list[dict[str, str]] = []
    errors: list[str] = []
    for item in candidates:
        try:
            Path(item["path"]).unlink()
        except OSError as exc:
            errors.append(f"Cannot delete job file {item['path']}: {exc}")
            continue
        pruned.append(item)
    output.emit({"pruned": pruned, "kept": kept, "errors": errors})
    return 1 if errors else 0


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
                build_errors.append(f"Notion client not built: {exc}")
        if os.environ.get("MC_QBIT_URL"):
            try:
                qbit = qbit_client()
            except ValueError as exc:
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
    notion, data_source_id = notion_client(), notion_data_source_id()
    report = collect_status(
        runtime_root=runtime_root,
        job_path=args.job,
        notion_client=notion,
        qbit_client=qbit_client(),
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


def _subtitle_job(
    args: argparse.Namespace,
    job_path: Path,
    result: MappedSubtitleResult,
    mapping: Path | None,
    detail: str,
) -> int:
    fields: dict[str, Any] = {"subtitle_status": "complete"}
    if mapping is not None:
        fields["episode_map_path"] = str(mapping.resolve())
    payload = _subtitles_payload(result)
    return _finish_job(
        args, job_path, payload, result.errors or result.unpaired, fields, "subtitles", detail
    )


def _run_subtitles(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    staging_root = Path(args.staging_root)
    candidate_root = Path(
        _job_default(state, args.candidate_root, "--candidate-root", "candidate_root")
    )
    mapping = Path(_job_default(state, args.mapping, "--mapping", "episode_map_path"))
    result = place_staged_subtitles(
        staging_root, candidate_root, load(mapping), dry_run=args.dry_run
    )
    return _subtitle_job(args, job_path, result, mapping, f"{staging_root} -> {candidate_root}")


def _run_split(args: argparse.Namespace) -> int:
    try:
        plan = load_split_plan(args.plan)
    except SplitPlanError as exc:
        output.emit({"errors": [str(exc)]})
        return 1
    result = split_staging(args.staging_root, plan, dry_run=args.dry_run, copy=args.copy)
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
    job_path, state = _guard_job(args)
    folder_name = str(_job_default(state, args.folder_name, "--folder-name", "folder_name"))
    result = place_movie_subtitles(
        args.staging_root, args.candidate_root, folder_name, dry_run=args.dry_run
    )
    detail = f"{args.staging_root} -> {args.candidate_root}"
    return _subtitle_job(args, job_path, result, None, detail)


def _run_stage(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    source_path = Path(_job_default(state, args.source_path, "--source-path", "source_path"))
    staging_root = Path(_job_default(state, args.staging_root, "--staging-root", "staging_root"))
    job.ensure_root(state, "staging_root", staging_root)
    result = stage_copy(source_path, staging_root, dry_run=args.dry_run, job_path=job_path)
    payload: dict[str, Any] = {
        "placed": _pairs(result.placed),
        "skipped": _pairs(result.skipped),
        "errors": result.errors,
    }
    detail = f"{source_path} -> {staging_root}"
    return _finish_job(args, job_path, payload, result.errors, None, "stage", detail)


def _validate_bind_args(args: argparse.Namespace) -> None:
    values = (
        ("--runtime-root", args.runtime_root),
        ("--library-root", args.library_root),
        ("--source-path", args.source_path),
    )
    for flag, value in values:
        if value is not None and "=" in str(value):
            raise ValueError(f"{flag} must not contain '=' for task bind (got {value!r})")
    if not str(args.library_root).strip():
        raise ValueError("library_root must not be empty")
    if not Path(args.library_root).expanduser().is_dir():
        raise ValueError(
            f"--library-root does not exist or is not a directory: {args.library_root}"
        )
    if args.source_path is not None and not str(args.source_path).strip():
        raise ValueError("source_path must not be empty")
    if args.source_path is not None and not Path(args.source_path).expanduser().exists():
        raise ValueError(f"--source-path does not exist on this host: {args.source_path}")


def _run_bind(args: argparse.Namespace) -> int:
    _validate_bind_args(args)
    job_id = job.job_id_for(args.qbit_hash, args.job_suffix)
    resolved_runtime_root = Path(args.runtime_root).expanduser().resolve()
    job_path = args.job or job.job_path(resolved_runtime_root, job_id)
    staging_root = args.staging_root or job.staging_dir(resolved_runtime_root, job_id)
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
    state = job.merge(job_path, **fields) if args.dry_run else job.bind(job_path, **fields)
    if not args.dry_run:
        _record_history(job_path, "bind", f"qbit_hash={args.qbit_hash} job_id={job_id}")
    output.emit({**state, "job_path": str(job_path), "dry_run": args.dry_run})
    return 0


def _finish_deploy(
    args: argparse.Namespace,
    job_path: Path,
    state: dict[str, Any],
    result: Any,
    payload: dict[str, Any],
    task: str,
    root_field: str,
    root: str,
) -> int:
    payload["errors"] = result.errors
    fields = {root_field: root, "stage": _stage_at_least(state["stage"], "done")}
    verb = "merged into" if task == "deploy_merge" else "promoted into"
    detail = f"{verb} {result.destination}"
    return _finish_job(args, job_path, payload, result.errors, fields, task, detail)


def _run_promote(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    _require_verified(state)
    candidate_root = Path(
        _job_default(state, args.candidate_root, "--candidate-root", "candidate_root")
    )
    result = promote_candidate(candidate_root, args.destination_root, dry_run=args.dry_run)
    payload = {"destination": str(result.destination)}
    return _finish_deploy(
        args,
        job_path,
        state,
        result,
        payload,
        "deploy_new",
        "destination_root",
        str(result.destination),
    )


def _run_replace(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    _require_verified(state)
    result = replace_candidate(
        args.candidate_root,
        args.target_root,
        scope=args.scope,
        season=args.season,
        dry_run=args.dry_run,
        delete=args.delete,
    )
    payload = {
        "inherited": _pairs(result.inherited),
        "backup": str(result.backup) if result.backup is not None else None,
        "destination": str(result.destination),
        "missing_files": output.path_list(result.missing_files),
        "notes": result.notes,
        "stays_in_place": output.path_list(result.stays_in_place),
    }
    pure_add = args.scope == "season" and PURE_ADD_NOTE in result.notes
    task = "deploy_replace_pure_add" if pure_add else "deploy_replace"
    return _finish_deploy(
        args, job_path, state, result, payload, task, "target_root", str(args.target_root)
    )


def _run_merge(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    _require_verified(state)
    result = merge_candidate(
        args.candidate_root, args.target_root, args.season, dry_run=args.dry_run
    )
    payload = {
        "destination": str(result.destination),
        "counts": {
            "move": len(result.moves),
            "skip_same_size": len(result.skipped),
            "collision": len(result.collisions),
        },
        "moves": _pairs(result.moves),
        "skipped_same_size": output.path_list(result.skipped),
        "collision_paths": output.path_list(result.collisions[:MERGE_COLLISION_PREVIEW]),
        "notes": result.notes,
    }
    return _finish_deploy(
        args,
        job_path,
        state,
        result,
        payload,
        "deploy_merge",
        "target_root",
        str(args.target_root),
    )


def _run_deploy_finalize(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    candidate_root = Path(
        _job_default(state, args.candidate_root, "--candidate-root", "candidate_root")
    )
    destination_root = Path(
        _job_default(state, args.destination_root, "--destination-root", "destination_root")
    )
    evidence = inspect_deploy_state(candidate_root, destination_root, job_data=state)
    gate_passed = (
        evidence["state"] in ("promoted", "promoted_pure_add", "promoted_unrecorded")
        and job.STAGE_RANKS[state["stage"]] >= job.STAGE_RANKS["verify"]
        and state.get("verify_status") == "passed"
    )
    payload: dict[str, Any] = {**evidence, "gate_passed": gate_passed, "dry_run": args.dry_run}
    if gate_passed:
        payload["planned"] = {"stage": "done"}
    if args.dry_run or not gate_passed:
        _emit_job(payload, job_path)
        return 0 if gate_passed else 1
    if evidence["state"] == "promoted_unrecorded":
        job.update(
            job_path,
            destination_root=str(destination_root),
            stage=_stage_at_least(state["stage"], "done"),
        )
        _record_history(job_path, "deploy_new", f"promoted into {destination_root}")
    else:
        job.set_stage(job_path, "done")
    payload["stage"] = "done"
    _record_history(job_path, "deploy_finalize", f"finalized {destination_root}")
    _emit_job(payload, job_path)
    return 0


def _run_inventory(args: argparse.Namespace) -> int:
    root = args.path.resolve()
    if not root.is_dir():
        raise NotADirectoryError(f"not an existing directory: {root}")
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
    job_path, state = _guard_job(args)
    candidate_root = Path(
        _job_default(state, args.candidate_root, "--candidate-root", "candidate_root")
    )
    mapping = Path(_job_default(state, args.mapping, "--mapping", "episode_map_path"))
    result = generate_mapped_episode_nfos(
        candidate_root, load(mapping), dry_run=args.dry_run, force=args.force
    )
    stale_verify = bool(result.created or result.updated) and state.get("verify_status") == "passed"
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
    fields: dict[str, Any] = {
        "nfo_status": "complete",
        "episode_map_path": str(mapping.resolve()),
    }
    if stale_verify:
        fields["verify_status"] = None
    detail = f"{candidate_root} created={len(result.created)} updated={len(result.updated)}"
    return _finish_job(args, job_path, payload, result.errors, fields, "nfo", detail)


def _subtitle_state_payload(states: Sequence[tuple[Path, str]]) -> list[dict[str, str]]:
    return [{"path": str(path), "state": label} for path, label in states]


def _run_organize(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    staging_root = Path(_job_default(state, args.staging_root, "--staging-root", "staging_root"))
    organize_root = Path(args.organize_root or _default_organize_root(state))
    mapping = Path(_job_default(state, args.mapping, "--mapping", "episode_map_path"))
    result = organize_mapped_series(
        staging_root,
        organize_root,
        load(mapping),
        dry_run=args.dry_run,
        transfer_mode=args.transfer,
        force_nfo=args.force_nfo,
        generate_nfo=not args.no_nfo,
    )
    payload: dict[str, Any] = {
        "files_placed": _pairs(result.files_placed),
        "already_placed": _pairs(result.already_placed),
        "subtitles": {"placed": _pairs(result.subtitles.placed), "errors": result.subtitles.errors},
        "subtitle_states": _subtitle_state_payload(result.subtitle_states),
        "subtitle_collisions": _collision_payload(result.subtitle_collisions),
        "subtitle_locale_notes": _locale_note_payload(result.subtitle_locale_notes),
        "extras": _pairs(result.extras),
        "nfos": {
            "created": output.path_list(result.nfos.created),
            "updated": output.path_list(result.nfos.updated),
            "skipped": output.path_list(result.nfos.skipped),
            "errors": result.nfos.errors,
        },
        "errors": result.errors,
    }
    fields: dict[str, Any] = {
        "media_type": "tvshows",
        "episode_map_path": str(mapping.resolve()),
        "organize_output_root": str(organize_root.resolve()),
        "verify_status": None,
        "stage": _stage_at_least(state["stage"], "organize"),
    }
    if result.series_root is not None:
        fields["candidate_root"] = str(result.series_root)
    errors = result.errors or result.nfos.errors
    detail = f"{staging_root} -> {result.series_root or organize_root}"
    return _finish_job(args, job_path, payload, errors, fields, "organize", detail)


def _run_organize_movie(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    staging_root = Path(_job_default(state, args.staging_root, "--staging-root", "staging_root"))
    output_root = Path(args.candidate_root or _default_organize_root(state))
    result = organize_movie(
        staging_root,
        output_root,
        args.folder_name,
        dry_run=args.dry_run,
        main_video=args.main_video,
    )
    payload: dict[str, Any] = {
        "files_placed": _pairs(result.files_placed),
        "extras": _pairs(result.extras),
        "subtitles": {
            "placed": _pairs(result.subtitles_placed),
            "unpaired": output.path_list(result.subtitles_unpaired),
            "errors": result.subtitle_errors,
        },
        "subtitle_states": _subtitle_state_payload(result.subtitle_states),
        "subtitle_collisions": _collision_payload(result.subtitle_collisions),
        "subtitle_locale_notes": _locale_note_payload(result.subtitle_locale_notes),
        "extra_videos": list(result.extra_videos),
        "skipped": output.path_list(result.skipped),
        "errors": result.errors,
    }
    fields: dict[str, Any] = {
        "media_type": "movies",
        "folder_name": args.folder_name,
        "verify_status": None,
        "stage": _stage_at_least(state["stage"], "organize"),
    }
    if result.movie_root is not None:
        fields["candidate_root"] = str(result.movie_root)
    # Collision losers are skipped and reported, never failures.
    errors = result.errors or result.subtitle_errors or result.subtitles_unpaired
    detail = f"{staging_root} -> {result.movie_root or output_root}"
    return _finish_job(args, job_path, payload, errors, fields, "organize", detail)


def _verify_fields(state: dict[str, Any]) -> dict[str, Any]:
    return {"verify_status": "passed", "stage": _stage_at_least(state["stage"], "verify")}


def _run_verify(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    candidate_root = Path(
        _job_default(state, args.candidate_root, "--candidate-root", "candidate_root")
    )
    mapping = Path(_job_default(state, args.mapping, "--mapping", "episode_map_path"))
    result = verify_mapped_library(candidate_root, load(mapping))
    payload = {"checked": result.checked, "errors": result.errors}
    detail = f"{candidate_root} checked={len(result.checked)}"
    return _finish_job(
        args, job_path, payload, result.errors, _verify_fields(state), "verify", detail
    )


def _run_verify_movie(args: argparse.Namespace) -> int:
    job_path, state = _guard_job(args)
    folder_name = str(_job_default(state, args.folder_name, "--folder-name", "folder_name"))
    result = verify_movie(args.candidate_root, folder_name)
    payload = {"checked": result.checked, "errors": result.errors}
    movie_dir = args.candidate_root.resolve() / folder_name
    return _finish_job(
        args, job_path, payload, result.errors, _verify_fields(state), "verify", str(movie_dir)
    )


_COMMAND_SPEC = """
preflight|Check host runtime setup (read-only); Output:
+{state, message, config, capabilities, errors[]}|_run_preflight|
+"root~override runtime root path" "live~ping Notion and qBittorrent live"
status|Show job and source status; Output: count{} (notion status histogram,
+torrent complete/incomplete, jobs per stage, unmatched, prunable), jobs[], mismatches[],
+warnings[], errors[]; --job reads one complete job record|_run_status|
+"job~read status for one job file" "root~override runtime root path"
+"--stage~filter jobs by stage" "--notion-status~filter Notion rows by status"
+"--qbit-state~filter torrents by state"
+"--source:enum(all,notion,qbittorrent,job)=all~select sources to query"
+"--limit:posint=10~cap jobs and mismatches"
init|Set up and verify the workspace; Output:
+{runtime_root, layout, checks[], errors[]}|_run_init|
+"root~override runtime root path" "live~ping Notion and qBittorrent live"
+"--qbit-mount:npath~this host's mount of qbit_root"
+"--qbit-root:qpath~qBittorrent-side download root"
inventory|List files and detected roles; Output: {root, files[]}|_run_inventory|
+"path:path~directory to inventory"
diff|Diff two directory trees as JSON; Output: {files[], verdict, errors[]}|_run_diff|
+"a_root:path~first directory root" "b_root:path~second directory root"
probe|Probe a media file; Output:
+{runtime_seconds, width, height, video_codec, audio_streams[],
+subtitle_stream_count, errors[]}|_run_probe|"file:path~media file to probe"
qbittorrent|qBittorrent source commands
  list|List torrents as JSON; Output:
+{torrents[], counts{}, limited, errors[]}|_run_qbit_list|
+"--hash:append~filter by torrent info-hash, repeatable"
+"--complete:flag~only complete torrents" "--limit:posint~cap returned torrents"
  export|Export a .torrent file; Output:
+{exported, archived?, hash?, planned?, dry_run?, errors[]}|_run_qbit_export|
+"hash~torrent info-hash" "destination:path~output .torrent path"
+"--archive-dir:path~also archive under this directory" "dry~plan only, write nothing"
  files|List a torrent's files as JSON; Output:
+{hash, files[], summary{}, errors[]}|_run_qbit_files|"hash~torrent info-hash"
notion|Notion source commands
  list|List Notion rows as JSON; Output: {rows[], limited, errors[]}|_run_notion_list|
+"--status~filter rows by Status value"
+"--destination:nonempty~filter rows by Destination value"
+"--limit:posint~cap returned rows"
  set-status|Set the Status select property; Output:
+{page_id, status, updated?, planned?, dry_run?, errors[]}|_run_notion_set_status|
+"page_id~Notion page id"
+"status:enum(Downloading,Organizing,Blocked)~status value to write"
+"dry~plan only, write nothing"
  row-create|Create a data source row (Status defaults to Todo); Output:
+{page_id, url?, planned?, dry_run?, errors[]}|_run_notion_row_create|
+"--title!~row Name title" "--destination:nonempty!~Destination select value"
+"--season:int~season number for series" "--year:int~Release Year number"
+"--tmdb-id:int~TMDB show or movie id" "dry~plan only, write nothing"
task|Curation task steps
  note|Append a dated note to a job; Output: {appended, notes[], errors[]}|_run_note|
+"--job!~job id" "text...~note text" "root~override runtime root path"
+"dry~plan only, write nothing"
  prune|Delete done job files the Notion row confirms Done and 30 days idle; Output:
+{pruned[], kept[], errors[]}|_run_prune|
+"root~override runtime root path" "dry~plan only, delete nothing"
  sync|Sync Notion status from jobs; Output:
+{checked[], planned[], applied[], skipped[], mismatches[], errors[]}|_run_task_sync|
+"job~one job file to include" "root~override runtime root path"
+"dry~plan only, write nothing"
  stage|Copy qBit content to media staging; Output:
+{placed[], skipped[], errors[]}|_run_stage|
+"--source-path:path~release path on this host, defaults from job"
+"--staging-root:path~media staging root, defaults from job"
+"job!~job file to update" "dry~plan only, copy nothing"
  bind|Bind a job to its sources and roots; Output:
+{job fields..., job_path, dry_run, errors[]}|_run_bind|
+"--notion-page!~Notion row page id" "--qbit-hash!~torrent info-hash"
+"root!~runtime root path"
+"--staging-root:path~staging root, defaults under runtime root"
+"--library-root:path!~library root directory" "--qbit-name~torrent name for history"
+"--source-path~release path on this host" "--tmdb-id:int~TMDB show or movie id"
+"--job-suffix:jobsuffix~suffix for multi-item job ids" "job~explicit job file path"
+"dry~plan only, write nothing"
  nfo|Generate NFO files from an episode map; Output:
+{created[], updated[], skipped[], messages[], planned?, errors[]}|_run_nfo|
+"candidate_root:path?~candidate root, defaults from job"
+"mapping~episode map JSON, defaults from job" "job!~job file to update"
+"dry~plan only, write nothing" "--force:flag~rewrite existing NFO files"
  split|Split a multi-item staging root; Output: {items[], planned, errors[]}|_run_split|
+"staging_root:path~staging root to split" "--plan:path!~split plan JSON path"
+"--copy:flag~copy instead of moving" "dry~plan only, move nothing"
  organize|Build a candidate release layout
    series|Place mapped episodes; Output:
+{files_placed[], already_placed[], subtitles{}, subtitle_states[], extras[],
+nfos{}, errors[]}|_run_organize|
+"staging_root:path?~staging root, defaults from job"
+"organize_root:path?~output root, defaults under runtime root"
+"mapping~episode map JSON, defaults from job" "job!~job file to update"
+"dry~plan only, move nothing" "--force-nfo:flag~rewrite existing NFO files"
+"--no-nfo:flag~skip NFO generation"
+"--transfer:enum(move,copy)=move~how to place files"
    movie|Place one movie release; Output:
+{files_placed[], extras[], subtitles{}, subtitle_states[], skipped[],
+errors[]}|_run_organize_movie|"staging_root:path?~staging root, defaults from job"
+"candidate_root:path?~output root, defaults under runtime root"
+"--folder-name!~movie folder name under the output root"
+"job!~job file to update" "--main-video~main video filename when several exist"
+"dry~plan only, move nothing"
  subtitles|Place staged subtitle sidecars
    series|Place staged series subtitle sidecars; Output:
+{placed[], skipped[], unpaired[], subtitle_collisions[], errors[]}|_run_subtitles|
+"staging_root:path~staging root holding subtitles"
+"candidate_root:path?~candidate root, defaults from job"
+"mapping~episode map JSON, defaults from job" "job!~job file to update"
+"dry~plan only, move nothing"
    movie|Place staged movie subtitle sidecars; Output:
+{placed[], skipped[], unpaired[], subtitle_collisions[], errors[]}|_run_subtitles_movie|
+"staging_root:path~staging root holding subtitles"
+"candidate_root:path~candidate root holding movie folder"
+"--folder-name~movie folder name, defaults from job"
+"job!~job file to update" "dry~plan only, move nothing"
    resolve|Apply a subtitle rename plan under staging; Output:
+{renamed[], planned, errors[]}|_run_subtitles_resolve|
+"staging_root:path~staging root holding subtitles"
+"--plan:path!~rename plan JSON path" "dry~plan only, rename nothing"
  verify|Verify candidate contents
    series|Verify mapped paths and NFO contents; Output: {checked[], errors[]}|_run_verify|
+"candidate_root:path?~candidate root, defaults from job"
+"mapping~episode map JSON, defaults from job" "job!~job file to update"
    movie|Verify one organized movie; Output: {checked[], errors[]}|_run_verify_movie|
+"candidate_root:path~candidate root holding movie folder"
+"--folder-name~movie folder name, defaults from job" "job!~job file to update"
  deploy|Publish a candidate
    new|Move a new candidate into a library; Output:
+{destination, errors[]}|_run_promote|
+"--candidate-root:path~candidate root, defaults from job"
+"--destination-root:path!~final library path, must not exist"
+"job!~job file to update" "dry~plan only, move nothing"
    replace|Replace an existing show or season; Output:
+{inherited[], backup, destination, missing_files[], notes[], stays_in_place[],
+errors[]}|_run_replace|
+"--candidate-root:path!~candidate root" "--target-root:path!~existing library show folder"
+"--scope:enum(series,season)!~replacement scope"
+"--season:int~season number for season scope"
+"--delete:flag~permit replacing when candidate lacks target files"
+"job!~job file to update" "dry~plan only, move nothing"
    merge|Merge missing season files into an existing show; Output:
+{destination, counts{move,skip_same_size,collision}, moves[], skipped_same_size[],
+collision_paths[], notes[], errors[]}|_run_merge|
+"--candidate-root:path!~candidate root" "--target-root:path!~existing library show folder"
+"--season:int!~season number to merge" "job!~job file to update"
+"dry~plan only, move nothing"
    finalize|Finalize a completed deploy; Output:
+{state, gate_passed, planned?, stage?, dry_run, errors[]}|_run_deploy_finalize|
+"job!~job file to update" "--candidate-root:path~candidate root, defaults from job"
+"--destination-root:path~promoted library path, defaults from job"
+"dry~plan only, write nothing"
"""


def _command_entries() -> tuple[Entry, ...]:
    lines: list[tuple[int, str]] = []
    for raw in _COMMAND_SPEC.strip().splitlines():
        if raw.lstrip().startswith("+"):
            indent, text = lines[-1]
            lines[-1] = (indent, f"{text} {raw.strip()[1:].strip()}")
        elif raw.strip():
            lines.append((len(raw) - len(raw.lstrip()), raw.strip()))
    root: list[Entry] = []
    stack: list[tuple[int, list[Entry]]] = [(-1, root)]
    for indent, text in lines:
        while stack[-1][0] >= indent:
            stack.pop()
        parts = text.split("|")
        match parts:
            case [name, help_text, handler, arg_spec] if handler:
                args = tuple(map(_argument, shlex.split(arg_spec)))
                stack[-1][1].append((name, help_text, globals()[handler], args))
            case [name, help_text, *_]:
                children: list[Entry] = []
                dest = "action" if len(stack) == 1 else "kind"
                stack[-1][1].append((name, help_text, dest, children))
                stack.append((indent, children))
    return tuple(root)


_COMMANDS: tuple[tuple[Any, ...], ...] = _command_entries()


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
            assert runtime_root is not None  # _load_share_env is a no-op without a root
            share_env = Path(runtime_root) / ".media-curator" / ".env"
            output.emit({"errors": [f"cannot read share env {share_env}: {exc}"]})
            return 1
    if handler is None:
        parser.print_help()
        return 0

    try:
        return handler(args)
    except (InspectError, MappingError, NotionError, OSError, QBitError, ValueError) as exc:
        output.emit({"errors": [str(exc)]})
        return 1
