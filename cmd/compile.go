package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/pable/go-cs-metrics/internal/compile"
	"github.com/pable/go-cs-metrics/internal/roundquery"
	"github.com/pableeee/csraw"
)

var (
	compileDir        string
	compileQuery      string
	compileMap        string
	compileOut        string
	compileLimit      int
	compileLead       float64
	compileAfterPlant float64
	compileForce      bool
	compileFollow     string
	compileDeaths     bool
	compileBefore     float64
	compileAfter      float64
)

var compileCmd = &cobra.Command{
	Use:   "compile --out <file.csraw2.tar> (--dir <dir> --query <expression> | <archive.csraw2.tar>:<round>...)",
	Short: "Join rounds of several matches of one map into one archive",
	Long: `Put rounds of different matches, all on the same map, one after the other into a
new .csraw2.tar archive: a compilation, for example of executes. Turn it into a demo the
game plays with "hydrate", or into a 2D replay page with demoview.

The rounds come from a query (the expressions of the "query" command, over --dir) or are
named one by one as <archive>:<round>, in the order to show them. A query that finds more
than --limit takes them from as many different matches as it can.

Each clip starts shortly before the freeze time ends and stops a few seconds after the
bomb plant, or at the end of the round when there is none. The ten players are made up:
"T 1" to "T 5" and "CT 1" to "CT 5", because every clip has other people. A chat line at
the start of a clip names the match and the round.

With --follow <SteamID64> one player is followed through clips of that player's own
matches: always the first player, named "YOU", with "Mate 1" to "Mate 4" on the same side
and "Enemy 1" to "Enemy 5" on the other. The clips played as T come first, then those
played as CT, so the ten change sides once. A round without that player cannot be used.

With --deaths as well, every clip is a death of that player: it begins --before seconds
before the death, in the middle of the round, and ends --after seconds after it. An archive
named without a round gives every death in it, and --dir needs no --query then.

A compilation is not a match. parse and replay refuse it, and query skips it.

Examples:
  go-cs-metrics compile --dir ~/demos/converted-pro --map de_mirage --out mirage.csraw2.tar \
    --query 'planted && smokes_t >= 3 && flashes_t >= 2 && type_t == "full"'
  go-cs-metrics compile --out mine.csraw2.tar a.csraw2.tar:4 a.csraw2.tar:11 b.csraw2.tar:7
  go-cs-metrics compile --out me.csraw2.tar --follow 76561190000000000 a.csraw2.tar:4 b.csraw2.tar:7
  go-cs-metrics compile --out deaths.csraw2.tar --follow 76561190000000000 --deaths a.csraw2.tar
  go-cs-metrics hydrate mirage.csraw2.tar --install`,
	RunE: runCompile,
}

func init() {
	f := compileCmd.Flags()
	f.StringVar(&compileOut, "out", "", "archive to write, *.csraw2.tar (required)")
	f.StringVar(&compileDir, "dir", "", "root directory the query scans for .csraw2.tar files")
	f.StringVar(&compileQuery, "query", "", "expression that picks the rounds, as for the query command")
	f.StringVar(&compileMap, "map", "", "only rounds on this map, e.g. de_mirage")
	f.IntVar(&compileLimit, "limit", 10, fmt.Sprintf("how many rounds of a query to take, at most %d", compile.MaxClips))
	f.Float64Var(&compileLead, "lead", 3, fmt.Sprintf("seconds of freeze time before each clip, at least %d", compile.MinLeadSeconds))
	f.Float64Var(&compileAfterPlant, "after-plant", 10, "seconds to show after the bomb plant; 0 shows the whole round")
	f.StringVar(&compileFollow, "follow", "", "SteamID64 of a player to follow: always the first player, named \"YOU\"")
	f.BoolVar(&compileDeaths, "deaths", false, "show the deaths of the --follow player instead of whole rounds")
	f.Float64Var(&compileBefore, "before", 10, "with --deaths: seconds to show before each death")
	f.Float64Var(&compileAfter, "after", 3, "with --deaths: seconds to show after each death")
	f.BoolVar(&compileForce, "force", false, "write over an existing --out file")
	_ = compileCmd.MarkFlagRequired("out")
}

// roundRef names a round of an archive.
type roundRef struct {
	path  string
	round int
}

func runCompile(cmd *cobra.Command, args []string) error {
	if !isCSRaw2(compileOut) {
		return fmt.Errorf("--out must end in %s", csraw.Ext)
	}
	if _, err := os.Stat(compileOut); err == nil && !compileForce {
		return fmt.Errorf("%s exists: use --force to write over it", compileOut)
	}

	if compileDeaths && compileFollow == "" {
		return errors.New("--deaths needs --follow with the player's SteamID64")
	}
	if err := checkDeathFlags(cmd.Flags().Changed, compileDeaths); err != nil {
		return err
	}

	b, err := compile.New(compile.Options{
		LeadSeconds: compileLead, AfterPlantSeconds: compileAfterPlant, Follow: compileFollow,
		BeforeSeconds: compileBefore, AfterSeconds: compileAfter,
	})
	if err != nil {
		return err
	}

	var refs []roundRef
	limit := len(args)

	switch {
	case len(args) > 0 && (compileQuery != "" || compileDir != "" || compileMap != ""):
		return errors.New("give a query or a list of rounds, not both")
	case len(args) > 0:
		if refs, err = parseRoundRefs(args, compileDeaths); err != nil {
			return err
		}
		room := compile.MaxClips
		if compileDeaths && cmd.Flags().Changed("limit") {
			if room = compileLimit; room < 1 || room > compile.MaxClips {
				return fmt.Errorf("--limit must be from 1 to %d", compile.MaxClips)
			}
		}
		var left int
		if refs, left, err = everyDeath(refs, compileFollow, room); err != nil {
			return err
		}
		if left > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %d more deaths left out: the compilation holds %d\n", left, room)
		}
		limit = len(refs)
	case compileDir == "" || compileQuery == "" && !compileDeaths:
		return errors.New("name the rounds as <archive>:<round>, or give --dir and --query")
	default:
		if limit = compileLimit; limit < 1 || limit > compile.MaxClips {
			return fmt.Errorf("--limit must be from 1 to %d", compile.MaxClips)
		}
		var hits []roundquery.RoundRecord
		if compileQuery == "" {
			hits, err = scanDeaths(compileDir, compileMap, compileFollow)
		} else {
			hits, err = scanRounds(compileDir, compileQuery, compileMap, false)
		}
		if err != nil {
			return err
		}
		if refs, err = pickRounds(hits, compileMap); err != nil {
			return err
		}
	}

	if compileFollow != "" {
		if refs = followedSideFirst(b, refs, limit, len(args) == 0, compileDeaths); len(refs) == 0 {
			if compileDeaths {
				return errors.New("the followed player dies in none of these rounds")
			}
			return errors.New("the followed player is in no round of the query")
		}
	}
	deathsOf := ""
	if compileDeaths {
		deathsOf = compileFollow
	}
	if err := addRounds(b, refs, limit, len(args) == 0, deathsOf, cmd.ErrOrStderr()); err != nil {
		return err
	}

	res, err := b.Finish()
	if err != nil {
		return err
	}
	if err := writeArchive(compileOut, res.Match); err != nil {
		return err
	}

	printCompilation(cmd.OutOrStdout(), compileOut, res)

	return nil
}

// checkDeathFlags refuses the flags that would do nothing.
func checkDeathFlags(given func(string) bool, deaths bool) error {
	switch {
	case !deaths && given("before"):
		return errors.New("--before needs --deaths")
	case !deaths && given("after"):
		return errors.New("--after needs --deaths")
	case deaths && given("after-plant"):
		return errors.New("--after-plant does nothing with --deaths: use --after")
	}
	return nil
}

// parseRoundRefs reads "<archive>:<round>" arguments. With whole, an archive alone is one
// too, with round 0.
func parseRoundRefs(args []string, whole bool) ([]roundRef, error) {
	var refs []roundRef
	for _, a := range args {
		if whole && isCSRaw2(a) {
			refs = append(refs, roundRef{a, 0})
			continue
		}
		i := strings.LastIndex(a, ":")
		if i < 0 || !isCSRaw2(a[:i]) {
			return nil, fmt.Errorf("%q is not <archive%s>:<round>", a, csraw.Ext)
		}
		n, err := strconv.Atoi(a[i+1:])
		if err != nil {
			return nil, fmt.Errorf("%q does not end in a round number", a)
		}
		refs = append(refs, roundRef{a[:i], n})
	}
	return refs, nil
}

// everyDeath puts in the place of an archive without a round the rounds in which the
// player dies. The result has at most room rounds: those named one by one all stay, the
// others fill the rest in order, and left is how many had no place.
func everyDeath(refs []roundRef, steamID string, room int) (out []roundRef, left int, err error) {
	for _, r := range refs {
		if r.round != 0 {
			room--
		}
	}
	if room < 0 {
		return nil, 0, fmt.Errorf("these are %d rounds too many for a compilation", -room)
	}
	for _, r := range refs {
		if r.round != 0 {
			out = append(out, r)
			continue
		}
		m, err := openDeaths(r.path)
		if err != nil {
			return nil, 0, err
		}
		for _, n := range deathRounds(m, steamID) {
			if room == 0 {
				left++
				continue
			}
			room--
			out = append(out, roundRef{r.path, n})
		}
	}
	if len(out) == 0 {
		return nil, 0, errors.New("the followed player does not die in these matches")
	}
	return out, left, nil
}

// scanDeaths finds the rounds in which a player dies, in every archive under dir. It reads
// only the header and the kills.
func scanDeaths(dir, mapName, steamID string) ([]roundquery.RoundRecord, error) {
	paths, err := findArchives(dir)
	if err != nil {
		return nil, err
	}

	var hits []roundquery.RoundRecord
	for _, path := range paths {
		m, err := openDeaths(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  skip %s: %v\n", filepath.Base(path), err)
			continue
		}
		if m.Header.MatchType == compile.MatchType || mapName != "" && m.Header.Map != mapName {
			continue
		}
		for _, n := range deathRounds(m, steamID) {
			hits = append(hits, roundquery.RoundRecord{Path: path, Map: m.Header.Map, RoundNum: n})
		}
	}
	return hits, nil
}

// openDeaths reads the header and the kills of an archive.
func openDeaths(path string) (*csraw.Match, error) {
	a, err := csraw.OpenFile(path, csraw.StreamKills)
	if err != nil {
		return nil, err
	}
	return a.Match()
}

func deathRounds(m *csraw.Match, steamID string) []int {
	var out []int
	for _, r := range m.Header.Rounds {
		if compile.DeathTick(m, r.N, steamID) > 0 {
			out = append(out, r.N)
		}
	}
	return out
}

// pickRounds orders the rounds of a query so that the first ones come from as many
// matches as possible: one of each match, then a second one of each, and so on. All must
// be on one map.
func pickRounds(hits []roundquery.RoundRecord, mapName string) ([]roundRef, error) {
	maps := map[string]int{}
	byPath := map[string][]roundRef{}
	var paths []string

	for _, h := range hits {
		if mapName != "" && h.Map != mapName {
			continue
		}
		maps[h.Map]++
		if byPath[h.Path] == nil {
			paths = append(paths, h.Path)
		}
		byPath[h.Path] = append(byPath[h.Path], roundRef{h.Path, h.RoundNum})
	}

	if len(maps) == 0 {
		return nil, errors.New("the query found no round")
	}
	if len(maps) > 1 {
		var names []string
		for m, n := range maps {
			names = append(names, fmt.Sprintf("%s (%d)", m, n))
		}
		sort.Strings(names)
		return nil, fmt.Errorf("the query found rounds on several maps, pick one with --map: %s", strings.Join(names, ", "))
	}

	var refs []roundRef
	for i := 0; ; i++ {
		n := len(refs)
		for _, p := range paths {
			if i < len(byPath[p]) {
				refs = append(refs, byPath[p][i])
			}
		}
		if len(refs) == n {
			return refs, nil
		}
	}
}

// followedSideFirst puts the rounds the followed player plays as T before those played as
// CT, each group in the order given, so that the ten of the compilation change sides
// once. With pick (the rounds of a query) it first takes the first limit rounds that have
// that player (with deaths: in which that player dies), of whichever side, and drops the
// rest. Without, a round that lacks the
// player stays in the first group; addRounds says why it cannot be used.
func followedSideFirst(b *compile.Builder, refs []roundRef, limit int, pick, deaths bool) []roundRef {
	ofPath := map[string][]roundRef{}
	for _, r := range refs {
		ofPath[r.path] = append(ofPath[r.path], r)
	}

	side := map[roundRef]string{}
	known := map[string]bool{}
	var sorted []roundRef
	for _, r := range refs {
		if pick && len(sorted) == limit {
			break
		}
		if !known[r.path] { // each match is read once, whatever the order of the rounds
			known[r.path] = true
			if m, err := loadCSRaw2(r.path); err == nil {
				for _, o := range ofPath[r.path] {
					if !pick || !deaths || compile.DeathTick(m, o.round, compileFollow) > 0 {
						side[o], _ = b.SideOf(compile.Clip{Match: m, Round: o.round})
					}
				}
			}
		}
		if !pick || side[r] != "" {
			sorted = append(sorted, r)
		}
	}

	sort.SliceStable(sorted, func(i, j int) bool { return side[sorted[i]] != "CT" && side[sorted[j]] == "CT" })
	return sorted
}

// addRounds adds the rounds to the compilation until it has limit clips. With skip, a
// round that cannot be used is named on w and left out; without, it is an error. With
// deathsOf, a SteamID64, the clips are that player's deaths.
func addRounds(b *compile.Builder, refs []roundRef, limit int, skip bool, deathsOf string, w io.Writer) error {
	var (
		m    *csraw.Match
		open string
	)
	for _, r := range refs {
		if b.Len() == limit {
			return nil
		}

		label := strings.TrimSuffix(filepath.Base(r.path), csraw.Ext)
		err := error(nil)
		if open != r.path { // the match before is dropped: one is held at a time
			m, err = loadCSRaw2(r.path)
			open = r.path
			if err != nil {
				open = ""
			}
		}
		if err == nil {
			c := compile.Clip{Match: m, Label: label, Round: r.round}
			if deathsOf != "" {
				c.At = compile.DeathTick(m, r.round, deathsOf)
			}
			if deathsOf != "" && c.At == 0 {
				err = errors.New("the followed player does not die in it")
			} else {
				err = b.Add(c)
			}
		}
		if err != nil {
			err = fmt.Errorf("round %d of %s cannot be used: %w", r.round, label, err)
			if !skip {
				return err
			}
			fmt.Fprintf(w, "  skip: %v\n", err)
		}
	}
	return nil
}

// writeArchive writes the archive next to its final place first, so that a failure leaves
// no half of one.
func writeArchive(path string, m *csraw.Match) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".compile-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()

	if err = csraw.Write(f, m); err != nil {
		return err
	}
	if err = f.Chmod(0o644); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func printCompilation(w io.Writer, path string, res *compile.Result) {
	h := &res.Match.Header
	fmt.Fprintf(w, "%-4s  %6s  %8s  %6s  %-3s  %5s  %s\n", "CLIP", "TICK", "AT", "LENGTH", "WON", "ROUND", "MATCH")
	for i, c := range res.Clips {
		at := int(float64(c.Tick) / h.Tickrate)
		fmt.Fprintf(w, "%4d  %6d  %5d:%02d  %5.0fs  %-3s  %5d  %s\n", i+1, c.Tick, at/60, at%60,
			float64(c.EndTick-c.Tick)/h.Tickrate, c.Winner, c.Round, c.Label)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(w, "Note: %s\n", n)
	}
	fmt.Fprintf(w, "\n%d clips on %s written to %s\n", len(res.Clips), h.Map, path)
}
