package gateway

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The write budget is a token bucket per setting (owner, 2026-12-01):
// up to Burst writes back to back, one more allowed every Recharge. Both
// are settings (applied live), and an expert can refill every bucket at
// once (ResetWriteBudget).

func submitWorkMode1(gw *Gateway) error {
	_, err := gw.Submit(context.Background(), Command{Kind: KindWorkMode, Params: map[Param]int{pMode: 1}})
	return err
}

// spendWorkMode makes n real work-mode writes (the inverter holds 0).
func spendWorkMode(t *testing.T, gw *Gateway, n int) {
	t.Helper()
	for range n {
		writeWorkMode(t, gw)
	}
}

func TestBudgetRechargesOneAtATime(t *testing.T) {
	clk := &vclock{now: fixedNow()}
	gw, _ := newWearGW(t, clk, WithSkipUnchanged(), WithBudgetRate(BudgetRate{Burst: 3, Recharge: 20 * time.Minute}))
	spendWorkMode(t, gw, 3)
	if err := submitWorkMode1(gw); !errors.Is(err, ErrWriteBudget) {
		t.Fatalf("over the burst: %v, want ErrWriteBudget", err)
	}
	b := gw.Budget()[KindWorkMode]
	if b.Limit != 3 || b.Remaining != 0 || b.Recharge != 20*time.Minute || b.Window != time.Hour ||
		b.NextFree == nil || !b.NextFree.Equal(clk.now.Add(20*time.Minute)) {
		t.Fatalf("spent: %+v", b)
	}
	clk.advance(20 * time.Minute)
	if b := gw.Budget()[KindWorkMode]; b.Remaining != 1 {
		t.Fatalf("after one recharge: remaining %d, want 1", b.Remaining)
	}
	writeWorkMode(t, gw)
	if err := submitWorkMode1(gw); !errors.Is(err, ErrWriteBudget) {
		t.Fatalf("the recharged write was spent: %v, want ErrWriteBudget", err)
	}
	clk.advance(time.Hour)
	if b := gw.Budget()[KindWorkMode]; b.Remaining != 3 || b.NextFree != nil {
		t.Fatalf("full again: %+v (never above the burst)", b)
	}
}

func TestSetBudgetRateLive(t *testing.T) {
	clk := &vclock{now: fixedNow()}
	gw, _ := newWearGW(t, clk, WithSkipUnchanged(), WithBudgetRate(BudgetRate{Burst: 2, Recharge: 30 * time.Minute}),
		WithBudgetRateFor(map[CommandKind]BudgetRate{KindSchedule: {Burst: 5, Recharge: 12 * time.Minute}}))
	spendWorkMode(t, gw, 2)
	// a larger burst: the spent writes stay spent, the new room is free
	gw.SetBudgetRate(BudgetRate{Burst: 4, Recharge: 30 * time.Minute})
	if b := gw.Budget()[KindWorkMode]; b.Limit != 4 || b.Remaining != 2 {
		t.Fatalf("burst 4: %+v, want 2 of 4", b)
	}
	// a faster recharge: the two spent writes come back at the new rate
	gw.SetBudgetRate(BudgetRate{Burst: 4, Recharge: 5 * time.Minute})
	clk.advance(5 * time.Minute)
	if b := gw.Budget()[KindWorkMode]; b.Remaining != 3 || b.Recharge != 5*time.Minute {
		t.Fatalf("5-minute recharge: %+v, want 3 of 4", b)
	}
	// a per-setting override keeps its own rate
	if b := gw.Budget()[KindSchedule]; b.Limit != 5 || b.Recharge != 12*time.Minute {
		t.Fatalf("override: %+v", b)
	}
	// burst 0: unbudgeted
	gw.SetBudgetRate(BudgetRate{})
	if _, ok := gw.Budget()[KindWorkMode]; ok {
		t.Fatal("burst 0 still budgets")
	}
	spendWorkMode(t, gw, 6)
}

func TestResetWriteBudget(t *testing.T) {
	clk := &vclock{now: fixedNow()}
	gw, _ := newWearGW(t, clk, WithSkipUnchanged(), WithBudgetRate(BudgetRate{Burst: 2, Recharge: time.Hour}))
	spendWorkMode(t, gw, 2)
	if err := submitWorkMode1(gw); !errors.Is(err, ErrWriteBudget) {
		t.Fatalf("spent: %v", err)
	}
	gw.ResetWriteBudget()
	if b := gw.Budget()[KindWorkMode]; b.Remaining != 2 || b.NextFree != nil {
		t.Fatalf("after reset: %+v, want full", b)
	}
	writeWorkMode(t, gw)
}
