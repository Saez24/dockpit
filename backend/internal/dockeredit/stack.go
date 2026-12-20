package dockeredit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Stack audit and confirmation kinds use different values so a discard
// confirmation cannot authorize an apply job.
const (
	KindStack = "stack"
	// KindStackUpdate is the image update of a stack (container-update
	// spec §9).
	KindStackUpdate  = "stack_update"
	KindStackDiscard = "stack_discard"
)

// Stack operation codes are mapped to fixed statuses by helperapi.
const (
	ErrCodeStackUnavailable = "stack_unavailable"
	ErrCodeStackNotFound    = "stack_not_found"
	ErrCodeStackStorage     = "stack_storage_invalid"
	ErrCodeStackExists      = "stack_exists"
	ErrCodeStackRevision    = "stack_revision_conflict"
	ErrCodeStackForeign     = "stack_name_foreign"
	ErrCodeStackAmbiguous   = "stack_state_ambiguous"
	ErrCodeStackInvalid     = "stack_invalid"
	ErrCodeStackLimit       = "stack_limit"
	ErrCodeStackDeployed    = "stack_deployed"
	ErrCodeStackUnsupported = "stack_unsupported"
	ErrCodeYAMLInvalid      = "yaml_invalid"
)

// MaxStackSaveBody permits the maximum YAML length even with JSON escapes.
const MaxStackSaveBody = 1600 << 10

// StackFinding describes a rejected field or a notice using source coordinates.
// RelatedLine identifies the first occurrence of a duplicate mapping key.
type StackFinding struct {
	Code        string `json:"code"`
	Path        string `json:"path"`
	Line        int    `json:"line"`
	Column      int    `json:"column"`
	Service     string `json:"service,omitempty"`
	RelatedLine int    `json:"relatedLine,omitempty"`
	// Structural reports a failure in stages 1–3, which forbids saving a draft.
	Structural bool `json:"-"`
}

// Advisory reports whether the finding permits use of the parsed stack.
func (f StackFinding) Advisory() bool {
	return f.Code == "version_obsolete" || f.Code == CodeNetworkExternalCreate
}

// StackSaveRequest contains a draft and its expected previous revision.
type StackSaveRequest struct {
	YAML         string
	BaseRevision string
	// ProjectDirectory is nil to keep the stored one and "" to remove it.
	ProjectDirectory *string
}

// DecodeStackSave strictly reads the save body without parsing YAML.
func DecodeStackSave(r io.Reader) (*StackSaveRequest, error) {
	var wire struct {
		YAML             *string `json:"yaml"`
		BaseRevision     string  `json:"baseRevision"`
		ProjectDirectory *string `json:"projectDirectory"`
	}
	if err := decodeStrict(r, MaxStackSaveBody, &wire); err != nil {
		return nil, err
	}
	if wire.YAML == nil || wire.BaseRevision != "" && !reStackRevision.MatchString(wire.BaseRevision) ||
		wire.ProjectDirectory != nil && len(*wire.ProjectDirectory) > maxStackBodyDirectory {
		return nil, fmt.Errorf("%w: stack save fields", ErrSpec)
	}
	return &StackSaveRequest{YAML: *wire.YAML, BaseRevision: wire.BaseRevision, ProjectDirectory: wire.ProjectDirectory}, nil
}

// stackRate limits each user's requests in a rolling one-minute interval.
type stackRate struct {
	mu    sync.Mutex
	users map[string][]time.Time
}

func (rate *stackRate) allow(user string, now time.Time, limit int) bool {
	rate.mu.Lock()
	defer rate.mu.Unlock()
	if rate.users == nil {
		rate.users = make(map[string][]time.Time)
	}
	cutoff := now.Add(-time.Minute)
	for name, times := range rate.users {
		if !times[len(times)-1].After(cutoff) {
			delete(rate.users, name)
		}
	}
	times := rate.users[user]
	for len(times) > 0 && !times[0].After(cutoff) {
		times = times[1:]
	}
	if len(times) >= limit {
		return false
	}
	rate.users[user] = append(times, now)
	return true
}

// StackAvailable reports whether the verified stacks root opened at startup.
func (s *Service) StackAvailable() bool { return s != nil && s.stacks != nil }

// BeginStackSave applies the rate and journal gates before the YAML parser.
func (s *Service) BeginStackSave(user string) error {
	if !s.stackSaves.allow(user, s.now(), 20) {
		return editErr(ErrCodeRateLimited, nil)
	}
	if !s.StackAvailable() {
		return editErr(ErrCodeStackUnavailable, nil)
	}
	if s.stateBroken() {
		return editErr(ErrCodeBusy, nil)
	}
	return nil
}

// StackDraft is the saved draft projection of get.
type StackDraft struct {
	YAML     string    `json:"yaml"`
	Revision string    `json:"revision"`
	SavedAt  time.Time `json:"savedAt"`
	SavedBy  string    `json:"savedBy"`
}

// StackDeployment identifies the last successful deployment without its YAML.
type StackDeployment struct {
	Revision   string    `json:"revision"`
	DeployedAt time.Time `json:"deployedAt"`
	DeployedBy string    `json:"deployedBy"`
	Profiles   []string  `json:"profiles,omitempty"`
	// ProjectDirectory is the one the deployment used.
	ProjectDirectory string `json:"projectDirectory,omitempty"`
}

// StackDetails is the elevated response for one stack.
type StackDetails struct {
	Name                     string           `json:"name"`
	Draft                    *StackDraft      `json:"draft"`
	AvailableProfiles        []string         `json:"availableProfiles,omitempty"`
	Imported                 bool             `json:"imported,omitempty"`
	Deployed                 *StackDeployment `json:"deployed"`
	DraftDiffersFromDeployed bool             `json:"draftDiffersFromDeployed"`
	State                    string           `json:"state"`
	LastOutcome              string           `json:"lastOutcome"`
	ProjectDirectory         string           `json:"projectDirectory,omitempty"`
}

// GetStack returns the draft only if its file passes the storage checks.
// Broken metadata or inconsistent revisions are reported in the projection.
func (s *Service) GetStack(name string) (*StackDetails, error) {
	if !s.StackAvailable() {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := st.open(name)
	if err != nil {
		return nil, stackOpenError(err)
	}
	defer root.Close()
	meta, draft, err := st.load(root, name)
	s.observeStack(name, err)
	if errors.Is(err, errUntrustedStackFile) {
		return nil, editErr(ErrCodeStackStorage, err)
	}
	result := &StackDetails{Name: name, State: "ok"}
	if err != nil {
		result.State = "broken"
	}
	if draft != nil {
		result.Draft = &StackDraft{YAML: string(draft), Revision: stackRevision(draft)}
	}
	if meta != nil {
		result.Imported = meta.Adopted != nil
		result.ProjectDirectory = meta.ProjectDirectory
		if result.Draft != nil {
			result.Draft.SavedAt, result.Draft.SavedBy = meta.DraftSavedAt, meta.DraftSavedBy
		}
		if meta.DeployedAt != nil {
			result.Deployed = &StackDeployment{Revision: meta.DeployedRevision, DeployedAt: *meta.DeployedAt, DeployedBy: meta.DeployedBy, Profiles: meta.DeployedProfiles,
				ProjectDirectory: meta.DeployedProjectDirectory}
		}
		result.LastOutcome = meta.LastOutcome
	}
	if result.Draft != nil {
		result.DraftDiffersFromDeployed = result.Deployed == nil || result.Deployed.Revision != result.Draft.Revision
	}
	return result, nil
}

func stackOpenError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return editErr(ErrCodeStackNotFound, nil)
	}
	return editErr(ErrCodeStackStorage, err)
}

// observeStack updates the list cache when a YAML-reading operation
// observes a changed integrity state. The caller holds stacks.mu.
func (s *Service) observeStack(name string, err error) {
	st := s.stacks
	wasBroken := st.broken[name]
	if err != nil {
		st.broken[name] = true
		if !wasBroken {
			st.log.Warn("stack data failed integrity checks", "stack", name, "error", err)
		}
	} else {
		delete(st.broken, name)
	}
	if wasBroken != (err != nil) {
		s.stackList.invalidate()
	}
}

// SaveStack stores a structurally parsed draft. Host checks are deferred
// to preview. Call BeginStackSave before invoking the parser.
func (s *Service) SaveStack(ctx context.Context, user, name string, req *StackSaveRequest) (revision, deployedRevision string, err error) {
	return s.SaveStackAudited(ctx, user, name, req, nil)
}

// SaveStackAudited is [Service.SaveStack]; ev (may be nil) receives the old
// and new project directory, because the YAML revision does not change with
// it (EF-9).
func (s *Service) SaveStackAudited(ctx context.Context, user, name string, req *StackSaveRequest, ev *AuditEvent) (revision, deployedRevision string, err error) {
	if !s.StackAvailable() {
		return "", "", editErr(ErrCodeStackUnavailable, nil)
	}
	if !ValidStackName(name) || !reActor.MatchString(user) || req == nil {
		return "", "", editErr(ErrCodeInvalid, nil)
	}
	if len(req.YAML) > maxStackYAML || !utf8.ValidString(req.YAML) {
		return "", "", editErr(ErrCodeYAMLInvalid, nil)
	}
	if dir := req.ProjectDirectory; dir != nil && *dir != "" && !s.projectDirectoryAllowed(*dir) {
		return "", "", stackErr(ErrCodeStackInvalid, nil, &StackFailure{Findings: []StackFinding{projectDirectoryFinding()}})
	}
	st := s.stacks
	if req.BaseRevision == "" {
		// Docker is queried outside the storage mutex. Recheck the name
		// and limit under the mutex before creating the directory.
		st.mu.Lock()
		err := st.canCreate(name)
		st.mu.Unlock()
		if err != nil {
			return "", "", err
		}
		if err := s.checkForeignStack(ctx, name); err != nil {
			return "", "", err
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if s.stateBroken() {
		return "", "", editErr(ErrCodeBusy, nil)
	}
	now := s.now().UTC()
	root, meta, err := s.prepareStackSave(name, user, req.BaseRevision, now)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	raw := []byte(req.YAML)
	// Every save, also one that only moves the project directory, makes the
	// actor the author (EF-7a).
	meta.DraftRevision, meta.DraftSavedAt, meta.DraftSavedBy = stackRevision(raw), now, user
	previous := meta.ProjectDirectory
	if req.ProjectDirectory != nil {
		meta.ProjectDirectory = *req.ProjectDirectory
	}
	if ev != nil {
		ev.ProjectDirectoryOld, ev.ProjectDirectory = previous, meta.ProjectDirectory
	}
	if err := writeStackDraft(root, meta, raw); err != nil {
		s.observeStack(name, err)
		return "", "", editErr(ErrCodeStackStorage, err)
	}
	delete(st.broken, name)
	s.stackList.invalidate()
	return meta.DraftRevision, meta.DeployedRevision, nil
}

func (st *stackStore) canCreate(name string) error {
	// Reserve the editor route for new stacks while keeping existing state recoverable.
	if name == "new" {
		return editErr(ErrCodeInvalid, nil)
	}
	entry, err := st.root.Lstat(name)
	if err == nil {
		if !stackEntryOK(entry, true, false) {
			return editErr(ErrCodeStackStorage, nil)
		}
		root, err := st.open(name)
		if err != nil {
			return stackOpenError(err)
		}
		_, _, err = st.load(root, name)
		_ = root.Close()
		if err != nil {
			return editErr(ErrCodeStackStorage, err)
		}
		return editErr(ErrCodeStackExists, nil)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return editErr(ErrCodeStackStorage, err)
	}
	entries, err := stackEntries(st.root)
	if err != nil {
		return editErr(ErrCodeStackStorage, err)
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			count++
		}
	}
	if count >= maxStackCount {
		return editErr(ErrCodeStackLimit, nil)
	}
	return nil
}

func (s *Service) prepareStackSave(name, user, baseRevision string, now time.Time) (*os.Root, *stackMetadata, error) {
	st := s.stacks
	if baseRevision == "" {
		if err := st.canCreate(name); err != nil {
			return nil, nil, err
		}
		if err := st.root.Mkdir(name, 0o700); err != nil {
			return nil, nil, editErr(ErrCodeStackStorage, err)
		}
		if err := (&stateStore{root: st.root}).syncDir("."); err != nil {
			return nil, nil, editErr(ErrCodeStackStorage, err)
		}
		root, err := st.open(name)
		if err != nil {
			return nil, nil, stackOpenError(err)
		}
		return root, &stackMetadata{
			Version: 1, Name: name, CreatedAt: now, CreatedBy: user,
			DeployedServices: []deployedStackService{},
		}, nil
	}
	root, err := st.open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, editErr(ErrCodeStackRevision, nil)
	}
	if err != nil {
		return nil, nil, stackOpenError(err)
	}
	meta, _, err := st.load(root, name)
	s.observeStack(name, err)
	if err != nil {
		_ = root.Close()
		return nil, nil, editErr(ErrCodeStackStorage, err)
	}
	if meta.DraftRevision != baseRevision {
		_ = root.Close()
		return nil, nil, editErr(ErrCodeStackRevision, nil)
	}
	return root, meta, nil
}

// writeStackDraft commits the YAML first, then its metadata. An interrupted
// write between the two renames is detected by the draft hash on next read.
func writeStackDraft(root *os.Root, meta *stackMetadata, raw []byte) error {
	data, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("encode stack metadata: %w", err)
	}
	st := &stateStore{root: root}
	if err := st.writeAtomic(".", stackDraftFile, raw); err != nil {
		return err
	}
	return st.writeAtomic(".", stackMetadataFile, data)
}

// checkForeignStack checks all Docker resource kinds before a new stack is created.
func (s *Service) checkForeignStack(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := s.checkEngineSupport(ctx); err != nil {
		if errors.Is(err, errEngineUnsupported) {
			return editErr(ErrCodeStackUnsupported, nil)
		}
		return editErr(ErrCodeDockerUnavailable, nil)
	}
	found, err := s.stackResourcesMatch(ctx, composeProjectLabel+"="+name, func(labels map[string]string) bool {
		return labels[dockpitStackLabel] != name
	})
	if err != nil {
		return editErr(ErrCodeDockerUnavailable, err)
	}
	if found {
		return editErr(ErrCodeStackForeign, nil)
	}
	return nil
}

// stackResourcesMatch checks the three fixed, independently filtered lists.
func (s *Service) stackResourcesMatch(ctx context.Context, filter string, match func(map[string]string) bool) (bool, error) {
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return false, errors.New("stack engine unavailable")
	}
	key, value, _ := strings.Cut(filter, "=")
	check := func(labels map[string]string) (bool, error) {
		if labels[key] != value {
			return false, errors.New("resource did not match the requested label")
		}
		return match(labels), nil
	}
	containers, err := engine.ContainersByLabel(ctx, filter)
	if err != nil {
		return false, err
	}
	for _, item := range containers {
		if matched, err := check(item.Labels); matched || err != nil {
			return matched, err
		}
	}
	for _, lookup := range []func(context.Context, ...string) ([]StackResource, error){engine.NetworksByLabel, engine.VolumesByLabel} {
		resources, err := lookup(ctx, filter)
		if err != nil {
			return false, err
		}
		for _, item := range resources {
			if matched, err := check(item.Labels); matched || err != nil {
				return matched, err
			}
		}
	}
	return false, nil
}
