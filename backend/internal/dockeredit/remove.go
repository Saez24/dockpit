package dockeredit

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Single container removal (docs/specs/container-remove.md). The helper
// removes one stopped container after a preview and a typed-name
// confirmation. Volumes, bind sources, images and networks always stay.

// KindRemove is the audit and plan kind of the remove operations.
const KindRemove = "remove"

// Error codes of the remove operations (spec §9). They never carry Docker
// raw text.
const (
	ErrCodeRemoveUnavailable = "remove_unavailable"
	ErrCodeRemoveUnsupported = "remove_unsupported"
	ErrCodeRemoveRefused     = "remove_refused"
	ErrCodeRemoveTimeout     = "remove_timeout"
	ErrCodeNotStopped        = "container_not_stopped"
	ErrCodeEditInProgress    = CodeEditInProgress
	ErrCodeDockerUnavailable = "docker_unavailable"
	ErrCodeDockerError       = "docker_error"
	// ErrCodeInternal is a programming error, e.g. an ID that fails the
	// check right before the request (RC-7); 500 internal.
	ErrCodeInternal = "internal"
)

// Preview warnings of the remove operation (spec §4.1). The set is closed;
// dockpitd passes no other code.
const (
	WarnWritableLayerLost     = "writable_layer_lost"
	WarnWritableLayerUnknown  = "writable_layer_unknown"
	WarnAnonymousOrphaned     = "anonymous_volumes_orphaned"
	WarnNetworkDependents     = "network_dependents"
	WarnDependentsUnknown     = "dependents_unknown"
	WarnBackupBecomesOrphan   = "backup_becomes_orphan"
	WarnIsBackup              = "is_backup"
	WarnRestartPolicySet      = "restart_policy_set"
	RemoveOutcomeRemoved      = "removed"
	RemoveOutcomeAlreadyGone  = "already_gone"
	removeOutcomeStarted      = "started"
	noteNameMismatch          = "name_mismatch"
	noteDockerConflict        = "docker_conflict"
	noteVerifiedAfterTimeout  = "verified_after_timeout"
	noteRemovalInProgress     = "removal_in_progress"
	noteOutcomeUnknown        = "outcome_unknown"
	noteBackupListStale       = "backup_list_stale"
	removeCrashPoint          = "remove:delete"
	removeDependentsMax       = MaxRemoveDependents
	removeListMaxBytes        = 8 << 20
	removeListMaxEntries      = 4096
	removeSizeSuspension      = time.Minute
	removeSizeSuspendedMaxIDs = 64
)

// Limits of the impact lists of a preview (spec §4.1, RC-6). A list cut
// to its limit sets its ...Truncated flag.
const (
	// MaxRemoveImpactList bounds bindMounts, namedVolumes,
	// anonymousVolumes and networks.
	MaxRemoveImpactList = 256
	// MaxRemoveDependents bounds dependents.
	MaxRemoveDependents = 32
)

// RemoveWarnings is the closed set of preview warnings in display order.
var RemoveWarnings = []string{
	WarnIsBackup, WarnBackupBecomesOrphan, WarnWritableLayerLost, WarnWritableLayerUnknown,
	WarnAnonymousOrphaned, WarnNetworkDependents, WarnDependentsUnknown, WarnRestartPolicySet,
}

// RemovableStates are the container states a removal accepts (spec §1).
var RemovableStates = []string{"exited", "created", "dead"}

// Timings of the remove operations (spec §8, RM-5).
const (
	// RemovePreviewBudget bounds the whole preview, the lock inspect and
	// the size query included. It stays below the 15 s edit client of
	// dockpitd.
	RemovePreviewBudget = 13 * time.Second
	removeStepTimeout   = 5 * time.Second  // preview: supported, inspect
	removeListTimeout   = 3 * time.Second  // preview: container list
	removePrecheck      = 8 * time.Second  // remove: supported + inspect
	removeCallTimeout   = 30 * time.Second // remove: DELETE, detached
	removeVerifyTimeout = 5 * time.Second  // remove: inspect after an unclear DELETE, detached
	removeBackupTimeout = time.Second      // remove: backup list, local

	// RemoveBudget is the longest a remove can take in the helper.
	RemoveBudget = lockInspectTimeout + removePrecheck + removeCallTimeout + removeVerifyTimeout + removeBackupTimeout
)

var (
	// reRemoveName is the Docker name of a removable container as inspect
	// reports it (leading slash).
	reRemoveName = regexp.MustCompile(`^/[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	// reComposeProject is the Compose project name rule (RM-4).
	reComposeProject = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
)

// ValidComposeProject reports whether p may be shown as Compose project
// name (RM-4); other values are left out of the findings.
func ValidComposeProject(p string) bool { return reComposeProject.MatchString(p) }

// StackManaged reports whether labels mark a Compose or Swarm container
// (spec §5.2, RM-7). Compose wins over Swarm. project is the Compose
// project label, set only when it passes [ValidComposeProject].
//
//   - compose_managed: the key com.docker.compose.project exists, even
//     with an empty value (this covers "docker compose run" leftovers);
//   - swarm_managed: a key with the prefix com.docker.swarm. or the key
//     com.docker.stack.namespace.
func StackManaged(labels map[string]string) (code, project string, ok bool) {
	code, _, project, ok = stackLabel(labels)
	return code, project, ok
}

// stackLabel is [StackManaged] plus the label key that decided the
// finding: com.docker.compose.project for Compose, for Swarm the
// lexicographically smallest matching key, so the path that edit reports
// does not depend on map iteration order (RM-18).
func stackLabel(labels map[string]string) (code, key, project string, ok bool) {
	if p, found := labels[composeProjectLabel]; found {
		if !ValidComposeProject(p) {
			p = ""
		}
		return CodeComposeManaged, composeProjectLabel, p, true
	}
	for k := range labels {
		if swarmLabelKey(k) && (key == "" || k < key) {
			key = k
		}
	}
	if key == "" {
		return "", "", "", false
	}
	return CodeSwarmManaged, key, "", true
}

// swarmLabelKey reports whether a label key marks a Swarm container: the
// prefix com.docker.swarm. or the key com.docker.stack.namespace. The
// comparison is exact on purpose: Docker sets and reads these labels
// case-sensitively, so it must not follow the case-insensitive
// [reservedLabelKey].
func swarmLabelKey(k string) bool {
	return strings.HasPrefix(k, "com.docker.swarm.") || k == "com.docker.stack.namespace"
}

// RemoveMount is one entry of Mounts[] as the remove operation reads it.
type RemoveMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}

// RemoveInspect is the narrow view of GET /containers/{id}/json that the
// remove operations read (spec §6.1). Binds and HostConfig.Mounts only
// tell named from anonymous volumes; they are not part of the
// fingerprint.
type RemoveInspect struct {
	ID      string `json:"Id"`
	Name    string `json:"Name"`
	Created string `json:"Created"`
	Image   string `json:"Image"`
	Config  struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Status     string `json:"Status"`
		Running    bool   `json:"Running"`
		Paused     bool   `json:"Paused"`
		Restarting bool   `json:"Restarting"`
		Dead       bool   `json:"Dead"`
		Pid        int    `json:"Pid"`
		ExitCode   int    `json:"ExitCode"`
		StartedAt  string `json:"StartedAt"`
		FinishedAt string `json:"FinishedAt"`
	} `json:"State"`
	RestartCount int `json:"RestartCount"`
	HostConfig   struct {
		NetworkMode   string `json:"NetworkMode"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
		Binds  []string `json:"Binds"`
		Mounts []struct {
			Source string `json:"Source"`
		} `json:"Mounts"`
	} `json:"HostConfig"`
	Mounts          []RemoveMount `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]struct {
			NetworkID string `json:"NetworkID"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// ParseRemoveInspect decodes an inspect document of at most
// [MaxInspectSize] bytes. Id must be a full 64-hex ID and Name a Docker
// name with leading slash; anything else is an unusable document.
func ParseRemoveInspect(data []byte) (*RemoveInspect, error) {
	if len(data) > MaxInspectSize {
		return nil, fmt.Errorf("%w: larger than %d bytes", ErrInspect, MaxInspectSize)
	}
	var in RemoveInspect
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInspect, err)
	}
	if !reHex64.MatchString(in.ID) || !reRemoveName.MatchString(in.Name) || in.State.Status == "" {
		return nil, fmt.Errorf("%w: id, name or state missing", ErrInspect)
	}
	return &in, nil
}

// ContainerName is Name without the leading slash.
func (in *RemoveInspect) ContainerName() string { return strings.TrimPrefix(in.Name, "/") }

// Stopped reports whether the container is in a removable state: status
// exited, created or dead and neither running, paused nor restarting.
func (in *RemoveInspect) Stopped() bool {
	st := in.State
	return slices.Contains(RemovableStates, st.Status) && !st.Running && !st.Paused && !st.Restarting
}

// blockingState is the state reported with container_not_stopped: one of
// running, paused, restarting, removing, or "" when none applies.
func (in *RemoveInspect) blockingState() string {
	st := in.State
	switch {
	case slices.Contains([]string{"running", "paused", "restarting", "removing"}, st.Status):
		return st.Status
	case st.Paused:
		return "paused"
	case st.Restarting:
		return "restarting"
	case st.Running:
		return "running"
	}
	return ""
}

// Fingerprint returns the base64url SHA-256 over the canonical JSON of
// the fields that identify the previewed state (spec §6.1): Id, Name,
// Created, Image, State.Status, StartedAt, FinishedAt, RestartCount, the
// sorted mounts and a hash of the labels. It does not depend on the order
// of keys or mounts in the document.
func (in *RemoveInspect) Fingerprint() (string, error) {
	labels, err := json.Marshal(in.Config.Labels) // map keys are sorted
	if err != nil {
		return "", fmt.Errorf("encode labels: %w", err)
	}
	lh := sha256.Sum256(labels)
	mounts := slices.Clone(in.Mounts)
	slices.SortFunc(mounts, func(a, b RemoveMount) int {
		return cmp.Or(cmp.Compare(a.Destination, b.Destination), cmp.Compare(a.Type, b.Type),
			cmp.Compare(a.Name, b.Name), cmp.Compare(a.Source, b.Source), boolCompare(a.RW, b.RW))
	})
	if mounts == nil {
		mounts = []RemoveMount{}
	}
	doc, err := json.Marshal(struct {
		ID           string        `json:"id"`
		Name         string        `json:"name"`
		Created      string        `json:"created"`
		Image        string        `json:"image"`
		Status       string        `json:"status"`
		StartedAt    string        `json:"startedAt"`
		FinishedAt   string        `json:"finishedAt"`
		RestartCount int           `json:"restartCount"`
		Mounts       []RemoveMount `json:"mounts"`
		Labels       string        `json:"labels"`
	}{in.ID, in.Name, in.Created, in.Image, in.State.Status, in.State.StartedAt, in.State.FinishedAt,
		in.RestartCount, mounts, hex.EncodeToString(lh[:])})
	if err != nil {
		return "", fmt.Errorf("encode fingerprint: %w", err)
	}
	sum := sha256.Sum256(doc)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

// RemoveBind is a bind mount in the preview; the paths come unchanged from
// the inspect and are never opened or resolved (RM-E7).
type RemoveBind struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly"`
}

// RemoveVolume is a named or anonymous volume in the preview.
type RemoveVolume struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// RemoveNetwork is a network the container is attached to.
type RemoveNetwork struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// RemoveImpact is what stays and what is lost (spec §4.1). Each list holds
// at most [MaxRemoveImpactList] entries (dependents [MaxRemoveDependents]);
// a list cut to its limit sets its ...Truncated flag, which is omitted
// when false (RC-6).
type RemoveImpact struct {
	// WritableLayerBytes is SizeRw; nil when it could not be read.
	WritableLayerBytes        *int64          `json:"writableLayerBytes"`
	BindMounts                []RemoveBind    `json:"bindMounts"`
	BindMountsTruncated       bool            `json:"bindMountsTruncated,omitempty"`
	NamedVolumes              []RemoveVolume  `json:"namedVolumes"`
	NamedVolumesTruncated     bool            `json:"namedVolumesTruncated,omitempty"`
	AnonymousVolumes          []RemoveVolume  `json:"anonymousVolumes"`
	AnonymousVolumesTruncated bool            `json:"anonymousVolumesTruncated,omitempty"`
	Networks                  []RemoveNetwork `json:"networks"`
	NetworksTruncated         bool            `json:"networksTruncated,omitempty"`
	Dependents                []string        `json:"dependents"`
	DependentsTruncated       bool            `json:"dependentsTruncated,omitempty"`
}

// capList returns l cut to [MaxRemoveImpactList] entries (never nil) and
// whether it was cut.
func capList[T any](l []T) ([]T, bool) {
	if len(l) > MaxRemoveImpactList {
		return l[:MaxRemoveImpactList:MaxRemoveImpactList], true
	}
	return nonNil(l), false
}

// RemoveBackup describes a listed backup container (warning is_backup).
type RemoveBackup struct {
	OriginalName string    `json:"originalName"`
	KeepUntil    time.Time `json:"keepUntil"`
}

// RemovePreviewResult is the preview response (spec §4.1). It carries no
// env values, label values, command or entrypoint.
type RemovePreviewResult struct {
	ConfirmNonce   string        `json:"confirmNonce"`
	ExpiresAt      time.Time     `json:"expiresAt"`
	ConfirmName    string        `json:"confirmName"`
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	Image          string        `json:"image"`
	ImageID        string        `json:"imageId"`
	State          string        `json:"state"`
	ExitCode       *int          `json:"exitCode,omitempty"`
	CreatedAt      string        `json:"createdAt,omitempty"`
	FinishedAt     string        `json:"finishedAt,omitempty"`
	DockpitManaged bool          `json:"dockpitManaged"`
	Backup         *RemoveBackup `json:"backup"`
	// OrphanedBackup is the name of the backup whose newId this container
	// is (warning backup_becomes_orphan); the warning text names it.
	OrphanedBackup string       `json:"orphanedBackup,omitempty"`
	Impact         RemoveImpact `json:"impact"`
	Warnings       []string     `json:"warnings"`
	Calls          []string     `json:"calls"`
}

// removeView is what preview and remove derive from one inspect.
type removeView struct {
	binds   []RemoveBind
	named   []RemoveVolume
	anon    []RemoveVolume
	mounts  []AuditMount
	imageID string
}

// view classifies the mounts. A volume is anonymous when its name is 64
// hex digits and neither HostConfig.Binds nor HostConfig.Mounts names it
// (logic of edit spec §6.5); this is display only.
func (in *RemoveInspect) view() removeView {
	explicit := map[string]bool{}
	for _, b := range in.HostConfig.Binds {
		src, _, _ := strings.Cut(b, ":")
		explicit[src] = true
	}
	for _, m := range in.HostConfig.Mounts {
		explicit[m.Source] = true
	}
	var v removeView
	for _, m := range in.Mounts {
		switch m.Type {
		case "bind":
			v.binds = append(v.binds, RemoveBind{Source: m.Source, Target: m.Destination, ReadOnly: !m.RW})
			v.mounts = append(v.mounts, AuditMount{Kind: "bind", Source: m.Source, Target: m.Destination})
		case "volume":
			if reHex64.MatchString(m.Name) && !explicit[m.Name] {
				v.anon = append(v.anon, RemoveVolume{Name: m.Name, Target: m.Destination})
				v.mounts = append(v.mounts, AuditMount{Kind: "anon", Source: m.Name, Target: m.Destination})
				continue
			}
			v.named = append(v.named, RemoveVolume{Name: m.Name, Target: m.Destination})
			v.mounts = append(v.mounts, AuditMount{Kind: "volume", Source: m.Name, Target: m.Destination})
		}
	}
	byTarget := func(a, b RemoveVolume) int { return cmp.Compare(a.Target, b.Target) }
	slices.SortFunc(v.binds, func(a, b RemoveBind) int { return cmp.Compare(a.Target, b.Target) })
	slices.SortFunc(v.named, byTarget)
	slices.SortFunc(v.anon, byTarget)
	slices.SortFunc(v.mounts, func(a, b AuditMount) int { return cmp.Compare(a.Target, b.Target) })
	if reImageID.MatchString(in.Image) {
		v.imageID = in.Image
	}
	return v
}

// dependentsOf returns the names of the containers in list that share the
// network namespace of the container id/name (NetworkMode container:<id>
// or container:<name>), sorted, at most [removeDependentsMax]. Names that
// break the Docker name rule are left out.
func dependentsOf(list []ContainerSummary, id, name string) (names []string, truncated bool) {
	for _, c := range list {
		if c.ID == id {
			continue
		}
		mode := c.HostConfig.NetworkMode
		target, ok := strings.CutPrefix(mode, "container:")
		if !ok || (target != id && (name == "" || target != name)) {
			continue
		}
		for _, n := range c.Names {
			if n := strings.TrimPrefix(n, "/"); reRemoveName.MatchString("/" + n) {
				names = append(names, n)
				break
			}
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > removeDependentsMax {
		return names[:removeDependentsMax], true
	}
	return names, false
}

// sizeSuspension remembers container IDs whose size query timed out; the
// next previews skip it for [removeSizeSuspension] (RM-15). At most
// [removeSizeSuspendedMaxIDs] IDs, the oldest are dropped first. The zero
// value is ready; it is safe for concurrent use.
type sizeSuspension struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func (z *sizeSuspension) suspended(id string, now time.Time) bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	t, ok := z.until[id]
	if ok && !now.Before(t) {
		delete(z.until, id)
		return false
	}
	return ok
}

func (z *sizeSuspension) suspend(id string, now time.Time) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.until == nil {
		z.until = map[string]time.Time{}
	}
	for k, t := range z.until {
		if !now.Before(t) {
			delete(z.until, k)
		}
	}
	for len(z.until) >= removeSizeSuspendedMaxIDs {
		oldest, first := "", time.Time{}
		for k, t := range z.until {
			if oldest == "" || t.Before(first) {
				oldest, first = k, t
			}
		}
		delete(z.until, oldest)
	}
	z.until[id] = now.Add(removeSizeSuspension)
}

// tryLockID adds id to the lock set unless it is already in it (RM-8). It
// reports whether this call set the lock; only then may the caller remove
// it again, so a lock set by a job or journal entry is never released by a
// removal.
func (s *Service) tryLockID(id string) bool {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	if s.jobs.ids[id] {
		return false
	}
	if s.jobs.ids == nil {
		s.jobs.ids = map[string]bool{}
	}
	s.jobs.ids[id] = true
	return true
}

// removeErr returns a classified remove failure with the audit outcome.
func removeErr(ev *AuditEvent, outcome, code string, err error, vs ...Violation) *Error {
	ev.Outcome = outcome
	for _, v := range vs {
		ev.Codes = append(ev.Codes, v.Code)
	}
	return editErr(code, err, vs...)
}

// removeSupported runs [Service.supported] and splits its failure into an
// unreachable Docker (docker_unavailable) and an unsupported one.
func (s *Service) removeSupported(ctx context.Context, ev *AuditEvent) *Error {
	_, err := s.supported(ctx)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrEngine) || errors.Is(err, ErrNotFound) {
		return removeErr(ev, "failed", ErrCodeDockerUnavailable, err)
	}
	return removeErr(ev, "unsupported", ErrCodeRemoveUnsupported, err)
}

// removeInspect reads and parses the container.
func (s *Service) removeInspect(ctx context.Context, id string, ev *AuditEvent, gone string) (*RemoveInspect, *Error) {
	raw, err := s.Engine.ContainerInspect(ctx, id, false)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, removeErr(ev, gone, ErrCodeNotFound, err)
	case err != nil:
		return nil, removeErr(ev, "failed", ErrCodeDockerUnavailable, err)
	}
	in, err := ParseRemoveInspect(raw)
	if err != nil {
		return nil, removeErr(ev, "unsupported", ErrCodeRemoveUnsupported, err)
	}
	if in.ID != id {
		return nil, removeErr(ev, "unsupported", ErrCodeRemoveUnsupported, errors.New("inspect returned another container"))
	}
	return in, nil
}

// removeChecks are the state and stack checks of preview step 8 and 9 and
// remove step 9.
func removeChecks(in *RemoveInspect, ev *AuditEvent) *Error {
	if !in.Stopped() {
		e := removeErr(ev, "not_stopped", ErrCodeNotStopped, fmt.Errorf("container state %q", in.State.Status))
		ev.Codes = append(ev.Codes, StateCode(in.State.Status))
		e.State = in.blockingState()
		return e
	}
	if code, project, ok := StackManaged(in.Config.Labels); ok {
		// The audit gets the code only, never the project name (RM-4).
		return removeErr(ev, "refused", ErrCodeRemoveRefused, nil, Violation{Code: code, Project: project})
	}
	return nil
}

// fillRemoveAudit sets the container fields of a remove audit event.
func fillRemoveAudit(ev *AuditEvent, in *RemoveInspect, v removeView) {
	ev.Name, ev.ImageOld, ev.ImageIDOld = in.ContainerName(), in.Config.Image, v.imageID
	ev.Mounts = v.mounts
}

// staticWarnings are the warnings that follow from the inspect alone.
func staticWarnings(in *RemoveInspect, v removeView) []string {
	var w []string
	if len(v.anon) > 0 {
		w = append(w, WarnAnonymousOrphaned)
	}
	if p := in.HostConfig.RestartPolicy.Name; p == "always" || p == "unless-stopped" || p == "on-failure" {
		w = append(w, WarnRestartPolicySet)
	}
	return w
}

// backupInfo looks id up in backups.json (read only, over os.Root).
func (s *Service) backupInfo(id string) (asBackup, asNew *BackupEntry, err error) {
	st := s.store()
	if st == nil {
		return nil, nil, errors.New("state directory not open")
	}
	list, err := st.backups()
	if err != nil {
		return nil, nil, err
	}
	for i := range list {
		if list[i].BackupID == id {
			asBackup = &list[i]
		}
		if list[i].NewID == id {
			asNew = &list[i]
		}
	}
	return asBackup, asNew, nil
}

// sortWarnings returns the distinct warnings in the order of
// [RemoveWarnings].
func sortWarnings(w []string) []string {
	out := []string{}
	for _, c := range RemoveWarnings {
		if slices.Contains(w, c) {
			out = append(out, c)
		}
	}
	return out
}

// RemovePreview runs the preview checks of spec §5.1 steps 3-12 (step 0,
// elevation, step 1, edit module present, and step 2, empty body, are the
// caller's) within [RemovePreviewBudget] and returns a single-use nonce
// bound to user, grant, container and fingerprint. The returned event is
// always set and bounded.
func (s *Service) RemovePreview(ctx context.Context, user string, grantHash [sha256.Size]byte, id string) (_ *RemovePreviewResult, ev *AuditEvent, _ error) {
	ev = &AuditEvent{Operation: "remove_preview", Kind: KindRemove, User: user, ContainerID: id}
	defer ev.Bound()
	if !reHex64.MatchString(id) {
		return nil, ev, removeErr(ev, "invalid", ErrCodeNotFound, errors.New("container id is not a full 64-hex id"))
	}
	ctx, cancel := context.WithTimeout(ctx, RemovePreviewBudget)
	defer cancel()

	// 3: rate and concurrency.
	release, err := s.removeGate.acquire(user, s.now())
	if err != nil {
		return nil, ev, removeErr(ev, "rate_limited", ErrCodeRateLimited, err)
	}
	defer release()
	// 4: journal readable.
	if s.stateBroken() {
		return nil, ev, removeErr(ev, "busy", ErrCodeBusy, errors.New("edit state unusable"))
	}
	// 5: API >= 1.44.
	sctx, scancel := context.WithTimeout(ctx, removeStepTimeout)
	e := s.removeSupported(sctx, ev)
	scancel()
	if e != nil {
		return nil, ev, e
	}
	// 6: inspect.
	ictx, icancel := context.WithTimeout(ctx, removeStepTimeout)
	in, e := s.removeInspect(ictx, id, ev, "failed")
	icancel()
	if e != nil {
		return nil, ev, e
	}
	v := in.view()
	fillRemoveAudit(ev, in, v)
	// 7: locks (LockedContainer bounds its own inspect, inside the budget).
	if s.Locked(id) || s.LockedContainer(ctx, id) {
		return nil, ev, removeErr(ev, "locked", ErrCodeEditInProgress, errors.New("container locked by an edit job or journal entry"))
	}
	// 8, 9: stopped, no stack.
	if e := removeChecks(in, ev); e != nil {
		return nil, ev, e
	}

	// 10: impact; failures here only add warnings.
	res := &RemovePreviewResult{
		ConfirmName: in.ContainerName(), ID: id, Name: in.ContainerName(), Image: in.Config.Image, ImageID: v.imageID,
		State: in.State.Status, CreatedAt: rfc3339(in.Created), FinishedAt: rfc3339(in.State.FinishedAt),
		Impact: RemoveImpact{Networks: []RemoveNetwork{}, Dependents: []string{}},
	}
	imp := &res.Impact
	imp.BindMounts, imp.BindMountsTruncated = capList(v.binds)
	imp.NamedVolumes, imp.NamedVolumesTruncated = capList(v.named)
	imp.AnonymousVolumes, imp.AnonymousVolumesTruncated = capList(v.anon)
	if in.State.Status == "exited" {
		code := in.State.ExitCode
		res.ExitCode = &code
	}
	_, res.DockpitManaged = in.Config.Labels[JobLabel]
	skipped := 0
	for _, name := range slices.Sorted(maps.Keys(in.NetworkSettings.Networks)) {
		nid := in.NetworkSettings.Networks[name].NetworkID
		if !reNetworkName.MatchString(name) || !reHex64.MatchString(nid) {
			skipped++
			continue
		}
		imp.Networks = append(imp.Networks, RemoveNetwork{Name: name, ID: nid})
	}
	if skipped > 0 {
		// RC-5: networks with an unusable name or ID are left out of the
		// preview (display only); the count goes to the helper log.
		s.log().Warn("remove preview: networks left out", "container", id, "count", skipped)
	}
	imp.Networks, imp.NetworksTruncated = capList(imp.Networks)
	warnings := staticWarnings(in, v)
	if asBackup, asNew, err := s.backupInfo(id); err != nil {
		s.log().Warn("remove preview: backup list unreadable", "error", err)
	} else {
		if asBackup != nil {
			res.Backup = &RemoveBackup{OriginalName: asBackup.OriginalName, KeepUntil: asBackup.KeepUntil.UTC()}
			ev.BackupName = asBackup.BackupName
			warnings = append(warnings, WarnIsBackup)
		}
		if asNew != nil {
			res.OrphanedBackup = asNew.BackupName
			warnings = append(warnings, WarnBackupBecomesOrphan)
		}
	}
	lctx, lcancel := context.WithTimeout(ctx, removeListTimeout)
	list, err := s.Engine.ContainerListMax(lctx, removeListMaxBytes)
	lcancel()
	if err != nil || len(list) > removeListMaxEntries {
		s.log().Warn("remove preview: dependents not checked", "container", id, "entries", len(list), "error", err)
		warnings = append(warnings, WarnDependentsUnknown)
	} else {
		res.Impact.Dependents, res.Impact.DependentsTruncated = dependentsOf(list, id, in.ContainerName())
		if res.Impact.Dependents == nil {
			res.Impact.Dependents = []string{}
		}
		if len(res.Impact.Dependents) > 0 {
			warnings = append(warnings, WarnNetworkDependents)
		}
	}
	res.Impact.WritableLayerBytes = s.removeWritableLayer(ctx, id)
	switch b := res.Impact.WritableLayerBytes; {
	case b == nil:
		warnings = append(warnings, WarnWritableLayerUnknown)
	case *b > 0:
		warnings = append(warnings, WarnWritableLayerLost)
	}
	res.Warnings = sortWarnings(warnings)
	ev.Codes = append(ev.Codes, res.Warnings...)
	line, err := RemoveCallLine(id)
	if err != nil {
		return nil, ev, removeErr(ev, "failed", ErrCodeInternal, err)
	}
	res.Calls = []string{line}

	// 11: fingerprint and nonce.
	fp, err := in.Fingerprint()
	if err != nil {
		return nil, ev, removeErr(ev, "unsupported", ErrCodeRemoveUnsupported, err)
	}
	plan := &Plan{Kind: KindRemove, User: user, GrantHash: grantHash, ContainerID: id, Name: in.ContainerName(), Revision: fp}
	res.ConfirmNonce, res.ExpiresAt, err = s.Nonces.Issue(plan, s.now())
	if err != nil {
		return nil, ev, removeErr(ev, "rate_limited", ErrCodeTooManyNonces, err)
	}
	res.ExpiresAt = res.ExpiresAt.UTC()
	// 12
	ev.Outcome = "success"
	return res, ev, nil
}

// removeWritableLayer reads SizeRw with the rest of the preview budget. After a
// timeout the query is suspended for this ID (RM-15).
func (s *Service) removeWritableLayer(ctx context.Context, id string) *int64 {
	if s.sizeSkip.suspended(id, s.now()) {
		return nil
	}
	raw, err := s.Engine.ContainerInspect(ctx, id, true)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			s.sizeSkip.suspend(id, s.now())
		}
		s.log().Warn("remove preview: size query failed", "container", id, "error", err)
		return nil
	}
	var doc struct {
		ID     string `json:"Id"`
		SizeRw *int64 `json:"SizeRw"`
	}
	if len(raw) > MaxInspectSize || json.Unmarshal(raw, &doc) != nil || doc.ID != id || doc.SizeRw == nil || *doc.SizeRw < 0 {
		return nil
	}
	return doc.SizeRw
}

// Remove removes the stopped container id after the checks of spec §6.3
// steps 3-14 (steps 0-2, elevation, edit module and body, are the
// caller's). A nil error means Docker removed it (204). The returned event
// is the end event; remove_start went to [Service.Audit] synchronously
// before the Docker call (RM-2). The event is nil only when the crash test
// seam stopped the operation.
func (s *Service) Remove(ctx context.Context, user string, grantHash [sha256.Size]byte, id string, req *ApplyRequest) (ev *AuditEvent, err error) {
	began := time.Now()
	ev = &AuditEvent{Operation: "remove", Kind: KindRemove, User: user, ContainerID: id}
	defer func() {
		if ev != nil {
			ev.DurationMS = time.Since(began).Milliseconds()
			ev.Bound()
		}
	}()
	if !reHex64.MatchString(id) || req == nil {
		return ev, removeErr(ev, "invalid", ErrCodeNotFound, errors.New("invalid remove request"))
	}
	// 3: the nonce is used up first, whatever follows.
	plan, err := s.Nonces.Take(req.ConfirmNonce, user, grantHash, KindRemove, id, s.now())
	if err != nil {
		return ev, removeErr(ev, "denied", ErrCodeDenied, err)
	}
	ev.Name = plan.Name
	// 4: byte-exact name; the typed name is never audited.
	if req.ConfirmName != plan.Name {
		ev.Note = noteNameMismatch
		return ev, removeErr(ev, "denied", ErrCodeDenied, errors.New("confirmation name mismatch"))
	}
	// 5
	if s.stateBroken() {
		return ev, removeErr(ev, "busy", ErrCodeBusy, errors.New("edit state unusable"))
	}
	// 6: the helper-wide job lock for the whole synchronous operation.
	if !s.jobs.run.TryLock() {
		return ev, removeErr(ev, "busy", ErrCodeBusy, errors.New("edit job lock held"))
	}
	defer s.jobs.run.Unlock()
	// 7: locks, then the own ID lock (RM-8).
	lctx, lcancel := context.WithTimeout(ctx, lockInspectTimeout)
	locked := s.Locked(id) || s.LockedContainer(lctx, id)
	lcancel()
	if locked || !s.tryLockID(id) {
		return ev, removeErr(ev, "locked", ErrCodeEditInProgress, errors.New("container locked by an edit job or journal entry"))
	}
	defer s.unlockIDs(id)

	// 8, 9 on the request context with their own deadline.
	pctx, pcancel := context.WithTimeout(ctx, removePrecheck)
	defer pcancel()
	if e := s.removeSupported(pctx, ev); e != nil {
		return ev, e
	}
	in, e := s.removeInspect(pctx, id, ev, RemoveOutcomeAlreadyGone)
	if e != nil {
		if e.Code == ErrCodeNotFound {
			ev.Note = joinNotes(ev.Note, s.dropBackupEntry(id))
		}
		return ev, e
	}
	pcancel()
	v := in.view()
	fillRemoveAudit(ev, in, v)
	fp, err := in.Fingerprint()
	if err != nil || fp != plan.Revision {
		return ev, removeErr(ev, "conflict", ErrCodeConflict, errors.New("container changed since the preview"))
	}
	if e := removeChecks(in, ev); e != nil {
		return ev, e
	}
	warnings := staticWarnings(in, v)
	if asBackup, asNew, err := s.backupInfo(id); err == nil {
		if asBackup != nil {
			ev.BackupName = asBackup.BackupName
			warnings = append(warnings, WarnIsBackup)
		}
		if asNew != nil {
			warnings = append(warnings, WarnBackupBecomesOrphan)
		}
	}
	ev.Codes = append(ev.Codes, sortWarnings(warnings)...)

	// 10: remove_start, written before Docker is called (RM-2).
	start := *ev
	start.Operation, start.Outcome, start.DurationMS = "remove_start", removeOutcomeStarted, 0
	s.audit(start)
	if s.crashAt(removeCrashPoint) {
		ev = nil // a crash leaves no end event
		return nil, errCrash
	}

	// 11: detached from the request, so a client that gives up never
	// leaves an unclear state without an end event.
	cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), removeCallTimeout)
	err = s.Engine.ContainerRemoveKeepVolumes(cctx, id)
	ccancel()

	// 12: outcome.
	switch {
	case err == nil:
		ev.Outcome = RemoveOutcomeRemoved
	case errors.Is(err, ErrNotFound):
		ev.Outcome = RemoveOutcomeAlreadyGone
		err = editErr(ErrCodeNotFound, err)
	case errors.Is(err, ErrConflict):
		ev.Note = noteDockerConflict
		return ev, removeErr(ev, "conflict", ErrCodeConflict, err)
	case errors.Is(err, ErrStatus):
		return ev, removeErr(ev, "docker_error", ErrCodeDockerError, err)
	case errors.Is(err, ErrInvalidID):
		// RC-7: refused before any request; nothing to verify.
		return ev, removeErr(ev, "failed", ErrCodeInternal, err)
	default:
		if e := s.verifyRemoved(ctx, id, ev, err); e != nil {
			return ev, e
		}
		ev.Outcome, err = RemoveOutcomeRemoved, nil
	}
	// 13: backup list.
	ev.Note = joinNotes(ev.Note, s.dropBackupEntry(id))
	return ev, err
}

// verifyRemoved decides an unclear DELETE (timeout, transport error) with
// a fresh inspect on a detached context. nil means the container is gone.
func (s *Service) verifyRemoved(ctx context.Context, id string, ev *AuditEvent, callErr error) *Error {
	s.log().Warn("remove: docker call ended unclear; checking the container", "container", id, "error", callErr)
	vctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeVerifyTimeout)
	defer cancel()
	raw, err := s.Engine.ContainerInspect(vctx, id, false)
	switch {
	case errors.Is(err, ErrNotFound):
		ev.Note = noteVerifiedAfterTimeout
		return nil
	case err != nil:
		ev.Note = noteOutcomeUnknown
		return removeErr(ev, "timeout", ErrCodeRemoveTimeout, errors.Join(callErr, err))
	}
	if in, perr := ParseRemoveInspect(raw); perr == nil && in.State.Status == "removing" {
		ev.Note = noteRemovalInProgress
	}
	return removeErr(ev, "timeout", ErrCodeRemoveTimeout, callErr)
}

// dropBackupEntry removes the entry with backupId == id from backups.json
// after a removal (RM-9): under the held job lock, read fresh, only that
// entry, written atomically with putBackups. Entries naming id as newId are
// never touched. It returns backup_list_stale when the list could not be
// read or written, "" otherwise.
func (s *Service) dropBackupEntry(id string) string {
	st := s.store()
	if st == nil {
		return noteBackupListStale
	}
	list, err := st.backups()
	if err != nil {
		s.log().Error("remove: backup list unreadable; entry left for the cleanup", "container", id, "error", err)
		return noteBackupListStale
	}
	i := slices.IndexFunc(list, func(b BackupEntry) bool { return b.BackupID == id })
	if i < 0 {
		return ""
	}
	if err := st.putBackups(slices.Delete(list, i, i+1)); err != nil {
		s.log().Error("remove: backup list not written; entry left for the cleanup", "container", id, "error", err)
		return noteBackupListStale
	}
	return ""
}

// rfc3339 normalises a Docker time to RFC 3339 in UTC with seconds; the
// zero time Docker reports for "never" and unparsable values give "".
func rfc3339(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() <= 1 {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func nonNil[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}
