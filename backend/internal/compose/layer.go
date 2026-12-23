package compose

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The writable layer of the containers a run may replace: all of them with
// pull "always" and before the first successful deployment, otherwise those
// made in another folder, also confirmed ones
// (docs/specs/updates-registry-settings.md §6.2).

// layerBudget bounds reading the change lists of all containers of a check, so
// that a deployment, which checks again, stays within its time.
const layerBudget = 20*time.Second + dockeredit.LayerReserve

// layerWarnings warns for every service of the model for which one of
// containers, those the run may replace, has changes of its own. Containers of
// services outside the model stay. What is not read in time is incomplete and
// warns as well. It returns the number of changed files.
func (s *Service) layerWarnings(ctx context.Context, m *model, containers []dockeredit.StackContainer,
	w *warningList) int {
	ctx, cancel := context.WithTimeout(ctx, layerBudget)
	defer cancel()
	var ids, owners []string
	for _, c := range containers {
		if _, ok := m.services[c.Labels[labelService]]; ok {
			ids, owners = append(ids, c.ID), append(owners, c.Labels[labelService])
		}
	}
	services := map[string][]*dockeredit.LayerChanges{}
	for i, layer := range dockeredit.MeasureLayers(ctx, s.engine, ids) {
		services[owners[i]] = append(services[owners[i]], layer)
	}
	var warned []*dockeredit.LayerChanges
	total := 0
	for _, name := range slices.Sorted(maps.Keys(services)) {
		if changes := dockeredit.MergeLayerChanges(services[name]); changes.Warns() {
			// The value names the service only: neither count nor paths are
			// part of what a confirmation binds.
			w.addLayer(name, changes)
			warned, total = append(warned, changes), total+changes.Total
		}
	}
	dockeredit.CapLayerPaths(warned)
	return total
}
