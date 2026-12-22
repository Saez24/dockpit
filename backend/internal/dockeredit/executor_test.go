package dockeredit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// auditLog collects asynchronous audit events.
type auditLog struct {
	mu  sync.Mutex
	evs []AuditEvent
}

func (a *auditLog) add(ev AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evs = append(a.evs, ev)
}

func (a *auditLog) find(op string) []AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []AuditEvent
	for _, ev := range a.evs {
		if ev.Operation == op {
			out = append(out, ev)
		}
	}
	return out
}

// newJobService returns an opened service (state dir, no maintenance loop)
// on the jellyfin fixture.
func newJobService(t *testing.T, stateDir string) (*Service, *fakeEngine, *auditLog) {
	t.Helper()
	s, e := newTestService(t)
	if stateDir == "" {
		stateDir = filepath.Join(t.TempDir(), "state")
	}
	a := &auditLog{}
	s.StateDir, s.Audit, s.Log = stateDir, a.add, slog.New(slog.DiscardHandler)
	s.jobs.backoff = time.Millisecond
	if err := s.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, e, a
}

// previewFor previews a TZ change (plus mod) and returns the nonce.
func previewFor(t *testing.T, s *Service, keep bool, mod func(*EditSpec)) string {
	t.Helper()
	req := previewReq(t, s, func(sp *EditSpec) {
		sp.Env = []EnvVar{{"TZ", "UTC"}}
		if mod != nil {
			mod(sp)
		}
	})
	req.KeepBackup = keep
	res, _, err := s.Preview(t.Context(), "anna", testGrant, jfID, req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	return res.ConfirmNonce
}

// runJob previews, applies and waits for the job to end.
func runJob(t *testing.T, s *Service, keep bool, mod func(*EditSpec)) (string, *JobStatus) {
	t.Helper()
	nonce := previewFor(t, s, keep, mod)
	jobID, ev, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
	if err != nil {
		t.Fatalf("apply: %v (audit %+v)", err, ev)
	}
	if ev.Outcome != "success" || ev.Operation != "apply_start" || ev.JobID != jobID || len(ev.Paths) == 0 {
		t.Errorf("apply_start audit = %+v", ev)
	}
	s.Wait()
	st, err := s.Status("anna", jobID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	return jobID, st
}

func journalFiles(t *testing.T, s *Service) []*JournalRecord {
	t.Helper()
	recs, err := s.store().journals()
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// assertRestored checks that the old container is back as before and no
// container of the job is left.
func assertRestored(t *testing.T, e *fakeEngine, jobID string) {
	t.Helper()
	old := e.view(jfID)
	if old == nil {
		t.Fatal("old container gone")
	}
	if old.Name != "/jellyfin" || old.HostConfig.RestartPolicy.Name != "unless-stopped" || !old.State.Running {
		t.Errorf("old container not restored: name=%s policy=%s running=%v", old.Name, old.HostConfig.RestartPolicy.Name, old.State.Running)
	}
	if list, _ := e.ContainersByJob(t.Context(), jobID); len(list) != 0 {
		t.Errorf("new container left behind: %v", list)
	}
}

func assertNoRemoveWithoutForceOfNew(t *testing.T, e *fakeEngine) {
	t.Helper()
	for _, c := range e.callLog() {
		if strings.HasPrefix(c, "remove ") && !strings.HasPrefix(c, "remove "+jfID) && !strings.HasSuffix(c, "force=true") {
			t.Errorf("new container removed without force: %s", c)
		}
		if strings.HasPrefix(c, "remove "+jfID) && strings.HasSuffix(c, "force=true") {
			t.Errorf("old container removed with force: %s", c)
		}
	}
}

func TestApplySuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, a := newJobService(t, "")
		jobID, st := runJob(t, s, false, nil)
		if st.Outcome == nil || *st.Outcome != OutcomeApplied || st.Phase != PhaseCommitted || st.Message != msgApplied {
			t.Fatalf("status = %+v", st)
		}
		newID := e.byName("jellyfin")
		if newID == "" || newID == jfID || st.NewID == nil || *st.NewID != newID {
			t.Fatalf("new container %q, status newId %v", newID, st.NewID)
		}
		nv := e.view(newID)
		if !nv.State.Running || nv.Config.Labels[JobLabel] != jobID {
			t.Errorf("new container = %+v", nv)
		}
		if e.view(jfID) != nil {
			t.Error("old container not removed without keepBackup")
		}
		want := []string{
			"update " + jfID + " no", "stop " + jfID + " t=10", "rename " + jfID + " jellyfin-dockpit-bak-",
			"create jellyfin", "start " + newID, "remove " + jfID + " force=false",
		}
		calls := e.callLog()
		if len(calls) != len(want) {
			t.Fatalf("calls = %q", calls)
		}
		for i := range want {
			if !strings.HasPrefix(calls[i], want[i]) {
				t.Errorf("call %d = %q, want prefix %q", i, calls[i], want[i])
			}
		}
		if len(journalFiles(t, s)) != 0 || s.Locked(jfID) || s.Locked(newID) {
			t.Error("journal or lock left after applied")
		}
		if list, _ := s.store().backups(); len(list) != 0 {
			t.Errorf("backup list = %+v", list)
		}
		end := a.find("apply_end")
		if len(end) != 1 || end[0].Outcome != OutcomeApplied || end[0].NewID != newID || end[0].User != "anna" {
			t.Errorf("apply_end audit = %+v", end)
		}
		// The job lock is free again.
		if !s.jobs.run.TryLock() {
			t.Fatal("job lock still held")
		}
		s.jobs.run.Unlock()
	})
}

func TestApplyKeepBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		_, st := runJob(t, s, true, nil)
		if *st.Outcome != OutcomeApplied || st.Message != msgAppliedKept {
			t.Fatalf("status = %+v", st)
		}
		old := e.view(jfID)
		if old == nil || !strings.HasPrefix(old.Name, "/jellyfin-dockpit-bak-") || old.State.Running || old.HostConfig.RestartPolicy.Name != "no" {
			t.Fatalf("backup = %+v", old)
		}
		list, err := s.store().backups()
		if err != nil || len(list) != 1 {
			t.Fatalf("backups = %+v, %v", list, err)
		}
		if got := list[0].KeepUntil.Sub(list[0].CommittedAt); got != 7*24*time.Hour {
			t.Errorf("keepUntil - committedAt = %v, want 7 days", got)
		}
		fi, err := os.Stat(filepath.Join(s.StateDir, backupsFileName))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("backups.json mode = %v, %v", fi.Mode(), err)
		}
	})
}

func TestApplyNotRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		_ = e.ContainerStop(t.Context(), jfID, 0) // stopped before the preview
		e.calls = nil
		_, st := runJob(t, s, false, nil)
		if *st.Outcome != OutcomeApplied {
			t.Fatalf("status = %+v", st)
		}
		for _, c := range e.callLog() {
			if strings.HasPrefix(c, "stop") || strings.HasPrefix(c, "start") {
				t.Errorf("unexpected call for a stopped container: %s", c)
			}
		}
	})
}

func TestApplyRollbackPerStep(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(s *Service, e *fakeEngine, h *fakeHost)
		step    string
		message string
	}{
		{"update fails", func(_ *Service, e *fakeEngine, _ *fakeHost) { e.setFail("update", 1) }, intentRestart, msgDocker},
		{"stop fails", func(_ *Service, e *fakeEngine, _ *fakeHost) { e.setFail("stop", 1) }, intentStop, msgDocker},
		{"rename fails", func(_ *Service, e *fakeEngine, _ *fakeHost) { e.setFail("rename", 1) }, intentRename, msgDocker},
		{"create fails", func(_ *Service, e *fakeEngine, _ *fakeHost) { e.setFail("create", 1) }, intentCreate, msgDocker},
		{"start fails", func(_ *Service, e *fakeEngine, _ *fakeHost) { e.setFail("start", 1) }, intentStart, msgDocker},
		{"new container exits", func(_ *Service, e *fakeEngine, _ *fakeHost) { e.startExit = true }, intentVerify, "Neuer Container läuft nicht stabil (Exit-Code 1). Der alte Container wurde wiederhergestellt."},
		{"symlink swap between apply and create", func(s *Service, _ *fakeEngine, h *fakeHost) {
			s.jobs.crash = func(p string) bool {
				if p == "phase:"+PhaseOldRenamed {
					h.mu.Lock()
					h.walkFail = map[string]string{"/srv/media": CodeBindSymlink}
					h.mu.Unlock()
				}
				return false
			}
		}, "check_binds", msgBinds},
		{"wrong device in container", func(_ *Service, _ *fakeEngine, h *fakeHost) {
			h.container = NewMountTable([]MountEntry{
				{ID: 1, Major: 0, Minor: 50, Root: "/", MountPoint: "/", FSType: "overlay"},
				{ID: 2, ParentID: 1, Major: 8, Minor: 1, Root: "/etc", MountPoint: "/media", FSType: "ext4"},
			})
		}, intentVerify, msgBinds},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a := newJobService(t, "")
				nonce := previewFor(t, s, false, nil)
				tc.setup(s, e, s.Host.(*fakeHost))
				jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
				if err != nil {
					t.Fatal(err)
				}
				s.Wait()
				st, _ := s.Status("anna", jobID)
				if st.Outcome == nil || *st.Outcome != OutcomeRolledBack || st.Message != tc.message || st.NewID != nil {
					t.Errorf("status = %+v", st)
				}
				assertRestored(t, e, jobID)
				assertNoRemoveWithoutForceOfNew(t, e)
				if len(journalFiles(t, s)) != 0 || s.Locked(jfID) {
					t.Error("journal or lock left after rollback")
				}
				end := a.find("apply_end")
				if len(end) != 1 || end[0].Outcome != OutcomeRolledBack || end[0].Step != tc.step {
					t.Errorf("apply_end audit = %+v", end)
				}
			})
		})
	}
}

func TestApplyRollbackFailedKeepsLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, a := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		e.setFail("start", 1)
		// The forward rename passes; every rollback rename attempt fails.
		s.jobs.crash = func(p string) bool {
			if p == "phase:"+PhaseOldRenamed {
				e.setFail("rename", 1+rollbackRetries)
			}
			return false
		}
		jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		st, _ := s.Status("anna", jobID)
		if *st.Outcome != OutcomeRollbackFailed || st.Message != msgRollbackFailed {
			t.Fatalf("status = %+v", st)
		}
		recs := journalFiles(t, s)
		if len(recs) != 1 || recs[0].Outcome != OutcomeRollbackFailed {
			t.Fatalf("journal = %+v", recs)
		}
		if !s.Locked(jfID) {
			t.Error("old ID not locked after rollback_failed")
		}
		if end := a.find("apply_end"); len(end) != 1 || end[0].Outcome != OutcomeRollbackFailed {
			t.Errorf("audit = %+v", end)
		}
		// Inspect reports edit_in_progress; a new apply is busy.
		res, err := s.Inspect(t.Context(), "anna", jfID)
		if err != nil || res.Editable || !hasCode(res.Violations, CodeEditInProgress) {
			t.Errorf("inspect while locked: %+v, %v", res, err)
		}
		// Recovery later repairs it (rename works again) and releases the lock.
		s.jobs.crash = nil
		s.jobs.run.Lock()
		s.recoverAll(t.Context())
		s.jobs.run.Unlock()
		if s.Locked(jfID) || len(journalFiles(t, s)) != 0 {
			t.Error("recovery did not release the lock")
		}
		assertRestored(t, e, jobID)
		if rec := a.find("recover"); len(rec) != 1 || rec[0].Outcome != OutcomeRolledBack || rec[0].User != "system" || rec[0].TriggerUser != "anna" {
			t.Errorf("recover audit = %+v", rec)
		}
	})
}

func TestApplyChecks(t *testing.T) {
	apply := func(s *Service, nonce, name string) (*AuditEvent, error) {
		_, ev, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: name})
		return ev, err
	}
	t.Run("wrong name consumes nonce", func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		if ev, err := apply(s, nonce, "Jellyfin"); !isCode(err, ErrCodeDenied) || ev.Outcome != "denied" {
			t.Errorf("wrong name: %v %+v", err, ev)
		}
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodeDenied) {
			t.Errorf("nonce reused: %v", err)
		}
	})
	t.Run("foreign grant", func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		if _, _, err := s.Apply(t.Context(), "anna", sha256.Sum256([]byte("other")), jfID, &ApplyRequest{nonce, "jellyfin"}); !isCode(err, ErrCodeDenied) {
			t.Errorf("foreign grant: %v", err)
		}
	})
	t.Run("revision changed", func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		_ = e.ContainerSetRestart(t.Context(), jfID, DockerRestartPolicy{Name: "always"})
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodeConflict) {
			t.Errorf("revision: %v", err)
		}
	})
	t.Run("tag moved to another image", func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, func(sp *EditSpec) { sp.Image = "jellyfin/jellyfin:10.11" })
		e.images["jellyfin/jellyfin:10.11"] = []byte(strings.Replace(string(e.images["jellyfin/jellyfin:10.11"]), strings.Repeat("c", 64), strings.Repeat("9", 64), 1))
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodeConflict) {
			t.Errorf("image identity: %v", err)
		}
	})
	t.Run("volume changed", func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		delete(e.volumes, "jf-config") // removed and to be recreated: not the previewed volume
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodeConflict) {
			t.Errorf("volume identity: %v", err)
		}
	})
	t.Run("symlink swap before apply", func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		s.Host.(*fakeHost).walkFail = map[string]string{"/srv/media": CodeBindSymlink}
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodePolicy) {
			t.Errorf("bind swap: %v", err)
		}
	})
	t.Run("port taken since preview", func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, func(sp *EditSpec) { sp.Ports = []Port{{80, "tcp", "", 7000}} })
		s.Host.(*fakeHost).ports[PortKey{7000, "tcp"}] = struct{}{}
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodePortInUse) {
			t.Errorf("port: %v", err)
		}
	})
	t.Run("stack namespace since preview", func(t *testing.T) {
		// RM-18 review: Docker cannot change labels in place, so a new label
		// normally shows up as a revision conflict. To reach the policy
		// check behind it, the previewed plan takes the new revision.
		s, e, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		editDoc(t, e, jfID, func(m map[string]any) {
			m["Config"].(map[string]any)["Labels"].(map[string]any)["com.docker.stack.namespace"] = "media"
		})
		in, err := ParseInspect(e.containers[jfID])
		if err != nil {
			t.Fatal(err)
		}
		s.Nonces.mu.Lock()
		for _, ent := range s.Nonces.entries {
			ent.plan.Revision = in.Revision
		}
		s.Nonces.mu.Unlock()
		ev, err := apply(s, nonce, "jellyfin")
		if !isCode(err, ErrCodePolicy) || ev.Outcome != "policy_violation" || !slices.Contains(ev.Codes, CodeSwarmManaged) {
			t.Errorf("apply = %v, audit %+v; want %s with %s", err, ev, ErrCodePolicy, CodeSwarmManaged)
		}
		if hasCall(e, "create") {
			t.Error("create called")
		}
	})
	t.Run("busy", func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		s.jobs.run.Lock()
		if ev, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodeBusy) || ev.Outcome != "busy" {
			t.Errorf("parallel apply: %v", err)
		}
		s.jobs.run.Unlock()
	})
	t.Run("open journal blocks", func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		nonce := previewFor(t, s, false, nil)
		s.jobs.open = 1
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodeBusy) {
			t.Errorf("open journal: %v", err)
		}
		if !s.jobs.run.TryLock() {
			t.Error("job lock leaked after a refused apply")
		}
	})
	t.Run("state not open", func(t *testing.T) {
		s, _ := newTestService(t)
		nonce := previewFor(t, s, false, nil)
		if _, err := apply(s, nonce, "jellyfin"); !isCode(err, ErrCodeUnsupported) {
			t.Errorf("no state dir: %v", err)
		}
	})
}

func TestJobStatusScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		jobID, _ := runJob(t, s, false, nil)
		if _, err := s.Status("ben", jobID); !isCode(err, ErrCodeNotFound) {
			t.Errorf("other user sees job: %v", err)
		}
		if _, err := s.Status("anna", "../x"); !isCode(err, ErrCodeNotFound) {
			t.Errorf("bad job id: %v", err)
		}
		time.Sleep(jobsKeptFor + time.Second)
		if _, err := s.Status("anna", jobID); !isCode(err, ErrCodeNotFound) {
			t.Errorf("job kept beyond an hour: %v", err)
		}
	})
}

// TestCrashRecovery crashes the job at every journal write and Docker call
// of a successful run, then recovers with a new service instance on the same
// state directory and engine. The end state must be consistent: either
// applied or fully rolled back, with journal and locks gone.
func TestCrashRecovery(t *testing.T) {
	for _, keep := range []bool{false, true} {
		var points []string
		synctest.Test(t, func(t *testing.T) {
			s, _, _ := newJobService(t, "")
			s.jobs.crash = func(p string) bool { points = append(points, p); return false }
			runJob(t, s, keep, nil)
		})
		if len(points) < 12 {
			t.Fatalf("crash points = %q", points)
		}
		for _, point := range points {
			t.Run(point+map[bool]string{true: "/keep"}[keep], func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s, e, _ := newJobService(t, "")
					s.jobs.crash = func(p string) bool { return p == point }
					nonce := previewFor(t, s, keep, nil)
					jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"})
					if err != nil {
						t.Fatal(err)
					}
					s.Wait()
					if !s.Locked(jfID) {
						t.Error("crashed job released its lock")
					}
					r, a := restarted(t, s, e)
					if !r.Locked(jfID) {
						t.Error("open journal did not lock the old ID at start")
					}
					r.maintain(t.Context())
					if len(journalFiles(t, r)) != 0 || r.Locked(jfID) {
						t.Fatal("journal or lock left after recovery")
					}
					rec := a.find("recover")
					if len(rec) != 1 || rec[0].JobID != jobID || rec[0].User != "system" {
						t.Fatalf("recover audit = %+v", rec)
					}
					assertNoRemoveWithoutForceOfNew(t, e)
					switch rec[0].Outcome {
					case OutcomeApplied:
						newID := e.byName("jellyfin")
						if newID == "" || newID == jfID || e.view(newID).Config.Labels[JobLabel] != jobID {
							t.Errorf("applied but jellyfin is %q", newID)
						}
						old := e.view(jfID)
						if keep && (old == nil || old.HostConfig.RestartPolicy.Name != "no") {
							t.Errorf("kept backup = %+v", old)
						}
						if !keep && old != nil {
							t.Error("backup not removed (recovery commit + cleanup)")
						}
					case OutcomeRolledBack:
						assertRestored(t, e, jobID)
					default:
						t.Errorf("recovery outcome %s", rec[0].Outcome)
					}
				})
			})
		}
	}
}

func TestRecoveryDockerDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		s.jobs.crash = func(p string) bool { return p == "phase:"+PhaseOldStopped }
		nonce := previewFor(t, s, false, nil)
		jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()

		e.mu.Lock()
		e.down = true
		e.mu.Unlock()
		r := &Service{Engine: e, Host: s.Host, Policy: s.Policy, Roots: s.Roots, Reserved: s.Reserved,
			StateDir: s.StateDir, Log: s.Log}
		r.jobs.backoff = time.Millisecond
		ctx, cancel := context.WithCancel(t.Context())
		if err := r.Start(ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(journalFiles(t, r)) != 1 || !r.Locked(jfID) {
			t.Fatal("journal resolved while docker was down")
		}
		e.mu.Lock()
		e.down = false
		e.mu.Unlock()
		time.Sleep(unreachableRetry + time.Second)
		synctest.Wait()
		if len(journalFiles(t, r)) != 0 || r.Locked(jfID) {
			t.Error("recovery did not run a minute after docker came back")
		}
		assertRestored(t, e, jobID)
		cancel()
		r.Wait()
	})
}

func TestRecoveryByLabel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		// Crash right after create, before the journal knows the new ID.
		s.jobs.crash = func(p string) bool { return p == "call:"+intentCreate }
		nonce := previewFor(t, s, false, nil)
		jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		if recs := journalFiles(t, s); len(recs) != 1 || recs[0].NewID != "" {
			t.Fatalf("journal = %+v", recs)
		}
		// A foreign container carries the original name of nothing; another
		// one has a foreign job label. Neither may be removed.
		foreign := strings.Repeat("f", 64)
		e.put(foreign, map[string]any{"Id": foreign, "Name": "/other", "State": map[string]any{"Running": true},
			"Config": map[string]any{"Labels": map[string]any{JobLabel: "BBBBBBBBBBBBBBBBBBBBBB"}}, "HostConfig": map[string]any{}})

		r, _ := restarted(t, s, e)
		r.maintain(t.Context())
		assertRestored(t, e, jobID)
		if e.view(foreign) == nil {
			t.Error("foreign container removed")
		}
	})
}

func TestRecoveryAmbiguousLabel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		s.jobs.crash = func(p string) bool { return p == "call:"+intentCreate }
		nonce := previewFor(t, s, false, nil)
		jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		twin := strings.Repeat("e", 64)
		e.put(twin, map[string]any{"Id": twin, "Name": "/twin", "State": map[string]any{},
			"Config": map[string]any{"Labels": map[string]any{JobLabel: jobID}}, "HostConfig": map[string]any{}})
		e.calls = nil

		r, a := restarted(t, s, e)
		r.maintain(t.Context())
		for _, c := range e.callLog() {
			if strings.HasPrefix(c, "remove") {
				t.Errorf("removed with ambiguous label: %s", c)
			}
		}
		recs := journalFiles(t, r)
		if len(recs) != 1 || recs[0].Outcome != OutcomeRollbackFailed || !r.Locked(jfID) {
			t.Errorf("journal = %+v", recs)
		}
		if rec := a.find("recover"); len(rec) != 1 || rec[0].Outcome != OutcomeRollbackFailed {
			t.Errorf("recover audit = %+v", rec)
		}
		// A second failing run is not audited again.
		r.maintain(t.Context())
		if rec := a.find("recover"); len(rec) != 1 {
			t.Errorf("rollback_failed audited twice: %+v", rec)
		}
	})
}

// restarted simulates a new helper process on the same state directory and
// Docker: a fresh service, opened, without the maintenance loop.
func restarted(t *testing.T, s *Service, e *fakeEngine) (*Service, *auditLog) {
	t.Helper()
	a := &auditLog{}
	r := &Service{Engine: e, Host: s.Host, Policy: s.Policy, Roots: s.Roots, Reserved: s.Reserved,
		StateDir: s.StateDir, Audit: a.add, Log: s.Log}
	r.jobs.backoff = time.Millisecond
	if err := r.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !r.Locked(jfID) {
		t.Error("open journal did not lock the old ID at start")
	}
	return r, a
}

// TestApplyRecordsAdjustmentPaths checks S-2: apply_start names the
// adjustments of the repeated checks by path only.
func TestApplyRecordsAdjustmentPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newJobService(t, "")
		s.Policy.AllowDevices = []string{"/dev/dri"}
		nonce := previewFor(t, s, false, func(sp *EditSpec) { sp.Devices = []Device{{Path: "/dev/dri", Permissions: "rw"}} })
		_, ev, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: "jellyfin"})
		if err != nil {
			t.Fatalf("apply: %v (audit %+v)", err, ev)
		}
		s.Wait()
		if !slices.Equal(ev.AdjustmentPaths, []string{"devices[/dev/dri]"}) || ev.AdjustmentsDropped != 0 {
			t.Errorf("apply_start AdjustmentPaths = %q (dropped %d), want [devices[/dev/dri]]", ev.AdjustmentPaths, ev.AdjustmentsDropped)
		}
		if text := fmt.Sprint(ev.AdjustmentPaths); strings.Contains(text, "renderD128") {
			t.Errorf("adjustment value in apply_start audit paths: %s", text)
		}
	})
}

// TestApplyImageChanged covers M-4 for edit: the tag moves to another image
// right before create (no create at all), or Docker creates the container
// from another image (the new container is removed). Both roll back with
// the note image_changed.
func TestApplyImageChanged(t *testing.T) {
	for _, tc := range []string{"before create", "after create"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, a := newJobService(t, "")
				other := "sha256:" + strings.Repeat("c", 64)
				switch tc {
				case "before create":
					s.jobs.crash = func(p string) bool {
						if p == "intent:"+intentCreate {
							e.mu.Lock()
							e.images["jellyfin/jellyfin:10.10"] = e.images["jellyfin/jellyfin:10.11"]
							e.mu.Unlock()
						}
						return false
					}
				case "after create":
					e.createImage = other
				}
				jobID, st := runJob(t, s, false, nil)
				if st.Outcome == nil || *st.Outcome != OutcomeRolledBack || st.Message != msgImageChanged {
					t.Fatalf("status = %+v", st)
				}
				created := slices.ContainsFunc(e.callLog(), func(c string) bool { return strings.HasPrefix(c, "create ") })
				if created != (tc == "after create") {
					t.Errorf("create called = %v, calls %v", created, e.callLog())
				}
				assertRestored(t, e, jobID)
				if end := a.find("apply_end"); len(end) != 1 || end[0].Note != noteImageChanged || end[0].Outcome != OutcomeRolledBack {
					t.Errorf("apply_end = %+v", end)
				}
			})
		})
	}
}

// TestLockedContainerByLabel covers S-3: after a crash between create and
// the journal learning the new ID, the new container is not in the lock
// set, but its job label names an open journal entry.
func TestLockedContainerByLabel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		if s.LockedContainer(t.Context(), jfID) {
			t.Error("container locked without any job")
		}
		s.jobs.crash = func(p string) bool { return p == "call:"+intentCreate }
		nonce := previewFor(t, s, false, nil)
		jobID, _, err := s.Apply(t.Context(), "anna", testGrant, jfID, &ApplyRequest{nonce, "jellyfin"})
		if err != nil {
			t.Fatal(err)
		}
		s.Wait()
		list, _ := e.ContainersByJob(t.Context(), jobID)
		if len(list) != 1 {
			t.Fatalf("containers by job = %v", list)
		}
		newID := list[0].ID
		foreign := strings.Repeat("f", 64)
		e.put(foreign, map[string]any{"Id": foreign, "Name": "/other", "State": map[string]any{},
			"Config": map[string]any{"Labels": map[string]any{JobLabel: "BBBBBBBBBBBBBBBBBBBBBB"}}, "HostConfig": map[string]any{}})

		r, _ := restarted(t, s, e)
		if r.Locked(newID) {
			t.Fatal("new ID unexpectedly in the lock set; the test needs the label path")
		}
		if !r.LockedContainer(t.Context(), newID) {
			t.Error("container with the label of an open journal entry not locked")
		}
		if !r.LockedContainer(t.Context(), jfID) {
			t.Error("old container not locked by ID")
		}
		if r.LockedContainer(t.Context(), foreign) {
			t.Error("container with a foreign job label locked")
		}
		if r.LockedContainer(t.Context(), strings.Repeat("9", 64)) {
			t.Error("unknown container locked")
		}
		e.mu.Lock()
		e.down = true
		e.mu.Unlock()
		if !r.LockedContainer(t.Context(), foreign) {
			t.Error("inspect error while a job is open must lock (fail closed)")
		}
		e.mu.Lock()
		e.down = false
		e.mu.Unlock()

		r.maintain(t.Context()) // recovery removes the new container and the entry
		if r.LockedContainer(t.Context(), jfID) {
			t.Error("old container still locked after recovery")
		}
	})
}

// hangingEngine blocks every container inspect until its context ends,
// like a Docker daemon that accepted the connection but never answers.
type hangingEngine struct{ *fakeEngine }

func (hangingEngine) ContainerInspect(ctx context.Context, _ string, _ bool) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestLockedContainerBrokenJournal covers Elena's SOLL 1: with an
// unreadable journal the open job IDs are unknown, so every container
// carrying the job label stays locked; containers without the label are
// still free.
func TestLockedContainerBrokenJournal(t *testing.T) {
	s, e, _ := newJobService(t, "")
	labelled, plain := strings.Repeat("c", 64), strings.Repeat("d", 64)
	e.put(labelled, map[string]any{"Id": labelled, "Name": "/half-created", "State": map[string]any{},
		"Config": map[string]any{"Labels": map[string]any{JobLabel: "BBBBBBBBBBBBBBBBBBBBBB"}}, "HostConfig": map[string]any{}})
	e.put(plain, map[string]any{"Id": plain, "Name": "/plain", "State": map[string]any{},
		"Config": map[string]any{"Labels": map[string]any{}}, "HostConfig": map[string]any{}})

	other := validCreateRecord()
	other.JobID = "ZZZZZZZZZZZZZZZZZZZZZZ"
	writeJournal(t, s.StateDir, "create-"+validCreateRecord().JobID+".json", other)
	s.setJournals(s.store().journals())
	if !s.stateBroken() {
		t.Fatal("invalid create journal did not mark the state broken")
	}
	s.jobs.mu.Lock()
	known := len(s.jobs.jobIDs)
	s.jobs.mu.Unlock()
	if known != 0 {
		t.Fatalf("broken journal produced %d job IDs; the test needs an empty set", known)
	}
	if !s.LockedContainer(t.Context(), labelled) {
		t.Error("container with a job label not locked while the journal is broken")
	}
	if s.LockedContainer(t.Context(), plain) {
		t.Error("container without a job label locked while the journal is broken")
	}
	if s.LockedContainer(t.Context(), strings.Repeat("9", 64)) {
		t.Error("unknown container locked while the journal is broken")
	}
}

// TestLockedContainerInspectTimeout covers K-a: a hanging inspect ends
// after lockInspectTimeout and counts as locked (fail closed).
func TestLockedContainerInspectTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _ := newJobService(t, "")
		s.Engine = hangingEngine{e}
		s.lockJob("AAAAAAAAAAAAAAAAAAAAAA")
		start := time.Now()
		if !s.LockedContainer(t.Context(), strings.Repeat("f", 64)) {
			t.Error("hanging inspect did not lock")
		}
		if d := time.Since(start); d != lockInspectTimeout {
			t.Errorf("LockedContainer returned after %v, want %v", d, lockInspectTimeout)
		}
	})
}

// Stacks with Docker Compose share the job lock.
func TestTryJobLock(t *testing.T) {
	s := &Service{}
	release, ok := s.TryJobLock()
	if !ok {
		t.Fatal("free lock refused")
	}
	if _, ok := s.TryJobLock(); ok {
		t.Error("held lock given")
	}
	release()
	if release, ok = s.TryJobLock(); !ok {
		t.Fatal("released lock refused")
	}
	release()
}
