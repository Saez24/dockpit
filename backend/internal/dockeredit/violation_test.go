package dockeredit

import (
	"regexp"
	"testing"
)

// RC-8: state codes come from a fixed list; Docker text never passes.
func TestStateCode(t *testing.T) {
	tests := []struct {
		state, want string
	}{
		{"created", "state_created"},
		{"running", "state_running"},
		{"paused", "state_paused"},
		{"restarting", "state_restarting"},
		{"removing", "state_removing"},
		{"exited", "state_exited"},
		{"dead", "state_dead"},
		{"", CodeStateOther},
		{"other", CodeStateOther},
		{"frozen", CodeStateOther},
		{"Paused", CodeStateOther},
		{" paused", CodeStateOther},
		{"paused\n", CodeStateOther},
		{"<script>", CodeStateOther},
		{"dead\x00", CodeStateOther},
		{"läuft", CodeStateOther},
	}
	for _, tt := range tests {
		if got := StateCode(tt.state); got != tt.want {
			t.Errorf("StateCode(%q) = %q, want %q", tt.state, got, tt.want)
		}
	}
}

var reStateCode = regexp.MustCompile(`^state_(created|running|paused|restarting|removing|exited|dead|other)$`)

func FuzzStateCode(f *testing.F) {
	for _, s := range []string{"", "running", "paused", "weird", "<b>", "dead\x00", "state_x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, state string) {
		got := StateCode(state)
		if !reStateCode.MatchString(got) {
			t.Fatalf("StateCode(%q) = %q, outside the catalogue", state, got)
		}
		if got != CodeStateOther && got != "state_"+state {
			t.Fatalf("StateCode(%q) = %q", state, got)
		}
	})
}
