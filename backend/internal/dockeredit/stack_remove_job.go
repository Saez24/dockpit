package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"
	"time"
)

// Outcomes of a stack removal besides rolled_back and interrupted
// (stack-remove spec §5). Both are stored as lastOutcome.
const (
	OutcomeRemoved       = "removed"
	OutcomeRemovePartial = "remove_partial"
)

// Results of one object of a removal.
const (
	StackObjectRemoved     = "removed"
	StackObjectAlreadyGone = "already_gone"
	StackObjectKept        = "kept"
	StackObjectFailed      = "failed"
)

// Kinds of an object of a removal.
const (
	StackObjectContainer = "container"
	StackObjectNetwork   = "network"
	StackObjectVolume    = "volume"
)

const (
	noteVolumeKept    = "volume_kept"
	noteRestartFailed = "restart_failed"

	msgRemoveRunning     = "Stack wird entfernt."
	msgRemoveDone        = "Stack wurde entfernt."
	msgRemoveDoneKept    = "Stack wurde entfernt. Einzelne Netzwerke oder Volumes sind erhalten geblieben."
	msgRemovePartial     = "Teilweise entfernt. Prüfen Sie den Rest und starten Sie das Entfernen erneut."
	msgRemoveRolledBack  = "Stack wurde nicht entfernt, die gestoppten Dienste wurden wieder gestartet."
	msgRemoveInterrupted = "Entfernen wurde durch das Beenden des Helpers unterbrochen. Beim nächsten Start wird nichts weiter gelöscht."
	msgRemoveUncommitted = "Entfernen konnte nicht abgeschlossen werden. Der Abschluss wird später wiederholt."
)

// StackJobObject is one object in the status of a removal job; Result is
// empty while it is pending.
type StackJobObject struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Result string `json:"result"`
}

// StackObjectResults returns the results of an object, including "".
func StackObjectResults() []string {
	return []string{"", StackObjectRemoved, StackObjectAlreadyGone, StackObjectKept, StackObjectFailed}
}

// removeJob is one running removal, owned by its goroutine.
type removeJob struct {
	rec       *StackJournal
	plan      *stackRemovePlan // nil in a recovery
	services  map[string]string
	results   map[string]string // object key -> result
	notes     []string
	attempted map[string]bool // containers a stop was sent to
	started   time.Time
	requestID string
}

func objectKey(kind, name string) string { return kind + ":" + name }

func newRemoveJob(rec *StackJournal) *removeJob {
	return &removeJob{rec: rec, services: map[string]string{}, results: map[string]string{}, attempted: map[string]bool{}, started: time.Now()}
}

// RemoveStack consumes a removal nonce, rebuilds the plan and starts the job
// (stack-remove spec §2). The caller has verified the elevation grant. ev is
// the remove_start event; on success it has been written already, together
// with further events for the objects that did not fit, before the first
// Docker write (RM-2).
func (s *Service) RemoveStack(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *ApplyRequest, ev *AuditEvent) (string, error) {
	jobID, err := s.removeStack(ctx, user, grant, name, req, ev)
	return jobID, stackEditErr(err)
}

func (s *Service) removeStack(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *ApplyRequest, ev *AuditEvent) (string, error) {
	if !s.StackAvailable() || s.StackAcquire == nil || s.store() == nil {
		return "", editErr(ErrCodeStackUnavailable, nil)
	}
	if req == nil || ev == nil || !ValidStackName(name) || !reActor.MatchString(user) {
		return "", editErr(ErrCodeInvalid, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, StackPreviewBudget)
	defer cancel()
	// A parse slot before the nonce is consumed (SA-8.1).
	parse, release, ok := s.StackAcquire(ctx)
	if !ok {
		return "", editErr(ErrCodeRateLimited, nil)
	}
	release = sync.OnceFunc(release)
	defer release()
	s.jobs.mu.Lock()
	if s.jobs.stopped {
		s.jobs.mu.Unlock()
		return "", editErr(ErrCodeBusy, errors.New("helper is shutting down"))
	}
	s.jobs.stackWG.Add(1)
	s.jobs.mu.Unlock()
	started := false
	defer func() {
		if !started {
			s.jobs.stackWG.Done()
		}
	}()
	nonce, err := s.Nonces.Take(req.ConfirmNonce, user, grant, KindStackRemove, name, s.now())
	if err != nil || nonce.Removal == nil || nonce.Name != name || req.ConfirmName != name {
		return "", editErr(ErrCodeDenied, errors.Join(errors.New("stack confirmation invalid"), err))
	}
	ev.Revision = nonce.Revision
	if s.stateBroken() || !s.jobs.run.TryLock() {
		return "", editErr(ErrCodeBusy, nil)
	}
	j, err := s.prepareStackRemove(ctx, user, name, nonce, parse, ev)
	release()
	if err != nil {
		s.jobs.run.Unlock()
		return "", err
	}
	started = true
	s.jobs.wg.Go(func() {
		defer s.jobs.stackWG.Done()
		s.runStackRemove(j)
	})
	ev.Outcome = "success"
	return j.rec.JobID, nil
}

// prepareStackRemove runs with the job lock held up to the written journal
// and remove_start.
func (s *Service) prepareStackRemove(ctx context.Context, user, name string, nonce *Plan,
	parse func([]byte, string) (*StackDefinition, []StackFinding), ev *AuditEvent) (*removeJob, error) {
	if s.journalsOpen() {
		return nil, editErr(ErrCodeBusy, errors.New("open journal entries pending recovery"))
	}
	plan, err := s.planStackRemove(ctx, name, nonce.Removal.deleteVolumes, parse)
	if hasErrCode(err, ErrCodeNoChanges) {
		return nil, editErr(ErrCodeConflict, errors.New("nothing left to remove"))
	}
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	digest, err := plan.digest()
	if err != nil {
		return nil, editErr(ErrCodeInternal, err)
	}
	if digest != nonce.PlanHash {
		return nil, editErr(ErrCodeConflict, errors.New("stack removal plan changed since preview"))
	}
	if estimated := plan.estimatedSeconds(); estimated > StackJobBudgetSeconds {
		return nil, stackErr(ErrCodeStackBudget, nil, &StackFailure{EstimatedSeconds: estimated, BudgetSeconds: StackJobBudgetSeconds})
	}
	ids := make([]string, 0, len(plan.Containers))
	for _, c := range plan.Containers {
		if s.Locked(c.ID) || s.LockedContainer(ctx, c.ID) {
			return nil, editErr(ErrCodeEditInProgress, errors.New("stack container locked"))
		}
		ids = append(ids, c.ID)
	}
	rec := &StackJournal{
		Version: journalVersionStackRemove, Kind: KindStackRemove, JobID: randomToken(16), User: user, Stack: name,
		PlanHash: hex.EncodeToString(digest[:]), Phase: PhasePrepared, StartedAt: s.now().UTC(), DirDev: plan.dev, DirIno: plan.ino,
		Removal: &stackRemoval{Containers: []stackRemoveContainer{}, Networks: []stackRemoveNetwork{}, Volumes: []stackRemoveVolume{}},
	}
	j := newRemoveJob(rec)
	j.plan, j.requestID = plan, ev.RequestID
	var objects []StackJobObject
	for _, c := range plan.Containers {
		rec.Removal.Containers = append(rec.Removal.Containers, stackRemoveContainer{ID: c.ID, Name: c.Name, WasRunning: c.active()})
		j.services[c.ID] = c.Service
		objects = append(objects, StackJobObject{Kind: StackObjectContainer, Name: c.Name})
	}
	for _, c := range plan.unrelated {
		if c.Name != "" {
			objects = append(objects, StackJobObject{Kind: StackObjectContainer, Name: c.Name, Result: StackObjectKept})
		}
	}
	for _, n := range plan.Networks {
		o := StackJobObject{Kind: StackObjectNetwork, Name: n.Name}
		if n.Remove {
			rec.Removal.Networks = append(rec.Removal.Networks, stackRemoveNetwork{ID: n.ID, Name: n.Name})
		} else {
			o.Result = StackObjectKept
			if n.Reason == StackKeepInUse || n.Reason == StackKeepUnreadable {
				j.notes = append(j.notes, noteNetworkKept)
			}
		}
		j.results[objectKey(o.Kind, o.Name)] = o.Result
		objects = append(objects, o)
	}
	for _, v := range plan.Volumes {
		o := StackJobObject{Kind: StackObjectVolume, Name: v.Name}
		if v.Remove {
			rec.Removal.Volumes = append(rec.Removal.Volumes, stackRemoveVolume{Name: v.Name, Fingerprint: v.Fingerprint})
		} else {
			o.Result = StackObjectKept
			if plan.DeleteVolumes && (v.Reason == StackKeepInUse || v.Reason == StackKeepUnreadable) {
				j.notes = append(j.notes, noteVolumeKept)
			}
		}
		j.results[objectKey(o.Kind, o.Name)] = o.Result
		objects = append(objects, o)
	}
	// ST-39: the directory is still the one the plan was read from.
	s.stacks.mu.Lock()
	root, err := s.stackRootChecked(rec)
	s.stacks.mu.Unlock()
	if err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	_ = root.Close()
	if err := rec.validate(); err != nil {
		return nil, editErr(ErrCodeConflict, fmt.Errorf("stack journal: %w", err))
	}
	s.lockIDs(ids...)
	s.lockJob(rec.JobID)
	if err := s.store().putStackJournal(rec); err != nil {
		s.unlockIDs(ids...)
		s.unlockJob(rec.JobID)
		return nil, editErr(ErrCodeStackUnavailable, fmt.Errorf("write stack journal: %w", err))
	}
	s.stackList.invalidate()
	ev.Kind, ev.JobID, ev.Outcome = KindStackRemove, rec.JobID, "success"
	for _, event := range stackRemoveEvents(*ev, plan.DeleteVolumes, plan.auditObjects()) {
		s.audit(event)
	}
	s.jobs.mu.Lock()
	s.jobs.open++
	if s.jobs.stackStatus == nil {
		s.jobs.stackStatus = map[string]*StackJobStatus{}
	}
	s.pruneStackJobs(s.now())
	s.jobs.stackStatus[rec.JobID] = &StackJobStatus{
		JobID: rec.JobID, Kind: KindStackRemove, Stack: name, Phase: PhasePrepared, Services: []StackJobService{},
		Objects: objects, Message: msgRemoveRunning, Notes: []string{}, user: user,
	}
	s.jobs.mu.Unlock()
	return j, nil
}

// removeEnd is how a removal ended; keep leaves the journal for recovery.
type removeEnd struct {
	outcome, message, step, code, service string
	keep                                  bool
}

func (s *Service) runStackRemove(j *removeJob) {
	ctx, cancel := context.WithTimeout(s.jobs.ctx, s.stackJobBudget())
	defer cancel()
	end := s.stackRemoveForward(ctx, j)
	if end == nil {
		return // simulated process death
	}
	if ctx.Err() != nil && s.jobs.ctx.Err() == nil && end.outcome != OutcomeRemoved && end.code == "" {
		end.code = "timeout"
	}
	s.endStackRemove(j, *end)
}

func (s *Service) setRemovePhase(j *removeJob, phase string) error {
	j.rec.Phase, j.rec.Intent = phase, ""
	err := s.stackJournal(j.rec)
	s.syncRemoveStatus(j, "")
	return err
}

// removeIntent writes the intent before a Docker write; without it the call
// must not happen.
func (s *Service) removeIntent(j *removeJob, intent, current string) error {
	j.rec.Intent = intent
	err := s.stackJournal(j.rec)
	s.syncRemoveStatus(j, current)
	return err
}

func (s *Service) syncRemoveStatus(j *removeJob, current string) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	st, ok := s.jobs.stackStatus[j.rec.JobID]
	if !ok {
		return
	}
	st.Phase, st.CurrentService = j.rec.Phase, current
	for i := range st.Objects {
		o := &st.Objects[i]
		if result, found := j.results[objectKey(o.Kind, o.Name)]; found {
			o.Result = result
		}
	}
}

// stackRemoveForward runs the phases of spec §5. It returns nil only for a
// simulated crash.
func (s *Service) stackRemoveForward(ctx context.Context, j *removeJob) *removeEnd {
	r := j.rec
	interrupted := &removeEnd{outcome: OutcomeInterrupted, message: msgRemoveInterrupted, keep: true}
	if s.interrupted() {
		return interrupted
	}
	if err := s.setRemovePhase(j, StackPhaseStopping); err != nil {
		return s.stackRemoveRollback(ctx, j, intentRemoveStop, "")
	}
	if s.crashAt("phase:" + StackPhaseStopping) {
		return nil
	}
	for i := range r.Removal.Containers {
		c := &r.Removal.Containers[i]
		if !c.WasRunning {
			continue
		}
		if s.interrupted() {
			return interrupted
		}
		service := j.services[c.ID]
		if err := s.removeIntent(j, intentRemoveStop, service); err != nil {
			return s.stackRemoveRollback(ctx, j, intentRemoveStop, service)
		}
		if s.crashAt("intent:stop:" + c.Name) {
			return nil
		}
		timeout := j.plan.stopTimeout(c.ID)
		j.attempted[c.ID] = true
		cctx, cancel := context.WithTimeout(ctx, time.Duration(timeout+15)*time.Second)
		err := s.Engine.ContainerStop(cctx, c.ID, timeout)
		cancel()
		if err != nil && !errors.Is(err, ErrNotFound) {
			s.log().Warn("stack remove: stop failed", "job", r.JobID, "container", c.ID, "error", err)
			return s.stackRemoveRollback(ctx, j, intentRemoveStop, service)
		}
		c.Stopped = true
		_ = s.stackJournal(r) // logged; the recovery starts every running one
	}
	if s.interrupted() {
		return interrupted
	}
	if err := s.setRemovePhase(j, StackPhaseRemoving); err != nil {
		return s.stackRemoveRollback(ctx, j, intentRemoveContainer, "")
	}
	if s.crashAt("phase:" + StackPhaseRemoving) {
		return nil
	}
	for i := range r.Removal.Containers {
		c := &r.Removal.Containers[i]
		if s.interrupted() {
			return interrupted
		}
		service := j.services[c.ID]
		partial := &removeEnd{outcome: OutcomeRemovePartial, message: msgRemovePartial, step: intentRemoveContainer, service: service}
		key := objectKey(StackObjectContainer, c.Name)
		if err := s.removeIntent(j, intentRemoveContainer, service); err != nil {
			partial.code = ErrCodeStackStorage
			return partial
		}
		if s.crashAt("intent:container_remove:" + c.Name) {
			return nil
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.Engine.ContainerRemoveKeepVolumes(cctx, c.ID)
		cancel()
		switch {
		case err == nil:
			j.results[key] = StackObjectRemoved
		case errors.Is(err, ErrNotFound):
			j.results[key] = StackObjectAlreadyGone
		case s.interrupted():
			return interrupted // the call was cut off, nothing is known
		default:
			s.log().Warn("stack remove: container not removed", "job", r.JobID, "container", c.ID, "error", err)
			j.results[key] = StackObjectFailed
			return partial
		}
		c.Removed = true
		s.dropBackupEntry(c.ID) // logs its own failure; a stale entry is harmless
		_ = s.stackJournal(r)
	}
	for _, n := range r.Removal.Networks {
		if s.interrupted() {
			return interrupted
		}
		key := objectKey(StackObjectNetwork, n.Name)
		if err := s.removeIntent(j, intentRemoveNetwork, ""); err != nil {
			j.results[key] = StackObjectFailed
			j.notes = append(j.notes, noteNetworkKept)
			continue
		}
		if s.crashAt("intent:network_remove:" + n.Name) {
			return nil
		}
		j.results[key] = s.removeStackNetwork(ctx, r.Stack, n)
		switch j.results[key] {
		case StackObjectRemoved, StackObjectAlreadyGone:
			s.stripAdopted(r, n.Name, "")
		default:
			j.notes = append(j.notes, noteNetworkKept)
		}
		if s.crashAt("after:network_remove:" + n.Name) {
			return nil
		}
	}
	for _, v := range r.Removal.Volumes {
		if s.interrupted() {
			return interrupted
		}
		key := objectKey(StackObjectVolume, v.Name)
		if err := s.removeIntent(j, intentRemoveVolume, ""); err != nil {
			j.results[key] = StackObjectFailed
			j.notes = append(j.notes, noteVolumeKept)
			continue
		}
		if s.crashAt("intent:volume_remove:" + v.Name) {
			return nil
		}
		j.results[key] = s.removeStackVolume(ctx, v)
		switch j.results[key] {
		case StackObjectRemoved, StackObjectAlreadyGone:
			s.stripAdopted(r, "", v.Name)
		default:
			j.notes = append(j.notes, noteVolumeKept)
		}
	}
	if s.interrupted() {
		return interrupted
	}
	if err := s.stackRemoveCommit(ctx, r); errors.Is(err, errCrash) {
		return nil
	} else if err != nil {
		s.log().Error("stack remove: commit failed", "job", r.JobID, "error", err)
		return &removeEnd{outcome: OutcomeRemovePartial, message: msgRemoveUncommitted, step: intentCommit, code: ErrCodeStackStorage, keep: true}
	}
	message := msgRemoveDone
	if len(j.notes) > 0 {
		message = msgRemoveDoneKept
	}
	return &removeEnd{outcome: OutcomeRemoved, message: message}
}

func (p *stackRemovePlan) stopTimeout(id string) int {
	for _, c := range p.Containers {
		if c.ID == id {
			return c.StopTimeout
		}
	}
	return 10
}

// stackRemoveRollback starts again what the job stopped; nothing has been
// removed yet.
func (s *Service) stackRemoveRollback(ctx context.Context, j *removeJob, step, service string) *removeEnd {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StackRollbackBudget)
	defer cancel()
	failed := false
	list := j.rec.Removal.Containers
	for i := len(list) - 1; i >= 0; i-- {
		c := list[i]
		if !c.WasRunning || !j.attempted[c.ID] {
			continue
		}
		if s.interrupted() {
			return &removeEnd{outcome: OutcomeInterrupted, message: msgRemoveInterrupted, keep: true}
		}
		if err := s.restartRemoved(ctx, j, c); err != nil {
			s.log().Error("stack remove: restart failed", "job", j.rec.JobID, "container", c.ID, "error", err)
			failed = true
		}
	}
	if failed {
		j.notes = append(j.notes, noteRestartFailed)
		return &removeEnd{outcome: OutcomeRemovePartial, message: msgRemovePartial, step: step, service: service}
	}
	return &removeEnd{outcome: OutcomeRolledBack, message: msgRemoveRolledBack, step: step, service: service}
}

// restartRemoved starts a container that was running before the job. One
// with the job label goes through the checked start, like every start of it;
// its audit event belongs to the removal job.
func (s *Service) restartRemoved(ctx context.Context, j *removeJob, container stackRemoveContainer) error {
	id := container.ID
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	st, err := s.liveState(c, id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil || st.State.Running || st.State.Restarting {
		return err
	}
	if _, labelled := st.Config.Labels[JobLabel]; !labelled {
		return s.Engine.ContainerStart(c, id)
	}
	_, ev, err := s.checkedStart(ctx, j.rec.User, id, "start", true)
	ev.JobID = j.rec.JobID
	ev.RequestID = j.requestID
	if ev.Name == "" {
		ev.Name = container.Name
	}
	if j.plan == nil { // recovery
		ev.User, ev.TriggerUser = "system", j.rec.User
	}
	s.audit(*ev)
	return err
}

// removeStackNetwork checks the network again right before the DELETE by its
// full ID: unchanged, empty and referenced by no container (spec §5).
func (s *Service) removeStackNetwork(ctx context.Context, stack string, n stackRemoveNetwork) string {
	engine, ok := s.Engine.(StackWriteEngine)
	if !ok {
		return StackObjectFailed
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	fail := func(err error) string {
		if errors.Is(err, ErrNotFound) {
			return StackObjectAlreadyGone
		}
		s.log().Warn("stack remove: network not removed", "network", n.ID, "error", err)
		return StackObjectFailed
	}
	raw, err := s.Engine.NetworkInspect(ctx, n.ID)
	if err != nil {
		return fail(err)
	}
	info, err := parseStackNetwork(raw)
	if err != nil {
		return fail(err)
	}
	if info.ID != n.ID || info.Name != n.Name || info.Labels[composeProjectLabel] != stack || len(info.Containers) != 0 {
		return StackObjectKept
	}
	all, err := s.Engine.ContainerList(ctx)
	if err != nil || slices.ContainsFunc(all, func(c ContainerSummary) bool {
		return c.NetworkSettings == nil || refersToNetwork(c, n.Name, n.ID)
	}) {
		return StackObjectKept
	}
	if err := engine.NetworkRemove(ctx, n.ID); err != nil {
		return fail(err)
	}
	return StackObjectRemoved
}

// removeStackVolume deletes a volume only while it is still the one of the
// preview: Docker removes volumes by name.
func (s *Service) removeStackVolume(ctx context.Context, v stackRemoveVolume) string {
	engine, ok := s.Engine.(StackWriteEngine)
	if !ok {
		return StackObjectFailed
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	fail := func(err error) string {
		if errors.Is(err, ErrNotFound) {
			return StackObjectAlreadyGone
		}
		s.log().Warn("stack remove: volume not removed", "volume", v.Name, "error", err)
		return StackObjectFailed
	}
	info, err := s.inspectRemoveVolume(ctx, v.Name)
	if err != nil {
		return fail(err)
	}
	if !isStackVolumeFingerprint(info, v.Fingerprint) {
		return StackObjectKept
	}
	if err := engine.VolumeRemove(ctx, v.Name); err != nil {
		return fail(err)
	}
	return StackObjectRemoved
}

// rewriteStackMetadata is a read-modify-write of stack.json under stacks.mu
// after the identity check (ST-39). change reports whether to write.
func (s *Service) rewriteStackMetadata(r *StackJournal, change func(*stackMetadata) bool) error {
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	defer s.stackList.invalidate()
	root, err := s.stackRootChecked(r)
	if err != nil {
		st.broken[r.Stack] = true
		return &stackStorageError{err: err}
	}
	defer root.Close()
	meta, err := readStackMetadata(root, r.Stack)
	if err != nil {
		return &stackStorageError{err: err}
	}
	if !change(meta) {
		return nil
	}
	if err := meta.validate(r.Stack); err != nil {
		return &stackStorageError{err: err}
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return &stackStorageError{err: err}
	}
	if err := (&stateStore{root: root}).writeAtomic(".", stackMetadataFile, data); err != nil {
		return &stackStorageError{err: err}
	}
	return nil
}

// pruneAdoption drops the adoption once nothing but removed containers is
// left in it.
func pruneAdoption(meta *stackMetadata, removed map[string]bool) {
	a := meta.Adopted
	if a == nil || len(a.Networks)+len(a.Volumes) != 0 {
		return
	}
	for _, id := range a.Containers {
		if !removed[id] {
			return
		}
	}
	meta.Adopted = nil
}

func (r *StackJournal) removedIDs() map[string]bool {
	out := map[string]bool{}
	for _, c := range r.Removal.Containers {
		if c.Removed {
			out[c.ID] = true
		}
	}
	return out
}

// stripAdopted takes a removed network or volume out of the adoption, or a
// later preview would report a name conflict. A failure is logged only; the
// commit writes stack.json again.
func (s *Service) stripAdopted(r *StackJournal, network, volume string) {
	removed := r.removedIDs()
	err := s.rewriteStackMetadata(r, func(meta *stackMetadata) bool {
		a := meta.Adopted
		if a == nil || a.Networks[network] == "" && a.Volumes[volume] == "" {
			return false
		}
		delete(a.Networks, network)
		delete(a.Volumes, volume)
		pruneAdoption(meta, removed)
		return true
	})
	if err != nil {
		s.log().Error("stack remove: adoption not updated", "stack", r.Stack, "error", err)
	}
}

// goneAdoption names the adopted networks and volumes Docker no longer has,
// so that a later deployment does not report a name conflict.
func (s *Service) goneAdoption(ctx context.Context, name string) (networks, volumes []string, err error) {
	s.stacks.mu.Lock()
	root, err := s.stacks.open(name)
	var meta *stackMetadata
	if err == nil {
		meta, err = readStackMetadata(root, name)
		_ = root.Close()
	}
	s.stacks.mu.Unlock()
	if err != nil {
		return nil, nil, &stackStorageError{err: err}
	}
	if meta.Adopted == nil {
		return nil, nil, nil
	}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for network := range meta.Adopted.Networks {
		if _, err := s.Engine.NetworkInspect(c, network); errors.Is(err, ErrNotFound) {
			networks = append(networks, network)
		}
	}
	for volume := range meta.Adopted.Volumes {
		if _, err := s.Engine.VolumeInspect(c, volume); errors.Is(err, ErrNotFound) {
			volumes = append(volumes, volume)
		}
	}
	return networks, volumes, nil
}

// stackRemoveCommit is phase committing: the stack becomes not deployed.
// stack.json is written before deployed.yaml is deleted; both steps repeat
// without harm, so a recovery runs it again.
func (s *Service) stackRemoveCommit(ctx context.Context, r *StackJournal) error {
	r.Phase, r.Intent = StackPhaseCommitting, intentCommit
	if err := s.stackJournal(r); err != nil {
		return &stackStorageError{err: err}
	}
	if s.crashAt("phase:" + StackPhaseCommitting) {
		return errCrash
	}
	networks, volumes, err := s.goneAdoption(ctx, r.Stack)
	if err != nil {
		return err
	}
	removed := r.removedIDs()
	if err := s.rewriteStackMetadata(r, func(meta *stackMetadata) bool {
		meta.DeployedRevision, meta.DeployedAt, meta.DeployedBy = "", nil, ""
		meta.DeployedServices, meta.DeployedProfiles = []deployedStackService{}, nil
		meta.LastJobID, meta.LastOutcome = r.JobID, OutcomeRemoved
		if a := meta.Adopted; a != nil {
			// Every container of the stack is gone.
			a.Containers = map[string]string{}
			for _, n := range networks {
				delete(a.Networks, n)
			}
			for _, v := range volumes {
				delete(a.Volumes, v)
			}
			pruneAdoption(meta, removed)
		}
		return true
	}); err != nil {
		return err
	}
	if s.crashAt("stack:after_metadata") {
		return errCrash
	}
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	defer s.stackList.invalidate()
	root, err := s.stackRootChecked(r)
	if err != nil {
		st.broken[r.Stack] = true
		return &stackStorageError{err: err}
	}
	defer root.Close()
	if err := root.Remove(stackDeployedFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &stackStorageError{err: fmt.Errorf("remove deployed.yaml: %w", err)}
	}
	if err := (&stateStore{root: root}).syncDir("."); err != nil {
		return &stackStorageError{err: err}
	}
	_, _, err = st.load(root, r.Stack)
	s.observeStack(r.Stack, err)
	r.Phase, r.Intent = PhaseCommitted, ""
	_ = s.stackJournal(r) // logged; committing repeats without harm
	return nil
}

// recordRemovePartial writes lastOutcome; deployed* stays.
func (s *Service) recordRemovePartial(r *StackJournal) error {
	return s.rewriteStackMetadata(r, func(meta *stackMetadata) bool {
		meta.LastJobID, meta.LastOutcome = r.JobID, OutcomeRemovePartial
		return true
	})
}

// settleStackRemove drops the journal and frees the locks unless it must
// stay for a recovery.
func (s *Service) settleStackRemove(r *StackJournal, keep bool) {
	if keep {
		return
	}
	if err := s.store().dropStackJournal(r); err != nil {
		s.log().Error("stack journal not removed; recovery will finish it", "job", r.JobID, "error", err)
		return
	}
	s.unlockIDs(r.containerIDs()...)
	s.unlockJob(r.JobID)
	s.jobs.mu.Lock()
	s.jobs.open = max(s.jobs.open-1, 0)
	s.jobs.mu.Unlock()
}

func (s *Service) endStackRemove(j *removeJob, end removeEnd) {
	r := j.rec
	if end.outcome == OutcomeRemovePartial && !end.keep {
		if err := s.recordRemovePartial(r); err != nil {
			s.log().Error("stack remove: outcome not stored", "job", r.JobID, "error", err)
			end.code, end.keep = ErrCodeStackStorage, true
		}
	}
	s.settleStackRemove(r, end.keep)
	slices.Sort(j.notes)
	j.notes = slices.Compact(j.notes)
	step := end.step
	if end.service != "" && step != "" {
		step = end.service + ":" + step
	}
	base := AuditEvent{
		Operation: "stack_remove_end", Kind: KindStackRemove, Outcome: end.outcome, User: r.User, JobID: r.JobID, Name: r.Stack,
		RequestID: j.requestID, Step: step, Note: joinNotes(append([]string{end.code}, j.notes...)...),
		DurationMS: time.Since(j.started).Milliseconds(),
	}
	for _, event := range stackRemoveEvents(base, j.plan.DeleteVolumes, j.auditResults()) {
		s.audit(event)
	}
	s.jobs.mu.Lock()
	if st, ok := s.jobs.stackStatus[r.JobID]; ok {
		o := end.outcome
		st.Outcome, st.Message, st.Phase, st.done = &o, end.message, r.Phase, s.now()
		st.CurrentService, st.Step, st.Code = end.service, end.step, end.code
		st.Notes = slices.Clone(j.notes)
		if st.Notes == nil {
			st.Notes = []string{}
		}
		for i := range st.Objects {
			obj := &st.Objects[i]
			if result, found := j.results[objectKey(obj.Kind, obj.Name)]; found {
				obj.Result = result
			}
			if obj.Result == "" && end.outcome != OutcomeInterrupted {
				obj.Result = StackObjectKept
			}
		}
	}
	s.jobs.mu.Unlock()
	s.stackList.invalidate()
	if end.outcome == OutcomeInterrupted {
		return // the process ends; lock and journal stay for recovery
	}
	s.jobs.run.Unlock()
}

// recoverStackRemove handles one removal journal after a restart (spec §6).
// From phase removing on it neither removes nor starts anything, except for
// finishing a commit. It reports whether Docker could not be asked.
func (s *Service) recoverStackRemove(ctx context.Context, r *StackJournal) bool {
	j := newRemoveJob(r)
	var outcome, code string
	keep := false
	switch r.Phase {
	case PhasePrepared, StackPhaseStopping:
		for _, c := range r.Removal.Containers {
			j.attempted[c.ID] = true
		}
		end := s.stackRemoveRollback(ctx, j, intentRemoveStop, "")
		if end.outcome == OutcomeInterrupted {
			return false
		}
		outcome = end.outcome
	case StackPhaseRemoving:
		for i := range r.Removal.Containers {
			c := &r.Removal.Containers[i]
			_, err := s.liveState(ctx, c.ID)
			switch {
			case errors.Is(err, ErrNotFound):
				c.Removed = true
				s.dropBackupEntry(c.ID)
				j.results[objectKey(StackObjectContainer, c.Name)] = StackObjectRemoved
			case err != nil:
				return true
			default:
				j.results[objectKey(StackObjectContainer, c.Name)] = StackObjectKept
			}
		}
		// An inspect settles what happened to an open intent.
		for _, n := range r.Removal.Networks {
			_, err := s.Engine.NetworkInspect(ctx, n.ID)
			switch {
			case errors.Is(err, ErrNotFound):
				j.results[objectKey(StackObjectNetwork, n.Name)] = StackObjectRemoved
				s.stripAdopted(r, n.Name, "")
			case err != nil:
				return true
			default:
				j.results[objectKey(StackObjectNetwork, n.Name)] = StackObjectKept
			}
		}
		for _, v := range r.Removal.Volumes {
			_, err := s.Engine.VolumeInspect(ctx, v.Name)
			switch {
			case errors.Is(err, ErrNotFound):
				j.results[objectKey(StackObjectVolume, v.Name)] = StackObjectRemoved
				s.stripAdopted(r, "", v.Name)
			case err != nil:
				return true
			default:
				j.results[objectKey(StackObjectVolume, v.Name)] = StackObjectKept
			}
		}
		outcome = OutcomeRemovePartial
	case StackPhaseCommitting:
		outcome = OutcomeRemoved
		err := s.stackRemoveCommit(ctx, r)
		if errors.Is(err, errCrash) {
			return false
		}
		if err != nil {
			s.log().Error("stack recovery failed", "job", r.JobID, "error", err)
			outcome, code, keep = OutcomeRemovePartial, ErrCodeStackStorage, true
		}
	case PhaseCommitted:
		outcome = OutcomeRemoved
	default:
		return false
	}
	if outcome == OutcomeRemovePartial && !keep {
		if err := s.recordRemovePartial(r); err != nil {
			s.log().Error("stack recovery: outcome not stored", "job", r.JobID, "error", err)
			code, keep = ErrCodeStackStorage, true
		}
	}
	s.settleStackRemove(r, keep)
	slices.Sort(j.notes)
	base := AuditEvent{
		Operation: "recover", Kind: KindStackRemove, Outcome: outcome, User: "system", TriggerUser: r.User,
		JobID: r.JobID, Name: r.Stack, Note: joinNotes(append([]string{code}, j.notes...)...),
		DurationMS: time.Since(j.started).Milliseconds(),
	}
	// The journal does not store deleteVolumes, so the events leave it out.
	for _, event := range withoutDeleteVolumes(stackRemoveEvents(base, false, j.auditResults())) {
		s.audit(event)
	}
	return false
}
