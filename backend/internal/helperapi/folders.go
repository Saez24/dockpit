// Secret folder operations (spec docs/specs/stack-folders.md §5, §10).
package helperapi

import (
	"crypto/sha256"
	"errors"
	"log"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/reqinfo"
	"github.com/Saez24/dockpit/internal/secretfolder"
)

// folderOwnerHeader tells dockpitd, on the internal socket only, whose entry
// a revoke removed ("name:uid"), for its audit record; the answer is 204.
const folderOwnerHeader = "X-Dockpit-Folder-Owner"

// maxFolderResponse bounds every folder answer.
const maxFolderResponse = 256 << 10

func (s *Server) registerFolderRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/docker/stack-folders", s.handleFolderList)
	mux.HandleFunc("POST /v1/docker/stack-folders/preview", s.folderElevated(secretfolder.OpPreview, s.handleFolderPreview))
	mux.HandleFunc("POST /v1/docker/stack-folders/apply", s.folderElevated(secretfolder.OpApply, s.handleFolderApply))
	mux.HandleFunc("POST /v1/docker/stack-folders/{id}/revoke/preview", s.folderElevated(secretfolder.OpRevokePreview, s.handleFolderRevokePreview))
	mux.HandleFunc("POST /v1/docker/stack-folders/{id}/revoke", s.folderElevated(secretfolder.OpRevoke, s.handleFolderRevoke))
}

// folderAudit passes ev to the FolderAudit sink.
func (s *Server) folderAudit(ev secretfolder.AuditEvent) {
	if s.FolderAudit != nil {
		s.FolderAudit(ev)
	}
}

// folderDenied records a refused request; user is "" without a valid grant.
func (s *Server) folderDenied(r *http.Request, user string) {
	s.folderAudit(secretfolder.AuditEvent{Operation: secretfolder.OpDenied, Outcome: "denied", User: user,
		RequestID: reqinfo.ID(r.Context())})
}

type folderHandler func(http.ResponseWriter, *http.Request, *secretfolder.AuditEvent, [sha256.Size]byte)

// folderElevated takes the admin from the elevation grant alone (SF-3) before
// it looks at the body, and records exactly one event per request (apply
// additionally records apply_start).
func (s *Server) folderElevated(op string, handle folderHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearer(r)
		user := s.elevations.use(token, time.Now())
		if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
			s.folderDenied(r, user)
			writeEdit(w, http.StatusForbidden, folderErrorBody{Error: secretfolder.CodeElevation})
			return
		}
		ev := &secretfolder.AuditEvent{Operation: op, User: user, RequestID: reqinfo.ID(r.Context())}
		defer func() { s.folderAudit(*ev) }()
		handle(w, r, ev, sha256.Sum256([]byte(token)))
	}
}

// handleFolderList reads the grant with peek, so polling never extends it,
// and records only a denied request.
func (s *Server) handleFolderList(w http.ResponseWriter, r *http.Request) {
	user := s.elevations.peek(bearer(r), time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.folderDenied(r, user)
		writeEdit(w, http.StatusForbidden, folderErrorBody{Error: secretfolder.CodeElevation})
		return
	}
	out, err := s.Folders.List(r.Context(), user)
	if err != nil {
		folderError(w, &secretfolder.AuditEvent{}, err)
		return
	}
	writeFolderJSON(w, out)
}

func (s *Server) handleFolderPreview(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent, grant [sha256.Size]byte) {
	if !folderJSONRequest(w, r, ev) {
		return
	}
	req, err := secretfolder.DecodePreview(http.MaxBytesReader(w, r.Body, secretfolder.MaxBody+1))
	if err != nil {
		folderError(w, ev, err)
		return
	}
	out, err := s.Folders.Preview(r.Context(), ev.User, grant, req, ev)
	if err != nil {
		folderError(w, ev, err)
		return
	}
	ev.Outcome = "success"
	if !out.Releasable {
		ev.Outcome = "blocked"
	}
	writeFolderJSON(w, out)
}

func (s *Server) handleFolderApply(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent, grant [sha256.Size]byte) {
	if !folderJSONRequest(w, r, ev) {
		return
	}
	req, err := secretfolder.DecodeConfirm(http.MaxBytesReader(w, r.Body, secretfolder.MaxBody+1))
	if err != nil {
		folderError(w, ev, err)
		return
	}
	out, err := s.Folders.Apply(r.Context(), ev.User, grant, req, ev, s.folderAudit)
	if err != nil {
		folderError(w, ev, err)
		return
	}
	ev.Outcome = "success"
	writeFolderJSON(w, out)
}

func (s *Server) handleFolderRevokePreview(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent, grant [sha256.Size]byte) {
	if !emptyBody(w, r) {
		folderError(w, ev, &secretfolder.Error{Code: secretfolder.CodeInvalid})
		return
	}
	out, err := s.Folders.RevokePreview(ev.User, grant, r.PathValue("id"), ev)
	if err != nil {
		folderError(w, ev, err)
		return
	}
	ev.Outcome = "success"
	writeFolderJSON(w, out)
}

func (s *Server) handleFolderRevoke(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent, grant [sha256.Size]byte) {
	if !folderJSONRequest(w, r, ev) {
		return
	}
	req, err := secretfolder.DecodeConfirm(http.MaxBytesReader(w, r.Body, secretfolder.MaxBody+1))
	if err != nil {
		folderError(w, ev, err)
		return
	}
	f, err := s.Folders.Revoke(ev.User, grant, r.PathValue("id"), req, ev)
	if err != nil {
		folderError(w, ev, err)
		return
	}
	ev.Outcome = "success"
	w.Header().Set(folderOwnerHeader, f.Owner+":"+strconv.FormatUint(uint64(f.UID), 10))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// auditReleasesInactive records one release_inactive event per release an
// import discarded.
func (s *Server) auditReleasesInactive(ev *dockeredit.AuditEvent) {
	for _, in := range ev.ReleasesInactive {
		s.folderAudit(secretfolder.AuditEvent{Operation: secretfolder.OpReleaseInactive, Outcome: "inactive",
			User: ev.User, RequestID: ev.RequestID, ID: in.ID, Owner: in.Owner, OwnerUID: in.OwnerUID, Reason: in.Reason})
	}
}

func folderJSONRequest(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		ev.Outcome = "invalid"
		writeEdit(w, http.StatusUnsupportedMediaType, folderErrorBody{Error: secretfolder.CodeInvalid})
		return false
	}
	return true
}

// folderErrorBody is the error answer of the folder routes.
type folderErrorBody struct {
	Error              string                 `json:"error"`
	Reason             string                 `json:"reason,omitempty"`
	Findings           []secretfolder.Finding `json:"findings,omitempty"`
	RolledBack         *bool                  `json:"rolledBack,omitempty"`
	ChangesUnavailable bool                   `json:"changesUnavailable,omitempty"`
	// Create, Fix and UndoCommands belong to secret_folder_apply_failed.
	Create       *bool    `json:"create,omitempty"`
	Fix          string   `json:"fix,omitempty"`
	UndoCommands []string `json:"undoCommands,omitempty"`
}

var folderFailures = map[string]struct {
	status  int
	outcome string
}{
	secretfolder.CodeInvalid:     {http.StatusBadRequest, "invalid"},
	secretfolder.CodeElevation:   {http.StatusForbidden, "denied"},
	secretfolder.CodeAccount:     {http.StatusForbidden, "denied"},
	secretfolder.CodeNotFound:    {http.StatusNotFound, "invalid"},
	secretfolder.CodeConflict:    {http.StatusConflict, "conflict"},
	secretfolder.CodeChanged:     {http.StatusConflict, "conflict"},
	secretfolder.CodeNonce:       {http.StatusConflict, "conflict"},
	secretfolder.CodeBusy:        {http.StatusConflict, "busy"},
	secretfolder.CodeBlocked:     {http.StatusUnprocessableEntity, "blocked"},
	secretfolder.CodeLimit:       {http.StatusUnprocessableEntity, "invalid"},
	secretfolder.CodeRateLimited: {http.StatusTooManyRequests, "rate_limited"},
	secretfolder.CodeTooMany:     {http.StatusTooManyRequests, "rate_limited"},
	secretfolder.CodeApplyFailed: {http.StatusInternalServerError, "failed"},
	secretfolder.CodeDisabled:    {http.StatusServiceUnavailable, "unavailable"},
	secretfolder.CodeUnavailable: {http.StatusServiceUnavailable, "unavailable"},
}

// folderError maps a classified error to status and fixed code; causes go to
// the helper log only.
func folderError(w http.ResponseWriter, ev *secretfolder.AuditEvent, err error) {
	var e *secretfolder.Error
	if errors.As(err, &e) {
		if f, ok := folderFailures[e.Code]; ok {
			if e.Err != nil {
				log.Printf("secret folder %s: %v", e.Code, e.Err)
			}
			ev.Outcome = f.outcome
			if e.Code == secretfolder.CodeBusy || f.status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "2")
			}
			body := folderErrorBody{Error: e.Code, Reason: e.Reason, Findings: e.Findings,
				RolledBack: e.RolledBack, ChangesUnavailable: e.ChangesUnavailable}
			if e.Code == secretfolder.CodeApplyFailed {
				body.Create, body.Fix, body.UndoCommands = &e.Create, e.Fix, e.UndoCommands
			}
			writeEdit(w, f.status, body)
			return
		}
	}
	log.Printf("secret folder: %v", err)
	ev.Outcome = "failed"
	writeEdit(w, http.StatusInternalServerError, folderErrorBody{Error: "internal"})
}

func writeFolderJSON(w http.ResponseWriter, v any) { writeStackJSON(w, v, maxFolderResponse) }
