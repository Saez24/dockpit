package compose

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Finding codes of the model (spec §6). Those without a comment block a check.
const (
	FindKeyUnsupported    = "compose_key_unsupported"
	FindProvider          = "provider_unsupported"
	FindModels            = "models_unsupported"
	FindBuild             = "build_unsupported"
	FindLabelReserved     = "label_reserved"
	FindSeccomp           = "seccomp_profile_unsupported"
	FindCredentialSpec    = "credential_spec_unsupported"
	FindEnvName           = "env_name_invalid"
	FindImageMissing      = "image_missing"
	FindContainerName     = "container_name_in_use"
	FindModelLimit        = "model_limit"
	FindRemoteSource      = "remote_source_disabled"
	FindIncludeTooDeep    = "include_too_deep"
	FindIncludeProjectDir = "include_project_directory_invalid"
	FindIncludeCycle      = "include_cycle"
	FindInputLimit        = "input_limit"
	FindInputUnsupported  = "input_unsupported"
	FindInputUnreadable   = "input_unreadable"
	FindInputsIncomplete  = "inputs_incomplete"
	FindProfileUnknown    = "profile_unknown"
	FindNoService         = "no_service_selected"
	FindVariableMissing   = "variable_missing"
	FindConfigFailed      = "config_failed"
	FindConfigTimeout     = "config_timeout"
	FindResourceName      = "resource_name_invalid"
	FindNetworkMissing    = "network_missing" // resolvable, in a successful answer
	FindVolumeMissing     = "volume_missing"  // resolvable, in a successful answer
	// The refusals of a service update (registry spec §6.3).
	FindServiceUnknown      = "service_unknown"
	FindServiceContainerRef = "service_container_reference"
	FindServiceDependency   = "service_dependency_unavailable"
	minSeccompBuiltin       = "2.33.0"
	maxModelServices        = 64
	maxModelNetworks        = 32
	maxModelVolumes         = 64
	maxFindingText          = 256
	labelPrefixDockpit      = "io.dockpit."
	labelPrefixCompose      = "com.docker.compose."
	composeSecurityOptSeccm = "seccomp"
)

// scanFindingCodes are the codes the config worker may report.
var scanFindingCodes = map[string]bool{
	FindRemoteSource: true, FindIncludeTooDeep: true, FindIncludeProjectDir: true, FindIncludeCycle: true,
	FindInputLimit: true, FindInputUnsupported: true, FindInputUnreadable: true, FindInputsIncomplete: true,
	FindProfileUnknown: true, FindVariableMissing: true, FindConfigFailed: true, FindModelLimit: true,
	FindConfigTimeout: true,
}

// topKeys and serviceKeys are the known keys (K-5). serviceKeys follows the
// service schema of compose-go 2.17.0 (Compose 5.8.0); it is extended only
// after a security review. "x-…" is allowed everywhere.
var (
	topKeys = set("version", "name", "include", "services", "models", "networks", "volumes", "secrets",
		"configs", "jobs")
	serviceKeys = set("annotations", "attach", "blkio_config", "build", "cap_add", "cap_drop", "cgroup",
		"cgroup_parent", "command", "configs", "container_name", "cpu_count", "cpu_percent", "cpu_period",
		"cpu_quota", "cpu_rt_period", "cpu_rt_runtime", "cpu_shares", "cpus", "cpuset", "credential_spec",
		"depends_on", "deploy", "develop", "device_cgroup_rules", "devices", "dns", "dns_opt", "dns_search",
		"domainname", "entrypoint", "env_file", "environment", "expose", "extends", "external_links",
		"extra_hosts", "gpus", "group_add", "healthcheck", "hostname", "image", "init", "ipc", "isolation",
		"label_file", "labels", "links", "logging", "mac_address", "mem_limit", "mem_reservation",
		"mem_swappiness", "memswap_limit", "models", "network_mode", "networks", "oom_kill_disable",
		"oom_score_adj", "pid", "pids_limit", "platform", "ports", "post_start", "pre_start", "pre_stop",
		"privileged", "profiles", "provider", "pull_policy", "pull_refresh_after", "read_only", "restart",
		"runtime", "scale", "secrets", "security_opt", "shm_size", "stdin_open", "stop_grace_period",
		"stop_signal", "storage_opt", "sysctls", "tmpfs", "tty", "ulimits", "umask", "use_api_socket", "user",
		"userns_mode", "uts", "volumes", "volumes_from", "working_dir")
)

func set(values ...string) map[string]bool {
	m := make(map[string]bool, len(values))
	for _, v := range values {
		m[v] = true
	}
	return m
}

type object = map[string]any

func obj(v any) object       { m, _ := v.(object); return m }
func list(v any) []any       { l, _ := v.([]any); return l }
func text(v any) string      { s, _ := v.(string); return s }
func isTrue(v any) bool      { b, _ := v.(bool); return b }
func keys(m object) []string { return slices.Sorted(maps.Keys(m)) }

// scalarText is the text of a string or number.
func scalarText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return ""
}

// unescape reverses the "$" → "$$" of config output (SC-18).
func unescape(s string) string { return strings.ReplaceAll(s, "$$", "$") }

// escape masks a string the helper puts into the model, which up interpolates
// again.
func escape(s string) string { return strings.ReplaceAll(s, "$", "$$") }

// model is the decoded output of config.
type model struct {
	top                                         object
	services, networks, volumes, secrets, confs map[string]object
}

var errModel = errors.New("model is not a compose project")

// decodeModel reads the model strictly: one object, numbers as written.
func decodeModel(raw []byte) (*model, error) {
	if len(raw) > MaxModel {
		return nil, errModel
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var top object
	if err := dec.Decode(&top); err != nil || top == nil {
		return nil, errModel
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errModel
	}
	m := &model{top: top}
	for _, s := range []struct {
		key string
		dst *map[string]object
	}{{"services", &m.services}, {"networks", &m.networks}, {"volumes", &m.volumes}, {"secrets", &m.secrets},
		{"configs", &m.confs}} {
		*s.dst = map[string]object{}
		v, present := top[s.key]
		if !present || v == nil {
			continue
		}
		section, ok := v.(object)
		if !ok {
			return nil, errModel
		}
		for name, entry := range section {
			e, ok := entry.(object)
			if !ok && entry != nil {
				return nil, errModel
			}
			if e == nil {
				e = object{}
				section[name] = e
			}
			(*s.dst)[name] = e
		}
	}
	return m, nil
}

// encode is the canonical form of the model; it is hashed and, with deploying,
// what up gets.
func (m *model) encode() ([]byte, error) {
	data, err := encodeJSON(m.top)
	return bytes.TrimSuffix(data, []byte("\n")), err
}

func hashHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// canonical is the sorted JSON of v.
func canonical(v any) string {
	data, err := encodeJSON(v)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(data), "\n")
}

// findings collects without duplicates, up to [MaxFindings].
type findings struct {
	list []Finding
	seen map[Finding]bool
}

func clipText(s string) string {
	if len(s) <= maxFindingText {
		return s
	}
	return strings.ToValidUTF8(s[:maxFindingText], "")
}

func (f *findings) add(v Finding) {
	v.Service, v.Key, v.Name = clipText(v.Service), clipText(v.Key), clipText(v.Name)
	if f.seen == nil {
		f.seen = map[Finding]bool{}
	}
	if f.seen[v] || len(f.list) >= MaxFindings {
		return
	}
	f.seen[v] = true
	f.list = append(f.list, v)
}

// versionBelow reports whether the Compose version have is older than want
// ("x.y.z"). A prerelease of want counts as older, an unreadable version too.
func versionBelow(have, want string) bool {
	h := reVersion.FindStringSubmatch(have)
	w := reVersion.FindStringSubmatch(want)
	if h == nil || w == nil {
		return true
	}
	for i := 1; i <= 3; i++ {
		a, errA := strconv.Atoi(h[i])
		b, errB := strconv.Atoi(w[i])
		if errA != nil || errB != nil {
			return true
		}
		if a != b {
			return a < b
		}
	}
	suffix := h[4]
	return strings.HasPrefix(suffix, "-") || strings.HasPrefix(suffix, "~") || rePrerelease.MatchString(suffix)
}

// VersionBelow is [versionBelow] for the config worker.
func VersionBelow(have, want string) bool { return versionBelow(have, want) }

// checkKeys applies K-4 and K-5 to the keys of the top level (service "") or
// of one service.
func checkKeys(f *findings, service, key string) {
	switch {
	case strings.HasPrefix(key, "x-"):
	case service == "" && key == "jobs", service != "" && key == "pre_start":
		f.add(Finding{Code: FindKeyUnsupported, Service: service, Key: key})
	case service == "" && key == "models", service != "" && key == "models":
		f.add(Finding{Code: FindModels, Service: service, Key: key})
	case service != "" && key == "provider":
		f.add(Finding{Code: FindProvider, Service: service, Key: key})
	case service != "" && key == "build":
		f.add(Finding{Code: FindBuild, Service: service, Key: key})
	case service == "" && !topKeys[key], service != "" && !serviceKeys[key]:
		f.add(Finding{Code: FindKeyUnsupported, Service: service, Key: key})
	}
}

// seccomp splits a security_opt like Compose does: at the first "=", without
// one at the first ":".
func seccomp(opt string) (value string, is bool) {
	name, value, ok := strings.Cut(opt, "=")
	if !ok {
		name, value, _ = strings.Cut(opt, ":")
	}
	return value, name == composeSecurityOptSeccm
}

func reservedLabel(k string) bool {
	return strings.HasPrefix(k, labelPrefixDockpit) || strings.HasPrefix(k, labelPrefixCompose)
}

// labelNames returns the names of labels in map or list form.
func labelNames(v any) []string {
	if m := obj(v); m != nil {
		return keys(m)
	}
	var out []string
	for _, e := range list(v) {
		name, _, _ := strings.Cut(text(e), "=")
		out = append(out, name)
	}
	return out
}

// rejections applies the refusals of spec §6 that need neither the file system
// nor Docker.
func (m *model) rejections(f *findings, version string) {
	for _, k := range keys(m.top) {
		checkKeys(f, "", k)
	}
	if len(m.services) > maxModelServices || len(m.networks) > maxModelNetworks || len(m.volumes) > maxModelVolumes {
		f.add(Finding{Code: FindModelLimit})
	}
	labels := func(v any, service, key string) {
		for _, name := range labelNames(v) {
			if reservedLabel(name) {
				f.add(Finding{Code: FindLabelReserved, Service: service, Key: key, Name: name})
			}
		}
	}
	for _, section := range []struct {
		key     string
		entries map[string]object
	}{{"networks", m.networks}, {"volumes", m.volumes}, {"secrets", m.secrets}, {"configs", m.confs}} {
		for _, name := range slices.Sorted(maps.Keys(section.entries)) {
			labels(section.entries[name]["labels"], "", section.key+"."+name+".labels")
		}
	}
	// The values of environment: end up as lines of the env file of up.
	for _, section := range []struct {
		key     string
		entries map[string]object
	}{{"secrets", m.secrets}, {"configs", m.confs}} {
		for _, name := range slices.Sorted(maps.Keys(section.entries)) {
			v, present := section.entries[name]["environment"]
			if present && keyReason(unescape(text(v))) != "" {
				f.add(Finding{Code: FindEnvName, Key: section.key + "." + name + ".environment"})
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		s := m.services[name]
		for _, k := range keys(s) {
			checkKeys(f, name, k)
		}
		if _, ok := s["credential_spec"]; ok {
			f.add(Finding{Code: FindCredentialSpec, Service: name, Key: "credential_spec"})
		}
		if text(s["image"]) == "" {
			f.add(Finding{Code: FindImageMissing, Service: name, Key: "image"})
		}
		labels(s["labels"], name, "labels")
		labels(obj(s["deploy"])["labels"], name, "deploy.labels")
		for _, v := range list(s["volumes"]) {
			labels(obj(obj(v)["volume"])["labels"], name, "volumes")
		}
		for _, o := range list(s["security_opt"]) {
			value, is := seccomp(unescape(text(o)))
			if is && value != "unconfined" && (value != "builtin" || versionBelow(version, minSeccompBuiltin)) {
				f.add(Finding{Code: FindSeccomp, Service: name, Key: "security_opt"})
			}
		}
	}
}

// strip applies the changes to the model (spec §6): label_file leaves every
// service, and the name is the stack.
func (m *model) strip(name string) {
	for _, s := range m.services {
		delete(s, "label_file")
	}
	m.top["name"] = name
}

// forbidden reports a key that must not be in the finished model (SC-11).
func (m *model) forbidden() string {
	if _, ok := m.top["include"]; ok {
		return "include"
	}
	if _, ok := m.top["jobs"]; ok {
		return "jobs"
	}
	for _, s := range m.services {
		for _, k := range []string{"label_file", "env_file", "extends", "build", "provider", "pre_start"} {
			if _, ok := s[k]; ok {
				return k
			}
		}
	}
	return ""
}
