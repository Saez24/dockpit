package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/audit"
)

func TestAddAdminAudit(t *testing.T) {
	boom := errors.New("secret-detail")
	tests := []struct {
		name, user       string
		addErr, passErr  error
		code             int
		want             []string
		passwordPrompted bool
	}{
		{"success", "anna", nil, nil, 0, []string{"created target=anna sudo=true", "ok target=anna sudo=true"}, true},
		{"create fails", "anna", boom, nil, 1, []string{"failed stage=create target=anna sudo=true"}, false},
		{"password fails", "anna", nil, boom, 1, []string{"created target=anna", "failed stage=password target=anna"}, true},
		{"login-style name is not an account name", "Anna.B@example", boom, nil, 1, []string{"target=<invalid>"}, false},
		{"invalid name is not recorded", "Hunter2 Secret!", boom, nil, 1, []string{"target=<invalid>"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			prompted := false
			code := addAdmin(audit.New(&buf), "root", tt.user, true,
				func(string, bool) error { return tt.addErr },
				func(string) error { prompted = true; return tt.passErr })
			if code != tt.code || prompted != tt.passwordPrompted {
				t.Errorf("addAdmin = %d, prompted %t; want %d, %t", code, prompted, tt.code, tt.passwordPrompted)
			}
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != len(tt.want) {
				t.Fatalf("audit = %q, want %d records", buf.String(), len(tt.want))
			}
			for i, want := range tt.want {
				// JSON escapes "<" and ">".
				line := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(lines[i])
				if !strings.Contains(line, `"audit":"helper_add_admin"`) || !strings.Contains(line, want) {
					t.Errorf("record %d = %s, want %q", i, line, want)
				}
			}
			if s := buf.String(); strings.Contains(s, "secret-detail") || strings.Contains(s, "Hunter2") {
				t.Errorf("audit leaks input or error detail: %s", s)
			}
		})
	}
}

func TestCLIActor(t *testing.T) {
	for in, want := range map[string]string{"anna": "anna", "": "root", "a b\n": "root"} {
		if got := cliActor(in); got != want {
			t.Errorf("cliActor(%q) = %q, want %q", in, got, want)
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("socket gone") }

func TestAuditFallsBackWhenJournalWriteFails(t *testing.T) {
	var out bytes.Buffer
	audit.New(fallbackWriter{primary: brokenWriter{}, fallback: &out}).Event(nil, "root", "helper_add_admin", "ok")
	if !strings.Contains(out.String(), `"audit":"helper_add_admin"`) {
		t.Errorf("fallback = %q, want the audit record", out.String())
	}
	var journal bytes.Buffer
	out.Reset()
	audit.New(fallbackWriter{primary: &journal, fallback: &out}).Event(nil, "root", "helper_add_admin", "ok")
	if journal.Len() == 0 || out.Len() != 0 {
		t.Errorf("journal = %q, fallback = %q; want the record only in the journal", journal.String(), out.String())
	}
}
