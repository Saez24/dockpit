package dockeredit

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Journal phases (spec §3.4, §6.2). They are the status phases as well.
const (
	PhasePrepared        = "prepared"
	PhaseRestartDisabled = "old_restart_disabled"
	PhaseOldStopped      = "old_stopped"
	PhaseOldRenamed      = "old_renamed"
	PhaseNewCreated      = "new_created"
	PhaseNewStarted      = "new_started"
	PhaseVerified        = "verified"
	PhaseCommitted       = "committed"
	PhaseRollingBack     = "rolling_back"
)

// Journal intents: the Docker call that is about to happen (spec §6.2 B4).
const (
	intentRestart  = "disable_restart"
	intentStop     = "stop_old"
	intentRename   = "rename_old"
	intentCreate   = "create_new"
	intentStart    = "start_new"
	intentVerify   = "verify_new"
	intentCommit   = "commit"
	intentRollback = "rollback"
	// intentRetag moves the tag of an update job (container-update spec
	// §8.2, step 3a).
	intentRetag = "retag"
)

// Job outcomes (spec §3.4).
const (
	OutcomeApplied        = "applied"
	OutcomeRolledBack     = "rolled_back"
	OutcomeRollbackFailed = "rollback_failed"
)

var (
	journalPhases  = []string{PhasePrepared, PhaseRestartDisabled, PhaseOldStopped, PhaseOldRenamed, PhaseNewCreated, PhaseNewStarted, PhaseVerified, PhaseCommitted, PhaseRollingBack}
	journalIntents = []string{"", intentRestart, intentStop, intentRename, intentCreate, intentStart, intentVerify, intentCommit, intentRollback}
	// updateIntents are those of an update journal.
	updateIntents = append(slices.Clone(journalIntents), intentRetag)
	// createPhases and createIntents are the only ones a create journal
	// may carry (container-create spec §5.2).
	createPhases  = []string{PhasePrepared, PhaseNewCreated, PhaseNewStarted, PhaseVerified, PhaseCommitted, PhaseRollingBack}
	createIntents = []string{"", intentCreate, intentStart, intentVerify, intentCommit, intentRollback}
)

// State file limits.
const (
	journalVersion = 1 // edit: no kind (M-2)
	// journalVersionCreate is written by create only, always with
	// kind="create" (M-2).
	journalVersionCreate = 2
	// journalVersionUpdate is written by container updates only, always with
	// kind="update" (container-update spec §8.5). Version 3 is the stack
	// journal.
	journalVersionUpdate = 4
	maxJournalSize       = 64 << 10
	maxJournalFiles      = 64
	backupsVersion       = 1
	maxBackupsSize       = 1 << 20
	maxBackups           = 1024
	journalDirName       = "edit-journal"
	backupsFileName      = "backups.json"
	maxStopTimeout       = 300
)

var (
	reJournalFile       = regexp.MustCompile(`^[a-f0-9]{64}\.json$`)
	reCreateJournalFile = regexp.MustCompile(`^create-[A-Za-z0-9_-]{22}\.json$`)
	reUpdateJournalFile = regexp.MustCompile(`^update-[A-Za-z0-9_-]{22}\.json$`)
	reTempFile          = regexp.MustCompile(`^\.tmp-[a-f0-9]{16}$`)
	// reActor is an authenticated Unix user name (or "system").
	reActor = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31}\$?$`)
)

// ErrJournal reports an unusable journal or backup list (fail closed).
var ErrJournal = errors.New("invalid edit state file")

// JournalRecord is one open replacement job on disk (spec §6.3). It holds
// IDs, names and hashes only — never env or label values, tokens or
// grant hashes.
//
// Edit writes version 1 without kind under <oldId>.json. Create writes
// version 2 with kind="create", name and start under create-<jobId>.json;
// all old* fields, backupName, stopTimeout and keepBackup stay zero then
// (container-create spec §5.2, M-1, M-2).
//
// Update writes version 4 with kind="update" under update-<jobId>.json: the
// fields of an edit record plus the tag it moves (container-update spec
// §8.5).
type JournalRecord struct {
	Version          int                 `json:"version"`
	Kind             string              `json:"kind,omitempty"`
	Name             string              `json:"name,omitempty"`
	Start            bool                `json:"start,omitempty"`
	JobID            string              `json:"jobId"`
	User             string              `json:"user"`
	Phase            string              `json:"phase"`
	Intent           string              `json:"intent"`
	Outcome          string              `json:"outcome"` // "" or rollback_failed
	OldID            string              `json:"oldId"`
	OldName          string              `json:"oldName"`
	BackupName       string              `json:"backupName"`
	OldWasRunning    bool                `json:"oldWasRunning"`
	OldRestartPolicy DockerRestartPolicy `json:"oldRestartPolicy"`
	StopTimeout      int                 `json:"stopTimeout"`
	NewID            string              `json:"newId"`
	ImageID          string              `json:"imageId"`
	NetworkIDs       map[string]string   `json:"networkIds"`
	PlanHash         string              `json:"planHash"`
	KeepBackup       bool                `json:"keepBackup"`
	StartedAt        time.Time           `json:"startedAt"`
	// TagRef is the canonical repo:tag an update moves from TagOldID to
	// TagNewID (= ImageID). TagWriteAttempted is set, and synced, before the
	// first tag call and never reset (CU-8).
	TagRef            string `json:"tagRef,omitempty"`
	TagOldID          string `json:"tagOldId,omitempty"`
	TagNewID          string `json:"tagNewId,omitempty"`
	TagWriteAttempted bool   `json:"tagWriteAttempted,omitempty"`
}

func badJournal(f string) error { return fmt.Errorf("%w: journal field %s", ErrJournal, f) }

// validate checks every field against its whitelist; which one depends on
// the version (M-2).
func (r *JournalRecord) validate() error {
	if r.Version != journalVersionUpdate && (r.TagRef != "" || r.TagOldID != "" || r.TagNewID != "" || r.TagWriteAttempted) {
		return badJournal("tag fields")
	}
	switch r.Version {
	case journalVersion:
		return r.validateEdit()
	case journalVersionUpdate:
		return r.validateUpdate()
	case journalVersionCreate:
		return r.validateCreate()
	}
	return badJournal("version")
}

// validateCreate checks a version 2 record: kind="create", the create
// fields valid, every edit-only field zero.
func (r *JournalRecord) validateCreate() error {
	bad := badJournal
	switch {
	case r.Kind != KindCreate:
		return bad("kind")
	case !reJobID.MatchString(r.JobID):
		return bad("jobId")
	case !reActor.MatchString(r.User):
		return bad("user")
	case !slices.Contains(createPhases, r.Phase):
		return bad("phase")
	case !slices.Contains(createIntents, r.Intent):
		return bad("intent")
	case r.Outcome != "" && r.Outcome != OutcomeRollbackFailed:
		return bad("outcome")
	case !reName.MatchString(r.Name) || ReservedName(r.Name):
		return bad("name")
	case r.OldID != "", r.OldName != "", r.BackupName != "", r.OldWasRunning,
		r.OldRestartPolicy != (DockerRestartPolicy{}), r.StopTimeout != 0, r.KeepBackup:
		return bad("old fields")
	case r.NewID != "" && !reHex64.MatchString(r.NewID):
		return bad("newId")
	}
	return r.validateCommon()
}

// validateEdit checks a version 1 record of an edit job (no kind).
func (r *JournalRecord) validateEdit() error {
	if r.Kind != "" {
		return badJournal("kind")
	}
	return r.validateReplace(journalIntents)
}

// validateUpdate checks a version 4 record: an edit record with the tag
// fields. The phases before the tag step cannot have tried it and the phases
// after create must have.
func (r *JournalRecord) validateUpdate() error {
	bad := badJournal
	if r.Kind != KindUpdate {
		return bad("kind")
	}
	if _, ok := parseTagRef(r.TagRef); !ok {
		return bad("tagRef")
	}
	switch {
	case !reImageID.MatchString(r.TagOldID):
		return bad("tagOldId")
	case r.TagNewID != r.ImageID:
		return bad("tagNewId")
	case r.TagWriteAttempted && slices.Contains([]string{PhasePrepared, PhaseRestartDisabled, PhaseOldStopped}, r.Phase),
		!r.TagWriteAttempted && slices.Contains([]string{PhaseNewCreated, PhaseNewStarted, PhaseVerified, PhaseCommitted}, r.Phase):
		return bad("tagWriteAttempted")
	case r.Intent == intentRetag && r.Phase != PhaseOldRenamed:
		return bad("intent")
	}
	return r.validateReplace(updateIntents)
}

// validateReplace checks what edit and update records share: one container
// replaced by another.
func (r *JournalRecord) validateReplace(intents []string) error {
	bad := badJournal
	switch {
	case r.Name != "" || r.Start:
		return bad("kind")
	case !reJobID.MatchString(r.JobID):
		return bad("jobId")
	case !reActor.MatchString(r.User):
		return bad("user")
	case !slices.Contains(journalPhases, r.Phase):
		return bad("phase")
	case !slices.Contains(intents, r.Intent):
		return bad("intent")
	case r.Outcome != "" && r.Outcome != OutcomeRollbackFailed:
		return bad("outcome")
	case !reHex64.MatchString(r.OldID):
		return bad("oldId")
	case !reName.MatchString(r.OldName) || ReservedName(r.OldName):
		return bad("oldName")
	case !strings.HasPrefix(r.BackupName, r.OldName+"-dockpit-bak-") || len(r.BackupName) != len(r.OldName)+len("-dockpit-bak-")+8 ||
		!reBackupName.MatchString(r.BackupName):
		return bad("backupName")
	case !validRestart(r.OldRestartPolicy):
		return bad("oldRestartPolicy")
	case r.StopTimeout < 0 || r.StopTimeout > maxStopTimeout:
		return bad("stopTimeout")
	case r.NewID != "" && (!reHex64.MatchString(r.NewID) || r.NewID == r.OldID):
		return bad("newId")
	}
	return r.validateCommon()
}

// validateCommon checks the fields edit and create records share.
func (r *JournalRecord) validateCommon() error {
	bad := badJournal
	switch {
	case !reImageID.MatchString(r.ImageID):
		return bad("imageId")
	case len(r.NetworkIDs) > maxNetworks:
		return bad("networkIds")
	case !reHex64.MatchString(r.PlanHash):
		return bad("planHash")
	case r.StartedAt.IsZero():
		return bad("startedAt")
	}
	for k, v := range r.NetworkIDs {
		if !reNetworkName.MatchString(k) || !reHex64.MatchString(v) {
			return bad("networkIds")
		}
	}
	return nil
}

// ParseJournal decodes and validates one journal file strictly (size
// limit, unknown fields, duplicate keys, invalid UTF-8).
func ParseJournal(data []byte) (*JournalRecord, error) {
	var r JournalRecord
	if err := decodeStrict(bytes.NewReader(data), maxJournalSize, &r); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJournal, err)
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return &r, nil
}

// BackupEntry is one kept old container in backups.json (spec §6.4).
type BackupEntry struct {
	BackupID     string    `json:"backupId"`
	BackupName   string    `json:"backupName"`
	OriginalName string    `json:"originalName"`
	JobID        string    `json:"jobId"`
	NewID        string    `json:"newId"`
	CommittedAt  time.Time `json:"committedAt"`
	KeepUntil    time.Time `json:"keepUntil"`
	User         string    `json:"user"`
	Failures     int       `json:"failures"`
	LastReport   time.Time `json:"lastReport"`
}

type backupFile struct {
	Version int           `json:"version"`
	Backups []BackupEntry `json:"backups"`
}

func (b *BackupEntry) validate() error {
	switch {
	case !reHex64.MatchString(b.BackupID), !reHex64.MatchString(b.NewID), b.BackupID == b.NewID,
		!reName.MatchString(b.OriginalName), ReservedName(b.OriginalName),
		!strings.HasPrefix(b.BackupName, b.OriginalName+"-dockpit-bak-"), !reBackupName.MatchString(b.BackupName),
		len(b.BackupName) != len(b.OriginalName)+len("-dockpit-bak-")+8,
		!reJobID.MatchString(b.JobID), !reActor.MatchString(b.User),
		b.CommittedAt.IsZero(), b.KeepUntil.IsZero(), b.Failures < 0:
		return fmt.Errorf("%w: backup entry", ErrJournal)
	}
	return nil
}

// ParseBackups decodes and validates backups.json strictly.
func ParseBackups(data []byte) ([]BackupEntry, error) {
	var f backupFile
	if err := decodeStrict(bytes.NewReader(data), maxBackupsSize, &f); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJournal, err)
	}
	if f.Version != backupsVersion || len(f.Backups) > maxBackups {
		return nil, fmt.Errorf("%w: backup list header", ErrJournal)
	}
	seen := map[string]bool{}
	for i := range f.Backups {
		if err := f.Backups[i].validate(); err != nil {
			return nil, err
		}
		if seen[f.Backups[i].BackupID] {
			return nil, fmt.Errorf("%w: duplicate backup entry", ErrJournal)
		}
		seen[f.Backups[i].BackupID] = true
	}
	return f.Backups, nil
}

// stateStore owns the helper state directory (spec §6.3, §9.6). Every
// access goes through an os.Root; files are 0600, directories 0700, and
// every write is atomic (temp file, fsync, rename, fsync of the directory).
// It is not safe for concurrent use; the job lock serialises writers.
type stateStore struct {
	root *os.Root
}

// openState opens dir (created 0700 if missing). dir and its journal
// subdirectory must be real directories owned by the effective user without
// group or other access.
func openState(dir string, owner OwnerFunc) (*stateStore, error) {
	if owner == nil {
		owner = StatOwner
	}
	if !strings.HasPrefix(dir, "/") {
		return nil, fmt.Errorf("%w: state dir must be absolute", ErrJournal)
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat state dir: %w", err)
	}
	if err := checkStateDir(fi, owner); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open state dir: %w", err)
	}
	if err := root.Mkdir(journalDirName, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		root.Close()
		return nil, fmt.Errorf("create journal dir: %w", err)
	}
	fi, err = root.Lstat(journalDirName)
	if err == nil {
		err = checkStateDir(fi, owner)
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return &stateStore{root: root}, nil
}

func checkStateDir(fi fs.FileInfo, owner OwnerFunc) error {
	if !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s is not a directory", ErrJournal, fi.Name())
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%w: %s accessible by group or others", ErrJournal, fi.Name())
	}
	uid, _, ok := owner(fi)
	if !ok || int(uid) != os.Geteuid() {
		return fmt.Errorf("%w: %s has a foreign owner", ErrJournal, fi.Name())
	}
	return nil
}

func (st *stateStore) close() error { return st.root.Close() }

// writeAtomic replaces dir/name with data.
func (st *stateStore) writeAtomic(dir, name string, data []byte) error {
	var rnd [8]byte
	rand.Read(rnd[:]) // never fails (crypto/rand, Go 1.24+)
	tmp := dir + "/.tmp-" + hex.EncodeToString(rnd[:])
	f, err := st.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	cleanup := func(err error) error {
		f.Close()
		if rmErr := st.root.Remove(tmp); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return errors.Join(err, rmErr)
		}
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		return cleanup(fmt.Errorf("chmod temp state file: %w", err))
	}
	if _, err := f.Write(data); err != nil {
		return cleanup(fmt.Errorf("write temp state file: %w", err))
	}
	if err := f.Sync(); err != nil {
		return cleanup(fmt.Errorf("sync temp state file: %w", err))
	}
	if err := f.Close(); err != nil {
		return cleanup(fmt.Errorf("close temp state file: %w", err))
	}
	if err := st.root.Rename(tmp, dir+"/"+name); err != nil {
		return cleanup(fmt.Errorf("rename state file: %w", err))
	}
	return st.syncDir(dir)
}

func (st *stateStore) syncDir(dir string) error {
	d, err := st.root.Open(dir)
	if err != nil {
		return fmt.Errorf("open state dir for sync: %w", err)
	}
	defer d.Close() // read-only handle
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync state dir: %w", err)
	}
	return nil
}

// readFile reads a regular file of at most limit bytes. The final
// component is opened with O_NOFOLLOW and checked on the open handle
// (H-2), so there is no window between check and open. A missing file
// returns fs.ErrNotExist.
func (st *stateStore) readFile(name string, limit int64) ([]byte, error) {
	f, err := st.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: open %s: %w", ErrJournal, name, err)
	}
	defer f.Close() // read-only
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", name, err)
	}
	if !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil, fmt.Errorf("%w: %s is not a regular file within limits", ErrJournal, name)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s too large", ErrJournal, name)
	}
	return data, nil
}

// fileName is the only file name rec may be stored under (M-1):
// <oldId>.json for edit (version 1), create-<jobId>.json for create
// (version 2). It is "" for a record of an unknown version.
func (r *JournalRecord) fileName() string {
	switch {
	case r.Version == journalVersion && r.Kind == "" && reHex64.MatchString(r.OldID):
		return r.OldID + ".json"
	case r.Version == journalVersionCreate && r.Kind == KindCreate && reJobID.MatchString(r.JobID):
		return "create-" + r.JobID + ".json"
	case r.Version == journalVersionUpdate && r.Kind == KindUpdate && reJobID.MatchString(r.JobID):
		return "update-" + r.JobID + ".json"
	}
	return ""
}

// putJournal writes rec atomically to edit-journal/<oldId>.json (edit) or
// edit-journal/create-<jobId>.json (create) or update-<jobId>.json (update).
func (st *stateStore) putJournal(rec *JournalRecord) error {
	if err := rec.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode journal: %w", err)
	}
	return st.writeAtomic(journalDirName, rec.fileName(), data)
}

// dropJournal removes the journal file of rec; a missing file is no error.
func (st *stateStore) dropJournal(rec *JournalRecord) error {
	name := rec.fileName()
	if !journalFileName(name) {
		return fmt.Errorf("%w: journal id", ErrJournal)
	}
	if err := st.root.Remove(journalDirName + "/" + name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove journal: %w", err)
	}
	return st.syncDir(journalDirName)
}

// journalFileName reports whether name is the file name of an edit, create
// or update journal.
func journalFileName(name string) bool {
	return reJournalFile.MatchString(name) || reCreateJournalFile.MatchString(name) || reUpdateJournalFile.MatchString(name)
}

// journals returns all open journal records. Left-over temp files are
// removed. Any other unexpected or invalid file makes the whole read fail,
// so no new job starts until an admin looked at it (fail closed).
func (st *stateStore) journals() ([]*JournalRecord, error) {
	recs, _, err := st.allJournals()
	return recs, err
}

// allJournals is journals plus the version 3 stack journals
// (stack-<jobId>.json, stack spec §11.5). Every cross combination of file
// name and content fails the whole read like M-1.
func (st *stateStore) allJournals() ([]*JournalRecord, []*StackJournal, error) {
	var stacks []*StackJournal
	d, err := st.root.Open(journalDirName)
	if err != nil {
		return nil, nil, fmt.Errorf("open journal dir: %w", err)
	}
	ents, err := d.ReadDir(maxJournalFiles + 1)
	d.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("read journal dir: %w", err)
	}
	if len(ents) > maxJournalFiles {
		return nil, nil, fmt.Errorf("%w: too many journal files", ErrJournal)
	}
	var out []*JournalRecord
	for _, e := range ents {
		name := e.Name()
		if reTempFile.MatchString(name) {
			if err := st.root.Remove(journalDirName + "/" + name); err != nil {
				return nil, nil, fmt.Errorf("remove temp journal: %w", err)
			}
			continue
		}
		if reStackJournalFile.MatchString(name) {
			data, err := st.readFile(journalDirName+"/"+name, maxJournalSize)
			if err != nil {
				return nil, nil, err
			}
			rec, err := ParseStackJournal(data)
			if err != nil {
				return nil, nil, fmt.Errorf("journal %s: %w", name, err)
			}
			if rec.fileName() != name {
				return nil, nil, fmt.Errorf("%w: journal %s names another job", ErrJournal, name)
			}
			stacks = append(stacks, rec)
			continue
		}
		if !journalFileName(name) {
			return nil, nil, fmt.Errorf("%w: unexpected file %q in journal dir", ErrJournal, name)
		}
		data, err := st.readFile(journalDirName+"/"+name, maxJournalSize)
		if err != nil {
			return nil, nil, err
		}
		rec, err := ParseJournal(data)
		if err != nil {
			return nil, nil, fmt.Errorf("journal %s: %w", name, err)
		}
		// M-1: file name and content must belong together; every cross
		// combination (v2 under a hex name, v1 under create-*, another
		// oldId or jobId) is an invalid entry.
		if rec.fileName() != name {
			return nil, nil, fmt.Errorf("%w: journal %s names another job", ErrJournal, name)
		}
		out = append(out, rec)
	}
	return out, stacks, nil
}

// backups loads the backup list; a missing file is an empty list.
func (st *stateStore) backups() ([]BackupEntry, error) {
	data, err := st.readFile(backupsFileName, maxBackupsSize)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseBackups(data)
}

// putBackups writes the backup list atomically.
func (st *stateStore) putBackups(list []BackupEntry) error {
	if len(list) > maxBackups {
		return fmt.Errorf("%w: backup list full", ErrJournal)
	}
	for i := range list {
		if err := list[i].validate(); err != nil {
			return err
		}
	}
	if list == nil {
		list = []BackupEntry{}
	}
	data, err := json.Marshal(backupFile{Version: backupsVersion, Backups: list})
	if err != nil {
		return fmt.Errorf("encode backups: %w", err)
	}
	return st.writeAtomic(".", backupsFileName, data)
}
