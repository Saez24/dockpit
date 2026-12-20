package stackspec

import "testing"

// EF-6b: env_file and relative binds parse structurally; external references
// stay complete, so a removal never loses them.
func TestEditorEnvFilesAndRelativeBinds(t *testing.T) {
	s := readStack(t, basic+`    env_file: [{path: ../secrets/x.env, format: raw}, {path: o.env, format: raw, required: false}]
    volumes: ["../../volumes/a:/a", "data:/d"]
volumes: {data: {external: true}}
`)
	web := s.Services["web"]
	if !s.Unresolved || len(web.EnvFiles) != 2 || web.EnvFiles[0].File != "../secrets/x.env" ||
		!web.EnvFiles[0].Required || web.EnvFiles[1].Required {
		t.Errorf("env files = %+v, unresolved %v", web.EnvFiles, s.Unresolved)
	}
	if len(web.RelativeBinds) != 1 || web.RelativeBinds[0].Target != "/a" || len(s.Volumes) != 1 {
		t.Errorf("binds = %+v, volumes = %+v", web.RelativeBinds, s.Volumes)
	}
	if readStack(t, basic).Unresolved {
		t.Error("plain stack is unresolved")
	}
}

func TestEditorEnvFileRefusals(t *testing.T) {
	for _, tt := range []struct{ raw, code string }{
		{"    env_file: x.env\n", "key_unsupported"},
		{"    env_file: [x.env]\n", "key_unsupported"},
		{"    env_file: [{path: x.env}]\n", "invalid_value"},
		{"    env_file: [{path: ~/x.env, format: raw}]\n", "invalid_value"},
		{"    volumes: [\"~/a:/a\"]\n", "bind_relative"},
		{"    volumes: [{type: bind, source: ~/a, target: /a}]\n", "bind_relative"},
	} {
		requireFinding(t, basic+tt.raw, tt.code)
	}
}
