# Aggregator Pipeline

The aggregator transforms a parsed `RawMatch` into four output slices:

- `[]PlayerMatchStats` — one row per player per demo
- `[]PlayerRoundStats` — one row per player per round (drill-down source)
- `[]PlayerWeaponStats` — one row per player per weapon
- `[]PlayerDuelSegment` — one row per (player, weapon bucket, distance bin)

The pipeline runs 19 sequential passes over the raw event data. Each pass reads from the raw events and/or the output of earlier passes. No pass modifies raw input.

This file documents passes 1–12, 18 and 19 in detail. Passes 13–17 (flash events, save & assist annotation, HLTV-style flash assists, liveness, scan volatility) are summarised in `CLAUDE.md`, and Pass 17 is written up in `architecture.md`.

---

## What counts as a kill

`raw.Kills` also holds team kills and suicides (`killerID == victimID`). The rule is the one the in-game scoreboard uses:

- A **kill** counts only on an opponent (`isEnemyKill`). A team kill or a suicide gives nobody a kill, headshot kill, opening kill, trade, weapon kill, TTK/TTD sample or KAST credit. Nothing is subtracted for it either.
- An **assist** (flash assists included) counts only when the assister is an opponent of the victim and is not the killer (`isEnemyAssist`). Who made the kill does not matter: hurting an enemy who then dies to his own teammate is still an assist.
- The **death** always counts: `Deaths`, per-weapon deaths, `Survived`, clutch detection, liveness and the `player_death_events` row.
- When a team is unknown the credit is kept, except for suicides.
- Kills after the round's end tick count.

Deaths with no killer entity at all are dropped earlier, in `internal/csraw2bridge`, and never reach the aggregator.

---

## Pass 1 — Trade annotation

**Input:** `raw.Kills`
**Output:** `killsByRound` — kills grouped by round, each annotated with `isTradeKill` and `isTradeDeath`

Kills are grouped by round and sorted ascending by tick. Then for each kill K on an opponent (the other kill of the pair must be on an opponent too, so avenging a team kill with another team kill is not a trade):

- **TradeKill** — scan backward within a 5-second window. If a previous kill had its killer equal to K's victim (i.e. K's victim previously killed someone), and that someone was a teammate of K's killer, then K is a trade kill. K avenged a prior loss.
- **TradeDeath** — scan forward within a 5-second window. If a subsequent kill targets K's killer, and is made by the opposing team, then K's death was itself traded. K killed someone but was then traded back.

The 5-second window is calculated in ticks using the demo's actual tickrate (`raw.TicksPerSecond`).

---

## Pass 2 — Opening kill / death

**Input:** `raw.Rounds`, `killsByRound` from Pass 1
**Output:** `openingByRound` — the killer and victim of the first post-freeze kill on an opponent per round

For each round, the kills list (already sorted by tick) is scanned forward. The first kill on an opponent whose tick is at or after the round's `FreezeEndTick` is the opening kill; earlier team kills and suicides are skipped. The killer gets an opening kill credit; the victim gets an opening death credit.

---

## Pass 3 — Per-round per-player stats

**Team is resolved per round, not per match.** Sides swap at halftime, so a match-level dominant team is wrong for one half of every game. Resolution order: the round's own `PlayerEndState`, then the team recorded on that round's kills, then its damages, and only then the match-level fallback. Using the match-level value directly (the original behaviour) put players who appeared in a round only through an event onto whichever side they played most, which collapsed 7% of rounds onto one side — some with all ten players marked CT.

**Input:** `raw.Damages`, `raw.Kills`, `raw.Rounds`, `raw.Flashes`, annotations from Passes 1–2
**Output:** `allRoundStats []PlayerRoundStats`, `matchAccums` (intermediate)

This is the heaviest pass. For every round, every player who appeared in that round (via `PlayerEndState` or kill events) gets a `PlayerRoundStats` row.

### What is computed per player per round:

| Field | Source |
|---|---|
| `Kills`, `GotKill` | Count of kills on opponents where `killerID == playerID` |
| `Assists`, `GotAssist` | Count of kills where `assisterID == playerID` and the victim is an opponent of the player |
| `IsTradeKill`, `IsTradeDeath` | From Pass 1 annotations on that player's kills |
| `WasTraded` | Player was a victim whose kill was later traded (from `isTradeDeath` on the kill event targeting this player) |
| `Survived` | From `round.PlayerEndState[playerID].IsAlive` |
| `IsOpeningKill`, `IsOpeningDeath` | From Pass 2 `openingByRound` |
| `Damage` | Sum of `HealthDamage` dealt by player in this round across all `RawDamage` events |
| `UnusedUtility` | Grenade count remaining from `PlayerEndState` |
| `KASTEarned` | True if any of: GotKill, GotAssist, Survived, WasTraded |
| `BuyType` | Derived from `round.PlayerEquipValues[playerID]` (equipment value at freeze-end): ≥$4500 = full, ≥$2000 = force, ≥$1000 = half, <$1000 = eco |
| `IsPostPlant` | True when `round.BombPlantTick > 0` — the bomb was planted at some point in this round (captured by the parser's `BombPlanted` event handler) |
| `IsInClutch`, `ClutchEnemyCount` | From `computeClutch` — see below |

### Clutch detection (`computeClutch`)

Before the per-player inner loop, `computeClutch` is called once per round:

1. All players in the round are initially marked alive.
2. Kills are processed in tick order. After each kill, the victim is marked dead.
3. After each death, every still-alive player is checked: if `myTeamAlive == 1 && enemyAlive >= 1`, that player is in a clutch. The maximum `enemyAlive` count seen during the clutch is stored as `ClutchEnemyCount`.
4. Returns a map of `playerID → {isClutch, enemyCount}` used to populate the round stats.

Match-level accumulators (`matchAccums`) are updated incrementally per round — kills, assists, deaths, damage, KAST rounds, opening kills/deaths, trade kills/deaths, unused utility.

Weapon-level maps (`weaponKills`, `weaponHS`, `weaponDeaths`, `weaponDamage`, `weaponHits`) are also built here by iterating all damage and kill events.

---

## Pass 4 — Match-level rollup

**Input:** `matchAccums` from Pass 3, `raw.PlayerNames`, `playerDominantTeam`
**Output:** `matchStats []PlayerMatchStats` (sorted by kills descending)

`playerDominantTeam` is the side a player has in most kill rows (as killer or victim); when two sides have as many rows, the side of the player's earliest kill row. It is a label for display: per-round work uses the team resolved per round (Pass 3).

One `PlayerMatchStats` struct is created per player by reading from their accumulator. Fields populated: `Kills`, `Assists`, `Deaths`, `HeadshotKills`, `FlashAssists`, `TotalDamage`, `UtilityDamage`, `RoundsPlayed`, `OpeningKills`, `OpeningDeaths`, `TradeKills`, `TradeDeaths`, `KASTRounds`, `UnusedUtility`.

The `weaponStats []PlayerWeaponStats` output slice is also assembled here from the weapon-level maps.

---

## Pass 5 — Crosshair placement

**Input:** `raw.FirstSights`
**Output:** Updates `matchStats[i].CrosshairMedianDeg`, `CrosshairPctUnder5`, `CrosshairMedianPitchDeg`, `CrosshairMedianYawDeg`, `CrosshairEncounters`

`RawFirstSight` events are emitted by the parser when a player's spotting mask (`m_bSpottedByMask`) changes — i.e. the moment an enemy first enters a player's line of sight. The angle captured is the deviation between the observer's current aim direction and the direction to the enemy at that instant.

For each player, all their first-sight angles are collected. The median of all angles gives `CrosshairMedianDeg` — a lower value means the player's crosshair was closer to the enemy's position when they spotted them (better pre-aim). `CrosshairPctUnder5` is the fraction of encounters where the deviation was under 5°.

---

## Pass 6 — Duel engine + FHHS segments

Segments are **win-side only** — a lost duel yields no segment, so every FHHS / correction / delay figure describes duels the player won. `median_shot_delay_ms` is the gap from first sight to the player's *first shot*, which disambiguates a large correction: short delay = reaction, long delay = habit.

**Segments are keyed per round** — `(player, round, weapon_bucket, distance_bin)` — so FHHS can be sliced by side / buy type / round phase by joining `player_round_stats` on `(demo_hash, steam_id, round_number)`. Consumers that merge segments must weight the medians by `DuelCount`; an unweighted mean would make the result depend on how duels are partitioned across rows. `weaponBucket` matches the exact weapon strings the csraw2 table emits — unmatched names fall through to `"Other"` silently, so new names need a `TestWeaponBucket_CoversPrimaryWeapons` entry.

**Input:** `raw.FirstSights`, `raw.Damages`, `raw.Kills`, `raw.WeaponFires`
**Output:** Updates `matchStats` with duel stats; produces `duelSegments []PlayerDuelSegment`

This is the most complex pass. Three indexes are built upfront:

- **`firstSightIdx`** — `(observerID, enemyID, roundN)` → first `RawFirstSight` for that pair
- **`duelDmgIdx`** — `(roundN, attackerID, victimID)` → sorted slice of non-utility `RawDamage`
- **`wfIdx`** — `(shooterID, roundN)` → sorted slice of `RawWeaponFire`

For each kill, two sides are processed (the win side only for kills on opponents; every death is a loss):

### Win side (killer)
If a first-sight record exists for `(killerID → victimID)` at or before the kill tick:

- **`winMs`** = `(killTick - firstSightTick) / tps * 1000` — exposure time from spotting to kill
- **Hits to kill** — count of `duelDmgIdx` entries within `[sightTick, killTick]`
- **First-hit headshot** — whether the first damage in that window targeted the head
- **Pre-shot correction** — angular delta between the aim direction at first-sight and the aim direction at the first weapon fire in the window; captures how much the player adjusted before pulling the trigger
- **Distance** — 3D distance between attacker position (from first weapon fire) and victim position (from first damage), converted from Hammer units to metres
- **Segment** — the `(playerID, weaponBucket, distanceBin)` key that receives this duel's data for FHHS output

### Loss side (victim)
If a first-sight record exists for `(victimID → killerID)`, loss exposure time is recorded. If the victim never spotted the killer, 0ms is recorded (surprise kill).

### FHHS output
Each segment accumulates: duel count, first-hit count, first-hit HS count, correction degrees, sight angles, exposure win times. At the end of the pass these are converted to `PlayerDuelSegment` rows. The FHHS rate is `firstHitHSCount / firstHitCount` and is reported with a Wilson 95% confidence interval to handle small sample sizes.

---

## Pass 7 — AWP death classifier

**Input:** `raw.Kills` (AWP only), `raw.Flashes`, `killsByRound` from Pass 1
**Output:** Updates `matchStats[i].AWPDeaths`, `AWPDeathsDry`, `AWPDeathsRePeek`, `AWPDeathsIsolated`

For every kill made with an AWP, the victim receives one of more of these flags:

| Flag | Condition |
|---|---|
| `AWPDeaths` | Always — counts total AWP deaths |
| `AWPDeathsDry` | No flash hit the victim in the 3 seconds before the kill |
| `AWPDeathsRePeek` | The victim had a kill on an opponent earlier in the same round (they peeked again after already winning a fight) |
| `AWPDeathsIsolated` | Zero teammates within 512 Hammer units (~10m) of the victim at kill time |

These flags are not mutually exclusive — a death can be dry AND isolated AND a re-peek.

---

## Pass 8 — Flash quality window

**Input:** `raw.Flashes`, `killsByRound` from Pass 1
**Output:** Updates `matchStats[i].EffectiveFlashes`

For each non-team flash with positive duration, a 1.5-second window is opened from the flash tick. If any kill occurs within that window where:
- the victim is the flashed player, and
- the killer is on the same team as the flasher,

then the flash is counted as effective. The flasher's `EffectiveFlashes` counter is incremented.

---

## Pass 9 — Role classification

**Input:** `matchStats`, `weaponKills` map from Pass 3
**Output:** Updates `matchStats[i].Role`

A single heuristic label is assigned per player per match using a priority-ordered switch:

| Role | Condition |
|---|---|
| `AWPer` | AWP kills > 30% of total kills |
| `Entry` | Opening kills > 12% of rounds played |
| `Support` | Flash assists > 8% of rounds played, OR utility damage > 15 per round |
| `Rifler` | Default — none of the above |

The order matters: AWPer is checked first. A player who both AWPs and entries frequently is classified as AWPer.

---

## Pass 10 — TTK, TTD, and one-tap kills

**Input:** `raw.Kills`, `wfIdx` from Pass 6
**Output:** Updates `matchStats[i].MedianTTKMs`, `MedianTTDMs`, `OneTapKills`

For each kill on an opponent, the weapon-fire index (`wfIdx`) is used to find the first shot the killer fired within a **3-second rolling window** before the kill tick. This approach includes missed shots (unlike a damage-based start), making TTK comparable to external tools like Refrag.

```
windowStart = killTick - (3.0 * tps)
firstFiredTick = first wfIdx[{killerID, roundN}] entry in [windowStart, killTick]
TTK = (killTick - firstFiredTick) / tps * 1000
```

### One-tap detection
If `firstFiredTick == killTick`, the killing shot was the first shot in the window — a one-tap. These are counted in `OneTapKills` and **excluded** from the TTK/TTD median samples, since 0ms has no meaning in a multi-hit context.

### TTD
The same duration is recorded on the victim's `ttdSamples`. TTD answers: after the enemy started shooting at you (within 3s), how long did you survive?

### Medians
All non-one-tap TTK samples per player are sorted and the median is taken. Same for TTD.

### Limitation
`wfIdx` is keyed by `(shooterID, roundN)` — not by target. If a player fires at multiple enemies within the same 3-second window, the earliest shot in the window is used regardless of intended target. In practice this is a minor source of noise since most engagements resolve quickly.

---

## Pass 11 — Counter-strafe %

**Input:** `raw.WeaponFires`
**Output:** Updates `matchStats[i].CounterStrafePercent`

For each player, all `RawWeaponFire` events are scanned. A shot is counted as counter-strafed if `HorizontalSpeed ≤ 34.0` Hammer units/s — approximately the threshold below which a player has sufficiently decelerated after releasing a strafe key for the engine to register maximum accuracy. `HorizontalSpeed` is measured in the parser at the WeaponFire tick: the distance moved since the previous frame, divided by the ticks between the two frames (demos do not always store one frame per tick).

```
CounterStrafePercent = strafedShots / totalShots * 100
```

Utility and knife fires are excluded by the parser (not recorded in `raw.WeaponFires`), so only rifle/SMG/pistol/AWP shots contribute. Players with no weapon-fire events (e.g., spectators) receive 0%.

---

## Pass 12 — Death events

**Input:** annotated kills (pass 1), opening kills (pass 2), `raw.Flashes`, `raw.Rounds`
**Output:** `[]PlayerDeathEvent` (one row per kill), written to `player_death_events` by storage.

For each annotated kill, emit a row combining the kill's raw data (positions, yaw, weapon) with derived tactical context:

- `was_flashed` — any `RawFlash` on the victim in the 2 s window ending at the kill tick.
- `was_traded` — carried from pass 1 trade annotation (`isTradeDeath`).
- `is_opening_death` — the victim ID equals `openingByRound[round].victimID` from pass 2.
- `distance_m` — `‖KillerPos − VictimPos‖ * 0.01905` (Hammer units → meters).
- `round_phase` — heuristic label:
  - `pistol` if round number is 1 or 13 (first + MR12 second-half pistol).
  - `post_plant` if `BombPlantTick > 0 && killTick ≥ BombPlantTick`.
  - Otherwise thirds of freeze-end → round-end: `early` / `mid` / `late`.

World/fall deaths (`killer_id == victim_id`) appear with distance 0 and weapon `World`, and team kills appear with `killer_team = victim_team`. The pass keeps both because they are real deaths, so counting rows by `killer_id` does not give the scoreboard kills — downstream queries should add `WHERE killer_id != victim_id AND killer_team != victim_team` when analysing kills between opponents. `is_opening_death` and `was_traded` are never set on these rows.


---

## Pass 18 — Shot accounting (accuracy + aimed/blind split)

**Input:** `raw.WeaponFires`, `raw.Damages`, `raw.ViewSamples`
**Output:** `ShotsFired`, `ShotsVisible`, `HitsVisible`, `HeadHits`, `HeadHitsVisible` on `[]PlayerWeaponStats`.

Keyed by `(player, weapon)`. Every weapon fire increments `ShotsFired`; every enemy damage row increments `HeadHits` when the hit group is `head`. Both are additionally tagged with whether an enemy was visible, producing the `*Visible` counters.

**Why the split.** Raw accuracy mixes aimed fire with shots deliberately sent at nobody — smoke spam, prefire, wallbangs, suppression. Tiers differ enormously in how much of that they do (~79% of pro rifle shots vs ~59% for a mid-tier player on this corpus), which is enough to invert a raw-accuracy comparison. `AccuracyVisible()` is the number to compare across players.

**Visibility lookup.** Binary search over the player's tick-sorted `RawViewSample` slice for the sample nearest the event tick, accepted only within `ceil(tickrate/16) + 2` ticks (`shotSampleToleranceTicks`). Weapon fires are events, so csraw2's 64 Hz event-window burst usually places a sample within a tick; the slack covers baseline 16 Hz sampling. Out-of-range events count as fired but not as visible — "not measured" is never reported as "aimed".

**Phase bias in the visible bucket.** The spotted mask is set after an enemy is acquired, so an engagement's opening shot usually lands in the blind bucket and the follow-up spray in the visible one. Head-hit rate therefore runs higher blind than visible for everyone (pro AK-47: 26.7% blind vs 13.8% visible; mid-tier: 22.0% vs 6.4%). `HeadHitPctVisible()` measures head rate once the duel is running, not first-shot precision. Accuracy is not distorted the same way — excluding fire aimed at nobody is exactly the intent there.

**Consistency with Pass 3's weapon hits.** The damage loop repeats the same filters (attacker known; team damage skipped via `AttackerTeam == VictimTeam`), so `HitsVisible ≤ Hits` always holds.

**Degenerate inputs.** With no `ViewSamples` (data paths that carry no samples) shots are still counted and the visible counters stay 0, so callers can tell "all blind" from "not measured". Weapons fired without ever landing a hit still produce a weapon row.

## Pass 19 — Round context (resources, spacing, timing)

**Input:** `raw.ViewSamples`, `raw.Kills`, `raw.Damages`, `raw.Rounds`
**Output:** `GunSamples`, `GunSamplesRifle`, `GunSamplesSniper`, `PackDistAvgM`, `FirstContactSec`, `DeathSec` on `[]PlayerRoundStats`.

The denominator axes for the swing metrics: what the round *gave* the player, so their output can be read against it. One combined pass — resource share, pack distance and contact timing all share the same per-(player, round) grouping, freeze-end gate and alive filter.

**Resource share.** One walk over `ViewSamples`, skipping `HP == 0` and pre-freeze-end ticks. Every qualifying sample increments `GunSamples`; classification uses `swing.WeaponClass` on the sample's active weapon — deliberately NOT the FHHS `weaponBucket`, which has no SMG class and splits rifles. Rifle-class and sniper-class samples get their own counters; "good gun %" is their sum over the total. Counts, not percentages, so they aggregate across rounds and demos.

**Pack distance.** Same walk groups team-known samples by `(round, tick)` — the emitter writes all alive players in the same frame, so exact tick equality is the correct join. Per tick, each player's distance to the *nearest* alive teammate (squared-distance comparison, one `Sqrt` at the end) accumulates into a per-round mean in meters. A sole survivor contributes nothing: "infinitely far from the pack" would poison the average. `PackDistAvgM = -1` when no tick qualified.

**Contact and death timing.** From the kill and damage logs, not samples: the earliest tick per (player, round) at which the player killed, died, dealt or received enemy damage, as seconds after `FreezeEndTick` (freeze-time events clamp to 0). Suicides and same-team events are not enemy contact — but a teamkill victim's `DeathSec` still records. `-1` = no contact / survived.

**Degenerate inputs.** Rounds with no samples still get valid timing (it comes from events); rounds absent from the result entirely are patched to `-1/-1/-1` with 0 gun samples, so pre-backfill rows and unmeasured rounds are distinguishable from real zeros. Consumers must filter (`gun_samples > 0`, `>= 0`) before averaging — `internal/storage/context_queries.go` does.
