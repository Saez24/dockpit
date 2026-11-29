package dockeredit

import (
	"errors"
	"maps"
	"strings"
	"testing"
)

func TestBuildStackLabels(t *testing.T) {
	jobID := strings.Repeat("a", 22)
	hash := strings.Repeat("b", 64)
	sys := StackLabels{Stack: "media", Service: "app", ConfigHash: hash}
	spec := &EditSpec{Labels: map[string]string{"example.app": "media"}}
	spec.Network.Mode = "bridge"
	body, err := BuildStack(spec, jobID, nil, sys)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"example.app":                             "media",
		"com.docker.compose.project":              "media",
		"com.docker.compose.service":              "app",
		"com.docker.compose.config-hash":          hash,
		"com.docker.compose.container-number":     "1",
		"com.docker.compose.oneoff":               "False",
		"com.docker.compose.project.working_dir":  "/var/lib/dockpit-helper/stacks/media",
		"com.docker.compose.project.config_files": "/var/lib/dockpit-helper/stacks/media/deployed.yaml",
		"io.dockpit.stack":                        "media",
		"io.dockpit.edit.job":                     jobID,
	}
	if !maps.Equal(body.Labels, want) {
		t.Errorf("labels = %v, want %v", body.Labels, want)
	}
	if !maps.Equal(spec.Labels, map[string]string{"example.app": "media"}) {
		t.Errorf("BuildStack modified the original labels: %v", spec.Labels)
	}
	for _, key := range []string{"Com.Docker.Compose.Project", "IO.Dockpit.extra", JobLabel} {
		t.Run(key, func(t *testing.T) {
			untrusted := *spec
			untrusted.Labels = map[string]string{key: "untrusted"}
			if got, err := BuildStack(&untrusted, jobID, nil, sys); got != nil || !errors.Is(err, ErrBuild) {
				t.Errorf("BuildStack = (%v, %v), want (nil, ErrBuild)", got, err)
			}
		})
	}
}
