package dockeredit

import (
	"bytes"
	"encoding/json"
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
	StackPhaseNetworks   = "networks"
	StackPhaseVolumes    = "volumes"
	StackPhaseServices   = "services"
	StackPhaseCommitting = "committing"
)

// OutcomeInterrupted ends a stack job or recovery stopped by SIGTERM; its
// journal stays for the next start (§11.8).
const OutcomeInterrupted = "interrupted"

// Stack job intents. The job writes each before the Docker call or file
// operation it names (B4).
const (
	stackIntentNetwork   = "network_create"
	stackIntentVolume    = "volume_create"
	stackIntentService   = "service"
	stackIntentBackups   = "commit_backups"
	stackIntentDeployed  = "commit_deployed"
	stackIntentMetadata  = "commit_metadata"
	intentStartExisting  = "start_existing"
	serviceRolledBack    = "rolled_back"
	journalVersionStack  = 3
	maxStackJobNetworks  = 8
	maxStackJobVolumes   = 32
	stackJournalFileTmpl = "stack-%s.json"
)

var (
	stackJobPhases  = []string{PhasePrepared, StackPhaseNetworks, StackPhaseVolumes, StackPhaseServices, StackPhaseCommitting, PhaseCommitted, PhaseRollingBack}
	stackJobIntents = []string{"", stackIntentNetwork, stackIntentVolume, stackIntentService, stackIntentBackups, stackIntentDeployed, stackIntentMetadata, intentCommit, intentRollback}
	stackSvcPhases  = []string{PhasePrepared, PhaseRestartDisabled, PhaseOldStopped, PhaseOldRenamed, PhaseNewCreated, PhaseNewStarted, PhaseVerified, PhaseRollingBack, serviceRolledBack}
	stackSvcIntents = []string{"", intentRestart, intentStop, intentRename, intentCreate, intentStart, intentStartExisting, intentVerify, intentRollback}
	stackActions    = []string{StackActionCreate, StackActionUnchanged, StackActionStart, StackActionReplace}
	stackJobCodes   = []string{"", ErrCodeStackStorage, "timeout", CodeNetworkSubnetOverlap, CodeNetworkHostOverlap, CodeNetworkNotPrivate, CodeNetworkIPv6Subnet, CodeNetworkConfigChanged, CodeInvalidValue}
)

// StackJournal is the version 3 journal of a stack apply job, stored as
// edit-journal/stack-<jobId>.json (stack spec §11.5). It holds names, IDs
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
	DirDev           uint64                `json:"dirDev"`
	DirIno           uint64                `json:"dirIno"`
	NetworksCreated  []StackJournalNetwork `json:"networksCreated"`
	VolumesCreated   []string              `json:"volumesCreated"`
	Services         []StackJournalService `json:"services"`
	Profiles         []string              `json:"profiles,omitempty"`
	InactiveServices []string              `json:"inactiveServices,omitempty"`
}

// StackJournalNetwork is a network the job creates. The name is written
// with the intent, the ID after Docker returned it (ST-35 a).
type StackJournalNetwork struct {
	Name string `json:"name"`
	ID   string `json:"id"`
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
	if r.Version != journalVersionStack || r.Kind != KindStack || !reJobID.MatchString(r.JobID) {
		return ""
	}
	return fmt.Sprintf(stackJournalFileTmpl, r.JobID)
}

// validate checks every field against its whitelist (M-1/M-2 by analogy).
func (r *StackJournal) validate() error {
	bad := badJournal
	switch {
	case r.Version != journalVersionStack:
		return bad("version")
	case r.Kind != KindStack:
		return bad("kind")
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
	data, err := json.Marshal(r)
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
	for _, sv := range r.Services {
		ids = append(ids, sv.OldID, sv.NewID)
	}
	return slices.DeleteFunc(ids, func(id string) bool { return id == "" })
}
