package compose

import (
	"io"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Limits of the request bodies (spec §4).
const (
	MaxFileBody   = 1600 << 10
	MaxVarsBody   = 512 << 10
	MaxSmallBody  = 1 << 10
	MaxResponse   = 2 << 20
	MaxYAML       = 256 << 10
	maxDotenvFile = 64 << 10
)

// Availability says whether stacks can be used on this host (spec §5.0).
type Availability struct {
	OK         bool   `json:"ok"`
	Reason     string `json:"reason"`
	Version    string `json:"version"`
	MinVersion string `json:"minVersion"`
}

// Reasons of an unavailable Compose.
const (
	ReasonMissing       = "compose_missing"
	ReasonUntrusted     = "compose_untrusted"
	ReasonOutdated      = "compose_outdated"
	ReasonDBus          = "dbus_missing"
	ReasonDockerSocket  = "docker_socket_unusable"
	composeBinary       = "/usr/libexec/docker/cli-plugins/docker-compose"
	MinVersion          = "2.30.2"
	maxVersionOutput    = 128
	maxVersionComponent = 6
)

// States of the containers of a project.
const (
	StateNotDeployed = "not_deployed"
	StateRunning     = "running"
	StatePartial     = "partial"
	StateStopped     = "stopped"
	StateUnknown     = "unknown"
)

// States of the files of a registered project.
const (
	FileOK             = "ok"
	FileMissing        = "missing"
	FileOwnerChanged   = "owner_changed"
	FileStorageInvalid = "storage_invalid"
)

// Why a stack is read-only for an admin.
const (
	ReadonlyNotOwner     = "not_owner"
	ReadonlyOwnerChanged = "owner_changed"
	// ReadonlyAccount: the folder is not below the home of the owner.
	ReadonlyAccount = "account"
)

// Containers counts the containers of a project.
type Containers struct {
	Total   int `json:"total"`
	Running int `json:"running"`
}

// Project is one entry of the list. Foreign projects carry name, state and
// counts only.
type Project struct {
	Name              string     `json:"name"`
	Registered        bool       `json:"registered"`
	Adoptable         bool       `json:"adoptable"`
	Dir               string     `json:"dir"`
	File              string     `json:"file"`
	Owner             string     `json:"owner"`
	State             string     `json:"state"`
	Containers        Containers `json:"containers"`
	ForeignContainers int        `json:"foreignContainers"`
	FileState         string     `json:"fileState"`
	LastOutcome       string     `json:"lastOutcome"`
}

// ListResult answers compose.list.
type ListResult struct {
	Availability      Availability `json:"availability"`
	DockerUnavailable bool         `json:"dockerUnavailable"`
	// Home is the home of the asking user below /home, for the suggestion of a
	// project folder; dockpitd fills it in.
	Home     string    `json:"home"`
	Projects []Project `json:"projects"`
}

// GetResult answers compose.get. Variables are names only; Deployed is null
// until a deployment succeeded.
type GetResult struct {
	Name           string   `json:"name"`
	Dir            string   `json:"dir"`
	File           string   `json:"file"`
	Owner          string   `json:"owner"`
	YAML           string   `json:"yaml"`
	Revision       string   `json:"revision"`
	ChangedOutside bool     `json:"changedOutside"`
	FileState      string   `json:"fileState"`
	Writable       bool     `json:"writable"`
	ReadonlyReason string   `json:"readonlyReason"`
	ACL            bool     `json:"acl"`
	Profiles       []string `json:"profiles"`
	Variables      []string `json:"variables"`
	VarsRevision   string   `json:"varsRevision"`
	LastOutcome    string   `json:"lastOutcome"`
	// LastJobID is the job of the last deployment, also a running one; only
	// its user can read it.
	LastJobID string        `json:"lastJobId"`
	Deployed  *DeployedInfo `json:"deployed"`
}

// DeployedInfo describes the last successful deployment.
type DeployedInfo struct {
	At           time.Time `json:"at"`
	By           string    `json:"by"`
	Revision     string    `json:"revision"`
	VarsRevision string    `json:"varsRevision"`
	Profiles     []string  `json:"profiles"`
}

// RegisterRequest registers a project. Without YAML an existing file is taken
// over, with it (also empty) the file is created.
type RegisterRequest struct {
	Dir  string  `json:"dir"`
	File string  `json:"file"`
	YAML *string `json:"yaml,omitempty"`
}

// SaveRequest replaces the compose file.
type SaveRequest struct {
	YAML         *string `json:"yaml"`
	BaseRevision string  `json:"baseRevision"`
}

// RevisionResult answers register and save.
type RevisionResult struct {
	Revision string `json:"revision"`
}

// VarsSaveRequest changes variables.
type VarsSaveRequest struct {
	Set              map[string]string `json:"set"`
	Delete           []string          `json:"delete"`
	BaseVarsRevision string            `json:"baseVarsRevision"`
}

// VarsResult answers vars.save.
type VarsResult struct {
	VarsRevision string   `json:"varsRevision"`
	Variables    []string `json:"variables"`
}

// RevealRequest asks for one value.
type RevealRequest struct {
	Key string `json:"key"`
}

// RevealResult answers vars.reveal.
type RevealResult struct {
	Value string `json:"value"`
}

// ImportRequest imports the .env file of the project folder.
type ImportRequest struct {
	Overwrite bool `json:"overwrite"`
}

// Skipped is a line of a .env file that was not imported; it never carries
// text of the line.
type Skipped struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// ImportResult answers vars.import.
type ImportResult struct {
	Imported     []string  `json:"imported"`
	Skipped      []Skipped `json:"skipped"`
	VarsRevision string    `json:"varsRevision"`
}

// decode reads exactly one JSON value of at most limit bytes strictly.
func decode[T any](r io.Reader, limit int64) (T, error) {
	var v T
	if err := dockeredit.DecodeStrict(r, limit, &v); err != nil {
		return v, &Error{Code: CodeBadRequest, Err: errBody}
	}
	return v, nil
}

// DecodeRegister reads a register body.
func DecodeRegister(r io.Reader) (RegisterRequest, error) {
	v, err := decode[RegisterRequest](r, MaxFileBody)
	if err == nil && (v.Dir == "" || v.File == "") {
		err = &Error{Code: CodeBadRequest}
	}
	return v, err
}

// DecodeSave reads a save body.
func DecodeSave(r io.Reader) (SaveRequest, error) {
	v, err := decode[SaveRequest](r, MaxFileBody)
	if err == nil && (v.YAML == nil || !ValidRevision(v.BaseRevision)) {
		err = &Error{Code: CodeBadRequest}
	}
	return v, err
}

// DecodeVarsSave reads a vars.save body.
func DecodeVarsSave(r io.Reader) (VarsSaveRequest, error) {
	return decode[VarsSaveRequest](r, MaxVarsBody)
}

// DecodeReveal reads a vars.reveal body.
func DecodeReveal(r io.Reader) (RevealRequest, error) { return decode[RevealRequest](r, MaxSmallBody) }

// DecodeImport reads a vars.import body.
func DecodeImport(r io.Reader) (ImportRequest, error) { return decode[ImportRequest](r, MaxSmallBody) }
