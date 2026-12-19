package updatecheck

// Audit operations (spec §11).
const (
	OpCheckStart = "update_check_start"
	OpCheckRun   = "update_check_run"
	OpOriginSet  = "update_origin_set"
)

// SystemUser is the actor of a scheduled or finished run.
const SystemUser = "system"

// AuditEvent is one audit record of the update check. It never carries
// registry raw text or tokens; a run record carries numbers only.
type AuditEvent struct {
	Operation string
	Outcome   string
	User      string
	// Refs and Allowed belong to update_origin_set.
	Refs    []string
	Allowed bool
	// Run numbers of update_check_run.
	Checked, Available, Errors, Skipped int
	DurationMS                          int64
}
