package main

import (
	"path/filepath"
	"testing"
	"time"

	"foxesslocal/internal/api"
	"foxesslocal/internal/config"
	"foxesslocal/internal/framesvc"
	"foxesslocal/internal/store"
)

// TestFullChargeRecorded (owner, 2026-11-29): the battery snapshots'
// full charges are stored as they end — the remaining charge at the
// first and last snapshot at 100 % and the charge that went in.
func TestFullChargeRecorded(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	set, _, err := buildSettings(st, &config.Config{Battery: config.Battery{CapacityWh: 41930}}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	h := &handle{bus: api.NewBus(), set: set, st: st}
	t0 := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)
	type snap struct {
		deci, remain int
		in           uint16
	}
	for i, s := range []snap{{995, 980, 100}, {1000, 985, 105}, {1000, 990, 112}, {997, 987, 112}} {
		h.svcObs(framesvc.Event{
			Kind: framesvc.EventBMSSoc, TS: t0.Add(time.Duration(i) * 5 * time.Minute),
			BMSSocDeciPct: s.deci, BMSRemain: s.remain, BMSChargeIn: s.in, BMSHasIn: true,
		})
	}
	h.full.saves.Wait()
	got, err := st.FullCharges()
	if err != nil || len(got) != 1 {
		t.Fatalf("full charges %+v %v", got, err)
	}
	if ep := got[0]; ep.RemainFirst != 985 || ep.RemainLast != 990 || ep.ChargeIn != 7 || !ep.Start.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("episode %+v", ep)
	}
}
