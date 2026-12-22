package helperapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/registryauth"
)

type okDaemon struct{}

func (okDaemon) RegistryConfig(context.Context) (registryauth.RegistryConfig, error) {
	return registryauth.RegistryConfig{}, nil
}
func (okDaemon) CheckLogin(context.Context, registryauth.Credential) error { return nil }

// The client and the helper routes over a real socket with SO_PEERCRED: the
// token survives the wire, the list never returns it, a missing grant is
// refused.
func TestRegistryRoutes(t *testing.T) {
	var events []registryauth.AuditEvent
	record := func(ev registryauth.AuditEvent) { events = append(events, ev) }
	store := registryauth.Open(filepath.Join(t.TempDir(), "state"), nil, slog.New(slog.DiscardHandler))
	srv := &Server{
		ClientUID:        uint32(os.Getuid()),
		ElevateAuthorize: func(string) bool { return true },
		Registry: &registryauth.Service{Store: store, Daemon: okDaemon{}, Log: slog.New(slog.DiscardHandler),
			Audit: record, AuditSync: func(ev registryauth.AuditEvent) error { record(ev); return nil }},
	}
	sock := filepath.Join(t.TempDir(), "h.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(srv.Handler())
	ts.Listener, ts.Config.ConnContext = l, ConnContext
	ts.Start()
	t.Cleanup(ts.Close)
	c := NewClient(sock)
	grant, ok := srv.elevations.issue("admin", time.Now())
	if !ok {
		t.Fatal("no grant")
	}
	const token = `S3cret<>&"\Token`
	req := registryauth.SetRequest{Username: "anna", Token: registryauth.NewSecret(token), Addresses: []string{"192.0.2.1"}}
	res, err := c.RegistrySet(t.Context(), grant, "ghcr.io", req)
	if err != nil || res.Result != registryauth.ResultCreated {
		t.Fatalf("set = %+v, %v", res, err)
	}
	stored, err := store.Entries()
	if err != nil || len(stored) != 1 || stored[0].Token.Reveal() != token || stored[0].UpdatedBy != "admin" {
		t.Fatalf("stored = %v, %v", stored, err)
	}
	list, err := c.RegistryList(t.Context(), grant)
	if err != nil || len(list) != 1 || list[0].Registry != "ghcr.io" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	for _, grantless := range []string{"", strings.Repeat("A", 43)} {
		_, err := c.RegistryList(t.Context(), grantless)
		var f *RegistryFailure
		if !errors.As(err, &f) || f.Status != http.StatusForbidden || f.Code != "elevation_required" {
			t.Errorf("list without grant = %v", err)
		}
		if err := c.RegistryDelete(t.Context(), grantless, "ghcr.io", "ghcr.io"); err == nil {
			t.Error("delete without grant")
		}
	}
	if err := c.RegistryDelete(t.Context(), grant, "ghcr.io", "ghcr.io"); err != nil {
		t.Fatal(err)
	}

	// E-R1-8: a broken body with a token is not quoted anywhere.
	logs := &bytes.Buffer{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	raw := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	for _, body := range []string{`{"username":"anna","token":"S3cretTokenValue`, `{"S3cretTokenValue":1}`} {
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			req, err := http.NewRequestWithContext(t.Context(), method, "http://helper/v1/registries/ghcr.io",
				strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+grant)
			resp, err := raw.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			answer, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || resp.StatusCode != http.StatusBadRequest || strings.Contains(string(answer), "S3cret") {
				t.Errorf("%s: %d %s %v", method, resp.StatusCode, answer, err)
			}
		}
	}
	seen, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if all := logs.String() + string(seen); strings.Contains(all, "S3cret") {
		t.Errorf("token logged: %s", all)
	}
}
