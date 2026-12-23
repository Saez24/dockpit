package api

import (
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/updateall"
)

const (
	runID   = "AAAAAAAAAAAAAAAAAAAAAA"
	runPath = updatesPath + "/all"

	runStatus = `{"jobId":"` + runID + `","phase":"ready","outcome":"","reason":"","startedBy":"alex",
"startedAt":"2026-12-23T10:00:00Z","finishedAt":null,"confirmNonce":"` + runID + `",
"expiresAt":"2026-12-23T10:15:00Z","secret":"x","units":[
{"id":"u1","kind":"stack","name":"web","services":["app"],"stoppedServices":null,"selected":true,
"acknowledge":["warnings"],"warnings":[{"code":"privileged","level":"high","service":"app","new":true,"extra":"y"}],
"step":"","outcome":"","reason":"","jobId":""},
{"id":"u2","kind":"container","name":"nginx","selected":false,"acknowledge":["writable_layer"],
"ref":"docker.io/library/nginx:latest","changes":{"paths":["/etc/x"],"total":1,"complete":true},
"step":"","outcome":"","reason":"","jobId":""}],
"skipped":[{"kind":"container","name":"old-web","stack":"old","service":"web","reason":"dockpit_stack"}]}`

	runApply = `{"confirmNonce":"` + runID + `","units":["u1"],"acknowledged":[{"unit":"u1","codes":["warnings"]}]}`
)

// Gates of the routes of "Alle aktualisieren": session, elevation, CSRF,
// origin, content type, body limit.
func TestUpdateAllRouteGates(t *testing.T) {
	h := &updateHelper{status: 202, body: `{"jobId":"` + runID + `"}`}
	e := newPullEnv(t, h.ServeHTTP)
	check := func(method, path, body string, hdr map[string]string, s *session, want int, code string) {
		t.Helper()
		w := e.do(method, path, body, hdr, s)
		if w.Code != want || (code != "" && errCode(t, w) != code) {
			t.Errorf("%s %s: %d %s, want %d %s", method, path, w.Code, w.Body, want, code)
		}
	}
	plain := e.login(t)
	posts := []string{runPath + "/prepare", runPath + "/apply", runPath + "/" + runID + "/cancel"}
	for _, path := range posts {
		check("POST", path, "", nil, nil, 401, "unauthorized")
		check("POST", path, "", nil, plain, 403, "elevation_required")
	}
	check("GET", runPath, "", nil, plain, 403, "elevation_required")
	check("GET", runPath+"/"+runID, "", nil, nil, 401, "unauthorized")

	s := e.loginAs(t, "alex")
	for _, path := range posts {
		check("POST", path, "", map[string]string{"X-CSRF-Token": ""}, s, 403, "forbidden")
		check("POST", path, "", map[string]string{"Origin": "https://evil.example"}, s, 403, "forbidden")
		check("POST", path, "", map[string]string{"Sec-Fetch-Site": "cross-site"}, s, 403, "forbidden")
	}
	check("POST", posts[0], "{}", nil, s, 400, "invalid_input")
	check("POST", posts[2], "{}", nil, s, 400, "invalid_input")
	check("POST", runPath+"/x/cancel", "", nil, s, 404, "not_found")
	check("POST", posts[1], runApply, map[string]string{"Content-Type": "text/plain"}, s, 415, "unsupported_media_type")
	for _, body := range []string{`{}`, strings.Replace(runApply, `"units"`, `"x":1,"units"`, 1), runApply + `{}`,
		runApply + strings.Repeat(" ", updateall.MaxApplyBody)} {
		check("POST", posts[1], body, nil, s, 400, "invalid_input")
	}
	if got := h.got(); len(got) != 0 {
		t.Fatalf("rejected requests reached the helper: %v", got)
	}

	// Above the global 4 KiB limit, below the limit of the route.
	check("POST", posts[1], runApply+strings.Repeat(" ", 6<<10), nil, s, 202, "")
	if got := h.got(); len(got) != 1 || got[0] != "POST /v1/docker/updates/all/apply Bearer grant-alex "+runApply {
		t.Errorf("helper calls = %v", got)
	}
	check("POST", posts[0], "", nil, s, 202, "")
	for _, want := range []string{`"audit":"docker_update_all_prepare"`, `"audit":"docker_update_all_start"`} {
		if !strings.Contains(e.logs.String(), want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	h.set(200, `{"jobId":"`+runID+`"}`)
	check("POST", posts[2], "", nil, s, 200, "")
}

func TestUpdateAllStatusProjection(t *testing.T) {
	h := &updateHelper{status: 200, body: runStatus}
	e := newPullEnv(t, h.ServeHTTP)
	s := e.loginAs(t, "alex")
	w := e.do("GET", runPath, "", nil, s)
	b := w.Body.String()
	if w.Code != 200 || strings.Contains(b, "secret") || strings.Contains(b, "extra") ||
		!strings.Contains(b, `"stoppedServices":[]`) || !strings.Contains(b, `"reason":"dockpit_stack"`) {
		t.Fatalf("status: %d %s", w.Code, b)
	}
	// Polling is not audited and does not extend the elevation.
	if strings.Contains(e.logs.String(), "docker_update_all_status") {
		t.Error("polling audited")
	}
	replace := func(old, new string) string { return strings.Replace(runStatus, old, new, 1) }
	for name, body := range map[string]string{
		"job id":    replace(`"jobId":"`+runID, `"jobId":"x`),
		"phase":     replace(`"ready"`, `"<b>"`),
		"outcome":   replace(`"outcome":""`, `"outcome":"x"`),
		"reason":    replace(`"reason":""`, `"reason":"raw text"`),
		"user":      replace(`"alex"`, `"<img>"`),
		"nonce":     replace(`"confirmNonce":"`+runID, `"confirmNonce":"a b`),
		"unit id":   replace(`"u1"`, `"x"`),
		"kind":      replace(`"kind":"stack"`, `"kind":"x"`),
		"stack":     replace(`"name":"web"`, `"name":"../x"`),
		"service":   replace(`["app"]`, `["-d"]`),
		"ack":       replace(`["writable_layer"]`, `["x"]`),
		"warning":   replace(`"code":"privileged"`, `"code":"<b>"`),
		"level":     replace(`"level":"high"`, `"level":"x"`),
		"ref":       replace(`"docker.io/library/nginx:latest"`, `"a b"`),
		"path":      replace(`"/etc/x"`, `"x"`),
		"skipped":   replace(`"dockpit_stack"`, `"Raw text"`),
		"not json":  "boom",
		"too large": replace(`"secret":"x"`, `"secret":"`+strings.Repeat("x", 8<<20)+`"`),
	} {
		h.set(200, body)
		if w := e.do("GET", runPath, "", nil, s); w.Code != 500 || errCode(t, w) != "internal" {
			t.Errorf("%s: %d %.300s", name, w.Code, w.Body)
		}
	}
	h.set(200, runStatus)
	other := strings.Repeat("B", 22)
	if w := e.do("GET", runPath+"/"+other, "", nil, s); w.Code != 500 {
		t.Errorf("answer for another run: %d", w.Code)
	}
}

func TestUpdateAllHelperErrors(t *testing.T) {
	h := &updateHelper{}
	e := newPullEnv(t, h.ServeHTTP)
	s := e.loginAs(t, "alex")
	for _, tt := range []struct {
		status int
		body   string
		want   int
		code   string
	}{
		{409, `{"error":"busy"}`, 409, "busy"},
		{409, `{"error":"ack_required"}`, 409, "ack_required"},
		{429, `{"error":"rate_limited"}`, 429, "rate_limited"},
		{403, `{"error":"denied"}`, 403, "denied"},
		{422, `{"error":"invalid_input"}`, 422, "invalid_input"},
		{503, `{"error":"docker_unavailable"}`, 503, "docker_unavailable"},
		{404, "404 page not found", 422, "update_check_disabled"},
		{409, `{"error":"something"}`, 500, "internal"},
		{500, `{"error":"internal"}`, 500, "internal"},
		{202, `{"jobId":"x"}`, 500, "internal"},
	} {
		h.set(tt.status, tt.body)
		w := e.do("POST", runPath+"/prepare", "", nil, s)
		if w.Code != tt.want || errCode(t, w) != tt.code {
			t.Errorf("%d %s: %d %s", tt.status, tt.body, w.Code, w.Body)
		}
		if (tt.want == 429 || tt.want == 409 && tt.code == "busy") && w.Header().Get("Retry-After") == "" {
			t.Error("no Retry-After")
		}
	}
	// A grant the helper no longer knows ends the elevation here too.
	h.set(403, "elevation required")
	for range 2 {
		if w := e.do("POST", runPath+"/prepare", "", nil, s); w.Code != 403 || errCode(t, w) != "elevation_required" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if got := h.got(); len(got) != 1 {
		t.Errorf("helper calls after the rejection = %v", got)
	}
}
