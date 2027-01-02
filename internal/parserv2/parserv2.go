// Package parserv2 walks a CS2 .dem file and produces a csraw.Match.
//
// Compared to the v1 parser, parserv2 captures every field the v2 schema
// asks for: full velocity vectors at every weapon fire, per-tick player
// state samples (HP, armor, money, equipment, view angles, velocity,
// visibility mask, ammo, scoped/reload flags), bomb actions, item pickups
// and drops, equip changes, chat commands, and grenade detonations.
//
// The output is a fully populated *csraw.Match ready to be handed to
// csraw.Write. The aggregator is not involved; v2 deliberately decouples
// the demoinfocs pass from the metrics pipeline.
package parserv2

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/golang/geo/r3"
	demoinfocs "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs"
	common "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/events"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/msg"

	"github.com/pableeee/csraw"
)

// Source 2 eye/head offsets (Hammer units) — PositionEyes() panics on
// Source 2 demos, so eye and head positions are reconstructed manually
// from Position() + crouch state.
const (
	standingEyeHeight = 64.0625
	crouchEyeHeight   = 46.0469
	headAboveEye      = 8.0
)

// Sampling configuration. These mirror the values written into
// header.sampling so readers always know exactly what was emitted.
const (
	BaselineHz             = 16 // baseline player_samples rate
	EventWindowHz          = 64 // dense rate around game events (Slice 2: not yet emitted)
	EventWindowRadiusTicks = 32 // half-window around each event
	ProjectileHz           = 32 // projectile_samples rate
)

const quickHashBytes = 64 << 10 // 64 KB

// ParseDemoV2 parses the demo at path and returns a fully populated
// csraw.Match. tier is recorded verbatim into header.tier ("pro",
// "faceit-5", …); matchType ("competitive" / "wingman" / etc.) into
// header.match_type.
//
// Memory note: like the v1 parser, this allocates heavily inside
// demoinfocs. Callers parsing many demos should set GOMEMLIMIT and run
// sequentially; see internal/parser/parser.go for the analysis.
func ParseDemoV2(path, tier, matchType string, opts ...Option) (*csraw.Match, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open demo: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat demo: %w", err)
	}

	// Full hash for the header (idempotency key).
	fullHash, err := hashAll(f)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek demo: %w", err)
	}

	// Quick hash uses a separate file handle so we don't disturb the parser's stream.
	quickHash, err := quickHashOf(path)
	if err != nil {
		return nil, err
	}

	p := demoinfocs.NewParser(f)
	defer p.Close()

	s := newState()
	s.match.Header.CSRawVersion = csraw.Version
	s.match.Header.CSRawSchemaVersion = csraw.SchemaVersion
	s.match.Header.Writer = "go-cs-metrics/parserv2"
	s.match.Header.DemoHash = "sha256:" + fullHash
	s.match.Header.QuickHash = "sha256:" + quickHash
	s.match.Header.SourceDemSizeBytes = fi.Size()
	s.match.Header.SourceDemMtime = fi.ModTime().UTC().Format(time.RFC3339)
	s.match.Header.Tier = tier
	s.match.Header.MatchType = matchType
	s.match.Header.MatchDate = matchDate(fi.ModTime())
	s.match.Header.Sampling = csraw.Sampling{
		BaselineHz:             BaselineHz,
		EventWindowHz:          EventWindowHz,
		EventWindowRadiusTicks: EventWindowRadiusTicks,
		FreezeTimeSampled:      true,
		ProjectileHz:           ProjectileHz,
	}

	for _, o := range opts {
		o(s)
	}

	s.registerHandlers(p)

	if !s.noSounds {
		s.registerSoundHandlers(p)
	}

	// Frame-walk loop: per-tick sampling lives here, after handlers have
	// fired for the frame so the live game state reflects the latest events.
	for {
		ok, err := p.ParseNextFrame()
		if err != nil {
			if acceptTruncated(err, len(s.match.Header.Rounds)) {
				s.match.Header.Truncated = true
				break
			}
			return nil, fmt.Errorf("parse demo: %w", err)
		}
		s.onFrameDone(p)
		if !ok {
			break
		}
	}

	s.finishUtility()
	s.finishSounds()

	// Finalise tickrate-derived fields and map name once parsing is done.
	tickrate := p.TickRate()
	s.tickrate = tickrate
	if tickrate > 0 {
		s.baselineEvery = max(int(tickrate/BaselineHz), 1)
		s.projectileEvery = max(int(tickrate/ProjectileHz), 1)
	}
	s.match.Header.Tickrate = tickrate
	s.match.Header.Map = s.mapName

	return s.match, nil
}

// source2TickRate is CS2's fixed simulation rate, used to turn a tick delta
// into seconds.
const source2TickRate = 64.0

// prevPosition is where a player was at the end of an earlier frame.
type prevPosition struct {
	pos  r3.Vector
	tick int
}

// playerVelocity returns the player's current velocity vector in units per
// second, derived from how far they moved since the previous frame.
//
// demoinfocs v5 removed Player.Velocity() and the PreviousFramePosition field
// v4 used for this on Source 2 demos; the pawn's m_vecVelocity property reads
// as zero for CS2 players. So we track each player's previous-frame position
// ourselves (updated in onFrameDone).
func (s *state) playerVelocity(p *common.Player, tick int) r3.Vector {
	if p == nil || p.SteamID64 == 0 {
		return r3.Vector{}
	}
	prev, ok := s.prevPos[p.SteamID64]
	if !ok {
		return r3.Vector{}
	}
	return velocityBetween(prev, p.Position(), tick)
}

// velocityBetween divides by the ticks that really passed. Assuming one tick
// per frame (as demoinfocs v4 did) multiplies the speed on demos recorded with
// fewer frames: 3x on a demo with one frame every three ticks. Returns a zero
// vector when no tick has passed.
func velocityBetween(prev prevPosition, cur r3.Vector, tick int) r3.Vector {
	if tick <= prev.tick {
		return r3.Vector{}
	}
	return cur.Sub(prev.pos).Mul(source2TickRate / float64(tick-prev.tick))
}

// updatePrevPositions records every playing player's current position so the
// next frame's playerVelocity computation has a baseline. Called at the end
// of onFrameDone, after that frame's samples/events have been emitted.
func (s *state) updatePrevPositions(tick int, players []*common.Player) {
	for _, pl := range players {
		if pl == nil || pl.SteamID64 == 0 {
			continue
		}
		s.prevPos[pl.SteamID64] = prevPosition{pos: pl.Position(), tick: tick}
	}
}

// matchDate derives the match date from the demo's mtime. It must read the
// mtime in UTC: demoget touch-dates sets it to midnight UTC of the match day,
// so local time gives the previous day anywhere west of Greenwich.
func matchDate(mtime time.Time) string {
	return mtime.UTC().Format("2006-01-02")
}

// minTruncatedRounds is the fewest rounds a finished MR12 map can have.
const minTruncatedRounds = 13

// acceptTruncated reports whether a demo that failed with err is still worth
// keeping. Qualifier GOTV demos often end without a stop marker, which
// demoinfocs reports as ErrUnexpectedEndOfDemo although the rounds parsed so
// far are valid. finishedRounds counts rounds that reached RoundEnd, so
// fragments shorter than any complete map are rejected.
func acceptTruncated(err error, finishedRounds int) bool {
	return errors.Is(err, demoinfocs.ErrUnexpectedEndOfDemo) && finishedRounds >= minTruncatedRounds
}

// hashAll computes a SHA-256 over the entire reader at its current
// position. The caller is responsible for seeking back if needed.
func hashAll(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", fmt.Errorf("hash demo: %w", err)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// quickHashOf computes the SHA-256 over the first 64 KB of path. Matches
// the v1 quick-hash format so a v2 archive's quick_hash can be cross-
// referenced with the existing demoget download db.
func quickHashOf(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open for quick hash: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, quickHashBytes)); err != nil {
		return "", fmt.Errorf("quick hash: %w", err)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// registerHandlers wires every demoinfocs event we care about to the
// methods that translate them into csraw2 rows.
func (s *state) registerHandlers(p demoinfocs.Parser) {
	// Capture the map name from server info (v5 has no public Header()).
	p.RegisterNetMessageHandler(func(m *msg.CSVCMsg_ServerInfo) {
		if mn := m.GetMapName(); mn != "" {
			s.mapName = mn
		}
	})

	p.RegisterEventHandler(func(e events.RoundStart) { s.onRoundStart(p) })
	p.RegisterEventHandler(func(e events.RoundFreezetimeEnd) { s.onFreezetimeEnd(p) })
	p.RegisterEventHandler(func(e events.RoundEnd) { s.onRoundEnd(p, e) })

	p.RegisterEventHandler(func(e events.Kill) { s.onKill(p, e) })
	p.RegisterEventHandler(func(e events.PlayerHurt) { s.onPlayerHurt(p, e) })
	p.RegisterEventHandler(func(e events.WeaponFire) { s.onWeaponFire(p, e) })
	p.RegisterEventHandler(func(e events.PlayerFlashed) { s.onPlayerFlashed(p, e) })

	p.RegisterEventHandler(func(e events.GrenadeProjectileThrow) { s.onProjectileThrow(p, e) })
	p.RegisterEventHandler(func(e events.GrenadeProjectileDestroy) { s.onProjectileDestroy(p, e) })
	p.RegisterEventHandler(func(e events.SmokeStart) { s.onGrenadeDetonate(p, e.GrenadeEvent) })
	p.RegisterEventHandler(func(e events.HeExplode) { s.onGrenadeDetonate(p, e.GrenadeEvent) })
	p.RegisterEventHandler(func(e events.FlashExplode) { s.onGrenadeDetonate(p, e.GrenadeEvent) })
	p.RegisterEventHandler(func(e events.FireGrenadeStart) { s.onGrenadeDetonate(p, e.GrenadeEvent) })
	p.RegisterEventHandler(func(e events.DecoyStart) { s.onGrenadeDetonate(p, e.GrenadeEvent) })

	p.RegisterEventHandler(func(e events.SmokeStart) { s.onSmokeStart(p, e) })
	p.RegisterEventHandler(func(e events.SmokeExpired) { s.onSmokeExpired(e) })
	p.RegisterEventHandler(func(e events.InfernoStart) { s.onInfernoStart(p, e) })
	p.RegisterEventHandler(func(e events.InfernoExpired) { s.onInfernoExpired(p, e) })

	p.RegisterEventHandler(func(e events.BombPlantBegin) { s.onBomb(p, csraw.BombActionPlantBegin, e.Player, e.Site, false) })
	p.RegisterEventHandler(func(e events.BombPlanted) { s.onBomb(p, csraw.BombActionPlantComplete, e.Player, e.Site, false) })
	p.RegisterEventHandler(func(e events.BombDefuseStart) { s.onBomb(p, csraw.BombActionDefuseBegin, e.Player, events.BomsiteUnknown, e.HasKit) })
	p.RegisterEventHandler(func(e events.BombDefused) { s.onBomb(p, csraw.BombActionDefuseComplete, e.Player, e.Site, false) })
	p.RegisterEventHandler(func(e events.BombExplode) { s.onBomb(p, csraw.BombActionExplode, nil, e.Site, false) })

	p.RegisterEventHandler(func(e events.ItemPickup) { s.onItemPickup(p, e) })
	p.RegisterEventHandler(func(e events.ItemDrop) { s.onItemDrop(p, e) })
	p.RegisterEventHandler(func(e events.ItemEquip) { s.onItemEquip(p, e) })

	p.RegisterEventHandler(func(e events.ChatMessage) { s.onChat(p, e) })
	p.RegisterEventHandler(func(e events.RankUpdate) { s.onRankUpdate(e) })
}

// ── Round lifecycle ─────────────────────────────────────────────────────────

func (s *state) onRoundStart(p demoinfocs.Parser) {
	if p.GameState().IsWarmupPeriod() {
		return
	}
	s.roundNumber++
	s.roundStartTick = p.GameState().IngameTick()
	s.refreshPlayerMeta(p)
	s.freezeEndTick = s.roundStartTick
	s.bombPlantTick = 0
	s.firstKillTick = 0
	s.buyTimeEndTick = 0
	s.seenFirstSight = map[firstSightPairKey]bool{}
	s.smokes = nil
}

func (s *state) onFreezetimeEnd(p demoinfocs.Parser) {
	if s.roundNumber == 0 {
		return
	}
	s.freezeEndTick = p.GameState().IngameTick()

	// Inventory snapshot at freeze end, and schedule the buy-time-end one.
	s.snapshotAlive(p, csraw.InventoryFreezeEnd, s.freezeEndTick)
	tickrate := p.TickRate()
	if tickrate <= 0 {
		tickrate = 64
	}
	s.buyTimeEndTick = s.freezeEndTick + int(buyTimeSeconds(p)*tickrate)
}

// defaultBuyTimeSeconds is CS2's competitive mp_buytime, used when the demo
// doesn't carry the convar.
const defaultBuyTimeSeconds = 20.0

// buyTimeSeconds returns mp_buytime from the demo's convars (seconds after
// freeze end during which buying is allowed), or the competitive default.
func buyTimeSeconds(p demoinfocs.Parser) float64 {
	if v, ok := p.GameState().Rules().ConVars()["mp_buytime"]; ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			return f
		}
	}
	return defaultBuyTimeSeconds
}

func (s *state) onRoundEnd(p demoinfocs.Parser, e events.RoundEnd) {
	if s.roundNumber == 0 {
		return
	}
	endTick := p.GameState().IngameTick()
	gs := p.GameState()
	s.buyTimeEndTick = 0 // round over before buy time expired: no snapshot
	s.refreshPlayerMeta(p)
	s.snapshotAlive(p, csraw.InventoryRoundEnd, endTick)
	ctScore, tScore := 0, 0
	if gs.TeamCounterTerrorists() != nil {
		ctScore = gs.TeamCounterTerrorists().Score()
	}
	if gs.TeamTerrorists() != nil {
		tScore = gs.TeamTerrorists().Score()
	}
	// Snapshot Participants().Playing() slots: this is the engine-truth
	// answer to "who played this round", independent of alive/dead. The
	// bridge uses this to gate per-round inclusion (e.g. RoundsPlayed) so a
	// mid-round disconnect's stale samples don't credit the player with a
	// round they didn't finish. (Schema 2.2.0)
	playing := playingInOrder(gs)
	playersAtEnd := make([]uint8, 0, len(playing))
	for _, pl := range playing {
		if pl == nil || pl.SteamID64 == 0 {
			continue
		}
		if slot, ok := s.slotFor(pl); ok {
			playersAtEnd = append(playersAtEnd, slot)
		}
	}

	s.match.Header.Rounds = append(s.match.Header.Rounds, csraw.Round{
		N:             s.roundNumber,
		StartTick:     s.roundStartTick,
		FreezeEndTick: s.freezeEndTick,
		FirstKillTick: s.firstKillTick,
		BombPlantTick: s.bombPlantTick,
		EndTick:       endTick,
		Winner:        teamLabel(e.Winner),
		WinReason:     roundEndReasonString(e.Reason),
		CTScoreAfter:  ctScore,
		TScoreAfter:   tScore,
		Phase:         "regulation", // OT detection deferred — see open questions
		PlayersAtEnd:  playersAtEnd,
	})
}

// ── Kill / damage / fire / flash ────────────────────────────────────────────

func (s *state) onKill(p demoinfocs.Parser, e events.Kill) {
	if s.roundNumber == 0 {
		return
	}
	tick := p.GameState().IngameTick()
	if s.firstKillTick == 0 {
		s.firstKillTick = tick
	}

	victimSlot, ok := s.slotFor(e.Victim)
	if !ok {
		return
	}
	row := csraw.Kill{
		Tick:                  int32(tick),
		Round:                 int16(s.roundNumber),
		KillerSlot:            s.slotForOptional(e.Killer),
		VictimSlot:            victimSlot,
		AssisterSlot:          s.slotForOptional(e.Assister),
		WeaponID:              s.weaponIDForEquipment(e.Weapon),
		IsHeadshot:            e.IsHeadshot,
		IsWallbang:            e.PenetratedObjects > 0,
		PenetratedCount:       clampUint8(e.PenetratedObjects),
		IsNoScope:             e.NoScope,
		IsThroughSmoke:        e.ThroughSmoke,
		IsAttackerBlind:       e.AttackerBlind,
		FlashAssist:           e.AssistedFlash,
		AssistedFlashAttackerSlot: -1, // demoinfocs doesn't expose the flash thrower on the kill event
		KillerPlaceID:         s.placeIDFor(e.Killer),
		VictimPlaceID:         s.placeIDFor(e.Victim),
	}
	if e.Killer != nil {
		row.KillerPosX, row.KillerPosY, row.KillerPosZ = vec3I16(e.Killer.Position())
		row.KillerHP = clampUint8Int(e.Killer.Health())
		row.KillerFlags = s.computeFlags(e.Killer)
		row.KillerYawDeg = quantAngle(float64(e.Killer.ViewDirectionX()))
		row.KillerPitchDeg = quantAngle(normalisePitch(float64(e.Killer.ViewDirectionY())))
		if w := e.Killer.ActiveWeapon(); w != nil {
			row.KillerActiveWeaponID = s.weaponIDFor(w.Type)
		}
		// Count alive teammates of victim within 512 units of the victim.
		row.NearbyVictimTeammates = s.countNearbyTeammates(p, e.Victim, 512)
	}
	if e.Victim != nil {
		row.VictimPosX, row.VictimPosY, row.VictimPosZ = vec3I16(e.Victim.Position())
		row.VictimFlags = s.computeFlags(e.Victim)
		row.VictimFlashRemainingMS = clampUint16(float64(e.Victim.FlashDurationTimeRemaining().Milliseconds()))
		if w := e.Victim.ActiveWeapon(); w != nil {
			row.VictimActiveWeaponID = s.weaponIDFor(w.Type)
		}
		row.VictimYawDeg = quantAngle(float64(e.Victim.ViewDirectionX()))
		row.VictimPitchDeg = quantAngle(normalisePitch(float64(e.Victim.ViewDirectionY())))
		if e.Killer != nil {
			d := e.Killer.Position().Sub(e.Victim.Position())
			row.VictimViewDistance = clampUint16(d.Norm())
		}
	}

	s.match.Kills = append(s.match.Kills, row)

	// The victim's inventory is still intact when the Kill event fires
	// (verified against the per-tick inventory just before death), so this
	// records what the player died holding — e.g. unused grenades.
	s.snapshotInventory(e.Victim, victimSlot, csraw.InventoryDeath, tick)
}

// aroundHit returns the health or armor of a player right before and right after a
// hit. left is what the player_hurt event says is left. The player entity cannot be
// used for it: it usually still holds the value from before the hit when the event fires.
func aroundHit(left, taken int) (pre, post uint8) {
	return clampUint8Int(left + taken), clampUint8Int(left)
}

func (s *state) onPlayerHurt(p demoinfocs.Parser, e events.PlayerHurt) {
	if s.roundNumber == 0 || e.Player == nil {
		return
	}
	victimSlot, ok := s.slotFor(e.Player)
	if !ok {
		return
	}
	weaponType := common.EqUnknown
	if e.Weapon != nil {
		weaponType = e.Weapon.Type
	}
	preHP, postHP := aroundHit(e.Health, e.HealthDamageTaken)
	preArmor, postArmor := aroundHit(e.Armor, e.ArmorDamageTaken)

	row := csraw.Damage{
		Tick:            int32(p.GameState().IngameTick()),
		Round:           int16(s.roundNumber),
		AttackerSlot:    s.slotForOptional(e.Attacker),
		VictimSlot:      victimSlot,
		WeaponID:        s.weaponIDFor(weaponType),
		HealthDamage:    clampUint16Int(e.HealthDamage),
		ArmorDamage:     clampUint16Int(e.ArmorDamage),
		PreDamageHP:     preHP,
		PreDamageArmor:  preArmor,
		PostDamageHP:    postHP,
		PostDamageArmor: postArmor,
		HitGroup:        hitGroupID(e.HitGroup),
		IsUtility: weaponType == common.EqHE || weaponType == common.EqMolotov ||
			weaponType == common.EqIncendiary,
		AttackerPlaceID: s.placeIDFor(e.Attacker),
		VictimPlaceID:   s.placeIDFor(e.Player),
	}
	if e.Attacker != nil {
		row.AttackerPosX, row.AttackerPosY, row.AttackerPosZ = vec3I16(e.Attacker.Position())
	}
	vp := e.Player.Position()
	row.VictimPosX, row.VictimPosY, row.VictimPosZ = float32(vp.X), float32(vp.Y), float32(vp.Z)

	s.lastDamageTick[victimSlot] = p.GameState().IngameTick()

	s.match.Damages = append(s.match.Damages, row)
	s.queueDamageLink(len(s.match.Damages)-1, weaponType, e.WeaponString)
}

func (s *state) onWeaponFire(p demoinfocs.Parser, e events.WeaponFire) {
	if s.roundNumber == 0 || e.Shooter == nil || e.Weapon == nil {
		return
	}
	slot, ok := s.slotFor(e.Shooter)
	if !ok {
		return
	}
	tick := p.GameState().IngameTick()
	pos := e.Shooter.Position()
	vel := s.playerVelocity(e.Shooter, tick)

	row := csraw.WeaponFire{
		Tick:        int32(tick),
		Round:       int16(s.roundNumber),
		ShooterSlot: slot,
		WeaponID:    s.weaponIDFor(e.Weapon.Type),
		YawDeg:      float32(e.Shooter.ViewDirectionX()),
		PitchDeg:    float32(normalisePitch(float64(e.Shooter.ViewDirectionY()))),
		IsScoped:    e.Shooter.IsScoped(),
		IsSilenced:  e.Weapon.Silenced(),
		ClipAmmoAfter: clampUint8Int(e.Weapon.AmmoInMagazine()),
		RecoilIndex:   clampUint8Int(int(e.Weapon.RecoilIndex())),
	}
	row.PosX, row.PosY, row.PosZ = float32(pos.X), float32(pos.Y), float32(pos.Z)
	row.VelX, row.VelY, row.VelZ = quantVel(vel.X), quantVel(vel.Y), quantVel(vel.Z)

	s.lastShotTick[slot] = tick
	s.match.WeaponFires = append(s.match.WeaponFires, row)
}

func (s *state) onPlayerFlashed(p demoinfocs.Parser, e events.PlayerFlashed) {
	if s.roundNumber == 0 || e.Player == nil || e.Attacker == nil {
		return
	}
	dur := e.Player.FlashDurationTimeRemaining()
	if dur <= 0 {
		return
	}
	victimSlot, ok := s.slotFor(e.Player)
	if !ok {
		return
	}
	attackerSlot, ok := s.slotFor(e.Attacker)
	if !ok {
		return
	}

	pos := e.Player.Position()
	row := csraw.Flash{
		Tick:            int32(p.GameState().IngameTick()),
		Round:           int16(s.roundNumber),
		AttackerSlot:    attackerSlot,
		VictimSlot:      victimSlot,
		FlashDurationMS: clampUint16(float64(dur.Milliseconds())),
		VictimPosX:      quantPos(pos.X),
		VictimPosY:      quantPos(pos.Y),
		VictimPosZ:      quantPos(pos.Z),
		VictimYawDeg:    quantAngle(float64(e.Player.ViewDirectionX())),
		VictimPitchDeg:  quantAngle(normalisePitch(float64(e.Player.ViewDirectionY()))),
	}
	if e.Projectile != nil {
		if from, ok := entityPosition(e.Projectile.Entity); ok {
			row.VictimThroughSmoke = s.lineThroughSmoke(from, eyePosition(e.Player))
		}
	}
	s.match.Flashes = append(s.match.Flashes, row)
}

// ── Grenades ────────────────────────────────────────────────────────────────

func (s *state) onProjectileThrow(p demoinfocs.Parser, e events.GrenadeProjectileThrow) {
	if s.roundNumber == 0 || e.Projectile == nil || e.Projectile.WeaponInstance == nil ||
		e.Projectile.Thrower == nil {
		return
	}
	gtype := grenadeTypeFromEquipment(e.Projectile.WeaponInstance.Type)
	if gtype == 0 {
		return
	}
	thrower := e.Projectile.Thrower
	throwerSlot, ok := s.slotFor(thrower)
	if !ok {
		return
	}

	pid := s.nextProjectileID
	s.nextProjectileID++
	entityID := e.Projectile.Entity.ID()
	s.activeProjectiles[entityID] = &activeProjectile{
		projectileID: pid,
		grenadeType:  gtype,
		ownerSlot:    int8(throwerSlot),
		roundNumber:  s.roundNumber,
		entity:       e.Projectile.Entity,
	}

	tp := thrower.Position()
	tv := s.playerVelocity(thrower, p.GameState().IngameTick())
	row := csraw.GrenadeThrow{
		Tick:          int32(p.GameState().IngameTick()),
		Round:         int16(s.roundNumber),
		ThrowerSlot:   throwerSlot,
		GrenadeType:   gtype,
		ThrowPosX:     quantPos(tp.X),
		ThrowPosY:     quantPos(tp.Y),
		ThrowPosZ:     quantPos(tp.Z),
		ThrowYawDeg:   quantAngle(float64(thrower.ViewDirectionX())),
		ThrowPitchDeg: quantAngle(normalisePitch(float64(thrower.ViewDirectionY()))),
		ThrowVelX:     quantVel(tv.X),
		ThrowVelY:     quantVel(tv.Y),
		ThrowVelZ:     quantVel(tv.Z),
		IsJumpThrow:   thrower.IsAirborne() && tv.Z > 100, // heuristic: airborne with upward velocity
		ProjectileID:  pid,
		ThrowerPlaceID: s.placeIDFor(thrower),
	}
	s.match.GrenadeThrows = append(s.match.GrenadeThrows, row)
}

func (s *state) onProjectileDestroy(p demoinfocs.Parser, e events.GrenadeProjectileDestroy) {
	if e.Projectile == nil {
		return
	}
	s.noteFireDestroy(p.GameState().IngameTick(), s.activeProjectiles[e.Projectile.Entity.ID()])
	delete(s.activeProjectiles, e.Projectile.Entity.ID())
}

func (s *state) onGrenadeDetonate(p demoinfocs.Parser, ge events.GrenadeEvent) {
	if s.roundNumber == 0 {
		return
	}
	gtype := grenadeTypeFromEquipment(ge.GrenadeType)
	if gtype == 0 {
		return
	}
	var pid uint32
	if ap, ok := s.activeProjectiles[ge.GrenadeEntityID]; ok {
		pid = ap.projectileID
		if gtype == csraw.GrenadeHE {
			ap.detonated = true
			s.heBlasts = append(s.heBlasts, heBlast{pid, ap.ownerSlot, ge.Position})
		}
	}
	row := csraw.GrenadeDetonate{
		Tick:         int32(p.GameState().IngameTick()),
		Round:        int16(s.roundNumber),
		ProjectileID: pid,
		GrenadeType:  gtype,
		PosX:         quantPos(ge.Position.X),
		PosY:         quantPos(ge.Position.Y),
		PosZ:         quantPos(ge.Position.Z),
	}
	s.match.GrenadeDetonations = append(s.match.GrenadeDetonations, row)
}

// ── Bomb ────────────────────────────────────────────────────────────────────

func (s *state) onBomb(p demoinfocs.Parser, action uint8, player *common.Player, site events.Bombsite, hasKit bool) {
	if s.roundNumber == 0 {
		return
	}
	tick := p.GameState().IngameTick()
	if action == csraw.BombActionPlantComplete {
		s.bombPlantTick = tick
	}

	row := csraw.BombAction{
		Tick:       int32(tick),
		Round:      int16(s.roundNumber),
		Action:     action,
		PlayerSlot: s.slotForOptional(player),
		Site:       bombSiteID(site),
		HadKit:     hasKit,
	}
	if player != nil {
		row.PosX, row.PosY, row.PosZ = vec3I16(player.Position())
	}
	s.match.BombActions = append(s.match.BombActions, row)
}

// ── Items / chat ────────────────────────────────────────────────────────────

func (s *state) onItemPickup(p demoinfocs.Parser, e events.ItemPickup) {
	if s.roundNumber == 0 || e.Player == nil || e.Weapon == nil {
		return
	}
	slot, ok := s.slotFor(e.Player)
	if !ok {
		return
	}
	pos := e.Player.Position()
	s.match.ItemPickups = append(s.match.ItemPickups, csraw.ItemPickup{
		Tick:       int32(p.GameState().IngameTick()),
		Round:      int16(s.roundNumber),
		PlayerSlot: slot,
		ItemID:     s.weaponIDFor(e.Weapon.Type),
		PosX:       quantPos(pos.X),
		PosY:       quantPos(pos.Y),
		PosZ:       quantPos(pos.Z),
		FromSlot:   -1, // demoinfocs ItemPickup doesn't expose the previous holder
	})
}

func (s *state) onItemDrop(p demoinfocs.Parser, e events.ItemDrop) {
	if s.roundNumber == 0 || e.Player == nil || e.Weapon == nil {
		return
	}
	slot, ok := s.slotFor(e.Player)
	if !ok {
		return
	}
	pos := e.Player.Position()
	s.match.ItemDrops = append(s.match.ItemDrops, csraw.ItemDrop{
		Tick:       int32(p.GameState().IngameTick()),
		Round:      int16(s.roundNumber),
		PlayerSlot: slot,
		ItemID:     s.weaponIDFor(e.Weapon.Type),
		PosX:       quantPos(pos.X),
		PosY:       quantPos(pos.Y),
		PosZ:       quantPos(pos.Z),
	})
}

func (s *state) onItemEquip(p demoinfocs.Parser, e events.ItemEquip) {
	if s.roundNumber == 0 || e.Player == nil || e.Weapon == nil {
		return
	}
	slot, ok := s.slotFor(e.Player)
	if !ok {
		return
	}
	wid := s.weaponIDFor(e.Weapon.Type)
	prev := s.currentWeapon[slot]
	if wid == prev {
		return
	}
	s.currentWeapon[slot] = wid
	s.match.EquipChanges = append(s.match.EquipChanges, csraw.EquipChange{
		Tick:         int32(p.GameState().IngameTick()),
		Round:        int16(s.roundNumber),
		PlayerSlot:   slot,
		WeaponID:     wid,
		PrevWeaponID: prev,
	})
}

func (s *state) onChat(p demoinfocs.Parser, e events.ChatMessage) {
	if s.roundNumber == 0 || e.Sender == nil {
		return
	}
	slot, ok := s.slotFor(e.Sender)
	if !ok {
		return
	}
	s.match.ChatCommands = append(s.match.ChatCommands, csraw.ChatCommand{
		Tick:       int32(p.GameState().IngameTick()),
		Round:      int16(s.roundNumber),
		PlayerSlot: slot,
		Text:       e.Text,
		IsTeamOnly: !e.IsChatAll,
	})
}

// ── Per-frame sampling ──────────────────────────────────────────────────────

// onFrameDone runs after each frame's events have fired. Emits player and
// projectile samples at their respective rates and walks the spotted-flag
// matrix to detect first-sight events the same way the v1 parser does.
func (s *state) onFrameDone(p demoinfocs.Parser) {
	if s.roundNumber == 0 {
		return
	}
	tickrate := p.TickRate()
	if tickrate > 0 && s.baselineEvery == 0 {
		s.baselineEvery = max(int(tickrate/BaselineHz), 1)
		s.projectileEvery = max(int(tickrate/ProjectileHz), 1)
	}

	tick := p.GameState().IngameTick()
	players := playingInOrder(p.GameState())

	// Fires, then the grenade links of this frame's damage rows, then the
	// samples (whose in-flames flag needs the fires).
	s.updateInfernos(tick)
	s.resolveDamageLinks(tick)

	// Buy-time-end inventory snapshot (once per round, if the round is
	// still running when buy time expires).
	if s.buyTimeEndTick > 0 && tick >= s.buyTimeEndTick {
		s.buyTimeEndTick = 0
		s.snapshotAlive(p, csraw.InventoryBuyTimeEnd, tick)
	}

	// Player samples — baseline rate.
	if s.baselineEvery > 0 && tick%s.baselineEvery == 0 {
		s.emitPlayerSamples(tick, players)
	}

	// Projectile samples — projectile rate.
	if s.projectileEvery > 0 && tick%s.projectileEvery == 0 {
		s.emitProjectileSamples(p, tick)
	}

	// First-sight scan (same logic as v1 parser, slot-encoded).
	s.scanFirstSights(tick, players)

	// Record positions for next frame's velocity computation. Must run last,
	// after this frame's samples/events have consumed the previous baseline.
	s.updatePrevPositions(tick, players)
}

func (s *state) emitPlayerSamples(tick int, players []*common.Player) {
	// Build a slot-indexed list once so we can compute the visibility mask
	// per (observer, enemy) pair without quadratic re-resolution.
	type live struct {
		slot uint8
		p    *common.Player
	}
	alive := make([]live, 0, len(players))
	for _, pl := range players {
		if pl == nil || pl.SteamID64 == 0 || !pl.IsAlive() {
			continue
		}
		slot, ok := s.slotFor(pl)
		if !ok {
			continue
		}
		alive = append(alive, live{slot, pl})
	}

	for _, obs := range alive {
		var visMask uint16
		for _, en := range alive {
			if en.slot == obs.slot || en.p.Team == obs.p.Team {
				continue
			}
			if en.p.IsSpottedBy(obs.p) {
				visMask |= 1 << en.slot
			}
		}
		pos := obs.p.Position()
		vel := s.playerVelocity(obs.p, tick)
		var clipAmmo uint8
		var reserveAmmo uint16
		var activeWeaponID uint8
		if w := obs.p.ActiveWeapon(); w != nil {
			clipAmmo = clampUint8Int(w.AmmoInMagazine())
			reserveAmmo = clampUint16Int(w.AmmoReserve())
			activeWeaponID = s.weaponIDFor(w.Type)
		}

		s.match.PlayerSamples = append(s.match.PlayerSamples, csraw.PlayerSample{
			Tick:                 int32(tick),
			Round:                int16(s.roundNumber),
			PlayerSlot:           obs.slot,
			DensityTier:          csraw.DensityBaseline,
			Team:                 teamID(obs.p.Team),
			PosX:                 quantPos(pos.X),
			PosY:                 quantPos(pos.Y),
			PosZ:                 quantPos(pos.Z),
			YawDeg:               quantAngle(float64(obs.p.ViewDirectionX())),
			PitchDeg:             quantAngle(normalisePitch(float64(obs.p.ViewDirectionY()))),
			VelX:                 quantVel(vel.X),
			VelY:                 quantVel(vel.Y),
			VelZ:                 quantVel(vel.Z),
			HP:                   clampUint8Int(obs.p.Health()),
			Armor:                clampUint8Int(obs.p.Armor()),
			Flags:                s.computeFlags(obs.p),
			ActiveWeaponID:       activeWeaponID,
			ClipAmmo:             clipAmmo,
			ReserveAmmo:          reserveAmmo,
			FlashRemainingMS:     clampUint16(float64(obs.p.FlashDurationTimeRemaining().Milliseconds())),
			Money:                clampUint16Int(obs.p.Money()),
			EquipValue:           clampUint16Int(obs.p.EquipmentValueCurrent()),
			VisibleEnemiesMask:   visMask,
			LastShotTickOffset:   tickOffset(tick, s.lastShotTick[obs.slot]),
			LastDamageTickOffset: tickOffset(tick, s.lastDamageTick[obs.slot]),
			PlaceID:              s.placeIDFor(obs.p),
			MoneySpentRound:      clampUint16Int(controllerInt(obs.p, "m_pInGameMoneyServices.m_iCashSpentThisRound")),
		})
	}
}

func (s *state) emitProjectileSamples(p demoinfocs.Parser, tick int) {
	// By entity id, so that the rows of one tick come in the same order on every run (the
	// parser keeps the projectiles in a map).
	flying := p.GameState().GrenadeProjectiles()
	ids := make([]int, 0, len(flying))
	for id := range flying {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		gp := flying[id]
		if gp == nil {
			continue
		}
		ap, ok := s.activeProjectiles[gp.Entity.ID()]
		if !ok {
			continue
		}
		pos := gp.Position()
		// CS2 demos don't always expose m_vecVelocity on grenade entities;
		// demoinfocs's gp.Velocity() panics in that case via PropertyValueMust.
		// Probe the property directly and treat missing as zero velocity.
		var velX, velY, velZ int16
		if v, ok := gp.Entity.PropertyValue("m_vecVelocity"); ok {
			vec := v.R3Vec()
			velX = quantVel(vec.X)
			velY = quantVel(vec.Y)
			velZ = quantVel(vec.Z)
		}
		s.match.ProjectileSamples = append(s.match.ProjectileSamples, csraw.ProjectileSample{
			Tick:              int32(tick),
			Round:             int16(s.roundNumber),
			ProjectileID:      ap.projectileID,
			Kind:              csraw.ProjectileKindGrenade,
			Subtype:           ap.grenadeType,
			OwnerSlot:         ap.ownerSlot,
			PosX:              quantPos(pos.X),
			PosY:              quantPos(pos.Y),
			PosZ:              quantPos(pos.Z),
			VelX:              velX,
			VelY:              velY,
			VelZ:              velZ,
			FuseRemainingMS:   -1, // not exposed by demoinfocs in a stable way
			DefuseProgressPct: 0,
		})
	}
}

func (s *state) scanFirstSights(tick int, players []*common.Player) {
	for _, observer := range players {
		if observer == nil || !observer.IsAlive() {
			continue
		}
		obsSlot, ok := s.slotFor(observer)
		if !ok {
			continue
		}
		for _, enemy := range players {
			if enemy == nil || enemy.SteamID64 == observer.SteamID64 || !enemy.IsAlive() {
				continue
			}
			if enemy.Team == observer.Team {
				continue
			}
			enemySlot, ok := s.slotFor(enemy)
			if !ok {
				continue
			}
			key := firstSightPairKey{obsSlot, enemySlot}
			if s.seenFirstSight[key] {
				continue
			}
			if !enemy.IsSpottedBy(observer) {
				continue
			}
			obsPos := observer.Position()
			enPos := enemy.Position()
			totalDeg, pitchDev, yawDev := crosshairAngles(observer, enemy)
			s.match.FirstSights = append(s.match.FirstSights, csraw.FirstSight{
				Tick:             int32(tick),
				Round:            int16(s.roundNumber),
				ObserverSlot:     obsSlot,
				EnemySlot:        enemySlot,
				AngleDeg:         quantAngle(totalDeg),
				PitchDeg:         quantAngle(pitchDev),
				YawDeg:           quantAngle(yawDev),
				ObserverYawDeg:   float32(observer.ViewDirectionX()),
				ObserverPitchDeg: float32(normalisePitch(float64(observer.ViewDirectionY()))),
				ObserverPosX:     quantPos(obsPos.X),
				ObserverPosY:     quantPos(obsPos.Y),
				ObserverPosZ:     quantPos(obsPos.Z),
				EnemyPosX:        quantPos(enPos.X),
				EnemyPosY:        quantPos(enPos.Y),
				EnemyPosZ:        quantPos(enPos.Z),
				WasAlreadyVisible: false,
			})
			s.seenFirstSight[key] = true
		}
	}
}

// ── Helpers ─────────────────────────────────────────────────────────────────

// crosshairAngles returns total angular deviation, pitch deviation, and yaw
// deviation between observer's crosshair and the direction to enemy's head.
// Mirrors v1 internal/parser.crosshairAngles so the bridge feeds the
// aggregator the same float values regardless of which parser produced the
// FirstSight row.
func crosshairAngles(observer, enemy *common.Player) (total, pitch, yaw float64) {
	eyeZ := observer.Position().Z + standingEyeHeight
	if observer.IsDucking() {
		eyeZ = observer.Position().Z + crouchEyeHeight
	}
	headZ := enemy.Position().Z + standingEyeHeight + headAboveEye
	if enemy.IsDucking() {
		headZ = enemy.Position().Z + crouchEyeHeight + headAboveEye
	}

	dxRaw := enemy.Position().X - observer.Position().X
	dyRaw := enemy.Position().Y - observer.Position().Y
	dzRaw := headZ - eyeZ
	distXY := math.Sqrt(dxRaw*dxRaw + dyRaw*dyRaw)
	dist := math.Sqrt(dxRaw*dxRaw + dyRaw*dyRaw + dzRaw*dzRaw)
	if dist < 1e-6 {
		return 0, 0, 0
	}

	yawToEnemy := math.Atan2(dyRaw, dxRaw) * 180 / math.Pi
	if yawToEnemy < 0 {
		yawToEnemy += 360
	}
	pitchToEnemy := math.Atan2(dzRaw, distXY) * 180 / math.Pi

	observerYaw := float64(observer.ViewDirectionX())
	observerPitch := normalisePitch(float64(observer.ViewDirectionY()))
	observerPitch = -observerPitch // Source 2: positive pitch = looking down

	yawDev := math.Abs(yawToEnemy - observerYaw)
	if yawDev > 180 {
		yawDev = 360 - yawDev
	}
	pitchDev := math.Abs(pitchToEnemy - observerPitch)

	dx := dxRaw / dist
	dy := dyRaw / dist
	dz := dzRaw / dist
	yawR := observerYaw * math.Pi / 180
	pitchR := (-observerPitch) * math.Pi / 180
	fwdX := math.Cos(pitchR) * math.Cos(yawR)
	fwdY := math.Cos(pitchR) * math.Sin(yawR)
	fwdZ := -math.Sin(pitchR)

	dot := fwdX*dx + fwdY*dy + fwdZ*dz
	if dot > 1 {
		dot = 1
	} else if dot < -1 {
		dot = -1
	}
	return math.Acos(dot) * 180 / math.Pi, pitchDev, yawDev
}

func (s *state) weaponIDForEquipment(eq *common.Equipment) uint8 {
	if eq == nil {
		return 0
	}
	return s.weaponIDFor(eq.Type)
}

func (s *state) computeFlags(p *common.Player) uint16 {
	var f uint16
	if p.IsAlive() {
		f |= csraw.FlagAlive
	}
	if p.HasDefuseKit() {
		f |= csraw.FlagHasKit
	}
	if p.HasHelmet() {
		f |= csraw.FlagHasHelmet
	}
	if p.IsScoped() {
		f |= csraw.FlagIsScoped
	}
	if p.IsWalking() {
		f |= csraw.FlagIsWalking
	}
	if p.IsDucking() {
		f |= csraw.FlagIsDucking
	}
	if p.IsAirborne() {
		f |= csraw.FlagIsInAir
	} else {
		f |= csraw.FlagIsOnGround
	}
	if p.FlashDurationTimeRemaining().Milliseconds() > 1500 {
		f |= csraw.FlagIsBlind
	}
	// Populated from schema 2.5.0 on; always 0 in older archives.
	if p.IsReloading {
		f |= csraw.FlagIsReloading
	}
	if p.IsPlanting {
		f |= csraw.FlagIsPlanting
	}
	if p.IsDefusing {
		f |= csraw.FlagIsDefusing
	}
	for _, w := range p.Inventory {
		if w != nil && w.Type == common.EqBomb {
			f |= csraw.FlagIsBombCarrier
			break
		}
	}
	// Populated from schema 2.6.0 on; always 0 in older archives.
	if s.eyeInSmoke(eyePosition(p)) {
		f |= csraw.FlagIsInSmoke
	}
	if s.feetInFlames(p.Position()) {
		f |= csraw.FlagIsInFlames
	}
	return f
}

func (s *state) countNearbyTeammates(p demoinfocs.Parser, victim *common.Player, radius float64) uint8 {
	if victim == nil {
		return 0
	}
	var n int
	for _, mate := range p.GameState().Participants().Playing() {
		if mate == nil || mate.SteamID64 == 0 || mate.SteamID64 == victim.SteamID64 {
			continue
		}
		if !mate.IsAlive() || mate.Team != victim.Team {
			continue
		}
		if mate.Position().Sub(victim.Position()).Norm() <= radius {
			n++
		}
	}
	return clampUint8(n)
}

// controllerInt reads an int prop from the player controller entity,
// returning 0 when the entity or prop is missing. demoinfocs' own accessors
// (Rank(), MoneySpentThisRound(), ...) use PropertyValueMust and would panic
// on a demo lacking the prop.
func controllerInt(pl *common.Player, prop string) int {
	if pl == nil || pl.Entity == nil {
		return 0
	}
	v, _ := entityInt(pl.Entity, prop)
	return v
}

// refreshPlayerMeta copies the latest non-zero rank fields of every playing
// player into their header row (slot == index into Header.Players).
func (s *state) refreshPlayerMeta(p demoinfocs.Parser) {
	for _, pl := range playingInOrder(p.GameState()) {
		slot, ok := s.slotFor(pl)
		if !ok || int(slot) >= len(s.match.Header.Players) {
			continue
		}
		hp := &s.match.Header.Players[slot]
		if v := controllerInt(pl, "m_iCompetitiveRanking"); v != 0 {
			hp.Rank = v
		}
		if v := controllerInt(pl, "m_iCompetitiveRankType"); v != 0 {
			hp.RankType = v
		}
		if v := controllerInt(pl, "m_iCompetitiveWins"); v != 0 {
			hp.CompetitiveWins = v
		}
	}
}

// onRankUpdate records the end-of-match rank change for a known player.
// Players never assigned a slot (e.g. spectators) are ignored.
func (s *state) onRankUpdate(e events.RankUpdate) {
	slot, ok := s.slotByID[e.SteamID64()]
	if !ok || int(slot) >= len(s.match.Header.Players) {
		return
	}
	hp := &s.match.Header.Players[slot]
	hp.RankUpdated = true
	hp.RankOld = e.RankOld
	hp.RankNew = e.RankNew
	if e.WinCount != 0 {
		hp.CompetitiveWins = e.WinCount
	}
}

// snapshotAlive records an inventory snapshot for every alive playing
// player at tick.
func (s *state) snapshotAlive(p demoinfocs.Parser, reason uint8, tick int) {
	if s.roundNumber == 0 {
		return
	}
	for _, pl := range playingInOrder(p.GameState()) {
		if pl == nil || pl.SteamID64 == 0 || !pl.IsAlive() {
			continue
		}
		slot, ok := s.slotFor(pl)
		if !ok {
			continue
		}
		s.snapshotInventory(pl, slot, reason, tick)
	}
}

// snapshotInventory appends one InventoryItem row per item pl is holding.
// Rows are emitted in weapon_id order so output is deterministic (the
// engine inventory is a map). Defuse kit and armor are not inventory
// entities in CS2 and are synthesised from the pawn state.
func (s *state) snapshotInventory(pl *common.Player, slot uint8, reason uint8, tick int) {
	if s.roundNumber == 0 || pl == nil {
		return
	}
	start := len(s.match.Inventory)
	add := func(t common.EquipmentType, count, clip int) {
		s.match.Inventory = append(s.match.Inventory, csraw.InventoryItem{
			Tick:        int32(tick),
			Round:       int16(s.roundNumber),
			PlayerSlot:  slot,
			Reason:      reason,
			WeaponID:    s.weaponIDFor(t),
			Count:       clampUint8(count),
			ClipAmmo:    clampUint8(clip),
		})
	}
	// By entity id: a weapon gets its weapon_id the first time it is seen, so the order
	// the items are visited in decides the ids, and a map is ranged over in no fixed order.
	held := make([]int, 0, len(pl.Inventory))
	for id := range pl.Inventory {
		held = append(held, id)
	}
	sort.Ints(held)
	for _, id := range held {
		w := pl.Inventory[id]
		if w == nil || w.Type == common.EqUnknown {
			continue
		}
		switch w.Class() {
		case common.EqClassGrenade:
			n := 1
			if w.Type == common.EqFlash {
				if fb := int(pl.FlashbangCount()); fb > 1 {
					n = fb
				}
			}
			add(w.Type, n, 0)
		case common.EqClassEquipment:
			add(w.Type, 1, 0)
		default:
			add(w.Type, 1, w.AmmoInMagazine())
		}
	}
	if pl.HasDefuseKit() {
		add(common.EqDefuseKit, 1, 0)
	}
	if pl.Armor() > 0 {
		if pl.HasHelmet() {
			add(common.EqHelmet, 1, 0)
		} else {
			add(common.EqKevlar, 1, 0)
		}
	}
	rows := s.match.Inventory[start:]
	sort.Slice(rows, func(i, j int) bool { return rows[i].WeaponID < rows[j].WeaponID })
}

// vec3I16 quantises an r3.Vector to three int16s in Hammer units.
func vec3I16(v r3.Vector) (int16, int16, int16) {
	return quantPos(v.X), quantPos(v.Y), quantPos(v.Z)
}

func clampUint8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func clampUint8Int(v int) uint8 { return clampUint8(v) }

func clampUint16(v float64) uint16 {
	if v < 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return uint16(v)
}

func clampUint16Int(v int) uint16 {
	if v < 0 {
		return 0
	}
	if v > 65535 {
		return 65535
	}
	return uint16(v)
}

// tickOffset returns the (tick - lastTick) clamped to [0, 255]. lastTick
// of zero means "never happened" → 255.
func tickOffset(tick, lastTick int) uint8 {
	if lastTick == 0 {
		return 255
	}
	d := tick - lastTick
	if d < 0 {
		return 0
	}
	if d > 255 {
		return 255
	}
	return uint8(d)
}


// playingInOrder returns the playing participants ordered by SteamID64, then by user id.
// The parser keeps them in a map and hands them out in no fixed order; a player gets its
// slot the first time it is seen and rows are written in the order players are visited,
// so without an order of our own two conversions of one demo differ in their bytes.
func playingInOrder(gs demoinfocs.GameState) []*common.Player {
	players := gs.Participants().Playing()
	sortPlayers(players)

	return players
}

func sortPlayers(players []*common.Player) {
	sort.SliceStable(players, func(i, j int) bool {
		a, b := players[i], players[j]
		if a == nil || b == nil {
			return a != nil && b == nil // nil last
		}
		if a.SteamID64 != b.SteamID64 {
			return a.SteamID64 < b.SteamID64
		}

		return a.UserID < b.UserID
	})
}
