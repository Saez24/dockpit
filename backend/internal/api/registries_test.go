package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

const registryToken = `S3cret<>&"\Token`

func TestRegistryRoutes(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	e := newPullEnv(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(raw)))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/registries":
			io.WriteString(w, `[{"registry":"ghcr.io","username":"anna","updatedAt":"2026-12-22T10:00:00Z","updatedBy":"alex",`+
				`"lastError":"","usedBy":{"count":1,"names":["web"],"complete":true},"token":"`+registryToken[:6]+`"}]`)
		case "PUT /v1/registries/ghcr.io":
			io.WriteString(w, `{"registry":"ghcr.io","result":"created","unverified":false,"registryAllowed":true}`)
		case "PUT /v1/registries/denied.example":
			w.WriteHeader(422)
			io.WriteString(w, `{"error":"registry_auth_failed"}`)
		case "PUT /v1/registries/weird.example":
			w.WriteHeader(418)
			io.WriteString(w, `{"error":"`+registryToken[:6]+`"}`)
		default:
			io.WriteString(w, `{}`)
		}
	})
	var resolved []string
	e.srv.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		resolved = append(resolved, host)
		if host == "nx.example" {
			return nil, errors.New("no such host")
		}
		return []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.7"), netip.MustParseAddr("192.0.2.7")}, nil
	}
	s := e.loginAs(t, "alex")
	body := `{"username":"anna","token":"S3cret<>&\"\\Token"}`

	tests := []struct {
		name, method, path, body string
		status                   int
		want                     string
	}{
		{"list drops unknown fields", "GET", "/api/registries", "", 200, `"usedBy":{"count":1`},
		{"set", "PUT", "/api/registries/ghcr.io", body, 200, `"registryAllowed":true`},
		{"browser addresses", "PUT", "/api/registries/ghcr.io", `{"username":"anna","token":"12345678","addresses":["192.0.2.1"]}`, 400, "invalid_input"},
		{"short token", "PUT", "/api/registries/ghcr.io", `{"username":"anna","token":"123"}`, 422, "invalid_input"},
		{"port", "PUT", "/api/registries/ghcr.io:443", body, 422, "invalid_input"},
		{"not resolvable", "PUT", "/api/registries/nx.example", body, 422, "registry_unreachable"},
		{"refused", "PUT", "/api/registries/denied.example", body, 422, "registry_auth_failed"},
		{"unknown answer", "PUT", "/api/registries/weird.example", body, 500, "internal"},
		{"too large", "PUT", "/api/registries/ghcr.io", `{"username":"` + strings.Repeat("a", 9000) + `"}`, 400, "invalid_input"},
		{"delete unconfirmed", "DELETE", "/api/registries/ghcr.io", `{"confirmName":"quay.io"}`, 422, "invalid_input"},
		{"delete", "DELETE", "/api/registries/ghcr.io", `{"confirmName":"ghcr.io"}`, 200, "{}"},
	}
	for _, tt := range tests {
		w := e.do(tt.method, tt.path, tt.body, nil, s)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
			t.Errorf("%s: %d %s, want %d %s", tt.name, w.Code, w.Body, tt.status, tt.want)
		}
		if strings.Contains(w.Body.String(), "S3cret") {
			t.Errorf("%s: token in the answer: %s", tt.name, w.Body)
		}
	}
	// The token reaches the helper unchanged, with the resolved address.
	want := `PUT /v1/registries/ghcr.io {"username":"anna","token":"S3cret<>&\"\\Token","addresses":["192.0.2.7"]}`
	mu.Lock()
	if len(calls) < 2 || calls[1] != want {
		t.Errorf("helper calls = %q", calls)
	}
	n := len(calls)
	mu.Unlock()
	if strings.Contains(e.logs.String(), "S3cret") {
		t.Errorf("token in audit: %s", e.logs)
	}
	for _, op := range []string{"registry_credential_set", "registry_credential_delete"} {
		if !strings.Contains(e.logs.String(), op) {
			t.Errorf("no audit %s", op)
		}
	}

	// Without CSRF token or elevation nothing reaches helper or resolver.
	lookups := len(resolved)
	noCSRF := &session{cookie: s.cookie}
	if w := e.do("PUT", "/api/registries/ghcr.io", body, nil, noCSRF); w.Code != 403 {
		t.Errorf("without CSRF: %d", w.Code)
	}
	if w := e.do("POST", "/api/auth/drop-elevation", "", nil, s); w.Code >= 300 {
		t.Fatalf("drop: %d", w.Code)
	}
	for _, m := range []string{"GET /api/registries", "PUT /api/registries/ghcr.io", "DELETE /api/registries/ghcr.io"} {
		method, path, _ := strings.Cut(m, " ")
		b := body
		if method == "GET" {
			b = ""
		}
		if w := e.do(method, path, b, nil, s); w.Code != 403 {
			t.Errorf("%s without elevation: %d", m, w.Code)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != n || len(resolved) != lookups {
		t.Errorf("calls %d->%d, lookups %d->%d", n, len(calls), lookups, len(resolved))
	}
}

// E-R1-8: a broken body that holds a token is refused without quoting it in
// the answer or any log, and nothing reaches the helper.
func TestRegistryBrokenBody(t *testing.T) {
	calls := 0
	e := newPullEnv(t, func(http.ResponseWriter, *http.Request) { calls++ })
	app := &bytes.Buffer{}
	e.srv.log = slog.New(slog.NewTextHandler(app, nil))
	log.SetOutput(app)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s := e.loginAs(t, "alex")
	for _, body := range []string{
		`{"username":"anna","token":"S3cretTokenValue`,
		`{"username":"anna","token":S3cretTokenValue}`,
		`{"username":"anna","token":["S3cretTokenValue"]}`,
		`{"username":"anna","S3cretTokenValue":"x"}`,
		`{"username":"anna","token":"S3cretTokenValue"} trailing`,
	} {
		for _, m := range []string{"PUT", "DELETE"} {
			w := e.do(m, "/api/registries/ghcr.io", body, nil, s)
			if w.Code != 400 || strings.Contains(w.Body.String(), "S3cret") {
				t.Errorf("%s %s: %d %s", m, body, w.Code, w.Body)
			}
		}
	}
	if all := app.String() + e.logs.String(); strings.Contains(all, "S3cret") {
		t.Errorf("token logged: %s", all)
	}
	if calls != 0 {
		t.Errorf("%d helper calls", calls)
	}
}

// The addresses the helper's insecure ranges cover survive the cut to 16.
func TestAddressStrings(t *testing.T) {
	var in []netip.Addr
	for i := range 20 {
		in = append(in, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
	}
	private := []string{"127.0.0.1", "10.1.2.3", "fd00::1", "fe80::1"}
	in = append(in, netip.MustParseAddr("::ffff:127.0.0.1"), netip.MustParseAddr("10.1.2.3"),
		netip.MustParseAddr("fd00::1"), netip.MustParseAddr("fe80::1%eth0"), netip.MustParseAddr("10.1.2.3"))
	got := addressStrings(in)
	if len(got) != 16 || !slices.Equal(got[:4], private) || got[4] != "198.51.100.0" {
		t.Errorf("addressStrings = %v", got)
	}
}
