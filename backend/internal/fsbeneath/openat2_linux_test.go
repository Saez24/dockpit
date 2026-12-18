//go:build linux && !mips && !mipsle && !mips64 && !mips64le

package fsbeneath

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

const oPath = 0x200000

func openDir(t *testing.T, dir string) int {
	t.Helper()
	fd, err := syscall.Open(dir, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	return fd
}

// The kernel must refuse symlinks, escapes and mount crossings.
func TestOpenRefuses(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "dir")
	if err := errors.Join(os.MkdirAll(filepath.Join(dir, "sub"), 0o700),
		os.WriteFile(filepath.Join(dir, "sub", "file"), nil, 0o600),
		os.Symlink("sub", filepath.Join(dir, "link")),
		os.Symlink("sub/file", filepath.Join(dir, "filelink"))); err != nil {
		t.Fatal(err)
	}
	fd := openDir(t, dir)
	probe, err := Open(fd, "sub/file", oPath)
	if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EPERM) {
		t.Skip("openat2 not available")
	}
	if err != nil {
		t.Fatalf("Open(sub/file) error = %v", err)
	}
	syscall.Close(probe)

	root := openDir(t, "/")
	for _, c := range []struct {
		name  string
		dirfd int
		path  string
		flags int
		want  error
	}{
		{"symlink in the way", fd, "link/file", oPath, syscall.ELOOP},
		{"symlink as target", fd, "filelink", syscall.O_RDONLY, syscall.ELOOP},
		{"dot dot", fd, "..", oPath, syscall.EXDEV},
		{"dot dot inside", fd, "sub/../../dir", oPath, syscall.EXDEV},
		{"absolute", fd, "/etc", oPath, syscall.EXDEV},
		{"mount crossing", root, "proc/version", oPath, syscall.EXDEV},
	} {
		got, err := Open(c.dirfd, c.path, c.flags)
		if err == nil {
			syscall.Close(got)
		}
		if !errors.Is(err, c.want) {
			t.Errorf("%s: Open(%q) error = %v, want %v", c.name, c.path, err, c.want)
		}
	}

	// O_PATH|O_NOFOLLOW yields the link itself, never its target.
	link, err := Open(fd, "filelink", oPath|syscall.O_NOFOLLOW)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(link)
	var st syscall.Stat_t
	if err := syscall.Fstat(link, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFLNK {
		t.Errorf("trailing link: mode %o, %v; want a symlink", st.Mode, err)
	}
}

// Rmdir removes an empty directory only, and takes one component.
func TestRmdir(t *testing.T) {
	dir := t.TempDir()
	if err := errors.Join(os.MkdirAll(filepath.Join(dir, "full", "x"), 0o700),
		os.Mkdir(filepath.Join(dir, "empty"), 0o700), os.Symlink("empty", filepath.Join(dir, "link")),
		os.WriteFile(filepath.Join(dir, "file"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	fd := openDir(t, dir)
	for name, want := range map[string]error{
		"full": syscall.ENOTEMPTY, "link": syscall.ENOTDIR, "file": syscall.ENOTDIR,
		"full/x": syscall.EINVAL, "..": syscall.EINVAL, "": syscall.EINVAL,
	} {
		if err := Rmdir(fd, name); !errors.Is(err, want) {
			t.Errorf("Rmdir(%q) = %v, want %v", name, err, want)
		}
	}
	if err := Rmdir(fd, "empty"); err != nil {
		t.Errorf("Rmdir(empty) = %v", err)
	}
}
