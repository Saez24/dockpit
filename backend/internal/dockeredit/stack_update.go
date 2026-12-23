package dockeredit

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// Limits of the stack update preview (container-update spec §9).
const (
	// MaxStackUpdatePreviewBody bounds the request body.
	MaxStackUpdatePreviewBody = 4096
	// StackUpdatePreviewBudget bounds one preview, registry queries
	// included. The HTTP routes extend their write deadline beyond it.
	StackUpdatePreviewBudget = 90 * time.Second
	// stackUpdateQueryBudget bounds the serial registry queries.
	stackUpdateQueryBudget = 60 * time.Second
)

// StackUpdateRef is one selected reference with the digest the client saw.
type StackUpdateRef struct {
	Ref          string `json:"ref"`
	RemoteDigest string `json:"remoteDigest"`
}

// StackUpdatePreviewRequest is the stack update preview body.
type StackUpdatePreviewRequest struct {
	Updates     []StackUpdateRef `json:"updates"`
	WaitSeconds int              `json:"waitSeconds"`
	KeepBackup  bool             `json:"keepBackup"`
	// skipSizes: an apply judges warnings only and leaves the time to them.
	skipSizes bool
}

// StackUpdateInfo is one moved tag of the preview response.
type StackUpdateInfo struct {
	Ref          string    `json:"ref"`
	TagImageID   string    `json:"tagImageId"`
	NewImageID   string    `json:"newImageId"`
	RemoteDigest string    `json:"remoteDigest"`
	SharedTag    SharedTag `json:"sharedTag"`
}

// stackTagPlan is one tag move of the plan; it enters the plan digest (CU-7).
type stackTagPlan struct {
	Ref          string `json:"ref"`
	OldID        string `json:"oldId"` // T
	NewID        string `json:"newId"` // N
	RemoteDigest string `json:"remoteDigest"`
}

// taggedCanonical is the normalised reference with tag that raw stands for,
// as the update check writes it: "nginx", "nginx:latest" and
// "docker.io/library/nginx:latest" are one. Image IDs and digest references
// have none.
func taggedCanonical(raw string) (string, bool) {
	if reImageID.MatchString(raw) || strings.Contains(raw, "@") {
		return "", false
	}
	if !strings.Contains(raw[strings.LastIndexByte(raw, '/')+1:], ":") {
		raw += ":latest"
	}
	p, code := ParsePullRef(raw)
	if code != "" || p.PinnedByDigest {
		return "", false
	}
	return p.Canonical, true
}

// DecodeStackUpdatePreview reads a stack update preview body strictly: 1 to
// 16 distinct canonical references with a digest each.
func DecodeStackUpdatePreview(r io.Reader) (*StackUpdatePreviewRequest, error) {
	var p StackUpdatePreviewRequest
	if err := decodeStrict(r, MaxStackUpdatePreviewBody, &p); err != nil {
		return nil, err
	}
	if len(p.Updates) == 0 || len(p.Updates) > maxStackJobTags {
		return nil, fmt.Errorf("%w: updates", ErrSpec)
	}
	seen := map[string]bool{}
	for _, u := range p.Updates {
		if c, ok := taggedCanonical(u.Ref); !ok || c != u.Ref || seen[u.Ref] {
			return nil, fmt.Errorf("%w: updates.ref", ErrSpec)
		}
		if !reImageID.MatchString(u.RemoteDigest) {
			return nil, fmt.Errorf("%w: updates.remoteDigest", ErrSpec)
		}
		seen[u.Ref] = true
	}
	return &p, nil
}

func outOfSync(err error) *Error { return stackErr(ErrCodeStackOutOfSync, err, nil) }

// deployedStack is the deployed state of a stack, read under the stack mutex.
type deployedStack struct {
	meta  *stackMetadata
	yaml  []byte // deployed.yaml, matching meta.DeployedRevision
	draft []byte // only to decide which env values a preview hides (A-1)
}

// loadDeployed reads deployed.yaml with its metadata; never the draft. The
// stack mutex is held by the caller.
func (s *Service) loadDeployed(st *stackStore, name string) (*deployedStack, error) {
	root, err := st.open(name)
	if err != nil {
		return nil, stackOpenError(err)
	}
	defer root.Close()
	meta, draft, err := st.load(root, name)
	s.observeStack(name, err)
	if err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	if meta.DeployedRevision == "" {
		return nil, outOfSync(errors.New("stack was never deployed"))
	}
	yaml, err := readStackFile(root, stackDeployedFile, maxStackYAML)
	if err != nil || stackRevision(yaml) != meta.DeployedRevision {
		return nil, editErr(ErrCodeStackStorage, errors.Join(errors.New("deployed.yaml does not carry the deployed revision"), err))
	}
	return &deployedStack{meta: meta, yaml: yaml, draft: draft}, nil
}

// stackUpdateBase is the base plan: the deployed stack as it runs.
type stackUpdateBase struct {
	def     *StackDefinition
	info    EngineInfo
	rev     string
	checked *stackChecked
	plan    *stackPlan
	pinned  map[string]string // service to deployed image ID
}

// deployedDefinition parses deployed.yaml into the selected services of the
// deployment and resolves them against deployedProjectDirectory, never the
// field of the draft (A-3). No lock and, for apply, no parse slot is needed
// beyond parse.
func (s *Service) deployedDefinition(ctx context.Context, user, name string, dep *deployedStack,
	parse func() (*StackDefinition, []StackFinding, error), ev *AuditEvent) (*stackResolution, error) {
	def, findings, err := parse()
	if err != nil {
		return nil, err
	}
	if def == nil || def.Name != name {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: findings})
	}
	selected, finding := chooseStackProfiles(def, dep.meta.DeployedProfiles)
	if finding != nil || len(selected.Services) == 0 {
		return nil, outOfSync(errors.New("deployed profiles no longer fit the definition"))
	}
	resolved, err := s.resolveStack(ctx, user, dep.meta.DeployedProjectDirectory, selected, ev)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(resolved.findings) != 0 {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: resolved.findings})
	}
	return resolved, nil
}

// stackBase builds the base plan of spec §9: every reference stands for the
// deployed image ID of its service. Anything but unchanged and start, or a
// network or volume to create, means the stack differs from what is deployed
// (stack_out_of_sync), so an update never rolls out a changed environment.
func (s *Service) stackBase(ctx context.Context, user string, selected *StackDefinition, dep *deployedStack) (*stackUpdateBase, error) {
	b := &stackUpdateBase{def: selected, rev: dep.meta.DeployedRevision, pinned: map[string]string{}}
	for _, name := range selected.Order {
		i := slices.IndexFunc(dep.meta.DeployedServices, func(d deployedStackService) bool { return d.Service == name })
		if i < 0 {
			return nil, outOfSync(fmt.Errorf("service %s was not deployed", name))
		}
		b.pinned[name] = dep.meta.DeployedServices[i].ImageID
	}
	var err error
	if b.info, err = s.stackEngineInfo(ctx); err != nil {
		return nil, err
	}
	if b.checked, err = s.checkStack(ctx, user, selected, b.info, false, dep.meta.Adopted, b.pinned, false); err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(b.checked.missing) != 0 {
		return nil, outOfSync(errors.New("a deployed image is gone"))
	}
	if b.checked.failCode != "" {
		return nil, stackErr(b.checked.failCode, nil, &StackFailure{Findings: b.checked.findings})
	}
	if b.plan, _, err = planStack(selected, b.rev, b.checked); err != nil {
		return nil, err
	}
	b.plan.ProjectDirectory = dep.meta.DeployedProjectDirectory
	for _, sp := range b.plan.Services {
		if sp.Action != StackActionUnchanged && sp.Action != StackActionStart {
			return nil, outOfSync(fmt.Errorf("service %s would be %s", sp.Service, sp.Action))
		}
	}
	if slices.ContainsFunc(b.plan.Networks, func(n stackNetworkPlan) bool { return n.Create }) ||
		slices.ContainsFunc(b.plan.Volumes, func(v stackVolumeDigest) bool { return !v.Exists }) {
		return nil, outOfSync(errors.New("a network or volume is missing"))
	}
	return b, nil
}

// servicesOf are the services of the base plan whose reference is ref.
func (b *stackUpdateBase) servicesOf(ref string) []*stackServicePlan {
	var out []*stackServicePlan
	for i := range b.plan.Services {
		if c, ok := taggedCanonical(b.plan.Services[i].Image); ok && c == ref {
			out = append(out, &b.plan.Services[i])
		}
	}
	return out
}

// stackUpdateTarget is the target plan with what the response shows of it.
type stackUpdateTarget struct {
	plan    *stackPlan
	checked *stackChecked
	images  map[string]imageCheck // replaced service to §7.4 outcome
}

// stackTarget resolves every selected reference to the local image of its
// digest and builds the target plan (spec §9): services of a reference are
// replaced together, everything else stays. A stopped service that is not
// replaced is not started.
func (s *Service) stackTarget(ctx context.Context, user string, b *stackUpdateBase, dep *deployedStack, updates []StackUpdateRef) (*stackUpdateTarget, error) {
	v, err := s.Engine.Version(ctx)
	if err != nil {
		return nil, editErr(ErrCodeDockerUnavailable, err)
	}
	pinned := maps.Clone(b.pinned)
	replaced := map[string]bool{}
	images := map[string]*ImageConfig{} // replaced service to new image
	var tags []stackTagPlan
	for _, u := range slices.SortedFunc(slices.Values(updates), func(a, b StackUpdateRef) int { return strings.Compare(a.Ref, b.Ref) }) {
		services := b.servicesOf(u.Ref)
		if len(services) == 0 {
			return nil, editErr(ErrCodeInvalid, errors.New("no service uses the reference"))
		}
		p, ok := parseTagRef(u.Ref)
		if !ok {
			return nil, editErr(ErrCodeInvalid, errors.New("reference without tag"))
		}
		missing := func(ref string) error {
			return stackErr(ErrCodeImageMissing, nil, &StackFailure{
				MissingImages: []StackMissingImage{{Service: services[0].Service, Ref: ref}},
			})
		}
		tag, err := s.tagTarget(ctx, u.Ref)
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, err)
		}
		if tag == "" {
			return nil, missing(u.Ref)
		}
		pullRef := p.FromImage + "@" + u.RemoteDigest
		img, failure := s.inspectLocalImage(ctx, pullRef)
		if failure != nil {
			if failure.Code == ErrCodeImageMissing {
				return nil, missing(pullRef)
			}
			return nil, failure
		}
		if v.OS == "" || v.Arch == "" || img.OS != v.OS || img.Architecture != v.Arch {
			return nil, editErr(ErrCodeUpdateUnsupported, fmt.Errorf("image platform %s/%s", img.OS, img.Architecture))
		}
		moved := false
		for _, sp := range services {
			if sp.ImageID != img.ID {
				pinned[sp.Service], images[sp.Service] = img.ID, img
				replaced[sp.Service], moved = true, true
			}
		}
		if moved {
			tags = append(tags, stackTagPlan{Ref: u.Ref, OldID: tag, NewID: img.ID, RemoteDigest: u.RemoteDigest})
		}
	}
	if len(tags) == 0 {
		return nil, editErr(ErrCodeNoUpdate, nil)
	}
	// §7.4 per replaced service: the image it runs against the new one.
	t := &stackUpdateTarget{images: map[string]imageCheck{}}
	var policy stackChecked // collects and bounds the findings
	for i := range b.plan.Services {
		sp := &b.plan.Services[i]
		if !replaced[sp.Service] {
			continue
		}
		old, failure := s.inspectLocalImage(ctx, sp.ImageID)
		if failure != nil {
			return nil, failure
		}
		res := checkNewImage(old, images[sp.Service], sp.Spec, policyOrNone(s.Policy))
		policy.fail(ErrCodePolicy, serviceFindings(sp.Service, sp.Spec, res.violations)...)
		t.images[sp.Service] = res
	}
	if len(policy.findings) != 0 {
		return nil, stackErr(ErrCodePolicy, nil, &StackFailure{Findings: policy.findings})
	}
	if t.checked, err = s.checkStack(ctx, user, b.def, b.info, false, dep.meta.Adopted, pinned, false); err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if len(t.checked.missing) != 0 {
		return nil, editErr(ErrCodeConflict, errors.New("image vanished during the check"))
	}
	if t.checked.failCode != "" {
		return nil, stackErr(t.checked.failCode, nil, &StackFailure{Findings: t.checked.findings})
	}
	if t.plan, _, err = planStack(b.def, b.rev, t.checked); err != nil {
		return nil, err
	}
	for i := range t.plan.Services {
		sp := &t.plan.Services[i]
		switch {
		case replaced[sp.Service] && sp.Action == StackActionReplace && sp.ImageID == pinned[sp.Service]:
		case !replaced[sp.Service] && (sp.Action == StackActionUnchanged || sp.Action == StackActionStart):
			sp.Action = StackActionUnchanged
		default:
			return nil, editErr(ErrCodeConflict, fmt.Errorf("service %s changed during the check", sp.Service))
		}
	}
	t.plan.Tags, t.plan.images = tags, t.images
	t.plan.ProjectDirectory = dep.meta.DeployedProjectDirectory
	return t, nil
}

// PreviewStackUpdate checks whether the selected references of a deployed
// stack can be updated to the images the registry names now and returns the
// plan with a nonce of kind stack_update (container-update spec §9). It
// changes nothing and never reads the draft.
func (s *Service) PreviewStackUpdate(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackUpdatePreviewRequest) (*StackPreviewResult, error) {
	return s.PreviewStackUpdateAudited(ctx, user, grant, name, req, nil)
}

// PreviewStackUpdateAudited is [Service.PreviewStackUpdate]; ev (may be nil)
// receives the env file counts.
func (s *Service) PreviewStackUpdateAudited(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackUpdatePreviewRequest, ev *AuditEvent) (*StackPreviewResult, error) {
	result, err := s.previewStackUpdate(ctx, user, grant, name, req, ev)
	return result, stackEditErr(err)
}

func (s *Service) previewStackUpdate(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackUpdatePreviewRequest, ev *AuditEvent) (*StackPreviewResult, error) {
	if !s.StackAvailable() {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	if req == nil || !ValidStackName(name) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	// Before any Docker or registry call.
	releaseGate, err := s.updateGate.acquire(user, s.now())
	if err != nil {
		return nil, editErr(ErrCodeRateLimited, err)
	}
	defer releaseGate()
	if req.WaitSeconds < 10 || req.WaitSeconds > 120 {
		return nil, stackErr(ErrCodeInvalid, nil, &StackFailure{Findings: []StackFinding{{Code: CodeInvalidValue, Path: "request"}}})
	}
	if s.Updates == nil {
		return nil, editErr(ErrCodeCheckDisabled, nil)
	}
	if s.stateBroken() {
		return nil, editErr(ErrCodeBusy, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, StackUpdatePreviewBudget)
	defer cancel()

	s.stacks.mu.Lock()
	dep, err := s.loadDeployed(s.stacks, name)
	s.stacks.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if ev != nil {
		ev.ProjectDirectory = dep.meta.DeployedProjectDirectory
	}
	resolved, err := s.deployedDefinition(ctx, user, name, dep, func() (*StackDefinition, []StackFinding, error) {
		return s.parseStackDraft(ctx, dep.yaml, name)
	}, ev)
	if err != nil {
		return nil, err
	}
	hidden, err := s.stackHiddenEnv(ctx, name, resolved.def, dep.draft)
	if err != nil {
		return nil, err
	}
	b, err := s.stackBase(ctx, user, resolved.def, dep)
	if err != nil {
		return nil, err
	}
	unverified, err := s.stackCandidates(ctx, b, req.Updates)
	if err != nil {
		return nil, err
	}
	// CU-6: always a fresh query; the request is only an expectation.
	qctx, qcancel := context.WithTimeout(ctx, stackUpdateQueryBudget)
	defer qcancel()
	for _, u := range req.Updates {
		digest, code := s.Updates.QueryDigest(qctx, u.Ref)
		if code != "" {
			return nil, stackErr(ErrCodeCheckStale, nil, &StackFailure{CheckCode: code})
		}
		if digest != u.RemoteDigest {
			return nil, editErr(ErrCodeConflict, errors.New("registry digest differs from the expected one"))
		}
	}
	t, err := s.stackTarget(ctx, user, b, dep, req.Updates)
	if err != nil {
		return nil, err
	}
	result, err := s.judgeStackUpdate(ctx, user, name, b, t, unverified, req, ev)
	if err != nil {
		return nil, err
	}
	resolved.addTo(result)
	hidden.redact(result)
	forward, rollback := stackBudget(t.plan, req.WaitSeconds)
	result.EstimatedSeconds, result.BudgetSeconds = forward, StackJobBudgetSeconds
	if forward > StackJobBudgetSeconds || rollback > StackRollbackBudgetSeconds {
		return nil, stackErr(ErrCodeStackBudget, nil, &StackFailure{EstimatedSeconds: forward, BudgetSeconds: StackJobBudgetSeconds})
	}
	t.plan.Warnings = stackWarningKeys(result)
	digest, err := t.plan.digest()
	if err != nil {
		return nil, editErr(ErrCodeInternal, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, stackContextErr(ctx, err)
	}
	nonce, expiry, err := s.Nonces.Issue(&Plan{
		Kind: KindStackUpdate, User: user, GrantHash: grant, ContainerID: name, Name: name, Revision: b.rev,
		// The stored plan carries no env values: apply rebuilds it.
		PlanHash: digest, KeepBackup: req.KeepBackup, WaitSeconds: req.WaitSeconds,
		Stack: &stackPlan{Stack: t.plan.Stack, Revision: t.plan.Revision, Tags: t.plan.Tags, Warnings: t.plan.Warnings},
	}, s.now())
	if err != nil {
		return nil, editErr(ErrCodeTooManyNonces, err)
	}
	result.ConfirmNonce, result.ExpiresAt = nonce, expiry
	return result, nil
}

// stackCandidates requires per reference one service with status
// update_available (spec §9). No registry is asked. It returns the services
// whose running image has no proof of origin.
func (s *Service) stackCandidates(ctx context.Context, b *stackUpdateBase, updates []StackUpdateRef) (map[string]bool, error) {
	unverified := map[string]bool{}
	for _, u := range updates {
		services := b.servicesOf(u.Ref)
		if len(services) == 0 {
			return nil, editErr(ErrCodeInvalid, errors.New("no service uses the reference"))
		}
		available, current, status := false, false, ""
		for _, sp := range services {
			c, err := s.Updates.UpdateCandidate(ctx, sp.OldID)
			if err != nil {
				return nil, editErr(ErrCodeDockerUnavailable, err)
			}
			if c.OriginUnverified {
				unverified[sp.Service] = true
			}
			switch {
			case !c.Enabled:
				return nil, editErr(ErrCodeCheckDisabled, nil)
			case c.Canonical != u.Ref:
				// The container runs another reference than the YAML names.
			case c.Status == UpdateStatusAvailable:
				available = true
			case c.Status == UpdateStatusCurrent:
				current = true
			default:
				status = c.Status
			}
		}
		switch {
		case available:
		case current:
			return nil, editErr(ErrCodeNoUpdate, nil)
		case status == "":
			return nil, outOfSync(errors.New("containers run other references than deployed"))
		default:
			return nil, stackErr(ErrCodeUpdateUnsupported, nil, &StackFailure{Status: status})
		}
	}
	return unverified, nil
}

// stackOrigins returns the services of updates whose running image has no
// proof of origin. Unlike [Service.stackCandidates] it judges nothing else: an
// apply does not depend on the latest check.
func (s *Service) stackOrigins(ctx context.Context, b *stackUpdateBase, updates []StackUpdateRef) (map[string]bool, error) {
	if s.Updates == nil {
		return nil, editErr(ErrCodeCheckDisabled, nil)
	}
	unverified := map[string]bool{}
	for _, u := range updates {
		for _, sp := range b.servicesOf(u.Ref) {
			c, err := s.Updates.UpdateCandidate(ctx, sp.OldID)
			if err != nil {
				return nil, editErr(ErrCodeDockerUnavailable, err)
			}
			if c.OriginUnverified {
				unverified[sp.Service] = true
			}
		}
	}
	return unverified, nil
}

// stackUpdateResult is the preview response: that of a deployment plus the
// moved tags, the image changes and the update warnings.
func (s *Service) stackUpdateResult(ctx context.Context, user string, b *stackUpdateBase, t *stackUpdateTarget, shared map[string]SharedTag, req *StackUpdatePreviewRequest) *StackPreviewResult {
	r := s.stackPreviewResult(ctx, user, b.def, t.plan, t.checked, &StackPreviewRequest{
		Revision: b.rev, WaitSeconds: req.WaitSeconds, KeepBackup: req.KeepBackup, skipSizes: req.skipSizes,
	})
	for i := range r.Services {
		sv := &r.Services[i]
		// The update moves the tag on purpose.
		sv.Warnings = slices.DeleteFunc(sv.Warnings, func(w string) bool { return w == WarnImageTagMoved })
		if c, ok := t.images[sv.Service]; ok {
			changes := c.changes
			sv.ImageChanges = &changes
			sv.Warnings = append(sv.Warnings, c.warnings...)
		}
	}
	r.Updates = []StackUpdateInfo{}
	for _, tag := range t.plan.Tags {
		r.Updates = append(r.Updates, StackUpdateInfo{
			Ref: tag.Ref, TagImageID: tag.OldID, NewImageID: tag.NewID, RemoteDigest: tag.RemoteDigest, SharedTag: shared[tag.Ref],
		})
		if st := shared[tag.Ref]; len(st.Containers)+len(st.Stacks) > 0 && !slices.Contains(r.Warnings, WarnSharedTag) {
			r.Warnings = append(r.Warnings, WarnSharedTag)
		}
		// T is neither the new image nor one a service of the stack runs.
		runs := slices.ContainsFunc(b.servicesOf(tag.Ref), func(sp *stackServicePlan) bool { return sp.ImageID == tag.OldID })
		if !runs && tag.OldID != tag.NewID && !slices.Contains(r.Warnings, WarnTagPointsElsewhere) {
			r.Warnings = append(r.Warnings, WarnTagPointsElsewhere)
		}
	}
	return r
}

// judgeStackUpdate builds the preview of a stack update with every warning.
// Preview and apply judge with it.
func (s *Service) judgeStackUpdate(ctx context.Context, user, name string, b *stackUpdateBase, t *stackUpdateTarget,
	unverified map[string]bool, req *StackUpdatePreviewRequest, ev *AuditEvent) (*StackPreviewResult, error) {
	shared := map[string]SharedTag{}
	for _, tag := range t.plan.Tags {
		containers, stacks, err := s.Updates.SharedRef(ctx, tag.Ref, "")
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, err)
		}
		stacks = slices.DeleteFunc(slices.Clone(stacks), func(n string) bool { return n == name })
		shared[tag.Ref] = SharedTag{Containers: append([]string{}, containers...), Stacks: append([]string{}, stacks...)}
	}
	result := s.stackUpdateResult(ctx, user, b, t, shared, req)
	for i := range result.Services {
		if sv := &result.Services[i]; unverified[sv.Service] {
			sv.Warnings = append(sv.Warnings, WarnOriginUnverified)
		}
	}
	s.stackLayerWarnings(ctx, result, ev)
	return result, nil
}

// stackLayerWarnings warns for every replaced service whose container has
// changes of its own.
func (s *Service) stackLayerWarnings(ctx context.Context, result *StackPreviewResult, ev *AuditEvent) {
	var replaced []*StackServicePreview
	var ids []string
	for i := range result.Services {
		if sv := &result.Services[i]; sv.Action == StackActionReplace && sv.Impact != nil {
			replaced, ids = append(replaced, sv), append(ids, sv.OldID)
		}
	}
	var warned []*LayerChanges
	total := 0
	for i, layer := range MeasureLayers(ctx, s.Engine, ids) {
		if !layer.Warns() {
			continue
		}
		replaced[i].Warnings = append(replaced[i].Warnings, WarnWritableLayer)
		replaced[i].Impact.Changes = layer
		warned, total = append(warned, layer), total+layer.Total
	}
	CapLayerPaths(warned)
	if ev != nil {
		ev.ChangedFiles = total
	}
}

// stackWarningKeys lists the warnings of a preview as "service:code".
func stackWarningKeys(r *StackPreviewResult) []string {
	keys := []string{}
	for _, w := range r.Warnings {
		keys = append(keys, ":"+w)
	}
	for _, sv := range r.Services {
		for _, w := range sv.Warnings {
			keys = append(keys, sv.Service+":"+w)
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// warningCodes are the codes of the keys of [stackWarningKeys].
func warningCodes(keys []string) []string {
	var out []string
	for _, k := range keys {
		out = append(out, k[strings.LastIndexByte(k, ':')+1:])
	}
	return out
}

// ApplyStackUpdate starts the update prepared by
// [Service.PreviewStackUpdate]. The plan is rebuilt from deployed.yaml and
// fresh Docker state and must hash to the previewed one. No registry is
// asked. ev is the apply_start audit event of the caller.
func (s *Service) ApplyStackUpdate(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *UpdateApplyRequest, ev *AuditEvent) (string, error) {
	if req == nil {
		return "", editErr(ErrCodeInvalid, nil)
	}
	confirm := func(plan *Plan) error {
		if e := requireAck(warningCodes(plan.Stack.Warnings), req.Acknowledged); e != nil {
			return e
		}
		return nil
	}
	jobID, err := s.applyStackJob(ctx, user, grant, name, req.ConfirmNonce, confirm, ev, KindStackUpdate, s.prepareStackUpdate)
	return jobID, stackEditErr(err)
}

// prepareStackUpdate is the apply check of a stack update with the job lock
// held. Env files are read without the stack mutex; under it the stored state
// is compared again (A-3) and held until the journal.
func (s *Service) prepareStackUpdate(ctx context.Context, user, name string, nonce *Plan, parse func([]byte, string) (*StackDefinition, []StackFinding), release func(), ev *AuditEvent) (*stackJob, error) {
	s.jobs.mu.Lock()
	blocked := s.jobs.open > 0 || s.jobs.broken
	s.jobs.mu.Unlock()
	if blocked {
		return nil, editErr(ErrCodeBusy, errors.New("open journal entries pending recovery"))
	}
	if nonce.Stack == nil || !nonce.Stack.update() {
		return nil, editErr(ErrCodeDenied, errors.New("nonce without update plan"))
	}
	st := s.stacks
	st.mu.Lock()
	dep, err := s.loadDeployed(st, name)
	var snap *stackDraftSnapshot
	if err == nil {
		snap, err = s.readStackSnapshot(st, name)
	}
	st.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if dep.meta.DeployedRevision != nonce.Revision {
		return nil, editErr(ErrCodeStackRevision, nil)
	}
	ev.DeployedRevision, ev.ProjectDirectory = dep.meta.DeployedRevision, dep.meta.DeployedProjectDirectory
	resolved, err := s.deployedDefinition(ctx, user, name, dep, func() (*StackDefinition, []StackFinding, error) {
		def, findings := parse(dep.yaml, name)
		release() // the parse slot is free again (SA-8.1)
		return def, findings, nil
	}, ev)
	if err != nil {
		return nil, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := s.recheckStackSnapshot(st, name, snap)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b, err := s.stackBase(ctx, user, resolved.def, dep)
	if err != nil {
		return nil, err
	}
	var updates []StackUpdateRef
	for _, tag := range nonce.Stack.Tags {
		updates = append(updates, StackUpdateRef{Ref: tag.Ref, RemoteDigest: tag.RemoteDigest})
	}
	t, err := s.stackTarget(ctx, user, b, dep, updates)
	if hasErrCode(err, ErrCodeNoUpdate) {
		return nil, editErr(ErrCodeConflict, errors.New("stack has no update any more"))
	}
	if err != nil {
		return nil, err
	}
	// R-4: measure again; a warning the preview did not show is a change.
	unverified, err := s.stackOrigins(ctx, b, updates)
	if err != nil {
		return nil, err
	}
	result, err := s.judgeStackUpdate(ctx, user, name, b, t, unverified, &StackUpdatePreviewRequest{
		WaitSeconds: nonce.WaitSeconds, KeepBackup: nonce.KeepBackup, skipSizes: true,
	}, ev)
	if err != nil {
		return nil, err
	}
	if newWarning(nonce.Stack.Warnings, stackWarningKeys(result)) {
		return nil, editErr(ErrCodeConflict, errors.New("new warning since preview"))
	}
	t.plan.Warnings = nonce.Stack.Warnings
	digest, err := t.plan.digest()
	if err != nil {
		return nil, editErr(ErrCodeInternal, err)
	}
	if digest != nonce.PlanHash {
		return nil, editErr(ErrCodeConflict, errors.New("stack update plan changed since preview"))
	}
	if forward, rollback := stackBudget(t.plan, nonce.WaitSeconds); forward > StackJobBudgetSeconds || rollback > StackRollbackBudgetSeconds {
		return nil, stackErr(ErrCodeStackBudget, nil, &StackFailure{EstimatedSeconds: forward, BudgetSeconds: StackJobBudgetSeconds})
	}
	if err := ctx.Err(); err != nil {
		return nil, stackContextErr(ctx, err)
	}
	return s.startStackJob(ctx, &stackStart{
		user: user, name: name, kind: KindStackUpdate, nonce: nonce, plan: t.plan, checked: t.checked, def: b.def, info: b.info,
		root: root, dev: snap.dev, ino: snap.ino, ev: ev,
	})
}
