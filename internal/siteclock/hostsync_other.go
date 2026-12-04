//go:build !linux

package siteclock

// kernelSynced is not known off Linux (development builds): true.
func kernelSynced() (bool, error) { return true, nil }
