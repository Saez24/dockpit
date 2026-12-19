package dockeredit

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"unicode/utf8"
)

// MaxInspectSize bounds a Docker inspect response (spec §3); larger ones
// make the container edit_unsupported.
const MaxInspectSize = 4 << 20

// ErrInspect reports an inspect document that cannot be processed.
var ErrInspect = errors.New("unusable container inspect")

// Inspect is the Dockpit-owned view of GET /v1.44/containers/{id}/json. Only
// modelled fields are typed; every other Config/HostConfig/endpoint key with
// a non-default value is recorded in Unsupported. There are deliberately no
// fields for MaskedPaths/ReadonlyPaths: they are only compared against the
// Docker defaults while parsing.
type Inspect struct {
	ID       string
	Name     string
	ImageID  string
	State    ContainerState
	Config   ContainerConfig
	Host     HostConfig
	Networks map[string]Endpoint
	Mounts   []MountPoint
	// Unsupported lists field paths outside the allowlist with a value
	// other than the default ("HostConfig.CpuQuota", ...).
	Unsupported []string
	// MaskedPathsModified is set when MaskedPaths or ReadonlyPaths are not
	// exactly a known Docker default set.
	MaskedPathsModified bool
	// Revision is the base64url SHA-256 over the edit-relevant fields.
	Revision string
}

// ContainerState is the subset of State the edit flow needs.
type ContainerState struct {
	Status    string `json:"Status"`
	Running   bool   `json:"Running"`
	Pid       int    `json:"Pid"`
	StartedAt string `json:"StartedAt"`
}

// HealthConfig is Docker's health check configuration (durations in ns).
type HealthConfig struct {
	Test          []string `json:"Test,omitempty"`
	Interval      int64    `json:"Interval,omitempty"`
	Timeout       int64    `json:"Timeout,omitempty"`
	StartPeriod   int64    `json:"StartPeriod,omitempty"`
	StartInterval int64    `json:"StartInterval,omitempty"`
	Retries       int      `json:"Retries,omitempty"`
}

// ContainerConfig holds the modelled keys of inspect Config.
type ContainerConfig struct {
	Hostname     string
	User         string
	Env          []string
	Cmd          []string
	Entrypoint   []string
	WorkingDir   string
	Labels       map[string]string
	StopSignal   string
	StopTimeout  *int
	Healthcheck  *HealthConfig
	Tty          bool
	OpenStdin    bool
	Image        string
	ExposedPorts map[string]struct{}
	Volumes      map[string]struct{}
	MacAddress   string
	Shell        []string
}

// HostConfig holds the modelled keys of inspect HostConfig.
type HostConfig struct {
	Binds             []string
	LogConfig         LogConfig
	NetworkMode       string
	PortBindings      map[string][]PortBinding
	RestartPolicy     DockerRestartPolicy
	AutoRemove        bool
	CapAdd            []string
	CapDrop           []string
	CgroupnsMode      string
	DNS               []string
	DNSOptions        []string
	DNSSearch         []string
	ExtraHosts        []string
	GroupAdd          []string
	IpcMode           string
	PidMode           string
	UTSMode           string
	UsernsMode        string
	Privileged        bool
	PublishAllPorts   bool
	ReadonlyRootfs    bool
	SecurityOpt       []string
	Tmpfs             map[string]string
	ShmSize           int64
	Sysctls           map[string]string
	Runtime           string
	Isolation         string
	CPUShares         int64
	Memory            int64
	NanoCPUs          int64
	CpusetCpus        string
	Devices           []DeviceMapping
	DeviceCgroupRules []string
	DeviceRequests    []json.RawMessage
	MemoryReservation int64
	MemorySwap        int64
	OomKillDisable    *bool
	OomScoreAdj       int
	PidsLimit         *int64
	Ulimits           []DockerUlimit
	Mounts            []HostMount
	Init              *bool
}

// LogConfig is Docker's log driver configuration.
type LogConfig struct {
	Type   string            `json:"Type"`
	Config map[string]string `json:"Config"`
}

// PortBinding is one host binding of a container port.
type PortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

// DockerRestartPolicy is Docker's restart policy.
type DockerRestartPolicy struct {
	Name              string `json:"Name"`
	MaximumRetryCount int    `json:"MaximumRetryCount"`
}

// DeviceMapping is one entry of HostConfig.Devices.
type DeviceMapping struct {
	PathOnHost        string `json:"PathOnHost"`
	PathInContainer   string `json:"PathInContainer"`
	CgroupPermissions string `json:"CgroupPermissions"`
}

// DockerUlimit is one entry of HostConfig.Ulimits.
type DockerUlimit struct {
	Name string `json:"Name"`
	Soft int64  `json:"Soft"`
	Hard int64  `json:"Hard"`
}

// HostMount is one entry of HostConfig.Mounts (decoded strictly).
type HostMount struct {
	Type          string             `json:"Type"`
	Source        string             `json:"Source"`
	Target        string             `json:"Target"`
	ReadOnly      bool               `json:"ReadOnly"`
	Consistency   string             `json:"Consistency"`
	BindOptions   *HostBindOptions   `json:"BindOptions"`
	VolumeOptions *HostVolumeOptions `json:"VolumeOptions"`
	TmpfsOptions  *HostTmpfsOptions  `json:"TmpfsOptions"`
}

// HostBindOptions are the bind options of a HostMount.
type HostBindOptions struct {
	Propagation            string `json:"Propagation"`
	NonRecursive           bool   `json:"NonRecursive"`
	CreateMountpoint       bool   `json:"CreateMountpoint"`
	ReadOnlyNonRecursive   bool   `json:"ReadOnlyNonRecursive"`
	ReadOnlyForceRecursive bool   `json:"ReadOnlyForceRecursive"`
}

// HostVolumeOptions are the volume options of a HostMount.
type HostVolumeOptions struct {
	NoCopy       bool              `json:"NoCopy"`
	Labels       map[string]string `json:"Labels"`
	DriverConfig json.RawMessage   `json:"DriverConfig"`
	Subpath      string            `json:"Subpath"`
}

// HostTmpfsOptions are the tmpfs options of a HostMount.
type HostTmpfsOptions struct {
	SizeBytes int64             `json:"SizeBytes"`
	Mode      uint32            `json:"Mode"`
	Options   []json.RawMessage `json:"Options"`
}

// Endpoint is the static part of NetworkSettings.Networks[name].
type Endpoint struct {
	NetworkID   string
	IPv4Address string
	IPv6Address string
	Aliases     []string
	MacAddress  string
}

// MountPoint is one entry of the top-level inspect Mounts.
type MountPoint struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Driver      string `json:"Driver"`
	Mode        string `json:"Mode"`
	RW          bool   `json:"RW"`
	Propagation string `json:"Propagation"`
}

// Docker's default masked and read-only paths (moby daemon/pkg/oci
// defaults.go). A container must carry exactly one of the known default sets:
// a missing entry weakens /proc and /sys protection, and an extra entry
// would be dropped silently when Dockpit recreates the container, because
// the create body has no MaskedPaths/ReadonlyPaths fields (spec §9.1).
var (
	// maskedPathsV25 is the set of Docker 25–27 (with the powercap fix,
	// GHSA-jq35-85cj-fj4p).
	maskedPathsV25 = []string{
		"/proc/asound", "/proc/acpi", "/proc/kcore", "/proc/keys", "/proc/latency_stats",
		"/proc/timer_list", "/proc/timer_stats", "/proc/sched_debug", "/proc/scsi", "/sys/firmware",
		"/sys/devices/virtual/powercap",
	}
	// maskedPathsV28 adds /proc/interrupts and the per-CPU thermal_throttle
	// directories that exist on the host (GHSA-6fw5-f8r9-fgfm).
	maskedPathsV28       = append(slices.Clone(maskedPathsV25), "/proc/interrupts")
	reThermalThrottle    = regexp.MustCompile(`^/sys/devices/system/cpu/cpu[0-9]{1,4}/thermal_throttle$`)
	defaultReadonlyPaths = []string{"/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger"}
)

// maskedPathsDefault reports whether got is exactly a known default set.
func maskedPathsDefault(got []string) bool {
	if !uniqueStrings(got) {
		return false
	}
	if sameSet(got, maskedPathsV25) {
		return true
	}
	static := slices.DeleteFunc(slices.Clone(got), reThermalThrottle.MatchString)
	return sameSet(static, maskedPathsV28)
}

// readonlyPathsDefault reports whether got is exactly Docker's default set.
func readonlyPathsDefault(got []string) bool {
	return uniqueStrings(got) && sameSet(got, defaultReadonlyPaths)
}

func uniqueStrings(a []string) bool {
	seen := make(map[string]bool, len(a))
	for _, x := range a {
		if seen[x] {
			return false
		}
		seen[x] = true
	}
	return true
}

// sameSet reports whether a and b hold the same strings (both duplicate-free).
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range b {
		if !slices.Contains(a, x) {
			return false
		}
	}
	return true
}

// ParseInspect parses a container inspect document of at most
// MaxInspectSize bytes.
func ParseInspect(data []byte) (*Inspect, error) {
	if len(data) > MaxInspectSize {
		return nil, fmt.Errorf("%w: larger than %d bytes", ErrInspect, MaxInspectSize)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: invalid utf-8", ErrInspect)
	}
	var w struct {
		ID              string                     `json:"Id"`
		Name            string                     `json:"Name"`
		Image           string                     `json:"Image"`
		State           ContainerState             `json:"State"`
		Config          map[string]json.RawMessage `json:"Config"`
		HostConfig      map[string]json.RawMessage `json:"HostConfig"`
		NetworkSettings struct {
			Networks map[string]json.RawMessage `json:"Networks"`
		} `json:"NetworkSettings"`
		Mounts []MountPoint `json:"Mounts"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInspect, err)
	}
	if w.Config == nil || w.HostConfig == nil {
		return nil, fmt.Errorf("%w: missing Config or HostConfig", ErrInspect)
	}
	in := &Inspect{ID: w.ID, Name: w.Name, ImageID: w.Image, State: w.State, Mounts: w.Mounts}
	p := &fieldParser{in: in}
	p.config(w.Config)
	p.hostConfig(w.HostConfig)
	in.Networks = map[string]Endpoint{}
	for name, raw := range w.NetworkSettings.Networks {
		in.Networks[name] = p.endpoint(name, raw)
	}
	sort.Strings(in.Unsupported)
	rev, err := revision(&w.ID, &w.Name, &w.Image, w.Config, w.HostConfig, w.NetworkSettings.Networks, w.Mounts)
	if err != nil {
		return nil, fmt.Errorf("%w: revision: %w", ErrInspect, err)
	}
	in.Revision = rev
	return in, nil
}

type fieldParser struct{ in *Inspect }

func (p *fieldParser) unsupported(path string) { p.in.Unsupported = append(p.in.Unsupported, path) }

// decodeInto decodes raw into dst; a type mismatch marks the field
// unsupported (fail closed).
func (p *fieldParser) decodeInto(path string, raw json.RawMessage, dst any) {
	if err := json.Unmarshal(raw, dst); err != nil {
		p.unsupported(path)
	}
}

// ConfigKeys are the inspect Config keys that are modelled or ignored on
// purpose. Every other key must hold its default value.
var configKeys = map[string]bool{
	"Hostname": true, "User": true, "Env": true, "Cmd": true, "Entrypoint": true,
	"WorkingDir": true, "Labels": true, "StopSignal": true, "StopTimeout": true,
	"Healthcheck": true, "Tty": true, "OpenStdin": true, "Image": true,
	"ExposedPorts": true, "Volumes": true, "MacAddress": true, "Shell": true,
	// Not carried over; always sent as false (spec §5.1).
	"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "StdinOnce": true,
}

func (p *fieldParser) config(m map[string]json.RawMessage) {
	c := &p.in.Config
	targets := map[string]any{
		"Hostname": &c.Hostname, "User": &c.User, "Env": &c.Env, "Cmd": &c.Cmd,
		"Entrypoint": &c.Entrypoint, "WorkingDir": &c.WorkingDir, "Labels": &c.Labels,
		"StopSignal": &c.StopSignal, "StopTimeout": &c.StopTimeout, "Healthcheck": &c.Healthcheck,
		"Tty": &c.Tty, "OpenStdin": &c.OpenStdin, "Image": &c.Image,
		"ExposedPorts": &c.ExposedPorts, "Volumes": &c.Volumes, "MacAddress": &c.MacAddress,
		"Shell": &c.Shell,
	}
	for k, raw := range m {
		path := "Config." + k
		if dst, ok := targets[k]; ok {
			p.decodeInto(path, raw, dst)
			continue
		}
		if configKeys[k] {
			continue
		}
		if !isDefaultJSON(raw) {
			p.unsupported(path)
		}
	}
}

// hostConfigKeys are the modelled HostConfig keys; see hostConfig.
var hostConfigKeys = map[string]bool{
	"Binds": true, "LogConfig": true, "NetworkMode": true, "PortBindings": true,
	"RestartPolicy": true, "AutoRemove": true, "CapAdd": true, "CapDrop": true,
	"CgroupnsMode": true, "Dns": true, "DnsOptions": true, "DnsSearch": true,
	"ExtraHosts": true, "GroupAdd": true, "IpcMode": true, "PidMode": true,
	"UTSMode": true, "UsernsMode": true, "Privileged": true, "PublishAllPorts": true,
	"ReadonlyRootfs": true, "SecurityOpt": true, "Tmpfs": true, "ShmSize": true,
	"Sysctls": true, "Runtime": true, "Isolation": true, "CpuShares": true,
	"Memory": true, "NanoCpus": true, "CpusetCpus": true, "Devices": true,
	"DeviceCgroupRules": true, "DeviceRequests": true, "MemoryReservation": true,
	"MemorySwap": true, "OomKillDisable": true, "OomScoreAdj": true, "PidsLimit": true,
	"Ulimits": true, "Mounts": true, "Init": true,
	"MaskedPaths": true, "ReadonlyPaths": true, // compared, never carried over
	"ConsoleSize": true, // TTY size, set by the client at attach time
}

func (p *fieldParser) hostConfig(m map[string]json.RawMessage) {
	h := &p.in.Host
	targets := map[string]any{
		"Binds": &h.Binds, "LogConfig": &h.LogConfig, "NetworkMode": &h.NetworkMode,
		"PortBindings": &h.PortBindings, "RestartPolicy": &h.RestartPolicy,
		"AutoRemove": &h.AutoRemove, "CapAdd": &h.CapAdd, "CapDrop": &h.CapDrop,
		"CgroupnsMode": &h.CgroupnsMode, "Dns": &h.DNS, "DnsOptions": &h.DNSOptions,
		"DnsSearch": &h.DNSSearch, "ExtraHosts": &h.ExtraHosts, "GroupAdd": &h.GroupAdd,
		"IpcMode": &h.IpcMode, "PidMode": &h.PidMode, "UTSMode": &h.UTSMode,
		"UsernsMode": &h.UsernsMode, "Privileged": &h.Privileged,
		"PublishAllPorts": &h.PublishAllPorts, "ReadonlyRootfs": &h.ReadonlyRootfs,
		"SecurityOpt": &h.SecurityOpt, "Tmpfs": &h.Tmpfs, "ShmSize": &h.ShmSize,
		"Sysctls": &h.Sysctls, "Runtime": &h.Runtime, "Isolation": &h.Isolation,
		"CpuShares": &h.CPUShares, "Memory": &h.Memory, "NanoCpus": &h.NanoCPUs,
		"CpusetCpus": &h.CpusetCpus, "Devices": &h.Devices,
		"DeviceCgroupRules": &h.DeviceCgroupRules, "DeviceRequests": &h.DeviceRequests,
		"MemoryReservation": &h.MemoryReservation, "MemorySwap": &h.MemorySwap,
		"OomKillDisable": &h.OomKillDisable, "OomScoreAdj": &h.OomScoreAdj,
		"PidsLimit": &h.PidsLimit, "Ulimits": &h.Ulimits, "Init": &h.Init,
	}
	maskedSeen := map[string]bool{}
	for k, raw := range m {
		path := "HostConfig." + k
		switch {
		case targets[k] != nil:
			p.decodeInto(path, raw, targets[k])
		case k == "Mounts":
			p.hostMounts(raw)
		case k == "MaskedPaths" || k == "ReadonlyPaths":
			maskedSeen[k] = true
			ok := maskedPathsDefault
			if k == "ReadonlyPaths" {
				ok = readonlyPathsDefault
			}
			var got []string
			if json.Unmarshal(raw, &got) != nil || !ok(got) {
				p.in.MaskedPathsModified = true
			}
		case k == "ConsoleSize":
		default:
			if !isDefaultJSON(raw) {
				p.unsupported(path)
			}
		}
	}
	if !maskedSeen["MaskedPaths"] || !maskedSeen["ReadonlyPaths"] {
		p.in.MaskedPathsModified = true
	}
}

func (p *fieldParser) hostMounts(raw json.RawMessage) {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		p.unsupported("HostConfig.Mounts")
		return
	}
	for _, r := range list {
		var hm HostMount
		dec := json.NewDecoder(bytes.NewReader(r))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&hm); err != nil {
			p.unsupported("HostConfig.Mounts")
			continue
		}
		p.in.Host.Mounts = append(p.in.Host.Mounts, hm)
	}
}

// endpointIgnored are runtime keys of an endpoint; they say nothing about the
// configuration and are not compared.
var endpointIgnored = map[string]bool{
	"EndpointID": true, "Gateway": true, "IPAddress": true, "IPPrefixLen": true,
	"IPv6Gateway": true, "GlobalIPv6Address": true, "GlobalIPv6PrefixLen": true,
	"DNSNames": true,
}

func (p *fieldParser) endpoint(name string, raw json.RawMessage) Endpoint {
	base := "NetworkSettings.Networks." + name
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		p.unsupported(base)
		return Endpoint{}
	}
	var ep Endpoint
	for k, v := range m {
		path := base + "." + k
		switch {
		case k == "NetworkID":
			p.decodeInto(path, v, &ep.NetworkID)
		case k == "Aliases":
			p.decodeInto(path, v, &ep.Aliases)
		case k == "MacAddress":
			p.decodeInto(path, v, &ep.MacAddress)
		case k == "IPAMConfig":
			var ipam map[string]json.RawMessage
			if json.Unmarshal(v, &ipam) != nil {
				p.unsupported(path)
				continue
			}
			for ik, iv := range ipam {
				switch ik {
				case "IPv4Address":
					p.decodeInto(path+"."+ik, iv, &ep.IPv4Address)
				case "IPv6Address":
					p.decodeInto(path+"."+ik, iv, &ep.IPv6Address)
				default:
					if !isDefaultJSON(iv) {
						p.unsupported(path + "." + ik)
					}
				}
			}
		case endpointIgnored[k]:
		default:
			if !isDefaultJSON(v) {
				p.unsupported(path)
			}
		}
	}
	return ep
}

// isDefaultJSON reports whether raw is a zero value: null, false, 0, "",
// [], {} or an array of numeric zeros.
func isDefaultJSON(raw json.RawMessage) bool {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return false
	}
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case json.Number:
		f, err := x.Float64()
		return err == nil && f == 0
	case map[string]any:
		return len(x) == 0
	case []any:
		for _, e := range x {
			n, ok := e.(json.Number)
			if !ok {
				return false
			}
			if f, err := n.Float64(); err != nil || f != 0 {
				return false
			}
		}
		return true
	}
	return false
}

// endpointStatic are the endpoint keys that enter the revision.
var endpointStatic = []string{"IPAMConfig", "Links", "Aliases", "DriverOpts", "NetworkID", "MacAddress"}

// revision hashes the edit-relevant inspect fields (spec §3.1): Id, Name,
// Image, Config, HostConfig, the static part of NetworkSettings.Networks and
// Mounts. encoding/json sorts map keys, so re-marshalling generic values is
// canonical; numbers keep their literal form via UseNumber.
func revision(id, name, image *string, cfg, host, nets map[string]json.RawMessage, mounts []MountPoint) (string, error) {
	generic := func(m map[string]json.RawMessage) (map[string]any, error) {
		out := make(map[string]any, len(m))
		for k, raw := range m {
			var v any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	}
	c, err := generic(cfg)
	if err != nil {
		return "", err
	}
	h, err := generic(host)
	if err != nil {
		return "", err
	}
	n := make(map[string]any, len(nets))
	for name, raw := range nets {
		var full map[string]json.RawMessage
		if err := json.Unmarshal(raw, &full); err != nil {
			return "", err
		}
		static := map[string]json.RawMessage{}
		for _, k := range endpointStatic {
			if v, ok := full[k]; ok {
				static[k] = v
			}
		}
		g, err := generic(static)
		if err != nil {
			return "", err
		}
		n[name] = g
	}
	doc := map[string]any{"Id": *id, "Name": *name, "Image": *image, "Config": c, "HostConfig": h, "Networks": n, "Mounts": mounts}
	b, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// ImageConfig is the subset of GET /images/{ref}/json the normalisation
// compares against.
type ImageConfig struct {
	ID string
	// OS and Architecture are the platform of the image.
	OS           string
	Architecture string
	Env          []string
	Labels       map[string]string
	Cmd          []string
	Entrypoint   []string
	WorkingDir   string
	User         string
	Healthcheck  *HealthConfig
	StopSignal   string
	ExposedPorts map[string]struct{}
	Volumes      map[string]struct{}
	Shell        []string
}

// ParseImage parses an image inspect document (unknown keys are irrelevant
// here: the image only supplies defaults).
func ParseImage(data []byte) (*ImageConfig, error) {
	if len(data) > MaxInspectSize {
		return nil, fmt.Errorf("%w: image larger than %d bytes", ErrInspect, MaxInspectSize)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: image invalid utf-8", ErrInspect)
	}
	var w struct {
		ID           string `json:"Id"`
		OS           string `json:"Os"`
		Architecture string `json:"Architecture"`
		Config       struct {
			Env          []string            `json:"Env"`
			Labels       map[string]string   `json:"Labels"`
			Cmd          []string            `json:"Cmd"`
			Entrypoint   []string            `json:"Entrypoint"`
			WorkingDir   string              `json:"WorkingDir"`
			User         string              `json:"User"`
			Healthcheck  *HealthConfig       `json:"Healthcheck"`
			StopSignal   string              `json:"StopSignal"`
			ExposedPorts map[string]struct{} `json:"ExposedPorts"`
			Volumes      map[string]struct{} `json:"Volumes"`
			Shell        []string            `json:"Shell"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("%w: image: %w", ErrInspect, err)
	}
	c := w.Config
	return &ImageConfig{
		ID: w.ID, OS: w.OS, Architecture: w.Architecture, Env: c.Env, Labels: c.Labels, Cmd: c.Cmd, Entrypoint: c.Entrypoint,
		WorkingDir: c.WorkingDir, User: c.User, Healthcheck: c.Healthcheck, StopSignal: c.StopSignal,
		ExposedPorts: c.ExposedPorts, Volumes: c.Volumes, Shell: c.Shell,
	}, nil
}
