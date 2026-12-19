package dockeredit

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Kinds of a plan, a job and its baseline (container-create spec §4.3).
const (
	KindEdit   = "edit"
	KindCreate = "create"
	// KindUpdate is the image update of one container
	// (container-update spec §8): the unchanged spec against a new image.
	KindUpdate = "update"
)

// baseline is what a spec is checked against (container-create spec §4.2).
// Only the helper builds it: edit from the loaded container, create empty.
// No field of a client request ever flows into it.
//
// The forbidden checks ([checkFields], [checkNameInUse], [checkPortsInUse],
// the mount, device and network checks) never receive a baseline. It reaches
// only [exempt], [removedLabels], the diff and no_changes.
type baseline struct {
	Kind string
	// ContainerID is the full ID of the existing container ("" for create).
	ContainerID string
	// Spec is the normalised spec of the existing container (nil for create).
	Spec *EditSpec
	// OldLabels are the labels of the existing container (nil for create).
	OldLabels map[string]string
	// DockerRootDir comes from GET /info.
	DockerRootDir string
	// ImageOverride is the image ID the spec's reference stands for although
	// the tag does not name it yet (update only, container-update spec §7.1).
	ImageOverride string
}

// hostState is everything the forbidden checks may know about the host
// besides the spec and the policy. It never carries a baseline field.
type hostState struct {
	NumCPU     int
	Containers []ContainerSummary // GET /containers/json?all=true
	HostPorts  PortSet            // listening on the host (/proc/net)
	Reserved   PortSet            // -reserved-ports, always includes 22/tcp
}

// finding is a [Violation] plus the facts [exempt] needs to decide whether a
// baseline exception applies. Only exempt reads the extra fields.
type finding struct {
	Violation
	// value is the new value of a label finding.
	value string
	// removed marks a protected label of the existing container that the
	// new spec drops; such a finding is never exempt (L-2).
	removed bool
	// holders maps the IDs of the containers that carry the name
	// (name_in_use) or publish the host port (port_in_use) to whether they
	// are running.
	holders map[string]bool
	// reserved marks a port_in_use finding for a reserved port (C1).
	reserved bool
}

// exempt is the subtractive baseline filter of container-create spec §4.2
// (M-3). It returns the violations of fs without exactly these findings:
//
//   - label_reserved and label_privileged at labels.<key>, if the baseline
//     has the key with a byte-equal value (never a removed label);
//   - port_in_use, if the port is not reserved, the baseline container
//     publishes it itself and no other running container does (M2, C1);
//   - name_in_use, if the baseline container is the only carrier.
//
// Every other finding passes unchanged. With an empty baseline (create)
// nothing is removed.
func exempt(b *baseline, fs []finding) []Violation {
	var out []Violation
	for _, f := range fs {
		if !exemptOne(b, f) {
			out = append(out, f.Violation)
		}
	}
	return out
}

func exemptOne(b *baseline, f finding) bool {
	switch f.Code {
	case CodeLabelReserved, CodeLabelPrivileged:
		key, ok := strings.CutPrefix(f.Path, "labels.")
		if !ok || f.removed {
			return false
		}
		old, had := b.OldLabels[key]
		return had && old == f.value
	case CodePortInUse:
		if f.reserved || b.ContainerID == "" {
			return false
		}
		if _, own := f.holders[b.ContainerID]; !own {
			return false
		}
		for id, running := range f.holders {
			if id != b.ContainerID && running {
				return false
			}
		}
		return true
	case CodeNameInUse:
		_, own := f.holders[b.ContainerID]
		return b.ContainerID != "" && own && len(f.holders) == 1
	}
	return false
}

// removedLabels returns a finding for every protected label of old that
// labels no longer has (L-2). It only adds findings: removing a protected
// label changes the container as much as adding it (e.g. dropping
// traefik.enable=false exposes a router). With an empty baseline it returns
// nothing. Sorted so the result is deterministic.
func removedLabels(old, labels map[string]string, pol *Policy) []finding {
	var out []finding
	for _, k := range slices.Sorted(maps.Keys(old)) {
		if _, kept := labels[k]; kept { // exact key: Docker label keys are case-sensitive
			continue
		}
		out = append(out, protectedLabel(k, old[k], true, pol)...)
	}
	return out
}

// checkNameInUse returns name_in_use if any container, running or not and
// backups included, carries the name of spec. Forbidden check (§4.2).
func checkNameInUse(spec *EditSpec, _ *Policy, h hostState) []finding {
	holders := map[string]bool{}
	for _, c := range h.Containers {
		if slices.Contains(c.Names, "/"+spec.Name) {
			holders[c.ID] = c.State == "running"
		}
	}
	if len(holders) == 0 {
		return nil
	}
	return []finding{{Violation: violation(CodeNameInUse, "name"), holders: holders}}
}

// checkPortsInUse returns port_in_use for every fixed host port of spec that
// is reserved, listened on by the host or published by any running
// container. There is no exception for an own container here; that is the
// job of [exempt]. Forbidden check (§4.2).
//
// SCTP host listeners are not detected, see [CheckPorts].
func checkPortsInUse(spec *EditSpec, _ *Policy, h hostState) []finding {
	var out []finding
	for _, p := range spec.Ports {
		if p.HostPort < 1 || p.HostPort > 65535 {
			continue
		}
		k := PortKey{uint16(p.HostPort), p.Protocol}
		holders := map[string]bool{}
		running := false
		for _, c := range h.Containers {
			for _, cp := range c.Ports {
				if cp.PublicPort == int(k.Port) && cp.Type == k.Proto && validProto(cp.Type) {
					holders[c.ID] = c.State == "running"
					running = running || c.State == "running"
				}
			}
		}
		reserved := h.Reserved.Has(k)
		if reserved || running || h.HostPorts.Has(k) {
			out = append(out, finding{
				Violation: violation(CodePortInUse, fmt.Sprintf("ports[%d/%s]", p.ContainerPort, p.Protocol)),
				holders:   holders, reserved: reserved,
			})
		}
	}
	return out
}
