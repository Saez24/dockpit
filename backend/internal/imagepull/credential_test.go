package imagepull

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/registryauth"
)

const loginToken = "S3cretT0ken-abcdef"

// withLogin gives the service a stored credential for each registry.
func withLogin(t *testing.T, s *Service, registries ...string) *bytes.Buffer {
	t.Helper()
	logs := &bytes.Buffer{}
	s.Log = slog.New(slog.NewTextHandler(logs, nil))
	s.Credentials = registryauth.Open(filepath.Join(t.TempDir(), "state"), nil, s.Log)
	for _, r := range registries {
		login(t, s, r)
	}
	return logs
}

func login(t *testing.T, s *Service, registry string) {
	t.Helper()
	if _, err := s.Credentials.Put(registryauth.Credential{Registry: registry, Username: "anna",
		Token: registryauth.NewSecret(loginToken), UpdatedBy: "admin", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// UR-T-3: a registry that mirrors token, base64, header and Bearer in its
// error, before the stream and inside it.
func TestPullCredentialMirrored(t *testing.T) {
	header := base64.URLEncoding.EncodeToString([]byte(`{"username":"anna","password":"` + loginToken + `","serveraddress":"ghcr.io"}`))
	mirror := "denied: " + loginToken + " " + base64.StdEncoding.EncodeToString([]byte("anna:"+loginToken)) +
		" " + header + " Bearer " + loginToken
	line, err := json.Marshal(map[string]any{"errorDetail": map[string]string{"message": mirror}})
	if err != nil {
		t.Fatal(err)
	}
	streams := map[string]func(context.Context) (io.ReadCloser, error){
		"before the stream": func(context.Context) (io.ReadCloser, error) {
			return nil, &HTTPError{Status: 500, Message: mirror}
		},
		"in the stream": func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(string(line) + "\r\n")), nil
		},
		"broken line": func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(loginToken + "\r\n")), nil
		},
	}
	for name, stream := range streams {
		t.Run(name, func(t *testing.T) {
			e := newFakeEngine()
			e.stream = stream
			s, al, _ := newTestService(t, e, newFakeSpace())
			logs := withLogin(t, s, "ghcr.io")
			res, _, err := s.Pull(t.Context(), testUser, "ghcr.io/a/b:1")
			if err != nil {
				t.Fatal(err)
			}
			st := waitDone(t, s, res.JobID)
			s.Wait()
			if name != "broken line" && st.Code != CodeRegistryAuthFailed {
				t.Errorf("code = %q", st.Code)
			}
			if !slices.Equal(e.auths, []string{header}) {
				t.Errorf("headers = %v, want the golden one", e.auths)
			}
			status, _ := json.Marshal(st)
			events, _ := json.Marshal(al.all())
			all := logs.String() + string(status) + string(events)
			for _, secret := range []string{loginToken, header, base64.StdEncoding.EncodeToString([]byte("anna:" + loginToken))} {
				if strings.Contains(all, secret) {
					t.Errorf("leak of %q in %s", secret, all)
				}
			}
			if ev, _ := al.last(OpEnd); !ev.Credential || ev.Registry != "ghcr.io" {
				t.Errorf("audit = %+v", ev)
			}
			if name == "broken line" {
				return
			}
			// S-12: paused until the credential is stored again.
			s.Now = func() time.Time { return time.Now().Add(time.Hour) }
			if _, _, err := s.Pull(t.Context(), testUser, "ghcr.io/a/c:1"); pullErrOf(t, err).Code != CodeRegistryAuthFailed {
				t.Errorf("paused pull = %v", err)
			}
			if e.createCount() != 1 {
				t.Errorf("creates = %d, a paused registry is not called", e.createCount())
			}
		})
	}
}

// UR-T-4: the header only for the exact domain, not with a Hub mirror, never
// to an insecure registry.
func TestPullCredentialSelection(t *testing.T) {
	tests := []struct {
		name, ref string
		info      func(*Info)
		sent      bool
		code      string
	}{
		{name: "exact", ref: "ghcr.io/a/b:1", sent: true},
		{name: "other registry", ref: "quay.io/a/b:1"},
		{name: "hub", ref: "nginx:1", sent: true},
		{name: "hub with mirror", ref: "nginx:1", info: func(i *Info) { i.RegistryConfig.Mirrors = []string{"https://m.example/"} }},
		// E-R1-6: without RegistryConfig nothing is sent.
		{name: "no RegistryConfig", ref: "ghcr.io/a/b:1", info: func(i *Info) { i.RegistryConfig = nil }},
		{name: "insecure", ref: "ghcr.io/a/b:1", code: CodeRegistryInsecure, info: func(i *Info) {
			i.RegistryConfig.IndexConfigs = map[string]IndexConfig{"ghcr.io": {Name: "ghcr.io"}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newFakeEngine()
			if tt.info != nil {
				tt.info(&e.info)
			}
			s, _, _ := newTestService(t, e, newFakeSpace())
			withLogin(t, s, "ghcr.io", "docker.io")
			res, _, err := s.Pull(t.Context(), testUser, tt.ref)
			if tt.code != "" {
				if pullErrOf(t, err).Code != tt.code || e.createCount() != 0 {
					t.Errorf("Pull = %v, creates %d", err, e.createCount())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			waitDone(t, s, res.JobID)
			s.Wait()
			if len(e.auths) != 1 || (e.auths[0] != "") != tt.sent {
				t.Errorf("sent = %t, want %t", e.auths[0] != "", tt.sent)
			}
		})
	}
}

// §3.1: the list is read on every call.
func TestEffectiveRegistries(t *testing.T) {
	empty := []string{}
	for _, tt := range []struct {
		name     string
		policy   *[]string
		rejected bool
		enabled  bool
		reason   string
	}{
		{name: "missing", enabled: true},
		{name: "empty", policy: &empty, reason: ReasonEmpty},
		{name: "rejected", rejected: true, reason: ReasonUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Service{Registries: tt.policy, PolicyRejected: tt.rejected}
			withLogin(t, s)
			if c := s.Config(); c.Enabled || (tt.name == "missing" && c.Reason != ReasonNotConfigured) {
				t.Errorf("without login: %+v", c)
			}
			login(t, s, "gitea.example.org")
			c := s.Config()
			if c.Enabled != tt.enabled || c.Reason != tt.reason || (c.Enabled && !slices.Equal(c.Registries, []string{"gitea.example.org"})) {
				t.Errorf("with login: %+v", c)
			}
		})
	}
}

// S-12: a refusal pauses only if the login itself is not accepted.
func TestPullRefusalAsksLogin(t *testing.T) {
	for _, tt := range []struct {
		name   string
		login  error
		code   string
		paused bool
	}{
		{"accepted", nil, CodeImageNotFound, false},
		{"refused", registryauth.ErrDenied, CodeRegistryAuthFailed, true},
		{"unclear", errors.New("timeout"), CodeRegistryAuthFailed, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newFakeEngine()
			e.stream = func(context.Context) (io.ReadCloser, error) {
				return nil, &HTTPError{Status: 500, Message: "denied: requested access to the resource is denied"}
			}
			s, _, _ := newTestService(t, e, newFakeSpace())
			withLogin(t, s, "ghcr.io")
			asked := 0
			s.Credentials.Login = func(context.Context, registryauth.Credential) error { asked++; return tt.login }
			for i := range 2 {
				s.Now = func() time.Time { return time.Now().Add(time.Duration(i) * time.Hour) } // start tokens
				res, _, err := s.Pull(t.Context(), testUser, fmt.Sprintf("ghcr.io/a/denied%d:1", i))
				if i == 1 && tt.paused {
					if pullErrOf(t, err).Code != CodeRegistryAuthFailed {
						t.Errorf("paused pull = %v", err)
					}
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if st := waitDone(t, s, res.JobID); st.Code != tt.code {
					t.Errorf("code = %q, want %q", st.Code, tt.code)
				}
				s.Wait()
			}
			if asked != 1 {
				t.Errorf("login asked %d times, want once", asked)
			}
		})
	}
}
