package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
)

// Tests of the stack routes of dockpitd (stack spec §15, ST-T-39, ST-T-67).

const (
	stName     = "media"
	stBase     = "/api/docker/stacks/" + stName
	stHelper   = "/v1/docker/stacks/" + stName
	stJobPath  = "/api/docker/stack-jobs/" + testJob
	stSecret   = "TOPSECRET_YAML"
	stSecret2  = "TOPSECRET_ENV"
	stGrant    = "Bearer grant-alex"
	stConfirm  = `{"confirmNonce":"` + testNonce + `","confirmName":"media"}`
	stPreviewB = `{"revision":"` + "RRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRRR" + `","waitSeconds":30,"keepBackup":false}`
)

var (
	stRev     = strings.Repeat("R", 43)
	stOldID   = strings.Repeat("a", 64)
	stImageID = "sha256:" + strings.Repeat("b", 64)
)

func validStackList() map[string]any {
	return map[string]any{
		"stacks": []any{map[string]any{
			"name": stName, "state": "ok", "deployed": true, "draftDiffersFromDeployed": false,
			"lastOutcome": "applied", "applying": false, "orphanedServices": 0,
			"services": []any{map[string]any{"service": "app", "containerName": "media-app-1",
				"image": "ghcr.io/x/app:2.1", "state": "running", "health": "healthy", "sync": "in_sync"}},
			"secretField": "SECRET_FIELD",
		}},
		"unmanagedProjects": []any{"nextcloud"},
	}
}

func validStackStatus() map[string]any {
	return validStackList()["stacks"].([]any)[0].(map[string]any)
}

func validStackDetails() map[string]any {
	return map[string]any{
		"name": stName, "state": "ok", "lastOutcome": "", "draftDiffersFromDeployed": true, "deployed": nil,
		"draft": map[string]any{"yaml": "services:\n  app:\n    environment:\n      KEY: " + stSecret + "\n",
			"revision": stRev, "savedAt": "2026-11-28T10:00:00Z", "savedBy": "alex"},
	}
}

func validStackPreview() map[string]any {
	return map[string]any{
		"confirmNonce": testNonce, "expiresAt": "2026-11-28T10:02:00Z", "confirmName": stName,
		"stack": stName, "revision": stRev, "order": []any{"db", "app"},
		"services": []any{
			map[string]any{"service": "db", "containerName": "media-db-1", "action": "create",
				"image": "postgres:16", "imageId": stImageID, "changes": []any{}, "adjustments": []any{},
				"networks": []any{map[string]any{"name": "media_default", "project": true, "aliases": []any{"db"}}},
				"warnings": []any{}},
			map[string]any{"service": "app", "containerName": "media-app-1", "action": "replace", "oldId": stOldID,
				"image": "ghcr.io/x/app:2.1", "imageId": stImageID,
				"changes": []any{
					map[string]any{"path": "image", "old": "ghcr.io/x/app:2.0", "new": "ghcr.io/x/app:2.1", "sensitive": false},
					map[string]any{"path": "env.KEY", "old": "", "new": stSecret2, "sensitive": true}},
				"adjustments": []any{}, "networks": []any{},
				"impact": map[string]any{"downtime": true, "writableLayerBytes": 0, "writableLayerLost": false,
					"anonymousVolumesKept": []any{}, "anonymousVolumesDetached": []any{}},
				"warnings": []any{"rollback_data_compat", "writable_bind_setuid"}},
		},
		"keepBackup": false, "estimatedSeconds": 410, "budgetSeconds": 2700,
		"networksCreated":  []any{map[string]any{"name": "media_default", "subnets": []any{"172.30.0.0/24"}}},
		"volumesCreated":   []any{"media_data"},
		"orphanedServices": []any{map[string]any{"service": "old", "containerId": stOldID, "name": "media-old-1"}},
		"warnings":         []any{"orphaned_services"},
		"calls":            []any{"POST /v1.44/networks/create  name=media_default"},
	}
}

func validStackJob() map[string]any {
	return map[string]any{
		"jobId": testJob, "kind": "stack", "stack": stName, "phase": "services", "outcome": nil,
		"currentService": "app", "step": "", "code": "", "message": dockeredit.StackJobMessages()[0], "notes": []any{},
		"services": []any{map[string]any{"service": "app", "action": "replace", "phase": dockeredit.PhaseNewStarted}},
	}
}

func validDiscardPreview() map[string]any {
	return map[string]any{"name": stName, "revision": stRev, "size": 120, "savedAt": "2026-11-28T10:00:00Z",
		"savedBy": "alex", "confirmNonce": testNonce, "expiresAt": "2026-11-28T10:02:00Z"}
}

// stackHelper is a fake helper for the stack routes: one answer per
// "METHOD path", every call recorded with body and bearer.
type stackHelper struct {
	mu      sync.Mutex
	calls   []string
	bodies  []string
	auths   []string
	answers map[string]func(http.ResponseWriter, *http.Request)
}

func (h *stackHelper) serve(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		h.mu.Lock()
		h.calls = append(h.calls, key)
		h.bodies = append(h.bodies, string(body))
		h.auths = append(h.auths, r.Header.Get("Authorization"))
		answer := h.answers[key]
		h.mu.Unlock()
		if answer == nil {
			t.Errorf("unexpected helper request %q", key)
			w.WriteHeader(500)
			return
		}
		answer(w, r)
	}
}

func (h *stackHelper) set(key string, answer func(http.ResponseWriter, *http.Request)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answers[key] = answer
}

func (h *stackHelper) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

func (h *stackHelper) last() (call, body, auth string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.calls) - 1
	return h.calls[n], h.bodies[n], h.auths[n]
}

func stackJSON(status int, v any) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { jsonAnswer(status, v)(w) }
}

func stackRaw(status int, contentType, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

// lockedWriter serialises writes of several loggers into one buffer.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

type stackEnv struct {
	*pullEnv
	fake *stackHelper
	s    *session
}

func newStackEnv(t *testing.T) *stackEnv {
	t.Helper()
	h := &stackHelper{answers: map[string]func(http.ResponseWriter, *http.Request){
		"GET /v1/docker/stacks":                 stackJSON(200, validStackList()),
		"GET " + stHelper + "/status":           stackJSON(200, validStackStatus()),
		"GET " + stHelper:                       stackJSON(200, validStackDetails()),
		"PUT " + stHelper:                       stackJSON(200, map[string]any{"revision": stRev, "findings": []any{map[string]any{"code": "version_obsolete", "path": "version", "line": 1, "column": 1}}}),
		"POST " + stHelper + "/import":          stackJSON(200, map[string]any{"revision": stRev, "findings": []any{}}),
		"POST " + stHelper + "/validate":        stackJSON(200, map[string]any{"valid": true, "findings": []any{}, "missingImages": []any{map[string]any{"service": "app", "ref": "nginx:1"}}}),
		"POST " + stHelper + "/preview":         stackJSON(200, validStackPreview()),
		"POST " + stHelper + "/apply":           stackJSON(202, map[string]any{"jobId": testJob}),
		"POST " + stHelper + "/discard/preview": stackJSON(200, validDiscardPreview()),
		"POST " + stHelper + "/discard":         stackRaw(204, "", ""),
		"GET /v1/docker/stack-jobs/" + testJob:  stackJSON(200, validStackJob()),
	}}
	pe := newPullEnv(t, h.serve(t))
	// Both loggers share one buffer; concurrent requests need one lock.
	logs := &lockedWriter{w: pe.logs}
	pe.srv.audit = audit.New(logs)
	pe.srv.auth = auth.New(userBackend{}, pe.srv.audit, auth.Config{SecureCookie: true, Now: pe.clock.Now})
	pe.srv.log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	pe.env.h = pe.srv.Handler()
	return &stackEnv{pullEnv: pe, fake: h, s: pe.loginAs(t, "alex")}
}

// TestStackRoutesFlow covers the stack routes: helper path, bearer, newly
// serialised bodies, projection, no-store and one audit event per
// operation without YAML or nonces (§15, §16).
func TestStackRoutesFlow(t *testing.T) {
	e := newStackEnv(t)
	tests := []struct {
		method, path, body string
		status             int
		helper, helperBody string
		bearer             bool
	}{
		{"GET", "/api/docker/stacks", "", 200, "GET /v1/docker/stacks", "", false},
		{"GET", stBase + "/status", "", 200, "GET " + stHelper + "/status", "", false},
		{"GET", stBase, "", 200, "GET " + stHelper, "", true},
		{"PUT", stBase, "{ \"yaml\": \"services: {}\\n# " + stSecret + " <&>\",\n \"baseRevision\": \"\" }", 200,
			"PUT " + stHelper, `{"yaml":"services: {}\n# ` + stSecret + ` <&>","baseRevision":""}`, true},
		{"POST", stBase + "/import", `{ "yaml": "x: ` + stSecret + `" }`, 200, "POST " + stHelper + "/import", `{"yaml":"x: ` + stSecret + `"}`, true},
		{"POST", stBase + "/validate", `{"yaml":"x: ` + stSecret + `"}`, 200, "POST " + stHelper + "/validate", `{"yaml":"x: ` + stSecret + `"}`, true},
		{"POST", stBase + "/preview", " " + stPreviewB, 200, "POST " + stHelper + "/preview", stPreviewB, true},
		{"POST", stBase + "/apply", stConfirm, 202, "POST " + stHelper + "/apply", stConfirm, true},
		{"POST", stBase + "/discard/preview", "", 200, "POST " + stHelper + "/discard/preview", "", true},
		{"POST", stBase + "/discard", stConfirm, 204, "POST " + stHelper + "/discard", stConfirm, true},
		{"GET", stJobPath, "", 200, "GET /v1/docker/stack-jobs/" + testJob, "", true},
	}
	for _, tt := range tests {
		w := e.do(tt.method, tt.path, tt.body, nil, e.s)
		if w.Code != tt.status {
			t.Fatalf("%s %s = %d %s, want %d", tt.method, tt.path, w.Code, w.Body, tt.status)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: Cache-Control %q", tt.method, tt.path, w.Header().Get("Cache-Control"))
		}
		if strings.Contains(w.Body.String(), "SECRET_FIELD") {
			t.Errorf("%s %s: unknown helper field passed the projection", tt.method, tt.path)
		}
		call, body, bearer := e.fake.last()
		if call != tt.helper || body != tt.helperBody {
			t.Errorf("%s %s: helper got %q %q, want %q %q", tt.method, tt.path, call, body, tt.helper, tt.helperBody)
		}
		if (bearer == stGrant) != tt.bearer || (!tt.bearer && bearer != "") {
			t.Errorf("%s %s: helper bearer %q", tt.method, tt.path, bearer)
		}
	}
	for op, outcome := range map[string]string{"get": "success", "save": "success", "import": "success", "validate": "success",
		"preview": "success", "apply_start": "success", "discard_preview": "success", "discard": "discarded"} {
		l := auditLines(t, e.logs, "docker_stack_"+op)
		if len(l) != 1 || l[0]["outcome"] != outcome || l[0]["name"] != stName || l[0]["kind"] != "stack" || l[0]["user"] != "alex" {
			t.Errorf("audit docker_stack_%s = %v", op, l)
		}
	}
	if l := auditLines(t, e.logs, "docker_stack_apply_start"); len(l) != 1 || l[0]["job"] != testJob {
		t.Errorf("apply_start audit = %v", l)
	}
	if l := auditLines(t, e.logs, "docker_stack_save"); len(l) != 1 || l[0]["revision"] != stRev {
		t.Errorf("save audit = %v", l)
	}
	if l := auditLines(t, e.logs, "docker_stack_preview"); len(l) != 1 || l[0]["revision"] != stRev ||
		!strings.Contains(e.logs.String(), "services.app.env.KEY") {
		t.Errorf("preview audit = %v", l)
	}
	if n := len(auditLines(t, e.logs, "docker_stack_job")); n != 0 {
		t.Errorf("job polls audited %d times", n)
	}
	// YAML, sensitive values and nonces never reach the logs (§15, §16).
	for _, secret := range []string{stSecret, stSecret2, testNonce, "services: {}"} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("logs contain %q", secret)
		}
	}
}

// TestStackRequestRejections: invalid paths and bodies never reach the
// helper (§15).
func TestStackRequestRejections(t *testing.T) {
	e := newStackEnv(t)
	big := strings.Repeat("a", maxStackYAML+1)
	tests := []struct {
		name, method, path, body string
		hdr                      map[string]string
		status                   int
		code                     string
	}{
		{"name uppercase", "GET", "/api/docker/stacks/Media", "", nil, 400, "bad_request"},
		{"name reserved", "GET", "/api/docker/stacks/x-dockpit-bak-1", "", nil, 400, "bad_request"},
		{"name too long", "PUT", "/api/docker/stacks/" + strings.Repeat("a", 33), `{"yaml":""}`, nil, 400, "bad_request"},
		{"status name", "GET", "/api/docker/stacks/-x/status", "", nil, 400, "bad_request"},
		{"job id short", "GET", "/api/docker/stack-jobs/abc", "", nil, 400, "bad_request"},
		{"job id char", "GET", "/api/docker/stack-jobs/abcdefghijklmnopqrstu.", "", nil, 400, "bad_request"},
		{"media type", "PUT", stBase, `{"yaml":""}`, map[string]string{"Content-Type": "text/plain"}, 415, "unsupported_media_type"},
		{"unknown field", "PUT", stBase, `{"yaml":"","x":1}`, nil, 400, "invalid_input"},
		{"two values", "PUT", stBase, `{"yaml":""}{}`, nil, 400, "invalid_input"},
		{"duplicate key", "PUT", stBase, `{"yaml":"a","yaml":"b"}`, nil, 400, "invalid_input"},
		{"import yaml missing", "POST", stBase + "/import", `{}`, nil, 400, "invalid_input"},
		{"import rejects base revision", "POST", stBase + "/import", `{"yaml":"a", "baseRevision":""}`, nil, 400, "invalid_input"},
		{"import too large", "POST", stBase + "/import", `{"yaml":"` + big + `"}`, nil, 400, "invalid_input"},
		{"yaml missing", "POST", stBase + "/validate", `{}`, nil, 400, "invalid_input"},
		{"yaml too large", "PUT", stBase, `{"yaml":"` + big + `"}`, nil, 400, "invalid_input"},
		{"validate too large", "POST", stBase + "/validate", `{"yaml":"` + big + `"}`, nil, 400, "invalid_input"},
		{"yaml invalid utf-8", "PUT", stBase, "{\"yaml\":\"a\xff\"}", nil, 400, "invalid_input"},
		{"base revision", "PUT", stBase, `{"yaml":"","baseRevision":"short"}`, nil, 400, "invalid_input"},
		{"preview range", "POST", stBase + "/preview", strings.Replace(stPreviewB, "30", "5", 1), nil, 422, "invalid_input"},
		{"preview too large", "POST", stBase + "/preview", `{"revision":"` + strings.Repeat(" ", dockeredit.MaxStackPreviewBody) + `"}`, nil, 400, "invalid_input"},
		{"apply nonce", "POST", stBase + "/apply", `{"confirmNonce":"x","confirmName":"media"}`, nil, 400, "invalid_input"},
		{"discard unknown", "POST", stBase + "/discard", `{"confirmNonce":"` + testNonce + `","confirmName":"media","x":1}`, nil, 400, "invalid_input"},
		{"discard preview body", "POST", stBase + "/discard/preview", `{}`, nil, 400, "invalid_input"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := e.fake.callCount()
			w := e.do(tt.method, tt.path, tt.body, tt.hdr, e.s)
			if w.Code != tt.status || errCode(t, w) != tt.code {
				t.Errorf("%s %s = %d %s, want %d %s", tt.method, tt.path, w.Code, w.Body, tt.status, tt.code)
			}
			if e.fake.callCount() != before {
				t.Error("helper was called")
			}
		})
	}
	// An invalid name never enters the audit event.
	for _, l := range auditLines(t, e.logs, "docker_stack_get") {
		if l["name"] != "" || l["outcome"] != "invalid" {
			t.Errorf("audit of an invalid name = %v", l)
		}
	}
}

// countingReader counts the bytes a handler read from a request body.
type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func largeSaveBody() string {
	// 256 KiB of '<' as JSON escapes: about 1.5 MiB, within 1600 KiB.
	return `{"yaml":"` + strings.Repeat(`<`, maxStackYAML) + `"}`
}

// TestStackLargeBodies is ST-T-67 (SA-18): the 1600 KiB limit applies
// only behind session and elevation, two large bodies at a time, and a
// manipulated draft from the helper is a 502.
func TestStackLargeBodies(t *testing.T) {
	e := newStackEnv(t)
	plain := e.login(t) // session without elevation
	for _, tt := range []struct {
		name   string
		s      *session
		status int
	}{{"no session", nil, 401}, {"no elevation", plain, 403}} {
		cr := &countingReader{r: strings.NewReader(largeSaveBody())}
		r := httptest.NewRequest("PUT", stBase, cr)
		r.Header.Set("Content-Type", "application/json")
		if tt.s != nil {
			r.AddCookie(tt.s.cookie)
			r.Header.Set("X-CSRF-Token", tt.s.csrf)
		}
		w := httptest.NewRecorder()
		before := e.fake.callCount()
		e.env.h.ServeHTTP(w, r)
		if w.Code != tt.status || cr.n.Load() > defaultBodyLimit {
			t.Errorf("%s: %d after reading %d bytes", tt.name, w.Code, cr.n.Load())
		}
		if e.fake.callCount() != before {
			t.Errorf("%s: helper called", tt.name)
		}
	}
	// Elevated: the exception admits the full body, forwarded unescaped.
	if w := e.do("PUT", stBase, largeSaveBody(), nil, e.s); w.Code != 200 {
		t.Fatalf("large elevated save: %d %s", w.Code, w.Body)
	}
	if _, body, _ := e.fake.last(); body != `{"yaml":"`+strings.Repeat("<", maxStackYAML)+`","baseRevision":""}` {
		t.Errorf("forwarded body has %d bytes", len(body))
	}

	for _, tt := range []struct {
		session *session
		status  int
	}{{nil, http.StatusUnauthorized}, {plain, http.StatusForbidden}, {e.s, http.StatusOK}} {
		before := e.fake.callCount()
		w := e.do("POST", stBase+"/import", largeSaveBody(), nil, tt.session)
		if w.Code != tt.status {
			t.Errorf("large import = %d, want %d", w.Code, tt.status)
		}
		if (e.fake.callCount() > before) != (tt.status == http.StatusOK) {
			t.Error("large import helper request crossed the elevation gate")
		}
	}

	// Three concurrent saves: the third is 429 with Retry-After 2.
	gate, entered := make(chan struct{}), make(chan struct{}, 2)
	e.fake.set("PUT "+stHelper, func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-gate
		stackJSON(200, map[string]any{"revision": stRev, "findings": []any{}})(w, r)
	})
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range 2 {
		wg.Go(func() { codes[i] = e.do("PUT", stBase, `{"yaml":"a: 1"}`, nil, e.s).Code })
	}
	<-entered
	<-entered
	w := e.do("POST", stBase+"/validate", `{"yaml":"a: 1"}`, nil, e.s)
	if w.Code != 429 || errCode(t, w) != "rate_limited" || w.Header().Get("Retry-After") != "2" {
		t.Errorf("third large body = %d %s Retry-After %q", w.Code, w.Body, w.Header().Get("Retry-After"))
	}
	close(gate)
	wg.Wait()
	if codes[0] != 200 || codes[1] != 200 {
		t.Errorf("concurrent saves = %v", codes)
	}
	if l := auditLines(t, e.logs, "docker_stack_validate"); len(l) != 1 || l[0]["outcome"] != "rate_limited" {
		t.Errorf("rate limited audit = %v", l)
	}
	if w := e.do("PUT", stBase, `{"yaml":"a: 1"}`, nil, e.s); w.Code != 200 {
		t.Errorf("slots not released: %d", w.Code)
	}

	// get with a manipulated draft: invalid UTF-8 or over 256 KiB.
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"invalid utf-8": stackRaw(200, "application/json", `{"name":"media","state":"ok","lastOutcome":"","draft":{"yaml":"a`+"\xff"+`","revision":"`+stRev+`","savedAt":"2026-11-28T10:00:00Z","savedBy":"alex"},"deployed":null}`),
		"300 KiB": func(w http.ResponseWriter, r *http.Request) {
			d := validStackDetails()
			d["draft"].(map[string]any)["yaml"] = strings.Repeat("a", 300<<10)
			stackJSON(200, d)(w, r)
		},
	} {
		e.fake.set("GET "+stHelper, answer)
		if w := e.do("GET", stBase, "", nil, e.s); w.Code != 502 || errCode(t, w) != "docker_error" {
			t.Errorf("get with %s draft = %d %s", name, w.Code, w.Body)
		}
	}
}

// TestLimitBodies: the global limit holds for every handler; largeBody
// lifts it to its own limit only with an elevation token in the context
// (D5-1), otherwise the 4 KiB stay.
func TestLimitBodies(t *testing.T) {
	e := newStackEnv(t)
	elevated := func(h http.Handler) http.Handler { return e.srv.auth.Require(e.srv.auth.RequireElevated(h)) }
	plain := func(h http.Handler) http.Handler { return h }
	for _, tt := range []struct {
		name string
		wrap func(http.Handler) http.Handler
		read func(http.ResponseWriter, *http.Request) io.Reader
		want int
	}{
		{"default", plain, func(_ http.ResponseWriter, r *http.Request) io.Reader { return r.Body }, defaultBodyLimit},
		{"default elevated", elevated, func(_ http.ResponseWriter, r *http.Request) io.Reader { return r.Body }, defaultBodyLimit},
		{"large without token", plain, func(w http.ResponseWriter, r *http.Request) io.Reader { return largeBody(w, r, 10000) }, defaultBodyLimit},
		{"large session only", e.srv.auth.Require, func(w http.ResponseWriter, r *http.Request) io.Reader { return largeBody(w, r, 10000) }, defaultBodyLimit},
		{"large elevated", elevated, func(w http.ResponseWriter, r *http.Request) io.Reader { return largeBody(w, r, 10000) }, 10000},
	} {
		n := -1
		var err error
		h := limitBodies(tt.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b []byte
			b, err = io.ReadAll(tt.read(w, r))
			n = len(b)
		})))
		r := httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("x", 20000)))
		r.AddCookie(e.s.cookie)
		r.Header.Set("X-CSRF-Token", e.s.csrf)
		h.ServeHTTP(httptest.NewRecorder(), r)
		if n != tt.want {
			t.Errorf("%s: read %d bytes, want %d", tt.name, n, tt.want)
		}
		if _, ok := errors.AsType[*http.MaxBytesError](err); !ok {
			t.Errorf("%s: err = %v, want MaxBytesError", tt.name, err)
		}
	}
	// Without limitBodies, largeBody keeps the body's own limit.
	r := httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("x", 100)))
	r.Body = http.MaxBytesReader(nil, r.Body, 10)
	if b, _ := io.ReadAll(largeBody(httptest.NewRecorder(), r, 50)); len(b) != 10 {
		t.Errorf("largeBody outside the chain read %d bytes", len(b))
	}
}

// TestStackErrorWhitelist covers the code whitelist of §14.
func TestStackErrorWhitelist(t *testing.T) {
	e := newStackEnv(t)
	tests := []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request)
		status int
		body   string
		retry  bool
	}{
		{"busy", stackJSON(409, map[string]any{"error": "busy"}), 409, `{"error":"busy"}`, true},
		{"rate", stackJSON(429, map[string]any{"error": "rate_limited"}), 429, `{"error":"rate_limited"}`, true},
		{"nonces", stackJSON(429, map[string]any{"error": "too_many_confirmations"}), 429, `{"error":"too_many_confirmations"}`, true},
		{"mux 404", stackRaw(404, "text/plain; charset=utf-8", "404 page not found\n"), 503, `{"error":"stack_unavailable"}`, false},
		{"not found", stackJSON(404, map[string]any{"error": "stack_not_found"}), 404, `{"error":"stack_not_found"}`, false},
		{"denied", stackJSON(403, map[string]any{"error": "denied"}), 403, `{"error":"denied"}`, false},
		{"internal", stackJSON(500, map[string]any{"error": "internal"}), 500, `{"error":"internal"}`, false},
		{"docker unavailable", stackJSON(503, map[string]any{"error": "docker_unavailable"}), 503, `{"error":"docker_unavailable"}`, false},
		{"edit in progress", stackJSON(409, map[string]any{"error": "edit_in_progress"}), 409, `{"error":"edit_in_progress"}`, false},
		{"service state", stackJSON(409, map[string]any{"error": "stack_service_state", "service": "app", "state": "paused"}),
			409, `{"error":"stack_service_state","service":"app","state":"paused"}`, false},
		{"service state unknown", stackJSON(409, map[string]any{"error": "stack_service_state", "service": "app", "state": "running"}), 502, `{"error":"docker_error"}`, false},
		{"service state without service", stackJSON(409, map[string]any{"error": "stack_service_state", "state": "dead"}), 502, `{"error":"docker_error"}`, false},
		{"budget", stackJSON(422, map[string]any{"error": "stack_budget_exceeded", "estimatedSeconds": 3000, "budgetSeconds": 2700}),
			422, `{"error":"stack_budget_exceeded","estimatedSeconds":3000,"budgetSeconds":2700}`, false},
		{"image missing", stackJSON(422, map[string]any{"error": "image_missing", "missingImages": []any{map[string]any{"service": "app", "ref": "nginx:1"}}}),
			422, `{"error":"image_missing","missingImages":[{"service":"app","ref":"nginx:1"}]}`, false},
		{"image missing bad ref", stackJSON(422, map[string]any{"error": "image_missing", "missingImages": []any{map[string]any{"service": "app", "ref": "Bad Ref"}}}), 502, `{"error":"docker_error"}`, false},
		{"stack invalid", stackJSON(422, map[string]any{"error": "stack_invalid", "findings": []any{map[string]any{"code": "privileged_forbidden", "path": "services.app.privileged", "line": 3, "column": 5, "service": "app"}}}),
			422, `{"error":"stack_invalid","findings":[{"code":"privileged_forbidden","path":"services.app.privileged","line":3,"column":5,"service":"app"}]}`, false},
		{"finding path NUL", stackJSON(422, map[string]any{"error": "stack_invalid", "findings": []any{map[string]any{"code": "invalid_value", "path": "a\x00b"}}}), 502, `{"error":"docker_error"}`, false},
		{"finding path long", stackJSON(422, map[string]any{"error": "yaml_invalid", "findings": []any{map[string]any{"code": "yaml_syntax", "path": strings.Repeat("a", 257)}}}), 502, `{"error":"docker_error"}`, false},
		{"finding code unknown", stackJSON(422, map[string]any{"error": "stack_invalid", "findings": []any{map[string]any{"code": "evil", "path": "x"}}}), 502, `{"error":"docker_error"}`, false},
		{"finding line negative", stackJSON(422, map[string]any{"error": "stack_invalid", "findings": []any{map[string]any{"code": "invalid_value", "path": "x", "line": -1}}}), 502, `{"error":"docker_error"}`, false},
		{"unknown code", stackJSON(409, map[string]any{"error": "remove_refused"}), 502, `{"error":"docker_error"}`, false},
		{"code with wrong status", stackJSON(418, map[string]any{"error": "busy"}), 502, `{"error":"docker_error"}`, false},
		{"403 not JSON", stackRaw(403, "text/plain", "forbidden"), 502, `{"error":"docker_error"}`, false},
		{"bad JSON", stackRaw(200, "application/json", "{"), 502, `{"error":"docker_error"}`, false},
		{"result not an object", stackRaw(200, "application/json", "[]"), 502, `{"error":"docker_error"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e.fake.set("POST "+stHelper+"/preview", tt.answer)
			w := e.do("POST", stBase+"/preview", stPreviewB, nil, e.s)
			if w.Code != tt.status || strings.TrimSpace(w.Body.String()) != tt.body {
				t.Errorf("preview = %d %s, want %d %s", w.Code, w.Body, tt.status, tt.body)
			}
			if (w.Header().Get("Retry-After") == "2") != tt.retry {
				t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
			}
		})
	}
	if l := auditLines(t, e.logs, "docker_stack_preview"); len(l) != len(tests) {
		t.Errorf("preview audit lines = %d, want %d", len(l), len(tests))
	}

	// Helper 403 elevation_required ends the local grant (RejectElevation).
	e.fake.set("GET "+stHelper, stackJSON(403, map[string]any{"error": "elevation_required"}))
	if w := e.do("GET", stBase, "", nil, e.s); w.Code != 403 || errCode(t, w) != "elevation_required" {
		t.Fatalf("helper elevation_required = %d %s", w.Code, w.Body)
	}
	before := e.fake.callCount()
	if w := e.do("GET", stBase, "", nil, e.s); w.Code != 403 || errCode(t, w) != "elevation_required" || e.fake.callCount() != before {
		t.Errorf("after rejection: %d %s, helper calls %d", w.Code, w.Body, e.fake.callCount()-before)
	}
	if l := auditLines(t, e.logs, "docker_stack_get"); len(l) != 2 || l[0]["outcome"] != "denied" || l[1]["outcome"] != "denied" {
		t.Errorf("denied get audit = %v", l)
	}

	// Socket failure.
	e.srv.edit = helperapi.NewClient(filepath.Join(t.TempDir(), "missing.sock"))
	s := e.loginAs(t, "alex")
	if w := e.do("GET", "/api/docker/stacks", "", nil, s); w.Code != 502 || errCode(t, w) != "helper_unavailable" {
		t.Errorf("socket failure = %d %s", w.Code, w.Body)
	}
	// No helper client at all.
	e.srv.edit = nil
	for _, p := range []string{"/api/docker/stacks", stBase, stJobPath} {
		if w := e.do("GET", p, "", nil, s); w.Code != 503 || errCode(t, w) != "stack_unavailable" {
			t.Errorf("%s without helper = %d %s", p, w.Code, w.Body)
		}
	}
}

func mutate(base func() map[string]any, f func(m map[string]any)) func() map[string]any {
	return func() map[string]any {
		m := base()
		f(m)
		return m
	}
}

func svcAt(m map[string]any, i int) map[string]any {
	return m["services"].([]any)[i].(map[string]any)
}

// TestStackProjectionRejects is the projection part of ST-T-39: every
// manipulated helper answer is a 502 and none of its content passes.
func TestStackProjectionRejects(t *testing.T) {
	e := newStackEnv(t)
	tests := []struct {
		name, key, method, path, body string
		answer                        func() map[string]any
		status                        int
	}{
		{"list unmanaged", "GET /v1/docker/stacks", "GET", "/api/docker/stacks", "", mutate(validStackList, func(m map[string]any) { m["unmanagedProjects"] = []any{"Evil Name"} }), 200},
		{"list stack name", "GET /v1/docker/stacks", "GET", "/api/docker/stacks", "", mutate(validStackList, func(m map[string]any) { m["stacks"].([]any)[0].(map[string]any)["name"] = "../etc" }), 200},
		{"list service state", "GET /v1/docker/stacks", "GET", "/api/docker/stacks", "", mutate(validStackList, func(m map[string]any) { svcAt(m["stacks"].([]any)[0].(map[string]any), 0)["state"] = "zombie" }), 200},
		{"list image", "GET /v1/docker/stacks", "GET", "/api/docker/stacks", "", mutate(validStackList, func(m map[string]any) { svcAt(m["stacks"].([]any)[0].(map[string]any), 0)["image"] = "a b" }), 200},
		{"list too many", "GET /v1/docker/stacks", "GET", "/api/docker/stacks", "", mutate(validStackList, func(m map[string]any) {
			var l []any
			for range maxStackCount + 1 {
				l = append(l, validStackStatus())
			}
			m["stacks"] = l
		}), 200},
		{"status other stack", "GET " + stHelper + "/status", "GET", stBase + "/status", "", mutate(validStackStatus, func(m map[string]any) { m["name"] = "other" }), 200},
		{"get revision", "GET " + stHelper, "GET", stBase, "", mutate(validStackDetails, func(m map[string]any) { m["draft"].(map[string]any)["revision"] = "x" }), 200},
		{"get savedBy", "GET " + stHelper, "GET", stBase, "", mutate(validStackDetails, func(m map[string]any) { m["draft"].(map[string]any)["savedBy"] = "a\nb" }), 200},
		{"get state", "GET " + stHelper, "GET", stBase, "", mutate(validStackDetails, func(m map[string]any) { m["state"] = "weird" }), 200},
		{"get other name", "GET " + stHelper, "GET", stBase, "", mutate(validStackDetails, func(m map[string]any) { m["name"] = "other" }), 200},
		{"preview nonce", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { m["confirmNonce"] = "short" }), 200},
		{"preview revision", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { m["revision"] = strings.Repeat("S", 43) }), 200},
		{"preview confirm name", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { m["confirmName"] = "other" }), 200},
		{"preview old id", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { svcAt(m, 1)["oldId"] = "abc" }), 200},
		{"preview image id", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { svcAt(m, 0)["imageId"] = "sha256:XYZ" }), 200},
		{"preview action", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { svcAt(m, 0)["action"] = "exec" }), 200},
		{"preview warning", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { svcAt(m, 0)["warnings"] = []any{"evil"} }), 200},
		{"preview change path", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) {
			svcAt(m, 1)["changes"] = []any{map[string]any{"path": "env.\x00X", "old": "", "new": "", "sensitive": true}}
		}), 200},
		{"preview call", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { m["calls"] = []any{"POST /x\nINJECT"} }), 200},
		{"preview orphan id", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) {
			m["orphanedServices"] = []any{map[string]any{"service": "old", "containerId": "x", "name": "media-old-1"}}
		}), 200},
		{"preview subnet", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) {
			m["networksCreated"] = []any{map[string]any{"name": "media_default", "subnets": []any{"not-a-net"}}}
		}), 200},
		{"preview impact on create", "POST " + stHelper + "/preview", "POST", stBase + "/preview", stPreviewB, mutate(validStackPreview, func(m map[string]any) { svcAt(m, 0)["impact"] = map[string]any{} }), 200},
		{"discard size", "POST " + stHelper + "/discard/preview", "POST", stBase + "/discard/preview", "", mutate(validDiscardPreview, func(m map[string]any) { m["size"] = 300 << 10 }), 200},
		{"apply job id", "POST " + stHelper + "/apply", "POST", stBase + "/apply", stConfirm, func() map[string]any { return map[string]any{"jobId": "../x"} }, 202},
		{"job step", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["step"] = "evil" }), 200},
		{"job code", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["code"] = "evil" }), 200},
		{"job note", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["notes"] = []any{"evil"} }), 200},
		{"job phase", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["phase"] = "evil" }), 200},
		{"job outcome", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["outcome"] = "evil" }), 200},
		{"job message", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["message"] = "<script>" }), 200},
		{"job kind", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["kind"] = "edit" }), 200},
		{"job id", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["jobId"] = strings.Repeat("z", 22) }), 200},
		{"job service phase", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { svcAt(m, 0)["phase"] = "evil" }), 200},
		{"job last state", "GET /v1/docker/stack-jobs/" + testJob, "GET", stJobPath, "", mutate(validStackJob, func(m map[string]any) { m["lastState"] = "evil" }), 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e.fake.set(tt.key, stackJSON(tt.status, tt.answer()))
			w := e.do(tt.method, tt.path, tt.body, nil, e.s)
			if w.Code != 502 || strings.TrimSpace(w.Body.String()) != `{"error":"docker_error"}` {
				t.Errorf("%s = %d %s, want 502 docker_error", tt.path, w.Code, w.Body)
			}
		})
	}
}

// TestStackJobStepCatalogue: every step of §11.6 passes, others do not.
func TestStackJobStepCatalogue(t *testing.T) {
	e := newStackEnv(t)
	steps := []string{
		// Journal intents of the job and of its services (§11.5).
		"network_create", "volume_create", "service", "commit_backups", "commit_deployed", "commit_metadata", "commit", "rollback",
		"disable_restart", "stop_old", "rename_old", "create_new", "start_new", "start_existing", "verify_new",
		// Extra steps of §11.6.
		"network_check", "network_verify", "check_binds", "unknown",
	}
	for _, step := range append(steps, "") {
		e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(200, mutate(validStackJob, func(m map[string]any) { m["step"] = step })()))
		if w := e.do("GET", stJobPath, "", nil, e.s); w.Code != 200 {
			t.Errorf("step %q = %d %s", step, w.Code, w.Body)
		}
	}
	for _, step := range []string{"Commit", "commit ", "exec", "networks\n"} {
		e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(200, mutate(validStackJob, func(m map[string]any) { m["step"] = step })()))
		if w := e.do("GET", stJobPath, "", nil, e.s); w.Code != 502 {
			t.Errorf("step %q = %d, want 502", step, w.Code)
		}
	}
	// The executor's step literals are all in the catalogue.
	src, err := os.ReadFile("../dockeredit/stack_executor.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`step: "([a-z_]+)"`).FindAllSubmatch(src, -1) {
		if !stackJobSteps[string(m[1])] {
			t.Errorf("executor step %q is not in the catalogue", m[1])
		}
	}
}

// TestStackJobPollingExpires is the polling part of ST-T-39 and D4-3:
// polling never extends the elevation; after 15 minutes the route answers
// a clean 403 elevation_required without asking the helper, so the UI can
// stop polling.
func TestStackJobPollingExpires(t *testing.T) {
	e := newStackEnv(t)
	var expiredAt int
	for i := 1; i <= 16*60; i++ {
		e.clock.add(time.Second)
		before := e.fake.callCount()
		w := e.do("GET", stJobPath, "", nil, e.s)
		expired := time.Duration(i)*time.Second >= 15*time.Minute
		if expired != (w.Code == 403) {
			t.Fatalf("after %ds: status %d", i, w.Code)
		}
		if expired {
			if errCode(t, w) != "elevation_required" || e.fake.callCount() != before {
				t.Fatalf("after %ds: %s, helper called %v", i, w.Body, e.fake.callCount() != before)
			}
			if expiredAt == 0 {
				expiredAt = i
			}
		}
	}
	if expiredAt != 15*60 {
		t.Errorf("expired after %ds", expiredAt)
	}
	// Helper-side expiry (peek failed): 403 elevation_required, the local
	// grant is dropped, the next poll never reaches the helper.
	s := e.loginAs(t, "alex")
	e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(403, map[string]any{"error": "elevation_required"}))
	if w := e.do("GET", stJobPath, "", nil, s); w.Code != 403 || errCode(t, w) != "elevation_required" {
		t.Fatalf("helper expiry = %d %s", w.Code, w.Body)
	}
	before := e.fake.callCount()
	if w := e.do("GET", stJobPath, "", nil, s); w.Code != 403 || e.fake.callCount() != before {
		t.Errorf("poll after helper expiry = %d, helper calls %d", w.Code, e.fake.callCount()-before)
	}
	// A foreign or unknown job is the same 404 not_found.
	s = e.loginAs(t, "alex")
	e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(404, map[string]any{"error": "not_found"}))
	if w := e.do("GET", stJobPath, "", nil, s); w.Code != 404 || errCode(t, w) != "not_found" {
		t.Errorf("unknown job = %d %s", w.Code, w.Body)
	}
}

// TestStackApplyEndAudit: the first status with an outcome is audited
// once as docker_stack_apply_end with step and code, never the message.
func TestStackApplyEndAudit(t *testing.T) {
	e := newStackEnv(t)
	e.do("GET", stJobPath, "", nil, e.s) // running: no apply_end
	e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(200, mutate(validStackJob, func(m map[string]any) {
		m["outcome"], m["phase"], m["step"], m["code"] = "rolled_back", "rolling_back", "start_new", "timeout"
		m["notes"], m["message"] = []any{"network_kept", "volumes_created_kept"}, dockeredit.StackJobMessages()[3]
	})()))
	for range 3 {
		if w := e.do("GET", stJobPath, "", nil, e.s); w.Code != 200 {
			t.Fatalf("status: %d %s", w.Code, w.Body)
		}
	}
	l := auditLines(t, e.logs, "docker_stack_apply_end")
	if len(l) != 1 {
		t.Fatalf("apply_end lines = %v", l)
	}
	got := l[0]
	if got["outcome"] != "rolled_back" || got["job"] != testJob || got["name"] != stName || got["step"] != "app:start_new" ||
		got["note"] != "network_kept,volumes_created_kept" || !slices.Equal(anyStrings(got["codes"]), []string{"timeout"}) {
		t.Errorf("apply_end = %v", got)
	}
	var ends stackEnds
	for i := range stackEndsKept + 1 {
		ends.first(strings.Repeat("x", 21) + string(rune('A'+i%26)) + strings.Repeat("y", i/26))
	}
	if len(ends.seen) != stackEndsKept || len(ends.order) != stackEndsKept {
		t.Errorf("stackEnds keeps %d/%d entries", len(ends.seen), len(ends.order))
	}
}

func anyStrings(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// TestStackFindingCodesCoverHelper keeps stackFindingCodes in step with
// the codes the parser and the plan can emit (§14). It reads the helper
// sources because dockpitd must not import the parser (YAML).
func TestStackFindingCodesCoverHelper(t *testing.T) {
	patterns := map[string][]*regexp.Regexp{
		"../stackspec": {
			regexp.MustCompile(`\badd\("([a-z0-9_]+)"`),
			regexp.MustCompile(`\brecord\("([a-z0-9_]+)"`),
			regexp.MustCompile(`Code: "([a-z0-9_]+)"`),
			regexp.MustCompile(`Mount\{\}, "([a-z0-9_]+)"`),
		},
		"../dockeredit": {
			regexp.MustCompile(`StackFinding\{Code: "([a-z0-9_]+)"`),
			regexp.MustCompile(`\binvalid\("([a-z0-9_]+)"\)`),
		},
	}
	// Codes outside findings: the standalone parser's busy answer.
	ignore := map[string]bool{"rate_limited": true}
	found := 0
	for dir, res := range patterns {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("glob %s: %v", dir, err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, re := range res {
				for _, m := range re.FindAllSubmatch(src, -1) {
					found++
					if code := string(m[1]); !ignore[code] && !stackFindingCodes[code] {
						t.Errorf("%s emits finding code %q outside the whitelist", f, code)
					}
				}
			}
		}
	}
	for _, kind := range []string{"env", "label", "extra_host"} {
		if !stackFindingCodes[kind+"_duplicate"] {
			t.Errorf("%s_duplicate missing", kind)
		}
	}
	if found < 40 {
		t.Errorf("only %d finding codes found in the helper sources; patterns outdated?", found)
	}
}

// FuzzCheckStackFindings: accepted findings are always safe to show.
func FuzzCheckStackFindings(f *testing.F) {
	f.Add("invalid_value", "services.app.image", 1, 2)
	f.Add("evil", "a\x00b", -1, 0)
	f.Add("yaml_syntax", strings.Repeat("é", 200), 0, 0)
	f.Fuzz(func(t *testing.T, code, path string, line, column int) {
		fs := []dockeredit.StackFinding{{Code: code, Path: path, Line: line, Column: column}}
		if checkStackFindings(fs) != nil {
			return
		}
		if !stackFindingCodes[code] || !safeText(path, maxStackFindingPath) || line < 0 || column < 0 {
			t.Errorf("accepted %q %q %d %d", code, path, line, column)
		}
		if _, err := json.Marshal(fs); err != nil {
			t.Error(err)
		}
	})
}

// TestStackBodyNeverLogged: a rejected body (YAML included) never reaches
// the server log.
func TestStackBodyNeverLogged(t *testing.T) {
	e := newStackEnv(t)
	e.fake.set("PUT "+stHelper, stackJSON(422, map[string]any{"error": "yaml_invalid",
		"findings": []any{map[string]any{"code": "yaml_syntax", "path": "", "line": 1, "column": 1}}}))
	w := e.do("PUT", stBase, `{"yaml":"`+stSecret+`: [","baseRevision":""}`, nil, e.s)
	if w.Code != 422 || errCode(t, w) != "yaml_invalid" {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	e.fake.set("PUT "+stHelper, stackRaw(502, "application/json", `{"error":"`+stSecret+`"}`))
	e.do("PUT", stBase, `{"yaml":"`+stSecret+`"}`, nil, e.s)
	if bytes.Contains(e.logs.Bytes(), []byte(stSecret)) {
		t.Error("YAML in the logs")
	}
	if l := auditLines(t, e.logs, "docker_stack_save"); len(l) != 2 || l[0]["outcome"] != "invalid" || l[1]["outcome"] != "unavailable" {
		t.Errorf("save audit = %v", l)
	}
}
