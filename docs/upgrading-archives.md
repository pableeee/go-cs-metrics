# Upgrading old demos, archives and databases

What to do with files and data made by an earlier version of the tools. In short:

| You have | Do this | Needs the `.dem`? |
|---|---|---|
| Any `.csraw2.tar` and a newer `go-cs-metrics` | Nothing: every `.csraw2.tar` ever written still loads | No |
| A database whose demos lack a new or corrected metric | [`replay --force`](#1-refresh-the-database-replay---force) | No |
| A `.csraw2.tar` that lacks data a newer converter records | [`convert --force`](#2-convert-again-convert---force), then `replay --force` | **Yes** |
| A `.csdem.gz` (the format before May 2026) | [Convert the original `.dem`](#3-csdemgz-files) | **Yes** |
| A `.csraw2.tar` whose `.dem` is gone | [Keep it](#4-the-dem-is-gone): statistics and replays work, the missing data stays missing | |

`replay` and `convert` answer two different questions. `replay` computes the metrics
again from what the archive holds. Only `convert` can add something to an archive, and it
reads the `.dem`. Nothing upgrades an archive in place.

## Which version is an archive?

`info` prints it (`Format: csraw2.tar (schema 2.9.0)`):

```sh
go-cs-metrics info match.csraw2.tar
```

For a whole tree, count the archives of each schema version (needs `jq`):

```sh
find ~/demos -name '*.csraw2.tar' | while read -r f; do
  tar -xOf "$f" header.json | jq -r .csraw_schema_version
done | sort | uniq -c
```

## What older archives lack

Each row is cumulative: an archive of schema 2.4.0 lacks everything listed below it.

| Schema | Since | What changed | With an older archive |
|---|---|---|---|
| 2.5.0 | 2026-12-19 | Place names, inventory snapshots, the exact state of killer and victim, bomb carrier, ranks | Grenades unused at death are unknown. A replay viewer has to work out the bomb carrier and the grenades in hand, and misses items dropped by hand |
| 2.6.0 | 2026-12-21 | Burned area of each fire, grenade that caused each damage, players in smoke or fire | No fire areas; the in-smoke and in-fire flags are always false |
| 2.7.0 | 2026-12-22 | Weapon id 0 reserved for "unknown" | Damage of unknown origin counts for the first weapon seen in the match |
| 2.8.0 | 2026-12-31 | Health before and after each hit | Both values are too high. Their difference, which every metric uses, is right |
| 2.9.0 | 2027-01-02 | Sounds of the recording | No sounds |

Apart from the weapon attribution of 2.7.0, no metric in the database depends on these.
Converting again only for the statistics is not worth it. The format itself is specified in
[`csraw`](https://github.com/pableeee/csraw/blob/main/docs/csraw-v2-spec.md).

Two corrections to the converter did not change the schema version, so go by the date the
archive was made:

| Converted before | Problem | Fix |
|---|---|---|
| 2026-08-21 | In time zones west of UTC, `match_date` can be one day early | Convert again, or [correct the dates](#dates-one-day-early) |
| 2026-12-25 | In demos recorded with fewer frames than ticks, player speed is too high, so counter-strafe % is too low | Convert again. Other demos are not affected |

## 1. Refresh the database: `replay --force`

Use it after an update that adds or corrects a metric. New columns are created when the
database is opened, but the rows of old demos keep the default value (0 or empty) until the
demos are aggregated again.

```sh
cp ~/.csmetrics/metrics.db ~/.csmetrics/metrics.db.bak       # with no other command running

for dir in ~/demos/converted-pro/*/; do
  go-cs-metrics replay --dir "$dir" --force --workers 8
done
```

- Without `--force`, `replay` skips every demo that is already stored. `parse` always does:
  it has no `--force`.
- `--dir` is not recursive. Give it one event directory at a time.
- **`replay --force` replaces the demo's row.** The date comes from the archive. The tier
  comes from `--tier`, else from the `event.json` of the directory, else from the archive.
  `event_id` comes from `event.json` alone: keep a copy of that file next to the archives,
  or the column becomes empty and `export` counts the demo as a regional event.
- The match type goes back to the archive's (`competitive`) and the baseline mark is
  removed. If you set them with `parse --type` or `parse --baseline`, run that same `parse`
  again on the archives afterwards, with the same `--tier`. It skips the work and writes
  only type, tier, event and baseline.

A demo that was stored with `parse match.dem` and has no archive cannot be replayed. Convert
it first. The demo's hash is the same either way, so it replaces the old row.

`drop --force` followed by `replay` of every directory gives the same result from an empty
database. It is only needed when the type of a column changes. It also removes the demos
that have no archive, so check that you have them all first.

## 2. Convert again: `convert --force`

Use it when you want data that older archives lack, and you still have the `.dem`.

```sh
GOMEMLIMIT=4294967296 go-cs-metrics convert \
  --dir ~/demos/pro/iem_cologne_2025/ \
  --out-dir ~/demos/converted-pro/iem_cologne_2025/ \
  --tier pro --force --workers 1

go-cs-metrics replay --dir ~/demos/converted-pro/iem_cologne_2025/ --force
```

**Check the date of the `.dem` first.** The converter takes `match_date` from the file's
modification time, and copying, unpacking or downloading a demo again changes it. The old
archive remembers the right one, so copy it back before converting:

```sh
old=~/demos/converted-pro/iem_cologne_2025/match.csraw2.tar
touch -d "$(tar -xOf "$old" header.json | jq -r .source_dem_mtime)" match.dem
```

- Without `--force`, `convert` skips a demo whose archive exists, whatever its version.
- The new archive replaces the old one only when it is complete. A demo that fails leaves
  the old archive as it was.
- Read the summary before deleting any `.dem`: `convert` ends with an error only when
  nothing at all was converted.
- `--no-sounds` leaves the sounds out, which makes the archive about a tenth smaller. No metric
  uses them.
- A demo that failed to convert with an old version may work now: since 2026-08-21,
  demos cut after at least 13 finished rounds are accepted.

## 3. `.csdem.gz` files

This was the first intermediate format. `convert` has not written it since May 2026, and no
command of go-cs-metrics reads it. It cannot be turned into a `.csraw2.tar`, because it does
not hold what the newer format needs: convert the original `.dem` as in step 2, without
`--force` if there is no archive yet.

If the `.dem` is gone, [`demoview`](https://github.com/pableeee/cs-demo-viewer) still makes
replays from the `.csdem.gz`. Rows already in the database stay there, but cannot be
refreshed.

## 4. The `.dem` is gone

Keep the archive. `replay`, `parse`, `query`, `info` and `demoview` read every schema
version, and a value that an old archive does not have reads as "not recorded". For pro
matches, the demo may still be available for download. If you get it again, restore its date
as in step 2.

### Dates one day early

This only concerns archives converted before 2026-08-21 on a machine west of UTC. The
archive also holds the full timestamp, which is right, so the database can be corrected
without the `.dem` (needs `jq` and `sqlite3`):

```sh
find ~/demos -name '*.csraw2.tar' | while read -r f; do
  tar -xOf "$f" header.json | jq -r '
    (.demo_hash | ltrimstr("sha256:")) as $h | .source_dem_mtime[0:10] as $d |
    "demos", "player_death_events", "flash_events", "grenade_events" |
    "UPDATE \(.) SET match_date = \u0027\($d)\u0027 WHERE \(if . == "demos" then "hash" else "demo_hash" end) = \u0027\($h)\u0027;"'
done | sqlite3 ~/.csmetrics/metrics.db
```

The archive keeps its old date, so run this again after each `replay --force`.

## Other tools

- **Replay pages** made by `demoview` are finished files and do not change. Make them again
  from the archive to get new features of the viewer: `demoview match.csraw2.tar`.
- **Programs that read archives** should use the `csraw` module. It reads all versions of
  the format; see "Older archives" in its README.
