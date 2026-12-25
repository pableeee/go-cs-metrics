CREATE TABLE IF NOT EXISTS demos (
    hash        TEXT PRIMARY KEY,
    map_name    TEXT NOT NULL,
    match_date  TEXT NOT NULL,
    match_type  TEXT NOT NULL,
    tickrate    REAL NOT NULL,
    ct_score    INTEGER NOT NULL DEFAULT 0,
    t_score     INTEGER NOT NULL DEFAULT 0,
    tier        TEXT NOT NULL DEFAULT '',
    is_baseline INTEGER NOT NULL DEFAULT 0,
    event_id    TEXT NOT NULL DEFAULT '',
    quick_hash  TEXT,
    incomplete  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS player_match_stats (
    demo_hash       TEXT NOT NULL REFERENCES demos(hash),
    steam_id        TEXT NOT NULL,
    name            TEXT NOT NULL,
    team            TEXT NOT NULL,
    kills           INTEGER NOT NULL DEFAULT 0,
    assists         INTEGER NOT NULL DEFAULT 0,
    deaths          INTEGER NOT NULL DEFAULT 0,
    headshot_kills  INTEGER NOT NULL DEFAULT 0,
    flash_assists   INTEGER NOT NULL DEFAULT 0,
    -- total_damage / utility_damage: HLTV-style damage — capped at the
    -- victim's remaining HP and excluding team/self damage (fix 2026-07).
    -- Rows ingested before the fix summed raw PlayerHurt HealthDamage and
    -- carry ADR inflated ~20-60% until the demo is re-parsed.
    total_damage    INTEGER NOT NULL DEFAULT 0,
    utility_damage  INTEGER NOT NULL DEFAULT 0,
    rounds_played   INTEGER NOT NULL DEFAULT 0,
    opening_kills   INTEGER NOT NULL DEFAULT 0,
    opening_deaths  INTEGER NOT NULL DEFAULT 0,
    trade_kills     INTEGER NOT NULL DEFAULT 0,
    trade_deaths    INTEGER NOT NULL DEFAULT 0,
    kast_rounds           INTEGER NOT NULL DEFAULT 0,
    unused_utility        INTEGER NOT NULL DEFAULT 0,
    crosshair_encounters  INTEGER NOT NULL DEFAULT 0,
    crosshair_median_deg  REAL    NOT NULL DEFAULT 0,
    crosshair_pct_under5  REAL    NOT NULL DEFAULT 0,
    crosshair_median_pitch_deg REAL NOT NULL DEFAULT 0,
    crosshair_median_yaw_deg   REAL NOT NULL DEFAULT 0,
    duel_wins               INTEGER NOT NULL DEFAULT 0,
    duel_losses             INTEGER NOT NULL DEFAULT 0,
    median_exposure_win_ms  REAL    NOT NULL DEFAULT 0,
    median_exposure_loss_ms REAL    NOT NULL DEFAULT 0,
    median_hits_to_kill     REAL    NOT NULL DEFAULT 0,
    first_hit_hs_rate       REAL    NOT NULL DEFAULT 0,
    median_correction_deg      REAL NOT NULL DEFAULT 0,
    pct_correction_under2_deg  REAL NOT NULL DEFAULT 0,
    awp_deaths          INTEGER NOT NULL DEFAULT 0,
    awp_deaths_dry      INTEGER NOT NULL DEFAULT 0,
    awp_deaths_repeek   INTEGER NOT NULL DEFAULT 0,
    awp_deaths_isolated INTEGER NOT NULL DEFAULT 0,
    effective_flashes INTEGER NOT NULL DEFAULT 0,
    role                  TEXT    NOT NULL DEFAULT 'Rifler',
    median_ttk_ms         REAL    NOT NULL DEFAULT 0,
    median_ttd_ms         REAL    NOT NULL DEFAULT 0,
    one_tap_kills         INTEGER NOT NULL DEFAULT 0,
    counter_strafe_pct    REAL    NOT NULL DEFAULT 0,
    saved_by_teammate         INTEGER NOT NULL DEFAULT 0,
    saved_teammate            INTEGER NOT NULL DEFAULT 0,
    assisted_kills            INTEGER NOT NULL DEFAULT 0,
    hltv_flash_assists        INTEGER NOT NULL DEFAULT 0,
    alive_seconds_total       REAL    NOT NULL DEFAULT 0,
    last_alive_server_rounds  INTEGER NOT NULL DEFAULT 0,
    scan_ooc_seconds          REAL    NOT NULL DEFAULT 0,
    scan_dwell_pct            REAL    NOT NULL DEFAULT 0,
    scan_reversals_per_min    REAL    NOT NULL DEFAULT 0,
    scan_avg_yaw_deg_per_sec  REAL    NOT NULL DEFAULT 0,
    UNIQUE(demo_hash, steam_id)
);

CREATE TABLE IF NOT EXISTS player_round_stats (
    demo_hash       TEXT NOT NULL REFERENCES demos(hash),
    steam_id        TEXT NOT NULL,
    round_number    INTEGER NOT NULL,
    team            TEXT NOT NULL,
    got_kill        INTEGER NOT NULL DEFAULT 0,
    got_assist      INTEGER NOT NULL DEFAULT 0,
    survived        INTEGER NOT NULL DEFAULT 0,
    was_traded      INTEGER NOT NULL DEFAULT 0,
    kast_earned     INTEGER NOT NULL DEFAULT 0,
    is_opening_kill  INTEGER NOT NULL DEFAULT 0,
    is_opening_death INTEGER NOT NULL DEFAULT 0,
    is_trade_kill    INTEGER NOT NULL DEFAULT 0,
    is_trade_death   INTEGER NOT NULL DEFAULT 0,
    kills           INTEGER NOT NULL DEFAULT 0,
    assists         INTEGER NOT NULL DEFAULT 0,
    damage          INTEGER NOT NULL DEFAULT 0,
    unused_utility  INTEGER NOT NULL DEFAULT 0,
    buy_type        TEXT    NOT NULL DEFAULT 'eco',
    is_post_plant      INTEGER NOT NULL DEFAULT 0,
    is_in_clutch       INTEGER NOT NULL DEFAULT 0,
    clutch_enemy_count INTEGER NOT NULL DEFAULT 0,
    scan_ooc_seconds         REAL    NOT NULL DEFAULT 0,
    scan_dwell_pct           REAL    NOT NULL DEFAULT 0,
    scan_reversals           INTEGER NOT NULL DEFAULT 0,
    scan_avg_yaw_deg_per_sec REAL    NOT NULL DEFAULT 0,
    gun_samples        INTEGER NOT NULL DEFAULT 0,
    gun_samples_rifle  INTEGER NOT NULL DEFAULT 0,
    gun_samples_sniper INTEGER NOT NULL DEFAULT 0,
    pack_dist_avg_m    REAL    NOT NULL DEFAULT -1,
    first_contact_sec  REAL    NOT NULL DEFAULT -1,
    death_sec          REAL    NOT NULL DEFAULT -1,
    UNIQUE(demo_hash, steam_id, round_number)
);

CREATE TABLE IF NOT EXISTS player_weapon_stats (
    demo_hash      TEXT NOT NULL REFERENCES demos(hash),
    steam_id       TEXT NOT NULL,
    weapon         TEXT NOT NULL,
    kills          INTEGER NOT NULL DEFAULT 0,
    headshot_kills INTEGER NOT NULL DEFAULT 0,
    assists        INTEGER NOT NULL DEFAULT 0,
    deaths         INTEGER NOT NULL DEFAULT 0,
    damage         INTEGER NOT NULL DEFAULT 0,
    hits           INTEGER NOT NULL DEFAULT 0,
    -- Shot accounting (Pass 18). *_visible are the subset taken with an
    -- enemy in the spotted mask; the complement is blind fire (smoke spam,
    -- prefire, wallbangs). head_hits counts head-hitbox hits, lethal or not.
    shots_fired       INTEGER NOT NULL DEFAULT 0,
    shots_visible     INTEGER NOT NULL DEFAULT 0,
    hits_visible      INTEGER NOT NULL DEFAULT 0,
    head_hits         INTEGER NOT NULL DEFAULT 0,
    head_hits_visible INTEGER NOT NULL DEFAULT 0,
    UNIQUE(demo_hash, steam_id, weapon)
);

CREATE TABLE IF NOT EXISTS player_duel_segments (
    demo_hash          TEXT NOT NULL REFERENCES demos(hash),
    steam_id           TEXT NOT NULL,
    -- Round the duels in this segment happened in. Join player_round_stats on
    -- (demo_hash, steam_id, round_number) to slice FHHS by side / buy type /
    -- post-plant. -1 = written before the round dimension existed.
    round_number       INTEGER NOT NULL DEFAULT -1,
    weapon_bucket      TEXT NOT NULL,
    distance_bin       TEXT NOT NULL,
    duel_count         INTEGER NOT NULL DEFAULT 0,
    first_hit_count    INTEGER NOT NULL DEFAULT 0,
    first_hit_hs_count INTEGER NOT NULL DEFAULT 0,
    median_corr_deg    REAL    NOT NULL DEFAULT 0,
    median_sight_deg   REAL    NOT NULL DEFAULT 0,
    median_expo_win_ms REAL    NOT NULL DEFAULT 0,
    -- ms from the enemy becoming visible to the player's first shot in the duel.
    median_shot_delay_ms REAL  NOT NULL DEFAULT 0,
    UNIQUE(demo_hash, steam_id, round_number, weapon_bucket, distance_bin)
);

-- Per-death events. One row per kill with position, weapon, victim yaw, and
-- derived tactical context (was_flashed, was_traded, is_opening_death,
-- round_phase). Used for death heatmaps, "how do I die" analytics, and meta
-- tracking. map_name and match_date are denormalized for fast meta queries.
CREATE TABLE IF NOT EXISTS player_death_events (
    demo_hash        TEXT NOT NULL REFERENCES demos(hash),
    match_date       TEXT NOT NULL,
    map_name         TEXT NOT NULL,
    round_number     INTEGER NOT NULL,
    tick             INTEGER NOT NULL,
    victim_id        TEXT NOT NULL,
    victim_team      TEXT NOT NULL,
    killer_id        TEXT NOT NULL,
    killer_team      TEXT NOT NULL,
    weapon           TEXT NOT NULL,
    is_headshot      INTEGER NOT NULL DEFAULT 0,
    victim_x         REAL NOT NULL,
    victim_y         REAL NOT NULL,
    victim_z         REAL NOT NULL,
    killer_x         REAL NOT NULL,
    killer_y         REAL NOT NULL,
    killer_z         REAL NOT NULL,
    victim_yaw       REAL NOT NULL,
    distance_m       REAL NOT NULL,
    was_flashed      INTEGER NOT NULL DEFAULT 0,
    was_traded       INTEGER NOT NULL DEFAULT 0,
    is_opening_death INTEGER NOT NULL DEFAULT 0,
    round_phase      TEXT NOT NULL,
    -- Duel context: tick each party first spotted the other this round (-1 =
    -- never). The difference is the first-sight advantage. bomb_planted is the
    -- plant state at the kill tick (round_phase reports 'pistol' on rounds 1
    -- and 13 even after a plant, so it cannot be used for this).
    killer_sight_tick INTEGER NOT NULL DEFAULT -1,
    victim_sight_tick INTEGER NOT NULL DEFAULT -1,
    bomb_planted      INTEGER NOT NULL DEFAULT 0
);

-- Per-flash events. One row per PlayerFlashed event (victim-scoped, so a
-- single flash that blinds 3 enemies produces 3 rows). blind_angle_deg is the
-- angle between the victim's view vector and the vector from victim to flash
-- explosion (0 = looking directly at flash, 180 = facing away). Flashes whose
-- matching grenade event is missing emit blind_angle_deg=180 and flash pos 0.
-- map_name and match_date are denormalized for fast meta queries.
CREATE TABLE IF NOT EXISTS flash_events (
    demo_hash        TEXT NOT NULL REFERENCES demos(hash),
    match_date       TEXT NOT NULL,
    map_name         TEXT NOT NULL,
    round_number     INTEGER NOT NULL,
    tick             INTEGER NOT NULL,
    thrower_id       TEXT NOT NULL,
    thrower_team     TEXT NOT NULL,
    victim_id        TEXT NOT NULL,
    victim_team      TEXT NOT NULL,
    duration_s       REAL NOT NULL,
    is_team_flash    INTEGER NOT NULL DEFAULT 0,
    victim_x         REAL NOT NULL,
    victim_y         REAL NOT NULL,
    victim_z         REAL NOT NULL,
    victim_yaw       REAL NOT NULL,
    victim_pitch     REAL NOT NULL,
    flash_x          REAL NOT NULL,
    flash_y          REAL NOT NULL,
    flash_z          REAL NOT NULL,
    blind_angle_deg  REAL NOT NULL,
    distance_m       REAL NOT NULL
);

-- Per-grenade throw-to-land events. One row per projectile that completed
-- its flight (smoke/flash/HE/molotov/decoy). Used for lineup clustering, utility
-- usage rates, and meta-tracking over time. map_name and match_date are
-- denormalized from the demos table so meta queries (e.g. "smokes on Mirage in
-- the last 60 days") avoid a JOIN per row.
CREATE TABLE IF NOT EXISTS grenade_events (
    demo_hash      TEXT NOT NULL REFERENCES demos(hash),
    match_date     TEXT NOT NULL,
    map_name       TEXT NOT NULL,
    round_number   INTEGER NOT NULL,
    throw_tick     INTEGER NOT NULL,
    end_tick       INTEGER NOT NULL,
    thrower_id     TEXT NOT NULL,
    thrower_team   TEXT NOT NULL,
    grenade_type   TEXT NOT NULL,
    throw_x REAL NOT NULL,
    throw_y REAL NOT NULL,
    throw_z REAL NOT NULL,
    land_x  REAL NOT NULL,
    land_y  REAL NOT NULL,
    land_z  REAL NOT NULL
);

-- Indexes for common query patterns (safe to apply to existing databases).
CREATE INDEX IF NOT EXISTS idx_demos_match_date       ON demos(match_date);
CREATE INDEX IF NOT EXISTS idx_pms_steam_id           ON player_match_stats(steam_id);
CREATE INDEX IF NOT EXISTS idx_pms_demo_hash          ON player_match_stats(demo_hash);
CREATE INDEX IF NOT EXISTS idx_prs_steam_id           ON player_round_stats(steam_id);
CREATE INDEX IF NOT EXISTS idx_prs_demo_hash          ON player_round_stats(demo_hash);
CREATE INDEX IF NOT EXISTS idx_pds_steam_id           ON player_duel_segments(steam_id);
CREATE INDEX IF NOT EXISTS idx_pds_demo_hash          ON player_duel_segments(demo_hash);
CREATE INDEX IF NOT EXISTS idx_grenades_demo_hash     ON grenade_events(demo_hash);
CREATE INDEX IF NOT EXISTS idx_grenades_thrower       ON grenade_events(thrower_id, match_date);
CREATE INDEX IF NOT EXISTS idx_grenades_meta          ON grenade_events(map_name, grenade_type, match_date);
CREATE INDEX IF NOT EXISTS idx_deaths_demo_hash       ON player_death_events(demo_hash);
CREATE INDEX IF NOT EXISTS idx_deaths_victim          ON player_death_events(victim_id, match_date);
CREATE INDEX IF NOT EXISTS idx_deaths_killer          ON player_death_events(killer_id, match_date);
CREATE INDEX IF NOT EXISTS idx_deaths_meta            ON player_death_events(map_name, match_date);
CREATE INDEX IF NOT EXISTS idx_flashes_demo_hash      ON flash_events(demo_hash);
CREATE INDEX IF NOT EXISTS idx_flashes_thrower        ON flash_events(thrower_id, match_date);
CREATE INDEX IF NOT EXISTS idx_flashes_victim         ON flash_events(victim_id, match_date);
CREATE INDEX IF NOT EXISTS idx_flashes_meta           ON flash_events(map_name, match_date);
