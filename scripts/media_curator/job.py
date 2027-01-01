"""Job state: the canonical JSON record a curation run carries between stages."""

from __future__ import annotations

import json
import socket
from datetime import UTC, datetime, timedelta
from enum import StrEnum
from pathlib import Path, PurePosixPath
from typing import Any

from media_curator.fileops import atomic_write_text

REQUIRED_KEYS = (
    "job_id",
    "stage",
    "runtime_root",
    "staging_root",
    "library_root",
    "notion_page_id",
    "qbit_hash",
)
JOB_SCHEMA_VERSION = 1

OPTIONAL_KEYS = (
    "version",
    "qbit_name",
    "source_path",
    "tmdb_id",
    "media_type",
    "folder_name",
    "episode_map_path",
    "organize_output_root",
    "candidate_root",
    "destination_root",
    "target_root",
    "verify_status",
    "nfo_status",
    "subtitle_status",
    "blockers",
    "notes",
    "history",
    "last_host",
    "last_op_ts",
)
HISTORY_LIMIT = 50
HOST_FRESH_WINDOW = timedelta(minutes=30)


class Stage(StrEnum):
    """Job pipeline stages in forward order."""

    DOWNLOAD = "download"
    STAGE = "stage"
    ORGANIZE = "organize"
    VERIFY = "verify"
    DONE = "done"


STAGE_RANKS: dict[str, int] = {
    Stage.DOWNLOAD: 0,
    Stage.STAGE: 1,
    Stage.ORGANIZE: 2,
    Stage.VERIFY: 3,
    Stage.DONE: 4,
}

_TIMESTAMP_KEYS = ("created_at", "updated_at")


def _now() -> datetime:
    return datetime.now(UTC)


def _hostname() -> str:
    return socket.gethostname()


def _timestamp() -> str:
    return _now().isoformat()


def jobs_dir(runtime_root: str | Path) -> Path:
    """Directory holding flat ``<job_id>.json`` job files."""
    return Path(runtime_root) / ".media-curator" / "jobs"


def job_path(runtime_root: str | Path, job_id: str) -> Path:
    """Flat job file path for ``job_id`` under ``runtime_root``."""
    return jobs_dir(runtime_root) / f"{job_id}.json"


def staging_dir(runtime_root: str | Path, job_id: str) -> Path:
    """Derived default staging folder for ``job_id``."""
    return Path(runtime_root) / ".media-curator" / "staging" / job_id


def _migrate(data: dict[str, Any]) -> dict[str, Any]:
    """Bring a job record up to the current schema version, in place.

    Called from ``_normalize`` on every read and write, before validation, so
    all job state passes through exactly one migration path. Records newer
    than ``JOB_SCHEMA_VERSION`` are rejected earlier, in ``_read``; migration
    here only ever moves a record forward.

    Migration steps are keyed on the record's ``version`` and must form a
    chain (1 -> 2 -> 3) so that a record from any prior version reaches the
    current one. Supported migrations: key aliases, value renames, and
    structural changes. All schema evolution for job.json is defined here;
    it is never performed elsewhere.
    """
    return data


def _normalize(data: dict[str, Any]) -> dict[str, Any]:
    data = _migrate(data)
    missing = [key for key in REQUIRED_KEYS if not data.get(key)]
    if missing:
        raise ValueError(f"Job missing required keys: {', '.join(missing)}")
    allowed = set(REQUIRED_KEYS) | set(OPTIONAL_KEYS) | set(_TIMESTAMP_KEYS)
    unknown = sorted(set(data) - allowed)
    if unknown:
        raise ValueError(f"Job has unknown keys: {', '.join(unknown)}")
    if data["stage"] not in STAGE_RANKS:
        raise ValueError(f"Unknown job stage: {data['stage']!r}")
    notes = data.get("notes")
    if notes is not None and not (
        isinstance(notes, list) and all(isinstance(item, str) for item in notes)
    ):
        raise ValueError("Job notes must be a list of strings")
    now = _timestamp()
    data.setdefault("created_at", now)
    data.setdefault("updated_at", data["created_at"])
    return data


def load(path: Path) -> dict[str, Any]:
    """Read and validate job state from ``path``."""
    return _normalize(_read(path))


def _read(path: Path) -> dict[str, Any]:
    try:
        data = json.loads(Path(path).read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise ValueError(f"Invalid job JSON in {path}: {exc}") from exc
    if not isinstance(data, dict):
        raise ValueError(f"Job file must contain a JSON object: {path}")
    version = data.get("version")
    if isinstance(version, int) and version > JOB_SCHEMA_VERSION:
        raise ValueError(
            f"Job file schema version {version} is newer than this CLI supports "
            f"({JOB_SCHEMA_VERSION}): {path} — update the skill"
        )
    return data


def save(path: Path, data: dict[str, Any]) -> dict[str, Any]:
    """Write job state to ``path`` atomically and return the written state.

    Every write stamps the current schema version, so files from older
    eras heal their label on the first task that touches them.
    """
    payload = _normalize(dict(data))
    payload["version"] = JOB_SCHEMA_VERSION
    atomic_write_text(Path(path), json.dumps(payload, indent=2, ensure_ascii=False) + "\n")
    return payload


def update(path: Path, **fields: Any) -> dict[str, Any]:
    """Apply ``fields`` to the job at ``path`` and return the merged state.

    Only ``stage`` and the optional mutable keys are accepted; stage never regresses.
    """
    unknown = sorted(key for key in fields if key != "stage" and key not in OPTIONAL_KEYS)
    if unknown:
        raise ValueError(f"Cannot update job keys: {', '.join(unknown)}")
    data = load(path)
    if "stage" in fields:
        _require_forward_stage(data["stage"], fields["stage"])
    data.update(fields)
    data["updated_at"] = _timestamp()
    return save(path, data)


def _require_forward_stage(current: str, target: str) -> None:
    if target not in STAGE_RANKS:
        raise ValueError(f"Unknown job stage: {target!r}")
    if STAGE_RANKS[target] < STAGE_RANKS[current]:
        raise ValueError(f"Job stage may not regress: {current} -> {target}")


def append_history(path: Path, *, task: str, detail: str, outcome: str) -> None:
    """Append one history entry to the job at ``path``, keeping the newest 50."""
    data = load(path)
    raw_history = data.get("history")
    history = list(raw_history) if isinstance(raw_history, list) else []
    history.append({"task": task, "detail": detail, "outcome": outcome, "ts": _timestamp()})
    data["history"] = history[-HISTORY_LIMIT:]
    save(path, data)


def stamp_host(path: Path) -> dict[str, Any]:
    """Record the current host and operation timestamp on the job at ``path``."""
    return update(path, last_host=_hostname(), last_op_ts=_timestamp())


def guard_host(path: Path) -> dict[str, Any]:
    """Load the job and refuse when another host mutated it within 30 minutes."""
    data = load(path)
    last_host = data.get("last_host")
    current = _hostname()
    if not isinstance(last_host, str) or not last_host or last_host == current:
        return data
    last_op_ts = data.get("last_op_ts")
    if not isinstance(last_op_ts, str):
        return data
    try:
        parsed = datetime.fromisoformat(last_op_ts)
    except ValueError:
        return data
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=UTC)
    if _now() - parsed <= HOST_FRESH_WINDOW:
        raise ValueError(
            f"Job {path} was last mutated by host {last_host} at {last_op_ts}; "
            f"this host is {current} and the mutation is within 30 minutes — refusing to proceed"
        )
    return data


def set_stage(path: Path, stage: str) -> dict[str, Any]:
    """Advance the job at ``path`` to ``stage``; never moves backwards."""
    data = load(path)
    if stage not in STAGE_RANKS:
        raise ValueError(f"Unknown job stage: {stage!r}")
    if STAGE_RANKS[stage] <= STAGE_RANKS[data["stage"]]:
        return data
    return update(path, stage=stage)


def ensure_root(state: dict[str, Any], key: str, value: str | Path) -> str:
    """Return ``value`` resolved, raising when the job is bound elsewhere."""
    supplied = _resolved_root(key, value)
    bound = state.get(key)
    if bound != supplied:
        raise ValueError(f"Job {key} {bound!r} does not match supplied {supplied!r}")
    return supplied


def deterministic_id(qbit_hash: str) -> str:
    """Stable job id derived from a qBittorrent info hash."""
    return qbit_hash[:12]


def job_id_for(qbit_hash: str, suffix: str | None = None) -> str:
    """Job id from a qBittorrent hash, plus ``-suffix`` when given."""
    base_id = deterministic_id(qbit_hash)
    return f"{base_id}-{suffix}" if suffix else base_id


def _resolved_root(name: str, value: str | Path) -> str:
    raw = str(value).strip()
    if raw in ("", "."):
        raise ValueError(f"{name} must not be empty")
    resolved = Path(value).expanduser().resolve()
    if not resolved.is_absolute():
        raise ValueError(f"{name} must be an absolute path: {value}")
    return str(resolved)


def _absolute_path_string(name: str, value: str) -> str:
    if not isinstance(value, str) or not value.strip():
        raise ValueError(f"{name} must be an absolute path string")
    if not (Path(value).is_absolute() or PurePosixPath(value).is_absolute()):
        raise ValueError(f"{name} must be an absolute path string: {value}")
    return value


def merge(
    path: Path,
    *,
    notion_page_id: str,
    qbit_hash: str,
    runtime_root: str | Path,
    staging_root: str | Path,
    library_root: str | Path,
    qbit_name: str | None = None,
    source_path: str | None = None,
    tmdb_id: int | None = None,
    job_id: str | None = None,
    version: int | None = None,
) -> dict[str, Any]:
    """Merge binding fields into the job at ``path`` without writing it."""
    target = Path(path)
    data = _read(target) if target.exists() else {}
    for key, value in (("notion_page_id", notion_page_id), ("qbit_hash", qbit_hash)):
        existing = data.get(key)
        if existing and existing != value:
            raise ValueError(f"Job {target} is already bound to {key} {existing!r}, not {value!r}")
    resolved = {
        "runtime_root": _resolved_root("runtime_root", runtime_root),
        "staging_root": _resolved_root("staging_root", staging_root),
        "library_root": _resolved_root("library_root", library_root),
    }
    optional: dict[str, Any] = {"qbit_name": qbit_name, "tmdb_id": tmdb_id, "version": version}
    if source_path is not None:
        optional["source_path"] = _absolute_path_string("source_path", source_path)
    existing_id = data.get("job_id")
    data.update(
        {
            "job_id": existing_id or job_id or deterministic_id(qbit_hash),
            "stage": data.get("stage") or "download",
            "notion_page_id": notion_page_id,
            "qbit_hash": qbit_hash,
            **resolved,
        }
    )
    data.update({key: value for key, value in optional.items() if value is not None})
    now = _timestamp()
    data.setdefault("created_at", now)
    data["updated_at"] = now
    return data


def bind(
    path: Path,
    *,
    notion_page_id: str,
    qbit_hash: str,
    runtime_root: str | Path,
    staging_root: str | Path,
    library_root: str | Path,
    qbit_name: str | None = None,
    source_path: str | None = None,
    tmdb_id: int | None = None,
    job_id: str | None = None,
    version: int | None = None,
) -> dict[str, Any]:
    """Bind a job to its sources and roots, then save and return it."""
    data = merge(
        path,
        notion_page_id=notion_page_id,
        qbit_hash=qbit_hash,
        runtime_root=runtime_root,
        staging_root=staging_root,
        library_root=library_root,
        qbit_name=qbit_name,
        source_path=source_path,
        tmdb_id=tmdb_id,
        job_id=job_id,
        version=version,
    )
    return save(path, data)
