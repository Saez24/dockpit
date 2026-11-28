package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
)

// Single container removal (docs/specs/container-remove.md §10).

const (
	// removeDeadline bounds the whole remove request from its start
	// (RM-5): ResolveID, the helper call on its 55 s client and a reserve,
	// below the 60 s WriteTimeout of dockpitd.
	removeDeadline = 58 * time.Second
	// resolveTimeout bounds ResolveID of the remove routes.
	resolveTimeout = 5 * time.Second
	// maxRemoveList bounds every list of a projected preview.
	maxRemoveList = dockeredit.MaxRemoveImpactList
	// maxRemovePath bounds every path of a projected preview.
	maxRemovePath = 4096
	// maxRemoveImage bounds the image reference of a projected preview.
	maxRemoveImage = 512
)

var (
	// dockerNameRe is the Docker container name rule (without slash).
	dockerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	fullIDRe     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	imageIDRe    = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	volumeNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
)

// isRemoveOp reports whether op is one of the web remove operations.
func isRemoveOp(op string) bool { return op == "remove_preview" || op == "remove" }

// emptyRequestBody reports whether r has no body (RM-16), reading at most
// one byte.
func emptyRequestBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > 0 {
		return false
	}
	var b [1]byte
	n, _ := io.ReadFull(http.MaxBytesReader(w, r.Body, 1), b[:])
	return n == 0
}

// removeTarget resolves the path reference to a full ID within
// resolveTimeout.
func (s *Server) removeTarget(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) bool {
	ctx, cancel := context.WithTimeout(r.Context(), resolveTimeout)
	defer cancel()
	return s.resolveTarget(ctx, w, r, ev)
}

// removePreview serves POST /api/docker/containers/{id}/remove/preview.
func (s *Server) removePreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !emptyRequestBody(w, r) {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return nil
	}
	if !s.removeTarget(w, r, ev) {
		return nil
	}
	var out dockeredit.RemovePreviewResult
	meta, err := s.edit.RemovePreview(r.Context(), ev.ContainerID, auth.ElevationTokenFrom(r.Context()), &out)
	setEditAudit(ev, meta)
	if err != nil {
		return err
	}
	if err := checkRemovePreview(&out, ev.ContainerID); err != nil {
		s.log.WarnContext(r.Context(), "helper remove preview rejected", "err", err)
		ev.Outcome = "failed"
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return nil
	}
	if meta == nil {
		ev.Name, ev.Codes = out.Name, slices.Clone(out.Warnings)
	}
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// removeContainer serves POST /api/docker/containers/{id}/remove. The
// whole request runs within removeDeadline (RM-5); the nonce is forwarded
// in a newly serialised body and never stored or logged.
func (s *Server) removeContainer(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	ctx, cancel := context.WithTimeout(r.Context(), s.removeWait)
	defer cancel()
	r = r.WithContext(ctx)
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		invalidEditBody(w, ev)
		return nil
	}
	if !s.removeTarget(w, r, ev) {
		return nil
	}
	meta, err := s.edit.RemoveContainer(ctx, auth.ElevationTokenFrom(ctx), ev.ContainerID, req)
	setEditAudit(ev, meta)
	if err != nil {
		return err
	}
	ev.Outcome = dockeredit.RemoveOutcomeRemoved
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// checkRemovePreview validates the projection of a helper preview (RM-10).
// Decoding into the typed result already dropped every unknown field.
func checkRemovePreview(p *dockeredit.RemovePreviewResult, id string) error {
	bad := func(field string) error { return fmt.Errorf("remove preview field %s", field) }
	switch {
	case p.ID != id || !fullIDRe.MatchString(p.ID):
		return bad("id")
	case !editJobID.MatchString(p.ConfirmNonce), p.ExpiresAt.IsZero():
		return bad("confirmNonce")
	case !dockerNameRe.MatchString(p.Name), p.ConfirmName != p.Name:
		return bad("name")
	case p.ImageID != "" && !imageIDRe.MatchString(p.ImageID):
		return bad("imageId")
	case !safeText(p.Image, maxRemoveImage):
		return bad("image")
	case !slices.Contains(dockeredit.RemovableStates, p.State):
		return bad("state")
	case !optionalTime(p.CreatedAt), !optionalTime(p.FinishedAt):
		return bad("times")
	case p.Backup != nil && (!dockerNameRe.MatchString(p.Backup.OriginalName) || p.Backup.KeepUntil.IsZero()):
		return bad("backup")
	case p.OrphanedBackup != "" && !dockerNameRe.MatchString(p.OrphanedBackup):
		return bad("orphanedBackup")
	case !slices.Equal(p.Calls, []string{"DELETE /v1.44/containers/" + id + "?force=false&v=false"}):
		return bad("calls")
	case len(p.Warnings) > len(dockeredit.RemoveWarnings):
		return bad("warnings")
	}
	for _, w := range p.Warnings {
		if !slices.Contains(dockeredit.RemoveWarnings, w) {
			return bad("warnings")
		}
	}
	imp := p.Impact
	if b := imp.WritableLayerBytes; b != nil && *b < 0 {
		return bad("writableLayerBytes")
	}
	// RC-6: every list within its limit; a truncated flag only on a list
	// cut exactly to it.
	for _, l := range []struct {
		n, limit  int
		truncated bool
	}{
		{len(imp.BindMounts), maxRemoveList, imp.BindMountsTruncated},
		{len(imp.NamedVolumes), maxRemoveList, imp.NamedVolumesTruncated},
		{len(imp.AnonymousVolumes), maxRemoveList, imp.AnonymousVolumesTruncated},
		{len(imp.Networks), maxRemoveList, imp.NetworksTruncated},
		{len(imp.Dependents), dockeredit.MaxRemoveDependents, imp.DependentsTruncated},
	} {
		if l.n > l.limit || (l.truncated && l.n != l.limit) {
			return bad("impact list")
		}
	}
	for _, b := range imp.BindMounts {
		if !safeText(b.Source, maxRemovePath) || !safeText(b.Target, maxRemovePath) || b.Source == "" || b.Target == "" {
			return bad("bindMounts")
		}
	}
	for _, v := range imp.NamedVolumes {
		if !volumeNameRe.MatchString(v.Name) || !safeText(v.Target, maxRemovePath) || v.Target == "" {
			return bad("namedVolumes")
		}
	}
	for _, v := range imp.AnonymousVolumes {
		if !fullIDRe.MatchString(v.Name) || !safeText(v.Target, maxRemovePath) || v.Target == "" {
			return bad("anonymousVolumes")
		}
	}
	for _, n := range imp.Networks {
		if !fullIDRe.MatchString(n.ID) || !dockerNameRe.MatchString(n.Name) {
			return bad("networks")
		}
	}
	for _, d := range imp.Dependents {
		if !dockerNameRe.MatchString(d) {
			return bad("dependents")
		}
	}
	// Lists the UI iterates are never null.
	nonNilSlice(&p.Warnings)
	nonNilSlice(&p.Impact.BindMounts)
	nonNilSlice(&p.Impact.NamedVolumes)
	nonNilSlice(&p.Impact.AnonymousVolumes)
	nonNilSlice(&p.Impact.Networks)
	nonNilSlice(&p.Impact.Dependents)
	return nil
}

func nonNilSlice[T any](l *[]T) {
	if *l == nil {
		*l = []T{}
	}
}

// safeText reports whether s is valid UTF-8 of at most n bytes without
// control characters.
func safeText(s string, n int) bool {
	if len(s) > n || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return false
		}
	}
	return true
}

func optionalTime(s string) bool {
	if s == "" {
		return true
	}
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}

// removeErrorBody is the client error body of the remove routes.
type removeErrorBody struct {
	httpjson.Body
	State      string            `json:"state,omitempty"`
	Violations []removeViolation `json:"violations,omitempty"`
}

type removeViolation struct {
	Code    string `json:"code"`
	Project string `json:"project,omitempty"`
}

// removeMessages are the fixed texts of the remove error codes (spec §9).
var removeMessages = map[string]string{
	"invalid_input":          "Ungültige Anfrage.",
	"denied":                 "Bestätigung ungültig oder abgelaufen. Lade die Vorschau neu.",
	"not_found":              "Container existiert nicht mehr.",
	"container_not_stopped":  "Stoppe den Container zuerst. Nur gestoppte Container können entfernt werden.",
	"edit_in_progress":       "Der Container wird gerade bearbeitet oder wiederhergestellt.",
	"busy":                   "Gerade läuft eine andere Container-Aktion. Versuche es gleich noch einmal.",
	"conflict":               "Der Container hat sich seit der Vorschau verändert. Lade die Vorschau neu.",
	"remove_unsupported":     "Entfernen ist mit dieser Docker-Version nicht möglich.",
	"rate_limited":           "Zu viele Vorschauen. Warte kurz.",
	"too_many_confirmations": "Zu viele Vorschauen. Warte kurz.",
	"docker_unavailable":     "",
	"remove_unavailable":     "Entfernen ist derzeit nicht verfügbar. Details stehen im Helper-Protokoll.",
	"remove_timeout":         "Docker braucht länger als erwartet. Lade die Liste neu, um das Ergebnis zu sehen.",
	"elevation_required":     "",
}

// removeAllowed is the fixed whitelist of status and code of the remove
// routes (RM-6). Every other combination becomes 502 docker_error.
var removeAllowed = map[int][]string{
	http.StatusBadRequest:          {"invalid_input"},
	http.StatusForbidden:           {"elevation_required", "denied"},
	http.StatusNotFound:            {"not_found"},
	http.StatusConflict:            {"container_not_stopped", "edit_in_progress", "busy", "conflict"},
	http.StatusUnprocessableEntity: {"remove_refused", "remove_unsupported"},
	http.StatusTooManyRequests:     {"rate_limited", "too_many_confirmations"},
	http.StatusServiceUnavailable:  {"docker_unavailable", "remove_unavailable"},
	http.StatusGatewayTimeout:      {"remove_timeout"},
}

// removeOutcomes are the web audit outcomes of the remove error codes.
var removeOutcomes = map[string]string{
	"invalid_input": "invalid", "elevation_required": "denied", "denied": "denied",
	"container_not_stopped": "not_stopped", "edit_in_progress": "locked", "busy": "busy", "conflict": "conflict",
	"remove_refused": "refused", "remove_unsupported": "unsupported", "rate_limited": "rate_limited",
	"too_many_confirmations": "rate_limited", "docker_unavailable": "failed", "remove_unavailable": "unavailable",
	"remove_timeout": "timeout", "docker_error": "docker_error",
}

// publicRemoveError maps a helper failure to the public answer of the
// remove routes (RM-6): only whitelisted pairs pass, state only with
// container_not_stopped and a known value, violations only with
// 422 remove_refused and the project only after the Compose rule (RM-4).
func publicRemoveError(e *helperapi.EditFailure) removeAnswer {
	code := e.Code
	status := e.Status
	// A helper without the remove routes answers a plain mux 404.
	if status == http.StatusNotFound && code == "edit_unsupported" {
		status, code = http.StatusServiceUnavailable, "remove_unavailable"
	}
	if !slices.Contains(removeAllowed[status], code) {
		return removeAnswer{status: http.StatusBadGateway, body: removeErrorBody{Body: httpjson.Body{
			Error: httpjson.CodeDockerError, Message: "Docker konnte den Container nicht entfernen. Details stehen im Helper-Protokoll."}}}
	}
	body := removeErrorBody{Body: httpjson.Body{Error: httpjson.Code(code), Message: removeMessages[code]}}
	switch code {
	case "container_not_stopped":
		if slices.Contains([]string{"running", "paused", "restarting", "removing"}, e.State) {
			body.State = e.State
		}
		if e.State == "paused" {
			body.Message = "Setze den Container zuerst fort und stoppe ihn."
		}
	case "remove_refused":
		body.Message = "Dieser Container gehört zu einem Compose-Stack. Entferne ihn über den Stack."
		for _, v := range e.Violations {
			switch v.Code {
			case dockeredit.CodeComposeManaged:
				rv := removeViolation{Code: v.Code}
				if dockeredit.ValidComposeProject(v.Project) {
					rv.Project = v.Project
					body.Message = "Dieser Container gehört zum Stack „" + v.Project + "“. Entferne ihn über den Stack."
				}
				body.Violations = append(body.Violations, rv)
			case dockeredit.CodeSwarmManaged:
				body.Violations = append(body.Violations, removeViolation{Code: v.Code})
				body.Message = "Dieser Container gehört zu einem Swarm-Dienst. Entferne ihn über den Stack."
			}
			if len(body.Violations) == maxRemoveList {
				break
			}
		}
	}
	return removeAnswer{status: status, body: body}
}

type removeAnswer struct {
	status int
	body   removeErrorBody
}

// removeFailure answers a failed remove operation through the whitelist.
func (s *Server) removeFailure(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent, err error) {
	var failure *helperapi.EditFailure
	if ev.Operation == "remove" && errors.Is(err, context.DeadlineExceeded) {
		// RC-4: the 58 s deadline ended while the helper may still be
		// removing; the result is unknown, the list shows it.
		ev.Outcome, ev.Note = "timeout", "outcome_unknown"
		s.log.WarnContext(r.Context(), "remove deadline exceeded", "err", err)
		httpjson.Write(w, http.StatusGatewayTimeout, removeErrorBody{Body: httpjson.Body{
			Error: "remove_timeout", Message: removeMessages["remove_timeout"]}})
		return
	}
	if errors.Is(err, helperapi.ErrEditUnavailable) {
		ev.Outcome = "failed"
		s.log.WarnContext(r.Context(), "edit helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	}
	if !errors.As(err, &failure) {
		ev.Outcome = "failed"
		s.log.ErrorContext(r.Context(), "remove helper response failed", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return
	}
	a := publicRemoveError(failure)
	code := string(a.body.Error)
	ev.Outcome = removeOutcomes[code]
	switch code {
	case "not_found":
		ev.Outcome = "failed"
		if ev.Operation == "remove" {
			ev.Outcome = dockeredit.RemoveOutcomeAlreadyGone
		}
	case "elevation_required":
		s.auth.RejectElevation(r.Context())
	case "busy", "rate_limited", "too_many_confirmations":
		w.Header().Set("Retry-After", "2")
	case "docker_error":
		s.log.WarnContext(r.Context(), "unexpected remove helper answer", "status", failure.Status)
	}
	httpjson.Write(w, a.status, a.body)
}
