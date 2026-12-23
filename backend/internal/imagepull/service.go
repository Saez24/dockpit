package imagepull

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Job retention and rate limit (spec §5).
const (
	maxJobsKept  = 16
	jobsKeptFor  = time.Hour
	ratePerMin   = 3
	rateInterval = time.Minute / ratePerMin
	checkTimeout = 15 * time.Second
)

// rePlatform bounds Os and Arch from GET /version.
var rePlatform = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// Error is a classified failure of a pull operation. Status is the HTTP
// status for the helper socket; Err holds details for the helper log only.
type Error struct {
	Status     int
	Code       string
	Violations []dockeredit.Violation
	ImageID    string
	Err        error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}

func (e *Error) Unwrap() error { return e.Err }

func pullErr(status int, code string, err error) *Error {
	return &Error{Status: status, Code: code, Err: err}
}

// Service runs image pulls (spec §5, §6). It is safe for concurrent use.
// Pulls stay off until [Service.Start]; after the context given to Start
// ends, running pulls are cancelled with code shutdown and [Service.Wait]
// returns once every job wrote its end audit record (IP-11).
type Service struct {
	Engine Engine
	Space  SpaceProbe
	// Registries comes from the host policy (spec §4.2): nil means the key
	// is missing or the policy was rejected, empty means pulling is off.
	Registries *[]string
	// Credentials are the stored registry logins; nil means none. A registry
	// with a login is allowed too (registry spec §3.1).
	Credentials *registryauth.Store
	// PolicyRejected reports that the policy file was rejected; config
	// reports "unavailable" then.
	PolicyRejected bool
	Log            *slog.Logger
	// Audit receives every audit event of the pull operations.
	Audit func(AuditEvent)
	Now   func() time.Time // nil = time.Now
	// Pulled, if set, is told the repo@digest reference of every image a
	// successful pull loaded (never image_present).
	Pulled func(repoDigest string)

	// run is the helper-wide pull lock (pulls.run, spec §6.1). Pull takes
	// it with TryLock; the job releases it in its end state. It is
	// separate from the edit job lock.
	run sync.Mutex

	mu      sync.Mutex
	base    context.Context
	jobs    map[string]*job
	buckets map[string]bucket
	wg      sync.WaitGroup
}

type bucket struct {
	tokens float64
	last   time.Time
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
		ev.Bound()
		s.Audit(ev)
	}
}

// Start enables pulls. Jobs run until ctx ends; then they are cancelled
// with code shutdown.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.base = ctx
}

// Wait blocks until every job goroutine ended.
func (s *Service) Wait() { s.wg.Wait() }

// registries returns the allowed registries, read on every call, and whether
// pulling is on.
func (s *Service) registries() ([]string, bool) {
	if s.PolicyRejected {
		return nil, false
	}
	regs := registryauth.Effective(s.Registries, s.Credentials.Domains())
	return regs, len(regs) > 0
}

// Config returns whether pulling is enabled and the allowed registries.
func (s *Service) Config() Config {
	if s.PolicyRejected {
		return Config{Registries: []string{}, Reason: ReasonUnavailable}
	}
	regs, on := s.registries()
	switch {
	case on:
		return Config{Enabled: true, Registries: regs}
	case s.Registries == nil:
		return Config{Registries: []string{}, Reason: ReasonNotConfigured}
	}
	return Config{Registries: []string{}, Reason: ReasonEmpty}
}

// take consumes a start token of user (3 per minute, spec §5).
func (s *Service) take(user string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buckets == nil {
		s.buckets = map[string]bucket{}
	}
	for u, b := range s.buckets { // drop full buckets so the map stays small
		if u != user && b.tokens+now.Sub(b.last).Seconds()/rateInterval.Seconds() >= ratePerMin {
			delete(s.buckets, u)
		}
	}
	b, ok := s.buckets[user]
	if !ok {
		b = bucket{tokens: ratePerMin, last: now}
	}
	b.tokens = min(ratePerMin, b.tokens+now.Sub(b.last).Seconds()/rateInterval.Seconds())
	b.last = now
	if b.tokens < 1 {
		s.buckets[user] = b
		return false
	}
	b.tokens--
	s.buckets[user] = b
	return true
}

// Pull runs the checks of spec §5.1 (steps 1-8; step 0 is the caller's)
// and starts a job. created is false when the running pull of the same
// user and canonical reference is returned instead (200, idempotent).
// Every outcome is audited here.
func (s *Service) Pull(ctx context.Context, user, ref string) (res *Started, created bool, err error) {
	return s.start(ctx, user, ref, true)
}

// PullForRun is [Service.Pull] for a helper run over many units (registry
// spec §7): it does not count against the start quota of the user. Every
// other check, the single pull lock and the audit are the same.
func (s *Service) PullForRun(ctx context.Context, user, ref string) (res *Started, created bool, err error) {
	return s.start(ctx, user, ref, false)
}

// Await blocks until the job of user ended or ctx is done, and returns its
// status.
func (s *Service) Await(ctx context.Context, user, jobID string) (*Status, error) {
	s.mu.Lock()
	j, ok := s.jobs[jobID]
	s.mu.Unlock()
	if !ok || j.user != user {
		return nil, pullErr(http.StatusNotFound, CodeNotFound, nil)
	}
	select {
	case <-j.finished:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return j.status.clone(), nil
}

func (s *Service) start(ctx context.Context, user, ref string, counted bool) (res *Started, created bool, err error) {
	ev := AuditEvent{Operation: OpStart, User: user}
	fail := func(outcome string, e *Error) (*Started, bool, error) {
		ev.Outcome = outcome
		if ev.Code == "" {
			ev.Code = e.Code
		}
		s.audit(ev)
		if e.Err != nil {
			s.log().Warn("image pull refused", "code", e.Code, "ref", ev.Ref, "error", e.Err)
		}
		return nil, false, e
	}
	// 1: rate limit.
	if counted && !s.take(user, s.now()) {
		return fail(CodeRateLimited, pullErr(http.StatusTooManyRequests, CodeRateLimited, nil))
	}
	// 2: registries set and not empty (spec §4.3).
	regs, on := s.registries()
	s.mu.Lock()
	base := s.base
	s.mu.Unlock()
	if !on || base == nil {
		s.log().Info("image pull refused: registries not set or pulls not started")
		return fail(CodePullUnsupported, pullErr(http.StatusUnprocessableEntity, CodePullUnsupported, nil))
	}
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	// 3: API >= 1.44, host platform.
	v, verr := s.Engine.Version(cctx)
	if verr != nil || !apiOK(v) || !rePlatform.MatchString(v.Os) || !rePlatform.MatchString(v.Arch) {
		return fail(CodePullUnsupported, pullErr(http.StatusUnprocessableEntity, CodePullUnsupported,
			fmt.Errorf("docker version %q/%q os %q arch %q: %w", v.APIVersion, v.MinAPIVersion, v.Os, v.Arch, verr)))
	}
	// 4: normalisation and invariant (spec §4.1).
	p, vs := dockeredit.NormalizePullRef(ref, regs)
	if len(vs) > 0 {
		code := vs[0].Code
		outcome := code
		if code == dockeredit.CodeRefInvalid {
			outcome = "invalid" // never the raw input (IP-11)
		} else {
			ev.Ref = dockeredit.SanitizeRef(ref)
		}
		ev.Code = code
		e := pullErr(http.StatusUnprocessableEntity, CodeInvalidInput, nil)
		e.Violations = vs
		return fail(outcome, e)
	}
	ev.Ref, ev.Registry, ev.PinnedByDigest, ev.Tag, ev.Digest = p.Canonical, p.Domain, p.PinnedByDigest, p.Tag, p.Digest
	// 4a: insecure registry (IP-12).
	info, ierr := s.Engine.Info(cctx)
	if ierr != nil {
		return fail(CodePullUnsupported, pullErr(http.StatusUnprocessableEntity, CodePullUnsupported, fmt.Errorf("docker info: %w", ierr)))
	}
	if rc := info.RegistryConfig; rc != nil {
		if ic, ok := rc.IndexConfigs[p.Domain]; ok && !ic.Secure {
			return fail(CodeRegistryInsecure, pullErr(http.StatusUnprocessableEntity, CodeRegistryInsecure, nil))
		}
	}
	// 5: one pull helper-wide; the same user and reference joins.
	if !s.run.TryLock() {
		if st := s.runningFor(user, p.Canonical); st != nil {
			ev.JobID = st.JobID
			ev.Outcome = "joined"
			s.audit(ev)
			return st, false, nil
		}
		return fail(CodePullBusy, pullErr(http.StatusConflict, CodePullBusy, nil))
	}
	// From here every failure releases the lock; the job releases it itself.
	j, e := s.prepare(cctx, base, p, v, info, user)
	if e == nil {
		ev.Credential = !j.auth.IsZero()
	}
	if e != nil {
		s.run.Unlock()
		return fail(e.Code, e)
	}
	// Register and start the job under s.mu only while the helper is not
	// shutting down, so no job starts after Wait began (Elena E-2).
	s.mu.Lock()
	if base.Err() != nil {
		s.mu.Unlock()
		j.discard()
		s.run.Unlock()
		return fail(CodePullUnsupported, pullErr(http.StatusUnprocessableEntity, CodePullUnsupported, errors.New("helper shutting down")))
	}
	if s.jobs == nil {
		s.jobs = map[string]*job{}
	}
	s.pruneLocked(s.now())
	s.jobs[j.id] = j
	ev.JobID, ev.Outcome = j.id, "started"
	s.audit(ev) // before the job can write its end record
	s.wg.Go(func() { s.runJob(j) })
	s.mu.Unlock()
	return &Started{JobID: j.id, Ref: p.Canonical, PinnedByDigest: p.PinnedByDigest}, true, nil
}

// discard releases a prepared job that never started.
func (j *job) discard() {
	j.stopShutdown()
	j.cancel(errJobEnded)
	closeAll(j.space)
}

// apiOK reports whether the daemon serves API 1.44 (spec §3).
func apiOK(v Version) bool {
	return dockeredit.APIVersionAtLeast(v.APIVersion, "1.44") &&
		(v.MinAPIVersion == "" || dockeredit.APIVersionAtLeast("1.44", v.MinAPIVersion))
}

// prepare runs steps 6-8 under the pull lock and builds the job; Pull
// registers and starts it.
func (s *Service) prepare(ctx context.Context, base context.Context, p dockeredit.PullRef, v Version, info Info, user string) (*job, *Error) {
	// 6: the reference must not exist (additive, spec §2).
	img, err := s.Engine.ImageInspect(ctx, p.Canonical)
	switch {
	case err == nil:
		e := pullErr(http.StatusConflict, CodeImagePresent, nil)
		if reImageID.MatchString(img.ID) {
			e.ImageID = img.ID
		}
		return nil, e
	case !errors.Is(err, ErrNotFound):
		return nil, pullErr(http.StatusUnprocessableEntity, CodePullUnsupported, fmt.Errorf("image inspect: %w", err))
	}
	// 6a: the credential of exactly this registry, if any (registry spec §3).
	// Without RegistryConfig neither mirrors nor insecure registries are
	// known: the pull stays anonymous (E-R1-6).
	var auth registryauth.Auth
	var serr error
	if rc := info.RegistryConfig; rc != nil {
		ic, known := rc.IndexConfigs[p.Domain]
		auth, serr = s.Credentials.Select(p.Domain, known && !ic.Secure, len(rc.Mirrors) > 0)
	}
	switch {
	case errors.Is(serr, registryauth.ErrInsecure):
		return nil, pullErr(http.StatusUnprocessableEntity, CodeRegistryInsecure, nil)
	case errors.Is(serr, registryauth.ErrPaused):
		return nil, pullErr(http.StatusUnprocessableEntity, CodeRegistryAuthFailed, nil)
	case serr != nil:
		return nil, pullErr(http.StatusUnprocessableEntity, CodePullUnsupported, serr)
	}
	// 7: storage location and start reserve (spec §6.3).
	ws, err := openSpace(s.Space, info)
	if err != nil {
		return nil, pullErr(http.StatusUnprocessableEntity, CodePullUnsupported, err)
	}
	if !startOK(ws) {
		closeAll(ws)
		return nil, pullErr(http.StatusUnprocessableEntity, CodeInsufficientSpace, nil)
	}
	// 8: job.
	now := s.now().UTC()
	j := &job{
		id: randomID(), finished: make(chan struct{}), user: user, ref: p, auth: auth, platform: [2]string{v.Os, v.Arch}, space: ws, started: time.Now(),
		status: &Status{
			Kind: KindPull, Ref: p.Canonical, PinnedByDigest: p.PinnedByDigest, Phase: PhaseStarting,
			Message: msgRunning, StartedAt: now, UpdatedAt: now,
		},
	}
	j.status.JobID = j.id
	j.ctx, j.cancel = context.WithCancelCause(context.WithoutCancel(base))
	// Shutdown of the helper cancels with its own cause (IP-10, IP-11).
	j.stopShutdown = context.AfterFunc(base, func() { j.cancel(errShutdown) })
	return j, nil
}

// runningFor returns the running job of user for canonical, or nil.
func (s *Service) runningFor(user, canonical string) *Started {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.user == user && j.ref.Canonical == canonical && j.status.Outcome == nil {
			return &Started{JobID: j.id, Ref: canonical, PinnedByDigest: j.ref.PinnedByDigest}
		}
	}
	return nil
}

// Status returns a copy of the job status for the user who started it.
// Unknown jobs and jobs of other users are not_found alike.
func (s *Service) Status(user, jobID string) (*Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(s.now())
	j, ok := s.jobs[jobID]
	if !ok || j.user != user || !ReJobID.MatchString(jobID) {
		return nil, pullErr(http.StatusNotFound, CodeNotFound, nil)
	}
	return j.status.clone(), nil
}

// Cancel cancels the running job of user. A finished job is no error; an
// unknown or foreign job is not_found.
func (s *Service) Cancel(user, jobID string) error {
	ev := AuditEvent{Operation: OpCancel, User: user, JobID: jobID}
	s.mu.Lock()
	j, ok := s.jobs[jobID]
	if !ok || j.user != user || !ReJobID.MatchString(jobID) {
		s.mu.Unlock()
		ev.Outcome = CodeNotFound
		s.audit(ev)
		return pullErr(http.StatusNotFound, CodeNotFound, nil)
	}
	running := j.status.Outcome == nil
	ev.Ref = j.ref.Canonical
	s.mu.Unlock()
	ev.Outcome = "not_running"
	if running {
		j.cancel(errCancelled)
		ev.Outcome = "success"
	}
	s.audit(ev)
	return nil
}

// pruneLocked keeps at most 16 finished jobs for one hour. s.mu is held.
func (s *Service) pruneLocked(now time.Time) {
	var done []*job
	for id, j := range s.jobs {
		if j.done.IsZero() {
			continue
		}
		if now.Sub(j.done) > jobsKeptFor {
			delete(s.jobs, id)
			continue
		}
		done = append(done, j)
	}
	if len(done) <= maxJobsKept {
		return
	}
	slices.SortFunc(done, func(a, b *job) int { return a.done.Compare(b.done) })
	for _, j := range done[:len(done)-maxJobsKept] {
		delete(s.jobs, j.id)
	}
}

func (st *Status) clone() *Status {
	out := *st
	if st.Outcome != nil {
		o := *st.Outcome
		out.Outcome = &o
	}
	if st.ImageID != nil {
		v := *st.ImageID
		out.ImageID = &v
	}
	if st.RepoDigest != nil {
		v := *st.RepoDigest
		out.RepoDigest = &v
	}
	return &out
}

func randomID() string {
	b := make([]byte, 16)
	rand.Read(b) // never fails (crypto/rand, Go 1.24+)
	return base64.RawURLEncoding.EncodeToString(b)
}
