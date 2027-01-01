package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

// hydratorEnv names the environment variable that holds the path of the hydrator program.
const hydratorEnv = "CS2_HYDRATOR"

var (
	hydrateRecording string
	hydrateOut       string
	hydrateInstall   bool
	hydrateCheck     bool
	hydrateForce     bool
	hydrateVerbose   bool
)

var hydrateCmd = &cobra.Command{
	Use:   "hydrate <recording.dem | archive.csraw2.tar>",
	Short: "Write a demo the game plays from a match (runs the separate hydrator program)",
	Long: `Turn a match back into a demo file the game client plays ("hydration").

This command does no hydration itself. It runs "hydrator match -json", a separate
program, and prints what it answers. The program is found through the environment
variable CS2_HYDRATOR (its path), else on $PATH.

The match is given as a recording (.dem) or as an archive (.csraw2.tar). The first
hydration of a match needs its recording: give the .dem itself, or name it with
--recording next to the archive. Later runs work from the archive alone. The archive
alone is also enough when the hydrator can borrow the start of another match of the
same map that it hydrated before; the output then says so.

One of --out, --install and --check says what to do:
  --out <file>   write the demo to that file
  --install      put the demo into the replays folder of the installed game, under a
                 name no recording has, and print the console line that plays it
  --check        only say whether this match can be hydrated; writes no demo

A generated demo is not a recording. Never pass one to parse, convert or replay.

Example:
  go-cs-metrics hydrate match.csraw2.tar --recording match.dem --install
  go-cs-metrics hydrate match.csraw2.tar --check`,
	Args: cobra.ExactArgs(1),
	RunE: runHydrate,
}

func init() {
	hydrateCmd.Flags().StringVar(&hydrateRecording, "recording", "", "the recording (.dem) of the match, next to an archive")
	hydrateCmd.Flags().StringVar(&hydrateOut, "out", "", "demo file to write")
	hydrateCmd.Flags().BoolVar(&hydrateInstall, "install", false, "put the demo into the replays folder of the installed game")
	hydrateCmd.Flags().BoolVar(&hydrateCheck, "check", false, "only say whether the match can be hydrated")
	hydrateCmd.Flags().BoolVar(&hydrateForce, "force", false, "do not use what an earlier run left (an existing --out file, a demo already in the replays folder, an earlier answer of --check)")
	hydrateCmd.Flags().BoolVar(&hydrateVerbose, "verbose", false, "show what the hydrator program prints while it works")
}

// hydrateResult is the JSON object "hydrator match -json" prints. The keys are that
// program's interface; only the ones shown here are read.
type hydrateResult struct {
	OK          bool     `json:"ok"`
	Reason      string   `json:"reason"`
	Check       bool     `json:"check"`
	Output      string   `json:"output"`
	Reused      bool     `json:"reused"`
	Console     string   `json:"console"`
	ConsoleNote string   `json:"console_note"`
	Map         string   `json:"map"`
	Date        string   `json:"date"`
	Patch       int      `json:"patch"`
	Kit         int      `json:"kit"`
	Route       string   `json:"route"`
	Seed        string   `json:"seed"`
	Animated    bool     `json:"animated"`
	Notes       []string `json:"notes"`
}

func runHydrate(cmd *cobra.Command, args []string) error {
	hargs, err := hydratorArgs(args[0], hydrateRecording, hydrateOut, hydrateInstall, hydrateCheck, hydrateForce)
	if err != nil {
		return err
	}

	program, err := findHydrator()
	if err != nil {
		return err
	}

	var progress io.Writer
	if hydrateVerbose {
		progress = cmd.ErrOrStderr()
	}

	res, err := runHydrator(program, hargs, progress)
	if err != nil {
		return err
	}

	printHydrateResult(cmd.OutOrStdout(), res)

	if !res.OK {
		return fmt.Errorf("this match cannot be hydrated: %s", res.Reason)
	}

	return nil
}

// hydratorArgs builds the arguments of "hydrator match" from this command's own.
func hydratorArgs(match, recording, out string, install, check, force bool) ([]string, error) {
	args := []string{"match", "-json"}

	switch {
	case strings.HasSuffix(match, ".csraw2.tar"):
		args = append(args, "-archive", match)
		if recording != "" {
			args = append(args, "-recording", recording)
		}
	case strings.HasSuffix(match, ".dem"):
		if recording != "" {
			return nil, errors.New("--recording goes with an archive: the match was already given as a recording")
		}

		args = append(args, "-recording", match)
	default:
		return nil, fmt.Errorf("%s is neither a recording (.dem) nor an archive (.csraw2.tar)", match)
	}

	switch {
	case out != "" && install:
		return nil, errors.New("give --out or --install, not both")
	case out == "" && !install && !check:
		return nil, errors.New("give --out <file>, --install or --check")
	}

	if out != "" {
		args = append(args, "-out", out)
	}

	if install {
		args = append(args, "-install")
	}

	if check {
		args = append(args, "-check")
	}

	if force {
		args = append(args, "-force")
	}

	return args, nil
}

// findHydrator returns the hydrator program: the path in $CS2_HYDRATOR, else "hydrator"
// on $PATH.
func findHydrator() (string, error) {
	if p := os.Getenv(hydratorEnv); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("$%s: %w", hydratorEnv, err)
		}

		return p, nil
	}

	p, err := exec.LookPath("hydrator")
	if err != nil {
		return "", fmt.Errorf("the hydrator program was not found: it is a separate program and not part of go-cs-metrics; "+
			"set $%s to its path, or put \"hydrator\" on $PATH", hydratorEnv)
	}

	return p, nil
}

// runHydrator runs the program and reads the one JSON object it prints on stdout. A
// match that cannot be hydrated is a result (OK false, with the reason), not an error:
// the program then ends with a non-zero status and still prints the object. What the
// program prints on stderr goes to progress when there is one.
func runHydrator(program string, args []string, progress io.Writer) (*hydrateResult, error) {
	var stdout, stderr bytes.Buffer

	c := exec.Command(program, args...)
	c.Stdout = &stdout
	c.Stderr = &stderr

	if progress != nil {
		c.Stderr = io.MultiWriter(&stderr, progress)
	}

	runErr := c.Run()

	res := &hydrateResult{}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), res); err != nil {
		// Not the answer of "hydrator match -json": an older program, or one that
		// stopped before it could answer. Its last line says most.
		said := lastLine(stderr.String())
		if said == "" {
			said = lastLine(stdout.String())
		}

		switch {
		case runErr != nil && said != "":
			return nil, fmt.Errorf("%s did not answer (%v): %s", program, runErr, said)
		case runErr != nil:
			return nil, fmt.Errorf("%s did not answer: %v", program, runErr)
		default:
			return nil, fmt.Errorf("%s printed something that is not its JSON result: %s", program, said)
		}
	}

	if !res.OK && res.Reason == "" {
		res.Reason = "the hydrator gave no reason"
	}

	return res, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// printHydrateResult prints what the hydrator answered, for a person.
func printHydrateResult(w io.Writer, res *hydrateResult) {
	if res.Map != "" {
		fmt.Fprintf(w, "Match:   %s", res.Map)

		if res.Date != "" {
			fmt.Fprintf(w, "  %s", res.Date)
		}

		fmt.Fprintln(w)
	}

	if res.Patch != 0 {
		fmt.Fprintf(w, "Build:   patch %d, route %s, build kit of patch %d\n", res.Patch, res.Route, res.Kit)
	}

	if !res.OK {
		return
	}

	// Whose start the demo has, and whether the players move their bodies. A hydrator
	// that does not say (an older one, or for a demo it found already made) gives no seed.
	switch {
	case res.Seed == "donor":
		fmt.Fprintln(w, "Start:   borrowed from another match of this map (what the players wear and carry is that match's)")
	case res.Seed != "":
		fmt.Fprintln(w, "Start:   the match's own")
	}

	switch {
	case res.Seed == "":
	case res.Animated:
		fmt.Fprintln(w, "Players: animated")
	default:
		fmt.Fprintln(w, "Players: not animated (they slide along their paths)")
	}

	switch {
	case res.Reused:
		fmt.Fprintf(w, "Demo:    %s  (it was already there)\n", res.Output)
	case res.Check:
		fmt.Fprintln(w, "Result:  this match can be hydrated")
	default:
		fmt.Fprintf(w, "Demo:    %s\n", res.Output)
	}

	if res.Console != "" {
		fmt.Fprintf(w, "\nIn the game's console:\n  %s\n", res.Console)

		if res.ConsoleNote != "" {
			fmt.Fprintf(w, "  (%s)\n", res.ConsoleNote)
		}
	}

	if len(res.Notes) > 0 {
		fmt.Fprintln(w, "\nNotes of the hydrator:")

		for _, n := range res.Notes {
			fmt.Fprintf(w, "  - %s\n", n)
		}
	}
}
