package gateway

import (
	"errors"
	"testing"
	"time"
)

// Work mode 9 (issue 1, 2026-11-29 bundle): Amber's force discharge
// through the FoxESS cloud writes group 1 with work mode 9, which is
// outside the spec's 1..7 enum. The KH10 fw 1.73 acknowledged it and
// discharged. A schedule write may keep a mode-9 group the inverter
// already holds; it may not create one.

func TestValidateScheduleSlotWorkModeNine(t *testing.T) {
	for _, tc := range []struct {
		wm int
		ok bool
	}{{9, true}, {8, false}, {10, false}} {
		c := baseSchedule()
		setSlot(&c, 4, sEn, 1)
		setSlot(&c, 4, sStart, 0x0000)
		setSlot(&c, 4, sEnd, 0x0100)
		setSlot(&c, 4, sWorkMode, tc.wm)
		err := validate(c)
		if tc.ok && err != nil {
			t.Errorf("workmode %d: want ok, got %v", tc.wm, err)
		}
		if !tc.ok && !errors.Is(err, ErrOutOfRange) {
			t.Errorf("workmode %d: want ErrOutOfRange, got %v", tc.wm, err)
		}
	}
}

// withSlotMode is currentSet with group k's work mode (48010 +3) set.
func withSlotMode(k int, wm uint16) []RegisterValue {
	cur := currentSet()
	a := regAddr(regSlotTable + slotRegs*(k-1) + slotWorkMode)
	for i := range cur {
		if cur[i].Addr == a {
			cur[i].Value = wm
		}
	}
	return cur
}

func TestScheduleKeepsHeldModeNine(t *testing.T) {
	clk := &vclock{now: time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)}
	gw, _ := newTestGW(t, clk)
	c := baseSchedule()
	setSlot(&c, 2, sWorkMode, wmVPPDischarge) // group 2 as Amber left it
	frs, err := gw.BuildFrames(c, withSlotMode(2, wmVPPDischarge), 0x10)
	if err != nil {
		t.Fatalf("keeping a held mode-9 group: %v", err)
	}
	table := pdu(t, frs[len(scheduleReads(c))+1].Raw) // 48000, then 48010
	if got := int(table[pduDataOff+2*(slotRegs+slotWorkMode)])<<8 | int(table[pduDataOff+2*(slotRegs+slotWorkMode)+1]); got != wmVPPDischarge {
		t.Fatalf("48010 group 2 work mode written %d, want 9", got)
	}
	if _, err := gw.BuildFrames(c, currentSet(), 0x10); !errors.Is(err, ErrModeNotHeld) {
		t.Fatalf("creating a mode-9 group: %v, want ErrModeNotHeld", err)
	}
	// a held mode-9 group may also be changed to another mode
	if _, err := gw.BuildFrames(baseSchedule(), withSlotMode(2, wmVPPDischarge), 0x10); err != nil {
		t.Fatalf("replacing a held mode-9 group: %v", err)
	}
}
