package dockeredit

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// D3 review F9 (ST-27): key segments longer than 64 characters become [#n]
// in stack finding paths; shorter keys stay readable.
func TestStackServicePath(t *testing.T) {
	long := "com.example." + strings.Repeat("a", 60)
	longTarget := "/" + strings.Repeat("b", 70)
	spec := &EditSpec{
		Labels:  map[string]string{"a.short": "1", long: "2"},
		Env:     []EnvVar{{Name: "TZ"}, {Name: strings.Repeat("E", 65)}},
		Mounts:  []Mount{{Target: "/data"}, {Target: longTarget}},
		Network: Network{Networks: []NetworkAttachment{{Name: strings.Repeat("n", 70)}}},
	}
	for _, tt := range []struct{ in, want string }{
		{"labels.a.short", "labels.a.short"},
		{"labels." + long, "labels[#1]"},
		{"labels.unknown", "labels"},
		{"env.TZ", "env.TZ"},
		{"env." + strings.Repeat("E", 65), "env[#1]"},
		{"mounts[/data].source", "mounts[/data].source"},
		{"mounts[" + longTarget + "].source", "mounts[#1].source"},
		{"mounts[/other]", "mounts"},
		{"network.networks[" + strings.Repeat("n", 70) + "].aliases", "network.networks[#0].aliases"},
		{"ports[80/tcp]", "ports[80/tcp]"},
		{"healthcheck." + strings.Repeat("x", 65), "healthcheck"},
	} {
		got := stackServicePath(spec, tt.in)
		if got != tt.want {
			t.Errorf("stackServicePath(%q) = %q, want %q", tt.in, got, tt.want)
		}
		if strings.Contains(got, strings.Repeat("a", 60)) || strings.Contains(got, strings.Repeat("b", 65)) {
			t.Errorf("stackServicePath(%q) keeps a long key: %q", tt.in, got)
		}
	}
}

// D3 review F9 end to end: a reserved label with a long key surfaces in the
// preview as services.<svc>.labels[#n], never with the key itself.
func TestStackPreviewLongLabelKeyPath(t *testing.T) {
	f := newStackPlanFixture(t)
	key := "io.dockpit." + strings.Repeat("k", 70)
	svc := f.def.Services["app"]
	svc.Spec.Labels = map[string]string{key: "x"}
	f.def.Services["app"] = svc
	_, err := f.preview(t)
	_, failure := stackErrCode(err)
	if failure == nil || len(failure.Findings) == 0 {
		t.Fatalf("preview = %v, want findings", err)
	}
	found := false
	for _, finding := range failure.Findings {
		if strings.Contains(finding.Path, strings.Repeat("k", 65)) {
			t.Errorf("finding path keeps the long label key: %+v", finding)
		}
		found = found || finding.Path == "services.app.labels[#0]"
	}
	if !found {
		t.Errorf("findings = %+v, want path services.app.labels[#0]", failure.Findings)
	}
}

// D3 review F8: an invalid volume key is volume_key_invalid at path volumes.
func TestPlanStackVolumeInvalidKey(t *testing.T) {
	s := &Service{Engine: &fakeEngine{volumes: map[string][]byte{}}}
	plan, err := s.planStackVolume(t.Context(), "media", stackVolumeSpec{key: "Bad$Key", name: "media_Bad$Key"}, nil)
	var failure *Error
	if plan != nil || !errors.As(err, &failure) || len(failure.Violations) != 1 ||
		failure.Violations[0].Code != "volume_key_invalid" || failure.Violations[0].Path != "volumes" {
		t.Errorf("planStackVolume(invalid key) = (%v, %+v), want volume_key_invalid at volumes", plan, err)
	}
}

// D3 review F7: network and volume label findings never carry the raw key
// of an over-long label, and the network key stays out of the path.
func TestStackResourceLabelPaths(t *testing.T) {
	long := "io.dockpit." + strings.Repeat("v", 70)
	f := newStackPlanFixture(t)
	f.def.Volumes = map[string]StackVolume{"data": {Name: "media_data", Driver: "local", Labels: map[string]string{long: "x"}}}
	_, err := f.preview(t)
	_, failure := stackErrCode(err)
	if failure == nil || len(failure.Findings) == 0 {
		t.Fatalf("preview = %v, want findings", err)
	}
	for _, finding := range failure.Findings {
		if strings.Contains(finding.Path, strings.Repeat("v", 65)) {
			t.Errorf("finding path keeps the long label key: %+v", finding)
		}
	}
}

// imageIOEngine fails every image inspect with an I/O error.
type imageIOEngine struct{ Engine }

func (imageIOEngine) ImageInspect(context.Context, string) ([]byte, error) { return nil, ErrEngine }

// D3 review F10: a Docker I/O error during the stack image check answers
// docker_unavailable (503), not edit_unsupported.
func TestStackImageInspectIOError(t *testing.T) {
	f := newStackPlanFixture(t)
	f.s.Engine = imageIOEngine{f.s.Engine}
	if _, err := f.preview(t); !isCode(err, ErrCodeDockerUnavailable) {
		t.Errorf("preview with image inspect I/O error = %v, want docker_unavailable", err)
	}
	if _, err := f.s.ValidateStack(t.Context(), f.user, testStackName, testStackYAML); !isCode(err, ErrCodeDockerUnavailable) {
		t.Errorf("validate with image inspect I/O error = %v, want docker_unavailable", err)
	}
}
