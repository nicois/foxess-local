package fullcharge

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)

// snap is a test snapshot: the BMS SoC (0.1 %), the remaining charge and
// the lifetime charge in.
type snap struct {
	deci, remain int
	in           uint16
}

// feed runs snapshots 5 minutes apart from t0; it returns the episodes
// finished.
func feed(tr *Tracker, from time.Time, snaps []snap) []Episode {
	var out []Episode
	for i, s := range snaps {
		if ep, ok := tr.Observe(Snapshot{At: from.Add(time.Duration(i) * 5 * time.Minute), Deci: s.deci, Remain: s.remain, In: s.in, HasIn: true}); ok {
			out = append(out, ep)
		}
	}
	return out
}

// TestEpisode (owner, 2026-11-29): a full charge is the run of snapshots
// at 100.0 %, recorded when the battery leaves it — the remaining charge
// (1907) at its first, last (settled: the BMS balances at the top) and
// highest, how long it lasted, and the charge that went in meanwhile.
func TestEpisode(t *testing.T) {
	var tr Tracker
	eps := feed(&tr, t0, []snap{
		{990, 975, 28000},
		{1000, 985, 28010}, // first at 100 %
		{1000, 992, 28016},
		{1000, 990, 28019}, // last at 100 %
		{998, 988, 28019},
		{990, 980, 28019},
	})
	if len(eps) != 1 {
		t.Fatalf("episodes %+v", eps)
	}
	want := Episode{
		Start: t0.Add(5 * time.Minute), End: t0.Add(15 * time.Minute), Snapshots: 3,
		RemainFirst: 985, RemainLast: 990, RemainMax: 992, ChargeIn: 9,
	}
	if eps[0] != want {
		t.Fatalf("episode\n got %+v\nwant %+v", eps[0], want)
	}
}

// TestNoFull: a charge that stops short of 100.0 % is none.
func TestNoFull(t *testing.T) {
	var tr Tracker
	if eps := feed(&tr, t0, []snap{{980, 960, 1}, {999, 984, 3}, {990, 975, 3}}); len(eps) != 0 {
		t.Fatalf("episodes %+v", eps)
	}
}

// TestCounterWraps: the lifetime counter is 16 bits.
func TestCounterWraps(t *testing.T) {
	var tr Tracker
	eps := feed(&tr, t0, []snap{{1000, 985, 65530}, {1000, 990, 4}, {995, 985, 4}})
	if len(eps) != 1 || eps[0].ChargeIn != 10 {
		t.Fatalf("episodes %+v", eps)
	}
}

// TestNoCounters: without the counters the charge in is unknown (-1).
func TestNoCounters(t *testing.T) {
	var tr Tracker
	tr.Observe(Snapshot{At: t0, Deci: 1000, Remain: 990})
	ep, ok := tr.Observe(Snapshot{At: t0.Add(5 * time.Minute), Deci: 995, Remain: 985})
	if !ok || ep.ChargeIn != -1 || ep.Snapshots != 1 {
		t.Fatalf("episode %+v %v", ep, ok)
	}
}

// TestGapSplits: snapshots more than maxGap apart are not one episode
// (the battery may have left 100 % and come back unseen): the first
// ends at its last snapshot, the next starts afresh.
func TestGapSplits(t *testing.T) {
	var tr Tracker
	feed(&tr, t0, []snap{{1000, 985, 10}, {1000, 990, 12}})
	ep, ok := tr.Observe(Snapshot{At: t0.Add(5*time.Minute + maxGap + time.Minute), Deci: 1000, Remain: 991, In: 40, HasIn: true})
	if !ok || ep.Snapshots != 2 || !ep.End.Equal(t0.Add(5*time.Minute)) || ep.ChargeIn != 2 {
		t.Fatalf("split %+v %v", ep, ok)
	}
	ep, ok = tr.Observe(Snapshot{At: t0.Add(time.Hour), Deci: 990, Remain: 980, In: 40, HasIn: true})
	if !ok || ep.Snapshots != 1 || ep.RemainFirst != 991 {
		t.Fatalf("after the split %+v %v", ep, ok)
	}
}
