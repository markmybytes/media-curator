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
`--help` on any command is the authoritative usage. All output is JSON.

## Configuration

Per-host config `~/.config/media-curator/config.json`: shapes and keys in
[`references/formats.md`](references/formats.md). Setup: `init --runtime-root
<path>` seeds the runtime data and never overwrites existing files
([`references/init.md`](references/init.md)).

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
