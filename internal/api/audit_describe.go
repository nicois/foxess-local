package api

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"foxesslocal/internal/compat"
	"foxesslocal/internal/frame"
	"foxesslocal/internal/store"
)

// auditOperation is the spec's AuditOperation: what a cloud message
// attempted, as stable codes the UI words (and translates). Value is
// the decoded value where it is known (a clock time, a setting), or the
// register range when the target is plain "registers".
type auditOperation struct {
	Kind   string  `json:"kind"`
	Target string  `json:"target"`
	Value  *string `json:"value"`
}

// AuditOperation kinds.
const (
	opRead  = "read"
	opWrite = "write"
	opOther = "other"
)

// Operation targets: the compat feature names where one covers the area
// (compat.Feature*), else these.
const (
	targetImportLimit    = "import_limit"
	targetExportLimit    = "export_limit"
	targetSettings       = "settings"
	targetScheduleEnable = "schedule_enable"
	targetScheduleGroups = "schedule_groups"
	targetModel          = "model"
	targetDeviceStatus   = "device_status"
	targetRegisters      = "registers"
	targetHandshake      = "handshake"
	targetStatusQuery    = "status_query"
	targetFwTask         = "firmware_task"
	targetFwPush         = "firmware_push"
	targetUnknown        = "unknown"
)

// regArea is one named register area (profile §5): a request that lies
// wholly in [lo, hi] is about target.
type regArea struct {
	lo, hi int
	target string
}

// regAreas is checked in order: the single settings before the block
// that holds them (a read of 41007 ×40 is the settings block, a write
// of 41007 ×2 the battery currents).
var regAreas = []regArea{
	{40000, 40005, compat.FeatureClock}, // year, month, day, hour, minute, second
	{41000, 41000, compat.FeatureWorkMode},
	{41007, 41008, compat.FeatureBatteryCurrents},
	{41015, 41015, compat.FeatureEPSMode},
	{41016, 41016, compat.FeaturePowerLimit},
	{41021, 41022, targetImportLimit},
	{41023, 41024, targetExportLimit},
	{41029, 41029, compat.FeatureMeterCompensation},
	{41200, 41201, compat.FeaturePortLimits},
	{41001, 41299, targetSettings},
	{48000, 48009, targetScheduleEnable},
	{48010, 48089, compat.FeatureSchedule},
	{57000, 57399, targetScheduleGroups},
	{15000, 15099, targetSettings},
	{53000, 53499, targetSettings},
	{30000, 30099, targetModel},
	{31000, 31099, compat.FeatureLiveValues},
	{11000, 11104, compat.FeatureLiveValues},
	{10110, 10137, targetDeviceStatus},
}

// describeOperation names what one s2c frame attempted.
func describeOperation(rec *store.FrameRecord) auditOperation {
	mb, err := frame.ParseModbus(rec.Payload)
	if err != nil {
		return describeOther(rec)
	}
	op := auditOperation{Kind: opWrite, Target: targetRegisters}
	count := mb.Count
	switch mb.Fn {
	case fn03, fn04:
		op.Kind = opRead
	case fn06:
		count = 1
	}
	for _, a := range regAreas {
		if mb.Addr >= a.lo && mb.Addr+max(count, 1)-1 <= a.hi {
			op.Target = a.target
			break
		}
	}
	if op.Target == targetRegisters {
		op.Value = new(regRange(mb.Addr, count))
		return op
	}
	if op.Kind == opWrite {
		if v, ok := writtenValue(op.Target, mb); ok {
			op.Value = &v
		}
	}
	return op
}

// describeOther names a non-Modbus frame.
func describeOther(rec *store.FrameRecord) auditOperation {
	op := auditOperation{Kind: opOther, Target: targetUnknown}
	// the other kinds are told apart by their payload
	//exhaustive:ignore
	switch rec.Class {
	case frame.KindBootstrapResp:
		op.Target = targetHandshake
	case frame.KindSerialQuery:
		op.Target = targetStatusQuery
	default:
		if t, ok := frame.ParseFwTask(rec.Payload); ok {
			op.Target = targetFwTask
			op.Value = new(t.Filename + " (" + frame.FwMCUName(t.MCU) + ")")
		} else if m, ok := frame.ParseFwMeta(rec.Payload); ok {
			op.Target = targetFwPush
			op.Value = &m.Name
		}
	}
	return op
}

// regRange is "a" or "a–b".
func regRange(addr, count int) string {
	if count <= 1 {
		return strconv.Itoa(addr)
	}
	return strconv.Itoa(addr) + "–" + strconv.Itoa(addr+count-1)
}

// writtenValue decodes the value a write sets, for the targets whose
// encoding is known (profile §5); ok is false otherwise.
func writtenValue(target string, mb frame.Modbus) (string, bool) {
	regs := writtenRegs(mb)
	switch {
	case len(regs) == 0:
		return "", false
	case target == compat.FeatureClock && len(regs) >= 6:
		return fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", regs[0], regs[1], regs[2], regs[3], regs[4], regs[5]), true
	case target == compat.FeatureWorkMode:
		if regs[0] == 1 {
			return workModeFeedIn, true
		}
		return workModeSelfUse, true
	case target == compat.FeatureMeterCompensation:
		return strconv.Itoa(int16Value(regs[0])) + " W", true
	case (target == targetImportLimit || target == targetExportLimit) && mb.Fn == fn10 && len(regs) >= 2:
		return strconv.Itoa(regs[0]<<16|regs[1]) + " W", true
	case target == targetScheduleEnable:
		if regs[0] == 0 {
			return "off", true
		}
		return "on", true
	}
	return "", false
}

// writtenRegs is the register values a write carries.
func writtenRegs(mb frame.Modbus) []int {
	if mb.Fn == fn06 {
		return []int{mb.Value}
	}
	const regBytes = 2
	out := make([]int, 0, len(mb.Data)/regBytes)
	for i := 0; i+1 < len(mb.Data); i += regBytes {
		out = append(out, int(binary.BigEndian.Uint16(mb.Data[i:])))
	}
	return out
}

// Policy codes (the spec's AuditPolicy): the rule that decided a cloud
// message.
const (
	policyTelemetryOnly = "telemetry_only"
	policyFull          = "full"
	policyFullHold      = "full_hold"
	policyWindow        = "window"
	policyOff           = "off"
	policyUnknown       = "unknown"
)

// policyCode maps a policy verdict text (internal/policy) to its code;
// nil when there is none.
func policyCode(reason string) *string {
	var c string
	switch {
	case reason == "":
		return nil
	case strings.HasPrefix(reason, "mode:telemetry_only"):
		c = policyTelemetryOnly
	case strings.HasPrefix(reason, "mode:full hold:"):
		c = policyFullHold
	case strings.HasPrefix(reason, "mode:full"):
		c = policyFull
	case strings.HasPrefix(reason, "maintenance-window"):
		c = policyWindow
	case strings.HasPrefix(reason, "off-mode"):
		c = policyOff
	default:
		c = policyUnknown
	}
	return &c
}
