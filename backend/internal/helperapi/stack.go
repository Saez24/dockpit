package helperapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/reqinfo"
)

func (s *Server) registerStackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/docker/stacks", s.handleStackList)
	mux.HandleFunc("GET /v1/docker/stacks/{name}/status", s.handleStackStatus)
	mux.HandleFunc("GET /v1/docker/stacks/{name}", s.stackElevated("stack_get", s.handleStackGet))
	mux.HandleFunc("PUT /v1/docker/stacks/{name}", s.stackElevated("stack_save", s.handleStackSave))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/discard/preview", s.stackElevated("stack_discard_preview", s.handleStackDiscardPreview))
	mux.HandleFunc("POST /v1/docker/stacks/{name}/discard", s.stackElevated("stack_discard", s.handleStackDiscard))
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
		audit := &dockeredit.AuditEvent{Operation: op, Kind: dockeredit.KindStack, Name: name, RequestID: reqinfo.NewID()}
		defer func() { s.editAudit(*audit) }()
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

func (s *Server) handleStackGet(w http.ResponseWriter, _ *http.Request, audit *dockeredit.AuditEvent, _ [sha256.Size]byte) {
	result, err := s.Edit.GetStack(audit.Name)
	if err != nil {
		stackError(w, audit, err)
		return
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
	if s.StackParse == nil {
		stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeStackUnavailable})
		return
	}
	findings, ok := s.StackParse(r.Context(), []byte(req.YAML), audit.Name)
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
	revision, deployedRevision, err := s.Edit.SaveStack(r.Context(), audit.User, audit.Name, req)
	if err != nil {
		stackError(w, audit, err)
		return
	}
	audit.Outcome, audit.Revision, audit.DeployedRevision = "success", revision, deployedRevision
	if !writeStackJSON(w, struct {
		Revision string                    `json:"revision"`
		Findings []dockeredit.StackFinding `json:"findings"`
	}{Revision: revision, Findings: findings}, 256<<10) {
		audit.Outcome = "invalid"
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
			writeEdit(w, failure.status, editErrorBody{Error: classified.Code})
			return
		}
	}
	if audit != nil {
		audit.Outcome = "unavailable"
	}
	writeEdit(w, http.StatusInternalServerError, editErrorBody{Error: "internal"})
}
