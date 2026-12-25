package parserv2

import (
	"testing"

	"github.com/golang/geo/r3"
	common "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	st "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/sendtables"

	"github.com/pable/go-cs-metrics/internal/csraw2"
)

// fakeEntity serves PropertyValue from a map; every other method of the
// embedded nil interface would panic, which is what the guarded accessors
// must avoid triggering.
type fakeEntity struct {
	st.Entity
	props map[string]any
}

func (f *fakeEntity) PropertyValue(name string) (st.PropertyValue, bool) {
	v, ok := f.props[name]
	return st.PropertyValue{Any: v}, ok
}

func (f *fakeEntity) Property(string) st.Property { return nil }

func (f *fakeEntity) setFlame(i int, burning bool, x, y, z float32) {
	f.props[flameBurningProp[i]] = burning
	f.props[flamePosProp[i]] = []float32{x, y, z}
}

func TestSmokeWindowAndRadius(t *testing.T) {
	s := newState()
	s.smokes = []activeSmoke{newSmoke(1, r3.Vector{X: 1000}, 640, 64)}
	eye := r3.Vector{X: 1100, Z: 64}

	for _, c := range []struct {
		tick int
		want bool
	}{{640, false}, {687, false}, {688, true}, {1951, true}, {1952, false}} {
		s.now = c.tick
		if got := s.eyeInSmoke(eye); got != c.want {
			t.Errorf("tick %d: eyeInSmoke=%v, want %v", c.tick, got, c.want)
		}
	}

	s.now = 1000
	if s.eyeInSmoke(r3.Vector{X: 1150, Z: 64}) {
		t.Error("eye 150 u away should be outside")
	}
	if s.eyeInSmoke(r3.Vector{X: 1000, Z: 264}) {
		t.Error("eye a floor above should be outside")
	}
	if !s.lineThroughSmoke(r3.Vector{X: 500, Z: 40}, r3.Vector{X: 1500, Z: 40}) {
		t.Error("line through the centre should be blocked")
	}
	if s.lineThroughSmoke(r3.Vector{X: 500, Z: 40}, r3.Vector{X: 800, Z: 40}) {
		t.Error("line ending short of the smoke should not be blocked")
	}
	if s.lineThroughSmoke(r3.Vector{X: 500, Y: 120, Z: 40}, r3.Vector{X: 1500, Y: 120, Z: 40}) {
		t.Error("line grazing the edge should not count as blocked")
	}
}

func TestInfernoTracking(t *testing.T) {
	s := newState()
	s.roundNumber = 3
	ent := &fakeEntity{props: map[string]any{"m_fireCount": int32(1)}}
	ent.setFlame(0, true, 100, 0, 0)
	s.match.Infernos = []csraw2.Inferno{{Tick: 500, EndTick: 500, Round: 3, InfernoID: 1, ThrowerSlot: 2}}
	s.infernos = []*trackedInferno{{entity: ent, ownerSlot: 2, startTick: 500,
		pos: r3.Vector{X: 100}, flames: map[int]*flame{}}}
	// Two molotovs land on the same tick; only the one by slot 2 is ours.
	s.fireDestroys = []fireDestroy{
		{projectileID: 7, ownerSlot: 4, pos: r3.Vector{X: 100}, tick: 500},
		{projectileID: 8, ownerSlot: 2, pos: r3.Vector{X: 130}, tick: 500},
	}

	s.updateInfernos(500)
	if got := s.match.Infernos[0].ProjectileID; got != 8 {
		t.Fatalf("projectile_id=%d, want 8", got)
	}

	ent.props["m_fireCount"] = int32(2)
	ent.setFlame(1, true, 160, 0, 0)
	s.updateInfernos(502)
	if !s.feetInFlames(r3.Vector{X: 220}) || s.feetInFlames(r3.Vector{X: 240}) {
		t.Error("flame reach should cover x=220 but not x=240")
	}
	if s.feetInFlames(r3.Vector{X: 100, Z: 120}) {
		t.Error("player a floor above should not be in flames")
	}

	ent.setFlame(1, false, 160, 0, 0)
	s.updateInfernos(600)
	if s.feetInFlames(r3.Vector{X: 220}) {
		t.Error("extinguished flame still burns")
	}
	s.now = 950
	s.finishUtility()

	inf := s.match.Infernos[0]
	if inf.EndTick != 950 || inf.FireCount != 2 {
		t.Errorf("inferno end/count = %d/%d, want 950/2", inf.EndTick, inf.FireCount)
	}
	fires := s.match.InfernoFires
	if len(fires) != 2 || fires[0].Tick != 500 || fires[0].EndTick != 950 ||
		fires[1].Tick != 502 || fires[1].EndTick != 600 || fires[1].InfernoID != 1 || fires[1].Round != 3 {
		t.Errorf("fires: %+v", fires)
	}
}

// TestInfernoMissingProps: an entity without the fire props yields no flames
// and must not panic.
func TestInfernoMissingProps(t *testing.T) {
	s := newState()
	s.match.Infernos = []csraw2.Inferno{{}}
	s.infernos = []*trackedInferno{{entity: &fakeEntity{props: map[string]any{"m_fireCount": int32(3)}},
		flames: map[int]*flame{}}}
	s.updateInfernos(10)
	if len(s.match.InfernoFires) != 0 {
		t.Errorf("want no flames, got %d", len(s.match.InfernoFires))
	}
}

func TestResolveDamageLinks(t *testing.T) {
	burning := func(pid uint32, owner int8, x float64) *trackedInferno {
		return &trackedInferno{projectileID: pid, ownerSlot: owner,
			flames: map[int]*flame{0: {pos: r3.Vector{X: x}, burning: true}}}
	}
	cases := []struct {
		name     string
		weapon   common.EquipmentType
		engine   string
		attacker int8
		setup    func(s *state)
		wantID   uint32
		wantLink uint8
	}{
		{"he own blast", common.EqHE, "hegrenade", 1, func(s *state) {
			s.heBlasts = []heBlast{{5, 1, r3.Vector{X: 200}}, {6, 2, r3.Vector{X: 10}}}
		}, 5, csraw2.ProjectileLinkUnique},
		{"he two own blasts same tick", common.EqHE, "hegrenade", 1, func(s *state) {
			s.heBlasts = []heBlast{{5, 1, r3.Vector{X: 200}}, {6, 1, r3.Vector{X: 10}}}
		}, 6, csraw2.ProjectileLinkAmbiguous},
		{"he impact without position", common.EqHE, "hegrenade", 1, func(s *state) {
			s.activeProjectiles[9] = &activeProjectile{projectileID: 5, grenadeType: csraw2.GrenadeHE, ownerSlot: 1}
		}, 0, csraw2.ProjectileLinkNone},
		{"burn single fire", common.EqIncendiary, "inferno", 1, func(s *state) {
			s.infernos = []*trackedInferno{burning(7, 1, 50), burning(8, 2, 0)}
		}, 7, csraw2.ProjectileLinkUnique},
		{"burn overlapping own fires", common.EqMolotov, "inferno", 1, func(s *state) {
			s.infernos = []*trackedInferno{burning(7, 1, 50), burning(8, 1, 90)}
		}, 7, csraw2.ProjectileLinkAmbiguous},
		{"burn second own fire out of reach", common.EqMolotov, "inferno", 1, func(s *state) {
			s.infernos = []*trackedInferno{burning(7, 1, 50), burning(8, 1, 180)}
		}, 7, csraw2.ProjectileLinkUnique},
		{"bullet", common.EqAK47, "ak47", 1, func(s *state) {
			s.heBlasts = []heBlast{{5, 1, r3.Vector{}}}
		}, 0, csraw2.ProjectileLinkNone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newState()
			c.setup(s)
			s.match.Damages = []csraw2.Damage{{AttackerSlot: c.attacker}}
			s.queueDamageLink(0, c.weapon, c.engine)
			s.resolveDamageLinks(100)
			d := s.match.Damages[0]
			if d.ProjectileID != c.wantID || d.ProjectileLink != c.wantLink {
				t.Errorf("got %d/%d, want %d/%d", d.ProjectileID, d.ProjectileLink, c.wantID, c.wantLink)
			}
		})
	}
}
