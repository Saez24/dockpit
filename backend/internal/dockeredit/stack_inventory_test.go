package dockeredit

import (
	"context"
	"errors"
	"testing"
)

func TestReadStackInventory(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(*fakeStackEngine)
		code string
	}{
		{"owned", func(*fakeStackEngine) {}, ""},
		{"foreign container", func(e *fakeStackEngine) {
			delete(e.containersByLabel[0].Labels, dockpitStackLabel)
		}, ErrCodeStackForeign},
		{"only Dockpit label", func(e *fakeStackEngine) {
			delete(e.containersByLabel[0].Labels, composeProjectLabel)
		}, ErrCodeStackAmbiguous},
		{"different project", func(e *fakeStackEngine) {
			e.containersByLabel[0].Labels[composeProjectLabel] = "other"
		}, ErrCodeStackAmbiguous},
		{"missing service", func(e *fakeStackEngine) {
			delete(e.containersByLabel[0].Labels, composeServiceLabel)
		}, ErrCodeStackAmbiguous},
		{"duplicate service", func(e *fakeStackEngine) {
			second := e.containersByLabel[0]
			second.ID = "second"
			e.containersByLabel = append(e.containersByLabel, second)
		}, ErrCodeStackAmbiguous},
		{"Swarm container", func(e *fakeStackEngine) {
			e.containersByLabel[0].Labels["com.docker.swarm.service.name"] = "app"
		}, ErrCodeStackAmbiguous},
		{"foreign volume", func(e *fakeStackEngine) {
			delete(e.volumesByLabel[0].Labels, dockpitStackLabel)
		}, ErrCodeStackForeign},
		{"ambiguous network", func(e *fakeStackEngine) {
			delete(e.networksByLabel[0].Labels, composeProjectLabel)
		}, ErrCodeStackAmbiguous},
		{"Docker error", func(e *fakeStackEngine) {
			e.listFailure = errors.New("list failed")
		}, ErrCodeDockerUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			labels := func() map[string]string {
				return map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName}
			}
			containerLabels := labels()
			containerLabels[composeServiceLabel] = "app"
			engine := &fakeStackEngine{
				containersByLabel: []StackContainer{{ID: "container", Labels: containerLabels}},
				networksByLabel:   []StackResource{{ID: "network", Labels: labels()}},
				volumesByLabel:    []StackResource{{Name: "volume", Labels: labels()}},
			}
			tt.edit(engine)
			got, err := (&Service{Engine: engine}).readStackInventory(t.Context(), testStackName)
			if tt.code != "" {
				var failure *Error
				if got != nil || !errors.As(err, &failure) || failure.Code != tt.code {
					t.Errorf("inventory = (%v, %v), want %s", got, err, tt.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.containers["app"].ID != "container" || len(got.networks) != 1 || len(got.volumes) != 1 || engine.listCalls.Load() != 2 {
				t.Errorf("unexpected inventory: %+v", got)
			}
		})
	}
}

func TestStackInventoryRejectsInconsistentScans(t *testing.T) {
	row := StackResource{ID: "network", Labels: map[string]string{composeProjectLabel: testStackName, dockpitStackLabel: testStackName}}
	list := func(_ context.Context, filters ...string) ([]StackResource, error) {
		if filters[0] == composeProjectLabel+"="+testStackName {
			return []StackResource{row}, nil
		}
		return nil, nil
	}
	got, err := scanStackResources(t.Context(), testStackName, list, func(row StackResource) (string, map[string]string) {
		return row.ID, row.Labels
	})
	var failure *Error
	if got != nil || !errors.As(err, &failure) || failure.Code != ErrCodeStackAmbiguous {
		t.Errorf("scanStackResources = (%v, %v), want stack_state_ambiguous", got, err)
	}
}
