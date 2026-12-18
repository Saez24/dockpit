package secretfolder

import (
	"errors"
	"path/filepath"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/fsbeneath"
)

// oPath is O_PATH; the frozen syscall package does not define it.
const oPath = 0x200000

// hostFS is the only access to the file system below /home. The zero value is
// production; tests set the fields to run unprivileged in a temporary
// directory.
type hostFS struct {
	// base stands for "/" ("" = "/").
	base string
	// rootUID is the UID trusted as root.
	rootUID uint32
	// uidOf replaces the owner of a path (tests cannot chown).
	uidOf func(logical string, st *syscall.Stat_t) uint32
	// openBeneath replaces openat2 (tests cannot mount).
	openBeneath func(dirfd int, name string, flags int) (int, error)
	// aclState replaces the ACL check (tests).
	aclState func(fd int) (present, write bool, err error)
	// defaultACL replaces the default ACL check (tests).
	defaultACL func(fd int) (bool, error)
}

func (h *hostFS) root() string {
	if h.base == "" {
		return "/"
	}
	return h.base
}

func (h *hostFS) real(logical string) string { return filepath.Join(h.root(), logical) }

func (h *hostFS) owner(logical string, st *syscall.Stat_t) uint32 {
	if h.uidOf != nil {
		return h.uidOf(logical, st)
	}
	return st.Uid
}

func (h *hostFS) beneath(dirfd int, name string, flags int) (int, error) {
	if h.openBeneath != nil {
		return h.openBeneath(dirfd, name, flags)
	}
	return fsbeneath.Open(dirfd, name, flags)
}

func (h *hostFS) acl(fd int) (present, write bool, err error) {
	if h.aclState != nil {
		return h.aclState(fd)
	}
	return dockeredit.ACLState(fd)
}

// inherits reports whether the directory behind fd passes a default ACL on to
// new entries. A failed check counts as yes (fail closed).
func (h *hostFS) inherits(fd int) bool {
	check := dockeredit.HasDefaultACL
	if h.defaultACL != nil {
		check = h.defaultACL
	}
	present, err := check(fd)
	return err != nil || present
}

// openStat opens one component below dirfd without following it (dirfd < 0:
// the base itself) and stats it. /home and the home itself may be their own
// file systems, so this is openat(2) without the mount restriction.
func openStat(dirfd int, name string) (int, syscall.Stat_t, error) {
	var st syscall.Stat_t
	var fd int
	var err error
	if dirfd < 0 {
		fd, err = syscall.Open(name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	} else {
		fd, err = syscall.Openat(dirfd, name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	}
	if err != nil {
		return -1, st, err
	}
	if err := syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return -1, st, err
	}
	return fd, st, nil
}

// openHome opens /home/name component by component.
func (h *hostFS) openHome(name string) (int, syscall.Stat_t, error) {
	var none syscall.Stat_t
	rootFD, _, err := openStat(-1, h.root())
	if err != nil {
		return -1, none, err
	}
	defer syscall.Close(rootFD) // O_PATH descriptor; close cannot lose data
	homeFD, st, err := openStat(rootFD, "home")
	if err != nil {
		return -1, none, err
	}
	defer syscall.Close(homeFD)
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return -1, none, errors.New("/home is not a directory")
	}
	return openStat(homeFD, name)
}

// open2 opens name below dirfd with openat2 and stats the result.
func (h *hostFS) open2(dirfd int, name string, flags int) (int, syscall.Stat_t, error) {
	var st syscall.Stat_t
	fd, err := h.beneath(dirfd, name, flags)
	if err != nil {
		return -1, st, err
	}
	if err := syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return -1, st, err
	}
	return fd, st, nil
}

// noOpenat2 reports whether err means openat2 cannot be used at all (kernel
// below 5.6 or a seccomp filter) or a concurrent rename made the lookup
// undecidable. The check then fails as a whole; there is no fallback.
func noOpenat2(err error) bool {
	return errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.E2BIG)
}
