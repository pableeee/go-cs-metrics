package storage

import (
	"testing"

	"github.com/pable/go-cs-metrics/internal/model"
)

func TestMapWinOutcomes_SkipsIncompleteDemos(t *testing.T) {
	db := openMemDB(t)
	const id = uint64(76561198000000001)
	for _, d := range []struct {
		hash       string
		incomplete bool
	}{{"full", false}, {"cut", true}} {
		if err := db.InsertDemo(model.MatchSummary{
			DemoHash: d.hash, MapName: "de_nuke", MatchDate: "2026-01-10", Incomplete: d.incomplete,
		}, ""); err != nil {
			t.Fatal(err)
		}
		if err := db.InsertPlayerMatchStats([]model.PlayerMatchStats{
			{DemoHash: d.hash, SteamID: id, RoundsPlayed: 13, RoundsWon: 9},
		}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.MapWinOutcomes([]string{"76561198000000001"}, []string{"full", "cut"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Hash != "full" || got[0].RoundsWon != 9 {
		t.Errorf("outcomes = %+v, want only the full demo", got)
	}
}
