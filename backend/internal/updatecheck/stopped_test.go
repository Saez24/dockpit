package updatecheck

import (
	"testing"
	"testing/synctest"
)

// "Alle aktualisieren" leaves out what does not run, and asks no registry that
// is paused.
func TestStoppedAndRegistryPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newFakeEngine()
		for i, name := range []string{"running", "paused", "exited", "unknown"} {
			e.add(name, "nginx", imgOld, "nginx@"+digestOld)
			e.containers[i].state = map[string]any{"Running": name != "exited", "Paused": name == "paused"}
		}
		e.containers[3].state = nil
		v := newEnv(t, e, defaultPolicy(), "")
		for name, want := range map[string]bool{"running": false, "paused": true, "exited": true, "unknown": true} {
			if got := v.one(t, name).Stopped; got != want {
				t.Errorf("%s: stopped = %v", name, got)
			}
		}
		if got := v.RegistryPause("docker.io"); got != "" {
			t.Errorf("pause = %q", got)
		}
		v.pause("docker.io")
		if got := v.RegistryPause("docker.io"); got != CodeRegistryRateLimited {
			t.Errorf("pause = %q", got)
		}
	})
}
