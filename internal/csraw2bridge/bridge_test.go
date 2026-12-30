package csraw2bridge

import (
	"testing"
	"time"

	"github.com/pable/go-cs-metrics/internal/csraw2"
	"github.com/pable/go-cs-metrics/internal/model"
)

func TestToRawMatch_HappyPath(t *testing.T) {
	m := newSyntheticMatch()
	raw, err := ToRawMatch(m)
	if err != nil {
		t.Fatalf("ToRawMatch: %v", err)
	}

	// Top-level metadata.
	if raw.MapName != "de_nuke" {
		t.Errorf("MapName=%q want de_nuke", raw.MapName)
	}
	if raw.DemoHash != "abc123" {
		t.Errorf("DemoHash=%q (sha256 prefix should be stripped) want abc123", raw.DemoHash)
	}
	if raw.Tickrate != 64 {
		t.Errorf("Tickrate=%v want 64", raw.Tickrate)
	}

	// Roster: PlayerNames and PlayerTeams populated from header + samples.
	if name := raw.PlayerNames[1001]; name != "alice" {
		t.Errorf("PlayerNames[1001]=%q want alice", name)
	}
	if raw.PlayerTeams[1001] != model.TeamT {
		t.Errorf("PlayerTeams[1001]=%v want T", raw.PlayerTeams[1001])
	}

	// Single round propagated; PlayerEndState alive=true (sample HP=100),
	// equip values from the freeze-end sample.
	if len(raw.Rounds) != 1 {
		t.Fatalf("rounds=%d want 1", len(raw.Rounds))
	}
	r := raw.Rounds[0]
	if r.WinnerTeam != model.TeamT {
		t.Errorf("winner=%v want T", r.WinnerTeam)
	}
	if r.PlayerEndState[1001].IsAlive != true {
		t.Errorf("alice IsAlive=%v want true", r.PlayerEndState[1001].IsAlive)
	}
	if r.PlayerEquipValues[1001] != 4750 {
		t.Errorf("alice equip=%d want 4750", r.PlayerEquipValues[1001])
	}

	// Kill conversion: weapon_id=7 → "ak47", yaw -13500 (1/100°) → 225°.
	if len(raw.Kills) != 1 {
		t.Fatalf("kills=%d want 1", len(raw.Kills))
	}
	k := raw.Kills[0]
	if k.Weapon != "ak47" {
		t.Errorf("kill weapon=%q want ak47", k.Weapon)
	}
	if k.KillerSteamID != 1001 || k.VictimSteamID != 1002 {
		t.Errorf("kill steam ids=(%d,%d) want (1001,1002)", k.KillerSteamID, k.VictimSteamID)
	}
	if k.VictimYawDeg != 225 {
		t.Errorf("victim yaw=%v want 225 (-135 wrapped to 0–360)", k.VictimYawDeg)
	}
	if k.KillerTeam != model.TeamT || k.VictimTeam != model.TeamCT {
		t.Errorf("kill teams=(%v,%v) want (T,CT)", k.KillerTeam, k.VictimTeam)
	}

	// Damage: HitGroup id=2 → "chest"; world damage filtered.
	if len(raw.Damages) != 1 {
		t.Fatalf("damages=%d want 1 (world damage filtered)", len(raw.Damages))
	}
	if raw.Damages[0].HitGroup != "chest" {
		t.Errorf("hit_group=%q want chest", raw.Damages[0].HitGroup)
	}

	// WeaponFire: knife fire filtered, ak47 fire kept; speed = sqrt(34² + 0²) = 34.
	if len(raw.WeaponFires) != 1 {
		t.Fatalf("weapon_fires=%d want 1 (knife filtered)", len(raw.WeaponFires))
	}
	if raw.WeaponFires[0].Weapon != "ak47" {
		t.Errorf("kept fire weapon=%q want ak47", raw.WeaponFires[0].Weapon)
	}
	if raw.WeaponFires[0].HorizontalSpeed != 34 {
		t.Errorf("h_speed=%v want 34", raw.WeaponFires[0].HorizontalSpeed)
	}

	// Flash: duration converted ms → time.Duration.
	if len(raw.Flashes) != 1 {
		t.Fatalf("flashes=%d want 1", len(raw.Flashes))
	}
	if raw.Flashes[0].FlashDuration != 1850*time.Millisecond {
		t.Errorf("flash duration=%v want 1850ms", raw.Flashes[0].FlashDuration)
	}

	// Grenade throw → RawGrenadeEvent: end_tick = matching detonation tick,
	// land_pos = detonation pos.
	if len(raw.Grenades) != 1 {
		t.Fatalf("grenades=%d want 1", len(raw.Grenades))
	}
	if raw.Grenades[0].EndTick != 290 {
		t.Errorf("end_tick=%d want 290 (detonation tick)", raw.Grenades[0].EndTick)
	}
	if raw.Grenades[0].LandPos.X != 105 {
		t.Errorf("land_pos.X=%v want 105 (detonation x)", raw.Grenades[0].LandPos.X)
	}
	if raw.Grenades[0].GrenadeType != "flash" {
		t.Errorf("grenade type=%q want flash", raw.Grenades[0].GrenadeType)
	}
}

func TestToRawMatch_FilterSelfDamage(t *testing.T) {
	m := newSyntheticMatch()
	// Add a self-damage row (attacker == victim).
	m.Damages = append(m.Damages, csraw2.Damage{
		Tick: 400, Round: 1, AttackerSlot: 0, VictimSlot: 0, WeaponID: 1,
		HealthDamage: 25, HitGroup: csraw2.HitGroupChest,
	})
	raw, err := ToRawMatch(m)
	if err != nil {
		t.Fatalf("ToRawMatch: %v", err)
	}
	for _, d := range raw.Damages {
		if d.AttackerSteamID == d.VictimSteamID {
			t.Errorf("self-damage row leaked: %+v", d)
		}
	}
}

func TestToRawMatch_DisconnectedSlotExcludedFromEndState(t *testing.T) {
	// Mirrors the Slice 5 finding: a slot that produced live-portion samples
	// but was no longer in Participants().Playing() at RoundEnd (mid-round
	// disconnect) must not be credited with the round. Schema 2.2.0 captures
	// this via Round.PlayersAtEnd.
	m := newSyntheticMatch()
	// Add a third player ("ghost") with an alive sample mid-round but
	// omitted from PlayersAtEnd — emulating a mid-round disconnect.
	m.Header.Players = append(m.Header.Players, csraw2.Player{
		Slot: 2, SteamID: "1003", Name: "ghost", StartingTeam: "CT",
	})
	m.PlayerSamples = append(m.PlayerSamples, csraw2.PlayerSample{
		Tick: 500, Round: 1, PlayerSlot: 2, Team: csraw2.TeamCT,
		HP: 100, EquipValue: 4750,
	})
	// PlayersAtEnd already excludes slot 2 (set to {0, 1} in the synthetic).

	raw, err := ToRawMatch(m)
	if err != nil {
		t.Fatalf("ToRawMatch: %v", err)
	}
	if _, ok := raw.Rounds[0].PlayerEndState[1003]; ok {
		t.Errorf("ghost (slot absent from PlayersAtEnd) leaked into PlayerEndState")
	}
	if _, ok := raw.Rounds[0].PlayerEndState[1001]; !ok {
		t.Errorf("alice missing from PlayerEndState (regression)")
	}
	if _, ok := raw.Rounds[0].PlayerEndState[1002]; !ok {
		t.Errorf("bob missing from PlayerEndState (regression)")
	}
}

func TestToRawMatch_VersionGuard(t *testing.T) {
	m := newSyntheticMatch()
	m.Header.CSRawVersion = 99
	if _, err := ToRawMatch(m); err == nil {
		t.Fatalf("expected version mismatch error")
	}
}

func TestToRawMatch_NilMatch(t *testing.T) {
	if _, err := ToRawMatch(nil); err == nil {
		t.Fatalf("expected error for nil match")
	}
}

func TestYaw0to360(t *testing.T) {
	cases := []struct {
		in   int16
		want float64
	}{
		{0, 0},
		{4500, 45},
		{18000, 180},
		{-9000, 270}, // -90° → 270°
		{-13500, 225},
	}
	for _, c := range cases {
		if got := yaw0to360(c.in); got != c.want {
			t.Errorf("yaw0to360(%d)=%v want %v", c.in, got, c.want)
		}
	}
}

func newSyntheticMatch() *csraw2.Match {
	return &csraw2.Match{
		Header: csraw2.Header{
			CSRawVersion:       csraw2.Version,
			CSRawSchemaVersion: csraw2.SchemaVersion,
			DemoHash:           "sha256:abc123",
			Map:                "de_nuke",
			Tickrate:           64,
			MatchType:          "competitive",
			MatchDate:          "2026-04-29",
			Tier:               "personal",
			Players: []csraw2.Player{
				{Slot: 0, SteamID: "1001", Name: "alice", StartingTeam: "T"},
				{Slot: 1, SteamID: "1002", Name: "bob", StartingTeam: "CT"},
			},
			Rounds: []csraw2.Round{
				{N: 1, StartTick: 100, FreezeEndTick: 200, EndTick: 1000,
					Winner: "T", CTScoreAfter: 0, TScoreAfter: 1, Phase: "regulation",
					PlayersAtEnd: []uint8{0, 1}},
			},
			WeaponTable: map[string]string{"1": "knife", "7": "ak47"},
			Sampling: csraw2.Sampling{BaselineHz: 16, EventWindowHz: 64,
				EventWindowRadiusTicks: 32, FreezeTimeSampled: true, ProjectileHz: 32},
		},
		Kills: []csraw2.Kill{
			{Tick: 350, Round: 1, KillerSlot: 0, VictimSlot: 1, AssisterSlot: -1,
				WeaponID: 7, IsHeadshot: true,
				KillerPosX: 100, VictimPosX: 110, VictimYawDeg: -13500},
		},
		Damages: []csraw2.Damage{
			{Tick: 348, Round: 1, AttackerSlot: 0, VictimSlot: 1, WeaponID: 7,
				HealthDamage: 100, HitGroup: csraw2.HitGroupChest},
			// World damage (attacker_slot = -1) — should be filtered.
			{Tick: 360, Round: 1, AttackerSlot: -1, VictimSlot: 1, WeaponID: 0,
				HealthDamage: 5, HitGroup: csraw2.HitGroupGeneric},
		},
		WeaponFires: []csraw2.WeaponFire{
			{Tick: 345, Round: 1, ShooterSlot: 0, WeaponID: 7, VelX: 34, VelY: 0},
			// Knife "fire" — should be filtered.
			{Tick: 100, Round: 1, ShooterSlot: 0, WeaponID: 1},
		},
		Flashes: []csraw2.Flash{
			{Tick: 320, Round: 1, AttackerSlot: 0, VictimSlot: 1,
				FlashDurationMS: 1850, VictimPosX: 110, VictimYawDeg: -13500},
		},
		GrenadeThrows: []csraw2.GrenadeThrow{
			{Tick: 250, Round: 1, ThrowerSlot: 0, GrenadeType: csraw2.GrenadeFlash,
				ThrowPosX: 90, ProjectileID: 1001},
		},
		GrenadeDetonations: []csraw2.GrenadeDetonate{
			{Tick: 290, Round: 1, ProjectileID: 1001, GrenadeType: csraw2.GrenadeFlash,
				PosX: 105, PosY: 205, PosZ: 70},
		},
		PlayerSamples: []csraw2.PlayerSample{
			// Round 1 baseline (just before/at freeze end).
			{Tick: 200, Round: 1, PlayerSlot: 0, Team: csraw2.TeamT,
				HP: 100, EquipValue: 4750, Money: 800,
				PosX: 90, PosY: 190, PosZ: 64},
			{Tick: 200, Round: 1, PlayerSlot: 1, Team: csraw2.TeamCT,
				HP: 100, EquipValue: 4750, Money: 800,
				PosX: 110, PosY: 210, PosZ: 64},
			// End of round.
			{Tick: 999, Round: 1, PlayerSlot: 0, Team: csraw2.TeamT,
				HP: 100, EquipValue: 4750, Money: 3500,
				PosX: 200, PosY: 300, PosZ: 64},
			{Tick: 999, Round: 1, PlayerSlot: 1, Team: csraw2.TeamCT,
				HP: 0, EquipValue: 0, Money: 100,
				PosX: 110, PosY: 210, PosZ: 64},
		},
	}
}

func TestToRawMatch_Incomplete(t *testing.T) {
	for _, c := range []struct {
		truncated bool
		ct, tt    int
		want      bool
	}{
		{true, 9, 4, true},
		{true, 12, 12, true},
		{true, 13, 12, true}, // first overtime round
		{true, 15, 14, true},
		{true, 13, 11, false},
		{true, 3, 13, false},
		{true, 16, 14, false},
		{true, 17, 19, false},
		{false, 9, 4, false}, // only truncated demos are in doubt
	} {
		m := newSyntheticMatch()
		m.Header.Truncated = c.truncated
		last := &m.Header.Rounds[len(m.Header.Rounds)-1]
		last.CTScoreAfter, last.TScoreAfter = c.ct, c.tt
		raw, err := ToRawMatch(m)
		if err != nil {
			t.Fatal(err)
		}
		if raw.Incomplete != c.want {
			t.Errorf("truncated=%v %d-%d: Incomplete = %v, want %v", c.truncated, c.ct, c.tt, raw.Incomplete, c.want)
		}
	}
}

// The aggregator compares the assister's side with the victim's, so the bridge
// must resolve it for the round, and leave it unknown without an assister.
func TestToRawMatch_AssisterTeam(t *testing.T) {
	m := newSyntheticMatch()
	m.Header.Players = append(m.Header.Players, csraw2.Player{
		Slot: 2, SteamID: "1003", Name: "carol", StartingTeam: "CT",
	})
	// Carol started CT but plays this round as T.
	m.PlayerSamples = append(m.PlayerSamples, csraw2.PlayerSample{
		Tick: 200, Round: 1, PlayerSlot: 2, Team: csraw2.TeamT, HP: 100,
	})
	assisted := m.Kills[0]
	assisted.AssisterSlot = 2
	m.Kills = append(m.Kills, assisted)

	raw, err := ToRawMatch(m)
	if err != nil {
		t.Fatalf("ToRawMatch: %v", err)
	}
	if k := raw.Kills[0]; k.AssisterSteamID != 0 || k.AssisterTeam != model.TeamUnknown {
		t.Errorf("no assister: got id=%d team=%v", k.AssisterSteamID, k.AssisterTeam)
	}
	if k := raw.Kills[1]; k.AssisterSteamID != 1003 || k.AssisterTeam != model.TeamT {
		t.Errorf("assister: got id=%d team=%v, want 1003 on T", k.AssisterSteamID, k.AssisterTeam)
	}
}
