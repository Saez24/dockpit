package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// Apply and job limits (spec §3, §6).
const (
	MaxApplyBody      = 1 << 10
	maxJobsKept       = 16
	jobsKeptFor       = time.Hour
	stableRun         = 10 * time.Second
	rollbackRetries   = 3
	defaultRetention  = 7
	maintainInterval  = 6 * time.Hour
	unreachableRetry  = time.Minute
	reportEvery       = 24 * time.Hour
	failuresUntilRare = 5
)

// Fixed status messages (spec §3.4). They never contain Docker raw text.
const (
	msgRunning          = "Container wird ersetzt."
	msgApplied          = "Container wurde ersetzt."
	msgAppliedKept      = "Container wurde ersetzt. Der alte Container bleibt als Sicherung erhalten."
	msgAppliedLeftover  = "Container wurde ersetzt. Der alte Container wird beim nächsten Aufräumen entfernt."
	msgAppliedUntracked = "Container wurde ersetzt. Die Sicherung wird nicht automatisch entfernt."
	msgExited           = "Neuer Container läuft nicht stabil (Exit-Code %d). Der alte Container wurde wiederhergestellt."
	msgNotReady         = "Neuer Container ist nicht rechtzeitig bereit."
	msgBinds            = "Prüfung der Bind-Mounts fehlgeschlagen. Der alte Container wurde wiederhergestellt."
	msgDocker           = "Docker-Aufruf fehlgeschlagen. Der alte Container wurde wiederhergestellt."
	msgRollbackFailed   = "Wiederherstellung fehlgeschlagen. Bitte den alten Container prüfen; der Vorgang bleibt gesperrt."
	msgImageChanged     = "Image hat sich geändert. Der alte Container wurde wiederhergestellt."
)

// Fixed audit notes and job hints of update jobs (container-update spec
// §7.3, §8.3).
const (
	hintTagRestoreFailed   = "tag_restore_failed"
	hintTagMovedExternally = "tag_moved_externally"
)

// noteImageChanged is the audit note of a job that stopped because the
// image reference no longer resolved to the planned image ID (M-4).
const noteImageChanged = "image_changed"

// errCrash is returned when the test seam simulates a helper crash.
var errCrash = errors.New("simulated crash")

// stepError is a failed job step; msg is the fixed status message.
type stepError struct {
	step string
	msg  string
	note string // fixed audit note, e.g. image_changed
	// code is a fixed status code of a stack job step, e.g.
	// network_subnet_overlap (stack spec §14); empty otherwise.
	code string
	err  error
}

func (e *stepError) Error() string { return e.step + ": " + fmt.Sprint(e.err) }
func (e *stepError) Unwrap() error { return e.err }

// ApplyRequest is the apply body (spec §3.3).
type ApplyRequest struct {
	ConfirmNonce string `json:"confirmNonce"`
	ConfirmName  string `json:"confirmName"`
}

// DecodeApply reads an apply body strictly (1 KiB, unknown fields,
// duplicate keys and invalid UTF-8 rejected) and checks the nonce format.
func DecodeApply(r io.Reader) (*ApplyRequest, error) {
	var a ApplyRequest
	if err := decodeStrict(r, MaxApplyBody, &a); err != nil {
		return nil, err
	}
	if !reJobID.MatchString(a.ConfirmNonce) || a.ConfirmName == "" || len(a.ConfirmName) > 128 {
		return nil, fmt.Errorf("%w: apply fields", ErrSpec)
	}
	return &a, nil
}

// JobStep is one finished step in the job status.
type JobStep struct {
	Step string    `json:"step"`
	OK   bool      `json:"ok"`
	At   time.Time `json:"at"`
}

// JobStatus is the status response (spec §3.4).
type JobStatus struct {
	JobID string `json:"jobId"`
	// Kind is KindEdit or KindCreate (container-create spec §5.4).
	Kind        string    `json:"kind"`
	ContainerID string    `json:"containerId"`
	Name        string    `json:"name"`
	Phase       string    `json:"phase"`
	Outcome     *string   `json:"outcome"`
	NewID       *string   `json:"newId"`
	Steps       []JobStep `json:"steps"`
	Message     string    `json:"message"`
	// ExitCode and LastState describe the removed new container of a
	// create job after a runtime failure (start or verify); both are
	// omitted otherwise. ExitCode is omitted when unknown (O2).
	ExitCode  *int   `json:"exitCode,omitempty"`
	LastState string `json:"lastState,omitempty"`
	// Hints of an update job: tag_restore_failed or tag_moved_externally.
	Hints []string `json:"hints,omitempty"`

	user string
	done time.Time
}

// TryJobLock takes the helper-wide job lock for a changing job outside this
// package (stacks with Docker Compose). It reports false while another job or
// a recovery holds it.
func (s *Service) TryJobLock() (release func(), ok bool) {
	if !s.jobs.run.TryLock() {
		return nil, false
	}
	return s.jobs.run.Unlock, true
}

// jobManager holds the helper-wide job lock, the lock set of full
// container IDs and the in-memory job table.
type jobManager struct {
	// run is the helper-wide job lock (§6.1, §9.5). apply takes it with
	// TryLock; the job releases it in its end state, never the handler.
	// Recovery and backup cleanup hold it as well.
	run sync.Mutex

	mu    sync.Mutex
	state *stateStore
	ctx   context.Context
	ids   map[string]bool // locked full container IDs (M5)
	// jobIDs are the job IDs of running jobs and open journal entries; a
	// container carrying one of them as io.dockpit.edit.job is locked as
	// well (S-3).
	jobIDs map[string]bool
	open   int  // journal entries on disk
	broken bool // journal directory unreadable: no new jobs
	status map[string]*JobStatus
	wg     sync.WaitGroup

	// crash is a test seam: returning true stops a job at point as if
	// the helper process died there.
	crash func(point string) bool
	// backoff is the first rollback retry delay (0 = 1 s).
	backoff time.Duration

	// stop is closed by Interrupt (SIGTERM); stack jobs and recoveries
	// start no new step afterwards (stack spec §11.8).
	stop    chan struct{}
	stopped bool
	// stackStatus holds the stack job table; stackWG counts running
	// stack jobs for WaitStackJobs.
	stackStatus map[string]*StackJobStatus
	stackWG     sync.WaitGroup
	// stackBudget and stackRollbackBudget replace the stack budgets
	// when set (test seams for ST-T-60).
	stackBudget         time.Duration
	stackRollbackBudget time.Duration
}

// job is one running replacement, owned by its goroutine.
type job struct {
	rec        *JournalRecord
	plan       *Plan
	dockerRoot string
	started    time.Time
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) audit(ev AuditEvent) {
	if s.Audit != nil {
		ev.Bound()
		s.Audit(ev)
	}
}

func (s *Service) crashAt(point string) bool {
	return s.jobs.crash != nil && s.jobs.crash(point)
}

// stateBroken reports whether the state directory or the journal is
// unusable, so no job can start.
func (s *Service) stateBroken() bool {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.broken
}

// Locked reports whether the full container ID id belongs to a running job
// or an open journal entry; start, stop and restart are refused then (M5).
func (s *Service) Locked(id string) bool {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.ids[id]
}

func (s *Service) lockIDs(ids ...string) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if s.jobs.ids == nil {
		s.jobs.ids = map[string]bool{}
	}
	for _, id := range ids {
		if id != "" {
			s.jobs.ids[id] = true
		}
	}
}

func (s *Service) unlockIDs(ids ...string) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	for _, id := range ids {
		delete(s.jobs.ids, id)
	}
}

func (s *Service) lockJob(jobID string) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if s.jobs.jobIDs == nil {
		s.jobs.jobIDs = map[string]bool{}
	}
	s.jobs.jobIDs[jobID] = true
}

func (s *Service) unlockJob(jobID string) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	delete(s.jobs.jobIDs, jobID)
}

// lockInspectTimeout bounds the Docker inspect of [Service.LockedContainer]
// so a hanging Docker daemon cannot stall a lifecycle request (K-a).
const lockInspectTimeout = 5 * time.Second

// LockedContainer reports whether start, stop and restart of the container
// with the full ID id must be refused: its ID is in the lock set ([Locked]),
// or its io.dockpit.edit.job label names a running job or an open journal
// entry (S-3). The label check covers the window between create and the
// journal learning the new ID. While the journal is unreadable (broken) the
// open job IDs are unknown, so every container carrying the label counts as
// locked. Docker is asked only while a job is open or the journal is broken;
// an inspect error other than "not found" then counts as locked (fail
// closed).
func (s *Service) LockedContainer(ctx context.Context, id string) bool {
	s.jobs.mu.Lock()
	locked := s.jobs.ids[id]
	open := len(s.jobs.jobIDs) > 0 || s.jobs.broken
	s.jobs.mu.Unlock()
	if locked || !open {
		return locked
	}
	ctx, cancel := context.WithTimeout(ctx, lockInspectTimeout)
	defer cancel()
	st, err := s.liveState(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return false
	}
	if err != nil {
		s.log().Warn("edit lock: inspect failed; treating container as locked", "error", err)
		return true
	}
	job, ok := st.Config.Labels[JobLabel]
	if !ok {
		return false
	}
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.broken || s.jobs.jobIDs[job]
}

func (s *Service) store() *stateStore {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.state
}

// Start opens the state directory, locks the IDs of every open journal
// entry and starts the maintenance loop: recovery, then backup cleanup,
// again every 6 hours (every minute while Docker is unreachable). It
// returns an error when the state directory is unusable; apply stays off
// then. The loop and all jobs end after ctx is cancelled; see [Service.Wait].
func (s *Service) Start(ctx context.Context) error {
	if err := s.open(ctx); err != nil {
		// S-4: inspect reports edit_unsupported while apply cannot work.
		s.jobs.mu.Lock()
		s.jobs.broken = true
		s.jobs.mu.Unlock()
		return err
	}
	s.jobs.wg.Go(func() { s.loop(ctx) })
	return nil
}

// Wait blocks until the maintenance loop and every job goroutine ended.
func (s *Service) Wait() { s.jobs.wg.Wait() }

// open prepares the state without starting the loop.
func (s *Service) open(ctx context.Context) error {
	st, err := openState(s.StateDir, nil)
	if err != nil {
		return err
	}
	stacks, stackErr := openStackStore(st, s.log())
	if stackErr != nil {
		s.log().Error("stack storage unavailable", "error", stackErr)
	}
	s.stacks = stacks
	recs, stackRecs, jerr := st.allJournals()
	s.jobs.mu.Lock()
	s.jobs.state, s.jobs.ctx = st, ctx
	s.jobs.mu.Unlock()
	s.setAllJournals(recs, stackRecs, jerr)
	return nil
}

// setJournals records the open edit and create journal entries and locks
// their IDs.
func (s *Service) setJournals(recs []*JournalRecord, err error) {
	s.setAllJournals(recs, nil, err)
}

// setAllJournals records every open journal entry, stack journals
// included, and locks their container and job IDs (stack spec §13).
func (s *Service) setAllJournals(recs []*JournalRecord, stacks []*StackJournal, err error) {
	if err != nil {
		s.log().Error("edit journal unreadable; container edit blocked until fixed", "error", err)
	}
	for _, r := range recs {
		s.lockIDs(r.OldID, r.NewID)
		s.lockJob(r.JobID)
	}
	for _, r := range stacks {
		s.lockIDs(r.containerIDs()...)
		s.lockJob(r.JobID)
	}
	s.jobs.mu.Lock()
	s.jobs.broken = err != nil
	s.jobs.open = len(recs) + len(stacks)
	s.jobs.mu.Unlock()
}

func (s *Service) loop(ctx context.Context) {
	for {
		next := s.maintain(ctx)
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// maintain runs recovery and backup cleanup under the job lock and returns
// the delay until the next run.
func (s *Service) maintain(ctx context.Context) time.Duration {
	s.jobs.run.Lock()
	defer s.jobs.run.Unlock()
	retry := s.recoverAll(ctx)
	s.cleanup(ctx)
	if retry {
		return unreachableRetry
	}
	return maintainInterval
}

// Apply starts the replacement prepared by a preview (spec §3.3, §6.1).
// The caller has already verified the elevation grant whose SHA-256 is
// grantHash (F-2b: elevation before nonce). The nonce is consumed first;
// then every check of the preview runs again against Docker and the host,
// and the plan must hash to the previewed plan. On success the job runs in
// the background and its ID is returned.
func (s *Service) Apply(ctx context.Context, user string, grantHash [sha256.Size]byte, id string, req *ApplyRequest) (string, *AuditEvent, error) {
	ev := &AuditEvent{Operation: "apply_start", User: user, ContainerID: id}
	defer ev.Bound() // every returned event is bounded (A2)
	fail := func(outcome string, e *Error) (string, *AuditEvent, error) {
		ev.Outcome = outcome
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		return "", ev, e
	}
	if !reHex64.MatchString(id) {
		return fail("invalid", editErr(ErrCodeNotFound, errors.New("container id is not a full 64-hex id")))
	}
	plan, err := s.Nonces.Take(req.ConfirmNonce, user, grantHash, KindEdit, id, s.now())
	if err != nil {
		return fail("denied", editErr(ErrCodeDenied, err))
	}
	ev.Name, ev.JobID = plan.Name, plan.JobID
	if req.ConfirmName != plan.Name {
		return fail("denied", editErr(ErrCodeDenied, errors.New("confirm name mismatch")))
	}
	if s.store() == nil {
		return fail("invalid", editErr(ErrCodeUnsupported, errors.New("edit state directory not open")))
	}
	if !s.jobs.run.TryLock() {
		return fail("busy", editErr(ErrCodeBusy, errors.New("another job holds the job lock")))
	}
	// Every failure before the job goroutine starts releases the job lock
	// here; afterwards only the job's end state does.
	j, e := s.prepareJob(ctx, user, id, plan, ev)
	if e != nil {
		s.jobs.run.Unlock()
		outcome := map[string]string{ErrCodePolicy: "policy_violation", ErrCodeConflict: "conflict", ErrCodeBusy: "busy"}[e.Code]
		if outcome == "" {
			outcome = "invalid"
		}
		return fail(outcome, e)
	}
	s.jobs.wg.Go(func() { s.runJob(j) })
	ev.Outcome = "success"
	return plan.JobID, ev, nil
}

// prepareJob runs the synchronous checks of §6.1 and writes the prepared
// journal entry. The job lock is held.
func (s *Service) prepareJob(ctx context.Context, user, id string, plan *Plan, ev *AuditEvent) (*job, *Error) {
	s.jobs.mu.Lock()
	blocked := s.jobs.open > 0 || s.jobs.broken
	s.jobs.mu.Unlock()
	if blocked {
		return nil, editErr(ErrCodeBusy, errors.New("open journal entries pending recovery"))
	}
	cur, err := s.load(ctx, user, id)
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = editErr(ErrCodeUnsupported, err)
		}
		return nil, e
	}
	old := cur.norm.Spec
	ev.ImageOld, ev.ImageIDOld = old.Image, cur.in.ImageID
	if cur.in.Revision != plan.Revision || old.Name != plan.Name {
		return nil, editErr(ErrCodeConflict, errors.New("revision changed since preview"))
	}
	if len(cur.norm.Violations) > 0 {
		if slices.ContainsFunc(cur.norm.Violations, func(v Violation) bool { return v.Code == CodeEditInProgress }) {
			return nil, editErr(ErrCodeConflict, errors.New("container locked"))
		}
		return nil, editErr(ErrCodePolicy, nil, cur.norm.Violations...)
	}

	// §6.1 steps 4 and 5: all checks again, then compare by identity.
	chk, e := s.checkSpec(ctx, user, editBaseline(id, cur), plan.Request)
	ev.Paths, ev.ImageNew, ev.ImageIDNew = chk.paths(), chk.imageRef, chk.imageID
	ev.AdjustmentPaths, ev.AdjustmentsDropped = AdjustmentAuditPaths(append(slices.Clone(cur.norm.Adjustments), chk.devAdj...))
	if e != nil {
		return nil, e
	}
	ev.Values = map[string][2]string{}
	for _, c := range chk.changes {
		if AuditValue(c) {
			ev.Values[c.Path] = [2]string{c.Old, c.New}
		}
	}
	body, err := Build(chk.built, plan.JobID, chk.netIDs)
	if err != nil {
		return nil, editErr(ErrCodeInvalid, err)
	}
	bodyRaw, err := json.Marshal(body)
	if err != nil {
		return nil, editErr(ErrCodeUnsupported, err)
	}
	again := *plan
	again.Spec, again.ImageID, again.NetworkIDs = chk.built, chk.imageID, chk.netIDs
	again.Volumes, again.Binds, again.CreateBody = chk.vols, chk.binds, bodyRaw
	digest, err := planDigest(&again)
	if err != nil || digest != plan.PlanHash {
		return nil, editErr(ErrCodeConflict, errors.New("image, network, volume or bind identity changed since preview"))
	}

	stop := 10
	if t := cur.in.Config.StopTimeout; t != nil {
		stop = min(max(*t, 0), maxStopTimeout)
	}
	rec := &JournalRecord{
		Version: journalVersion, JobID: plan.JobID, User: user, Phase: PhasePrepared,
		OldID: id, OldName: plan.Name, BackupName: plan.BackupName,
		OldWasRunning: cur.in.State.Running, OldRestartPolicy: cur.in.Host.RestartPolicy, StopTimeout: stop,
		ImageID: plan.ImageID, NetworkIDs: plan.NetworkIDs, PlanHash: hex.EncodeToString(plan.PlanHash[:]),
		KeepBackup: plan.KeepBackup, StartedAt: s.now().UTC(),
	}
	return s.startReplaceJob(user, KindEdit, rec, plan, cur.env.DockerRootDir)
}

// startReplaceJob locks the container, writes the prepared journal entry and
// registers the job status of an edit or update job. The job lock is held.
func (s *Service) startReplaceJob(user, kind string, rec *JournalRecord, plan *Plan, dockerRoot string) (*job, *Error) {
	id := rec.OldID
	s.lockIDs(id)
	s.lockJob(plan.JobID)
	if err := s.store().putJournal(rec); err != nil {
		s.unlockIDs(id)
		s.unlockJob(plan.JobID)
		return nil, editErr(ErrCodeUnsupported, fmt.Errorf("write journal: %w", err))
	}
	s.jobs.mu.Lock()
	s.jobs.open++
	if s.jobs.status == nil {
		s.jobs.status = map[string]*JobStatus{}
	}
	s.pruneJobs(s.now())
	s.jobs.status[plan.JobID] = &JobStatus{
		JobID: plan.JobID, Kind: kind, ContainerID: id, Name: plan.Name, Phase: PhasePrepared,
		Steps: []JobStep{}, Message: msgRunning, user: user,
	}
	s.jobs.mu.Unlock()
	return &job{rec: rec, plan: plan, dockerRoot: dockerRoot, started: time.Now()}, nil
}

// Status returns the job status for the user who started the job (spec
// §3.4). Unknown jobs and jobs of other users are ErrCodeNotFound alike.
func (s *Service) Status(user, jobID string) (*JobStatus, error) {
	if !reJobID.MatchString(jobID) {
		return nil, editErr(ErrCodeNotFound, nil)
	}
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	s.pruneJobs(s.now())
	st, ok := s.jobs.status[jobID]
	if !ok || st.user != user {
		return nil, editErr(ErrCodeNotFound, nil)
	}
	out := *st
	out.Steps = slices.Clone(st.Steps)
	out.Hints = slices.Clone(st.Hints)
	if st.ExitCode != nil {
		c := *st.ExitCode
		out.ExitCode = &c
	}
	return &out, nil
}

// pruneJobs keeps at most 16 finished jobs for one hour. s.jobs.mu is held.
func (s *Service) pruneJobs(now time.Time) {
	var done []*JobStatus
	for id, st := range s.jobs.status {
		if st.done.IsZero() {
			continue
		}
		if now.Sub(st.done) > jobsKeptFor {
			delete(s.jobs.status, id)
			continue
		}
		done = append(done, st)
	}
	if len(done) <= maxJobsKept {
		return
	}
	slices.SortFunc(done, func(a, b *JobStatus) int { return a.done.Compare(b.done) })
	for _, st := range done[:len(done)-maxJobsKept] {
		delete(s.jobs.status, st.JobID)
	}
}

func (s *Service) updateStatus(jobID string, f func(st *JobStatus)) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if st, ok := s.jobs.status[jobID]; ok {
		f(st)
	}
}

func (s *Service) recordStep(j *job, step string, ok bool) {
	at := s.now().UTC()
	s.updateStatus(j.rec.JobID, func(st *JobStatus) {
		st.Steps = append(st.Steps, JobStep{Step: step, OK: ok, At: at})
		st.Phase = j.rec.Phase
		if j.rec.NewID != "" {
			id := j.rec.NewID
			st.NewID = &id
		}
	})
}

// journal writes the record; a failure is logged and returned.
func (s *Service) journal(r *JournalRecord) error {
	if err := s.store().putJournal(r); err != nil {
		s.log().Error("edit journal write failed", "job", r.JobID, "error", err)
		return err
	}
	return nil
}

// step runs one forward step with intent first (B4): journal the intent,
// call Docker with its own timeout, journal the resulting phase.
func (s *Service) step(ctx context.Context, j *job, intent, phase string, timeout time.Duration, msg string, call func(context.Context) error) error {
	r := j.rec
	r.Intent = intent
	if err := s.journal(r); err != nil {
		return &stepError{step: intent, msg: msgDocker, err: err}
	}
	if s.crashAt("intent:" + intent) {
		return errCrash
	}
	if call != nil {
		c, cancel := context.WithTimeout(ctx, timeout)
		err := call(c)
		cancel()
		if s.crashAt("call:" + intent) {
			return errCrash
		}
		if err != nil {
			s.recordStep(j, intent, false)
			var se *stepError
			if errors.As(err, &se) {
				return se
			}
			return &stepError{step: intent, msg: msg, err: err}
		}
	}
	r.Phase = phase
	if err := s.journal(r); err != nil {
		return &stepError{step: intent, msg: msgDocker, err: err}
	}
	s.recordStep(j, intent, true)
	if s.crashAt("phase:" + phase) {
		return errCrash
	}
	return nil
}

// forward runs steps 1-6 of §6.2.
func (s *Service) forward(ctx context.Context, j *job) error {
	r, e := j.rec, s.Engine
	if err := s.step(ctx, j, intentRestart, PhaseRestartDisabled, 10*time.Second, msgDocker, func(c context.Context) error {
		return e.ContainerSetRestart(c, r.OldID, DockerRestartPolicy{Name: "no"})
	}); err != nil {
		return err
	}
	// S-2: the running state counts as of now, not as of the synchronous
	// check: between that check and the lock someone may have started or
	// stopped the container (also via the Docker CLI, which no lock
	// covers). The restart policy is "no" already, so the daemon will not
	// change it any more. The journal learns the new value before the stop.
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	live, err := s.liveState(c, r.OldID)
	cancel()
	if err != nil {
		s.recordStep(j, intentStop, false)
		return &stepError{step: intentStop, msg: msgDocker, err: err}
	}
	r.OldWasRunning = live.State.Running || live.State.Restarting
	var stop func(context.Context) error
	if r.OldWasRunning {
		stop = func(c context.Context) error { return e.ContainerStop(c, r.OldID, r.StopTimeout) }
	}
	if err := s.step(ctx, j, intentStop, PhaseOldStopped, time.Duration(r.StopTimeout+15)*time.Second, msgDocker, stop); err != nil {
		return err
	}
	if err := s.step(ctx, j, intentRename, PhaseOldRenamed, 10*time.Second, msgDocker, func(c context.Context) error {
		return e.ContainerRename(c, r.OldID, r.BackupName)
	}); err != nil {
		return err
	}
	// container-update spec §8.2, 3a: the tag moves only after the rename,
	// right before create.
	if r.Kind == KindUpdate {
		if err := s.step(ctx, j, intentRetag, PhaseOldRenamed, 10*time.Second, msgDocker, func(c context.Context) error {
			return s.retag(c, r)
		}); err != nil {
			return err
		}
	}
	if err := s.recheckBinds(ctx, j); err != nil {
		return err
	}
	if err := s.step(ctx, j, intentCreate, PhaseNewCreated, 30*time.Second, msgDocker, func(c context.Context) error {
		// M-4: the tag must still name the planned image right before create.
		if err := s.checkImageRef(c, j.plan.Spec.Image, j.plan.ImageID, msgImageChanged); err != nil {
			return err
		}
		if r.Kind == KindUpdate {
			if err := s.checkImageRef(c, r.TagRef, j.plan.ImageID, msgImageChanged); err != nil {
				return err
			}
		}
		id, err := e.ContainerCreate(c, j.plan.Spec.Name, j.plan.CreateBody)
		if err != nil {
			return err
		}
		if !reHex64.MatchString(id) || id == r.OldID {
			return fmt.Errorf("%w: create returned an unusable id", ErrEngine)
		}
		s.lockIDs(id) // before the journal knows it: never startable from outside
		r.NewID = id
		// The journal learns the ID with the phase; a crash before that is
		// covered by the label search of the rollback.
		return s.checkCreatedImage(c, id, j.plan.ImageID, msgImageChanged)
	}); err != nil {
		return err
	}
	if !r.OldWasRunning {
		// Not started: no run check, but the bind check before commit.
		if err := s.recheckBinds(ctx, j); err != nil {
			return err
		}
		return s.step(ctx, j, intentVerify, PhaseVerified, 0, "", nil)
	}
	if err := s.recheckBinds(ctx, j); err != nil {
		return err
	}
	if err := s.step(ctx, j, intentStart, PhaseNewStarted, 30*time.Second, msgDocker, func(c context.Context) error {
		return e.ContainerStart(c, r.NewID)
	}); err != nil {
		return err
	}
	wait := time.Duration(j.plan.WaitSeconds) * time.Second
	return s.step(ctx, j, intentVerify, PhaseVerified, wait+15*time.Second, msgNotReady, func(c context.Context) error {
		return s.verify(c, j, wait)
	})
}

// recheckBinds repeats the host-side bind check with fresh mountinfo and
// requires the identities of the plan (§5.2, §6.2 steps 4 and 5).
func (s *Service) recheckBinds(ctx context.Context, j *job) error {
	fail := func(err error) error {
		s.recordStep(j, "check_binds", false)
		return &stepError{step: "check_binds", msg: msgBinds, err: err}
	}
	env, err := s.bindEnv(ctx, j.rec.User, j.dockerRoot)
	if err != nil {
		return fail(err)
	}
	vs, ids := CheckMounts(env, j.plan.Spec, s.volumeLookup(ctx, nil))
	if len(vs) > 0 {
		return fail(fmt.Errorf("bind check: %v", vs))
	}
	if !maps.Equal(ids, j.plan.Binds) {
		return fail(errors.New("bind identity changed since preview"))
	}
	return nil
}

// checkImageRef resolves ref again and fails with the note image_changed if
// it no longer names the image ID of the plan (M-4). msg is the status
// message of the job kind.
func (s *Service) checkImageRef(ctx context.Context, ref, want, msg string) error {
	raw, err := s.Engine.ImageInspect(ctx, ref)
	if err != nil {
		return &stepError{step: intentCreate, msg: msg, note: noteImageChanged, err: fmt.Errorf("image %s: %w", ref, err)}
	}
	img, err := ParseImage(raw)
	if err != nil || img.ID != want {
		return &stepError{step: intentCreate, msg: msg, note: noteImageChanged, err: errors.Join(errors.New("image id changed since apply"), err)}
	}
	return nil
}

// checkCreatedImage reads the new container and fails with the note
// image_changed if Docker created it from another image than planned (M-4).
func (s *Service) checkCreatedImage(ctx context.Context, id, want, msg string) error {
	st, err := s.liveState(ctx, id)
	if err != nil {
		return err
	}
	if st.Image != want {
		return &stepError{step: intentCreate, msg: msg, note: noteImageChanged, err: errors.New("new container uses another image")}
	}
	return nil
}

// liveState is the runtime part of a container inspect used by the job.
type liveState struct {
	ID           string `json:"Id"`
	Name         string `json:"Name"`
	Image        string `json:"Image"`
	RestartCount int    `json:"RestartCount"`
	State        struct {
		Status     string `json:"Status"`
		Running    bool   `json:"Running"`
		Restarting bool   `json:"Restarting"`
		Pid        int    `json:"Pid"`
		ExitCode   int    `json:"ExitCode"`
		StartedAt  string `json:"StartedAt"`
		Health     *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		RestartPolicy DockerRestartPolicy `json:"RestartPolicy"`
	} `json:"HostConfig"`
}

func (s *Service) liveState(ctx context.Context, id string) (*liveState, error) {
	raw, err := s.Engine.ContainerInspect(ctx, id, false)
	if err != nil {
		return nil, err
	}
	var st liveState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("%w: decode inspect: %w", ErrEngine, err)
	}
	if st.ID != id {
		return nil, fmt.Errorf("%w: inspect returned another container", ErrEngine)
	}
	return &st, nil
}

// verify polls the new container every second for up to wait (§6.2 step
// 6): running, not restarting, RestartCount 0, healthy if a health check
// exists, otherwise running for the last 10 s, and the mountinfo check of
// every bind passed.
func (s *Service) verify(ctx context.Context, j *job, wait time.Duration) error {
	return s.verifyRun(ctx, j.rec.JobID, j.rec.NewID, j.plan.Binds, wait, 0)
}

// verifyRun is verify for the container id with the bind identities of a
// plan. restartBase is the expected RestartCount; -1 takes the first value
// read, for a container that existed before the job (stack action start).
func (s *Service) verifyRun(ctx context.Context, jobID, id string, binds map[string]Identity, wait time.Duration, restartBase int) error {
	deadline := time.Now().Add(wait)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var since time.Time
	startedAt := ""
	for {
		st, err := s.liveState(ctx, id)
		if err == nil && restartBase < 0 {
			restartBase = st.RestartCount
		}
		switch {
		case errors.Is(err, ErrNotFound):
			return &stepError{step: intentVerify, msg: msgNotReady, err: err}
		case err != nil:
			s.log().Warn("edit verify: inspect failed", "job", jobID, "error", err)
		case !st.State.Running && !st.State.Restarting:
			return &stepError{step: intentVerify, msg: fmt.Sprintf(msgExited, st.State.ExitCode), err: errors.New("new container exited")}
		case st.State.Running && !st.State.Restarting && st.RestartCount == restartBase:
			if st.State.StartedAt != startedAt {
				startedAt, since = st.State.StartedAt, time.Now()
			}
			hasHealth := st.State.Health != nil && st.State.Health.Status != "" && st.State.Health.Status != "none"
			ready := time.Since(since) >= stableRun
			if hasHealth {
				ready = st.State.Health.Status == "healthy"
			}
			if ready {
				ok, err := s.verifyMountsOf(ctx, id, binds, st)
				if err != nil {
					return &stepError{step: intentVerify, msg: msgBinds, err: err}
				}
				if ok {
					return nil
				}
			}
		default:
			startedAt = ""
		}
		if !time.Now().Before(deadline) {
			return &stepError{step: intentVerify, msg: msgNotReady, err: errors.New("not ready within waitSeconds")}
		}
		select {
		case <-ctx.Done():
			return &stepError{step: intentVerify, msg: msgNotReady, err: ctx.Err()}
		case <-tick.C:
		}
	}
}

// verifyMounts compares every bind mount inside the running container with
// the identity of the plan. ok=false without error means the PID changed
// while reading (reuse guard); the check then counts as not passed yet.
func (s *Service) verifyMountsOf(ctx context.Context, id string, binds map[string]Identity, st *liveState) (bool, error) {
	if len(binds) == 0 {
		return true, nil
	}
	if st.State.Pid <= 0 {
		return false, nil
	}
	tbl, err := s.Host.ContainerMounts(ctx, st.State.Pid)
	if err != nil {
		return false, fmt.Errorf("read container mountinfo: %w", err)
	}
	again, err := s.liveState(ctx, id)
	if err != nil || again.State.Pid != st.State.Pid || again.State.StartedAt != st.State.StartedAt {
		return false, nil
	}
	for target, want := range binds {
		m, ok := tbl.MountFor(target)
		if !ok || m.MountPoint != target || m.Identity() != want {
			return false, fmt.Errorf("bind %s: identity %v, want %v", target, m.Identity(), want)
		}
	}
	return true, nil
}

// runJob drives a job to its end state and releases the job lock there.
func (s *Service) runJob(j *job) {
	if s.driveJob(j) {
		s.jobs.run.Unlock()
	}
}

// driveJob drives a job to its end state while the job lock is held. It
// reports false only for a simulated process death, after which the lock
// stays as it is.
func (s *Service) driveJob(j *job) (ended bool) {
	ctx := s.jobs.ctx
	err := s.forward(ctx, j)
	if errors.Is(err, errCrash) {
		return false // simulated process death: lock and journal stay as they are
	}
	var outcome, msg, note, step string
	var tag tagResult
	if err == nil {
		note, err = s.commit(ctx, j.rec)
		if errors.Is(err, errCrash) {
			return false
		}
		outcome, msg = OutcomeApplied, appliedMessage(note, j.rec.KeepBackup)
	} else {
		var se *stepError
		msg, step = msgDocker, "unknown"
		if errors.As(err, &se) {
			msg, step, note = se.msg, se.step, se.note
		}
		s.log().Warn("edit job failed; rolling back", "job", j.rec.JobID, "step", step, "error", err)
		rbErr := s.rollback(ctx, j.rec)
		if errors.Is(rbErr, errCrash) {
			return false
		}
		tag, rbErr = s.restoreTag(ctx, j.rec, rbErr)
		if errors.Is(rbErr, errCrash) {
			return false
		}
		outcome = OutcomeRolledBack
		if rbErr != nil {
			s.log().Error("edit rollback failed", "job", j.rec.JobID, "error", rbErr)
			outcome, msg = OutcomeRollbackFailed, msgRollbackFailed
			var rb *stepError
			if errors.As(rbErr, &rb) {
				note = joinNotes(note, "rollback_step:"+rb.step) // where the rollback stopped
			}
		}
	}
	s.settle(j.rec, outcome)
	ev := AuditEvent{
		Operation: "apply_end", Kind: j.rec.Kind, Outcome: outcome, User: j.rec.User, ContainerID: j.rec.OldID, NewID: j.rec.NewID,
		JobID: j.rec.JobID, Name: j.rec.OldName, BackupName: j.rec.BackupName, Step: step, Note: note,
		ImageIDNew: j.rec.ImageID, DurationMS: time.Since(j.started).Milliseconds(),
	}
	if j.rec.Kind == KindUpdate {
		tag.audit(&ev, j.rec)
		ev.ImageIDOld, ev.ImageOld, ev.ImageNew = j.plan.Update.OldImageID, j.plan.Spec.Image, j.plan.Spec.Image
		ev.RemoteDigest, ev.Warnings = j.plan.Update.RemoteDigest, j.plan.Update.Warnings
	}
	if tag.hint == hintTagRestoreFailed && outcome == OutcomeRolledBack {
		msg = msgTagNotRestored
		if !j.rec.OldWasRunning {
			msg = msgTagNotRestoredStopped
		}
	}
	s.audit(ev)
	now := s.now()
	s.updateStatus(j.rec.JobID, func(st *JobStatus) {
		o := outcome
		st.Outcome, st.Message, st.Phase, st.done = &o, msg, j.rec.Phase, now
		if outcome == OutcomeRolledBack {
			st.NewID = nil // removed again
		}
		if tag.hint != "" {
			st.Hints = []string{tag.hint}
		}
	})
	if outcome == OutcomeApplied {
		s.cleanup(ctx)
	}
	return true
}

// settle finishes the journal of an ended job or recovery: removed on
// applied and rolled_back, kept with outcome rollback_failed otherwise. The
// IDs stay locked as long as the journal exists.
func (s *Service) settle(r *JournalRecord, outcome string) {
	if outcome == OutcomeRollbackFailed {
		r.Outcome = OutcomeRollbackFailed
		_ = s.journal(r) // logged; the old record still blocks
		return
	}
	if err := s.store().dropJournal(r); err != nil {
		s.log().Error("edit journal not removed; recovery will finish it", "job", r.JobID, "error", err)
		return
	}
	s.unlockIDs(r.OldID, r.NewID)
	s.unlockJob(r.JobID)
	s.jobs.mu.Lock()
	s.jobs.open = max(s.jobs.open-1, 0)
	s.jobs.mu.Unlock()
}

// retentionDays is backupRetentionDays of the policy (1-90, default 7).
func (s *Service) retentionDays() int {
	if s.Policy != nil && s.Policy.BackupRetentionDays > 0 {
		return s.Policy.BackupRetentionDays
	}
	return defaultRetention
}

// Commit notes (audit field Note, comma-separated).
const (
	noteNotListed  = "backup_not_listed"
	noteNotRemoved = "backup_not_removed"
)

// commit is step 7 of §6.2: list the backup, delete it unless kept, mark
// the journal committed. A failed delete still commits with the note
// backup_not_removed; the cleanup removes the backup later. Notes are
// combined (S-3); backup_not_listed is kept as long as the backup exists,
// because then nothing will remove it automatically.
func (s *Service) commit(ctx context.Context, r *JournalRecord) (string, error) {
	r.Intent = intentCommit
	_ = s.journal(r) // logged; the phase decides recovery
	if s.crashAt("intent:" + intentCommit) {
		return "", errCrash
	}
	now := s.now().UTC()
	keepUntil := now
	if r.KeepBackup {
		keepUntil = now.AddDate(0, 0, s.retentionDays())
	}
	var notes []string
	listed := s.addBackup(BackupEntry{
		BackupID: r.OldID, BackupName: r.BackupName, OriginalName: r.OldName, JobID: r.JobID,
		NewID: r.NewID, CommittedAt: now, KeepUntil: keepUntil, User: r.User,
	}) == nil
	if !listed {
		notes = append(notes, noteNotListed)
	}
	if s.crashAt("call:list_backup") {
		return "", errCrash
	}
	if !r.KeepBackup {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.Engine.ContainerRemove(c, r.OldID, false)
		cancel()
		switch {
		case err == nil || errors.Is(err, ErrNotFound):
			if listed {
				s.dropBackup(r.OldID)
			}
			notes = nil // the backup is gone; nothing is left to track
		default:
			s.log().Warn("edit commit: old container not removed", "job", r.JobID, "error", err)
			notes = append(notes, noteNotRemoved)
		}
		if s.crashAt("call:remove_old") {
			return "", errCrash
		}
	}
	r.Phase = PhaseCommitted
	_ = s.journal(r)
	return strings.Join(notes, ","), nil
}

// joinNotes combines audit notes with a comma, skipping empty ones.
func joinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(n string) bool { return n == "" }), ",")
}

// appliedMessage picks the status message of an applied job from its notes.
func appliedMessage(note string, keep bool) string {
	switch {
	case strings.Contains(note, noteNotListed):
		return msgAppliedUntracked
	case strings.Contains(note, noteNotRemoved):
		return msgAppliedLeftover
	case keep:
		return msgAppliedKept
	}
	return msgApplied
}

func (s *Service) addBackup(b BackupEntry) error {
	st := s.store()
	list, err := st.backups()
	if err != nil {
		s.log().Error("backup list unreadable; backup not listed", "error", err)
		return err
	}
	list = slices.DeleteFunc(list, func(e BackupEntry) bool { return e.BackupID == b.BackupID })
	list = append(list, b)
	if err := st.putBackups(list); err != nil {
		s.log().Error("backup list not written", "error", err)
		return err
	}
	return nil
}

func (s *Service) dropBackup(id string) {
	st := s.store()
	list, err := st.backups()
	if err != nil {
		s.log().Error("backup list unreadable", "error", err)
		return
	}
	n := len(list)
	list = slices.DeleteFunc(list, func(e BackupEntry) bool { return e.BackupID == id })
	if len(list) == n {
		return
	}
	if err := st.putBackups(list); err != nil {
		s.log().Error("backup list not written", "error", err)
	}
}

// sleepCtx waits d or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func restartName(p DockerRestartPolicy) DockerRestartPolicy {
	if p.Name == "" {
		p.Name = "no"
	}
	return p
}

// permanentError ends a rollback step without further retries.
type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

// rollback undoes a job by the actual Docker state (§6.2). It first proves
// that the old container still exists (M-1): otherwise the new container
// may be the only copy and nothing is removed. Then it removes the new
// container (only by journal ID or this job's label, never by name),
// renames the old one back, restores its restart policy and starts it if
// it ran before. Each step is retried up to 3 times with backoff. It runs
// to the end even when ctx was cancelled.
//
// After an earlier rollback_failed the new container is removed without
// force (S-1): if an admin started it meanwhile, it stays and the entry
// remains rollback_failed.
func (s *Service) rollback(ctx context.Context, r *JournalRecord) error {
	ctx = context.WithoutCancel(ctx)
	force := r.Outcome != OutcomeRollbackFailed
	r.Phase, r.Intent = PhaseRollingBack, intentRollback
	_ = s.journal(r) // logged; rollback is idempotent and runs anyway
	if s.crashAt("phase:" + PhaseRollingBack) {
		return errCrash
	}
	e := s.Engine
	steps := []rollbackStep{
		{name: "check_old", fn: func(c context.Context) error {
			_, err := s.liveState(c, r.OldID)
			if errors.Is(err, ErrNotFound) {
				return permanentError{fmt.Errorf("old container gone, keeping the new one: %w", err)}
			}
			return err
		}},
		{name: "remove_new", fn: func(c context.Context) error { return s.removeNew(c, r, force) }},
		{name: "rename_old", fn: func(c context.Context) error {
			st, err := s.liveState(c, r.OldID)
			if err != nil {
				return err
			}
			switch st.Name {
			case "/" + r.OldName:
				return nil
			case "/" + r.BackupName:
				return e.ContainerRename(c, r.OldID, r.OldName)
			}
			return errors.New("old container carries an unexpected name")
		}},
		{name: "restore_restart", fn: func(c context.Context) error {
			st, err := s.liveState(c, r.OldID)
			if err != nil {
				return err
			}
			want := restartName(r.OldRestartPolicy)
			if restartName(st.HostConfig.RestartPolicy) == want {
				return nil
			}
			return e.ContainerSetRestart(c, r.OldID, want)
		}},
		{name: "start_old", fn: func(c context.Context) error {
			st, err := s.liveState(c, r.OldID)
			if err != nil || !r.OldWasRunning || st.State.Running {
				return err
			}
			return e.ContainerStart(c, r.OldID)
		}},
	}
	return s.retrySteps(ctx, r.JobID, steps)
}

// rollbackStep is one idempotent step of a rollback.
type rollbackStep struct {
	name string
	fn   func(context.Context) error
	// timeout bounds one attempt; 0 means 30 s.
	timeout time.Duration
}

// retrySteps runs steps in order; each is retried up to 3 times with
// backoff unless it fails permanently. The first failing step ends the run
// as a stepError named after it.
func (s *Service) retrySteps(ctx context.Context, jobID string, steps []rollbackStep) error {
	backoff := s.jobs.backoff
	if backoff <= 0 {
		backoff = time.Second
	}
	for _, st := range steps {
		var err error
		for attempt := range rollbackRetries + 1 {
			if attempt > 0 {
				_ = sleepCtx(ctx, backoff<<(attempt-1)) // ctx never ends here
			}
			timeout := st.timeout
			if timeout <= 0 {
				timeout = 30 * time.Second
			}
			c, cancel := context.WithTimeout(ctx, timeout)
			err = st.fn(c)
			cancel()
			if err == nil {
				break
			}
			s.log().Warn("edit rollback step failed", "job", jobID, "step", st.name, "attempt", attempt+1, "error", err)
			var p permanentError
			if errors.As(err, &p) {
				break
			}
		}
		if err != nil {
			return &stepError{step: st.name, msg: msgRollbackFailed, err: err}
		}
	}
	return nil
}

// removeNew removes the job's new container (§6.2 rollback 1), with force
// unless a previous rollback of this job failed.
func (s *Service) removeNew(ctx context.Context, r *JournalRecord, force bool) error {
	target := r.NewID
	if target != "" {
		st, err := s.liveState(ctx, target)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Config.Labels[JobLabel] != r.JobID {
			return errors.New("container with the journal id lacks this job's label")
		}
	} else {
		list, err := s.Engine.ContainersByJob(ctx, r.JobID)
		if err != nil {
			return err
		}
		switch len(list) {
		case 0:
			return nil
		case 1:
			target = list[0].ID
		default:
			return errors.New("several containers carry this job's label")
		}
	}
	if !reHex64.MatchString(target) || target == r.OldID {
		return errors.New("refusing to remove the old container")
	}
	if err := s.Engine.ContainerRemove(ctx, target, force); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// recoverAll finishes or rolls back every open journal entry (§6.3). The
// job lock is held. It reports whether Docker was unreachable.
func (s *Service) recoverAll(ctx context.Context) bool {
	recs, stacks, err := s.store().allJournals()
	s.setAllJournals(recs, stacks, err)
	if err != nil || len(recs)+len(stacks) == 0 {
		return false
	}
	if _, err := s.Engine.Version(ctx); err != nil {
		s.log().Warn("edit recovery: docker unreachable, retrying in a minute", "error", err)
		return true
	}
	retry := false
	for _, r := range recs {
		if s.recoverOne(ctx, r) {
			retry = true
		}
	}
	for _, r := range stacks {
		if s.interrupted() {
			break // SA-10.1: no new step after SIGTERM
		}
		if s.recoverStack(ctx, r) {
			retry = true
		}
	}
	return retry
}

// recoverOne handles one journal entry; it reports whether Docker could
// not be asked.
func (s *Service) recoverOne(ctx context.Context, r *JournalRecord) bool {
	if r.Kind == KindCreate {
		return s.recoverCreate(ctx, r)
	}
	start := time.Now()
	wasFailed := r.Outcome == OutcomeRollbackFailed
	outcome, note := "", ""
	var tag tagResult
	switch r.Phase {
	case PhaseCommitted:
		outcome = OutcomeApplied
	case PhaseVerified:
		if r.NewID == "" {
			break
		}
		_, err := s.liveState(ctx, r.NewID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			s.log().Warn("edit recovery: inspect failed", "job", r.JobID, "error", err)
			return true
		}
		if err == nil {
			n, cerr := s.commit(ctx, r)
			if errors.Is(cerr, errCrash) {
				return false
			}
			outcome, note = OutcomeApplied, n
		}
	}
	if outcome == "" {
		err := s.rollback(ctx, r)
		if errors.Is(err, errCrash) {
			return false
		}
		tag, err = s.restoreTag(ctx, r, err)
		if errors.Is(err, errCrash) {
			return false
		}
		outcome = OutcomeRolledBack
		if err != nil {
			s.log().Error("edit recovery: rollback failed", "job", r.JobID, "error", err)
			outcome = OutcomeRollbackFailed
		}
	}
	s.settle(r, outcome)
	if outcome == OutcomeRollbackFailed && wasFailed && !tag.restored {
		return false // already audited; the entry stays and is retried later
	}
	ev := AuditEvent{
		Operation: "recover", Outcome: outcome, User: "system", TriggerUser: r.User,
		ContainerID: r.OldID, NewID: r.NewID, JobID: r.JobID, Name: r.OldName, BackupName: r.BackupName,
		Note: note, DurationMS: time.Since(start).Milliseconds(),
	}
	if r.Kind == KindUpdate {
		ev.Kind = KindUpdate
		tag.audit(&ev, r)
	}
	s.audit(ev)
	return false
}
