package dockeredit

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestPlanStackVolume(t *testing.T) {
	owned := VolumeInfo{Name: "media_data", Driver: "local", Labels: map[string]string{
		composeProjectLabel: "media", composeVolumeLabel: "data", dockpitStackLabel: "media",
	}}
	for _, tt := range []struct {
		name     string
		info     VolumeInfo
		external bool
		finding  string
	}{
		{name: "new project volume"},
		{name: "reuse owned project volume", info: owned},
		{name: "foreign project volume", info: VolumeInfo{Name: owned.Name, Driver: "local"}, finding: "volume_name_conflict"},
		{name: "missing external volume", external: true, finding: "volume_external_missing"},
		{name: "external local volume", external: true, info: VolumeInfo{Name: owned.Name, Driver: "local"}},
		{name: "external plugin rejected", external: true, info: VolumeInfo{Name: owned.Name, Driver: "plugin"}, finding: "volume_driver_unsupported"},
		{name: "external bind needs host check", external: true, info: VolumeInfo{Name: owned.Name, Driver: "local",
			Options: map[string]string{"type": "none", "o": "bind", "device": "/srv/data"}}, finding: CodeEditUnsupported},
	} {
		t.Run(tt.name, func(t *testing.T) {
			engine := &fakeEngine{volumes: make(map[string][]byte)}
			if tt.info.Name != "" {
				raw, err := json.Marshal(tt.info)
				if err != nil {
					t.Fatal(err)
				}
				engine.volumes[owned.Name] = raw
			}
			s := &Service{Engine: engine}
			spec := stackVolumeSpec{key: "data", name: owned.Name, external: tt.external}
			plan, err := s.planStackVolume(t.Context(), "media", spec, nil)
			if tt.finding != "" {
				var failure *Error
				if plan != nil || !errors.As(err, &failure) || len(failure.Violations) != 1 || failure.Violations[0].Code != tt.finding {
					t.Errorf("planStackVolume = (%v, %v), want %s", plan, err, tt.finding)
				}
				return
			}
			if err != nil || plan.Name != owned.Name || plan.Exists != (tt.info.Name != "") || plan.Driver != "local" {
				t.Fatalf("unexpected plan = (%v, %v)", plan, err)
			}
			if !tt.external && (plan.Labels[composeProjectLabel] != "media" || plan.Labels[composeVolumeLabel] != "data" || plan.Labels[dockpitStackLabel] != "media") {
				t.Errorf("wrong project volume labels: %v", plan.Labels)
			}
		})
	}
}
