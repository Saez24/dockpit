package dockeredit

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"time"
)

var reStackJournalFile = regexp.MustCompile(`^stack-[A-Za-z0-9_-]{22}\.json$`)

// StackDiscardPreview identifies the exact draft to which the nonce applies.
type StackDiscardPreview struct {
	Name         string    `json:"name"`
	Revision     string    `json:"revision"`
	Size         int       `json:"size"`
	SavedAt      time.Time `json:"savedAt"`
	SavedBy      string    `json:"savedBy"`
	ConfirmNonce string    `json:"confirmNonce"`
	ExpiresAt    time.Time `json:"expiresAt"`
	// Volumes remain: discard never deletes one (stack-remove spec §8).
	Volumes  []string `json:"volumes"`
	Warnings []string `json:"warnings"`
}

// PreviewStackDiscard checks the draft without taking the jobs.run lock.
func (s *Service) PreviewStackDiscard(ctx context.Context, user, name string, grant [sha256.Size]byte) (*StackDiscardPreview, error) {
	if !s.StackAvailable() {
		return nil, editErr(ErrCodeStackUnavailable, nil)
	}
	meta, size, err := s.previewStackDiscardFiles(name)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	volumes, warnings, err := s.checkStackDiscardResources(ctx, name)
	if err != nil {
		return nil, err
	}
	nonce, expiry, err := s.Nonces.Issue(&Plan{
		Kind: KindStackDiscard, User: user, GrantHash: grant, Name: name,
		ContainerID: name, Revision: meta.DraftRevision,
	}, s.now())
	if err != nil {
		return nil, editErr(ErrCodeTooManyNonces, err)
	}
	return &StackDiscardPreview{
		Name: name, Revision: meta.DraftRevision, Size: size, SavedAt: meta.DraftSavedAt,
		SavedBy: meta.DraftSavedBy, ConfirmNonce: nonce, ExpiresAt: expiry,
		Volumes: volumes, Warnings: warnings,
	}, nil
}

// previewStackDiscardFiles pins the draft for the preview before any
// Docker queries. Confirmation repeats these checks under both locks.
func (s *Service) previewStackDiscardFiles(name string) (*stackMetadata, int, error) {
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := st.open(name)
	if err != nil {
		return nil, 0, stackOpenError(err)
	}
	defer root.Close()
	meta, size, err := s.stackDiscardMetadata(root, name)
	if err != nil {
		return nil, 0, err
	}
	if _, err := stackDiscardTemps(root); err != nil {
		return nil, 0, editErr(ErrCodeStackStorage, err)
	}
	return meta, size, nil
}

// DiscardStack consumes an elevated confirmation, takes the common job
// lock, then rechecks every condition against the exact confirmed draft.
func (s *Service) DiscardStack(ctx context.Context, user, name string, grant [sha256.Size]byte, req *ApplyRequest) (string, error) {
	if !s.StackAvailable() {
		return "", editErr(ErrCodeStackUnavailable, nil)
	}
	if !ValidStackName(name) || req == nil {
		return "", editErr(ErrCodeInvalid, nil)
	}
	plan, err := s.Nonces.Take(req.ConfirmNonce, user, grant, KindStackDiscard, name, s.now())
	if err != nil || req.ConfirmName != name {
		return "", editErr(ErrCodeDenied, nil)
	}
	if !s.jobs.run.TryLock() {
		return plan.Revision, editErr(ErrCodeBusy, nil)
	}
	defer s.jobs.run.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	if ctx.Err() != nil {
		return plan.Revision, editErr(ErrCodeBusy, nil)
	}
	root, err := st.open(name)
	if err != nil {
		return plan.Revision, stackOpenError(err)
	}
	defer root.Close()
	meta, _, err := s.stackDiscardMetadata(root, name)
	if err != nil {
		return plan.Revision, err
	}
	if plan.Revision != meta.DraftRevision {
		return plan.Revision, editErr(ErrCodeStackRevision, nil)
	}
	if _, _, err := s.checkStackDiscardResources(ctx, name); err != nil {
		return plan.Revision, err
	}
	temps, err := stackDiscardTemps(root)
	if err != nil {
		return plan.Revision, editErr(ErrCodeStackStorage, err)
	}
	if ctx.Err() != nil {
		return plan.Revision, editErr(ErrCodeBusy, nil)
	}
	defer s.stackList.invalidate()
	for _, file := range append(temps, stackDraftFile, stackMetadataFile) {
		if err := root.Remove(file); err != nil {
			return plan.Revision, editErr(ErrCodeStackStorage, err)
		}
	}
	if err := (&stateStore{root: root}).syncDir("."); err != nil {
		return plan.Revision, editErr(ErrCodeStackStorage, err)
	}
	if err := st.root.Remove(name); err != nil {
		return plan.Revision, editErr(ErrCodeStackStorage, err)
	}
	delete(st.broken, name)
	if err := (&stateStore{root: st.root}).syncDir("."); err != nil {
		return plan.Revision, editErr(ErrCodeStackStorage, err)
	}
	return plan.Revision, nil
}

// stackDiscardMetadata requires the stack mutex and verifies the draft
// can be discarded from the perspective of local state.
func (s *Service) stackDiscardMetadata(root *os.Root, name string) (*stackMetadata, int, error) {
	hasJournal, anyStackJournal, err := s.store().stackJournalOpen(name)
	if err != nil {
		return nil, 0, editErr(ErrCodeBusy, err)
	}
	if hasJournal {
		return nil, 0, editErr(ErrCodeStackDeployed, nil)
	}
	if anyStackJournal || s.stateBroken() {
		return nil, 0, editErr(ErrCodeBusy, nil)
	}
	for _, file := range []string{stackDeployedFile, stackApplyingFile} {
		if _, err := stackFileInfo(root, file); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return nil, 0, editErr(ErrCodeStackStorage, err)
			}
			return nil, 0, editErr(ErrCodeStackDeployed, nil)
		}
	}
	meta, draft, err := s.stacks.load(root, name)
	s.observeStack(name, err)
	if err != nil {
		return nil, 0, editErr(ErrCodeStackStorage, err)
	}
	if meta.DeployedRevision != "" {
		return nil, 0, editErr(ErrCodeStackDeployed, nil)
	}
	return meta, len(draft), nil
}

// checkStackDiscardResources refuses a discard while a container or network
// carries one of the stack labels. Volumes and an adoption do not block; the
// volumes are returned, with a warning if one of them would block the name
// afterwards (stack-remove spec §8).
func (s *Service) checkStackDiscardResources(ctx context.Context, name string) (volumes, warnings []string, err error) {
	engine, ok := s.Engine.(StackEngine)
	if !ok {
		return nil, nil, editErr(ErrCodeDockerUnavailable, nil)
	}
	volumes, warnings = []string{}, []string{}
	for _, label := range []string{composeProjectLabel, dockpitStackLabel} {
		filter := label + "=" + name
		containers, err := engine.ContainersByLabel(ctx, filter)
		if err != nil {
			return nil, nil, editErr(ErrCodeDockerUnavailable, err)
		}
		networks, err := engine.NetworksByLabel(ctx, filter)
		if err != nil {
			return nil, nil, editErr(ErrCodeDockerUnavailable, err)
		}
		if len(containers) != 0 || len(networks) != 0 {
			return nil, nil, editErr(ErrCodeStackDeployed, nil)
		}
		found, err := engine.VolumesByLabel(ctx, filter)
		if err != nil {
			return nil, nil, editErr(ErrCodeDockerUnavailable, err)
		}
		for _, v := range found {
			if !reVolumeName.MatchString(v.Name) || slices.Contains(volumes, v.Name) {
				continue
			}
			if v.Labels[dockpitStackLabel] != name && len(warnings) == 0 {
				warnings = append(warnings, WarnImportedVolumesBlockName)
			}
			if len(volumes) < maxStackRemoveVolumes {
				volumes = append(volumes, v.Name)
			}
		}
	}
	slices.Sort(volumes)
	return volumes, warnings, nil
}

// stackDiscardTemps checks every entry before the first removal, so an
// unexpected entry cannot leave a partially discarded draft.
func stackDiscardTemps(root *os.Root) ([]string, error) {
	entries, err := stackEntries(root)
	if err != nil {
		return nil, err
	}
	var temps []string
	for _, entry := range entries {
		name := entry.Name()
		if name == stackDraftFile || name == stackMetadataFile {
			continue
		}
		if !reTempFile.MatchString(name) {
			return nil, errors.New("unexpected entry in stack directory")
		}
		if _, err := stackFileInfo(root, name); err != nil {
			return nil, err
		}
		temps = append(temps, name)
	}
	return temps, nil
}

// stackJournalOpen scans the live journal directory without changing it.
// Stack journals are decoded fully (version 3, §11.5); any unrecognizable
// entry counts as busy.
func (st *stateStore) stackJournalOpen(name string) (matching, anyStack bool, err error) {
	root, err := checkedStackRoot(st.root, journalDirName, true)
	if err != nil {
		return false, false, fmt.Errorf("open journal for discard: %w", err)
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return false, false, fmt.Errorf("open journal iterator: %w", err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(maxJournalFiles + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, false, fmt.Errorf("list journal for discard: %w", err)
	}
	if len(entries) > maxJournalFiles {
		return false, false, ErrJournal
	}
	for _, entry := range entries {
		file := entry.Name()
		if reTempFile.MatchString(file) {
			if _, err := stackFileInfo(root, file); err != nil {
				return false, false, ErrJournal
			}
			continue
		}
		data, err := readStackFile(root, file, maxJournalSize)
		if err != nil {
			return false, false, err
		}
		switch {
		case reStackJournalFile.MatchString(file):
			rec, err := ParseStackJournal(data)
			if err != nil || rec.fileName() != file {
				return false, false, ErrJournal
			}
			anyStack = true
			matching = matching || rec.Stack == name
		case reJournalFile.MatchString(file), reCreateJournalFile.MatchString(file):
			if rec, err := ParseJournal(data); err != nil || rec.fileName() != file {
				return false, false, ErrJournal
			}
		default:
			return false, false, ErrJournal
		}
	}
	return matching, anyStack, nil
}
