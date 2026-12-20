package dockeredit

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const stackUpdOtherRef = "docker.io/library/alpine:3.20"

type stackUpdateFixture struct {
	*applyFixture
	src *fakeSource
}

// newStackUpdateFixture deploys db and app (one tag, written two ways) and,
// after edit, moves the registry to a new image.
func newStackUpdateFixture(t *testing.T, edit func(f *applyFixture)) *stackUpdateFixture {
	t.Helper()
	f := &stackUpdateFixture{applyFixture: newApplyFixture(t)}
	db := f.def.Services["db"]
	db.Spec.Image = updRef
	f.def.Services["db"] = db
	setUpdate(t, f.e.fakeEngine, nil)
	f.e.mu.Lock()
	f.e.images[stackUpdOtherRef] = imageDoc(t, updImgOther, nil)
	f.e.images[updImgOther] = f.e.images[stackUpdOtherRef]
	f.e.mu.Unlock()
	if edit != nil {
		edit(f.applyFixture)
	}
	if _, st := f.run(t); st.Outcome == nil || *st.Outcome != OutcomeApplied {
		t.Fatalf("deploy = %+v", st)
	}
	f.src = newSource()
	f.s.Updates = f.src
	f.ae.mu.Lock()
	f.ae.calls = nil
	f.ae.mu.Unlock()
	return f
}

func stackUpdateReq(refs ...string) *StackUpdatePreviewRequest {
	if len(refs) == 0 {
		refs = []string{updRef}
	}
	req := &StackUpdatePreviewRequest{WaitSeconds: 30}
	for _, ref := range refs {
		req.Updates = append(req.Updates, StackUpdateRef{Ref: ref, RemoteDigest: updDigest})
	}
	return req
}

func (f *stackUpdateFixture) updatePreview(t *testing.T, req *StackUpdatePreviewRequest) (*StackPreviewResult, error) {
	t.Helper()
	// The rate of the gate is covered elsewhere; tests preview often.
	f.s.updateGate.mu.Lock()
	f.s.updateGate.buckets = map[string]bucket{}
	f.s.updateGate.active = map[string]int{}
	f.s.updateGate.mu.Unlock()
	return f.s.PreviewStackUpdate(t.Context(), f.user, testGrant, testStackName, req)
}

func (f *stackUpdateFixture) updateNonce(t *testing.T) string {
	t.Helper()
	res, err := f.updatePreview(t, stackUpdateReq())
	if err != nil {
		t.Fatalf("update preview: %v", errText(err))
	}
	return res.ConfirmNonce
}

func (f *stackUpdateFixture) updateApply(t *testing.T, nonce string) (string, *AuditEvent, error) {
	t.Helper()
	ev := &AuditEvent{Operation: "stack_update_apply_start", Kind: KindStackUpdate, Name: testStackName, User: f.user}
	id, err := f.s.ApplyStackUpdate(t.Context(), f.user, testGrant, testStackName,
		&ApplyRequest{ConfirmNonce: nonce, ConfirmName: testStackName}, ev)
	return id, ev, err
}

// runUpdate previews, lets seam change things, applies and waits.
func (f *stackUpdateFixture) runUpdate(t *testing.T, seam func()) *StackJobStatus {
	t.Helper()
	nonce := f.updateNonce(t)
	if seam != nil {
		seam()
	}
	jobID, _, err := f.updateApply(t, nonce)
	if err != nil {
		t.Fatalf("update apply: %v", errText(err))
	}
	f.s.Wait()
	st, err := f.s.StackJobStatus(f.user, jobID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Kind != KindStackUpdate {
		t.Errorf("kind = %q", st.Kind)
	}
	return st
}

func errText(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code + " " + e.Error()
	}
	return err.Error()
}

func (f *stackUpdateFixture) tag(t *testing.T) string {
	t.Helper()
	return tagID(t, f.s)
}

func (f *stackUpdateFixture) runs(service string) string {
	v := f.ae.view(f.ae.byServiceNew(service))
	if v == nil {
		return ""
	}
	return v.Image
}

func stackFile(t *testing.T, s *Service, file string) string {
	t.Helper()
	raw, err := os.ReadFile(stackTestPath(s, testStackName, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// assertOutcome checks all or nothing for db and app after an update job.
func (f *stackUpdateFixture) assertOutcome(t *testing.T, s *Service, applied bool, old map[string]string, deployed string) {
	t.Helper()
	want := jfImg
	if applied {
		want = updImgNew
	}
	if got := tagID(t, s); got != want {
		t.Errorf("tag = %s, want %s", got, want)
	}
	meta := readStackMeta(t, s)
	for _, d := range meta.DeployedServices {
		if d.ImageID != want {
			t.Errorf("deployed %s image = %s", d.Service, d.ImageID)
		}
	}
	if len(meta.DeployedServices) != 2 || meta.DeployedRevision != deployed {
		t.Errorf("stack.json = %+v", meta)
	}
	for _, name := range []string{"db", "app"} {
		id := f.ae.byService(t, name)
		v := f.ae.view(id)
		if v == nil || v.Name != "/media-"+name+"-1" || !v.State.Running {
			t.Fatalf("%s = %+v", name, v)
		}
		if (id == old[name]) == applied {
			t.Errorf("%s: container replaced = %v, want %v", name, id != old[name], applied)
		}
	}
	if stackFileExists(t, s, stackApplyingFile) || len(openStackJournals(t, s)) != 0 {
		t.Error("applying.yaml or journal left")
	}
}

func (f *stackUpdateFixture) containers(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{"db": f.ae.byService(t, "db"), "app": f.ae.byService(t, "app")}
}

func assertOutcomeOf(t *testing.T, st *StackJobStatus, want string) {
	t.Helper()
	if st.Outcome == nil || *st.Outcome != want {
		t.Fatalf("status = %+v, want %s", st, want)
	}
}

// CU-T-16: one tag used by two services, written in two ways; the draft is
// neither read nor written.
func TestStackUpdateApplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		f.save(t, testStackYAML+"# draft differs\n")
		old := f.containers(t)
		meta := readStackMeta(t, f.s)
		yaml := stackFile(t, f.s, stackDeployedFile)
		draft := stackFile(t, f.s, stackDraftFile)

		res, err := f.updatePreview(t, stackUpdateReq())
		if err != nil {
			t.Fatal(errText(err))
		}
		if res.Revision != meta.DeployedRevision || len(res.Updates) != 1 || res.Updates[0].TagImageID != jfImg ||
			res.Updates[0].NewImageID != updImgNew || res.Updates[0].RemoteDigest != updDigest {
			t.Fatalf("preview = %+v", res)
		}
		for _, sv := range res.Services {
			if sv.Action != StackActionReplace || sv.ImageChanges == nil || slices.Contains(sv.Warnings, WarnImageTagMoved) {
				t.Errorf("service = %+v", sv)
			}
		}
		if len(f.ae.callLog()) != 0 {
			t.Fatalf("preview wrote: %q", f.ae.callLog())
		}
		jobID, ev, err := f.updateApply(t, res.ConfirmNonce)
		if err != nil {
			t.Fatal(errText(err))
		}
		if ev.JobID != jobID || ev.Outcome != "success" {
			t.Errorf("apply_start = %+v", ev)
		}
		f.s.Wait()
		st, err := f.s.StackJobStatus(f.user, jobID)
		if err != nil {
			t.Fatal(err)
		}
		assertOutcomeOf(t, st, OutcomeApplied)
		f.assertOutcome(t, f.s, true, old, meta.DeployedRevision)
		if f.runs("db") != updImgNew || f.runs("app") != updImgNew {
			t.Errorf("images = %s %s", f.runs("db"), f.runs("app"))
		}
		if stackFile(t, f.s, stackDeployedFile) != yaml || stackFile(t, f.s, stackDraftFile) != draft {
			t.Error("YAML changed")
		}
		calls := f.ae.callLog()
		if !strings.HasPrefix(calls[0], "tag "+updImgNew) {
			t.Errorf("tag is not the first call: %q", calls)
		}
		for _, c := range calls {
			if strings.HasPrefix(c, "netcreate") || strings.HasPrefix(c, "volcreate") {
				t.Errorf("update created a resource: %s", c)
			}
		}
		end := f.a.find("stack_update_apply_end")
		if len(end) != 1 || !end[0].TagWriteAttempted || end[0].TagRestored ||
			end[0].Values["tags."+updRef] != [2]string{jfImg, updImgNew} ||
			end[0].Values["tags."+updRef+".digest"] != [2]string{"", updDigest} {
			t.Errorf("apply_end = %+v", end)
		}
	})
}

// CU-T-16: a failure at any step, also in the second service, rolls all
// services and tags back.
func TestStackUpdateRollback(t *testing.T) {
	for _, tt := range []struct {
		name   string
		inject func(f *stackUpdateFixture)
		step   string
	}{
		{"tag", func(f *stackUpdateFixture) { f.ae.setFail("tag", 1) }, intentRetag},
		{"disable restart", func(f *stackUpdateFixture) { f.ae.setFail("update", 1) }, intentRestart},
		{"stop", func(f *stackUpdateFixture) { f.ae.setFail("stop", 1) }, intentStop},
		{"rename", func(f *stackUpdateFixture) { f.ae.setFail("rename", 1) }, intentRename},
		{"create", func(f *stackUpdateFixture) { f.ae.setFail("create", 1) }, intentCreate},
		{"start", func(f *stackUpdateFixture) { f.ae.setFail("start", 1) }, intentStart},
		{"second service not ready", func(f *stackUpdateFixture) { f.ae.unhealthy["app"] = true }, intentVerify},
		// A running service_healthy target keeps its wait and rollback.
		{"dependency never healthy", func(f *stackUpdateFixture) {
			delete(f.ae.healthy, "db")
			f.ae.unhealthy["db"] = true
		}, intentVerify},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newStackUpdateFixture(t, func(f *applyFixture) {
					f.ae.healthy["db"] = true
					app := f.def.Services["app"]
					app.Spec.RestartPolicy = RestartPolicy{Name: "unless-stopped"}
					app.DependsOn = map[string]string{"db": "service_healthy"}
					f.def.Services["app"] = app
				})
				old := f.containers(t)
				before := readStackMeta(t, f.s)
				yaml := stackFile(t, f.s, stackDeployedFile)
				st := f.runUpdate(t, func() { tt.inject(f) })
				assertOutcomeOf(t, st, OutcomeRolledBack)
				if st.Step != tt.step {
					t.Errorf("step = %q, want %q", st.Step, tt.step)
				}
				f.assertOutcome(t, f.s, false, old, before.DeployedRevision)
				if after := readStackMeta(t, f.s); after.LastJobID != before.LastJobID || stackFile(t, f.s, stackDeployedFile) != yaml {
					t.Error("stack files changed by a rolled back job")
				}
				if f.s.Locked(old["app"]) {
					t.Error("lock left")
				}
			})
		})
	}
}

// setHealth changes the health status of a container.
func (f *stackUpdateFixture) setHealth(t *testing.T, id, status string) {
	t.Helper()
	f.ae.mu.Lock()
	defer f.ae.mu.Unlock()
	m, err := f.ae.doc(id)
	if err != nil {
		t.Fatal(err)
	}
	m["State"].(map[string]any)["Health"] = map[string]any{"Status": status}
	f.ae.put(id, m)
}

// Spec §8.3, §9: once the old container of a service is gone its new one and
// the new tag stay; the rollback reports failure.
func TestStackUpdateOldContainerGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		old := f.containers(t)
		st := f.runUpdate(t, func() {
			f.ae.unhealthy["app"] = true
			f.s.jobs.crash = func(p string) bool {
				if p == "intent:app:"+intentVerify {
					f.ae.mu.Lock()
					delete(f.ae.containers, old["app"])
					f.ae.mu.Unlock()
				}
				return false
			}
		})
		assertOutcomeOf(t, st, OutcomeRollbackFailed)
		if f.tag(t) != updImgNew || f.runs("app") != updImgNew {
			t.Errorf("tag = %s, app runs %s", f.tag(t), f.runs("app"))
		}
		// The chain broke off: db is not reset either.
		if f.ae.byServiceNew("db") == old["db"] || len(openStackJournals(t, f.s)) != 1 {
			t.Error("db reset or journal removed")
		}
		for _, c := range f.ae.callLog() {
			if strings.HasPrefix(c, "tag "+jfImg) {
				t.Errorf("tag restored: %s", c)
			}
		}
		end := f.a.find("stack_update_apply_end")
		if len(end) != 1 || !end[0].TagWriteAttempted || end[0].TagRestored {
			t.Errorf("apply_end = %+v", end)
		}
	})
}

// Spec §7.3: an old image removed before restore_tag leaves the tag on the
// new one, with a hint and a warning.
func TestStackUpdateTagNotRestorable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		old := f.containers(t)
		st := f.runUpdate(t, func() {
			f.ae.setFail("create", 1)
			f.s.jobs.crash = func(p string) bool {
				if p == "restore:before:"+updRef {
					f.e.mu.Lock()
					delete(f.e.images, jfImg)
					f.e.mu.Unlock()
				}
				return false
			}
		})
		assertOutcomeOf(t, st, OutcomeRolledBack)
		if f.tag(t) != updImgNew || !slices.Equal(st.Hints, []string{hintTagRestoreFailed}) || st.Message != msgUpdateTagNotRestored {
			t.Errorf("tag = %s, status = %+v", f.tag(t), st)
		}
		for name, id := range old {
			if v := f.ae.view(id); v == nil || !v.State.Running || f.ae.byService(t, name) != id {
				t.Errorf("%s not restored", name)
			}
		}
		end := f.a.find("stack_update_apply_end")
		if len(end) != 1 || end[0].Severity != "warn" || end[0].TagRestored || !slices.Equal(end[0].Hints, st.Hints) {
			t.Errorf("apply_end = %+v", end)
		}
	})
}

// CU-T-16: nginx and nginx:latest are one reference and one tag move.
func TestStackUpdateShortAndLongRef(t *testing.T) {
	const ref = "docker.io/library/nginx:latest"
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, func(f *applyFixture) {
			for name, image := range map[string]string{"db": "nginx", "app": "nginx:latest"} {
				sv := f.def.Services[name]
				sv.Spec.Image = image
				f.def.Services[name] = sv
			}
			f.e.mu.Lock()
			defer f.e.mu.Unlock()
			f.e.images[ref] = f.e.images[jfImg]
			f.e.images["docker.io/library/nginx@"+updDigest] = f.e.images[updImgNew]
		})
		f.src.cand.Canonical = ref
		res, err := f.updatePreview(t, stackUpdateReq(ref))
		if err != nil {
			t.Fatal(errText(err))
		}
		if len(res.Updates) != 1 || res.Updates[0].Ref != ref {
			t.Fatalf("updates = %+v", res.Updates)
		}
		jobID, _, err := f.updateApply(t, res.ConfirmNonce)
		if err != nil {
			t.Fatal(errText(err))
		}
		f.s.Wait()
		st, err := f.s.StackJobStatus(f.user, jobID)
		if err != nil {
			t.Fatal(err)
		}
		assertOutcomeOf(t, st, OutcomeApplied)
		if got, err := f.s.tagTarget(t.Context(), ref); err != nil || got != updImgNew {
			t.Errorf("tag = %s %v", got, err)
		}
		if f.runs("db") != updImgNew || f.runs("app") != updImgNew {
			t.Errorf("images = %s %s", f.runs("db"), f.runs("app"))
		}
		tags := 0
		for _, c := range f.ae.callLog() {
			if strings.HasPrefix(c, "tag ") {
				tags++
			}
		}
		if tags != 1 {
			t.Errorf("tag calls = %d: %q", tags, f.ae.callLog())
		}
	})
}

// newHealthyDependencyFixture: app waits for the service_healthy of cache,
// which the update leaves unchanged.
func newHealthyDependencyFixture(t *testing.T) (f *stackUpdateFixture, app, cache string) {
	t.Helper()
	f = newStackUpdateFixture(t, func(f *applyFixture) {
		f.def.Services["cache"] = stackTestService("cache", stackUpdOtherRef, "media_default")
		a := f.def.Services["app"]
		a.DependsOn = map[string]string{"db": "service_started", "cache": "service_healthy"}
		f.def.Services["app"] = a
		f.def.Order = []string{"db", "cache", "app"}
		f.ae.healthy["cache"] = true
	})
	return f, f.ae.byService(t, "app"), f.ae.byService(t, "cache")
}

// CU-T-16: a stopped dependent on a stopped unchanged service_healthy target
// stays stopped and waits for nothing.
func TestStackUpdateStoppedDependentAndTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, app, cache := newHealthyDependencyFixture(t)
		f.ae.exit(app)
		f.ae.exit(cache)
		start := time.Now()
		st := f.runUpdate(t, nil)
		assertOutcomeOf(t, st, OutcomeApplied)
		if v := f.ae.view(f.ae.byService(t, "app")); v == nil || v.State.Running || v.Image != updImgNew {
			t.Errorf("app = %+v", v)
		}
		if f.ae.byService(t, "cache") != cache || f.ae.view(cache).State.Running {
			t.Error("cache touched")
		}
		if time.Since(start) >= 30*time.Second {
			t.Error("waited for a stopped dependency")
		}
	})
}

// CU-T-16: a running unchanged target that is not healthy rolls back.
func TestStackUpdateUnhealthyUnchangedTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, app, cache := newHealthyDependencyFixture(t)
		st := f.runUpdate(t, func() { f.setHealth(t, cache, "unhealthy") })
		assertOutcomeOf(t, st, OutcomeRolledBack)
		if st.CurrentService != "cache" || st.Step != intentVerify {
			t.Errorf("failed at %s %s", st.CurrentService, st.Step)
		}
		if f.tag(t) != jfImg || f.ae.byService(t, "app") != app || !f.ae.view(app).State.Running {
			t.Errorf("not restored: tag %s", f.tag(t))
		}
		if f.ae.byService(t, "cache") != cache || !f.ae.view(cache).State.Running {
			t.Error("cache touched")
		}
	})
}

// CU-T-16: a tag moved by someone else during the job rolls everything back
// and stays where the other put it.
func TestStackUpdateExternalTag(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		old := f.containers(t)
		st := f.runUpdate(t, func() {
			f.s.jobs.crash = func(p string) bool {
				if p == "tagged:retag:0" {
					moveTag(f.e.fakeEngine, updImgOther)
				}
				return false
			}
		})
		assertOutcomeOf(t, st, OutcomeRolledBack)
		if f.tag(t) != updImgOther || !slices.Contains(st.Hints, hintTagMovedExternally) {
			t.Errorf("tag = %s, hints = %v", f.tag(t), st.Hints)
		}
		for name, id := range old {
			if v := f.ae.view(id); v == nil || !v.State.Running || f.ae.byService(t, name) != id {
				t.Errorf("%s not restored", name)
			}
		}
	})
}

// CU-T-16: after a helper crash at any point the recovery ends with all
// services and the tag old, or all new once the job was committing.
func TestStackUpdateCrashRecovery(t *testing.T) {
	record := func(t *testing.T, fail bool) []string {
		var points []string
		synctest.Test(t, func(t *testing.T) {
			f := newStackUpdateFixture(t, nil)
			f.runUpdate(t, func() {
				if fail {
					f.ae.unhealthy["app"] = true
				}
				f.s.jobs.crash = func(p string) bool {
					points = append(points, p)
					return false
				}
			})
		})
		return points
	}
	for _, fail := range []bool{false, true} {
		points := record(t, fail)
		if len(points) < 10 {
			t.Fatalf("too few crash points: %q", points)
		}
		for i, point := range points {
			if slices.Index(points, point) != i {
				continue
			}
			name := point
			if fail {
				name = "rollback/" + point
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					f := newStackUpdateFixture(t, nil)
					old := f.containers(t)
					deployed := readStackMeta(t, f.s).DeployedRevision
					yaml := stackFile(t, f.s, stackDeployedFile)
					if fail {
						f.ae.unhealthy["app"] = true
					}
					nonce := f.updateNonce(t)
					f.s.jobs.crash = func(p string) bool { return p == point }
					if _, _, err := f.updateApply(t, nonce); err != nil {
						t.Fatal(errText(err))
					}
					f.s.Wait()
					if len(openStackJournals(t, f.s)) != 1 {
						t.Fatal("crashed job left no journal")
					}
					delete(f.ae.unhealthy, "app")
					s2 := f.restart(t)
					s2.recoverAll(t.Context())
					applied := strings.HasPrefix(point, "stack:before_deployed") || strings.HasPrefix(point, "stack:after_deployed")
					f.assertOutcome(t, s2, applied, old, deployed)
					if stackFile(t, s2, stackDeployedFile) != yaml {
						t.Error("deployed.yaml changed")
					}
					if rec := f.a.find("recover"); len(rec) != 1 || rec[0].Kind != KindStackUpdate || rec[0].TriggerUser != "anna" {
						t.Errorf("recover audit = %+v", rec)
					}
					if s2.stateBroken() || s2.Locked(old["app"]) {
						t.Error("state still blocked")
					}
				})
			})
		}
	}
}

// CU-T-16: stopped services stay stopped, replaced or not, profiles keep
// their state.
func TestStackUpdateStoppedAndInactive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, func(f *applyFixture) {
			cache := stackTestService("cache", stackUpdOtherRef, "media_default")
			f.def.Services["cache"] = cache
			extra := stackTestService("extra", updRef, "media_default")
			extra.Profiles = []string{"extra"}
			f.def.Services["extra"] = extra
			app := f.def.Services["app"]
			app.DependsOn = map[string]string{"db": "service_started", "cache": "service_healthy"}
			f.def.Services["app"] = app
			f.def.Order = []string{"db", "cache", "app", "extra"}
			f.ae.healthy["cache"] = true
		})
		db, cache := f.ae.byService(t, "db"), f.ae.byService(t, "cache")
		f.ae.exit(db)
		res, err := f.updatePreview(t, stackUpdateReq())
		if err != nil {
			t.Fatal(errText(err))
		}
		// Stopped after the preview: no conflict, no wait, no rollback.
		f.ae.exit(cache)
		f.ae.mu.Lock()
		f.ae.calls = nil
		f.ae.mu.Unlock()
		start := time.Now()
		jobID, _, err := f.updateApply(t, res.ConfirmNonce)
		if err != nil {
			t.Fatal(errText(err))
		}
		f.s.Wait()
		st, err := f.s.StackJobStatus(f.user, jobID)
		if err != nil {
			t.Fatal(err)
		}
		assertOutcomeOf(t, st, OutcomeApplied)
		if v := f.ae.view(f.ae.byService(t, "db")); v == nil || v.State.Running || v.Image != updImgNew {
			t.Errorf("replaced stopped db = %+v", v)
		}
		if f.ae.byService(t, "cache") != cache || f.ae.view(cache).State.Running {
			t.Error("unchanged stopped cache touched")
		}
		if f.ae.byService(t, "extra") != "" {
			t.Error("inactive service created")
		}
		if time.Since(start) >= 30*time.Second {
			t.Error("waited for a stopped dependency")
		}
		if meta := readStackMeta(t, f.s); len(meta.DeployedServices) != 3 || len(meta.DeployedProfiles) != 0 {
			t.Errorf("stack.json = %+v", meta)
		}
	})
}

// CU-T-16: the checks of spec §9 per reference; nothing is written.
func TestStackUpdateRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		check := func(name, code string, req *StackUpdatePreviewRequest, edit func() func()) {
			t.Helper()
			if edit != nil {
				defer edit()()
			}
			if req == nil {
				req = stackUpdateReq()
			}
			if _, err := f.updatePreview(t, req); !isCode(err, code) {
				t.Errorf("%s: %v, want %s", name, err, code)
			}
		}
		env := func() func() {
			app := f.def.Services["app"]
			changed := app
			changed.Spec.Env = []EnvVar{{"TZ", "UTC"}}
			f.def.Services["app"] = changed
			return func() { f.def.Services["app"] = app }
		}
		check("changed environment", ErrCodeStackOutOfSync, nil, env)
		check("missing volume", ErrCodeStackOutOfSync, nil, func() func() {
			v := f.ae.vols["media_data"]
			delete(f.ae.vols, "media_data")
			return func() { f.ae.vols["media_data"] = v }
		})
		check("missing network", ErrCodeStackOutOfSync, nil, func() func() {
			n := f.ae.nets["media_default"]
			delete(f.ae.nets, "media_default")
			return func() { f.ae.nets["media_default"] = n }
		})
		check("unused reference", ErrCodeInvalid, stackUpdateReq(stackUpdOtherRef), nil)
		check("check off", ErrCodeCheckDisabled, nil, func() func() {
			f.s.Updates = nil
			return func() { f.s.Updates = f.src }
		})
		check("current", ErrCodeNoUpdate, nil, func() func() {
			f.src.cand.Status = UpdateStatusCurrent
			return func() { f.src.cand.Status = UpdateStatusAvailable }
		})
		check("unknown status", ErrCodeUpdateUnsupported, nil, func() func() {
			f.src.cand.Status = "unknown"
			return func() { f.src.cand.Status = UpdateStatusAvailable }
		})
		check("other reference runs", ErrCodeStackOutOfSync, nil, func() func() {
			f.src.cand.Canonical = stackUpdOtherRef
			return func() { f.src.cand.Canonical = updRef }
		})
		check("registry failed", ErrCodeCheckStale, nil, func() func() {
			f.src.code = "timeout"
			return func() { f.src.code = "" }
		})
		check("digest moved", ErrCodeConflict, nil, func() func() {
			f.src.digest = "sha256:" + strings.Repeat("e", 64)
			return func() { f.src.digest = updDigest }
		})
		image := func(ref string, raw []byte) func() func() {
			return func() func() {
				f.e.mu.Lock()
				defer f.e.mu.Unlock()
				was, ok := f.e.images[ref]
				if raw == nil {
					delete(f.e.images, ref)
				} else {
					f.e.images[ref] = raw
				}
				return func() {
					f.e.mu.Lock()
					defer f.e.mu.Unlock()
					if ok {
						f.e.images[ref] = was
					}
				}
			}
		}
		check("not pulled", ErrCodeImageMissing, nil, image(updPullRef, nil))
		check("nothing new", ErrCodeNoUpdate, nil, image(updPullRef, imageDoc(t, jfImg, nil)))
		check("platform", ErrCodeUpdateUnsupported, nil, image(updPullRef,
			imageDoc(t, updImgNew, func(m, _ map[string]any) { m["Architecture"] = "arm64" })))
		check("wait out of range", ErrCodeInvalid, &StackUpdatePreviewRequest{Updates: stackUpdateReq().Updates, WaitSeconds: 1}, nil)
		if len(f.ae.callLog()) != 0 {
			t.Errorf("docker writes: %q", f.ae.callLog())
		}
	})
}

// A stack that was never deployed has nothing to update.
func TestStackUpdateNeverDeployed(t *testing.T) {
	f := &stackUpdateFixture{applyFixture: newApplyFixture(t)}
	f.s.Updates = newSource()
	if _, err := f.updatePreview(t, stackUpdateReq()); !isCode(err, ErrCodeStackOutOfSync) {
		t.Errorf("preview: %v", err)
	}
}

// CU-T-16, CU-T-17: apply compares with the preview and accepts only its own
// nonce.
func TestStackUpdateApplyRecheckAndNonce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)

		n := f.updateNonce(t)
		if _, _, err := f.apply(t, n); !isCode(err, ErrCodeDenied) {
			t.Errorf("update nonce for stack apply: %v", err)
		}
		setEnv := func(value string) {
			app := f.def.Services["app"]
			app.Spec.Env = []EnvVar{{"TZ", value}}
			f.def.Services["app"] = app
			f.save(t, testStackYAML+"# "+value+"\n")
		}
		setEnv("UTC")
		n = f.previewNonce(t)
		if _, _, err := f.updateApply(t, n); !isCode(err, ErrCodeDenied) {
			t.Errorf("stack nonce for update apply: %v", err)
		}
		reset := func() {
			app := f.def.Services["app"] // back to what is deployed
			app.Spec.Env = nil
			f.def.Services["app"] = app
		}
		reset()
		for _, kind := range []string{KindEdit, KindCreate, KindUpdate} {
			n = f.updateNonce(t)
			if _, err := f.s.Nonces.Take(n, f.user, testGrant, kind, testStackName, f.s.now()); err == nil {
				t.Errorf("update nonce accepted as %s", kind)
			}
		}
		n = f.updateNonce(t)
		ev := &AuditEvent{}
		if _, err := f.s.ApplyStackUpdate(t.Context(), f.user, testGrant, testStackName,
			&ApplyRequest{ConfirmNonce: n, ConfirmName: "Media"}, ev); !isCode(err, ErrCodeDenied) {
			t.Errorf("wrong name: %v", err)
		}

		n = f.updateNonce(t)
		moveTag(f.e.fakeEngine, updImgOther)
		if _, _, err := f.updateApply(t, n); !isCode(err, ErrCodeConflict) {
			t.Errorf("tag moved after preview: %v", err)
		}
		moveTag(f.e.fakeEngine, jfImg)

		reset()
		n = f.updateNonce(t)
		setEnv("UTC")
		if _, st := f.run(t); *st.Outcome != OutcomeApplied {
			t.Fatalf("deploy = %+v", st)
		}
		if _, _, err := f.updateApply(t, n); !isCode(err, ErrCodeStackRevision) {
			t.Errorf("deployed between preview and apply: %v", err)
		}
		if f.tag(t) != jfImg {
			t.Error("tag changed by a refused apply")
		}
	})
}

// Spec §9: one reference however it is written.
func TestTaggedCanonical(t *testing.T) {
	for _, raw := range []string{"nginx", "nginx:latest", "docker.io/library/nginx:latest"} {
		if got, ok := taggedCanonical(raw); !ok || got != "docker.io/library/nginx:latest" {
			t.Errorf("%q = %q %v", raw, got, ok)
		}
	}
	for _, raw := range []string{jfImg, "nginx@" + updDigest, "", "UPPER CASE"} {
		if got, ok := taggedCanonical(raw); ok {
			t.Errorf("%q = %q", raw, got)
		}
	}
}

func FuzzDecodeStackUpdatePreview(f *testing.F) {
	f.Add(`{"updates":[{"ref":"docker.io/library/nginx:latest","remoteDigest":"` + updDigest + `"}],"waitSeconds":30,"keepBackup":false}`)
	f.Add(`{"updates":[]}`)
	f.Add(`{"updates":[{"ref":"nginx","remoteDigest":"x"}],"x":1}{}`)
	f.Fuzz(func(t *testing.T, body string) {
		req, err := DecodeStackUpdatePreview(strings.NewReader(body))
		if err != nil {
			return
		}
		seen := map[string]bool{}
		for _, u := range req.Updates {
			if c, ok := taggedCanonical(u.Ref); !ok || c != u.Ref || seen[u.Ref] || !reImageID.MatchString(u.RemoteDigest) {
				t.Fatalf("accepted %q", body)
			}
			seen[u.Ref] = true
		}
		if len(req.Updates) == 0 || len(req.Updates) > maxStackJobTags {
			t.Fatalf("accepted %d references", len(req.Updates))
		}
	})
}

// A backup kept by an earlier apply must not block a stack update.
func TestStackUpdateAfterKeepBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newStackUpdateFixture(t, nil)
		db := f.def.Services["db"]
		db.Spec.Env = []EnvVar{{"TZ", "UTC"}}
		f.def.Services["db"] = db
		f.save(t, testStackYAML+"# second\n")
		f.applyKeep(t)
		if list, err := f.s.store().backups(); err != nil || len(list) != 1 {
			t.Fatalf("backups = %+v, %v", list, err)
		}
		if _, err := f.updatePreview(t, stackUpdateReq()); err != nil {
			t.Fatalf("update preview with a kept backup: %v", errText(err))
		}
	})
}
