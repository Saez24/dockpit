// Image pull operations (spec docs/specs/image-pull.md §5).
package helperapi

import (
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/imagepull"
)

// pullErrorBody is the error response of the pull routes.
type pullErrorBody struct {
	Error      string                 `json:"error"`
	Violations []dockeredit.Violation `json:"violations,omitempty"`
	ImageID    string                 `json:"imageId,omitempty"`
}

// registerPullRoutes adds the four pull operations of spec §5.
func (s *Server) registerPullRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/docker/images/pull/config", s.handlePullConfig)
	mux.HandleFunc("POST /v1/docker/images/pull", s.handlePull)
	mux.HandleFunc("GET /v1/docker/image-pulls/{jobId}", s.handlePullStatus)
	mux.HandleFunc("POST /v1/docker/image-pulls/{jobId}/cancel", s.handlePullCancel)
}

func (s *Server) pullAudit(ev imagepull.AuditEvent) {
	if s.PullAudit != nil {
		s.PullAudit(ev)
	}
}

// pullElevated checks the grant. extend selects use() (pull, cancel) or
// peek() (config, status), so polling never extends it (IP-1). A failed
// check is audited as denied and answered with 403.
func (s *Server) pullElevated(w http.ResponseWriter, r *http.Request, op string, extend bool) (string, bool) {
	token, now := bearer(r), time.Now()
	user := ""
	if extend {
		user = s.elevations.use(token, now)
	} else {
		user = s.elevations.peek(token, now)
	}
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		ev := imagepull.AuditEvent{Operation: op, Outcome: "denied"}
		if imagepull.ReJobID.MatchString(r.PathValue("jobId")) {
			ev.JobID = r.PathValue("jobId")
		}
		s.pullAudit(ev)
		http.Error(w, "elevation required", http.StatusForbidden)
		return "", false
	}
	return user, true
}

// handlePullConfig serves GET /v1/docker/images/pull/config.
func (s *Server) handlePullConfig(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pullElevated(w, r, imagepull.OpConfig, false); !ok {
		return
	}
	writeEdit(w, http.StatusOK, s.Pull.Config())
}

// handlePull serves POST /v1/docker/images/pull: strict {"ref"} of at most
// 1 KiB, then the checks of spec §5.1 in the service.
func (s *Server) handlePull(w http.ResponseWriter, r *http.Request) {
	user, ok := s.pullElevated(w, r, imagepull.OpStart, true)
	if !ok {
		return
	}
	var req imagepull.Request
	if err := httpjson.Decode(w, r, &req, imagepull.MaxBody); err != nil {
		s.pullAudit(imagepull.AuditEvent{Operation: imagepull.OpStart, Outcome: "invalid", User: user})
		if errors.Is(err, httpjson.ErrMediaType) {
			http.Error(w, "content type", http.StatusUnsupportedMediaType)
			return
		}
		writeEdit(w, http.StatusBadRequest, pullErrorBody{Error: imagepull.CodeInvalidInput})
		return
	}
	res, created, err := s.Pull.Pull(r.Context(), user, req.Ref)
	if err != nil {
		s.pullError(w, err)
		return
	}
	status := http.StatusAccepted
	if !created {
		status = http.StatusOK // the running pull of the same user and reference
	}
	writeEdit(w, status, res)
}

// handlePullStatus serves GET /v1/docker/image-pulls/{jobId}; only the
// user who started the job sees it.
func (s *Server) handlePullStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := s.pullElevated(w, r, imagepull.OpStatus, false)
	if !ok {
		return
	}
	st, err := s.Pull.Status(user, r.PathValue("jobId"))
	if err != nil {
		s.pullError(w, err)
		return
	}
	writeEdit(w, http.StatusOK, st)
}

// handlePullCancel serves POST /v1/docker/image-pulls/{jobId}/cancel with
// an empty body.
func (s *Server) handlePullCancel(w http.ResponseWriter, r *http.Request) {
	user, ok := s.pullElevated(w, r, imagepull.OpCancel, true)
	if !ok {
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		writeEdit(w, http.StatusBadRequest, pullErrorBody{Error: imagepull.CodeInvalidInput})
		return
	}
	if err := s.Pull.Cancel(user, r.PathValue("jobId")); err != nil {
		s.pullError(w, err)
		return
	}
	writeEdit(w, http.StatusAccepted, struct{}{})
}

// pullError writes a classified pull error; details go to the log only.
func (s *Server) pullError(w http.ResponseWriter, err error) {
	var e *imagepull.Error
	if !errors.As(err, &e) {
		log.Printf("image pull: %v", err)
		writeEdit(w, http.StatusInternalServerError, pullErrorBody{Error: "internal"})
		return
	}
	if e.Status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "10")
	}
	writeEdit(w, e.Status, pullErrorBody{Error: e.Code, Violations: e.Violations, ImageID: e.ImageID})
}
