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
	// A check runs Compose and outlasts the server's WriteTimeout.
	composeCheckTimeout = 85 * time.Second
	composeCheckWrite   = composeCheckTimeout + 5*time.Second
)

// composeCall is one request behind the gates.
type composeCall struct {
	w    http.ResponseWriter
	r    *http.Request
	ctx  context.Context
	user string
	name string
	ev   *compose.AuditEvent
	// recorded is set once the event is written already (vars.reveal).
	recorded bool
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
			s.composeAudit(compose.AuditEvent{Operation: compose.OpDenied, Outcome: compose.OutcomeDenied, User: user,
				RequestID: reqinfo.ID(r.Context())})
			writeEdit(w, http.StatusForbidden, composeErrorBody{Error: compose.CodeElevation})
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
		writeStackJSON(w, out, compose.MaxResponse)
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
