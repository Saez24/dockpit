package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/sysmon"
)

// SSE timings.
const (
	streamPing        = 15 * time.Second
	streamCheck       = 30 * time.Second
	streamWriteWindow = 10 * time.Second
)

// systemStream sends measurements as Server-Sent Events. All clients share one
// sampler that only runs while a stream is open. Query: every=N (1..60, only
// every N-th frame). The stream ends on client disconnect, logout/revocation of
// the session, idle expiry and server shutdown.
func (s *Server) systemStream(w http.ResponseWriter, r *http.Request) {
	every := 1
	if v := r.URL.Query().Get("every"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 60 {
			httpjson.Error(w, http.StatusBadRequest, httpjson.CodeBadRequest)
			return
		}
		every = n
	}
	ctx := r.Context()
	sub, cancel, err := s.hub.Subscribe(auth.SessionID(ctx), every)
	if err != nil {
		if !errors.Is(err, sysmon.ErrTooManySubscribers) && !errors.Is(err, sysmon.ErrTooManyForOwner) {
			s.log.ErrorContext(ctx, "subscribe stream", "err", err)
		}
		httpjson.Error(w, http.StatusServiceUnavailable, httpjson.CodeTooManyStreams)
		return
	}
	defer cancel()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx: do not buffer
	write := func(b ...[]byte) bool {
		// the server's WriteTimeout does not suit streams: per-write deadline instead
		_ = rc.SetWriteDeadline(time.Now().Add(streamWriteWindow)) // unsupported writer: keep server deadline
		for _, p := range b {
			if _, err := w.Write(p); err != nil {
				return false
			}
		}
		return rc.Flush() == nil
	}
	if !write([]byte("retry: 3000\n\n")) {
		return
	}
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	check := time.NewTicker(streamCheck)
	defer check.Stop()
	revoked := s.auth.SessionDone(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.shutdownCh:
			return
		case <-revoked: // logout or revocation
			write([]byte("event: session\ndata: revoked\n\n"))
			return
		case frame := <-sub.C:
			if !write([]byte("data: "), frame, []byte("\n\n")) {
				return
			}
		case <-ping.C:
			if !write([]byte(": ping\n\n")) {
				return
			}
		case <-check.C:
			if !s.auth.SessionValid(ctx) { // idle timeout / max lifetime reached
				write([]byte("event: session\ndata: expired\n\n"))
				return
			}
		}
	}
}
