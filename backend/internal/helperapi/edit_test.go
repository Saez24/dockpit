package helperapi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

var (
	jfID  = strings.Repeat("a", 64)
	jfImg = "sha256:" + strings.Repeat("b", 64)
)

// editEngine serves the jellyfin fixture. Every mutating call waits for
// gate (if set) and then fails, so a job rolls back without touching the
// fixture.
type editEngine struct {
	container, image []byte
	gate             chan struct{}
	// others holds further inspect documents by full ID (string -> []byte).
	others sync.Map
	// changes is the answer of /changes, "[]" if empty.
	changes string
}

func (e *editEngine) ContainerChanges(context.Context, string) ([]byte, error) {
	return []byte(cmp.Or(e.changes, "[]")), nil
}

func (e *editEngine) ImageTag(ctx context.Context, _, _ string) error { return e.write(ctx) }

func (e *editEngine) write(ctx context.Context) error {
	if e.gate != nil {
		select {
		case <-e.gate:
		case <-ctx.Done():
		}
	}
	return dockeredit.ErrEngine
}
func (e *editEngine) ContainersByJob(context.Context, string) ([]dockeredit.ContainerSummary, error) {
	return nil, nil
}
func (e *editEngine) ContainerSetRestart(ctx context.Context, _ string, _ dockeredit.DockerRestartPolicy) error {
	return e.write(ctx)
}
func (e *editEngine) ContainerStop(ctx context.Context, _ string, _ int) error { return e.write(ctx) }
func (e *editEngine) ContainerRename(ctx context.Context, _, _ string) error   { return e.write(ctx) }
func (e *editEngine) ContainerCreate(ctx context.Context, _ string, _ []byte) (string, error) {
	return "", e.write(ctx)
}
func (e *editEngine) ContainerStart(ctx context.Context, _ string) error   { return e.write(ctx) }
func (e *editEngine) ContainerRestart(ctx context.Context, _ string) error { return e.write(ctx) }
func (e *editEngine) ContainerRemove(ctx context.Context, _ string, _ bool) error {
	return e.write(ctx)
}

func (e *editEngine) Version(context.Context) (dockeredit.VersionInfo, error) {
	return dockeredit.VersionInfo{APIVersion: "1.57", MinAPIVersion: "1.40"}, nil
}
func (e *editEngine) Info(context.Context) (dockeredit.EngineInfo, error) {
	return dockeredit.EngineInfo{DockerRootDir: "/var/lib/docker"}, nil
}
func (e *editEngine) ContainerInspect(_ context.Context, id string, _ bool) ([]byte, error) {
	if id == jfID {
		return e.container, nil
	}
	if b, ok := e.others.Load(id); ok {
		return b.([]byte), nil
	}
	return nil, dockeredit.ErrNotFound
}
func (e *editEngine) ImageInspect(_ context.Context, ref string) ([]byte, error) {
	if ref == jfImg || ref == "jellyfin/jellyfin:10.10" {
		return e.image, nil
	}
	return nil, dockeredit.ErrNotFound
}
func (e *editEngine) NetworkInspect(context.Context, string) ([]byte, error) {
	return nil, dockeredit.ErrNotFound
}
func (e *editEngine) VolumeInspect(_ context.Context, name string) ([]byte, error) {
	return []byte(`{"Name":"` + name + `","Driver":"local"}`), nil
}
func (e *editEngine) ContainerList(context.Context) ([]dockeredit.ContainerSummary, error) {
	return []dockeredit.ContainerSummary{{ID: jfID, Names: []string{"/jellyfin"}, State: "running"}}, nil
}
func (e *editEngine) ContainerListMax(ctx context.Context, _ int64) ([]dockeredit.ContainerSummary, error) {
	return e.ContainerList(ctx)
}
func (e *editEngine) ContainerRemoveKeepVolumes(ctx context.Context, _ string) error {
	return e.write(ctx)
}

// editHost is a hermetic host: one root file system plus /srv.
type editHost struct{ table *dockeredit.MountTable }

func (h *editHost) Mounts(context.Context) (*dockeredit.MountTable, *dockeredit.MountTable, error) {
	return h.table, h.table, nil
}
func (h *editHost) Accounts() (dockeredit.Accounts, dockeredit.LoginDefs, error) {
	return dockeredit.PasswdFile{}, dockeredit.DefaultLoginDefs, nil
}
func (h *editHost) Walker() dockeredit.PathWalker { return walkerFunc(h.walk) }
func (h *editHost) walk(p string, _ dockeredit.TrustRule) (dockeredit.WalkResult, error) {
	m, _ := h.table.MountFor(p)
	return dockeredit.WalkResult{IsDir: true, MntID: m.ID}, nil
}
func (h *editHost) Ports() (dockeredit.PortSet, error) { return dockeredit.PortSet{}, nil }
func (h *editHost) Addrs() ([]netip.Addr, error)       { return nil, nil }
func (h *editHost) NumCPU() int                        { return 4 }
func (h *editHost) ContainerMounts(context.Context, int) (*dockeredit.MountTable, error) {
	return h.table, nil
}
func (h *editHost) Devices() (dockeredit.DirLister, dockeredit.DeviceStatFunc) {
	return dockeredit.ListDir, dockeredit.LstatDevice
}

type walkerFunc func(string, dockeredit.TrustRule) (dockeredit.WalkResult, error)

func (f walkerFunc) Walk(p string, r dockeredit.TrustRule) (dockeredit.WalkResult, error) {
	return f(p, r)
}

func readEditFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../dockeredit/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// startIdleEditService starts edit and returns after its first maintenance
// run, which holds the job lock: an apply that meets it is answered with
// 409 busy. The returned cancel ends the service; callers then use
// [dockeredit.Service.Wait]. It must be called inside a synctest bubble,
// before the test server starts: a goroutine blocked on the network would
// keep synctest.Wait from returning.
func startIdleEditService(t *testing.T, edit *dockeredit.Service) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	if err := edit.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); edit.Wait() })
	synctest.Wait()
	return cancel
}

func TestEditRoutes(t *testing.T) {
	entries, err := dockeredit.ParseMountinfo(strings.NewReader("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n6 1 8:17 / /srv rw - ext4 /dev/sdb1 rw\n"))
	if err != nil {
		t.Fatal(err)
	}
	reserved, _ := dockeredit.ParseReservedPorts("8443/tcp")
	edit := &dockeredit.Service{
		Engine:   &editEngine{container: readEditFixture(t, "inspect_jellyfin.json"), image: readEditFixture(t, "image_jellyfin.json")},
		Host:     &editHost{table: dockeredit.NewMountTable(entries)},
		Policy:   dockeredit.DefaultPolicy(),
		Roots:    []string{"/srv"},
		Reserved: reserved,
	}
	audit := make(chan dockeredit.AuditEvent, 16)
	s := &Server{
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(u, p string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		Edit:             edit,
		EditAudit:        func(ev dockeredit.AuditEvent) { audit <- ev },
	}
	sock := startServer(t, s)
	helper := NewClient(sock)
	token, err := helper.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token, ctype, body string) *http.Response {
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
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	base := "/v1/docker/containers/" + jfID + "/edit"

	if r := do("GET", base, "", "", ""); r.StatusCode != 403 {
		t.Errorf("inspect without grant: %d", r.StatusCode)
	}
	if ev := <-audit; ev.Outcome != "denied" || ev.Operation != "inspect" {
		t.Errorf("denied audit = %+v", ev)
	}
	if r := do("GET", "/v1/docker/containers/jellyfin/edit", token, "", ""); r.StatusCode != 404 {
		t.Errorf("inspect by name: %d", r.StatusCode)
	}

	r := do("GET", base, token, "", "")
	var ins dockeredit.InspectResult
	if err := json.NewDecoder(r.Body).Decode(&ins); err != nil || r.StatusCode != 200 || !ins.Editable {
		t.Fatalf("inspect: %d %+v %v", r.StatusCode, ins, err)
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Error("inspect response cacheable")
	}
	<-audit

	if r := do("POST", base+"/preview", token, "text/plain", "{}"); r.StatusCode != 415 {
		t.Errorf("preview text/plain: %d", r.StatusCode)
	}
	if r := do("POST", base+"/preview", token, "application/json", `{"spec":{},"apply":true}`); r.StatusCode != 400 {
		t.Errorf("preview unknown field: %d", r.StatusCode)
	}
	<-audit

	body := func(mod func(sp *dockeredit.EditSpec)) string {
		sp := *ins.Spec
		if mod != nil {
			mod(&sp)
		}
		b, _ := json.Marshal(dockeredit.PreviewRequest{Revision: ins.Revision, Spec: &sp, WaitSeconds: 30})
		return string(b)
	}
	r = do("POST", base+"/preview", token, "application/json", body(nil))
	var eb editErrorBody
	json.NewDecoder(r.Body).Decode(&eb)
	if r.StatusCode != 422 || eb.Error != "invalid_input" || len(eb.Violations) != 1 || eb.Violations[0].Code != "no_changes" {
		t.Errorf("no changes: %d %+v", r.StatusCode, eb)
	}
	<-audit

	r = do("POST", base+"/preview", token, "application/json", body(func(sp *dockeredit.EditSpec) {
		sp.Env = []dockeredit.EnvVar{{Name: "TZ", Value: "UTC"}}
	}))
	var pv dockeredit.PreviewResult
	if err := json.NewDecoder(r.Body).Decode(&pv); err != nil || r.StatusCode != 200 || len(pv.ConfirmNonce) != 22 {
		t.Fatalf("preview: %d %+v %v", r.StatusCode, pv, err)
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Error("preview response cacheable")
	}
	if ev := <-audit; ev.Outcome != "success" || ev.User != "admin" || len(ev.Paths) == 0 {
		t.Errorf("preview audit = %+v", ev)
	}

	// elevate/drop invalidates the confirmation.
	if err := helper.DropElevation(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if _, err := edit.Nonces.Take(pv.ConfirmNonce, "admin", sha256Of(token), dockeredit.KindEdit, jfID, time.Now()); err == nil {
		t.Error("nonce still valid after elevate/drop")
	}
	if r := do("GET", base, token, "", ""); r.StatusCode != 403 {
		t.Errorf("inspect after drop: %d", r.StatusCode)
	}
}

func sha256Of(s string) [32]byte { return sha256.Sum256([]byte(s)) }

// TestEditAuditBounds checks A4: the helper's sink receives a bounded
// event, whatever the caller passes in.
func TestEditAuditBounds(t *testing.T) {
	var got []dockeredit.AuditEvent
	s := &Server{EditAudit: func(ev dockeredit.AuditEvent) { got = append(got, ev) }}
	paths := make([]string, 300)
	for i := range paths {
		paths[i] = fmt.Sprintf("ports[%d/tcp]", i)
	}
	s.editAudit(dockeredit.AuditEvent{Operation: "preview", Paths: paths})
	if len(got) != 1 {
		t.Fatalf("sink called %d times, want 1", len(got))
	}
	if n, d := len(got[0].Paths), got[0].PathsDropped; n > dockeredit.MaxAuditPaths || d < 300-dockeredit.MaxAuditPaths {
		t.Errorf("sink got %d paths, %d dropped; want <= %d, >= %d", n, d, dockeredit.MaxAuditPaths, 300-dockeredit.MaxAuditPaths)
	}
	if paths[299] != "ports[299/tcp]" {
		t.Error("editAudit modified the caller's slice")
	}
}

// TestWriteEditResultBoundsAudit checks A3 for the envelope to dockpitd:
// a huge event is bounded before encoding, so the envelope keeps the audit
// part instead of falling back to the plain result.
func TestWriteEditResultBoundsAudit(t *testing.T) {
	big := strings.Repeat("\x01<", 2048)
	ev := dockeredit.AuditEvent{Operation: "apply_start", Values: map[string][2]string{}}
	for i := range 4096 {
		p := fmt.Sprintf("ports[%d/tcp]", i) + big
		ev.Paths = append(ev.Paths, p)
		ev.Values[p] = [2]string{big, big}
	}
	r := httptest.NewRequest("POST", "/v1/docker/containers/x/edit/apply", nil)
	r.Header.Set(editAuditHeader, "1")
	w := httptest.NewRecorder()
	writeEditResult(w, r, http.StatusAccepted, map[string]string{"jobId": "j"}, &ev)
	var env struct {
		Result json.RawMessage        `json:"result"`
		Audit  *dockeredit.AuditEvent `json:"audit"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Audit == nil {
		t.Fatalf("envelope without audit (%d bytes): %v", w.Body.Len(), err)
	}
	if n := w.Body.Len() - len(env.Result); n > dockeredit.MaxAuditEventBytes {
		t.Errorf("audit part = %d bytes, want <= %d", n, dockeredit.MaxAuditEventBytes)
	}
	if !env.Audit.Truncated || env.Audit.PathsDropped == 0 {
		t.Errorf("audit truncated %v, paths dropped %d; want marked", env.Audit.Truncated, env.Audit.PathsDropped)
	}
	// A3-2: the values lost for size travel with the envelope.
	if want := len(ev.Values) - len(env.Audit.Values); env.Audit.ValuesDropped != want || want == 0 {
		t.Errorf("audit values dropped = %d, want %d (> 0)", env.Audit.ValuesDropped, want)
	}
	if len(ev.Paths) != 4096 || len(ev.Values) != 4096 {
		t.Error("writeEditResult modified the caller's event")
	}
}

// engineProbe reads labels from an editEngine like HTTPLabelProbe would.
type engineProbe struct{ e *editEngine }

func (p engineProbe) ContainerLabels(ctx context.Context, id string) (map[string]string, error) {
	raw, err := p.e.ContainerInspect(ctx, id, false)
	if errors.Is(err, dockeredit.ErrNotFound) {
		return nil, ErrContainerNotFound
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		Config struct{ Labels map[string]string }
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Config.Labels, nil
}

// CU-T-17, CU-T-18: the update routes need the grant and pass the codes of
// the update check through the client.
func TestContainerUpdateRoutes(t *testing.T) {
	edit := &dockeredit.Service{
		Engine: &editEngine{container: readEditFixture(t, "inspect_jellyfin.json"), image: readEditFixture(t, "image_jellyfin.json")},
		Policy: dockeredit.DefaultPolicy(),
	}
	audit := make(chan dockeredit.AuditEvent, 16)
	s := &Server{
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(u, p string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		Edit:             edit,
		EditAudit:        func(ev dockeredit.AuditEvent) { audit <- ev },
	}
	helper := NewClient(startServer(t, s))
	token, err := helper.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	preview := &dockeredit.UpdatePreviewRequest{RemoteDigest: "sha256:" + strings.Repeat("d", 64), WaitSeconds: 30}
	apply := &dockeredit.UpdateApplyRequest{ConfirmNonce: "abcdefghijklmnopqrstuv", ConfirmName: "jellyfin"}
	failure := func(err error, status int, code string) {
		t.Helper()
		var f *EditFailure
		if !errors.As(err, &f) || f.Status != status || f.Code != code {
			t.Errorf("err = %v %+v, want %d %s", err, f, status, code)
		}
	}

	var res dockeredit.UpdatePreviewResult
	var job EditJob
	_, err = helper.PreviewUpdate(t.Context(), jfID, "", preview, &res)
	failure(err, 403, "elevation_required")
	_, err = helper.ApplyUpdate(t.Context(), jfID, "", apply, &job)
	failure(err, 403, "elevation_required")
	for range 2 {
		if ev := <-audit; ev.Outcome != "denied" {
			t.Errorf("audit = %+v", ev)
		}
	}
	_, err = helper.PreviewUpdate(t.Context(), jfID, token, preview, &res)
	failure(err, 422, dockeredit.ErrCodeCheckDisabled)
	if ev := <-audit; ev.Kind != dockeredit.KindUpdate || ev.Operation != "update_preview" {
		t.Errorf("audit = %+v", ev)
	}
	_, err = helper.ApplyUpdate(t.Context(), jfID, token, apply, &job)
	failure(err, 403, dockeredit.ErrCodeDenied)
}
