package dockeredit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// EditSpec is the Dockpit schema for a container configuration (spec §4). It
// holds only overrides relative to the image. A nil slice or pointer means
// "take the image value"; an empty, non-nil slice is an explicit empty value.
type EditSpec struct {
	Name               string            `json:"name"`
	Image              string            `json:"image"`
	Command            []string          `json:"command"`
	Entrypoint         []string          `json:"entrypoint"`
	WorkingDir         *string           `json:"workingDir"`
	User               *string           `json:"user"`
	Hostname           *string           `json:"hostname"`
	Env                []EnvVar          `json:"env"`
	Labels             map[string]string `json:"labels"`
	Ports              []Port            `json:"ports"`
	PublishAllPorts    bool              `json:"publishAllPorts"`
	Network            Network           `json:"network"`
	Mounts             []Mount           `json:"mounts"`
	Devices            []Device          `json:"devices"`
	RestartPolicy      RestartPolicy     `json:"restartPolicy"`
	Resources          Resources         `json:"resources"`
	Logging            Logging           `json:"logging"`
	Healthcheck        *Healthcheck      `json:"healthcheck"`
	StopSignal         *string           `json:"stopSignal"`
	StopTimeoutSeconds *int              `json:"stopTimeoutSeconds"`
	Init               bool              `json:"init"`
	ReadOnlyRootfs     bool              `json:"readOnlyRootfs"`
	Tty                bool              `json:"tty"`
	OpenStdin          bool              `json:"openStdin"`
	CapAdd             []string          `json:"capAdd"`
	CapDrop            []string          `json:"capDrop"`
	SecurityOpt        []string          `json:"securityOpt"`
	ExtraHosts         []ExtraHost       `json:"extraHosts"`
	DNS                []string          `json:"dns"`
	DNSSearch          []string          `json:"dnsSearch"`
	DNSOptions         []string          `json:"dnsOptions"`
	ShmSizeBytes       int64             `json:"shmSizeBytes"`
	Ulimits            []Ulimit          `json:"ulimits"`
	GroupAdd           []string          `json:"groupAdd"`
}

// EnvVar is one environment variable.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Port is one published port. HostPort 0 means a random host port.
type Port struct {
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol"`
	HostIP        string `json:"hostIp"`
	HostPort      int    `json:"hostPort"`
}

// Network selects the network mode and, for mode "custom", the networks.
type Network struct {
	Mode     string              `json:"mode"`
	Networks []NetworkAttachment `json:"networks"`
}

// NetworkAttachment is one user-defined network of a container.
type NetworkAttachment struct {
	Name        string   `json:"name"`
	Aliases     []string `json:"aliases"`
	IPv4Address string   `json:"ipv4Address"`
	IPv6Address string   `json:"ipv6Address"`
	MacAddress  string   `json:"macAddress"`
}

// Mount is a bind, volume or tmpfs mount.
type Mount struct {
	Type           string `json:"type"`
	Source         string `json:"source"`
	Target         string `json:"target"`
	ReadOnly       bool   `json:"readOnly"`
	TmpfsSizeBytes int64  `json:"tmpfsSizeBytes"`
	TmpfsMode      uint32 `json:"tmpfsMode"`
	TmpfsNoExec    bool   `json:"tmpfsNoExec,omitempty"`
	TmpfsNoSuid    bool   `json:"tmpfsNoSuid,omitempty"`
}

// Device is a host device passed into the container. It must be released by
// allowDevices in the host policy (spec §5.1). PathInContainer equals Path.
type Device struct {
	Path        string `json:"path"`
	Permissions string `json:"permissions"`
}

// RestartPolicy is the Docker restart policy.
type RestartPolicy struct {
	Name              string `json:"name"`
	MaximumRetryCount int    `json:"maximumRetryCount"`
}

// Resources are the modelled resource limits; zero means "no limit".
type Resources struct {
	MemoryBytes            int64  `json:"memoryBytes"`
	MemoryReservationBytes int64  `json:"memoryReservationBytes"`
	MemorySwapBytes        int64  `json:"memorySwapBytes"`
	NanoCPUs               int64  `json:"nanoCpus"`
	CPUShares              int64  `json:"cpuShares"`
	CpusetCpus             string `json:"cpusetCpus"`
	PidsLimit              int64  `json:"pidsLimit"`
}

// Logging is the log driver with its two permitted options.
type Logging struct {
	Driver  string `json:"driver"`
	MaxSize string `json:"maxSize"`
	MaxFile int    `json:"maxFile"`
}

// Healthcheck overrides the image health check.
type Healthcheck struct {
	Test            []string `json:"test"`
	IntervalNs      int64    `json:"intervalNs"`
	TimeoutNs       int64    `json:"timeoutNs"`
	StartPeriodNs   int64    `json:"startPeriodNs"`
	StartIntervalNs int64    `json:"startIntervalNs"`
	Retries         int      `json:"retries"`
}

// ExtraHost is one /etc/hosts entry.
type ExtraHost struct {
	Host string `json:"host"`
	IP   string `json:"ip"`
}

// Ulimit is one resource limit.
type Ulimit struct {
	Name string `json:"name"`
	Soft int64  `json:"soft"`
	Hard int64  `json:"hard"`
}

// Size limits from spec §3/§4.
const (
	MaxPreviewBody = 256 << 10 // preview request body

	maxNameList    = 256
	maxArgLen      = 4 << 10
	maxArgsTotal   = 64 << 10
	maxPathLen     = 1024
	maxEnv         = 256
	maxEnvValue    = 32 << 10
	maxEnvTotal    = 128 << 10
	maxLabels      = 256
	maxLabelValue  = 4 << 10
	maxPorts       = 128
	maxNetworks    = 8
	maxAliases     = 16
	maxMounts      = 64
	maxDevices     = 16
	maxHealthArgs  = 64
	maxHealthTotal = 8 << 10
	maxCapDrop     = 41
	maxCapAdd      = 41
	maxExtraHosts  = 64
	maxDNS         = 8
	maxGroupAdd    = 16
	maxUlimits     = 2
	maxImageRef    = 255
	maxTmpfsSize   = 16 << 30
	minMemory      = 6 << 20
	maxMemory      = 1 << 40
	maxShm         = 16 << 30
	minShm         = 1 << 20
	maxPids        = 4194304
	second         = int64(1e9)
	hour           = 3600 * second
)

var (
	reName        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}$`)
	reBackupName  = regexp.MustCompile(`-dockpit-bak-[0-9a-f]{8}$`)
	reUser        = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31}(:[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31})?$`)
	reHostLabel   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	reEnvName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,254}$`)
	reLabelKey    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,254}$`)
	reNetworkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	reMAC         = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
	reCpuset      = regexp.MustCompile(`^[0-9]{1,4}(-[0-9]{1,4})?(,[0-9]{1,4}(-[0-9]{1,4})?){0,63}$`)
	reMaxSize     = regexp.MustCompile(`^[1-9][0-9]{0,4}[kmg]$`)
	reStopSignal  = regexp.MustCompile(`^SIG[A-Z0-9+-]{2,10}$`)
	reCapDrop     = regexp.MustCompile(`^(ALL|[A-Z_]{2,32})$`)
	reDNSOption   = regexp.MustCompile(`^(ndots:[0-9]{1,2}|timeout:[0-9]{1,2}|attempts:[0-9]|rotate|edns0|use-vc)$`)
	reVolumeName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
	reGroupName   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	reNumeric     = regexp.MustCompile(`^[0-9]{1,10}$`)
	reJobID       = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
)

// ErrSpec reports a request body that is not exactly one well-formed EditSpec.
var ErrSpec = errors.New("invalid edit spec body")

// DecodeSpec reads exactly one JSON EditSpec of at most limit bytes. It
// rejects unknown fields, duplicate object keys, invalid UTF-8 and trailing
// data. Field values are not validated; call [Validate].
func DecodeSpec(r io.Reader, limit int64) (*EditSpec, error) {
	var s EditSpec
	if err := decodeStrict(r, limit, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// decodeStrict decodes exactly one JSON value into v. encoding/json (v1,
// as selected by this module's go directive) accepts duplicate keys and
// invalid UTF-8; both are rejected here explicitly.
func decodeStrict(r io.Reader, limit int64, v any) error {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return fmt.Errorf("%w: read: %w", ErrSpec, err)
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("%w: body exceeds %d bytes", ErrSpec, limit)
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("%w: invalid utf-8", ErrSpec)
	}
	if err := checkDuplicateKeys(data); err != nil {
		return fmt.Errorf("%w: %w", ErrSpec, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %w", ErrSpec, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing data", ErrSpec)
	}
	return nil
}

// maxJSONDepth bounds nesting during the duplicate-key scan.
const maxJSONDepth = 64

// checkDuplicateKeys walks the token stream and fails on an object that
// contains the same key twice (byte-exact comparison).
func checkDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	type frame struct {
		obj    bool
		keys   map[string]struct{}
		expKey bool
	}
	var stack []*frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if top != nil && top.obj && top.expKey {
			if d, ok := tok.(json.Delim); ok && d == '}' {
				stack = stack[:len(stack)-1]
				continue
			}
			key, _ := tok.(string)
			// encoding/json matches field names case-insensitively, so
			// "Image" and "image" would silently overwrite each other.
			folded := foldKey(key)
			if _, dup := top.keys[folded]; dup {
				return fmt.Errorf("duplicate key %q", key)
			}
			top.keys[folded] = struct{}{}
			top.expKey = false
			continue
		}
		if top != nil && top.obj {
			top.expKey = true // this token is a value
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				if len(stack) >= maxJSONDepth {
					return errors.New("json nested too deeply")
				}
				stack = append(stack, &frame{obj: true, keys: map[string]struct{}{}, expKey: true})
			case '[':
				if len(stack) >= maxJSONDepth {
					return errors.New("json nested too deeply")
				}
				stack = append(stack, &frame{})
			case ']':
				stack = stack[:len(stack)-1]
				if len(stack) > 0 && stack[len(stack)-1].obj {
					stack[len(stack)-1].expKey = true
				}
			}
			// '}' of an object is handled above.
		}
	}
}

// foldKey maps s to a canonical case-folded form: every rune becomes the
// smallest rune of its unicode.SimpleFold orbit, which is the equivalence
// strings.EqualFold (and encoding/json's field matching) uses.
func foldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		lo := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < lo {
				lo = f
			}
		}
		b.WriteRune(lo)
	}
	return b.String()
}

// ValidateContext carries what field validation needs beyond the spec.
type ValidateContext struct {
	// Policy is the loaded host policy. Nil means the shipped defaults
	// without any release (no host network, caps, devices or label prefixes).
	Policy *Policy
	// OldLabels are the labels of the normalised existing container. Keys
	// with reserved or privileged prefixes may stay if unchanged; adding,
	// changing or removing them is a violation (M1). It only feeds the
	// baseline filter [exempt] and the removal check, never the field rules.
	OldLabels map[string]string
	// NumCPU bounds nanoCpus; 0 disables the upper bound check.
	NumCPU int
}

// Validate checks every field of s against spec §4 and the field rules of
// §5.1. It is pure: bind sources, devices and ports are checked against the
// host separately ([CheckBind], [CheckDevices], [CheckPorts]).
//
// It is the composition of the baseline-free field checks ([checkFields]),
// the removal check for protected labels and the subtractive baseline filter
// [exempt] with a baseline that only carries OldLabels (container-create
// spec §4.2, M-3).
func Validate(s *EditSpec, vc ValidateContext) []Violation {
	pol := policyOrNone(vc.Policy)
	fs := checkFields(s, pol, hostState{NumCPU: vc.NumCPU})
	fs = append(fs, removedLabels(vc.OldLabels, s.Labels, pol)...)
	return exempt(&baseline{OldLabels: vc.OldLabels}, fs)
}

// policyOrNone returns pol or, for nil, a policy without any release.
func policyOrNone(pol *Policy) *Policy {
	if pol == nil {
		return &Policy{}
	}
	return pol
}

// checkFields runs every field rule of spec §4 and §5.1 on s: name form,
// image grammar, size limits, labels (in full, as if no container existed),
// caps, securityOpt, devices, network mode and mounts. It is a forbidden
// check in the sense of container-create spec §4.2: its only inputs are the
// spec, the policy and the host state; no baseline, container ID or old
// labels reach it.
func checkFields(s *EditSpec, pol *Policy, h hostState) []finding {
	v := &validator{}

	v.name(s.Name)
	v.imageRef("image", s.Image)
	v.args("command", s.Command, maxNameList)
	v.args("entrypoint", s.Entrypoint, maxNameList)
	if s.WorkingDir != nil {
		v.absPath("workingDir", *s.WorkingDir)
	}
	if s.User != nil && !reUser.MatchString(*s.User) {
		v.add(CodeInvalidValue, "user")
	}
	if s.Hostname != nil {
		if !reHostLabel.MatchString(*s.Hostname) {
			v.add(CodeInvalidValue, "hostname")
		} else if s.Network.Mode == "host" {
			v.add(CodeInvalidValue, "hostname") // Docker rejects hostname with host networking
		}
	}
	v.env(s.Env)
	v.labels(s.Labels, pol)
	v.ports(s.Ports)
	v.network(s.Network, pol)
	v.mounts(s.Mounts)
	v.devices(s.Devices, pol)
	v.restart(s.RestartPolicy)
	v.resources(s.Resources, h.NumCPU)
	v.logging(s.Logging)
	v.healthcheck(s.Healthcheck)
	if s.StopSignal != nil && !reStopSignal.MatchString(*s.StopSignal) {
		v.add(CodeInvalidValue, "stopSignal")
	}
	if s.StopTimeoutSeconds != nil && (*s.StopTimeoutSeconds < 0 || *s.StopTimeoutSeconds > 300) {
		v.add(CodeInvalidValue, "stopTimeoutSeconds")
	}
	v.capAdd(s.CapAdd, pol)
	v.capDrop(s.CapDrop)
	v.securityOpt(s.SecurityOpt)
	v.extraHosts(s.ExtraHosts)
	v.dns(s.DNS, s.DNSSearch, s.DNSOptions)
	if s.ShmSizeBytes != 0 && (s.ShmSizeBytes < minShm || s.ShmSizeBytes > maxShm) {
		v.add(CodeInvalidValue, "shmSizeBytes")
	}
	v.ulimits(s.Ulimits)
	v.groupAdd(s.GroupAdd)
	return v.out
}

type validator struct{ out []finding }

func (v *validator) add(code, p string) {
	v.out = append(v.out, finding{Violation: violation(code, p)})
}

// text reports whether s is acceptable free text: valid UTF-8 without NUL or
// control characters except tab (and newline when allowNL).
func text(s string, allowNL bool) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '\t' || (allowNL && r == '\n') {
			continue
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}

func (v *validator) name(n string) {
	switch {
	case ReservedName(n):
		v.add(CodeNameReserved, "name")
	case !reName.MatchString(n):
		v.add(CodeInvalidValue, "name")
	}
}

// backupMarker is the part of a name reserved for edit backups.
const backupMarker = "-dockpit-bak-"

// ReservedName reports whether name contains "-dockpit-bak-" anywhere,
// ignoring case. Such names are refused for new and renamed containers so
// nobody can occupy the name of a backup and disturb a rollback (S-2, K-1).
func ReservedName(name string) bool {
	return strings.Contains(strings.ToLower(name), backupMarker)
}

func (v *validator) imageRef(p, ref string) {
	if !ValidImageRef(ref) {
		v.add(CodeInvalidValue, p)
	}
}

func (v *validator) args(p string, a []string, maxN int) {
	if len(a) > maxN {
		v.add(CodeTooMany, p)
		return
	}
	total := 0
	for i, s := range a {
		total += len(s)
		if len(s) > maxArgLen {
			v.add(CodeTooLong, fmt.Sprintf("%s[%d]", p, i))
		} else if !text(s, false) {
			v.add(CodeInvalidValue, fmt.Sprintf("%s[%d]", p, i))
		}
	}
	if total > maxArgsTotal {
		v.add(CodeTooLong, p)
	}
}

// cleanAbs reports whether p is an absolute, clean, bounded path without
// control characters.
func cleanAbs(p string) bool {
	return len(p) > 0 && len(p) <= maxPathLen && path.IsAbs(p) && path.Clean(p) == p && text(p, false) && !strings.ContainsRune(p, '\t')
}

func (v *validator) absPath(p, val string) {
	if !cleanAbs(val) {
		v.add(CodeInvalidValue, p)
	}
}

func (v *validator) env(env []EnvVar) {
	if len(env) > maxEnv {
		v.add(CodeTooMany, "env")
		return
	}
	seen := map[string]struct{}{}
	total := 0
	for _, e := range env {
		p := "env." + e.Name
		if !reEnvName.MatchString(e.Name) {
			v.add(CodeInvalidValue, "env")
			continue
		}
		if _, dup := seen[e.Name]; dup {
			v.add(CodeDuplicate, p)
		}
		seen[e.Name] = struct{}{}
		total += len(e.Name) + 1 + len(e.Value)
		if len(e.Value) > maxEnvValue {
			v.add(CodeTooLong, p)
		} else if !text(e.Value, true) {
			v.add(CodeInvalidValue, p)
		}
	}
	if total > maxEnvTotal {
		v.add(CodeTooLong, "env")
	}
}

// reservedLabelPrefixes may never be added, changed or removed through
// Dockpit (M1). The comparison is case-insensitive, see [reservedLabelKey].
var reservedLabelPrefixes = []string{"com.docker.", "io.dockpit."}

// reservedLabelKey reports whether key starts with a reserved prefix,
// ignoring case.
func reservedLabelKey(key string) bool {
	lk := strings.ToLower(key)
	return slices.ContainsFunc(reservedLabelPrefixes, func(rp string) bool { return strings.HasPrefix(lk, rp) })
}

// PrivilegedLabelPrefixes steer other, often privileged containers (M1). An
// added, changed or removed key needs the prefix in allowLabelPrefixes.
var PrivilegedLabelPrefixes = []string{
	"traefik.", "caddy", "ofelia.", "com.centurylinklabs.watchtower.", "diun.", "docker-volume-backup.",
}

// PrivilegedLabelKey reports whether key has a privileged-acting prefix and
// returns that prefix. Such keys are audited by name (M3).
// The comparison is case-insensitive: consumers such as Traefik match label
// keys case-insensitively.
func PrivilegedLabelKey(key string) (string, bool) {
	lk := strings.ToLower(key)
	for _, p := range PrivilegedLabelPrefixes {
		if strings.HasPrefix(lk, p) {
			return p, true
		}
	}
	return "", false
}

// labels checks every label in full: each key with a reserved or
// privileged prefix is a finding carrying its value, so the baseline filter
// can drop it when the existing container has the same key and value.
func (v *validator) labels(labels map[string]string, pol *Policy) {
	if len(labels) > maxLabels {
		v.add(CodeTooMany, "labels")
		return
	}
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		val := labels[k]
		p := "labels." + k
		if !reLabelKey.MatchString(k) {
			v.add(CodeInvalidValue, "labels")
			continue
		}
		if len(val) > maxLabelValue {
			v.add(CodeTooLong, p)
		} else if !text(val, true) {
			v.add(CodeInvalidValue, p)
		}
		v.out = append(v.out, protectedLabel(k, val, false, pol)...)
	}
}

// protectedLabel returns the findings for the label key k with value val if
// k has a reserved prefix or a privileged prefix pol does not release.
// removed marks a label of the existing container the new spec drops.
func protectedLabel(k, val string, removed bool, pol *Policy) []finding {
	var out []finding
	p := "labels." + k
	if reservedLabelKey(k) {
		out = append(out, finding{Violation: violation(CodeLabelReserved, p), value: val, removed: removed})
	}
	if prefix, ok := PrivilegedLabelKey(k); ok && !pol.allowsLabelPrefix(prefix) {
		out = append(out, finding{Violation: violation(CodeLabelPrivileged, p), value: val, removed: removed})
	}
	return out
}

// PortKey identifies a host port by number and protocol.
type PortKey struct {
	Port  uint16
	Proto string
}

func (k PortKey) String() string { return strconv.Itoa(int(k.Port)) + "/" + k.Proto }

func validProto(p string) bool { return p == "tcp" || p == "udp" || p == "sctp" }

func (v *validator) ports(ports []Port) {
	if len(ports) > maxPorts {
		v.add(CodeTooMany, "ports")
		return
	}
	seen := map[Port]struct{}{}
	hostSeen := map[PortKey]struct{}{}
	for _, pt := range ports {
		p := fmt.Sprintf("ports[%d/%s]", pt.ContainerPort, pt.Protocol)
		if pt.ContainerPort < 1 || pt.ContainerPort > 65535 || !validProto(pt.Protocol) {
			v.add(CodeInvalidValue, "ports")
			continue
		}
		if pt.HostPort < 0 || pt.HostPort > 65535 {
			v.add(CodeInvalidValue, p)
		}
		if pt.HostIP != "" {
			a, err := netip.ParseAddr(pt.HostIP)
			if err != nil || a.Zone() != "" || a.String() != pt.HostIP {
				v.add(CodeInvalidValue, p)
			}
		}
		if _, dup := seen[pt]; dup {
			v.add(CodeDuplicate, p)
		}
		seen[pt] = struct{}{}
		if pt.HostPort > 0 && pt.HostPort <= 65535 {
			k := PortKey{uint16(pt.HostPort), pt.Protocol}
			if _, dup := hostSeen[k]; dup {
				v.add(CodeDuplicate, p)
			}
			hostSeen[k] = struct{}{}
		}
	}
}

func (v *validator) network(n Network, pol *Policy) {
	switch n.Mode {
	case "bridge", "none":
		if len(n.Networks) != 0 {
			v.add(CodeInvalidValue, "network.networks")
		}
	case "host":
		if !pol.AllowHostNetwork {
			v.add(CodeHostNetwork, "network.mode")
		}
		if len(n.Networks) != 0 {
			v.add(CodeInvalidValue, "network.networks")
		}
	case "custom":
		if len(n.Networks) < 1 || len(n.Networks) > maxNetworks {
			v.add(CodeTooMany, "network.networks")
			return
		}
		seen := map[string]struct{}{}
		for _, a := range n.Networks {
			p := "network.networks[" + a.Name + "]"
			if !reNetworkName.MatchString(a.Name) || a.Name == "host" || a.Name == "none" || a.Name == "bridge" || a.Name == "default" {
				v.add(CodeInvalidValue, "network.networks")
				continue
			}
			if _, dup := seen[a.Name]; dup {
				v.add(CodeDuplicate, p)
			}
			seen[a.Name] = struct{}{}
			if len(a.Aliases) > maxAliases {
				v.add(CodeTooMany, p+".aliases")
			}
			for _, al := range a.Aliases {
				if !reHostLabel.MatchString(al) {
					v.add(CodeInvalidValue, p+".aliases")
				}
			}
			if a.IPv4Address != "" {
				ip, err := netip.ParseAddr(a.IPv4Address)
				if err != nil || !ip.Is4() || ip.String() != a.IPv4Address {
					v.add(CodeInvalidValue, p+".ipv4Address")
				}
			}
			if a.IPv6Address != "" {
				ip, err := netip.ParseAddr(a.IPv6Address)
				if err != nil || !ip.Is6() || ip.Is4In6() || ip.Zone() != "" {
					v.add(CodeInvalidValue, p+".ipv6Address")
				}
			}
			if a.MacAddress != "" && !validUnicastMAC(a.MacAddress) {
				v.add(CodeInvalidValue, p+".macAddress")
			}
		}
	default:
		v.add(CodeInvalidValue, "network.mode")
	}
}

func validUnicastMAC(m string) bool {
	if !reMAC.MatchString(m) {
		return false
	}
	b, err := strconv.ParseUint(m[:2], 16, 8)
	return err == nil && b&1 == 0
}

// bindSourceForm checks rule 1 of spec §5.2 (form of a bind source).
func bindSourceForm(src string) bool {
	return cleanAbs(src) && !strings.Contains(src, "..") && !strings.ContainsAny(src, ":,")
}

func (v *validator) mounts(ms []Mount) {
	if len(ms) > maxMounts {
		v.add(CodeTooMany, "mounts")
		return
	}
	targets := map[string]struct{}{}
	for _, m := range ms {
		p := "mounts[" + m.Target + "]"
		if !cleanAbs(m.Target) || m.Target == "/" || strings.ContainsAny(m.Target, ":,") {
			v.add(CodeInvalidValue, "mounts")
			continue
		}
		if _, dup := targets[m.Target]; dup {
			v.add(CodeDuplicate, p)
		}
		targets[m.Target] = struct{}{}
		switch m.Type {
		case "bind":
			if !bindSourceForm(m.Source) {
				v.add(CodeInvalidValue, p+".source")
			}
		case "volume":
			if !reVolumeName.MatchString(m.Source) {
				v.add(CodeInvalidValue, p+".source")
			}
		case "tmpfs":
			if m.Source != "" || m.TmpfsSizeBytes < 0 || m.TmpfsSizeBytes > maxTmpfsSize || m.TmpfsMode > 0o1777 {
				v.add(CodeInvalidValue, p)
			}
			continue
		case "npipe", "cluster", "image":
			v.add(CodeMountType, p)
			continue
		default:
			v.add(CodeInvalidValue, p+".type")
			continue
		}
		if m.TmpfsSizeBytes != 0 || m.TmpfsMode != 0 || m.TmpfsNoExec || m.TmpfsNoSuid {
			v.add(CodeInvalidValue, p)
		}
	}
}

func (v *validator) devices(ds []Device, pol *Policy) {
	if len(ds) > maxDevices {
		v.add(CodeTooMany, "devices")
		return
	}
	seen := map[string]struct{}{}
	for _, d := range ds {
		p := "devices[" + d.Path + "]"
		if !deviceShape(d.Path) {
			v.add(CodeDeviceNotAllowed, "devices")
			continue
		}
		if _, dup := seen[d.Path]; dup {
			v.add(CodeDuplicate, p)
		}
		seen[d.Path] = struct{}{}
		if d.Permissions != "r" && d.Permissions != "w" && d.Permissions != "rw" {
			v.add(CodeDeviceNotAllowed, p+".permissions")
		}
		if !pol.allowsDevice(d.Path) {
			v.add(CodeDeviceNotAllowed, p)
		}
	}
}

func (v *validator) restart(r RestartPolicy) {
	switch r.Name {
	case "no", "always", "unless-stopped":
		if r.MaximumRetryCount != 0 {
			v.add(CodeInvalidValue, "restartPolicy.maximumRetryCount")
		}
	case "on-failure":
		if r.MaximumRetryCount < 0 || r.MaximumRetryCount > 100 {
			v.add(CodeInvalidValue, "restartPolicy.maximumRetryCount")
		}
	default:
		v.add(CodeInvalidValue, "restartPolicy.name")
	}
}

func (v *validator) resources(r Resources, numCPU int) {
	if r.MemoryBytes != 0 && (r.MemoryBytes < minMemory || r.MemoryBytes > maxMemory) {
		v.add(CodeInvalidValue, "resources.memoryBytes")
	}
	// The reservation is bounded by the limit only when a limit is set.
	if r.MemoryReservationBytes < 0 || r.MemoryReservationBytes > maxMemory ||
		(r.MemoryBytes > 0 && r.MemoryReservationBytes > r.MemoryBytes) {
		v.add(CodeInvalidValue, "resources.memoryReservationBytes")
	}
	switch {
	case r.MemorySwapBytes == -1 || r.MemorySwapBytes == 0:
	case r.MemoryBytes > 0 && r.MemorySwapBytes >= r.MemoryBytes && r.MemorySwapBytes <= 2*maxMemory:
	default:
		v.add(CodeInvalidValue, "resources.memorySwapBytes")
	}
	if r.NanoCPUs < 0 || (numCPU > 0 && r.NanoCPUs > int64(numCPU)*second) {
		v.add(CodeInvalidValue, "resources.nanoCpus")
	}
	if r.CPUShares != 0 && (r.CPUShares < 2 || r.CPUShares > 262144) {
		v.add(CodeInvalidValue, "resources.cpuShares")
	}
	if r.CpusetCpus != "" && !reCpuset.MatchString(r.CpusetCpus) {
		v.add(CodeInvalidValue, "resources.cpusetCpus")
	}
	if r.PidsLimit < -1 || r.PidsLimit > maxPids {
		v.add(CodeInvalidValue, "resources.pidsLimit")
	}
}

func (v *validator) logging(l Logging) {
	switch l.Driver {
	case "json-file", "local":
		if l.MaxSize != "" && !reMaxSize.MatchString(l.MaxSize) {
			v.add(CodeInvalidValue, "logging.maxSize")
		}
		if l.MaxFile != 0 && (l.MaxFile < 1 || l.MaxFile > 100) {
			v.add(CodeInvalidValue, "logging.maxFile")
		}
	case "none":
		if l.MaxSize != "" || l.MaxFile != 0 {
			v.add(CodeInvalidValue, "logging")
		}
	default:
		v.add(CodeInvalidValue, "logging.driver")
	}
}

func durationOK(ns int64) bool { return ns == 0 || (ns >= second && ns <= hour) }

func (v *validator) healthcheck(h *Healthcheck) {
	if h == nil {
		return
	}
	t := h.Test
	switch {
	case len(t) == 1 && t[0] == "NONE":
	case len(t) >= 2 && t[0] == "CMD":
	case len(t) == 2 && t[0] == "CMD-SHELL":
	default:
		v.add(CodeInvalidValue, "healthcheck.test")
	}
	total := 0
	for _, a := range t {
		total += len(a)
		if !text(a, false) {
			v.add(CodeInvalidValue, "healthcheck.test")
			break
		}
	}
	if len(t) > maxHealthArgs || total > maxHealthTotal {
		v.add(CodeTooLong, "healthcheck.test")
	}
	if !durationOK(h.IntervalNs) {
		v.add(CodeInvalidValue, "healthcheck.intervalNs")
	}
	if !durationOK(h.TimeoutNs) {
		v.add(CodeInvalidValue, "healthcheck.timeoutNs")
	}
	if !durationOK(h.StartPeriodNs) {
		v.add(CodeInvalidValue, "healthcheck.startPeriodNs")
	}
	if h.StartIntervalNs != 0 && h.StartIntervalNs < second {
		v.add(CodeInvalidValue, "healthcheck.startIntervalNs")
	}
	if h.Retries < 0 || h.Retries > 100 {
		v.add(CodeInvalidValue, "healthcheck.retries")
	}
}

// NormalizeCap strips the optional "CAP_" prefix of a capability name.
func NormalizeCap(c string) string { return strings.TrimPrefix(c, "CAP_") }

func (v *validator) capAdd(caps []string, pol *Policy) {
	if len(caps) > maxCapAdd {
		v.add(CodeTooMany, "capAdd")
		return
	}
	seen := map[string]struct{}{}
	for _, c := range caps {
		n := NormalizeCap(c)
		p := "capAdd[" + n + "]"
		if !reCapDrop.MatchString(n) {
			v.add(CodeInvalidValue, "capAdd")
			continue
		}
		if _, dup := seen[n]; dup {
			v.add(CodeDuplicate, p)
		}
		seen[n] = struct{}{}
		switch {
		case !AllowableCaps[n]:
			v.add(CodeCapForbidden, p) // hard ban: ALL, SYS_ADMIN, ... and everything unlisted
		case !pol.allowsCap(n):
			v.add(CodeCapNotAllowed, p)
		}
	}
}

func (v *validator) capDrop(caps []string) {
	if len(caps) > maxCapDrop {
		v.add(CodeTooMany, "capDrop")
		return
	}
	seen := map[string]struct{}{}
	for _, c := range caps {
		n := NormalizeCap(c)
		if !reCapDrop.MatchString(n) {
			v.add(CodeInvalidValue, "capDrop")
			continue
		}
		if _, dup := seen[n]; dup {
			v.add(CodeDuplicate, "capDrop["+n+"]")
		}
		seen[n] = struct{}{}
	}
}

func (v *validator) securityOpt(opts []string) {
	if len(opts) > 1 {
		v.add(CodeSecurityOpt, "securityOpt")
		return
	}
	for _, o := range opts {
		if o != "no-new-privileges" && o != "no-new-privileges:true" {
			v.add(CodeSecurityOpt, "securityOpt")
		}
	}
}

// validDomain reports whether s is a dotted RFC 1123 host name (≤ 253).
func validDomain(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for l := range strings.SplitSeq(s, ".") {
		if !reHostLabel.MatchString(l) {
			return false
		}
	}
	return true
}

func (v *validator) extraHosts(hs []ExtraHost) {
	if len(hs) > maxExtraHosts {
		v.add(CodeTooMany, "extraHosts")
		return
	}
	for _, h := range hs {
		p := "extraHosts[" + h.Host + "]"
		if !validDomain(h.Host) {
			v.add(CodeInvalidValue, "extraHosts")
			continue
		}
		if h.IP == "host-gateway" {
			continue
		}
		if a, err := netip.ParseAddr(h.IP); err != nil || a.Zone() != "" {
			v.add(CodeInvalidValue, p)
		}
	}
}

func (v *validator) dns(servers, search, opts []string) {
	if len(servers) > maxDNS {
		v.add(CodeTooMany, "dns")
	} else {
		for _, s := range servers {
			if a, err := netip.ParseAddr(s); err != nil || a.Zone() != "" {
				v.add(CodeInvalidValue, "dns")
			}
		}
	}
	if len(search) > maxDNS {
		v.add(CodeTooMany, "dnsSearch")
	} else {
		for _, s := range search {
			if !validDomain(s) {
				v.add(CodeInvalidValue, "dnsSearch")
			}
		}
	}
	if len(opts) > maxDNS {
		v.add(CodeTooMany, "dnsOptions")
	} else {
		for _, s := range opts {
			if !reDNSOption.MatchString(s) {
				v.add(CodeInvalidValue, "dnsOptions")
			}
		}
	}
}

func (v *validator) ulimits(us []Ulimit) {
	if len(us) > maxUlimits {
		v.add(CodeTooMany, "ulimits")
		return
	}
	seen := map[string]struct{}{}
	for _, u := range us {
		p := "ulimits[" + u.Name + "]"
		var limit int64
		switch u.Name {
		case "nofile":
			limit = 1048576
		case "nproc":
			limit = 65535
		default:
			v.add(CodeInvalidValue, "ulimits")
			continue
		}
		if _, dup := seen[u.Name]; dup {
			v.add(CodeDuplicate, p)
		}
		seen[u.Name] = struct{}{}
		if u.Soft < 0 || u.Hard < 0 || u.Soft > u.Hard || u.Hard > limit {
			v.add(CodeInvalidValue, p)
		}
	}
}

func (v *validator) groupAdd(gs []string) {
	if len(gs) > maxGroupAdd {
		v.add(CodeTooMany, "groupAdd")
		return
	}
	seen := map[string]struct{}{}
	for _, g := range gs {
		if !reGroupName.MatchString(g) && !reNumeric.MatchString(g) {
			v.add(CodeInvalidValue, "groupAdd")
			continue
		}
		if _, dup := seen[g]; dup {
			v.add(CodeDuplicate, "groupAdd")
		}
		seen[g] = struct{}{}
	}
}

// Sensitive reports whether a change path carries a value that is classified
// as confidential (M3): env.*, labels.*, command, entrypoint and
// healthcheck.test. Such values are masked in previews and never audited.
func Sensitive(p string) bool {
	for _, root := range []string{"env", "labels", "command", "entrypoint", "healthcheck.test"} {
		if p == root || strings.HasPrefix(p, root+".") || strings.HasPrefix(p, root+"[") {
			return true
		}
	}
	return p == "healthcheck" // a whole-healthcheck change includes test
}
