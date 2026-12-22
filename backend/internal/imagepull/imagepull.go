// Package imagepull implements the helper operation docker.image.pull
// (docs/specs/image-pull.md, part A): loading a missing image from a
// registry of the host policy as a background job with hard size, space
// and time limits.
//
// Only the root helper runs a [Service]. dockpitd uses the exported status
// and audit types to project and audit helper responses. The package never
// passes registry raw text to clients: errors are classified into the
// fixed codes below, raw text only reaches the helper log, sanitised.
package imagepull

import (
	"regexp"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Error codes of the pull operations (spec §5.1, §8). Clients branch on
// them; never change their spelling.
const (
	CodeInvalidInput      = dockeredit.ErrCodeInvalid
	CodePullUnsupported   = "pull_unsupported"
	CodeRegistryInsecure  = "registry_insecure"
	CodePullBusy          = "pull_busy"
	CodeImagePresent      = "image_present"
	CodeInsufficientSpace = "insufficient_space"
	CodeRateLimited       = "rate_limited"
	CodeNotFound          = dockeredit.ErrCodeNotFound
)

// Job codes of a finished pull (spec §6.4, §7).
const (
	CodePulled              = "pulled"
	CodeCancelled           = "cancelled"
	CodeShutdown            = "shutdown"
	CodeImageNotFound       = "image_not_found"
	CodeRegistryRateLimited = "registry_rate_limited"
	CodeRegistryUnreachable = "registry_unreachable"
	CodePlatformUnavailable = "platform_unavailable"
	CodeSizeLimitExceeded   = "size_limit_exceeded"
	CodeTimeout             = "timeout"
	CodeVerifyFailed        = "verify_failed"
	CodePullFailed          = "pull_failed"
	// CodeRegistryAuthFailed: the registry refused the stored credential. It
	// is also the refusal of a pull while the registry is paused (S-12).
	CodeRegistryAuthFailed = registryauth.CodeRegistryAuthFailed
)

// Phases and outcomes of a job (spec §7).
const (
	PhaseStarting    = "starting"
	PhaseDownloading = "downloading"
	PhaseExtracting  = "extracting"
	PhaseVerifying   = "verifying"
	PhaseDone        = "done"

	OutcomePulled    = "pulled"
	OutcomeFailed    = "failed"
	OutcomeCancelled = "cancelled"
)

// KindPull is the kind of every pull job status.
const KindPull = "pull"

// MaxBody bounds the pull request body (spec §5).
const MaxBody = 1 << 10

// Request is the strict pull request body {"ref": "<string>"}.
type Request struct {
	Ref string `json:"ref"`
}

// Messages is the fixed message catalogue of the job status (spec §7). It
// never contains raw registry text.
var Messages = map[string]string{
	CodePulled:              "Image wurde geladen.",
	CodeCancelled:           "Laden abgebrochen. Bereits geladene Teile können Speicher belegen.",
	CodeShutdown:            "Laden abgebrochen, weil der Dockpit-Dienst beendet wurde.",
	CodeImageNotFound:       "Image nicht gefunden oder kein Zugriff. Prüfe Name, Tag und Anmeldung.",
	CodeRegistryRateLimited: "Die Registry begrenzt gerade Downloads. Versuche es später erneut.",
	CodeRegistryUnreachable: "Registry nicht erreichbar. Prüfe die Netzwerkverbindung des Servers.",
	CodePlatformUnavailable: "Für diese Server-Plattform gibt es das Image nicht.",
	CodeSizeLimitExceeded:   "Das Image ist größer als 10 GiB. Laden abgebrochen.",
	CodeInsufficientSpace:   "Zu wenig freier Speicher für Docker. Laden abgebrochen.",
	CodeTimeout:             "Laden dauert zu lange oder stockt. Abgebrochen.",
	CodeVerifyFailed:        "Laden fehlgeschlagen. Details stehen im Helper-Protokoll.",
	CodePullFailed:          "Laden fehlgeschlagen. Details stehen im Helper-Protokoll.",
	CodeRegistryAuthFailed:  "Die Registry hat die gespeicherte Anmeldung abgelehnt. Token ersetzen.",
}

// msgPlatformKept is appended when the pulled image has the wrong platform
// (spec §6.5 step 2).
const msgPlatformKept = " Das geladene Image bleibt gespeichert."

// msgRunning is the message of a running job.
const msgRunning = "Image wird geladen."

// Bytes is the byte progress; Total is the sum known so far and may grow.
type Bytes struct {
	Current int64 `json:"current"`
	Total   int64 `json:"total"`
}

// Layers is the layer progress.
type Layers struct {
	Total  int `json:"total"`
	Done   int `json:"done"`
	Cached int `json:"cached"`
}

// Status is the job status (spec §7).
type Status struct {
	JobID          string    `json:"jobId"`
	Kind           string    `json:"kind"`
	Ref            string    `json:"ref"`
	PinnedByDigest bool      `json:"pinnedByDigest"`
	Phase          string    `json:"phase"`
	Outcome        *string   `json:"outcome"`
	Code           string    `json:"code"`
	Message        string    `json:"message"`
	Bytes          Bytes     `json:"bytes"`
	Layers         Layers    `json:"layers"`
	ImageID        *string   `json:"imageId"`
	RepoDigest     *string   `json:"repoDigest"`
	StartedAt      time.Time `json:"startedAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Started is the response of an accepted (202) or joined (200) pull.
type Started struct {
	JobID          string `json:"jobId"`
	Ref            string `json:"ref"`
	PinnedByDigest bool   `json:"pinnedByDigest"`
}

// Config is the response of docker.image.pull.config.
type Config struct {
	Enabled    bool     `json:"enabled"`
	Registries []string `json:"registries"`
	Reason     string   `json:"reason,omitempty"`
}

// Reasons why pulling is off (Config.Reason).
const (
	ReasonNotConfigured = "registries_not_set"
	ReasonEmpty         = "registries_empty"
	ReasonUnavailable   = "unavailable"
)

var (
	// ReJobID is the form of a job ID: 16 random bytes, base64url.
	ReJobID     = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	reImageID   = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	reCode      = regexp.MustCompile(`^[a-z_]{1,40}$`)
	phases      = map[string]bool{PhaseStarting: true, PhaseDownloading: true, PhaseExtracting: true, PhaseVerifying: true, PhaseDone: true}
	outcomes    = map[string]bool{OutcomePulled: true, OutcomeFailed: true, OutcomeCancelled: true}
	maxMsgBytes = 512
)

// ValidImageID reports whether id is a full image ID sha256:<64 hex>.
func ValidImageID(id string) bool { return reImageID.MatchString(id) }

// Valid reports whether st is a well-formed status for jobID as dockpitd
// may forward it: known phase and outcome, bounded strings in their
// character sets, non-negative counters (spec §8 projection).
func (st *Status) Valid(jobID string) bool {
	switch {
	case st.JobID != jobID || st.Kind != KindPull || !phases[st.Phase]:
		return false
	case st.Outcome != nil && !outcomes[*st.Outcome]:
		return false
	case st.Code != "" && !reCode.MatchString(st.Code):
		return false
	case len(st.Message) > maxMsgBytes || !dockeredit.SafeDockerParam(st.Ref):
		return false
	case st.Bytes.Current < 0 || st.Bytes.Total < 0 || st.Layers.Total < 0 || st.Layers.Done < 0 || st.Layers.Cached < 0:
		return false
	case st.ImageID != nil && !reImageID.MatchString(*st.ImageID):
		return false
	case st.RepoDigest != nil && *st.RepoDigest != "" && !dockeredit.SafeDockerParam(*st.RepoDigest):
		return false
	}
	return true
}

// Audit operations (spec §11).
const (
	OpStart  = "image_pull_start"
	OpEnd    = "image_pull_end"
	OpCancel = "image_pull_cancel"
	OpConfig = "image_pull_config"
	OpStatus = "image_pull_status"
)

// AuditEvent is the structured audit record of a pull operation (spec
// §11). Ref is either the canonical reference or, for rejected input, the
// output of [dockeredit.SanitizeRef]; raw input never appears (IP-11).
// Registry raw text, tokens and bearer values never appear.
type AuditEvent struct {
	Operation      string
	Outcome        string
	User           string
	JobID          string
	Ref            string
	Registry       string
	PinnedByDigest bool
	Tag            string
	Digest         string
	Code           string
	ImageID        string
	RepoDigest     string
	BytesTotal     int64
	Layers         int
	DurationMS     int64
	// Credential: the pull sent the stored credential of Registry (name only).
	Credential bool
}

// Bound sanitises and cuts every string field so the event can be logged
// as is, whatever a caller put in.
func (e *AuditEvent) Bound() {
	for _, f := range []*string{&e.Ref, &e.Registry, &e.Tag, &e.Digest, &e.ImageID, &e.RepoDigest} {
		*f = dockeredit.SanitizeRef(*f)
	}
	for _, f := range []*string{&e.Operation, &e.Outcome, &e.Code} {
		if !reCode.MatchString(*f) {
			*f = dockeredit.SanitizeRef(*f)
		}
		*f = cut(*f, 64)
	}
	e.User = cut(e.User, 64)
	if !ReJobID.MatchString(e.JobID) {
		e.JobID = ""
	}
}

func cut(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
