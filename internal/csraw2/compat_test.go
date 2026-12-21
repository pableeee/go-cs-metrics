package csraw2

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"testing"

	"github.com/parquet-go/parquet-go"
)

// killV24 is the kills.parquet row layout of schema 2.4.0, before the
// place-id columns were added.
type killV24 struct {
	Tick       int32 `parquet:"tick"`
	Round      int16 `parquet:"round"`
	KillerSlot int8  `parquet:"killer_slot"`
	VictimSlot uint8 `parquet:"victim_slot"`
	WeaponID   uint8 `parquet:"weapon_id"`
	IsHeadshot bool  `parquet:"is_headshot"`
}

// TestReadPre25Archive checks that an archive written before schema 2.5.0
// (no place-id columns, no place_table, no inventory stream) still decodes
// with the current reader, with the new fields reading as zero / nil.
func TestReadPre25Archive(t *testing.T) {
	h := minimalHeader()
	h.CSRawSchemaVersion = "2.4.0"
	h.PlaceTable = nil
	hb, err := json.Marshal(&h)
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := writeFile(tw, HeaderName, hb); err != nil {
		t.Fatal(err)
	}
	if err := writeStream(tw, StreamKills, []killV24{
		{Tick: 350, Round: 1, KillerSlot: 0, VictimSlot: 1, WeaponID: 7, IsHeadshot: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	m, err := Read(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("read pre-2.5.0 archive: %v", err)
	}
	if len(m.Kills) != 1 {
		t.Fatalf("kills: want 1, got %d", len(m.Kills))
	}
	k := m.Kills[0]
	if k.Tick != 350 || k.WeaponID != 7 || !k.IsHeadshot {
		t.Errorf("legacy columns not decoded: %+v", k)
	}
	if k.KillerPlaceID != PlaceUnknown || k.VictimPlaceID != PlaceUnknown {
		t.Errorf("place ids on old archive: want 0, got %d/%d", k.KillerPlaceID, k.VictimPlaceID)
	}
	if m.Inventory != nil {
		t.Errorf("inventory on old archive: want nil, got %d rows", len(m.Inventory))
	}
	if len(m.Header.PlaceTable) != 0 {
		t.Errorf("place_table on old archive: want empty, got %v", m.Header.PlaceTable)
	}
}

// TestOldReaderIgnoresNewColumns checks the other direction: a reader
// built against the 2.4.0 row layout decodes a 2.5.0 kills stream.
func TestOldReaderIgnoresNewColumns(t *testing.T) {
	src := newSyntheticMatch()
	var pbuf bytes.Buffer
	pw := parquet.NewGenericWriter[Kill](&pbuf)
	if _, err := pw.Write(src.Kills); err != nil {
		t.Fatal(err)
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := readStream[killV24](map[string][]byte{StreamKills: pbuf.Bytes()}, StreamKills)
	if err != nil {
		t.Fatalf("legacy read of 2.5.0 kills: %v", err)
	}
	if len(got) != 1 || got[0].Tick != src.Kills[0].Tick || got[0].WeaponID != src.Kills[0].WeaponID {
		t.Errorf("legacy read mismatch: %+v", got)
	}
}

// damageV25 is the tail of the damages.parquet layout of schema 2.5.0,
// before the projectile link columns were added.
type damageV25 struct {
	Tick          int32  `parquet:"tick"`
	Round         int16  `parquet:"round"`
	AttackerSlot  int8   `parquet:"attacker_slot"`
	HealthDamage  uint16 `parquet:"health_damage"`
	IsUtility     bool   `parquet:"is_utility"`
	VictimPlaceID uint8  `parquet:"victim_place_id"`
}

// TestReadPre26Archive checks that a 2.5.0 archive (no projectile link on
// damages, no inferno streams) decodes with the new fields zero / nil.
func TestReadPre26Archive(t *testing.T) {
	h := minimalHeader()
	h.CSRawSchemaVersion = "2.5.0"
	hb, err := json.Marshal(&h)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := writeFile(tw, HeaderName, hb); err != nil {
		t.Fatal(err)
	}
	if err := writeStream(tw, StreamDamages, []damageV25{
		{Tick: 520, Round: 1, AttackerSlot: 0, HealthDamage: 8, IsUtility: true, VictimPlaceID: 2},
	}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	m, err := Read(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("read 2.5.0 archive: %v", err)
	}
	if len(m.Damages) != 1 {
		t.Fatalf("damages: want 1, got %d", len(m.Damages))
	}
	d := m.Damages[0]
	if d.Tick != 520 || d.HealthDamage != 8 || !d.IsUtility || d.VictimPlaceID != 2 {
		t.Errorf("2.5.0 columns not decoded: %+v", d)
	}
	if d.ProjectileID != 0 || d.ProjectileLink != ProjectileLinkNone {
		t.Errorf("projectile link on old archive: want 0/0, got %d/%d", d.ProjectileID, d.ProjectileLink)
	}
	if m.Infernos != nil || m.InfernoFires != nil {
		t.Errorf("infernos on old archive: want nil, got %d/%d rows", len(m.Infernos), len(m.InfernoFires))
	}
}

// TestV25ReaderIgnoresProjectileLink: a reader built against the 2.5.0
// layout decodes a 2.6.0 damages stream.
func TestV25ReaderIgnoresProjectileLink(t *testing.T) {
	src := newSyntheticMatch()
	var pbuf bytes.Buffer
	pw := parquet.NewGenericWriter[Damage](&pbuf)
	if _, err := pw.Write(src.Damages); err != nil {
		t.Fatal(err)
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := readStream[damageV25](map[string][]byte{StreamDamages: pbuf.Bytes()}, StreamDamages)
	if err != nil {
		t.Fatalf("legacy read of 2.6.0 damages: %v", err)
	}
	if len(got) != len(src.Damages) || got[1].HealthDamage != src.Damages[1].HealthDamage || !got[1].IsUtility {
		t.Errorf("legacy read mismatch: %+v", got)
	}
}
