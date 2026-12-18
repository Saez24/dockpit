package secretfolder

// The orchestration of apply (spec stack-folders §7.4 to §7.6): check and
// plan anew, store the plan, run the folder unit, verify, store the release,
// and take the changes back if anything failed after the plan was sent.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
)

// folderUnit is what apply needs of the transient unit. [unitControl]
// implements it; tests run the worker in process instead.
type folderUnit interface {
	// unavailable returns why changes cannot run on this host, or nil.
	unavailable(ctx context.Context, user string, j *journal) error
	// run runs the worker once with p.
	run(ctx context.Context, p workerPlan) unitOutcome
	// open reports whether an earlier run is not proven inactive.
	open() bool
	// settle stops the unit and reports whether it is proven inactive.
	settle() bool
}

// folderPlan is the check of a folder together with what an apply would do.
type folderPlan struct {
	changePlan
	uid      uint32
	dev, ino uint64
	reached  bool
	// existing is the release of the same admin for exactly this path
	// (SF-21), nil otherwise.
	existing *Folder
	// entry is the interrupted record of the same admin and path.
	entry *interruptedRecord
	// hash binds a nonce to all of this (SF-23).
	hash [sha256.Size]byte
}

// planFolder checks the folder rel of actor under the actor's check slot and
// plans the changes of create and fix.
func (s *Service) planFolder(ctx context.Context, actor, rel string, create bool, fix string) (folderPlan, error) {
	c, err := s.runCheck(ctx, actor, rel)
	if err != nil {
		return folderPlan{}, err
	}
	p := folderPlan{changePlan: planChanges(actor, c, create, fix), uid: c.uid, dev: c.dev, ino: c.ino, reached: c.reached}
	// A release of the same path can only be corrected once changes exist.
	if s.changesEnabled {
		all := s.store.all()
		if i := slices.IndexFunc(all, func(f Folder) bool { return f.Owner == actor && f.UID == c.uid && f.Path == rel }); i >= 0 {
			f := all[i]
			p.existing = &f
		}
	}
	if e, ok := s.journal.entry(actor, c.uid, rel); ok {
		p.entry = &e
	}
	var id string
	if p.existing != nil {
		id = p.existing.ID
	}
	data, err := json.Marshal(struct {
		Actor       string
		UID         uint32
		Path        string
		Dev, Ino    uint64
		Create      bool
		Fix, ID     string
		Changes     []plannedChange
		Interrupted *interruptedRecord
	}{actor, c.uid, rel, c.dev, c.ino, create, fix, id, p.changes, p.entry})
	if err != nil {
		return folderPlan{}, fail(CodeUnavailable, fmt.Errorf("encode plan: %w", err))
	}
	p.hash = sha256.Sum256(data)
	return p, nil
}

// place checks that the release of rel fits beside the others. An existing
// release of the same path does not count; without anything to do on it, it
// stays a conflict (SF-21).
func (s *Service) place(actor, rel string, p folderPlan) error {
	folders := s.store.all()
	if p.existing != nil {
		folders = slices.DeleteFunc(slices.Clone(folders), func(f Folder) bool { return f.ID == p.existing.ID })
	}
	if err := fits(folders, actor, path.Join(homeOf(actor), rel)); err != nil {
		return conflictError(err)
	}
	if p.existing != nil && p.releasable && len(p.changes) == 0 && p.entry == nil {
		return fail(CodeConflict, nil)
	}
	return nil
}

// unavailable returns why create and fix cannot run for actor, or nil.
func (s *Service) unavailable(ctx context.Context, actor string) error {
	if !s.changesEnabled {
		return errChangesUnavailable
	}
	return s.unit.unavailable(ctx, actor, s.journal)
}

// Apply serves docker.stack.folder.apply: it checks and plans the folder
// again, runs the planned changes in the folder unit, verifies the result and
// stores the release. started is called once the nonce, name and switch
// passed (audit apply_start). Only one apply runs at a time.
//
// The request ctx aborts the run; a rollback has a limit of its own.
func (s *Service) Apply(ctx context.Context, actor string, grant [sha256.Size]byte, req ConfirmRequest, ev *AuditEvent, started func(AuditEvent)) (*ApplyResult, error) {
	ev.Fix = FixNone
	if !s.applying.TryLock() {
		return nil, fail(CodeBusy, nil)
	}
	defer s.applying.Unlock()
	nonce, err := s.nonces.Take(req.ConfirmNonce, actor, grant, kindApply, "", s.now())
	if err != nil {
		return nil, nonceError(err)
	}
	rel, create, fix := nonce.Name, nonce.FolderCreate, nonce.FolderFix
	ev.Path, ev.Create, ev.Fix = rel, create, fix
	// A correction names its release from here on, also when it fails.
	s.nameRelease(ev, actor, rel)
	if req.ConfirmName != rel {
		return nil, fail(CodeInvalid, nil)
	}
	if err := s.usable(); err != nil {
		return nil, err
	}
	if started != nil {
		e := *ev
		e.Operation, e.Outcome = OpApplyStart, "started"
		started(e)
	}
	ctx, cancel := context.WithTimeout(ctx, s.forwardLimit)
	defer cancel()

	// Before the check: a transfer adds an interrupted entry, which the
	// nonce binds.
	closed := s.closeEarlierRun()
	// No apply, also without changes, while a worker may still write
	// (spec §7.6). A failed transfer alone only stops changes (§7.5).
	if !closed && s.unit.open() {
		return nil, fail(CodeBusy, nil)
	}
	p, err := s.planFolder(ctx, actor, rel, create, fix)
	if err != nil {
		return nil, err
	}
	ev.addCodes(p.findings)
	if p.hash != nonce.PlanHash {
		ev.Reason = AbortChanged
		return nil, fail(CodeChanged, nil)
	}
	if !p.releasable {
		ev.Reason = AbortVerifyFailed
		return nil, &Error{Code: CodeBlocked, Findings: p.findings}
	}
	if err := s.place(actor, rel, p); err != nil {
		return nil, err
	}

	var f Folder
	if len(p.changes) == 0 {
		f, err = s.release(ctx, actor, rel, create, fix, p, ev)
	} else {
		f, err = s.change(ctx, actor, rel, create, fix, closed, p, ev)
	}
	if err != nil {
		return nil, err
	}
	if p.entry != nil {
		if _, err := s.journal.removeInterrupted(actor, p.uid, rel); err != nil {
			s.log.Warn("secret folder interrupted entry", "error", err)
		}
	}
	ev.ID, ev.Owner, ev.OwnerUID = f.ID, f.Owner, f.UID
	warnings := p.warnings
	if warnings == nil {
		warnings = []string{}
	}
	return &ApplyResult{Applied: p.views, UndoCommands: undoCommands(actor, p.changes), Warnings: warnings,
		Create: create, Fix: fix,
		Folder: FolderView{ID: f.ID, Owner: f.Owner, OwnerUID: f.UID, Own: true, Path: f.Path,
			Source: SourceUI, State: StateActive, Codes: []string{}}}, nil
}

// release stores the release of a folder that needs no change.
func (s *Service) release(ctx context.Context, actor, rel string, create bool, fix string, p folderPlan, ev *AuditEvent) (Folder, error) {
	if err := s.verify(ctx, actor, rel, p); err != nil {
		ev.Reason = AbortVerifyFailed
		return Folder{}, err
	}
	f, err := s.keep(actor, rel, p, ev)
	switch {
	case err == nil:
		return f, nil
	case errors.Is(err, errNotFound): // revoked since the check
		ev.Reason = AbortChanged
		return Folder{}, fail(CodeChanged, nil)
	case errors.Is(err, errConflict), errors.Is(err, errLimit):
		return Folder{}, conflictError(err)
	}
	ev.Reason, ev.RolledBack = AbortStoreFailed, true
	return Folder{}, applyFailed(true, create, fix, nil, err) // nothing below /home was changed
}

// keep stores the release under the write lock of the store, which checks
// conflicts and limits again, or confirms that the corrected release still
// exists. A store that is in effect but not durable counts as stored.
func (s *Service) keep(actor, rel string, p folderPlan, ev *AuditEvent) (Folder, error) {
	if p.existing != nil {
		if f, ok := s.find(p.existing.ID); ok && f == *p.existing {
			return f, nil
		}
		return Folder{}, errNotFound
	}
	f, err := s.store.add(actor, p.uid, rel, s.policyRoots(), s.now())
	if errors.Is(err, errNotDurable) {
		s.log.Warn("secret folder store", "error", err)
		ev.Reason, err = ReasonNotDurable, nil
	}
	return f, err
}

func applyFailed(rolledBack, create bool, fix string, undo []string, cause error) *Error {
	return &Error{Code: CodeApplyFailed, RolledBack: &rolledBack, Create: create, Fix: fix, UndoCommands: undo, Err: cause}
}

// change runs the planned changes and stores the release (spec §7.4 steps 2
// to 5). closed reports that no earlier run is open.
func (s *Service) change(ctx context.Context, actor, rel string, create bool, fix string, closed bool, p folderPlan, ev *AuditEvent) (Folder, error) {
	none := Folder{}
	if err := s.unavailable(ctx, actor); err != nil {
		return none, &Error{Code: CodeUnavailable, ChangesUnavailable: true, Err: err}
	}
	if !closed {
		return none, fail(CodeBusy, nil)
	}
	plan := workerPlan{User: actor, UID: p.uid, Path: rel, Changes: p.changes}
	switch err := s.journal.writePending(plan, s.now()); {
	case err == nil:
	case errors.Is(err, errPendingExists):
		return none, fail(CodeBusy, nil)
	case errors.Is(err, errLimit):
		return none, fail(CodeLimit, nil)
	case errors.Is(err, errJournalRejected):
		return none, &Error{Code: CodeUnavailable, ChangesUnavailable: true, Err: err}
	default:
		// No plan is sent, so whatever is left is removed, never transferred.
		s.pendingDone = true
		s.closePending()
		ev.Reason, ev.RolledBack = AbortPendingFailed, true
		return none, applyFailed(true, create, fix, nil, err)
	}
	s.pendingDone = false

	// The stop of an aborted run comes out of the forward budget.
	deadline, _ := ctx.Deadline()
	runCtx, cancel := context.WithDeadline(ctx, deadline.Add(-inactiveLimit))
	out := s.unit.run(runCtx, plan)
	cancel()
	s.logRun(out, false)
	ev.UnitStopped = &out.inactive
	countChanges(ev, p.changes)

	if !out.sent {
		s.pendingDone = true
		ev.Created, ev.Changed = 0, 0
		switch {
		case errors.Is(out.err, errUnitBusy):
			ev.UnitStopped = nil
			return none, fail(CodeBusy, nil)
		case !out.inactive:
			// Spec §7.6: without the proof the answer is pessimistic.
			ev.Reason = AbortRollbackFailed
			return none, applyFailed(false, create, fix, undoCommands(actor, p.changes), out.err)
		}
		s.closePending()
		ev.Reason, ev.RolledBack = abortReason(ctx, out.err), true
		return none, applyFailed(true, create, fix, nil, out.err)
	}
	if !out.inactive {
		// Nothing may follow; the pending file stays until the unit ended.
		ev.Reason = AbortRollbackFailed
		cause := abortReason(ctx, out.err)
		s.log.Error("secret folder unit not stopped, no rollback", "cause", cause)
		return none, applyFailed(false, create, fix, undoCommands(actor, p.changes), out.err)
	}

	// From here on every failure may have changed something.
	var cause string
	var causeErr error
	switch {
	case out.err != nil:
		cause, causeErr = abortReason(ctx, out.err), out.err
	default:
		// The result line is only a hint: the helper checks itself.
		if causeErr = s.verify(ctx, actor, rel, p); causeErr != nil {
			switch out.result {
			case resultChanged:
				cause = AbortChanged
			case resultFailed:
				cause = AbortUnitError
			default:
				cause = AbortVerifyFailed
			}
		}
		if ctx.Err() != nil {
			cause, causeErr = abortReason(ctx, ctx.Err()), ctx.Err()
		}
	}
	if cause == "" {
		f, err := s.keep(actor, rel, p, ev)
		if err == nil {
			s.pendingDone = true
			s.closePending()
			return f, nil
		}
		cause, causeErr = AbortStoreFailed, err
		if errors.Is(err, errNotFound) {
			cause = AbortChanged
		}
	}
	return none, s.undo(actor, create, fix, plan, cause, causeErr, ev)
}

// undo takes the plan back after a failed run and returns the answer (spec
// §7.5). It runs under a limit of its own, apart from the request.
func (s *Service) undo(actor string, create bool, fix string, plan workerPlan, cause string, causeErr error, ev *AuditEvent) error {
	s.log.Warn("secret folder apply failed, rolling back", "cause", cause, "error", causeErr)
	ctx, cancel := context.WithTimeout(context.Background(), s.rollbackLimit)
	defer cancel()
	back := plan
	back.Rollback = true
	out := s.unit.run(ctx, back)
	s.logRun(out, true)
	ev.UnitStopped = &out.inactive

	// A busy unit did not run the rollback, and without the proof that it
	// ended nothing may be checked.
	left := plan.Changes
	if out.inactive && !errors.Is(out.err, errUnitBusy) {
		left = s.notOld(ctx, actor, plan)
	}
	if len(left) == 0 {
		s.pendingDone = true
		s.closePending()
		ev.Reason, ev.RolledBack = cause, true
		if cause == AbortChanged {
			return fail(CodeChanged, causeErr)
		}
		return applyFailed(true, create, fix, nil, causeErr)
	}
	s.log.Error("secret folder rollback failed", "cause", cause, "objects", len(left))
	ev.Reason = AbortRollbackFailed
	if out.inactive {
		s.closePending()
	}
	return applyFailed(false, create, fix, undoCommands(actor, left), causeErr)
}

func (s *Service) logRun(out unitOutcome, rollback bool) {
	if out.err == nil && out.exit == nil && out.inactive {
		return
	}
	s.log.Warn("secret folder unit", "rollback", rollback, "result", out.result, "sent", out.sent,
		"inactive", out.inactive, "error", out.err, "exit", out.exit)
}

// abortReason is the fixed audit reason of a run that was broken off.
func abortReason(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, errUnitOutput):
		return AbortOutputLimit
	case errors.Is(ctx.Err(), context.Canceled):
		return AbortCanceled
	case errors.Is(err, errUnitTimeout), ctx.Err() != nil:
		return AbortTimeout
	}
	return AbortUnitError
}

// countChanges records how many objects a plan makes and re-modes.
func countChanges(ev *AuditEvent, changes []plannedChange) {
	ev.Created, ev.Changed = 0, 0
	for _, c := range changes {
		if c.Op == opMkdir {
			ev.Created++
		} else {
			ev.Changed++
		}
	}
}

// undoCommands are the commands that take changes back, in the order to run
// them. Names without a command are left out (spec §6.1).
func undoCommands(name string, changes []plannedChange) []string {
	sorted := slices.Clone(changes)
	slices.SortStableFunc(sorted, undoOrder)
	out := []string{}
	for _, c := range sorted {
		if cmd := undoCommand(name, c); cmd != "" && len(cmd) <= MaxCommandLen {
			out = append(out, cmd)
		}
	}
	return out
}

// closePending ends the pending file of a run that is over: it removes it if
// nothing has to be remembered, else moves it to interrupted. The caller
// holds applying and knows that the unit is inactive.
func (s *Service) closePending() bool {
	rec, ok := s.journal.pendingPlan()
	if !ok {
		return true
	}
	if s.pendingDone {
		if err := s.journal.discardPending(); err != nil && !errors.Is(err, errNotDurable) {
			s.log.Error("secret folder pending file not removed", "error", err)
			return false
		}
		return true
	}
	_, done, err := s.journal.transfer()
	if err != nil {
		s.log.Error("secret folder pending file", "error", err)
	}
	if done {
		ev := AuditEvent{Operation: OpApplyInterrupted, Outcome: "interrupted", User: rec.User, Path: rec.Path,
			Owner: rec.User, OwnerUID: rec.UID}
		s.nameRelease(&ev, rec.User, rec.Path)
		countChanges(&ev, rec.Changes)
		s.record(ev)
	}
	return done
}

// closeEarlierRun closes a run that is still open: it proves the unit inactive
// and ends the pending file. It reports false while that fails. The caller
// holds applying.
func (s *Service) closeEarlierRun() bool {
	if _, pending := s.journal.pendingPlan(); !pending && !s.unit.open() {
		return true
	}
	return s.unit.settle() && s.closePending()
}

// checkAfter runs a check after a run of the unit: it waits for the check slot
// of actor, not for the global limit, so checks of others cannot trigger a
// rollback. Wait and check share one time limit.
func (s *Service) checkAfter(ctx context.Context, actor string, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	release, err := s.awaitCheck(ctx, actor)
	if err != nil {
		return fail(CodeUnavailable, err)
	}
	_, err = bounded(ctx, release, s.timeout, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, fn(ctx)
	})
	var e *Error
	if err != nil && !errors.As(err, &e) {
		return fail(CodeUnavailable, err)
	}
	return err
}

// verify is the check of spec §7.4 step 4: the full check must find the
// folder releasable, and every object of the plan must be in its new state.
func (s *Service) verify(ctx context.Context, actor, rel string, p folderPlan) error {
	return s.checkAfter(ctx, actor, func(ctx context.Context) error {
		c, err := s.inspect(ctx, actor, rel)
		switch {
		case err != nil:
			return fail(CodeUnavailable, err)
		case c.account != "":
			return &Error{Code: CodeAccount, Reason: c.account}
		case c.uid != p.uid:
			return fail(CodeChanged, nil)
		case !c.releasable:
			return &Error{Code: CodeBlocked, Findings: c.findings}
		// The folder that was checked before is still the one to release, also
		// if no change of the plan is on it.
		case (p.reached || len(p.changes) == 0) && (!c.reached || c.dev != p.dev || c.ino != p.ino):
			return fail(CodeChanged, nil)
		case len(p.changes) == 0:
			return nil
		case slices.ContainsFunc(c.items, func(it item) bool { return it.Code == FindTreeTooLarge }):
			return &Error{Code: CodeBlocked, Findings: c.findings}
		}
		if err := s.fs.atNewState(actor, p.uid, p.changes); err != nil {
			return fail(CodeChanged, err)
		}
		return nil
	})
}

// notOld returns the changes of plan whose object is not in its old state
// after a rollback. A check that does not finish means all of them.
func (s *Service) notOld(ctx context.Context, actor string, plan workerPlan) []plannedChange {
	left := make(chan []plannedChange, 1)
	err := s.checkAfter(ctx, actor, func(context.Context) error {
		left <- s.fs.notOldState(actor, plan.UID, plan.Changes)
		return nil
	})
	if err != nil {
		s.log.Warn("secret folder rollback not verified", "error", err)
		return plan.Changes
	}
	return <-left
}
