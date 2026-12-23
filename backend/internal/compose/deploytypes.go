package compose

import (
	"io"
	"regexp"
	"slices"
	"time"
)

// MaxDeployBody bounds the bodies of deploy and job.cancel.
const (
	MaxDeployBody = 2 << 10
	maxConfirm    = 64
)

// Phases of a job (spec §8).
const (
	PhaseFolders = "folders"
	PhaseUp      = "up"
	PhaseVerify  = "verify"
	PhaseDone    = "done"
	// The phases of stop, start and remove.
	PhaseStopping = "stopping"
	PhaseStarting = "starting"
	PhaseRemoving = "removing"
)

// Outcomes of a job; "" while it runs. They are also the lastOutcome of a
// project.
const (
	JobApplied     = "applied"
	JobFailed      = "failed"
	JobCancelled   = "cancelled"
	JobInterrupted = "interrupted"
	// The ends of a removal besides failed and interrupted.
	JobRemoved       = "removed"
	JobRemovePartial = "remove_partial"
)

// Why a job ended without success.
const (
	// JobReasonState: the state could not be written or read.
	JobReasonState = "state"
	// JobReasonFolders: the missing bind folders could not be created.
	JobReasonFolders = "folders"
	// JobReasonSandbox: the up unit was not locked down, nothing was run.
	JobReasonSandbox = "sandbox"
	// JobReasonUnit: the up unit did not run to its end.
	JobReasonUnit = "unit"
	// JobReasonUp: Compose ended with an error, see the output.
	JobReasonUp = "up"
	// JobReasonTimeout: the up unit ran longer than it may.
	JobReasonTimeout = "timeout"
	// JobReasonVerify: a service did not reach its state, see services.
	JobReasonVerify = "verify"
	// JobReasonStop, JobReasonStart and JobReasonRemove: an engine call
	// failed, see objects.
	JobReasonStop   = "stop"
	JobReasonStart  = "start"
	JobReasonRemove = "remove"
)

// States of a service; only running, completed and disabled are a success.
const (
	ServiceRunning    = "running"
	ServiceCompleted  = "completed"
	ServiceDisabled   = "disabled"
	ServiceStarting   = "starting"
	ServiceUnhealthy  = "unhealthy"
	ServiceRestarting = "restarting"
	ServiceExited     = "exited"
	ServiceCreated    = "created"
	ServicePaused     = "paused"
	ServiceDead       = "dead"
	ServiceMissing    = "missing"
	ServiceUnknown    = "unknown"
)

var reJobID = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// ValidJobID reports whether id has the form of a job ID.
func ValidJobID(id string) bool { return reJobID.MatchString(id) }

// ValidOutcome reports whether o is the outcome of a job or "".
func ValidOutcome(o string) bool {
	return o == "" || o == JobApplied || o == JobFailed || o == JobCancelled || o == JobInterrupted ||
		o == JobRemoved || o == JobRemovePartial
}

// validProfiles reports whether list is a selection of profiles.
func validProfiles(list []string) bool {
	return len(list) <= maxProfiles && !slices.ContainsFunc(list, func(p string) bool { return !ValidProfile(p) })
}

// DeployRequest starts the deployment a check confirmed.
type DeployRequest struct {
	ConfirmNonce string   `json:"confirmNonce"`
	Acknowledged []string `json:"acknowledged"`
	// ConfirmName is the typed stack name, required for a takeover (F-3).
	ConfirmName string `json:"confirmName,omitempty"`
}

// DecodeDeploy reads a deploy body.
func DecodeDeploy(r io.Reader) (DeployRequest, error) {
	v, err := decode[DeployRequest](r, MaxDeployBody)
	if err != nil {
		return v, err
	}
	bad := v.ConfirmNonce == "" || len(v.ConfirmNonce) > maxConfirm || len(v.ConfirmName) > maxConfirm ||
		len(v.Acknowledged) > 7 || slices.ContainsFunc(v.Acknowledged, func(a string) bool {
		return a != AckWarnings && a != AckTakeover && a != AckForeignDraft && a != AckOriginUnverified &&
			a != AckWritableLayer && a != AckInputsChanged && a != AckContainerReference
	})
	if bad {
		return v, &Error{Code: CodeBadRequest}
	}
	return v, nil
}

// DeployResult answers deploy.
type DeployResult struct {
	JobID string `json:"jobId"`
}

// CancelResult answers job.cancel.
type CancelResult struct {
	JobID string `json:"jobId"`
	Stack string `json:"stack"`
}

// DecodeEmpty reads the empty object of job.cancel, stop and start.
func DecodeEmpty(r io.Reader) error {
	_, err := decode[struct{}](r, MaxSmallBody)
	return err
}

// ServiceStatus is the state of one service of a job.
type ServiceStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// OK reports that the service reached what a deployment expects.
	OK         bool `json:"ok"`
	Expected   int  `json:"expected"`
	Containers int  `json:"containers"`
	ExitCode   int  `json:"exitCode"`
	Restarts   int  `json:"restarts"`
}

// JobStatus answers job.
type JobStatus struct {
	JobID string `json:"jobId"`
	Stack string `json:"stack"`
	// Kind is deploy, stop, start or remove.
	Kind    string `json:"kind"`
	Phase   string `json:"phase"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
	// ForceRecreate reports that every service is created anew because a secret
	// or config changed.
	ForceRecreate bool            `json:"forceRecreate"`
	Services      []ServiceStatus `json:"services"`
	// CreatedFolders are the bind folders the job made and left.
	CreatedFolders []string `json:"createdFolders"`
	// Lines are the output lines from number From on; Next is the number to ask
	// for next. From is larger than asked if older lines were dropped.
	Lines      []string   `json:"lines"`
	From       int64      `json:"from"`
	Next       int64      `json:"next"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	// Objects are what stop, start and remove work on; Services stays empty
	// for them.
	Objects []JobObject `json:"objects"`
	Notes   []string    `json:"notes"`
}
