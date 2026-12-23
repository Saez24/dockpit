package compose

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"
)

// jobFile marks a running job, so a restart of the helper finds it. It holds no
// value.
type jobFile struct {
	Version   int       `json:"version"`
	JobID     string    `json:"jobId"`
	Stack     string    `json:"stack"`
	User      string    `json:"user"`
	StartedAt time.Time `json:"startedAt"`
	// Kind is empty for a deployment.
	Kind string `json:"kind,omitempty"`
	// Services are those of a service update.
	Services []string `json:"services,omitempty"`
}

const (
	jobFileName = "job.json"
	maxJobFile  = 16 << 10
)

// reDeployedFile matches the files of a deployed state, also of older ones.
var reDeployedFile = regexp.MustCompile(`^deployed(-[A-Za-z0-9_-]{22})?\.(json|env)$`)

// deployedFiles names the model and the env file of the state a job left.
func deployedFiles(state string) (model, env string) {
	return "deployed-" + state + ".json", "deployed-" + state + ".env"
}

// same reports whether both checks saw the same things.
func (c *checked) same(o *checked) bool {
	return c.Name == o.Name && c.Source == o.Source && c.Revision == o.Revision && c.VarsRevision == o.VarsRevision &&
		c.Pull == o.Pull && c.WaitSeconds == o.WaitSeconds && c.ModelHash == o.ModelHash &&
		c.WarningsHash == o.WarningsHash && c.InputsHash == o.InputsHash && c.StateDigest == o.StateDigest &&
		slices.Equal(c.Profiles, o.Profiles) && slices.Equal(c.NeedsAck, o.NeedsAck) &&
		slices.Equal(c.TakeoverIDs, o.TakeoverIDs) && slices.Equal(c.MissingNetworks, o.MissingNetworks) &&
		slices.Equal(c.MissingVolumes, o.MissingVolumes) && c.State == o.State && maps.Equal(c.Pins, o.Pins) &&
		slices.Equal(c.Registries, o.Registries) && slices.Equal(c.Selected, o.Selected) &&
		slices.Equal(c.Added, o.Added) && slices.Equal(c.Stopped, o.Stopped)
}

// confirmed reports why the request does not confirm what the check asked for.
func (c *checked) confirmed(in DeployRequest) error {
	for _, need := range c.NeedsAck {
		if !slices.Contains(in.Acknowledged, need) {
			return fail(CodeAckRequired, "", nil)
		}
	}
	// Replacing foreign containers takes the typed name (F-3).
	if slices.Contains(c.NeedsAck, AckTakeover) && in.ConfirmName != c.Name {
		return fail(CodeDenied, "", errors.New("confirmation name mismatch"))
	}
	return nil
}

func newJobID() string {
	var b [16]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// Deploy repeats the check a nonce confirmed and, if nothing changed, starts
// the job that deploys the checked model (spec §8). record writes the start
// record before anything is changed; if it fails, nothing is run.
func (s *Service) Deploy(ctx context.Context, actor string, grantHash [sha256.Size]byte, name string,
	in DeployRequest, ev *AuditEvent, record func(AuditEvent) error) (DeployResult, error) {
	var none DeployResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	a, err := s.account(actor, CodeFileUnreadable)
	if err != nil {
		return none, err
	}
	plan, err := s.nonces.Take(in.ConfirmNonce, actor, grantHash, kindCheck, name, s.now())
	if err != nil {
		return none, fail(CodeDenied, "", err)
	}
	bound, ok := plan.Compose.(*checked)
	if !ok {
		return none, fail(CodeInternal, "", errors.New("nonce without check"))
	}
	ev.NeedsAck = bound.NeedsAck
	if bound.Selected != nil {
		ev.Services = (&Selection{Selected: bound.Selected, Added: bound.Added}).all()
	}
	// A refusal of the repeated check names what had been asked for.
	defer func() {
		if ev.NeedsAck == nil {
			ev.NeedsAck = bound.NeedsAck
		}
	}()
	if err := bound.confirmed(in); err != nil {
		return none, err
	}

	// From here on the stack cannot be changed by another request.
	release, err := s.acquire(name)
	if err != nil {
		return none, err
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()

	// For the source "deployed", revision and profiles come from the state.
	req := CheckRequest{Source: bound.Source, Revision: bound.Revision, Profiles: slices.Clone(bound.Profiles),
		Pull: bound.Pull, WaitSeconds: bound.WaitSeconds, Services: slices.Clone(bound.Selected)}
	ev.Source, ev.Pull, ev.Profiles = req.Source, req.Pull, req.Profiles
	ev.NeedsAck = nil // assess names them again
	as, err := s.assess(ctx, a, name, req, ev)
	if e, ok := errors.AsType[*Error](err); ok && e.Code == CodeRevision {
		return none, fail(CodeConflict, "", errors.New("file changed since the check"))
	}
	if err != nil {
		return none, err
	}
	if len(as.result.Findings) > 0 {
		return none, &Error{Code: CodeInvalid, Findings: as.result.Findings}
	}
	if !bound.same(as.bound) {
		return none, fail(CodeConflict, "", errors.New("state changed since the check"))
	}
	j, err := s.startDeploy(a, name, as, req, bound.TakeoverIDs, release, ev, record)
	if err != nil {
		return none, err
	}
	started = true
	return DeployResult{JobID: j.id}, nil
}

// startDeploy records and launches the job for a judged model. release
// follows the end of the job; on an error it is not called.
func (s *Service) startDeploy(a account, name string, as *assessment, req CheckRequest, takeoverIDs []string,
	release func(), ev *AuditEvent, record func(AuditEvent) error) (*job, error) {
	socket, gid, ok := s.socket()
	if !ok {
		return nil, fail(CodeUnavailable, ReasonDockerSocket, nil)
	}

	j := &job{id: newJobID(), user: a.name, stack: name, kind: KindDeploy}
	marker, err := encodeJSON(jobFile{Version: 1, JobID: j.id, Stack: name, User: a.name, StartedAt: s.now().UTC(),
		Services: ev.Services})
	if err == nil {
		err = s.store.write(name, jobFileName, marker)
	}
	if err != nil {
		return nil, fail(CodeStorage, "", err)
	}
	drop := func() {
		if err := s.store.remove(name, jobFileName); err != nil {
			s.log.Error("compose job file not removed", "stack", name, "error", err)
		}
	}
	forceRecreate, pull := as.result.Plan.ForceRecreate, req.Pull
	if req.Source == SourceDeployed && pull == PullMissing {
		// Bringing the deployed state back fetches nothing (E-6).
		pull = PullNever
	}
	// The audit names what Compose is told, not what was asked for.
	ev.Pull = pull
	ev.JobID, ev.DraftAuthor = j.id, as.draftAuthor
	start := *ev
	start.Operation, start.Outcome = OpDeployStart, OutcomeSuccess
	if record == nil {
		drop()
		return nil, fail(CodeInternal, "", errors.New("no audit"))
	}
	if err := record(start); err != nil {
		drop()
		return nil, fail(CodeInternal, "", fmt.Errorf("audit: %w", err))
	}

	j.phase, j.force = PhaseFolders, forceRecreate
	j.started = s.now().UTC()
	j.services = []ServiceStatus{}
	for _, svc := range as.services {
		j.services = append(j.services, ServiceStatus{Name: svc.name, State: ServiceUnknown, Expected: svc.replicas})
	}
	d := &deployment{
		actor: a, job: j, as: as, ev: *ev, takeover: takeoverIDs,
		confirmed: slices.Concat(as.project.takeoverIDs(), takeoverIDs),
		wait:      time.Duration(req.WaitSeconds) * time.Second, gid: gid,
		plan: upPlan{Name: name, Dir: as.project.Dir, Profiles: req.Profiles, Pull: pull,
			ForceRecreate: forceRecreate, Socket: socket, HelperSocket: s.helperSocket, Model: as.model,
			Auth: !as.auth.IsZero()},
	}
	if sel := as.result.Selection; sel != nil {
		d.plan.Stopped = sel.Stopped
		for _, svc := range sel.all() {
			if !slices.Contains(sel.Stopped, svc) {
				d.plan.Services = append(d.plan.Services, svc)
			}
		}
	}

	if !s.launch(j, release, func(ctx context.Context) { s.runJob(ctx, d) }) {
		drop()
		return nil, &Error{Code: CodeBusy, RetryAfter: 5}
	}
	return j, nil
}

// acquire takes the job lock for the stack name. release frees it again.
func (s *Service) acquire(name string) (release func(), err error) {
	busy := &Error{Code: CodeBusy, RetryAfter: 5}
	unlock, ok := s.lock()
	if !ok {
		return nil, busy
	}
	clearActive, err := s.hold(name)
	if err != nil {
		unlock()
		return nil, err
	}
	// A job clears the stack itself before it publishes its outcome; clearing
	// it again here happens before the lock is free for another one.
	return func() {
		clearActive()
		unlock()
	}, nil
}

// hold marks name as the stack a job works on. The job lock is held.
func (s *Service) hold(name string) (release func(), err error) {
	// Only with the lock: recovering stops the units of a job.
	if s.recovering.Load() && !s.recover() {
		return nil, &Error{Code: CodeBusy, RetryAfter: 5}
	}
	s.setActive(name)
	return func() { s.setActive("") }, nil
}

// launch registers j and runs it in the background; release follows its end.
// It reports false while the helper is stopping.
func (s *Service) launch(j *job, release func(), run func(context.Context)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return false
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	j.cancel, j.ended = cancel, make(chan struct{})
	s.pruneJobs()
	s.jobs[j.id] = j
	s.wg.Go(func() {
		defer close(j.ended)
		defer release()
		run(ctx)
	})
	return true
}

// setActive names the stack a job works on, or none.
func (s *Service) setActive(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = name
}

// idle refuses a change of the stack a job works on. The caller holds mu.
func (s *Service) idle(name string) error {
	if s.active == name {
		return &Error{Code: CodeBusy, RetryAfter: 5}
	}
	return nil
}
