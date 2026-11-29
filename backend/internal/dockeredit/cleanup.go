package dockeredit

import (
	"context"
	"errors"
	"regexp"
	"time"
)

// Cleanup outcomes (spec §6.4).
const (
	CleanRemoved      = "removed"
	CleanAlreadyGone  = "already_gone"
	CleanKeptRunning  = "kept_running"
	CleanKeptOrphan   = "kept_orphan"
	CleanKeptMismatch = "kept_mismatch"
	CleanFailed       = "failed"
)

// cleanupBudget bounds one cleanup run (H-4).
const cleanupBudget = 5 * time.Minute

// cleanupCallTimeout bounds each Engine call of the cleanup. A removal
// already started also gets it after the budget ended (M2-2), so a
// shutdown waits at most this long for the cleanup.
const cleanupCallTimeout = 30 * time.Second

// reBackupContainer matches the name Docker reports for a backup-like
// container ("/<name>-dockpit-bak-<8 hex>").
var reBackupContainer = regexp.MustCompile(`^/[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}-dockpit-bak-[0-9a-f]{8}$`)

// cleanup removes listed backups whose keepUntil has passed (spec §6.4).
// The job lock is held. A container is removed only if it is in the list,
// no open journal names it, it still is the stopped backup with restart
// policy "no", and the container that replaced it still exists. Removal
// never sends v=true or force=true.
func (s *Service) cleanup(ctx context.Context) {
	st := s.store()
	if st == nil {
		return
	}
	list, err := st.backups()
	if err != nil {
		s.log().Error("backup cleanup skipped: backup list unreadable", "error", err)
		return
	}
	recs, stacks, err := st.allJournals()
	if err != nil {
		s.log().Error("backup cleanup skipped: journal unreadable", "error", err)
		return
	}
	open := map[string]bool{}
	for _, r := range recs {
		open[r.OldID] = true
		if r.NewID != "" {
			open[r.NewID] = true
		}
	}
	for _, r := range stacks {
		for _, id := range r.containerIDs() {
			open[id] = true
		}
	}
	if len(list) >= maxBackups*8/10 {
		s.log().Warn("backup list at least 80 % full", "entries", len(list), "max", maxBackups)
	}
	// H-4: one run holds the job lock; bound it. Entries not reached stay
	// for the next run.
	ctx, cancel := context.WithTimeout(ctx, cleanupBudget)
	defer cancel()
	now := s.now()
	changed := false
	deferred := 0
	keep := make([]BackupEntry, 0, len(list))
	listed := map[string]bool{}
	for _, b := range list {
		listed[b.BackupID] = true
		if ctx.Err() != nil {
			deferred++
			keep = append(keep, b)
			continue
		}
		drop, upd, interrupted := s.cleanOne(ctx, &b, open, now)
		changed = changed || drop || upd
		if interrupted {
			deferred++
		}
		if !drop {
			keep = append(keep, b)
		}
	}
	// M2-1: once per run, so a budget that never suffices becomes visible.
	// Server log only; nothing happened to the deferred backups.
	if ctx.Err() != nil && deferred > 0 {
		s.log().Warn("backup cleanup run budget exhausted", "deferred", deferred, "reason", ctx.Err())
	}
	if changed {
		if err := st.putBackups(keep); err != nil {
			s.log().Error("backup list not written", "error", err)
		}
	}
	s.reportUnlisted(ctx, listed)
}

// cleanOne decides one entry. It returns whether the entry leaves the list,
// whether it was modified (failure count, report time) and whether the end
// of the run (ctx) interrupted it before a decision.
func (s *Service) cleanOne(ctx context.Context, b *BackupEntry, open map[string]bool, now time.Time) (drop, changed, interrupted bool) {
	if now.Before(b.KeepUntil) || open[b.BackupID] || open[b.NewID] {
		return false, false, false
	}
	report := func(outcome string, rare bool) {
		if rare && !b.LastReport.IsZero() && now.Sub(b.LastReport) < reportEvery {
			return
		}
		b.LastReport = now.UTC()
		changed = true
		s.audit(AuditEvent{
			Operation: "backup_cleanup", Outcome: outcome, User: "system", TriggerUser: b.User,
			ContainerID: b.BackupID, BackupName: b.BackupName, Name: b.OriginalName, JobID: b.JobID, NewID: b.NewID,
		})
	}
	// stop handles the end of the run before the removal: no failure
	// count, no audit, no change; the next run picks the entry up again
	// (N-1).
	stop := func() (bool, bool, bool) {
		s.log().Debug("backup cleanup interrupted", "backup", b.BackupID, "reason", ctx.Err())
		return false, changed, true
	}
	failed := func(err error) (bool, bool, bool) {
		s.log().Warn("backup cleanup failed", "backup", b.BackupID, "error", err)
		b.Failures++
		changed = true
		report(CleanFailed, b.Failures > failuresUntilRare)
		return false, changed, false
	}
	// readFailed is failed for the read-only checks. Only the outer ctx is
	// checked on purpose: the per-call timeout of c expiring while the run
	// still has budget is a real failure.
	readFailed := func(err error) (bool, bool, bool) {
		if ctx.Err() != nil {
			return stop()
		}
		return failed(err)
	}

	c, cancel := context.WithTimeout(ctx, cleanupCallTimeout)
	defer cancel()
	st, err := s.liveState(c, b.BackupID)
	switch {
	case errors.Is(err, ErrNotFound):
		report(CleanAlreadyGone, false)
		return true, true, false
	case err != nil:
		return readFailed(err)
	}
	if st.Name != "/"+b.BackupName || restartName(st.HostConfig.RestartPolicy).Name != "no" {
		report(CleanKeptMismatch, true)
		return false, changed, false
	}
	switch st.State.Status {
	case "exited", "created":
	case "running", "restarting", "paused":
		report(CleanKeptRunning, true)
		return false, changed, false
	default:
		report(CleanKeptMismatch, true)
		return false, changed, false
	}
	if _, err := s.liveState(c, b.NewID); errors.Is(err, ErrNotFound) {
		report(CleanKeptOrphan, true)
		return false, changed, false
	} else if err != nil {
		return readFailed(err)
	}
	// M2-2: a removal is not started once the run has ended; one that is
	// started runs on a context detached from the budget, so dockerd's
	// answer is always known and audited as removed or failed. It is
	// still bounded by cleanupCallTimeout, so a shutdown waits at most
	// that long; cleanOne stays synchronous in the caller's run.
	if ctx.Err() != nil {
		return stop()
	}
	rc, rcancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupCallTimeout)
	defer rcancel()
	switch err := s.Engine.ContainerRemove(rc, b.BackupID, false); {
	case err == nil:
		report(CleanRemoved, false)
		return true, true, false
	case errors.Is(err, ErrNotFound):
		report(CleanAlreadyGone, false)
		return true, true, false
	default:
		return failed(err)
	}
}

// reportUnlisted logs, once per run and without audit, containers that look
// like backups but are not in the list; they are never touched.
func (s *Service) reportUnlisted(ctx context.Context, listed map[string]bool) {
	all, err := s.Engine.ContainerList(ctx)
	if err != nil {
		return
	}
	for _, c := range all {
		for _, n := range c.Names {
			if reBackupContainer.MatchString(n) && !listed[c.ID] {
				s.log().Info("backup-like container not in backup list; left alone", "id", c.ID)
				break
			}
		}
	}
}
