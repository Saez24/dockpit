package stackspec

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const webappsDir = "/mnt/user/appdata/compose/webapps"

// webapps mirrors a project with live containers for some services and none
// for the others.
const webapps = `services:
  finoro-backend:
    image: alpine
    env_file:
      - {path: ../secrets/finoro.env, format: raw}
    volumes:
      - ../../volumes/finoro:/data
  quittly:
    image: alpine
    env_file:
      - {path: ../secrets/quittly.env, format: raw}
      - {path: ../secrets/quittly-optional.env, format: raw, required: false}
    environment:
      MODE: explicit
    volumes:
      - ../../volumes/quittly:/data:ro
      - type: bind
        source: ./conf
        target: /conf
  nginx-webserver:
    image: nginx
    volumes:
      - ./nginx.conf:/etc/nginx/nginx.conf:ro
`

func liveWith(dir string) map[string]*dockeredit.Inspect {
	return map[string]*dockeredit.Inspect{"finoro-backend": {
		Config: dockeredit.ContainerConfig{
			Env:    []string{"FROM_DOCKER=1"},
			Labels: map[string]string{composeWorkingDirLabel: dir},
		},
		Mounts: []dockeredit.MountPoint{{Type: "bind", Source: "/mnt/user/appdata/volumes/finoro", Destination: "/data", RW: true}},
	}}
}

// fakeReader serves files from a map and records every request.
type fakeReader struct {
	files map[string]string
	calls []string
	err   error
	// secretRoot simulates an approved directory outside the project; the
	// real decision is the reader's (dockeredit tests).
	secretRoot string
}

func (f *fakeReader) read(_ context.Context, dir, rel string) (dockeredit.HostEnvFile, error) {
	p := path.Join(dir, rel)
	f.calls = append(f.calls, p)
	if f.err != nil {
		return dockeredit.HostEnvFile{}, f.err
	}
	if !strings.HasPrefix(p, dir+"/") && (f.secretRoot == "" || !strings.HasPrefix(p, f.secretRoot+"/")) {
		return dockeredit.HostEnvFile{}, dockeredit.ErrHostEnvOutside
	}
	c, ok := f.files[p]
	if !ok {
		return dockeredit.HostEnvFile{}, dockeredit.ErrHostEnvMissing
	}
	return dockeredit.HostEnvFile{Contents: c, Name: rel}, nil
}

func TestPrepareImportedWithoutLiveContainer(t *testing.T) {
	r := &fakeReader{secretRoot: "/mnt/user/appdata/compose/secrets", files: map[string]string{
		"/mnt/user/appdata/compose/secrets/quittly.env": "# c\nTOKEN=a b\nMODE=file\r\n",
	}}
	out, _, findings := PrepareImported(t.Context(), []byte(webapps), "webapps", liveWith(webappsDir), r.read)
	if out == nil || len(findings) != 0 {
		t.Fatalf("PrepareImported findings: %+v", findings)
	}
	stack := readStack(t, string(out))
	q := stack.Services["quittly"].Spec
	wantEnv := []dockeredit.EnvVar{{Name: "MODE", Value: "explicit"}, {Name: "TOKEN", Value: "a b"}}
	if !slices.Equal(q.Env, wantEnv) {
		t.Errorf("quittly env = %v, want %v", q.Env, wantEnv)
	}
	wantMounts := []dockeredit.Mount{
		{Type: "bind", Source: "/mnt/user/appdata/volumes/quittly", Target: "/data", ReadOnly: true},
		{Type: "bind", Source: webappsDir + "/conf", Target: "/conf"},
	}
	if !slices.Equal(q.Mounts, wantMounts) {
		t.Errorf("quittly mounts = %+v, want %+v", q.Mounts, wantMounts)
	}
	n := stack.Services["nginx-webserver"].Spec.Mounts
	if len(n) != 1 || n[0].Source != webappsDir+"/nginx.conf" || !n[0].ReadOnly {
		t.Errorf("nginx mounts = %+v", n)
	}
	// The service with a live container keeps the Docker view and reads no file.
	f := stack.Services["finoro-backend"].Spec
	if !slices.Equal(f.Env, []dockeredit.EnvVar{{Name: "FROM_DOCKER", Value: "1"}}) ||
		f.Mounts[0].Source != "/mnt/user/appdata/volumes/finoro" {
		t.Errorf("finoro changed: env %v mounts %+v", f.Env, f.Mounts)
	}
	for _, c := range r.calls {
		if strings.Contains(c, "finoro") {
			t.Errorf("reader asked for live service file %q", c)
		}
	}
}

func TestPrepareImportedDirectoryLabel(t *testing.T) {
	two := liveWith(webappsDir)
	two["other"] = &dockeredit.Inspect{Config: dockeredit.ContainerConfig{Labels: map[string]string{composeWorkingDirLabel: "/elsewhere"}}}
	noLabel := liveWith(webappsDir)
	delete(noLabel["finoro-backend"].Config.Labels, composeWorkingDirLabel)
	tests := []struct {
		name string
		live map[string]*dockeredit.Inspect
		code string
	}{
		{"missing", noLabel, "bind_relative"},
		{"inconsistent", two, "bind_relative"},
		{"relative", liveWith("compose/webapps"), "bind_relative"},
		{"unclean", liveWith(webappsDir + "/../x"), "bind_relative"},
		{"root", liveWith("/"), "bind_relative"},
		{"control char", liveWith(webappsDir + "\n"), "bind_relative"},
		{"colon", liveWith("/a:b"), "bind_relative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeReader{}
			out, _, findings := PrepareImported(t.Context(), []byte(webapps), "webapps", tt.live, r.read)
			if out != nil || !slices.ContainsFunc(findings, func(f Finding) bool { return f.Code == tt.code }) {
				t.Fatalf("expected %s, got findings %+v", tt.code, findings)
			}
			if len(r.calls) != 0 {
				t.Errorf("reader called without a trustworthy project directory: %v", r.calls)
			}
		})
	}
}

func TestPrepareImportedHostEnvFiles(t *testing.T) {
	const dir = "/p"
	svc := func(envFile string) string {
		return "services:\n  app:\n    image: alpine\n    env_file: " + envFile + "\n"
	}
	live := map[string]*dockeredit.Inspect{"db": {Config: dockeredit.ContainerConfig{Labels: map[string]string{composeWorkingDirLabel: dir}}}}
	tests := []struct {
		name  string
		yaml  string
		files map[string]string
		err   error
		want  string // finding code, "" for success
		env   []dockeredit.EnvVar
	}{
		{"long form relative", svc("[{path: s/a.env, format: raw}]"), map[string]string{"/p/s/a.env": "A=1\n"}, nil, "", []dockeredit.EnvVar{{Name: "A", Value: "1"}}},
		{"dot segments staying inside", svc("[{path: ./s/../a.env, format: raw}]"), map[string]string{"/p/a.env": "A=1\n"}, nil, "", []dockeredit.EnvVar{{Name: "A", Value: "1"}}},
		{"absolute outside", svc("[{path: /abs/a.env, format: raw}]"), map[string]string{"/abs/a.env": "A=1\n"}, nil, "env_file_outside_project", nil},
		{"absolute inside", svc("[{path: /p/a.env, format: raw}]"), map[string]string{"/p/a.env": "A=1\n"}, nil, "", []dockeredit.EnvVar{{Name: "A", Value: "1"}}},
		{"absolute into the secret root", svc("[{path: /s/a.env, format: raw}]"), map[string]string{"/s/a.env": "A=1\n"}, nil, "", []dockeredit.EnvVar{{Name: "A", Value: "1"}}},
		{"absolute unclean is not cleaned", svc("[{path: /p/x/../a.env, format: raw}]"), map[string]string{"/p/a.env": "A=1\n"}, nil, "invalid_value", nil},
		{"absolute needs raw", svc("[{path: /p/a.env}]"), map[string]string{"/p/a.env": "A=1\n"}, nil, "invalid_value", nil},
		{"parent escape outside every root", svc("[{path: ../t/a.env, format: raw}]"), map[string]string{"/t/a.env": "A=1\n"}, nil, "env_file_outside_project", nil},
		{"parent escape into the secret root", svc("[{path: ../s/a.env, format: raw}]"), map[string]string{"/s/a.env": "A=1\n"}, nil, "", []dockeredit.EnvVar{{Name: "A", Value: "1"}}},
		{"parent escape after descent", svc("[{path: a/../../a.env, format: raw}]"), map[string]string{"/a.env": "A=1\n"}, nil, "env_file_outside_project", nil},
		{"optional file in the secret root skipped", svc("[{path: ../s/a.env, format: raw, required: false}]"), nil, nil, "", []dockeredit.EnvVar{}},
		{"bare parent", svc("[{path: .., format: raw}]"), nil, nil, "env_file_outside_project", nil},
		{"string form is never read", svc("../s/a.env"), map[string]string{"/s/a.env": "A=1\n"}, nil, "invalid_value", nil},
		{"later file wins", svc("[{path: a.env, format: raw}, {path: b.env, format: raw}]"), map[string]string{"/p/a.env": "A=1\nB=1\n", "/p/b.env": "B=2\n"}, nil, "", []dockeredit.EnvVar{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}}},
		{"string form needs raw", svc("a.env"), map[string]string{"/p/a.env": "A=1\n"}, nil, "invalid_value", nil},
		{"string list needs raw", svc("[a.env]"), map[string]string{"/p/a.env": "A=1\n"}, nil, "invalid_value", nil},
		{"format omitted", svc("[{path: a.env}]"), map[string]string{"/p/a.env": "A=1\n"}, nil, "invalid_value", nil},
		{"required missing", svc("[{path: a.env, format: raw}]"), nil, nil, "required_missing", nil},
		{"explicit required missing", svc("[{path: a.env, format: raw, required: true}]"), nil, nil, "required_missing", nil},
		{"optional missing skipped", svc("[{path: a.env, format: raw, required: false}]"), nil, nil, "", []dockeredit.EnvVar{}},
		{"not an env file", svc("[{path: a.env, format: raw}]"), map[string]string{"/p/a.env": "root:x:0:0:root:/root:/bin/sh\n"}, nil, "invalid_value", nil},
		{"passthrough", svc("[{path: a.env, format: raw}]"), map[string]string{"/p/a.env": "A\n"}, nil, "env_passthrough_unsupported", nil},
		{"reader rejects", svc("[{path: a.env, format: raw}]"), nil, dockeredit.ErrHostEnvRejected, "invalid_value", nil},
		{"reader fails", svc("[{path: a.env, format: raw}]"), nil, errors.New("open /p/a.env: secret-sentinel"), "invalid_value", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeReader{files: tt.files, err: tt.err, secretRoot: "/s"}
			out, _, findings := PrepareImported(t.Context(), []byte(tt.yaml), "demo", live, r.read)
			if tt.want != "" {
				if out != nil || len(findings) != 1 || findings[0].Code != tt.want {
					t.Fatalf("findings %+v, want one %s", findings, tt.want)
				}
				if findings[0].Path != "services.app.env_file[0]" && findings[0].Path != "services.app.env_file" {
					t.Errorf("finding path %q does not point at the env_file entry", findings[0].Path)
				}
				return
			}
			if out == nil || len(findings) != 0 {
				t.Fatalf("findings %+v", findings)
			}
			got := readStack(t, string(out)).Services["app"].Spec.Env
			if len(tt.env) == 0 {
				if len(got) != 0 {
					t.Errorf("env = %v, want empty", got)
				}
				return
			}
			if !slices.Equal(got, tt.env) {
				t.Errorf("env = %v, want %v", got, tt.env)
			}
		})
	}
}

func TestPrepareImportedNoReaderLeavesEnvUnresolved(t *testing.T) {
	const y = "services:\n  app:\n    image: alpine\n    env_file: [{path: a.env, format: raw}]\n"
	_, _, findings := PrepareImported(t.Context(), []byte(y), "demo", liveWith(webappsDir), nil)
	if len(findings) != 1 || findings[0].Code != "required_missing" {
		t.Fatalf("findings %+v, want required_missing", findings)
	}
}

func TestPrepareImportedHostEnvBudgets(t *testing.T) {
	var b strings.Builder
	b.WriteString("services:\n  app:\n    image: alpine\n    env_file:\n")
	files := map[string]string{}
	for i := range maxEnvFiles + 1 {
		name := "f" + string(rune('a'+i/26)) + string(rune('a'+i%26)) + ".env"
		b.WriteString("      - {path: " + name + ", format: raw}\n")
		files["/p/"+name] = "K" + name[1:3] + "=1\n"
	}
	live := liveWith("/p")
	r := &fakeReader{files: files}
	out, _, findings := PrepareImported(t.Context(), []byte(b.String()), "demo", live, r.read)
	if out != nil || len(findings) == 0 || findings[0].Code != "too_many" {
		t.Fatalf("findings %+v, want too_many", findings)
	}
	if len(r.calls) > maxEnvFiles {
		t.Errorf("reader called %d times, budget %d", len(r.calls), maxEnvFiles)
	}

	big := strings.Repeat("A=1\n", 40<<10) // 160 KiB each
	r = &fakeReader{files: map[string]string{"/p/a.env": big, "/p/b.env": big}}
	const two = "services:\n  app:\n    image: alpine\n    env_file: [{path: a.env, format: raw}, {path: b.env, format: raw}]\n"
	out, _, findings = PrepareImported(t.Context(), []byte(two), "demo", live, r.read)
	if out != nil || len(findings) != 1 || findings[0].Code != "yaml_too_large" {
		t.Fatalf("findings %+v, want yaml_too_large", findings)
	}
}

func TestPrepareImportedHostEnvReadsEachFileOnce(t *testing.T) {
	const y = `services:
  a:
    image: alpine
    env_file: [{path: shared.env, format: raw}]
  b:
    image: alpine
    env_file: [{path: shared.env, format: raw}]
`
	r := &fakeReader{files: map[string]string{"/p/shared.env": "K=v\n"}}
	if out, _, findings := PrepareImported(t.Context(), []byte(y), "demo", liveWith("/p"), r.read); out == nil {
		t.Fatalf("findings %+v", findings)
	}
	if len(r.calls) != 1 {
		t.Errorf("reader calls = %v, want one", r.calls)
	}
}

func TestPrepareImportedCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	r := &fakeReader{files: map[string]string{"/p/a.env": "A=1\n"}}
	cancel()
	const y = "services:\n  app:\n    image: alpine\n    env_file: [{path: a.env, format: raw}]\n"
	_, _, findings := PrepareImported(ctx, []byte(y), "demo", liveWith("/p"), r.read)
	if len(findings) != 1 || findings[0].Code != "rate_limited" || len(r.calls) != 0 {
		t.Fatalf("findings %+v calls %v", findings, r.calls)
	}
}

func TestPrepareImportedSecretsNeverInFindings(t *testing.T) {
	const secret = "secret-sentinel-4711"
	cases := map[string]string{
		"bad key":     "bad key=" + secret + "\n",
		"binary-ish":  secret + "\x00\xff\n",
		"passthrough": secret + "\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			r := &fakeReader{files: map[string]string{"/p/a.env": content}}
			const y = "services:\n  app:\n    image: alpine\n    env_file: [{path: a.env, format: raw}]\n"
			out, _, findings := PrepareImported(t.Context(), []byte(y), "demo", liveWith("/p"), r.read)
			if out != nil || len(findings) == 0 {
				t.Fatal("hostile env file accepted")
			}
			for _, f := range findings {
				if strings.Contains(f.Code+f.Path+f.Service, secret) || strings.Contains(f.Code+f.Path+f.Service, "/p/a.env") {
					t.Errorf("finding leaks content or host path: %+v", f)
				}
			}
		})
	}
}

// FuzzPrepareImportedEnvPath checks that whatever env_file path the YAML
// names, the reader only ever sees a clean relative path.
func FuzzPrepareImportedEnvPath(f *testing.F) {
	for _, s := range []string{"a.env", "../a.env", "/etc/passwd", "/p/a.env", "/p//a.env", "/p/../a.env", "/p/a.env/", "/p", "/", "a/../../b", "./a", "a//b", "..", ".", "a\x00", "~/a", "a:b", "\\a"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, file string) {
		if strings.ContainsAny(file, "\n\r\"'\\") {
			t.Skip()
		}
		var seen []string
		read := func(_ context.Context, dir, rel string) (dockeredit.HostEnvFile, error) {
			// Climbing out is the reader's call, but only as a clean relative path.
			if dir != "/p" || rel == "" || path.IsAbs(rel) || path.Clean(rel) != rel {
				t.Fatalf("reader got dir %q rel %q", dir, rel)
			}
			seen = append(seen, rel)
			return dockeredit.HostEnvFile{}, dockeredit.ErrHostEnvMissing
		}
		y := "services:\n  app:\n    image: alpine\n    env_file: [{path: \"" + file + "\", format: raw, required: false}]\n"
		PrepareImported(t.Context(), []byte(y), "demo", liveWith("/p"), read)
		_ = seen
	})
}

// SF-20: absolute references pass through the reader like relative ones, and
// every file read is listed per service with its source.
func TestPrepareImportedEnvFileList(t *testing.T) {
	const y = `services:
  a:
    image: alpine
    env_file:
      - {path: /p/sub/shared.env, format: raw}
      - {path: sub/shared.env, format: raw}
      - {path: /roots/policy/p.env, format: raw}
      - {path: ../roots/ui/u.env, format: raw}
      - {path: /p/none.env, format: raw, required: false}
  b:
    image: alpine
    env_file: [{path: sub/shared.env, format: raw}]
`
	files := map[string]hostFile{
		"sub/shared.env":        {name: "sub/shared.env"},
		"../roots/policy/p.env": {name: "p.env", secret: true},
		"../roots/ui/u.env":     {name: "u.env", secret: true, folder: "9f2c1a7b4e0d5c36"},
	}
	var calls []string
	read := func(_ context.Context, _, rel string) (dockeredit.HostEnvFile, error) {
		calls = append(calls, rel)
		f, ok := files[rel]
		if !ok {
			return dockeredit.HostEnvFile{}, dockeredit.ErrHostEnvMissing
		}
		return dockeredit.HostEnvFile{Contents: "K=secret-sentinel\n", Name: f.name, Secret: f.secret, FolderID: f.folder}, nil
	}
	out, list, findings := PrepareImported(t.Context(), []byte(y), "demo", liveWith("/p"), read)
	if out == nil || len(findings) != 0 {
		t.Fatalf("findings %+v", findings)
	}
	want := []dockeredit.StackEnvFile{
		{Service: "a", Name: "sub/shared.env", Source: dockeredit.StackEnvProject},
		{Service: "a", Name: "p.env", Source: dockeredit.StackEnvPolicy},
		{Service: "a", Name: "u.env", Source: dockeredit.StackEnvUI},
		{Service: "b", Name: "sub/shared.env", Source: dockeredit.StackEnvProject},
	}
	if !slices.Equal(list, want) {
		t.Errorf("env files = %+v, want %+v", list, want)
	}
	if wantCalls := []string{"sub/shared.env", "../roots/policy/p.env", "../roots/ui/u.env", "none.env"}; !slices.Equal(calls, wantCalls) {
		t.Errorf("reader calls = %v, want %v", calls, wantCalls)
	}
}

// hostFile is one answer of the reader in TestPrepareImportedEnvFileList.
type hostFile struct {
	name   string
	secret bool
	folder string
}

// SF-T-34: outside the import an absolute reference stays what it was, a key
// into the uploaded contents or a reference Docker has already resolved.
func TestAbsoluteEnvFileOutsideImportUnchanged(t *testing.T) {
	const y = "services:\n  app:\n    image: alpine\n    env_file: [{path: /p//a.env, format: raw}]\n"
	if out, findings := Prepare([]byte(y), "demo", "/p", map[string]string{"/p//a.env": "A=1\n"}); out == nil {
		t.Errorf("Prepare findings %+v", findings)
	}
	live := map[string]*dockeredit.Inspect{"app": {Config: dockeredit.ContainerConfig{Env: []string{"A=1"}}}}
	r := &fakeReader{}
	out, list, findings := PrepareImported(t.Context(), []byte(y), "demo", live, r.read)
	if out == nil || len(list) != 0 || len(r.calls) != 0 {
		t.Errorf("live service: findings %+v, list %v, calls %v", findings, list, r.calls)
	}
}
