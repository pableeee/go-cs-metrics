# Spec: CSRaw v2 Intermediate Format

> **Status: shipped.** The CLI is cut over to `.csraw2.tar`. `convert`,
> `parse`, `replay`, `info`, and `query --dir` all read/write the v2
> archive; the v1 `.csdem.gz` reader/writer/converter has been removed.
>
> v2 was a clean break: there is no migration path from v1 (`.csdem.gz`).
> Any existing `.csdem.gz` files must be regenerated from the original
> `.dem` via `convert`.

---

## Motivation

The original lossy intermediate format captured only the events and fields the
aggregator needed at conversion time. New metrics that need any unrecorded
field — visibility mask, full velocity vector, freeze-time positioning, ammo
state — could not be added retroactively without re-parsing from `.dem`.
Concretely, the gaps that drove v2:

- No player state sampled during freeze-time → no buy-time positioning, no
  fake-buy detection.
- 4 Hz post-freeze-end frame sampling, viewer-only → too sparse for any
  tick-precise gameplay metric.
- View angles captured only at `kill`, `weapon_fire`, `first_sight` → no
  flick / peek / off-angle dynamics.
- No velocity vector outside `weapon_fire` → no extension of counter-strafe.
- No spotted-by mask → no engine-truth visibility metrics.
- No per-tick ammo / scope / reload state → no weapon-handling metrics.

v2 is designed to be **bulletproof for any plausible future gameplay metric**
while keeping total archive size in the low-GB range.

---

## Goals

| Goal | Priority |
|---|---|
| Capture every gameplay-relevant field present in the `.dem`, at tick resolution sufficient for any plausible future metric | primary |
| Forward-compatible schema: adding a new column does not require re-converting old files | primary |
| Re-aggregation from v2 must remain "minutes for the full archive" (v1 baseline: ~80 s for 1,100 demos) | primary |
| Total archive size for 1,000 pro demos ≤ 3 GB | primary |
| Lossless round-trip for every metric currently produced by the aggregator | primary |
| Zero dependency on demoinfocs at re-aggregation time | constraint |
| Pure-Go writer + reader (no CGo) | constraint |
| Discardable original `.dem` once v2 conversion is verified | outcome |

## Non-goals

- Bit-exact reconstruction of the `.dem` byte stream.
- Replay rendering (animation poses, particle state, sounds, voice).
- Anti-cheat / replay-protection invariants.
- Network-layer replay (server messages, command queue).

---

## Format

### Serialisation

**Per-match directory of streams**, packaged as a single uncompressed `.tar` for
filesystem ergonomics:

```
the-mongolz-vs-natus-vincere-m1-inferno.csraw2.tar
├── header.json                  # match metadata + sampling config + schema version
├── kills.parquet                # one row per kill
├── damages.parquet              # one row per player_hurt
├── weapon_fires.parquet         # one row per shot fired
├── flashes.parquet              # one row per effective flash
├── first_sights.parquet         # one row per crosshair-placement event
├── grenade_throws.parquet       # one row per projectile thrown
├── grenade_detonations.parquet  # one row per smoke-pop / HE / flash / molotov ignite
├── bomb_actions.parquet         # plant_begin / plant_complete / defuse_* / explode
├── item_pickups.parquet         # weapon / kit / armor / grenade pickups
├── item_drops.parquet           # item drops (death drops + manual drops)
├── equip_changes.parquet        # active-weapon switches
├── chat_commands.parquet        # chat / radio commands
├── player_samples.parquet       # tick-sampled player state
├── projectile_samples.parquet   # in-flight grenades + bomb state
├── inventory.parquet            # per-player inventory snapshots (schema 2.5.0; absent in older archives)
├── infernos.parquet             # one row per molotov/incendiary fire (schema 2.6.0; absent in older archives)
└── inferno_fires.parquet        # one row per flame of each fire (schema 2.6.0; absent in older archives)
```

One file per event type instead of a single tagged-union table — keeps each
schema dense and narrow, makes ad-hoc DuckDB queries (`SELECT * FROM
'kills.parquet'`) natural, and means tools like go-cs-metrics never touch
streams they don't need (e.g. the converter doesn't have to read
`chat_commands.parquet` to compute kills).

Why `.tar` and not gzip? Parquet files are already zstd-compressed internally;
re-gzipping the tar gains <2% and breaks random access into individual streams.

Files written atomically: stage to `*.csraw2.tar.tmp`, fsync, rename.

### Compression

- **Parquet streams:** zstd level 9, dictionary encoding on string columns, RLE on bools/enums.
- **JSON header:** uncompressed; <10 KB per match.

### File naming

Same directory as `.dem` (or `.csdem.gz`), same base name, `.csraw2.tar` extension.

```
~/demos/pro/iem_cologne_2025/navi-vs-faze-m3-nuke.dem
~/demos/pro/iem_cologne_2025/navi-vs-faze-m3-nuke.csdem.gz   # v1, deprecated
~/demos/pro/iem_cologne_2025/navi-vs-faze-m3-nuke.csraw2.tar # v2
```

---

## Schema version

```json
{
  "csraw_version": 2,
  "csraw_schema_version": "2.7.0",
  "cs2_protocol_version": 13992,
  "writer": "go-cs-metrics/converter v0.1.0",
  "writer_demoinfocs_version": "v4.x.y"
}
```

Schema follows semver:

- **Patch** (`2.0.x`): documentation only, no on-disk change.
- **Minor** (`2.x.0`): new column added, nullable. **Old readers must work unchanged** (Parquet ignores unknown columns; new readers tolerate column absence).

  In practice (parquet-go `GenericReader`): a column present in the file but
  not in the reader's struct is ignored, and a struct field absent from the
  file decodes as its Go zero value. A whole new stream is simply missing
  from older tars, and `readStream` returns nil for it. New columns must
  therefore be designed so that **0 means "unknown / not recorded"**; check
  `csraw_schema_version` when a 0 could also be a real value. Both directions
  are covered by `internal/csraw2/compat_test.go`.
- **Major** (`x.0.0`): breaking change (column removed, type change, semantics change). Requires re-conversion. Avoided unless absolutely necessary.

---

## Stream 1: `header.json`

Match-level metadata. Small; fully read into memory at aggregator start.

```json
{
  "csraw_version": 2,
  "csraw_schema_version": "2.2.0",
  "cs2_protocol_version": 13992,

  "demo_hash": "sha256:…",          // full SHA-256 of original .dem
  "quick_hash": "sha256:…",         // first 64 KB SHA-256 (matches v1 quick-hash)
  "source_dem_size_bytes": 487123456,
  "source_dem_mtime": "2025-07-29T19:14:00Z",
  "truncated": true,                // omitted when false: the demo ended without a stop marker
                                    // after at least 13 finished rounds; later rounds may be missing

  "tier": "pro",                    // "pro" | "faceit-5" | …
  "match_type": "competitive",
  "map": "de_nuke",
  "tickrate": 64,
  "match_date": "2025-07-29",       // from .dem mtime

  "sampling": {
    "baseline_hz": 16,              // player_samples baseline
    "event_window_hz": 64,          // dense sampling around events
    "event_window_radius_ticks": 32,// half-window in ticks (0.5 s @ 64 Hz)
    "freeze_time_sampled": true,    // v1 was false
    "projectile_hz": 32
  },

  "players": [
    {
      "slot": 0,                    // 0..9; matches player_samples.player_idx
      "steam_id": "76561198…",
      "name": "s1mple",
      "starting_team": "T",         // "T" | "CT"
      "is_bot": false,
      // schema 2.5.0, all omitempty (absent on pro GOTV demos / old archives):
      "rank": 14,                   // last non-zero m_iCompetitiveRanking
      "rank_type": 12,              // 11 = Premier rating, 12 = Competitive map skill group
      "competitive_wins": 120,
      "rank_updated": true,         // an end-of-match RankUpdate was seen
      "rank_old": 14, "rank_new": 15
    }
  ],

  "rounds": [
    {
      "n": 1,
      "start_tick": 1234,
      "freeze_end_tick": 1488,
      "first_kill_tick": 1612,
      "bomb_plant_tick": 0,         // 0 if no plant
      "end_tick": 4321,
      "winner": "CT",               // "T" | "CT" | "DRAW"
      "win_reason": "ct_win_elimination", // engine reason string
      "ct_score_after": 1,
      "t_score_after": 0,
      "phase": "regulation",        // "regulation" | "ot1" | "ot2" | …
      "players_at_end": [0,1,2,3,4,5,6,7,8,9] // slot list — Participants().Playing() at RoundEnd (schema 2.2.0)
    }
  ],

  "weapon_table": {                 // numeric ids used in events + samples. Id 0 is reserved for
    "1":  "knife",                  // "unknown" and is never a key from schema 2.7.0; before that
    "2":  "glock",                  // the first weapon seen also got id 0, so 0 was ambiguous.
    "3":  "usp_silencer",
    "…":  "…"
  },

  "place_table": {                  // schema 2.5.0: place_id → Valve place name
    "1": "TSpawn",                  // (pawn m_szLastPlaceName). Id 0 is reserved
    "2": "BombsiteA",               // for "unknown" and never appears as a key.
    "…": "…"                        // Absent on pre-2.5.0 archives.
  }
}
```

`place_table` names are the engine's nav-area place names: the last named
area the player stood in. They are coarse (e.g. a whole bombsite is one
place) and can lag slightly at area borders.

---

## Event streams

Each event type is a separate parquet file inside the archive (see file
layout above). Every row has at minimum a `tick` (int32) and `round` (int16);
type-specific columns follow. All position columns are int16 in Hammer units;
view angles int16 quantised to 1/100°; velocities int16 in u/s.

### `kills.parquet`

| Column | Type | Notes |
|---|---|---|
| `killer_slot` | uint8 | -1 if world/suicide |
| `victim_slot` | uint8 | |
| `assister_slot` | int8 | -1 if none |
| `weapon_id` | uint8 | Index into `header.weapon_table` |
| `is_headshot` | bool | |
| `is_wallbang` | bool | NEW vs v1 — penetrated count > 0 |
| `penetrated_count` | uint8 | NEW |
| `is_no_scope` | bool | |
| `is_through_smoke` | bool | |
| `is_attacker_blind` | bool | |
| `flash_assist` | bool | |
| `assisted_flash_attacker_slot` | int8 | NEW — who threw the flash |
| `nearby_victim_teammates` | uint8 | AWP death classifier |
| `killer_pos_x`, `_y`, `_z` | int16 | Hammer units |
| `victim_pos_x`, `_y`, `_z` | int16 | |
| `killer_yaw_deg`, `killer_pitch_deg` | int16 | 1/100° quantization |
| `victim_yaw_deg`, `victim_pitch_deg` | int16 | |
| `victim_view_distance` | uint16 | NEW — distance from victim crosshair to killer position |
| `killer_active_weapon_id` | uint8 | NEW — what was held when the kill registered (may differ on weapon-swap kills) |
| `killer_place_id`, `victim_place_id` | uint8 | 2.5.0 — index into `header.place_table`; 0 = unknown / world killer |
| `killer_hp` | uint8 | 2.5.0 — killer health at the kill tick |
| `killer_flags`, `victim_flags` | uint16 | 2.5.0 — `player_samples.flags` bitfield computed at the exact kill tick (scoped, ducking, walking, in-air, blind, …). 0 = world killer / pre-2.5.0 |
| `victim_active_weapon_id` | uint8 | 2.5.0 — what the victim was holding when they died |
| `victim_flash_remaining_ms` | uint16 | 2.5.0 — flash blindness left on the victim at death |

### `damages.parquet`

| Column | Type | Notes |
|---|---|---|
| `attacker_slot` | int8 | -1 if world/fall damage |
| `victim_slot` | uint8 | |
| `weapon_id` | uint8 | |
| `health_damage` | uint16 | |
| `armor_damage` | uint16 | NEW vs v1 |
| `pre_damage_hp`, `pre_damage_armor` | uint8 | NEW |
| `post_damage_hp`, `post_damage_armor` | uint8 | NEW |
| `hit_group` | uint8 enum | head/chest/stomach/leftarm/rightarm/leftleg/rightleg/neck/gear |
| `is_utility` | bool | |
| `attacker_pos_x`, `_y`, `_z` | int16 | NEW (v1 only had victim pos) |
| `victim_pos_x`, `_y`, `_z` | float32 | sub-unit precision preserved — fed into duel-engine distance computation, see "Position precision" |
| `attacker_place_id`, `victim_place_id` | uint8 | 2.5.0 — index into `header.place_table`; 0 = unknown / world |
| `projectile_id` | uint32 | 2.6.0 — the thrown grenade that caused this damage; joins `grenade_throws.projectile_id`. 0 = not grenade damage / no match |
| `projectile_link` | uint8 enum | 2.6.0 — 0 = none, 1 = unique match, 2 = ambiguous (several plausible grenades, nearest recorded) |

**Grenade link (2.6.0).** The engine's `player_hurt` event names the attacker
and the weapon but carries no grenade or fire entity, so the link is a match,
always restricted to grenades thrown by the attacker (any thrower if the
attacker is unknown):

- *HE blast*: an HE of the attacker that exploded on the same tick. Ambiguous
  if two of their HEs explode on one tick.
- *Burn* (engine weapon `inferno`): the attacker's fire with the flame nearest
  the victim, among flames burning in the last 16 ticks and within 200 u.
  Ambiguous if a second fire of the attacker has a flame within 110 u.
- *Impact hit* (the ~1 hp of being hit by the grenade body, any type): the
  attacker's nearest in-flight grenade of that type within 200 u of the victim.
  These rows have `is_utility = false` for smokes, flashes and decoys.

Measured on six matchmaking demos: all 611 grenade damage rows linked, none
ambiguous. The match uses the grenade type, never `weapon_id`.

### `weapon_fires.parquet`

| Column | Type | Notes |
|---|---|---|
| `shooter_slot` | uint8 | |
| `weapon_id` | uint8 | |
| `pos_x`, `_y`, `_z` | float32 | sub-unit precision preserved — fed into duel-engine distance computation, see "Position precision" |
| `yaw_deg`, `pitch_deg` | float32 | sub-degree precision preserved — fed into duel-engine pre-shot correction, see "Angle precision" |
| `vel_x`, `_y`, `_z` | int16 | NEW — full velocity vector (v1 had h_speed only) |
| `is_scoped` | bool | NEW |
| `clip_ammo_after` | uint8 | NEW |
| `is_silenced` | bool | NEW |
| `recoil_index` | uint8 | NEW — Nth shot in burst (0 = first) |

### `flashes.parquet`

| Column | Type | Notes |
|---|---|---|
| `attacker_slot` | uint8 | |
| `victim_slot` | uint8 | |
| `flash_duration_ms` | uint16 | |
| `victim_pos_x`, `_y`, `_z` | int16 | |
| `victim_yaw_deg`, `victim_pitch_deg` | int16 | |
| `victim_through_smoke` | bool | Populated from 2.6.0, always false before. The straight line from the flash to the victim's eyes passes within 100 u of the centre of an opaque smoke (see "Smoke and fire geometry"). Smokes only: walls are not considered |

### `first_sights.parquet`

| Column | Type | Notes |
|---|---|---|
| `observer_slot` | uint8 | |
| `enemy_slot` | uint8 | |
| `angle_deg` | int16 | 1/100° |
| `pitch_deg`, `yaw_deg` | int16 | 1/100°, observer-to-enemy deviation |
| `observer_pitch_deg`, `observer_yaw_deg` | float32 | sub-degree precision preserved — fed into duel-engine pre-shot correction, see "Angle precision" |
| `observer_pos_x`, `_y`, `_z` | int16 | NEW |
| `enemy_pos_x`, `_y`, `_z` | int16 | NEW |
| `was_already_visible` | bool | NEW — distinguishes "first sight after los break" vs "true first sight" |

### `grenade_throws.parquet`

| Column | Type | Notes |
|---|---|---|
| `thrower_slot` | uint8 | |
| `grenade_type` | uint8 enum | smoke/flash/he/molotov/decoy/incendiary |
| `throw_pos_x`, `_y`, `_z` | int16 | |
| `throw_yaw_deg`, `throw_pitch_deg` | int16 | |
| `throw_vel_x`, `_y`, `_z` | int16 | NEW — exact throw vector |
| `is_jumpthrow` | bool | NEW — derived from velocity heuristics |
| `projectile_id` | uint32 | Foreign key to `projectile_samples.projectile_id` |
| `thrower_place_id` | uint8 | 2.5.0 — index into `header.place_table`; 0 = unknown |

### `grenade_detonations.parquet`

| Column | Type | Notes |
|---|---|---|
| `projectile_id` | uint32 | |
| `grenade_type` | uint8 enum | |
| `pos_x`, `_y`, `_z` | int16 | |

`projectile_id` is 0 on molotov/incendiary rows in every schema version: the
engine event names the fire entity, not the projectile. Use
`infernos.projectile_id`, whose `tick` and position match this row.

### `infernos.parquet` / `inferno_fires.parquet` (schema 2.6.0)

Where each molotov/incendiary really burned. The engine models a fire as up
to 16 flames that ignite one by one, never move, and go out individually
(burn-out or smoke). `infernos` has one row per fire, `inferno_fires` one row
per flame. A grenade that never starts a fire (e.g. bursts in the air) has a
throw row but no inferno.

`infernos`:

| Column | Type | Notes |
|---|---|---|
| `tick` | int32 | ignition |
| `round` | int16 | |
| `inferno_id` | uint32 | 1-based, unique within the match; joins `inferno_fires` |
| `projectile_id` | uint32 | joins `grenade_throws`; 0 = unknown. Matched on thrower + tick: the projectile disappears on the tick its fire starts |
| `thrower_slot` | int8 | -1 = unknown |
| `is_incendiary` | bool | engine `m_nInfernoType`: CT incendiary (burns 5.5 s) vs T molotov (7 s). `grenade_type` merges the two |
| `end_tick` | int32 | first tick with no flame burning, for any reason (burn-out, smoke, round reset, end of demo) |
| `pos_x`, `_y`, `_z` | int16 | fire origin on the ground |
| `fire_count` | uint8 | number of `inferno_fires` rows |

`inferno_fires`:

| Column | Type | Notes |
|---|---|---|
| `tick` | int32 | this flame's ignition |
| `round` | int16 | |
| `inferno_id` | uint32 | |
| `end_tick` | int32 | first tick this flame is no longer burning |
| `pos_x`, `_y`, `_z` | int16 | flame position |

The burning area at tick `t` is the flames with `tick <= t < end_tick`, each
reaching about 70 u horizontally (see "Smoke and fire geometry"). Cost:
about 15 KB per match, +0.4% archive size.

### `bomb_actions.parquet`

`action` enum: 1=plant_begin, 2=plant_complete, 3=defuse_begin,
4=defuse_complete, 5=explode.

| Column | Type | Notes |
|---|---|---|
| `player_slot` | int8 | -1 for `bomb_explode` |
| `pos_x`, `_y`, `_z` | int16 | |
| `site` | uint8 enum | A / B |
| `had_kit` | bool | Defuse only |

### `item_pickups.parquet` / `item_drops.parquet`

| Column | Type | Notes |
|---|---|---|
| `player_slot` | uint8 | |
| `item_id` | uint8 | weapon_id or special id (kit, armor, defuser) |
| `pos_x`, `_y`, `_z` | int16 | |
| `from_slot` | int8 | NEW: who dropped it (item_pickup); -1 if from spawn/floor |

### `equip_changes.parquet`

| Column | Type | Notes |
|---|---|---|
| `player_slot` | uint8 | |
| `weapon_id` | uint8 | new active weapon |
| `prev_weapon_id` | uint8 | |

### `chat_commands.parquet`

| Column | Type | Notes |
|---|---|---|
| `player_slot` | uint8 | |
| `text` | string | |
| `is_team_only` | bool | |

### `inventory.parquet` (schema 2.5.0)

One row per item held by one player at one snapshot moment. A snapshot is
the set of rows sharing `(tick, player_slot, reason)`; rows within a
snapshot are ordered by `weapon_id`. Absent from pre-2.5.0 archives.

`reason` enum: 1 = `freeze_end` (every alive player at RoundFreezetimeEnd),
2 = `buytime_end` (every alive player `mp_buytime` seconds after freeze end,
default 20 s; skipped if the round ended first), 3 = `death` (the victim, at
the kill event, before anything is dropped: one snapshot per kill row),
4 = `round_end` (every survivor at RoundEnd).

| Column | Type | Notes |
|---|---|---|
| `player_slot` | uint8 | |
| `reason` | uint8 enum | see above |
| `weapon_id` | uint8 | index into `header.weapon_table` |
| `count` | uint8 | units held: 2 for a double flashbang, else 1 |
| `clip_ammo` | uint8 | rounds in magazine; 0 for grenades/equipment |

Defuse kit and armor are not inventory entities in CS2; they are synthesised
as rows for the `Defuse Kit`, `Kevlar Vest` or `Kevlar + Helmet` weapon-table
entries. Knife, C4 and taser appear as ordinary rows. Reserve ammo is not
recorded: demoinfocs v5 `AmmoReserve()` returns implausible values on CS2
demos (the same defect affects `player_samples.reserve_ammo`).

Typical uses: unused utility at death (`reason = 3` grenade rows), the
loadout a player actually took into the round (`reason = 2`), saved weapons
(`reason = 4`).

---

## Stream: `player_samples.parquet`

The big one. Per-tick player state. Partitioned by round (one row group per
round) for cheap per-round seek.

| Column | Type | Notes |
|---|---|---|
| `tick` | int32 | Absolute demo tick |
| `round` | int16 | 1-indexed |
| `player_slot` | uint8 | 0..9 |
| `density_tier` | uint8 enum | `0=baseline` (16 Hz), `1=event_window` (64 Hz around events) |
| `pos_x`, `pos_y`, `pos_z` | int16 | Hammer units, 1u = 1.905 cm |
| `yaw_deg`, `pitch_deg` | int16 | 1/100° |
| `vel_x`, `vel_y`, `vel_z` | int16 | u/s |
| `hp` | uint8 | 0 = dead |
| `armor` | uint8 | |
| `flags` | uint16 | bitfield (see below) |
| `active_weapon_id` | uint8 | |
| `clip_ammo` | uint8 | |
| `reserve_ammo` | uint16 | |
| `flash_remaining_ms` | uint16 | 0 = not flashed |
| `money` | uint16 | |
| `equip_value` | uint16 | total $ value of inventory |
| `visible_enemies_mask` | uint16 | bit `i` = enemy slot `i` is in this player's spotted set |
| `last_shot_tick_offset` | uint8 | ticks since last shot, capped 255 |
| `last_damage_tick_offset` | uint8 | ticks since last damage taken, capped 255 |
| `place_id` | uint8 | 2.5.0 — index into `header.place_table`; 0 = unknown |
| `money_spent_round` | uint16 | 2.5.0 — controller `m_iCashSpentThisRound` (refunds reduce it) |

### `flags` bitfield

| Bit | Name | Notes |
|---|---|---|
| 0 | `alive` | redundant with `hp > 0` but kept for filter speed |
| 1 | `has_kit` | defuse kit |
| 2 | `has_helmet` | |
| 3 | `is_scoped` | AWP/SSG/AUG/SG553 scoped |
| 4 | `is_reloading` | populated from 2.5.0 (demoinfocs `Player.IsReloading`); always 0 before |
| 5 | `is_walking` | shift held |
| 6 | `is_ducking` | crouch held |
| 7 | `is_on_ground` | |
| 8 | `is_in_air` | redundant with !on_ground; kept for clarity |
| 9 | `is_bomb_carrier` | populated from 2.5.0 (C4 in inventory); always 0 before |
| 10 | `is_planting` | actively planting C4; populated from 2.5.0, always 0 before |
| 11 | `is_defusing` | actively defusing; populated from 2.5.0, always 0 before |
| 12 | `is_in_smoke` | the player's eyes are inside an opaque smoke; geometric approximation, see below. Populated from 2.6.0, always 0 before |
| 13 | `is_in_flames` | standing within reach of a burning flame; geometric approximation, see below. Populated from 2.6.0, always 0 before |
| 14 | `is_jumping` | velocity_z > 0 and not on ground. **Not populated** (derive from `vel_z` + bit 8) |
| 15 | `is_blind` | flash_remaining_ms > 1500 (gameplay-impactful blind, not just glow) |

### Smoke and fire geometry (schema 2.6.0)

Neither state is exposed by the engine as a flag, so bits 12 and 13 (here and
in `kills.killer_flags` / `victim_flags`) are computed.

**`is_in_smoke`**: eye position (64 u above the origin, 46 u ducking) within
144 u of a point 40 u above the detonation, from 0.75 s to 20.5 s after it.

- *Window.* Measured on ~50 matchmaking demos as the rate at which enemies
  are in each other's spotted mask when the line between them passes within
  75 u of the smoke: 1–2% until 0.75 s after detonation, zero from 1.0 s to
  20.25 s, visible again by 21 s. `smokegrenade_expired` fires at
  about 22 s and is therefore not used as the end.
- *Radius.* 144 u is the nominal smoke radius. In the same data sight is almost
  fully blocked for lines passing within 100 u of the centre (the value used for
  `flashes.victim_through_smoke`) and thins out up to about 150 u.
- *Not modelled.* A real CS2 smoke is a volume that fills the space it is in.
  The sphere ignores walls and floors, so it can flag a player on the other
  side of a thin wall and miss smoke pushed along a corridor; gaps blown open
  by an HE are ignored too. The engine's own voxel data
  (`m_VoxelFrameData`) is in the demo but its encoding is undocumented.

**`is_in_flames`**: player origin within 70 u horizontally of a burning flame,
and between 20 u below and 80 u above it. Calibrated on six demos against burn
damage: players within 50 u of a flame take damage ~90% of the time, 61% at
60–70 u, 39% at 70–80 u, 3% at 90–100 u. It means "standing in the fire", not
"taking damage". Recomputable from `inferno_fires` (up to position rounding).

On kill rows both flags use the smoke/fire state of the previous frame.

### Sampling rules

**Baseline track:**
- Every player, every 4 ticks (16 Hz at 64 tickrate), throughout the entire match including freeze-time and warmup-end.
- Dead players: emit one row at death tick, then suppress until respawn (next round).

**Event-window track:**
- For every event row across all event streams that involves a player (any of `killer_slot`, `victim_slot`, `attacker_slot`, `shooter_slot`, `observer_slot`, `enemy_slot`, `thrower_slot`, `player_slot`):
  - Emit a row for that player at every tick in `[event.tick - 32, event.tick + 32]`.
- Deduplicate against baseline rows at the same `(tick, player_slot)` (event-window wins; `density_tier=1`).

**Quantization:**
- `pos_*`: int16 covers ±32,768 Hammer units. CS2 maps fit in ±16,384. **Lossless** at integer-unit precision; CS2 internal positions are fixed-point with sub-unit precision lost. Two specific position pairs are an exception — see "Position precision" below.
- `yaw_deg, pitch_deg`: int16 = ±327.67°, 1/100° step. CS2 view angles are float32; quantizing to 1/100° loses sub-degree-hundredth precision (irrelevant for any metric except the four angles fed into duel-engine pre-shot correction — see "Angle precision" below).
- `vel_*`: int16 = ±327.67 u/s. CS2 max player velocity ~260 u/s. Lossless at 1 u/s precision. Derived from the position change since the previous frame, divided by the ticks between them. Archives converted before this used one tick per frame, so on demos with fewer frames their speeds are too high (3x with one frame every three ticks); re-convert those with `--force`.

**Position precision (carve-out):** `weapon_fires.pos_*` and `damages.victim_pos_*` are stored as **float32**, not int16. These are the two endpoints fed into the duel engine's distance computation (`distance(weapon_fire.pos, damage.victim_pos)`), which then bins the duel into one of `0-5m / 5-10m / 10-15m / 15-20m / 20-30m / 30m+`. Rounding both endpoints to the nearest Hammer unit can shift the derived distance by up to ~0.86 u (≈1.6 cm) per endpoint, enough to rebin a duel whose true distance is within ~3 cm of a bin boundary. A few duels per match land that close, so int16 positions produce a ~0.1% bin-edge churn vs v1's raw-float distances. Float32 here is byte-exact with v1; the cost is +6 B per row × ~150–500 k rows/match ≈ +1–3 MB/match in the tar. Schema 2.3.0.

**Angle precision (carve-out):** `weapon_fires.yaw_deg` / `pitch_deg` and `first_sights.observer_yaw_deg` / `observer_pitch_deg` are stored as **float32**, not int16-quantised at 1/100°. These are the four angles fed into the duel engine's pre-shot correction calc (`angularDelta(first_sight.observer_*, weapon_fire.*)`), whose output drives the hard-thresholded `PctCorrectionUnder2Deg` metric. Quantising each to 1/100° lets the angular delta drift by up to ~0.014°, which is enough to flip individual shots across the 2° bucket boundary for players whose median pre-shot correction sits near 2°. Measured on the 45-demo personal corpus, this caused ~5pp divergence on `PctCorrectionUnder2Deg` for one player. Float32 here is byte-exact with v1; the cost is +2 B per row × 4 fields × (~30 k FirstSight + ~60 k WeaponFire rows/match) ≈ +0.5–1 MB/match in the tar. Schema 2.4.0. Note: `first_sights.angle_deg` / `pitch_deg` / `yaw_deg` (the *deviation* from observer to enemy) remain int16-quantised — they only feed median/percentile metrics that are robust to sub-1/100° jitter.

### Estimated size (median pro match)

44 min, 64 tickrate, 10 players:

- Baseline rows: 10 × 16 Hz × 44 min × 60 s = 422,400 rows
- Event-window rows (after dedup): ~80,000 rows
- Total: ~500,000 rows
- Raw row size: ~32 bytes
- Raw stream: ~16 MB
- Parquet+zstd (10× typical for this kind of data): **~1.6 MB**

---

## Stream: `projectile_samples.parquet`

In-flight grenades and bomb state.

| Column | Type | Notes |
|---|---|---|
| `tick` | int32 | |
| `round` | int16 | |
| `projectile_id` | uint32 | unique within match |
| `kind` | uint8 enum | `0=grenade`, `1=bomb` |
| `subtype` | uint8 enum | grenade type, or bomb state (idle/planted/defusing/exploded) |
| `owner_slot` | int8 | -1 = world |
| `pos_x`, `pos_y`, `pos_z` | int16 | |
| `vel_x`, `vel_y`, `vel_z` | int16 | nullable (bomb has zero velocity) |
| `fuse_remaining_ms` | int16 | nullable; -1 if N/A |
| `defuse_progress_pct` | uint8 | nullable; bomb only |

Sampled at `header.sampling.projectile_hz` (default 32 Hz, i.e. every 2 ticks)
while a projectile is active, plus dense (every tick) within the same event
windows as `player_samples`.

Estimated: ~5,000 rows, ~150 KB raw, **~30 KB** Parquet+zstd.

---

---

## Total size budget (median pro match)

| Stream | Compressed (estimate) |
|---|---:|
| `header.json` | ~5 KB |
| All event parquets combined | ~200 KB |
| `player_samples.parquet` | ~1.6 MB |
| `projectile_samples.parquet` | ~30 KB |
| **Per-match total** | **~1.85 MB** |

Across ~1,000 pro demos: ~2 GB total. To be verified against real data once
the converter (Slice 3) is wired up.

---

## Schema evolution rules

1. **Adding a column is a minor bump (`2.x.0`).** New column must be nullable.
   Old readers built against the previous minor must decode the file unchanged
   (Parquet column projection ignores unknown columns).
2. **Removing a column requires a major bump (`x.0.0`).** Avoid. Prefer marking
   it deprecated in the schema doc and leaving it as nullable.
3. **Changing a column's type or units requires a major bump.** Avoid by adding
   a new column with a clearer name and deprecating the old one.
4. **Header `sampling` block is authoritative.** A reader doing a metric that
   needs >`baseline_hz` resolution must check `event_window_hz` and the relevant
   event streams are present.

---

## Validation strategy

Validation happens against `.dem` directly, not against any prior format —
v2 is the only intermediate that exists. For every metric the aggregator
produces, we want a fixture set:

- N=20 demos spanning short/long matches, all maps, an OT, a forfeit.
- Baseline: aggregator output from parsing the `.dem` directly.
- Test: aggregator output from reading `.csraw2.tar` and re-aggregating.

A v2 converter is considered correct only when **every metric matches the
`.dem` baseline byte-for-byte** across the fixture set.

Stretch test: for each fixture demo, also confirm that querying
`player_samples.parquet` at any event tick reproduces the per-event positions
already in the matching event stream (internal consistency).

---

## Implementation slices

| Slice | Status | Deliverable |
|---|---|---|
| 1 | done | `internal/csraw2` package: types, tar+parquet writer/reader, round-trip tested |
| 2 | done | `internal/parserv2`: walks `.dem` and produces a `csraw2.Match` directly. Captures every event/sample field the v2 schema asks for (visibility mask, full velocity, freeze-time samples, ammo state, scoped/reload flags, penetrated_count, equip changes, item pickup/drop, chat). Event-window dense sampling deferred — Slice 2 emits player_samples at 16 Hz baseline only |
| 3 | done | `cmd/csraw2-probe`: end-to-end .dem → .csraw2.tar + readback verifier. Measured **1.69 MB / 14-round comp match** (149 MB .dem → 88× compression, 6.6 s parse). Player samples are 83% of the archive. Pro-rated to a 20-round match: ~2.4 MB, in line with the spec's 1.85 MB estimate |
| 4 | done | `internal/csraw2bridge`: `csraw2.Match → model.RawMatch` adapter so the existing 11-pass aggregator runs unchanged. Schema bumped 2.0.0 → 2.1.0 (added `team` to `PlayerSample` so the bridge can resolve per-round teams across MR12 halftime flips). `cmd/csraw2-compare` validated parity on two real demos: every player row matches v1 byte-for-byte on K/D/Damage/ADR/Rounds; every event count except `duel_segs` (1-tick edge case, ~2%) matches exactly |
| 5 | done | Validation fixture set: `csraw2-compare -batch` swept all 45 personal `.dem` files (13 GB; pro `.dem` no longer on disk — only `.csdem.gz` remain). **Schema 2.1.0: 41/45 (91.1%)**. Of the 4 divergent demos, 2 hit the `duel_segs` 1-tick edge case and 2 hit a presence-heuristic divergence in `player_round_stats`. The presence issue was traced to v2's bridge inferring "did this player play this round?" from samples, while v1 reads it from `Participants().Playing()` at RoundEnd — so a mid-round disconnect's stale samples wrongly credited the player with the round. **Schema 2.2.0** added `Round.PlayersAtEnd` → **43/45 (95.6%)**. The remaining 2 `duel_segs` cases turned out to be int16 position quantisation rebinning duels at exact distance-bin boundaries; **schema 2.3.0** carved `weapon_fires.pos_*` and `damages.victim_pos_*` out to float32 → **45/45 (100%)** on duel_segs and per-player integer fields. A targeted re-check on demo 14 surfaced a **5.5pp `PctCorrectionUnder2Deg` divergence** for one player whose median pre-shot correction sits at 2.232° — diagnosed as int16 angle quantisation flipping shots across the 2° threshold; **schema 2.4.0** carved the four duel-engine angle inputs out to float32 → byte-exact parity restored on demo 14 |
| 6 | done | Rewired `convert` (emits `.csraw2.tar`), `parse` / `replay` (consume `.csraw2.tar` via parserv2 + bridge), `info` (header-only read), and `query --dir` (refactored `internal/roundquery` to consume `csraw2.Match` directly, viewer rebuilt from `PlayerSamples` + `WeaponFires` + `ProjectileSamples`). Deleted `internal/converter`, `internal/model/unified.go`, `internal/model/unified_io.go`, `docs/csdem-spec.md`, and `docs/rawmatch-gz-spec.md` |
| 7 | done | **Schema 2.5.0** — fields analyses needed that previously required re-reading the raw `.dem`: Valve place names (`header.place_table` + `place_id` columns on kills, damages, grenade throws, player samples), `inventory.parquet` snapshots (freeze end / buy-time end / death / round end), exact killer/victim state on kills (`killer_hp`, `killer_flags`, `victim_flags`, `victim_active_weapon_id`, `victim_flash_remaining_ms`), `player_samples.money_spent_round`, player rank metadata in the header, and the previously-never-set flag bits 4/9/10/11. All additive: pre-2.5.0 archives decode with zero values / nil inventory, and the aggregator does not read any new field, so metrics are unchanged. Measured on a real demo: archive ≈ +6% (mostly `player_samples.place_id` + `money_spent_round`) |
| 8 | done | **Schema 2.6.0** — utility detail: `is_in_smoke` / `is_in_flames` flag bits and `flashes.victim_through_smoke` populated (geometric, calibrated), `damages.projectile_id` + `projectile_link` tie HE/burn/impact damage to the individual throw, and `infernos.parquet` + `inferno_fires.parquet` record where each fire burned and for how long. All additive; the aggregator reads none of it, so metrics are unchanged. Archive ≈ +0.4% |
| 9 | done | **Schema 2.7.0** — `weapon_id` 0 is reserved for "unknown". Earlier versions also gave id 0 to the first weapon seen, so unattributed damage was read as that weapon. No column changes; older archives keep the ambiguity until re-converted |

---

## Open questions

1. ~~**`is_in_smoke` truth source.**~~ **Resolved in schema 2.6.0.** There is no
   engine flag; it is derived from detonation position + time, with the
   window calibrated on the spotted mask (see "Smoke and fire geometry").
2. **Wallbang detection.** Need to confirm demoinfocs exposes `PenetratedObjects`
   on the kill event. If yes, `is_wallbang` and `penetrated_count` populate
   directly.
3. **Sampling baseline for low-tickrate demos.** FACEIT is 128 tickrate; pro is
   64; some old demos are 32. `baseline_hz` = 16 means 8 ticks at 128, 4 at 64,
   2 at 32. Confirm 16 Hz is enough at all tickrates for the metrics we care
   about (counter-strafe needs the velocity at exact `weapon_fire` tick, which
   is captured directly in `weapon_fires.parquet` regardless of sample rate,
   so this should be fine).
4. ~~**`duel_segs` 1-tick edge case.**~~ **Resolved in schema 2.3.0.** Root
   cause was int16 quantisation of `weapon_fires.pos_*` and
   `damages.victim_pos_*` rebinning duels whose true distance sat within
   ~3 cm of a bin boundary. Fix: those two endpoints are now stored as
   float32 (see "Position precision" carve-out). Confirmed on the two
   original divergent demos and the full personal corpus.
5. ~~**`player_round_stats` presence heuristic.**~~ **Resolved in schema 2.2.0.**
   Root cause was v2 inferring per-round presence from samples, while v1 reads
   it from `Participants().Playing()` at RoundEnd. Mid-round disconnects
   left stale samples that wrongly credited the player with the round.
   Fix: parserv2 now snapshots the engine-truth slot list into
   `Round.PlayersAtEnd`, and the bridge gates `PlayerEndState` on that list.
   Confirmed on the two original divergent demos
   (`match730_003781333593737920753_0359605065_202`,
   `match730_003804576015418655085_0300186795_201`) and across the full
   45-demo sweep — zero per-player K/D/Dmg/Rds divergences post-fix.
