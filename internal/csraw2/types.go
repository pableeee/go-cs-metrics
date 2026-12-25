package csraw2

// Header is the top-level metadata for one converted match. Serialised as
// header.json inside the .csraw2.tar archive. All time fields are RFC 3339;
// match_date is the calendar date in YYYY-MM-DD.
type Header struct {
	CSRawVersion       int    `json:"csraw_version"`
	CSRawSchemaVersion string `json:"csraw_schema_version"`
	CS2ProtocolVersion int    `json:"cs2_protocol_version,omitempty"`
	Writer             string `json:"writer"`
	DemoinfocsVersion  string `json:"writer_demoinfocs_version,omitempty"`

	DemoHash           string `json:"demo_hash"`
	// Truncated: el demo terminó sin stop-marker (ErrUnexpectedEndOfDemo)
	// pero con >=13 rounds parseados — típico del GOTV de qualifiers. Los
	// rounds presentes son válidos; el score final puede estar incompleto.
	Truncated          bool   `json:"truncated,omitempty"`
	QuickHash          string `json:"quick_hash,omitempty"`
	SourceDemSizeBytes int64  `json:"source_dem_size_bytes,omitempty"`
	SourceDemMtime     string `json:"source_dem_mtime,omitempty"`

	Tier      string  `json:"tier"`
	MatchType string  `json:"match_type"`
	Map       string  `json:"map"`
	Tickrate  float64 `json:"tickrate"`
	MatchDate string  `json:"match_date"`

	Sampling Sampling `json:"sampling"`

	Players []Player `json:"players"`
	Rounds  []Round  `json:"rounds"`

	// WeaponTable maps the uint8 weapon_id used in event/sample rows to a
	// stable lowercase weapon name. Keys are stringified ids ("0", "1", ...)
	// so the JSON object is portable; readers parse them back to uint8.
	WeaponTable map[string]string `json:"weapon_table"`

	// PlaceTable maps the uint8 place_id used in kill / damage / grenade
	// throw / sample rows to the engine's Valve place name (the player
	// pawn's m_szLastPlaceName, e.g. "BombsiteA", "TopofMid"). Keys are
	// stringified ids like WeaponTable. Id 0 (PlaceUnknown) is reserved for
	// "no place" and never appears as a key. Absent on archives older than
	// schema 2.5.0, where every place_id column reads as 0. (Schema 2.5.0)
	PlaceTable map[string]string `json:"place_table,omitempty"`
}

// Sampling captures the rules under which player_samples and
// projectile_samples were emitted, so future readers know exactly what
// resolution is available without inspecting the parquet contents.
type Sampling struct {
	BaselineHz             int  `json:"baseline_hz"`
	EventWindowHz          int  `json:"event_window_hz"`
	EventWindowRadiusTicks int  `json:"event_window_radius_ticks"`
	FreezeTimeSampled      bool `json:"freeze_time_sampled"`
	ProjectileHz           int  `json:"projectile_hz"`
}

// Player is a static identity row. Slot is 0..9 and matches the
// player_slot column used in every event and sample row.
type Player struct {
	Slot         uint8  `json:"slot"`
	SteamID      string `json:"steam_id"` // string to avoid JS uint64 precision loss
	Name         string `json:"name"`
	StartingTeam string `json:"starting_team"` // "T" | "CT"
	IsBot        bool   `json:"is_bot,omitempty"`

	// Matchmaking rank as carried by the player controller (last non-zero
	// value seen during the match). RankType: 11 = Premier rating,
	// 12 = Competitive per-map skill group, 0 = hidden/none. Empty on pro
	// GOTV demos and on archives older than schema 2.5.0.
	Rank            int `json:"rank,omitempty"`
	RankType        int `json:"rank_type,omitempty"`
	CompetitiveWins int `json:"competitive_wins,omitempty"`
	// End-of-match rank change (events.RankUpdate). RankUpdated tells a
	// genuine 0 → 0 update apart from no update at all. (Schema 2.5.0)
	RankUpdated bool `json:"rank_updated,omitempty"`
	RankOld     int  `json:"rank_old,omitempty"`
	RankNew     int  `json:"rank_new,omitempty"`
}

// Round is the metadata for one round.
type Round struct {
	N             int    `json:"n"`
	StartTick     int    `json:"start_tick"`
	FreezeEndTick int    `json:"freeze_end_tick"`
	FirstKillTick int    `json:"first_kill_tick,omitempty"`
	BombPlantTick int    `json:"bomb_plant_tick"` // 0 if no plant
	EndTick       int    `json:"end_tick"`
	Winner        string `json:"winner"`               // "T" | "CT" | "DRAW"
	WinReason     string `json:"win_reason,omitempty"` // engine reason string
	CTScoreAfter  int    `json:"ct_score_after"`
	TScoreAfter   int    `json:"t_score_after"`
	Phase         string `json:"phase"` // "regulation" | "ot1" | "ot2" | …

	// PlayersAtEnd is the slot list of players that demoinfocs's
	// Participants().Playing() set returned at the moment events.RoundEnd
	// fired. This is the engine-truth answer to "who played this round",
	// independent of whether the player was alive at end. Consumers gating
	// per-round inclusion (e.g. RoundsPlayed) should iterate this list
	// rather than scanning samples — a mid-round disconnect leaves stale
	// samples behind but is correctly absent from this list. (Schema 2.2.0)
	PlayersAtEnd []uint8 `json:"players_at_end,omitempty"`
}

// ── Event row types ─────────────────────────────────────────────────────────
// Each event type lives in its own parquet stream inside the archive. Most
// position columns are int16 in Hammer units (1u ≈ 1.905 cm); the two pairs
// fed into the duel engine's distance computation — Damage.VictimPos and
// WeaponFire.Pos — are float32 instead so that duels at exact distance-bin
// boundaries (5/10/15/20/30 m) classify identically to v1's raw-float path.
// View angles are int16 quantised to 1/100° except for the four fields fed
// into the duel engine's pre-shot correction calc — WeaponFire.YawDeg/
// PitchDeg and FirstSight.ObserverYawDeg/ObserverPitchDeg — which are
// float32 so PctCorrectionUnder2Deg classifies identically to v1 at the
// 2° boundary. (Schema 2.4.0)
// Velocities are int16 in u/s.

// Kill is one row per kill event.
type Kill struct {
	Tick                      int32  `parquet:"tick"`
	Round                     int16  `parquet:"round"`
	KillerSlot                int8   `parquet:"killer_slot"` // -1 = world / suicide
	VictimSlot                uint8  `parquet:"victim_slot"`
	AssisterSlot              int8   `parquet:"assister_slot"` // -1 = none
	WeaponID                  uint8  `parquet:"weapon_id"`
	IsHeadshot                bool   `parquet:"is_headshot"`
	IsWallbang                bool   `parquet:"is_wallbang"`
	PenetratedCount           uint8  `parquet:"penetrated_count"`
	IsNoScope                 bool   `parquet:"is_no_scope"`
	IsThroughSmoke            bool   `parquet:"is_through_smoke"`
	IsAttackerBlind           bool   `parquet:"is_attacker_blind"`
	FlashAssist               bool   `parquet:"flash_assist"`
	AssistedFlashAttackerSlot int8   `parquet:"assisted_flash_attacker_slot"`
	NearbyVictimTeammates     uint8  `parquet:"nearby_victim_teammates"`
	KillerPosX                int16  `parquet:"killer_pos_x"`
	KillerPosY                int16  `parquet:"killer_pos_y"`
	KillerPosZ                int16  `parquet:"killer_pos_z"`
	VictimPosX                int16  `parquet:"victim_pos_x"`
	VictimPosY                int16  `parquet:"victim_pos_y"`
	VictimPosZ                int16  `parquet:"victim_pos_z"`
	KillerYawDeg              int16  `parquet:"killer_yaw_deg"`
	KillerPitchDeg            int16  `parquet:"killer_pitch_deg"`
	VictimYawDeg              int16  `parquet:"victim_yaw_deg"`
	VictimPitchDeg            int16  `parquet:"victim_pitch_deg"`
	VictimViewDistance        uint16 `parquet:"victim_view_distance"`
	KillerActiveWeaponID      uint8  `parquet:"killer_active_weapon_id"`
	// Place ids (index into Header.PlaceTable) of killer and victim at the
	// kill tick. 0 = unknown / world killer / pre-2.5.0 archive. (Schema 2.5.0)
	KillerPlaceID uint8 `parquet:"killer_place_id"`
	VictimPlaceID uint8 `parquet:"victim_place_id"`
	// Exact killer / victim state at the kill tick (PlayerSample is only
	// 16 Hz). Flags use the PlayerSample bitfield (alive, scoped, ducking,
	// walking, in-air, blind, ...); all zero for a world killer and on
	// pre-2.5.0 archives. VictimActiveWeaponID is what the victim held when
	// they died (0 = unknown; before 2.7.0 it could also be a real weapon). (Schema 2.5.0)
	KillerHP               uint8  `parquet:"killer_hp"`
	KillerFlags            uint16 `parquet:"killer_flags"`
	VictimFlags            uint16 `parquet:"victim_flags"`
	VictimActiveWeaponID   uint8  `parquet:"victim_active_weapon_id"`
	VictimFlashRemainingMS uint16 `parquet:"victim_flash_remaining_ms"`
}

// Damage is one row per player_hurt event.
type Damage struct {
	Tick            int32  `parquet:"tick"`
	Round           int16  `parquet:"round"`
	AttackerSlot    int8   `parquet:"attacker_slot"` // -1 = world / fall damage
	VictimSlot      uint8  `parquet:"victim_slot"`
	WeaponID        uint8  `parquet:"weapon_id"`
	HealthDamage    uint16 `parquet:"health_damage"`
	ArmorDamage     uint16 `parquet:"armor_damage"`
	PreDamageHP     uint8  `parquet:"pre_damage_hp"`
	PreDamageArmor  uint8  `parquet:"pre_damage_armor"`
	PostDamageHP    uint8  `parquet:"post_damage_hp"`
	PostDamageArmor uint8  `parquet:"post_damage_armor"`
	HitGroup        uint8  `parquet:"hit_group"`
	IsUtility       bool   `parquet:"is_utility"`
	AttackerPosX    int16   `parquet:"attacker_pos_x"`
	AttackerPosY    int16   `parquet:"attacker_pos_y"`
	AttackerPosZ    int16   `parquet:"attacker_pos_z"`
	VictimPosX      float32 `parquet:"victim_pos_x"`
	VictimPosY      float32 `parquet:"victim_pos_y"`
	VictimPosZ      float32 `parquet:"victim_pos_z"`
	// Place ids of attacker and victim at the hurt tick. 0 = unknown /
	// world attacker / pre-2.5.0 archive. (Schema 2.5.0)
	AttackerPlaceID uint8 `parquet:"attacker_place_id"`
	VictimPlaceID   uint8 `parquet:"victim_place_id"`
	// ProjectileID is the thrown grenade that caused this damage: the same id
	// as GrenadeThrow.ProjectileID. Set for HE blasts, molotov/incendiary
	// burns and the ~1 hp impact hits of any grenade; 0 = none / unknown /
	// pre-2.6.0 archive. ProjectileLink says how sure the match is (see the
	// ProjectileLink* constants). (Schema 2.6.0)
	ProjectileID   uint32 `parquet:"projectile_id"`
	ProjectileLink uint8  `parquet:"projectile_link"`
}

// WeaponFire is one row per shot fired (continuous fire = many rows).
type WeaponFire struct {
	Tick          int32   `parquet:"tick"`
	Round         int16   `parquet:"round"`
	ShooterSlot   uint8   `parquet:"shooter_slot"`
	WeaponID      uint8   `parquet:"weapon_id"`
	PosX          float32 `parquet:"pos_x"`
	PosY          float32 `parquet:"pos_y"`
	PosZ          float32 `parquet:"pos_z"`
	YawDeg        float32 `parquet:"yaw_deg"`
	PitchDeg      float32 `parquet:"pitch_deg"`
	VelX          int16   `parquet:"vel_x"`
	VelY          int16 `parquet:"vel_y"`
	VelZ          int16 `parquet:"vel_z"`
	IsScoped      bool  `parquet:"is_scoped"`
	ClipAmmoAfter uint8 `parquet:"clip_ammo_after"`
	IsSilenced    bool  `parquet:"is_silenced"`
	RecoilIndex   uint8 `parquet:"recoil_index"`
}

// Flash is one row per effective flash (positive duration).
type Flash struct {
	Tick               int32  `parquet:"tick"`
	Round              int16  `parquet:"round"`
	AttackerSlot       uint8  `parquet:"attacker_slot"`
	VictimSlot         uint8  `parquet:"victim_slot"`
	FlashDurationMS    uint16 `parquet:"flash_duration_ms"`
	VictimPosX         int16  `parquet:"victim_pos_x"`
	VictimPosY         int16  `parquet:"victim_pos_y"`
	VictimPosZ         int16  `parquet:"victim_pos_z"`
	VictimYawDeg       int16  `parquet:"victim_yaw_deg"`
	VictimPitchDeg     int16  `parquet:"victim_pitch_deg"`
	// VictimThroughSmoke: the straight line from the flash to the victim's
	// eyes crosses the core of an opaque smoke. Smoke only, walls are not
	// considered. Always false before schema 2.6.0.
	VictimThroughSmoke bool `parquet:"victim_through_smoke"`
}

// FirstSight is one row per crosshair-placement event.
type FirstSight struct {
	Tick              int32 `parquet:"tick"`
	Round             int16 `parquet:"round"`
	ObserverSlot      uint8 `parquet:"observer_slot"`
	EnemySlot         uint8 `parquet:"enemy_slot"`
	AngleDeg          int16 `parquet:"angle_deg"`
	PitchDeg          int16 `parquet:"pitch_deg"`
	YawDeg            int16 `parquet:"yaw_deg"`
	ObserverPitchDeg  float32 `parquet:"observer_pitch_deg"`
	ObserverYawDeg    float32 `parquet:"observer_yaw_deg"`
	ObserverPosX      int16 `parquet:"observer_pos_x"`
	ObserverPosY      int16 `parquet:"observer_pos_y"`
	ObserverPosZ      int16 `parquet:"observer_pos_z"`
	EnemyPosX         int16 `parquet:"enemy_pos_x"`
	EnemyPosY         int16 `parquet:"enemy_pos_y"`
	EnemyPosZ         int16 `parquet:"enemy_pos_z"`
	WasAlreadyVisible bool  `parquet:"was_already_visible"`
}

// GrenadeThrow is one row per grenade throw. ProjectileID joins to the
// matching GrenadeDetonate row and to ProjectileSample rows during flight.
type GrenadeThrow struct {
	Tick          int32  `parquet:"tick"`
	Round         int16  `parquet:"round"`
	ThrowerSlot   uint8  `parquet:"thrower_slot"`
	GrenadeType   uint8  `parquet:"grenade_type"`
	ThrowPosX     int16  `parquet:"throw_pos_x"`
	ThrowPosY     int16  `parquet:"throw_pos_y"`
	ThrowPosZ     int16  `parquet:"throw_pos_z"`
	ThrowYawDeg   int16  `parquet:"throw_yaw_deg"`
	ThrowPitchDeg int16  `parquet:"throw_pitch_deg"`
	ThrowVelX     int16  `parquet:"throw_vel_x"`
	ThrowVelY     int16  `parquet:"throw_vel_y"`
	ThrowVelZ     int16  `parquet:"throw_vel_z"`
	IsJumpThrow   bool   `parquet:"is_jumpthrow"`
	ProjectileID  uint32 `parquet:"projectile_id"`
	// Place id of the thrower at the throw tick. 0 = unknown / pre-2.5.0.
	// (Schema 2.5.0)
	ThrowerPlaceID uint8 `parquet:"thrower_place_id"`
}

// GrenadeDetonate is one row per smoke pop / HE detonate / flash detonate /
// molotov ignition. ProjectileID is 0 on molotov rows (the engine event only
// names the fire entity); use Inferno.ProjectileID for those.
type GrenadeDetonate struct {
	Tick         int32  `parquet:"tick"`
	Round        int16  `parquet:"round"`
	ProjectileID uint32 `parquet:"projectile_id"`
	GrenadeType  uint8  `parquet:"grenade_type"`
	PosX         int16  `parquet:"pos_x"`
	PosY         int16  `parquet:"pos_y"`
	PosZ         int16  `parquet:"pos_z"`
}

// BombAction covers plant_begin, plant_complete, defuse_begin,
// defuse_complete, and explode events. Site is BombSiteNA for explode rows.
type BombAction struct {
	Tick       int32 `parquet:"tick"`
	Round      int16 `parquet:"round"`
	Action     uint8 `parquet:"action"`
	PlayerSlot int8  `parquet:"player_slot"` // -1 for explode
	PosX       int16 `parquet:"pos_x"`
	PosY       int16 `parquet:"pos_y"`
	PosZ       int16 `parquet:"pos_z"`
	Site       uint8 `parquet:"site"`
	HadKit     bool  `parquet:"had_kit"`
}

// ItemPickup is one row per pickup of a weapon, kit, armor, grenade, or
// dropped C4.
type ItemPickup struct {
	Tick       int32 `parquet:"tick"`
	Round      int16 `parquet:"round"`
	PlayerSlot uint8 `parquet:"player_slot"`
	ItemID     uint8 `parquet:"item_id"` // weapon_id or special id
	PosX       int16 `parquet:"pos_x"`
	PosY       int16 `parquet:"pos_y"`
	PosZ       int16 `parquet:"pos_z"`
	FromSlot   int8  `parquet:"from_slot"` // -1 = floor / spawn
}

// ItemDrop is one row per item drop (death drop, manual drop, c4 drop).
type ItemDrop struct {
	Tick       int32 `parquet:"tick"`
	Round      int16 `parquet:"round"`
	PlayerSlot uint8 `parquet:"player_slot"`
	ItemID     uint8 `parquet:"item_id"`
	PosX       int16 `parquet:"pos_x"`
	PosY       int16 `parquet:"pos_y"`
	PosZ       int16 `parquet:"pos_z"`
}

// EquipChange is one row per active-weapon switch.
type EquipChange struct {
	Tick         int32 `parquet:"tick"`
	Round        int16 `parquet:"round"`
	PlayerSlot   uint8 `parquet:"player_slot"`
	WeaponID     uint8 `parquet:"weapon_id"`
	PrevWeaponID uint8 `parquet:"prev_weapon_id"`
}

// ChatCommand is one row per chat / radio command.
type ChatCommand struct {
	Tick       int32  `parquet:"tick"`
	Round      int16  `parquet:"round"`
	PlayerSlot uint8  `parquet:"player_slot"`
	Text       string `parquet:"text"`
	IsTeamOnly bool   `parquet:"is_team_only"`
}

// PlayerSample is one tick-sampled state row for one player.
// Sampling rules and tier definitions are documented in the spec.
type PlayerSample struct {
	Tick                 int32  `parquet:"tick"`
	Round                int16  `parquet:"round"`
	PlayerSlot           uint8  `parquet:"player_slot"`
	DensityTier          uint8  `parquet:"density_tier"`
	Team                 uint8  `parquet:"team"`
	PosX                 int16  `parquet:"pos_x"`
	PosY                 int16  `parquet:"pos_y"`
	PosZ                 int16  `parquet:"pos_z"`
	YawDeg               int16  `parquet:"yaw_deg"`
	PitchDeg             int16  `parquet:"pitch_deg"`
	VelX                 int16  `parquet:"vel_x"`
	VelY                 int16  `parquet:"vel_y"`
	VelZ                 int16  `parquet:"vel_z"`
	HP                   uint8  `parquet:"hp"`
	Armor                uint8  `parquet:"armor"`
	Flags                uint16 `parquet:"flags"`
	ActiveWeaponID       uint8  `parquet:"active_weapon_id"`
	ClipAmmo             uint8  `parquet:"clip_ammo"`
	ReserveAmmo          uint16 `parquet:"reserve_ammo"`
	FlashRemainingMS     uint16 `parquet:"flash_remaining_ms"`
	Money                uint16 `parquet:"money"`
	EquipValue           uint16 `parquet:"equip_value"`
	VisibleEnemiesMask   uint16 `parquet:"visible_enemies_mask"`
	LastShotTickOffset   uint8  `parquet:"last_shot_tick_offset"`
	LastDamageTickOffset uint8  `parquet:"last_damage_tick_offset"`
	// PlaceID is the player's current place (index into Header.PlaceTable).
	// 0 = unknown / pre-2.5.0 archive. (Schema 2.5.0)
	PlaceID uint8 `parquet:"place_id"`
	// MoneySpentRound is the controller's m_iCashSpentThisRound (refunds
	// reduce it). 0 on pre-2.5.0 archives. (Schema 2.5.0)
	MoneySpentRound uint16 `parquet:"money_spent_round"`
}

// ProjectileSample is one tick-sampled state row for an in-flight grenade
// or the bomb. FuseRemainingMS is -1 when N/A; DefuseProgressPct is 0 unless
// Kind=ProjectileKindBomb and Subtype=BombStateDefusing.
type ProjectileSample struct {
	Tick              int32  `parquet:"tick"`
	Round             int16  `parquet:"round"`
	ProjectileID      uint32 `parquet:"projectile_id"`
	Kind              uint8  `parquet:"kind"`
	Subtype           uint8  `parquet:"subtype"`
	OwnerSlot         int8   `parquet:"owner_slot"`
	PosX              int16  `parquet:"pos_x"`
	PosY              int16  `parquet:"pos_y"`
	PosZ              int16  `parquet:"pos_z"`
	VelX              int16  `parquet:"vel_x"`
	VelY              int16  `parquet:"vel_y"`
	VelZ              int16  `parquet:"vel_z"`
	FuseRemainingMS   int16  `parquet:"fuse_remaining_ms"`
	DefuseProgressPct uint8  `parquet:"defuse_progress_pct"`
}

// InventoryItem is one item held by one player at one snapshot moment
// (see the Inventory* reason constants). A snapshot is the set of rows
// sharing (tick, player_slot, reason); a player holding nothing emits no
// rows. Items come from the engine inventory (weapons, grenades, knife, C4,
// taser); defuse kit and armor are not inventory entities in CS2, so they
// are synthesised as rows for the "Defuse Kit", "Kevlar Vest" or
// "Kevlar + Helmet" weapon_table entries. Count is the number of units held
// (2 for a double flashbang), 1 otherwise. ClipAmmo is 0 for grenades and
// equipment. Reserve ammo is deliberately not recorded: demoinfocs v5's
// Equipment.AmmoReserve() returns implausible values on CS2 demos (the
// same defect affects PlayerSample.ReserveAmmo). The stream is absent on archives older than
// schema 2.5.0. (Schema 2.5.0)
type InventoryItem struct {
	Tick        int32  `parquet:"tick"`
	Round       int16  `parquet:"round"`
	PlayerSlot  uint8  `parquet:"player_slot"`
	Reason      uint8  `parquet:"reason"`
	WeaponID    uint8  `parquet:"weapon_id"`
	Count       uint8  `parquet:"count"`
	ClipAmmo    uint8  `parquet:"clip_ammo"`
}

// Inferno is one row per molotov/incendiary fire on the ground. Tick is the
// ignition tick and EndTick the first tick with no flame burning, whatever
// put it out (burn-out, smoke, round reset, end of demo). FireCount is the
// number of InfernoFire rows, i.e. flames that ever burned. (Schema 2.6.0)
type Inferno struct {
	Tick         int32  `parquet:"tick"`
	Round        int16  `parquet:"round"`
	InfernoID    uint32 `parquet:"inferno_id"`    // 1-based, unique within the match
	ProjectileID uint32 `parquet:"projectile_id"` // joins GrenadeThrow; 0 = unknown
	ThrowerSlot  int8   `parquet:"thrower_slot"`  // -1 = unknown
	IsIncendiary bool   `parquet:"is_incendiary"` // CT incendiary; false = T molotov
	EndTick      int32  `parquet:"end_tick"`
	PosX         int16  `parquet:"pos_x"`
	PosY         int16  `parquet:"pos_y"`
	PosZ         int16  `parquet:"pos_z"`
	FireCount    uint8  `parquet:"fire_count"`
}

// InfernoFire is one flame of an Inferno: where it burned and for how long.
// Flames do not move, so an inferno's burning area at tick t is the set of
// its flames with Tick <= t < EndTick. (Schema 2.6.0)
type InfernoFire struct {
	Tick      int32  `parquet:"tick"`
	Round     int16  `parquet:"round"`
	InfernoID uint32 `parquet:"inferno_id"`
	EndTick   int32  `parquet:"end_tick"`
	PosX      int16  `parquet:"pos_x"`
	PosY      int16  `parquet:"pos_y"`
	PosZ      int16  `parquet:"pos_z"`
}

// Match aggregates everything that goes into one .csraw2.tar archive.
// All slices may be nil/empty; the writer still emits a parquet file with
// the schema for each stream so readers always see a consistent layout.
type Match struct {
	Header             Header
	Kills              []Kill
	Damages            []Damage
	WeaponFires        []WeaponFire
	Flashes            []Flash
	FirstSights        []FirstSight
	GrenadeThrows      []GrenadeThrow
	GrenadeDetonations []GrenadeDetonate
	BombActions        []BombAction
	ItemPickups        []ItemPickup
	ItemDrops          []ItemDrop
	EquipChanges       []EquipChange
	ChatCommands       []ChatCommand
	PlayerSamples      []PlayerSample
	ProjectileSamples  []ProjectileSample
	Inventory          []InventoryItem // schema 2.5.0; nil on older archives
	Infernos           []Inferno       // schema 2.6.0; nil on older archives
	InfernoFires       []InfernoFire   // schema 2.6.0; nil on older archives
}
