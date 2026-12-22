package compose

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Stop and start of the own containers of a stack through the engine (spec
// §11). Foreign containers with the same project label are named, not touched.

const (
	labelDependsOn = "com.docker.compose.depends_on"
	// maxOwnContainers bounds the containers one job works on.
	maxOwnContainers = 64
	// dependencyWait bounds the wait for a dependency that has to be healthy
	// or completed before its dependents start.
	dependencyWait = 60 * time.Second
	// stopMargin is what the engine may need beyond the stop timeout.
	stopMargin = 15 * time.Second
)

// Conditions of depends_on that Compose waits for.
const (
	dependsHealthy   = "service_healthy"
	dependsCompleted = "service_completed_successfully"
)

// projectContainers are the containers with the project label of a stack.
type projectContainers struct {
	// own are in start order, dependencies first.
	own, foreign, oneoff []dockeredit.StackContainer
}

func (s *Service) projectContainers(ctx context.Context, p *project) (*projectContainers, error) {
	if s.engine == nil {
		return nil, dockerError(errors.New("no engine"))
	}
	all, err := s.engine.ContainersByLabel(ctx, labelProject+"="+p.Name)
	if err != nil {
		return nil, dockerError(err)
	}
	out := &projectContainers{}
	state := &dockerState{}
	for _, c := range all {
		// The label filter is checked again.
		if c.Labels[labelProject] != p.Name {
			continue
		}
		if !reContainerID.MatchString(c.ID) || !reResourceName.MatchString(containerName(c.Names)) {
			return nil, dockerError(errors.New("container list: invalid id or name"))
		}
		if oneoff(c) {
			out.oneoff = append(out.oneoff, c)
		} else {
			state.project = append(state.project, c)
		}
	}
	byName := func(a, b dockeredit.StackContainer) int {
		return strings.Compare(containerName(a.Names), containerName(b.Names))
	}
	out.own, out.foreign = state.split(p.Dir, p.takeoverIDs())
	if len(out.own) > maxOwnContainers || len(out.foreign)+len(out.oneoff) > maxForeign {
		return nil, fail(CodeConflict, "", errors.New("too many containers"))
	}
	slices.SortFunc(out.own, byName)
	slices.SortFunc(out.foreign, byName)
	slices.SortFunc(out.oneoff, byName)
	out.own = startOrder(out.own)
	return out, nil
}

// dependencies reads the label "service:condition:restart,…" of Compose.
func dependencies(c dockeredit.StackContainer) map[string]string {
	out := map[string]string{}
	for _, entry := range strings.Split(c.Labels[labelDependsOn], ",") {
		parts := strings.Split(entry, ":")
		if parts[0] == "" {
			continue
		}
		condition := ""
		if len(parts) > 1 {
			condition = parts[1]
		}
		out[parts[0]] = condition
	}
	return out
}

// startOrder puts the containers of dependencies before those of their
// dependents; the order within a service and between independent ones stays.
// A cycle, which Compose refuses, is cut.
func startOrder(list []dockeredit.StackContainer) []dockeredit.StackContainer {
	services := map[string][]dockeredit.StackContainer{}
	for _, c := range list {
		services[c.Labels[labelService]] = append(services[c.Labels[labelService]], c)
	}
	out := make([]dockeredit.StackContainer, 0, len(list))
	seen := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		if seen[name] || services[name] == nil {
			return
		}
		seen[name] = true
		for _, c := range services[name] {
			for _, dep := range slices.Sorted(maps.Keys(dependencies(c))) {
				visit(dep)
			}
		}
		out = append(out, services[name]...)
	}
	for _, name := range slices.Sorted(maps.Keys(services)) {
		visit(name)
	}
	return out
}

func active(c dockeredit.StackContainer) bool {
	return c.State == "running" || c.State == "restarting" || c.State == "paused"
}

// containerObjects lists the own containers of a job, pending, and the others,
// kept.
func containerObjects(own []dockeredit.StackContainer, others ...[]dockeredit.StackContainer) []JobObject {
	out := []JobObject{}
	for _, c := range own {
		out = append(out, JobObject{Kind: ObjectContainer, Name: containerName(c.Names)})
	}
	for _, list := range others {
		for _, c := range list {
			out = append(out, JobObject{Kind: ObjectContainer, Name: containerName(c.Names), Result: ResultKept})
		}
	}
	return out
}

// openStack is the gate of stop, start and removal: the admin, the rate, the
// job lock and the registration.
func (s *Service) openStack(actor, name string, ev *AuditEvent) (account, *project, func(), error) {
	var none account
	if !ValidName(name) {
		return none, nil, nil, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	a, err := s.account(actor, CodeFileReadonly)
	if err != nil {
		return none, nil, nil, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return none, nil, nil, err
	}
	release, err := s.acquire(name)
	if err != nil {
		return none, nil, nil, err
	}
	p, _, err := s.load(name)
	if err != nil {
		release()
		return none, nil, nil, err
	}
	newEvent(ev, name, p)
	return a, p, release, nil
}

// stopTimeouts reads the stop timeout of every container.
func (s *Service) stopTimeouts(ctx context.Context, list []dockeredit.StackContainer) (map[string]int, error) {
	out := map[string]int{}
	for _, c := range list {
		raw, err := s.engine.ContainerInspect(ctx, c.ID, false)
		if errors.Is(err, dockeredit.ErrNotFound) {
			return nil, fail(CodeConflict, "", err)
		}
		if err != nil {
			return nil, dockerError(err)
		}
		out[c.ID] = dockeredit.StopTimeout(raw)
	}
	return out, nil
}

func (s *Service) stopContainer(ctx context.Context, id string, timeout int) error {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second+stopMargin)
	defer cancel()
	return s.engine.ContainerStop(ctx, id, timeout)
}

func (s *Service) startContainer(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, engineTimeout*6)
	defer cancel()
	return s.engine.ContainerStart(ctx, id)
}

// StopStack stops the running own containers, dependents first. Every elevated
// admin may; no file is read.
func (s *Service) StopStack(ctx context.Context, actor, name string, ev *AuditEvent,
	record func(AuditEvent) error) (DeployResult, error) {
	var none DeployResult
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
	containers, err := s.projectContainers(ctx, p)
	if err != nil {
		return none, err
	}
	order := slices.Clone(containers.own)
	slices.Reverse(order)
	timeouts, err := s.stopTimeouts(ctx, order)
	if err != nil {
		return none, err
	}
	for _, c := range order {
		ev.Containers = append(ev.Containers, c.ID)
	}
	out, err := s.startOp(KindStop, PhaseStopping, a.name, name,
		containerObjects(order, containers.foreign, containers.oneoff), ev, record, release,
		func(ctx context.Context, j *job) opEnd {
			failed := false
			for i, c := range order {
				switch {
				case ctx.Err() != nil:
					return stoppedBy(ctx)
				case !active(c):
					j.result(i, ResultUnchanged)
					continue
				}
				switch err := s.stopContainer(ctx, c.ID, timeouts[c.ID]); {
				case err == nil:
					j.result(i, ResultStopped)
				case errors.Is(err, dockeredit.ErrNotFound):
					j.result(i, ResultAlreadyGone)
				case ctx.Err() != nil:
					return stoppedBy(ctx)
				default:
					// The others are still to be stopped.
					s.log.Warn("compose stop", "stack", name, "container", c.ID, "error", err)
					j.result(i, ResultFailed)
					failed = true
				}
			}
			if failed {
				return opEnd{outcome: JobFailed, reason: JobReasonStop}
			}
			return opEnd{outcome: JobApplied}
		})
	started = err == nil
	return out, err
}

// StartStack starts the own containers that do not run, dependencies first. Their
// mounts and volume options are judged by the deny rules of §7 before.
func (s *Service) StartStack(ctx context.Context, actor, name string, ev *AuditEvent,
	record func(AuditEvent) error) (DeployResult, error) {
	var none DeployResult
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
	if err := s.mayUseState(ctx, a, p); err != nil {
		return none, err
	}
	containers, err := s.projectContainers(ctx, p)
	if err != nil {
		return none, err
	}
	order := containers.own
	if err := s.startable(ctx, a, order); err != nil {
		return none, err
	}
	for _, c := range order {
		ev.Containers = append(ev.Containers, c.ID)
	}
	out, err := s.startOp(KindStart, PhaseStarting, a.name, name,
		containerObjects(order, containers.foreign, containers.oneoff), ev, record, release,
		func(ctx context.Context, j *job) opEnd {
			failed := opEnd{outcome: JobFailed, reason: JobReasonStart}
			for i, c := range order {
				switch {
				case ctx.Err() != nil:
					return stoppedBy(ctx)
				// A paused one is not resumed, and the engine refuses to start it.
				case active(c):
					j.result(i, ResultUnchanged)
					continue
				}
				err := s.waitDependencies(ctx, c, order)
				// Again: a link or a volume may have changed while the job
				// started and waited for others.
				if err == nil {
					err = s.startable(ctx, a, []dockeredit.StackContainer{c})
				}
				if err == nil {
					err = s.startContainer(ctx, c.ID)
				}
				switch {
				case err == nil:
					j.result(i, ResultStarted)
				case ctx.Err() != nil:
					return stoppedBy(ctx)
				default:
					// Dependents would start without it.
					s.log.Warn("compose start", "stack", name, "container", c.ID, "error", err)
					j.result(i, ResultFailed)
					return failed
				}
			}
			return opEnd{outcome: JobApplied}
		})
	started = err == nil
	return out, err
}

// waitDependencies waits for the dependencies of c that have to be healthy or
// completed.
func (s *Service) waitDependencies(ctx context.Context, c dockeredit.StackContainer,
	all []dockeredit.StackContainer) error {
	deps := dependencies(c)
	ctx, cancel := context.WithTimeout(ctx, dependencyWait)
	defer cancel()
	tick := time.NewTicker(verifyPoll)
	defer tick.Stop()
	for _, other := range all {
		condition := deps[other.Labels[labelService]]
		if condition != dependsHealthy && condition != dependsCompleted {
			continue
		}
		for {
			raw, err := s.engine.ContainerInspect(ctx, other.ID, false)
			if err != nil {
				return err
			}
			var state containerState
			if err := json.Unmarshal(raw, &state); err != nil {
				return err
			}
			st := state.State
			if condition == dependsHealthy && st.Health != nil && st.Health.Status == "healthy" ||
				condition == dependsCompleted && st.Status == "exited" && st.ExitCode == 0 {
				break
			}
			if st.Status == "exited" || st.Status == "dead" || st.Health != nil && st.Health.Status == "unhealthy" {
				return errors.New("dependency did not succeed")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
		}
	}
	return nil
}

// startInspect is what starting a container mounts.
type startInspect struct {
	Mounts []struct {
		Type   string `json:"Type"`
		Name   string `json:"Name"`
		Source string `json:"Source"`
	} `json:"Mounts"`
	HostConfig struct {
		Mounts []struct {
			Type          string `json:"Type"`
			Source        string `json:"Source"`
			VolumeOptions *struct {
				Subpath      string `json:"Subpath"`
				DriverConfig *struct {
					Name    string            `json:"Name"`
					Options map[string]string `json:"Options"`
				} `json:"DriverConfig"`
			} `json:"VolumeOptions"`
		} `json:"Mounts"`
	} `json:"HostConfig"`
}

// startable refuses a start whose bind sources or volume options are on the
// deny list by now: a link or a volume may have changed since the deployment.
func (s *Service) startable(ctx context.Context, a account, list []dockeredit.StackContainer) error {
	r, err := s.resolver(a.uid)
	if err != nil {
		return err
	}
	var f findings
	for _, c := range list {
		if active(c) {
			continue
		}
		raw, err := s.engine.ContainerInspect(ctx, c.ID, false)
		if errors.Is(err, dockeredit.ErrNotFound) {
			return fail(CodeConflict, "", err)
		}
		if err != nil {
			return dockerError(err)
		}
		var in startInspect
		if err := json.Unmarshal(raw, &in); err != nil {
			return dockerError(errors.New("container inspect not readable"))
		}
		service := clipText(c.Labels[labelService])
		judge := func(p string) {
			_, code := r.resolve(p)
			finding := Finding{Code: code, Service: service, Key: "volumes", Path: clipText(p)}
			if code != "" && !slices.Contains(f.list, finding) {
				f.add(finding)
			}
		}
		// options judges a local volume and returns its bind device.
		options := func(volume, driver string, opts map[string]string) string {
			if driver != "" && driver != "local" || len(opts) == 0 {
				return ""
			}
			rule := volumeOptions(opts)
			if rule.code != "" {
				f.add(Finding{Code: rule.code, Service: service, Key: "volumes", Name: clipText(volume)})
				return ""
			}
			for _, p := range rule.paths {
				judge(p)
			}
			for _, p := range []string{rule.bind, rule.device} {
				if p != "" {
					judge(p)
				}
			}
			return rule.bind
		}
		devices := map[string]string{} // volume → bind device
		for _, m := range in.Mounts {
			switch m.Type {
			case "bind":
				judge(m.Source)
			case "volume":
				if !reResourceName.MatchString(m.Name) {
					return dockerError(errors.New("container inspect: invalid volume name"))
				}
				v, err := s.volume(ctx, m.Name)
				if err != nil {
					return dockerError(err)
				}
				if v != nil {
					devices[m.Name] = options(m.Name, v.Driver, v.Options)
				}
			}
		}
		// Docker makes a missing volume anew with these options.
		for _, m := range in.HostConfig.Mounts {
			o := m.VolumeOptions
			if m.Type != "volume" || o == nil {
				continue
			}
			device := devices[m.Source]
			if d := o.DriverConfig; d != nil {
				if made := options(m.Source, d.Name, d.Options); device == "" {
					device = made
				}
			}
			if device != "" && o.Subpath != "" {
				judge(path.Join(device, o.Subpath))
			}
		}
	}
	if len(f.list) > 0 {
		return &Error{Code: CodeInvalid, Findings: f.list}
	}
	return nil
}
