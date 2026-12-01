package api

import (
	"testing"

	"foxesslocal/internal/compat"
	"foxesslocal/internal/frame"
	"foxesslocal/internal/store"
)

// readPdu is a read request PDU (unit 1) of fn 0x03 or 0x04.
func readPdu(fn byte, addr, count int) []byte {
	return append([]byte{0x01, fn}, append(u16BE(addr), u16BE(count)...)...)
}

// TestDescribeOperation (owner, 2026-12-02): each Activity entry names
// the operation the cloud attempted — what it reads or changes, and the
// value where it is decoded — not just a register address.
func TestDescribeOperation(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		name  string
		class frame.Kind
		pdu   []byte
		want  auditOperation
	}{
		{
			"clock write", classMbWrite, fn10Pdu(40000, []int{2026, 12, 2, 6, 42, 34}),
			auditOperation{Kind: opWrite, Target: compat.FeatureClock, Value: str("2026-12-02 06:42:34")},
		},
		{"clock read", classMbread, readPdu(0x03, 40000, 6), auditOperation{Kind: opRead, Target: compat.FeatureClock}},
		{
			"work mode", classMbWrite, fn06Pdu(41000, 1),
			auditOperation{Kind: opWrite, Target: compat.FeatureWorkMode, Value: str("feed-in")},
		},
		{
			"meter comp", classMbWrite, fn06Pdu(41029, 0xFFCE),
			auditOperation{Kind: opWrite, Target: compat.FeatureMeterCompensation, Value: str("-50 W")},
		},
		{
			"export limit", classMbWrite, fn10Pdu(41023, []int{0, 5000}),
			auditOperation{Kind: opWrite, Target: targetExportLimit, Value: str("5000 W")},
		},
		{
			"schedule disabled", classMbWrite, fn10Pdu(48000, []int{0, 0, 0, 0, 0, 0, 0, 0, 0, 0}),
			auditOperation{Kind: opWrite, Target: targetScheduleEnable, Value: str("off")},
		},
		{"schedule read", classMbread, readPdu(0x03, 48010, 80), auditOperation{Kind: opRead, Target: compat.FeatureSchedule}},
		{"group params", classMbread, readPdu(0x03, 57050, 50), auditOperation{Kind: opRead, Target: targetScheduleGroups}},
		{"settings block", classMbread, readPdu(0x03, 41007, 40), auditOperation{Kind: opRead, Target: targetSettings}},
		{"status block", classMbread, readPdu(0x04, 10110, 28), auditOperation{Kind: opRead, Target: targetDeviceStatus}},
		{
			"unknown regs", classMbread, readPdu(0x03, 40006, 20),
			auditOperation{Kind: opRead, Target: targetRegisters, Value: str("40006–40025")},
		},
		{
			"one unknown reg", classMbWrite, fn06Pdu(43210, 7),
			auditOperation{Kind: opWrite, Target: targetRegisters, Value: str("43210")},
		},
		{"handshake", frame.KindBootstrapResp, []byte{0x00}, auditOperation{Kind: opOther, Target: targetHandshake}},
		{"status query", frame.KindSerialQuery, []byte{0x00}, auditOperation{Kind: opOther, Target: targetStatusQuery}},
		{"unknown", classOther, []byte{0x00}, auditOperation{Kind: opOther, Target: targetUnknown}},
	}
	for _, c := range cases {
		got := describeOperation(&store.FrameRecord{Class: c.class, Payload: c.pdu})
		if got.Kind != c.want.Kind || got.Target != c.want.Target || deref(got.Value) != deref(c.want.Value) {
			t.Errorf("%s: got %s/%s/%q, want %s/%s/%q", c.name,
				got.Kind, got.Target, deref(got.Value), c.want.Kind, c.want.Target, deref(c.want.Value))
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// TestPolicyCode: the verdict text maps to the rule that decided.
func TestPolicyCode(t *testing.T) {
	for reason, want := range map[string]string{
		"mode:telemetry_only deny:kind=mbwrite fn=0x10 addr=40000 count=6": policyTelemetryOnly,
		"mode:telemetry_only read:kind=mbread fn=0x03 addr=40000 count=6":  "telemetry_only",
		"mode:full hold:kind=other (not a kind…)":                          policyFullHold,
		"mode:full":           "full",
		"maintenance-window":  "window",
		"off-mode: no s2c":    "off",
		"mode:unknown deny:x": policyUnknown,
		"":                    "",
	} {
		got := policyCode(reason)
		if deref(got) != deref(nilIfEmpty(want)) {
			t.Errorf("%q: got %q, want %q", reason, deref(got), want)
		}
	}
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// TestSummarizeInputRead: an fn04 read is summarised like an fn03 one
// (it was the bare class "mbread").
func TestSummarizeInputRead(t *testing.T) {
	got := summarizeFrame(&store.FrameRecord{Class: classMbread, Payload: readPdu(0x04, 10110, 28)})
	if got != "read (addr=10110 x28)" {
		t.Fatalf("got %q", got)
	}
}
