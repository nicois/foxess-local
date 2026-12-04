package siteclock

import (
	"fmt"
	"os"
)

// TimesyncFlag is systemd-timesyncd's mark of a synchronised clock
// (systemd 239 and later): readable by any user, inside the service's
// sandbox too.
const TimesyncFlag = "/run/systemd/timesync/synchronized"

// HostSynced reports whether this machine's clock is synchronised: a
// stick that booted with a 1970 clock and no network yet must never set
// the inverter's.
func HostSynced() bool {
	ok, _ := HostSync()
	return ok
}

// HostSync is HostSynced with the reason when it is not.
func HostSync() (bool, string) { return hostSync(TimesyncFlag, kernelSynced) }

// hostSync decides from timesyncd's flag file, else the kernel's NTP
// state (adjtimex — which the service's sandbox blocks: ProtectClock=yes
// filters every clock syscall, even a read).
func hostSync(flag string, kernel func() (bool, error)) (bool, string) {
	if _, err := os.Stat(flag); err == nil {
		return true, ""
	}
	ok, err := kernel()
	switch {
	case err != nil:
		return false, fmt.Sprintf("cannot tell: no %s (systemd-timesyncd) and the kernel's NTP state is not readable (adjtimex: %v)", flag, err)
	case !ok:
		return false, "the kernel's NTP state says it is not synchronised"
	}
	return true, ""
}
