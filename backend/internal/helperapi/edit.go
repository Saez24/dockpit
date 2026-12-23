// Container edit operations (spec docs/specs/container-edit.md §3).
package helperapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// maxEditResponse bounds inspect and preview responses (spec §3).
const maxEditResponse = 1 << 20

// editErrorBody is the error response of the edit routes.
type editErrorBody struct {
	Error      string                 `json:"error"`
	Violations []dockeredit.Violation `json:"violations,omitempty"`
	// State is the blocking state of container_not_stopped (remove only).
	State string `json:"state,omitempty"`
	// Status, Code and PullRef detail update_unsupported, check_stale and
	// image_missing of an update preview.
	Status  string `json:"status,omitempty"`
	Code    string `json:"code,omitempty"`
	PullRef string `json:"pullRef,omitempty"`
}

// elevated returns the actor and the grant hash of a valid elevation grant,
// or writes 403 with an audit record. Edit routes need the grant even to
// read, because inspect returns env values and labels.
func (s *Server) elevated(w http.ResponseWriter, r *http.Request, op string) (string, [sha256.Size]byte, bool) {
	return s.checkElevation(w, r, op, s.elevations.use)
}

// checkElevation is [Server.elevated] with the grant read by read: use
// extends the grant, peek does not (polling).
func (s *Server) checkElevation(w http.ResponseWriter, r *http.Request, op string, read func(string, time.Time) string) (string, [sha256.Size]byte, bool) {
	token := bearer(r)
	user := read(token, time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: opKind(op), Outcome: "denied", ContainerID: r.PathValue("id")})
		http.Error(w, "elevation required", http.StatusForbidden)
		return "", [sha256.Size]byte{}, false
	}
	return user, sha256.Sum256([]byte(token)), true
}

// opKind is the audit kind of an operation: create for the create
// operations, remove for remove_preview, remove_start and remove, empty for
// edit (RM-13).
func opKind(op string) string {
	switch {
	case strings.HasPrefix(op, "create_"):
		return dockeredit.KindCreate
	case op == "remove", strings.HasPrefix(op, "remove_"):
		return dockeredit.KindRemove
	case strings.HasPrefix(op, "update_"):
		return dockeredit.KindUpdate
	}
	return ""
}

// editAudit bounds ev and passes it to the EditAudit sink (A4). ev is a
// copy; Bound never touches the caller's slices or maps.
func (s *Server) editAudit(ev dockeredit.AuditEvent) {
	if s.EditAudit != nil {
		ev.Bound()
		s.EditAudit(ev)
	}
}

// handleEditInspect serves GET /v1/docker/containers/{id}/edit.
func (s *Server) handleEditInspect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user, _, ok := s.elevated(w, r, "inspect")
	if !ok {
		return
	}
	res, err := s.Edit.Inspect(r.Context(), user, id)
	ev := dockeredit.AuditEvent{Operation: "inspect", User: user, ContainerID: id, Outcome: "success"}
	if err != nil {
		ev.Outcome = "invalid"
		s.editAudit(ev)
		s.editError(w, r, err, &ev)
		return
	}
	ev.Name = res.Name
	for _, v := range res.Violations {
		ev.Codes = append(ev.Codes, v.Code)
	}
	// Not bound here: editAudit and writeEditResult bound their own copies.
	s.editAudit(ev)
	writeEditResult(w, r, http.StatusOK, res, &ev)
}

// handleEditPreview serves POST /v1/docker/containers/{id}/edit/preview.
func (s *Server) handleEditPreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user, grant, ok := s.elevated(w, r, "preview")
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	req, err := dockeredit.DecodePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxPreviewBody+1))
	if err != nil {
		s.editAudit(dockeredit.AuditEvent{Operation: "preview", Outcome: "invalid", User: user, ContainerID: id})
		writeEdit(w, http.StatusBadRequest, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return
	}
	res, ev, err := s.Edit.Preview(r.Context(), user, grant, id, req)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.editError(w, r, err, ev)
		return
	}
	writeEditResult(w, r, http.StatusOK, res, ev)
}

// handleEditApply serves POST /v1/docker/containers/{id}/edit/apply. The
// elevation grant is checked (elevations.use) before the nonce is touched;
// the nonce is then bound to the hash of this very token (F-2b).
func (s *Server) handleEditApply(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user, grant, ok := s.elevated(w, r, "apply_start")
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		s.editAudit(dockeredit.AuditEvent{Operation: "apply_start", Outcome: "invalid", User: user, ContainerID: id})
		writeEdit(w, http.StatusBadRequest, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return
	}
	jobID, ev, err := s.Edit.Apply(r.Context(), user, grant, id, req)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.editError(w, r, err, ev)
		return
	}
	writeEditResult(w, r, http.StatusAccepted, EditJob{JobID: jobID}, ev)
}

// handleUpdatePreview serves POST
// /v1/docker/containers/{id}/update/preview (container-update spec §7.1).
func (s *Server) handleUpdatePreview(w http.ResponseWriter, r *http.Request) {
	const op = "update_preview"
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user, grant, ok := s.elevated(w, r, op)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	req, err := dockeredit.DecodeUpdatePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxUpdatePreviewBody+1))
	if err != nil {
		s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindUpdate, Outcome: "invalid", User: user, ContainerID: id})
		writeEdit(w, http.StatusBadRequest, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return
	}
	res, ev, err := s.Edit.UpdatePreview(r.Context(), user, grant, id, req)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.editError(w, r, err, ev)
		return
	}
	writeEditResult(w, r, http.StatusOK, res, ev)
}

// handleUpdateApply serves POST /v1/docker/containers/{id}/update/apply. As
// for edit, the grant is checked before the nonce is touched.
func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	const op = "update_apply_start"
	id := r.PathValue("id")
	if !dockerFullID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	user, grant, ok := s.elevated(w, r, op)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	req, err := dockeredit.DecodeUpdateApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxUpdateApplyBody+1))
	if err != nil {
		s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindUpdate, Outcome: "invalid", User: user, ContainerID: id})
		writeEdit(w, http.StatusBadRequest, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return
	}
	jobID, ev, err := s.Edit.UpdateApply(r.Context(), user, grant, id, req)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.editError(w, r, err, ev)
		return
	}
	writeEditResult(w, r, http.StatusAccepted, EditJob{JobID: jobID}, ev)
}

// handleCreatePreview serves POST /v1/docker/containers/create/preview
// (container-create spec §4.1).
func (s *Server) handleCreatePreview(w http.ResponseWriter, r *http.Request) {
	const op = "create_preview"
	user, grant, ok := s.elevated(w, r, op)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	req, err := dockeredit.DecodeCreatePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxPreviewBody+1))
	if err != nil {
		s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindCreate, Outcome: "invalid", User: user})
		writeEdit(w, http.StatusBadRequest, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return
	}
	res, ev, err := s.Edit.CreatePreview(r.Context(), user, grant, req)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.editError(w, r, err, ev)
		return
	}
	writeEditResult(w, r, http.StatusOK, res, ev)
}

// handleCreateApply serves POST /v1/docker/containers/create/apply. As for
// edit, the grant is checked before the nonce is touched (F-2b). The body
// has no duplicateOf: dockpitd never forwards it (S-1).
func (s *Server) handleCreateApply(w http.ResponseWriter, r *http.Request) {
	const op = "create_apply_start"
	user, grant, ok := s.elevated(w, r, op)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		s.editAudit(dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindCreate, Outcome: "invalid", User: user})
		writeEdit(w, http.StatusBadRequest, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return
	}
	jobID, ev, err := s.Edit.CreateApply(r.Context(), user, grant, req)
	if ev != nil {
		s.editAudit(*ev)
	}
	if err != nil {
		s.editError(w, r, err, ev)
		return
	}
	writeEditResult(w, r, http.StatusAccepted, EditJob{JobID: jobID}, ev)
}

// handleEditStatus serves GET /v1/docker/edit-jobs/{jobId}; only the user
// who started the job sees it. The grant is read with peek(), so polling
// never extends it (IP-1, CU-11).
func (s *Server) handleEditStatus(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.checkElevation(w, r, "status", s.elevations.peek)
	if !ok {
		return
	}
	st, err := s.Edit.Status(user, r.PathValue("jobId"))
	if err != nil {
		s.editError(w, r, err, nil)
		return
	}
	writeEdit(w, http.StatusOK, st)
}

// editError maps a classified edit error to status and fixed code. Details
// go to the helper log only.
func (s *Server) editError(w http.ResponseWriter, r *http.Request, err error, ev *dockeredit.AuditEvent) {
	var e *dockeredit.Error
	if !errors.As(err, &e) {
		log.Printf("edit: %v", err)
		writeEdit(w, http.StatusInternalServerError, editErrorBody{Error: "internal"})
		return
	}
	if e.Err != nil {
		log.Printf("edit %s: %v", e.Code, e.Err)
	}
	body := editErrorBody{Error: e.Code, Violations: e.Violations, Status: e.Status, Code: e.CheckCode, PullRef: e.PullRef}
	status := http.StatusUnprocessableEntity
	switch e.Code {
	case dockeredit.ErrCodeNotFound:
		status = http.StatusNotFound
	case dockeredit.ErrCodeConflict, dockeredit.ErrCodePortInUse, dockeredit.ErrCodeBusy, dockeredit.ErrCodeCheckStale,
		dockeredit.ErrCodeAckRequired:
		status = http.StatusConflict
	case dockeredit.ErrCodeDenied:
		status = http.StatusForbidden
	case dockeredit.ErrCodeRateLimited, dockeredit.ErrCodeTooManyNonces:
		w.Header().Set("Retry-After", "2")
		status = http.StatusTooManyRequests
	case dockeredit.ErrCodeNoChanges:
		body = editErrorBody{Error: dockeredit.ErrCodeInvalid, Violations: []dockeredit.Violation{{Code: dockeredit.ErrCodeNoChanges}}}
	}
	writeEditResult(w, r, status, body, ev)
}

// writeEditResult sends optional structured audit metadata on the internal socket.
func writeEditResult(w http.ResponseWriter, r *http.Request, status int, v any, ev *dockeredit.AuditEvent) {
	if ev == nil || r.Header.Get(editAuditHeader) != "1" {
		writeEdit(w, status, v)
		return
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) > maxEditResponse {
		writeEdit(w, http.StatusInternalServerError, editErrorBody{Error: "internal"})
		return
	}
	// A bounded event encodes to at most MaxAuditEventBytes (A3), so the
	// envelope stays below 2*maxEditResponse and the fallback below is
	// only reached if encoding fails.
	bounded := *ev
	bounded.Bound()
	envelope, err := json.Marshal(editEnvelope{Result: b, Audit: &bounded})
	if err != nil || len(envelope) > 2*maxEditResponse {
		// The helper already audited the operation. Keep its original result.
		writeEditJSON(w, status, b)
		return
	}
	writeEditJSON(w, status, envelope)
}

// writeEdit writes JSON with Cache-Control: no-store; responses above 1 MiB
// are refused.
func writeEdit(w http.ResponseWriter, status int, v any) {

	b, err := json.Marshal(v)
	if err != nil || len(b) > maxEditResponse {
		log.Printf("edit response not sent: %d bytes, %v", len(b), err)
		status, b = http.StatusInternalServerError, []byte(`{"error":"internal"}`)
	}
	writeEditJSON(w, status, b)
}

func writeEditJSON(w http.ResponseWriter, status int, b []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b) // the client may have gone
}
