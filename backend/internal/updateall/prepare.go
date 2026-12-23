package updateall

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

// Bounds of what a plan shows.
const (
	maxListed      = 64       // services of a unit, names of a shared tag
	maxWarningText = 64 << 10 // values of the warnings of one stack unit
	maxPathBytes   = 64 << 10 // changed paths of the whole plan (§6.2)
)

// candidate is a unit before it is prepared.
type candidate struct {
	kind, name string
	id         string // container
	digest     string // container
	services   []string
	domains    []string
}

// domainOf is the registry of an image reference, "" if it cannot be told.
func domainOf(ref string) string {
	p, code := dockeredit.ParsePullRef(ref)
	if code == dockeredit.CodeRefTagRequired {
		p, code = dockeredit.ParsePullRef(ref + ":latest")
	}
	if code != "" {
		return ""
	}
	return p.Domain
}

// group splits the list into the units of a run, in their order (stacks by
// name, then single containers by name), and what is left out. No dependencies
// are guessed.
func (s *Service) group(list *updatecheck.List) ([]candidate, []Skipped) {
	containers := slices.Clone(list.Containers)
	slices.SortStableFunc(containers, func(a, b updatecheck.Container) int { return strings.Compare(a.Name, b.Name) })
	// A service runs if any of its containers does.
	running := map[[2]string]bool{}
	for _, c := range containers {
		if c.Compose && !c.Stopped {
			running[[2]string{c.Stack, c.Service}] = true
		}
	}
	var skipped []Skipped
	var singles []candidate
	stacks := map[string]*candidate{}
	stopped := map[[2]string]bool{}
	for _, c := range containers {
		skip := func(reason string) {
			skipped = append(skipped, Skipped{Kind: KindContainer, Name: c.Name, Stack: c.Stack, Service: c.Service,
				Reason: reason})
		}
		switch c.Status {
		case updatecheck.StatusUpdateAvailable, updatecheck.StatusLocal, updatecheck.StatusPinned,
			updatecheck.StatusError:
		default:
			continue // current, or nothing to say
		}
		switch {
		case !c.Managed:
			skip(ReasonUnmanaged)
		case c.Status == updatecheck.StatusLocal:
			skip(ReasonLocal)
		case c.Status == updatecheck.StatusPinned:
			skip(ReasonPinned)
		case c.Status == updatecheck.StatusError:
			skip(ReasonError)
		case c.Compose:
			key := [2]string{c.Stack, c.Service}
			switch {
			case s.Stacks == nil || c.Stack == "" || c.Service == "":
				skip(ReasonUnsupported)
			case !running[key]:
				if !stopped[key] {
					skip(ReasonStopped)
				}
				stopped[key] = true
			default:
				u := stacks[c.Stack]
				if u == nil {
					u = &candidate{kind: KindStack, name: c.Stack}
					stacks[c.Stack] = u
				}
				if !slices.Contains(u.services, c.Service) {
					u.services = append(u.services, c.Service)
				}
				if d := domainOf(c.Ref); d != "" && !slices.Contains(u.domains, d) {
					u.domains = append(u.domains, d)
				}
			}
		case c.Stack != "":
			skip(ReasonDockpitStack)
		case c.Stopped:
			skip(ReasonStopped)
		case s.Containers == nil || s.Pulls == nil:
			skip(ReasonUnsupported)
		default:
			singles = append(singles, candidate{kind: KindContainer, name: c.Name, id: c.ID, digest: c.RemoteDigest})
		}
	}
	var out []candidate
	for _, name := range slices.Sorted(maps.Keys(stacks)) {
		u := stacks[name]
		slices.Sort(u.services)
		out = append(out, *u)
	}
	return append(out, singles...), skipped
}

// refusal is why a unit is left out, or what ends the whole preparation.
type refusal struct {
	reason string
	// halt ends the run: docker_unavailable or insufficient_space.
	halt bool
}

func (s *Service) skip(r *run, c candidate, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(r.status.Skipped) < MaxSkipped {
		r.status.Skipped = append(r.status.Skipped, Skipped{Kind: c.kind, Name: c.name, Reason: reason})
	}
}

// prepare builds the plan of r, unit by unit. Nothing but pulls changes the
// host.
func (s *Service) prepare(ctx context.Context, r *run, list *updatecheck.List) {
	candidates, skipped := s.group(list)
	s.mu.Lock()
	r.status.Skipped = append(r.status.Skipped, skipped[:min(len(skipped), MaxSkipped)]...)
	user := r.status.StartedBy
	s.mu.Unlock()

	paused := map[string]string{}
	units, halt, authorized := 0, "", true
	for _, c := range candidates {
		switch {
		case halt != "":
			s.skip(r, c, halt)
			continue
		case !authorized || !s.Authorize(user):
			authorized = false
			s.skip(r, c, ReasonNotAuthorized)
			continue
		case ctx.Err() != nil:
			s.skip(r, c, s.contextReason(ctx, r))
			continue
		case units >= MaxUnits:
			s.skip(r, c, ReasonUnitLimit)
			continue
		}
		unit := Unit{ID: "u" + strconv.Itoa(units+1), Kind: c.kind, Name: c.name, Services: []string{},
			StoppedServices: []string{}, Acknowledge: []string{}, Warnings: []compose.Warning{}}
		var plan *unitPlan
		var no *refusal
		if c.kind == KindStack {
			plan, no = s.prepareStack(ctx, user, c, &unit, paused)
		} else {
			plan, no = s.prepareContainer(ctx, user, c, &unit, paused)
		}
		if no != nil {
			if ctx.Err() != nil {
				no.reason = s.contextReason(ctx, r)
			}
			if no.halt {
				halt = no.reason
			}
			s.skip(r, c, no.reason)
			continue
		}
		unit.Selected = !slices.Contains(unit.Acknowledge, dockeredit.WarnOriginUnverified) &&
			!slices.Contains(unit.Acknowledge, dockeredit.WarnWritableLayer)
		units++
		s.mu.Lock()
		capPaths(r, &unit)
		r.plans[unit.ID] = plan
		r.status.Units = append(r.status.Units, unit)
		s.mu.Unlock()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	outcome, reason := RunCompleted, ""
	switch {
	case s.stopping:
		outcome, reason = RunInterrupted, ReasonShutdown
	case r.cancel:
		outcome, reason = RunCancelled, ReasonCancelled
	case halt != "":
		outcome, reason = RunFailed, halt
	case !authorized:
		outcome, reason = RunFailed, ReasonNotAuthorized
	case units > 0:
		r.status.Phase, r.expires = PhaseReady, s.now().Add(nonceTTL)
		if !r.dropped {
			r.nonce = randomID()
		}
		return
	}
	s.auditEnd(r, outcome, reason)
	s.end(r, outcome, reason)
}

// contextReason is why the context of the preparation ended.
func (s *Service) contextReason(ctx context.Context, r *run) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stopping:
		return ReasonShutdown
	case r.cancel:
		return ReasonCancelled
	}
	return ReasonTimeout
}

// capPaths keeps the changed paths of the whole plan within their limit, on
// copies: the originals belong to the single operations. s.mu is held.
func capPaths(r *run, u *Unit) {
	capped := func(c *dockeredit.LayerChanges) *dockeredit.LayerChanges {
		if c == nil {
			return nil
		}
		out := *c
		out.Paths = []string{}
		for _, p := range c.Paths {
			if r.pathBytes+len(p) > maxPathBytes {
				break
			}
			r.pathBytes += len(p)
			out.Paths = append(out.Paths, p)
		}
		return &out
	}
	u.Changes = capped(u.Changes)
	for i := range u.Warnings {
		u.Warnings[i].Changes = capped(u.Warnings[i].Changes)
	}
}

// pauseReason remembers a registry that must not be asked again in this run.
func pauseReason(paused map[string]string, domain, code string) {
	if domain != "" && (code == imagepull.CodeRegistryRateLimited || code == imagepull.CodeRegistryAuthFailed) {
		paused[domain] = code
	}
}

// pausedReason is why one of the registries is paused, "" if none is.
func (s *Service) pausedReason(paused map[string]string, domains []string) string {
	for _, d := range domains {
		if code := paused[d]; code != "" {
			return code
		}
		if code := s.Updates.RegistryPause(d); code != "" {
			return code
		}
	}
	return ""
}

// dockerGone reports whether the daemon does not answer, after a failure that
// could come from that.
func (s *Service) dockerGone(ctx context.Context) bool {
	if s.Containers == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), listTimeout)
	defer cancel()
	return s.Containers.DockerAlive(ctx) != nil
}

func (s *Service) prepareStack(ctx context.Context, user string, c candidate, unit *Unit,
	paused map[string]string) (*unitPlan, *refusal) {
	if code := s.pausedReason(paused, c.domains); code != "" {
		return nil, &refusal{reason: code}
	}
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	ev := &compose.AuditEvent{Operation: compose.OpCheck, User: user}
	planned, err := s.Stacks.CheckRun(cctx, user, c.name, c.services, ev)
	if err != nil {
		code := composeFailed(ev, err)
		s.composeAudit(*ev)
		s.log().Warn("update all: stack check", "stack", c.name, "error", err)
		return nil, &refusal{reason: code, halt: code == CodeDockerUnavailable}
	}
	ev.Outcome = compose.OutcomeSuccess
	s.composeAudit(*ev)
	res := planned.Result
	switch {
	case slices.Contains(res.NeedsAck, compose.AckTakeover):
		return nil, &refusal{reason: ReasonTakeover}
	case slices.Contains(res.NeedsAck, compose.AckForeignDraft):
		return nil, &refusal{reason: ReasonForeignDraft}
	case len(res.Findings) > 0:
		return nil, &refusal{reason: compose.CodeInvalid}
	case res.Selection == nil:
		return nil, &refusal{reason: ReasonNoService}
	}
	text := 0
	for _, w := range res.Warnings {
		// Those confirmed by an earlier deployment do not ask again.
		if w.New {
			text += len(w.Value)
			unit.Warnings = append(unit.Warnings, w)
		}
	}
	if text > maxWarningText {
		return nil, &refusal{reason: ReasonTooManyWarns}
	}
	unit.Services = slices.Concat(res.Selection.Selected, res.Selection.Added)
	if len(unit.Services) > maxListed {
		return nil, &refusal{reason: ReasonTooManyServices}
	}
	slices.Sort(unit.Services)
	unit.StoppedServices = append(unit.StoppedServices, res.Selection.Stopped...)
	unit.Acknowledge = append(unit.Acknowledge, res.NeedsAck...)
	return &unitPlan{stack: planned, domains: c.domains}, nil
}

// composeFailed fills the outcome of a refused compose step and returns its
// code.
func composeFailed(ev *compose.AuditEvent, err error) string {
	code := compose.CodeInternal
	if e, ok := errors.AsType[*compose.Error](err); ok {
		code = e.Code
		for _, f := range e.Findings {
			ev.Findings = append(ev.Findings, f.Code)
		}
	}
	ev.Outcome, ev.Reason = compose.OutcomeFailed, code
	return code
}

// pull loads repo@digest like a single update does and waits for it. While
// another pull runs it waits up to ten minutes. It returns "" once the image
// is there.
func (s *Service) pull(ctx context.Context, user, ref string) string {
	deadline := s.now().Add(pullBusyWait)
	for {
		started, created, err := s.Pulls.PullForRun(ctx, user, ref)
		if err != nil {
			e, ok := errors.AsType[*imagepull.Error](err)
			switch {
			case !ok:
				return imagepull.CodePullFailed
			case e.Code == imagepull.CodeImagePresent:
				return ""
			case e.Code != imagepull.CodePullBusy || !s.now().Before(deadline):
				return e.Code
			}
			if !sleep(ctx, pullBusyRetry) {
				return ReasonCancelled
			}
			continue
		}
		st, err := s.Pulls.Await(ctx, user, started.JobID)
		if err != nil {
			// Only a pull of this run is cancelled with it, not one the admin
			// started and the run joined.
			if created {
				if cerr := s.Pulls.Cancel(user, started.JobID); cerr != nil {
					s.log().Warn("update all: pull not cancelled", "error", cerr)
				}
			}
			return ReasonCancelled
		}
		switch {
		case st.Outcome != nil && *st.Outcome == imagepull.OutcomePulled:
			return ""
		case st.Code != "":
			return st.Code
		}
		return imagepull.CodePullFailed
	}
}

func (s *Service) prepareContainer(ctx context.Context, user string, c candidate, unit *Unit,
	paused map[string]string) (*unitPlan, *refusal) {
	failed := func(reason string) (*unitPlan, *refusal) {
		halt := reason == CodeInsufficientSpace
		if s.dockerGone(ctx) {
			reason, halt = CodeDockerUnavailable, true
		}
		return nil, &refusal{reason: reason, halt: halt}
	}
	cand, err := s.Updates.UpdateCandidate(ctx, c.id)
	switch {
	case errors.Is(err, dockeredit.ErrNotFound):
		return failed(CodeNotFound)
	case err != nil:
		s.log().Warn("update all: candidate", "container", c.id, "error", err)
		return failed(ReasonError)
	case !cand.Enabled:
		return failed(CodeCheckDisabled)
	case cand.Status != dockeredit.UpdateStatusAvailable:
		return failed(dockeredit.ErrCodeNoUpdate)
	}
	ref, code := dockeredit.ParsePullRef(cand.Canonical)
	if code != "" {
		return failed(ReasonUnsupported)
	}
	if reason := s.pausedReason(paused, []string{ref.Domain}); reason != "" {
		return nil, &refusal{reason: reason}
	}
	if reason := s.pull(ctx, user, ref.FromImage+"@"+c.digest); reason != "" {
		pauseReason(paused, ref.Domain, reason)
		return failed(reason)
	}
	p, ev, err := s.Containers.PlanUpdate(ctx, user, c.id,
		&dockeredit.UpdatePreviewRequest{RemoteDigest: c.digest, WaitSeconds: verifyWait})
	s.editAudit(ev)
	if err != nil {
		reason, checkCode := editFailed(err)
		pauseReason(paused, ref.Domain, checkCode)
		return failed(reason)
	}
	res := p.Preview
	if !res.Impact.WillStart {
		return nil, &refusal{reason: ReasonStopped}
	}
	if len(res.Update.SharedTag.Containers) > maxListed || len(res.Update.SharedTag.Stacks) > maxListed {
		return nil, &refusal{reason: ReasonTooManyShared}
	}
	unit.Ref = res.Update.Ref
	unit.Acknowledge = append(unit.Acknowledge, res.Warnings...)
	unit.Changes = res.Impact.Changes
	unit.ImageChanges, unit.SharedTag = &res.Update.ImageChanges, &res.Update.SharedTag
	return &unitPlan{container: p, id: c.id, domains: []string{ref.Domain}}, nil
}

// editFailed returns the code of a refused container update and, for a stale
// check, the registry's code.
func editFailed(err error) (code, checkCode string) {
	if e, ok := errors.AsType[*dockeredit.Error](err); ok {
		return e.Code, e.CheckCode
	}
	return ReasonError, ""
}
