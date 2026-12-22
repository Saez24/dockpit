package api

import (
	"io"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
)

// Routes and projection of compose.deploy, compose.job and compose.job.cancel
// (docs/specs/stack-compose.md §4, §8).

const (
	// composeDeployWrite outlasts the helper's synchronous part.
	composeDeployWrite = helperapi.ComposeDeployTimeout + 5*time.Second

	maxJobServices = 64
	maxJobLines    = 500
	maxJobLine     = 1 << 10
)

func (s *Server) composeDeploy(c *composeRequest) error {
	req, err := composeBody(s, c, compose.MaxDeployBody, compose.DecodeDeploy)
	if err != nil {
		return err
	}
	// An unsupported writer keeps the server deadline.
	_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now().Add(composeDeployWrite))
	var out compose.DeployResult
	if err := s.edit.ComposeDeploy(c.r.Context(), c.name, c.token, &req, &out); err != nil {
		return err
	}
	if !compose.ValidJobID(out.JobID) {
		return errComposeProjection
	}
	c.ev.JobID = out.JobID
	w := c.w
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, http.StatusAccepted, out)
	return nil
}

// composeJob answers the polling of a job. It never extends the
// Verwaltungszugriff and only a refusal is audited.
func (s *Server) composeJob(w http.ResponseWriter, r *http.Request) {
	ev := compose.AuditEvent{Operation: compose.OpDenied, User: auth.UserFrom(r.Context()),
		Outcome: compose.OutcomeDenied}
	ran := false
	s.auth.RequireElevatedNoExtend(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran, ev.Operation = true, compose.OpGet
		id, from := r.PathValue("jobId"), r.URL.Query().Get("from")
		var line int64
		if from != "" {
			var ok bool
			if line, ok = jobLine(from); !ok {
				httpjson.Error(w, http.StatusBadRequest, compose.CodeBadRequest)
				return
			}
		}
		switch {
		case !compose.ValidJobID(id):
			httpjson.Error(w, http.StatusNotFound, compose.CodeJobNotFound)
			return
		case s.edit == nil:
			httpjson.Error(w, http.StatusServiceUnavailable, compose.CodeUnavailable)
			return
		}
		var out compose.JobStatus
		err := s.edit.ComposeJob(r.Context(), id, auth.ElevationTokenFrom(r.Context()), line, &out)
		if err == nil {
			err = checkComposeJob(&out, id)
		}
		if err != nil {
			s.composeFailure(w, r, &ev, err)
			return
		}
		writeComposeJSON(w, out)
	})).ServeHTTP(w, r)
	if !ran {
		s.audit.Compose(r, ev)
	}
}

// jobLine parses the from parameter: up to twelve digits.
func jobLine(v string) (int64, bool) {
	if len(v) > 12 {
		return 0, false
	}
	var n int64
	for _, c := range []byte(v) {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}

// composeCancel stops a running job.
func (s *Server) composeCancel() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := compose.AuditEvent{Operation: compose.OpJobCancel, User: auth.UserFrom(r.Context()),
			Outcome: compose.OutcomeDenied}
		id := r.PathValue("jobId")
		if compose.ValidJobID(id) {
			ev.JobID = id
		}
		ran := false
		s.auth.RequireElevated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ran, ev.Outcome = true, compose.OutcomeSuccess
			c := &composeRequest{w: w, r: r, token: auth.ElevationTokenFrom(r.Context()), ev: &ev}
			if err := s.cancelJob(c, id); err != nil {
				s.composeFailure(w, r, &ev, err)
			}
		})).ServeHTTP(w, r)
		if !ran {
			ev.Operation = compose.OpDenied
		}
		s.audit.Compose(r, ev)
	})
}

func (s *Server) cancelJob(c *composeRequest, id string) error {
	_, err := composeBody(s, c, compose.MaxSmallBody, func(r io.Reader) (struct{}, error) {
		return struct{}{}, compose.DecodeEmpty(r)
	})
	switch {
	case err != nil:
		return err
	case !compose.ValidJobID(id):
		return &compose.Error{Code: compose.CodeJobNotFound}
	case s.edit == nil:
		return &compose.Error{Code: compose.CodeUnavailable}
	}
	var out compose.CancelResult
	if err := s.edit.ComposeCancel(c.r.Context(), id, c.token, &out); err != nil {
		return err
	}
	if out.JobID != id || !compose.ValidName(out.Stack) {
		return errComposeProjection
	}
	c.ev.Stack = out.Stack
	writeComposeJSON(c.w, out)
	return nil
}

var (
	composePhases = setOf(compose.PhaseFolders, compose.PhaseUp, compose.PhaseVerify, compose.PhaseDone,
		compose.PhaseStopping, compose.PhaseStarting, compose.PhaseRemoving)
	composeJobReasons = setOf("", compose.JobReasonState, compose.JobReasonFolders, compose.JobReasonSandbox,
		compose.JobReasonUnit, compose.JobReasonUp, compose.JobReasonTimeout, compose.JobReasonVerify,
		compose.JobReasonStop, compose.JobReasonStart, compose.JobReasonRemove)
	composeServiceStates = setOf(compose.ServiceRunning, compose.ServiceCompleted, compose.ServiceDisabled,
		compose.ServiceStarting, compose.ServiceUnhealthy, compose.ServiceRestarting, compose.ServiceExited,
		compose.ServiceCreated, compose.ServicePaused, compose.ServiceDead, compose.ServiceMissing,
		compose.ServiceUnknown)
)

// checkComposeJob validates the state of the job id.
func checkComposeJob(out *compose.JobStatus, id string) error {
	count := func(n int) bool { return n >= 0 && n <= maxComposeCount }
	ok := out.JobID == id && compose.ValidName(out.Stack) && composePhases[out.Phase] &&
		compose.ValidOutcome(out.Outcome) && composeJobReasons[out.Reason] && out.Services != nil &&
		len(out.Services) <= maxJobServices && out.CreatedFolders != nil && len(out.CreatedFolders) <= maxJobServices &&
		!slices.ContainsFunc(out.CreatedFolders, func(p string) bool { return !printableDir(p) }) &&
		out.Lines != nil && len(out.Lines) <= maxJobLines && out.From >= 0 &&
		out.Next == out.From+int64(len(out.Lines)) && !out.StartedAt.IsZero() && validJobObjects(out)
	ok = ok && !slices.ContainsFunc(out.Lines, func(l string) bool { return len(l) > maxJobLine || !utf8.ValidString(l) })
	ok = ok && !slices.ContainsFunc(out.Services, func(s compose.ServiceStatus) bool {
		return !shortText(s.Name) || !composeServiceStates[s.State] || !count(s.Expected) || !count(s.Containers) ||
			!count(s.Restarts)
	})
	if !ok {
		return errComposeProjection
	}
	return nil
}
