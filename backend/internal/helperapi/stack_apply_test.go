package helperapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// TestStackHelperApplyAndJob covers elevation, strict bodies, the nonce
// check and the fixed errors of apply, and the job status route with
// peek() elevation, user binding and denied-only audit (§8, §11.6).
func TestStackHelperApplyAndJob(t *testing.T) {
	const uid = 123
	var events []dockeredit.AuditEvent
	edit := newStackRouteService(t, t.TempDir())
	edit.StackAcquire = func(ctx context.Context) (func([]byte, string) (*dockeredit.StackDefinition, []dockeredit.StackFinding), func(), bool) {
		return nil, nil, false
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
	body := `{"confirmNonce":"` + nonce + `","confirmName":"media"}`
	for _, tt := range []struct {
		name, token, body, contentType, want string
		status                               int
		outcome                              string
	}{
		{"unelevated", "", body, "", "elevation_required", http.StatusForbidden, "denied"},
		{"wrong type", token, body, "text/plain", "invalid_input", http.StatusUnsupportedMediaType, "invalid"},
		{"unknown field", token, `{"confirmNonce":"` + nonce + `","confirmName":"media","x":1}`, "", "invalid_input", http.StatusBadRequest, "invalid"},
		{"short nonce", token, `{"confirmNonce":"abc","confirmName":"media"}`, "", "invalid_input", http.StatusBadRequest, "invalid"},
		{"oversize", token, body + strings.Repeat(" ", dockeredit.MaxApplyBody), "", "invalid_input", http.StatusBadRequest, "invalid"},
		// Parse slots busy: 429 before the nonce is looked at (SA-8.1).
		{"parse slots busy", token, body, "", "rate_limited", http.StatusTooManyRequests, "rate_limited"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events = nil
			w := stackCheckRequest(t, h, uid, stackRoute+"/media/apply", tt.token, tt.body, tt.contentType)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
				t.Fatalf("apply = %d %s, want %d %s", w.Code, w.Body.String(), tt.status, tt.want)
			}
			if len(events) != 1 || events[0].Outcome != tt.outcome || events[0].Kind != dockeredit.KindStack {
				t.Fatalf("audit = %+v", events)
			}
			if b, _ := json.Marshal(events[0]); strings.Contains(string(b), nonce) {
				t.Error("audit contains the nonce")
			}
		})
	}
	// With a free slot the unknown nonce is denied.
	edit.StackAcquire = func(ctx context.Context) (func([]byte, string) (*dockeredit.StackDefinition, []dockeredit.StackFinding), func(), bool) {
		return func([]byte, string) (*dockeredit.StackDefinition, []dockeredit.StackFinding) { return nil, nil }, func() {}, true
	}
	if w := stackCheckRequest(t, h, uid, stackRoute+"/media/apply", token, body, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"denied"`) {
		t.Errorf("apply with unknown nonce = %d %s", w.Code, w.Body.String())
	}

	jobs := "/v1/docker/stack-jobs/"
	events = nil
	if w := stackRouteRequest(t, h, uid, "GET", jobs+"short", token, ""); w.Code != http.StatusNotFound || len(events) != 0 {
		t.Errorf("invalid job id = %d, audit %v", w.Code, events)
	}
	if w := stackRouteRequest(t, h, uid, "GET", jobs+strings.Repeat("A", 22), "", ""); w.Code != http.StatusForbidden || len(events) != 1 || events[0].Outcome != "denied" {
		t.Errorf("unelevated status = %d, audit %+v", w.Code, events)
	}
	events = nil
	expiry := func() time.Time {
		s.elevations.mu.Lock()
		defer s.elevations.mu.Unlock()
		return s.elevations.grants[sha256.Sum256([]byte(token))].expires
	}
	before := expiry()
	time.Sleep(2 * time.Millisecond)
	if w := stackRouteRequest(t, h, uid, "GET", jobs+strings.Repeat("A", 22), token, ""); w.Code != http.StatusNotFound || len(events) != 0 {
		t.Errorf("unknown job = %d %s, audit %v", w.Code, w.Body.String(), events)
	}
	if after := expiry(); !after.Equal(before) {
		t.Errorf("status polling extended the grant: %v -> %v (IP-1)", before, after)
	}
}

// CU-T-17: elevation, strict bodies and the fixed errors of the stack update
// routes.
func TestStackHelperUpdateRoutes(t *testing.T) {
	const uid = 123
	var events []dockeredit.AuditEvent
	edit := newStackRouteService(t, t.TempDir())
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
	preview := `{"updates":[{"ref":"docker.io/library/nginx:latest","remoteDigest":"sha256:` + strings.Repeat("d", 64) + `"}],"waitSeconds":30,"keepBackup":false}`
	apply := `{"confirmNonce":"` + strings.Repeat("N", 22) + `","confirmName":"media"}`
	for _, tt := range []struct {
		name, route, token, body, contentType, want string
		status                                      int
	}{
		{"preview unelevated", "preview", "", preview, "", "elevation_required", http.StatusForbidden},
		{"apply unelevated", "apply", "", apply, "", "elevation_required", http.StatusForbidden},
		{"wrong type", "preview", token, preview, "text/plain", "invalid_input", http.StatusUnsupportedMediaType},
		{"unknown field", "preview", token, `{"updates":[],"x":1}`, "", "invalid_input", http.StatusBadRequest},
		{"oversize", "preview", token, preview + strings.Repeat(" ", dockeredit.MaxStackUpdatePreviewBody), "", "invalid_input", http.StatusBadRequest},
		{"check disabled", "preview", token, preview, "", "update_check_disabled", http.StatusUnprocessableEntity},
		{"apply extra field", "apply", token, `{"confirmNonce":"x","confirmName":"media","x":1}`, "", "invalid_input", http.StatusBadRequest},
	} {
		events = nil
		w := stackCheckRequest(t, h, uid, stackRoute+"/media/update/"+tt.route, tt.token, tt.body, tt.contentType)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
			t.Errorf("%s = %d %s, want %d %s", tt.name, w.Code, w.Body, tt.status, tt.want)
		}
		if len(events) != 1 || events[0].Kind != dockeredit.KindStackUpdate {
			t.Errorf("%s: audit = %+v", tt.name, events)
		}
	}
}

// D4-1: the preview audit lists every changed path, the sensitive label
// path included, but never its value; values survive Bound.
func TestAuditStackPreviewPaths(t *testing.T) {
	const secret = "SECRET_LABEL_VALUE"
	ev := &dockeredit.AuditEvent{Operation: "stack_preview", Kind: dockeredit.KindStack}
	AuditStackPreview(ev, &dockeredit.StackPreviewResult{
		Services: []dockeredit.StackServicePreview{{
			Service: "app", Action: "replace", OldID: strings.Repeat("a", 64), ContainerName: "media-app-1",
			Image: "alpine:3.20", ImageID: "sha256:" + strings.Repeat("b", 64),
			Changes: []dockeredit.Change{
				{Path: "labels.example.note", New: secret, Sensitive: true},
				{Path: "restartPolicy", Old: "no", New: "always"},
			},
		}},
		NetworksCreated: []dockeredit.StackNetworkCreated{{Name: "media_default", Subnets: []string{"10.50.1.0/24"}}},
	})
	ev.Bound()
	for _, p := range []string{"services.app.labels.example.note", "services.app.restartPolicy", "services.app.container", "networks.media_default"} {
		if !slices.Contains(ev.Paths, p) {
			t.Errorf("paths %v miss %s", ev.Paths, p)
		}
	}
	if ev.Values["services.app.restartPolicy"] != [2]string{"no", "always"} || ev.Values["networks.media_default"][1] != "10.50.1.0/24" ||
		ev.Values["services.app.container"][1] != "media-app-1" {
		t.Errorf("values = %v", ev.Values)
	}
	if b, _ := json.Marshal(ev); strings.Contains(string(b), secret) {
		t.Error("audit contains the label value")
	}
}

// D4-5: an unmapped code answers a generic 500 and logs the cause.
func TestStackErrorUnmappedLogs(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	w := httptest.NewRecorder()
	audit := &dockeredit.AuditEvent{}
	stackError(w, audit, &dockeredit.Error{Code: dockeredit.ErrCodeInternal, Err: errors.New("hash stack plan: detail")})
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "detail") || audit.Outcome != "unavailable" {
		t.Errorf("response = %d %s, outcome %q", w.Code, w.Body.String(), audit.Outcome)
	}
	if !strings.Contains(buf.String(), "hash stack plan: detail") {
		t.Errorf("log = %q", buf.String())
	}
}

// D4-2: the shutdown deadline counts from SIGTERM and stays below
// TimeoutStopSec=70s; the request grace fits into it.
func TestStopDeadline(t *testing.T) {
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if got := StopDeadline(at).Sub(at); got != StopBudget || got >= 70*time.Second || ShutdownGrace >= StopBudget {
		t.Errorf("StopDeadline - SIGTERM = %v, grace %v", got, ShutdownGrace)
	}
}

// D4-8: the summary values of the preview audit survive Bound even with
// more than MaxAuditPaths changed paths.
func TestAuditStackPreviewManyPaths(t *testing.T) {
	var changes []dockeredit.Change
	for i := range dockeredit.MaxAuditPaths + 50 {
		changes = append(changes, dockeredit.Change{Path: fmt.Sprintf("labels.k%03d", i), New: "v", Sensitive: true})
	}
	ev := &dockeredit.AuditEvent{Operation: "stack_preview", Kind: dockeredit.KindStack}
	AuditStackPreview(ev, &dockeredit.StackPreviewResult{
		Services: []dockeredit.StackServicePreview{{
			Service: "app", Action: "replace", OldID: strings.Repeat("a", 64), ContainerName: "media-app-1",
			Image: "alpine:3.20", ImageID: "sha256:" + strings.Repeat("b", 64), Changes: changes,
		}},
		NetworksCreated: []dockeredit.StackNetworkCreated{{Name: "media_default", Subnets: []string{"10.50.1.0/24"}}},
	})
	ev.Bound()
	for _, k := range []string{"services.app.container", "services.app.image", "networks.media_default"} {
		if _, ok := ev.Values[k]; !ok {
			t.Errorf("value %s dropped by Bound", k)
		}
	}
	if ev.PathsDropped == 0 {
		t.Error("test did not exceed MaxAuditPaths")
	}
}
