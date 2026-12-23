package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"time"
)

// MaxStackPreviewBody bounds the JSON options for reading a saved draft.
const MaxStackPreviewBody = 2048

// StackPreviewRequest selects a saved draft and deployment options.
type StackPreviewRequest struct {
	Revision    string   `json:"revision"`
	WaitSeconds int      `json:"waitSeconds"`
	KeepBackup  bool     `json:"keepBackup"`
	Profiles    []string `json:"profiles,omitempty"`
	// skipSizes leaves writableLayerBytes unread.
	skipSizes bool
}

// DecodeStackPreview reads and validates the bounded preview options.
func DecodeStackPreview(r io.Reader) (*StackPreviewRequest, error) {
	var wire struct {
		Revision    string          `json:"revision"`
		WaitSeconds int             `json:"waitSeconds"`
		KeepBackup  json.RawMessage `json:"keepBackup"`
		Profiles    []string        `json:"profiles"`
	}
	if err := decodeStrict(r, MaxStackPreviewBody, &wire); err != nil {
		return nil, err
	}
	backup := string(wire.KeepBackup)
	if backup != "" && backup != "true" && backup != "false" {
		return nil, fmt.Errorf("%w: keepBackup must be a boolean", ErrSpec)
	}
	if !reStackRevision.MatchString(wire.Revision) || wire.WaitSeconds < 10 || wire.WaitSeconds > 120 || !ValidStackProfiles(wire.Profiles) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	return &StackPreviewRequest{Revision: wire.Revision, WaitSeconds: wire.WaitSeconds, KeepBackup: backup == "true", Profiles: wire.Profiles}, nil
}

// stackDraftSnapshot is a checked draft with the metadata a check needs,
// all read under one lock.
type stackDraftSnapshot struct {
	draft    []byte
	deployed []byte // deployed.yaml, nil if never deployed
	meta     *stackMetadata
	dev, ino uint64
}

// stackPreviewDraft snapshots the checked draft under the storage lock.
// Planning can use the returned bytes without holding the lock across Docker calls.
func (s *Service) stackPreviewDraft(name, revision string) (*stackDraftSnapshot, error) {
	if !s.StackAvailable() {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	if !ValidStackName(name) || !reStackRevision.MatchString(revision) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	if s.stateBroken() {
		return nil, editErr(ErrCodeBusy, nil)
	}
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	snap, err := s.readStackSnapshot(st, name)
	if err != nil {
		return nil, err
	}
	if revision != snap.meta.DraftRevision {
		return nil, editErr(ErrCodeStackRevision, nil)
	}
	return snap, nil
}

// readStackSnapshot reads draft, metadata and deployed definition. The stack
// mutex is held by the caller.
func (s *Service) readStackSnapshot(st *stackStore, name string) (*stackDraftSnapshot, error) {
	root, err := st.open(name)
	if err != nil {
		return nil, stackOpenError(err)
	}
	defer root.Close()
	snap := &stackDraftSnapshot{}
	if snap.dev, snap.ino, err = stackDirIdentity(root); err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	snap.meta, snap.draft, err = st.load(root, name)
	s.observeStack(name, err)
	if err != nil {
		// A draft whose hash differs from draftRevision is a storage fault,
		// not a revision conflict (stack spec §6.2, Nachtrag 2026-11-29).
		return nil, editErr(ErrCodeStackStorage, err)
	}
	if snap.meta.DeployedRevision != "" {
		if snap.deployed, err = readStackFile(root, stackDeployedFile, maxStackYAML); err != nil {
			return nil, editErr(ErrCodeStackStorage, err)
		}
	}
	return snap, nil
}

// loadStackAdoption reads checked metadata for validation of an unsaved draft.
func (s *Service) loadStackAdoption(name string) (*stackAdoption, error) {
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := st.open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, stackOpenError(err)
	}
	defer root.Close()
	meta, err := readStackMetadata(root, name)
	if err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	return meta.Adopted, nil
}

// MaxStackValidateBody is the body limit of validate, the same as save.
const MaxStackValidateBody = MaxStackSaveBody

// DecodeStackValidateRequest strictly reads the validate body
// {"yaml": "...", "projectDirectory": "..."}; the second field is optional.
func DecodeStackValidateRequest(r io.Reader) (yaml, projectDirectory string, err error) {
	var wire struct {
		YAML             *string `json:"yaml"`
		ProjectDirectory string  `json:"projectDirectory"`
	}
	if err := decodeStrict(r, MaxStackValidateBody, &wire); err != nil {
		return "", "", err
	}
	if wire.YAML == nil || len(*wire.YAML) > maxStackYAML || len(wire.ProjectDirectory) > maxStackBodyDirectory {
		return "", "", fmt.Errorf("%w: stack validate fields", ErrSpec)
	}
	return *wire.YAML, wire.ProjectDirectory, nil
}

// DecodeStackValidate strictly reads {"yaml": "..."}, the body of the import.
func DecodeStackValidate(r io.Reader) (string, error) {
	var wire struct {
		YAML *string `json:"yaml"`
	}
	if err := decodeStrict(r, MaxStackValidateBody, &wire); err != nil {
		return "", err
	}
	if wire.YAML == nil || len(*wire.YAML) > maxStackYAML {
		return "", fmt.Errorf("%w: stack validate fields", ErrSpec)
	}
	return *wire.YAML, nil
}

// StackValidateResult is the validate response (stack spec §8.3).
type StackValidateResult struct {
	Valid         bool                `json:"valid"`
	Findings      []StackFinding      `json:"findings"`
	MissingImages []StackMissingImage `json:"missingImages"`
}

// StackPreviewResult is the preview response (stack spec §10.2).
type StackPreviewResult struct {
	ConfirmNonce     string                `json:"confirmNonce"`
	ExpiresAt        time.Time             `json:"expiresAt"`
	ConfirmName      string                `json:"confirmName"`
	Stack            string                `json:"stack"`
	Revision         string                `json:"revision"`
	Order            []string              `json:"order"`
	Services         []StackServicePreview `json:"services"`
	Profiles         []string              `json:"profiles,omitempty"`
	InactiveServices []string              `json:"inactiveServices,omitempty"`
	KeepBackup       bool                  `json:"keepBackup"`
	EstimatedSeconds int                   `json:"estimatedSeconds"`
	BudgetSeconds    int                   `json:"budgetSeconds"`
	NetworksCreated  []StackNetworkCreated `json:"networksCreated"`
	FoldersCreated   []StackPreviewFolder  `json:"foldersCreated,omitempty"`
	VolumesCreated   []string              `json:"volumesCreated"`
	OrphanedServices []StackOrphan         `json:"orphanedServices"`
	Warnings         []string              `json:"warnings"`
	Calls            []string              `json:"calls"`
	// EnvFiles are the env files read for this plan, never their contents
	// (EF-7a). RelativeBinds shows where relative bind sources point.
	EnvFiles         []StackPreviewEnvFile `json:"envFiles,omitempty"`
	RelativeBinds    []StackPreviewBind    `json:"relativeBinds,omitempty"`
	ProjectDirectory string                `json:"projectDirectory,omitempty"`
	// DraftSavedBy and DraftSavedAt come with the warning
	// draft_foreign_author only.
	DraftSavedBy string     `json:"draftSavedBy,omitempty"`
	DraftSavedAt *time.Time `json:"draftSavedAt,omitempty"`
	// Updates lists the tags a stack update moves; the deployment preview
	// leaves it empty.
	Updates []StackUpdateInfo `json:"updates,omitempty"`
}

// StackServicePreview is one service of the preview.
type StackServicePreview struct {
	Service       string                `json:"service"`
	ContainerName string                `json:"containerName"`
	Action        string                `json:"action"`
	OldID         string                `json:"oldId,omitempty"`
	Image         string                `json:"image"`
	ImageID       string                `json:"imageId"`
	Changes       []Change              `json:"changes"`
	Adjustments   []Adjustment          `json:"adjustments"`
	Networks      []StackServiceNetwork `json:"networks"`
	Impact        *StackServiceImpact   `json:"impact,omitempty"`
	Warnings      []string              `json:"warnings"`
	// ImageChanges is what the new image changes; update preview only.
	ImageChanges *ImageChanges `json:"imageChanges,omitempty"`
}

// StackServiceNetwork shows the aliases actually set per network (SA-15).
type StackServiceNetwork struct {
	Name    string   `json:"name"`
	Project bool     `json:"project"`
	Aliases []string `json:"aliases"`
}

// StackServiceImpact is the impact of replacing a service container.
type StackServiceImpact struct {
	Downtime                 bool              `json:"downtime"`
	WritableLayerBytes       *int64            `json:"writableLayerBytes"`
	WritableLayerLost        bool              `json:"writableLayerLost"`
	AnonymousVolumesKept     []AnonymousVolume `json:"anonymousVolumesKept"`
	AnonymousVolumesDetached []AnonymousVolume `json:"anonymousVolumesDetached"`
	// Changes comes with the warning writable_layer only; update preview.
	Changes *LayerChanges `json:"changes,omitempty"`
}

// StackNetworkCreated is a network that apply creates. External marks a
// missing external network, which belongs to no stack; its subnet comes from
// Docker.
type StackNetworkCreated struct {
	Name     string   `json:"name"`
	Subnets  []string `json:"subnets"`
	External bool     `json:"external"`
}

// parseStackDraft runs step 7 behind the parse slots (ST-26).
func (s *Service) parseStackDraft(ctx context.Context, raw []byte, name string) (*StackDefinition, []StackFinding, error) {
	if s.StackParse == nil {
		return nil, nil, editErr(ErrCodeStackUnavailable, nil)
	}
	def, findings, ok := s.StackParse(ctx, raw, name)
	if !ok {
		return nil, nil, editErr(ErrCodeRateLimited, nil)
	}
	if findings == nil {
		findings = []StackFinding{}
	}
	if def != nil && def.Name != name {
		return nil, nil, editErr(ErrCodeInvalid, errors.New("parser returned another stack"))
	}
	return def, findings, nil
}

// ValidateStack checks a YAML body like the preview up to the policy and host
// state, without saving, nonce or jobs.run (stack spec §8.3, E3). Content
// problems are a result with valid=false, missing images only a hint.
func (s *Service) ValidateStack(ctx context.Context, user, name, yaml string) (*StackValidateResult, error) {
	return s.ValidateStackAudited(ctx, user, name, yaml, "", nil)
}

// ValidateStackAudited is [Service.ValidateStack] with the project directory
// of the editor; ev (may be nil) receives the env file counts.
func (s *Service) ValidateStackAudited(ctx context.Context, user, name, yaml, projectDirectory string, ev *AuditEvent) (*StackValidateResult, error) {
	result, err := s.validateStack(ctx, user, name, yaml, projectDirectory, ev)
	return result, stackEditErr(err)
}

func (s *Service) validateStack(ctx context.Context, user, name, yaml, projectDirectory string, ev *AuditEvent) (*StackValidateResult, error) {
	if !s.StackAvailable() {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	if !ValidStackName(name) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	ctx, release, err := s.beginStackCheck(ctx, user)
	if err != nil {
		return nil, err
	}
	defer release()
	info, err := s.stackEngineInfo(ctx)
	if err != nil {
		return nil, err
	}
	def, findings, err := s.parseStackDraft(ctx, []byte(yaml), name)
	if err != nil {
		return nil, err
	}
	result := &StackValidateResult{Findings: findings, MissingImages: []StackMissingImage{}}
	if def == nil {
		return result, nil
	}
	selected, finding := chooseStackProfiles(def, nil)
	if finding != nil {
		result.Findings = append(result.Findings, *finding)
		return result, nil
	}
	if len(selected.Services) == 0 {
		result.Valid = true
		return result, nil
	}
	resolved, err := s.resolveStack(ctx, user, projectDirectory, selected, ev)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(resolved.findings) != 0 {
		result.Findings = append(result.Findings, resolved.findings...)
		return result, nil
	}
	def = resolved.def
	adopted, err := s.loadStackAdoption(name)
	if err != nil {
		return nil, err
	}
	checked, err := s.checkStack(ctx, user, def, info, true, adopted, nil, true)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	result.Findings = append(result.Findings, checked.findings...)
	result.MissingImages = append(result.MissingImages, checked.missing...)
	result.Valid = len(checked.findings) == 0
	for _, f := range findings {
		result.Valid = result.Valid && f.Advisory()
	}
	// Notices come after Valid: they never reject the draft.
	for _, n := range checked.networks.plans {
		if n.external() {
			result.Findings = append(result.Findings,
				StackFinding{Code: CodeNetworkExternalCreate, Path: stackResourcePath("networks", n.Key)})
		}
	}
	return result, nil
}

// PreviewStack checks the saved draft against Docker and the host, stores the
// plan and returns a nonce of kind stack bound to user, grant, stack name,
// revision, plan digest, waitSeconds and keepBackup (stack spec §9, §10).
func (s *Service) PreviewStack(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackPreviewRequest) (*StackPreviewResult, error) {
	return s.PreviewStackAudited(ctx, user, grant, name, req, nil)
}

// PreviewStackAudited is [Service.PreviewStack]; ev (may be nil) receives
// the project directory, the env file counts and a foreign draft author.
func (s *Service) PreviewStackAudited(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackPreviewRequest, ev *AuditEvent) (*StackPreviewResult, error) {
	result, err := s.previewStack(ctx, user, grant, name, req, ev)
	return result, stackEditErr(err)
}

func (s *Service) previewStack(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackPreviewRequest, ev *AuditEvent) (*StackPreviewResult, error) {
	if !s.StackAvailable() {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	if req == nil || !ValidStackName(name) || req.WaitSeconds < 10 || req.WaitSeconds > 120 || !ValidStackProfiles(req.Profiles) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	ctx, release, err := s.beginStackCheck(ctx, user) // step 3
	if err != nil {
		return nil, err
	}
	defer release()
	snap, err := s.stackPreviewDraft(name, req.Revision) // steps 4, 5
	if err != nil {
		return nil, err
	}
	draft, adopted := snap.draft, snap.meta.Adopted
	if ev != nil {
		ev.ProjectDirectory = snap.meta.ProjectDirectory
	}
	info, err := s.stackEngineInfo(ctx) // step 6
	if err != nil {
		return nil, err
	}
	def, findings, err := s.parseStackDraft(ctx, draft, name) // step 7
	if err != nil {
		return nil, err
	}
	if def == nil {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: findings})
	}
	selected, finding := chooseStackProfiles(def, req.Profiles)
	if finding != nil {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: []StackFinding{*finding}})
	}
	if len(selected.Services) == 0 {
		return nil, editErr(ErrCodeNoChanges, nil)
	}
	// Env files are read here: no lock and no parse slot is held.
	resolved, err := s.resolveStack(ctx, user, snap.meta.ProjectDirectory, selected, ev)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(resolved.findings) != 0 {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: resolved.findings})
	}
	def = resolved.def
	hidden, err := s.stackHiddenEnv(ctx, name, def, snap.deployed)
	if err != nil {
		return nil, err
	}
	checked, err := s.checkStack(ctx, user, def, info, false, adopted, nil, true) // steps 8-13
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(checked.missing) != 0 {
		return nil, stackErr(ErrCodeImageMissing, nil, &StackFailure{MissingImages: checked.missing})
	}
	if checked.failCode != "" {
		return nil, stackErr(checked.failCode, nil, &StackFailure{Findings: checked.findings})
	}
	plan, err := buildStackPlan(def, req.Revision, checked) // step 14
	if err != nil {
		return nil, err
	}
	plan.ProjectDirectory, plan.DraftSavedBy = snap.meta.ProjectDirectory, snap.meta.DraftSavedBy
	result := s.stackPreviewResult(ctx, user, def, plan, checked, req) // step 15
	resolved.addTo(result)
	hidden.redact(result)
	// EF-7a: creating folders in the actor's home needs the warning too.
	if resolved.foreignAuthor(user, snap.meta) || len(plan.Folders) != 0 && snap.meta.DraftSavedBy != user {
		savedAt := snap.meta.DraftSavedAt
		result.DraftSavedBy, result.DraftSavedAt = snap.meta.DraftSavedBy, &savedAt
		result.Warnings = append(result.Warnings, WarnDraftForeignAuthor)
		if ev != nil {
			ev.DraftSavedBy = snap.meta.DraftSavedBy
		}
	}
	forward, rollback := stackBudget(plan, req.WaitSeconds) // step 15a
	result.EstimatedSeconds, result.BudgetSeconds = forward, StackJobBudgetSeconds
	if forward > StackJobBudgetSeconds || rollback > StackRollbackBudgetSeconds {
		return nil, stackErr(ErrCodeStackBudget, nil, &StackFailure{EstimatedSeconds: forward, BudgetSeconds: StackJobBudgetSeconds})
	}
	digest, err := plan.digest() // step 16
	if err != nil {
		return nil, editErr(ErrCodeInternal, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, stackContextErr(ctx, err)
	}
	nonce, expiry, err := s.Nonces.Issue(&Plan{
		Kind: KindStack, User: user, GrantHash: grant, ContainerID: name, Name: name, Revision: req.Revision,
		// The stored plan carries no env values: apply rebuilds it.
		PlanHash: digest, KeepBackup: req.KeepBackup, WaitSeconds: req.WaitSeconds,
		Stack: &stackPlan{Stack: plan.Stack, Revision: plan.Revision, Profiles: plan.Profiles},
	}, s.now())
	if err != nil {
		return nil, editErr(ErrCodeTooManyNonces, err)
	}
	result.ConfirmNonce, result.ExpiresAt = nonce, expiry
	return result, nil
}

// stackEditErr maps unsupported checks from shared edit helpers to the
// stack-specific code defined in §14.
func stackEditErr(err error) error {
	var e *Error
	if errors.As(err, &e) && e.Code == ErrCodeUnsupported {
		c := *e
		c.Code = ErrCodeStackUnsupported
		return &c
	}
	return err
}

// stackContextErr maps an exhausted preview budget to a fixed code; Docker
// calls cancelled by the budget must not surface as their own failure.
func stackContextErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return editErr(ErrCodeDockerUnavailable, fmt.Errorf("stack check budget: %w", err))
	}
	return err
}

// stackPreviewResult projects the plan without env or label values except
// in changes marked sensitive (stack spec §10.2).
func (s *Service) stackPreviewResult(ctx context.Context, user string, def *StackDefinition, plan *stackPlan, c *stackChecked, req *StackPreviewRequest) *StackPreviewResult {
	r := &StackPreviewResult{
		ConfirmName: def.Name, Stack: def.Name, Revision: plan.Revision, Order: slices.Clone(plan.Order),
		Services: []StackServicePreview{}, KeepBackup: req.KeepBackup, Profiles: slices.Clone(plan.Profiles),
		InactiveServices: slices.Clone(plan.InactiveServices), NetworksCreated: []StackNetworkCreated{},
		VolumesCreated: []string{}, OrphanedServices: plan.Orphans, Warnings: []string{},
		Calls: stackCalls(plan, req.KeepBackup, req.WaitSeconds),
	}
	project := map[string]bool{}
	for _, n := range plan.Networks {
		project[n.Name] = n.Project
		if n.Create {
			created := StackNetworkCreated{Name: n.Name, Subnets: []string{}, External: n.external()}
			for _, p := range n.subnets() {
				created.Subnets = append(created.Subnets, p.String())
			}
			r.NetworksCreated = append(r.NetworksCreated, created)
		}
	}
	for _, v := range plan.Volumes {
		if !v.Exists {
			r.VolumesCreated = append(r.VolumesCreated, v.Name)
		}
	}
	for _, f := range plan.Folders {
		r.FoldersCreated = append(r.FoldersCreated, StackPreviewFolder{
			Path: f.Path, Owner: user, Mode: stackFolderMode, Services: slices.Clone(f.Services), ChownCommand: f.chown.command, ChownAccount: f.chown.account, ChownGroup: f.chown.group,
		})
		if f.chown.command != "" && !slices.Contains(r.Warnings, WarnBindOwnerManual) {
			r.Warnings = append(r.Warnings, WarnBindOwnerManual)
		}
	}
	if len(plan.Orphans) != 0 {
		r.Warnings = append(r.Warnings, WarnOrphanedServices)
	}
	for _, sp := range plan.Services {
		sv := StackServicePreview{
			Service: sp.Service, ContainerName: sp.ContainerName, Action: sp.Action, OldID: sp.OldID,
			Image: sp.Image, ImageID: sp.ImageID, Changes: []Change{}, Adjustments: []Adjustment{},
			Networks: []StackServiceNetwork{}, Warnings: warnings(sp.Spec, sp.chk.env),
		}
		for _, a := range sp.Spec.Network.Networks {
			aliases := slices.Clone(a.Aliases)
			if aliases == nil {
				aliases = []string{}
			}
			sv.Networks = append(sv.Networks, StackServiceNetwork{Name: a.Name, Project: project[a.Name], Aliases: aliases})
		}
		if sp.Action == StackActionReplace && sp.old != nil && sp.old.imageID != "" {
			sv.Warnings = append(sv.Warnings, imageTagMoved(sp.old.imageRef, sp.Image, sp.old.imageID, sp.ImageID)...)
		}
		if sp.Action == StackActionCreate || sp.Action == StackActionReplace {
			sv.Adjustments = markSensitive(slices.Clone(sp.chk.devAdj))
			if sp.old != nil && sp.old.diffUnavailable {
				sv.Warnings = append(sv.Warnings, WarnDiffUnavailable)
			} else if sp.chk.changes != nil {
				sv.Changes = sp.chk.changes
			}
		}
		if sp.Action == StackActionReplace {
			sv.Adjustments = append(markSensitive(slices.Clone(sp.old.adjustments)), sv.Adjustments...)
			impact := &StackServiceImpact{Downtime: sp.old.running}
			if !req.skipSizes {
				impact.WritableLayerBytes = s.stackWritableLayer(ctx, sp.OldID)
			}
			impact.WritableLayerLost = impact.WritableLayerBytes == nil || *impact.WritableLayerBytes > 0
			impact.AnonymousVolumesKept, impact.AnonymousVolumesDetached = splitAnon(sp.old.anon, sp.Spec)
			sv.Impact = impact
			if slices.ContainsFunc(sp.Spec.Mounts, func(m Mount) bool { return m.Type == "volume" || m.Type == "bind" }) {
				sv.Warnings = append(sv.Warnings, WarnRollbackDataCompat)
			}
		}
		if sp.Action != StackActionUnchanged {
			for _, target := range slices.Sorted(maps.Keys(def.Services[sp.Service].DependsOn)) {
				if def.Services[sp.Service].DependsOn[target] != "service_healthy" {
					continue
				}
				spec := def.Services[target].Spec
				var image *ImageConfig
				if i := slices.IndexFunc(c.services, func(x *stackServiceCheck) bool { return x.name == target }); i >= 0 {
					image = c.services[i].image
				}
				if _, start := effectiveHealthcheck(&spec, image); start > int64(req.WaitSeconds)*int64(time.Second) &&
					!slices.Contains(sv.Warnings, WarnHealthStartPeriod) {
					sv.Warnings = append(sv.Warnings, WarnHealthStartPeriod)
				}
			}
		}
		r.Services = append(r.Services, sv)
	}
	return r
}

// stackWritableLayer reads SizeRw within the remaining preview budget,
// keeping two seconds for the plan itself; nil if unknown (step 15).
func (s *Service) stackWritableLayer(ctx context.Context, id string) *int64 {
	if deadline, ok := ctx.Deadline(); ok {
		left := time.Until(deadline) - 2*time.Second
		if left < time.Second {
			return nil
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, left)
		defer cancel()
	}
	return s.writableLayer(ctx, id)
}
