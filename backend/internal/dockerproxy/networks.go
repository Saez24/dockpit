package dockerproxy

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Saez24/dockpit/internal/jsonlist"
)

// networksTarget lists all Docker networks (read-only, no filters).
const networksTarget = "/networks"

// Bounds of the network operation. dockpitd validates every field again.
//
// maxNetworkEntries is a hard limit on the daemon's list: a host near it is
// already far beyond Docker's default address pools (a few dozen bridge
// networks), so more entries indicate a broken or hostile daemon answer and
// the helper fails with 502 instead of guessing. Elements are decoded one at
// a time, so heap use does not grow with the number of elements: the helper
// holds the payload, the decoder buffer and per-entry RawMessage copies at
// once (a small multiple of maxNetworksResponse, about 3-5x) plus at most
// maxNetworkEntries small structs.
// maxNetworksResponse leaves about 1 KiB per entry at the limit, enough for
// typical labels and options that the helper then drops.
const (
	maxNetworks         = 256
	maxNetworkEntries   = 4096
	maxNetworksResponse = 4 << 20
	maxNetworkPools     = 16
	maxNetworkField     = 256 // bytes per string field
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

// daemonNetwork is one decoded element of the daemon's list. IPAM.Config
// stays raw so an oversized pool list is never materialised as structs.
type daemonNetwork struct {
	Name       string `json:"Name"`
	ID         string `json:"Id"`
	Driver     string `json:"Driver"`
	Scope      string `json:"Scope"`
	Internal   bool   `json:"Internal"`
	Attachable bool   `json:"Attachable"`
	IPAM       struct {
		Config json.RawMessage `json:"Config"`
	} `json:"IPAM"`
}

// projectNetworks reduces the daemon's network list to the fields above,
// sorted by name and bounded to maxNetworks entries. Of each pool list only
// the first maxNetworkPools entries are read. Entries with oversized strings
// are dropped. More than maxNetworkEntries elements or malformed JSON fail.
func projectNetworks(payload []byte) ([]byte, error) {
	var (
		out  []network
		perr error
	)
	err := jsonlist.Each(bytes.NewReader(payload), maxNetworkEntries, func(d daemonNetwork) bool {
		if !short(d.Name, d.ID, d.Driver, d.Scope) {
			return true
		}
		n := network{Name: d.Name, ID: d.ID, Driver: d.Driver, Scope: d.Scope, Internal: d.Internal, Attachable: d.Attachable}
		n.IPAM.Config, perr = projectPools(d.IPAM.Config)
		if perr != nil {
			return false
		}
		out = append(out, n)
		return true
	})
	if err == nil {
		err = perr
	}
	if err != nil {
		return nil, fmt.Errorf("decode network list: %w", err)
	}
	slices.SortFunc(out, func(a, b network) int { return cmp.Compare(a.Name, b.Name) })
	out = out[:min(len(out), maxNetworks)]
	if out == nil {
		out = []network{}
	}
	return json.Marshal(out)
}

// projectPools reads at most maxNetworkPools entries of one IPAM.Config and
// keeps those with short fields.
func projectPools(raw json.RawMessage) ([]networkPool, error) {
	pools := []networkPool{}
	if len(raw) == 0 {
		return pools, nil
	}
	read := 0
	err := jsonlist.Each(bytes.NewReader(raw), maxNetworkPools, func(p networkPool) bool {
		read++
		if short(p.Subnet, p.Gateway) {
			pools = append(pools, p)
		}
		return read < maxNetworkPools
	})
	return pools, err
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
