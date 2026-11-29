package api

import (
	"net/http"
	"time"
)

// FullChargeView is one recorded full charge (owner, 2026-11-29): the
// BMS's remaining charge (snap61 1907) at its first, last and highest
// snapshot at 100 %, in the unit of its lifetime counters (≈ 0.1 % of
// nominal capacity; profile §4), and the charge that went in meanwhile
// (null: unknown).
type FullChargeView struct {
	Start          time.Time `json:"start"`
	End            time.Time `json:"end"`
	Snapshots      int       `json:"snapshots"`
	RemainingFirst int       `json:"remaining_first"`
	RemainingLast  int       `json:"remaining_last"`
	RemainingMax   int       `json:"remaining_max"`
	ChargeIn       *int      `json:"charge_in"`
}

// handleFullCharges lists the recorded full charges, oldest first.
func (s *Server) handleFullCharges(w http.ResponseWriter, _ *http.Request, _ Token) {
	eps, err := s.st.FullCharges()
	if err != nil {
		s.internal(w, err)
		return
	}
	out := make([]FullChargeView, len(eps))
	for i, ep := range eps {
		out[i] = FullChargeView{
			Start: ep.Start.UTC(), End: ep.End.UTC(), Snapshots: ep.Snapshots,
			RemainingFirst: ep.RemainFirst, RemainingLast: ep.RemainLast, RemainingMax: ep.RemainMax,
		}
		if ep.ChargeIn >= 0 {
			in := ep.ChargeIn
			out[i].ChargeIn = &in
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"full_charges": out})
}
