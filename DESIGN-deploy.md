# Deploy compatibility & EXTRA design

Status: proposed — nothing built yet. Review and approve sections separately.

## 1. EXTRA grammar (approved 2027-01-02)

Built @ 9da84eb.

New extras land like this:

```
<Show>/EXTRA/Season 04/<file's original path from the torrent>   ← extra belongs to a season
<Show>/EXTRA/<original path>                                     ← show-level extras
<Movie>/EXTRA/<original path>                                    ← movies
```

- Season number is zero-padded (`Season 04`), same as the standard season naming.
- The torrent's own folder structure is kept (a torrent with `SPs/` inside → `EXTRA/Season 04/SPs/…`). This matches how the existing 689 `EXTRA/` folders are shaped.
- Existing files are never overwritten: same path already there → skip + report.

## 2. Replacement rules for EXTRA

Built @ 20d5bbc.

- Replacing a season also replaces `EXTRA/Season NN/` (its content belongs to that season).
- Show-root `EXTRA/` is only touched by a whole-show (series) replace.
- Shared-season case (TMDB collapse): `EXTRA/Season 01/` is shared by rows → leave in place + report. Never silently swapped.

## 3. Season folder padding (bug fix, needed before first deploy)

Built @ 7c91cb1.

The library mostly uses `Season 1` (no zero). The CLI writes `Season 01`.
Today a deploy into an existing show would create a duplicate `Season 01` next to `Season 1`.

Rule: deploying into an existing show copies that show's existing padding.
New shows: `Season 01` padded (matches new TMM 5.3.6 output).
Same rule for `EXTRA/Season NN` subfolders.

## 4. NFO never-downgrade (needed before first deploy)

Built @ 15a3ad7.

Library NFOs are full TMM scrapes (plot, actors, art). CLI NFOs are tiny stubs.

Rule: an existing NFO at the destination always wins.
CLI stubs only fill gaps (new episodes with no NFO).
Never replace a rich NFO with a stub.

## 5. Dropped designs (recorded so we don't relitigate)

- Release-group folders in EXTRA (`EXTRA/<release>/…`) — the real library does not organize that way.
- Ownership ledger (index of who deployed which file) — TMM renames the library, so any recorded index goes stale. The library is read fresh at deploy time instead.
- `task prune` / Torrent Name column — already removed earlier.

## 6. Build order

- **Stage 1 (now):** sections 1–4. Small, testable, unblocks the three staged first deploys.
- **Stage 2 (after first live deploys):** episode-set replacement — season-scope replace touches only the episodes the candidate's map covers; everything else in the season folder is left and reported. Design exists (read-fresh, NFO-content attribution — verified viable against the real library). Build only with live-deploy evidence in hand.

## 7. Known wrinkles (carried, not solved here)

- TMDB collapse: multiple Notion rows share one `Season 01` folder (real case: 药屋 on disk, E1–48 in one folder). Stage 2 territory.
- Two same-named torrents from one group (Dr.STONE halves): both write into the same `EXTRA/Season 04/` — fine; replaced together with the season.
- Library anomalies (not skill work): `movies/字幕/` orphan subs, empty stub folders (`Tenet 天能`, `VCBTEMP`, `animations/EXTRA`), wrong-show plot in `dramas/Doctor X`, unbalanced-bracket movie folder name.
