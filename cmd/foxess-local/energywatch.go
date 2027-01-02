package main

import (
	"sync"
	"time"

	"foxesslocal/internal/api"
	"foxesslocal/internal/frame"
)

// energyWatch keeps the lifetime energy counters for /state and the SSE
// snapshot (foxess-control local backend, 2026-11-19). Counters never
// decrease: a lower reading is held until the next read confirms it — a
// single bad read is not a reset — and a confirmed one is reported (the
// host publishes counter-reset) and taken as the new value.
type energyWatch struct {
	mu      sync.Mutex
	cur     *frame.KHEnergy
	at      time.Time
	pending map[string]bool // fields whose last read was below cur

	// the battery's own pair, from its snapshots: nil until a baseline or
	// a snapshot, reported only once one has arrived (bmsAt set)
	bms   *[len(bmsFields)]bmsCounter
	bmsAt time.Time
}

// bmsFields are the BMS counters' API names: energy in, energy out.
var bmsFields = [...]string{"bms_charge_kwh", "bms_discharge_kwh"}

// bmsConfirmAfter is how much later a second lower reading must come to
// confirm a reset: one burst can carry the same snapshot twice, so the
// next reading alone proves nothing.
const bmsConfirmAfter = time.Minute

// bmsCounter is one BMS total (0.1 kWh) and when a reading below it was
// first held (zero: none is).
type bmsCounter struct {
	val   uint32
	lowAt time.Time
}

// energyField is one counter: its API name and its value in a read.
type energyField struct {
	name string
	get  func(*frame.KHEnergy) *uint32
}

// energyFields are the reported counters (input energy has no API field).
var energyFields = []energyField{
	{"grid_export_kwh", func(e *frame.KHEnergy) *uint32 { return &e.FeedIn }},
	{"grid_import_kwh", func(e *frame.KHEnergy) *uint32 { return &e.GridImport }},
	{"pv_kwh", func(e *frame.KHEnergy) *uint32 { return &e.PV }},
	{"battery_charge_kwh", func(e *frame.KHEnergy) *uint32 { return &e.Charge }},
	{"battery_discharge_kwh", func(e *frame.KHEnergy) *uint32 { return &e.Discharge }},
	{"load_kwh", func(e *frame.KHEnergy) *uint32 { return &e.Load }},
	{"output_kwh", func(e *frame.KHEnergy) *uint32 { return &e.Yield }},
}

// seed sets the baseline from the previous run's last stored reading.
func (w *energyWatch) seed(e frame.KHEnergy, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cur == nil {
		w.cur, w.at = &e, at
	}
}

// observe takes one read and returns the fields whose reset it confirms.
func (w *energyWatch) observe(e frame.KHEnergy, at time.Time) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cur == nil {
		w.cur, w.at = &e, at
		return nil
	}
	if w.pending == nil {
		w.pending = map[string]bool{}
	}
	var resets []string
	for _, f := range energyFields {
		cur, got := f.get(w.cur), *f.get(&e)
		switch {
		case got >= *cur:
			*cur = got
			delete(w.pending, f.name)
		case w.pending[f.name]: // lower twice in a row: a real reset
			*cur = got
			delete(w.pending, f.name)
			resets = append(resets, f.name)
		default: // lower once: held until confirmed
			w.pending[f.name] = true
		}
	}
	w.at = at
	return resets
}

// seedBMS sets the BMS pair's baseline from the last stored snapshot. It
// is not reported: the pair stays null until a snapshot arrives.
func (w *energyWatch) seedBMS(in, out uint32) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.bms == nil {
		w.bms = &[...]bmsCounter{{val: in}, {val: out}}
	}
}

// observeBMS takes one snapshot's BMS pair and returns the fields whose
// reset it confirms.
func (w *energyWatch) observeBMS(in, out uint32, at time.Time) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bmsAt = at
	if w.bms == nil {
		w.bms = &[...]bmsCounter{{val: in}, {val: out}}
		return nil
	}
	var resets []string
	for i, got := range [...]uint32{in, out} {
		c := &w.bms[i]
		switch {
		case got >= c.val:
			*c = bmsCounter{val: got}
		case c.lowAt.IsZero():
			c.lowAt = at
		case at.Sub(c.lowAt) >= bmsConfirmAfter:
			*c = bmsCounter{val: got}
			resets = append(resets, bmsFields[i])
		}
	}
	return resets
}

// energy is the API view (kWh, one decimal).
func (w *energyWatch) energy() api.Energy {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := api.Energy{Sources: map[string]string{}}
	if !w.bmsAt.IsZero() {
		at := w.bmsAt
		out.BMSAsOf = &at
		for i, dst := range [...]**float64{&out.BMSChargeKWh, &out.BMSDischargeKWh} {
			v := float64(w.bms[i].val) / 10
			*dst = &v
			out.Sources[bmsFields[i]] = "bms"
		}
	}
	if w.cur == nil {
		return out
	}
	at := w.at
	out.AsOf = &at
	set := map[string]**float64{
		"grid_export_kwh": &out.GridExportKWh, "grid_import_kwh": &out.GridImportKWh, "pv_kwh": &out.PVKWh,
		"battery_charge_kwh": &out.BatteryChargeKWh, "battery_discharge_kwh": &out.BatteryDischargeKWh,
		"load_kwh": &out.LoadKWh, "output_kwh": &out.OutputKWh,
	}
	for _, f := range energyFields {
		v := float64(*f.get(w.cur)) / 10
		*set[f.name] = &v
		out.Sources[f.name] = "register"
	}
	return out
}

// snapshotEnergy is the counters for an SSE snapshot (nil until any is
// read).
func (h *handle) snapshotEnergy() *api.Energy {
	e := h.energy.energy()
	if e.AsOf == nil && e.BMSAsOf == nil {
		return nil
	}
	return &e
}

// seedEnergy loads the previous run's last energy readings as the
// baseline (a reset across a restart is then caught too).
func (h *handle) seedEnergy() {
	h.seedBMSEnergy()
	regs, err := h.st.RegistersRange(frame.KHEnergyAddr, frame.KHEnergyAddr+frame.KHEnergyCount-1)
	if err != nil || len(regs) < frame.KHEnergyCount {
		return
	}
	vals := make([]uint16, frame.KHEnergyCount)
	for i := range vals {
		vals[i] = regs[frame.KHEnergyAddr+i]
	}
	e, err := frame.ParseKHEnergy(vals)
	if err != nil {
		return
	}
	_, at, ok, err := h.st.RegisterRead(frame.KHEnergyAddr)
	if err != nil || !ok {
		return
	}
	h.energy.seed(e, at)
}

// seedBMSEnergy takes the BMS pair's baseline from the newest stored
// battery snapshot.
func (h *handle) seedBMSEnergy() {
	p, ok, err := h.st.LatestPayload(frame.KindSnap61)
	if err != nil || !ok {
		return
	}
	if s, err := frame.ParseSnap61(p); err == nil && s.HasEnergy {
		h.energy.seedBMS(s.EnergyIn, s.EnergyOut)
	}
}
