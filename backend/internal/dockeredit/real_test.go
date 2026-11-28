package dockeredit

import (
	"encoding/json"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// realFixtures are anonymised inspect outputs from a Debian VM (Docker
// 29.10.0, API 1.57); see testdata/real/README.md.
var realFixtures = []string{"postgresql", "Paperless-NGX", "Pi-hole", "Portainer"}

func readReal(t testing.TB, name string) []byte {
	t.Helper()
	return readFixture(t, "real/inspect_"+name+".json")
}

// imageFromContainer derives the image defaults from the container itself
// (the VM run did not capture image inspects): exposed ports, volumes,
// entrypoint, cmd, working dir, stop signal, health check and the OCI
// labels come from the image in all four stacks.
func imageFromContainer(t testing.TB, data []byte) *ImageConfig {
	t.Helper()
	var w struct {
		Config struct {
			ExposedPorts map[string]struct{}
			Volumes      map[string]struct{}
			Entrypoint   []string
			Cmd          []string
			WorkingDir   string
			StopSignal   string
			Healthcheck  *HealthConfig
			Labels       map[string]string
		}
	}
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	c := w.Config
	img := &ImageConfig{
		ExposedPorts: c.ExposedPorts, Volumes: c.Volumes, Entrypoint: c.Entrypoint, Cmd: c.Cmd,
		WorkingDir: c.WorkingDir, StopSignal: c.StopSignal, Healthcheck: c.Healthcheck, Labels: map[string]string{},
	}
	for k, v := range c.Labels {
		if strings.HasPrefix(k, "org.opencontainers.") {
			img.Labels[k] = v
		}
	}
	return img
}

// stripCompose removes the com.docker.compose.* labels from a fixture.
func stripCompose(t testing.TB, data []byte) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	labels := m["Config"].(map[string]any)["Labels"].(map[string]any)
	maps.DeleteFunc(labels, func(k string, _ any) bool { return strings.HasPrefix(k, "com.docker.compose.") })
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// realBindEnv is a VM-like host: one root file system, /home on it, the
// acting admin "admin" (UID 1000) owns /home/admin.
func realBindEnv(t testing.TB) *BindEnv {
	t.Helper()
	host := mustTable(t, "1 0 8:1 / / rw - ext4 /dev/vda1 rw", "2 1 0:25 / /run rw - tmpfs tmpfs rw")
	env := &BindEnv{
		Host: host, Self: host, Roots: []string{"/srv", "/mnt", "/media", "/home"},
		Admin: "admin", Accounts: PasswdFile{"admin": {Name: "admin", UID: 1000, Home: "/home/admin"}},
		LoginDefs: DefaultLoginDefs, Walker: &fakeWalker{self: host},
	}
	mustPrepare(t, env)
	return env
}

func localVolumes(string) (string, map[string]string, bool, error) { return "local", nil, true, nil }

func TestRealFixturesCompose(t *testing.T) {
	projects := map[string]string{}
	for _, name := range realFixtures {
		data := readReal(t, name)
		in, err := ParseInspect(data)
		if err != nil {
			t.Fatalf("%s: ParseInspect: %v", name, err)
		}
		if len(in.Unsupported) != 0 || in.MaskedPathsModified {
			t.Errorf("%s: API 1.57 fields not tolerated: unsupported=%v masked=%v", name, in.Unsupported, in.MaskedPathsModified)
		}
		n := Normalize(in, imageFromContainer(t, data), DefaultPolicy(), 4)
		var compose *Violation
		for i, v := range n.Violations {
			if v.Code == CodeComposeManaged {
				compose = &n.Violations[i]
			} else {
				t.Errorf("%s: unexpected violation %v (reserved com.docker.* labels are existing labels)", name, v)
			}
		}
		if compose == nil || compose.Project == "" {
			t.Fatalf("%s: violations = %v, want compose_managed with project", name, n.Violations)
		}
		projects[name] = compose.Project

		mv, _ := CheckMounts(realBindEnv(t), n.Spec, localVolumes)
		if name == "Portainer" {
			if len(mv) != 1 || mv[0].Path != "mounts[/var/run/docker.sock]" {
				t.Errorf("Portainer mount violations = %v, want exactly the docker.sock bind", mv)
			}
		} else if len(mv) != 0 {
			t.Errorf("%s: mount violations = %v", name, mv)
		}
	}
	t.Logf("compose projects: %v", projects)
}

func TestRealFixturesStripped(t *testing.T) {
	tests := []struct {
		name   string
		check  func(t *testing.T, s *EditSpec)
		mounts int
	}{
		{"postgresql", func(t *testing.T, s *EditSpec) {
			// Binds string and HostConfig.Mounts file bind both become mounts.
			want := []Mount{
				{Type: "bind", Source: "/home/admin/compose/secrets/postgresql_password.txt", Target: "/run/secrets/postgresql_password", ReadOnly: true},
				{Type: "bind", Source: "/home/admin/volumes/databases/postgresql19", Target: "/var/lib/postgresql"},
			}
			if !reflect.DeepEqual(s.Mounts, want) {
				t.Errorf("mounts = %+v", s.Mounts)
			}
			if len(s.Network.Networks) != 1 || !slices.Equal(s.Network.Networks[0].Aliases, []string{"postgresql"}) {
				t.Errorf("networks = %+v, want deduplicated alias", s.Network.Networks)
			}
		}, 2},
		{"Paperless-NGX", func(t *testing.T, s *EditSpec) {
			for _, m := range s.Mounts {
				if m.Type != "bind" || m.ReadOnly || !strings.HasPrefix(m.Source, "/home/admin/volumes/paperless/") {
					t.Errorf("mount %+v, want rw bind under /home/admin", m)
				}
			}
			if s.Network.Mode != "custom" || len(s.Network.Networks) != 2 || s.Network.Networks[0].Name != "proxy-net" {
				t.Errorf("networks = %+v, want proxy-net first, then redis-net", s.Network)
			}
			if !slices.Equal(s.Ports, []Port{{ContainerPort: 8000, Protocol: "tcp", HostPort: 8000}}) {
				t.Errorf("ports = %+v", s.Ports)
			}
		}, 4},
		{"Pi-hole", func(t *testing.T, s *EditSpec) {
			nets := s.Network.Networks
			if len(nets) != 2 || nets[0].Name != "lan-net" || nets[0].IPv4Address != "192.0.2.49" || nets[1].Name != "proxy-net" || nets[1].IPv4Address != "" {
				t.Errorf("networks = %+v", nets)
			}
			if s.Hostname == nil || *s.Hostname != "pihole" {
				t.Errorf("hostname = %v", s.Hostname)
			}
		}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data := readReal(t, tc.name)
			img := imageFromContainer(t, data)
			in, err := ParseInspect(stripCompose(t, data))
			if err != nil {
				t.Fatal(err)
			}
			n := Normalize(in, img, DefaultPolicy(), 4)
			if !n.Editable() {
				t.Fatalf("violations = %v, want editable", n.Violations)
			}
			if len(n.Spec.Mounts) != tc.mounts {
				t.Errorf("%d mounts, want %d", len(n.Spec.Mounts), tc.mounts)
			}
			tc.check(t, n.Spec)
			if mv, _ := CheckMounts(realBindEnv(t), n.Spec, localVolumes); len(mv) != 0 {
				t.Errorf("mount violations = %v", mv)
			}

			// Round trip: Normalize(Build(spec)) gives the same spec back.
			ids := n.NetworkIDs
			b, err := Build(n.Spec, testJobID, ids)
			if err != nil {
				t.Fatal(err)
			}
			in2, err := ParseInspect(synthInspectImage(t, n.Spec, b, ids, img))
			if err != nil {
				t.Fatal(err)
			}
			n2 := Normalize(in2, img, DefaultPolicy(), 4)
			if !n2.Editable() {
				t.Fatalf("round trip violations = %v", n2.Violations)
			}
			if got, want := canonical(n2.Spec), canonical(n.Spec); !reflect.DeepEqual(got, want) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				t.Errorf("round trip differs\n got %s\nwant %s", g, w)
			}
		})
	}
}

// lanNet is the macvlan network of the VM (testdata/real/README.md).
const lanNet = `{"Name":"lan-net","Id":"7aed1140e0cfd4b0ad2ccc1528bbd578ec600c37f60143ab908894424cedacd3","Scope":"local","Driver":"macvlan",
"IPAM":{"Driver":"default","Options":{},"Config":[{"Subnet":"192.0.2.0/24","IPRange":"192.0.2.248/30","Gateway":"192.0.2.1","AuxiliaryAddresses":{"debian":"192.0.2.101","unraid":"192.0.2.90"}}]},
"Internal":false,"Attachable":false,"Options":{"parent":"enp1s0"}}`

func TestCheckNetworkAttachmentMacvlan(t *testing.T) {
	n, err := ParseNetwork([]byte(lanNet))
	if err != nil {
		t.Fatal(err)
	}
	host := []netip.Addr{netip.MustParseAddr("192.0.2.50"), netip.MustParseAddr("::1")}
	tests := []struct {
		ip   string
		code string
	}{
		{"192.0.2.49", ""}, // Pi-hole: inside the subnet, outside IPRange
		{"192.0.2.250", ""},
		{"192.0.2.1", CodeIPConflict},   // gateway
		{"192.0.2.101", CodeIPConflict}, // auxiliary "debian"
		{"192.0.2.90", CodeIPConflict},  // auxiliary "unraid"
		{"192.0.2.50", CodeIPConflict},  // host address
		{"198.51.100.5", CodeIPOutsideSubnet},
	}
	for _, tc := range tests {
		vs := CheckNetworkAttachment(NetworkAttachment{Name: "lan-net", IPv4Address: tc.ip}, n, host)
		got := ""
		if len(vs) > 0 {
			got = vs[0].Code
		}
		if got != tc.code {
			t.Errorf("CheckNetworkAttachment(%s) = %v, want %q", tc.ip, vs, tc.code)
		}
	}
	// The same address on a bridge network is no conflict (Docker checks it).
	br := *n
	br.Driver = "bridge"
	if vs := CheckNetworkAttachment(NetworkAttachment{Name: "x", IPv4Address: "192.0.2.101"}, &br, host); len(vs) != 0 {
		t.Errorf("bridge: %v", vs)
	}
	for _, mod := range []func(n *NetworkInfo){
		func(n *NetworkInfo) { n.Driver = "host" },
		func(n *NetworkInfo) { n.Scope = "swarm" },
		func(n *NetworkInfo) { n.Scope = "global" },
		func(n *NetworkInfo) { n.ID = "short" },
		func(n *NetworkInfo) { n.Name, n.Driver = "bridge", "bridge" }, // predefined, addressed by ID
	} {
		bad := *n
		mod(&bad)
		if vs := CheckNetworkAttachment(NetworkAttachment{Name: "x"}, &bad, nil); len(vs) != 1 || vs[0].Code != CodeNetworkUnsupported {
			t.Errorf("%+v: %v, want %s", bad, vs, CodeNetworkUnsupported)
		}
	}
	att := *n
	att.Scope, att.Attachable, att.Driver = "swarm", true, "overlay"
	if vs := CheckNetworkAttachment(NetworkAttachment{Name: "x"}, &att, nil); len(vs) != 0 {
		t.Errorf("attachable swarm overlay: %v", vs)
	}
	gw := *n
	gw.IPAM = []IPAMPool{{Subnet: "192.0.2.0/24", Gateway: "not-an-ip"}}
	if vs := CheckNetworkAttachment(NetworkAttachment{Name: "x", IPv4Address: "192.0.2.49"}, &gw, nil); len(vs) != 1 || vs[0].Code != CodeIPConflict {
		t.Errorf("unparsable gateway: %v, want fail closed", vs)
	}
}

func TestCheckNetworkAttachmentRequiresSubnet(t *testing.T) {
	n, err := ParseNetwork([]byte(lanNet))
	if err != nil {
		t.Fatal(err)
	}
	n.Driver = "bridge"
	v6 := IPAMPool{Subnet: "2001:db8:1::/64", Gateway: "2001:db8:1::1"}
	tests := []struct {
		name  string
		pools []IPAMPool
		a     NetworkAttachment
		want  []Violation
	}{
		{"no pools ipv4", nil, NetworkAttachment{Name: "x", IPv4Address: "192.0.2.5"},
			[]Violation{{Code: CodeIPRequiresSubnet, Path: "network.networks[x].ipv4Address"}}},
		{"no pools without address", nil, NetworkAttachment{Name: "x"}, nil},
		{"only ipv6 pool, ipv4 address", []IPAMPool{v6}, NetworkAttachment{Name: "x", IPv4Address: "192.0.2.5"},
			[]Violation{{Code: CodeIPRequiresSubnet, Path: "network.networks[x].ipv4Address"}}},
		{"only ipv4 pool, ipv6 address", n.IPAM, NetworkAttachment{Name: "x", IPv6Address: "2001:db8:1::5"},
			[]Violation{{Code: CodeIPRequiresSubnet, Path: "network.networks[x].ipv6Address"}}},
		{"unparsable subnet counts as missing", []IPAMPool{{Subnet: "bogus"}}, NetworkAttachment{Name: "x", IPv4Address: "192.0.2.5"},
			[]Violation{{Code: CodeIPRequiresSubnet, Path: "network.networks[x].ipv4Address"}}},
		{"dual stack inside", append([]IPAMPool{v6}, n.IPAM...), NetworkAttachment{Name: "x", IPv4Address: "192.0.2.5", IPv6Address: "2001:db8:1::5"}, nil},
		{"family present, outside", []IPAMPool{v6}, NetworkAttachment{Name: "x", IPv6Address: "2001:db8:2::5"},
			[]Violation{{Code: CodeIPOutsideSubnet, Path: "network.networks[x].ipv6Address"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nw := *n
			nw.IPAM = tc.pools
			got := CheckNetworkAttachment(tc.a, &nw, nil)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("CheckNetworkAttachment(%+v) = %v, want %v", tc.a, got, tc.want)
			}
		})
	}
}

func TestNetworkEditable(t *testing.T) {
	id := strings.Repeat("ab", 32)
	tests := []struct {
		name, id, driver, scope string
		attachable              bool
		want                    bool
	}{
		{"app-net", id, "bridge", "local", false, true},
		{"lan", id, "macvlan", "local", false, true},
		{"lan6", id, "ipvlan", "local", false, true},
		{"ov", id, "overlay", "swarm", true, true},
		{"ov", id, "overlay", "swarm", false, false},
		{"ingress", id, "overlay", "swarm", false, false},
		{"bridge", id, "bridge", "local", false, false},
		{"host", id, "host", "local", false, false},
		{"none", id, "null", "local", false, false},
		{"app-net", "short", "bridge", "local", false, false},
		{"app-net", id, "weave", "local", false, false},
		{"app-net", id, "bridge", "global", false, false},
	}
	for _, tc := range tests {
		if got := NetworkEditable(tc.name, tc.id, tc.driver, tc.scope, tc.attachable); got != tc.want {
			t.Errorf("NetworkEditable(%q, %q, %q, %q, %v) = %v, want %v", tc.name, tc.id, tc.driver, tc.scope, tc.attachable, got, tc.want)
		}
	}
}
