package aggregator

import (
	"testing"

	"github.com/pable/go-cs-metrics/internal/model"
)

// Team kills, suicides and assists on them: the victim's death always counts,
// but nobody is credited with a kill, and an assist needs an opponent.

// tkRaw builds a one-round match (freeze end 500) with the given sides.
func tkRaw(teams map[uint64]model.Team, kills ...model.RawKill) *model.RawMatch {
	endState := map[uint64]model.PlayerRoundEndState{}
	names := map[uint64]string{}
	for id, tm := range teams {
		endState[id] = model.PlayerRoundEndState{SteamID64: id, Team: tm}
		names[id] = "p"
	}
	for i := range kills {
		kills[i].RoundNumber = 1
		kills[i].KillerTeam = teams[kills[i].KillerSteamID]
		kills[i].VictimTeam = teams[kills[i].VictimSteamID]
		kills[i].AssisterTeam = teams[kills[i].AssisterSteamID]
	}
	return &model.RawMatch{
		DemoHash: "h", TicksPerSecond: tickRate,
		Rounds: []model.RawRound{{
			Number: 1, FreezeEndTick: 500, EndTick: 10000,
			WinnerTeam: model.TeamCT, PlayerEndState: endState,
		}},
		Kills: kills, PlayerNames: names, PlayerTeams: teams,
	}
}

type tkResult struct {
	match   map[uint64]model.PlayerMatchStats
	round   map[uint64]model.PlayerRoundStats
	weapons map[uint64]map[string]model.PlayerWeaponStats
	deaths  map[uint64]model.PlayerDeathEvent // by victim
}

func aggregateTK(t *testing.T, raw *model.RawMatch) tkResult {
	t.Helper()
	ms, rs, ws, _, de, _, err := Aggregate(raw)
	if err != nil {
		t.Fatalf("aggregate: %v", err)
	}
	if len(de) != len(raw.Kills) {
		t.Errorf("death events = %d, want one per kill row (%d)", len(de), len(raw.Kills))
	}
	out := tkResult{
		match:   map[uint64]model.PlayerMatchStats{},
		round:   map[uint64]model.PlayerRoundStats{},
		weapons: map[uint64]map[string]model.PlayerWeaponStats{},
		deaths:  map[uint64]model.PlayerDeathEvent{},
	}
	for _, m := range ms {
		out.match[m.SteamID] = m
	}
	for _, r := range rs {
		out.round[r.SteamID] = r
	}
	for _, w := range ws {
		if out.weapons[w.SteamID] == nil {
			out.weapons[w.SteamID] = map[string]model.PlayerWeaponStats{}
		}
		out.weapons[w.SteamID][w.Weapon] = w
	}
	for _, d := range de {
		out.deaths[d.VictimSteamID] = d
	}
	return out
}

// checkNoKill asserts that a player got nothing at all for a kill.
func checkNoKill(t *testing.T, r tkResult, id uint64, weapon string) {
	t.Helper()
	m, rs, w := r.match[id], r.round[id], r.weapons[id][weapon]
	if m.Kills != 0 || m.HeadshotKills != 0 || m.OneTapKills != 0 || m.MedianTTKMs != 0 ||
		m.OpeningKills != 0 || m.TradeKills != 0 || m.TradeDeaths != 0 {
		t.Errorf("match stats credit the kill: %+v", m)
	}
	if rs.Kills != 0 || rs.GotKill || rs.IsOpeningKill || rs.IsTradeKill || rs.IsTradeDeath {
		t.Errorf("round stats credit the kill: %+v", rs)
	}
	if w.Kills != 0 || w.HeadshotKills != 0 {
		t.Errorf("weapon stats credit the kill: %+v", w)
	}
}

// TestTeamKill: A kills teammate B, then the enemy C kills A.
func TestTeamKill(t *testing.T) {
	const A, B, C = playerA, playerB, playerC
	raw := tkRaw(
		map[uint64]model.Team{A: model.TeamT, B: model.TeamT, C: model.TeamCT},
		model.RawKill{Tick: 1000, KillerSteamID: A, VictimSteamID: B, Weapon: "AK-47", IsHeadshot: true},
		model.RawKill{Tick: 1100, KillerSteamID: C, VictimSteamID: A, Weapon: "M4A4"},
	)
	raw.WeaponFires = []model.RawWeaponFire{{Tick: 1000, RoundNumber: 1, ShooterID: A, Weapon: "AK-47"}}
	r := aggregateTK(t, raw)

	checkNoKill(t, r, A, "AK-47")
	if r.round[A].KASTEarned {
		t.Error("A died with only a team kill: must not earn KAST")
	}
	// The victim's side of it still counts.
	if r.match[B].Deaths != 1 || r.weapons[B]["AK-47"].Deaths != 1 || r.round[B].Survived {
		t.Errorf("B's death was lost: %+v %+v", r.match[B], r.round[B])
	}
	// C killed B's killer, but C is no teammate of B: not a trade.
	if r.round[B].WasTraded || r.deaths[B].WasTraded || r.round[C].IsTradeKill {
		t.Error("the enemy killing the team killer must not count as a trade")
	}
	// B left the alive set, so A was the last T alive.
	if !r.round[A].IsInClutch || r.round[A].ClutchEnemyCount != 1 {
		t.Errorf("A should be in a 1v1 after the team kill: %+v", r.round[A])
	}
	if r.match[C].Kills != 1 {
		t.Errorf("C.Kills = %d, want 1", r.match[C].Kills)
	}
}

// TestTeamKill_RevengeIsNotATrade: A kills teammate B, teammate C kills A.
func TestTeamKill_RevengeIsNotATrade(t *testing.T) {
	const A, B, C, D = playerA, playerB, playerC, playerD
	r := aggregateTK(t, tkRaw(
		map[uint64]model.Team{A: model.TeamT, B: model.TeamT, C: model.TeamT, D: model.TeamCT},
		model.RawKill{Tick: 1000, KillerSteamID: A, VictimSteamID: B, Weapon: "AK-47"},
		model.RawKill{Tick: 1100, KillerSteamID: C, VictimSteamID: A, Weapon: "AK-47"},
	))
	checkNoKill(t, r, A, "AK-47")
	checkNoKill(t, r, C, "AK-47")
	if r.round[B].WasTraded || r.deaths[B].WasTraded || r.round[B].KASTEarned {
		t.Error("B was avenged by a team kill: must not count as traded")
	}
}

// TestSuicide: killer == victim gives a death and no kill, even when the team
// is unknown.
func TestSuicide(t *testing.T) {
	const A, B = playerA, playerB
	for _, team := range []model.Team{model.TeamT, model.TeamUnknown} {
		r := aggregateTK(t, tkRaw(
			map[uint64]model.Team{A: team, B: model.TeamCT},
			model.RawKill{Tick: 1000, KillerSteamID: A, VictimSteamID: A, Weapon: "World"},
		))
		checkNoKill(t, r, A, "World")
		if r.match[A].Deaths != 1 || r.round[A].Survived || r.round[A].KASTEarned {
			t.Errorf("team %v: want one death and no KAST, got %+v", team, r.round[A])
		}
		if r.round[A].IsOpeningDeath || r.deaths[A].IsOpeningDeath {
			t.Errorf("team %v: a suicide must not be an opening death", team)
		}
	}
}

// TestAssist_OnlyOnOpponents: the assist depends on the assister and the
// victim being opponents, whoever made the kill.
func TestAssist_OnlyOnOpponents(t *testing.T) {
	const A, B, C, D = playerA, playerB, playerC, playerD
	teams := map[uint64]model.Team{A: model.TeamT, B: model.TeamT, C: model.TeamT, D: model.TeamCT}
	for _, tc := range []struct {
		name                     string
		killer, victim, assister uint64
		want                     int
	}{
		{"team kill, teammate assists", A, B, C, 0},
		{"team kill, enemy assists", A, B, D, 1},
		{"suicide, enemy assists", B, B, D, 1},
		{"enemy kill, victim's teammate assists", D, B, C, 0},
		{"enemy kill, killer's teammate assists", A, D, C, 1},
		{"killer is also the assister", A, D, A, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := aggregateTK(t, tkRaw(teams, model.RawKill{
				Tick: 1000, KillerSteamID: tc.killer, VictimSteamID: tc.victim,
				AssisterSteamID: tc.assister, AssistedFlash: true, Weapon: "AK-47",
			}))
			m, rs := r.match[tc.assister], r.round[tc.assister]
			if m.Assists != tc.want || m.FlashAssists != tc.want || rs.Assists != tc.want ||
				rs.GotAssist != (tc.want > 0) || r.weapons[tc.assister]["AK-47"].Assists != tc.want {
				t.Errorf("want %d assist(s), got match %d, flash %d, round %d, weapon %d", tc.want,
					m.Assists, m.FlashAssists, rs.Assists, r.weapons[tc.assister]["AK-47"].Assists)
			}
		})
	}
}

// TestOpeningKill_SkipsTeamKill: a team kill as the first event of the round
// leaves the opening to the first kill between opponents.
func TestOpeningKill_SkipsTeamKill(t *testing.T) {
	const A, B, C, D = playerA, playerB, playerC, playerD
	r := aggregateTK(t, tkRaw(
		map[uint64]model.Team{A: model.TeamT, B: model.TeamT, C: model.TeamCT, D: model.TeamT},
		model.RawKill{Tick: 600, KillerSteamID: A, VictimSteamID: B, Weapon: "AK-47"},
		model.RawKill{Tick: 2000, KillerSteamID: C, VictimSteamID: D, Weapon: "M4A4"},
	))
	if r.round[A].IsOpeningKill || r.round[B].IsOpeningDeath || r.deaths[B].IsOpeningDeath {
		t.Error("the team kill must not be the opening")
	}
	if !r.round[C].IsOpeningKill || !r.round[D].IsOpeningDeath || !r.deaths[D].IsOpeningDeath {
		t.Error("the first kill between opponents must be the opening")
	}
}

// TestUnknownTeam_KeepsCredit: two unknown teams are not "the same team".
func TestUnknownTeam_KeepsCredit(t *testing.T) {
	const A, B, C = playerA, playerB, playerC
	r := aggregateTK(t, tkRaw(
		map[uint64]model.Team{A: model.TeamUnknown, B: model.TeamUnknown, C: model.TeamUnknown},
		model.RawKill{Tick: 1000, KillerSteamID: A, VictimSteamID: B, AssisterSteamID: C, Weapon: "AK-47"},
	))
	if r.match[A].Kills != 1 || r.match[C].Assists != 1 {
		t.Errorf("kills = %d, assists = %d, want 1 and 1", r.match[A].Kills, r.match[C].Assists)
	}
}
