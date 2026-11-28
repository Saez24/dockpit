package dockeredit

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// validSpec returns a spec that passes Validate with a permissive policy.
func validSpec() *EditSpec {
	return &EditSpec{
		Name:          "jellyfin",
		Image:         "jellyfin/jellyfin:10.10",
		Env:           []EnvVar{{Name: "TZ", Value: "Europe/Berlin"}},
		Labels:        map[string]string{"app": "media"},
		Ports:         []Port{{ContainerPort: 8096, Protocol: "tcp", HostIP: "127.0.0.1", HostPort: 8096}},
		Network:       Network{Mode: "bridge"},
		Mounts:        []Mount{{Type: "bind", Source: "/srv/media", Target: "/media", ReadOnly: true}, {Type: "volume", Source: "jf-config", Target: "/config"}, {Type: "tmpfs", Target: "/cache", TmpfsSizeBytes: 1 << 20, TmpfsMode: 0o1777}},
		RestartPolicy: RestartPolicy{Name: "unless-stopped"},
		Logging:       Logging{Driver: "json-file", MaxSize: "10m", MaxFile: 3},
	}
}

func codes(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Code)
	}
	return out
}

func hasCode(vs []Violation, code string) bool { return slices.Contains(codes(vs), code) }

func TestDecodeSpec(t *testing.T) {
	tests := []struct {
		name string
		body string
		ok   bool
	}{
		{"minimal", `{"name":"ab","image":"nginx"}`, true},
		{"unknown field", `{"name":"ab","privileged":true}`, false},
		{"duplicate key", `{"name":"ab","name":"cd"}`, false},
		{"duplicate label key", `{"labels":{"a":"1","a":"2"}}`, false},
		{"duplicate nested key", `{"network":{"mode":"bridge","mode":"host"}}`, false},
		{"same key in different objects", `{"restartPolicy":{"name":"no"},"logging":{"driver":"local"},"name":"x"}`, true},
		{"invalid utf8", "{\"name\":\"\xff\"}", false},
		{"trailing data", `{"name":"ab"} {}`, false},
		{"not an object", `[]`, false},
		{"empty", ``, false},
		{"case-folded duplicate field", `{"image":"a","IMAGE":"b"}`, false},
		{"case-folded duplicate label", `{"labels":{"Traefik.enable":"1","traefik.Enable":"2"}}`, false},
		{"kelvin sign folds to k", "{\"labels\":{\"k\":\"1\",\"\u212a\":\"2\"}}", false},
		{"too large", `{"name":"` + strings.Repeat("a", 300) + `"}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeSpec(strings.NewReader(tc.body), 256)
			if (err == nil) != tc.ok {
				t.Fatalf("DecodeSpec(%q) err = %v, want ok=%v", tc.body, err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrSpec) {
				t.Errorf("DecodeSpec(%q) err = %v, want ErrSpec", tc.body, err)
			}
		})
	}
}

func TestValidateValid(t *testing.T) {
	if vs := Validate(validSpec(), ValidateContext{NumCPU: 4}); len(vs) != 0 {
		t.Fatalf("Validate(validSpec) = %v, want none", vs)
	}
}

func TestValidateFields(t *testing.T) {
	str := func(s string) *string { return &s }
	pol := &Policy{AllowCapAdd: []string{"NET_ADMIN"}, AllowDevices: []string{"/dev/dri/renderD*"}, AllowLabelPrefixes: []string{"traefik."}, AllowHostNetwork: false}
	tests := []struct {
		name string
		mod  func(s *EditSpec)
		code string // "" = valid
	}{
		{"name too short", func(s *EditSpec) { s.Name = "a" }, CodeInvalidValue},
		{"name 63 chars", func(s *EditSpec) { s.Name = "a" + strings.Repeat("b", 62) }, ""},
		{"name 64 chars", func(s *EditSpec) { s.Name = "a" + strings.Repeat("b", 63) }, CodeInvalidValue},
		{"name backup suffix", func(s *EditSpec) { s.Name = "jf-dockpit-bak-1a2b3c4d" }, CodeNameReserved}, // S-2: name_reserved instead of invalid_value
		{"name with slash", func(s *EditSpec) { s.Name = "/jf" }, CodeInvalidValue},
		{"image bad", func(s *EditSpec) { s.Image = "Nginx:latest" }, CodeInvalidValue},
		{"image id", func(s *EditSpec) { s.Image = "sha256:" + strings.Repeat("a", 64) }, ""},
		{"command NUL", func(s *EditSpec) { s.Command = []string{"a\x00b"} }, CodeInvalidValue},
		{"command newline", func(s *EditSpec) { s.Command = []string{"a\nb"} }, CodeInvalidValue},
		{"command tab ok", func(s *EditSpec) { s.Command = []string{"a\tb"} }, ""},
		{"command too many", func(s *EditSpec) { s.Command = make([]string, 257) }, CodeTooMany},
		{"command arg too long", func(s *EditSpec) { s.Command = []string{strings.Repeat("x", 4097)} }, CodeTooLong},
		{"command total too long", func(s *EditSpec) {
			s.Command = slices.Repeat([]string{strings.Repeat("x", 4096)}, 17)
		}, CodeTooLong},
		{"workingDir relative", func(s *EditSpec) { s.WorkingDir = str("app") }, CodeInvalidValue},
		{"workingDir unclean", func(s *EditSpec) { s.WorkingDir = str("/app/../x") }, CodeInvalidValue},
		{"user name:group", func(s *EditSpec) { s.User = str("1000:1000") }, ""},
		{"user bad", func(s *EditSpec) { s.User = str("root;id") }, CodeInvalidValue},
		{"hostname ok", func(s *EditSpec) { s.Hostname = str("media-box") }, ""},
		{"hostname dot", func(s *EditSpec) { s.Hostname = str("a.b") }, CodeInvalidValue},
		{"env name bad", func(s *EditSpec) { s.Env = []EnvVar{{Name: "1X", Value: ""}} }, CodeInvalidValue},
		{"env duplicate", func(s *EditSpec) { s.Env = []EnvVar{{"A", "1"}, {"A", "2"}} }, CodeDuplicate},
		{"env value newline ok", func(s *EditSpec) { s.Env = []EnvVar{{"A", "x\ny"}} }, ""},
		{"env value CR", func(s *EditSpec) { s.Env = []EnvVar{{"A", "x\ry"}} }, CodeInvalidValue},
		{"env value too long", func(s *EditSpec) { s.Env = []EnvVar{{"A", strings.Repeat("x", 32<<10+1)}} }, CodeTooLong},
		{"env total too long", func(s *EditSpec) {
			for i := range 5 {
				s.Env = append(s.Env, EnvVar{Name: "V" + string(rune('A'+i)), Value: strings.Repeat("x", 32<<10)})
			}
		}, CodeTooLong},
		{"label reserved new", func(s *EditSpec) { s.Labels["com.docker.compose.project"] = "x" }, CodeLabelReserved},
		{"label dockpit new", func(s *EditSpec) { s.Labels[JobLabel] = "x" }, CodeLabelReserved},
		{"label privileged not allowed", func(s *EditSpec) { s.Labels["caddy_0"] = "x" }, CodeLabelPrivileged},
		{"label reserved upper case", func(s *EditSpec) { s.Labels["COM.DOCKER.compose.project"] = "x" }, CodeLabelReserved},
		{"label dockpit mixed case", func(s *EditSpec) { s.Labels["Io.Dockpit.edit.job"] = "x" }, CodeLabelReserved},
		{"label privileged upper case", func(s *EditSpec) { s.Labels["CADDY"] = "x" }, CodeLabelPrivileged},
		{"label privileged mixed case", func(s *EditSpec) { s.Labels["Ofelia.job-exec.x"] = "x" }, CodeLabelPrivileged},
		{"label privileged allowed", func(s *EditSpec) { s.Labels["traefik.enable"] = "true" }, ""},
		{"label key bad", func(s *EditSpec) { s.Labels["-x"] = "1" }, CodeInvalidValue},
		{"port ok random", func(s *EditSpec) { s.Ports = []Port{{80, "tcp", "", 0}} }, ""},
		{"port bad proto", func(s *EditSpec) { s.Ports = []Port{{80, "icmp", "", 0}} }, CodeInvalidValue},
		{"port zero", func(s *EditSpec) { s.Ports = []Port{{0, "tcp", "", 0}} }, CodeInvalidValue},
		{"port host too high", func(s *EditSpec) { s.Ports = []Port{{80, "tcp", "", 65536}} }, CodeInvalidValue},
		{"port ip zone", func(s *EditSpec) { s.Ports = []Port{{80, "tcp", "fe80::1%eth0", 80}} }, CodeInvalidValue},
		{"port ip v6", func(s *EditSpec) { s.Ports = []Port{{80, "tcp", "::1", 80}} }, ""},
		{"port duplicate host", func(s *EditSpec) { s.Ports = []Port{{80, "tcp", "", 8080}, {81, "tcp", "127.0.0.1", 8080}} }, CodeDuplicate},
		{"network host not allowed", func(s *EditSpec) { s.Network = Network{Mode: "host"} }, CodeHostNetwork},
		{"network container mode", func(s *EditSpec) { s.Network = Network{Mode: "container:abc"} }, CodeInvalidValue},
		{"network custom ok", func(s *EditSpec) {
			s.Network = Network{Mode: "custom", Networks: []NetworkAttachment{{Name: "proxy", Aliases: []string{"jf"}, IPv4Address: "172.20.0.5", MacAddress: "02:42:ac:14:00:05"}}}
		}, ""},
		{"network multicast mac", func(s *EditSpec) {
			s.Network = Network{Mode: "custom", Networks: []NetworkAttachment{{Name: "proxy", MacAddress: "01:00:5e:00:00:01"}}}
		}, CodeInvalidValue},
		{"network custom empty", func(s *EditSpec) { s.Network = Network{Mode: "custom"} }, CodeTooMany},
		{"network ipv4 is v6", func(s *EditSpec) {
			s.Network = Network{Mode: "custom", Networks: []NetworkAttachment{{Name: "proxy", IPv4Address: "::1"}}}
		}, CodeInvalidValue},
		{"mount root target", func(s *EditSpec) { s.Mounts = []Mount{{Type: "volume", Source: "v", Target: "/"}} }, CodeInvalidValue},
		{"mount dup target", func(s *EditSpec) {
			s.Mounts = []Mount{{Type: "volume", Source: "v", Target: "/a"}, {Type: "volume", Source: "w", Target: "/a"}}
		}, CodeDuplicate},
		{"bind dotdot", func(s *EditSpec) { s.Mounts = []Mount{{Type: "bind", Source: "/srv/../etc", Target: "/a"}} }, CodeInvalidValue},
		{"bind colon", func(s *EditSpec) { s.Mounts = []Mount{{Type: "bind", Source: "/srv/a:b", Target: "/a"}} }, CodeInvalidValue},
		{"bind comma", func(s *EditSpec) { s.Mounts = []Mount{{Type: "bind", Source: "/srv/a,b", Target: "/a"}} }, CodeInvalidValue},
		{"mount npipe", func(s *EditSpec) { s.Mounts = []Mount{{Type: "npipe", Source: "x", Target: "/a"}} }, CodeMountType},
		{"tmpfs too big", func(s *EditSpec) { s.Mounts = []Mount{{Type: "tmpfs", Target: "/a", TmpfsSizeBytes: 16<<30 + 1}} }, CodeInvalidValue},
		{"tmpfs mode too big", func(s *EditSpec) { s.Mounts = []Mount{{Type: "tmpfs", Target: "/a", TmpfsMode: 0o2000}} }, CodeInvalidValue},
		{"device allowed", func(s *EditSpec) { s.Devices = []Device{{Path: "/dev/dri/renderD128", Permissions: "rw"}} }, ""},
		{"device mknod perm", func(s *EditSpec) { s.Devices = []Device{{Path: "/dev/dri/renderD128", Permissions: "rwm"}} }, CodeDeviceNotAllowed},
		{"device not released", func(s *EditSpec) { s.Devices = []Device{{Path: "/dev/net/tun", Permissions: "rw"}} }, CodeDeviceNotAllowed},
		{"device by-path", func(s *EditSpec) { s.Devices = []Device{{Path: "/dev/dri/by-path/pci-0000", Permissions: "rw"}} }, CodeDeviceNotAllowed},
		{"device sda", func(s *EditSpec) { s.Devices = []Device{{Path: "/dev/sda", Permissions: "rw"}} }, CodeDeviceNotAllowed},
		{"restart retries with always", func(s *EditSpec) { s.RestartPolicy = RestartPolicy{"always", 3} }, CodeInvalidValue},
		{"restart on-failure 100", func(s *EditSpec) { s.RestartPolicy = RestartPolicy{"on-failure", 100} }, ""},
		{"restart on-failure 101", func(s *EditSpec) { s.RestartPolicy = RestartPolicy{"on-failure", 101} }, CodeInvalidValue},
		{"restart empty", func(s *EditSpec) { s.RestartPolicy = RestartPolicy{} }, CodeInvalidValue},
		{"memory too small", func(s *EditSpec) { s.Resources.MemoryBytes = 1 << 20 }, CodeInvalidValue},
		{"memory reservation above", func(s *EditSpec) { s.Resources = Resources{MemoryBytes: 64 << 20, MemoryReservationBytes: 65 << 20} }, CodeInvalidValue},
		{"swap below memory", func(s *EditSpec) { s.Resources = Resources{MemoryBytes: 64 << 20, MemorySwapBytes: 32 << 20} }, CodeInvalidValue},
		{"swap unlimited", func(s *EditSpec) { s.Resources = Resources{MemoryBytes: 64 << 20, MemorySwapBytes: -1} }, ""},
		{"nanocpus above cpus", func(s *EditSpec) { s.Resources.NanoCPUs = 5e9 }, CodeInvalidValue},
		{"cpushares 1", func(s *EditSpec) { s.Resources.CPUShares = 1 }, CodeInvalidValue},
		{"cpuset ok", func(s *EditSpec) { s.Resources.CpusetCpus = "0-3,6" }, ""},
		{"cpuset bad", func(s *EditSpec) { s.Resources.CpusetCpus = "0-" }, CodeInvalidValue},
		{"pids -2", func(s *EditSpec) { s.Resources.PidsLimit = -2 }, CodeInvalidValue},
		{"logging syslog", func(s *EditSpec) { s.Logging = Logging{Driver: "syslog"} }, CodeInvalidValue},
		{"logging size bad", func(s *EditSpec) { s.Logging.MaxSize = "10M" }, CodeInvalidValue},
		{"logging maxfile 101", func(s *EditSpec) { s.Logging.MaxFile = 101 }, CodeInvalidValue},
		{"health none", func(s *EditSpec) { s.Healthcheck = &Healthcheck{Test: []string{"NONE"}} }, ""},
		{"health cmd-shell 3", func(s *EditSpec) { s.Healthcheck = &Healthcheck{Test: []string{"CMD-SHELL", "a", "b"}} }, CodeInvalidValue},
		{"health interval 500ms", func(s *EditSpec) { s.Healthcheck = &Healthcheck{Test: []string{"CMD", "true"}, IntervalNs: 5e8} }, CodeInvalidValue},
		{"health retries 101", func(s *EditSpec) { s.Healthcheck = &Healthcheck{Test: []string{"CMD", "true"}, Retries: 101} }, CodeInvalidValue},
		{"stop signal ok", func(s *EditSpec) { s.StopSignal = str("SIGQUIT") }, ""},
		{"stop signal bad", func(s *EditSpec) { s.StopSignal = str("15") }, CodeInvalidValue},
		{"stop timeout 301", func(s *EditSpec) { v := 301; s.StopTimeoutSeconds = &v }, CodeInvalidValue},
		{"cap allowed", func(s *EditSpec) { s.CapAdd = []string{"CAP_NET_ADMIN"} }, ""},
		{"cap allowable not released", func(s *EditSpec) { s.CapAdd = []string{"NET_RAW"} }, CodeCapNotAllowed},
		{"cap sys_admin", func(s *EditSpec) { s.CapAdd = []string{"SYS_ADMIN"} }, CodeCapForbidden},
		{"cap CAP_SYS_ADMIN", func(s *EditSpec) { s.CapAdd = []string{"CAP_SYS_ADMIN"} }, CodeCapForbidden},
		{"cap ALL", func(s *EditSpec) { s.CapAdd = []string{"ALL"} }, CodeCapForbidden},
		{"cap unknown", func(s *EditSpec) { s.CapAdd = []string{"WAKE_ALARM"} }, CodeCapForbidden},
		{"cap lowercase", func(s *EditSpec) { s.CapAdd = []string{"net_admin"} }, CodeInvalidValue},
		{"capdrop ALL", func(s *EditSpec) { s.CapDrop = []string{"ALL"} }, ""},
		{"capdrop bad", func(s *EditSpec) { s.CapDrop = []string{"x"} }, CodeInvalidValue},
		{"secopt nnp", func(s *EditSpec) { s.SecurityOpt = []string{"no-new-privileges:true"} }, ""},
		{"secopt seccomp", func(s *EditSpec) { s.SecurityOpt = []string{"seccomp=unconfined"} }, CodeSecurityOpt},
		{"secopt apparmor", func(s *EditSpec) { s.SecurityOpt = []string{"apparmor=unconfined"} }, CodeSecurityOpt},
		{"secopt systempaths", func(s *EditSpec) { s.SecurityOpt = []string{"systempaths=unconfined"} }, CodeSecurityOpt},
		{"secopt label", func(s *EditSpec) { s.SecurityOpt = []string{"label=disable"} }, CodeSecurityOpt},
		{"extrahost gateway", func(s *EditSpec) { s.ExtraHosts = []ExtraHost{{"host.docker.internal", "host-gateway"}} }, ""},
		{"extrahost bad ip", func(s *EditSpec) { s.ExtraHosts = []ExtraHost{{"a.b", "1.2.3"}} }, CodeInvalidValue},
		{"dns bad", func(s *EditSpec) { s.DNS = []string{"dns.google"} }, CodeInvalidValue},
		{"dns option ok", func(s *EditSpec) { s.DNSOptions = []string{"ndots:2"} }, ""},
		{"dns option bad", func(s *EditSpec) { s.DNSOptions = []string{"ndots:200"} }, CodeInvalidValue},
		{"shm too small", func(s *EditSpec) { s.ShmSizeBytes = 1024 }, CodeInvalidValue},
		{"ulimit nofile ok", func(s *EditSpec) { s.Ulimits = []Ulimit{{"nofile", 1024, 1048576}} }, ""},
		{"ulimit soft>hard", func(s *EditSpec) { s.Ulimits = []Ulimit{{"nofile", 2, 1}} }, CodeInvalidValue},
		{"ulimit memlock", func(s *EditSpec) { s.Ulimits = []Ulimit{{"memlock", 1, 1}} }, CodeInvalidValue},
		{"groupadd number", func(s *EditSpec) { s.GroupAdd = []string{"44"} }, ""},
		{"groupadd bad", func(s *EditSpec) { s.GroupAdd = []string{"Video"} }, CodeInvalidValue},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := validSpec()
			tc.mod(s)
			vs := Validate(s, ValidateContext{Policy: pol, NumCPU: 4})
			if tc.code == "" {
				if len(vs) != 0 {
					t.Errorf("Validate() = %v, want none", vs)
				}
				return
			}
			if !hasCode(vs, tc.code) {
				t.Errorf("Validate() = %v, want code %s", vs, tc.code)
			}
		})
	}
}

func TestValidateLabelsUnchangedExisting(t *testing.T) {
	old := map[string]string{"com.docker.compose.version": "2", "traefik.enable": "true"}
	s := validSpec()
	s.Labels = map[string]string{"com.docker.compose.version": "2", "traefik.enable": "true"}
	if vs := Validate(s, ValidateContext{OldLabels: old}); len(vs) != 0 {
		t.Errorf("unchanged existing labels: Validate() = %v, want none", vs)
	}
	s.Labels["traefik.enable"] = "false"
	if vs := Validate(s, ValidateContext{OldLabels: old}); !hasCode(vs, CodeLabelPrivileged) {
		t.Errorf("changed privileged label: Validate() = %v, want %s", vs, CodeLabelPrivileged)
	}
	delete(s.Labels, "traefik.enable") // removing is a change as well (L-2)
	if vs := Validate(s, ValidateContext{OldLabels: old}); !hasCode(vs, CodeLabelPrivileged) {
		t.Errorf("removed privileged label: Validate() = %v, want %s", vs, CodeLabelPrivileged)
	}
}

func TestValidateLabelsRemoved(t *testing.T) {
	traefik := &Policy{AllowLabelPrefixes: []string{"traefik."}}
	tests := []struct {
		name     string
		old, new map[string]string
		pol      *Policy
		want     []Violation
	}{
		{"reserved docker removed", map[string]string{"com.docker.foo": "a"}, map[string]string{}, nil,
			[]Violation{{Code: CodeLabelReserved, Path: "labels.com.docker.foo"}}},
		{"reserved dockpit removed", map[string]string{"io.dockpit.x": "a"}, nil, nil,
			[]Violation{{Code: CodeLabelReserved, Path: "labels.io.dockpit.x"}}},
		{"reserved mixed case removed", map[string]string{"Com.Docker.Foo": "a"}, map[string]string{}, nil,
			[]Violation{{Code: CodeLabelReserved, Path: "labels.Com.Docker.Foo"}}},
		{"reserved renamed by case", map[string]string{"com.docker.foo": "a"}, map[string]string{"COM.DOCKER.FOO": "a"}, nil,
			[]Violation{{Code: CodeLabelReserved, Path: "labels.COM.DOCKER.FOO"}, {Code: CodeLabelReserved, Path: "labels.com.docker.foo"}}},
		{"reserved kept", map[string]string{"com.docker.foo": "a"}, map[string]string{"com.docker.foo": "a"}, nil, nil},
		{"privileged removed", map[string]string{"traefik.enable": "true"}, map[string]string{}, nil,
			[]Violation{{Code: CodeLabelPrivileged, Path: "labels.traefik.enable"}}},
		{"privileged removed released", map[string]string{"traefik.enable": "true"}, map[string]string{}, traefik, nil},
		{"normal removed", map[string]string{"foo": "a"}, map[string]string{}, nil, nil},
		{"several removed sorted", map[string]string{"io.dockpit.b": "1", "com.docker.a": "1", "caddy": "x"}, nil, nil,
			[]Violation{{Code: CodeLabelPrivileged, Path: "labels.caddy"}, {Code: CodeLabelReserved, Path: "labels.com.docker.a"}, {Code: CodeLabelReserved, Path: "labels.io.dockpit.b"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := validSpec()
			s.Labels = tc.new
			got := Validate(s, ValidateContext{Policy: tc.pol, OldLabels: tc.old, NumCPU: 4})
			slices.SortFunc(got, func(a, b Violation) int { return strings.Compare(a.Path, b.Path) })
			if !slices.Equal(got, tc.want) {
				t.Errorf("Validate(old=%v, new=%v) = %v, want %v", tc.old, tc.new, got, tc.want)
			}
		})
	}
	// Removal order must not depend on map iteration.
	old := map[string]string{"io.dockpit.b": "1", "com.docker.a": "1", "caddy": "x"}
	first := Validate(validSpec(), ValidateContext{OldLabels: old})
	for range 20 {
		if got := Validate(validSpec(), ValidateContext{OldLabels: old}); !slices.Equal(got, first) {
			t.Fatalf("Validate() order not deterministic: %v vs %v", got, first)
		}
	}
}

func TestSensitive(t *testing.T) {
	tests := map[string]bool{
		"env.TZ": true, "labels.a": true, "command": true, "command[0]": true, "entrypoint": true,
		"healthcheck.test": true, "healthcheck": true, "image": false, "ports[80/tcp]": false,
		"envx": false, "healthcheck.retries": false, "capAdd": false, "mounts[/config]": false,
	}
	for p, want := range tests {
		if got := Sensitive(p); got != want {
			t.Errorf("Sensitive(%q) = %v, want %v", p, got, want)
		}
	}
}

// TestNameReserved covers N10: "-dockpit-bak-" anywhere in the name, in any
// case, is name_reserved (S-2, K-1).
func TestNameReserved(t *testing.T) {
	for _, name := range []string{"foo-dockpit-bak-1a2b3c4d", "foo-dockpit-bak-x", "a-dockpit-bak-b", "a-DockPit-BAK-b", "x-DOCKPIT-BAK-"} {
		s := validSpec()
		s.Name = name
		vs := Validate(s, ValidateContext{NumCPU: 4})
		if !slices.Contains(vs, Violation{Code: CodeNameReserved, Path: "name"}) {
			t.Errorf("Validate(name=%q) = %v, want %s at name", name, vs, CodeNameReserved)
		}
	}
	for _, name := range []string{"dockpit-bak", "a-dockpit-bakery", "a-dockpitbak-b"} {
		s := validSpec()
		s.Name = name
		if vs := Validate(s, ValidateContext{NumCPU: 4}); hasCode(vs, CodeNameReserved) {
			t.Errorf("Validate(name=%q) = %v, want no %s", name, vs, CodeNameReserved)
		}
	}
}
