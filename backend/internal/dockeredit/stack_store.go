package dockeredit

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"regexp"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	stackDirName      = "stacks"
	stackDraftFile    = "compose.yaml"
	stackDeployedFile = "deployed.yaml"
	stackApplyingFile = "applying.yaml"
	stackMetadataFile = "stack.json"
	maxStackCount     = 64
	maxStackServices  = 16
	maxStackMetadata  = 64 << 10
	maxStackYAML      = 256 << 10
)

var (
	reStackName       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	reStackService    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,27}$`)
	reStackImportTemp = regexp.MustCompile(`^\.import-[A-Za-z0-9_-]{22}$`)
	reStackRevision   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

// ValidStackName reports whether name is a supported Compose project name.
func ValidStackName(name string) bool { return reStackName.MatchString(name) && !ReservedName(name) }

type stackMetadata struct {
	Version          int                    `json:"version"`
	Name             string                 `json:"name"`
	CreatedAt        time.Time              `json:"createdAt"`
	CreatedBy        string                 `json:"createdBy"`
	DraftRevision    string                 `json:"draftRevision"`
	DraftSavedAt     time.Time              `json:"draftSavedAt"`
	DraftSavedBy     string                 `json:"draftSavedBy"`
	DeployedRevision string                 `json:"deployedRevision"`
	DeployedAt       *time.Time             `json:"deployedAt"`
	DeployedBy       string                 `json:"deployedBy"`
	LastJobID        string                 `json:"lastJobId"`
	LastOutcome      string                 `json:"lastOutcome"`
	DeployedServices []deployedStackService `json:"deployedServices"`
	DeployedProfiles []string               `json:"deployedProfiles,omitempty"`
	Adopted          *stackAdoption         `json:"adopted,omitempty"`
	// ProjectDirectory belongs to the draft, DeployedProjectDirectory to
	// deployed.yaml (EF-8). Older helpers reject both fields.
	ProjectDirectory         string `json:"projectDirectory,omitempty"`
	DeployedProjectDirectory string `json:"deployedProjectDirectory,omitempty"`
}

type deployedStackService struct {
	Service       string `json:"service"`
	ContainerName string `json:"containerName"`
	ConfigHash    string `json:"configHash"`
	ImageID       string `json:"imageId"`
	Image         string `json:"image"`
}

func stackRevision(raw []byte) string {
	hash := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(hash[:])
}

// validate checks all persisted metadata before it can affect an operation.
func (m *stackMetadata) validate(name string) error {
	invalid := errors.New("invalid stack metadata")
	if m.Version != 1 || m.Name != name || m.CreatedAt.IsZero() || m.DraftSavedAt.IsZero() ||
		!reActor.MatchString(m.CreatedBy) || !reActor.MatchString(m.DraftSavedBy) || !reStackRevision.MatchString(m.DraftRevision) ||
		len(m.DeployedServices) > maxStackServices || !m.Adopted.valid() || !ValidStackProfiles(m.DeployedProfiles) ||
		m.ProjectDirectory != "" && !ValidProjectDirectory(m.ProjectDirectory) ||
		m.DeployedProjectDirectory != "" && (m.DeployedRevision == "" || !ValidProjectDirectory(m.DeployedProjectDirectory)) {
		return invalid
	}
	if m.DeployedRevision == "" {
		if m.DeployedAt != nil || m.DeployedBy != "" || len(m.DeployedServices) != 0 || len(m.DeployedProfiles) != 0 {
			return invalid
		}
	} else if !reStackRevision.MatchString(m.DeployedRevision) || m.DeployedAt == nil || m.DeployedAt.IsZero() ||
		!reActor.MatchString(m.DeployedBy) || len(m.DeployedServices) == 0 {
		return invalid
	}
	switch m.LastOutcome {
	case "":
		if m.LastJobID != "" {
			return invalid
		}
	case OutcomeApplied, OutcomeRolledBack, OutcomeRollbackFailed, OutcomeRemoved, OutcomeRemovePartial, "interrupted", "timeout":
		if !reJobID.MatchString(m.LastJobID) {
			return invalid
		}
	default:
		return invalid
	}
	services := make(map[string]bool, len(m.DeployedServices))
	names := make(map[string]bool, len(m.DeployedServices))
	for _, service := range m.DeployedServices {
		if !reStackService.MatchString(service.Service) || !reName.MatchString(service.ContainerName) || ReservedName(service.ContainerName) ||
			!reHex64.MatchString(service.ConfigHash) || !reImageID.MatchString(service.ImageID) ||
			!ValidImageRef(service.Image) || services[service.Service] || names[service.ContainerName] {
			return invalid
		}
		services[service.Service], names[service.ContainerName] = true, true
	}
	return nil
}

// stackStore owns the stacks root, serializes changes and remembers file
// corruption found by operations that read YAML. List/status never read YAML.
type stackStore struct {
	root     *os.Root
	log      *slog.Logger
	mu       sync.Mutex
	broken   map[string]bool
	reported map[string]bool
}

// openStackStore verifies the fixed stacks root before any use.
func openStackStore(state *stateStore, log *slog.Logger) (*stackStore, error) {
	if err := state.root.Mkdir(stackDirName, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create stack storage: %w", err)
	}
	root, err := checkedStackRoot(state.root, stackDirName, true)
	if err != nil {
		return nil, err
	}
	st := &stackStore{root: root, log: log, broken: make(map[string]bool), reported: make(map[string]bool)}
	if err := st.reconcile(); err != nil {
		_ = root.Close()
		return nil, err
	}
	return st, nil
}

// stackEntryOK checks the same ownership and mode after opening a file or root.
func stackEntryOK(entry fs.FileInfo, directory, exact bool) bool {
	if entry.IsDir() != directory || !directory && !entry.Mode().IsRegular() {
		return false
	}
	uid, gid, ok := StatOwner(entry)
	if !ok || uid != uint32(os.Geteuid()) || entry.Mode().Perm()&0o022 != 0 {
		return false
	}
	if !exact {
		return true
	}
	// The production root helper requires root:root. Unprivileged
	// test runs use their own effective ownership.
	expectedGID := uint32(os.Getegid())
	if uid == 0 {
		expectedGID = 0
	}
	return gid == expectedGID && entry.Mode() == fs.ModeDir|0o700
}

func checkedStackRoot(parent *os.Root, name string, exact bool) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !stackEntryOK(before, true, exact) {
		return nil, errors.New("untrusted stack directory")
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) || !stackEntryOK(after, true, exact) {
		_ = root.Close()
		return nil, errors.New("stack directory changed while opening")
	}
	return root, nil
}

func (st *stackStore) open(name string) (*os.Root, error) {
	if !ValidStackName(name) {
		return nil, errors.New("invalid stack name")
	}
	return checkedStackRoot(st.root, name, false)
}

var errUntrustedStackFile = errors.New("untrusted stack file")

func stackFileInfo(root *os.Root, name string) (fs.FileInfo, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !stackEntryOK(entry, false, false) {
		return nil, fmt.Errorf("%w: %s", errUntrustedStackFile, name)
	}
	return entry, nil
}

// readStackFile uses O_NOFOLLOW and inspects the opened file to avoid
// opening a symlink or consuming a device or FIFO if the entry was changed.
func readStackFile(root *os.Root, name string, limit int64) ([]byte, error) {
	before, err := stackFileInfo(root, name)
	if err != nil {
		return nil, err
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open stack file %s: %w", name, err)
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) || !stackEntryOK(after, false, false) || after.Size() > limit {
		return nil, fmt.Errorf("invalid stack file %s", name)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read stack file %s: %w", name, err)
	}
	if int64(len(data)) > limit || !utf8.Valid(data) {
		return nil, fmt.Errorf("invalid size or encoding for stack file %s", name)
	}
	return data, nil
}

func readStackMetadata(root *os.Root, name string) (*stackMetadata, error) {
	raw, err := readStackFile(root, stackMetadataFile, maxStackMetadata)
	if err != nil {
		return nil, err
	}
	var meta stackMetadata
	if err := decodeStrict(bytes.NewReader(raw), maxStackMetadata, &meta); err != nil {
		// Decoder errors can repeat the contents of a manipulated file.
		return nil, errors.New("invalid stack metadata JSON")
	}
	if err := meta.validate(name); err != nil {
		return nil, err
	}
	return &meta, nil
}

// stackFiles inspects draft/deployed/applying without reading any document.
func stackFiles(root *os.Root, meta *stackMetadata) (applying bool, err error) {
	draft, err := stackFileInfo(root, stackDraftFile)
	if err != nil {
		return false, err
	}
	if draft.Size() > maxStackYAML {
		return false, errors.New("invalid stack draft file size")
	}
	deployed, err := stackFileInfo(root, stackDeployedFile)
	if errors.Is(err, fs.ErrNotExist) {
		if meta.DeployedRevision != "" {
			return false, errors.New("missing deployed stack file")
		}
	} else if err != nil {
		return false, err
	} else if meta.DeployedRevision == "" || deployed.Size() > maxStackYAML {
		return false, errors.New("invalid deployed stack file")
	}
	pending, err := stackFileInfo(root, stackApplyingFile)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if pending.Size() > maxStackYAML {
		return false, errors.New("invalid applying stack file")
	}
	return true, nil
}

var errStackDraftRevision = errors.New("stack draft revision mismatch")

// checkStackRevisions verifies the content of both stored revisions.
func checkStackRevisions(root *os.Root, meta *stackMetadata, draft []byte) error {
	if stackRevision(draft) != meta.DraftRevision {
		return errStackDraftRevision
	}
	if meta.DeployedRevision != "" {
		data, err := readStackFile(root, stackDeployedFile, maxStackYAML)
		if err != nil || stackRevision(data) != meta.DeployedRevision {
			return errors.New("deployed stack revision mismatch")
		}
	}
	return nil
}

func stackEntries(root *os.Root) ([]fs.DirEntry, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("open stack directory for listing: %w", err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("list stack directory: %w", err)
	}
	return entries, nil
}

// reportForeign records a foreign entry once per helper process.
func (st *stackStore) reportForeign(path string) {
	if !st.reported[path] {
		st.reported[path] = true
		st.log.Warn("ignoring foreign stack entry", "entry", path)
	}
}

// reconcile checks revision consistency and removes only regular, owned
// temporary files left by a failed atomic write.
func (st *stackStore) reconcile() error {
	entries, err := stackEntries(st.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if reStackImportTemp.MatchString(name) {
			st.cleanImportTemp(name)
			continue
		}
		if !entry.IsDir() || !ValidStackName(name) {
			st.reportForeign(name)
			continue
		}
		root, err := st.open(name)
		if err != nil {
			st.broken[name] = true
			continue
		}
		st.reconcileStack(root, name)
		_ = root.Close()
	}
	return nil
}

func (st *stackStore) reconcileStack(root *os.Root, name string) {
	entries, err := stackEntries(root)
	if err != nil {
		st.broken[name] = true
		return
	}
	changed := false
	for _, entry := range entries {
		file := entry.Name()
		switch file {
		case stackDraftFile, stackMetadataFile, stackDeployedFile, stackApplyingFile:
			continue
		}
		if !reTempFile.MatchString(file) {
			st.reportForeign(name + "/" + file)
			continue
		}
		if _, err := stackFileInfo(root, file); err != nil {
			st.reportForeign(name + "/" + file)
			continue
		}
		if err := root.Remove(file); err != nil {
			st.log.Warn("stack temp cleanup failed", "stack", name, "error", err)
			continue
		}
		changed = true
	}
	if changed {
		if err := (&stateStore{root: root}).syncDir("."); err != nil {
			st.log.Warn("stack temp cleanup sync failed", "stack", name, "error", err)
		}
	}
	_, _, err = st.load(root, name)
	st.broken[name] = err != nil
}

func (st *stackStore) load(root *os.Root, name string) (*stackMetadata, []byte, error) {
	meta, metaErr := readStackMetadata(root, name)
	draft, draftErr := readStackFile(root, stackDraftFile, maxStackYAML)
	if metaErr != nil || draftErr != nil {
		return meta, draft, errors.Join(metaErr, draftErr)
	}
	if _, err := stackFiles(root, meta); err != nil {
		return meta, draft, err
	}
	return meta, draft, checkStackRevisions(root, meta, draft)
}
