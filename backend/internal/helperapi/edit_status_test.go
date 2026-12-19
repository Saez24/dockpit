package helperapi

import (
	"crypto/sha256"
	"net/http"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// TestEditStatusDoesNotExtendElevation covers CU-11: polling an edit or
// create job reads the grant with peek(), and only a denied poll is audited.
func TestEditStatusDoesNotExtendElevation(t *testing.T) {
	const uid = 123
	const path = "/v1/docker/edit-jobs/abcdefghijklmnopqrstuv"
	var events []dockeredit.AuditEvent
	s := &Server{
		ClientUID: uid, DockerProxy: http.NotFoundHandler(), Edit: newStackRouteService(t, t.TempDir()),
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		EditAudit:        func(ev dockeredit.AuditEvent) { events = append(events, ev) },
	}
	h := s.Handler()
	// Issued in the past: an extension would be visible in the deadline.
	token, ok := s.elevations.issue("admin", time.Now().Add(-elevationIdle+time.Minute))
	if !ok {
		t.Fatal("grant refused")
	}
	key := sha256.Sum256([]byte(token))
	before := s.elevations.grants[key].expires
	for range 3 {
		// The unknown job passes the grant check and ends as not_found.
		if w := stackRouteRequest(t, h, uid, http.MethodGet, path, token, ""); w.Code != http.StatusNotFound {
			t.Fatalf("status = %d %s", w.Code, w.Body)
		}
	}
	if got := s.elevations.grants[key].expires; !got.Equal(before) {
		t.Errorf("polling moved the deadline from %v to %v", before, got)
	}
	if len(events) != 0 {
		t.Errorf("audit of allowed polls = %+v", events)
	}
	expired, ok := s.elevations.issue("admin", time.Now().Add(-elevationIdle))
	if !ok {
		t.Fatal("grant refused")
	}
	if w := stackRouteRequest(t, h, uid, http.MethodGet, path, expired, ""); w.Code != http.StatusForbidden {
		t.Errorf("expired grant = %d %s", w.Code, w.Body)
	}
	if len(events) != 1 || events[0].Operation != "status" || events[0].Outcome != "denied" {
		t.Errorf("audit = %+v", events)
	}
}
