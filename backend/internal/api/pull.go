package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/imagepull"
)

// Pull stream limits (image-pull spec §8).
const (
	pullStreamsPerSession = 2
	pullStreamsTotal      = 8
	pullPollTimeout       = 5 * time.Second
	pullPollFailures      = 5
)

// pullCodes are the codes the pull routes forward from the helper, with
// the statuses they may come with (spec §8). Anything else is internal.
var pullCodes = map[string][]int{
	imagepull.CodeInvalidInput:       {http.StatusBadRequest, http.StatusUnprocessableEntity},
	imagepull.CodePullUnsupported:    {http.StatusUnprocessableEntity, http.StatusNotFound},
	imagepull.CodeRegistryInsecure:   {http.StatusUnprocessableEntity},
	imagepull.CodeRegistryAuthFailed: {http.StatusUnprocessableEntity},
	imagepull.CodeInsufficientSpace:  {http.StatusUnprocessableEntity},
	imagepull.CodePullBusy:           {http.StatusConflict},
	imagepull.CodeImagePresent:       {http.StatusConflict},
	imagepull.CodeRateLimited:        {http.StatusTooManyRequests},
	imagepull.CodeNotFound:           {http.StatusNotFound},
	"elevation_required":             {http.StatusForbidden},
}

// pullRefCodes are the only violation codes of a pull reference.
var pullRefCodes = map[string]bool{
	dockeredit.CodeRefInvalid: true, dockeredit.CodeRefTagRequired: true, dockeredit.CodeRegistryNotAllowed: true,
}

// pullStreamGate bounds the open pull streams per session and in total.
type pullStreamGate struct {
	mu        sync.Mutex
	total     int
	bySession map[string]int
}

func (g *pullStreamGate) acquire(session string) (func(), bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.bySession == nil {
		g.bySession = map[string]int{}
	}
	if session == "" || g.total >= pullStreamsTotal || g.bySession[session] >= pullStreamsPerSession {
		return nil, false
	}
	g.total++
	g.bySession[session]++
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.total--
		if g.bySession[session]--; g.bySession[session] <= 0 {
			delete(g.bySession, session)
		}
	}, true
}

// registerPullRoutes adds the image pull routes (spec §8). Config, status
// and stream never extend the elevation (IP-1); start and cancel do.
func (s *Server) registerPullRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/docker/images/pull/config", s.pullRoute(imagepull.OpConfig, false, s.pullConfig))
	mux.Handle("POST /api/docker/images/pull", s.pullRoute(imagepull.OpStart, true, s.pullStart))
	mux.Handle("GET /api/docker/images/pull/{jobId}", s.pullRoute(imagepull.OpStatus, false, s.pullStatus))
	mux.Handle("GET /api/docker/images/pull/{jobId}/stream", s.pullRoute(imagepull.OpStatus, false, s.pullStream))
	mux.Handle("POST /api/docker/images/pull/{jobId}/cancel", s.pullRoute(imagepull.OpCancel, true, s.pullCancel))
}

type pullHandler func(http.ResponseWriter, *http.Request, *imagepull.AuditEvent)

// pullRoute applies the elevation gate and audits: start and cancel
// always, config and status only when denied.
func (s *Server) pullRoute(op string, extend bool, handle pullHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev := imagepull.AuditEvent{Operation: op, User: auth.UserFrom(r.Context()), Outcome: "denied"}
		if id := r.PathValue("jobId"); imagepull.ReJobID.MatchString(id) {
			ev.JobID = id
		}
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ev.Outcome = "success"
			if s.edit == nil {
				ev.Outcome = imagepull.CodePullUnsupported
				httpjson.Error(w, http.StatusServiceUnavailable, imagepull.CodePullUnsupported)
				return
			}
			handle(w, r, &ev)
		})
		if extend {
			s.auth.RequireElevated(inner).ServeHTTP(w, r)
		} else {
			s.auth.RequireElevatedNoExtend(inner).ServeHTTP(w, r)
		}
		if op == imagepull.OpStart || op == imagepull.OpCancel || ev.Outcome == "denied" {
			s.audit.Pull(r, ev)
		}
	})
}

// pullErrorBody is the client error body of the pull routes.
type pullErrorBody struct {
	httpjson.Body
	Violations *[]editViolation `json:"violations,omitempty"`
	ImageID    string           `json:"imageId,omitempty"`
}

// pullFailure maps a helper error to the fixed public vocabulary; details
// go to the server log only.
func (s *Server) pullFailure(w http.ResponseWriter, r *http.Request, ev *imagepull.AuditEvent, err error) {
	var f *helperapi.PullFailure
	switch {
	case errors.Is(err, helperapi.ErrEditUnavailable):
		ev.Outcome = "helper_unavailable"
		s.log.WarnContext(r.Context(), "pull helper unavailable", "err", err)
		httpjson.Error(w, http.StatusBadGateway, httpjson.CodeHelperUnavailable)
		return
	case !errors.As(err, &f) || !allowedPullStatus(f):
		ev.Outcome = "internal"
		s.log.ErrorContext(r.Context(), "pull helper response rejected", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, httpjson.CodeInternal)
		return
	}
	ev.Outcome = f.Code
	if f.Code == "elevation_required" {
		ev.Outcome = "denied"
		s.auth.RejectElevation(r.Context())
	}
	if f.Status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "10")
	}
	body := pullErrorBody{Body: httpjson.Body{Error: httpjson.Code(f.Code)}}
	if f.Code == imagepull.CodeInvalidInput {
		vs := []editViolation{}
		for _, v := range f.Violations {
			if pullRefCodes[v.Code] && v.Path == dockeredit.PullRefPath {
				vs = append(vs, editViolation{v.Code, v.Path})
				ev.Code = v.Code
			}
		}
		body.Violations = &vs
	}
	if f.Code == imagepull.CodeImagePresent && imagepull.ValidImageID(f.ImageID) {
		body.ImageID = f.ImageID
	}
	httpjson.Write(w, f.Status, body)
}

func allowedPullStatus(f *helperapi.PullFailure) bool {
	for _, st := range pullCodes[f.Code] {
		if st == f.Status {
			return true
		}
	}
	return false
}

func (s *Server) pullConfig(w http.ResponseWriter, r *http.Request, ev *imagepull.AuditEvent) {
	cfg, err := s.edit.PullConfig(r.Context(), auth.ElevationTokenFrom(r.Context()))
	if err != nil {
		var f *helperapi.PullFailure
		if errors.As(err, &f) && f.Code == imagepull.CodePullUnsupported {
			// A helper without the pull module: pulling is simply off.
			httpjson.Write(w, http.StatusOK, imagepull.Config{Registries: []string{}, Reason: imagepull.ReasonUnavailable})
			return
		}
		s.pullFailure(w, r, ev, err)
		return
	}
	httpjson.Write(w, http.StatusOK, cfg)
}

// pullStart forwards a strictly decoded {"ref"} as a newly serialised
// request (spec §8).
func (s *Server) pullStart(w http.ResponseWriter, r *http.Request, ev *imagepull.AuditEvent) {
	var req imagepull.Request
	if err := httpjson.Decode(w, r, &req, imagepull.MaxBody); err != nil {
		ev.Outcome = "invalid"
		if errors.Is(err, httpjson.ErrMediaType) {
			httpjson.Error(w, http.StatusUnsupportedMediaType, httpjson.CodeUnsupportedMedia)
			return
		}
		httpjson.ErrorMessage(w, http.StatusBadRequest, httpjson.CodeInvalidInput, "Ungültige JSON-Anfrage oder Größenlimit überschritten.")
		return
	}
	res, created, err := s.edit.PullStart(r.Context(), auth.ElevationTokenFrom(r.Context()), req.Ref)
	if err != nil {
		s.pullFailure(w, r, ev, err)
		// Raw input never reaches the audit; a sanitised reference only for
		// the codes that allow it (IP-11).
		if ev.Code == dockeredit.CodeRegistryNotAllowed || ev.Code == dockeredit.CodeRefTagRequired {
			ev.Ref = dockeredit.SanitizeRef(req.Ref)
		}
		return
	}
	ev.Outcome, ev.JobID, ev.Ref, ev.PinnedByDigest = "started", res.JobID, res.Ref, res.PinnedByDigest
	status := http.StatusAccepted
	if !created {
		ev.Outcome, status = "joined", http.StatusOK
	}
	httpjson.Write(w, status, res)
}

// pullJobID validates the jobId path value.
func pullJobID(w http.ResponseWriter, r *http.Request, ev *imagepull.AuditEvent) (string, bool) {
	id := r.PathValue("jobId")
	if !editJobID.MatchString(id) {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
		return "", false
	}
	return id, true
}

func (s *Server) pullStatus(w http.ResponseWriter, r *http.Request, ev *imagepull.AuditEvent) {
	id, ok := pullJobID(w, r, ev)
	if !ok {
		return
	}
	st, err := s.edit.PullStatus(r.Context(), auth.ElevationTokenFrom(r.Context()), id)
	if err != nil {
		s.pullFailure(w, r, ev, err)
		return
	}
	httpjson.Write(w, http.StatusOK, st)
}

func (s *Server) pullCancel(w http.ResponseWriter, r *http.Request, ev *imagepull.AuditEvent) {
	id, ok := pullJobID(w, r, ev)
	if !ok {
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		ev.Outcome = "invalid"
		httpjson.Error(w, http.StatusBadRequest, httpjson.CodeInvalidInput)
		return
	}
	if err := s.edit.PullCancel(r.Context(), auth.ElevationTokenFrom(r.Context()), id); err != nil {
		s.pullFailure(w, r, ev, err)
		return
	}
	httpjson.Write(w, http.StatusAccepted, struct{}{})
}

// pullStream sends the job status as Server-Sent Events (spec §8). Every
// stream polls the helper itself with the bearer of its own session, so
// no poller ever uses the token of another session (IP-2); before every
// poll it checks session and elevation without extending them (IP-1).
// Events: "status" on change, "done" with the final status, "error" with
// {"error": code}, "session" on logout or expiry; ": ping" every 15 s.
func (s *Server) pullStream(w http.ResponseWriter, r *http.Request, ev *imagepull.AuditEvent) {
	id, ok := pullJobID(w, r, ev)
	if !ok {
		return
	}
	ctx := r.Context()
	release, ok := s.pullStreams.acquire(auth.SessionID(ctx))
	if !ok {
		httpjson.Error(w, http.StatusServiceUnavailable, httpjson.CodeTooManyStreams)
		return
	}
	defer release()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	write := func(b ...[]byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(streamWriteWindow)) // unsupported writer: keep server deadline
		for _, p := range b {
			if _, err := w.Write(p); err != nil {
				return false
			}
		}
		return rc.Flush() == nil
	}
	event := func(name string, data []byte) bool {
		return write([]byte("event: "+name+"\ndata: "), data, []byte("\n\n"))
	}
	fail := func(code string) { event("error", []byte(`{"error":"`+code+`"}`)) }
	if !write([]byte("retry: 3000\n\n")) {
		return
	}

	token := auth.ElevationTokenFrom(ctx)
	var last []byte
	failures := 0
	// poll returns true when the stream must end.
	poll := func() bool {
		if !s.auth.ElevationValid(ctx) {
			fail("elevation_required")
			return true
		}
		pctx, cancel := context.WithTimeout(ctx, pullPollTimeout)
		st, err := s.edit.PullStatus(pctx, token, id)
		cancel()
		var f *helperapi.PullFailure
		switch {
		case errors.As(err, &f) && f.Code == "elevation_required":
			s.auth.RejectElevation(ctx)
			fail("elevation_required")
			return true
		case errors.As(err, &f) && f.Status == http.StatusNotFound:
			fail(imagepull.CodeNotFound)
			return true
		case err != nil:
			if ctx.Err() != nil {
				return true
			}
			s.log.WarnContext(ctx, "pull stream poll failed", "err", err)
			if failures++; failures >= pullPollFailures {
				fail(string(httpjson.CodeHelperUnavailable))
				return true
			}
			return false
		}
		failures = 0
		b, err := json.Marshal(st)
		if err != nil {
			fail(string(httpjson.CodeInternal))
			return true
		}
		if st.Outcome != nil {
			event("done", b)
			return true
		}
		if !bytes.Equal(b, last) {
			last = b
			return !event("status", b)
		}
		return false
	}
	if poll() {
		return
	}
	tick := time.NewTicker(s.pullPoll)
	defer tick.Stop()
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	revoked := s.auth.SessionDone(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.shutdownCh:
			return
		case <-revoked:
			write([]byte("event: session\ndata: revoked\n\n"))
			return
		case <-tick.C:
			if poll() {
				return
			}
		case <-ping.C:
			if !write([]byte(": ping\n\n")) {
				return
			}
		}
	}
}
