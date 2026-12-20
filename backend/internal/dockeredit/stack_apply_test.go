package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func readStackMeta(t *testing.T, s *Service) *stackMetadata {
	t.Helper()
	root, err := s.stacks.open(testStackName)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	meta, err := readStackMetadata(root, testStackName)
	if err != nil {
		t.Fatal(err)
	}
	return meta
}

func stackFileExists(t *testing.T, s *Service, file string) bool {
	t.Helper()
	_, err := os.Lstat(stackTestPath(s, testStackName, file))
	return err == nil
}

func openStackJournals(t *testing.T, s *Service) []*StackJournal {
	t.Helper()
	_, stacks, err := s.store().allJournals()
	if err != nil {
		t.Fatal(err)
	}
	return stacks
}

// TestStackApplyCreates covers the first deployment: network, volume, two
// services, commit with deployedServices, journal removed, locks free.
func TestStackApplyCreates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		const secret = "SECRET_VALUE_MUST_NOT_ENTER_AUDIT"
		app0 := f.def.Services["app"]
		app0.Spec.Env = []EnvVar{{"PASSWORD", secret}}
		app0.Spec.Labels = map[string]string{"example.note": secret}
		f.def.Services["app"] = app0
		jobID, ev, err := f.apply(t, f.previewNonce(t))
		if err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		st, err := f.s.StackJobStatus(f.user, jobID)
		if err != nil {
			t.Fatal(err)
		}
		if st.Outcome == nil || *st.Outcome != OutcomeApplied || st.Phase != PhaseCommitted || st.Message != msgStackApplied {
			t.Fatalf("status = %+v", st)
		}
		if _, err := f.s.StackJobStatus("bert", jobID); !isCode(err, ErrCodeNotFound) {
			t.Errorf("status for another user = %v, want not_found", err)
		}
		ev.Bound()
		for _, e := range append(f.a.evs, *ev) {
			if b, _ := json.Marshal(e); strings.Contains(string(b), secret) {
				t.Errorf("audit %s contains an env or label value", e.Operation)
			}
		}
		if v, ok := ev.Values[WarnRollbackDataCompat]; !ok || v != [2]string{"", ""} || !slices.Equal(ev.Codes, []string{"db:create", "app:create"}) ||
			ev.Values["services.app.container"][1] != "media-app-1" || ev.Values["keepBackup"][1] != "false" {
			t.Errorf("apply_start audit = %+v", ev)
		}
		for _, file := range []string{stackDeployedFile, stackMetadataFile} {
			info, err := os.Stat(stackTestPath(f.s, testStackName, file))
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("%s mode = %v, %v", file, info, err)
			}
		}
		journalDir, _ := os.ReadDir(f.s.StateDir + "/" + journalDirName)
		if len(journalDir) != 0 {
			t.Errorf("journal directory not empty: %v", journalDir)
		}
		calls := f.ae.callLog()
		want := []string{"netcreate media_default", "volcreate media_data", "create media-db-1", "start ", "create media-app-1", "start "}
		if len(calls) != len(want) {
			t.Fatalf("calls = %q", calls)
		}
		for i := range want {
			if !strings.HasPrefix(calls[i], want[i]) {
				t.Errorf("call %d = %q, want prefix %q", i, calls[i], want[i])
			}
		}
		// A2 / ST-T-30: the created containers carry exactly the system
		// labels of BuildStack and nothing from the YAML.
		app := f.ae.view(f.ae.byService(t, "app"))
		wantKeys := []string{
			"com.docker.compose.config-hash", "com.docker.compose.container-number", "com.docker.compose.oneoff",
			"com.docker.compose.project", "com.docker.compose.project.config_files", "com.docker.compose.project.working_dir",
			"com.docker.compose.service", "io.dockpit.edit.job", "io.dockpit.stack",
		}
		wantKeys = append(wantKeys, "example.note")
		slices.Sort(wantKeys)
		if got := slices.Sorted(maps.Keys(app.Config.Labels)); !slices.Equal(got, wantKeys) {
			t.Errorf("container labels = %v, want %v", got, wantKeys)
		}
		if app.Config.Labels[JobLabel] != jobID || !app.State.Running {
			t.Errorf("app container = %+v", app)
		}
		net := f.ae.nets["media_default"]
		if net == nil || net.Labels[JobLabel] != jobID || net.Labels[composeNetworkLabel] != "default" || net.Labels[dockpitStackLabel] != testStackName {
			t.Errorf("network = %+v", net)
		}
		if v := f.ae.vols["media_data"]; v == nil || v.Labels[composeVolumeLabel] != "data" || len(v.Labels) != 3 {
			t.Errorf("volume = %+v", v)
		}
		meta := readStackMeta(t, f.s)
		if meta.DeployedRevision != f.rev || meta.LastJobID != jobID || meta.LastOutcome != OutcomeApplied || len(meta.DeployedServices) != 2 {
			t.Errorf("stack.json = %+v", meta)
		}
		if stackFileExists(t, f.s, stackApplyingFile) || !stackFileExists(t, f.s, stackDeployedFile) {
			t.Error("applying.yaml left or deployed.yaml missing")
		}
		if len(openStackJournals(t, f.s)) != 0 || f.s.Locked(f.ae.byService(t, "app")) {
			t.Error("journal or lock left after applied")
		}
		if end := f.a.find("stack_apply_end"); len(end) != 1 || end[0].Outcome != OutcomeApplied || end[0].JobID != jobID {
			t.Errorf("apply_end audit = %+v", end)
		}
		if !f.s.jobs.run.TryLock() {
			t.Fatal("job lock still held")
		}
		f.s.jobs.run.Unlock()
	})
}

// deployFirst applies the fixture stack once and changes the definition
// for a second apply: db unchanged, app replaced (new env), web created on
// a new network backend with a new volume cache.
func (f *applyFixture) deployFirst(t *testing.T) (appOld string) {
	t.Helper()
	app := f.def.Services["app"]
	app.Spec.RestartPolicy = RestartPolicy{Name: "unless-stopped"}
	f.def.Services["app"] = app
	if _, st := f.run(t); *st.Outcome != OutcomeApplied {
		t.Fatalf("first apply = %+v", st)
	}
	appOld = f.ae.byService(t, "app")
	app.Spec.Env = []EnvVar{{"TZ", "UTC"}}
	f.def.Services["app"] = app
	web := stackTestService("web", "jellyfin/jellyfin:10.10", "media_backend")
	web.Spec.Mounts = []Mount{{Type: "volume", Source: "media_cache", Target: "/cache"}}
	web.DependsOn = map[string]string{"app": "service_started"}
	f.def.Services["web"] = web
	f.def.Order = []string{"db", "app", "web"}
	f.def.Networks["backend"] = StackNetwork{Name: "media_backend", Driver: "bridge"}
	f.def.Volumes["cache"] = StackVolume{Name: "media_cache", Driver: "local"}
	f.save(t, testStackYAML+"# second\n")
	f.ae.mu.Lock()
	f.ae.calls = nil
	f.ae.mu.Unlock()
	return appOld
}

// ST-T-31: a failure in any step rolls the whole stack back.
func TestStackApplyRollbackEachStep(t *testing.T) {
	for _, tt := range []struct {
		name   string
		inject func(f *applyFixture)
		step   string
		data   bool // the replaced app with a volume was already started
	}{
		{"network create", func(f *applyFixture) { f.ae.setFail("netcreate", 1) }, stackIntentNetwork, false},
		{"volume create", func(f *applyFixture) { f.ae.setFail("volcreate", 1) }, stackIntentVolume, false},
		{"disable restart", func(f *applyFixture) { f.ae.setFail("update", 1) }, intentRestart, false},
		{"stop", func(f *applyFixture) { f.ae.setFail("stop", 1) }, intentStop, false},
		{"rename", func(f *applyFixture) { f.ae.setFail("rename", 1) }, intentRename, false},
		{"create", func(f *applyFixture) { f.ae.setFail("create", 1) }, intentCreate, false},
		{"start", func(f *applyFixture) { f.ae.setFail("start", 1) }, intentStart, false},
		{"app exits", func(f *applyFixture) {
			f.s.jobs.crash = func(point string) bool {
				if point == "phase:app:"+PhaseNewStarted {
					f.ae.exit(f.ae.byServiceNew("app"))
				}
				return false
			}
		}, intentVerify, true},
		{"web not ready", func(f *applyFixture) { f.ae.unhealthy["web"] = true }, intentVerify, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				appOld := f.deployFirst(t)
				dbID := f.ae.byService(t, "db")
				deployedBefore := readStackMeta(t, f.s)
				tt.inject(f)
				_, st := f.run(t)
				if st.Outcome == nil || *st.Outcome != OutcomeRolledBack || st.Step != tt.step {
					t.Fatalf("status = %+v, want rolled_back at %s", st, tt.step)
				}
				if wantMsg := map[bool]string{false: msgStackRolledBack, true: msgStackRolledBackData}[tt.data]; st.Message != wantMsg {
					t.Errorf("message = %q, want %q", st.Message, wantMsg)
				}
				old := f.ae.view(appOld)
				if old == nil || old.Name != "/media-app-1" || old.HostConfig.RestartPolicy.Name != "unless-stopped" || !old.State.Running {
					t.Errorf("old app not restored: %+v", old)
				}
				if f.ae.byService(t, "app") != appOld || f.ae.byService(t, "web") != "" || f.ae.byService(t, "db") != dbID {
					t.Error("new containers left or db touched")
				}
				if _, ok := f.ae.nets["media_backend"]; ok {
					t.Error("job network not removed")
				}
				if _, ok := f.ae.nets["media_default"]; !ok {
					t.Error("existing project network removed")
				}
				if tt.step != stackIntentNetwork && tt.step != stackIntentVolume {
					if _, ok := f.ae.vols["media_cache"]; !ok || !slices.Contains(st.Notes, noteVolumesKept) {
						t.Errorf("created volume removed or not noted: %v", st.Notes)
					}
				}
				for _, c := range f.ae.callLog() {
					if strings.HasPrefix(c, "remove "+appOld) || strings.HasPrefix(c, "remove "+dbID) {
						t.Errorf("old container removed: %s", c)
					}
				}
				after := readStackMeta(t, f.s)
				if after.DeployedRevision != deployedBefore.DeployedRevision || after.LastJobID != deployedBefore.LastJobID {
					t.Errorf("stack.json changed by a rolled back job: %+v", after)
				}
				if stackFileExists(t, f.s, stackApplyingFile) || len(openStackJournals(t, f.s)) != 0 || f.s.Locked(appOld) {
					t.Error("applying.yaml, journal or lock left")
				}
				if end := f.a.find("stack_apply_end"); len(end) != 2 || end[1].Outcome != OutcomeRolledBack {
					t.Errorf("apply_end = %+v", end)
				}
			})
		})
	}
}

// A1, ST-T-29, ST-T-61, §6.2: apply rebuilds the plan from the draft and
// fresh Docker and host state under stacks.mu; any difference to the
// previewed digest is a defined error and changes nothing.
func TestStackApplyRecheck(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(t *testing.T, f *applyFixture)
		code string
	}{
		{"draft saved after preview", func(t *testing.T, f *applyFixture) { f.save(t, testStackYAML+"# changed\n") }, ErrCodeStackRevision},
		{"draft file tampered", func(t *testing.T, f *applyFixture) {
			writeStackFixture(t, stackTestPath(f.s, testStackName, stackDraftFile), testStackYAML+"# tampered\n")
		}, ErrCodeStackStorage},
		{"tag points to another image", func(_ *testing.T, f *applyFixture) {
			f.ae.images["jellyfin/jellyfin:10.10"] = f.ae.images["jellyfin/jellyfin:10.11"]
		}, ErrCodeConflict},
		{"volume created meanwhile", func(_ *testing.T, f *applyFixture) {
			f.ae.vols["media_data"] = &VolumeInfo{Name: "media_data", Driver: "local", Labels: map[string]string{
				composeProjectLabel: testStackName, composeVolumeLabel: "data", dockpitStackLabel: testStackName}}
		}, ErrCodeConflict},
		{"host route added", func(_ *testing.T, f *applyFixture) { f.addHostRoute("10.200.0.0/16") }, ErrCodeConflict},
		// The preview saw /srv on 8:17; apply reads mountinfo again and
		// never reuses the previewed bind identities (A1).
		{"bind identity changed", func(t *testing.T, f *applyFixture) {
			host := append(slices.Clone(baseHost[:5]), "6 1 8:99 / /srv rw - ext4 /dev/sdx1 rw", baseHost[6])
			f.h.fakeHost.table = mustTable(t, host...)
		}, ErrCodeConflict},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				app := f.def.Services["app"]
				app.Spec.Mounts = append(app.Spec.Mounts, Mount{Type: "bind", Source: "/srv/media", Target: "/media", ReadOnly: true})
				f.def.Services["app"] = app
				nonce := f.previewNonce(t)
				tt.edit(t, f)
				_, _, err := f.apply(t, nonce)
				if code, _ := stackErrCode(err); code != tt.code {
					t.Fatalf("apply = %v, want %s", err, tt.code)
				}
				if calls := f.ae.callLog(); len(calls) != 0 {
					t.Errorf("Docker writes after a failed check: %q", calls)
				}
				if stackFileExists(t, f.s, stackApplyingFile) || len(openStackJournals(t, f.s)) != 0 {
					t.Error("applying.yaml or journal written")
				}
				if tt.code == ErrCodeStackStorage && !f.s.stacks.broken[testStackName] {
					t.Error("tampered stack not marked broken")
				}
				if _, _, err := f.apply(t, nonce); !isCode(err, ErrCodeDenied) {
					t.Errorf("nonce reuse = %v, want denied", err)
				}
				if !f.s.jobs.run.TryLock() {
					t.Fatal("job lock held after a failed check")
				}
				f.s.jobs.run.Unlock()
			})
		})
	}
}

// ST-T-28: only a stack nonce of the same user, grant and stack with the
// byte-exact name authorizes apply.
func TestStackApplyNonce(t *testing.T) {
	f := newApplyFixture(t)
	nonce := f.previewNonce(t)
	ev := &AuditEvent{}
	other := sha256Grant("other")
	for _, tt := range []struct {
		name  string
		user  string
		grant [32]byte
		req   ApplyRequest
	}{
		{"wrong name", f.user, testGrant, ApplyRequest{ConfirmNonce: nonce, ConfirmName: "Media"}},
	} {
		if _, err := f.s.ApplyStack(t.Context(), tt.user, tt.grant, testStackName, &tt.req, ev); !isCode(err, ErrCodeDenied) {
			t.Errorf("%s: apply = %v, want denied", tt.name, err)
		}
	}
	// The nonce is used up by the failed attempt.
	if _, _, err := f.apply(t, nonce); !isCode(err, ErrCodeDenied) {
		t.Errorf("reuse = %v, want denied", err)
	}
	nonce = f.previewNonce(t)
	if _, err := f.s.ApplyStack(t.Context(), f.user, other, testStackName, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: testStackName}, ev); !isCode(err, ErrCodeDenied) {
		t.Errorf("other grant = %v, want denied", err)
	}
	nonce = f.previewNonce(t)
	if _, err := f.s.ApplyStack(t.Context(), "bert", testGrant, testStackName, &ApplyRequest{ConfirmNonce: nonce, ConfirmName: testStackName}, ev); !isCode(err, ErrCodeDenied) {
		t.Errorf("other user = %v, want denied", err)
	}
	// An edit, create or discard nonce never authorizes a stack apply.
	for _, kind := range []string{KindEdit, KindCreate, KindStackDiscard} {
		n, _, err := f.s.Nonces.Issue(&Plan{Kind: kind, User: f.user, GrantHash: testGrant, ContainerID: testStackName, Name: testStackName, Revision: f.rev}, f.s.now())
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.apply(t, n); !isCode(err, ErrCodeDenied) {
			t.Errorf("%s nonce = %v, want denied", kind, err)
		}
	}
	if calls := f.ae.callLog(); len(calls) != 0 {
		t.Errorf("Docker writes: %q", calls)
	}
}

// ST-T-71 (SA-8.1): with all parse slots taken apply answers rate_limited
// and keeps the nonce; job and recovery never parse.
func TestStackApplyParseSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		nonce := f.previewNonce(t)
		f.busy = true
		if _, _, err := f.apply(t, nonce); !isCode(err, ErrCodeRateLimited) {
			t.Fatalf("apply with busy slots = %v, want rate_limited", err)
		}
		f.busy = false
		before := f.parses.Load()
		if _, _, err := f.apply(t, nonce); err != nil {
			t.Fatalf("apply with the kept nonce = %v", err)
		}
		afterCheck := f.parses.Load()
		f.s.Wait()
		if afterCheck != before+1 || f.parses.Load() != afterCheck {
			t.Errorf("parses: check %d -> %d, job end %d; want exactly one, in the check", before, afterCheck, f.parses.Load())
		}
	})
}

func sha256Grant(s string) [32]byte { return sha256.Sum256([]byte(s)) }

// assertStackConsistent checks the end state after a job or recovery:
// either fully applied with the second revision or fully rolled back.
func (f *applyFixture) assertConsistent(t *testing.T, s *Service, appOld, deployedRev string) (applied bool) {
	t.Helper()
	meta := readStackMeta(t, s)
	applied = meta.DeployedRevision == f.rev
	if !applied && meta.DeployedRevision != deployedRev {
		t.Fatalf("deployedRevision = %s, want %s or %s", meta.DeployedRevision, deployedRev, f.rev)
	}
	if stackFileExists(t, s, stackApplyingFile) || len(openStackJournals(t, s)) != 0 {
		t.Error("applying.yaml or journal left")
	}
	web := f.ae.byService(t, "web")
	app := f.ae.byService(t, "app")
	_, backend := f.ae.nets["media_backend"]
	if applied {
		if web == "" || app == "" || app == appOld || !backend || f.ae.view(app) == nil || !f.ae.view(app).State.Running {
			t.Errorf("applied but services incomplete: web=%q app=%q backend=%v", web, app, backend)
		}
		return applied
	}
	old := f.ae.view(appOld)
	if web != "" || app != appOld || backend || old == nil || old.Name != "/media-app-1" || !old.State.Running ||
		old.HostConfig.RestartPolicy.Name != "unless-stopped" {
		t.Errorf("rolled back but state differs: web=%q app=%q backend=%v old=%+v", web, app, backend, old)
	}
	return applied
}

// ST-T-32: a crash after every journal write ends, after a restart and
// recovery, in a deterministic state; committing finishes as applied.
func TestStackApplyCrashRecovery(t *testing.T) {
	var points []string
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		f.deployFirst(t)
		f.s.jobs.crash = func(point string) bool {
			points = append(points, point)
			return false
		}
		if _, st := f.run(t); *st.Outcome != OutcomeApplied {
			t.Fatalf("recording run = %+v", st)
		}
	})
	if len(points) < 15 {
		t.Fatalf("too few crash points: %q", points)
	}
	for _, point := range points {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				appOld := f.deployFirst(t)
				deployed := readStackMeta(t, f.s).DeployedRevision
				f.s.jobs.crash = func(p string) bool { return p == point }
				if _, _, err := f.apply(t, f.previewNonce(t)); err != nil {
					t.Fatal(err)
				}
				f.s.Wait()
				if len(openStackJournals(t, f.s)) != 1 {
					t.Fatal("crashed job left no journal")
				}
				s2 := f.restart(t)
				if !s2.Locked(appOld) {
					t.Error("open stack journal does not lock the old container after restart")
				}
				s2.recoverAll(t.Context())
				applied := f.assertConsistent(t, s2, appOld, deployed)
				committing := strings.HasPrefix(point, "stack:before_deployed") || strings.HasPrefix(point, "stack:after_deployed")
				if committing != applied {
					t.Errorf("applied = %v, want %v", applied, committing)
				}
				rec := f.a.find("recover")
				if len(rec) != 1 || rec[0].Kind != KindStack || rec[0].User != "system" || rec[0].TriggerUser != "anna" {
					t.Errorf("recover audit = %+v", rec)
				}
				if s2.stateBroken() || s2.Locked(appOld) {
					t.Error("state still blocked after recovery")
				}
			})
		})
	}
}

// replaceStackDir renames the stack directory away and creates a new one
// with the same name and an own stack.json, like an attacker or an admin
// would (ST-39).
func replaceStackDir(t *testing.T, s *Service) {
	t.Helper()
	dir := stackTestPath(s, testStackName, "")
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

// ST-T-68b (SA-19, ST-39): a stack directory replaced during the job is
// never written; before the commit the job rolls back, afterwards it stops.
// Either way the result is rollback_failed with stack_storage_invalid and
// the journal stays.
func TestStackApplyDirectoryReplaced(t *testing.T) {
	for _, tt := range []struct {
		point      string
		rolledBack bool
	}{
		{"stack:before_commit", true},
		{"stack:after_deployed", false},
	} {
		t.Run(tt.point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				appOld := f.deployFirst(t)
				f.s.jobs.crash = func(p string) bool {
					if p == tt.point {
						replaceStackDir(t, f.s)
					}
					return false
				}
				_, st := f.run(t)
				if st.Outcome == nil || *st.Outcome != OutcomeRollbackFailed || st.Code != ErrCodeStackStorage {
					t.Fatalf("status = %+v", st)
				}
				entries, err := os.ReadDir(stackTestPath(f.s, testStackName, ""))
				if err != nil || len(entries) != 0 {
					t.Errorf("new stack directory was written: %v %v", entries, err)
				}
				if js := openStackJournals(t, f.s); len(js) != 1 || js[0].Outcome != OutcomeRollbackFailed || js[0].Code != ErrCodeStackStorage {
					t.Errorf("journal = %+v", js)
				}
				if f.s.jobs.run.TryLock() {
					f.s.jobs.run.Unlock()
				}
				f.s.jobs.mu.Lock()
				open := f.s.jobs.open
				f.s.jobs.mu.Unlock()
				if open == 0 {
					t.Error("open journal not counted: other jobs would start")
				}
				if tt.rolledBack {
					if f.ae.byService(t, "app") != appOld || f.ae.byService(t, "web") != "" {
						t.Error("Docker changes not rolled back before the commit")
					}
				} else if f.ae.byService(t, "web") == "" {
					t.Error("committed services were touched after the commit started")
				}
				moved := stackTestPath(f.s, testStackName, "")
				moved = strings.TrimSuffix(moved, "/") + "-moved"
				if _, err := os.Stat(moved + "/" + stackDeployedFile); err != nil {
					t.Errorf("deployed.yaml in the original directory: %v", err)
				}
			})
		})
	}
}

// ST-T-64 (SA-12 c): a crash between the rename to deployed.yaml and the
// stack.json write is finished from the journal; a deployed.yaml with
// another revision makes the stack broken and writes nothing.
func TestStackApplyRecoverCommit(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := newApplyFixture(t)
			f.deployFirst(t)
			f.s.jobs.crash = func(p string) bool { return p == "stack:after_deployed" }
			jobID, _, err := f.apply(t, f.previewNonce(t))
			if err != nil {
				t.Fatal(err)
			}
			f.s.Wait()
			if wrong {
				writeStackFixture(t, stackTestPath(f.s, testStackName, stackDeployedFile), "services: {}\n")
			}
			before, _ := os.ReadFile(stackTestPath(f.s, testStackName, stackMetadataFile))
			s2 := f.restart(t)
			s2.recoverAll(t.Context())
			after, _ := os.ReadFile(stackTestPath(f.s, testStackName, stackMetadataFile))
			if wrong {
				if string(after) != string(before) || len(openStackJournals(t, s2)) != 1 || !s2.stacks.broken[testStackName] {
					t.Error("wrong deployed.yaml: stack.json written, journal dropped or stack not broken")
				}
				if rec := f.a.find("recover"); len(rec) != 1 || rec[0].Outcome != OutcomeRollbackFailed {
					t.Errorf("recover audit = %+v", rec)
				}
				return
			}
			meta := readStackMeta(t, s2)
			if meta.DeployedRevision != f.rev || meta.LastJobID != jobID || meta.DeployedBy != "anna" || len(meta.DeployedServices) != 3 {
				t.Errorf("stack.json after recovery = %+v", meta)
			}
			if len(openStackJournals(t, s2)) != 0 {
				t.Error("journal left after recovered commit")
			}
		})
	}
}

// ST-T-62 (SA-12 a): a network created before its ID reached the journal
// is found by name, job and project label; two matches remove nothing.
func TestStackApplyRecoverNetworkWithoutID(t *testing.T) {
	for _, twice := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := newApplyFixture(t)
			f.s.jobs.crash = func(p string) bool { return p == "call:"+stackIntentNetwork }
			jobID, _, err := f.apply(t, f.previewNonce(t))
			if err != nil {
				t.Fatal(err)
			}
			f.s.Wait()
			if js := openStackJournals(t, f.s); len(js) != 1 || js[0].NetworksCreated[0].ID != "" {
				t.Fatalf("journal = %+v", js)
			}
			if twice {
				dup := *f.ae.nets["media_default"]
				dup.ID = strings.Repeat("f", 64)
				f.ae.nets["media_default-dup"] = &dup
			}
			s2 := f.restart(t)
			s2.recoverAll(t.Context())
			removes := 0
			for _, c := range f.ae.callLog() {
				if strings.HasPrefix(c, "netremove ") {
					removes++
				}
			}
			if twice {
				if removes != 0 || len(openStackJournals(t, s2)) != 1 {
					t.Errorf("two matches: %d removals, journal %v", removes, openStackJournals(t, s2))
				}
				if rec := f.a.find("recover"); len(rec) != 1 || rec[0].Outcome != OutcomeRollbackFailed || rec[0].JobID != jobID {
					t.Errorf("recover audit = %+v", rec)
				}
				return
			}
			if _, ok := f.ae.nets["media_default"]; ok || removes != 1 {
				t.Errorf("network not removed by ID: %d removals", removes)
			}
		})
	}
}

// ST-T-33, ST-T-63 (SA-12 b, ST-29): DELETE /networks only by full ID after
// an inspect that shows this job's label and no container.
func TestRemoveJobNetwork(t *testing.T) {
	f := newApplyFixture(t)
	jobID := strings.Repeat("J", 22)
	id := strings.Repeat("1", 64)
	put := func(labels map[string]string, containers map[string]json.RawMessage) {
		f.ae.nets["media_default"] = &StackNetworkInfo{ID: id, Name: "media_default", Driver: "bridge", Labels: labels, Containers: containers}
	}
	own := map[string]string{JobLabel: jobID, composeProjectLabel: testStackName}
	for _, tt := range []struct {
		name       string
		ref        string
		labels     map[string]string
		containers map[string]json.RawMessage
		note       string
		err        bool
		removed    bool
	}{
		{"by name", "media_default", own, nil, "", true, false},
		{"short id", id[:12], own, nil, "", true, false},
		{"foreign job label", id, map[string]string{JobLabel: "other", composeProjectLabel: testStackName}, nil, noteNetworkKept, false, false},
		{"without job label", id, map[string]string{composeProjectLabel: testStackName}, nil, noteNetworkKept, false, false},
		{"other project", id, map[string]string{JobLabel: jobID, composeProjectLabel: "other"}, nil, noteNetworkKept, false, false},
		{"container attached", id, own, map[string]json.RawMessage{strings.Repeat("9", 64): json.RawMessage(`{}`)}, noteNetworkKept, false, false},
		{"own and empty", id, own, nil, "", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			put(tt.labels, tt.containers)
			f.ae.mu.Lock()
			f.ae.calls = nil
			f.ae.mu.Unlock()
			note, err := f.s.removeJobNetwork(t.Context(), jobID, testStackName, tt.ref, false)
			if (err != nil) != tt.err || note != tt.note {
				t.Errorf("removeJobNetwork(%q) = (%q, %v), want note %q, error %v", tt.ref, note, err, tt.note, tt.err)
			}
			_, exists := f.ae.nets["media_default"]
			if exists == tt.removed || len(f.ae.callLog()) != map[bool]int{false: 0, true: 1}[tt.removed] {
				t.Errorf("removed = %v, calls %q", !exists, f.ae.callLog())
			}
		})
	}
	// The HTTP engine refuses names and short IDs before building a request.
	for _, ref := range []string{"media_default", id[:12], "../" + id} {
		if err := (&HTTPEngine{}).NetworkRemove(t.Context(), ref); err == nil {
			t.Errorf("HTTPEngine.NetworkRemove(%q) accepted", ref)
		}
	}
}

// ST-T-70 (SA-1.2), ST-T-56: a subnet Docker assigns is checked after the
// create; a violation removes the network at once and rolls back. A host
// route that appears between the apply check and the create stops the job
// before the create.
func TestStackApplyNetworkChecks(t *testing.T) {
	for _, tt := range []struct {
		name   string
		assign []string
		setup  func(f *applyFixture)
		code   string
		create bool
	}{
		{"cgnat subnet", []string{"100.64.0.0/24"}, nil, CodeNetworkNotPrivate, true},
		{"host prefix", []string{"192.168.178.0/24"}, nil, CodeNetworkHostOverlap, true},
		{"subnet of an existing network", []string{"172.20.0.0/16"}, func(f *applyFixture) {
			f.ae.networkList = []StackNetworkInfo{{ID: strings.Repeat("2", 64), Name: "other", Driver: "bridge"}}
			f.ae.networkList[0].IPAM.Config = []IPAMPool{{Subnet: "172.20.0.0/16"}}
		}, CodeNetworkSubnetOverlap, true},
		{"route added before create", nil, func(f *applyFixture) {
			f.s.jobs.crash = func(p string) bool {
				if p == "phase:"+StackPhaseNetworks {
					f.addHostRoute("10.50.0.0/16")
				}
				return false
			}
			n := f.def.Networks["default"]
			n.IPAM = []StackIPAM{{Subnet: netipPrefix("10.50.1.0/24")}}
			f.def.Networks["default"] = n
		}, CodeNetworkHostOverlap, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				f.ae.assign = tt.assign
				if tt.setup != nil {
					tt.setup(f)
				}
				_, st := f.run(t)
				if st.Outcome == nil || *st.Outcome != OutcomeRolledBack || st.Code != tt.code {
					t.Fatalf("status = %+v, want rolled_back with %s", st, tt.code)
				}
				created := slices.ContainsFunc(f.ae.callLog(), func(c string) bool { return strings.HasPrefix(c, "netcreate ") })
				if created != tt.create {
					t.Errorf("network created = %v, want %v", created, tt.create)
				}
				if len(f.ae.nets) != 0 || f.ae.byService(t, "db") != "" {
					t.Errorf("network or container left: %v", f.ae.nets)
				}
			})
		})
	}
}

// N2: a reserved label declared on a project network or volume that
// already carries it is rejected, never exempt; nothing is written.
func TestStackApplyReservedLabelExisting(t *testing.T) {
	for _, kind := range []string{"network", "volume"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				if _, st := f.run(t); *st.Outcome != OutcomeApplied {
					t.Fatalf("first apply = %+v", st)
				}
				reserved := map[string]string{"io.dockpit.owner": "x"}
				if kind == "network" {
					n := f.def.Networks["default"]
					n.Labels = reserved
					f.def.Networks["default"] = n
					f.ae.nets["media_default"].Labels["io.dockpit.owner"] = "x"
				} else {
					v := f.def.Volumes["data"]
					v.Labels = reserved
					f.def.Volumes["data"] = v
					f.ae.vols["media_data"].Labels["io.dockpit.owner"] = "x"
				}
				f.save(t, testStackYAML+"# labels\n")
				f.ae.mu.Lock()
				f.ae.calls = nil
				f.ae.mu.Unlock()
				_, err := f.preview(t)
				code, failure := stackErrCode(err)
				if code == "" || failure == nil || !slices.Contains(findingCodes(failure.Findings), CodeLabelReserved) {
					t.Fatalf("preview = %v %+v, want label_reserved", err, failure)
				}
				if calls := f.ae.callLog(); len(calls) != 0 {
					t.Errorf("Docker writes: %q", calls)
				}
			})
		})
	}
}

// ST-T-36, SA-10.2: a service_healthy target that never becomes healthy
// rolls back after waitSeconds of the target, not after its start_period;
// the status names the target.
func TestStackApplyHealthyDependency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		db := f.def.Services["db"]
		db.Spec.Healthcheck = &Healthcheck{Test: []string{"CMD", "true"}, IntervalNs: int64(5 * time.Second), StartPeriodNs: int64(10 * time.Minute)}
		f.def.Services["db"] = db
		app := f.def.Services["app"]
		app.DependsOn = map[string]string{"db": "service_healthy"}
		f.def.Services["app"] = app
		res, err := f.preview(t)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(res.Services, func(s StackServicePreview) bool { return s.Service == "app" }); i < 0 ||
			!slices.Contains(res.Services[i].Warnings, WarnHealthStartPeriod) {
			t.Errorf("preview warnings = %+v", res.Services)
		}
		f.ae.unhealthy["db"] = true
		start := time.Now()
		jobID, _, err := f.apply(t, res.ConfirmNonce)
		if err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		st, _ := f.s.StackJobStatus(f.user, jobID)
		if took := time.Since(start); took > 2*time.Minute {
			t.Errorf("rollback after %v, want about waitSeconds", took)
		}
		if *st.Outcome != OutcomeRolledBack || st.CurrentService != "db" || st.Step != intentVerify {
			t.Errorf("status = %+v", st)
		}
		if f.ae.byService(t, "app") != "" || f.ae.byService(t, "db") != "" {
			t.Error("containers left")
		}
	})
}

// ST-T-60 (SA-10, SA-10.1): an exhausted rollback budget ends with
// rollback_failed and keeps the journal; the next run removes without force.
func TestStackApplyRollbackBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		appOld := f.deployFirst(t)
		f.ae.setFail("start", 1) // app's new container
		f.s.jobs.stackRollbackBudget = time.Second
		f.s.jobs.crash = func(p string) bool {
			if p == "phase:"+PhaseRollingBack {
				time.Sleep(2 * time.Second) // fake clock: the rollback budget is used up
			}
			return false
		}
		_, st := f.run(t)
		if *st.Outcome != OutcomeRollbackFailed || st.Message != msgStackRollbackFailed {
			t.Fatalf("status = %+v", st)
		}
		if js := openStackJournals(t, f.s); len(js) != 1 || js[0].Outcome != OutcomeRollbackFailed {
			t.Fatalf("journal = %+v", js)
		}
		f.ae.mu.Lock()
		f.ae.calls = nil
		f.ae.mu.Unlock()
		s2 := f.restart(t)
		s2.jobs.crash = nil
		s2.recoverAll(t.Context())
		for _, c := range f.ae.callLog() {
			if strings.HasPrefix(c, "remove ") && strings.HasSuffix(c, "force=true") {
				t.Errorf("retry after rollback_failed with force: %s", c)
			}
		}
		f.assertConsistent(t, s2, appOld, readStackMeta(t, s2).DeployedRevision)
	})
}

// ST-T-60 (SA-10, §11.8): after SIGTERM the running call ends, no new step
// starts, the journal stays as interrupted; the next start rolls back. A
// recovery that is interrupted starts no step either.
func TestStackApplyInterrupted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		appOld := f.deployFirst(t)
		deployed := readStackMeta(t, f.s).DeployedRevision
		f.s.jobs.crash = func(p string) bool {
			if p == "call:app:"+intentCreate {
				f.s.Interrupt()
			}
			return false
		}
		jobID, st := f.run(t)
		if *st.Outcome != OutcomeInterrupted || st.Message != msgStackInterrupted {
			t.Fatalf("status = %+v", st)
		}
		js := openStackJournals(t, f.s)
		if len(js) != 1 || js[0].Outcome != OutcomeInterrupted || js[0].Services[1].Phase != PhaseNewCreated {
			t.Fatalf("journal = %+v", js)
		}
		calls := f.ae.callLog()
		if last := calls[len(calls)-1]; !strings.HasPrefix(last, "create media-app-1") {
			t.Errorf("call after the interruption: %q", calls)
		}
		if end := f.a.find("stack_apply_end"); end[len(end)-1].Outcome != OutcomeInterrupted || end[len(end)-1].JobID != jobID {
			t.Errorf("apply_end = %+v", end)
		}
		if !f.s.WaitStackJobs(t.Context()) {
			t.Error("WaitStackJobs did not return")
		}
		// A recovery interrupted before its first step changes nothing.
		s2 := f.restart(t)
		s2.Interrupt()
		f.ae.mu.Lock()
		f.ae.calls = nil
		f.ae.mu.Unlock()
		s2.recoverAll(t.Context())
		if calls := f.ae.callLog(); len(calls) != 0 || len(openStackJournals(t, s2)) != 1 {
			t.Errorf("interrupted recovery: calls %q", calls)
		}
		s3 := f.restart(t)
		s3.recoverAll(t.Context())
		f.assertConsistent(t, s3, appOld, deployed)
	})
}

// ST-T-35, ST-T-61: during a stack job edit apply and other jobs are busy,
// the service containers are locked, save is allowed and its draft
// survives the commit's read-modify-write.
func TestStackApplyLocksAndSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		appOld := f.deployFirst(t)
		applying := ""
		var saved string
		f.s.jobs.crash = func(p string) bool {
			switch p {
			case "phase:app:" + PhaseNewCreated:
				if f.s.jobs.run.TryLock() {
					t.Error("job lock free during the stack job")
					f.s.jobs.run.Unlock()
				}
				if !f.s.LockedContainer(t.Context(), appOld) || !f.s.LockedContainer(t.Context(), f.ae.byServiceNew("app")) {
					t.Error("stack containers not locked")
				}
				data, _ := os.ReadFile(stackTestPath(f.s, testStackName, stackApplyingFile))
				applying = string(data)
			case "stack:before_deployed":
				rev, _, err := f.s.SaveStack(t.Context(), "bert", testStackName, &StackSaveRequest{YAML: testStackYAML + "# during job\n", BaseRevision: f.rev})
				if err != nil {
					t.Errorf("save during job: %v", err)
				}
				saved = rev
			}
			return false
		}
		_, st := f.run(t)
		if *st.Outcome != OutcomeApplied {
			t.Fatalf("status = %+v", st)
		}
		if applying != testStackYAML+"# second\n" {
			t.Errorf("applying.yaml = %q", applying)
		}
		meta := readStackMeta(t, f.s)
		if meta.DraftRevision != saved || meta.DraftSavedBy != "bert" || meta.DeployedRevision != f.rev {
			t.Errorf("stack.json after commit = %+v, want draft %s and deployed %s", meta, saved, f.rev)
		}
		deployed, _ := os.ReadFile(stackTestPath(f.s, testStackName, stackDeployedFile))
		if string(deployed) != applying {
			t.Error("deployed.yaml is not the applied buffer")
		}
		if f.ae.view(appOld) != nil || !slices.Contains(f.ae.callLog(), "remove "+appOld+" force=false") {
			t.Errorf("backup not removed with force=false: %q", f.ae.callLog())
		}
		if list, _ := f.s.store().backups(); len(list) != 0 {
			t.Errorf("backup list = %+v", list)
		}
	})
}

// The busy job lock refuses a stack apply (cleanup or another job running)
// without consuming more than the nonce.
func TestStackApplyBusy(t *testing.T) {
	f := newApplyFixture(t)
	nonce := f.previewNonce(t)
	f.s.jobs.run.Lock()
	_, _, err := f.apply(t, nonce)
	f.s.jobs.run.Unlock()
	if !isCode(err, ErrCodeBusy) {
		t.Errorf("apply while the job lock is held = %v, want busy", err)
	}
	f.s.jobs.mu.Lock()
	f.s.jobs.open = 1
	f.s.jobs.mu.Unlock()
	if _, _, err := f.apply(t, f.previewNonce(t)); !isCode(err, ErrCodeBusy) {
		t.Errorf("apply with an open journal = %v, want busy", err)
	}
}

// §11.4: a stopped service the job started is stopped again by the
// rollback; on success it runs.
func TestStackApplyStartAction(t *testing.T) {
	for _, fail := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := newApplyFixture(t)
			if _, st := f.run(t); *st.Outcome != OutcomeApplied {
				t.Fatal("first apply failed")
			}
			db := f.ae.byService(t, "db")
			if err := f.ae.ContainerStop(t.Context(), db, 10); err != nil {
				t.Fatal(err)
			}
			app := f.def.Services["app"]
			app.Spec.Env = []EnvVar{{"TZ", "UTC"}}
			f.def.Services["app"] = app
			f.save(t, testStackYAML+"# start\n")
			if fail {
				f.ae.setFail("create", 1)
			}
			_, st := f.run(t)
			if st.Services[0].Action != StackActionStart {
				t.Fatalf("db action = %+v", st.Services)
			}
			running := f.ae.view(db).State.Running
			if fail && (*st.Outcome != OutcomeRolledBack || running) {
				t.Errorf("rollback: outcome %s, db running %v", *st.Outcome, running)
			}
			if !fail && (*st.Outcome != OutcomeApplied || !running) {
				t.Errorf("apply: outcome %s, db running %v", *st.Outcome, running)
			}
		})
	}
}

// U7: with keepBackup the replaced container stays and is listed for the
// cleanup.
func TestStackApplyKeepBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		appOld := f.deployFirst(t)
		res, err := f.s.PreviewStack(t.Context(), f.user, testGrant, testStackName, &StackPreviewRequest{Revision: f.rev, WaitSeconds: 30, KeepBackup: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.apply(t, res.ConfirmNonce); err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		old := f.ae.view(appOld)
		list, _ := f.s.store().backups()
		if old == nil || !strings.HasPrefix(old.Name, "/media-app-1-dockpit-bak-") || len(list) != 1 || list[0].BackupID != appOld {
			t.Errorf("backup = %+v, list %+v", old, list)
		}
	})
}

// D4-1: apply_start lists every changed path, sensitive ones included,
// but never a label or env value; apply_end names old and new container
// per service and the subnets Docker assigned.
func TestStackApplyAuditPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const secret = "SECRET_LABEL_VALUE"
		f := newApplyFixture(t)
		appOld := f.deployFirst(t)
		app := f.def.Services["app"]
		app.Spec.Labels = map[string]string{"example.note": secret}
		f.def.Services["app"] = app
		f.save(t, testStackYAML+"# label\n")
		jobID, ev, err := f.apply(t, f.previewNonce(t))
		if err != nil {
			t.Fatal(err)
		}
		f.s.Wait()
		ev.Bound()
		if !slices.Contains(ev.Paths, "services.app.labels.example.note") || !slices.Contains(ev.Paths, "services.app.env.TZ") {
			t.Errorf("apply_start paths = %v", ev.Paths)
		}
		end := f.a.find("stack_apply_end")
		last := end[len(end)-1]
		last.Bound()
		appNew := f.ae.byService(t, "app")
		if last.JobID != jobID || last.Values["services.app.container"] != [2]string{appOld, appNew} ||
			last.Values["services.web.container"] != [2]string{"", f.ae.byService(t, "web")} {
			t.Errorf("apply_end containers = %v", last.Values)
		}
		if subnets := last.Values["networks.media_backend"][1]; subnets == "" || subnets != f.ae.nets["media_backend"].IPAM.Config[0].Subnet {
			t.Errorf("apply_end subnets = %q", subnets)
		}
		for _, e := range append(f.a.evs, *ev) {
			if b, _ := json.Marshal(e); strings.Contains(string(b), secret) {
				t.Errorf("audit %s contains the label value", e.Operation)
			}
		}
	})
}

// D4-2: after Interrupt (SIGTERM) apply answers busy, keeps the nonce and
// starts no job.
func TestStackApplyAfterInterrupt(t *testing.T) {
	f := newApplyFixture(t)
	nonce := f.previewNonce(t)
	f.s.Interrupt()
	if _, _, err := f.apply(t, nonce); !isCode(err, ErrCodeBusy) {
		t.Fatalf("apply after Interrupt = %v, want busy", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if !f.s.WaitStackJobs(ctx) || len(openStackJournals(t, f.s)) != 0 || len(f.ae.callLog()) != 0 {
		t.Error("a job started after Interrupt")
	}
	if _, err := f.s.Nonces.Take(nonce, f.user, testGrant, KindStack, testStackName, f.s.now()); err != nil {
		t.Errorf("nonce consumed by the refused apply: %v", err)
	}
}

// D4-4: after networks/create the network must match the request exactly;
// otherwise it is removed at once and the job rolls back.
func TestStackApplyCreatedNetworkMismatch(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(n *StackNetworkInfo)
	}{
		{"compose network label", func(n *StackNetworkInfo) { n.Labels[composeNetworkLabel] = "other" }},
		{"extra label", func(n *StackNetworkInfo) { n.Labels["x"] = "y" }},
		{"internal", func(n *StackNetworkInfo) { n.Internal = true }},
		{"option", func(n *StackNetworkInfo) {
			n.Options = map[string]string{"com.docker.network.bridge.enable_ip_masquerade": "false"}
		}},
		{"foreign bridge name", func(n *StackNetworkInfo) { n.Options = map[string]string{bridgeNameOption: "docker0"} }},
		{"gateway outside", func(n *StackNetworkInfo) { n.IPAM.Config[0].Gateway = "10.98.0.1" }},
		{"declared gateway changed", func(n *StackNetworkInfo) { n.IPAM.Config[0].Gateway = "10.50.1.2" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				n := f.def.Networks["default"]
				n.IPAM = []StackIPAM{{Subnet: netipPrefix("10.50.1.0/24"), Gateway: netipPrefix("10.50.1.1/32").Addr()}}
				f.def.Networks["default"] = n
				f.ae.onNetCreated = tt.edit
				_, st := f.run(t)
				if *st.Outcome != OutcomeRolledBack || st.Code != CodeNetworkConfigChanged {
					t.Fatalf("status = %+v", st)
				}
				if len(f.ae.nets) != 0 {
					t.Error("mismatching network not removed")
				}
			})
		})
	}
	// Docker's own bridge name for the network is accepted.
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		f.ae.onNetCreated = func(n *StackNetworkInfo) { n.Options = map[string]string{bridgeNameOption: "br-" + n.ID[:12]} }
		if _, st := f.run(t); *st.Outcome != OutcomeApplied {
			t.Errorf("own bridge name: status = %+v", st)
		}
	})
}

// D4-8: with more than MaxAuditPaths changed paths the summary values of
// apply_start survive Bound: container and image per service, networks,
// keepBackup and rollback_data_compat.
func TestAuditStackApplyManyPaths(t *testing.T) {
	var changes []Change
	for i := range MaxAuditPaths + 50 {
		changes = append(changes, Change{Path: fmt.Sprintf("labels.k%03d", i), New: "v", Sensitive: true})
	}
	p := &stackPlan{Networks: []stackNetworkPlan{{Name: "media_default", Create: true, Pools: []IPAMPool{{Subnet: "10.50.1.0/24"}}}}}
	for _, name := range []string{"app", "db"} {
		p.Services = append(p.Services, stackServicePlan{
			Service: name, Action: StackActionReplace, OldID: strings.Repeat("a", 64), ContainerName: "media-" + name + "-1",
			Image: "alpine:3.20", ImageID: jfImg, Spec: &EditSpec{}, chk: &checked{changes: changes},
		})
	}
	ev := &AuditEvent{Operation: "stack_apply_start", Kind: KindStack}
	auditStackApply(ev, validStackJournal(), p, true)
	if len(ev.Paths) <= MaxAuditPaths {
		t.Fatalf("only %d paths; the test needs more than %d", len(ev.Paths), MaxAuditPaths)
	}
	ev.Bound()
	for _, k := range []string{"services.app.container", "services.app.image", "services.db.container", "services.db.image",
		"networks.media_default", "keepBackup", WarnRollbackDataCompat} {
		if _, ok := ev.Values[k]; !ok {
			t.Errorf("value %s dropped by Bound (paths %d, dropped %d)", k, len(ev.Paths), ev.PathsDropped)
		}
	}
	if ev.Values["keepBackup"][1] != "true" || ev.PathsDropped == 0 {
		t.Errorf("keepBackup = %v, paths dropped %d", ev.Values["keepBackup"], ev.PathsDropped)
	}
}

// ST-T-72 (stack spec §6.2, §11.2 step 3; D3 review F6): with a deployed
// stack, a hand-edited compose.yaml or deployed.yaml is a storage fault.
// Preview with the revision get reports (the new file hash) and apply with a
// nonce previewed before the edit both answer stack_storage_invalid, never
// stack_revision_conflict; get then reports the stack broken, and apply
// writes neither applying.yaml nor a journal and makes no Docker write.
func TestStackTamperedFilesAreStorageFaults(t *testing.T) {
	for _, file := range []string{stackDraftFile, stackDeployedFile} {
		t.Run(file, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				f.deployFirst(t)
				nonce := f.previewNonce(t)
				path := stackTestPath(f.s, testStackName, file)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				writeStackFixture(t, path, string(data)+"# edited by hand\n")

				details, err := f.s.GetStack(testStackName)
				if err != nil || details.State != "broken" || details.Draft == nil {
					t.Fatalf("GetStack = (%+v, %v), want state broken with draft", details, err)
				}
				f.rev = details.Draft.Revision
				if _, err := f.preview(t); !isCode(err, ErrCodeStackStorage) {
					t.Errorf("preview with get revision = %v, want %s", err, ErrCodeStackStorage)
				}
				if _, _, err := f.apply(t, nonce); !isCode(err, ErrCodeStackStorage) {
					t.Errorf("apply with old nonce = %v, want %s", err, ErrCodeStackStorage)
				}
				if calls := f.ae.callLog(); len(calls) != 0 {
					t.Errorf("Docker writes after a storage fault: %q", calls)
				}
				if stackFileExists(t, f.s, stackApplyingFile) || len(openStackJournals(t, f.s)) != 0 {
					t.Error("applying.yaml or journal written")
				}
				if details, err := f.s.GetStack(testStackName); err != nil || details.State != "broken" {
					t.Errorf("GetStack after apply = (%+v, %v), want state broken", details, err)
				}
			})
		})
	}
}

// A kept backup carries the same labels as its service; the next preview,
// the status and a further apply must not count it.
func TestStackAfterKeepBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newApplyFixture(t)
		appOld := f.deployFirst(t)
		f.applyKeep(t)

		// The inventory is unambiguous again: nothing differs.
		if _, err := f.preview(t); !isCode(err, ErrCodeNoChanges) {
			t.Fatalf("preview with a kept backup = %v, want no_changes", err)
		}
		st, err := f.s.StatusStack(t.Context(), testStackName)
		if err != nil {
			t.Fatal(err)
		}
		if st.OrphanedServices != 0 {
			t.Errorf("orphaned = %d, want 0", st.OrphanedServices)
		}
		for _, sv := range st.Services {
			if sv.State != "running" {
				t.Errorf("status of %s = %q, want running", sv.Service, sv.State)
			}
		}

		app := f.def.Services["app"]
		app.Spec.Env = []EnvVar{{"TZ", "Europe/Berlin"}}
		f.def.Services["app"] = app
		f.save(t, testStackYAML+"# third\n")
		f.applyKeep(t)
		list, err := f.s.store().backups()
		if err != nil || len(list) != 2 || f.ae.view(appOld) == nil {
			t.Fatalf("backups = %+v, %v", list, err)
		}
		if _, err := f.preview(t); !isCode(err, ErrCodeNoChanges) {
			t.Fatalf("preview with two kept backups = %v, want no_changes", err)
		}
	})
}

// Only a stopped container whose ID and name are both in backups.json is
// hidden from the inventory.
func TestStackKeepBackupStaysStrict(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(t *testing.T, f *applyFixture, id string)
	}{
		{"running", func(t *testing.T, f *applyFixture, id string) {
			if err := f.ae.ContainerStart(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}},
		{"renamed", func(t *testing.T, f *applyFixture, id string) {
			if err := f.ae.ContainerRename(t.Context(), id, "other"); err != nil {
				t.Fatal(err)
			}
		}},
		{"not listed", func(_ *testing.T, f *applyFixture, id string) { f.s.dropBackup(id) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newApplyFixture(t)
				appOld := f.deployFirst(t)
				f.applyKeep(t)
				tt.edit(t, f, appOld)
				if _, err := f.preview(t); !isCode(err, ErrCodeStackAmbiguous) {
					t.Errorf("preview = %v, want %s", err, ErrCodeStackAmbiguous)
				}
				time.Sleep(3 * time.Second) // status cache
				st, err := f.s.StatusStack(t.Context(), testStackName)
				if err != nil {
					t.Fatal(err)
				}
				i := slices.IndexFunc(st.Services, func(s StackServiceStatus) bool { return s.Service == "app" })
				if i < 0 || st.Services[i].State != "missing" {
					t.Errorf("status = %+v, want app ambiguous (missing)", st.Services)
				}
			})
		})
	}
}

// applyKeep previews with keepBackup, applies and waits for success.
func (f *applyFixture) applyKeep(t *testing.T) {
	t.Helper()
	res, err := f.s.PreviewStack(t.Context(), f.user, testGrant, testStackName, &StackPreviewRequest{Revision: f.rev, WaitSeconds: 30, KeepBackup: true})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	jobID, _, err := f.apply(t, res.ConfirmNonce)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	f.s.Wait()
	st, err := f.s.StackJobStatus(f.user, jobID)
	if err != nil || *st.Outcome != OutcomeApplied {
		t.Fatalf("apply status = %+v, %v", st, err)
	}
}
