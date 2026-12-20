package dockeredit

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Change is one field difference between the existing and the new spec
// (spec §3.2). Values of Sensitive paths are shown masked in the UI and
// never written to the audit log (M3).
type Change struct {
	Path      string `json:"path"`
	Old       string `json:"old"`
	New       string `json:"new"`
	Sensitive bool   `json:"sensitive"`
	// Kind is "added", "changed" or "removed". It is only sent for a change
	// whose values were withheld (EF-6a), because two empty values no longer
	// show it.
	Kind string `json:"kind,omitempty"`

	// kind is always known to [Diff].
	kind string
}

// Kinds of a [Change] without values.
const (
	ChangeAdded   = "added"
	ChangeChanged = "changed"
	ChangeRemoved = "removed"
)

// Diff compares two specs field by field. The result is sorted by path.
func Diff(oldSpec, newSpec *EditSpec) []Change {
	a, b := flatten(oldSpec), flatten(newSpec)
	keys := slices.Sorted(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []Change
	for _, k := range keys {
		if a[k] != b[k] {
			kind := ChangeChanged
			if _, ok := a[k]; !ok {
				kind = ChangeAdded
			} else if _, ok := b[k]; !ok {
				kind = ChangeRemoved
			}
			out = append(out, Change{Path: k, Old: a[k], New: b[k], Sensitive: Sensitive(k), kind: kind})
		}
	}
	return out
}

func jsonString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v) // unreachable for these plain types
	}
	return string(b)
}

func optString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// flatten maps a spec onto change paths. Lists keyed by a natural key
// (env, labels, ports, networks, mounts, devices) become one path per key.
func flatten(s *EditSpec) map[string]string {
	m := map[string]string{
		"name": s.Name, "image": s.Image,
		"workingDir": optString(s.WorkingDir), "user": optString(s.User), "hostname": optString(s.Hostname),
		"stopSignal": optString(s.StopSignal), "publishAllPorts": strconv.FormatBool(s.PublishAllPorts),
		"init": strconv.FormatBool(s.Init), "readOnlyRootfs": strconv.FormatBool(s.ReadOnlyRootfs),
		"tty": strconv.FormatBool(s.Tty), "openStdin": strconv.FormatBool(s.OpenStdin),
		"shmSizeBytes": strconv.FormatInt(s.ShmSizeBytes, 10), "network.mode": s.Network.Mode,
		"restartPolicy": s.RestartPolicy.Name + ":" + strconv.Itoa(s.RestartPolicy.MaximumRetryCount),
		"resources":     jsonString(s.Resources), "logging": jsonString(s.Logging),
	}
	if s.StopTimeoutSeconds != nil {
		m["stopTimeoutSeconds"] = strconv.Itoa(*s.StopTimeoutSeconds)
	}
	if s.Command != nil {
		m["command"] = jsonString(s.Command)
	}
	if s.Entrypoint != nil {
		m["entrypoint"] = jsonString(s.Entrypoint)
	}
	if s.Healthcheck != nil {
		m["healthcheck"] = jsonString(s.Healthcheck)
	}
	for name, list := range map[string][]string{
		"capAdd": s.CapAdd, "capDrop": s.CapDrop, "securityOpt": s.SecurityOpt, "dns": s.DNS,
		"dnsSearch": s.DNSSearch, "dnsOptions": s.DNSOptions, "groupAdd": s.GroupAdd,
	} {
		if len(list) > 0 {
			m[name] = jsonString(list)
		}
	}
	if len(s.ExtraHosts) > 0 {
		m["extraHosts"] = jsonString(s.ExtraHosts)
	}
	if len(s.Ulimits) > 0 {
		m["ulimits"] = jsonString(s.Ulimits)
	}
	for _, e := range s.Env {
		m["env."+e.Name] = e.Value
	}
	for k, v := range s.Labels {
		m["labels."+k] = v
	}
	ports := map[string][]string{}
	for _, p := range s.Ports {
		k := fmt.Sprintf("ports[%d/%s]", p.ContainerPort, p.Protocol)
		hp := ""
		if p.HostPort > 0 {
			hp = strconv.Itoa(p.HostPort)
		}
		ports[k] = append(ports[k], p.HostIP+":"+hp)
	}
	for k, v := range ports {
		slices.Sort(v)
		m[k] = strings.Join(v, ",")
	}
	for _, n := range s.Network.Networks {
		m["network.networks["+n.Name+"]"] = jsonString(n)
	}
	for _, mt := range s.Mounts {
		m["mounts["+mt.Target+"]"] = jsonString(mt)
	}
	for _, d := range s.Devices {
		m["devices["+d.Path+"]"] = d.Permissions
	}
	return m
}

// auditValuePrefixes are privilege-relevant, non-confidential paths whose
// values are audited old -> new (M3).
var auditValuePrefixes = []string{
	"mounts[", "capAdd", "capDrop", "devices[", "network.", "ports[", "user", "securityOpt", "restartPolicy", "image",
}

// AuditValue reports whether the values of a change may and should be
// written to the audit log. Sensitive paths never are.
func AuditValue(c Change) bool {
	if c.Sensitive {
		return false
	}
	// Stack audit paths (stack spec §16): services.<service>.<edit path>,
	// the container and image per service, created networks with their
	// subnets and the apply_start summary values.
	if rest, ok := strings.CutPrefix(c.Path, "services."); ok {
		service, sub, ok := strings.Cut(rest, ".")
		if !ok || !reStackService.MatchString(service) || Sensitive(sub) {
			return false
		}
		// Field names, label keys, env names and warning codes of a stack
		// update (container-update spec §11), never a value.
		if sub == "container" || sub == "imageFields" || sub == "labelKeys" || sub == "envNames" || sub == "warnings" {
			return true
		}
		c.Path = sub
	} else if c.Path == WarnRollbackDataCompat || c.Path == "keepBackup" || strings.HasPrefix(c.Path, "networks.") ||
		// The objects of a stack removal: name, ID, class and action or
		// result (stack-remove spec §9).
		c.Path == "deleteVolumes" || strings.HasPrefix(c.Path, "containers.") || strings.HasPrefix(c.Path, "volumes.") ||
		strings.HasPrefix(c.Path, "tags.") { // reference with image IDs and digest
		return true
	}
	for _, p := range auditValuePrefixes {
		if strings.HasPrefix(c.Path, p) {
			return true
		}
	}
	return false
}

// MaxAuditAdjustments bounds the adjustment paths of one audit event; the
// rest is only counted (AuditEvent.AdjustmentsDropped).
const MaxAuditAdjustments = 64

// AdjustmentAuditPaths returns the bounded audit form of adj: only the
// paths, never Old or New, not even for non-sensitive adjustments (S-2).
// See [AuditPaths] for the bounds.
func AdjustmentAuditPaths(adj []Adjustment) (paths []string, dropped int) {
	raw := make([]string, 0, len(adj))
	for _, a := range adj {
		raw = append(raw, a.Path)
	}
	return AuditPaths(raw)
}

// AuditPaths bounds paths for the audit log: invalid UTF-8 is replaced,
// each path is cut to maxPathLen bytes at a rune boundary, empty and
// duplicate paths are skipped (first occurrence wins) and at most
// [MaxAuditAdjustments] are kept. dropped counts the distinct paths left
// out by the count limit. The audit log encodes paths as JSON strings, so
// control characters cannot break the line format.
func AuditPaths(paths []string) (kept []string, dropped int) {
	return boundStrings(paths, MaxAuditAdjustments, maxPathLen)
}

// truncateUTF8 cuts the valid UTF-8 string s to at most n bytes without
// splitting a rune.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
