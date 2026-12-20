package dockeredit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Journal of a stack removal (stack-remove spec §6): version 6, stored like
// the other stack journals as stack-<jobId>.json. An older helper cannot
// read it and answers busy.
const (
	journalVersionStackRemove = 6

	// StackPhaseStopping and StackPhaseRemoving are the job phases only a
	// removal has; from removing on nothing can be undone.
	StackPhaseStopping = "stopping"
	StackPhaseRemoving = "removing"

	intentRemoveStop      = "stop"
	intentRemoveContainer = "container_remove"
	intentRemoveNetwork   = "network_remove"
	intentRemoveVolume    = "volume_remove"
)

var (
	stackRemovePhases  = []string{PhasePrepared, StackPhaseStopping, StackPhaseRemoving, StackPhaseCommitting, PhaseCommitted}
	stackRemoveIntents = []string{"", intentRemoveStop, intentRemoveContainer, intentRemoveNetwork, intentRemoveVolume, intentCommit}
)

// stackRemoval holds the objects of a removal journal.
type stackRemoval struct {
	Containers []stackRemoveContainer `json:"containers"`
	Networks   []stackRemoveNetwork   `json:"networks"`
	Volumes    []stackRemoveVolume    `json:"volumes"`
}

// stackRemoveContainer is one container, in stop order.
type stackRemoveContainer struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	WasRunning bool   `json:"wasRunning"`
	Stopped    bool   `json:"stopped"`
	Removed    bool   `json:"removed"`
}

type stackRemoveNetwork struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type stackRemoveVolume struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// stackRemoveRecord is the file form of a version 6 journal. It is decoded
// strictly, so no field of an apply journal is accepted and vice versa.
type stackRemoveRecord struct {
	Version   int       `json:"version"`
	Kind      string    `json:"kind"`
	JobID     string    `json:"jobId"`
	User      string    `json:"user"`
	Stack     string    `json:"stack"`
	PlanHash  string    `json:"planHash"`
	Phase     string    `json:"phase"`
	Intent    string    `json:"intent"`
	StartedAt time.Time `json:"startedAt"`
	DirDev    uint64    `json:"dirDev"`
	DirIno    uint64    `json:"dirIno"`
	stackRemoval
}

// journalVersionOf peeks at the version; the strict decoder of that version
// reads the record afterwards.
func journalVersionOf(data []byte) int {
	var peek struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(data, &peek) != nil {
		return 0
	}
	return peek.Version
}

func parseStackRemoveJournal(data []byte) (*StackJournal, error) {
	var w stackRemoveRecord
	if err := decodeStrict(bytes.NewReader(data), maxJournalSize, &w); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJournal, err)
	}
	r := &StackJournal{
		Version: w.Version, Kind: w.Kind, JobID: w.JobID, User: w.User, Stack: w.Stack, PlanHash: w.PlanHash,
		Phase: w.Phase, Intent: w.Intent, StartedAt: w.StartedAt, DirDev: w.DirDev, DirIno: w.DirIno, Removal: &w.stackRemoval,
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return r, nil
}

// encode returns the file form of r for its version.
func (r *StackJournal) encode() ([]byte, error) {
	if r.Version != journalVersionStackRemove {
		return json.Marshal(r)
	}
	return json.Marshal(stackRemoveRecord{
		Version: r.Version, Kind: r.Kind, JobID: r.JobID, User: r.User, Stack: r.Stack, PlanHash: r.PlanHash,
		Phase: r.Phase, Intent: r.Intent, StartedAt: r.StartedAt, DirDev: r.DirDev, DirIno: r.DirIno, stackRemoval: *r.Removal,
	})
}

// validateRemove checks every field of a version 6 journal.
func (r *StackJournal) validateRemove() error {
	bad := badJournal
	switch {
	case r.Kind != KindStackRemove:
		return bad("kind")
	case !reJobID.MatchString(r.JobID):
		return bad("jobId")
	case !reActor.MatchString(r.User):
		return bad("user")
	case !ValidStackName(r.Stack):
		return bad("stack")
	case !reHex64.MatchString(r.PlanHash):
		return bad("planHash")
	case !slices.Contains(stackRemovePhases, r.Phase):
		return bad("phase")
	case !slices.Contains(stackRemoveIntents, r.Intent):
		return bad("intent")
	case r.StartedAt.IsZero():
		return bad("startedAt")
	case r.DirIno == 0:
		return bad("dirIno")
	case r.Removal == nil:
		return bad("containers")
	case len(r.Removal.Containers) > maxStackRemoveContainers:
		return bad("containers")
	case len(r.Removal.Networks) > maxStackRemoveNetworks:
		return bad("networks")
	case len(r.Removal.Volumes) > maxStackRemoveVolumes:
		return bad("volumes")
	}
	seen := map[string]bool{}
	for _, c := range r.Removal.Containers {
		if !reHex64.MatchString(c.ID) || !reContainerName.MatchString(c.Name) || seen[c.ID] {
			return bad("containers")
		}
		seen[c.ID] = true
	}
	for _, n := range r.Removal.Networks {
		if !reHex64.MatchString(n.ID) || !reNetworkName.MatchString(n.Name) || seen["n:"+n.Name] {
			return bad("networks")
		}
		seen["n:"+n.Name] = true
	}
	for _, v := range r.Removal.Volumes {
		if !reVolumeName.MatchString(v.Name) || !reHex64.MatchString(v.Fingerprint) || seen["v:"+v.Name] {
			return bad("volumes")
		}
		seen["v:"+v.Name] = true
	}
	return nil
}
