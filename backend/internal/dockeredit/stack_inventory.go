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
	return s.readStackInventoryWithAdoption(ctx, name, nil, false)
}

// readStackInventoryWithAdoption accepts foreign candidates only during the
// elevated import, or when their identities match a persisted adoption.
func (s *Service) readStackInventoryWithAdoption(ctx context.Context, name string, adopted *stackAdoption, discover bool) (*stackInventory, error) {
	if !ValidStackName(name) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return nil, editErr(ErrCodeDockerUnavailable, nil)
	}
	backups := s.stackBackupNames()
	containers, err := scanStackResourcesWithAdoption(ctx, name, engine.ContainersByLabel, func(row StackContainer) (string, map[string]string) {
		return row.ID, row.Labels
	}, func(row StackContainer) bool {
		return discover || (adopted != nil && adopted.Containers[row.Labels[composeServiceLabel]] == row.ID)
	}, func(row StackContainer) bool {
		return keptStackBackup(backups, row)
	}, discover)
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
	networks, err := scanStackResourcesWithAdoption(ctx, name, engine.NetworksByLabel, func(row StackResource) (string, map[string]string) {
		return row.ID, row.Labels
	}, func(row StackResource) bool {
		return discover || (adopted != nil && adopted.Networks[row.Name] == row.ID)
	}, nil, discover)
	if err != nil {
		return nil, err
	}
	volumes, err := scanStackResourcesWithAdoption(ctx, name, engine.VolumesByLabel, func(row StackResource) (string, map[string]string) {
		return row.Name, row.Labels
	}, func(row StackResource) bool {
		return discover || (adopted != nil && adopted.Volumes[row.Name] != "")
	}, nil, discover)
	if err != nil {
		return nil, err
	}
	return &stackInventory{containers: byService, networks: networks, volumes: volumes}, nil
}

// stackBackupNames maps the IDs in backups.json to their names. Without a
// readable list it returns nil, so that no container is hidden.
func (s *Service) stackBackupNames() map[string]string {
	st := s.store()
	if st == nil {
		return nil
	}
	entries, err := st.backups()
	if err != nil {
		return nil
	}
	names := make(map[string]string, len(entries))
	for _, entry := range entries {
		names[entry.BackupID] = entry.BackupName
	}
	return names
}

// keptStackBackup reports whether row is a stopped container whose ID and
// name are both listed in backups. It carries the labels of the service it
// replaced but no longer belongs to the stack.
func keptStackBackup(backups map[string]string, row StackContainer) bool {
	return backups[row.ID] != "" && backups[row.ID] == stackContainerName(row) &&
		(row.State == "exited" || row.State == "created")
}

func scanStackResources[T any](ctx context.Context, name string, list func(context.Context, ...string) ([]T, error), identity func(T) (string, map[string]string)) ([]T, error) {
	return scanStackResourcesWithAdoption(ctx, name, list, identity, nil, nil, false)
}

// scanStackResourcesWithAdoption observes Dockpit labels in both filtered
// scans. A pinned resource must have the Compose label and no Dockpit label.
func scanStackResourcesWithAdoption[T any](ctx context.Context, name string, list func(context.Context, ...string) ([]T, error),
	identity func(T) (string, map[string]string), allowForeign, skip func(T) bool, discover bool) ([]T, error) {
	var first map[string]map[string]string
	foreign := make(map[string]T)
	for _, key := range []string{composeProjectLabel, dockpitStackLabel} {
		rows, err := list(ctx, key+"="+name)
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, nil)
		}
		seen := make(map[string]map[string]string, len(rows))
		byID := make(map[string]T, len(rows))
		for _, row := range rows {
			id, labels := identity(row)
			if id == "" || labels[key] != name || hasSwarmLabel(labels) {
				return nil, editErr(ErrCodeStackAmbiguous, nil)
			}
			if _, duplicate := seen[id]; duplicate || labels[composeProjectLabel] != name {
				return nil, editErr(ErrCodeStackAmbiguous, nil)
			}
			seen[id] = labels
			if dockpit, hasDockpit := labels[dockpitStackLabel]; hasDockpit {
				if dockpit != name || discover {
					return nil, editErr(ErrCodeStackAmbiguous, nil)
				}
				if skip == nil || !skip(row) {
					byID[id] = row
				}
			} else {
				if allowForeign == nil || !allowForeign(row) {
					return nil, editErr(ErrCodeStackForeign, nil)
				}
				if skip == nil || !skip(row) {
					foreign[id] = row
				}
			}
		}
		owned := make(map[string]map[string]string, len(byID))
		for id, labels := range seen {
			if labels[dockpitStackLabel] == name {
				owned[id] = labels
			}
		}
		if first == nil {
			first = owned
			continue
		}
		if !maps.EqualFunc(first, owned, maps.Equal) {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		result := make([]T, 0, len(byID)+len(foreign))
		for _, id := range slices.Sorted(maps.Keys(byID)) {
			result = append(result, byID[id])
		}
		for _, id := range slices.Sorted(maps.Keys(foreign)) {
			result = append(result, foreign[id])
		}
		return result, nil
	}
	return nil, editErr(ErrCodeStackAmbiguous, nil)
}
