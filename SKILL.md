---
name: media-curator
description: Use when organizing downloaded movies or series for Jellyfin, matching qBittorrent torrents to Notion release rows, staging completed downloads, fixing episode or Season 00 numbering with NFOs, replacing an existing show folder, or updating media release status. Trigger on media organization, episode mapping, Jellyfin, qBittorrent, NFO, or Notion media tracker requests.
---

# Media Curator

## Workflow

Every session starts here.

1. **Run `preflight` (read-only). Follow its `message`. Exit 0 means ready.**
   Before `init`, read `references/init.md`. When the state is
   `no_runtime_root`, ask THREE path facts in ONE turn: this host's
   share-root mount, the qBit-side download root, and this host's mount of
   it. Never search the host's drives or folders for an existing root.
   `CONTEXT.md` rules: `references/formats.md` (§Context file).

Then branch on the request:

- **Explicit instruction.** Run the matching stage (§Stages). Collect only
  missing inputs (§Inputs).
- **No explicit instruction.** Observe read-only (`notion list --status
  Downloading` + `Blocked` rows, joined with `qbittorrent list`), report
  in Shape 1, suggest one next step in outcome language. Write nothing
  until the user answers. Read-only observing forbids writes, not
  research.

  Before you assign a torrent to a season row, or report a season row as
  no-match, check the wiki episode list for that show. This check is a
  required step. "Cannot check" means the lookup failed or the show has
  no wiki episode list. It never means "chose not to check". The episode
  range must fit that list (`references/analysis.md` §1.1 evidence
  triangle). A torrent with `S01` tokens whose range starts past another
  season's boundary belongs to the later row.

  Season tokens in torrent names and file names (`S01`, `S01E13`) are
  release-group scheme facts. They are never proof of the Notion season.
  Never state that a season row has no candidate from a token. If the
  boundary stays unknown after a real lookup attempt, the row reports
  "boundary unknown after lookup" and claims nothing about candidates.

  qBit↔Notion title joins cross scripts: romaji ↔ kanji ↔ English (Ron
  Kamonohashi = 鴨乃橋論的禁忌推理). Name a candidate as "the candidate" for
  a row only after you check its title names the same show. A torrent bound
  to another row (check the bound job's `qbit_name`) is never this row's
  candidate.

References load on demand: `init.md` (read before any `init` run),
`formats.md` (data shapes), `workflow.md` (flow behavior), `analysis.md`
(judgment knowledge), `presentation.md` (every user-facing shape).

## Invocation

The CLI is the bundled Python package in the skill folder's `scripts/`
directory. Run from `scripts/`:

```bash
uv run --no-project python -m media_curator <command>   # uv, downloads Python 3.15
python -m media_curator <command>                       # Python 3.15+ on PATH
```

`--help` on any command is the authoritative usage. All output is JSON.
Exit codes: 0 success, 1 failure or needs-decision, 2 usage. Every
filesystem-mutating command supports `--dry-run`. The dry-run JSON is the
agent's validation artifact — the user sees only the Stage 3 plan.

## Inputs

Collect only missing values:

- Notion row URL or page ID, and the requested task.
- `source_path`: composed per `references/formats.md` (§Path vocabulary).
- `library_root`: destinations are `<runtime_root>/<Destination value>`. A missing folder is a stop.
- TMDB ID when known: show id or movie id, never a season id.
- `Release Year` when a provider states it: the season release year for TV. Never guess it.
- Replacement scope and target folder.

## Runtime state ownership

- The CLI is the sole writer of `job.json`. Never hand-edit it. A wrong
  runtime root is an error, never an empty success.
- Bind with `task bind`, advance with task commands, always pass `--job`.
  The agent supplies judgment inputs only: page ID, hash, path mapping,
  and `episode-map.json`.
- One row may carry several torrents: one job per torrent with a distinct
  `--job-suffix`. One torrent matching several rows is a stop condition.

## Global rules

- Releases process sequentially — never two mutations on the share at once. A blocked release never blocks the batch. When the user says stop, finish at the next mutation-free point. Report Shape 1 with a resume pointer.
- The approval set is exactly three: row creation, exception mappings (Season 00, absolute conversions, cross-show material, low confidence, competing versions), and deploy. Everything else runs without asking.
- Present every user-facing report and question in the fixed shapes of `references/presentation.md`. Closed questions only.
- The agent never delegates its expertise to the user. Junk, NCOP, menu, and CD classifications stay internal (one junk count per release in the Stage 3 table). Specials research produces a proposal with evidence. The user reviews the proposal, not the reasoning.
- Never delete torrents, source files, or backups. Never overwrite a destination conflict. Freeze gates stay frozen pending live evidence: the live NAS end-to-end release, and the `task subtitles` library-folder variant.
- Stop on ambiguous episode identity or replacement target.
- NFO and artwork placement follows `references/formats.md` (§Media layout). All non-main files (per classification) go to `EXTRA/`. The CLI never drops or strands a file.

## Stages

0. **Set up (once per host).** Ask the three path facts in ONE turn, then
   run `init --runtime-root <path> --qbit-root <path> --qbit-mount <path>`.
   It seeds the runtime tree and the `CONTEXT.md` skeleton. The user
   hand-edits secrets in the share env file (point at file and line).
   Secrets never flow through chat. `references/init.md` owns the state
   table. When preflight reports `config.missing`, ask for the missing
   items before any task. This is the only time the user fills anything.
1. **Observe.** `preflight`, then Shape 1 report: one-line state, per-
   release rows, at most one question.
2. **Process (autonomous chain).** Match `Name`＋`Season` against
   `qbittorrent list`. Single high-confidence matches auto-link. Zero or
   multiple matches become Stage 3 items. The word "duplicate" requires
   `qbittorrent files` evidence (video-file counts and sizes). Identical
   normalized names are not duplicate evidence. Never label or bind on name
   similarity alone. A duplicate-suspicion candidate never auto-binds:
   straight to Stage 3 with that evidence. Then `task bind` → `task sync` → `task stage` (skip when the
   user already moved the files) → `inventory`. Build `episode-map.json`
   per `references/formats.md` (§Episode map) and `references/analysis.md`
   (§1.5 ladder). Episode-map `season` and `episode` values follow TMDB as
   given. The wiki episode list defines the Notion `Season` value
   (`references/analysis.md` §1.1 evidence triangle). High-confidence items pass silently. Every episode
   number needs evidence. An offset with no TMDB listing stays unmapped.
   Files of a different show never enter the map. Map junk videos (NCOP,
   NCED, menu, IV, sample) with `"extra": true`. They land in `EXTRA/`.
   Then `task organize` →
   `task verify` → HOLD. Report progress in Shape 1 between long copies.
   Record a failed release with its reason and skip it.
3. **Gate (one approval per batch).** Present Shape 2: the per-release
   table (match pair, episode ranges, junk count, subs flag, new folder
   name, action). Add the exceptions table and the rows to create.
   Multi-season single torrents split per season here. The series folder
   name is the series title. Year/TMDB suffixes belong to the scraper —
   never copy one into the other. `Release Year` is the season or movie
   release year. `episode-map.series.year` is the show year. Proceed only
   on approval.
4. **Deploy and close.** Apply the approved deploys. Deploy gates:
   `verify_status == "passed"`, and backup never auto-deleted. Crash
   recovery uses `task deploy finalize`. `task sync` writes `Done`. Close
   out in Shape 4: one line per release. Offer an optional manual scraper
   pass and an optional Jellyfin scan.

## Command facts the help does not carry

- `task sync` is the only evidence writer of `Downloaded`, `Done`, and `Blocked`. `notion set-status` writes the deliberate judgment statuses: `Downloading` at bind, `Organizing` after organize applies, and `Blocked` for unbound rows whose torrent left qBit. The triggers live in `references/workflow.md`.
- `task deploy` needs user approval every time. `--delete` deletes nothing: it permits a replacement whose candidate lacks files the target has. Target-unique files land in the backup. Backups are never deleted automatically.
- `task deploy finalize` advances to `Done` only when the state is `promoted`/`promoted_pure_add`, the stage is at least `verify`, and `verify_status == "passed"`. Every other state is report-only.
- `task organize movie` with several videos needs `--main-video <name>` from the agent. Every other video goes to `EXTRA/`. No flag is a stop condition. When asking the user: others under 40% of the largest are plausibly extras. Comparable sizes are competing versions — a Stage 3 exception with size evidence.
- Default staging path: `task bind` without `--staging-root` derives `<runtime_root>/.media-curator/staging/<job_id>/`. Multi-item releases split first, then bind one job per item with `--staging-root <staging>/_items/<name>` and a distinct `--job-suffix`.

## Auxiliary subtitles (out of scope)

Missing external subtitles never block, and the agent never searches for
subtitles. The standalone `task subtitles` commands place user-supplied
subtitles. `task subtitles resolve` renames one of a collision pair after
the user approves keeping both. Unpaired subtitle files go to `EXTRA/` with
the other non-main files. Organize never fails on them. Files under `subs/`
wait for `task subtitles`, and organize reports their count in `warnings`. Token order and plan schema:
`references/formats.md` (§Subtitles).

## Stop conditions

- Multiple or zero Notion matches for a torrent.
- qBit torrent is incomplete or errored, or no longer in qBit.
- A duplicate torrent matching a row that already holds a bound job.
- Missing path mapping (`qbit_root` or `qbit_mount` unset in config.json, or `content_path` outside `qbit_root`).
- A video under staging with no episode-map entry.
- A target show found in more than one library root.
- Ambiguous episode or special mapping that survived the research ladder.
- Destination conflict or basename collision.
- Replacement target or scope is uncertain.
- Rename fails on the media share.
- Required credential or permission is missing.
- Another host mutated job state within the freshness window.
