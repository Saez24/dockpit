package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"
)

// Statuses of [UpdateCandidate] the preview branches on (container-update
// spec §5.3). The update check defines the full list.
const (
	UpdateStatusCurrent   = "current"
	UpdateStatusAvailable = "update_available"
)

// UpdateCandidate is one container as the update check judges it now.
type UpdateCandidate struct {
	// Enabled reports whether the check is on.
	Enabled bool
	// Status is the status of spec §5.3.
	Status string
	// OriginUnverified: nothing proves that the running image came from the
	// registry of its name (registry spec §6.4).
	OriginUnverified bool
	// Canonical is the normalised repo:tag of the container's reference; set
	// whenever Status is current or update_available.
	Canonical string
}

// UpdateSource is what the update operations need from the update check.
type UpdateSource interface {
	// UpdateCandidate reads the container from Docker now and judges it
	// against the check results. It asks no registry. A missing container is
	// an error matching [ErrNotFound].
	UpdateCandidate(ctx context.Context, containerID string) (UpdateCandidate, error)
	// QueryDigest asks the registry for canonical now, with every guard of
	// the check, and stores the result. It returns the digest or a code of
	// spec §6.2.
	QueryDigest(ctx context.Context, canonical string) (digest, code string)
	// SharedRef names the other containers and Dockpit stacks whose
	// reference is canonical.
	SharedRef(ctx context.Context, canonical, exceptID string) (containers, stacks []string, err error)
}

// Error codes of the update operations (container-update spec §7.3).
const (
	ErrCodeCheckDisabled     = "update_check_disabled"
	ErrCodeUpdateUnsupported = "update_unsupported"
	ErrCodeNoUpdate          = "no_update"
	ErrCodeCheckStale        = "check_stale"
)

// Warning codes of the update and edit previews (container-update spec §7).
const (
	WarnSharedTag          = "shared_tag"
	WarnTagPointsElsewhere = "tag_points_elsewhere"
	WarnImageUserRoot      = "image_user_root"
	WarnImageNewPorts      = "image_new_published_ports"
	// WarnImageTagMoved: recreating with the unchanged reference replaces
	// the image (edit and stack preview, spec §4.2).
	WarnImageTagMoved = "image_tag_moved"
	// WarnOriginUnverified: the update may replace an image built locally by
	// a foreign one of the same name.
	WarnOriginUnverified = "origin_unverified"
)

const (
	// MaxUpdatePreviewBody bounds the update preview request.
	MaxUpdatePreviewBody = 1 << 10
	// updatePreviewBudget bounds one update preview, the registry query of at
	// most 30 s included; it stays below the helper's write timeout.
	updatePreviewBudget = 45 * time.Second
)

// UpdatePreviewRequest is the update preview body (spec §7.1). RemoteDigest
// is only an expectation: the helper takes the digest it read itself (CU-6).
type UpdatePreviewRequest struct {
	RemoteDigest string `json:"remoteDigest"`
	WaitSeconds  int    `json:"waitSeconds"`
	KeepBackup   bool   `json:"keepBackup"`
}

// DecodeUpdatePreview reads an update preview body strictly (1 KiB) and
// checks the digest format.
func DecodeUpdatePreview(r io.Reader) (*UpdatePreviewRequest, error) {
	var p UpdatePreviewRequest
	if err := decodeStrict(r, MaxUpdatePreviewBody, &p); err != nil {
		return nil, err
	}
	if !reImageID.MatchString(p.RemoteDigest) {
		return nil, fmt.Errorf("%w: remoteDigest", ErrSpec)
	}
	return &p, nil
}

// SharedTag names who else uses the reference of an update (spec §8.4).
type SharedTag struct {
	Containers []string `json:"containers"`
	Stacks     []string `json:"stacks"`
}

// UpdateInfo is the update part of the preview response.
type UpdateInfo struct {
	Ref          string       `json:"ref"`
	OldImageID   string       `json:"oldImageId"`
	TagImageID   string       `json:"tagImageId"`
	NewImageID   string       `json:"newImageId"`
	RemoteDigest string       `json:"remoteDigest"`
	SharedTag    SharedTag    `json:"sharedTag"`
	ImageChanges ImageChanges `json:"imageChanges"`
}

// UpdateImpact is the impact part of the update preview.
type UpdateImpact struct {
	PreviewImpact
	// ImageVolumesCreated are the VOLUME targets of the new image without a
	// matching mount; Docker creates empty anonymous volumes for them.
	ImageVolumesCreated []string `json:"imageVolumesCreated"`
	// Changes comes with the warning writable_layer only.
	Changes *LayerChanges `json:"changes,omitempty"`
}

// UpdatePreviewResult is the update preview response: the edit preview
// without spec changes, plus update.
type UpdatePreviewResult struct {
	ConfirmNonce string          `json:"confirmNonce"`
	ExpiresAt    time.Time       `json:"expiresAt"`
	ConfirmName  string          `json:"confirmName"`
	Changes      []Change        `json:"changes"`
	Adjustments  []Adjustment    `json:"adjustments"`
	Impact       UpdateImpact    `json:"impact"`
	Warnings     []string        `json:"warnings"`
	Calls        []string        `json:"calls"`
	CreateBody   json.RawMessage `json:"createBody"`
	Update       UpdateInfo      `json:"update"`
}

// updatePlan is what a nonce of kind update binds besides revision and new
// image ID (CU-7).
type updatePlan struct {
	Canonical    string
	OldImageID   string // C
	TagOldID     string // T
	RemoteDigest string
	// Warnings are the codes the apply must acknowledge, sorted. Only the
	// codes are hashed, no size, count or path.
	Warnings []string
}

// updateChecked is the outcome of the checks shared by preview and apply.
type updateChecked struct {
	chk     *checked
	image   imageCheck
	oldID   string // C
	newID   string // N
	tagOld  string // T
	pullRef string
}

// audit fills the audit fields of the image change (spec §7.4):
// field names, label keys and env names, never values.
func (c *updateChecked) audit(ev *AuditEvent, spec *EditSpec) {
	ev.ImageNew, ev.ImageIDNew, ev.ImageIDTag = spec.Image, c.newID, c.tagOld
	ev.ImageFields = c.image.changes.Fields()
	ev.LabelKeys, ev.EnvNames = c.image.changes.LabelKeys.all(), c.image.changes.EnvNames.all()
}

// checkUpdate runs the local checks of spec §7.1 for the loaded container
// cur and the digest the registry named for canonical: the tag exists, the
// image of the digest is local, runs on this platform and differs, its
// config passes §7.4 and the unchanged spec passes every check against it.
func (s *Service) checkUpdate(ctx context.Context, user string, cur *current, canonical, digest string) (*updateChecked, *Error) {
	out := &updateChecked{oldID: cur.in.ImageID, chk: &checked{}}
	p, ok := parseTagRef(canonical)
	if !ok {
		return out, editErr(ErrCodeUnsupported, errors.New("update reference without tag"))
	}
	tag, err := s.tagTarget(ctx, canonical)
	if err != nil {
		return out, engineErr(err)
	}
	if tag == "" {
		return out, editErr(ErrCodeImageMissing, errors.New("tag is missing locally"))
	}
	out.tagOld, out.pullRef = tag, p.FromImage+"@"+digest
	img, failure := s.inspectLocalImage(ctx, out.pullRef)
	if failure != nil {
		if failure.Code == ErrCodeImageMissing {
			failure.PullRef = out.pullRef
		}
		return out, failure
	}
	out.newID = img.ID
	v, err := s.Engine.Version(ctx)
	if err != nil {
		return out, engineErr(err)
	}
	if v.OS == "" || v.Arch == "" || img.OS != v.OS || img.Architecture != v.Arch {
		return out, editErr(ErrCodeUpdateUnsupported, fmt.Errorf("image platform %s/%s, daemon %s/%s", img.OS, img.Architecture, v.OS, v.Arch))
	}
	if img.ID == cur.in.ImageID {
		return out, editErr(ErrCodeNoUpdate, nil)
	}
	out.image = checkNewImage(cur.img, img, cur.norm.Spec, policyOrNone(s.Policy))
	if len(out.image.violations) > 0 {
		return out, editErr(ErrCodePolicy, nil, out.image.violations...)
	}
	b := editBaseline(cur.in.ID, cur)
	b.Kind, b.ImageOverride = KindUpdate, img.ID
	chk, e := s.checkSpec(ctx, user, b, cur.norm.Spec)
	out.chk = chk
	if e != nil {
		return out, e
	}
	if chk.imageID != img.ID {
		return out, editErr(ErrCodeConflict, errors.New("image changed during the check"))
	}
	return out, nil
}

// updatePreviewOutcome is the audit outcome of a refused preview.
func updatePreviewOutcome(code string) string {
	switch code {
	case ErrCodePolicy:
		return "policy_violation"
	case ErrCodeConflict, ErrCodeCheckStale, ErrCodePortInUse:
		return "conflict"
	case ErrCodeRateLimited, ErrCodeTooManyNonces:
		return "busy"
	}
	return "invalid"
}

// UpdatePreview checks whether the container can be updated to the image the
// registry names now, and returns impact, warnings, call list and a
// single-use nonce (container-update spec §7.1). It changes nothing.
func (s *Service) UpdatePreview(ctx context.Context, user string, grantHash [sha256.Size]byte, id string, req *UpdatePreviewRequest) (*UpdatePreviewResult, *AuditEvent, error) {
	ev := &AuditEvent{Operation: "update_preview", Kind: KindUpdate, User: user, ContainerID: id}
	defer ev.Bound()
	fail := func(e *Error) (*UpdatePreviewResult, *AuditEvent, error) {
		ev.Outcome, ev.Note = updatePreviewOutcome(e.Code), e.Code
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		if e.CheckCode != "" {
			ev.Codes = append(ev.Codes, e.CheckCode)
		}
		return nil, ev, e
	}
	if !reHex64.MatchString(id) {
		return fail(editErr(ErrCodeNotFound, errors.New("container id is not a full 64-hex id")))
	}
	// Before any Docker or registry call.
	release, err := s.updateGate.acquire(user, s.now())
	if err != nil {
		return fail(editErr(ErrCodeRateLimited, err))
	}
	defer release()
	res, plan, e := s.planUpdate(ctx, user, grantHash, id, req, ev)
	if e != nil {
		return fail(e)
	}
	nonce, exp, err := s.Nonces.Issue(plan, s.now())
	if err != nil {
		return fail(editErr(ErrCodeTooManyNonces, err))
	}
	res.ConfirmNonce, res.ExpiresAt = nonce, exp
	ev.Outcome = "success"
	return res, ev, nil
}

// planUpdate runs the checks of an update preview and returns the response
// without a confirmation, and the plan an apply works from. It fills ev.
func (s *Service) planUpdate(ctx context.Context, user string, grantHash [sha256.Size]byte, id string,
	req *UpdatePreviewRequest, ev *AuditEvent) (*UpdatePreviewResult, *Plan, *Error) {
	fail := func(e *Error) (*UpdatePreviewResult, *Plan, *Error) { return nil, nil, e }
	if req.WaitSeconds < 10 || req.WaitSeconds > 120 {
		return fail(editErr(ErrCodeInvalid, nil, violation(CodeInvalidValue, "waitSeconds")))
	}
	if s.Updates == nil {
		return fail(editErr(ErrCodeCheckDisabled, errors.New("no update check")))
	}
	ctx, cancel := context.WithTimeout(ctx, updatePreviewBudget)
	defer cancel()

	cur, err := s.load(ctx, user, id)
	if err != nil {
		return fail(asEditErr(err))
	}
	old := cur.norm.Spec
	ev.Name, ev.ImageOld, ev.ImageIDOld = old.Name, old.Image, cur.in.ImageID
	if len(cur.norm.Violations) > 0 {
		return fail(editErr(ErrCodePolicy, nil, cur.norm.Violations...))
	}
	cand, err := s.Updates.UpdateCandidate(ctx, id)
	if err != nil {
		return fail(engineErr(err))
	}
	switch {
	case !cand.Enabled:
		return fail(editErr(ErrCodeCheckDisabled, nil))
	case cand.Status == UpdateStatusCurrent:
		return fail(editErr(ErrCodeNoUpdate, nil))
	case cand.Status != UpdateStatusAvailable:
		e := editErr(ErrCodeUpdateUnsupported, nil)
		e.Status = cand.Status
		return fail(e)
	}
	ev.Ref = cand.Canonical
	// CU-6: always a fresh query; the request is only an expectation.
	digest, code := s.Updates.QueryDigest(ctx, cand.Canonical)
	if code != "" {
		e := editErr(ErrCodeCheckStale, nil)
		e.CheckCode = code
		return fail(e)
	}
	ev.RemoteDigest = digest
	if digest != req.RemoteDigest {
		return fail(editErr(ErrCodeConflict, errors.New("registry digest differs from the expected one")))
	}
	uc, e := s.checkUpdate(ctx, user, cur, cand.Canonical, digest)
	uc.audit(ev, old)
	if e != nil {
		return fail(e)
	}
	containers, stacks, err := s.Updates.SharedRef(ctx, cand.Canonical, id)
	if err != nil {
		return fail(engineErr(err))
	}
	shared := SharedTag{Containers: append([]string{}, containers...), Stacks: append([]string{}, stacks...)}

	spec, chk := cur.norm.Spec, uc.chk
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

	warns := updateWarnings(cur, uc, chk, len(containers)+len(stacks) > 0, cand.OriginUnverified)
	layer := MeasureLayer(ctx, s.Engine, id)
	if layer.Warns() {
		warns = append(warns, WarnWritableLayer)
		ev.ChangedFiles = layer.Total
	}

	running := cur.in.State.Running
	backup := backupName(old.Name)
	impact := UpdateImpact{
		PreviewImpact: PreviewImpact{
			Downtime: running, WillStart: running, BackupName: backup,
			WritableLayerBytes: s.writableLayer(ctx, id), NamedVolumesCreated: []string{},
		},
		ImageVolumesCreated: imageVolumes(chk.image, spec),
	}
	impact.WritableLayerLost = impact.WritableLayerBytes == nil || *impact.WritableLayerBytes > 0
	if layer.Warns() {
		impact.Changes = layer
	}
	impact.AnonymousVolumesKept, impact.AnonymousVolumesDetached = splitAnon(cur.norm.AnonymousVolumes, spec)

	plan := &Plan{
		Kind: KindUpdate, User: user, GrantHash: grantHash, ContainerID: id, Name: old.Name, Revision: cur.in.Revision,
		KeepBackup: req.KeepBackup, WaitSeconds: req.WaitSeconds, JobID: jobID, BackupName: backup,
		Request: spec, Spec: chk.built, ImageID: chk.imageID, NetworkIDs: chk.netIDs, Volumes: chk.vols, Binds: chk.binds,
		CreateBody: bodyRaw,
		Update: &updatePlan{Canonical: cand.Canonical, OldImageID: uc.oldID, TagOldID: uc.tagOld, RemoteDigest: digest,
			Warnings: slices.Sorted(slices.Values(warns))},
	}
	if plan.PlanHash, err = planDigest(plan); err != nil {
		return fail(editErr(ErrCodeUnsupported, err))
	}
	adjustments := markSensitive(append(slices.Clone(cur.norm.Adjustments), chk.devAdj...))
	if adjustments == nil {
		adjustments = []Adjustment{}
	}
	ev.AdjustmentPaths, ev.AdjustmentsDropped = AdjustmentAuditPaths(adjustments)
	ev.Warnings = warns
	return &UpdatePreviewResult{
		ConfirmName: old.Name, Changes: []Change{}, Adjustments: adjustments,
		Impact: impact, Warnings: warns,
		Calls:      updateCalls(id, backup, cur.in, spec, running, req, uc.newID, cand.Canonical),
		CreateBody: masked,
		Update: UpdateInfo{
			Ref: cand.Canonical, OldImageID: uc.oldID, TagImageID: uc.tagOld, NewImageID: uc.newID,
			RemoteDigest: digest, SharedTag: shared, ImageChanges: uc.image.changes,
		},
	}, plan, nil
}

// updateWarnings are the warnings of a container update except
// writable_layer. Preview and apply judge with the same rules.
func updateWarnings(cur *current, uc *updateChecked, chk *checked, shared, originUnverified bool) []string {
	spec := cur.norm.Spec
	warns := []string{}
	if slices.ContainsFunc(spec.Mounts, func(m Mount) bool { return m.Type == "volume" || m.Type == "bind" }) {
		warns = append(warns, WarnRollbackDataCompat)
	}
	if shared {
		warns = append(warns, WarnSharedTag)
	}
	if uc.tagOld != uc.oldID && uc.tagOld != uc.newID {
		warns = append(warns, WarnTagPointsElsewhere)
	}
	if originUnverified {
		warns = append(warns, WarnOriginUnverified)
	}
	warns = append(warns, uc.image.warnings...)
	return append(warns, warnings(spec, chk.env)...)
}

// measureWarnings judges the warnings of a planned update again (R-4).
func (s *Service) measureWarnings(ctx context.Context, id string, cur *current, uc *updateChecked, canonical string, ev *AuditEvent) ([]string, *Error) {
	if s.Updates == nil {
		return nil, editErr(ErrCodeCheckDisabled, errors.New("no update check"))
	}
	cand, err := s.Updates.UpdateCandidate(ctx, id)
	if err != nil {
		return nil, engineErr(err)
	}
	containers, stacks, err := s.Updates.SharedRef(ctx, canonical, id)
	if err != nil {
		return nil, engineErr(err)
	}
	warns := updateWarnings(cur, uc, uc.chk, len(containers)+len(stacks) > 0, cand.OriginUnverified)
	if layer := MeasureLayer(ctx, s.Engine, id); layer.Warns() {
		warns = append(warns, WarnWritableLayer)
		ev.ChangedFiles = layer.Total
	}
	return warns, nil
}

// updateCalls is the call list of an edit with the tag call before create.
func updateCalls(id, backup string, in *Inspect, spec *EditSpec, running bool, req *UpdatePreviewRequest, newID, canonical string) []string {
	out := calls(id, backup, in, spec, running, &PreviewRequest{WaitSeconds: req.WaitSeconds, KeepBackup: req.KeepBackup})
	p, _ := parseTagRef(canonical) // checked by checkUpdate
	tag := http.MethodPost + " " + APIPrefix + "/images/" + newID + "/tag?" + tagQuery(p).Encode()
	create := http.MethodPost + " " + APIPrefix + "/containers/create?name=" + spec.Name
	i := max(slices.Index(out, create), 0)
	return slices.Insert(out, i, tag)
}

// UpdateApply starts the update prepared by [Service.UpdatePreview]. The
// nonce is consumed first; then the local checks run again and the plan must
// hash to the previewed one (spec §7.1). No registry is asked.
func (s *Service) UpdateApply(ctx context.Context, user string, grantHash [sha256.Size]byte, id string, req *UpdateApplyRequest) (string, *AuditEvent, error) {
	ev := &AuditEvent{Operation: "apply_start", Kind: KindUpdate, User: user, ContainerID: id}
	defer ev.Bound()
	fail := func(outcome string, e *Error) (string, *AuditEvent, error) {
		ev.Outcome, ev.Note = outcome, e.Code
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		return "", ev, e
	}
	if !reHex64.MatchString(id) {
		return fail("invalid", editErr(ErrCodeNotFound, errors.New("container id is not a full 64-hex id")))
	}
	plan, err := s.Nonces.Take(req.ConfirmNonce, user, grantHash, KindUpdate, id, s.now())
	if err != nil {
		return fail("denied", editErr(ErrCodeDenied, err))
	}
	ev.Name, ev.JobID = plan.Name, plan.JobID
	ev.Ref, ev.RemoteDigest, ev.Warnings = plan.Update.Canonical, plan.Update.RemoteDigest, plan.Update.Warnings
	// Before any Docker call.
	if e := requireAck(plan.Update.Warnings, req.Acknowledged); e != nil {
		return fail("denied", e)
	}
	if s.store() == nil {
		return fail("invalid", editErr(ErrCodeUnsupported, errors.New("edit state directory not open")))
	}
	if !s.jobs.run.TryLock() {
		return fail("busy", editErr(ErrCodeBusy, errors.New("another job holds the job lock")))
	}
	// As in Apply: every failure before the goroutine releases the lock here.
	j, e := s.prepareUpdate(ctx, user, id, plan, ev)
	if e != nil {
		s.jobs.run.Unlock()
		return fail(updatePreviewOutcome(e.Code), e)
	}
	s.jobs.wg.Go(func() { s.runJob(j) })
	ev.Outcome = "success"
	return plan.JobID, ev, nil
}

// prepareUpdate repeats every local check and writes the version 4 journal.
// The job lock is held.
func (s *Service) prepareUpdate(ctx context.Context, user, id string, plan *Plan, ev *AuditEvent) (*job, *Error) {
	s.jobs.mu.Lock()
	blocked := s.jobs.open > 0 || s.jobs.broken
	s.jobs.mu.Unlock()
	if blocked {
		return nil, editErr(ErrCodeBusy, errors.New("open journal entries pending recovery"))
	}
	cur, err := s.load(ctx, user, id)
	if err != nil {
		return nil, asEditErr(err)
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
	uc, e := s.checkUpdate(ctx, user, cur, plan.Update.Canonical, plan.Update.RemoteDigest)
	uc.audit(ev, old)
	if e != nil {
		// A tag that vanished since the preview is a change like any other; a
		// missing new image keeps its own code (spec §8.1).
		if e.Code == ErrCodeImageMissing && uc.tagOld == "" || e.Code == ErrCodeNoUpdate {
			return nil, editErr(ErrCodeConflict, e)
		}
		return nil, e
	}
	if uc.tagOld != plan.Update.TagOldID || uc.newID != plan.ImageID {
		return nil, editErr(ErrCodeConflict, errors.New("tag or image changed since preview"))
	}
	warns, e := s.measureWarnings(ctx, id, cur, uc, plan.Update.Canonical, ev)
	if e != nil {
		return nil, e
	}
	if newWarning(plan.Update.Warnings, warns) {
		return nil, editErr(ErrCodeConflict, errors.New("new warning since preview"))
	}
	chk := uc.chk
	body, err := Build(chk.built, plan.JobID, chk.netIDs)
	if err != nil {
		return nil, editErr(ErrCodeInvalid, err)
	}
	bodyRaw, err := json.Marshal(body)
	if err != nil {
		return nil, editErr(ErrCodeUnsupported, err)
	}
	again := *plan
	again.Request, again.Spec, again.ImageID, again.NetworkIDs = cur.norm.Spec, chk.built, chk.imageID, chk.netIDs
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
		Version: journalVersionUpdate, Kind: KindUpdate, JobID: plan.JobID, User: user, Phase: PhasePrepared,
		OldID: id, OldName: plan.Name, BackupName: plan.BackupName,
		OldWasRunning: cur.in.State.Running, OldRestartPolicy: cur.in.Host.RestartPolicy, StopTimeout: stop,
		ImageID: plan.ImageID, NetworkIDs: plan.NetworkIDs, PlanHash: hex.EncodeToString(plan.PlanHash[:]),
		KeepBackup: plan.KeepBackup, StartedAt: s.now().UTC(),
		TagRef: plan.Update.Canonical, TagOldID: plan.Update.TagOldID, TagNewID: plan.ImageID,
	}
	return s.startReplaceJob(user, KindUpdate, rec, plan, cur.env.DockerRootDir)
}
