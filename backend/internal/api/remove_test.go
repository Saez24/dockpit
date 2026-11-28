package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
)

// Tests of the remove routes of dockpitd (container-remove spec §10, RT-n).

const rmNonce = "ABCDEFGHIJKLMNOPQRSTUV"

// validRemovePreview is a helper preview for web1ID that passes RM-10.
func validRemovePreview() map[string]any {
	return map[string]any{
		"confirmNonce": rmNonce, "expiresAt": "2026-11-28T10:02:00Z", "confirmName": "web-1",
		"id": web1ID, "name": "web-1", "image": "nginx:1.27", "imageId": "sha256:" + strings.Repeat("b", 64),
		"state": "exited", "exitCode": 0, "createdAt": "2026-10-01T08:00:00Z", "finishedAt": "2026-11-28T09:58:12Z",
		"dockpitManaged": false, "backup": nil,
		"impact": map[string]any{
			"writableLayerBytes": 1843200,
			"bindMounts":         []any{map[string]any{"source": "/srv/www", "target": "/usr/share/nginx/html", "readOnly": true}},
			"namedVolumes":       []any{map[string]any{"name": "web-data", "target": "/data"}},
			"anonymousVolumes":   []any{map[string]any{"name": strings.Repeat("7", 64), "target": "/cache"}},
			"networks":           []any{map[string]any{"name": "app", "id": strings.Repeat("c", 64)}},
			"dependents":         []any{},
		},
		"warnings":  []any{"writable_layer_lost", "anonymous_volumes_orphaned"},
		"calls":     []any{"DELETE /v1.44/containers/" + web1ID + "?force=false&v=false"},
		"secretEnv": "SECRET_FIELD",
	}
}

type removeHelper struct {
	mu      sync.Mutex
	calls   []string
	bodies  []string
	preview func(w http.ResponseWriter)
	remove  func(w http.ResponseWriter)
}

func (h *removeHelper) serve(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.calls = append(h.calls, r.Method+" "+r.URL.Path)
		h.bodies = append(h.bodies, string(body))
		preview, remove := h.preview, h.remove
		h.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-grant" {
			t.Error("helper grant missing")
		}
		switch r.URL.Path {
		case "/v1/docker/containers/" + web1ID + "/remove/preview":
			preview(w)
		case "/v1/docker/containers/" + web1ID + "/remove":
			remove(w)
		default:
			t.Errorf("unexpected helper path %q", r.URL.Path)
			w.WriteHeader(500)
		}
	}
}

func jsonAnswer(status int, v any) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
}

type removeEnv struct {
	*env
	helper *removeHelper
	logs   *bytes.Buffer
	s      *session
}

func newRemoveAPI(t *testing.T) *removeEnv {
	t.Helper()
	e := newEnv(t, fakeSetup{})
	var logs bytes.Buffer
	e.srv.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.srv.audit = audit.New(&logs)
	h := &removeHelper{preview: jsonAnswer(200, validRemovePreview()), remove: func(w http.ResponseWriter) {
		ev, _ := json.Marshal(dockeredit.AuditEvent{Operation: "remove", Kind: "remove", Outcome: "removed", Name: "web-1",
			Mounts: []dockeredit.AuditMount{{Kind: "bind", Source: "/srv/www", Target: "/usr/share/nginx/html"}}, Note: "backup_list_stale"})
		w.Header().Set("X-Dockpit-Edit-Audit-Event", base64.RawURLEncoding.EncodeToString(ev))
		w.WriteHeader(204)
	}}
	e.srv.edit = helperapi.NewClient(editTestSocket(t, h.serve(t)))
	e.h = e.srv.Handler()
	s := e.login(t)
	if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
		t.Fatalf("elevate: %d", w.Code)
	}
	return &removeEnv{env: e, helper: h, logs: &logs, s: s}
}

func (e *removeEnv) helperCalls() []string {
	e.helper.mu.Lock()
	defer e.helper.mu.Unlock()
	return append([]string(nil), e.helper.calls...)
}

func auditLines(t *testing.T, logs *bytes.Buffer, event string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(logs.String(), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == event {
			out = append(out, m)
		}
	}
	return out
}

const (
	rmPreview = "/api/docker/containers/web-1/remove/preview"
	rmRemove  = "/api/docker/containers/web-1/remove"
	rmConfirm = `{"confirmNonce":"` + rmNonce + `","confirmName":"web-1"}`
)

func TestRemoveRoutesFlow(t *testing.T) {
	e := newRemoveAPI(t)
	w := e.do("POST", rmPreview, "", nil, e.s)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "SECRET_FIELD") || strings.Contains(w.Body.String(), "secretEnv") {
		t.Error("unknown helper field passed the projection")
	}
	var got dockeredit.RemovePreviewResult
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ID != web1ID || got.ConfirmNonce != rmNonce || len(got.Impact.BindMounts) != 1 {
		t.Fatalf("preview body = %s (%v)", w.Body, err)
	}
	w = e.do("POST", rmRemove, rmConfirm, nil, e.s)
	if w.Code != 204 || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("remove: %d %q", w.Code, w.Body)
	}
	// RC-3: the helper's audit metadata never reaches the browser.
	for _, h := range []string{"X-Dockpit-Edit-Audit-Event", "X-Dockpit-Edit-Audit"} {
		if _, ok := w.Header()[h]; ok {
			t.Errorf("204 carries %s", h)
		}
	}
	calls := e.helperCalls()
	if len(calls) != 2 || calls[0] != "POST /v1/docker/containers/"+web1ID+"/remove/preview" || calls[1] != "POST /v1/docker/containers/"+web1ID+"/remove" {
		t.Errorf("helper calls = %q", calls)
	}
	e.helper.mu.Lock()
	if e.helper.bodies[0] != "" || e.helper.bodies[1] != rmConfirm {
		t.Errorf("helper bodies = %q", e.helper.bodies)
	}
	e.helper.mu.Unlock()
	// RT-27: web events docker_remove_preview and docker_remove only.
	if l := auditLines(t, e.logs, "docker_remove_preview"); len(l) != 1 || l[0]["outcome"] != "success" || l[0]["kind"] != "remove" {
		t.Errorf("preview audit = %v", l)
	}
	l := auditLines(t, e.logs, "docker_remove")
	if len(l) != 1 || l[0]["outcome"] != "removed" || l[0]["container"] != web1ID || l[0]["note"] != "backup_list_stale" || l[0]["mounts"] == nil {
		t.Errorf("remove audit = %v", l)
	}
	if len(auditLines(t, e.logs, "docker_remove_start")) != 0 {
		t.Error("dockpitd wrote docker_remove_start")
	}
	// The nonce and bodies never reach the logs.
	if strings.Contains(e.logs.String(), rmNonce) || strings.Contains(e.logs.String(), "SECRET_FIELD") {
		t.Error("nonce or helper body in the logs")
	}
}

// RT-16 (RM-16), RT-19, RT-21 on the web side.
func TestRemoveRoutesRejections(t *testing.T) {
	e := newRemoveAPI(t)
	tests := []struct {
		path, body string
		hdr        map[string]string
		status     int
		code       string
	}{
		{rmPreview, "{}", nil, 400, "bad_request"},
		{rmPreview, " ", map[string]string{"Content-Type": "text/plain"}, 400, "bad_request"},
		{rmRemove, strings.TrimSuffix(rmConfirm, "}") + `,"force":true}`, nil, 400, "invalid_input"},
		{rmRemove, strings.TrimSuffix(rmConfirm, "}") + `,"v":false}`, nil, 400, "invalid_input"},
		{rmRemove, strings.TrimSuffix(rmConfirm, "}") + `,"volumes":true}`, nil, 400, "invalid_input"},
		{rmRemove, rmConfirm + strings.Repeat(" ", dockeredit.MaxApplyBody), nil, 400, "invalid_input"},
		{rmRemove, rmConfirm, map[string]string{"Content-Type": "text/plain"}, 415, "unsupported_media_type"},
		{"/api/docker/containers/a%2Fb/remove/preview", "", nil, 400, "bad_request"},
		{"/api/docker/containers/missing/remove/preview", "", nil, 404, "not_found"},
		{rmPreview, "", map[string]string{"X-CSRF-Token": "wrong"}, 403, "forbidden"},
		{rmRemove, rmConfirm, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403, "forbidden"},
	}
	for _, tt := range tests {
		w := e.do("POST", tt.path, tt.body, tt.hdr, e.s)
		if w.Code != tt.status || errCode(t, w) != tt.code {
			t.Errorf("%s %q: %d %s", tt.path, tt.body, w.Code, w.Body)
		}
	}
	if calls := e.helperCalls(); len(calls) != 0 {
		t.Errorf("rejected requests reached the helper: %q", calls)
	}
	// Name and ID prefix resolve to the full ID.
	for _, ref := range []string{"web-1", web1ID[:12], web1ID} {
		if w := e.do("POST", "/api/docker/containers/"+ref+"/remove/preview", "", nil, e.s); w.Code != 200 {
			t.Errorf("%s: %d %s", ref, w.Code, w.Body)
		}
	}
	// Without elevation.
	s2 := e.login(t)
	if w := e.do("POST", rmPreview, "", nil, s2); w.Code != 403 || errCode(t, w) != "elevation_required" {
		t.Errorf("without elevation: %d %s", w.Code, w.Body)
	}
}

// RT-17 on the web side and the mux 404 of an old helper.
func TestRemoveRoutesUnavailable(t *testing.T) {
	e := newRemoveAPI(t)
	e.helper.preview = func(w http.ResponseWriter) { http.NotFound(w, nil) }
	if w := e.do("POST", rmPreview, "", nil, e.s); w.Code != 503 || errCode(t, w) != "remove_unavailable" {
		t.Errorf("old helper: %d %s", w.Code, w.Body)
	}
	e.srv.edit = nil
	for _, c := range []struct{ path, body string }{{rmPreview, ""}, {rmRemove, rmConfirm}} {
		w := e.do("POST", c.path, c.body, nil, e.s)
		if w.Code != 503 || errCode(t, w) != "remove_unavailable" {
			t.Errorf("%s: %d %s", c.path, w.Code, w.Body)
		}
	}
	if l := auditLines(t, e.logs, "docker_remove"); len(l) != 1 || l[0]["outcome"] != "unavailable" {
		t.Errorf("audit = %v", l)
	}
}

// RT-24: projection (RM-10).
func TestRemovePreviewProjection(t *testing.T) {
	long := "/" + strings.Repeat("x", 5000)
	tests := []struct {
		name string
		edit func(m map[string]any)
	}{
		{"other id", func(m map[string]any) { m["id"] = strings.Repeat("2", 64) }},
		{"calls with v=true", func(m map[string]any) {
			m["calls"] = []any{"DELETE /v1.44/containers/" + web1ID + "?force=false&v=true"}
		}},
		{"two calls", func(m map[string]any) {
			c := "DELETE /v1.44/containers/" + web1ID + "?force=false&v=false"
			m["calls"] = []any{c, c}
		}},
		{"no calls", func(m map[string]any) { m["calls"] = []any{} }},
		{"unknown warning", func(m map[string]any) { m["warnings"] = []any{"all_good"} }},
		{"name with slash", func(m map[string]any) { m["name"], m["confirmName"] = "/web-1", "/web-1" }},
		{"confirmName differs", func(m map[string]any) { m["confirmName"] = "web-2" }},
		{"path with NUL", func(m map[string]any) {
			m["impact"].(map[string]any)["bindMounts"] = []any{map[string]any{"source": "/srv/\x00x", "target": "/t"}}
		}},
		{"5000-byte path", func(m map[string]any) {
			m["impact"].(map[string]any)["bindMounts"] = []any{map[string]any{"source": long, "target": "/t"}}
		}},
		{"bad image id", func(m map[string]any) { m["imageId"] = "sha256:XYZ" }},
		{"bad network id", func(m map[string]any) {
			m["impact"].(map[string]any)["networks"] = []any{map[string]any{"name": "app", "id": "short"}}
		}},
		{"bad dependent", func(m map[string]any) { m["impact"].(map[string]any)["dependents"] = []any{"a b"} }},
		{"running state", func(m map[string]any) { m["state"] = "running" }},
		{"negative size", func(m map[string]any) { m["impact"].(map[string]any)["writableLayerBytes"] = -1 }},
		{"anon volume not hex", func(m map[string]any) {
			m["impact"].(map[string]any)["anonymousVolumes"] = []any{map[string]any{"name": "named", "target": "/c"}}
		}},
		{"bad nonce", func(m map[string]any) { m["confirmNonce"] = "short" }},
		{"image with control char", func(m map[string]any) { m["image"] = "nginx\u001b[31m" }},
		{"too many dependents", func(m map[string]any) {
			var d []any
			for range dockeredit.MaxRemoveDependents + 1 {
				d = append(d, "x")
			}
			m["impact"].(map[string]any)["dependents"] = d
		}},
		{"too many networks", func(m map[string]any) {
			var n []any
			for range maxRemoveList + 1 {
				n = append(n, map[string]any{"name": "app", "id": strings.Repeat("c", 64)})
			}
			m["impact"].(map[string]any)["networks"] = n
		}},
		{"truncated flag on a short list", func(m map[string]any) { m["impact"].(map[string]any)["bindMountsTruncated"] = true }},
		{"dependents truncated below 32", func(m map[string]any) { m["impact"].(map[string]any)["dependentsTruncated"] = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newRemoveAPI(t)
			m := validRemovePreview()
			tt.edit(m)
			e.helper.preview = jsonAnswer(200, m)
			w := e.do("POST", rmPreview, "", nil, e.s)
			if w.Code != 502 || errCode(t, w) != "docker_error" || w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%d %s", w.Code, w.Body)
			}
		})
	}
}

// RT-24: whitelist (RM-6) and RM-4 on the web side.
func TestRemoveErrorWhitelist(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       any
		wantStatus int
		wantCode   string
		check      func(t *testing.T, raw string)
	}{
		{"not stopped with state", 409, map[string]any{"error": "container_not_stopped", "state": "paused"}, 409, "container_not_stopped",
			func(t *testing.T, raw string) {
				if !strings.Contains(raw, `"state":"paused"`) || !strings.Contains(raw, "fort") {
					t.Errorf("body %s", raw)
				}
			}},
		{"state=exited dropped", 409, map[string]any{"error": "container_not_stopped", "state": "exited"}, 409, "container_not_stopped",
			func(t *testing.T, raw string) {
				if strings.Contains(raw, "state") {
					t.Errorf("state passed: %s", raw)
				}
			}},
		{"violations on 409 dropped", 409, map[string]any{"error": "conflict", "violations": []any{map[string]any{"code": "compose_managed"}}}, 409, "conflict",
			func(t *testing.T, raw string) {
				if strings.Contains(raw, "violations") {
					t.Errorf("violations passed: %s", raw)
				}
			}},
		{"refused with project", 422, map[string]any{"error": "remove_refused", "violations": []any{map[string]any{"code": "compose_managed", "project": "media"}}}, 422, "remove_refused",
			func(t *testing.T, raw string) {
				if !strings.Contains(raw, `"project":"media"`) {
					t.Errorf("project missing: %s", raw)
				}
			}},
		{"refused project uppercase", 422, map[string]any{"error": "remove_refused", "violations": []any{map[string]any{"code": "compose_managed", "project": "Media"}}}, 422, "remove_refused",
			func(t *testing.T, raw string) {
				if strings.Contains(raw, "project") || strings.Contains(raw, "Media") {
					t.Errorf("project passed: %s", raw)
				}
			}},
		{"refused unknown finding", 422, map[string]any{"error": "remove_refused", "violations": []any{map[string]any{"code": "x<script>"}}}, 422, "remove_refused",
			func(t *testing.T, raw string) {
				if strings.Contains(raw, "script") {
					t.Errorf("unknown finding passed: %s", raw)
				}
			}},
		{"unknown code", 409, map[string]any{"error": "something_new"}, 502, "docker_error", nil},
		{"known code wrong status", 500, map[string]any{"error": "busy"}, 502, "docker_error", nil},
		{"internal", 500, map[string]any{"error": "internal"}, 502, "docker_error", nil},
		{"busy with retry", 409, map[string]any{"error": "busy"}, 409, "busy", nil},
		{"timeout", 504, map[string]any{"error": "remove_timeout"}, 504, "remove_timeout", nil},
		{"docker unavailable", 503, map[string]any{"error": "docker_unavailable"}, 503, "docker_unavailable", nil},
		{"denied", 403, map[string]any{"error": "denied"}, 403, "denied", nil},
		{"gone", 404, map[string]any{"error": "not_found"}, 404, "not_found", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newRemoveAPI(t)
			e.helper.remove = jsonAnswer(tt.status, tt.body)
			w := e.do("POST", rmRemove, rmConfirm, nil, e.s)
			if w.Code != tt.wantStatus || errCode(t, w) != tt.wantCode || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tt.wantCode == "busy" && w.Header().Get("Retry-After") != "2" {
				t.Error("Retry-After missing")
			}
			if tt.check != nil {
				tt.check(t, w.Body.String())
			}
		})
	}
	t.Run("helper elevation_required", func(t *testing.T) {
		e := newRemoveAPI(t)
		e.helper.remove = func(w http.ResponseWriter) { http.Error(w, "elevation required", 403) }
		if w := e.do("POST", rmRemove, rmConfirm, nil, e.s); w.Code != 403 || errCode(t, w) != "elevation_required" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if w := e.do("POST", rmPreview, "", nil, e.s); w.Code != 403 || errCode(t, w) != "elevation_required" {
			t.Errorf("elevation not rejected locally: %d", w.Code)
		}
	})
	t.Run("204 with a body", func(t *testing.T) {
		e := newRemoveAPI(t)
		e.helper.remove = func(w http.ResponseWriter) {
			w.WriteHeader(200)
			io.WriteString(w, "{}")
		}
		if w := e.do("POST", rmRemove, rmConfirm, nil, e.s); w.Code != 502 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

// RT-25: deadlines of dockpitd.
func TestRemoveDeadlines(t *testing.T) {
	if resolveTimeout != 5*time.Second || removeDeadline != 58*time.Second {
		t.Errorf("resolve %v, deadline %v", resolveTimeout, removeDeadline)
	}
	if d := resolveTimeout + dockeredit.RemoveBudget + 2*time.Second; d > removeDeadline || removeDeadline >= 60*time.Second {
		t.Errorf("5 s + RemoveBudget + 2 s = %v, deadline %v", d, removeDeadline)
	}
	if helperapi.RemoveClientTimeout >= removeDeadline || dockeredit.RemoveBudget >= helperapi.RemoveClientTimeout {
		t.Errorf("client %v", helperapi.RemoveClientTimeout)
	}
}

// The remove routes sit next to start/stop/restart, edit and create
// without a pattern conflict (a conflict panics) and each reaches its
// own handler.
func TestRemoveMuxRegistration(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	mux := http.NewServeMux()
	e.srv.registerEditRoutes(mux)
	e.srv.registerPullRoutes(mux)
	for _, a := range []string{"start", "stop", "restart"} {
		mux.Handle("POST /api/docker/containers/{id}/"+a, http.NotFoundHandler())
	}
	for path, want := range map[string]string{
		"/api/docker/containers/web-1/remove":         "POST /api/docker/containers/{id}/remove",
		"/api/docker/containers/web-1/remove/preview": "POST /api/docker/containers/{id}/remove/preview",
		"/api/docker/containers/web-1/start":          "POST /api/docker/containers/{id}/start",
		"/api/docker/containers/web-1/edit/preview":   "POST /api/docker/containers/{id}/edit/preview",
		"/api/docker/containers/create/preview":       "POST /api/docker/containers/create/preview",
		"/api/docker/containers/create/apply":         "POST /api/docker/containers/create/apply",
		"/api/docker/containers/remove/remove":        "POST /api/docker/containers/{id}/remove",
	} {
		_, got := mux.Handler(httptest.NewRequest("POST", path, nil))
		if got != want {
			t.Errorf("%s -> %q, want %q", path, got, want)
		}
	}
}

func FuzzCheckRemovePreview(f *testing.F) {
	good, _ := json.Marshal(validRemovePreview())
	f.Add(good)
	f.Add([]byte(`{"id":"` + web1ID + `"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var p dockeredit.RemovePreviewResult
		if json.Unmarshal(data, &p) != nil {
			return
		}
		if checkRemovePreview(&p, web1ID) != nil {
			return
		}
		if p.ID != web1ID || len(p.Calls) != 1 || !strings.HasSuffix(p.Calls[0], "?force=false&v=false") || p.ConfirmName != p.Name {
			t.Fatalf("accepted %+v", p)
		}
		for _, b := range p.Impact.BindMounts {
			if !safeText(b.Source, maxRemovePath) || strings.ContainsRune(b.Source, 0) {
				t.Fatalf("path %q", b.Source)
			}
		}
	})
}

func FuzzRemovePathRef(f *testing.F) {
	for _, s := range []string{"web-1", web1ID, web1ID[:12], "a/b", "..", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, ref string) {
		if !containerIDRe.MatchString(ref) {
			return
		}
		if strings.ContainsAny(ref, "/?#%\\ \x00") || ref == "." || ref == ".." || len(ref) > 128 {
			t.Fatalf("reference %q accepted", ref)
		}
	})
}

// RC-6: a list cut to its limit passes with its flag.
func TestRemovePreviewTruncatedPasses(t *testing.T) {
	e := newRemoveAPI(t)
	m := validRemovePreview()
	var binds []any
	for i := range maxRemoveList {
		binds = append(binds, map[string]any{"source": fmt.Sprintf("/srv/%d", i), "target": fmt.Sprintf("/t/%d", i)})
	}
	imp := m["impact"].(map[string]any)
	imp["bindMounts"], imp["bindMountsTruncated"] = binds, true
	e.helper.preview = jsonAnswer(200, m)
	w := e.do("POST", rmPreview, "", nil, e.s)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"bindMountsTruncated":true`) || strings.Contains(w.Body.String(), "networksTruncated") {
		t.Fatalf("%d %.300s", w.Code, w.Body)
	}
}

// RC-4: the request deadline ends while the helper still works.
func TestRemoveDeadlineExceeded(t *testing.T) {
	e := newRemoveAPI(t)
	e.srv.removeWait = 200 * time.Millisecond
	e.helper.remove = func(w http.ResponseWriter) { time.Sleep(time.Second) }
	w := e.do("POST", rmRemove, rmConfirm, nil, e.s)
	if w.Code != 504 || errCode(t, w) != "remove_timeout" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	l := auditLines(t, e.logs, "docker_remove")
	if len(l) != 1 || l[0]["outcome"] != "timeout" || l[0]["note"] != "outcome_unknown" {
		t.Errorf("audit = %v", l)
	}
}

// RC-2 end to end: a maximal bounded event from the helper header reaches
// the dockpitd audit as one bounded line.
func TestRemoveMaximalAuditEvent(t *testing.T) {
	e := newRemoveAPI(t)
	heavy := func(tag string, n int) string { return tag + strings.Repeat("\x01<", n)[:n-len(tag)] }
	ev := dockeredit.AuditEvent{Operation: "remove", Kind: "remove", Outcome: "removed", Name: strings.Repeat("\x1f", 4096), Note: "verified_after_timeout"}
	for i := range dockeredit.MaxAuditPaths + 10 {
		ev.Mounts = append(ev.Mounts, dockeredit.AuditMount{Kind: "bind", Source: heavy(fmt.Sprintf("/s%d", i), 1024), Target: heavy(fmt.Sprintf("/t%d", i), 1024)})
	}
	ev.Bound()
	raw, _ := json.Marshal(ev)
	header := base64.RawURLEncoding.EncodeToString(raw)
	if len(header) <= 16<<10 || !ev.Truncated {
		t.Fatalf("event not maximal: %d bytes, truncated %v", len(header), ev.Truncated)
	}
	e.helper.remove = func(w http.ResponseWriter) {
		w.Header().Set("X-Dockpit-Edit-Audit-Event", header)
		w.WriteHeader(204)
	}
	if w := e.do("POST", rmRemove, rmConfirm, nil, e.s); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var line string
	for _, l := range strings.Split(e.logs.String(), "\n") {
		if strings.Contains(l, `"audit":"docker_remove"`) {
			line = l
		}
	}
	l := auditLines(t, e.logs, "docker_remove")
	if len(l) != 1 || l[0]["truncated"] != true || l[0]["note"] != "verified_after_timeout" || l[0]["mounts"] == nil {
		t.Fatalf("audit = %.300v", l)
	}
	if len(line) > dockeredit.MaxAuditEventBytes {
		t.Errorf("audit line %d bytes", len(line))
	}
}
