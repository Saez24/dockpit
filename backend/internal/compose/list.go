package compose

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const (
	labelProject    = "com.docker.compose.project"
	labelWorkingDir = "com.docker.compose.project.working_dir"
	labelOneoff     = "com.docker.compose.oneoff"
	maxForeign      = 200
	engineTimeout   = 5 * time.Second
)

var reForeignName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)

// List returns the registered projects and the other Compose projects of the
// host. It reads no file, only metadata (SC-4).
func (s *Service) List(ctx context.Context) (ListResult, error) {
	out := ListResult{Availability: s.Availability(ctx), Projects: []Project{}}
	names, err := s.store.names()
	if err != nil {
		return out, fail(CodeStorage, "", err)
	}
	var containers []dockeredit.StackContainer
	ectx, cancel := context.WithTimeout(ctx, engineTimeout)
	defer cancel()
	if s.engine != nil {
		containers, err = s.engine.ContainersByLabel(ectx, labelProject)
	}
	if s.engine == nil || err != nil {
		out.DockerUnavailable, containers = true, nil
		if err != nil {
			s.log.Warn("compose list: containers", "error", err)
		}
	}
	byProject := map[string][]dockeredit.StackContainer{}
	for _, c := range containers {
		if !strings.EqualFold(c.Labels[labelOneoff], "True") {
			byProject[c.Labels[labelProject]] = append(byProject[c.Labels[labelProject]], c)
		}
	}
	for _, name := range names {
		entry := Project{Name: name, Registered: true, FileState: FileStorageInvalid}
		p, _, err := s.store.load(name)
		dir := ""
		if err != nil {
			s.log.Warn("compose list: project", "error", err)
		} else {
			entry.Dir, entry.File, entry.Owner, entry.LastOutcome = p.Dir, p.File, p.OwnerName, p.LastOutcome
			entry.FileState, dir = s.fileState(p), p.Dir
		}
		for _, c := range byProject[name] {
			if dir != "" && c.Labels[labelWorkingDir] != dir {
				entry.ForeignContainers++
				continue
			}
			count(&entry.Containers, c)
		}
		delete(byProject, name)
		entry.State = state(entry.Containers, out.DockerUnavailable)
		out.Projects = append(out.Projects, entry)
	}
	var others []string
	for name := range byProject {
		if reForeignName.MatchString(name) {
			others = append(others, name)
		}
	}
	slices.Sort(others)
	for _, name := range others[:min(len(others), maxForeign)] {
		entry := Project{Name: name, Adoptable: ValidName(name)}
		for _, c := range byProject[name] {
			count(&entry.Containers, c)
		}
		entry.State = state(entry.Containers, false)
		out.Projects = append(out.Projects, entry)
	}
	return out, nil
}

func count(n *Containers, c dockeredit.StackContainer) {
	n.Total++
	if c.State == "running" {
		n.Running++
	}
}

func state(n Containers, unknown bool) string {
	switch {
	case unknown:
		return StateUnknown
	case n.Total == 0:
		return StateNotDeployed
	case n.Running == n.Total:
		return StateRunning
	case n.Running == 0:
		return StateStopped
	}
	return StatePartial
}

// fileState is the state of the files of p, from their metadata only.
func (s *Service) fileState(p *project) string {
	m, err := s.fs.stat(p.Dir, p.File)
	switch {
	case err != nil:
		return FileMissing
	case !m.ownedBy(p.OwnerUID):
		return FileOwnerChanged
	case !m.fileExists:
		return FileMissing
	}
	return FileOK
}
