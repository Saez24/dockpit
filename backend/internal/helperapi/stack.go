package helperapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/reqinfo"
)

func (s *Server) registerStackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/docker/stacks", s.handleStackList)
	mux.HandleFunc("GET /v1/docker/stacks/{name}/status", s.handleStackStatus)
	mux.HandleFunc("GET /v1/docker/stacks/{name}", s.stackElevated("stack_get", s.handleStackGet))
	mux.HandleFunc("PUT /v1/docker/stacks/{name}", s.stackElevated("stack_save", s.handleStackSave))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/import", s.stackElevated("stack_import", s.handleStackImport))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/prepare", s.stackElevated("stack_prepare", s.handleStackPrepare))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/validate", s.stackElevated("stack_validate", s.handleStackValidate))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/preview", s.stackElevated("stack_preview", s.handleStackPreview))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/discard/preview", s.stackElevated("stack_discard_preview", s.handleStackDiscardPreview))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/discard", s.stackElevated("stack_discard", s.handleStackDiscard))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/apply", s.stackElevated("stack_apply_start", s.handleStackApply))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/update/preview", s.stackElevated("stack_update_preview", s.handleStackUpdatePreview))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/update/apply", s.stackElevated("stack_update_apply_start", s.handleStackUpdateApply))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/remove/preview", s.stackElevated("stack_remove_preview", s.handleStackRemovePreview))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/remove", s.stackElevated("stack_remove_start", s.handleStackRemove))
	mux.HandleFunc("GET /v1/docker/stack-jobs/{jobId}", s.handleStackJob)
}

// reStackJobID is the job ID of the status route (stack spec §8).
var reStackJobID = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// handleStackApply serves docker.stack.apply (stack spec §11.2). The body
// is {"confirmNonce","confirmName"} with at most 1 KiB; the nonce is
// consumed only after a parse slot is free (SA-8.1).
func (s *Server) handleStackApply(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	jobID, err := s.Edit.ApplyStack(r.Context(), audit.User, grant, audit.Name, req, audit)
	s.auditReleasesInactive(audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeEdit(w, http.StatusAccepted, struct {
		JobID string `json:"jobId"`
	}{JobID: jobID})
}

// handleStackRemovePreview serves docker.stack.remove.preview (stack-remove
// spec §2, §4). The audit names every planned object, never cut (§9).
func (s *Server) handleStackRemovePreview(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeStackRemovePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackRemoveBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid, Err: err})
		return
	}
	result, err := s.Edit.PreviewStackRemove(r.Context(), audit.User, grant, audit.Name, req)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome = "success"
	events := dockeredit.StackRemovePreviewEvents(*audit, result)
	*audit = events[0] // written by the deferred editAudit of stackElevated
	for _, ev := range events[1:] {
		s.editAudit(ev)
	}
	if !writeStackJSON(w, result, maxStackPreviewResponse) {
		audit.Outcome = "invalid"
	}
}

// handleStackRemove serves docker.stack.remove. The service writes
// remove_start itself, before the first Docker write (RM-2), so an accepted
// removal leaves nothing for stackElevated to record.
func (s *Server) handleStackRemove(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	jobID, err := s.Edit.RemoveStack(r.Context(), audit.User, grant, audit.Name, req, audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Operation = "" // already recorded
	w.Header().Set("Cache-Control", "no-store")
	writeEdit(w, http.StatusAccepted, struct {
		JobID string `json:"jobId"`
	}{JobID: jobID})
}

// stackUpdateWriteWindow is the write deadline of the update preview: its
// budget, registry queries included, exceeds the server's WriteTimeout.
const stackUpdateWriteWindow = dockeredit.StackUpdatePreviewBudget + 10*time.Second

// handleStackUpdatePreview serves docker.stack.update.preview
// (container-update spec §7.1, §9).
func (s *Server) handleStackUpdatePreview(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeStackUpdatePreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackUpdatePreviewBody+1))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid, Err: err})
		return
	}
	// An unsupported writer keeps the server deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(stackUpdateWriteWindow))
	result, err := s.Edit.PreviewStackUpdateAudited(r.Context(), audit.User, grant, audit.Name, req, audit)
	s.auditReleasesInactive(audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome, audit.Revision = "success", result.Revision
	AuditStackPreview(audit, result)
	if !writeStackJSON(w, result, maxStackPreviewResponse) {
		audit.Outcome = "invalid"
	}
}

// handleStackUpdateApply serves docker.stack.update.apply.
func (s *Server) handleStackUpdateApply(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeUpdateApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxUpdateApplyBody+1))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	jobID, err := s.Edit.ApplyStackUpdate(r.Context(), audit.User, grant, audit.Name, req, audit)
	s.auditReleasesInactive(audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeEdit(w, http.StatusAccepted, struct {
		JobID string `json:"jobId"`
	}{JobID: jobID})
}

// handleStackJob serves docker.stack.job: the status of a stack job of the
// grant's user. The grant is read with peek(), so polling never extends
// it (IP-1); only a denied request is audited.
func (s *Server) handleStackJob(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("jobId")
	if !reStackJobID.MatchString(jobID) {
		http.NotFound(w, r)
		return
	}
	if !s.Edit.StackAvailable() {
		stackError(w, nil, &dockeredit.Error{Code: dockeredit.ErrCodeStackUnavailable})
		return
	}
	user := s.elevations.peek(bearer(r), time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.editAudit(dockeredit.AuditEvent{Operation: "stack_denied", Kind: dockeredit.KindStack, Outcome: "denied", User: user, JobID: jobID, RequestID: reqinfo.ID(r.Context())})
		writeEdit(w, http.StatusForbidden, editErrorBody{Error: "elevation_required"})
		return
	}
	st, err := s.Edit.StackJobStatus(user, jobID)
	if err != nil {
		stackError(w, nil, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeStackJSON(w, st, maxEditResponse)
}

type elevatedStackHandler func(http.ResponseWriter, *http.Request, *dockeredit.AuditEvent, [sha256.Size]byte)

// stackElevated checks the route and elevation before looking at the body,
// rate limits or nonce. It records exactly one bounded event per request.
func (s *Server) stackElevated(op string, handle elevatedStackHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !dockeredit.ValidStackName(name) {
			http.NotFound(w, r)
			return
		}
		audit := &dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindStack, Name: name, RequestID: reqinfo.ID(r.Context())}
		switch {
		case strings.HasPrefix(op, "stack_update_"):
			audit.Kind = dockeredit.KindStackUpdate
		case strings.HasPrefix(op, "stack_remove_"):
			audit.Kind = dockeredit.KindStackRemove
		}
		defer func() {
			if audit.Operation != "" {
				s.editAudit(*audit)
			}
		}()
		if !s.Edit.StackAvailable() {
			stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeStackUnavailable})
			return
		}
		token := bearer(r)
		user := s.elevations.use(token, time.Now())
		audit.User = user
		if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
			audit.Operation, audit.Outcome = "stack_denied", "denied"
			writeEdit(w, http.StatusForbidden, editErrorBody{Error: "elevation_required"})
			return
		}
		handle(w, r, audit, sha256.Sum256([]byte(token)))
	}
}

func (s *Server) handleStackList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Edit.ListStacks(r.Context())
	if err != nil {
		stackError(w, nil, err)
		return
	}
	writeStackJSON(w, list, maxEditResponse)
}

func (s *Server) handleStackStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !dockeredit.ValidStackName(name) {
		http.NotFound(w, r)
		return
	}
	status, err := s.Edit.StatusStack(r.Context(), name)
	if err != nil {
		stackError(w, nil, err)
		return
	}
	writeStackJSON(w, status, maxEditResponse)
}

func (s *Server) handleStackGet(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, _ [sha256.Size]byte) {
	result, err := s.Edit.GetStack(audit.Name)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	if result.Draft != nil && s.Edit.StackParse != nil {
		def, _, ok := s.Edit.StackParse(r.Context(), []byte(result.Draft.YAML), audit.Name)
		if ok {
			result.AvailableProfiles = def.AvailableProfiles()
		}
	}
	audit.Outcome = "success"
	if !writeStackJSON(w, result, maxEditResponse) {
		audit.Outcome = "invalid"
	}
}

func (s *Server) handleStackSave(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, _ [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeStackSave(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackSaveBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	if err := s.Edit.BeginStackSave(audit.User); err != nil {
		stackError(w, audit, err)
		return
	}
	var def *dockeredit.StackDefinition
	var findings []dockeredit.StackFinding
	var ok bool
	switch {
	case s.Edit.StackParse != nil:
		def, findings, ok = s.Edit.StackParse(r.Context(), []byte(req.YAML), audit.Name)
	case s.StackParse != nil:
		findings, ok = s.StackParse(r.Context(), []byte(req.YAML), audit.Name)
	default:
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeStackUnavailable})
		return
	}
	if !ok {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeRateLimited})
		return
	}
	if findings == nil {
		findings = []dockeredit.StackFinding{}
	}
	for _, f := range findings {
		audit.Codes = append(audit.Codes, f.Code)
		audit.Paths = append(audit.Paths, f.Path)
	}
	if len(findings) > 0 && findings[0].Structural {
		audit.Outcome = "invalid"
		w.Header().Set("Cache-Control", "no-store")
		// The findings are bounded by the parser and contain no raw specimens.
		writeEdit(w, http.StatusUnprocessableEntity, struct {
			Error    string                    `json:"error"`
			Findings []dockeredit.StackFinding `json:"findings"`
		}{Error: dockeredit.ErrCodeYAMLInvalid, Findings: findings})
		return
	}
	revision, deployedRevision, err := s.Edit.SaveStackAudited(r.Context(), audit.User, audit.Name, req, audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome, audit.Revision, audit.DeployedRevision = "success", revision, deployedRevision
	if !writeStackJSON(w, StackSaveResult{Revision: revision, Findings: findings, AvailableProfiles: def.AvailableProfiles()}, maxStackSaveResponse) {
		audit.Outcome = "invalid"
	}
}

// handleStackPrepare normalizes explicitly supplied Compose inputs in memory.
func (s *Server) handleStackPrepare(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, _ [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeStackPrepare(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackPrepareBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	if s.StackPrepare == nil || s.Edit.StackParse == nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeStackUnavailable})
		return
	}
	raw, findings := s.StackPrepare([]byte(req.YAML), audit.Name, req.ProjectDirectory, req.EnvFiles)
	if len(findings) == 1 && findings[0].Code == dockeredit.ErrCodeRateLimited {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeRateLimited})
		return
	}
	if raw == nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeStackInvalid, Stack: &dockeredit.StackFailure{Findings: findings}})
		return
	}
	def, findings, ok := s.Edit.StackParse(r.Context(), raw, audit.Name)
	if !ok {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeRateLimited})
		return
	}
	if def == nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeStackInvalid, Stack: &dockeredit.StackFailure{Findings: findings}})
		return
	}
	if findings == nil {
		findings = []dockeredit.StackFinding{}
	}
	audit.Outcome = "success"
	auditFindings(audit, findings)
	if !writeStackJSON(w, StackPrepareResult{YAML: string(raw), AvailableProfiles: def.AvailableProfiles(), Findings: findings}, maxStackPrepareResponse) {
		audit.Outcome = "invalid"
	}
}

// handleStackImport adopts an existing Compose project using an uploaded draft.
func (s *Server) handleStackImport(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, _ [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	yaml, err := dockeredit.DecodeStackValidate(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackValidateBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	result, err := s.Edit.ImportStackAudited(r.Context(), audit.User, audit.Name, yaml, audit)
	s.auditReleasesInactive(audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome, audit.Revision = "success", result.Revision
	auditFindings(audit, result.Findings)
	if !writeStackJSON(w, result, maxStackImportResponse) {
		audit.Outcome = "invalid"
	}
}

// Response limits of validate and preview (stack spec §8, ST-16).
const (
	maxStackValidateResponse = 256 << 10
	maxStackPreviewResponse  = 2 << 20
)

func (s *Server) handleStackValidate(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, _ [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	yaml, projectDirectory, err := dockeredit.DecodeStackValidateRequest(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackValidateBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid, Err: err})
		return
	}
	result, err := s.Edit.ValidateStackAudited(r.Context(), audit.User, audit.Name, yaml, projectDirectory, audit)
	s.auditReleasesInactive(audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	auditFindings(audit, result.Findings)
	audit.Outcome = "success"
	if !result.Valid {
		audit.Outcome = "invalid"
	}
	if !writeStackJSON(w, result, maxStackValidateResponse) {
		audit.Outcome = "invalid"
	}
}

func (s *Server) handleStackPreview(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeStackPreview(http.MaxBytesReader(w, r.Body, dockeredit.MaxStackPreviewBody))
	var outOfRange *dockeredit.Error
	if errors.As(err, &outOfRange) {
		// Well-formed body with a value outside its range: 422 (§9 step 2).
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid, Stack: &dockeredit.StackFailure{
			Findings: []dockeredit.StackFinding{{Code: dockeredit.CodeInvalidValue, Path: "request"}},
		}})
		return
	}
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid, Err: err})
		return
	}
	audit.Revision = req.Revision
	result, err := s.Edit.PreviewStackAudited(r.Context(), audit.User, grant, audit.Name, req, audit)
	s.auditReleasesInactive(audit)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome = "success"
	AuditStackPreview(audit, result)
	if !writeStackJSON(w, result, maxStackPreviewResponse) {
		audit.Outcome = "invalid"
	}
}

// AuditStackPreview records per service the action, container and image
// and only the privilege-relevant changes of M3, never env or label values,
// command, entrypoint or health check test (stack spec §16).
func AuditStackPreview(audit *dockeredit.AuditEvent, result *dockeredit.StackPreviewResult) {
	audit.Values = map[string][2]string{}
	var changed []string
	for _, svc := range result.Services {
		prefix := "services." + svc.Service
		audit.Codes = append(audit.Codes, svc.Action)
		audit.Paths = append(audit.Paths, prefix)
		audit.Values[prefix+".container"] = [2]string{svc.OldID, svc.ContainerName}
		audit.Values[prefix+".image"] = [2]string{"", svc.Image + "@" + svc.ImageID}
		for _, c := range svc.Changes {
			// Every changed path like edit, sensitive ones too; values
			// only where AuditValue allows.
			changed = append(changed, prefix+"."+c.Path)
			if dockeredit.AuditValue(c) {
				audit.Values[prefix+"."+c.Path] = [2]string{c.Old, c.New}
			}
		}
	}
	// Stack update: the moved tags and what the new images change.
	for _, u := range result.Updates {
		audit.Values["tags."+u.Ref] = [2]string{u.TagImageID, u.NewImageID}
		audit.Values["tags."+u.Ref+".digest"] = [2]string{"", u.RemoteDigest}
	}
	for _, svc := range result.Services {
		if svc.ImageChanges != nil {
			dockeredit.AuditImageChanges(audit, svc.Service, *svc.ImageChanges)
		}
	}
	if result.Updates != nil {
		audit.Warnings = append(audit.Warnings, result.Warnings...)
		for _, svc := range result.Services {
			if len(svc.Warnings) > 0 {
				audit.Values["services."+svc.Service+".warnings"] = [2]string{"", strings.Join(svc.Warnings, ",")}
			}
		}
	}
	for _, n := range result.NetworksCreated {
		audit.Values["networks."+n.Name] = [2]string{"", strings.Join(n.Subnets, ",")}
	}
	for _, f := range result.FoldersCreated {
		audit.Folders = append(audit.Folders, f.Path)
	}
	for _, v := range result.VolumesCreated {
		audit.Paths = append(audit.Paths, "volumes."+v)
	}
	dockeredit.StackAuditValuePaths(audit, changed...)
}

func auditFindings(audit *dockeredit.AuditEvent, findings []dockeredit.StackFinding) {
	for _, f := range findings {
		audit.Codes = append(audit.Codes, f.Code)
		audit.Paths = append(audit.Paths, f.Path)
	}
}

func (s *Server) handleStackDiscardPreview(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !emptyBody(w, r) {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	preview, err := s.Edit.PreviewStackDiscard(r.Context(), audit.User, audit.Name, grant)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome, audit.Revision = "success", preview.Revision
	if !writeStackJSON(w, preview, maxEditResponse) {
		audit.Outcome = "invalid"
	}
}

func (s *Server) handleStackDiscard(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent, grant [sha256.Size]byte) {
	if !stackJSONRequest(w, r, audit) {
		return
	}
	req, err := dockeredit.DecodeApply(http.MaxBytesReader(w, r.Body, dockeredit.MaxApplyBody))
	if err != nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInvalid})
		return
	}
	rev, err := s.Edit.DiscardStack(r.Context(), audit.User, audit.Name, grant, req)
	audit.Revision = rev
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome = "discarded"
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func stackJSONRequest(w http.ResponseWriter, r *http.Request, audit *dockeredit.AuditEvent) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		audit.Outcome = "invalid"
		writeEdit(w, http.StatusUnsupportedMediaType, editErrorBody{Error: dockeredit.ErrCodeInvalid})
		return false
	}
	return true
}

// writeStackJSON leaves HTML characters unescaped so a maximal-length
// accepted draft can always be returned within the response byte limit.
func writeStackJSON(w http.ResponseWriter, result any, limit int) bool {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(result); err != nil || buf.Len() > limit {
		writeEdit(w, http.StatusInternalServerError, editErrorBody{Error: "internal"})
		return false
	}
	writeEditJSON(w, http.StatusOK, buf.Bytes())
	return true
}

type stackFailure struct {
	status  int
	outcome string
}

var stackFailures = map[string]stackFailure{
	dockeredit.ErrCodeInvalid:           {http.StatusBadRequest, "invalid"},
	dockeredit.ErrCodeDenied:            {http.StatusForbidden, "denied"},
	dockeredit.ErrCodeBusy:              {http.StatusConflict, "busy"},
	dockeredit.ErrCodeStackNotFound:     {http.StatusNotFound, "invalid"},
	dockeredit.ErrCodeStackStorage:      {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeStackExists:       {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeStackRevision:     {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeStackForeign:      {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeStackLimit:        {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodeStackDeployed:     {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeStackUnsupported:  {http.StatusUnprocessableEntity, "unavailable"},
	dockeredit.ErrCodeYAMLInvalid:       {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodeRateLimited:       {http.StatusTooManyRequests, "rate_limited"},
	dockeredit.ErrCodeTooManyNonces:     {http.StatusTooManyRequests, "rate_limited"},
	dockeredit.ErrCodeStackUnavailable:  {http.StatusServiceUnavailable, "unavailable"},
	dockeredit.ErrCodeDockerUnavailable: {http.StatusServiceUnavailable, "unavailable"},
	// Validate and preview (stack spec §9, §14).
	dockeredit.ErrCodeStackAmbiguous:    {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeStackServiceState: {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeConflict:          {http.StatusConflict, "conflict"},
	dockeredit.ErrCodePortInUse:         {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeStackInvalid:      {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodePolicy:            {http.StatusUnprocessableEntity, "policy_violation"},
	dockeredit.ErrCodeImageMissing:      {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodeNoChanges:         {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodeStackBudget:       {http.StatusUnprocessableEntity, "budget_exceeded"},
	// Apply and job status (stack spec §11.2, §11.6). edit_unsupported is
	// mapped to stack_unsupported by the service.
	dockeredit.ErrCodeEditInProgress: {http.StatusConflict, "conflict"},
	// Stack update (container-update spec §7.3).
	dockeredit.ErrCodeCheckDisabled:     {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodeUpdateUnsupported: {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodeNoUpdate:          {http.StatusUnprocessableEntity, "invalid"},
	dockeredit.ErrCodeCheckStale:        {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeAckRequired:       {http.StatusConflict, "denied"},
	dockeredit.ErrCodeStackOutOfSync:    {http.StatusConflict, "conflict"},
	dockeredit.ErrCodeNotFound:          {http.StatusNotFound, "invalid"},
}

// stackErrorBody is the error response of the stack routes. Only the
// structured, value-free details of [dockeredit.StackFailure] are added.
type stackErrorBody struct {
	Error string `json:"error"`
	*dockeredit.StackFailure
}

func stackError(w http.ResponseWriter, audit *dockeredit.AuditEvent, err error) {
	var classified *dockeredit.Error
	if errors.As(err, &classified) {
		if failure, ok := stackFailures[classified.Code]; ok {
			if audit != nil {
				audit.Outcome = failure.outcome
			}
			if classified.Err != nil {
				log.Printf("stack %s: %v", classified.Code, classified.Err)
			}
			if classified.Code == dockeredit.ErrCodeBusy || failure.status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "2")
			}
			status := failure.status
			if classified.Code == dockeredit.ErrCodeInvalid && classified.Stack != nil {
				status = http.StatusUnprocessableEntity // findings of step 11
			}
			if audit != nil && classified.Stack != nil {
				auditFindings(audit, classified.Stack.Findings)
				for _, m := range classified.Stack.MissingImages {
					audit.Codes = append(audit.Codes, dockeredit.ErrCodeImageMissing)
					audit.Paths = append(audit.Paths, "services."+m.Service)
				}
			}
			writeEdit(w, status, stackErrorBody{Error: classified.Code, StackFailure: classified.Stack})
			return
		}
	}
	// Unmapped codes and unclassified errors: details only in the log.
	if classified != nil && classified.Err != nil {
		log.Printf("stack %s: %v", classified.Code, classified.Err)
	} else if classified == nil && err != nil {
		log.Printf("stack: %v", err)
	}
	if audit != nil {
		audit.Outcome = "unavailable"
	}
	writeEdit(w, http.StatusInternalServerError, editErrorBody{Error: "internal"})
}
