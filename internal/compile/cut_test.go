package compile

import (
	"slices"
	"testing"

	"github.com/pableeee/csraw"
)

// A clip that begins in the middle of a round tells in its freeze time what came before.
func TestClipBeginsInTheMiddleOfARound(t *testing.T) {
	src := testMatch("a", 0, "2.9.0") // round 1: freeze end 1000, slot 0 dies at 2000, slot 1 at 5000
	weapon := func(name string) uint8 {
		for id := uint8(1); id < 9; id++ {
			if src.Header.Weapon(id) == name {
				return id
			}
		}
		t.Fatal(name)
		return 0
	}

	// Nobody dead has samples, and the bomb is planted by slot 3 at 3000.
	var alive []csraw.PlayerSample
	for _, s := range src.PlayerSamples {
		if s.Round == 1 && (s.PlayerSlot == 0 && s.Tick > 2000 || s.PlayerSlot == 1 && s.Tick > 5000) {
			continue
		}
		if s.Tick >= 3000 {
			s.Flags &^= csraw.FlagIsBombCarrier
		}
		s.HP, s.VelX = 77, 200
		alive = append(alive, s)
	}
	src.PlayerSamples = alive
	src.BombActions = []csraw.BombAction{{Tick: 3000, Round: 1, Action: csraw.BombActionPlantComplete, PlayerSlot: 3}}
	src.Inventory = append(src.Inventory,
		csraw.InventoryItem{Tick: 2000, Round: 1, PlayerSlot: 0, Reason: csraw.InventoryDeath, WeaponID: weapon("Knife"), Count: 1})
	// Slot 3 throws one of its two flashes before the cut.
	src.WeaponFires = append(src.WeaponFires, csraw.WeaponFire{Tick: 4000, Round: 1, ShooterSlot: 3, WeaponID: weapon("Flashbang")})

	// At the cut (tick 4360): a smoke that popped at 4100, one that is over, and an HE in
	// the air; a fire that burns and one that is out.
	src.GrenadeThrows = append(src.GrenadeThrows,
		csraw.GrenadeThrow{Tick: 4000, Round: 1, ThrowerSlot: 3, GrenadeType: csraw.GrenadeSmoke, ProjectileID: 20},
		csraw.GrenadeThrow{Tick: 4300, Round: 1, ThrowerSlot: 2, GrenadeType: csraw.GrenadeHE, ProjectileID: 21})
	src.GrenadeDetonations = append(src.GrenadeDetonations,
		csraw.GrenadeDetonate{Tick: 4100, Round: 1, GrenadeType: csraw.GrenadeSmoke, ProjectileID: 20, PosX: 50},
		csraw.GrenadeDetonate{Tick: 4404, Round: 1, GrenadeType: csraw.GrenadeHE, ProjectileID: 21})
	for tick := int32(4300); tick < 5400; tick += 2 {
		src.ProjectileSamples = append(src.ProjectileSamples, csraw.ProjectileSample{Tick: tick, Round: 1, ProjectileID: 20, OwnerSlot: 3, PosX: 50})
		if tick < 4404 {
			src.ProjectileSamples = append(src.ProjectileSamples, csraw.ProjectileSample{Tick: tick, Round: 1, ProjectileID: 21, OwnerSlot: 2, PosX: int16(tick - 4300)})
		}
	}
	src.Infernos = append(src.Infernos, csraw.Inferno{Tick: 4200, Round: 1, InfernoID: 9, ThrowerSlot: 3, EndTick: 4600})
	src.InfernoFires = append(src.InfernoFires,
		csraw.InfernoFire{Tick: 4200, Round: 1, InfernoID: 9, EndTick: 4300},
		csraw.InfernoFire{Tick: 4210, Round: 1, InfernoID: 9, EndTick: 4600})
	src.Flashes = []csraw.Flash{{Tick: 4296, Round: 1, AttackerSlot: 1, VictimSlot: 2, FlashDurationMS: 3000}}

	if got := DeathTick(src, 1, "1001"); got != 5000 {
		t.Fatalf("the death is at %d", got)
	}

	o := Options{LeadSeconds: 3, BeforeSeconds: 10, AfterSeconds: 3, Follow: "1001"}
	res := build(t, o, Clip{Match: testMatch("c", 0, "2.9.0"), Label: "c", Round: 1}, Clip{Match: src, Label: "a", Round: 1, At: 5000})
	m, h := res.Match, &res.Match.Header
	r := h.Rounds[1]
	if r.FreezeEndTick-r.StartTick != 192 || r.EndTick-r.FreezeEndTick != 640+192 {
		t.Fatalf("the clip is %+v", r)
	}
	play, told := int32(r.FreezeEndTick), int32(r.StartTick)+8

	alivePlay := 0
	for _, s := range m.PlayerSamples {
		if s.Round != 2 {
			continue
		}
		if s.HP != 77 || s.Tick < play && s.VelX != 0 || s.Tick >= play && s.VelX != 200 {
			t.Fatalf("sample %+v", s)
		}
		if s.Tick == play {
			alivePlay++
		}
	}
	if alivePlay != 9 {
		t.Errorf("%d players live when the clip goes on, want 9", alivePlay)
	}

	// Slot 0 was CT, the first of the other side; its death and the plant are told again.
	var kills []csraw.Kill
	for _, k := range m.Kills {
		if k.Round == 2 {
			kills = append(kills, k)
		}
	}
	if len(kills) != 2 || kills[0].VictimSlot != 5 || kills[0].Tick != told+4 || kills[1].VictimSlot != 0 || kills[1].Tick != play+640 {
		t.Errorf("kills %+v", kills)
	}
	if b := m.BombActions; len(b) != 1 || b[0].Tick != told || b[0].PlayerSlot != 1 || r.BombPlantTick != int(told) {
		t.Errorf("plant %+v, round %+v", b, r)
	}

	var throws []csraw.GrenadeThrow
	for _, g := range m.GrenadeThrows {
		if g.Round == 2 {
			throws = append(throws, g)
		}
	}
	if len(throws) != 2 || throws[0].Tick != told || throws[0].ThrowPosX != 50 || throws[1].Tick != play || throws[1].ThrowPosX != 58 {
		t.Errorf("grenades %+v", throws)
	}
	lastSmoke := int32(0)
	for _, p := range m.ProjectileSamples {
		if p.ProjectileID == throws[0].ProjectileID {
			lastSmoke = max(lastSmoke, p.Tick)
		}
	}
	if want := play + (4100 + 18*64 - 4360) - 2; lastSmoke != want {
		t.Errorf("the smoke is there until %d, want %d", lastSmoke, want)
	}

	var fires []csraw.Inferno
	for _, f := range m.Infernos {
		if f.Round == 2 {
			fires = append(fires, f)
		}
	}
	if len(fires) != 1 || fires[0].Tick != told || fires[0].EndTick != play+240 {
		t.Errorf("fires %+v", fires)
	}
	flames := 0
	for _, f := range m.InfernoFires {
		if f.InfernoID == fires[0].InfernoID {
			flames++
		}
	}
	if flames != 1 {
		t.Errorf("%d flames burn, want 1", flames)
	}
	if f := m.Flashes; len(f) != 1 || f[0].Tick != play || f[0].FlashDurationMS != 2000 {
		t.Errorf("flashes %+v", f)
	}

	flashes := map[uint8]uint8{}
	for _, v := range m.Inventory {
		if v.Round == 2 && v.Reason == csraw.InventoryFreezeEnd && h.Weapon(v.WeaponID) == "Flashbang" {
			flashes[v.PlayerSlot] = v.Count
		}
	}
	if flashes[1] != 1 || flashes[2] != 2 || flashes[5] != 0 {
		t.Errorf("flashbangs by slot: %v", flashes)
	}
}

// What comes after the end of a clip, in its tail, is not the round's.
func TestPlantInTheTailIsNotTheRounds(t *testing.T) {
	src := testMatch("a", 0, "2.9.0") // slot 0 dies at 2000, the header has a plant at 3000
	src.Header.Rounds[0].BombPlantTick = 2100
	src.BombActions = []csraw.BombAction{{Tick: 2100, Round: 1, Action: csraw.BombActionPlantComplete, PlayerSlot: 3}}
	o := Options{LeadSeconds: 3, BeforeSeconds: 5, AfterSeconds: 1, Follow: "1000"}

	m := build(t, o, Clip{Match: src, Round: 1, At: 2000}).Match
	if r := m.Header.Rounds[0]; len(m.BombActions) != 1 || r.BombPlantTick != 0 || r.FirstKillTick == 0 {
		t.Errorf("rows %+v, round %+v", m.BombActions, r)
	}

	// A plant before the cut that only the header has gives no tick outside the clip.
	src.Header.Rounds[0].BombPlantTick, src.BombActions = 1100, nil
	if r := build(t, o, Clip{Match: src, Round: 1, At: 2000}).Match.Header.Rounds[0]; r.BombPlantTick != 0 {
		t.Errorf("round %+v", r)
	}
}

func TestClipNearTheFreezeEndIsNotCut(t *testing.T) {
	o := Options{LeadSeconds: 3, BeforeSeconds: 20, AfterSeconds: 1, Follow: "1000"}
	r := build(t, o, Clip{Match: testMatch("a", 0, "2.9.0"), Round: 1, At: 2000}).Match.Header.Rounds[0]
	if r.EndTick-r.FreezeEndTick != 1064 || r.FreezeEndTick-r.StartTick != 192 {
		t.Errorf("the clip is %+v", r)
	}

	b, _ := New(o)
	if err := b.Add(Clip{Match: testMatch("a", 0, "2.9.0"), Round: 1, At: 9000}); err == nil {
		t.Error("a moment outside the round was taken")
	}
}

func TestInventoryAt(t *testing.T) {
	m := testMatch("a", 0, "2.9.0")
	m.Header.WeaponTable = map[string]string{"1": "Knife", "2": "AK-47", "3": "M4A4", "4": "Glock-18", "5": "USP-S", "6": "Smoke Grenade"}
	snap := func(tick int32, reason uint8, ids ...uint8) {
		for _, id := range ids {
			m.Inventory = append(m.Inventory, csraw.InventoryItem{Tick: tick, PlayerSlot: 3, Reason: reason, WeaponID: id, Count: 1})
		}
	}
	m.Inventory = nil
	snap(1000, csraw.InventoryFreezeEnd, 1, 3, 4, 6)
	// An AK taken from the ground without a row of the drop, the smoke thrown, and after
	// tick 2000 another pistol.
	m.ItemPickups = []csraw.ItemPickup{{Tick: 1500, PlayerSlot: 3, ItemID: 2}, {Tick: 2500, PlayerSlot: 3, ItemID: 5}}
	m.WeaponFires = []csraw.WeaponFire{{Tick: 1600, ShooterSlot: 3, WeaponID: 6}, {Tick: 1700, ShooterSlot: 3, WeaponID: 2, ClipAmmoAfter: 12}}
	snap(3000, csraw.InventoryDeath, 1, 2, 5)

	// The Glock is not seen before the cut; its next shot tells. The AK is reloaded in the hands.
	m.WeaponFires = append(m.WeaponFires, csraw.WeaponFire{Tick: 2200, ShooterSlot: 3, WeaponID: 4, ClipAmmoAfter: 17})
	m.Inventory = slices.DeleteFunc(m.Inventory, func(v csraw.InventoryItem) bool { return v.WeaponID == 4 })
	m.ItemPickups = append(m.ItemPickups, csraw.ItemPickup{Tick: 1400, PlayerSlot: 3, ItemID: 4})
	m.PlayerSamples = []csraw.PlayerSample{{Tick: 1900, PlayerSlot: 3, ActiveWeaponID: 2, ClipAmmo: 30}, {Tick: 2000, PlayerSlot: 3, ActiveWeaponID: 2, ClipAmmo: 29}}

	items, clips := inventoryAt(m, 3, 1000, 2000, 6000)
	if len(items) != 3 || items[1] != 1 || items[2] != 1 || items[4] != 1 || clips[2] != 30 || clips[4] != 18 {
		t.Errorf("items %v, magazines %v", items, clips)
	}

	// Without a sample or a shot, the next snapshot tells.
	m.PlayerSamples, m.WeaponFires = nil, m.WeaponFires[:1]
	for i := range m.Inventory {
		if v := &m.Inventory[i]; v.Tick == 3000 && v.WeaponID == 2 {
			v.ClipAmmo = 21
		}
	}
	if _, clips := inventoryAt(m, 3, 1000, 2000, 6000); clips[2] != 21 {
		t.Errorf("magazines %v", clips)
	}
}
