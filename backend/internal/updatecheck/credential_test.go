package updatecheck

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

const loginToken = "S3cretT0ken-abcdef"

func login(t *testing.T, s *registryauth.Store, registry string) {
	t.Helper()
	if _, err := s.Put(registryauth.Credential{Registry: registry, Username: "anna",
		Token: registryauth.NewSecret(loginToken), UpdatedBy: "admin", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func loginEnv(t *testing.T, e *fakeEngine, p *dockeredit.Policy, dir string) (env, *registryauth.Store, *bytes.Buffer) {
	t.Helper()
	if dir == "" {
		dir = filepath.Join(t.TempDir(), "state")
	}
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	store := registryauth.Open(dir, nil, log)
	al := &auditLog{}
	s := New(Config{Engine: e, Policy: p, StateDir: dir, Log: log, Audit: al.add, Credentials: store})
	return env{Service: s, engine: e, audit: al, dir: dir}, store, logs
}

// R-5 and UR-T-4: the first credential of a policy without registries gets the
// running check going without a restart.
func TestFirstCredentialStartsRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.add("a", "ghcr.io/a/b:1", imgOld, "ghcr.io/a/b@"+digestOld)
		v, store, _ := loginEnv(t, e, &dockeredit.Policy{UpdateCheck: &dockeredit.UpdateCheckPolicy{IntervalHours: 24}}, "")
		v.RecordPull("ghcr.io/a/b:1", "admin")
		start(t, v)
		time.Sleep(time.Hour)
		synctest.Wait()
		if l := v.list(t); l.Enabled || l.Reason != ReasonNoRegistries || !l.NextRunAt.IsZero() || len(e.asked()) != 0 {
			t.Fatalf("before: %+v, asked %v", l, e.asked())
		}
		login(t, store, "ghcr.io")
		v.CredentialChanged("ghcr.io", true)
		synctest.Wait()
		if l := v.list(t); !l.Enabled || len(e.asked()) != 1 || l.Containers[0].Status != StatusUpdateAvailable {
			t.Fatalf("after: %+v, asked %v", l, e.asked())
		}
		if len(e.logins) != 1 {
			t.Errorf("logins = %d", len(e.logins))
		}
		if ev := v.audit.last(OpCheckRun); !slices.Equal(ev.Registries, []string{"ghcr.io"}) {
			t.Errorf("run audit = %+v", ev)
		}
		// Removing the credential locks the registry again.
		if err := store.Delete("ghcr.io"); err != nil {
			t.Fatal(err)
		}
		v.CredentialChanged("ghcr.io", false)
		if l := v.list(t); l.Enabled {
			t.Errorf("after delete: %+v", l)
		}
	})
}

// UR-T-3 and S-12: a mirrored token is not logged, the registry is paused and a
// newly stored credential is asked at once.
func TestCredentialRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		refs := []string{"ghcr.io/a/b:1", "ghcr.io/a/c:1", nginx}
		for i, r := range refs {
			p, _ := dockeredit.ParsePullRef(r)
			e.add(string(rune('a'+i)), r, "sha256:"+hex64(string(rune('3'+i))), p.FromImage+"@"+digestOld)
		}
		refuse := true
		e.answer = func(_ context.Context, ref string) (string, error) {
			if refuse && strings.HasPrefix(ref, "ghcr.io") {
				return "", &HTTPError{Status: 401, Message: "unauthorized: " + loginToken + " Bearer " + loginToken}
			}
			return digestNew, nil
		}
		v, store, logs := loginEnv(t, e, defaultPolicy(), "")
		login(t, store, "ghcr.io")
		for _, r := range refs {
			v.RecordPull(r, "admin")
		}
		start(t, v)
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		if got := len(e.asked()); got != 2 { // nginx and one of ghcr.io
			t.Fatalf("asked %v", e.asked())
		}
		for _, name := range []string{"a", "b"} {
			if c := v.one(t, name); c.Status != StatusError || c.Code != CodeRegistryAuthFailed {
				t.Errorf("%s = %+v", name, c)
			}
		}
		if len(e.logins) != 1 || !strings.HasPrefix(e.logins[0], "ghcr.io/") {
			t.Errorf("logins = %d, want one, for ghcr.io only", len(e.logins))
		}
		if strings.Contains(logs.String(), loginToken) {
			t.Errorf("token logged: %s", logs)
		}
		if l := v.list(t); !l.Valid() {
			t.Errorf("list with the new code is invalid")
		}
		refuse = false
		login(t, store, "ghcr.io")
		v.CredentialChanged("ghcr.io", true)
		time.Sleep(time.Minute)
		synctest.Wait()
		for _, name := range []string{"a", "b"} {
			if c := v.one(t, name); c.Status != StatusUpdateAvailable {
				t.Errorf("after the new token %s = %+v", name, c)
			}
		}
	})
}

// E-R1-8: during a check run a mirror keeps the Docker Hub login back and an
// insecure registry is not asked at all; no token is logged.
func TestRunMirrorAndInsecure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.config.Mirrors = []string{"https://mirror.example.org/"}
		e.config.IndexConfigs = map[string]struct {
			Secure bool `json:"Secure"`
		}{"ghcr.io": {}}
		for i, r := range []string{nginx, "ghcr.io/a/b:1"} {
			p, _ := dockeredit.ParsePullRef(r)
			e.add(string(rune('a'+i)), r, "sha256:"+hex64(string(rune('3'+i))), p.FromImage+"@"+digestOld)
		}
		v, store, logs := loginEnv(t, e, defaultPolicy(), "")
		login(t, store, "docker.io")
		login(t, store, "ghcr.io")
		v.RecordPull(nginx, "admin")
		v.RecordPull("ghcr.io/a/b:1", "admin")
		start(t, v)
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		if asked := e.asked(); len(asked) != 1 || asked[0] != nginx || len(e.logins) != 0 {
			t.Errorf("asked %v, with login %d", asked, len(e.logins))
		}
		if c := v.one(t, "b"); c.Code != CodeRegistryInsecure {
			t.Errorf("insecure = %+v", c)
		}
		if strings.Contains(logs.String(), loginToken) {
			t.Errorf("token logged: %s", logs)
		}
	})
}

// §3.1: the cache loses only the entry of a registry that left the list.
func TestCacheDropsOneEntry(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	data, err := encodeCache(map[string]cacheEntry{
		nginx:           {Canonical: nginx, RemoteDigest: digestOld, CheckedAt: at, AttemptedAt: at},
		"quay.io/a/b:1": {Canonical: "quay.io/a/b:1", RemoteDigest: digestOld, CheckedAt: at, AttemptedAt: at},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseCache(data, []string{"docker.io"}, time.Now())
	if _, ok := got[nginx]; err != nil || !ok || len(got) != 1 {
		t.Errorf("parseCache = %v, %v", got, err)
	}
}

func TestUsers(t *testing.T) {
	e := newFakeEngine()
	e.add("web", "nginx", imgOld)
	e.add("app", "ghcr.io/a/b@"+digestOld, imgNew)
	e.add("local", imgOld, imgOld)
	v := newEnv(t, e, testPolicy(0), "")
	users, complete := v.Users(t.Context())
	if !complete || !slices.Equal(users["docker.io"], []string{"web"}) || !slices.Equal(users["ghcr.io"], []string{"app"}) || len(users) != 2 {
		t.Errorf("Users = %v, %t", users, complete)
	}
}

// S-12: with an accepted login a refused image is only missing; the other
// images of the registry are still asked, and the login is confirmed once.
func TestRefusedImageWithValidLogin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		refs := []string{"ghcr.io/a/denied:1", "ghcr.io/a/unauthorized:1", "ghcr.io/a/ok:1"}
		for i, r := range refs {
			p, _ := dockeredit.ParsePullRef(r)
			e.add(string(rune('a'+i)), r, "sha256:"+hex64(string(rune('3'+i))), p.FromImage+"@"+digestOld)
		}
		e.answer = func(_ context.Context, ref string) (string, error) {
			if ref != "ghcr.io/a/ok:1" {
				return "", &HTTPError{Status: 401, Message: "unauthorized"}
			}
			return digestNew, nil
		}
		v, store, _ := loginEnv(t, e, defaultPolicy(), "")
		asked := 0
		store.Login = func(context.Context, registryauth.Credential) error { asked++; return nil }
		login(t, store, "ghcr.io")
		for _, r := range refs {
			v.RecordPull(r, "admin")
		}
		start(t, v)
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		if len(e.asked()) != 3 || asked != 1 || store.Paused("ghcr.io") {
			t.Fatalf("asked %v, logins %d", e.asked(), asked)
		}
		for name, want := range map[string]string{"a": CodeImageNotFound, "b": CodeImageNotFound, "c": ""} {
			if c := v.one(t, name); c.Code != want {
				t.Errorf("%s = %+v", name, c)
			}
		}
		// Storing the credential drops the confirmation.
		login(t, store, "ghcr.io")
		if _, code := v.QueryDigest(t.Context(), refs[0]); code != CodeImageNotFound || asked != 2 {
			t.Errorf("after storing: %q, logins %d", code, asked)
		}
	})
}

// S-12: the query of an update preview records the registry it logged in to.
func TestPreviewQueryAudit(t *testing.T) {
	e := newFakeEngine()
	e.add("a", "ghcr.io/a/b:1", imgOld, "ghcr.io/a/b@"+digestOld)
	v, store, _ := loginEnv(t, e, defaultPolicy(), "")
	v.RecordPull("ghcr.io/a/b:1", "admin")
	v.RecordPull(nginx, "admin")
	login(t, store, "ghcr.io")
	if _, code := v.QueryDigest(t.Context(), nginx); code != "" || v.audit.last(OpPreviewQuery).Operation != "" {
		t.Errorf("anonymous query: %q, audited %+v", code, v.audit.last(OpPreviewQuery))
	}
	if _, code := v.QueryDigest(t.Context(), "ghcr.io/a/b:1"); code != "" {
		t.Fatal(code)
	}
	if ev := v.audit.last(OpPreviewQuery); ev.Outcome != "done" || !slices.Equal(ev.Registries, []string{"ghcr.io"}) {
		t.Errorf("audit = %+v", ev)
	}
}
