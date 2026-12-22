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
	const list, check = "/v1/docker/updates", "/v1/docker/updates/check"
	const settings, interval = "/v1/settings", "/v1/settings/updates"
	const jsonType = "application/json"
	valid := `{"intervalHours":12}`
	tests := []struct {
		name, method, path, token, contentType, body string
		status                                       int
		want                                         string
	}{
		{"list needs no grant", "GET", list, "", "", "", 200, `"containers":[]`},
		{"settings need no grant", "GET", settings, "", "", "", 200, `"updateIntervalHours":24,"source":"policy"`},
		{"check without grant", "POST", check, "", "", "", 403, "elevation required"},
		{"interval without grant", "PUT", interval, "", jsonType, valid, 403, "elevation required"},
		{"origins route is gone", "POST", "/v1/docker/updates/origins", admin, jsonType, `{}`, 404, ""},
		{"check with body", "POST", check, admin, jsonType, "{}", 400, "invalid_input"},
		{"check", "POST", check, admin, "", "", 202, `{"running":true}`},
		{"interval media type", "PUT", interval, admin, "text/plain", valid, 415, ""},
		{"interval unknown field", "PUT", interval, admin, jsonType, `{"intervalHours":12,"x":1}`, 400, "invalid_input"},
		{"interval trailing", "PUT", interval, admin, jsonType, valid + `{}`, 400, "invalid_input"},
		{"interval too large", "PUT", interval, admin, jsonType, `{"intervalHours":12}` + strings.Repeat(" ", 2000), 400, "invalid_input"},
		{"interval out of range", "PUT", interval, admin, jsonType, `{"intervalHours":5}`, 422, `{"error":"invalid_input"}`},
		{"interval", "PUT", interval, admin, jsonType, valid, 200, `"updateIntervalHours":12,"source":"ui"`},
	}
	for _, tt := range tests {
		status, body := do(tt.method, tt.path, tt.token, tt.contentType, tt.body)
		if status != tt.status || !strings.Contains(body, tt.want) {
			t.Errorf("%s: %d %q, want %d %q", tt.name, status, body, tt.status, tt.want)
		}
	}
	c := NewClient(sock)
	if got, err := c.SetUpdateInterval(t.Context(), admin, updatecheck.IntervalRequest{IntervalHours: 48}); err != nil || got.UpdateIntervalHours != 48 {
		t.Errorf("SetUpdateInterval = %+v, %v", got, err)
	}
	if got, err := c.Settings(t.Context()); err != nil || got.UpdateIntervalHours != 48 || got.Source != "ui" || len(got.Registries) != 1 {
		t.Errorf("Settings = %+v, %v", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"update_check_start:denied", "settings_update:denied", "update_check_start:started",
		"update_check_start:invalid", "settings_update:invalid", "settings_update:invalid_input", "settings_update:success"} {
		if !slices.Contains(events, want) {
			t.Errorf("audit %q missing in %v", want, events)
		}
	}
}

func (emptyDocker) Version(context.Context) (dockeredit.VersionInfo, error) {
	return dockeredit.VersionInfo{APIVersion: "1.45"}, nil
}
