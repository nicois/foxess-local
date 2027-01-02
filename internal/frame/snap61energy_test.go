package frame

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// TestSnap61Energy (foxess-control, 2027-01-02; profile §4 187a): the
// BMS's lifetime energy in and out are u32 LE in 0.1 kWh — at 16 bits
// they would wrap at 6553.6 kWh. A snapshot without the tag, or with an
// all-zero one, has none.
func TestSnap61Energy(t *testing.T) {
	with := func(in, out uint32) []byte {
		p := snap61With(66, 669)
		e := snap61TLVBase + 8*snap61TLVStride
		binary.BigEndian.PutUint16(p[e:], 0x187a)
		binary.LittleEndian.PutUint32(p[e+2:], in)
		binary.LittleEndian.PutUint32(p[e+6:], out)
		return p
	}
	cases := []struct {
		name    string
		p       []byte
		in, out uint32
		ok      bool
	}{
		{"past 16 bits", with(76466, 71843), 76466, 71843, true},
		{"one way only", with(12, 0), 12, 0, true},
		{"all zero", with(0, 0), 0, 0, false},
		{"no tag", snap61With(66, 669), 0, 0, false},
	}
	for _, c := range cases {
		s, err := ParseSnap61(c.p)
		if err != nil {
			t.Fatal(err)
		}
		if s.HasEnergy != c.ok || s.EnergyIn != c.in || s.EnergyOut != c.out {
			t.Errorf("%s: %v in %d out %d", c.name, s.HasEnergy, s.EnergyIn, s.EnergyOut)
		}
	}
}

// TestSnap61SliceEnergy: the committed capture slice's snapshot reads
// 6295.2 kWh in and 5899.4 kWh out.
func TestSnap61SliceEnergy(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "slice", "c2s.bin"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range mustSplit(t, data) {
		if k, _ := Decode(f); k != KindSnap61 {
			continue
		}
		n++
		s, err := ParseSnap61(f.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if !s.HasEnergy || s.EnergyIn != 62952 || s.EnergyOut != 58994 {
			t.Errorf("energy: %v in %d out %d", s.HasEnergy, s.EnergyIn, s.EnergyOut)
		}
	}
	if n == 0 {
		t.Fatal("no snap61 in the slice")
	}
}
