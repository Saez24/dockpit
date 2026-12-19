// Package secretfolder implements the secret folders an admin releases under
// "Stacks" (docs/specs/stack-folders.md): the helper's own store, the
// read-only check of a folder in the admin's home, the release and revoke
// operations and the view of the env reader on the stored releases.
//
// Apply can create folders and remove mode bits, through a transient unit
// that runs as the admin; the helper itself never writes below /home. On a
// host that cannot run that unit, create and fix are refused (spec §5).
package secretfolder

import "time"

// Fixed error codes of the folder operations (spec §10.2).
const (
	CodeInvalid     = "invalid_input"
	CodeElevation   = "elevation_required"
	CodeAccount     = "secret_folder_account"
	CodeNotFound    = "secret_folder_not_found"
	CodeConflict    = "secret_folder_conflict"
	CodeChanged     = "secret_folder_changed"
	CodeNonce       = "conflict"
	CodeBusy        = "busy"
	CodeBlocked     = "secret_folder_blocked"
	CodeLimit       = "secret_folder_limit"
	CodeRateLimited = "rate_limited"
	CodeTooMany     = "too_many_confirmations"
	CodeApplyFailed = "secret_folder_apply_failed"
	CodeDisabled    = "secret_folders_disabled"
	CodeUnavailable = "secret_folders_unavailable"
)

// Finding codes of the check (spec §6).
const (
	FindMissing         = "missing"
	FindWritable        = "group_or_other_writable"
	FindLooseMode       = "loose_mode"
	FindForeignOwner    = "foreign_owner"
	FindACL             = "acl_present"
	FindSymlink         = "symlink"
	FindSymlinkEntry    = "symlink_entry"
	FindHardlinked      = "hardlinked"
	FindMountBoundary   = "mount_boundary"
	FindSpecialFile     = "special_file"
	FindUnreadable      = "unreadable"
	FindNameUnsupported = "name_unsupported"
	FindPolicyOverlap   = "policy_overlap"
	FindSpecialBits     = "special_bits"
	FindSystemUntrusted = "system_untrusted"
	FindContainsCompose = "contains_compose_files"
	FindTreeTooLarge    = "tree_too_large"
)

// Warning codes of preview and apply.
const (
	WarnLooseMode    = FindLooseMode
	WarnComposeFiles = FindContainsCompose
	// WarnSudoChown marks a command that runs chown with root (spec §6.1).
	WarnSudoChown = "sudo_chown"
	// WarnRename marks the mv command: containers that bind the path see the
	// new empty folder after a restart.
	WarnRename = "renamed_folder"
	// WarnInterruptedCleared tells that a successful apply removes the
	// interrupted entry of the path (spec §7.5).
	WarnInterruptedCleared = "interrupted_cleared"
)

// Reasons why an account may not release folders (spec §3).
const (
	AccountName      = "name"
	AccountLookup    = "lookup"
	AccountUID       = "uid"
	AccountHome      = "home"
	AccountNotAdmin  = "not_admin"
	AccountHardlinks = "protected_hardlinks"
	AccountHomeOwner = "home_owner"
)

// Fixed reasons of release_inactive (spec §11), also used as list codes.
const (
	ReasonSwitchOff      = "switch_off"
	ReasonAccount        = "account"
	ReasonUIDChanged     = "uid_changed"
	ReasonPolicyOverlap  = FindPolicyOverlap
	ReasonUntrustedOwner = "untrusted_owner"
	ReasonUntrustedMode  = "untrusted_mode"
	ReasonACL            = "acl"
	ReasonMountBoundary  = FindMountBoundary
	ReasonMissing        = FindMissing
	ReasonTimeout        = "timeout"
)

// ReasonNotDurable is the audit reason of an apply or revoke that is in
// effect although the state directory could not be synced.
const ReasonNotDurable = "not_durable"

// ReasonAnswerRejected is the audit reason of dockpitd for an answer of the
// helper that it could not read or that failed its check. The operation may
// have taken effect.
const ReasonAnswerRejected = "answer_rejected"

// Sources and states of a listed folder.
const (
	SourceUI     = "ui"
	SourcePolicy = "policy"

	StateActive  = "active"
	StateBlocked = "blocked"
	StateMissing = "missing"
)

// FixNone and the other correction modes of preview (spec §5). While changes
// are unavailable only FixNone without create is accepted.
const (
	FixNone    = "none"
	FixMinimal = "minimal"
	FixStrict  = "strict"
)

// Error is a classified failure of a folder operation. It carries no paths
// beyond the findings and no system error text.
type Error struct {
	Code string
	// Reason is the account reason of [CodeAccount].
	Reason string
	// Findings explain [CodeBlocked].
	Findings []Finding
	// RolledBack is set for [CodeApplyFailed].
	RolledBack *bool
	// Create and Fix are the request of a failed apply, set for
	// [CodeApplyFailed]; dockpitd does not know them otherwise (spec §10.1).
	Create bool
	Fix    string
	// UndoCommands restore the old state, for [CodeApplyFailed] without a
	// rollback.
	UndoCommands []string
	// ChangesUnavailable marks a refused create or fix.
	ChangesUnavailable bool
	// Err is the cause, for the helper log only.
	Err error
}

// Error implements the error interface.
func (e *Error) Error() string { return "secret folder: " + e.Code }

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

func fail(code string, err error) *Error { return &Error{Code: code, Err: err} }

// Finding is one result of the check. Entry is relative to the admin's home
// ("." is the home itself, "" stands for "/" and "/home"); a name outside the
// segment pattern is shown escaped (ASCII only).
type Finding struct {
	Code          string `json:"code"`
	Entry         string `json:"entry"`
	Mode          string `json:"mode,omitempty"`
	ManualCommand string `json:"manualCommand,omitempty"`
}

// Size limits of findings. dockpitd rejects an answer with a longer entry or
// command, so the helper shortens or drops them itself, and it bounds the
// encoded findings of one answer well below the response limit.
const (
	MaxEntryLen      = 2048
	MaxCommandLen    = 4096
	maxFindingsBytes = 192 << 10
)

// Change is one file system change of a preview or an apply.
type Change struct {
	Op    string `json:"op"`
	Entry string `json:"entry"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// FolderView is one folder of the list.
type FolderView struct {
	ID       string   `json:"id"`
	Owner    string   `json:"owner"`
	OwnerUID uint32   `json:"ownerUid"`
	Own      bool     `json:"own"`
	Path     string   `json:"path"`
	Source   string   `json:"source"`
	State    string   `json:"state"`
	Codes    []string `json:"codes"`
}

// ListResult answers list. Interrupted holds the entries of the caller only.
type ListResult struct {
	Enabled            bool              `json:"enabled"`
	ChangesUnavailable bool              `json:"changesUnavailable"`
	Home               string            `json:"home"`
	Interrupted        []InterruptedView `json:"interrupted"`
	Folders            []FolderView      `json:"folders"`
}

// PreviewRequest is the body of preview. A missing fix means the default
// "minimal" of the spec, which is refused while changes are unavailable.
type PreviewRequest struct {
	Path   string `json:"path"`
	Create bool   `json:"create"`
	Fix    string `json:"fix"`
}

// PreviewResult answers preview. Without Releasable there is no nonce.
type PreviewResult struct {
	Path               string     `json:"path"`
	ChangesUnavailable bool       `json:"changesUnavailable"`
	Findings           []Finding  `json:"findings"`
	Changes            []Change   `json:"changes"`
	Commands           []string   `json:"commands"`
	Warnings           []string   `json:"warnings"`
	Releasable         bool       `json:"releasable"`
	ConfirmNonce       string     `json:"confirmNonce,omitempty"`
	ExpiresAt          *time.Time `json:"expiresAt,omitempty"`
}

// ConfirmRequest is the body of apply and revoke.
type ConfirmRequest struct {
	ConfirmNonce string `json:"confirmNonce"`
	ConfirmName  string `json:"confirmName"`
}

// ApplyResult answers apply.
type ApplyResult struct {
	Folder       FolderView `json:"folder"`
	Applied      []Change   `json:"applied"`
	UndoCommands []string   `json:"undoCommands"`
	Warnings     []string   `json:"warnings"`
	Create       bool       `json:"create"`
	Fix          string     `json:"fix"`
}

// RevokePreviewResult answers revoke.preview.
type RevokePreviewResult struct {
	ID           string    `json:"id"`
	Owner        string    `json:"owner"`
	OwnerUID     uint32    `json:"ownerUid"`
	Own          bool      `json:"own"`
	Path         string    `json:"path"`
	CreatedAt    time.Time `json:"createdAt"`
	ConfirmName  string    `json:"confirmName"`
	ConfirmNonce string    `json:"confirmNonce"`
	ExpiresAt    time.Time `json:"expiresAt"`
}
