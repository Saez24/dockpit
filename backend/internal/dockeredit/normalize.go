package dockeredit

import (
	"cmp"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// JobLabel marks a container created by an edit job (spec §6.2, B4). It is
// removed silently during normalisation.
const JobLabel = "io.dockpit.edit.job"

// defaultShmSize is Docker's default /dev/shm size; it normalises to 0.
const defaultShmSize = 64 << 20

var reHex64 = regexp.MustCompile(`^[a-f0-9]{64}$`)

// AnonymousVolume is an anonymous volume of the existing container that is
// mounted explicitly in the new one (spec §6.5).
type AnonymousVolume struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// Normalized is the result of normalising an existing container.
type Normalized struct {
	Spec *EditSpec
	// Violations are the read-only reasons (spec §5.3); empty means editable.
	Violations       []Violation
	AnonymousVolumes []AnonymousVolume
	// NetworkIDs maps the network names of Spec to their IDs (M4).
	NetworkIDs map[string]string
	// Adjustments are values Normalize changed on purpose (e.g. device
	// permissions rwm -> rw). They are real changes to the container and
	// must be shown in the preview.
	Adjustments []Adjustment
}

// Adjustment is a value that differs between the existing container and the
// spec Dockpit would recreate it with, without the user asking for it.
// Sensitive follows [Sensitive] like [Change.Sensitive]: clients mask the
// values. It is set centrally by markSensitive, never by the producer.
//
// Path is written verbatim to the audit log (S-2). It MUST be an identifier
// only and never contain Old, New or any other user-supplied value.
type Adjustment struct {
	Path      string `json:"path"`
	Old       string `json:"old"`
	New       string `json:"new"`
	Sensitive bool   `json:"sensitive"`
}

// markSensitive sets Sensitive on every adjustment from its path and returns
// a for chaining. It modifies a in place.
func markSensitive(a []Adjustment) []Adjustment {
	for i := range a {
		a[i].Sensitive = Sensitive(a[i].Path)
	}
	return a
}

// Editable reports whether no violation was found.
func (n *Normalized) Editable() bool { return len(n.Violations) == 0 }

// Normalize turns an inspect result and its image into an EditSpec that
// holds only overrides relative to the image (spec §4), and collects every
// reason why the container is not editable (spec §5.1, §5.3). numCPU bounds
// nanoCpus during validation (0 = unchecked).
func Normalize(in *Inspect, img *ImageConfig, pol *Policy, numCPU int) *Normalized {
	if img == nil {
		img = &ImageConfig{}
	}
	if pol == nil {
		pol = &Policy{}
	}
	n := &normalizer{in: in, img: img, out: &Normalized{Spec: &EditSpec{}, NetworkIDs: map[string]string{}}}
	for _, p := range in.Unsupported {
		n.v(CodeUnsupportedField, p)
	}
	n.state()
	n.config()
	n.hostConfig()
	n.network()
	n.mounts()
	n.exposedAndVolumes()

	s := n.out.Spec
	n.out.Violations = append(n.out.Violations, Validate(s, ValidateContext{Policy: pol, OldLabels: s.Labels, NumCPU: numCPU})...)
	slices.SortStableFunc(n.out.Violations, func(a, b Violation) int {
		return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.Path, b.Path))
	})
	n.out.Violations = slices.Compact(n.out.Violations)
	n.out.Adjustments = markSensitive(n.out.Adjustments)
	return n.out
}

type normalizer struct {
	in  *Inspect
	img *ImageConfig
	out *Normalized
}

func (n *normalizer) v(code, path string) {
	n.out.Violations = append(n.out.Violations, violation(code, path))
}

func (n *normalizer) state() {
	switch st := n.in.State.Status; st {
	case "paused", "restarting", "removing", "dead":
		n.v(StateCode(st), "State.Status")
	}
}

// nilIfEmpty returns a copy of a, or nil for an empty list: for these
// fields Docker treats [] and null alike.
func nilIfEmpty(a []string) []string {
	if len(a) == 0 {
		return nil
	}
	return slices.Clone(a)
}

// orEmpty returns a non-nil copy of a so an explicit empty list survives.
func orEmpty(a []string) []string {
	if a == nil {
		return []string{}
	}
	return slices.Clone(a)
}

func (n *normalizer) config() {
	c, img, s := &n.in.Config, n.img, n.out.Spec
	s.Name = strings.TrimPrefix(n.in.Name, "/")
	s.Image = c.Image

	imgEnv := map[string]bool{}
	for _, e := range img.Env {
		imgEnv[e] = true
	}
	for _, e := range c.Env {
		if imgEnv[e] {
			continue
		}
		k, val, ok := strings.Cut(e, "=")
		if !ok {
			n.v(CodeUnsupportedField, "Config.Env")
			continue
		}
		s.Env = append(s.Env, EnvVar{Name: k, Value: val})
	}

	// Same stack rule as remove (spec container-remove §5.2, RM-18).
	if code, key, project, ok := stackLabel(c.Labels); ok {
		path := "labels." + key
		if !reLabelKey.MatchString(key) {
			// An unusable key never becomes part of a path (as in spec.go).
			path = "labels"
		}
		n.out.Violations = append(n.out.Violations, Violation{Code: code, Path: path, Project: project})
	}
	for k, val := range c.Labels {
		if k == JobLabel {
			continue
		}
		if iv, ok := img.Labels[k]; ok && iv == val {
			continue
		}
		if s.Labels == nil {
			s.Labels = map[string]string{}
		}
		s.Labels[k] = val
	}

	// Docker does not inherit the image Cmd once Entrypoint is overridden,
	// so with an own entrypoint the Cmd is kept literally.
	if !slices.Equal(c.Entrypoint, img.Entrypoint) {
		s.Entrypoint = orEmpty(c.Entrypoint)
		s.Command = orEmpty(c.Cmd)
	} else if !slices.Equal(c.Cmd, img.Cmd) {
		s.Command = orEmpty(c.Cmd)
	}
	if c.WorkingDir != img.WorkingDir {
		s.WorkingDir = new(c.WorkingDir)
	}
	if c.User != img.User {
		s.User = new(c.User)
	}
	if c.StopSignal != "" && c.StopSignal != img.StopSignal {
		s.StopSignal = new(c.StopSignal)
	}
	if c.StopTimeout != nil {
		s.StopTimeoutSeconds = new(*c.StopTimeout)
	}
	if c.Healthcheck != nil && !reflect.DeepEqual(c.Healthcheck, img.Healthcheck) {
		h := c.Healthcheck
		s.Healthcheck = &Healthcheck{
			Test: slices.Clone(h.Test), IntervalNs: h.Interval, TimeoutNs: h.Timeout,
			StartPeriodNs: h.StartPeriod, StartIntervalNs: h.StartInterval, Retries: h.Retries,
		}
	}
	s.Tty, s.OpenStdin = c.Tty, c.OpenStdin
	if len(c.Shell) > 0 && !slices.Equal(c.Shell, img.Shell) {
		n.v(CodeUnsupportedField, "Config.Shell")
	}
	// Docker sets the hostname to the short ID unless one was given.
	if c.Hostname != "" && (len(n.in.ID) < 12 || c.Hostname != n.in.ID[:12]) {
		s.Hostname = new(c.Hostname)
	}
}

func (n *normalizer) hostConfig() {
	h, s := &n.in.Host, n.out.Spec
	if h.Privileged {
		n.v(CodePrivileged, "HostConfig.Privileged")
	}
	if n.in.MaskedPathsModified {
		n.v(CodeMaskedPaths, "HostConfig.MaskedPaths")
	}
	ns := func(path, val string, allowed ...string) {
		switch {
		case val == "" || slices.Contains(allowed, val):
		case val == "host" || strings.HasPrefix(val, "container:"):
			n.v(CodeNamespace, path)
		default:
			n.v(CodeUnsupportedField, path)
		}
	}
	ns("HostConfig.PidMode", h.PidMode)
	ns("HostConfig.UTSMode", h.UTSMode)
	ns("HostConfig.UsernsMode", h.UsernsMode)
	ns("HostConfig.IpcMode", h.IpcMode, "private", "shareable")
	ns("HostConfig.CgroupnsMode", h.CgroupnsMode, "private")
	if len(h.Sysctls) > 0 {
		n.v(CodeSysctls, "HostConfig.Sysctls")
	}
	if h.Runtime != "" && h.Runtime != "runc" {
		n.v(CodeRuntime, "HostConfig.Runtime")
	}
	if h.Isolation != "" && h.Isolation != "default" {
		n.v(CodeUnsupportedField, "HostConfig.Isolation")
	}
	if len(h.DeviceRequests) > 0 {
		n.v(CodeDeviceRequests, "HostConfig.DeviceRequests")
	}
	if len(h.DeviceCgroupRules) > 0 {
		n.v(CodeDeviceRequests, "HostConfig.DeviceCgroupRules")
	}
	if h.AutoRemove {
		n.v(CodeUnsupportedField, "HostConfig.AutoRemove")
	}
	if h.OomKillDisable != nil && *h.OomKillDisable {
		n.v(CodeUnsupportedField, "HostConfig.OomKillDisable")
	}
	if h.OomScoreAdj != 0 { // not modelled; negative values are banned anyway
		n.v(CodeUnsupportedField, "HostConfig.OomScoreAdj")
	}

	s.PublishAllPorts = h.PublishAllPorts
	s.ReadOnlyRootfs = h.ReadonlyRootfs
	s.Init = h.Init != nil && *h.Init
	s.RestartPolicy = RestartPolicy{Name: cmp.Or(h.RestartPolicy.Name, "no"), MaximumRetryCount: h.RestartPolicy.MaximumRetryCount}
	for _, c := range h.CapAdd {
		s.CapAdd = append(s.CapAdd, NormalizeCap(c))
	}
	for _, c := range h.CapDrop {
		s.CapDrop = append(s.CapDrop, NormalizeCap(c))
	}
	for _, o := range h.SecurityOpt {
		if o == "no-new-privileges=true" {
			o = "no-new-privileges:true"
		}
		s.SecurityOpt = append(s.SecurityOpt, o)
	}
	s.DNS, s.DNSSearch, s.DNSOptions = nilIfEmpty(h.DNS), nilIfEmpty(h.DNSSearch), nilIfEmpty(h.DNSOptions)
	s.GroupAdd = nilIfEmpty(h.GroupAdd)
	for _, e := range h.ExtraHosts {
		host, ip, ok := strings.Cut(e, "=")
		if !ok {
			host, ip, ok = strings.Cut(e, ":")
		}
		if !ok {
			n.v(CodeUnsupportedField, "HostConfig.ExtraHosts")
			continue
		}
		s.ExtraHosts = append(s.ExtraHosts, ExtraHost{Host: host, IP: ip})
	}
	if h.ShmSize != defaultShmSize {
		s.ShmSizeBytes = h.ShmSize
	}
	s.Resources = Resources{
		MemoryBytes: h.Memory, MemoryReservationBytes: h.MemoryReservation, MemorySwapBytes: h.MemorySwap,
		NanoCPUs: h.NanoCPUs, CPUShares: h.CPUShares, CpusetCpus: h.CpusetCpus,
	}
	if h.PidsLimit != nil {
		s.Resources.PidsLimit = *h.PidsLimit
	}
	for _, u := range h.Ulimits {
		s.Ulimits = append(s.Ulimits, Ulimit{Name: u.Name, Soft: u.Soft, Hard: u.Hard})
	}
	for _, d := range h.Devices {
		if d.PathInContainer != d.PathOnHost {
			n.v(CodeUnsupportedField, "HostConfig.Devices")
			continue
		}
		// Docker stores "rwm" by default. mknod is never released (G1):
		// drop "m" and report the change instead of blocking the container.
		perms := d.CgroupPermissions
		if strings.Contains(perms, "m") {
			perms = strings.ReplaceAll(perms, "m", "")
			n.out.Adjustments = append(n.out.Adjustments, Adjustment{
				Path: "devices[" + d.PathOnHost + "].permissions", Old: d.CgroupPermissions, New: perms,
			})
		}
		s.Devices = append(s.Devices, Device{Path: d.PathOnHost, Permissions: perms})
	}
	n.logging()
	n.ports()
}

func (n *normalizer) logging() {
	lc, s := n.in.Host.LogConfig, n.out.Spec
	s.Logging.Driver = lc.Type
	for k, val := range lc.Config {
		switch k {
		case "max-size":
			s.Logging.MaxSize = val
		case "max-file":
			f, err := strconv.Atoi(val)
			if err != nil {
				n.v(CodeUnsupportedField, "HostConfig.LogConfig.Config.max-file")
				continue
			}
			s.Logging.MaxFile = f
		default:
			n.v(CodeUnsupportedField, "HostConfig.LogConfig.Config")
		}
	}
}

// parsePortKey parses "80/tcp" (no ranges).
func parsePortKey(k string) (int, string, bool) {
	num, proto, ok := strings.Cut(k, "/")
	if !ok {
		num, proto = k, "tcp"
	}
	p, err := strconv.Atoi(num)
	if err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != num || !validProto(proto) {
		return 0, "", false
	}
	return p, proto, true
}

func (n *normalizer) ports() {
	s := n.out.Spec
	for k, bindings := range n.in.Host.PortBindings {
		cp, proto, ok := parsePortKey(k)
		if !ok {
			n.v(CodeUnsupportedField, "HostConfig.PortBindings")
			continue
		}
		for _, b := range bindings {
			hp := 0
			if b.HostPort != "" {
				v, err := strconv.Atoi(b.HostPort)
				if err != nil || strconv.Itoa(v) != b.HostPort || v < 0 || v > 65535 {
					n.v(CodeUnsupportedField, "HostConfig.PortBindings") // ranges are not modelled
					continue
				}
				hp = v
			}
			s.Ports = append(s.Ports, Port{ContainerPort: cp, Protocol: proto, HostIP: b.HostIP, HostPort: hp})
		}
	}
	slices.SortFunc(s.Ports, func(a, b Port) int {
		return cmp.Or(cmp.Compare(a.ContainerPort, b.ContainerPort), cmp.Compare(a.Protocol, b.Protocol),
			cmp.Compare(a.HostIP, b.HostIP), cmp.Compare(a.HostPort, b.HostPort))
	})
}

func (n *normalizer) network() {
	mode, s := n.in.Host.NetworkMode, n.out.Spec
	nets := n.in.Networks
	others := func(allowed string) bool {
		for name := range nets {
			if name != allowed {
				return true
			}
		}
		return false
	}
	switch {
	case mode == "" || mode == "default" || mode == "bridge":
		s.Network.Mode = "bridge"
		if others("bridge") {
			n.v(CodeUnsupportedField, "NetworkSettings.Networks")
		}
	case mode == "none":
		s.Network.Mode = "none"
		if others("none") {
			n.v(CodeUnsupportedField, "NetworkSettings.Networks")
		}
	case mode == "host":
		s.Network.Mode = "host"
		s.Hostname = nil // the host's name, not a setting
		if others("host") {
			n.v(CodeUnsupportedField, "NetworkSettings.Networks")
		}
	case strings.HasPrefix(mode, "container:") || strings.HasPrefix(mode, "ns:"):
		n.v(CodeNetworkMode, "HostConfig.NetworkMode")
		s.Network.Mode = "none"
	default:
		n.customNetworks(mode)
	}
	if mac := n.in.Config.MacAddress; mac != "" {
		// Deprecated container-wide MAC (API < 1.44): accepted only as a
		// mirror of the primary endpoint's MAC.
		if s.Network.Mode != "custom" || len(s.Network.Networks) == 0 || nets[s.Network.Networks[0].Name].MacAddress != mac {
			n.v(CodeUnsupportedField, "Config.MacAddress")
		} else {
			s.Network.Networks[0].MacAddress = mac
		}
	}
}

func (n *normalizer) customNetworks(mode string) {
	s, nets := n.out.Spec, n.in.Networks
	primary := ""
	for name, ep := range nets {
		if name == mode || ep.NetworkID == mode {
			primary = name
		}
	}
	if primary == "" {
		n.v(CodeUnsupportedField, "HostConfig.NetworkMode")
	}
	names := slices.Sorted(maps.Keys(nets))
	if primary != "" {
		names = slices.DeleteFunc(names, func(x string) bool { return x == primary })
		names = append([]string{primary}, names...)
	}
	s.Network.Mode = "custom"
	shortID := ""
	if len(n.in.ID) >= 12 {
		shortID = n.in.ID[:12]
	}
	for _, name := range names {
		ep := nets[name]
		a := NetworkAttachment{Name: name, IPv4Address: ep.IPv4Address, IPv6Address: ep.IPv6Address}
		for _, al := range ep.Aliases {
			// Older daemons add the short ID; Compose may repeat an alias.
			if al != shortID && !slices.Contains(a.Aliases, al) {
				a.Aliases = append(a.Aliases, al)
			}
		}
		// The endpoint MAC is the runtime address; it is only kept when
		// configured explicitly (see network()).
		s.Network.Networks = append(s.Network.Networks, a)
		if !reHex64.MatchString(ep.NetworkID) {
			n.v(CodeUnsupportedField, "NetworkSettings.Networks."+name+".NetworkID")
		}
		n.out.NetworkIDs[name] = ep.NetworkID
	}
}

// propagationOK reports whether a bind propagation is permitted (§5.2 rule 8).
func propagationOK(p string) bool { return p == "" || p == "rprivate" }

func (n *normalizer) mounts() {
	s, h := n.out.Spec, &n.in.Host
	add := func(m Mount) { s.Mounts = append(s.Mounts, m) }

	for _, b := range h.Binds {
		parts := strings.Split(b, ":")
		if len(parts) < 2 || len(parts) > 3 {
			n.v(CodeUnsupportedField, "HostConfig.Binds")
			continue
		}
		m := Mount{Source: parts[0], Target: parts[1], Type: "volume"}
		if strings.HasPrefix(parts[0], "/") {
			m.Type = "bind"
		}
		ok := true
		if len(parts) == 3 {
			for o := range strings.SplitSeq(parts[2], ",") {
				switch o {
				case "ro":
					m.ReadOnly = true
				case "rw", "rprivate":
				case "shared", "rshared", "slave", "rslave", "private":
					n.v(CodePropagation, "HostConfig.Binds")
					ok = false
				default: // z, Z, nocopy, consistency flags: not modelled
					n.v(CodeUnsupportedField, "HostConfig.Binds")
					ok = false
				}
			}
		}
		if ok {
			add(m)
		}
	}
	for _, hm := range h.Mounts {
		m := Mount{Type: hm.Type, Source: hm.Source, Target: hm.Target, ReadOnly: hm.ReadOnly}
		if hm.Consistency != "" && hm.Consistency != "default" {
			n.v(CodeUnsupportedField, "HostConfig.Mounts.Consistency")
		}
		switch hm.Type {
		case "bind":
			if bo := hm.BindOptions; bo != nil {
				if !propagationOK(bo.Propagation) || bo.NonRecursive || bo.CreateMountpoint {
					n.v(CodePropagation, "HostConfig.Mounts.BindOptions")
				}
				if bo.ReadOnlyNonRecursive || bo.ReadOnlyForceRecursive {
					n.v(CodeUnsupportedField, "HostConfig.Mounts.BindOptions")
				}
			}
		case "volume":
			if vo := hm.VolumeOptions; vo != nil {
				if vo.NoCopy || len(vo.Labels) > 0 || !isDefaultJSON(vo.DriverConfig) && len(vo.DriverConfig) > 0 || vo.Subpath != "" {
					n.v(CodeUnsupportedField, "HostConfig.Mounts.VolumeOptions")
				}
			}
		case "tmpfs":
			if to := hm.TmpfsOptions; to != nil {
				m.TmpfsSizeBytes, m.TmpfsMode = to.SizeBytes, to.Mode
				if len(to.Options) > 0 {
					n.v(CodeUnsupportedField, "HostConfig.Mounts.TmpfsOptions")
				}
			}
		default:
			n.v(CodeMountType, "HostConfig.Mounts")
			continue
		}
		add(m)
	}
	for target, opts := range h.Tmpfs {
		m := Mount{Type: "tmpfs", Target: target}
		if !parseTmpfsOpts(opts, &m) {
			n.v(CodeUnsupportedField, "HostConfig.Tmpfs")
			continue
		}
		add(m)
	}

	have := map[string]bool{}
	for _, m := range s.Mounts {
		have[m.Target] = true
	}
	for _, mp := range n.in.Mounts {
		switch mp.Type {
		case "bind":
			if !propagationOK(mp.Propagation) {
				n.v(CodePropagation, "Mounts["+mp.Destination+"]")
			}
			if !have[mp.Destination] {
				n.v(CodeUnsupportedField, "Mounts["+mp.Destination+"]")
			}
		case "volume":
			if mp.Driver != "" && mp.Driver != "local" {
				n.v(CodeVolumeDriver, "Mounts["+mp.Destination+"]")
			}
			if have[mp.Destination] {
				continue
			}
			if !reHex64.MatchString(mp.Name) {
				n.v(CodeUnsupportedField, "Mounts["+mp.Destination+"]")
				continue
			}
			add(Mount{Type: "volume", Source: mp.Name, Target: mp.Destination, ReadOnly: !mp.RW})
			have[mp.Destination] = true
			n.out.AnonymousVolumes = append(n.out.AnonymousVolumes, AnonymousVolume{Name: mp.Name, Target: mp.Destination})
		case "tmpfs":
			if !have[mp.Destination] {
				n.v(CodeUnsupportedField, "Mounts["+mp.Destination+"]")
			}
		default:
			n.v(CodeMountType, "Mounts["+mp.Destination+"]")
		}
	}
	slices.SortFunc(s.Mounts, func(a, b Mount) int { return cmp.Compare(a.Target, b.Target) })
	slices.SortFunc(n.out.AnonymousVolumes, func(a, b AnonymousVolume) int { return cmp.Compare(a.Target, b.Target) })
}

// parseTmpfsOpts accepts only "size=<n>[kmg]" and "mode=<octal>".
func parseTmpfsOpts(opts string, m *Mount) bool {
	if opts == "" {
		return true
	}
	for o := range strings.SplitSeq(opts, ",") {
		k, val, ok := strings.Cut(o, "=")
		switch o {
		case "rw":
			if ok {
				return false
			}
			continue
		case "ro":
			if ok {
				return false
			}
			m.ReadOnly = true
			continue
		case "noexec":
			if ok {
				return false
			}
			m.TmpfsNoExec = true
			continue
		case "nosuid":
			if ok {
				return false
			}
			m.TmpfsNoSuid = true
			continue
		}
		if !ok {
			return false
		}
		switch k {
		case "size":
			mult := int64(1)
			switch {
			case strings.HasSuffix(val, "k"):
				mult, val = 1<<10, strings.TrimSuffix(val, "k")
			case strings.HasSuffix(val, "m"):
				mult, val = 1<<20, strings.TrimSuffix(val, "m")
			case strings.HasSuffix(val, "g"):
				mult, val = 1<<30, strings.TrimSuffix(val, "g")
			}
			v, err := strconv.ParseInt(val, 10, 64)
			if err != nil || v < 0 || v > maxTmpfsSize/mult {
				return false
			}
			m.TmpfsSizeBytes = v * mult
		case "mode":
			v, err := strconv.ParseUint(val, 8, 32)
			if err != nil {
				return false
			}
			m.TmpfsMode = uint32(v)
		default:
			return false
		}
	}
	return true
}

// exposedAndVolumes checks the Config keys that have no spec field: exposed
// ports must come from the image or the port bindings, volumes from the image
// or a modelled mount.
func (n *normalizer) exposedAndVolumes() {
	c, s := &n.in.Config, n.out.Spec
	bound := map[string]bool{}
	for _, p := range s.Ports {
		bound[strconv.Itoa(p.ContainerPort)+"/"+p.Protocol] = true
	}
	for k := range c.ExposedPorts {
		if _, ok := n.img.ExposedPorts[k]; !ok && !bound[k] {
			n.v(CodeUnsupportedField, "Config.ExposedPorts")
			break
		}
	}
	targets := map[string]bool{}
	for _, m := range s.Mounts {
		targets[m.Target] = true
	}
	for k := range c.Volumes {
		if _, ok := n.img.Volumes[k]; !ok && !targets[k] {
			n.v(CodeUnsupportedField, "Config.Volumes")
			break
		}
	}
}
