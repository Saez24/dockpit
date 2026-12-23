package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Codes of stack validate and preview (stack spec §14).
const (
	ErrCodeStackServiceState = "stack_service_state"
	ErrCodeStackBudget       = "stack_budget_exceeded"
	// ErrCodeStackOutOfSync: the stack differs from its deployed state, so
	// an update would roll out more than new images (container-update §9).
	ErrCodeStackOutOfSync = "stack_out_of_sync"

	CodeDependsOnHealthcheck = "depends_on_requires_healthcheck"
	CodeContainerNameDup     = "container_name_duplicate"
)

// Warnings of the stack preview (stack spec §14).
const (
	WarnOrphanedServices   = "orphaned_services"
	WarnDiffUnavailable    = "diff_unavailable"
	WarnRollbackDataCompat = "rollback_data_compat"
	WarnHealthStartPeriod  = "healthcheck_start_period_exceeds_wait"
)

// Actions per service (stack spec §10.1).
const (
	StackActionCreate    = "create"
	StackActionUnchanged = "unchanged"
	StackActionStart     = "start"
	StackActionReplace   = "replace"
)

// StackFailure is the structured part of a failed stack validate or preview.
// It contains codes, paths, service names and counts only, never values.
type StackFailure struct {
	Findings         []StackFinding      `json:"findings,omitempty"`
	MissingImages    []StackMissingImage `json:"missingImages,omitempty"`
	Service          string              `json:"service,omitempty"`
	State            string              `json:"state,omitempty"`
	EstimatedSeconds int                 `json:"estimatedSeconds,omitempty"`
	BudgetSeconds    int                 `json:"budgetSeconds,omitempty"`
	// Status is set for update_unsupported, CheckCode for check_stale.
	Status    string `json:"status,omitempty"`
	CheckCode string `json:"code,omitempty"`
}

func stackErr(code string, err error, failure *StackFailure) *Error {
	e := editErr(code, err)
	e.Stack = failure
	return e
}

// stackOld is the state of the existing container of a service, read by an
// own inspect (stack spec §9.1); never through Edit.load.
type stackOld struct {
	id              string
	revision        string
	state           string
	running         bool
	stopTimeout     int
	anon            []AnonymousVolume
	adjustments     []Adjustment
	diffUnavailable bool
	adopted         bool
	// imageRef and imageID are Config.Image and the image of the container.
	imageRef, imageID string
}

// stackServiceCheck is one service after step 11.
type stackServiceCheck struct {
	name  string
	spec  EditSpec // with generated aliases
	chk   *checked
	row   StackContainer
	old   *stackOld // nil for a new service
	image *ImageConfig
}

// stackChecked is the outcome of steps 8-13 of stack spec §9. findings,
// failCode and missing describe content problems; validate reports them as
// a result, preview as an error.
type stackChecked struct {
	folders   []stackFolderPlan
	folderUID uint32
	findings  []StackFinding
	failCode  string
	missing   []StackMissingImage

	info     EngineInfo
	inv      *stackInventory
	networks *stackNetworkResult
	volumes  []stackVolumeDigest
	services []*stackServiceCheck // in dependency order
}

func (c *stackChecked) fail(code string, fs ...StackFinding) {
	if c.failCode == "" {
		c.failCode = code
	}
	for _, f := range fs {
		f.Path = boundStackPath(capStackPathSegments(f.Path))
		c.findings = append(c.findings, f)
	}
}

// maxStackFindingPath is the path limit dockpitd's projection enforces
// (stack spec §15).
const maxStackFindingPath = 256

// boundStackPath cuts a finding path to at most 256 bytes at a segment
// boundary, so a long label key or network name can never make the whole
// response fail the projection (D3 review: Pfadkürzung in Befunden).
func boundStackPath(p string) string {
	if len(p) <= maxStackFindingPath {
		return p
	}
	cut := p[:maxStackFindingPath]
	if i := strings.LastIndexAny(cut, ".["); i > 0 {
		return cut[:i]
	}
	return strings.ToValidUTF8(cut, "")
}

// stackResourcePath is the finding path of a top-level network or volume
// key. A key that fails its pattern never enters a path (D3 review N1).
func stackResourcePath(kind, key string) string {
	if !reStackResourceKey.MatchString(key) {
		return kind
	}
	return kind + "." + key
}

// stackVolumeDigest is a planned volume as it enters the plan digest.
type stackVolumeDigest struct {
	Key         string            `json:"key"`
	Name        string            `json:"name"`
	External    bool              `json:"external"`
	Exists      bool              `json:"exists"`
	Driver      string            `json:"driver"`
	OptionsHash string            `json:"optionsHash"`
	Labels      map[string]string `json:"labels"`
	Bind        *Identity         `json:"bind"`
	AdoptedHash string            `json:"adoptedHash,omitempty"`
}

// stackEngineInfo is step 6: API, rootless and DockerRootDir. An engine
// that Dockpit cannot plan for is stack_unsupported, an I/O error
// docker_unavailable.
func (s *Service) stackEngineInfo(ctx context.Context) (EngineInfo, error) {
	info, err := s.checkEngineSupport(ctx)
	if errors.Is(err, errEngineUnsupported) {
		return EngineInfo{}, editErr(ErrCodeStackUnsupported, err)
	}
	if err != nil {
		return EngineInfo{}, editErr(ErrCodeDockerUnavailable, err)
	}
	return info, nil
}

// checkStack runs steps 8-13 of stack spec §9 against Docker and the host.
// With validate set, missing images are a hint and the affected services
// skip the host checks; otherwise they end the check (step 9).
// pinned names per service the image its reference stands for instead of the
// one the tag names (stack update, container-update spec §9); nil otherwise.
func (s *Service) checkStack(ctx context.Context, user string, def *StackDefinition, info EngineInfo, validate bool, adopted *stackAdoption, pinned map[string]string, createFolders bool) (*stackChecked, error) {
	if def == nil || !ValidStackName(def.Name) || len(def.Order) != len(def.Services) {
		return nil, editErr(ErrCodeInvalid, errors.New("incomplete stack definition"))
	}
	// EF-6b: a structural definition lacks env values and absolute paths.
	if def.Unresolved {
		return nil, editErr(ErrCodeInternal, errors.New("unresolved stack definition"))
	}
	res := &stackChecked{info: info}
	var err error
	// Step 8 (ST-30, SA-17).
	if res.inv, err = s.readStackInventoryWithAdoption(ctx, def.Name, adopted, false); err != nil {
		return nil, err
	}
	// Step 9.
	specs := make(map[string]EditSpec, len(def.Services))
	for _, name := range def.Order {
		svc, ok := def.Services[name]
		if !ok || !reStackService.MatchString(name) {
			return nil, editErr(ErrCodeInvalid, errors.New("stack order names an unknown service"))
		}
		specs[name] = svc.Spec
	}
	images, missing, err := s.stackServiceImages(ctx, specs, def.Order, pinned)
	if err != nil {
		return nil, err
	}
	res.missing = missing
	if len(missing) != 0 && !validate {
		res.failCode = ErrCodeImageMissing
		return res, nil
	}
	// Step 10: networks with ST-20, then volumes.
	var networkIDs, volumeHashes map[string]string
	if adopted != nil {
		networkIDs, volumeHashes = adopted.Networks, adopted.Volumes
	}
	if res.networks, err = s.planStackNetworks(ctx, def, networkIDs); err != nil {
		return nil, err
	}
	if len(res.networks.findings) != 0 {
		res.fail(ErrCodeStackInvalid, res.networks.findings...)
		return res, nil
	}
	env, err := s.bindEnv(ctx, user, info.DockerRootDir)
	if err != nil {
		// mountinfo or the account database could not be read: the host
		// cannot be checked, which §14 reports as stack_unsupported.
		return nil, editErr(ErrCodeStackUnsupported, err)
	}
	if createFolders && s.StackFolders != nil && s.StackFolders.Available(ctx, user) == nil {
		env.folders = &folderPlanner{env: env, maker: s.StackFolders, dirs: map[string]*stackFolderPlan{}}
	}
	volumeNames := make(map[string]bool, len(def.Volumes))
	for _, key := range slices.Sorted(maps.Keys(def.Volumes)) {
		v := def.Volumes[key]
		path := stackResourcePath("volumes", key)
		if volumeNames[v.Name] { // two keys for one engine volume
			res.fail(ErrCodeStackInvalid, StackFinding{Code: "volume_name_conflict", Path: path})
			continue
		}
		volumeNames[v.Name] = true
		plan, err := s.planStackVolume(ctx, def.Name, stackVolumeSpec{key: key, name: v.Name, external: v.External, labels: v.Labels, adoptedHash: volumeHashes[v.Name]}, env)
		if fs, code, ok := stackFindings(err, path); ok {
			res.fail(code, fs...)
			continue
		}
		if err != nil {
			return nil, err
		}
		res.volumes = append(res.volumes, stackVolumeDigest{
			Key: key, Name: plan.Name, External: v.External, Exists: plan.Exists, Driver: plan.Driver,
			OptionsHash: plan.OptionsHash, Labels: plan.Labels, Bind: plan.Bind, AdoptedHash: volumeHashes[v.Name],
		})
	}
	if len(res.findings) != 0 {
		return res, nil
	}
	// Step 11: one shared context, baseline per service.
	sc := &specContext{env: env, networks: make(map[string]*stackNetworkPlan, len(res.networks.plans))}
	if sc.containers, err = s.Engine.ContainerList(ctx); err != nil {
		return nil, editErr(ErrCodeDockerUnavailable, err)
	}
	if sc.hostPorts, err = s.Host.Ports(); err != nil {
		return nil, editErr(ErrCodeStackUnsupported, err)
	}
	if sc.addrs, err = s.Host.Addrs(); err != nil {
		return nil, editErr(ErrCodeStackUnsupported, err)
	}
	for i := range res.networks.plans {
		sc.networks[res.networks.plans[i].Name] = &res.networks.plans[i]
	}
	for _, name := range def.Order {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		image, ok := images[name]
		if !ok {
			continue // validate only: reported in missingImages
		}
		sv := &stackServiceCheck{name: name, spec: stackServiceSpec(def, name), image: image}
		b := &baseline{Kind: KindCreate, DockerRootDir: info.DockerRootDir}
		if row, exists := res.inv.containers[name]; exists {
			sv.row = row
			if b, sv.old, err = s.stackBaseline(ctx, def.Name, name, row, info.DockerRootDir, adopted); err != nil {
				return nil, err
			}
		}
		b.ImageOverride = pinned[name]
		if env.folders != nil {
			env.folders.service = name
		}
		chk, e := s.checkSpecIn(ctx, user, b, &sv.spec, sc)
		if e != nil {
			if len(e.Violations) == 0 {
				return nil, e
			}
			res.fail(e.Code, serviceFindings(name, &sv.spec, e.Violations)...)
			continue
		}
		sv.chk = chk
		res.services = append(res.services, sv)
	}
	if len(res.findings) != 0 {
		return res, nil
	}
	// Steps 12 and 13.
	if code, fs := stackWideFindings(res.services); len(fs) != 0 {
		res.fail(code, fs...)
		return res, nil
	}
	if fs := healthcheckFindings(def, images); len(fs) != 0 {
		res.fail(ErrCodeStackInvalid, fs...)
	}
	if env.folders != nil && len(res.findings) == 0 {
		res.folders = env.folders.plan()
		s.planChown(env, def, images, sc.containers, res.folders)
		if len(res.folders) != 0 {
			accts, ok := env.Accounts.LookupAccount(user)
			if ok != nil {
				return nil, editErr(ErrCodeStackUnsupported, ok)
			}
			res.folderUID = accts.UID
		}
	}
	return res, nil
}

// stackFindings converts a classified content error into findings below
// path. ok is false for errors that are not about the definition.
func stackFindings(err error, path string) ([]StackFinding, string, bool) {
	var e *Error
	if !errors.As(err, &e) || len(e.Violations) == 0 {
		return nil, "", false
	}
	out := make([]StackFinding, 0, len(e.Violations))
	for _, v := range e.Violations {
		p := v.Path
		if !strings.HasPrefix(p, path) {
			p = path + "." + p
		}
		out = append(out, StackFinding{Code: v.Code, Path: strings.TrimSuffix(p, ".")})
	}
	return out, e.Code, true
}

func serviceFindings(service string, spec *EditSpec, vs []Violation) []StackFinding {
	out := make([]StackFinding, 0, len(vs))
	for _, v := range vs {
		p := "services." + service
		if v.Path != "" {
			p += "." + stackServicePath(spec, v.Path)
		}
		out = append(out, StackFinding{Code: v.Code, Path: p, Service: service})
	}
	return out
}

// stackServiceSpec copies the service spec and adds the generated alias
// <service> in project networks only (ST-23, SA-15).
func stackServiceSpec(def *StackDefinition, service string) EditSpec {
	spec := def.Services[service].Spec
	project := make(map[string]bool, len(def.Networks))
	for _, n := range def.Networks {
		if !n.External {
			project[n.Name] = true
		}
	}
	spec.Network.Networks = slices.Clone(spec.Network.Networks)
	for i, a := range spec.Network.Networks {
		if project[a.Name] && !slices.Contains(a.Aliases, service) {
			spec.Network.Networks[i].Aliases = append(slices.Clone(a.Aliases), service)
		}
	}
	return spec
}

// stackBaseline reads the existing container of a service (stack spec §9.1,
// ST-32). Reserved labels never enter OldLabels, so label_reserved is never
// exempt. Without a usable normalisation the create baseline applies: only
// the own name and the own port stay exempt.
func (s *Service) stackBaseline(ctx context.Context, stack, service string, row StackContainer, dockerRoot string, adopted *stackAdoption) (*baseline, *stackOld, error) {
	if !reHex64.MatchString(row.ID) {
		return nil, nil, editErr(ErrCodeStackAmbiguous, errors.New("stack container without full id"))
	}
	_, hasDockpit := row.Labels[dockpitStackLabel]
	imported := !hasDockpit && adopted != nil && adopted.Containers[service] == row.ID
	old := &stackOld{id: row.ID, state: row.State, running: row.State == "running", stopTimeout: 10, adopted: imported}
	create := &baseline{Kind: KindCreate, ContainerID: row.ID, DockerRootDir: dockerRoot}
	raw, err := s.Engine.ContainerInspect(ctx, row.ID, false)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, editErr(ErrCodeConflict, err)
	}
	if err != nil {
		return nil, nil, editErr(ErrCodeDockerUnavailable, err)
	}
	old.stopTimeout = stackStopTimeout(raw)
	in, err := ParseInspect(raw)
	if err != nil {
		return old.withoutDiff(create)
	}
	labels := in.Config.Labels
	dockpit, hasDockpit := labels[dockpitStackLabel]
	if in.ID != row.ID {
		return nil, nil, editErr(ErrCodeConflict, errors.New("inspect returned another container"))
	}
	// hasSwarmLabel is the only Swarm check of the baseline: the container
	// must carry the Compose project label, and Compose wins in
	// [stackLabel], so Normalize never reports swarm_managed here (RM-18).
	if labels[composeProjectLabel] != stack || (old.adopted && hasDockpit || !old.adopted && dockpit != stack) ||
		labels[composeServiceLabel] != service || hasSwarmLabel(labels) {
		return nil, nil, editErr(ErrCodeStackAmbiguous, errors.New("stack container labels changed"))
	}
	old.revision, old.state, old.running = in.Revision, in.State.Status, in.State.Running
	old.imageRef, old.imageID = in.Config.Image, in.ImageID
	imgRaw, err := s.Engine.ImageInspect(ctx, in.ImageID)
	if errors.Is(err, ErrNotFound) {
		return old.withoutDiff(create)
	}
	if err != nil {
		return nil, nil, editErr(ErrCodeDockerUnavailable, err)
	}
	img, err := ParseImage(imgRaw)
	if err != nil {
		return old.withoutDiff(create)
	}
	n := Normalize(in, img, s.Policy, s.Host.NumCPU())
	if slices.ContainsFunc(n.Violations, func(v Violation) bool {
		if !imported {
			return v.Code == CodeUnsupportedField
		}
		return v.Code != CodeComposeManaged && v.Code != CodeLabelReserved
	}) {
		old.diffUnavailable = true
	}
	if old.diffUnavailable {
		return old.withoutDiff(create)
	}
	spec := *n.Spec
	spec.Labels = make(map[string]string, len(n.Spec.Labels))
	for k, v := range n.Spec.Labels {
		if !reservedLabelKey(k) {
			spec.Labels[k] = v
		}
	}
	old.anon, old.adjustments = n.AnonymousVolumes, n.Adjustments
	return &baseline{
		Kind: KindStack, ContainerID: row.ID, Spec: &spec, OldLabels: spec.Labels, DockerRootDir: dockerRoot,
	}, old, nil
}

// withoutDiff permits the established native fallback but requires a
// complete source baseline before replacing a foreign Compose container.
func (old *stackOld) withoutDiff(create *baseline) (*baseline, *stackOld, error) {
	if old.adopted {
		return nil, nil, editErr(ErrCodeStackUnsupported, nil)
	}
	old.diffUnavailable = true
	return create, old, nil
}

// stackStopTimeout reads Config.StopTimeout without the full inspect
// parser. Docker's default is 10 s; an unreadable value counts as the
// maximum, so the time budget is never underestimated (D3 review F5).
func stackStopTimeout(raw []byte) int {
	var in struct {
		Config struct {
			StopTimeout *int `json:"StopTimeout"`
		} `json:"Config"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return maxStopTimeout
	}
	if in.Config.StopTimeout == nil {
		return 10
	}
	return min(max(*in.Config.StopTimeout, 0), maxStopTimeout)
}

// stackWideFindings is step 12: host ports and container names across
// services, and static addresses per network.
func stackWideFindings(services []*stackServiceCheck) (string, []StackFinding) {
	ports := map[PortKey]string{}
	names := map[string]string{}
	addrs := map[string]string{}
	var portFs, otherFs []StackFinding
	for _, sv := range services {
		spec := sv.chk.built
		for _, p := range spec.Ports {
			if p.HostPort < 1 || p.HostPort > 65535 {
				continue
			}
			k := PortKey{uint16(p.HostPort), p.Protocol}
			if first, dup := ports[k]; dup && first != sv.name {
				portFs = append(portFs, StackFinding{Code: CodePortInUse, Service: sv.name,
					Path: fmt.Sprintf("services.%s.ports[%d/%s]", sv.name, p.ContainerPort, p.Protocol)})
				continue
			}
			ports[k] = sv.name
		}
		if _, dup := names[spec.Name]; dup {
			otherFs = append(otherFs, StackFinding{Code: CodeContainerNameDup, Path: "services." + sv.name + ".container_name", Service: sv.name})
		}
		names[spec.Name] = sv.name
		for _, a := range spec.Network.Networks {
			for _, ip := range []string{a.IPv4Address, a.IPv6Address} {
				if ip == "" {
					continue
				}
				key := a.Name + "\x00" + ip
				if _, dup := addrs[key]; dup {
					otherFs = append(otherFs, StackFinding{Code: CodeIPConflict, Path: "services." + sv.name + ".network.networks[" + a.Name + "]", Service: sv.name})
				}
				addrs[key] = sv.name
			}
		}
	}
	if len(portFs) != 0 {
		return ErrCodePortInUse, append(portFs, otherFs...)
	}
	return ErrCodeStackInvalid, otherFs
}

// effectiveHealthcheck returns the health check of a service: its own or
// the image's. A check with test NONE disables it.
func effectiveHealthcheck(spec *EditSpec, image *ImageConfig) (test []string, startPeriod int64) {
	switch {
	case spec.Healthcheck != nil:
		test, startPeriod = spec.Healthcheck.Test, spec.Healthcheck.StartPeriodNs
	case image != nil && image.Healthcheck != nil:
		test, startPeriod = image.Healthcheck.Test, image.Healthcheck.StartPeriod
	}
	if len(test) == 0 || test[0] == "NONE" {
		return nil, 0
	}
	return test, startPeriod
}

// healthcheckFindings is step 13: a service_healthy target needs a health
// check from the YAML or the image.
func healthcheckFindings(def *StackDefinition, images map[string]*ImageConfig) []StackFinding {
	var out []StackFinding
	for _, name := range def.Order {
		deps := def.Services[name].DependsOn
		for _, target := range slices.Sorted(maps.Keys(deps)) {
			if deps[target] != "service_healthy" {
				continue
			}
			spec := def.Services[target].Spec
			image, known := images[target]
			if test, _ := effectiveHealthcheck(&spec, image); test == nil && known {
				out = append(out, StackFinding{Code: CodeDependsOnHealthcheck, Path: "services." + name + ".depends_on." + target, Service: name})
			}
		}
	}
	return out
}

// stackConfigInput is the canonical service plan hashed into
// com.docker.compose.config-hash (stack spec §7.3), without job ID.
type stackConfigInput struct {
	Service  string              `json:"service"`
	Spec     *EditSpec           `json:"spec"`
	ImageID  string              `json:"imageId"`
	Networks []string            `json:"networks"`
	Volumes  []string            `json:"volumes"`
	Binds    map[string]Identity `json:"binds"`
}

func stackConfigHash(service string, spec *EditSpec, imageID string, binds map[string]Identity) (string, error) {
	in := stackConfigInput{Service: service, Spec: spec, ImageID: imageID, Networks: []string{}, Volumes: []string{}, Binds: binds}
	for _, a := range spec.Network.Networks {
		in.Networks = append(in.Networks, a.Name)
	}
	for _, m := range spec.Mounts {
		if m.Type == "volume" {
			in.Volumes = append(in.Volumes, m.Source)
		}
	}
	slices.Sort(in.Networks)
	slices.Sort(in.Volumes)
	data, err := json.Marshal(in)
	if err != nil {
		return "", fmt.Errorf("hash stack service %s: %w", service, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// stackServicePlan is one service of the plan. The exported fields enter
// the plan digest (SA-11); the unexported ones only feed the response.
type stackServicePlan struct {
	Service       string              `json:"service"`
	ContainerName string              `json:"containerName"`
	Action        string              `json:"action"`
	OldID         string              `json:"oldId"`
	OldRevision   string              `json:"oldRevision"`
	Image         string              `json:"image"`
	ImageID       string              `json:"imageId"`
	ConfigHash    string              `json:"configHash"`
	Spec          *EditSpec           `json:"spec"`
	Binds         map[string]Identity `json:"binds"`

	old *stackOld
	chk *checked
}

// StackOrphan is a container of the stack whose service the draft dropped.
// Phase D leaves it untouched.
type StackOrphan struct {
	Service     string `json:"service"`
	ContainerID string `json:"containerId"`
	Name        string `json:"name"`
}

// stackPlan is the checked, deterministic plan of a stack preview. Its JSON
// form is the plan digest input: only values that do not drift without a
// real change, every list sorted or in dependency order (SA-11).
type stackPlan struct {
	Stack            string              `json:"stack"`
	Revision         string              `json:"revision"`
	Order            []string            `json:"order"`
	Services         []stackServicePlan  `json:"services"`
	Networks         []stackNetworkPlan  `json:"networks"`
	Volumes          []stackVolumeDigest `json:"volumes"`
	Orphans          []StackOrphan       `json:"orphans"`
	HostNetHash      string              `json:"hostNetHash"`
	Profiles         []string            `json:"profiles,omitempty"`
	InactiveServices []string            `json:"inactiveServices,omitempty"`
	// Tags are the tags a stack update moves; empty for a deployment.
	Tags []stackTagPlan `json:"tags,omitempty"`
	// ProjectDirectory is read once by the check and committed from the
	// journal; DraftSavedBy is the author of the draft (EF-7a, EF-8).
	ProjectDirectory string `json:"projectDirectory,omitempty"`
	DraftSavedBy     string `json:"draftSavedBy,omitempty"`
	// Folders are the bind folders the job creates, owned by FolderUID.
	Folders   []stackFolderPlan `json:"folders,omitempty"`
	FolderUID uint32            `json:"folderUid,omitempty"`

	// images is the §7.4 outcome per replaced service, for the audit only.
	images map[string]imageCheck
	// Warnings are the warnings of a stack update as "service:code", ":code"
	// for those of the stack, sorted. Only codes are hashed.
	Warnings []string `json:"warnings,omitempty"`
}

// update reports whether the plan is a stack update.
func (p *stackPlan) update() bool { return len(p.Tags) > 0 }

// digest hashes the canonical plan.
func (p *stackPlan) digest() ([sha256.Size]byte, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("hash stack plan: %w", err)
	}
	return sha256.Sum256(data), nil
}

// buildStackPlan is step 14: config hash and action per service, the
// orphans and the no_changes rule.
func buildStackPlan(def *StackDefinition, revision string, c *stackChecked) (*stackPlan, error) {
	p, changed, err := planStack(def, revision, c)
	if err == nil && !changed {
		return nil, editErr(ErrCodeNoChanges, nil)
	}
	return p, err
}

// planStack builds the plan and reports whether applying it would change
// anything.
func planStack(def *StackDefinition, revision string, c *stackChecked) (*stackPlan, bool, error) {
	p := &stackPlan{
		Stack: def.Name, Revision: revision, Order: slices.Clone(def.Order),
		Profiles: slices.Clone(def.SelectedProfiles), InactiveServices: slices.Clone(def.InactiveServices),
		Networks: c.networks.plans, Volumes: c.volumes, Orphans: []StackOrphan{}, HostNetHash: c.networks.hostHash,
		Folders: c.folders, FolderUID: c.folderUID,
	}
	if p.Networks == nil {
		p.Networks = []stackNetworkPlan{}
	}
	if p.Volumes == nil {
		p.Volumes = []stackVolumeDigest{}
	}
	changed := len(p.Folders) != 0
	for _, sv := range c.services {
		hash, err := stackConfigHash(sv.name, sv.chk.built, sv.chk.imageID, sv.chk.binds)
		if err != nil {
			return nil, false, err
		}
		sp := stackServicePlan{
			Service: sv.name, ContainerName: sv.chk.built.Name, Action: StackActionCreate, Image: sv.chk.imageRef,
			ImageID: sv.chk.imageID, ConfigHash: hash, Spec: sv.chk.built, Binds: sv.chk.binds, old: sv.old, chk: sv.chk,
		}
		if sp.Binds == nil {
			sp.Binds = map[string]Identity{}
		}
		if sv.old != nil {
			switch sv.old.state {
			case "running", "exited", "created":
			default:
				return nil, false, stackErr(ErrCodeStackServiceState, nil, &StackFailure{Service: sv.name, State: stackStateCode(sv.old.state)})
			}
			sp.OldID, sp.OldRevision = sv.old.id, sv.old.revision
			same := !sv.old.adopted && sv.row.Labels[composeHashLabel] == hash && sv.row.ImageID == sv.chk.imageID
			switch {
			case !same:
				sp.Action = StackActionReplace
			case sv.old.running:
				sp.Action = StackActionUnchanged
			default:
				sp.Action = StackActionStart
			}
		}
		changed = changed || sp.Action != StackActionUnchanged
		p.Services = append(p.Services, sp)
	}
	for _, n := range p.Networks {
		changed = changed || n.Create
	}
	for _, v := range p.Volumes {
		changed = changed || !v.Exists
	}
	for _, service := range slices.Sorted(maps.Keys(c.inv.containers)) {
		if _, declared := def.Services[service]; !declared && !slices.Contains(def.InactiveServices, service) {
			row := c.inv.containers[service]
			p.Orphans = append(p.Orphans, StackOrphan{Service: service, ContainerID: row.ID, Name: stackContainerName(row)})
		}
	}
	return p, changed, nil
}

// stackStateCode reduces a Docker state to the fixed codes of §10.1.
func stackStateCode(state string) string {
	switch state {
	case "paused", "restarting", "removing", "dead":
		return state
	}
	return "other"
}

// stackContainerName returns the first container name if it is valid.
func stackContainerName(row StackContainer) string {
	for _, n := range row.Names {
		if name := strings.TrimPrefix(n, "/"); reName.MatchString(name) {
			return name
		}
	}
	return ""
}

// Stack time budget (ST-31, ST-34, SA-10).
const (
	StackJobBudgetSeconds      = 45 * 60
	StackRollbackBudgetSeconds = 30 * 60
)

// stackBudget returns the worst-case forward and rollback durations in
// seconds (stack spec §11.7 and ST-34).
func stackBudget(p *stackPlan, waitSeconds int) (forward, rollback int) {
	for _, sp := range p.Services {
		stop := 10
		if sp.old != nil {
			stop = sp.old.stopTimeout
		}
		switch sp.Action {
		case StackActionReplace:
			forward += 10 + stop + 15 + 10 + 5 + 30 + 30 + waitSeconds + 30 // last 30: commit of the backup
			rollback += 80
		case StackActionCreate:
			forward += 30 + 30 + waitSeconds
			rollback += 30
		case StackActionStart:
			forward += 30 + waitSeconds
			rollback += stop + 15
		}
	}
	for _, n := range p.Networks {
		if n.Create {
			forward += 30
			rollback += 20
		}
	}
	for _, v := range p.Volumes {
		if !v.Exists {
			forward += 30
		}
	}
	if len(p.Folders) != 0 {
		forward += stackFolderForwardSeconds
		rollback += stackFolderRollbackSeconds
	}
	forward += 30 * len(p.Tags)
	rollback += 30 * len(p.Tags)
	return forward, rollback
}

// maxStackCalls bounds the call list of the preview (stack spec §10.2).
const maxStackCalls = 512

// stackCalls lists the Docker calls of the plan, one function per call kind
// so the apply job can use the same source (RM-3, §19 item 4).
func stackCalls(p *stackPlan, keepBackup bool, waitSeconds int) []string {
	var out []string
	for _, n := range p.Networks {
		if n.Create {
			out = append(out, stackCallNetworkCreate(n.Name))
		}
	}
	for _, v := range p.Volumes {
		if !v.Exists {
			out = append(out, stackCallVolumeCreate(v.Name))
		}
	}
	for _, t := range p.Tags {
		ref, _ := parseTagRef(t.Ref) // checked by the update planning
		out = append(out, "POST "+APIPrefix+"/images/"+t.NewID+"/tag?"+tagQuery(ref).Encode())
	}
	wait := "GET  " + APIPrefix + "/containers/<new>/json  (bis zu " + strconv.Itoa(waitSeconds) + " s)"
	for _, sp := range p.Services {
		switch sp.Action {
		case StackActionCreate:
			out = append(out, "POST "+APIPrefix+"/containers/create?name="+sp.ContainerName,
				"POST "+APIPrefix+"/containers/<new>/start", wait)
		case StackActionStart:
			out = append(out, "POST "+APIPrefix+"/containers/"+sp.OldID+"/start",
				"GET  "+APIPrefix+"/containers/"+sp.OldID+"/json  (bis zu "+strconv.Itoa(waitSeconds)+" s)")
		case StackActionReplace:
			out = append(out, "POST "+APIPrefix+"/containers/"+sp.OldID+"/update  RestartPolicy=no")
			if sp.old.running {
				out = append(out, "POST "+APIPrefix+"/containers/"+sp.OldID+"/stop?t="+strconv.Itoa(sp.old.stopTimeout))
			}
			out = append(out,
				"POST "+APIPrefix+"/containers/"+sp.OldID+"/rename?name="+sp.ContainerName+"-dockpit-bak-<…>",
				"POST "+APIPrefix+"/containers/create?name="+sp.ContainerName)
			// An update does not start a stopped service.
			if !p.update() || sp.old.running {
				out = append(out, "POST "+APIPrefix+"/containers/<new>/start", wait)
			}
		}
	}
	if !keepBackup {
		for _, sp := range p.Services {
			if sp.Action == StackActionReplace {
				out = append(out, "DELETE "+APIPrefix+"/containers/"+sp.OldID+"?v=false&force=false")
			}
		}
	}
	if len(out) > maxStackCalls {
		out = append(out[:maxStackCalls-1], "…")
	}
	return out
}

func stackCallNetworkCreate(name string) string {
	return "POST " + APIPrefix + "/networks/create  name=" + name
}

func stackCallVolumeCreate(name string) string {
	return "POST " + APIPrefix + "/volumes/create  name=" + name
}
