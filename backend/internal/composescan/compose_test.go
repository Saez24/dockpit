package composescan

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/compose"
)

// The tests of this file run a real Compose plugin, named by
// DOCKPIT_TEST_COMPOSE; DOCKPIT_TEST_COMPOSE_VERSION is its version. They
// need no Docker daemon and are skipped without it.

func realWorker(t *testing.T) (worker, string) {
	t.Helper()
	binary := os.Getenv("DOCKPIT_TEST_COMPOSE")
	if binary == "" {
		t.Skip("DOCKPIT_TEST_COMPOSE is not set")
	}
	version := os.Getenv("DOCKPIT_TEST_COMPOSE_VERSION")
	if version == "" {
		version = "5.8.0"
	}
	return worker{uid: 1000, euid: 1000, sandbox: func() error { return nil }, run: execBinary(binary)}, version
}

// tree writes files below root; "@" in a content stands for root.
func tree(t testing.TB, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(strings.ReplaceAll(content, "@", root)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func inputNames(root string, inputs []compose.InputFile) []string {
	var out []string
	for _, in := range inputs {
		name := strings.TrimPrefix(in.Path, root+"/")
		if in.Missing {
			name += " (missing)"
		}
		out = append(out, name)
	}
	return out
}

func TestRealCompose(t *testing.T) {
	w, version := realWorker(t)
	root := t.TempDir()
	yaml := `name: other
include:
  - path: ${SUB}/compose.yaml
    env_file: inc.env
services:
  web:
    image: nginx
    env_file:
      - web.env
      - path: opt.env
        required: false
    label_file: labels.txt
    secrets: [s]
  ext:
    extends:
      file: ${BASE:-base}/base.yaml
      service: base
  off:
    image: nginx
    profiles: [debug]
    env_file: off.env
secrets:
  s:
    file: ./secret.txt
`
	// label_file exists from Compose 2.32.0 on.
	labels := !compose.VersionBelow(version, "2.32.0")
	if !labels {
		yaml = strings.Replace(yaml, "    label_file: labels.txt\n", "", 1)
	}
	tree(t, root, map[string]string{
		"compose.yaml":            yaml,
		"inc.env":                 "DEEP=deeper\n",
		"web.env":                 "A=1\n",
		"off.env":                 "A=1\n",
		"labels.txt":              "l=1\n",
		"secret.txt":              "x\n",
		"base/base.yaml":          "services:\n  base:\n    image: nginx\n    env_file: ${SUFFIX}.env\n",
		"base/caller.env":         "B=1\n",
		"sub/compose.yaml":        "include:\n  - path: ${DEEP}/compose.yaml\n    env_file: two.env\nservices:\n  one:\n    image: nginx\n",
		"sub/two.env":             "V='a$$b'\n",
		"sub/deeper/compose.yaml": "services:\n  two:\n    image: nginx\n    env_file: ${V}.env\n",
		"sub/deeper/a$$b.env":     "C=1\n",
		".env":                    "SUB=sub\n",
	})
	p := compose.ConfigPlan{UID: 1000, Home: root, Dir: root, File: "compose.yaml", Name: "web", Version: version,
		YAML: []byte(strings.ReplaceAll(yaml, "@", root)), Vars: map[string]string{"SUB": "sub", "SUFFIX": "caller"}}
	got := w.work(t.Context(), p)
	if got.Code != compose.ConfigOK {
		t.Fatalf("code %s, findings %+v, output %s", got.Code, got.Findings, got.Output)
	}
	names := inputNames(root, got.Inputs)
	slices.Sort(names)
	if !labels {
		names = append(names, "labels.txt")
		slices.Sort(names)
	}
	want := []string{"base/base.yaml", "base/caller.env", "inc.env", "labels.txt", "off.env", "opt.env (missing)",
		"secret.txt", "sub/compose.yaml", "sub/deeper/a$$b.env", "sub/deeper/compose.yaml", "sub/two.env", "web.env"}
	if !slices.Equal(names, want) {
		t.Errorf("inputs = %q, want %q", names, want)
	}
	if got.DeclaredName != "other" || !slices.Equal(got.Profiles, []string{"debug"}) {
		t.Errorf("name %q, profiles %q", got.DeclaredName, got.Profiles)
	}
	if len(got.Files) != 1 || got.Files[0].State != compose.FileReadOK || got.Files[0].Path != path.Join(root, "secret.txt") {
		t.Errorf("files = %+v", got.Files)
	}
	for _, key := range []string{`"env_file"`, `"extends"`, `"label_file"`} {
		t.Logf("model contains %s: %t", key, strings.Contains(string(got.Model), key))
	}
}

func TestRealComposeResults(t *testing.T) {
	w, version := realWorker(t)
	for _, c := range []struct {
		name, yaml, code, finding string
		files                     map[string]string
		profiles                  []string
	}{
		{name: "unknown profile", yaml: "services:\n  a:\n    image: x\n", profiles: []string{"nope"},
			code: compose.ConfigRejected, finding: compose.FindProfileUnknown},
		{name: "required variable", yaml: "services:\n  a:\n    image: ${NEEDED:?}\n", code: compose.ConfigFailed},
		{name: "remote include", yaml: "include:\n  - https://example.invalid/r.git\nservices:\n  a:\n    image: x\n",
			code: compose.ConfigFailed},
		{name: "include without project directory", yaml: "include:\n  - path: s/c.yaml\n    project_directory: gone\n",
			files: map[string]string{"s/c.yaml": "services:\n  a:\n    image: x\n"},
			code:  compose.ConfigRejected, finding: compose.FindIncludeProjectDir},
		{name: "reset removes the reference", yaml: "services:\n  a:\n    image: x\n    env_file: !reset []\n",
			code: compose.ConfigOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			tree(t, root, map[string]string{"compose.yaml": c.yaml})
			tree(t, root, c.files)
			got := w.work(t.Context(), compose.ConfigPlan{UID: 1000, Home: root, Dir: root, File: "compose.yaml",
				Name: "web", Version: version, YAML: []byte(c.yaml), Profiles: c.profiles})
			if got.Code != c.code || c.finding != "" && (len(got.Findings) != 1 || got.Findings[0].Code != c.finding) {
				t.Errorf("code %s, findings %+v, output %s", got.Code, got.Findings, got.Output)
			}
			if c.code == compose.ConfigOK && len(got.Inputs) != 0 {
				t.Errorf("inputs = %+v", got.Inputs)
			}
		})
	}
}
