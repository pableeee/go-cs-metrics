package parserv2

import (
	"fmt"
	"math"

	"github.com/golang/geo/r3"
	demoinfocs "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs"
	common "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/events"
	st "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/sendtables"

	"github.com/pable/go-cs-metrics/internal/csraw2"
)

// Utility tracking (schema 2.6.0): which smokes and flames exist right now,
// which thrown grenade each damage row came from, and where each
// molotov/incendiary burned. The geometry constants were calibrated against
// engine-side data; docs/csraw-v2-spec.md ("Smoke and fire geometry") has
// the measurements.

const (
	// A smoke is modelled as a sphere around a point slightly above the
	// detonation, opaque for a fixed window. smokegrenade_expired is not
	// used as the end: it fires ~1.5 s after the smoke stops blocking sight.
	smokeRadius       = 144.0
	smokeCoreRadius   = 100.0 // a line passing closer than this counts as blocked
	smokeCentreHeight = 40.0
	smokeOpaqueFrom   = 0.75 // seconds after detonation
	smokeOpaqueTo     = 20.5

	// A flame burns a player whose origin is within flameReach horizontally
	// and between flameBelow under and flameAbove over the flame.
	flameReach = 70.0
	flameBelow = 20.0
	flameAbove = 80.0

	// Damage-link search limits, deliberately looser than the flame reach:
	// burn ticks can land just after a flame went out or the player left it.
	burnLinkTicks   = 16
	burnLinkMaxDist = 200.0
	burnLinkRival   = 110.0 // another fire this close makes the link ambiguous
	impactMaxDist   = 200.0

	maxFlames = 64 // size of the engine's per-inferno flame arrays
)

type activeSmoke struct {
	entityID int
	centre   r3.Vector
	from, to int // opaque while from <= tick < to
}

type flame struct {
	pos     r3.Vector
	row     int // index into Match.InfernoFires
	burning bool
	last    int // last tick seen burning
}

type trackedInferno struct {
	entity       st.Entity
	row          int // index into Match.Infernos
	projectileID uint32
	ownerSlot    int8
	pos          r3.Vector
	startTick    int
	flames       map[int]*flame // by engine flame index
}

// fireDestroy is a molotov/incendiary projectile that just disappeared, which
// happens on the tick its fire starts.
type fireDestroy struct {
	projectileID uint32
	ownerSlot    int8
	pos          r3.Vector
	tick         int
}

// heBlast is an HE that exploded during the current frame.
type heBlast struct {
	projectileID uint32
	ownerSlot    int8
	pos          r3.Vector
}

// pendingLink is a grenade damage row waiting for the end of the frame, when
// every detonation and fire of the same tick is known whatever the event order.
type pendingLink struct {
	row         int
	grenadeType uint8
	burn        bool
}

// linkCandidate is one grenade that could have caused a damage row.
type linkCandidate struct {
	projectileID uint32
	dist         float64
}

// ── Smokes ──────────────────────────────────────────────────────────────────

func (s *state) onSmokeStart(p demoinfocs.Parser, e events.SmokeStart) {
	if s.roundNumber == 0 || e.Position == (r3.Vector{}) {
		return
	}
	tickrate := p.TickRate()
	if tickrate <= 0 {
		tickrate = 64
	}
	s.smokes = append(s.smokes, newSmoke(e.GrenadeEntityID, e.Position, p.GameState().IngameTick(), tickrate))
}

func newSmoke(entityID int, detonation r3.Vector, tick int, tickrate float64) activeSmoke {
	return activeSmoke{
		entityID: entityID,
		centre:   detonation.Add(r3.Vector{Z: smokeCentreHeight}),
		from:     tick + int(smokeOpaqueFrom*tickrate),
		to:       tick + int(smokeOpaqueTo*tickrate),
	}
}

func (s *state) onSmokeExpired(e events.SmokeExpired) {
	kept := s.smokes[:0]
	for _, sm := range s.smokes {
		if sm.entityID != e.GrenadeEntityID {
			kept = append(kept, sm)
		}
	}
	s.smokes = kept
}

// eyeInSmoke reports whether a point is inside an opaque smoke at s.now.
func (s *state) eyeInSmoke(eye r3.Vector) bool {
	for _, sm := range s.smokes {
		if s.now >= sm.from && s.now < sm.to && eye.Sub(sm.centre).Norm() <= smokeRadius {
			return true
		}
	}
	return false
}

// lineThroughSmoke reports whether the segment a-b crosses the core of an
// opaque smoke at s.now.
func (s *state) lineThroughSmoke(a, b r3.Vector) bool {
	for _, sm := range s.smokes {
		if s.now >= sm.from && s.now < sm.to && segmentDistance(a, b, sm.centre) <= smokeCoreRadius {
			return true
		}
	}
	return false
}

// segmentDistance is the distance from c to the closest point of segment a-b.
func segmentDistance(a, b, c r3.Vector) float64 {
	ab := b.Sub(a)
	t := 0.0
	if l := ab.Norm2(); l > 0 {
		t = math.Max(0, math.Min(1, c.Sub(a).Dot(ab)/l))
	}
	return a.Add(ab.Mul(t)).Sub(c).Norm()
}

func eyePosition(p *common.Player) r3.Vector {
	h := standingEyeHeight
	if p.IsDucking() {
		h = crouchEyeHeight
	}
	return p.Position().Add(r3.Vector{Z: h})
}

// ── Fires ───────────────────────────────────────────────────────────────────

// noteFireDestroy remembers a destroyed molotov projectile so the inferno
// starting on the same tick can be tied to its throw.
func (s *state) noteFireDestroy(tick int, ap *activeProjectile) {
	if ap == nil || ap.grenadeType != csraw2.GrenadeMolotov {
		return
	}
	pos, _ := entityPosition(ap.entity)
	s.fireDestroys = append(s.fireDestroys, fireDestroy{ap.projectileID, ap.ownerSlot, pos, tick})
}

func (s *state) onInfernoStart(p demoinfocs.Parser, e events.InfernoStart) {
	if s.roundNumber == 0 || e.Inferno == nil || e.Inferno.Entity == nil {
		return
	}
	ent := e.Inferno.Entity
	tick := p.GameState().IngameTick()
	pos, _ := entityPosition(ent)
	inf := &trackedInferno{
		entity:    ent,
		row:       len(s.match.Infernos),
		ownerSlot: s.knownSlot(e.Inferno.Thrower()),
		pos:       pos,
		startTick: tick,
		flames:    map[int]*flame{},
	}
	infType, _ := entityInt(ent, "m_nInfernoType")
	x, y, z := vec3I16(pos)
	s.match.Infernos = append(s.match.Infernos, csraw2.Inferno{
		Tick:         int32(tick),
		Round:        int16(s.roundNumber),
		InfernoID:    s.nextInfernoID,
		ThrowerSlot:  inf.ownerSlot,
		IsIncendiary: infType == 1,
		EndTick:      int32(tick),
		PosX:         x,
		PosY:         y,
		PosZ:         z,
	})
	s.nextInfernoID++
	s.infernos = append(s.infernos, inf)
}

// onInfernoExpired fires when the entity goes away: long after burn-out, or
// at a round reset with flames still burning.
func (s *state) onInfernoExpired(p demoinfocs.Parser, e events.InfernoExpired) {
	if e.Inferno == nil {
		return
	}
	for i, inf := range s.infernos {
		if inf.entity == e.Inferno.Entity {
			s.extinguish(inf, p.GameState().IngameTick())
			s.infernos = append(s.infernos[:i], s.infernos[i+1:]...)
			return
		}
	}
}

// extinguish closes every flame of inf still burning at tick.
func (s *state) extinguish(inf *trackedInferno, tick int) {
	for _, f := range inf.flames {
		if f.burning {
			s.closeFlame(inf, f, tick)
		}
	}
}

func (s *state) closeFlame(inf *trackedInferno, f *flame, tick int) {
	f.burning = false
	s.match.InfernoFires[f.row].EndTick = int32(tick)
	if row := &s.match.Infernos[inf.row]; row.EndTick < int32(tick) {
		row.EndTick = int32(tick)
	}
}

// updateInfernos links new infernos to their throw and records flames being
// lit and put out. Runs once per frame, before samples are emitted.
func (s *state) updateInfernos(tick int) {
	s.now = tick
	for _, inf := range s.infernos {
		if inf.projectileID == 0 && tick-inf.startTick <= 1 {
			s.linkInferno(inf)
		}
		n, _ := entityInt(inf.entity, "m_fireCount")
		for i := 0; i < min(n, maxFlames); i++ {
			burning := entityBool(inf.entity, flameBurningProp[i])
			f := inf.flames[i]
			switch {
			case burning && (f == nil || !f.burning):
				pos, ok := entityVec(inf.entity, flamePosProp[i])
				if !ok {
					continue
				}
				x, y, z := vec3I16(pos)
				inf.flames[i] = &flame{pos: pos, row: len(s.match.InfernoFires), burning: true, last: tick}
				row := &s.match.Infernos[inf.row]
				row.FireCount = clampUint8(int(row.FireCount) + 1)
				s.match.InfernoFires = append(s.match.InfernoFires, csraw2.InfernoFire{
					Tick: int32(tick), Round: row.Round, InfernoID: row.InfernoID,
					EndTick: int32(tick), PosX: x, PosY: y, PosZ: z,
				})
			case burning:
				f.last = tick
			case f != nil && f.burning:
				s.closeFlame(inf, f, tick)
			}
		}
	}
	kept := s.fireDestroys[:0]
	for _, d := range s.fireDestroys {
		if tick-d.tick <= 1 {
			kept = append(kept, d)
		}
	}
	s.fireDestroys = kept
}

// linkInferno ties inf to the nearest unclaimed projectile of the same
// thrower that disappeared as the fire started.
func (s *state) linkInferno(inf *trackedInferno) {
	best, bestDist := -1, math.Inf(1)
	for i, d := range s.fireDestroys {
		if inf.ownerSlot >= 0 && d.ownerSlot != inf.ownerSlot {
			continue
		}
		if dist := d.pos.Sub(inf.pos).Norm(); dist < bestDist {
			best, bestDist = i, dist
		}
	}
	if best < 0 {
		return
	}
	inf.projectileID = s.fireDestroys[best].projectileID
	s.match.Infernos[inf.row].ProjectileID = inf.projectileID
	s.fireDestroys = append(s.fireDestroys[:best], s.fireDestroys[best+1:]...)
}

// feetInFlames reports whether a player origin is within reach of a flame
// burning as of the last updateInfernos.
func (s *state) feetInFlames(pos r3.Vector) bool {
	for _, inf := range s.infernos {
		for _, f := range inf.flames {
			if !f.burning {
				continue
			}
			dz := pos.Z - f.pos.Z
			if dz >= -flameBelow && dz <= flameAbove && math.Hypot(pos.X-f.pos.X, pos.Y-f.pos.Y) <= flameReach {
				return true
			}
		}
	}
	return false
}

// finishUtility closes flames still burning when the demo ends.
func (s *state) finishUtility() {
	for _, inf := range s.infernos {
		s.extinguish(inf, s.now)
	}
}

// ── Damage → grenade links ──────────────────────────────────────────────────

// queueDamageLink registers a damage row for resolveDamageLinks if a grenade
// caused it. The engine reports burns with weapon "inferno" and impact hits
// with the grenade's own name.
func (s *state) queueDamageLink(row int, t common.EquipmentType, engineWeapon string) {
	if gt := grenadeTypeFromEquipment(t); gt != 0 {
		s.pendingLinks = append(s.pendingLinks, pendingLink{row, gt, engineWeapon == "inferno"})
	}
}

// resolveDamageLinks matches this frame's grenade damage to a thrown grenade
// of the same thrower: an HE that exploded on this tick, a fire that was
// burning, or else (impact hits) a grenade in flight next to the victim.
func (s *state) resolveDamageLinks(tick int) {
	for _, pl := range s.pendingLinks {
		d := &s.match.Damages[pl.row]
		victim := r3.Vector{X: float64(d.VictimPosX), Y: float64(d.VictimPosY), Z: float64(d.VictimPosZ)}
		mine := func(owner int8) bool { return d.AttackerSlot < 0 || owner == d.AttackerSlot }

		var cands []linkCandidate
		rival := math.Inf(1)
		switch {
		case pl.burn:
			rival = burnLinkRival
			for _, inf := range s.infernos {
				if inf.projectileID == 0 || !mine(inf.ownerSlot) {
					continue
				}
				if dist := inf.burnDistance(victim, tick); dist <= burnLinkMaxDist {
					cands = append(cands, linkCandidate{inf.projectileID, dist})
				}
			}
		case pl.grenadeType == csraw2.GrenadeHE:
			for _, b := range s.heBlasts {
				if mine(b.ownerSlot) {
					cands = append(cands, linkCandidate{b.projectileID, b.pos.Sub(victim).Norm()})
				}
			}
		}
		if len(cands) == 0 && !pl.burn {
			for _, ap := range s.activeProjectiles {
				if ap.grenadeType != pl.grenadeType || ap.detonated || !mine(ap.ownerSlot) {
					continue
				}
				pos, ok := entityPosition(ap.entity)
				if !ok {
					continue
				}
				if dist := pos.Sub(victim).Norm(); dist <= impactMaxDist {
					cands = append(cands, linkCandidate{ap.projectileID, dist})
				}
			}
		}
		d.ProjectileID, d.ProjectileLink = pickLink(cands, rival)
	}
	s.pendingLinks = s.pendingLinks[:0]
	s.heBlasts = s.heBlasts[:0]
}

// pickLink returns the nearest candidate. The link is ambiguous when any
// other candidate lies within rival of the victim.
func pickLink(cands []linkCandidate, rival float64) (uint32, uint8) {
	if len(cands) == 0 {
		return 0, csraw2.ProjectileLinkNone
	}
	best := 0
	for i, c := range cands {
		b := cands[best]
		if c.dist < b.dist || (c.dist == b.dist && c.projectileID < b.projectileID) {
			best = i
		}
	}
	link := csraw2.ProjectileLinkUnique
	for i, c := range cands {
		if i != best && c.dist <= rival {
			link = csraw2.ProjectileLinkAmbiguous
		}
	}
	return cands[best].projectileID, link
}

// burnDistance is the distance from pos to the nearest flame that burned
// within the last burnLinkTicks, +Inf if none did.
func (inf *trackedInferno) burnDistance(pos r3.Vector, tick int) float64 {
	best := math.Inf(1)
	for _, f := range inf.flames {
		if f.burning || tick-f.last <= burnLinkTicks {
			best = math.Min(best, f.pos.Sub(pos).Norm())
		}
	}
	return best
}

// ── Entity access ───────────────────────────────────────────────────────────

// knownSlot is slotForOptional without allocating a slot for a new player.
func (s *state) knownSlot(p *common.Player) int8 {
	if p == nil {
		return -1
	}
	if slot, ok := s.slotByID[p.SteamID64]; ok {
		return int8(slot)
	}
	return -1
}

var flameBurningProp, flamePosProp = func() (b, p [maxFlames]string) {
	for i := range b {
		b[i] = fmt.Sprintf("m_bFireIsBurning.%04d", i)
		p[i] = fmt.Sprintf("m_firePositions.%04d", i)
	}
	return b, p
}()

// The helpers below return ok=false (or false) for a missing prop, where
// demoinfocs' own accessors would panic.

func entityPosition(ent st.Entity) (r3.Vector, bool) {
	if ent == nil || ent.Property("CBodyComponent.m_cellX") == nil {
		return r3.Vector{}, false
	}
	pos := ent.Position()
	return pos, pos != (r3.Vector{})
}

func entityInt(ent st.Entity, prop string) (int, bool) {
	v, ok := ent.PropertyValue(prop)
	if !ok {
		return 0, false
	}
	switch x := v.Any.(type) {
	case int32:
		return int(x), true
	case uint32:
		return int(x), true
	case int64:
		return int(x), true
	case uint64:
		return int(x), true
	}
	return 0, false
}

func entityBool(ent st.Entity, prop string) bool {
	v, ok := ent.PropertyValue(prop)
	if !ok {
		return false
	}
	b, _ := v.Any.(bool)
	return b
}

func entityVec(ent st.Entity, prop string) (r3.Vector, bool) {
	v, ok := ent.PropertyValue(prop)
	if !ok {
		return r3.Vector{}, false
	}
	switch x := v.Any.(type) {
	case [3]float32:
		return v.R3Vec(), true
	case []float32:
		if len(x) >= 3 {
			return v.R3Vec(), true
		}
	}
	return r3.Vector{}, false
}
