package helperapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/stackspec"
)

type stackRouteEngine struct{ *editEngine }

func (stackRouteEngine) ContainersByLabel(context.Context, ...string) ([]dockeredit.StackContainer, error) {
	return nil, nil
}

func (stackRouteEngine) NetworksByLabel(context.Context, ...string) ([]dockeredit.StackResource, error) {
	return nil, nil
}

func (stackRouteEngine) VolumesByLabel(context.Context, ...string) ([]dockeredit.StackResource, error) {
	return nil, nil
}

func (stackRouteEngine) NetworkList(context.Context) ([]dockeredit.StackNetworkInfo, error) {
	return []dockeredit.StackNetworkInfo{}, nil
}

const stackRoute = "/v1/docker/stacks"

func stackRouteRequest(t *testing.T, h http.Handler, uid uint32, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.WithValue(t.Context(), ctxKey{}, &syscall.Ucred{Uid: uid})
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func newStackRouteService(t *testing.T, stateDir string) *dockeredit.Service {
	t.Helper()
	if err := os.Chmod(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	service := &dockeredit.Service{Engine: stackRouteEngine{&editEngine{}}, StateDir: stateDir}
	ctx, cancel := context.WithCancel(t.Context())
	if err := service.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); service.Wait() })
	return service
}

// newIdleStackRouteService returns [newStackRouteService] after its first
// maintenance run. That run holds the job lock, so an import or discard
// that meets it is answered with 409 busy. It must be called inside a
// synctest bubble.
func newIdleStackRouteService(t *testing.T, stateDir string) *dockeredit.Service {
	t.Helper()
	service := newStackRouteService(t, stateDir)
	synctest.Wait()
	return service
}

func stackBody(t *testing.T, fields map[string]string) string {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ST-T-38 checks the whole D2 route catalogue even without the edit module.
func TestStackRoutesUnavailableAndPeerBoundary(t *testing.T) {
	const uid = 123
	service := &Server{ClientUID: uid, DockerProxy: http.NotFoundHandler()}
	h := service.Handler()
	for _, route := range []struct{ method, suffix string }{
		{"GET", ""}, {"GET", "/media"}, {"GET", "/media/status"},
		{"PUT", "/media"}, {"POST", "/media/discard/preview"}, {"POST", "/media/discard"},
		{"POST", "/media/import"}, {"POST", "/media/validate"}, {"POST", "/media/preview"}, {"POST", "/media/apply"},
		{"POST", "/media/update/preview"}, {"POST", "/media/update/apply"},
		{"GET", "/../stack-jobs/" + strings.Repeat("A", 22)},
	} {
		path := stackRoute + route.suffix
		if strings.HasPrefix(route.suffix, "/../") {
			path = "/v1/docker" + strings.TrimPrefix(route.suffix, "/..")
		}
		w := stackRouteRequest(t, h, uid, route.method, path, "", "")
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"stack_unavailable"`) {
			t.Errorf("%s %s = %d %s", route.method, route.suffix, w.Code, w.Body.String())
		}
	}
	if w := stackRouteRequest(t, h, uid+1, "GET", stackRoute, "", ""); w.Code != http.StatusForbidden {
		t.Errorf("wrong peer = %d", w.Code)
	}
	service.DockerProxy = nil
	if w := stackRouteRequest(t, service.Handler(), uid, "GET", stackRoute, "", ""); w.Code != http.StatusNotFound {
		t.Errorf("without Docker proxy = %d", w.Code)
	}
}

// SA-16 disables the module for an invalid stacks root without repairing it.
func TestStackRoutesRejectUntrustedRoot(t *testing.T) {
	for _, mode := range []string{"symlink", "permissions"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			path := filepath.Join(base, "stacks")
			if mode == "symlink" {
				if err := os.Symlink(t.TempDir(), path); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
			s := &Server{ClientUID: 123, Edit: newStackRouteService(t, base), DockerProxy: http.NotFoundHandler()}
			w := stackRouteRequest(t, s.Handler(), 123, "GET", stackRoute, "", "")
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "stack_unavailable") {
				t.Errorf("list with %s root = %d %s", mode, w.Code, w.Body.String())
			}
			fi, err := os.Lstat(path)
			if err != nil || mode == "symlink" && fi.Mode()&os.ModeSymlink == 0 || mode == "permissions" && fi.Mode().Perm() != 0o755 {
				t.Errorf("stack root modified: %v, %v", fi, err)
			}
		})
	}
}

func TestStackHelperImportRequiresElevationAndRedactsYAML(t *testing.T) {
	synctest.Test(t, testStackHelperImport)
}

func testStackHelperImport(t *testing.T) {
	const uid = 123
	const secret = "PRIVATE_IMPORT_TEST"
	var events []dockeredit.AuditEvent
	edit := newIdleStackRouteService(t, t.TempDir())
	edit.StackParse = stackspec.NewGate(nil).Definition
	s := &Server{
		ClientUID: uid, DockerProxy: http.NotFoundHandler(), Edit: edit,
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		EditAudit:        func(ev dockeredit.AuditEvent) { events = append(events, ev) },
	}
	h := s.Handler()
	token, ok := s.elevations.issue("admin", time.Now())
	if !ok {
		t.Fatal("grant refused")
	}
	path, body := stackRoute+"/media/import", stackBody(t, map[string]string{"yaml": secret + ": ["})
	for _, tt := range []struct {
		token string
		want  int
		op    string
	}{{"", http.StatusForbidden, "stack_denied"}, {token, http.StatusUnprocessableEntity, "stack_import"}} {
		w := stackRouteRequest(t, h, uid, "POST", path, tt.token, body)
		if w.Code != tt.want || strings.Contains(w.Body.String(), secret) {
			t.Errorf("import status = %d, want %d", w.Code, tt.want)
		}
		if len(events) == 0 || events[len(events)-1].Operation != tt.op {
			t.Errorf("import audit = %+v, want %s", events, tt.op)
		}
	}
	logged, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logged), secret) {
		t.Error("YAML leaked in the helper audit")
	}
}

func TestStackHelperRejectsReservedNameOnCreate(t *testing.T) {
	const uid = 123
	s := &Server{
		ClientUID: uid, DockerProxy: http.NotFoundHandler(), Edit: newStackRouteService(t, t.TempDir()),
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		StackParse:       stackspec.NewGate(nil).Findings,
	}
	token, ok := s.elevations.issue("admin", time.Now())
	if !ok {
		t.Fatal("grant refused")
	}
	body := stackBody(t, map[string]string{
		"yaml": "services:\n  app:\n    image: alpine:3.20\n", "baseRevision": "",
	})
	w := stackRouteRequest(t, s.Handler(), uid, "PUT", stackRoute+"/new", token, body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"error":"invalid_input"`) {
		t.Fatalf("create reserved stack = %d, body %s", w.Code, w.Body)
	}
}

// TestStackHelperDraftLifecycle covers elevation, stage handling, response
// projections, revision-bound discard and audit data on the socket routes.
func TestStackHelperDraftLifecycle(t *testing.T) {
	synctest.Test(t, testStackHelperDraftLifecycle)
}

func testStackHelperDraftLifecycle(t *testing.T) {
	const uid = 123
	const privateValue = "SECRET_VALUE_MUST_NOT_ENTER_AUDIT"
	var events []dockeredit.AuditEvent
	s := &Server{
		ClientUID: uid, DockerProxy: http.NotFoundHandler(), Edit: newIdleStackRouteService(t, t.TempDir()),
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		StackParse:       stackspec.NewGate(nil).Findings,
		EditAudit:        func(ev dockeredit.AuditEvent) { events = append(events, ev) },
	}
	h := s.Handler()
	token, ok := s.elevations.issue("admin", time.Now())
	if !ok {
		t.Fatal("grant refused")
	}
	for _, name := range []string{"..%2Foutside", "A", strings.Repeat("a", 33), "x-dockpit-bak-y"} {
		w := stackRouteRequest(t, h, uid, "PUT", stackRoute+"/"+name, token, `{"yaml":"services: {}"}`)
		if w.Code != http.StatusNotFound || len(events) != 0 {
			t.Errorf("invalid name %q = %d, audit = %+v", name, w.Code, events)
		}
	}
	draft := "services:\n  app:\n    image: alpine:3.20\n    environment:\n      DEMO: " + privateValue + "\n    privileged: true\n"
	body := stackBody(t, map[string]string{"yaml": draft, "baseRevision": ""})
	if w := stackRouteRequest(t, h, uid, "PUT", stackRoute+"/media", "", body); w.Code != http.StatusForbidden {
		t.Fatalf("unauthorized save = %d", w.Code)
	}
	for _, tt := range []struct {
		body, want string
		status     int
	}{
		{`{"yaml":"x","yaml":"y"}`, "invalid_input", http.StatusBadRequest},
		{`{"yaml":"x","unknown":true}`, "invalid_input", http.StatusBadRequest},
		{stackBody(t, map[string]string{"yaml": "services: ["}), "yaml_invalid", http.StatusUnprocessableEntity},
		{stackBody(t, map[string]string{"yaml": strings.Repeat("a", 256<<10+1)}), "yaml_too_large", http.StatusUnprocessableEntity},
	} {
		w := stackRouteRequest(t, h, uid, "PUT", stackRoute+"/media", token, tt.body)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
			t.Errorf("rejected save = %d %s, want %d %s", w.Code, w.Body.String(), tt.status, tt.want)
		}
	}
	w := stackRouteRequest(t, h, uid, "GET", stackRoute+"/media", token, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("invalid drafts were stored: %d", w.Code)
	}
	w = stackRouteRequest(t, h, uid, "PUT", stackRoute+"/media", token, body)
	var saved struct {
		Revision string
		Findings []struct{ Code string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || w.Code != http.StatusOK || len(saved.Revision) != 43 ||
		len(saved.Findings) != 1 || saved.Findings[0].Code != "privileged_forbidden" {
		t.Fatalf("save draft with stage 4+ finding = %d %s (%v)", w.Code, w.Body.String(), err)
	}
	w = stackRouteRequest(t, h, uid, "GET", stackRoute+"/media", "", "")
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), privateValue) {
		t.Errorf("unelevated get = %d %s", w.Code, w.Body.String())
	}
	w = stackRouteRequest(t, h, uid, "GET", stackRoute+"/media", token, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), privateValue) || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("elevated get = %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{stackRoute, stackRoute + "/media/status"} {
		w = stackRouteRequest(t, h, uid, "GET", path, "", "")
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), privateValue) || strings.Contains(w.Body.String(), "yaml") {
			t.Errorf("read-only %s = %d %s", path, w.Code, w.Body.String())
		}
	}
	w = stackRouteRequest(t, h, uid, "POST", stackRoute+"/media/discard/preview", token, "")
	var preview dockeredit.StackDiscardPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || w.Code != http.StatusOK || preview.Revision != saved.Revision || preview.Name != "media" {
		t.Fatalf("discard preview = %d %s (%v)", w.Code, w.Body.String(), err)
	}
	confirm := stackBody(t, map[string]string{"confirmNonce": preview.ConfirmNonce, "confirmName": "media"})
	w = stackRouteRequest(t, h, uid, "POST", stackRoute+"/media/discard", token, confirm)
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("discard = %d %s", w.Code, w.Body.String())
	}
	w = stackRouteRequest(t, h, uid, "GET", stackRoute+"/media", token, "")
	if w.Code != http.StatusNotFound {
		t.Errorf("get discarded stack = %d", w.Code)
	}
	for _, event := range events {
		b, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if event.Kind != dockeredit.KindStack || event.Name != "media" || event.RequestID == "" || strings.Contains(string(b), privateValue) ||
			strings.Contains(string(b), preview.ConfirmNonce) || strings.Contains(string(b), token) {
			t.Errorf("stack audit malformed or contains secret: %s", b)
		}
	}
	for _, operation := range []string{"stack_get", "stack_save", "stack_discard_preview", "stack_discard", "stack_denied"} {
		found := false
		for _, event := range events {
			if event.Operation == operation {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %s audit", operation)
		}
	}
}
