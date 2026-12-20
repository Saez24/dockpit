package secretfolder

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// DirMaker runs the stackdir worker for the helper. It implements
// [dockeredit.StackFolderMaker].
type DirMaker struct {
	s    *Service
	unit *unitControl
}

// DirMaker returns the maker of stack bind folders, sharing account checks,
// releases and socket paths with s.
func (s *Service) DirMaker() *DirMaker {
	u := newUnitControl(s.helperSocket, s.dockerSocket)
	u.name, u.command = dirUnitName, "stackdir-worker"
	return &DirMaker{s: s, unit: u}
}

// account checks that user is still the admin with uid.
func (m *DirMaker) account(user string, uid uint32) error {
	got, reason := m.s.account(user)
	if reason != "" || got != uid {
		return fmt.Errorf("account of the folder owner not usable: %q", reason)
	}
	return nil
}

// Available implements [dockeredit.StackFolderMaker].
func (m *DirMaker) Available(ctx context.Context, user string) error {
	if _, reason := m.s.account(user); reason != "" {
		return fmt.Errorf("account not usable: %s", reason)
	}
	return m.unit.hostReady(ctx, user)
}

// Creatable implements [dockeredit.StackFolderMaker].
func (m *DirMaker) Creatable(user, p string) bool { return validDirPath(homeOf(user), p) }

// Reserved implements [dockeredit.StackFolderMaker]: no folder is created in,
// above or below a secrets folder of anyone.
func (m *DirMaker) Reserved(p string) bool {
	for _, r := range m.s.reservedRoots() {
		if overlaps(r, p) {
			return true
		}
	}
	return false
}

// Make implements [dockeredit.StackFolderMaker].
func (m *DirMaker) Make(ctx context.Context, user string, uid uint32, folders []dockeredit.StackFolderEntry) ([]dockeredit.StackFolderID, error) {
	if err := m.account(user, uid); err != nil {
		return nil, err
	}
	out := m.unit.run(ctx, dirPlan{User: user, UID: uid, Folders: folders})
	if !out.inactive {
		return nil, dockeredit.ErrFolderRunOpen
	}
	if out.err != nil || out.result != resultOK {
		return nil, fmt.Errorf("stackdir worker: result %q: %w", out.result, errors.Join(out.err, out.exit))
	}
	// The result line is a hint only: the helper checks every folder itself.
	ids := make([]dockeredit.StackFolderID, len(folders))
	err := m.withHome(user, func(home int) error {
		for i, f := range folders {
			st, err := m.stat(home, user, f.Path)
			if err != nil {
				return err
			}
			if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || st.Mode&0o7777 != newDirMode || m.s.fs.owner(f.Path, &st) != uid {
				return errors.New("created folder is not as planned")
			}
			ids[i] = dockeredit.StackFolderID{Dev: uint64(st.Dev), Ino: st.Ino}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// Remove implements [dockeredit.StackFolderMaker].
func (m *DirMaker) Remove(ctx context.Context, user string, uid uint32, folders []dockeredit.StackFolderEntry) ([]string, error) {
	if err := m.account(user, uid); err != nil {
		return nil, err
	}
	out := m.unit.run(ctx, dirPlan{User: user, UID: uid, Rollback: true, Folders: folders})
	if !out.inactive {
		return nil, dockeredit.ErrFolderRunOpen
	}
	if out.err != nil {
		m.log().Warn("stackdir worker: removal failed", "error", out.err)
	}
	var kept []string
	err := m.withHome(user, func(home int) error {
		for _, f := range folders {
			if _, err := m.stat(home, user, f.Path); !errors.Is(err, syscall.ENOENT) {
				kept = append(kept, f.Path)
			}
		}
		return nil
	})
	return kept, err
}

// Settle implements [dockeredit.StackFolderMaker].
func (m *DirMaker) Settle() bool { return m.unit.settle() }

func (m *DirMaker) log() *slog.Logger {
	if m.s.log != nil {
		return m.s.log
	}
	return slog.Default()
}

func (m *DirMaker) withHome(user string, fn func(home int) error) error {
	home, _, err := m.s.fs.openHome(user)
	if err != nil {
		return fmt.Errorf("open home: %w", err)
	}
	defer syscall.Close(home) // read-only
	return fn(home)
}

// stat stats p below the open home without following any link.
func (m *DirMaker) stat(home int, user, p string) (syscall.Stat_t, error) {
	var st syscall.Stat_t
	fd, err := m.s.fs.beneath(home, relDir(user, p), oPath|syscall.O_NOFOLLOW)
	if err != nil {
		return st, fmt.Errorf("open folder: %w", err)
	}
	defer syscall.Close(fd) // O_PATH descriptor
	if err := syscall.Fstat(fd, &st); err != nil {
		return st, fmt.Errorf("fstat: %w", err)
	}
	return st, nil
}
