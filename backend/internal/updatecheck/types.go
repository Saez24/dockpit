package updatecheck

import (
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Container statuses (spec §5.3). Clients branch on them.
const (
	StatusCurrent          = dockeredit.UpdateStatusCurrent
	StatusUpdateAvailable  = dockeredit.UpdateStatusAvailable
	StatusPinned           = "pinned"
	StatusLocal            = "local"
	StatusNotAllowed       = "not_allowed"
	StatusUnsupportedRef   = "unsupported_ref"
	StatusUnmanagedCompose = "unmanaged_compose"
	StatusUnknown          = "unknown"
	StatusError            = "error"
)

// Codes of a status or of a check attempt (spec §5.3, §6.2).
const (
	CodeOriginUnconfirmed   = "origin_unconfirmed"
	CodeImageNotFound       = "image_not_found"
	CodeRegistryRateLimited = "registry_rate_limited"
	CodeRegistryUnreachable = "registry_unreachable"
	CodeRegistryInsecure    = "registry_insecure"
	CodeTimeout             = "timeout"
	CodeCheckFailed         = "check_failed"
	CodeRegistryAuthFailed  = registryauth.CodeRegistryAuthFailed
)

// Error codes of the operations (spec §7.3).
const (
	CodeCheckDisabled     = "update_check_disabled"
	CodeRateLimited       = "rate_limited"
	CodeInvalidInput      = dockeredit.ErrCodeInvalid
	CodeDockerUnavailable = "docker_unavailable"
	// The origin list is full (withdrawing entries helps) or unreadable,
	// invalid or not writable (the administrator has to look at it). Neither
	// means that the check is off.
	CodeOriginListFull        = "origin_list_full"
	CodeOriginListUnavailable = "origin_list_unavailable"
)

// Hints of a container status.
const (
	HintTagMoved   = "tag_moved"
	HintTagIgnored = "tag_ignored" // tag@digest: the tag is not followed
)

// Reasons why the check is off (spec §7.1).
const (
	ReasonNotConfigured = "not_configured"
	ReasonNoRegistries  = "registries_not_set"
	ReasonUnavailable   = "unavailable"
)

// Origins of the proof of a reference (spec §5.5).
const (
	OriginPulled  = "pulled"
	OriginConsent = "consent"
)

// Container is one entry of the list response.
type Container struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Stack   string `json:"stack"`
	Service string `json:"service"`
	// Compose marks a container of a registered Compose stack; it is not
	// updated by the routes of the other stacks.
	Compose      bool      `json:"compose,omitempty"`
	Ref          string    `json:"ref"`
	Status       string    `json:"status"`
	Code         string    `json:"code"`
	Origin       string    `json:"origin"`
	Hints        []string  `json:"hints"`
	RemoteDigest string    `json:"remoteDigest"`
	CheckedAt    time.Time `json:"checkedAt,omitzero"`
}

// List is the response of docker.update.list.
type List struct {
	Enabled    bool        `json:"enabled"`
	Reason     string      `json:"reason"`
	Running    bool        `json:"running"`
	LastRunAt  time.Time   `json:"lastRunAt,omitzero"`
	NextRunAt  time.Time   `json:"nextRunAt,omitzero"`
	Containers []Container `json:"containers"`
}

// CheckStarted is the answer of docker.update.check.
type CheckStarted struct {
	Running bool `json:"running"`
}

// Limits of the origins request (spec §7.1).
const (
	MaxOriginsBody = 4 << 10
	maxOriginRefs  = 32
)

// OriginsRequest is the body of docker.update.origins.set.
type OriginsRequest struct {
	Refs    []string `json:"refs"`
	Allowed *bool    `json:"allowed"`
}

// Error is a classified failure of an operation. Err holds details for the
// helper log only.
type Error struct {
	Status int
	Code   string
	Err    error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }
