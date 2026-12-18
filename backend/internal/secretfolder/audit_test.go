package secretfolder

import (
	"context"
	"reflect"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// entryOf reports whether ev names the release f (spec §11).
func entryOf(ev *AuditEvent, f Folder) bool {
	return ev.ID == f.ID && ev.Owner == f.Owner && ev.OwnerUID == f.UID
}

// §11: a correction of a release names that release, also when it fails.
func TestAuditNamesCorrectedRelease(t *testing.T) {
	setup := func(t *testing.T) (*testEnv, Folder) {
		e := newEnv(t)
		e.changes, e.s.changesEnabled = true, true
		f := e.release("alice", rel)
		e.chmod(secretFile, 0o660)
		return e, f
	}
	t.Run("preview", func(t *testing.T) {
		e, f := setup(t)
		e.s.previews = dockeredit.PreviewLimiter{}
		ev := &AuditEvent{}
		if _, err := e.s.Preview(t.Context(), "alice", grantA, PreviewRequest{Path: rel, Fix: FixMinimal}, ev); err != nil {
			t.Fatal(err)
		}
		if !entryOf(ev, f) {
			t.Errorf("audit = %+v, want entry %s", ev, f.ID)
		}
	})
	for name, breakIt := range map[string]func(e *testEnv, f Folder){
		"changed before the run": func(e *testEnv, _ Folder) { e.chmod(secretFile, 0o620) },
		"unit busy":              func(e *testEnv, _ Folder) { e.unit.stuck = true },
		"run failed": func(e *testEnv, _ Folder) {
			e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
				o := work()
				if !p.Rollback {
					o.err = errUnitTimeout
				}
				return o
			}
		},
		"revoked during the run": func(e *testEnv, f Folder) {
			e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
				if !p.Rollback {
					if _, err := e.s.store.remove(f.ID); err != nil {
						e.t.Fatal(err)
					}
				}
				return work()
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := setup(t)
			pre := e.plannedPreview(rel, false, FixMinimal)
			breakIt(e, f)
			_, ev, err := e.confirm(t.Context(), pre)
			if err == nil || !entryOf(ev, f) {
				t.Errorf("Apply = %v, audit %+v; want entry %s", err, ev, f.ID)
			}
		})
	}
}

// §11: a refused revoke names the entry it was aimed at.
func TestAuditNamesRevokedRelease(t *testing.T) {
	e := newEnv(t)
	f := e.release("alice", rel)
	pre, err := e.s.RevokePreview("bob", grantB, f.ID, &AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	// In this order: the first attempt uses up the nonce.
	for _, c := range []struct {
		name string
		req  ConfirmRequest
	}{
		{"wrong name", ConfirmRequest{pre.ConfirmNonce, "compose"}},
		{"used nonce", ConfirmRequest{pre.ConfirmNonce, rel}},
	} {
		ev := &AuditEvent{}
		if _, err := e.s.Revoke("bob", grantB, f.ID, c.req, ev); err == nil || !entryOf(ev, f) || ev.Path != rel {
			t.Errorf("%s: Revoke = %v, audit %+v", c.name, err, ev)
		}
	}
}

// SF-T-18: each way through the service records exactly the values of §11.
// Operation, outcome, user and request ID of a request are set by the handler
// (tests of helperapi) and stay as given here.
func TestAuditValues(t *testing.T) {
	stopped := true
	base := AuditEvent{User: "alice", RequestID: "r"}
	same := func(t *testing.T, what string, got, want AuditEvent) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v\nwant %+v", what, got, want)
		}
	}
	preview := func(e *testEnv, req PreviewRequest) (*PreviewResult, AuditEvent) {
		e.s.previews = dockeredit.PreviewLimiter{}
		ev := base
		out, err := e.s.Preview(e.t.Context(), "alice", grantA, req, &ev)
		if err != nil {
			e.t.Fatal(err)
		}
		return out, ev
	}
	apply := func(e *testEnv, pre *PreviewResult) (start, done AuditEvent, err error) {
		done = base
		done.Operation = OpApply
		_, err = e.s.Apply(e.t.Context(), "alice", grantA, ConfirmRequest{pre.ConfirmNonce, pre.Path}, &done,
			func(ev AuditEvent) { start = ev })
		return start, done, err
	}
	req := PreviewRequest{Path: newRel, Create: true, Fix: FixMinimal}
	codes := []string{FindWritable, FindMissing}
	applied := base
	applied.Path, applied.Create, applied.Fix = newRel, true, FixMinimal
	started := applied
	started.Operation, started.Outcome = OpApplyStart, "started"
	applied.Operation, applied.Codes, applied.UnitStopped = OpApply, codes, &stopped
	applied.Created, applied.Changed = 2, 1

	setup := func(t *testing.T) *testEnv {
		e := newChangeEnv(t)
		e.chmod("/home/alice/compose", 0o770)
		return e
	}
	t.Run("apply and revoke", func(t *testing.T) {
		e := setup(t)
		pre, got := preview(e, req)
		want := base
		want.Path, want.Create, want.Fix, want.Codes = newRel, true, FixMinimal, codes
		same(t, "preview", got, want)

		start, done, err := apply(e, pre)
		if err != nil {
			t.Fatal(err)
		}
		f := e.s.store.all()[0]
		same(t, "apply_start", start, started)
		want = applied
		want.ID, want.Owner, want.OwnerUID = f.ID, "alice", aliceUID
		same(t, "apply", done, want)

		want = base
		want.ID, want.Path, want.Owner, want.OwnerUID = f.ID, newRel, "alice", aliceUID
		ev := base
		rp, err := e.s.RevokePreview("alice", grantA, f.ID, &ev)
		if err != nil {
			t.Fatal(err)
		}
		same(t, "revoke_preview", ev, want)
		ev = base
		if _, err := e.s.Revoke("alice", grantA, f.ID, ConfirmRequest{rp.ConfirmNonce, newRel}, &ev); err != nil {
			t.Fatal(err)
		}
		same(t, "revoke", ev, want)
	})
	t.Run("failed apply", func(t *testing.T) {
		e := setup(t)
		e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
			o := work()
			if !p.Rollback {
				o.err = errUnitTimeout
			}
			return o
		}
		pre, _ := preview(e, req)
		_, done, err := apply(e, pre)
		checkFailed(t, err, true, true, FixMinimal)
		want := applied
		want.RolledBack, want.Reason = true, AbortTimeout
		same(t, "apply", done, want)
	})
	t.Run("blocked preview", func(t *testing.T) {
		e := newEnv(t)
		e.setOwner(secretFile, 0)
		_, got := preview(e, PreviewRequest{Path: rel, Fix: FixNone})
		want := base
		want.Path, want.Fix, want.Codes = rel, FixNone, []string{FindForeignOwner}
		same(t, "preview", got, want)
	})
	t.Run("start", func(t *testing.T) {
		e := newEnv(t)
		f := e.release("alice", rel)
		e.policy.AllowUISecretRoots = false
		e.write(pendingFile, "{", 0o600)
		e.events = nil
		e.start()
		want := []AuditEvent{
			{Operation: OpStoreRejected, Outcome: "unavailable", Reason: ReasonPendingInvalid},
			{Operation: OpReleaseInactive, Outcome: "inactive", ID: f.ID, Owner: "alice", OwnerUID: aliceUID,
				Reason: ReasonSwitchOff},
		}
		if !reflect.DeepEqual(e.events, want) {
			t.Errorf("events = %+v\nwant %+v", e.events, want)
		}
	})
}
