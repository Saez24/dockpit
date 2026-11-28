package dockeredit

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"unicode/utf8"
)

// Violation codes of the network checks (spec §4 network.networks).
const (
	CodeNetworkUnsupported = "network_unsupported"
	CodeIPOutsideSubnet    = "ip_outside_subnet"
	CodeIPConflict         = "ip_conflict"
	// CodeIPRequiresSubnet: the network has no IPAM subnet of the address
	// family, so Docker cannot place a static address there.
	CodeIPRequiresSubnet = "ip_requires_subnet"
)

// NetworkInfo is the Dockpit-owned subset of GET /v1.44/networks/{name}.
type NetworkInfo struct {
	ID         string
	Name       string
	Driver     string
	Scope      string
	Attachable bool
	IPAM       []IPAMPool
}

// IPAMPool is one entry of IPAM.Config.
type IPAMPool struct {
	Subnet             string            `json:"Subnet"`
	IPRange            string            `json:"IPRange"`
	Gateway            string            `json:"Gateway"`
	AuxiliaryAddresses map[string]string `json:"AuxiliaryAddresses"`
}

// maxNetworkInspect bounds a network inspect response.
const maxNetworkInspect = 1 << 20

// ParseNetwork parses a network inspect document.
func ParseNetwork(data []byte) (*NetworkInfo, error) {
	if len(data) > maxNetworkInspect || !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: network inspect too large or not utf-8", ErrInspect)
	}
	var w struct {
		ID         string `json:"Id"`
		Name       string `json:"Name"`
		Driver     string `json:"Driver"`
		Scope      string `json:"Scope"`
		Attachable bool   `json:"Attachable"`
		IPAM       struct {
			Config []IPAMPool `json:"Config"`
		} `json:"IPAM"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("%w: network: %w", ErrInspect, err)
	}
	return &NetworkInfo{ID: w.ID, Name: w.Name, Driver: w.Driver, Scope: w.Scope, Attachable: w.Attachable, IPAM: w.IPAM.Config}, nil
}

var allowedNetworkDrivers = map[string]bool{"bridge": true, "macvlan": true, "ipvlan": true, "overlay": true}

// predefinedNetworks are Docker's built-in networks. Docker accepts static
// addresses only on user-defined networks, and spec §4 rejects these names.
var predefinedNetworks = map[string]bool{"bridge": true, "host": true, "none": true, "default": true}

// NetworkEditable reports whether a network may be used in an EditSpec with
// mode custom (spec §4): user-defined, full 64-hex ID, driver bridge,
// macvlan, ipvlan or overlay, and scope local or attachable swarm.
func NetworkEditable(name, id, driver, scope string, attachable bool) bool {
	return !predefinedNetworks[name] && reHex64.MatchString(id) && allowedNetworkDrivers[driver] &&
		(scope == "local" || (scope == "swarm" && attachable))
}

// HasSubnet reports whether pools contain a parsable subnet of ip's address
// family.
func HasSubnet(pools []IPAMPool, ip netip.Addr) bool {
	for _, pool := range pools {
		pfx, err := netip.ParsePrefix(pool.Subnet)
		if err == nil && pfx.Addr().Is4() == ip.Unmap().Is4() {
			return true
		}
	}
	return false
}

// CheckNetworkAttachment applies spec §4 to one custom network: permitted
// driver and scope, static addresses only where the network has an IPAM
// subnet of that family (else ip_requires_subnet) and inside such a subnet,
// and for macvlan/ipvlan no collision with the gateway, the IPAM auxiliary
// (reserved host) addresses or an address of the host itself (hostAddrs,
// read via netlink by the caller).
func CheckNetworkAttachment(a NetworkAttachment, n *NetworkInfo, hostAddrs []netip.Addr) []Violation {
	p := "network.networks[" + a.Name + "]"
	if n == nil || !NetworkEditable(n.Name, n.ID, n.Driver, n.Scope, n.Attachable) {
		return []Violation{violation(CodeNetworkUnsupported, p)}
	}
	var out []Violation
	for _, f := range []struct{ val, field string }{{a.IPv4Address, ".ipv4Address"}, {a.IPv6Address, ".ipv6Address"}} {
		if f.val == "" {
			continue
		}
		ip, err := netip.ParseAddr(f.val)
		if err != nil {
			out = append(out, violation(CodeInvalidValue, p+f.field))
			continue
		}
		if !HasSubnet(n.IPAM, ip) {
			out = append(out, violation(CodeIPRequiresSubnet, p+f.field))
			continue
		}
		pool, ok := poolFor(n.IPAM, ip)
		if !ok {
			out = append(out, violation(CodeIPOutsideSubnet, p+f.field))
			continue
		}
		if (n.Driver == "macvlan" || n.Driver == "ipvlan") && reservedAddr(ip, pool, hostAddrs) {
			out = append(out, violation(CodeIPConflict, p+f.field))
		}
	}
	return out
}

// poolFor returns the IPAM pool whose subnet contains ip.
func poolFor(pools []IPAMPool, ip netip.Addr) (IPAMPool, bool) {
	for _, pool := range pools {
		pfx, err := netip.ParsePrefix(pool.Subnet)
		if err == nil && pfx.Contains(ip) {
			return pool, true
		}
	}
	return IPAMPool{}, false
}

// reservedAddr reports whether ip is the gateway, an auxiliary address or a
// host address. Unparsable gateway/aux values count as conflicts (fail
// closed).
func reservedAddr(ip netip.Addr, pool IPAMPool, hostAddrs []netip.Addr) bool {
	same := func(s string) bool {
		if s == "" {
			return false
		}
		a, err := netip.ParseAddr(s)
		return err != nil || a == ip
	}
	if same(pool.Gateway) {
		return true
	}
	for _, aux := range pool.AuxiliaryAddresses {
		if same(aux) {
			return true
		}
	}
	for _, h := range hostAddrs {
		if h.Unmap() == ip.Unmap() {
			return true
		}
	}
	return false
}
