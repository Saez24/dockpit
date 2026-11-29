package dockeredit

import (
	"context"
	"maps"
	"slices"
)

type stackInventory struct {
	containers map[string]StackContainer
	networks   []StackResource
	volumes    []StackResource
}

// readStackInventory finds resources that claim this stack through either
// label. Both scans must agree before the planner can use the inventory.
func (s *Service) readStackInventory(ctx context.Context, name string) (*stackInventory, error) {
	if !ValidStackName(name) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return nil, editErr(ErrCodeDockerUnavailable, nil)
	}
	containers, err := scanStackResources(ctx, name, engine.ContainersByLabel, func(row StackContainer) (string, map[string]string) {
		return row.ID, row.Labels
	})
	if err != nil {
		return nil, err
	}
	byService := make(map[string]StackContainer, len(containers))
	for _, row := range containers {
		service := row.Labels[composeServiceLabel]
		if _, exists := byService[service]; !reStackService.MatchString(service) || exists {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		byService[service] = row
	}
	networks, err := scanStackResources(ctx, name, engine.NetworksByLabel, func(row StackResource) (string, map[string]string) {
		return row.ID, row.Labels
	})
	if err != nil {
		return nil, err
	}
	volumes, err := scanStackResources(ctx, name, engine.VolumesByLabel, func(row StackResource) (string, map[string]string) {
		return row.Name, row.Labels
	})
	if err != nil {
		return nil, err
	}
	return &stackInventory{containers: byService, networks: networks, volumes: volumes}, nil
}

func scanStackResources[T any](ctx context.Context, name string, list func(context.Context, ...string) ([]T, error), identity func(T) (string, map[string]string)) ([]T, error) {
	var first map[string]map[string]string
	for _, key := range []string{composeProjectLabel, dockpitStackLabel} {
		rows, err := list(ctx, key+"="+name)
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, nil)
		}
		seen := make(map[string]map[string]string, len(rows))
		byID := make(map[string]T, len(rows))
		for _, row := range rows {
			id, labels := identity(row)
			_, hasDockpit := labels[dockpitStackLabel]
			if id == "" || labels[key] != name || hasSwarmLabel(labels) {
				return nil, editErr(ErrCodeStackAmbiguous, nil)
			}
			if !hasDockpit {
				return nil, editErr(ErrCodeStackForeign, nil)
			}
			if _, duplicate := seen[id]; duplicate || labels[composeProjectLabel] != name || labels[dockpitStackLabel] != name {
				return nil, editErr(ErrCodeStackAmbiguous, nil)
			}
			seen[id], byID[id] = labels, row
		}
		if first == nil {
			first = seen
			continue
		}
		if !maps.EqualFunc(first, seen, maps.Equal) {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		result := make([]T, 0, len(rows))
		for _, id := range slices.Sorted(maps.Keys(byID)) {
			result = append(result, byID[id])
		}
		return result, nil
	}
	return nil, editErr(ErrCodeStackAmbiguous, nil)
}
