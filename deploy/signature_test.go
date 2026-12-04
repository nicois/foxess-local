package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sigEnv is a dist with an empty signature file (as publish.sh leaves
// it for the signer) and a fake verifier: verify.sh exits with the next
// code from codes (one per call; the last repeats).
func sigEnv(t *testing.T, codes ...string) (dist, verifier string) {
	t.Helper()
	dir := t.TempDir()
	dist = filepath.Join(dir, "dist")
	if err := os.Mkdir(dist, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dist, "SHA256SUMS.minisig"), "")
	write(t, filepath.Join(dir, "codes"), strings.Join(codes, "\n")+"\n")
	verifier = filepath.Join(dir, "verify.sh")
	write(t, verifier, `#!/usr/bin/env bash
c="$(dirname "$0")/codes"
code="$(head -1 "$c")"
[ "$(wc -l <"$c")" -gt 1 ] && sed -i 1d "$c"
exit "$code"
`)
	if err := os.Chmod(verifier, 0o700); err != nil { //nolint:gosec // G302: the fake verifier must run
		t.Fatal(err)
	}
	return dist, verifier
}

// aSig stands in for a signature file's contents.
const aSig = "sig"

// runSig runs a snippet with signature.sh sourced, the fake verifier and
// no settle delay.
func runSig(t *testing.T, verifier, script string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", "-c", ". ./signature.sh; "+script) //nolint:gosec // G204: the test's own snippet
	cmd.Env = append(os.Environ(), "SIG_VERIFY="+verifier, "SIG_SETTLE=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestSignatureState (owner, 2026-12-04): publish.sh takes a signature
// whenever it lands — before CI is done as well as after the prompt. An
// empty file is no signature yet; one that verifies is taken; one that
// fails is given a second look (minisign may still be writing it) before
// it counts as bad.
func TestSignatureState(t *testing.T) {
	for _, c := range []struct {
		name, content string
		codes         []string
		want          string
	}{
		{"none yet", "", []string{"1"}, "none"},
		{"verifies", aSig, []string{"0"}, "ok"},
		{"still being written", aSig, []string{"1", "0"}, "ok"},
		{"does not verify", aSig, []string{"1"}, "bad"},
	} {
		dist, v := sigEnv(t, c.codes...)
		write(t, filepath.Join(dist, "SHA256SUMS.minisig"), c.content)
		out, err := runSig(t, v, "sig_state "+dist)
		if err != nil || strings.TrimSpace(out) != c.want {
			t.Errorf("%s: %q (%v), want %s", c.name, out, err, c.want)
		}
	}
}

// TestSignaturePoll: sig_poll reports a verified signature once (an
// early one is acknowledged as it lands, not again at every poll), and
// discards one that does not verify — emptied in place, so the signer
// can write the next — and asks for a new one instead of failing the
// release.
func TestSignaturePoll(t *testing.T) {
	dist, v := sigEnv(t, "0")
	write(t, filepath.Join(dist, "SHA256SUMS.minisig"), aSig)
	out, err := runSig(t, v, "sig_poll "+dist+" v0.7.0-rc.3 && sig_poll "+dist+" v0.7.0-rc.3 && echo both")
	if err != nil || strings.Count(out, "signature received") != 1 || !strings.Contains(out, "both") {
		t.Fatalf("verified: %q (%v)", out, err)
	}

	dist, v = sigEnv(t, "1")
	sig := filepath.Join(dist, "SHA256SUMS.minisig")
	write(t, sig, aSig)
	if err := os.Chmod(sig, 0o666); err != nil { //nolint:gosec // G302: publish.sh's mode for the signer's file
		t.Fatal(err)
	}
	out, err = runSig(t, v, "sig_poll "+dist+" v0.7.0-rc.3")
	if err == nil || !strings.Contains(out, "make sign VERSION=v0.7.0-rc.3") {
		t.Fatalf("bad: %q (%v), want a refusal asking to sign again", out, err)
	}
	fi, err := os.Stat(sig)
	if err != nil || fi.Size() != 0 || fi.Mode().Perm() != 0o666 {
		t.Fatalf("bad signature not emptied in place: %v %v", fi, err)
	}

	dist, v = sigEnv(t, "0")
	if out, err := runSig(t, v, "sig_poll "+dist+" v0.7.0-rc.3"); err == nil || out != "" {
		t.Fatalf("none: %q (%v), want a quiet not-yet", out, err)
	}
}
