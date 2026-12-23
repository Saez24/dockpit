package updatecheck

import (
	"context"
	"errors"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Schedule and limits of a run (spec §6.2, CU-5).
const (
	// firstRunDelay applies with a cache, emptyRunDelay without one, so a
	// fresh installation shows results soon (registry spec §5.1).
	firstRunDelay  = 10 * time.Minute
	emptyRunDelay  = 2 * time.Minute
	jitter         = time.Hour
	manualInterval = 10 * time.Minute
	manualFresh    = time.Hour
	queryTimeout   = 30 * time.Second
	queryPause     = time.Second
	maxRefsPerRun  = 256
	// runObserveBudget bounds the local Docker reads at the start of a run.
	runObserveBudget = time.Minute
	// defaultInterval applies without a setting and a policy key.
	defaultInterval = 24 * time.Hour
)

// Start starts the runner: the first run 10 minutes later, 2 minutes with an
// empty cache, then every interval ±1 h. Whether the check is on is decided per run, so a first
// credential gets it going without a restart (R-5); only an unusable state
// directory keeps the runner away. It ends with ctx, also in the middle of a
// run; it takes no job lock.
func (s *Service) Start(ctx context.Context) {
	if reason := s.reason(); reason != "" {
		s.log.Info("update check off", "reason", reason)
	}
	if s.files == nil {
		return
	}
	delay := firstRunDelay
	if len(s.attempts()) == 0 {
		delay = emptyRunDelay
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = true
	timer := time.NewTimer(delay)
	s.nextRun = time.Now().Add(delay)
	s.wg.Go(func() { s.loop(ctx, timer) })
}

// Wait blocks until the runner ended.
func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) loop(ctx context.Context, timer *time.Timer) {
	defer timer.Stop()
	ranScheduled := false
	for {
		scheduled := false
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			scheduled = true
		case <-s.manual:
		case <-s.reschedule:
			// A changed interval counts from now; a pending first run stays.
			if ranScheduled {
				s.mu.Lock()
				s.schedule(timer)
				s.mu.Unlock()
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		s.active = true
		if !scheduled {
			s.queued = false
		}
		s.mu.Unlock()
		if scheduled {
			s.resume()
		}
		ran := s.enabled()
		if ran {
			s.runOnce(ctx, scheduled)
		}
		s.mu.Lock()
		s.active = false
		if ran {
			s.lastRun = time.Now()
		}
		if scheduled {
			// Counted from the end of the run, so no reference of this run
			// is still "fresh" at the next one.
			ranScheduled = true
			s.schedule(timer)
		}
		s.mu.Unlock()
	}
}

// schedule sets the timer for the next scheduled run; mu is held.
func (s *Service) schedule(timer *time.Timer) {
	d := s.interval - jitter + rand.N(2*jitter) // spread only, not security relevant
	timer.Reset(d)
	s.nextRun = time.Now().Add(d)
}

// Check starts a run on request (docker.update.check). A run in progress is
// joined; a new one is allowed once in 10 minutes helper-wide.
func (s *Service) Check(user string) error {
	ev := AuditEvent{Operation: OpCheckStart, User: user}
	s.mu.Lock()
	var err error
	switch {
	case !s.enabled() || !s.started:
		ev.Outcome = CodeCheckDisabled
		err = disabled(nil)
	case s.active || s.queued:
		ev.Outcome = "already_running"
	case !s.lastManual.IsZero() && time.Since(s.lastManual) < manualInterval:
		ev.Outcome = CodeRateLimited
		err = &Error{Status: http.StatusTooManyRequests, Code: CodeRateLimited}
	default:
		ev.Outcome = "started"
		s.lastManual, s.queued = time.Now(), true
		s.manual <- struct{}{} // buffered; queued guards a second send
	}
	s.mu.Unlock()
	s.audit(ev)
	return err
}

// candidates returns the references that may be asked: at least one container
// that is no Swarm one has a reference of an allowed registry and an image
// that is not local. Foreign Compose containers count (registry spec §5.2).
func candidates(containers []observed) map[string]string {
	out := map[string]string{} // canonical -> domain
	for _, o := range containers {
		if o.swarm || o.ref.status != "" || o.isLocal() {
			continue
		}
		out[o.ref.canonical] = o.ref.domain
	}
	return out
}

// runOnce checks the references one after the other.
func (s *Service) runOnce(ctx context.Context, scheduled bool) {
	start := time.Now()
	ev := AuditEvent{Operation: OpCheckRun, User: SystemUser, Outcome: "done"}
	defer func() {
		if ctx.Err() != nil {
			ev.Outcome = "interrupted"
		}
		ev.DurationMS = time.Since(start).Milliseconds()
		s.audit(ev)
	}()
	fail := func(msg string, err error) {
		ev.Outcome = "failed"
		s.log.Warn("update check run failed", "step", msg, "error", err)
	}
	cctx, cancel := context.WithTimeout(ctx, runObserveBudget)
	defer cancel()
	v, err := s.engine.Version(cctx)
	if err != nil || !dockeredit.APIVersionAtLeast(v.APIVersion, "1.44") ||
		(v.MinAPIVersion != "" && !dockeredit.APIVersionAtLeast("1.44", v.MinAPIVersion)) {
		fail("docker api", err)
		return
	}
	snap, err := s.observe(cctx)
	if err != nil {
		fail("observe", err)
		return
	}
	s.mu.Lock()
	stale, interval := s.stale, s.interval
	s.stale = map[string]bool{}
	s.mu.Unlock()
	refs := candidates(snap.containers)
	if snap.complete && !s.prune(refs) {
		ev.Outcome = "failed"
		return
	}

	// Oldest attempt first, never checked before everything else.
	attempted := s.attempts()
	order := slices.SortedFunc(maps.Keys(refs), func(a, b string) int {
		if c := attempted[a].Compare(attempted[b]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	fresh := manualFresh
	if scheduled {
		fresh = interval - jitter
	}
	overLimit := 0
	for _, ref := range order {
		if ctx.Err() != nil {
			return
		}
		domain := refs[ref]
		if at := attempted[ref]; (!stale[domain] && !at.IsZero() && time.Since(at) < fresh) || s.isPaused(domain) {
			ev.Skipped++
			continue
		}
		if ev.Checked >= maxRefsPerRun {
			overLimit++
			continue
		}
		if ev.Checked > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(queryPause):
			}
		}
		if s.creds.Paused(domain) { // no call, but the status says why
			ev.Skipped++
			if !s.store(ref, "", CodeRegistryAuthFailed) {
				ev.Outcome = "failed"
				return
			}
			continue
		}
		digest, code, login := s.query(ctx, ref)
		if login != "" && !slices.Contains(ev.Registries, login) {
			ev.Registries = append(ev.Registries, login)
		}
		if ctx.Err() != nil {
			return
		}
		ev.Checked++
		if code != "" {
			ev.Errors++
		}
		if code == CodeRegistryRateLimited {
			s.pause(domain)
		}
		if !s.store(ref, digest, code) {
			ev.Outcome = "failed" // without a cache every restart would ask again
			return
		}
	}
	if overLimit > 0 {
		ev.Skipped += overLimit
		s.log.Warn("update check: reference limit reached", "left_out", overLimit)
	}
	available := map[string]bool{}
	var seen []string
	for i, c := range s.statuses(snap) {
		switch c.Status {
		case StatusUpdateAvailable:
			available[snap.containers[i].ref.canonical] = true
		case StatusCurrent:
			// The registry named a digest the running image carries.
			seen = append(seen, snap.containers[i].ref.repo+"@"+c.RemoteDigest)
		}
	}
	s.record(proofSeen, seen)
	ev.Available = len(available)
}

// query asks the registry for one reference after the checks of CU-1 and
// CU-13. It returns the digest or a code of spec §6.2, and the registry a
// stored credential was sent to, "" for an anonymous query. With a credential
// no remote text is logged (UR-11).
func (s *Service) query(ctx context.Context, canonical string) (digest, code, login string) {
	p, vs := dockeredit.NormalizePullRef(canonical, s.registries())
	if len(vs) > 0 || p.Canonical != canonical || p.PinnedByDigest {
		return "", CodeCheckFailed, ""
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	cfg, err := s.engine.RegistryInfo(ctx)
	if err != nil {
		s.log.Warn("update check: docker info failed", "error", err)
		return "", CodeCheckFailed, ""
	}
	if insecureRegistry(cfg, p.Domain) {
		s.log.Warn("update check: insecure registry or mirror", "registry", p.Domain)
		return "", CodeRegistryInsecure, ""
	}
	// The insecure verdict on the domain was taken just above.
	auth, err := s.creds.Select(p.Domain, false, len(cfg.Mirrors) > 0)
	if errors.Is(err, registryauth.ErrPaused) {
		return "", CodeRegistryAuthFailed, ""
	}
	if err != nil {
		return "", CodeCheckFailed, ""
	}
	digest, err = s.engine.DistributionInspect(ctx, canonical, auth.Header)
	if err == nil && !reDigest.MatchString(digest) {
		err = errBadResponse
	}
	if err == nil {
		return digest, "", auth.Domain
	}
	code = errorCode(ctx, err)
	detail := err.Error()
	status := 0
	var he *HTTPError
	if errors.As(err, &he) {
		detail, status = logText(he.Message), he.Status
	}
	if auth.IsZero() {
		s.log.Warn("update check failed", "ref", canonical, "code", code, "detail", detail)
		return "", code, ""
	}
	if he != nil && code != CodeRegistryRateLimited && code != CodeTimeout && registryauth.Denied(he.Status, he.Message) {
		code = CodeImageNotFound
		if s.creds.Refused(ctx, auth) {
			code = CodeRegistryAuthFailed
		}
	}
	s.log.Warn("update check failed", "ref", canonical, "code", code, "status", status)
	return "", code, auth.Domain
}

// errorCode classifies a failed distribution call (spec §6.2). 401 means
// "missing" or "needs login", which are not told apart.
func errorCode(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return CodeTimeout
	}
	var he *HTTPError
	if !errors.As(err, &he) {
		return CodeCheckFailed
	}
	switch he.Status {
	case http.StatusUnauthorized:
		return CodeImageNotFound
	case http.StatusTooManyRequests:
		return CodeRegistryRateLimited
	}
	switch imagepull.Classify(he.Message) {
	case imagepull.CodeImageNotFound:
		return CodeImageNotFound
	case imagepull.CodeRegistryRateLimited:
		return CodeRegistryRateLimited
	case imagepull.CodeRegistryUnreachable:
		return CodeRegistryUnreachable
	}
	return CodeCheckFailed
}

// logText cuts remote text to 512 bytes and replaces control and non-ASCII
// bytes (log injection by a malicious registry).
func logText(s string) string {
	b := []byte(s[:min(len(s), 512)])
	for i, c := range b {
		if c < 0x20 || c >= 0x7f {
			b[i] = '?'
		}
	}
	return string(b)
}

// attempts returns the last attempt per cached reference.
func (s *Service) attempts() map[string]time.Time {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	out := make(map[string]time.Time, len(s.cache))
	for k, e := range s.cache {
		out[k] = e.AttemptedAt
	}
	return out
}

// store merges one attempt into the cache entry and writes the cache. A
// failure keeps the known digest, except for image_not_found (withdrawn
// image).
func (s *Service) store(canonical, digest, code string) bool {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	now := time.Now().UTC()
	e := s.cache[canonical]
	e.Canonical, e.AttemptedAt, e.Code = canonical, now, code
	switch code {
	case "":
		e.RemoteDigest, e.CheckedAt = digest, now
	case CodeImageNotFound:
		e.RemoteDigest, e.CheckedAt = "", time.Time{}
	}
	s.cache[canonical] = e
	return s.saveLocked()
}

// prune drops entries of references no longer in use.
func (s *Service) prune(used map[string]string) bool {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	n := len(s.cache)
	maps.DeleteFunc(s.cache, func(k string, _ cacheEntry) bool { _, ok := used[k]; return !ok })
	return n == len(s.cache) || s.saveLocked()
}

// saveLocked writes the cache; cacheMu is held.
func (s *Service) saveLocked() bool {
	data, err := encodeCache(s.cache)
	if err == nil {
		err = s.files.Write(cacheFile, data)
	}
	if err != nil {
		s.log.Warn("update cache not written", "error", err)
		return false
	}
	return true
}

// RegistryPause returns why the registry is not asked at the moment:
// registry_rate_limited after a 429, registry_auth_failed after a refused
// login, "" if it is asked.
func (s *Service) RegistryPause(domain string) string {
	switch {
	case s.creds.Paused(domain):
		return CodeRegistryAuthFailed
	case s.isPaused(domain):
		return CodeRegistryRateLimited
	}
	return ""
}
