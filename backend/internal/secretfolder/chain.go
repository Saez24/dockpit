package secretfolder

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"syscall"
)

// Levels of the chain: "/" and "/home" belong to the system, level 0 is the
// admin's home, level n the n-th segment below it.
const levelSystem = -1

// item is a finding together with what the decision and the commands need.
type item struct {
	Finding
	blocking bool
	level    int
	// rel is the raw path relative to the home ("" for the system).
	rel string
	// dir reports a directory; parentOwn that the parent belongs to the
	// admin; otherRead that everyone may read it.
	dir, parentOwn, otherRead bool
}

// specialBits are setuid, setgid and sticky: an object that has one of them
// is never changed (SF-22).
const specialBits = syscall.S_ISUID | syscall.S_ISGID | syscall.S_ISVTX

// object is a directory or regular file of the admin whose mode could be
// changed: owned by the admin, readable for the owner, reached without a
// symlink or mount, files with one link only.
type object struct {
	// rel is the raw path relative to the home ("." is the home).
	rel      string
	dev, ino uint64
	// mode holds the permission and special bits.
	mode uint32
	// inFolder marks the folder itself and everything below it.
	inFolder        bool
	acl, defaultACL bool
}

func newObject(rel string, st *syscall.Stat_t) object {
	return object{rel: rel, dev: uint64(st.Dev), ino: st.Ino, mode: st.Mode & 0o7777}
}

// chain is the result of walking from "/" down to the folder.
type chain struct {
	homeFD int
	// fd is the folder itself, -1 unless every level was reached.
	fd    int
	st    syscall.Stat_t
	items []item
	// objects are the changeable objects seen by the walks, for the planner.
	objects []object
	// absent is the level of the first segment that does not exist (ENOENT
	// only), 0 if there is none.
	absent int
}

// drop removes the object at rel.
func (c *chain) drop(rel string) {
	c.objects = slices.DeleteFunc(c.objects, func(o object) bool { return o.rel == rel })
}

func (c *chain) close() {
	if c.fd >= 0 && c.fd != c.homeFD {
		syscall.Close(c.fd) // O_PATH descriptors; close cannot lose data
	}
	if c.homeFD >= 0 {
		syscall.Close(c.homeFD)
	}
}

func (c *chain) add(code string, level int, rel string, st *syscall.Stat_t, blocking bool) *item {
	shown, _ := display(rel)
	it := item{Finding: Finding{Code: code, Entry: shown}, blocking: blocking, level: level, rel: rel}
	if st != nil {
		it.Mode = modeString(st.Mode)
		it.dir = st.Mode&syscall.S_IFMT == syscall.S_IFDIR
		it.otherRead = st.Mode&0o004 != 0
	}
	c.items = append(c.items, it)
	return &c.items[len(c.items)-1]
}

// firstBlocking returns the first blocking finding, nil if there is none.
func (c *chain) firstBlocking() *item {
	for i := range c.items {
		if c.items[i].blocking {
			return &c.items[i]
		}
	}
	return nil
}

func modeString(mode uint32) string { return fmt.Sprintf("%04o", mode&0o7777) }

// systemTrusted checks "/" and "/home" like the trust rule: a directory of
// root, not writable by group or others, without a write ACL.
func (h *hostFS) systemTrusted(fd int, logical string, st *syscall.Stat_t) bool {
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || h.owner(logical, st) != h.rootUID || st.Mode&0o022 != 0 {
		return false
	}
	_, write, err := h.acl(fd)
	return err == nil && !write
}

// walkChain checks the chain down to segs below the home of name, descriptor
// by descriptor (SF-14). It stops at the first level that is missing, not the
// admin's (SF-15), a symlink, a mount or unreadable: nothing below is opened,
// asked or reported. segs must be single, non-empty path components. An error
// means the check itself could not run. The caller closes the chain.
func (h *hostFS) walkChain(name string, uid uint32, segs []string) (*chain, error) {
	c := &chain{homeFD: -1, fd: -1}
	rootFD, st, err := openStat(-1, h.root())
	if err != nil {
		return c, fmt.Errorf("open root: %w", err)
	}
	defer syscall.Close(rootFD)
	if !h.systemTrusted(rootFD, "/", &st) {
		c.add(FindSystemUntrusted, levelSystem, "", nil, true)
		return c, nil
	}
	homesFD, st, err := openStat(rootFD, "home")
	if err != nil {
		c.add(FindSystemUntrusted, levelSystem, "", nil, true)
		return c, nil
	}
	defer syscall.Close(homesFD)
	if !h.systemTrusted(homesFD, "/home", &st) {
		c.add(FindSystemUntrusted, levelSystem, "", nil, true)
		return c, nil
	}
	homeFD, st, err := openStat(homesFD, name)
	if errors.Is(err, syscall.ENOENT) {
		c.add(FindMissing, 0, ".", nil, true)
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("open home: %w", err)
	}
	c.homeFD = homeFD
	if !h.level(c, homeFD, &st, uid, 0, ".", homeOf(name), len(segs) == 0, false) {
		return c, nil
	}
	parentOwn := true
	for i := range segs {
		rel := strings.Join(segs[:i+1], "/")
		fd, st, err := h.open2(homeFD, rel, oPath|syscall.O_NOFOLLOW)
		if err != nil {
			code, ferr := openFinding(err)
			if ferr != nil {
				return c, ferr
			}
			c.add(code, i+1, rel, nil, true)
			if errors.Is(err, syscall.ENOENT) {
				c.absent = i + 1
			}
			return c, nil
		}
		last := i == len(segs)-1
		ok := h.level(c, fd, &st, uid, i+1, rel, path.Join(homeOf(name), rel), last, parentOwn)
		if ok && last {
			c.fd, c.st = fd, st
			return c, nil
		}
		syscall.Close(fd)
		if !ok {
			return c, nil
		}
	}
	c.fd, c.st = homeFD, st
	return c, nil
}

// openFinding maps a failed openat2 below the home to its finding.
func openFinding(err error) (string, error) {
	switch {
	case noOpenat2(err):
		return "", fmt.Errorf("openat2: %w", err)
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR):
		return FindMissing, nil
	case errors.Is(err, syscall.ELOOP):
		return FindSymlink, nil
	case errors.Is(err, syscall.EXDEV):
		return FindMountBoundary, nil
	}
	return FindUnreadable, nil
}

// level checks one directory from the home down and reports whether the walk
// may go on below it. leaf marks the folder itself.
func (h *hostFS) level(c *chain, fd int, st *syscall.Stat_t, uid uint32, level int, rel, logical string, leaf, parentOwn bool) bool {
	add := func(code string, blocking bool) {
		c.add(code, level, rel, st, blocking).parentOwn = parentOwn
	}
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
	case syscall.S_IFLNK:
		add(FindSymlink, true)
		return false
	default:
		add(FindMissing, true) // a file stands where the folder should be
		return false
	}
	if h.owner(logical, st) != uid {
		add(FindForeignOwner, true)
		return false
	}
	writable := st.Mode&0o022 != 0
	if writable {
		add(FindWritable, true)
		if st.Mode&specialBits != 0 {
			add(FindSpecialBits, true)
		}
	} else if leaf && st.Mode&0o044 != 0 {
		add(FindLooseMode, false)
	}
	present, write, err := h.acl(fd)
	switch {
	case err != nil:
		add(FindUnreadable, true)
		return false
	case present:
		add(FindACL, write)
	}
	if st.Mode&0o500 != 0o500 {
		add(FindUnreadable, true)
		return false
	}
	o := newObject(rel, st)
	o.inFolder, o.acl = leaf, present
	o.defaultACL = present && h.inherits(fd)
	c.objects = append(c.objects, o)
	return true
}
