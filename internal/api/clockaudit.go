package api

import (
	"encoding/json"
	"strings"

	"foxesslocal/internal/siteclock"
	"foxesslocal/internal/store"
)

// The automatic clock keeping's audit rows (siteclock.Syncer; owner,
// 2026-12-04: its corrections and holds are in Activity).
const (
	// AuditKindClock is their audit kind.
	AuditKindClock = "clock"
	// AuditSourceClock is their /audit source (the gateway origin of
	// its writes).
	AuditSourceClock = "clock-sync"
)

// auditActionHold is a held clock correction's /audit action.
const auditActionHold = "hold"

// clockAuditDetail is a clock audit row's detail.
type clockAuditDetail struct {
	Action    string `json:"action"`
	Summary   string `json:"summary"`
	Confirmed string `json:"confirmed"`
}

// ClockAuditDetail is the audit detail for one of the syncer's events.
func ClockAuditDetail(e siteclock.Event) string {
	d := clockAuditDetail{Action: auditActionAllow, Summary: e.Summary, Confirmed: confirmedYes}
	switch e.Kind {
	case siteclock.EventFailed:
		d.Confirmed = confirmedNo
	case siteclock.EventHeld:
		d.Action, d.Confirmed = auditActionHold, confirmedNotApplicable
	case siteclock.EventCorrected:
	}
	b, _ := json.Marshal(d) //nolint:errchkjson // strings only
	return string(b)
}

// parseClockAudit maps a clock audit row to an Activity entry. Rows
// written before 0.7.0-rc.3 are plain text ("clock: …"): a hold says
// "not corrected", a correction's outcome is not recorded.
func parseClockAudit(ev store.AuditEvent) auditEntry {
	e := auditEntry{TS: ev.TS, Source: AuditSourceClock}
	var d clockAuditDetail
	if json.Unmarshal([]byte(ev.Detail), &d) == nil {
		e.Action, e.Summary, e.Confirmed = d.Action, d.Summary, d.Confirmed
		return e
	}
	e.Summary = strings.TrimPrefix(ev.Detail, "clock: ")
	e.Action, e.Confirmed = auditActionAllow, confirmedUnknown
	if strings.Contains(e.Summary, "not corrected") {
		e.Action, e.Confirmed = auditActionHold, confirmedNotApplicable
	}
	return e
}
