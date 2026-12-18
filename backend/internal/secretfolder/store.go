package secretfolder

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Store limits (spec §4.1).
const (
	StoreName    = "secret-roots.json"
	storeVersion = 1
	maxStoreSize = 64 << 10
	maxPerAdmin  = 4
	maxFolders   = 16
)

var (
	errLimit    = errors.New("too many secret folders")
	errConflict = errors.New("secret folder overlaps another")
	errNotFound = errors.New("secret folder not found")
)

var reFolderID = regexp.MustCompile(`^[a-f0-9]{16}$`)

// ValidID reports whether id has the form of a folder ID.
func ValidID(id string) bool { return reFolderID.MatchString(id) }

// Folder is one stored release.
type Folder struct {
	ID        string    `json:"id"`
	Owner     string    `json:"owner"`
	UID       uint32    `json:"uid"`
	Path      string    `json:"path"`
	CreatedAt time.Time `json:"createdAt"`
}

// abs is the released directory.
func (f Folder) abs() string { return homeOf(f.Owner) + "/" + f.Path }

type storeFile struct {
	Version int      `json:"version"`
	Folders []Folder `json:"folders"`
}

// store is the helper's own file of releases. The slice returned by all is
// never modified, only replaced, so a reader holds a consistent snapshot. The
// lock is held only for the in-memory swap and the write of the file, never
// during a check, so revoke never waits for an apply.
type store struct {
	dir   string
	owner dockeredit.OwnerFunc
	// sync replaces the directory fsync (tests; nil: [syncDir]).
	sync func(dir string) error

	mu      sync.Mutex
	folders []Folder
}

func (s *store) all() []Folder {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.folders
}

// load reads the file, checked like the policy: no symlink, root:root, not
// writable by group or others, strictly decoded and every entry validated. A
// missing file or directory is an empty store. A rejected file is never
// overwritten: the caller keeps the whole feature off.
func (s *store) load() error {
	f, err := openState(s.dir, StoreName, s.owner)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("secret folder store: %w", err)
	}
	defer f.Close() // read-only
	folders, err := decodeStore(f)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folders = folders
	return nil
}

// decodeStore decodes and validates the store file. Form errors and conflicts
// between entries reject the whole file; an overlap with the policy does not.
func decodeStore(r io.Reader) ([]Folder, error) {
	var file storeFile
	if err := dockeredit.DecodeStrict(r, maxStoreSize, &file); err != nil {
		return nil, fmt.Errorf("decode secret folder store: %w", err)
	}
	if file.Version != storeVersion {
		return nil, errors.New("secret folder store: unknown version")
	}
	for i, f := range file.Folders {
		if !ValidID(f.ID) || !dockeredit.ValidSecretOwnerName(f.Owner) || f.UID < minUID || f.UID > maxUID ||
			!validFolder(f.Owner, f.Path) || f.CreatedAt.IsZero() {
			return nil, fmt.Errorf("secret folder store: entry %d invalid", i)
		}
		if slices.ContainsFunc(file.Folders[:i], func(o Folder) bool { return o.ID == f.ID }) {
			return nil, fmt.Errorf("secret folder store: entry %d duplicates an id", i)
		}
		if err := fits(file.Folders[:i], f.Owner, f.abs()); err != nil {
			return nil, fmt.Errorf("secret folder store: entry %d: %w", i, err)
		}
	}
	return file.Folders, nil
}

// fits reports whether another folder abs of owner may join folders.
func fits(folders []Folder, owner, abs string) error {
	own := 0
	for _, f := range folders {
		if f.Owner != owner {
			continue
		}
		if overlaps(f.abs(), abs) {
			return errConflict
		}
		own++
	}
	if own >= maxPerAdmin || len(folders) >= maxFolders {
		return errLimit
	}
	return nil
}

// add stores a new release. Conflicts and limits, the policy roots included,
// are checked again under the write lock.
func (s *store) add(owner string, uid uint32, rel string, policyRoots []string, now time.Time) (Folder, error) {
	var raw [8]byte
	rand.Read(raw[:]) // never fails (Go 1.24+)
	f := Folder{ID: hex.EncodeToString(raw[:]), Owner: owner, UID: uid, Path: rel,
		CreatedAt: now.UTC().Truncate(time.Second)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(policyRoots, func(r string) bool { return overlaps(r, f.abs()) }) {
		return Folder{}, errConflict
	}
	if err := fits(s.folders, owner, f.abs()); err != nil {
		return Folder{}, err
	}
	return f, s.write(append(slices.Clone(s.folders), f))
}

// remove deletes the release with id and returns it.
func (s *store) remove(id string) (Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.folders, func(f Folder) bool { return f.ID == id })
	if i < 0 {
		return Folder{}, errNotFound
	}
	f := s.folders[i]
	return f, s.write(slices.Delete(slices.Clone(s.folders), i, i+1))
}

// write replaces the file with [replaceState] and, once renamed, the
// snapshot. A failure after the rename is [errNotDurable]: the change is in
// effect. The caller holds the lock.
func (s *store) write(folders []Folder) error {
	data, err := json.Marshal(storeFile{Version: storeVersion, Folders: folders})
	if err != nil {
		return fmt.Errorf("encode secret folder store: %w", err)
	}
	if len(data) > maxStoreSize {
		return errLimit
	}
	err = replaceState(s.dir, StoreName, data, s.sync)
	if err == nil || errors.Is(err, errNotDurable) {
		s.folders = folders
	}
	return err
}
