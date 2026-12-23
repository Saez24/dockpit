package api

import (
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Projection of the answers of compose.check: every code, level, reason and
// bound is checked before anything reaches the browser. Values of warnings and
// paths are text the admin's own files produced; they are only bounded.

const (
	maxComposeText     = 4096
	maxComposeList     = 1024
	maxAuditedWarnings = 100
	maxComposeParents  = 64
)

var (
	composeFindingCodes = setOf(
		compose.FindKeyUnsupported, compose.FindProvider, compose.FindModels, compose.FindBuild,
		compose.FindLabelReserved, compose.FindSeccomp, compose.FindCredentialSpec, compose.FindEnvName,
		compose.FindImageMissing, compose.FindContainerName, compose.FindModelLimit, compose.FindRemoteSource,
		compose.FindIncludeTooDeep, compose.FindIncludeProjectDir, compose.FindIncludeCycle, compose.FindInputLimit,
		compose.FindInputUnsupported, compose.FindInputUnreadable, compose.FindInputsIncomplete,
		compose.FindProfileUnknown, compose.FindVariableMissing, compose.FindConfigFailed, compose.FindNetworkMissing,
		compose.FindVolumeMissing, compose.FindResourceName, compose.FindPathInvalid, compose.FindPathProtected,
		compose.FindPathUnverifiable, compose.FindBindMissing, compose.FindSecretUnreadable,
		compose.FindVolumeUnsupported, compose.FindConfigTimeout, compose.FindNoService,
		compose.FindServiceUnknown, compose.FindServiceContainerRef, compose.FindServiceDependency)
	composeWarningCodes = setOf(
		"privileged", "use_api_socket", compose.WarnDevices, "device_cgroup_rules", "gpus", "cap_add",
		"volumes_from", "sysctls", "cgroup_parent", "runtime", "group_add", "security_opt", "pid", "ipc", "uts",
		"cgroup", "userns_mode", "network_mode", "post_start", "pre_stop",
		compose.WarnBind, compose.WarnBindSocket, compose.WarnBindOption, compose.WarnBindUnreadable,
		compose.WarnBindProject, compose.WarnBindOwnerManual, compose.WarnParentWritable, compose.WarnVolumeOpts,
		compose.WarnVolumeDriver, compose.WarnVolumeDiverged, compose.WarnNetworkDiverged, compose.WarnNetworkDriver,
		compose.WarnForeignResource, compose.WarnLoggingRemote, compose.WarnReservedPort, compose.WarnNameIgnored,
		compose.WarnOverrideIgnored, compose.WarnWritableLayer, compose.WarnDotenvDiffers, compose.WarnDotenvIncluded, compose.WarnOrphaned,
		compose.WarnUnreviewed, compose.WarnPolicyBindRoot, compose.WarnPolicyRegistry,
		compose.WarnPolicyHostNetwork, compose.WarnPolicyCapAdd, compose.WarnPolicyDevice,
		compose.WarnPolicyUnreadable, compose.WarnOriginUnverified, compose.WarnInputsChanged,
		compose.WarnContainerReference)
	composeSkipReasons = setOf(registryauth.SkipMirror, registryauth.SkipInsecure, registryauth.SkipPaused,
		registryauth.SkipUnavailable)
	composeLevels = setOf(compose.LevelNormal, compose.LevelHigh)
	composeAcks   = setOf(compose.AckWarnings, compose.AckTakeover, compose.AckForeignDraft,
		compose.AckOriginUnverified, compose.AckWritableLayer, compose.AckInputsChanged,
		compose.AckContainerReference)
	composeReasonsDraft = setOf(compose.DraftOthersWritable, compose.DraftNotOwner, compose.DraftOwnerChanged,
		compose.DraftContainerWrites, compose.DraftBindProject)

	reModelHash   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reNonce       = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	reImageID     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	reContainerID = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func shortText(values ...string) bool {
	for _, v := range values {
		if len(v) > maxComposeText || !utf8.ValidString(v) {
			return false
		}
	}
	return true
}

// texts is a non-null list of bounded strings.
func texts(list []string) bool {
	return list != nil && len(list) <= maxComposeList && shortText(list...)
}

func validFindings(list []compose.Finding) bool {
	return len(list) <= compose.MaxFindings && !slices.ContainsFunc(list, func(f compose.Finding) bool {
		return !composeFindingCodes[f.Code] || f.Line < 0 ||
			!shortText(f.Service, f.Key, f.Name, f.Path, f.Command) ||
			// Name is offered to the client as a profile to select.
			(f.Code == compose.FindNoService && f.Name != "" && !compose.ValidProfile(f.Name))
	})
}

func validSide(s compose.TakeoverSide) bool {
	return s.Mounts != nil && len(s.Mounts) <= maxComposeList && shortText(s.Image) && texts(s.Networks) &&
		texts(s.Ports) && !slices.ContainsFunc(s.Mounts, func(m compose.TakeoverMount) bool {
		return !shortText(m.Type, m.Source, m.Target)
	})
}

func validTakeover(t *compose.Takeover) bool {
	if t == nil {
		return true
	}
	if !texts(t.OriginDirs) || !texts(t.Remaining) || !texts(t.EmptyVolumes) || !texts(t.ForeignVolumes) ||
		t.Services == nil || len(t.Services) > 64 {
		return false
	}
	for _, s := range t.Services {
		if !shortText(s.Service, s.NewName) || !validSide(s.Old) || !validSide(s.New) || s.Replaced == nil ||
			len(s.Replaced) > 64 || slices.ContainsFunc(s.Replaced, func(c compose.TakeoverContainer) bool {
			return !reContainerID.MatchString(c.ID) || !shortText(c.Name)
		}) {
			return false
		}
	}
	return true
}

// validRegistryLogins holds the lists to registry names in strict order, each
// name once, and to the fixed reasons. none: the run of this request gets no
// login at all.
func validRegistryLogins(l compose.RegistryLogins, none bool) bool {
	if l.Used == nil || l.Skipped == nil || len(l.Used)+len(l.Skipped) > registryauth.MaxEntries ||
		(none || l.StoreUnreadable) && len(l.Used)+len(l.Skipped) > 0 || none && l.StoreUnreadable {
		return false
	}
	for i, r := range l.Used {
		if !registryauth.ValidRegistry(r) || i > 0 && l.Used[i-1] >= r {
			return false
		}
	}
	for i, s := range l.Skipped {
		if !registryauth.ValidRegistry(s.Registry) || !composeSkipReasons[s.Reason] ||
			i > 0 && l.Skipped[i-1].Registry >= s.Registry || slices.Contains(l.Used, s.Registry) {
			return false
		}
	}
	return true
}

// validSelection holds the selection to the services of the request: it is
// there exactly if they are, the lists are sorted, without doubles and apart
// from each other, and only a selected or added service can be stopped.
func validSelection(sel *compose.Selection, services []string) bool {
	if services == nil || sel == nil {
		return services == nil && sel == nil
	}
	sorted := func(list []string) bool {
		for i, s := range list {
			if !compose.ValidService(s) || i > 0 && list[i-1] >= s {
				return false
			}
		}
		return list != nil
	}
	if !slices.Equal(sel.Selected, services) || !sorted(sel.Added) || !sorted(sel.Stopped) ||
		len(sel.Selected)+len(sel.Added) > maxJobServices {
		return false
	}
	return !slices.ContainsFunc(sel.Added, func(s string) bool { return slices.Contains(sel.Selected, s) }) &&
		!slices.ContainsFunc(sel.Stopped, func(s string) bool {
			return !slices.Contains(sel.Selected, s) && !slices.Contains(sel.Added, s)
		})
}

// checkComposeCheck validates the answer to req.
func checkComposeCheck(out *compose.CheckResult, req compose.CheckRequest) error {
	// The source "deployed" brings revision and profiles with it.
	same := out.Revision == req.Revision && slices.Equal(out.Profiles, req.Profiles) && out.Profiles != nil
	if req.Source == compose.SourceDeployed {
		same = compose.ValidRevision(out.Revision) && validProfileList(out.Profiles)
	}
	ok := same && out.Source == req.Source && out.Pull == req.Pull && out.WaitSeconds == req.WaitSeconds &&
		out.ParentInterfaces != nil && len(out.ParentInterfaces) <= maxComposeParents &&
		!slices.ContainsFunc(out.ParentInterfaces, func(n string) bool { return !compose.ValidInterface(n) }) &&
		texts(out.AvailableProfiles) && validVarsRevision(out.VarsRevision) && reModelHash.MatchString(out.ModelHash) &&
		reNonce.MatchString(out.ConfirmNonce) && !out.ExpiresAt.IsZero() && out.Variables != nil &&
		len(out.Variables) <= 512 && out.Findings != nil && validFindings(out.Findings) && out.Warnings != nil &&
		len(out.Warnings) <= compose.MaxWarnings && texts(out.NeedsAck) && out.Inputs != nil &&
		len(out.Inputs) <= compose.MaxInputs+1 && out.Binds != nil && len(out.Binds) <= compose.MaxBinds &&
		texts(out.Plan.Folders) && texts(out.Plan.Orphans) && out.Plan.Services != nil && len(out.Plan.Services) <= 64 &&
		out.Plan.Networks != nil && len(out.Plan.Networks) <= 32 && out.Plan.Volumes != nil &&
		len(out.Plan.Volumes) <= 64 && validTakeover(out.Takeover) && validSelection(out.Selection, req.Services) &&
		// Bringing the deployed state back pulls nothing (--pull never).
		validRegistryLogins(out.RegistryLogins, req.Source == compose.SourceDeployed && req.Pull == compose.PullMissing)
	ok = ok && !slices.ContainsFunc(out.NeedsAck, func(a string) bool { return !composeAcks[a] })
	ok = ok && !slices.ContainsFunc(out.Variables, func(v compose.CheckVariable) bool {
		return !compose.ValidKeyForm(v.Name)
	})
	ok = ok && !slices.ContainsFunc(out.Warnings, func(w compose.Warning) bool {
		return !composeWarningCodes[w.Code] || !composeLevels[w.Level] || w.Line < 0 ||
			!shortText(w.Service, w.Key, w.Value) ||
			(w.Code == compose.WarnWritableLayer) != (w.Changes != nil) ||
			w.Changes != nil && !dockeredit.ValidLayerChanges(w.Changes) ||
			w.Code == compose.WarnInputsChanged && req.Services == nil
	})
	ok = ok && !slices.ContainsFunc(out.Plan.Services, func(s compose.PlanService) bool {
		return !shortText(s.Name, s.Image) ||
			s.PreviousImage != "" && !reImageID.MatchString(s.PreviousImage)
	})
	for _, r := range slices.Concat(out.Plan.Networks, out.Plan.Volumes) {
		ok = ok && shortText(r.Key, r.Name, r.Driver)
	}
	ok = ok && !slices.ContainsFunc(out.Inputs, func(i compose.CheckInput) bool { return !shortText(i.Path) })
	ok = ok && !slices.ContainsFunc(out.Binds, func(b compose.CheckBind) bool {
		return !shortText(b.Service, b.Source, b.Target)
	})
	if d := out.Draft; d != nil {
		ok = ok && validFolderOwner(d.Owner) && texts(d.Containers) && texts(d.Reasons) &&
			!slices.ContainsFunc(d.Reasons, func(r string) bool { return !composeReasonsDraft[r] })
	}
	if !ok {
		return errComposeProjection
	}
	return nil
}

// auditCheck fills the event from a checked answer; never a value.
func auditCheck(ev *compose.AuditEvent, out *compose.CheckResult) {
	ev.Revision, ev.ModelHash, ev.NeedsAck = out.Revision, out.ModelHash, out.NeedsAck
	ev.ForceRecreate = out.Plan.ForceRecreate
	if sel := out.Selection; sel != nil {
		ev.Services = slices.Concat(sel.Selected, sel.Added)
		slices.Sort(ev.Services)
	}
	for _, w := range out.Warnings {
		if w.Changes != nil {
			ev.ChangedFiles += w.Changes.Total
		}
	}
	for _, w := range out.Warnings[:min(len(out.Warnings), maxAuditedWarnings)] {
		// A service name is the only text of the model that is logged.
		service := w.Service
		if len(service) > 64 {
			service = service[:64]
		}
		ev.Warnings = append(ev.Warnings, w.Code+":"+service)
	}
	for _, f := range out.Findings {
		ev.Findings = append(ev.Findings, f.Code)
	}
	if out.Takeover != nil {
		for _, s := range out.Takeover.Services {
			for _, c := range s.Replaced {
				ev.Containers = append(ev.Containers, c.ID)
			}
		}
	}
}
