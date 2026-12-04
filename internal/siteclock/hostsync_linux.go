//go:build linux

package siteclock

import "golang.org/x/sys/unix"

// kernelSynced is the kernel's NTP state, as timedatectl shows it.
func kernelSynced() (bool, error) {
	var tx unix.Timex
	state, err := unix.Adjtimex(&tx) // modes 0: read only
	if err != nil {
		return false, err
	}
	return state != unix.TIME_ERROR && tx.Status&unix.STA_UNSYNC == 0, nil
}
