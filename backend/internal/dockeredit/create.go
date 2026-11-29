package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"time"
)

// Fixed status messages of create jobs (container-create spec §5.4). They
// never contain Docker raw text.
const (
	msgCreating             = "Container wird angelegt."
	msgCreated              = "Container wurde angelegt."
	msgCreatedStopped       = "Container wurde angelegt, aber nicht gestartet."
	msgCreateNameTaken      = "Name ist inzwischen vergeben."
	msgCreateUnstable       = "Neuer Container läuft nicht stabil und wurde entfernt."
	msgCreateRollbackFailed = "Entfernen fehlgeschlagen. Prüfe den Container. Der Vorgang bleibt gesperrt."

	// Failures before Docker created the container: nothing to remove.
	msgCreateImageChanged = "Image hat sich geändert. Der Container wurde nicht angelegt."
	msgCreateBinds        = "Prüfung der Bind-Mounts fehlgeschlagen. Dockpit hat den Container nicht angelegt."
	msgCreateDocker       = "Docker-Aufruf fehlgeschlagen. Dockpit hat den Container nicht angelegt."

	// The same failures after create: the new container was removed again.
	msgCreateImageChangedRemoved = "Image hat sich geändert. Der neue Container wurde entfernt."
	msgCreateBindsRemoved        = "Prüfung der Bind-Mounts fehlgeschlagen. Der neue Container wurde entfernt."
	msgCreateDockerRemoved       = "Docker-Aufruf fehlgeschlagen. Der neue Container wurde entfernt."
)

// Audit notes of create jobs and their recovery (container-create spec §6.2).
const (
	noteNameInUse      = CodeNameInUse
	noteNothingCreated = "nothing_created"
	noteNewGone        = "new_gone"
)

// Warning codes of the create preview (container-create spec §4.1).
const (
	WarnSharedVolume   = "shared_named_volume"
	WarnBindsUnchecked = "binds_unverified_until_start"
)

// Last states of a removed new container in the job status (O2).
const (
	lastStateCreated    = "created"
	lastStateExited     = "exited"
	lastStateRestarting = "restarting"
	lastStateUnhealthy  = "unhealthy"
)

// CreatePreviewRequest is the create.preview body (container-create spec
// §4.1). There is no revision, container ID, keepBackup or duplicateOf.
type CreatePreviewRequest struct {
	Spec *EditSpec `json:"spec"`
	// Start defaults to true when the field is missing.
	Start       *bool `json:"start,omitempty"`
	WaitSeconds int   `json:"waitSeconds"`
}

// StartAfterCreate reports whether the container is started after create.
func (r *CreatePreviewRequest) StartAfterCreate() bool { return r.Start == nil || *r.Start }

// DecodeCreatePreview reads a create.preview body strictly (256 KiB,
// unknown fields, case-folded duplicate keys and invalid UTF-8 rejected).
func DecodeCreatePreview(r io.Reader) (*CreatePreviewRequest, error) {
	var p CreatePreviewRequest
	if err := decodeStrict(r, MaxPreviewBody, &p); err != nil {
		return nil, err
	}
	if p.Spec == nil {
		return nil, fmt.Errorf("%w: spec missing", ErrSpec)
	}
	return &p, nil
}

// CreateApplyRequest is the public create/apply body of dockpitd
// (container-create spec §6.1). DuplicateOf is only audited as a claim; the
// helper request ([ApplyRequest]) has no such field.
type CreateApplyRequest struct {
	ConfirmNonce string `json:"confirmNonce"`
	ConfirmName  string `json:"confirmName"`
	DuplicateOf  string `json:"duplicateOf,omitempty"`
}

// DecodeCreateApply reads the public create/apply body strictly (1 KiB)
// and checks the nonce format, the name length and, if present, that
// duplicateOf is a full container ID (S-1).
func DecodeCreateApply(r io.Reader) (*CreateApplyRequest, error) {
	var a CreateApplyRequest
	if err := decodeStrict(r, MaxApplyBody, &a); err != nil {
		return nil, err
	}
	if !reJobID.MatchString(a.ConfirmNonce) || a.ConfirmName == "" || len(a.ConfirmName) > 128 {
		return nil, fmt.Errorf("%w: apply fields", ErrSpec)
	}
	if a.DuplicateOf != "" && !reHex64.MatchString(a.DuplicateOf) {
		return nil, fmt.Errorf("%w: duplicateOf", ErrSpec)
	}
	return &a, nil
}

// Helper returns the helper request: confirmation only, never duplicateOf.
func (a *CreateApplyRequest) Helper() *ApplyRequest {
	return &ApplyRequest{ConfirmNonce: a.ConfirmNonce, ConfirmName: a.ConfirmName}
}

// CreateImpact is the impact part of the create preview.
type CreateImpact struct {
	WillStart           bool     `json:"willStart"`
	NamedVolumesCreated []string `json:"namedVolumesCreated"`
	// ImageVolumesCreated are the targets of the image's VOLUME entries
	// without a matching mount; Docker creates anonymous volumes for them
	// that stay behind after a rollback (v=false).
	ImageVolumesCreated []string `json:"imageVolumesCreated"`
}

// CreatePreviewResult is the create.preview response. It has the form of
// [PreviewResult] except for the impact.
type CreatePreviewResult struct {
	ConfirmNonce string          `json:"confirmNonce"`
	ExpiresAt    time.Time       `json:"expiresAt"`
	ConfirmName  string          `json:"confirmName"`
	Changes      []Change        `json:"changes"`
	Adjustments  []Adjustment    `json:"adjustments"`
	Impact       CreateImpact    `json:"impact"`
	Warnings     []string        `json:"warnings"`
	Calls        []string        `json:"calls"`
	CreateBody   json.RawMessage `json:"createBody"`
}

// createBaseline checks that creating is possible at all (API version,
// rootless, DockerRootDir, state directory) and returns the empty create
// baseline. Nothing of a request flows into it.
func (s *Service) createBaseline(ctx context.Context) (*baseline, *Error) {
	info, err := s.supported(ctx)
	if err != nil {
		return nil, asEditErr(err)
	}
	if !cleanAbs(info.DockerRootDir) || info.DockerRootDir == "/" {
		return nil, editErr(ErrCodeUnsupported, errors.New("docker root dir unusable"))
	}
	if s.stateBroken() {
		return nil, editErr(ErrCodeUnsupported, errors.New("edit state directory unusable"))
	}
	return &baseline{Kind: KindCreate, DockerRootDir: info.DockerRootDir}, nil
}

func asEditErr(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return editErr(ErrCodeUnsupported, err)
}

// createRevision binds the nonce to name, image ID and network IDs of the
// checked state (container-create spec §4.3). The client never sees it.
func createRevision(name, imageID string, netIDs map[string]string) string {
	ids := slices.Sorted(maps.Values(netIDs))
	b, _ := json.Marshal(struct {
		Kind       string   `json:"kind"`
		Name       string   `json:"name"`
		ImageID    string   `json:"imageId"`
		NetworkIDs []string `json:"networkIds"`
		NameFree   bool     `json:"nameFree"`
	}{KindCreate, name, imageID, ids, true}) // plain strings: cannot fail
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CreatePreview checks a new spec against the empty baseline and the host,
// and returns changes, impact, warnings, the Docker call list and a
// single-use nonce bound to user, grant, kind, name, revision and plan
// (container-create spec §4.1).
func (s *Service) CreatePreview(ctx context.Context, user string, grantHash [sha256.Size]byte, req *CreatePreviewRequest) (*CreatePreviewResult, *AuditEvent, error) {
	ev := &AuditEvent{Operation: "create_preview", Kind: KindCreate, User: user}
	defer ev.Bound() // every returned event is bounded (A2)
	fail := func(e *Error) (*CreatePreviewResult, *AuditEvent, error) {
		ev.Outcome = map[string]string{ErrCodePolicy: "policy_violation", ErrCodeConflict: "conflict", ErrCodeRateLimited: "busy", ErrCodePortInUse: "conflict"}[e.Code]
		if ev.Outcome == "" {
			ev.Outcome = "invalid"
		}
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		return nil, ev, e
	}
	release, err := s.gate.acquire(user, s.now())
	if err != nil {
		return fail(editErr(ErrCodeRateLimited, err))
	}
	defer release()
	if req.WaitSeconds < 10 || req.WaitSeconds > 120 {
		return fail(editErr(ErrCodeInvalid, nil, violation(CodeInvalidValue, "waitSeconds")))
	}
	b, e := s.createBaseline(ctx)
	if e != nil {
		return fail(e)
	}
	spec := req.Spec
	ev.Name = spec.Name
	chk, e := s.checkSpec(ctx, user, b, spec)
	ev.Paths, ev.ImageNew, ev.ImageIDNew = chk.paths(), chk.imageRef, chk.imageID
	adjustments := markSensitive(slices.Clone(chk.devAdj))
	if adjustments == nil {
		adjustments = []Adjustment{}
	}
	ev.AdjustmentPaths, ev.AdjustmentsDropped = AdjustmentAuditPaths(adjustments)
	if e != nil {
		return fail(e)
	}
	jobID := randomToken(16)
	body, err := Build(chk.built, jobID, chk.netIDs)
	if err != nil {
		return fail(editErr(ErrCodeInvalid, err))
	}
	bodyRaw, err := json.Marshal(body)
	if err != nil {
		return fail(editErr(ErrCodeUnsupported, err))
	}
	masked, err := maskCreateBody(body)
	if err != nil {
		return fail(editErr(ErrCodeUnsupported, err))
	}
	start := req.StartAfterCreate()
	plan := &Plan{
		Kind: KindCreate, User: user, GrantHash: grantHash, Name: spec.Name,
		Revision: createRevision(spec.Name, chk.imageID, chk.netIDs),
		Start:    start, WaitSeconds: req.WaitSeconds, JobID: jobID,
		Request: spec, Spec: chk.built, ImageID: chk.imageID, NetworkIDs: chk.netIDs, Volumes: chk.vols, Binds: chk.binds,
		CreateBody: bodyRaw,
	}
	if plan.PlanHash, err = planDigest(plan); err != nil {
		return fail(editErr(ErrCodeUnsupported, err))
	}
	nonce, exp, err := s.Nonces.Issue(plan, s.now())
	if err != nil {
		return fail(editErr(ErrCodeTooManyNonces, err))
	}

	ev.Outcome = "success"
	ev.Values = map[string][2]string{}
	for _, c := range chk.changes {
		if AuditValue(c) {
			ev.Values[c.Path] = [2]string{c.Old, c.New}
		}
	}
	changes := chk.changes
	if changes == nil {
		changes = []Change{}
	}
	return &CreatePreviewResult{
		ConfirmNonce: nonce, ExpiresAt: exp, ConfirmName: spec.Name, Changes: changes,
		Adjustments: adjustments, Impact: createImpact(spec, chk, start),
		Warnings: createWarnings(spec, chk, start), Calls: createCalls(spec.Name, start, req.WaitSeconds),
		CreateBody: masked,
	}, ev, nil
}

func createImpact(spec *EditSpec, chk *checked, start bool) CreateImpact {
	im := CreateImpact{WillStart: start, NamedVolumesCreated: []string{}, ImageVolumesCreated: []string{}}
	for _, v := range chk.vols {
		if !v.Exists && !reHex64.MatchString(v.Name) {
			im.NamedVolumesCreated = append(im.NamedVolumesCreated, v.Name)
		}
	}
	if chk.image != nil {
		for _, target := range slices.Sorted(maps.Keys(chk.image.Volumes)) {
			if !slices.ContainsFunc(spec.Mounts, func(m Mount) bool { return m.Target == target }) {
				im.ImageVolumesCreated = append(im.ImageVolumesCreated, target)
			}
		}
	}
	return im
}

// createWarnings extends the edit warnings by shared_named_volume (a named
// volume or bind source another container uses already) and, without
// start, binds_unverified_until_start (O3).
func createWarnings(spec *EditSpec, chk *checked, start bool) []string {
	out := warnings(spec, chk.env)
	shared := false
	for _, m := range spec.Mounts {
		for _, c := range chk.containers {
			if slices.ContainsFunc(c.Mounts, func(cm SummaryMount) bool {
				return (m.Type == "volume" && cm.Type == "volume" && cm.Name == m.Source) ||
					(m.Type == "bind" && cm.Type == "bind" && cm.Source == m.Source)
			}) {
				shared = true
			}
		}
	}
	if shared {
		out = append(out, WarnSharedVolume)
	}
	hasBind := len(chk.binds) > 0 || slices.ContainsFunc(spec.Mounts, func(m Mount) bool { return m.Type == "bind" })
	if !start && hasBind {
		out = append(out, WarnBindsUnchecked)
	}
	return out
}

// createCalls lists the Docker calls of a create job.
func createCalls(name string, start bool, wait int) []string {
	out := []string{"POST " + APIPrefix + "/containers/create?name=" + name}
	if start {
		out = append(out,
			"POST "+APIPrefix+"/containers/<new>/start",
			"GET  "+APIPrefix+"/containers/<new>/json  (bis zu "+strconv.Itoa(wait)+" s)")
	}
	return out
}

// CreateApply starts the create job prepared by a create preview
// (container-create spec §4.4). The caller has already verified the
// elevation grant whose SHA-256 is grantHash (F-2b). The nonce is consumed
// first; then every check runs again, the name must still be free and the
// plan must hash to the previewed plan. On success the job runs in the
// background and its ID is returned.
func (s *Service) CreateApply(ctx context.Context, user string, grantHash [sha256.Size]byte, req *ApplyRequest) (string, *AuditEvent, error) {
	ev := &AuditEvent{Operation: "create_apply_start", Kind: KindCreate, User: user}
	defer ev.Bound() // every returned event is bounded (A2)
	fail := func(outcome string, e *Error) (string, *AuditEvent, error) {
		ev.Outcome = outcome
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		return "", ev, e
	}
	plan, err := s.Nonces.Take(req.ConfirmNonce, user, grantHash, KindCreate, "", s.now())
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
	j, e := s.prepareCreateJob(ctx, user, plan, ev)
	if e != nil {
		s.jobs.run.Unlock()
		outcome := map[string]string{ErrCodePolicy: "policy_violation", ErrCodeConflict: "conflict", ErrCodeBusy: "busy", ErrCodePortInUse: "conflict"}[e.Code]
		if outcome == "" {
			outcome = "invalid"
		}
		return fail(outcome, e)
	}
	s.jobs.wg.Go(func() { s.runCreateJob(j) })
	ev.Outcome = "success"
	return plan.JobID, ev, nil
}

// prepareCreateJob runs the synchronous checks of container-create spec
// §4.4 and writes the prepared journal entry. The job lock is held.
func (s *Service) prepareCreateJob(ctx context.Context, user string, plan *Plan, ev *AuditEvent) (*job, *Error) {
	s.jobs.mu.Lock()
	blocked := s.jobs.open > 0 || s.jobs.broken
	s.jobs.mu.Unlock()
	if blocked {
		return nil, editErr(ErrCodeBusy, errors.New("open journal entries pending recovery"))
	}
	b, e := s.createBaseline(ctx)
	if e != nil {
		return nil, e
	}
	chk, e := s.checkSpec(ctx, user, b, plan.Request)
	ev.Paths, ev.ImageNew, ev.ImageIDNew = chk.paths(), chk.imageRef, chk.imageID
	ev.AdjustmentPaths, ev.AdjustmentsDropped = AdjustmentAuditPaths(chk.devAdj)
	if e != nil {
		// §4.4 step 3: a name taken since the preview is a conflict.
		if e.Code == ErrCodeInvalid && slices.ContainsFunc(e.Violations, func(v Violation) bool { return v.Code == CodeNameInUse }) {
			return nil, editErr(ErrCodeConflict, errors.New("name taken since preview"), violation(CodeNameInUse, "name"))
		}
		return nil, e
	}
	ev.Values = map[string][2]string{}
	for _, c := range chk.changes {
		if AuditValue(c) {
			ev.Values[c.Path] = [2]string{c.Old, c.New}
		}
	}
	if createRevision(plan.Name, chk.imageID, chk.netIDs) != plan.Revision {
		return nil, editErr(ErrCodeConflict, errors.New("image or network identity changed since preview"))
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

	rec := &JournalRecord{
		Version: journalVersionCreate, Kind: KindCreate, JobID: plan.JobID, User: user, Phase: PhasePrepared,
		Name: plan.Name, Start: plan.Start, ImageID: plan.ImageID, NetworkIDs: plan.NetworkIDs,
		PlanHash: hex.EncodeToString(plan.PlanHash[:]), StartedAt: s.now().UTC(),
	}
	s.lockJob(plan.JobID)
	if err := s.store().putJournal(rec); err != nil {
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
		JobID: plan.JobID, Kind: KindCreate, Name: plan.Name, Phase: PhasePrepared,
		Steps: []JobStep{}, Message: msgCreating, user: user,
	}
	s.jobs.mu.Unlock()
	return &job{rec: rec, plan: plan, dockerRoot: b.DockerRootDir, started: time.Now()}, nil
}

// forwardCreate runs steps 1-3 of container-create spec §5.1.
func (s *Service) forwardCreate(ctx context.Context, j *job) error {
	r, e := j.rec, s.Engine
	if err := s.recheckBinds(ctx, j); err != nil {
		return err
	}
	if err := s.step(ctx, j, intentCreate, PhaseNewCreated, 30*time.Second, msgCreateDocker, func(c context.Context) error {
		// M-4: the tag must still name the planned image right before create.
		if err := s.checkImageRef(c, j.plan.Spec.Image, j.plan.ImageID, msgCreateImageChanged); err != nil {
			return err
		}
		id, err := e.ContainerCreate(c, j.plan.Name, j.plan.CreateBody)
		if errors.Is(err, ErrConflict) {
			// The name was taken meanwhile; Docker created nothing.
			return &stepError{step: intentCreate, msg: msgCreateNameTaken, note: noteNameInUse, err: err}
		}
		if err != nil {
			return err
		}
		if !reHex64.MatchString(id) {
			return fmt.Errorf("%w: create returned an unusable id", ErrEngine)
		}
		s.lockIDs(id) // before the journal knows it: never startable from outside
		r.NewID = id
		return s.checkCreatedImage(c, id, j.plan.ImageID, msgCreateImageChanged)
	}); err != nil {
		return err
	}
	if !r.Start {
		if err := s.recheckBinds(ctx, j); err != nil {
			return err
		}
		return s.step(ctx, j, intentVerify, PhaseVerified, 15*time.Second, msgCreateDocker, func(c context.Context) error {
			return s.verifyCreated(c, j)
		})
	}
	if err := s.recheckBinds(ctx, j); err != nil {
		return err
	}
	if err := s.step(ctx, j, intentStart, PhaseNewStarted, 30*time.Second, msgCreateDocker, func(c context.Context) error {
		return e.ContainerStart(c, r.NewID)
	}); err != nil {
		return err
	}
	wait := time.Duration(j.plan.WaitSeconds) * time.Second
	return s.step(ctx, j, intentVerify, PhaseVerified, wait+15*time.Second, msgCreateUnstable, func(c context.Context) error {
		return s.verify(c, j, wait)
	})
}

// verifyCreated is the check of a container created without start: it
// exists, carries this job's label and was never started.
func (s *Service) verifyCreated(ctx context.Context, j *job) error {
	st, err := s.liveState(ctx, j.rec.NewID)
	if err != nil {
		return err
	}
	if st.Config.Labels[JobLabel] != j.rec.JobID || st.State.Status != "created" {
		return errors.New("created container in an unexpected state")
	}
	return nil
}

// createMessage maps a failed step of a create job to its fixed message;
// se is nil for an error outside a step. created reports whether Docker
// had returned the new container's ID, i.e. whether the rollback removes a
// container ("entfernt") or nothing was created ("nicht angelegt"). verify
// and recheckBinds are shared with edit and carry edit messages.
func createMessage(se *stepError, created bool) string {
	pick := func(before, after string) string {
		if created {
			return after
		}
		return before
	}
	switch {
	case se == nil:
	case se.note == noteImageChanged:
		return pick(msgCreateImageChanged, msgCreateImageChangedRemoved)
	case se.note == noteNameInUse:
		return msgCreateNameTaken // Docker reported a conflict and created nothing
	case se.msg == msgBinds || se.msg == msgCreateBinds:
		return pick(msgCreateBinds, msgCreateBindsRemoved)
	case se.step == intentVerify && se.msg != msgCreateDocker:
		return msgCreateUnstable
	}
	return pick(msgCreateDocker, msgCreateDockerRemoved)
}

// runtimeState reads exit code and last state of the new container after a
// failed start or verify (O2). Unknown values stay empty.
func (s *Service) runtimeState(ctx context.Context, id string) (*int, string) {
	if id == "" {
		return nil, ""
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	st, err := s.liveState(c, id)
	if err != nil {
		return nil, ""
	}
	switch {
	case st.State.Health != nil && st.State.Health.Status == "unhealthy":
		return nil, lastStateUnhealthy
	case st.State.Restarting || (st.State.Running && st.RestartCount > 0):
		return nil, lastStateRestarting
	case st.State.Status == "created":
		return nil, lastStateCreated
	case st.State.Status == "exited" || st.State.Status == "dead":
		code := st.State.ExitCode
		return &code, lastStateExited
	}
	return nil, ""
}

// runCreateJob drives a create job to its end state and releases the job
// lock there.
func (s *Service) runCreateJob(j *job) {
	ctx := s.jobs.ctx
	err := s.forwardCreate(ctx, j)
	if errors.Is(err, errCrash) {
		return // simulated process death: lock and journal stay as they are
	}
	var outcome, msg, note, step, lastState string
	var exitCode *int
	if err == nil {
		if err := s.commitCreate(j.rec); errors.Is(err, errCrash) {
			return
		}
		outcome, msg = OutcomeApplied, msgCreated
		if !j.rec.Start {
			msg = msgCreatedStopped
		}
	} else {
		step = "unknown"
		var se *stepError
		if errors.As(err, &se) {
			step, note = se.step, se.note
		}
		// Decided before the rollback: NewID is set once Docker created it.
		msg = createMessage(se, j.rec.NewID != "")
		if step == intentStart || step == intentVerify {
			exitCode, lastState = s.runtimeState(ctx, j.rec.NewID)
		}
		s.log().Warn("create job failed; removing the new container", "job", j.rec.JobID, "step", step, "error", err)
		rbErr := s.rollbackCreate(ctx, j.rec)
		if errors.Is(rbErr, errCrash) {
			return
		}
		outcome = OutcomeRolledBack
		if rbErr != nil {
			s.log().Error("create rollback failed", "job", j.rec.JobID, "error", rbErr)
			outcome, msg = OutcomeRollbackFailed, msgCreateRollbackFailed
			var rb *stepError
			if errors.As(rbErr, &rb) {
				note = joinNotes(note, "rollback_step:"+rb.step)
			}
		}
	}
	s.settle(j.rec, outcome)
	s.audit(AuditEvent{
		Operation: "create_apply_end", Kind: KindCreate, Outcome: outcome, User: j.rec.User, NewID: j.rec.NewID,
		JobID: j.rec.JobID, Name: j.rec.Name, Step: step, Note: note,
		ImageNew: j.plan.Spec.Image, ImageIDNew: j.rec.ImageID, DurationMS: time.Since(j.started).Milliseconds(),
	})
	now := s.now()
	s.updateStatus(j.rec.JobID, func(st *JobStatus) {
		o := outcome
		st.Outcome, st.Message, st.Phase, st.done = &o, msg, j.rec.Phase, now
		st.ExitCode, st.LastState = exitCode, lastState
		if outcome == OutcomeRolledBack {
			st.NewID = nil // removed again
		}
	})
	s.jobs.run.Unlock()
}

// commitCreate is step 4 of container-create spec §5.1: no Docker calls,
// only the journal reaches committed.
func (s *Service) commitCreate(r *JournalRecord) error {
	r.Intent = intentCommit
	_ = s.journal(r) // logged; the phase decides recovery
	if s.crashAt("intent:" + intentCommit) {
		return errCrash
	}
	r.Phase = PhaseCommitted
	_ = s.journal(r)
	return nil
}

// rollbackCreate removes only the container this job created (S-4): by
// the journal's newId plus this job's label, or without newId the single
// container carrying the label. More than one match removes nothing. There
// is no old container to restore. After an earlier rollback_failed the
// removal runs without force (S-1). It runs to the end even when ctx was
// cancelled.
func (s *Service) rollbackCreate(ctx context.Context, r *JournalRecord) error {
	ctx = context.WithoutCancel(ctx)
	force := r.Outcome != OutcomeRollbackFailed
	r.Phase, r.Intent = PhaseRollingBack, intentRollback
	_ = s.journal(r) // logged; rollback is idempotent and runs anyway
	if s.crashAt("phase:" + PhaseRollingBack) {
		return errCrash
	}
	return s.retrySteps(ctx, r.JobID, []rollbackStep{
		{name: "remove_new", fn: func(c context.Context) error { return s.removeNew(c, r, force) }},
	})
}

// recoverCreate handles one create journal entry after a helper restart
// (container-create spec §5.3); it reports whether Docker could not be
// asked.
func (s *Service) recoverCreate(ctx context.Context, r *JournalRecord) bool {
	start := time.Now()
	wasFailed := r.Outcome == OutcomeRollbackFailed
	outcome, note := "", ""
	switch {
	case r.Phase == PhaseCommitted:
		outcome = OutcomeApplied
	case r.Phase == PhasePrepared && r.Intent == "":
		outcome, note = OutcomeRolledBack, noteNothingCreated // nothing was called
	case r.Phase == PhaseVerified || r.Intent == intentCommit:
		var retry bool
		outcome, note, retry = s.recoverVerified(ctx, r)
		if retry {
			return true
		}
	default:
		err := s.rollbackCreate(ctx, r)
		if errors.Is(err, errCrash) {
			return false
		}
		outcome = OutcomeRolledBack
		if err != nil {
			s.log().Error("create recovery: rollback failed", "job", r.JobID, "error", err)
			outcome = OutcomeRollbackFailed
		}
	}
	s.settle(r, outcome)
	if outcome == OutcomeRollbackFailed && wasFailed {
		return false // already audited; the entry stays and is retried later
	}
	s.audit(AuditEvent{
		Operation: "recover", Kind: KindCreate, Outcome: outcome, User: "system", TriggerUser: r.User,
		NewID: r.NewID, JobID: r.JobID, Name: r.Name, ImageIDNew: r.ImageID,
		Note: note, DurationMS: time.Since(start).Milliseconds(),
	})
	return false
}

// recoverVerified decides a verified create job by the Docker state (S-4):
// the container with newId and this job's label, or without newId exactly
// one label match, counts as applied; none means new_gone; anything else is
// rollback_failed and nothing is removed.
func (s *Service) recoverVerified(ctx context.Context, r *JournalRecord) (outcome, note string, retry bool) {
	if r.NewID != "" {
		st, err := s.liveState(ctx, r.NewID)
		switch {
		case errors.Is(err, ErrNotFound):
			return OutcomeRolledBack, noteNewGone, false
		case err != nil:
			s.log().Warn("create recovery: inspect failed", "job", r.JobID, "error", err)
			return "", "", true
		case st.Config.Labels[JobLabel] != r.JobID:
			return OutcomeRollbackFailed, "", false
		}
		return OutcomeApplied, "", false
	}
	list, err := s.Engine.ContainersByJob(ctx, r.JobID)
	if err != nil {
		s.log().Warn("create recovery: label search failed", "job", r.JobID, "error", err)
		return "", "", true
	}
	switch len(list) {
	case 0:
		return OutcomeRolledBack, noteNewGone, false
	case 1:
		if reHex64.MatchString(list[0].ID) {
			r.NewID = list[0].ID
			return OutcomeApplied, "", false
		}
	}
	return OutcomeRollbackFailed, "", false
}
