package gateway

import (
	"context"
	"testing"
)

// The read phase is paced like the write phase (2026-12-01): one read in
// flight, the next only once the previous one is answered. From rc.10 a
// schedule push with a window's export limit burst 14 reads, and every
// push timed out with "no response from the inverter within 10s" (13
// had worked). The KH10 drops a burst's overflow (profile §5).

// readAddrOf is the start address of an injected fn03 read.
func readAddrOf(t *testing.T, raw []byte) int {
	t.Helper()
	p := pdu(t, raw)
	if len(p) != 6 || p[1] != fnRead {
		t.Fatalf("not a read request: %x", p)
	}
	return int(p[2])<<8 | int(p[3])
}

func TestReadPhasePaced(t *testing.T) {
	clk := &vclock{now: fixedNow()}
	gw, inj := newTestGW(t, clk)
	gw.SetFlow("c1")

	c := baseSchedule()
	setSlot(&c, 6, SlotExportLimit, 10000) // the live table's held limit: 14 reads
	reads := scheduleReads(c)
	if len(reads) != 14 {
		t.Fatalf("%d reads, want 14", len(reads))
	}
	id, err := gw.Submit(context.Background(), c)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	cur := append(currentSet(), paramBlock(6)...)
	for i, r := range reads {
		calls := inj.injected()
		if len(calls) != i+1 {
			t.Fatalf("before answer %d: injected %d frames, want %d (one read in flight)", i, len(calls), i+1)
		}
		if got := readAddrOf(t, calls[i].raw); got != r.addr {
			t.Fatalf("read %d: @%d, want @%d", i, got, r.addr)
		}
		if aerr := ack(gw, id, readRespPDU(r.cnt, blockVals(cur, r.addr, r.cnt))); aerr != nil {
			t.Fatalf("answer %d (@%d): %v", i, r.addr, aerr)
		}
	}
	// the read phase is done: the first write follows the last answer
	if n := len(inj.injected()); n != len(reads)+1 {
		t.Fatalf("after the read phase: injected %d frames, want %d", n, len(reads)+1)
	}
}

// TestReadPhaseKeepsTimeoutPerRead: each answer restarts the in-flight
// TTL, so a long paced read phase never times out while the inverter
// keeps answering.
func TestReadPhaseKeepsTimeoutPerRead(t *testing.T) {
	clk := &vclock{now: fixedNow()}
	gw, _ := newTestGW(t, clk)
	gw.SetFlow("c1")
	id, err := gw.Submit(context.Background(), baseSchedule())
	if err != nil {
		t.Fatal(err)
	}
	cur := currentSet()
	for i, r := range scheduleReads(baseSchedule()) {
		clk.advance(inFlightTTL / 2)
		if aerr := ack(gw, id, readRespPDU(r.cnt, blockVals(cur, r.addr, r.cnt))); aerr != nil {
			t.Fatalf("answer %d: %v", i, aerr)
		}
	}
	if st, ok := pendingStatus(gw, id); !ok || st != StatusInFlight {
		t.Fatalf("after a slow read phase: %v %v, want in flight (writing)", st, ok)
	}
}
