package updateall

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// Limits and timings of a run (spec §7).
const (
	prepareTimeout = 30 * time.Minute
	applyTimeout   = 2 * time.Hour
	nonceTTL       = 15 * time.Minute
	// prepares are limited helper-wide: their pulls and previews do not count
	// against the quotas of the user.
	preparesPerWindow = 3
	prepareWindow     = 10 * time.Minute
	pullBusyWait      = 10 * time.Minute
	pullBusyRetry     = 5 * time.Second
	listTimeout       = 13 * time.Second
	checkTimeout      = 85 * time.Second
	keptFor           = time.Hour
	// verifyWait is the waitSeconds of a container update.
	verifyWait = 30
)

// Updates is what a run needs of the update check.
type Updates interface {
	List(ctx context.Context) (*updatecheck.List, error)
	UpdateCandidate(ctx context.Context, containerID string) (dockeredit.UpdateCandidate, error)
	// RegistryPause is why the registry is not asked now, "" if it is.
	RegistryPause(domain string) string
}

// Containers is the update of a single container.
type Containers interface {
	PlanUpdate(ctx context.Context, user, id string, req *dockeredit.UpdatePreviewRequest) (*dockeredit.PlannedUpdate, *dockeredit.AuditEvent, error)
	StartUpdate(ctx context.Context, user string, p *dockeredit.PlannedUpdate,
		acknowledged []string) (func() (*dockeredit.JobStatus, error), *dockeredit.AuditEvent, error)
	DockerAlive(ctx context.Context) error
}

// Pulls is the image pull.
type Pulls interface {
	PullForRun(ctx context.Context, user, ref string) (*imagepull.Started, bool, error)
	Await(ctx context.Context, user, jobID string) (*imagepull.Status, error)
	Cancel(user, jobID string) error
}

// Stacks is the service update of a compose stack.
type Stacks interface {
	CheckRun(ctx context.Context, actor, name string, services []string, ev *compose.AuditEvent) (*compose.PlannedRun, error)
	DeployRun(ctx context.Context, prev *compose.PlannedRun, ev *compose.AuditEvent,
		record func(compose.AuditEvent) error, started func(jobID string)) (compose.JobStatus, error)
}

// Service runs "Alle aktualisieren". Set the fields before the first use; it
// is safe for concurrent use. One run exists at a time.
type Service struct {
	Updates Updates
	// Containers and Pulls are nil if the edit module or pulling is off;
	// single containers are left out then. Stacks nil leaves out stacks.
	Containers Containers
	Pulls      Pulls
	Stacks     Stacks
	// Lock takes the job lock the helper shares between all changing jobs.
	Lock func() (release func(), ok bool)
	// Authorize reports whether the user may still hold Verwaltungszugriff;
	// it is asked before every unit.
	Authorize func(user string) bool
	Audit     func(AuditEvent)
	// The events of the units, as their own operations record them.
	EditAudit    func(dockeredit.AuditEvent)
	ComposeAudit func(compose.AuditEvent)
	// ComposeAuditSync writes the record a deployment needs before it starts.
	ComposeAuditSync func(compose.AuditEvent) error
	Log              *slog.Logger
	Now              func() time.Time // nil = time.Now

	mu       sync.Mutex
	run      *run // the current or last run
	prepares []time.Time
	stopping bool
	wg       sync.WaitGroup
}

// run is one run. Its fields are guarded by Service.mu, except what only its
// goroutine touches (marked).
type run struct {
	status Status
	grant  [sha256.Size]byte
	// nonce confirms the plan, "" if there is none or it was used or dropped.
	nonce   string
	expires time.Time
	dropped bool // the grant of the preparing admin is gone
	cancel  bool
	// stop cancels the pull or check of the preparation.
	stop context.CancelFunc

	// plans hold what apply needs per unit ID. Written by the preparing
	// goroutine before the phase is ready, read by the applying one.
	plans map[string]*unitPlan
	// pathBytes counts the changed paths in the status.
	pathBytes int
}

type unitPlan struct {
	container *dockeredit.PlannedUpdate
	stack     *compose.PlannedRun
	id        string // container ID
	domains   []string
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) audit(ev AuditEvent) {
	if s.Audit != nil {
		s.Audit(ev)
	}
}

func (s *Service) editAudit(ev *dockeredit.AuditEvent) {
	if s.EditAudit != nil && ev != nil {
		s.EditAudit(*ev)
	}
}

func (s *Service) composeAudit(ev compose.AuditEvent) {
	if s.ComposeAudit != nil {
		s.ComposeAudit(ev)
	}
}

func randomID() string {
	var b [16]byte
	rand.Read(b[:]) // never fails (crypto/rand, Go 1.24+)
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func busy(err error) *Error {
	return &Error{Status: http.StatusConflict, Code: CodeBusy, RetryAfter: 5, Err: err}
}

func notFound() *Error { return &Error{Status: http.StatusNotFound, Code: CodeNotFound} }

// prune forgets a finished run after an hour, and an unconfirmed plan too.
// s.mu is held.
func (s *Service) prune(now time.Time) {
	r := s.run
	if r == nil {
		return
	}
	if r.status.FinishedAt != nil && now.Sub(*r.status.FinishedAt) >= keptFor ||
		r.status.Phase == PhaseReady && now.Sub(r.expires) >= keptFor {
		s.run = nil
	}
}

// Prepare reads what has an update and starts preparing the plan in the
// background (update.all.prepare). The caller verified the grant whose hash is
// grant.
func (s *Service) Prepare(ctx context.Context, user string, grant [sha256.Size]byte) (string, error) {
	ev := AuditEvent{Operation: OpPrepare, User: user}
	fail := func(e *Error) (string, error) {
		ev.Outcome = e.Code
		s.audit(ev)
		if e.Err != nil {
			s.log().Warn("update all: prepare refused", "code", e.Code, "error", e.Err)
		}
		return "", e
	}

	// Taken before the list is read, so two requests cannot start two runs.
	r, e := s.reserve(user, grant)
	if e != nil {
		return fail(e)
	}
	lctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	list, err := s.Updates.List(lctx)
	switch {
	case err != nil:
		s.abandon(r)
		return fail(&Error{Status: http.StatusServiceUnavailable, Code: CodeDockerUnavailable, Err: err})
	case !list.Enabled:
		s.abandon(r)
		return fail(&Error{Status: http.StatusUnprocessableEntity, Code: CodeCheckDisabled})
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		s.run = nil
		return fail(busy(errors.New("helper stopping")))
	}
	pctx, stop := context.WithTimeout(context.WithoutCancel(ctx), prepareTimeout)
	r.stop = stop
	if r.cancel {
		stop()
	}
	ev.JobID, ev.Outcome = r.status.JobID, "started"
	s.audit(ev)
	s.wg.Go(func() {
		defer stop()
		s.prepare(pctx, r, list)
	})
	return r.status.JobID, nil
}

// reserve makes the new run the current one, under the run and rate limits.
func (s *Service) reserve(user string, grant [sha256.Size]byte) (*run, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.stopping {
		return nil, busy(errors.New("helper stopping"))
	}
	if s.run != nil && (s.run.status.Phase == PhasePreparing || s.run.status.Phase == PhaseApplying) {
		return nil, busy(errors.New("a run is active"))
	}
	s.prepares = slices.DeleteFunc(s.prepares, func(at time.Time) bool { return now.Sub(at) >= prepareWindow })
	if len(s.prepares) >= preparesPerWindow {
		wait := prepareWindow - now.Sub(s.prepares[0])
		return nil, &Error{Status: http.StatusTooManyRequests, Code: CodeRateLimited,
			RetryAfter: int(wait/time.Second) + 1}
	}
	s.prepares = append(s.prepares, now)
	s.run = &run{grant: grant, plans: map[string]*unitPlan{}, status: Status{
		JobID: randomID(), Phase: PhasePreparing, StartedBy: user, StartedAt: now.UTC(),
		Units: []Unit{}, Skipped: []Skipped{},
	}}
	return s.run, nil
}

// abandon drops a reserved run that never started.
func (s *Service) abandon(r *run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == r {
		s.run = nil
	}
}

// end finishes r. s.mu is held.
func (s *Service) end(r *run, outcome, reason string) {
	at := s.now().UTC()
	r.status.Phase, r.status.Outcome, r.status.Reason, r.status.FinishedAt = PhaseDone, outcome, reason, &at
	r.nonce = ""
}

// Status returns the run id, "" the current one, as user sees it. Every admin
// with Verwaltungszugriff may read it; the caller verified that.
func (s *Service) Status(user string, grant [sha256.Size]byte, id string) (*Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(s.now())
	r := s.run
	if r == nil || id != "" && r.status.JobID != id {
		return nil, notFound()
	}
	out := r.status
	out.Units = append([]Unit{}, r.status.Units...)
	out.Skipped = append([]Skipped{}, r.status.Skipped...)
	if r.status.Phase == PhaseReady && r.nonce != "" && s.now().Before(r.expires) &&
		user == r.status.StartedBy && subtle.ConstantTimeCompare(grant[:], r.grant[:]) == 1 {
		expires := r.expires.UTC()
		out.ConfirmNonce, out.ExpiresAt = r.nonce, &expires
	}
	return &out, nil
}

// Cancel stops the run id: a preparation at once, with its pull; a running
// apply between two units (update.all cancel). Every admin with
// Verwaltungszugriff may do it; the caller verified that.
func (s *Service) Cancel(user, id string) error {
	ev := AuditEvent{Operation: OpCancel, User: user, JobID: id}
	s.mu.Lock()
	s.prune(s.now())
	r := s.run
	if r == nil || r.status.JobID != id {
		s.mu.Unlock()
		ev.Outcome, ev.JobID = CodeNotFound, ""
		s.audit(ev)
		return notFound()
	}
	defer s.mu.Unlock()
	ev.Starter, ev.Outcome = r.status.StartedBy, "success"
	if r.status.Phase == PhaseDone {
		ev.Outcome = "not_running"
	}
	s.audit(ev) // before the end record the cancel leads to
	switch r.status.Phase {
	case PhaseDone:
	case PhaseReady:
		s.auditEnd(r, RunCancelled, ReasonCancelled)
		s.end(r, RunCancelled, ReasonCancelled)
	default:
		r.cancel = true
		if r.status.Phase == PhasePreparing && r.stop != nil {
			r.stop()
		}
	}
	return nil
}

// DropGrant invalidates the confirmation of an elevation grant. A running
// apply goes on.
func (s *Service) DropGrant(grant [sha256.Size]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.run; r != nil && subtle.ConstantTimeCompare(grant[:], r.grant[:]) == 1 {
		r.nonce, r.dropped = "", true
	}
}

// Interrupt stops the run because the helper is stopping: no further unit
// starts, and no new run. Nothing is continued after a restart.
func (s *Service) Interrupt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopping = true
	if r := s.run; r != nil && r.status.Phase == PhasePreparing && r.stop != nil {
		r.stop()
	}
}

// Wait waits until the goroutine of the run ended or ctx is done; it reports
// whether it ended.
func (s *Service) Wait(ctx context.Context) bool {
	done := make(chan struct{})
	go func() { // ends with the run, which the helper interrupted
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}
