package compose

import (
	"context"
	"errors"
	"slices"
	"time"
)

// runCheckTimeout bounds the repeated check of a run, like that of a check
// request.
const runCheckTimeout = 85 * time.Second

// Service updates of a helper run ("Alle aktualisieren", registry spec §7):
// the same check and the same job as a single update of the deployed state
// with pull "always", without the quota of the user's checks and without a
// nonce. The run keeps the plan itself and holds the job lock across its
// units.

// PlannedRun is a checked service update a helper run keeps instead of a
// nonce.
type PlannedRun struct {
	Result CheckResult

	actor string
	bound *checked
	// warnings are those of the check, by code, service and value.
	warnings []deployedWarning
}

// CheckRun is [Service.Check] of the deployed state for the services, for a
// helper run. It changes nothing.
func (s *Service) CheckRun(ctx context.Context, actor, name string, services []string, ev *AuditEvent) (*PlannedRun, error) {
	as, err := s.assessRun(ctx, actor, name, services, ev)
	if err != nil {
		return nil, err
	}
	return &PlannedRun{Result: as.result, actor: actor, bound: as.bound, warnings: as.record.Warnings}, nil
}

func (s *Service) assessRun(ctx context.Context, actor, name string, services []string, ev *AuditEvent) (*assessment, error) {
	if !ValidName(name) {
		return nil, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	in := CheckRequest{Source: SourceDeployed, Pull: PullAlways, Services: slices.Clone(services)}
	// An empty list must never mean the whole stack.
	if len(services) == 0 || in.normalize() != nil {
		return nil, fail(CodeBadRequest, "", errors.New("services"))
	}
	ev.Source, ev.Pull, ev.Services = in.Source, in.Pull, in.Services
	if a := s.Availability(ctx); !a.OK {
		return nil, fail(CodeUnavailable, a.Reason, nil)
	}
	a, err := s.account(actor, CodeFileUnreadable)
	if err != nil {
		return nil, err
	}
	start := s.now()
	defer func() { ev.DurationMS = s.now().Sub(start).Milliseconds() }()
	return s.assess(ctx, a, name, in, ev)
}

// sameRun reports whether the run of now is the one of prev: the same state,
// and no warning or confirmation that prev did not have. A warning that went
// away is no change.
func sameRun(prev, now *PlannedRun) bool {
	cp := *now.bound
	cp.WarningsHash, cp.NeedsAck = prev.bound.WarningsHash, prev.bound.NeedsAck
	return prev.bound.same(&cp) &&
		!slices.ContainsFunc(now.bound.NeedsAck, func(n string) bool { return !slices.Contains(prev.bound.NeedsAck, n) }) &&
		!slices.ContainsFunc(now.warnings, func(w deployedWarning) bool { return !slices.Contains(prev.warnings, w) })
}

// DeployRun repeats the check of prev and, if nothing changed, deploys it and
// waits for the end of the job. The caller holds the job lock and has made
// sure that every entry of prev.Result.NeedsAck is confirmed. record writes
// the start record before anything is changed. An error means that no job
// ran; started is told the job ID as soon as there is one.
func (s *Service) DeployRun(ctx context.Context, prev *PlannedRun, ev *AuditEvent,
	record func(AuditEvent) error, started func(jobID string)) (JobStatus, error) {
	var none JobStatus
	name, bound := prev.bound.Name, prev.bound
	ev.Stack = name
	// A takeover needs the typed name; it never runs here (F-3).
	if slices.Contains(bound.NeedsAck, AckTakeover) || slices.Contains(bound.NeedsAck, AckForeignDraft) ||
		len(prev.Result.Findings) > 0 {
		return none, fail(CodeDenied, "", errors.New("unit needs its own confirmation"))
	}
	release, err := s.hold(name)
	if err != nil {
		return none, err
	}
	launched := false
	defer func() {
		if !launched {
			release()
		}
	}()
	cctx, cancel := context.WithTimeout(ctx, runCheckTimeout)
	defer cancel()
	as, err := s.assessRun(cctx, prev.actor, name, bound.Selected, ev)
	if e, ok := errors.AsType[*Error](err); ok && e.Code == CodeRevision {
		return none, fail(CodeConflict, "", errors.New("file changed since the check"))
	}
	if err != nil {
		return none, err
	}
	if len(as.result.Findings) > 0 {
		return none, &Error{Code: CodeInvalid, Findings: as.result.Findings}
	}
	now := &PlannedRun{Result: as.result, actor: prev.actor, bound: as.bound, warnings: as.record.Warnings}
	if !sameRun(prev, now) {
		return none, fail(CodeConflict, "", errors.New("state changed since the check"))
	}
	a, err := s.account(prev.actor, CodeFileUnreadable)
	if err != nil {
		return none, err
	}
	ev.NeedsAck = as.bound.NeedsAck
	req := CheckRequest{Source: SourceDeployed, Revision: as.bound.Revision, Profiles: slices.Clone(as.bound.Profiles),
		Pull: PullAlways, WaitSeconds: as.bound.WaitSeconds, Services: slices.Clone(as.bound.Selected)}
	j, err := s.startDeploy(a, name, as, req, nil, release, ev, record)
	if err != nil {
		return none, err
	}
	launched = true
	if started != nil {
		started(j.id)
	}
	<-j.ended
	return j.status(0), nil
}

// TryJobLock takes the job lock the stacks share with the other changing jobs
// of the helper.
func (s *Service) TryJobLock() (release func(), ok bool) { return s.lock() }
