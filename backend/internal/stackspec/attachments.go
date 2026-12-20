package stackspec

import (
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

func (p *parser) attachments(service, networks, mode location, stack *Stack, positions map[string]location) dockeredit.Network {
	if mode.Node != nil {
		value := p.text(mode)
		switch value {
		case "bridge", "none", "host":
		default:
			p.add("network_mode_unsupported", mode)
		}
		if networks.Node != nil {
			p.add("value_conflict", networks)
		}
		return dockeredit.Network{Mode: value}
	}

	result := dockeredit.Network{Mode: "custom"}
	resolve := func(key string, at location) (dockeredit.NetworkAttachment, bool) {
		project, exists := stack.Networks[key]
		if !exists && key == "default" {
			if len(stack.Networks) >= 8 {
				p.add("too_many", at)
				return dockeredit.NetworkAttachment{}, false
			}
			project.Name = stack.Name + "_default"
			project.Driver = "bridge"
			stack.Networks[key] = project
			exists = true
		}
		if !exists {
			p.add("network_unknown", at)
			return dockeredit.NetworkAttachment{}, false
		}
		positions["network.networks["+project.Name+"]"] = at
		return dockeredit.NetworkAttachment{Name: project.Name}, true
	}
	if networks.Node == nil {
		if at, ok := resolve("default", service); ok {
			result.Networks = append(result.Networks, at)
		}
		return result
	}
	if networks.Kind == yaml.MappingNode {
		p.mapping(networks, func(k, v location, _ int) {
			at, ok := resolve(k.Value, k)
			if !ok {
				return
			}
			if v.ShortTag() != "!!null" {
				p.object(v, func(key string, field location) bool {
					prefix := "network.networks[" + at.Name + "]."
					switch key {
					case "aliases":
						at.Aliases = p.strings(field)
						positions[prefix+"aliases"] = field
					case "ipv4_address":
						at.IPv4Address = p.text(field)
						positions[prefix+"ipv4Address"] = field
					case "ipv6_address":
						at.IPv6Address = p.text(field)
						positions[prefix+"ipv6Address"] = field
					case "mac_address":
						at.MacAddress = strings.ToLower(p.text(field))
						positions[prefix+"macAddress"] = field
					default:
						return false
					}
					return true
				})
			}
			result.Networks = append(result.Networks, at)
		})
	} else {
		for _, field := range p.sequence(networks) {
			if at, ok := resolve(p.text(field), field); ok {
				result.Networks = append(result.Networks, at)
			}
		}
	}
	return result
}

func (p *parser) ports(n location, positions map[string]location) []dockeredit.Port {
	positions["ports"] = n
	var ports []dockeredit.Port
	for _, at := range p.sequence(n) {
		port := dockeredit.Port{Protocol: "tcp"}
		if at.Kind == yaml.MappingNode {
			p.object(at, func(key string, field location) bool {
				switch key {
				case "target":
					port.ContainerPort = p.portNumber(field)
				case "published":
					port.HostPort = p.portNumber(field)
				case "host_ip":
					value, ok := hostIP(p.text(field))
					if !ok {
						p.add("invalid_value", field)
					}
					port.HostIP = value
				case "protocol":
					port.Protocol = p.text(field)
				case "mode":
					if p.text(field) != "ingress" {
						p.add("key_unsupported", field)
					}
				default:
					return false
				}
				return true
			})
		} else {
			var valid bool
			port, valid = portShort(p.text(at))
			if !valid {
				p.add("invalid_value", at)
				continue
			}
		}
		if port.ContainerPort < 1 || !portProtocol(port.Protocol) {
			p.add("invalid_value", at)
			continue
		}
		positions[fmt.Sprintf("ports[%d/%s]", port.ContainerPort, port.Protocol)] = at
		ports = append(ports, port)
	}
	return ports
}

func (p *parser) portNumber(at location) int {
	value, ok := parseUint(p.text(at), 5)
	if !ok || value > 65535 {
		p.add("invalid_value", at)
		return 0
	}
	return int(value)
}

func portProtocol(value string) bool {
	return value == "tcp" || value == "udp" || value == "sctp"
}

func hostIP(s string) (string, bool) {
	addr, err := netip.ParseAddr(s)
	if err != nil || addr.Zone() != "" || addr.Is4In6() {
		return "", false
	}
	return addr.String(), true
}

// portShort parses one port and optional host bindings without accepting ranges.
func portShort(value string) (dockeredit.Port, bool) {
	port := dockeredit.Port{Protocol: "tcp"}
	if address, protocol, found := strings.Cut(value, "/"); found {
		value, port.Protocol = address, protocol
	}
	if !portProtocol(port.Protocol) {
		return dockeredit.Port{}, false
	}
	if strings.HasPrefix(value, "[") {
		ip, rest, ok := strings.Cut(value[1:], "]:")
		if !ok || !strings.Contains(ip, ":") {
			return dockeredit.Port{}, false
		}
		address, valid := hostIP(ip)
		if !valid || strings.Count(rest, ":") != 1 {
			return dockeredit.Port{}, false
		}
		port.HostIP, value = address, rest
	} else if strings.Count(value, ":") == 2 {
		ip, rest, _ := strings.Cut(value, ":")
		address, valid := hostIP(ip)
		if !valid {
			return dockeredit.Port{}, false
		}
		port.HostIP, value = address, rest
	}
	target := value
	if host, container, ok := strings.Cut(value, ":"); ok {
		published, valid := parseUint(host, 5)
		if !valid || published > 65535 {
			return dockeredit.Port{}, false
		}
		port.HostPort, target = int(published), container
	}
	container, ok := parseUint(target, 5)
	if !ok || container < 1 || container > 65535 {
		return dockeredit.Port{}, false
	}
	port.ContainerPort = int(container)
	return port, true
}

func (p *parser) mounts(volumes, tmpfs location, stack *Stack, positions map[string]location) ([]dockeredit.Mount, []dockeredit.StackRelativeBind) {
	var mounts []dockeredit.Mount
	var relative []dockeredit.StackRelativeBind
	add := func(m dockeredit.Mount, at location) {
		positions["mounts["+m.Target+"]"] = at
		mounts = append(mounts, m)
	}
	if volumes.Node != nil {
		positions["mounts"] = volumes
		for _, at := range p.sequence(volumes) {
			var m dockeredit.Mount
			if at.Kind == yaml.MappingNode {
				m = p.mountLong(at)
			} else {
				var code string
				m, code = volumeShort(p.text(at))
				if code != "" {
					p.add(code, at)
					continue
				}
			}
			switch m.Type {
			case "bind":
				if !path.IsAbs(m.Source) {
					// Joined to the project directory later (EF-9). "~" would
					// need a home directory and stays unsupported.
					if !validContextPath(m.Source) || strings.HasPrefix(m.Source, "~") {
						p.add("bind_relative", at)
					} else {
						relative = append(relative, dockeredit.StackRelativeBind{Target: m.Target, Path: at.path, Line: at.Line, Column: at.Column})
					}
				} else if dockeredit.StackBindDenied(m.Source) {
					p.add("bind_denied", at)
				}
			case "volume":
				if v, ok := stack.Volumes[m.Source]; ok {
					m.Source = v.Name
				} else {
					p.add("volume_unknown", at)
				}
			}
			add(m, at)
		}
	}
	if tmpfs.Node != nil {
		if volumes.Node == nil {
			positions["mounts"] = tmpfs
		}
		items := []location{tmpfs}
		if tmpfs.Kind == yaml.SequenceNode {
			items = p.sequence(tmpfs)
		}
		for _, at := range items {
			m, code := tmpfsShort(p.text(at))
			if code != "" {
				p.add(code, at)
				continue
			}
			add(m, at)
		}
	}
	return mounts, relative
}

// volumeShort splits only the non-ambiguous Linux Compose mount forms.
func volumeShort(value string) (dockeredit.Mount, string) {
	source, rest, ok := strings.Cut(value, ":")
	if !ok || source == "" {
		return dockeredit.Mount{}, "anonymous_volume_unsupported"
	}
	target, mode, withMode := strings.Cut(rest, ":")
	if withMode && mode != "ro" && mode != "rw" {
		return dockeredit.Mount{}, "key_unsupported"
	}
	m := dockeredit.Mount{Type: "volume", Source: source, Target: target, ReadOnly: mode == "ro"}
	switch {
	case path.IsAbs(source):
		m.Type = "bind"
	case source == "." || source == ".." || strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../"):
		m.Type = "bind"
	case strings.HasPrefix(source, ".") || strings.HasPrefix(source, "~") || strings.ContainsRune(source, '/'):
		return dockeredit.Mount{}, "bind_relative"
	}
	return m, ""
}

// tmpfsShort parses the Compose tmpfs target and the supported mount options.
func tmpfsShort(value string) (dockeredit.Mount, string) {
	target, options, hasOptions := strings.Cut(value, ":")
	mount := dockeredit.Mount{Type: "tmpfs", Target: target}
	if !hasOptions {
		return mount, ""
	}
	seen := map[string]bool{}
	for option := range strings.SplitSeq(options, ",") {
		key, value, assigned := strings.Cut(option, "=")
		identity := key
		if key == "ro" || key == "rw" {
			identity = "access"
		}
		if seen[identity] {
			return mount, "duplicate"
		}
		seen[identity] = true
		switch key {
		case "ro", "rw", "noexec", "nosuid":
			if assigned {
				return mount, "invalid_value"
			}
			mount.ReadOnly = mount.ReadOnly || key == "ro"
			mount.TmpfsNoExec = mount.TmpfsNoExec || key == "noexec"
			mount.TmpfsNoSuid = mount.TmpfsNoSuid || key == "nosuid"
		case "size":
			size, ok := parseSize(value)
			if !ok {
				return mount, "invalid_value"
			}
			mount.TmpfsSizeBytes = size
		case "mode":
			if !octalMode.MatchString(value) {
				return mount, "invalid_value"
			}
			mode, _ := strconv.ParseUint(value, 8, 32)
			mount.TmpfsMode = uint32(mode)
		default:
			return mount, "key_unsupported"
		}
	}
	return mount, ""
}

var octalMode = regexp.MustCompile(`^[0-7]{1,4}$`)

func (p *parser) mountLong(n location) dockeredit.Mount {
	var m dockeredit.Mount
	var bind, tmpfs location
	p.object(n, func(key string, at location) bool {
		switch key {
		case "type":
			m.Type = p.text(at)
		case "source":
			m.Source = p.text(at)
		case "target":
			m.Target = p.text(at)
		case "read_only":
			m.ReadOnly = p.bool(at)
		case "bind":
			bind = at
		case "tmpfs":
			tmpfs = at
		default:
			return false
		}
		return true
	})
	if m.Type != "bind" && m.Type != "volume" && m.Type != "tmpfs" {
		p.add("key_unsupported", n)
	}
	if m.Target == "" {
		p.add("required_missing", n)
	}
	if m.Type == "volume" && m.Source == "" {
		p.add("anonymous_volume_unsupported", n)
	}
	if bind.Node != nil {
		if m.Type != "bind" {
			p.add("value_conflict", bind)
		}
		p.object(bind, func(key string, at location) bool {
			switch key {
			case "propagation":
				if p.text(at) != "rprivate" {
					p.add("bind_propagation_forbidden", at)
				}
			case "create_host_path":
				if p.bool(at) {
					p.add("invalid_value", at)
				}
			default:
				return false
			}
			return true
		})
	}
	if tmpfs.Node != nil {
		if m.Type != "tmpfs" {
			p.add("value_conflict", tmpfs)
		}
		p.object(tmpfs, func(key string, at location) bool {
			switch key {
			case "size":
				size, ok := parseSize(p.text(at))
				if !ok {
					p.add("invalid_value", at)
				}
				m.TmpfsSizeBytes = size
			case "mode":
				value := p.text(at)
				if !octalMode.MatchString(value) {
					p.add("invalid_value", at)
					break
				}
				mode, _ := strconv.ParseUint(value, 8, 32)
				m.TmpfsMode = uint32(mode)
			default:
				return false
			}
			return true
		})
	}
	return m
}

func (p *parser) devices(n location, positions map[string]location) []dockeredit.Device {
	positions["devices"] = n
	var devices []dockeredit.Device
	for _, at := range p.sequence(n) {
		source, rest, hasTarget := strings.Cut(p.text(at), ":")
		target, permissions, hasMode := strings.Cut(rest, ":")
		if !hasMode {
			permissions = "rw"
		}
		if !hasTarget || source != target || (permissions != "r" && permissions != "w" && permissions != "rw") {
			p.add("device_not_allowed", at)
			continue
		}
		positions["devices["+source+"]"] = at
		devices = append(devices, dockeredit.Device{Path: source, Permissions: permissions})
	}
	return devices
}
