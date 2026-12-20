package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func validStackRemovePreview() map[string]any {
	id := strings.Repeat("a", 64)
	return map[string]any{
		"name": stName, "deleteVolumes": true,
		"containers": []any{map[string]any{"service": "app", "name": "media-app-1", "class": "dockpit", "state": "running",
			"stopTimeout": 10, "secret": "SECRET_FIELD"}},
		"networks": []any{map[string]any{"name": "media_default", "remove": true, "reason": ""}},
		"volumes":  []any{map[string]any{"name": "media_data", "remove": false, "reason": "in_use"}},
		"warnings": []any{"container_data_lost"},
		"calls": []any{"POST /v1.44/containers/" + id + "/stop?t=10", "DELETE /v1.44/containers/" + id + "?force=false&v=false",
			"DELETE /v1.44/networks/" + id},
		"estimatedSeconds": 85, "confirmNonce": testNonce, "expiresAt": "2026-12-20T12:00:00Z",
	}
}

func validStackRemoveJob() map[string]any {
	m := validStackJob()
	m["kind"], m["phase"], m["outcome"], m["services"] = "stack_remove", "committed", "removed", []any{}
	m["currentService"], m["step"], m["code"], m["notes"] = "", "", "", []any{"volume_kept"}
	m["message"] = "Stack wurde entfernt."
	m["objects"] = []any{
		map[string]any{"kind": "container", "name": "media-app-1", "result": "removed"},
		map[string]any{"kind": "volume", "name": "media_data", "result": "kept"},
	}
	return m
}

// The removal routes of dockpitd: newly serialised body, projection, audit
// per object and remove_end instead of apply_end.
func TestStackRemoveRoutes(t *testing.T) {
	e := newStackEnv(t)
	preview, remove := stBase+"/remove/preview", stBase+"/remove"
	e.fake.set("POST "+stHelper+"/remove/preview", stackJSON(200, validStackRemovePreview()))
	e.fake.set("POST "+stHelper+"/remove", stackJSON(202, map[string]any{"jobId": testJob}))

	w := e.do("POST", preview, ` {"deleteVolumes":true}`, nil, e.s)
	if w.Code != 200 || strings.Contains(w.Body.String(), "SECRET_FIELD") {
		t.Fatalf("preview = %d %s", w.Code, w.Body)
	}
	if call, body, bearer := e.fake.last(); call != "POST "+stHelper+"/remove/preview" || body != `{"deleteVolumes":true}` || bearer != stGrant {
		t.Errorf("helper got %q %q %q", call, body, bearer)
	}
	if w = e.do("POST", remove, stConfirm, nil, e.s); w.Code != 202 {
		t.Fatalf("remove = %d %s", w.Code, w.Body)
	}
	for _, op := range []string{"preview", "start"} {
		l := auditLines(t, e.logs, "docker_stack_remove_"+op)
		if len(l) != 1 || l[0]["outcome"] != "success" || l[0]["kind"] != dockeredit.KindStackRemove || l[0]["name"] != stName {
			t.Errorf("audit %s = %v", op, l)
		}
	}
	if strings.Contains(e.logs.String(), testNonce) {
		t.Error("nonce logged")
	}

	e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(200, validStackRemoveJob()))
	if w = e.do("GET", stJobPath, "", nil, e.s); w.Code != 200 || !strings.Contains(w.Body.String(), `"objects"`) {
		t.Fatalf("job = %d %s", w.Code, w.Body)
	}
	l := auditLines(t, e.logs, "docker_stack_remove_end")
	if len(l) != 1 || l[0]["outcome"] != "removed" ||
		!slices.Equal(anyStrings(l[0]["paths"]), []string{"containers.media-app-1", "volumes.media_data"}) {
		t.Errorf("remove_end = %v", l)
	}
	if l := auditLines(t, e.logs, "docker_stack_apply_end"); len(l) != 0 {
		t.Errorf("apply_end = %v", l)
	}

	before := e.fake.callCount()
	for name, tt := range map[string]struct {
		path, body string
		hdr        map[string]string
		status     int
	}{
		"csrf":          {remove, stConfirm, map[string]string{"X-CSRF-Token": ""}, 403},
		"origin":        {preview, `{"deleteVolumes":true}`, map[string]string{"Origin": "https://evil.example"}, 403},
		"cross site":    {remove, stConfirm, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		"content type":  {preview, `{"deleteVolumes":true}`, map[string]string{"Content-Type": "text/plain"}, 415},
		"unknown field": {preview, `{"deleteVolumes":true,"force":true}`, nil, 400},
		"missing field": {preview, `{}`, nil, 400},
		"oversize":      {preview, `{"deleteVolumes":true}` + strings.Repeat(" ", dockeredit.MaxStackRemoveBody), nil, 400},
		"remove body":   {remove, `{"confirmNonce":"x","confirmName":"media"}`, nil, 400},
	} {
		if w := e.do("POST", tt.path, tt.body, tt.hdr, e.s); w.Code != tt.status {
			t.Errorf("%s = %d %s, want %d", name, w.Code, w.Body, tt.status)
		}
	}
	if e.fake.callCount() != before {
		t.Errorf("rejected requests reached the helper")
	}
	e.clock.add(16 * 60 * 1e9)
	if w := e.do("POST", remove, stConfirm, nil, e.s); w.Code == 202 || e.fake.callCount() != before {
		t.Errorf("remove without elevation = %d %s", w.Code, w.Body)
	}
}

// Every unknown value of the helper's answers is 502.
func TestStackRemoveProjection(t *testing.T) {
	e := newStackEnv(t)
	first := func(m map[string]any, key string) map[string]any { return m[key].([]any)[0].(map[string]any) }
	key := "POST " + stHelper + "/remove/preview"
	for name, edit := range map[string]func(m map[string]any){
		"other stack":    func(m map[string]any) { m["name"] = "other" },
		"deleteVolumes":  func(m map[string]any) { m["deleteVolumes"] = false },
		"container name": func(m map[string]any) { first(m, "containers")["name"] = "../x" },
		"class":          func(m map[string]any) { first(m, "containers")["class"] = "evil" },
		"state":          func(m map[string]any) { first(m, "containers")["state"] = "<b>" },
		"volume name":    func(m map[string]any) { first(m, "volumes")["name"] = "/etc" },
		"reason":         func(m map[string]any) { first(m, "volumes")["reason"] = "evil" },
		"warning":        func(m map[string]any) { m["warnings"] = []any{"evil"} },
		"force":          func(m map[string]any) { m["calls"] = []any{"DELETE /v1.44/volumes/media_data?force=true"} },
		"prune":          func(m map[string]any) { m["calls"] = []any{"POST /v1.44/volumes/prune"} },
		"unchecked":      func(m map[string]any) { m["uncheckedStacks"] = []any{"../x"} },
	} {
		e.fake.set(key, stackJSON(200, mutate(validStackRemovePreview, edit)()))
		if w := e.do("POST", stBase+"/remove/preview", `{"deleteVolumes":true}`, nil, e.s); w.Code != 502 {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
	for name, edit := range map[string]func(m map[string]any){
		"result":      func(m map[string]any) { first(m, "objects")["result"] = "evil" },
		"object kind": func(m map[string]any) { first(m, "objects")["kind"] = "image" },
		"object name": func(m map[string]any) { first(m, "objects")["name"] = "a b" },
		"other kind":  func(m map[string]any) { m["kind"] = "stack" },
	} {
		e.fake.set("GET /v1/docker/stack-jobs/"+testJob, stackJSON(200, mutate(validStackRemoveJob, edit)()))
		if w := e.do("GET", stJobPath, "", nil, e.s); w.Code != 502 {
			t.Errorf("job %s = %d %s", name, w.Code, w.Body)
		}
	}
}
