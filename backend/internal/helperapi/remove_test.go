package helperapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// removeEngine is the jellyfin fixture, stopped; DELETE is recorded as the
// request line of removeCall and may block on gate.
type removeEngine struct {
	*editEngine
	mu    sync.Mutex
	lines []string
	gate  chan struct{} // nil: no blocking
	inDel chan struct{}
	gone  bool
}

func newRemoveEngine(t *testing.T) *removeEngine {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(readEditFixture(t, "inspect_jellyfin.json"), &m); err != nil {
		t.Fatal(err)
	}
	st := m["State"].(map[string]any)
	st["Status"], st["Running"], st["Pid"] = "exited", false, 0
	b, _ := json.Marshal(m)
	return &removeEngine{editEngine: &editEngine{container: b, image: readEditFixture(t, "image_jellyfin.json")}}
}

func (e *removeEngine) ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error) {
	e.mu.Lock()
	gone := e.gone
	e.mu.Unlock()
	if gone && id == jfID {
		return nil, dockeredit.ErrNotFound
	}
	return e.editEngine.ContainerInspect(ctx, id, size)
}

func (e *removeEngine) ContainerRemoveKeepVolumes(_ context.Context, id string) error {
	line, err := dockeredit.RemoveCallLine(id)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.lines = append(e.lines, line)
	gate, in := e.gate, e.inDel
	e.mu.Unlock()
	if gate != nil {
		close(in)
		<-gate
	}
	e.mu.Lock()
	e.gone = true
	e.mu.Unlock()
	return nil
}

func (e *removeEngine) removes() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.lines)
}

// noLabels is a label probe for unlabelled containers.
type noLabels struct{}

func (noLabels) ContainerLabels(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}

type removeEnv struct {
	srv    *Server
	engine *removeEngine
	client *Client
	token  string
	mu     sync.Mutex
	events []dockeredit.AuditEvent
}

func (env *removeEnv) add(ev dockeredit.AuditEvent) {
	env.mu.Lock()
	defer env.mu.Unlock()
	env.events = append(env.events, ev)
}

func (env *removeEnv) audit() []dockeredit.AuditEvent {
	env.mu.Lock()
	defer env.mu.Unlock()
	return slices.Clone(env.events)
}

// newRemoveEnv starts a helper with the Docker proxy and, if withEdit, the
// edit module on a stopped jellyfin.
func newRemoveEnv(t *testing.T, withEdit bool) *removeEnv {
	t.Helper()
	env := &removeEnv{engine: newRemoveEngine(t)}
	proxy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	env.srv = &Server{
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(string, string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		DockerProxy:      proxy,
		StartProbe:       noLabels{},
		EditAudit:        env.add,
	}
	if withEdit {
		entries, err := dockeredit.ParseMountinfo(strings.NewReader("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n6 1 8:17 / /srv rw - ext4 /dev/sdb1 rw\n"))
		if err != nil {
			t.Fatal(err)
		}
		env.srv.Edit = &dockeredit.Service{
			Engine: env.engine, Host: &editHost{table: dockeredit.NewMountTable(entries)},
			Policy: dockeredit.DefaultPolicy(), Roots: []string{"/srv"}, Audit: env.add,
		}
	}
	env.client = NewClient(startServer(t, env.srv))
	token, err := env.client.Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	env.token = token
	return env
}

func (env *removeEnv) do(t *testing.T, path, token, ctype, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://helper"+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := env.client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func errorBody(t *testing.T, r *http.Response) editErrorBody {
	t.Helper()
	var b editErrorBody
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		t.Fatalf("status %d: body not JSON: %v", r.StatusCode, err)
	}
	return b
}

var (
	rmPreviewPath = "/v1/docker/containers/" + jfID + "/remove/preview"
	rmPath        = "/v1/docker/containers/" + jfID + "/remove"
	rmBody        = `{"confirmNonce":"ABCDEFGHIJKLMNOPQRSTUV","confirmName":"jellyfin"}`
)

// RT-1, RT-23 over the socket: preview and remove through the client.
func TestRemoveRoutes(t *testing.T) {
	env := newRemoveEnv(t, true)
	var res dockeredit.RemovePreviewResult
	meta, err := env.client.RemovePreview(t.Context(), jfID, env.token, &res)
	if err != nil {
		t.Fatalf("RemovePreview: %v", err)
	}
	if meta == nil || meta.Operation != "remove_preview" || meta.Kind != dockeredit.KindRemove || meta.Outcome != "success" || len(meta.Mounts) != 3 {
		t.Errorf("preview audit meta = %+v", meta)
	}
	want := "DELETE /v1.44/containers/" + jfID + "?force=false&v=false"
	if !slices.Equal(res.Calls, []string{want}) || res.ConfirmName != "jellyfin" {
		t.Fatalf("preview = %+v", res)
	}
	meta, err = env.client.RemoveContainer(t.Context(), env.token, jfID, &dockeredit.ApplyRequest{ConfirmNonce: res.ConfirmNonce, ConfirmName: "jellyfin"})
	if err != nil {
		t.Fatalf("RemoveContainer: %v", err)
	}
	if meta == nil || meta.Operation != "remove" || meta.Outcome != dockeredit.RemoveOutcomeRemoved || meta.Name != "jellyfin" || len(meta.Mounts) != 3 {
		t.Errorf("remove audit meta = %+v", meta)
	}
	if got := env.engine.removes(); !slices.Equal(got, res.Calls) {
		t.Errorf("Docker saw %q, preview showed %q", got, res.Calls)
	}
	var ops []string
	for _, ev := range env.audit() {
		ops = append(ops, ev.Operation+":"+ev.Outcome)
		if ev.Kind != dockeredit.KindRemove {
			t.Errorf("event %s kind %q", ev.Operation, ev.Kind)
		}
	}
	if !slices.Equal(ops, []string{"remove_preview:success", "remove_start:started", "remove:removed"}) {
		t.Errorf("audit = %v", ops)
	}
	// The nonce is used up.
	_, err = env.client.RemoveContainer(t.Context(), env.token, jfID, &dockeredit.ApplyRequest{ConfirmNonce: res.ConfirmNonce, ConfirmName: "jellyfin"})
	var f *EditFailure
	if !errors.As(err, &f) || f.Status != 403 || f.Code != "denied" {
		t.Errorf("second remove = %v", err)
	}
}

// RT-17: edit module off.
func TestRemoveUnavailable(t *testing.T) {
	env := newRemoveEnv(t, false)
	for _, c := range []struct{ path, ctype, body string }{
		{rmPreviewPath, "", ""},
		{rmPath, "application/json", rmBody},
		{rmPreviewPath, "", "not read"},
	} {
		r := env.do(t, c.path, env.token, c.ctype, c.body)
		if b := errorBody(t, r); r.StatusCode != 503 || b.Error != dockeredit.ErrCodeRemoveUnavailable || r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %+v", c.path, r.StatusCode, b)
		}
	}
	for _, ev := range env.audit() {
		if ev.Outcome != "unavailable" || ev.Kind != dockeredit.KindRemove || ev.User != "admin" {
			t.Errorf("audit = %+v", ev)
		}
	}
	if len(env.audit()) != 3 {
		t.Errorf("%d audit events", len(env.audit()))
	}
	var res dockeredit.RemovePreviewResult
	_, err := env.client.RemovePreview(t.Context(), jfID, env.token, &res)
	var f *EditFailure
	if !errors.As(err, &f) || f.Status != 503 || f.Code != dockeredit.ErrCodeRemoveUnavailable {
		t.Errorf("client = %v", err)
	}
}

// RT-19, RT-21, elevation.
func TestRemoveRejections(t *testing.T) {
	env := newRemoveEnv(t, true)
	for _, id := range []string{"jellyfin", jfID[:12], strings.ToUpper(jfID), jfID + "a"} {
		for _, p := range []string{"/v1/docker/containers/" + id + "/remove/preview", "/v1/docker/containers/" + id + "/remove"} {
			r := env.do(t, p, env.token, "application/json", rmBody)
			if r.StatusCode != 404 || strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				t.Errorf("%s: %d", p, r.StatusCode)
			}
		}
	}
	if n := len(env.audit()); n != 0 {
		t.Errorf("invalid IDs audited: %d", n)
	}
	r := env.do(t, rmPreviewPath, "", "", "")
	if r.StatusCode != 403 {
		t.Errorf("preview without grant: %d", r.StatusCode)
	}
	if ev := env.audit(); len(ev) != 1 || ev[0].Outcome != "denied" || ev[0].Operation != "remove_preview" || ev[0].Kind != dockeredit.KindRemove {
		t.Errorf("denied audit = %+v", ev)
	}
	tests := []struct {
		path, ctype, body string
		status            int
	}{
		{rmPreviewPath, "application/json", "{}", 400},
		{rmPreviewPath, "", " ", 400},
		{rmPath, "application/json", strings.TrimSuffix(rmBody, "}") + `,"force":true}`, 400},
		{rmPath, "application/json", strings.TrimSuffix(rmBody, "}") + `,"v":true}`, 400},
		{rmPath, "application/json", strings.TrimSuffix(rmBody, "}") + `,"volumes":true}`, 400},
		{rmPath, "application/json", rmBody + strings.Repeat(" ", dockeredit.MaxApplyBody), 400},
		{rmPath, "text/plain", rmBody, 415},
		{rmPath, "", rmBody, 415},
	}
	for _, tt := range tests {
		r := env.do(t, tt.path, env.token, tt.ctype, tt.body)
		if r.StatusCode != tt.status || errorBody(t, r).Error != dockeredit.ErrCodeInvalid {
			t.Errorf("%s %q: %d", tt.path, tt.body, r.StatusCode)
		}
	}
	if len(env.engine.removes()) != 0 {
		t.Error("DELETE sent")
	}
	for _, ev := range env.audit()[1:] {
		if ev.Outcome != "invalid" {
			t.Errorf("audit = %+v", ev)
		}
	}
}

// RT-2 over the socket, RT-20: state and rate.
func TestRemoveRouteErrors(t *testing.T) {
	env := newRemoveEnv(t, true)
	env.engine.container = readEditFixture(t, "inspect_jellyfin.json") // running
	r := env.do(t, rmPreviewPath, env.token, "", "")
	if b := errorBody(t, r); r.StatusCode != 409 || b.Error != dockeredit.ErrCodeNotStopped || b.State != "running" {
		t.Errorf("running: %d %+v", r.StatusCode, b)
	}
	var last *http.Response
	for range 7 {
		last = env.do(t, rmPreviewPath, env.token, "", "")
	}
	if b := errorBody(t, last); last.StatusCode != 429 || b.Error != dockeredit.ErrCodeRateLimited || last.Header.Get("Retry-After") != "2" {
		t.Errorf("7th preview: %d %+v", last.StatusCode, b)
	}
}

// RM-6 on the helper side: every code has its fixed status; state and
// violations only with their code.
func TestRemoveErrorMapping(t *testing.T) {
	s := &Server{}
	tests := []struct {
		err    error
		status int
		retry  bool
	}{
		{&dockeredit.Error{Code: dockeredit.ErrCodeNotFound}, 404, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeDenied}, 403, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeInvalid}, 400, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeNotStopped, State: "paused"}, 409, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeEditInProgress}, 409, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeBusy, State: "running"}, 409, true},
		{&dockeredit.Error{Code: dockeredit.ErrCodeConflict}, 409, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeRemoveRefused, Violations: []dockeredit.Violation{{Code: "compose_managed", Project: "media"}}}, 422, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeRemoveUnsupported, Violations: []dockeredit.Violation{{Code: "x"}}}, 422, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeRateLimited}, 429, true},
		{&dockeredit.Error{Code: dockeredit.ErrCodeTooManyNonces}, 429, true},
		{&dockeredit.Error{Code: dockeredit.ErrCodeDockerError, Err: errors.New("raw docker text")}, 502, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeDockerUnavailable}, 503, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeRemoveUnavailable}, 503, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeRemoveTimeout}, 504, false},
		{&dockeredit.Error{Code: "policy_violation"}, 500, false},
		{&dockeredit.Error{Code: dockeredit.ErrCodeInternal, Err: dockeredit.ErrInvalidID}, 500, false},
		{errors.New("plain"), 500, false},
	}
	for _, tt := range tests {
		w := httptest.NewRecorder()
		s.removeError(w, httptest.NewRequest("POST", "/", nil), tt.err, nil)
		var b editErrorBody
		raw, _ := io.ReadAll(w.Body)
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		if w.Code != tt.status || (w.Header().Get("Retry-After") == "2") != tt.retry || strings.Contains(string(raw), "raw docker") {
			t.Errorf("%v: %d retry %q %s", tt.err, w.Code, w.Header().Get("Retry-After"), raw)
		}
		var e *dockeredit.Error
		if errors.As(tt.err, &e) {
			if (b.State != "") != (e.Code == dockeredit.ErrCodeNotStopped) || (len(b.Violations) > 0) != (e.Code == dockeredit.ErrCodeRemoveRefused) {
				t.Errorf("%s: body %s", e.Code, raw)
			}
		}
	}
}

// RT-22: a proxy start of the same container while DELETE runs.
func TestRemoveLocksProxyStart(t *testing.T) {
	env := newRemoveEnv(t, true)
	env.engine.gate, env.engine.inDel = make(chan struct{}), make(chan struct{})
	var res dockeredit.RemovePreviewResult
	if _, err := env.client.RemovePreview(t.Context(), jfID, env.token, &res); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := env.client.RemoveContainer(context.Background(), env.token, jfID, &dockeredit.ApplyRequest{ConfirmNonce: res.ConfirmNonce, ConfirmName: "jellyfin"})
		done <- err
	}()
	<-env.engine.inDel
	r := env.do(t, "/containers/"+jfID+"/start", env.token, "", "")
	if r.StatusCode != 409 {
		t.Errorf("proxy start during remove: %d", r.StatusCode)
	}
	close(env.engine.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r := env.do(t, "/containers/"+jfID+"/start", env.token, "", ""); r.StatusCode != 204 {
		t.Errorf("proxy start after remove reached the proxy with %d", r.StatusCode)
	}
}

// RT-25: client and server budgets.
func TestRemoveBudgets(t *testing.T) {
	if editTimeout := NewClient("/nonexistent").http.Timeout; dockeredit.RemovePreviewBudget >= editTimeout {
		t.Errorf("RemovePreviewBudget %v >= edit client %v", dockeredit.RemovePreviewBudget, editTimeout)
	}
	if dockeredit.RemoveBudget >= RemoveClientTimeout {
		t.Errorf("RemoveBudget %v >= client %v", dockeredit.RemoveBudget, RemoveClientTimeout)
	}
	if d := 5*time.Second + dockeredit.RemoveBudget + 2*time.Second; d > 58*time.Second || 58*time.Second >= ServerWriteTimeout {
		t.Errorf("5 s + RemoveBudget + 2 s = %v, server write timeout %v", d, ServerWriteTimeout)
	}
}

// The mux accepts every route at once (a pattern conflict panics).
func TestRemoveMuxRegistration(t *testing.T) {
	for _, s := range []*Server{
		{DockerProxy: http.NotFoundHandler()},
		{DockerProxy: http.NotFoundHandler(), Edit: &dockeredit.Service{}},
		{Edit: &dockeredit.Service{}},
	} {
		h := s.Handler()
		if h == nil {
			t.Fatal("no handler")
		}
	}
}

// FuzzRemovePathID: only full IDs reach the service.
func FuzzRemovePathID(f *testing.F) {
	for _, s := range []string{jfID, "jellyfin", jfID[:12], strings.ToUpper(jfID), jfID + "a", "", "../x"} {
		f.Add(s)
	}
	s := &Server{EditAudit: func(dockeredit.AuditEvent) { panic("audited") }}
	f.Fuzz(func(t *testing.T, id string) {
		if dockerFullID.MatchString(id) {
			return
		}
		for _, h := range []http.HandlerFunc{s.handleRemovePreview, s.handleRemove} {
			r := httptest.NewRequest("POST", "/", strings.NewReader(rmBody))
			r.SetPathValue("id", id)
			w := httptest.NewRecorder()
			h(w, r)
			if w.Code != 404 {
				t.Fatalf("id %q: %d", id, w.Code)
			}
		}
	})
}

// worstRemoveEvent returns a remove event far beyond every audit limit,
// filled with characters the JSON encoder escapes to 6 bytes.
func worstRemoveEvent() dockeredit.AuditEvent {
	heavy := func(tag string, n int) string { return tag + strings.Repeat("\x01<", n)[:n-len(tag)] }
	big := strings.Repeat("\x1f", 4096)
	ev := dockeredit.AuditEvent{Operation: "remove", Kind: "remove", Outcome: "removed", User: big, ContainerID: big,
		Name: big, ImageOld: big, ImageIDOld: big, Note: big, BackupName: big}
	for i := range dockeredit.MaxAuditPaths + 10 {
		ev.Mounts = append(ev.Mounts, dockeredit.AuditMount{Kind: "bind", Source: heavy(fmt.Sprintf("/s%d", i), 1024), Target: heavy(fmt.Sprintf("/t%d", i), 1024)})
	}
	for i := range dockeredit.MaxAuditCodes + 10 {
		ev.Codes = append(ev.Codes, heavy(fmt.Sprintf("c%d", i), 256))
	}
	return ev
}

// RC-2: the audit header of a maximal bounded event passes the client's
// response header limit and decodes to the bounded event.
func TestRemoveAuditHeaderLimit(t *testing.T) {
	if clientMaxResponseHeader < maxRemoveAuditHeader+16<<10 {
		t.Fatalf("client header limit %d below the audit header %d plus reserve", clientMaxResponseHeader, maxRemoveAuditHeader)
	}
	ev := worstRemoveEvent()
	v, ok := encodeRemoveAudit(ev)
	if !ok {
		t.Fatal("worst-case event not encodable")
	}
	if len(v) <= 16<<10 {
		t.Errorf("worst-case header only %d bytes; the test does not exceed 16 KiB", len(v))
	}
	bounded := ev
	bounded.Bound()
	if !bounded.Truncated {
		t.Fatal("event not at its limit")
	}
	sock := filepath.Join(t.TempDir(), "h.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(removeAuditHeader, v)
		w.WriteHeader(http.StatusNoContent)
	}))
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	meta, err := NewClient(sock).RemoveContainer(t.Context(), "tok", jfID, &dockeredit.ApplyRequest{ConfirmNonce: strings.Repeat("A", 22), ConfirmName: "x"})
	if err != nil {
		t.Fatalf("RemoveContainer: %v", err)
	}
	if meta == nil || !reflect.DeepEqual(*meta, bounded) {
		t.Fatalf("decoded event differs from the bounded event")
	}
}
