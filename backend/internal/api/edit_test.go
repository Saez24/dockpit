package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
)

const (
	editPath  = "/api/docker/containers/web-1/edit"
	testJob   = "abcdefghijklmnopqrstuv"
	testNonce = "ABCDEFGHIJKLMNOPQRSTUV"
)

func editTestSocket(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "h.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(h)
	ts.Listener = l
	ts.Start()
	t.Cleanup(ts.Close)
	return sock
}

func TestEditRoutes(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	var logs bytes.Buffer
	e.srv.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.srv.audit = audit.New(&logs)
	calls := make(chan string, 16)
	e.srv.edit = helperapi.NewClient(editTestSocket(t, func(w http.ResponseWriter, r *http.Request) {
		calls <- r.Method + " " + r.URL.Path
		if r.Header.Get("Authorization") != "Bearer test-grant" {
			t.Error("helper grant missing")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/docker/containers/" + web1ID + "/edit":
			io.WriteString(w, `{"id":"`+web1ID+`","name":"web-1","spec":{"env":[{"name":"SECRET","value":"SECRET_INSPECT"}]}}`)
		case "/v1/docker/containers/" + web1ID + "/edit/preview":
			raw, err := io.ReadAll(r.Body)
			if err != nil || bytes.Contains(raw, []byte("  ")) {
				t.Errorf("preview was not reserialized: %v", err)
			}
			if _, err := dockeredit.DecodePreview(bytes.NewReader(raw)); err != nil {
				t.Errorf("helper preview request: %v", err)
			}
			io.WriteString(w, `{"result":{"confirmNonce":"`+testNonce+`","confirmName":"web-1","changes":[{"path":"env.SECRET","new":"SECRET_PREVIEW","sensitive":true}]},"audit":{"Name":"web-1","Outcome":"success","ImageIDOld":"old-id","ImageIDNew":"new-id","Paths":["env.SECRET"],"Values":{"user":["1000","1001"]}}}`)
		case "/v1/docker/containers/" + web1ID + "/edit/apply":
			var req dockeredit.ApplyRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ConfirmNonce != testNonce {
				t.Error("unexpected apply request")
			}
			if req.ConfirmName != "web-1" {
				w.WriteHeader(403)
				io.WriteString(w, `{"error":"denied"}`)
				return
			}
			w.WriteHeader(202)
			io.WriteString(w, `{"jobId":"`+testJob+`"}`)
		case "/v1/docker/edit-jobs/" + testJob:
			io.WriteString(w, `{"jobId":"`+testJob+`","containerId":"`+web1ID+`","phase":"prepared"}`)
		default:
			t.Errorf("unexpected helper path %q", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	e.h = e.srv.Handler()
	s := e.login(t)
	status := "/api/docker/edit-jobs/" + testJob
	check := func(method, path, body string, hdr map[string]string, session *session, want int, code string) {
		t.Helper()
		w := e.do(method, path, body, hdr, session)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || (code != "" && errCode(t, w) != code) {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "ImageIDOld") || strings.Contains(w.Body.String(), "old-id") {
			t.Fatal("internal audit metadata in API response")
		}
	}
	check("GET", editPath, "", nil, nil, 401, "unauthorized")
	check("GET", editPath, "", nil, s, 403, "elevation_required")
	check("GET", status, "", nil, s, 403, "elevation_required")
	check("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s, 200, "")
	preview := `{  "spec":{"env":[{"name":"SECRET","value":"SECRET_REQUEST"}]}}`
	apply := `{"confirmNonce":"` + testNonce + `","confirmName":"web-1"}`
	check("POST", editPath+"/preview", preview, map[string]string{"X-CSRF-Token": ""}, s, 403, "forbidden")
	check("POST", editPath+"/apply", apply, map[string]string{"Origin": "https://other.example"}, s, 403, "forbidden")
	for _, body := range []string{`{"spec":{"extra":true}}`, `{"spec":{}}{}`, `null`, `[]`, preview + strings.Repeat(" ", dockeredit.MaxPreviewBody)} {
		check("POST", editPath+"/preview", body, nil, s, 400, "invalid_input")
	}
	check("POST", editPath+"/apply", apply+strings.Repeat(" ", dockeredit.MaxApplyBody), nil, s, 400, "invalid_input")
	check("POST", editPath+"/apply", strings.TrimSuffix(apply, "}")+`,"extra":true}`, nil, s, 400, "invalid_input")
	check("GET", "/api/docker/containers/a%2Fb/edit", "", nil, s, 400, "bad_request")
	check("GET", "/api/docker/edit-jobs/short", "", nil, s, 400, "bad_request")
	if len(calls) != 0 {
		t.Fatal("rejected requests reached the edit helper")
	}
	check("POST", editPath+"/apply", strings.ReplaceAll(apply, "web-1", "Web-1"), nil, s, 403, "denied")
	check("GET", editPath, "", nil, s, 200, "")
	check("POST", editPath+"/preview", preview+strings.Repeat(" ", dockeredit.MaxPreviewBody-len(preview)), nil, s, 200, "")
	html := strings.Repeat("<>&", 10_000)
	check("POST", editPath+"/preview", `{"spec":{"env":[{"name":"A","value":"`+html+`"},{"name":"B","value":"`+html+`"}]}}`, nil, s, 200, "")
	check("POST", editPath+"/apply", apply, nil, s, 202, "")
	check("GET", status, "", nil, s, 200, "")
	if len(calls) != 6 {
		t.Fatalf("helper calls = %d, want 6", len(calls))
	}
	for _, secret := range []string{testNonce, "SECRET_REQUEST", "SECRET_PREVIEW", "SECRET_INSPECT", "test-grant"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("secret in logs")
		}
	}
	for _, auditField := range []string{"docker_edit_apply_start", "docker_edit_preview", "request_id", "old-id", "new-id", "env.SECRET"} {
		if !strings.Contains(logs.String(), auditField) {
			t.Errorf("missing audit field %q", auditField)
		}
	}
}

func TestEditHelperErrors(t *testing.T) {
	tests := []struct {
		name, method, path, request, body, code string
		status, want                            int
		plain                                   bool
	}{
		{"conflict", "POST", editPath + "/apply", `{"confirmNonce":"` + testNonce + `","confirmName":"web-1"}`, `{"error":"conflict"}`, "conflict", 409, 409, false},
		{"busy", "POST", editPath + "/apply", `{"confirmNonce":"` + testNonce + `","confirmName":"web-1"}`, `{"error":"busy"}`, "busy", 409, 409, false},
		{"disabled", "GET", editPath, "", "404 page not found", "edit_unsupported", 404, 503, true},
		{"missing job", "GET", "/api/docker/edit-jobs/" + testJob, "", `{"error":"not_found"}`, "not_found", 404, 404, false},
		{"stale grant", "GET", editPath, "", "elevation required", "elevation_required", 403, 403, true},
		{"compose", "POST", editPath + "/preview", `{"spec":{}}`, `{"error":"policy_violation","violations":[{"code":"compose_managed","project":"private"}]}`, "compose_managed", 422, 422, false},
		{"internal", "GET", editPath, "", `{"error":"RAW_HELPER_ERROR"}`, "docker_error", 500, 502, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, fakeSetup{})
			e.srv.edit = helperapi.NewClient(editTestSocket(t, func(w http.ResponseWriter, r *http.Request) {
				if !tc.plain {
					w.Header().Set("Content-Type", "application/json")
				} else {
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			e.h = e.srv.Handler()
			s := e.login(t)
			if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
				t.Fatalf("elevation: %d", w.Code)
			}
			w := e.do(tc.method, tc.path, tc.request, nil, s)
			if w.Code != tc.want || errCode(t, w) != tc.code || strings.Contains(w.Body.String(), "RAW_HELPER_ERROR") || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("response: %d %s", w.Code, w.Body)
			}
			if tc.name == "missing job" && !strings.Contains(w.Body.String(), "Vorgang wurde vom Helper abgeschlossen; Ergebnis im Audit-Log") {
				t.Fatal("job fallback message missing")
			}
		})
	}
}

func TestLifecycleEditLock(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	e.srv.docker = docker.New(editTestSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/json" {
			io.WriteString(w, `[{"Id":"`+web1ID+`","Names":["/web-1"]}]`)
			return
		}
		http.Error(w, "edit in progress", http.StatusConflict)
	}))
	e.h = e.srv.Handler()
	s := e.login(t)
	if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
		t.Fatalf("elevation: %d", w.Code)
	}
	for _, action := range []string{"start", "stop", "restart"} {
		w := e.do("POST", "/api/docker/containers/web-1/"+action, "", nil, s)
		if w.Code != 409 || errCode(t, w) != "edit_in_progress" {
			t.Errorf("%s: %d %s", action, w.Code, w.Body)
		}
	}
}
