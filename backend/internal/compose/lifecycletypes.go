package compose

import (
	"io"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Requests and answers of stop, start, remove and unregister (spec §11).

// Kinds of a job.
const (
	KindDeploy = "deploy"
	KindStop   = "stop"
	KindStart  = "start"
	KindRemove = "remove"
)

// Kinds of an object of a job.
const (
	ObjectContainer = "container"
	ObjectNetwork   = "network"
	ObjectVolume    = "volume"
)

// Results of an object; "" while it is pending.
const (
	ResultStopped     = "stopped"
	ResultStarted     = "started"
	ResultUnchanged   = "unchanged"
	ResultRemoved     = "removed"
	ResultAlreadyGone = "already_gone"
	ResultKept        = "kept"
	ResultFailed      = "failed"
)

// Notes of a job.
const (
	NoteNetworkKept   = "network_kept"
	NoteVolumeKept    = "volume_kept"
	NoteRestartFailed = "restart_failed"
)

// Classes of a container in the removal preview. Own and confirmed ones are
// removed (SC-19).
const (
	ClassOwn       = "own"
	ClassConfirmed = "confirmed"
	ClassForeign   = "foreign"
	ClassOneoff    = "oneoff"
)

// Reasons a network or volume stays.
const (
	KeepChosen     = dockeredit.StackKeepChosen
	KeepExternal   = dockeredit.StackKeepExternal
	KeepInUse      = dockeredit.StackKeepInUse
	KeepNotOwned   = dockeredit.StackKeepNotOwned
	KeepUnreadable = dockeredit.StackKeepUnreadable
)

// Warnings of the removal preview.
const (
	RemoveWarnForeign          = dockeredit.WarnUnrelatedContainers
	RemoveWarnAnonymous        = dockeredit.WarnAnonymousVolumesOrphaned
	RemoveWarnNetworkNamespace = dockeredit.WarnNetworkNamespace
	RemoveWarnDataLoss         = dockeredit.WarnVolumesDataLoss
	RemoveWarnReferences       = dockeredit.WarnReferencesUnchecked
	RemoveWarnContainerData    = dockeredit.WarnContainerDataLost
)

// JobObject is one object stop, start or remove works on.
type JobObject struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Result string `json:"result"`
}

// RemovePreviewRequest is the body of remove.preview.
type RemovePreviewRequest struct {
	DeleteVolumes *bool `json:"deleteVolumes"`
}

// DecodeRemovePreview reads {"deleteVolumes": bool}.
func DecodeRemovePreview(r io.Reader) (RemovePreviewRequest, error) {
	v, err := decode[RemovePreviewRequest](r, MaxSmallBody)
	if err == nil && v.DeleteVolumes == nil {
		err = &Error{Code: CodeBadRequest}
	}
	return v, err
}

// RemoveRequest starts the removal a preview confirmed.
type RemoveRequest struct {
	ConfirmNonce string `json:"confirmNonce"`
	ConfirmName  string `json:"confirmName"`
}

// DecodeRemove reads a remove body.
func DecodeRemove(r io.Reader) (RemoveRequest, error) {
	v, err := decode[RemoveRequest](r, MaxSmallBody)
	if err == nil && (v.ConfirmNonce == "" || len(v.ConfirmNonce) > maxConfirm || len(v.ConfirmName) > maxConfirm) {
		err = &Error{Code: CodeBadRequest}
	}
	return v, err
}

// UnregisterRequest deletes a registration.
type UnregisterRequest struct {
	ConfirmName string `json:"confirmName"`
}

// DecodeUnregister reads an unregister body.
func DecodeUnregister(r io.Reader) (UnregisterRequest, error) {
	v, err := decode[UnregisterRequest](r, MaxSmallBody)
	if err == nil && len(v.ConfirmName) > maxConfirm {
		err = &Error{Code: CodeBadRequest}
	}
	return v, err
}

// UnregisterResult answers unregister.
type UnregisterResult struct {
	Name string `json:"name"`
}

// RemoveContainer is one container of the removal preview.
type RemoveContainer struct {
	Service     string `json:"service"`
	Name        string `json:"name"`
	Class       string `json:"class"`
	State       string `json:"state"`
	StopTimeout int    `json:"stopTimeout"`
}

// RemoveResource is one network or volume of the removal preview.
type RemoveResource struct {
	Name   string `json:"name"`
	Remove bool   `json:"remove"`
	Reason string `json:"reason"`
}

// RemovePreview answers remove.preview.
type RemovePreview struct {
	Name          string            `json:"name"`
	DeleteVolumes bool              `json:"deleteVolumes"`
	Containers    []RemoveContainer `json:"containers"`
	Networks      []RemoveResource  `json:"networks"`
	Volumes       []RemoveResource  `json:"volumes"`
	Warnings      []string          `json:"warnings"`
	// UncheckedStacks are registrations whose external names could not be
	// read.
	UncheckedStacks []string `json:"uncheckedStacks"`
	// Calls are the engine requests of the job, in order.
	Calls []string `json:"calls"`
	// KeepsState: the asking admin is not the owner, so the deployed state
	// stays.
	KeepsState   bool      `json:"keepsState"`
	ConfirmNonce string    `json:"confirmNonce"`
	ExpiresAt    time.Time `json:"expiresAt"`
}
