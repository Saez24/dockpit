package compose

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const (
	minUID      = 1000
	maxUID      = 65533
	maxDirLen   = 4096
	maxDirDepth = 32
	// oPath is O_PATH; the frozen syscall package does not define it.
	oPath = 0x200000
)

var (
	reHome     = regexp.MustCompile(`^/home/[A-Za-z0-9._/-]+$`)
	reRevision = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

// fileNames are the names a compose file may have (spec §3.1).
var fileNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// ValidName reports whether name is a stack name.
func ValidName(name string) bool { return dockeredit.ValidStackName(name) }

// ValidFile reports whether file is one of the supported compose file names.
func ValidFile(file string) bool { return slices.Contains(fileNames, file) }

// ValidRevision reports whether s has the form of a file revision.
func ValidRevision(s string) bool { return reRevision.MatchString(s) }

// validHome reports whether home may be bound into a unit: no character with a
// meaning in a unit property.
func validHome(home string) bool { return reHome.MatchString(home) && path.Clean(home) == home }

// dirForm returns why dir does not have the form of a project folder, or "".
// It does not look at the home; see [dirBelow].
func dirForm(dir string) string {
	switch {
	case !utf8.ValidString(dir), len(dir) > maxDirLen, !path.IsAbs(dir), path.Clean(dir) != dir,
		strings.ContainsFunc(dir, unicode.IsControl), strings.ContainsRune(dir, '$'),
		strings.Count(dir, "/") > maxDirDepth:
		return ReasonForm
	}
	return ""
}

// dirBelow is [dirForm] plus the position of dir: at least one segment below
// prefix and no hidden segment.
func dirBelow(prefix, dir string) string {
	if reason := dirForm(dir); reason != "" {
		return reason
	}
	if !strings.HasPrefix(dir, prefix+"/") {
		return ReasonOutsideHome
	}
	if strings.Contains(dir, "/.") {
		return ReasonHidden
	}
	return ""
}

var (
	errSymlink      = errors.New("symbolic link in path")
	errNotDirectory = errors.New("not a directory")
)

// fsys is the access to the file system below "/". The zero value is
// production; tests run unprivileged in a temporary directory.
type fsys struct {
	// base stands for "/" ("" = "/").
	base string
	// uidOf replaces the owner of a path (tests cannot chown).
	uidOf func(logical string, st *syscall.Stat_t) uint32
}

func (f fsys) owner(logical string, st *syscall.Stat_t) uint32 {
	if f.uidOf != nil {
		return f.uidOf(logical, st)
	}
	return st.Uid
}

// statAt opens name below dirfd without following it (dirfd < 0: name is a
// path) and stats it.
func statAt(dirfd int, name string) (int, syscall.Stat_t, error) {
	var st syscall.Stat_t
	var fd int
	var err error
	const flags = oPath | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	if dirfd < 0 {
		fd, err = syscall.Open(name, flags, 0)
	} else {
		fd, err = syscall.Openat(dirfd, name, flags, 0)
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

// dirError classifies the object a component of a folder resolved to.
func dirError(st *syscall.Stat_t) error {
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		return nil
	case syscall.S_IFLNK:
		return errSymlink
	}
	return errNotDirectory
}

// openDir opens the absolute, clean folder dir component by component without
// following any link. Mounts are crossed: /home or a project folder may be a
// file system of its own. The caller closes the O_PATH descriptor.
func (f fsys) openDir(dir string) (int, syscall.Stat_t, error) {
	fd, st, err := statAt(-1, filepath.Join("/", f.base))
	if err != nil {
		return -1, st, err
	}
	for name := range strings.SplitSeq(strings.TrimPrefix(dir, "/"), "/") {
		next, nst, err := statAt(fd, name)
		syscall.Close(fd) // O_PATH descriptor
		if err != nil {
			return -1, nst, err
		}
		if err := dirError(&nst); err != nil {
			syscall.Close(next)
			return -1, nst, err
		}
		fd, st = next, nst
	}
	return fd, st, nil
}

// metadata is what root may know of a compose file (SC-4).
type metadata struct {
	dirExists, fileExists bool
	dirUID, fileUID       uint32
	// irregular: something else than a regular file has the name of the file.
	irregular bool
}

// stat looks at the folder and the file of a project. A file that is no regular
// file does not count as existing; a folder reached through a link is an error.
func (f fsys) stat(dir, file string) (metadata, error) {
	var m metadata
	fd, st, err := f.openDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("folder: %w", err)
	}
	defer syscall.Close(fd)
	m.dirExists, m.dirUID = true, f.owner(dir, &st)
	ffd, fst, err := statAt(fd, file)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("file: %w", err)
	}
	syscall.Close(ffd)
	if fst.Mode&syscall.S_IFMT == syscall.S_IFREG {
		m.fileExists, m.fileUID = true, f.owner(path.Join(dir, file), &fst)
	} else {
		m.irregular = true
	}
	return m, nil
}

// ownedBy reports whether everything that exists of the project belongs to
// uid.
func (m metadata) ownedBy(uid uint32) bool {
	return (!m.dirExists || m.dirUID == uid) && (!m.fileExists || m.fileUID == uid)
}

// dirReason maps the errors of [fsys.openDir] to the reason of
// compose_dir_invalid, "" for other errors.
func dirReason(err error) string {
	switch {
	case errors.Is(err, errSymlink):
		return ReasonSymlink
	case errors.Is(err, errNotDirectory), errors.Is(err, syscall.ENOTDIR):
		return ReasonNotDirectory
	}
	return ""
}
