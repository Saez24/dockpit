package compose

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Finding codes of the paths (spec §7).
const (
	FindPathInvalid       = "path_invalid"
	FindPathProtected     = "path_protected"
	FindPathUnverifiable  = "bind_source_unverifiable"
	FindBindMissing       = "bind_source_missing"
	FindSecretUnreadable  = "secret_file_unreadable"
	FindVolumeUnsupported = "volume_type_unsupported"
)

// protectedRoots hold the secrets of Dockpit (SC-12); nothing equal to or
// below them is ever handed to a container.
// /run/credentials holds the credentials of units, the registry logins of a
// running up among them.
var protectedRoots = []string{"/run/dockpit", composeRunDir, "/run/credentials", webStateDir, helperStateDir}

// unverifiableRoots are seen differently by the helper than by dockerd.
var unverifiableRoots = []string{"/tmp", "/var/tmp", "/root", "/run/user"}

// hiddenTrees exist for the helper, but its unit hides what is in them
// (ProtectKernelModules, InaccessiblePaths of systemd): the folder itself can
// be judged, nothing below it.
var hiddenTrees = []string{"/usr/lib/modules"}

// hidden reports a path below one of the hidden trees.
func hidden(p string) bool {
	return slices.ContainsFunc(hiddenTrees, func(root string) bool { return p != root && within(p, root) })
}

// highWarningExact are bind sources that get the level high by themselves,
// highWarningTrees with everything below them (spec §6, §7).
var (
	highWarningExact = []string{"/", "/etc", "/var", "/var/lib", "/run", "/root", "/home"}
	highWarningTrees = []string{"/etc", "/var/lib/docker", "/proc", "/sys"}
)

const maxHops = 40

// within reports whether p equals root or lies below it; both are clean.
func within(p, root string) bool {
	return root == "/" || p == root || strings.HasPrefix(p, root+"/")
}

func withinAny(p string, roots []string) bool {
	return slices.ContainsFunc(roots, func(r string) bool { return within(p, r) })
}

// pathStat is one component of a resolved path.
type pathStat struct {
	path     string
	mode     uint32
	dev, ino uint64
	// others reports that someone besides the actor and root can change it.
	others bool
}

func (s pathStat) isDir() bool  { return s.mode&syscall.S_IFMT == syscall.S_IFDIR }
func (s pathStat) isLink() bool { return s.mode&syscall.S_IFMT == syscall.S_IFLNK }

// resolved is a path as dockerd would see it.
type resolved struct {
	// path is the resolved, clean path; missing parts are appended as written.
	path   string
	exists bool
	// linked reports that a symbolic link was followed.
	linked bool
	// others reports that someone else can change the object or a folder
	// above it, parentOthers the latter alone.
	others, parentOthers bool
	// chain are the existing components in the order they were visited,
	// without the root.
	chain []pathStat
}

// resolver follows paths as root and looks at metadata only (SC-4).
type resolver struct {
	fs    fsys
	actor uint32
	// protected are the folders of SC-12 and those of this helper.
	protected []string
	// proc are the mounts of procfs besides the rules for /proc.
	proc []dockeredit.MountEntry
}

// rules applies the deny rules to one visited path.
func (r *resolver) rules(p string) string {
	switch {
	case withinAny(p, r.protected):
		return FindPathProtected
	case withinAny(p, unverifiableRoots), hidden(p):
		return FindPathUnverifiable
	}
	if procEntry(p, "/proc") {
		return FindPathProtected
	}
	for _, m := range r.proc {
		if m.FSType != "proc" || !within(p, m.MountPoint) {
			continue
		}
		// Anything but the root of procfs mounted somewhere is refused as a
		// whole.
		if m.Root != "/" || procEntry(p, m.MountPoint) {
			return FindPathProtected
		}
	}
	return ""
}

// procEntry reports whether p is a process folder of the procfs at mount, or
// below one.
func procEntry(p, mount string) bool {
	rest, ok := strings.CutPrefix(p, strings.TrimSuffix(mount, "/")+"/")
	if !ok {
		return false
	}
	first, _, _ := strings.Cut(rest, "/")
	return first == "self" || first == "thread-self" || first != "" && strings.Trim(first, "0123456789") == ""
}

func (r *resolver) real(logical string) string { return filepath.Join("/", r.fs.base, logical) }

// stat looks at one component without following it.
func (r *resolver) stat(logical string) (pathStat, error) {
	fi, err := os.Lstat(r.real(logical))
	if err != nil {
		return pathStat{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return pathStat{}, errors.New("no file status")
	}
	out := pathStat{path: logical, mode: st.Mode, dev: uint64(st.Dev), ino: st.Ino}
	uid := r.fs.owner(logical, st)
	out.others = uid != 0 && uid != r.actor || !out.isLink() && st.Mode&0o022 != 0
	if !out.others && (out.isDir() || st.Mode&syscall.S_IFMT == syscall.S_IFREG) {
		out.others = r.aclWritable(logical)
	}
	return out, nil
}

// aclWritable reports whether an ACL grants write; a doubt counts.
func (r *resolver) aclWritable(logical string) bool {
	fd, err := syscall.Open(r.real(logical), oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return true
	}
	defer syscall.Close(fd) // O_PATH descriptor
	_, write, err := dockeredit.ACLState(fd)
	return write || err != nil
}

// resolve follows the absolute path written, component by component like the
// kernel does. It returns the finding code of a refused path, or "".
func (r *resolver) resolve(written string) (resolved, string) {
	var out resolved
	if !path.IsAbs(written) || len(written) > maxDirLen || strings.ContainsRune(written, '$') ||
		strings.ContainsFunc(written, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return out, FindPathInvalid
	}
	// The written path first: a link may lead out of a refused place.
	if code := r.rules(path.Clean(written)); code != "" {
		return out, code
	}
	type part struct {
		name     string
		fromLink bool
	}
	split := func(p string, fromLink bool) (parts []part) {
		for name := range strings.SplitSeq(p, "/") {
			if name != "" && name != "." {
				parts = append(parts, part{name, fromLink})
			}
		}
		return parts
	}
	todo := split(written, false)
	cur, hops := "/", 0
	isDir := true
	for len(todo) > 0 {
		next := todo[0]
		todo = todo[1:]
		if !isDir {
			return out, FindPathInvalid
		}
		if next.name == ".." {
			cur = path.Dir(cur) // cur is resolved already
			continue
		}
		p := path.Join(cur, next.name)
		if code := r.rules(p); code != "" {
			return out, code
		}
		st, err := r.stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			// A dead link is no missing folder.
			if next.fromLink || slices.ContainsFunc(todo, func(t part) bool { return t.fromLink || t.name == ".." }) {
				return out, FindPathInvalid
			}
			for _, t := range todo {
				p = path.Join(p, t.name)
			}
			if code := r.rules(p); code != "" {
				return out, code
			}
			out.path = p
			// Who can write above decides what appears there.
			out.parentOthers = out.others
			return out, ""
		}
		if err != nil {
			return out, FindPathInvalid
		}
		out.chain = append(out.chain, st)
		if st.isLink() {
			if hops++; hops > maxHops {
				return out, FindPathInvalid
			}
			target, err := os.Readlink(r.real(p))
			if err != nil || target == "" {
				return out, FindPathInvalid
			}
			out.linked = true
			out.others = out.others || st.others
			if path.IsAbs(target) {
				cur = "/"
			}
			todo = append(split(target, true), todo...)
			continue
		}
		out.parentOthers = out.others
		out.others = out.others || st.others
		cur, isDir = p, st.isDir()
	}
	out.path, out.exists = cur, true
	return out, ""
}

// high reports whether a bind of the resolved source p needs the level high:
// it is, or contains, something that gives away the host.
func (r *resolver) high(p string) bool {
	return slices.Contains(highWarningExact, p) || withinAny(p, highWarningTrees) ||
		slices.ContainsFunc(r.protected, func(q string) bool { return within(q, p) })
}
