package api

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/httpjson"
	"github.com/Saez24/dockpit/internal/reqinfo"
)

// csp returns the Content-Security-Policy for the per-request style nonce.
// Scripts only from our own origin (no inline scripts); runtime styles inserted
// by Angular carry the nonce (ngCspNonce / CSP_NONCE).
func csp(nonce string) string {
	return "default-src 'self'; script-src 'self'; style-src 'self' 'nonce-" + nonce + "'; " +
		"img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; " +
		"base-uri 'self'; form-action 'self'; object-src 'none'"
}

// permissionsPolicy disables powerful browser features the cockpit never uses.
const permissionsPolicy = "accelerometer=(), ambient-light-sensor=(), autoplay=(), battery=(), camera=(), " +
	"display-capture=(), encrypted-media=(), geolocation=(), gyroscope=(), hid=(), idle-detection=(), " +
	"magnetometer=(), microphone=(), midi=(), payment=(), picture-in-picture=(), " +
	"publickey-credentials-get=(), screen-wake-lock=(), serial=(), usb=(), xr-spatial-tracking=(), " +
	"browsing-topics=()"

type nonceKey struct{}

// nonceFrom returns the CSP nonce of the request.
func nonceFrom(ctx context.Context) string {
	n, _ := ctx.Value(nonceKey{}).(string)
	return n
}

// withRequestInfo assigns a fresh request ID (incoming X-Request-ID headers are
// ignored, they are attacker-controlled) and resolves the client IP.
func withRequestInfo(proxies reqinfo.Proxies, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := reqinfo.NewID()
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(reqinfo.With(r.Context(), id, proxies.Resolve(r))))
	})
}

// statusWriter records the status code. Unwrap lets http.ResponseController
// reach the underlying writer (Flush, SetWriteDeadline for SSE).
type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// observe recovers panics (logged with stack, generic 500 to the client) and
// writes one access log line per request.
func observe(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				log.ErrorContext(r.Context(), "panic in handler", "panic", p, "stack", string(debug.Stack()))
				if sw.code == 0 {
					httpjson.Error(sw, http.StatusInternalServerError, httpjson.CodeInternal)
				}
			}
			level := slog.LevelInfo
			switch {
			case sw.code >= 500:
				level = slog.LevelWarn
			case sw.code < 400 && (r.Method == http.MethodGet || r.Method == http.MethodHead):
				level = slog.LevelDebug
			}
			log.LogAttrs(r.Context(), level, "request",
				slog.String("method", r.Method), slog.String("path", r.URL.Path),
				slog.Int("status", sw.code), slog.Int64("dur_ms", time.Since(start).Milliseconds()),
				slog.String("ip", reqinfo.ClientIP(r).String()))
		}()
		next.ServeHTTP(sw, r)
	})
}

// securityHeaders sets the security headers on every response, including a
// fresh CSP nonce from crypto/rand.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := rand.Text()
		h := w.Header()
		h.Set("Content-Security-Policy", csp(nonce))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", permissionsPolicy)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if r.TLS != nil {
			// Browsers ignore HSTS received over a connection with certificate errors
			// (RFC 6797 §8.1), so a self-signed certificate is not pinned by this.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), nonceKey{}, nonce)))
	})
}

// crossOrigin wraps next in net/http's CrossOriginProtection (Sec-Fetch-Site /
// Origin based) with a JSON 403.
func crossOrigin(log *slog.Logger, next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.WarnContext(r.Context(), "cross-origin request rejected", "method", r.Method, "path", r.URL.Path)
		httpjson.Error(w, http.StatusForbidden, httpjson.CodeForbidden)
	}))
	return cop.Handler(next)
}

// defaultBodyLimit is the global request body limit of dockpitd (API.md:
// "höchstens 4 KiB"). Routes with larger bodies lift it only after the
// session and elevation checks via largeBody (stack spec ST-37, SA-18).
const defaultBodyLimit = 4 << 10

type rawBodyKey struct{}

// limitBodies caps every request body at defaultBodyLimit before any
// handler, including the session and elevation checks, can read it. The
// unwrapped body stays in the context for largeBody only.
func limitBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.Body
		r2 := r.WithContext(context.WithValue(r.Context(), rawBodyKey{}, raw))
		r2.Body = http.MaxBytesReader(w, raw, defaultBodyLimit)
		next.ServeHTTP(w, r2)
	})
}

// largeBody returns the request body limited to n bytes instead of
// defaultBodyLimit. It is the only exception to the global limit and is
// meant for handlers behind auth.Require and auth.RequireElevated, before
// anything else has read the body. It fails closed (D5-1): without the
// elevation token RequireElevated puts into the context, or without
// limitBodies in the chain, it keeps the body as it is, so the limit can
// only shrink, never grow.
func largeBody(w http.ResponseWriter, r *http.Request, n int64) io.Reader {
	raw, ok := r.Context().Value(rawBodyKey{}).(io.ReadCloser)
	if !ok || auth.ElevationTokenFrom(r.Context()) == "" {
		raw = r.Body
	}
	return http.MaxBytesReader(w, raw, n)
}

// captureWriter swallows the body of ServeMux's plain-text 404/405 responses.
type captureWriter struct {
	h    http.Header
	code int
}

func (c *captureWriter) Header() http.Header         { return c.h }
func (c *captureWriter) Write(b []byte) (int, error) { return len(b), nil }
func (c *captureWriter) WriteHeader(code int)        { c.code = code }

// jsonFallback replaces ServeMux's plain-text 404/405 answers with JSON errors.
func jsonFallback(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		cw := &captureWriter{h: http.Header{}}
		h.ServeHTTP(cw, r)
		switch cw.code {
		case http.StatusMethodNotAllowed:
			if a := cw.h.Get("Allow"); a != "" {
				w.Header().Set("Allow", a)
			}
			httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
		case http.StatusNotFound, 0:
			httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
		default: // redirects (trailing slash, cleaned path)
			for k, v := range cw.h {
				w.Header()[k] = v
			}
			w.WriteHeader(cw.code)
		}
	})
}
