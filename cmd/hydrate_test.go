package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// fakeHydrator writes a stand-in for the hydrator program: a script that records its
// arguments, prints a line of progress on stderr and the given answer on stdout, and
// ends with the given status. It returns the script and the file the arguments go to.
func fakeHydrator(t *testing.T, answer string, status int) (program, argsFile string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for the hydrator is a shell script")
	}

	dir := t.TempDir()
	program = filepath.Join(dir, "hydrator")
	argsFile = filepath.Join(dir, "args")
	answerFile := filepath.Join(dir, "answer")

	if err := os.WriteFile(answerFile, []byte(answer), 0o644); err != nil {
		t.Fatal(err)
	}

	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > '" + argsFile + "'\n" +
		"echo 'progress of the stand-in' >&2\n" +
		"cat '" + answerFile + "'\n" +
		"exit " + string(rune('0'+status)) + "\n"

	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	return program, argsFile
}

func readArgs(t *testing.T, argsFile string) []string {
	t.Helper()

	b, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}

	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// hydrate runs the command's function with the given flags and returns what it printed.
func hydrate(t *testing.T, match string, set func()) (string, string, error) {
	t.Helper()

	oldRecording, oldOut, oldInstall, oldCheck, oldForce, oldVerbose := hydrateRecording, hydrateOut, hydrateInstall, hydrateCheck, hydrateForce, hydrateVerbose
	hydrateRecording, hydrateOut, hydrateInstall, hydrateCheck, hydrateForce, hydrateVerbose = "", "", false, false, false, false

	defer func() {
		hydrateRecording, hydrateOut, hydrateInstall, hydrateCheck, hydrateForce, hydrateVerbose = oldRecording, oldOut, oldInstall, oldCheck, oldForce, oldVerbose
	}()

	set()

	var out, errOut bytes.Buffer

	hydrateCmd.SetOut(&out)
	hydrateCmd.SetErr(&errOut)

	defer hydrateCmd.SetOut(nil)
	defer hydrateCmd.SetErr(nil)

	err := runHydrate(hydrateCmd, []string{match})

	return out.String(), errOut.String(), err
}

func TestHydratorArgs(t *testing.T) {
	for _, c := range []struct {
		match, recording, out string
		install, check, force bool
		want                  []string
		err                   string
	}{
		{match: "match.csraw2.tar", install: true, want: []string{"match", "-json", "-archive", "match.csraw2.tar", "-install"}},
		{match: "match.csraw2.tar", recording: "match.dem", install: true, force: true,
			want: []string{"match", "-json", "-archive", "match.csraw2.tar", "-recording", "match.dem", "-install", "-force"}},
		{match: "match.dem", out: "out.dem", want: []string{"match", "-json", "-recording", "match.dem", "-out", "out.dem"}},
		{match: "match.csraw2.tar", check: true, want: []string{"match", "-json", "-archive", "match.csraw2.tar", "-check"}},
		{match: "match.csraw2.tar", check: true, install: true, want: []string{"match", "-json", "-archive", "match.csraw2.tar", "-install", "-check"}},
		{match: "match.csraw2.tar", err: "give --out <file>, --install or --check"},
		{match: "match.csraw2.tar", out: "out.dem", install: true, err: "not both"},
		{match: "match.dem", recording: "other.dem", install: true, err: "--recording goes with an archive"},
		{match: "match.zip", install: true, err: "neither a recording (.dem) nor an archive (.csraw2.tar)"},
	} {
		got, err := hydratorArgs(c.match, c.recording, c.out, c.install, c.check, c.force)

		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%+v: error %v, want one with %q", c, err, c.err)
			}
		case err != nil:
			t.Errorf("%+v: %v", c, err)
		case !reflect.DeepEqual(got, c.want):
			t.Errorf("%+v:\n got %v\nwant %v", c, got, c.want)
		}
	}
}

func TestFindHydrator(t *testing.T) {
	program, _ := fakeHydrator(t, "{}", 0)

	// The environment variable names the program.
	t.Setenv(hydratorEnv, program)

	if got, err := findHydrator(); err != nil || got != program {
		t.Errorf("from the environment variable: %q, %v", got, err)
	}

	t.Setenv(hydratorEnv, filepath.Join(t.TempDir(), "missing"))

	if _, err := findHydrator(); err == nil || !strings.Contains(err.Error(), "$"+hydratorEnv) {
		t.Errorf("a path that does not exist: %v", err)
	}

	// Without it, the program is looked up on $PATH.
	t.Setenv(hydratorEnv, "")
	t.Setenv("PATH", filepath.Dir(program))

	if got, err := findHydrator(); err != nil || got != program {
		t.Errorf("from $PATH: %q, %v", got, err)
	}

	// Not there: the message says what to do.
	t.Setenv("PATH", t.TempDir())

	_, err := findHydrator()
	if err == nil || !strings.Contains(err.Error(), "the hydrator program was not found") ||
		!strings.Contains(err.Error(), "$"+hydratorEnv) || !strings.Contains(err.Error(), "$PATH") {
		t.Errorf("no program: %v", err)
	}
}

func TestHydrateInstall(t *testing.T) {
	program, argsFile := fakeHydrator(t, `{"ok":true,"output":"/replays/hydrated_de_example_20250102_0a1b2c3d.dem",
		"console":"playdemo replays/hydrated_de_example_20250102_0a1b2c3d","console_note":"first person needs a setting",
		"map":"de_example","date":"2025-01-02","patch":14112,"kit":14108,"route":"pre-ag2","notes":["a note","another note"],
		"a_key_of_a_later_version":1}`, 0)
	t.Setenv(hydratorEnv, program)

	out, errOut, err := hydrate(t, "match.csraw2.tar", func() { hydrateRecording, hydrateInstall = "match.dem", true })
	if err != nil {
		t.Fatal(err)
	}

	if got, want := readArgs(t, argsFile), []string{"match", "-json", "-archive", "match.csraw2.tar", "-recording", "match.dem", "-install"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the hydrator was run with %v, want %v", got, want)
	}

	for _, want := range []string{
		"Match:   de_example  2025-01-02",
		"Build:   patch 14112, route pre-ag2, build kit of patch 14108",
		"Demo:    /replays/hydrated_de_example_20250102_0a1b2c3d.dem\n",
		"In the game's console:\n  playdemo replays/hydrated_de_example_20250102_0a1b2c3d\n  (first person needs a setting)",
		"  - a note\n  - another note",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}

	// The program's own progress is shown only on request.
	if errOut != "" {
		t.Errorf("without --verbose, stderr got %q", errOut)
	}

	_, errOut, err = hydrate(t, "match.csraw2.tar", func() { hydrateInstall, hydrateVerbose = true, true })
	if err != nil || !strings.Contains(errOut, "progress of the stand-in") {
		t.Errorf("with --verbose: stderr %q, %v", errOut, err)
	}
}

func TestHydrateStartAndAnimation(t *testing.T) {
	for _, c := range []struct {
		answer string
		want   []string
		not    []string
	}{
		{
			`{"ok":true,"check":true,"map":"de_example","patch":14108,"kit":14108,"route":"pre-ag2","seed":"donor","animated":true}`,
			[]string{"Start:   borrowed from another match of this map", "Players: animated"}, []string{"not animated"},
		},
		{
			`{"ok":true,"check":true,"map":"de_example","patch":14108,"kit":14108,"route":"pre-ag2","seed":"own","animated":true}`,
			[]string{"Start:   the match's own", "Players: animated"}, []string{"borrowed"},
		},
		{
			`{"ok":true,"check":true,"map":"de_example","patch":14202,"kit":14202,"route":"ag2","seed":"own"}`,
			[]string{"Start:   the match's own", "Players: not animated"}, []string{"borrowed"},
		},
		{
			// A hydrator that says nothing about it: nothing is claimed.
			`{"ok":true,"check":true,"map":"de_example","patch":14202,"kit":14202,"route":"ag2"}`,
			[]string{"Result:  this match can be hydrated"}, []string{"Start:", "Players:"},
		},
	} {
		program, _ := fakeHydrator(t, c.answer, 0)
		t.Setenv(hydratorEnv, program)

		out, _, err := hydrate(t, "match.csraw2.tar", func() { hydrateCheck = true })
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s\nthe output lacks %q:\n%s", c.answer, want, out)
			}
		}

		for _, not := range c.not {
			if strings.Contains(out, not) {
				t.Errorf("%s\nthe output has %q:\n%s", c.answer, not, out)
			}
		}
	}
}

func TestHydrateAlreadyThere(t *testing.T) {
	program, _ := fakeHydrator(t, `{"ok":true,"reused":true,"output":"/replays/hydrated.dem","console":"playdemo replays/hydrated","map":"de_example","patch":14202,"kit":14202,"route":"ag2"}`, 0)
	t.Setenv(hydratorEnv, program)

	out, _, err := hydrate(t, "match.csraw2.tar", func() { hydrateInstall = true })
	if err != nil || !strings.Contains(out, "Demo:    /replays/hydrated.dem  (it was already there)") || !strings.Contains(out, "playdemo replays/hydrated") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestHydrateCheck(t *testing.T) {
	program, argsFile := fakeHydrator(t, `{"ok":true,"check":true,"map":"de_example","date":"2025-01-02","patch":14202,"kit":14202,"route":"ag2"}`, 0)
	t.Setenv(hydratorEnv, program)

	out, _, err := hydrate(t, "match.dem", func() { hydrateCheck = true })
	if err != nil || !strings.Contains(out, "Result:  this match can be hydrated") || strings.Contains(out, "Demo:") {
		t.Errorf("%v\n%s", err, out)
	}

	if got, want := readArgs(t, argsFile), []string{"match", "-json", "-recording", "match.dem", "-check"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the hydrator was run with %v, want %v", got, want)
	}
}

func TestHydrateRefused(t *testing.T) {
	// A match that cannot be hydrated: the program ends with status 1 and still answers.
	program, _ := fakeHydrator(t, `{"ok":false,"reason":"the generator failed on this recording (patch 14130, kit of patch 14108): a field is missing","check":true,"map":"de_example","patch":14130,"kit":14108,"route":"pre-ag2"}`, 1)
	t.Setenv(hydratorEnv, program)

	out, _, err := hydrate(t, "match.csraw2.tar", func() { hydrateCheck = true })
	if err == nil || err.Error() != "this match cannot be hydrated: the generator failed on this recording (patch 14130, kit of patch 14108): a field is missing" {
		t.Errorf("error: %v", err)
	}

	if !strings.Contains(out, "Build:   patch 14130") || strings.Contains(out, "can be hydrated") {
		t.Errorf("output:\n%s", out)
	}
}

func TestHydrateNoAnswer(t *testing.T) {
	// The program stopped before it could answer: its last line on stderr is passed on.
	program, _ := fakeHydrator(t, "", 2)
	t.Setenv(hydratorEnv, program)

	_, _, err := hydrate(t, "match.csraw2.tar", func() { hydrateInstall = true })
	if err == nil || !strings.Contains(err.Error(), "did not answer") || !strings.Contains(err.Error(), "progress of the stand-in") {
		t.Errorf("no answer and status 2: %v", err)
	}

	// It ended well and printed something else.
	program, _ = fakeHydrator(t, "usage: hydrator <command>", 0)
	t.Setenv(hydratorEnv, program)

	_, _, err = hydrate(t, "match.csraw2.tar", func() { hydrateInstall = true })
	if err == nil || !strings.Contains(err.Error(), "not its JSON result") {
		t.Errorf("something that is not JSON: %v", err)
	}

	// An answer without a reason still gives one.
	program, _ = fakeHydrator(t, `{"ok":false}`, 1)
	t.Setenv(hydratorEnv, program)

	_, _, err = hydrate(t, "match.csraw2.tar", func() { hydrateInstall = true })
	if err == nil || !strings.Contains(err.Error(), "the hydrator gave no reason") {
		t.Errorf("an answer without a reason: %v", err)
	}

	// Nothing is run when the command line is wrong, or when the program is not there.
	t.Setenv(hydratorEnv, filepath.Join(t.TempDir(), "missing"))

	if _, _, err = hydrate(t, "match.csraw2.tar", func() {}); err == nil || !strings.Contains(err.Error(), "give --out <file>, --install or --check") {
		t.Errorf("no mode: %v", err)
	}

	if _, _, err = hydrate(t, "match.csraw2.tar", func() { hydrateInstall = true }); err == nil || !strings.Contains(err.Error(), "$"+hydratorEnv) {
		t.Errorf("no program: %v", err)
	}
}
