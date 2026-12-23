package dockeredit

import (
	"testing"
	"testing/synctest"
)

// A helper run keeps the plan itself: no nonce, the same checks and the same
// job as a single update.
func TestPlanAndStartUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, e, _, _ := newUpdateService(t, nil)
		var p *PlannedUpdate
		// More plans than one user may hold nonces.
		for range 8 {
			var ev *AuditEvent
			var err error
			p, ev, err = s.PlanUpdate(t.Context(), "anna", jfID, updateReq(false))
			if err != nil || ev.Outcome != "success" {
				t.Fatalf("plan: %v %+v", err, ev)
			}
		}
		if p.Preview.ConfirmNonce != "" || p.Revision() == "" || len(e.callLog()) != 0 {
			t.Fatalf("plan: nonce %q, calls %q", p.Preview.ConfirmNonce, e.callLog())
		}
		if _, ev, err := s.StartUpdate(t.Context(), "bert", p, allWarnings); !isCode(err, ErrCodeDenied) || ev.Outcome != "denied" {
			t.Errorf("other user: %v", err)
		}
		if _, _, err := s.StartUpdate(t.Context(), "anna", p, nil); !isCode(err, ErrCodeAckRequired) {
			t.Errorf("no acknowledgement: %v", err)
		}
		release, ok := s.TryJobLock()
		if !ok {
			t.Fatal("lock")
		}
		run, ev, err := s.StartUpdate(t.Context(), "anna", p, allWarnings)
		if err != nil || ev.Outcome != "success" || ev.JobID == "" {
			t.Fatalf("start: %v %+v", err, ev)
		}
		st, err := run()
		if err != nil || st.Outcome == nil || *st.Outcome != OutcomeApplied {
			t.Fatalf("run: %v %+v", err, st)
		}
		// The caller keeps the lock across its units.
		if _, ok := s.TryJobLock(); ok {
			t.Error("lock released by the run")
		}
		release()
		if err := s.DockerAlive(t.Context()); err != nil {
			t.Error(err)
		}
	})
}

func TestPlanUpdateRefusesID(t *testing.T) {
	s, _, _, _ := newUpdateService(t, nil)
	if _, _, err := s.PlanUpdate(t.Context(), "anna", "../x", updateReq(false)); !isCode(err, ErrCodeNotFound) {
		t.Errorf("err = %v", err)
	}
}

// Two plans of an unchanged container use the same objects; a path, volume or
// network that points elsewhere does not.
func TestSameObjects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _, _ := newUpdateService(t, nil)
		plan := func() *PlannedUpdate {
			p, _, err := s.PlanUpdate(t.Context(), "anna", jfID, updateReq(false))
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		first := plan()
		if len(first.Objects.Binds) == 0 || len(first.Objects.Volumes) == 0 {
			t.Fatalf("fixture without binds or volumes: %+v", first.Objects)
		}
		if !first.SameObjects(plan()) {
			t.Error("unchanged container differs")
		}
		for name, change := range map[string]func(o *PlannedObjects){
			"bind": func(o *PlannedObjects) {
				for path := range o.Binds {
					o.Binds[path] = Identity{Root: "/other"}
				}
			},
			"volume":  func(o *PlannedObjects) { o.Volumes = append(o.Volumes, PlannedVolume{Name: "new"}) },
			"network": func(o *PlannedObjects) { o.NetworkIDs = map[string]string{"lan": "new"} },
		} {
			other := plan()
			change(&other.Objects)
			if first.SameObjects(other) {
				t.Errorf("%s: change not seen", name)
			}
		}
	})
}
