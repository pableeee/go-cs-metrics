package parserv2

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/pableeee/csraw"
)

func TestSoundHash(t *testing.T) {
	// Values of an independent implementation of the game's hash.
	for name, want := range map[string]uint32{
		"abc":                 166814519,
		"abcde":               3957336949,
		"Weapon_AK47.Clipout": 803478410,
		"weapon_ak47.clipout": 803478410, // the name is hashed in lowercase
		"T_Concrete.StepLeft": 4163677892,
	} {
		if got := soundHash(name); got != want {
			t.Errorf("soundHash(%q) = %d, want %d", name, got, want)
		}
	}
}

// packedParam builds one packed parameter of a sound event.
func packedParam(name uint32, kind uint8, data []byte) []byte {
	b := binary.LittleEndian.AppendUint32(nil, name)
	b = append(b, kind)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(data)))

	return append(b, data...)
}

func vec(x, y, z float32) []byte {
	b := binary.LittleEndian.AppendUint32(nil, math.Float32bits(x))
	b = binary.LittleEndian.AppendUint32(b, math.Float32bits(y))

	return binary.LittleEndian.AppendUint32(b, math.Float32bits(z))
}

func TestSoundPosition(t *testing.T) {
	other := packedParam(0x11223344, 2, []byte{1, 2, 3, 4})
	pos := packedParam(soundParamPosition, 10, vec(-120.5, 2048.25, 64))

	for name, packed := range map[string][]byte{
		"alone":  pos,
		"second": append(append([]byte{}, other...), pos...),
		"first":  append(append([]byte{}, pos...), other...),
	} {
		x, y, z, ok := soundPosition(packed)
		if !ok || x != -120.5 || y != 2048.25 || z != 64 {
			t.Errorf("%s: got %v %v %v %v", name, x, y, z, ok)
		}
	}

	for name, packed := range map[string][]byte{
		"empty":       nil,
		"no position": other,
		"cut short":   pos[:12],
		"bad length":  packedParam(soundParamPosition, 10, []byte{1, 2, 3, 4}),
		"not finite":  packedParam(soundParamPosition, 10, vec(float32(math.NaN()), 0, 0)),
		"length past": {0x4d, 0xce, 0x7c, 0x5a, 10, 0xff, 0xff, 1, 2},
	} {
		if _, _, _, ok := soundPosition(packed); ok {
			t.Errorf("%s: a position was found", name)
		}
	}
}

func TestSoundTables(t *testing.T) {
	names, leftOut := soundTables()

	if len(names) < 1000 || len(leftOut) < 1000 {
		t.Fatalf("tables look empty: %d names, %d left out", len(names), len(leftOut))
	}

	if got := names[soundHash("T_Concrete.StepLeft")]; got != "T_Concrete.StepLeft" {
		t.Errorf("a step has the name %q", got)
	}

	for h := range leftOut {
		if n, ok := names[h]; ok {
			t.Fatalf("%q is both stored and left out", n)
		}
	}
}

func TestAddSound(t *testing.T) {
	_, leftOut := soundTables()

	var ambience uint32
	for h := range leftOut {
		ambience = h
		break
	}

	const unknown = 0x00000001 // no sound of the game has this hash

	s := newState()
	s.roundNumber = 3
	s.soundSeen = true

	step := soundHash("T_Concrete.StepLeft")
	s.addSound(100, step, "", 2, 10.4, -20.6, 64, csraw.SoundSourceEvent)
	s.addSound(101, ambience, "", csraw.SoundNoPlayer, 0, 0, 0, csraw.SoundSourceEvent)
	s.addSound(102, unknown, "", csraw.SoundNoPlayer, 1, 2, 3, csraw.SoundSourceEvent)
	s.addSound(103, soundHash("Invented.Reload"), "Invented.Reload", 4, 5, 6, 7, csraw.SoundSourceWeapon)
	s.addSound(104, step, "", 2, 11, -21, 64, csraw.SoundSourceEvent)
	s.finishSounds()

	want := []csraw.Sound{
		{Tick: 100, Round: 3, SoundHash: step, PlayerSlot: 2, PosX: 10, PosY: -21, PosZ: 64},
		{Tick: 102, Round: 3, SoundHash: unknown, PlayerSlot: csraw.SoundNoPlayer, PosX: 1, PosY: 2, PosZ: 3},
		{Tick: 103, Round: 3, SoundHash: soundHash("Invented.Reload"), PlayerSlot: 4, PosX: 5, PosY: 6, PosZ: 7, Source: csraw.SoundSourceWeapon},
		{Tick: 104, Round: 3, SoundHash: step, PlayerSlot: 2, PosX: 11, PosY: -21, PosZ: 64},
	}

	if len(s.match.Sounds) != len(want) {
		t.Fatalf("%d sounds, want %d: %+v", len(s.match.Sounds), len(want), s.match.Sounds)
	}

	for i := range want {
		if s.match.Sounds[i] != want[i] {
			t.Errorf("sound %d: %+v, want %+v", i, s.match.Sounds[i], want[i])
		}
	}

	// Names: the known one from the table, the one the recording spelled
	// out, and none for the unknown hash. Sorted by name.
	names := s.match.SoundNames
	if len(names) != 2 || names[0].Name != "Invented.Reload" || names[1].Name != "T_Concrete.StepLeft" ||
		names[1].SoundHash != step {
		t.Errorf("names: %+v", names)
	}

	if !s.match.Header.SoundsRecorded {
		t.Error("the header does not say that sounds were recorded")
	}
}

// A recording that carries no sound message does not say that it was silent.
func TestNoSoundMessages(t *testing.T) {
	s := newState()
	s.finishSounds()

	if s.match.Header.SoundsRecorded {
		t.Error("the header says that sounds were recorded")
	}
}

func TestLeftTheHand(t *testing.T) {
	for class, want := range map[string]bool{
		"CSmokeGrenadeProjectile": true,
		"CDecoyProjectile":        true,
		"CInferno":                true,
		"CSmokeGrenade":           false, // in the hand
		"CAK47":                   false,
	} {
		if got := leftTheHand(class); got != want {
			t.Errorf("leftTheHand(%q) = %v, want %v", class, got, want)
		}
	}
}

func TestWithoutSounds(t *testing.T) {
	s := newState()
	s.soundSeen = true
	WithoutSounds()(s)
	s.finishSounds()

	if s.match.Header.SoundsRecorded || s.match.Sounds != nil || s.match.SoundNames != nil {
		t.Errorf("sounds were recorded: %+v", s.match.Header.SoundsRecorded)
	}
}
