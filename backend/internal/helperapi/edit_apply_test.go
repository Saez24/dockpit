package helperapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func TestEditApplyRoutes(t *testing.T) {
	entries, err := dockeredit.ParseMountinfo(strings.NewReader("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n6 1 8:17 / /srv rw - ext4 /dev/sdb1 rw\n"))
	if err != nil {
		t.Fatal(err)
	}
	reserved, _ := dockeredit.ParseReservedPorts("8443/tcp")
	engine := &editEngine{
		container: readEditFixture(t, "inspect_jellyfin.json"), image: readEditFixture(t, "image_jellyfin.json"),
		gate: make(chan struct{}),
	}
	var mu sync.Mutex
	var events []dockeredit.AuditEvent
	var lifecycle []string
	record := func(ev dockeredit.AuditEvent) { mu.Lock(); events = append(events, ev); mu.Unlock() }
	edit := &dockeredit.Service{
		Engine: engine, Host: &editHost{table: dockeredit.NewMountTable(entries)},
		Policy: dockeredit.DefaultPolicy(), Roots: []string{"/srv"}, Reserved: reserved,
		StateDir: filepath.Join(t.TempDir(), "state"), Audit: record,
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := edit.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); edit.Wait() })
	proxied := 0
	s := &Server{
		StartProbe:       engineProbe{engine},
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(u, p string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" || u == "ben" },
		Edit:             edit,
		EditAudit:        record,
		DockerProxy: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxied++
			w.WriteHeader(http.StatusNoContent)
		}),
		DockerAudit: func(action, outcome, user, container string) {
			mu.Lock()
			lifecycle = append(lifecycle, action+" "+outcome)
			mu.Unlock()
		},
	}
	helper := NewClient(startServer(t, s))
	token, err := helper.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	second, err := helper.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	benToken, err := helper.Elevate(t.Context(), "ben", "pw")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token, body string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://helper"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := helper.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	base := "/v1/docker/containers/" + jfID + "/edit"

	// Preview to obtain a nonce.
	ins, err := edit.Inspect(t.Context(), "admin", jfID)
	if err != nil {
		t.Fatal(err)
	}
	sp := *ins.Spec
	sp.Env = []dockeredit.EnvVar{{Name: "TZ", Value: "UTC"}}
	var pv dockeredit.PreviewResult
	meta, err := helper.PreviewEdit(t.Context(), jfID, token, &dockeredit.PreviewRequest{Revision: ins.Revision, Spec: &sp, WaitSeconds: 30}, &pv)
	if err != nil || meta == nil || meta.Name != "jellyfin" || meta.ImageIDOld != ins.ImageID || pv.ConfirmNonce == "" {
		t.Fatalf("typed preview response or audit metadata invalid: %v", err)
	}
	pb, _ := json.Marshal(dockeredit.PreviewRequest{Revision: ins.Revision, Spec: &sp, WaitSeconds: 30})
	applyBody := `{"confirmNonce":"` + pv.ConfirmNonce + `","confirmName":"jellyfin"}`

	// F-2b: without a valid grant the nonce is not even looked at...
	if code, _ := do("POST", base+"/apply", "", applyBody); code != 403 {
		t.Errorf("apply without grant: %d", code)
	}
	if code, _ := do("POST", base+"/apply", strings.Repeat("A", 43), applyBody); code != 403 {
		t.Errorf("apply with unknown grant: %d", code)
	}
	// ...malformed bodies are rejected before the nonce...
	if code, _ := do("POST", base+"/apply", token, `{"confirmNonce":"`+pv.ConfirmNonce+`","confirmName":"jellyfin","x":1}`); code != 400 {
		t.Errorf("apply unknown field: %d", code)
	}
	if code, _ := do("POST", base+"/apply", token, `{"confirmNonce":"`+pv.ConfirmNonce+`","confirmName":"`+strings.Repeat("j", 2000)+`"}`); code != 400 {
		t.Errorf("apply oversized body: %d", code)
	}
	if code, _ := do("POST", "/v1/docker/containers/jellyfin/edit/apply", token, applyBody); code != 404 {
		t.Errorf("apply by name: %d", code)
	}
	// ...so the nonce is still valid; a valid grant of the same user but
	// another token consumes it and is denied (bound to the token hash).
	if code, _ := do("POST", base+"/apply", second, applyBody); code != 403 {
		t.Errorf("apply with another grant of the same user: %d", code)
	}
	if code, _ := do("POST", base+"/apply", token, applyBody); code != 403 {
		t.Errorf("nonce reusable after a denied attempt: %d", code)
	}

	// A fresh preview, then apply with the right grant.
	code, body := do("POST", base+"/preview", token, string(pb))
	if err := json.Unmarshal(body, &pv); err != nil || code != 200 {
		t.Fatalf("preview: %d %s", code, body)
	}
	code, body = do("POST", base+"/apply", token, `{"confirmNonce":"`+pv.ConfirmNonce+`","confirmName":"jellyfin"}`)
	var accepted struct{ JobID string }
	if err := json.Unmarshal(body, &accepted); err != nil || code != 202 || len(accepted.JobID) != 22 {
		t.Fatalf("apply: %d %s", code, body)
	}

	// While the job runs: lifecycle by full ID is locked, a second apply is busy.
	for _, action := range []string{"start", "stop", "restart"} {
		if code, _ := do("POST", "/containers/"+jfID+"/"+action, token, ""); code != 409 {
			t.Errorf("%s during edit: %d", action, code)
		}
	}
	// S-3: a container carrying the job label is locked even though its
	// ID is not in the lock set. A foreign job label is not locked, but
	// every labelled container takes the checked start, which waits for no
	// edit job: busy (image-pull spec §10.2 step 4).
	labelled, foreign := strings.Repeat("c", 64), strings.Repeat("d", 64)
	engine.others.Store(labelled, []byte(`{"Id":"`+labelled+`","Config":{"Labels":{"`+dockeredit.JobLabel+`":"`+accepted.JobID+`"}}}`))
	engine.others.Store(foreign, []byte(`{"Id":"`+foreign+`","Config":{"Labels":{"`+dockeredit.JobLabel+`":"BBBBBBBBBBBBBBBBBBBBBB"}}}`))
	if code, _ := do("POST", "/containers/"+labelled+"/start", token, ""); code != 409 {
		t.Errorf("start of a container with the open job label: %d", code)
	}
	if proxied != 0 {
		t.Errorf("locked lifecycle reached the proxy %d times", proxied)
	}
	if code, _ := do("POST", "/containers/"+foreign+"/start", token, ""); code != 409 || proxied != 0 {
		t.Errorf("start of a container with a foreign job label: %d (proxied %d)", code, proxied)
	}
	if code, _ := do("POST", base+"/preview", token, string(pb)); code != 422 {
		t.Errorf("preview of a locked container: %d", code)
	}
	if code, _ := do("GET", "/v1/docker/edit-jobs/"+accepted.JobID, benToken, ""); code != 404 {
		t.Errorf("status for another user: %d", code)
	}
	if code, _ := do("GET", "/v1/docker/edit-jobs/"+accepted.JobID, "", ""); code != 403 {
		t.Errorf("status without grant: %d", code)
	}

	close(engine.gate)
	// The job fails at its first Docker call and rolls back; Wait returns
	// once the job and the maintenance loop ended.
	cancel()
	edit.Wait()
	code, body = do("GET", "/v1/docker/edit-jobs/"+accepted.JobID, token, "")
	var st dockeredit.JobStatus
	if err := json.Unmarshal(body, &st); err != nil || code != 200 || st.Outcome == nil || *st.Outcome != dockeredit.OutcomeRolledBack {
		t.Fatalf("final status: %d %s", code, body)
	}
	if code, _ := do("POST", "/containers/"+jfID+"/stop", token, ""); code != 204 {
		t.Errorf("stop after rollback: %d", code)
	}

	mu.Lock()
	defer mu.Unlock()
	var ops []string
	for _, ev := range events {
		ops = append(ops, ev.Operation+":"+ev.Outcome)
		if strings.Contains(strings.Join(ev.Paths, ","), "UTC") || ev.Values["env.TZ"] != [2]string{} {
			t.Errorf("env value in audit: %+v", ev)
		}
	}
	joined := strings.Join(ops, " ")
	for _, want := range []string{"apply_start:denied", "apply_start:invalid", "apply_start:success", "apply_end:rolled_back"} {
		if !strings.Contains(joined, want) {
			t.Errorf("audit lacks %s: %s", want, joined)
		}
	}
	if strings.Join(lifecycle, ",") != "start locked,stop locked,restart locked,start locked,start failed,stop success" {
		t.Errorf("lifecycle audit = %q", lifecycle)
	}
}
