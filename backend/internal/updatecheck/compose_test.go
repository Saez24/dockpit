package updatecheck

import (
	"testing"
	"testing/synctest"
)

func TestComposeProjectOwns(t *testing.T) {
	p := ComposeProject{Dir: "/home/a/web", Confirmed: []string{"taken"}}
	for _, c := range []struct {
		id     string
		labels map[string]string
		want   bool
	}{
		{"x", map[string]string{composeWorkingDirLabel: "/home/a/web"}, true},
		{"taken", map[string]string{composeWorkingDirLabel: "/srv/other"}, true},
		{"x", map[string]string{composeWorkingDirLabel: "/srv/other"}, false},
		{"taken", map[string]string{composeOneoffLabel: "True"}, false},
	} {
		if got := p.owns(c.id, c.labels); got != c.want {
			t.Errorf("owns(%q, %v) = %t", c.id, c.labels, got)
		}
	}
	if (ComposeProject{}).owns("x", map[string]string{}) {
		t.Error("an unregistered project owns a container")
	}
}

// A registered stack is managed, also with a pinned image ID.
func TestRegisteredStackIsManaged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		e.add("pinned", imgOld, imgOld, "nginx@"+digestOld)
		e.containers[0].labels = map[string]string{composeProjectLabel: "media", composeServiceLabel: "web",
			composeWorkingDirLabel: "/home/a/media"}
		v := newEnv(t, e, defaultPolicy(), "")
		v.Projects = func() map[string]ComposeProject {
			return map[string]ComposeProject{"media": {Dir: "/home/a/media", Images: map[string]string{"web": "nginx"}}}
		}
		c := v.one(t, "pinned")
		if c.Stack != "media" || c.Service != "web" || !c.Compose || c.Ref != "docker.io/library/nginx:latest" {
			t.Errorf("container = %+v", c)
		}
	})
}
