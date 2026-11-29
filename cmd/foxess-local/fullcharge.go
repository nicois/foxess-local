package main

import (
	"log/slog"
	"sync"

	"foxesslocal/internal/framesvc"
	"foxesslocal/internal/fullcharge"
)

// fullChargeWatch finds the battery's full charges in its snapshots and
// stores each as it ends (owner, 2026-11-29): the BMS's remaining charge
// when full, for its trend over months.
type fullChargeWatch struct {
	mu    sync.Mutex
	tr    fullcharge.Tracker
	saves sync.WaitGroup // the writes in flight (Shutdown waits)
}

// fullChargeSnap takes one battery snapshot; a full charge that ends is
// stored off the observer (a store write must not stall the relay).
func (h *handle) fullChargeSnap(ev framesvc.Event) {
	h.full.mu.Lock()
	ep, done := h.full.tr.Observe(fullcharge.Snapshot{
		At: ev.TS, Deci: ev.BMSSocDeciPct, Remain: ev.BMSRemain, In: ev.BMSChargeIn, HasIn: ev.BMSHasIn,
	})
	h.full.mu.Unlock()
	if !done || h.st == nil {
		return
	}
	slog.Info("battery: full charge", "from", ep.Start, "to", ep.End,
		"remaining_first", ep.RemainFirst, "remaining_last", ep.RemainLast, "charge_in", ep.ChargeIn)
	h.full.saves.Go(func() {
		if err := h.st.RecordFullCharge(ep); err != nil {
			slog.Error("battery: storing a full charge", "err", err)
		}
	})
}
