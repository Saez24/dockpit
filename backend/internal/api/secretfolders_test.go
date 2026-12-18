package api

import (
	"net/http"
	"strings"
	"testing"
)

const (
	folderBase = "/api/docker/stack-folders"
	folderHlp  = "/v1/docker/stack-folders"
	folderID   = "0123456789abcdef"
)

func validFolderList() map[string]any {
	return map[string]any{"enabled": true, "changesUnavailable": true, "home": "/home/alex", "interrupted": []any{},
		"secretField": "SECRET_FIELD",
		"folders": []any{map[string]any{"id": folderID, "owner": "alex", "ownerUid": 1000, "own": true,
			"path": "compose/secrets", "source": "ui", "state": "active", "codes": []any{}}}}
}

func validFolderPreview() map[string]any {
	return map[string]any{"path": "compose/secrets", "changesUnavailable": true, "findings": []any{}, "changes": []any{},
		"commands": []any{"# secret-roots.json: /home/alex/compose/secrets"}, "warnings": []any{}, "releasable": true,
		"confirmNonce": testNonce, "expiresAt": "2026-12-18T10:02:00Z"}
}

// The public folder routes: CSRF, elevation, forwarding and projection.
func TestFolderRoutes(t *testing.T) {
	e := newStackEnv(t)
	e.fake.set("GET "+folderHlp, stackJSON(200, validFolderList()))
	e.fake.set("POST "+folderHlp+"/preview", stackJSON(200, validFolderPreview()))
	e.fake.set("POST "+folderHlp+"/apply", stackJSON(200, map[string]any{"applied": []any{}, "undoCommands": []any{},
		"warnings": []any{}, "folder": validFolderList()["folders"].([]any)[0]}))
	e.fake.set("POST "+folderHlp+"/"+folderID+"/revoke/preview", stackJSON(200, map[string]any{"id": folderID,
		"owner": "bob", "ownerUid": 1001, "path": "a", "confirmName": "a", "confirmNonce": testNonce,
		"createdAt": "2026-12-18T10:00:00Z", "expiresAt": "2026-12-18T10:02:00Z"}))
	e.fake.set("POST "+folderHlp+"/"+folderID+"/revoke", stackRaw(204, "", ""))
	confirm := `{"confirmNonce":"` + testNonce + `","confirmName":"compose/secrets"}`
	for _, c := range []struct {
		method, path, body string
		status             int
		helperBody         string
	}{
		{"GET", folderBase, "", 200, ""},
		{"POST", folderBase + "/preview", `{ "path": "compose/secrets", "fix": "none" }`, 200, `{"path":"compose/secrets","create":false,"fix":"none"}`},
		{"POST", folderBase + "/apply", confirm, 200, confirm},
		{"POST", folderBase + "/" + folderID + "/revoke/preview", "", 200, ""},
		{"POST", folderBase + "/" + folderID + "/revoke", confirm, 204, confirm},
	} {
		w := e.do(c.method, c.path, c.body, nil, e.s)
		if w.Code != c.status || strings.Contains(w.Body.String(), "SECRET_FIELD") {
			t.Errorf("%s %s = %d %s", c.method, c.path, w.Code, w.Body)
			continue
		}
		if _, body, auth := e.fake.last(); body != c.helperBody || auth != stGrant {
			t.Errorf("%s %s forwarded %q with %q", c.method, c.path, body, auth)
		}
	}
	for _, c := range []struct {
		path, body string
		status     int
	}{
		{"/preview", `{"path":"../x"}`, 400},
		{"/preview", `{"path":"a","user":"bob"}`, 400},
		{"/apply", `{"confirmNonce":"x","confirmName":"a"}`, 400},
		{"/XYZ/revoke", confirm, 400},
	} {
		before := e.fake.callCount()
		if w := e.do("POST", folderBase+c.path, c.body, nil, e.s); w.Code != c.status || e.fake.callCount() != before {
			t.Errorf("POST %s %s = %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
	before := e.fake.callCount()
	w := e.do("POST", folderBase+"/preview", `{"path":"a"}`, map[string]string{"X-CSRF-Token": "wrong"}, e.s)
	if w.Code != http.StatusForbidden || e.fake.callCount() != before {
		t.Errorf("wrong CSRF token = %d", w.Code)
	}
}

func TestFolderHelperAnswers(t *testing.T) {
	e := newStackEnv(t)
	bad := func(key string, value any) map[string]any {
		m := validFolderPreview()
		m[key] = value
		return m
	}
	for _, c := range []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request)
		status int
		code   string
	}{
		{"missing route", stackRaw(404, "text/plain; charset=utf-8", "404 page not found"), 503, "secret_folders_unavailable"},
		{"account", stackJSON(403, map[string]any{"error": "secret_folder_account", "reason": "home"}), 403, "secret_folder_account"},
		{"unknown reason", stackJSON(403, map[string]any{"error": "secret_folder_account", "reason": "RAW"}), 502, "docker_error"},
		{"unknown code", stackJSON(409, map[string]any{"error": "RAW"}), 502, "docker_error"},
		{"other path", stackJSON(200, bad("path", "b")), 502, "docker_error"},
		{"finding code", stackJSON(200, bad("findings", []any{map[string]any{"code": "RAW", "entry": "a"}})), 502, "docker_error"},
		{"control character", stackJSON(200, bad("findings", []any{map[string]any{"code": "symlink", "entry": "a\u001b[2J"}})), 502, "docker_error"},
		{"nonce without release", stackJSON(200, bad("releasable", false)), 502, "docker_error"},
	} {
		e.fake.set("POST "+folderHlp+"/preview", c.answer)
		w := e.do("POST", folderBase+"/preview", `{"path":"compose/secrets","fix":"none"}`, nil, e.s)
		if w.Code != c.status || errCode(t, w) != c.code || strings.Contains(w.Body.String(), "RAW") {
			t.Errorf("%s = %d %s, want %d %s", c.name, w.Code, w.Body, c.status, c.code)
		}
	}
}
