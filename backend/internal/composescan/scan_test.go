package composescan

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
)

// fakeResolve replaces ${NAME} from vars.
func fakeResolve(vars map[string]string) resolveFunc {
	return func(_ context.Context, _ []level, raws []string) ([]string, error) {
		out := make([]string, len(raws))
		for i, raw := range raws {
			out[i] = os.Expand(raw, func(n string) string { return vars[n] })
		}
		return out, nil
	}
}

func rejectedCode(err error) string {
	if r, ok := errors.AsType[*rejection](err); ok {
		return r.finding.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestScan(t *testing.T) {
	deep := map[string]string{
		"a/c.yaml":     "include:\n  - b/c.yaml\n",
		"a/b/c.yaml":   "include:\n  - d/c.yaml\nservices:\n  x:\n    image: i\n",
		"a/b/d/c.yaml": "services:\n  y:\n    image: i\n",
	}
	for _, c := range []struct {
		name, yaml, version, code string
		files                     map[string]string
		vars                      map[string]string
		inputs                    []string
	}{
		{name: "plain", yaml: "services:\n  a:\n    image: i\n"},
		{name: "env and label files of every profile", inputs: []string{"e.env", "l.txt", "o.env (missing)"},
			files: map[string]string{"e.env": "A=1", "l.txt": "a=1"},
			yaml:  "services:\n  a:\n    env_file: [e.env]\n    label_file: l.txt\n  b:\n    profiles: [p]\n    env_file:\n      - path: o.env\n        required: false\n"},
		{name: "K-2 two includes before 5.8.0 are fine", version: "5.7.0", yaml: "include:\n  - a/b/c.yaml\n", files: deep,
			inputs: []string{"a/b/.env (missing)", "a/b/c.yaml", "a/b/d/.env (missing)", "a/b/d/c.yaml"}},
		{name: "K-2 third level before 5.8.0", version: "5.7.0", yaml: "include:\n  - a/c.yaml\n", files: deep,
			code: compose.FindIncludeTooDeep},
		{name: "K-2 third level release candidate", version: "5.8.0-rc.1", yaml: "include:\n  - a/c.yaml\n",
			files: deep, code: compose.FindIncludeTooDeep},
		{name: "K-2 third level with 5.8.0", version: "5.8.0", yaml: "include:\n  - a/c.yaml\n", files: deep,
			inputs: []string{"a/.env (missing)", "a/b/.env (missing)", "a/b/c.yaml", "a/b/d/.env (missing)",
				"a/b/d/c.yaml", "a/c.yaml"}},
		{name: "K-3 missing project_directory", code: compose.FindIncludeProjectDir,
			yaml:  "include:\n  - path: s.yaml\n    project_directory: gone\n",
			files: map[string]string{"s.yaml": "services: {}\n"}},
		{name: "K-3 project_directory is a file", code: compose.FindIncludeProjectDir,
			yaml:  "include:\n  - path: s.yaml\n    project_directory: s.yaml\n",
			files: map[string]string{"s.yaml": "services: {}\n"}},
		{name: "extends follows only the referenced chain",
			yaml: "services:\n  a:\n    extends: {file: x/base.yaml, service: one}\n",
			files: map[string]string{
				"x/base.yaml": "include: [never.yaml]\nservices:\n  one:\n    extends: two\n    env_file: 1.env\n" +
					"  two:\n    env_file: 2.env\n  unused:\n    env_file: 3.env\n",
			},
			inputs: []string{"x/1.env (missing)", "x/2.env (missing)", "x/base.yaml"}},
		{name: "extends cycle", code: compose.FindIncludeCycle,
			yaml: "services:\n  a:\n    extends: b\n  b:\n    extends: a\n"},
		{name: "include cycle", code: compose.FindIncludeCycle, yaml: "include: [s.yaml]\n",
			files: map[string]string{"s.yaml": "include: [compose.yaml]\n"}},
		{name: "remote include", code: compose.FindRemoteSource, yaml: "include: ['https://example.invalid/x.git']\n"},
		{name: "remote include by variable", code: compose.FindRemoteSource, yaml: "include: ['${U}']\n",
			vars: map[string]string{"U": "git@example.invalid:x.git"}},
		{name: "remote extends", code: compose.FindRemoteSource,
			yaml: "services:\n  a:\n    extends: {file: 'oci://example.invalid/x', service: s}\n"},
		{name: "empty result", code: compose.FindInputUnsupported,
			yaml: "services:\n  a:\n    env_file: ${NONE}\n"},
		{name: "control character", code: compose.FindInputUnsupported,
			yaml: "services:\n  a:\n    env_file: ${N}\n", vars: map[string]string{"N": "a\nb"}},
		{name: "env_file of another type", code: compose.FindInputUnsupported,
			yaml: "services:\n  a:\n    env_file: 7\n"},
		{name: "unknown include key", code: compose.FindInputUnsupported,
			yaml: "include:\n  - path: s.yaml\n    other: 1\n"},
		{name: "directory as include", code: compose.FindInputUnsupported, yaml: "include: [d]\n",
			files: map[string]string{"d/x": ""}},
		{name: "reset is no reference", yaml: "services:\n  a:\n    env_file: !reset [x.env]\n"},
		{name: "duplicate key", code: compose.FindInputUnsupported, yaml: "services: {}\nservices: {}\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			tree(t, root, map[string]string{"compose.yaml": c.yaml})
			tree(t, root, c.files)
			version := c.version
			if version == "" {
				version = "5.8.0"
			}
			got, err := scan(t.Context(), fakeResolve(c.vars), version, root, "compose.yaml", []byte(c.yaml))
			if code := rejectedCode(err); code != c.code {
				t.Fatalf("code = %q, want %q", code, c.code)
			}
			if c.code != "" {
				return
			}
			if names := inputNames(root, got.inputs); !slices.Equal(names, c.inputs) {
				t.Errorf("inputs = %q, want %q", names, c.inputs)
			}
		})
	}
}

func TestScanLimits(t *testing.T) {
	var many strings.Builder
	many.WriteString("services:\n  a:\n    env_file:\n")
	for i := range maxInputFiles + 1 {
		many.WriteString("      - " + strconv.Itoa(i) + ".env\n")
	}
	root := t.TempDir()
	tree(t, root, map[string]string{"compose.yaml": many.String()})
	_, err := scan(t.Context(), fakeResolve(nil), "5.8.0", root, "compose.yaml", []byte(many.String()))
	if code := rejectedCode(err); code != compose.FindInputLimit {
		t.Errorf("code = %q, want input_limit", code)
	}
}

func TestUnreadableInput(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	tree(t, root, map[string]string{"e.env": "A=1"})
	if err := os.Chmod(path.Join(root, "e.env"), 0); err != nil {
		t.Fatal(err)
	}
	_, err := scan(t.Context(), fakeResolve(nil), "5.8.0", root, "compose.yaml",
		[]byte("services:\n  a:\n    env_file: e.env\n"))
	if code := rejectedCode(err); code != compose.FindInputUnreadable {
		t.Errorf("code = %q, want input_unreadable", code)
	}
}

// call is one run of Compose seen by a fake.
type call struct {
	args, env []string
	dir       string
	stdin     string
}

func fakeWorker(calls *[]call, out func(args []string) string) worker {
	return worker{uid: 1000, euid: 1000, sandbox: func() error { return nil },
		run: func(_ context.Context, args, env []string, dir string, stdin []byte) ([]byte, []byte, error) {
			*calls = append(*calls, call{slices.Clone(args), env, dir, string(stdin)})
			return []byte(out(args)), nil, nil
		}}
}

func fakeOutput(args []string) string {
	switch {
	case slices.Contains(args, "--variables"):
		return "{}"
	case slices.Contains(args, "--profiles"):
		return "p\n"
	}
	return `{"name":"web","services":{"a":{"image":"i"}}}`
}

// TestArguments is the golden test of every argv, the environment and the
// working directory (SC-T-5, K-1).
func TestArguments(t *testing.T) {
	root := t.TempDir()
	var calls []call
	w := fakeWorker(&calls, fakeOutput)
	yaml := "services:\n  a:\n    image: i\n"
	got := w.work(t.Context(), compose.ConfigPlan{UID: 1000, Home: "/home/alice", Dir: root, File: "compose.yaml",
		Name: "web", Version: "2.35.0", YAML: []byte(yaml), Profiles: []string{"p"}})
	if got.Code != compose.ConfigOK {
		t.Fatalf("code %s %+v", got.Code, got.Findings)
	}
	tmp := ""
	for _, e := range calls[0].env {
		if v, ok := strings.CutPrefix(e, "DOCKER_CONFIG="); ok {
			tmp = path.Dir(v)
		}
	}
	base := []string{"--ansi", "never", "--progress", "plain", "-p", "web", "--project-directory", root,
		"--env-file", tmp + "/vars.env"}
	line := func(tail ...string) []string { return append(slices.Clone(base), tail...) }
	want := [][]string{
		line("--profile", "p", "-f", "-", "config", "--variables", "--format", "json"),
		line("-f", "-", "config", "--profiles"),
		line("--profile", "p", "-f", "-", "config", "--format", "json"),
		line("--profile", "p", "-f", "-", "config", "--format", "json"),
		line("--profile", "p", "-f", "-", "config", "--no-env-resolution", "--format", "json"),
	}
	if len(calls) != len(want) {
		t.Fatalf("%d calls, want %d", len(calls), len(want))
	}
	env := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "HOME=/home/alice",
		"DOCKER_CONFIG=" + tmp + "/docker", "DOCKER_HOST=unix:///nonexistent/docker.sock",
		"COMPOSE_EXPERIMENTAL_GIT_REMOTE=0", "COMPOSE_EXPERIMENTAL_OCI_REMOTE=0", "COMPOSE_ANSI=never",
		"COMPOSE_MENU=false"}
	for i, c := range calls {
		if !slices.Equal(c.args, want[i]) {
			t.Errorf("argv %d = %q, want %q", i, c.args, want[i])
		}
		if !slices.Equal(c.env, env) || c.dir != root || c.stdin != yaml {
			t.Errorf("call %d: env %q, dir %q, stdin %q", i, c.env, c.dir, c.stdin)
		}
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("private folder left: %v", err)
	}
}

// TestProbe checks the mirror of a context with two levels.
func TestProbe(t *testing.T) {
	var calls []call
	var mirrors []string
	w := fakeWorker(&calls, nil)
	s, err := newSession(w, compose.ConfigPlan{Name: "web", Dir: "/p", Home: "/home/a"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	s.w.run = func(_ context.Context, args, env []string, dir string, stdin []byte) ([]byte, []byte, error) {
		calls = append(calls, call{args, env, dir, string(stdin)})
		for i := 1; i <= s.n; i++ {
			data, err := os.ReadFile(path.Join(s.tmp, "m"+strconv.Itoa(i)+".json"))
			if err != nil {
				return nil, nil, err
			}
			mirrors = append(mirrors, string(data))
		}
		return []byte(`{"services":{"dockpit-probe":{"labels":{"k0":"a$$b","k1":"x"}}}}`), nil, nil
	}
	got, err := s.probe(t.Context(), []level{{dir: "/p/$one", envFiles: []string{"/p/e$"}}, {dir: "/p/two"}},
		[]string{"${A}", "x"})
	if err != nil || !slices.Equal(got, []string{"a$b", "x"}) {
		t.Fatalf("probe = %q, %v", got, err)
	}
	inner := `{"services":{"dockpit-probe":{"image":"x","labels":{"k0":"${A}","k1":"x"}}}}`
	outer := `{"include":[{"path":"` + s.tmp + `/m1.json","project_directory":"/p/two"}]}`
	stdin := `{"include":[{"env_file":["/p/e$$"],"path":"` + s.tmp + `/m2.json","project_directory":"/p/$$one"}]}`
	if !slices.Equal(mirrors, []string{inner, outer}) || calls[0].stdin != stdin {
		t.Errorf("mirrors = %q, stdin = %q", mirrors, calls[0].stdin)
	}
	// Literal values need no run.
	calls = nil
	if _, err := s.probe(t.Context(), nil, []string{"a", "b"}); err != nil || len(calls) != 0 {
		t.Errorf("literal probe: %v, %d calls", err, len(calls))
	}
}

func TestServe(t *testing.T) {
	plan := compose.ConfigPlan{UID: 1000, Home: "/home/alice", Dir: "/home/alice/web", File: "compose.yaml",
		Name: "web", Version: "5.8.0", YAML: []byte("services: {}\n")}
	in, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name      string
		uid, euid int
		sandbox   error
		fails     bool
		code      string
		runs      bool
	}{
		{name: "root", fails: true},
		{name: "other user", uid: 1001, euid: 1001, fails: true},
		{name: "uid differs from euid", uid: 1000, euid: 1001, fails: true},
		{name: "socket works", uid: 1000, euid: 1000, sandbox: errors.New("socket() works"),
			code: compose.ConfigSandbox},
		{name: "ok", uid: 1000, euid: 1000, code: compose.ConfigOK, runs: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls []call
			w := fakeWorker(&calls, fakeOutput)
			w.uid, w.euid = c.uid, c.euid
			w.sandbox = func() error { return c.sandbox }
			var out strings.Builder
			err := w.serve(strings.NewReader(string(in)), &out)
			if (err != nil) != c.fails {
				t.Fatalf("err = %v", err)
			}
			if (len(calls) > 0) != c.runs {
				t.Errorf("%d runs of compose", len(calls))
			}
			if c.fails {
				return
			}
			_, answer, ok := strings.Cut(out.String(), "\n")
			var got compose.ConfigAnswer
			if !ok || json.Unmarshal([]byte(answer), &got) != nil || got.Code != c.code {
				t.Errorf("answer = %q, want %s", out.String(), c.code)
			}
		})
	}
}

func TestCrossCheck(t *testing.T) {
	root := t.TempDir()
	var calls []call
	w := fakeWorker(&calls, func(args []string) string {
		if slices.Contains(args, "--no-env-resolution") {
			return `{"services":{"a":{"env_file":[{"path":"/elsewhere/.env"}]}}}`
		}
		return fakeOutput(args)
	})
	p := compose.ConfigPlan{UID: 1000, Home: root, Dir: root, File: "compose.yaml", Name: "web",
		Version: "2.35.0", YAML: []byte("services: {}\n")}
	got := w.work(t.Context(), p)
	if got.Code != compose.ConfigRejected || got.Findings[0].Code != compose.FindInputsIncomplete {
		t.Errorf("answer = %+v", got)
	}
	p.Version = "2.34.0"
	if got = w.work(t.Context(), p); got.Code != compose.ConfigOK {
		t.Errorf("without cross check: %+v", got)
	}
}

func TestVariableTable(t *testing.T) {
	table := "NAME                REQUIRED            DEFAULT VALUE       ALTERNATE VALUE\n" +
		"IMG                 false               x                   \n" +
		"N                   true                                    \n"
	got, err := variables([]byte(table))
	want := []compose.ConfigVariable{{Name: "IMG", HasDefault: true}, {Name: "N", Required: true}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("variables = %+v, %v", got, err)
	}
	if _, err := variables([]byte("something else")); err == nil {
		t.Error("unknown output accepted")
	}
}

func TestCapped(t *testing.T) {
	c := &capped{max: 4}
	if n, err := c.Write([]byte("123456")); n != 6 || err != nil || c.buf.String() != "1234" || !c.overflow {
		t.Errorf("capped = %q, %d, %v", c.buf.String(), n, err)
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{"services:\n  a:\n    env_file: x\n", "a: &a [*a]\n", "x: &x {a: 1}\ny:\n  <<: *x\n",
		"a: !reset b\n---\n!override c: 1\n", "include: [{path: [a, b], env_file: c}]"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		docs, err := parse(data)
		if err != nil {
			return
		}
		for _, doc := range docs {
			includes(doc.field("include"))
			services := doc.field("services")
			for _, name := range services.keyList() {
				refs(name, services.field(name))
			}
		}
	})
}

func TestTimeout(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	w := worker{run: func(context.Context, []string, []string, string, []byte) ([]byte, []byte, error) {
		return nil, nil, errRun
	}}
	p := compose.ConfigPlan{Home: "/home/a", Dir: "/home/a/web", File: "compose.yaml", Name: "web"}
	got := w.bounded(ctx, p)
	if got.Code != compose.ConfigRejected || len(got.Findings) != 1 || got.Findings[0].Code != compose.FindConfigTimeout {
		t.Errorf("answer = %+v", got)
	}
	if got = w.bounded(t.Context(), p); got.Code != compose.ConfigFailed {
		t.Errorf("answer in time = %+v", got)
	}
}
