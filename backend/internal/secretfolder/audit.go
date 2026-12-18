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
	// Created and Changed count objects made and re-moded (always 0 until
	// changes exist).
	Created, Changed int
	Codes            []string
	RolledBack       bool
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
