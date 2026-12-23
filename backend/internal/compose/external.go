package compose

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// References from outside (registry spec §6.3, N-15): a container that joined
// the namespace of another by container: loses it when that one is replaced.
// Nothing is changed for it; the run warns and names it.

const (
	// maxReferenceInspects bounds the containers that are looked at, the other
	// two what a warning shows of them.
	maxReferenceInspects = 512
	maxReferenceNames    = 20
	maxReferenceName     = 80
)

// replacedContainers returns the containers of the services of part that the
// run may replace, as far as the check can tell: all with pull "always",
// before the first deployment, with a changed model or recreation; otherwise
// those of another folder and those whose service gets another image.
func (s *Service) replacedContainers(ctx context.Context, m, part *model, d *dockerState, e evaluation,
	p *project, modelHash string, recreated bool) ([]dockeredit.StackContainer, error) {
	all := e.in.Pull == PullAlways || p.Deployed == nil || p.Deployed.ModelHash != modelHash || recreated
	var out []dockeredit.StackContainer
	images := map[string]string{}
	for _, c := range d.project {
		name := c.Labels[labelService]
		if _, ok := part.services[name]; !ok {
			continue
		}
		if all || c.Labels[labelWorkingDir] != p.Dir {
			out = append(out, c)
			continue
		}
		image, known := images[name]
		if !known {
			// Bringing the deployed state back keeps its images.
			if i := slices.IndexFunc(p.Deployed.Services, func(s deployedService) bool { return s.Name == name }); e.previous != nil && i >= 0 {
				image = p.Deployed.Services[i].ImageID
			} else {
				var err error
				if image, err = s.imageID(ctx, unescape(text(m.services[name]["image"]))); err != nil {
					return nil, err
				}
			}
			images[name] = image
		}
		if image == "" || image != c.ImageID {
			out = append(out, c)
		}
	}
	return out, nil
}

// hostReferences is the part of a container inspect that names namespaces.
type hostReferences struct {
	HostConfig *struct {
		NetworkMode string `json:"NetworkMode"`
		IpcMode     string `json:"IpcMode"`
		PidMode     string `json:"PidMode"`
	} `json:"HostConfig"`
}

// referenceWarnings warns if a container that is not replaced with them uses
// one of targets by container:. part are the services of the run: Compose
// recreates one that takes a namespace by service: with its target. What
// cannot be read, or is too much, warns as incomplete.
func (s *Service) referenceWarnings(ctx context.Context, part *model, d *dockerState,
	targets []dockeredit.StackContainer, w *warningList) {
	if len(targets) == 0 {
		return
	}
	isTarget := func(ref string) bool {
		return slices.ContainsFunc(d.all, func(c dockeredit.ContainerSummary) bool {
			return slices.ContainsFunc(targets, func(t dockeredit.StackContainer) bool { return t.ID == c.ID }) &&
				isContainer(ref, c.ID, c.Names)
		})
	}
	follows := map[string]string{} // ID of a container of part → its service
	for _, c := range d.project {
		if _, ok := part.services[c.Labels[labelService]]; ok {
			follows[c.ID] = c.Labels[labelService]
		}
	}
	ctx, cancel := context.WithTimeout(ctx, engineTimeout)
	defer cancel()
	var names []string
	complete, inspected := true, 0
	for _, c := range d.all {
		if inspected == maxReferenceInspects {
			complete = false
			break
		}
		inspected++
		raw, err := s.engine.ContainerInspect(ctx, c.ID, false)
		if errors.Is(err, dockeredit.ErrNotFound) {
			continue // gone, it loses nothing
		}
		var in hostReferences
		if err != nil || json.Unmarshal(raw, &in) != nil {
			complete = false
			continue
		}
		if in.HostConfig == nil {
			continue
		}
		modes := []string{in.HostConfig.NetworkMode, in.HostConfig.IpcMode, in.HostConfig.PidMode}
		for i, mode := range modes {
			ref, ok := strings.CutPrefix(mode, "container:")
			if !ok || !isTarget(strings.TrimPrefix(ref, "/")) {
				continue
			}
			if service, ok := follows[c.ID]; ok &&
				strings.HasPrefix(text(part.services[service][namespaceKeys[i]]), "service:") {
				continue
			}
			names = append(names, containerName(c.Names))
			break
		}
	}
	if len(names) == 0 && complete {
		return
	}
	slices.Sort(names)
	shown := []string{}
	for _, n := range names[:min(len(names), maxReferenceNames)] {
		shown = append(shown, shownName(n))
	}
	// The whole list is what a confirmation binds, a part of it is shown.
	w.add(WarnContainerReference, LevelHigh, "", "",
		object{"containers": append([]string{}, names...), "complete": complete},
		object{"containers": shown, "total": len(names), "complete": complete})
}

// shownName is a container name without control characters, bounded.
func shownName(name string) string {
	name = strings.NewReplacer("\n", "", "\t", "").Replace(cleanOutput(name))
	if len(name) > maxReferenceName {
		name = strings.ToValidUTF8(name[:maxReferenceName], "")
	}
	return name
}

// containsAll reports whether every hash of now is one of last.
func containsAll(last, now []deployedSecret) bool {
	return !slices.ContainsFunc(now, func(s deployedSecret) bool { return !slices.Contains(last, s) })
}
