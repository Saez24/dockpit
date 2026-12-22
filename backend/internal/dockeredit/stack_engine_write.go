package dockeredit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// StackWriteEngine is the closed set of mutating engine calls stack jobs add
// to [Engine] (stack spec §7.1, §19 item 5). Networks are removed only in a
// rollback or a stack removal and only by full ID; volumes only by a stack
// removal that was confirmed to delete them (stack-remove spec §4).
type StackWriteEngine interface {
	// NetworkCreate sends POST /networks/create with exactly body and
	// returns the new network ID.
	NetworkCreate(ctx context.Context, body *NetworkCreateBody) (string, error)
	// NetworkRemove sends DELETE /networks/{id}. id must be a full 64-hex
	// ID; the implementation checks it before building the request
	// (ST-29). Callers inspect the network first.
	NetworkRemove(ctx context.Context, id string) error
	// VolumeCreate sends POST /volumes/create and returns the volume Docker
	// reports, which may be an existing one of the same name.
	VolumeCreate(ctx context.Context, body *VolumeCreateBody) (*VolumeInfo, error)
	// VolumeRemove sends DELETE /volumes/{name}?force=false. name is
	// checked before it reaches the request path.
	VolumeRemove(ctx context.Context, name string) error
}

// NetworkCreateBody is Dockpit's own NetworkCreate body (ST-14). It has no
// Options, Attachable, CheckDuplicate or ConfigFrom; Driver is always
// "bridge" and the IPAM driver always "default".
type NetworkCreateBody struct {
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Internal   bool              `json:"Internal"`
	EnableIPv6 bool              `json:"EnableIPv6"`
	IPAM       NetworkCreateIPAM `json:"IPAM"`
	Labels     map[string]string `json:"Labels"`
}

// NetworkCreateIPAM is the IPAM part of [NetworkCreateBody].
type NetworkCreateIPAM struct {
	Driver string              `json:"Driver"`
	Config []NetworkCreatePool `json:"Config"`
}

// NetworkCreatePool is one explicitly configured subnet.
type NetworkCreatePool struct {
	Subnet  string `json:"Subnet"`
	Gateway string `json:"Gateway,omitempty"`
	IPRange string `json:"IPRange,omitempty"`
}

// VolumeCreateBody is Dockpit's own VolumeCreate body (ST-14): no
// DriverOpts, Driver always "local".
type VolumeCreateBody struct {
	Name   string            `json:"Name"`
	Driver string            `json:"Driver"`
	Labels map[string]string `json:"Labels"`
}

// stackNetworkBody builds the create body of a planned project network.
// The labels are the planned ones plus this job's label (stack spec §7.2).
func stackNetworkBody(n *stackNetworkPlan, jobID string) (*NetworkCreateBody, error) {
	if !n.Create || !reNetworkName.MatchString(n.Name) || !reJobID.MatchString(jobID) {
		return nil, fmt.Errorf("%w: invalid network plan", ErrBuild)
	}
	body := &NetworkCreateBody{
		Name: n.Name, Driver: "bridge", Internal: n.Internal, EnableIPv6: n.EnableIPv6,
		IPAM:   NetworkCreateIPAM{Driver: "default", Config: []NetworkCreatePool{}},
		Labels: make(map[string]string, len(n.Labels)+1),
	}
	for k, v := range n.Labels {
		body.Labels[k] = v
	}
	body.Labels[JobLabel] = jobID
	for _, p := range n.Pools {
		body.IPAM.Config = append(body.IPAM.Config, NetworkCreatePool{Subnet: p.Subnet, Gateway: p.Gateway, IPRange: p.IPRange})
	}
	return body, nil
}

// stackVolumeBody builds the create body of a planned project volume.
func stackVolumeBody(v *stackVolumeDigest) (*VolumeCreateBody, error) {
	if v.Exists || v.External || !reVolumeName.MatchString(v.Name) {
		return nil, fmt.Errorf("%w: invalid volume plan", ErrBuild)
	}
	body := &VolumeCreateBody{Name: v.Name, Driver: "local", Labels: make(map[string]string, len(v.Labels))}
	for k, val := range v.Labels {
		body.Labels[k] = val
	}
	return body, nil
}

// NetworkCreate implements [StackWriteEngine].
func (e *HTTPEngine) NetworkCreate(ctx context.Context, body *NetworkCreateBody) (string, error) {
	if body == nil || !reNetworkName.MatchString(body.Name) || body.Driver != "bridge" || body.IPAM.Driver != "default" {
		return "", fmt.Errorf("%w: invalid network create body", ErrEngine)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("encode network create: %w", err)
	}
	data, err := e.send(ctx, http.MethodPost, "/networks/create", nil, raw, http.StatusCreated)
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(data, &out); err != nil || !reHex64.MatchString(out.ID) {
		return "", fmt.Errorf("%w: network create returned no usable id", ErrEngine)
	}
	return out.ID, nil
}

// ExternalNetworkBody describes an external network a Compose stack misses
// (stack-compose spec §9): a bridge network Docker numbers itself, or a
// macvlan network on a parent interface with one IPv4 pool. There are no free
// options.
type ExternalNetworkBody struct {
	Name, Driver, Parent string
	Pool                 NetworkCreatePool
}

// request is the create body of b; "parent" is the only option there is.
func (b *ExternalNetworkBody) request() ([]byte, error) {
	bad := fmt.Errorf("%w: invalid external network", ErrEngine)
	if b == nil || !reNetworkName.MatchString(b.Name) {
		return nil, bad
	}
	body := struct {
		Name    string             `json:"Name"`
		Driver  string             `json:"Driver"`
		Options map[string]string  `json:"Options,omitempty"`
		IPAM    *NetworkCreateIPAM `json:"IPAM,omitempty"`
	}{Name: b.Name, Driver: b.Driver}
	switch b.Driver {
	case "bridge":
		if b.Parent != "" || b.Pool != (NetworkCreatePool{}) {
			return nil, bad
		}
	case "macvlan":
		if b.Parent == "" || b.Pool.Subnet == "" || b.Pool.Gateway == "" {
			return nil, bad
		}
		body.Options = map[string]string{"parent": b.Parent}
		body.IPAM = &NetworkCreateIPAM{Driver: "default", Config: []NetworkCreatePool{b.Pool}}
	default:
		return nil, bad
	}
	return json.Marshal(body)
}

// ExternalNetworkCreate sends POST /networks/create for b.
func (e *HTTPEngine) ExternalNetworkCreate(ctx context.Context, b *ExternalNetworkBody) error {
	raw, err := b.request()
	if err != nil {
		return err
	}
	_, err = e.send(ctx, http.MethodPost, "/networks/create", nil, raw, http.StatusCreated)
	return err
}

// networkRemoveCall is the single source of the network removal request. The
// ID check comes first, so a name or short ID never reaches the request path
// (ST-29, like RM-3).
func networkRemoveCall(id string) (method, path string, query url.Values, err error) {
	if err := checkID(id); err != nil {
		return "", "", nil, err
	}
	return http.MethodDelete, "/networks/" + id, nil, nil
}

// volumeRemoveCall is the single source of the volume removal request. A name
// matching reVolumeName contains no separator and starts with a letter or
// digit, so it is a single path segment. force is fixed to false.
func volumeRemoveCall(name string) (method, path string, query url.Values, err error) {
	if !reVolumeName.MatchString(name) {
		return "", "", nil, fmt.Errorf("%w: invalid volume name", ErrEngine)
	}
	return http.MethodDelete, "/volumes/" + name, url.Values{"force": {"false"}}, nil
}

// NetworkRemove implements [StackWriteEngine].
func (e *HTTPEngine) NetworkRemove(ctx context.Context, id string) error {
	method, path, q, err := networkRemoveCall(id)
	if err != nil {
		return err
	}
	_, err = e.send(ctx, method, path, q, nil, http.StatusNoContent)
	return err
}

// VolumeRemove implements [StackWriteEngine].
func (e *HTTPEngine) VolumeRemove(ctx context.Context, name string) error {
	method, path, q, err := volumeRemoveCall(name)
	if err != nil {
		return err
	}
	// A 409 (volume in use) must not count as success.
	_, err = e.send(ctx, method, path, q, nil, http.StatusNoContent)
	return err
}

// VolumeCreate implements [StackWriteEngine].
func (e *HTTPEngine) VolumeCreate(ctx context.Context, body *VolumeCreateBody) (*VolumeInfo, error) {
	if body == nil || !reVolumeName.MatchString(body.Name) || body.Driver != "local" {
		return nil, fmt.Errorf("%w: invalid volume create body", ErrEngine)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode volume create: %w", err)
	}
	data, err := e.send(ctx, http.MethodPost, "/volumes/create", nil, raw, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	var out VolumeInfo
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("%w: volume create returned no usable volume", ErrEngine)
	}
	return &out, nil
}
