package api

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
)

// Stack routes of dockpitd (docs/specs/stack-apply.md §15). dockpitd never
// parses YAML: it checks name, size and encoding, forwards newly
// serialised bodies and projects every helper answer.

const (
	// maxStackBody is the body limit of save and validate (ST-16): a
	// 256 KiB draft plus JSON escapes. It applies only behind the session
	// and elevation checks (ST-37, SA-18).
	maxStackBody = dockeredit.MaxStackSaveBody
	// stackLargeBodies is the number of save/validate bodies dockpitd
	// reads and decodes at the same time (ST-37).
	stackLargeBodies = 2
	// stackEndsKept bounds the job IDs whose apply_end was audited.
	stackEndsKept = 64
)

// stackEnds remembers which finished jobs dockpitd already audited, so
// polling writes docker_stack_apply_end once per job and process.
type stackEnds struct {
	mu    sync.Mutex
	seen  map[string]bool
	order []string
}

// first reports whether id is seen for the first time and records it.
func (e *stackEnds) first(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.seen == nil {
		e.seen = map[string]bool{}
	}
	if e.seen[id] {
		return false
	}
	if len(e.order) == stackEndsKept {
		delete(e.seen, e.order[0])
		e.order = e.order[1:]
	}
	e.seen[id] = true
	e.order = append(e.order, id)
	return true
}

// registerStackRoutes adds the stack routes. List and status need a
// session only; every other route needs Verwaltungszugriff, the job
// status without extending it (IP-1).
func (s *Server) registerStackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/docker/stacks", s.stackList)
	mux.HandleFunc("GET /api/docker/stacks/{name}/status", s.stackStatus)
	mux.Handle("GET /api/docker/stacks/{name}", s.stackRoute("get", s.stackGet))
	mux.Handle("PUT /api/docker/stacks/{name}", s.stackRoute("save", s.stackSave))
	mux.Handle("POST /api/docker/stacks/{name}/import", s.stackRoute("import", s.stackImport))
	mux.Handle("POST /api/docker/stacks/{name}/prepare", s.stackRoute("prepare", s.stackPrepare))
	mux.Handle("POST /api/docker/stacks/{name}/validate", s.stackRoute("validate", s.stackValidate))
	mux.Handle("POST /api/docker/stacks/{name}/preview", s.stackRoute("preview", s.stackPreview))
	mux.Handle("POST /api/docker/stacks/{name}/apply", s.stackRoute("apply_start", s.stackApply))
	mux.Handle("POST /api/docker/stacks/{name}/discard/preview", s.stackRoute("discard_preview", s.stackDiscardPreview))
	mux.Handle("POST /api/docker/stacks/{name}/discard", s.stackRoute("discard", s.stackDiscard))
	mux.Handle("POST /api/docker/stacks/{name}/update/preview", s.stackRoute("update_preview", s.stackUpdatePreview))
	mux.Handle("POST /api/docker/stacks/{name}/update/apply", s.stackRoute("update_apply_start", s.stackUpdateApply))
	mux.Handle("POST /api/docker/stacks/{name}/remove/preview", s.stackRoute("remove_preview", s.stackRemovePreview))
	mux.Handle("POST /api/docker/stacks/{name}/remove", s.stackRoute("remove_start", s.stackRemove))
	mux.Handle("GET /api/docker/stack-jobs/{jobId}", s.auth.RequireElevatedNoExtend(http.HandlerFunc(s.stackJob)))
}

type stackHandler func(http.ResponseWriter, *http.Request, *dockeredit.AuditEvent) error

// stackRoute applies the elevation gate and writes exactly one audit
// event docker_stack_<op> per request. The name enters the event only
// after its check; nothing reads the body before RequireElevated.
func (s *Server) stackRoute(op string, handle stackHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindStack, User: auth.UserFrom(r.Context()), Outcome: "denied"}
		switch {
		case strings.HasPrefix(op, "update_"):
			ev.Kind = dockeredit.KindStackUpdate
		case strings.HasPrefix(op, "remove_"):
			ev.Kind = dockeredit.KindStackRemove
		}
		name := r.PathValue("name")
		valid := dockeredit.ValidStackName(name)
		if valid {
			ev.Name = name
		}
		s.auth.RequireElevated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ev.Outcome = "success"
			switch {
			case !valid:
				ev.Outcome = "invalid"
				httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
			case s.edit == nil:
				ev.Outcome = "unavailable"
				httpjson.Error(w, http.StatusServiceUnavailable, "stack_unavailable")
			default:
				if err := handle(w, r, &ev); err != nil {
					s.stackFailure(w, r, &ev, err)
				}
			}
		})).ServeHTTP(w, r)
		s.audit.Edit(r, ev)
	})
}

// acquireLargeBody takes one of the stackLargeBodies slots without
// waiting (ST-37).
func (s *Server) acquireLargeBody() (release func(), ok bool) {
	select {
	case s.stackBodies <- struct{}{}:
		return func() { <-s.stackBodies }, true
	default:
		return nil, false
	}
}

// stackRateLimited answers a request beyond the large-body slots.
func stackRateLimited(w http.ResponseWriter, ev *dockeredit.AuditEvent) {
	ev.Outcome = "rate_limited"
	w.Header().Set("Retry-After", "2")
	httpjson.Error(w, http.StatusTooManyRequests, httpjson.CodeRateLimited)
}

// stackInvalidBody answers an undecodable or oversized request body.
func stackInvalidBody(w http.ResponseWriter, ev *dockeredit.AuditEvent) {
	ev.Outcome = "invalid"
	httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
}

// auditStackFindings records codes and paths of findings, never values.
func auditStackFindings(ev *dockeredit.AuditEvent, fs []dockeredit.StackFinding) {
	for _, f := range fs {
		ev.Codes = append(ev.Codes, f.Code)
		ev.Paths = append(ev.Paths, f.Path)
	}
}

// stackList serves GET /api/docker/stacks (session).
func (s *Server) stackList(w http.ResponseWriter, r *http.Request) {
	if s.edit == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, "stack_unavailable")
		return
	}
	var out dockeredit.StackList
	err := s.edit.StackList(r.Context(), &out)
	if err == nil {
		err = checkStackList(&out)
	}
	if err != nil {
		s.stackFailure(w, r, &dockeredit.AuditEvent{}, err)
		return
	}
	httpjson.Write(w, http.StatusOK, out)
}

// stackStatus serves GET /api/docker/stacks/{name}/status (session).
func (s *Server) stackStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !dockeredit.ValidStackName(name) {
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	}
	if s.edit == nil {
		httpjson.Error(w, http.StatusServiceUnavailable, "stack_unavailable")
		return
	}
	var out dockeredit.StackStatus
	err := s.edit.StackStatus(r.Context(), name, &out)
	if err == nil {
		if err = checkStackStatus(&out); err == nil && out.Name != name {
			err = stackBad("name")
		}
	}
	if err != nil {
		s.stackFailure(w, r, &dockeredit.AuditEvent{}, err)
		return
	}
	httpjson.Write(w, http.StatusOK, out)
}

// stackGet serves GET /api/docker/stacks/{name}. It is audited because
// the draft can contain secrets (§16); the YAML never enters the event.
func (s *Server) stackGet(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	var out dockeredit.StackDetails
	if err := s.edit.StackGet(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), &out); err != nil {
		return err
	}
	if err := checkStackDetails(&out, ev.Name); err != nil {
		return err
	}
	if out.Draft != nil {
		ev.Revision = out.Draft.Revision
	}
	if out.Deployed != nil {
		ev.DeployedRevision = out.Deployed.Revision
	}
	httpjson.Write(w, http.StatusOK, out) // Cache-Control: no-store (E5)
	return nil
}

// decodeStackYAML reads a save or validate body in one of the large-body
// slots. It returns ok=false after answering the request itself.
func (s *Server) decodeStackYAML(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent,
	decode func(*http.Request) (string, error)) (yaml string, release func(), ok bool) {
	if !editMediaType(w, r, ev) {
		return "", nil, false
	}
	release, ok = s.acquireLargeBody()
	if !ok {
		stackRateLimited(w, ev)
		return "", nil, false
	}
	yaml, err := decode(r)
	if err != nil || !validStackYAML(yaml) {
		release()
		stackInvalidBody(w, ev)
		return "", nil, false
	}
	return yaml, release, true
}

// stackSave serves PUT /api/docker/stacks/{name}. The slot is held until
// the helper answered, which also bounds the forwarded copies in memory.
func (s *Server) stackSave(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	var base string
	var directory *string
	yaml, release, ok := s.decodeStackYAML(w, r, ev, func(r *http.Request) (string, error) {
		req, err := dockeredit.DecodeStackSave(largeBody(w, r, maxStackBody+1))
		if err != nil {
			return "", err
		}
		base, directory = req.BaseRevision, req.ProjectDirectory
		return req.YAML, nil
	})
	if !ok {
		return nil
	}
	defer release()
	var out helperapi.StackSaveResult
	err := s.edit.StackSave(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()),
		&helperapi.StackSaveBody{YAML: yaml, BaseRevision: base, ProjectDirectory: directory}, &out)
	if err != nil {
		return err
	}
	if err := checkStackSave(&out); err != nil {
		return err
	}
	ev.Revision = out.Revision
	auditStackFindings(ev, out.Findings)
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// stackPrepare serves POST /api/docker/stacks/{name}/prepare.
func (s *Server) stackPrepare(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	release, ok := s.acquireLargeBody()
	if !ok {
		stackRateLimited(w, ev)
		return nil
	}
	defer release()
	req, err := dockeredit.DecodeStackPrepare(largeBody(w, r, dockeredit.MaxStackPrepareBody+1))
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	var out helperapi.StackPrepareResult
	if err := s.edit.StackPrepare(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req, &out); err != nil {
		return err
	}
	if err := checkStackPrepare(&out); err != nil {
		return err
	}
	auditStackFindings(ev, out.Findings)
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// stackImport serves POST /api/docker/stacks/{name}/import.
func (s *Server) stackImport(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	yaml, release, ok := s.decodeStackYAML(w, r, ev, func(r *http.Request) (string, error) {
		return dockeredit.DecodeStackValidate(largeBody(w, r, maxStackBody+1))
	})
	if !ok {
		return nil
	}
	defer release()
	var out dockeredit.StackImportResult
	err := s.edit.StackImport(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()),
		&helperapi.StackValidateBody{YAML: yaml}, &out)
	if err != nil {
		return err
	}
	if err := checkStackImport(&out); err != nil {
		return err
	}
	ev.Revision = out.Revision
	auditStackFindings(ev, out.Findings)
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// stackValidate serves POST /api/docker/stacks/{name}/validate.
func (s *Server) stackValidate(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	var directory string
	yaml, release, ok := s.decodeStackYAML(w, r, ev, func(r *http.Request) (string, error) {
		yaml, dir, err := dockeredit.DecodeStackValidateRequest(largeBody(w, r, maxStackBody+1))
		directory = dir
		return yaml, err
	})
	if !ok {
		return nil
	}
	defer release()
	var out dockeredit.StackValidateResult
	if err := s.edit.StackValidate(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()),
		&helperapi.StackValidateBody{YAML: yaml, ProjectDirectory: directory}, &out); err != nil {
		return err
	}
	if err := checkStackValidate(&out); err != nil {
		return err
	}
	auditStackFindings(ev, out.Findings)
	for _, m := range out.MissingImages {
		ev.Codes = append(ev.Codes, dockeredit.ErrCodeImageMissing)
		ev.Paths = append(ev.Paths, "services."+m.Service)
	}
	if !out.Valid {
		ev.Outcome = "invalid"
	}
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// stackPreview serves POST /api/docker/stacks/{name}/preview (body ≤ 1 KiB
// within the global limit). The nonce of the answer is never stored or
// logged; the audit event takes the plan like the helper's (§16).
func (s *Server) stackPreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeStackPreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackPreviewBody+1))
	if _, outOfRange := errors.AsType[*dockeredit.Error](err); outOfRange {
		// Well-formed body with a value outside its range, as in the helper.
		ev.Outcome = "invalid"
		httpjson.Write(w, http.StatusUnprocessableEntity, stackErrorBody{Error: httpjson.CodeInvalidInput,
			Findings: []dockeredit.StackFinding{{Code: dockeredit.CodeInvalidValue, Path: "request"}}})
		return nil
	}
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	ev.Revision = req.Revision
	var out dockeredit.StackPreviewResult
	if err := s.edit.StackPreview(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req, &out); err != nil {
		return err
	}
	if err := checkStackPreview(&out, ev.Name, req); err != nil {
		return err
	}
	helperapi.AuditStackPreview(ev, &out)
	httpjson.Write(w, http.StatusOK, out) // Cache-Control: no-store (E5)
	return nil
}

// stackApply serves POST /api/docker/stacks/{name}/apply. The helper
// consumes the nonce before it compares the name.
func (s *Server) stackApply(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	var out helperapi.StackJob
	if err := s.edit.StackApply(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req, &out); err != nil {
		return err
	}
	if !editJobID.MatchString(out.JobID) {
		return stackBad("jobId")
	}
	ev.JobID = out.JobID
	httpjson.Write(w, http.StatusAccepted, out)
	return nil
}

// stackRemovePreview serves POST /api/docker/stacks/{name}/remove/preview
// (stack-remove spec §2). The audit names every planned object.
func (s *Server) stackRemovePreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeStackRemovePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackRemoveBody))
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	var out dockeredit.StackRemovePreview
	if err := s.edit.StackRemovePreview(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req, &out); err != nil {
		return err
	}
	if err := checkStackRemovePreview(&out, ev.Name, req); err != nil {
		return err
	}
	events := dockeredit.StackRemovePreviewEvents(*ev, &out)
	*ev = events[0] // written by stackRoute
	for _, more := range events[1:] {
		s.audit.Edit(r, more)
	}
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// stackRemove serves POST /api/docker/stacks/{name}/remove.
func (s *Server) stackRemove(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	var out helperapi.StackJob
	if err := s.edit.StackRemove(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req, &out); err != nil {
		return err
	}
	if !editJobID.MatchString(out.JobID) {
		return stackBad("jobId")
	}
	ev.JobID = out.JobID
	httpjson.Write(w, http.StatusAccepted, out)
	return nil
}

// stackUpdatePreview serves POST /api/docker/stacks/{name}/update/preview
// (container-update spec §9).
func (s *Server) stackUpdatePreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeStackUpdatePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackUpdatePreviewBody+1))
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	// The preview asks the registry and outlasts the server's WriteTimeout;
	// an unsupported writer keeps the server deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(helperapi.StackUpdatePreviewClientTimeout + 5*time.Second))
	var out dockeredit.StackPreviewResult
	if err := s.edit.StackUpdatePreview(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req, &out); err != nil {
		return err
	}
	if err := checkStackUpdatePreview(&out, ev.Name, req); err != nil {
		return err
	}
	for _, sv := range out.Services {
		if sv.Impact != nil && sv.Impact.Changes != nil {
			ev.ChangedFiles += sv.Impact.Changes.Total
		}
	}
	ev.Revision = out.Revision
	helperapi.AuditStackPreview(ev, &out)
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// stackUpdateApply serves POST /api/docker/stacks/{name}/update/apply.
func (s *Server) stackUpdateApply(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeUpdateApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxUpdateApplyBody+1))
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	var out helperapi.StackJob
	if err := s.edit.StackUpdateApply(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req, &out); err != nil {
		return err
	}
	if !editJobID.MatchString(out.JobID) {
		return stackBad("jobId")
	}
	ev.JobID = out.JobID
	httpjson.Write(w, http.StatusAccepted, out)
	return nil
}

// stackDiscardPreview serves POST /api/docker/stacks/{name}/discard/preview
// with an empty body.
func (s *Server) stackDiscardPreview(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !emptyRequestBody(w, r) {
		stackInvalidBody(w, ev)
		return nil
	}
	var out dockeredit.StackDiscardPreview
	if err := s.edit.StackDiscardPreview(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), &out); err != nil {
		return err
	}
	if err := checkStackDiscardPreview(&out, ev.Name); err != nil {
		return err
	}
	ev.Revision = out.Revision
	httpjson.Write(w, http.StatusOK, out)
	return nil
}

// stackDiscard serves POST /api/docker/stacks/{name}/discard.
func (s *Server) stackDiscard(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent) error {
	if !editMediaType(w, r, ev) {
		return nil
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody+1))
	if err != nil {
		stackInvalidBody(w, ev)
		return nil
	}
	if err := s.edit.StackDiscard(r.Context(), ev.Name, auth.ElevationTokenFrom(r.Context()), req); err != nil {
		return err
	}
	ev.Outcome = "discarded"
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// stackJob serves GET /api/docker/stack-jobs/{jobId} behind
// RequireElevatedNoExtend: polling never extends the elevation. An
// expired grant answers 403 elevation_required, and the UI stops polling
// (D4-3). The first status with an outcome is audited as apply_end.
func (s *Server) stackJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("jobId")
	ev := dockeredit.AuditEvent{Operation: "job", Kind: dockeredit.KindStack}
	switch {
	case !editJobID.MatchString(id):
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return
	case s.edit == nil:
		httpjson.Error(w, http.StatusServiceUnavailable, "stack_unavailable")
		return
	}
	var out dockeredit.StackJobStatus
	err := s.edit.StackJobStatus(r.Context(), id, auth.ElevationTokenFrom(r.Context()), &out)
	if err == nil {
		err = checkStackJob(&out, id)
	}
	if err != nil {
		s.stackFailure(w, r, &ev, err)
		return
	}
	if out.Outcome != nil && s.stackEnds.first(id) {
		s.auditStackEnd(r, &out)
	}
	httpjson.Write(w, http.StatusOK, out)
}

// auditStackEnd writes docker_stack_apply_end, for a removal
// docker_stack_remove_end, for the end of a job seen by dockpitd: job,
// outcome, failed service and step, code and notes, for a removal also the
// result per object. The container IDs, subnets and duration are in the
// helper's own end event.
func (s *Server) auditStackEnd(r *http.Request, st *dockeredit.StackJobStatus) {
	ev := dockeredit.AuditEvent{Operation: "apply_end", Kind: st.Kind, User: auth.UserFrom(r.Context()),
		Name: st.Stack, JobID: st.JobID, Outcome: *st.Outcome, Step: st.Step, Note: strings.Join(st.Notes, ",")}
	if len(st.Hints) > 0 {
		ev.Hints, ev.Severity = st.Hints, "warn"
	}
	if st.CurrentService != "" && st.Step != "" {
		ev.Step = st.CurrentService + ":" + st.Step
	}
	if st.Code != "" {
		ev.Codes = []string{st.Code}
	}
	if st.Kind != dockeredit.KindStackRemove {
		s.audit.Edit(r, ev)
		return
	}
	ev.Operation = "remove_end"
	for _, part := range dockeredit.StackRemoveEndEvents(ev, st.Objects) {
		s.audit.Edit(r, part)
	}
}

// stackFailure answers a failed stack operation through the whitelist;
// details go to the server log only, never helper bodies or YAML.
func (s *Server) stackFailure(w http.ResponseWriter, r *http.Request, ev *dockeredit.AuditEvent, err error) {
	var f *helperapi.StackFailure
	switch {
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = "unavailable"
		s.log.WarnContext(r.Context(), "stack helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case errors.Is(err, errStackProjection):
		ev.Outcome = "unavailable"
		s.log.WarnContext(r.Context(), "helper stack answer rejected", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return
	case !errors.As(err, &f):
		ev.Outcome = "unavailable"
		s.log.ErrorContext(r.Context(), "stack helper response failed", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeDockerError)
		return
	}
	status, body := publicStackError(f)
	code := string(body.Error)
	ev.Outcome = stackOutcomes[code]
	switch code {
	case "elevation_required":
		s.auth.RejectElevation(r.Context())
	case "busy", "rate_limited", "too_many_confirmations":
		w.Header().Set("Retry-After", "2")
	case "docker_error":
		s.log.WarnContext(r.Context(), "unexpected stack helper answer", "status", f.Status)
	}
	auditStackFindings(ev, body.Findings)
	for _, m := range body.MissingImages {
		ev.Codes = append(ev.Codes, dockeredit.ErrCodeImageMissing)
		ev.Paths = append(ev.Paths, "services."+m.Service)
	}
	httpjson.Write(w, status, body)
}
