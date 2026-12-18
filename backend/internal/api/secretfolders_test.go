package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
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
	e.fake.set("POST "+folderHlp+"/apply", stackJSON(200, validFolderApply()))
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

func validFolderApply() map[string]any {
	return map[string]any{"applied": []any{}, "undoCommands": []any{}, "warnings": []any{},
		"create": false, "fix": "none", "folder": validFolderList()["folders"].([]any)[0]}
}

const folderConfirmBody = `{"confirmNonce":"` + testNonce + `","confirmName":"compose/secrets"}`

func with(m map[string]any, kv ...any) map[string]any {
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func mkdirChange(entry string) map[string]any {
	return map[string]any{"op": "mkdir", "entry": entry, "from": "", "to": "0700"}
}

func chmodChange(entry, from, to string) map[string]any {
	return map[string]any{"op": "chmod", "entry": entry, "from": from, "to": to}
}

const (
	mkFolder   = "mkdir -m 0700 -- '/home/alex/compose/secrets'"
	chFile     = "chmod 0600 -- '/home/alex/compose/secrets/a'"
	rmFolder   = "rmdir -- '/home/alex/compose/secrets'"
	unFile     = "chmod 0664 -- '/home/alex/compose/secrets/a'"
	storeEntry = "# secret-roots.json: /home/alex/compose/secrets"
)

func TestFolderPreviewProjection(t *testing.T) {
	e := newStackEnv(t)
	changes := []any{mkdirChange("compose/secrets"), chmodChange("compose/secrets/a", "0664", "0600")}
	answer := func(kv ...any) map[string]any {
		return with(validFolderPreview(), append([]any{"changes", changes,
			"commands", []any{mkFolder, chFile, storeEntry}}, kv...)...)
	}
	many := func(n int) []any {
		var out []any
		for i := range n {
			out = append(out, chmodChange(fmt.Sprintf("compose/secrets/n%d/\\x", i), "0664", "0644"))
		}
		return out
	}
	strict := `{"path":"compose/secrets","create":true,"fix":"strict"}`
	for _, c := range []struct {
		name, body string
		answer     map[string]any
		status     int
	}{
		{"valid", strict, answer(), 200},
		{"informative", strict, with(answer("commands", []any{mkFolder, chFile}, "releasable", false), "confirmNonce", "", "expiresAt", nil), 200},
		{"200 changes", strict, answer("changes", many(200), "commands", []any{storeEntry}), 200},
		{"201 changes", strict, answer("changes", many(201), "commands", []any{storeEntry}), 502},
		{"mkdir without create", `{"path":"compose/secrets","fix":"strict"}`, answer(), 502},
		{"chmod without fix", `{"path":"compose/secrets","create":true,"fix":"none"}`, answer(), 502},
		{"minimal takes read", `{"path":"compose/secrets","create":true,"fix":"minimal"}`, answer(), 502},
		{"change outside", strict, answer("changes", []any{chmodChange("other", "0777", "0755")}, "commands", []any{}), 502},
		{"change twice", strict, answer("changes", []any{changes[0], changes[0]}, "commands", []any{mkFolder, mkFolder}), 502},
		{"foreign command", strict, answer("commands", []any{mkFolder, "chmod 0600 -- '/etc/shadow'", storeEntry}), 502},
		{"missing command", strict, answer("commands", []any{mkFolder, storeEntry}), 502},
		{"foreign store entry", strict, answer("commands", []any{mkFolder, chFile, "# secret-roots.json: /home/bob/a"}), 502},
		{"unknown warning", strict, answer("warnings", []any{"RAW"}), 502},
		{"warning twice", strict, answer("warnings", []any{"interrupted_cleared", "interrupted_cleared"}), 502},
		{"interrupted warning", strict, answer("warnings", []any{"interrupted_cleared"}), 200},
	} {
		e.fake.set("POST "+folderHlp+"/preview", stackJSON(200, c.answer))
		if w := e.do("POST", folderBase+"/preview", c.body, nil, e.s); w.Code != c.status {
			t.Errorf("%s = %d %s, want %d", c.name, w.Code, w.Body, c.status)
		}
	}
}

func TestFolderApplyProjection(t *testing.T) {
	e := newStackEnv(t)
	changed := func(kv ...any) map[string]any {
		return with(validFolderApply(), append([]any{"create", true, "fix", "minimal",
			"applied", []any{mkdirChange("compose/secrets"), chmodChange("compose/secrets/a", "0664", "0644")},
			"undoCommands", []any{unFile, rmFolder}}, kv...)...)
	}
	folder := func(key string, value any) map[string]any {
		return with(validFolderList()["folders"].([]any)[0].(map[string]any), key, value)
	}
	for _, c := range []struct {
		name   string
		answer map[string]any
		status int
	}{
		{"changes", changed(), 200},
		{"no fix field", changed("fix", ""), 502},
		{"applied without create", changed("create", false), 502},
		{"undo missing", changed("undoCommands", []any{rmFolder}), 502},
		{"undo other mode", changed("undoCommands", []any{"chmod 0777 -- '/home/alex/compose/secrets/a'", rmFolder}), 502},
		{"undo order", changed("undoCommands", []any{rmFolder, unFile}), 502},
		{"other folder", changed("folder", folder("path", "b")), 502},
		{"other owner", changed("folder", folder("owner", "bob")), 502},
	} {
		e.fake.set("POST "+folderHlp+"/apply", stackJSON(200, c.answer))
		w := e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
		if w.Code != c.status {
			t.Errorf("%s = %d %s, want %d", c.name, w.Code, w.Body, c.status)
		}
	}
	// The audit takes create, fix and the counts from the answer (spec §11).
	e.logs.Reset()
	e.fake.set("POST "+folderHlp+"/apply", stackJSON(200, changed()))
	e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
	log := e.logs.String()
	start, end, _ := strings.Cut(log, `"docker_stack_folder_apply"`)
	for _, want := range []string{`"create":true`, `"fix":"minimal"`, `"created":1`, `"changed":1`} {
		if !strings.Contains(end, want) {
			t.Errorf("apply audit lacks %s: %s", want, log)
		}
		if strings.Contains(start, want) {
			t.Errorf("apply_start audit has %s", want)
		}
	}
}

func TestFolderApplyFailedProjection(t *testing.T) {
	e := newStackEnv(t)
	failed := func(kv ...any) map[string]any {
		return with(map[string]any{"error": "secret_folder_apply_failed", "rolledBack": false, "create": true,
			"fix": "minimal", "undoCommands": []any{unFile, rmFolder}}, kv...)
	}
	tooMany := make([]any, 201)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("chmod 0664 -- '/home/alex/compose/secrets/n%d'", i)
	}
	for _, c := range []struct {
		name   string
		answer map[string]any
		status int
		want   string
	}{
		{"not rolled back", failed(), 500, `"undoCommands":["chmod 0664`},
		{"no command", failed("undoCommands", []any{}), 500, `"undoCommands":[]`},
		{"rolled back", failed("rolledBack", true, "undoCommands", nil), 500, `"rolledBack":true,"create":true,"fix":"minimal"}`},
		{"rolled back with undo", failed("rolledBack", true), 500, `"rolledBack":true,"create":true,"fix":"minimal"}`},
		{"no rolledBack", failed("rolledBack", nil), 502, ""},
		{"no create", failed("create", nil), 502, ""},
		{"unknown fix", failed("fix", "RAW"), 502, ""},
		{"rmdir without create", failed("create", false), 500, `"rolledBack":false,"create":false,"fix":"minimal"}`},
		{"shell text", failed("undoCommands", []any{"rmdir -- '/home/alex/compose'; RAW; '"}), 500, `"rolledBack":false,"create":true,"fix":"minimal"}`},
		{"foreign home", failed("undoCommands", []any{"rmdir -- '/home/bob/compose'"}), 500, `"rolledBack":false,"create":true,"fix":"minimal"}`},
		{"minimal without write bit", failed("undoCommands", []any{"chmod 0640 -- '/home/alex/compose/secrets/a'"}), 500, `"rolledBack":false,"create":true,"fix":"minimal"}`},
		{"201 commands", failed("undoCommands", tooMany), 500, `"rolledBack":false,"create":true,"fix":"minimal"}`},
	} {
		e.fake.set("POST "+folderHlp+"/apply", stackJSON(500, c.answer))
		w := e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.want) || strings.Contains(w.Body.String(), "RAW") {
			t.Errorf("%s = %d %s, want %d %s", c.name, w.Code, w.Body, c.status, c.want)
		}
	}
	// Dropped commands are logged; the audit still says failed, with the path.
	e.logs.Reset()
	e.fake.set("POST "+folderHlp+"/apply", stackJSON(500, failed("create", false)))
	e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
	for _, want := range []string{"helper undo commands rejected", `"outcome":"failed","path":"compose/secrets"`,
		`"reason":"answer_rejected"`} {
		if !strings.Contains(e.logs.String(), want) {
			t.Errorf("logs lack %s: %s", want, e.logs)
		}
	}
	// A failure without its fields still says in the audit that apply failed.
	for name, answer := range map[string]map[string]any{
		"no rolledBack": failed("rolledBack", nil), "no create": failed("create", nil), "unknown fix": failed("fix", "RAW"),
	} {
		e.logs.Reset()
		e.fake.set("POST "+folderHlp+"/apply", stackJSON(500, answer))
		e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
		_, end, _ := strings.Cut(e.logs.String(), `"docker_stack_folder_apply"`)
		for _, want := range []string{`"outcome":"failed","path":"compose/secrets"`, `"reason":"answer_rejected"`} {
			if !strings.Contains(end, want) {
				t.Errorf("%s: apply audit lacks %s: %s", name, want, e.logs)
			}
		}
	}
	// Only apply may answer apply_failed.
	e.fake.set("POST "+folderHlp+"/preview", stackJSON(500, failed()))
	if w := e.do("POST", folderBase+"/preview", `{"path":"a","fix":"none"}`, nil, e.s); w.Code != http.StatusBadGateway {
		t.Errorf("apply_failed on preview = %d %s", w.Code, w.Body)
	}
}

func TestFolderInterruptedProjection(t *testing.T) {
	e := newStackEnv(t)
	change := func(kv ...any) map[string]any {
		return with(map[string]any{"op": "chmod", "entry": "compose/secrets/a", "from": "0664", "to": "0644",
			"command": unFile, "dev": 77, "ino": 78}, kv...)
	}
	mkdir := change("op", "mkdir", "entry", "compose/secrets", "from", "", "to", "0700", "command", rmFolder)
	entry := func(kv ...any) map[string]any {
		return with(map[string]any{"path": "compose/secrets", "since": "2026-12-18T10:00:00Z", "truncated": false,
			"uid": 1000, "changes": []any{change(), mkdir}}, kv...)
	}
	other := func(path string) map[string]any {
		return entry("path", path, "changes", []any{}, "truncated", true)
	}
	for _, c := range []struct {
		name        string
		interrupted []any
		status      int
	}{
		{"valid", []any{entry()}, 200},
		{"four", []any{other("a"), other("b"), other("c"), other("d")}, 200},
		{"five", []any{other("a"), other("b"), other("c"), other("d"), other("e")}, 502},
		{"path twice", []any{entry(), entry()}, 502},
		{"bad path", []any{other("../x")}, 502},
		{"no time", []any{entry("since", "0001-01-01T00:00:00Z")}, 502},
		{"empty", []any{entry("changes", []any{})}, 502},
		{"wrong command", []any{entry("changes", []any{change("command", "rm -rf /")})}, 502},
		{"command of another home", []any{entry("changes", []any{change("command", "chmod 0664 -- '/home/bob/a'")})}, 502},
		{"command for an escaped name", []any{entry("changes", []any{change("entry", `compose/secrets/a\tb`)})}, 502},
		{"escaped name", []any{entry("changes", []any{change("entry", `compose/secrets/a\tb`, "command", "")})}, 200},
		{"raw control", []any{entry("changes", []any{change("entry", "compose/secrets/a\tb", "command", "")})}, 502},
		{"order", []any{entry("changes", []any{mkdir, change()})}, 502},
		{"too large", []any{entry("changes", largeChanges(70))}, 502},
	} {
		e.fake.set("GET "+folderHlp, stackJSON(200, with(validFolderList(), "interrupted", c.interrupted)))
		w := e.do("GET", folderBase, "", nil, e.s)
		if w.Code != c.status {
			t.Errorf("%s = %d %.300s, want %d", c.name, w.Code, w.Body, c.status)
		}
		for _, leak := range []string{`"dev"`, `"ino"`, `"uid"`} {
			if strings.Contains(w.Body.String(), leak) {
				t.Errorf("%s: answer holds %s", c.name, leak)
			}
		}
	}
}

// A rejected success answer is audited: the release may be in effect.
func TestFolderApplyRejectedAnswerAudit(t *testing.T) {
	e := newStackEnv(t)
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"failed check": stackJSON(200, with(validFolderApply(), "fix", "RAW")),
		"no JSON":      stackRaw(200, "application/json", "{RAW"),
		"other type":   stackRaw(200, "text/html", "RAW"),
		"too large":    stackRaw(200, "application/json", `{"RAW":"`+strings.Repeat("a", 300<<10)+`"}`),
	} {
		e.logs.Reset()
		e.fake.set("POST "+folderHlp+"/apply", answer)
		w := e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
		if w.Code != http.StatusBadGateway || errCode(t, w) != "docker_error" {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
		_, end, _ := strings.Cut(e.logs.String(), `"docker_stack_folder_apply"`)
		for _, want := range []string{`"outcome":"failed","path":"compose/secrets"`, `"reason":"answer_rejected"`} {
			if !strings.Contains(end, want) {
				t.Errorf("%s: apply audit lacks %s: %s", name, want, e.logs)
			}
		}
	}
}

// An apply answer dockpitd cannot read names the folder like a rejected
// success; without an answer of the helper there is no answer_rejected.
func TestFolderApplyUnreadableFailureAudit(t *testing.T) {
	e := newStackEnv(t)
	apply := func(t *testing.T, answer func(http.ResponseWriter, *http.Request)) (int, string) {
		t.Helper()
		e.logs.Reset()
		e.fake.set("POST "+folderHlp+"/apply", answer)
		w := e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
		_, end, _ := strings.Cut(e.logs.String(), `"docker_stack_folder_apply"`)
		if strings.Contains(e.logs.String(), "zztext") {
			t.Errorf("answer text in the log: %s", e.logs)
		}
		return w.Code, end
	}
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"no JSON":      stackRaw(500, "application/json", "{zztext"),
		"other type":   stackRaw(500, "text/html", "zztext"),
		"too large":    stackRaw(500, "application/json", `{"zztext":"`+strings.Repeat("a", 300<<10)+`"}`),
		"invalid utf8": stackRaw(409, "application/json", "{\"zztext\":\"\xff\"}"),
		"unknown code": stackJSON(409, map[string]any{"error": "zztext"}),
	} {
		t.Run(name, func(t *testing.T) {
			status, end := apply(t, answer)
			if status != http.StatusBadGateway {
				t.Errorf("status = %d, want 502", status)
			}
			for _, want := range []string{`"outcome":"failed","path":"compose/secrets"`, `"reason":"answer_rejected"`} {
				if !strings.Contains(end, want) {
					t.Errorf("apply audit lacks %s: %s", want, e.logs)
				}
			}
		})
	}
	// A confirmName without the form of a path is never taken over.
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"unreadable":  stackRaw(500, "application/json", "{zztext"),
		"not allowed": stackJSON(409, map[string]any{"error": "zztext"}),
	} {
		t.Run("invalid confirmName, "+name, func(t *testing.T) {
			e.logs.Reset()
			e.fake.set("POST "+folderHlp+"/apply", answer)
			w := e.do("POST", folderBase+"/apply", `{"confirmNonce":"`+testNonce+`","confirmName":"../zz"}`, nil, e.s)
			_, end, _ := strings.Cut(e.logs.String(), `"docker_stack_folder_apply"`)
			if w.Code != http.StatusBadGateway || !strings.Contains(end, `"outcome":"failed","path":""`) ||
				!strings.Contains(end, `"reason":"answer_rejected"`) {
				t.Errorf("status = %d, logs = %s", w.Code, e.logs)
			}
		})
	}
	t.Run("no answer", func(t *testing.T) {
		status, end := apply(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
		if status != http.StatusBadGateway || !strings.Contains(end, `"outcome":"unavailable","path":""`) ||
			strings.Contains(end, "answer_rejected") {
			t.Errorf("status = %d, logs = %s", status, e.logs)
		}
	})
}

// A revoke whose owner header dockpitd cannot use stays a success, is warned
// about without the value and audited with answer_rejected.
func TestFolderRevokeRejectedOwner(t *testing.T) {
	e := newStackEnv(t)
	for _, c := range []struct{ name, header string }{
		{"missing", ""},
		{"invalid name", "zz name:1001"},
		{"empty name", ":1001"},
		{"unparsable uid", "zzowner:zz"},
		{"uid out of range", "zzowner:4294967296"},
		{"no uid", "zzowner"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e.logs.Reset()
			e.fake.set("POST "+folderHlp+"/"+folderID+"/revoke", func(w http.ResponseWriter, _ *http.Request) {
				if c.header != "" {
					w.Header().Set("X-Dockpit-Folder-Owner", c.header)
				}
				w.WriteHeader(http.StatusNoContent)
			})
			w := e.do("POST", folderBase+"/"+folderID+"/revoke", folderConfirmBody, nil, e.s)
			if w.Code != http.StatusNoContent {
				t.Fatalf("revoke = %d %s", w.Code, w.Body)
			}
			logs := e.logs.String()
			for _, want := range []string{`level=WARN msg="helper folder revoke owner rejected"`,
				`"outcome":"success"`, `"reason":"answer_rejected"`, `"path":"compose/secrets"`, `"owner":"","owner_uid":0`} {
				if !strings.Contains(logs, want) {
					t.Errorf("logs lack %s: %s", want, logs)
				}
			}
			if strings.Contains(logs, "zz") {
				t.Errorf("header value in the log: %s", logs)
			}
		})
	}
}

// A confirmName without the form of a path never reaches the audit record,
// neither on a successful revoke nor on a rejected success of apply. The real
// helper refuses such a name; dockpitd must not rely on that.
func TestFolderConfirmNameNotTakenOver(t *testing.T) {
	e := newStackEnv(t)
	e.fake.set("POST "+folderHlp+"/"+folderID+"/revoke", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Dockpit-Folder-Owner", "bob:1001")
		w.WriteHeader(http.StatusNoContent)
	})
	for _, name := range []string{"../zz", "/zz", "zz/", `zz\nzz`} {
		body := `{"confirmNonce":"` + testNonce + `","confirmName":"` + name + `"}`
		for _, c := range []struct {
			what, path string
			answer     func(http.ResponseWriter, *http.Request)
			status     int
			want       []string
		}{
			{"revoke", "/" + folderID + "/revoke", nil, http.StatusNoContent,
				[]string{`"outcome":"success","path":""`, `"owner":"bob","owner_uid":1001`}},
			{"apply, failed check", "/apply", stackJSON(200, validFolderApply()), http.StatusBadGateway,
				[]string{`"outcome":"failed","path":""`, `"reason":"answer_rejected"`}},
			{"apply, unreadable", "/apply", stackRaw(200, "application/json", "{zz"), http.StatusBadGateway,
				[]string{`"outcome":"failed","path":""`, `"reason":"answer_rejected"`}},
		} {
			t.Run(c.what+" "+name, func(t *testing.T) {
				op := "docker_stack_folder_revoke"
				if c.answer != nil {
					op = "docker_stack_folder_apply"
					e.fake.set("POST "+folderHlp+"/apply", c.answer)
				}
				e.logs.Reset()
				w := e.do("POST", folderBase+c.path, body, nil, e.s)
				if w.Code != c.status {
					t.Fatalf("status = %d %s, want %d", w.Code, w.Body, c.status)
				}
				// The last record of the route, after apply_start.
				_, end, _ := strings.Cut(e.logs.String(), `"`+op+`"`)
				for _, want := range c.want {
					if !strings.Contains(end, want) {
						t.Errorf("audit lacks %s: %s", want, e.logs)
					}
				}
				if strings.Contains(e.logs.String(), "zz") {
					t.Errorf("confirmName in the log: %s", e.logs)
				}
			})
		}
	}
}

// largeChanges returns n valid changes of about 2 KiB each.
func largeChanges(n int) []any {
	var out []any
	for i := range n {
		out = append(out, map[string]any{"op": "chmod", "from": "0664", "to": "0644", "command": "",
			"entry": fmt.Sprintf("compose/secrets/n%d\\%s", i, strings.Repeat("x", 1950))})
	}
	return out
}

// A helper cannot hand a command of its own to the admin alex, neither with a
// preview nor with secret_folder_blocked.
func TestFolderManualCommandProjection(t *testing.T) {
	e := newStackEnv(t)
	const (
		p     = "'/home/alex/compose/secrets'"
		chown = "sudo chown -h alex:alex -- " + p
		mv    = "mv -n -T -- " + p + " '/home/alex/compose/secrets.alt' && mkdir -m 0700 -- " + p
	)
	finding := func(code, cmd string) []any {
		return []any{map[string]any{"code": code, "entry": "compose/secrets", "mode": "0755", "manualCommand": cmd}}
	}
	preview := func(findings []any, warnings ...any) map[string]any {
		return with(validFolderPreview(), "findings", findings, "warnings", append([]any{}, warnings...),
			"commands", []any{}, "releasable", false, "confirmNonce", "", "expiresAt", nil)
	}
	for _, c := range []struct {
		name, code, cmd, warning string
		ok                       bool
	}{
		{"chown", "foreign_owner", chown, "sudo_chown", true},
		{"rename", "foreign_owner", mv, "renamed_folder", true},
		{"acl", "acl_present", "setfacl -P -b -k -- " + p, "", true},
		{"foreign user", "foreign_owner", "sudo chown -h bob:bob -- " + p, "sudo_chown", false},
		{"other path", "foreign_owner", "sudo chown -h alex:alex -- '/home/alex/compose'", "sudo_chown", false},
		{"appended", "foreign_owner", chown + "; rm -r /home/alex", "sudo_chown", false},
		{"recursive", "foreign_owner", "sudo chown -R alex:alex -- " + p, "sudo_chown", false},
		{"sudo elsewhere", "acl_present", "sudo setfacl -P -b -k -- " + p, "", false},
		{"wrong code", "loose_mode", chown, "sudo_chown", false},
		{"chown without warning", "foreign_owner", chown, "", false},
		{"rename without warning", "foreign_owner", mv, "sudo_chown", false},
	} {
		warnings := []any{}
		if c.warning != "" {
			warnings = append(warnings, c.warning)
		}
		e.fake.set("POST "+folderHlp+"/preview", stackJSON(200, preview(finding(c.code, c.cmd), warnings...)))
		w := e.do("POST", folderBase+"/preview", `{"path":"compose/secrets","fix":"none"}`, nil, e.s)
		want := http.StatusBadGateway
		if c.ok {
			want = http.StatusOK
		}
		if w.Code != want || !c.ok && (errCode(t, w) != "docker_error" || strings.Contains(w.Body.String(), "/home")) {
			t.Errorf("preview %s = %d %s, want %d", c.name, w.Code, w.Body, want)
		}
		// secret_folder_blocked carries no warnings.
		if strings.HasSuffix(c.name, "without warning") {
			continue
		}
		e.fake.set("POST "+folderHlp+"/apply", stackJSON(422,
			map[string]any{"error": "secret_folder_blocked", "findings": finding(c.code, c.cmd)}))
		w = e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
		if c.ok {
			want = http.StatusUnprocessableEntity
		}
		if w.Code != want || !c.ok && (errCode(t, w) != "docker_error" || strings.Contains(w.Body.String(), "/home")) {
			t.Errorf("apply %s = %d %s, want %d", c.name, w.Code, w.Body, want)
		}
	}
}

// Findings are bound to the requested folder: a helper cannot report, or offer
// a command for, another object of the admin's home.
func TestFolderFindingScope(t *testing.T) {
	e := newStackEnv(t)
	for _, c := range []struct {
		entry string
		ok    bool
	}{
		{"", true}, {".", true}, {"compose", true}, {"compose/secrets", true}, {"compose/secrets/sub/a", true},
		{`compose/secrets/\u00e9`, true},
		{"compose/other", false}, {"compose/secrets2", false}, {"comp", false}, {"other", false},
	} {
		cmd := ""
		if c.entry != "" && !strings.Contains(c.entry, `\`) {
			p := "/home/alex"
			if c.entry != "." {
				p += "/" + c.entry
			}
			cmd = "sudo chown -h alex:alex -- '" + p + "'"
		}
		findings := []any{map[string]any{"code": "foreign_owner", "entry": c.entry, "manualCommand": cmd}}
		e.fake.set("POST "+folderHlp+"/preview", stackJSON(200, with(validFolderPreview(), "findings", findings,
			"warnings", []any{"sudo_chown"}, "commands", []any{}, "releasable", false, "confirmNonce", "", "expiresAt", nil)))
		e.fake.set("POST "+folderHlp+"/apply", stackJSON(422,
			map[string]any{"error": "secret_folder_blocked", "findings": findings}))
		for _, r := range []struct {
			path, body string
			ok         int
		}{
			{"/preview", `{"path":"compose/secrets","fix":"none"}`, http.StatusOK},
			{"/apply", folderConfirmBody, http.StatusUnprocessableEntity},
		} {
			want := r.ok
			if !c.ok {
				want = http.StatusBadGateway
			}
			if w := e.do("POST", folderBase+r.path, r.body, nil, e.s); w.Code != want {
				t.Errorf("%s with entry %q = %d %s, want %d", r.path, c.entry, w.Code, w.Body, want)
			}
		}
	}
	// Only apply names the folder of a blocked answer.
	e.fake.set("POST "+folderHlp+"/preview", stackJSON(422, map[string]any{"error": "secret_folder_blocked",
		"findings": []any{map[string]any{"code": "symlink", "entry": "compose"}}}))
	w := e.do("POST", folderBase+"/preview", `{"path":"compose/secrets","fix":"none"}`, nil, e.s)
	if w.Code != http.StatusBadGateway {
		t.Errorf("blocked with findings on preview = %d %s", w.Code, w.Body)
	}
}

// SF-T-18: what dockpitd records on each of its ways (spec §11).
func TestFolderAuditValues(t *testing.T) {
	e := newStackEnv(t)
	preview := validFolderPreview()
	preview["findings"] = []any{map[string]any{"code": "loose_mode", "entry": "compose/secrets/a"}}
	e.fake.set("POST "+folderHlp+"/preview", stackJSON(200, preview))
	e.fake.set("POST "+folderHlp+"/apply", stackJSON(200, validFolderApply()))
	e.fake.set("POST "+folderHlp+"/"+folderID+"/revoke/preview", stackJSON(200, map[string]any{"id": folderID,
		"owner": "bob", "ownerUid": 1001, "path": "a", "confirmName": "a", "confirmNonce": testNonce,
		"createdAt": "2026-12-18T10:00:00Z", "expiresAt": "2026-12-18T10:02:00Z"}))
	e.fake.set("POST "+folderHlp+"/"+folderID+"/revoke", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Dockpit-Folder-Owner", "bob:1001")
		w.WriteHeader(http.StatusNoContent)
	})
	// event is the expected record; unset fields are empty.
	event := func(op, outcome string, kv ...any) map[string]any {
		return with(map[string]any{"audit": "docker_stack_folder_" + op, "user": "alex", "outcome": outcome,
			"path": "", "id": "", "owner": "", "owner_uid": 0.0, "create": false, "fix": "", "created": 0.0,
			"changed": 0.0, "codes": nil, "rolled_back": false}, kv...)
	}
	revokeConfirm := `{"confirmNonce":"` + testNonce + `","confirmName":"a"}`
	for _, c := range []struct {
		path, body string
		want       []map[string]any
	}{
		{"/preview", `{"path":"compose/secrets","fix":"none"}`, []map[string]any{event("preview", "success",
			"path", "compose/secrets", "fix", "none", "codes", []any{"loose_mode"})}},
		{"/apply", folderConfirmBody, []map[string]any{
			event("apply_start", "started"),
			event("apply", "success", "path", "compose/secrets", "id", folderID, "owner", "alex", "owner_uid", 1000.0,
				"fix", "none")}},
		{"/" + folderID + "/revoke/preview", "", []map[string]any{event("revoke_preview", "success",
			"id", folderID, "path", "a", "owner", "bob", "owner_uid", 1001.0)}},
		{"/" + folderID + "/revoke", revokeConfirm, []map[string]any{event("revoke", "success",
			"id", folderID, "path", "a", "owner", "bob", "owner_uid", 1001.0)}},
	} {
		e.logs.Reset()
		e.do("POST", folderBase+c.path, c.body, nil, e.s)
		checkFolderAudit(t, c.path, e.logs.String(), c.want)
	}

	// A failed apply carries create, fix and rolled_back, no counts and no
	// reason: those are in the helper's audit.
	e.fake.set("POST "+folderHlp+"/apply", stackJSON(500, map[string]any{"error": "secret_folder_apply_failed",
		"rolledBack": true, "create": true, "fix": "minimal"}))
	e.logs.Reset()
	e.do("POST", folderBase+"/apply", folderConfirmBody, nil, e.s)
	checkFolderAudit(t, "failed apply", e.logs.String(), []map[string]any{
		event("apply_start", "started"),
		event("apply", "failed", "path", "compose/secrets", "create", true, "fix", "minimal", "rolled_back", true)})

	// Every rejected answer is failed with answer_rejected, without its text.
	finding := []any{map[string]any{"code": "symlink", "entry": "compose", "manualCommand": "RAW"}}
	rejected := func(op string, kv ...any) map[string]any {
		return with(event(op, "failed", kv...), "reason", "answer_rejected")
	}
	asked := []any{"path", "compose/secrets", "fix", "none"}
	for _, c := range []struct {
		name, method, path, hlp, body string
		answer                        func(http.ResponseWriter, *http.Request)
		want                          []map[string]any
	}{
		{"preview check", "POST", "/preview", "/preview", `{"path":"compose/secrets","fix":"none"}`,
			stackJSON(200, with(validFolderPreview(), "findings", finding)),
			[]map[string]any{rejected("preview", asked...)}},
		{"preview no JSON", "POST", "/preview", "/preview", `{"path":"compose/secrets","fix":"none"}`,
			stackRaw(200, "application/json", "{RAW"), []map[string]any{rejected("preview", asked...)}},
		{"preview failure", "POST", "/preview", "/preview", `{"path":"compose/secrets","fix":"none"}`,
			stackJSON(409, map[string]any{"error": "RAW"}), []map[string]any{rejected("preview", asked...)}},
		{"blocked apply", "POST", "/apply", "/apply", folderConfirmBody,
			stackJSON(422, map[string]any{"error": "secret_folder_blocked", "findings": finding}),
			[]map[string]any{event("apply_start", "started"), rejected("apply", "path", "compose/secrets")}},
		{"revoke preview", "POST", "/" + folderID + "/revoke/preview", "/" + folderID + "/revoke/preview", "",
			stackJSON(200, map[string]any{"id": "RAW"}),
			[]map[string]any{rejected("revoke_preview", "id", folderID)}},
		{"revoke", "POST", "/" + folderID + "/revoke", "/" + folderID + "/revoke", revokeConfirm,
			stackJSON(409, map[string]any{"error": "RAW"}), []map[string]any{rejected("revoke", "id", folderID)}},
		{"list", "GET", "", "", "", stackJSON(200, with(validFolderList(), "home", "RAW")),
			[]map[string]any{rejected("denied")}},
		{"list failure", "GET", "", "", "", stackJSON(409, map[string]any{"error": "RAW"}),
			[]map[string]any{rejected("denied")}},
	} {
		e.fake.set(c.method+" "+folderHlp+c.hlp, c.answer)
		e.logs.Reset()
		if w := e.do(c.method, folderBase+c.path, c.body, nil, e.s); w.Code != http.StatusBadGateway {
			t.Errorf("%s = %d %s", c.name, w.Code, w.Body)
		}
		checkFolderAudit(t, c.name, e.logs.String(), c.want)
		if strings.Contains(e.logs.String(), "RAW") {
			t.Errorf("%s: answer text in the log: %s", c.name, e.logs)
		}
	}

	// Without elevation nothing of the request is read.
	plain := e.login(t)
	e.logs.Reset()
	e.do("POST", folderBase+"/preview", `{"path":"compose/secrets"}`, nil, plain)
	checkFolderAudit(t, "denied", e.logs.String(), []map[string]any{event("denied", "denied")})

	// The list records refusals only, from dockpitd or from the helper, with
	// the client address.
	e.fake.set("GET "+folderHlp, stackJSON(200, validFolderList()))
	for _, c := range []struct {
		name    string
		session *session
		status  int
		want    []map[string]any
	}{
		{"list", e.s, 200, nil},
		{"list without elevation", plain, 403, []map[string]any{event("denied", "denied")}},
		{"list refused by the helper", e.s, 403, []map[string]any{event("denied", "denied")}},
	} {
		if c.name == "list refused by the helper" {
			e.fake.set("GET "+folderHlp, stackJSON(403, map[string]any{"error": "elevation_required"}))
		}
		e.logs.Reset()
		if w := e.do("GET", folderBase, "", nil, c.session); w.Code != c.status {
			t.Errorf("%s = %d %s", c.name, w.Code, w.Body)
		}
		checkFolderAudit(t, c.name, e.logs.String(), c.want)
		if c.want != nil && !strings.Contains(e.logs.String(), `"ip":"`) {
			t.Errorf("%s: no address in %s", c.name, e.logs)
		}
	}
}

// checkFolderAudit compares the folder events in logs with want, without the
// fields that differ from run to run.
func checkFolderAudit(t *testing.T, name, logs string, want []map[string]any) {
	t.Helper()
	var got []map[string]any
	for line := range strings.Lines(logs) {
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if audit, _ := ev["audit"].(string); !strings.HasPrefix(audit, "docker_stack_folder_") {
			continue
		}
		if id, _ := ev["request_id"].(string); id == "" {
			t.Errorf("%s: no request_id in %s", name, line)
		}
		for _, k := range []string{"time", "ip", "request_id"} {
			delete(ev, k)
		}
		got = append(got, ev)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: audit = %v\nwant %v", name, got, want)
	}
}
