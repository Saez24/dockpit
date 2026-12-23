package api

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/helperapi"
)

const updateList = `{"enabled":true,"reason":"","running":false,"lastRunAt":"2026-12-18T03:10:00Z","secret":"x",
"containers":[{"id":"` + updateID + `","name":"web","stack":"","service":"","ref":"docker.io/library/nginx:latest",
"status":"update_available","code":"","managed":true,"origin":"","hints":["tag_moved"],
"remoteDigest":"sha256:` + updateID + `","checkedAt":"2026-12-18T03:10:00Z","extra":"<script>"}]}`

const updateID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// updateHelper is a fake helper with a settable answer.
type updateHelper struct {
	mu     sync.Mutex
	status int
	body   string
	calls  []string
}

func (h *updateHelper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(raw))
	if strings.HasPrefix(h.body, "{") {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(h.status)
	io.WriteString(w, h.body)
}

func (h *updateHelper) set(status int, body string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status, h.body, h.calls = status, body, nil
}

func (h *updateHelper) got() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

const (
	updatesPath  = "/api/docker/updates"
	checkPath    = updatesPath + "/check"
	settingsPath = "/api/settings"
	intervalPath = settingsPath + "/updates"
	intervalBody = `{"intervalHours":12}`
	settingsBody = `{"updateIntervalHours":12,"source":"ui","registries":[{"name":"docker.io","source":"policy","x":1}],
"enabled":true,"reason":"","secret":"x","nextRunAt":"2026-12-19T03:10:00Z"}`
)

// CU-T-18: gates of the update routes (session, elevation, CSRF, origin),
// limits, and no preview or apply routes before S5 and S7.
func TestUpdateRouteGates(t *testing.T) {
	h := &updateHelper{status: 200, body: updateList}
	e := newPullEnv(t, h.ServeHTTP)
	check := func(method, path, body string, hdr map[string]string, s *session, want int, code string) {
		t.Helper()
		w := e.do(method, path, body, hdr, s)
		if w.Code != want || (code != "" && errCode(t, w) != code) {
			t.Errorf("%s %s: %d %s, want %d %s", method, path, w.Code, w.Body, want, code)
		}
	}
	plain := e.login(t)
	check("GET", updatesPath, "", nil, nil, 401, "unauthorized")
	check("GET", updatesPath, "", nil, plain, 200, "")
	check("POST", checkPath, "", nil, nil, 401, "unauthorized")
	check("POST", checkPath, "", nil, plain, 403, "elevation_required")
	check("PUT", intervalPath, intervalBody, nil, plain, 403, "elevation_required")
	check("GET", settingsPath, "", nil, nil, 401, "unauthorized")
	check("POST", updatesPath+"/origins", `{}`, nil, plain, 404, "")
	if !strings.Contains(e.logs.String(), `"audit":"docker_update_check_start","user":"alex"`) ||
		!strings.Contains(e.logs.String(), `"outcome":"denied"`) {
		t.Errorf("denied not audited: %s", e.logs)
	}

	s := e.loginAs(t, "alex")
	h.set(202, `{"running":true}`)
	for _, path := range []string{checkPath} {
		check("POST", path, "", map[string]string{"X-CSRF-Token": ""}, s, 403, "forbidden")
		check("POST", path, "", map[string]string{"Origin": "https://evil.example"}, s, 403, "forbidden")
		check("POST", path, "", map[string]string{"Sec-Fetch-Site": "cross-site"}, s, 403, "forbidden")
	}
	check("POST", checkPath, "{}", nil, s, 400, "invalid_input")
	check("PUT", intervalPath, intervalBody, map[string]string{"Content-Type": "text/plain"}, s, 415, "unsupported_media_type")
	check("PUT", intervalPath, intervalBody, map[string]string{"X-CSRF-Token": ""}, s, 403, "forbidden")
	check("PUT", intervalPath, intervalBody, map[string]string{"Origin": "https://evil.example"}, s, 403, "forbidden")
	check("PUT", intervalPath, intervalBody, map[string]string{"Sec-Fetch-Site": "cross-site"}, s, 403, "forbidden")
	for _, body := range []string{`{"intervalHours":12,"x":1}`, intervalBody + `{}`, `{"intervalHours":"12"}`,
		intervalBody + strings.Repeat(" ", 2000)} {
		check("PUT", intervalPath, body, nil, s, 400, "invalid_input")
	}
	for _, body := range []string{`{}`, `{"intervalHours":5}`, `{"intervalHours":169}`} {
		check("PUT", intervalPath, body, nil, s, 422, "invalid_input")
	}
	if got := h.got(); len(got) != 0 {
		t.Fatalf("rejected requests reached the helper: %v", got)
	}

	check("POST", checkPath, "", nil, s, 202, "")
	h.set(200, settingsBody)
	check("PUT", intervalPath, intervalBody, nil, s, 200, "")
	if got := h.got(); len(got) != 1 || got[0] != "PUT /v1/settings/updates Bearer grant-alex "+intervalBody {
		t.Errorf("helper calls = %v", got)
	}
	if !strings.Contains(e.logs.String(), `"audit":"docker_settings_update"`) ||
		!strings.Contains(e.logs.String(), `"new_interval_hours":12`) {
		t.Errorf("change not audited: %s", e.logs)
	}
	w := e.do("GET", settingsPath, "", nil, s)
	if b := w.Body.String(); w.Code != 200 || strings.Contains(b, "secret") || strings.Contains(b, `"x"`) ||
		!strings.Contains(b, `"updateIntervalHours":12`) {
		t.Errorf("settings: %d %s", w.Code, b)
	}
	for name, body := range map[string]string{
		"interval": strings.Replace(settingsBody, `:12`, `:1`, 1),
		"source":   strings.Replace(settingsBody, `"ui"`, `"x"`, 1),
		"registry": strings.Replace(settingsBody, `"docker.io"`, `"<b>"`, 1),
		"reason":   strings.Replace(settingsBody, `"reason":""`, `"reason":"boom"`, 1),
	} {
		h.set(200, body)
		if w := e.do("GET", settingsPath, "", nil, s); w.Code != 500 || errCode(t, w) != "internal" {
			t.Errorf("%s: %d %.200s", name, w.Code, w.Body)
		}
	}
	h.set(404, "404 page not found")
	if w := e.do("GET", settingsPath, "", nil, s); w.Code != 200 || !strings.Contains(w.Body.String(), `"reason":"unavailable"`) {
		t.Errorf("settings from a helper without the route: %d %s", w.Code, w.Body)
	}
}

// CU-T-11: reading the list never extends the elevation.
func TestUpdateListDoesNotExtend(t *testing.T) {
	h := &updateHelper{status: 200, body: updateList}
	e := newPullEnv(t, h.ServeHTTP)
	s := e.loginAs(t, "alex")
	for range 4 {
		e.clock.add(4 * time.Minute)
		if w := e.do("GET", updatesPath, "", nil, s); w.Code != 200 {
			t.Fatalf("list: %d", w.Code)
		}
	}
	if w := e.do("POST", checkPath, "", nil, s); w.Code != 403 {
		t.Errorf("elevation after 16 minutes: %d %s", w.Code, w.Body)
	}
}

// CU-T-18: the answer is projected, anything outside the schema fails.
func TestUpdateProjection(t *testing.T) {
	h := &updateHelper{status: 200, body: updateList}
	e := newPullEnv(t, h.ServeHTTP)
	s := e.loginAs(t, "alex")
	w := e.do("GET", updatesPath, "", nil, s)
	b := w.Body.String()
	if w.Code != 200 || strings.Contains(b, "secret") || strings.Contains(b, "extra") || strings.Contains(b, "script") ||
		!strings.Contains(b, `"status":"update_available"`) || strings.Contains(b, "nextRunAt") {
		t.Errorf("list: %d %s", w.Code, b)
	}
	row := updateList[strings.Index(updateList, `{"id"`) : len(updateList)-2]
	replace := func(old, new string) string { return strings.Replace(updateList, old, new, 1) }
	for name, body := range map[string]string{
		"status":   replace(`"update_available"`, `"<b>"`),
		"code":     replace(`"code":""`, `"code":"raw registry text"`),
		"managed":  replace(`"managed":true`, `"managed":"x"`),
		"origin":   replace(`"origin":""`, `"origin":"consent"`),
		"hint":     replace(`"tag_moved"`, `"x"`),
		"id":       replace(`"id":"`+updateID, `"id":"abc`),
		"name":     replace(`"web"`, `"<img>"`),
		"stack":    replace(`"stack":""`, `"stack":"../x"`),
		"ref":      replace(`"docker.io/library/nginx:latest"`, `"a b"`),
		"digest":   replace(`"sha256:`+updateID, `"sha256:zz`),
		"reason":   replace(`"reason":""`, `"reason":"boom"`),
		"enabled":  replace(`"enabled":true`, `"enabled":false`),
		"too many": replace(row, strings.Repeat(row+",", 1024)+row),
		"too big":  replace(`"secret":"x"`, `"secret":"`+strings.Repeat("x", 1<<20)+`"`),
		"not json": "boom",
	} {
		h.set(200, body)
		if w := e.do("GET", updatesPath, "", nil, s); w.Code != 500 || errCode(t, w) != "internal" {
			t.Errorf("%s: %d %.200s", name, w.Code, w.Body)
		}
	}
}

func TestUpdateHelperErrors(t *testing.T) {
	h := &updateHelper{}
	e := newPullEnv(t, h.ServeHTTP)
	s := e.loginAs(t, "alex")
	tests := []struct {
		path   string
		status int
		body   string
		want   int
		code   string
	}{
		{checkPath, 422, `{"error":"update_check_disabled"}`, 422, "update_check_disabled"},
		{checkPath, 404, "404 page not found", 422, "update_check_disabled"},
		{checkPath, 429, `{"error":"rate_limited"}`, 429, "rate_limited"},
		{intervalPath, 422, `{"error":"invalid_input"}`, 422, "invalid_input"},
		{intervalPath, 409, `{"error":"origin_list_full"}`, 500, "internal"},
		{intervalPath, 503, `{"error":"docker_unavailable"}`, 503, "docker_unavailable"},
		{intervalPath, 500, `{"error":"internal"}`, 500, "internal"},
		{intervalPath, 418, `{"error":"<script>"}`, 500, "internal"},
	}
	for _, tt := range tests {
		h.set(tt.status, tt.body)
		method, body := "POST", ""
		if tt.path == intervalPath {
			method, body = "PUT", intervalBody
		}
		w := e.do(method, tt.path, body, nil, s)
		if w.Code != tt.want || (tt.code != "" && errCode(t, w) != tt.code) {
			t.Errorf("%s helper %d %s: %d %s", tt.path, tt.status, tt.body, w.Code, w.Body)
		}
		if tt.want == 429 && w.Header().Get("Retry-After") != "600" {
			t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
		}
	}

	h.set(503, `{"error":"docker_unavailable"}`)
	if w := e.do("GET", updatesPath, "", nil, s); w.Code != 503 || errCode(t, w) != "docker_unavailable" {
		t.Errorf("list without docker: %d %s", w.Code, w.Body)
	}
	h.set(404, "404 page not found")
	if w := e.do("GET", updatesPath, "", nil, s); w.Code != 200 || !strings.Contains(w.Body.String(), `"reason":"unavailable"`) {
		t.Errorf("list from a helper without the module: %d %s", w.Code, w.Body)
	}
	// A helper that lost the grant ends the web elevation too.
	h.set(403, "elevation required")
	if w := e.do("POST", checkPath, "", nil, s); w.Code != 403 || errCode(t, w) != "elevation_required" {
		t.Errorf("helper 403: %d %s", w.Code, w.Body)
	}
	h.set(202, `{"running":true}`)
	if w := e.do("POST", checkPath, "", nil, s); w.Code != 403 || len(h.got()) != 0 {
		t.Errorf("after a rejected grant: %d", w.Code)
	}
	e.srv.edit = helperapi.NewClient("/nonexistent/h.sock")
	if w := e.do("GET", updatesPath, "", nil, s); w.Code != 502 || errCode(t, w) != "helper_unavailable" {
		t.Errorf("helper down: %d %s", w.Code, w.Body)
	}
}

// CU-T-18: the container update routes keep the gates of the edit routes and
// forward only the typed projection and a fixed error vocabulary.
func TestContainerUpdateRoutes(t *testing.T) {
	id := "sha256:" + updateID
	preview200 := `{"confirmNonce":"` + testNonce + `","expiresAt":"2026-12-19T10:00:00Z","confirmName":"web","secret":"x",
"update":{"ref":"docker.io/library/nginx:latest","oldImageId":"` + id + `","tagImageId":"` + id + `","newImageId":"` + id + `",
"remoteDigest":"` + id + `","extra":"<script>"}}`
	h := &updateHelper{status: 200, body: preview200}
	e := newPullEnv(t, h.ServeHTTP)
	base := "/api/docker/containers/" + web1ID + "/update/"
	preview := `{"remoteDigest":"sha256:` + updateID + `","waitSeconds":30,"keepBackup":false}`
	apply := `{"confirmNonce":"abcdefghijklmnopqrstuv","confirmName":"web"}`
	do := func(path, body string, hdr map[string]string, s *session, want int, code string) string {
		t.Helper()
		w := e.do("POST", path, body, hdr, s)
		if w.Code != want || (code != "" && errCode(t, w) != code) {
			t.Errorf("%s: %d %s, want %d %s", path, w.Code, w.Body, want, code)
		}
		return w.Body.String()
	}
	plain := e.login(t)
	for path, body := range map[string]string{base + "preview": preview, base + "apply": apply} {
		do(path, body, nil, nil, 401, "unauthorized")
		do(path, body, nil, plain, 403, "elevation_required")
	}
	s := e.loginAs(t, "alex")
	for path, body := range map[string]string{base + "preview": preview, base + "apply": apply} {
		do(path, body, map[string]string{"X-CSRF-Token": ""}, s, 403, "forbidden")
		do(path, body, map[string]string{"Origin": "https://evil.example"}, s, 403, "forbidden")
		do(path, body, map[string]string{"Sec-Fetch-Site": "cross-site"}, s, 403, "forbidden")
		do(path, body, map[string]string{"Content-Type": "text/plain"}, s, 415, "unsupported_media_type")
		do(path, `{"x":1}`, nil, s, 400, "invalid_input")
		do(path, strings.Repeat(" ", 9000)+body, nil, s, 400, "invalid_input")
	}
	do("/api/docker/containers/no%20id/update/preview", preview, nil, s, 400, "")
	if got := h.got(); len(got) != 0 {
		t.Fatalf("rejected requests reached the helper: %v", got)
	}

	out := do(base+"preview", preview, nil, s, 200, "")
	if strings.Contains(out, "secret") || strings.Contains(out, "<script>") || !strings.Contains(out, `"ref":"docker.io/library/nginx:latest"`) {
		t.Errorf("projection: %s", out)
	}
	h.set(200, strings.Replace(preview200, `"confirmName":"web"`, `"confirmName":"<b>"`, 1))
	do(base+"preview", preview, nil, s, 502, "docker_error")
	h.set(202, `{"jobId":"abcdefghijklmnopqrstuv"}`)
	do(base+"apply", apply, nil, s, 202, "")
	if got := h.got(); len(got) != 1 || got[0] != "POST /v1/docker/containers/"+web1ID+"/update/apply Bearer grant-alex "+apply {
		t.Errorf("helper calls = %v", got)
	}

	for _, tc := range []struct {
		status     int
		body, want string
		code       string
		absent     string
	}{
		{422, `{"error":"update_check_disabled"}`, `"error":"update_check_disabled"`, "update_check_disabled", ""},
		{422, `{"error":"update_unsupported","status":"pinned"}`, `"status":"pinned"`, "update_unsupported", ""},
		{422, `{"error":"update_unsupported","status":"<b>"}`, "", "update_unsupported", "<b>"},
		{422, `{"error":"no_update"}`, "", "no_update", ""},
		{409, `{"error":"check_stale","code":"timeout"}`, `"code":"timeout"`, "check_stale", ""},
		{409, `{"error":"check_stale","code":"leak"}`, "", "check_stale", "leak"},
		{422, `{"error":"image_missing","pullRef":"docker.io/library/nginx@sha256:` + updateID + `"}`, `"pullRef":"docker.io/library/nginx@`, "image_missing", ""},
		{422, `{"error":"image_missing","pullRef":"a b;rm"}`, "", "image_missing", "pullRef"},
		{500, `{"error":"update_unsupported","message":"internal detail"}`, "", "", "internal detail"},
	} {
		h.set(tc.status, tc.body)
		want := tc.status
		if tc.code == "" {
			want = 502
		}
		out := do(base+"preview", preview, nil, s, want, tc.code)
		if !strings.Contains(out, tc.want) || tc.absent != "" && strings.Contains(out, tc.absent) {
			t.Errorf("%s -> %s", tc.body, out)
		}
	}
}
