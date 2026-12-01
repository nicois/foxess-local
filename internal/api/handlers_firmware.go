package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"foxesslocal/internal/fwstore"
)

// auditKindFirmware is the audit kind of a firmware file download or
// delete.
const auditKindFirmware = "firmware-file"

// WithFirmware offers the kept firmware files (owner, 2026-12-01; D-035).
func WithFirmware(f *fwstore.Store) ServerOption {
	return func(s *Server) { s.firmware = f }
}

func (s *Server) firmwareRoutes(mux *http.ServeMux) {
	s.handle(mux, "GET /api/v1/firmware", s.protect(RoleExpert, s.handleFirmwareList))
	s.handle(mux, "GET /api/v1/firmware/{id}", s.protect(RoleExpert, s.handleFirmwareGet))
	s.handle(mux, "DELETE /api/v1/firmware/{id}", s.protect(RoleInstaller, s.handleFirmwareDelete))
}

// handleFirmwareList is GET /firmware (spec listFirmware, expert).
func (s *Server) handleFirmwareList(w http.ResponseWriter, _ *http.Request, _ Token) {
	items := []fwstore.Info{}
	if s.firmware != nil {
		list, err := s.firmware.List()
		if err != nil {
			s.internal(w, err)
			return
		}
		items = list
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleFirmwareGet is GET /firmware/{id} (spec getFirmware, expert):
// the file, byte-exact, under the cloud's file name.
func (s *Server) handleFirmwareGet(w http.ResponseWriter, r *http.Request, tk Token) {
	id := r.PathValue("id")
	if s.firmware == nil {
		writeNotFound(w, "no such firmware file")
		return
	}
	f, info, err := s.firmware.Open(id)
	if err != nil {
		if errors.Is(err, fwstore.ErrNotFound) {
			writeNotFound(w, "no such firmware file")
			return
		}
		s.internal(w, err)
		return
	}
	defer func() { _ = f.Close() }()
	s.st.RecordAudit(s.clock(), auditKindFirmware, fmt.Sprintf("firmware %s (%s) downloaded by %s", info.Filename, id, tk.Name))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(info.Size))
	w.Header().Set("Content-Disposition", `attachment; filename="`+info.DownloadName()+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// handleFirmwareDelete is DELETE /firmware/{id} (spec deleteFirmware,
// installer); 409 while it is downloading.
func (s *Server) handleFirmwareDelete(w http.ResponseWriter, r *http.Request, tk Token) {
	id := r.PathValue("id")
	s.deleteKept(w, deleteSpec{
		what: "firmware file", auditKind: auditKindFirmware, busyTitle: "Still downloading",
		notFound: fwstore.ErrNotFound, busy: fwstore.ErrBusy,
	}, s.firmware != nil, func() error { return s.firmware.Delete(id) }, id, tk)
}
