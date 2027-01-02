package main

import (
	"encoding/binary"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"foxesslocal/internal/api"
	"foxesslocal/internal/frame"
	"foxesslocal/internal/framesvc"
	"foxesslocal/internal/store"

	"github.com/nicois/prox/pkg/capture"
)

// bmsKWh is the API's BMS pair (-1: null).
func bmsKWh(e api.Energy) [2]float64 {
	out := [2]float64{-1, -1}
	for i, p := range []*float64{e.BMSChargeKWh, e.BMSDischargeKWh} {
		if p != nil {
			out[i] = *p
		}
	}
	return out
}

// TestBMSEnergy (foxess-control, 2027-01-02): the battery's own lifetime
// totals stand beside the inverter's, with their own time and source. A
// lower reading is a reset only when a snapshot at least a minute later
// confirms it: one burst can carry the same snapshot twice.
func TestBMSEnergy(t *testing.T) {
	t0 := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	var w energyWatch
	if e := w.energy(); bmsKWh(e) != [2]float64{-1, -1} || e.BMSAsOf != nil || len(e.Sources) != 0 {
		t.Fatalf("before any snapshot: %+v", e)
	}
	steps := []struct {
		name    string
		after   time.Duration
		in, out uint32
		want    [2]float64
		resets  []string
	}{
		{"first", 0, 76466, 71843, [2]float64{7646.6, 7184.3}, nil},
		{"rise", 5 * time.Minute, 76470, 71843, [2]float64{7647, 7184.3}, nil},
		{"low once", 10 * time.Minute, 5, 71844, [2]float64{7647, 7184.4}, nil},
		{"the same burst again", 10*time.Minute + 2*time.Second, 5, 71844, [2]float64{7647, 7184.4}, nil},
		{"back up", 15 * time.Minute, 76471, 71845, [2]float64{7647.1, 7184.5}, nil},
		{"low again", 20 * time.Minute, 7, 71846, [2]float64{7647.1, 7184.6}, nil},
		{"confirmed", 25 * time.Minute, 8, 71847, [2]float64{0.8, 7184.7}, []string{"bms_charge_kwh"}},
	}
	for _, s := range steps {
		at := t0.Add(s.after)
		if r := w.observeBMS(s.in, s.out, at); !slices.Equal(r, s.resets) {
			t.Fatalf("%s: resets %v, want %v", s.name, r, s.resets)
		}
		e := w.energy()
		if bmsKWh(e) != s.want || e.BMSAsOf == nil || !e.BMSAsOf.Equal(at) {
			t.Fatalf("%s: %v at %v, want %v", s.name, bmsKWh(e), e.BMSAsOf, s.want)
		}
		if e.Sources["bms_charge_kwh"] != "bms" || e.Sources["bms_discharge_kwh"] != "bms" {
			t.Fatalf("%s: sources %v", s.name, e.Sources)
		}
		if e.AsOf != nil || e.BatteryChargeKWh != nil {
			t.Fatalf("%s: the inverter's counters were never read: %+v", s.name, e)
		}
	}
}

// TestBMSEnergyBesideInverter: the two battery pairs are reported side
// by side, each with its own time.
func TestBMSEnergyBesideInverter(t *testing.T) {
	t0 := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	var w energyWatch
	w.observeBMS(76466, 71843, t0)
	w.observe(frame.KHEnergy{Charge: 73542}, t0.Add(time.Minute))
	e := w.energy()
	if *e.BatteryChargeKWh != 7354.2 || bmsKWh(e) != [2]float64{7646.6, 7184.3} {
		t.Fatalf("both pairs: %+v", e)
	}
	if !e.BMSAsOf.Equal(t0) || !e.AsOf.Equal(t0.Add(time.Minute)) {
		t.Fatalf("times: bms %v, inverter %v", e.BMSAsOf, e.AsOf)
	}
}

// snapWithEnergy is a snap61 carrying only the energy totals (187a).
func snapWithEnergy(in, out uint32) []byte {
	p := make([]byte, 626)
	p[40], p[41] = 0x18, 0x7a
	binary.LittleEndian.PutUint32(p[42:], in)
	binary.LittleEndian.PutUint32(p[46:], out)
	return p
}

// TestBMSEnergyAcrossRestart: after a start the pair is null until the
// first snapshot; the last stored one is only the baseline, so a reset
// while the app was down is still announced. Live snapshots carry the
// pair without waiting for the inverter's own counters.
func TestBMSEnergyAcrossRestart(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	t0 := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	p := snapWithEnergy(76466, 71843)
	st.RecordFrame(store.FrameRecord{
		ConnID: "c", Seq: 1, Dir: capture.DirC2S, TS: t0, Class: frame.KindSnap61,
		Plen: len(p), Payload: p, Decision: store.DecisionForwarded,
	})
	st.Flush()

	h := &handle{bus: api.NewBus(), st: st}
	h.seedEnergy()
	if e := h.energy.energy(); bmsKWh(e) != [2]float64{-1, -1} || e.BMSAsOf != nil || h.snapshotEnergy() != nil {
		t.Fatalf("the baseline leaked: %+v", e)
	}
	sub := h.bus.Subscribe()
	defer sub.Close()
	snap := func(at time.Time, in, out uint32) {
		h.svcObs(framesvc.Event{Kind: framesvc.EventBMSEnergy, TS: at, BMSEnergyIn: in, BMSEnergyOut: out})
	}
	snap(t0.Add(time.Hour), 10, 71850)
	if e := h.snapshotEnergy(); e == nil || bmsKWh(*e) != [2]float64{7646.6, 7185} {
		t.Fatalf("after the first snapshot: %+v", e)
	}
	select {
	case ev := <-sub.Events():
		t.Fatalf("one low reading announced: %+v", ev)
	default:
	}
	snap(t0.Add(time.Hour+5*time.Minute), 11, 71851)
	select {
	case ev := <-sub.Events():
		if se, ok := ev.Data.(api.SystemEvent); !ok || se.Type != api.SystemCounterReset || se.Detail != "bms_charge_kwh" {
			t.Fatalf("event %+v", ev)
		}
	default:
		t.Fatal("the reset was not announced")
	}
	if e := h.snapshotEnergy(); bmsKWh(*e) != [2]float64{1.1, 7185.1} {
		t.Fatalf("after the reset: %+v", e)
	}
}
