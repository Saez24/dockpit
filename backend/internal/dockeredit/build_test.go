package dockeredit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

const testJobID = "AbCdEfGhIjKlMnOpQrStUv"

// fullSpec sets every field so the golden test sees every key.
func fullSpec() *EditSpec {
	str := func(s string) *string { return &s }
	stop := 20
	return &EditSpec{
		Name: "app", Image: "ghcr.io/acme/app:1.2",
		Command: []string{"serve"}, Entrypoint: []string{"/entry"},
		WorkingDir: str("/srv/app"), User: str("1000:1000"), Hostname: str("app"),
		Env:    []EnvVar{{"A", "1"}},
		Labels: map[string]string{"traefik.enable": "true", "x": "y"},
		Ports:  []Port{{80, "tcp", "127.0.0.1", 8080}, {53, "udp", "", 0}},
		Network: Network{Mode: "custom", Networks: []NetworkAttachment{
			{Name: "proxy", Aliases: []string{"app"}, IPv4Address: "172.20.0.5", IPv6Address: "fd00::5", MacAddress: "02:42:ac:14:00:05"},
			{Name: "backend"},
		}},
		Mounts: []Mount{
			{Type: "bind", Source: "/srv/data", Target: "/data", ReadOnly: true},
			{Type: "volume", Source: "cfg", Target: "/config"},
			{Type: "tmpfs", Target: "/tmp", TmpfsSizeBytes: 1 << 20, TmpfsMode: 0o1777},
		},
		Devices:            []Device{{Path: "/dev/dri/renderD128", Permissions: "rw"}},
		RestartPolicy:      RestartPolicy{"on-failure", 5},
		Resources:          Resources{MemoryBytes: 512 << 20, MemoryReservationBytes: 256 << 20, MemorySwapBytes: 1 << 30, NanoCPUs: 2e9, CPUShares: 512, CpusetCpus: "0-1", PidsLimit: 100},
		Logging:            Logging{Driver: "json-file", MaxSize: "10m", MaxFile: 3},
		Healthcheck:        &Healthcheck{Test: []string{"CMD", "true"}, IntervalNs: 30e9, TimeoutNs: 5e9, StartPeriodNs: 10e9, StartIntervalNs: 2e9, Retries: 3},
		StopSignal:         str("SIGQUIT"),
		StopTimeoutSeconds: &stop,
		Init:               true, ReadOnlyRootfs: true, Tty: true, OpenStdin: true,
		CapAdd: []string{"NET_ADMIN"}, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"},
		ExtraHosts: []ExtraHost{{"db.local", "10.0.0.2"}, {"gw", "host-gateway"}},
		DNS:        []string{"1.1.1.1"}, DNSSearch: []string{"lan"}, DNSOptions: []string{"ndots:2"},
		ShmSizeBytes: 128 << 20,
		Ulimits:      []Ulimit{{"nofile", 1024, 4096}},
		GroupAdd:     []string{"video"},
	}
}

func permissivePolicy() *Policy {
	return &Policy{
		AllowHostNetwork: true, AllowCapAdd: slices.Sorted(func(yield func(string) bool) {
			for c := range AllowableCaps {
				if !yield(c) {
					return
				}
			}
		}),
		AllowDevices: AllowableDevices, AllowLabelPrefixes: PrivilegedLabelPrefixes, BackupRetentionDays: 7,
	}
}

func netIDs(s *EditSpec) map[string]string {
	ids := map[string]string{}
	for _, n := range s.Network.Networks {
		sum := sha256.Sum256([]byte(n.Name))
		ids[n.Name] = hex.EncodeToString(sum[:])
	}
	return ids
}

// dynamicMaps hold user-chosen keys; the golden list records them as "*".
var dynamicMaps = map[string]bool{
	"Labels": true, "ExposedPorts": true, "HostConfig.PortBindings": true, "NetworkingConfig.EndpointsConfig": true,
}

func keyPaths(prefix string, v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			name := k
			if dynamicMaps[prefix] {
				name = "*"
			}
			p := name
			if prefix != "" {
				p = prefix + "." + name
			}
			out[p] = true
			keyPaths(p, child, out)
		}
	case []any:
		for _, child := range x {
			keyPaths(prefix+"[]", child, out)
		}
	}
}

// goldenCreateKeys is the complete key set of a create body (spec §9.1).
// Adding a key here needs Elena's review.
var goldenCreateKeys = []string{
	"AttachStderr", "AttachStdin", "AttachStdout", "Cmd", "Entrypoint", "Env", "ExposedPorts", "ExposedPorts.*",
	"Healthcheck", "Healthcheck.Interval", "Healthcheck.Retries", "Healthcheck.StartInterval", "Healthcheck.StartPeriod",
	"Healthcheck.Test", "Healthcheck.Timeout", "HostConfig", "HostConfig.AutoRemove", "HostConfig.CapAdd",
	"HostConfig.CapDrop", "HostConfig.CpuShares", "HostConfig.CpusetCpus", "HostConfig.Devices",
	"HostConfig.Devices[].CgroupPermissions", "HostConfig.Devices[].PathInContainer", "HostConfig.Devices[].PathOnHost",
	"HostConfig.Dns", "HostConfig.DnsOptions", "HostConfig.DnsSearch", "HostConfig.ExtraHosts", "HostConfig.GroupAdd",
	"HostConfig.Init", "HostConfig.LogConfig", "HostConfig.LogConfig.Config", "HostConfig.LogConfig.Config.max-file",
	"HostConfig.LogConfig.Config.max-size", "HostConfig.LogConfig.Type", "HostConfig.Memory",
	"HostConfig.MemoryReservation", "HostConfig.MemorySwap", "HostConfig.Mounts", "HostConfig.Mounts[].BindOptions",
	"HostConfig.Mounts[].BindOptions.Propagation", "HostConfig.Mounts[].ReadOnly", "HostConfig.Mounts[].Source",
	"HostConfig.Mounts[].Target", "HostConfig.Mounts[].TmpfsOptions", "HostConfig.Mounts[].TmpfsOptions.Mode",
	"HostConfig.Mounts[].TmpfsOptions.SizeBytes", "HostConfig.Mounts[].Type", "HostConfig.NanoCpus",
	"HostConfig.NetworkMode", "HostConfig.PidsLimit", "HostConfig.PortBindings", "HostConfig.PortBindings.*",
	"HostConfig.PortBindings.*[].HostIp", "HostConfig.PortBindings.*[].HostPort", "HostConfig.PublishAllPorts",
	"HostConfig.ReadonlyRootfs", "HostConfig.RestartPolicy", "HostConfig.RestartPolicy.MaximumRetryCount",
	"HostConfig.RestartPolicy.Name", "HostConfig.SecurityOpt", "HostConfig.ShmSize", "HostConfig.Ulimits",
	"HostConfig.Ulimits[].Hard", "HostConfig.Ulimits[].Name", "HostConfig.Ulimits[].Soft", "Hostname", "Image",
	"Labels", "Labels.*", "NetworkingConfig", "NetworkingConfig.EndpointsConfig", "NetworkingConfig.EndpointsConfig.*",
	"NetworkingConfig.EndpointsConfig.*.Aliases", "NetworkingConfig.EndpointsConfig.*.IPAMConfig",
	"NetworkingConfig.EndpointsConfig.*.IPAMConfig.IPv4Address", "NetworkingConfig.EndpointsConfig.*.IPAMConfig.IPv6Address",
	"NetworkingConfig.EndpointsConfig.*.MacAddress", "OpenStdin", "StdinOnce", "StopSignal", "StopTimeout", "Tty",
	"User", "WorkingDir",
}

func TestCreateBodyGolden(t *testing.T) {
	s := fullSpec()
	if vs := Validate(s, ValidateContext{Policy: permissivePolicy(), NumCPU: 4}); len(vs) != 0 {
		t.Fatalf("fullSpec invalid: %v", vs)
	}
	b, err := Build(s, testJobID, netIDs(s))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	set := map[string]bool{}
	keyPaths("", generic, set)
	got := make([]string, 0, len(set))
	for k := range set {
		got = append(got, k)
	}
	sort.Strings(got)
	want := slices.Clone(goldenCreateKeys)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("create body keys differ.\n got: %q\nwant: %q", got, want)
	}
	for _, forbidden := range []string{
		"HostConfig.Privileged", "HostConfig.Binds", "HostConfig.MaskedPaths", "HostConfig.ReadonlyPaths",
		"HostConfig.Sysctls", "HostConfig.CgroupParent", "HostConfig.DeviceRequests", "HostConfig.DeviceCgroupRules",
		"HostConfig.PidMode", "HostConfig.IpcMode", "HostConfig.UsernsMode", "HostConfig.UTSMode",
		"HostConfig.CgroupnsMode", "HostConfig.VolumesFrom", "HostConfig.Links", "HostConfig.Runtime",
		"HostConfig.Tmpfs", "HostConfig.StorageOpt", "HostConfig.Annotations", "HostConfig.OomScoreAdj", "Volumes",
		"MacAddress", "HostConfig.Mounts[].BindOptions.NonRecursive", "HostConfig.Mounts[].VolumeOptions",
	} {
		if set[forbidden] {
			t.Errorf("create body contains forbidden key %s", forbidden)
		}
	}
	if b.Labels[JobLabel] != testJobID {
		t.Errorf("job label = %q, want %q", b.Labels[JobLabel], testJobID)
	}
	if !strings.Contains(string(raw), `"SecurityOpt":["no-new-privileges:true"]`) {
		t.Errorf("SecurityOpt not the fixed value: %s", raw)
	}
	for id := range b.NetworkingConfig.EndpointsConfig {
		if !reHex64.MatchString(id) {
			t.Errorf("endpoint keyed by %q, want network id", id)
		}
	}
}

func TestBuildErrors(t *testing.T) {
	s := fullSpec()
	if _, err := Build(s, "short", netIDs(s)); !errors.Is(err, ErrBuild) {
		t.Errorf("bad job id: err = %v", err)
	}
	if _, err := Build(s, testJobID, map[string]string{"proxy": strings.Repeat("a", 64)}); !errors.Is(err, ErrBuild) {
		t.Errorf("missing network id: err = %v", err)
	}
	s.SecurityOpt = []string{"seccomp=unconfined"}
	if _, err := Build(s, testJobID, netIDs(s)); !errors.Is(err, ErrBuild) {
		t.Errorf("unvalidated security opt: err = %v", err)
	}
}

// synthInspect wraps a create body into an inspect document the way Docker
// would report it, so Normalize(Build(spec)) can be checked.
func synthInspect(t testing.TB, s *EditSpec, b *CreateBody, ids map[string]string) []byte {
	t.Helper()
	return synthInspectImage(t, s, b, ids, nil)
}

// synthInspectImage also merges the image defaults into Config the way the
// daemon does at create time.
func synthInspectImage(t testing.TB, s *EditSpec, b *CreateBody, ids map[string]string, img *ImageConfig) []byte {
	t.Helper()
	if img != nil {
		mb := *b
		b = &mb
		if b.Entrypoint == nil {
			b.Entrypoint = img.Entrypoint
			if len(b.Cmd) == 0 {
				b.Cmd = img.Cmd
			}
		}
		if b.WorkingDir == "" {
			b.WorkingDir = img.WorkingDir
		}
		if b.StopSignal == "" {
			b.StopSignal = img.StopSignal
		}
		if b.Healthcheck == nil {
			b.Healthcheck = img.Healthcheck
		}
		b.Env = append(slices.Clone(img.Env), b.Env...)
		b.Labels = maps.Clone(b.Labels)
		for k, v := range img.Labels {
			if _, ok := b.Labels[k]; !ok {
				b.Labels[k] = v
			}
		}
		b.ExposedPorts = maps.Clone(b.ExposedPorts)
		if b.ExposedPorts == nil {
			b.ExposedPorts = map[string]struct{}{}
		}
		maps.Copy(b.ExposedPorts, img.ExposedPorts)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	host := cfg["HostConfig"].(map[string]any)
	delete(cfg, "HostConfig")
	delete(cfg, "NetworkingConfig")
	host["MaskedPaths"] = maskedPathsV28
	if img != nil && len(img.Volumes) > 0 {
		cfg["Volumes"] = img.Volumes
	}
	host["ReadonlyPaths"] = defaultReadonlyPaths
	nets := map[string]any{}
	switch s.Network.Mode {
	case "custom":
		byID := map[string]string{}
		for name, id := range ids {
			byID[id] = name
		}
		for id, ep := range b.NetworkingConfig.EndpointsConfig {
			e := map[string]any{"NetworkID": id, "Aliases": ep.Aliases, "MacAddress": ep.MacAddress, "IPAddress": "10.9.9.9"}
			if ep.IPAMConfig != nil {
				e["IPAMConfig"] = ep.IPAMConfig
			}
			nets[byID[id]] = e
		}
	default:
		nets[s.Network.Mode] = map[string]any{"NetworkID": strings.Repeat("9", 64)}
	}
	doc := map[string]any{
		"Id": strings.Repeat("a", 64), "Name": "/" + s.Name, "Image": "sha256:" + strings.Repeat("b", 64),
		"State":  map[string]any{"Status": "running", "Running": true},
		"Config": cfg, "HostConfig": host,
		"NetworkSettings": map[string]any{"Networks": nets},
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// canonical maps semantically equal specs onto one form.
func canonical(s *EditSpec) *EditSpec {
	c := *s
	nilEmpty := func(a []string) []string {
		if len(a) == 0 {
			return nil
		}
		return a
	}
	if c.Entrypoint != nil && c.Command == nil {
		c.Command = []string{}
	}
	if len(c.Env) == 0 {
		c.Env = nil
	}
	if len(c.Labels) == 0 {
		c.Labels = nil
	}
	if len(c.Ports) == 0 {
		c.Ports = nil
	}
	c.Ports = slices.Clone(c.Ports)
	slices.SortFunc(c.Ports, func(a, b Port) int {
		if a.ContainerPort != b.ContainerPort {
			return a.ContainerPort - b.ContainerPort
		}
		return strings.Compare(a.Protocol+a.HostIP, b.Protocol+b.HostIP)
	})
	c.Mounts = slices.Clone(c.Mounts)
	slices.SortFunc(c.Mounts, func(a, b Mount) int { return strings.Compare(a.Target, b.Target) })
	if len(c.Mounts) == 0 {
		c.Mounts = nil
	}
	if len(c.Devices) == 0 {
		c.Devices = nil
	}
	if len(c.ExtraHosts) == 0 {
		c.ExtraHosts = nil
	}
	if len(c.Ulimits) == 0 {
		c.Ulimits = nil
	}
	c.CapAdd, c.CapDrop = nil, nil
	for _, x := range s.CapAdd {
		c.CapAdd = append(c.CapAdd, NormalizeCap(x))
	}
	for _, x := range s.CapDrop {
		c.CapDrop = append(c.CapDrop, NormalizeCap(x))
	}
	if len(c.SecurityOpt) > 0 {
		c.SecurityOpt = []string{"no-new-privileges:true"}
	} else {
		c.SecurityOpt = nil
	}
	c.DNS, c.DNSSearch, c.DNSOptions, c.GroupAdd = nilEmpty(c.DNS), nilEmpty(c.DNSSearch), nilEmpty(c.DNSOptions), nilEmpty(c.GroupAdd)
	if c.ShmSizeBytes == defaultShmSize {
		c.ShmSizeBytes = 0
	}
	if len(c.Network.Networks) > 0 {
		nets := make([]NetworkAttachment, 0, len(c.Network.Networks))
		for _, n := range c.Network.Networks {
			n.MacAddress = "" // the endpoint MAC is runtime state, see report
			n.Aliases = nilEmpty(n.Aliases)
			nets = append(nets, n)
		}
		slices.SortFunc(nets[1:], func(a, b NetworkAttachment) int { return strings.Compare(a.Name, b.Name) })
		c.Network.Networks = nets
	} else {
		c.Network.Networks = nil
	}
	if c.Healthcheck != nil {
		h := *c.Healthcheck
		c.Healthcheck = &h
	}
	return &c
}

func TestBuildNormalizeRoundTrip(t *testing.T) {
	for name, s := range map[string]*EditSpec{"full": fullSpec(), "minimal": validSpec()} {
		pol := permissivePolicy()
		ids := netIDs(s)
		b, err := Build(s, testJobID, ids)
		if err != nil {
			t.Fatalf("%s: Build: %v", name, err)
		}
		in, err := ParseInspect(synthInspect(t, s, b, ids))
		if err != nil {
			t.Fatalf("%s: ParseInspect: %v", name, err)
		}
		n := Normalize(in, &ImageConfig{}, pol, 4)
		if !n.Editable() {
			t.Fatalf("%s: Normalize(Build(spec)) violations = %v", name, n.Violations)
		}
		if got, want := canonical(n.Spec), canonical(s); !reflect.DeepEqual(got, want) {
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(want)
			t.Errorf("%s: round trip differs\n got %s\nwant %s", name, g, w)
		}
	}
}

func FuzzValidateSpec(f *testing.F) {
	for _, s := range []*EditSpec{validSpec(), fullSpec()} {
		b, _ := json.Marshal(s)
		f.Add(b)
	}
	f.Add([]byte(`{"name":"ab","image":"nginx","network":{"mode":"bridge"},"restartPolicy":{"name":"no"},"logging":{"driver":"local"}}`))
	f.Add([]byte(`{"labels":{"a":"1","a":"2"}}`))
	pol := permissivePolicy()
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := DecodeSpec(strings.NewReader(string(data)), MaxPreviewBody)
		if err != nil {
			return
		}
		if vs := Validate(s, ValidateContext{Policy: pol, NumCPU: 4}); len(vs) > 0 {
			return
		}
		// /dev/dri is expanded before Build (G2).
		devs, _, err := ExpandDevices(s.Devices, fakeDRI, fakeDevStat)
		if err != nil {
			return
		}
		s.Devices = devs
		// An accepted spec must build and survive Normalize(Build(spec))
		// without violations: the idempotence of Validate(Build(spec)).
		ids := netIDs(s)
		b, err := Build(s, testJobID, ids)
		if err != nil {
			t.Fatalf("accepted spec does not build: %v", err)
		}
		in, err := ParseInspect(synthInspect(t, s, b, ids))
		if err != nil {
			t.Fatalf("ParseInspect(synth): %v", err)
		}
		n := Normalize(in, &ImageConfig{}, pol, 4)
		if !n.Editable() {
			t.Fatalf("Normalize(Build(spec)) violations = %v for %s", n.Violations, data)
		}
		if got, want := canonical(n.Spec), canonical(s); !reflect.DeepEqual(got, want) {
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(want)
			t.Fatalf("round trip differs\n got %s\nwant %s", g, w)
		}
	})
}

func fakeDRI(string) ([]string, error) { return []string{"renderD128"}, nil }

// fakeDevStat reports every releasable path as the right kind of node.
func fakeDevStat(p string) (DeviceInfo, error) {
	switch {
	case p == "/dev" || p == "/dev/dri" || p == "/dev/net":
		return DeviceInfo{Mode: fs.ModeDir | 0o755}, nil
	case p == "/dev/net/tun":
		return DeviceInfo{Mode: fs.ModeDevice | fs.ModeCharDevice, Major: 10, Minor: 200}, nil
	case strings.HasPrefix(p, "/dev/dri/"):
		return DeviceInfo{Mode: fs.ModeDevice | fs.ModeCharDevice, Major: 226}, nil
	}
	return DeviceInfo{}, fs.ErrNotExist
}
