package api

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"foxesslocal/internal/frame"
	"foxesslocal/internal/fwstore"
)

const pathFirmware = "/api/v1/firmware"

// TestFirmwareFiles (owner, 2026-12-01): the firmware files the cloud
// asked the inverter to install are kept; an expert lists and
// downloads them (under the cloud's file name), an installer deletes
// them; a standard token sees none of it, an unknown id is 404.
func TestFirmwareFiles(t *testing.T) {
	h := newHarness(t)
	img := bytes.Repeat([]byte{0x5a, 0x01}, 600)
	done := make(chan fwstore.Info, 1)
	fs := fwstore.New(t.TempDir(), time.Now,
		fwstore.WithFetch(func(context.Context, string, int64) ([]byte, error) { return img, nil }),
		fwstore.WithDone(func(i fwstore.Info) { done <- i }))
	h.srv.firmware = fs
	go fs.Run(t.Context())
	fs.Enqueue(frame.FwTask{
		MCU: "M", Filename: "K10_Master_V1.73.bin", URL: "https://example.invalid/f?taskId=1",
		Size: len(img), CRC: int(frame.CRC16(img)),
	})
	saved := <-done

	if rec := h.do(t, httpGet, pathFirmware, RoleStandard, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("standard list: %d", rec.Code)
	}
	var list struct {
		Items []fwstore.Info `json:"items"`
	}
	decode(t, h.do(t, httpGet, pathFirmware, RoleExpert, nil), &list)
	if len(list.Items) != 1 || list.Items[0].Status != fwstore.StatusSaved || list.Items[0].Component != "master" {
		t.Fatalf("list %+v", list)
	}
	if strings.Contains(h.do(t, httpGet, pathFirmware, RoleExpert, nil).Body.String(), "example.invalid") {
		t.Error("the list carries the task's address")
	}
	rec := h.do(t, httpGet, pathFirmware+"/"+saved.ID, RoleExpert, nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), img) ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="K10_Master_V1.73.bin"` {
		t.Fatalf("download: %d %q (%d bytes)", rec.Code, rec.Header().Get("Content-Disposition"), rec.Body.Len())
	}
	if rec := h.do(t, httpGet, pathFirmware+"/..%2Fetc", RoleExpert, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", rec.Code)
	}
	if rec := h.do(t, httpDelete, pathFirmware+"/"+saved.ID, RoleExpert, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expert delete: %d", rec.Code)
	}
	if rec := h.do(t, httpDelete, pathFirmware+"/"+saved.ID, RoleInstaller, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(t, httpGet, pathFirmware+"/"+saved.ID, RoleExpert, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete: %d", rec.Code)
	}
}
