[![skills.sh](https://skills.sh/b/markmybytes/media-curator)](https://skills.sh/markmybytes/media-curator)

# media-curator

Agent-led media organization skill for a Jellyfin library. The agent reads
[`SKILL.md`](SKILL.md) and drives the workflow. A bundled Python CLI in
`scripts/media_curator/` does the deterministic work between the Notion
tracker, qBittorrent, and the Jellyfin library. The CLI uses only the Python
3.15 standard library.

## Install

```bash
npx skills add markmybytes/media-curator
```

The skill folder includes the CLI. Nothing else to install.

## Usage

Start with [`SKILL.md`](SKILL.md). It is the entry point the agent follows.

Run the CLI from the skill's `scripts/` directory:

```bash
uv run --no-project python -m media_curator <command>   # uv, downloads Python 3.15
python -m media_curator <command>                       # Python 3.15+ on PATH
```

`--help` on any command is the authoritative usage. All output is JSON. Exit
codes: 0 success, 1 failure or needs-decision, 2 usage.

## Configuration

- Per-host config: `~/.config/media-curator/config.json`. Keys: `runtime_root`,
  `qbit_root`, `qbit_mount`. No environment variable overrides them.
  `--runtime-root` overrides the config value at invocation.
- Shared secrets: `<runtime_root>/.media-curator/.env`. It holds secrets and
  endpoints only. Variable names are in
  `scripts/media_curator/templates/env.sample`. Load order: real environment,
  then share file. Earlier sources win.
- Runtime data: `<runtime_root>/.media-curator/` (jobs, staging, torrent
  archive, `CONTEXT.md`). Run `init --runtime-root <path>` to seed it. `init`
  never overwrites existing files.

## Development

Requires `uv`. The project pins Python 3.15.

```bash
uv sync                                  # environment + dev tools
uv run ruff check .                      # lint
uv run ruff format --check .             # formatting
uv run ty check                          # type check
uv run pytest -q                         # tests
uv run --no-project python evals/run.py doctor   # eval fixtures
```

Record contract goldens after an intended payload change:
`MC_RECORD_CONTRACTS=1 uv run pytest tests/contract -q`.

## License

GPL-3. See [`LICENSE`](LICENSE).
