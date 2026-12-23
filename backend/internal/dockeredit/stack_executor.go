package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Stack job budgets (ST-31, ST-34, SA-10).
const (
	StackJobBudget      = StackJobBudgetSeconds * time.Second
	StackRollbackBudget = StackRollbackBudgetSeconds * time.Second
)

// Fixed status messages of a stack job (stack spec §11.6). They never
// contain Docker raw text.
const (
	msgStackRunning         = "Stack wird bereitgestellt."
	msgStackApplied         = "Stack wurde bereitgestellt."
	msgStackAppliedLeftover = "Stack wurde bereitgestellt. Nicht entfernte Sicherungen werden beim nächsten Aufräumen entfernt."
	msgStackRolledBack      = "Stack wurde nicht bereitgestellt, alle Dienste wurden zurückgesetzt."
	msgStackRolledBackData  = msgStackRolledBack + " Neue Dienstversionen können Daten in Volumes bereits migriert haben. Prüfe die betroffenen Dienste."
	msgStackRollbackFailed  = "Zurücksetzen des Stacks fehlgeschlagen. Bitte die Dienste prüfen; weitere Vorgänge bleiben gesperrt."
	msgStackInterrupted     = "Bereitstellung wurde durch das Beenden des Helpers unterbrochen. Sie wird beim nächsten Start abgeschlossen oder zurückgesetzt."
	// Messages of a stack update (container-update spec §9).
	msgUpdateRunning         = "Stack wird aktualisiert."
	msgUpdateApplied         = "Stack wurde aktualisiert."
	msgUpdateAppliedLeftover = "Stack wurde aktualisiert. Nicht entfernte Sicherungen werden beim nächsten Aufräumen entfernt."
	msgUpdateRolledBack      = "Stack wurde nicht aktualisiert, alle Dienste wurden zurückgesetzt."
	msgUpdateRolledBackData  = msgUpdateRolledBack + " Neue Dienstversionen können Daten in Volumes bereits migriert haben. Prüfe die betroffenen Dienste."
	msgUpdateTagNotRestored  = msgUpdateRolledBack + " Mindestens ein Tag zeigt noch auf das neue Image."
	msgUpdateInterrupted     = "Aktualisierung wurde durch das Beenden des Helpers unterbrochen. Sie wird beim nächsten Start abgeschlossen oder zurückgesetzt."
)

// Notes of a stack job (stack spec §11.6).
const (
	noteNetworkKept = "network_kept"
	noteVolumesKept = "volumes_created_kept"
)

// errInterrupted ends a stack job or recovery after SIGTERM: no new step
// starts, the journal stays (§11.8).
var errInterrupted = errors.New("stack job interrupted by shutdown")

// StackParseAcquirer takes one of the helper-wide parse slots (ST-26) and
// returns a parser bound to it. Apply holds the slot from before the nonce
// is consumed until its plan is rebuilt (SA-8.1); ok is false when no slot
// became free within two seconds.
type StackParseAcquirer func(ctx context.Context) (parse func(raw []byte, name string) (*StackDefinition, []StackFinding), release func(), ok bool)

// StackJobService is one service in the stack job status.
type StackJobService struct {
	Service string `json:"service"`
	Action  string `json:"action"`
	Phase   string `json:"phase"`
}

// StackJobStatus is the status of a stack apply job (stack spec §11.6).
type StackJobStatus struct {
	JobID          string            `json:"jobId"`
	Kind           string            `json:"kind"`
	Stack          string            `json:"stack"`
	Phase          string            `json:"phase"`
	Outcome        *string           `json:"outcome"`
	CurrentService string            `json:"currentService"`
	Step           string            `json:"step,omitempty"`
	Services       []StackJobService `json:"services"`
	Code           string            `json:"code"`
	Message        string            `json:"message"`
	Notes          []string          `json:"notes"`
	ExitCode       *int              `json:"exitCode,omitempty"`
	LastState      string            `json:"lastState,omitempty"`
	// Hints are tag_restore_failed and tag_moved_externally of an update.
	Hints []string `json:"hints,omitempty"`
	// Objects are the containers, networks and volumes of a removal.
	Objects []StackJobObject `json:"objects,omitempty"`

	user string
	done time.Time
}

// stackJob is one running apply job, owned by its goroutine. plan is the
// plan rebuilt by the apply check from fresh Docker and host state (A1);
// nothing of the preview's plan except its digest is used.
type stackJob struct {
	rec        *StackJournal
	plan       *stackPlan
	deps       map[string]map[string]string
	wait       time.Duration
	dockerRoot string
	started    time.Time
	requestID  string
	netIDs     map[string]string
	// assigned are the subnets Docker reported for each created network
	// in the post-create check (apply_end audit).
	assigned map[string][]string
	current  string
}

// Interrupt stops running stack jobs and recoveries after their current
// Docker call (SIGTERM, stack spec §11.8). It is safe to call more than once.
func (s *Service) Interrupt() {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if s.jobs.stop == nil {
		s.jobs.stop = make(chan struct{})
	}
	if !s.jobs.stopped {
		s.jobs.stopped = true
		close(s.jobs.stop)
	}
}

func (s *Service) interrupted() bool {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.stopped
}

func (s *Service) stopChan() <-chan struct{} {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if s.jobs.stop == nil {
		s.jobs.stop = make(chan struct{})
	}
	return s.jobs.stop
}

// interruptible returns a context that ends on [Service.Interrupt]. Only
// waiting loops use it; running Docker calls finish (§11.8 point 1).
func (s *Service) interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	c, cancel := context.WithCancel(ctx)
	stop := s.stopChan()
	go func() { // ends with c
		select {
		case <-stop:
			cancel()
		case <-c.Done():
		}
	}()
	return c, cancel
}

// WaitStackJobs waits until running stack jobs reached an end state or
// wrote their interrupted journal, or until ctx ends. It reports whether
// all jobs ended.
func (s *Service) WaitStackJobs(ctx context.Context) bool {
	done := make(chan struct{})
	go func() { // returns once the jobs ended; abandoned only at process exit
		s.jobs.stackWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *Service) stackJobBudget() time.Duration {
	if s.jobs.stackBudget > 0 {
		return s.jobs.stackBudget
	}
	return StackJobBudget
}

// stackRollbackBudget is ST-34 computed from the journal: the actions that
// already happened and the networks created, at most 30 minutes.
func (s *Service) stackRollbackBudget(r *StackJournal) time.Duration {
	if s.jobs.stackRollbackBudget > 0 {
		return s.jobs.stackRollbackBudget
	}
	secs := 30 // file operations
	for _, sv := range r.Services {
		if sv.Action == StackActionUnchanged || sv.Phase == PhasePrepared && sv.Intent == "" {
			continue
		}
		switch sv.Action {
		case StackActionReplace:
			secs += 80
		case StackActionCreate:
			secs += 30
		case StackActionStart:
			secs += sv.StopTimeout + 15
		}
	}
	secs += 20*len(r.NetworksCreated) + 30*len(r.Tags)
	if len(r.Folders) != 0 {
		secs += stackFolderRollbackSeconds
	}
	return time.Duration(min(secs, StackRollbackBudgetSeconds)) * time.Second
}

// ApplyStack runs the synchronous apply check of stack spec §11.2 and starts
// the job. The caller has verified the elevation grant (F-2b). ev is the
// apply_start audit event of the caller; ApplyStack fills it without env or
// label values, YAML, command or nonce.
func (s *Service) ApplyStack(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *ApplyRequest, ev *AuditEvent) (string, error) {
	jobID, err := s.applyStack(ctx, user, grant, name, req, ev)
	return jobID, stackEditErr(err)
}

// stackPrepare is the part of an apply check that differs between
// deployment and update.
type stackPrepare func(ctx context.Context, user, name string, nonce *Plan, parse func([]byte, string) (*StackDefinition, []StackFinding), release func(), ev *AuditEvent) (*stackJob, error)

func (s *Service) applyStack(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *ApplyRequest, ev *AuditEvent) (string, error) {
	if req == nil {
		return "", editErr(ErrCodeInvalid, nil)
	}
	confirm := func(*Plan) error {
		if req.ConfirmName != name {
			return editErr(ErrCodeDenied, errors.New("stack confirmation invalid"))
		}
		return nil
	}
	return s.applyStackJob(ctx, user, grant, name, req.ConfirmNonce, confirm, ev, KindStack, s.prepareStackJob)
}

// applyStackJob consumes a nonce of kind, asks confirm whether the request
// confirms its plan and starts the job prepare builds.
func (s *Service) applyStackJob(ctx context.Context, user string, grant [sha256.Size]byte, name, nonce string, confirm func(*Plan) error,
	ev *AuditEvent, kind string, prepare stackPrepare) (string, error) {
	if !s.StackAvailable() || s.StackAcquire == nil || s.store() == nil {
		return "", editErr(ErrCodeStackUnavailable, nil)
	}
	if ev == nil || !ValidStackName(name) || !reActor.MatchString(user) {
		return "", editErr(ErrCodeInvalid, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, StackPreviewBudget)
	defer cancel()
	// 0a: a parse slot before the nonce is consumed (SA-8.1).
	parse, release, ok := s.StackAcquire(ctx)
	if !ok {
		return "", editErr(ErrCodeRateLimited, nil)
	}
	release = sync.OnceFunc(release)
	defer release()
	// SA-10: after SIGTERM no new job starts. The WaitGroup slot is
	// reserved under jobs.mu, so WaitStackJobs (called after Interrupt)
	// never races with an Add.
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
	// 1: nonce first, then its confirmation.
	plan, err := s.Nonces.Take(nonce, user, grant, kind, name, s.now())
	if err != nil || plan.Stack == nil || plan.Name != name {
		return "", editErr(ErrCodeDenied, errors.Join(errors.New("stack confirmation invalid"), err))
	}
	ev.Revision = plan.Revision
	if err := confirm(plan); err != nil {
		return "", err
	}
	// 2
	if s.stateBroken() || !s.jobs.run.TryLock() {
		return "", editErr(ErrCodeBusy, nil)
	}
	j, err := prepare(ctx, user, name, plan, parse, release, ev)
	if err != nil {
		s.jobs.run.Unlock()
		return "", err
	}
	started = true
	s.jobs.wg.Go(func() {
		defer s.jobs.stackWG.Done()
		s.runStackJob(j)
	})
	ev.Outcome = "success"
	return j.rec.JobID, nil
}

// prepareStackJob is steps 3-5 of §11.2 with the job lock held. The draft is
// read once under the stack mutex, resolved without it (env files must never
// be read under the mutex, stack env folders spec §4) and compared again
// under the mutex before anything is written (A-3). The plan is rebuilt from
// exactly the buffer that becomes applying.yaml (A1, ST-33).
func (s *Service) prepareStackJob(ctx context.Context, user, name string, nonce *Plan, parse func([]byte, string) (*StackDefinition, []StackFinding), release func(), ev *AuditEvent) (*stackJob, error) {
	s.jobs.mu.Lock()
	blocked := s.jobs.open > 0 || s.jobs.broken
	s.jobs.mu.Unlock()
	if blocked {
		return nil, editErr(ErrCodeBusy, errors.New("open journal entries pending recovery"))
	}
	st := s.stacks
	// 3: one buffer, read once (ST-33); load checks its hash.
	st.mu.Lock()
	snap, err := s.readStackSnapshot(st, name)
	st.mu.Unlock()
	if err != nil {
		return nil, err
	}
	meta, draft := snap.meta, snap.draft
	if meta.DraftRevision != nonce.Revision || stackRevision(draft) != nonce.Revision {
		return nil, editErr(ErrCodeStackRevision, nil)
	}
	ev.DeployedRevision, ev.ProjectDirectory = meta.DeployedRevision, meta.ProjectDirectory
	info, err := s.stackEngineInfo(ctx)
	if err != nil {
		return nil, err
	}
	def, findings := parse(draft, name)
	release() // the parse slot is free again after step 3 (SA-8.1)
	if def == nil || def.Name != name {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: findings})
	}
	var profiles []string
	if nonce.Stack != nil {
		profiles = nonce.Stack.Profiles
	}
	selected, finding := chooseStackProfiles(def, profiles)
	if finding != nil || len(selected.Services) == 0 {
		return nil, editErr(ErrCodeConflict, nil)
	}
	resolved, err := s.resolveStack(ctx, user, meta.ProjectDirectory, selected, ev)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(resolved.findings) != 0 {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: resolved.findings})
	}
	def = resolved.def
	if resolved.foreignAuthor(user, meta) {
		ev.DraftSavedBy = meta.DraftSavedBy
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := s.recheckStackSnapshot(st, name, snap)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	checked, err := s.checkStack(ctx, user, def, info, false, meta.Adopted, nil, true)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(checked.missing) != 0 {
		return nil, stackErr(ErrCodeImageMissing, nil, &StackFailure{MissingImages: checked.missing})
	}
	if checked.failCode != "" {
		return nil, stackErr(checked.failCode, nil, &StackFailure{Findings: checked.findings})
	}
	fresh, err := buildStackPlan(def, nonce.Revision, checked)
	if hasErrCode(err, ErrCodeNoChanges) {
		return nil, editErr(ErrCodeConflict, errors.New("stack has no changes any more"))
	}
	if err != nil {
		return nil, err
	}
	fresh.ProjectDirectory, fresh.DraftSavedBy = meta.ProjectDirectory, meta.DraftSavedBy
	if len(fresh.Folders) != 0 && meta.DraftSavedBy != user {
		ev.DraftSavedBy = meta.DraftSavedBy
	}
	digest, err := fresh.digest()
	if err != nil {
		return nil, editErr(ErrCodeInternal, err)
	}
	if digest != nonce.PlanHash {
		return nil, editErr(ErrCodeConflict, errors.New("stack plan changed since preview"))
	}
	if forward, rollback := stackBudget(fresh, nonce.WaitSeconds); forward > StackJobBudgetSeconds || rollback > StackRollbackBudgetSeconds {
		return nil, stackErr(ErrCodeStackBudget, nil, &StackFailure{EstimatedSeconds: forward, BudgetSeconds: StackJobBudgetSeconds})
	}
	if err := ctx.Err(); err != nil {
		return nil, stackContextErr(ctx, err)
	}
	return s.startStackJob(ctx, &stackStart{
		user: user, name: name, kind: KindStack, nonce: nonce, plan: fresh, checked: checked, def: def, info: info,
		root: root, dev: snap.dev, ino: snap.ino, draft: draft, ev: ev,
	})
}

// recheckStackSnapshot opens the stack again and compares directory,
// revisions, author and project directories with the snapshot the check
// worked on (A-3). The stack mutex is held; the caller closes the root.
func (s *Service) recheckStackSnapshot(st *stackStore, name string, snap *stackDraftSnapshot) (*os.Root, error) {
	now, err := s.readStackSnapshot(st, name)
	if err != nil {
		return nil, err
	}
	a, b := snap.meta, now.meta
	if a.DraftRevision != b.DraftRevision || a.DeployedRevision != b.DeployedRevision {
		return nil, editErr(ErrCodeStackRevision, nil)
	}
	if now.dev != snap.dev || now.ino != snap.ino || a.DraftSavedBy != b.DraftSavedBy ||
		a.ProjectDirectory != b.ProjectDirectory || a.DeployedProjectDirectory != b.DeployedProjectDirectory {
		return nil, editErr(ErrCodeConflict, errors.New("stack changed during the check"))
	}
	root, err := st.open(name)
	if err != nil {
		return nil, stackOpenError(err)
	}
	return root, nil
}

// stackStart is what a passed apply check hands to [Service.startStackJob].
type stackStart struct {
	user, name, kind string
	nonce            *Plan
	plan             *stackPlan // rebuilt by this check
	checked          *stackChecked
	def              *StackDefinition
	info             EngineInfo
	root             *os.Root
	dev, ino         uint64
	draft            []byte // becomes applying.yaml; nil for an update
	ev               *AuditEvent
}

// startStackJob locks the containers, writes applying.yaml and the journal
// and registers the job (steps 4 and 5 of §11.2). The stack mutex is held.
func (s *Service) startStackJob(ctx context.Context, p *stackStart) (*stackJob, error) {
	user, name, nonce, fresh, checked, def, info := p.user, p.name, p.nonce, p.plan, p.checked, p.def, p.info
	root, dev, ino, draft, ev := p.root, p.dev, p.ino, p.draft, p.ev
	// 4: every container of the project is free and becomes locked.
	ids := make([]string, 0, len(checked.inv.containers))
	for _, row := range checked.inv.containers {
		ids = append(ids, row.ID)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if s.Locked(id) || s.LockedContainer(ctx, id) {
			return nil, editErr(ErrCodeEditInProgress, errors.New("stack container locked"))
		}
	}
	jobID := randomToken(16)
	rec := &StackJournal{
		Version: journalVersionStack, Kind: p.kind, JobID: jobID, User: user, Stack: name,
		Revision: nonce.Revision, PlanHash: hex.EncodeToString(nonce.PlanHash[:]), KeepBackup: nonce.KeepBackup,
		Phase: PhasePrepared, StartedAt: s.now().UTC(), DirDev: dev, DirIno: ino,
		NetworksCreated: []StackJournalNetwork{}, VolumesCreated: []string{},
		Profiles: slices.Clone(fresh.Profiles), InactiveServices: slices.Clone(fresh.InactiveServices),
		ProjectDirectory: fresh.ProjectDirectory,
	}
	if rec.ProjectDirectory != "" {
		rec.Version = journalVersionStackDir
	}
	if slices.ContainsFunc(fresh.Networks, func(n stackNetworkPlan) bool { return n.external() }) {
		rec.Version = journalVersionStackExternal
	}
	for _, f := range fresh.Folders {
		rec.Folders = append(rec.Folders, f.StackFolderEntry)
		ev.Folders = append(ev.Folders, f.Path)
	}
	if len(rec.Folders) != 0 {
		rec.Version, rec.FolderUID = journalVersionStackFolders, fresh.FolderUID
	}
	for _, sp := range fresh.Services {
		sv := StackJournalService{
			Service: sp.Service, Action: sp.Action, Phase: PhasePrepared, ContainerName: sp.ContainerName,
			ConfigHash: sp.ConfigHash, ImageID: sp.ImageID, Image: sp.Image, OldRestartPolicy: DockerRestartPolicy{Name: "no"},
		}
		if sp.Action != StackActionCreate {
			row := checked.inv.containers[sp.Service]
			sv.OldID, sv.OldName = sp.OldID, stackContainerName(row)
			sv.OldWasRunning, sv.StopTimeout = sp.old.running, sp.old.stopTimeout
			if sv.OldName == "" || ReservedName(sv.OldName) || row.ID != sp.OldID {
				return nil, editErr(ErrCodeConflict, errors.New("stack container without a usable name"))
			}
		}
		if sp.Action == StackActionReplace {
			sv.BackupName = backupName(sv.OldName)
		}
		if sp.Action == StackActionUnchanged {
			sv.Phase = PhaseVerified
		}
		rec.Services = append(rec.Services, sv)
	}
	message := msgStackRunning
	if p.kind == KindStackUpdate {
		rec.Version, message = journalVersionStackUpdate, msgUpdateRunning
		if rec.ProjectDirectory != "" {
			rec.Version = journalVersionStackUpdateDir
		}
		for _, t := range fresh.Tags {
			rec.Tags = append(rec.Tags, StackJournalTag{Ref: t.Ref, OldID: t.OldID, NewID: t.NewID})
		}
	}
	if err := rec.validate(); err != nil {
		return nil, editErr(ErrCodeConflict, fmt.Errorf("stack journal: %w", err))
	}
	// 5: applying.yaml from the buffer, journal, audit.
	if draft != nil {
		if err := (&stateStore{root: root}).writeAtomic(".", stackApplyingFile, draft); err != nil {
			return nil, editErr(ErrCodeStackStorage, err)
		}
	}
	s.lockIDs(ids...)
	s.lockJob(jobID)
	if err := s.store().putStackJournal(rec); err != nil {
		s.unlockIDs(ids...)
		s.unlockJob(jobID)
		if rmErr := root.Remove(stackApplyingFile); draft != nil && rmErr != nil {
			s.log().Error("stack apply: applying.yaml not removed", "stack", name, "error", rmErr)
		}
		return nil, editErr(ErrCodeStackUnavailable, fmt.Errorf("write stack journal: %w", err))
	}
	s.stackList.invalidate()
	auditStackApply(ev, rec, fresh, nonce.KeepBackup)
	j := &stackJob{
		rec: rec, plan: fresh, deps: map[string]map[string]string{}, wait: time.Duration(nonce.WaitSeconds) * time.Second,
		dockerRoot: info.DockerRootDir, started: time.Now(), requestID: ev.RequestID, netIDs: map[string]string{}, assigned: map[string][]string{},
	}
	for svc, sd := range def.Services {
		j.deps[svc] = maps.Clone(sd.DependsOn)
	}
	s.jobs.mu.Lock()
	s.jobs.open++
	if s.jobs.stackStatus == nil {
		s.jobs.stackStatus = map[string]*StackJobStatus{}
	}
	s.pruneStackJobs(s.now())
	s.jobs.stackStatus[jobID] = &StackJobStatus{
		JobID: jobID, Kind: p.kind, Stack: name, Phase: PhasePrepared, Services: stackStatusServices(rec),
		Message: message, Notes: []string{}, user: user,
	}
	s.jobs.mu.Unlock()
	return j, nil
}

func hasErrCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// stackDirIdentity returns device and inode of an opened stack directory
// (ST-39, SA-19).
func stackDirIdentity(root *os.Root) (dev, ino uint64, err error) {
	fi, err := root.Stat(".")
	if err != nil {
		return 0, 0, fmt.Errorf("stat stack directory: %w", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Ino == 0 {
		return 0, 0, errors.New("stack directory without identity")
	}
	return uint64(st.Dev), uint64(st.Ino), nil //nolint:unconvert // Dev is uint32 on some platforms
}

// stackDataCompat reports whether replacing the service keeps data in
// volumes or binds the new version may migrate (E8).
func stackDataCompat(sp *stackServicePlan) bool {
	return sp.Action == StackActionReplace && slices.ContainsFunc(sp.Spec.Mounts, func(m Mount) bool { return m.Type == "volume" || m.Type == "bind" })
}

// auditStackApply fills apply_start like the preview audit (stack spec
// §16): action, container and image per service, privilege-relevant
// changes, created networks and volumes, rollback_data_compat services and
// keepBackup. Never env or label values, command or YAML.
func auditStackApply(ev *AuditEvent, r *StackJournal, p *stackPlan, keep bool) {
	ev.JobID, ev.Name = r.JobID, r.Stack
	ev.Values = map[string][2]string{}
	var compat, changed []string
	for i := range p.Services {
		sp := &p.Services[i]
		prefix := "services." + sp.Service
		ev.Codes = append(ev.Codes, sp.Service+":"+sp.Action)
		ev.Values[prefix+".container"] = [2]string{sp.OldID, sp.ContainerName}
		ev.Values[prefix+".image"] = [2]string{"", sp.Image + "@" + sp.ImageID}
		if sp.chk != nil && sp.Action != StackActionUnchanged {
			for _, c := range sp.chk.changes {
				// Every changed path is audited like edit (chk.paths()),
				// sensitive ones too; values only where AuditValue allows.
				changed = append(changed, prefix+"."+c.Path)
				if AuditValue(c) {
					ev.Values[prefix+"."+c.Path] = [2]string{c.Old, c.New}
				}
			}
		}
		if stackDataCompat(sp) {
			compat = append(compat, sp.Service)
		}
	}
	for _, n := range p.Networks {
		if n.Create {
			var subnets []string
			for _, pfx := range n.subnets() {
				subnets = append(subnets, pfx.String())
			}
			ev.Values["networks."+n.Name] = [2]string{"", strings.Join(subnets, ",")}
		}
	}
	for _, v := range p.Volumes {
		if !v.Exists {
			ev.Paths = append(ev.Paths, "volumes."+v.Name)
		}
	}
	for _, t := range p.Tags {
		ev.Values["tags."+t.Ref] = [2]string{t.OldID, t.NewID}
		ev.Values["tags."+t.Ref+".digest"] = [2]string{"", t.RemoteDigest}
	}
	for _, service := range slices.Sorted(maps.Keys(p.images)) {
		AuditImageChanges(ev, service, p.images[service].changes)
		if w := p.images[service].warnings; len(w) > 0 {
			ev.Values["services."+service+".warnings"] = [2]string{"", strings.Join(w, ",")}
		}
	}
	ev.Values[WarnRollbackDataCompat] = [2]string{"", strings.Join(compat, ",")}
	ev.Values["keepBackup"] = [2]string{"", fmt.Sprint(keep)}
	StackAuditValuePaths(ev, changed...)
}

// AuditImageChanges records what the new image of a service changes: field
// names, label keys and env names, never a value (container-update §7.4).
func AuditImageChanges(ev *AuditEvent, service string, c ImageChanges) {
	for what, names := range map[string][]string{"imageFields": c.Fields(), "labelKeys": c.LabelKeys.all(), "envNames": c.EnvNames.all()} {
		if len(names) > 0 {
			ev.Values["services."+service+"."+what] = [2]string{"", strings.Join(names, ",")}
		}
	}
}

// StackAuditValuePaths orders ev.Paths for [AuditEvent.Bound], which keeps
// only the first MaxAuditPaths paths and only values whose path it kept
// (D4-8): first the summary values (container and image per service,
// networks, keepBackup, rollback_data_compat), then the other value paths,
// then the paths already in ev.Paths and last the changed paths.
func StackAuditValuePaths(ev *AuditEvent, changed ...string) {
	keys := slices.Sorted(maps.Keys(ev.Values))
	summary := func(k string) bool {
		return k == "keepBackup" || k == WarnRollbackDataCompat || strings.HasPrefix(k, "networks.") || strings.HasPrefix(k, "tags.") ||
			strings.HasPrefix(k, "services.") && (strings.HasSuffix(k, ".container") || strings.HasSuffix(k, ".image"))
	}
	out := make([]string, 0, len(keys)+len(ev.Paths)+len(changed))
	for _, k := range keys {
		if summary(k) {
			out = append(out, k)
		}
	}
	for _, k := range keys {
		if !summary(k) {
			out = append(out, k)
		}
	}
	out = append(append(out, ev.Paths...), changed...)
	seen := make(map[string]bool, len(out))
	ev.Paths = slices.DeleteFunc(out, func(p string) bool {
		dup := seen[p]
		seen[p] = true
		return dup
	})
}

// auditStackEnd adds to apply_end the old and new container ID per
// service and the subnets Docker assigned to created networks (§16).
func auditStackEnd(ev *AuditEvent, j *stackJob) {
	ev.Values = map[string][2]string{}
	for _, sv := range j.rec.Services {
		if sv.OldID != "" || sv.NewID != "" {
			ev.Values["services."+sv.Service+".container"] = [2]string{sv.OldID, sv.NewID}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(j.assigned)) {
		ev.Values["networks."+name] = [2]string{"", strings.Join(j.assigned[name], ",")}
	}
	for _, n := range j.rec.NetworksCreated {
		if n.External && n.ID != "" {
			ev.Values["networks."+n.Name+".id"] = [2]string{"", n.ID}
		}
	}
	StackAuditValuePaths(ev)
}

func stackStatusServices(r *StackJournal) []StackJobService {
	out := make([]StackJobService, 0, len(r.Services))
	for _, sv := range r.Services {
		out = append(out, StackJobService{Service: sv.Service, Action: sv.Action, Phase: sv.Phase})
	}
	return out
}

// syncStackStatus copies the journal state into the job status.
func (s *Service) syncStackStatus(r *StackJournal, current string) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if st, ok := s.jobs.stackStatus[r.JobID]; ok {
		st.Phase, st.CurrentService, st.Services = r.Phase, current, stackStatusServices(r)
	}
}

// StackJobStatus returns the status of a stack job for the user who
// started it; unknown jobs and jobs of other users are not_found alike.
func (s *Service) StackJobStatus(user, jobID string) (*StackJobStatus, error) {
	if !reJobID.MatchString(jobID) {
		return nil, editErr(ErrCodeNotFound, nil)
	}
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	s.pruneStackJobs(s.now())
	st, ok := s.jobs.stackStatus[jobID]
	if !ok || st.user != user {
		return nil, editErr(ErrCodeNotFound, nil)
	}
	out := *st
	out.Services, out.Notes, out.Hints = slices.Clone(st.Services), slices.Clone(st.Notes), slices.Clone(st.Hints)
	out.Objects = slices.Clone(st.Objects)
	if st.ExitCode != nil {
		c := *st.ExitCode
		out.ExitCode = &c
	}
	return &out, nil
}

// pruneStackJobs keeps at most 16 finished stack jobs for one hour.
// s.jobs.mu is held.
func (s *Service) pruneStackJobs(now time.Time) {
	var done []*StackJobStatus
	for id, st := range s.jobs.stackStatus {
		if st.done.IsZero() {
			continue
		}
		if now.Sub(st.done) > jobsKeptFor {
			delete(s.jobs.stackStatus, id)
			continue
		}
		done = append(done, st)
	}
	if len(done) <= maxJobsKept {
		return
	}
	slices.SortFunc(done, func(a, b *StackJobStatus) int { return a.done.Compare(b.done) })
	for _, st := range done[:len(done)-maxJobsKept] {
		delete(s.jobs.stackStatus, st.JobID)
	}
}

// stackJournal writes r; a failure is logged and returned.
func (s *Service) stackJournal(r *StackJournal) error {
	if err := s.store().putStackJournal(r); err != nil {
		s.log().Error("stack journal write failed", "job", r.JobID, "error", err)
		return err
	}
	return nil
}

// stackFailure describes the failed forward step of a job for status and
// audit: service ("" for networks and volumes), step and a fixed code.
type stackFailure struct {
	service, step, code, note string
}

// runStackJob drives a stack job to its end state and releases the job
// lock there; an interrupted job keeps lock and journal (§11.8).
func (s *Service) runStackJob(j *stackJob) {
	ctx := s.jobs.ctx
	fctx, cancel := context.WithTimeout(ctx, s.stackJobBudget())
	err := s.stackForward(fctx, j)
	timedOut := err != nil && fctx.Err() != nil && ctx.Err() == nil
	cancel()
	if errors.Is(err, errCrash) {
		return // simulated process death
	}
	msgs := stackMessages(j.rec.Kind)
	if errors.Is(err, errInterrupted) {
		s.endStack(j, OutcomeInterrupted, msgs.interrupted, stackFailure{service: j.current}, nil)
		return
	}
	var notes []string
	var fail stackFailure
	if err == nil {
		var commitErr error
		notes, commitErr = s.stackCommit(ctx, j.rec)
		switch {
		case errors.Is(commitErr, errCrash):
			return
		case errors.Is(commitErr, errInterrupted):
			s.endStack(j, OutcomeInterrupted, msgs.interrupted, stackFailure{}, notes)
			return
		case commitErr == nil:
			msg := msgs.applied
			if slices.Contains(notes, noteNotRemoved) || slices.Contains(notes, noteNotListed) {
				msg = msgs.appliedLeftover
			}
			s.endStack(j, OutcomeApplied, msg, stackFailure{}, notes)
			return
		}
		var se *stackStorageError
		if !errors.As(commitErr, &se) || !se.early {
			// After the first commit write nothing is undone (ST-39).
			s.log().Error("stack commit failed", "job", j.rec.JobID, "error", commitErr)
			j.rec.Code = ErrCodeStackStorage
			s.endStack(j, OutcomeRollbackFailed, msgStackRollbackFailed, stackFailure{step: intentCommit, code: ErrCodeStackStorage}, notes)
			return
		}
		err, fail = commitErr, stackFailure{step: intentCommit, code: ErrCodeStackStorage}
	} else {
		fail = stackFailureOf(err, j.current)
		if timedOut {
			fail.code = "timeout"
		}
	}
	s.log().Warn("stack job failed; rolling back", "job", j.rec.JobID, "service", fail.service, "step", fail.step, "error", err)
	j.rec.Code = fail.code
	msg := msgs.rolledBack
	if s.stackStartedCompat(j) {
		msg = msgs.rolledBackData
	}
	var exitCode *int
	var lastState string
	if sv := j.service(fail.service); sv != nil && (fail.step == intentStart || fail.step == intentStartExisting || fail.step == intentVerify) {
		id := sv.NewID
		if sv.Action == StackActionStart {
			id = sv.OldID
		}
		exitCode, lastState = s.runtimeState(ctx, id)
	}
	rbNotes, rbErr := s.stackRollback(ctx, j.rec)
	notes = append(notes, rbNotes...)
	if fail.note != "" {
		notes = append(notes, fail.note)
	}
	switch {
	case errors.Is(rbErr, errCrash):
		return
	case errors.Is(rbErr, errInterrupted):
		s.endStack(j, OutcomeInterrupted, msgs.interrupted, fail, notes)
		return
	case rbErr != nil:
		s.log().Error("stack rollback failed", "job", j.rec.JobID, "error", rbErr)
		if isStackStorage(rbErr) || fail.code == ErrCodeStackStorage {
			j.rec.Code = ErrCodeStackStorage
		}
		s.endStack(j, OutcomeRollbackFailed, msgStackRollbackFailed, fail, notes)
		return
	}
	if fail.code == ErrCodeStackStorage {
		// The Docker changes are undone, but the directory was replaced:
		// no further commit step, the journal stays (ST-39).
		s.endStack(j, OutcomeRollbackFailed, msgStackRollbackFailed, fail, notes)
		return
	}
	if slices.ContainsFunc(j.rec.tagResults, func(t stackTagResult) bool { return t.hint == hintTagRestoreFailed }) {
		msg = msgUpdateTagNotRestored
	}
	s.updateStackExit(j.rec.JobID, exitCode, lastState)
	s.endStack(j, OutcomeRolledBack, msg, fail, notes)
}

// stackMessageSet are the status messages of one job kind.
type stackMessageSet struct {
	applied, appliedLeftover, rolledBack, rolledBackData, interrupted string
}

func stackMessages(kind string) stackMessageSet {
	if kind == KindStackUpdate {
		return stackMessageSet{msgUpdateApplied, msgUpdateAppliedLeftover, msgUpdateRolledBack, msgUpdateRolledBackData, msgUpdateInterrupted}
	}
	return stackMessageSet{msgStackApplied, msgStackAppliedLeftover, msgStackRolledBack, msgStackRolledBackData, msgStackInterrupted}
}

func (j *stackJob) service(name string) *StackJournalService {
	for i := range j.rec.Services {
		if j.rec.Services[i].Service == name {
			return &j.rec.Services[i]
		}
	}
	return nil
}

// stackStartedCompat reports whether a replaced service with data mounts
// was already started (E8: the rolled_back message names a possible
// migration only then).
func (s *Service) stackStartedCompat(j *stackJob) bool {
	for i := range j.plan.Services {
		sp := &j.plan.Services[i]
		sv := j.service(sp.Service)
		if sv != nil && stackDataCompat(sp) && (sv.Phase == PhaseNewStarted || sv.Phase == PhaseVerified || sv.Intent == intentVerify) {
			return true
		}
	}
	return false
}

func stackFailureOf(err error, service string) stackFailure {
	f := stackFailure{service: service, step: "unknown"}
	var se *stepError
	if errors.As(err, &se) {
		f.step, f.code, f.note = se.step, se.code, se.note
	}
	return f
}

func (s *Service) updateStackExit(jobID string, code *int, last string) {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if st, ok := s.jobs.stackStatus[jobID]; ok {
		st.ExitCode, st.LastState = code, last
	}
}

// endStack settles the journal, writes apply_end and the final status. The
// job lock is released except after an interruption.
func (s *Service) endStack(j *stackJob, outcome, msg string, fail stackFailure, notes []string) {
	r := j.rec
	s.settleStack(r, outcome)
	slices.Sort(notes)
	notes = slices.Compact(notes)
	step := fail.step
	if fail.service != "" && step != "" {
		step = fail.service + ":" + step
	}
	operation := "stack_apply_end"
	if r.Kind == KindStackUpdate {
		operation = "stack_update_apply_end"
	}
	end := AuditEvent{
		Operation: operation, Kind: r.Kind, Outcome: outcome, User: r.User, JobID: r.JobID, Name: r.Stack,
		RequestID: j.requestID, Revision: r.Revision, Step: step, Note: joinNotes(append([]string{r.Code}, notes...)...),
		DurationMS: time.Since(j.started).Milliseconds(),
	}
	auditStackEnd(&end, j)
	hints := auditStackTags(&end, r)
	// Only the plan knows the checked digest; the journal does not, so a
	// recovery reports the tags without it (container-update spec §11).
	if r.Kind == KindStackUpdate && j.plan != nil {
		for _, t := range j.plan.Tags {
			end.Values["tags."+t.Ref+".digest"] = [2]string{"", t.RemoteDigest}
		}
		StackAuditValuePaths(&end)
	}
	s.audit(end)
	now := s.now()
	s.jobs.mu.Lock()
	if st, ok := s.jobs.stackStatus[r.JobID]; ok {
		o := outcome
		st.Outcome, st.Message, st.Phase, st.done = &o, msg, r.Phase, now
		st.Services, st.Code, st.Notes = stackStatusServices(r), r.Code, notes
		if st.Notes == nil {
			st.Notes = []string{}
		}
		st.CurrentService, st.Step, st.Hints = fail.service, fail.step, hints
	}
	s.jobs.mu.Unlock()
	s.stackList.invalidate()
	if outcome == OutcomeInterrupted {
		return // SA-10: the process ends; lock and journal stay for recovery
	}
	if outcome == OutcomeApplied {
		s.cleanup(s.jobs.ctx)
	}
	s.jobs.run.Unlock()
}

// settleStack removes the journal on applied and rolled_back and keeps it
// with its outcome otherwise; the IDs stay locked while it exists.
func (s *Service) settleStack(r *StackJournal, outcome string) {
	if outcome == OutcomeRollbackFailed || outcome == OutcomeInterrupted {
		r.Outcome = outcome
		_ = s.stackJournal(r) // logged; the old record still blocks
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

// stackForward runs phases networks, volumes and services (§11.3 1-3).
func (s *Service) stackForward(ctx context.Context, j *stackJob) error {
	r := j.rec
	if r.Kind == KindStackUpdate {
		// An update creates neither networks nor volumes.
		for _, n := range j.plan.Networks {
			j.netIDs[n.Name] = n.ID
		}
		if err := s.stackRetag(ctx, j); err != nil {
			return err
		}
		return s.stackServices(ctx, j)
	}
	if err := s.stackMakeFolders(ctx, j); err != nil {
		return err
	}
	r.Phase = StackPhaseNetworks
	if err := s.stackJournal(r); err != nil {
		return &stepError{step: StackPhaseNetworks, msg: msgDocker, err: err}
	}
	s.syncStackStatus(r, "")
	if s.crashAt("phase:" + StackPhaseNetworks) {
		return errCrash
	}
	for i := range j.plan.Networks {
		n := &j.plan.Networks[i]
		if !n.Create {
			j.netIDs[n.Name] = n.ID
			continue
		}
		if s.interrupted() {
			return errInterrupted
		}
		id, err := s.createStackNetwork(ctx, j, n)
		if err != nil {
			return err
		}
		j.netIDs[n.Name] = id
	}
	r.Phase = StackPhaseVolumes
	if err := s.stackJournal(r); err != nil {
		return &stepError{step: StackPhaseVolumes, msg: msgDocker, err: err}
	}
	s.syncStackStatus(r, "")
	for i := range j.plan.Volumes {
		v := &j.plan.Volumes[i]
		if v.Exists {
			continue
		}
		if s.interrupted() {
			return errInterrupted
		}
		if err := s.createStackVolume(ctx, j, v); err != nil {
			return err
		}
	}
	return s.stackServices(ctx, j)
}

// stackMakeFolders creates the bind folders of the plan before anything else
// changes, writes their identities into the journal and repeats the full
// bind check of every service that gets a new container (spec §5.2).
func (s *Service) stackMakeFolders(ctx context.Context, j *stackJob) error {
	r := j.rec
	if len(r.Folders) == 0 {
		return nil
	}
	fail := func(err error) error { return &stepError{step: StackStepCreateFolders, msg: msgBinds, err: err} }
	if s.StackFolders == nil {
		return fail(errors.New("folder maker missing"))
	}
	if s.interrupted() {
		return errInterrupted
	}
	ids, err := s.StackFolders.Make(ctx, r.User, r.FolderUID, r.Folders)
	if err != nil {
		return fail(err)
	}
	if len(ids) != len(r.Folders) {
		return fail(errors.New("folder identities incomplete"))
	}
	for i := range r.Folders {
		r.Folders[i].Dev, r.Folders[i].Ino = ids[i].Dev, ids[i].Ino
	}
	if s.crashAt("folders") {
		return errCrash
	}
	if err := s.stackJournal(r); err != nil {
		return fail(err)
	}
	for i := range j.plan.Services {
		if sp := &j.plan.Services[i]; sp.Action == StackActionCreate || sp.Action == StackActionReplace {
			if err := s.stackRecheckBinds(ctx, j, sp); err != nil {
				return err
			}
		}
	}
	return nil
}

// stackServices is phase services (§11.3 3).
func (s *Service) stackServices(ctx context.Context, j *stackJob) error {
	r := j.rec
	r.Phase, r.Intent = StackPhaseServices, stackIntentService
	if err := s.stackJournal(r); err != nil {
		return &stepError{step: StackPhaseServices, msg: msgDocker, err: err}
	}
	for i := range j.plan.Services {
		sp := &j.plan.Services[i]
		if sp.Action == StackActionUnchanged {
			continue
		}
		j.current = sp.Service
		s.syncStackStatus(r, sp.Service)
		if err := s.stackWaitDeps(ctx, j, sp.Service); err != nil {
			return err
		}
		if err := s.stackService(ctx, j, sp); err != nil {
			return err
		}
	}
	j.current = ""
	return nil
}

// createStackNetwork is §11.3 step 1 for one network: ST-20 rules 5-7
// again right before the create, intent with the name, create, ID into the
// journal, then rule 8 and SA-1.2 on the subnet Docker really assigned. A
// violating network is removed again at once.
func (s *Service) createStackNetwork(ctx context.Context, j *stackJob, n *stackNetworkPlan) (string, error) {
	r := j.rec
	engine, ok := s.Engine.(StackWriteEngine)
	if !ok {
		return "", &stepError{step: stackIntentNetwork, msg: msgDocker, err: errors.New("engine cannot create networks")}
	}
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	code, err := s.stackNetworkPrecheck(c, j, n)
	cancel()
	if err != nil {
		return "", &stepError{step: "network_check", msg: msgDocker, err: err}
	}
	if code != "" {
		return "", &stepError{step: "network_check", msg: msgDocker, code: code, err: fmt.Errorf("network %s: %s", n.Name, code)}
	}
	body, err := stackNetworkBody(n, r.JobID)
	if err != nil {
		return "", &stepError{step: stackIntentNetwork, msg: msgDocker, err: err}
	}
	r.Intent = stackIntentNetwork
	r.NetworksCreated = append(r.NetworksCreated, StackJournalNetwork{Name: n.Name, External: n.external()})
	if err := s.stackJournal(r); err != nil {
		return "", &stepError{step: stackIntentNetwork, msg: msgDocker, err: err}
	}
	if s.crashAt("intent:" + stackIntentNetwork) {
		return "", errCrash
	}
	c, cancel = context.WithTimeout(ctx, 30*time.Second)
	id, err := engine.NetworkCreate(c, body)
	cancel()
	if s.crashAt("call:" + stackIntentNetwork) {
		return "", errCrash
	}
	if err != nil {
		return "", &stepError{step: stackIntentNetwork, msg: msgDocker, err: err}
	}
	if !reHex64.MatchString(id) {
		return "", &stepError{step: stackIntentNetwork, msg: msgDocker, err: errors.New("network create returned an unusable id")}
	}
	r.NetworksCreated[len(r.NetworksCreated)-1].ID = id
	if err := s.stackJournal(r); err != nil {
		return "", &stepError{step: stackIntentNetwork, msg: msgDocker, err: err}
	}
	c, cancel = context.WithTimeout(ctx, 15*time.Second)
	code, err = s.stackNetworkPostcheck(c, j, n, id)
	cancel()
	if err == nil && code == "" {
		return id, nil
	}
	if err == nil {
		err = fmt.Errorf("network %s: %s after create", n.Name, code)
	}
	// SA-1.2: remove the violating network at once; the rollback then
	// finds it gone.
	rc, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	if _, rmErr := s.removeJobNetwork(rc, r.JobID, r.Stack, id, n.external()); rmErr != nil {
		s.log().Warn("stack network not removed after failed check", "job", r.JobID, "error", rmErr)
	}
	rcancel()
	return "", &stepError{step: "network_verify", msg: msgDocker, code: code, err: err}
}

// stackNetworkPrecheck re-checks ST-20 rules 5-7 for the declared subnets
// of n against fresh host, Docker and plan state. Without declared subnets
// Docker assigns one; rule 8 checks it after the create.
func (s *Service) stackNetworkPrecheck(ctx context.Context, j *stackJob, n *stackNetworkPlan) (string, error) {
	state, err := s.readStackSubnets(ctx)
	if err != nil {
		return "", err
	}
	docker := state.all("")
	for _, subnet := range n.subnets() {
		if code := stackSubnetCode(subnet); code != "" {
			return code, nil
		}
		if state.host.overlaps(subnet) {
			return CodeNetworkHostOverlap, nil
		}
		if slices.ContainsFunc(docker, subnet.Overlaps) {
			return CodeNetworkSubnetOverlap, nil
		}
		for k := range j.plan.Networks {
			other := &j.plan.Networks[k]
			if other.Name != n.Name && other.Project && slices.ContainsFunc(other.subnets(), subnet.Overlaps) {
				return CodeNetworkSubnetOverlap, nil
			}
		}
	}
	return "", nil
}

// stackNetworkPostcheck is ST-20 rule 8 and SA-1.2: the network Docker
// created has the expected identity and labels, and every subnet it got is
// private, outside host prefixes and every other network (rule 7 included:
// the other project networks are Docker networks by now or declared).
func (s *Service) stackNetworkPostcheck(ctx context.Context, j *stackJob, n *stackNetworkPlan, id string) (string, error) {
	raw, err := s.Engine.NetworkInspect(ctx, id)
	if err != nil {
		return "", err
	}
	info, err := parseStackNetwork(raw)
	if err != nil {
		return "", err
	}
	if code := stackCreatedNetworkCode(info, n, j.rec.JobID, id); code != "" {
		return code, nil
	}
	var got []netip.Prefix
	v6 := false
	for _, pool := range info.IPAM.Config {
		p, err := netip.ParsePrefix(pool.Subnet)
		if err != nil {
			return CodeInvalidValue, nil
		}
		got = append(got, p)
		v6 = v6 || p.Addr().Is6()
		j.assigned[n.Name] = append(j.assigned[n.Name], p.String())
	}
	if len(got) == 0 {
		return CodeInvalidValue, nil
	}
	if n.EnableIPv6 && !v6 {
		return CodeNetworkIPv6Subnet, nil
	}
	slices.SortFunc(got, comparePrefix)
	if declared := n.subnets(); len(declared) != 0 && !slices.Equal(declared, got) {
		return CodeInvalidValue, nil
	}
	state, err := s.readStackSubnets(ctx)
	if err != nil {
		return "", err
	}
	others := state.all(id)
	for _, p := range got {
		if code := stackSubnetCode(p); code != "" {
			return code, nil
		}
		if state.host.overlaps(p) {
			return CodeNetworkHostOverlap, nil
		}
		if slices.ContainsFunc(others, p.Overlaps) {
			return CodeNetworkSubnetOverlap, nil
		}
		for k := range j.plan.Networks {
			other := &j.plan.Networks[k]
			if other.Name != n.Name && other.Project && slices.ContainsFunc(other.subnets(), p.Overlaps) {
				return CodeNetworkSubnetOverlap, nil
			}
		}
	}
	return "", nil
}

// stackCreatedNetworkCode compares the created network exactly with the
// create body (D4-4): identity, driver, all labels as sent, Internal,
// EnableIPv6, no options except Docker's own bridge name, and for every
// declared pool the same gateway and IP range. Assigned gateways must lie
// inside their subnet. A difference is network_config_changed.
func stackCreatedNetworkCode(info *StackNetworkInfo, n *stackNetworkPlan, jobID, id string) string {
	want, err := stackNetworkBody(n, jobID)
	if err != nil || info.ID != id || info.Name != n.Name || info.Driver != "bridge" || info.Scope != "local" && info.Scope != "" ||
		!maps.Equal(info.Labels, want.Labels) || info.Internal != n.Internal || info.EnableIPv6 != n.EnableIPv6 ||
		info.IPAM.Driver != "" && info.IPAM.Driver != "default" {
		return CodeNetworkConfigChanged
	}
	for k, v := range info.Options {
		if k != bridgeNameOption || v != "br-"+id[:12] {
			return CodeNetworkConfigChanged
		}
	}
	declared := map[string]NetworkCreatePool{}
	for _, p := range want.IPAM.Config {
		declared[p.Subnet] = p
	}
	for _, pool := range info.IPAM.Config {
		subnet, err := netip.ParsePrefix(pool.Subnet)
		if err != nil {
			return CodeInvalidValue
		}
		if d, ok := declared[subnet.String()]; ok {
			if d.Gateway != "" && pool.Gateway != d.Gateway || d.IPRange != "" && pool.IPRange != d.IPRange {
				return CodeNetworkConfigChanged
			}
		}
		if pool.Gateway != "" {
			gw, err := netip.ParseAddr(pool.Gateway)
			if err != nil || !validStackGateway(subnet, gw) {
				return CodeNetworkConfigChanged
			}
		}
	}
	return ""
}

// removeJobNetwork is the only network removal (ST-29, SA-12 b): a full
// 64-hex ID, a fresh inspect by that ID, byte-equal ID, this job's label,
// the project label (none for an external network) and no attached
// container. Anything else leaves the
// network and returns the note network_kept. An invalid ID is a
// programming error and sends no request.
func (s *Service) removeJobNetwork(ctx context.Context, jobID, stack, id string, external bool) (string, error) {
	if err := checkID(id); err != nil {
		return "", err
	}
	engine, ok := s.Engine.(StackWriteEngine)
	if !ok {
		return "", errors.New("engine cannot remove networks")
	}
	raw, err := s.Engine.NetworkInspect(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	info, err := parseStackNetwork(raw)
	if err != nil {
		return "", err
	}
	project := stack
	if external {
		project = ""
	}
	if info.ID != id || info.Labels[JobLabel] != jobID || info.Labels[composeProjectLabel] != project || len(info.Containers) != 0 {
		return noteNetworkKept, nil
	}
	if err := engine.NetworkRemove(ctx, id); err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	return "", nil
}

// createStackVolume is §11.3 step 2 for one volume. Docker answers an
// existing volume of the same name with that volume; its driver, options
// and labels must then be exactly the planned ones.
func (s *Service) createStackVolume(ctx context.Context, j *stackJob, v *stackVolumeDigest) error {
	r := j.rec
	engine, ok := s.Engine.(StackWriteEngine)
	if !ok {
		return &stepError{step: stackIntentVolume, msg: msgDocker, err: errors.New("engine cannot create volumes")}
	}
	body, err := stackVolumeBody(v)
	if err != nil {
		return &stepError{step: stackIntentVolume, msg: msgDocker, err: err}
	}
	r.Intent = stackIntentVolume
	r.VolumesCreated = append(r.VolumesCreated, v.Name)
	if err := s.stackJournal(r); err != nil {
		return &stepError{step: stackIntentVolume, msg: msgDocker, err: err}
	}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	info, err := engine.VolumeCreate(c, body)
	cancel()
	if s.crashAt("call:" + stackIntentVolume) {
		return errCrash
	}
	if err != nil {
		return &stepError{step: stackIntentVolume, msg: msgDocker, err: err}
	}
	if info.Name != v.Name || info.Driver != "local" || len(info.Options) != 0 || !maps.Equal(info.Labels, body.Labels) {
		return &stepError{step: stackIntentVolume, msg: msgDocker, err: fmt.Errorf("volume %s exists with other labels or options", v.Name)}
	}
	return nil
}

// stackWaitDeps waits for service_healthy targets the job leaves
// unchanged; targets the job created, started or replaced are verified
// (healthy when they have a health check) before their dependents run.
// The wait is at most waitSeconds (SA-10.2).
func (s *Service) stackWaitDeps(ctx context.Context, j *stackJob, service string) error {
	update := j.rec.Kind == KindStackUpdate
	// An update does not start a stopped service, so it waits for nothing.
	if self := j.service(service); update && self != nil && !self.OldWasRunning {
		return nil
	}
	for _, target := range slices.Sorted(maps.Keys(j.deps[service])) {
		if j.deps[service][target] != "service_healthy" {
			continue
		}
		sv := j.service(target)
		// A target the user stopped stays stopped and is not waited for.
		if sv == nil || sv.Action != StackActionUnchanged || update && !sv.OldWasRunning {
			continue
		}
		ictx, cancel := s.interruptible(ctx)
		err := s.waitHealthy(ictx, sv.OldID, j.wait)
		cancel()
		if s.interrupted() {
			return errInterrupted
		}
		if err != nil {
			j.current = target
			return &stepError{step: intentVerify, msg: msgNotReady, err: err}
		}
	}
	return nil
}

// waitHealthy polls a running container until it is healthy (or runs
// without health check) for at most wait.
func (s *Service) waitHealthy(ctx context.Context, id string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		st, err := s.liveState(ctx, id)
		if err == nil && st.State.Running {
			if st.State.Health == nil || st.State.Health.Status == "" || st.State.Health.Status == "none" || st.State.Health.Status == "healthy" {
				return nil
			}
		}
		if !time.Now().Before(deadline) {
			return errors.New("dependency not healthy within waitSeconds")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// stackStep runs one service step with intent first (B4) like [Service.step].
func (s *Service) stackStep(ctx context.Context, j *stackJob, sv *StackJournalService, intent, phase string, timeout time.Duration, msg string, call func(context.Context) error) error {
	if s.interrupted() {
		return errInterrupted
	}
	r := j.rec
	sv.Intent = intent
	if err := s.stackJournal(r); err != nil {
		return &stepError{step: intent, msg: msgDocker, err: err}
	}
	if s.crashAt("intent:" + sv.Service + ":" + intent) {
		return errCrash
	}
	if call != nil {
		c, cancel := context.WithTimeout(ctx, timeout)
		err := call(c)
		cancel()
		if s.crashAt("call:" + sv.Service + ":" + intent) {
			return errCrash
		}
		if errors.Is(err, errInterrupted) {
			return err
		}
		if err != nil {
			var se *stepError
			if errors.As(err, &se) {
				return se
			}
			return &stepError{step: intent, msg: msg, err: err}
		}
	}
	sv.Phase = phase
	if err := s.stackJournal(r); err != nil {
		return &stepError{step: intent, msg: msgDocker, err: err}
	}
	s.syncStackStatus(r, sv.Service)
	if s.crashAt("phase:" + sv.Service + ":" + phase) {
		return errCrash
	}
	return nil
}

// stackRecheckBinds repeats the bind check with fresh mountinfo and
// requires the identities of the fresh plan (§5.2).
func (s *Service) stackRecheckBinds(ctx context.Context, j *stackJob, sp *stackServicePlan) error {
	env, err := s.bindEnv(ctx, j.rec.User, j.dockerRoot)
	if err != nil {
		return &stepError{step: "check_binds", msg: msgBinds, err: err}
	}
	vs, ids := CheckMounts(env, sp.Spec, s.volumeLookup(ctx, nil))
	if len(vs) > 0 {
		return &stepError{step: "check_binds", msg: msgBinds, err: fmt.Errorf("bind check: %v", vs)}
	}
	if !maps.Equal(ids, sp.Binds) && !(len(ids) == 0 && len(sp.Binds) == 0) {
		return &stepError{step: "check_binds", msg: msgBinds, err: errors.New("bind identity changed since apply check")}
	}
	return nil
}

// stackService runs §11.3 step 3 for one service.
func (s *Service) stackService(ctx context.Context, j *stackJob, sp *stackServicePlan) error {
	sv := j.service(sp.Service)
	if sv == nil {
		return &stepError{step: "service", msg: msgDocker, err: errors.New("service missing in journal")}
	}
	e := s.Engine
	switch sp.Action {
	case StackActionStart:
		if err := s.stackRecheckBinds(ctx, j, sp); err != nil {
			return err
		}
		if err := s.stackStep(ctx, j, sv, intentStartExisting, PhaseNewStarted, 30*time.Second, msgDocker, func(c context.Context) error {
			return e.ContainerStart(c, sv.OldID)
		}); err != nil {
			return err
		}
		return s.stackVerify(ctx, j, sv, sv.OldID, sp, -1)
	case StackActionReplace:
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		live, err := s.liveState(c, sv.OldID)
		cancel()
		if err != nil {
			return &stepError{step: intentRestart, msg: msgDocker, err: err}
		}
		if !validRestart(live.HostConfig.RestartPolicy) {
			return &stepError{step: intentRestart, msg: msgDocker, err: errors.New("unsupported restart policy")}
		}
		sv.OldRestartPolicy = restartName(live.HostConfig.RestartPolicy)
		if err := s.stackStep(ctx, j, sv, intentRestart, PhaseRestartDisabled, 10*time.Second, msgDocker, func(c context.Context) error {
			return e.ContainerSetRestart(c, sv.OldID, DockerRestartPolicy{Name: "no"})
		}); err != nil {
			return err
		}
		// S-2: the running state counts as of now.
		c, cancel = context.WithTimeout(ctx, 10*time.Second)
		live, err = s.liveState(c, sv.OldID)
		cancel()
		if err != nil {
			return &stepError{step: intentStop, msg: msgDocker, err: err}
		}
		sv.OldWasRunning = live.State.Running || live.State.Restarting
		var stop func(context.Context) error
		if sv.OldWasRunning {
			stop = func(c context.Context) error { return e.ContainerStop(c, sv.OldID, sv.StopTimeout) }
		}
		if err := s.stackStep(ctx, j, sv, intentStop, PhaseOldStopped, time.Duration(sv.StopTimeout+15)*time.Second, msgDocker, stop); err != nil {
			return err
		}
		if err := s.stackStep(ctx, j, sv, intentRename, PhaseOldRenamed, 10*time.Second, msgDocker, func(c context.Context) error {
			return e.ContainerRename(c, sv.OldID, sv.BackupName)
		}); err != nil {
			return err
		}
	case StackActionCreate:
	default:
		return nil
	}
	if err := s.stackRecheckBinds(ctx, j, sp); err != nil {
		return err
	}
	if err := s.stackStep(ctx, j, sv, intentCreate, PhaseNewCreated, 30*time.Second, msgDocker, func(c context.Context) error {
		return s.stackCreateContainer(c, j, sp, sv)
	}); err != nil {
		return err
	}
	if err := s.stackRecheckBinds(ctx, j, sp); err != nil {
		return err
	}
	// An update leaves a stopped service stopped (container-update §9).
	if j.rec.Kind == KindStackUpdate && !sv.OldWasRunning {
		return nil
	}
	if err := s.stackStep(ctx, j, sv, intentStart, PhaseNewStarted, 30*time.Second, msgDocker, func(c context.Context) error {
		return e.ContainerStart(c, sv.NewID)
	}); err != nil {
		return err
	}
	return s.stackVerify(ctx, j, sv, sv.NewID, sp, 0)
}

// stackCreateContainer creates the service container. Its body comes from
// BuildStack on every create path (A2, SA-6), with the network IDs this job
// verified or created.
func (s *Service) stackCreateContainer(ctx context.Context, j *stackJob, sp *stackServicePlan, sv *StackJournalService) error {
	// Docker attaches named volumes by name at create time. An imported
	// volume must still be the one that was adopted, even during a long job.
	for _, mount := range sp.Spec.Mounts {
		if mount.Type != "volume" {
			continue
		}
		for _, volume := range j.plan.Volumes {
			if volume.Name != mount.Source || volume.AdoptedHash == "" {
				continue
			}
			raw, err := s.Engine.VolumeInspect(ctx, volume.Name)
			if err != nil {
				return err
			}
			var current VolumeInfo
			if json.Unmarshal(raw, &current) != nil || !isStackVolumeFingerprint(&current, volume.AdoptedHash) {
				return errors.New("imported stack volume changed")
			}
		}
	}
	// M-4: the tag must still name the planned image right before create.
	if err := s.checkImageRef(ctx, sp.Image, sp.ImageID, msgDocker); err != nil {
		return err
	}
	body, err := BuildStack(sp.Spec, j.rec.JobID, j.netIDs, StackLabels{Stack: j.rec.Stack, Service: sp.Service, ConfigHash: sp.ConfigHash})
	if err != nil {
		return err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode create body: %w", err)
	}
	id, err := s.Engine.ContainerCreate(ctx, sp.ContainerName, raw)
	if err != nil {
		return err
	}
	if !reHex64.MatchString(id) || id == sv.OldID {
		return fmt.Errorf("%w: create returned an unusable id", ErrEngine)
	}
	s.lockIDs(id) // before the journal knows it: never startable from outside
	sv.NewID = id
	return s.checkCreatedImage(ctx, id, sp.ImageID, msgDocker)
}

// stackVerify is the run check of a started service (Edit-Spec §6.2 step 6)
// within waitSeconds; an interruption ends it without counting as failure.
func (s *Service) stackVerify(ctx context.Context, j *stackJob, sv *StackJournalService, id string, sp *stackServicePlan, restartBase int) error {
	return s.stackStep(ctx, j, sv, intentVerify, PhaseVerified, j.wait+15*time.Second, msgNotReady, func(c context.Context) error {
		ic, cancel := s.interruptible(c)
		defer cancel()
		err := s.verifyRun(ic, j.rec.JobID, id, sp.Binds, j.wait, restartBase)
		if err != nil && s.interrupted() {
			return errInterrupted
		}
		return err
	})
}

// stackStorageError reports a replaced or missing stack directory or an
// unusable stack.json during commit or rollback (ST-39). early marks a
// failure before the first irreversible commit step: the job rolls back.
type stackStorageError struct {
	early bool
	err   error
}

func (e *stackStorageError) Error() string { return "stack storage: " + e.err.Error() }
func (e *stackStorageError) Unwrap() error { return e.err }

func isStackStorage(err error) bool {
	var se *stackStorageError
	return errors.As(err, &se)
}

// stackRootChecked opens the stack directory again and requires the
// identity of the apply check (ST-39). The caller holds stacks.mu.
func (s *Service) stackRootChecked(r *StackJournal) (*os.Root, error) {
	root, err := s.stacks.open(r.Stack)
	if err != nil {
		return nil, err
	}
	dev, ino, err := stackDirIdentity(root)
	if err != nil || dev != r.DirDev || ino != r.DirIno {
		_ = root.Close()
		return nil, errors.Join(errors.New("stack directory replaced during the job"), err)
	}
	return root, nil
}

// stackCommit is §11.3 step 4: directory identity, backups, then under
// stacks.mu applying.yaml -> deployed.yaml and a read-modify-write of
// stack.json from the journal (SA-11, SA-12 c). It is idempotent, so the
// recovery of a committing journal calls it again.
func (s *Service) stackCommit(ctx context.Context, r *StackJournal) ([]string, error) {
	fresh := r.Phase != StackPhaseCommitting
	if s.crashAt("stack:before_commit") {
		return nil, errCrash
	}
	if s.interrupted() {
		return nil, errInterrupted
	}
	s.stacks.mu.Lock()
	root, err := s.stackRootChecked(r)
	s.stacks.mu.Unlock()
	if err != nil {
		return nil, &stackStorageError{early: fresh, err: err}
	}
	_ = root.Close()
	r.Phase, r.Intent = StackPhaseCommitting, stackIntentBackups
	if err := s.stackJournal(r); err != nil && fresh {
		return nil, &stepError{step: intentCommit, msg: msgDocker, err: err}
	}
	s.syncStackStatus(r, "")
	notes := s.stackCommitBackups(ctx, r)
	if s.crashAt("stack:before_deployed") {
		return nil, errCrash
	}
	if s.interrupted() {
		return notes, errInterrupted
	}
	if err := s.stackCommitFiles(r); err != nil {
		return notes, err
	}
	r.Phase, r.Intent = PhaseCommitted, ""
	_ = s.stackJournal(r) // logged; settle removes the file next
	return notes, nil
}

// stackCommitBackups lists every backup and removes it unless kept
// (Edit-Spec §6.4); a failed removal commits with backup_not_removed.
func (s *Service) stackCommitBackups(ctx context.Context, r *StackJournal) []string {
	var notes []string
	now := s.now().UTC()
	keepUntil := now
	if r.KeepBackup {
		keepUntil = now.AddDate(0, 0, s.retentionDays())
	}
	for _, sv := range r.Services {
		if sv.Action != StackActionReplace || sv.NewID == "" {
			continue
		}
		listed := s.addBackup(BackupEntry{
			BackupID: sv.OldID, BackupName: sv.BackupName, OriginalName: sv.OldName, JobID: r.JobID,
			NewID: sv.NewID, CommittedAt: now, KeepUntil: keepUntil, User: r.User,
		}) == nil
		if r.KeepBackup {
			if !listed {
				notes = append(notes, noteNotListed)
			}
			continue
		}
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.removeStackBackup(c, sv)
		cancel()
		switch {
		case err == nil || errors.Is(err, ErrNotFound):
			if listed {
				s.dropBackup(sv.OldID)
			}
		default:
			s.log().Warn("stack commit: backup not removed", "job", r.JobID, "service", sv.Service, "error", err)
			notes = append(notes, noteNotRemoved)
			if !listed {
				notes = append(notes, noteNotListed)
			}
		}
	}
	return notes
}

// removeStackBackup deletes the old container of a replaced service by its
// full ID after an inspect shows the backup name and a stopped container
// (SA-12); v=false, force=false.
func (s *Service) removeStackBackup(ctx context.Context, sv StackJournalService) error {
	st, err := s.liveState(ctx, sv.OldID)
	if err != nil {
		return err
	}
	if st.Name != "/"+sv.BackupName || st.State.Running || st.State.Restarting {
		return errors.New("backup container changed since the job stopped it")
	}
	return s.Engine.ContainerRemove(ctx, sv.OldID, false)
}

// stackCommitFiles renames applying.yaml and rewrites stack.json from the
// journal, each write right after a fresh identity check (ST-39). A
// missing applying.yaml is accepted only when deployed.yaml already has
// the journal's revision (recovery, SA-12 c).
func (s *Service) stackCommitFiles(r *StackJournal) error {
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	defer s.stackList.invalidate()
	fail := func(err error) error {
		st.broken[r.Stack] = true
		return &stackStorageError{err: err}
	}
	root, err := s.stackRootChecked(r)
	if err != nil {
		return fail(err)
	}
	r.Intent = stackIntentDeployed
	_ = s.stackJournal(r) // logged; the phase decides recovery
	update := r.Kind == KindStackUpdate
	// An update has no applying.yaml and renames nothing.
	if _, err := stackFileInfo(root, stackApplyingFile); update {
		// keep
	} else if err == nil {
		err = root.Rename(stackApplyingFile, stackDeployedFile)
		if err == nil {
			err = (&stateStore{root: root}).syncDir(".")
		}
		if err != nil {
			_ = root.Close()
			return fail(fmt.Errorf("rename applying.yaml: %w", err))
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		_ = root.Close()
		return fail(err)
	}
	_ = root.Close()
	if s.crashAt("stack:after_deployed") {
		return errCrash
	}
	root, err = s.stackRootChecked(r)
	if err != nil {
		return fail(err)
	}
	defer root.Close()
	deployed, err := readStackFile(root, stackDeployedFile, maxStackYAML)
	if err != nil || stackRevision(deployed) != r.Revision {
		return fail(errors.Join(errors.New("deployed.yaml does not carry the job's revision"), err))
	}
	r.Intent = stackIntentMetadata
	_ = s.stackJournal(r)
	meta, err := readStackMetadata(root, r.Stack)
	if err != nil {
		return fail(err)
	}
	now := s.now().UTC()
	meta.LastJobID, meta.LastOutcome = r.JobID, OutcomeApplied
	if !update {
		meta.DeployedRevision, meta.DeployedAt, meta.DeployedBy = r.Revision, &now, r.User
		meta.DeployedProfiles = slices.Clone(r.Profiles)
		// From the journal only, never from the current draft field.
		meta.DeployedProjectDirectory = r.ProjectDirectory
	}
	meta.DeployedServices = slices.DeleteFunc(meta.DeployedServices, func(service deployedStackService) bool {
		return !slices.Contains(r.InactiveServices, service.Service)
	})
	for _, sv := range r.Services {
		meta.DeployedServices = append(meta.DeployedServices, deployedStackService{
			Service: sv.Service, ContainerName: sv.ContainerName, ConfigHash: sv.ConfigHash, ImageID: sv.ImageID, Image: sv.Image,
		})
	}
	if err := meta.validate(r.Stack); err != nil {
		return fail(err)
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return fail(fmt.Errorf("encode stack metadata: %w", err))
	}
	if err := (&stateStore{root: root}).writeAtomic(".", stackMetadataFile, data); err != nil {
		return fail(err)
	}
	_, _, err = st.load(root, r.Stack)
	s.observeStack(r.Stack, err)
	return nil
}

// stackRollback undoes a stack job in reverse order by the actual Docker
// state (§11.4, ST-19): services, then networks this job created (ST-29),
// never volumes, then applying.yaml. It runs on WithoutCancel with its own
// budget (ST-34) and starts no new step after an interruption.
func (s *Service) stackRollback(ctx context.Context, r *StackJournal) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.stackRollbackBudget(r))
	defer cancel()
	// Without the proof that the folder worker ended nothing may follow.
	if len(r.Folders) != 0 && (s.StackFolders == nil || !s.StackFolders.Settle()) {
		return nil, ErrFolderRunOpen
	}
	force := r.Outcome != OutcomeRollbackFailed
	r.Phase, r.Intent = PhaseRollingBack, intentRollback
	_ = s.stackJournal(r) // logged; the rollback is idempotent and runs anyway
	s.syncStackStatus(r, "")
	if s.crashAt("phase:" + PhaseRollingBack) {
		return nil, errCrash
	}
	var notes []string
	// The tags are reset after the services, also when their chain broke off.
	var failed error
	keepRef := "" // the tag of a service whose old container is gone
	for i := len(r.Services) - 1; i >= 0; i-- {
		sv := &r.Services[i]
		if sv.Action == StackActionUnchanged || sv.Phase == serviceRolledBack || sv.Phase == PhasePrepared && sv.Intent == "" {
			continue
		}
		if s.interrupted() {
			return notes, errInterrupted
		}
		if err := s.retrySteps(ctx, r.JobID, s.stackServiceRollback(r, sv, force)); err != nil {
			if r.Kind != KindStackUpdate || errors.Is(err, errCrash) || errors.Is(err, errInterrupted) {
				return notes, err
			}
			var se *stepError
			if errors.As(err, &se) && se.step == "check_old" {
				keepRef, _ = taggedCanonical(sv.Image)
			}
			failed = err
			break
		}
		sv.Phase, sv.Intent = serviceRolledBack, ""
		_ = s.stackJournal(r)
		s.syncStackStatus(r, sv.Service)
	}
	for i := len(r.NetworksCreated) - 1; i >= 0; i-- {
		if s.interrupted() {
			return notes, errInterrupted
		}
		n := r.NetworksCreated[i]
		var note string
		err := s.retrySteps(ctx, r.JobID, []rollbackStep{{name: "remove_network", fn: func(c context.Context) error {
			id := n.ID
			if id == "" {
				found, err := s.findJobNetwork(c, r, n)
				if err != nil || found == "" {
					return err
				}
				id = found
			}
			var err error
			note, err = s.removeJobNetwork(c, r.JobID, r.Stack, id, n.External)
			return err
		}}})
		if err != nil {
			return notes, err
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	if len(r.VolumesCreated) > 0 {
		notes = append(notes, noteVolumesKept)
	}
	// Only empty folders with the identity from the journal go, never a tree.
	if len(r.Folders) != 0 {
		kept, err := s.StackFolders.Remove(ctx, r.User, r.FolderUID, r.Folders)
		if errors.Is(err, ErrFolderRunOpen) {
			return notes, err
		}
		if err != nil {
			s.log().Error("stack rollback: folders not removed", "job", r.JobID, "error", err)
		}
		if err != nil || len(kept) != 0 {
			notes = append(notes, noteFolderKept)
		}
	}
	if s.interrupted() {
		return notes, errInterrupted
	}
	if r.Kind == KindStackUpdate {
		if err := s.stackRestoreTags(ctx, r, keepRef); errors.Is(err, errCrash) {
			return notes, err
		} else if failed == nil {
			failed = err
		}
	}
	if failed != nil {
		return notes, failed
	}
	return notes, s.stackDropApplying(r)
}

// findJobNetwork is ST-35 (a): a network created by this job whose ID the
// journal never learned. Only label matches with the intent's name count;
// more than one match removes nothing. An external network carries the job
// label only.
func (s *Service) findJobNetwork(ctx context.Context, r *StackJournal, want StackJournalNetwork) (string, error) {
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return "", errors.New("engine without stack catalogue")
	}
	filters := []string{JobLabel + "=" + r.JobID}
	project := ""
	if !want.External {
		filters, project = append(filters, composeProjectLabel+"="+r.Stack), r.Stack
	}
	list, err := engine.NetworksByLabel(ctx, filters...)
	if err != nil {
		return "", err
	}
	var ids []string
	for _, n := range list {
		if n.Name == want.Name && n.Labels[JobLabel] == r.JobID && n.Labels[composeProjectLabel] == project {
			ids = append(ids, n.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", nil
	case 1:
		return ids[0], nil
	}
	return "", permanentError{errors.New("several networks carry this job's label and name")}
}

// stackServiceRollback returns the idempotent rollback steps of one
// service (§11.4 table).
func (s *Service) stackServiceRollback(r *StackJournal, sv *StackJournalService, force bool) []rollbackStep {
	e := s.Engine
	removeNew := rollbackStep{name: "remove_new", fn: func(c context.Context) error { return s.removeStackNew(c, r, sv, force) }}
	switch sv.Action {
	case StackActionCreate:
		return []rollbackStep{removeNew}
	case StackActionStart:
		return []rollbackStep{{name: "stop_started", timeout: time.Duration(sv.StopTimeout+15) * time.Second, fn: func(c context.Context) error {
			st, err := s.liveState(c, sv.OldID)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			if err != nil || !st.State.Running && !st.State.Restarting {
				return err
			}
			return e.ContainerStop(c, sv.OldID, sv.StopTimeout)
		}}}
	}
	return []rollbackStep{
		{name: "check_old", fn: func(c context.Context) error {
			_, err := s.liveState(c, sv.OldID)
			if errors.Is(err, ErrNotFound) {
				return permanentError{fmt.Errorf("old container gone, keeping the new one: %w", err)}
			}
			return err
		}},
		removeNew,
		{name: "rename_old", fn: func(c context.Context) error {
			st, err := s.liveState(c, sv.OldID)
			if err != nil {
				return err
			}
			switch st.Name {
			case "/" + sv.OldName:
				return nil
			case "/" + sv.BackupName:
				return e.ContainerRename(c, sv.OldID, sv.OldName)
			}
			return errors.New("old container carries an unexpected name")
		}},
		{name: "restore_restart", fn: func(c context.Context) error {
			st, err := s.liveState(c, sv.OldID)
			if err != nil {
				return err
			}
			want := restartName(sv.OldRestartPolicy)
			if restartName(st.HostConfig.RestartPolicy) == want {
				return nil
			}
			return e.ContainerSetRestart(c, sv.OldID, want)
		}},
		{name: "start_old", fn: func(c context.Context) error {
			st, err := s.liveState(c, sv.OldID)
			if err != nil || !sv.OldWasRunning || st.State.Running {
				return err
			}
			return e.ContainerStart(c, sv.OldID)
		}},
	}
}

// removeStackNew removes only the container this job created for the
// service: by the journal's newId plus job and service label, or without
// newId the single container carrying both labels (S-4).
func (s *Service) removeStackNew(ctx context.Context, r *StackJournal, sv *StackJournalService, force bool) error {
	target := sv.NewID
	if target == "" {
		engine, ok := s.Engine.(StackEngine)
		if !ok {
			return errors.New("engine without stack catalogue")
		}
		list, err := engine.ContainersByLabel(ctx, JobLabel+"="+r.JobID, composeServiceLabel+"="+sv.Service)
		if err != nil {
			return err
		}
		list = slices.DeleteFunc(list, func(c StackContainer) bool {
			return c.Labels[JobLabel] != r.JobID || c.Labels[composeServiceLabel] != sv.Service || c.Labels[composeProjectLabel] != r.Stack
		})
		switch len(list) {
		case 0:
			return nil
		case 1:
			target = list[0].ID
		default:
			return permanentError{errors.New("several containers carry this job's labels")}
		}
	}
	if !reHex64.MatchString(target) || target == sv.OldID {
		return permanentError{errors.New("refusing to remove the old container")}
	}
	// SA-12: the DELETE follows an inspect of exactly this full ID.
	st, err := s.liveState(ctx, target)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Config.Labels[JobLabel] != r.JobID || st.Config.Labels[composeServiceLabel] != sv.Service ||
		st.Config.Labels[composeProjectLabel] != r.Stack {
		return permanentError{errors.New("container lacks this job's labels")}
	}
	if err := s.Engine.ContainerRemove(ctx, target, force); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// stackDropApplying removes applying.yaml after the identity check (ST-39);
// deployed.yaml and stack.json stay unchanged (§11.4).
func (s *Service) stackDropApplying(r *StackJournal) error {
	st := s.stacks
	if st == nil {
		return &stackStorageError{err: errors.New("stack storage unavailable")}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	defer s.stackList.invalidate()
	root, err := s.stackRootChecked(r)
	if err != nil {
		st.broken[r.Stack] = true
		return &stackStorageError{err: err}
	}
	defer root.Close()
	if r.Kind == KindStackUpdate {
		return nil // only the identity check: there is no applying.yaml
	}
	if err := root.Remove(stackApplyingFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &stackStorageError{err: fmt.Errorf("remove applying.yaml: %w", err)}
	}
	if err := (&stateStore{root: root}).syncDir("."); err != nil {
		return &stackStorageError{err: err}
	}
	return nil
}

// recoverStack handles one stack journal after a restart (§11.5, §11.8):
// before committing a rollback, in committing the idempotent commit. It
// reports whether Docker could not be asked.
func (s *Service) recoverStack(ctx context.Context, r *StackJournal) bool {
	// The kind decides first: a removal must never run into the rollback of
	// an apply, and an unknown kind changes nothing (stack-remove spec §6).
	switch r.Kind {
	case KindStack, KindStackUpdate:
	case KindStackRemove:
		return s.recoverStackRemove(ctx, r)
	default:
		return false
	}
	start := time.Now()
	wasFailed := r.Outcome == OutcomeRollbackFailed
	var outcome string
	var notes []string
	var err error
	switch r.Phase {
	case PhaseCommitted:
		outcome = OutcomeApplied
	case StackPhaseCommitting:
		notes, err = s.stackCommit(ctx, r)
		outcome = OutcomeApplied
	default:
		notes, err = s.stackRollback(ctx, r)
		outcome = OutcomeRolledBack
	}
	switch {
	case errors.Is(err, errCrash):
		return false
	case errors.Is(err, errInterrupted):
		outcome = OutcomeInterrupted
	case err != nil:
		s.log().Error("stack recovery failed", "job", r.JobID, "error", err)
		outcome = OutcomeRollbackFailed
		if isStackStorage(err) {
			r.Code = ErrCodeStackStorage
		}
	}
	s.settleStack(r, outcome)
	restored := slices.ContainsFunc(r.tagResults, func(t stackTagResult) bool { return t.restored })
	if outcome == OutcomeRollbackFailed && wasFailed && !restored {
		return false // already audited; the entry stays and is retried later
	}
	ev := AuditEvent{
		Operation: "recover", Kind: r.Kind, Outcome: outcome, User: "system", TriggerUser: r.User,
		JobID: r.JobID, Name: r.Stack, Revision: r.Revision, Note: joinNotes(append([]string{r.Code}, notes...)...),
		DurationMS: time.Since(start).Milliseconds(),
	}
	auditStackTags(&ev, r)
	s.audit(ev)
	return false
}
