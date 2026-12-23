// The job "Alle aktualisieren" (docs/specs/updates-registry-settings.md §7,
// §8).
package helperapi

import (
	"crypto/sha256"
	"errors"
	"log"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/Saez24/dockpit/internal/updateall"
)

const updateAllPath = "/v1/docker/updates/all"

// updateAllJob answers prepare, apply and cancel.
type updateAllJob struct {
	JobID string `json:"jobId"`
}

func (s *Server) registerUpdateAllRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+updateAllPath+"/prepare", s.handleUpdateAllPrepare)
	mux.HandleFunc("POST "+updateAllPath+"/apply", s.handleUpdateAllApply)
	mux.HandleFunc("GET "+updateAllPath, s.handleUpdateAllStatus)
	mux.HandleFunc("GET "+updateAllPath+"/{jobId}", s.handleUpdateAllStatus)
	mux.HandleFunc("POST "+updateAllPath+"/{jobId}/cancel", s.handleUpdateAllCancel)
}

// updateAllElevated checks the grant. Reading the status uses peek, so polling
// keeps no Verwaltungszugriff open; every change extends it.
func (s *Server) updateAllElevated(w http.ResponseWriter, r *http.Request, op string,
	grant func(string, time.Time) string) (string, [sha256.Size]byte, bool) {
	token := bearer(r)
	user := grant(token, time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.updateAllAudit(updateall.AuditEvent{Operation: op, Outcome: "denied"})
		http.Error(w, "elevation required", http.StatusForbidden)
		return "", [sha256.Size]byte{}, false
	}
	return user, sha256.Sum256([]byte(token)), true
}

func (s *Server) updateAllAudit(ev updateall.AuditEvent) {
	if s.UpdateAllAudit != nil {
		s.UpdateAllAudit(ev)
	}
}

// emptyBody refuses a request that carries a body.
func (s *Server) emptyBody(w http.ResponseWriter, r *http.Request, op, user string) bool {
	if r.ContentLength == 0 && len(r.TransferEncoding) == 0 {
		return true
	}
	s.updateAllAudit(updateall.AuditEvent{Operation: op, Outcome: "invalid", User: user})
	writeEdit(w, http.StatusBadRequest, updateErrorBody{Error: updateall.CodeInvalidInput})
	return false
}

func (s *Server) handleUpdateAllPrepare(w http.ResponseWriter, r *http.Request) {
	user, grant, ok := s.updateAllElevated(w, r, updateall.OpPrepare, s.elevations.use)
	if !ok || !s.emptyBody(w, r, updateall.OpPrepare, user) {
		return
	}
	id, err := s.UpdateAll.Prepare(r.Context(), user, grant)
	if err != nil {
		updateAllError(w, err)
		return
	}
	writeEdit(w, http.StatusAccepted, updateAllJob{JobID: id})
}

func (s *Server) handleUpdateAllApply(w http.ResponseWriter, r *http.Request) {
	user, grant, ok := s.updateAllElevated(w, r, updateall.OpStart, s.elevations.use)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	req, err := updateall.DecodeApply(http.MaxBytesReader(w, r.Body, updateall.MaxApplyBody+1))
	if err != nil {
		s.updateAllAudit(updateall.AuditEvent{Operation: updateall.OpStart, Outcome: "invalid", User: user})
		writeEdit(w, http.StatusBadRequest, updateErrorBody{Error: updateall.CodeInvalidInput})
		return
	}
	id, err := s.UpdateAll.Apply(user, grant, req)
	if err != nil {
		updateAllError(w, err)
		return
	}
	writeEdit(w, http.StatusAccepted, updateAllJob{JobID: id})
}

// handleUpdateAllStatus serves the run of the path, without one the current
// run, so that every admin finds it.
func (s *Server) handleUpdateAllStatus(w http.ResponseWriter, r *http.Request) {
	user, grant, ok := s.updateAllElevated(w, r, "update_all_status", s.elevations.peek)
	if !ok {
		return
	}
	id := r.PathValue("jobId")
	if id != "" && !updateall.ValidJobID(id) {
		writeEdit(w, http.StatusNotFound, updateErrorBody{Error: updateall.CodeNotFound})
		return
	}
	st, err := s.UpdateAll.Status(user, grant, id)
	if err != nil {
		updateAllError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, st)
}

func (s *Server) handleUpdateAllCancel(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.updateAllElevated(w, r, updateall.OpCancel, s.elevations.use)
	if !ok || !s.emptyBody(w, r, updateall.OpCancel, user) {
		return
	}
	id := r.PathValue("jobId")
	if !updateall.ValidJobID(id) {
		writeEdit(w, http.StatusNotFound, updateErrorBody{Error: updateall.CodeNotFound})
		return
	}
	if err := s.UpdateAll.Cancel(user, id); err != nil {
		updateAllError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, updateAllJob{JobID: id})
}

// updateAllError writes a classified refusal; details go to the log only.
func updateAllError(w http.ResponseWriter, err error) {
	var e *updateall.Error
	if !errors.As(err, &e) {
		log.Printf("update all: %v", err)
		writeEdit(w, http.StatusInternalServerError, updateErrorBody{Error: "internal"})
		return
	}
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	writeEdit(w, e.Status, updateErrorBody{Error: e.Code})
}
