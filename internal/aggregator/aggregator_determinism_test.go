package aggregator

import (
	"math"
	"reflect"
	"testing"

	"github.com/pable/go-cs-metrics/internal/model"
)

// A player who appears in as many kill rows on one side as on the other gets the side of
// the earliest row, on every run. Before, the side came out of the order a map was ranged
// over, so the same match could give either.
func TestDominantTeam_TieGoesToTheEarliestSide(t *testing.T) {
	raw := &model.RawMatch{
		DemoHash:       "h",
		TicksPerSecond: 64,
		Rounds: []model.RawRound{
			{Number: 1, StartTick: 0, FreezeEndTick: 100, EndTick: 1000, WinnerTeam: model.TeamCT},
			{Number: 2, StartTick: 2000, FreezeEndTick: 2100, EndTick: 3000, WinnerTeam: model.TeamCT},
		},
		PlayerNames: map[uint64]string{1: "a", 2: "b"},
		PlayerTeams: map[uint64]model.Team{1: model.TeamT, 2: model.TeamCT},
		Kills: []model.RawKill{
			// Round 1: player 1 is CT. Round 2, after the sides swap: player 1 is T.
			{Tick: 500, RoundNumber: 1, KillerSteamID: 1, VictimSteamID: 2, KillerTeam: model.TeamCT, VictimTeam: model.TeamT, Weapon: "AK-47"},
			{Tick: 2500, RoundNumber: 2, KillerSteamID: 1, VictimSteamID: 2, KillerTeam: model.TeamT, VictimTeam: model.TeamCT, Weapon: "AK-47"},
		},
	}

	for run := 0; run < 200; run++ {
		stats, _, _, _, _, _, err := Aggregate(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range stats {
			want := model.TeamCT
			if s.SteamID == 2 {
				want = model.TeamT
			}
			if s.Team != want {
				t.Fatalf("run %d: player %d team = %v, want %v (the side of its first kill row)", run, s.SteamID, s.Team, want)
			}
		}
	}
}

func TestDominantTeam(t *testing.T) {
	cases := []struct {
		name         string
		count, first map[model.Team]int
		want         model.Team
	}{
		{"none", nil, nil, model.TeamUnknown},
		{"majority wins over an earlier side", map[model.Team]int{model.TeamT: 3, model.TeamCT: 5}, map[model.Team]int{model.TeamT: 0, model.TeamCT: 9}, model.TeamCT},
		{"tie: earlier side", map[model.Team]int{model.TeamT: 4, model.TeamCT: 4}, map[model.Team]int{model.TeamT: 7, model.TeamCT: 2}, model.TeamCT},
		{"tie: earlier side, the other way", map[model.Team]int{model.TeamT: 4, model.TeamCT: 4}, map[model.Team]int{model.TeamT: 2, model.TeamCT: 7}, model.TeamT},
	}
	for _, c := range cases {
		for run := 0; run < 100; run++ {
			if got := dominantTeam(c.count, c.first); got != c.want {
				t.Fatalf("%s: got %v, want %v", c.name, got, c.want)
			}
		}
	}
}

// The same input gives the same numbers, bit for bit. The sums of pack distance and of
// view-angle travel are float sums over many ticks and rounds; added in the order a map
// is ranged over, their last digits changed from one run to the next.
func TestAggregate_SameInputSameOutput(t *testing.T) {
	raw := &model.RawMatch{
		DemoHash:       "h",
		TicksPerSecond: 64,
		PlayerNames:    map[uint64]string{1: "a", 2: "b", 3: "c"},
		PlayerTeams:    map[uint64]model.Team{1: model.TeamCT, 2: model.TeamCT, 3: model.TeamT},
	}
	for rn := 1; rn <= 12; rn++ {
		start := rn * 10000
		raw.Rounds = append(raw.Rounds, model.RawRound{
			Number: rn, StartTick: start, FreezeEndTick: start + 100, EndTick: start + 9000, WinnerTeam: model.TeamCT,
			PlayerEndState: map[uint64]model.PlayerRoundEndState{1: {SteamID64: 1, IsAlive: true, Team: model.TeamCT}, 2: {SteamID64: 2, IsAlive: true, Team: model.TeamCT}, 3: {SteamID64: 3, IsAlive: true, Team: model.TeamT}},
		})
		for i := 0; i < 400; i++ {
			tick := start + 200 + i*16
			f := float64(i*rn) * 0.37
			for id := uint64(1); id <= 3; id++ {
				team := model.TeamCT
				if id == 3 {
					team = model.TeamT
				}
				raw.ViewSamples = append(raw.ViewSamples, model.RawViewSample{
					Tick: tick, RoundNumber: rn, SteamID: id, Team: team, HP: 100, Weapon: "AK-47",
					YawDeg: math.Mod(f*float64(id)*1.3, 360) - 180,
					Pos:    model.Vec3{X: f * float64(id) * 1.7, Y: math.Sqrt(f+float64(id)) * 91.3, Z: float64(id) * 0.1},
				})
			}
		}
	}

	first, firstRounds, _, _, _, _, err := Aggregate(raw)
	if err != nil {
		t.Fatal(err)
	}
	byID := func(ms []model.PlayerMatchStats) map[uint64]model.PlayerMatchStats {
		out := map[uint64]model.PlayerMatchStats{}
		for _, m := range ms {
			out[m.SteamID] = m
		}
		return out
	}
	type rk struct {
		id uint64
		rn int
	}
	byRound := func(rs []model.PlayerRoundStats) map[rk]model.PlayerRoundStats {
		out := map[rk]model.PlayerRoundStats{}
		for _, r := range rs {
			out[rk{r.SteamID, r.RoundNumber}] = r
		}
		return out
	}
	if m := byID(first)[1]; m.ScanOOCSeconds == 0 {
		t.Fatal("the fixture gives no view-angle time: the test would prove nothing")
	}
	if r := byRound(firstRounds)[rk{1, 1}]; r.PackDistAvgM <= 0 {
		t.Fatal("the fixture gives no pack distance: the test would prove nothing")
	}
	for run := 0; run < 30; run++ {
		again, againRounds, _, _, _, _, err := Aggregate(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(byID(first), byID(again)) {
			t.Fatalf("run %d: match stats differ from the first run", run)
		}
		if !reflect.DeepEqual(byRound(firstRounds), byRound(againRounds)) {
			t.Fatalf("run %d: round stats differ from the first run", run)
		}
	}
}
