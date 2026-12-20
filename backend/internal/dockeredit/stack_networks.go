package dockeredit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	composeNetworkLabel = "com.docker.compose.network"
	bridgeNameOption    = "com.docker.network.bridge.name"
)

// Finding codes of the network plan (stack spec §4.4, ST-20).
const (
	CodeNetworkExternalMissing = "network_external_missing"
	// CodeNetworkExternalCreate is a notice of validate, not a rejection: the
	// deployment creates this external network (stack env folders spec §7).
	CodeNetworkExternalCreate = "network_external_create"
	CodeNetworkDriver         = "network_driver_unsupported"
	CodeNetworkNameConflict   = "network_name_conflict"
	CodeNetworkConfigChanged  = "network_config_changed"
	CodeNetworkSubnetOverlap  = "network_subnet_overlap"
	CodeNetworkHostOverlap    = "network_subnet_host_overlap"
	CodeNetworkNotPrivate     = "network_subnet_not_private"
	CodeNetworkIPv6Subnet     = "network_ipv6_requires_subnet"
)

// reNetworkIDLike matches names Docker could take for a network ID.
var reNetworkIDLike = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// stackPrivateNetworks are the only address ranges a project network may use
// (ST-20 rules 2 and 3), together with the permitted prefix lengths.
var stackPrivateNetworks = [...]struct {
	prefix           netip.Prefix
	minBits, maxBits int
}{
	{netip.MustParsePrefix("10.0.0.0/8"), 16, 29},
	{netip.MustParsePrefix("172.16.0.0/12"), 16, 29},
	{netip.MustParsePrefix("192.168.0.0/16"), 16, 29},
	{netip.MustParsePrefix("fc00::/7"), 48, 64},
}

// stackSubnetCode returns "" for a subnet that ST-20 rules 1-3 permit, else
// the finding code. The parser applies the same rules; this is the second
// layer in the helper and also covers subnets read back from Docker.
func stackSubnetCode(p netip.Prefix) string {
	if !p.IsValid() || p != p.Masked() || p.Addr().Is4In6() || p.Addr().Zone() != "" {
		return CodeInvalidValue
	}
	for _, r := range stackPrivateNetworks {
		if p.Bits() >= r.prefix.Bits() && r.prefix.Contains(p.Addr()) {
			if p.Bits() < r.minBits || p.Bits() > r.maxBits {
				return CodeInvalidValue
			}
			return ""
		}
	}
	return CodeNetworkNotPrivate
}

// stackHostNet reads host addresses and routes for ST-20 rules 5 and 9.
// bridges maps Docker bridge interface names to the IPAM pools Docker
// already reports, so their routes are checked by rule 6 instead.
type stackHostNet interface {
	stackNetworksByBridge(ctx context.Context, bridges map[string][]netip.Prefix) (stackHostNetworks, error)
}

// stackNetworkPlan is one network a stack uses. Every field except ID of a
// network still to be created is read from Docker or derived from the
// validated definition; all of them enter the plan digest (SA-11).
type stackNetworkPlan struct {
	Key        string            `json:"key"`
	Name       string            `json:"name"`
	ID         string            `json:"id"`
	Project    bool              `json:"project"`
	Create     bool              `json:"create"`
	Driver     string            `json:"driver"`
	Scope      string            `json:"scope"`
	Attachable bool              `json:"attachable"`
	Internal   bool              `json:"internal"`
	EnableIPv6 bool              `json:"enableIPv6"`
	Pools      []IPAMPool        `json:"pools"`
	Labels     map[string]string `json:"labels"`
}

// subnets returns the sorted, parsable subnets of the plan.
func (n *stackNetworkPlan) subnets() []netip.Prefix {
	var out []netip.Prefix
	for _, pool := range n.Pools {
		if p, err := netip.ParsePrefix(pool.Subnet); err == nil {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, comparePrefix)
	return out
}

func comparePrefix(a, b netip.Prefix) int {
	if c := a.Addr().Compare(b.Addr()); c != 0 {
		return c
	}
	return a.Bits() - b.Bits()
}

// stackNetworkResult is the outcome of the network plan.
type stackNetworkResult struct {
	plans    []stackNetworkPlan // sorted by key
	hostHash string
	findings []StackFinding
}

// stackSubnetPools are the parsed IPAM subnets of one Docker network.
type stackSubnetPools struct {
	id    string
	pools []netip.Prefix
}

// stackSubnetState is a fresh read of every Docker subnet and the host
// prefixes for ST-20 rules 5 and 6. The job reads it again right before each
// network create and after it (§11.3 step 1, SA-1.2).
type stackSubnetState struct {
	docker []stackSubnetPools
	host   stackHostNetworks
}

// all returns every Docker subnet except those of the network except.
func (st *stackSubnetState) all(except string) []netip.Prefix {
	var out []netip.Prefix
	for _, n := range st.docker {
		if except == "" || n.id != except {
			out = append(out, n.pools...)
		}
	}
	return out
}

// readStackSubnets lists all networks (GET /networks) and the host
// addresses and routes. Routes of Docker's own bridges are left to rule 6.
func (s *Service) readStackSubnets(ctx context.Context) (*stackSubnetState, error) {
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return nil, editErr(ErrCodeDockerUnavailable, errors.New("engine without stack catalogue"))
	}
	reader, ok := s.Host.(stackHostNet)
	if !ok {
		return nil, editErr(ErrCodeStackUnsupported, errors.New("host network reader missing"))
	}
	all, err := engine.NetworkList(ctx)
	if err != nil {
		return nil, editErr(ErrCodeDockerUnavailable, err)
	}
	state := &stackSubnetState{}
	bridges := make(map[string][]netip.Prefix)
	for _, n := range all {
		var pools []netip.Prefix
		for _, pool := range n.IPAM.Config {
			if pool.Subnet == "" {
				continue
			}
			p, err := netip.ParsePrefix(pool.Subnet)
			if err != nil {
				// An unknown subnet could hide an overlap (fail closed).
				return nil, editErr(ErrCodeStackUnsupported, fmt.Errorf("network %q: unparsable subnet", n.ID))
			}
			pools = append(pools, p.Masked())
		}
		state.docker = append(state.docker, stackSubnetPools{id: n.ID, pools: pools})
		if n.Driver != "bridge" {
			continue
		}
		name := n.Options[bridgeNameOption]
		if name == "" && reHex64.MatchString(n.ID) {
			name = "br-" + n.ID[:12]
		}
		if name != "" {
			bridges[name] = append(bridges[name], pools...)
		}
	}
	host, err := reader.stackNetworksByBridge(ctx, bridges)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, editErr(ErrCodeStackUnsupported, err)
	}
	state.host = host
	return state, nil
}

// planStackNetworks applies stack spec §4.4 and ST-20 rules 1-7 and 9 to the
// declared networks without modifying Docker. Findings are content problems
// (stack_invalid); an error means the state could not be read.
func (s *Service) planStackNetworks(ctx context.Context, def *StackDefinition, adoptedIDs map[string]string) (*stackNetworkResult, error) {
	state, err := s.readStackSubnets(ctx)
	if err != nil {
		return nil, err
	}
	host, docker := state.host, state.all("")
	res := &stackNetworkResult{hostHash: hex.EncodeToString(host.hash[:])}
	pol := policyOrNone(s.Policy)
	names := make(map[string]string, len(def.Networks))
	for _, key := range slices.Sorted(maps.Keys(def.Networks)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Two keys for one engine network would make the plan ambiguous,
		// e.g. default and an external network named <stack>_default.
		name := def.Networks[key].Name
		if _, dup := names[name]; dup {
			res.findings = append(res.findings, StackFinding{Code: CodeNetworkNameConflict, Path: stackResourcePath("networks", key)})
			continue
		}
		names[name] = key
		plan, findings, err := s.planStackNetwork(ctx, def.Name, key, def.Networks[key], pol, adoptedIDs[name])
		if err != nil {
			return nil, err
		}
		res.findings = append(res.findings, findings...)
		if plan != nil {
			res.plans = append(res.plans, *plan)
		}
	}
	// ST-20 rules 5-7 for networks this plan creates. Existing networks
	// were checked when they were created and take part in rule 7 only.
	for i := range res.plans {
		n := &res.plans[i]
		if !n.Create {
			continue
		}
		path := stackResourcePath("networks", n.Key)
		for _, subnet := range n.subnets() {
			if code := stackSubnetCode(subnet); code != "" {
				res.findings = append(res.findings, StackFinding{Code: code, Path: path})
				continue
			}
			if host.overlaps(subnet) {
				res.findings = append(res.findings, StackFinding{Code: CodeNetworkHostOverlap, Path: path})
			}
			if slices.ContainsFunc(docker, subnet.Overlaps) {
				res.findings = append(res.findings, StackFinding{Code: CodeNetworkSubnetOverlap, Path: path})
			}
			for j := range res.plans {
				other := &res.plans[j]
				if j != i && other.Project && slices.ContainsFunc(other.subnets(), subnet.Overlaps) {
					res.findings = append(res.findings, StackFinding{Code: CodeNetworkSubnetOverlap, Path: path})
					break
				}
			}
		}
	}
	return res, nil
}

// planStackNetwork plans one declared network.
func (s *Service) planStackNetwork(ctx context.Context, stack, key string, n StackNetwork, pol *Policy, adoptedID string) (*stackNetworkPlan, []StackFinding, error) {
	path := stackResourcePath("networks", key)
	invalid := func(code string) (*stackNetworkPlan, []StackFinding, error) {
		return nil, []StackFinding{{Code: code, Path: path}}, nil
	}
	if !reStackResourceKey.MatchString(key) {
		return invalid("network_key_invalid")
	}
	if !reNetworkName.MatchString(n.Name) || (!n.External && n.Name != stack+"_"+key) {
		return invalid(CodeInvalidValue)
	}
	if n.External {
		if n.Driver != "" && n.Driver != "bridge" || n.Internal || n.EnableIPv6 || len(n.IPAM) != 0 || len(n.Labels) != 0 {
			return invalid("key_unsupported")
		}
	} else {
		if n.Driver != "" && n.Driver != "bridge" {
			return invalid(CodeNetworkDriver)
		}
		v := &validator{}
		v.labels(n.Labels, pol)
		if vs := exempt(&baseline{}, v.out); len(vs) != 0 {
			var out []StackFinding
			for _, violation := range vs {
				out = append(out, StackFinding{Code: violation.Code, Path: path + "." + stackLabelsPath(n.Labels, violation.Path)})
			}
			return nil, out, nil
		}
	}
	info, err := s.inspectStackNetwork(ctx, n.Name)
	if errors.Is(err, ErrNotFound) {
		if adoptedID != "" {
			return invalid(CodeNetworkNameConflict)
		}
		if !n.External {
			return newStackNetworkPlan(stack, key, n)
		}
		creatable, err := s.externalNetworkCreatable(stack, n.Name)
		if err != nil {
			return nil, nil, err
		}
		if !creatable {
			return invalid(CodeNetworkExternalMissing)
		}
		return newExternalNetworkPlan(key, n), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	dockpit, hasDockpit := info.Labels[dockpitStackLabel]
	imported := adoptedID != "" && info.ID == adoptedID && !hasDockpit
	if adoptedID != "" && !imported {
		return invalid(CodeNetworkNameConflict)
	}
	plan := &stackNetworkPlan{
		Key: key, Name: n.Name, ID: info.ID, Project: !n.External, Driver: info.Driver, Scope: info.Scope,
		Attachable: info.Attachable, Internal: info.Internal, EnableIPv6: info.EnableIPv6,
		Pools: sortedPools(info.IPAM.Config), Labels: maps.Clone(info.Labels),
	}
	if n.External {
		if !NetworkEditable(info.Name, info.ID, info.Driver, info.Scope, info.Attachable) {
			return invalid(CodeNetworkUnsupported)
		}
		return plan, nil, nil
	}
	if info.Labels[composeProjectLabel] != stack || info.Labels[composeNetworkLabel] != key ||
		(!imported && dockpit != stack) || hasSwarmLabel(info.Labels) || !reHex64.MatchString(info.ID) {
		return invalid(CodeNetworkNameConflict)
	}
	if info.Driver != "bridge" || info.Scope != "local" || info.Internal != n.Internal || info.EnableIPv6 != n.EnableIPv6 ||
		info.IPAM.Driver != "" && info.IPAM.Driver != "default" || !maps.Equal(userLabels(info.Labels), userLabels(n.Labels)) ||
		len(info.Options) != 0 && !onlyBridgeName(info.Options) || !sameStackSubnets(n.IPAM, plan.subnets()) {
		return invalid(CodeNetworkConfigChanged)
	}
	for _, subnet := range plan.subnets() {
		if code := stackSubnetCode(subnet); code != "" {
			return invalid(code)
		}
	}
	return plan, nil, nil
}

// externalNetworkCreatable reports whether apply may create the missing
// external network name (EF-16). Refused are Docker's predefined names, names
// that could be a network ID (Docker resolves ID prefixes) and names in the
// project namespace of a stack. It takes no lock: the apply check holds
// stacks.mu.
func (s *Service) externalNetworkCreatable(stack, name string) (bool, error) {
	switch {
	case name == "bridge" || name == "host" || name == "none" || name == "default":
		return false, nil
	case reNetworkIDLike.MatchString(name), strings.HasPrefix(name, stack+"_"):
		return false, nil
	case s.stacks == nil:
		return true, nil
	}
	entries, err := stackEntries(s.stacks.root)
	if err != nil {
		return false, editErr(ErrCodeStackStorage, err)
	}
	return !slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		return e.IsDir() && ValidStackName(e.Name()) && strings.HasPrefix(name, e.Name()+"_")
	}), nil
}

// newExternalNetworkPlan describes a missing external network that apply
// creates: a plain IPv4 bridge with a subnet from Docker's pool. It belongs
// to no stack, so it has neither Compose nor stack labels (EF-17).
func newExternalNetworkPlan(key string, n StackNetwork) *stackNetworkPlan {
	return &stackNetworkPlan{
		Key: key, Name: n.Name, Create: true, Driver: "bridge", Scope: "local",
		Pools: []IPAMPool{}, Labels: map[string]string{},
	}
}

// external reports whether apply creates this network outside the project.
func (n *stackNetworkPlan) external() bool { return n.Create && !n.Project }

// newStackNetworkPlan describes a project network that apply creates.
func newStackNetworkPlan(stack, key string, n StackNetwork) (*stackNetworkPlan, []StackFinding, error) {
	path := stackResourcePath("networks", key)
	plan := &stackNetworkPlan{
		Key: key, Name: n.Name, Project: true, Create: true, Driver: "bridge", Scope: "local",
		Internal: n.Internal, EnableIPv6: n.EnableIPv6, Pools: []IPAMPool{},
		Labels: make(map[string]string, len(n.Labels)+3),
	}
	maps.Copy(plan.Labels, n.Labels)
	plan.Labels[composeProjectLabel] = stack
	plan.Labels[composeNetworkLabel] = key
	plan.Labels[dockpitStackLabel] = stack
	var findings []StackFinding
	families := map[bool]bool{}
	for _, c := range n.IPAM {
		if code := stackSubnetCode(c.Subnet); code != "" {
			findings = append(findings, StackFinding{Code: code, Path: path})
			continue
		}
		if families[c.Subnet.Addr().Is4()] {
			findings = append(findings, StackFinding{Code: CodeInvalidValue, Path: path})
			continue
		}
		families[c.Subnet.Addr().Is4()] = true
		pool := IPAMPool{Subnet: c.Subnet.String()}
		if c.Gateway.IsValid() {
			if !validStackGateway(c.Subnet, c.Gateway) {
				findings = append(findings, StackFinding{Code: CodeInvalidValue, Path: path})
				continue
			}
			pool.Gateway = c.Gateway.String()
		}
		if c.IPRange.IsValid() {
			if c.IPRange != c.IPRange.Masked() || c.IPRange.Bits() < c.Subnet.Bits() || !c.Subnet.Contains(c.IPRange.Addr()) {
				findings = append(findings, StackFinding{Code: CodeInvalidValue, Path: path})
				continue
			}
			pool.IPRange = c.IPRange.String()
		}
		plan.Pools = append(plan.Pools, pool)
	}
	if n.EnableIPv6 && !families[false] {
		findings = append(findings, StackFinding{Code: CodeNetworkIPv6Subnet, Path: path})
	}
	if len(findings) != 0 {
		return nil, findings, nil
	}
	plan.Pools = sortedPools(plan.Pools)
	return plan, nil, nil
}

// validStackGateway reports whether gw is a host address of subnet: inside
// it, not the network address and, for IPv4, not the broadcast address.
func validStackGateway(subnet netip.Prefix, gw netip.Addr) bool {
	if !subnet.Contains(gw) || gw == subnet.Addr() {
		return false
	}
	if gw.Is4() && subnet.Bits() < 32 {
		last := subnet.Addr().As4()
		hostBits := 32 - subnet.Bits()
		for i := 3; i >= 0 && hostBits > 0; i-- {
			n := min(hostBits, 8)
			last[i] |= byte(1<<n - 1)
			hostBits -= n
		}
		return gw != netip.AddrFrom4(last)
	}
	return true
}

func (s *Service) inspectStackNetwork(ctx context.Context, name string) (*StackNetworkInfo, error) {
	raw, err := s.Engine.NetworkInspect(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if err != nil {
		return nil, editErr(ErrCodeDockerUnavailable, err)
	}
	info, err := parseStackNetwork(raw)
	if err != nil || info.Name != name {
		return nil, editErr(ErrCodeDockerUnavailable, errors.New("network inspect returned another network"))
	}
	return info, nil
}

func parseStackNetwork(raw []byte) (*StackNetworkInfo, error) {
	if len(raw) > maxNetworkInspect || !utf8.Valid(raw) {
		return nil, fmt.Errorf("%w: network inspect too large or not utf-8", ErrInspect)
	}
	var info StackNetworkInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, fmt.Errorf("%w: network: %w", ErrInspect, err)
	}
	return &info, nil
}

// userLabels returns the labels without reserved keys. System labels set by
// the planner or a job (com.docker.*, io.dockpit.*) never come from the YAML.
func userLabels(labels map[string]string) map[string]string {
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		if !reservedLabelKey(k) {
			out[k] = v
		}
	}
	return out
}

func onlyBridgeName(options map[string]string) bool {
	_, ok := options[bridgeNameOption]
	return ok && len(options) == 1
}

// sameStackSubnets compares the declared subnets with an existing network.
// Without ipam the subnet was assigned by Docker and is accepted as is.
func sameStackSubnets(declared []StackIPAM, existing []netip.Prefix) bool {
	if len(declared) == 0 {
		return true
	}
	want := make([]netip.Prefix, 0, len(declared))
	for _, c := range declared {
		want = append(want, c.Subnet)
	}
	slices.SortFunc(want, comparePrefix)
	return slices.Equal(want, existing)
}

func sortedPools(pools []IPAMPool) []IPAMPool {
	out := slices.Clone(pools)
	for i := range out {
		out[i].AuxiliaryAddresses = nil
	}
	slices.SortFunc(out, func(a, b IPAMPool) int { return strings.Compare(a.Subnet, b.Subnet) })
	if out == nil {
		out = []IPAMPool{}
	}
	return out
}

// checkPlannedNetworks is checkNetworks for a stack service (§9.2): only
// networks of the plan may be attached, and static addresses follow the
// same rules against the planned subnets. IDs of networks that apply still
// has to create stay empty.
func checkPlannedNetworks(spec *EditSpec, sc *specContext) ([]Violation, map[string]string) {
	ids := map[string]string{}
	if spec.Network.Mode != "custom" {
		return nil, ids
	}
	var out []Violation
	for _, a := range spec.Network.Networks {
		n, ok := sc.networks[a.Name]
		if !ok {
			out = append(out, violation(CodeNetworkUnsupported, "network.networks["+a.Name+"]"))
			continue
		}
		id := n.ID
		if n.Create {
			// Placeholder so the shared attachment check accepts the
			// user-defined bridge that apply will create.
			sum := sha256.Sum256([]byte(n.Name))
			id = hex.EncodeToString(sum[:])
		}
		info := &NetworkInfo{ID: id, Name: n.Name, Driver: n.Driver, Scope: n.Scope, Attachable: n.Attachable, IPAM: n.Pools}
		out = append(out, CheckNetworkAttachment(a, info, sc.addrs)...)
		ids[a.Name] = n.ID
	}
	return out, ids
}
