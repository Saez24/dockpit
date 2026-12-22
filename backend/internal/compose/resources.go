package compose

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// External networks and volumes a model misses (spec §9). Both are external to
// the stack: removing it leaves them.

// Bounds of the bodies of network.create and volume.create.
const (
	MaxNetworkBody = 2 << 10
	MaxVolumeBody  = MaxSmallBody
	maxParents     = 64
)

// Drivers network.create offers.
const (
	DriverBridge  = "bridge"
	DriverMacvlan = "macvlan"
)

// Reasons of invalid_input and conflict of network.create and volume.create.
const (
	ReasonDriver  = "driver"
	ReasonParent  = "parent"
	ReasonSubnet  = "subnet"
	ReasonGateway = "gateway"
	ReasonIPRange = "ip_range"
	ReasonOverlap = "overlap"
	ReasonExists  = "exists"
)

var (
	reExternalNetwork = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
	reNetworkIDForm   = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
	reInterface       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)
	// reDockerBridge are the bridges Docker makes itself.
	reDockerBridge = regexp.MustCompile(`^(docker0|docker_gwbridge|br-[0-9a-f]{12})$`)
)

// ValidInterface reports whether name has the form of an interface name.
func ValidInterface(name string) bool { return reInterface.MatchString(name) }

// ValidNetworkName reports whether name has the form of a network to create.
func ValidNetworkName(name string) bool {
	return reExternalNetwork.MatchString(name) && !reNetworkIDForm.MatchString(name)
}

// ValidVolumeName reports whether name has the form of a volume to create.
func ValidVolumeName(name string) bool { return reResourceName.MatchString(name) }

// NetworkCreateRequest creates a missing external network of the check that
// issued the nonce. Parent, Subnet, Gateway and IPRange belong to macvlan.
type NetworkCreateRequest struct {
	Network      string `json:"network"`
	Driver       string `json:"driver"`
	Parent       string `json:"parent,omitempty"`
	Subnet       string `json:"subnet,omitempty"`
	Gateway      string `json:"gateway,omitempty"`
	IPRange      string `json:"ipRange,omitempty"`
	ConfirmNonce string `json:"confirmNonce"`
}

// VolumeCreateRequest creates a missing external volume.
type VolumeCreateRequest struct {
	Volume       string `json:"volume"`
	ConfirmNonce string `json:"confirmNonce"`
}

// NetworkResult answers network.create.
type NetworkResult struct {
	Network string `json:"network"`
}

// VolumeResult answers volume.create.
type VolumeResult struct {
	Volume string `json:"volume"`
}

// DecodeNetworkCreate reads a network.create body.
func DecodeNetworkCreate(r io.Reader) (NetworkCreateRequest, error) {
	v, err := decode[NetworkCreateRequest](r, MaxNetworkBody)
	if err == nil && (v.Network == "" || v.Driver == "" || v.ConfirmNonce == "" || len(v.ConfirmNonce) > maxConfirm) {
		err = &Error{Code: CodeBadRequest}
	}
	return v, err
}

// DecodeVolumeCreate reads a volume.create body.
func DecodeVolumeCreate(r io.Reader) (VolumeCreateRequest, error) {
	v, err := decode[VolumeCreateRequest](r, MaxVolumeBody)
	if err == nil && (v.Volume == "" || v.ConfirmNonce == "" || len(v.ConfirmNonce) > maxConfirm) {
		err = &Error{Code: CodeBadRequest}
	}
	return v, err
}

func invalid(reason string) *Error { return &Error{Code: CodeInvalidInput, Reason: reason} }

// parents are the physical, bond, bridge and VLAN interfaces a macvlan network
// can use, without the bridges of Docker.
func (s *Service) parents() []string {
	out := []string{}
	entries, err := os.ReadDir(s.sysNet)
	if err != nil {
		s.log.Warn("compose: interfaces not readable", "error", err)
		return out
	}
	for _, e := range entries {
		name := e.Name()
		if !ValidInterface(name) || reDockerBridge.MatchString(name) || len(out) >= maxParents {
			continue
		}
		has := func(file string) bool {
			_, err := os.Stat(filepath.Join(s.sysNet, name, file))
			return err == nil
		}
		uevent, err := os.ReadFile(filepath.Join(s.sysNet, name, "uevent"))
		vlan := err == nil && slices.Contains(strings.Split(string(uevent), "\n"), "DEVTYPE=vlan")
		if has("device") || has("bonding") || has("bridge") || vlan {
			out = append(out, name)
		}
	}
	return out
}

// lanAddress excludes the ranges no LAN uses.
func lanAddress(a netip.Addr) bool {
	return a.Is4() && !a.IsLoopback() && !a.IsMulticast() && !a.IsLinkLocalUnicast() && !a.IsUnspecified()
}

// macvlanPool validates the addresses of a macvlan network.
func macvlanPool(in NetworkCreateRequest) (dockeredit.NetworkCreatePool, netip.Prefix, error) {
	var none dockeredit.NetworkCreatePool
	subnet, err := netip.ParsePrefix(in.Subnet)
	if err != nil || !lanAddress(subnet.Addr()) || subnet != subnet.Masked() || subnet.Bits() < 8 || subnet.Bits() > 30 {
		return none, subnet, invalid(ReasonSubnet)
	}
	gateway, err := netip.ParseAddr(in.Gateway)
	// Neither the network nor the broadcast address.
	if err != nil || !subnet.Contains(gateway) || gateway == subnet.Addr() || !subnet.Contains(gateway.Next()) {
		return none, subnet, invalid(ReasonGateway)
	}
	pool := dockeredit.NetworkCreatePool{Subnet: subnet.String(), Gateway: gateway.String()}
	if in.IPRange != "" {
		r, err := netip.ParsePrefix(in.IPRange)
		if err != nil || r != r.Masked() || r.Bits() < subnet.Bits() || !subnet.Contains(r.Addr()) {
			return none, subnet, invalid(ReasonIPRange)
		}
		pool.IPRange = r.String()
	}
	return pool, subnet, nil
}

// confirmedCheck returns the check the nonce was issued for, without using the
// nonce up.
func (s *Service) confirmedCheck(actor string, grantHash [sha256.Size]byte, name, nonce string) (*checked, error) {
	plan, err := s.nonces.Peek(nonce, actor, grantHash, kindCheck, name, s.now())
	if err != nil {
		return nil, fail(CodeDenied, "", err)
	}
	bound, ok := plan.Compose.(*checked)
	if !ok {
		return nil, fail(CodeInternal, "", errors.New("nonce without check"))
	}
	return bound, nil
}

// changing opens a change of Docker: the admin, the rate and the job lock.
func (s *Service) changing(actor, name string, ev *AuditEvent) (release func(), err error) {
	if !ValidName(name) {
		return nil, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	if _, err := s.account(actor, CodeFileReadonly); err != nil {
		return nil, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return nil, err
	}
	release, ok := s.lock()
	if !ok {
		return nil, &Error{Code: CodeBusy, RetryAfter: 5}
	}
	return release, nil
}

// NetworkCreate creates one external network the confirmed check missed.
func (s *Service) NetworkCreate(ctx context.Context, actor string, grantHash [sha256.Size]byte, name string,
	in NetworkCreateRequest, ev *AuditEvent) (NetworkResult, error) {
	var none NetworkResult
	release, err := s.changing(actor, name, ev)
	if err != nil {
		return none, err
	}
	defer release()
	bound, err := s.confirmedCheck(actor, grantHash, name, in.ConfirmNonce)
	if err != nil {
		return none, err
	}
	n := in.Network
	if !slices.Contains(bound.MissingNetworks, n) || !ValidNetworkName(n) ||
		n == "bridge" || n == "host" || n == "none" || n == "default" {
		return none, invalid(ReasonName)
	}
	body := &dockeredit.ExternalNetworkBody{Name: n, Driver: in.Driver}
	var subnet netip.Prefix
	switch in.Driver {
	case DriverBridge:
		if in.Parent != "" || in.Subnet != "" || in.Gateway != "" || in.IPRange != "" {
			return none, invalid(ReasonDriver)
		}
	case DriverMacvlan:
		if !slices.Contains(s.parents(), in.Parent) {
			return none, invalid(ReasonParent)
		}
		body.Parent = in.Parent
		if body.Pool, subnet, err = macvlanPool(in); err != nil {
			return none, err
		}
		ev.Parent, ev.Subnet = in.Parent, body.Pool.Subnet
		ev.Gateway, ev.IPRange = body.Pool.Gateway, body.Pool.IPRange
	default:
		return none, invalid(ReasonDriver)
	}
	ev.Driver = in.Driver

	ctx, cancel := context.WithTimeout(ctx, engineTimeout*5)
	defer cancel()
	all, err := s.engine.NetworkList(ctx)
	if err != nil {
		return none, dockerError(err)
	}
	for _, other := range all {
		if other.Name == n {
			return none, fail(CodeConflict, ReasonExists, nil)
		}
		if !subnet.IsValid() {
			continue
		}
		for _, pool := range other.IPAM.Config {
			if p, err := netip.ParsePrefix(pool.Subnet); err == nil && p.Overlaps(subnet) {
				return none, invalid(ReasonOverlap)
			}
		}
	}
	// Recorded also if Docker fails: it may have been made.
	ev.Networks = []string{n}
	if err := s.engine.ExternalNetworkCreate(ctx, body); err != nil {
		return none, dockerError(err)
	}
	return NetworkResult{Network: n}, nil
}

// VolumeCreate creates one external volume the confirmed check missed, with the
// driver local and without options.
func (s *Service) VolumeCreate(ctx context.Context, actor string, grantHash [sha256.Size]byte, name string,
	in VolumeCreateRequest, ev *AuditEvent) (VolumeResult, error) {
	var none VolumeResult
	release, err := s.changing(actor, name, ev)
	if err != nil {
		return none, err
	}
	defer release()
	bound, err := s.confirmedCheck(actor, grantHash, name, in.ConfirmNonce)
	if err != nil {
		return none, err
	}
	n := in.Volume
	if !slices.Contains(bound.MissingVolumes, n) || !ValidVolumeName(n) {
		return none, invalid(ReasonName)
	}
	ctx, cancel := context.WithTimeout(ctx, engineTimeout*5)
	defer cancel()
	switch v, err := s.volume(ctx, n); {
	case err != nil:
		return none, dockerError(err)
	case v != nil:
		return none, fail(CodeConflict, ReasonExists, nil)
	}
	ev.Volumes = []string{n}
	if _, err := s.engine.VolumeCreate(ctx, &dockeredit.VolumeCreateBody{Name: n, Driver: "local",
		Labels: map[string]string{}}); err != nil {
		return none, dockerError(err)
	}
	return VolumeResult{Volume: n}, nil
}
