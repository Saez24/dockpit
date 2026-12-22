package registryauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testToken = `ghp_S3cretT0ken<>&"\value`

func testCredential(registry string) Credential {
	return Credential{Registry: registry, Username: "anna", Token: NewSecret(testToken), UpdatedBy: "admin",
		UpdatedAt: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)}
}

// leaks reports whether s holds the token in any form a registry could mirror.
func leaks(s string) bool {
	for _, form := range []string{"S3cretT0ken", base64.StdEncoding.EncodeToString([]byte("anna:" + testToken)),
		authHeader(testCredential("ghcr.io")).Reveal()} {
		if strings.Contains(s, form) {
			return true
		}
	}
	return false
}

func openStore(t *testing.T) (*Store, string, *bytes.Buffer) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	logs := &bytes.Buffer{}
	return Open(dir, nil, slog.New(slog.NewTextHandler(logs, nil))), dir, logs
}

// UR-T-1: mode, replace, limit and content of the file.
func TestStoreFile(t *testing.T) {
	s, dir, _ := openStore(t)
	for i := range MaxEntries {
		if _, err := s.Put(testCredential(fmt.Sprintf("r%d.example.org", i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put(testCredential("one.more.example")); !errors.Is(err, ErrFull) {
		t.Errorf("17th Put = %v, want ErrFull", err)
	}
	if replaced, err := s.Put(testCredential("r0.example.org")); err != nil || !replaced {
		t.Errorf("replace = %t, %v", replaced, err)
	}
	fi, err := os.Stat(filepath.Join(dir, fileName))
	if err != nil || fi.Mode() != 0o600 {
		t.Fatalf("file = %v, %v, want mode 0600", fi, err)
	}
	di, err := os.Stat(dir)
	if err != nil || di.Mode() != fs.ModeDir|0o700 {
		t.Fatalf("dir = %v, %v, want 0700", di, err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".tmp-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
	again := Open(dir, nil, slog.New(slog.DiscardHandler))
	list, err := again.Entries()
	if err != nil || len(list) != MaxEntries || list[0].Token.Reveal() != testToken {
		t.Fatalf("reload: %d entries, %v", len(list), err)
	}
	if err := again.Delete("r0.example.org"); err != nil {
		t.Fatal(err)
	}
	if err := again.Delete("r0.example.org"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete = %v", err)
	}
}

// UR-T-1: a broken file is not used, not overwritten and not quoted in logs.
func TestStoreBrokenFile(t *testing.T) {
	entry := `{"registry":"ghcr.io","username":"anna","token":"SECRETSECRET","updatedBy":"admin","updatedAt":"2026-12-22T10:00:00Z"}`
	file := func(entries ...string) string { return `{"version":1,"entries":[` + strings.Join(entries, ",") + `]}` }
	tests := map[string]string{
		"garbage":       `{"SECRETSECRET`,
		"unknown field": file(strings.Replace(entry, "{", `{"SECRETFIELD":1,`, 1)),
		"wrong type":    file(strings.Replace(entry, `"SECRETSECRET"`, `12345678`, 1)),
		"duplicate key": file(strings.Replace(entry, "{", `{"token":"SECRETSECRET",`, 1)),
		"duplicate":     file(entry, entry),
		"bad registry":  file(strings.Replace(entry, "ghcr.io", "ghcr.io:443", 1)),
		"short token":   file(strings.Replace(entry, "SECRETSECRET", "short", 1)),
		"version":       strings.Replace(file(entry), `"version":1`, `"version":2`, 1),
		"trailing":      file(entry) + "{}",
		"too large":     file(entry) + strings.Repeat(" ", maxFileSize),
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			s, dir, logs := openStore(t)
			path := filepath.Join(dir, fileName)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Entries(); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Entries = %v, want ErrUnavailable", err)
			}
			if a, err := s.Select("ghcr.io", false, false); err != nil || !a.IsZero() {
				t.Errorf("Select = %v, %v, want anonymous", a, err)
			}
			if _, err := s.Put(testCredential("quay.io")); !errors.Is(err, ErrUnavailable) {
				t.Errorf("Put = %v", err)
			}
			if err := s.Delete("ghcr.io"); !errors.Is(err, ErrUnavailable) {
				t.Errorf("Delete = %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != content {
				t.Error("broken file was changed")
			}
			for _, part := range []string{"SECRET", "ghcr.io", "anna", "token", "offset", "character"} {
				if strings.Contains(logs.String(), part) {
					t.Errorf("log quotes %q: %s", part, logs)
				}
			}
		})
	}
}

func TestSecretRedacted(t *testing.T) {
	c := testCredential("ghcr.io")
	a := Auth{Domain: "ghcr.io", Header: authHeader(c)}
	hidden := struct{ c Credential }{c} // unexported: no methods are called
	var out bytes.Buffer
	slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "credential", c, "auth", a, "token", c.Token)
	slog.New(slog.NewTextHandler(&out, nil)).Info("x", "credential", c, "auth", a, "token", c.Token)
	j, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	all := fmt.Sprintf("%v %+v %#v %s %q %x %v %+v %#v", c, c, c.Token, c.Token, c.Token, a.Header, a, hidden, hidden) + out.String() + string(j)
	if leaks(all) || strings.Contains(all, base64.URLEncoding.EncodeToString([]byte(testToken))[:12]) {
		t.Errorf("token visible: %s", all)
	}
}

// UR-T-2.
func TestValidRules(t *testing.T) {
	for _, r := range []string{"docker.io", "ghcr.io", "gitea.example.org", "ghcr.io.evil.example"} {
		if !ValidRegistry(r) {
			t.Errorf("ValidRegistry(%q) = false", r)
		}
	}
	for _, r := range []string{"", "https://ghcr.io", "ghcr.io/x", "ghcr.io:443", "127.0.0.1", "10.0.0.5", "[::1]",
		"localhost", "GHCR.io", "index.docker.io", "registry-1.docker.io", "ghcr.io.", "-a.io", "a b.io", "..", "ghcr"} {
		if ValidRegistry(r) {
			t.Errorf("ValidRegistry(%q) = true", r)
		}
	}
	token := NewSecret("tok-12345678")
	for _, u := range []string{"anna", "user@example.org", "robot$ci+push", strings.Repeat("a", 255)} {
		if !ValidUsername(u, token) {
			t.Errorf("ValidUsername(%q) = false", u)
		}
	}
	for _, u := range []string{"", "a b", "a:b", "a\tb", "a\nb", "a\x00", "a\u00a0b", "a\u202eb", "\xff", "tok-12345678",
		"ghp_x", "github_pat_x", "glpat-x", "dckr_pat_x", strings.Repeat("a", 256)} {
		if ValidUsername(u, token) {
			t.Errorf("ValidUsername(%q) = true", u)
		}
	}
	for v, want := range map[string]bool{
		"12345678": true, strings.Repeat("a", 2048): true, "!~\"\\<>&{}": true,
		"1234567": false, strings.Repeat("a", 2049): false, "1234 5678": false, "1234567\n": false, "1234567é": false,
	} {
		if got := ValidToken(NewSecret(v)); got != want {
			t.Errorf("ValidToken(%q) = %t", v, got)
		}
	}
}

// UR-T-4: exact domain, mirrors, insecure, pause, header golden.
func TestSelect(t *testing.T) {
	s, _, _ := openStore(t)
	for _, r := range []string{"ghcr.io", "docker.io"} {
		c := testCredential(r)
		c.Token = NewSecret("tok-12345678")
		if _, err := s.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	for _, other := range []string{"ghcr.io.evil.example", "evil.ghcr.io", "hcr.io", "quay.io", "index.docker.io"} {
		if a, err := s.Select(other, false, false); err != nil || !a.IsZero() || a.Header.Reveal() != "" {
			t.Errorf("Select(%q) = %v, %v, want anonymous", other, a, err)
		}
	}
	for domain, address := range map[string]string{"ghcr.io": "ghcr.io", "docker.io": "https://index.docker.io/v1/"} {
		a, err := s.Select(domain, false, false)
		if err != nil {
			t.Fatal(err)
		}
		want := base64.URLEncoding.EncodeToString([]byte(`{"username":"anna","password":"tok-12345678","serveraddress":"` + address + `"}`))
		if got := a.Header.Reveal(); got != want {
			t.Errorf("header of %s = %q, want %q", domain, got, want)
		}
	}
	if a, _ := s.Select("docker.io", false, true); !a.IsZero() {
		t.Error("Docker Hub credential with a mirror")
	}
	if a, _ := s.Select("ghcr.io", false, true); a.IsZero() {
		t.Error("a mirror of Docker Hub holds back the ghcr.io credential")
	}
	if _, err := s.Select("ghcr.io", true, false); !errors.Is(err, ErrInsecure) {
		t.Errorf("insecure = %v", err)
	}
	old, _ := s.Select("ghcr.io", false, false)
	s.Refused(t.Context(), old)
	if _, err := s.Select("ghcr.io", false, false); !errors.Is(err, ErrPaused) {
		t.Errorf("after a refusal = %v", err)
	}
	if _, err := s.Put(testCredential("ghcr.io")); err != nil {
		t.Fatal(err)
	}
	s.Refused(t.Context(), old) // a late failure of the replaced token
	if _, err := s.Select("ghcr.io", false, false); err != nil {
		t.Errorf("after storing again = %v", err)
	}
}

// §3.1, all four cases (the rejected policy is the caller's).
func TestEffective(t *testing.T) {
	list, empty := []string{"docker.io"}, []string{}
	creds := []string{"docker.io", "gitea.example.org"}
	for _, tt := range []struct {
		name   string
		policy *[]string
		creds  []string
		want   []string
	}{
		{"union", &list, creds, []string{"docker.io", "gitea.example.org"}},
		{"missing with login", nil, creds, creds},
		{"missing without", nil, nil, nil},
		{"empty stays off", &empty, creds, nil},
	} {
		if got := Effective(tt.policy, tt.creds); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// fakeDaemon answers /info from cfg and /auth with login.
type fakeDaemon struct {
	cfg     RegistryConfig
	infoErr error
	login   error
	logins  int
}

func (d *fakeDaemon) RegistryConfig(context.Context) (RegistryConfig, error) { return d.cfg, d.infoErr }
func (d *fakeDaemon) CheckLogin(context.Context, Credential) error {
	d.logins++
	return d.login
}

type testService struct {
	*Service
	daemon  *fakeDaemon
	events  []AuditEvent
	changed []string
	syncErr error
}

func newService(t *testing.T) *testService {
	t.Helper()
	store, _, _ := openStore(t)
	v := &testService{daemon: &fakeDaemon{}}
	v.Service = &Service{Store: store, Daemon: v.daemon, Log: slog.New(slog.DiscardHandler),
		Audit:     func(ev AuditEvent) { v.events = append(v.events, ev) },
		AuditSync: func(ev AuditEvent) error { v.events = append(v.events, ev); return v.syncErr },
		Changed:   func(r string, stored bool) { v.changed = append(v.changed, fmt.Sprintf("%s %t", r, stored)) },
	}
	return v
}

func request(addresses ...string) SetRequest {
	if addresses == nil {
		addresses = []string{"140.82.121.34"}
	}
	return SetRequest{Username: "anna", Token: NewSecret("tok-12345678"), Addresses: addresses}
}

func code(err error) string {
	var e *Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &e):
		return e.Code
	}
	return "other: " + err.Error()
}

// UR-T-4 and R-1: nothing is stored on any failure.
func TestSetRefusals(t *testing.T) {
	cidrs := []string{"127.0.0.0/8", "::1/128", "10.0.0.0/8"}
	many := make([]string, 17)
	for i := range many {
		many[i] = netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}).String()
	}
	tests := []struct {
		name     string
		registry string
		req      SetRequest
		setup    func(*testService)
		want     string
	}{
		{"no addresses", "ghcr.io", SetRequest{Username: "anna", Token: NewSecret("tok-12345678")}, nil, CodeInvalidInput},
		{"17 addresses", "ghcr.io", request(many...), nil, CodeInvalidInput},
		{"unreadable address", "ghcr.io", request("192.0.2.1", "ghcr.io"), nil, CodeInvalidInput},
		{"mapped loopback", "ghcr.io", request("::ffff:127.0.0.1"), nil, CodeRegistryInsecure},
		{"second address in range", "ghcr.io", request("192.0.2.1", "10.1.2.3"), nil, CodeRegistryInsecure},
		{"marked insecure", "ghcr.io", request(), func(v *testService) {
			v.daemon.cfg.IndexConfigs = map[string]struct {
				Secure bool `json:"Secure"`
			}{"ghcr.io": {Secure: false}}
		}, CodeRegistryInsecure},
		{"unreadable range", "ghcr.io", request(), func(v *testService) { v.daemon.cfg.InsecureRegistryCIDRs = []string{"x"} }, CodeRegistryInsecure},
		{"docker down", "ghcr.io", request(), func(v *testService) { v.daemon.infoErr = errors.New("down") }, CodeDockerUnavailable},
		{"refused", "ghcr.io", request(), func(v *testService) { v.daemon.login = ErrDenied }, CodeRegistryAuthFailed},
		{"audit not written", "ghcr.io", request(), func(v *testService) { v.syncErr = errors.New("full") }, CodeInternal},
		{"port", "ghcr.io:443", request(), nil, CodeInvalidInput},
		{"user is token", "ghcr.io", SetRequest{Username: "tok-12345678", Token: NewSecret("tok-12345678"), Addresses: []string{"192.0.2.1"}}, nil, CodeInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := newService(t)
			v.daemon.cfg.InsecureRegistryCIDRs = cidrs
			if tt.setup != nil {
				tt.setup(v)
			}
			res, err := v.Set(t.Context(), "admin", tt.registry, tt.req)
			if res != nil || code(err) != tt.want {
				t.Fatalf("Set = %v, %q, want %q", res, code(err), tt.want)
			}
			if list, _ := v.Store.Entries(); len(list) != 0 || len(v.changed) != 0 {
				t.Errorf("stored %v, changed %v", list, v.changed)
			}
			if last := v.events[len(v.events)-1]; last.Outcome != tt.want {
				t.Errorf("audit = %+v", last)
			}
		})
	}
}

// A caller that gives up during the login test stores nothing.
func TestSetCallerGone(t *testing.T) {
	v := newService(t)
	v.daemon.login = errors.New("canceled")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := v.Set(ctx, "admin", "ghcr.io", request()); code(err) != CodeInternal {
		t.Errorf("Set = %v", err)
	}
	if list, _ := v.Store.Entries(); len(list) != 0 {
		t.Errorf("stored %v", list)
	}
}

func TestSetListDelete(t *testing.T) {
	v := newService(t)
	list := []string{"docker.io"}
	v.Policy = &list
	v.daemon.login = errors.New("unreachable")
	v.daemon.cfg.Mirrors = []string{"https://mirror.example"}
	many := make([]string, 60)
	for i := range many {
		many[i] = fmt.Sprintf("c%02d", i)
	}
	v.Users = func(context.Context) (map[string][]string, bool) { return map[string][]string{"ghcr.io": many}, true }

	res, err := v.Set(t.Context(), "admin", "ghcr.io", request())
	if err != nil || res.Result != ResultCreated || !res.Unverified || !res.RegistryAllowed {
		t.Fatalf("Set = %+v, %v", res, err)
	}
	if len(v.events) != 2 || v.events[0].Outcome != OutcomeRequested || v.events[1].Outcome != "success" {
		t.Errorf("audit = %+v", v.events)
	}
	v.daemon.login = nil
	if res, err := v.Set(t.Context(), "admin", "docker.io", request()); err != nil || res.RegistryAllowed || res.Unverified {
		t.Fatalf("Set docker.io = %+v, %v", res, err)
	}
	if res, err := v.Set(t.Context(), "admin", "ghcr.io", request()); err != nil || res.Result != ResultReplaced {
		t.Fatalf("replace = %+v, %v", res, err)
	}
	a, _ := v.Store.Select("ghcr.io", false, false)
	v.Store.Refused(t.Context(), a)
	entries, err := v.List(t.Context())
	if err != nil || len(entries) != 2 {
		t.Fatalf("List = %v, %v", entries, err)
	}
	if e := entries[0]; e.Registry != "docker.io" || e.LastError != CodeMirror || e.UsedBy.Count != 0 {
		t.Errorf("docker.io = %+v", e)
	}
	if e := entries[1]; e.LastError != CodeRegistryAuthFailed || e.UsedBy.Count != 60 || len(e.UsedBy.Names) != MaxUsedBy || !e.UsedBy.Complete {
		t.Errorf("ghcr.io = %+v", e)
	}
	if out, _ := json.Marshal(entries); bytes.Contains(out, []byte("tok-")) {
		t.Errorf("list carries the token: %s", out)
	}
	for confirm, want := range map[string]string{"": CodeInvalidInput, "GHCR.io": CodeInvalidInput} {
		if got := code(v.Delete(t.Context(), "admin", "ghcr.io", confirm)); got != want {
			t.Errorf("Delete(confirm %q) = %q", confirm, got)
		}
	}
	v.syncErr = errors.New("full")
	if got := code(v.Delete(t.Context(), "admin", "ghcr.io", "ghcr.io")); got != CodeInternal {
		t.Errorf("Delete without audit = %q", got)
	}
	v.syncErr = nil
	if err := v.Delete(t.Context(), "admin", "ghcr.io", "ghcr.io"); err != nil {
		t.Fatal(err)
	}
	if got := code(v.Delete(t.Context(), "admin", "ghcr.io", "ghcr.io")); got != CodeNotFound {
		t.Errorf("second delete = %q", got)
	}
	if want := "ghcr.io false"; v.changed[len(v.changed)-1] != want {
		t.Errorf("changed = %v", v.changed)
	}
}

func TestSetRateLimit(t *testing.T) {
	v := newService(t)
	now := time.Now()
	v.Now = func() time.Time { return now }
	for range setPerMinute {
		if _, err := v.Set(t.Context(), "admin", "ghcr.io", request()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := v.Set(t.Context(), "admin", "ghcr.io", request()); code(err) != CodeRateLimited {
		t.Errorf("6th = %v", err)
	}
	now = now.Add(time.Minute / setPerMinute)
	if _, err := v.Set(t.Context(), "admin", "ghcr.io", request()); err != nil {
		t.Errorf("after 12 s = %v", err)
	}
}

// UR-T-3 for POST /auth: the daemon mirrors token, base64 and header.
func TestCheckLoginMirrored(t *testing.T) {
	mirror := testToken + " " + authHeader(testCredential("ghcr.io")).Reveal() + " Bearer " + testToken
	for _, tt := range []struct {
		status int
		msg    string
		denied bool
		ok     bool
	}{
		{200, "", false, true},
		{401, mirror, true, false},
		{500, "unauthorized: " + mirror, true, false},
		{500, "dial tcp: " + mirror, false, false},
	} {
		sock := filepath.Join(t.TempDir(), "d.sock")
		l, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		var got []byte
		ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1.44/auth" || r.Header.Get("X-Registry-Auth") != "" {
				t.Errorf("request %s %s", r.Method, r.URL.Path)
			}
			got, _ = io.ReadAll(r.Body)
			w.WriteHeader(tt.status)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": tt.msg, "IdentityToken": testToken})
		}))
		ts.Listener = l
		ts.Start()
		err = NewHTTPDaemon(sock).CheckLogin(t.Context(), testCredential("ghcr.io"))
		ts.Close()
		if (err == nil) != tt.ok || errors.Is(err, ErrDenied) != tt.denied {
			t.Errorf("status %d: %v", tt.status, err)
		}
		if err != nil && leaks(err.Error()) {
			t.Errorf("error carries the token: %v", err)
		}
		var body authConfig
		if json.Unmarshal(got, &body) != nil || body.Password != testToken || body.ServerAddress != "ghcr.io" {
			t.Errorf("body = %s", got)
		}
	}
}

func FuzzValidRules(f *testing.F) {
	f.Add("ghcr.io", "anna", "tok-12345678")
	f.Add("ghcr.io:443", "a:b", "x y")
	f.Add("127.0.0.1", "ghp_x", "")
	f.Fuzz(func(t *testing.T, registry, user, token string) {
		if ValidRegistry(registry) {
			if strings.ContainsAny(registry, "/:@?#[]% \\") || registry != strings.ToLower(registry) || !strings.Contains(registry, ".") {
				t.Errorf("accepted registry %q", registry)
			}
			if _, err := netip.ParseAddr(registry); err == nil {
				t.Errorf("accepted address %q", registry)
			}
		}
		secret := NewSecret(token)
		if ValidToken(secret) && strings.ContainsAny(token, " \r\n\x00") {
			t.Errorf("accepted token %q", token)
		}
		if ValidUsername(user, secret) && (strings.ContainsAny(user, ": \r\n\x00") || user == token) {
			t.Errorf("accepted user %q", user)
		}
	})
}

func FuzzParseStore(f *testing.F) {
	f.Add([]byte(`{"version":1,"entries":[]}`))
	f.Add([]byte(`{"version":1,"entries":[{"registry":"ghcr.io","username":"a","token":"12345678","updatedBy":"admin","updatedAt":"2026-12-22T10:00:00Z"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		list, ok := parse(data)
		if !ok {
			return
		}
		if len(list) > MaxEntries || slices.ContainsFunc(list, func(c Credential) bool { return !c.valid() }) {
			t.Errorf("accepted %q", data)
		}
	})
}
