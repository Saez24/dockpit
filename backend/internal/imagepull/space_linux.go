//go:build linux

package imagepull

import (
	"fmt"
	"syscall"
)

// oPath is O_PATH on every Linux architecture Go supports; the syscall
// package does not export it.
const oPath = 0x200000

// LinuxSpace opens directories with O_PATH|O_DIRECTORY|O_CLOEXEC and
// measures them with fstatfs (spec §6.3). fstatfs belongs to @file-system
// within @system-service, so the unit needs no change (spec §12).
type LinuxSpace struct{}

// OpenDir implements SpaceProbe.
func (LinuxSpace) OpenDir(path string) (Dir, error) {
	fd, err := syscall.Open(path, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return linuxDir(fd), nil
}

type linuxDir int

func (d linuxDir) Statfs() (FSStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(int(d), &st); err != nil {
		return FSStat{}, fmt.Errorf("fstatfs: %w", err)
	}
	if st.Bsize <= 0 {
		return FSStat{}, fmt.Errorf("fstatfs: block size %d", st.Bsize)
	}
	bs := uint64(st.Bsize)
	return FSStat{Avail: st.Bavail * bs, Size: st.Blocks * bs}, nil
}

func (d linuxDir) Close() error { return syscall.Close(int(d)) }
