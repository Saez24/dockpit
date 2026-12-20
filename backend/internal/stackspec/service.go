package stackspec

import (
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

const maxServices = 16

func (p *parser) services(n location, s *Stack) {
	if n.Kind != yaml.MappingNode {
		p.add("type_invalid", n)
		return
	}
	if count := len(n.Content) / 2; count < 1 || count > maxServices {
		p.add("service_limit", n)
		return
	}
	locations := make(map[string]map[string]location)
	containerNames := make(map[string]bool)
	p.mapping(n, func(k, v location, _ int) {
		name := k.Value
		if !serviceName.MatchString(name) {
			p.add("service_name_invalid", k)
			return
		}
		v.service = name
		service, positions := p.service(v, s)
		locations[name] = positions
		if containerNames[service.Spec.Name] {
			p.add("container_name_duplicate", positions["name"])
		}
		containerNames[service.Spec.Name] = true
		s.Services[name] = service
	})
	p.order(s, locations)
}

func (p *parser) service(n location, s *Stack) (Service, map[string]location) {
	service := Service{}
	spec := &service.Spec
	spec.Name = s.Name + "-" + n.service + "-1"
	spec.RestartPolicy.Name = "no"
	positions := map[string]location{"name": n, "": n}
	var network, networkMode location
	var volumes, tmpfs, envFile location
	p.object(n, func(key string, at location) bool {
		switch key {
		case "image":
			spec.Image = p.text(at)
			positions["image"] = at
		case "container_name":
			spec.Name = p.text(at)
			positions["name"] = at
		case "command", "entrypoint":
			args := p.command(at)
			if key == "command" {
				spec.Command = args
			} else {
				spec.Entrypoint = args
			}
			positions[key] = at
			if at.Kind == yaml.SequenceNode {
				for _, item := range p.sequence(at) {
					positions[key+item.path[len(at.path):]] = item
				}
			}
		case "working_dir":
			value := p.text(at)
			spec.WorkingDir = &value
			positions["workingDir"] = at
		case "user":
			value := p.text(at)
			spec.User = &value
			positions["user"] = at
		case "hostname":
			value := p.text(at)
			spec.Hostname = &value
			positions["hostname"] = at
		case "profiles":
			service.Profiles = p.profiles(at)
		case "env_file":
			envFile = at
		case "environment":
			positions["env"] = at
			for _, item := range p.pairs(at, "env") {
				spec.Env = append(spec.Env, dockeredit.EnvVar{Name: item.key, Value: item.value})
				positions["env."+item.key] = item.at
			}
		case "labels":
			spec.Labels = p.labels(at, positions)
		case "ports":
			spec.Ports = p.ports(at, positions)
		case "networks":
			network = at
			positions["network.networks"] = at
		case "network_mode":
			networkMode = at
			positions["network.mode"] = at
		case "volumes":
			volumes = at
		case "tmpfs":
			tmpfs = at
		case "devices":
			spec.Devices = p.devices(at, positions)
		case "restart":
			spec.RestartPolicy = p.restart(at)
			positions["restartPolicy"] = at
		case "mem_limit", "mem_reservation", "memswap_limit", "cpus", "cpu_shares", "cpuset", "pids_limit",
			"shm_size", "deploy", "logging", "healthcheck", "stop_grace_period":
			// These fields are resolved together to detect short/long conflicts.
		case "stop_signal":
			value := p.text(at)
			spec.StopSignal = &value
			positions["stopSignal"] = at
		case "init":
			spec.Init = p.bool(at)
		case "read_only":
			spec.ReadOnlyRootfs = p.bool(at)
		case "tty":
			spec.Tty = p.bool(at)
		case "stdin_open":
			spec.OpenStdin = p.bool(at)
		case "cap_add":
			spec.CapAdd = p.caps(at, "capAdd", positions)
		case "cap_drop":
			spec.CapDrop = p.caps(at, "capDrop", positions)
		case "security_opt":
			spec.SecurityOpt = p.strings(at)
			positions["securityOpt"] = at
		case "privileged":
			if p.bool(at) {
				p.add("privileged_forbidden", at)
			}
		case "extra_hosts":
			positions["extraHosts"] = at
			for _, item := range p.pairs(at, "extra_host") {
				ip := item.value
				if strings.HasPrefix(ip, "[") && strings.HasSuffix(ip, "]") {
					ip = ip[1 : len(ip)-1]
				}
				spec.ExtraHosts = append(spec.ExtraHosts, dockeredit.ExtraHost{Host: item.key, IP: ip})
				positions["extraHosts["+item.key+"]"] = item.at
			}
		case "dns":
			spec.DNS = p.stringOrList(at)
			positions["dns"] = at
		case "dns_search":
			spec.DNSSearch = p.stringOrList(at)
			positions["dnsSearch"] = at
		case "dns_opt":
			spec.DNSOptions = p.stringOrList(at)
			positions["dnsOptions"] = at
		case "ulimits":
			spec.Ulimits = p.ulimits(at, positions)
		case "group_add":
			spec.GroupAdd = p.strings(at)
			positions["groupAdd"] = at
		case "depends_on":
			service.DependsOn = p.dependencies(at, positions)
		case "pull_policy":
			switch p.text(at) {
			case "missing", "if_not_present", "never":
			default:
				p.add("pull_policy_unsupported", at)
			}
		default:
			return false
		}
		return true
	})
	if n.Kind != yaml.MappingNode {
		return service, positions
	}
	if _, ok := positions["image"]; !ok {
		p.add("required_missing", location{n.Node, mapPath(n.path, "image", 0), n.service})
	}
	p.resources(n, spec, positions)
	spec.Network = p.attachments(n, network, networkMode, s, positions)
	spec.Mounts, service.RelativeBinds = p.mounts(volumes, tmpfs, s, positions)
	if envFile.Node != nil {
		service.EnvFiles = p.envFiles(entryKey(n, envFile), envFile)
	}
	// The shape check wants absolute bind sources; relative ones are joined
	// to the project directory and checked again later.
	shape := *spec
	shape.Mounts = slices.Clone(spec.Mounts)
	for i := range shape.Mounts {
		if m := &shape.Mounts[i]; m.Type == "bind" && !path.IsAbs(m.Source) {
			m.Source = relativeBindPlaceholder
		}
	}
	for _, v := range dockeredit.ValidateStackShape(&shape) {
		if v.Path == "image" && spec.Image == "" {
			if at, present := positions["image"]; present {
				p.add(v.Code, at)
			}
			continue
		}
		reportViolation(p, v, positions, n)
	}
	return service, positions
}

// relativeBindPlaceholder stands for a relative bind source in the shape
// check of the parser.
const relativeBindPlaceholder = "/srv/dockpit-relative"

// envFiles reads the env_file list without opening anything. The editor takes
// only the long form with format raw; the import also resolves other forms
// (PrepareImported).
func (p *parser) envFiles(key, n location) []dockeredit.StackEnvRef {
	if n.Kind != yaml.SequenceNode {
		p.add("key_unsupported", key)
		return nil
	}
	if len(n.Content) > maxEnvFiles {
		p.add("too_many", n)
		return nil
	}
	var out []dockeredit.StackEnvRef
	for _, item := range p.sequence(n) {
		if item.Kind != yaml.MappingNode {
			p.add("key_unsupported", n)
			return nil
		}
		file, format, required := p.envFileReference(item)
		if format != "raw" || !validContextPath(file) || strings.HasPrefix(file, "~") {
			p.add("invalid_value", item)
			continue
		}
		out = append(out, dockeredit.StackEnvRef{
			File: file, Required: required, Path: item.path, Line: item.Line, Column: item.Column,
		})
	}
	return out
}

// entryKey locates the key of the mapping entry whose value is v.
func entryKey(n, v location) location {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i+1] == v.Node {
			return location{n.Content[i], v.path, v.service}
		}
	}
	return v
}

// reportViolation translates a private EditSpec path back to a safe YAML
// location. It never discloses the constructed EditSpec path itself.
func reportViolation(p *parser, v dockeredit.Violation, positions map[string]location, fallback location) {
	for path := v.Path; path != ""; {
		if at, ok := positions[path]; ok {
			p.add(v.Code, at)
			return
		}
		i := strings.LastIndexAny(path, ".[")
		if i < 0 {
			break
		}
		path = path[:i]
	}
	p.add(v.Code, fallback)
}

// profiles records the Compose activation metadata without selecting services.
func (p *parser) profiles(n location) []string {
	items := p.sequence(n)
	if len(items) > dockeredit.MaxStackProfiles {
		p.add("too_many", n)
		return nil
	}
	profiles := make([]string, 0, len(items))
	for _, at := range items {
		profile := p.text(at)
		if !dockeredit.ValidStackProfile(profile) {
			p.add("invalid_value", at)
			continue
		}
		if slices.Contains(profiles, profile) {
			p.add("duplicate", at)
			continue
		}
		profiles = append(profiles, profile)
	}
	return profiles
}

func (p *parser) command(n location) []string {
	if n.Kind == yaml.SequenceNode {
		return p.strings(n)
	}
	command := p.text(n)
	if command == "" || strings.HasPrefix(command, " ") || strings.HasSuffix(command, " ") ||
		strings.Contains(command, "  ") || strings.ContainsAny(command, "\"'\\$`;&|<>(){}*?[]~#!=") ||
		strings.ContainsFunc(command, func(r rune) bool { return r != ' ' && unicode.IsSpace(r) }) {
		// Whitespace and shell syntax cannot be translated by splitting words.
		p.add("command_string_unsupported", n)
		return nil
	}
	return strings.Split(command, " ")
}

type pair struct {
	key, value string
	at         location
}

func (p *parser) pairs(n location, kind string) []pair {
	var pairs []pair
	seen := make(map[string]bool)
	add := func(key, value string, at location) {
		identity := key
		if _, protected := dockeredit.PrivilegedLabelKey(key); kind == "extra_host" || kind == "label" &&
			(protected || strings.HasPrefix(strings.ToLower(key), "com.docker.") || strings.HasPrefix(strings.ToLower(key), "io.dockpit.")) {
			identity = strings.ToLower(key)
		}
		if seen[identity] {
			p.add(kind+"_duplicate", at)
			return
		}
		seen[identity] = true
		pairs = append(pairs, pair{key, value, at})
	}
	if n.Kind == yaml.MappingNode {
		p.mapping(n, func(k, v location, _ int) {
			if kind == "env" && v.ShortTag() == "!!null" {
				p.add("env_passthrough_unsupported", v)
				return
			}
			add(k.Value, p.text(v), k)
		})
		return pairs
	}
	for _, at := range p.sequence(n) {
		s := p.text(at)
		i := strings.IndexByte(s, '=')
		if kind == "extra_host" {
			i = strings.IndexAny(s, "=:")
		}
		if i < 0 {
			if kind == "env" {
				p.add("env_passthrough_unsupported", at)
			} else {
				p.add("invalid_value", at)
			}
			continue
		}
		add(s[:i], s[i+1:], at)
	}
	return pairs
}

func (p *parser) labels(n location, positions map[string]location) map[string]string {
	positions["labels"] = n
	out := make(map[string]string)
	for _, item := range p.pairs(n, "label") {
		out[item.key] = item.value
		positions["labels."+item.key] = item.at
	}
	return out
}

func (p *parser) caps(n location, path string, positions map[string]location) []string {
	positions[path] = n
	var out []string
	for _, at := range p.sequence(n) {
		capability := dockeredit.NormalizeCap(p.text(at))
		out = append(out, capability)
		positions[path+"["+capability+"]"] = at
	}
	return out
}

func (p *parser) restart(n location) dockeredit.RestartPolicy {
	name, count, hasCount := strings.Cut(p.text(n), ":")
	rl := dockeredit.RestartPolicy{Name: name}
	if hasCount {
		value, valid := parseUint(count, 3)
		if !valid || name != "on-failure" {
			p.add("invalid_value", n)
		}
		rl.MaximumRetryCount = int(value)
	}
	return rl
}

func (p *parser) ulimits(n location, positions map[string]location) []dockeredit.Ulimit {
	positions["ulimits"] = n
	var out []dockeredit.Ulimit
	p.object(n, func(key string, at location) bool {
		if key != "nofile" && key != "nproc" {
			return false
		}
		ul := dockeredit.Ulimit{Name: key}
		positions["ulimits["+key+"]"] = at
		number := func(value location) int64 {
			parsed, ok := parseUint(p.text(value), 19)
			if !ok {
				p.add("invalid_value", value)
			}
			return parsed
		}
		if at.Kind == yaml.MappingNode {
			hasSoft, hasHard := false, false
			p.object(at, func(bound string, value location) bool {
				switch bound {
				case "soft":
					ul.Soft, hasSoft = number(value), true
				case "hard":
					ul.Hard, hasHard = number(value), true
				default:
					return false
				}
				return true
			})
			if !hasSoft || !hasHard {
				p.add("required_missing", at)
			}
		} else {
			ul.Soft = number(at)
			ul.Hard = ul.Soft
		}
		out = append(out, ul)
		return true
	})
	return out
}

func (p *parser) dependencies(n location, positions map[string]location) map[string]string {
	deps := make(map[string]string)
	add := func(name, condition string, at location) {
		if _, exists := deps[name]; exists {
			p.add("duplicate", at)
			return
		}
		deps[name] = condition
		positions["dependsOn."+name] = at
	}
	if n.Kind == yaml.MappingNode {
		p.mapping(n, func(k, v location, _ int) {
			condition := "service_started"
			p.object(v, func(key string, at location) bool {
				switch key {
				case "condition":
					condition = p.text(at)
					if condition != "service_started" && condition != "service_healthy" {
						p.add("depends_on_condition_unsupported", at)
					}
				case "required":
					if !p.bool(at) {
						p.add("invalid_value", at)
					}
				case "restart":
					if p.bool(at) {
						p.add("invalid_value", at)
					}
				default:
					return false
				}
				return true
			})
			add(k.Value, condition, k)
		})
		return deps
	}
	for _, at := range p.sequence(n) {
		add(p.text(at), "service_started", at)
	}
	return deps
}

// order emits alphabetical peers in topological order and diagnoses the
// first service that belongs to any unresolved cycle.
func (p *parser) order(s *Stack, locations map[string]map[string]location) {
	names := make([]string, 0, len(s.Services))
	for name := range s.Services {
		names = append(names, name)
	}
	slices.Sort(names)
	remaining := make(map[string]int, len(names))
	dependents := make(map[string][]string, len(names))
	for _, name := range names {
		remaining[name] = 0
		deps := make([]string, 0, len(s.Services[name].DependsOn))
		for dep := range s.Services[name].DependsOn {
			deps = append(deps, dep)
		}
		slices.Sort(deps)
		for _, dep := range deps {
			if _, ok := s.Services[dep]; !ok {
				p.add("depends_on_unknown", locations[name]["dependsOn."+dep])
				continue
			}
			remaining[name]++
			dependents[dep] = append(dependents[dep], name)
		}
	}
	for {
		// Collect this rank before decrementing the next rank's indegrees.
		var rank []string
		for _, name := range names {
			if count, present := remaining[name]; present && count == 0 {
				rank = append(rank, name)
			}
		}
		if len(rank) == 0 {
			break
		}
		s.Order = append(s.Order, rank...)
		for _, name := range rank {
			delete(remaining, name)
			for _, dependent := range dependents[name] {
				remaining[dependent]--
			}
		}
	}
	for _, name := range names {
		if _, unresolved := remaining[name]; unresolved && reaches(s, name, name, make(map[string]bool)) {
			p.add("depends_on_cycle", locations[name][""])
			return
		}
	}
}

func reaches(s *Stack, from, target string, seen map[string]bool) bool {
	if seen[from] {
		return false
	}
	seen[from] = true
	for dep := range s.Services[from].DependsOn {
		if dep == target || reaches(s, dep, target, seen) {
			return true
		}
	}
	return false
}
