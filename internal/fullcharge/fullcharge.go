// Package fullcharge finds the battery's full charges in its snapshots
// and measures each (owner, 2026-11-29): the BMS's remaining charge
// (snap61 1907 [0:2], profile §4) at 100 % is the charge it holds when
// full, and its trend over months is the pack's capacity as the BMS sees
// it. An LFP BMS balances its cells at the top of the charge, topping
// up at a low current while it holds 100 %, so the figure is taken at
// the first and the last snapshot at 100.0 % (the last is the settled
// one) and at its highest, with the charge that went in meanwhile.
package fullcharge

import "time"

// fullDeci is the BMS SoC of a full battery (0.1 %).
const fullDeci = 1000

// maxGap: snapshots at 100 % further apart than this are not one episode
// (they arrive about every 5 minutes; across a longer gap the battery
// may have left 100 % and come back unseen).
const maxGap = 30 * time.Minute

// Snapshot is what a battery snapshot says.
type Snapshot struct {
	At     time.Time
	Deci   int    // the BMS's SoC, 0.1 % (1908)
	Remain int    // the remaining charge (1907 [0:2])
	In     uint16 // the lifetime charge in (1879 [0:2]), valid when HasIn
	HasIn  bool
}

// Episode is one full charge: the run of snapshots at 100.0 %.
type Episode struct {
	Start, End time.Time // the first and the last snapshot at 100 %
	Snapshots  int
	// RemainFirst, RemainLast and RemainMax are the remaining charge at
	// the first and last snapshot, and the highest.
	RemainFirst, RemainLast, RemainMax int
	// ChargeIn is the lifetime charge-in counter's rise from the first
	// to the last snapshot (the unit of Remain); -1 = unknown.
	ChargeIn int
}

// Tracker follows the snapshots. The zero value is ready; not safe for
// concurrent use.
type Tracker struct {
	cur      *Episode
	inFirst  uint16
	inLast   uint16
	countsOK bool
}

// Observe takes the next snapshot; it returns an episode when one ends
// (the battery left 100 %, or a gap ended it).
func (t *Tracker) Observe(s Snapshot) (Episode, bool) {
	var done Episode
	var ended bool
	if t.cur != nil && (s.Deci < fullDeci || s.At.Sub(t.cur.End) > maxGap) {
		done, ended = t.finish(), true
	}
	if s.Deci >= fullDeci {
		t.add(s)
	}
	return done, ended
}

// add takes a snapshot at 100 %.
func (t *Tracker) add(s Snapshot) {
	if t.cur == nil {
		t.cur = &Episode{Start: s.At, RemainFirst: s.Remain, RemainMax: s.Remain}
		t.inFirst, t.countsOK = s.In, s.HasIn
	}
	t.cur.End, t.cur.RemainLast = s.At, s.Remain
	t.cur.RemainMax = max(t.cur.RemainMax, s.Remain)
	t.cur.Snapshots++
	t.inLast = s.In
	t.countsOK = t.countsOK && s.HasIn
}

// finish closes the current episode.
func (t *Tracker) finish() Episode {
	ep := *t.cur
	ep.ChargeIn = -1
	if t.countsOK {
		ep.ChargeIn = int(t.inLast - t.inFirst) // u16: wraps
	}
	t.cur = nil
	return ep
}
