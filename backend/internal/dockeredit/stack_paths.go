package dockeredit

import (
	"maps"
	"slices"
	"strconv"
	"strings"
)

// maxStackPathSegment is the longest key segment a stack finding path may
// carry (stack spec ST-27). Longer keys appear as [#n].
const maxStackPathSegment = 64

// stackServicePath maps a violation path of the shared validator to the
// form ST-27 requires in stack findings: a key segment taken from spec
// (label key, env name, network, mount target, device, capability, extra
// host, ulimit) longer than 64 characters is replaced by [#n], its position
// in spec. A path whose key cannot be found is cut to its fixed root, so a
// value never passes unchecked. The single-container paths keep the
// validator's paths unchanged (D3 review F9).
func stackServicePath(spec *EditSpec, p string) string {
	if strings.HasPrefix(p, "labels.") {
		return stackLabelsPath(spec.Labels, p)
	}
	if rest, ok := strings.CutPrefix(p, "env."); ok {
		for i, e := range spec.Env {
			if rest == e.Name {
				return stackKeySegment("env", ".", e.Name, i, "")
			}
		}
		return "env"
	}
	for _, list := range []struct {
		root string
		keys func() []string
	}{
		{"network.networks", func() []string {
			return collect(spec.Network.Networks, func(a NetworkAttachment) string { return a.Name })
		}},
		{"mounts", func() []string { return collect(spec.Mounts, func(m Mount) string { return m.Target }) }},
		{"devices", func() []string { return collect(spec.Devices, func(d Device) string { return d.Path }) }},
		{"capAdd", func() []string { return collect(spec.CapAdd, NormalizeCap) }},
		{"capDrop", func() []string { return collect(spec.CapDrop, NormalizeCap) }},
		{"extraHosts", func() []string { return collect(spec.ExtraHosts, func(h ExtraHost) string { return h.Host }) }},
		{"ulimits", func() []string { return collect(spec.Ulimits, func(u Ulimit) string { return u.Name }) }},
	} {
		rest, ok := strings.CutPrefix(p, list.root+"[")
		if !ok {
			continue
		}
		for i, key := range list.keys() {
			if suffix, ok := strings.CutPrefix(rest, key+"]"); ok {
				return stackKeySegment(list.root, "", "["+key+"]", i, suffix)
			}
		}
		return list.root
	}
	return capStackPathSegments(p)
}

// stackLabelsPath maps "labels.<key>" for the labels of a service, volume or
// network. Labels have no order of their own; n is the position of the key
// in sorted order, the order the validator reports them in.
func stackLabelsPath(labels map[string]string, p string) string {
	rest, ok := strings.CutPrefix(p, "labels.")
	if !ok {
		return capStackPathSegments(p)
	}
	for i, k := range slices.Sorted(maps.Keys(labels)) {
		if k == rest {
			return stackKeySegment("labels", ".", k, i, "")
		}
	}
	return "labels"
}

// stackKeySegment joins root, sep and segment, or root and [#i] if the key
// in segment is longer than maxStackPathSegment.
func stackKeySegment(root, sep, segment string, i int, suffix string) string {
	key := strings.TrimSuffix(strings.TrimPrefix(segment, "["), "]")
	if len(key) > maxStackPathSegment {
		return root + "[#" + strconv.Itoa(i) + "]" + capStackPathSegments(suffix)
	}
	return root + sep + segment + capStackPathSegments(suffix)
}

// capStackPathSegments is the last line for paths without a known key: it
// cuts the path before the first segment longer than maxStackPathSegment.
func capStackPathSegments(p string) string {
	start := 0
	for i := 0; i <= len(p); i++ {
		if i < len(p) && !strings.ContainsRune(".[]", rune(p[i])) {
			continue
		}
		if i-start > maxStackPathSegment {
			return strings.TrimRight(p[:start], ".[")
		}
		start = i + 1
	}
	return p
}

func collect[T any](items []T, key func(T) string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = key(item)
	}
	return out
}
