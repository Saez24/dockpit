package dockeredit

import (
	"maps"
	"regexp"
	"slices"
)

// MaxStackProfiles bounds both a definition's profiles and a selection.
const MaxStackProfiles = 16

var reStackProfile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{1,63}$`)

// ValidStackProfile reports whether a Compose profile name is supported.
func ValidStackProfile(name string) bool { return reStackProfile.MatchString(name) }

// ValidStackProfiles reports whether a profile list is bounded and unique.
func ValidStackProfiles(profiles []string) bool {
	if len(profiles) > MaxStackProfiles {
		return false
	}
	seen := make(map[string]bool, len(profiles))
	for _, profile := range profiles {
		if !ValidStackProfile(profile) || seen[profile] {
			return false
		}
		seen[profile] = true
	}
	return true
}

// AvailableProfiles returns the distinct profile names in the definition.
func (def *StackDefinition) AvailableProfiles() []string {
	var profiles []string
	if def != nil {
		for _, service := range def.Services {
			profiles = append(profiles, service.Profiles...)
		}
	}
	slices.Sort(profiles)
	return slices.Compact(profiles)
}

// chooseStackProfiles selects only unprofiled services and services in an
// explicitly selected profile. It never implicitly activates a dependency.
func chooseStackProfiles(def *StackDefinition, profiles []string) (*StackDefinition, *StackFinding) {
	available := def.AvailableProfiles()
	for _, profile := range profiles {
		if !slices.Contains(available, profile) {
			return nil, &StackFinding{Code: "stack_profile_unknown", Path: "profiles"}
		}
	}
	active := make(map[string]bool, len(def.Services))
	for name, service := range def.Services {
		active[name] = len(service.Profiles) == 0 || slices.ContainsFunc(service.Profiles, func(profile string) bool {
			return slices.Contains(profiles, profile)
		})
	}
	selected, finding := stackServiceSubset(def, active)
	if finding == nil {
		selected.SelectedProfiles = slices.Clone(profiles)
	}
	return selected, finding
}

// stackServiceSubset retains unreferenced declarations and resources shared
// by inactive and active services. Resources used only by inactive services
// must stay out of an apply plan.
func stackServiceSubset(def *StackDefinition, active map[string]bool) (*StackDefinition, *StackFinding) {
	selected := *def
	selected.Services = make(map[string]StackService, len(def.Services))
	selected.Order = nil
	selected.InactiveServices = nil
	networkUsage, volumeUsage := map[string]bool{}, map[string]bool{}
	for _, name := range def.Order {
		service := def.Services[name]
		enabled := active[name]
		for _, network := range service.Spec.Network.Networks {
			networkUsage[network.Name] = networkUsage[network.Name] || enabled
		}
		for _, mount := range service.Spec.Mounts {
			if mount.Type == "volume" {
				volumeUsage[mount.Source] = volumeUsage[mount.Source] || enabled
			}
		}
		if !enabled {
			selected.InactiveServices = append(selected.InactiveServices, name)
			continue
		}
		for _, dep := range slices.Sorted(maps.Keys(service.DependsOn)) {
			if !active[dep] {
				return nil, &StackFinding{Code: "stack_profile_dependency_inactive", Path: "services." + name + ".depends_on." + dep, Service: name}
			}
		}
		selected.Services[name] = service
		selected.Order = append(selected.Order, name)
	}
	selected.Networks = maps.Clone(def.Networks)
	maps.DeleteFunc(selected.Networks, func(_ string, n StackNetwork) bool {
		usedByActive, referenced := networkUsage[n.Name]
		return referenced && !usedByActive
	})
	selected.Volumes = maps.Clone(def.Volumes)
	maps.DeleteFunc(selected.Volumes, func(_ string, v StackVolume) bool {
		usedByActive, referenced := volumeUsage[v.Name]
		return referenced && !usedByActive
	})
	return &selected, nil
}
