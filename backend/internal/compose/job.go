package compose

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const (
	// jobKeep is how long a finished job and its output stay in memory.
	jobKeep     = time.Hour
	maxJobsKept = 16
	// snapshotTimeout and rollbackTimeout bound what a job still does after it
	// was cancelled or while the helper is stopping.
	snapshotTimeout = 3 * time.Second
	rollbackTimeout = 20 * time.Second
)

var (
	errCancelled   = errors.New("cancelled by the admin")
	errInterrupted = errors.New("helper is stopping")
)

// job is one deployment in memory.
type job struct {
	id, user, stack string
	// kind is set at the start and never changes.
	kind   string
	cancel context.CancelCauseFunc
	// ended is closed once the job released what it held.
	ended chan struct{}

	// mu guards the fields below.
	mu              sync.Mutex
	phase, outcome  string
	reason          string
	force           bool
	services        []ServiceStatus
	folders         []string
	out             outputRing
	objects         []JobObject
	notes           []string
	started, ending time.Time
}

func (j *job) set(change func()) {
	j.mu.Lock()
	defer j.mu.Unlock()
	change()
}

func (j *job) finished() (time.Time, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.ending, j.outcome != ""
}

func (j *job) status(from int64) JobStatus {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := JobStatus{JobID: j.id, Stack: j.stack, Phase: j.phase, Outcome: j.outcome, Reason: j.reason,
		ForceRecreate: j.force, Services: append([]ServiceStatus{}, j.services...),
		CreatedFolders: append([]string{}, j.folders...), StartedAt: j.started, Kind: j.kind,
		Objects: append([]JobObject{}, j.objects...), Notes: append([]string{}, j.notes...)}
	out.Lines, out.From = j.out.since(from)
	out.Next = out.From + int64(len(out.Lines))
	if !j.ending.IsZero() {
		t := j.ending
		out.FinishedAt = &t
	}
	return out
}

// pruneJobs drops old finished jobs. The caller holds mu.
func (s *Service) pruneJobs() {
	now := s.now()
	type done struct {
		id string
		at time.Time
	}
	var list []done
	for id, j := range s.jobs {
		if at, ok := j.finished(); ok {
			if now.Sub(at) >= jobKeep {
				delete(s.jobs, id)
				continue
			}
			list = append(list, done{id, at})
		}
	}
	slices.SortFunc(list, func(a, b done) int { return a.at.Compare(b.at) })
	for _, d := range list[:max(0, len(list)-maxJobsKept)] {
		delete(s.jobs, d.id)
	}
}

// find returns the job of user; that of someone else does not exist.
func (s *Service) find(user, id string) (*job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneJobs()
	j, ok := s.jobs[id]
	if !ok || j.user != user {
		return nil, fail(CodeJobNotFound, "", nil)
	}
	return j, nil
}

// Job returns the state and the output of a job of user from line from on.
func (s *Service) Job(user, id string, from int64) (JobStatus, error) {
	j, err := s.find(user, id)
	if err != nil {
		return JobStatus{}, err
	}
	return j.status(from), nil
}

// Cancel stops a running job of user. A finished one stays as it is.
func (s *Service) Cancel(user, id string, ev *AuditEvent) (CancelResult, error) {
	ev.JobID = id
	j, err := s.find(user, id)
	if err != nil {
		return CancelResult{}, err
	}
	ev.Stack = j.stack
	// A removal is not cancelled half way (stack-remove spec §6).
	if _, done := j.finished(); j.kind == KindRemove && !done {
		return CancelResult{}, fail(CodeConflict, "", errors.New("a removal cannot be cancelled"))
	}
	j.cancel(errCancelled)
	return CancelResult{JobID: id, Stack: j.stack}, nil
}

// Interrupt ends the running jobs because the helper is stopping; no new one
// starts afterwards. [Service.Wait] waits for their end.
func (s *Service) Interrupt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopping = true
	for _, j := range s.jobs {
		j.cancel(errInterrupted)
	}
}

// deployment is everything a job needs.
type deployment struct {
	actor    account
	job      *job
	as       *assessment
	ev       AuditEvent
	takeover []string
	wait     time.Duration
	gid      uint32
	plan     upPlan

	// confirmed are the containers that count as own: those of earlier
	// takeovers and of this one.
	confirmed []string
	// made are the folders the job created, with their identity.
	made []dockeredit.StackFolderEntry
	// upStarted: from then on containers may use the folders.
	upStarted bool
	images    map[string]string // service → image ID
	// lost is what the last look found, see [assessment.lost].
	lost []string
}

// runJob runs the phases of spec §8 and records how they ended.
func (s *Service) runJob(ctx context.Context, d *deployment) {
	reason := s.phases(ctx, d)
	outcome := JobApplied
	switch cause := context.Cause(ctx); {
	case reason == "":
	case reason == JobReasonUnit:
		// Also after a cancel: the unit may still be running.
		outcome = JobFailed
	case errors.Is(cause, errInterrupted):
		outcome, reason = JobInterrupted, ""
	case errors.Is(cause, errCancelled):
		outcome, reason = JobCancelled, ""
	default:
		outcome = JobFailed
	}
	s.finish(d, outcome, reason)
}

// phases returns why the job did not succeed, or "".
func (s *Service) phases(ctx context.Context, d *deployment) string {
	j := d.job
	if err := s.begin(d); err != nil {
		s.log.Error("compose deploy: state", "stack", j.stack, "error", err)
		return JobReasonState
	}
	if err := s.makeFolders(ctx, d); err != nil {
		s.log.Warn("compose deploy: folders", "stack", j.stack, "error", err)
		return JobReasonFolders
	}

	vars := d.as.vars.asMap()
	mask := d.as.mask
	needed := map[string]string{}
	for _, name := range d.as.envNames {
		if v, ok := vars[name]; ok {
			needed[name] = v
		}
	}
	envFile, remove, err := s.runtimeFile(j.id+".env", encodeEnv(needed))
	if err != nil {
		s.log.Error("compose deploy: env file", "stack", j.stack, "error", err)
		return JobReasonState
	}
	defer remove()
	authFile := ""
	if !d.as.auth.IsZero() {
		file, removeAuth, err := s.runtimeFile(j.id+authSuffix, d.as.auth.Config())
		if err != nil {
			s.log.Error("compose deploy: credential file", "stack", j.stack, "error", err)
			return JobReasonState
		}
		defer removeAuth()
		authFile = file
		mask = maskedWith(mask, d.as.auth)
	}
	if ctx.Err() != nil {
		return JobReasonUp
	}

	// Only now, so a job that fails earlier confirms nothing.
	undo, err := s.confirmTakeover(d)
	if err != nil {
		s.log.Error("compose deploy: state", "stack", j.stack, "error", err)
		return JobReasonState
	}

	j.set(func() { j.phase = PhaseUp })
	d.upStarted = true
	start := s.now()
	logins := !d.as.auth.IsZero()
	run := upRun{plan: d.plan, gid: d.gid, envFile: envFile, authFile: authFile}
	res := s.up.Run(ctx, run, func(line string, cut bool) {
		line = maskLine(line, cut, mask, logins)
		j.set(func() { j.out.add(line) })
	})
	if res.notStarted || res.ended && res.code == upSandbox {
		undo()
	}
	switch {
	case !res.inactive:
		s.log.Error("compose deploy: up unit not proven inactive", "stack", j.stack, "error", res.err)
		return JobReasonUnit
	case res.ended && res.code == upSandbox:
		s.log.Error("compose deploy: up unit not locked down", "stack", j.stack)
		return JobReasonSandbox
	case res.ended && res.code == "" && res.exit == 0:
	case s.now().Sub(start) >= upRuntimeMax:
		return JobReasonTimeout
	case res.ended && res.code == "":
		return JobReasonUp
	default:
		if ctx.Err() != nil {
			return JobReasonUp // stopped by the cancel or the shutdown
		}
		s.log.Warn("compose deploy: up unit", "stack", j.stack, "error", res.err)
		return JobReasonUnit
	}

	j.set(func() { j.phase = PhaseVerify })
	ok, images := s.verify(ctx, d, func(status []ServiceStatus) { j.set(func() { j.services = status }) })
	d.images = images
	if !ok {
		return JobReasonVerify
	}
	s.recordLoaded(d)
	j.set(func() { j.phase = PhaseDone })
	if err := s.saveDeployed(d); err != nil {
		s.log.Error("compose deploy: state", "stack", j.stack, "error", err)
		return JobReasonState
	}
	return ""
}

// update changes project.json of a stack.
func (s *Service) update(name string, change func(p *project)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.store.load(name)
	if err != nil {
		return err
	}
	change(p)
	return s.writeProject(p)
}

// begin records the job.
func (s *Service) begin(d *deployment) error {
	return s.update(d.job.stack, func(p *project) { p.LastJobID = d.job.id })
}

// confirmTakeover records the confirmed containers right before up, which can
// make containers that would otherwise count as foreign. undo restores the
// earlier record; it is for a run that provably did not start Compose.
func (s *Service) confirmTakeover(d *deployment) (undo func(), err error) {
	if len(d.takeover) == 0 {
		return func() {}, nil
	}
	var previous *takeover
	err = s.update(d.job.stack, func(p *project) {
		previous = p.Takeover
		ids := slices.Concat(p.takeoverIDs(), d.takeover)
		slices.Sort(ids)
		p.Takeover = &takeover{ContainerIDs: slices.Compact(ids), By: d.actor.name, At: s.now().UTC()}
	})
	undo = func() {
		if err := s.update(d.job.stack, func(p *project) { p.Takeover = previous }); err != nil {
			s.log.Error("compose deploy: takeover not reverted", "stack", d.job.stack, "error", err)
		}
	}
	return undo, err
}

// makeFolders creates the missing bind folders as the admin (E-5).
func (s *Service) makeFolders(ctx context.Context, d *deployment) error {
	folders := d.as.folders
	if len(folders) == 0 {
		return nil
	}
	if s.folders == nil {
		return errors.New("no folder maker")
	}
	if err := s.folders.Available(ctx, d.actor.name); err != nil {
		return err
	}
	ids, err := s.folders.Make(ctx, d.actor.name, d.actor.uid, folders)
	if err != nil {
		// Some may exist already. All were missing at the check, so what is
		// there now is named; without its identity nothing is removed.
		left := []string{}
		for _, f := range folders {
			if _, serr := os.Lstat(filepath.Join("/", s.fs.base, f.Path)); serr == nil {
				left = append(left, f.Path)
			}
		}
		d.ev.CreatedDirs = left
		d.job.set(func() { d.job.folders = left })
		return err
	}
	for i := range min(len(ids), len(folders)) {
		f := folders[i]
		f.Dev, f.Ino = ids[i].Dev, ids[i].Ino
		d.made = append(d.made, f)
	}
	d.ev.CreatedDirs = paths(d.made)
	d.job.set(func() { d.job.folders = paths(d.made) })
	return nil
}

func paths(folders []dockeredit.StackFolderEntry) []string {
	out := []string{}
	for _, f := range folders {
		out = append(out, f.Path)
	}
	return out
}

// rollback removes the empty folders of a job that never reached up.
func (s *Service) rollback(d *deployment) {
	if d.upStarted || len(d.made) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	kept, err := s.folders.Remove(ctx, d.actor.name, d.actor.uid, d.made)
	if err != nil {
		s.log.Warn("compose deploy: folders not removed", "stack", d.job.stack, "error", err)
		return
	}
	if kept == nil {
		kept = []string{}
	}
	d.ev.CreatedDirs = kept
	d.job.set(func() { d.job.folders = kept })
}

// saveDeployed stores the state a successful deployment left (spec §3.2).
func (s *Service) saveDeployed(d *deployment) error {
	record := d.as.record
	record.At, record.By = s.now().UTC(), d.actor.name
	ctx, cancel := context.WithTimeout(context.Background(), engineTimeout)
	defer cancel()
	for _, svc := range d.as.services {
		entry := deployedService{Name: svc.name, Ref: hashHex([]byte(svc.ref)), ImageID: d.images[svc.name]}
		i := slices.IndexFunc(record.Services, func(s deployedService) bool { return s.Name == svc.name })
		switch {
		case i < 0:
			record.Services = append(record.Services, entry)
		// A service update keeps the rest of the record; one without a
		// container keeps its image.
		case entry.ImageID != "":
			record.Services[i] = entry
		}
	}
	s.auditImages(ctx, d, d.images)
	vars := d.as.vars.asMap()
	env := map[string]string{}
	for _, name := range d.as.envNames {
		if v, ok := vars[name]; ok {
			env[name] = v
		}
	}
	// New files per job; project.json names them, so writing it switches the
	// whole state at once.
	record.State = d.job.id
	defer s.pruneDeployed(d.job.stack)
	modelFile, envFile := deployedFiles(record.State)
	if err := s.store.write(d.job.stack, modelFile, d.as.stored); err != nil {
		return err
	}
	if err := s.store.write(d.job.stack, envFile, encodeEnv(env)); err != nil {
		return err
	}
	return s.update(d.job.stack, func(p *project) {
		p.Deployed = &record
		p.Profiles = append([]string{}, record.Profiles...)
	})
}

// pruneDeployed removes the deployed files project.json does not name.
func (s *Service) pruneDeployed(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.store.load(name)
	if err != nil {
		return
	}
	var keep []string
	if p.Deployed != nil && p.Deployed.State != "" {
		modelFile, envFile := deployedFiles(p.Deployed.State)
		keep = []string{modelFile, envFile}
	}
	files, err := s.store.files(name)
	for _, f := range files {
		if reDeployedFile.MatchString(f) && !slices.Contains(keep, f) {
			err = errors.Join(err, s.store.remove(name, f))
		}
	}
	if err != nil {
		s.log.Warn("compose deploy: old state not removed", "stack", name, "error", err)
	}
}

// auditImages adds the images of the services to the audit event of the job.
func (s *Service) auditImages(ctx context.Context, d *deployment, images map[string]string) {
	if len(d.ev.Images) > 0 {
		return
	}
	for _, svc := range d.as.services {
		id := images[svc.name]
		image := AuditImage{Service: svc.name, Ref: hashHex([]byte(svc.ref)), ImageID: id}
		if id != "" {
			image.RepoTags, image.RepoDigests = s.imageNames(ctx, id)
		}
		if len(d.ev.Images) < maxModelServices {
			d.ev.Images = append(d.ev.Images, image)
		}
	}
}

// finish removes what the job left, records the outcome and publishes it.
func (s *Service) finish(d *deployment, outcome, reason string) {
	j := d.job
	if outcome != JobApplied {
		s.rollback(d)
		// Every end without success names the state of each service.
		ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
		status, images, _, err := s.look(ctx, d, map[string]observation{})
		if err == nil {
			j.set(func() { j.services = status })
		} else {
			images = d.images
		}
		s.auditImages(ctx, d, images)
		cancel()
	}
	if err := s.update(j.stack, func(p *project) { p.LastOutcome, p.LastJobID = outcome, j.id }); err != nil {
		s.log.Error("compose deploy: outcome not stored", "stack", j.stack, "error", err)
	}
	if err := s.store.remove(j.stack, jobFileName); err != nil {
		s.log.Error("compose job file not removed", "stack", j.stack, "error", err)
	}
	ev := d.ev
	if outcome != JobApplied {
		ev.Lost = d.lost
	}
	ev.Operation, ev.Outcome, ev.Reason = OpDeploy, auditOutcome(outcome), reason
	ev.DurationMS = s.now().Sub(j.started).Milliseconds()
	s.audit(ev)
	// The stack can be changed again when the outcome is visible.
	s.setActive("")
	j.set(func() { j.phase, j.outcome, j.reason, j.ending = PhaseDone, outcome, reason, s.now().UTC() })
}

func auditOutcome(outcome string) string {
	if outcome == JobApplied {
		return OutcomeSuccess
	}
	return outcome
}

// imageNames returns the tags and digests of an image, for the audit.
func (s *Service) imageNames(ctx context.Context, id string) (tags, digests []string) {
	raw, err := s.engine.ImageInspect(ctx, id)
	if err != nil {
		return nil, nil
	}
	return parseImageNames(raw)
}

// runtimeFile writes a 0600 file below the run directory and returns its path
// and its removal.
func (s *Service) runtimeFile(name string, data []byte) (string, func(), error) {
	if err := os.Mkdir(s.runDir, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", nil, err
	}
	fi, err := os.Lstat(s.runDir)
	if err != nil {
		return "", nil, err
	}
	uid, _, ok := dockeredit.StatOwner(fi)
	if !fi.IsDir() || !ok || uid != uint32(os.Geteuid()) || fi.Mode().Perm()&0o027 != 0 {
		return "", nil, errors.New("untrusted runtime directory")
	}
	root, err := os.OpenRoot(s.runDir)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", nil, err
	}
	_, werr := f.Write(data)
	remove := func() { s.removeRuntime(name) }
	if err := errors.Join(werr, f.Chmod(0o600), f.Close()); err != nil {
		remove()
		return "", nil, err
	}
	return path.Join(s.runDir, name), remove, nil
}

func (s *Service) removeRuntime(name string) {
	root, err := os.OpenRoot(s.runDir)
	if err == nil {
		defer root.Close()
		err = root.Remove(name)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("compose runtime file not removed", "error", err)
	}
}

// recover ends what an earlier process left. Until that has worked, nothing is
// deployed; it reports whether it has.
func (s *Service) recover() bool {
	if !s.recoverMu.TryLock() {
		return false
	}
	defer s.recoverMu.Unlock()
	if !s.recovering.Load() {
		return true
	}
	if !s.recoverJobs() {
		s.audit(AuditEvent{Operation: OpRecovery, Outcome: OutcomeFailed, Reason: JobReasonUnit})
		return false
	}
	s.recovering.Store(false)
	return true
}

// recoverJobs ends what a killed helper left: the unit is stopped, the job
// counts as interrupted and the runtime files go. Nothing is run again. It
// reports false while the up unit is not proven inactive.
func (s *Service) recoverJobs() bool {
	if !s.up.Settle() {
		s.log.Error("compose recovery: up unit not proven inactive")
		return false
	}
	if s.folders != nil && !s.folders.Settle() {
		s.log.Warn("compose recovery: folder unit not proven inactive")
	}
	names, err := s.store.names()
	if err != nil {
		s.log.Warn("compose recovery", "error", err)
	}
	for _, name := range names {
		s.pruneDeployed(name)
		var m jobFile
		switch err := s.store.read(name, jobFileName, maxJobFile, &m); {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil || !ValidJobID(m.JobID):
			s.log.Warn("compose recovery: job file", "stack", name, "error", err)
			m.JobID = ""
		}
		// A removal may have removed something; stop and start say nothing
		// about the last deployment.
		op, outcome := OpDeploy, JobInterrupted
		switch m.Kind {
		case KindStop:
			op = OpStop
		case KindStart:
			op = OpStart
		case KindRemove:
			op, outcome = OpRemove, JobRemovePartial
		}
		if err := s.update(name, func(p *project) {
			p.LastJobID = m.JobID
			if op != OpStop && op != OpStart {
				p.LastOutcome = outcome
			}
		}); err != nil {
			s.log.Warn("compose recovery", "stack", name, "error", err)
			continue
		}
		if err := s.store.remove(name, jobFileName); err != nil {
			s.log.Warn("compose recovery", "stack", name, "error", err)
		}
		ev := AuditEvent{Operation: op, Outcome: outcome, User: m.User, Stack: name, JobID: m.JobID,
			Services: m.Services}
		if op == OpDeploy {
			ev.Images = s.runningImages(name)
		}
		s.audit(ev)
	}
	entries, err := os.ReadDir(s.runDir)
	if err != nil {
		return true
	}
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".env"); ok && ValidJobID(id) {
			s.removeRuntime(e.Name())
		}
	}
	s.removeAuthFiles()
	return true
}

// removeAuthFiles removes the credential files of jobs that did not. A running
// unit has its own copy.
func (s *Service) removeAuthFiles() {
	entries, err := os.ReadDir(s.runDir)
	if err != nil {
		return // no directory, no file
	}
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), authSuffix); ok && ValidJobID(id) {
			s.removeRuntime(e.Name())
		}
	}
}

// runningImages are the images of the containers of a stack, for a job whose
// model is gone.
func (s *Service) runningImages(name string) []AuditImage {
	if s.engine == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	all, err := s.engine.ContainersByLabel(ctx, labelProject+"="+name)
	if err != nil {
		return nil
	}
	var out []AuditImage
	for _, c := range all[:min(len(all), maxModelServices)] {
		out = append(out, AuditImage{Service: clipText(c.Labels[labelService]), ImageID: clipText(c.ImageID)})
	}
	return out
}
