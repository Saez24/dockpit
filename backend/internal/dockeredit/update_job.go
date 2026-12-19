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

// retag is step 3a of spec §8.2: the tag must still name the planned image,
// the attempt is journalled and synced, then the tag moves and is read back.
// Without the journal entry the tag is never set (CU-8).
func (s *Service) retag(ctx context.Context, r *JournalRecord) error {
	changed := func(err error) error {
		return &stepError{step: intentRetag, msg: msgImageChanged, note: noteImageChanged, err: err}
	}
	cur, err := s.tagTarget(ctx, r.TagRef)
	if err != nil {
		return err
	}
	if cur != r.TagOldID {
		return changed(errors.New("tag was moved by someone else"))
	}
	r.TagWriteAttempted = true
	if err := s.journal(r); err != nil {
		r.TagWriteAttempted = false // no call was made
		return err
	}
	if s.crashAt("attempted:" + intentRetag) {
		return errCrash
	}
	err = s.Engine.ImageTag(ctx, r.TagNewID, r.TagRef)
	if errors.Is(err, ErrNotFound) {
		return changed(err) // the new image is gone
	}
	if err != nil {
		return err
	}
	if s.crashAt("tagged:" + intentRetag) {
		return errCrash
	}
	if cur, err = s.tagTarget(ctx, r.TagRef); err != nil {
		return err
	}
	if cur != r.TagNewID {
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
	err := s.retrySteps(ctx, r.JobID, []rollbackStep{{name: "restore_tag", fn: func(c context.Context) error {
		cur, err := s.tagTarget(c, r.TagRef)
		if err != nil {
			return err
		}
		switch cur {
		case r.TagOldID: // also when T is N
			return nil
		case r.TagNewID, "":
			err := s.Engine.ImageTag(c, r.TagOldID, r.TagRef)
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
