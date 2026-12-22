package updatecheck

import (
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Container statuses (spec §5.3). Clients branch on them.
const (
	StatusCurrent         = dockeredit.UpdateStatusCurrent
	StatusUpdateAvailable = dockeredit.UpdateStatusAvailable
	StatusPinned          = "pinned"
	StatusLocal           = "local"
	StatusNotAllowed      = "not_allowed"
	StatusUnsupportedRef  = "unsupported_ref"
	// StatusUnmanagedCompose is the status of a Swarm container, and the one
	// the update operations give a container that is not managed.
	StatusUnmanagedCompose = "unmanaged_compose"
	StatusUnknown          = "unknown"
	StatusError            = "error"
)

// Codes of a status or of a check attempt (spec §5.3, §6.2).
const (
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
)

// Hints of a container status.
const (
	HintTagMoved   = "tag_moved"
	HintTagIgnored = "tag_ignored" // tag@digest: the tag is not followed
)

// Reasons why the check is off (spec §7.1).
const (
	ReasonNoRegistries = "registries_not_set"
	ReasonUnavailable  = "unavailable"
)

// Container is one entry of the list response.
type Container struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Stack   string `json:"stack"`
	Service string `json:"service"`
	// Compose marks a container of a registered Compose stack; it is not
	// updated by the routes of the other stacks.
	Compose bool `json:"compose,omitempty"`
	// Managed is false for Swarm containers and foreign Compose projects:
	// they are never updated by Dockpit.
	Managed bool `json:"managed"`
	// Origin is always empty: the consents are gone. It stays until the web
	// UI no longer requires the field (registry spec §13, R5).
	Origin       string    `json:"origin"`
	Ref          string    `json:"ref"`
	Status       string    `json:"status"`
	Code         string    `json:"code"`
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
