package socest

import (
	"math"
	"testing"
	"time"
)

// The three ways to treat the battery's own SoC (owner, 2026-11-29):
// installations differ in what they want to see. On 2026-11-28 the
// KH10's BMS corrected its SoC by −13 % when a force charge stopped and
// by +12 % when a force discharge stopped; the energy count put the
// first wrong and the second right.

// TestModeDefault: the zero Estimator follows the battery (the
// behaviour before the modes).
func TestModeDefault(t *testing.T) {
	var e Estimator
	if e.Mode() != Follow {
		t.Fatalf("default mode %q", e.Mode())
	}
	for _, s := range []string{"follow", "ease", "full"} {
		if m, ok := ParseMode(s); !ok || string(m) != s {
			t.Fatalf("ParseMode(%q) = %q %v", s, m, ok)
		}
	}
	if _, ok := ParseMode("cloud"); ok {
		t.Fatal("ParseMode accepted an unknown mode")
	}
}

// runSnap is run with a snapshot of deci (0.1 %) every 5 minutes, as
// the BMS sends them.
func runSnap(e *Estimator, from time.Time, d time.Duration, raw, battW, deci int) float64 {
	var v float64
	for at := time.Duration(0); at <= d; at += 5 * time.Second {
		if at > 0 && at%(5*time.Minute) == 0 {
			e.Anchor(from.Add(at), deci)
		}
		v = e.Observe(from.Add(at), raw, battW, capWh)
	}
	return v
}

// stepAt anchors e at 60.0 % with a reported 60, then has the battery
// correct itself to 72.0 % a minute later, idle throughout; it returns
// the estimate just after the correction and after easeTau more.
func stepAt(e *Estimator) (after, later float64) {
	e.Anchor(t0, 600)
	run(e, t0, time.Minute, 60, 0)
	e.Anchor(t0.Add(time.Minute+time.Second), 720)
	after = e.Observe(t0.Add(time.Minute+5*time.Second), 60, 0, capWh)
	later = runSnap(e, t0.Add(time.Minute+5*time.Second), easeTau, 60, 0, 720)
	return after, later
}

// TestFollowSteps: follow takes each snapshot's figure at once.
func TestFollowSteps(t *testing.T) {
	var e Estimator
	after, _ := stepAt(&e)
	near(t, "follow, just after the correction", after, 72)
}

// TestEaseGlides: ease moves toward a new snapshot's figure — not a step
// — and is most of the way there after easeTau (1 − 1/e).
func TestEaseGlides(t *testing.T) {
	var e Estimator
	e.SetMode(Ease)
	after, later := stepAt(&e)
	if after > 60.2 {
		t.Fatalf("ease stepped: %.3f just after the correction", after)
	}
	want := 72 - 12*math.Exp(-1)
	if math.Abs(later-want) > 0.1 {
		t.Fatalf("ease after easeTau = %.3f, want ≈ %.3f", later, want)
	}
	// and it gets there
	near(t, "ease, settled", runSnap(&e, t0.Add(time.Minute+easeTau+10*time.Second), 7*easeTau, 60, 0, 720), 72)
}

// TestEaseIntegrates: while it eases, the battery power still moves the
// estimate.
func TestEaseIntegrates(t *testing.T) {
	var a, b Estimator
	a.SetMode(Ease)
	b.SetMode(Ease)
	for _, e := range []*Estimator{&a, &b} {
		e.Anchor(t0, 600)
		e.Observe(t0, 60, 0, capWh)
		e.Anchor(t0.Add(time.Second), 650)
	}
	idle := run(&a, t0.Add(5*time.Second), 10*time.Minute, 60, 0)
	busy := run(&b, t0.Add(5*time.Second), 10*time.Minute, 60, -4193)
	// 10 min at 4193 W, plus the 5 s ramp from 0 W at half that, out of 41 930 Wh
	near(t, "the discharge on top of the easing", idle-busy, 4193.0*602.5/3600/capWh*100)
}

// TestFullIgnoresCorrections: full takes the battery's first figure,
// then counts energy — later snapshots below 100 % do not move it, nor
// does the inverter's reported SoC (no dead band).
func TestFullIgnoresCorrections(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	after, later := stepAt(&e)
	near(t, "full, after a correction", after, 60)
	near(t, "full, long after", later, 60)
	// the reported SoC 15 % away does not pull it either
	near(t, "full, the reported SoC far off", run(&e, t0.Add(time.Hour), time.Hour, 45, 0), 60)
}

// TestFullCounts: full integrates the battery power unscaled (the
// learnt factor is measured against the reported SoC, which drifts).
func TestFullCounts(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.Restore(Learned{Discharging: Dir{WhPerPct: capWh / 100 * 1.4, N: minObs}})
	e.Anchor(t0, 600)
	got := run(&e, t0, time.Hour, 60, -4193)
	near(t, "an hour at 4193 W", got, 50)
}

// TestFullResetsAtFull: the battery's 100 % resets the count, and
// below it the next figure is ignored again.
func TestFullResetsAtFull(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.Anchor(t0, 900)
	run(&e, t0, time.Minute, 90, 0)
	e.Anchor(t0.Add(time.Minute+time.Second), 1000)
	near(t, "the battery reports full", e.Observe(t0.Add(time.Minute+5*time.Second), 99, 0, capWh), 100)
	e.Anchor(t0.Add(2*time.Minute), 970)
	near(t, "then a lower figure is ignored", e.Observe(t0.Add(2*time.Minute+5*time.Second), 99, 0, capWh), 100)
}

// TestFullReportedFull: without snapshots (another model) the reported
// SoC's 100 % is the reset.
func TestFullReportedFull(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.Observe(t0, 95, 0, capWh)
	near(t, "the reported 100", e.Observe(t0.Add(5*time.Second), 100, 0, capWh), 100)
}

// TestFullFirstSnapshot: started without a snapshot (the reported SoC
// is the first estimate), the first snapshot still sets it — the count
// needs a starting point from the battery.
func TestFullFirstSnapshot(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.Observe(t0, 50, 0, capWh)
	e.Anchor(t0.Add(time.Minute), 634)
	near(t, "the first snapshot", e.Observe(t0.Add(time.Minute+5*time.Second), 50, 0, capWh), 63.4)
	e.Anchor(t0.Add(6*time.Minute), 500)
	near(t, "the second is ignored", e.Observe(t0.Add(6*time.Minute+5*time.Second), 50, 0, capWh), 63.4)
}

// TestFullSeed: a restart continues the count from the last stored
// estimate when it is recent; an old one is not used.
func TestFullSeed(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.Seed(t0.Add(-time.Minute), 63.4)
	e.Anchor(t0.Add(time.Second), 500)
	near(t, "seeded: the snapshot is ignored", e.Observe(t0.Add(5*time.Second), 50, 0, capWh), 63.4)

	var old Estimator
	old.SetMode(Full)
	old.Seed(t0.Add(-seedMaxAge-time.Minute), 63.4)
	old.Anchor(t0.Add(time.Second), 500)
	near(t, "a stale seed: the snapshot", old.Observe(t0.Add(5*time.Second), 50, 0, capWh), 50)

	var f Estimator // follow: a seed changes nothing
	f.Seed(t0.Add(-time.Minute), 63.4)
	f.Anchor(t0.Add(time.Second), 500)
	near(t, "follow ignores a seed", f.Observe(t0.Add(5*time.Second), 50, 0, capWh), 50)
}

// snapAt is a snapshot with the battery's lifetime charge counters
// (snap61 1879: in, out).
func snapAt(deci int, in, out uint16) Snap {
	return Snap{DeciPct: deci, In: in, Out: out, HasCounters: true}
}

// TestFullCountsCounters (2026-12-01): with the battery's lifetime
// charge counters, full counts the charge the battery itself measured
// between snapshots, not the inverter's battery power — which over-reads
// a slow discharge and under-reads charging (profile §5 31022): over a
// day of each the count was 7 % below the battery's figure. The
// battery's SoC (here far off) is still not followed.
func TestFullCountsCounters(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.AnchorSnap(t0, snapAt(600, 1000, 2000))
	run(&e, t0, 5*time.Minute, 60, -800) // the inverter says 800 W out
	e.AnchorSnap(t0.Add(5*time.Minute+time.Second), snapAt(450, 1000, 2010))
	got := e.Observe(t0.Add(5*time.Minute+5*time.Second), 60, 0, capWh)
	near(t, "10 counts out", got, 60-10*pctPerCount)
	// charging: the counters again, not the inverter's 1 kW
	run(&e, t0.Add(5*time.Minute+5*time.Second), 5*time.Minute, 60, 1000)
	e.AnchorSnap(t0.Add(10*time.Minute+6*time.Second), snapAt(450, 1030, 2012))
	got = e.Observe(t0.Add(10*time.Minute+10*time.Second), 60, 0, capWh)
	near(t, "then 30 in, 2 out", got, 60-10*pctPerCount+28*pctPerCount)
}

// TestFullCountersAcrossGap: the counters carry the charge through a
// gap in the readings (the inverter's power in it is unknown), and
// through the u16 counters wrapping.
func TestFullCountersAcrossGap(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.AnchorSnap(t0, snapAt(800, 65530, 100))
	run(&e, t0, time.Minute, 80, 0)
	e.AnchorSnap(t0.Add(30*time.Minute), snapAt(800, 4, 100)) // +10 in, wrapped
	got := e.Observe(t0.Add(30*time.Minute+5*time.Second), 80, 0, capWh)
	near(t, "10 counts in across the gap and the wrap", got, 80+10*pctPerCount)
}

// TestFullCountersAtFull: the battery's 100 % is the new base; counting
// continues from it.
func TestFullCountersAtFull(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	e.AnchorSnap(t0, snapAt(900, 500, 500))
	run(&e, t0, time.Minute, 90, 0)
	e.AnchorSnap(t0.Add(time.Minute+time.Second), snapAt(1000, 590, 500))
	near(t, "full", e.Observe(t0.Add(time.Minute+5*time.Second), 99, 0, capWh), 100)
	e.AnchorSnap(t0.Add(6*time.Minute), snapAt(985, 590, 520))
	near(t, "20 out of full", e.Observe(t0.Add(6*time.Minute+5*time.Second), 99, 0, capWh), 100-20*pctPerCount)
}

// TestFollowIgnoresCounters: follow takes the battery's figure; the
// counters change nothing.
func TestFollowIgnoresCounters(t *testing.T) {
	var e Estimator
	e.AnchorSnap(t0, snapAt(600, 1000, 2000))
	run(&e, t0, time.Minute, 60, 0)
	e.AnchorSnap(t0.Add(time.Minute+time.Second), snapAt(580, 1000, 2050))
	near(t, "follow", e.Observe(t0.Add(time.Minute+5*time.Second), 58, 0, capWh), 58)
}

// TestLearnsCountScale: the percent per counter step is learnt from the
// battery's own SoC across snapshots (it depends on the pack); a
// correction — the SoC moving far from what the counters say — is not
// learnt from.
func TestLearnsCountScale(t *testing.T) {
	var e Estimator
	e.SetMode(Full)
	at := t0
	deci, out := 900, uint16(1000)
	for range 60 { // 5 h of a 5 kW discharge: 30 counts and 2.7 % per snapshot
		e.AnchorSnap(at, snapAt(deci, 0, out))
		at, deci, out = at.Add(5*time.Minute), deci-27, out+30
	}
	if k := e.Learned().Counter.PctPerCount(); math.Abs(k-0.09) > 0.001 {
		t.Fatalf("learnt %.4f %%/count, want ≈ 0.09", k)
	}
	before := e.Learned().Counter
	e.AnchorSnap(at, snapAt(deci-130, 0, out+2)) // a −13 % correction
	if e.Learned().Counter != before {
		t.Fatalf("learnt from a correction: %+v → %+v", before, e.Learned().Counter)
	}
}

// TestRestoreCountScale: the learnt scale is kept across restarts; an
// implausible one is dropped.
func TestRestoreCountScale(t *testing.T) {
	var e Estimator
	e.Restore(Learned{Counter: CountScale{Num: 100, Den: 1000}})
	near(t, "restored", e.Learned().Counter.PctPerCount(), (100+countPrior*pctPerCount)/(1000+countPrior))
	e.Restore(Learned{Counter: CountScale{Num: -5, Den: 1000}})
	near(t, "implausible: the default", e.Learned().Counter.PctPerCount(), pctPerCount)
}
