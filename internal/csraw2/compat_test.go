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
