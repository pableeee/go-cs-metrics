package parserv2

import (
	"bufio"
	_ "embed"
	"encoding/binary"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	demoinfocs "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/constants"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/msg"
	"github.com/pableeee/csraw"
)

// sounds.go fills the sounds stream (schema 2.9.0) from the two kinds of
// message a recording carries for a sound:
//
//   - the sound event started by the server: the hash of the sound's name, the
//     entity it comes from, and a list of packed parameters, one of which is
//     the place;
//   - the weapon sound: the name in text, the entity and the place. Reload
//     stages, the pin of a grenade and inspections come this way.
//
// Shots are not taken from either: weapon_fires has them. A sound event
// without a place is left out (voice lines and interface sounds come that
// way), and so are ambience and music, which do have a place.

// Option changes what ParseDemoV2 records.
type Option func(*state)

// WithoutSounds leaves the sounds stream empty and the header without
// sounds_recorded.
func WithoutSounds() Option { return func(s *state) { s.noSounds = true } }

// soundSeed is the seed of the hash the game gives a sound event name.
const soundSeed = 0x53524332

// soundParamPosition is the packed parameter that holds the place of a sound
// event: three float32.
const soundParamPosition = 0x5a7cce4d

// soundHash returns the hash a recording carries for a sound name:
// MurmurHash2 of the lowercase name.
func soundHash(name string) uint32 {
	return murmur2([]byte(strings.ToLower(name)), soundSeed)
}

func murmur2(data []byte, seed uint32) uint32 {
	const m = 0x5bd1e995

	h := seed ^ uint32(len(data))

	for len(data) >= 4 {
		k := binary.LittleEndian.Uint32(data)
		k *= m
		k ^= k >> 24
		k *= m
		h *= m
		h ^= k
		data = data[4:]
	}

	switch len(data) {
	case 3:
		h ^= uint32(data[2]) << 16
		fallthrough
	case 2:
		h ^= uint32(data[1]) << 8
		fallthrough
	case 1:
		h ^= uint32(data[0])
		h *= m
	}

	h ^= h >> 13
	h *= m
	h ^= h >> 15

	return h
}

// soundPosition finds the place in the packed parameters of a sound event.
// The parameters are a sequence of: hash of the parameter's name (uint32),
// type (uint8), length (uint16), and that many bytes.
func soundPosition(packed []byte) (x, y, z float32, ok bool) {
	for len(packed) >= 7 {
		name := binary.LittleEndian.Uint32(packed)
		n := int(binary.LittleEndian.Uint16(packed[5:]))
		packed = packed[7:]

		if n > len(packed) {
			return 0, 0, 0, false
		}

		if name == soundParamPosition && n == 12 {
			x = math.Float32frombits(binary.LittleEndian.Uint32(packed))
			y = math.Float32frombits(binary.LittleEndian.Uint32(packed[4:]))
			z = math.Float32frombits(binary.LittleEndian.Uint32(packed[8:]))

			if isFinite(x) && isFinite(y) && isFinite(z) {
				return x, y, z, true
			}

			return 0, 0, 0, false
		}

		packed = packed[n:]
	}

	return 0, 0, 0, false
}

func isFinite(f float32) bool {
	return !math.IsNaN(float64(f)) && !math.IsInf(float64(f), 0)
}

// The names of the sound events that are stored, and the hashes of those that
// are left out although they have a place (ambience and music). Both lists
// were taken once from the sound definitions of the game; the converter does
// not read the game's files. A hash in neither list is stored without a name:
// a sound a later game build added.
var (
	//go:embed sound_names.txt
	soundNamesText string
	//go:embed sound_left_out.txt
	soundLeftOutText string

	soundTablesOnce sync.Once
	soundNameByHash map[uint32]string
	soundLeftOut    map[uint32]bool
)

func soundTables() (map[uint32]string, map[uint32]bool) {
	soundTablesOnce.Do(func() {
		soundNameByHash = map[uint32]string{}
		sc := bufio.NewScanner(strings.NewReader(soundNamesText))
		for sc.Scan() {
			if n := strings.TrimSpace(sc.Text()); n != "" {
				soundNameByHash[soundHash(n)] = n
			}
		}

		soundLeftOut = map[uint32]bool{}
		sc = bufio.NewScanner(strings.NewReader(soundLeftOutText))
		for sc.Scan() {
			if h, err := strconv.ParseUint(strings.TrimSpace(sc.Text()), 16, 32); err == nil {
				soundLeftOut[uint32(h)] = true
			}
		}
	})

	return soundNameByHash, soundLeftOut
}

// addSound stores one sound. name is "" when the recording gave only the hash.
func (s *state) addSound(tick int, hash uint32, name string, slot int8, x, y, z float32, source uint8) {
	names, leftOut := soundTables()
	if leftOut[hash] {
		return
	}

	if s.soundNames == nil {
		s.soundNames = map[uint32]string{}
	}

	if _, seen := s.soundNames[hash]; !seen {
		if name == "" {
			name = names[hash]
		}
		s.soundNames[hash] = name
	}

	s.match.Sounds = append(s.match.Sounds, csraw.Sound{
		Tick:       int32(tick),
		Round:      int16(s.roundNumber),
		SoundHash:  hash,
		PlayerSlot: slot,
		PosX:       quantPos(float64(x)),
		PosY:       quantPos(float64(y)),
		PosZ:       quantPos(float64(z)),
		Source:     source,
	})
}

// A sound the recording does not tie to a player is taken as made by the
// player it is emitted inside of (see soundSlot): within soundNearPlayer
// units of the player's position on the ground plane and no higher than
// soundPlayerHeight above the feet. The game emits a player's own sounds at
// the middle of the body.
const (
	soundNearPlayer   = 16.0
	soundPlayerHeight = 72.0
)

// leftTheHand reports whether an entity of this class is on its own although
// it names a player as its owner: a thrown grenade and the fire it starts name
// who threw it. What they sound like (a bounce, an explosion, the shots of a
// decoy) is not a sound of that player, who is somewhere else.
func leftTheHand(class string) bool {
	return strings.HasSuffix(class, "Projectile") || class == "CInferno"
}

// soundSlot is the player a sound comes from: the player whose pawn the
// entity is, or who holds it. Entity 0 is the world and -1 is no entity: a
// sound of the map, of an object or of a weapon lying on the ground. A grenade
// in flight and a fire have no player either (leftTheHand).
//
// A sound can name an entity the recording has not described yet, or that
// has no holder yet: the weapon or the armor a player is buying or picking
// up. Such a sound is emitted where the player stands, so it goes to the
// living player it is inside of, if there is one.
//
// It never gives a new slot to anybody.
func (s *state) soundSlot(p demoinfocs.Parser, entity int, x, y, z float32) int8 {
	if entity <= 0 {
		return csraw.SoundNoPlayer
	}

	gs := p.GameState()
	players := gs.Participants().All()

	for _, pl := range players {
		if pl == nil || pl.SteamID64 == 0 {
			continue
		}

		if pawn := pl.PlayerPawnEntity(); pawn != nil && pawn.ID() == entity {
			return s.soundPlayer(pl)
		}
	}

	if ent := gs.Entities()[entity]; ent != nil {
		if leftTheHand(ent.ServerClass().Name()) {
			return csraw.SoundNoPlayer
		}

		if owner, ok := ent.PropertyValue("m_hOwnerEntity"); ok {
			if h := owner.Handle(); h != constants.InvalidEntityHandleSource2 {
				if pl := gs.Participants().FindByPawnHandle(h); pl != nil {
					return s.soundPlayer(pl)
				}
			}
		}
	}

	var (
		near *common.Player
		best = soundNearPlayer * soundNearPlayer
	)

	for _, pl := range players {
		if pl == nil || pl.SteamID64 == 0 || !pl.IsAlive() {
			continue
		}

		pos := pl.Position()
		dx, dy, dz := float64(x)-pos.X, float64(y)-pos.Y, float64(z)-pos.Z

		if dz < 0 || dz > soundPlayerHeight {
			continue
		}

		if d := dx*dx + dy*dy; d <= best {
			near, best = pl, d
		}
	}

	return s.soundPlayer(near)
}

func (s *state) soundPlayer(pl *common.Player) int8 {
	if pl == nil {
		return csraw.SoundNoPlayer
	}

	if slot, ok := s.slotByID[pl.SteamID64]; ok {
		return int8(slot) //nolint:gosec // slots are 0..9
	}

	return csraw.SoundNoPlayer
}

func (s *state) registerSoundHandlers(p demoinfocs.Parser) {
	p.RegisterNetMessageHandler(func(m *msg.CMsgSosStartSoundEvent) {
		s.soundSeen = true

		if s.roundNumber == 0 {
			return
		}

		x, y, z, ok := soundPosition(m.GetPackedParams())
		if !ok {
			return
		}

		s.addSound(p.GameState().IngameTick(), m.GetSoundeventHash(), "",
			s.soundSlot(p, int(m.GetSourceEntityIndex()), x, y, z), x, y, z, csraw.SoundSourceEvent)
	})

	p.RegisterNetMessageHandler(func(m *msg.CCSUsrMsg_WeaponSound) {
		s.soundSeen = true

		if s.roundNumber == 0 || m.GetSound() == "" {
			return
		}

		x, y, z := m.GetOriginX(), m.GetOriginY(), m.GetOriginZ()
		if !isFinite(x) || !isFinite(y) || !isFinite(z) {
			return
		}

		s.addSound(p.GameState().IngameTick(), soundHash(m.GetSound()), m.GetSound(),
			s.soundSlot(p, int(m.GetEntidx()), x, y, z), x, y, z, csraw.SoundSourceWeapon)
	})
}

// finishSounds writes the name table of the sounds that were stored. A
// recording without a single sound message had them taken out (a cut demo, for
// one): its header does not say that sounds were recorded.
func (s *state) finishSounds() {
	if s.noSounds || !s.soundSeen {
		return
	}

	s.match.Header.SoundsRecorded = true

	for h, n := range s.soundNames {
		if n != "" {
			s.match.SoundNames = append(s.match.SoundNames, csraw.SoundName{SoundHash: h, Name: n})
		}
	}

	sort.Slice(s.match.SoundNames, func(i, j int) bool {
		return s.match.SoundNames[i].Name < s.match.SoundNames[j].Name
	})
}
