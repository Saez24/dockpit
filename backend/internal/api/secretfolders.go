package api

import (
	"errors"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/secretfolder"
)

// Secret folder routes of dockpitd (docs/specs/stack-folders.md §10).
// dockpitd never touches /home: it checks the form of the request, forwards a
// newly serialised body and projects every helper answer.

// registerFolderRoutes adds the folder routes. All need Verwaltungszugriff,
// the list without extending it.
func (s *Server) registerFolderRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/docker/stack-folders", s.auth.RequireElevatedNoExtend(http.HandlerFunc(s.folderList)))
	mux.Handle("POST /api/docker/stack-folders/preview", s.folderRoute(secretfolder.OpPreview, s.folderPreview))
	mux.Handle("POST /api/docker/stack-folders/apply", s.folderRoute(secretfolder.OpApply, s.folderApply))
	mux.Handle("POST /api/docker/stack-folders/{id}/revoke/preview", s.folderRoute(secretfolder.OpRevokePreview, s.folderRevokePreview))
	mux.Handle("POST /api/docker/stack-folders/{id}/revoke", s.folderRoute(secretfolder.OpRevoke, s.folderRevoke))
}

type folderHandler func(http.ResponseWriter, *http.Request, *secretfolder.AuditEvent) error

// folderRoute applies the elevation gate and writes one audit event per
// request.
func (s *Server) folderRoute(op string, handle folderHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := secretfolder.AuditEvent{Operation: op, User: auth.UserFrom(r.Context()), Outcome: "denied"}
		ran := false
		s.auth.RequireElevated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ran, ev.Outcome = true, "success"
			if s.edit == nil {
				ev.Outcome = "unavailable"
				httpjson.Error(w, http.StatusServiceUnavailable, secretfolder.CodeUnavailable)
				return
			}
			if err := handle(w, r, &ev); err != nil {
				s.folderFailure(w, r, &ev, err)
			}
		})).ServeHTTP(w, r)
		if !ran {
			ev.Operation = secretfolder.OpDenied
		}
		s.audit.Folder(r, ev)
	})
}

func (s *Server) folderList(w http.ResponseWriter, r *http.Request) {
	ev := secretfolder.AuditEvent{User: auth.UserFrom(r.Context())}
	if s.edit == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, secretfolder.CodeUnavailable)
		return
	}
	var out secretfolder.ListResult
	err := s.edit.FolderList(r.Context(), auth.ElevationTokenFrom(r.Context()), &out)
	if err == nil {
		err = checkFolderList(&out)
	}
	if err != nil {
		s.folderFailure(w, r, &ev, err)
		return
	}
	httpjson.Write(w, http.StatusOK, out)
}

func folderInvalid(w http.ResponseWriter, ev *secretfolder.AuditEvent) {
	ev.Outcome = "invalid"
	httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
}

func (s *Server) folderPreview(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) error {
	if !folderMediaType(w, r, ev) {
		return nil
	}
	req, err := secretfolder.DecodePreview(http.MaxBytesReader(w, r.Body, secretfolder.MaxBody+1))
	if err != nil {
		folderInvalid(w, ev)
		return nil
	}
	ev.Path, ev.Create, ev.Fix = req.Path, req.Create, req.Fix
	var out secretfolder.PreviewResult
	if err := s.edit.FolderPreview(r.Context(), auth.ElevationTokenFrom(r.Context()), &req, &out); err != nil {
		return err
	}
	if err := checkFolderPreview(&out, req.Path); err != nil {
		return err
	}
	ev.Codes = findingCodes(out.Findings)
	if !out.Releasable {
		ev.Outcome = "blocked"
	}
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

func (s *Server) folderConfirm(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) (secretfolder.ConfirmRequest, bool) {
	if !folderMediaType(w, r, ev) {
		return secretfolder.ConfirmRequest{}, false
	}
	req, err := secretfolder.DecodeConfirm(http.MaxBytesReader(w, r.Body, secretfolder.MaxBody+1))
	if err != nil {
		folderInvalid(w, ev)
		return req, false
	}
	return req, true
}

func (s *Server) folderApply(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) error {
	ev.Fix = secretfolder.FixNone
	req, ok := s.folderConfirm(w, r, ev)
	if !ok {
		return nil
	}
	start := *ev
	start.Operation, start.Outcome = secretfolder.OpApplyStart, "started"
	s.audit.Folder(r, start)
	var out secretfolder.ApplyResult
	if err := s.edit.FolderApply(r.Context(), auth.ElevationTokenFrom(r.Context()), &req, &out); err != nil {
		return err
	}
	if err := checkFolderApply(&out); err != nil {
		return err
	}
	ev.ID, ev.Path, ev.Owner, ev.OwnerUID = out.Folder.ID, out.Folder.Path, out.Folder.Owner, out.Folder.OwnerUID
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

func (s *Server) folderRevokePreview(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) error {
	id := r.PathValue("id")
	if !secretfolder.ValidID(id) || !emptyRequestBody(w, r) {
		folderInvalid(w, ev)
		return nil
	}
	ev.ID = id
	var out secretfolder.RevokePreviewResult
	if err := s.edit.FolderRevokePreview(r.Context(), id, auth.ElevationTokenFrom(r.Context()), &out); err != nil {
		return err
	}
	if out.ID != id || !validFolderOwner(out.Owner) || !secretfolder.ValidPath(out.Path) ||
		out.ConfirmName != out.Path || !secretfolder.ValidNonce(out.ConfirmNonce) {
		return errFolderProjection
	}
	ev.Path, ev.Owner, ev.OwnerUID = out.Path, out.Owner, out.OwnerUID
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

func (s *Server) folderRevoke(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) error {
	id := r.PathValue("id")
	if !secretfolder.ValidID(id) {
		folderInvalid(w, ev)
		return nil
	}
	ev.ID = id
	req, ok := s.folderConfirm(w, r, ev)
	if !ok {
		return nil
	}
	owner, uid, err := s.edit.FolderRevoke(r.Context(), id, auth.ElevationTokenFrom(r.Context()), &req)
	if err != nil {
		return err
	}
	if validFolderOwner(owner) {
		ev.Owner, ev.OwnerUID = owner, uid
		// The helper compared confirmName with the stored path.
		if secretfolder.ValidPath(req.ConfirmName) {
			ev.Path = req.ConfirmName
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func folderMediaType(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mt == "application/json" {
		return true
	}
	ev.Outcome = "invalid"
	httpjson.Error(w, http.StatusUnsupportedMediaType, httpjson.CodeInvalidInput)
	return false
}

// ---- Projection ----

var errFolderProjection = errors.New("helper folder answer rejected")

var (
	reFolderOwner = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	reFolderMode  = regexp.MustCompile(`^([0-7]{4})?$`)
)

func validFolderOwner(n string) bool { return reFolderOwner.MatchString(n) }

// printable reports whether s is printable ASCII of at most limit bytes: the
// form of escaped entries and copyable commands, without control or
// bidirectional characters (spec §6.1).
func printable(s string, limit int) bool {
	return len(s) <= limit && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e })
}

var folderFindingCodes = setOf(
	secretfolder.FindMissing, secretfolder.FindWritable, secretfolder.FindLooseMode, secretfolder.FindForeignOwner,
	secretfolder.FindACL, secretfolder.FindSymlink, secretfolder.FindSymlinkEntry, secretfolder.FindHardlinked,
	secretfolder.FindMountBoundary, secretfolder.FindSpecialFile, secretfolder.FindUnreadable,
	secretfolder.FindNameUnsupported, secretfolder.FindPolicyOverlap, secretfolder.FindSpecialBits,
	secretfolder.FindSystemUntrusted, secretfolder.FindContainsCompose, secretfolder.FindTreeTooLarge,
)

var folderListCodes = setOf(
	secretfolder.ReasonSwitchOff, secretfolder.ReasonAccount, secretfolder.ReasonUIDChanged, secretfolder.ReasonTimeout,
)

var folderWarnings = setOf(secretfolder.WarnLooseMode, secretfolder.WarnComposeFiles,
	secretfolder.WarnSudoChown, secretfolder.WarnRename)

var folderAccountReasons = setOf(secretfolder.AccountName, secretfolder.AccountLookup, secretfolder.AccountUID,
	secretfolder.AccountHome, secretfolder.AccountNotAdmin, secretfolder.AccountHardlinks, secretfolder.AccountHomeOwner)

const (
	maxFolderFindings = 200
	maxEntryLen       = 2048
	maxCommandLen     = 2048
)

func checkFindings(findings []secretfolder.Finding) error {
	if len(findings) > maxFolderFindings {
		return errFolderProjection
	}
	for _, f := range findings {
		if !folderFindingCodes[f.Code] || !printable(f.Entry, maxEntryLen) || !reFolderMode.MatchString(f.Mode) ||
			!printable(f.ManualCommand, maxCommandLen) {
			return errFolderProjection
		}
	}
	return nil
}

func findingCodes(findings []secretfolder.Finding) []string {
	var codes []string
	for _, f := range findings {
		if !slices.Contains(codes, f.Code) {
			codes = append(codes, f.Code)
		}
	}
	return codes
}

func checkWarnings(warnings []string) error {
	for _, w := range warnings {
		if !folderWarnings[w] {
			return errFolderProjection
		}
	}
	return nil
}

func checkFolderView(v *secretfolder.FolderView) error {
	ok := printable(v.Path, maxEntryLen) && v.Path != "" &&
		(v.State == secretfolder.StateActive || v.State == secretfolder.StateBlocked || v.State == secretfolder.StateMissing)
	switch v.Source {
	case secretfolder.SourceUI:
		ok = ok && secretfolder.ValidID(v.ID) && validFolderOwner(v.Owner) && secretfolder.ValidPath(v.Path)
	case secretfolder.SourcePolicy:
		ok = ok && v.ID == "" && v.Owner == "" && !v.Own
	default:
		ok = false
	}
	for _, c := range v.Codes {
		ok = ok && (folderFindingCodes[c] || folderListCodes[c])
	}
	if !ok {
		return errFolderProjection
	}
	nonNilSlice(&v.Codes)
	return nil
}

func checkFolderList(l *secretfolder.ListResult) error {
	// 16 stored releases and at most 8 policy roots.
	if len(l.Folders) > 24 || len(l.Interrupted) > 0 ||
		l.Home != "" && !(strings.HasPrefix(l.Home, "/home/") && validFolderOwner(l.Home[len("/home/"):])) {
		return errFolderProjection
	}
	for i := range l.Folders {
		if err := checkFolderView(&l.Folders[i]); err != nil {
			return err
		}
	}
	nonNilSlice(&l.Folders)
	nonNilSlice(&l.Interrupted)
	return nil
}

func checkFolderPreview(p *secretfolder.PreviewResult, path string) error {
	if p.Path != path || len(p.Changes) > 0 || len(p.Commands) > 1 ||
		p.Releasable != (p.ConfirmNonce != "") || p.Releasable != (p.ExpiresAt != nil) ||
		p.Releasable && !secretfolder.ValidNonce(p.ConfirmNonce) {
		return errFolderProjection
	}
	for _, c := range p.Commands {
		if !printable(c, maxCommandLen) {
			return errFolderProjection
		}
	}
	if err := checkFindings(p.Findings); err != nil {
		return err
	}
	nonNilSlice(&p.Findings)
	nonNilSlice(&p.Changes)
	nonNilSlice(&p.Commands)
	nonNilSlice(&p.Warnings)
	return checkWarnings(p.Warnings)
}

func checkFolderApply(a *secretfolder.ApplyResult) error {
	if a.Folder.Source != secretfolder.SourceUI || len(a.Applied) > 0 || len(a.UndoCommands) > 0 {
		return errFolderProjection
	}
	nonNilSlice(&a.Applied)
	nonNilSlice(&a.UndoCommands)
	nonNilSlice(&a.Warnings)
	if err := checkWarnings(a.Warnings); err != nil {
		return err
	}
	return checkFolderView(&a.Folder)
}

// folderAllowed is the whitelist of status and code of the folder routes.
var folderAllowed = map[int][]string{
	http.StatusBadRequest: {secretfolder.CodeInvalid},
	http.StatusForbidden:  {secretfolder.CodeElevation, secretfolder.CodeAccount},
	http.StatusNotFound:   {secretfolder.CodeNotFound},
	http.StatusConflict: {secretfolder.CodeConflict, secretfolder.CodeChanged, secretfolder.CodeNonce,
		secretfolder.CodeBusy},
	http.StatusUnprocessableEntity: {secretfolder.CodeBlocked, secretfolder.CodeLimit},
	http.StatusTooManyRequests:     {secretfolder.CodeRateLimited, secretfolder.CodeTooMany},
	http.StatusInternalServerError: {secretfolder.CodeApplyFailed, "internal"},
	http.StatusServiceUnavailable:  {secretfolder.CodeDisabled, secretfolder.CodeUnavailable},
}

var folderOutcomes = map[string]string{
	secretfolder.CodeInvalid: "invalid", secretfolder.CodeElevation: "denied", secretfolder.CodeAccount: "denied",
	secretfolder.CodeNotFound: "invalid", secretfolder.CodeConflict: "conflict", secretfolder.CodeChanged: "conflict",
	secretfolder.CodeNonce: "conflict", secretfolder.CodeBusy: "busy", secretfolder.CodeBlocked: "blocked",
	secretfolder.CodeLimit: "invalid", secretfolder.CodeRateLimited: "rate_limited",
	secretfolder.CodeTooMany: "rate_limited", secretfolder.CodeApplyFailed: "failed", "internal": "failed",
	secretfolder.CodeDisabled: "unavailable", secretfolder.CodeUnavailable: "unavailable",
}

type folderErrorBody struct {
	Error              httpjson.Code          `json:"error"`
	Reason             string                 `json:"reason,omitempty"`
	Findings           []secretfolder.Finding `json:"findings,omitempty"`
	RolledBack         *bool                  `json:"rolledBack,omitempty"`
	ChangesUnavailable bool                   `json:"changesUnavailable,omitempty"`
}

// publicFolderError maps a helper failure; a missing route is 503, a pair
// outside folderAllowed or a detail that fails its check is 502.
func publicFolderError(f *helperapi.FolderFailure) (int, folderErrorBody) {
	bad := folderErrorBody{Error: httpjson.CodeDockerError}
	if f.RouteMissing {
		return http.StatusServiceUnavailable, folderErrorBody{Error: secretfolder.CodeUnavailable}
	}
	if !slices.Contains(folderAllowed[f.Status], f.Code) || checkFindings(f.Findings) != nil {
		return http.StatusBadGateway, bad
	}
	body := folderErrorBody{Error: httpjson.Code(f.Code)}
	switch f.Code {
	case secretfolder.CodeAccount:
		if !folderAccountReasons[f.Reason] {
			return http.StatusBadGateway, bad
		}
		body.Reason = f.Reason
	case secretfolder.CodeBlocked:
		body.Findings = f.Findings
	case secretfolder.CodeApplyFailed:
		body.RolledBack = f.RolledBack
	case secretfolder.CodeUnavailable:
		body.ChangesUnavailable = f.ChangesUnavailable
	}
	return f.Status, body
}

func (s *Server) folderFailure(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent, err error) {
	var f *helperapi.FolderFailure
	switch {
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = "unavailable"
		s.log.WarnContext(r.Context(), "secret folder helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case !errors.As(err, &f):
		ev.Outcome = "unavailable"
		s.log.WarnContext(r.Context(), "helper folder answer rejected", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return
	}
	status, body := publicFolderError(f)
	code := string(body.Error)
	ev.Outcome = folderOutcomes[code]
	if ev.Outcome == "" {
		ev.Outcome = "unavailable"
	}
	ev.Codes = findingCodes(body.Findings)
	if body.RolledBack != nil {
		ev.RolledBack = *body.RolledBack
	}
	switch code {
	case secretfolder.CodeElevation:
		s.auth.RejectElevation(r.Context())
	case secretfolder.CodeBusy, secretfolder.CodeRateLimited, secretfolder.CodeTooMany:
		w.Header().Set("Retry-After", "2")
	}
	httpjson.Write(w, status, body)
}
