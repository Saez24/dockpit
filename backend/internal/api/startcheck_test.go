package api

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/docker"
)

// TestCheckedStartMapping: dockpitd forwards the helper's checked start
// answers typed (image-pull spec §10.2): unverified as 200, refusals with
// code and findings, anything unexpected generic.
func TestCheckedStartMapping(t *testing.T) {
	var mu sync.Mutex
	answer := func(w http.ResponseWriter) { w.WriteHeader(204) }
	e := newEnv(t, fakeSetup{})
	var logs bytes.Buffer
	e.srv.audit = audit.New(&logs)
	e.srv.docker = docker.New(editTestSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/json" {
			io.WriteString(w, `[{"Id":"`+web1ID+`","Names":["/web-1"],"State":"exited"}]`)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		answer(w)
	}))
	e.h = e.srv.Handler()
	s := e.login(t)
	if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
		t.Fatal(w.Code)
	}
	jsonAnswer := func(status int, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			io.WriteString(w, body)
		}
	}
	tests := []struct {
		name   string
		answer func(http.ResponseWriter)
		status int
		body   string
	}{
		{"success", func(w http.ResponseWriter) { w.WriteHeader(204) }, 204, ""},
		{"unverified", jsonAnswer(200, `{"result":"unverified"}`), 200, `{"result":"unverified"}`},
		{"policy", jsonAnswer(422, `{"error":"policy_violation","violations":[{"code":"bind_symlink","path":"mounts[/media]"},{"code":"Bad Code","path":"x"}]}`),
			422, `{"error":"policy_violation","violations":[{"code":"bind_symlink","path":"mounts[/media]"}]}`},
		{"identity", jsonAnswer(422, `{"error":"policy_violation","violations":[{"code":"bind_identity_mismatch"}]}`),
			422, `{"error":"policy_violation","violations":[{"code":"bind_identity_mismatch","path":""}]}`},
		{"unavailable", jsonAnswer(503, `{"error":"start_check_unavailable"}`), 503, `{"error":"start_check_unavailable","violations":[]}`},
		{"busy", jsonAnswer(409, `{"error":"busy"}`), 409, `{"error":"busy","violations":[]}`},
		{"locked", func(w http.ResponseWriter) { http.Error(w, "edit in progress", 409) }, 409, `{"error":"edit_in_progress"}`},
		{"code with wrong status", jsonAnswer(503, `{"error":"policy_violation"}`), 503, `{"error":"docker_unavailable"}`},
		{"unknown code", jsonAnswer(422, `{"error":"<script>"}`), 502, `{"error":"docker_error"}`},
		{"unexpected 200", jsonAnswer(200, `{"result":"maybe"}`), 502, `{"error":"docker_error"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			answer = tc.answer
			mu.Unlock()
			w := e.do("POST", "/api/docker/containers/web-1/start", "", nil, s)
			if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.body {
				t.Errorf("start: %d %s, want %d %s", w.Code, w.Body, tc.status, tc.body)
			}
		})
	}
	for _, want := range []string{`"audit":"docker_start_unverified"`, `"audit":"docker_checked_start"`, `"outcome":"policy_violation"`,
		`"codes":["bind_symlink"]`, `"action":"start"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("audit lacks %s:\n%s", want, logs.String())
		}
	}
}
