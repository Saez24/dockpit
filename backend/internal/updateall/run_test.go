package updateall

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// prepared prepares a run of admin "ann" and returns its status once the plan
// is built.
func prepared(t *testing.T, s *Service) *Status {
	t.Helper()
	id, err := s.Prepare(context.Background(), "ann", grantA)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	synctest.Wait()
	return status(t, s, id)
}

func status(t *testing.T, s *Service, id string) *Status {
	t.Helper()
	st, err := s.Status("ann", grantA, id)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	return st
}

// all confirms every unit of st with all its warnings.
func all(st *Status) *ApplyRequest {
	req := &ApplyRequest{ConfirmNonce: st.ConfirmNonce}
	for _, u := range st.Units {
		req.Units = append(req.Units, u.ID)
		if len(u.Acknowledge) > 0 {
			req.Acknowledged = append(req.Acknowledged, Acknowledgement{Unit: u.ID, Codes: u.Acknowledge})
		}
	}
	return req
}

func applied(t *testing.T, s *Service, st *Status, req *ApplyRequest) *Status {
	t.Helper()
	if _, err := s.Apply("ann", grantA, req); err != nil {
		t.Fatalf("apply: %v", err)
	}
	synctest.Wait()
	return status(t, s, st.JobID)
}

func code(err error) string {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Code
	}
	return fmt.Sprint(err)
}

func TestPlanGroupsAndSkips(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("zeta", "alpha")
		f.member("web", "db", "example.org")
		f.member("web", "app", "example.org")
		f.member("blog", "app", "example.org")
		add := func(c updatecheck.Container) { f.list.Containers = append(f.list.Containers, c) }
		available := updatecheck.StatusUpdateAvailable
		add(updatecheck.Container{Name: "swarm", Status: available})
		add(updatecheck.Container{Name: "built", Managed: true, Status: updatecheck.StatusLocal})
		add(updatecheck.Container{Name: "fixed", Managed: true, Status: updatecheck.StatusPinned})
		add(updatecheck.Container{Name: "broken", Managed: true, Status: updatecheck.StatusError})
		add(updatecheck.Container{Name: "off", Managed: true, Status: available, Stopped: true})
		add(updatecheck.Container{Name: "old-web", Stack: "old", Service: "web", Managed: true, Status: available})
		add(updatecheck.Container{Name: "job", Stack: "web", Service: "job", Compose: true, Managed: true,
			Status: available, Stopped: true})
		add(updatecheck.Container{Name: "fine", Managed: true, Status: "current"})
		f.warnings["alpha"] = []string{dockeredit.WarnOriginUnverified}
		s := f.service()

		st := prepared(t, s)
		if st.Phase != PhaseReady || st.ConfirmNonce == "" {
			t.Fatalf("phase %q, nonce %q", st.Phase, st.ConfirmNonce)
		}
		var units, skipped []string
		for _, u := range st.Units {
			units = append(units, fmt.Sprintf("%s:%s:%v:%v", u.Kind, u.Name, u.Services, u.Selected))
		}
		for _, k := range st.Skipped {
			skipped = append(skipped, k.Name+":"+k.Reason)
		}
		wantList(t, "units", units, "stack:blog:[app]:true", "stack:web:[app db]:true",
			"container:alpha:[]:false", "container:zeta:[]:true")
		wantList(t, "skipped", skipped, "broken:error", "built:local", "fixed:pinned", "job:stopped",
			"off:stopped", "old-web:dockpit_stack", "swarm:unmanaged")
		wantList(t, "pulls", f.calls("pull"), "alpha", "zeta")
		wantList(t, "changes before apply", f.calls("update"))

		other, err := s.Status("bob", grantB, "")
		if err != nil || other.ConfirmNonce != "" {
			t.Errorf("another admin: %v, nonce %q", err, other.ConfirmNonce)
		}
		same, err := s.Status("ann", grantB, st.JobID)
		if err != nil || same.ConfirmNonce != "" {
			t.Errorf("another grant: %v, nonce %q", err, same.ConfirmNonce)
		}

		got := applied(t, s, st, all(st))
		wantList(t, "order", f.calls("update"), "blog", "web", "alpha", "zeta")
		if got.Phase != PhaseDone || got.Outcome != RunCompleted || f.locked {
			t.Errorf("phase %q outcome %q locked %v", got.Phase, got.Outcome, f.locked)
		}
		last := f.events[len(f.events)-1]
		if last.Operation != OpEnd || last.Updated != 4 {
			t.Errorf("end record = %+v", last)
		}
	})
}

func TestPrepareStackRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		for _, n := range []string{"a", "b", "c", "d", "e"} {
			f.member(n, "app", "example.org")
		}
		selection := &compose.Selection{Selected: []string{"app"}}
		f.results["a"] = compose.CheckResult{Selection: selection, NeedsAck: []string{compose.AckTakeover}}
		f.results["b"] = compose.CheckResult{Selection: selection, NeedsAck: []string{compose.AckForeignDraft}}
		f.checkErr["c"] = &compose.Error{Code: compose.CodeInvalid}
		f.results["d"] = compose.CheckResult{Selection: selection,
			Warnings: []compose.Warning{{Code: "privileged", New: true, Value: strings.Repeat("x", maxWarningText+1)}}}
		f.results["e"] = compose.CheckResult{Selection: selection, Warnings: []compose.Warning{
			{Code: "privileged", New: true}, {Code: "host_network"}}}

		st := prepared(t, f.service())
		var skipped []string
		for _, k := range st.Skipped {
			skipped = append(skipped, k.Name+":"+k.Reason)
		}
		wantList(t, "skipped", skipped, "a:takeover", "b:foreign_draft", "c:"+compose.CodeInvalid, "d:too_many_warnings")
		if len(st.Units) != 1 || len(st.Units[0].Warnings) != 1 || st.Units[0].Warnings[0].Code != "privileged" {
			t.Errorf("units = %+v", st.Units)
		}
	})
}

func TestApplyNeedsConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a", "b")
		f.warnings["b"] = []string{dockeredit.WarnWritableLayer}
		s := f.service()
		st := prepared(t, s)
		req := all(st)

		for name, try := range map[string]func() error{
			"other user":  func() error { _, err := s.Apply("bob", grantA, req); return err },
			"other grant": func() error { _, err := s.Apply("ann", grantB, req); return err },
			"other nonce": func() error {
				_, err := s.Apply("ann", grantA, &ApplyRequest{ConfirmNonce: randomID(), Units: req.Units})
				return err
			},
		} {
			if got := code(try()); got != CodeDenied {
				t.Errorf("%s: %s", name, got)
			}
		}

		// A held job lock keeps the confirmation.
		release, _ := s.Lock()
		_, err := s.Apply("ann", grantA, req)
		if code(err) != CodeBusy {
			t.Errorf("locked: %v", err)
		}
		release()

		missing := &ApplyRequest{ConfirmNonce: st.ConfirmNonce, Units: req.Units}
		if _, err := s.Apply("ann", grantA, missing); code(err) != CodeAckRequired {
			t.Errorf("unacknowledged: %v", err)
		}
		synctest.Wait()
		wantList(t, "changes", f.calls("update"))
		if f.locked {
			t.Error("lock kept")
		}
		if _, err := s.Apply("ann", grantA, req); code(err) != CodeDenied {
			t.Errorf("nonce used twice: %v", err)
		}
	})
}

func TestApplyUnknownUnitExpiryAndDroppedGrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a")
		s := f.service()

		st := prepared(t, s)
		_, err := s.Apply("ann", grantA, &ApplyRequest{ConfirmNonce: st.ConfirmNonce, Units: []string{"u9"}})
		if code(err) != CodeInvalidInput {
			t.Errorf("unknown unit: %v", err)
		}

		st = prepared(t, s)
		time.Sleep(nonceTTL)
		if _, err := s.Apply("ann", grantA, all(st)); code(err) != CodeDenied {
			t.Errorf("expired: %v", err)
		}

		time.Sleep(prepareWindow)
		st = prepared(t, s)
		s.DropGrant(grantA)
		if got := status(t, s, st.JobID); got.ConfirmNonce != "" {
			t.Error("nonce after drop")
		}
		if _, err := s.Apply("ann", grantA, all(st)); code(err) != CodeDenied {
			t.Errorf("dropped: %v", err)
		}
		wantList(t, "changes", f.calls("update"))
	})
}

func TestPartialFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.member("a", "app", "example.org")
		f.member("b", "app", "example.org")
		f.member("c", "app", "example.org")
		f.single("d", "e", "g")
		f.jobs["a"] = compose.JobStatus{Outcome: "failed", Reason: compose.JobReasonVerify}
		f.outcome["d"] = dockeredit.OutcomeRolledBack
		s := f.service()
		st := prepared(t, s)
		// A new warning after the preparation skips the unit.
		f.warnings["e"] = []string{dockeredit.WarnWritableLayer}

		got := applied(t, s, st, all(st))
		wantList(t, "units", states(got), "a=failed/verify", "b=not_run/verify", "c=not_run/verify",
			"d=rolled_back/", "e=skipped/conflict", "g=updated/")
		if got.Outcome != RunCompleted {
			t.Errorf("outcome %q", got.Outcome)
		}
	})
}

func TestStops(t *testing.T) {
	tests := []struct {
		name  string
		setup func(f *fake)
		want  []string
		reas  string
	}{
		{"rollback failed", func(f *fake) { f.outcome["a"] = "rollback_failed" },
			[]string{"a=failed/rollback_failed", "b=not_run/rollback_failed"}, CodeRollbackFailed},
		{"daemon gone", func(f *fake) {
			f.outcome["a"] = dockeredit.OutcomeRolledBack
			f.onRun = func(string) { f.mu.Lock(); f.dead = true; f.mu.Unlock() }
		}, []string{"a=rolled_back/docker_unavailable", "b=not_run/docker_unavailable"}, CodeDockerUnavailable},
		{"disk full", func(f *fake) {
			f.onRun = func(string) {
				f.mu.Lock()
				f.planErr["b"] = &dockeredit.Error{Code: CodeInsufficientSpace}
				f.mu.Unlock()
			}
			f.single("c")
		}, []string{"a=updated/", "b=skipped/insufficient_space", "c=not_run/insufficient_space"}, CodeInsufficientSpace},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake()
				f.single("a", "b")
				tt.setup(f)
				s := f.service()
				st := prepared(t, s)
				got := applied(t, s, st, all(st))
				wantList(t, "units", states(got), tt.want...)
				if got.Outcome != RunFailed || got.Reason != tt.reas {
					t.Errorf("outcome %q %q", got.Outcome, got.Reason)
				}
			})
		})
	}
}

// Between two units: cancel by another admin, a lost group, a helper stop, the
// time limit. A dropped grant does not stop a running apply.
func TestBetweenUnits(t *testing.T) {
	tests := []struct {
		name    string
		during  func(f *fake, s *Service, id string)
		second  string
		outcome string
	}{
		{"cancel", func(_ *fake, s *Service, id string) { _ = s.Cancel("bob", id) }, "b=not_run/cancelled", RunCancelled},
		{"group removed", func(f *fake, _ *Service, _ string) { f.mu.Lock(); f.authorized = false; f.mu.Unlock() },
			"b=not_run/not_authorized", RunCompleted},
		{"helper stops", func(_ *fake, s *Service, _ string) { s.Interrupt() }, "b=not_run/shutdown", RunInterrupted},
		{"time limit", func(*fake, *Service, string) { time.Sleep(applyTimeout) }, "b=not_run/timeout", RunCompleted},
		{"grant dropped", func(_ *fake, s *Service, _ string) { s.DropGrant(grantA) }, "b=updated/", RunCompleted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake()
				f.single("a", "b")
				s := f.service()
				st := prepared(t, s)
				f.onRun = func(name string) {
					if name == "a" {
						tt.during(f, s, st.JobID)
					}
				}
				if _, err := s.Apply("ann", grantA, all(st)); err != nil {
					t.Fatal(err)
				}
				time.Sleep(applyTimeout + time.Second)
				synctest.Wait()
				// A finished run is forgotten after an hour.
				s.mu.Lock()
				out := s.run.status
				s.mu.Unlock()
				wantList(t, "units", states(&out), "a=updated/", tt.second)
				if out.Outcome != tt.outcome || f.locked {
					t.Errorf("outcome %q, locked %v", out.Outcome, f.locked)
				}
			})
		})
	}
}

func TestPullBusy(t *testing.T) {
	busy := &imagepull.Error{Code: imagepull.CodePullBusy}
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a", "b")
		f.pullErr["a"] = []error{busy, busy, nil}
		f.pullErr["b"] = []error{busy}
		s := f.service()
		id, err := s.Prepare(context.Background(), "ann", grantA)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(pullBusyWait + time.Minute)
		synctest.Wait()
		st := status(t, s, id)
		if len(st.Units) != 1 || st.Units[0].Name != "a" || len(st.Skipped) != 1 ||
			st.Skipped[0].Reason != imagepull.CodePullBusy {
			t.Errorf("units %+v, skipped %+v", st.Units, st.Skipped)
		}
	})
}

func TestCancelPreparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a", "b")
		f.pullCode["a"] = pullHang
		s := f.service()
		id, err := s.Prepare(context.Background(), "ann", grantA)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if _, err := s.Prepare(context.Background(), "bob", grantB); code(err) != CodeBusy {
			t.Errorf("second run: %v", err)
		}
		if err := s.Cancel("bob", id); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		st := status(t, s, id)
		if st.Outcome != RunCancelled || st.ConfirmNonce != "" || len(st.Units) != 0 {
			t.Errorf("status %+v", st)
		}
		wantList(t, "cancelled pulls", f.cancelled, "a")
		wantList(t, "pulls", f.calls("pull"), "a")
		cancel, end := f.events[len(f.events)-2], f.events[len(f.events)-1]
		if cancel.User != "bob" || cancel.Starter != "ann" {
			t.Errorf("cancel record %+v", cancel)
		}
		if end.Operation != OpEnd || end.Outcome != RunCancelled {
			t.Errorf("end record %+v", end)
		}
	})
}

func TestRegistryPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a", "b")
		f.member("web", "app", "paused.example")
		f.paused["paused.example"] = imagepull.CodeRegistryAuthFailed
		f.pullCode["a"] = imagepull.CodeRegistryRateLimited
		st := prepared(t, f.service())
		var skipped []string
		for _, k := range st.Skipped {
			skipped = append(skipped, k.Name+":"+k.Reason)
		}
		wantList(t, "skipped", skipped, "web:"+imagepull.CodeRegistryAuthFailed,
			"a:"+imagepull.CodeRegistryRateLimited, "b:"+imagepull.CodeRegistryRateLimited)
		// The registry that answered 429 is not asked again.
		wantList(t, "pulls", f.calls("pull"), "a")
		if st.Outcome != RunCompleted || st.ConfirmNonce != "" {
			t.Errorf("empty plan: %+v", st)
		}
	})
}

func TestLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		for i := range MaxUnits + 1 {
			f.single(fmt.Sprintf("c%03d", i))
		}
		s := f.service()
		st := prepared(t, s)
		if len(st.Units) != MaxUnits || len(st.Skipped) != 1 || st.Skipped[0].Reason != ReasonUnitLimit {
			t.Fatalf("units %d, skipped %+v", len(st.Units), st.Skipped)
		}
		for range preparesPerWindow - 1 {
			prepared(t, s)
		}
		_, err := s.Prepare(context.Background(), "ann", grantA)
		if e, ok := errors.AsType[*Error](err); !ok || e.Code != CodeRateLimited || e.RetryAfter <= 0 {
			t.Errorf("rate limit: %v", err)
		}
		time.Sleep(prepareWindow)
		prepared(t, s)
		time.Sleep(nonceTTL + keptFor)
		if _, err := s.Status("ann", grantA, ""); code(err) != CodeNotFound {
			t.Errorf("forgotten plan: %v", err)
		}
	})
}

func TestPrepareOffAndNotAuthorized(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a")
		f.list.Enabled = false
		s := f.service()
		if _, err := s.Prepare(context.Background(), "ann", grantA); code(err) != CodeCheckDisabled {
			t.Errorf("disabled: %v", err)
		}
		f.list.Enabled, f.authorized = true, false
		st := prepared(t, s)
		if st.Outcome != RunFailed || st.Reason != ReasonNotAuthorized || len(st.Units) != 0 {
			t.Errorf("status %+v", st)
		}
		wantList(t, "pulls", f.calls("pull"))

		s.Interrupt()
		if _, err := s.Prepare(context.Background(), "ann", grantA); code(err) != CodeBusy {
			t.Errorf("stopping: %v", err)
		}
		if !s.Wait(context.Background()) {
			t.Error("wait")
		}
	})
}

// Without the edit module only stacks run.
func TestWithoutContainers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a")
		f.member("web", "app", "example.org")
		s := f.service()
		s.Containers, s.Pulls = nil, nil
		st := prepared(t, s)
		got := applied(t, s, st, all(st))
		wantList(t, "units", states(got), "web=updated/")
		if !slices.ContainsFunc(got.Skipped, func(k Skipped) bool { return k.Reason == ReasonUnsupported }) {
			t.Errorf("skipped %+v", got.Skipped)
		}
	})
}

// M-1: a helper that starts to stop during the repeated check replaces no
// container; a cancel by an admin lets the current unit end.
func TestStopDuringCheck(t *testing.T) {
	tests := []struct {
		name    string
		during  func(s *Service, id string)
		want    []string
		updates []string
		outcome string
	}{
		{"helper stops", func(s *Service, _ string) { s.Interrupt() },
			[]string{"a=not_run/shutdown", "b=not_run/shutdown"}, nil, RunInterrupted},
		{"admin cancels", func(s *Service, id string) { _ = s.Cancel("bob", id) },
			[]string{"a=updated/", "b=not_run/cancelled"}, []string{"a"}, RunCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake()
				f.single("a", "b")
				s := f.service()
				st := prepared(t, s)
				f.onPlan = func() { tt.during(s, st.JobID) }
				got := applied(t, s, st, all(st))
				wantList(t, "units", states(got), tt.want...)
				wantList(t, "updates", f.calls("update"), tt.updates...)
				if got.Outcome != tt.outcome || f.locked {
					t.Errorf("outcome %q, locked %v", got.Outcome, f.locked)
				}
			})
		})
	}
}

// L-1: a bind, volume or network that points elsewhere skips the unit.
func TestChangedObjects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("bind", "network", "same", "volume")
		s := f.service()
		st := prepared(t, s)
		f.objects["bind"] = dockeredit.PlannedObjects{Binds: map[string]dockeredit.Identity{"/srv": {Root: "/other"}}}
		f.objects["network"] = dockeredit.PlannedObjects{NetworkIDs: map[string]string{"lan": "new"}}
		f.objects["volume"] = dockeredit.PlannedObjects{Volumes: []dockeredit.PlannedVolume{{Name: "data"}}}
		got := applied(t, s, st, all(st))
		wantList(t, "units", states(got), "bind=skipped/conflict", "network=skipped/conflict", "same=updated/",
			"volume=skipped/conflict")
	})
}

// L-2: the end of a run records every unit, also when the preparation ends it.
func TestEndRecords(t *testing.T) {
	end := func(f *fake) AuditEvent {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.events[len(f.events)-1]
	}
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a", "b")
		f.outcome["a"] = dockeredit.OutcomeRolledBack
		s := f.service()
		st := prepared(t, s)
		req := all(st)
		req.Units = req.Units[:1]
		applied(t, s, st, req)
		ev := end(f)
		wantList(t, "apply end", ev.Units, "container:a=rolled_back/", "container:b=skipped/not_selected")

		// A plan that is cancelled ends too.
		st = prepared(t, s)
		if err := s.Cancel("bob", st.JobID); err != nil {
			t.Fatal(err)
		}
		ev = end(f)
		if ev.Operation != OpEnd || ev.Outcome != RunCancelled || ev.NotRun != 2 {
			t.Errorf("cancelled plan: %+v", ev)
		}

		f.authorized = false
		prepared(t, s)
		ev = end(f)
		if ev.Operation != OpEnd || ev.Outcome != RunFailed || ev.Reason != ReasonNotAuthorized || ev.User != "ann" {
			t.Errorf("not authorized: %+v", ev)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.single("a", "b")
		f.planErr["b"] = &dockeredit.Error{Code: CodeInsufficientSpace}
		prepared(t, f.service())
		ev := end(f)
		if ev.Operation != OpEnd || ev.Outcome != RunFailed || ev.Reason != CodeInsufficientSpace {
			t.Errorf("failed preparation: %+v", ev)
		}
		wantList(t, "prepare end", ev.Units, "container:a=not_run/insufficient_space")
	})
}

func TestEndRecordBound(t *testing.T) {
	var got AuditEvent
	s := &Service{Audit: func(ev AuditEvent) { got = ev }}
	r := &run{}
	for range MaxUnits {
		r.status.Units = append(r.status.Units, Unit{Kind: KindContainer, Name: strings.Repeat("n", 1000)})
	}
	s.auditEnd(r, RunCompleted, "")
	size := 0
	for _, u := range got.Units {
		size += len(u)
	}
	if size > maxUnitRecords || got.UnitsDropped == 0 || len(got.Units)+got.UnitsDropped != MaxUnits {
		t.Errorf("%d bytes, %d units, %d dropped", size, len(got.Units), got.UnitsDropped)
	}
}

// L-4: a unit whose lists cannot be shown in full is left out alone.
func TestTooLongLists(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		many := make([]string, maxListed+1)
		for i := range many {
			many[i] = fmt.Sprintf("n%d", i)
		}
		f := newFake()
		f.single("containers", "fine", "stacks")
		f.shared["containers"] = dockeredit.SharedTag{Containers: many}
		f.shared["fine"] = dockeredit.SharedTag{Containers: many[:maxListed], Stacks: many[:maxListed]}
		f.shared["stacks"] = dockeredit.SharedTag{Stacks: many}
		f.member("web", "app", "example.org")
		f.results["web"] = compose.CheckResult{Selection: &compose.Selection{Selected: many[:1], Added: many[1:]}}
		st := prepared(t, f.service())
		var skipped []string
		for _, k := range st.Skipped {
			skipped = append(skipped, k.Name+":"+k.Reason)
		}
		wantList(t, "skipped", skipped, "web:too_many_services", "containers:too_many_shared", "stacks:too_many_shared")
		wantList(t, "units", states(st), "fine=/")
	})
}
