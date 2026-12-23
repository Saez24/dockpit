package helperapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/updateall"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// runFake is one compose stack with an update.
type runFake struct{}

func (runFake) List(context.Context) (*updatecheck.List, error) {
	return &updatecheck.List{Enabled: true, Containers: []updatecheck.Container{{
		ID: "c", Name: "web-app-1", Stack: "web", Service: "app", Compose: true, Managed: true,
		Status: updatecheck.StatusUpdateAvailable,
	}}}, nil
}

func (runFake) UpdateCandidate(context.Context, string) (c dockeredit.UpdateCandidate, err error) {
	return c, nil
}
func (runFake) RegistryPause(string) string { return "" }

func (runFake) CheckRun(context.Context, string, string, []string, *compose.AuditEvent) (*compose.PlannedRun, error) {
	return &compose.PlannedRun{Result: compose.CheckResult{Selection: &compose.Selection{Selected: []string{"app"}}}}, nil
}

func (runFake) DeployRun(context.Context, *compose.PlannedRun, *compose.AuditEvent,
	func(compose.AuditEvent) error, func(string)) (compose.JobStatus, error) {
	return compose.JobStatus{Outcome: compose.JobApplied}, nil
}

func TestUpdateAllRoutes(t *testing.T) {
	admin := func(name string) bool { return name == "alex" }
	all := &updateall.Service{
		Updates: runFake{}, Stacks: runFake{}, Authorize: admin,
		Lock: func() (func(), bool) { return func() {}, true },
	}
	denied := 0
	s := &Server{ClientUID: uint32(os.Getuid()), ElevateAuthorize: admin, UpdateAll: all,
		UpdateAllAudit: func(ev updateall.AuditEvent) {
			if ev.Outcome == "denied" {
				denied++
			}
		}}
	c := NewClient(startServer(t, s))
	ctx := t.Context()

	var f *UpdateFailure
	if _, err := c.UpdateAllPrepare(ctx, "nope"); !errors.As(err, &f) || f.Status != http.StatusForbidden || denied != 1 {
		t.Fatalf("without grant: %v, %d denials", err, denied)
	}
	token, ok := s.elevations.issue("alex", time.Now())
	if !ok {
		t.Fatal("no grant")
	}
	if _, err := c.UpdateAllStatus(ctx, token, ""); !errors.As(err, &f) || f.Status != http.StatusNotFound || f.Code != "not_found" {
		t.Errorf("no run: %v", err)
	}
	id, err := c.UpdateAllPrepare(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	ready := func() *updateall.Status {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if !all.Wait(wctx) {
			t.Fatal("run did not end")
		}
		st, err := c.UpdateAllStatus(ctx, token, "")
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := ready()
	if st.JobID != id || st.ConfirmNonce == "" || len(st.Units) != 1 {
		t.Fatalf("status %+v", st)
	}

	h := s.Handler()
	uid := uint32(os.Getuid())
	for name, r := range map[string]struct {
		path, body string
		want       int
	}{
		"unknown field": {"/apply", `{"confirmNonce":"` + st.ConfirmNonce + `","units":["u1"],"x":1}`, 400},
		"too large":     {"/apply", `{` + strings.Repeat(" ", updateall.MaxApplyBody) + `}`, 400},
		"prepare body":  {"/prepare", `{}`, 400},
		"cancel id":     {"/x/cancel", "", 404},
	} {
		w := stackRouteRequest(t, h, uid, "POST", updateAllPath+r.path, token, r.body)
		if w.Code != r.want {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}

	req := &updateall.ApplyRequest{ConfirmNonce: st.ConfirmNonce, Units: []string{"u1"}}
	// Ending the Verwaltungszugriff drops the confirmation.
	if err := c.DropElevation(ctx, token); err != nil {
		t.Fatal(err)
	}
	old := token
	token, _ = s.elevations.issue("alex", time.Now())
	if _, err := c.UpdateAllApply(ctx, old, req); !errors.As(err, &f) || f.Code != "elevation_required" {
		t.Errorf("dropped grant: %v", err)
	}
	if _, err := c.UpdateAllApply(ctx, token, req); !errors.As(err, &f) || f.Code != updateall.CodeDenied {
		t.Errorf("new grant, old plan: %v", err)
	}

	if id, err = c.UpdateAllPrepare(ctx, token); err != nil {
		t.Fatal(err)
	}
	st = ready()
	req.ConfirmNonce = st.ConfirmNonce
	if got, err := c.UpdateAllApply(ctx, token, req); err != nil || got != id {
		t.Fatalf("apply: %q %v", got, err)
	}
	if st = ready(); st.Outcome != updateall.RunCompleted || st.Units[0].Outcome != updateall.UnitUpdated {
		t.Errorf("status %+v", st)
	}
	if _, err := c.UpdateAllCancel(ctx, token, id); err != nil {
		t.Errorf("cancel of a finished run: %v", err)
	}
}
