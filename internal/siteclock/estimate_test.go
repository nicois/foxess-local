package siteclock

import (
	"math/rand/v2"
	"testing"
	"time"
)

// synth makes n readings of an inverter clock that is off by off0, read
// every period, each request answered rtt later and sampled at a random
// instant in between (simulate aims them and adds drift).
func synth(loc *time.Location, t0 time.Time, n int, period, rtt, off0 time.Duration, seed uint64) []Sample {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]Sample, 0, n)
	for i := range n {
		sent := t0.Add(time.Duration(i) * period)
		at := sent.Add(time.Duration(r.Int64N(int64(rtt) + 1)))
		out = append(out, Sample{RTC: Wall(loc, at.Add(off0).Truncate(time.Second)), Sent: sent, Answered: sent.Add(rtt)})
	}
	return out
}

// trueOff is synth's offset at t.
func trueOff(t0, t time.Time, off0, perDay time.Duration) time.Duration {
	return off0 + time.Duration(float64(perDay)*t.Sub(t0).Hours()/24)
}

// simulate reads an inverter clock (off0 at t0, drifting perDay) at
// the times NextRead picks, every ReadPeriod, each answer coming 27–67 ms
// later; it returns the estimate after each read and how many of them
// did not contain the true offset.
func simulate(t *testing.T, loc *time.Location, t0 time.Time, n int, off0, perDay time.Duration, seed uint64) ([]ClockEstimate, int) {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, 9))
	var tr Tracker
	var es []ClockEstimate
	miss := 0
	for i := range n {
		e, ok := tr.Estimate(loc)
		sent := NextRead(e, ok, t0.Add(time.Duration(i)*ReadPeriod), r.Float64())
		rtt := 27*time.Millisecond + time.Duration(r.Int64N(int64(40*time.Millisecond)+1))
		at := sent.Add(time.Duration(r.Int64N(int64(rtt) + 1)))
		tr.Add(Sample{RTC: Wall(loc, at.Add(trueOff(t0, at, off0, perDay)).Truncate(time.Second)), Sent: sent, Answered: sent.Add(rtt)})
		if e, ok = tr.Estimate(loc); !ok {
			es = append(es, ClockEstimate{Lo: -time.Hour, Hi: time.Hour})
			continue
		}
		if want := trueOff(t0, e.At, off0, perDay); e.Lo > want || e.Hi < want {
			miss++
		}
		es = append(es, e)
	}
	return es, miss
}

// TestEstimateBisection (owner, 2026-12-04): each clock read is timed so
// the inverter's second is predicted to turn over at the middle of the
// bounds, so its answer halves them: from a second wide to a fifth in
// half an hour, to about the round trip in two — whatever the drift, and
// never excluding the true offset.
func TestEstimateBisection(t *testing.T) {
	mel, _ := Zone("Australia/Melbourne")
	for _, perDay := range []time.Duration{0, 2 * time.Second, -6 * time.Second} {
		for seed := uint64(1); seed <= 20; seed++ {
			t0 := time.Date(2026, 12, 4, 2, 0, 0, int(seed*104729%1000)*1e6, time.UTC)
			off0 := 52*time.Second + time.Duration(seed*7919%1000)*time.Millisecond
			es, miss := simulate(t, mel, t0, 24, off0, perDay, seed)
			if miss != 0 {
				t.Fatalf("drift %v seed %d: %d estimates excluded the true offset", perDay, seed, miss)
			}
			if w := es[5].Hi - es[5].Lo; w > 250*time.Millisecond {
				t.Errorf("drift %v seed %d: %v wide after 6 reads", perDay, seed, w)
			}
			if w := es[23].Hi - es[23].Lo; w > 100*time.Millisecond {
				t.Errorf("drift %v seed %d: %v wide after 24 reads", perDay, seed, w)
			}
		}
	}
}

// TestNextReadUnknown: before an estimate, the read goes at the nominal
// time plus the given fraction of a second.
func TestNextReadUnknown(t *testing.T) {
	base := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	if got := NextRead(ClockEstimate{}, false, base, 0.25); !got.Equal(base.Add(250 * time.Millisecond)) {
		t.Fatalf("next %v", got)
	}
}

// TestEstimateWholeSecondPeriod: at a whole-second period every reading
// lands at the same phase and says the same thing: the bound stays
// about a second wide (why the read has its own timer, aimed by
// NextRead).
func TestEstimateWholeSecondPeriod(t *testing.T) {
	mel, _ := Zone("Australia/Melbourne")
	t0 := time.Date(2026, 12, 4, 2, 0, 0, 123e6, time.UTC)
	ss := synth(mel, t0, 24, 300*time.Second, 30*time.Millisecond, 52*time.Second+370*time.Millisecond, 1)
	e, ok := EstimateOffset(mel, ss)
	if !ok {
		t.Fatal("no estimate")
	}
	if e.Hi-e.Lo < 900*time.Millisecond {
		t.Fatalf("bound %v wide; a fixed phase cannot narrow it", e.Hi-e.Lo)
	}
}

// TestEstimateDrift: over six hours of readings the drift rate is
// pinned down (the readings span long enough to tell rates apart).
func TestEstimateDrift(t *testing.T) {
	mel, _ := Zone("Australia/Melbourne")
	t0 := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	const perDay = 2*time.Second + 300*time.Millisecond
	es, miss := simulate(t, mel, t0, 72, -3*time.Second, perDay, 7)
	e := es[len(es)-1]
	if miss != 0 || !e.DriftKnown {
		t.Fatalf("estimate %+v, %d misses", e, miss)
	}
	if d := e.DriftPerDay - perDay; d.Abs() > 500*time.Millisecond {
		t.Fatalf("drift %v/day, want %v", e.DriftPerDay, perDay)
	}
}

// TestEstimateOutlier: a reading that disagrees with the rest (a lost
// second, a stale answer) does not move the estimate.
func TestEstimateOutlier(t *testing.T) {
	mel, _ := Zone("Australia/Melbourne")
	t0 := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	const off0 = 4*time.Second + 500*time.Millisecond
	ss := synth(mel, t0, 24, 300*time.Second+618*time.Millisecond, 30*time.Millisecond, off0, 3)
	bad := ss[10]
	bad.RTC = Wall(mel, time.Date(bad.RTC[0], time.Month(bad.RTC[1]), bad.RTC[2], bad.RTC[3], bad.RTC[4], bad.RTC[5], 0, mel).Add(time.Second))
	ss[10] = bad
	e, _ := EstimateOffset(mel, ss)
	if want := trueOff(t0, e.At, off0, 0); e.Lo > want || e.Hi < want || e.Used != 23 {
		t.Fatalf("offset [%v, %v] used %d, want %v from 23", e.Lo, e.Hi, e.Used, want)
	}
}

// TestEstimateTooFew: fewer than two readings, or only slow answers, is
// no estimate.
func TestEstimateTooFew(t *testing.T) {
	mel, _ := Zone("Australia/Melbourne")
	t0 := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	if _, ok := EstimateOffset(mel, synth(mel, t0, 1, ReadPeriod, 30*time.Millisecond, 0, 1)); ok {
		t.Fatal("one reading gave an estimate")
	}
	if _, ok := EstimateOffset(mel, synth(mel, t0, 10, ReadPeriod, 5*time.Second, 0, 1)); ok {
		t.Fatal("slow answers gave an estimate")
	}
	if _, ok := EstimateOffset(nil, synth(mel, t0, 10, ReadPeriod, 30*time.Millisecond, 0, 1)); ok {
		t.Fatal("no zone gave an estimate")
	}
}

// TestTracker: readings accumulate (bounded), and a clock write drops
// the ones taken before it (they describe the old clock).
func TestTracker(t *testing.T) {
	mel, _ := Zone("Australia/Melbourne")
	t0 := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	var tr Tracker
	for _, s := range synth(mel, t0, trackerCap+10, ReadPeriod, 30*time.Millisecond, time.Second, 1) {
		tr.Add(s)
	}
	if n := len(tr.Samples()); n != trackerCap {
		t.Fatalf("%d samples kept, want %d", n, trackerCap)
	}
	last := tr.Samples()[trackerCap-1]
	tr.Written(last.Sent)
	if n := len(tr.Samples()); n != 1 {
		t.Fatalf("%d samples after a write, want 1 (the one sent at it)", n)
	}
}
