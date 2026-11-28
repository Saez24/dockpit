// Single container removal (docs/specs/container-remove.md §4).
package helperapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// removeAuditHeader carries the bounded end event of a successful remove to
// dockpitd: the answer is 204 without a body (spec §10), so the envelope of
// the other edit routes cannot be used. The value is base64url (no
// padding) of the JSON event; it is sent only when the request asked for
// audit metadata (editAuditHeader).
const removeAuditHeader = "X-Dockpit-Edit-Audit-Event"

// maxRemoveAuditHeader bounds the encoded header value; a bounded event
// encodes to at most MaxAuditEventBytes.
const maxRemoveAuditHeader = 64 << 10

// removeUnavailable answers 503 remove_unavailable when the edit module is
// off (RM-1). It runs before any body, gate or nonce is touched.
func (s *Server) removeUnavailable(w http.ResponseWriter, op, user, id string) bool {
	if s.Edit != nil {
		return false
	}
	log.Printf("%s: edit module off; container %q not removed", op, id)
	s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindRemove, Outcome: "unavailable", User: user, ContainerID: id})
	writeEdit(w, http.StatusServiceUnavailable, editErrorBody{Error: dockeredit.ErrCodeRemoveUnavailable})
	return true
}

// handleRemovePreview serves POST /v1/docker/containers/{id}/remove/preview
// (spec §5.1). The body must be empty.
func (s *Server) handleRemovePreview(w http.ResponseWriter, r *http.Request) {
	const op = "remove_preview"
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user, grant, ok := s.elevated(w, r, op)
	if !ok || s.removeUnavailable(w, op, user, id) {
		return
	}
	if !emptyBody(w, r) {
		s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindRemove, Outcome: "invalid", User: user, ContainerID: id})
		writeEdit(w, http.StatusBadRequest, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return
	}
	res, ev, err := s.Edit.RemovePreview(r.Context(), user, grant, id)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.removeError(w, r, err, ev)
		return
	}
	writeEditResult(w, r, http.StatusOK, res, ev)
}

// emptyBody reports whether the request has no body, reading at most one
// byte.
func emptyBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > 0 {
		return false
	}
	var b [1]byte
	n, _ := io.ReadFull(http.MaxBytesReader(w, r.Body, 1), b[:])
	return n == 0
}

// handleRemove serves POST /v1/docker/containers/{id}/remove (spec §6.3).
// The grant is checked before the nonce is touched (F-2b); 204 without a
// body on success.
func (s *Server) handleRemove(w http.ResponseWriter, r *http.Request) {
	const op = "remove"
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user, grant, ok := s.elevated(w, r, op)
	if !ok || s.removeUnavailable(w, op, user, id) {
		return
	}
	invalid := func(status int) {
		s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindRemove, Outcome: "invalid", User: user, ContainerID: id})
		writeEdit(w, status, editErrorBody{Error: dockeredit.ErrCodeInvalid})
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		invalid(http.StatusUnsupportedMediaType)
		return
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		invalid(http.StatusBadRequest)
		return
	}
	ev, err := s.Edit.Remove(r.Context(), user, grant, id, req)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.removeError(w, r, err, ev)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if ev != nil && r.Header.Get(editAuditHeader) == "1" {
		if v, ok := encodeRemoveAudit(*ev); ok {
			h.Set(removeAuditHeader, v)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// encodeRemoveAudit returns the removeAuditHeader value of ev: the bounded
// event as base64url JSON, at most maxRemoveAuditHeader bytes.
func encodeRemoveAudit(ev dockeredit.AuditEvent) (string, bool) {
	ev.Bound()
	b, err := json.Marshal(ev)
	if err != nil || base64.RawURLEncoding.EncodedLen(len(b)) > maxRemoveAuditHeader {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(b), true
}

// removeStatus is the fixed status of every remove error code (spec §9);
// codes outside it are a programming error and answer 500 internal.
var removeStatus = map[string]int{
	dockeredit.ErrCodeInvalid:           http.StatusBadRequest,
	dockeredit.ErrCodeDenied:            http.StatusForbidden,
	dockeredit.ErrCodeNotFound:          http.StatusNotFound,
	dockeredit.ErrCodeNotStopped:        http.StatusConflict,
	dockeredit.ErrCodeEditInProgress:    http.StatusConflict,
	dockeredit.ErrCodeBusy:              http.StatusConflict,
	dockeredit.ErrCodeConflict:          http.StatusConflict,
	dockeredit.ErrCodeRemoveRefused:     http.StatusUnprocessableEntity,
	dockeredit.ErrCodeRemoveUnsupported: http.StatusUnprocessableEntity,
	dockeredit.ErrCodeRateLimited:       http.StatusTooManyRequests,
	dockeredit.ErrCodeTooManyNonces:     http.StatusTooManyRequests,
	dockeredit.ErrCodeDockerError:       http.StatusBadGateway,
	dockeredit.ErrCodeDockerUnavailable: http.StatusServiceUnavailable,
	dockeredit.ErrCodeRemoveUnavailable: http.StatusServiceUnavailable,
	dockeredit.ErrCodeRemoveTimeout:     http.StatusGatewayTimeout,
}

// removeError maps a classified remove error to its fixed status and code.
// Details go to the helper log only. busy and the rate limits carry
// Retry-After: 2; state and violations are sent only with their code.
func (s *Server) removeError(w http.ResponseWriter, r *http.Request, err error, ev *dockeredit.AuditEvent) {
	var e *dockeredit.Error
	status, known := 0, false
	if errors.As(err, &e) {
		status, known = removeStatus[e.Code]
	}
	if !known {
		log.Printf("remove: %v", err)
		writeEditResult(w, r, http.StatusInternalServerError, editErrorBody{Error: "internal"}, ev)
		return
	}
	if e.Err != nil {
		log.Printf("remove %s: %v", e.Code, e.Err)
	}
	body := editErrorBody{Error: e.Code}
	switch e.Code {
	case dockeredit.ErrCodeNotStopped:
		body.State = e.State
	case dockeredit.ErrCodeRemoveRefused:
		body.Violations = e.Violations
	case dockeredit.ErrCodeBusy, dockeredit.ErrCodeRateLimited, dockeredit.ErrCodeTooManyNonces:
		w.Header().Set("Retry-After", "2")
	}
	writeEditResult(w, r, status, body, ev)
}
