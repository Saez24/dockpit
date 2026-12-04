package stackspec

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func TestPrepareComposeContext(t *testing.T) {
	raw := []byte(`
x-service: &base
  image: alpine
  env_file:
    - {path: ../secrets/base.env, format: raw}
    - {path: ../secrets/web.env, format: raw}
    - {path: ../secrets/optional.env, format: raw, required: false}
  profiles: [migration]
  environment:
    OVERRIDE: explicit
    LITERAL: "$$HOME"
services:
  web:
    <<: *base
    volumes:
      - type: bind
        source: ../../volumes/web/data
        target: /data
        read_only: true
        bind:
          create_host_path: false
      - ../data:/secondary:ro
      - named:/named
volumes: {named: {}}
`)
	files := map[string]string{
		"../secrets/base.env": "\ufeff# defaults\r\nOVERRIDE=first\r\nMULTI=first\r\n",
		"../secrets/web.env":  "OVERRIDE=second\nMULTI=second\n   SECRET=\"a=b $HOME\" # literal  \n",
	}

	prepared, findings := Prepare(raw, "demo", "/srv/deploy/web", files)
	if prepared == nil || len(findings) != 0 {
		t.Fatalf("Prepare findings: %+v", findings)
	}
	// The unused extension still holds the original fragment, but the effective
	// service has a self-contained definition after preparation.
	web := readStack(t, string(prepared)).Services["web"]
	if got, want := web.Profiles, []string{"migration"}; !reflect.DeepEqual(got, want) {
		t.Errorf("profiles = %v, want %v", got, want)
	}
	env := map[string]string{}
	for _, item := range web.Spec.Env {
		env[item.Name] = item.Value
	}
	wantEnv := map[string]string{"OVERRIDE": "explicit", "LITERAL": "$HOME", "MULTI": "second", "SECRET": "\"a=b $HOME\" # literal  "}
	if !reflect.DeepEqual(env, wantEnv) {
		t.Fatal("prepared environment differs from the Compose values")
	}
	wantMounts := []dockeredit.Mount{
		{Type: "bind", Source: "/srv/volumes/web/data", Target: "/data", ReadOnly: true},
		{Type: "bind", Source: "/srv/deploy/data", Target: "/secondary", ReadOnly: true},
		{Type: "volume", Source: "demo_named", Target: "/named"},
	}
	if !reflect.DeepEqual(web.Spec.Mounts, wantMounts) {
		t.Errorf("mounts = %+v, want %+v", web.Spec.Mounts, wantMounts)
	}
	again, findings := Prepare(prepared, "demo", "", nil)
	if !bytes.Equal(again, prepared) || len(findings) != 0 {
		t.Fatalf("prepared file does not round-trip without context: %+v", findings)
	}
}

func TestPrepareRejectsUnsafeOrMissingContext(t *testing.T) {
	const env = "    env_file: [{path: ../secrets/app.env, format: raw}]\n"
	tests := []struct {
		name, body, directory, contents, code string
	}{
		{"missing env file", env, "/srv/project", "", "required_missing"},
		{"exact path match", strings.ReplaceAll(env, "../secrets", "/srv/secrets"), "/srv/project", "FOO=bar", "required_missing"},
		{"unset value cannot read environment", env, "/srv/project", "FOO", "env_passthrough_unsupported"},
		{"invalid key hides source text", env, "/srv/project", "bad key=secret-sentinel", "invalid_value"},
		{"unsupported default env format", "    env_file: [../secrets/app.env]\n", "/srv/project", "FOO=bar", "type_invalid"},
		{"no project directory", "    volumes: [./data:/data]\n", "", "", "bind_relative"},
		{"nonabsolute context", "    volumes: [./data:/data]\n", "srv/project", "", "invalid_value"},
		{"relative bind still checked", "    volumes: [../../var/run/docker.sock:/data]\n", "/srv/project", "", "bind_denied"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var files map[string]string
			if test.contents != "" {
				files = map[string]string{"../secrets/app.env": test.contents}
			}
			out, findings := Prepare([]byte(basic+test.body), "demo", test.directory, files)
			if out != nil {
				t.Fatal("accepted invalid Compose context")
			}
			for _, finding := range findings {
				if strings.Contains(finding.Path, "secret-sentinel") {
					t.Fatal("diagnostic disclosed raw env value")
				}
				if finding.Code == test.code {
					return
				}
			}
			t.Fatalf("want finding %q, got %+v", test.code, findings)
		})
	}
}

func TestComposeTmpfsOptions(t *testing.T) {
	web := readStack(t, basic+"    tmpfs: ['/cache:ro,size=64m', '/tmp:rw,noexec,nosuid,size=64m', /plain]\n").Services["web"]
	want := []dockeredit.Mount{
		{Type: "tmpfs", Target: "/cache", ReadOnly: true, TmpfsSizeBytes: 64 << 20},
		{Type: "tmpfs", Target: "/tmp", TmpfsSizeBytes: 64 << 20, TmpfsNoExec: true, TmpfsNoSuid: true},
		{Type: "tmpfs", Target: "/plain"},
	}
	if !reflect.DeepEqual(web.Spec.Mounts, want) {
		t.Errorf("mounts = %+v, want %+v", web.Spec.Mounts, want)
	}
	for value, code := range map[string]string{
		"/tmp:ro,rw": "duplicate", "/tmp:rw,mode=none": "invalid_value", "/tmp:rw,exec": "key_unsupported",
	} {
		requireFinding(t, basic+"    tmpfs: \""+value+"\"\n", code)
	}
}
