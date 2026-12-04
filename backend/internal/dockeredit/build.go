package dockeredit

import (
	"errors"
	"fmt"
	"strconv"
)

// CreateBody is the Dockpit-owned body for POST /v1.44/containers/create
// (spec §9.1). It contains only allowlisted fields: there is no Privileged,
// Binds, MaskedPaths, ReadonlyPaths, Sysctls, CgroupParent, DeviceRequests,
// PidMode/IpcMode/UsernsMode, VolumesFrom or free-form SecurityOpt. A golden
// test pins the serialised key set.
type CreateBody struct {
	Hostname     string              `json:"Hostname,omitempty"`
	User         string              `json:"User,omitempty"`
	AttachStdin  bool                `json:"AttachStdin"`
	AttachStdout bool                `json:"AttachStdout"`
	AttachStderr bool                `json:"AttachStderr"`
	StdinOnce    bool                `json:"StdinOnce"`
	Tty          bool                `json:"Tty"`
	OpenStdin    bool                `json:"OpenStdin"`
	Env          []string            `json:"Env"`
	Cmd          []string            `json:"Cmd"`
	Entrypoint   []string            `json:"Entrypoint"`
	Image        string              `json:"Image"`
	WorkingDir   string              `json:"WorkingDir,omitempty"`
	Labels       map[string]string   `json:"Labels"`
	StopSignal   string              `json:"StopSignal,omitempty"`
	StopTimeout  *int                `json:"StopTimeout,omitempty"`
	Healthcheck  *HealthConfig       `json:"Healthcheck,omitempty"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts,omitempty"`

	HostConfig       CreateHostConfig `json:"HostConfig"`
	NetworkingConfig NetworkingConfig `json:"NetworkingConfig"`
}

// CreateHostConfig is the allowlisted HostConfig of CreateBody.
type CreateHostConfig struct {
	Mounts            []CreateMount            `json:"Mounts"`
	Tmpfs             map[string]string        `json:"Tmpfs,omitempty"`
	PortBindings      map[string][]PortBinding `json:"PortBindings,omitempty"`
	PublishAllPorts   bool                     `json:"PublishAllPorts"`
	NetworkMode       string                   `json:"NetworkMode"`
	RestartPolicy     DockerRestartPolicy      `json:"RestartPolicy"`
	CapAdd            []string                 `json:"CapAdd,omitempty"`
	CapDrop           []string                 `json:"CapDrop,omitempty"`
	SecurityOpt       NoNewPrivileges          `json:"SecurityOpt"`
	DNS               []string                 `json:"Dns,omitempty"`
	DNSSearch         []string                 `json:"DnsSearch,omitempty"`
	DNSOptions        []string                 `json:"DnsOptions,omitempty"`
	ExtraHosts        []string                 `json:"ExtraHosts,omitempty"`
	GroupAdd          []string                 `json:"GroupAdd,omitempty"`
	Init              *bool                    `json:"Init,omitempty"`
	ReadonlyRootfs    bool                     `json:"ReadonlyRootfs"`
	ShmSize           int64                    `json:"ShmSize,omitempty"`
	Memory            int64                    `json:"Memory,omitempty"`
	MemoryReservation int64                    `json:"MemoryReservation,omitempty"`
	MemorySwap        int64                    `json:"MemorySwap,omitempty"`
	NanoCPUs          int64                    `json:"NanoCpus,omitempty"`
	CPUShares         int64                    `json:"CpuShares,omitempty"`
	CpusetCpus        string                   `json:"CpusetCpus,omitempty"`
	PidsLimit         *int64                   `json:"PidsLimit,omitempty"`
	Ulimits           []DockerUlimit           `json:"Ulimits,omitempty"`
	LogConfig         CreateLogConfig          `json:"LogConfig"`
	Devices           []DeviceMapping          `json:"Devices,omitempty"`
	AutoRemove        bool                     `json:"AutoRemove"`
}

// NoNewPrivileges serialises as SecurityOpt: either ["no-new-privileges:true"]
// or null. It cannot carry any other option.
type NoNewPrivileges bool

// MarshalJSON implements json.Marshaler.
func (n NoNewPrivileges) MarshalJSON() ([]byte, error) {
	if n {
		return []byte(`["no-new-privileges:true"]`), nil
	}
	return []byte(`null`), nil
}

// CreateMount is one entry of HostConfig.Mounts. Binds are always sent this
// way, never as HostConfig.Binds.
type CreateMount struct {
	Type          string               `json:"Type"`
	Source        string               `json:"Source,omitempty"`
	Target        string               `json:"Target"`
	ReadOnly      bool                 `json:"ReadOnly"`
	BindOptions   *CreateBindOptions   `json:"BindOptions,omitempty"`
	VolumeOptions *CreateVolumeOptions `json:"VolumeOptions,omitempty"`
	TmpfsOptions  *CreateTmpfsOptions  `json:"TmpfsOptions,omitempty"`
}

// CreateBindOptions pins propagation to rprivate.
type CreateBindOptions struct {
	Propagation string `json:"Propagation"`
}

// CreateVolumeOptions is reserved for NoCopy; it is always empty in step 1.
type CreateVolumeOptions struct{}

// CreateTmpfsOptions are the tmpfs size and mode.
type CreateTmpfsOptions struct {
	SizeBytes int64  `json:"SizeBytes,omitempty"`
	Mode      uint32 `json:"Mode,omitempty"`
}

// CreateLogConfig is the log driver with only max-size and max-file.
type CreateLogConfig struct {
	Type   string          `json:"Type"`
	Config CreateLogOption `json:"Config"`
}

// CreateLogOption holds the two permitted log options.
type CreateLogOption struct {
	MaxSize string `json:"max-size,omitempty"`
	MaxFile string `json:"max-file,omitempty"`
}

// NetworkingConfig keys endpoints by network ID (M4).
type NetworkingConfig struct {
	EndpointsConfig map[string]CreateEndpoint `json:"EndpointsConfig,omitempty"`
}

// CreateEndpoint is the allowlisted endpoint configuration.
type CreateEndpoint struct {
	IPAMConfig *CreateIPAM `json:"IPAMConfig,omitempty"`
	Aliases    []string    `json:"Aliases,omitempty"`
	MacAddress string      `json:"MacAddress,omitempty"`
}

// CreateIPAM holds static addresses.
type CreateIPAM struct {
	IPv4Address string `json:"IPv4Address,omitempty"`
	IPv6Address string `json:"IPv6Address,omitempty"`
}

// ErrBuild reports a spec that cannot be turned into a create body.
var ErrBuild = errors.New("cannot build create body")

// Build turns a validated spec into the create body. jobID is set as the
// io.dockpit.edit.job label (B4). networkIDs maps every network name of the
// spec to the ID verified in the plan (M4). Build does not validate the
// spec; callers must have run Validate, ExpandDevices and the host checks.
func Build(s *EditSpec, jobID string, networkIDs map[string]string) (*CreateBody, error) {
	if !reJobID.MatchString(jobID) {
		return nil, fmt.Errorf("%w: job id", ErrBuild)
	}
	b := &CreateBody{
		Tty: s.Tty, OpenStdin: s.OpenStdin,
		Image: s.Image, Labels: map[string]string{},
		StopTimeout: s.StopTimeoutSeconds,
	}
	if s.Hostname != nil {
		b.Hostname = *s.Hostname
	}
	if s.User != nil {
		b.User = *s.User
	}
	if s.WorkingDir != nil {
		b.WorkingDir = *s.WorkingDir
	}
	if s.StopSignal != nil {
		b.StopSignal = *s.StopSignal
	}
	for _, e := range s.Env {
		b.Env = append(b.Env, e.Name+"="+e.Value)
	}
	for k, v := range s.Labels {
		b.Labels[k] = v
	}
	b.Labels[JobLabel] = jobID

	// With an own entrypoint Docker drops the image Cmd, so Cmd is always
	// sent explicitly then (spec §4).
	b.Entrypoint = s.Entrypoint
	b.Cmd = s.Command
	if s.Entrypoint != nil && s.Command == nil {
		b.Cmd = []string{}
	}
	if h := s.Healthcheck; h != nil {
		b.Healthcheck = &HealthConfig{
			Test: h.Test, Interval: h.IntervalNs, Timeout: h.TimeoutNs,
			StartPeriod: h.StartPeriodNs, StartInterval: h.StartIntervalNs, Retries: h.Retries,
		}
	}

	hc := &b.HostConfig
	hc.Mounts = []CreateMount{}
	for _, m := range s.Mounts {
		cm := CreateMount{Type: m.Type, Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly}
		switch m.Type {
		case "bind":
			cm.BindOptions = &CreateBindOptions{Propagation: "rprivate"}
		case "volume":
		case "tmpfs":
			if m.TmpfsNoExec || m.TmpfsNoSuid || m.ReadOnly {
				options := "rw"
				if m.ReadOnly {
					options = "ro"
				}
				if m.TmpfsNoExec {
					options += ",noexec"
				}
				if m.TmpfsNoSuid {
					options += ",nosuid"
				}
				if m.TmpfsSizeBytes != 0 {
					options += ",size=" + strconv.FormatInt(m.TmpfsSizeBytes, 10)
				}
				if m.TmpfsMode != 0 {
					options += ",mode=" + strconv.FormatUint(uint64(m.TmpfsMode), 8)
				}
				if hc.Tmpfs == nil {
					hc.Tmpfs = make(map[string]string)
				}
				hc.Tmpfs[m.Target] = options
				continue
			}
			cm.Source = ""
			if m.TmpfsSizeBytes != 0 || m.TmpfsMode != 0 {
				cm.TmpfsOptions = &CreateTmpfsOptions{SizeBytes: m.TmpfsSizeBytes, Mode: m.TmpfsMode}
			}
		default:
			return nil, fmt.Errorf("%w: mount type", ErrBuild)
		}
		hc.Mounts = append(hc.Mounts, cm)
	}
	for _, p := range s.Ports {
		key := strconv.Itoa(p.ContainerPort) + "/" + p.Protocol
		if hc.PortBindings == nil {
			hc.PortBindings = map[string][]PortBinding{}
			b.ExposedPorts = map[string]struct{}{}
		}
		hp := ""
		if p.HostPort > 0 {
			hp = strconv.Itoa(p.HostPort)
		}
		hc.PortBindings[key] = append(hc.PortBindings[key], PortBinding{HostIP: p.HostIP, HostPort: hp})
		b.ExposedPorts[key] = struct{}{}
	}
	hc.PublishAllPorts = s.PublishAllPorts
	hc.RestartPolicy = DockerRestartPolicy{Name: s.RestartPolicy.Name, MaximumRetryCount: s.RestartPolicy.MaximumRetryCount}
	for _, c := range s.CapAdd {
		hc.CapAdd = append(hc.CapAdd, NormalizeCap(c))
	}
	for _, c := range s.CapDrop {
		hc.CapDrop = append(hc.CapDrop, NormalizeCap(c))
	}
	for _, o := range s.SecurityOpt {
		if o != "no-new-privileges" && o != "no-new-privileges:true" {
			return nil, fmt.Errorf("%w: security option", ErrBuild)
		}
		hc.SecurityOpt = true
	}
	hc.DNS, hc.DNSSearch, hc.DNSOptions = s.DNS, s.DNSSearch, s.DNSOptions
	for _, h := range s.ExtraHosts {
		hc.ExtraHosts = append(hc.ExtraHosts, h.Host+":"+h.IP)
	}
	hc.GroupAdd = s.GroupAdd
	if s.Init {
		hc.Init = new(true)
	}
	hc.ReadonlyRootfs = s.ReadOnlyRootfs
	hc.ShmSize = s.ShmSizeBytes
	r := s.Resources
	hc.Memory, hc.MemoryReservation, hc.MemorySwap = r.MemoryBytes, r.MemoryReservationBytes, r.MemorySwapBytes
	hc.NanoCPUs, hc.CPUShares, hc.CpusetCpus = r.NanoCPUs, r.CPUShares, r.CpusetCpus
	if r.PidsLimit != 0 {
		hc.PidsLimit = new(r.PidsLimit)
	}
	for _, u := range s.Ulimits {
		hc.Ulimits = append(hc.Ulimits, DockerUlimit{Name: u.Name, Soft: u.Soft, Hard: u.Hard})
	}
	hc.LogConfig.Type = s.Logging.Driver
	hc.LogConfig.Config.MaxSize = s.Logging.MaxSize
	if s.Logging.MaxFile > 0 {
		hc.LogConfig.Config.MaxFile = strconv.Itoa(s.Logging.MaxFile)
	}
	for _, d := range s.Devices {
		// "/dev/dri" must have been expanded by ExpandDevices (G2).
		if !deviceShape(d.Path) || d.Path == "/dev/dri" {
			return nil, fmt.Errorf("%w: device", ErrBuild)
		}
		hc.Devices = append(hc.Devices, DeviceMapping{PathOnHost: d.Path, PathInContainer: d.Path, CgroupPermissions: d.Permissions})
	}

	switch s.Network.Mode {
	case "bridge", "none", "host":
		hc.NetworkMode = s.Network.Mode
	case "custom":
		b.NetworkingConfig.EndpointsConfig = map[string]CreateEndpoint{}
		for i, a := range s.Network.Networks {
			id, ok := networkIDs[a.Name]
			if !ok || !reHex64.MatchString(id) {
				return nil, fmt.Errorf("%w: network %q without verified id", ErrBuild, a.Name)
			}
			if i == 0 {
				hc.NetworkMode = id
			}
			ep := CreateEndpoint{Aliases: a.Aliases, MacAddress: a.MacAddress}
			if a.IPv4Address != "" || a.IPv6Address != "" {
				ep.IPAMConfig = &CreateIPAM{IPv4Address: a.IPv4Address, IPv6Address: a.IPv6Address}
			}
			b.NetworkingConfig.EndpointsConfig[id] = ep
		}
	default:
		return nil, fmt.Errorf("%w: network mode", ErrBuild)
	}
	return b, nil
}
