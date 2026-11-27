//go:build linux

package dockeredit

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func mkdirMode(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(p, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil { // umask-independent
		t.Fatal(err)
	}
}

// walkTree builds a temporary tree standing in for "/". The test user plays
// root (RootUID), so the owner checks run unprivileged.
func walkTree(t *testing.T) (*FDWalker, string) {
	t.Helper()
	base := t.TempDir()
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	mkdirMode(t, filepath.Join(base, "srv"), 0o755)
	mkdirMode(t, filepath.Join(base, "srv/data"), 0o755)
	if err := os.WriteFile(filepath.Join(base, "srv/data/file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mkdirMode(t, filepath.Join(base, "srv/gw"), 0o775)
	mkdirMode(t, filepath.Join(base, "srv/gw/x"), 0o755)
	mkdirMode(t, filepath.Join(base, "srv/open"), 0o777)
	mkdirMode(t, filepath.Join(base, "srv/open/x"), 0o755)
	mkdirMode(t, filepath.Join(base, "srv/sticky"), os.ModeSticky|0o777)
	mkdirMode(t, filepath.Join(base, "srv/sticky/x"), 0o755)
	if err := os.Symlink("data", filepath.Join(base, "srv/link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(base, "srv/data/fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &FDWalker{Base: base, RootUID: uint32(os.Getuid())}, base
}

func TestFDWalker(t *testing.T) {
	w, base := walkTree(t)
	sock, err := net.Listen("unix", filepath.Join(base, "srv/data/sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()

	tests := []struct {
		path  string
		rule  TrustRule
		code  string
		isDir bool
	}{
		{"/srv/data", TrustRule{}, "", true},
		{"/srv/data/file", TrustRule{}, "", false},
		{"/srv/gw", TrustRule{}, "", true}, // the source itself may be writable
		{"/srv/nope", TrustRule{}, CodeBindSourceMissing, false},
		{"/srv/link", TrustRule{}, CodeBindSymlink, false},
		{"/srv/link/file", TrustRule{}, CodeBindSymlink, false},
		{"/srv/data/fifo", TrustRule{}, CodeBindSourceType, false},
		{"/srv/data/sock", TrustRule{}, CodeBindSourceType, false},
		{"/srv/data/file/x", TrustRule{}, CodeBindSourceType, false},
		{"/srv/gw/x", TrustRule{}, CodeBindUntrustedPath, false},
		{"/srv/open/x", TrustRule{}, CodeBindUntrustedPath, false},
		{"/srv/sticky/x", TrustRule{}, "", true},
		{"/srv/sticky/x", TrustRule{NoSticky: true}, CodeBindUntrustedPath, false},
	}
	for _, tc := range tests {
		res, err := w.Walk(tc.path, tc.rule)
		got := ""
		var we *WalkError
		if errors.As(err, &we) {
			got = we.Code
		} else if err != nil {
			t.Fatalf("Walk(%q) err = %v, want *WalkError", tc.path, err)
		}
		if got != tc.code {
			t.Errorf("Walk(%q, %+v) = %q (%v), want %q", tc.path, tc.rule, got, err, tc.code)
			continue
		}
		if err == nil && (res.IsDir != tc.isDir || res.MntID < 0) {
			t.Errorf("Walk(%q) = %+v, want IsDir=%v and a mount id", tc.path, res, tc.isDir)
		}
	}
}

func TestFDWalkerOwnersAndACL(t *testing.T) {
	w, _ := walkTree(t)
	me := uint32(os.Getuid())

	// Every directory owned by someone other than "root".
	foreign := &FDWalker{Base: w.Base, RootUID: me + 1}
	if _, err := foreign.Walk("/srv/data", TrustRule{}); !isWalkCode(err, CodeBindUntrustedPath) {
		t.Errorf("foreign-owned ancestors: err = %v", err)
	}
	// Admin ownership counts only from AdminFrom on.
	adm := &FDWalker{Base: w.Base, RootUID: me + 1}
	if _, err := adm.Walk("/srv/data", TrustRule{AdminUID: me, HasAdmin: true, AdminFrom: 1}); !isWalkCode(err, CodeBindUntrustedPath) {
		t.Errorf("admin-owned / accepted: err = %v", err)
	}

	// Sticky directory: the next component must belong to root or the admin.
	var st syscall.Stat_t
	st.Mode = syscall.S_IFDIR | 0o1777
	st.Uid = me
	if err := w.checkDir(-1, &st, 1, me+7, TrustRule{}); err == nil {
		t.Error("sticky dir with foreign next component accepted")
	}
	noACL := &FDWalker{RootUID: me, ACLWritable: func(int) (bool, error) { return false, nil }}
	if err := noACL.checkDir(-1, &st, 1, me+7, TrustRule{AdminUID: me + 7, HasAdmin: true}); err != nil {
		t.Errorf("sticky dir with admin-owned next component: %v", err)
	}

	// ACL with a write grant on an ancestor.
	aclW := &FDWalker{Base: w.Base, RootUID: me, ACLWritable: func(int) (bool, error) { return true, nil }}
	if _, err := aclW.Walk("/srv/data", TrustRule{}); !isWalkCode(err, CodeBindUntrustedPath) {
		t.Errorf("acl write grant: err = %v", err)
	}
	aclErr := &FDWalker{Base: w.Base, RootUID: me, ACLWritable: func(int) (bool, error) { return false, errACL }}
	if _, err := aclErr.Walk("/srv/data", TrustRule{}); !isWalkCode(err, CodeBindUntrustedPath) {
		t.Errorf("acl read error: err = %v, want fail closed", err)
	}
}

func isWalkCode(err error, code string) bool {
	var we *WalkError
	return errors.As(err, &we) && we.Code == code
}

// TestOPathConstant pins oPath to the kernel's O_PATH (G13): the value on
// the supported architectures, and the behaviour — an O_PATH descriptor can
// be opened without read permission and cannot be read from.
func TestOPathConstant(t *testing.T) {
	switch runtime.GOARCH {
	case "amd64", "arm64", "386", "arm", "riscv64", "ppc64le", "s390x", "loong64":
		if oPath != 0x200000 {
			t.Fatalf("oPath = %#x, want 0x200000 on %s", oPath, runtime.GOARCH)
		}
	}
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Open(p, oPath|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open with oPath: %v (not O_PATH?)", err)
	}
	defer syscall.Close(fd)
	if _, err := syscall.Read(fd, make([]byte, 1)); !errors.Is(err, syscall.EBADF) {
		t.Errorf("read on oPath descriptor: err = %v, want EBADF", err)
	}
}

func TestACLWritableFDRealDirectory(t *testing.T) {
	dir := t.TempDir()
	fd, err := syscall.Open(dir, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	writable, err := aclWritableFD(fd)
	if err != nil || writable {
		t.Errorf("aclWritableFD(plain temp dir) = %v, %v, want false, nil", writable, err)
	}
}
