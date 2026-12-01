package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The full-read-only role (owner, 2026-12-01): a token that reads
// everything an installer can read and writes nothing — for an assistant
// or a support session. Reads are the GET operations and the non-GET
// operations the spec marks x-full-read-only (register reads, the
// device scan, a problem report); every other operation is refused with
// 403 insufficient_role.

// TestFullReadOnlyRouteSweep walks every spec operation as a
// full-read-only token.
func TestFullReadOnlyRouteSweep(t *testing.T) {
	for key, op := range loadSpec(t) {
		method, path, _ := strings.Cut(key, " ")
		if path == "/events" {
			continue // a stream: TestFullReadOnlyEvents
		}
		h := newHarness(t)
		mintFullRead(t, h)
		url := "/api/v1" + wildcard.ReplaceAllString(path, "x")
		rr := h.do(t, method, url, RoleFullReadOnly, nil)
		read := method == http.MethodGet || op.FullRead
		switch {
		case read && (rr.Code == http.StatusUnauthorized || rr.Code == http.StatusForbidden):
			t.Errorf("%s: a read, got %d (%s)", key, rr.Code, rr.Body)
		case !read:
			p := checkProblem(t, rr, http.StatusForbidden, "insufficient_role")
			if p.TokenRole != string(RoleFullReadOnly) {
				t.Errorf("%s: token_role %q", key, p.TokenRole)
			}
		}
	}
}

// TestFullReadOnlySeesInstallerReads: what an installer sees, it sees —
// the cloud's frame decisions in the audit, the raw messages, the
// tokens, the notification URLs.
func TestFullReadOnlySeesInstallerReads(t *testing.T) {
	h := newHarness(t)
	mintFullRead(t, h)
	var audit struct {
		CloudHidden bool `json:"cloud_hidden"`
	}
	decode(t, h.do(t, httpGet, "/api/v1/audit", RoleFullReadOnly, nil), &audit)
	if audit.CloudHidden {
		t.Error("the audit hides the cloud's decisions from a full-read-only token")
	}
	for _, p := range []string{"/api/v1/messages", pathConfigTokens, pathSetup, pathDeviceScan} {
		if rr := h.do(t, httpGet, p, RoleFullReadOnly, nil); rr.Code == http.StatusForbidden || rr.Code == http.StatusUnauthorized {
			t.Errorf("GET %s: %d", p, rr.Code)
		}
	}
	rr := h.do(t, httpPost, "/api/v1/registers/read", RoleFullReadOnly, map[string]int{"fn": 3, jsonFieldAddr: 31000, jsonFieldCount: 1})
	if rr.Code != http.StatusOK {
		t.Errorf("register read: %d %s", rr.Code, rr.Body)
	}
}

// TestFullReadOnlySetupNotWritable: the setup view tells the UI the
// caller cannot finish setup (the wizard is not offered).
func TestFullReadOnlySetupNotWritable(t *testing.T) {
	h := newHarness(t)
	mintFullRead(t, h)
	withSettings(t, h)
	var v struct {
		Writable bool `json:"writable"`
	}
	decode(t, h.do(t, httpGet, pathSetup, RoleFullReadOnly, nil), &v)
	if v.Writable {
		t.Error("full-read-only: writable")
	}
	decode(t, h.do(t, httpGet, pathSetup, RoleInstaller, nil), &v)
	if !v.Writable {
		t.Error("installer: not writable")
	}
}

// TestFullReadOnlyEvents: the event stream is a read.
func TestFullReadOnlyEvents(t *testing.T) {
	h := newHarness(t)
	mintFullRead(t, h)
	c := h.connectSSE(t, map[string]string{headerAuth: "Bearer " + h.tokens[RoleFullReadOnly]})
	c.close()
	if c.status() != http.StatusOK {
		t.Fatalf("SSE start %d", c.status())
	}
}

// TestFullReadOnlyMintable: an installer can create one; it is listed
// with its role.
func TestFullReadOnlyMintable(t *testing.T) {
	h := newHarness(t)
	rr := h.do(t, httpPost, pathConfigTokens, RoleInstaller, map[string]string{jsonFieldName: "assistant", "role": string(RoleFullReadOnly)})
	if rr.Code != http.StatusCreated && rr.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	if !slices.ContainsFunc(h.tok.List(), func(tk Token) bool { return tk.Name == "assistant" && tk.Role == RoleFullReadOnly }) {
		t.Fatal("not listed")
	}
}

func mintFullRead(t *testing.T, h *harness) {
	t.Helper()
	_, plaintext, err := h.tok.Create("tok-full-read-only", RoleFullReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	h.tokens[RoleFullReadOnly] = plaintext
}
