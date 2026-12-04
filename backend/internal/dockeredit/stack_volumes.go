package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
)

const composeVolumeLabel = "com.docker.compose.volume"

var reStackResourceKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)

type stackVolumeSpec struct {
	key         string
	name        string
	external    bool
	labels      map[string]string
	adoptedHash string
}

type stackVolumePlan struct {
	PlannedVolume
	Labels map[string]string
	Bind   *Identity
}

// planStackVolume checks one declared volume without modifying Docker.
func (s *Service) planStackVolume(ctx context.Context, stack string, spec stackVolumeSpec, env *BindEnv) (*stackVolumePlan, error) {
	path := "volumes"
	validKey := reStackResourceKey.MatchString(spec.key)
	if validKey {
		path += "." + spec.key
	}
	invalid := func(code string) *Error {
		return editErr(ErrCodeStackInvalid, nil, violation(code, path))
	}
	if !validKey { // the raw key never enters the path (ST-27, D3 review F8)
		return nil, invalid("volume_key_invalid")
	}
	if !ValidStackName(stack) || !reVolumeName.MatchString(spec.name) || (!spec.external && spec.name != stack+"_"+spec.key) {
		return nil, invalid(CodeInvalidValue)
	}
	v := &validator{}
	v.labels(spec.labels, policyOrNone(s.Policy))
	if findings := exempt(&baseline{}, v.out); len(findings) != 0 {
		for i := range findings {
			findings[i].Path = path + "." + stackLabelsPath(spec.labels, findings[i].Path)
		}
		return nil, editErr(ErrCodePolicy, nil, findings...)
	}
	if spec.external && len(spec.labels) != 0 {
		return nil, invalid(CodeInvalidValue)
	}
	raw, err := s.Engine.VolumeInspect(ctx, spec.name)
	result := &stackVolumePlan{PlannedVolume: PlannedVolume{Name: spec.name, Driver: "local"}}
	if errors.Is(err, ErrNotFound) {
		if spec.adoptedHash != "" {
			return nil, invalid("volume_name_conflict")
		}
		if spec.external {
			return nil, invalid("volume_external_missing")
		}
		result.Labels = make(map[string]string, len(spec.labels)+3)
		maps.Copy(result.Labels, spec.labels)
		result.Labels[composeProjectLabel] = stack
		result.Labels[composeVolumeLabel] = spec.key
		result.Labels[dockpitStackLabel] = stack
		return result, nil
	}
	if err != nil {
		return nil, editErr(ErrCodeDockerUnavailable, err)
	}
	var info VolumeInfo
	if json.Unmarshal(raw, &info) != nil || info.Name != spec.name {
		return nil, editErr(ErrCodeDockerUnavailable, nil)
	}
	dockpit, hasDockpit := info.Labels[dockpitStackLabel]
	imported := spec.adoptedHash != "" && !hasDockpit && isStackVolumeFingerprint(&info, spec.adoptedHash)
	if spec.adoptedHash != "" && !imported {
		return nil, invalid("volume_name_conflict")
	}
	if !spec.external && (info.Labels[composeProjectLabel] != stack || info.Labels[composeVolumeLabel] != spec.key ||
		(!imported && dockpit != stack) || hasSwarmLabel(info.Labels) || info.Driver != "local" || len(info.Options) != 0 ||
		!maps.Equal(userLabels(info.Labels), userLabels(spec.labels))) {
		return nil, invalid("volume_name_conflict")
	}
	device, code := CheckVolumeOptions(info.Driver, info.Options)
	if code != "" {
		return nil, invalid("volume_driver_unsupported")
	}
	if device != "" {
		bind, finding := CheckBind(env, device)
		if finding != nil {
			return nil, editErr(ErrCodePolicy, nil, violation(finding.Code, path))
		}
		result.Bind = &bind.Identity
	}
	result.Exists, result.Driver, result.OptionsHash, result.Labels = true, info.Driver, hashJSON(info.Options), info.Labels
	return result, nil
}
