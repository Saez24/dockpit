package dockeredit

import (
	"errors"
	"fmt"
	"io/fs"
)

// StateFiles gives other helper modules the hardened file access of the helper
// state directory: every access goes through an os.Root, files are 0600 and
// writes are atomic with fsync. Callers serialise writers of the same name.
type StateFiles struct{ st *stateStore }

// OpenStateFiles opens the helper state directory dir (created 0700 if
// missing) with the same ownership and mode checks as the edit journal.
func OpenStateFiles(dir string, owner OwnerFunc) (*StateFiles, error) {
	st, err := openState(dir, owner)
	if err != nil {
		return nil, err
	}
	return &StateFiles{st: st}, nil
}

// Read returns the regular file name of at most limit bytes. A missing file
// is fs.ErrNotExist.
func (s *StateFiles) Read(name string, limit int64) ([]byte, error) {
	return s.st.readFile(name, limit)
}

// Write replaces the file name atomically. name is a fixed file name of the
// caller, never input.
func (s *StateFiles) Write(name string, data []byte) error {
	return s.st.writeAtomic(".", name, data)
}

// RemoveTemp removes the temporary files that interrupted writes left in the
// state directory itself. Call it only before anything writes there.
func (s *StateFiles) RemoveTemp() error {
	entries, err := fs.ReadDir(s.st.root.FS(), ".")
	if err != nil {
		return fmt.Errorf("list state dir: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() && reTempFile.MatchString(e.Name()) {
			err = errors.Join(err, s.st.root.Remove(e.Name()))
		}
	}
	return err
}

// BackupIDs returns the IDs of the kept old containers in backups.json.
func (s *StateFiles) BackupIDs() (map[string]bool, error) {
	list, err := s.st.backups()
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(list))
	for _, b := range list {
		ids[b.BackupID] = true
	}
	return ids, nil
}

// Close releases the directory handle.
func (s *StateFiles) Close() error { return s.st.close() }

// ValidActor reports whether name is a user name the helper state files accept.
func ValidActor(name string) bool { return reActor.MatchString(name) }

// SwarmManaged reports whether labels mark a Swarm container. Unlike
// [StackManaged] it is true even when a Compose label is present too.
func SwarmManaged(labels map[string]string) bool { return hasSwarmLabel(labels) }

// ManagedStackNames returns the Dockpit stacks whose stored metadata is
// readable. It asks no Docker and is empty while stacks are unavailable.
func (s *Service) ManagedStackNames() map[string]bool {
	names := map[string]bool{}
	if !s.StackAvailable() {
		return names
	}
	st := s.stacks
	st.mu.Lock()
	defer st.mu.Unlock()
	entries, err := stackEntries(st.root)
	if err != nil {
		return names
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !ValidStackName(name) {
			continue
		}
		root, err := st.open(name)
		if err != nil {
			continue
		}
		if _, err := readStackMetadata(root, name); err == nil {
			names[name] = true
		}
		root.Close()
	}
	return names
}
