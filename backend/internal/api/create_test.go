package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
)

const createPath = "/api/docker/containers/create"

// TestCreateRoutes covers the dockpitd side of container-create spec §6:
// session, elevation, CSRF and origin, strict decoding, duplicateOf only
// at apply and never forwarded (N10b), audit and the typed forwarding.
func TestCreateRoutes(t *testing.T) {
	e := newEnv(t, fakeSetup{})
	var logs bytes.Buffer
	e.srv.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.srv.audit = audit.New(&logs)
	calls := make(chan string, 16)
	e.srv.edit = helperapi.NewClient(editTestSocket(t, func(w http.ResponseWriter, r *http.Request) {
		calls <- r.Method + " " + r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		if bytes.Contains(raw, []byte("duplicateOf")) || bytes.Contains(raw, []byte(web1ID)) {
			t.Errorf("duplicateOf reached the helper: %s", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/docker/containers/create/preview":
			req, err := dockeredit.DecodeCreatePreview(bytes.NewReader(raw))
			if err != nil || req.Spec.Name != "web-2" {
				t.Errorf("helper create preview request: %s, %v", raw, err)
			}
			if bytes.Contains(raw, []byte("SECRET_REQUEST")) && !bytes.Contains(raw, []byte(`"start":false`)) {
				io.WriteString(w, `{"result":{"confirmNonce":"`+testNonce+`","confirmName":"web-2","changes":[{"path":"env.SECRET","old":"","new":"SECRET_PREVIEW","sensitive":true}],"adjustments":[],"impact":{"willStart":true,"namedVolumesCreated":[],"imageVolumesCreated":["/cache"]},"warnings":[],"calls":[],"createBody":{}},"audit":{"Operation":"create_preview","Kind":"create","Name":"web-2","Outcome":"success","ImageIDNew":"new-id","Paths":["env.SECRET"]}}`)
				return
			}
			w.WriteHeader(422)
			io.WriteString(w, `{"result":{"error":"invalid_input","violations":[{"code":"name_reserved","path":"name"}]},"audit":{"Kind":"create","Outcome":"invalid","Codes":["name_reserved"]}}`)
		case "/v1/docker/containers/create/apply":
			var req dockeredit.ApplyRequest
			if err := json.Unmarshal(raw, &req); err != nil || req.ConfirmNonce != testNonce {
				t.Errorf("unexpected create apply request: %s", raw)
			}
			if req.ConfirmName == "taken" {
				w.WriteHeader(409)
				io.WriteString(w, `{"error":"conflict","violations":[{"code":"name_in_use","path":"name"}]}`)
				return
			}
			w.WriteHeader(202)
			io.WriteString(w, `{"result":{"jobId":"`+testJob+`"},"audit":{"Operation":"create_apply_start","Kind":"create","JobID":"`+testJob+`","Outcome":"success"}}`)
		case "/v1/docker/edit-jobs/" + testJob:
			io.WriteString(w, `{"jobId":"`+testJob+`","kind":"create","containerId":"","name":"web-2","phase":"rolling_back","outcome":"rolled_back","newId":null,"steps":[],"message":"Neuer Container läuft nicht stabil und wurde entfernt.","exitCode":1,"lastState":"exited"}`)
		default:
			t.Errorf("unexpected helper path %q", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	e.h = e.srv.Handler()
	s := e.login(t)
	check := func(method, path, body string, hdr map[string]string, session *session, want int, code string) string {
		t.Helper()
		w := e.do(method, path, body, hdr, session)
		if w.Code != want || (code != "" && errCode(t, w) != code) {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "new-id") {
			t.Fatal("internal audit metadata in API response")
		}
		return w.Body.String()
	}
	preview := `{"spec":{"name":"web-2","image":"nginx:1","env":[{"name":"SECRET","value":"SECRET_REQUEST"}]},"waitSeconds":30}`
	apply := `{"confirmNonce":"` + testNonce + `","confirmName":"web-2"}`
	withDup := strings.TrimSuffix(apply, "}") + `,"duplicateOf":"` + web1ID + `"}`

	check("POST", createPath+"/preview", preview, nil, nil, 401, "unauthorized")
	check("POST", createPath+"/preview", preview, nil, s, 403, "elevation_required")
	check("POST", createPath+"/apply", apply, nil, s, 403, "elevation_required")
	check("POST", "/api/auth/elevate", `{"password":"geheim"}`, nil, s, 200, "")
	check("POST", createPath+"/preview", preview, map[string]string{"X-CSRF-Token": ""}, s, 403, "forbidden")
	check("POST", createPath+"/apply", apply, map[string]string{"Origin": "https://other.example"}, s, 403, "forbidden")
	check("POST", createPath+"/preview", preview, map[string]string{"Content-Type": "text/plain"}, s, 415, "")
	for _, body := range []string{
		strings.Replace(preview, `"waitSeconds"`, `"duplicateOf":"`+web1ID+`","waitSeconds"`, 1), // N10b
		strings.Replace(preview, `"waitSeconds"`, `"revision":"x","waitSeconds"`, 1),             // N17
		strings.Replace(preview, `"waitSeconds"`, `"containerId":"x","waitSeconds"`, 1),
		strings.Replace(preview, `"waitSeconds"`, `"keepBackup":true,"waitSeconds"`, 1),
		strings.Replace(preview, `"image"`, `"privileged":true,"image"`, 1), // N1
		`{"waitSeconds":30}`, preview + "{}", `null`,
		preview + strings.Repeat(" ", dockeredit.MaxPreviewBody),
	} {
		check("POST", createPath+"/preview", body, nil, s, 400, "invalid_input")
	}
	for _, body := range []string{
		strings.TrimSuffix(apply, "}") + `,"duplicateOf":"abc"}`, // N10b
		strings.TrimSuffix(apply, "}") + `,"duplicateOf":"` + strings.Repeat("A", 64) + `"}`,
		strings.TrimSuffix(apply, "}") + `,"extra":true}`,
		apply + strings.Repeat(" ", dockeredit.MaxApplyBody),
	} {
		check("POST", createPath+"/apply", body, nil, s, 400, "invalid_input")
	}
	if len(calls) != 0 {
		t.Fatal("rejected requests reached the helper")
	}

	body := check("POST", createPath+"/preview", preview, nil, s, 200, "")
	var pv dockeredit.CreatePreviewResult
	if err := json.Unmarshal([]byte(body), &pv); err != nil || pv.ConfirmNonce != testNonce || pv.Impact.ImageVolumesCreated[0] != "/cache" {
		t.Errorf("preview response: %s", body)
	}
	body = check("POST", createPath+"/preview", strings.Replace(preview, `"waitSeconds"`, `"start":false,"waitSeconds"`, 1), nil, s, 422, "invalid_input")
	if !strings.Contains(body, `"name_reserved"`) {
		t.Errorf("name_reserved finding missing: %s", body)
	}
	check("POST", createPath+"/apply", withDup, nil, s, 202, "")
	body = check("POST", createPath+"/apply", strings.Replace(apply, "web-2", "taken", 1), nil, s, 409, "conflict")
	if !strings.Contains(body, `"name_in_use"`) {
		t.Errorf("name_in_use finding missing in conflict: %s", body)
	}
	body = check("GET", "/api/docker/edit-jobs/"+testJob, "", nil, s, 200, "")
	var st dockeredit.JobStatus
	if err := json.Unmarshal([]byte(body), &st); err != nil || st.Kind != "create" || st.ExitCode == nil || *st.ExitCode != 1 || st.LastState != "exited" {
		t.Errorf("status: %s", body)
	}

	out := logs.String()
	for _, secret := range []string{testNonce, "SECRET_REQUEST", "SECRET_PREVIEW", "test-grant"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q in logs", secret)
		}
	}
	for _, want := range []string{`"audit":"docker_create_preview"`, `"audit":"docker_create_apply_start"`, `"kind":"create"`,
		`"duplicate_of_claimed":"` + web1ID + `"`, `"duplicate_of_verified":false`, "new-id"} {
		if !strings.Contains(out, want) {
			t.Errorf("audit lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "duplicate_of_claimed") != 1 {
		t.Errorf("duplicate claim audited %d times", strings.Count(out, "duplicate_of_claimed"))
	}
}
