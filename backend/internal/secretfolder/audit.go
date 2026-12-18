package secretfolder

import "slices"

// Audit operations (spec §11); the sinks prefix them with
// "docker_stack_folder_".
const (
	OpPreview         = "preview"
	OpApplyStart      = "apply_start"
	OpApply           = "apply"
	OpRevokePreview   = "revoke_preview"
	OpRevoke          = "revoke"
	OpDenied          = "denied"
	OpStoreRejected   = "store_rejected"
	OpReleaseInactive = "release_inactive"
	// OpApplyInterrupted records a pending plan moved to interrupted.
	OpApplyInterrupted = "apply_interrupted"
)

// Abort reasons of apply (spec §11).
const (
	AbortTimeout        = "timeout"
	AbortCanceled       = "canceled"
	AbortOutputLimit    = "output_limit"
	AbortUnitError      = "unit_error"
	AbortChanged        = "changed"
	AbortVerifyFailed   = "verify_failed"
	AbortStoreFailed    = "store_failed"
	AbortPendingFailed  = "pending_failed"
	AbortRollbackFailed = "rollback_failed"
)

// Reasons of store_rejected for the journal files.
const (
	ReasonPendingInvalid     = "pending_invalid"
	ReasonInterruptedInvalid = "interrupted_invalid"
)

// AuditEvent is one audit record of the folder operations. It holds the
// validated relative path, IDs and fixed codes, never file names from the
// folder, contents or error texts.
type AuditEvent struct {
	Operation string
	Outcome   string
	User      string
	RequestID string
	Path      string
	ID        string
	Owner     string
	OwnerUID  uint32
	Create    bool
	Fix       string
	// Created and Changed count the objects an apply was to make and re-mode;
	// 0 if no plan was sent.
	Created, Changed int
	Codes            []string
	RolledBack       bool
	// UnitStopped says whether the folder unit is proven inactive; nil if it
	// did not run.
	UnitStopped *bool
	// Reason is the abort reason of apply, the reason of release_inactive,
	// [ReasonNotDurable] or [ReasonAnswerRejected].
	Reason string
}

// maxAuditCodes bounds Codes; the catalogue is smaller.
const maxAuditCodes = 24

// addCodes records the codes of findings, each once.
func (e *AuditEvent) addCodes(findings []Finding) {
	for _, f := range findings {
		if len(e.Codes) < maxAuditCodes && !slices.Contains(e.Codes, f.Code) {
			e.Codes = append(e.Codes, f.Code)
		}
	}
}
