package api

import (
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/compose"
)

// Registry spec §6.2: dockpitd forwards acknowledged, projects changes and
// passes ack_required on.
func TestContainerUpdateAck(t *testing.T) {
	id := "sha256:" + updateID
	preview200 := func(warnings, impact string) string {
		return `{"confirmNonce":"` + testNonce + `","expiresAt":"2026-12-19T10:00:00Z","confirmName":"web",
"warnings":` + warnings + `,"impact":` + impact + `,
"update":{"ref":"docker.io/library/nginx:latest","oldImageId":"` + id + `","tagImageId":"` + id + `","newImageId":"` + id + `",
"remoteDigest":"` + id + `"}}`
	}
	const warned = `["writable_layer"]`
	h := &updateHelper{status: 200, body: preview200(warned, `{"changes":{"paths":["/etc/own"],"total":3,"complete":true}}`)}
	e := newPullEnv(t, h.ServeHTTP)
	s := e.loginAs(t, "alex")
	base := "/api/docker/containers/" + web1ID + "/update/"
	preview := `{"remoteDigest":"sha256:` + updateID + `","waitSeconds":30,"keepBackup":false}`
	w := e.do("POST", base+"preview", preview, nil, s)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"changes":{"paths":["/etc/own"],"total":3,"complete":true}`) {
		t.Errorf("preview = %d %s", w.Code, w.Body)
	}
	if strings.Contains(e.logs.String(), "/etc/own") {
		t.Error("changed path logged")
	}
	for name, body := range map[string]string{
		"changes without warning": preview200(`[]`, `{"changes":{"paths":[],"total":0,"complete":false}}`),
		"warning without changes": preview200(warned, `{}`),
		"control character":       preview200(warned, `{"changes":{"paths":["/a\nb"],"total":1,"complete":true}}`),
		"bidi character":          preview200(warned, `{"changes":{"paths":["/a\u202eb"],"total":1,"complete":true}}`),
		"too long":                preview200(warned, `{"changes":{"paths":["/`+strings.Repeat("a", 200)+`"],"total":1,"complete":true}}`),
		"too many":                preview200(warned, `{"changes":{"paths":[`+strings.Repeat(`"/a",`, 50)+`"/a"],"total":51,"complete":true}}`),
		"null paths":              preview200(warned, `{"changes":{"total":0,"complete":false}}`),
	} {
		h.set(200, body)
		if w := e.do("POST", base+"preview", preview, nil, s); w.Code != 502 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	h.got()

	apply := `{"confirmNonce":"abcdefghijklmnopqrstuv","acknowledged":["writable_layer"]}`
	h.set(202, `{"jobId":"abcdefghijklmnopqrstuv"}`)
	if w := e.do("POST", base+"apply", apply, nil, s); w.Code != 202 {
		t.Errorf("apply = %d %s", w.Code, w.Body)
	}
	if got := h.got(); len(got) != 1 || !strings.HasSuffix(got[0], " "+apply) {
		t.Errorf("helper calls = %v", got)
	}
	h.set(409, `{"error":"ack_required"}`)
	if w := e.do("POST", base+"apply", apply, nil, s); w.Code != 409 || errCode(t, w) != "ack_required" {
		t.Errorf("ack_required = %d %s", w.Code, w.Body)
	}
}

func TestStackUpdateAckRoutes(t *testing.T) {
	e := newStackEnv(t)
	key := "POST " + stHelper + "/update/preview"
	warn := func(m map[string]any, changes any) {
		app := svcAt(m, 1)
		app["warnings"] = []any{"writable_layer"}
		if changes != nil {
			app["impact"].(map[string]any)["changes"] = changes
		}
	}
	good := map[string]any{"paths": []any{"/etc/own"}, "total": 2, "complete": true}
	e.fake.set(key, stackJSON(200, mutate(validStackUpdatePreview, func(m map[string]any) { warn(m, good) })()))
	w := e.do("POST", stBase+"/update/preview", stUpdBody, nil, e.s)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"/etc/own"`) {
		t.Fatalf("preview = %d %s", w.Code, w.Body)
	}
	if strings.Contains(e.logs.String(), "/etc/own") {
		t.Error("changed path logged")
	}
	for name, edit := range map[string]func(m map[string]any){
		"warning without changes": func(m map[string]any) { warn(m, nil) },
		"changes without warning": func(m map[string]any) { svcAt(m, 1)["impact"].(map[string]any)["changes"] = good },
		"bad path": func(m map[string]any) {
			warn(m, map[string]any{"paths": []any{"a\tb"}, "total": 1, "complete": true})
		},
		"warned unchanged service": func(m map[string]any) { svcAt(m, 0)["warnings"] = []any{"writable_layer"} },
	} {
		e.fake.set(key, stackJSON(200, mutate(validStackUpdatePreview, edit)()))
		if w := e.do("POST", stBase+"/update/preview", stUpdBody, nil, e.s); w.Code != 502 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}

	apply := `{"confirmNonce":"` + testNonce + `","acknowledged":["writable_layer"]}`
	e.fake.set("POST "+stHelper+"/update/apply", stackJSON(409, map[string]any{"error": "ack_required"}))
	w = e.do("POST", stBase+"/update/apply", apply, nil, e.s)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"ack_required"`) {
		t.Errorf("ack_required = %d %s", w.Code, w.Body)
	}
	if _, body, _ := e.fake.last(); body != apply {
		t.Errorf("helper got %q", body)
	}
}

func TestComposeWritableLayerProjection(t *testing.T) {
	e := newStackEnv(t)
	answer := func(code string, changes any) map[string]any {
		m := validComposeCheck()
		w := map[string]any{"code": code, "level": "high", "service": "app", "value": "x", "new": true}
		if changes != nil {
			w["changes"] = changes
		}
		m["warnings"], m["needsAck"] = []any{w}, []any{compose.AckWritableLayer}
		return m
	}
	body := `{"source":"file","revision":"` + composeRev + `"}`
	good := map[string]any{"paths": []any{"/etc/own"}, "total": 1, "complete": true}
	for name, tt := range map[string]struct {
		answer map[string]any
		want   int
	}{
		"valid":           {answer("writable_layer", good), 200},
		"without changes": {answer("writable_layer", nil), 502},
		"other code":      {answer("privileged", good), 502},
		"bad path": {answer("writable_layer",
			map[string]any{"paths": []any{"/a\u202e"}, "total": 1, "complete": true}), 502},
	} {
		e.logs.Reset()
		e.fake.set("POST "+composeHlp+"/web/check", stackJSON(200, tt.answer))
		w := e.do("POST", composeBase+"/web/check", body, nil, e.s)
		if w.Code != tt.want {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
		if strings.Contains(e.logs.String(), "/etc/own") {
			t.Errorf("%s: changed path logged", name)
		}
	}
}
