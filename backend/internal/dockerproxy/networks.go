package dockerproxy

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
)

// networksTarget lists all Docker networks (read-only, no filters).
const networksTarget = "/networks"

// Bounds of the projected network list. dockpitd validates every field again.
const (
	maxNetworks     = 256
	maxNetworkPools = 16
	maxNetworkField = 256 // bytes per string field
)

// networkPool is the forwarded part of one IPAM.Config entry. IPRange and
// AuxiliaryAddresses stay in the helper.
type networkPool struct {
	Subnet  string `json:"Subnet"`
	Gateway string `json:"Gateway,omitempty"`
}

// network is the forwarded part of one GET /networks entry, in Docker's
// field names so dockpitd parses the helper and a direct socket alike.
// Containers, Labels, Options, IPAM options and ConfigFrom are dropped.
type network struct {
	Name       string `json:"Name"`
	ID         string `json:"Id"`
	Driver     string `json:"Driver"`
	Scope      string `json:"Scope"`
	Internal   bool   `json:"Internal"`
	Attachable bool   `json:"Attachable"`
	IPAM       struct {
		Config []networkPool `json:"Config"`
	} `json:"IPAM"`
}

// projectNetworks reduces the daemon's network list to the fields above,
// sorted by name and bounded to maxNetworks entries with at most
// maxNetworkPools pools each. Entries with oversized strings are dropped.
func projectNetworks(payload []byte) ([]byte, error) {
	var in []network
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, fmt.Errorf("decode network list: %w", err)
	}
	slices.SortFunc(in, func(a, b network) int { return cmp.Compare(a.Name, b.Name) })
	out := make([]network, 0, min(len(in), maxNetworks))
	for _, n := range in {
		if len(out) == maxNetworks {
			break
		}
		if !short(n.Name, n.ID, n.Driver, n.Scope) {
			continue
		}
		pools := make([]networkPool, 0, min(len(n.IPAM.Config), maxNetworkPools))
		for _, p := range n.IPAM.Config {
			if len(pools) == maxNetworkPools {
				break
			}
			if short(p.Subnet, p.Gateway) {
				pools = append(pools, p)
			}
		}
		n.IPAM.Config = pools
		out = append(out, n)
	}
	return json.Marshal(out)
}

// short reports whether every value fits into maxNetworkField bytes.
func short(values ...string) bool {
	for _, v := range values {
		if len(v) > maxNetworkField {
			return false
		}
	}
	return true
}
