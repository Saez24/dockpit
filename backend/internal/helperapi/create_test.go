package helperapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func TestCreateRoutes(t *testing.T) {
	entries, err := dockeredit.ParseMountinfo(strings.NewReader("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n6 1 8:17 / /srv rw - ext4 /dev/sdb1 rw\n"))
	if err != nil {
		t.Fatal(err)
	}
	reserved, _ := dockeredit.ParseReservedPorts("8443/tcp")
	engine := &editEngine{container: readEditFixture(t, "inspect_jellyfin.json"), image: readEditFixture(t, "image_jellyfin.json")}
	var mu sync.Mutex
	var events []dockeredit.AuditEvent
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
	s := &Server{
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(u, p string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		Edit:             edit,
		EditAudit:        record,
	}
	helper := NewClient(startServer(t, s))
	token, err := helper.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token, ctype, body string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, "http://helper"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		resp, err := helper.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	ins, err := edit.Inspect(t.Context(), "admin", jfID)
	if err != nil {
		t.Fatal(err)
	}
	sp := *ins.Spec
	sp.Name = "jellyfin-2"
	sp.Ports = nil
	sp.Mounts = slices.DeleteFunc(slices.Clone(sp.Mounts), func(m dockeredit.Mount) bool { return m.Target == "/cache" })
	specJSON, _ := json.Marshal(&sp)
	preview := `{"spec":` + string(specJSON) + `,"waitSeconds":30}`
	const base = "/v1/docker/containers/create"

	if code, _ := do("POST", base+"/preview", "", "application/json", preview); code != 403 {
		t.Errorf("preview without grant: %d", code)
	}
	if code, _ := do("POST", base+"/preview", token, "text/plain", preview); code != 415 {
		t.Errorf("preview text/plain: %d", code)
	}
	for _, extra := range []string{`"duplicateOf":"` + jfID + `"`, `"revision":"x"`, `"containerId":"` + jfID + `"`, `"keepBackup":true`} {
		body := strings.Replace(preview, `"waitSeconds"`, extra+`,"waitSeconds"`, 1)
		if code, _ := do("POST", base+"/preview", token, "application/json", body); code != 400 {
			t.Errorf("preview with %s: %d", extra, code)
		}
	}
	if code, _ := do("POST", base+"/preview", token, "application/json", strings.Replace(preview, `"name":"jellyfin-2"`, `"name":"a-DockPit-BAK-b"`, 1)); code != 422 {
		t.Errorf("preview with reserved name: %d", code)
	}
	if code, _ := do("POST", base+"/preview", token, "application/json", strings.Replace(preview, `"name":"jellyfin-2"`, `"name":"jellyfin"`, 1)); code != 422 {
		t.Errorf("preview with taken name: %d", code)
	}

	// Typed client: preview, then an edit nonce at create apply and the
	// create nonce at edit apply are both denied (N11).
	var pv dockeredit.CreatePreviewResult
	meta, err := helper.PreviewCreate(t.Context(), token, &dockeredit.CreatePreviewRequest{Spec: &sp, WaitSeconds: 30}, &pv)
	if err != nil || meta == nil || meta.Kind != dockeredit.KindCreate || meta.Operation != "create_preview" || pv.ConfirmName != "jellyfin-2" || !pv.Impact.WillStart {
		t.Fatalf("create preview: %v, %+v, %+v", err, meta, pv)
	}
	var job EditJob
	_, err = helper.ApplyEdit(t.Context(), jfID, token, &dockeredit.ApplyRequest{ConfirmNonce: pv.ConfirmNonce, ConfirmName: "jellyfin-2"}, &job)
	var failure *EditFailure
	if !errors.As(err, &failure) || failure.Status != 403 {
		t.Errorf("create nonce at edit apply: %v", err)
	}
	editSpec := *ins.Spec
	editSpec.Env = []dockeredit.EnvVar{{Name: "TZ", Value: "UTC"}}
	var epv dockeredit.PreviewResult
	if _, err := helper.PreviewEdit(t.Context(), jfID, token, &dockeredit.PreviewRequest{Revision: ins.Revision, Spec: &editSpec, WaitSeconds: 30}, &epv); err != nil {
		t.Fatal(err)
	}
	_, err = helper.ApplyCreate(t.Context(), token, &dockeredit.ApplyRequest{ConfirmNonce: epv.ConfirmNonce, ConfirmName: "jellyfin"}, &job)
	if !errors.As(err, &failure) || failure.Status != 403 || failure.Code != "denied" {
		t.Errorf("edit nonce at create apply: %v", err)
	}

	// A fresh preview and apply; the fake engine fails create, so the job
	// ends rolled_back without anything to remove.
	if _, err := helper.PreviewCreate(t.Context(), token, &dockeredit.CreatePreviewRequest{Spec: &sp, Start: new(false), WaitSeconds: 30}, &pv); err != nil {
		t.Fatal(err)
	}
	if code, _ := do("POST", base+"/apply", token, "application/json", `{"confirmNonce":"`+pv.ConfirmNonce+`","confirmName":"jellyfin-2","duplicateOf":"`+jfID+`"}`); code != 400 {
		t.Errorf("apply with duplicateOf at the helper: %d", code)
	}
	meta, err = helper.ApplyCreate(t.Context(), token, &dockeredit.ApplyRequest{ConfirmNonce: pv.ConfirmNonce, ConfirmName: "jellyfin-2"}, &job)
	if err != nil || len(job.JobID) != 22 || meta == nil || meta.Operation != "create_apply_start" || meta.Kind != dockeredit.KindCreate {
		t.Fatalf("create apply: %v, %+v", err, meta)
	}
	cancel()
	edit.Wait()
	var st dockeredit.JobStatus
	if err := helper.EditStatus(t.Context(), job.JobID, token, &st); err != nil {
		t.Fatal(err)
	}
	if st.Kind != dockeredit.KindCreate || st.ContainerID != "" || st.Name != "jellyfin-2" || st.Outcome == nil || *st.Outcome != dockeredit.OutcomeRolledBack {
		t.Errorf("status = %+v", st)
	}

	mu.Lock()
	defer mu.Unlock()
	var ops []string
	for _, ev := range events {
		ops = append(ops, ev.Operation+":"+ev.Outcome+":"+ev.Kind)
	}
	joined := strings.Join(ops, " ")
	for _, want := range []string{"create_preview:denied:create", "create_preview:invalid:create", "create_preview:success:create",
		"create_apply_start:denied:create", "create_apply_start:invalid:create", "create_apply_start:success:create", "create_apply_end:rolled_back:create"} {
		if !strings.Contains(joined, want) {
			t.Errorf("audit lacks %s: %s", want, joined)
		}
	}
}
