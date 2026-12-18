package api

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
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
	mux.Handle("GET /api/docker/stack-folders", s.folderListRoute())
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
				s.folderFailure(w, r, &ev, err, "")
			}
		})).ServeHTTP(w, r)
		if !ran {
			ev.Operation = secretfolder.OpDenied
		}
		s.audit.Folder(r, ev)
	})
}

// folderListRoute applies the elevation gate without extending it. Polling
// the list is not recorded; a refusal by dockpitd or the helper and a rejected
// answer of the helper are (spec §11).
func (s *Server) folderListRoute() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := secretfolder.AuditEvent{User: auth.UserFrom(r.Context()), Outcome: "denied"}
		s.auth.RequireElevatedNoExtend(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ev.Outcome = "success"
			s.folderList(w, r, &ev)
		})).ServeHTTP(w, r)
		if ev.Outcome == "denied" || ev.Reason == secretfolder.ReasonAnswerRejected {
			ev.Operation = secretfolder.OpDenied
			s.audit.Folder(r, ev)
		}
	})
}

func (s *Server) folderList(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent) {
	if s.edit == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, secretfolder.CodeUnavailable)
		return
	}
	var out secretfolder.ListResult
	err := s.edit.FolderList(r.Context(), auth.ElevationTokenFrom(r.Context()), &out)
	if err == nil {
		err = checkFolderList(&out, ev.User)
	}
	if err != nil {
		s.folderFailure(w, r, ev, err, "")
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
	if err := checkFolderPreview(&out, ev.User, &req); err != nil {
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
	req, ok := s.folderConfirm(w, r, ev)
	if !ok {
		return nil
	}
	start := *ev
	start.Operation, start.Outcome = secretfolder.OpApplyStart, "started"
	s.audit.Folder(r, start)
	var out secretfolder.ApplyResult
	err := s.edit.FolderApply(r.Context(), auth.ElevationTokenFrom(r.Context()), &req, &out)
	var failure *helperapi.FolderFailure
	answered := errors.Is(err, helperapi.ErrFolderAnswer) ||
		errors.As(err, &failure) && failure.Status == http.StatusOK
	if err == nil {
		err = checkFolderApply(&out, ev.User, req.ConfirmName)
		answered = true
	}
	if err != nil {
		if !answered {
			s.folderFailure(w, r, ev, err, req.ConfirmName)
			return nil
		}
		// The helper reported success, so the release may be in effect.
		ev.Outcome, ev.Reason = "failed", secretfolder.ReasonAnswerRejected
		if secretfolder.ValidPath(req.ConfirmName) {
			ev.Path = req.ConfirmName
		}
		s.log.WarnContext(r.Context(), "helper folder apply answer rejected", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return nil
	}
	ev.ID, ev.Path, ev.Owner, ev.OwnerUID = out.Folder.ID, out.Folder.Path, out.Folder.Owner, out.Folder.OwnerUID
	// dockpitd learns create, fix and the counts from the helper only.
	ev.Create, ev.Fix = out.Create, out.Fix
	for _, c := range out.Applied {
		if c.Op == opMkdir {
			ev.Created++
		} else {
			ev.Changed++
		}
	}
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
	// The helper removed the release, so confirmName matched the stored path.
	if secretfolder.ValidPath(req.ConfirmName) {
		ev.Path = req.ConfirmName
	}
	if validFolderOwner(owner) {
		ev.Owner, ev.OwnerUID = owner, uid
	} else {
		// The revoke happened; only whose entry it was is missing. The header
		// value is not logged.
		ev.Reason = secretfolder.ReasonAnswerRejected
		s.log.WarnContext(r.Context(), "helper folder revoke owner rejected")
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
	secretfolder.WarnSudoChown, secretfolder.WarnRename, secretfolder.WarnInterruptedCleared)

// Operations of a change (spec §10.1).
const (
	opMkdir = "mkdir"
	opChmod = "chmod"
)

var folderAccountReasons = setOf(secretfolder.AccountName, secretfolder.AccountLookup, secretfolder.AccountUID,
	secretfolder.AccountHome, secretfolder.AccountNotAdmin, secretfolder.AccountHardlinks, secretfolder.AccountHomeOwner)

const maxFolderFindings = 200

// inScope reports whether a finding at entry belongs to the check of the folder
// at folder: the system ("") or the home ("."), a level of the chain, the
// folder or something below it. An escaped name keeps the folder as prefix.
func inScope(folder, entry string) bool {
	return entry == "" || entry == "." || entry == folder ||
		strings.HasPrefix(folder, entry+"/") || strings.HasPrefix(entry, folder+"/")
}

// checkFindings checks findings[] of an answer to the admin user about folder.
// Every entry must be in its scope, so without a valid folder there are none.
// A manual command must have a form of spec §6.1 for the code and entry of its
// finding.
func checkFindings(findings []secretfolder.Finding, user, folder string) error {
	if len(findings) > maxFolderFindings || len(findings) > 0 && !secretfolder.ValidPath(folder) {
		return errFolderProjection
	}
	for _, f := range findings {
		if !folderFindingCodes[f.Code] || !printable(f.Entry, secretfolder.MaxEntryLen) || !inScope(folder, f.Entry) ||
			!reFolderMode.MatchString(f.Mode) ||
			!printable(f.ManualCommand, secretfolder.MaxCommandLen) {
			return errFolderProjection
		}
		if _, ok := secretfolder.CheckManualCommand(user, f.Code, f.Entry, f.ManualCommand); !ok {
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
	if len(warnings) > len(folderWarnings) {
		return errFolderProjection
	}
	for i, w := range warnings {
		if !folderWarnings[w] || slices.Contains(warnings[:i], w) {
			return errFolderProjection
		}
	}
	return nil
}

func validFix(fix string) bool {
	return fix == secretfolder.FixNone || fix == secretfolder.FixMinimal || fix == secretfolder.FixStrict
}

// checkChanges checks changes[] or applied[] of the folder at path against the
// request: mkdir only with create, chmod only with a fix, and minimal takes
// write bits of group and others only.
func checkChanges(path string, changes []secretfolder.Change, create bool, fix string) error {
	if len(changes) > secretfolder.MaxChanges {
		return errFolderProjection
	}
	seen := make(map[string]bool, len(changes))
	for _, c := range changes {
		if !secretfolder.ValidChange(path, c) || !printable(c.Entry, secretfolder.MaxEntryLen) || seen[c.Entry] ||
			c.Op == opMkdir && !create || c.Op == opChmod && fix == secretfolder.FixNone {
			return errFolderProjection
		}
		seen[c.Entry] = true
		if c.Op == opChmod && fix == secretfolder.FixMinimal {
			from, _ := strconv.ParseUint(c.From, 8, 32)
			to, _ := strconv.ParseUint(c.To, 8, 32)
			if (from&^to)&^0o022 != 0 {
				return errFolderProjection
			}
		}
	}
	return nil
}

// checkInterrupted checks interrupted[] of list: the own entries of user, each
// change with exactly the command that takes it back.
func checkInterrupted(views []secretfolder.InterruptedView, user string) error {
	if len(views) > secretfolder.MaxInterrupted {
		return errFolderProjection
	}
	paths := make(map[string]bool, len(views))
	for i := range views {
		v := &views[i]
		if !secretfolder.ValidPath(v.Path) || paths[v.Path] || v.Since.IsZero() ||
			len(v.Changes) > secretfolder.MaxChanges || len(v.Changes) == 0 && !v.Truncated {
			return errFolderProjection
		}
		paths[v.Path] = true
		changes := make([]secretfolder.Change, len(v.Changes))
		for j, c := range v.Changes {
			changes[j] = secretfolder.Change{Op: c.Op, Entry: c.Entry, From: c.From, To: c.To}
			if !secretfolder.ValidChange(v.Path, changes[j]) || !printable(c.Entry, secretfolder.MaxEntryLen) ||
				c.Command != secretfolder.UndoCommand(user, changes[j]) {
				return errFolderProjection
			}
		}
		if !secretfolder.InUndoOrder(changes) {
			return errFolderProjection
		}
		nonNilSlice(&v.Changes)
	}
	if b, err := json.Marshal(views); err != nil || len(b) > secretfolder.MaxInterruptedBytes {
		return errFolderProjection
	}
	return nil
}

func checkFolderView(v *secretfolder.FolderView) error {
	ok := printable(v.Path, secretfolder.MaxEntryLen) && v.Path != "" &&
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

func checkFolderList(l *secretfolder.ListResult, user string) error {
	// 16 stored releases and at most 8 policy roots.
	if len(l.Folders) > 24 ||
		l.Home != "" && !(strings.HasPrefix(l.Home, "/home/") && validFolderOwner(l.Home[len("/home/"):])) {
		return errFolderProjection
	}
	if err := checkInterrupted(l.Interrupted, user); err != nil {
		return err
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

// checkFolderPreview checks the answer to req of the admin user. commands[]
// must be exactly the commands of changes[], followed on a releasable folder
// by at most the line naming the store entry. A manual command that needs a
// warning comes with it.
func checkFolderPreview(p *secretfolder.PreviewResult, user string, req *secretfolder.PreviewRequest) error {
	if p.Path != req.Path ||
		p.Releasable != (p.ConfirmNonce != "") || p.Releasable != (p.ExpiresAt != nil) ||
		p.Releasable && !secretfolder.ValidNonce(p.ConfirmNonce) {
		return errFolderProjection
	}
	if err := checkChanges(req.Path, p.Changes, req.Create, req.Fix); err != nil {
		return err
	}
	var want []string
	for _, c := range p.Changes {
		if cmd := secretfolder.ChangeCommand(user, c); cmd != "" {
			want = append(want, cmd)
		}
	}
	got := p.Commands
	entry := "# " + secretfolder.StoreName + ": /home/" + user + "/" + req.Path
	if p.Releasable && len(got) > 0 && got[len(got)-1] == entry {
		got = got[:len(got)-1]
	}
	if !slices.Equal(got, want) {
		return errFolderProjection
	}
	if err := checkFindings(p.Findings, user, req.Path); err != nil {
		return err
	}
	for _, f := range p.Findings {
		w, _ := secretfolder.CheckManualCommand(user, f.Code, f.Entry, f.ManualCommand)
		if w != "" && !slices.Contains(p.Warnings, w) {
			return errFolderProjection
		}
	}
	nonNilSlice(&p.Findings)
	nonNilSlice(&p.Changes)
	nonNilSlice(&p.Commands)
	nonNilSlice(&p.Warnings)
	return checkWarnings(p.Warnings)
}

// checkFolderApply checks the answer to an apply of the admin user on path,
// the confirmed name. undoCommands[] must take back exactly applied[].
func checkFolderApply(a *secretfolder.ApplyResult, user, path string) error {
	f := &a.Folder
	if f.Source != secretfolder.SourceUI || f.State != secretfolder.StateActive || !f.Own || f.Owner != user ||
		f.Path != path || !validFix(a.Fix) {
		return errFolderProjection
	}
	if err := checkFolderView(f); err != nil {
		return err
	}
	if err := checkChanges(path, a.Applied, a.Create, a.Fix); err != nil {
		return err
	}
	var want []string
	for _, c := range a.Applied {
		if cmd := secretfolder.UndoCommand(user, c); cmd != "" {
			want = append(want, cmd)
		}
	}
	if err := checkUndoCommands(a.UndoCommands, user, path, a.Create, a.Fix); err != nil {
		return err
	}
	got := slices.Clone(a.UndoCommands)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		return errFolderProjection
	}
	nonNilSlice(&a.Applied)
	nonNilSlice(&a.UndoCommands)
	nonNilSlice(&a.Warnings)
	return checkWarnings(a.Warnings)
}

// checkUndoCommands checks the form, place and order of undoCommands[].
func checkUndoCommands(commands []string, user, path string, create bool, fix string) error {
	if len(commands) > secretfolder.MaxChanges {
		return errFolderProjection
	}
	changes := make([]secretfolder.Change, len(commands))
	for i, cmd := range commands {
		c, ok := secretfolder.ParseUndoCommand(user, path, cmd)
		if !ok || !printable(cmd, secretfolder.MaxCommandLen) ||
			c.Op == opMkdir && !create || c.Op == opChmod && fix == secretfolder.FixNone {
			return errFolderProjection
		}
		// minimal takes write bits of group and others only, so the old mode
		// had one.
		if old, _ := strconv.ParseUint(c.From, 8, 32); c.Op == opChmod && fix == secretfolder.FixMinimal && old&0o022 == 0 {
			return errFolderProjection
		}
		changes[i] = c
	}
	if !secretfolder.InUndoOrder(changes) {
		return errFolderProjection
	}
	return nil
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
	// Create, Fix and UndoCommands belong to secret_folder_apply_failed;
	// undoCommands is present, possibly empty, without a rollback.
	Create       *bool    `json:"create,omitempty"`
	Fix          string   `json:"fix,omitempty"`
	UndoCommands []string `json:"undoCommands,omitzero"`
}

// publicFolderError maps a helper failure; a missing route is 503, a pair
// outside folderAllowed or a detail that fails its check is 502. user is the
// admin and confirmed the confirmName of an apply, "" on every other route.
// undoCommands that fail their check are dropped alone, reported by dropped:
// the client must still learn that the apply failed and whether it was rolled
// back.
func publicFolderError(f *helperapi.FolderFailure, user, confirmed string) (status int, out folderErrorBody, dropped bool) {
	bad := folderErrorBody{Error: httpjson.CodeDockerError}
	if f.RouteMissing {
		return http.StatusServiceUnavailable, folderErrorBody{Error: secretfolder.CodeUnavailable}, false
	}
	if !slices.Contains(folderAllowed[f.Status], f.Code) || checkFindings(f.Findings, user, confirmed) != nil {
		return http.StatusBadGateway, bad, false
	}
	body := folderErrorBody{Error: httpjson.Code(f.Code)}
	switch f.Code {
	case secretfolder.CodeAccount:
		if !folderAccountReasons[f.Reason] {
			return http.StatusBadGateway, bad, false
		}
		body.Reason = f.Reason
	case secretfolder.CodeBlocked:
		body.Findings = f.Findings
	case secretfolder.CodeApplyFailed:
		if !secretfolder.ValidPath(confirmed) || f.RolledBack == nil || f.Create == nil || !validFix(f.Fix) {
			return http.StatusBadGateway, bad, false
		}
		body.RolledBack, body.Create, body.Fix = f.RolledBack, f.Create, f.Fix
		switch {
		case *f.RolledBack && len(f.UndoCommands) > 0,
			checkUndoCommands(f.UndoCommands, user, confirmed, *f.Create, f.Fix) != nil:
			dropped = true
		case !*f.RolledBack:
			body.UndoCommands = f.UndoCommands
			nonNilSlice(&body.UndoCommands)
		}
	case secretfolder.CodeUnavailable:
		body.ChangesUnavailable = f.ChangesUnavailable
	}
	return f.Status, body, dropped
}

func (s *Server) folderFailure(w http.ResponseWriter, r *http.Request, ev *secretfolder.AuditEvent, err error, confirmed string) {
	var f *helperapi.FolderFailure
	switch {
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = "unavailable"
		s.log.WarnContext(r.Context(), "secret folder helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case !errors.As(err, &f):
		ev.Outcome, ev.Reason = "failed", secretfolder.ReasonAnswerRejected
		if secretfolder.ValidPath(confirmed) {
			ev.Path = confirmed
		}
		s.log.WarnContext(r.Context(), "helper folder answer rejected", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return
	}
	status, body, dropped := publicFolderError(f, ev.User, confirmed)
	// Only a rejected answer gives 502. The log never takes over its text.
	if status == http.StatusBadGateway {
		ev.Outcome, ev.Reason = "failed", secretfolder.ReasonAnswerRejected
		// A rejected answer to an apply may still mean changed folders, so
		// its audit record names the folder.
		if secretfolder.ValidPath(confirmed) {
			ev.Path = confirmed
		}
		s.log.WarnContext(r.Context(), "helper folder failure rejected")
		httpjson.Write(w, status, body)
		return
	}
	if dropped {
		ev.Reason = secretfolder.ReasonAnswerRejected
		s.log.WarnContext(r.Context(), "helper undo commands rejected", "count", len(f.UndoCommands))
	}
	code := string(body.Error)
	ev.Outcome = folderOutcomes[code]
	if ev.Outcome == "" {
		ev.Outcome = "unavailable"
	}
	ev.Codes = findingCodes(body.Findings)
	if code == secretfolder.CodeApplyFailed {
		// The helper compared confirmName with the path of its nonce.
		ev.Path, ev.Create, ev.Fix, ev.RolledBack = confirmed, *body.Create, body.Fix, *body.RolledBack
	}
	switch code {
	case secretfolder.CodeElevation:
		s.auth.RejectElevation(r.Context())
	case secretfolder.CodeBusy, secretfolder.CodeRateLimited, secretfolder.CodeTooMany:
		w.Header().Set("Retry-After", "2")
	}
	httpjson.Write(w, status, body)
}
