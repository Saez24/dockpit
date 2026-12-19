package dockeredit

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Limits of the image change lists (spec §7.4).
const (
	maxImageList   = 64
	maxImageString = 256
)

// composeVersionLabel is the only reserved label a new image may change: it
// follows the Compose version of whoever built it (spec §7.4).
const composeVersionLabel = "com.docker.compose.version"

// ListChange is a list of the image config that differs.
type ListChange struct {
	Old []string `json:"old"`
	New []string `json:"new"`
}

// ValueChange is a single value of the image config that differs.
type ValueChange struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// SetChange is a set of the image config that differs.
type SetChange struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

// KeyChange names label keys or env names that differ, never their values.
type KeyChange struct {
	Added   []string `json:"added"`
	Changed []string `json:"changed"`
	Removed []string `json:"removed"`
}

func (k *KeyChange) all() []string {
	if k == nil {
		return nil
	}
	return slices.Concat(k.Added, k.Changed, k.Removed)
}

// ImageChanges compares the config of the running image with that of the new
// one. Only fields that differ are set.
type ImageChanges struct {
	User         *ValueChange `json:"user,omitempty"`
	Entrypoint   *ListChange  `json:"entrypoint,omitempty"`
	Cmd          *ListChange  `json:"cmd,omitempty"`
	Healthcheck  *ListChange  `json:"healthcheck,omitempty"`
	ExposedPorts *SetChange   `json:"exposedPorts,omitempty"`
	Volumes      *SetChange   `json:"volumes,omitempty"`
	LabelKeys    *KeyChange   `json:"labelKeys,omitempty"`
	EnvNames     *KeyChange   `json:"envNames,omitempty"`
}

// Fields returns the names of the changed fields.
func (c ImageChanges) Fields() []string {
	var out []string
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"user", c.User != nil}, {"entrypoint", c.Entrypoint != nil}, {"cmd", c.Cmd != nil},
		{"healthcheck", c.Healthcheck != nil}, {"exposedPorts", c.ExposedPorts != nil},
		{"volumes", c.Volumes != nil}, {"labelKeys", c.LabelKeys != nil}, {"envNames", c.EnvNames != nil},
	} {
		if f.set {
			out = append(out, f.name)
		}
	}
	return out
}

// imageCheck is the outcome of spec §7.4.
type imageCheck struct {
	changes    ImageChanges
	violations []Violation
	warnings   []string
}

// bounded cuts every entry and the list itself; the result is never nil.
func bounded(in []string) []string {
	out := make([]string, 0, min(len(in), maxImageList))
	for _, s := range in[:min(len(in), maxImageList)] {
		out = append(out, clean(s, maxImageString))
	}
	return out
}

func listChange(old, next []string) *ListChange {
	if slices.Equal(old, next) {
		return nil
	}
	return &ListChange{Old: bounded(old), New: bounded(next)}
}

// mapDiff returns the sorted keys added, changed and removed.
func mapDiff[V comparable](old, next map[string]V) (added, changed, removed []string) {
	for _, k := range slices.Sorted(maps.Keys(next)) {
		v, ok := old[k]
		switch {
		case !ok:
			added = append(added, k)
		case v != next[k]:
			changed = append(changed, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(old)) {
		if _, ok := next[k]; !ok {
			removed = append(removed, k)
		}
	}
	return added, changed, removed
}

func keyChange[V comparable](old, next map[string]V) *KeyChange {
	a, c, r := mapDiff(old, next)
	if len(a)+len(c)+len(r) == 0 {
		return nil
	}
	return &KeyChange{Added: bounded(a), Changed: bounded(c), Removed: bounded(r)}
}

func setChange(old, next map[string]struct{}) *SetChange {
	a, _, r := mapDiff(old, next)
	if len(a)+len(r) == 0 {
		return nil
	}
	return &SetChange{Added: bounded(a), Removed: bounded(r)}
}

func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		out[k] = v
	}
	return out
}

// rootUser reports whether Config.User means uid 0: only the part before ":"
// counts, root is empty, "root" or numerically 0.
func rootUser(user string) bool {
	name, _, _ := strings.Cut(user, ":")
	if name == "" || name == "root" {
		return true
	}
	uid, err := strconv.Atoi(name)
	return err == nil && uid == 0
}

// checkNewImage compares the images old and next and judges what takes effect
// in the recreated container: a value spec sets itself hides the image's
// (spec §7.4, CU-14). The changes show the images, the findings the effect.
func checkNewImage(old, next *ImageConfig, spec *EditSpec, pol *Policy) imageCheck {
	var res imageCheck
	c := &res.changes
	if old.User != next.User {
		c.User = &ValueChange{Old: clean(old.User, maxImageString), New: clean(next.User, maxImageString)}
	}
	c.Entrypoint, c.Cmd = listChange(old.Entrypoint, next.Entrypoint), listChange(old.Cmd, next.Cmd)
	if !reflect.DeepEqual(old.Healthcheck, next.Healthcheck) {
		test := func(h *HealthConfig) []string {
			if h == nil {
				return nil
			}
			return h.Test
		}
		c.Healthcheck = &ListChange{Old: bounded(test(old.Healthcheck)), New: bounded(test(next.Healthcheck))}
	}
	c.ExposedPorts, c.Volumes = setChange(old.ExposedPorts, next.ExposedPorts), setChange(old.Volumes, next.Volumes)
	c.LabelKeys = keyChange(old.Labels, next.Labels)
	c.EnvNames = keyChange(envMap(old.Env), envMap(next.Env))

	added, changed, removed := mapDiff(old.Labels, next.Labels)
	keys := slices.Concat(added, changed, removed)
	slices.Sort(keys)
	for _, k := range keys {
		if _, own := spec.Labels[k]; own || len(res.violations) >= maxImageList {
			continue
		}
		path := "labels." + k
		if !reLabelKey.MatchString(k) {
			path = "labels" // an unusable key never becomes part of a path
		}
		add := func(code string) {
			if v := violation(code, path); !slices.Contains(res.violations, v) {
				res.violations = append(res.violations, v)
			}
		}
		if reservedLabelKey(k) && k != composeVersionLabel {
			add(CodeLabelReserved)
		}
		if prefix, ok := PrivilegedLabelKey(k); ok && !pol.allowsLabelPrefix(prefix) {
			add(CodeLabelPrivileged)
		}
	}

	effective := func(img string) string {
		if spec.User != nil {
			return *spec.User
		}
		return img
	}
	if !rootUser(effective(old.User)) && rootUser(effective(next.User)) {
		res.warnings = append(res.warnings, WarnImageUserRoot)
	}
	if spec.PublishAllPorts {
		newPorts, _, _ := mapDiff(old.ExposedPorts, next.ExposedPorts)
		bound := map[string]bool{}
		for _, p := range spec.Ports {
			bound[strconv.Itoa(p.ContainerPort)+"/"+p.Protocol] = true
		}
		if slices.ContainsFunc(newPorts, func(p string) bool { return !bound[p] }) {
			res.warnings = append(res.warnings, WarnImageNewPorts)
		}
	}
	return res
}

// imageVolumes are the VOLUME targets of img without a mount in spec.
func imageVolumes(img *ImageConfig, spec *EditSpec) []string {
	mounted := map[string]bool{}
	for _, m := range spec.Mounts {
		mounted[m.Target] = true
	}
	var out []string
	for _, target := range slices.Sorted(maps.Keys(img.Volumes)) {
		if !mounted[target] {
			out = append(out, target)
		}
	}
	return bounded(out)
}
