package dockeredit

import (
	"context"
	"errors"
	"fmt"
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

// removeHookEngine lets a test decide how ContainerRemove fails.
type removeHookEngine struct {
	*fakeEngine
	remove func() error
}

func (e *removeHookEngine) ContainerRemove(context.Context, string, bool) error { return e.remove() }

// TestCleanupInterruptedIsNoFailure covers N-1: an interrupted run (budget
// end, shutdown) is neither counted nor audited, while a real engine error
// and the per-call timeout still are.
func TestCleanupInterruptedIsNoFailure(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	id1, id2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
	tests := []struct {
		name    string
		remove  func(cancel context.CancelFunc) error
		counted bool
	}{
		{"run cancelled", func(cancel context.CancelFunc) error {
			cancel()
			return fmt.Errorf("%w: %w", ErrEngine, context.Canceled)
		}, false},
		{"run budget exhausted", func(cancel context.CancelFunc) error {
			cancel()
			return fmt.Errorf("%w: %w", ErrEngine, context.DeadlineExceeded)
		}, false},
		{"per-call timeout", func(context.CancelFunc) error {
			return fmt.Errorf("%w: %w", ErrEngine, context.DeadlineExceeded)
		}, true},
		{"engine error", func(context.CancelFunc) error {
			return fmt.Errorf("%w: boom", ErrEngine)
		}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, e, a := newJobService(t, "")
			s.Now = func() time.Time { return now }
			backupFixture(e, id1, id2, "web", false, "no")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.Engine = &removeHookEngine{fakeEngine: e, remove: func() error { return tc.remove(cancel) }}
			b := entry(id1, id2, "web", now.Add(-time.Minute))
			b.Failures = 2

			drop, changed := s.cleanOne(ctx, &b, map[string]bool{}, now)

			if drop {
				t.Error("cleanOne dropped the entry")
			}
			ev := a.find("backup_cleanup")
			if tc.counted {
				if b.Failures != 3 || !changed || len(ev) != 1 || ev[0].Outcome != CleanFailed {
					t.Errorf("failures = %d, changed = %v, audit = %+v; want 3, true, one %s", b.Failures, changed, ev, CleanFailed)
				}
				return
			}
			if b.Failures != 2 || changed || len(ev) != 0 || !b.LastReport.IsZero() {
				t.Errorf("failures = %d, changed = %v, audit = %+v, lastReport = %v; want 2, false, none, zero",
					b.Failures, changed, ev, b.LastReport)
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Errorf("ctx.Err() = %v, want canceled", ctx.Err())
			}
		})
	}
}
