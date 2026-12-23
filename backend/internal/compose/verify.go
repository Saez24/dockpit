package compose

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The success of a deployment (SC-13): every service of the selected profiles
// has all its containers running and healthy without a restart for a while, or
// ended with code 0 where no restart is meant. "--wait" of Compose is not used.
const (
	verifyPoll = time.Second
	stableFor  = 10 * time.Second
)

// expectedService is one service of the checked model.
type expectedService struct {
	name, ref string
	replicas  int
}

func replicas(service object) int {
	for _, v := range []any{obj(service["deploy"])["replicas"], service["scale"]} {
		if n, err := strconv.Atoi(scalarText(v)); err == nil && n >= 0 {
			return min(n, 1000)
		}
	}
	return 1
}

func expectedServices(m *model) []expectedService {
	out := []expectedService{}
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		s := m.services[name]
		out = append(out, expectedService{name: name, ref: unescape(text(s["image"])), replicas: replicas(s)})
	}
	return out
}

// containerState is the part of a container inspect the success needs.
type containerState struct {
	RestartCount int `json:"RestartCount"`
	State        struct {
		Status    string `json:"Status"`
		ExitCode  int    `json:"ExitCode"`
		StartedAt string `json:"StartedAt"`
		Health    *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	HostConfig struct {
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
}

// observation is since when a container runs without a change.
type observation struct {
	started  string
	restarts int
	since    time.Time
}

// judged is the state of one container.
type judged struct {
	state string
	ok    bool
	// settling: fine, but not for long enough yet. terminal: it will not change
	// by itself.
	settling, terminal bool
}

func judge(c containerState, id string, seen map[string]observation, now time.Time) judged {
	policy := c.HostConfig.RestartPolicy.Name
	once := policy == "" || policy == "no" || policy == "on-failure"
	switch c.State.Status {
	case "running":
		if h := c.State.Health; h != nil && h.Status != "" && h.Status != "none" && h.Status != "healthy" {
			delete(seen, id)
			if h.Status == "unhealthy" {
				return judged{state: ServiceUnhealthy}
			}
			return judged{state: ServiceStarting}
		}
		o, ok := seen[id]
		if !ok || o.started != c.State.StartedAt || o.restarts != c.RestartCount {
			o = observation{started: c.State.StartedAt, restarts: c.RestartCount, since: now}
			seen[id] = o
		}
		if now.Sub(o.since) >= stableFor {
			return judged{state: ServiceRunning, ok: true}
		}
		return judged{state: ServiceRunning, settling: true}
	case "exited":
		if c.State.ExitCode == 0 && once {
			return judged{state: ServiceCompleted, ok: true}
		}
		return judged{state: ServiceExited, terminal: policy == "" || policy == "no"}
	case "restarting":
		return judged{state: ServiceRestarting}
	case "created":
		return judged{state: ServiceCreated}
	case "paused":
		return judged{state: ServicePaused}
	case "dead":
		return judged{state: ServiceDead, terminal: true}
	}
	return judged{state: ServiceUnknown}
}

// look reads the state of every expected service once. settling reports that
// all that is missing is time, hopeless that nothing changes by itself.
func (s *Service) look(ctx context.Context, d *deployment, seen map[string]observation) (status []ServiceStatus,
	images map[string]string, pending pendingState, err error) {
	all, err := s.engine.ContainersByLabel(ctx, labelProject+"="+d.job.stack)
	if err != nil {
		return nil, nil, pending, err
	}
	project := &dockerState{project: all}
	own := project.projectOf(d.job.stack, d.plan.Dir, d.confirmed)
	images = map[string]string{}
	now := s.now()
	pending = pendingState{settling: true, hopeless: true}
	status = []ServiceStatus{}
	for _, svc := range d.as.services {
		out := ServiceStatus{Name: svc.name, Expected: svc.replicas, State: ServiceRunning, OK: true}
		if svc.replicas == 0 {
			out.State = ServiceDisabled
		}
		settling, terminal := true, false
		completed, last := 0, ""
		stopped := d.as.stopped(svc.name)
		wanted := ""
		if stopped {
			if wanted, err = s.imageID(ctx, svc.ref); err != nil {
				return nil, nil, pending, err
			}
		}
		for _, c := range own {
			if c.Labels[labelService] != svc.name {
				continue
			}
			raw, err := s.engine.ContainerInspect(ctx, c.ID, false)
			if errors.Is(err, dockeredit.ErrNotFound) {
				continue // replaced just now
			}
			var state containerState
			if err == nil {
				err = json.Unmarshal(raw, &state)
			}
			if err != nil {
				return nil, nil, pending, err
			}
			out.Containers++
			images[svc.name] = c.ImageID
			got := judge(state, c.ID, seen, now)
			if stopped {
				got = judgeStopped(state, !d.as.before[c.ID] || wanted != "" && c.ImageID == wanted)
			}
			out.Restarts = max(out.Restarts, state.RestartCount)
			last = got.state
			if got.state == ServiceCompleted {
				completed++
			}
			if !got.ok {
				if out.OK {
					out.OK, out.State, out.ExitCode = false, got.state, state.State.ExitCode
				}
				settling = settling && got.settling
				terminal = terminal || got.terminal
			}
		}
		switch {
		case svc.replicas == 0:
		case out.Containers < svc.replicas:
			if out.OK {
				out.OK, out.State = false, ServiceMissing
			}
			settling = false
		case out.OK && stopped:
			out.State = last
		case out.OK && completed == out.Containers:
			out.State = ServiceCompleted
		}
		if !out.OK {
			pending.open = true
			pending.settling = pending.settling && settling
			pending.hopeless = pending.hopeless && terminal
		}
		status = append(status, out)
	}
	d.lost = nil
	for _, out := range d.as.lost(d.job.stack, all) {
		d.lost = append(d.lost, out.Name)
		if i := slices.IndexFunc(status, func(s ServiceStatus) bool { return s.Name == out.Name }); i >= 0 {
			if !status[i].OK {
				continue
			}
			status[i] = out
		} else if len(status) < maxModelServices {
			status = append(status, out)
		}
		pending.open, pending.settling, pending.hopeless = true, false, false
	}
	return status, images, pending, nil
}

// pendingState sums up the services that are not fine yet.
type pendingState struct{ open, settling, hopeless bool }

// verify waits until every service succeeded, at most the wait time of the
// check; a container that is fine only needs to stay so gets its time.
func (s *Service) verify(ctx context.Context, d *deployment, report func([]ServiceStatus)) (bool, map[string]string) {
	seen := map[string]observation{}
	deadline := s.now().Add(d.wait)
	tick := time.NewTicker(verifyPoll)
	defer tick.Stop()
	for {
		lctx, cancel := context.WithTimeout(ctx, engineTimeout)
		status, images, pending, err := s.look(lctx, d, seen)
		cancel()
		switch {
		case ctx.Err() != nil:
			return false, nil
		case err != nil:
			s.log.Warn("compose verify", "stack", d.job.stack, "error", err)
		default:
			report(status)
			if !pending.open {
				return true, images
			}
			if pending.hopeless {
				return false, images
			}
		}
		if now := s.now(); !now.Before(deadline) &&
			(err != nil || !pending.settling || !now.Before(deadline.Add(stableFor))) {
			return false, images
		}
		select {
		case <-ctx.Done():
			return false, nil
		case <-tick.C:
		}
	}
}

// parseImageNames reads the tags and digests of an image inspect.
func parseImageNames(raw []byte) (tags, digests []string) {
	var v struct {
		RepoTags    []string `json:"RepoTags"`
		RepoDigests []string `json:"RepoDigests"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil, nil
	}
	bound := func(list []string) []string {
		list = list[:min(len(list), 8)]
		for i := range list {
			list[i] = clipText(list[i])
		}
		return list
	}
	return bound(v.RepoTags), bound(v.RepoDigests)
}
