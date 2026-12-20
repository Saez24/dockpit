package secretfolder

import (
	"context"
	"slices"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/stackspec"
)

// SF-T-34 and SF-T-11 with the real parser, reader and release check:
// absolute env_file paths of an import.
func TestImportAbsoluteEnvFile(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	e.release("bob", rel)
	live := map[string]*dockeredit.Inspect{"db": {Config: dockeredit.ContainerConfig{
		Labels: map[string]string{"com.docker.compose.project.working_dir": "/home/alice/proj"},
	}}}

	const root = "/home/alice/compose/secrets"
	tests := []struct {
		name, actor, path, code string
	}{
		{"own release", "alice", root + "/app.env", ""},
		{"relative into the release", "alice", "../compose/secrets/app.env", ""},
		{"double slash", "alice", "/home/alice/compose//secrets/app.env", "invalid_value"},
		{"leading double slash", "alice", "/" + root + "/app.env", "invalid_value"},
		{"dot dot", "alice", root + "/../secrets/app.env", "invalid_value"},
		{"dot segment", "alice", root + "/./app.env", "invalid_value"},
		{"trailing slash", "alice", root + "/app.env/", "invalid_value"},
		{"prefix neighbour", "alice", root + "x/app.env", "env_file_outside_project"},
		{"release root itself", "alice", root, "env_file_outside_project"},
		{"foreign release", "alice", "/home/bob/compose/secrets/app.env", "env_file_outside_project"},
		{"release of another actor", "bob", root + "/app.env", "env_file_outside_project"},
		{"no actor", "", root + "/app.env", "env_file_outside_project"},
		{"project directory itself", "alice", "/home/alice/proj", "invalid_value"},
		{"denied", "alice", "/etc/shadow", "invalid_value"},
		{"missing", "alice", root + "/none.env", "required_missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			read, _ := dockeredit.NewHostEnvReaders(nil, nil, nil, nil, nil, e.s.Release)
			bound := func(ctx context.Context, dir, name string) (dockeredit.HostEnvFile, error) {
				return read(ctx, tt.actor, dir, name)
			}
			yaml := "services:\n  app:\n    image: alpine\n    env_file: [{path: \"" + tt.path + "\", format: raw}]\n"
			out, files, got := stackspec.PrepareImported(t.Context(), []byte(yaml), "demo", live, bound)
			if tt.code != "" {
				if out != nil || files != nil || len(got) != 1 || got[0].Code != tt.code {
					t.Fatalf("PrepareImported() = %q, %v, %+v; want %s", out, files, got, tt.code)
				}
				return
			}
			want := []dockeredit.StackEnvFile{{Service: "app", Name: "app.env", Source: dockeredit.StackEnvUI}}
			if out == nil || len(got) != 0 || !slices.Equal(files, want) {
				t.Fatalf("PrepareImported() files = %+v, findings %+v; want %+v", files, got, want)
			}
		})
	}
}
