package dockeredit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// HostProbe provides the host state the checks need. Production uses
// [LinuxHost]; tests inject fakes so no /proc or root is needed.
type HostProbe interface {
	// Mounts returns dockerd's mountinfo (verified equal to PID 1's, C2)
	// and the helper's own.
	Mounts(ctx context.Context) (host, self *MountTable, err error)
	Accounts() (Accounts, LoginDefs, error)
	Walker() PathWalker
	Ports() (PortSet, error)
	Addrs() ([]netip.Addr, error)
	NumCPU() int
	Devices() (DirLister, DeviceStatFunc)
	// ContainerMounts returns /proc/<pid>/mountinfo of a container process
	// for the bind check after start (spec §6.2 step 6).
	ContainerMounts(ctx context.Context, pid int) (*MountTable, error)
}

// Error codes of the edit operations (spec §7). They map to HTTP statuses
// in helperapi and never carry Docker raw text.
const (
	ErrCodeNotFound      = "not_found"
	ErrCodeUnsupported   = "edit_unsupported"
	ErrCodeConflict      = "conflict"
	ErrCodePolicy        = "policy_violation"
	ErrCodeInvalid       = "invalid_input"
	ErrCodeNoChanges     = "no_changes"
	ErrCodeImageMissing  = "image_missing"
	ErrCodePortInUse     = "port_in_use"
	ErrCodeRateLimited   = "rate_limited"
	ErrCodeTooManyNonces = "too_many_confirmations"
	ErrCodeDenied        = "denied"
	ErrCodeBusy          = "busy"
	CodeNameInUse        = "name_in_use"
)

// Error is a classified edit failure. Err holds details for the helper log.
type Error struct {
	Code       string
	Violations []Violation
	// State is the blocking container state of container_not_stopped
	// (running, paused, restarting, removing); empty otherwise.
	State string
	// Status, CheckCode and PullRef detail update_unsupported (status of
	// spec §5.3), check_stale (code of spec §6.2) and image_missing of an
	// update preview.
	Status    string
	CheckCode string
	PullRef   string
	// Stack carries the structured details of a stack validate or preview
	// failure (stack spec §14); nil for every other operation.
	Stack *StackFailure
	Err   error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}

func (e *Error) Unwrap() error { return e.Err }

func editErr(code string, err error, vs ...Violation) *Error {
	return &Error{Code: code, Err: err, Violations: vs}
}

// Service implements the edit operations inspect, preview, apply and status
// (spec §3). It is safe for concurrent use. apply stays off until [Service.Start]
// opened the state directory.
type Service struct {
	Engine   Engine
	Host     HostProbe
	Policy   *Policy
	Roots    []string // trusted bind roots, see TrustedRoots
	Reserved PortSet  // -reserved-ports, see ParseReservedPorts
	Log      *slog.Logger
	Now      func() time.Time // nil = time.Now
	// StateDir holds the journal and the backup list (spec §6.3, 6.4),
	// in production /var/lib/dockpit-helper.
	StateDir string
	// Audit receives the asynchronous audit events (apply_end, recover,
	// backup_cleanup). Synchronous events are returned to the caller.
	Audit func(AuditEvent)
	// StackParse parses drafts for stack validate and preview. The helper
	// wires the stackspec parse gate; nil answers stack_unavailable.
	StackParse StackParser
	// StackPrepareImported resolves draft references against verified Docker snapshots.
	// The reader serves env files of services without a live container; nil
	// leaves such services unresolved. Only the helper wires it.
	StackPrepareImported func(context.Context, []byte, string, map[string]*Inspect, ProjectEnvReader) ([]byte, []StackEnvFile, []StackFinding)
	// StackReadHostEnv reads one env file from the host (see ReadHostEnvFile).
	StackReadHostEnv HostEnvReader
	// StackReadSecretEnv reads env_file for drafts of the editor; nil means
	// that no folder is approved.
	StackReadSecretEnv SecretEnvReader
	// StackAcquire takes a parse slot for the apply check (SA-8.1); nil
	// answers stack_unavailable on apply.
	StackAcquire StackParseAcquirer

	// StackFolders creates missing bind folders of a stack; nil leaves them
	// as findings.
	StackFolders StackFolderMaker
	// ProtectedGroups are the groups that grant access to Dockpit; no folder
	// is offered to them (EF-13).
	ProtectedGroups []string

	// Updates is the update check (container-update spec §7.1). Nil answers
	// update_check_disabled.
	Updates UpdateSource

	Nonces NonceStore
	gate   previewGate
	// updateGate bounds update previews, which ask the registry, apart from
	// edit previews (container-update spec §7.1).
	updateGate previewGate
	jobs       jobManager
	// removeGate bounds remove previews like gate bounds edit previews
	// (container-remove spec §4); sizeSkip suspends the size query after a
	// timeout (RM-15).
	removeGate  previewGate
	sizeSkip    sizeSuspension
	stacks      *stackStore
	stackList   stackListCache
	stackSaves  stackRate
	stackChecks stackCheckGate
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// InspectResult is the inspect response (spec §3.1).
type InspectResult struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Revision   string      `json:"revision"`
	State      string      `json:"state"`
	Editable   bool        `json:"editable"`
	Violations []Violation `json:"violations"`
	ImageID    string      `json:"imageId"`
	Spec       *EditSpec   `json:"spec"`
	// Adjustments are changes recreation would make by itself (e.g.
	// device permissions rwm -> rw).
	Adjustments []Adjustment  `json:"adjustments"`
	Impact      InspectImpact `json:"impact"`
}

// InspectImpact is the impact part of the inspect response.
type InspectImpact struct {
	AnonymousVolumes   []AnonymousVolume `json:"anonymousVolumes"`
	WritableLayerBytes *int64            `json:"writableLayerBytes"`
}

// current is the checked state of the existing container.
type current struct {
	in        *Inspect
	img       *ImageConfig
	norm      *Normalized
	env       *BindEnv
	binds     map[string]Identity
	devices   []Device
	devAdjust []Adjustment
}

// Inspect reads the container with the full ID id and returns its spec and
// every reason why it is not editable. The host-side checks (binds, volume
// devices, devices, networks, reserved ports) run on the existing container
// too, so a container with a forbidden bind is never editable (F6).
func (s *Service) Inspect(ctx context.Context, user, id string) (*InspectResult, error) {
	if !reHex64.MatchString(id) {
		return nil, editErr(ErrCodeNotFound, errors.New("container id is not a full 64-hex id"))
	}
	cur, err := s.load(ctx, user, id)
	if err != nil {
		return nil, err
	}
	n := cur.norm
	vs := slices.Clone(n.Violations)
	if vs == nil {
		vs = []Violation{}
	}
	return &InspectResult{
		ID: cur.in.ID, Name: n.Spec.Name, Revision: cur.in.Revision, State: cur.in.State.Status,
		Editable: len(vs) == 0, Violations: vs, ImageID: cur.in.ImageID, Spec: n.Spec,
		Adjustments: markSensitive(append(slices.Clone(n.Adjustments), cur.devAdjust...)),
		Impact:      InspectImpact{AnonymousVolumes: orEmptyAnon(n.AnonymousVolumes)},
	}, nil
}

func orEmptyAnon(a []AnonymousVolume) []AnonymousVolume {
	if a == nil {
		return []AnonymousVolume{}
	}
	return a
}

// load reads and checks the existing container.
func (s *Service) load(ctx context.Context, user, id string) (*current, error) {
	info, err := s.supported(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := s.Engine.ContainerInspect(ctx, id, false)
	if err != nil {
		return nil, engineErr(err)
	}
	in, err := ParseInspect(raw)
	if err != nil {
		return nil, editErr(ErrCodeUnsupported, err)
	}
	if in.ID != id {
		return nil, editErr(ErrCodeNotFound, errors.New("inspect returned another container"))
	}
	imgRaw, err := s.Engine.ImageInspect(ctx, in.ImageID)
	if err != nil {
		return nil, engineErr(err)
	}
	img, err := ParseImage(imgRaw)
	if err != nil {
		return nil, editErr(ErrCodeUnsupported, err)
	}
	n := Normalize(in, img, s.Policy, s.Host.NumCPU())
	env, err := s.bindEnv(ctx, user, info.DockerRootDir)
	if err != nil {
		return nil, err
	}
	cur := &current{in: in, img: img, norm: n, env: env}

	// F6: host checks on the existing container.
	mv, binds := CheckMounts(env, n.Spec, s.volumeLookup(ctx, nil))
	n.Violations = append(n.Violations, mv...)
	cur.binds = binds
	list, stat := s.Host.Devices()
	devs, adj, err := ExpandDevices(n.Spec.Devices, list, stat)
	if err != nil {
		n.Violations = append(n.Violations, violation(CodeDeviceType, "devices"))
	}
	cur.devices, cur.devAdjust = devs, adj
	nv, _ := s.checkNetworks(ctx, n.Spec, n.NetworkIDs)
	n.Violations = append(n.Violations, nv...)
	n.Violations = append(n.Violations, CheckPorts(n.Spec.Ports, Occupancy{Reserved: s.Reserved})...)
	if s.Locked(id) {
		n.Violations = append(n.Violations, violation(CodeEditInProgress, ""))
	}
	if s.stateBroken() {
		n.Violations = append(n.Violations, violation(CodeEditUnsupported, "state"))
	}
	return cur, nil
}

var errEngineUnsupported = errors.New("unsupported docker engine")

// supported checks API version and rootless mode (spec §2, §5.2).
func (s *Service) supported(ctx context.Context) (EngineInfo, error) {
	info, err := s.checkEngineSupport(ctx)
	if err != nil {
		return EngineInfo{}, engineErr(err)
	}
	return info, nil
}

// checkEngineSupport distinguishes an unsupported daemon from an I/O error.
func (s *Service) checkEngineSupport(ctx context.Context) (EngineInfo, error) {
	v, err := s.Engine.Version(ctx)
	if err != nil {
		return EngineInfo{}, err
	}
	if !apiSupported(v) {
		return EngineInfo{}, fmt.Errorf("%w: api %s (min %s)", errEngineUnsupported, v.APIVersion, v.MinAPIVersion)
	}
	info, err := s.Engine.Info(ctx)
	if err != nil {
		return EngineInfo{}, err
	}
	for _, o := range info.SecurityOptions {
		if strings.Contains(o, "rootless") {
			return EngineInfo{}, fmt.Errorf("%w: rootless", errEngineUnsupported)
		}
	}
	return info, nil
}

func engineErr(err error) *Error {
	if errors.Is(err, ErrNotFound) {
		return editErr(ErrCodeNotFound, err)
	}
	return editErr(ErrCodeUnsupported, err)
}

// bindEnv builds and prepares a fresh BindEnv (mountinfo is re-read on
// every check, spec §5.2).
func (s *Service) bindEnv(ctx context.Context, user, dockerRoot string) (*BindEnv, error) {
	host, self, err := s.Host.Mounts(ctx)
	if err != nil {
		return nil, editErr(ErrCodeUnsupported, err)
	}
	accts, defs, err := s.Host.Accounts()
	if err != nil {
		return nil, editErr(ErrCodeUnsupported, err)
	}
	env := &BindEnv{
		Host: host, Self: self, DockerRootDir: dockerRoot, Roots: s.Roots, Admin: user,
		Accounts: accts, LoginDefs: defs, Walker: s.Host.Walker(),
	}
	if err := env.Prepare(); err != nil {
		return nil, editErr(ErrCodeUnsupported, err)
	}
	return env, nil
}

// volumeLookup adapts Engine.VolumeInspect; seen (if not nil) records the
// volumes for the plan.
func (s *Service) volumeLookup(ctx context.Context, seen *[]PlannedVolume) VolumeLookup {
	return func(name string) (string, map[string]string, bool, error) {
		raw, err := s.Engine.VolumeInspect(ctx, name)
		if errors.Is(err, ErrNotFound) {
			if seen != nil {
				*seen = append(*seen, PlannedVolume{Name: name})
			}
			return "", nil, false, nil
		}
		if err != nil {
			return "", nil, false, err
		}
		var v VolumeInfo
		if err := json.Unmarshal(raw, &v); err != nil {
			return "", nil, false, fmt.Errorf("decode volume: %w", err)
		}
		if seen != nil {
			*seen = append(*seen, PlannedVolume{Name: name, Exists: true, Driver: v.Driver, OptionsHash: hashJSON(v.Options)})
		}
		return v.Driver, v.Options, true, nil
	}
}

// checkNetworks inspects every custom network, checks it (spec §4) and
// returns the verified IDs by name. known (from the existing container)
// must match where given (M4).
func (s *Service) checkNetworks(ctx context.Context, spec *EditSpec, known map[string]string) ([]Violation, map[string]string) {
	ids := map[string]string{}
	if spec.Network.Mode != "custom" {
		return nil, ids
	}
	addrs, err := s.Host.Addrs()
	if err != nil {
		return []Violation{violation(CodeEditUnsupported, "network")}, ids
	}
	var out []Violation
	for _, a := range spec.Network.Networks {
		p := "network.networks[" + a.Name + "]"
		raw, err := s.Engine.NetworkInspect(ctx, a.Name)
		if err != nil {
			out = append(out, violation(CodeNetworkUnsupported, p))
			continue
		}
		info, err := ParseNetwork(raw)
		if err != nil {
			out = append(out, violation(CodeNetworkUnsupported, p))
			continue
		}
		if want, ok := known[a.Name]; ok && want != info.ID {
			out = append(out, violation(CodeNetworkUnsupported, p))
			continue
		}
		out = append(out, CheckNetworkAttachment(a, info, addrs)...)
		ids[a.Name] = info.ID
	}
	return out, ids
}

// PreviewRequest is the preview body (spec §3.2).
type PreviewRequest struct {
	Revision    string    `json:"revision"`
	Spec        *EditSpec `json:"spec"`
	KeepBackup  bool      `json:"keepBackup"`
	WaitSeconds int       `json:"waitSeconds"`
}

// DecodePreview reads a preview body strictly (256 KiB, unknown fields,
// case-folded duplicate keys and invalid UTF-8 rejected).
func DecodePreview(r io.Reader) (*PreviewRequest, error) {
	var p PreviewRequest
	if err := decodeStrict(r, MaxPreviewBody, &p); err != nil {
		return nil, err
	}
	if p.Spec == nil {
		return nil, fmt.Errorf("%w: spec missing", ErrSpec)
	}
	return &p, nil
}

// PreviewResult is the preview response (spec §3.2).
type PreviewResult struct {
	ConfirmNonce string          `json:"confirmNonce"`
	ExpiresAt    time.Time       `json:"expiresAt"`
	ConfirmName  string          `json:"confirmName"`
	Changes      []Change        `json:"changes"`
	Adjustments  []Adjustment    `json:"adjustments"`
	Impact       PreviewImpact   `json:"impact"`
	Warnings     []string        `json:"warnings"`
	Calls        []string        `json:"calls"`
	CreateBody   json.RawMessage `json:"createBody"`
}

// PreviewImpact is the impact part of the preview response.
type PreviewImpact struct {
	Downtime                 bool              `json:"downtime"`
	WillStart                bool              `json:"willStart"`
	WritableLayerBytes       *int64            `json:"writableLayerBytes"`
	WritableLayerLost        bool              `json:"writableLayerLost"`
	AnonymousVolumesKept     []AnonymousVolume `json:"anonymousVolumesKept"`
	AnonymousVolumesDetached []AnonymousVolume `json:"anonymousVolumesDetached"`
	NamedVolumesCreated      []string          `json:"namedVolumesCreated"`
	BackupName               string            `json:"backupName"`
}

// Warning codes shown by the preview.
const (
	WarnHostNetwork   = "host_network"
	WarnWritableHome  = "writable_home_bind"
	WarnWritableBind  = "writable_bind_setuid"
	WarnEntrypointCmd = "entrypoint_drops_image_cmd"
)

// AuditEvent is the structured audit record of an edit operation (spec §7,
// M3). Values carries old -> new only for privilege-relevant, non-sensitive
// paths; env, labels values, command, entrypoint and healthcheck.test never
// appear. Every field is bounded by [AuditEvent.Bound] before it is
// audited or sent to dockpitd: scalars by per-field byte limits, lists by
// count and entry limits, the whole event by [MaxAuditEventBytes] (A2, A3).
type AuditEvent struct {
	Operation string
	// Kind is "create" for create operations and recoveries of create
	// jobs, "remove" for the remove operations, empty for edit
	// (container-create spec §6.2, container-remove spec §11).
	Kind             string `json:",omitempty"`
	RequestID        string `json:",omitempty"`
	Revision         string `json:",omitempty"`
	DeployedRevision string `json:",omitempty"`
	Outcome          string
	User             string
	ContainerID      string
	NewID            string
	JobID            string
	BackupName       string
	// TriggerUser is the admin of the original job (recover, backup_cleanup).
	TriggerUser string
	// Step is the failed step of a job; Note a fixed hint such as
	// backup_not_removed.
	Step       string
	Note       string
	DurationMS int64
	Name       string
	ImageOld   string
	ImageNew   string
	ImageIDOld string
	ImageIDNew string
	// Paths, Values and Codes are bounded by [AuditEvent.Bound];
	// PathsDropped and CodesDropped count the paths and codes left out by
	// the count limits and, for paths, by the size limit (A2, A3).
	// ValuesDropped counts the values left out for size: their path was
	// cut or left out, or the line limit removed them (A3-2). Values
	// withheld on purpose (sensitive or not auditable) are not counted.
	// It is omitted from JSON when zero, so a helper that drops nothing
	// stays compatible with a dockpitd that does not know the field.
	Paths         []string
	Values        map[string][2]string
	Codes         []string
	PathsDropped  int
	CodesDropped  int
	ValuesDropped int `json:",omitempty"`
	// EnvFiles are the paths, relative to the project directory or secret
	// root they were found in, of the env files an import read from the host
	// (never their contents or those directories, and no names of files read
	// from UI releases, see EnvFilesUI), bounded by
	// [AuditEvent.Bound]; EnvFilesDropped counts those left out and
	// EnvFilesRejected the read attempts that were refused or found nothing
	// (count only, no paths). Omitted when zero.
	EnvFiles         []string `json:",omitempty"`
	EnvFilesDropped  int      `json:",omitempty"`
	EnvFilesRejected int      `json:",omitempty"`
	// EnvFilesUI counts the env files read from releases made in the web UI,
	// EnvFolderIDs names those releases (stack folders spec §11).
	EnvFilesUI   int      `json:",omitempty"`
	EnvFolderIDs []string `json:",omitempty"`
	// ReleasesInactive are the releases an import had to discard; the helper
	// records one release_inactive event each.
	ReleasesInactive []InactiveRelease `json:",omitempty"`
	// EnvFilesSecret is how many of the files came from a secret root
	// (source=secret) rather than the project directory; a count only.
	EnvFilesSecret int `json:",omitempty"`
	// ProjectDirectory is the project directory of a stack operation, for
	// save also the previous one (EF-9). DraftSavedBy names another admin who
	// wrote the draft whose plan reads the actor's folders (EF-7a).
	ProjectDirectory    string `json:",omitempty"`
	ProjectDirectoryOld string `json:",omitempty"`
	DraftSavedBy        string `json:",omitempty"`
	// Folders are the bind folders a stack apply creates, mode 0700, owned
	// by the acting admin.
	Folders []string `json:",omitempty"`
	// AdjustmentPaths are the paths of the server-side adjustments of
	// preview and apply_start, bounded by [AdjustmentAuditPaths]. Their
	// values are never recorded (S-2); AdjustmentsDropped counts the paths
	// beyond [MaxAuditAdjustments].
	AdjustmentPaths    []string
	AdjustmentsDropped int
	// DuplicateOfClaimed is the container ID a create/apply request of
	// dockpitd named as template ("duplicateOf"). dockpitd validates only its
	// format and never forwards it; it is always unverified (S-1).
	DuplicateOfClaimed string `json:",omitempty"`
	// Action is "start" or "restart" for the checked start (image-pull
	// spec §11); Severity is "warn" for an event that needs attention,
	// e.g. a start that could not be verified (IP-7). Both are omitted when
	// empty, so older readers keep working.
	Action   string `json:",omitempty"`
	Severity string `json:",omitempty"`
	// Mounts are the mounts of a removed container (container-remove spec
	// §11, RM-17), bounded like Paths; MountsDropped counts those left out.
	// Both are omitted when empty, so edit events stay as they were.
	Mounts        []AuditMount `json:",omitempty"`
	MountsDropped int          `json:",omitempty"`
	// Truncated reports that [AuditEvent.Bound] dropped values, paths or
	// adjustment paths to keep the encoded event within
	// [MaxAuditEventBytes] (A3). Once set it stays set, also across the
	// helper-to-dockpitd hop.
	Truncated bool
	// The fields below belong to container updates (container-update spec
	// §11) and are omitted when empty. Ref is the canonical repo:tag,
	// ImageIDTag the image the tag named before; ImageIDOld is the image of
	// the container and ImageIDNew the new one. ImageFields, LabelKeys and
	// EnvNames name what the new image changes, never values.
	Ref               string   `json:",omitempty"`
	RemoteDigest      string   `json:",omitempty"`
	ImageIDTag        string   `json:",omitempty"`
	TagWriteAttempted bool     `json:",omitempty"`
	TagRestored       bool     `json:",omitempty"`
	Warnings          []string `json:",omitempty"`
	Hints             []string `json:",omitempty"`
	ImageFields       []string `json:",omitempty"`
	LabelKeys         []string `json:",omitempty"`
	EnvNames          []string `json:",omitempty"`
	// ChangedFiles counts the files a replaced container loses (warning
	// writable_layer); never their paths.
	ChangedFiles int `json:",omitempty"`
}

// Preview validates a new spec against the existing container, computes
// diff, impact and Docker call list, stores the checked plan and returns a
// single-use nonce bound to user, grant, container, revision and plan (§3.2).
func (s *Service) Preview(ctx context.Context, user string, grantHash [sha256.Size]byte, id string, req *PreviewRequest) (*PreviewResult, *AuditEvent, error) {
	ev := &AuditEvent{Operation: "preview", User: user, ContainerID: id}
	defer ev.Bound() // every returned event is bounded (A2)
	fail := func(e *Error) (*PreviewResult, *AuditEvent, error) {
		ev.Outcome = map[string]string{ErrCodePolicy: "policy_violation", ErrCodeConflict: "conflict", ErrCodeRateLimited: "busy"}[e.Code]
		if ev.Outcome == "" {
			ev.Outcome = "invalid"
		}
		for _, v := range e.Violations {
			ev.Codes = append(ev.Codes, v.Code)
		}
		return nil, ev, e
	}
	if !reHex64.MatchString(id) {
		return fail(editErr(ErrCodeNotFound, errors.New("container id is not a full 64-hex id")))
	}
	release, err := s.gate.acquire(user, s.now())
	if err != nil {
		return fail(editErr(ErrCodeRateLimited, err))
	}
	defer release()

	if req.WaitSeconds < 10 || req.WaitSeconds > 120 {
		return fail(editErr(ErrCodeInvalid, nil, violation(CodeInvalidValue, "waitSeconds")))
	}
	cur, err := s.load(ctx, user, id)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return fail(e)
		}
		return fail(editErr(ErrCodeUnsupported, err))
	}
	old := cur.norm.Spec
	ev.Name, ev.ImageOld, ev.ImageIDOld = old.Name, old.Image, cur.in.ImageID
	if req.Revision != cur.in.Revision {
		return fail(editErr(ErrCodeConflict, errors.New("revision changed")))
	}
	if len(cur.norm.Violations) > 0 {
		return fail(editErr(ErrCodePolicy, nil, cur.norm.Violations...))
	}

	spec := req.Spec
	chk, e := s.checkSpec(ctx, user, editBaseline(id, cur), spec)
	ev.Paths, ev.ImageNew, ev.ImageIDNew = chk.paths(), chk.imageRef, chk.imageID
	adjustments := markSensitive(append(slices.Clone(cur.norm.Adjustments), chk.devAdj...))
	ev.AdjustmentPaths, ev.AdjustmentsDropped = AdjustmentAuditPaths(adjustments)
	if e != nil {
		return fail(e)
	}
	changes, env, vols := chk.changes, chk.env, chk.vols
	jobID := randomToken(16)
	body, err := Build(chk.built, jobID, chk.netIDs)
	if err != nil {
		return fail(editErr(ErrCodeInvalid, err))
	}
	bodyRaw, err := json.Marshal(body)
	if err != nil {
		return fail(editErr(ErrCodeUnsupported, err))
	}
	masked, err := maskCreateBody(body)
	if err != nil {
		return fail(editErr(ErrCodeUnsupported, err))
	}

	running := cur.in.State.Running
	backup := backupName(old.Name)
	impact := PreviewImpact{
		Downtime: running, WillStart: running, BackupName: backup,
		WritableLayerBytes: s.writableLayer(ctx, id),
	}
	impact.WritableLayerLost = impact.WritableLayerBytes == nil || *impact.WritableLayerBytes > 0
	impact.AnonymousVolumesKept, impact.AnonymousVolumesDetached = splitAnon(cur.norm.AnonymousVolumes, spec)
	for _, v := range vols {
		if !v.Exists && !reHex64.MatchString(v.Name) {
			impact.NamedVolumesCreated = append(impact.NamedVolumesCreated, v.Name)
		}
	}
	if impact.NamedVolumesCreated == nil {
		impact.NamedVolumesCreated = []string{}
	}

	plan := &Plan{
		Kind: KindEdit, User: user, GrantHash: grantHash, ContainerID: id, Name: old.Name, Revision: cur.in.Revision,
		KeepBackup: req.KeepBackup, WaitSeconds: req.WaitSeconds, JobID: jobID, BackupName: backup,
		Request: spec, Spec: chk.built, ImageID: chk.imageID, NetworkIDs: chk.netIDs, Volumes: vols, Binds: chk.binds,
		CreateBody: bodyRaw,
	}
	if plan.PlanHash, err = planDigest(plan); err != nil {
		return fail(editErr(ErrCodeUnsupported, err))
	}
	nonce, exp, err := s.Nonces.Issue(plan, s.now())
	if err != nil {
		return fail(editErr(ErrCodeTooManyNonces, err))
	}

	ev.Outcome = "success"
	ev.Values = map[string][2]string{}
	for _, c := range changes {
		if AuditValue(c) {
			ev.Values[c.Path] = [2]string{c.Old, c.New}
		}
	}
	return &PreviewResult{
		ConfirmNonce: nonce, ExpiresAt: exp, ConfirmName: old.Name, Changes: changes,
		Adjustments: adjustments,
		Impact:      impact, Warnings: append(warnings(spec, env), imageTagMoved(old.Image, spec.Image, cur.in.ImageID, chk.imageID)...), Calls: calls(id, backup, cur.in, spec, running, req),
		CreateBody: masked,
	}, ev, nil
}

// checked is the result of the full spec check shared by preview and
// apply (spec §6.1: apply repeats every check and never trusts preview).
type checked struct {
	changes  []Change
	imageRef string
	imageID  string
	env      *BindEnv
	vols     []PlannedVolume
	binds    map[string]Identity
	devAdj   []Adjustment
	netIDs   map[string]string
	built    *EditSpec // spec with expanded devices
	// image is the parsed image of the new spec; containers the list the
	// name and port checks used (create: shared volume warning).
	image      *ImageConfig
	containers []ContainerSummary
}

func (c *checked) paths() []string {
	var out []string
	for _, ch := range c.changes {
		out = append(out, ch.Path)
	}
	return out
}

// editBaseline builds the baseline of an edit from the loaded container
// (container-create spec §4.2).
func editBaseline(id string, cur *current) *baseline {
	return &baseline{
		Kind: KindEdit, ContainerID: id, Spec: cur.norm.Spec,
		OldLabels: cur.norm.Spec.Labels, DockerRootDir: cur.env.DockerRootDir,
	}
}

// checkSpec validates spec against the baseline b and the host: field
// validation, diff, name collision, local image, binds with fresh
// mountinfo, volumes, devices, networks by ID and port occupancy. The
// forbidden checks never see b; their findings pass the subtractive filter
// [exempt] (container-create spec §4.2, M-3). The returned checked is
// filled as far as the checks got, also on error.
func (s *Service) checkSpec(ctx context.Context, user string, b *baseline, spec *EditSpec) (*checked, *Error) {
	return s.checkSpecIn(ctx, user, b, spec, nil)
}

// specContext is the host and engine state shared by the services of one
// stack plan (stack spec §9 step 11): one fresh bindEnv, one container list,
// one port scan and the planned networks of §9.2. A nil context makes
// checkSpecIn read everything itself, as edit and create do.
type specContext struct {
	env        *BindEnv
	containers []ContainerSummary
	hostPorts  PortSet
	addrs      []netip.Addr
	// networks are the planned and external networks by engine name.
	// Only these may be attached; new ones have no ID yet.
	networks map[string]*stackNetworkPlan
}

// checkSpecIn is checkSpec with an optional shared context.
func (s *Service) checkSpecIn(ctx context.Context, user string, b *baseline, spec *EditSpec, sc *specContext) (*checked, *Error) {
	chk := &checked{}
	pol := policyOrNone(s.Policy)
	fs := checkFields(spec, pol, hostState{NumCPU: s.Host.NumCPU()})
	fs = append(fs, removedLabels(b.OldLabels, spec.Labels, pol)...)
	if vs := exempt(b, fs); len(vs) > 0 {
		return chk, editErr(ErrCodeInvalid, nil, vs...)
	}
	old := b.Spec
	if old == nil {
		old = &EditSpec{}
	}
	chk.changes = Diff(old, spec)
	if b.Kind == KindCreate {
		// Every set field is a change from nothing (create spec §4.1);
		// zero values of the empty spec are no old values.
		chk.changes = slices.DeleteFunc(chk.changes, func(c Change) bool { return c.New == "" })
		for i := range chk.changes {
			chk.changes[i].Old = ""
		}
	}
	// Only a single-container edit rejects an unchanged spec; create has
	// no old state and a stack decides per service from the config hash
	// (stack spec §10.1). Any other kind is a programming error.
	switch b.Kind {
	case KindEdit:
		if len(chk.changes) == 0 {
			return chk, editErr(ErrCodeNoChanges, nil)
		}
	case KindCreate, KindStack, KindUpdate:
	default:
		return chk, editErr(ErrCodeInvalid, fmt.Errorf("unknown baseline kind %q", b.Kind))
	}
	var all []ContainerSummary
	if sc != nil {
		all = sc.containers
	} else {
		var err error
		if all, err = s.Engine.ContainerList(ctx); err != nil {
			return chk, engineErr(err)
		}
	}
	host := hostState{NumCPU: s.Host.NumCPU(), Containers: all, Reserved: s.Reserved}
	if vs := exempt(b, checkNameInUse(spec, pol, host)); len(vs) > 0 {
		return chk, editErr(ErrCodeInvalid, nil, vs...)
	}

	chk.imageRef = spec.Image
	lookup := spec.Image
	if b.ImageOverride != "" {
		lookup = b.ImageOverride
	}
	newImg, imageFailure := s.inspectLocalImage(ctx, lookup)
	if imageFailure != nil {
		return chk, imageFailure
	}
	chk.imageID = newImg.ID
	chk.image = newImg

	// Host checks on the new spec with fresh mountinfo.
	var env *BindEnv
	if sc != nil {
		env = sc.env
	} else {
		var err error
		if env, err = s.bindEnv(ctx, user, b.DockerRootDir); err != nil {
			var e *Error
			if !errors.As(err, &e) {
				e = editErr(ErrCodeUnsupported, err)
			}
			return chk, e
		}
	}
	chk.env = env
	mv, binds := CheckMounts(env, spec, s.volumeLookup(ctx, &chk.vols))
	chk.binds = binds
	list, stat := s.Host.Devices()
	devs, devAdj, err := ExpandDevices(spec.Devices, list, stat)
	if err != nil {
		mv = append(mv, violation(CodeDeviceType, "devices"))
	}
	chk.devAdj = devAdj
	var nv []Violation
	var netIDs map[string]string
	if sc != nil {
		nv, netIDs = checkPlannedNetworks(spec, sc)
	} else {
		nv, netIDs = s.checkNetworks(ctx, spec, nil)
	}
	chk.netIDs = netIDs
	mv = append(mv, nv...)
	if len(mv) > 0 {
		return chk, editErr(ErrCodePolicy, nil, mv...)
	}
	if sc != nil {
		host.HostPorts = sc.hostPorts
	} else if host.HostPorts, err = s.Host.Ports(); err != nil {
		return chk, editErr(ErrCodeUnsupported, err)
	}
	if pv := exempt(b, checkPortsInUse(spec, pol, host)); len(pv) > 0 {
		return chk, editErr(ErrCodePortInUse, nil, pv...)
	}
	built := *spec
	built.Devices = devs
	chk.built = &built
	chk.containers = all
	return chk, nil
}

// writableLayer reads SizeRw with ?size=true within 10 s; nil if unknown.
func (s *Service) writableLayer(ctx context.Context, id string) *int64 {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := s.Engine.ContainerInspect(ctx, id, true)
	if err != nil {
		return nil
	}
	var w struct {
		SizeRw *int64 `json:"SizeRw"`
	}
	if json.Unmarshal(raw, &w) != nil {
		return nil
	}
	return w.SizeRw
}

func splitAnon(anon []AnonymousVolume, spec *EditSpec) (kept, detached []AnonymousVolume) {
	kept, detached = []AnonymousVolume{}, []AnonymousVolume{}
	for _, a := range anon {
		if slices.ContainsFunc(spec.Mounts, func(m Mount) bool { return m.Type == "volume" && m.Source == a.Name }) {
			kept = append(kept, a)
		} else {
			detached = append(detached, a)
		}
	}
	return kept, detached
}

func warnings(spec *EditSpec, env *BindEnv) []string {
	out := []string{}
	if spec.Network.Mode == "host" {
		out = append(out, WarnHostNetwork)
	}
	for _, m := range spec.Mounts {
		if m.Type == "bind" && !m.ReadOnly {
			if underPath(m.Source, "/home") && !slices.Contains(out, WarnWritableHome) {
				out = append(out, WarnWritableHome)
			}
			if !slices.Contains(out, WarnWritableBind) {
				out = append(out, WarnWritableBind)
			}
		}
	}
	if spec.Entrypoint != nil && spec.Command == nil {
		out = append(out, WarnEntrypointCmd)
	}
	_ = env // reserved for identity-based warnings
	return out
}

// imageTagMoved warns that an unchanged reference names another image than
// the one the container runs, so recreating it replaces the image
// (container-update spec §4.2).
func imageTagMoved(oldRef, newRef, runningID, resolvedID string) []string {
	if oldRef != newRef || reImageID.MatchString(newRef) || runningID == resolvedID {
		return nil
	}
	return []string{WarnImageTagMoved}
}

// calls lists the Docker calls apply will make (spec §3.2).
func calls(id, backup string, in *Inspect, spec *EditSpec, running bool, req *PreviewRequest) []string {
	t := 10
	if in.Config.StopTimeout != nil {
		t = min(max(*in.Config.StopTimeout, 0), 300)
	}
	out := []string{"POST " + APIPrefix + "/containers/" + id + "/update  RestartPolicy=no"}
	if running {
		out = append(out, "POST "+APIPrefix+"/containers/"+id+"/stop?t="+strconv.Itoa(t))
	}
	out = append(out,
		"POST "+APIPrefix+"/containers/"+id+"/rename?name="+backup,
		"POST "+APIPrefix+"/containers/create?name="+spec.Name,
	)
	if running {
		out = append(out,
			"POST "+APIPrefix+"/containers/<new>/start",
			"GET  "+APIPrefix+"/containers/<new>/json  (bis zu "+strconv.Itoa(req.WaitSeconds)+" s)")
	}
	if !req.KeepBackup {
		out = append(out, "DELETE "+APIPrefix+"/containers/"+id+"?v=false&force=false")
	}
	return out
}

// maskCreateBody replaces env and label values with "***" (spec §3.2).
func maskCreateBody(b *CreateBody) (json.RawMessage, error) {
	m := *b
	m.Env = nil
	for _, e := range b.Env {
		k, _, _ := strings.Cut(e, "=")
		m.Env = append(m.Env, k+"=***")
	}
	m.Labels = map[string]string{}
	for k := range b.Labels {
		m.Labels[k] = "***"
	}
	if b.Healthcheck != nil {
		h := *b.Healthcheck
		h.Test = []string{"***"}
		m.Healthcheck = &h
	}
	if b.Cmd != nil {
		m.Cmd = []string{"***"}
	}
	if b.Entrypoint != nil {
		m.Entrypoint = []string{"***"}
	}
	return json.Marshal(m)
}

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails (crypto/rand, Go 1.24+)
	return base64.RawURLEncoding.EncodeToString(b)
}

func backupName(name string) string {
	b := make([]byte, 4)
	rand.Read(b)
	return name + "-dockpit-bak-" + hex.EncodeToString(b)
}

func hashJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// planDigest hashes the canonical plan (without the hash itself). A
// marshal error is returned, never an all-zero digest (H-1).
func planDigest(p *Plan) ([sha256.Size]byte, error) {
	c := *p
	c.PlanHash = [sha256.Size]byte{}
	c.GrantHash = [sha256.Size]byte{}
	c.NetworkIDs = maps.Clone(p.NetworkIDs)
	b, err := json.Marshal(c)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("hash plan: %w", err)
	}
	return sha256.Sum256(b), nil
}
