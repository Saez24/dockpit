package dockeredit

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// The policy key is optional and off without it (stack folders spec §4.3).
func TestPolicyAllowUISecretRoots(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{{`{}`, false}, {`{"allowUiSecretRoots":false}`, false}, {`{"allowUiSecretRoots":true}`, true}} {
		var p Policy
		if err := DecodeStrict(strings.NewReader(c.in), maxPolicySize, &p); err != nil || p.AllowUISecretRoots != c.want {
			t.Errorf("decode %s = %v, %v; want %v", c.in, p.AllowUISecretRoots, err, c.want)
		}
	}
}

// The import binds the reader to its actor and records UI reads and each
// discarded release once (spec §11).
func TestLoggedHostEnvReaderUI(t *testing.T) {
	var log hostEnvAudit
	read := loggedHostEnvReader(func(_ context.Context, actor, _, rel string) (HostEnvFile, error) {
		if actor != "alice" {
			t.Errorf("actor = %q", actor)
		}
		if rel == "off" {
			return HostEnvFile{Inactive: &InactiveRelease{ID: "b", Reason: "switch_off"}}, ErrHostEnvOutside
		}
		return HostEnvFile{Name: rel, Secret: true, FolderID: "a"}, nil
	}, "alice", &log)
	for _, rel := range []string{"one", "two", "off", "off"} {
		_, _ = read(t.Context(), "/srv/p", rel)
	}
	if log.ui != 2 || !slices.Equal(log.folderIDs, []string{"a"}) || len(log.inactive) != 1 || log.rejected != 2 {
		t.Errorf("audit = %+v", log)
	}
}
