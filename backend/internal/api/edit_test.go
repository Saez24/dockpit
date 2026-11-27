package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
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

// TestEditAuditAdjustmentPaths checks S-2: preview and apply_start record
// the adjustment paths, bounded, and never any adjustment value.
func TestEditAuditAdjustmentPaths(t *testing.T) {
	adjustments := `"adjustments":[` +
		`{"path":"devices[/dev/dri/renderD128].permissions","old":"VAL_OLD_PLAIN","new":"VAL_NEW_PLAIN","sensitive":false},` +
		`{"path":"env.TOKEN","old":"SECRET_OLD","new":"SECRET_NEW","sensitive":true},` +
		`{"path":"env.TOKEN","old":"SECRET_OLD2","new":"SECRET_NEW2","sensitive":true}]`
	previewResult := `{"confirmNonce":"` + testNonce + `","confirmName":"web-1","changes":[],` + adjustments + `}`
	many := make([]string, 0, dockeredit.MaxAuditAdjustments+3)
	for i := range dockeredit.MaxAuditAdjustments + 3 {
		many = append(many, fmt.Sprintf("devices[/dev/d%d].permissions", i))
	}
	forged := "devices[/dev/x\n{\"audit\":\"forged\"}].permissions"
	manyJSON, err := json.Marshal(append([]string{forged, forged}, many...))
	if err != nil {
		t.Fatal(err)
	}
	both := []string{"devices[/dev/dri/renderD128].permissions", "env.TOKEN"}
	tests := []struct {
		name, path, body, response, event string
		status                            int
		want                              []string
		wantDropped                       float64
	}{
		{
			name: "preview from helper audit", path: editPath + "/preview", body: `{"spec":{}}`, status: 200, event: "docker_edit_preview",
			response: `{"result":` + previewResult + `,"audit":{"Outcome":"success","AdjustmentPaths":["devices[/dev/dri/renderD128].permissions","env.TOKEN"]}}`,
			want:     both,
		},
		{
			name: "preview without helper audit", path: editPath + "/preview", body: `{"spec":{}}`, status: 200, event: "docker_edit_preview",
			response: previewResult, want: both,
		},
		{
			name: "apply from helper audit", path: editPath + "/apply", body: `{"confirmNonce":"` + testNonce + `","confirmName":"web-1"}`, status: 202, event: "docker_edit_apply_start",
			response: `{"result":{"jobId":"` + testJob + `"},"audit":{"Outcome":"success","JobID":"` + testJob + `","AdjustmentPaths":["env.TOKEN"]}}`,
			want:     []string{"env.TOKEN"},
		},
		{
			name: "helper paths bounded and deduplicated", path: editPath + "/preview", body: `{"spec":{}}`, status: 200, event: "docker_edit_preview",
			response: `{"result":` + previewResult + `,"audit":{"Outcome":"success","AdjustmentsDropped":2,"AdjustmentPaths":` + string(manyJSON) + `}}`,
			want:     append([]string{forged}, many[:dockeredit.MaxAuditAdjustments-1]...), wantDropped: 2 + 4,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, fakeSetup{})
			var logs bytes.Buffer
			e.srv.log = slog.New(slog.DiscardHandler)
			e.srv.audit = audit.New(&logs)
			e.srv.edit = helperapi.NewClient(editTestSocket(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.response)
			}))
			e.h = e.srv.Handler()
			s := e.login(t)
			if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
				t.Fatalf("elevate: %d %s", w.Code, w.Body)
			}
			if w := e.do("POST", tt.path, tt.body, nil, s); w.Code != tt.status {
				t.Fatalf("POST %s: %d %s", tt.path, w.Code, w.Body)
			}
			var found int
			for line := range strings.Lines(logs.String()) {
				var rec map[string]any
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					t.Fatalf("audit line is not one JSON object: %q", line)
				}
				if rec["audit"] == "forged" {
					t.Fatal("adjustment path injected an audit record")
				}
				if rec["audit"] != tt.event {
					continue
				}
				found++
				var got []string
				raw, _ := rec["adjustment_paths"].([]any)
				for _, p := range raw {
					s, _ := p.(string)
					got = append(got, s)
				}
				if !slices.Equal(got, tt.want) || rec["adjustments_dropped"] != tt.wantDropped {
					t.Errorf("%s adjustment_paths = %q (dropped %v), want %q (dropped %v)", tt.event, got, rec["adjustments_dropped"], tt.want, tt.wantDropped)
				}
			}
			if found != 1 {
				t.Fatalf("%s audit records = %d, want 1", tt.event, found)
			}
			for _, value := range []string{"VAL_OLD_PLAIN", "VAL_NEW_PLAIN", "SECRET_OLD", "SECRET_NEW"} {
				if strings.Contains(logs.String(), value) {
					t.Errorf("adjustment value %q in audit log", value)
				}
			}
		})
	}
}

// TestEditAuditBoundsHelperLists checks A2: dockpitd bounds Paths, Values
// and Codes received from the helper again, keeps values only for kept,
// uncut paths and saturates the helper's counters (A2, A3).
func TestEditAuditBoundsHelperLists(t *testing.T) {
	paths := make([]string, 0, dockeredit.MaxAuditPaths+2)
	for i := range dockeredit.MaxAuditPaths + 2 {
		paths = append(paths, fmt.Sprintf("ports[%d/tcp]", i))
	}
	longPath := "mounts[/" + strings.Repeat("a", 2048) + "]"
	codes := make([]string, 0, dockeredit.MaxAuditCodes+1)
	for i := range dockeredit.MaxAuditCodes + 1 {
		codes = append(codes, fmt.Sprintf("code_%d", i))
	}
	helperAudit := map[string]any{
		"Outcome": "invalid",
		"Paths":   append([]string{longPath, "env.TOKEN"}, paths...),
		"Values": map[string][2]string{
			longPath:                          {"LONG_OLD", "LONG_NEW"},
			"env.TOKEN":                       {"SECRET_OLD", "SECRET_NEW"},
			paths[0]:                          {"", "8080"},
			paths[dockeredit.MaxAuditPaths+1]: {"", "DROPPED_VALUE"},
			"user":                            {"0", "NOT_A_PATH"},
		},
		"Codes":         append(append([]string{}, codes...), codes[0], strings.Repeat("x", 500)),
		"PathsDropped":  int64(1) << 40,
		"CodesDropped":  -3,
		"ValuesDropped": 3,
	}
	auditJSON, err := json.Marshal(helperAudit)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, fakeSetup{})
	var logs bytes.Buffer
	e.srv.log = slog.New(slog.DiscardHandler)
	e.srv.audit = audit.New(&logs)
	e.srv.edit = helperapi.NewClient(editTestSocket(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(422)
		io.WriteString(w, `{"result":{"error":"invalid_input"},"audit":`+string(auditJSON)+`}`)
	}))
	e.h = e.srv.Handler()
	s := e.login(t)
	if w := e.do("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s); w.Code != 200 {
		t.Fatalf("elevate: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", editPath+"/preview", `{"spec":{}}`, nil, s); w.Code != 422 {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	var rec struct {
		Audit        string               `json:"audit"`
		Paths        []string             `json:"paths"`
		PathsDropped int                  `json:"paths_dropped"`
		Values       map[string][2]string `json:"values"`
		Codes        []string             `json:"codes"`
		CodesDropped int                  `json:"codes_dropped"`
		// ValuesDropped is a pointer: the line omits the key when zero.
		ValuesDropped *int `json:"values_dropped"`
		Truncated     bool `json:"truncated"`
	}
	var found int
	for line := range strings.Lines(logs.String()) {
		if !strings.Contains(line, `"docker_edit_preview"`) {
			continue
		}
		found++
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("audit line: %v", err)
		}
	}
	if found != 1 {
		t.Fatalf("preview audit records = %d, want 1", found)
	}
	if len(rec.Paths) != dockeredit.MaxAuditPaths || len(rec.Paths[0]) != 1024 || rec.Paths[1] != "env.TOKEN" {
		t.Errorf("paths = %d entries (first %d bytes), want %d starting with the cut path", len(rec.Paths), len(rec.Paths[0]), dockeredit.MaxAuditPaths)
	}
	// 260 distinct paths, 256 kept: the 4 dropped do not raise the
	// saturated 1<<20 any further.
	if rec.PathsDropped != 1<<20 {
		t.Errorf("paths_dropped = %d, want %d", rec.PathsDropped, 1<<20)
	}
	if rec.Truncated {
		t.Error("truncated = true, want false for an event within the size limit")
	}
	if want := map[string][2]string{paths[0]: {"", "8080"}}; !reflect.DeepEqual(rec.Values, want) {
		t.Errorf("values = %v, want %v", rec.Values, want)
	}
	if len(rec.Codes) != dockeredit.MaxAuditCodes || rec.Codes[0] != codes[0] {
		t.Errorf("codes = %d entries, want %d", len(rec.Codes), dockeredit.MaxAuditCodes)
	}
	// code_128 and the long code are left out; the negative count clamps to 0.
	if rec.CodesDropped != 2 {
		t.Errorf("codes_dropped = %d, want 2", rec.CodesDropped)
	}
	// 3 received plus the values of the cut long path and of the path
	// beyond the limit; the sensitive and the non-path value do not count.
	if rec.ValuesDropped == nil || *rec.ValuesDropped != 5 {
		t.Errorf("values_dropped = %v, want 5", rec.ValuesDropped)
	}
	for _, v := range []string{"LONG_OLD", "SECRET_OLD", "SECRET_NEW", "DROPPED_VALUE", "NOT_A_PATH"} {
		if strings.Contains(logs.String(), v) {
			t.Errorf("value %q in audit log", v)
		}
	}
}

// TestSetEditAuditCopiesCounters checks that the helper's counters,
// ValuesDropped included (A3-2), reach the web event.
func TestSetEditAuditCopiesCounters(t *testing.T) {
	details := &dockeredit.AuditEvent{
		Outcome: "success", PathsDropped: 1, CodesDropped: 2, AdjustmentsDropped: 3, ValuesDropped: 4, Truncated: true,
	}
	ev := dockeredit.AuditEvent{Operation: "preview", User: "admin"}
	setEditAudit(&ev, details)
	if ev.PathsDropped != 1 || ev.CodesDropped != 2 || ev.AdjustmentsDropped != 3 || ev.ValuesDropped != 4 || !ev.Truncated {
		t.Errorf("setEditAudit counters = %d/%d/%d/%d truncated %v, want 1/2/3/4 true",
			ev.PathsDropped, ev.CodesDropped, ev.AdjustmentsDropped, ev.ValuesDropped, ev.Truncated)
	}
	if ev.User != "admin" || ev.Operation != "preview" {
		t.Errorf("setEditAudit changed the web actor: %q %q", ev.User, ev.Operation)
	}
}

// TestEditFailureCodes checks A3-6: violation codes are added to the
// event once each, in first-seen order after the codes it already has,
// while the response keeps every violation.
func TestEditFailureCodes(t *testing.T) {
	v := func(codes ...string) []dockeredit.Violation {
		out := make([]dockeredit.Violation, 0, len(codes))
		for _, c := range codes {
			out = append(out, dockeredit.Violation{Code: c, Path: "p." + c})
		}
		return out
	}
	tests := []struct {
		name       string
		have       []string
		violations []dockeredit.Violation
		want       []string
	}{
		{"none", nil, nil, nil},
		{"duplicates collapsed", nil, v("b", "a", "b", "c", "a"), []string{"b", "a", "c"}},
		{"existing codes kept first", []string{"a", "x"}, v("c", "a", "x", "c"), []string{"a", "x", "c"}},
		{"duplicates already present stay", []string{"a", "a"}, v("a", "b"), []string{"a", "a", "b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{log: slog.New(slog.DiscardHandler)}
			ev := &dockeredit.AuditEvent{Operation: "preview", Codes: slices.Clone(tt.have)}
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", editPath+"/preview", nil)
			s.editFailure(w, r, ev, &helperapi.EditFailure{Status: 422, Code: "policy_violation", Violations: tt.violations})
			if !slices.Equal(ev.Codes, tt.want) {
				t.Errorf("codes = %q, want %q", ev.Codes, tt.want)
			}
			var body struct {
				Violations []dockeredit.Violation `json:"violations"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("body %s: %v", w.Body, err)
			}
			if len(body.Violations) != len(tt.violations) {
				t.Errorf("response violations = %d, want %d", len(body.Violations), len(tt.violations))
			}
			for i := range min(len(body.Violations), len(tt.violations)) {
				if body.Violations[i].Code != tt.violations[i].Code || body.Violations[i].Path != tt.violations[i].Path {
					t.Errorf("violation %d = %+v, want %+v", i, body.Violations[i], tt.violations[i])
				}
			}
		})
	}
}
