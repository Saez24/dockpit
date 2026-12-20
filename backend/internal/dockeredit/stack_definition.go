package dockeredit

import (
	"context"
	"net/netip"
)

// StackDefinition is a parsed Compose subset without engine state or system
// labels. It is produced only by the helper's stack parser (package stackspec)
// and planned here, so dockeredit never links the YAML decoder.
type StackDefinition struct {
	Name     string
	Services map[string]StackService
	Networks map[string]StackNetwork
	Volumes  map[string]StackVolume
	// Order lists the services so that every dependency precedes its users.
	Order            []string
	SelectedProfiles []string
	InactiveServices []string
	// Unresolved marks a structural definition: an env_file is not read yet
	// or a bind source is still relative. checkStack refuses it (EF-6b), so
	// nothing is deployed without the env values. External networks and
	// volumes are complete either way.
	Unresolved bool
}

// StackEnvRef is one env_file entry of the long form with format raw, as
// written. Path, Line and Column locate the entry in the draft.
type StackEnvRef struct {
	File         string
	Required     bool
	Path         string
	Line, Column int
}

// StackRelativeBind is a bind mount whose source is relative to the project
// directory. Target names the mount in the service spec.
type StackRelativeBind struct {
	Target       string
	Path         string
	Line, Column int
}

// StackService is the translated container configuration and its dependency
// rules. The generated service alias is added by the planner only for
// project-owned networks (SA-15). Explicit aliases are already in Spec.
type StackService struct {
	Spec      EditSpec
	DependsOn map[string]string
	Profiles  []string
	// EnvFiles and RelativeBinds are what [StackDefinition.Unresolved]
	// stands for. They stay after resolution: EnvFiles decides which values
	// a preview hides.
	EnvFiles      []StackEnvRef
	RelativeBinds []StackRelativeBind
}

// StackNetwork describes a project network or a reference to an existing
// network. Name is the engine name: <stack>_<key> or the external name.
type StackNetwork struct {
	Name       string
	Driver     string
	External   bool
	Internal   bool
	EnableIPv6 bool
	IPAM       []StackIPAM
	Labels     map[string]string
}

// StackIPAM describes one explicitly configured address family.
type StackIPAM struct {
	Subnet  netip.Prefix
	Gateway netip.Addr
	IPRange netip.Prefix
}

// StackVolume describes a local project volume or a reference to an existing
// volume. Name is the engine name: <stack>_<key> or the external name.
type StackVolume struct {
	Name     string
	Driver   string
	External bool
	Labels   map[string]string
}

// StackParser parses a draft under the helper-wide parse slots (ST-26). ok is
// false when no slot became free in time; the caller answers rate_limited. A
// nil definition comes with at least one blocking finding.
type StackParser func(ctx context.Context, raw []byte, name string) (def *StackDefinition, findings []StackFinding, ok bool)
