// Stacks with Docker Compose (spec docs/specs/stack-compose.md §4).
package helperapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/reqinfo"
)

const composePath = "/v1/docker/compose"

// Deadlines of the compose operations, below those of the client.
const (
	composeTimeout = 14 * time.Second
	revealTimeout  = 4 * time.Second
	// Creating a network or volume is a few engine calls.
	composeCreateTimeout = 28 * time.Second
	// A check runs Compose and outlasts the server's WriteTimeout.
	composeCheckTimeout = 85 * time.Second
	composeCheckWrite   = composeCheckTimeout + 5*time.Second
	// A deployment repeats the check before it answers.
	composeDeployTimeout = 55 * time.Second
	composeDeployWrite   = composeDeployTimeout + 5*time.Second
)

// composeJobsPath holds the jobs, beside the stacks and not below them.
const composeJobsPath = composePath + "-jobs"

var reJobLine = regexp.MustCompile(`^\d{1,12}$`)

// composeCall is one request behind the gates.
type composeCall struct {
	w    http.ResponseWriter
	r    *http.Request
	ctx  context.Context
	user string
	name string
	ev   *compose.AuditEvent
	// recorded is set once the event is written already (vars.reveal,
	// deploy).
	recorded bool
	// status is the success status, 200 if not set.
	status int
}

func (s *Server) registerComposeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+composePath, s.handleComposeList)
	route := func(pattern, op string, timeout time.Duration, handle func(*composeCall) (any, error)) {
		mux.HandleFunc(pattern, s.composeElevated(op, timeout, handle))
	}
	route("GET "+composePath+"/{name}", compose.OpGet, composeTimeout, s.composeGet)
	route("POST "+composePath+"/{name}", compose.OpRegister, composeTimeout, s.composeRegister)
	route("PUT "+composePath+"/{name}", compose.OpSave, composeTimeout, s.composeSave)
	route("PUT "+composePath+"/{name}/vars", compose.OpVarsSave, composeTimeout, s.composeVarsSave)
	route("POST "+composePath+"/{name}/vars/reveal", compose.OpVarsReveal, revealTimeout, s.composeReveal)
	route("POST "+composePath+"/{name}/vars/import", compose.OpVarsImport, composeTimeout, s.composeImport)
	route("POST "+composePath+"/{name}/check", compose.OpCheck, composeCheckTimeout, s.composeCheck)
	route("POST "+composePath+"/{name}/deploy", compose.OpDeploy, composeDeployTimeout, s.composeDeploy)
	route("POST "+composePath+"/{name}/networks", compose.OpNetworkCreate, composeCreateTimeout, s.composeNetworkCreate)
	route("POST "+composePath+"/{name}/volumes", compose.OpVolumeCreate, composeCreateTimeout, s.composeVolumeCreate)
	route("POST "+composePath+"/{name}/stop", compose.OpStop, composeDeployTimeout, s.composeStop)
	route("POST "+composePath+"/{name}/start", compose.OpStart, composeDeployTimeout, s.composeStart)
	route("POST "+composePath+"/{name}/remove/preview", compose.OpRemovePreview, composeDeployTimeout, s.composeRemovePreview)
	route("POST "+composePath+"/{name}/remove", compose.OpRemove, composeDeployTimeout, s.composeRemove)
	route("DELETE "+composePath+"/{name}", compose.OpUnregister, composeTimeout, s.composeUnregister)
	mux.HandleFunc("GET "+composeJobsPath+"/{jobId}", s.handleComposeJob)
	mux.HandleFunc("POST "+composeJobsPath+"/{jobId}/cancel", s.handleComposeCancel)
}

// composeDenied refuses a request without Verwaltungszugriff.
func (s *Server) composeDenied(w http.ResponseWriter, r *http.Request, user string) {
	s.composeAudit(compose.AuditEvent{Operation: compose.OpDenied, Outcome: compose.OutcomeDenied, User: user,
		RequestID: reqinfo.ID(r.Context())})
	writeEdit(w, http.StatusForbidden, composeErrorBody{Error: compose.CodeElevation})
}

// handleComposeJob serves compose.job. It does not extend the grant, needs no
// Compose and is not audited.
func (s *Server) handleComposeJob(w http.ResponseWriter, r *http.Request) {
	user := s.elevations.peek(bearer(r), time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.composeDenied(w, r, user)
		return
	}
	var from int64
	if v := r.URL.Query().Get("from"); v != "" {
		if !reJobLine.MatchString(v) {
			composeError(w, &compose.AuditEvent{}, &compose.Error{Code: compose.CodeBadRequest})
			return
		}
		from, _ = strconv.ParseInt(v, 10, 64) // digits only, fits
	}
	id := r.PathValue("jobId")
	if !compose.ValidJobID(id) {
		composeError(w, &compose.AuditEvent{}, &compose.Error{Code: compose.CodeJobNotFound})
		return
	}
	out, err := s.Compose.Job(user, id, from)
	if err != nil {
		composeError(w, &compose.AuditEvent{}, err)
		return
	}
	writeStackJSON(w, out, compose.MaxResponse)
}

// handleComposeCancel serves compose.job.cancel; it needs no Compose.
func (s *Server) handleComposeCancel(w http.ResponseWriter, r *http.Request) {
	user := s.elevations.use(bearer(r), time.Now())
	if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
		s.composeDenied(w, r, user)
		return
	}
	ev := &compose.AuditEvent{Operation: compose.OpJobCancel, User: user, RequestID: reqinfo.ID(r.Context())}
	defer func() { s.composeAudit(*ev) }()
	_, err := composeBody(&composeCall{w: w, r: r}, compose.MaxSmallBody, func(body io.Reader) (struct{}, error) {
		return struct{}{}, compose.DecodeEmpty(body)
	})
	id := r.PathValue("jobId")
	if err == nil && !compose.ValidJobID(id) {
		err = &compose.Error{Code: compose.CodeJobNotFound}
	}
	var out compose.CancelResult
	if err == nil {
		out, err = s.Compose.Cancel(user, id, ev)
	}
	if err != nil {
		composeError(w, ev, err)
		return
	}
	ev.Outcome = compose.OutcomeSuccess
	writeStackJSON(w, out, compose.MaxResponse)
}

func (s *Server) composeAudit(ev compose.AuditEvent) {
	if s.ComposeAudit != nil {
		s.ComposeAudit(ev)
	}
}

// handleComposeList shows names, folders, owners and states; it reads no file
// and needs no grant (spec §3.3).
func (s *Server) handleComposeList(w http.ResponseWriter, r *http.Request) {
	out, err := s.Compose.List(r.Context())
	if err != nil {
		composeError(w, &compose.AuditEvent{}, err)
		return
	}
	writeStackJSON(w, out, compose.MaxResponse)
}

// composeElevated runs the gates in their order: Verwaltungszugriff, then
// availability; only the handler reads the body. It writes exactly one audit
// event per request.
func (s *Server) composeElevated(op string, timeout time.Duration, handle func(*composeCall) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := s.elevations.use(bearer(r), time.Now())
		if user == "" || s.ElevateAuthorize == nil || !s.ElevateAuthorize(user) {
			s.composeDenied(w, r, user)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		ev := &compose.AuditEvent{Operation: op, User: user, RequestID: reqinfo.ID(r.Context())}
		call := &composeCall{w: w, r: r, ctx: ctx, user: user, name: r.PathValue("name"), ev: ev}
		defer func() {
			if !call.recorded {
				s.composeAudit(*ev)
			}
		}()
		if a := s.Compose.Availability(ctx); !a.OK {
			ev.Outcome, ev.Reason = compose.OutcomeUnavailable, a.Reason
			if compose.ValidName(call.name) {
				ev.Stack = call.name
			}
			writeEdit(w, http.StatusServiceUnavailable, composeErrorBody{Error: compose.CodeUnavailable, Reason: a.Reason})
			return
		}
		out, err := handle(call)
		if err != nil {
			composeError(w, ev, err)
			return
		}
		ev.Outcome = compose.OutcomeSuccess
		if call.status == 0 {
			writeStackJSON(w, out, compose.MaxResponse)
			return
		}
		writeEdit(w, call.status, out)
	}
}

// composeBody checks the media type and decodes the body with decode.
func composeBody[T any](c *composeCall, limit int64, decode func(io.Reader) (T, error)) (T, error) {
	mt, _, err := mime.ParseMediaType(c.r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		var none T
		return none, &compose.Error{Code: compose.CodeBadRequest}
	}
	return decode(http.MaxBytesReader(c.w, c.r.Body, limit+1))
}

func (s *Server) composeGet(c *composeCall) (any, error) {
	return s.Compose.Get(c.ctx, c.user, c.name, c.ev)
}

func (s *Server) composeRegister(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxFileBody, compose.DecodeRegister)
	if err != nil {
		return nil, err
	}
	return s.Compose.Register(c.ctx, c.user, c.name, req, c.ev)
}

func (s *Server) composeSave(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxFileBody, compose.DecodeSave)
	if err != nil {
		return nil, err
	}
	return s.Compose.Save(c.ctx, c.user, c.name, req, c.ev)
}

func (s *Server) composeVarsSave(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxVarsBody, compose.DecodeVarsSave)
	if err != nil {
		return nil, err
	}
	return s.Compose.VarsSave(c.ctx, c.user, c.name, req, c.ev)
}

func (s *Server) composeReveal(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxSmallBody, compose.DecodeReveal)
	if err != nil {
		return nil, err
	}
	return s.Compose.VarsReveal(c.ctx, c.user, c.name, req.Key, c.ev, func(ev compose.AuditEvent) error {
		if s.ComposeAuditSync == nil {
			return errors.New("no audit")
		}
		if err := s.ComposeAuditSync(ev); err != nil {
			return err
		}
		c.recorded = true
		return nil
	})
}

func (s *Server) composeImport(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxSmallBody, compose.DecodeImport)
	if err != nil {
		return nil, err
	}
	return s.Compose.VarsImport(c.ctx, c.user, c.name, req, c.ev)
}

func (s *Server) composeCheck(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxCheckBody, compose.DecodeCheck)
	if err != nil {
		return nil, err
	}
	// An unsupported writer keeps the server deadline.
	_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now().Add(composeCheckWrite))
	return s.Compose.Check(c.ctx, c.user, sha256.Sum256([]byte(bearer(c.r))), c.name, req, c.ev)
}

func (s *Server) composeNetworkCreate(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxNetworkBody, compose.DecodeNetworkCreate)
	if err != nil {
		return nil, err
	}
	return s.Compose.NetworkCreate(c.ctx, c.user, sha256.Sum256([]byte(bearer(c.r))), c.name, req, c.ev)
}

func (s *Server) composeVolumeCreate(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxVolumeBody, compose.DecodeVolumeCreate)
	if err != nil {
		return nil, err
	}
	return s.Compose.VolumeCreate(c.ctx, c.user, sha256.Sum256([]byte(bearer(c.r))), c.name, req, c.ev)
}

func (s *Server) composeDeploy(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxDeployBody, compose.DecodeDeploy)
	if err != nil {
		return nil, err
	}
	return s.composeJobStart(c, func(record func(compose.AuditEvent) error) (compose.DeployResult, error) {
		return s.Compose.Deploy(c.ctx, c.user, sha256.Sum256([]byte(bearer(c.r))), c.name, req, c.ev, record)
	})
}

// composeRecord writes an event that must exist before anything changes.
func (s *Server) composeRecord(c *composeCall) func(compose.AuditEvent) error {
	return func(ev compose.AuditEvent) error {
		if s.ComposeAuditSync == nil {
			return errors.New("no audit")
		}
		if err := s.ComposeAuditSync(ev); err != nil {
			return err
		}
		c.recorded = true
		return nil
	}
}

// composeJobStart answers a request that starts a job with 202.
func (s *Server) composeJobStart(c *composeCall,
	start func(record func(compose.AuditEvent) error) (compose.DeployResult, error)) (any, error) {
	// An unsupported writer keeps the server deadline.
	_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now().Add(composeDeployWrite))
	out, err := start(s.composeRecord(c))
	if err != nil {
		// A refusal after the start record gets its own.
		c.recorded = false
		return nil, err
	}
	c.status = http.StatusAccepted
	return out, nil
}

func (s *Server) composeStop(c *composeCall) (any, error) {
	if _, err := composeBody(c, compose.MaxSmallBody, composeEmpty); err != nil {
		return nil, err
	}
	return s.composeJobStart(c, func(record func(compose.AuditEvent) error) (compose.DeployResult, error) {
		return s.Compose.StopStack(c.ctx, c.user, c.name, c.ev, record)
	})
}

func (s *Server) composeStart(c *composeCall) (any, error) {
	if _, err := composeBody(c, compose.MaxSmallBody, composeEmpty); err != nil {
		return nil, err
	}
	return s.composeJobStart(c, func(record func(compose.AuditEvent) error) (compose.DeployResult, error) {
		return s.Compose.StartStack(c.ctx, c.user, c.name, c.ev, record)
	})
}

func composeEmpty(r io.Reader) (struct{}, error) { return struct{}{}, compose.DecodeEmpty(r) }

func (s *Server) composeRemovePreview(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxSmallBody, compose.DecodeRemovePreview)
	if err != nil {
		return nil, err
	}
	_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now().Add(composeDeployWrite))
	return s.Compose.RemovePreview(c.ctx, c.user, sha256.Sum256([]byte(bearer(c.r))), c.name, req, c.ev)
}

func (s *Server) composeRemove(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxSmallBody, compose.DecodeRemove)
	if err != nil {
		return nil, err
	}
	return s.composeJobStart(c, func(record func(compose.AuditEvent) error) (compose.DeployResult, error) {
		return s.Compose.Remove(c.ctx, c.user, sha256.Sum256([]byte(bearer(c.r))), c.name, req, c.ev, record)
	})
}

func (s *Server) composeUnregister(c *composeCall) (any, error) {
	req, err := composeBody(c, compose.MaxSmallBody, compose.DecodeUnregister)
	if err != nil {
		return nil, err
	}
	out, err := s.Compose.Unregister(c.ctx, c.user, c.name, req, c.ev, s.composeRecord(c))
	if err != nil {
		c.recorded = false
		return nil, err
	}
	return out, nil
}

// composeErrorBody is the error answer of the compose routes.
type composeErrorBody struct {
	Error  string `json:"error"`
	Reason string `json:"reason,omitempty"`
	Key    string `json:"key,omitempty"`
	// Findings and ComposeOutput belong to compose_invalid.
	Findings      []compose.Finding `json:"findings,omitempty"`
	ComposeOutput string            `json:"composeOutput,omitempty"`
	// Unknown tells dockpitd that a write may have happened; it is not passed
	// on to the browser.
	Unknown bool `json:"unknown,omitempty"`
}

var composeFailures = map[string]struct {
	status  int
	outcome string
}{
	compose.CodeBadRequest:     {http.StatusBadRequest, compose.OutcomeInvalid},
	compose.CodeInvalidInput:   {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeNotFound:       {http.StatusNotFound, compose.OutcomeInvalid},
	compose.CodeExists:         {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeRevision:       {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeStorage:        {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeLimit:          {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeBusy:           {http.StatusConflict, compose.OutcomeBusy},
	compose.CodeRateLimited:    {http.StatusTooManyRequests, compose.OutcomeRateLimited},
	compose.CodeInternal:       {http.StatusInternalServerError, compose.OutcomeFailed},
	compose.CodeFileUnreadable: {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeFileReadonly:   {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeOwnerChanged:   {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeFileMissing:    {http.StatusNotFound, compose.OutcomeInvalid},
	compose.CodeFileExists:     {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeFileInvalid:    {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeDirInvalid:     {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeVariable:       {http.StatusUnprocessableEntity, compose.OutcomeInvalid},

	compose.CodeInvalid:              {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodePreviousUnavailable:  {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeConflict:             {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeDockerUnavailable:    {http.StatusServiceUnavailable, compose.OutcomeUnavailable},
	compose.CodeTooManyConfirmations: {http.StatusTooManyRequests, compose.OutcomeRateLimited},
	compose.CodeAckRequired:          {http.StatusConflict, compose.OutcomeConflict},
	compose.CodeAPISocketCredentials: {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
	compose.CodeDenied:               {http.StatusForbidden, compose.OutcomeDenied},
	compose.CodeJobNotFound:          {http.StatusNotFound, compose.OutcomeInvalid},
	compose.CodeNoChanges:            {http.StatusUnprocessableEntity, compose.OutcomeInvalid},
}

// writeStackJSONStatus writes an error body that may be larger than those of
// the edit routes; "<" and "&" stay readable.
func writeStackJSONStatus(w http.ResponseWriter, status int, body composeErrorBody) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil || buf.Len() > compose.MaxResponse {
		writeEdit(w, status, composeErrorBody{Error: body.Error})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes()) // the client is gone if this fails
}

// composeError maps a classified error to status and fixed code; causes go to
// the helper log only and never hold file contents or values.
func composeError(w http.ResponseWriter, ev *compose.AuditEvent, err error) {
	var e *compose.Error
	if !errors.As(err, &e) {
		e = &compose.Error{Code: compose.CodeInternal, Err: err}
	}
	f, ok := composeFailures[e.Code]
	if !ok {
		f = composeFailures[compose.CodeInternal]
		e = &compose.Error{Code: compose.CodeInternal, Err: e}
	}
	if e.Err != nil {
		log.Printf("compose %s: %v", e.Code, e.Err)
	}
	ev.Outcome, ev.Reason = f.outcome, e.Reason
	if e.Unknown {
		ev.Outcome = compose.OutcomeUnknown
	}
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	for _, finding := range e.Findings {
		ev.Findings = append(ev.Findings, finding.Code)
	}
	body := composeErrorBody{Error: e.Code, Reason: e.Reason, Key: e.Key, Findings: e.Findings,
		ComposeOutput: e.Output, Unknown: e.Unknown}
	if len(e.Findings) > 0 || e.Output != "" {
		writeStackJSONStatus(w, f.status, body)
		return
	}
	writeEdit(w, f.status, body)
}
