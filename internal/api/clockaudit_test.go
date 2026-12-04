package api

import (
	"encoding/json"
	"testing"
	"time"

	"foxesslocal/internal/siteclock"
)

// TestAuditClockKeeping (owner, 2026-12-04): the automatic clock
// corrections and holds are in Activity, source clock-sync: a
// correction allowed and confirmed, a failed one not applied, a hold
// held. Rows written before (plain "clock: …" text) read the same way.
func TestAuditClockKeeping(t *testing.T) {
	h := newHarness(t)
	t0 := testBase.Add(-time.Hour)
	h.st.RecordAudit(t0, AuditKindClock, "clock: the inverter's was 3 min ahead of Australia/Melbourne time (drift); set to 2026-12-04 13:00:00")
	h.st.RecordAudit(t0.Add(time.Minute), AuditKindClock, "clock: the inverter's clock is 52 s ahead of Australia/Melbourne time: not corrected while this machine's clock is not synchronised")
	for i, e := range []siteclock.Event{
		{Kind: siteclock.EventHeld, Summary: "not known to be synchronised (no NTP)"},
		{Kind: siteclock.EventCorrected, Summary: "set to 2026-12-04 13:50:00"},
		{Kind: siteclock.EventFailed, Summary: "setting it failed: budget", Err: "budget"},
	} {
		h.st.RecordAudit(t0.Add(time.Duration(2+i)*time.Minute), AuditKindClock, ClockAuditDetail(e))
	}
	h.st.Flush()

	get := func(q string) []auditEntryBody {
		t.Helper()
		rr := h.do(t, httpGet, "/api/v1/audit"+q, RoleStandard, nil)
		var body struct {
			Items []auditEntryBody `json:"items"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %v (%s)", q, err, rr.Body.String())
		}
		return body.Items
	}
	items := get("")
	want := []struct{ action, confirmed, summary string }{
		{auditActionAllow, confirmedNo, "setting it failed: budget"},
		{auditActionAllow, confirmedYes, "set to 2026-12-04 13:50:00"},
		{auditActionHold, confirmedNotApplicable, "not known to be synchronised (no NTP)"},
		{auditActionHold, confirmedNotApplicable, "the inverter's clock is 52 s ahead of Australia/Melbourne time: not corrected while this machine's clock is not synchronised"},
		{auditActionAllow, confirmedUnknown, "the inverter's was 3 min ahead of Australia/Melbourne time (drift); set to 2026-12-04 13:00:00"},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d entries, want %d: %+v", len(items), len(want), items)
	}
	for i, w := range want {
		e := items[i]
		if e.Source != AuditSourceClock || e.SourceRole != nil || e.Action != w.action || e.Confirmed != w.confirmed || e.Summary != w.summary {
			t.Errorf("entry %d: %+v, want %+v", i, e, w)
		}
	}
	if got := get("?action=hold"); len(got) != 2 {
		t.Errorf("action=hold: %d entries, want 2", len(got))
	}
	if got := get("?source=" + AuditSourceClock); len(got) != len(want) {
		t.Errorf("source=%s: %d entries, want %d", AuditSourceClock, len(got), len(want))
	}
	if got := get("?source=tok-standard"); len(got) != 0 {
		t.Errorf("another source shows the clock's rows: %+v", got)
	}
}
