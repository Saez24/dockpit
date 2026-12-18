package stackspec

import (
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func TestPrepareImportedCompose(t *testing.T) {
	const input = `services:
  app:
    image: alpine:3.20
    profiles: [migration]
    env_file: [../secrets/app.env]
    environment:
      MODE: explicit
    volumes:
      - ../data:/data:ro
      - type: bind
        source: ./config
        target: /app/config
        bind:
          create_host_path: false
`
	live := map[string]*dockeredit.Inspect{"app": {
		Config: dockeredit.ContainerConfig{Env: []string{"TOKEN=literal: $#x=1", "MODE=live"}},
		Mounts: []dockeredit.MountPoint{
			{Type: "bind", Source: "/home/project/data", Destination: "/data"},
			{Type: "bind", Source: "/home/project/app/config", Destination: "/app/config", RW: true},
		},
	}}
	out, _, findings := PrepareImported(t.Context(), []byte(input), "demo", live, nil)
	if out == nil || len(findings) != 0 {
		t.Fatalf("PrepareImported findings: %+v", findings)
	}
	svc := readStack(t, string(out)).Services["app"]
	wantEnv := []dockeredit.EnvVar{{Name: "MODE", Value: "explicit"}, {Name: "TOKEN", Value: "literal: $#x=1"}}
	if !slices.Equal(svc.Spec.Env, wantEnv) {
		t.Fatal("prepared environment differs from the effective container environment with explicit YAML overrides")
	}
	wantMounts := []dockeredit.Mount{
		{Type: "bind", Source: "/home/project/data", Target: "/data", ReadOnly: true},
		{Type: "bind", Source: "/home/project/app/config", Target: "/app/config"},
	}
	if !slices.Equal(svc.Spec.Mounts, wantMounts) || !slices.Equal(svc.Profiles, []string{"migration"}) {
		t.Fatalf("prepared mounts or profiles changed: %+v, %v", svc.Spec.Mounts, svc.Profiles)
	}
}

func TestPrepareImportedRequiresMatchingRuntime(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		live map[string]*dockeredit.Inspect
		code string
	}{
		{"missing service", "    env_file: app.env\n", map[string]*dockeredit.Inspect{}, "required_missing"},
		{"missing service without project directory", "    env_file: ../app.env\n", map[string]*dockeredit.Inspect{}, "required_missing"},
		{"missing bind target", "    volumes: [./data:/data]\n", map[string]*dockeredit.Inspect{"app": {}}, "bind_relative"},
		{"different mount mode", "    volumes: [./data:/data:ro]\n", map[string]*dockeredit.Inspect{"app": {
			Mounts: []dockeredit.MountPoint{{Type: "bind", Source: "/home/project/data", Destination: "/data", RW: true}},
		}}, "bind_relative"},
		{"blocked host path", "    volumes: [./data:/data]\n", map[string]*dockeredit.Inspect{"app": {
			Mounts: []dockeredit.MountPoint{{Type: "bind", Source: "/var/run/docker.sock", Destination: "/data", RW: true}},
		}}, "bind_denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, _, findings := PrepareImported(t.Context(), []byte(strings.Replace(basic, "web:", "app:", 1)+tt.yaml), "demo", tt.live, nil)
			if out != nil || !slices.ContainsFunc(findings, func(f Finding) bool { return f.Code == tt.code }) {
				t.Fatalf("expected %s, findings: %+v", tt.code, findings)
			}
		})
	}
}

func TestLiveEnvironmentFindingsHideValues(t *testing.T) {
	live := map[string]*dockeredit.Inspect{"app": {Config: dockeredit.ContainerConfig{Env: []string{"bad key=secret-sentinel"}}}}
	_, _, findings := PrepareImported(t.Context(), []byte(strings.Replace(basic, "web:", "app:", 1)+"    env_file: [a.env]\n"), "demo", live, nil)
	if len(findings) != 1 || findings[0].Code != "invalid_value" || strings.Contains(findings[0].Path, "secret-sentinel") {
		t.Fatal("invalid environment was not safely rejected")
	}
}
