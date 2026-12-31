# HANDOFF — continue on another PC

Status: Go port complete and pushed. `main` @ `1bbc5f2` (port `2e09d0f` + gate fixes `1bbc5f2`). Tree clean. CI will run on push to main.

## What this repo is

media-curator: agent-led media organization skill. The agent reads [`SKILL.md`](SKILL.md); the Go CLI `mc` does the deterministic work (Notion ↔ qBittorrent ↔ Jellyfin library). The CLI is a full Go rewrite of the former Python implementation, behaviour-identical.

## Get running on a new PC

Prerequisites:

- Go ≥ 1.27 (`go version`)
- Node ≥ 22.20 (for `npx skills`)
- Python 3.11+ with `uv` (evals tooling only)

Verify from the repo root:

```bash
go vet ./...          # exit 0
go test ./... -count=1   # 23 packages, 394+ tests, 0 failures
npx skills add . --list  # discovers the `media-curator` skill
uv run --no-project python evals/run.py doctor   # "doctor: ok"
```

Try the CLI: `go run ./cmd/mc --help`, `go run ./cmd/mc preflight` (read-only; on an unconfigured host it prints `no_runtime_root` and exit 1 — expected).

Install the skill elsewhere: `npx skills add markmybytes/media-curator`.

## Where truth lives

- Skill instructions: `SKILL.md` + `references/` (formats.md is the pinned contract doc; init.md owns init incl. §Get the executable).
- Behaviour spec: the deleted Python tree — `git show eaa50cb:scripts/media_curator/cli.py` (whole tree under `scripts/` at that commit). Contract goldens: `internal/cli/testdata/contract/*.json` (20, semantic compare; re-record with `MC_RECORD_CONTRACTS=1`).
- Eval fixtures: `internal/testdata/fixtures/FX-01..16`.
- CI/CD reference style: the user's `install-it` repo.
- Facts worth knowing: JSON payload parity = semantic (key order relaxed, error text exact against the Python spec); usage-error wording is an accepted cobra relaxation; Notion `Notes` is user-owned (the agent never writes it); `Done` never downgrades except a genuinely new qBit hash re-opening the row; unbound rows whose torrent vanished from qBit take `Blocked` via `mc notion set-status`.

## Parity rules (do not regress)

- JSON payloads: typed structs with snake_case tags. Key ORDER may differ from Python (user-relaxed); values, fields, and error TEXT must match the Python spec at `eaa50cb`. When touching a payload, grep the Python message template first.
- Contract goldens compare semantically (order-insensitive, timestamps/paths normalized).
- Exit codes 0 success / 1 failure-or-decision / 2 usage; JSON on stdout, logs on stderr.
- Accepted relaxation: usage-error wording is cobra-flavoured (stderr-only) — leave it.
- Command names, flags, subcommand shapes: identical to Python (`mc task deploy finalize`, etc.). `--help` is the usage SSoT.

## CI/CD

- `.github/workflows/ci.yml`: reusable, vet + test on windows-latest, Go caching.
- `.github/workflows/build_and_release.yml`: on tag `v*` — checks via reusable CI, then 5-platform build matrix (windows/linux/darwin × amd64/arm64), artifacts `mc_<os>_<arch>[.exe]`, release via ncipollo; `-alpha/-beta/-rc` become prereleases. No checksums file — installers verify the GitHub release-asset digest via the API (fail-closed).
- Bootstrap order matters: push `main`, confirm CI green, THEN tag (the release workflow calls reusable ci.yml `@main`).

## Not yet verified (honest list)

1. First release not tagged — `git tag v1.0.0 && git push origin v1.0.0` after CI green.
2. install.sh / install.bat happy path untested against a real release (404/failure paths tested locally).
3. No live end-to-end run yet (the skill's freeze rule: features frozen until one real release runs preflight → Done against the NAS).
4. Unasserted Python error branches may hide text drift of the note-text kind the oracle caught (B1).

## Open backlog

- Live release end-to-end (freeze-rule gate).
- `task subtitles` library-folder variant (post-deploy subtitle addition) — designed, frozen pending live-use evidence.
- dmhy torrent census re-run on a reachable host (P10, external).

## Dev conventions

- Gates per pass: `go vet ./...`, `go test ./... -count=1`, `evals/run.py doctor`.
- Docs are English, terse, STE-100 linted (`~/.agents/skills/asd-ste100/scripts/ste-lint.py`); accepted baseline violation: SKILL.md frontmatter description length.
- sole Go dependency: cobra. No new deps without strong justification.
