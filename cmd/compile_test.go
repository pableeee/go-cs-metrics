package cmd

import (
	"reflect"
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
	got, err := parseRoundRefs([]string{"C:/x/a.csraw2.tar:12"})
	if err != nil || !reflect.DeepEqual(got, []roundRef{{"C:/x/a.csraw2.tar", 12}}) {
		t.Errorf("got %v, %v", got, err)
	}
	for _, bad := range []string{"a.csraw2.tar", "a.dem:3", "a.csraw2.tar:x"} {
		if _, err := parseRoundRefs([]string{bad}); err == nil {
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
