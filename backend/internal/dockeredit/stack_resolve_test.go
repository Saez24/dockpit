package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

const (
	testProjectDir = "/home/anna/compose/media"
	testEnvPath    = "/home/anna/compose/secrets/x.env"
	testSecret     = "sekretvalue-one"
)

// secretEnv is a fake [SecretEnvReader] with one file.
type secretEnv struct {
	contents string
	err      error
	hook     func()
	read     []string
}

func (e *secretEnv) reader(_ context.Context, _, target string) (HostEnvFile, error) {
	e.read = append(e.read, target)
	if e.hook != nil {
		e.hook()
	}
	if e.err != nil {
		return HostEnvFile{}, e.err
	}
	return HostEnvFile{Contents: e.contents, Name: "x.env", FolderID: "0123456789abcdef", ActorBound: true}, nil
}

// useEnvFile gives service an env_file as the parser would report it.
func useEnvFile(f *applyFixture, service, file string, required bool) *secretEnv {
	svc := f.def.Services[service]
	svc.EnvFiles = []StackEnvRef{{File: file, Required: required, Path: "services." + service + ".env_file[0]"}}
	f.def.Services[service] = svc
	f.def.Unresolved = true
	env := &secretEnv{contents: "TOKEN=" + testSecret + "\n"}
	f.s.StackReadSecretEnv = env.reader
	return env
}

func (f *applyFixture) setProjectDirectory(t *testing.T, user, dir string) {
	t.Helper()
	rev, _, err := f.s.SaveStack(t.Context(), user, testStackName,
		&StackSaveRequest{YAML: testStackYAML, BaseRevision: f.rev, ProjectDirectory: &dir})
	if err != nil {
		t.Fatalf("save: %v", errText(err))
	}
	f.rev = rev
}

// createRecorder keeps the create bodies; the fake engine drops the env.
type createRecorder struct {
	*fakeApplyEngine
	bodies map[string]string
}

func (e *createRecorder) ContainerCreate(ctx context.Context, name string, body []byte) (string, error) {
	e.bodies[name] = string(body)
	return e.fakeApplyEngine.ContainerCreate(ctx, name, body)
}

func requireNoSecret(t *testing.T, what, text string) {
	t.Helper()
	if strings.Contains(text, "sekretvalue") {
		t.Errorf("%s contains an env value: %s", what, text)
	}
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func requireStateWithoutSecret(t *testing.T, s *Service) {
	t.Helper()
	err := filepath.WalkDir(s.StateDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		requireNoSecret(t, p, string(raw))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// EF-T-1, EF-T-3, EF-T-12.
func TestStackEnvFileValuesStayOffDisk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		env := useEnvFile(f, "app", "../secrets/x.env", true)
		f.setProjectDirectory(t, f.user, testProjectDir)

		res, err := f.preview(t)
		if err != nil {
			t.Fatal(errText(err))
		}
		requireNoSecret(t, "preview", jsonText(t, res))
		want := StackPreviewEnvFile{Service: "app", Image: "jellyfin/jellyfin:10.10", Path: testEnvPath, Source: StackEnvUI}
		if len(res.EnvFiles) != 1 || res.EnvFiles[0] != want || res.ProjectDirectory != testProjectDir ||
			slices.Contains(res.Warnings, WarnDraftForeignAuthor) {
			t.Errorf("preview = %+v", res)
		}

		env.contents = "TOKEN=sekretvalue-two\n"
		var failure *Error
		if _, _, err := f.apply(t, res.ConfirmNonce); !errors.As(err, &failure) || failure.Code != ErrCodeConflict {
			t.Fatalf("apply after a changed file = %v, want conflict", err)
		}

		rec := &createRecorder{fakeApplyEngine: f.ae, bodies: map[string]string{}}
		f.s.Engine = rec
		_, st := f.run(t)
		assertOutcomeOf(t, st, OutcomeApplied)
		if !strings.Contains(rec.bodies["media-app-1"], "TOKEN=sekretvalue-two") {
			t.Error("app was created without the env value")
		}
		if strings.Contains(rec.bodies["media-db-1"], "TOKEN") {
			t.Error("db got the env value of app")
		}
		if got := readStackMeta(t, f.s).DeployedProjectDirectory; got != testProjectDir {
			t.Errorf("deployedProjectDirectory = %q", got)
		}
		requireStateWithoutSecret(t, f.s)
		requireNoSecret(t, "audit", fmt.Sprintf("%+v", f.a))
		details, err := f.s.GetStack(testStackName)
		if err != nil {
			t.Fatal(err)
		}
		requireNoSecret(t, "get", jsonText(t, details))

		// The fake container has no env, so the variable counts as added.
		env.contents = "TOKEN=sekretvalue-three\n"
		res, err = f.preview(t)
		if err != nil {
			t.Fatal(errText(err))
		}
		requireNoSecret(t, "replace preview", jsonText(t, res))
		var kinds []string
		for _, sv := range res.Services {
			for _, c := range sv.Changes {
				if c.Path == "env.TOKEN" {
					kinds = append(kinds, c.Kind)
				}
			}
		}
		if !slices.Equal(kinds, []string{ChangeAdded}) {
			t.Errorf("env change kinds = %q", kinds)
		}
	})
}

func TestStackEnvFileForeignAuthor(t *testing.T) {
	f := newApplyFixture(t)
	useEnvFile(f, "app", testEnvPath, true)
	f.setProjectDirectory(t, "bob", testProjectDir)
	res, err := f.preview(t)
	if err != nil {
		t.Fatal(errText(err))
	}
	if !slices.Contains(res.Warnings, WarnDraftForeignAuthor) || res.DraftSavedBy != "bob" || res.DraftSavedAt == nil {
		t.Errorf("preview = %+v", res)
	}
}

func TestStackEnvFileFindings(t *testing.T) {
	for _, tt := range []struct {
		name, file, dir string
		required        bool
		err             error
		finding, code   string
	}{
		{name: "no release", file: testEnvPath, required: true, err: ErrHostEnvOutside, finding: "env_file_outside_project"},
		{name: "rejected", file: testEnvPath, required: true, err: ErrHostEnvRejected, finding: CodeInvalidValue},
		{name: "missing", file: testEnvPath, required: true, err: ErrHostEnvMissing, finding: "required_missing"},
		{name: "optional missing", file: testEnvPath, err: ErrHostEnvMissing},
		{name: "relative without directory", file: "x.env", required: true, finding: "required_missing"},
		{name: "unclean", file: "/home/anna/../x.env", required: true, finding: CodeInvalidValue},
		{name: "busy", file: testEnvPath, required: true, err: ErrHostEnvBusy, code: ErrCodeRateLimited},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newApplyFixture(t)
			env := useEnvFile(f, "app", tt.file, tt.required)
			env.err = tt.err
			_, err := f.preview(t)
			var failure *Error
			switch {
			case tt.finding == "" && tt.code == "":
				if err != nil {
					t.Fatal(errText(err))
				}
			case !errors.As(err, &failure):
				t.Fatalf("err = %v", err)
			case tt.code != "":
				if failure.Code != tt.code {
					t.Errorf("code = %s, want %s", failure.Code, tt.code)
				}
			case failure.Stack == nil || len(failure.Stack.Findings) != 1 || failure.Stack.Findings[0].Code != tt.finding:
				t.Errorf("failure = %s, want finding %s", errText(err), tt.finding)
			}
		})
	}
}

// A-3: env files are read without the stack mutex (a save would deadlock
// otherwise), and a project directory changed meanwhile ends the apply.
func TestStackApplyRechecksProjectDirectory(t *testing.T) {
	f := newApplyFixture(t)
	env := useEnvFile(f, "app", testEnvPath, true)
	f.setProjectDirectory(t, f.user, testProjectDir)
	nonce := f.previewNonce(t)
	env.hook = func() {
		env.hook = nil
		f.setProjectDirectory(t, f.user, "/home/anna/compose/other")
	}
	var failure *Error
	if _, _, err := f.apply(t, nonce); !errors.As(err, &failure) || failure.Code != ErrCodeConflict {
		t.Fatalf("apply = %v, want conflict", err)
	}
	if calls := f.ae.callLog(); len(calls) != 0 {
		t.Errorf("calls = %q", calls)
	}
}

// EF-T-11.
func TestStackUpdateWithEnvFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var env *secretEnv
		f := newStackUpdateFixture(t, func(a *applyFixture) {
			env = useEnvFile(a, "app", "../secrets/x.env", true)
			a.setProjectDirectory(t, a.user, testProjectDir)
		})
		// The update resolves against the deployed directory, not the draft's.
		f.setProjectDirectory(t, f.user, "/home/anna/compose/other")
		env.read = nil
		res, err := f.updatePreview(t, stackUpdateReq())
		if err != nil {
			t.Fatal(errText(err))
		}
		requireNoSecret(t, "update preview", jsonText(t, res))
		if !slices.Equal(env.read, []string{testEnvPath}) {
			t.Errorf("read = %q", env.read)
		}

		env.contents = "TOKEN=sekretvalue-two\n"
		var failure *Error
		if _, err := f.updatePreview(t, stackUpdateReq()); !errors.As(err, &failure) || failure.Code != ErrCodeStackOutOfSync {
			t.Errorf("update preview after a changed file = %v", err)
		}
	})
}

// EF-6b.
func TestCheckStackRefusesUnresolved(t *testing.T) {
	f := newApplyFixture(t)
	useEnvFile(f, "app", testEnvPath, true)
	var failure *Error
	if _, err := f.s.checkStack(t.Context(), f.user, f.def, EngineInfo{}, false, nil, nil, false); !errors.As(err, &failure) || failure.Code != ErrCodeInternal {
		t.Errorf("checkStack = %v", err)
	}
}

// EF-T-4.
func TestProjectDirectoryAllowed(t *testing.T) {
	s := &Service{Roots: []string{"/srv/docker"}}
	for dir, want := range map[string]bool{
		"/home/anna/compose":                     true,
		"/srv/docker/media":                      true,
		"/home/anna":                             false,
		"/home":                                  false,
		"/etc":                                   false,
		"/":                                      false,
		"relative/path":                          false,
		"/home/anna/../etc":                      false,
		"/home/anna/compose/":                    false,
		"/home/anna/.config":                     false,
		"/home/anna/a:b":                         false,
		"/home/anna/a\nb":                        false,
		"/home/anna/" + strings.Repeat("a", 512): false,
		"/srv/other":                             false,
		"/home/anna/compose/.hidden":             false,
		"/home/anna/compose/a\\b":                false,
		"/home/anna/compose/volumes/webapps":     true,
		"/srv/docker":                            true,
		"/home/anna/compose/with space/and-ümlaut_1.2.3": true,
	} {
		if got := s.projectDirectoryAllowed(dir); got != want {
			t.Errorf("projectDirectoryAllowed(%q) = %v, want %v", dir, got, want)
		}
	}
}

func FuzzParseRawEnv(f *testing.F) {
	f.Add("A=1\n# c\n\nB=x=y\r\n")
	f.Add("\ufeffA=1")
	f.Add("NOVALUE")
	f.Fuzz(func(t *testing.T, raw string) {
		values := map[string]string{}
		if ParseRawEnv(raw, values) != "" {
			return
		}
		for name := range values {
			if !reStackEnvName.MatchString(name) {
				t.Errorf("name %q", name)
			}
		}
		if len(values) > maxStackEnvEntries {
			t.Errorf("%d entries", len(values))
		}
	})
}

// EF-7: the editor reader knows no project directory.
func TestReadSecretEnvScope(t *testing.T) {
	base := realTempDir(t)
	secrets := filepath.Join(base, "secrets")
	mustWrite(t, filepath.Join(secrets, "s.env"), "S=1\n")
	mustWrite(t, filepath.Join(base, "project", "in.env"), "I=1\n")
	g := testGuard(t, base, secrets)
	r := newHostEnvReader(hostEnvFileTimeout, *g, readHostEnvFile)

	file, err := r.ReadSecret(t.Context(), "anna", filepath.Join(secrets, "s.env"))
	if err != nil || file.Contents != "S=1\n" || file.ActorBound {
		t.Errorf("root-owned secret root = %+v, %v", file, err)
	}
	for name, target := range map[string]string{
		"project directory": filepath.Join(base, "project", "in.env"),
		"parent reference":  secrets + "/../project/in.env",
		"relative":          "s.env",
	} {
		if file, err := r.ReadSecret(t.Context(), "anna", target); err == nil || file.Contents != "" {
			t.Errorf("%s was read: %+v", name, file)
		}
	}
	if _, err := r.ReadSecret(t.Context(), "", filepath.Join(secrets, "s.env")); !errors.Is(err, ErrHostEnvRejected) {
		t.Errorf("without actor = %v", err)
	}
}

// EF-7b: a secret root of an owner is only read for that user.
func TestReadSecretEnvOwnerRoot(t *testing.T) {
	anchor := realTempDir(t)
	const rootUID, ownerUID = 7000, 7001
	home := filepath.Join(anchor, "home", "saez")
	secrets := filepath.Join(home, "compose", "secrets")
	mustWrite(t, filepath.Join(secrets, "own.env"), "OWN=1\n")
	g := testGuard(t, anchor, secrets)
	g.rootUID, g.anchor = rootUID, filepath.Join(anchor, "home")
	g.owners = []SecretOwner{{Name: "saez", UID: ownerUID, Home: home}}
	g.uidOf = virtualOwners(rootUID, ownerUID)
	g.lookup = func(string) (uint32, string, error) { return ownerUID, home, nil }
	g.isAdmin = func(string) bool { return true }
	r := newHostEnvReader(hostEnvFileTimeout, *g, readHostEnvFile)
	target := filepath.Join(secrets, "own.env")

	file, err := r.ReadSecret(t.Context(), "saez", target)
	if err != nil || file.Contents != "OWN=1\n" || !file.ActorBound {
		t.Errorf("owner = %+v, %v", file, err)
	}
	if file, err := r.ReadSecret(t.Context(), "anna", target); !errors.Is(err, ErrHostEnvOutside) || file.Contents != "" {
		t.Errorf("other admin = %+v, %v", file, err)
	}
	// A missing subdirectory must not look different to another admin.
	if _, err := r.ReadSecret(t.Context(), "anna", filepath.Join(secrets, "nope", "a.env")); !errors.Is(err, ErrHostEnvOutside) {
		t.Errorf("other admin, missing subdirectory = %v", err)
	}
}
