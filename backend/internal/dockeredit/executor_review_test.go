package dockeredit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// M-1: if the old container disappears before the rollback, the new one is
// the only copy and must stay.
func TestRollbackKeepsNewWhenOldGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, a := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		h := s.Host.(*fakeHost)
		h.container = NewMountTable([]MountEntry{ // verify fails, the new container keeps running
			{ID: 1, Major: 0, Minor: 50, Root: "/", MountPoint: "/", FSType: "overlay"},
			{ID: 2, ParentID: 1, Major: 8, Minor: 1, Root: "/etc", MountPoint: "/media", FSType: "ext4"},
		})
		s.jobs.crash = func(p string) bool {
			if p == "phase:"+PhaseNewStarted {
				e.mu.Lock()
				delete(e.containers, jfID) // docker rm / prune from outside
				e.mu.Unlock()
			}
			return false
		}
		jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		st, _ := s.Status("anna", jobID)
		if st.Outcome == nil || *st.Outcome != OutcomeRollbackFailed {
			t.Fatalf("status = %+v", st)
		}
		list, _ := e.ContainersByJob(t.Context(), jobID)
		if len(list) != 1 || !e.view(list[0].ID).State.Running {
			t.Fatalf("new container not kept running: %v", list)
		}
		for _, c := range e.callLog() {
			if strings.HasPrefix(c, "remove") {
				t.Errorf("removed although the old container is gone: %s", c)
			}
		}
		if recs := journalFiles(t, s); len(recs) != 1 || !s.Locked(list[0].ID) {
			t.Error("journal or lock of the new container missing")
		}
		if end := a.find("apply_end"); len(end) != 1 || end[0].Step != intentVerify || end[0].Note != "rollback_step:check_old" {
			t.Errorf("apply_end = %+v", end)
		}
	})
}

// S-1: a retry after rollback_failed removes the new container without
// force; a running one (started by an admin) stays.
func TestRollbackRetryWithoutForce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, a := newJobService(t, "")
		// First run: the forward rename passes, every rollback rename fails.
		e.setFail("start", 1)
		s.jobs.crash = func(p string) bool {
			if p == "phase:"+PhaseNewCreated {
				e.setFail("rename", 1+rollbackRetries)
			}
			return false
		}
		nonce := previewFor(t, s, false, nil)
		jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		if st, _ := s.Status("anna", jobID); *st.Outcome != OutcomeRollbackFailed {
			t.Fatalf("status = %+v", st)
		}
		// The new container was removed with force in the first rollback.
		// Simulate the admin's repair attempt: a running container with
		// this job's label under the journal ID.
		recs := journalFiles(t, s)
		newID := strings.Repeat("3", 64)
		recs[0].NewID = newID
		if err := s.store().putJournal(recs[0]); err != nil {
			t.Fatal(err)
		}
		e.put(newID, map[string]any{"Id": newID, "Name": "/jellyfin", "State": map[string]any{"Running": true, "Status": "running"},
			"Config": map[string]any{"Labels": map[string]any{JobLabel: jobID}}, "HostConfig": map[string]any{}})
		e.calls = nil

		r, ra := restarted(t, s, e)
		r.maintain(t.Context())
		if e.view(newID) == nil {
			t.Fatal("running new container removed on retry")
		}
		calls := e.callLog()
		if len(calls) == 0 || calls[0] != "remove "+newID+" force=false" {
			t.Errorf("calls = %q", calls)
		}
		if recs := journalFiles(t, r); len(recs) != 1 || recs[0].Outcome != OutcomeRollbackFailed {
			t.Errorf("journal = %+v", recs)
		}
		if len(ra.find("recover"))+len(a.find("recover")) != 0 {
			t.Error("repeated rollback_failed audited again")
		}
	})
}

// S-2: started by someone between the synchronous check and the job: step
// 2 sees it running, journals that and stops it.
func TestApplyOldStartedMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		_ = e.ContainerStop(t.Context(), jfID, 0)
		var journaled bool
		s.jobs.crash = func(p string) bool {
			switch p {
			case "phase:" + PhaseRestartDisabled:
				_ = e.ContainerStart(context.Background(), jfID)
			case "intent:" + intentStop:
				recs := journalFiles(t, s)
				journaled = len(recs) == 1 && recs[0].OldWasRunning
			}
			return false
		}
		e.calls = nil
		_, st := runJob(t, s, false, nil)
		if *st.Outcome != OutcomeApplied || !journaled {
			t.Fatalf("status = %+v, journaled running = %v", st, journaled)
		}
		calls := strings.Join(e.callLog(), "\n")
		newID := e.byName("jellyfin")
		if !strings.Contains(calls, "stop "+jfID) || !strings.Contains(calls, "start "+newID) {
			t.Errorf("old not stopped or new not started:\n%s", calls)
		}
	})
}

// S-3: notes are combined; an unlisted backup gets its own message.
func TestCommitNotes(t *testing.T) {
	tests := []struct {
		name     string
		keep     bool
		failRm   bool
		wantNote string
		wantMsg  string
	}{
		{"kept, not listed", true, false, noteNotListed, msgAppliedUntracked},
		{"not removed, not listed", false, true, noteNotListed + "," + noteNotRemoved, msgAppliedUntracked},
		{"removed, list broken", false, false, "", msgApplied},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a := newJobService(t, "")
				if err := os.WriteFile(filepath.Join(s.StateDir, backupsFileName), []byte("garbage"), 0o600); err != nil {
					t.Fatal(err)
				}
				if tc.failRm {
					s.jobs.crash = func(p string) bool {
						if p == "call:list_backup" {
							e.setFail("remove", 1)
						}
						return false
					}
				}
				_, st := runJob(t, s, tc.keep, nil)
				if *st.Outcome != OutcomeApplied || st.Message != tc.wantMsg {
					t.Errorf("status = %+v", st)
				}
				if end := a.find("apply_end"); len(end) != 1 || end[0].Note != tc.wantNote {
					t.Errorf("note = %+v, want %q", end, tc.wantNote)
				}
			})
		})
	}
	if appliedMessage(noteNotRemoved, false) != msgAppliedLeftover || appliedMessage("", true) != msgAppliedKept {
		t.Error("appliedMessage")
	}
}

// S-4: an unusable state directory turns inspect into edit_unsupported.
func TestStartStateBroken(t *testing.T) {
	s, _ := newTestService(t)
	dir := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s.StateDir = dir
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.Start(ctx); err == nil {
		t.Fatal("Start accepted a 0755 state dir")
	}
	res, err := s.Inspect(t.Context(), "anna", jfID)
	if err != nil || res.Editable || !hasCode(res.Violations, CodeEditUnsupported) {
		t.Errorf("inspect = %+v, %v", res, err)
	}
}
