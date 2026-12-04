package dockeredit

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// mutateInspect applies f to the generic form of the jellyfin fixture.
func mutateInspect(t testing.TB, f func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(readFixture(t, "inspect_jellyfin.json"), &m); err != nil {
		t.Fatal(err)
	}
	if f != nil {
		f(m)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func jellyfinImage(t testing.TB) *ImageConfig {
	t.Helper()
	img, err := ParseImage(readFixture(t, "image_jellyfin.json"))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func normalizeBytes(t testing.TB, data []byte, pol *Policy) *Normalized {
	t.Helper()
	in, err := ParseInspect(data)
	if err != nil {
		t.Fatalf("ParseInspect: %v", err)
	}
	return Normalize(in, jellyfinImage(t), pol, 4)
}

func TestNormalizeJellyfin(t *testing.T) {
	n := normalizeBytes(t, mutateInspect(t, nil), DefaultPolicy())
	if !n.Editable() {
		t.Fatalf("Normalize(jellyfin) violations = %v, want editable", n.Violations)
	}
	anon := strings.Repeat("7", 64)
	want := &EditSpec{
		Name:          "jellyfin",
		Image:         "jellyfin/jellyfin:10.10",
		Env:           []EnvVar{{Name: "TZ", Value: "Europe/Berlin"}}, // image PATH/HEALTHCHECK_URL filtered
		Labels:        map[string]string{"app": "media"},              // image label and job label removed
		Ports:         []Port{{ContainerPort: 8096, Protocol: "tcp", HostPort: 8096}},
		Network:       Network{Mode: "bridge"},
		Mounts:        []Mount{{Type: "volume", Source: anon, Target: "/cache"}, {Type: "volume", Source: "jf-config", Target: "/config"}, {Type: "bind", Source: "/srv/media", Target: "/media", ReadOnly: true}},
		RestartPolicy: RestartPolicy{Name: "unless-stopped"},
		Logging:       Logging{Driver: "json-file", MaxSize: "10m", MaxFile: 3},
	}
	if !reflect.DeepEqual(n.Spec, want) {
		got, _ := json.MarshalIndent(n.Spec, "", " ")
		exp, _ := json.MarshalIndent(want, "", " ")
		t.Errorf("Normalize(jellyfin) spec =\n%s\nwant\n%s", got, exp)
	}
	if len(n.AnonymousVolumes) != 1 || n.AnonymousVolumes[0] != (AnonymousVolume{anon, "/cache"}) {
		t.Errorf("AnonymousVolumes = %v", n.AnonymousVolumes)
	}
}

func TestNormalizeViolations(t *testing.T) {
	hc := func(k string, v any) func(m map[string]any) {
		return func(m map[string]any) { m["HostConfig"].(map[string]any)[k] = v }
	}
	cfg := func(k string, v any) func(m map[string]any) {
		return func(m map[string]any) { m["Config"].(map[string]any)[k] = v }
	}
	tests := []struct {
		name string
		mod  func(m map[string]any)
		code string
		path string
	}{
		{"privileged", hc("Privileged", true), CodePrivileged, "HostConfig.Privileged"},
		{"cap sys_admin", hc("CapAdd", []string{"CAP_SYS_ADMIN"}), CodeCapForbidden, ""},
		{"cap net_admin not released", hc("CapAdd", []string{"CAP_NET_ADMIN"}), CodeCapNotAllowed, ""},
		{"seccomp unconfined", hc("SecurityOpt", []string{"seccomp=unconfined"}), CodeSecurityOpt, ""},
		{"apparmor unconfined", hc("SecurityOpt", []string{"apparmor=unconfined"}), CodeSecurityOpt, ""},
		{"pid host", hc("PidMode", "host"), CodeNamespace, "HostConfig.PidMode"},
		{"ipc host", hc("IpcMode", "host"), CodeNamespace, "HostConfig.IpcMode"},
		{"userns host", hc("UsernsMode", "host"), CodeNamespace, "HostConfig.UsernsMode"},
		{"uts container", hc("UTSMode", "container:x"), CodeNamespace, "HostConfig.UTSMode"},
		{"cgroupns host", hc("CgroupnsMode", "host"), CodeNamespace, "HostConfig.CgroupnsMode"},
		{"network container", hc("NetworkMode", "container:abc"), CodeNetworkMode, "HostConfig.NetworkMode"},
		{"network host not released", hc("NetworkMode", "host"), CodeHostNetwork, "network.mode"},
		{"sysctls", hc("Sysctls", map[string]string{"net.ipv4.ip_forward": "1"}), CodeSysctls, "HostConfig.Sysctls"},
		{"runtime nvidia", hc("Runtime", "nvidia"), CodeRuntime, "HostConfig.Runtime"},
		{"device requests", hc("DeviceRequests", []map[string]any{{"Driver": "nvidia", "Count": -1}}), CodeDeviceRequests, "HostConfig.DeviceRequests"},
		{"device cgroup rules", hc("DeviceCgroupRules", []string{"c 1:3 mr"}), CodeDeviceRequests, "HostConfig.DeviceCgroupRules"},
		{"device sda", hc("Devices", []map[string]string{{"PathOnHost": "/dev/sda", "PathInContainer": "/dev/sda", "CgroupPermissions": "rwm"}}), CodeDeviceNotAllowed, ""},
		{"volumes from", hc("VolumesFrom", []string{"other"}), CodeUnsupportedField, "HostConfig.VolumesFrom"},
		{"links", hc("Links", []string{"/db:/jellyfin/db"}), CodeUnsupportedField, "HostConfig.Links"},
		{"cgroup parent", hc("CgroupParent", "/evil"), CodeUnsupportedField, "HostConfig.CgroupParent"},
		{"cpu quota", hc("CpuQuota", 50000), CodeUnsupportedField, "HostConfig.CpuQuota"},
		{"blkio device", hc("BlkioDeviceReadBps", []map[string]any{{"Path": "/dev/sda", "Rate": 1}}), CodeUnsupportedField, "HostConfig.BlkioDeviceReadBps"},
		{"auto remove", hc("AutoRemove", true), CodeUnsupportedField, "HostConfig.AutoRemove"},
		{"oom score negative", hc("OomScoreAdj", -500), CodeUnsupportedField, "HostConfig.OomScoreAdj"},
		{"oom kill disable", hc("OomKillDisable", true), CodeUnsupportedField, "HostConfig.OomKillDisable"},
		{"future host field", hc("FutureField", map[string]any{"x": 1}), CodeUnsupportedField, "HostConfig.FutureField"},
		{"future host field default ok", hc("FutureField", false), "", ""},
		{"wrong type", hc("Privileged", "yes"), CodeUnsupportedField, "HostConfig.Privileged"},
		{"masked paths empty", hc("MaskedPaths", []string{}), CodeMaskedPaths, ""},
		{"readonly paths missing", func(m map[string]any) { delete(m["HostConfig"].(map[string]any), "ReadonlyPaths") }, CodeMaskedPaths, ""},
		{"masked paths missing entry", hc("MaskedPaths", []string{"/proc/kcore"}), CodeMaskedPaths, ""},
		{"masked paths extra entry", hc("MaskedPaths", append(slices.Clone(maskedPathsV28), "/proc/cpuinfo")), CodeMaskedPaths, ""},
		{"masked paths duplicate", hc("MaskedPaths", append(slices.Clone(maskedPathsV28), "/proc/kcore")), CodeMaskedPaths, ""},
		{"masked paths docker 25 set", hc("MaskedPaths", maskedPathsV25), "", ""},
		{"masked paths docker 28 with thermal", hc("MaskedPaths", append(slices.Clone(maskedPathsV28), "/sys/devices/system/cpu/cpu0/thermal_throttle", "/sys/devices/system/cpu/cpu1/thermal_throttle")), "", ""},
		{"masked paths docker 25 with thermal", hc("MaskedPaths", append(slices.Clone(maskedPathsV25), "/sys/devices/system/cpu/cpu0/thermal_throttle")), CodeMaskedPaths, ""},
		{"readonly paths extra entry", hc("ReadonlyPaths", append(slices.Clone(defaultReadonlyPaths), "/proc/x")), CodeMaskedPaths, ""},
		{"bind z relabel", hc("Binds", []string{"/srv/media:/media:z"}), CodeUnsupportedField, "HostConfig.Binds"},
		{"bind rshared", hc("Binds", []string{"/srv/media:/media:rshared"}), CodePropagation, "HostConfig.Binds"},
		{"mount nonrecursive", hc("Mounts", []map[string]any{{"Type": "bind", "Source": "/srv/x", "Target": "/x", "BindOptions": map[string]any{"NonRecursive": true}}}), CodePropagation, ""},
		{"mount unknown key", hc("Mounts", []map[string]any{{"Type": "volume", "Source": "v", "Target": "/x", "Evil": 1}}), CodeUnsupportedField, "HostConfig.Mounts"},
		{"mount npipe", hc("Mounts", []map[string]any{{"Type": "npipe", "Source": "x", "Target": "/x"}}), CodeMountType, ""},
		{"tmpfs unsupported option", hc("Tmpfs", map[string]string{"/run": "rw,nodev"}), CodeUnsupportedField, "HostConfig.Tmpfs"},
		{"log option", hc("LogConfig", map[string]any{"Type": "json-file", "Config": map[string]string{"tag": "x"}}), CodeUnsupportedField, "HostConfig.LogConfig.Config"},
		{"log driver syslog", hc("LogConfig", map[string]any{"Type": "syslog"}), CodeInvalidValue, "logging.driver"},
		{"port range", hc("PortBindings", map[string]any{"8096/tcp": []map[string]string{{"HostIp": "", "HostPort": "8000-8010"}}}), CodeUnsupportedField, "HostConfig.PortBindings"},
		{"domainname", cfg("Domainname", "example.org"), CodeUnsupportedField, "Config.Domainname"},
		{"onbuild", cfg("OnBuild", []string{"RUN x"}), CodeUnsupportedField, "Config.OnBuild"},
		{"extra exposed port", cfg("ExposedPorts", map[string]any{"9999/tcp": map[string]any{}}), CodeUnsupportedField, "Config.ExposedPorts"},
		{"extra volume", cfg("Volumes", map[string]any{"/data": map[string]any{}}), CodeUnsupportedField, "Config.Volumes"},
		{"legacy mac", cfg("MacAddress", "02:42:ac:11:00:09"), CodeUnsupportedField, "Config.MacAddress"},
		{"env without value", cfg("Env", []string{"NOVALUE"}), CodeUnsupportedField, "Config.Env"},
		{"compose", cfg("Labels", map[string]string{"com.docker.compose.project": "media"}), CodeComposeManaged, "labels.com.docker.compose.project"},
		{"swarm", cfg("Labels", map[string]string{"com.docker.swarm.service.id": "x"}), CodeSwarmManaged, "labels.com.docker.swarm.service.id"},
		{"state paused", func(m map[string]any) { m["State"].(map[string]any)["Status"] = "paused" }, "state_paused", "State.Status"},
		{"state dead", func(m map[string]any) { m["State"].(map[string]any)["Status"] = "dead" }, "state_dead", "State.Status"},
		{"rclone volume", func(m map[string]any) {
			m["Mounts"].([]any)[1].(map[string]any)["Driver"] = "rclone"
		}, CodeVolumeDriver, ""},
		{"image mount type", func(m map[string]any) {
			m["Mounts"] = append(m["Mounts"].([]any), map[string]any{"Type": "image", "Destination": "/img"})
		}, CodeMountType, ""},
		{"unexplained bind", func(m map[string]any) {
			m["Mounts"] = append(m["Mounts"].([]any), map[string]any{"Type": "bind", "Source": "/etc", "Destination": "/host-etc", "RW": true})
		}, CodeUnsupportedField, "Mounts[/host-etc]"},
		{"endpoint links", func(m map[string]any) {
			nets := m["NetworkSettings"].(map[string]any)["Networks"].(map[string]any)
			nets["bridge"].(map[string]any)["Links"] = []string{"db:db"}
		}, CodeUnsupportedField, "NetworkSettings.Networks.bridge.Links"},
		{"bridge plus extra network", func(m map[string]any) {
			nets := m["NetworkSettings"].(map[string]any)["Networks"].(map[string]any)
			nets["proxy"] = map[string]any{"NetworkID": strings.Repeat("d", 64)}
		}, CodeUnsupportedField, "NetworkSettings.Networks"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n := normalizeBytes(t, mutateInspect(t, tc.mod), DefaultPolicy())
			if tc.code == "" {
				if !n.Editable() {
					t.Errorf("violations = %v, want editable", n.Violations)
				}
				return
			}
			found := false
			for _, v := range n.Violations {
				if v.Code == tc.code && (tc.path == "" || v.Path == tc.path) {
					found = true
				}
			}
			if !found {
				t.Errorf("violations = %v, want %s at %q", n.Violations, tc.code, tc.path)
			}
		})
	}
}

// RM-18: edit uses the stack rule of remove (spec container-remove §5.2).
func TestNormalizeStackDetection(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
		want   []Violation // stack findings only
	}{
		{"compose", map[string]string{"com.docker.compose.project": "media"},
			[]Violation{{Code: CodeComposeManaged, Path: "labels.com.docker.compose.project", Project: "media"}}},
		{"compose empty value", map[string]string{"com.docker.compose.project": ""},
			[]Violation{{Code: CodeComposeManaged, Path: "labels.com.docker.compose.project"}}},
		{"compose invalid project", map[string]string{"com.docker.compose.project": "Media <b>"},
			[]Violation{{Code: CodeComposeManaged, Path: "labels.com.docker.compose.project"}}},
		{"compose project too long", map[string]string{"com.docker.compose.project": strings.Repeat("a", 64)},
			[]Violation{{Code: CodeComposeManaged, Path: "labels.com.docker.compose.project"}}},
		{"stack namespace only", map[string]string{"com.docker.stack.namespace": "media"},
			[]Violation{{Code: CodeSwarmManaged, Path: "labels.com.docker.stack.namespace"}}},
		{"swarm prefix", map[string]string{"com.docker.swarm.task.id": "t"},
			[]Violation{{Code: CodeSwarmManaged, Path: "labels.com.docker.swarm.task.id"}}},
		{"compose wins over swarm", map[string]string{"com.docker.compose.project": "media", "com.docker.swarm.task.id": "t", "com.docker.stack.namespace": "s"},
			[]Violation{{Code: CodeComposeManaged, Path: "labels.com.docker.compose.project", Project: "media"}}},
		{"swarm smallest key", map[string]string{"com.docker.swarm.task.name": "n", "com.docker.swarm.node.id": "x", "com.docker.swarm.task.id": "t", "com.docker.swarm.service.id": "s"},
			[]Violation{{Code: CodeSwarmManaged, Path: "labels.com.docker.swarm.node.id"}}},
		{"namespace sorts before swarm prefix", map[string]string{"com.docker.swarm.node.id": "x", "com.docker.stack.namespace": "s"},
			[]Violation{{Code: CodeSwarmManaged, Path: "labels.com.docker.stack.namespace"}}},
		{"swarm key unusable in a path", map[string]string{"com.docker.swarm.task id": "t"},
			[]Violation{{Code: CodeSwarmManaged, Path: "labels"}}},
		{"compose oneoff only", map[string]string{"com.docker.compose.oneoff": "True"}, nil},
		{"swarm without dot", map[string]string{"com.docker.swarm": "x"}, nil},
		{"plain labels", map[string]string{"app": "media"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			labels := maps.Clone(tt.labels)
			labels["app.extra"] = "kept"
			// Map iteration order is random: repeat to catch a path that
			// depends on it.
			for range 20 {
				n := normalizeBytes(t, mutateInspect(t, func(m map[string]any) {
					m["Config"].(map[string]any)["Labels"] = labels
				}), DefaultPolicy())
				var got []Violation
				for _, v := range n.Violations {
					if v.Code == CodeComposeManaged || v.Code == CodeSwarmManaged {
						got = append(got, v)
					}
				}
				if !slices.Equal(got, tt.want) {
					t.Fatalf("stack findings for %v = %v, want %v", labels, got, tt.want)
				}
				// The labels are taken over in full, stack labels included.
				if !maps.Equal(n.Spec.Labels, labels) {
					t.Fatalf("Spec.Labels = %v, want %v", n.Spec.Labels, labels)
				}
			}
		})
	}
}

func TestNormalizeHostPolicyReleases(t *testing.T) {
	pol := &Policy{AllowHostNetwork: true, AllowCapAdd: []string{"NET_ADMIN"}, AllowDevices: []string{"/dev/dri"}, BackupRetentionDays: 7}
	data := mutateInspect(t, func(m map[string]any) {
		h := m["HostConfig"].(map[string]any)
		h["NetworkMode"] = "host"
		h["PortBindings"] = map[string]any{}
		h["CapAdd"] = []string{"CAP_NET_ADMIN"}
		h["Devices"] = []map[string]string{{"PathOnHost": "/dev/dri", "PathInContainer": "/dev/dri", "CgroupPermissions": "rw"}}
		m["NetworkSettings"].(map[string]any)["Networks"] = map[string]any{"host": map[string]any{"NetworkID": strings.Repeat("e", 64)}}
		m["Config"].(map[string]any)["Hostname"] = "myserver"
	})
	n := normalizeBytes(t, data, pol)
	if !n.Editable() {
		t.Fatalf("violations = %v, want editable with releases", n.Violations)
	}
	if n.Spec.Hostname != nil || n.Spec.Network.Mode != "host" || !slices.Equal(n.Spec.CapAdd, []string{"NET_ADMIN"}) {
		t.Errorf("spec = %+v", n.Spec)
	}
	if n2 := normalizeBytes(t, data, DefaultPolicy()); n2.Editable() {
		t.Error("same container editable without releases")
	}
}

func TestNormalizeDevicePermissions(t *testing.T) {
	pol := &Policy{AllowDevices: []string{"/dev/dri"}, BackupRetentionDays: 7}
	n := normalizeBytes(t, mutateInspect(t, func(m map[string]any) {
		m["HostConfig"].(map[string]any)["Devices"] = []map[string]string{
			{"PathOnHost": "/dev/dri/renderD128", "PathInContainer": "/dev/dri/renderD128", "CgroupPermissions": "rwm"},
		}
	}), pol)
	if !n.Editable() {
		t.Fatalf("rwm device: violations = %v, want editable (G1)", n.Violations)
	}
	if got := n.Spec.Devices; len(got) != 1 || got[0].Permissions != "rw" {
		t.Errorf("devices = %v, want rw", got)
	}
	want := []Adjustment{{Path: "devices[/dev/dri/renderD128].permissions", Old: "rwm", New: "rw"}}
	if !reflect.DeepEqual(n.Adjustments, want) {
		t.Errorf("Adjustments = %v, want %v", n.Adjustments, want)
	}
	n = normalizeBytes(t, mutateInspect(t, func(m map[string]any) {
		m["HostConfig"].(map[string]any)["Devices"] = []map[string]string{
			{"PathOnHost": "/dev/dri/renderD128", "PathInContainer": "/dev/dri/renderD128", "CgroupPermissions": "m"},
		}
	}), pol)
	if n.Editable() {
		t.Error("mknod-only device accepted")
	}
}

func TestNormalizeEntrypointKeepsCmd(t *testing.T) {
	n := normalizeBytes(t, mutateInspect(t, func(m map[string]any) {
		c := m["Config"].(map[string]any)
		c["Entrypoint"] = []string{"/bin/sh"}
		c["Cmd"] = nil
	}), DefaultPolicy())
	if !n.Editable() {
		t.Fatal(n.Violations)
	}
	if !slices.Equal(n.Spec.Entrypoint, []string{"/bin/sh"}) || n.Spec.Command == nil || len(n.Spec.Command) != 0 {
		t.Errorf("entrypoint/command = %q / %#v, want explicit empty command", n.Spec.Entrypoint, n.Spec.Command)
	}
	b, err := Build(n.Spec, strings.Repeat("A", 22), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	if !strings.Contains(string(raw), `"Cmd":[]`) {
		t.Errorf("create body %s lacks explicit empty Cmd", raw)
	}
}

func TestNormalizeImageChangeDropsImageEnv(t *testing.T) {
	n := normalizeBytes(t, mutateInspect(t, nil), DefaultPolicy())
	for _, e := range n.Spec.Env {
		if e.Name == "PATH" || e.Name == "HEALTHCHECK_URL" {
			t.Errorf("image env %s kept in spec", e.Name)
		}
	}
	n.Spec.Image = "jellyfin/jellyfin:10.11"
	b, err := Build(n.Spec, strings.Repeat("A", 22), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Env, []string{"TZ=Europe/Berlin"}) {
		t.Errorf("create body env = %v, want only the override", b.Env)
	}
}

func TestRevision(t *testing.T) {
	rev := func(f func(m map[string]any)) string {
		in, err := ParseInspect(mutateInspect(t, f))
		if err != nil {
			t.Fatal(err)
		}
		return in.Revision
	}
	base := rev(nil)
	if len(base) != 43 {
		t.Errorf("revision %q, want 43 chars base64url", base)
	}
	if got := rev(func(m map[string]any) {
		nets := m["NetworkSettings"].(map[string]any)["Networks"].(map[string]any)
		nets["bridge"].(map[string]any)["IPAddress"] = "172.17.0.9"
		m["State"].(map[string]any)["Pid"] = 9999
	}); got != base {
		t.Error("runtime-only change altered the revision")
	}
	if got := rev(func(m map[string]any) { m["Config"].(map[string]any)["Env"] = []string{"TZ=UTC"} }); got == base {
		t.Error("env change kept the revision")
	}
	if got := rev(func(m map[string]any) {
		nets := m["NetworkSettings"].(map[string]any)["Networks"].(map[string]any)
		nets["bridge"].(map[string]any)["NetworkID"] = strings.Repeat("f", 64)
	}); got == base {
		t.Error("network id change kept the revision")
	}
}

func TestParseInspectLimits(t *testing.T) {
	if _, err := ParseInspect(make([]byte, MaxInspectSize+1)); err == nil {
		t.Error("oversized inspect accepted")
	}
	if _, err := ParseInspect([]byte(`{"Id":"x"}`)); err == nil {
		t.Error("inspect without Config/HostConfig accepted")
	}
}

func FuzzNormalizeInspect(f *testing.F) {
	f.Add(readFixture(f, "inspect_jellyfin.json"))
	for _, name := range realFixtures {
		f.Add(readReal(f, name))
	}
	f.Add([]byte(`{"Config":{},"HostConfig":{"MaskedPaths":null},"NetworkSettings":{"Networks":{"x":{"NetworkID":1}}}}`))
	f.Add([]byte(`{"Id":"aaaaaaaaaaaaaaaa","Config":{"Labels":{"com.docker.compose.project":"p"}},"HostConfig":{"Binds":["a:b:c:d"],"Tmpfs":{"/t":"size=1g"}},"Mounts":[{"Type":"volume","Name":"x"}]}`))
	img := jellyfinImage(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		in, err := ParseInspect(data)
		if err != nil {
			return
		}
		n := Normalize(in, img, DefaultPolicy(), 4)
		if !n.Editable() {
			return
		}
		// editable => no Config/HostConfig key outside the allowlist is set.
		var raw struct {
			Config     map[string]json.RawMessage
			HostConfig map[string]json.RawMessage
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatalf("ParseInspect accepted what Unmarshal rejects: %v", err)
		}
		for k, v := range raw.Config {
			if !configKeys[k] && !isDefaultJSON(v) {
				t.Fatalf("editable with Config.%s = %s", k, v)
			}
		}
		for k, v := range raw.HostConfig {
			if !hostConfigKeys[k] && !isDefaultJSON(v) {
				t.Fatalf("editable with HostConfig.%s = %s", k, v)
			}
		}
		if in.Host.Privileged || len(in.Host.Sysctls) > 0 || len(in.Host.DeviceRequests) > 0 || in.MaskedPathsModified {
			t.Fatalf("editable despite hard ban: %+v", in.Host)
		}
		if _, err := Build(n.Spec, strings.Repeat("A", 22), n.NetworkIDs); err != nil {
			t.Fatalf("editable spec does not build: %v", err)
		}
	})
}

func TestNormalizeProtectedLabelsStayEditable(t *testing.T) {
	in, err := ParseInspect(mutateInspect(t, func(m map[string]any) {
		labels := m["Config"].(map[string]any)["Labels"].(map[string]any)
		labels["com.docker.x"] = "img" // inherited from the image unchanged
	}))
	if err != nil {
		t.Fatal(err)
	}
	img := jellyfinImage(t)
	img.Labels = maps.Clone(img.Labels)
	img.Labels["com.docker.x"] = "img"
	n := Normalize(in, img, nil, 4)
	if !n.Editable() {
		t.Fatalf("image label + job label: violations = %v, want editable", n.Violations)
	}
	if _, ok := n.Spec.Labels["com.docker.x"]; ok {
		t.Errorf("image label in spec: %v", n.Spec.Labels)
	}
	if _, ok := n.Spec.Labels[JobLabel]; ok {
		t.Errorf("job label in spec: %v", n.Spec.Labels)
	}
	// A client spec without those labels does not count as removing them.
	s := *n.Spec
	s.Labels = map[string]string{"app": "media"}
	if vs := Validate(&s, ValidateContext{OldLabels: n.Spec.Labels, NumCPU: 4}); len(vs) != 0 {
		t.Errorf("Validate(spec without inherited labels) = %v, want none", vs)
	}
}

func TestAdjustmentSensitive(t *testing.T) {
	pol := &Policy{AllowDevices: []string{"/dev/dri"}, BackupRetentionDays: 7}
	n := normalizeBytes(t, mutateInspect(t, func(m map[string]any) {
		m["HostConfig"].(map[string]any)["Devices"] = []map[string]string{
			{"PathOnHost": "/dev/dri/renderD128", "PathInContainer": "/dev/dri/renderD128", "CgroupPermissions": "rwm"},
		}
	}), pol)
	if len(n.Adjustments) != 1 || n.Adjustments[0].Sensitive {
		t.Errorf("Normalize rwm device: Adjustments = %+v, want one non-sensitive", n.Adjustments)
	}

	got := markSensitive([]Adjustment{{Path: "env.X", Old: "a", New: "b"}, {Path: "devices[/dev/dri]"}})
	if !got[0].Sensitive || got[1].Sensitive {
		t.Errorf("markSensitive() = %+v, want env.X sensitive, devices not", got)
	}

	b, err := json.Marshal(Adjustment{Path: "env.X", Sensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"path":"env.X","old":"","new":"","sensitive":true}`; string(b) != want {
		t.Errorf("json.Marshal(Adjustment) = %s, want %s", b, want)
	}
}
