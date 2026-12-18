package secretfolder

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The journal of changes (spec §7.5): the plan of the running apply in the
// pending file, and what could not be rolled back in the interrupted file.
const (
	pendingName     = "secret-folder-pending.json"
	interruptedName = "secret-folder-interrupted.json"
	journalVersion  = 1
)

// Limits of the journal. A record is one plan, or all plans of one key in the
// interrupted file.
const (
	maxRecordSize      = 128 << 10
	maxInterruptedSize = 8 << 20 // 16 × 4 × maxRecordSize
	maxRecordsPerUID   = 4
)

var (
	// errPendingExists: a pending file is never overwritten.
	errPendingExists = errors.New("a pending file exists")
	// errJournalRejected: a journal file is invalid, so changes are off and
	// the file is left as it is.
	errJournalRejected = errors.New("secret folder journal rejected")
)

// pendingRecord is the content of the pending file: the plan of one apply,
// stored before its first change.
type pendingRecord struct {
	Version int             `json:"version"`
	User    string          `json:"user"`
	UID     uint32          `json:"uid"`
	Path    string          `json:"path"`
	Time    time.Time       `json:"time"`
	Changes []plannedChange `json:"changes"`
}

// plan is the worker plan of the record, to run or to roll back.
func (r pendingRecord) plan(rollback bool) workerPlan {
	return workerPlan{User: r.User, UID: r.UID, Path: r.Path, Rollback: rollback,
		Changes: slices.Clone(r.Changes)}
}

// journalChange is one object of an interrupted record with the time of the
// apply that first recorded it.
type journalChange struct {
	plannedChange
	Time time.Time `json:"time"`
}

// interruptedRecord holds the old state of the objects of one folder that an
// apply may have changed. Its key is User, UID and Path.
type interruptedRecord struct {
	User    string          `json:"user"`
	UID     uint32          `json:"uid"`
	Path    string          `json:"path"`
	Changes []journalChange `json:"changes"`
}

// is reports whether the record has the key.
func (r interruptedRecord) is(user string, uid uint32, path string) bool {
	return r.User == user && r.UID == uid && r.Path == path
}

// since is the time of the oldest object.
func (r interruptedRecord) since() time.Time {
	var out time.Time
	for _, ch := range r.Changes {
		if out.IsZero() || ch.Time.Before(out) {
			out = ch.Time
		}
	}
	return out
}

func (r interruptedRecord) clone() interruptedRecord {
	r.Changes = slices.Clone(r.Changes)
	return r
}

type interruptedFile struct {
	Version int                 `json:"version"`
	Records []interruptedRecord `json:"records"`
}

// journal owns the pending and the interrupted file. It is safe for concurrent
// use. It keeps both contents in memory and never modifies a record, only
// replaces it.
//
// The caller decides when a run is over: [journal.transfer] and
// [journal.discardPending] may only be called once the unit is proven inactive
// and no run works on the pending plan.
type journal struct {
	dir string
	// sync replaces the directory fsync (tests; nil: [syncDir]).
	sync func(dir string) error

	// pendingErr and interruptedErr say why a file was rejected. They are set
	// by openJournal only; a rejected file is never written or removed.
	pendingErr, interruptedErr error

	mu      sync.Mutex
	pending *pendingRecord
	records []interruptedRecord
}

// openJournal reads both files, checked like the store, strictly decoded and
// fully validated. A missing file is empty. A rejected file is reported by the
// fields pendingErr and interruptedErr and only switches changes off.
func openJournal(dir string, owner dockeredit.OwnerFunc) *journal {
	j := &journal{dir: dir}
	j.pendingErr = readJournal(dir, pendingName, owner, func(r io.Reader) error {
		rec, err := decodePending(r)
		if err == nil {
			j.pending = &rec
		}
		return err
	})
	j.interruptedErr = readJournal(dir, interruptedName, owner, func(r io.Reader) (err error) {
		j.records, err = decodeInterrupted(r)
		return err
	})
	return j
}

func readJournal(dir, name string, owner dockeredit.OwnerFunc, decode func(io.Reader) error) error {
	f, err := openState(dir, name, owner)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer f.Close() // read-only
	if err := decode(f); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// changesAllowed reports whether both files were accepted (spec §7.5).
func (j *journal) changesAllowed() bool { return j.pendingErr == nil && j.interruptedErr == nil }

func decodePending(r io.Reader) (pendingRecord, error) {
	var rec pendingRecord
	if err := dockeredit.DecodeStrict(r, maxRecordSize, &rec); err != nil {
		return pendingRecord{}, fmt.Errorf("decode: %w", err)
	}
	if err := rec.validate(); err != nil {
		return pendingRecord{}, err
	}
	return rec, nil
}

// validate reports whether the record is a plan the worker accepts, also to
// roll it back.
func (r pendingRecord) validate() error {
	if r.Version != journalVersion {
		return errors.New("unknown version")
	}
	if r.Time.IsZero() {
		return errors.New("no time")
	}
	p := r.plan(false)
	if err := p.validate(); err != nil {
		return err
	}
	if encodedLen(p) > maxPlanBytes {
		return errors.New("plan too large")
	}
	return nil
}

func decodeInterrupted(r io.Reader) ([]interruptedRecord, error) {
	var file interruptedFile
	if err := dockeredit.DecodeStrict(r, maxInterruptedSize, &file); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if file.Version != journalVersion {
		return nil, errors.New("unknown version")
	}
	if err := validateRecords(file.Records); err != nil {
		return nil, err
	}
	return file.Records, nil
}

// validateRecords checks the records of the interrupted file, when read and
// before every write, so that whatever is written loads again.
func validateRecords(records []interruptedRecord) error {
	type key struct {
		user string
		uid  uint32
		path string
	}
	keys := make(map[key]bool, len(records))
	perUID := map[uint32]int{}
	for i, r := range records {
		if err := r.validate(); err != nil {
			return fmt.Errorf("record %d: %w", i, err)
		}
		k := key{r.User, r.UID, r.Path}
		if keys[k] {
			return fmt.Errorf("record %d: key twice", i)
		}
		keys[k] = true
		if perUID[r.UID]++; perUID[r.UID] > maxRecordsPerUID {
			return fmt.Errorf("record %d: %w", i, errLimit)
		}
	}
	return nil
}

// validate checks a record. Its changes need not form one plan: each one is
// checked on its own, with the special bit rules of [validChange].
func (r interruptedRecord) validate() error {
	switch {
	case !dockeredit.ValidSecretOwnerName(r.User):
		return errors.New("invalid user")
	case r.UID < minUID || r.UID > maxUID:
		return errors.New("invalid uid")
	case !ValidPath(r.Path):
		return errors.New("invalid path")
	case len(r.Changes) == 0:
		return errors.New("no changes")
	case len(r.Changes) > maxChanges:
		return errLimit
	}
	seen := make(map[string]bool, len(r.Changes))
	for i, ch := range r.Changes {
		if err := validChange(r.Path, ch.plannedChange); err != nil {
			return fmt.Errorf("change %d: %w", i, err)
		}
		if seen[string(ch.Name)] || ch.Time.IsZero() {
			return fmt.Errorf("change %d: object twice or no time", i)
		}
		seen[string(ch.Name)] = true
	}
	if encodedLen(r) > maxRecordSize {
		return errLimit
	}
	return nil
}

// merged returns the records with the pending plan p added, and the encoded
// file (spec §7.5). An object that is already recorded stays completely as it
// is: it has the oldest state. The inputs are not modified. [errLimit] means
// that p does not fit.
func merged(records []interruptedRecord, p pendingRecord) (next []interruptedRecord, data []byte, rec interruptedRecord, err error) {
	rec = interruptedRecord{User: p.User, UID: p.UID, Path: p.Path}
	i := slices.IndexFunc(records, func(r interruptedRecord) bool { return r.is(p.User, p.UID, p.Path) })
	if i >= 0 {
		rec = records[i].clone()
	}
	known := make(map[string]bool, len(rec.Changes))
	for _, ch := range rec.Changes {
		known[string(ch.Name)] = true
	}
	for _, ch := range p.Changes {
		if !known[string(ch.Name)] {
			rec.Changes = append(rec.Changes, journalChange{ch, p.Time})
		}
	}
	next = slices.Clone(records)
	if i >= 0 {
		next[i] = rec
	} else {
		next = append(next, rec)
	}
	if err := validateRecords(next); err != nil {
		return nil, nil, rec, err
	}
	data, err = json.Marshal(interruptedFile{Version: journalVersion, Records: next})
	if err != nil {
		return nil, nil, rec, fmt.Errorf("encode: %w", err)
	}
	if len(data) > maxInterruptedSize {
		return nil, nil, rec, errLimit
	}
	return next, data, rec, nil
}

func newPending(p workerPlan, now time.Time) pendingRecord {
	return pendingRecord{Version: journalVersion, User: p.User, UID: p.UID, Path: p.Path,
		Time: now.UTC().Truncate(time.Second), Changes: slices.Clone(p.Changes)}
}

// room reports whether a new apply of plan p may start (spec §7.4 step 1):
// [errJournalRejected], [errPendingExists], [errLimit] if p would not fit into
// the interrupted file after an abort, or nil.
func (j *journal) room(p workerPlan, now time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.roomLocked(newPending(p, now))
}

func (j *journal) roomLocked(rec pendingRecord) error {
	switch {
	case !j.changesAllowed():
		return errJournalRejected
	case j.pending != nil:
		return errPendingExists
	}
	if err := rec.validate(); err != nil {
		return fmt.Errorf("pending plan: %w", err)
	}
	_, _, _, err := merged(j.records, rec)
	return err
}

// writePending stores plan p before its first change, after the checks of
// [journal.room]. After any error no plan may be sent: nothing is pending,
// also after [errNotDurable], unless the file could not be removed again.
func (j *journal) writePending(p workerPlan, now time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	rec := newPending(p, now)
	if err := j.roomLocked(rec); err != nil {
		return err
	}
	// Never replace a file, also one this process does not know.
	if _, err := os.Lstat(filepath.Join(j.dir, pendingName)); err == nil {
		return errPendingExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stat pending file: %w", err)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode pending file: %w", err)
	}
	if len(data) > maxRecordSize {
		return errLimit
	}
	err = replaceState(j.dir, pendingName, data, j.sync)
	if errors.Is(err, errNotDurable) {
		if rerr := removeState(j.dir, pendingName, j.sync); rerr != nil && !errors.Is(rerr, errNotDurable) {
			j.pending = &rec
			return errors.Join(err, rerr)
		}
		return err
	}
	if err != nil {
		return err
	}
	j.pending = &rec
	return nil
}

// pendingPlan returns the pending record, if there is one.
func (j *journal) pendingPlan() (pendingRecord, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pending == nil {
		return pendingRecord{}, false
	}
	rec := *j.pending
	rec.Changes = slices.Clone(rec.Changes)
	return rec, true
}

// discardPending removes the pending file without an interrupted entry: after
// a successful apply, a complete rollback or a run that never got the plan.
// With [errNotDurable] the file is gone.
func (j *journal) discardPending() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.discardLocked()
}

func (j *journal) discardLocked() error {
	if j.pendingErr != nil {
		return errJournalRejected
	}
	if j.pending == nil {
		return nil
	}
	err := removeState(j.dir, pendingName, j.sync)
	if err == nil || errors.Is(err, errNotDurable) {
		j.pending = nil
	}
	return err
}

// transfer moves the pending plan into the interrupted file: it writes that
// file with fsync first and then removes the pending file (spec §7.5). If the
// write fails, also with [errNotDurable], the plan stays pending; a repeated
// transfer has the same effect.
//
// done reports that rec, the record of the key after merging, was stored and
// nothing is pending any more (the event apply_interrupted); err may then
// still be [errNotDurable] of the removal. Without a pending plan it does
// nothing.
func (j *journal) transfer() (rec interruptedRecord, done bool, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case !j.changesAllowed():
		return rec, false, errJournalRejected
	case j.pending == nil:
		return rec, false, nil
	}
	next, data, rec, err := merged(j.records, *j.pending)
	if err != nil {
		return interruptedRecord{}, false, fmt.Errorf("merge pending plan: %w", err)
	}
	err = replaceState(j.dir, interruptedName, data, j.sync)
	if err == nil || errors.Is(err, errNotDurable) {
		j.records = next
	}
	if err != nil {
		return interruptedRecord{}, false, err
	}
	err = j.discardLocked()
	return rec.clone(), j.pending == nil, err
}

// entry returns the interrupted record of the key, if there is one. Name and
// UID must both match.
func (j *journal) entry(user string, uid uint32, path string) (interruptedRecord, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	i := slices.IndexFunc(j.records, func(r interruptedRecord) bool { return r.is(user, uid, path) })
	if i < 0 {
		return interruptedRecord{}, false
	}
	return j.records[i].clone(), true
}

// own returns the interrupted records of user with uid, oldest first.
func (j *journal) own(user string, uid uint32) []interruptedRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []interruptedRecord
	for _, r := range j.records {
		if r.User == user && r.UID == uid {
			out = append(out, r.clone())
		}
	}
	slices.SortStableFunc(out, func(a, b interruptedRecord) int { return a.since().Compare(b.since()) })
	return out
}

// removeInterrupted removes the record of the key. It is only for a
// successful apply of the same admin (name and UID) on the same path; there is
// no operation to discard an entry. With [errNotDurable] the record is gone.
func (j *journal) removeInterrupted(user string, uid uint32, path string) (removed bool, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.interruptedErr != nil {
		return false, errJournalRejected
	}
	i := slices.IndexFunc(j.records, func(r interruptedRecord) bool { return r.is(user, uid, path) })
	if i < 0 {
		return false, nil
	}
	next := slices.Delete(slices.Clone(j.records), i, i+1)
	data, err := json.Marshal(interruptedFile{Version: journalVersion, Records: next})
	if err != nil {
		return false, fmt.Errorf("encode interrupted file: %w", err)
	}
	err = replaceState(j.dir, interruptedName, data, j.sync)
	if err != nil && !errors.Is(err, errNotDurable) {
		return false, err
	}
	j.records = next
	return true, err
}
