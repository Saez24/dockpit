package dockeredit

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"
)

// stackTagResult is what the rollback did to one tag of a stack update.
type stackTagResult struct {
	ref string
	tagResult
}

// stackRetag is phase retag of a stack update (container-update spec §9):
// every tag moves before the first service, each by step 3a of §8.2 with its
// own intent and tagWriteAttempted.
func (s *Service) stackRetag(ctx context.Context, j *stackJob) error {
	r := j.rec
	r.Phase = StackPhaseRetag
	for i := range r.Tags {
		if s.interrupted() {
			return errInterrupted
		}
		t := &r.Tags[i]
		t.Intent, r.Intent = intentRetag, intentRetag
		if err := s.stackJournal(r); err != nil {
			return &stepError{step: intentRetag, msg: msgDocker, err: err}
		}
		s.syncStackStatus(r, "")
		point := intentRetag + ":" + strconv.Itoa(i)
		if s.crashAt("intent:" + point) {
			return errCrash
		}
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.moveTag(c, t.Ref, t.OldID, t.NewID, point, func(attempted bool) error {
			t.TagWriteAttempted = attempted
			if !attempted {
				return nil
			}
			return s.stackJournal(r)
		})
		cancel()
		if err != nil {
			var se *stepError
			if errors.Is(err, errCrash) || errors.As(err, &se) {
				return err
			}
			return &stepError{step: intentRetag, msg: msgDocker, err: err}
		}
	}
	return nil
}

// stackRestoreTags is restore_tag per reference with tagWriteAttempted,
// after the services (spec §8.3, §9). keepRef is left alone: the old
// container of one of its services is gone and the new one stays. Each tag
// has its own time limit, so a used up rollback budget cannot skip it. The
// first failure is returned after all tags were tried.
func (s *Service) stackRestoreTags(ctx context.Context, r *StackJournal, keepRef string) error {
	ctx = context.WithoutCancel(ctx)
	r.tagResults = nil
	var first error
	for _, t := range r.Tags {
		if !t.TagWriteAttempted || t.Ref == keepRef {
			continue
		}
		if s.interrupted() {
			return errInterrupted
		}
		if s.crashAt("restore:before:" + t.Ref) {
			return errCrash
		}
		res, err := s.resetTag(ctx, r.JobID, t.Ref, t.OldID, t.NewID)
		if s.crashAt("restore:after:" + t.Ref) {
			return errCrash
		}
		r.tagResults = append(r.tagResults, stackTagResult{ref: t.Ref, tagResult: res})
		if err != nil {
			s.log().Error("stack update rollback: tag not restored", "job", r.JobID, "ref", t.Ref, "error", err)
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// auditStackTags records every setting and resetting of a tag of a stack
// update (spec §11) and returns the job hints.
func auditStackTags(ev *AuditEvent, r *StackJournal) []string {
	if r.Kind != KindStackUpdate {
		return nil
	}
	if ev.Values == nil {
		ev.Values = map[string][2]string{}
	}
	var hints []string
	for _, t := range r.Tags {
		restored := false
		for _, res := range r.tagResults {
			if res.ref != t.Ref {
				continue
			}
			restored = res.restored
			if res.hint != "" && !slices.Contains(hints, res.hint) {
				hints = append(hints, res.hint)
			}
		}
		ev.Values["tags."+t.Ref] = [2]string{t.OldID, t.NewID}
		ev.Values["tags."+t.Ref+".attempted"] = [2]string{"", strconv.FormatBool(t.TagWriteAttempted)}
		ev.Values["tags."+t.Ref+".restored"] = [2]string{"", strconv.FormatBool(restored)}
		ev.TagWriteAttempted = ev.TagWriteAttempted || t.TagWriteAttempted
		ev.TagRestored = ev.TagRestored || restored
	}
	if len(hints) > 0 {
		ev.Hints, ev.Severity = hints, "warn"
	}
	StackAuditValuePaths(ev)
	return hints
}
