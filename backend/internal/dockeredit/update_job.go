package dockeredit

import (
	"context"
	"errors"
	"fmt"
)

// Status messages of a rolled back update whose tag stays on the new image.
const (
	msgTagNotRestored        = "Der alte Container läuft wieder. Der Tag zeigt noch auf das neue Image."
	msgTagNotRestoredStopped = "Der alte Container wurde wiederhergestellt. Der Tag zeigt noch auf das neue Image."
)

// tagTarget returns the image ID the reference names now, "" if it names
// none.
func (s *Service) tagTarget(ctx context.Context, ref string) (string, error) {
	raw, err := s.Engine.ImageInspect(ctx, ref)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	img, err := ParseImage(raw)
	if err != nil || !reImageID.MatchString(img.ID) {
		return "", fmt.Errorf("%w: image inspect without usable id", ErrEngine)
	}
	return img.ID, nil
}

// retag is step 3a of spec §8.2 for the single container update.
func (s *Service) retag(ctx context.Context, r *JournalRecord) error {
	return s.moveTag(ctx, r.TagRef, r.TagOldID, r.TagNewID, intentRetag, func(attempted bool) error {
		r.TagWriteAttempted = attempted
		if !attempted {
			return nil
		}
		return s.journal(r)
	})
}

// moveTag moves ref from the image oldID to newID: the tag must still name
// oldID, the attempt is journalled and synced by mark, then the tag moves
// and is read back. Without the journal entry the tag is never set (CU-8);
// mark(false) takes the flag back when no call was made. point names the
// crash seams.
func (s *Service) moveTag(ctx context.Context, ref, oldID, newID, point string, mark func(attempted bool) error) error {
	changed := func(err error) error {
		return &stepError{step: intentRetag, msg: msgImageChanged, note: noteImageChanged, err: err}
	}
	cur, err := s.tagTarget(ctx, ref)
	if err != nil {
		return err
	}
	if cur != oldID {
		return changed(errors.New("tag was moved by someone else"))
	}
	if err := mark(true); err != nil {
		_ = mark(false) // no call was made
		return err
	}
	if s.crashAt("attempted:" + point) {
		return errCrash
	}
	err = s.Engine.ImageTag(ctx, newID, ref)
	if errors.Is(err, ErrNotFound) {
		return changed(err) // the new image is gone
	}
	if err != nil {
		return err
	}
	if s.crashAt("tagged:" + point) {
		return errCrash
	}
	if cur, err = s.tagTarget(ctx, ref); err != nil {
		return err
	}
	if cur != newID {
		return changed(errors.New("tag does not name the new image after tagging"))
	}
	return nil
}

// tagResult is what restoreTag did.
type tagResult struct {
	restored bool
	hint     string // tag_restore_failed, tag_moved_externally or ""
}

// audit records every setting and resetting of the tag (spec §11).
func (t tagResult) audit(ev *AuditEvent, r *JournalRecord) {
	ev.Ref, ev.ImageIDTag, ev.ImageIDNew = r.TagRef, r.TagOldID, r.TagNewID
	ev.TagWriteAttempted, ev.TagRestored = r.TagWriteAttempted, t.restored
	if t.hint != "" {
		ev.Hints, ev.Severity = []string{t.hint}, "warn"
	}
}

// restoreTag is the last step of the rollback of an update (spec §8.3). It
// runs outside the retry chain of the rollback, so it also runs after a
// failed restore_restart or start_old; rbErr is the result of that chain.
// After a failed check_old the new container stays and so does the tag.
//
// It decides by what the tag names now, never by the journal intent: T stays,
// N or nothing is set back to T, anything else was moved by someone else and
// is left alone (CU-9). The returned error is rbErr, or the failure of
// restore_tag if rbErr is nil.
func (s *Service) restoreTag(ctx context.Context, r *JournalRecord, rbErr error) (tagResult, error) {
	var res tagResult
	if r.Kind != KindUpdate || !r.TagWriteAttempted || errors.Is(rbErr, errCrash) {
		return res, rbErr
	}
	var failed *stepError
	if errors.As(rbErr, &failed) && failed.step == "check_old" {
		return res, rbErr
	}
	ctx = context.WithoutCancel(ctx)
	if s.crashAt("restore:before") {
		return res, errCrash
	}
	res, err := s.resetTag(ctx, r.JobID, r.TagRef, r.TagOldID, r.TagNewID)
	if s.crashAt("restore:after") {
		return res, errCrash
	}
	if err != nil {
		s.log().Error("update rollback: tag not restored", "job", r.JobID, "error", err)
		if rbErr == nil {
			rbErr = err
		}
	}
	return res, rbErr
}

// resetTag sets ref back to oldID by the table of spec §8.3, with the
// retries of a rollback step.
func (s *Service) resetTag(ctx context.Context, jobID, ref, oldID, newID string) (tagResult, error) {
	var res tagResult
	err := s.retrySteps(ctx, jobID, []rollbackStep{{name: "restore_tag", fn: func(c context.Context) error {
		cur, err := s.tagTarget(c, ref)
		if err != nil {
			return err
		}
		switch cur {
		case oldID: // also when T is N
			return nil
		case newID, "":
			err := s.Engine.ImageTag(c, oldID, ref)
			if errors.Is(err, ErrNotFound) {
				res.hint = hintTagRestoreFailed // T was pruned
				return nil
			}
			res.restored = err == nil
			return err
		}
		res.hint = hintTagMovedExternally
		return nil
	}}})
	return res, err
}
