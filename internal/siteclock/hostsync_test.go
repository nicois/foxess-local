package siteclock

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestHostSync (owner, 2026-12-04): the service's sandbox
// (ProtectClock=yes) blocks adjtimex, even the read-only call, so the
// host's clock looked unsynchronised on every install and the inverter's
// was never corrected. systemd-timesyncd's flag file says so first; the
// kernel's NTP state is the fallback (chrony, or no sandbox); when
// neither can tell, the reason says why.
func TestHostSync(t *testing.T) {
	dir := t.TempDir()
	flag := filepath.Join(dir, "synchronized")
	blocked := func() (bool, error) { return false, syscall.EPERM }
	kernel := func(ok bool) func() (bool, error) { return func() (bool, error) { return ok, nil } }

	if ok, why := hostSync(flag, blocked); ok || !strings.Contains(why, "operation not permitted") || !strings.Contains(why, flag) {
		t.Fatalf("no flag, adjtimex blocked: %v %q", ok, why)
	}
	if ok, why := hostSync(flag, kernel(true)); !ok || why != "" {
		t.Fatalf("kernel synced: %v %q", ok, why)
	}
	if ok, why := hostSync(flag, kernel(false)); ok || !strings.Contains(why, "not synchronised") {
		t.Fatalf("kernel unsynced: %v %q", ok, why)
	}
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, why := hostSync(flag, blocked); !ok || why != "" {
		t.Fatalf("timesyncd's flag, adjtimex blocked: %v %q", ok, why)
	}
	if ok, _ := hostSync(flag, func() (bool, error) { return false, errors.New("never asked") }); !ok {
		t.Fatal("the flag decides first")
	}
}
