package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/sysmon"
)

type fakeBackend struct{}

func (fakeBackend) Authenticate(_ context.Context, u, p string) (*helperapi.AuthResponse, error) {
	if u == "alex" && p == "geheim" {
		return &helperapi.AuthResponse{OK: true, User: u, CanElevate: true}, nil
	}
	return nil, helperapi.ErrInvalidCredentials
}

func (fakeBackend) Elevate(_ context.Context, u, p string) (string, error) {
	if u == "alex" && p == "geheim" {
		return "test-grant", nil
	}
	return "", helperapi.ErrInvalidCredentials
}

func (fakeBackend) DropElevation(context.Context, string) error { return nil }

type fakeSetup struct{ err error }

func (f fakeSetup) SetupNeeded(context.Context) (bool, error) { return true, f.err }

func (f fakeSetup) SetupCreate(_ context.Context, req helperapi.SetupRequest) error {
	switch {
	case f.err != nil:
		return f.err
	case req.Username == "-bad":
		return helperapi.InvalidInput("Benutzername ungültig")
	case req.Code != "RIGHT":
		return helperapi.ErrBadCode
	}
	return nil
}

type env struct {
	h        http.Handler
	srv      *Server
	dockerMu sync.Mutex
	calls    []string
}

const indexHTML = `<!doctype html><html><head></head><body><app-root ngCspNonce="__CSP_NONCE__"></app-root></body></html>`

func fakeDocker(t *testing.T, e *env) *docker.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "dck")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.dockerMu.Lock()
		e.calls = append(e.calls, r.Method+" "+r.URL.Path)
		e.dockerMu.Unlock()
		switch {
		case r.URL.Path == "/containers/json":
			w.Write([]byte(`[{"Id":"` + web1ID + `","Names":["/web-1"],"State":"running","Status":"Up (unhealthy)"},{"Id":"` + strings.Repeat("b", 64) + `","Names":["/db"],"State":"exited"}]`))
		case r.URL.Path == "/networks":
			w.Write([]byte(`[{"Name":"app","Id":"` + strings.Repeat("c", 64) + `","Driver":"bridge","Scope":"local","Labels":{"secret":"x"},"IPAM":{"Config":[{"Subnet":"172.20.0.0/16","Gateway":"172.20.0.1"}]}}]`))
		case strings.HasPrefix(r.URL.Path, "/containers/missing/"):
			w.WriteHeader(404)
		default:
			w.WriteHeader(204)
		}
	}))
	ts.Listener = l
	ts.Start()
	t.Cleanup(ts.Close)
	return docker.New(sock)
}

func newEnv(t *testing.T, setup SetupHelper) *env {
	t.Helper()
	e := &env{}
	proc := t.TempDir()
	os.MkdirAll(filepath.Join(proc, "self"), 0o755)
	os.WriteFile(filepath.Join(proc, "self/mounts"), []byte("/dev/sda1 / ext4 rw 0 0\nproc /proc proc rw 0 0\n"), 0o644)
	cfg := sysmon.Config{Proc: proc, Sys: proc}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	al := audit.New(io.Discard)
	hub := sysmon.NewHub(cfg, time.Second, 8, 1)
	t.Cleanup(hub.Close)
	e.srv = New(Deps{
		Docker: fakeDocker(t, e),
		Auth:   auth.New(fakeBackend{}, al, auth.Config{SecureCookie: true}),
		Audit:  al,
		Helper: setup,
		Hub:    hub,
		Disks: sysmon.NewDiskReader(cfg, func(string) (sysmon.FSStat, error) {
			return sysmon.FSStat{Total: 100, Free: 40, Avail: 30}, nil
		}, time.Second),
		Sysmon: cfg,
		Logger: log,
		Web: fstest.MapFS{
			"index.html":         {Data: []byte(indexHTML)},
			"main-ABC.js":        {Data: []byte("console.log(1)")},
			"assets/logo.svg":    {Data: []byte("<svg/>")},
			".git/config":        {Data: []byte("secret")},
			"assets/sub/x.css":   {Data: []byte("a{}")},
			"media/font.woff2":   {Data: []byte("font")},
			"index.html.map.txt": {Data: []byte("x")},
		},
	})
	e.h = e.srv.Handler()
	return e
}

type session struct {
	cookie *http.Cookie
	csrf   string
}

func (e *env) do(method, path, body string, hdr map[string]string, s *session) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:5555"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if s != nil {
		r.AddCookie(s.cookie)
		if method != "GET" {
			r.Header.Set("X-CSRF-Token", s.csrf)
		}
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func (e *env) login(t *testing.T) *session {
	t.Helper()
	w := e.do("POST", "/api/auth/login", `{"username":"alex","password":"geheim"}`, nil, nil)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	var me struct {
		CSRF string `json:"csrfToken"`
	}
	json.Unmarshal(w.Body.Bytes(), &me)
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.CookieName {
			return &session{cookie: c, csrf: me.CSRF}
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var b struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("error body %q is not JSON: %v", w.Body, err)
	}
	return b.Error
}

var nonceRe = regexp.MustCompile(`'nonce-([A-Z2-7]{26})'`)

func TestSecurityHeadersOnAllResponses(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	for _, p := range []string{"/api/health", "/api/unknown", "/", "/containers", "/main-ABC.js", "/missing.js"} {
		w := e.do("GET", p, "", nil, nil)
		h := w.Header()
		csp := h.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self';", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'self'", "form-action 'self'", "img-src 'self' data:"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP %q lacks %q", p, csp, want)
			}
		}
		if strings.Contains(csp, "unsafe-inline") || !nonceRe.MatchString(csp) {
			t.Errorf("%s: CSP %q: want style nonce, no unsafe-inline", p, csp)
		}
		for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
			"Cross-Origin-Opener-Policy": "same-origin"} {
			if h.Get(k) != v {
				t.Errorf("%s: %s = %q, want %q", p, k, h.Get(k), v)
			}
		}
		if !strings.Contains(h.Get("Permissions-Policy"), "camera=()") || h.Get("X-Request-ID") == "" {
			t.Errorf("%s: Permissions-Policy/X-Request-ID missing", p)
		}
		if h.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: HSTS over plain HTTP", p)
		}
	}
	r := httptest.NewRequest("GET", "/api/health", nil)
	r.TLS = &tls.ConnectionState{}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if !strings.HasPrefix(w.Header().Get("Strict-Transport-Security"), "max-age=") {
		t.Error("HSTS missing over TLS")
	}
}

func TestIndexNonce(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	seen := map[string]bool{}
	for _, p := range []string{"/", "/index.html", "/docker/containers", "/assets"} {
		w := e.do("GET", p, "", nil, nil)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("GET %s: %d %v", p, w.Code, w.Header())
		}
		m := nonceRe.FindStringSubmatch(w.Header().Get("Content-Security-Policy"))
		if m == nil || !strings.Contains(w.Body.String(), `ngCspNonce="`+m[1]+`"`) || strings.Contains(w.Body.String(), "__CSP_NONCE__") {
			t.Errorf("GET %s: body %s does not carry header nonce %v", p, w.Body, m)
		}
		if seen[m[1]] {
			t.Errorf("nonce %s reused", m[1])
		}
		seen[m[1]] = true
	}
}

func TestStaticFiles(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	tests := []struct {
		path string
		code int
		body string
	}{
		{"/main-ABC.js", 200, "console.log(1)"},
		{"/assets/logo.svg", 200, "<svg/>"},
		{"/assets/sub/x.css", 200, "a{}"},
		{"/missing.js", 404, `{"error":"not_found"}`},
		{"/.git/config", 404, `{"error":"not_found"}`},
		{"/assets/../.git/config", 307, ""}, // ServeMux redirects to the clean path, which is 404
		{"/assets/", 200, "<app-root"},      // directory: SPA, never a listing
		{"/settings/users", 200, "<app-root"},
	}
	for _, tc := range tests {
		w := e.do("GET", tc.path, "", nil, nil)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("GET %s = %d %q, want %d containing %q", tc.path, w.Code, w.Body, tc.code, tc.body)
		}
	}
	if w := e.do("DELETE", "/", "", nil, nil); w.Code != 405 || errCode(t, w) != "method_not_allowed" {
		t.Errorf("DELETE / = %d %s", w.Code, w.Body)
	}
}

func TestWebRootBlocksSymlinkEscape(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte(indexHTML), 0o644)
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644)
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "leak.txt")); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := New(Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Web: root.FS(),
		Auth: auth.New(fakeBackend{}, audit.New(io.Discard), auth.Config{})})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/leak.txt", nil))
	if w.Code != 404 || strings.Contains(w.Body.String(), "secret") {
		t.Errorf("symlink escape: %d %s", w.Code, w.Body)
	}
}

func TestErrorFormatAndRouting(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	s := e.login(t)
	tests := []struct {
		name, method, path string
		sess               *session
		code               int
		errc               string
	}{
		{"unauthenticated api", "GET", "/api/docker/containers", nil, 401, "unauthorized"},
		{"unauthenticated unknown", "GET", "/api/nope", nil, 401, "unauthorized"},
		{"unknown route", "GET", "/api/nope", s, 404, "not_found"},
		{"removed system info", "GET", "/api/system/info", s, 404, "not_found"},
		{"removed system metrics", "GET", "/api/system/metrics", s, 404, "not_found"},
		{"wrong method", "GET", "/api/auth/logout", s, 405, "method_not_allowed"},
		{"unknown docker action", "POST", "/api/docker/containers/a/kill", s, 404, "not_found"},
		{"bad container id", "GET", "/api/docker/containers/a$b/stats", s, 400, "bad_request"},
		{"needs elevation", "POST", "/api/docker/containers/a/start", s, 403, "elevation_required"},
		{"bad every", "GET", "/api/system/stream?every=0", s, 400, "bad_request"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := e.do(tc.method, tc.path, "", nil, tc.sess)
			if w.Code != tc.code || errCode(t, w) != tc.errc {
				t.Errorf("%s %s = %d %s, want %d %s", tc.method, tc.path, w.Code, w.Body, tc.code, tc.errc)
			}
		})
	}
	w := e.do("POST", "/api/docker/containers/a/start", "", map[string]string{"X-CSRF-Token": "x"}, s)
	if w.Code != 403 || errCode(t, w) != "forbidden" {
		t.Errorf("wrong CSRF token: %d %s", w.Code, w.Body)
	}
}

func TestCrossOriginProtection(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	w := e.do("POST", "/api/auth/login", `{"username":"alex","password":"geheim"}`,
		map[string]string{"Sec-Fetch-Site": "cross-site"}, nil)
	if w.Code != 403 || errCode(t, w) != "forbidden" {
		t.Errorf("cross-site login: %d %s", w.Code, w.Body)
	}
	s := e.login(t)
	w = e.do("POST", "/api/auth/logout", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, s)
	if w.Code != 403 {
		t.Errorf("cross-site logout: %d", w.Code)
	}
}

var web1ID = strings.Repeat("1", 64)

func TestDockerRoutes(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	s := e.login(t)
	w := e.do("GET", "/api/docker/summary", "", nil, s)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"running":1,"paused":0,"stopped":1,"unhealthy":1,"total":2}` {
		t.Errorf("summary: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
		t.Fatalf("elevate: %d %s", w.Code, w.Body)
	}
	for _, a := range []string{"start", "stop", "restart"} {
		if w := e.do("POST", "/api/docker/containers/web-1/"+a, "", nil, s); w.Code != 204 {
			t.Errorf("%s: %d %s", a, w.Code, w.Body)
		}
	}
	if w := e.do("POST", "/api/docker/containers/missing/start", "", nil, s); w.Code != 404 || errCode(t, w) != "not_found" {
		t.Errorf("missing container: %d %s", w.Code, w.Body)
	}
	e.dockerMu.Lock()
	defer e.dockerMu.Unlock()
	// Lifecycle calls reach the helper only by full ID (M5); unknown names
	// stop at the resolution.
	want := []string{"GET /containers/json",
		"GET /containers/json", "POST /containers/" + web1ID + "/start",
		"GET /containers/json", "POST /containers/" + web1ID + "/stop",
		"GET /containers/json", "POST /containers/" + web1ID + "/restart",
		"GET /containers/json"}
	if strings.Join(e.calls, "|") != strings.Join(want, "|") {
		t.Errorf("docker calls = %v, want %v", e.calls, want)
	}
}

func TestDockerNetworks(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	if w := e.do("GET", "/api/docker/networks", "", nil, nil); w.Code != 401 {
		t.Errorf("networks without session: %d %s", w.Code, w.Body)
	}
	s := e.login(t)
	w := e.do("GET", "/api/docker/networks", "", nil, s)
	want := `[{"id":"` + strings.Repeat("c", 64) + `","name":"app","driver":"bridge","scope":"local","internal":false,"attachable":false,` +
		`"ipam":[{"subnet":"172.20.0.0/16","gateway":"172.20.0.1"}],"editable":true,"fixedIpPossible":true}]`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("networks: %d %s, want %s", w.Code, w.Body, want)
	}
	if w := e.do("POST", "/api/docker/networks", "", nil, s); w.Code != 405 {
		t.Errorf("POST networks: %d, want 405", w.Code)
	}
	e.srv.docker = docker.New(filepath.Join(t.TempDir(), "none.sock"))
	if w := e.do("GET", "/api/docker/networks", "", nil, s); w.Code != 503 || errCode(t, w) != "docker_unavailable" {
		t.Errorf("networks without docker: %d %s", w.Code, w.Body)
	}
}

func TestDockerUnavailable(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	e.srv.docker = docker.New(filepath.Join(t.TempDir(), "none.sock"))
	s := e.login(t)
	if w := e.do("GET", "/api/docker/summary", "", nil, s); w.Code != 503 || errCode(t, w) != "docker_unavailable" {
		t.Errorf("summary without docker: %d %s", w.Code, w.Body)
	}
}

func TestSetupEndpoints(t *testing.T) {
	down := newEnv(t, fakeSetup{err: errors.New("dial unix: no such file")})
	w := down.do("GET", "/api/setup/status", "", nil, nil)
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != `{"error":"helper_unavailable"}` {
		t.Errorf("status with helper down: %d %s", w.Code, w.Body)
	}

	e := newEnv(t, fakeSetup{})
	w = e.do("POST", "/api/setup", `{"code":"x","username":"-bad","password":"p","sudo":true}`, nil, nil)
	if w.Code != 422 || errCode(t, w) != "invalid_input" || !strings.Contains(w.Body.String(), `"message":"Benutzername ungültig"`) {
		t.Errorf("invalid input: %d %s", w.Code, w.Body)
	}
	for i := range 5 {
		w := e.do("POST", "/api/setup", `{"code":"WRONG","username":"alex","password":"p","sudo":true}`, nil, nil)
		if w.Code != 403 || errCode(t, w) != "invalid_setup_code" {
			t.Fatalf("attempt %d: %d %s", i, w.Code, w.Body)
		}
	}
	w = e.do("POST", "/api/setup", `{"code":"RIGHT","username":"alex","password":"p","sudo":true}`, nil, nil)
	if w.Code != 429 || errCode(t, w) != "rate_limited" || w.Header().Get("Retry-After") == "" {
		t.Errorf("after 5 bad codes: %d %s Retry-After=%q", w.Code, w.Body, w.Header().Get("Retry-After"))
	}
}

func TestSystemStaticAndDisks(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	s := e.login(t)
	w := e.do("GET", "/api/system/static", "", nil, s)
	for _, k := range []string{`"hostname"`, `"osPrettyName"`, `"kernel"`, `"cpuModel"`} {
		if !strings.Contains(w.Body.String(), k) {
			t.Errorf("static lacks %s: %s", k, w.Body)
		}
	}
	w = e.do("GET", "/api/system/disks", "", nil, s)
	want := `[{"mount":"/","device":"/dev/sda1","fsType":"ext4","totalBytes":100,"usedBytes":60,"availBytes":30,"state":"ok"}]`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Errorf("disks = %d %s, want %s", w.Code, w.Body, want)
	}
}

func TestSystemDrivesRequiresSession(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	w := e.do("GET", "/api/system/drives", "", nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated drives = %d, want 401", w.Code)
	}
	w = e.do("GET", "/api/system/drives", "", nil, e.login(t))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("empty drive inventory = %d %s", w.Code, w.Body)
	}
}

func TestRecoverMiddleware(t *testing.T) {
	h := observe(slog.New(slog.NewTextHandler(io.Discard, nil)), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 500 || errCode(t, w) != "internal" || strings.Contains(w.Body.String(), "boom") {
		t.Errorf("panic: %d %s", w.Code, w.Body)
	}
}

// readEvent reads SSE lines until a blank line and returns the event block.
func readEvent(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	var b strings.Builder
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read stream: %v (so far %q)", err, b.String())
		}
		if line == "\n" {
			return b.String()
		}
		b.WriteString(line)
	}
}

func TestStreamLimitAndLogout(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	s := e.login(t)

	get := func() *http.Response {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", ts.URL+"/api/system/stream", nil)
		req.AddCookie(s.cookie)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := get()
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %v", resp.StatusCode, resp.Header)
	}
	br := bufio.NewReader(resp.Body)
	if ev := readEvent(t, br); ev != "retry: 3000\n" {
		t.Fatalf("first event %q", ev)
	}

	second := get() // limit per session is 1 in this env
	b, _ := io.ReadAll(second.Body)
	second.Body.Close()
	if second.StatusCode != 503 || !strings.Contains(string(b), "too_many_streams") {
		t.Errorf("second stream: %d %s", second.StatusCode, b)
	}

	if w := e.do("POST", "/api/auth/logout", "", nil, s); w.Code != 204 {
		t.Fatalf("logout: %d", w.Code)
	}
	deadline := time.After(5 * time.Second)
	got := make(chan string, 1)
	go func() {
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				got <- "EOF"
				return
			}
			if strings.HasPrefix(line, "event: session") {
				next, _ := br.ReadString('\n')
				got <- next
				return
			}
		}
	}()
	select {
	case v := <-got:
		if v != "data: revoked\n" {
			t.Errorf("after logout got %q, want data: revoked", v)
		}
	case <-deadline:
		t.Fatal("stream not ended after logout")
	}
}

func TestCloseStreamsEndsStreams(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	s := e.login(t)
	req, _ := http.NewRequestWithContext(t.Context(), "GET", ts.URL+"/api/system/stream", nil)
	req.AddCookie(s.cookie)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	readEvent(t, bufio.NewReader(resp.Body))
	e.srv.CloseStreams()
	done := make(chan struct{})
	go func() { io.Copy(io.Discard, resp.Body); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream still open after CloseStreams")
	}
}

// The setup audit must never record an unchecked user name: the helper rejects
// bad names only after the code check, so bad-code and blocked events see raw input.
func TestSetupAuditSanitizesUsername(t *testing.T) {
	tests := []struct {
		name, user, want string
	}{
		{"valid", "alex", "alex"},
		{"forged log line", "alex\nuser=root", "<invalid>"},
		{"too long", strings.Repeat("a", 65), "<invalid>"},
		{"shell chars", "x;id", "<invalid>"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, fakeSetup{})
			var buf bytes.Buffer
			e.srv.audit = audit.New(&buf)
			body, _ := json.Marshal(map[string]any{"code": "WRONG", "username": tc.user, "password": "p", "sudo": true})
			if w := e.do("POST", "/api/setup", string(body), nil, nil); w.Code != 403 {
				t.Fatalf("POST /api/setup user %q: %d %s, want 403", tc.user, w.Code, w.Body)
			}
			var rec struct {
				Audit, User string
			}
			if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
				t.Fatalf("audit record %q: %v", buf.String(), err)
			}
			if rec.Audit != "setup_bad_code" || rec.User != tc.want {
				t.Errorf("audit for user %q = %s/%q, want setup_bad_code/%q", tc.user, rec.Audit, rec.User, tc.want)
			}
		})
	}
}
