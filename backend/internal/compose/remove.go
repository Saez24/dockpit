package compose

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Removing the containers of a stack (spec §11). The classes, reasons, checks
// before each deletion and partial outcomes are those of the removal of the
// former stacks (stack-remove spec); compose down is never used.

// kindRemove marks the nonces of a removal preview.
const kindRemove = "compose_remove"

const (
	maxRemoveNetworks = 32
	maxRemoveVolumes  = 64
)

var reAnonymousVolume = regexp.MustCompile(`^[0-9a-f]{64}$`)

// plannedContainer is one own container of a removal.
type plannedContainer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Service     string `json:"service"`
	Class       string `json:"class"`
	State       string `json:"state"`
	StopTimeout int    `json:"stopTimeout"`
}

type plannedResource struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Remove      bool   `json:"remove"`
	Reason      string `json:"reason"`
	Fingerprint string `json:"fingerprint"`
}

// removalPlan is one removal as computed from fresh state. Containers are in
// stop order; others stay and are only shown.
type removalPlan struct {
	DeleteVolumes bool               `json:"deleteVolumes"`
	Owner         bool               `json:"owner"`
	State         string             `json:"state"` // the deployed state
	Containers    []plannedContainer `json:"containers"`
	Networks      []plannedResource  `json:"networks"`
	Volumes       []plannedResource  `json:"volumes"`
	Unchecked     []string           `json:"unchecked"`
	others        []plannedContainer
	warnings      []string
}

// digest binds the objects of the plan. running and restarting count as the
// same: a container in a restart loop must stay removable.
func (p *removalPlan) digest() [sha256.Size]byte {
	c := *p
	c.Containers = slices.Clone(p.Containers)
	for i := range c.Containers {
		if c.Containers[i].State == "restarting" {
			c.Containers[i].State = "running"
		}
	}
	return sha256.Sum256([]byte(canonical(c)))
}

func removals(list []plannedResource) int {
	n := 0
	for _, r := range list {
		if r.Remove {
			n++
		}
	}
	return n
}

// empty reports that there is nothing to do for this admin.
func (p *removalPlan) empty() bool {
	return len(p.Containers) == 0 && removals(p.Networks) == 0 && removals(p.Volumes) == 0 &&
		(!p.Owner || p.State == "")
}

func running(state string) bool {
	return state == "running" || state == "restarting" || state == "paused"
}

// calls lists the engine writes of the plan in the order of the job.
func (p *removalPlan) calls() ([]string, error) {
	out := []string{}
	add := func(line string, err error) error {
		out = append(out, line)
		return err
	}
	for _, c := range p.Containers {
		if running(c.State) {
			if err := add(dockeredit.StopCallLine(c.ID, c.StopTimeout)); err != nil {
				return nil, err
			}
		}
	}
	for _, c := range p.Containers {
		if err := add(dockeredit.RemoveCallLine(c.ID)); err != nil {
			return nil, err
		}
	}
	for _, n := range p.Networks {
		if n.Remove {
			if err := add(dockeredit.NetworkRemoveCallLine(n.ID)); err != nil {
				return nil, err
			}
		}
	}
	for _, v := range p.Volumes {
		if v.Remove {
			if err := add(dockeredit.VolumeRemoveCallLine(v.Name)); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// definition are the names of the networks and volumes of a deployed model,
// true for external ones.
type definition struct{ networks, volumes map[string]bool }

func (s *Service) definition(p *project) (definition, error) {
	out := definition{networks: map[string]bool{}, volumes: map[string]bool{}}
	if p.Deployed == nil {
		return out, nil
	}
	prev, err := s.previous(p)
	if err != nil {
		return out, err
	}
	m, err := decodeModel(prev.model)
	if err != nil {
		return out, err
	}
	for names, entries := range map[*map[string]bool]map[string]object{&out.networks: m.networks, &out.volumes: m.volumes} {
		for _, e := range entries {
			(*names)[unescape(text(e["name"]))] = isTrue(e["external"])
		}
	}
	return out, nil
}

// foreignExternals are the names other registered stacks use as external.
func (s *Service) foreignExternals(own string) (networks, volumes map[string]bool, unchecked []string, err error) {
	names, err := s.store.names()
	if err != nil {
		return nil, nil, nil, fail(CodeStorage, "", err)
	}
	networks, volumes, unchecked = map[string]bool{}, map[string]bool{}, []string{}
	for _, name := range names {
		if name == own {
			continue
		}
		p, _, err := s.store.load(name)
		var d definition
		if err == nil {
			d, err = s.definition(p)
		}
		if err != nil {
			unchecked = append(unchecked, name)
			continue
		}
		for n, external := range d.networks {
			networks[n] = networks[n] || external
		}
		for n, external := range d.volumes {
			volumes[n] = volumes[n] || external
		}
	}
	return networks, volumes, unchecked, nil
}

// planRemoval computes what removing p as a does.
func (s *Service) planRemoval(ctx context.Context, a account, p *project, deleteVolumes bool) (*removalPlan, error) {
	containers, err := s.projectContainers(ctx, p)
	if err != nil {
		return nil, err
	}
	plan := &removalPlan{DeleteVolumes: deleteVolumes, Owner: isOwner(a, p), Containers: []plannedContainer{},
		Networks: []plannedResource{}, Volumes: []plannedResource{}, Unchecked: []string{}, warnings: []string{}}
	if p.Deployed != nil {
		plan.State = p.Deployed.State
	}
	warn := map[string]bool{}

	own := slices.Clone(containers.own)
	slices.Reverse(own)
	timeouts, err := s.stopTimeouts(ctx, own)
	if err != nil {
		return nil, err
	}
	confirmed := p.takeoverIDs()
	planned := func(c dockeredit.StackContainer, class string) plannedContainer {
		return plannedContainer{ID: c.ID, Name: containerName(c.Names), Service: clipText(c.Labels[labelService]),
			Class: class, State: removeState(c.State)}
	}
	removed, removedNames := map[string]bool{}, map[string]bool{}
	for _, c := range own {
		class := ClassOwn
		if c.Labels[labelWorkingDir] != p.Dir && slices.Contains(confirmed, c.ID) {
			class = ClassConfirmed
		}
		item := planned(c, class)
		item.StopTimeout = timeouts[c.ID]
		plan.Containers = append(plan.Containers, item)
		removed[c.ID], removedNames[item.Name] = true, true
	}
	for _, c := range containers.foreign {
		plan.others = append(plan.others, planned(c, ClassForeign))
		warn[RemoveWarnForeign] = true
	}
	for _, c := range containers.oneoff {
		plan.others = append(plan.others, planned(c, ClassOneoff))
		warn[RemoveWarnForeign] = true
	}

	// The unfiltered list decides which references remain.
	all, err := s.engine.ContainerList(ctx)
	if err != nil {
		return nil, dockerError(err)
	}
	var remaining, leaving []dockeredit.ContainerSummary
	mounted := map[string]bool{} // volumes of own containers
	for _, c := range all {
		if removed[c.ID] {
			leaving = append(leaving, c)
			for _, m := range c.Mounts {
				if m.Type == "volume" && m.Name != "" {
					mounted[m.Name] = true
				}
			}
			continue
		}
		remaining = append(remaining, c)
		if ref, ok := strings.CutPrefix(c.HostConfig.NetworkMode, "container:"); ok && (removed[ref] || removedNames[ref]) {
			warn[RemoveWarnNetworkNamespace] = true
		}
	}
	// Without the networks of a container nothing is known about it.
	blind := slices.ContainsFunc(remaining, func(c dockeredit.ContainerSummary) bool { return c.NetworkSettings == nil })

	def, defErr := s.definition(p)
	if defErr != nil {
		s.log.Warn("compose remove: deployed state unreadable; networks and volumes stay", "stack", p.Name, "error", defErr)
	}
	otherNetworks, otherVolumes, unchecked, err := s.foreignExternals(p.Name)
	if err != nil {
		return nil, err
	}
	plan.Unchecked = unchecked
	if len(unchecked) > 0 {
		warn[RemoveWarnReferences] = true
	}

	networks, err := s.engine.NetworkList(ctx)
	if err != nil {
		return nil, dockerError(err)
	}
	for _, n := range networks {
		if n.Labels[labelProject] != p.Name {
			continue
		}
		if !reContainerID.MatchString(n.ID) || !reResourceName.MatchString(n.Name) || len(plan.Networks) >= maxRemoveNetworks {
			return nil, fail(CodeConflict, "", errors.New("networks of the project not usable"))
		}
		refers := func(c dockeredit.ContainerSummary) bool { return dockeredit.RefersToNetwork(c, n.Name, n.ID) }
		external, defined := def.networks[n.Name]
		r := plannedResource{ID: n.ID, Name: n.Name}
		switch {
		case external || otherNetworks[n.Name]:
			r.Reason = KeepExternal
		case defErr != nil:
			r.Reason = KeepUnreadable
		case blind:
			r.Reason = KeepInUse
		// The label alone is not enough: a project of the same name made
		// elsewhere carries it too.
		case !defined && !slices.ContainsFunc(leaving, refers):
			r.Reason = KeepNotOwned
		case slices.ContainsFunc(remaining, refers):
			r.Reason = KeepInUse
		default:
			r.Remove = true
		}
		plan.Networks = append(plan.Networks, r)
	}
	slices.SortFunc(plan.Networks, func(x, y plannedResource) int { return strings.Compare(x.Name, y.Name) })

	// Volumes: those of the deployed state and those on own containers.
	candidates := maps.Clone(mounted)
	for n := range def.volumes {
		candidates[n] = true
	}
	for _, name := range slices.Sorted(maps.Keys(candidates)) {
		if reAnonymousVolume.MatchString(name) {
			warn[RemoveWarnAnonymous] = true
			continue
		}
		if !reResourceName.MatchString(name) || len(plan.Volumes) >= maxRemoveVolumes {
			return nil, fail(CodeConflict, "", errors.New("volumes of the project not usable"))
		}
		v, err := s.volume(ctx, name)
		if err != nil {
			return nil, dockerError(err)
		}
		if v == nil {
			continue
		}
		r := plannedResource{Name: name}
		hash, identified := dockeredit.VolumeFingerprint(v)
		switch {
		case def.volumes[name] || otherVolumes[name]:
			r.Reason = KeepExternal
		case !deleteVolumes:
			r.Reason = KeepChosen
		case defErr != nil:
			r.Reason = KeepUnreadable
		case v.Labels[labelProject] != p.Name || v.Driver != "local" || len(v.Options) != 0 || !identified:
			r.Reason = KeepNotOwned
		case slices.ContainsFunc(remaining, func(c dockeredit.ContainerSummary) bool { return mounts(c, name) }):
			r.Reason = KeepInUse
		default:
			r.Remove, r.Fingerprint = true, hash
			warn[RemoveWarnDataLoss] = true
		}
		plan.Volumes = append(plan.Volumes, r)
	}
	if len(plan.Containers) > 0 {
		warn[RemoveWarnContainerData] = true
	}
	plan.warnings = append(plan.warnings, slices.Sorted(maps.Keys(warn))...)
	return plan, nil
}

func mounts(c dockeredit.ContainerSummary, volume string) bool {
	return slices.ContainsFunc(c.Mounts, func(m dockeredit.SummaryMount) bool { return m.Name == volume })
}

func removeState(state string) string {
	if slices.Contains(dockeredit.StackRemoveStates(), state) {
		return state
	}
	return "other"
}

// RemovePreview plans the removal of a stack and issues the confirmation it
// needs. Every elevated admin may.
func (s *Service) RemovePreview(ctx context.Context, actor string, grantHash [sha256.Size]byte, name string,
	in RemovePreviewRequest, ev *AuditEvent) (RemovePreview, error) {
	var none RemovePreview
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	if in.DeleteVolumes == nil {
		return none, fail(CodeBadRequest, "", nil)
	}
	ev.DeleteVolumes = *in.DeleteVolumes
	a, err := s.account(actor, CodeFileReadonly)
	if err != nil {
		return none, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return none, err
	}
	p, _, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	plan, err := s.planRemoval(ctx, a, p, *in.DeleteVolumes)
	if err != nil {
		return none, err
	}
	if plan.empty() {
		return none, fail(CodeNoChanges, "", nil)
	}
	calls, err := plan.calls()
	if err != nil {
		return none, fail(CodeInternal, "", err)
	}
	s.nonces.Drop(func(n *dockeredit.Plan) bool { return n.Kind == kindRemove && n.User == a.name && n.Name == name })
	nonce, expires, err := s.nonces.Issue(&dockeredit.Plan{Kind: kindRemove, User: a.name, GrantHash: grantHash,
		ContainerID: name, Name: name, PlanHash: plan.digest(), Compose: plan.DeleteVolumes}, s.now())
	if err != nil {
		return none, fail(CodeTooManyConfirmations, "", err)
	}
	out := RemovePreview{Name: name, DeleteVolumes: plan.DeleteVolumes, Containers: []RemoveContainer{},
		Networks: []RemoveResource{}, Volumes: []RemoveResource{}, Warnings: plan.warnings,
		UncheckedStacks: plan.Unchecked, Calls: calls, KeepsState: !plan.Owner,
		ConfirmNonce: nonce, ExpiresAt: expires.UTC()}
	for _, c := range slices.Concat(plan.Containers, plan.others) {
		out.Containers = append(out.Containers, RemoveContainer{c.Service, c.Name, c.Class, c.State, c.StopTimeout})
	}
	for _, n := range plan.Networks {
		out.Networks = append(out.Networks, RemoveResource{n.Name, n.Remove, n.Reason})
	}
	for _, v := range plan.Volumes {
		out.Volumes = append(out.Volumes, RemoveResource{v.Name, v.Remove, v.Reason})
	}
	return out, nil
}

// Remove starts the removal a preview confirmed, if nothing changed.
func (s *Service) Remove(ctx context.Context, actor string, grantHash [sha256.Size]byte, name string,
	in RemoveRequest, ev *AuditEvent, record func(AuditEvent) error) (DeployResult, error) {
	var none DeployResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	nonce, err := s.nonces.Take(in.ConfirmNonce, actor, grantHash, kindRemove, name, s.now())
	if err != nil {
		return none, fail(CodeDenied, "", err)
	}
	deleteVolumes, ok := nonce.Compose.(bool)
	if !ok {
		return none, fail(CodeInternal, "", errors.New("nonce without removal"))
	}
	ev.DeleteVolumes = deleteVolumes
	if in.ConfirmName != name {
		return none, fail(CodeDenied, "", errors.New("confirmation name mismatch"))
	}
	a, p, release, err := s.openStack(actor, name, ev)
	if err != nil {
		return none, err
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	plan, err := s.planRemoval(ctx, a, p, deleteVolumes)
	if err != nil {
		return none, err
	}
	if plan.digest() != nonce.PlanHash {
		return none, fail(CodeConflict, "", errors.New("removal changed since the preview"))
	}

	var objects []JobObject
	for _, c := range plan.Containers {
		objects = append(objects, JobObject{Kind: ObjectContainer, Name: c.Name})
		ev.Containers = append(ev.Containers, c.ID)
	}
	for _, c := range plan.others {
		objects = append(objects, JobObject{Kind: ObjectContainer, Name: c.Name, Result: ResultKept})
	}
	for kind, list := range [][]plannedResource{plan.Networks, plan.Volumes} {
		for _, r := range list {
			o := JobObject{Kind: []string{ObjectNetwork, ObjectVolume}[kind], Name: r.Name}
			if !r.Remove {
				o.Result = ResultKept
			}
			objects = append(objects, o)
		}
	}
	base := *ev
	out, err := s.startOp(KindRemove, PhaseStopping, a.name, name, objects, ev, record, release,
		func(ctx context.Context, j *job) opEnd { return s.runRemove(ctx, j, base, plan) })
	started = err == nil
	return out, err
}

// runRemove stops, then removes containers, networks and volumes. The objects
// of j are in the order of the plan, ev is the event of the request.
func (s *Service) runRemove(ctx context.Context, j *job, ev AuditEvent, plan *removalPlan) opEnd {
	ended := func(outcome, reason string) opEnd {
		return opEnd{outcome: outcome, reason: reason, change: func(p *project) { p.LastOutcome = outcome }}
	}
	// A failed stop starts again what the job stopped; nothing is removed yet.
	var stopped []plannedContainer
	for _, c := range plan.Containers {
		if ctx.Err() != nil {
			return ended(JobInterrupted, "")
		}
		if !running(c.State) {
			continue
		}
		err := s.stopContainer(ctx, c.ID, c.StopTimeout)
		if err == nil || errors.Is(err, dockeredit.ErrNotFound) {
			stopped = append(stopped, c)
			continue
		}
		if ctx.Err() != nil {
			return ended(JobInterrupted, "")
		}
		s.log.Warn("compose remove: stop failed", "stack", j.stack, "container", c.ID, "error", err)
		out := ended(JobFailed, JobReasonStop)
		// Also the one whose stop failed may have stopped. One that does not
		// start again does not keep the others stopped.
		for _, c := range slices.Backward(append(stopped, c)) {
			if err := s.startContainer(ctx, c.ID); err != nil && !errors.Is(err, dockeredit.ErrNotFound) {
				s.log.Error("compose remove: restart failed", "stack", j.stack, "container", c.ID, "error", err)
				if out.outcome != JobRemovePartial {
					j.note(NoteRestartFailed)
					out = ended(JobRemovePartial, JobReasonStop)
				}
			}
		}
		return out
	}

	j.set(func() { j.phase = PhaseRemoving })
	// record is the audit written right before one network or volume goes.
	record := func(op string, names func(*AuditEvent)) func() error {
		return func() error {
			e := ev
			e.Operation, e.Outcome, e.User, e.JobID = op+startSuffix, OutcomeSuccess, j.user, j.id
			names(&e)
			return s.auditSync(e)
		}
	}
	failed := false
	i := 0
	for _, c := range plan.Containers {
		if ctx.Err() != nil {
			return ended(JobRemovePartial, "")
		}
		cctx, cancel := context.WithTimeout(ctx, engineTimeout*6)
		err := s.engine.ContainerRemoveKeepVolumes(cctx, c.ID)
		cancel()
		switch {
		case err == nil:
			j.result(i, ResultRemoved)
		case errors.Is(err, dockeredit.ErrNotFound):
			j.result(i, ResultAlreadyGone)
		default:
			s.log.Warn("compose remove: container not removed", "stack", j.stack, "container", c.ID, "error", err)
			j.result(i, ResultFailed)
			return ended(JobRemovePartial, JobReasonRemove)
		}
		i++
	}
	i += len(plan.others)
	for _, n := range plan.Networks {
		if ctx.Err() != nil {
			return ended(JobRemovePartial, "")
		}
		if n.Remove {
			result := s.removeNetwork(ctx, j.stack, n,
				record(OpNetworkRemove, func(e *AuditEvent) { e.Networks = []string{n.Name} }))
			j.result(i, result)
			if result != ResultRemoved && result != ResultAlreadyGone {
				j.note(NoteNetworkKept)
				failed = true
			}
		}
		i++
	}
	for _, v := range plan.Volumes {
		if ctx.Err() != nil {
			return ended(JobRemovePartial, "")
		}
		if v.Remove {
			result := s.removeVolume(ctx, j.stack, v,
				record(OpVolumeRemove, func(e *AuditEvent) { e.Volumes = []string{v.Name} }))
			j.result(i, result)
			if result != ResultRemoved && result != ResultAlreadyGone {
				j.note(NoteVolumeKept)
				failed = true
			}
		}
		i++
	}
	out := ended(JobRemoved, "")
	// The owner's removal ends the deployed state, unless something that was
	// to go is left: without the state it could not be removed any more.
	if plan.Owner && !failed {
		out.change = func(p *project) { p.LastOutcome, p.Deployed, p.Takeover = JobRemoved, nil, nil }
	}
	return out
}

// removeNetwork looks at the network again right before deleting it by its ID:
// unchanged, empty and referenced by no container. It stays if record fails.
func (s *Service) removeNetwork(ctx context.Context, stack string, n plannedResource, record func() error) string {
	ctx, cancel := context.WithTimeout(ctx, engineTimeout*6)
	defer cancel()
	gone := func(err error) string {
		if errors.Is(err, dockeredit.ErrNotFound) {
			return ResultAlreadyGone
		}
		s.log.Warn("compose remove: network not removed", "stack", stack, "network", n.ID, "error", err)
		return ResultFailed
	}
	raw, err := s.engine.NetworkInspect(ctx, n.ID)
	if err != nil {
		return gone(err)
	}
	var now existingNetwork
	if err := json.Unmarshal(raw, &now); err != nil {
		return gone(err)
	}
	if now.ID != n.ID || now.Name != n.Name || now.Labels[labelProject] != stack || len(now.Containers) != 0 {
		return ResultKept
	}
	all, err := s.engine.ContainerList(ctx)
	if err != nil || slices.ContainsFunc(all, func(c dockeredit.ContainerSummary) bool {
		return c.NetworkSettings == nil || dockeredit.RefersToNetwork(c, n.Name, n.ID)
	}) {
		return ResultKept
	}
	if err := record(); err != nil {
		s.log.Error("compose remove: network kept, audit not written", "stack", stack, "network", n.ID, "error", err)
		return ResultKept
	}
	if err := s.engine.NetworkRemove(ctx, n.ID); err != nil {
		return gone(err)
	}
	return ResultRemoved
}

// removeVolume deletes a volume only while it is the one of the preview and no
// container uses it: Docker removes volumes by name. It stays if record fails.
func (s *Service) removeVolume(ctx context.Context, stack string, v plannedResource, record func() error) string {
	ctx, cancel := context.WithTimeout(ctx, engineTimeout*6)
	defer cancel()
	gone := func(err error) string {
		s.log.Warn("compose remove: volume not removed", "volume", v.Name, "error", err)
		return ResultFailed
	}
	now, err := s.volume(ctx, v.Name)
	if err != nil {
		return gone(err)
	}
	if now == nil {
		return ResultAlreadyGone
	}
	all, err := s.engine.ContainerList(ctx)
	if hash, ok := dockeredit.VolumeFingerprint(now); err != nil || !ok || hash != v.Fingerprint ||
		slices.ContainsFunc(all, func(c dockeredit.ContainerSummary) bool { return mounts(c, v.Name) }) {
		return ResultKept
	}
	if err := record(); err != nil {
		s.log.Error("compose remove: volume kept, audit not written", "stack", stack, "volume", v.Name, "error", err)
		return ResultKept
	}
	switch err := s.engine.VolumeRemove(ctx, v.Name); {
	case errors.Is(err, dockeredit.ErrNotFound):
		return ResultAlreadyGone
	case err != nil:
		return gone(err)
	}
	return ResultRemoved
}
