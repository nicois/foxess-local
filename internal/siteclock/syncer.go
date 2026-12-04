package siteclock

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// The correction cadence.
const (
	// SyncEvery: how often the latest reading is judged.
	SyncEvery = time.Minute
	// minGap: at most one automatic write per hour.
	minGap = time.Hour
	// DefaultTolerance: a smaller difference is left alone (owner,
	// 2026-12-04: the cloud set the clock to the second every few hours).
	DefaultTolerance = 5 * time.Second
)

// Syncer keeps the inverter's clock to the site's time (owner,
// 2026-11-19): drift and a missed daylight-saving change are corrected
// with the site zone's wall time from this machine's clock; anything
// else is left for the owner (the setup check offers to set it).
type Syncer struct {
	Zone     func() *time.Location                      // the site zone; nil = not chosen
	Reading  func() (rtc [6]int, at time.Time, ok bool) // the newest clock reading
	HostSync func() (bool, string)                      // this machine's clock is NTP-synchronised (else why not)
	Online   func() bool                                // an inverter session to write on
	// Set writes the clock (gateway KindClock) and returns once the
	// inverter echoed it.
	Set   func(ctx context.Context, wall [6]int) error
	Audit func(Event) // one row per write, and per held state
	// Logger is the journal's (nil: slog.Default()): each write and
	// each change of held state, once.
	Logger *slog.Logger
	Clock  func() time.Time
	// Tolerance is the smallest difference corrected (the installer's
	// site.clock_tolerance_s); nil or ≤ 0: DefaultTolerance. A difference
	// from it up to DriftMax is drift.
	Tolerance func() time.Duration

	lastWrite time.Time // when the last write was attempted

	mu        sync.Mutex
	status    Status
	heldCause string // what the held state is about (its text moves with the offset)
}

// EventKind is what the syncer did.
type EventKind string

// The syncer's events.
const (
	EventCorrected EventKind = "corrected" // the inverter echoed the new time
	EventFailed    EventKind = "failed"    // a write was tried and did not land
	EventHeld      EventKind = "held"      // corrections stopped, and why
)

// Event is one thing the syncer did (Audit; Status.Last).
type Event struct {
	At      time.Time
	Kind    EventKind
	Summary string // English, for the audit row and the journal
	Err     string // EventFailed: why
}

// Status is the syncer's state for the readiness check.
type Status struct {
	// Held is why corrections are held now ("" = they are not).
	Held string
	// HostUnsynced: held because this machine's clock is not known to
	// be synchronised.
	HostUnsynced bool
	// Last is the latest write tried (nil = none since Since).
	Last *Event
	// Since is when the syncer first judged the clock.
	Since time.Time
}

// Status is a copy of the syncer's state. Safe for concurrent use.
func (s *Syncer) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	if st.Last != nil {
		last := *st.Last
		st.Last = &last
	}
	return st
}

// Run ticks every SyncEvery until ctx is done.
func (s *Syncer) Run(ctx context.Context) {
	t := time.NewTicker(SyncEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Tick judges the newest reading once and corrects when it may.
func (s *Syncer) Tick(ctx context.Context) {
	zone := s.Zone()
	rtc, at, ok := s.Reading()
	now := s.Clock()
	s.started(now)
	if zone == nil || !ok || !at.After(s.lastWrite) {
		return // nothing to judge (or only a reading from before the last write)
	}
	if _, fresh := InverterNow(rtc, at, now); !fresh {
		return
	}
	v := Judge(zone, rtc, at, now)
	off := describe(v.Off, zone)
	switch v.Kind {
	case InStep:
		if v.Off.Abs() < s.tolerance() {
			s.release()
			return
		}
		v.Kind = Drift // under a minute, but past the tolerance
	case Unexplained, Invalid:
		s.hold(fmt.Sprintf("the inverter's clock is %s: not corrected automatically (set it from Setup if %s is right)", off, zone), "unexplained", false)
		return
	case Drift, ZoneShift:
	}
	if ok, why := s.HostSync(); !ok {
		s.hold("the inverter's clock is "+off+": not corrected while this machine's clock is not known to be synchronised ("+why+")", "host: "+why, true)
		return
	}
	s.release()
	if !s.Online() || now.Sub(s.lastWrite) < minGap {
		return
	}
	s.lastWrite = now
	s.write(ctx, now, zone, v.Kind, off)
}

// started marks when the syncer first judged the clock.
func (s *Syncer) started(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Since.IsZero() {
		s.status.Since = now
	}
}

// write sets the clock to the site's wall time now, then logs, audits
// and keeps the outcome.
func (s *Syncer) write(ctx context.Context, now time.Time, zone *time.Location, kind Kind, off string) {
	wall := Wall(zone, now)
	why := "drift"
	if kind == ZoneShift {
		why = "a missed daylight-saving change"
	}
	e := Event{At: now, Kind: EventCorrected, Summary: fmt.Sprintf("the inverter's clock was %s (%s); set to %s", off, why, wallText(wall))}
	if err := s.Set(ctx, wall); err != nil {
		e.Kind, e.Err = EventFailed, err.Error()
		e.Summary = fmt.Sprintf("the inverter's clock is %s (%s); setting it to %s failed: %v", off, why, wallText(wall), err)
		s.logger().Warn("clock: correction failed", "summary", e.Summary)
	} else {
		s.logger().Info("clock: corrected", "summary", e.Summary)
	}
	s.mu.Lock()
	s.status.Last = &e
	s.mu.Unlock()
	s.Audit(e)
}

func (s *Syncer) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// tolerance is the smallest difference corrected now.
func (s *Syncer) tolerance() time.Duration {
	if s.Tolerance != nil {
		if d := s.Tolerance(); d > 0 {
			return d
		}
	}
	return DefaultTolerance
}

// hold audits and logs a held state once per cause (not every tick,
// nor each time the offset in its text moves); Status keeps the text
// current.
func (s *Syncer) hold(why, cause string, host bool) {
	s.mu.Lock()
	same := cause == s.heldCause
	s.heldCause = cause
	s.status.Held, s.status.HostUnsynced = why, host
	s.mu.Unlock()
	if same {
		return
	}
	s.logger().Warn("clock: corrections held", "why", why)
	s.Audit(Event{At: s.Clock(), Kind: EventHeld, Summary: why})
}

// release ends a held state (logged once).
func (s *Syncer) release() {
	s.mu.Lock()
	was := s.status.Held
	s.status.Held, s.status.HostUnsynced, s.heldCause = "", false, ""
	s.mu.Unlock()
	if was != "" {
		s.logger().Info("clock: corrections resume", "was", was)
	}
}

// describe renders an offset against the site zone: "3 min ahead of
// Australia/Melbourne time".
func describe(off time.Duration, zone *time.Location) string {
	way := "ahead of"
	if off < 0 {
		way = "behind"
	}
	return fmt.Sprintf("%s %s %s time", Duration(off.Abs()), way, zone)
}

// Duration renders a clock difference: "11 h", "5 h 30 min", "3 min",
// "3 min 10 s", "45 s".
func Duration(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, sec := int(d/time.Hour), int(d%time.Hour/time.Minute), int(d%time.Minute/time.Second)
	var parts []string
	if h > 0 {
		parts = append(parts, fmt.Sprintf("%d h", h))
	}
	if m > 0 {
		parts = append(parts, fmt.Sprintf("%d min", m))
	}
	if sec > 0 && h == 0 {
		parts = append(parts, fmt.Sprintf("%d s", sec))
	}
	if len(parts) == 0 {
		return "0 s"
	}
	return strings.Join(parts, " ")
}

func wallText(w [6]int) string {
	return fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", w[0], w[1], w[2], w[3], w[4], w[5])
}
