package compose

import (
	"context"
	"errors"
	"fmt"
	"os/user"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Why someone else than the owner may unregister, in the audit.
const (
	auditOwnerGone    = "owner_account_gone"
	auditOwnerChanged = "owner_uid_changed"
)

// Unregister deletes the registration with its variables and deployed state;
// the folder in the home stays. Only the owner may, or every elevated admin
// once that account is gone or has another UID (N-2). record writes the event
// before anything is deleted.
func (s *Service) Unregister(ctx context.Context, actor, name string, in UnregisterRequest, ev *AuditEvent,
	record func(AuditEvent) error) (UnregisterResult, error) {
	var none UnregisterResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	a, err := s.account(actor, CodeFileReadonly)
	if err != nil {
		return none, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return none, err
	}
	// Held to the end: a deployment marks its stack under this lock before it
	// loads it.
	s.mu.Lock()
	defer s.mu.Unlock()
	// What a killed job left is not ended yet.
	if s.recovering.Load() {
		return none, &Error{Code: CodeBusy, RetryAfter: 5}
	}
	if err := s.idle(name); err != nil {
		return none, err
	}
	p, _, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	why := ""
	if !isOwner(a, p) {
		if why, err = s.ownerLost(p); err != nil {
			return none, err
		}
		ev.OldOwner = p.OwnerName
	}
	if in.ConfirmName != name {
		return none, fail(CodeDenied, "", errors.New("confirmation name mismatch"))
	}
	ctx, cancel := context.WithTimeout(ctx, engineTimeout)
	defer cancel()
	plan, err := s.planRemoval(ctx, a, p, false)
	if err != nil {
		return none, err
	}
	if len(plan.Containers) > 0 || removals(plan.Networks) > 0 {
		return none, fail(CodeConflict, ReasonResources, nil)
	}
	done := *ev
	done.Outcome, done.Reason = OutcomeSuccess, why
	if record == nil {
		return none, fail(CodeInternal, "", errors.New("no audit"))
	}
	if err := record(done); err != nil {
		return none, fail(CodeInternal, "", fmt.Errorf("audit: %w", err))
	}
	s.nonces.Drop(func(n *dockeredit.Plan) bool { return n.Name == name })
	if err := s.store.drop(name); err != nil {
		return none, &Error{Code: CodeStorage, Unknown: true, Err: err}
	}
	ev.Outcome = OutcomeSuccess
	return UnregisterResult{Name: name}, nil
}

// ownerLost returns why the owner of p cannot act any more. Only the clear
// answer "unknown user" counts as gone; a failing name service refuses.
func (s *Service) ownerLost(p *project) (string, error) {
	uid, _, err := s.lookup(p.OwnerName)
	var unknown user.UnknownUserError
	switch {
	case errors.As(err, &unknown):
		return auditOwnerGone, nil
	case err != nil:
		return "", fail(CodeFileReadonly, ReasonAccount, errors.New("owner account lookup failed"))
	case uid != p.OwnerUID:
		return auditOwnerChanged, nil
	}
	return "", fail(CodeFileReadonly, ReasonOwner, nil)
}
