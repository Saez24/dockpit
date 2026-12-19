package dockeredit

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type stackImageEngine struct {
	Engine
	calls []string
}

func (e *stackImageEngine) ImageInspect(ctx context.Context, ref string) ([]byte, error) {
	e.calls = append(e.calls, ref)
	return e.Engine.ImageInspect(ctx, ref)
}

func TestStackServiceImages(t *testing.T) {
	imageID := "sha256:" + strings.Repeat("a", 64)
	engine := &stackImageEngine{Engine: &fakeEngine{images: map[string][]byte{
		"alpine:3": []byte(`{"Id":"` + imageID + `"}`),
		"bad:1":    []byte(`{"Id":"invalid"}`),
	}}}
	s := &Service{Engine: engine}
	services := map[string]EditSpec{
		"db": {Image: "alpine:3"}, "web": {Image: "alpine:3"},
		"worker": {Image: "local:1"}, "queue": {Image: "local:1"},
		"bad": {Image: "bad:1"},
	}
	resolved, missing, err := s.stackServiceImages(t.Context(), services, []string{"db", "worker", "web", "queue"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 2 || resolved["db"] == nil || resolved["db"].ID != imageID || resolved["db"] != resolved["web"] {
		t.Errorf("unexpected resolved images: %v", resolved)
	}
	if want := []StackMissingImage{{Service: "worker", Ref: "local:1"}, {Service: "queue", Ref: "local:1"}}; !reflect.DeepEqual(missing, want) {
		t.Errorf("missing = %v, want %v", missing, want)
	}
	if want := []string{"alpine:3", "local:1"}; !reflect.DeepEqual(engine.calls, want) {
		t.Errorf("inspect calls = %v, want %v", engine.calls, want)
	}
	_, _, err = s.stackServiceImages(t.Context(), services, []string{"bad"}, nil)
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != ErrCodeUnsupported {
		t.Errorf("bad image ID error = %v, want unsupported", err)
	}
}
