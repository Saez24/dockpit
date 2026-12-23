package updateall

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Phases of a run.
const (
	PhasePreparing = "preparing"
	// PhaseReady: the plan waits for its confirmation.
	PhaseReady    = "ready"
	PhaseApplying = "applying"
	PhaseDone     = "done"
)

// Outcomes of a run; "" until the phase is done.
const (
	RunCompleted   = "completed"
	RunFailed      = "failed"
	RunCancelled   = "cancelled"
	RunInterrupted = "interrupted"
)

// Kinds of a unit and of a skipped entry.
const (
	KindStack     = "stack"
	KindContainer = "container"
)

// Outcomes of a unit; "" while it waits or runs.
const (
	UnitUpdated    = "updated"
	UnitRolledBack = "rolled_back"
	UnitFailed     = "failed"
	UnitSkipped    = "skipped"
	UnitNotRun     = "not_run"
)

// Steps of a unit while it is worked on.
const (
	StepPull   = "pull"
	StepCheck  = "check"
	StepUpdate = "update"
)

// Reasons of a skipped or not run entry, and of a failed run, besides the
// codes of the single operations. Clients branch on them.
const (
	ReasonUnmanaged    = "unmanaged"
	ReasonLocal        = "local"
	ReasonPinned       = "pinned"
	ReasonError        = "error"
	ReasonDockpitStack = "dockpit_stack"
	ReasonStopped      = "stopped"
	ReasonUnitLimit    = "unit_limit"
	ReasonTakeover     = "takeover"
	ReasonForeignDraft = "foreign_draft"
	ReasonTooManyWarns = "too_many_warnings"
	// ReasonTooManyShared and ReasonTooManyServices: a list too long to show;
	// nothing is confirmed that is not shown.
	ReasonTooManyShared   = "too_many_shared"
	ReasonTooManyServices = "too_many_services"
	ReasonNoService       = "no_service"
	ReasonNotSelected     = "not_selected"
	ReasonCancelled       = "cancelled"
	ReasonTimeout         = "timeout"
	ReasonShutdown        = "shutdown"
	ReasonNotAuthorized   = "not_authorized"
	// ReasonVerify: a compose unit failed its verification; no further
	// compose unit runs.
	ReasonVerify      = "verify"
	ReasonUnsupported = "update_unsupported"
)

// Codes that are refusals of the operations and reasons as well.
const (
	CodeBusy              = dockeredit.ErrCodeBusy
	CodeRateLimited       = dockeredit.ErrCodeRateLimited
	CodeDenied            = dockeredit.ErrCodeDenied
	CodeConflict          = dockeredit.ErrCodeConflict
	CodeNotFound          = dockeredit.ErrCodeNotFound
	CodeInvalidInput      = dockeredit.ErrCodeInvalid
	CodeAckRequired       = dockeredit.ErrCodeAckRequired
	CodeCheckDisabled     = dockeredit.ErrCodeCheckDisabled
	CodeDockerUnavailable = "docker_unavailable"
	CodeInsufficientSpace = "insufficient_space"
	CodeRollbackFailed    = dockeredit.OutcomeRollbackFailed
)

// Error is a refused operation. Status is the HTTP status for the helper
// socket; Err goes to the helper log only.
type Error struct {
	Status     int
	Code       string
	RetryAfter int // seconds, for rate_limited and busy
	Err        error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

// Unit is one update of a run: a single container, or all affected services of
// one compose stack.
type Unit struct {
	// ID names the unit within its run.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Services are the services a stack unit updates, the selected ones and
	// those that follow them; StoppedServices of them get a new container that
	// is not started.
	Services        []string `json:"services"`
	StoppedServices []string `json:"stoppedServices"`
	// Selected is the preselection: off for origin_unverified and
	// writable_layer.
	Selected bool `json:"selected"`
	// Acknowledge are the codes apply must confirm for this unit.
	Acknowledge []string `json:"acknowledge"`
	// Ref, Changes, ImageChanges and SharedTag belong to a container unit.
	Ref          string                   `json:"ref,omitempty"`
	Changes      *dockeredit.LayerChanges `json:"changes,omitempty"`
	ImageChanges *dockeredit.ImageChanges `json:"imageChanges,omitempty"`
	SharedTag    *dockeredit.SharedTag    `json:"sharedTag,omitempty"`
	// Warnings belong to a stack unit: the new ones and those asked for on
	// every run. A stack unit has no automatic way back.
	Warnings []compose.Warning `json:"warnings"`

	Step    string `json:"step"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
	// JobID is the job of the unit's update: an edit job or a compose job.
	JobID string `json:"jobId"`
}

// Skipped is something with an update, or without a usable status, that the
// run leaves out.
type Skipped struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Stack   string `json:"stack,omitempty"`
	Service string `json:"service,omitempty"`
	Reason  string `json:"reason"`
}

// Status is the state of a run.
type Status struct {
	JobID   string `json:"jobId"`
	Phase   string `json:"phase"`
	Outcome string `json:"outcome"`
	// Reason says why the run ended without completing.
	Reason     string     `json:"reason"`
	StartedBy  string     `json:"startedBy"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	// ConfirmNonce is only in the answer to the admin who prepared the run,
	// with the same Verwaltungszugriff, while the plan can be applied.
	ConfirmNonce string     `json:"confirmNonce,omitempty"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
	Units        []Unit     `json:"units"`
	Skipped      []Skipped  `json:"skipped"`
}

// Limits of a run and of its requests.
const (
	MaxUnits = 64
	// MaxSkipped bounds the skipped list of an answer.
	MaxSkipped = 1024
	// MaxApplyBody bounds the body of apply: 64 units with every warning of a
	// container acknowledged.
	MaxApplyBody = 16 << 10
	maxCodes     = 16
)

var (
	reJobID = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	reUnit  = regexp.MustCompile(`^u[1-9][0-9]?$`)
	reCode  = regexp.MustCompile(`^[a-z_]{1,64}$`)
)

// ValidJobID reports whether id has the form of a run ID or nonce.
func ValidJobID(id string) bool { return reJobID.MatchString(id) }

// ValidUnitID reports whether id has the form of a unit ID.
func ValidUnitID(id string) bool { return reUnit.MatchString(id) }

// ValidCode reports whether c has the form of a warning or reason code.
func ValidCode(c string) bool { return reCode.MatchString(c) }

// Acknowledgement confirms the warnings of one unit.
type Acknowledgement struct {
	Unit  string   `json:"unit"`
	Codes []string `json:"codes"`
}

// ApplyRequest is the body of apply.
type ApplyRequest struct {
	ConfirmNonce string            `json:"confirmNonce"`
	Units        []string          `json:"units"`
	Acknowledged []Acknowledgement `json:"acknowledged"`
}

// DecodeApply reads an apply body strictly (16 KiB, unknown fields, duplicate
// keys and trailing data rejected) and checks the form of every value.
func DecodeApply(r io.Reader) (*ApplyRequest, error) {
	var a ApplyRequest
	if err := dockeredit.DecodeStrict(r, MaxApplyBody, &a); err != nil {
		return nil, fmt.Errorf("decode apply: %w", err)
	}
	bad := errors.New("apply fields")
	if !ValidJobID(a.ConfirmNonce) || len(a.Units) == 0 || len(a.Units) > MaxUnits ||
		len(a.Acknowledged) > MaxUnits {
		return nil, bad
	}
	units := map[string]bool{}
	for _, u := range a.Units {
		if !ValidUnitID(u) || units[u] {
			return nil, bad
		}
		units[u] = true
	}
	seen := map[string]bool{}
	for _, k := range a.Acknowledged {
		if !units[k.Unit] || seen[k.Unit] || len(k.Codes) > maxCodes ||
			slices.ContainsFunc(k.Codes, func(c string) bool { return !ValidCode(c) }) {
			return nil, bad
		}
		seen[k.Unit] = true
	}
	return &a, nil
}

// Audit operations of a run. The units write the events of a single update.
const (
	OpPrepare = "update_all_prepare"
	OpStart   = "update_all_start"
	OpEnd     = "update_all_end"
	OpCancel  = "update_all_cancel"
)

// AuditEvent is one audit record of a run.
type AuditEvent struct {
	Operation, Outcome string
	// User acts; Starter prepared the run, set where it can be another admin.
	User, Starter, JobID, Reason string
	// Units are the chosen units as kind:name; at the end of a run all units
	// as kind:name=outcome/reason, UnitsDropped counts those cut for size.
	Units        []string
	UnitsDropped int
	// The counts of update_all_end.
	Updated, RolledBack, Failed, Skipped, NotRun int
}
