package cmd

import (
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/pable/go-cs-metrics/internal/compile"
	"github.com/pable/go-cs-metrics/internal/roundquery"
	"github.com/pableeee/csraw"
)

func TestPickRoundsSpreadsOverMatches(t *testing.T) {
	hits := []roundquery.RoundRecord{
		{Path: "a", Map: "de_x", RoundNum: 1}, {Path: "a", Map: "de_x", RoundNum: 2}, {Path: "a", Map: "de_x", RoundNum: 3},
		{Path: "b", Map: "de_x", RoundNum: 5}, {Path: "c", Map: "de_y", RoundNum: 7},
	}

	got, err := pickRounds(hits, "de_x")
	want := []roundRef{{"a", 1}, {"b", 5}, {"a", 2}, {"a", 3}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v; want %v", got, err, want)
	}
	if _, err := pickRounds(hits, ""); err == nil || !strings.Contains(err.Error(), "de_x (4), de_y (1)") {
		t.Errorf("rounds of two maps: %v", err)
	}
	if _, err := pickRounds(hits, "de_z"); err == nil {
		t.Error("no round gives no error")
	}
}

func TestParseRoundRefs(t *testing.T) {
	got, err := parseRoundRefs([]string{"C:/x/a.csraw2.tar:12"}, false)
	if err != nil || !reflect.DeepEqual(got, []roundRef{{"C:/x/a.csraw2.tar", 12}}) {
		t.Errorf("got %v, %v", got, err)
	}
	for _, bad := range []string{"a.csraw2.tar", "a.dem:3", "a.csraw2.tar:x"} {
		if _, err := parseRoundRefs([]string{bad}, false); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

// A compilation never gets into the database.
func TestLoadRefusesCompilation(t *testing.T) {
	path := t.TempDir() + "/x.csraw2.tar"
	if err := writeArchive(path, &csraw.Match{Header: csraw.Header{CSRawVersion: csraw.Version, CSRawSchemaVersion: csraw.SchemaVersion, MatchType: compile.MatchType}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadAndBridge(path, "", ""); err == nil || !strings.Contains(err.Error(), "compilation") {
		t.Errorf("loadAndBridge: %v", err)
	}
}

func TestFlagsThatDoNothingAreRefused(t *testing.T) {
	given := func(name string) func(string) bool { return func(s string) bool { return s == name } }
	for name, deaths := range map[string]bool{"before": false, "after": false, "after-plant": true} {
		if checkDeathFlags(given(name), deaths) == nil {
			t.Errorf("--%s was taken with deaths=%v", name, deaths)
		}
		if err := checkDeathFlags(given(name), !deaths); err != nil {
			t.Error(err)
		}
	}
}

// A limited query has clips of both sides of the followed player, T first.
func TestFollowedSideFirst(t *testing.T) {
	dir := t.TempDir()
	match := func(file string, followed bool) string {
		m := &csraw.Match{Header: csraw.Header{CSRawVersion: csraw.Version, CSRawSchemaVersion: csraw.SchemaVersion, Map: "de_x", Tickrate: 64}}
		for s := uint8(0); s < 10; s++ {
			id := file + strconv.Itoa(int(s))
			if s == 3 && followed {
				id = "me"
			}
			m.Header.Players = append(m.Header.Players, csraw.Player{Slot: s, SteamID: id})
		}
		for n := 1; n <= 3; n++ { // slot 3 is CT in round 1 and T after it
			m.Header.Rounds = append(m.Header.Rounds, csraw.Round{N: n, StartTick: n * 1000, FreezeEndTick: n*1000 + 100, EndTick: n*1000 + 500})
			for s := uint8(0); s < 10; s++ {
				team := csraw.TeamT
				if (s < 5) == (n == 1) {
					team = csraw.TeamCT
				}
				m.PlayerSamples = append(m.PlayerSamples, csraw.PlayerSample{Tick: int32(n*1000 + 100), Round: int16(n), PlayerSlot: s, Team: team, Flags: csraw.FlagAlive})
			}
		}
		if file == "d" {
			m.Kills = []csraw.Kill{{Tick: 2300, Round: 2, VictimSlot: 3}, {Tick: 3300, Round: 3, VictimSlot: 3}}
		}
		path := filepath.Join(dir, file+csraw.Ext)
		if err := writeArchive(path, m); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a, b, c, d := match("a", true), match("b", false), match("c", true), match("d", true)

	bld, err := compile.New(compile.Options{LeadSeconds: 3, Follow: "me"})
	if err != nil {
		t.Fatal(err)
	}
	refs := []roundRef{{a, 1}, {b, 1}, {c, 2}, {a, 2}, {c, 3}}

	if got, want := followedSideFirst(bld, refs, 2, true, false), []roundRef{{c, 2}, {a, 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("of a query: %v, want %v", got, want)
	}
	if got, err := parseRoundRefs([]string{a, b + ":2"}, true); err != nil || !reflect.DeepEqual(got, []roundRef{{a, 0}, {b, 2}}) {
		t.Errorf("an archive alone: %v, %v", got, err)
	}
	if _, _, err := everyDeath([]roundRef{{a, 0}}, "me", 30); err == nil {
		t.Error("a match without a death gives no error")
	}
	if got, left, err := everyDeath([]roundRef{{d, 0}, {a, 1}}, "me", 30); err != nil || left != 0 || !reflect.DeepEqual(got, []roundRef{{d, 2}, {d, 3}, {a, 1}}) {
		t.Errorf("every death: %v, %v", got, err)
	}
	// Too many deaths: a round that was named stays, the others fill the rest.
	if got, left, err := everyDeath([]roundRef{{d, 0}, {a, 1}}, "me", 2); err != nil || left != 1 || !reflect.DeepEqual(got, []roundRef{{d, 2}, {a, 1}}) {
		t.Errorf("more deaths than fit: %v, %d left, %v", got, left, err)
	}
	if _, _, err := everyDeath([]roundRef{{a, 1}, {d, 2}}, "me", 1); err == nil {
		t.Error("more named rounds than fit were taken")
	}
	if got, err := scanDeaths(dir, "de_x", "me"); err != nil || len(got) != 2 || got[1].Path != d || got[1].RoundNum != 3 {
		t.Errorf("deaths of a directory: %v, %v", got, err)
	}
	if got, want := followedSideFirst(bld, refs, 0, false, false), []roundRef{{b, 1}, {c, 2}, {a, 2}, {c, 3}, {a, 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("of a list: %v, want %v", got, want)
	}
}
