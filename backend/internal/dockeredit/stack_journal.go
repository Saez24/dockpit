package dockeredit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
)

// Stack job phases (stack spec §11.6). prepared, committed and
// rolling_back are shared with edit.
const (
	StackPhaseNetworks = "networks"
	StackPhaseVolumes  = "volumes"
	StackPhaseServices = "services"
	// StackPhaseRetag moves the tags of a stack update before any service
	// (container-update spec §9).
	StackPhaseRetag      = "retag"
	StackPhaseCommitting = "committing"
)

// OutcomeInterrupted ends a stack job or recovery stopped by SIGTERM; its
// journal stays for the next start (§11.8).
const OutcomeInterrupted = "interrupted"

// Stack job intents. The job writes each before the Docker call or file
// operation it names (B4).
const (
	stackIntentNetwork  = "network_create"
	stackIntentVolume   = "volume_create"
	stackIntentService  = "service"
	stackIntentBackups  = "commit_backups"
	stackIntentDeployed = "commit_deployed"
	stackIntentMetadata = "commit_metadata"
	intentStartExisting = "start_existing"
	serviceRolledBack   = "rolled_back"
	journalVersionStack = 3
	// journalVersionStackUpdate is the version of a stack update journal; an
	// older helper keeps it as foreign and answers busy.
	journalVersionStackUpdate = 5
	// journalVersionStackDir and journalVersionStackUpdateDir are the same
	// journals with a project directory (stack env folders spec, A-3). Without
	// one, the versions 3 and 5 are still written.
	journalVersionStackDir       = 7
	journalVersionStackUpdateDir = 8
	// journalVersionStackExternal is a stack apply journal that creates an
	// external network, with or without project directory. An older helper
	// would search such a network by its project label.
	journalVersionStackExternal = 9
	// journalVersionStackFolders is a stack apply journal that creates bind
	// folders; it may also carry a project directory and external networks.
	journalVersionStackFolders = 10
	maxStackJobTags            = 16
	maxStackJobNetworks        = 8
	maxStackJobVolumes         = 32
	stackJournalFileTmpl       = "stack-%s.json"
)

var (
	stackJobPhases  = []string{PhasePrepared, StackPhaseNetworks, StackPhaseVolumes, StackPhaseServices, StackPhaseRetag, StackPhaseCommitting, PhaseCommitted, PhaseRollingBack}
	stackJobIntents = []string{"", stackIntentNetwork, stackIntentVolume, stackIntentService, stackIntentBackups, stackIntentDeployed, stackIntentMetadata, intentCommit, intentRollback, intentRetag}
	stackSvcPhases  = []string{PhasePrepared, PhaseRestartDisabled, PhaseOldStopped, PhaseOldRenamed, PhaseNewCreated, PhaseNewStarted, PhaseVerified, PhaseRollingBack, serviceRolledBack}
	stackSvcIntents = []string{"", intentRestart, intentStop, intentRename, intentCreate, intentStart, intentStartExisting, intentVerify, intentRollback}
	stackActions    = []string{StackActionCreate, StackActionUnchanged, StackActionStart, StackActionReplace}
	stackJobCodes   = []string{"", ErrCodeStackStorage, "timeout", CodeNetworkSubnetOverlap, CodeNetworkHostOverlap, CodeNetworkNotPrivate, CodeNetworkIPv6Subnet, CodeNetworkConfigChanged, CodeInvalidValue}
)

// StackJournal is the journal of a stack apply job (version 3, stack spec
// §11.5) or stack update job (version 5, container-update spec §9), stored
// as edit-journal/stack-<jobId>.json. It holds names, IDs
// and hashes only: no env or label values and no YAML.
type StackJournal struct {
	Version    int    `json:"version"`
	Kind       string `json:"kind"`
	JobID      string `json:"jobId"`
	User       string `json:"user"`
	Stack      string `json:"stack"`
	Revision   string `json:"revision"`
	PlanHash   string `json:"planHash"`
	KeepBackup bool   `json:"keepBackup"`
	Phase      string `json:"phase"`
	Intent     string `json:"intent"`
	// Outcome is "", rollback_failed or interrupted; Code the fixed cause
	// of a failure the status reports (e.g. stack_storage_invalid).
	Outcome   string    `json:"outcome"`
	Code      string    `json:"code"`
	StartedAt time.Time `json:"startedAt"`
	// DirDev and DirIno identify the stack directory opened by the apply
	// check (ST-39); every later write compares them first.
	DirDev          uint64                `json:"dirDev"`
	DirIno          uint64                `json:"dirIno"`
	NetworksCreated []StackJournalNetwork `json:"networksCreated"`
	// Folders are written before the first one is made, their identities
	// after (version 10). FolderUID is the UID of User at the check.
	Folders          []StackFolderEntry    `json:"folders,omitempty"`
	FolderUID        uint32                `json:"folderUid,omitempty"`
	VolumesCreated   []string              `json:"volumesCreated"`
	Services         []StackJournalService `json:"services"`
	Profiles         []string              `json:"profiles,omitempty"`
	InactiveServices []string              `json:"inactiveServices,omitempty"`
	// ProjectDirectory is the one the apply check used (version 7: the
	// draft's, committed as deployed; version 8: the deployed one).
	ProjectDirectory string `json:"projectDirectory,omitempty"`
	// Tags are the tags a stack update moves; versions 5 and 8 only.
	Tags []StackJournalTag `json:"tags,omitempty"`

	// Removal holds the objects of a stack removal (version 6); it has its
	// own file form, see [stackRemoveRecord].
	Removal *stackRemoval `json:"-"`

	// tagResults is what the rollback did to the tags, for status and audit
	// of this process only.
	tagResults []stackTagResult
}

// StackJournalTag is one tag of a stack update. Ref, OldID (T) and NewID (N)
// are written before the first Docker write call; TagWriteAttempted turns
// true before the tag call and is never reset (CU-8).
type StackJournalTag struct {
	Ref               string `json:"ref"`
	OldID             string `json:"oldId"`
	NewID             string `json:"newId"`
	Intent            string `json:"intent"`
	TagWriteAttempted bool   `json:"tagWriteAttempted"`
}

// StackJournalNetwork is a network the job creates. The name is written
// with the intent, the ID after Docker returned it (ST-35 a).
type StackJournalNetwork struct {
	Name     string `json:"name"`
	ID       string `json:"id"`
	External bool   `json:"external,omitempty"`
}

// StackJournalService is the per-service state of a stack job. The last
// four fields become deployedServices at commit (SA-7, SA-12 c).
type StackJournalService struct {
	Service          string              `json:"service"`
	Action           string              `json:"action"`
	Phase            string              `json:"phase"`
	Intent           string              `json:"intent"`
	OldID            string              `json:"oldId"`
	OldName          string              `json:"oldName"`
	BackupName       string              `json:"backupName"`
	OldWasRunning    bool                `json:"oldWasRunning"`
	OldRestartPolicy DockerRestartPolicy `json:"oldRestartPolicy"`
	StopTimeout      int                 `json:"stopTimeout"`
	NewID            string              `json:"newId"`
	ImageID          string              `json:"imageId"`
	ConfigHash       string              `json:"configHash"`
	ContainerName    string              `json:"containerName"`
	Image            string              `json:"image"`
}

func (r *StackJournal) fileName() string {
	if !stackJournalKind(r.Version, r.Kind) || !reJobID.MatchString(r.JobID) {
		return ""
	}
	return fmt.Sprintf(stackJournalFileTmpl, r.JobID)
}

// stackJournalKind reports whether version and kind belong together.
func stackJournalKind(version int, kind string) bool {
	switch version {
	case journalVersionStack, journalVersionStackDir, journalVersionStackExternal, journalVersionStackFolders:
		return kind == KindStack
	case journalVersionStackUpdate, journalVersionStackUpdateDir:
		return kind == KindStackUpdate
	}
	return version == journalVersionStackRemove && kind == KindStackRemove
}

// validate checks every field against its whitelist (M-1/M-2 by analogy).
func (r *StackJournal) validate() error {
	bad := badJournal
	if r.Version == journalVersionStackRemove {
		return r.validateRemove()
	}
	switch {
	case r.Removal != nil:
		return bad("containers")
	case !slices.Contains([]int{journalVersionStack, journalVersionStackUpdate, journalVersionStackDir, journalVersionStackUpdateDir, journalVersionStackExternal, journalVersionStackFolders}, r.Version):
		return bad("version")
	case !stackJournalKind(r.Version, r.Kind):
		return bad("kind")
	case (r.Version == journalVersionStackFolders) != (len(r.Folders) != 0), !validJournalFolders(r):
		return bad("folders")
	case r.Version != journalVersionStackExternal && r.Version != journalVersionStackFolders &&
		(r.Version == journalVersionStackDir || r.Version == journalVersionStackUpdateDir) != (r.ProjectDirectory != ""),
		r.ProjectDirectory != "" && !ValidProjectDirectory(r.ProjectDirectory):
		return bad("projectDirectory")
	case !reJobID.MatchString(r.JobID):
		return bad("jobId")
	case !reActor.MatchString(r.User):
		return bad("user")
	case !ValidStackName(r.Stack):
		return bad("stack")
	case !reStackRevision.MatchString(r.Revision):
		return bad("revision")
	case !reHex64.MatchString(r.PlanHash):
		return bad("planHash")
	case !slices.Contains(stackJobPhases, r.Phase):
		return bad("phase")
	case !slices.Contains(stackJobIntents, r.Intent):
		return bad("intent")
	case r.Outcome != "" && r.Outcome != OutcomeRollbackFailed && r.Outcome != OutcomeInterrupted:
		return bad("outcome")
	case !slices.Contains(stackJobCodes, r.Code):
		return bad("code")
	case r.StartedAt.IsZero():
		return bad("startedAt")
	case r.DirIno == 0:
		return bad("dirIno")
	case len(r.NetworksCreated) > maxStackJobNetworks:
		return bad("networksCreated")
	case len(r.VolumesCreated) > maxStackJobVolumes:
		return bad("volumesCreated")
	case !ValidStackProfiles(r.Profiles):
		return bad("profiles")
	case len(r.Services) == 0 || len(r.Services)+len(r.InactiveServices) > maxStackServices:
		return bad("services")
	}
	external := func(n StackJournalNetwork) bool { return n.External }
	if r.Version != journalVersionStackExternal && r.Version != journalVersionStackFolders && slices.ContainsFunc(r.NetworksCreated, external) {
		return bad("networksCreated")
	}
	names := map[string]bool{}
	for _, n := range r.NetworksCreated {
		if !reNetworkName.MatchString(n.Name) || n.ID != "" && !reHex64.MatchString(n.ID) || names[n.Name] {
			return bad("networksCreated")
		}
		names[n.Name] = true
	}
	for _, v := range r.VolumesCreated {
		if !reVolumeName.MatchString(v) || names["v:"+v] {
			return bad("volumesCreated")
		}
		names["v:"+v] = true
	}
	for i := range r.Services {
		if err := r.Services[i].validate(); err != nil {
			return err
		}
		if names["s:"+r.Services[i].Service] {
			return bad("services")
		}
		names["s:"+r.Services[i].Service] = true
	}
	for _, service := range r.InactiveServices {
		if !reStackService.MatchString(service) || names["s:"+service] {
			return bad("inactiveServices")
		}
		names["s:"+service] = true
	}
	return r.validateUpdate()
}

// validJournalFolders checks the folder list: only paths below the home of
// the job's user, clean and unique.
func validJournalFolders(r *StackJournal) bool {
	if len(r.Folders) == 0 {
		return r.FolderUID == 0
	}
	if len(r.Folders) > MaxStackFolders || r.FolderUID == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, f := range r.Folders {
		if !cleanAbs(f.Path) || !strings.HasPrefix(f.Path, "/home/"+r.User+"/") || seen[f.Path] {
			return false
		}
		seen[f.Path] = true
	}
	return true
}

// validateUpdate rejects every cross combination of apply and update.
func (r *StackJournal) validateUpdate() error {
	bad := badJournal
	retagged := r.Phase == StackPhaseRetag || r.Intent == intentRetag
	if r.Kind != KindStackUpdate {
		if len(r.Tags) != 0 || retagged {
			return bad("tags")
		}
		return nil
	}
	switch {
	case len(r.Tags) == 0 || len(r.Tags) > maxStackJobTags:
		return bad("tags")
	case r.Phase == StackPhaseNetworks || r.Phase == StackPhaseVolumes || len(r.NetworksCreated) != 0 || len(r.VolumesCreated) != 0:
		return bad("phase")
	}
	refs := map[string]string{} // canonical reference to new image
	for _, t := range r.Tags {
		canonical, ok := taggedCanonical(t.Ref)
		switch {
		case !ok || canonical != t.Ref || refs[t.Ref] != "":
			return bad("tags.ref")
		case !reImageID.MatchString(t.OldID) || !reImageID.MatchString(t.NewID):
			return bad("tags.imageId")
		case t.Intent != "" && t.Intent != intentRetag:
			return bad("tags.intent")
		case t.TagWriteAttempted && (r.Phase == PhasePrepared || t.Intent != intentRetag):
			return bad("tags.tagWriteAttempted")
		}
		refs[t.Ref] = t.NewID
	}
	for _, sv := range r.Services {
		switch sv.Action {
		case StackActionUnchanged:
		case StackActionReplace:
			canonical, ok := taggedCanonical(sv.Image)
			if !ok || refs[canonical] != sv.ImageID {
				return bad("services.image")
			}
		default:
			return bad("services.action")
		}
	}
	return nil
}

func (sv *StackJournalService) validate() error {
	bad := func(f string) error { return badJournal("services." + f) }
	switch {
	case !reStackService.MatchString(sv.Service):
		return bad("service")
	case !slices.Contains(stackActions, sv.Action):
		return bad("action")
	case !slices.Contains(stackSvcPhases, sv.Phase):
		return bad("phase")
	case !slices.Contains(stackSvcIntents, sv.Intent):
		return bad("intent")
	case !reName.MatchString(sv.ContainerName) || ReservedName(sv.ContainerName):
		return bad("containerName")
	case !reHex64.MatchString(sv.ConfigHash):
		return bad("configHash")
	case !reImageID.MatchString(sv.ImageID):
		return bad("imageId")
	case !ValidImageRef(sv.Image):
		return bad("image")
	case sv.NewID != "" && (!reHex64.MatchString(sv.NewID) || sv.NewID == sv.OldID):
		return bad("newId")
	case !validRestart(sv.OldRestartPolicy):
		return bad("oldRestartPolicy")
	case sv.StopTimeout < 0 || sv.StopTimeout > maxStopTimeout:
		return bad("stopTimeout")
	}
	if sv.Action == StackActionCreate {
		if sv.OldID != "" || sv.OldName != "" || sv.BackupName != "" || sv.OldWasRunning {
			return bad("old fields")
		}
		return nil
	}
	switch {
	case !reHex64.MatchString(sv.OldID):
		return bad("oldId")
	case !reName.MatchString(sv.OldName) || ReservedName(sv.OldName):
		return bad("oldName")
	}
	if sv.Action != StackActionReplace {
		if sv.BackupName != "" || sv.NewID != "" {
			return bad("backupName")
		}
		return nil
	}
	if !strings.HasPrefix(sv.BackupName, sv.OldName+"-dockpit-bak-") || len(sv.BackupName) != len(sv.OldName)+len("-dockpit-bak-")+8 ||
		!reBackupName.MatchString(sv.BackupName) {
		return bad("backupName")
	}
	return nil
}

// ParseStackJournal decodes and validates one stack journal strictly.
func ParseStackJournal(data []byte) (*StackJournal, error) {
	if journalVersionOf(data) == journalVersionStackRemove {
		return parseStackRemoveJournal(data)
	}
	var r StackJournal
	if err := decodeStrict(bytes.NewReader(data), maxJournalSize, &r); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJournal, err)
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return &r, nil
}

// putStackJournal writes r atomically (fsync of file and directory).
func (st *stateStore) putStackJournal(r *StackJournal) error {
	if err := r.validate(); err != nil {
		return err
	}
	data, err := r.encode()
	if err != nil {
		return fmt.Errorf("encode stack journal: %w", err)
	}
	if len(data) > maxJournalSize {
		return fmt.Errorf("%w: stack journal too large", ErrJournal)
	}
	return st.writeAtomic(journalDirName, r.fileName(), data)
}

// dropStackJournal removes the journal of r; a missing file is no error.
func (st *stateStore) dropStackJournal(r *StackJournal) error {
	name := r.fileName()
	if !reStackJournalFile.MatchString(name) {
		return fmt.Errorf("%w: stack journal id", ErrJournal)
	}
	if err := st.root.Remove(journalDirName + "/" + name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove stack journal: %w", err)
	}
	return st.syncDir(journalDirName)
}

// stackJournalIDs returns the container IDs a stack journal locks.
func (r *StackJournal) containerIDs() []string {
	var ids []string
	if r.Removal != nil {
		for _, c := range r.Removal.Containers {
			ids = append(ids, c.ID)
		}
	}
	for _, sv := range r.Services {
		ids = append(ids, sv.OldID, sv.NewID)
	}
	return slices.DeleteFunc(ids, func(id string) bool { return id == "" })
}
