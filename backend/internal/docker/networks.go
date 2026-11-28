package docker

import (
	"cmp"
	"context"
	"net/netip"
	"regexp"
	"slices"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Bounds of the network list returned to clients.
const (
	MaxNetworks     = 256
	maxNetworkPools = 16
)

var (
	networkNameRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	networkDriverRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:-]{0,127}$`)
	networkScopeRe  = regexp.MustCompile(`^[a-z]{1,16}$`)
)

// Network is the API view of a Docker network.
type Network struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Driver     string        `json:"driver"`
	Scope      string        `json:"scope"`
	Internal   bool          `json:"internal"`
	Attachable bool          `json:"attachable"`
	IPAM       []NetworkPool `json:"ipam"`
	// Editable reports whether the network may be used in an EditSpec with
	// mode custom (container-edit spec §4).
	Editable bool `json:"editable"`
	// FixedIPPossible reports whether a static address can be set: the
	// network is editable and has at least one IPAM subnet. Per address
	// family, clients check ipam for a subnet of that family.
	FixedIPPossible bool `json:"fixedIpPossible"`
}

// NetworkPool is one IPAM subnet with its optional gateway.
type NetworkPool struct {
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway,omitempty"`
}

// rawNetwork is the subset of GET /networks that dockpitd reads. The helper
// already reduces the list to these fields; the client validates again so a
// direct Docker socket is held to the same rules.
type rawNetwork struct {
	Name       string `json:"Name"`
	ID         string `json:"Id"`
	Driver     string `json:"Driver"`
	Scope      string `json:"Scope"`
	Internal   bool   `json:"Internal"`
	Attachable bool   `json:"Attachable"`
	IPAM       struct {
		Config []struct {
			Subnet  string `json:"Subnet"`
			Gateway string `json:"Gateway"`
		} `json:"Config"`
	} `json:"IPAM"`
}

// Networks lists Docker networks sorted by name, at most MaxNetworks.
// Entries with an invalid name, ID, driver or scope are skipped; invalid
// subnets and gateways are dropped.
func (c *Client) Networks(ctx context.Context) ([]Network, error) {
	var raw []rawNetwork
	if err := c.get(ctx, "/networks", &raw); err != nil {
		return nil, err
	}
	return convertNetworks(raw), nil
}

// convertNetworks validates and converts the raw list.
func convertNetworks(raw []rawNetwork) []Network {
	out := make([]Network, 0, min(len(raw), MaxNetworks))
	for _, r := range raw {
		if !networkNameRe.MatchString(r.Name) || !isFullID(r.ID) ||
			!networkDriverRe.MatchString(r.Driver) || !networkScopeRe.MatchString(r.Scope) {
			continue
		}
		n := Network{ID: r.ID, Name: r.Name, Driver: r.Driver, Scope: r.Scope, Internal: r.Internal,
			Attachable: r.Attachable, IPAM: []NetworkPool{}}
		for _, p := range r.IPAM.Config {
			if len(n.IPAM) == maxNetworkPools {
				break
			}
			pfx, err := netip.ParsePrefix(p.Subnet)
			if err != nil {
				continue
			}
			pool := NetworkPool{Subnet: pfx.Masked().String()}
			if gw, err := netip.ParseAddr(p.Gateway); err == nil && gw.Zone() == "" && pfx.Contains(gw) {
				pool.Gateway = gw.String()
			}
			n.IPAM = append(n.IPAM, pool)
		}
		n.Editable = dockeredit.NetworkEditable(n.Name, n.ID, n.Driver, n.Scope, n.Attachable)
		n.FixedIPPossible = n.Editable && len(n.IPAM) > 0
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b Network) int { return cmp.Compare(a.Name, b.Name) })
	return out[:min(len(out), MaxNetworks)]
}
