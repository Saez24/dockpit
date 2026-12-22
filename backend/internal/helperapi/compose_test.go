package helperapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
)

const composeRoute = "/v1/docker/compose"

var composeRoutes = []struct{ method, path, body, op string }{
	{"GET", "/web", "", "get"},
	{"POST", "/web", `{"dir":"/home/alex/web","file":"compose.yaml"}`, "register"},
	{"PUT", "/web", `{"yaml":"x","baseRevision":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`, "save"},
	{"PUT", "/web/vars", `{"set":{"A":"1"},"delete":[],"baseVarsRevision":""}`, "vars_save"},
	{"POST", "/web/vars/reveal", `{"key":"A"}`, "vars_reveal"},
	{"POST", "/web/vars/import", `{"overwrite":false}`, "vars_import"},
	{"POST", "/web/check", `{"source":"file","revision":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`, "check"},
	{"POST", "/web/deploy", `{"confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn","acknowledged":[]}`, "deploy"},
	{"POST", "/web/networks", `{"network":"lan","driver":"bridge","confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn"}`, "network_create"},
	{"POST", "/web/volumes", `{"volume":"data","confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn"}`, "volume_create"},
	{"POST", "/web/stop", "{}", "stop"},
	{"POST", "/web/start", "{}", "start"},
	{"POST", "/web/remove/preview", `{"deleteVolumes":false}`, "remove_preview"},
	{"POST", "/web/remove", `{"confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn","confirmName":"web"}`, "remove"},
	{"DELETE", "/web", `{"confirmName":"web"}`, "unregister"},
}

func newComposeServer(t *testing.T, available *bool) (*Server, *[]compose.AuditEvent) {
	t.Helper()
	events := &[]compose.AuditEvent{}
	admin := func(name string) bool { return name == "alex" }
	service := compose.New(compose.Config{
		StateDir: t.TempDir(), IsAdmin: admin,
		Lookup: func(string) (uint32, string, error) { return 1000, "/home/alex", nil },
		Probe: func(context.Context) compose.Availability {
			a := compose.Availability{OK: *available, MinVersion: compose.MinVersion}
			if !a.OK {
				a.Reason = compose.ReasonMissing
			}
			return a
		},
	})
	return &Server{ClientUID: 1000, ElevateAuthorize: admin, Compose: service,
		ComposeAudit:     func(e compose.AuditEvent) { *events = append(*events, e) },
		ComposeAuditSync: func(compose.AuditEvent) error { return nil }}, events
}

// The order of the gates of the compose routes: elevation, availability, body,
// with one audit event per request (SC-T-9, SC-T-18).
func TestComposeRoutes(t *testing.T) {
	available := true
	s, events := newComposeServer(t, &available)
	h := s.Handler()
	token, ok := s.elevations.issue("alex", time.Now())
	if !ok {
		t.Fatal("no grant")
	}
	check := func(method, path, tok, body string, status int, code, op, outcome string) {
		t.Helper()
		*events = nil
		w := stackRouteRequest(t, h, 1000, method, composeRoute+path, tok, body)
		if w.Code != status || !strings.Contains(w.Body.String(), `"error":"`+code+`"`) || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s = %d %s, want %d %s", method, path, w.Code, w.Body, status, code)
		}
		if len(*events) != 1 || (*events)[0].Operation != op || (*events)[0].Outcome != outcome {
			t.Errorf("%s %s: audit = %+v, want one %s %s", method, path, *events, op, outcome)
		}
	}
	for _, r := range composeRoutes {
		check(r.method, r.path, "", r.body, 403, "elevation_required", "denied", "denied")
	}
	available = false
	for _, r := range composeRoutes {
		check(r.method, r.path, token, r.body, 503, "compose_unavailable", r.op, "unavailable")
		check(r.method, r.path, token, "{", 503, "compose_unavailable", r.op, "unavailable")
	}
	w := stackRouteRequest(t, h, 1000, "GET", composeRoute, "", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reason":"compose_missing"`) {
		t.Errorf("list = %d %s", w.Code, w.Body)
	}
	if w := stackRouteRequest(t, h, 1001, "GET", composeRoute, "", ""); w.Code != http.StatusForbidden {
		t.Errorf("list from another UID = %d", w.Code)
	}
	available = true
	for _, r := range composeRoutes {
		switch r.op {
		case "register":
		case "deploy", "network_create", "volume_create", "remove":
			// The nonce is checked before anything is read.
			check(r.method, r.path, token, r.body, 403, "denied", r.op, "denied")
		default:
			check(r.method, r.path, token, r.body, 404, "stack_not_found", r.op, "invalid")
		}
	}
	check("GET", "/Web", token, "", 404, "stack_not_found", "get", "invalid")
	check("POST", "/web", token, `{"dir":"/home/alex/web","file":"compose.yaml","x":1}`, 400, "bad_request", "register", "invalid")
	check("PUT", "/web", token, `{"baseRevision":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`, 400, "bad_request", "save", "invalid")
	check("POST", "/web/vars/reveal", token, `{"key":"`+strings.Repeat("A", 2000)+`"}`, 400, "bad_request", "vars_reveal", "invalid")
	check("POST", "/web/check", token, `{"source":"deployed","revision":"x"}`, 400, "bad_request", "check", "invalid")
	check("POST", "/web", token, `{"dir":"/etc","file":"compose.yaml"}`, 422, "compose_dir_invalid", "register", "invalid")
}

// The job routes: elevation, form, the own job only; no availability gate and
// polling is not audited.
func TestComposeJobRoutes(t *testing.T) {
	available := false
	s, events := newComposeServer(t, &available)
	h := s.Handler()
	token, ok := s.elevations.issue("alex", time.Now())
	if !ok {
		t.Fatal("no grant")
	}
	job := composeRoute + "-jobs/" + strings.Repeat("j", 22)
	for _, c := range []struct {
		method, path, token, body string
		status                    int
		code, audit               string
	}{
		{"GET", job, "", "", 403, "elevation_required", "denied denied"},
		{"POST", job + "/cancel", "", "{}", 403, "elevation_required", "denied denied"},
		{"GET", job, token, "", 404, "not_found", ""},
		{"GET", job + "?from=-1", token, "", 400, "bad_request", ""},
		{"GET", job + "?from=1234567890123", token, "", 400, "bad_request", ""},
		{"GET", composeRoute + "-jobs/short", token, "", 404, "not_found", ""},
		{"POST", job + "/cancel", token, "{}", 404, "not_found", "job_cancel invalid"},
		{"POST", job + "/cancel", token, `{"x":1}`, 400, "bad_request", "job_cancel invalid"},
		{"POST", composeRoute + "-jobs/short/cancel", token, "{}", 404, "not_found", "job_cancel invalid"},
	} {
		*events = nil
		w := stackRouteRequest(t, h, 1000, c.method, c.path, c.token, c.body)
		if w.Code != c.status || !strings.Contains(w.Body.String(), `"error":"`+c.code+`"`) {
			t.Errorf("%s %s = %d %s, want %d %s", c.method, c.path, w.Code, w.Body, c.status, c.code)
		}
		got := ""
		for _, e := range *events {
			got += e.Operation + " " + e.Outcome
		}
		if got != c.audit {
			t.Errorf("%s %s: audit = %q, want %q", c.method, c.path, got, c.audit)
		}
	}
	for _, method := range []string{"GET", "POST"} {
		path := job
		if method == "POST" {
			path += "/cancel"
		}
		if w := stackRouteRequest(t, h, 1001, method, path, token, "{}"); w.Code != http.StatusForbidden {
			t.Errorf("%s from another UID = %d", method, w.Code)
		}
	}
}
