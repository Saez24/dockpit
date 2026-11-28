package imagepull

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Space limits (spec §6.3). The 10 GiB cap is a constant on purpose (F-2);
// factor and reserve are rules of thumb (E-3).
const (
	maxPullBytes  = 10 << 30
	growthNum     = 5 // growth factor 2.5 = 5/2 (compressed + unpacked)
	growthDen     = 2
	startHeadroom = 1 << 30
	minReserve    = 2 << 30
	maxReserve    = 20 << 30
)

// ContainerdRoot is the containerd root on Debian (spec §6.3). A different
// root in /etc/containerd/config.toml is not read (F-5).
const ContainerdRoot = "/var/lib/containerd"

// FSStat is the free and total size of a file system in bytes.
type FSStat struct {
	Avail uint64
	Size  uint64
}

// Dir is an open directory descriptor whose file system can be measured.
type Dir interface {
	Statfs() (FSStat, error)
	Close() error
}

// SpaceProbe opens directories for space measurement. Production uses
// [LinuxSpace]; tests use fakes.
type SpaceProbe interface {
	OpenDir(path string) (Dir, error)
}

// errSpaceUnknown reports a storage location that cannot be measured.
var errSpaceUnknown = errors.New("docker storage location unknown")

// reserve is R = max(2 GiB, 5 % of the file system), at most 20 GiB.
func reserve(size uint64) uint64 {
	return min(max(minReserve, size/20), maxReserve)
}

// validRootDir reports whether DockerRootDir is absolute and clean (IP-14).
func validRootDir(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.Contains(p, "..")
}

// watched is one measured directory with its state at the start.
type watched struct {
	path    string
	dir     Dir
	start   FSStat
	reserve uint64
}

// openSpace opens DockerRootDir (and the containerd root for the
// containerd store) and reads the start values. Any failure is
// errSpaceUnknown (fail closed, F-5); opened descriptors are closed then.
func openSpace(probe SpaceProbe, info Info) ([]*watched, error) {
	if !validRootDir(info.DockerRootDir) {
		return nil, fmt.Errorf("%w: DockerRootDir %q not absolute and clean", errSpaceUnknown, info.DockerRootDir)
	}
	paths := []string{info.DockerRootDir}
	if info.containerdStore() {
		paths = append(paths, ContainerdRoot)
	}
	var out []*watched
	for _, p := range paths {
		d, err := probe.OpenDir(p)
		if err != nil {
			closeAll(out)
			return nil, fmt.Errorf("%w: open %s: %w", errSpaceUnknown, p, err)
		}
		st, err := d.Statfs()
		if err != nil {
			_ = d.Close() // read-only descriptor
			closeAll(out)
			return nil, fmt.Errorf("%w: statfs %s: %w", errSpaceUnknown, p, err)
		}
		out = append(out, &watched{path: p, dir: d, start: st, reserve: reserve(st.Size)})
	}
	return out, nil
}

func closeAll(ws []*watched) {
	for _, w := range ws {
		_ = w.dir.Close() // read-only descriptor; nothing to flush
	}
}

// startOK reports avail >= R + 1 GiB on every file system.
func startOK(ws []*watched) bool {
	for _, w := range ws {
		if w.start.Avail < w.reserve+startHeadroom {
			return false
		}
	}
	return true
}

// growthOK reports availStart >= R + 2.5 x sumTotal on every file system.
func growthOK(ws []*watched, sumTotal int64) bool {
	need := uint64(sumTotal) / growthDen * growthNum
	for _, w := range ws {
		if w.start.Avail < w.reserve+need {
			return false
		}
	}
	return true
}

// liveCheck measures again: errInsufficientSpace if avail < R anywhere,
// errSizeLimit if any file system lost more than 2.5 x 10 GiB since the
// start (IP-5, applies with or without stream totals).
func liveCheck(ws []*watched) error {
	for _, w := range ws {
		st, err := w.dir.Statfs()
		if err != nil {
			return fmt.Errorf("%w: statfs %s: %w", errInsufficientSpace, w.path, err)
		}
		if st.Avail < w.reserve {
			return errInsufficientSpace
		}
		if w.start.Avail > st.Avail && w.start.Avail-st.Avail > maxPullBytes/growthDen*growthNum {
			return errSizeLimit
		}
	}
	return nil
}
