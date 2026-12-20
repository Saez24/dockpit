package helperapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Elevation, strict bodies, the fixed errors and the audit kind of the
// removal routes (stack-remove spec §2, §9).
func TestStackHelperRemoveRoutes(t *testing.T) {
	const uid = 123
	var events []dockeredit.AuditEvent
	edit := newStackRouteService(t, t.TempDir())
	edit.StackAcquire = func(context.Context) (func([]byte, string) (*dockeredit.StackDefinition, []dockeredit.StackFinding), func(), bool) {
		return func([]byte, string) (*dockeredit.StackDefinition, []dockeredit.StackFinding) { return nil, nil }, func() {}, true
	}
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
	nonce := strings.Repeat("N", 22)
	confirm := `{"confirmNonce":"` + nonce + `","confirmName":"media"}`
	preview, remove := stackRoute+"/media/remove/preview", stackRoute+"/media/remove"
	for _, tt := range []struct {
		name, path, token, body, contentType, want string
		status                                     int
		operation                                  string
	}{
		{"unelevated preview", preview, "", `{"deleteVolumes":false}`, "", "elevation_required", http.StatusForbidden, "stack_denied"},
		{"unelevated remove", remove, "", confirm, "", "elevation_required", http.StatusForbidden, "stack_denied"},
		{"wrong type", preview, token, `{"deleteVolumes":false}`, "text/plain", "invalid_input", http.StatusUnsupportedMediaType, "stack_remove_preview"},
		{"unknown field", preview, token, `{"deleteVolumes":false,"x":1}`, "", "invalid_input", http.StatusBadRequest, "stack_remove_preview"},
		{"missing field", preview, token, `{}`, "", "invalid_input", http.StatusBadRequest, "stack_remove_preview"},
		{"oversize", preview, token, `{"deleteVolumes":false}` + strings.Repeat(" ", dockeredit.MaxStackRemoveBody), "", "invalid_input", http.StatusBadRequest, "stack_remove_preview"},
		{"unknown stack", preview, token, `{"deleteVolumes":false}`, "", "stack_not_found", http.StatusNotFound, "stack_remove_preview"},
		{"unknown nonce", remove, token, confirm, "", "denied", http.StatusForbidden, "stack_remove_start"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events = nil
			w := stackCheckRequest(t, h, uid, tt.path, tt.token, tt.body, tt.contentType)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
				t.Fatalf("answer = %d %s, want %d %s", w.Code, w.Body.String(), tt.status, tt.want)
			}
			if len(events) != 1 || events[0].Operation != tt.operation || events[0].Kind != dockeredit.KindStackRemove {
				t.Fatalf("audit = %+v", events)
			}
			if b, _ := json.Marshal(events[0]); strings.Contains(string(b), nonce) {
				t.Error("audit contains the nonce")
			}
		})
	}
	// The peer check applies before anything else.
	r := httptest.NewRequest(http.MethodPost, remove, strings.NewReader(confirm))
	w := httptest.NewRecorder()
	events = nil
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || len(events) != 0 {
		t.Errorf("foreign peer = %d, audit %v", w.Code, events)
	}
}
