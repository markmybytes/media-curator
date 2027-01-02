"""Machine grader for the media-curator episode-map format+process evals.

Usage:
    uv run python evals/grade.py <artifact> <eval-id> [--notes mapping-notes.json]

Expects are read from ``evals.json`` (same directory). The ``valid``
assertion validates the produced map with the exact ``mapping.py``
validator the CLI uses, so a passing grade means the CLI would accept the
artifact. ``flagged`` assertions check ``mapping-notes.json`` — the
sidecar the eval prompt asks the agent to emit beside the map, listing
entries that need user approval (the skill's approval flow happens in the
conversation, so flags live there, not inside the map schema). An eval
with an ``artifact`` key grades that text artifact with ``contains`` and
``absent`` assertions instead of an episode map.

Exit codes: 0 all assertions pass, 1 failures (printed), 2 usage.
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))

from media_curator.mapping import MappingError, load  # noqa: E402

EVALS = Path(__file__).resolve().parent / "evals.json"


def _flagged(file: str, notes: dict[str, Any]) -> bool:
    items = notes.get("items")
    if isinstance(items, list):
        for item in items:
            if not isinstance(item, dict) or file not in str(item.get("file", "")):
                continue
            evidence = ("source_url", "title", "release_date", "sequence", "confidence")
            if any(item.get(key) not in (None, "") for key in evidence):
                return True
    approvals = notes.get("approvals")
    if isinstance(approvals, dict):
        for paths in approvals.values():
            if isinstance(paths, list) and any(file in str(path) for path in paths):
                return True
    return False


def _check(
    assertion: dict[str, Any],
    entries: list[dict[str, Any]],
    failures: list[str],
    notes: dict[str, Any],
    fixture: Path | None,
    text: str | None,
) -> None:
    kind = assertion["kind"]
    if kind == "valid":
        return
    if kind in ("contains", "absent"):
        needle = str(assertion["text"])
        if text is None:
            failures.append(f"{kind}: artifact text is unavailable")
        elif kind == "contains" and needle not in text:
            failures.append(f"contains: missing text: {needle}")
        elif kind == "absent" and needle in text:
            failures.append(f"absent: forbidden text present: {needle}")
        return
    if kind == "count":
        expected = int(assertion["episodes"])
        if len(entries) != expected:
            failures.append(f"expected {expected} entries, got {len(entries)}")
        return
    if kind == "season_only":
        wrong = [e["file"] for e in entries if e.get("season") != assertion["season"]]
        if wrong:
            failures.append(f"season_only: entries not in season {assertion['season']}: {wrong}")
        return
    file = str(assertion["file"])
    if kind == "placed":
        matches = [e for e in entries if e.get("file") == file]
        if len(matches) != 1:
            failures.append(f"placed: file not mapped exactly once: {file}")
            return
        if fixture is not None and not (fixture / file).exists():
            failures.append(f"placed: mapped file does not exist under fixture root: {file}")
        entry = matches[0]
        if entry.get("season") != assertion["season"]:
            failures.append(
                f"placed: {file}: season {entry.get('season')} != {assertion['season']}"
            )
        if entry.get("episode") != assertion["episode"]:
            failures.append(
                f"placed: {file}: episode {entry.get('episode')} != {assertion['episode']}"
            )
        end = assertion.get("end")
        if end is not None and entry.get("episode_end") != end:
            failures.append(f"placed: {file}: episode_end {entry.get('episode_end')} != {end}")
        return
    if kind == "excluded":
        hits = [e["file"] for e in entries if file in str(e.get("file", ""))]
        if hits:
            failures.append(f"excluded: {file} must not be mapped, found: {hits}")
        return
    if kind == "flagged":
        if not _flagged(file, notes):
            failures.append(
                f"flagged: {file} lacks a mapping-notes.json evidence or approval entry"
            )
        return
    failures.append(f"unknown assertion kind: {kind}")


def main() -> int:
    parser = argparse.ArgumentParser(description="grade an episode-map.json against an eval")
    parser.add_argument("map", type=Path)
    parser.add_argument("eval_id")
    parser.add_argument(
        "--notes", type=Path, default=None, help="mapping-notes.json sidecar with approval flags"
    )
    parser.add_argument(
        "--fixture", type=Path, default=None, help="staging root to verify every mapped file exists"
    )
    args = parser.parse_args()

    suite = json.loads(EVALS.read_text(encoding="utf-8"))
    spec = next((e for e in suite["evals"] if e["id"] == args.eval_id), None)
    if spec is None:
        print(f"unknown eval id: {args.eval_id}")
        return 2

    failures: list[str] = []
    entries: list[dict[str, Any]] = []
    text: str | None = None
    if spec.get("artifact"):
        try:
            text = args.map.read_text(encoding="utf-8")
        except OSError as exc:
            failures.append(f"cannot read artifact: {exc}")
    else:
        try:
            episode_map = load(args.map)
            entries = [
                {
                    "file": e.file,
                    "season": e.season,
                    "episode": e.episode,
                    "episode_end": e.episode_end,
                }
                for e in episode_map.episodes
            ]
            if args.fixture is not None:
                missing = [
                    e.file for e in episode_map.episodes if not (args.fixture / e.file).exists()
                ]
                if missing:
                    failures.append(f"mapped files missing under fixture root: {missing}")
        except (MappingError, OSError, json.JSONDecodeError) as exc:
            failures.append(f"map failed CLI validation: {exc}")

    notes: dict[str, Any] = {}
    if any(a["kind"] == "flagged" for a in spec["assertions"]):  # type: ignore[index]
        if args.notes is None or not args.notes.is_file():
            failures.append("flagged assertions require --notes mapping-notes.json")
        else:
            try:
                loaded = json.loads(args.notes.read_text(encoding="utf-8"))
                if (
                    not isinstance(loaded, dict)
                    or not isinstance(loaded.get("items"), list)
                    or not isinstance(loaded.get("approvals"), dict)
                ):
                    failures.append("mapping-notes.json must be an object with items and approvals")
                else:
                    notes = loaded
            except (json.JSONDecodeError, OSError) as exc:
                failures.append(f"cannot read notes: {exc}")

    for assertion in spec["assertions"]:
        _check(assertion, entries, failures, notes, args.fixture, text)

    if failures:
        print("FAIL")
        for line in failures:
            print(f"  - {line}")
        return 1
    print(f"PASS {args.eval_id}: {len(spec['assertions'])} assertions")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
