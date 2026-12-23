package compose

import (
	"context"
	"maps"
	"slices"
	"testing"
	"testing/synctest"
)

// The service update of a helper run (registry spec §7).

func runStack(t *testing.T) *deployEnv {
	t.Helper()
	d := deployedStack(t, svcVPN+svcOther, runs("vpn"), runs("other"))
	d.up.run = func(context.Context, func(string, bool)) upResult {
		var all []ctr
		for _, name := range slices.Sorted(maps.Keys(modelOf(t, svcVPN+svcOther).services)) {
			all = append(all, ctr{service: name, state: "running", image: newImage, gen: "2"})
		}
		d.set(all...)
		return upResult{ended: true, inactive: true}
	}
	return d
}

func TestCheckAndDeployRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := runStack(t)
		release, ok := d.s.TryJobLock()
		if !ok {
			t.Fatal("lock")
		}
		defer release()
		ev := &AuditEvent{}
		p, err := d.s.CheckRun(t.Context(), "alice", "web", []string{"vpn"}, ev)
		if err != nil || p.Result.Selection == nil || !slices.Equal(p.Result.Selection.Selected, []string{"vpn"}) {
			t.Fatalf("check: %v %+v", err, p)
		}
		var jobID string
		st, err := d.s.DeployRun(t.Context(), p, &AuditEvent{}, func(AuditEvent) error { return nil },
			func(id string) { jobID = id })
		if err != nil || jobID == "" || st.JobID != jobID || st.Outcome == "" {
			t.Fatalf("deploy: %v %+v", err, st)
		}
		if _, ok := d.s.TryJobLock(); ok {
			t.Error("the job released the lock of the run")
		}
	})
}

func TestRunRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := runStack(t)
		for _, services := range [][]string{nil, {}, {"-d"}} {
			_, err := d.s.CheckRun(t.Context(), "alice", "web", services, &AuditEvent{})
			wantCode(t, err, CodeBadRequest)
		}
		_, err := d.s.CheckRun(t.Context(), "alice", "../web", []string{"vpn"}, &AuditEvent{})
		wantCode(t, err, CodeNotFound)

		p, err := d.s.CheckRun(t.Context(), "alice", "web", []string{"vpn"}, &AuditEvent{})
		if err != nil {
			t.Fatal(err)
		}
		before := len(d.up.runs)
		deploy := func() error {
			_, err := d.s.DeployRun(t.Context(), p, &AuditEvent{}, func(AuditEvent) error { return nil }, nil)
			return err
		}
		for _, ack := range []string{AckTakeover, AckForeignDraft} {
			kept := p.bound.NeedsAck
			p.bound.NeedsAck = []string{ack}
			wantCode(t, deploy(), CodeDenied)
			p.bound.NeedsAck = kept
		}
		// The stack changed since the check.
		d.set(runs("vpn"), idles("other"))
		p.bound.Revision = "x"
		wantCode(t, deploy(), CodeConflict)
		if len(d.up.runs) != before {
			t.Error("something was deployed")
		}
		// A refused unit holds nothing back.
		if _, err := d.s.CheckRun(t.Context(), "alice", "web", []string{"vpn"}, &AuditEvent{}); err != nil {
			t.Error(err)
		}
	})
}

func TestSameRun(t *testing.T) {
	run := func(ack []string, warnings ...deployedWarning) *PlannedRun {
		return &PlannedRun{bound: &checked{NeedsAck: ack}, warnings: warnings}
	}
	a, b := deployedWarning{Code: "a"}, deployedWarning{Code: "b"}
	if !sameRun(run([]string{"x"}, a, b), run(nil, a)) {
		t.Error("a warning that went away is a change")
	}
	if sameRun(run(nil, a), run(nil, a, b)) {
		t.Error("new warning accepted")
	}
	if sameRun(run(nil), run([]string{"x"})) {
		t.Error("new confirmation accepted")
	}
}

// A container of a service that is no longer in the deployed model refuses the
// stack as a whole; a run never updates a part it has to guess.
func TestCheckRunServiceNotInModel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := runStack(t)
		d.set(runs("vpn"), runs("other"), runs("gone"))
		_, err := d.s.CheckRun(t.Context(), "alice", "web", []string{"gone", "vpn"}, &AuditEvent{})
		wantCode(t, err, CodeInvalid)
		if got := findingCodes(t, err); !slices.Equal(got, []string{FindServiceUnknown}) {
			t.Errorf("findings = %v", got)
		}
	})
}
