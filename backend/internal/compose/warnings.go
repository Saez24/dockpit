package compose

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Warning codes (spec §6, §7). Codes of a service key carry its name.
const (
	WarnBind               = "bind"
	WarnBindSocket         = "bind_docker_socket"
	WarnBindOption         = "bind_option"
	WarnBindUnreadable     = "bind_unreadable"
	WarnBindProject        = "bind_contains_project"
	WarnBindOwnerManual    = "bind_owner_manual"
	WarnParentWritable     = "source_parent_writable"
	WarnVolumeOpts         = "volume_driver_opts"
	WarnVolumeDriver       = "volume_driver"
	WarnVolumeDiverged     = "volume_config_diverged"
	WarnNetworkDiverged    = "network_config_diverged"
	WarnNetworkDriver      = "network_driver"
	WarnForeignResource    = "foreign_resource"
	WarnLoggingRemote      = "logging_remote"
	WarnReservedPort       = "reserved_port"
	WarnNameIgnored        = "name_ignored"
	WarnOverrideIgnored    = "override_ignored"
	WarnDotenvDiffers      = "dotenv_differs"
	WarnDotenvIncluded     = "dotenv_included"
	WarnOrphaned           = "orphaned_services"
	WarnUnreviewed         = "unreviewed_key"
	WarnDevices            = "devices"
	WarnPolicyBindRoot     = "policy_bind_root"
	WarnPolicyRegistry     = "policy_registry"
	WarnPolicyHostNetwork  = "policy_host_network"
	WarnPolicyCapAdd       = "policy_cap_add"
	WarnPolicyDevice       = "policy_device"
	WarnPolicyUnreadable   = "policy_unreadable"
	WarnOriginUnverified   = "origin_unverified"
	WarnWritableLayer      = dockeredit.WarnWritableLayer
	WarnInputsChanged      = "inputs_changed"
	WarnContainerReference = "container_reference_external"
)

// harmlessKeys and reviewedKeys are the service keys that need no
// unreviewed_key warning: without risk, or judged by a rule of their own.
var (
	harmlessKeys = set("annotations", "attach", "command", "configs", "container_name", "cpu_count",
		"cpu_percent", "cpu_period", "cpu_quota", "cpu_rt_period", "cpu_rt_runtime", "cpu_shares", "cpus",
		"cpuset", "depends_on", "develop", "dns", "dns_opt", "dns_search", "domainname", "entrypoint",
		"environment", "expose", "extra_hosts", "healthcheck", "hostname", "image", "init", "labels", "links",
		"mac_address", "mem_limit", "mem_reservation", "mem_swappiness", "memswap_limit", "networks",
		"pids_limit", "platform", "ports", "profiles", "pull_policy", "read_only", "restart", "scale",
		"secrets", "shm_size", "stdin_open", "stop_grace_period", "stop_signal", "tmpfs", "tty", "ulimits",
		"umask", "user", "working_dir")
	reviewedKeys = set("privileged", "use_api_socket", "devices", "device_cgroup_rules", "gpus", "cap_add",
		"cap_drop", "pid", "ipc", "uts", "cgroup", "userns_mode", "network_mode", "volumes", "volumes_from",
		"security_opt", "sysctls", "cgroup_parent", "runtime", "group_add", "post_start", "pre_stop",
		"logging", "deploy", "build", "provider", "models", "credential_spec", "pre_start", "env_file",
		"label_file", "extends")
)

// nested lists the known keys below the service level; a key outside is shown
// as unreviewed. The path names the object, "*" stands for any name or index.
var nested = map[string]map[string]bool{
	"volumes.*":                     set("type", "source", "target", "read_only", "consistency", "bind", "volume", "tmpfs", "image"),
	"volumes.*.bind":                set("propagation", "selinux", "recursive", "create_host_path"),
	"volumes.*.volume":              set("nocopy", "subpath", "labels"),
	"volumes.*.tmpfs":               set("size", "mode"),
	"volumes.*.image":               set("subpath"),
	"ports.*":                       set("name", "target", "published", "protocol", "mode", "host_ip", "app_protocol"),
	"secrets.*":                     set("source", "target", "uid", "gid", "mode"),
	"configs.*":                     set("source", "target", "uid", "gid", "mode"),
	"healthcheck":                   set("test", "interval", "timeout", "retries", "start_period", "start_interval", "disable"),
	"depends_on.*":                  set("condition", "restart", "required"),
	"networks.*":                    set("aliases", "ipv4_address", "ipv6_address", "link_local_ips", "mac_address", "priority", "gw_priority", "driver_opts", "interface_name"),
	"logging":                       set("driver", "options"),
	"deploy":                        set("mode", "replicas", "resources", "restart_policy", "labels", "placement", "update_config", "rollback_config", "endpoint_mode"),
	"deploy.resources":              set("limits", "reservations"),
	"deploy.resources.limits":       set("cpus", "memory", "pids"),
	"post_start.*":                  set("command", "user", "privileged", "working_dir", "environment"),
	"pre_stop.*":                    set("command", "user", "privileged", "working_dir", "environment"),
	"deploy.resources.reservations": set("cpus", "memory", "devices", "generic_resources"),
	"/networks.*":                   set("name", "driver", "driver_opts", "ipam", "external", "internal", "attachable", "enable_ipv4", "enable_ipv6", "labels"),
	"/networks.*.ipam":              set("driver", "config", "options"),
	"/networks.*.ipam.config.*":     set("subnet", "gateway", "ip_range", "aux_addresses"),
	"/volumes.*":                    set("name", "driver", "driver_opts", "external", "labels"),
	"/secrets.*":                    set("name", "file", "environment", "content", "external", "labels", "driver", "driver_opts", "template_driver"),
	"/configs.*":                    set("name", "file", "environment", "content", "external", "labels", "driver", "driver_opts", "template_driver"),
}

// warning is one risk with the full value that is compared and hashed, and the
// one that is shown.
type warning struct {
	code, level, service, key string
	full                      string
	shown                     string
	changes                   *dockeredit.LayerChanges // writable_layer only
}

// valueHash identifies a warning across deployments (code, service, value).
func (w warning) valueHash() string { return hashHex([]byte(w.full)) }

// warningList collects warnings without duplicates.
type warningList struct {
	list      []warning
	seen      map[[4]string]bool
	truncated bool
}

// addLayer records that replacing the containers of service loses files.
func (l *warningList) addLayer(service string, changes *dockeredit.LayerChanges) {
	before := len(l.list)
	l.add(dockeredit.WarnWritableLayer, LevelHigh, service, "", object{"service": service}, nil)
	if len(l.list) > before {
		l.list[before].changes = changes
	}
}

// add records a warning; shown nil means the full value may be displayed.
func (l *warningList) add(code, level, service, key string, value, shown any) {
	full := canonical(value)
	id := [4]string{code, service, key, full}
	if l.seen == nil {
		l.seen = map[[4]string]bool{}
	}
	if l.seen[id] {
		return
	}
	if len(l.list) >= MaxWarnings {
		l.truncated = true
		return
	}
	l.seen[id] = true
	w := warning{code: code, level: level, service: service, key: key, full: full, shown: full}
	if shown != nil {
		w.shown = canonical(shown)
	}
	if len(w.shown) > MaxWarningValue {
		w.shown = strings.ToValidUTF8(w.shown[:MaxWarningValue], "") + "…"
	}
	l.list = append(l.list, w)
}

func (l *warningList) sort() {
	slices.SortFunc(l.list, func(a, b warning) int {
		return strings.Compare(a.code+"\x00"+a.service+"\x00"+a.key+"\x00"+a.full,
			b.code+"\x00"+b.service+"\x00"+b.key+"\x00"+b.full)
	})
}

// hash binds the whole list (R-13).
func (l *warningList) hash() string {
	entries := make([][3]string, 0, len(l.list))
	for _, w := range l.list {
		entries = append(entries, [3]string{w.code, w.service, w.full})
	}
	return hashHex([]byte(canonical(entries)))
}

// present reports whether a key is set to something that has an effect.
func present(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case object:
		return len(x) > 0
	}
	return true
}

func capName(c string) string { return strings.TrimPrefix(strings.ToUpper(c), "CAP_") }

// registry returns the registry domain of an image reference, "" if it cannot
// be told.
func registry(image string) string {
	ref, code := dockeredit.ParsePullRef(image)
	if code == dockeredit.CodeRefTagRequired {
		ref, code = dockeredit.ParsePullRef(image + ":latest")
	}
	if code != "" {
		return ""
	}
	return ref.Domain
}

// deviceSource is the host path of a devices entry.
func deviceSource(v any) string {
	if m := obj(v); m != nil {
		return unescape(text(m["source"]))
	}
	source, _, _ := strings.Cut(unescape(text(v)), ":")
	return source
}

// deviceRequests returns the values that ask for host devices besides devices:
// (K-6).
func deviceRequests(s object) object {
	reservations := obj(obj(obj(s["deploy"])["resources"])["reservations"])
	out := object{}
	for _, k := range []string{"devices", "generic_resources"} {
		if present(reservations[k]) {
			out[k] = reservations[k]
		}
	}
	return out
}

// serviceWarnings are the warnings of spec §6 that need neither the file
// system nor Docker.
func (m *model) serviceWarnings(w *warningList, policy *dockeredit.Policy, reserved dockeredit.PortSet) {
	if policy == nil {
		w.add(WarnPolicyUnreadable, LevelNormal, "", "", nil, nil)
	}
	for _, name := range slices.Sorted(maps.Keys(m.services)) {
		s := m.services[name]
		add := func(code, level, key string, value any) { w.add(code, level, name, key, value, nil) }
		for _, k := range []string{"privileged", "use_api_socket"} {
			if isTrue(s[k]) {
				add(k, LevelHigh, k, true)
			}
		}
		for _, k := range []string{"devices", "device_cgroup_rules", "gpus", "cap_add", "volumes_from",
			"sysctls", "cgroup_parent", "runtime", "group_add", "security_opt"} {
			if present(s[k]) {
				add(k, LevelNormal, k, s[k])
			}
		}
		if requests := deviceRequests(s); len(requests) > 0 {
			add(WarnDevices, LevelNormal, "deploy.resources.reservations", requests)
		}
		for _, k := range []string{"pid", "ipc", "uts", "cgroup", "userns_mode", "network_mode"} {
			v := text(s[k])
			if v == "host" || strings.HasPrefix(v, "container:") {
				add(k, LevelNormal, k, v)
			}
		}
		for _, k := range []string{"post_start", "pre_stop"} {
			for _, h := range list(s[k]) {
				hook := obj(h)
				// The environment can hold values: only its names are shown.
				shown := maps.Clone(hook)
				if _, ok := shown["environment"]; ok {
					shown["environment"] = labelNames(hook["environment"])
				}
				level := LevelNormal
				if isTrue(hook["privileged"]) {
					level = LevelHigh
				}
				w.add(k, level, name, k, hook, shown)
			}
		}
		if logging := obj(s["logging"]); logging != nil {
			driver := text(logging["driver"])
			switch driver {
			case "", "json-file", "local", "journald", "none":
			default:
				options := obj(logging["options"])
				w.add(WarnLoggingRemote, LevelNormal, name, "logging",
					object{"driver": driver, "options": options},
					object{"driver": driver, "options": keys(options)})
			}
		}
		for _, p := range list(s["ports"]) {
			port := obj(p)
			if publishes(port, reserved) {
				add(WarnReservedPort, LevelNormal, "ports", object{"hostIp": text(port["host_ip"]),
					"port": scalarText(port["published"]), "protocol": text(port["protocol"])})
			}
		}
		if policy != nil {
			policyWarnings(w, name, s, policy)
		}
		unreviewed(w, name, s)
	}
	for _, section := range []struct {
		key     string
		entries map[string]object
	}{{"/networks", m.networks}, {"/volumes", m.volumes}, {"/secrets", m.secrets}, {"/configs", m.confs}} {
		for _, name := range slices.Sorted(maps.Keys(section.entries)) {
			walkUnreviewed(w, "", section.key+".*", section.key[1:]+"."+name, section.entries[name])
		}
	}
}

// publishes reports whether the port entry publishes a reserved host port.
func publishes(port object, reserved dockeredit.PortSet) bool {
	protocol := text(port["protocol"])
	if protocol == "" {
		protocol = "tcp"
	}
	first, last, _ := strings.Cut(scalarText(port["published"]), "-")
	low, err := strconv.ParseUint(first, 10, 16)
	if err != nil {
		return false
	}
	high := low
	if last != "" {
		if high, err = strconv.ParseUint(last, 10, 16); err != nil {
			return false
		}
	}
	for k := range reserved {
		if k.Proto == protocol && uint64(k.Port) >= low && uint64(k.Port) <= high {
			return true
		}
	}
	return false
}

// policyWarnings compares a service with the host policy; it never refuses
// (F-1).
func policyWarnings(w *warningList, name string, s object, p *dockeredit.Policy) {
	if image := unescape(text(s["image"])); image != "" {
		allowed, _ := p.PullRegistries()
		if domain := registry(image); domain == "" || !slices.Contains(allowed, domain) {
			w.add(WarnPolicyRegistry, LevelNormal, name, "image", image, nil)
		}
	}
	if text(s["network_mode"]) == "host" && !p.AllowHostNetwork {
		w.add(WarnPolicyHostNetwork, LevelNormal, name, "network_mode", "host", nil)
	}
	for _, c := range list(s["cap_add"]) {
		if !slices.Contains(p.AllowCapAdd, capName(text(c))) {
			w.add(WarnPolicyCapAdd, LevelNormal, name, "cap_add", capName(text(c)), nil)
		}
	}
	for _, d := range list(s["devices"]) {
		if source := deviceSource(d); !p.AllowsDevice(source) {
			w.add(WarnPolicyDevice, LevelNormal, name, "devices", source, nil)
		}
	}
}

// unreviewed lists the keys of a service no rule looks at. Only their path is
// shown: the value can hold anything.
func unreviewed(w *warningList, name string, s object) {
	for _, k := range keys(s) {
		if strings.HasPrefix(k, "x-") {
			continue
		}
		if serviceKeys[k] && !harmlessKeys[k] && !reviewedKeys[k] {
			w.add(WarnUnreviewed, LevelNormal, name, k, object{"path": k, "value": s[k]}, object{"path": k})
			continue
		}
		walkUnreviewed(w, name, k, k, s[k])
	}
}

// walkUnreviewed follows the known objects below a key. pattern is the path
// with "*" for names and indexes, at the real one.
func walkUnreviewed(w *warningList, service, pattern, at string, v any) {
	known, checked := nested[pattern]
	switch x := v.(type) {
	case []any:
		for i, e := range x {
			walkUnreviewed(w, service, pattern+".*", at+"."+strconv.Itoa(i), e)
		}
	case object:
		if !checked {
			// A map of names: go on with each entry, if entries are known.
			if _, ok := nested[pattern+".*"]; ok {
				for _, k := range keys(x) {
					walkUnreviewed(w, service, pattern+".*", at+"."+k, x[k])
				}
			}
			return
		}
		for _, k := range keys(x) {
			if strings.HasPrefix(k, "x-") {
				continue
			}
			if !known[k] {
				w.add(WarnUnreviewed, LevelNormal, service, at+"."+k,
					object{"path": at + "." + k, "value": x[k]}, object{"path": at + "." + k})
				continue
			}
			walkUnreviewed(w, service, pattern+"."+k, at+"."+k, x[k])
		}
	}
}
