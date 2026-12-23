package updatecheck

import (
	"context"
	"errors"
	"slices"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The three methods of this file are the [dockeredit.UpdateSource] of the
// update operations (spec §7.1).

var _ dockeredit.UpdateSource = (*Service)(nil)

// UpdateCandidate judges one container as Docker shows it now, not from the
// cached snapshot of the list: a pull may just have changed it. No registry
// is asked.
func (s *Service) UpdateCandidate(ctx context.Context, containerID string) (dockeredit.UpdateCandidate, error) {
	if !s.enabled() {
		return dockeredit.UpdateCandidate{}, nil
	}
	o, err := s.observeOne(ctx, containerID, s.known(), map[string]*image{})
	if err != nil {
		return dockeredit.UpdateCandidate{}, err
	}
	c := s.statuses(&snapshot{containers: []observed{o}})[0]
	out := dockeredit.UpdateCandidate{Enabled: true, Status: c.Status, Canonical: o.ref.canonical}
	switch {
	case !c.Managed:
		// Shown in the list, never changed by the update operations.
		out.Status = StatusUnmanagedCompose
	case o.ref.status == "" && !o.isLocal():
		out.OriginUnverified = s.judge(ctx)(o.ref.repo, o.digestsC)
	}
	return out, nil
}

// QueryDigest asks the registry for canonical now and stores the outcome in
// the cache. It keeps every guard of a run: only a reference a run has asked
// before is sent out, never a free or local name (CU-3), and a registry paused
// by a rate limit is not asked.
func (s *Service) QueryDigest(ctx context.Context, canonical string) (digest, code string) {
	if !s.enabled() {
		return "", CodeCheckFailed
	}
	p, vs := dockeredit.NormalizePullRef(canonical, s.registries())
	if len(vs) > 0 {
		return "", CodeCheckFailed
	}
	if _, ok := s.attempts()[canonical]; !ok {
		return "", CodeCheckFailed
	}
	if s.isPaused(p.Domain) {
		return "", CodeRegistryRateLimited
	}
	// The caller's time may be up before the query starts, for example after
	// earlier references of a stack: nothing was asked, nothing to remember.
	if err := ctx.Err(); errors.Is(err, context.DeadlineExceeded) {
		return "", CodeTimeout
	} else if err != nil {
		return "", CodeCheckFailed
	}
	digest, code, login := s.query(ctx, canonical)
	if login != "" { // S-12: every use of a credential is on record
		outcome := code
		if code == "" {
			outcome = "done"
		}
		s.audit(AuditEvent{Operation: OpPreviewQuery, Outcome: outcome, Registries: []string{login}})
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return "", CodeCheckFailed // the caller gave up: nothing to remember
	}
	if code == CodeRegistryRateLimited {
		s.pause(p.Domain)
	}
	// A cache that cannot be written is logged; the answer is still fresh.
	s.store(canonical, digest, code)
	return digest, code
}

// SharedRef names the other containers and Dockpit stacks whose reference is
// canonical, foreign Compose containers included (spec §8.4).
func (s *Service) SharedRef(ctx context.Context, canonical, exceptID string) (containers, stacks []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, observeBudget)
	defer cancel()
	snap, err := s.observe(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, o := range snap.containers {
		switch {
		case o.id == exceptID || o.ref.canonical != canonical:
		case o.stack != "":
			if !slices.Contains(stacks, o.stack) && len(stacks) < maxShared {
				stacks = append(stacks, o.stack)
			}
		case len(containers) < maxShared:
			containers = append(containers, o.name)
		}
	}
	return containers, stacks, nil
}

// maxShared bounds each list of a shared tag.
const maxShared = 64

func (s *Service) isPaused(domain string) bool {
	s.pauseMu.Lock()
	defer s.pauseMu.Unlock()
	return s.paused[domain]
}

func (s *Service) pause(domain string) {
	s.pauseMu.Lock()
	defer s.pauseMu.Unlock()
	s.paused[domain] = true
}

// unpause ends the rate limit pause of one registry.
func (s *Service) unpause(domain string) {
	s.pauseMu.Lock()
	defer s.pauseMu.Unlock()
	delete(s.paused, domain)
}

// resume ends every pause; the next scheduled run starts.
func (s *Service) resume() {
	s.pauseMu.Lock()
	defer s.pauseMu.Unlock()
	clear(s.paused)
}
