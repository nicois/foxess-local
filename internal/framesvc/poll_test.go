package framesvc

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"foxesslocal/internal/frame"
	"foxesslocal/internal/siteclock"
)

// fakePollDeps scripts the poller's four seams.
type fakePollDeps struct {
	mu       sync.Mutex
	ready    bool
	readErr  error
	reads    []int // block start addresses, in order
	recorded []frame.Tele
	events   []Event
	regs     []int // recorded register block start addresses
	failAddr int   // a read of this block fails (0: none)
	clocks   []siteclock.Sample
}

func (f *fakePollDeps) poller() *poller {
	return &poller{
		target: func(time.Time) (string, bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return "c1", f.ready
		},
		read: func(_ context.Context, _ int, addr, count int) ([]uint16, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.reads = append(f.reads, addr)
			if f.readErr != nil {
				return nil, f.readErr
			}
			if addr == f.failAddr {
				return nil, errors.New("exception")
			}
			out := make([]uint16, count)
			if addr == frame.KHRealtimeAAddr {
				out[24] = 77 // SoC
			}
			return out, nil
		},
		record: func(_ string, _ time.Time, t frame.Tele) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.recorded = append(f.recorded, t)
		},
		recordRegs: func(_ time.Time, addr int, _ []uint16) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.regs = append(f.regs, addr)
		},
		observe: func(ev Event) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.events = append(f.events, ev)
		},
		clock: time.Now,
		addClock: func(c siteclock.Sample) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.clocks = append(f.clocks, c)
		},
		estimate: func() (siteclock.ClockEstimate, bool) { return siteclock.ClockEstimate{}, false },
		frac:     func() float64 { return 0.3 },
	}
}

// TestPollerCadence: every pollEvery, both blocks are read and one
// telemetry row + one telemetry event land.
func TestPollerCadence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(3*pollEvery + pollEvery/2)
		synctest.Wait()
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		var tele []Event // the energy block publishes its own events
		for _, ev := range f.events {
			if ev.Kind == EventTelemetry {
				tele = append(tele, ev)
			}
		}
		if len(f.recorded) != 3 || len(tele) != 3 {
			t.Fatalf("after 3.5 periods: %d rows, %d telemetry events, want 3 each", len(f.recorded), len(tele))
		}
		if f.recorded[0].Soc != 77 || tele[0].ConnID != "c1" {
			t.Fatalf("row %+v event %+v", f.recorded[0], tele[0])
		}
		want := []int{frame.KHRealtimeAAddr, frame.KHRealtimeBAddr}
		live := liveReads(f.reads)
		if len(live) != 6 || live[0] != want[0] || live[1] != want[1] {
			t.Fatalf("reads %v, want pairs of %v", live, want)
		}
	})
}

// TestPollerWaitsForTarget: no established session → no reads at all.
func TestPollerWaitsForTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(5 * pollEvery)
		synctest.Wait()
		cancel()
		<-done
		if len(f.reads) != 0 || len(f.recorded) != 0 {
			t.Fatalf("polled without a target: reads %v rows %d", f.reads, len(f.recorded))
		}
	})
}

// TestPollerSkipsFailedRead: a failed read (busy gateway, timeout,
// exception) records nothing for that tick and the loop keeps going.
func TestPollerSkipsFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true, readErr: errors.New("busy")}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(2*pollEvery + pollEvery/2)
		synctest.Wait()
		f.mu.Lock()
		f.readErr = nil
		f.mu.Unlock()
		time.Sleep(pollEvery)
		synctest.Wait()
		cancel()
		<-done
		if len(f.recorded) != 1 {
			t.Fatalf("rows %d, want 1 (two failed ticks skipped, then one good)", len(f.recorded))
		}
	})
}

// TestPollTargetSettles: the active flow becomes a poll target only
// pollSettle after its first keepalive (never mid-handshake).
func TestPollTargetSettles(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)
	s := &Service{flows: map[string]*flow{}}
	if _, ok := s.pollTarget(t0); ok {
		t.Fatal("target with no active flow")
	}
	fl := &flow{leg: stubLeg{}} // a locally served session
	s.flows["c1"] = fl
	s.active = "c1"
	if _, ok := s.pollTarget(t0); ok {
		t.Fatal("target before the first keepalive")
	}
	fl.firstKeepalive = t0
	if _, ok := s.pollTarget(t0.Add(pollSettle - time.Second)); ok {
		t.Fatal("target before pollSettle")
	}
	if id, ok := s.pollTarget(t0.Add(pollSettle)); !ok || id != "c1" {
		t.Fatalf("target at pollSettle: %q %v", id, ok)
	}
}

// settingsRegs filters the live-value blocks out of the recorded
// register blocks (the poller records both).
func settingsRegs(regs []int) []int {
	var out []int
	for _, a := range regs {
		if a != frame.KHRealtimeAAddr && a != frame.KHRealtimeBAddr && a != frame.KHEnergyAddr {
			out = append(out, a)
		}
	}
	return out
}

// TestPollerRecordsLiveRegisters: every tick also records the raw live
// blocks, so the compatibility checks (PV V×A = W, grid V/Hz) can run
// on the measured values, not the derived telemetry row.
func TestPollerRecordsLiveRegisters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(2*pollEvery + pollEvery/2)
		synctest.Wait()
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		if live := liveReads(f.regs); len(live) != 4 {
			t.Fatalf("recorded live blocks %v over 2 ticks, want A,B ×2", live)
		}
	})
}

// liveReads filters the live-value block reads out of a read log.
func liveReads(reads []int) []int {
	var out []int
	for _, a := range reads {
		if a == frame.KHRealtimeAAddr || a == frame.KHRealtimeBAddr {
			out = append(out, a)
		}
	}
	return out
}

// TestPollerReadsSettings: the settings blocks (work mode, the 41007
// readback with the limits and meter compensation, the scheduler) are
// read on the first poll of a session and then every settingsEvery —
// not on every 5 s tick.
func TestPollerReadsSettings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(3*pollEvery + pollEvery/2)
		synctest.Wait()
		f.mu.Lock()
		got := settingsRegs(f.regs)
		f.mu.Unlock()
		// identity first (model 30000 ×15, versions 30016 ×3 — D-020),
		// then the settings (the clock has its own timer: clockLoop)
		want := []int{30000, 30016, 41000, 41007, 41200, 48000, 48010, 57000, 57050, 57100, 57150, 57200, 57250, 57300, 57350}
		if len(got) != len(want) {
			t.Fatalf("after 3 ticks: recorded blocks %v, want one round %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("blocks %v, want %v", got, want)
			}
		}
		time.Sleep(settingsEvery)
		synctest.Wait()
		cancel()
		<-done
		if n := len(settingsRegs(f.regs)); n != 2*len(want) {
			t.Fatalf("after settingsEvery: %d blocks, want a second round (%d)", n, 2*len(want))
		}
	})
}

// TestPollerSettingsRetry: a failed settings block leaves the round
// due — it is retried on the next tick, not settingsEvery later.
func TestPollerSettingsRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true, failAddr: 48010}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(pollEvery + pollEvery/2)
		synctest.Wait()
		f.mu.Lock()
		f.failAddr = 0
		f.mu.Unlock()
		time.Sleep(pollEvery)
		synctest.Wait()
		cancel()
		<-done
		n48010 := 0
		for _, a := range f.regs {
			if a == 48010 {
				n48010++
			}
		}
		if n48010 != 1 || len(f.recorded) != 2 {
			t.Fatalf("48010 recorded %d times (want 1, on the retry tick); %d telemetry rows (want 2)", n48010, len(f.recorded))
		}
	})
}

// stubLeg marks a flow as locally served (ServeLocal) in pollTarget tests.
type stubLeg struct{}

func (stubLeg) RelayLeg() io.ReadWriteCloser { return nil }
func (stubLeg) Drain() io.ReadCloser         { return nil }

// TestPollTargetPollsMirror (D-024): a mirrored session (telemetry_only,
// full, a maintenance window) is polled like a local one — the inverter's
// answers are routed to whoever asked (route.go), so a cloud answer is
// never taken as ours and ours never reach the cloud. (It was skipped
// before the routing existed, which left telemetry_only without live
// data.)
func TestPollTargetPollsMirror(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 4, 0, 0, 0, time.UTC)
	s := &Service{flows: map[string]*flow{}}
	s.flows["c1"] = &flow{firstKeepalive: t0} // no leg: mirrored
	s.active = "c1"
	if id, ok := s.pollTarget(t0.Add(time.Hour)); !ok || id != "c1" {
		t.Fatal("mirrored session not polled")
	}
}

// TestPollerIdentityBlockOptional: an inverter that answers the identity
// reads with an exception (another family's register map) still gets its
// settings read, and the failed identity block does not make the round
// retry every tick — it is tried again with the next round.
func TestPollerIdentityBlockOptional(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true, failAddr: 30000}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(3*pollEvery + pollEvery/2)
		synctest.Wait()
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		want := []int{30016, 41000, 41007, 41200, 48000, 48010, 57000, 57050, 57100, 57150, 57200, 57250, 57300, 57350}
		if got := settingsRegs(f.regs); len(got) != len(want) {
			t.Fatalf("recorded blocks %v, want one round without 30000: %v", got, want)
		}
		n30000 := 0
		for _, a := range f.reads {
			if a == 30000 {
				n30000++
			}
		}
		if n30000 != 1 {
			t.Fatalf("30000 read %d times in 3 ticks, want 1 (no per-tick retry)", n30000)
		}
	})
}

// TestPollerGroupParamsOptional (2026-11-20): the parameter blocks of
// schedule groups 6–8 (57250…57350, extrapolated from groups 1–5 —
// profile §5) are read with each round, but a refusal of one does not
// fail the round: the settings it holds are still read, and the block
// is not retried every tick — it is tried again with the next round.
func TestPollerGroupParamsOptional(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true, failAddr: 57250}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		time.Sleep(3*pollEvery + pollEvery/2)
		synctest.Wait()
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		want := []int{30000, 30016, 41000, 41007, 41200, 48000, 48010, 57000, 57050, 57100, 57150, 57200, 57300, 57350}
		got := settingsRegs(f.regs)
		if len(got) != len(want) {
			t.Fatalf("recorded blocks %v, want one round without 57250: %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("blocks %v, want %v", got, want)
			}
		}
		n := 0
		for _, a := range f.reads {
			if a == 57250 {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("57250 read %d times in 3 ticks, want 1 (no per-tick retry)", n)
		}
	})
}

// TestPollerReadsEnergy (foxess-control local backend, 2026-11-19): on
// the KH layout the lifetime-energy block is read on the first tick and
// then every energyEvery (the integration needs ≤ 60 s), recorded, and
// published as an energy event.
func TestPollerReadsEnergy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		// the first tick (at pollEvery), then energyEvery later
		time.Sleep(pollEvery + energyEvery + pollEvery/2)
		synctest.Wait()
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		reads, recorded := countAddr(f.reads, frame.KHEnergyAddr), countAddr(f.regs, frame.KHEnergyAddr)
		events := 0
		for _, ev := range f.events {
			if ev.Kind == EventEnergy && ev.Energy != nil {
				events++
			}
		}
		if reads != 2 || recorded != 2 || events != 2 {
			t.Fatalf("energy reads %d, recorded %d, events %d (want 2 each over %v)", reads, recorded, events, energyEvery)
		}
	})
}

// countAddr counts a block address in a read or record log.
func countAddr(log []int, addr int) int {
	n := 0
	for _, a := range log {
		if a == addr {
			n++
		}
	}
	return n
}

// TestPollerKeepsLayoutOnLostRead (owner, 2026-11-19: an OpenStick on
// Wi-Fi lost data for minutes at a time): a re-classification whose
// version read is lost keeps the session's established layout — live
// polling never stops for settingsEvery because one read went missing,
// however long the session has run.
func TestPollerKeepsLayoutOnLostRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { f.poller().run(ctx); close(done) }()
		// past the classification burst: many re-classifications in
		time.Sleep(90 * time.Minute)
		synctest.Wait()
		f.mu.Lock()
		f.failAddr = 30016 // the version block's read is lost from now on
		before := len(f.recorded)
		f.mu.Unlock()
		time.Sleep(settingsEvery + time.Minute)
		synctest.Wait()
		cancel()
		<-done
		f.mu.Lock()
		defer f.mu.Unlock()
		if got, want := len(f.recorded)-before, int((settingsEvery+time.Minute)/pollEvery)-2; got < want {
			t.Fatalf("%d live rows in the %s after the version read was lost, want at least %d", got, settingsEvery+time.Minute, want)
		}
	})
}

// TestPollerClockOwnTimer (owner, 2026-12-04): the inverter's clock is
// read on its own timer, not on the 5 s grid with the settings: once the
// layout is known, then every siteclock.ReadPeriod at the time
// siteclock.NextRead picks (here, without an estimate, the nominal time
// plus 0.3 s). Each reading is recorded and handed on with the time its
// request went out.
func TestPollerClockOwnTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakePollDeps{ready: true}
		p := f.poller()
		start := time.Now()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { p.runAll(ctx); close(done) }()
		time.Sleep(3*siteclock.ReadPeriod + 30*time.Second)
		synctest.Wait()
		cancel()
		<-done
		checkClockReads(t, f, start)
	})
}

// checkClockReads: TestPollerClockOwnTimer's four readings — the first
// within a poll period of the start, then a period apart, 0.3 s into
// the second, each recorded.
func checkClockReads(t *testing.T, f *fakePollDeps, start time.Time) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.clocks) != 4 {
		t.Fatalf("%d clock readings, want 4 (once the layout is known, then every period)", len(f.clocks))
	}
	if first := f.clocks[0].Sent.Sub(start); first > pollEvery+time.Second {
		t.Fatalf("first clock reading %v after the start", first)
	}
	for i := 1; i < len(f.clocks); i++ {
		if d := f.clocks[i].Sent.Sub(f.clocks[i-1].Sent); d != siteclock.ReadPeriod {
			t.Fatalf("readings %d and %d %v apart, want %v", i-1, i, d, siteclock.ReadPeriod)
		}
	}
	if got := f.clocks[0].Sent.Sub(start) % time.Second; got != 300*time.Millisecond {
		t.Fatalf("read at +%v into the second, want +0.3 s (NextRead's fraction)", got)
	}
	if n := countAddr(f.regs, siteclock.RegClock); n != 4 {
		t.Fatalf("clock block recorded %d times, want 4", n)
	}
}
