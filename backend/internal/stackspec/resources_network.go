package stackspec

import (
	"encoding/binary"
	"net/netip"
	"regexp"
	"strconv"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"go.yaml.in/yaml/v3"
)

var (
	resourceKey       = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)
	engineNetworkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	engineVolumeName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
	privateNetworks   = [...]netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("fc00::/7"),
	}
)

// Network describes a project network or a reference to an existing network.
type Network struct {
	Name       string
	Driver     string
	External   bool
	Internal   bool
	EnableIPv6 bool
	IPAM       []IPAMConfig
	Labels     map[string]string
}

// IPAMConfig describes one explicitly configured address family.
type IPAMConfig struct {
	Subnet  netip.Prefix
	Gateway netip.Addr
	IPRange netip.Prefix
}

// Volume describes a local project volume or a reference to an existing volume.
type Volume struct {
	Name     string
	Driver   string
	External bool
	Labels   map[string]string
}

func (p *parser) networks(at location, s *Stack) {
	if len(at.Content)/2 > 8 {
		p.add("invalid_value", at)
		return
	}
	var subnets []netip.Prefix
	p.mapping(at, func(k, n location, i int) {
		if !resourceKey.MatchString(k.Value) {
			k.path = appendSegment(at.path, "[#"+strconv.Itoa(i)+"]")
			p.add("network_key_invalid", k)
			return
		}
		network := p.network(n, s.Name, k.Value)
		if !network.External {
			for _, config := range network.IPAM {
				if !config.Subnet.IsValid() {
					continue
				}
				for _, previous := range subnets {
					if previous.Overlaps(config.Subnet) {
						p.add("network_subnet_overlap", n)
						break
					}
				}
				subnets = append(subnets, config.Subnet)
			}
		}
		s.Networks[k.Value] = network
	})
}

func (p *parser) network(at location, stack, key string) Network {
	result := Network{Name: stack + "_" + key, Driver: "bridge"}
	var explicitName location
	var projectFields []location
	if at.Kind == yaml.ScalarNode && at.ShortTag() == "!!null" {
		return result
	}
	p.object(at, func(key string, n location) bool {
		switch key {
		case "external":
			result.External = p.bool(n)
			return true
		case "name":
			explicitName = n
			return true
		case "driver":
			if p.text(n) != "bridge" {
				p.add("network_driver_unsupported", n)
			}
		case "internal":
			result.Internal = p.bool(n)
		case "enable_ipv6":
			result.EnableIPv6 = p.bool(n)
		case "ipam":
			result.IPAM = p.ipam(n)
		case "labels":
			result.Labels = p.resourceLabels(n)
		default:
			return false
		}
		projectFields = append(projectFields, n)
		return true
	})
	result.Name = p.resourceName(result.Name, key, result.External, explicitName, at, engineNetworkName)
	if result.External {
		for _, n := range projectFields {
			p.add("key_unsupported", n)
		}
		return result
	}
	if result.EnableIPv6 {
		for _, c := range result.IPAM {
			if c.Subnet.Addr().Is6() {
				return result
			}
		}
		p.add("network_ipv6_requires_subnet", at)
	}
	return result
}

func (p *parser) volumes(at location, s *Stack) {
	if len(at.Content)/2 > 32 {
		p.add("invalid_value", at)
		return
	}
	p.mapping(at, func(k, n location, i int) {
		if !resourceKey.MatchString(k.Value) {
			k.path = appendSegment(at.path, "[#"+strconv.Itoa(i)+"]")
			p.add("volume_key_invalid", k)
			return
		}
		s.Volumes[k.Value] = p.volume(n, s.Name, k.Value)
	})
}

func (p *parser) volume(at location, stack, key string) Volume {
	result := Volume{Name: stack + "_" + key, Driver: "local"}
	var explicitName location
	var projectFields []location
	if at.Kind == yaml.ScalarNode && at.ShortTag() == "!!null" {
		return result
	}
	p.object(at, func(key string, n location) bool {
		switch key {
		case "external":
			result.External = p.bool(n)
			return true
		case "name":
			explicitName = n
			return true
		case "driver":
			if p.text(n) != "local" {
				p.add("key_unsupported", n)
			}
		case "labels":
			result.Labels = p.resourceLabels(n)
		default:
			return false
		}
		projectFields = append(projectFields, n)
		return true
	})
	result.Name = p.resourceName(result.Name, key, result.External, explicitName, at, engineVolumeName)
	if result.External {
		for _, n := range projectFields {
			p.add("key_unsupported", n)
		}
	}
	return result
}

func (p *parser) resourceName(generated, key string, external bool, explicit, at location, nameRule *regexp.Regexp) string {
	name := generated
	if external {
		name = key
	}
	if explicit.Node != nil {
		if !external {
			p.add("key_unsupported", explicit)
		} else {
			name, at = p.text(explicit), explicit
		}
	}
	if !nameRule.MatchString(name) {
		p.add("invalid_value", at)
	}
	return name
}

func (p *parser) resourceLabels(at location) map[string]string {
	positions := make(map[string]location)
	labels := p.labels(at, positions)
	for _, violation := range dockeredit.ValidateStackLabels(labels) {
		reportViolation(p, violation, positions, at)
	}
	return labels
}

func (p *parser) ipam(at location) []IPAMConfig {
	var config []IPAMConfig
	p.object(at, func(key string, n location) bool {
		switch key {
		case "driver":
			if p.text(n) != "default" {
				p.add("network_driver_unsupported", n)
			}
		case "config":
			entries := p.sequence(n)
			if len(entries) > 2 {
				p.add("invalid_value", n)
				return true
			}
			for _, entry := range entries {
				c := p.ipamConfig(entry)
				if len(config) > 0 && config[0].Subnet.IsValid() && c.Subnet.IsValid() &&
					config[0].Subnet.Addr().Is4() == c.Subnet.Addr().Is4() {
					p.add("invalid_value", entry)
				}
				config = append(config, c)
			}
		default:
			return false
		}
		return true
	})
	return config
}

func (p *parser) ipamConfig(at location) IPAMConfig {
	var c IPAMConfig
	var subnet, gateway, ipRange location
	p.object(at, func(key string, n location) bool {
		switch key {
		case "subnet":
			subnet = n
		case "gateway":
			gateway = n
		case "ip_range":
			ipRange = n
		default:
			return false
		}
		return true
	})
	if subnet.Node == nil {
		p.add("required_missing", at)
		return c
	}
	c.Subnet = p.networkPrefix(subnet)
	if !c.Subnet.IsValid() {
		return c
	}
	if !privateSubnet(c.Subnet) {
		p.add("network_subnet_not_private", subnet)
	} else {
		bits := c.Subnet.Bits()
		if c.Subnet.Addr().Is4() && (bits < 16 || bits > 29) ||
			c.Subnet.Addr().Is6() && (bits < 48 || bits > 64) {
			p.add("invalid_value", subnet)
		}
	}
	if gateway.Node != nil {
		addr, err := netip.ParseAddr(p.text(gateway))
		if err != nil || !validGateway(c.Subnet, addr) {
			p.add("invalid_value", gateway)
		} else {
			c.Gateway = addr
		}
	}
	if ipRange.Node != nil {
		c.IPRange = p.networkPrefix(ipRange)
		if c.IPRange.IsValid() && (!c.Subnet.Contains(c.IPRange.Addr()) || c.IPRange.Bits() < c.Subnet.Bits()) {
			p.add("invalid_value", ipRange)
		}
	}
	return c
}

func (p *parser) networkPrefix(at location) netip.Prefix {
	prefix, err := netip.ParsePrefix(p.text(at))
	if err != nil || prefix != prefix.Masked() || prefix.Addr().Is4In6() {
		p.add("invalid_value", at)
		return netip.Prefix{}
	}
	return prefix
}

func privateSubnet(p netip.Prefix) bool {
	for _, allowed := range privateNetworks {
		if p.Bits() >= allowed.Bits() && allowed.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

func validGateway(subnet netip.Prefix, addr netip.Addr) bool {
	if !subnet.Contains(addr) || subnet.Addr() == addr {
		return false
	}
	if addr.Is4() {
		network, gateway := subnet.Addr().As4(), addr.As4()
		mask := uint32(0xffffffff) >> subnet.Bits()
		return binary.BigEndian.Uint32(gateway[:]) != binary.BigEndian.Uint32(network[:])|mask
	}
	return true
}
