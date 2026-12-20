package dockeredit

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"
)

// StackServiceStatus projects a deployed service without internal IDs,
// labels, Docker messages or connection details.
type StackServiceStatus struct {
	Service       string `json:"service"`
	ContainerName string `json:"containerName"`
	Image         string `json:"image"`
	State         string `json:"state"`
	Health        string `json:"health"`
	Sync          string `json:"sync"`
}

// StackStatus is the public projection of one stack's stored state.
type StackStatus struct {
	Name                     string               `json:"name"`
	State                    string               `json:"state"`
	Imported                 bool                 `json:"imported,omitempty"`
	Deployed                 bool                 `json:"deployed"`
	DraftDiffersFromDeployed bool                 `json:"draftDiffersFromDeployed"`
	LastOutcome              string               `json:"lastOutcome"`
	Applying                 bool                 `json:"applying"`
	Services                 []StackServiceStatus `json:"services"`
	OrphanedServices         int                  `json:"orphanedServices"`
}

// StackList describes the managed inventory and other Compose projects.
type StackList struct {
	Stacks            []StackStatus `json:"stacks"`
	UnmanagedProjects []string      `json:"unmanagedProjects"`
	DockerUnavailable bool          `json:"dockerUnavailable,omitempty"`
}

type stackListCache struct {
	mu         sync.Mutex
	until      time.Time
	result     StackList
	flight     *stackListFlight
	generation uint64
}

type stackListFlight struct {
	done   chan struct{}
	result StackList
	err    error
}

func (c *stackListCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.until = time.Time{}
}

// ListStacks returns one shared snapshot for the helper's read-only routes.
// Waiters do not trigger additional engine queries or take the job lock.
func (s *Service) ListStacks(ctx context.Context) (StackList, error) {
	if !s.StackAvailable() {
		return StackList{}, editErr(ErrCodeStackUnavailable, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c := &s.stackList
	c.mu.Lock()
	if s.now().Before(c.until) {
		result := c.result
		c.mu.Unlock()
		return cloneStackList(result), nil
	}
	if flight := c.flight; flight != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return StackList{}, editErr(ErrCodeStackUnavailable, ctx.Err())
		case <-flight.done:
			return cloneStackList(flight.result), flight.err
		}
	}
	flight := &stackListFlight{done: make(chan struct{})}
	c.flight = flight
	generation := c.generation
	c.mu.Unlock()

	flight.result, flight.err = s.loadStackList(ctx)
	c.mu.Lock()
	if flight.err == nil && generation == c.generation {
		c.result = flight.result
		c.until = s.now().Add(2 * time.Second)
	}
	c.flight = nil
	close(flight.done)
	c.mu.Unlock()
	return cloneStackList(flight.result), flight.err
}

func cloneStackList(result StackList) StackList {
	result.Stacks = slices.Clone(result.Stacks)
	for i := range result.Stacks {
		result.Stacks[i].Services = slices.Clone(result.Stacks[i].Services)
	}
	result.UnmanagedProjects = slices.Clone(result.UnmanagedProjects)
	return result
}

// StatusStack shares the same Docker snapshot as ListStacks.
func (s *Service) StatusStack(ctx context.Context, name string) (StackStatus, error) {
	if !ValidStackName(name) {
		return StackStatus{}, editErr(ErrCodeStackNotFound, nil)
	}
	list, err := s.ListStacks(ctx)
	if err != nil {
		return StackStatus{}, err
	}
	for _, item := range list.Stacks {
		if item.Name == name {
			if item.State == "broken" {
				return StackStatus{}, editErr(ErrCodeStackStorage, nil)
			}
			return item, nil
		}
	}
	if _, err := s.stacks.root.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		return StackStatus{}, editErr(ErrCodeStackStorage, err)
	}
	return StackStatus{}, editErr(ErrCodeStackNotFound, nil)
}

func (s *Service) loadStackList(ctx context.Context) (StackList, error) {
	containers, dockerErr := s.stackInventory(ctx)
	result := StackList{Stacks: []StackStatus{}, UnmanagedProjects: []string{}, DockerUnavailable: dockerErr != nil}
	projectContainers := make(map[string][]StackContainer)
	for _, ct := range containers {
		name := ct.Labels[composeProjectLabel]
		if ValidComposeProject(name) {
			projectContainers[name] = append(projectContainers[name], ct)
		}
	}
	backups := s.stackBackupNames()
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	entries, err := stackEntries(st.root)
	if err != nil {
		return StackList{}, editErr(ErrCodeStackUnavailable, err)
	}
	managed := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !ValidStackName(name) {
			st.reportForeign(name)
			continue
		}
		managed[name] = true
		rows := slices.DeleteFunc(projectContainers[name], func(ct StackContainer) bool {
			return keptStackBackup(backups, ct)
		})
		result.Stacks = append(result.Stacks, st.stackStatus(name, rows, dockerErr == nil))
	}
	slices.SortFunc(result.Stacks, func(a, b StackStatus) int { return strings.Compare(a.Name, b.Name) })
	for name, rows := range projectContainers {
		if managed[name] {
			continue
		}
		for _, ct := range rows {
			if ct.Labels[dockpitStackLabel] != name {
				result.UnmanagedProjects = append(result.UnmanagedProjects, name)
				break
			}
		}
	}
	slices.Sort(result.UnmanagedProjects)
	result.UnmanagedProjects = result.UnmanagedProjects[:min(len(result.UnmanagedProjects), maxStackCount)]
	return result, nil
}

func (s *Service) stackInventory(ctx context.Context) ([]StackContainer, error) {
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return nil, errors.New("stack engine unavailable")
	}
	result, err := engine.ContainersByLabel(ctx, composeProjectLabel)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (st *stackStore) stackStatus(name string, containers []StackContainer, engineOK bool) StackStatus {
	status := StackStatus{Name: name, State: "broken", Services: []StackServiceStatus{}}
	root, err := st.open(name)
	if err != nil {
		return status
	}
	defer root.Close()
	meta, err := readStackMetadata(root, name)
	if err != nil {
		return status
	}
	applying, err := stackFiles(root, meta)
	if err != nil || st.broken[name] {
		return status
	}
	status.State = "ok"
	status.Deployed = meta.DeployedRevision != ""
	status.Imported = meta.Adopted != nil
	status.DraftDiffersFromDeployed = meta.DraftRevision != meta.DeployedRevision
	status.LastOutcome = meta.LastOutcome
	status.Applying = applying
	if engineOK {
		if meta.Adopted != nil && !status.Deployed {
			status.Services = importedStackServiceStatuses(name, meta.Adopted, containers)
		} else {
			status.Services, status.OrphanedServices = stackServiceStatuses(name, meta.DeployedServices, containers)
			if meta.Adopted != nil {
				status.OrphanedServices += len(importedStackServiceStatuses(name, meta.Adopted, containers))
			}
		}
	}
	return status
}

func stackServiceStatuses(name string, deployed []deployedStackService, containers []StackContainer) ([]StackServiceStatus, int) {
	current := make(map[string][]StackContainer)
	var orphaned int
	for _, ct := range containers {
		service := ct.Labels[composeServiceLabel]
		if ct.Labels[composeProjectLabel] != name || ct.Labels[dockpitStackLabel] != name ||
			!reStackService.MatchString(service) || hasSwarmLabel(ct.Labels) {
			continue
		}
		current[service] = append(current[service], ct)
		orphaned++
	}
	statuses := make([]StackServiceStatus, 0, len(deployed))
	for _, service := range deployed {
		s := StackServiceStatus{
			Service: service.Service, ContainerName: service.ContainerName, Image: service.Image,
			State: "missing", Health: "none", Sync: "unknown",
		}
		if reImageID.MatchString(s.Image) {
			s.Image = "" // A local image ID is not a displayable reference.
		}
		rows := current[service.Service]
		orphaned -= len(rows)
		if len(rows) == 1 {
			ct := rows[0]
			s.State = stackContainerState(ct.State)
			s.Health = stackContainerHealth(ct.Status)
			if hash := ct.Labels[composeHashLabel]; hash != "" && ct.ImageID != "" {
				s.Sync = "drift"
				if hash == service.ConfigHash && ct.ImageID == service.ImageID {
					s.Sync = "in_sync"
				}
			}
		}
		statuses = append(statuses, s)
	}
	return statuses, orphaned
}

// importedStackServiceStatuses shows current pinned services without
// claiming that their configuration matches the uploaded draft.
func importedStackServiceStatuses(name string, adopted *stackAdoption, containers []StackContainer) []StackServiceStatus {
	statuses := []StackServiceStatus{}
	seen := make(map[string]bool, len(adopted.Containers))
	for _, ct := range containers {
		service := ct.Labels[composeServiceLabel]
		_, hasDockpit := ct.Labels[dockpitStackLabel]
		if ct.ID == "" || ct.Labels[composeProjectLabel] != name || hasDockpit || hasSwarmLabel(ct.Labels) || adopted.Containers[service] != ct.ID || seen[service] {
			continue
		}
		containerName := stackContainerName(ct)
		if containerName == "" || ReservedName(containerName) {
			continue
		}
		image := ct.Image
		if !ValidImageRef(image) || reImageID.MatchString(image) {
			image = ""
		}
		seen[service] = true
		statuses = append(statuses, StackServiceStatus{
			Service: service, ContainerName: containerName, Image: image,
			State: stackContainerState(ct.State), Health: stackContainerHealth(ct.Status), Sync: "unknown",
		})
	}
	slices.SortFunc(statuses, func(a, b StackServiceStatus) int { return strings.Compare(a.Service, b.Service) })
	return statuses
}

func hasSwarmLabel(labels map[string]string) bool {
	for label := range labels {
		if swarmLabelKey(label) {
			return true
		}
	}
	return false
}

func stackContainerState(state string) string {
	switch state {
	case "running", "exited", "created", "paused", "restarting", "removing", "dead":
		return state
	default:
		return "missing"
	}
}

func stackContainerHealth(status string) string {
	if strings.HasPrefix(status, "Up ") {
		switch {
		case strings.HasSuffix(status, " (healthy)"):
			return "healthy"
		case strings.HasSuffix(status, " (unhealthy)"):
			return "unhealthy"
		case strings.HasSuffix(status, " (health: starting)"):
			return "starting"
		}
	}
	return "none"
}
