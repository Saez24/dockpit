package updatecheck

// Audit operations (spec §11).
const (
	OpCheckStart     = "update_check_start"
	OpCheckRun       = "update_check_run"
	OpSettingsUpdate = "settings_update"
	// OpPreviewQuery records the query of an update preview that sent a stored
	// credential; the user is on the preview's own record.
	OpPreviewQuery = "update_preview_query"
)

// SystemUser is the actor of a scheduled or finished run.
const SystemUser = "system"

// AuditEvent is one audit record of the update check. It never carries
// registry raw text or tokens; a run record carries numbers only.
type AuditEvent struct {
	Operation string
	Outcome   string
	User      string
	// OldHours and NewHours belong to settings_update.
	OldHours, NewHours int
	// Run numbers of update_check_run.
	Checked, Available, Errors, Skipped int
	DurationMS                          int64
	// Registries are those a run or a preview query sent a stored credential to (names only).
	Registries []string
}
