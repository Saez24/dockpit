//go:build linux && !mips && !mipsle && !mips64 && !mips64le

// Package fsbeneath opens files below a directory descriptor with openat2(2),
// so that the kernel itself refuses symlinks, mount crossings and escapes.
// There is no fallback: without openat2 every call fails (fail closed).
package fsbeneath

import (
	"syscall"
	"unsafe"
)

// sysOpenat2 is the openat2 number of the generic syscall table, which every
// Linux port covered by the build constraint uses. The frozen syscall package
// does not define it.
const sysOpenat2 = 437

// RESOLVE_* flags of linux/openat2.h.
const (
	resolveNoXDev       = 0x01
	resolveNoMagiclinks = 0x02
	resolveNoSymlinks   = 0x04
	resolveBeneath      = 0x08
)

// openHow is struct open_how.
type openHow struct{ flags, mode, resolve uint64 }

// Open opens name below dirfd. name must be relative; the kernel rejects a
// result outside dirfd, any symlink on the way, any mount crossing and magic
// links. With O_PATH|O_NOFOLLOW a symlink as last component yields a
// descriptor of the link itself. No file is ever created.
func Open(dirfd int, name string, flags int) (int, error) {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return -1, err
	}
	how := openHow{
		flags:   uint64(flags | syscall.O_CLOEXEC),
		resolve: resolveBeneath | resolveNoSymlinks | resolveNoXDev | resolveNoMagiclinks,
	}
	fd, _, errno := syscall.Syscall6(sysOpenat2, uintptr(dirfd), uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}
