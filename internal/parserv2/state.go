package parserv2

import (
	"strconv"

	common "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	st "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/sendtables"

	"github.com/pableeee/csraw"
)

// firstSightPairKey deduplicates (observer, enemy) pairs within a round
// so each pair only emits a single FirstSight row per round.
type firstSightPairKey struct{ obsSlot, enemySlot uint8 }

// activeProjectile tracks an in-flight grenade projectile so we can emit
// ProjectileSample rows from the frame-walk loop. Cleared on
// GrenadeProjectileDestroy.
type activeProjectile struct {
	projectileID uint32
	grenadeType  uint8
	ownerSlot    int8
	roundNumber  int

	entity    st.Entity
	detonated bool // HE entities linger ~5 s after the blast
}

// state holds everything mutated during a v2 parse — slot assignments,
// weapon-id table, projectile tracking, round-level scratch state, and the
// match being built.
type state struct {
	match *csraw.Match

	// Map name, captured from the CSVCMsg_ServerInfo net message during
	// parsing. v5 removed the public Parser.Header() accessor, so we record
	// it via a net-message handler instead.
	mapName string

	// Previous-frame position and tick per player (keyed by SteamID64),
	// updated at the end of every frame. v5 removed Player.Velocity() and
	// PreviousFramePosition, and the pawn's m_vecVelocity property reads as
	// zero for CS2 players, so velocity is derived from the position delta
	// over the ticks between frames. See velocityBetween.
	prevPos map[uint64]prevPosition

	// Player slot allocation. Slots are assigned in the order players are
	// first seen and remain stable for the rest of the match. A player who
	// disconnects keeps their slot; a fresh joiner gets the next free one.
	slotByID map[uint64]uint8
	nextSlot uint8

	// Weapon table. Built lazily as new EquipmentTypes are observed.
	weaponID   map[common.EquipmentType]uint8
	nextWeapon uint8

	// Sounds (schema 2.9.0, sounds.go): the name of every hash stored so
	// far, "" when unknown; noSounds leaves the stream empty; soundSeen says
	// that the recording carried a sound message.
	soundNames map[uint32]string
	noSounds   bool
	soundSeen  bool

	// Place table. Valve place names (m_szLastPlaceName) are interned to
	// uint8 ids starting at 1; 0 is reserved for "unknown". (Schema 2.5.0)
	placeID   map[string]uint8
	nextPlace int

	// Current weapon held per player slot, used to drive equip_change rows
	// when the active weapon changes.
	currentWeapon map[uint8]uint8

	// Round-scoped state.
	roundNumber       int
	roundStartTick    int
	freezeEndTick     int
	bombPlantTick     int
	firstKillTick     int
	seenFirstSight    map[firstSightPairKey]bool
	// buyTimeEndTick is the tick at which the buy-time-end inventory
	// snapshot is due in the current round; 0 = none pending.
	buyTimeEndTick int

	// Projectile tracking — keyed by demoinfocs entity ID, which is unique
	// for the lifetime of an in-flight projectile (entity IDs are recycled
	// only after the entity is destroyed).
	nextProjectileID  uint32
	activeProjectiles map[int]*activeProjectile

	// Utility tracking (smokes, fires, grenade damage links); see utility.go.
	now           int // tick of the last completed utility update
	smokes        []activeSmoke
	infernos      []*trackedInferno
	nextInfernoID uint32
	fireDestroys  []fireDestroy
	heBlasts      []heBlast
	pendingLinks  []pendingLink

	// Per-player last-event tick (for last_shot_tick_offset / last_damage_tick_offset).
	lastShotTick   map[uint8]int
	lastDamageTick map[uint8]int

	// Sampling parameters.
	tickrate        float64
	baselineEvery   int // ticks between baseline player samples
	projectileEvery int // ticks between projectile samples
}

func newState() *state {
	return &state{
		match:             &csraw.Match{Header: csraw.Header{WeaponTable: map[string]string{}, PlaceTable: map[string]string{}}},
		placeID:           map[string]uint8{},
		nextPlace:         1,
		slotByID:          map[uint64]uint8{},
		weaponID:          map[common.EquipmentType]uint8{},
		nextWeapon:        1, // 0 is reserved for "unknown"
		currentWeapon:     map[uint8]uint8{},
		seenFirstSight:    map[firstSightPairKey]bool{},
		nextProjectileID:  1,
		nextInfernoID:     1,
		activeProjectiles: map[int]*activeProjectile{},
		lastShotTick:      map[uint8]int{},
		lastDamageTick:    map[uint8]int{},
		prevPos:           map[uint64]prevPosition{},
	}
}

// maxPlayerSlots caps slot allocation. The visibility mask is uint16, so
// 16 is the natural ceiling; standard 5v5 matches only ever fill 10 slots
// even with mid-match substitutions reusing prior slots.
const maxPlayerSlots = 16

// slotFor returns a stable uint8 slot index for a steam id, allocating a
// new one (and recording the player in the header roster) on first sight.
// Returns false if we've already exhausted maxPlayerSlots — call sites
// should treat that as "skip this row" rather than panic.
func (s *state) slotFor(p *common.Player) (uint8, bool) {
	if p == nil || p.SteamID64 == 0 {
		return 0, false
	}
	if slot, ok := s.slotByID[p.SteamID64]; ok {
		return slot, true
	}
	if s.nextSlot >= maxPlayerSlots {
		return 0, false
	}
	slot := s.nextSlot
	s.slotByID[p.SteamID64] = slot
	s.nextSlot++

	s.match.Header.Players = append(s.match.Header.Players, csraw.Player{
		Slot:         slot,
		SteamID:      strconv.FormatUint(p.SteamID64, 10),
		Name:         p.Name,
		StartingTeam: teamLabel(p.Team),
		IsBot:        p.IsBot,
	})
	return slot, true
}

// slotForOptional is slotFor's "may be world" variant: returns -1 (as int8)
// when the player is nil or unconnected, otherwise the assigned slot.
func (s *state) slotForOptional(p *common.Player) int8 {
	slot, ok := s.slotFor(p)
	if !ok {
		return -1
	}
	return int8(slot)
}

// weaponIDFor returns the v2 weapon_id for the given equipment type,
// allocating a fresh id (and adding it to the header weapon_table) on
// first sight. EqUnknown maps to 0, which is reserved and never appears in
// the table (before schema 2.7.0 the first weapon seen also got id 0).
func (s *state) weaponIDFor(t common.EquipmentType) uint8 {
	if t == common.EqUnknown {
		return 0
	}
	if id, ok := s.weaponID[t]; ok {
		return id
	}
	id := s.nextWeapon
	s.weaponID[t] = id
	s.nextWeapon++
	s.match.Header.WeaponTable[strconv.FormatUint(uint64(id), 10)] = weaponName(t)
	return id
}

// placeIDFor returns the place id for the player's current Valve place
// name, allocating a fresh id (and adding it to the header place_table) on
// first sight. Returns csraw.PlaceUnknown for a nil/world player, an empty
// name, or once 255 distinct names have been seen.
func (s *state) placeIDFor(p *common.Player) uint8 {
	if p == nil || p.Entity == nil {
		return csraw.PlaceUnknown
	}
	// Read the pawn prop directly instead of Player.LastPlaceName(), which
	// uses PropertyValueMust and would panic on a demo lacking the prop.
	pawn := p.PlayerPawnEntity()
	if pawn == nil {
		return csraw.PlaceUnknown
	}
	v, ok := pawn.PropertyValue("m_szLastPlaceName")
	if !ok {
		return csraw.PlaceUnknown
	}
	name, _ := v.Any.(string)
	if name == "" {
		return csraw.PlaceUnknown
	}
	if id, ok := s.placeID[name]; ok {
		return id
	}
	if s.nextPlace > 255 {
		return csraw.PlaceUnknown
	}
	id := uint8(s.nextPlace)
	s.nextPlace++
	s.placeID[name] = id
	s.match.Header.PlaceTable[strconv.Itoa(int(id))] = name
	return id
}

// weaponName returns a stable lowercase identifier for an EquipmentType
// (the engine's String() preserved as-is, lowercased). Used as the value
// side of the weapon_table.
func weaponName(t common.EquipmentType) string {
	return t.String()
}
