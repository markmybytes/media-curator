# HANDOFF — media-curator

## What this repo is

Agent-led media organization skill for a Jellyfin library. The agent reads
[`SKILL.md`](SKILL.md). The bundled Python CLI in `scripts/media_curator/`
does the deterministic work between the Notion tracker, qBittorrent, and the
library. The CLI uses only the Python 3.15 standard library. Nothing to
install.

Run the CLI from the skill's `scripts/` directory:

```bash
uv run --no-project python -m media_curator <command>   # uv
python -m media_curator <command>                       # Python 3.15+ on PATH
```

## Structure

- `SKILL.md`, `references/{init,formats,workflow,analysis,presentation}.md`:
  agent instructions.
- `scripts/media_curator/`: stdlib-only package, 19 modules, table-driven
  `cli.py`, templates in `templates/`.
- `tests/`: `unit/`, `contract/` (20 goldens + `test_cli_contract.py`),
  `fixtures/FX-01..16`, `test_eval_suite.py`.
- `evals/`: language-agnostic eval suite and `grade.py`.
- `pyproject.toml`, `.python-version`, `uv.lock`: project and dev tools.

## Where truth lives

- Skill instructions: `SKILL.md` and `references/`. `formats.md` is the pinned
  contract doc. `init.md` owns setup and §Get the executable.
- Contract goldens: `tests/contract/*.json` (20, semantic compare).
  Re-record with `MC_RECORD_CONTRACTS=1`.
- Eval fixtures: `tests/fixtures/FX-01..16`.
- Behavior spec: the old Python tree at commit `eaa50cb`. The old Go port
  sits on branch `go-port`. Example: `git show eaa50cb:scripts/media_curator/cli.py`.

## Gates

From the repo root:

```bash
uv run ruff check .
uv run ruff format --check .
uv run ty check
uv run pytest -q
uv run --no-project python evals/run.py doctor
```

STE-100 lint for the docs:
`uv run --no-project python "$HOME/.agents/skills/asd-ste100/scripts/ste-lint.py" SKILL.md references/init.md README.md HANDOFF.md`.
Accepted baseline: one SKILL.md frontmatter description length violation.

Gates G: the four `uv run` checks above. Gate D: evals `doctor` prints
`doctor: ok` with exit 0.

## Parity rules (do not regress)

- JSON payloads stay pinned by the goldens. Values and error text must match
  the old tree. The semantic compare relaxes key order and normalizes
  timestamps and paths.
- The contract goldens record every mutating command as a dry run.
- `--help` on every command is the usage SSoT for commands, flags, and
  subcommand shapes.
- Exit codes: 0 success, 1 failure or needs-decision, 2 usage. JSON goes to
  stdout. Diagnostics go to stderr.
- The CLI keeps usage-error wording loose. Do not pin it.
- Every filesystem-mutating command supports `--dry-run`.

## CI

`.github/workflows/ci.yml` has one job on windows-latest. Steps:
`actions/checkout@v7`, `astral-sh/setup-uv@v9` with cache,
`uv python install`, `uv sync --locked`, then the four G gates and gate D.
The workflow also runs on `workflow_call`.

## Pending items

1. Live release end-to-end against the NAS. This is the freeze-rule gate.
2. `task subtitles` library-folder variant (post-deploy subtitle addition).
   It is frozen pending live-use evidence.
3. dmhy torrent census. It is external and needs a reachable host.

## Size (Python LOC, `wc -l`)

| Area | Old tree | Current |
|---|---|---|
| Source (`scripts/**/*.py`) | 8,371 | 7,426 |
| Tests (`tests/**/*.py`) | 17,586 | 6,436 |
| Tests | 852 | 409 unit + 20 contract goldens |
