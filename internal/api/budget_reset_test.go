package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"foxesslocal/internal/gateway"
)

// TestWriteBudgetReset (owner, 2026-12-01): an expert refills every
// setting's write budget at once (POST /write-budget/reset); it is in
// the change log, and a standard token may not.
func TestWriteBudgetReset(t *testing.T) {
	h := newHarness(t)
	gateway.WithWriteBudget(2, time.Hour)(h.gw)
	writeUntilRefused(t, h)

	if rr := h.do(t, httpPost, "/api/v1/write-budget/reset", RoleStandard, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("standard: %d, want 403", rr.Code)
	}
	rr := h.do(t, httpPost, "/api/v1/write-budget/reset", RoleExpert, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("expert: %d %s", rr.Code, rr.Body)
	}
	var body struct {
		WriteBudget map[string]WriteBudget `json:"write_budget"`
	}
	decode(t, rr, &body)
	if b := body.WriteBudget["work_mode"]; b.Remaining != 2 || b.NextFreeAt != nil || b.RechargeS != 1800 {
		t.Fatalf("after reset: %+v", b)
	}
	var log struct {
		Items []struct {
			Source  string `json:"source"`
			Summary string `json:"summary"`
		} `json:"items"`
	}
	decode(t, h.do(t, httpGet, "/api/v1/audit?limit=5", RoleExpert, nil), &log)
	if len(log.Items) == 0 || log.Items[0].Source != "tok-expert" || !strings.Contains(log.Items[0].Summary, "write budget reset") {
		t.Fatalf("change log %+v, want the reset first", log.Items)
	}
}
