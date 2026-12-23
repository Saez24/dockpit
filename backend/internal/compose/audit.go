package compose

// Operations of the audit (spec §12).
const (
	OpGet        = "get"
	OpRegister   = "register"
	OpSave       = "save"
	OpVarsSave   = "vars_save"
	OpVarsReveal = "vars_reveal"
	OpVarsImport = "vars_import"
	OpCheck      = "check"
	// OpDeploy is the request and the end of a deployment, OpDeployStart the
	// record written before anything changes.
	OpDeploy      = "deploy"
	OpDeployStart = "deploy_start"
	OpJobCancel   = "job_cancel"
	// OpRecovery ends what an earlier helper process left.
	OpRecovery = "recovery"
	OpDenied   = "denied"
	// OpNetworkCreate and OpVolumeCreate make missing external resources.
	OpNetworkCreate = "network_create"
	OpVolumeCreate  = "volume_create"
	// OpStop, OpStart and OpRemove are the request and the end of a job;
	// startSuffix marks the record written before anything changes.
	OpStop          = "stop"
	OpStart         = "start"
	OpRemovePreview = "remove_preview"
	OpRemove        = "remove"
	OpUnregister    = "unregister"
	// OpNetworkRemove and OpVolumeRemove name the one object a removal job is
	// about to delete; they are only written with startSuffix.
	OpNetworkRemove = "network_remove"
	OpVolumeRemove  = "volume_remove"
	startSuffix     = "_start"
)

// Outcomes of an event.
const (
	OutcomeSuccess     = "success"
	OutcomeDenied      = "denied"
	OutcomeInvalid     = "invalid"
	OutcomeConflict    = "conflict"
	OutcomeBusy        = "busy"
	OutcomeRateLimited = "rate_limited"
	OutcomeUnavailable = "unavailable"
	OutcomeFailed      = "failed"
	// The ends of a job that are no success besides failed.
	OutcomeCancelled   = "cancelled"
	OutcomeInterrupted = "interrupted"
	// OutcomeUnknown: the file may or may not have been written.
	OutcomeUnknown = "unknown"
)

// maxAuditDirs bounds the bytes of the created folders in one event.
const maxAuditDirs = 8 << 10

// maxAuditWarnings bounds the warnings named in one event.
const maxAuditWarnings = 100

// AuditEvent is one record of a compose operation. It never holds values, YAML
// or lines of a .env file.
type AuditEvent struct {
	Operation, Outcome, User, RequestID string
	Stack, Dir, File                    string
	Revision, BaseRevision              string
	OwnerUID                            uint32
	// Vars are the names set, imported or revealed, Removed the deleted ones.
	Vars, Removed []string
	Skipped       int
	CreatedDirs   []string
	Reason        string
	// The fields of a check. Warnings are "code:service", never a value.
	Source, Pull, ModelHash      string
	Profiles, Warnings, NeedsAck []string
	Findings, Containers         []string
	// ChangedFiles counts the files replaced containers lose; never paths.
	ChangedFiles  int
	ForceRecreate bool
	DurationMS    int64
	// The fields of a deployment. DraftAuthor is the owner of a foreign
	// draft that was acknowledged.
	JobID, DraftAuthor string
	Images             []AuditImage
	// Networks and Volumes are the external resources asked to be created,
	// with driver, parent and addresses of a network.
	Networks, Volumes      []string
	Driver, Parent, Subnet string
	Gateway, IPRange       string
	// OriginDirs are the folders the taken over containers were made in.
	OriginDirs []string
	// The fields of a removal; Objects are "kind:name:result" of a job.
	DeleteVolumes bool
	Objects       []string
	// OldOwner is named when someone else than the owner unregisters; Reason
	// says why that was allowed.
	OldOwner string
	// Services are those of a service update, added ones included.
	Services []string
	// Lost are the services of which fewer containers run after a failed
	// service update than before.
	Lost []string
	// Registries are the registries whose stored login a run gets, names only.
	Registries []string
}

// AuditImage names the image a service runs, without its reference.
type AuditImage struct {
	Service     string   `json:"service"`
	Ref         string   `json:"ref"` // SHA-256 of the reference
	ImageID     string   `json:"imageId"`
	RepoTags    []string `json:"repoTags,omitempty"`
	RepoDigests []string `json:"repoDigests,omitempty"`
}

// addWarning records a warning by code and service.
func (e *AuditEvent) addWarning(code, service string) {
	if len(e.Warnings) < maxAuditWarnings {
		e.Warnings = append(e.Warnings, code+":"+service)
	}
}

func boundDirs(dirs []string) []string {
	size := 0
	for i, d := range dirs {
		if size += len(d); size > maxAuditDirs {
			return dirs[:i]
		}
	}
	return dirs
}
