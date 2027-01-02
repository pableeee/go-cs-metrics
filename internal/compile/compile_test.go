package compile

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/pableeee/csraw"
)

// testMatch is a made-up match of two rounds with ten players, T and CT taking turns on
// the slots (T on the odd ones) and a coach on slot 10. base is its first tick.
func testMatch(name string, base int, schema string) *csraw.Match {
	m := &csraw.Match{Header: csraw.Header{
		CSRawVersion: 2, CSRawSchemaVersion: schema, DemoHash: "sha256:" + name, Map: "de_example",
		Tickrate: 64, MatchDate: "2025-01-02", Sampling: csraw.Sampling{BaselineHz: 16},
		// Another numbering in every match.
		WeaponTable: map[string]string{"1": "Knife", "2": "C4", "3": "Flashbang", "4": "AK-47", "5": "Smoke Grenade"},
		PlaceTable:  map[string]string{"1": "Site"},
	}}
	if name == "b" {
		m.Header.WeaponTable = map[string]string{"5": "Knife", "4": "C4", "3": "Flashbang", "2": "AK-47", "1": "Smoke Grenade"}
	}
	id := func(n string) uint8 {
		for k, v := range m.Header.WeaponTable {
			if v == n {
				return k[0] - '0'
			}
		}
		panic(n)
	}

	for s := 0; s < 11; s++ {
		m.Header.Players = append(m.Header.Players, csraw.Player{Slot: uint8(s), SteamID: fmt.Sprint(1000 + s), Name: name + fmt.Sprint(s)})
	}

	for n := 1; n <= 2; n++ {
		start := base + (n-1)*10000
		r := csraw.Round{N: n, StartTick: start, FreezeEndTick: start + 1000, BombPlantTick: start + 3000, EndTick: start + 6000, Winner: "T", WinReason: "x"}
		if n == 2 {
			r.BombPlantTick, r.Winner = 0, "CT"
		}
		m.Header.Rounds = append(m.Header.Rounds, r)
		rd, at := int16(n), func(d int) int32 { return int32(start + d) }

		for t := (start + 3) / 4 * 4; t < start+9000; t += 4 {
			for s := 0; s < 11; s++ {
				p := csraw.PlayerSample{Tick: int32(t), Round: rd, PlayerSlot: uint8(s), Team: csraw.TeamCT, Flags: csraw.FlagAlive, ActiveWeaponID: id("AK-47"), PlaceID: 1, PosX: int16(s)}
				if s%2 == 1 {
					p.Team = csraw.TeamT
					p.VisibleEnemiesMask = 1 << 2
				}
				if s == 3 {
					p.Flags |= csraw.FlagIsBombCarrier
				}
				m.PlayerSamples = append(m.PlayerSamples, p)
			}
		}
		for s := 0; s < 10; s++ {
			m.WeaponFires = append(m.WeaponFires, csraw.WeaponFire{Tick: at(1500), Round: rd, ShooterSlot: uint8(s), WeaponID: id("AK-47")})
			if schema >= "2.5" {
				m.Inventory = append(m.Inventory,
					csraw.InventoryItem{Tick: at(1000), Round: rd, PlayerSlot: uint8(s), Reason: csraw.InventoryFreezeEnd, WeaponID: id("AK-47"), Count: 1},
					csraw.InventoryItem{Tick: at(1000), Round: rd, PlayerSlot: uint8(s), Reason: csraw.InventoryFreezeEnd, WeaponID: id("Flashbang"), Count: 2})
			}
		}
		m.WeaponFires = append(m.WeaponFires, csraw.WeaponFire{Tick: at(1600), Round: rd, ShooterSlot: 1, WeaponID: id("Flashbang")})
		// Bought inside the lead: not given a second time.
		m.ItemPickups = append(m.ItemPickups, csraw.ItemPickup{Tick: at(950), Round: rd, PlayerSlot: 1, ItemID: id("AK-47"), FromSlot: -1})
		m.Kills = append(m.Kills,
			csraw.Kill{Tick: at(2000), Round: rd, KillerSlot: 1, VictimSlot: 0, AssisterSlot: -1, WeaponID: id("AK-47")},
			csraw.Kill{Tick: at(5000), Round: rd, KillerSlot: 2, VictimSlot: 1, AssisterSlot: 10, WeaponID: id("AK-47")})
		m.GrenadeThrows = append(m.GrenadeThrows, csraw.GrenadeThrow{Tick: at(1700), Round: rd, ThrowerSlot: 1, GrenadeType: csraw.GrenadeSmoke, ProjectileID: 7})
		m.GrenadeDetonations = append(m.GrenadeDetonations, csraw.GrenadeDetonate{Tick: at(1800), Round: rd, ProjectileID: 7})
		if schema >= "2.6" {
			m.Infernos = append(m.Infernos, csraw.Inferno{Tick: at(3600), Round: rd, InfernoID: uint32(n), ThrowerSlot: 1, EndTick: at(4050)})
			m.InfernoFires = append(m.InfernoFires, csraw.InfernoFire{Tick: at(3600), Round: rd, InfernoID: uint32(n), EndTick: at(4050)})
		}
	}
	return m
}

func build(t *testing.T, opt Options, clips ...Clip) *Result {
	t.Helper()
	b, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range clips {
		if err := b.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	res, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return res
}

var opt = Options{LeadSeconds: 3, AfterPlantSeconds: 10}

func TestJoinsRoundsOfTwoMatches(t *testing.T) {
	a, b := testMatch("a", 501, "2.9.0"), testMatch("b", 90002, "2.8.0")
	res := build(t, opt, Clip{Match: a, Label: "a", Round: 1}, Clip{Match: b, Label: "b", Round: 1}, Clip{Match: a, Label: "a", Round: 2})
	m := res.Match
	h := &m.Header

	if h.MatchType != MatchType || h.CSRawSchemaVersion != "2.8.0" || len(h.Players) != 10 || h.Players[5].StartingTeam != "CT" {
		t.Errorf("header: %+v", h)
	}
	if len(h.Rounds) != 3 {
		t.Fatalf("%d rounds", len(h.Rounds))
	}

	for i, r := range h.Rounds {
		if r.N != i+1 || r.StartTick%4 != 0 {
			t.Errorf("round %d: %+v", i+1, r)
		}
		if i > 0 && r.StartTick <= h.Rounds[i-1].EndTick {
			t.Errorf("round %d starts at %d, before the end of the one before", r.N, r.StartTick)
		}
		if lead := r.FreezeEndTick - r.StartTick; lead < 188 || lead > 192 {
			t.Errorf("round %d: %d ticks of freeze time", r.N, lead)
		}
	}
	if r := h.Rounds[0]; r.EndTick-r.BombPlantTick != 640 || r.BombPlantTick-r.FreezeEndTick != 2000 {
		t.Errorf("the first clip is not cut ten seconds after the plant: %+v", r)
	}
	if r := h.Rounds[2]; r.EndTick-r.FreezeEndTick != 5000 || r.BombPlantTick != 0 || r.TScoreAfter != 2 || r.CTScoreAfter != 1 {
		t.Errorf("the clip without a plant: %+v", r)
	}

	// One sample per player and sample tick, T on the first five slots, in every clip.
	seen := map[[2]int32]bool{}
	for _, s := range m.PlayerSamples {
		k := [2]int32{s.Tick, int32(s.PlayerSlot)}
		if seen[k] || s.Tick%4 != 0 || s.PlayerSlot > 9 || (s.Team == csraw.TeamT) != (s.PlayerSlot < 5) {
			t.Fatalf("sample %+v", s)
		}
		seen[k] = true
		if h.Weapon(s.ActiveWeaponID) != "AK-47" || h.Place(s.PlaceID) != "Site" {
			t.Fatalf("names of sample %+v", s)
		}
		if s.PlayerSlot < 5 && s.VisibleEnemiesMask != 1<<6 { // slot 2 is the second CT
			t.Fatalf("visible enemies %b", s.VisibleEnemiesMask)
		}
	}

	// The late kill lies behind the cut of the clips with a plant. Its assister is the coach.
	if len(m.Kills) != 4 {
		t.Fatalf("%d kills", len(m.Kills))
	}
	if k := m.Kills[3]; k.Round != 3 || k.KillerSlot != 6 || k.VictimSlot != 0 || k.AssisterSlot != -1 || h.Weapon(k.WeaponID) != "AK-47" {
		t.Errorf("kill %+v", k)
	}

	ids := map[uint32]bool{}
	for i, g := range m.GrenadeThrows {
		if ids[g.ProjectileID] || g.ProjectileID != m.GrenadeDetonations[i].ProjectileID {
			t.Errorf("grenade %+v, detonation %+v", g, m.GrenadeDetonations[i])
		}
		ids[g.ProjectileID] = true
	}

	for i, f := range m.Infernos {
		if f.InfernoID != uint32(i+1) || m.InfernoFires[i].InfernoID != f.InfernoID {
			t.Errorf("fire %+v, flame %+v", f, m.InfernoFires[i])
		}
	}
	if end := m.Infernos[0].EndTick; int(end) >= h.Rounds[1].StartTick {
		t.Errorf("the fire of the first clip burns until %d, into the next", end)
	}

	if len(m.ChatCommands) != 3 || m.ChatCommands[1].Text != "Clip 2: b, round 1" {
		t.Errorf("chat: %+v", m.ChatCommands)
	}
}

// Every player has what they held at the freeze end from the first tick of a clip.
func TestPlayersStartWithTheirItems(t *testing.T) {
	for _, schema := range []string{"2.9.0", "2.4.0"} {
		m := build(t, opt, Clip{Match: testMatch("a", 501, schema), Label: "a", Round: 1}).Match
		start := int32(m.Header.Rounds[0].StartTick)

		got := map[string]int{}
		for _, p := range m.ItemPickups {
			if p.Tick == start {
				got[fmt.Sprint(p.PlayerSlot, " ", m.Header.Weapon(p.ItemID))]++
			}
		}

		want := map[string]int{"1 C4": 1}
		for s := 0; s < 10; s++ {
			want[fmt.Sprint(s, " AK-47")] = 1
			if schema == "2.9.0" {
				want[fmt.Sprint(s, " Flashbang")] = 2
			}
		}
		delete(want, "0 AK-47") // bought in the lead
		if schema == "2.4.0" {
			want["0 Flashbang"] = 1 // the one that is thrown
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("schema %s: got %v, want %v", schema, got, want)
		}
		if len(m.Inventory) == 0 {
			t.Errorf("schema %s: no inventory at the freeze end", schema)
		}
	}
}

func TestMixedSchemasLeaveFiresOut(t *testing.T) {
	res := build(t, opt, Clip{Match: testMatch("a", 501, "2.9.0"), Label: "a", Round: 1}, Clip{Match: testMatch("b", 0, "2.5.0"), Label: "b", Round: 1})
	if len(res.Match.Infernos) != 0 || len(res.Match.InfernoFires) != 0 || len(res.Notes) != 1 {
		t.Errorf("%d fires, notes %v", len(res.Match.Infernos), res.Notes)
	}
}

func TestSameClipsSameArchive(t *testing.T) {
	make := func(o Options) *csraw.Match {
		return build(t, o, Clip{Match: testMatch("a", 501, "2.9.0"), Label: "a", Round: 1}, Clip{Match: testMatch("b", 90002, "2.9.0"), Label: "b", Round: 2}).Match
	}
	a, b := make(opt), make(opt)
	if !reflect.DeepEqual(a, b) {
		t.Error("two compilations of the same clips differ")
	}
	if c := make(Options{LeadSeconds: 5, AfterPlantSeconds: 10}); c.Header.DemoHash == a.Header.DemoHash {
		t.Error("another cut has the same hash")
	}

	var buf bytes.Buffer
	if err := csraw.Write(&buf, a); err != nil {
		t.Fatal(err)
	}
	if got, err := csraw.Read(&buf); err != nil || len(got.PlayerSamples) != len(a.PlayerSamples) {
		t.Errorf("read back: %v", err)
	}
}

func TestRefusals(t *testing.T) {
	if _, err := New(Options{LeadSeconds: 1}); err == nil {
		t.Error("a lead of one second was accepted")
	}

	for name, c := range map[string]struct {
		change func(*csraw.Match)
		round  int
		want   string
	}{
		"no such round": {func(*csraw.Match) {}, 9, "no such round"},
		"other map":     {func(m *csraw.Match) { m.Header.Map = "de_other" }, 1, "de_other"},
		"compilation":   {func(m *csraw.Match) { m.Header.MatchType = MatchType }, 1, "compilation"},
		"no freeze end": {func(m *csraw.Match) { m.Header.Rounds[0].FreezeEndTick = 0 }, 1, "freeze time"},
		"four players": {func(m *csraw.Match) {
			for i := range m.PlayerSamples {
				if m.PlayerSamples[i].PlayerSlot == 1 {
					m.PlayerSamples[i].Flags = 0
				}
			}
		}, 1, "4 of its T players"},
	} {
		b, _ := New(opt)
		if err := b.Add(Clip{Match: testMatch("a", 501, "2.9.0"), Label: "a", Round: 1}); err != nil {
			t.Fatal(err)
		}
		rows := len(b.out.PlayerSamples)

		m := testMatch("b", 0, "2.9.0")
		c.change(m)
		if err := b.Add(Clip{Match: m, Label: "b", Round: c.round}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if b.Len() != 1 || len(b.out.PlayerSamples) != rows {
			t.Errorf("%s: the refused clip left something behind", name)
		}
	}
}

// otherSides is testMatch with the two sides exchanged: T on the even slots.
func otherSides(name string, base int, schema string) *csraw.Match {
	m := testMatch(name, base, schema)
	for i := range m.PlayerSamples {
		p := &m.PlayerSamples[i]
		p.Team = csraw.TeamT + csraw.TeamCT - p.Team
		p.Flags &^= csraw.FlagIsBombCarrier
		if p.PlayerSlot == 2 {
			p.Flags |= csraw.FlagIsBombCarrier
		}
	}
	return m
}

func TestFollowedPlayerIsFirst(t *testing.T) {
	o := opt
	o.Follow = "1003" // slot 3: T in testMatch, CT in otherSides

	a, b := testMatch("a", 1000, "2.9.0"), otherSides("b", 500, "2.9.0")
	bld, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		m    *csraw.Match
		side string
	}{{a, "T"}, {b, "CT"}} {
		clip := Clip{Match: c.m, Label: fmt.Sprint(i), Round: 1}
		if side, err := bld.SideOf(clip); err != nil || side != c.side {
			t.Fatalf("clip %d: side %q, error %v, want %q", i, side, err, c.side)
		}
		if err := bld.Add(clip); err != nil {
			t.Fatal(err)
		}
	}
	res, err := bld.Finish()
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, p := range res.Match.Header.Players {
		names = append(names, p.Name+"/"+p.StartingTeam)
	}
	want := "YOU/T Mate 1/T Mate 2/T Mate 3/T Mate 4/T Enemy 1/CT Enemy 2/CT Enemy 3/CT Enemy 4/CT Enemy 5/CT"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("players %s, want %s", got, want)
	}

	// The followed player stood at x = 3 in both matches, on T and then on CT; the first
	// five slots are always of one side.
	seen := map[int16]bool{}
	for _, p := range res.Match.PlayerSamples {
		wantTeam := uint8(csraw.TeamT)
		if (p.PlayerSlot < perSide) == (p.Round == 2) {
			wantTeam = csraw.TeamCT
		}
		if p.Team != wantTeam {
			t.Fatalf("slot %d is on team %d in clip %d", p.PlayerSlot, p.Team, p.Round)
		}
		if p.PlayerSlot == 0 {
			if p.PosX != 3 {
				t.Fatalf("slot 0 is the player at x = %d in clip %d", p.PosX, p.Round)
			}
			seen[p.Round] = true
		}
	}
	if len(seen) != 2 {
		t.Errorf("the followed player has samples in %d clips, want 2", len(seen))
	}

	// Both clips were won by T: one point for each five, and the first point went with its
	// five to the other side.
	if r := res.Match.Header.Rounds; r[0].TScoreAfter != 1 || r[0].CTScoreAfter != 0 || r[1].TScoreAfter != 1 || r[1].CTScoreAfter != 1 {
		t.Errorf("score %d:%d, then %d:%d", r[0].TScoreAfter, r[0].CTScoreAfter, r[1].TScoreAfter, r[1].CTScoreAfter)
	}

	// The bomb goes to its carrier, who is on the second five in the second clip.
	c4 := res.Match.Header.Weapon
	var carriers []uint8
	for _, p := range res.Match.ItemPickups {
		if c4(p.ItemID) == c4Name {
			carriers = append(carriers, p.PlayerSlot)
		}
	}
	if len(carriers) != 2 || carriers[0] != 0 || carriers[1] < perSide {
		t.Errorf("the bomb is given to slots %v", carriers)
	}

	// Another identity than the same clips without a followed player.
	plain := build(t, opt, Clip{Match: a, Label: "0", Round: 1}, Clip{Match: b, Label: "1", Round: 1})
	if plain.Match.Header.DemoHash == res.Match.Header.DemoHash {
		t.Error("the same identity with and without a followed player")
	}
	if plain.Match.Header.Players[0].Name != "T 1" {
		t.Errorf("without a followed player the first is %q", plain.Match.Header.Players[0].Name)
	}
}

func TestFollowedPlayerMustBeThere(t *testing.T) {
	for _, id := range []string{"999", "1010"} { // nobody, and the coach
		o := opt
		o.Follow = id
		b, _ := New(o)
		if err := b.Add(Clip{Match: testMatch("a", 1000, "2.9.0"), Label: "a", Round: 1}); err == nil {
			t.Errorf("a clip without player %s was taken", id)
		}
	}
}
