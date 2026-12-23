package api

import (
	"errors"
	"fmt"
	"net/netip"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/helperapi"
)

// Projection of the stack answers of the helper (stack spec §15, like
// RM-10). Decoding into the typed results already dropped every unknown
// field; these checks bound the rest. Any deviation is 502 docker_error.

// Limits of the projection (stack spec §8, §10.2, §12).
const (
	maxStackYAML        = 256 << 10 // draft.yaml and request YAML
	maxStackCount       = 64        // stacks in the list, stack_limit
	maxStackServices    = 16        // services per stack
	maxStackNetworks    = 8         // networks per stack and per service
	maxStackVolumes     = 32        // volumes per stack
	maxStackUnmanaged   = 64        // unmanagedProjects
	maxStackFindingPath = 256       // findings[].path
	maxStackFindings    = 1024      // parser (≤ 201) plus plan findings
	maxStackCalls       = 512       // preview calls
	maxStackCallLine    = 1024      // one preview call line
	maxStackChanges     = 2048      // changes or adjustments per service
	maxStackChangePath  = 1024      // path of a change or adjustment
	maxStackAliases     = 16        // aliases per network attachment
	maxStackSubnets     = 16        // subnets per created network
	maxStackOrphans     = 256       // orphaned services of the preview
	maxStackNotes       = 32        // notes of the job status
	maxStackNameText    = 255       // network names and aliases

	// Removal (stack-remove spec §3).
	// Env files and relative binds of a preview.
	maxStackSourcePath    = 8192
	maxStackRelativeBinds = 1024

	maxStackRemoveContainers = 48
	maxStackWorkingDir       = 256
	maxStackStopSeconds      = 300
)

var (
	// stackRevisionRe is a draft revision: base64url SHA-256 (§6.2).
	stackRevisionRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	// stackServiceRe is the service name rule of the stack parser.
	stackServiceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,27}$`)
	// stackActorRe is a user name as the helper stores it (savedBy).
	stackActorRe = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31}\$?$`)
	// stackNetworkRe is a Docker network name.
	stackNetworkRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
	// stackVolumeRe is a Docker volume name.
	stackVolumeRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
	// stackContainerRe is a container name, a Dockpit backup name included.
	stackContainerRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}(-dockpit-bak-[0-9a-f]{8})?$`)
	// stackRemoveCallRe is the closed set of Docker writes of a removal: no
	// force, no anonymous volumes, no prune.
	stackRemoveCallRe = regexp.MustCompile(`^(POST /v1\.44/containers/[0-9a-f]{64}/stop\?t=[0-9]{1,3}` +
		`|DELETE /v1\.44/containers/[0-9a-f]{64}\?force=false&v=false` +
		`|DELETE /v1\.44/networks/[0-9a-f]{64}` +
		`|DELETE /v1\.44/volumes/[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}\?force=false)$`)
)

// errStackProjection marks a helper answer that failed the projection.
var errStackProjection = errors.New("helper stack answer rejected")

func stackBad(field string) error { return fmt.Errorf("%w: field %s", errStackProjection, field) }

// validStackYAML reports whether a draft is valid UTF-8 within 256 KiB.
func validStackYAML(s string) bool { return len(s) <= maxStackYAML && utf8.ValidString(s) }

// checkStackFindings checks codes, paths and coordinates (§15).
func checkStackFindings(fs []dockeredit.StackFinding) error {
	if len(fs) > maxStackFindings {
		return stackBad("findings")
	}
	for _, f := range fs {
		switch {
		case !stackFindingCodes[f.Code]:
			return stackBad("findings.code")
		case !safeText(f.Path, maxStackFindingPath):
			return stackBad("findings.path")
		case f.Line < 0, f.Column < 0, f.RelatedLine < 0:
			return stackBad("findings.line")
		case f.Service != "" && !stackServiceRe.MatchString(f.Service):
			return stackBad("findings.service")
		}
	}
	return nil
}

func checkMissingImages(l []dockeredit.StackMissingImage) error {
	if len(l) > maxStackServices {
		return stackBad("missingImages")
	}
	for _, m := range l {
		if !stackServiceRe.MatchString(m.Service) || !dockeredit.ValidImageRef(m.Ref) {
			return stackBad("missingImages")
		}
	}
	return nil
}

// checkStackStatus checks one list entry (§12, E7: names, states, counts
// and image references only).
func checkStackStatus(st *dockeredit.StackStatus) error {
	switch {
	case !dockeredit.ValidStackName(st.Name):
		return stackBad("name")
	case st.State != "ok" && st.State != "broken":
		return stackBad("state")
	case !stackLastOutcomes[st.LastOutcome]:
		return stackBad("lastOutcome")
	case len(st.Services) > maxStackServices:
		return stackBad("services")
	case st.OrphanedServices < 0:
		return stackBad("orphanedServices")
	}
	for _, sv := range st.Services {
		switch {
		case !stackServiceRe.MatchString(sv.Service), !dockerNameRe.MatchString(sv.ContainerName):
			return stackBad("services.name")
		case sv.Image != "" && !dockeredit.ValidImageRef(sv.Image):
			return stackBad("services.image")
		case !slices.Contains([]string{"running", "exited", "created", "paused", "restarting", "removing", "dead", "missing"}, sv.State):
			return stackBad("services.state")
		case !slices.Contains([]string{"healthy", "unhealthy", "starting", "none"}, sv.Health):
			return stackBad("services.health")
		case !slices.Contains([]string{"in_sync", "drift", "unknown"}, sv.Sync):
			return stackBad("services.sync")
		}
	}
	nonNilSlice(&st.Services)
	return nil
}

// checkStackList checks the list (§12); unmanagedProjects after RM-4.
func checkStackList(l *dockeredit.StackList) error {
	if len(l.Stacks) > maxStackCount || len(l.UnmanagedProjects) > maxStackUnmanaged {
		return stackBad("list size")
	}
	for i := range l.Stacks {
		if err := checkStackStatus(&l.Stacks[i]); err != nil {
			return err
		}
	}
	for _, p := range l.UnmanagedProjects {
		if !dockeredit.ValidComposeProject(p) {
			return stackBad("unmanagedProjects")
		}
	}
	nonNilSlice(&l.Stacks)
	nonNilSlice(&l.UnmanagedProjects)
	return nil
}

// checkStackDetails checks get (§8.2): the draft must be valid UTF-8
// within 256 KiB (ST-37).
func checkStackDetails(d *dockeredit.StackDetails, name string) error {
	switch {
	case d.Name != name:
		return stackBad("name")
	case d.State != "ok" && d.State != "broken":
		return stackBad("state")
	case !stackLastOutcomes[d.LastOutcome]:
		return stackBad("lastOutcome")
	case d.Draft == nil && d.State == "ok":
		return stackBad("draft")
	case d.ProjectDirectory != "" && !dockeredit.ValidProjectDirectory(d.ProjectDirectory):
		return stackBad("projectDirectory")
	}
	if dr := d.Draft; dr != nil {
		switch {
		case !validStackYAML(dr.YAML) || !dockeredit.ValidStackProfiles(d.AvailableProfiles):
			return stackBad("draft.yaml")
		case !stackRevisionRe.MatchString(dr.Revision):
			return stackBad("draft.revision")
		case dr.SavedBy != "" && !stackActorRe.MatchString(dr.SavedBy):
			return stackBad("draft.savedBy")
		}
	}
	if dp := d.Deployed; dp != nil {
		if !stackRevisionRe.MatchString(dp.Revision) || dp.DeployedAt.IsZero() || !stackActorRe.MatchString(dp.DeployedBy) || !dockeredit.ValidStackProfiles(dp.Profiles) ||
			dp.ProjectDirectory != "" && !dockeredit.ValidProjectDirectory(dp.ProjectDirectory) {
			return stackBad("deployed")
		}
	}
	return nil
}

func checkStackSave(r *helperapi.StackSaveResult) error {
	if !stackRevisionRe.MatchString(r.Revision) || !dockeredit.ValidStackProfiles(r.AvailableProfiles) {
		return stackBad("revision")
	}
	if err := checkStackFindings(r.Findings); err != nil {
		return err
	}
	nonNilSlice(&r.Findings)
	return nil
}

// checkStackImport checks the import result, including the env file list:
// names stay relative, whatever the helper sends.
func checkStackImport(r *dockeredit.StackImportResult) error {
	if !stackRevisionRe.MatchString(r.Revision) {
		return stackBad("revision")
	}
	if err := checkStackFindings(r.Findings); err != nil {
		return err
	}
	if len(r.EnvFiles) > dockeredit.MaxStackEnvFiles {
		return stackBad("envFiles")
	}
	size := 0
	for _, f := range r.EnvFiles {
		size += len(f.Name)
		switch {
		case !stackServiceRe.MatchString(f.Service):
			return stackBad("envFiles.service")
		case f.Source != dockeredit.StackEnvProject && f.Source != dockeredit.StackEnvUI && f.Source != dockeredit.StackEnvPolicy:
			return stackBad("envFiles.source")
		case size > dockeredit.MaxStackEnvNameBytes || !validStackEnvName(f.Name):
			return stackBad("envFiles.name")
		}
	}
	nonNilSlice(&r.Findings)
	nonNilSlice(&r.EnvFiles)
	return nil
}

// validStackEnvName reports whether name is a clean path below its directory
// without control or format characters.
func validStackEnvName(name string) bool {
	return name != "." && filepath.IsLocal(name) && path.Clean(name) == name &&
		!strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func checkStackPrepare(result *helperapi.StackPrepareResult) error {
	if result.YAML == "" || !validStackYAML(result.YAML) || !dockeredit.ValidStackProfiles(result.AvailableProfiles) {
		return stackBad("prepared draft")
	}
	if err := checkStackFindings(result.Findings); err != nil {
		return err
	}
	nonNilSlice(&result.Findings)
	return nil
}

func checkStackValidate(r *dockeredit.StackValidateResult) error {
	if err := checkStackFindings(r.Findings); err != nil {
		return err
	}
	if err := checkMissingImages(r.MissingImages); err != nil {
		return err
	}
	nonNilSlice(&r.Findings)
	nonNilSlice(&r.MissingImages)
	return nil
}

// checkStackPreview checks the preview (§10.2) against the request.
func checkStackPreview(p *dockeredit.StackPreviewResult, name string, req *dockeredit.StackPreviewRequest) error {
	switch {
	case p.Revision != req.Revision:
		return stackBad("revision")
	case !slices.Equal(p.Profiles, req.Profiles):
		return stackBad("profiles")
	case p.Updates != nil, slices.ContainsFunc(p.Services, func(sv dockeredit.StackServicePreview) bool { return sv.ImageChanges != nil }):
		return stackBad("updates")
	}
	foreign := slices.Contains(p.Warnings, dockeredit.WarnDraftForeignAuthor)
	if foreign != (p.DraftSavedBy != "") || foreign != (p.DraftSavedAt != nil) || foreign && !stackActorRe.MatchString(p.DraftSavedBy) {
		return stackBad("draftSavedBy")
	}
	return checkStackPlan(p, name, req.KeepBackup, setOf(dockeredit.WarnOrphanedServices, dockeredit.WarnDraftForeignAuthor, dockeredit.WarnBindOwnerManual), stackServiceWarnings)
}

// checkStackUpdatePreview checks the update preview (container-update spec
// §9): the deployment preview without anything to create, plus the moved
// tags and the image changes.
func checkStackUpdatePreview(p *dockeredit.StackPreviewResult, name string, req *dockeredit.StackUpdatePreviewRequest) error {
	switch {
	case len(p.NetworksCreated) != 0, len(p.VolumesCreated) != 0, len(p.FoldersCreated) != 0:
		return stackBad("resources")
	case len(p.Updates) == 0, len(p.Updates) > len(req.Updates):
		return stackBad("updates")
	case p.DraftSavedBy != "", p.DraftSavedAt != nil:
		return stackBad("draftSavedBy")
	}
	wanted := map[string]string{}
	for _, u := range req.Updates {
		wanted[u.Ref] = u.RemoteDigest
	}
	for i := range p.Updates {
		u := &p.Updates[i]
		digest, ok := wanted[u.Ref]
		delete(wanted, u.Ref)
		switch {
		case !ok || u.RemoteDigest != digest:
			return stackBad("updates.ref")
		case !imageIDRe.MatchString(u.TagImageID), !imageIDRe.MatchString(u.NewImageID):
			return stackBad("updates.imageId")
		case len(u.SharedTag.Containers) > maxUpdateImageList, len(u.SharedTag.Stacks) > maxUpdateImageList:
			return stackBad("updates.sharedTag")
		}
		for _, n := range u.SharedTag.Containers {
			if n == "" || !safeText(n, maxStackNameText) {
				return stackBad("updates.sharedTag.containers")
			}
		}
		for _, n := range u.SharedTag.Stacks {
			if !dockeredit.ValidStackName(n) {
				return stackBad("updates.sharedTag.stacks")
			}
		}
		nonNilSlice(&u.SharedTag.Containers)
		nonNilSlice(&u.SharedTag.Stacks)
	}
	for i := range p.Services {
		sv := &p.Services[i]
		switch {
		case sv.Action != dockeredit.StackActionReplace && sv.Action != dockeredit.StackActionUnchanged:
			return stackBad("services.action")
		case (sv.ImageChanges != nil) != (sv.Action == dockeredit.StackActionReplace):
			return stackBad("services.imageChanges")
		}
		if sv.ImageChanges != nil {
			if err := checkImageChanges(sv.ImageChanges); err != nil {
				return stackBad("services.imageChanges")
			}
		}
	}
	return checkStackPlan(p, name, req.KeepBackup, stackUpdateWarnings, stackUpdateServiceWarnings)
}

// checkStackPlan checks what both previews share.
func checkStackPlan(p *dockeredit.StackPreviewResult, name string, keepBackup bool, warnings, serviceWarnings map[string]bool) error {
	switch {
	case !editJobID.MatchString(p.ConfirmNonce), p.ExpiresAt.IsZero():
		return stackBad("confirmNonce")
	case p.Stack != name, p.ConfirmName != name:
		return stackBad("stack")
	case !stackRevisionRe.MatchString(p.Revision):
		return stackBad("revision")
	case len(p.Order)+len(p.InactiveServices) > maxStackServices:
		return stackBad("inactiveServices")
	case p.KeepBackup != keepBackup:
		return stackBad("keepBackup")
	case p.EstimatedSeconds < 0, p.BudgetSeconds < 0:
		return stackBad("seconds")
	case len(p.Order) > maxStackServices, len(p.Services) > maxStackServices:
		return stackBad("services")
	case len(p.NetworksCreated) > maxStackNetworks, len(p.VolumesCreated) > maxStackVolumes:
		return stackBad("resources")
	case len(p.OrphanedServices) > maxStackOrphans, len(p.Calls) > maxStackCalls:
		return stackBad("lists")
	}
	if err := checkStackSources(p); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, s := range p.Order {
		if !stackServiceRe.MatchString(s) || seen[s] {
			return stackBad("order")
		}
		seen[s] = true
	}
	for _, service := range p.InactiveServices {
		if !stackServiceRe.MatchString(service) || seen[service] {
			return stackBad("inactiveServices")
		}
		seen[service] = true
	}
	for i := range p.Services {
		if err := checkStackServicePreview(&p.Services[i], serviceWarnings); err != nil {
			return err
		}
	}
	for _, n := range p.NetworksCreated {
		if !stackNetworkRe.MatchString(n.Name) || len(n.Subnets) > maxStackSubnets {
			return stackBad("networksCreated")
		}
		for _, sn := range n.Subnets {
			if _, err := netip.ParsePrefix(sn); err != nil {
				return stackBad("networksCreated.subnets")
			}
		}
	}
	if len(p.FoldersCreated) > dockeredit.MaxStackFolders {
		return stackBad("foldersCreated")
	}
	for i := range p.FoldersCreated {
		f := &p.FoldersCreated[i]
		if !strings.HasPrefix(f.Path, "/home/") || path.Clean(f.Path) != f.Path || !safeText(f.Path, maxStackCallLine) ||
			!stackActorRe.MatchString(f.Owner) || f.Mode != "0700" || len(f.Services) == 0 || len(f.Services) > maxStackServices ||
			f.ChownCommand != "" && (!strings.HasPrefix(f.ChownCommand, "sudo chown -h ") ||
				!strings.HasSuffix(f.ChownCommand, " -- '"+f.Path+"'") || !safeText(f.ChownCommand, maxStackCallLine)) {
			return stackBad("foldersCreated")
		}
		for _, service := range f.Services {
			if !stackServiceRe.MatchString(service) {
				return stackBad("foldersCreated.services")
			}
		}
	}
	for _, v := range p.VolumesCreated {
		if !volumeNameRe.MatchString(v) {
			return stackBad("volumesCreated")
		}
	}
	for _, o := range p.OrphanedServices {
		if !stackServiceRe.MatchString(o.Service) || !fullIDRe.MatchString(o.ContainerID) || !dockerNameRe.MatchString(o.Name) {
			return stackBad("orphanedServices")
		}
	}
	for _, w := range p.Warnings {
		if !warnings[w] {
			return stackBad("warnings")
		}
	}
	for _, c := range p.Calls {
		if c == "" || !safeText(c, maxStackCallLine) {
			return stackBad("calls")
		}
	}
	for i := range p.NetworksCreated {
		nonNilSlice(&p.NetworksCreated[i].Subnets)
	}
	nonNilSlice(&p.Order)
	nonNilSlice(&p.Services)
	nonNilSlice(&p.NetworksCreated)
	nonNilSlice(&p.VolumesCreated)
	nonNilSlice(&p.OrphanedServices)
	nonNilSlice(&p.Warnings)
	nonNilSlice(&p.Calls)
	return nil
}

func checkStackServicePreview(sv *dockeredit.StackServicePreview, warnings map[string]bool) error {
	switch {
	case !stackServiceRe.MatchString(sv.Service), !dockerNameRe.MatchString(sv.ContainerName):
		return stackBad("services.name")
	case !stackActions[sv.Action]:
		return stackBad("services.action")
	case sv.Action == dockeredit.StackActionCreate && sv.OldID != "",
		sv.Action != dockeredit.StackActionCreate && !fullIDRe.MatchString(sv.OldID):
		return stackBad("services.oldId")
	case !dockeredit.ValidImageRef(sv.Image), !imageIDRe.MatchString(sv.ImageID):
		return stackBad("services.image")
	case len(sv.Changes) > maxStackChanges, len(sv.Adjustments) > maxStackChanges:
		return stackBad("services.changes")
	case len(sv.Networks) > maxStackNetworks, len(sv.Warnings) > len(warnings):
		return stackBad("services.lists")
	case (sv.Impact != nil) != (sv.Action == dockeredit.StackActionReplace):
		return stackBad("services.impact")
	}
	if sv.Impact != nil {
		if err := checkLayerChanges(sv.Warnings, sv.Impact.Changes); err != nil {
			return stackBad("services.impact.changes")
		}
	} else if slices.Contains(sv.Warnings, dockeredit.WarnWritableLayer) {
		return stackBad("services.warnings")
	}
	for _, c := range sv.Changes {
		if c.Path == "" || !safeText(c.Path, maxStackChangePath) {
			return stackBad("services.changes.path")
		}
		switch c.Kind {
		case "":
		case dockeredit.ChangeAdded, dockeredit.ChangeChanged, dockeredit.ChangeRemoved:
			// A kind stands for withheld values (EF-6a).
			if c.Old != "" || c.New != "" {
				return stackBad("services.changes.kind")
			}
		default:
			return stackBad("services.changes.kind")
		}
	}
	for _, a := range sv.Adjustments {
		if a.Path == "" || !safeText(a.Path, maxStackChangePath) {
			return stackBad("services.adjustments.path")
		}
	}
	for i := range sv.Networks {
		n := &sv.Networks[i]
		if !stackNetworkRe.MatchString(n.Name) || len(n.Aliases) > maxStackAliases {
			return stackBad("services.networks")
		}
		for _, a := range n.Aliases {
			if a == "" || !safeText(a, maxStackNameText) {
				return stackBad("services.networks.aliases")
			}
		}
		nonNilSlice(&n.Aliases)
	}
	seen := map[string]bool{}
	for _, w := range sv.Warnings {
		if !warnings[w] || seen[w] {
			return stackBad("services.warnings")
		}
		seen[w] = true
	}
	if imp := sv.Impact; imp != nil {
		if b := imp.WritableLayerBytes; b != nil && *b < 0 {
			return stackBad("services.impact.writableLayerBytes")
		}
		if len(imp.AnonymousVolumesKept) > maxRemoveList || len(imp.AnonymousVolumesDetached) > maxRemoveList {
			return stackBad("services.impact.anonymousVolumes")
		}
		for _, l := range [][]dockeredit.AnonymousVolume{imp.AnonymousVolumesKept, imp.AnonymousVolumesDetached} {
			for _, v := range l {
				if !fullIDRe.MatchString(v.Name) || v.Target == "" || !safeText(v.Target, maxRemovePath) {
					return stackBad("services.impact.anonymousVolumes")
				}
			}
		}
		nonNilSlice(&imp.AnonymousVolumesKept)
		nonNilSlice(&imp.AnonymousVolumesDetached)
	}
	nonNilSlice(&sv.Changes)
	nonNilSlice(&sv.Adjustments)
	nonNilSlice(&sv.Networks)
	nonNilSlice(&sv.Warnings)
	return nil
}

// checkStackSources checks the env files and resolved bind sources of a
// preview: absolute clean paths, never contents.
func checkStackSources(p *dockeredit.StackPreviewResult) error {
	if len(p.EnvFiles) > dockeredit.MaxStackEnvFiles || len(p.RelativeBinds) > maxStackRelativeBinds ||
		p.ProjectDirectory != "" && !dockeredit.ValidProjectDirectory(p.ProjectDirectory) {
		return stackBad("sources")
	}
	absolute := func(s string) bool { return path.IsAbs(s) && path.Clean(s) == s && safeText(s, maxStackSourcePath) }
	for _, f := range p.EnvFiles {
		if !stackServiceRe.MatchString(f.Service) || !dockeredit.ValidImageRef(f.Image) || !absolute(f.Path) ||
			f.Source != dockeredit.StackEnvUI && f.Source != dockeredit.StackEnvPolicy {
			return stackBad("envFiles")
		}
	}
	for _, b := range p.RelativeBinds {
		if !stackServiceRe.MatchString(b.Service) || !absolute(b.Target) || !absolute(b.Path) {
			return stackBad("relativeBinds")
		}
	}
	return nil
}

// checkStackDiscardPreview checks the discard preview (§8.4).
func checkStackDiscardPreview(p *dockeredit.StackDiscardPreview, name string) error {
	switch {
	case p.Name != name:
		return stackBad("name")
	case !stackRevisionRe.MatchString(p.Revision):
		return stackBad("revision")
	case p.Size < 0 || p.Size > maxStackYAML:
		return stackBad("size")
	case p.SavedAt.IsZero(), !stackActorRe.MatchString(p.SavedBy):
		return stackBad("saved")
	case !editJobID.MatchString(p.ConfirmNonce), p.ExpiresAt.IsZero():
		return stackBad("confirmNonce")
	case len(p.Volumes) > maxStackVolumes, len(p.Warnings) > 1:
		return stackBad("lists")
	}
	for _, v := range p.Volumes {
		if !stackVolumeRe.MatchString(v) {
			return stackBad("volumes")
		}
	}
	for _, w := range p.Warnings {
		if w != dockeredit.WarnImportedVolumesBlockName {
			return stackBad("warnings")
		}
	}
	nonNilSlice(&p.Volumes)
	nonNilSlice(&p.Warnings)
	return nil
}

// checkStackRemovePreview checks the removal preview (stack-remove spec §4):
// every name, enumerated value and Docker call line.
func checkStackRemovePreview(p *dockeredit.StackRemovePreview, name string, req *dockeredit.StackRemovePreviewRequest) error {
	switch {
	case p.Name != name:
		return stackBad("name")
	case p.DeleteVolumes != req.DeleteVolumes:
		return stackBad("deleteVolumes")
	case len(p.Containers) > maxStackRemoveContainers, len(p.Networks) > maxStackNetworks,
		len(p.Volumes) > maxStackVolumes, len(p.UncheckedStacks) > maxStackCount, len(p.Calls) > maxStackCalls:
		return stackBad("lists")
	case p.EstimatedSeconds < 0 || p.EstimatedSeconds > dockeredit.StackJobBudgetSeconds:
		return stackBad("estimatedSeconds")
	case !editJobID.MatchString(p.ConfirmNonce), p.ExpiresAt.IsZero():
		return stackBad("confirmNonce")
	}
	for _, c := range p.Containers {
		switch {
		case c.Service != "" && !stackServiceRe.MatchString(c.Service),
			// Only an unrelated container may come without a usable name.
			!stackContainerRe.MatchString(c.Name) && (c.Name != "" || c.Class != dockeredit.StackClassUnrelated),
			!stackRemoveClasses[c.Class], !stackRemoveStates[c.State],
			c.StopTimeout < 0 || c.StopTimeout > maxStackStopSeconds,
			c.Image != "" && !dockeredit.ValidImageRef(c.Image),
			!safeText(c.WorkingDir, maxStackWorkingDir):
			return stackBad("containers")
		}
	}
	for _, n := range p.Networks {
		if !stackNetworkRe.MatchString(n.Name) || !validStackRemoveReason(n) {
			return stackBad("networks")
		}
	}
	for _, v := range p.Volumes {
		if !stackVolumeRe.MatchString(v.Name) || !validStackRemoveReason(v) {
			return stackBad("volumes")
		}
	}
	for _, w := range p.Warnings {
		if !stackRemoveWarnings[w] {
			return stackBad("warnings")
		}
	}
	for _, u := range p.UncheckedStacks {
		if !dockeredit.ValidStackName(u) {
			return stackBad("uncheckedStacks")
		}
	}
	for _, call := range p.Calls {
		if !stackRemoveCallRe.MatchString(call) {
			return stackBad("calls")
		}
	}
	nonNilSlice(&p.Containers)
	nonNilSlice(&p.Networks)
	nonNilSlice(&p.Volumes)
	nonNilSlice(&p.Warnings)
	nonNilSlice(&p.Calls)
	return nil
}

// validStackRemoveReason: a removed resource has no reason, a kept one has
// a known reason.
func validStackRemoveReason(r dockeredit.StackRemoveResource) bool {
	if r.Remove {
		return r.Reason == ""
	}
	return stackRemoveReasons[r.Reason]
}

// checkStackObjects checks the object list of a removal job.
func checkStackObjects(st *dockeredit.StackJobStatus) error {
	if len(st.Objects) == 0 {
		return nil
	}
	if st.Kind != dockeredit.KindStackRemove || len(st.Objects) > maxStackRemoveContainers+maxStackNetworks+maxStackVolumes {
		return stackBad("objects")
	}
	for _, o := range st.Objects {
		var name *regexp.Regexp
		switch o.Kind {
		case dockeredit.StackObjectContainer:
			name = stackContainerRe
		case dockeredit.StackObjectNetwork:
			name = stackNetworkRe
		case dockeredit.StackObjectVolume:
			name = stackVolumeRe
		}
		if name == nil || !name.MatchString(o.Name) || !stackObjectResults[o.Result] {
			return stackBad("objects")
		}
	}
	return nil
}

// checkStackJob checks the job status (§11.6): every enumerated field
// against its catalogue, code and step included (D4-6).
func checkStackJob(st *dockeredit.StackJobStatus, jobID string) error {
	switch {
	case st.JobID != jobID:
		return stackBad("jobId")
	case st.Kind != dockeredit.KindStack && st.Kind != dockeredit.KindStackUpdate && st.Kind != dockeredit.KindStackRemove:
		return stackBad("kind")
	case !dockeredit.ValidStackName(st.Stack):
		return stackBad("stack")
	case !stackJobPhases[st.Phase]:
		return stackBad("phase")
	case st.Outcome != nil && !stackJobOutcomes[*st.Outcome]:
		return stackBad("outcome")
	case st.CurrentService != "" && !stackServiceRe.MatchString(st.CurrentService):
		return stackBad("currentService")
	case st.Step != "" && !stackJobSteps[st.Step]:
		return stackBad("step")
	case !stackJobCodes[st.Code]:
		return stackBad("code")
	case !stackJobMessages[st.Message]:
		return stackBad("message")
	case len(st.Services) > maxStackServices, len(st.Notes) > maxStackNotes:
		return stackBad("lists")
	case !stackLastStates[st.LastState]:
		return stackBad("lastState")
	}
	for _, sv := range st.Services {
		if !stackServiceRe.MatchString(sv.Service) || !stackActions[sv.Action] || !stackServicePhases[sv.Phase] {
			return stackBad("services")
		}
	}
	for _, n := range st.Notes {
		if !stackJobNotes[n] {
			return stackBad("notes")
		}
	}
	for _, h := range st.Hints {
		if !stackJobHints[h] {
			return stackBad("hints")
		}
	}
	if len(st.Hints) > len(stackJobHints) || len(st.Hints) != 0 && st.Kind != dockeredit.KindStackUpdate {
		return stackBad("hints")
	}
	if err := checkStackObjects(st); err != nil {
		return err
	}
	nonNilSlice(&st.Services)
	nonNilSlice(&st.Notes)
	return nil
}
