package dockeredit

import "testing"

// UR-T-6 (bind sources of edit, create and old stacks; Compose follows with
// its own deny list): the token file and the places its copies pass through are
// never a bind source, neither directly nor through an alias of "/" or /run.
func TestRegistryAuthNeverBound(t *testing.T) {
	env, _ := bindEnv(t,
		"8 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw",
		"9 1 0:25 / /mnt/run rw - tmpfs tmpfs rw",
	)
	// Roots that cover the sources, so the deny list decides and not the
	// missing bind root.
	env.Roots = append(env.Roots, "/var/lib", "/run")
	mustPrepare(t, env)
	for _, source := range []string{
		"/var/lib/dockpit-helper", "/var/lib/dockpit-helper/registry-auth.json",
		"/run/dockpit-compose", "/run/credentials", "/run/credentials/dockpit-compose-up.service/config.json",
		"/mnt/host/var/lib/dockpit-helper/registry-auth.json", "/mnt/run/dockpit-compose", "/mnt/run/credentials",
	} {
		if _, v := CheckBind(env, source); v == nil || v.Code != CodeBindDenied {
			t.Errorf("CheckBind(%q) = %v, want %s", source, v, CodeBindDenied)
		}
	}
}
