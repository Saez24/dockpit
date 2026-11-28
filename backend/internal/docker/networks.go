package docker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"slices"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/jsonlist"
)

// Bounds of the network list. The response and entry limits match the
// helper operation GET /networks, so a direct Docker socket is held to the
// same rules; elements are decoded one at a time.
const (
	MaxNetworks         = 256
	maxNetworkEntries   = 4096
	maxNetworksResponse = 4 << 20
	maxNetworkPools     = 16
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

// rawNetwork is the subset of one GET /networks element that dockpitd
// reads. IPAM.Config stays raw so an oversized pool list is never
// materialised as structs.
type rawNetwork struct {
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

// rawPool is one IPAM.Config entry.
type rawPool struct {
	Subnet  string `json:"Subnet"`
	Gateway string `json:"Gateway"`
}

// Networks lists Docker networks sorted by name, at most MaxNetworks.
// Entries with an invalid name, ID, driver, scope or pool list are skipped;
// invalid subnets and gateways are dropped. A list with more than 4096
// elements or over 4 MiB fails with ErrDocker.
func (c *Client) Networks(ctx context.Context) ([]Network, error) {
	resp, err := c.do(ctx, http.MethodGet, "/networks", "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := decodeNetworks(io.LimitReader(resp.Body, maxNetworksResponse))
	if err != nil {
		return nil, fmt.Errorf("%w: decode /networks: %w", ErrDocker, err)
	}
	return out, nil
}

// decodeNetworks streams the list in r and returns the valid entries.
func decodeNetworks(r io.Reader) ([]Network, error) {
	out := []Network{}
	err := jsonlist.Each(r, maxNetworkEntries, func(raw rawNetwork) bool {
		if n, ok := convertNetwork(raw); ok {
			out = append(out, n)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Network) int { return cmp.Compare(a.Name, b.Name) })
	return out[:min(len(out), MaxNetworks)], nil
}

// convertNetwork validates one raw entry. Of the pool list only the first
// maxNetworkPools entries are read.
func convertNetwork(r rawNetwork) (Network, bool) {
	if !networkNameRe.MatchString(r.Name) || !isFullID(r.ID) ||
		!networkDriverRe.MatchString(r.Driver) || !networkScopeRe.MatchString(r.Scope) {
		return Network{}, false
	}
	n := Network{ID: r.ID, Name: r.Name, Driver: r.Driver, Scope: r.Scope, Internal: r.Internal,
		Attachable: r.Attachable, IPAM: []NetworkPool{}}
	if len(r.IPAM.Config) > 0 {
		read := 0
		err := jsonlist.Each(bytes.NewReader(r.IPAM.Config), maxNetworkPools, func(p rawPool) bool {
			read++
			if pool, ok := convertPool(p); ok {
				n.IPAM = append(n.IPAM, pool)
			}
			return read < maxNetworkPools
		})
		if err != nil {
			return Network{}, false
		}
	}
	n.Editable = dockeredit.NetworkEditable(n.Name, n.ID, n.Driver, n.Scope, n.Attachable)
	n.FixedIPPossible = n.Editable && len(n.IPAM) > 0
	return n, true
}

// convertPool canonicalises the subnet and keeps the gateway only if it is
// a zone-free address inside the subnet.
func convertPool(p rawPool) (NetworkPool, bool) {
	pfx, err := netip.ParsePrefix(p.Subnet)
	if err != nil {
		return NetworkPool{}, false
	}
	pool := NetworkPool{Subnet: pfx.Masked().String()}
	if gw, err := netip.ParseAddr(p.Gateway); err == nil && gw.Zone() == "" && pfx.Contains(gw) {
		pool.Gateway = gw.String()
	}
	return pool, true
}
