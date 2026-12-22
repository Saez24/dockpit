package compose

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/registryauth"
)

const loginToken = `S3cret<>&"\T0ken-abcdefgh`

// registryInfo stands for GET /info.
type registryInfo struct {
	cfg   registryauth.RegistryConfig
	err   error
	calls int
}

func (r *registryInfo) RegistryConfig(context.Context) (registryauth.RegistryConfig, error) {
	r.calls++
	return r.cfg, r.err
}

func storeLogin(t *testing.T, s *registryauth.Store, registry, token string) {
	t.Helper()
	if _, err := s.Put(registryauth.Credential{Registry: registry, Username: "anna",
		Token: registryauth.NewSecret(token), UpdatedBy: "admin", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// withLogins gives the service a stored credential for each registry.
func withLogins(t *testing.T, e *env, registries ...string) *registryInfo {
	t.Helper()
	info := &registryInfo{}
	e.s.credentials = registryauth.Open(filepath.Join(t.TempDir(), "helper"), nil, slog.New(slog.NewTextHandler(e.log, nil)))
	e.s.registries = info
	for _, r := range registries {
		storeLogin(t, e.s.credentials, r, loginToken)
	}
	return info
}

// credentialRun records what the up unit got.
type credentialRun struct {
	file, config string
}

func captureCredential(t *testing.T, d *deployEnv) *credentialRun {
	got := &credentialRun{}
	run := d.up.run
	d.up.run = func(ctx context.Context, emit func(string, bool)) upResult {
		r := d.up.runs[len(d.up.runs)-1]
		got.file = r.authFile
		if r.authFile != "" {
			fi, err := os.Stat(r.authFile)
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("credential file: %v, %v", fi, err)
			}
			data, err := os.ReadFile(r.authFile)
			if err != nil {
				t.Error(err)
			}
			got.config = string(data)
		}
		if r.plan.Auth != (r.authFile != "") {
			t.Errorf("plan.Auth = %t, file %q", r.plan.Auth, r.authFile)
		}
		return run(ctx, emit)
	}
	return got
}

func authFiles(t *testing.T, d *deployEnv) []string {
	t.Helper()
	got, err := filepath.Glob(filepath.Join(d.s.runDir, "*"+authSuffix))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

const loginModel = `{"name":"web","services":{` +
	`"app":{"image":"ghcr.io/a/app:1","volumes":[{"type":"image","source":"quay.io/a/data:1","target":"/data"}]},` +
	`"hub":{"image":"nginx","scale":0}}}`

// UR-T-5: only the logins of the images of the services, image volumes
// included, as one config.json that is gone after the job.
func TestUpCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, strings.Replace(loginModel, `"scale":0`, `"deploy":{"replicas":0}`, 1))
		withLogins(t, d.env, "ghcr.io", "quay.io", "docker.io", "gitea.example.org")
		got := captureCredential(t, d)
		var audits []AuditEvent
		record := func(ev AuditEvent) error { audits = append(audits, ev); return nil }
		out, err := d.deploy(d.request(t), record)
		if err != nil {
			t.Fatal(err)
		}
		d.s.wg.Wait()
		if _, err := d.s.Job("alice", out.JobID, 0); err != nil {
			t.Fatal(err)
		}
		basic := base64.StdEncoding.EncodeToString([]byte("anna:" + loginToken))
		want := `{"auths":{"ghcr.io":{"auth":"` + basic + `"},"https://index.docker.io/v1/":{"auth":"` + basic +
			`"},"quay.io":{"auth":"` + basic + `"}}}`
		if got.config != want || got.file != filepath.Join(d.s.runDir, out.JobID+authSuffix) {
			t.Errorf("config of %q = %s, want %s", got.file, got.config, want)
		}
		if left := authFiles(t, d); len(left) != 0 {
			t.Errorf("left: %v", left)
		}
		names := []string{"docker.io", "ghcr.io", "quay.io"}
		if len(audits) != 1 || !slices.Equal(audits[0].Registries, names) ||
			!slices.Equal(d.events[len(d.events)-1].Registries, names) {
			t.Errorf("audit = %+v", audits)
		}
	})
}

// UR-T-5: without a match there is no file, no second credential and no
// question to the daemon.
func TestUpWithoutCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, service(`"use_api_socket":true`))
		info := withLogins(t, d.env, "ghcr.io")
		got := captureCredential(t, d)
		if st := d.start(t); st.Outcome != JobApplied {
			t.Fatalf("status = %+v", st)
		}
		if got.file != "" || info.calls != 0 || len(authFiles(t, d)) != 0 {
			t.Errorf("file %q, %d info calls", got.file, info.calls)
		}
	})
}

// UR-4 to UR-6: what keeps a login from being sent.
func TestUpCredentialRules(t *testing.T) {
	insecure := func(i *registryInfo) {
		i.cfg.IndexConfigs = map[string]struct {
			Secure bool `json:"Secure"`
		}{"docker.io": {}, "ghcr.io": {}}
	}
	for _, c := range []struct {
		name, image string
		change      func(*registryInfo)
		want        []string
	}{
		{name: "hub", image: "nginx", want: []string{"docker.io"}},
		{name: "other host", image: "ghcr.io.evil.example/a/b:1"},
		{name: "port", image: "ghcr.io:443/a/b:1"},
		{name: "image ID", image: "sha256:" + strings.Repeat("a", 64)},
		{name: "insecure", image: "ghcr.io/a/b:1", change: insecure},
		{name: "hub with mirror", image: "nginx", change: func(i *registryInfo) { i.cfg.Mirrors = []string{"https://m.example/"} }},
		{name: "mirror, other registry", image: "ghcr.io/a/b:1", want: []string{"ghcr.io"},
			change: func(i *registryInfo) { i.cfg.Mirrors = []string{"https://m.example/"} }},
		{name: "no RegistryConfig", image: "ghcr.io/a/b:1", change: func(i *registryInfo) { i.err = errors.New("no RegistryConfig") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, rev := checkEnv(t, `{"name":"web","services":{"app":{"image":"`+c.image+`"}}}`)
			info := withLogins(t, e, "ghcr.io", "docker.io")
			if c.change != nil {
				c.change(info)
			}
			ev := &AuditEvent{}
			_, err := e.s.Check(t.Context(), "alice", grant, "web", CheckRequest{Source: SourceFile, Revision: rev}, ev)
			if err != nil || !slices.Equal(ev.Registries, c.want) {
				t.Errorf("registries = %v, %v, want %v", ev.Registries, err, c.want)
			}
		})
	}
}

// UR-8: use_api_socket and a login exclude each other.
func TestUseAPISocketWithCredentials(t *testing.T) {
	image := `"image":"ghcr.io/a/b:1"`
	for _, c := range []struct {
		name, extra string
		keys        []KeyUse
		refused     bool
	}{
		{name: "unset"},
		{name: "false", extra: `,"use_api_socket":false`},
		{name: "null", extra: `,"use_api_socket":null`},
		{name: "true", extra: `,"use_api_socket":true`, refused: true},
		{name: "string false", extra: `,"use_api_socket":"false"`, refused: true},
		{name: "empty string", extra: `,"use_api_socket":""`, refused: true},
		{name: "object", extra: `,"use_api_socket":{}`, refused: true},
		{name: "number", extra: `,"use_api_socket":0`, refused: true},
		{name: "not selected", keys: []KeyUse{{Service: "debug", Key: "use_api_socket", On: true}}, refused: true},
		{name: "not selected, false", keys: []KeyUse{{Service: "debug", Key: "use_api_socket"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := `{"name":"web","services":{"app":{` + image + c.extra + `}}}`
			e, rev := checkEnv(t, model)
			e.answer = func(ConfigPlan) ConfigAnswer {
				return ConfigAnswer{Code: ConfigOK, Model: json.RawMessage(model), Keys: c.keys}
			}
			withLogins(t, e, "ghcr.io")
			res, err := e.check("alice", rev)
			refusal, _ := errors.AsType[*Error](err)
			if got := refusal != nil && refusal.Code == CodeAPISocketCredentials; got != c.refused {
				t.Errorf("check = %v, %v", res.ConfirmNonce != "", err)
			}
			if !c.refused && err != nil {
				t.Error(err)
			}
		})
	}
}

// UR-T-5: the set of logins is part of the confirmation.
func TestCredentialsChangeBetweenCheckAndDeploy(t *testing.T) {
	plain := `{"name":"web","services":{"app":{"image":"ghcr.io/a/b:1"}}}`
	socket := `{"name":"web","services":{"app":{"image":"ghcr.io/a/b:1","use_api_socket":true}}}`
	for _, c := range []struct {
		name, model   string
		before, after []string
		want          string
	}{
		{name: "added", model: plain, after: []string{"ghcr.io"}, want: CodeConflict},
		{name: "added with socket", model: socket, after: []string{"ghcr.io"}, want: CodeAPISocketCredentials},
		{name: "removed", model: plain, before: []string{"ghcr.io"}, want: CodeConflict},
		{name: "replaced", model: plain, before: []string{"ghcr.io"}, after: []string{"ghcr.io"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := deployed1(t, c.model)
				withLogins(t, d.env, c.before...)
				got := captureCredential(t, d)
				req := d.request(t)
				if len(c.before) > 0 && len(c.after) == 0 {
					if err := d.s.credentials.Delete(c.before[0]); err != nil {
						t.Fatal(err)
					}
				}
				for _, r := range c.after {
					storeLogin(t, d.s.credentials, r, "another-token")
				}
				_, err := d.deploy(req, nil)
				d.s.wg.Wait()
				if c.want == "" {
					basic := base64.StdEncoding.EncodeToString([]byte("anna:another-token"))
					if err != nil || !strings.Contains(got.config, basic) {
						t.Errorf("deploy = %v, config %s", err, got.config)
					}
					return
				}
				if e, ok := errors.AsType[*Error](err); !ok || e.Code != c.want || len(d.up.runs) != 0 {
					t.Errorf("deploy = %v, %d runs", err, len(d.up.runs))
				}
			})
		})
	}
}

// UR-T-5: bringing the deployed state back pulls nothing and gets no login;
// updating it does.
func TestDeployedStateCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := applied(t, service(""))
		withLogins(t, d.env, "docker.io")
		got := captureCredential(t, d)
		if _, st := d.startDeployed(t, ""); st.Outcome != JobApplied || got.file != "" {
			t.Errorf("never: %+v, file %q", st, got.file)
		}
		if _, st := d.startDeployed(t, PullAlways); st.Outcome != JobApplied || got.config == "" {
			t.Errorf("always: %+v, config %q", st, got.config)
		}
	})
}

// UR-T-3: Compose output that mirrors token, base64, header and Bearer, also
// at the cut of a line, reaches nobody.
func TestUpOutputMasked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, `{"name":"web","services":{"app":{"image":"ghcr.io/a/b:1"}}}`)
		withLogins(t, d.env, "ghcr.io")
		basic := base64.StdEncoding.EncodeToString([]byte("anna:" + loginToken))
		header := base64.URLEncoding.EncodeToString([]byte(`{"username":"anna","password":` +
			`"other form","serveraddress":"ghcr.io"}`))
		auth, err := d.s.credentials.Select("ghcr.io", false, false)
		if err != nil {
			t.Fatal(err)
		}
		quoted, _ := json.Marshal(loginToken)
		run := d.up.run
		d.up.run = func(ctx context.Context, emit func(string, bool)) upResult {
			for _, line := range []string{
				"denied: " + loginToken + " " + basic + " " + strings.TrimRight(basic, "="),
				"X-Registry-Auth: " + auth.Header.Reveal() + " other " + header,
				`{"password":` + string(quoted) + `}`,
				"Authorization: Bearer opaque-realm-token.abc",
			} {
				emit(line, false)
			}
			// The worker cut the line inside a form.
			long := strings.Repeat("x", maxRawLine-len(auth.Header.Reveal())/2) + auth.Header.Reveal()
			emit(long[:maxRawLine], true)
			emit(strings.Repeat("y", 100)+loginToken[:12], true)
			return run(ctx, emit)
		}
		st := d.start(t)
		status, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		events, err := json.Marshal(d.events)
		if err != nil {
			t.Fatal(err)
		}
		all := string(status) + string(events) + d.log.String()
		escaped := strings.Trim(string(quoted), `"`)
		for _, secret := range []string{"S3cret", escaped[:10], basic[:12], auth.Header.Reveal()[:16], header[:16],
			"opaque-realm-token"} {
			if strings.Contains(all, secret) {
				t.Errorf("%q in %s", secret, all)
			}
		}
		if len(st.Lines) < 6 || !strings.HasPrefix(st.Lines[0], "denied: "+maskedValue) {
			t.Errorf("lines = %q", st.Lines)
		}
	})
}

// UR-T-5: files a killed helper left are removed at start, also while the up
// unit cannot be proven inactive.
func TestAuthFilesRemovedAtStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := deployed1(t, service(""))
		d.s.up = &stuckUp{upFake: d.up, stuck: true}
		if err := os.Mkdir(d.s.runDir, 0o750); err != nil {
			t.Fatal(err)
		}
		left := filepath.Join(d.s.runDir, newJobID()+authSuffix)
		if err := os.WriteFile(left, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		d.s.Start()
		if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stat = %v", err)
		}
	})
}

// N-3: check names the registries whose stored login is used or held back, and
// nothing of the login.
func TestCheckRegistryLogins(t *testing.T) {
	const engineError = "docker info: SECRET_ENGINE_TEXT /run/docker.sock"
	insecure := func(t *testing.T, _ *env, i *registryInfo, _ string) {
		i.cfg.IndexConfigs = map[string]struct {
			Secure bool `json:"Secure"`
		}{"ghcr.io": {}}
	}
	mirror := func(_ *testing.T, _ *env, i *registryInfo, _ string) { i.cfg.Mirrors = []string{"https://m.example/"} }
	paused := func(t *testing.T, e *env, _ *registryInfo, _ string) {
		auth, err := e.s.credentials.Select("ghcr.io", false, false)
		if err != nil || !e.s.credentials.Refused(t.Context(), auth) {
			t.Fatalf("not paused: %v", err)
		}
	}
	noInfo := func(_ *testing.T, _ *env, i *registryInfo, _ string) { i.err = errors.New(engineError) }
	unreadable := func(t *testing.T, _ *env, _ *registryInfo, file string) {
		if err := os.WriteFile(file, []byte(`{"token":"`+"SECRET_FILE_TEXT"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skipped := func(pairs ...string) []registryauth.SkippedLogin {
		out := []registryauth.SkippedLogin{}
		for i := 0; i < len(pairs); i += 2 {
			out = append(out, registryauth.SkippedLogin{Registry: pairs[i], Reason: pairs[i+1]})
		}
		return out
	}
	for _, c := range []struct {
		name   string
		images []string
		stored []string
		change func(*testing.T, *env, *registryInfo, string)
		want   RegistryLogins
	}{
		{name: "no login stored", images: []string{"ghcr.io/a/b:1"}},
		{name: "no login for these images", images: []string{"nginx"}, stored: []string{"ghcr.io"}, change: noInfo},
		{name: "used, sorted", images: []string{"quay.io/a/b:1", "ghcr.io/a/b:1", "ghcr.io/a/c:1"},
			stored: []string{"quay.io", "ghcr.io", "gitea.example.org"},
			want:   RegistryLogins{Used: []string{"ghcr.io", "quay.io"}}},
		{name: "mirror", images: []string{"nginx", "ghcr.io/a/b:1"}, stored: []string{"docker.io", "ghcr.io"},
			change: mirror, want: RegistryLogins{Used: []string{"ghcr.io"}, Skipped: skipped("docker.io", "mirror")}},
		{name: "insecure", images: []string{"ghcr.io/a/b:1"}, stored: []string{"ghcr.io"}, change: insecure,
			want: RegistryLogins{Skipped: skipped("ghcr.io", "insecure")}},
		{name: "paused", images: []string{"ghcr.io/a/b:1"}, stored: []string{"ghcr.io"}, change: paused,
			want: RegistryLogins{Skipped: skipped("ghcr.io", "paused")}},
		{name: "no RegistryConfig, sorted", images: []string{"quay.io/a/b:1", "nginx", "ghcr.io/a/b:1"},
			stored: []string{"quay.io", "ghcr.io"}, change: noInfo,
			want: RegistryLogins{Skipped: skipped("ghcr.io", "unavailable", "quay.io", "unavailable")}},
		{name: "store unreadable", images: []string{"ghcr.io/a/b:1"}, stored: []string{"ghcr.io"}, change: unreadable,
			want: RegistryLogins{StoreUnreadable: true}},
		{name: "store unreadable, no registry in the model", images: []string{"sha256:" + strings.Repeat("a", 64)},
			stored: []string{"ghcr.io"}, change: unreadable},
	} {
		t.Run(c.name, func(t *testing.T) {
			var services []string
			for i, image := range c.images {
				services = append(services, fmt.Sprintf(`"s%d":{"image":%q}`, i, image))
			}
			e, rev := checkEnv(t, `{"name":"web","services":{`+strings.Join(services, ",")+`}}`)
			info := withLogins(t, e)
			dir := filepath.Join(t.TempDir(), "helper")
			e.s.credentials = registryauth.Open(dir, nil, slog.New(slog.NewTextHandler(e.log, nil)))
			for _, r := range c.stored {
				storeLogin(t, e.s.credentials, r, loginToken)
			}
			if c.change != nil {
				c.change(t, e, info, filepath.Join(dir, "registry-auth.json"))
			}
			res, err := e.check("alice", rev)
			if err != nil {
				t.Fatal(err)
			}
			if c.want.Used == nil {
				c.want.Used = []string{}
			}
			if c.want.Skipped == nil {
				c.want.Skipped = []registryauth.SkippedLogin{}
			}
			if !reflect.DeepEqual(res.RegistryLogins, c.want) {
				t.Errorf("registryLogins = %+v, want %+v", res.RegistryLogins, c.want)
			}
			data, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			basic := base64.StdEncoding.EncodeToString([]byte("anna:" + loginToken))
			for _, secret := range []string{"S3cret", "anna", basic[:12], "SECRET_", "docker.sock", "registry-auth"} {
				if strings.Contains(string(data), secret) {
					t.Errorf("%q in %s", secret, data)
				}
			}
		})
	}
}

// --pull never gets no login and names none.
func TestDeployedStateRegistryLogins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := applied(t, service(""))
		withLogins(t, d.env, "docker.io")
		for pull, want := range map[string][]string{"": {}, PullAlways: {"docker.io"}} {
			res, err := d.checkDeployed("alice", pull)
			if err != nil || !slices.Equal(res.RegistryLogins.Used, want) || len(res.RegistryLogins.Skipped) != 0 {
				t.Errorf("pull %q = %+v, %v", pull, res.RegistryLogins, err)
			}
		}
	})
}
