package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

// stoppedJellyfin turns the fixture container into a stopped one; edit
// optionally changes the inspect document further.
func stoppedJellyfin(t *testing.T, e *fakeEngine, edit func(m map[string]any)) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(e.containers[jfID], &m); err != nil {
		t.Fatal(err)
	}
	st := m["State"].(map[string]any)
	st["Running"], st["Status"], st["Pid"] = false, "exited", 0
	if edit != nil {
		edit(m)
	}
	e.put(jfID, m)
}

func startCalls(e *fakeEngine) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.calls)
}

func TestCheckedStart(t *testing.T) {
	tests := []struct {
		name    string
		action  string
		setup   func(t *testing.T, s *Service, e *fakeEngine)
		result  string
		code    string
		finding string
		calls   string
		outcome string
	}{
		{"labelled bind under /srv", "start", func(t *testing.T, _ *Service, e *fakeEngine) { stoppedJellyfin(t, e, nil) },
			StartSuccess, "", "", "start " + jfID, StartSuccess},
		{"running start is not modified", "start", nil, StartNotModified, "", "", "", StartNotModified},
		{"bind source now a symlink", "start", func(t *testing.T, s *Service, e *fakeEngine) {
			stoppedJellyfin(t, e, nil)
			s.Host.(*fakeHost).walkFail = map[string]string{"/srv/media": CodeBindSymlink}
		}, "", ErrCodePolicy, CodeBindSymlink, "", "policy_violation"},
		{"policy narrowed: /home bind", "start", func(t *testing.T, _ *Service, e *fakeEngine) {
			stoppedJellyfin(t, e, func(m map[string]any) {
				m["HostConfig"].(map[string]any)["Binds"] = []string{"/home/anna/media:/media:ro"}
				for _, mt := range m["Mounts"].([]any) {
					if mm := mt.(map[string]any); mm["Type"] == "bind" {
						mm["Source"] = "/home/anna/media"
					}
				}
			})
		}, "", ErrCodePolicy, CodeBindNotUnderRoot, "", "policy_violation"},
		{"identity changed after start: stop t=0", "start", func(t *testing.T, s *Service, e *fakeEngine) {
			stoppedJellyfin(t, e, nil)
			s.Host.(*fakeHost).container = NewMountTable([]MountEntry{
				{ID: 1, ParentID: 0, Major: 0, Minor: 50, Root: "/", MountPoint: "/", FSType: "overlay"},
				{ID: 2, ParentID: 1, Major: 8, Minor: 99, Root: "/etc", MountPoint: "/media", FSType: "ext4"},
			})
		}, "", ErrCodePolicy, CodeBindIdentityMismatch, "start " + jfID + ",stop " + jfID + " t=0", "bind_identity_mismatch_stopped"},
		{"exited before the check", "start", func(t *testing.T, _ *Service, e *fakeEngine) {
			stoppedJellyfin(t, e, nil)
			e.exitAll = true
		}, StartUnverified, "", "", "start " + jfID, StartUnverified},
		{"restart: own published port is no port_in_use", "restart", nil,
			StartSuccess, "", "", "restart " + jfID, StartSuccess},
		{"restart: reserved port", "restart", func(t *testing.T, s *Service, _ *fakeEngine) {
			reserved, err := ParseReservedPorts("8096/tcp")
			if err != nil {
				t.Fatal(err)
			}
			s.Reserved = reserved
		}, "", ErrCodePolicy, CodePortInUse, "", "policy_violation"},
		{"edit job running", "start", func(t *testing.T, s *Service, e *fakeEngine) {
			stoppedJellyfin(t, e, nil)
			s.jobs.run.Lock()
			t.Cleanup(s.jobs.run.Unlock)
		}, "", ErrCodeBusy, "", "", "busy"},
		{"docker down", "start", func(t *testing.T, _ *Service, e *fakeEngine) { e.down = true },
			"", ErrCodeUnsupported, "", "", "unavailable"},
		{"unknown container", "start", func(t *testing.T, _ *Service, e *fakeEngine) { delete(e.containers, jfID) },
			"", ErrCodeNotFound, "", "", "not_found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e := newTestService(t)
			if tc.setup != nil {
				tc.setup(t, s, e)
			}
			result, ev, err := s.CheckedStart(t.Context(), "anna", jfID, tc.action)
			if tc.code != "" {
				var ee *Error
				if !errors.As(err, &ee) || ee.Code != tc.code {
					t.Fatalf("CheckedStart error = %v, want %s", err, tc.code)
				}
				if tc.finding != "" && !hasCode(ee.Violations, tc.finding) {
					t.Errorf("violations = %v, want %s", ee.Violations, tc.finding)
				}
			} else if err != nil || result != tc.result {
				t.Fatalf("CheckedStart = %q, %v; want %q", result, err, tc.result)
			}
			if got := strings.Join(startCalls(e), ","); got != tc.calls {
				t.Errorf("docker calls = %q, want %q", got, tc.calls)
			}
			if ev == nil || ev.Outcome != tc.outcome || ev.Operation != "checked_start" || ev.Action != tc.action || ev.ContainerID != jfID {
				t.Errorf("audit = %+v, want outcome %s", ev, tc.outcome)
			}
			if ev != nil && slices.Contains(ev.Codes, CodeLabelReserved) {
				t.Errorf("own job label produced label_reserved: %v", ev.Codes)
			}
			if tc.result == StartUnverified && (ev.Severity != "warn" || ev.Note != NoteExitedBeforeCheck) {
				t.Errorf("unverified audit = %+v", ev)
			}
			if tc.result == StartSuccess && !slices.Contains(ev.Paths, "/srv/media") {
				t.Errorf("checked bind sources not audited: %v", ev.Paths)
			}
			// The edit job lock is free again (except where the test holds it).
			if tc.code != ErrCodeBusy {
				if !s.jobs.run.TryLock() {
					t.Fatal("edit job lock still held")
				}
				s.jobs.run.Unlock()
			}
		})
	}
}

// TestCheckedStartCheckIncomplete: when the mount check cannot complete
// within 10 s the container is stopped (fail closed).
func TestCheckedStartCheckIncomplete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e := newTestService(t)
		stoppedJellyfin(t, e, nil)
		s.Host = &failingMounts{fakeHost: s.Host.(*fakeHost)}
		_, ev, err := s.CheckedStart(t.Context(), "anna", jfID, "start")
		var ee *Error
		if !errors.As(err, &ee) || ee.Code != ErrCodeStartUnavailable || ev.Outcome != "unavailable" {
			t.Fatalf("CheckedStart = %v, %+v", err, ev)
		}
		if got := strings.Join(startCalls(e), ","); got != "start "+jfID+",stop "+jfID+" t=0" {
			t.Errorf("docker calls = %q", got)
		}
	})
}

type failingMounts struct{ *fakeHost }

func (*failingMounts) ContainerMounts(_ context.Context, _ int) (*MountTable, error) {
	return nil, errors.New("mountinfo unreadable")
}

func TestStartViolations(t *testing.T) {
	in := []Violation{
		{Code: CodeLabelReserved, Path: "labels.io.dockpit.edit.job"}, {Code: CodeNameReserved, Path: "name"},
		{Code: "state_restarting", Path: "State.Status"}, {Code: CodeBindSymlink, Path: "mounts[/media]"},
		{Code: CodeCapForbidden, Path: "capAdd"},
	}
	got := startViolations(in)
	if len(got) != 2 || got[0].Code != CodeBindSymlink || got[1].Code != CodeCapForbidden || len(in) != 5 {
		t.Errorf("startViolations = %v", got)
	}
}
