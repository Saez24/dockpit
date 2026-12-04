package helperapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/stackspec"
)

// TestStackHelperValidatePreview covers elevation, body limits, strict
// decoding and the fixed error mapping of validate and preview (§8, §9, §14).
func TestStackHelperValidatePreview(t *testing.T) {
	const uid = 123
	const privateValue = "SECRET_VALUE_MUST_NOT_ENTER_AUDIT"
	var events []dockeredit.AuditEvent
	gate := stackspec.NewGate(nil)
	edit := newStackRouteService(t, t.TempDir())
	edit.StackParse = gate.Definition
	edit.Engine.(stackRouteEngine).image = []byte(`{"Id":`)
	s := &Server{
		ClientUID: uid, DockerProxy: http.NotFoundHandler(), Edit: edit,
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		StackParse:       gate.Findings,
		EditAudit:        func(ev dockeredit.AuditEvent) { events = append(events, ev) },
	}
	h := s.Handler()
	token, ok := s.elevations.issue("admin", time.Now())
	if !ok {
		t.Fatal("grant refused")
	}
	draft := "services:\n  app:\n    image: alpine:3.20\n    environment:\n      DEMO: " + privateValue + "\n"
	validate := stackBody(t, map[string]string{"yaml": draft})
	saved := stackRouteRequest(t, h, uid, "PUT", stackRoute+"/media", token, stackBody(t, map[string]string{"yaml": draft, "baseRevision": ""}))
	var rev struct{ Revision string }
	if err := json.Unmarshal(saved.Body.Bytes(), &rev); err != nil || saved.Code != http.StatusOK {
		t.Fatalf("save = %d %s", saved.Code, saved.Body.String())
	}
	preview := func(revision string, wait int) string {
		return fmt.Sprintf(`{"revision":%q,"waitSeconds":%d,"keepBackup":false}`, revision, wait)
	}
	stale := strings.Repeat("A", 43)
	for _, tt := range []struct {
		name, path, token, body, contentType, want string
		status                                     int
	}{
		{"validate unelevated", "/media/validate", "", validate, "", "elevation_required", http.StatusForbidden},
		{"preview unelevated", "/media/preview", "", preview(rev.Revision, 30), "", "elevation_required", http.StatusForbidden},
		{"validate wrong type", "/media/validate", token, validate, "text/plain", "invalid_input", http.StatusUnsupportedMediaType},
		{"validate unknown field", "/media/validate", token, `{"yaml":"x","extra":1}`, "", "invalid_input", http.StatusBadRequest},
		{"validate duplicate key", "/media/validate", token, `{"yaml":"x","yaml":"y"}`, "", "invalid_input", http.StatusBadRequest},
		{"validate missing yaml", "/media/validate", token, `{}`, "", "invalid_input", http.StatusBadRequest},
		{"validate oversize", "/media/validate", token, `{"yaml":"` + strings.Repeat("a", dockeredit.MaxStackValidateBody) + `"}`, "", "invalid_input", http.StatusBadRequest},
		{"preview oversize", "/media/preview", token, preview(rev.Revision, 30) + strings.Repeat(" ", dockeredit.MaxStackPreviewBody), "", "invalid_input", http.StatusBadRequest},
		{"preview trailing data", "/media/preview", token, preview(rev.Revision, 30) + "{}", "", "invalid_input", http.StatusBadRequest},
		{"preview wait too short", "/media/preview", token, preview(rev.Revision, 9), "", "invalid_value", http.StatusUnprocessableEntity},
		{"preview stale revision", "/media/preview", token, preview(stale, 30), "", "stack_revision_conflict", http.StatusConflict},
		{"preview unknown stack", "/other/preview", token, preview(rev.Revision, 30), "", "stack_not_found", http.StatusNotFound},
		// Validate continues past missing images; without netlink it fails closed.
		{"preview image missing", "/media/preview", token, preview(rev.Revision, 30), "", `"missingImages":[{"service":"app","ref":"alpine:3.20"}]`, http.StatusUnprocessableEntity},
		{"validate without netlink", "/media/validate", token, validate, "", "stack_unsupported", http.StatusUnprocessableEntity},
		{"validate malformed image inspect", "/media/validate", token, stackBody(t, map[string]string{"yaml": strings.Replace(draft, "alpine:3.20", "jellyfin/jellyfin:10.10", 1)}), "", "stack_unsupported", http.StatusUnprocessableEntity},
		{"validate invalid yaml", "/media/validate", token, stackBody(t, map[string]string{"yaml": "services: ["}), "", `"valid":false`, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events = nil
			// At most five cases reach the shared stackGate (6/min per user).
			w := stackCheckRequest(t, h, uid, stackRoute+tt.path, tt.token, tt.body, tt.contentType)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
				t.Fatalf("POST %s = %d %s, want %d %s", tt.path, w.Code, w.Body.String(), tt.status, tt.want)
			}
			if strings.Contains(w.Body.String(), privateValue) {
				t.Error("response contains an environment value")
			}
			if len(events) != 1 {
				t.Fatalf("audit events = %+v, want exactly one", events)
			}
			if b, _ := json.Marshal(events[0]); strings.Contains(string(b), privateValue) {
				t.Error("audit contains an environment value")
			}
		})
	}
}

func stackCheckRequest(t *testing.T, h http.Handler, uid uint32, path, token, body, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	if contentType == "" {
		return stackRouteRequest(t, h, uid, "POST", path, token, body)
	}
	ctx := context.WithValue(t.Context(), ctxKey{}, &syscall.Ucred{Uid: uid})
	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
