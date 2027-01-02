// Package compile joins rounds of several matches of one map into a new match: a
// compilation, for example every execute a query found. The result is an ordinary
// csraw.Match, so whatever reads an archive can show it (the round viewer) or turn it
// into a demo (the hydrator).
//
// A compilation is not a record of a match. Its ten players are made up: the T side of
// every clip sits on slots 0-4 and the CT side on slots 5-9, whoever they were, so nobody
// changes sides and all clips fit ten players. Its rounds are the clips, its score counts
// the clips each side won, and its header says MatchType, which keeps it out of the
// metrics database.
//
// With Options.Follow one player is followed instead: that player is always on slot 0 and
// is named "YOU", the four on the same side sit on slots 1-4 and the other side on slots
// 5-9, whichever side that is in the clip. The ten then change sides wherever the followed
// player does, as a match does at its half, so the caller puts the clips of one side
// before those of the other (SideOf says which side a clip is).
package compile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/pableeee/csraw"
)

const (
	// MatchType is the header's match_type of a compilation.
	MatchType = "compiled"
	// Writer is the header's writer.
	Writer = "go-cs-metrics compile"
	// FollowedName is the name of the followed player, see Options.Follow.
	FollowedName = "YOU"

	// MaxClips bounds a compilation. The game keeps some per-round tables for 30 rounds.
	MaxClips = 30
	// MinLeadSeconds: the hydrator takes the first 68 ticks from another recording, and
	// the first clip must still be in its freeze time there.
	MinLeadSeconds = 2

	tailSeconds = 2 // what is shown of a clip after its round end
	perSide     = 5
	layout      = "1" // part of the identity: change it when the same clips give another result
	// accountBase is a block of account ids near the top of the range, which no person has.
	accountBase = uint64(76561197960265728) + 0xFFFF0000
)

// Clip is one round of one match.
type Clip struct {
	Match *csraw.Match
	Label string // names the match, e.g. its file name
	Round int
	// At is a tick of the match, such as a death. The clip then shows the time around it,
	// from Options.BeforeSeconds before to Options.AfterSeconds after, and not the round.
	At int32
}

// Options says how much of a round a clip shows.
type Options struct {
	LeadSeconds       float64 // of the freeze time, before it ends; a clip with At stands still that long
	AfterPlantSeconds float64 // after the bomb plant; 0 shows the round to its end
	BeforeSeconds     float64 // for a clip with At
	AfterSeconds      float64
	// Follow is the SteamID64 of a player every clip must have: see the package comment.
	Follow string
}

// Placed is a clip in the compilation.
type Placed struct {
	Label   string
	Round   int // in its match
	Tick    int // where the clip starts in the compilation
	EndTick int
	Winner  string
}

// Result is a compilation and the account of it.
type Result struct {
	Match *csraw.Match
	Clips []Placed
	Notes []string
}

// Builder adds clips one at a time, so that the caller need not hold every match.
type Builder struct {
	opt    Options
	out    *csraw.Match
	clips  []Placed
	notes  []string
	id     strings.Builder
	every  int32
	next   int32 // start tick of the next clip
	ids    uint32
	fires  uint32
	names  map[uint32]string // sounds
	sounds bool              // every source so far has them
	oldest [3]int            // schema of the oldest source
	newest [3]int
	score  map[string]int
	side   string // of the followed player in the last clip
}

// New returns an empty Builder.
func New(opt Options) (*Builder, error) {
	if opt.LeadSeconds < MinLeadSeconds {
		return nil, fmt.Errorf("a clip needs at least %d seconds before the freeze time ends", MinLeadSeconds)
	}
	if opt.AfterPlantSeconds < 0 {
		return nil, errors.New("the time after the plant cannot be negative")
	}

	if opt.BeforeSeconds < 0 || opt.AfterSeconds < 0 {
		return nil, errors.New("the time before and after a moment cannot be negative")
	}

	return &Builder{
		opt:    opt,
		out:    &csraw.Match{Header: csraw.Header{WeaponTable: map[string]string{}, PlaceTable: map[string]string{}}},
		names:  map[uint32]string{},
		sounds: true,
		score:  map[string]int{},
	}, nil
}

// Len is the number of clips added.
func (b *Builder) Len() int { return len(b.clips) }

// Add appends a clip. A round that cannot be used gives an error and leaves the
// compilation as it was.
func (b *Builder) Add(c Clip) error {
	h := &c.Match.Header

	if h.MatchType == MatchType {
		return errors.New("it is a compilation itself")
	}
	if len(b.clips) >= MaxClips {
		return fmt.Errorf("a compilation holds at most %d clips", MaxClips)
	}

	r, limit, err := findRound(h, c.Round)
	if err != nil {
		return err
	}

	if h.Sampling.BaselineHz <= 0 || h.Tickrate <= 0 {
		return errors.New("its header gives no tick rate or sampling rate")
	}
	every := int32(h.Tickrate) / int32(h.Sampling.BaselineHz)
	if every < 1 || float64(every)*float64(h.Sampling.BaselineHz) != h.Tickrate {
		return errors.New("its tick rate is not a multiple of its sampling rate")
	}

	version, err := schemaVersion(h.CSRawSchemaVersion)
	if err != nil {
		return err
	}

	if len(b.clips) > 0 {
		o := &b.out.Header
		if h.Map != o.Map {
			return fmt.Errorf("it is on %s and the compilation on %s", h.Map, o.Map)
		}
		if h.Tickrate != o.Tickrate || every != b.every {
			return errors.New("its tick or sampling rate differs from the other clips'")
		}
	}

	slots, side, err := sides(c.Match, r, b.opt.Follow)
	if err != nil {
		return err
	}

	// The window of the source: from tick a up to, not including, tick z.
	lead := int32(b.opt.LeadSeconds * h.Tickrate)
	a := max(int32(r.StartTick), int32(r.FreezeEndTick)-lead)
	a += (every - a%every) % every // samples lie on this grid, and stay on it

	end := int32(r.EndTick)
	cut := false // the clip begins in the middle of the round
	if c.At > 0 {
		if c.At < int32(r.FreezeEndTick) || c.At > end {
			return errors.New("the moment to show is not in the round")
		}
		end = min(end, c.At+int32(b.opt.AfterSeconds*h.Tickrate))
		t := c.At - int32(b.opt.BeforeSeconds*h.Tickrate)
		if t -= t % every; t > int32(r.FreezeEndTick) {
			cut, a = true, t
		}
	} else if p := int32(r.BombPlantTick); p > 0 && b.opt.AfterPlantSeconds > 0 {
		end = min(end, p+int32(b.opt.AfterPlantSeconds*h.Tickrate))
	}
	z := min(end+int32(tailSeconds*h.Tickrate), limit)

	if !cut && a >= int32(r.FreezeEndTick) || end <= max(a, int32(r.FreezeEndTick)) || z <= end {
		return errors.New("its ticks are out of order")
	}

	// From here on nothing fails.
	if len(b.clips) == 0 {
		b.begin(h, every, side)
		b.oldest, b.newest = version, version
	}
	if less(version, b.oldest) {
		b.oldest = version
	}
	if less(b.newest, version) {
		b.newest = version
	}
	b.sounds = b.sounds && h.SoundsRecorded
	b.out.Header.MatchDate = max(b.out.Header.MatchDate, h.MatchDate)
	b.out.Header.SourceDemMtime = max(b.out.Header.SourceDemMtime, h.SourceDemMtime)

	n := len(b.clips) + 1
	s := &splice{b: b, src: c.Match, a: a, z: z, shift: b.next - a, start: b.next, round: int16(n), slots: slots,
		projectiles: map[uint32]uint32{0: 0}, infernos: map[uint32]uint32{}, over: map[uint32]int32{}}
	freezeEnd := int32(r.FreezeEndTick) + s.shift
	if cut {
		freezeEnd = b.next + lead + (every-lead%every)%every
		s.shift = freezeEnd - a
		s.stage(r)
	}
	s.copy()
	s.stock(freezeEnd)

	// The score belongs to the five who won it and goes with them when the sides change.
	if side != b.side && b.side != "" {
		b.score["T"], b.score["CT"] = b.score["CT"], b.score["T"]
	}
	b.side = side
	b.score[r.Winner]++

	nr := csraw.Round{
		N: n, StartTick: int(b.next), FreezeEndTick: int(freezeEnd), EndTick: int(end + s.shift),
		Winner: r.Winner, WinReason: r.WinReason, Phase: "regulation",
		TScoreAfter: b.score["T"], CTScoreAfter: b.score["CT"],
	}
	if p := int32(r.BombPlantTick); p >= a && p <= end {
		nr.BombPlantTick = int(p + s.shift)
	}
	if k := int32(r.FirstKillTick); k >= a && k <= end {
		nr.FirstKillTick = int(k + s.shift)
	}
	if cut { // what is told again has another tick; the rows after the end are not the round's
		for i := len(b.out.BombActions) - 1; i >= 0 && b.out.BombActions[i].Round == s.round; i-- {
			if v := &b.out.BombActions[i]; v.Action == csraw.BombActionPlantComplete && int(v.Tick) <= nr.EndTick {
				nr.BombPlantTick = int(v.Tick)
			}
		}
		for i := len(b.out.Kills) - 1; i >= 0 && b.out.Kills[i].Round == s.round; i-- {
			if t := int(b.out.Kills[i].Tick); t <= nr.EndTick {
				nr.FirstKillTick = t
			}
		}
	}
	for i := uint8(0); i < 2*perSide; i++ {
		nr.PlayersAtEnd = append(nr.PlayersAtEnd, i)
	}
	b.out.Header.Rounds = append(b.out.Header.Rounds, nr)

	// The demo says which clip it shows, in the chat.
	b.out.ChatCommands = append(b.out.ChatCommands, csraw.ChatCommand{
		Tick: int32(nr.FreezeEndTick), Round: int16(n), Text: fmt.Sprintf("Clip %d: %s, round %d", n, clip(c.Label, 80), c.Round),
	})

	b.clips = append(b.clips, Placed{Label: c.Label, Round: c.Round, Tick: nr.StartTick, EndTick: nr.EndTick, Winner: r.Winner})
	fmt.Fprintf(&b.id, "%s:%d:%d:%d:%d\n", h.DemoHash, c.Round, a, end, z)
	if cut {
		fmt.Fprintf(&b.id, "cut, %d still\n", freezeEnd-b.next)
	}

	b.next = z + s.shift
	b.next += (every - b.next%every) % every

	return nil
}

// SideOf is the side ("T" or "CT") of the followed player in a clip, and an error for a
// clip Add would refuse because of that player. Without Options.Follow it is "".
func (b *Builder) SideOf(c Clip) (string, error) {
	if b.opt.Follow == "" {
		return "", nil
	}
	r, _, err := findRound(&c.Match.Header, c.Round)
	if err != nil {
		return "", err
	}
	_, side, err := sides(c.Match, r, b.opt.Follow)
	return side, err
}

// begin sets up the compilation from its first clip. side is the followed player's side
// there, "" when nobody is followed.
func (b *Builder) begin(h *csraw.Header, every int32, side string) {
	b.every, b.next = every, every

	o := &b.out.Header
	o.Map, o.Tickrate, o.Sampling, o.CS2ProtocolVersion = h.Map, h.Tickrate, h.Sampling, 0
	o.CSRawVersion, o.Writer, o.MatchType = csraw.Version, Writer, MatchType

	first, second := "T", "CT"
	if side == "CT" {
		first, second = second, first
	}
	for i := 0; i < 2*perSide; i++ {
		team := first
		if i >= perSide {
			team = second
		}

		name := fmt.Sprintf("%s %d", team, i%perSide+1)
		switch {
		case side == "":
		case i == 0:
			name = FollowedName
		case i < perSide:
			name = fmt.Sprintf("Mate %d", i)
		default:
			name = fmt.Sprintf("Enemy %d", i-perSide+1)
		}

		o.Players = append(o.Players, csraw.Player{
			Slot: uint8(i), Name: name, StartingTeam: team,
			SteamID: strconv.FormatUint(accountBase+uint64(i), 10),
		})
	}
}

// Finish returns the compilation. The Builder must not be used afterwards.
func (b *Builder) Finish() (*Result, error) {
	if len(b.clips) == 0 {
		return nil, errors.New("there is no clip to compile")
	}

	m, h := b.out, &b.out.Header

	// What a column means depends on the schema: a compilation can promise no more than
	// its oldest source.
	h.CSRawSchemaVersion = fmt.Sprintf("%d.%d.%d", b.oldest[0], b.oldest[1], b.oldest[2])

	// Archives older than schema 2.6.0 have no fires. Readers work fires out when a match
	// has none at all, so a mixture would lose those of the old clips.
	fires := [3]int{2, 6, 0}
	if less(b.oldest, fires) && !less(b.newest, fires) {
		m.Infernos, m.InfernoFires = nil, nil
		b.notes = append(b.notes, "some clips come from archives without fire data: the fires of all clips are left to the reader to work out")
	}

	if h.SoundsRecorded = b.sounds; b.sounds {
		for hash, name := range b.names {
			m.SoundNames = append(m.SoundNames, csraw.SoundName{SoundHash: hash, Name: name})
		}
		sort.Slice(m.SoundNames, func(i, j int) bool { return m.SoundNames[i].SoundHash < m.SoundNames[j].SoundHash })
	} else {
		m.Sounds = nil
	}

	// The identity of a compilation is what is in it: the same clips give the same hash.
	id := "compile " + layout + "\n" + b.id.String()
	if b.opt.Follow != "" {
		id += "follow " + b.opt.Follow + "\n"
	}
	sum := sha256.Sum256([]byte(id))
	h.DemoHash = "sha256:" + hex.EncodeToString(sum[:])
	h.QuickHash = h.DemoHash

	return &Result{Match: m, Clips: b.clips, Notes: b.notes}, nil
}

// findRound returns round n and the first tick that is not its own any more.
func findRound(h *csraw.Header, n int) (*csraw.Round, int32, error) {
	for i := range h.Rounds {
		r := &h.Rounds[i]
		if r.N != n {
			continue
		}
		if r.FreezeEndTick <= 0 {
			return nil, 0, errors.New("the archive does not say when its freeze time ends")
		}

		limit := int32(r.EndTick) + int32(tailSeconds*h.Tickrate)
		if i+1 < len(h.Rounds) && h.Rounds[i+1].StartTick > r.EndTick {
			limit = min(limit, int32(h.Rounds[i+1].StartTick))
		}

		return r, limit, nil
	}

	return nil, 0, errors.New("the match has no such round")
}

// sides gives every player of the round a slot of the compilation. A side of more than
// five (a coach stands on it) keeps the five who fired or died in the most rounds.
//
// With follow, the SteamID64 of a player, that player gets slot 0, the rest of the same
// side slots 1-4 and the other side slots 5-9, and the side of that player is returned.
func sides(m *csraw.Match, r *csraw.Round, follow string) (map[uint8]uint8, string, error) {
	followed := -1
	if follow != "" {
		for i := range m.Header.Players {
			if m.Header.Players[i].SteamID == follow {
				followed = int(m.Header.Players[i].Slot)
			}
		}
		if followed < 0 {
			return nil, "", errors.New("the followed player is not in the match")
		}
	}

	active := map[uint8]map[int16]bool{}
	mark := func(slot uint8, round int16) {
		if active[slot] == nil {
			active[slot] = map[int16]bool{}
		}
		active[slot][round] = true
	}
	for i := range m.WeaponFires {
		mark(m.WeaponFires[i].ShooterSlot, m.WeaponFires[i].Round)
	}
	for i := range m.Kills {
		mark(m.Kills[i].VictimSlot, m.Kills[i].Round)
	}

	first := map[uint8]*csraw.PlayerSample{}
	for i := range m.PlayerSamples {
		s := &m.PlayerSamples[i]
		if s.Tick < int32(r.FreezeEndTick) || s.Tick > int32(r.EndTick) {
			continue
		}
		if f := first[s.PlayerSlot]; f == nil || s.Tick < f.Tick {
			first[s.PlayerSlot] = s
		}
	}

	out, side := map[uint8]uint8{}, ""
	var picked [2][]uint8
	for i, team := range []uint8{csraw.TeamT, csraw.TeamCT} {
		var on []uint8
		for slot, s := range first {
			if s.Team == team && s.Flags&csraw.FlagAlive != 0 {
				on = append(on, slot)
			}
		}
		if len(on) < perSide {
			return nil, "", fmt.Errorf("%d of its %s players are there when the round begins, a clip needs %d", len(on), [...]string{"T", "CT"}[i], perSide)
		}

		sort.Slice(on, func(x, y int) bool {
			if nx, ny := len(active[on[x]]), len(active[on[y]]); nx != ny {
				return nx > ny
			}
			return on[x] < on[y]
		})
		on = on[:perSide]
		sort.Slice(on, func(x, y int) bool { return on[x] < on[y] })
		picked[i] = on
	}

	if followed >= 0 {
		for i := range picked {
			for j, slot := range picked[i] {
				if int(slot) == followed {
					side = [...]string{"T", "CT"}[i]
					// The followed player first, the side of that player first.
					picked[i][0], picked[i][j] = picked[i][j], picked[i][0]
					sort.Slice(picked[i][1:], func(x, y int) bool { return picked[i][1+x] < picked[i][1+y] })
					picked[0], picked[i] = picked[i], picked[0]
				}
			}
		}
		if side == "" {
			return nil, "", errors.New("the followed player is not among the five of a side when the round begins")
		}
	}

	for i := range picked {
		for j, slot := range picked[i] {
			out[slot] = uint8(i*perSide + j)
		}
	}

	return out, side, nil
}

func schemaVersion(s string) (v [3]int, err error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, fmt.Errorf("its schema version %q cannot be read", s)
	}
	for i, p := range parts {
		if v[i], err = strconv.Atoi(p); err != nil {
			return v, fmt.Errorf("its schema version %q cannot be read", s)
		}
	}
	return v, nil
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
