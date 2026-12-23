package dockeredit

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
)

// Container updates of a helper run ("Alle aktualisieren", registry spec §7):
// the same checks and the same job as a single update, without the quota of
// the user's previews and without a nonce. The run keeps the plan itself and
// holds the job lock of [Service.TryJobLock] across its units.

// PlannedUpdate is a checked update a helper run keeps instead of a nonce.
type PlannedUpdate struct {
	// Preview is the preview response without a confirmation.
	Preview *UpdatePreviewResult
	// Objects are the host objects the new container would use.
	Objects PlannedObjects

	plan *Plan
}

// PlannedObjects identify what a plan binds beyond the revision and the
// images: the host files behind its bind mounts, its named volumes and its
// networks.
type PlannedObjects struct {
	Binds      map[string]Identity
	Volumes    []PlannedVolume
	NetworkIDs map[string]string
}

// SameObjects reports whether p and other would use the same host objects. A
// path, volume or network name can point at something else between two plans.
func (p *PlannedUpdate) SameObjects(other *PlannedUpdate) bool {
	a, b := p.Objects, other.Objects
	return maps.Equal(a.Binds, b.Binds) && slices.Equal(a.Volumes, b.Volumes) && maps.Equal(a.NetworkIDs, b.NetworkIDs)
}

// Revision is the revision of the container the plan was made for.
func (p *PlannedUpdate) Revision() string {
	if p.plan == nil {
		return ""
	}
	return p.plan.Revision
}

// PlanUpdate is [Service.UpdatePreview] for a helper run. It changes nothing.
// The caller records the returned event.
func (s *Service) PlanUpdate(ctx context.Context, user, id string, req *UpdatePreviewRequest) (*PlannedUpdate, *AuditEvent, error) {
	ev := &AuditEvent{Operation: "update_preview", Kind: KindUpdate, User: user, ContainerID: id}
	defer ev.Bound()
	fail := func(e *Error) (*PlannedUpdate, *AuditEvent, error) {
		ev.Outcome, ev.Note = updatePreviewOutcome(e.Code), e.Code
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		if e.CheckCode != "" {
			ev.Codes = append(ev.Codes, e.CheckCode)
		}
		return nil, ev, e
	}
	if !reHex64.MatchString(id) {
		return fail(editErr(ErrCodeNotFound, errors.New("container id is not a full 64-hex id")))
	}
	res, plan, e := s.planUpdate(ctx, user, [sha256.Size]byte{}, id, req, ev)
	if e != nil {
		return fail(e)
	}
	ev.Outcome = "success"
	return &PlannedUpdate{Preview: res, plan: plan,
		Objects: PlannedObjects{Binds: plan.Binds, Volumes: plan.Volumes, NetworkIDs: plan.NetworkIDs}}, ev, nil
}

// StartUpdate is [Service.UpdateApply] for a helper run that holds the job
// lock: it repeats every local check and writes the journal. The returned
// function, which must be called, runs the job and returns its end state; the
// lock stays with the caller. The caller records the returned event before it
// calls run.
func (s *Service) StartUpdate(ctx context.Context, user string, p *PlannedUpdate,
	acknowledged []string) (run func() (*JobStatus, error), ev *AuditEvent, err error) {
	plan := p.plan
	ev = &AuditEvent{Operation: "apply_start", Kind: KindUpdate, User: user, ContainerID: plan.ContainerID,
		Name: plan.Name, JobID: plan.JobID, Ref: plan.Update.Canonical, RemoteDigest: plan.Update.RemoteDigest,
		Warnings: plan.Update.Warnings}
	defer ev.Bound()
	fail := func(outcome string, e *Error) (func() (*JobStatus, error), *AuditEvent, error) {
		ev.Outcome, ev.Note = outcome, e.Code
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		return nil, ev, e
	}
	if plan.User != user {
		return fail("denied", editErr(ErrCodeDenied, errors.New("plan of another user")))
	}
	if e := requireAck(plan.Update.Warnings, acknowledged); e != nil {
		return fail("denied", e)
	}
	if s.store() == nil {
		return fail("invalid", editErr(ErrCodeUnsupported, errors.New("edit state directory not open")))
	}
	j, e := s.prepareUpdate(ctx, user, plan.ContainerID, plan, ev)
	if e != nil {
		return fail(updatePreviewOutcome(e.Code), e)
	}
	ev.Outcome = "success"
	s.jobs.wg.Add(1)
	return func() (*JobStatus, error) {
		defer s.jobs.wg.Done()
		if !s.driveJob(j) {
			return nil, errCrash
		}
		return s.Status(user, plan.JobID)
	}, ev, nil
}

// DockerAlive reports whether the daemon answers. A helper run stops as a
// whole when it does not; the errors of an update cannot tell that apart.
func (s *Service) DockerAlive(ctx context.Context) error {
	_, err := s.Engine.Version(ctx)
	return err
}
