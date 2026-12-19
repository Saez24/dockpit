package helperapi

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// emptyDocker is an update engine without containers.
type emptyDocker struct{ updatecheck.Engine }

func (emptyDocker) ContainerList(context.Context) ([]dockeredit.ContainerSummary, error) {
	return nil, nil
}

func TestUpdateRoutes(t *testing.T) {
	regs := []string{"docker.io"}
	var mu sync.Mutex
	var events []string
	record := func(ev updatecheck.AuditEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev.Operation+":"+ev.Outcome)
	}
	updates := updatecheck.New(updatecheck.Config{
		Engine: emptyDocker{}, StateDir: filepath.Join(t.TempDir(), "state"), Audit: record,
		Policy: &dockeredit.Policy{Registries: &regs, UpdateCheck: &dockeredit.UpdateCheckPolicy{IntervalHours: 24}},
		Log:    slog.New(slog.DiscardHandler),
	})
	ctx, cancel := context.WithCancel(context.Background())
	updates.Start(ctx)
	t.Cleanup(func() { cancel(); updates.Wait() })
	s := &Server{
		ClientUID:        uint32(os.Getuid()),
		Auth:             func(string, string) error { return nil },
		Authorize:        func(string) ([]string, bool) { return nil, true },
		ElevateAuthorize: func(u string) bool { return u == "admin" },
		Updates:          updates, UpdateAudit: record,
	}
	sock := startServer(t, s)
	admin, err := NewClient(sock).Elevate(t.Context(), "admin", "pw")
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	do := func(method, path, token, contentType, body string) (int, string) {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, "http://helper"+path, rd)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	const list, check, origins = "/v1/docker/updates", "/v1/docker/updates/check", "/v1/docker/updates/origins"
	const jsonType = "application/json"
	valid := `{"refs":["docker.io/library/nginx:latest"],"allowed":true}`
	tests := []struct {
		name, method, path, token, contentType, body string
		status                                       int
		want                                         string
	}{
		{"list needs no grant", "GET", list, "", "", "", 200, `"containers":[]`},
		{"check without grant", "POST", check, "", "", "", 403, "elevation required"},
		{"origins without grant", "POST", origins, "", jsonType, valid, 403, "elevation required"},
		{"check with body", "POST", check, admin, jsonType, "{}", 400, "invalid_input"},
		{"check", "POST", check, admin, "", "", 202, `{"running":true}`},
		{"origins media type", "POST", origins, admin, "text/plain", valid, 415, ""},
		{"origins unknown field", "POST", origins, admin, jsonType, `{"refs":["a"],"allowed":true,"x":1}`, 400, "invalid_input"},
		{"origins too large", "POST", origins, admin, jsonType, `{"refs":["` + strings.Repeat("a", 5000) + `"],"allowed":true}`, 400, "invalid_input"},
		{"origins free name", "POST", origins, admin, jsonType, valid, 422, `{"error":"invalid_input"}`},
	}
	for _, tt := range tests {
		status, body := do(tt.method, tt.path, tt.token, tt.contentType, tt.body)
		if status != tt.status || !strings.Contains(body, tt.want) {
			t.Errorf("%s: %d %q, want %d %q", tt.name, status, body, tt.status, tt.want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"update_check_start:denied", "update_origin_set:denied", "update_check_start:started",
		"update_check_start:invalid",
		"update_origin_set:invalid", "update_origin_set:invalid_input"} {
		if !slices.Contains(events, want) {
			t.Errorf("audit %q missing in %v", want, events)
		}
	}
}

func (emptyDocker) Version(context.Context) (dockeredit.VersionInfo, error) {
	return dockeredit.VersionInfo{APIVersion: "1.45"}, nil
}
