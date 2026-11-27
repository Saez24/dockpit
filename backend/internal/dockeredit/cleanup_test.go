package dockeredit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// backupFixture adds a stopped backup container and its replacement.
func backupFixture(e *fakeEngine, id, newID, name string, running bool, policy string) {
	status := "exited"
	if running {
		status = "running"
	}
	e.put(id, map[string]any{"Id": id, "Name": "/" + name + "-dockpit-bak-0123abcd",
		"State": map[string]any{"Status": status, "Running": running}, "Config": map[string]any{},
		"HostConfig": map[string]any{"RestartPolicy": map[string]any{"Name": policy}}})
	if newID != "" {
		e.put(newID, map[string]any{"Id": newID, "Name": "/" + name, "State": map[string]any{"Status": "running", "Running": true},
			"Config": map[string]any{}, "HostConfig": map[string]any{}})
	}
}

func entry(id, newID, name string, keepUntil time.Time) BackupEntry {
	return BackupEntry{BackupID: id, BackupName: name + "-dockpit-bak-0123abcd", OriginalName: name,
		JobID: "AAAAAAAAAAAAAAAAAAAAAA", NewID: newID, CommittedAt: keepUntil.Add(-7 * 24 * time.Hour),
		KeepUntil: keepUntil, User: "anna"}
}

func TestCleanup(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	id := func(c string) string { return strings.Repeat(c, 64) }
	tests := []struct {
		name    string
		setup   func(e *fakeEngine) BackupEntry
		outcome string // "" = no audit
		dropped bool
		removed bool
	}{
		{"expired and stopped", func(e *fakeEngine) BackupEntry {
			backupFixture(e, id("1"), id("2"), "web", false, "no")
			return entry(id("1"), id("2"), "web", now.Add(-time.Minute))
		}, CleanRemoved, true, true},
		{"not yet due (fake clock)", func(e *fakeEngine) BackupEntry {
			backupFixture(e, id("1"), id("2"), "web", false, "no")
			return entry(id("1"), id("2"), "web", now.Add(time.Minute))
		}, "", false, false},
		{"running backup", func(e *fakeEngine) BackupEntry {
			backupFixture(e, id("1"), id("2"), "web", true, "no")
			return entry(id("1"), id("2"), "web", now.Add(-time.Minute))
		}, CleanKeptRunning, false, false},
		{"replacement gone", func(e *fakeEngine) BackupEntry {
			backupFixture(e, id("1"), "", "web", false, "no")
			return entry(id("1"), id("2"), "web", now.Add(-time.Minute))
		}, CleanKeptOrphan, false, false},
		{"renamed meanwhile", func(e *fakeEngine) BackupEntry {
			backupFixture(e, id("1"), id("2"), "web", false, "no")
			_ = e.ContainerRename(context.Background(), id("1"), "renamed")
			return entry(id("1"), id("2"), "web", now.Add(-time.Minute))
		}, CleanKeptMismatch, false, false},
		{"restart policy changed", func(e *fakeEngine) BackupEntry {
			backupFixture(e, id("1"), id("2"), "web", false, "always")
			return entry(id("1"), id("2"), "web", now.Add(-time.Minute))
		}, CleanKeptMismatch, false, false},
		{"already gone", func(e *fakeEngine) BackupEntry {
			return entry(id("1"), id("2"), "web", now.Add(-time.Minute))
		}, CleanAlreadyGone, true, false},
		{"delete fails", func(e *fakeEngine) BackupEntry {
			backupFixture(e, id("1"), id("2"), "web", false, "no")
			e.setFail("remove", 1)
			return entry(id("1"), id("2"), "web", now.Add(-time.Minute))
		}, CleanFailed, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e, a := newJobService(t, "")
			s.Now = func() time.Time { return now }
			b := tc.setup(e)
			// An unlisted backup-like container is never touched.
			backupFixture(e, id("9"), "", "cli", false, "no")
			if err := s.store().putBackups([]BackupEntry{b}); err != nil {
				t.Fatal(err)
			}
			s.cleanup(t.Context())

			ev := a.find("backup_cleanup")
			switch {
			case tc.outcome == "" && len(ev) != 0:
				t.Errorf("audit = %+v", ev)
			case tc.outcome != "" && (len(ev) != 1 || ev[0].Outcome != tc.outcome || ev[0].User != "system" || ev[0].TriggerUser != "anna"):
				t.Errorf("audit = %+v, want %s", ev, tc.outcome)
			}
			list, err := s.store().backups()
			if err != nil {
				t.Fatal(err)
			}
			if (len(list) == 0) != tc.dropped {
				t.Errorf("list = %+v, dropped want %v", list, tc.dropped)
			}
			if gone := e.view(id("1")) == nil; tc.removed && !gone {
				t.Error("backup not removed")
			}
			if e.view(id("9")) == nil {
				t.Error("unlisted container removed")
			}
			for _, c := range e.callLog() {
				if strings.HasPrefix(c, "remove") && !strings.HasSuffix(c, "force=false") {
					t.Errorf("cleanup used force: %s", c)
				}
			}
		})
	}
}

func TestCleanupSkipsOpenJournal(t *testing.T) {
	s, e, a := newJobService(t, "")
	now := time.Now()
	old, newID := jfID, strings.Repeat("2", 64)
	backupFixture(e, strings.Repeat("1", 64), newID, "web", false, "no")
	b := entry(strings.Repeat("1", 64), newID, "web", now.Add(-time.Hour))
	if err := s.store().putBackups([]BackupEntry{b}); err != nil {
		t.Fatal(err)
	}
	rec := validRecord()
	rec.OldID, rec.NewID = old, newID
	if err := s.store().putJournal(rec); err != nil {
		t.Fatal(err)
	}
	s.cleanup(t.Context())
	if len(a.find("backup_cleanup")) != 0 || e.view(strings.Repeat("1", 64)) == nil {
		t.Error("cleanup touched an ID named by an open journal")
	}
}

func TestCleanupReportsRarely(t *testing.T) {
	s, e, a := newJobService(t, "")
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	id1, id2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
	backupFixture(e, id1, id2, "web", false, "no")
	if err := s.store().putBackups([]BackupEntry{entry(id1, id2, "web", now.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	e.setFail("remove", 100)
	for range 8 { // all within one day
		s.cleanup(t.Context())
	}
	if n := len(a.find("backup_cleanup")); n != failuresUntilRare {
		t.Errorf("failure reports = %d, want %d", n, failuresUntilRare)
	}
	now = now.Add(reportEvery)
	s.cleanup(t.Context())
	if n := len(a.find("backup_cleanup")); n != failuresUntilRare+1 {
		t.Errorf("daily report missing: %d", n)
	}
	// A crash between listing and DELETE is finished by the next run.
	e.setFail("remove", 0)
	s.cleanup(t.Context())
	if e.view(id1) != nil {
		t.Error("backup not removed once Docker works again")
	}
}

// hookEngine lets a test intercept ContainerInspect and ContainerRemove;
// a nil hook passes the call to the fake engine.
type hookEngine struct {
	*fakeEngine
	inspect func(ctx context.Context, id string) error
	remove  func(ctx context.Context, id string) error
}

func (e *hookEngine) ContainerInspect(ctx context.Context, id string, size bool) ([]byte, error) {
	if e.inspect != nil {
		if err := e.inspect(ctx, id); err != nil {
			return nil, err
		}
	}
	return e.fakeEngine.ContainerInspect(ctx, id, size)
}

func (e *hookEngine) ContainerRemove(ctx context.Context, id string, force bool) error {
	if e.remove != nil {
		if err := e.remove(ctx, id); err != nil {
			return err
		}
	}
	return e.fakeEngine.ContainerRemove(ctx, id, force)
}

// TestCleanOneRunEnd covers N-1 and M2-2: an end of the run (budget,
// shutdown) during the read-only checks is neither counted nor audited and
// no removal starts; a removal already started runs detached from the run
// and its result is always audited; real errors still count.
func TestCleanOneRunEnd(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	id1, id2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
	errBoom := fmt.Errorf("%w: boom", ErrEngine)
	tests := []struct {
		name        string
		inspect     func(cancel context.CancelFunc, id string) error
		remove      func(cancel context.CancelFunc) error
		outcome     string // "" = no audit
		failures    int
		drop        bool
		interrupted bool
		removeCalls int
	}{
		{name: "run ends during inspect", inspect: func(cancel context.CancelFunc, _ string) error {
			cancel()
			return fmt.Errorf("%w: %w", ErrEngine, context.Canceled)
		}, failures: 2, interrupted: true},
		{name: "run ends before remove", inspect: func(cancel context.CancelFunc, id string) error {
			if id == id2 {
				cancel() // the check itself succeeds
			}
			return nil
		}, failures: 2, interrupted: true},
		{name: "per-call timeout on inspect", inspect: func(context.CancelFunc, string) error {
			return fmt.Errorf("%w: %w", ErrEngine, context.DeadlineExceeded)
		}, outcome: CleanFailed, failures: 3},
		{name: "remove succeeds while run ends", remove: func(cancel context.CancelFunc) error {
			cancel()
			return nil
		}, outcome: CleanRemoved, failures: 2, drop: true, removeCalls: 1},
		{name: "remove fails while run ends", remove: func(cancel context.CancelFunc) error {
			cancel()
			return errBoom
		}, outcome: CleanFailed, failures: 3, removeCalls: 1},
		{name: "remove fails", remove: func(context.CancelFunc) error { return errBoom },
			outcome: CleanFailed, failures: 3, removeCalls: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e, a := newJobService(t, "")
			s.Now = func() time.Time { return now }
			backupFixture(e, id1, id2, "web", false, "no")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h := &hookEngine{fakeEngine: e}
			if tc.inspect != nil {
				h.inspect = func(_ context.Context, id string) error { return tc.inspect(cancel, id) }
			}
			removeCalls := 0
			h.remove = func(rc context.Context, _ string) error {
				removeCalls++
				if tc.remove == nil {
					return nil
				}
				err := tc.remove(cancel)
				if rc.Err() != nil {
					t.Errorf("remove context ended with the run: %v", rc.Err())
				}
				if _, ok := rc.Deadline(); !ok {
					t.Error("remove context has no deadline")
				}
				return err
			}
			s.Engine = h
			b := entry(id1, id2, "web", now.Add(-time.Minute))
			b.Failures = 2

			drop, changed, interrupted := s.cleanOne(ctx, &b, map[string]bool{}, now)

			if drop != tc.drop || interrupted != tc.interrupted || b.Failures != tc.failures || removeCalls != tc.removeCalls {
				t.Errorf("drop %v, interrupted %v, failures %d, remove calls %d; want %v, %v, %d, %d",
					drop, interrupted, b.Failures, removeCalls, tc.drop, tc.interrupted, tc.failures, tc.removeCalls)
			}
			ev := a.find("backup_cleanup")
			switch {
			case tc.outcome == "" && (len(ev) != 0 || changed || !b.LastReport.IsZero()):
				t.Errorf("audit = %+v, changed %v, lastReport %v; want none, false, zero", ev, changed, b.LastReport)
			case tc.outcome != "" && (len(ev) != 1 || ev[0].Outcome != tc.outcome || !changed):
				t.Errorf("audit = %+v, changed %v; want one %s, true", ev, changed, tc.outcome)
			}
		})
	}
}

// TestCleanupBudgetWarning covers M2-1: a run ended early warns once, with
// the number of interrupted and untouched entries; a full run does not.
func TestCleanupBudgetWarning(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	ids := []string{strings.Repeat("1", 64), strings.Repeat("3", 64), strings.Repeat("5", 64)}
	newIDs := []string{strings.Repeat("2", 64), strings.Repeat("4", 64), strings.Repeat("6", 64)}
	tests := []struct {
		name         string
		endAtInspect string // backup ID whose inspect ends the run
		endAtRemove  string // backup ID whose removal ends the run
		want         int    // deferred; 0 = no warning
	}{
		{name: "full run"},
		{name: "ends during first inspect", endAtInspect: ids[0], want: 3},
		{name: "ends during second inspect", endAtInspect: ids[1], want: 2},
		{name: "ends during first remove", endAtRemove: ids[0], want: 2},
		{name: "ends during last remove", endAtRemove: ids[2], want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e, a := newJobService(t, "")
			var logs bytes.Buffer
			s.Log = slog.New(slog.NewJSONHandler(&logs, nil))
			s.Now = func() time.Time { return now }
			list := make([]BackupEntry, 0, len(ids))
			for i, id := range ids {
				name := fmt.Sprintf("web%d", i)
				backupFixture(e, id, newIDs[i], name, false, "no")
				list = append(list, entry(id, newIDs[i], name, now.Add(-time.Minute)))
			}
			if err := s.store().putBackups(list); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.Engine = &hookEngine{fakeEngine: e,
				inspect: func(_ context.Context, id string) error {
					if id == tc.endAtInspect {
						cancel()
						return context.Canceled
					}
					return nil
				},
				remove: func(_ context.Context, id string) error {
					if id == tc.endAtRemove {
						cancel()
					}
					return nil
				},
			}

			s.cleanup(ctx)

			var warnings []map[string]any
			for line := range strings.Lines(logs.String()) {
				var rec map[string]any
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					t.Fatalf("log line %q: %v", line, err)
				}
				if rec["msg"] == "backup cleanup run budget exhausted" {
					warnings = append(warnings, rec)
				}
			}
			switch {
			case tc.want == 0 && len(warnings) != 0:
				t.Errorf("warnings = %v, want none", warnings)
			case tc.want != 0 && (len(warnings) != 1 || warnings[0]["deferred"] != float64(tc.want) || warnings[0]["level"] != "WARN"):
				t.Errorf("warnings = %v, want one WARN with deferred=%d", warnings, tc.want)
			}
			for _, ev := range a.find("backup_cleanup") {
				if ev.Outcome != CleanRemoved {
					t.Errorf("audit outcome %q, want only %s", ev.Outcome, CleanRemoved)
				}
			}
			kept, err := s.store().backups()
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != 0 && len(kept) != tc.want {
				t.Errorf("backup list = %d entries, want the %d deferred", len(kept), tc.want)
			}
		})
	}
}
