package dockerproxy

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

var hexID = strings.Repeat("ab", 32)

func TestBrokerOperations(t *testing.T) {
	for _, tc := range []struct {
		method string
		target string
		status int
	}{
		{http.MethodGet, "/containers/json?all=true", http.StatusOK},
		{http.MethodGet, "/networks", http.StatusOK},
		{http.MethodGet, "/containers/my_app.1/stats?stream=false&one-shot=false", http.StatusOK},
		{http.MethodPost, "/containers/" + hexID + "/start", http.StatusNoContent},
		{http.MethodPost, "/containers/" + hexID + "/stop", http.StatusNoContent},
		{http.MethodPost, "/containers/" + hexID + "/restart", http.StatusNoContent},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var calls int
			var logs bytes.Buffer
			h := &broker{
				active: make(chan struct{}, 1),
				log:    slog.New(slog.NewJSONHandler(&logs, nil)),
				engine: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					calls++
					if req.Method != tc.method || req.URL.Host != "docker" || req.URL.RequestURI() != tc.target {
						t.Errorf("daemon request = %s %s, want %s http://docker%s", req.Method, req.URL, tc.method, tc.target)
					}
					if req.Body != nil || len(req.Header) != 0 {
						t.Error("daemon received a request body or caller headers")
					}
					return &http.Response{
						StatusCode: tc.status,
						Header:     http.Header{"Set-Cookie": {"daemon=private"}},
						Body:       io.NopCloser(strings.NewReader("[]")),
					}, nil
				})},
			}
			req := httptest.NewRequest(tc.method, tc.target, nil)
			req.Header.Set("X-Request-Id", "request")
			req.Header.Set("Authorization", "test-only")
			reply := httptest.NewRecorder()
			h.ServeHTTP(reply, req)
			if reply.Code != tc.status || calls != 1 {
				t.Errorf("ServeHTTP = (%d, %d calls), want (%d, 1 call)", reply.Code, calls, tc.status)
			}
			if reply.Header().Get("Set-Cookie") != "" {
				t.Error("daemon cookie was forwarded")
			}
			if tc.method == http.MethodGet && (reply.Header().Get("Content-Type") != "application/json" || reply.Body.String() != "[]") {
				t.Errorf("read response = %v %q, want JSON list", reply.Header(), reply.Body.String())
			}
			if tc.method == http.MethodPost && (!strings.Contains(logs.String(), `"container":"`+hexID+`"`) || reply.Body.Len() != 0) {
				t.Errorf("lifecycle response = %q, audit = %q, want empty body and audited target", reply.Body.String(), logs.String())
			}
		})
	}
}

func TestBrokerRejectsOutsideAllowlist(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
		status int
	}{
		{"create", http.MethodPost, "/containers/create", "", http.StatusNotFound},
		{"network create", http.MethodPost, "/networks/create", "", http.StatusNotFound},
		{"network list by post", http.MethodPost, "/networks", "", http.StatusNotFound},
		{"network filters", http.MethodGet, "/networks?filters=%7B%7D", "", http.StatusNotFound},
		{"network inspect", http.MethodGet, "/networks/bridge", "", http.StatusNotFound},
		{"network trailing slash", http.MethodGet, "/networks/", "", http.StatusNotFound},
		{"network version prefix", http.MethodGet, "/v1.44/networks", "", http.StatusNotFound},
		{"inspect", http.MethodGet, "/containers/app/json", "", http.StatusNotFound},
		{"version prefix", http.MethodGet, "/v1.45/containers/json?all=true", "", http.StatusNotFound},
		{"wrong method", http.MethodGet, "/containers/app/start", "", http.StatusNotFound},
		{"unexpected query", http.MethodPost, "/containers/app/stop?t=0", "", http.StatusNotFound},
		{"repeated query", http.MethodGet, "/containers/json?all=true&all=false", "", http.StatusNotFound},
		{"streaming stats", http.MethodGet, "/containers/app/stats?stream=true", "", http.StatusNotFound},
		{"noncanonical path", http.MethodPost, "/containers/%61pp/stop", "", http.StatusNotFound},
		{"invalid ID", http.MethodPost, "/containers/.app/start", "", http.StatusNotFound},
		{"lifecycle by name", http.MethodPost, "/containers/app/start", "", http.StatusNotFound},
		{"lifecycle by short id", http.MethodPost, "/containers/" + hexID[:12] + "/start", "", http.StatusNotFound},
		{"lifecycle upper-case id", http.MethodPost, "/containers/" + strings.ToUpper(hexID) + "/start", "", http.StatusNotFound},
		{"long ID", http.MethodPost, "/containers/" + strings.Repeat("a", 129) + "/start", "", http.StatusNotFound},
		{"unexpected body", http.MethodPost, "/containers/" + hexID + "/start", "{}", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &broker{}
			reply := httptest.NewRecorder()
			h.ServeHTTP(reply, httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body)))
			if reply.Code != tc.status {
				t.Errorf("ServeHTTP = %d, want %d", reply.Code, tc.status)
			}
		})
	}
}

func TestBrokerMapsDaemonStatus(t *testing.T) {
	for _, tc := range []struct {
		name        string
		daemonError error
		daemonCode  int
		proxyCode   int
	}{
		{"idempotent lifecycle", nil, http.StatusNotModified, http.StatusNotModified},
		{"missing container", nil, http.StatusNotFound, http.StatusNotFound},
		{"daemon rejected request", nil, http.StatusInternalServerError, http.StatusBadGateway},
		{"unavailable daemon", errors.New("test connection failure"), 0, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &broker{
				active: make(chan struct{}, 1),
				log:    slog.New(slog.DiscardHandler),
				engine: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					if tc.daemonError != nil {
						return nil, tc.daemonError
					}
					return &http.Response{StatusCode: tc.daemonCode, Body: io.NopCloser(strings.NewReader("private daemon detail"))}, nil
				})},
			}
			reply := httptest.NewRecorder()
			h.ServeHTTP(reply, httptest.NewRequest(http.MethodPost, "/containers/"+hexID+"/start", nil))
			if reply.Code != tc.proxyCode || strings.Contains(reply.Body.String(), "private") {
				t.Errorf("ServeHTTP = %d %q, want %d with generic body", reply.Code, reply.Body.String(), tc.proxyCode)
			}
		})
	}
}

func TestBrokerRejectsSaturation(t *testing.T) {
	h := &broker{
		active: make(chan struct{}, 1),
		log:    slog.New(slog.DiscardHandler),
		engine: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
		})},
	}
	h.active <- struct{}{}
	reply := httptest.NewRecorder()
	h.ServeHTTP(reply, httptest.NewRequest(http.MethodPost, "/containers/"+hexID+"/start", nil))
	if reply.Code != http.StatusServiceUnavailable {
		t.Errorf("busy ServeHTTP = %d, want %d", reply.Code, http.StatusServiceUnavailable)
	}

	<-h.active
	for range 2 {
		reply := httptest.NewRecorder()
		h.ServeHTTP(reply, httptest.NewRequest(http.MethodPost, "/containers/"+hexID+"/start", nil))
		if reply.Code != http.StatusNoContent {
			t.Errorf("available ServeHTTP = %d, want %d", reply.Code, http.StatusNoContent)
		}
	}
}

func FuzzAllowed(f *testing.F) {
	f.Add(http.MethodGet, listTarget)
	f.Add(http.MethodGet, networksTarget)
	f.Add(http.MethodGet, "/containers/web/stats"+statsQuery)
	f.Add(http.MethodPost, "/containers/web/restart")
	f.Add(http.MethodPost, "/containers/"+hexID+"/restart")
	f.Add(http.MethodPost, "/containers/%77eb/restart")
	f.Fuzz(func(t *testing.T, method, target string) {
		op, ok := allowed(method, target)
		if !ok {
			return
		}
		if op.target != target {
			t.Fatalf("allowed(%q, %q) produced nonmatching target %q", method, target, op.target)
		}
		if op.action != "" && (!containerID.MatchString(op.id) || method != http.MethodPost) {
			t.Fatalf("allowed(%q, %q) returned invalid lifecycle operation %+v", method, target, op)
		}
	})
}
