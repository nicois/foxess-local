package api

import (
	"net/http"
	"testing"
	"time"

	"foxesslocal/internal/fullcharge"
)

// TestFullChargesGet (owner, 2026-11-29): GET /battery/full-charges
// lists the recorded full charges, oldest first (read-only); an unknown
// charge-in is null.
func TestFullChargesGet(t *testing.T) {
	h := newHarness(t)
	var empty struct {
		FullCharges []any `json:"full_charges"`
	}
	decode(t, h.do(t, httpGet, "/api/v1/battery/full-charges", RoleReadOnly, nil), &empty)
	if empty.FullCharges == nil || len(empty.FullCharges) != 0 {
		t.Fatalf("empty: %+v", empty)
	}
	ep := fullcharge.Episode{
		Start: testBase, End: testBase.Add(40 * time.Minute), Snapshots: 9,
		RemainFirst: 985, RemainLast: 990, RemainMax: 992, ChargeIn: -1,
	}
	if err := h.st.RecordFullCharge(ep); err != nil {
		t.Fatal(err)
	}
	var b struct {
		FullCharges []struct {
			Start          time.Time `json:"start"`
			End            time.Time `json:"end"`
			Snapshots      int       `json:"snapshots"`
			RemainingFirst int       `json:"remaining_first"`
			RemainingLast  int       `json:"remaining_last"`
			RemainingMax   int       `json:"remaining_max"`
			ChargeIn       *int      `json:"charge_in"`
		} `json:"full_charges"`
	}
	rr := h.do(t, httpGet, "/api/v1/battery/full-charges", RoleReadOnly, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	decode(t, rr, &b)
	if len(b.FullCharges) != 1 {
		t.Fatalf("%+v", b)
	}
	if f := b.FullCharges[0]; !f.Start.Equal(testBase) || f.Snapshots != 9 || f.RemainingFirst != 985 ||
		f.RemainingLast != 990 || f.RemainingMax != 992 || f.ChargeIn != nil {
		t.Fatalf("%+v", f)
	}
}
