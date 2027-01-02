package parserv2

import (
	"math/rand"
	"testing"

	common "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
)

// Players come out of the parser in no fixed order. Whatever order they arrive in, they
// are visited in the same one, so that slots and rows do not change between conversions.
func TestSortPlayers_SameOrderFromAnyArrival(t *testing.T) {
	mk := func() []*common.Player {
		return []*common.Player{
			{SteamID64: 900, UserID: 3},
			{SteamID64: 100, UserID: 9},
			nil,
			{SteamID64: 0, UserID: 5}, // a bot
			{SteamID64: 0, UserID: 2}, // another bot
			{SteamID64: 500, UserID: 1},
		}
	}
	type key struct {
		id   uint64
		user int
	}
	want := []key{{0, 2}, {0, 5}, {100, 9}, {500, 1}, {900, 3}}

	rng := rand.New(rand.NewSource(1))
	for run := 0; run < 200; run++ {
		players := mk()
		rng.Shuffle(len(players), func(i, j int) { players[i], players[j] = players[j], players[i] })
		sortPlayers(players)

		if players[len(players)-1] != nil {
			t.Fatalf("run %d: the nil player is not last", run)
		}
		for i, w := range want {
			if got := (key{players[i].SteamID64, players[i].UserID}); got != w {
				t.Fatalf("run %d: position %d = %v, want %v", run, i, got, w)
			}
		}
	}
}
