package framesvc

import (
	"encoding/binary"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

// snap61Payload is a 626 B snap61 carrying the SoC (tag 1905 [6:8]) and
// the BMS SoC in 0.1 % (tag 1908 [4:6]), little-endian, in their TLV
// slots (profile §4).
func snap61Payload(socPct, bmsDeci uint16) []byte {
	const tlvBase, stride = 40, 12
	p := make([]byte, 626)
	put := func(slot int, tag uint16, off int, v uint16) {
		e := tlvBase + slot*stride
		binary.BigEndian.PutUint16(p[e:], tag)
		binary.LittleEndian.PutUint16(p[e+2+off:], v)
	}
	put(16, 0x1905, 6, socPct)
	put(19, 0x1908, 4, bmsDeci)
	put(18, 0x1907, 0, 685)   // remaining charge
	put(20, 0x1879, 0, 28053) // lifetime charge in
	put(20, 0x1879, 4, 27001) // and out
	put(8, 0x187a, 0, 10930)  // lifetime energy in, 76466 as u32
	put(8, 0x187a, 2, 1)
	put(8, 0x187a, 4, 6307) // and out, 71843
	put(8, 0x187a, 6, 1)
	return p
}

// TestObserverBMSSoc (profile §4 1908, 2026-11-20): an inverter snap61
// carrying the BMS's 0.1 % SoC is observed as EventBMSSoc (the SoC
// estimate anchors to it), stamped with its arrival; one whose tag
// disagrees with its whole-percent SoC is not. The BMS's energy totals
// (187a) do not depend on that: every snapshot carrying them is observed
// as EventBMSEnergy (2027-01-02).
func TestObserverBMSSoc(t *testing.T) {
	r := newRigBase(t, fullPosture())
	col := &evCollector{}
	r.newService(WithObserver(col.add))
	devSnap61 := [4]byte{0x61, 0x00, 0x00, 0x00}

	synctest.Test(t, func(t *testing.T) {
		upRelayEnd, upCloudEnd := chanpipePair(t)
		fl := r.startFlow(t, cloudPort, upRelayEnd, upCloudEnd)
		_, err := fl.client.Write(regFrames(t))
		require.NoError(t, err)
		r.rec.waitOpens(t, 1)
		cloud := cloudTrio(t)
		_, err = upCloudEnd.Write(cloud)
		require.NoError(t, err)
		require.Equal(t, cloud, readExact(t, fl.client, len(cloud)))

		bad := mkFrame(t, startC2S, devSnap61, fnData, snap61Payload(68, 679))
		good := mkFrame(t, startC2S, devSnap61, fnData, snap61Payload(67, 679))
		_, err = fl.client.Write(append(bad, good...))
		require.NoError(t, err)
		en := col.wait(t, EventBMSEnergy)
		require.Equal(t, uint32(76466), en.BMSEnergyIn)
		require.Equal(t, uint32(71843), en.BMSEnergyOut)
		require.False(t, en.TS.IsZero())
		ev := col.wait(t, EventBMSSoc)
		require.Equal(t, 679, ev.BMSSocDeciPct)
		require.False(t, ev.TS.IsZero())
		// and the charge figures the full-charge record takes (2026-11-29)
		require.Equal(t, 685, ev.BMSRemain)
		require.True(t, ev.BMSHasIn)
		require.Equal(t, uint16(28053), ev.BMSChargeIn)
		// and out, which the SoC estimate's full mode counts with (2026-12-01)
		require.Equal(t, uint16(27001), ev.BMSChargeOut)

		r.endFlow(t, fl, upCloudEnd, int64(len(regFrames(t))+len(bad)+len(good)))
	})
	n := map[string]int{}
	for _, k := range col.kinds() {
		n[k]++
	}
	require.Equal(t, 1, n[EventBMSSoc], "only the snapshot whose tags agree")
	require.Equal(t, 2, n[EventBMSEnergy], "both snapshots")
}
