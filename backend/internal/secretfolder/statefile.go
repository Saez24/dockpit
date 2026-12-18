package secretfolder

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The files of the helper in its state directory (the store and the journal)
// are checked, written and removed here (spec §4.1).

// errNotDurable reports that a change of a state file is in place and in
// effect but the directory could not be synced.
var errNotDurable = errors.New("state file changed but directory not synced")

// openState opens the file name in dir for reading, checked like the policy:
// the directory and the file are no symlinks, root:root and not writable by
// group or others. A missing directory or file is [fs.ErrNotExist]. A nil
// owner means [dockeredit.StatOwner].
func openState(dir, name string, owner dockeredit.OwnerFunc) (*os.File, error) {
	if err := lstatState(dir, true, owner); err != nil {
		return nil, err
	}
	file := filepath.Join(dir, name)
	if err := lstatState(file, false, owner); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	fi, err := f.Stat()
	if err == nil {
		err = checkState(file, fi, false, owner)
	}
	if err != nil {
		f.Close() // read-only
		return nil, err
	}
	return f, nil
}

func lstatState(name string, dir bool, owner dockeredit.OwnerFunc) error {
	fi, err := os.Lstat(name)
	if err != nil {
		return err
	}
	return checkState(name, fi, dir, owner)
}

func checkState(name string, fi fs.FileInfo, dir bool, owner dockeredit.OwnerFunc) error {
	m := fi.Mode()
	if owner == nil {
		owner = dockeredit.StatOwner
	}
	uid, gid, ok := owner(fi)
	switch {
	case dir && !m.IsDir(), !dir && !m.IsRegular():
		return fmt.Errorf("%s has the wrong type", name)
	case m.Perm()&0o022 != 0:
		return fmt.Errorf("%s is writable by group or others", name)
	case !ok || uid != 0 || gid != 0:
		return fmt.Errorf("%s is not owned by root:root", name)
	}
	return nil
}

// replaceState replaces the file name in dir atomically (temporary file,
// fsync, rename, fsync of the directory) with mode 0600. It creates dir if
// needed. An error other than [errNotDurable] leaves the file as it was. A nil
// sync means [syncDir].
func replaceState(dir, name string, data []byte, sync func(string) error) (err error) {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create state directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer func() {
		if err != nil && !errors.Is(err, errNotDurable) {
			_ = os.Remove(tmp.Name()) // best effort; the file is unchanged
		}
	}()
	_, werr := tmp.Write(data)
	if err := errors.Join(werr, tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("replace %s: %w", name, err)
	}
	return syncState(dir, sync)
}

// removeState removes the file name in dir and syncs the directory. A missing
// file is no error. An error other than [errNotDurable] leaves the file.
func removeState(dir, name string, sync func(string) error) error {
	if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	return syncState(dir, sync)
}

// syncState syncs dir after a change that is already in effect and only might
// not survive a power loss. No retry: Linux reports a writeback error once, so
// a second fsync would succeed without anything having reached the disk.
func syncState(dir string, sync func(string) error) error {
	if sync == nil {
		sync = syncDir
	}
	if err := sync(dir); err != nil {
		return fmt.Errorf("%w: %w", errNotDurable, err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close() // read-only
	return d.Sync()
}
