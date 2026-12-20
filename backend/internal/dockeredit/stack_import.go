package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"time"
	"unicode/utf8"
)

// stackAdoption records which pre-Dockpit objects may be treated as part of
// the stack. New objects still need both Dockpit and Compose project labels.
type stackAdoption struct {
	Containers map[string]string `json:"containers"` // service -> full container ID
	Networks   map[string]string `json:"networks"`   // Docker network name -> full network ID
	Volumes    map[string]string `json:"volumes"`    // Docker volume name -> inspect fingerprint
}

func (a *stackAdoption) valid() bool {
	if a == nil {
		return true
	}
	// A stack removal keeps volumes and networks after its containers are
	// gone (stack-remove spec §5).
	if len(a.Containers)+len(a.Networks)+len(a.Volumes) == 0 || len(a.Containers) > maxStackServices || len(a.Networks) > 8 || len(a.Volumes) > 32 {
		return false
	}
	ids := make(map[string]bool, len(a.Containers))
	for service, id := range a.Containers {
		if !reStackService.MatchString(service) || !reHex64.MatchString(id) || ids[id] {
			return false
		}
		ids[id] = true
	}
	for name, id := range a.Networks {
		if !reNetworkName.MatchString(name) || !reHex64.MatchString(id) {
			return false
		}
	}
	for name, hash := range a.Volumes {
		if !reVolumeName.MatchString(name) || !reHex64.MatchString(hash) {
			return false
		}
	}
	return true
}

// ImportStack stores an uploaded draft and adopts the exact live objects
// checked by the planner. Import performs no writes to the Docker engine.
func (s *Service) ImportStack(ctx context.Context, user, name, yaml string) (string, []StackFinding, error) {
	res, err := s.ImportStackAudited(ctx, user, name, yaml, nil)
	if err != nil {
		return "", nil, err
	}
	return res.Revision, res.Findings, nil
}

// ImportStackAudited is [Service.ImportStack] that also returns the env files
// read from the host and records them in ev (names relative to the directory
// they were found in, a count of failed reads; never contents or
// directories). ev may be nil.
func (s *Service) ImportStackAudited(ctx context.Context, user, name, yaml string, ev *AuditEvent) (*StackImportResult, error) {
	if !s.StackAvailable() {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	if !ValidStackName(name) || name == "new" || !reActor.MatchString(user) || len(yaml) > maxStackYAML || !utf8.ValidString(yaml) {
		return nil, editErr(ErrCodeInvalid, nil)
	}
	ctx, release, err := s.beginStackCheck(ctx, user)
	if err != nil {
		return nil, err
	}
	defer release()
	if !s.jobs.run.TryLock() {
		return nil, editErr(ErrCodeBusy, nil)
	}
	defer s.jobs.run.Unlock()

	st := s.stacks
	st.mu.Lock()
	err = st.canCreate(name)
	st.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.jobs.mu.Lock()
	blocked := s.jobs.open > 0 || s.jobs.broken
	s.jobs.mu.Unlock()
	if blocked {
		return nil, editErr(ErrCodeBusy, nil)
	}
	raw := []byte(yaml)
	var hostEnv hostEnvAudit
	if ev != nil {
		defer func() {
			ev.EnvFiles, ev.EnvFilesRejected, ev.EnvFilesSecret = hostEnv.files, hostEnv.rejected, hostEnv.secret
			ev.EnvFilesUI, ev.EnvFolderIDs, ev.ReleasesInactive = hostEnv.ui, hostEnv.folderIDs, hostEnv.inactive
		}()
	}
	raw, def, findings, snapshots, envFiles, err := s.parseImportedStack(ctx, user, name, raw, &hostEnv)
	if err != nil {
		return nil, err
	}
	if def == nil {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: findings})
	}
	info, err := s.stackEngineInfo(ctx)
	if err != nil {
		return nil, err
	}
	adopted, err := s.discoverStackAdoption(ctx, def)
	if err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if snapshots != nil {
		if len(snapshots) != len(adopted.Containers) {
			return nil, editErr(ErrCodeConflict, nil)
		}
		for service, snapshot := range snapshots {
			if snapshot.ID != adopted.Containers[service] {
				return nil, editErr(ErrCodeConflict, nil)
			}
		}
	}
	active := make(map[string]bool, len(adopted.Containers))
	for service := range adopted.Containers {
		active[service] = true
	}
	selected, finding := stackServiceSubset(def, active)
	if finding != nil {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: []StackFinding{*finding}})
	}
	checked, err := s.checkStack(ctx, user, selected, info, false, adopted, nil, false)
	if err != nil {
		return nil, stackEditErr(stackContextErr(ctx, err))
	}
	if checked.failCode != "" {
		return nil, stackErr(checked.failCode, nil, &StackFailure{Findings: checked.findings, MissingImages: checked.missing})
	}
	// An import takes over what runs; it does not accept a definition that
	// needs a new external network first.
	var missing []StackFinding
	for _, n := range checked.networks.plans {
		if n.external() {
			missing = append(missing, StackFinding{Code: CodeNetworkExternalMissing, Path: stackResourcePath("networks", n.Key)})
		}
	}
	if len(missing) != 0 {
		return nil, stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: missing})
	}
	if !adopted.matches(checked.inv) {
		return nil, editErr(ErrCodeConflict, nil)
	}
	for _, svc := range checked.services {
		if svc.old == nil || svc.old.revision == "" {
			return nil, editErr(ErrCodeStackUnsupported, nil)
		}
		if snapshot := snapshots[svc.name]; snapshot != nil &&
			snapshot.Revision != svc.old.revision {
			return nil, editErr(ErrCodeConflict, nil)
		}
		switch svc.old.state {
		case "running", "exited", "created":
		default:
			return nil, stackErr(ErrCodeStackServiceState, nil, &StackFailure{Service: svc.name, State: stackStateCode(svc.old.state)})
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, stackContextErr(ctx, err)
	}
	if err := st.canCreate(name); err != nil {
		return nil, err
	}
	now := s.now().UTC()
	meta := &stackMetadata{
		Version: 1, Name: name, CreatedAt: now, CreatedBy: user, DraftRevision: stackRevision(raw),
		DraftSavedAt: now, DraftSavedBy: user, DeployedServices: []deployedStackService{}, Adopted: adopted,
	}
	defer s.stackList.invalidate()
	if err := st.writeImportedStack(meta, raw); err != nil {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	res := &StackImportResult{Revision: meta.DraftRevision, Findings: findings}
	res.EnvFiles, res.EnvFilesTruncated = boundStackEnvFiles(envFiles)
	return res, nil
}

// discoverStackAdoption verifies Compose ownership and matches the project's
// current service set and project resources to the uploaded definition.
func (s *Service) discoverStackAdoption(ctx context.Context, def *StackDefinition) (*stackAdoption, error) {
	inv, err := s.readStackInventoryWithAdoption(ctx, def.Name, nil, true)
	if err != nil {
		return nil, err
	}
	if len(inv.containers) == 0 {
		return nil, editErr(ErrCodeStackNotFound, nil)
	}
	for name, service := range def.Services {
		if _, live := inv.containers[name]; !live && len(service.Profiles) == 0 {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
	}
	a := &stackAdoption{Containers: map[string]string{}, Networks: map[string]string{}, Volumes: map[string]string{}}
	for service, row := range inv.containers {
		svc, exists := def.Services[service]
		if !exists || stackContainerName(row) != svc.Spec.Name || !isPrimaryComposeContainer(row.Labels) {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		a.Containers[service] = row.ID
	}
	for _, network := range inv.networks {
		key := network.Labels[composeNetworkLabel]
		if def.Networks[key].Name != network.Name || network.Name == "" {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		a.Networks[network.Name] = network.ID
	}
	for _, volume := range inv.volumes {
		key := volume.Labels[composeVolumeLabel]
		if def.Volumes[key].Name != volume.Name || volume.Name == "" {
			return nil, editErr(ErrCodeStackAmbiguous, nil)
		}
		raw, err := s.Engine.VolumeInspect(ctx, volume.Name)
		if err != nil {
			return nil, editErr(ErrCodeDockerUnavailable, err)
		}
		var info VolumeInfo
		if json.Unmarshal(raw, &info) != nil || info.Name != volume.Name || !maps.Equal(info.Labels, volume.Labels) {
			return nil, editErr(ErrCodeConflict, nil)
		}
		hash, ok := stackVolumeFingerprint(&info)
		if !ok {
			return nil, editErr(ErrCodeStackUnsupported, nil)
		}
		a.Volumes[volume.Name] = hash
	}
	if !a.valid() {
		return nil, editErr(ErrCodeStackAmbiguous, nil)
	}
	return a, nil
}

func (a *stackAdoption) matches(inv *stackInventory) bool {
	if len(a.Containers) != len(inv.containers) || len(a.Networks) != len(inv.networks) || len(a.Volumes) != len(inv.volumes) {
		return false
	}
	for service, id := range a.Containers {
		if inv.containers[service].ID != id {
			return false
		}
	}
	return true
}

func stackVolumeFingerprint(v *VolumeInfo) (string, bool) {
	created, err := time.Parse(time.RFC3339, v.CreatedAt)
	if err != nil || created.IsZero() || v.Mountpoint == "" || v.Scope != "local" {
		return "", false
	}
	return hashJSON(v), true
}

func isStackVolumeFingerprint(v *VolumeInfo, expected string) bool {
	actual, ok := stackVolumeFingerprint(v)
	return ok && actual == expected
}

// writeImportedStack publishes a complete draft and its adoption record as a
// single directory rename. Before publication the helper keeps it invisible.
func (st *stackStore) writeImportedStack(meta *stackMetadata, raw []byte) error {
	temp := ".import-" + randomToken(16)
	if err := st.root.Mkdir(temp, 0o700); err != nil {
		return err
	}
	defer st.cleanImportTemp(temp)
	root, err := checkedStackRoot(st.root, temp, true)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := writeStackDraft(root, meta, raw); err != nil {
		return err
	}
	if err := st.root.Rename(temp, meta.Name); err != nil {
		return err
	}
	return (&stateStore{root: st.root}).syncDir(".")
}

// cleanImportTemp removes only private import staging directories and the
// files this transaction can write. It is also called during startup.
func (st *stackStore) cleanImportTemp(name string) {
	root, err := checkedStackRoot(st.root, name, true)
	if err != nil {
		return
	}
	defer root.Close()
	entries, err := stackEntries(root)
	if err != nil || slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		name := entry.Name()
		if name != stackDraftFile && name != stackMetadataFile && !reTempFile.MatchString(name) {
			return true
		}
		_, err := stackFileInfo(root, name)
		return err != nil
	}) {
		return
	}
	for _, entry := range entries {
		if err := root.Remove(entry.Name()); err != nil {
			st.log.Warn("remove stack import temporary file", "error", err)
			return
		}
	}
	if err := st.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		st.log.Warn("remove stack import temporary directory", "error", err)
	}
}
