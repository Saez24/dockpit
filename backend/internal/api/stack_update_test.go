package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const (
	stUpdRef  = "docker.io/library/postgres:16"
	stNewID   = "sha256:" + "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	stDigest  = "sha256:" + "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	stUpdBody = `{"updates":[{"ref":"` + stUpdRef + `","remoteDigest":"` + stDigest + `"}],"waitSeconds":30,"keepBackup":false}`
)

func validStackUpdatePreview() map[string]any {
	m := validStackPreview()
	db, app := svcAt(m, 0), svcAt(m, 1)
	db["action"], db["oldId"] = "unchanged", stOldID
	app["imageChanges"] = map[string]any{}
	m["networksCreated"], m["volumesCreated"], m["orphanedServices"], m["warnings"] = []any{}, []any{}, []any{}, []any{"shared_tag"}
	m["updates"] = []any{map[string]any{"ref": stUpdRef, "tagImageId": stImageID, "newImageId": stNewID, "remoteDigest": stDigest,
		"sharedTag": map[string]any{"containers": []any{"other"}, "stacks": []any{"web"}}, "secret": "SECRET_FIELD"}}
	return m
}

// CU-T-16/17: the stack update routes of dockpitd: newly serialised body,
// bearer, projection, audit, job kind and hints.
func TestStackUpdateRoutes(t *testing.T) {
	e := newStackEnv(t)
	preview, apply := stBase+"/update/preview", stBase+"/update/apply"
	e.fake.set("POST "+stHelper+"/update/preview", stackJSON(200, validStackUpdatePreview()))
	e.fake.set("POST "+stHelper+"/update/apply", stackJSON(202, map[string]any{"jobId": testJob}))

	w := e.do("POST", preview, " "+stUpdBody, nil, e.s)
	if w.Code != 200 || strings.Contains(w.Body.String(), "SECRET_FIELD") || !strings.Contains(w.Body.String(), `"updates"`) {
		t.Fatalf("preview = %d %s", w.Code, w.Body)
	}
	if call, body, bearer := e.fake.last(); call != "POST "+stHelper+"/update/preview" || body != stUpdBody || bearer != stGrant {
		t.Errorf("helper got %q %q %q", call, body, bearer)
	}
	if w = e.do("POST", apply, stConfirm, nil, e.s); w.Code != 202 {
		t.Fatalf("apply = %d %s", w.Code, w.Body)
	}
	if call, body, _ := e.fake.last(); call != "POST "+stHelper+"/update/apply" || body != stConfirm {
		t.Errorf("helper got %q %q", call, body)
	}
	for _, op := range []string{"preview", "apply_start"} {
		l := auditLines(t, e.logs, "docker_stack_update_"+op)
		if len(l) != 1 || l[0]["outcome"] != "success" || l[0]["kind"] != dockeredit.KindStackUpdate || l[0]["name"] != stName {
			t.Errorf("audit %s = %v", op, l)
		}
	}
	if strings.Contains(e.logs.String(), testNonce) {
		t.Error("nonce logged")
	}

	e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(200, mutate(validStackJob, func(m map[string]any) {
		m["kind"], m["outcome"], m["phase"] = "stack_update", "rolled_back", "rolling_back"
		m["hints"], m["message"] = []any{"tag_moved_externally"}, dockeredit.StackJobMessages()[3]
	})()))
	if w = e.do("GET", stJobPath, "", nil, e.s); w.Code != 200 || !strings.Contains(w.Body.String(), `"hints":["tag_moved_externally"]`) {
		t.Fatalf("job = %d %s", w.Code, w.Body)
	}
	if l := auditLines(t, e.logs, "docker_stack_update_apply_end"); len(l) != 1 || !slices.Equal(anyStrings(l[0]["hints"]), []string{"tag_moved_externally"}) {
		t.Errorf("apply_end = %v", l)
	}
	e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(200, mutate(validStackJob, func(m map[string]any) {
		m["kind"], m["hints"] = "stack_update", []any{"<script>"}
	})()))
	if w = e.do("GET", stJobPath, "", nil, e.s); w.Code != 502 {
		t.Errorf("unknown hint = %d %s", w.Code, w.Body)
	}

	before := e.fake.callCount()
	for name, tt := range map[string]struct {
		path, body string
		hdr        map[string]string
		status     int
	}{
		"csrf":          {preview, stUpdBody, map[string]string{"X-CSRF-Token": ""}, 403},
		"origin":        {apply, stConfirm, map[string]string{"Origin": "https://evil.example"}, 403},
		"cross site":    {preview, stUpdBody, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		"content type":  {preview, stUpdBody, map[string]string{"Content-Type": "text/plain"}, 415},
		"unknown field": {preview, `{"updates":[],"x":1}`, nil, 400},
		"no updates":    {preview, `{"updates":[],"waitSeconds":30}`, nil, 400},
		"short ref":     {preview, strings.Replace(stUpdBody, stUpdRef, "postgres:16", 1), nil, 400},
		"oversize":      {preview, stUpdBody + strings.Repeat(" ", dockeredit.MaxStackUpdatePreviewBody), nil, 400},
		"apply body":    {apply, `{"confirmNonce":"x","confirmName":"media"}`, nil, 400},
	} {
		if w := e.do("POST", tt.path, tt.body, tt.hdr, e.s); w.Code != tt.status {
			t.Errorf("%s = %d %s, want %d", name, w.Code, w.Body, tt.status)
		}
	}
	if e.fake.callCount() != before {
		t.Errorf("rejected requests reached the helper")
	}
	e.clock.add(16 * 60 * 1e9)
	s := e.s
	if w := e.do("POST", apply, stConfirm, nil, s); w.Code == 202 || e.fake.callCount() != before {
		t.Errorf("apply without elevation = %d %s", w.Code, w.Body)
	}
}

// Container-update spec §7.2: the update preview is projected strictly and
// the codes of §7.3 keep their fixed form.
func TestStackUpdateProjectionAndErrors(t *testing.T) {
	e := newStackEnv(t)
	upd := func(m map[string]any) map[string]any { return m["updates"].([]any)[0].(map[string]any) }
	key := "POST " + stHelper + "/update/preview"
	for name, edit := range map[string]func(m map[string]any){
		"no updates":       func(m map[string]any) { delete(m, "updates") },
		"other ref":        func(m map[string]any) { upd(m)["ref"] = "docker.io/library/nginx:latest" },
		"other digest":     func(m map[string]any) { upd(m)["remoteDigest"] = stNewID },
		"tag id":           func(m map[string]any) { upd(m)["tagImageId"] = "latest" },
		"new id":           func(m map[string]any) { upd(m)["newImageId"] = "" },
		"shared stack":     func(m map[string]any) { upd(m)["sharedTag"].(map[string]any)["stacks"] = []any{"../x"} },
		"create action":    func(m map[string]any) { svcAt(m, 0)["action"] = "create" },
		"missing changes":  func(m map[string]any) { delete(svcAt(m, 1), "imageChanges") },
		"network creation": func(m map[string]any) { m["networksCreated"] = validStackPreview()["networksCreated"] },
		"volume creation":  func(m map[string]any) { m["volumesCreated"] = []any{"x"} },
		"warning":          func(m map[string]any) { m["warnings"] = []any{"evil"} },
		"service warning":  func(m map[string]any) { svcAt(m, 1)["warnings"] = []any{"evil"} },
		"keepBackup":       func(m map[string]any) { m["keepBackup"] = true },
		"other stack":      func(m map[string]any) { m["stack"] = "other" },
	} {
		e.fake.set(key, stackJSON(200, mutate(validStackUpdatePreview, edit)()))
		if w := e.do("POST", stBase+"/update/preview", stUpdBody, nil, e.s); w.Code != 502 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	// A deployment preview never carries update fields.
	e.fake.set("POST "+stHelper+"/preview", stackJSON(200, validStackUpdatePreview()))
	if w := e.do("POST", stBase+"/preview", stPreviewB, nil, e.s); w.Code != 502 {
		t.Errorf("stack preview with updates: %d %s", w.Code, w.Body)
	}

	for name, tt := range map[string]struct {
		status int
		body   map[string]any
		want   int
		answer string
	}{
		"disabled":     {422, map[string]any{"error": "update_check_disabled"}, 422, `{"error":"update_check_disabled"}`},
		"unsupported":  {422, map[string]any{"error": "update_unsupported", "status": "unknown"}, 422, `{"error":"update_unsupported","status":"unknown"}`},
		"no update":    {422, map[string]any{"error": "no_update"}, 422, `{"error":"no_update"}`},
		"stale":        {409, map[string]any{"error": "check_stale", "code": "timeout"}, 409, `{"error":"check_stale","code":"timeout"}`},
		"out of sync":  {409, map[string]any{"error": "stack_out_of_sync"}, 409, `{"error":"stack_out_of_sync"}`},
		"raw status":   {422, map[string]any{"error": "update_unsupported", "status": "<b>"}, 422, `{"error":"update_unsupported"}`},
		"raw code":     {409, map[string]any{"error": "check_stale", "code": "registry said x"}, 409, `{"error":"check_stale"}`},
		"wrong status": {500, map[string]any{"error": "no_update"}, 502, `{"error":"docker_error"}`},
	} {
		e.fake.set(key, stackJSON(tt.status, tt.body))
		w := e.do("POST", stBase+"/update/preview", stUpdBody, nil, e.s)
		if w.Code != tt.want || strings.TrimSpace(w.Body.String()) != tt.answer {
			t.Errorf("%s: %d %s, want %d %s", name, w.Code, w.Body, tt.want, tt.answer)
		}
	}
}
