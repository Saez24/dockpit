package compose

import (
	"io"
	"regexp"
	"slices"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Sources and pull policies of a check.
const (
	SourceFile     = "file"
	SourceDeployed = "deployed"
	PullMissing    = "missing"
	PullAlways     = "always"
)

// Bounds of a check.
const (
	MaxCheckBody     = 16 << 10
	MaxComposeOutput = 8 << 10
	// MaxRawOutput is what the config worker captures of stderr; the helper
	// masks it before it cuts it to MaxComposeOutput.
	MaxRawOutput       = 64 << 10
	defaultWaitSeconds = 60
	minWaitSeconds     = 10
	maxWaitSeconds     = 600
	maxProfiles        = 16
	maxSelection       = 64
	// Caps of the lists of an answer; a model that exceeds them is rejected.
	MaxFindings     = 200
	MaxWarnings     = 500
	MaxWarningValue = 2 << 10
	MaxInputs       = 32
	MaxBinds        = 512
)

// Categories of needsAck (spec §6).
const (
	AckWarnings     = "warnings"
	AckTakeover     = "takeover"
	AckForeignDraft = "foreign_draft"
	// AckOriginUnverified is asked for on every run that may replace an image
	// without a proof of origin (registry spec §6.2, R-3).
	AckOriginUnverified = "origin_unverified"
	// AckWritableLayer is asked for on every run that may replace a container
	// with changes of its own (§6.2, R-3).
	AckWritableLayer = "writable_layer"
	// AckInputsChanged is asked for on every service update whose secrets or
	// configs differ from the deployed ones (§6.3).
	AckInputsChanged = "inputs_changed"
	// AckContainerReference is asked for on every run that replaces a
	// container another one uses by container: (N-15).
	AckContainerReference = "container_reference_external"
)

// Levels of a warning.
const (
	LevelNormal = "normal"
	LevelHigh   = "high"
)

// Reasons of a foreign_draft dialog.
const (
	DraftOthersWritable  = "others_writable"
	DraftNotOwner        = "not_owner"
	DraftOwnerChanged    = "owner_changed"
	DraftContainerWrites = "container_writable"
	DraftBindProject     = "bind_contains_project"
)

var reProfile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// ValidProfile reports whether p has the form of a profile name.
func ValidProfile(p string) bool { return reProfile.MatchString(p) }

var reService = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// ValidService reports whether s has the form of a service name.
func ValidService(s string) bool { return reService.MatchString(s) }

// Selection is what a service update concerns (registry spec §6.3). The lists
// are sorted and never null.
type Selection struct {
	// Selected are the services of the request, Added those that depend on
	// them and are updated with them. Stopped are the ones of both that have no
	// running container: they get a new one that is not started.
	Selected []string `json:"selected"`
	Added    []string `json:"added"`
	Stopped  []string `json:"stopped"`
}

// all returns selected and added, sorted.
func (s *Selection) all() []string {
	out := slices.Concat(s.Selected, s.Added)
	slices.Sort(out)
	return out
}

// CheckRequest asks for a check of a stack.
type CheckRequest struct {
	Source      string   `json:"source"`
	Revision    string   `json:"revision"`
	Profiles    []string `json:"profiles"`
	Pull        string   `json:"pull"`
	WaitSeconds int      `json:"waitSeconds"`
	// Services limits an update to these services of the deployed state; null
	// means the whole stack. Only with source "deployed" and pull "always".
	Services []string `json:"services,omitempty"`
}

// DecodeCheck reads and validates a check body and fills in the defaults.
func DecodeCheck(r io.Reader) (CheckRequest, error) {
	v, err := decode[CheckRequest](r, MaxCheckBody)
	if err != nil {
		return v, err
	}
	return v, v.normalize()
}

// normalize validates the request and fills in the defaults.
func (v *CheckRequest) normalize() error {
	bad := &Error{Code: CodeBadRequest}
	if v.Pull == "" {
		v.Pull = PullMissing
	}
	if v.WaitSeconds == 0 {
		v.WaitSeconds = defaultWaitSeconds
	}
	switch {
	case v.Source != SourceFile && v.Source != SourceDeployed,
		v.Pull != PullMissing && v.Pull != PullAlways,
		v.WaitSeconds < minWaitSeconds || v.WaitSeconds > maxWaitSeconds,
		v.Source == SourceFile && !ValidRevision(v.Revision),
		// The deployed state brings its revision and profiles with it.
		v.Source == SourceDeployed && (v.Revision != "" || len(v.Profiles) > 0),
		len(v.Profiles) > maxProfiles:
		return bad
	}
	// An empty list is refused: dropped on the way it would mean everything.
	if v.Services != nil {
		if len(v.Services) == 0 || len(v.Services) > maxSelection || v.Source != SourceDeployed ||
			v.Pull != PullAlways || slices.ContainsFunc(v.Services, func(s string) bool { return !ValidService(s) }) {
			return bad
		}
		sorted := slices.Sorted(slices.Values(v.Services))
		if len(slices.Compact(slices.Clone(sorted))) != len(sorted) {
			return bad
		}
		v.Services = sorted
	}
	seen := map[string]bool{}
	for _, p := range v.Profiles {
		if !ValidProfile(p) || seen[p] {
			return bad
		}
		seen[p] = true
	}
	if v.Profiles == nil {
		v.Profiles = []string{}
	}
	return nil
}

// Finding says why a model is rejected, or what is missing before it can be
// deployed. Name and Path are shown to the admin and never logged.
type Finding struct {
	Code    string `json:"code"`
	Service string `json:"service,omitempty"`
	Key     string `json:"key,omitempty"`
	Line    int    `json:"line,omitempty"`
	Name    string `json:"name,omitempty"`
	Path    string `json:"path,omitempty"`
	// Command is a command to copy that would remove the cause.
	Command string `json:"command,omitempty"`
}

// Warning is a risk of the model that does not block (C-2). Value is canonical
// JSON for the display; values that can be secrets are left out of it, their
// changes still count.
type Warning struct {
	Code    string `json:"code"`
	Level   string `json:"level"`
	Service string `json:"service,omitempty"`
	Key     string `json:"key,omitempty"`
	Line    int    `json:"line,omitempty"`
	Value   string `json:"value"`
	// New reports a warning the last successful deployment did not have.
	New bool `json:"new"`
	// Changes comes with the warning writable_layer only.
	Changes *dockeredit.LayerChanges `json:"changes,omitempty"`
}

// CheckVariable is a variable the file uses.
type CheckVariable struct {
	Name       string `json:"name"`
	Required   bool   `json:"required"`
	HasDefault bool   `json:"hasDefault"`
	Set        bool   `json:"set"`
}

// PlanService is one service of the checked model.
type PlanService struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// PreviousImage is the image ID used instead of Image because the
	// reference means another image by now.
	PreviousImage string `json:"previousImage,omitempty"`
}

// PlanResource is one network or volume of the checked model.
type PlanResource struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	External bool   `json:"external"`
	Exists   bool   `json:"exists"`
	Driver   string `json:"driver"`
}

// CheckPlan is what a deployment would work on.
type CheckPlan struct {
	Services []PlanService  `json:"services"`
	Networks []PlanResource `json:"networks"`
	Volumes  []PlanResource `json:"volumes"`
	// Folders are missing bind sources that would be created as the admin.
	Folders []string `json:"folders"`
	// Orphans are services with containers that the model no longer has.
	Orphans       []string `json:"orphans"`
	ForceRecreate bool     `json:"forceRecreate"`
}

// CheckInput is one file the model was built from.
type CheckInput struct {
	Path             string `json:"path"`
	Missing          bool   `json:"missing"`
	WritableByOthers bool   `json:"writableByOthers"`
}

// CheckBind is one bind mount, with the resolved source.
type CheckBind struct {
	Service  string `json:"service"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly"`
	Exists   bool   `json:"exists"`
}

// Draft describes why the files are a foreign draft (N-1).
type Draft struct {
	Owner   string   `json:"owner"`
	Reasons []string `json:"reasons"`
	// Containers can write to an input file.
	Containers []string `json:"containers"`
}

// TakeoverMount is one mount of a container or a service.
type TakeoverMount struct {
	Type   string `json:"type"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// TakeoverContainer is a foreign container that would be replaced.
type TakeoverContainer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TakeoverSide is the old or the new form of a service.
type TakeoverSide struct {
	Image    string          `json:"image"`
	Mounts   []TakeoverMount `json:"mounts"`
	Networks []string        `json:"networks"`
	Ports    []string        `json:"ports"`
}

// TakeoverService compares one service.
type TakeoverService struct {
	Service  string              `json:"service"`
	Replaced []TakeoverContainer `json:"replaced"`
	NewName  string              `json:"newName"`
	Old      TakeoverSide        `json:"old"`
	New      TakeoverSide        `json:"new"`
}

// Takeover lists what replacing a foreign Compose project changes (spec §10).
type Takeover struct {
	OriginDirs []string          `json:"originDirs"`
	Services   []TakeoverService `json:"services"`
	// Remaining are old services the model lacks; they stay as orphans.
	Remaining []string `json:"remaining"`
	// EmptyVolumes are created anew and empty.
	EmptyVolumes []string `json:"emptyVolumes"`
	// ForeignVolumes exist but were not made by Compose.
	ForeignVolumes []string `json:"foreignVolumes"`
}

// RegistryLogins says which stored registry logins deploying would use, for
// the images of the selected services only. It holds registry names and fixed
// reason codes, nothing of a credential. The lists are never null and sorted.
type RegistryLogins struct {
	Used    []string                    `json:"used"`
	Skipped []registryauth.SkippedLogin `json:"skipped"`
	// StoreUnreadable: the login store could not be read, so both lists are
	// empty although there may be logins for these images.
	StoreUnreadable bool `json:"storeUnreadable"`
}

// CheckResult answers compose.check.
type CheckResult struct {
	Source            string          `json:"source"`
	Revision          string          `json:"revision"`
	VarsRevision      string          `json:"varsRevision"`
	ModelHash         string          `json:"modelHash"`
	Profiles          []string        `json:"profiles"`
	AvailableProfiles []string        `json:"availableProfiles"`
	Pull              string          `json:"pull"`
	WaitSeconds       int             `json:"waitSeconds"`
	Variables         []CheckVariable `json:"variables"`
	// Findings block a deployment until they are resolved.
	Findings []Finding    `json:"findings"`
	Warnings []Warning    `json:"warnings"`
	NeedsAck []string     `json:"needsAck"`
	Plan     CheckPlan    `json:"plan"`
	Inputs   []CheckInput `json:"inputs"`
	Binds    []CheckBind  `json:"binds"`
	Takeover *Takeover    `json:"takeover"`
	Draft    *Draft       `json:"draft"`
	// Selection is null unless the request named services.
	Selection *Selection `json:"selection"`
	// RegistryLogins is informational; only the set of used names is bound to
	// the confirmation.
	RegistryLogins RegistryLogins `json:"registryLogins"`
	// ParentInterfaces are the interfaces a macvlan network can use, filled if
	// a network is missing.
	ParentInterfaces []string  `json:"parentInterfaces"`
	ConfirmNonce     string    `json:"confirmNonce"`
	ExpiresAt        time.Time `json:"expiresAt"`
}
