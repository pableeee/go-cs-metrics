# go-cs-metrics

A command-line tool for parsing Counter-Strike 2 match demos (`.dem`) and computing detailed player performance metrics. Designed for repeatable, automated analysis: ingest demos, extract tick-level events, aggregate metrics, and surface actionable insights — what to train, where performance is weak, and how you compare against players at different skill levels.

---

## Table of Contents

- [Features](#features)
- [Prerequisites](#prerequisites)
- [Installation](#installation)
- [Quick Start](#quick-start)
- [Commands](#commands)
  - [parse](#parse)
  - [convert](#convert)
  - [replay](#replay)
  - [info](#info)
  - [list](#list)
  - [show](#show)
  - [player](#player)
  - [rounds](#rounds)
  - [trend](#trend)
  - [deaths](#deaths)
  - [swing](#swing)
  - [query](#query)
  - [sql](#sql)
  - [drop](#drop)
  - [analyze](#analyze)
  - [export](#export)
  - [vrs-sync](#vrs-sync)
  - [backtest-dataset](#backtest-dataset)
  - [summary](#summary)
  - [hydrate](#hydrate)
  - [compile](#compile)
- [Updating: old archives and databases](#updating-old-archives-and-databases)
- [Integration with simbo3](#integration-with-simbo3)
- [Metric Definitions](#metric-definitions)
  - [General](#general)
  - [Entry Frags](#entry-frags)
  - [Trades](#trades)
  - [Utility](#utility)
  - [Crosshair Placement](#crosshair-placement)
  - [Scan Volatility](#scan-volatility-panic-swiping)
  - [Round Context](#round-context-resources--positioning)
  - [Duel Engine](#duel-engine)
  - [AWP Death Classifier](#awp-death-classifier)
  - [Flash Quality](#flash-quality)
  - [Weapon Breakdown](#weapon-breakdown)
- [Database](#database)
- [Architecture](#architecture)
- [Development](#development)
- [Testing](#testing)
- [Known Limitations & Roadmap](#known-limitations--roadmap)

---

## Features

- **Full demo parsing** — tick-level event extraction using [`demoinfocs-golang`](https://github.com/markus-wa/demoinfocs-golang): kills, damage, flashes, weapon fires, spotted-flag transitions.
- **Rich metric suite** — K/D/A, ADR, KAST, HS%, entry frags, trade kills/deaths, utility damage, flash assists, flash quality, crosshair placement, duel engine (exposure time, hits-to-kill, pre-shot correction), AWP death classification.
- **Role detection** — per-match heuristic label (AWPer / Entry / Support / Rifler) computed from kill distribution and opening/utility stats; shown in the player table.
- **Buy type** — eco/half/force/full classification per player per round, derived from equipment value at freeze-end; used in drill-down tables.
- **Aim timing** — Median TTK (ms from first shot fired to kill), Median TTD (ms from enemy's first shot to your death), and one-tap kill percentage.
- **Trade timing** — Median milliseconds between a trade kill and the kill being traded, and between a trade death and the teammate's retaliatory kill.
- **Round W/L tracking** — `won_round` flag per player per round; aggregated as win rate in the `player` and `analyze` commands; broken down by economy tier (eco/force/half/full) and post-plant context.
- **FHHS breakdown** — first-hit headshot rate segmented by weapon bucket and distance bin, with Wilson 95% CI and automatic priority bin detection.
- **Cross-match player analysis** — `player` command aggregates stats across all stored demos for one or more SteamID64s, producing a full overview + duel + AWP + FHHS + aim timing report per player.
- **Per-round drill-down** — `rounds` command shows per-round side, buy type, K/A/damage, KAST, and tactical flags for one player in one match, with a buy profile summary.
- **Per-weapon breakdown** — kills, HS%, assists, deaths, damage, hits, damage-per-hit per weapon per player.
- **`.csraw2.tar` intermediate format** — `convert` runs a single demoinfocs pass via `parserv2` and writes a tar of `header.json` + per-stream zstd-parquet files. The `replay` command re-ingests from `.csraw2.tar` without the original demo at parquet-decode speed (no demoinfocs, no GOMEMLIMIT, many workers). Schema details: `docs/csraw-v2-spec.md` in the `csraw` repository.
- **Idempotent ingestion** — demos are SHA-256 hashed; re-parsing the same file is a no-op.
- **SQLite storage** — portable single-file database at `~/.csmetrics/metrics.db`; no server required.
- **Focus mode** — any output command accepts `--player <SteamID64>` to highlight your row and filter weapon tables to your stats only.

---

## Prerequisites

- **Go 1.24+**, only to build from source
- A CS2 `.dem` file (download manually from Refrag, cs-demo-manager, or CS2's Watch menu)

---

## Installation

Binaries for Linux, macOS (both amd64 and arm64) and Windows (amd64) are on the [releases page](https://github.com/pableeee/go-cs-metrics/releases/latest). To build from source instead:

```sh
# Clone the repo
git clone https://github.com/pableeee/go-cs-metrics
cd go-cs-metrics

# Build binary into repo root
make build

# Or install to ~/go/bin so it's in your PATH
make install
```

The binary is named `go-cs-metrics`. Its own help calls it `csmetrics`.

After an update, see [Updating: old archives and databases](#updating-old-archives-and-databases).

---

## Quick Start

**Single demo (quickest start):**

```sh
# Parse a demo and store its metrics
./go-cs-metrics parse /path/to/match.dem

# Highlight your stats (replace with your Steam ID64)
./go-cs-metrics parse /path/to/match.dem --player 76561198XXXXXXXXX
```

**Batch workflow (preferred for large event directories):**

```sh
# Step 1 — convert .dem → .csraw2.tar (one demoinfocs pass per demo)
GOMEMLIMIT=4294967296 ./go-cs-metrics convert --dir ~/demos/pro/iem_katowice_2025/ --tier pro

# Step 2 — ingest into DB (no demoinfocs, many workers, parquet decode only)
./go-cs-metrics replay --dir ~/demos/pro/iem_katowice_2025/ --workers 8
```

The date of a match is the modification time of its `.dem`, which copying or unpacking can change. Check it with `info` before converting. Demos downloaded with `demoget` need `demoget touch-dates` first.

**Querying stored data:**

```sh
# List all stored demos
./go-cs-metrics list

# Re-inspect a stored match by its hash prefix
./go-cs-metrics show a3f9c2 --player 76561198XXXXXXXXX

# Cross-match analysis for a player (all stored demos)
./go-cs-metrics player 76561198XXXXXXXXX

# Compare two players side-by-side
./go-cs-metrics player 76561198XXXXXXXXX 76561198012345678
```

---

## Commands

All commands share two global flags:

| Flag | Description |
|------|-------------|
| `--db <path>` | Path to SQLite database (default: `~/.csmetrics/metrics.db`) |
| `-s` / `--silent` | Hide metric explanations printed before each table (verbose output is shown by default) |

```sh
./go-cs-metrics --db /custom/path/metrics.db <command>
./go-cs-metrics -s player 76561198XXXXXXXXX
```

---

### parse

Parse one or more `.dem` or `.csraw2.tar` files, aggregate all metrics, and store the results. If a demo was already parsed (same SHA-256 hash), the cached results are shown (single mode) or the file is skipped (bulk mode).

```
./go-cs-metrics parse [<demo.dem|.csraw2.tar>...] [--dir <directory>] [flags]
```

Accepts both raw `.dem` files (parsed via `parserv2` and bridged to `RawMatch`) and pre-converted `.csraw2.tar` archives interchangeably. For batch work with `.csraw2.tar`, the dedicated [`replay`](#replay) command is faster (skips the per-file duplicate check overhead and supports many workers without RAM pressure). For `.dem` files, `--workers 1` is strongly recommended to avoid OOM — see [Memory behaviour](#known-limitations--roadmap).

**Bulk mode** — triggered when more than one demo is provided (via multiple args or `--dir`). Full tables are suppressed; a compact status line is printed per demo instead, followed by a stored/skipped/failed summary. Parse and aggregate elapsed times are included in the status line.

**Parallelism** — in bulk mode, demos are parsed and aggregated in parallel across multiple worker goroutines (default: `NumCPU`). Database writes are always serialised on the main goroutine, so there is no SQLite contention regardless of worker count. For `.dem` files use `--workers 1` to prevent OOM. For `.csraw2.tar` files, many workers are safe and recommended.

**Timing** — after each successfully processed demo, elapsed times for the parse and aggregate stages (and their total) are printed. In single mode this appears as a line before the tables; in bulk mode it is appended to the per-demo status line.

| Flag | Default | Description |
|------|---------|-------------|
| `--player` | `0` | SteamID64 of the player to highlight in output tables |
| `--type` | `Competitive` | Match type label stored in the database (e.g. `FACEIT`, `Scrim`) |
| `--tier` | `""` | Tier label for baseline comparisons (e.g. `faceit-5`, `premier-10k`); auto-detected from an `event.json` sidecar in the demo directory if present |
| `--baseline` | `false` | Mark this demo as a baseline reference match |
| `--dir` | `""` | Directory containing `.dem` and/or `.csraw2.tar` files to parse in bulk |
| `--workers` | `0` | Number of parallel parse+aggregate workers in bulk mode (`0` = `NumCPU`); use `1` for `.dem` files |

**Output tables:**

1. **Match summary** — map, date, type, score, hash prefix
2. **Player roster** — compact name → SteamID64 listing (one row per player)
3. **Player stats** — K/A/D, K/D, HS%, ADR, KAST%, role, entry kills/deaths, trade kills/deaths, flash assists, effective flashes, utility damage, crosshair median angle
4. **Duel engine** — duel wins/losses, median exposure time on wins and losses, median hits-to-kill, first-bullet HS rate, pre-shot correction angle and % under 2°
5. **AWP death classifier** — total AWP deaths, % dry-peek, % re-peek, % isolated
6. **Weapon breakdown** — per-weapon kills, HS%, assists, deaths, damage, hits, damage-per-hit (filtered to `--player` if specified)
7. **Aim timing** — median TTK, median TTD, one-tap%, counter-strafe%
8. **Clutch** — 1v1–1v5 attempt/win counts per player

> **Note:** Per-side (CT/T) breakdown is available via `show` but not `parse`. FHHS (first-hit headshot rate by weapon × distance) is only shown in the `player` command where cross-match sample sizes are large enough to be meaningful.

**Examples:**

```sh
# Single demo with focus player
./go-cs-metrics parse match.dem --player 76561198XXXXXXXXX --type Competitive

# Bulk: parse entire CS2 replays folder
./go-cs-metrics parse --dir '/path/to/csgo/replays' --player 76561198XXXXXXXXX

# Bulk: shell glob (multiple positional args)
./go-cs-metrics parse /replays/match730_*.dem
```

```
Parsing match.dem...
  parse: 4.2s  aggregate: 312ms  total: 4.512s

Map: de_mirage  |  Date: 2026-02-20  |  Type: Competitive  |  Score: CT 13 – T 7  |  Hash: a3f9c2d81b40

 ┌─────────────────────────────────────────────────────────────────────────────────────────────────────┐
 │                                          PLAYER STATS                                               │
 ├────┬────────────┬──────┬───┬───┬───┬──────┬─────┬───────┬───────┬─────────┬─────────┬─────────┬───┤
 │    │ NAME       │ TEAM │ K │ A │ D │  K/D │ HS% │   ADR │ KAST% │ ENTRY_K │ ENTRY_D │ TRADE_K │...│
 ├────┼────────────┼──────┼───┼───┼───┼──────┼─────┼───────┼───────┼─────────┼─────────┼─────────┼───┤
 │ > │ YourName   │ CT   │ 18│  4│ 12│ 1.50 │ 44% │ 87.3  │  73%  │       3 │       2 │       4 │...│
 ...
```

Bulk mode output (results arrive as workers finish, order may differ from input):

```
Parsing 3 demos with 8 worker(s)...
  [2/3] match2.dem  stored: Dust2   2024-11-02  10–4  10 players  14 rounds  (parse 3.8s  agg 290ms  total 4.1s)
  [1/3] match1.dem  stored: Mirage  2024-11-01  13–5  10 players  18 rounds  (parse 4.2s  agg 312ms  total 4.5s)
  [3/3] match3.dem  skipped (already stored)

Done: 2 stored, 1 skipped, 0 failed (total 3)
```

---

### convert

Convert `.dem` files to the `.csraw2.tar` intermediate format. This runs one demoinfocs parse pass per demo (via `internal/parserv2`) and writes a tar archive of `header.json` + per-stream zstd-parquet files alongside (or separately from) the original. No database writes occur.

```
./go-cs-metrics convert --dir <event_dir> --tier <tier> [flags]
```

`.csraw2.tar` is the v2 intermediate format — see `docs/csraw-v2-spec.md` in the `csraw` repository for the schema. It captures every gameplay-relevant field the parser sees, so computing the metrics again never needs the `.dem`. The `.dem` files can be deleted to reclaim disk space once their archives exist, with one caveat: what a later version of the converter adds to the format can only come from the `.dem`. See [Upgrading old archives](docs/upgrading-archives.md).

> **Memory:** Each `.dem` parse can need several GB (up to 29 GB measured). Always set `GOMEMLIMIT` and keep `--workers 1` during conversion.

| Flag | Default | Description |
|------|---------|-------------|
| `--dir` | *(required)* | Directory containing `.dem` files |
| `--tier` | *(required)* | Tier label embedded in `header.tier` (e.g. `pro`) |
| `--out-dir` | same as `--dir` | Output directory for `.csraw2.tar` files |
| `--workers` | `1` | Parallel conversion workers; keep at 1 to avoid OOM |
| `--force` | `false` | Overwrite existing `.csraw2.tar` files |
| `--no-sounds` | `false` | Leave the sounds of the recording out of the archive |

**Example:**

```sh
# Convert all demos in an event directory (sequential, GOMEMLIMIT required)
GOMEMLIMIT=4294967296 ./go-cs-metrics convert --dir ~/demos/pro/iem_katowice_2025/ --tier pro

# Write .csraw2.tar files to a separate output directory
GOMEMLIMIT=4294967296 ./go-cs-metrics convert \
  --dir ~/demos/pro/iem_katowice_2025/ \
  --tier pro \
  --out-dir ~/demos/converted-pro/iem_katowice_2025/
```

```
Converting 47 demos with 1 worker(s)...
  [1/47] astralis-vs-navi-m1-mirage.dem  converted  (2m14.3s)
  [2/47] g2-vs-vitality-m1-inferno.dem   converted  (1m58.6s)
  ...
Done: 47 converted, 0 skipped, 0 failed (total 47)
```

---

### replay

Ingest `.csraw2.tar` files into the database. No demoinfocs is involved — the parquet streams are decoded, run through `csraw2bridge` to produce a `RawMatch`, and fed directly to the aggregator. Supports many parallel workers without RAM pressure.

```
./go-cs-metrics replay --dir <event_dir> [flags]
```

This is the fast path for (re-)building the database from a set of `.csraw2.tar` files. Per-demo cost is dominated by parquet decode — no demoinfocs work needed. Archives of every schema version are accepted.

`--force` replaces the stored row: the match type goes back to the archive's, the baseline mark is removed, and `event_id` is only kept if the directory has its `event.json`. [How to restore them](docs/upgrading-archives.md#1-refresh-the-database-replay---force).

| Flag | Default | Description |
|------|---------|-------------|
| `--dir` | *(required)* | Directory containing `.csraw2.tar` files |
| `--tier` | *(empty)* | Override the tier label embedded in `header.tier` |
| `--workers` | `1` | Parallel worker count; bump to NumCPU for batch rebuilds |
| `--force` | `false` | Re-ingest demos already stored in the database |

**Example:**

```sh
# Fast re-ingest from .csraw2.tar files into the DB
./go-cs-metrics replay --dir ~/demos/converted-pro/iem_katowice_2025/ --workers 32
```

```
Replaying 47 files with 32 worker(s)...
  [3/47]  g2-vs-vitality-m1-inferno.csraw2.tar    stored: Inferno  2025-01-22  ...  (152ms)
  [1/47]  astralis-vs-navi-m1-mirage.csraw2.tar   stored: Mirage   2025-01-21  ...  (148ms)
  ...
Done: 47 stored, 0 skipped, 0 failed (total 47)
```

---

### list

List all demos stored in the database, ordered by match date (newest first).

```
./go-cs-metrics list
```

**Output columns:** hash prefix, map, date, type, CT–T score, tickrate.

Map names are stored in normalized title-case form (e.g. `Mirage`, not `de_mirage`).

```
HASH            MAP       DATE        TYPE          SCORE   TICK
──────────────  ────────  ──────────  ────────────  ──────  ────
a3f9c2d81b40    Mirage    2026-02-20  Competitive   13-7    128
b7e1a4f03c22    Inferno   2026-02-18  FACEIT        16-14   64
...
```

---

### show

Display the full stats for a previously stored match by its hash prefix (at least 6 characters, enough to be unambiguous).

```
./go-cs-metrics show <hash-prefix> [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--player` | `0` | SteamID64 to highlight and filter weapon tables |

**Example:**

```sh
./go-cs-metrics show a3f9c2 --player 76561198XXXXXXXXX
```

Outputs the same tables as `parse` with one addition: a **per-side breakdown** (K/A/D, ADR, KAST%, entry/trade counts for CT and T halves separately) is inserted after the player stats table.

---

### info

Show basic metadata and database status for one or more demo files without performing a full parse.

```
./go-cs-metrics info <demo.dem|.csraw2.tar> [<demo.dem|.csraw2.tar>...]
```

- **`.dem` files** — only the first 64 KB is read to compute the quick hash; completes in milliseconds even for multi-gigabyte demos.
- **`.csraw2.tar` files** — `header.json` is read directly (no parquet decode); shows the embedded SHA-256, quick hash, map, date, tier, schema version, and player count.

`info` opens the database, so on a new machine it fails until the first `parse` or `replay` has created `~/.csmetrics/`.

**Example output — `.dem` already stored:**
```
File:   g2-vs-mouz-m1-overpass.dem
Size:   1.1 GB
Mtime:  2026-01-15 14:32:00
Hash:   abc123def456789a  (quick, 64 KB)
Status: IN DB
  Hash:  abc123def456789a
  Map:   de_overpass
  Date:  2026-01-15
  Score: CT 8 — T 13
  Tier:  pro
  Event: iem_krakow_2026
  Tick:  64
```

**Example output — `.csraw2.tar` already stored:**
```
File:   g2-vs-mouz-m1-overpass.csraw2.tar
Size:   1.7 MB
Mtime:  2026-01-15 14:45:00
Format: csraw2.tar (schema 2.9.0)
Hash:   abc123def456789a  (embedded SHA-256)
Quick:  9f7e1234abcd5678  (first 64 KB)
Map:    de_overpass
Date:   2026-01-15
Tier:   pro
Players:10
Status: IN DB
  Hash:  abc123def456789a
  Map:   de_overpass
  Date:  2026-01-15
  Score: CT 8 — T 13
  Tier:  pro
  Event: iem_krakow_2026
  Tick:  64
```

**Example output — demo not yet parsed:**
```
File:   new-match.dem
Size:   740.2 MB
Mtime:  2026-02-25 10:00:00
Hash:   xyz789abc123def4  (quick, 64 KB)
Status: NOT IN DB
```

Useful for quickly checking whether a demo is already in the database before deciding whether to run `parse` or `replay`.

---

### player

Aggregate all stored demo data for one or more SteamID64s and print a full cross-match performance report. Each player gets a sequential report with four tables.

```
./go-cs-metrics player <steamid64> [<steamid64>...] [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--map <name>` | `""` | Only include matches on this map (e.g. `nuke`, `de_nuke`; prefix stripped, case-insensitive) |
| `--since <date>` | `""` | Only include matches on or after this date (`YYYY-MM-DD`) |
| `--last <N>` | `0` | Only use the N most recent matches (applied after map/since filters) |
| `--top <N>` | `0` | Automatically append the top N players from the database by Rating 2.0 proxy; useful for comparing yourself against the strongest players in your demo set |
| `--top-min <N>` | `3` | Minimum number of qualifying demos a player must have to be considered for `--top` ranking |
| `--roles` | `false` | Print HLTV-style role decomposition (Firepower / Entrying / Trading / Opening / Clutching / Sniping / Utility) after the default tables. See [docs/hltv-metrics-reference.md](docs/hltv-metrics-reference.md) for what each metric measures. |
| `--per <unit>` | `round` | Rate denominator for `--roles` output. `round` shows per-round rates (KPR, ADR, etc.); `24` multiplies them by 24 for HLTV-style "per 24 rounds" (≈ one half) display. Percentages and per-round-win rates are unchanged. |
| `--side <side>` | `both` | Restrict `--roles` metrics **and the FHHS table** to rounds on this side only. FHHS is sliced via `player_duel_segments.round_number` joined to `player_round_stats`; segments predating the round column (`round_number = -1`) cannot be attributed, are excluded, and their first-hit count is reported on stderr so a stale DB never looks like a genuine drop in sample size — run `replay --force` to backfill.  For `--roles`: `both` shows the full picture (with CT and T columns side-by-side in Role Overview); `ct` or `t` narrows the headline (rating, rounds, KAST/KPR/DPR/ADR) and every per-round metric to that side. Metrics from non-side-tagged match-level columns (trade kills, saved/saved-by, assisted kills, sniper kills, utility, HLTV flash assists, time alive) stay combined. |

**Output tables** (all requested players appear as rows in the same combined tables):

1. **Overview** — matches played, K/A/D, K/D, HS%, ADR, KAST%, entry kills/deaths, trade kills/deaths, flash assists, effective flashes
2. **Duel profile** — duel wins/losses, average exposure time (win and loss), average hits-to-kill, average pre-shot correction
3. **AWP breakdown** — total AWP deaths with dry-peek %, re-peek %, and isolated %
4. **Map & side split** — K/D, HS%, ADR, KAST%, entry/trade counts broken down by map and side (CT/T)
5. **Aim timing** — role, average TTK, average TTD, one-tap%, average counter-strafe%
6. **Clutch** — 1v1–1v5 attempt/win counts per player
7. **FHHS table** — first-hit headshot rate by weapon bucket × distance bin, Wilson 95% CI, sample quality flags, priority bins marked with `*` (one table per player)
8. **Role decomposition** *(when `--roles` is set)* — 8 additional tables: Role Overview (combined / CT / T Rating 2.0, KAST, KPR/DPR, ADR, multi-kill %) plus one section per role. Sniper round-with-kill / Utility kills / Flashes thrown / Opponent-flash seconds come from event tables (`player_death_events`, `grenade_events`, `flash_events`) which are only populated for demos aggregated after passes 12/13 shipped — older demos render `—` for those rows. Re-run `replay --dir <event>/ --force` to backfill.

**Examples:**

```sh
./go-cs-metrics player 76561198XXXXXXXXX
./go-cs-metrics player 76561198XXXXXXXXX --map nuke
./go-cs-metrics player 76561198XXXXXXXXX --since 2026-01-01 --last 10

# Compare yourself against the top 5 players in your demo set
./go-cs-metrics player 76561198XXXXXXXXX --top 5

# Same but restricted to nuke and at least 5 qualifying demos per player
./go-cs-metrics player 76561198XXXXXXXXX --map nuke --top 5 --top-min 5

# Print the HLTV-style role decomposition (Firepower/Entry/Trade/Open/Clutch/Snipe/Util)
./go-cs-metrics player 76561198XXXXXXXXX --roles

# CT-side only, per-24-rounds view (HLTV's "per half" framing)
./go-cs-metrics player 76561198XXXXXXXXX --roles --side ct --per 24
```

When `--roles` is set, the Role Overview also gains a `RANK` column showing the
player's cohort percentile against all other DB players with ≥200 rounds in the
same date window. Hidden when the cohort is too small (fewer than 30 qualifying
players).

When `--top N` is used, the highest-rated players not already in the request are resolved from the database (same `--map`/`--since` filters applied; `--last` does not affect ranking), and a note is printed before the tables:

```
Top-5 by rating added: s1mple, NiKo, ZywOo, device, sh1ro
```

The **Rating 2.0 proxy** used for ranking (community approximation, not official HLTV math, expect ±0.05–0.10 deviation):

```
Impact = 2.13×KPR + 0.42×APR − 0.41
Rating ≈ 0.0073×KAST% + 0.3591×KPR − 0.5329×DPR + 0.2372×Impact + 0.0032×ADR + 0.1587
```

```
=== YourName (76561198XXXXXXXXX) — 38 matches ===

 PLAYER     | MATCHES | K   | A   | D   | K/D  | HS%  | ADR   | KAST% | ...
 YourName   |      38 | 760 | 220 | 580 | 1.31 | 40%  | 110.0 |  75%  | ...

 PLAYER     | W   | L   | AVG_EXPO_WIN | AVG_EXPO_LOSS | AVG_HITS/K | AVG_CORR
 YourName   | 620 | 550 |       800 ms |        400 ms |        2.4 |     2.5°

...

 BUCKET | DIST    | N  | FHHS  | 95% CI        | FLAG
 AK   * | 10-15m  | 79 | 14.3% | [7.7%, 25.0%] | OK
```

Integer stats (kills, duels, etc.) are **summed** across matches. Float medians (exposure, correction) are **averaged** per match. FHHS is computed from raw count totals for accuracy.

---

### rounds

Per-round drill-down table for one player in one match. Shows side, buy type, kills/assists/damage, KAST, and tactical flags per round, plus a buy profile summary line.

```
./go-cs-metrics rounds <hash-prefix> <steamid64> [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--clutch` | `false` | Only show clutch rounds (`CLUTCH_1vN`) |
| `--post-plant` | `false` | Only show post-plant rounds (`POST_PLT`) |
| `--side <CT\|T>` | `""` | Filter by side |
| `--buy <type>` | `""` | Filter by buy type: `eco`, `half`, `force`, `full` |

**Example:**

```sh
# All rounds
./go-cs-metrics rounds a3f9c2 76561198XXXXXXXXX

# Only clutch rounds
./go-cs-metrics rounds a3f9c2 76561198XXXXXXXXX --clutch

# Eco rounds on CT side
./go-cs-metrics rounds a3f9c2 76561198XXXXXXXXX --buy eco --side CT
```

```
=== PlayerName — Mirage — 25 rounds ===

 RD | SIDE | BUY   | K | A | DMG | KAST | DWELL% | REV | FLAGS
  1 | CT   | full  | 2 | 0 | 150 | ✓    |    78% |   0 | OPEN_K
  2 | CT   | full  | 0 | 1 |  45 | ✓    |    72% |   3 |
  3 | CT   | eco   | 0 | 0 |   0 |      |    61% |   8 |
 ...

Buy Profile: full=14 (56%)  force=5 (20%)  half=3 (12%)  eco=3 (12%)
```

FLAGS: `OPEN_K` = opening kill, `OPEN_D` = opening death, `TRADE_K` = trade kill, `TRADE_D` = trade death, `POST_PLT` = bomb was planted this round, `CLUTCH_1vN` = player was last alive on their team facing N enemies.

DWELL% / REV: out-of-combat scan volatility for the round — see [Scan Volatility](#scan-volatility-panic-swiping). `—` when the round had under 5 s of qualifying out-of-combat time.

> **Note:** New columns are added automatically at startup. Re-parse demos after an update to populate newly added metrics with correct values.

---

### trend

Chronological per-match performance trend for a single player. Shows two tables in ascending match-date order.

```
./go-cs-metrics trend <steamid64>
```

**Table 1 — Performance Trend:** DATE, MAP, RD (rounds), K, A, D, K/D, KPR (kills per round), ADR, KAST%

**Table 2 — Aim Timing Trend** (only shown if TTK/TTD data exists): DATE, MAP, RD, MEDIAN_TTK, MEDIAN_TTD, ONE_TAP%, CS%, TRADE_K_MS, DWELL%, REV/MIN, YAW°/S

**Example:**

```sh
./go-cs-metrics trend 76561198XXXXXXXXX
```

```
--- Performance Trend ---
 DATE        | MAP     | RD | K  | A | D  | K/D  | KPR  | ADR   | KAST%
 2026-01-10  | Mirage  | 24 | 18 | 5 | 14 | 1.29 | 0.75 |  82.3 |  71%
 2026-01-15  | Inferno | 26 | 22 | 3 | 11 | 2.00 | 0.85 |  97.1 |  77%
 ...
```

---

### deaths

Death drill-down for a single player: how, where, and when you die. Aggregates
`player_death_events` and breaks the deaths down by round phase, engagement
distance, killing weapon, and map.

```
./go-cs-metrics deaths <steamid64> [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--map <name>` | all | Filter to one map (with or without the `de_` prefix) |
| `--since <date>` | none | Only deaths on or after this date (`YYYY-MM-DD`) |
| `--before <date>` | none | Only deaths strictly before this date (`YYYY-MM-DD`) |
| `--phase <phase>` | all | Restrict to one round phase: `pistol`, `early`, `mid`, `late`, `post_plant` |
| `--top-weapons <n>` | `12` | Max rows in the weapon breakdown (`0` = all) |

**Tables:**

1. **Death Profile** — DEATHS, ROUNDS, DPR, HS_TAKEN%, FLASHED%, TRADED%, OPENING%, AVG_DIST
2. **Deaths by Round Phase** — the round timeline (pistol → early/mid/late, with `post_plant` overriding once the bomb is down)
3. **Deaths by Engagement Distance** — same bins as the FHHS duel table, so the two read side by side
4. **Deaths by Weapon** — what kills you, most frequent first
5. **Deaths by Map** — shown only when the filter spans more than one map

Every breakdown carries the same rate columns (HS_TAKEN%, FLASHED%, TRADED%,
OPENING%, AVG_DIST), so you can compare *how* you die across slices rather than
just *how often*.

`ROUNDS` and `DPR` render as `—` when `--phase` is set, since a phase covers
only a subset of rounds and the rate would be misleading.

**Example:**

```sh
./go-cs-metrics deaths 76561198XXXXXXXXX --map mirage
```

```
--- Death Profile — cholove ♡ — 45 maps · 642 deaths · 2025-08-28 → 2026-07-24 ---
 DEATHS | ROUNDS | DPR  | HS_TAKEN% | FLASHED% | TRADED% | OPENING% | AVG_DIST
    642 |    919 | 0.70 |     44.2% |     3.6% |   16.5% |    11.4% |    13.3m

--- Deaths by Round Phase ---
 PHASE      | DEATHS | SHARE% | HS_TAKEN% | FLASHED% | TRADED% | OPENING% | AVG_DIST
 pistol     |     62 |   9.7% |     74.2% |     0.0% |   19.4% |    16.1% |    12.6m
 early      |    112 |  17.4% |     41.1% |     2.7% |   20.5% |    36.6% |    14.2m
 mid        |    211 |  32.9% |     42.2% |     5.2% |   14.2% |     9.5% |    13.7m
 late       |    162 |  25.2% |     38.9% |     3.1% |   18.5% |     1.2% |    12.7m
 post_plant |     95 |  14.8% |     42.1% |     4.2% |   11.6% |     0.0% |    12.8m
```

> **Requires Pass 12 (death events).** Demos aggregated before it shipped
> contribute no rows — backfill with `replay --dir <event>/ --force`. The
> command says so explicitly when it finds nothing.

---

### swing

Round swing and duel swing — win-probability-added metrics computed from
empirical probability tables counted over the corpus (not a fitted model).
Round swing asks *did your kills and deaths matter*; duel swing asks *did you
beat the odds of the fights you took*, xG-style. Both are zero-sum across all
players and validated as such before anything prints.

```
./go-cs-metrics swing <steamid64> [<steamid64>...] [flags]
./go-cs-metrics swing --roster navi-roster.json [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--tier <tier>` | all | Restrict the corpus (tables + attribution) to one tier — always set this; the tables are counted over whatever the filter admits |
| `--since <date>` | none | Only matches on or after this date (`YYYY-MM-DD`) |
| `--before <date>` | none | Only matches strictly before this date; with `--since`, bounds a point-in-time window |
| `--by-side` | off | CT/T split of both metrics; adds per-side duel-swing columns to `--top` |
| `--by-weapon` | off | Split by the weapon class that **resolved** each duel (the killer's — see the printed legend) |
| `--by-map` | off | Per-map attribution (tables stay corpus-wide); combine with `--by-side` for CT/T rows per map |
| `--floor-ceiling` | off | p25/p50/p75 of per-demo rates; with `--top N`, a leaderboard by round-swing floor |
| `--min-demos <n>` | `8` | Floor/ceiling: omit players with fewer qualifying demos |
| `--roster <file>` | none | Export-style roster JSON; its players are added to the query and name the team-shape section |
| `--context` | off | Per-side round context: good-gun %, pack distance, contact timing (needs the Pass 19 backfill) |
| `--top <n>` | `0` | Reference population: distribution + leaderboard + percentile rank for the queried players |
| `--show-tables` | off | Print the empirical probability tables backing the numbers, for auditing |
| `--min-rounds <n>` | `20` | Hide per-map rows below this many rounds |

**Sections** (flag-gated after the always-on overview):

1. **Swing overview** — both metrics with `±1` standard error on DUEL/DUEL
2. **Swing by Side** — the role-analysis cut; a side is *not* zero-sum on its own, so read CT against other CTs
3. **Swing by Weapon** — rifle/sniper/pistol/… slices; each class is itself zero-sum across players
4. **Team Shape** — median vs best duel swing of the queried set (the "hard carried" gap); printed for `--roster` or ≥3 ids
5. **Floor / Ceiling** — per-demo rate quantiles; a floor above zero means beating expectation even on bad days
6. **Round Context** — what the rounds *gave* the player (resources and positioning), against the population per-side mean
7. **Leaderboard** (`--top`) and **per-map** tables

> **Reading the numbers.** DUEL/DUEL carries a sampling standard error that is
> a *floor* (duels cluster within rounds and matches). Treat two players as
> tied unless their gap is at least twice the larger error bar — ranking
> teammates is usually not resolvable. Swing is zero-sum **within the filtered
> corpus**, so a personal-tier number measures rank within that pool and is
> never comparable with a pro-tier number.

---

### drop

Permanently delete the metrics database file. All stored demo data is lost; run `replay` on your archives (or `parse` on your demos) to rebuild it.

```
./go-cs-metrics drop [--force]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--force` / `-f` | `false` | Skip the confirmation prompt and delete immediately |

Without `--force`, the command prints the database path and exits safely. Add `--force` to actually delete:

```sh
./go-cs-metrics drop --force
# Deleted: /home/user/.csmetrics/metrics.db
```

> Rarely needed: new columns are added to an existing database, and `replay --force` fills them. See [Updating](#updating-old-archives-and-databases).

---

### analyze

AI-powered grounded analysis. Serialises the tool's structured metrics into compact JSON and calls the Anthropic API with a natural-language question. The model can only reference data that was provided — hallucinated statistics are minimised by design. Opt-in: requires an Anthropic API key.

```
./go-cs-metrics analyze player <steamid64> [--map <map>] [--since <date>] [--last <N>] <question>
./go-cs-metrics analyze match  <hash-prefix> <question>
```

| Flag | Default | Description |
|------|---------|-------------|
| `--model` | `claude-haiku-4-5-20251001` | Anthropic model to use |
| `--api-key` | `""` | Anthropic API key (falls back to `$ANTHROPIC_API_KEY`) |
| `--map` *(player only)* | `""` | Filter to a specific map |
| `--since` *(player only)* | `""` | Filter to matches on or after this date (`YYYY-MM-DD`) |
| `--last` *(player only)* | `0` | Only use the N most recent matches |

**Setup:** set `ANTHROPIC_API_KEY` in your environment, or pass `--api-key sk-ant-...`.

**Examples:**

```sh
export ANTHROPIC_API_KEY=sk-ant-...

# Player analysis
./go-cs-metrics analyze player 76561198XXXXXXXXX "what's my biggest weakness?"
./go-cs-metrics analyze player 76561198XXXXXXXXX --map nuke "how do I perform on nuke CT vs T?"
./go-cs-metrics analyze player 76561198XXXXXXXXX --last 5 "has my aim improved recently?"

# Match analysis
./go-cs-metrics analyze match a3f9c2 "why did we lose this match?"
```

The response is rendered as formatted markdown in the terminal (via `glamour`) and clearly labelled as AI interpretation.

**Data sent to the model (`analyze player`):**

| Section | Contents |
|---------|----------|
| `overview` | role, K/D, HS%, ADR, KAST%, kills, assists, deaths, rounds, rounds_won, win_rate |
| `opening` / `trades` | kills/deaths; trade timing median ms |
| `utility` | flash assists, effective flashes, utility damage, unused utility (not recorded at present, see [Utility](#utility)) |
| `aim` | median TTK, median TTD, one-tap%, correction°, counter-strafe% |
| `awp_deaths` | total, dry-peek %, re-peek %, isolated % |
| `clutch` | 1v1–1v5 wins/attempts/% |
| `map_side` | per-map CT/T K/D, ADR, KAST% |
| `trend` | chronological per-match stats including rounds_won |
| `fhhs` | per-weapon × distance FHHS with confidence tags |
| `fhhs_by_map` | same, grouped by map |
| `aim_by_map` | per-map TTK, TTD, correction°, CS%, one-tap% |
| `weapons` | per-weapon kills, HS%, damage, avg damage/hit |
| `buy_profile` | avg kills/damage/KAST%/win_rate by eco tier |
| `post_plant` | avg kills/damage/KAST%/win_rate in vs. outside post-plant |
| `low_confidence` | list of metrics with insufficient sample sizes |

---

### query

Find rounds that match an expression, across any number of `.csraw2.tar` files. No database is involved, and `--dir` is searched recursively.

```
./go-cs-metrics query --dir <dir> '<expression>' [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--dir` | *(required)* | Root directory of the `.csraw2.tar` files |
| `--csv` | `false` | Print every variable of each round as CSV |
| `--html <file>` | `""` | Also write a page that replays the matching rounds on the radar |
| `--limit <n>` | `200` | Most rounds to put into the page |
| `--radar-dir <dir>` | `~/git/cs/cs-demo-viewer/internal/maps/overviews` | Radar images for the page, from a checkout of [cs-demo-viewer](https://github.com/pableeee/cs-demo-viewer) |

```sh
# CT retakes with two players or fewer left
./go-cs-metrics query --dir ~/demos/converted-pro/ \
  'planted && winner == "CT" && alive_plant_ct <= 2' --html retakes.html
```

The expressions are written in [CEL](https://cel.dev). All variables and more examples: [docs/query-command.md](docs/query-command.md).

---

### sql

Run an arbitrary SQL query against the metrics database and print the results as a formatted table. Useful for ad-hoc analysis and queries that go beyond the built-in commands.

```
./go-cs-metrics sql "<query>"
```

The query is passed as a single argument (quote it in the shell if it contains spaces). Results are printed with right-aligned numeric columns and a row count footer.

**Schema overview** (also shown in `./go-cs-metrics sql --help`):

| Table | Key columns |
|-------|-------------|
| `demos` | `hash`, `map_name`, `match_date`, `match_type`, `ct_score`, `t_score`, `tier`, `is_baseline`, `event_id`, `incomplete` |
| `player_match_stats` | `demo_hash`, `steam_id` (TEXT), `name`, `kills`, `assists`, `deaths`, `total_damage`, `rounds_played`, `kast_rounds`, `role`, `median_ttk_ms`, `median_ttd_ms`, … |
| `player_round_stats` | `demo_hash`, `steam_id` (TEXT), `round_number`, `team`, `kills`, `damage`, `buy_type`, `is_post_plant`, `is_in_clutch`, `clutch_enemy_count`, … |
| `player_weapon_stats` | `demo_hash`, `steam_id` (TEXT), `weapon`, `kills`, `headshot_kills`, `damage`, `hits`, `shots_fired`, `shots_visible`, `hits_visible`, `head_hits`, `head_hits_visible` |
| `player_duel_segments` | `demo_hash`, `steam_id` (TEXT), `round_number`, `weapon_bucket`, `distance_bin`, `duel_count`, `first_hit_count`, `first_hit_hs_count`, `median_shot_delay_ms`, … |
| `flash_events` | `demo_hash`, `match_date`, `map_name`, `round_number`, `tick`, `thrower_id` (TEXT), `thrower_team`, `victim_id` (TEXT), `victim_team`, `duration_s`, `is_team_flash`, `blind_angle_deg`, `distance_m`, `victim_x/y/z`, `flash_x/y/z`, … |
| `grenade_events` | `demo_hash`, `match_date`, `map_name`, `round_number`, `throw_tick`, `end_tick`, `thrower_id` (TEXT), `thrower_team`, `grenade_type` (`smoke`/`flash`/`he`/`molotov`/`decoy`), `throw_x/y/z`, `land_x/y/z` |
| `player_death_events` | `demo_hash`, `match_date`, `map_name`, `round_number`, `tick`, `victim_id` (TEXT), `victim_team`, `killer_id` (TEXT), `killer_team`, `weapon`, `is_headshot`, `victim_x/y/z`, `killer_x/y/z`, `victim_yaw`, `distance_m`, `was_flashed`, `was_traded`, `is_opening_death`, `round_phase` (`pistol`/`early`/`mid`/`late`/`post_plant`), `killer_sight_tick`, `victim_sight_tick`, `bomb_planted` |

> **Note:** `steam_id` is stored as TEXT. Use single quotes in WHERE clauses: `WHERE steam_id = '76561198012345678'`

**Examples:**

```sh
# Recent matches with scores
./go-cs-metrics sql "SELECT map_name, match_date, ct_score, t_score FROM demos ORDER BY match_date DESC LIMIT 5"

# Your ADR per map
./go-cs-metrics sql "
  SELECT d.map_name, ROUND(AVG(CAST(p.total_damage AS REAL)/p.rounds_played),1) AS adr
  FROM player_match_stats p JOIN demos d ON d.hash = p.demo_hash
  WHERE p.steam_id = '76561198XXXXXXXXX'
  GROUP BY d.map_name ORDER BY adr DESC"

# Clutch rounds for a player
./go-cs-metrics sql "
  SELECT round_number, clutch_enemy_count, kills, damage
  FROM player_round_stats
  WHERE steam_id = '76561198XXXXXXXXX' AND is_in_clutch = 1
  ORDER BY demo_hash, round_number"
```

---

### export

Export team aggregate stats as a JSON file in the format expected by
cs2-pro-match-simulator (`simbo3`).
Queries the database for a roster of SteamID64s and computes map win rates, CT/T round
win rates, match counts, and HLTV Rating 2.0 proxy values — all derived from the parsed
demo data.

```
./go-cs-metrics export [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--team <name>` | `""` | Team name written into the output JSON (required) |
| `--players <ids>` | `""` | Comma-separated SteamID64s (takes precedence over `--roster`) |
| `--roster <file>` | `""` | JSON file `{"team":"...","players":["...",...]}` |
| `--since <days>` | `90` | Look-back window in days |
| `--before <date>` | `""` | Leave out demos on or after this date (`YYYY-MM-DD`); `--since` then counts back from it |
| `--half-life <days>` | `35` | Days after which a demo weighs half as much (`0` = all demos weigh the same) |
| `--vrs-db <file>` | `~/.csmetrics/vrs.db` | Standings from [`vrs-sync`](#vrs-sync), for ratings by strength of the opponent; left out when the file does not exist |
| `--quorum <n>` | `3` | Minimum roster players that must appear in a demo for it to be included |
| `--rating-shrink-rounds <k>` | `0` (off) | Empirical-Bayes shrinkage of player ratings toward the prior, in weighted rounds (e.g. `200` regresses thin-sample teams toward the population mean) |
| `--rating-prior <p>` | `-1` (auto) | Prior mean rating to shrink toward; auto = population mean over the window |
| `--out <file>` | `""` | Output path; defaults to stdout |

A demo is included if at least `--quorum` players from the roster appear in
`player_match_stats` for that demo within the `--since` window.

Without `--rating-shrink-rounds`, ratings are **not** sample-size-corrected — a team
with only 2–3 demos can produce inflated player ratings. Set `--rating-shrink-rounds 200`
to regress small samples toward the window's population mean.

**Rating proxy formula** (community approximation of HLTV Rating 2.0):

```
Rating ≈ 0.0073*KAST% + 0.3591*KPR − 0.5329*DPR + 0.2372*Impact + 0.0032*ADR + 0.1587
Impact  = 2.13*KPR + 0.42*APR − 0.41
```

The top 5 players by rounds played are selected. Fewer than 5 are padded with `1.00`.

**Output JSON structure:**

```json
{
  "team": "NaVi",
  "players_rating2_3m": [1.19, 1.12, 1.08, 1.03, 0.97],
  "maps": {
    "Mirage": { "map_win_pct": 0.67, "ct_round_win_pct": 0.56, "t_round_win_pct": 0.52, "matches_3m": 18 }
  },
  "generated_at": "2026-02-22T10:00:00Z",
  "window_days": 90,
  "latest_match_date": "2026-02-20",
  "demo_count": 34
}
```

`generated_at` and `window_days` record when and over what period the file was produced. `latest_match_date` is the most recent match in the qualifying sample — useful for detecting stale exports. `demo_count` is the total number of qualifying demos used.

> **Note:** demos cut before a final score (`demos.incomplete = 1`) have no known result. They are left out of `map_win_pct` and `matches_3m`, but their rounds still count towards side win rates and ratings. A map with only such demos is omitted.

> **Note:** `players_rating2_3m` and `matches_3m` use HLTV's conventional `_3m` naming regardless of `--since`. The actual window is captured in `window_days`. A warning is printed to stderr when `--since` is not 90.

**Example — inline roster:**

```sh
./go-cs-metrics export \
  --team "NaVi" \
  --players "76561198XXXXXXXXX,76561198XXXXXXXXX,76561198XXXXXXXXX,76561198XXXXXXXXX,76561198XXXXXXXXX" \
  --since 90 \
  --quorum 3 \
  --out navi.json
```

**Example — roster file:**

```sh
# navi-roster.json
# {"team": "Natus Vincere", "players": ["76561198XXXXXXXXX", ...]}

./go-cs-metrics export --roster navi-roster.json --out navi.json
```

See [Integration with simbo3](#integration-with-simbo3) for the full workflow.

---

### vrs-sync

Download Valve's regional standings (VRS) into `~/.csmetrics/vrs.db`. `export` uses them to rate players separately against strong opponents. Only snapshots that are not stored yet are fetched.

```
./go-cs-metrics vrs-sync [--year 2026] [--force] [--vrs-db <file>]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--year` | `2024,2025,2026` | Years to fetch, separated by commas |
| `--force` | `false` | Fetch the stored snapshots again |
| `--vrs-db` | `~/.csmetrics/vrs.db` | Database file |

---

### backtest-dataset

Build a dataset for `simbo3 backtest` from a list of past matches. The stats of each match come only from demos dated before it, so the result cannot leak into the prediction.

```
./go-cs-metrics backtest-dataset --spec matches.json [--out dataset.json] [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--spec` | *(required)* | JSON array of matches: `match_id`, `event_date`, `format`, `team_a_roster`, `team_b_roster` (paths of roster files), `maps`, `a_won_series` |
| `--out` | stdout | Output file |
| `--window` | `90` | Days to look back from `event_date` |
| `--quorum` | `3` | Minimum roster players per demo |
| `--half-life` | `35` | Days after which a demo weighs half as much (`0` = all demos weigh the same) |

---

### summary

Display a high-level overview of the entire database — useful for a quick health-check of what has been ingested.

```
./go-cs-metrics summary
```

No flags. Output sections:

1. **Overview** — total demos stored, date range, unique maps, unique players seen, total rounds across all demos.
2. **Maps** — per-map match count, CT wins, T wins, and CT win percentage.
3. **Most Active Players** — top 10 players by matches played, with their averaged K/D, ADR, and KAST%.
4. **Match Types** — breakdown by match type label (only shown when more than one type is present).

```
=== Database Summary ===

  Demos stored  : 42
  Date range    : 2025-08-01 → 2026-02-20
  Unique maps   : 7
  Players seen  : 34
  Total rounds  : 891

--- Maps ---

 MAP      | MATCHES | CT WINS | T WINS | CT WIN%
 Mirage  |      12 |       8 |      4 |    67%
 Inferno |       8 |       5 |      3 |    63%
 ...

--- Most Active Players ---

 NAME       | STEAM ID            | MATCHES | AVG K/D | AVG ADR | AVG KAST%
 PlayerOne  | 76561198XXXXXXXXX   |      12 |    1.35 |    82.1 |       72%
 ...
```

---

### hydrate

Write a demo file the game client plays from one match ("hydration"). The command does none of the work itself: it runs the separate program `hydrator` (`hydrator match -json`) and prints its answer. The program is found through `$CS2_HYDRATOR` (its path), else on `$PATH`.

```
./go-cs-metrics hydrate <recording.dem | archive.csraw2.tar> [--recording <recording.dem>] (--out <file> | --install | --check)
```

The first hydration of a match needs its recording: give the `.dem`, or name it with `--recording` next to the archive. Later runs work from the archive alone. The archive alone is also enough when the hydrator can borrow the start of another match of the same map that it hydrated before.

| Flag | Default | Description |
|------|---------|-------------|
| `--recording` | *(none)* | The `.dem` of the match, next to an archive |
| `--out` | *(none)* | Write the demo to this file |
| `--install` | `false` | Put the demo into the replays folder of the installed game, under a name no recording has, and print the console line that plays it |
| `--check` | `false` | Only say whether the match can be hydrated; writes no demo |
| `--force` | `false` | Do not use what an earlier run left (an existing `--out` file, a demo already in the replays folder, an earlier answer of `--check`) |
| `--verbose` | `false` | Show what the hydrator prints while it works |

**Example:**

```sh
./go-cs-metrics hydrate ~/demos/match.csraw2.tar --recording ~/demos/match.dem --install
```

```
Match:   de_mirage  2025-01-02
Build:   patch 14202, route ag2, build kit of patch 14202
Start:   the match's own
Players: not animated (they slide along their paths)
Demo:    .../game/csgo/replays/hydrated_de_mirage_20250102_0a1b2c3d.dem

In the game's console:
  playdemo replays/hydrated_de_mirage_20250102_0a1b2c3d
  (first person needs cl_demo_predict 0: a generated demo has no player input records)
```

`Start` says whose first second the demo has: the match's own, or one borrowed from another match of the same map, in which case the players wear and carry what that match's players did. `Players` says whether their bodies are animated; that depends on the game build the start was recorded with, so a borrowed start of an older build gives an animated demo of a newer match.

A match whose game build the hydrator does not support yet ends with `Error: this match cannot be hydrated: <reason>` and exit status 1.

> A generated demo is not a recording. Never pass one to `parse`, `convert` or `replay`. They refuse files named `hydrated_*` or `hydrate_*`: `parse` stops when one is given by name, and with `--dir` all three skip them and say so.

---

### compile

Join rounds of several matches, all on one map, into one new `.csraw2.tar` archive: a compilation, for example of executes by different teams. [`hydrate`](#hydrate) turns it into a demo the game plays, and `demoview` into a 2D replay page.

```
./go-cs-metrics compile --out <file.csraw2.tar> (--dir <dir> --query <expression> | <archive.csraw2.tar>:<round>...) [--follow <steamid64>]
./go-cs-metrics compile --out <file.csraw2.tar> --follow <steamid64> --deaths (--dir <dir> [--map <map>] | <archive.csraw2.tar>[:<round>]...)
```

| Flag | Default | Description |
|------|---------|-------------|
| `--out` | *(required)* | Archive to write, `*.csraw2.tar` |
| `--dir`, `--query` | *(none)* | Take the rounds that match an expression of the [`query`](docs/query-command.md) command, from every archive under the directory |
| `--map` | *(none)* | Only rounds on this map, e.g. `de_mirage`. Needed when the query finds rounds on several maps, and faster: archives of other maps are not decoded |
| `--limit` | `10` | How many rounds of a query (or of `--dir` with `--deaths`) to take, at most 30. They come from as many different matches as possible |
| `--lead` | `3` | Seconds of freeze time before each clip, at least 2. A clip that begins in the middle of a round stands still that long |
| `--after-plant` | `10` | Seconds to show after the bomb plant; `0` shows the whole round |
| `--follow` | *(none)* | SteamID64 of a player to follow through clips of that player's own matches: always the first player, named `YOU` |
| `--deaths` | `false` | Every clip is a death of the `--follow` player instead of a whole round. An archive named without a round gives every death in it, up to 30 clips in all (or `--limit`, if given); the output says how many were left out, and `--dir` needs no `--query` |
| `--before`, `--after` | `10`, `3` | Only with `--deaths`: seconds to show before and after each death |
| `--force` | `false` | Write over an existing `--out` file |

**Example:**

```sh
./go-cs-metrics compile --dir ~/demos/converted-pro --map de_mirage --out mirage-executes.csraw2.tar \
  --query 'planted && smokes_t >= 3 && flashes_t >= 2 && type_t == "full"'
./go-cs-metrics hydrate mirage-executes.csraw2.tar --install

# every death of one player in one match
./go-cs-metrics compile --out deaths.csraw2.tar --follow 76561190000000000 --deaths match.csraw2.tar
```

The command prints the tick and the time at which each clip starts, with its match and round. Rounds named one by one are shown in the order given, and one that cannot be used is an error; with a query it is named and skipped.

What to expect of a compilation:

- **The players are made up**: `T 1` to `T 5` and `CT 1` to `CT 5`, with account ids nobody has. A chat line at the start of each clip names the match and the round.
- **With `--follow`** one player is in every clip and is always the first of the ten, named `YOU`; the four on the same side are `Mate 1` to `Mate 4` and the other side `Enemy 1` to `Enemy 5`. The clips that player plays as T come first and those played as CT after them, each group in the order given, so the ten change sides once, as at the half of a match. A round without that player among the five of a side cannot be used; a query only takes rounds that have that player.
- A clip starts in the freeze time and stops `--after-plant` seconds after the plant, or at the end of the round when there is no plant. The round result shown then is the real one, also when the clip stops before it happened.
- **With `--deaths`** a clip begins in the middle of the round. First everybody stands still for `--lead` seconds where they are at that moment, with their health and items. At the start of that time the deaths before the cut show again in the kill feed, a bomb already planted is planted, and the smokes and fires that are still there appear. Then the round goes on. The round clock starts anew in every clip, and so does the clock of a bomb planted before it. Deaths after the round was decided are left out. Archives older than schema 2.6.0 lose the fires that were already burning.
- The score counts the clips each side won. With `--follow` it goes with the players when they change sides.
- A round needs five living players on each side when it begins.
- Archives older than schema 2.5.0 do not say what the players carry. They get the weapons and grenades they use in the clip.
- When some of the archives are older than schema 2.6.0 (no fire data) and others are not, the fires of all clips are left out of the archive, and the hydrator works them out.
- Hydrating one always needs a start borrowed from another match of the map: see [`hydrate`](#hydrate).

> A compilation is not a match. Its header says `match_type: compiled`; `parse` and `replay` refuse it, and `query` skips it.

---

## Updating: old archives and databases

New versions keep reading everything older versions wrote. What to run after an update:

| You want | Run | Needs the `.dem`? |
|---|---|---|
| New or corrected metrics for stored demos | `replay --dir <dir> --force` on their archives | No |
| Data that old archives do not hold (sounds, fire areas, inventories, …) | `convert --force`, then `replay --force` | Yes |
| To use a `.csdem.gz` (the format before May 2026) | `convert` on the original demo | Yes |

`info <archive>` prints the schema version of an archive. `parse` never recomputes a stored demo. The full guide, with what each version lacks and how to keep the match dates right, is [docs/upgrading-archives.md](docs/upgrading-archives.md).

---

## Integration with simbo3

`go-cs-metrics export` bridges this tool to
cs2-pro-match-simulator, which
forecasts CS2 BO3 match outcomes via Monte Carlo simulation.

**Full workflow:**

```sh
# 1. Parse demos for both teams (repeat for every match you have)
./go-cs-metrics parse /path/to/navi_vs_faze.dem

# 2. Export a simbo3-compatible JSON for each team
./go-cs-metrics export \
  --roster navi-roster.json \
  --since 90 --quorum 3 \
  --out navi.json

./go-cs-metrics export \
  --roster faze-roster.json \
  --since 90 --quorum 3 \
  --out faze.json

# 3. Run the simulator
./simbo3 run --teamA navi.json --teamB faze.json
```

**Roster file format:**

```json
{
  "team": "Natus Vincere",
  "players": [
    "76561198XXXXXXXXX",
    "76561198XXXXXXXXX",
    "76561198XXXXXXXXX",
    "76561198XXXXXXXXX",
    "76561198XXXXXXXXX"
  ]
}
```

**Diagnostic output** (goes to stderr, JSON to stdout or `--out`):

```
Querying demos for 5 players since 2025-11-23 (quorum=3)...
Found 34 qualifying demos
  Mirage        18 matches  win=0.67  CT=0.56  T=0.52
  Inferno       14 matches  win=0.71  CT=0.58  T=0.54
  s1mple              18 rounds  KPR=0.92 DPR=0.62 KAST=79%  ADR=91.3  → rating 1.19
  ...
Wrote navi.json
```

When no qualifying demos are found, a follow-up diagnostic query prints per-player demo counts with a targeted hint:

```
Querying demos for 5 players since 2025-11-23 (quorum=3)...
Per-player demo counts (last 90 days, no quorum filter):
  s1mple                3 demo(s)
  b1t                   2 demo(s)
  electronic            2 demo(s)
hint: players exist individually but no single demo has 3+ of them together; try --quorum 2
Error: no qualifying demos found in the last 90 days with quorum=3
```

**Checking export freshness:**

The output JSON includes `latest_match_date` and `demo_count` so you can quickly verify the data covers a recent period before running a simulation:

```sh
jq '{latest: .latest_match_date, demos: .demo_count, window: .window_days}' navi.json
# { "latest": "2026-02-20", "demos": 34, "window": 90 }
```

**Key caveats:**
- Rating 2.0 is a *proxy* — the official HLTV formula is proprietary. Expect ±0.05–0.10 deviation.
- The tool has no concept of team names; you must supply rosters as SteamID lists.
- Lower `--quorum` if few demos exist (but watch for noisy stats with small samples).
- Check `latest_match_date` in the JSON before simulating — a stale export will produce predictions based on outdated form.

---

## Metric Definitions

### General

| Metric | Definition |
|--------|------------|
| **K / A / D** | Kills, assists and deaths from kill events, counted as the in-game scoreboard does: a kill counts only on an opponent, an assist only when the assister is an opponent of the victim, and a death to a teammate or to yourself still counts as a death. Team kills and suicides give no kill credit in any metric. |
| **K/D Ratio** | `kills / deaths`. Infinity displayed as kill count if deaths = 0. |
| **HS%** | `headshot_kills / kills × 100`. Headshots to the body don't count. |
| **ADR** | `total_damage / rounds_played`. Damage is capped at victim's health (overkill not counted). |
| **KAST%** | Percentage of rounds where the player got a **K**ill, **A**ssist, **S**urvived, or was **T**raded (teammate killed the enemy who killed them within the trade window). |

---

### Entry Frags

The **opening kill** is the first kill on an opponent that occurs after freeze-time ends. Team kills and suicides are skipped.

| Metric | Definition |
|--------|------------|
| **Entry Kills** | Rounds where the player got the opening kill. |
| **Entry Deaths** | Rounds where the player was the victim of the opening kill. |

A player can appear in both columns (e.g., got a kill, then immediately died) only if their kill and death both came before any other kill — in practice this tracks the first kill only, so each round contributes at most one entry kill and one entry death across the whole team.

---

### Trades

A **trade** is detected within a 5-second window (configurable via `TicksPerSecond × 5`).

| Metric | Definition |
|--------|------------|
| **Trade Kills** | Rounds where the player killed an enemy who had just killed a teammate within the trade window. |
| **Trade Deaths** | Rounds where the player died and a teammate subsequently killed the player's killer within the trade window. |

**Algorithm:**
- For each kill K on an opponent in a round (sorted by tick ascending; J must also be a kill on an opponent):
  - Look backward within the window: if a prior kill J had `J.Killer == K.Victim` and `J.VictimTeam == K.KillerTeam`, then K is a trade kill.
  - Look forward within the window: if a subsequent kill J has `J.Victim == K.Killer` and `J.KillerTeam == K.VictimTeam`, then K is a trade death.

---

### Utility

| Metric | Definition |
|--------|------------|
| **Flash Assists (FA)** | Rounds where the player's flash blinded an enemy who was subsequently killed by a teammate (detected via `AssistedFlash` flag on the kill event). |
| **Utility Damage** | Total health damage dealt by HE grenades, molotovs, and incendiary grenades. |
| **Unused Utility** | Count of non-flash grenades (HE, molotov, incendiary, smoke, decoy) remaining in inventory at round end. High values indicate unexploited utility budget. **Not recorded at present:** it is 0 for every demo stored through the current parser, whether from a `.dem` or an archive. |

---

### Crosshair Placement

Measured at the moment an enemy is **first spotted** each round (server-side `m_bSpottedByMask` transition). The angular deviation between the observer's crosshair direction and the enemy's head position is computed in 3D using the Source 2 forward-vector convention.

| Metric | Definition |
|--------|------------|
| **XHAIR_MED** | Median total angular deviation (degrees) across all first-sight encounters in the match. Lower = better pre-aim. |
| **% under 5°** | Percentage of encounters where the deviation was under 5°. |
| **Pitch / Yaw split** | Median deviations separated into vertical (pitch) and horizontal (yaw) components, useful for diagnosing whether placement errors are height-related or angle-related. |

All five render in the **Crosshair Placement** table (`show`, `parse`) and its cross-match twin **Crosshair Placement (Aggregate)** (`player`), with `N` giving the encounter count behind the medians — under ~20 the numbers are noisy. The combined median also appears as `XHAIR_MED` in the Performance Overview. In the aggregate view the angle stats are encounter-weighted averages of per-match medians, so a 3-encounter match doesn't count as much as a 60-encounter one.

> **Note:** The crosshair placement formula uses server-side visibility flags and manually computed eye heights due to a Source 2 limitation where `PositionEyes()` panics. Values should be treated as directional proxies, not absolute ground truth, until validated against a known demo.

---

### Scan Volatility ("panic swiping")

Where crosshair placement measures readiness at the moment of contact, scan volatility measures crosshair discipline during the rest of the round — the out-of-combat time when the player is moving and holding. Computed from 16 Hz view samples, excluding any sample where an enemy is visible and ±2 s around the player's own kills, deaths, damage, shots, and grenade throws.

| Metric | Definition |
|--------|------------|
| **DWELL%** | Percentage of out-of-combat time with yaw speed < 25 °/s (crosshair settled on an angle). Low dwell = the crosshair never settles — the "panic swiping" signature. |
| **REV/MIN** | Yaw direction reversals per minute, counting only flips where both swings exceed 60 °/s. Deliberate angle-clearing (snap → hold → snap) produces few reversals; frantic back-and-forth scanning produces many. |
| **YAW°/S** | Mean absolute yaw speed over out-of-combat time. Read alongside DWELL%: low dwell with *low* yaw speed is slow drifting, low dwell with *high* yaw speed is genuine panic swiping. |

Shown as `DWELL%`, `REV/MIN`, and `YAW°/S` in the Aim Timing & Movement tables (`show`, `player`) and per round in the `rounds` drill-down (rounds with < 5 s of qualifying time show `—`). Per-round raw values live in `player_round_stats` (`scan_ooc_seconds`, `scan_dwell_pct`, `scan_reversals`, `scan_avg_yaw_deg_per_sec`) for SQL analysis, e.g. comparing clutch vs. non-clutch rounds. Compare spike rounds against your own baseline rather than absolute thresholds.

> **Note:** Values require view samples, which the `.csraw2.tar` pipeline always carries. Demos ingested before this metric shipped show 0 / `—`; re-run `replay --dir <event>/ --force` to backfill.

---

### Round Context (resources & positioning)

Where the swing metrics measure what a player *did*, round context measures what the round *gave* them — the denominator their output should be read against. Computed per round in Pass 19 from the 16 Hz samples (weapon in hand, position) and the kill/damage logs (timing).

| Metric | Definition |
|--------|------------|
| **GOOD_GUN%** | Share of alive in-round samples with a rifle or sniper in hand. Stars get fed the good guns; IGLs and supports hold SMGs and pistols. |
| **PACK_DIST** | Average distance (m) to the *nearest* alive teammate. High on T side = lurker; low = pack player. Sole-survivor time is excluded — "infinitely far from the pack" would poison the mean. |
| **FIRST_CONTACT** | Average seconds after freeze end of the player's first combat involvement (kill, death, damage dealt or received). Early = space taker / opening AWPer; late = anchor. |
| **DEATH** | Average seconds after freeze end of death, over the rounds the player died. |

Shown per side by `swing --context`, against the population per-side mean. Per-round raw values live in `player_round_stats` (`gun_samples`, `gun_samples_rifle`, `gun_samples_sniper`, `pack_dist_avg_m`, `first_contact_sec`, `death_sec`); the counts aggregate, the `-1` sentinels mean "unmeasured / did not happen" and must be filtered before averaging.

> **Note:** Requires Pass 19. Demos aggregated before it shipped have `gun_samples = 0` and sentinel values — the loaders exclude them automatically; backfill with `replay --dir <event>/ --force`.

---

### Duel Engine

Tracks the lifecycle of every kill: from the moment the killer first spotted the victim (`m_bSpottedByMask`) to the kill tick.

| Metric | Definition |
|--------|------------|
| **Duel Wins (W)** | Kills where the killer had prior sight of the victim before the kill tick. |
| **Duel Losses (L)** | Deaths (all deaths count as losses, regardless of whether the victim had sight of the killer). |
| **Median Exposure Win (ms)** | Median time between first sight and kill, across all duel wins. Shorter = faster reaction / better pre-aim. |
| **Median Exposure Loss (ms)** | Median time between the victim's first sight of the killer and the kill tick. 0 ms = victim never spotted the killer (peeked from behind / off-angle). |
| **Median Hits-to-Kill** | Median number of bullet hits required to complete a kill. Lower = better damage output per duel. |
| **First-Bullet HS Rate** | Percentage of duel wins where the first bullet hit was to the head. Measures crosshair placement at the moment of engagement. |
| **Pre-Shot Correction** | Angle (degrees) between the killer's view direction at first-sight and at the moment the first shot was fired. Measures how much the player had to adjust aim after seeing the enemy. |
| **% Correction < 2°** | Percentage of duels where the pre-shot correction was under 2°. Higher = already on-target when spotting. |

---

### AWP Death Classifier

Every death-by-AWP is automatically classified across three non-exclusive categories:

| Category | Definition |
|----------|------------|
| **Dry Peek (DRY%)** | No flash was thrown at the victim in the 3 seconds before the kill. The player peeked an AWP without cover. |
| **Re-Peek (REPEEK%)** | The victim had already gotten a kill earlier in that round before dying to the AWP. Indicates fighting over an angle the player already won once. |
| **Isolated (ISOLATED%)** | No alive teammates were within 512 units of the victim at kill time. The player was playing alone with no support. |

High DRY% → practice using flashes before peeking AWP angles.
High ISOLATED% → positioning/rotation issue; dying without support.
High REPEEK% → discipline issue; should reset after getting first kill.

---

### Flash Quality

| Metric | Definition |
|--------|------------|
| **Effective Flashes** | Enemy flashes where a blinded enemy was killed by the flasher's teammate within 1.5 seconds. Measures utility that directly converted to a kill. |

---

### Weapon Breakdown

Per player, per weapon (accessed via `show --player`):

| Column | Definition |
|--------|------------|
| K | Kills with this weapon |
| HS% | Headshot kill percentage |
| A | Assists |
| D | Deaths to this weapon |
| DAMAGE | Total health damage dealt |
| HITS | Total times a bullet connected |
| DMG/HIT | Average health damage per hit |

---

## Database

Default location: `~/.csmetrics/metrics.db` (SQLite, WAL mode, foreign keys on).

### Schema overview

**`demos`**

| Column | Type | Description |
|--------|------|-------------|
| `hash` | TEXT PK | SHA-256 of the raw `.dem` file |
| `map_name` | TEXT | Normalized title-case name, e.g. `Mirage` (stored without `de_` prefix) |
| `match_date` | TEXT | ISO 8601 date (demo file mtime — set by CS2 at match end) |
| `match_type` | TEXT | e.g. `Competitive`, `FACEIT`, `Scrim` |
| `tickrate` | REAL | Demo tickrate (64 or 128) |
| `ct_score` | INTEGER | Rounds won by CT |
| `t_score` | INTEGER | Rounds won by T |
| `tier` | TEXT | Skill tier label (e.g. `faceit-5`); auto-populated from `event.json` sidecar if present |
| `is_baseline` | INTEGER | 1 if reference corpus, 0 if personal match |
| `incomplete` | INTEGER | 1 if the demo was cut before the match reached a final score; `export` leaves these demos out of `map_win_pct` and `matches_3m` |
| `event_id` | TEXT | Event identifier from `event.json` sidecar (e.g. `iem_cologne_2025`); empty if unknown |

**`player_match_stats`** — one row per player per demo, with all aggregated metrics (36 columns). Unique on `(demo_hash, steam_id)`.

**`player_round_stats`** — one row per player per round per demo, for drill-down. Unique on `(demo_hash, steam_id, round_number)`.

**`player_weapon_stats`** — one row per player per weapon per demo. Unique on `(demo_hash, steam_id, weapon)`.
`shots_fired` counts weapon-fire events, so it is 0 for grenade damage rows and for weapons the player only died to.
`shots_visible` / `hits_visible` / `head_hits_visible` are the subset taken with an enemy in the player's spotted mask;
the complement is blind fire — smoke spam, prefire, wallbangs, suppression. `head_hits` counts head-hitbox hits whether
or not they were lethal, unlike `headshot_kills`.

Schema migrations run automatically at startup via `ALTER TABLE ... ADD COLUMN` statements (errors on duplicate columns are silently ignored). Performance indexes on commonly queried columns (`match_date`, `steam_id`, `demo_hash`) are created via `CREATE INDEX IF NOT EXISTS` in the base schema — safe to apply against existing databases.

---

## Architecture

Two ingestion paths feed the same pipeline:

```
.dem file                                  .csraw2.tar file
    │                                          │
    ▼                                          ▼
┌──────────────────────────────┐   ┌─────────────────────────────┐
│  parserv2 (internal/         │   │  csraw (the csraw module)   │
│  parserv2)                   │   │  Read → *csraw.Match        │
│  demoinfocs-golang v5        │   │                             │
│  → *csraw.Match              │   │  RAM: a few hundred MB      │
│  RAM: up to 29 GB/demo       │   │  workers: many              │
│  workers: 1 (forced)         │   │                             │
└──────────────┬───────────────┘   └────────────┬────────────────┘
               │                                │
               └──────────────┬─────────────────┘
                              │  *csraw.Match
                              ▼
               ┌──────────────────────────────┐
               │  csraw2bridge                │  Match → *model.RawMatch
               │  (internal/csraw2bridge)     │  (adapter for the existing
               │                              │  aggregator)
               └──────────────┬───────────────┘
                              │  *RawMatch
                              ▼
               ┌──────────────────────────────┐
               │  aggregator (internal/       │  19-pass aggregation:
               │  aggregator)                 │  trade annotation + timing,
               │                              │  opening kills, round W/L,
               │                              │  KAST, crosshair, duel engine,
               │                              │  AWP classifier, flash quality,
               │                              │  role, TTK/TTD, counter-strafe,
               │                              │  death events, flash events,
               │                              │  save & assist annotation,
               │                              │  HLTV-style flash assists,
               │                              │  liveness (time-alive + sole-survivor),
               │                              │  scan volatility (dwell% + reversals),
               │                              │  shot accounting (accuracy, aimed/blind)
               └──────────────┬───────────────┘
                              │  PlayerMatchStats
                              │  PlayerRoundStats
                              │  PlayerWeaponStats
                              ▼
               ┌──────────────────────────────┐
               │  storage (internal/storage)  │  SQLite via modernc/sqlite
               │  schema.sql embedded         │  INSERT OR REPLACE idempotency
               │  WAL + foreign keys          │  automatic migrations
               └──────────────┬───────────────┘
                              │
                              ▼
               ┌──────────────────────────────────────┐
               │  report (internal/report)             │  terminal tables via
               │  cmd/{parse,show,list,player,rounds,  │  tablewriter, focus
               │      trend,sql,analyze,replay}        │  highlighting
               └──────────────────────────────────────┘
```

**`.csraw2.tar` performance characteristics:**

| | `.dem` via `parse` | `.csraw2.tar` via `replay` |
|---|---|---|
| Workers | 1 (forced) | many |
| RAM peak | up to 29 GB/demo | a few hundred MB/worker |
| Per-demo cost | full demoinfocs walk | parquet decode + aggregator pass |

**Package layout:**

```
.
├── main.go
├── cmd/
│   ├── root.go      # cobra root, --db flag
│   ├── parse.go     # parse command (accepts .dem and .csraw2.tar)
│   ├── convert.go   # convert command (.dem → .csraw2.tar via parserv2)
│   ├── replay.go    # replay command (.csraw2.tar → DB, no demoinfocs)
│   ├── compile.go   # compile command (rounds of several matches → one .csraw2.tar)
│   ├── info.go      # info command (file metadata + DB status; both formats)
│   ├── list.go      # list command
│   ├── show.go      # show command
│   ├── player.go    # player command (cross-match aggregate report, --map/--since/--last)
│   ├── rounds.go    # rounds command (per-round drill-down)
│   ├── trend.go     # trend command (chronological per-match trend)
│   ├── deaths.go    # deaths command (death drill-down)
│   ├── swing.go     # swing command (round swing and duel swing)
│   ├── query.go     # query command (find rounds in archives, 2D replay page)
│   ├── sql.go       # sql command (raw SQL query)
│   ├── summary.go   # summary command (database overview)
│   ├── export.go    # export command (team stats for simbo3)
│   ├── vrs_sync.go  # vrs-sync command (Valve standings)
│   ├── backtest_dataset.go # backtest-dataset command (past matches for simbo3)
│   ├── hydrate.go   # hydrate command (runs the separate hydrator program)
│   ├── drop.go      # drop command (delete the database)
│   ├── analyze.go   # analyze command (AI-powered grounded analysis)
│   ├── csraw2-compare/ # standalone .dem-vs-csraw2 validation tool
│   └── csraw2-probe/   # standalone size/timing probe for one .dem → .csraw2.tar
├── internal/
│   ├── model/         # RawMatch, PlayerMatchStats, etc.
│   ├── parserv2/      # .dem → csraw.Match (Source 2 demoinfocs walker)
│   ├── csraw2bridge/  # csraw.Match → model.RawMatch adapter for the aggregator
│   ├── parser/        # legacy .dem → RawMatch (used by csraw2-compare only)
│   ├── aggregator/    # multi-pass metric aggregation
│   ├── storage/       # SQLite schema + queries
│   ├── roundquery/    # CEL-based round filter + viewer record builder over csraw.Match
│   ├── compile/       # joins rounds of several csraw.Match values into one
│   └── report/        # terminal table rendering
└── Makefile
```

---

## Development

```sh
# Build
make build

# Run all tests
make test

# Verbose tests
make test-v

# Test coverage report (opens browser)
make test-cover

# Vet
make vet

# Tidy module graph
make tidy

# Remove binary and coverage output
make clean

# All checks + build
make all
```

---

## Testing

Unit tests live alongside their packages:

- `internal/aggregator/aggregator_test.go` — trade logic, KAST, opening kill detection
- `internal/aggregator/aggregator_teamkill_test.go` — team kills, suicides and assists on them
- `internal/storage/storage_test.go` — round-trip insert/query, map name normalization

Run a single test:
```sh
go test ./internal/aggregator/... -run TestTradeKill -v
```

**Validation approach:**

- **Golden demos**: parse a known match (e.g. a match with a published scoreboard) and assert that total kills, ADR, and score match the external source.
- **Trade invariants**: every trade kill must have a corresponding prior kill within the window by the same victim; every trade death must have a subsequent kill of the killer within the window.
- **KAST bounds**: KAST% must be in [0, 100] and must be ≥ survival rate.

---

## Known Limitations & Roadmap

### Current limitations

- **Match date**: Uses the demo file's modification time (`os.Stat` mtime), which reflects when CS2 wrote the demo to disk (end of match).
- **Crosshair placement**: Uses server-side `m_bSpottedByMask` as a proxy for first-sight. This may fire slightly before the player's client renders the enemy. Values should be treated as directional, not absolute.
- **Schema changes**: New columns are added automatically at startup via `ALTER TABLE ... ADD COLUMN ... DEFAULT 0/''`. Existing demos default to `0` for new integer columns (e.g. `rounds_won`, `won_round`) — run `replay --force` on their archives to get accurate values for newly added metrics. A full DB rebuild is only required if a column type or table structure changes.
- **Automated demo download**: Both FACEIT and Valve MM automated download are non-functional due to platform authentication changes.

### Planned

- ~~**CT/T side split table**~~ — done (per-side breakdown in `show`/`parse`).
- ~~**Role detection**~~ — done (AWPer/Entry/Support/Rifler heuristic, shown in player table).
- ~~**Buy type**~~ — done (eco/half/force/full per round from equipment value).
- ~~**Drill-down**~~ — done (`rounds` command shows per-round detail with buy type and flags).
- ~~**TTK/TTD**~~ — done (median ms from first hit to kill/death).
- ~~**Counter-strafe %**~~ — done. Shots fired at horizontal speed ≤ 34 u/s (≈ stopped/counter-strafed); shown as `CS%` in aim timing tables and `AVG_CS%` in the `player` command.
- ~~**Weapon accuracy**~~ — done (Pass 18). Per-weapon `shots_fired` with the aimed/blind split, so accuracy is comparable
  across skill tiers; `SHOTS`/`ACC%`/`ACC_VIS%` in `show`, full table in `player`.
- ~~**Scan volatility**~~ — done (Pass 17). Out-of-combat crosshair dwell% and yaw-reversal rate ("panic swiping" detector); `DWELL%`/`REV/MIN` in aim timing tables, per-round in `rounds`.
- ~~**Trend view**~~ — done (`trend` command, chronological KPR/ADR/KAST% and TTK/TTD tables per match).
- ~~**Round context**~~ — done (`POST_PLT` and `CLUTCH_1vN` flags in `rounds` drill-down).
- ~~**Player filters**~~ — done (`--map`, `--since`, `--last` on the `player` command).
- ~~**Raw SQL access**~~ — done (`sql` command for ad-hoc queries against the SQLite DB).
- ~~**Bulk demo parsing**~~ — done (`parse --dir` and multi-file args with compact bulk output).
- ~~**Round W/L tracking**~~ — done (`won_round` per round, aggregated as win rate; buy-profile and post-plant win rates in `analyze`).
- ~~**Trade timing**~~ — done (median ms between trade kill and the traded kill, and between trade death and teammate's retaliatory kill; surfaced in `analyze` context).
- ~~**AI-powered analysis**~~ — done (`analyze player` / `analyze match` via Anthropic API with grounded context; terminal markdown rendering via `glamour`).
- ~~**`.csraw2.tar` intermediate format**~~ — done (`convert` + `replay` commands; tar + zstd-parquet streams; `parse`, `info`, and `query --dir` consume the v2 archive; v1 `.csdem.gz` removed in Slice 6).
- **Percentile comparison**: given a tier corpus, automatically show where your stats land (p25 / p50 / p75).
- **Local web UI**: lightweight browser-based dashboard for non-terminal users.
