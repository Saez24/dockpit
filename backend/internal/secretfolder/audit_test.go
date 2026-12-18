package secretfolder

import (
	"context"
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
	for name, req := range map[string]ConfirmRequest{
		"wrong name": {pre.ConfirmNonce, "compose"},
		"used nonce": {pre.ConfirmNonce, rel},
	} {
		ev := &AuditEvent{}
		if _, err := e.s.Revoke("bob", grantB, f.ID, req, ev); err == nil || !entryOf(ev, f) || ev.Path != rel {
			t.Errorf("%s: Revoke = %v, audit %+v", name, err, ev)
		}
	}
}
