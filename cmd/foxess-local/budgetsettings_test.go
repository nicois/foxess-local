package main

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"foxesslocal/internal/api"
	"foxesslocal/internal/config"
	"foxesslocal/internal/gateway"
	"foxesslocal/internal/settings"
	"foxesslocal/internal/store"
)

// TestBudgetFollowsSettings (owner, 2026-12-01): the gateway takes the
// write budget's burst and recharge from the settings at start, and
// again whenever an expert changes them (published as a write-budget
// config event); the per-setting overrides keep their own rate.
func TestBudgetFollowsSettings(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	b := 4
	cfg := &config.Config{Writes: config.Writes{Burst: &b, PerSetting: map[string]int{"schedule": 30}}}
	set, fwd, err := buildSettings(st, cfg, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := budgetOptions(cfg.Writes)
	if err != nil {
		t.Fatal(err)
	}
	h := &handle{cfg: cfg, clk: time.Now, st: st, fwd: fwd, set: set, bus: api.NewBus()}
	h.gw = gateway.New(nil, time.Now, opts...)
	h.followBudgetSettings()
	if s := h.gw.Budget()[gateway.KindWorkMode]; s.Limit != 4 || s.Recharge != 6*time.Minute {
		t.Fatalf("at start: %+v", s)
	}
	sub := h.bus.Subscribe()
	defer sub.Close()
	if err := set.Set(settings.KeyWriteRecharge, "60", "expert"); err != nil {
		t.Fatal(err)
	}
	if s := h.gw.Budget()[gateway.KindWorkMode]; s.Limit != 4 || s.Recharge != time.Minute {
		t.Fatalf("after the change: %+v", s)
	}
	if s := h.gw.Budget()[gateway.KindSchedule]; s.Limit != 30 || s.Recharge != 2*time.Minute {
		t.Fatalf("the override: %+v", s)
	}
	if !budgetEvent(sub) {
		t.Fatal("no write-budget config event")
	}
	// another setting: the budget is unchanged, nothing published
	if err := set.Set(settings.KeyWriteDelay, "120", "expert"); err != nil {
		t.Fatal(err)
	}
	if budgetEvent(sub) {
		t.Fatal("a write-budget event without a budget change")
	}
}

// budgetEvent reports whether a write-budget config event is waiting.
func budgetEvent(sub *api.Subscription) bool {
	select {
	case ev := <-sub.Events():
		ce, ok := ev.Data.(api.ConfigEvent)
		return ok && slices.Contains(ce.Changed, api.SectionWriteBudget)
	default:
		return false
	}
}
