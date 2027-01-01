package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDropGenerated(t *testing.T) {
	var out bytes.Buffer
	got := dropGenerated(&out, []string{
		"a/match.dem", "a/hydrated_de_example_20250102_0a1b2c3d.dem", "a/Hydrated_x.csraw2.tar", "a/hydrate_try.dem", "hydrated_dir/dehydrated.dem",
	})
	if want := []string{"a/match.dem", "hydrated_dir/dehydrated.dem"}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	if n := strings.Count(out.String(), "Skipping "); n != 3 {
		t.Errorf("%d files named, want 3:\n%s", n, out.String())
	}
}

// parse, convert and replay leave a generated demo alone before they open anything.
func TestCommandsRefuseGeneratedDemos(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"hydrated_x.dem", "hydrated_x.csraw2.tar"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not read"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	oldDB, oldParse, oldConvert, oldReplay := dbPath, parseDir, convertDir, replayDir
	defer func() { dbPath, parseDir, convertDir, replayDir = oldDB, oldParse, oldConvert, oldReplay }()
	dbPath = filepath.Join(dir, "db", "metrics.db")
	parseDir, convertDir, replayDir = "", dir, dir

	if err := runParse(parseCmd, []string{filepath.Join(dir, "hydrated_x.dem")}); err == nil || !strings.Contains(err.Error(), "not a recording") {
		t.Errorf("parse of a generated demo: %v", err)
	}

	parseDir = dir
	if err := runParse(parseCmd, nil); err == nil || !strings.Contains(err.Error(), "no demo files") {
		t.Errorf("parse --dir: %v", err)
	}
	if err := runConvert(convertCmd, nil); err == nil || !strings.Contains(err.Error(), "no .dem files") {
		t.Errorf("convert --dir: %v", err)
	}
	if err := runReplay(replayCmd, nil); err == nil || !strings.Contains(err.Error(), "no .csraw2.tar files") {
		t.Errorf("replay --dir: %v", err)
	}
	if _, err := os.Stat(dbPath); err == nil {
		t.Error("a database was created")
	}
}
