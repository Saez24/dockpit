package updateall

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Apply starts the units of the plan the admin chose (update.all.apply). Every
// warning of every chosen unit must be acknowledged, otherwise nothing starts.
// The caller verified the grant whose hash is grant. The job lock is held
// until the run ends.
func (s *Service) Apply(user string, grant [sha256.Size]byte, req *ApplyRequest) (string, error) {
	ev := AuditEvent{Operation: OpStart, User: user}
	fail := func(status int, code string, err error) (string, error) {
		ev.Outcome = code
		s.audit(ev)
		if err != nil {
			s.log().Warn("update all: apply refused", "code", code, "error", err)
		}
		return "", &Error{Status: status, Code: code, Err: err}
	}
	release, ok := s.Lock()
	if !ok {
		// The confirmation stays: nothing was looked at.
		return fail(http.StatusConflict, CodeBusy, errors.New("another job holds the job lock"))
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()

	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.run
	// The confirmation is used up by the first attempt with it.
	if s.stopping || r == nil || r.status.Phase != PhaseReady || r.nonce == "" || user != r.status.StartedBy ||
		subtle.ConstantTimeCompare(grant[:], r.grant[:]) != 1 ||
		subtle.ConstantTimeCompare([]byte(req.ConfirmNonce), []byte(r.nonce)) != 1 {
		return fail(http.StatusForbidden, CodeDenied, errors.New("confirmation invalid"))
	}
	r.nonce = ""
	ev.JobID = r.status.JobID
	if !s.now().Before(r.expires) {
		return fail(http.StatusForbidden, CodeDenied, errors.New("confirmation expired"))
	}
	acknowledged := map[string][]string{}
	for _, a := range req.Acknowledged {
		acknowledged[a.Unit] = a.Codes
	}
	for _, id := range req.Units {
		if r.plans[id] == nil {
			return fail(http.StatusUnprocessableEntity, CodeInvalidInput, errors.New("unit not in the plan"))
		}
	}
	for i := range r.status.Units {
		u := &r.status.Units[i]
		if !slices.Contains(req.Units, u.ID) {
			continue
		}
		if slices.ContainsFunc(u.Acknowledge, func(c string) bool { return !slices.Contains(acknowledged[u.ID], c) }) {
			return fail(http.StatusConflict, CodeAckRequired, errors.New("warning not acknowledged"))
		}
		ev.Units = append(ev.Units, u.Kind+":"+u.Name)
	}
	for i := range r.status.Units {
		if u := &r.status.Units[i]; !slices.Contains(req.Units, u.ID) {
			u.Outcome, u.Reason = UnitSkipped, ReasonNotSelected
		}
	}
	r.status.Phase = PhaseApplying
	ev.Outcome = "success"
	s.audit(ev) // before the run can write its end record
	started = true
	s.wg.Go(func() { s.apply(r, release) })
	return r.status.JobID, nil
}

// apply works the chosen units off, one after the other, and releases the job
// lock at the end.
func (s *Service) apply(r *run, release func()) {
	deadline := s.now().Add(applyTimeout)
	s.mu.Lock()
	user, count := r.status.StartedBy, len(r.status.Units)
	s.mu.Unlock()

	// halt ends the run; composeHalt ends the compose units only.
	halt, composeHalt := "", false
	// paused are the registries this run must not ask again.
	paused := map[string]string{}
	for i := range count {
		s.mu.Lock()
		u := r.status.Units[i]
		cancelled, stopping := r.cancel, s.stopping
		s.mu.Unlock()
		if u.Outcome != "" {
			continue // not chosen
		}
		p := r.plans[u.ID]
		notRun := ""
		switch {
		case stopping:
			notRun = ReasonShutdown
		case cancelled:
			notRun = ReasonCancelled
		case halt != "":
			notRun = halt
		case !s.now().Before(deadline):
			notRun = ReasonTimeout
		case !s.Authorize(user):
			notRun = ReasonNotAuthorized
		case composeHalt && u.Kind == KindStack:
			notRun = ReasonVerify
		}
		if notRun != "" {
			s.done(r, i, UnitNotRun, notRun)
			continue
		}
		if reason := s.pausedReason(paused, p.domains); reason != "" {
			s.done(r, i, UnitSkipped, reason)
			continue
		}
		var res unitResult
		if u.Kind == KindStack {
			res = s.applyStack(r, i, user, p)
			composeHalt = composeHalt || res.verifyFailed
		} else {
			res = s.applyContainer(r, i, user, u.Acknowledge, p, paused)
		}
		halt = res.halt
		s.done(r, i, res.outcome, res.reason)
	}
	release()

	s.mu.Lock()
	defer s.mu.Unlock()
	outcome, reason := RunCompleted, ""
	switch {
	case halt != "":
		outcome, reason = RunFailed, halt
	case s.stopping:
		outcome, reason = RunInterrupted, ReasonShutdown
	case r.cancel:
		outcome, reason = RunCancelled, ReasonCancelled
	}
	s.auditEnd(r, outcome, reason) // before the run counts as done
	s.end(r, outcome, reason)
}

// maxUnitRecords bounds the unit records of one audit event in bytes, so that
// its line stays below the 32 KiB of the other audit lines.
const maxUnitRecords = 24 << 10

// auditEnd records the end of a run with every unit as
// kind:name=outcome/reason. A unit that never got an outcome was not run for
// the reason of the run. s.mu is held.
func (s *Service) auditEnd(r *run, outcome, reason string) {
	ev := AuditEvent{Operation: OpEnd, User: r.status.StartedBy, JobID: r.status.JobID, Outcome: outcome, Reason: reason}
	size := 0
	for _, u := range r.status.Units {
		result, why := u.Outcome, u.Reason
		if result == "" {
			result, why = UnitNotRun, reason
		}
		switch result {
		case UnitUpdated:
			ev.Updated++
		case UnitRolledBack:
			ev.RolledBack++
		case UnitFailed:
			ev.Failed++
		case UnitSkipped:
			ev.Skipped++
		case UnitNotRun:
			ev.NotRun++
		}
		if why != "" && !ValidCode(why) {
			why = ReasonError
		}
		record := u.Kind + ":" + u.Name + "=" + result + "/" + why
		if size += len(record); size > maxUnitRecords {
			ev.UnitsDropped++
			continue
		}
		ev.Units = append(ev.Units, record)
	}
	s.audit(ev)
}

// done publishes the end of unit i.
func (s *Service) done(r *run, i int, outcome, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := &r.status.Units[i]
	u.Step, u.Outcome, u.Reason = "", outcome, reason
}

func (s *Service) progress(r *run, i int, change func(u *Unit)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&r.status.Units[i])
}

type unitResult struct {
	outcome, reason string
	halt            string
	verifyFailed    bool
}

// refused is a unit whose repeated check did not pass: nothing was changed.
func (s *Service) refused(ctx context.Context, reason string) unitResult {
	if reason == CodeDockerUnavailable || s.dockerGone(ctx) {
		return unitResult{outcome: UnitSkipped, reason: CodeDockerUnavailable, halt: CodeDockerUnavailable}
	}
	res := unitResult{outcome: UnitSkipped, reason: reason}
	if reason == CodeInsufficientSpace {
		res.halt = reason
	}
	return res
}

// applyContainer checks the container again and runs the update job of a
// single update. A different state or a new warning skips it.
func (s *Service) applyContainer(r *run, i int, user string, acknowledged []string, p *unitPlan,
	paused map[string]string) unitResult {
	ctx := context.Background() // the run outlives its request
	s.progress(r, i, func(u *Unit) { u.Step = StepCheck })
	prev := p.container.Preview
	now, ev, err := s.Containers.PlanUpdate(ctx, user, p.id,
		&dockeredit.UpdatePreviewRequest{RemoteDigest: prev.Update.RemoteDigest, WaitSeconds: verifyWait})
	s.editAudit(ev)
	if err != nil {
		reason, checkCode := editFailed(err)
		for _, d := range p.domains {
			pauseReason(paused, d, checkCode)
		}
		return s.refused(ctx, reason)
	}
	// The tag may have moved to the new image by an earlier unit of the same
	// reference; anything else it can point at is a new warning.
	res := now.Preview
	if !res.Impact.WillStart {
		return s.refused(ctx, ReasonStopped)
	}
	if now.Revision() != p.container.Revision() || !now.SameObjects(p.container) ||
		res.Update.OldImageID != prev.Update.OldImageID ||
		res.Update.NewImageID != prev.Update.NewImageID ||
		slices.ContainsFunc(res.Warnings, func(w string) bool { return !slices.Contains(prev.Warnings, w) }) {
		return s.refused(ctx, CodeConflict)
	}
	// The check can take long: a helper that started to stop meanwhile
	// replaces no container. A cancel by an admin lets this unit end.
	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return unitResult{outcome: UnitNotRun, reason: ReasonShutdown}
	}
	job, start, err := s.Containers.StartUpdate(ctx, user, now, acknowledged)
	s.editAudit(start)
	if err != nil {
		reason, _ := editFailed(err)
		return s.refused(ctx, reason)
	}
	s.progress(r, i, func(u *Unit) { u.Step, u.JobID = StepUpdate, start.JobID })
	st, err := job()
	switch {
	case err != nil || st.Outcome == nil:
		s.log().Error("update all: update job without outcome", "container", p.id, "error", err)
		return unitResult{outcome: UnitFailed, reason: ReasonError, halt: CodeRollbackFailed}
	case *st.Outcome == dockeredit.OutcomeApplied:
		return unitResult{outcome: UnitUpdated}
	case *st.Outcome == dockeredit.OutcomeRolledBack:
		res := unitResult{outcome: UnitRolledBack}
		if s.dockerGone(ctx) {
			res.reason, res.halt = CodeDockerUnavailable, CodeDockerUnavailable
		}
		return res
	}
	return unitResult{outcome: UnitFailed, reason: CodeRollbackFailed, halt: CodeRollbackFailed}
}

// applyStack checks the stack again and runs the deploy job of a service
// update.
func (s *Service) applyStack(r *run, i int, user string, p *unitPlan) unitResult {
	ctx := context.Background() // the run outlives its request
	s.progress(r, i, func(u *Unit) { u.Step = StepCheck })
	ev := &compose.AuditEvent{Operation: compose.OpDeploy, User: user}
	record := func(start compose.AuditEvent) error {
		if s.ComposeAuditSync == nil {
			return errors.New("no audit")
		}
		return s.ComposeAuditSync(start)
	}
	st, err := s.Stacks.DeployRun(ctx, p.stack, ev, record, func(jobID string) {
		s.progress(r, i, func(u *Unit) { u.Step, u.JobID = StepUpdate, jobID })
	})
	if err != nil {
		code := composeFailed(ev, err)
		s.composeAudit(*ev)
		s.log().Warn("update all: stack update refused", "error", err)
		return s.refused(ctx, code)
	}
	if st.Outcome == compose.JobApplied {
		return unitResult{outcome: UnitUpdated}
	}
	reason := st.Reason
	if reason == "" {
		reason = st.Outcome // cancelled or interrupted
	}
	res := unitResult{outcome: UnitFailed, reason: reason, verifyFailed: st.Reason == compose.JobReasonVerify}
	if s.dockerGone(ctx) {
		res.reason, res.halt = CodeDockerUnavailable, CodeDockerUnavailable
	}
	return res
}

// sleep waits for d; false if ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
