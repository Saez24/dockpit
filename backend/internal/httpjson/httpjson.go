// Package httpjson implements the JSON conventions of the Dockpit API: strict
// request decoding and the uniform error body {"error":"<code>"}.
package httpjson

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"time"
)

// Code is a stable, machine-readable error code sent to clients.
type Code string

// Error codes of the API. Clients branch on these; never change their spelling.
const (
	CodeBadRequest         Code = "bad_request"            // 400 malformed request, invalid parameter
	CodeUnauthorized       Code = "unauthorized"           // 401 no or expired session
	CodeInvalidCredentials Code = "invalid_credentials"    // 401 login/elevation rejected
	CodeForbidden          Code = "forbidden"              // 403 cross-origin or CSRF check failed
	CodeElevationRequired  Code = "elevation_required"     // 403 action needs Verwaltungszugriff
	CodeInvalidSetupCode   Code = "invalid_setup_code"     // 403 wrong or expired setup code
	CodeNotFound           Code = "not_found"              // 404
	CodeMethodNotAllowed   Code = "method_not_allowed"     // 405
	CodeAlreadySetUp       Code = "already_set_up"         // 409
	CodeUnsupportedMedia   Code = "unsupported_media_type" // 415 body is not application/json
	CodeInvalidInput       Code = "invalid_input"          // 422 validation failed, see "message"
	CodeRateLimited        Code = "rate_limited"           // 429, see Retry-After
	CodeInternal           Code = "internal"               // 500
	CodeDockerError        Code = "docker_error"           // 502 Docker answered with an error
	CodeHelperUnavailable  Code = "helper_unavailable"     // 502 root helper not reachable
	CodeDockerUnavailable  Code = "docker_unavailable"     // 503 Docker socket not reachable
	CodeTooManyStreams     Code = "too_many_streams"       // 503 stream limit reached
)

// Body is the error response body.
type Body struct {
	Error Code `json:"error"`
	// Message is a user-facing hint; only set for invalid_input, never internal details.
	Message string `json:"message,omitempty"`
}

// Write encodes v as JSON with status code. API responses are never cached.
func Write(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client may have gone; nothing left to do
}

// Error writes {"error":code}.
func Error(w http.ResponseWriter, status int, code Code) {
	Write(w, status, Body{Error: code})
}

// ErrorMessage writes {"error":code,"message":msg}. msg must be safe to show to users.
func ErrorMessage(w http.ResponseWriter, status int, code Code, msg string) {
	Write(w, status, Body{Error: code, Message: msg})
}

// RateLimited writes 429 rate_limited with a Retry-After header (whole seconds, rounded up).
func RateLimited(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(max(wait, time.Second).Seconds()))))
	Error(w, http.StatusTooManyRequests, CodeRateLimited)
}

// Decode errors. ErrMediaType maps to 415, everything else to 400.
var (
	ErrMediaType = errors.New("content type is not application/json")
	ErrBody      = errors.New("invalid json body")
)

// Decode reads exactly one JSON value of at most limit bytes into v. It requires
// Content-Type application/json and rejects unknown fields and trailing data.
func Decode(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return ErrMediaType
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %w", ErrBody, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing data", ErrBody)
	}
	return nil
}

// DecodeError writes the response for an error returned by Decode.
func DecodeError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrMediaType) {
		Error(w, http.StatusUnsupportedMediaType, CodeUnsupportedMedia)
		return
	}
	Error(w, http.StatusBadRequest, CodeBadRequest)
}
