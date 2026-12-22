package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Removing a deployed stack (docs/specs/stack-remove.md). This file holds the
// inventory, the plan and the preview; stack_remove_job.go runs it.

// KindStackRemove is the nonce, journal, job and audit kind of a removal.
const KindStackRemove = "stack_remove"

// MaxStackRemoveBody is the body limit of the removal preview.
const MaxStackRemoveBody = 1 << 10

// Limits of one removal (spec §3).
const (
	maxStackRemoveContainers = 48
	maxStackRemoveNetworks   = 8
	maxStackRemoveVolumes    = 32
	maxStackWorkingDir       = 256
)

// Container classes of a removal (spec §3).
const (
	StackClassBackup    = "backup"
	StackClassDockpit   = "dockpit"
	StackClassAdopted   = "adopted"
	StackClassRecreated = "recreated"
	StackClassUnrelated = "unrelated"
)

// Reasons a network or volume stays (spec §4).
const (
	StackKeepChosen     = "keep"
	StackKeepExternal   = "external"
	StackKeepInUse      = "in_use"
	StackKeepNotOwned   = "not_owned"
	StackKeepUnreadable = "definition_unreadable"
)

// Warnings of the removal and discard previews (spec §4, §8).
const (
	WarnRecreatedContainers       = "recreated_containers"
	WarnUnrelatedContainers       = "unrelated_containers"
	WarnAnonymousVolumesOrphaned  = "anonymous_volumes_orphaned"
	WarnNetworkNamespace          = "network_namespace_dependents"
	WarnDraftDiffersDeployed      = "draft_differs_deployed"
	WarnVolumesDataLoss           = "volumes_data_loss"
	WarnImportedVolumesBlockName  = "imported_volumes_block_name"
	WarnReferencesUnchecked       = "references_unchecked"
	WarnContainerDataLost         = "container_data_lost"
	stackContainerStateOther      = "other"
	stackRemoveCallBudgetSeconds  = 45
	stackRemoveResourceBudgetSecs = 30
)

// StackRemoveWarnings returns the warnings of the removal preview.
func StackRemoveWarnings() []string {
	return []string{WarnRecreatedContainers, WarnUnrelatedContainers, WarnAnonymousVolumesOrphaned, WarnNetworkNamespace,
		WarnDraftDiffersDeployed, WarnVolumesDataLoss, WarnImportedVolumesBlockName, WarnReferencesUnchecked, WarnContainerDataLost}
}

// StackRemoveClasses returns the container classes of the removal preview.
func StackRemoveClasses() []string {
	return []string{StackClassBackup, StackClassDockpit, StackClassAdopted, StackClassRecreated, StackClassUnrelated}
}

// StackRemoveReasons returns the reasons of a kept network or volume.
func StackRemoveReasons() []string {
	return []string{StackKeepChosen, StackKeepExternal, StackKeepInUse, StackKeepNotOwned, StackKeepUnreadable}
}

// StackRemoveStates returns the container states of the removal preview.
func StackRemoveStates() []string {
	return []string{"created", "running", "paused", "restarting", "removing", "exited", "dead", stackContainerStateOther}
}

// StackRemovePreviewRequest is the body of the removal preview.
type StackRemovePreviewRequest struct {
	DeleteVolumes bool `json:"deleteVolumes"`
}

// DecodeStackRemovePreview strictly reads {"deleteVolumes": bool}.
func DecodeStackRemovePreview(r io.Reader) (*StackRemovePreviewRequest, error) {
	var wire struct {
		DeleteVolumes *bool `json:"deleteVolumes"`
	}
	if err := decodeStrict(r, MaxStackRemoveBody, &wire); err != nil {
		return nil, err
	}
	if wire.DeleteVolumes == nil {
		return nil, ErrSpec
	}
	return &StackRemovePreviewRequest{DeleteVolumes: *wire.DeleteVolumes}, nil
}

// StackRemoveContainer is one container of the removal preview. Image and
// WorkingDir are set for class recreated only.
type StackRemoveContainer struct {
	Service     string `json:"service"`
	Name        string `json:"name"`
	Class       string `json:"class"`
	State       string `json:"state"`
	StopTimeout int    `json:"stopTimeout"`
	Image       string `json:"image,omitempty"`
	WorkingDir  string `json:"workingDir,omitempty"`
}

// StackRemoveResource is one network or volume of the removal preview.
type StackRemoveResource struct {
	Name   string `json:"name"`
	Remove bool   `json:"remove"`
	Reason string `json:"reason"`
}

// StackRemovePreview is the answer of docker.stack.remove.preview.
type StackRemovePreview struct {
	Name             string                 `json:"name"`
	DeleteVolumes    bool                   `json:"deleteVolumes"`
	Containers       []StackRemoveContainer `json:"containers"`
	Networks         []StackRemoveResource  `json:"networks"`
	Volumes          []StackRemoveResource  `json:"volumes"`
	Warnings         []string               `json:"warnings"`
	UncheckedStacks  []string               `json:"uncheckedStacks,omitempty"`
	Calls            []string               `json:"calls"`
	EstimatedSeconds int                    `json:"estimatedSeconds"`
	ConfirmNonce     string                 `json:"confirmNonce"`
	ExpiresAt        time.Time              `json:"expiresAt"`
}

// removeContainer is one planned container. Only id, name, class, state and
// stop timeout identify it in the plan digest.
type removeContainer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Service     string `json:"service"`
	Class       string `json:"class"`
	State       string `json:"state"`
	StopTimeout int    `json:"stopTimeout"`
	image       string
	workingDir  string
}

func (c *removeContainer) active() bool { return c.State == "running" || c.State == "restarting" }

type removeResource struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Remove      bool   `json:"remove"`
	Reason      string `json:"reason"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// stackRemovePlan is one removal as computed from fresh state. Containers
// are in stop order; Unrelated stay and are only shown.
type stackRemovePlan struct {
	Name             string            `json:"name"`
	DeleteVolumes    bool              `json:"deleteVolumes"`
	DraftRevision    string            `json:"draftRevision"`
	DeployedRevision string            `json:"deployedRevision"`
	Containers       []removeContainer `json:"containers"`
	Networks         []removeResource  `json:"networks"`
	Volumes          []removeResource  `json:"volumes"`
	Unchecked        []string          `json:"unchecked"`
	unrelated        []removeContainer
	warnings         []string
	dev, ino         uint64
}

// digest binds deleteVolumes, both revisions and every object (spec §2).
// running and restarting count as the same state: a container in a restart
// loop changes between them on its own and must stay removable.
func (p *stackRemovePlan) digest() ([sha256.Size]byte, error) {
	c := *p
	c.Containers = slices.Clone(p.Containers)
	for i := range c.Containers {
		if c.Containers[i].State == "restarting" {
			c.Containers[i].State = "running"
		}
	}
	slices.SortFunc(c.Containers, func(a, b removeContainer) int { return strings.Compare(a.ID, b.ID) })
	data, err := json.Marshal(c)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(data), nil
}

func (p *stackRemovePlan) removals(list []removeResource) int {
	n := 0
	for _, r := range list {
		if r.Remove {
			n++
		}
	}
	return n
}

func (p *stackRemovePlan) estimatedSeconds() int {
	sum := 0
	for _, c := range p.Containers {
		sum += c.StopTimeout + stackRemoveCallBudgetSeconds
	}
	return sum + stackRemoveResourceBudgetSecs*(p.removals(p.Networks)+p.removals(p.Volumes))
}

// calls lists the Docker writes of the plan in the order of the job, each
// built by the function that also sends it (RM-3).
func (p *stackRemovePlan) calls() ([]string, error) {
	out := []string{}
	add := func(line string, err error) error {
		out = append(out, line)
		return err
	}
	for _, c := range p.Containers {
		if c.active() {
			if err := add(callLine(stopCall(c.ID, c.StopTimeout))); err != nil {
				return nil, err
			}
		}
	}
	for _, c := range p.Containers {
		if err := add(RemoveCallLine(c.ID)); err != nil {
			return nil, err
		}
	}
	for _, n := range p.Networks {
		if n.Remove {
			if err := add(callLine(networkRemoveCall(n.ID))); err != nil {
				return nil, err
			}
		}
	}
	for _, v := range p.Volumes {
		if v.Remove {
			if err := add(callLine(volumeRemoveCall(v.Name))); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// PreviewStackRemove plans the removal of a stack and stores it under a
// nonce bound to user, grant, name and plan digest (spec §2, §4). There is
// deliberately no policy check: a stack must stay removable.
func (s *Service) PreviewStackRemove(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackRemovePreviewRequest) (*StackRemovePreview, error) {
	result, err := s.previewStackRemove(ctx, user, grant, name, req)
	return result, stackEditErr(err)
}

func (s *Service) previewStackRemove(ctx context.Context, user string, grant [sha256.Size]byte, name string, req *StackRemovePreviewRequest) (*StackRemovePreview, error) {
	if !s.StackAvailable() || s.StackAcquire == nil || s.store() == nil {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	if req == nil || !ValidStackName(name) || !reActor.MatchString(user) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	ctx, done, err := s.beginStackCheck(ctx, user)
	if err != nil {
		return nil, err
	}
	defer done()
	if s.journalsOpen() {
		return nil, editErr(ErrCodeBusy, errors.New("open journal entries pending"))
	}
	parse, release, ok := s.StackAcquire(ctx)
	if !ok {
		return nil, editErr(ErrCodeRateLimited, nil)
	}
	defer release()
	plan, err := s.planStackRemove(ctx, name, req.DeleteVolumes, parse)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	estimated := plan.estimatedSeconds()
	if estimated > StackJobBudgetSeconds {
		return nil, stackErr(ErrCodeStackBudget, nil, &StackFailure{EstimatedSeconds: estimated, BudgetSeconds: StackJobBudgetSeconds})
	}
	calls, err := plan.calls()
	if err != nil {
		return nil, editErr(ErrCodeInternal, err)
	}
	digest, err := plan.digest()
	if err != nil {
		return nil, editErr(ErrCodeInternal, err)
	}
	nonce, expiry, err := s.Nonces.Issue(&Plan{
		Kind: KindStackRemove, User: user, GrantHash: grant, Name: name, ContainerID: name,
		Revision: plan.DraftRevision, PlanHash: digest, Removal: &removeRequest{deleteVolumes: req.DeleteVolumes},
	}, s.now())
	if err != nil {
		return nil, editErr(ErrCodeTooManyNonces, err)
	}
	result := &StackRemovePreview{
		Name: name, DeleteVolumes: req.DeleteVolumes, Containers: []StackRemoveContainer{},
		Networks: []StackRemoveResource{}, Volumes: []StackRemoveResource{},
		Warnings: plan.warnings, UncheckedStacks: plan.Unchecked, Calls: calls, EstimatedSeconds: estimated,
		ConfirmNonce: nonce, ExpiresAt: expiry,
	}
	for _, c := range slices.Concat(plan.Containers, plan.unrelated) {
		out := StackRemoveContainer{Service: c.Service, Name: c.Name, Class: c.Class, State: c.State, StopTimeout: c.StopTimeout}
		if c.Class == StackClassRecreated {
			out.Image, out.WorkingDir = c.image, c.workingDir
		}
		result.Containers = append(result.Containers, out)
	}
	for _, n := range plan.Networks {
		result.Networks = append(result.Networks, StackRemoveResource{Name: n.Name, Remove: n.Remove, Reason: n.Reason})
	}
	for _, v := range plan.Volumes {
		result.Volumes = append(result.Volumes, StackRemoveResource{Name: v.Name, Remove: v.Remove, Reason: v.Reason})
	}
	return result, nil
}

// journalsOpen reports whether a job or recovery is pending or the state
// directory is unusable.
func (s *Service) journalsOpen() bool {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.open > 0 || s.jobs.broken
}

// removeStored is the persisted state of the stack a removal starts from.
type removeStored struct {
	meta            *stackMetadata
	draft, deployed []byte
	dev, ino        uint64
}

// readRemoveStored reads the stack under stacks.mu. Any storage fault of
// this stack refuses the removal.
func (s *Service) readRemoveStored(name string) (*removeStored, error) {
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := st.open(name)
	if err != nil {
		return nil, stackOpenError(err)
	}
	defer root.Close()
	out := &removeStored{}
	if out.dev, out.ino, err = stackDirIdentity(root); err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	out.meta, out.draft, err = st.load(root, name)
	s.observeStack(name, err)
	if err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	if out.meta.DeployedRevision != "" {
		if out.deployed, err = readStackFile(root, stackDeployedFile, maxStackYAML); err != nil {
			return nil, editErr(ErrCodeStackStorage, err)
		}
	}
	return out, nil
}

// removeInventory holds every object that claims the stack through either
// label, by ID (volumes by name).
type removeInventory struct {
	containers []StackContainer
	networks   []StackResource
	volumes    []StackResource
}

// readRemoveInventory is the inventory of a removal (spec §3). Unlike
// readStackInventoryWithAdoption it accepts containers the Compose CLI
// created and several containers per service, and it hides no backup.
func (s *Service) readRemoveInventory(ctx context.Context, name string) (*removeInventory, error) {
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return nil, editErr(ErrCodeDockerUnavailable, nil)
	}
	containers, err := scanRemove(ctx, name, engine.ContainersByLabel, func(c StackContainer) (string, map[string]string) {
		return c.ID, c.Labels
	}, maxStackRemoveContainers)
	if err != nil {
		return nil, err
	}
	networks, err := scanRemove(ctx, name, engine.NetworksByLabel, func(r StackResource) (string, map[string]string) {
		return r.ID, r.Labels
	}, maxStackRemoveNetworks)
	if err != nil {
		return nil, err
	}
	volumes, err := scanRemove(ctx, name, engine.VolumesByLabel, func(r StackResource) (string, map[string]string) {
		return r.Name, r.Labels
	}, maxStackRemoveVolumes)
	if err != nil {
		return nil, err
	}
	return &removeInventory{containers: containers, networks: networks, volumes: volumes}, nil
}

// scanRemove unites both label scans. Every object needs the project label
// of the stack; a Dockpit label, if present, must name it too.
func scanRemove[T any](ctx context.Context, name string, list func(context.Context, ...string) ([]T, error),
	identity func(T) (string, map[string]string), limit int) ([]T, error) {
	found := map[string]T{}
	for _, key := range []string{composeProjectLabel, dockpitStackLabel} {
		rows, err := list(ctx, key+"="+name)
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, err)
		}
		for _, row := range rows {
			id, labels := identity(row)
			dockpit, hasDockpit := labels[dockpitStackLabel]
			if id == "" || labels[key] != name || labels[composeProjectLabel] != name ||
				hasDockpit && dockpit != name || hasSwarmLabel(labels) {
				return nil, editErr(ErrCodeStackAmbiguous, nil)
			}
			found[id] = row
			if len(found) > limit {
				return nil, editErr(ErrCodeStackAmbiguous, errors.New("too many stack resources"))
			}
		}
	}
	ids := make([]string, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]T, 0, len(ids))
	for _, id := range ids {
		out = append(out, found[id])
	}
	return out, nil
}

// removeContainerName returns the first valid container name; backup names
// are longer than other names.
func removeContainerName(names []string) string {
	for _, n := range names {
		if name := strings.TrimPrefix(n, "/"); reContainerName.MatchString(name) {
			return name
		}
	}
	return ""
}

// classifyRemoveContainer applies the classes of spec §3 in their order.
func classifyRemoveContainer(row StackContainer, name string, backups map[string]string, adopted, known map[string]bool) string {
	_, hasDockpit := row.Labels[dockpitStackLabel]
	switch {
	case backups[row.ID] != "" && backups[row.ID] == name:
		return StackClassBackup
	case hasDockpit:
		return StackClassDockpit
	case adopted[row.ID]:
		return StackClassAdopted
	case known[row.Labels[composeServiceLabel]] && isPrimaryComposeContainer(row.Labels):
		return StackClassRecreated
	}
	return StackClassUnrelated
}

func removeState(state string) string {
	if slices.Contains(StackRemoveStates(), state) {
		return state
	}
	return stackContainerStateOther
}

// boundWorkingDir keeps the foreign working directory label displayable.
func boundWorkingDir(dir string) string {
	lineBreak := func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }
	if !utf8.ValidString(dir) || strings.ContainsFunc(dir, lineBreak) {
		return ""
	}
	return truncateUTF8(dir, maxStackWorkingDir)
}

// removeInspect is the subset of a container inspect the plan needs.
type removeInspect struct {
	ID     string `json:"Id"`
	Mounts []struct {
		Type string `json:"Type"`
		Name string `json:"Name"`
	} `json:"Mounts"`
}

// planStackRemove computes the plan of spec §3 from fresh state. parse is
// the parser of the slot the caller holds; the definitions are only parsed,
// never checked against the policy.
func (s *Service) planStackRemove(ctx context.Context, name string, deleteVolumes bool,
	parse func([]byte, string) (*StackDefinition, []StackFinding)) (*stackRemovePlan, error) {
	stored, err := s.readRemoveStored(name)
	if err != nil {
		return nil, err
	}
	meta := stored.meta
	if _, err := s.stackEngineInfo(ctx); err != nil {
		return nil, err
	}
	backupList, err := s.store().backups()
	if err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	backups := make(map[string]string, len(backupList))
	for _, b := range backupList {
		backups[b.BackupID] = b.BackupName
	}
	inv, err := s.readRemoveInventory(ctx, name)
	if err != nil {
		return nil, err
	}
	deployed := meta.DeployedRevision != ""
	plan := &stackRemovePlan{
		Name: name, DeleteVolumes: deleteVolumes, DraftRevision: meta.DraftRevision, DeployedRevision: meta.DeployedRevision,
		Containers: []removeContainer{}, Networks: []removeResource{}, Volumes: []removeResource{},
		dev: stored.dev, ino: stored.ino, warnings: []string{},
	}
	if !deployed && meta.Adopted == nil && inv.foreignOnly() {
		return nil, editErr(ErrCodeStackForeign, nil)
	}

	// Containers.
	adoptedIDs, known := map[string]bool{}, map[string]bool{}
	var adoptedNetworks, adoptedVolumes map[string]string
	if meta.Adopted != nil {
		for service, id := range meta.Adopted.Containers {
			adoptedIDs[id], known[service] = true, true
		}
		adoptedNetworks, adoptedVolumes = meta.Adopted.Networks, meta.Adopted.Volumes
	}
	for _, sv := range meta.DeployedServices {
		known[sv.Service] = true
	}
	warn := map[string]bool{}
	removed := map[string]bool{}      // IDs
	removedNames := map[string]bool{} // container names
	for _, row := range inv.containers {
		c := removeContainer{ID: row.ID, Name: removeContainerName(row.Names), State: removeState(row.State),
			Service: row.Labels[composeServiceLabel]}
		if !reStackService.MatchString(c.Service) {
			c.Service = ""
		}
		c.Class = classifyRemoveContainer(row, c.Name, backups, adoptedIDs, known)
		if c.Class == StackClassUnrelated {
			warn[WarnUnrelatedContainers] = true
			plan.unrelated = append(plan.unrelated, c)
			continue
		}
		if c.Name == "" {
			// Docker accepts longer names than Dockpit can address.
			s.log().Warn("stack remove: unusable container name", "stack", name, "container", c.ID,
				"name", truncateUTF8(strings.TrimPrefix(strings.Join(row.Names, ","), "/"), maxStackWorkingDir))
		}
		if !reHex64.MatchString(c.ID) || c.Name == "" || c.State == stackContainerStateOther {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		if c.State == "paused" || c.State == "removing" {
			service := c.Service
			if service == "" {
				service = "unknown"
			}
			return nil, stackErr(ErrCodeStackServiceState, nil, &StackFailure{Service: service, State: c.State})
		}
		raw, err := s.Engine.ContainerInspect(ctx, c.ID, false)
		if errors.Is(err, ErrNotFound) {
			return nil, editErr(ErrCodeConflict, err)
		}
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, err)
		}
		var in removeInspect
		if json.Unmarshal(raw, &in) != nil || in.ID != c.ID {
			return nil, editErr(ErrCodeDockerUnavailable, errors.New("unusable container inspect"))
		}
		c.StopTimeout = stackStopTimeout(raw)
		for _, m := range in.Mounts {
			if m.Type == "volume" && reHex64.MatchString(m.Name) {
				warn[WarnAnonymousVolumesOrphaned] = true
			}
		}
		if c.Class == StackClassRecreated {
			warn[WarnRecreatedContainers] = true
			if ValidImageRef(row.Image) {
				c.image = row.Image
			}
			c.workingDir = boundWorkingDir(row.Labels[composeWorkingDirLabel])
		}
		removed[c.ID], removedNames[c.Name] = true, true
		plan.Containers = append(plan.Containers, c)
	}
	sortStopOrder(plan.Containers, meta.DeployedServices)

	// The unfiltered list decides which references remain.
	all, listErr := s.Engine.ContainerList(ctx)
	if listErr != nil {
		s.log().Warn("stack remove: container list unreadable; networks and volumes stay", "stack", name, "error", listErr)
	}
	var remaining, leaving []ContainerSummary
	for _, c := range all {
		if removed[c.ID] {
			leaving = append(leaving, c)
			continue
		}
		remaining = append(remaining, c)
		if ref, ok := strings.CutPrefix(c.HostConfig.NetworkMode, "container:"); ok && (removed[ref] || removedNames[ref]) {
			warn[WarnNetworkNamespace] = true
		}
	}
	networksUnreadable := listErr != nil || slices.ContainsFunc(remaining, func(c ContainerSummary) bool { return c.NetworkSettings == nil })

	// External references of this stack and of all others: of those the
	// networks always, the volumes only when volumes are to be deleted.
	external, readable := parseExternals(parse, name, stored.draft, stored.deployed)
	if deleteVolumes || len(inv.networks) > 0 {
		foreign := stackExternals{networks: map[string]bool{}, volumes: map[string]bool{}}
		unchecked, err := s.addForeignExternals(ctx, name, parse, &foreign)
		if err != nil {
			return nil, err
		}
		maps.Copy(external.networks, foreign.networks)
		if deleteVolumes {
			maps.Copy(external.volumes, foreign.volumes)
		}
		plan.Unchecked = unchecked
		if len(unchecked) > 0 {
			warn[WarnReferencesUnchecked] = true
		}
	}

	for _, row := range inv.networks {
		if !reHex64.MatchString(row.ID) || !reNetworkName.MatchString(row.Name) {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		r := removeResource{ID: row.ID, Name: row.Name}
		owned := row.Labels[dockpitStackLabel] == name || adoptedNetworks[row.Name] == row.ID ||
			slices.ContainsFunc(leaving, func(c ContainerSummary) bool { return refersToNetwork(c, row.Name, row.ID) })
		switch {
		case external.networks[row.Name]:
			r.Reason = StackKeepExternal
		case !readable:
			r.Reason = StackKeepUnreadable
		case networksUnreadable:
			r.Reason = StackKeepInUse
		case !owned:
			r.Reason = StackKeepNotOwned
		case slices.ContainsFunc(remaining, func(c ContainerSummary) bool { return refersToNetwork(c, row.Name, row.ID) }):
			r.Reason = StackKeepInUse
		default:
			r.Remove = true
		}
		plan.Networks = append(plan.Networks, r)
	}

	for _, row := range inv.volumes {
		if !reVolumeName.MatchString(row.Name) {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		r := removeResource{Name: row.Name}
		dockpit := row.Labels[dockpitStackLabel] == name
		switch {
		case external.volumes[row.Name]:
			r.Reason = StackKeepExternal
		case !deleteVolumes:
			r.Reason = StackKeepChosen
		case !readable:
			r.Reason = StackKeepUnreadable
		default:
			info, err := s.inspectRemoveVolume(ctx, row.Name)
			if errors.Is(err, ErrNotFound) {
				return nil, editErr(ErrCodeConflict, err)
			}
			if err != nil {
				return nil, editErr(ErrCodeDockerUnavailable, err)
			}
			hash, ok := stackVolumeFingerprint(info)
			switch {
			case !ok || info.Driver != "local" || len(info.Options) != 0,
				info.Labels[composeProjectLabel] != name,
				!(dockpit && info.Labels[dockpitStackLabel] == name) && adoptedVolumes[row.Name] != hash:
				r.Reason = StackKeepNotOwned
			case listErr != nil || slices.ContainsFunc(remaining, func(c ContainerSummary) bool {
				return slices.ContainsFunc(c.Mounts, func(m SummaryMount) bool { return m.Name == row.Name })
			}):
				r.Reason = StackKeepInUse
			default:
				r.Remove, r.Fingerprint = true, hash
			}
		}
		if !r.Remove && !dockpit && r.Reason != StackKeepExternal {
			warn[WarnImportedVolumesBlockName] = true
		}
		if r.Remove {
			warn[WarnVolumesDataLoss] = true
		}
		plan.Volumes = append(plan.Volumes, r)
	}

	if !deployed && len(plan.Containers) == 0 && plan.removals(plan.Networks) == 0 && plan.removals(plan.Volumes) == 0 {
		return nil, editErr(ErrCodeNoChanges, nil)
	}
	if len(plan.Containers) > 0 {
		warn[WarnContainerDataLost] = true
	}
	if deployed && meta.DraftRevision != meta.DeployedRevision {
		warn[WarnDraftDiffersDeployed] = true
	}
	for _, w := range StackRemoveWarnings() {
		if warn[w] {
			plan.warnings = append(plan.warnings, w)
		}
	}
	return plan, nil
}

// foreignOnly reports that the stack has objects but none carries the
// Dockpit label.
func (inv *removeInventory) foreignOnly() bool {
	count := len(inv.containers) + len(inv.networks) + len(inv.volumes)
	owned := func(labels map[string]string) bool { _, ok := labels[dockpitStackLabel]; return ok }
	return count > 0 &&
		!slices.ContainsFunc(inv.containers, func(c StackContainer) bool { return owned(c.Labels) }) &&
		!slices.ContainsFunc(inv.networks, func(r StackResource) bool { return owned(r.Labels) }) &&
		!slices.ContainsFunc(inv.volumes, func(r StackResource) bool { return owned(r.Labels) })
}

// sortStopOrder puts dependents first: services that are not deployed
// before the deployed ones in reverse dependency order.
func sortStopOrder(list []removeContainer, deployed []deployedStackService) {
	rank := make(map[string]int, len(deployed))
	for i, sv := range deployed {
		rank[sv.Service] = len(deployed) - i
	}
	slices.SortStableFunc(list, func(a, b removeContainer) int {
		if d := rank[a.Service] - rank[b.Service]; d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// refersToNetwork reports whether c uses the network of name or id.
func refersToNetwork(c ContainerSummary, name, id string) bool {
	if mode := c.HostConfig.NetworkMode; mode == name || mode == id {
		return true
	}
	if c.NetworkSettings == nil {
		return false
	}
	for key, n := range c.NetworkSettings.Networks {
		if key == name || n.NetworkID == id {
			return true
		}
	}
	return false
}

func (s *Service) inspectRemoveVolume(ctx context.Context, name string) (*VolumeInfo, error) {
	raw, err := s.Engine.VolumeInspect(ctx, name)
	if err != nil {
		return nil, err
	}
	var info VolumeInfo
	if json.Unmarshal(raw, &info) != nil || info.Name != name {
		return nil, errors.New("unusable volume inspect")
	}
	return &info, nil
}

// stackExternals are the names definitions declare as external.
type stackExternals struct{ networks, volumes map[string]bool }

// parseExternals adds the external names of the given documents. ok is false
// when one of them cannot be parsed; a nil document is skipped.
func parseExternals(parse func([]byte, string) (*StackDefinition, []StackFinding), name string, documents ...[]byte) (stackExternals, bool) {
	out := stackExternals{networks: map[string]bool{}, volumes: map[string]bool{}}
	ok := true
	for _, raw := range documents {
		if raw == nil {
			continue
		}
		def, _ := parse(raw, name)
		if def == nil {
			ok = false
			continue
		}
		for _, n := range def.Networks {
			if n.External {
				out.networks[n.Name] = true
			}
		}
		for _, v := range def.Volumes {
			if v.External {
				out.volumes[v.Name] = true
			}
		}
	}
	return out, ok
}

// stackReferenceReserve is the part of the check budget left over when the
// parsing of other stacks stops.
const stackReferenceReserve = 2 * time.Second

// addForeignExternals adds the external names of every other stack to into.
// It returns the stacks whose definitions could not be read or parsed within
// the budget.
func (s *Service) addForeignExternals(ctx context.Context, own string,
	parse func([]byte, string) (*StackDefinition, []StackFinding), into *stackExternals) ([]string, error) {
	st := s.stacks
	st.mu.Lock()
	entries, err := stackEntries(st.root)
	st.mu.Unlock()
	if err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && ValidStackName(e.Name()) && e.Name() != own {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	var unchecked []string
	for i, name := range names {
		deadline, limited := ctx.Deadline()
		if i >= maxStackCount || ctx.Err() != nil || limited && time.Until(deadline) < stackReferenceReserve {
			unchecked = append(unchecked, name)
			continue
		}
		draft, deployed, err := s.readForeignDefinitions(name)
		ok := err == nil
		if ok {
			var found stackExternals
			found, ok = parseExternals(parse, name, draft, deployed)
			for n := range found.networks {
				into.networks[n] = true
			}
			for v := range found.volumes {
				into.volumes[v] = true
			}
		}
		if !ok {
			unchecked = append(unchecked, name)
		}
	}
	return unchecked, nil
}

func (s *Service) readForeignDefinitions(name string) (draft, deployed []byte, err error) {
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := st.open(name)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if draft, err = readStackFile(root, stackDraftFile, maxStackYAML); err != nil {
		return nil, nil, err
	}
	deployed, err = readStackFile(root, stackDeployedFile, maxStackYAML)
	if errors.Is(err, fs.ErrNotExist) {
		return draft, nil, nil
	}
	return draft, deployed, err
}

// removeRequest is what a removal nonce binds besides the plan digest.
type removeRequest struct{ deleteVolumes bool }

// callLine formats a request as the preview shows it.
func callLine(method, path string, query url.Values, err error) (string, error) {
	if err != nil {
		return "", err
	}
	line := method + " " + APIPrefix + path
	if len(query) > 0 {
		line += "?" + query.Encode()
	}
	return line, nil
}

// The helpers below let the removal of a Compose stack (stack-compose spec
// §11) reuse the calls and judgements of this removal.

// StopCallLine returns the request line of a container stop.
func StopCallLine(id string, timeout int) (string, error) { return callLine(stopCall(id, timeout)) }

// NetworkRemoveCallLine returns the request line of a network removal.
func NetworkRemoveCallLine(id string) (string, error) { return callLine(networkRemoveCall(id)) }

// VolumeRemoveCallLine returns the request line of a volume removal.
func VolumeRemoveCallLine(name string) (string, error) { return callLine(volumeRemoveCall(name)) }

// StopTimeout is the stop timeout of a container from its inspect, bounded.
func StopTimeout(inspect []byte) int { return stackStopTimeout(inspect) }

// VolumeFingerprint identifies a local volume; ok is false for one that
// cannot be identified.
func VolumeFingerprint(v *VolumeInfo) (string, bool) { return stackVolumeFingerprint(v) }

// RefersToNetwork reports whether c uses the network of name or id.
func RefersToNetwork(c ContainerSummary, name, id string) bool { return refersToNetwork(c, name, id) }
