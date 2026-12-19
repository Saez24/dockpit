package api

import (
	"encoding/json"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// decodePreview turns the fixture into the typed helper answer.
func decodePreview(t *testing.T, v any) *dockeredit.StackPreviewResult {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var p dockeredit.StackPreviewResult
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// The projection accepts every warning the helper emits for a service; one
// it does not know would reject the whole preview.
func TestCheckStackServicePreviewWarnings(t *testing.T) {
	all := []string{
		dockeredit.WarnHostNetwork, dockeredit.WarnWritableHome, dockeredit.WarnWritableBind, dockeredit.WarnEntrypointCmd,
		dockeredit.WarnSharedVolume, dockeredit.WarnBindsUnchecked, dockeredit.WarnDiffUnavailable,
		dockeredit.WarnRollbackDataCompat, dockeredit.WarnHealthStartPeriod, dockeredit.WarnImageTagMoved,
	}
	for _, w := range all {
		p := decodePreview(t, validStackPreview())
		p.Services[1].Warnings = []string{w}
		if err := checkStackServicePreview(&p.Services[1], stackServiceWarnings); err != nil {
			t.Errorf("%s: %v", w, err)
		}
	}
	p := decodePreview(t, validStackPreview())
	p.Services[1].Warnings = []string{"invented"}
	if err := checkStackServicePreview(&p.Services[1], stackServiceWarnings); err == nil {
		t.Error("unknown warning accepted")
	}
}
