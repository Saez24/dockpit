package dockeredit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// Checked start (image-pull spec part B, §10): start and restart of a
// container carrying io.dockpit.edit.job always run the bind checks
// before and after the Docker call.

// ErrCodeStartUnavailable reports that a labelled container cannot be
// checked (Docker unreachable, edit module off, check not completed); it
// is never started then (E-6, IP-6).
const ErrCodeStartUnavailable = "start_check_unavailable"

// Results of a checked start.
const (
	StartSuccess     = "success"      // 204
	StartNotModified = "not_modified" // 304, start of a running container
	// StartUnverified: Docker started the container, but it exited before
	// the mount check (IP-7). 200 {"result":"unverified"}.
	StartUnverified = "unverified"
)

// NoteExitedBeforeCheck is the audit note of an unverified start.
const NoteExitedBeforeCheck = "exited_before_check"

// Timings of the checked start (spec §10.2).
const (
	startCallTimeout = 30 * time.Second
	startCheckWait   = 10 * time.Second
	startPollEvery   = 250 * time.Millisecond
	startStopTimeout = 10 * time.Second
)

// CheckedStart starts or restarts the labelled container id after the
// checks of spec §10.2 steps 4-10 (steps 0-3, elevation and the label and
// lock checks, are the caller's). action is "start" or "restart". The
// returned event is always set and bounded; result is one of the Start*
// constants when err is nil.
func (s *Service) CheckedStart(ctx context.Context, user, id, action string) (result string, ev *AuditEvent, err error) {
	ev = &AuditEvent{Operation: "checked_start", User: user, ContainerID: id, Action: action}
	defer ev.Bound()
	fail := func(outcome string, e *Error) (string, *AuditEvent, error) {
		ev.Outcome = outcome
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		return "", ev, e
	}
	if !reHex64.MatchString(id) || (action != "start" && action != "restart") {
		return fail("invalid", editErr(ErrCodeNotFound, errors.New("invalid checked start request")))
	}
	// 4: the edit job lock keeps a job from replacing the container now.
	if !s.jobs.run.TryLock() {
		return fail("busy", editErr(ErrCodeBusy, errors.New("edit job lock held")))
	}
	defer s.jobs.run.Unlock()

	// 5: supported like edit.
	if _, err := s.supported(ctx); err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = editErr(ErrCodeUnsupported, err)
		}
		return fail(startOutcome(e), e)
	}
	// 6: start of a running container changes nothing.
	live, err := s.liveState(ctx, id)
	if err != nil {
		e := engineErr(err)
		return fail(startOutcome(e), e)
	}
	if action == "start" && live.State.Running {
		ev.Outcome = StartNotModified
		return StartNotModified, ev, nil
	}
	// 7: forbidden checks against the current policy with fresh mountinfo.
	cur, err := s.load(ctx, user, id)
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = editErr(ErrCodeUnsupported, err)
		}
		return fail(startOutcome(e), e)
	}
	ev.Name = cur.norm.Spec.Name
	for _, m := range cur.norm.Spec.Mounts {
		if m.Type == "bind" {
			ev.Paths = append(ev.Paths, m.Source) // checked bind sources, never contents
		}
	}
	if vs := startViolations(cur.norm.Violations); len(vs) > 0 {
		return fail(ErrCodePolicy, editErr(ErrCodePolicy, nil, vs...))
	}
	// 8: Docker start or restart.
	cctx, cancel := context.WithTimeout(ctx, startCallTimeout)
	if action == "start" {
		err = s.Engine.ContainerStart(cctx, id)
	} else {
		err = s.Engine.ContainerRestart(cctx, id)
	}
	cancel()
	if err != nil {
		e := editErr("docker_error", err)
		if errors.Is(err, ErrNotFound) {
			e = editErr(ErrCodeNotFound, err)
		}
		return fail("failed", e)
	}
	// 9 and 10: mount identities after the start.
	return s.checkAfterStart(ctx, id, cur.binds, ev)
}

// startOutcome is the audit outcome of a classified error before the
// Docker call.
func startOutcome(e *Error) string {
	switch e.Code {
	case ErrCodeNotFound:
		return "not_found"
	case ErrCodePolicy:
		return "policy_violation"
	}
	return "unavailable"
}

// startViolations drops the findings that do not apply to a start (spec
// §10.2 step 7): labels and name do not change on start (the own job
// label would be label_reserved), the runtime state is Docker's business,
// and the port check runs against reserved ports only, which load already
// does (IP-9).
func startViolations(vs []Violation) []Violation {
	return slices.DeleteFunc(slices.Clone(vs), func(v Violation) bool {
		switch {
		case v.Path == "name", strings.HasPrefix(v.Path, "labels."):
			return true
		case v.Code == CodeLabelReserved, v.Code == CodeLabelPrivileged, v.Code == CodeNameReserved:
			return true
		case strings.HasPrefix(v.Code, "state_"):
			return true
		}
		return false
	})
}

// checkAfterStart waits up to 10 s for the running container and compares
// every bind mount with the identity of step 7. On a mismatch the
// container is stopped at once (t=0, Docker sends SIGKILL right after
// SIGTERM; no own kill, IP-8). A container that exits on its own first is
// unverified (IP-7). If the check cannot complete, the container is
// stopped as well (fail closed).
func (s *Service) checkAfterStart(ctx context.Context, id string, binds map[string]Identity, ev *AuditEvent) (string, *AuditEvent, error) {
	deadline := time.Now().Add(startCheckWait)
	tick := time.NewTicker(startPollEvery)
	defer tick.Stop()
	for {
		st, err := s.liveState(ctx, id)
		switch {
		case err != nil:
			s.log().Warn("checked start: inspect after start failed", "container", id, "error", err)
		case !st.State.Running && !st.State.Restarting:
			return s.unverified(id, ev)
		case st.State.Running && st.State.Pid > 0:
			ok, mismatch, err := s.compareMounts(ctx, id, st, binds)
			switch {
			case mismatch != nil:
				s.log().Warn("checked start: bind identity changed; stopping", "container", id, "error", mismatch)
				s.stopNow(id)
				ev.Outcome, ev.Codes = "bind_identity_mismatch_stopped", append(ev.Codes, CodeBindIdentityMismatch)
				return "", ev, editErr(ErrCodePolicy, mismatch, violation(CodeBindIdentityMismatch, ""))
			case err != nil:
				// The process may have exited between inspect and read.
				if again, ierr := s.liveState(ctx, id); ierr == nil && !again.State.Running && !again.State.Restarting {
					return s.unverified(id, ev)
				}
				s.log().Warn("checked start: mountinfo unreadable", "container", id, "error", err)
			case ok:
				ev.Outcome = StartSuccess
				return StartSuccess, ev, nil
			}
		}
		if !time.Now().Before(deadline) {
			s.log().Warn("checked start: check not completed in time; stopping", "container", id)
			s.stopNow(id)
			ev.Outcome = "unavailable"
			return "", ev, editErr(ErrCodeStartUnavailable, errors.New("mount check not completed after start"))
		}
		select {
		case <-ctx.Done():
			s.stopNow(id)
			ev.Outcome = "unavailable"
			return "", ev, editErr(ErrCodeStartUnavailable, ctx.Err())
		case <-tick.C:
		}
	}
}

// unverified records a start whose container exited before the check.
func (s *Service) unverified(id string, ev *AuditEvent) (string, *AuditEvent, error) {
	s.log().LogAttrs(context.Background(), slog.LevelWarn, "checked start: container exited before the mount check",
		slog.String("container", id), slog.String("note", NoteExitedBeforeCheck))
	ev.Outcome, ev.Note, ev.Severity = StartUnverified, NoteExitedBeforeCheck, "warn"
	return StartUnverified, ev, nil
}

// compareMounts reads the container's mountinfo for st.Pid and compares
// every bind with binds. ok=false without error means the PID changed
// while reading; the check is then repeated.
func (s *Service) compareMounts(ctx context.Context, id string, st *liveState, binds map[string]Identity) (ok bool, mismatch, err error) {
	if len(binds) == 0 {
		return true, nil, nil
	}
	tbl, err := s.Host.ContainerMounts(ctx, st.State.Pid)
	if err != nil {
		return false, nil, fmt.Errorf("read container mountinfo: %w", err)
	}
	again, err := s.liveState(ctx, id)
	if err != nil || again.State.Pid != st.State.Pid || again.State.StartedAt != st.State.StartedAt {
		return false, nil, nil // PID reuse guard
	}
	for target, want := range binds {
		m, found := tbl.MountFor(target)
		if !found || m.MountPoint != target || m.Identity() != want {
			return false, fmt.Errorf("bind %s: identity %v, want %v", target, m.Identity(), want), nil
		}
	}
	return true, nil, nil
}

// stopNow stops the container with t=0 on a context of its own, so a
// cancelled request cannot skip it.
func (s *Service) stopNow(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), startStopTimeout)
	defer cancel()
	if err := s.Engine.ContainerStop(ctx, id, 0); err != nil {
		s.log().Error("checked start: stop after failed check failed", "container", id, "error", err)
	}
}
