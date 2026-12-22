package compose

import (
	"errors"
	"fmt"
)

// Codes of the compose operations (docs/API.md).
const (
	CodeBadRequest       = "bad_request"
	CodeInvalidInput     = "invalid_input"
	CodeElevation        = "elevation_required"
	CodeNotFound         = "stack_not_found"
	CodeExists           = "stack_exists"
	CodeRevision         = "stack_revision_conflict"
	CodeStorage          = "stack_storage_invalid"
	CodeLimit            = "stack_limit"
	CodeUnavailableStack = "stack_unavailable"
	CodeBusy             = "busy"
	CodeRateLimited      = "rate_limited"
	CodeInternal         = "internal"
	CodeUnavailable      = "compose_unavailable"
	CodeFileUnreadable   = "compose_file_unreadable"
	CodeFileReadonly     = "compose_file_readonly"
	CodeOwnerChanged     = "compose_owner_changed"
	CodeFileMissing      = "compose_file_missing"
	CodeFileExists       = "compose_file_exists"
	CodeFileInvalid      = "compose_file_invalid"
	CodeDirInvalid       = "compose_dir_invalid"
	CodeVariable         = "compose_variable_invalid"
	// CodeInvalid: Compose refused the files or the model is not accepted; see
	// Findings.
	CodeInvalid             = "compose_invalid"
	CodePreviousUnavailable = "compose_previous_unavailable"
	CodeAckRequired         = "compose_ack_required"
	// CodeAPISocketCredentials: the run would get a registry login, and a
	// service asks for use_api_socket, which hands it to the container (UR-8).
	CodeAPISocketCredentials = "compose_api_socket_credentials"
	// CodeDenied: the confirmation is unknown, used or expired, or the typed
	// name is wrong.
	CodeDenied = "denied"
	// CodeJobNotFound: no such job of this user.
	CodeJobNotFound          = "not_found"
	CodeConflict             = "conflict"
	CodeDockerUnavailable    = "docker_unavailable"
	CodeTooManyConfirmations = "too_many_confirmations"
	// CodeNoChanges: there is nothing to remove.
	CodeNoChanges = "no_changes"
)

// Reasons of the codes above.
const (
	ReasonAccount      = "account"
	ReasonOwner        = "owner"
	ReasonForm         = "form"
	ReasonOutsideHome  = "outside_home"
	ReasonHidden       = "hidden"
	ReasonSymlink      = "symlink"
	ReasonNotDirectory = "not_directory"
	ReasonInUse        = "in_use"
	ReasonName         = "name"
	ReasonReserved     = "reserved"
	ReasonValue        = "value"
	ReasonLimit        = "limit"
	ReasonUnknown      = "unknown"
	// ReasonResources: containers or networks of the project are left.
	ReasonResources = "resources"
	// ReasonDotenv: compose_file_missing means only the .env file of the
	// project folder; folder and compose file are there.
	ReasonDotenv = "dotenv"
)

var errBody = errors.New("invalid request body")

// Error is a classified failure. Code, Reason, Key and RetryAfter may reach
// the client; Err goes to the log of the helper only and never holds YAML,
// values or lines of a .env file.
type Error struct {
	Code, Reason string
	// Key is the variable of a compose_variable_invalid, only if it has the
	// form of a name.
	Key string
	// RetryAfter is in seconds, for rate_limited and busy.
	RetryAfter int
	// Unknown reports that a write may or may not have happened.
	Unknown bool
	// Findings and Output belong to compose_invalid. Output can hold values
	// and goes to the client only, never to a log.
	Findings []Finding
	Output   string
	Err      error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("compose: %s: %v", e.Code, e.Err)
	}
	return "compose: " + e.Code
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

func fail(code, reason string, err error) *Error { return &Error{Code: code, Reason: reason, Err: err} }
