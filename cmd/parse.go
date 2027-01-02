package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/pable/go-cs-metrics/internal/aggregator"
	"github.com/pableeee/csraw"
	"github.com/pable/go-cs-metrics/internal/compile"
	"github.com/pable/go-cs-metrics/internal/csraw2bridge"
	"github.com/pable/go-cs-metrics/internal/model"
	"github.com/pable/go-cs-metrics/internal/parser"
	"github.com/pable/go-cs-metrics/internal/parserv2"
	"github.com/pable/go-cs-metrics/internal/report"
	"github.com/pable/go-cs-metrics/internal/storage"
)

// parse command flags.
var (
	// playerSteamID is the optional focus player SteamID64 for highlighted output.
	playerSteamID uint64
	// matchType is the label stored alongside the demo (e.g. "Competitive", "FACEIT").
	matchType string
	// parseTier is the tier label for baseline comparisons (e.g. "faceit-5").
	parseTier string
	// parseBaseline marks the demo as a baseline reference match when true.
	parseBaseline bool
	// parseDir is an optional directory path; all *.dem and *.csraw2.tar files inside are parsed.
	parseDir string
	// parseWorkers is the number of parallel parse workers (0 = NumCPU).
	parseWorkers int
)

// parseCmd is the cobra command for parsing a CS2 demo file and storing its metrics.
var parseCmd = &cobra.Command{
	Use:   "parse [<demo.dem or .csraw2.tar>...] [--dir <directory>]",
	Short: "Parse one or more CS2 demo files and store metrics",
	Long: `Parse CS2 demo files and store all metrics in the database.

Accepts both raw .dem files (parserv2 → bridge) and .csraw2.tar intermediate
files (no demoinfocs, fast load).

Single file:
  parse match.dem
  parse match.csraw2.tar

Multiple files (shell glob):
  parse /replays/*.dem

Whole directory (picks up both .dem and .csraw2.tar):
  parse --dir /path/to/replays

When more than one demo is provided, full tables are suppressed and a
brief status line is printed per demo instead. Multiple demos are parsed
and aggregated in parallel (parse+aggregate workers); database writes are
always serialised. Use --workers to control concurrency (default: NumCPU).`,
	Args: cobra.ArbitraryArgs,
	RunE: runParse,
}

func init() {
	parseCmd.Flags().Uint64Var(&playerSteamID, "player", 0, "focus player SteamID64")
	parseCmd.Flags().StringVar(&matchType, "type", "Competitive", "match type label")
	parseCmd.Flags().StringVar(&parseTier, "tier", "", "tier label for baseline comparisons (e.g. faceit-5)")
	parseCmd.Flags().BoolVar(&parseBaseline, "baseline", false, "mark this demo as a baseline reference match")
	parseCmd.Flags().StringVar(&parseDir, "dir", "", "directory containing .dem or .csraw2.tar files to parse in bulk")
	parseCmd.Flags().IntVar(&parseWorkers, "workers", 0, "parallel parse+aggregate workers (0 = NumCPU)")
}

// demoMeta holds the event metadata written by cs-demo-downloader into event.json
// alongside each event's demo files.
type demoMeta struct {
	EventID   string `json:"event_id"`
	EventName string `json:"event_name"`
	Tier      string `json:"tier"`
}

// loadDemoMeta reads event.json from dir. Returns nil without error if the file
// is absent (the normal case for demos not managed by demoget).
func loadDemoMeta(dir string) *demoMeta {
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "event.json"))
	if err != nil {
		return nil
	}
	var m demoMeta
	if err := json.Unmarshal(data, &m); err != nil {
		fmt.Fprintf(os.Stderr, "warn: parse event.json in %s: %v\n", dir, err)
		return nil
	}
	return &m
}

// parseJob carries the input for one parse worker.
type parseJob struct {
	idx       int
	path      string
	quickHash string // pre-computed SHA-256 of first 64 KB; empty if unavailable
}

// parseResult carries the output of one parse+aggregate cycle.
type parseResult struct {
	idx          int
	path         string
	quickHash    string // passed through from parseJob
	raw          *model.RawMatch // nil on error
	matchStats   []model.PlayerMatchStats
	roundStats   []model.PlayerRoundStats
	weaponStats  []model.PlayerWeaponStats
	duelSegs     []model.PlayerDuelSegment
	deathEvents  []model.PlayerDeathEvent
	flashEvents  []model.FlashEvent
	parseElapsed time.Duration
	aggElapsed   time.Duration
	err          error
}

// isCSRaw2 reports whether path is a .csraw2.tar intermediate file.
func isCSRaw2(path string) bool {
	return strings.HasSuffix(path, ".csraw2.tar")
}

// loadAndBridge parses path (either .dem via parserv2 or .csraw2.tar via the
// archive reader) and runs the csraw2bridge to produce a model.RawMatch ready
// for the aggregator. It also returns the unprefixed quick hash from the
// header so callers can pass it to the DB.
func loadAndBridge(path, matchType, tier string) (raw *model.RawMatch, quickHash string, err error) {
	var m *csraw.Match
	if isCSRaw2(path) {
		f, openErr := os.Open(path)
		if openErr != nil {
			return nil, "", fmt.Errorf("open archive: %w", openErr)
		}
		defer f.Close()
		m, err = csraw.Read(f)
		if err != nil {
			return nil, "", fmt.Errorf("read archive: %w", err)
		}
		if m.Header.MatchType == compile.MatchType {
			return nil, "", errors.New("a compilation of rounds of other matches, not a match")
		}
	} else {
		m, err = parserv2.ParseDemoV2(path, tier, matchType, parserv2.WithoutSounds()) // the metrics use no sounds
		if err != nil {
			return nil, "", err
		}
	}
	raw, err = csraw2bridge.ToRawMatch(m)
	if err != nil {
		return nil, "", fmt.Errorf("bridge: %w", err)
	}
	quickHash = strings.TrimPrefix(m.Header.QuickHash, "sha256:")
	return raw, quickHash, nil
}

// quickHashFromArchive reads only header.json from a .csraw2.tar and returns
// the embedded quick hash with the "sha256:" prefix stripped. Cheap enough to
// use as a pre-check before the full parquet decode.
func quickHashFromArchive(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, err := csraw.ReadHeader(f)
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(h.QuickHash, "sha256:"), nil
}

// runDemoWorker consumes parseJobs, calls loadAndBridge+Aggregate for each, and
// sends a parseResult to results. It exits when jobs is closed.
func runDemoWorker(jobs <-chan parseJob, results chan<- parseResult, mt, tier string) {
	for job := range jobs {
		res := parseResult{idx: job.idx, path: job.path, quickHash: job.quickHash}

		t0 := time.Now()
		raw, qh, err := loadAndBridge(job.path, mt, tier)
		res.parseElapsed = time.Since(t0)
		if err != nil {
			res.err = fmt.Errorf("parse: %w", err)
			results <- res
			continue
		}
		// Prefer the just-computed quick hash if we didn't have one already
		// (e.g. .csraw2.tar inputs skip the cheap pre-check phase).
		if res.quickHash == "" {
			res.quickHash = qh
		}
		res.raw = raw

		t1 := time.Now()
		ms, rs, ws, ds, des, fes, err := aggregator.Aggregate(raw)
		res.aggElapsed = time.Since(t1)
		if err != nil {
			res.err = fmt.Errorf("aggregate: %w", err)
			results <- res
			continue
		}
		res.matchStats = ms
		res.roundStats = rs
		res.weaponStats = ws
		res.duelSegs = ds
		res.deathEvents = des
		res.flashEvents = fes
		results <- res
	}
}

// runParse parses one or more demo files, aggregates metrics, stores them in
// the database, and prints report tables. When more than one demo is provided
// (via args or --dir), full tables are suppressed and a brief status line is
// printed per demo instead. Multiple demos are parsed in parallel via a worker
// pool; all DB writes happen on the calling goroutine to avoid SQLite contention.
func runParse(cmd *cobra.Command, args []string) error {
	// Collect demo paths from positional args and --dir.
	paths := append([]string(nil), args...)
	for _, p := range paths {
		if isGeneratedDemo(p) {
			return fmt.Errorf("%s is a demo written by the hydrator, not a recording: it is never stored", filepath.Base(p))
		}
	}
	if parseDir != "" {
		entries, err := os.ReadDir(parseDir)
		if err != nil {
			return fmt.Errorf("read dir: %w", err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if filepath.Ext(name) == ".dem" || strings.HasSuffix(name, ".csraw2.tar") {
				paths = append(paths, filepath.Join(parseDir, name))
			}
		}
	}
	paths = dropGenerated(os.Stderr, paths)
	if len(paths) == 0 {
		return fmt.Errorf("no demo files specified; provide file args or --dir")
	}

	// Load event metadata from the event.json sidecar written by demoget.
	// --dir is the canonical location; fall back to the directory of the first file.
	metaDir := parseDir
	if metaDir == "" {
		metaDir = filepath.Dir(paths[0])
	}
	meta := loadDemoMeta(metaDir)

	// Effective tier: flag takes precedence, sidecar fills the gap, empty is fine.
	effectiveTier := parseTier
	effectiveEventID := ""
	if meta != nil {
		if effectiveTier == "" {
			effectiveTier = meta.Tier
		}
		effectiveEventID = meta.EventID
		if meta.EventID != "" {
			fmt.Fprintf(os.Stderr, "Event: %s (%s), tier=%q\n",
				meta.EventName, meta.EventID, meta.Tier)
		}
	}

	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return fmt.Errorf("create db dir: %w", err)
	}
	db, err := storage.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open storage: %w", err)
	}
	defer db.Close()

	// Redirect os.Stderr through a pipe for the duration of all parsing.
	// A single filter goroutine silently drops "unknown grenade model N" lines
	// that the demoinfocs-golang library prints directly to os.Stderr for
	// Source 2 grenade entities whose model hash it hasn't indexed yet; all
	// other lines are forwarded to the real stderr unchanged.
	//
	// Using a single pipe shared across all workers is safe: POSIX guarantees
	// that concurrent pipe writes ≤ PIPE_BUF bytes are atomic, and each
	// "unknown grenade model N" line is well under that limit.
	origStderr := os.Stderr
	pr, pw, pipeErr := os.Pipe()
	var stderrDone chan struct{}
	if pipeErr == nil {
		os.Stderr = pw
		stderrDone = make(chan struct{})
		go func() {
			defer close(stderrDone)
			sc := bufio.NewScanner(pr)
			for sc.Scan() {
				line := sc.Text()
				if !strings.HasPrefix(line, "unknown grenade model ") {
					fmt.Fprintln(origStderr, line)
				}
			}
		}()
	}

	// restoreStderr closes the write end of the pipe (signalling EOF to the
	// filter goroutine), restores os.Stderr, and waits for all buffered output
	// to drain. Idempotent via sync.Once.
	var restoreOnce sync.Once
	restoreStderr := func() {
		restoreOnce.Do(func() {
			if pipeErr == nil {
				pw.Close()
				os.Stderr = origStderr
				<-stderrDone
			}
		})
	}
	defer restoreStderr()

	// ── Single-file path ─────────────────────────────────────────────────────
	// Parse sequentially and print full report tables.
	if len(paths) == 1 {
		demoPath := paths[0]
		fmt.Fprintf(os.Stdout, "Parsing %s...\n", demoPath)

		// Cheap quick-hash pre-check before the full parse.
		var singleQuickHash string
		if isCSRaw2(demoPath) {
			singleQuickHash, _ = quickHashFromArchive(demoPath)
		} else {
			singleQuickHash, _ = parser.QuickHash(demoPath)
		}
		if singleQuickHash != "" {
			found, fullHash, _ := db.DemoExistsByQuickHash(singleQuickHash)
			if found {
				restoreStderr()
				if err := db.UpdateDemoMeta(fullHash, singleQuickHash, matchType, effectiveTier, effectiveEventID, parseBaseline); err != nil {
					return fmt.Errorf("update demo meta: %w", err)
				}
				fmt.Fprintf(os.Stdout, "Demo %s already stored — showing cached results.\n\n", fullHash[:12])
				return showByHash(db, fullHash)
			}
		}

		t0 := time.Now()
		raw, qh, parseErr := loadAndBridge(demoPath, matchType, effectiveTier)
		parseElapsed := time.Since(t0)
		restoreStderr() // no more library stderr output after this point
		if parseErr != nil {
			return fmt.Errorf("parse demo: %w", parseErr)
		}
		if singleQuickHash == "" {
			singleQuickHash = qh
		}

		// Final DB existence check by full hash (handles cases where the
		// quick-hash pre-check missed because the column wasn't populated for
		// older rows).
		exists, dbErr := db.DemoExists(raw.DemoHash)
		if dbErr != nil {
			return fmt.Errorf("check demo: %w", dbErr)
		}
		if exists {
			if err := db.UpdateDemoMeta(raw.DemoHash, singleQuickHash, matchType, effectiveTier, effectiveEventID, parseBaseline); err != nil {
				return fmt.Errorf("update demo meta: %w", err)
			}
			fmt.Fprintf(os.Stdout, "Demo %s already stored — showing cached results.\n\n", raw.DemoHash[:12])
			return showByHash(db, raw.DemoHash)
		}

		t1 := time.Now()
		matchStats, roundStats, weaponStats, duelSegs, deathEvents, flashEvents, err := aggregator.Aggregate(raw)
		aggElapsed := time.Since(t1)
		if err != nil {
			return fmt.Errorf("aggregate: %w", err)
		}

		ctScore, tScore := computeScore(raw.Rounds)
		demoTier := effectiveTier
		if demoTier == "" {
			demoTier = raw.Tier // .csraw2.tar input: fall back to the archive header
		}
		summary := model.MatchSummary{
			DemoHash:   raw.DemoHash,
			MapName:    raw.MapName,
			MatchDate:  raw.MatchDate,
			MatchType:  raw.MatchType,
			Incomplete: raw.Incomplete,
			Tickrate:   raw.Tickrate,
			CTScore:    ctScore,
			TScore:     tScore,
			Tier:       demoTier,
			IsBaseline: parseBaseline,
			EventID:    effectiveEventID,
		}

		if err := db.InsertDemo(summary, singleQuickHash); err != nil {
			return fmt.Errorf("insert demo: %w", err)
		}
		if err := db.InsertPlayerMatchStats(matchStats); err != nil {
			return fmt.Errorf("insert player stats: %w", err)
		}
		if err := db.InsertPlayerRoundStats(roundStats); err != nil {
			return fmt.Errorf("insert round stats: %w", err)
		}
		if err := db.InsertPlayerWeaponStats(weaponStats); err != nil {
			return fmt.Errorf("insert weapon stats: %w", err)
		}
		if err := db.InsertPlayerDuelSegments(duelSegs); err != nil {
			return fmt.Errorf("insert duel segments: %w", err)
		}
		if err := db.InsertGrenadeEvents(raw.DemoHash, raw.MatchDate, raw.MapName, raw.Grenades); err != nil {
			return fmt.Errorf("insert grenade events: %w", err)
		}
		if err := db.InsertPlayerDeathEvents(raw.DemoHash, deathEvents); err != nil {
			return fmt.Errorf("insert death events: %w", err)
		}
		if err := db.InsertFlashEvents(raw.DemoHash, flashEvents); err != nil {
			return fmt.Errorf("insert flash events: %w", err)
		}

		fmt.Fprintf(os.Stdout, "  parse: %s  aggregate: %s  total: %s\n\n",
			parseElapsed.Round(time.Millisecond),
			aggElapsed.Round(time.Millisecond),
			(parseElapsed+aggElapsed).Round(time.Millisecond))

		clutch, err := db.GetClutchStatsByDemo(summary.DemoHash)
		if err != nil {
			return fmt.Errorf("get clutch stats: %w", err)
		}
		report.PrintMatchSummary(os.Stdout, summary)
		report.PrintPlayerRosterTable(os.Stdout, matchStats)
		report.PrintPlayerTable(matchStats, playerSteamID)
		report.PrintDuelTable(os.Stdout, matchStats, playerSteamID)
		report.PrintCrosshairTable(os.Stdout, matchStats, playerSteamID)
		report.PrintAWPTable(os.Stdout, matchStats, playerSteamID)
		report.PrintWeaponTable(os.Stdout, weaponStats, matchStats, playerSteamID)
		report.PrintAimTimingTable(os.Stdout, matchStats, playerSteamID)
		report.PrintMatchClutchTable(os.Stdout, matchStats, clutch)
		return nil
	}

	// ── Bulk path: parallel parse+aggregate, serial DB writes ────────────────
	numWorkers := parseWorkers
	if numWorkers <= 0 {
		numWorkers = runtime.NumCPU()
	}
	if numWorkers > len(paths) {
		numWorkers = len(paths)
	}

	fmt.Fprintf(os.Stdout, "Parsing %d demos with %d worker(s)...\n", len(paths), numWorkers)

	var stored, skipped, failed int

	// Phase 1: quick-hash pre-check — identify already-stored demos without
	// a full parse. Reading 64 KB per .dem or just the tar header for a
	// .csraw2.tar costs milliseconds vs. minutes for a full parse.
	var pendingJobs []parseJob
	for i, p := range paths {
		name := filepath.Base(p)
		tag := fmt.Sprintf("[%d/%d] %s", i+1, len(paths), name)

		var qh string
		var qhErr error
		if isCSRaw2(p) {
			qh, qhErr = quickHashFromArchive(p)
		} else {
			qh, qhErr = parser.QuickHash(p)
		}
		if qhErr == nil && qh != "" {
			found, fullHash, dbErr := db.DemoExistsByQuickHash(qh)
			if dbErr == nil && found {
				if err := db.UpdateDemoMeta(fullHash, qh, matchType, effectiveTier, effectiveEventID, parseBaseline); err != nil {
					fmt.Fprintf(origStderr, "  %s  warn: update meta: %v\n", tag, err)
				}
				fmt.Fprintf(os.Stdout, "  %s  skipped (quick-hash match)\n", tag)
				skipped++
				continue
			}
		}
		pendingJobs = append(pendingJobs, parseJob{idx: i, path: p, quickHash: qh})
	}

	if len(pendingJobs) == 0 {
		restoreStderr()
		fmt.Fprintf(os.Stdout, "\nDone: %d stored, %d skipped, %d failed (total %d)\n",
			stored, skipped, failed, len(paths))
		return nil
	}

	// Phase 2: full parse for demos not found by quick hash.
	if numWorkers > len(pendingJobs) {
		numWorkers = len(pendingJobs)
	}

	// writeDemoResult handles the DB write for a parsed demo and returns whether
	// the demo was stored (true) or skipped/failed (false).
	writeDemoResult := func(res parseResult) (didStore bool, err error) {
		name := filepath.Base(res.path)
		tag := fmt.Sprintf("[%d/%d] %s", res.idx+1, len(paths), name)

		if res.err != nil {
			fmt.Fprintf(origStderr, "  %s  error: %v\n", tag, res.err)
			failed++
			return false, nil
		}

		exists, err := db.DemoExists(res.raw.DemoHash)
		if err != nil {
			return false, fmt.Errorf("check demo %s: %w", name, err)
		}
		if exists {
			if err := db.UpdateDemoMeta(res.raw.DemoHash, res.quickHash, matchType, effectiveTier, effectiveEventID, parseBaseline); err != nil {
				return false, fmt.Errorf("update demo meta %s: %w", name, err)
			}
			fmt.Fprintf(os.Stdout, "  %s  skipped (already stored, metadata updated)\n", tag)
			skipped++
			return false, nil
		}

		ctScore, tScore := computeScore(res.raw.Rounds)
		demoTier := effectiveTier
		if demoTier == "" {
			demoTier = res.raw.Tier // .csraw2.tar input: fall back to the archive header
		}
		summary := model.MatchSummary{
			DemoHash:   res.raw.DemoHash,
			MapName:    res.raw.MapName,
			MatchDate:  res.raw.MatchDate,
			MatchType:  res.raw.MatchType,
			Incomplete: res.raw.Incomplete,
			Tickrate:   res.raw.Tickrate,
			CTScore:    ctScore,
			TScore:     tScore,
			Tier:       demoTier,
			IsBaseline: parseBaseline,
			EventID:    effectiveEventID,
		}
		if err := db.InsertDemo(summary, res.quickHash); err != nil {
			return false, fmt.Errorf("insert demo: %w", err)
		}
		if err := db.InsertPlayerMatchStats(res.matchStats); err != nil {
			return false, fmt.Errorf("insert player stats: %w", err)
		}
		if err := db.InsertPlayerRoundStats(res.roundStats); err != nil {
			return false, fmt.Errorf("insert round stats: %w", err)
		}
		if err := db.InsertPlayerWeaponStats(res.weaponStats); err != nil {
			return false, fmt.Errorf("insert weapon stats: %w", err)
		}
		if err := db.InsertPlayerDuelSegments(res.duelSegs); err != nil {
			return false, fmt.Errorf("insert duel segments: %w", err)
		}
		if err := db.InsertGrenadeEvents(res.raw.DemoHash, res.raw.MatchDate, res.raw.MapName, res.raw.Grenades); err != nil {
			return false, fmt.Errorf("insert grenade events: %w", err)
		}
		if err := db.InsertPlayerDeathEvents(res.raw.DemoHash, res.deathEvents); err != nil {
			return false, fmt.Errorf("insert death events: %w", err)
		}
		if err := db.InsertFlashEvents(res.raw.DemoHash, res.flashEvents); err != nil {
			return false, fmt.Errorf("insert flash events: %w", err)
		}
		fmt.Fprintf(os.Stdout, "  %s  stored: %s  %s  %d–%d  %d players  %d rounds  (parse %s  agg %s  total %s)\n",
			tag,
			summary.MapName, summary.MatchDate, ctScore, tScore,
			len(res.matchStats), len(res.raw.Rounds),
			res.parseElapsed.Round(time.Millisecond),
			res.aggElapsed.Round(time.Millisecond),
			(res.parseElapsed+res.aggElapsed).Round(time.Millisecond))
		stored++
		return true, nil
	}

	if numWorkers == 1 {
		// Sequential path: parse → write → FreeOSMemory → repeat.
		// This guarantees all heap pages from demo N are returned to the OS
		// before demo N+1 starts, preventing RSS from accumulating across demos.
		// (With a goroutine pool the next parse begins before FreeOSMemory runs,
		// which can compound across sequential demos to trigger the OOM killer.)
		for _, job := range pendingJobs {
			res := parseResult{idx: job.idx, path: job.path, quickHash: job.quickHash}
			t0 := time.Now()
			raw, qh, parseErr := loadAndBridge(job.path, matchType, effectiveTier)
			res.parseElapsed = time.Since(t0)
			if parseErr != nil {
				res.err = fmt.Errorf("parse: %w", parseErr)
			} else {
				if res.quickHash == "" {
					res.quickHash = qh
				}
				res.raw = raw
				t1 := time.Now()
				ms, rs, ws, ds, des, fes, aggErr := aggregator.Aggregate(raw)
				res.aggElapsed = time.Since(t1)
				if aggErr != nil {
					res.err = fmt.Errorf("aggregate: %w", aggErr)
				} else {
					res.matchStats = ms
					res.roundStats = rs
					res.weaponStats = ws
					res.duelSegs = ds
					res.deathEvents = des
					res.flashEvents = fes
				}
			}
			if _, err := writeDemoResult(res); err != nil {
				return err
			}
			// Release all references so GC can collect the parsed data, then
			// return idle heap pages to the OS before starting the next parse.
			// Both the struct fields AND the local variable `raw` must be nilled:
			// res.raw=nil drops the struct's copy, but `raw` (declared in this
			// loop iteration's scope) still holds the pointer and keeps the
			// entire RawMatch live during FreeOSMemory's GC scan.
			raw = nil
			res.raw = nil
			res.matchStats = nil
			res.roundStats = nil
			res.weaponStats = nil
			res.duelSegs = nil
			debug.FreeOSMemory()
		}
	} else {
		// Parallel path: worker pool for N > 1.
		jobs := make(chan parseJob, numWorkers)
		resultsCh := make(chan parseResult, numWorkers)

		var wg sync.WaitGroup
		for w := 0; w < numWorkers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				runDemoWorker(jobs, resultsCh, matchType, effectiveTier)
			}()
		}
		go func() {
			for _, job := range pendingJobs {
				jobs <- job
			}
			close(jobs)
		}()
		go func() {
			wg.Wait()
			close(resultsCh)
		}()

		for res := range resultsCh {
			if _, err := writeDemoResult(res); err != nil {
				return err
			}
		}
	}

	restoreStderr()
	fmt.Fprintf(os.Stdout, "\nDone: %d stored, %d skipped, %d failed (total %d)\n",
		stored, skipped, failed, len(paths))
	return nil
}

// computeScore tallies the CT and T round wins from the parsed round data.
func computeScore(rounds []model.RawRound) (ctScore, tScore int) {
	for _, r := range rounds {
		switch r.WinnerTeam {
		case model.TeamCT:
			ctScore++
		case model.TeamT:
			tScore++
		}
	}
	return
}

// showByHash loads a previously stored demo by its full hash and prints all
// report tables. Used when a re-parsed demo is already in the database.
func showByHash(db *storage.DB, hash string) error {
	demo, err := db.GetDemoByPrefix(hash)
	if err != nil || demo == nil {
		return fmt.Errorf("demo not found: %s", hash)
	}
	stats, err := db.GetPlayerMatchStats(hash)
	if err != nil {
		return err
	}
	sideStats, err := db.GetPlayerSideStats(hash)
	if err != nil {
		return err
	}
	weaponStats, err := db.GetPlayerWeaponStats(hash)
	if err != nil {
		return err
	}
	clutch, err := db.GetClutchStatsByDemo(hash)
	if err != nil {
		return fmt.Errorf("get clutch stats: %w", err)
	}
	report.PrintMatchSummary(os.Stdout, *demo)
	report.PrintPlayerRosterTable(os.Stdout, stats)
	report.PrintPlayerTable(stats, playerSteamID)
	report.PrintPlayerSideTable(os.Stdout, sideStats, playerSteamID)
	report.PrintDuelTable(os.Stdout, stats, playerSteamID)
	report.PrintCrosshairTable(os.Stdout, stats, playerSteamID)
	report.PrintAWPTable(os.Stdout, stats, playerSteamID)
	report.PrintWeaponTable(os.Stdout, weaponStats, stats, playerSteamID)
	report.PrintAimTimingTable(os.Stdout, stats, playerSteamID)
	report.PrintMatchClutchTable(os.Stdout, stats, clutch)
	return nil
}
