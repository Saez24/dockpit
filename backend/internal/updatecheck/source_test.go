package updatecheck

import (
	"context"
	"slices"
	"testing"
	"time"
)

// CU-T-10, CU-T-14: the candidate is judged fresh; after the tag has moved to
// the new image, the updated container is current and the other one sharing
// the tag can be updated without a pull.
func TestUpdateCandidateAndSharedRef(t *testing.T) {
	v := proven(t, nginx)
	v.engine.add("second", nginx, v.engine.containers[0].image)
	v.engine.images[nginx] = fakeImage{ID: imgNew, RepoDigests: []string{"nginx@" + digestNew}}
	v.engine.images[imgNew] = v.engine.images[nginx]
	v.engine.containers[0].image = imgNew
	updated, second := v.engine.containers[0].id, v.engine.containers[1].id
	v.store(nginx, digestNew, "")

	c, err := v.UpdateCandidate(t.Context(), updated)
	if err != nil || !c.Enabled || c.Status != StatusCurrent || c.Canonical != nginx {
		t.Errorf("updated = %+v, %v", c, err)
	}
	c, err = v.UpdateCandidate(t.Context(), second)
	if err != nil || c.Status != StatusUpdateAvailable {
		t.Errorf("second = %+v, %v", c, err)
	}
	if got := v.one(t, "second"); !slices.Contains(got.Hints, "tag_moved") {
		t.Errorf("hints = %v", got.Hints)
	}
	containers, stacks, err := v.SharedRef(t.Context(), nginx, second)
	if err != nil || !slices.Equal(containers, []string{"c000"}) || len(stacks) != 0 {
		t.Errorf("shared = %v %v %v", containers, stacks, err)
	}
	if len(v.engine.asked()) != 0 {
		t.Errorf("registry asked: %v", v.engine.asked())
	}
}

// CU-T-20: the fresh query keeps every guard of a run.
func TestQueryDigest(t *testing.T) {
	v := proven(t, nginx)
	v.seed(nginx)
	if d, code := v.QueryDigest(t.Context(), nginx); d != digestNew || code != "" || v.cache[nginx].RemoteDigest != digestNew {
		t.Fatalf("query = %q %q", d, code)
	}
	for _, ref := range []string{"docker.io/library/unproven:1", "evil.example/x:1", "nginx", nginx + "@" + digestOld} {
		if d, code := v.QueryDigest(t.Context(), ref); d != "" || code != CodeCheckFailed {
			t.Errorf("%s: %q %q", ref, d, code)
		}
	}
	if got := v.engine.asked(); !slices.Equal(got, []string{nginx}) {
		t.Fatalf("asked %v", got)
	}

	// A deadline that passed before the query starts stores nothing.
	before, asked := v.cache[nginx], len(v.engine.asked())
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	done, stopDone := context.WithCancel(t.Context())
	stopDone()
	for _, tt := range []struct {
		ctx  context.Context
		code string
	}{{expired, CodeTimeout}, {done, CodeCheckFailed}} {
		if _, code := v.QueryDigest(tt.ctx, nginx); code != tt.code || v.cache[nginx] != before || len(v.engine.asked()) != asked {
			t.Errorf("caller done: %q, cache %+v", code, v.cache[nginx])
		}
	}

	canceled, cancel := context.WithCancel(t.Context())
	v.engine.answer = func(context.Context, string) (string, error) {
		cancel()
		return "", context.Canceled
	}
	if _, code := v.QueryDigest(canceled, nginx); code != CodeCheckFailed || v.cache[nginx].Code != "" {
		t.Errorf("caller gone: %q, cache %+v", code, v.cache[nginx])
	}

	v.engine.answer = func(context.Context, string) (string, error) {
		return "", &HTTPError{Status: 404, Message: "manifest unknown"}
	}
	if d, code := v.QueryDigest(t.Context(), nginx); d != "" || code == "" {
		t.Errorf("not found: %q %q", d, code)
	}
	v.engine.answer = func(context.Context, string) (string, error) { return "", &HTTPError{Status: 429} }
	if _, code := v.QueryDigest(t.Context(), nginx); code != CodeRegistryRateLimited {
		t.Errorf("429: %q", code)
	}
	n := len(v.engine.asked())
	if _, code := v.QueryDigest(t.Context(), nginx); code != CodeRegistryRateLimited || len(v.engine.asked()) != n {
		t.Errorf("paused registry asked again: %q", code)
	}
}
