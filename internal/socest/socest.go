// Package socest estimates the state of charge between the inverter's
// whole-percent readings (owner, 2026-11-20; D-028).
//
// The BMS reports its own SoC in 0.1 % in the ~5-minute snap61 snapshot
// (profile §4, tag 1908): each snapshot anchors the estimate (Anchor),
// and between snapshots the battery power is integrated unscaled — at
// worst a few hundredths of a percent before the next snapshot.
//
// Without a fresh snapshot (another model, or none for anchorMaxAge) the
// estimate follows the reported SoC (31024), which trails the BMS's with
// a 1 % dead band (profile §5): it changes when the BMS SoC reaches the
// shown value — ceil while discharging, floor while charging. So at a
// change of the reported SoC the estimate is that value, and between
// changes it integrates the battery power within 1 % of it.
//
// About 1 % of a 42 kWh pack is 420 Wh, so a slow discharge holds the
// reported SoC for an hour; the estimate moves every reading.
//
// The energy per percent is learnt for that fallback (owner,
// 2026-11-20): two consecutive single-step changes in one direction are
// exactly 1 % apart, so the energy integrated between them is the energy
// per percent — less than the nominal capacity says on a pack that has
// lost health, or when the capacity is set wrong, and different for
// charging and discharging (losses). It is learnt per direction and
// applied as a factor on the integration once minObs clean intervals
// agree, held within [kMin, kMax]. On the KH10 the inverter's battery
// power over-reads below about 1 kW of discharge (profile §5 31022), so
// the learnt discharge factor depends on the load; snapshots supersede
// it.
//
// What to make of the battery's own figure is the installation's choice
// (Mode; owner, 2026-11-29). The BMS corrects its SoC now and then, by
// as much as 13 % when a forced charge or discharge stops (2026-11-28,
// one correction wrong and one right by the energy count): Follow takes
// each snapshot's figure at once (what the cloud shows), Ease glides to
// it, and Full counts energy from the battery's first figure, taking
// its figure again only when it reports 100 %.
//
// Full counts with the battery's own lifetime charge counters (snap61
// 1879, in and out) where the snapshots carry them (2026-12-01): each
// snapshot sets the estimate to the one at the previous snapshot plus
// the net count since, and the inverter's battery power only fills in
// between snapshots. That power over-reads a slow discharge and
// under-reads charging (profile §5 31022): counting it, the estimate
// ended a day of each 7 % below the battery's figure. The counters do
// not move with the BMS's SoC corrections (its remaining charge 1907
// does), so Full still ignores those. The percent per count depends on
// the pack; it is learnt from the battery's SoC across snapshots
// (CountScale), leaving out the intervals a correction falls in.
package socest

import (
	"math"
	"sync"
	"time"
)

const (
	// deadBand: the true SoC is within this of the reported value (%).
	deadBand = 1.0
	// anchorMaxAge: a snapshot anchors the estimate for this long (the
	// BMS pushes one about every 5 minutes).
	anchorMaxAge = 15 * time.Minute
	// maxGap: readings further apart than this are not integrated
	// across (a lost poll is 5–10 s; a gap is a session restart or an
	// outage, when the power in between is unknown).
	maxGap = time.Minute
	pctMax = 100
	// deciPerPct: the snapshot's SoC is in 0.1 %.
	deciPerPct = 10

	// minObs clean intervals before the learnt energy per percent
	// applies; alphaMin is the weight of a new one once there are more
	// than 1/alphaMin (a running mean before, an exponential one after).
	minObs   = 3
	alphaMin = 0.2
	// kMin / kMax hold the applied factor (nominal ÷ learnt energy per
	// percent; the KH10's overnight discharge needs about 0.65); an
	// interval implying a factor outside [obsMin, obsMax] is not learnt
	// from (a BMS recalibration, two ticks in quick succession).
	kMin, kMax     = 0.5, 1.5
	obsMin, obsMax = 0.5, 2.0
	// maxReverse: the energy flowing against the tick's direction may be
	// at most this share of the energy flowing with it.
	maxReverse = 0.1
	whPerHour  = 3600 // seconds per hour, for W·s → Wh

	// easeTau: Ease closes the gap to a new snapshot's figure with this
	// time constant (two thirds of it in easeTau, 95 % in three).
	easeTau = 10 * time.Minute
	// seedMaxAge: Full continues from a stored estimate at most this old
	// (a restart; the energy in the gap is not counted).
	seedMaxAge = 10 * time.Minute
	// fullDeci: the snapshot's figure for a full battery (0.1 %).
	fullDeci = 1000

	// pctPerCount: the battery's SoC per step of its charge counters
	// before one is learnt (the KH10's EQ4800-L9: 0.107 on 2026-11-20,
	// 0.106 on 2026-12-01, charging and discharging alike).
	pctPerCount = 0.106
	// countPrior: the weight of pctPerCount in the learnt scale, in
	// counts² (a 5-minute snapshot interval of a 5 kW discharge is ~30
	// counts, 900).
	countPrior = 500
	// countDenMax: past this the learnt sums are halved, so a pack that
	// changes is followed.
	countDenMax = 1e5
	// countTol / countTolRel: an interval whose SoC change is further
	// than this from what the counters say (%, or as a share of it) is a
	// correction, not learnt from.
	countTol, countTolRel = 0.5, 0.75
	// countStepMax: a counter step larger than this between snapshots is
	// not a count (a reset, another battery): the base starts over.
	countStepMax = 5000
	// pctPerCountMin / Max bound a plausible learnt scale.
	pctPerCountMin, pctPerCountMax = 0.02, 0.5
)

// Mode is what the estimate makes of the battery's own SoC.
type Mode string

// The modes.
const (
	// Follow takes each snapshot's figure as it comes: the estimate shows
	// what the battery (and the cloud) says, corrections included.
	Follow Mode = "follow"
	// Ease moves toward each snapshot's figure over easeTau: a
	// correction shows as a glide, not a step.
	Ease Mode = "ease"
	// Full counts energy from the battery's first figure (or the last
	// stored estimate) and takes its figure again only at 100 %: the
	// BMS's corrections below full are not shown.
	Full Mode = "full"
)

// ParseMode is the mode named s.
func ParseMode(s string) (Mode, bool) {
	switch m := Mode(s); m {
	case Follow, Ease, Full:
		return m, true
	}
	return "", false
}

// Reading is the newest reported SoC and its estimate.
type Reading struct {
	Raw int       // the inverter's SoC, %
	Pct float64   // the estimate, %
	At  time.Time // when it was read
}

// Dir is what has been learnt for one direction.
type Dir struct {
	WhPerPct float64 `json:"wh_per_pct"` // the energy per percent, Wh
	N        int     `json:"n"`          // the clean intervals it is from
}

// Ready reports whether it applies (enough intervals).
func (d Dir) Ready() bool { return d.N >= minObs && d.WhPerPct > 0 }

// Learned is the energy per percent, charging and discharging, and the
// percent per step of the battery's charge counters.
type Learned struct {
	Charging    Dir        `json:"charging"`
	Discharging Dir        `json:"discharging"`
	Counter     CountScale `json:"counter"`
}

// CountScale is the percent per counter step, fitted through the origin
// over snapshot intervals: Σ ΔSoC·Δcount and Σ Δcount² (pctPerCount
// weighs in as countPrior).
type CountScale struct {
	Num float64 `json:"num"`
	Den float64 `json:"den"`
}

// PctPerCount is the scale to count with.
func (c CountScale) PctPerCount() float64 {
	return (c.Num + countPrior*pctPerCount) / (c.Den + countPrior)
}

// Snap is one battery snapshot: the BMS's SoC (0.1 %) and, where
// HasCounters, its lifetime charge in and out (u16, wrapping).
type Snap struct {
	DeciPct     int
	In, Out     uint16
	HasCounters bool
}

// countBase is where Full counts from: the counters at a snapshot and
// the estimate there.
type countBase struct {
	ok      bool
	in, out uint16
	pct     float64
}

// netSince is the net count (in − out) from b to s; ok is false for a
// step too large to be a count.
func netSince(b countBase, s Snap) (int, bool) {
	in, out := int(s.In-b.in), int(s.Out-b.out)
	return in - out, in <= countStepMax && out <= countStepMax
}

// span is the interval since the last single-step tick.
type span struct {
	dir   int     // +1 up, −1 down; 0 = no interval (none yet, or not clean)
	upWh  float64 // energy in (charging) since the tick
	outWh float64 // energy out (discharging)
}

// Estimator holds the running estimate. Safe for concurrent use (one
// telemetry stream feeds it, snapshots anchor it; the API reads it).
type Estimator struct {
	mu    sync.Mutex
	have  bool
	ok    bool // a capacity was known: Pct is an estimate
	last  Reading
	lastW int
	span  span
	learn Learned
	// the newest snapshot SoC (%) and when it arrived; anchorAt zero = none
	anchorPct float64
	anchorAt  time.Time

	mode Mode // "" = Follow
	// ease is the part of the last snapshot's correction Ease has yet to
	// apply (%).
	ease float64
	// based: the estimate starts from the battery's figure (a snapshot,
	// a full battery or a stored estimate), which Full then counts from.
	based bool
	// seedPct / seedAt: the stored estimate Full continues from after a
	// restart (seedAt zero = none).
	seedPct float64
	seedAt  time.Time

	// cnt: Full's counting base (ok false: none yet); prev: the previous
	// snapshot, which the counter scale is learnt against.
	cnt    countBase
	prev   Snap
	prevAt time.Time
}

// SetMode sets what the estimate makes of the battery's figure (an
// unknown mode is Follow). A change applies from the next reading.
func (e *Estimator) SetMode(m Mode) {
	if _, ok := ParseMode(string(m)); !ok {
		m = Follow
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if m != e.curMode() {
		e.ease, e.cnt = 0, countBase{}
	}
	e.mode = m
}

// Mode is the current mode.
func (e *Estimator) Mode() Mode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.curMode()
}

// curMode is Mode under e.mu.
func (e *Estimator) curMode() Mode {
	if e.mode == "" {
		return Follow
	}
	return e.mode
}

// Seed is the last estimate stored before a restart: Full continues
// from it when it is at most seedMaxAge old at the first reading.
func (e *Estimator) Seed(at time.Time, pct float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seedPct, e.seedAt = pct, at
}

// Anchor takes the BMS's SoC from a snapshot (0.1 %) without its
// charge counters (AnchorSnap).
func (e *Estimator) Anchor(at time.Time, deciPct int) {
	e.AnchorSnap(at, Snap{DeciPct: deciPct})
}

// AnchorSnap takes a battery snapshot: its SoC becomes the estimate,
// from which the next readings integrate. Ease makes it the target
// instead; Full takes it only at 100 % or as its starting point, and
// otherwise counts the charge since the last snapshot with the
// counters.
func (e *Estimator) AnchorSnap(at time.Time, s Snap) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.learnCounts(at, s)
	e.anchorPct, e.anchorAt = float64(s.DeciPct)/deciPerPct, at
	if !e.have {
		// the first reading starts from it; Full counts from there
		e.cnt = countBase{ok: s.HasCounters, in: s.In, out: s.Out}
		return
	}
	switch e.curMode() {
	case Ease:
		e.ease = e.anchorPct - e.last.Pct
	case Full:
		e.fullSnap(s)
	case Follow:
		e.last.Pct, e.based = e.anchorPct, true
	}
}

// fullSnap is Full's step at a snapshot: the battery's figure at 100 %
// or as the start, else the count since the base.
func (e *Estimator) fullSnap(s Snap) {
	if s.DeciPct >= fullDeci || !e.based {
		e.last.Pct, e.based = e.anchorPct, true
	} else if d, ok := netSince(e.cnt, s); e.cnt.ok && s.HasCounters && ok {
		e.last.Pct = min(max(e.cnt.pct+float64(d)*e.learn.Counter.PctPerCount(), 0), pctMax)
	}
	e.cnt = countBase{ok: s.HasCounters, in: s.In, out: s.Out, pct: e.last.Pct}
}

// learnCounts fits the counter scale on the interval since the previous
// snapshot: both with counters, close enough together, neither at the
// SoC's ends (a full battery's SoC stays at 100 % while the counters
// still move), and the SoC change near what the counters say (else a
// correction falls in it).
func (e *Estimator) learnCounts(at time.Time, s Snap) {
	p, pAt := e.prev, e.prevAt
	e.prev, e.prevAt = s, at
	if !s.HasCounters || !p.HasCounters || pAt.IsZero() || at.Sub(pAt) > anchorMaxAge || at.Sub(pAt) <= 0 {
		return
	}
	if s.DeciPct >= fullDeci || p.DeciPct >= fullDeci || s.DeciPct <= 0 || p.DeciPct <= 0 {
		return
	}
	n, ok := netSince(countBase{in: p.In, out: p.Out}, s)
	if !ok || n == 0 {
		return
	}
	c := &e.learn.Counter
	dSoc, want := float64(s.DeciPct-p.DeciPct)/deciPerPct, float64(n)*c.PctPerCount()
	if math.Abs(dSoc-want) > max(countTol, countTolRel*math.Abs(want)) {
		return
	}
	c.Num += dSoc * float64(n)
	c.Den += float64(n * n)
	if c.Den > countDenMax {
		c.Num, c.Den = c.Num/2, c.Den/2
	}
}

// anchored reports whether a snapshot anchors the estimate at now.
func (e *Estimator) anchored(now time.Time) bool {
	return !e.anchorAt.IsZero() && now.Sub(e.anchorAt) <= anchorMaxAge && e.anchorAt.Sub(now) <= maxGap
}

// Observe takes one reading — the reported SoC (%), the battery power
// (W, + = charging) and the pack's nominal capacity (Wh; 0 = unknown,
// when the estimate is the reported SoC) — and returns the estimate.
func (e *Estimator) Observe(now time.Time, raw, battW, capWh int) float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	fresh := capWh > 0 && e.anchored(now)
	full := e.curMode() == Full
	est := e.next(now, raw, battW, capWh, fresh)
	if e.have && raw != e.last.Raw {
		e.tick(raw-e.last.Raw, capWh)
		if !fresh && !full {
			est = float64(raw) // the reported SoC changes when the BMS reaches it
		}
	}
	switch {
	case full && !fresh && raw >= pctMax:
		est, e.based = pctMax, true // no snapshots (another model): the reported full
		e.cnt = countBase{}         // the next snapshot counts from here
	case !fresh && !full:
		est = min(max(est, float64(raw)-deadBand), float64(raw)+deadBand)
	}
	est = min(max(est, 0), pctMax)
	if !e.have {
		e.cnt.pct = est // a snapshot before the first reading: the base is where it starts
	}
	e.have, e.ok = true, capWh > 0
	e.last, e.lastW = Reading{Raw: raw, Pct: est, At: now}, battW
	return est
}

// next is the estimate before the reported SoC's rules: the last one
// moved by the energy since (and Ease's correction), or the starting
// point at the first reading.
func (e *Estimator) next(now time.Time, raw, battW, capWh int, fresh bool) float64 {
	full := e.curMode() == Full
	switch {
	case e.have && capWh > 0:
		// Full counts unscaled: the learnt factor is measured against
		// the reported SoC, which Full does not follow
		est := e.last.Pct + e.integrate(now, battW, capWh, fresh || full)
		if e.curMode() == Ease {
			est += e.easeStep(now, fresh)
		}
		return est
	case full && capWh > 0 && e.seedOK(now) && (!fresh || e.anchorPct < pctMax):
		e.based = true
		return e.seedPct
	case fresh:
		e.based = true
		return e.anchorPct
	}
	return float64(raw)
}

// easeStep is the part of the pending correction Ease applies since the
// last reading (all of it is dropped once no fresh snapshot backs it:
// the reported SoC's band rules then).
func (e *Estimator) easeStep(now time.Time, fresh bool) float64 {
	dt := now.Sub(e.last.At)
	if !fresh || e.ease == 0 || dt <= 0 {
		if !fresh {
			e.ease = 0
		}
		return 0
	}
	c := e.ease * (1 - math.Exp(-dt.Seconds()/easeTau.Seconds()))
	e.ease -= c
	return c
}

// seedOK reports whether a stored estimate is there to continue from.
func (e *Estimator) seedOK(now time.Time) bool {
	return !e.seedAt.IsZero() && now.Sub(e.seedAt) <= seedMaxAge && e.seedAt.Sub(now) <= maxGap
}

// integrate is the change since the last reading, % (0 across a gap,
// which also voids the interval being measured). Anchored, the power is
// taken as measured; otherwise the learnt factor applies.
func (e *Estimator) integrate(now time.Time, battW, capWh int, anchored bool) float64 {
	dt := now.Sub(e.last.At)
	if dt <= 0 || dt > maxGap {
		e.span.dir = 0 // the energy in between is unknown
		return 0
	}
	meanW := float64(e.lastW+battW) / 2
	wh := meanW * dt.Seconds() / whPerHour
	if wh >= 0 {
		e.span.upWh += wh
	} else {
		e.span.outWh -= wh
	}
	k := 1.0
	if !anchored {
		k = e.factor(meanW, capWh)
	}
	return wh * k / float64(capWh) * pctMax
}

// factor is the learnt correction for the flow's direction (1 until
// learnt).
func (e *Estimator) factor(meanW float64, capWh int) float64 {
	d := e.learn.Discharging
	if meanW > 0 {
		d = e.learn.Charging
	}
	if !d.Ready() {
		return 1
	}
	return min(max(float64(capWh)/pctMax/d.WhPerPct, kMin), kMax)
}

// tick closes the interval at a change of the reported SoC (learning
// from it when it is clean) and opens the next.
func (e *Estimator) tick(step, capWh int) {
	if step != 1 && step != -1 {
		e.span = span{} // a jump: not a 1 % interval, nor the start of one
		return
	}
	if s := e.span; s.dir == step && capWh > 0 {
		with, against := s.upWh, s.outWh
		d := &e.learn.Charging
		if step < 0 {
			with, against, d = s.outWh, s.upWh, &e.learn.Discharging
		}
		net := with - against
		if k := float64(capWh) / pctMax / net; net > 0 && against <= maxReverse*with && k >= obsMin && k <= obsMax {
			d.N++
			d.WhPerPct += max(1/float64(d.N), alphaMin) * (net - d.WhPerPct)
		}
	}
	e.span = span{dir: step}
}

// Latest is the newest reading; false before the first one, or while
// the capacity is unknown (no estimate).
func (e *Estimator) Latest() (Reading, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.last, e.have && e.ok
}

// Learned is the energy per percent learnt so far (to keep across
// restarts).
func (e *Estimator) Learned() Learned {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.learn
}

// Restore sets what was learnt (from a previous run). Values that are
// not plausible are dropped.
func (e *Estimator) Restore(l Learned) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range []*Dir{&l.Charging, &l.Discharging} {
		if d.N < 0 || !(d.WhPerPct > 0) || math.IsInf(d.WhPerPct, 0) {
			*d = Dir{}
		}
	}
	if c := l.Counter; c.Num < 0 || c.Den < 0 || math.IsNaN(c.Num) || math.IsInf(c.Den, 0) || math.IsInf(c.Num, 0) ||
		c.PctPerCount() < pctPerCountMin || c.PctPerCount() > pctPerCountMax {
		l.Counter = CountScale{}
	}
	e.learn = l
}
