package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/compose"
)

const (
	composeBase = "/api/docker/compose"
	composeHlp  = "/v1/docker/compose"
	composeRev  = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	composeVRev = "BBBBBBBBBBBBBBBBBBBBBB"
)

func validComposeList() map[string]any {
	return map[string]any{
		"availability":      map[string]any{"ok": true, "reason": "", "version": "v2.40.0", "minVersion": "2.30.2"},
		"dockerUnavailable": false,
		"projects": []any{map[string]any{"name": "web", "registered": true, "adoptable": false, "dir": "/home/alex/web",
			"file": "compose.yaml", "owner": "alex", "state": "not_deployed", "containers": map[string]any{"total": 0, "running": 0},
			"foreignContainers": 0, "fileState": "ok", "lastOutcome": ""}},
	}
}

func validComposeGet() map[string]any {
	return map[string]any{"name": "web", "dir": "/home/alex/web", "file": "compose.yaml", "owner": "alex", "yaml": "x",
		"revision": composeRev, "changedOutside": false, "fileState": "ok", "writable": true, "readonlyReason": "",
		"acl": false, "profiles": []any{}, "variables": []any{"A"}, "varsRevision": composeVRev, "lastOutcome": "", "deployed": nil}
}

var composeCalls = []struct{ method, path, body string }{
	{"GET", "/web", ""},
	{"POST", "/web", `{"dir":"/home/alex/web","file":"compose.yaml","yaml":"x"}`},
	{"PUT", "/web", `{"yaml":"x","baseRevision":"` + composeRev + `"}`},
	{"PUT", "/web/vars", `{"set":{"A":"SECRET_VALUE"},"delete":["B"],"baseVarsRevision":""}`},
	{"POST", "/web/vars/reveal", `{"key":"A"}`},
	{"POST", "/web/vars/import", `{"overwrite":true}`},
	{"POST", "/web/check", `{"source":"file","revision":"` + composeRev + `","profiles":[],"pull":"missing","waitSeconds":60}`},
	{"POST", "/web/deploy", `{"confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn","acknowledged":["warnings"]}`},
	{"POST", "/web/networks", `{"network":"lan","driver":"macvlan","parent":"eth0","subnet":"192.168.1.0/24",` +
		`"gateway":"192.168.1.1","confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn"}`},
	{"POST", "/web/volumes", `{"volume":"data","confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn"}`},
	{"POST", "/web/stop", "{}"},
	{"POST", "/web/start", "{}"},
	{"POST", "/web/remove/preview", `{"deleteVolumes":true}`},
	{"POST", "/web/remove", `{"confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn","confirmName":"web"}`},
	{"DELETE", "/web", `{"confirmName":"web"}`},
}

func validComposeRemovePreview() map[string]any {
	res := func(name, reason string) []any {
		return []any{map[string]any{"name": name, "remove": reason == "", "reason": reason}}
	}
	return map[string]any{"name": "web", "deleteVolumes": true,
		"containers": []any{map[string]any{"service": "app", "name": "web-app-1", "class": "own", "state": "running",
			"stopTimeout": 10}},
		"networks": res("web_default", ""), "volumes": res("web_data", "in_use"),
		"warnings": []any{"container_data_lost"}, "uncheckedStacks": []any{},
		"calls": []any{"POST /v1.44/containers/" + strings.Repeat("a", 64) + "/stop?t=10",
			"DELETE /v1.44/containers/" + strings.Repeat("a", 64) + "?force=false&v=false",
			"DELETE /v1.44/volumes/web_data?force=false"},
		"keepsState": false, "confirmNonce": strings.Repeat("n", 22), "expiresAt": "2026-12-22T12:00:00Z"}
}

func validComposeCheck() map[string]any {
	none := []any{}
	return map[string]any{"source": "file", "revision": composeRev, "varsRevision": composeVRev,
		"modelHash": strings.Repeat("a", 64), "profiles": none, "availableProfiles": none, "pull": "missing",
		"waitSeconds": 60, "variables": none, "findings": none,
		"warnings": []any{map[string]any{"code": "privileged", "level": "high", "service": "app",
			"key": "privileged", "value": "SECRET_VALUE", "new": true}},
		"needsAck": []any{"warnings"},
		"plan": map[string]any{"services": none, "networks": none, "volumes": none, "folders": none,
			"orphans": none, "forceRecreate": false},
		"inputs": none, "binds": none, "takeover": nil, "draft": nil, "parentInterfaces": []any{"eth0"},
		"confirmNonce": strings.Repeat("n", 22), "expiresAt": "2026-12-22T12:00:00Z",
		"registryLogins": map[string]any{"used": none, "skipped": none, "storeUnreadable": false}}
}

const composeJobID = "jjjjjjjjjjjjjjjjjjjjjj"

func validComposeJob() map[string]any {
	return map[string]any{"jobId": composeJobID, "stack": "web", "kind": "deploy", "objects": []any{}, "notes": []any{},
		"phase": "verify", "outcome": "", "reason": "",
		"forceRecreate": false, "services": []any{map[string]any{"name": "app", "state": "starting", "ok": false,
			"expected": 1, "containers": 1, "exitCode": 0, "restarts": 0}},
		"createdFolders": []any{"/home/alex/web/data"}, "lines": []any{"SECRET_OUTPUT"}, "from": 4, "next": 5,
		"startedAt": "2026-12-22T12:00:00Z", "finishedAt": nil}
}

func composeFake(e *stackEnv) {
	for _, path := range []string{"/web/stop", "/web/start", "/web/remove"} {
		e.fake.set("POST "+composeHlp+path, stackJSON(202, map[string]any{"jobId": composeJobID}))
	}
	e.fake.set("POST "+composeHlp+"/web/remove/preview", stackJSON(200, validComposeRemovePreview()))
	e.fake.set("DELETE "+composeHlp+"/web", stackJSON(200, map[string]any{"name": "web"}))
	e.fake.set("POST "+composeHlp+"/web/deploy", stackJSON(202, map[string]any{"jobId": composeJobID}))
	e.fake.set("POST "+composeHlp+"/web/networks", stackJSON(200, map[string]any{"network": "lan"}))
	e.fake.set("POST "+composeHlp+"/web/volumes", stackJSON(200, map[string]any{"volume": "data"}))
	e.fake.set("GET "+composeHlp+"-jobs/"+composeJobID, stackJSON(200, validComposeJob()))
	e.fake.set("POST "+composeHlp+"-jobs/"+composeJobID+"/cancel", stackJSON(200, map[string]any{"jobId": composeJobID, "stack": "web"}))
	e.fake.set("GET "+composeHlp, stackJSON(200, validComposeList()))
	e.fake.set("GET "+composeHlp+"/web", stackJSON(200, validComposeGet()))
	e.fake.set("POST "+composeHlp+"/web", stackJSON(200, map[string]any{"revision": composeRev}))
	e.fake.set("PUT "+composeHlp+"/web", stackJSON(200, map[string]any{"revision": composeRev}))
	e.fake.set("PUT "+composeHlp+"/web/vars", stackJSON(200, map[string]any{"varsRevision": composeVRev, "variables": []any{"A"}}))
	e.fake.set("POST "+composeHlp+"/web/check", stackJSON(200, validComposeCheck()))
	e.fake.set("POST "+composeHlp+"/web/vars/reveal", stackJSON(200, map[string]any{"value": "SECRET_VALUE"}))
	e.fake.set("POST "+composeHlp+"/web/vars/import", stackJSON(200, map[string]any{"imported": []any{"A"},
		"skipped": []any{map[string]any{"line": 2, "reason": "exists"}}, "varsRevision": composeVRev}))
}

// The public compose routes: CSRF, elevation, forwarding and one audit event
// without values.
func TestComposeRoutes(t *testing.T) {
	e := newStackEnv(t)
	composeFake(e)
	for _, c := range composeCalls {
		e.logs.Reset()
		w := e.do(c.method, composeBase+c.path, c.body, nil, e.s)
		status := 200
		if slices.ContainsFunc([]string{"/deploy", "/stop", "/start", "/remove"}, func(s string) bool {
			return strings.HasSuffix(c.path, s)
		}) {
			status = 202
		}
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s = %d %s", c.method, c.path, w.Code, w.Body)
			continue
		}
		if _, body, auth := e.fake.last(); body != c.body || auth != stGrant {
			t.Errorf("%s %s forwarded %q with %q", c.method, c.path, body, auth)
		}
		logs := e.logs.String()
		if strings.Count(logs, `"audit":"compose_`) != 1 || strings.Contains(logs, "SECRET_VALUE") {
			t.Errorf("%s %s: audit %s", c.method, c.path, logs)
		}
		before := e.fake.callCount()
		if c.method != "GET" {
			w = e.do(c.method, composeBase+c.path, c.body, map[string]string{"X-CSRF-Token": "wrong"}, e.s)
			if w.Code != http.StatusForbidden || e.fake.callCount() != before {
				t.Errorf("%s %s with a wrong token = %d", c.method, c.path, w.Code)
			}
		}
	}
	// A body beyond the global limit of 4 KiB passes only here.
	large := `{"yaml":"` + strings.Repeat("a", 100<<10) + `","baseRevision":"` + composeRev + `"}`
	if w := e.do("PUT", composeBase+"/web", large, nil, e.s); w.Code != 200 {
		t.Errorf("large save = %d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/Web", "", 404},
		{"PUT", "/web", `{"yaml":"x","baseRevision":"x"}`, 400},
		{"PUT", "/web", `{"yaml":"x","baseRevision":"` + composeRev + `","x":1}`, 400},
		{"POST", "/web/vars/reveal", `{"key":"` + strings.Repeat("A", 2000) + `"}`, 400},
	} {
		before := e.fake.callCount()
		if w := e.do(c.method, composeBase+c.path, c.body, nil, e.s); w.Code != c.status || e.fake.callCount() != before {
			t.Errorf("%s %s %.40s = %d %s", c.method, c.path, c.body, w.Code, w.Body)
		}
	}
	w := e.do("GET", composeBase, "", nil, e.s)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"web"`) {
		t.Errorf("list = %d %s", w.Code, w.Body)
	}
}

func TestComposeElevation(t *testing.T) {
	e := newStackEnv(t)
	composeFake(e)
	plain := e.login(t)
	before := e.fake.callCount()
	for _, c := range composeCalls {
		e.logs.Reset()
		w := e.do(c.method, composeBase+c.path, c.body, nil, plain)
		if w.Code != 403 || errCode(t, w) != "elevation_required" || !strings.Contains(e.logs.String(), `"audit":"compose_denied"`) {
			t.Errorf("%s %s = %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	if e.fake.callCount() != before {
		t.Error("helper was called")
	}
	if w := e.do("GET", composeBase, "", nil, plain); w.Code != 200 {
		t.Errorf("list without elevation = %d %s", w.Code, w.Body)
	}
}

func TestComposeHelperAnswers(t *testing.T) {
	e := newStackEnv(t)
	with := func(m map[string]any, key string, value any) map[string]any { m[key] = value; return m }
	project := func(key string, value any) map[string]any {
		m := validComposeList()
		m["projects"].([]any)[0].(map[string]any)[key] = value
		return m
	}
	for _, c := range []struct {
		name, path, route string
		answer            func(http.ResponseWriter, *http.Request)
		status            int
		code              string
	}{
		{"missing route", "/web", "/web", stackRaw(404, "text/plain; charset=utf-8", "404 page not found"), 503, "compose_unavailable"},
		{"unavailable", "/web", "/web", stackJSON(503, map[string]any{"error": "compose_unavailable", "reason": "dbus_missing"}), 503, "compose_unavailable"},
		{"known code", "/web", "/web", stackJSON(403, map[string]any{"error": "compose_file_unreadable"}), 403, "compose_file_unreadable"},
		{"unknown reason", "/web", "/web", stackJSON(503, map[string]any{"error": "compose_unavailable", "reason": "RAW"}), 502, "docker_error"},
		{"missing file", "/web", "/web", stackJSON(404, map[string]any{"error": "compose_file_missing"}), 404, "compose_file_missing"},
		{"missing .env", "/web", "/web", stackJSON(404, map[string]any{"error": "compose_file_missing", "reason": "dotenv"}), 404, "compose_file_missing"},
		{"unknown reason of a missing file", "/web", "/web", stackJSON(404, map[string]any{"error": "compose_file_missing", "reason": "RAW"}), 502, "docker_error"},
		{"unknown code", "/web", "/web", stackJSON(409, map[string]any{"error": "RAW"}), 502, "docker_error"},
		{"other status", "/web", "/web", stackJSON(500, map[string]any{"error": "busy"}), 502, "docker_error"},
		{"error field", "/web", "/web", stackJSON(409, map[string]any{"error": "busy", "message": "RAW"}), 502, "docker_error"},
		{"unknown field", "/web", "/web", stackJSON(200, with(validComposeGet(), "RAW", 1)), 502, "docker_error"},
		{"other name", "/web", "/web", stackJSON(200, with(validComposeGet(), "name", "db")), 502, "docker_error"},
		{"dir", "/web", "/web", stackJSON(200, with(validComposeGet(), "dir", "/etc/RAW")), 502, "docker_error"},
		{"deployed", "/web", "/web", stackJSON(200, with(validComposeGet(), "deployed", map[string]any{})), 502, "docker_error"},
		{"variable name", "/web", "/web", stackJSON(200, with(validComposeGet(), "variables", []any{"RAW=1"})), 502, "docker_error"},
		{"list state", "", "", stackJSON(200, project("state", "RAW")), 502, "docker_error"},
		{"list owner", "", "", stackJSON(200, project("owner", "RAW x")), 502, "docker_error"},
		{"foreign with dir", "", "", stackJSON(200, project("registered", false)), 502, "docker_error"},
		{"reason of the list", "", "", stackJSON(200, with(validComposeList(), "availability", map[string]any{"ok": false, "reason": "RAW", "version": "", "minVersion": "2.30.2"})), 502, "docker_error"},
	} {
		e.fake.set("GET "+composeHlp+c.route, c.answer)
		w := e.do("GET", composeBase+c.path, "", nil, e.s)
		if w.Code != c.status || errCode(t, w) != c.code || strings.Contains(w.Body.String(), "RAW") {
			t.Errorf("%s = %d %s, want %d %s", c.name, w.Code, w.Body, c.status, c.code)
		}
		if c.name == "missing .env" && !strings.Contains(w.Body.String(), `"reason":"dotenv"`) {
			t.Errorf("%s: reason lost: %s", c.name, w.Body)
		}
	}
	e.fake.set("GET "+composeHlp+"/web", stackJSON(403, map[string]any{"error": "elevation_required"}))
	if w := e.do("GET", composeBase+"/web", "", nil, e.s); w.Code != 403 {
		t.Errorf("elevation lost = %d", w.Code)
	}
	before := e.fake.callCount()
	if w := e.do("GET", composeBase+"/web", "", nil, e.s); w.Code != 403 || e.fake.callCount() != before {
		t.Errorf("after elevation lost = %d", w.Code)
	}
}

// failingAudit fails for the record of a reveal.
type failingAudit struct{ w io.Writer }

func (f failingAudit) Write(p []byte) (int, error) {
	var rec map[string]any
	if json.Unmarshal(p, &rec) == nil && rec["audit"] == "compose_vars_reveal" {
		return 0, errors.New("disk full")
	}
	return f.w.Write(p)
}

// SC-T-4: without an audit record there is no value.
func TestComposeRevealAudit(t *testing.T) {
	e := newStackEnv(t)
	composeFake(e)
	e.srv.audit = audit.New(failingAudit{e.logs})
	w := e.do("POST", composeBase+"/web/vars/reveal", `{"key":"A"}`, nil, e.s)
	if w.Code != 500 || errCode(t, w) != "internal" || strings.Contains(w.Body.String(), "SECRET_VALUE") {
		t.Errorf("reveal = %d %s", w.Code, w.Body)
	}
}

// The answer of a check reaches the browser only if every code, level and
// bound holds; findings of a refusal too.
func TestComposeCheckProjection(t *testing.T) {
	e := newStackEnv(t)
	with := func(key string, value any) map[string]any {
		m := validComposeCheck()
		m[key] = value
		return m
	}
	warning := func(code, level string) []any {
		return []any{map[string]any{"code": code, "level": level, "value": "x", "new": true}}
	}
	body := `{"source":"file","revision":"` + composeRev + `"}`
	for name, answer := range map[string]map[string]any{
		"unknown warning": with("warnings", warning("RAW", "high")),
		"unknown level":   with("warnings", warning("privileged", "RAW")),
		"unknown finding": with("findings", []any{map[string]any{"code": "RAW"}}),
		"unknown ack":     with("needsAck", []any{"RAW"}),
		"other revision":  with("revision", strings.Repeat("C", 43)),
		"nonce form":      with("confirmNonce", "RAW"),
		"unknown field":   with("RAW", 1),
		"parent form":     with("parentInterfaces", []any{"RAW/x"}),
		"previous image": with("plan", map[string]any{"services": []any{map[string]any{"name": "app", "image": "x",
			"previousImage": "RAW"}}, "networks": []any{}, "volumes": []any{}, "folders": []any{}, "orphans": []any{},
			"forceRecreate": false}),
		"draft reason": with("draft", map[string]any{"owner": "alex", "reasons": []any{"RAW"},
			"containers": []any{}}),
	} {
		e.fake.set("POST "+composeHlp+"/web/check", stackJSON(200, answer))
		w := e.do("POST", composeBase+"/web/check", body, nil, e.s)
		if w.Code != 502 || strings.Contains(w.Body.String(), "RAW") {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
	e.logs.Reset()
	e.fake.set("POST "+composeHlp+"/web/check", stackJSON(422, map[string]any{"error": "compose_invalid",
		"findings":      []any{map[string]any{"code": "path_protected", "path": "SECRET_PATH"}},
		"composeOutput": "SECRET_OUTPUT"}))
	w := e.do("POST", composeBase+"/web/check", body, nil, e.s)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "SECRET_PATH") ||
		!strings.Contains(w.Body.String(), "SECRET_OUTPUT") {
		t.Errorf("refusal = %d %s", w.Code, w.Body)
	}
	if logs := e.logs.String(); strings.Contains(logs, "SECRET_") {
		t.Errorf("log holds text of the refusal: %s", logs)
	}
}

// The source "deployed" brings revision and profiles with it; reasons of the
// create routes are whitelisted.
func TestComposeDeployedAndCreate(t *testing.T) {
	e := newStackEnv(t)
	answer := validComposeCheck()
	answer["source"], answer["profiles"] = "deployed", []any{"debug"}
	e.fake.set("POST "+composeHlp+"/web/check", stackJSON(200, answer))
	body := `{"source":"deployed","pull":"missing"}`
	if w := e.do("POST", composeBase+"/web/check", body, nil, e.s); w.Code != 200 {
		t.Errorf("check = %d %s", w.Code, w.Body)
	}
	create := `{"volume":"data","confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn"}`
	for reason, status := range map[string]int{"name": 422, "RAW": 502} {
		e.fake.set("POST "+composeHlp+"/web/volumes", stackJSON(422, map[string]any{"error": "invalid_input", "reason": reason}))
		if w := e.do("POST", composeBase+"/web/volumes", create, nil, e.s); w.Code != status {
			t.Errorf("reason %s = %d %s", reason, w.Code, w.Body)
		}
	}
	// Name and addresses are recorded also if the helper refuses.
	e.fake.set("POST "+composeHlp+"/web/networks", stackJSON(403, map[string]any{"error": "denied"}))
	e.logs.Reset()
	e.do("POST", composeBase+"/web/networks", `{"network":"lan-net","driver":"macvlan","parent":"eth0",`+
		`"subnet":"192.168.1.0/24","gateway":"192.168.1.1","ipRange":"192.168.1.192/27",`+
		`"confirmNonce":"nnnnnnnnnnnnnnnnnnnnnn"}`, nil, e.s)
	for _, want := range []string{"lan-net", `"gateway":"192.168.1.1"`, `"ip_range":"192.168.1.192/27"`} {
		if !strings.Contains(e.logs.String(), want) {
			t.Errorf("audit misses %s: %s", want, e.logs.String())
		}
	}
	// The helper never names a home; dockpitd does.
	list := validComposeList()
	list["home"] = "/home/RAW"
	e.fake.set("GET "+composeHlp, stackJSON(200, list))
	if w := e.do("GET", composeBase, "", nil, e.s); w.Code != 502 {
		t.Errorf("list with a home of the helper = %d %s", w.Code, w.Body)
	}
}

// A write without a clear answer is audited as unknown, not as failed.
func TestComposeUnknownOutcome(t *testing.T) {
	e := newStackEnv(t)
	e.fake.set("PUT "+composeHlp+"/web", stackRaw(200, "application/json", "{"))
	e.fake.set("GET "+composeHlp+"/web", stackRaw(200, "application/json", "{"))
	for _, c := range []struct{ method, body, outcome string }{
		{"PUT", `{"yaml":"x","baseRevision":"` + composeRev + `"}`, "unknown"},
		{"GET", "", "failed"},
	} {
		e.logs.Reset()
		w := e.do(c.method, composeBase+"/web", c.body, nil, e.s)
		if w.Code != 502 || !strings.Contains(e.logs.String(), `"outcome":"`+c.outcome+`"`) {
			t.Errorf("%s = %d, log %s", c.method, w.Code, e.logs.String())
		}
	}
}

// The job routes: elevation and CSRF, a projected answer, no audit for polling
// and none of the output anywhere in the log.
func TestComposeJobRoutes(t *testing.T) {
	e := newStackEnv(t)
	composeFake(e)
	job := "/api/docker/compose-jobs/" + composeJobID
	plain := e.login(t)
	before := e.fake.callCount()
	for _, c := range [][3]string{{"GET", job, ""}, {"POST", job + "/cancel", "{}"}} {
		e.logs.Reset()
		w := e.do(c[0], c[1], c[2], nil, plain)
		if w.Code != 403 || errCode(t, w) != "elevation_required" || !strings.Contains(e.logs.String(), `"audit":"compose_denied"`) {
			t.Errorf("%s = %d %s", c[1], w.Code, w.Body)
		}
	}
	if e.fake.callCount() != before {
		t.Error("helper was called")
	}

	e.logs.Reset()
	w := e.do("GET", job+"?from=4", "", nil, e.s)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "SECRET_OUTPUT") || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("job = %d %s", w.Code, w.Body)
	}
	if logs := e.logs.String(); strings.Contains(logs, "compose_") || strings.Contains(logs, "SECRET_") {
		t.Errorf("polling is logged: %s", logs)
	}

	e.logs.Reset()
	w = e.do("POST", job+"/cancel", "{}", nil, e.s)
	if w.Code != 200 || !strings.Contains(e.logs.String(), `"audit":"compose_job_cancel"`) ||
		!strings.Contains(e.logs.String(), composeJobID) || !strings.Contains(e.logs.String(), `"stack":"web"`) {
		t.Errorf("cancel = %d %s, log %s", w.Code, w.Body, e.logs.String())
	}
	before = e.fake.callCount()
	if w := e.do("POST", job+"/cancel", "{}", map[string]string{"X-CSRF-Token": "wrong"}, e.s); w.Code != 403 {
		t.Errorf("cancel with a wrong token = %d", w.Code)
	}
	for path, status := range map[string]int{job + "?from=x": 400, "/api/docker/compose-jobs/short": 404} {
		if w := e.do("GET", path, "", nil, e.s); w.Code != status {
			t.Errorf("%s = %d", path, w.Code)
		}
	}
	if e.fake.callCount() != before {
		t.Error("helper was called")
	}

	with := func(key string, value any) map[string]any {
		m := validComposeJob()
		m[key] = value
		return m
	}
	for name, answer := range map[string]map[string]any{
		"other job":  with("jobId", strings.Repeat("k", 22)),
		"phase":      with("phase", "RAW"),
		"outcome":    with("outcome", "RAW"),
		"reason":     with("reason", "RAW"),
		"state":      with("services", []any{map[string]any{"name": "app", "state": "RAW"}}),
		"long line":  with("lines", []any{strings.Repeat("RAW", 400)}),
		"next":       with("next", 99),
		"folder":     with("createdFolders", []any{"/etc/RAW"}),
		"new field":  with("RAW", 1),
		"stack name": with("stack", "RAW"),
		"kind":       with("kind", "RAW"),
		"object":     with("objects", []any{map[string]any{"kind": "container", "name": "a", "result": "RAW"}}),
		"note":       with("notes", []any{"RAW"}),
	} {
		e.fake.set("GET "+composeHlp+"-jobs/"+composeJobID, stackJSON(200, answer))
		if w := e.do("GET", job, "", nil, e.s); w.Code != 502 || strings.Contains(w.Body.String(), "RAW") {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
}

// The removal preview reaches the browser only with known codes.
func TestComposeRemovePreviewProjection(t *testing.T) {
	e := newStackEnv(t)
	composeFake(e)
	for name, change := range map[string]func(m map[string]any){
		"name":    func(m map[string]any) { m["name"] = "db" },
		"volumes": func(m map[string]any) { m["deleteVolumes"] = false },
		"warning": func(m map[string]any) { m["warnings"] = []any{"RAW"} },
		"call":    func(m map[string]any) { m["calls"] = []any{"POST /RAW"} },
		"reason": func(m map[string]any) {
			m["volumes"] = []any{map[string]any{"name": "v", "remove": false, "reason": "RAW"}}
		},
		"field": func(m map[string]any) { m["RAW"] = 1 },
	} {
		answer := validComposeRemovePreview()
		change(answer)
		e.fake.set("POST "+composeHlp+"/web/remove/preview", stackJSON(200, answer))
		w := e.do("POST", composeBase+"/web/remove/preview", `{"deleteVolumes":true}`, nil, e.s)
		if w.Code != 502 || strings.Contains(w.Body.String(), "RAW") {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
}

func TestValidFindingsNoServiceProfile(t *testing.T) {
	for name, want := range map[string]bool{"": true, "debug": true, "a b": false, "-x": false} {
		if got := validFindings([]compose.Finding{{Code: compose.FindNoService, Name: name}}); got != want {
			t.Errorf("validFindings(%q) = %v, want %v", name, got, want)
		}
	}
}

// The registry logins of a check are names and fixed reasons only; whatever
// else the helper answers stays out of the browser.
func TestComposeRegistryLoginsProjection(t *testing.T) {
	list := func(v ...any) []any { return append([]any{}, v...) }
	skip := func(registry, reason string) map[string]any {
		return map[string]any{"registry": registry, "reason": reason}
	}
	logins := func(used, skipped []any, unreadable bool) map[string]any {
		return map[string]any{"used": used, "skipped": skipped, "storeUnreadable": unreadable}
	}
	file := `{"source":"file","revision":"` + composeRev + `"}`
	never := `{"source":"deployed","pull":"missing"}`
	for _, c := range []struct {
		name, body string
		value      any
		want       int
	}{
		{name: "both", body: file, want: 200, value: logins(list("ghcr.io", "quay.io"), list(
			skip("docker.io", "mirror"), skip("gitea.example.org", "insecure"), skip("lscr.io", "paused"),
			skip("registry.example.org", "unavailable")), false)},
		{name: "unreadable", body: file, want: 200, value: logins(list(), list(), true)},
		{name: "null", body: file, value: nil},
		{name: "null list", body: file, value: logins(nil, list(), false)},
		{name: "no skipped list", body: file, value: map[string]any{"used": list()}},
		{name: "not a name", body: file, value: logins(list("RAW token"), list(), false)},
		{name: "path", body: file, value: logins(list(), list(skip("/var/lib/RAW", "mirror")), false)},
		{name: "reason", body: file, value: logins(list(), list(skip("ghcr.io", "RAW error text")), false)},
		{name: "extra field", body: file, value: logins(list(), list(map[string]any{"registry": "ghcr.io",
			"reason": "paused", "username": "RAW"}), false)},
		{name: "unsorted", body: file, value: logins(list("quay.io", "ghcr.io"), list(), false)},
		{name: "twice", body: file, value: logins(list(), list(skip("ghcr.io", "paused"),
			skip("ghcr.io", "mirror")), false)},
		{name: "used and skipped", body: file, value: logins(list("ghcr.io"), list(skip("ghcr.io", "paused")), false)},
		{name: "unreadable with names", body: file, value: logins(list("ghcr.io"), list(), true)},
		{name: "pull never", body: never, value: logins(list("ghcr.io"), list(), false)},
		{name: "pull never, unreadable", body: never, value: logins(list(), list(), true)},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newStackEnv(t)
			answer := validComposeCheck()
			answer["registryLogins"] = c.value
			if c.body == never {
				answer["source"] = "deployed"
			}
			e.fake.set("POST "+composeHlp+"/web/check", stackJSON(200, answer))
			w := e.do("POST", composeBase+"/web/check", c.body, nil, e.s)
			want := cmp.Or(c.want, 502)
			if w.Code != want || strings.Contains(w.Body.String(), "RAW") {
				t.Fatalf("check = %d %s, want %d", w.Code, w.Body, want)
			}
			if want != 200 {
				return
			}
			var got struct {
				RegistryLogins any `json:"registryLogins"`
			}
			sent, err := json.Marshal(c.value)
			if err != nil {
				t.Fatal(err)
			}
			var wantValue any
			if err := errors.Join(json.Unmarshal(sent, &wantValue), json.Unmarshal(w.Body.Bytes(), &got)); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.RegistryLogins, wantValue) {
				t.Errorf("registryLogins = %v, want %v", got.RegistryLogins, wantValue)
			}
		})
	}
}

// Service update (registry spec §6.3): the selection is forwarded, typed and
// held to the request.
func TestComposeSelectionProjection(t *testing.T) {
	list := func(v ...any) []any { return append([]any{}, v...) }
	sel := func(selected, added, stopped []any) map[string]any {
		return map[string]any{"selected": selected, "added": added, "stopped": stopped}
	}
	const whole = `{"source":"deployed","pull":"always"}`
	const some = `{"source":"deployed","pull":"always","services":["web","db"]}`
	good := sel(list("db", "web"), list("api"), list("api"))
	for _, c := range []struct {
		name, body string
		value      any
		want       int
	}{
		{name: "good", body: some, value: good, want: 200},
		{name: "none for the whole stack", body: whole, value: nil, want: 200},
		{name: "missing", body: some, value: nil},
		{name: "unasked", body: whole, value: good},
		{name: "other selected", body: some, value: sel(list("db"), list(), list())},
		{name: "added twice", body: some, value: sel(list("db", "web"), list("db"), list())},
		{name: "unsorted", body: some, value: sel(list("db", "web"), list("b", "a"), list())},
		{name: "null list", body: some, value: sel(list("db", "web"), nil, list())},
		{name: "stranger stopped", body: some, value: sel(list("db", "web"), list(), list("x"))},
		{name: "not a name", body: some, value: sel(list("db", "web"), list("RAW text"), list())},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newStackEnv(t)
			answer := validComposeCheck()
			answer["source"], answer["pull"], answer["revision"] = "deployed", "always", composeRev
			answer["selection"] = c.value
			answer["needsAck"] = list("inputs_changed")
			if c.body == some {
				answer["warnings"] = list(map[string]any{"code": "inputs_changed", "level": "normal",
					"service": "db", "key": "", "value": "{}", "new": true})
			}
			e.fake.set("POST "+composeHlp+"/web/check", stackJSON(200, answer))
			w := e.do("POST", composeBase+"/web/check", c.body, nil, e.s)
			want := cmp.Or(c.want, 502)
			if w.Code != want || strings.Contains(w.Body.String(), "RAW") {
				t.Fatalf("check = %d %s, want %d", w.Code, w.Body, want)
			}
		})
	}
	// N-15: warning and confirmation also pass for the whole stack.
	t.Run("external reference", func(t *testing.T) {
		e := newStackEnv(t)
		answer := validComposeCheck()
		answer["source"], answer["pull"], answer["selection"] = "deployed", "always", nil
		answer["needsAck"] = list("container_reference_external")
		answer["warnings"] = list(map[string]any{"code": "container_reference_external", "level": "high",
			"service": "", "key": "", "value": `{"containers":["lone"],"total":1,"complete":true}`, "new": true})
		e.fake.set("POST "+composeHlp+"/web/check", stackJSON(200, answer))
		if w := e.do("POST", composeBase+"/web/check", whole, nil, e.s); w.Code != 200 {
			t.Fatalf("check = %d %s", w.Code, w.Body)
		}
	})
	// An empty list must not turn into an update of everything.
	e := newStackEnv(t)
	w := e.do("POST", composeBase+"/web/check", `{"source":"deployed","pull":"always","services":[]}`, nil, e.s)
	if w.Code != 400 {
		t.Errorf("empty list = %d %s", w.Code, w.Body)
	}
}
