package api

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

var editJobID = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// registerEditRoutes applies the elevation gate to every edit operation.
func (s *Server) registerEditRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/docker/containers/{id}/edit", s.editRoute("inspect", s.editInspect))
	mux.Handle("POST /api/docker/containers/{id}/edit/preview", s.editRoute("preview", s.editPreview))
	mux.Handle("POST /api/docker/containers/{id}/edit/apply", s.editRoute("apply_start", s.editApply))
	mux.Handle("GET /api/docker/edit-jobs/{jobId}", s.editRoute("status", s.editStatus))
	// Container update (container-update spec §7.2); its job is read through
	// edit-jobs.
	mux.Handle("POST /api/docker/containers/{id}/update/preview", s.editRoute("update_preview", s.updatePreview))
	mux.Handle("POST /api/docker/containers/{id}/update/apply", s.editRoute("update_apply_start", s.updateApply))
	// "create" is a fixed segment; {id}/start etc. differ in the last
	// segment, {id}/edit/... in the segment count (container-create spec §6.1).
	mux.Handle("POST /api/docker/containers/create/preview", s.editRoute("create_preview", s.createPreview))
	mux.Handle("POST /api/docker/containers/create/apply", s.editRoute("create_apply_start", s.createApply))
	// {id}/remove differs from {id}/start|stop|restart in its last literal
	// segment, {id}/remove/preview from {id}/edit/... in its literal and
	// from create/preview in the segment count (container-remove spec §10).
	mux.Handle("POST /api/docker/containers/{id}/remove/preview", s.editRoute("remove_preview", s.removePreview))
	mux.Handle("POST /api/docker/containers/{id}/remove", s.editRoute("remove", s.removeContainer))
}

// opKind is the audit kind of a web operation: create for the create
// routes, remove for the remove routes, empty for edit (RM-13).
func opKind(op string) string {
	switch {
	case strings.HasPrefix(op, "create_"):
		return dockeredit.KindCreate
	case isRemoveOp(op):
		return dockeredit.KindRemove
	case strings.HasPrefix(op, "update_"):
		return dockeredit.KindUpdate
	}
	return ""
}

type editHandler func(http.ResponseWriter, *http.Request, *dockeredit.AuditEvent) error

// editRoute correlates the web audit event with the request and maps helper errors.
// The polled job status never extends the Verwaltungszugriff (IP-1, CU-11).
func (s *Server) editRoute(op string, handle editHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := dockeredit.AuditEvent{Operation: op, Kind: opKind(op), User: auth.UserFrom(r.Context()), Outcome: "denied"}
		require := s.auth.RequireElevated
		if op == "status" {
			require = s.auth.RequireElevatedNoExtend
		}
		require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ev.Outcome = "success"
			if s.edit == nil && isRemoveOp(op) {
				// RM-13: a fixed code for the remove routes.
				ev.Outcome = "unavailable"
				httpjson.Write(w, http.StatusServiceUnavailable, removeErrorBody{Body: httpjson.Body{
					Error: "remove_unavailable", Message: removeMessages["remove_unavailable"]}})
				return
			}
			if s.edit == nil {
				ev.Outcome = "invalid"
				s.editFailure(w, r, &ev, &helperapi.EditFailure{Status: 404, Code: "edit_unsupported"})
				return
			}
			if err := handle(w, r, &ev); err != nil {
				s.editFailure(w, r, &ev, err)
			}
		})).ServeHTTP(w, r)
		if op != "status" || ev.Outcome == "denied" {
			s.audit.Edit(r, ev)
		}
	})
}

// editTarget resolves a user-facing reference from the container list.
func (s *Server) editTarget(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) bool {
	return s.resolveTarget(r.Context(), w, r, ev)
}

// resolveTarget is editTarget on ctx.
func (s *Server) resolveTarget(ctx context.Context, w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) bool {
	ref := r.PathValue("id")
	if !containerIDRe.MatchString(ref) {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return false
	}
	id, err := s.docker.ResolveID(ctx, ref)
	if err != nil {
		ev.Outcome = "invalid"
		s.dockerError(w, r, err)
		return false
	}
	ev.ContainerID = id
	return true
}

// setEditAudit binds the helper's operation details to the authenticated web
// actor. Lists and counters are copied as received; the audit sink bounds
// them again and saturates the helper's counters ([dockeredit.AuditEvent.Bound]).
func setEditAudit(ev, details *dockeredit.AuditEvent) {
	if details == nil {
		return
	}
	ev.Outcome, ev.JobID, ev.NewID = details.Outcome, details.JobID, details.NewID
	if details.Name != "" {
		ev.Name = details.Name
	}
	if details.Kind != "" {
		ev.Kind = details.Kind
	}
	ev.ImageOld, ev.ImageNew = details.ImageOld, details.ImageNew
	ev.ImageIDOld, ev.ImageIDNew = details.ImageIDOld, details.ImageIDNew
	ev.Paths, ev.Values, ev.Codes = details.Paths, details.Values, details.Codes
	ev.PathsDropped, ev.CodesDropped = details.PathsDropped, details.CodesDropped
	ev.ValuesDropped = details.ValuesDropped
	ev.AdjustmentPaths, ev.AdjustmentsDropped = details.AdjustmentPaths, details.AdjustmentsDropped
	ev.Truncated = details.Truncated
	ev.Ref, ev.RemoteDigest, ev.ImageIDTag = details.Ref, details.RemoteDigest, details.ImageIDTag
	ev.Warnings, ev.ImageFields = details.Warnings, details.ImageFields
	ev.LabelKeys, ev.EnvNames = details.LabelKeys, details.EnvNames
	ev.ChangedFiles = details.ChangedFiles
	if ev.Kind == dockeredit.KindRemove {
		// Remove events carry structured mounts and a fixed note (RM-17).
		ev.Mounts, ev.MountsDropped, ev.Note = details.Mounts, details.MountsDropped, details.Note
	}
}

func (s *Server) editInspect(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !s.editTarget(w, r, ev) {
		return nil
	}
	var out dockeredit.InspectResult
	meta, err := s.edit.InspectEdit(r.Context(), ev.ContainerID, auth.ElevationTokenFrom(r.Context()), &out)
	setEditAudit(ev, meta)
	if err == nil {
		ev.Name = out.Name
		if meta == nil {
			for _, v := range out.Violations {
				ev.Codes = append(ev.Codes, v.Code)
			}
		}
		httpjson.Write(w, http.StatusOK, out)
	}
	return err
}

func (s *Server) editPreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodePreview(largeBody(w, r, dockeredit.MaxPreviewBody+1))
	if err != nil {
		invalidEditBody(w, ev)
		return nil
	}
	if !s.editTarget(w, r, ev) {
		return nil
	}
	var out dockeredit.PreviewResult
	meta, err := s.edit.PreviewEdit(r.Context(), ev.ContainerID, auth.ElevationTokenFrom(r.Context()), req, &out)
	setEditAudit(ev, meta)
	if err == nil {
		if meta == nil {
			// Raw lists from the result; s.audit.Edit bounds them (A2).
			ev.Name = out.ConfirmName
			ev.Values = make(map[string][2]string)
			for _, change := range out.Changes {
				ev.Paths = append(ev.Paths, change.Path)
				if !dockeredit.Sensitive(change.Path) && dockeredit.AuditValue(change) {
					ev.Values[change.Path] = [2]string{change.Old, change.New}
				}
			}
			// Paths only: adjustment values are never audited (S-2).
			ev.AdjustmentPaths, ev.AdjustmentsDropped = dockeredit.AdjustmentAuditPaths(out.Adjustments)
		}
		httpjson.Write(w, http.StatusOK, out)
	}
	return err
}

func (s *Server) editApply(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		invalidEditBody(w, ev)
		return nil
	}
	if !s.editTarget(w, r, ev) {
		return nil
	}
	// The helper consumes the bound nonce before comparing the name.
	var out helperapi.EditJob
	meta, err := s.edit.ApplyEdit(r.Context(), ev.ContainerID, auth.ElevationTokenFrom(r.Context()), req, &out)
	setEditAudit(ev, meta)
	if err == nil {
		if !editJobID.MatchString(out.JobID) {
			return errors.New("invalid helper edit job ID")
		}
		ev.JobID = out.JobID
		httpjson.Write(w, http.StatusAccepted, out)
	}
	return err
}

// updateErrors are the codes only the update routes forward (container-update
// spec §7.3), with their status and message.
var updateErrors = map[string]struct {
	status  int
	message string
}{
	dockeredit.ErrCodeCheckDisabled:     {http.StatusUnprocessableEntity, "Der Update-Check ist ausgeschaltet."},
	dockeredit.ErrCodeUpdateUnsupported: {http.StatusUnprocessableEntity, "Dieser Container kann nicht aktualisiert werden."},
	dockeredit.ErrCodeNoUpdate:          {http.StatusUnprocessableEntity, "Der Container ist bereits aktuell."},
	dockeredit.ErrCodeCheckStale:        {http.StatusConflict, "Die Registry konnte nicht neu abgefragt werden."},
	dockeredit.ErrCodeAckRequired:       {http.StatusConflict, "Nicht alle Warnungen wurden bestätigt."},
}

func publicUpdateError(e *helperapi.EditFailure) (int, string, bool) {
	u, ok := updateErrors[e.Code]
	if ok && u.status == e.Status {
		return u.status, u.message, true
	}
	if e.Code == "invalid_input" && (e.Status == http.StatusBadRequest || e.Status == http.StatusUnprocessableEntity) {
		return e.Status, "Die Eingaben für das Update sind ungültig.", true
	}
	if e.Code == "policy_violation" && e.Status == http.StatusUnprocessableEntity &&
		!slices.ContainsFunc(e.Violations, func(v dockeredit.Violation) bool { return v.Code == dockeredit.CodeComposeManaged }) {
		return e.Status, "Das Update verstößt gegen die Container-Richtlinie.", true
	}
	return 0, "", false
}

// updatePreview forwards a strictly decoded update preview; the helper's
// answer is projected onto the typed result.
func (s *Server) updatePreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeUpdatePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxUpdatePreviewBody+1))
	if err != nil {
		invalidEditBody(w, ev)
		return nil
	}
	if !s.editTarget(w, r, ev) {
		return nil
	}
	var out dockeredit.UpdatePreviewResult
	meta, err := s.edit.PreviewUpdate(r.Context(), ev.ContainerID, auth.ElevationTokenFrom(r.Context()), req, &out)
	setEditAudit(ev, meta)
	if err == nil {
		if err := checkUpdatePreview(&out); err != nil {
			return err
		}
		if meta == nil {
			ev.Name, ev.Ref, ev.RemoteDigest = out.ConfirmName, out.Update.Ref, out.Update.RemoteDigest
			ev.ImageIDOld, ev.ImageIDTag, ev.ImageIDNew = out.Update.OldImageID, out.Update.TagImageID, out.Update.NewImageID
			ev.Warnings = out.Warnings
			if c := out.Impact.Changes; c != nil {
				ev.ChangedFiles = c.Total
			}
		}
		httpjson.Write(w, http.StatusOK, out)
	}
	return err
}

func (s *Server) updateApply(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeUpdateApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxUpdateApplyBody+1))
	if err != nil {
		invalidEditBody(w, ev)
		return nil
	}
	if !s.editTarget(w, r, ev) {
		return nil
	}
	var out helperapi.EditJob
	meta, err := s.edit.ApplyUpdate(r.Context(), ev.ContainerID, auth.ElevationTokenFrom(r.Context()), req, &out)
	setEditAudit(ev, meta)
	if err == nil {
		if !editJobID.MatchString(out.JobID) {
			return errors.New("invalid helper update job ID")
		}
		ev.JobID = out.JobID
		httpjson.Write(w, http.StatusAccepted, out)
	}
	return err
}

// createPreview forwards a strictly decoded create preview as a newly
// serialised typed request. duplicateOf is not part of it (400, S-1).
func (s *Server) createPreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeCreatePreview(largeBody(w, r, dockeredit.MaxPreviewBody+1))
	if err != nil {
		invalidEditBody(w, ev)
		return nil
	}
	ev.Name = req.Spec.Name
	var out dockeredit.CreatePreviewResult
	meta, err := s.edit.PreviewCreate(r.Context(), auth.ElevationTokenFrom(r.Context()), req, &out)
	setEditAudit(ev, meta)
	if err == nil {
		if meta == nil {
			// Raw lists from the result; s.audit.Edit bounds them (A2).
			ev.Name = out.ConfirmName
			ev.Values = make(map[string][2]string)
			for _, change := range out.Changes {
				ev.Paths = append(ev.Paths, change.Path)
				if !dockeredit.Sensitive(change.Path) && dockeredit.AuditValue(change) {
					ev.Values[change.Path] = [2]string{change.Old, change.New}
				}
			}
			ev.AdjustmentPaths, ev.AdjustmentsDropped = dockeredit.AdjustmentAuditPaths(out.Adjustments)
		}
		httpjson.Write(w, http.StatusOK, out)
	}
	return err
}

// createApply forwards the confirmation only. An optional duplicateOf
// (full container ID) is audited as an unverified claim and never sent to
// the helper (S-1).
func (s *Server) createApply(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeCreateApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		invalidEditBody(w, ev)
		return nil
	}
	ev.DuplicateOfClaimed = req.DuplicateOf
	var out helperapi.EditJob
	meta, err := s.edit.ApplyCreate(r.Context(), auth.ElevationTokenFrom(r.Context()), req.Helper(), &out)
	setEditAudit(ev, meta)
	if err == nil {
		if !editJobID.MatchString(out.JobID) {
			return errors.New("invalid helper create job ID")
		}
		ev.JobID = out.JobID
		httpjson.Write(w, http.StatusAccepted, out)
	}
	return err
}

func (s *Server) editStatus(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	id := r.PathValue("jobId")
	if !editJobID.MatchString(id) {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return nil
	}
	ev.JobID = id
	var out dockeredit.JobStatus
	if err := s.edit.EditStatus(r.Context(), id, auth.ElevationTokenFrom(r.Context()), &out); err != nil {
		return err
	}
	if out.JobID != id {
		return errors.New("helper status returned another job ID")
	}
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

func editMediaType(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mt == "application/json" {
		return true
	}
	ev.Outcome = "invalid"
	httpjson.Error(w, http.StatusUnsupportedMediaType, httpjson.CodeUnsupportedMedia)
	return false
}

type editViolation struct {
	Code string `json:"code"`
	Path string `json:"path"`
}

type editErrorBody struct {
	httpjson.Body
	Violations *[]editViolation `json:"violations,omitempty"`
	// Update preview only: the container status of update_unsupported, the
	// code of check_stale and the reference to pull for image_missing.
	Status  string `json:"status,omitempty"`
	Code    string `json:"code,omitempty"`
	PullRef string `json:"pullRef,omitempty"`
}

// update copies the details of an update refusal; anything outside the fixed
// vocabulary is dropped.
func (b *editErrorBody) update(code string, f *helperapi.EditFailure) {
	switch {
	case code == dockeredit.ErrCodeUpdateUnsupported && slices.Contains(updateStatuses, f.ContainerStatus):
		b.Status = f.ContainerStatus
	case code == dockeredit.ErrCodeCheckStale && slices.Contains(checkCodes, f.CheckCode):
		b.Code = f.CheckCode
	case code == dockeredit.ErrCodeImageMissing && dockeredit.ValidImageRef(f.PullRef):
		b.PullRef = f.PullRef
	}
}

var (
	updateStatuses = []string{updatecheck.StatusPinned, updatecheck.StatusLocal, updatecheck.StatusNotAllowed,
		updatecheck.StatusUnsupportedRef, updatecheck.StatusUnmanagedCompose, updatecheck.StatusUnknown, updatecheck.StatusError}
	checkCodes = []string{updatecheck.CodeImageNotFound, updatecheck.CodeRegistryRateLimited, updatecheck.CodeRegistryUnreachable,
		updatecheck.CodeRegistryInsecure, updatecheck.CodeTimeout, updatecheck.CodeCheckFailed, updatecheck.CodeRegistryAuthFailed}
)

func invalidEditBody(w http.ResponseWriter, ev *dockeredit.AuditEvent) {
	ev.Outcome = "invalid"
	violations := []editViolation{}
	httpjson.Write(w, http.StatusBadRequest, editErrorBody{
		Body:       httpjson.Body{Error: httpjson.CodeInvalidInput, Message: "Ungültige JSON-Anfrage oder Größenlimit überschritten."},
		Violations: &violations,
	})
}

// editFailure exposes a fixed public vocabulary and keeps helper payloads out of logs.
func (s *Server) editFailure(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent, err error) {
	if isRemoveOp(ev.Operation) {
		s.removeFailure(w, r, ev, err)
		return
	}
	var failure *helperapi.EditFailure
	ev.Outcome = "invalid"
	if errors.Is(err, helperapi.ErrEditUnavailable) {
		s.log.WarnContext(r.Context(), "edit helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	}
	if !errors.As(err, &failure) {
		s.log.ErrorContext(r.Context(), "edit helper response failed", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return
	}
	status, code, message := publicEditError(ev.Operation, failure)
	switch code {
	case "elevation_required":
		s.auth.RejectElevation(r.Context())
		ev.Outcome = "denied"
	case "compose_managed":
		ev.Outcome = "policy_violation"
	case "denied", "busy", "conflict", "policy_violation":
		ev.Outcome = code
	case dockeredit.ErrCodeCheckStale:
		ev.Outcome = "conflict"
	case "rate_limited", "too_many_confirmations":
		ev.Outcome = "busy"
		w.Header().Set("Retry-After", "2")
	}
	if status == http.StatusBadGateway {
		s.log.WarnContext(r.Context(), "unexpected edit helper status", "status", failure.Status)
	}
	body := editErrorBody{Body: httpjson.Body{Error: httpjson.Code(code), Message: message}}
	if opKind(ev.Operation) == dockeredit.KindUpdate {
		body.update(code, failure)
		if body.Code != "" {
			ev.Codes = append(ev.Codes, body.Code)
		}
	}
	// conflict carries findings only for create (name_in_use since the
	// preview); edit conflicts keep their body without violations.
	if code == "policy_violation" || code == "invalid_input" || code == "port_in_use" || code == "compose_managed" ||
		(code == "conflict" && len(failure.Violations) > 0) {
		violations := make([]editViolation, 0, len(failure.Violations))
		// A3-6: a set instead of slices.Contains keeps this linear; codes
		// are appended in first-seen order, Bound caps them as before.
		seen := make(map[string]struct{}, len(ev.Codes)+len(failure.Violations))
		for _, c := range ev.Codes {
			seen[c] = struct{}{}
		}
		for _, v := range failure.Violations {
			violations = append(violations, editViolation{v.Code, v.Path})
			if _, dup := seen[v.Code]; !dup {
				seen[v.Code] = struct{}{}
				ev.Codes = append(ev.Codes, v.Code)
			}
		}
		body.Violations = &violations
	}
	httpjson.Write(w, status, body)
}

func publicEditError(op string, e *helperapi.EditFailure) (int, string, string) {
	if opKind(op) == dockeredit.KindUpdate {
		if status, message, ok := publicUpdateError(e); ok {
			return status, e.Code, message
		}
	}
	switch {
	case e.Code == "not_found" && e.Status == http.StatusNotFound:
		if op == "status" {
			return e.Status, e.Code, "Vorgang wurde vom Helper abgeschlossen; Ergebnis im Audit-Log"
		}
		return e.Status, e.Code, ""
	case e.Code == "edit_unsupported" && e.Status == http.StatusNotFound:
		return http.StatusServiceUnavailable, e.Code, "Container-Bearbeitung ist im Helper nicht verfügbar."
	case e.Code == "elevation_required" && e.Status == http.StatusForbidden:
		return e.Status, e.Code, ""
	case e.Code == "denied" && e.Status == http.StatusForbidden:
		return e.Status, e.Code, "Die Bestätigung ist ungültig oder abgelaufen."
	case e.Code == "invalid_input" && (e.Status == http.StatusBadRequest || e.Status == http.StatusUnprocessableEntity):
		if opKind(op) == dockeredit.KindCreate {
			return e.Status, e.Code, "Die Eingaben für den neuen Container sind ungültig."
		}
		return e.Status, e.Code, "Die Eingaben für die Container-Bearbeitung sind ungültig."
	case e.Code == "policy_violation" && e.Status == http.StatusUnprocessableEntity:
		for _, v := range e.Violations {
			if v.Code == dockeredit.CodeComposeManaged {
				return e.Status, "compose_managed", "Dieser Container wird von Docker Compose verwaltet."
			}
		}
		if opKind(op) == dockeredit.KindCreate {
			return e.Status, e.Code, "Der neue Container verstößt gegen die Container-Richtlinie."
		}
		return e.Status, e.Code, "Die Bearbeitung verstößt gegen die Container-Richtlinie."
	case e.Status == http.StatusConflict && (e.Code == "conflict" || e.Code == "busy" || e.Code == "port_in_use"),
		e.Status == http.StatusTooManyRequests && (e.Code == "rate_limited" || e.Code == "too_many_confirmations"),
		e.Status == http.StatusUnprocessableEntity && (e.Code == "edit_unsupported" || e.Code == "image_missing"):
		return e.Status, e.Code, ""
	default:
		return http.StatusBadGateway, string(httpjson.CodeDockerError), ""
	}
}
