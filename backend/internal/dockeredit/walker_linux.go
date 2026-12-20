//go:build linux

package dockeredit

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// oPath is O_PATH. The frozen syscall package does not define it; the value
// 0x200000 holds for every Linux port Go supports (it differs only on alpha,
// parisc and sparc, which Go does not support on Linux).
const oPath = 0x200000

// FDWalker implements PathWalker with openat(2) descriptor by descriptor
// (spec §5.2 rule 3, §9.7). Every component is opened with
// O_PATH|O_NOFOLLOW|O_CLOEXEC relative to its parent descriptor; no string
// path is ever resolved by the kernel across more than one component.
//
// It reads only metadata: fstat on O_PATH descriptors, and the POSIX ACL
// xattr through a short-lived O_RDONLY|O_DIRECTORY descriptor of each
// directory (no getdents, no file contents).
type FDWalker struct {
	// Base is the directory that stands for "/". Production: "/". Tests use
	// a temporary directory; its own ancestors are not checked.
	Base string
	// RootUID is the UID trusted as "root". Production: 0. Tests set the
	// UID of the test user so they run unprivileged.
	RootUID uint32
	// ACLWritable overrides the ACL check (tests); nil reads the xattr.
	ACLWritable func(dirfd int) (bool, error)
	// MntID overrides the mount-ID lookup (tests); nil reads fdinfo.
	MntID func(fd int) (int, error)
}

// Walk implements PathWalker. p must be absolute and clean.
func (w *FDWalker) Walk(p string, rule TrustRule) (WalkResult, error) {
	if !cleanAbs(p) || p == "/" {
		return WalkResult{}, &WalkError{Code: CodeInvalidValue, Path: p}
	}
	base := w.Base
	if base == "" {
		base = "/"
	}
	cur, err := syscall.Open(base, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return WalkResult{}, &WalkError{Code: CodeBindUntrustedPath, Path: "/", Err: err}
	}
	defer func() { syscall.Close(cur) }() // O_PATH descriptor; close cannot lose data

	var curSt syscall.Stat_t
	if err := syscall.Fstat(cur, &curSt); err != nil {
		return WalkResult{}, &WalkError{Code: CodeBindUntrustedPath, Path: "/", Err: err}
	}
	comps := strings.Split(p[1:], "/")
	walked := ""
	for i, c := range comps {
		dirPath := walked
		if dirPath == "" {
			dirPath = "/"
		}
		walked += "/" + c
		next, err := syscall.Openat(cur, c, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err != nil {
			code := CodeBindUntrustedPath
			switch {
			case errors.Is(err, syscall.ENOENT):
				code = CodeBindSourceMissing
			case errors.Is(err, syscall.ENOTDIR):
				code = CodeBindSourceType
			}
			return WalkResult{}, &WalkError{Code: code, Path: walked, Err: err}
		}
		var nextSt syscall.Stat_t
		if err := syscall.Fstat(next, &nextSt); err != nil {
			syscall.Close(next)
			return WalkResult{}, &WalkError{Code: CodeBindUntrustedPath, Path: walked, Err: err}
		}
		// cur is an ancestor directory of the source: check it now that the
		// owner of the next component is known (C3).
		rule.at = dirPath
		if err := w.checkDir(cur, &curSt, i, nextSt.Uid, rule); err != nil {
			syscall.Close(next)
			return WalkResult{}, &WalkError{Code: CodeBindUntrustedPath, Path: dirPath, Err: err}
		}
		syscall.Close(cur)
		cur, curSt = next, nextSt

		switch fmtBits := curSt.Mode & syscall.S_IFMT; {
		case fmtBits == syscall.S_IFLNK:
			return WalkResult{}, &WalkError{Code: CodeBindSymlink, Path: walked}
		case i < len(comps)-1 && fmtBits != syscall.S_IFDIR:
			return WalkResult{}, &WalkError{Code: CodeBindSourceType, Path: walked}
		case i == len(comps)-1 && fmtBits != syscall.S_IFDIR && fmtBits != syscall.S_IFREG:
			return WalkResult{}, &WalkError{Code: CodeBindSourceType, Path: walked}
		}
	}
	defaultACL := false
	if rule.CheckLeaf {
		rule.at = walked
		if err := w.checkDir(cur, &curSt, len(comps), curSt.Uid, rule); err != nil {
			return WalkResult{}, &WalkError{Code: CodeBindUntrustedPath, Path: walked, Err: err}
		}
		if curSt.Mode&syscall.S_IFMT == syscall.S_IFDIR {
			if defaultACL, err = defaultACLFD(cur); err != nil {
				defaultACL = true // fail closed: nothing is created below
			}
		}
	}
	mnt := w.MntID
	if mnt == nil {
		mnt = fdMntID
	}
	id, err := mnt(cur)
	if err != nil {
		id = -1 // the cross-check then fails closed
	}
	return WalkResult{
		IsDir: curSt.Mode&syscall.S_IFMT == syscall.S_IFDIR, MntID: id, DefaultACL: defaultACL,
		Dev: uint64(curSt.Dev), Ino: curSt.Ino, Mode: curSt.Mode & 0o7777,
	}, nil
}

// checkDir applies owner, mode and ACL rules to an ancestor directory at the
// given depth ("/" = 0).
func (w *FDWalker) checkDir(fd int, st *syscall.Stat_t, depth int, nextUID uint32, rule TrustRule) error {
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return errors.New("not a directory")
	}
	isAdmin := func(uid uint32) bool { return rule.HasAdmin && uid == rule.AdminUID }
	ownerOK := st.Uid == w.RootUID || (rule.AdminFrom > 0 && depth >= rule.AdminFrom && isAdmin(st.Uid)) ||
		ownsAt(rule.Owners, st.Uid, rule.at, depth)
	if !ownerOK {
		return fmt.Errorf("owner %d not trusted", st.Uid)
	}
	if st.Mode&0o022 != 0 {
		sticky := st.Mode&syscall.S_ISVTX != 0
		nextOK := nextUID == w.RootUID || isAdmin(nextUID)
		if rule.NoSticky || !sticky || !nextOK {
			return errors.New("writable by group or others")
		}
	}
	acl := w.ACLWritable
	if acl == nil {
		acl = aclWritableFD
	}
	writable, err := acl(fd)
	if err != nil {
		return fmt.Errorf("acl: %w", err)
	}
	if writable {
		return errors.New("acl grants write")
	}
	return nil
}

// aclWritableFD reads system.posix_acl_access of the directory behind the
// O_PATH descriptor. syscall has no fgetxattr, so the attribute is read
// through the /proc/self/fd magic link of a fresh O_RDONLY|O_DIRECTORY
// descriptor opened relative to the checked one; the link resolves to
// exactly that open file, never to a path string.
func aclWritableFD(pathFD int) (bool, error) {
	fd, err := syscall.Openat(pathFD, ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false, fmt.Errorf("open directory: %w", err)
	}
	defer syscall.Close(fd) // read-only descriptor

	// The fresh descriptor must refer to the very directory that was
	// checked (G13).
	var want, got syscall.Stat_t
	if err := syscall.Fstat(pathFD, &want); err != nil {
		return false, fmt.Errorf("fstat checked directory: %w", err)
	}
	if err := syscall.Fstat(fd, &got); err != nil {
		return false, fmt.Errorf("fstat acl descriptor: %w", err)
	}
	if want.Dev != got.Dev || want.Ino != got.Ino {
		return false, errors.New("acl descriptor is not the checked directory")
	}

	buf := make([]byte, 4096)
	n, err := syscall.Getxattr("/proc/self/fd/"+strconv.Itoa(fd), "system.posix_acl_access", buf)
	switch {
	case errors.Is(err, syscall.ENODATA), errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.ENOTSUP):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("getxattr: %w", err)
	}
	return aclGrantsWrite(buf[:n])
}

// fdMntID reads the mount ID of fd from /proc/self/fdinfo.
func fdMntID(fd int) (int, error) {
	b, err := os.ReadFile("/proc/self/fdinfo/" + strconv.Itoa(fd))
	if err != nil {
		return -1, fmt.Errorf("read fdinfo: %w", err)
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			id, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return -1, fmt.Errorf("parse mnt_id: %w", err)
			}
			return id, nil
		}
	}
	return -1, errors.New("fdinfo without mnt_id")
}

// defaultACLFD reports whether the directory behind the O_PATH descriptor has
// a default ACL.
func defaultACLFD(pathFD int) (bool, error) {
	fd, err := syscall.Openat(pathFD, ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false, fmt.Errorf("open directory: %w", err)
	}
	defer syscall.Close(fd) // read-only descriptor
	return HasDefaultACL(fd)
}
