package dockeredit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

// fakeWalker accepts every path unless listed in fail, and reports the mount
// ID the helper's view (self) has for it.
type fakeWalker struct {
	self  *MountTable
	fail  map[string]string // path -> violation code
	rules map[string]TrustRule
}

func (w *fakeWalker) Walk(p string, rule TrustRule) (WalkResult, error) {
	if w.rules != nil {
		w.rules[p] = rule
	}
	if code, ok := w.fail[p]; ok {
		return WalkResult{}, &WalkError{Code: code, Path: p}
	}
	m, ok := w.self.MountFor(p)
	if !ok {
		return WalkResult{MntID: -1}, nil
	}
	return WalkResult{IsDir: true, MntID: m.ID}, nil
}

var baseHost = []string{
	"1 0 8:1 / / rw - ext4 /dev/sda1 rw",
	"2 1 0:20 / /proc rw - proc proc rw",
	"3 1 0:21 / /sys rw - sysfs sysfs rw",
	"4 1 0:5 / /dev rw - devtmpfs udev rw",
	"5 1 0:25 / /run rw - tmpfs tmpfs rw",
	"6 1 8:17 / /srv rw - ext4 /dev/sdb1 rw",
	"7 1 8:33 / /home rw - ext4 /dev/sdc1 rw",
}

var testAccounts = PasswdFile{
	"anna":   {Name: "anna", UID: 1000, Home: "/home/anna"},
	"ben":    {Name: "ben", UID: 1001, Home: "/home/ben"},
	"svc":    {Name: "svc", UID: 999, Home: "/home/svc"},
	"big":    {Name: "big", UID: 70000, Home: "/home/big"},
	"odd":    {Name: "odd", UID: 1002, Home: "/srv/odd"},
	"nobody": {Name: "nobody", UID: 65534, Home: "/home/nobody"},
}

func bindEnv(t testing.TB, extra ...string) (*BindEnv, *fakeWalker) {
	t.Helper()
	host := mustTable(t, append(append([]string{}, baseHost...), extra...)...)
	w := &fakeWalker{self: host, fail: map[string]string{}, rules: map[string]TrustRule{}}
	env := &BindEnv{
		Host: host, Self: host, Roots: []string{"/srv", "/mnt", "/media", "/home"},
		Admin: "anna", Accounts: testAccounts, LoginDefs: DefaultLoginDefs, Walker: w,
		DockerRootDir: "/var/lib/docker", Resolve: noSymlinks,
	}
	mustPrepare(t, env)
	return env, w
}

// noSymlinks is a Resolve for hosts without symlinked deny paths.
func noSymlinks(p string) (string, error) { return p, nil }

func mustPrepare(t testing.TB, env *BindEnv) {
	t.Helper()
	if env.DockerRootDir == "" {
		env.DockerRootDir = "/var/lib/docker"
	}
	if env.Resolve == nil {
		env.Resolve = noSymlinks
	}
	if err := env.Prepare(); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
}

func TestCheckBindIdentity(t *testing.T) {
	tests := []struct {
		name   string
		extra  []string
		source string
		code   string // "" = accepted
	}{
		{"plain srv", nil, "/srv/x", ""},
		{"root itself", nil, "/", CodeBindNotUnderRoot},
		{"srvx is not srv", nil, "/srvx/data", CodeBindNotUnderRoot},
		{"dotdot", nil, "/srv/../etc", CodeInvalidValue},
		{"etc directly", nil, "/etc", CodeBindNotUnderRoot},
		{"root bound under mnt", []string{"8 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw"}, "/mnt/host/etc", CodeBindDenied},
		{"whole root via alias", []string{"8 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw"}, "/mnt/host", CodeBindDenied},
		{"var is parent of deny entries", []string{"8 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw"}, "/mnt/host/var", CodeBindDenied},
		{"harmless dir on root fs", []string{"8 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw"}, "/mnt/host/data", ""},
		{"run bound under mnt", []string{"8 1 0:25 / /mnt/run rw - tmpfs tmpfs rw"}, "/mnt/run", CodeBindDenied},
		{"rbind of root with submounts", []string{"8 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw", "9 8 0:20 / /mnt/host/proc rw - proc proc rw"}, "/mnt/host/data", ""},
		{"rbind of root, source contains proc", []string{"8 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw", "9 8 0:5 / /mnt/host/x/dev rw - devtmpfs udev rw"}, "/mnt/host/x", CodeBindDeniedSubmount},
		{"run subdir bound", []string{"8 1 0:25 /docker /mnt/d rw - tmpfs tmpfs rw"}, "/mnt/d/x", CodeBindDenied},
		{"docker socket by name", []string{"8 6 0:25 /docker.sock /srv/docker.sock rw - tmpfs tmpfs rw"}, "/srv/docker.sock", CodeBindDenied},
		{"proc submount", []string{"8 6 0:40 / /srv/data/p rw - proc proc rw"}, "/srv/data", CodeBindDeniedSubmount},
		{"etc submount", []string{"8 6 8:1 /etc /srv/data/e rw - ext4 /dev/sda1 rw"}, "/srv/data", CodeBindDeniedSubmount},
		{"harmless submount", []string{"8 6 8:49 / /srv/data/disk rw - ext4 /dev/sdd1 rw"}, "/srv/data", ""},
		{"sysfs source", []string{"8 1 0:41 / /mnt/sys rw - sysfs sysfs rw"}, "/mnt/sys/class", CodeBindDenied},
		{"home alias via mnt", []string{"8 1 8:33 / /mnt/h rw - ext4 /dev/sdc1 rw"}, "/mnt/h/anna/media", CodeBindDenied},
		{"home literal", nil, "/home/anna/media", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, _ := bindEnv(t, tc.extra...)
			_, v := CheckBind(env, tc.source)
			got := ""
			if v != nil {
				got = v.Code
			}
			if got != tc.code {
				t.Errorf("CheckBind(%q) = %q, want %q", tc.source, got, tc.code)
			}
		})
	}
}

func TestCheckBindBtrfs(t *testing.T) {
	host := mustTable(t,
		"1 0 0:30 /@ / rw - btrfs /dev/sda2 rw",
		"2 1 0:30 / /mnt/pool rw - btrfs /dev/sda2 rw",
	)
	env := &BindEnv{Host: host, Self: host, Roots: []string{"/mnt"}, Walker: &fakeWalker{self: host}}
	mustPrepare(t, env)
	for src, want := range map[string]string{
		"/mnt/pool/@/etc":  CodeBindDenied,
		"/mnt/pool":        CodeBindDenied, // contains the root subvolume
		"/mnt/pool/@":      CodeBindDenied,
		"/mnt/pool/data":   "",
		"/mnt/pool/@/data": "",
	} {
		_, v := CheckBind(env, src)
		got := ""
		if v != nil {
			got = v.Code
		}
		if got != want {
			t.Errorf("CheckBind(%q) = %q, want %q", src, got, want)
		}
	}
}

func TestCheckBindEveryDenyEntry(t *testing.T) {
	// Single root file system plus an alias of it: every deny entry is
	// reachable through /mnt/alias.
	host := mustTable(t, "1 0 8:1 / / rw - ext4 /dev/sda1 rw", "8 1 8:1 / /mnt/alias rw - ext4 /dev/sda1 rw")
	env := &BindEnv{Host: host, Self: host, Roots: []string{"/mnt"}, Walker: &fakeWalker{self: host}}
	mustPrepare(t, env)
	for _, p := range HardDenyPaths() {
		src := "/mnt/alias" + p
		if _, v := CheckBind(env, src); v == nil || v.Code != CodeBindDenied {
			t.Errorf("CheckBind(%q) = %v, want %s", src, v, CodeBindDenied)
		}
	}
}

func TestCheckBindDockerRootDir(t *testing.T) {
	env, _ := bindEnv(t)
	env.DockerRootDir = "/srv/docker"
	mustPrepare(t, env)
	for src, want := range map[string]string{"/srv/docker/volumes/x": CodeBindDenied, "/srv": CodeBindDenied, "/srv/data": ""} {
		_, v := CheckBind(env, src)
		got := ""
		if v != nil {
			got = v.Code
		}
		if got != want {
			t.Errorf("CheckBind(%q) = %q, want %q", src, got, want)
		}
	}
}

func TestCheckBindWalkErrorsAndCrossCheck(t *testing.T) {
	env, w := bindEnv(t)
	w.fail["/srv/link"] = CodeBindSymlink
	w.fail["/srv/fifo"] = CodeBindSourceType
	w.fail["/srv/nope"] = CodeBindSourceMissing
	w.fail["/srv/shared/x"] = CodeBindUntrustedPath
	for src, want := range map[string]string{
		"/srv/link": CodeBindSymlink, "/srv/fifo": CodeBindSourceType,
		"/srv/nope": CodeBindSourceMissing, "/srv/shared/x": CodeBindUntrustedPath,
	} {
		if _, v := CheckBind(env, src); v == nil || v.Code != want {
			t.Errorf("CheckBind(%q) = %v, want %s", src, v, want)
		}
	}

	// The helper sees a different device behind /srv than the host.
	env.Self = mustTable(t, "1 0 8:1 / / rw - ext4 /dev/sda1 rw", "6 1 8:99 / /srv rw - ext4 /dev/sdx rw")
	w.self = env.Self
	if _, v := CheckBind(env, "/srv/x"); v == nil || v.Code != CodeBindIdentityMismatch {
		t.Errorf("cross-check: CheckBind = %v, want %s", v, CodeBindIdentityMismatch)
	}
	env.Self = nil
	if _, v := CheckBind(env, "/srv/x"); v == nil || v.Code != CodeBindIdentityMismatch {
		t.Errorf("no self table: CheckBind = %v, want fail closed", v)
	}
}

func TestCheckBindHome(t *testing.T) {
	tests := []struct {
		admin, source, code string
	}{
		{"anna", "/home", CodeBindHomeTooBroad},
		{"anna", "/home/anna", CodeBindHomeTooBroad},
		{"anna", "/home/anna/media", ""},
		{"anna", "/home/anna/media/movies", ""},
		{"ben", "/home/anna/media", CodeBindHomeForeign},
		{"anna", "/home/big/x", CodeBindHomeOwner},
		{"anna", "/home/odd/x", CodeBindHomeOwner},
		{"anna", "/home/svc/x", CodeBindHomeOwner},
		{"anna", "/home/ghost/x", CodeBindHomeOwner},
		{"anna", "/home/nobody/x", CodeBindHomeOwner},
		{"anna", "/home/Anna/x", CodeBindHomeOwner},
		{"anna", "/home/anna/.ssh", CodeBindHomeDotfile},
		{"anna", "/home/anna/media/.git", CodeBindHomeDotfile},
		{"anna", "/home/anna/.config/app", CodeBindHomeDotfile},
	}
	for _, tc := range tests {
		env, w := bindEnv(t)
		env.Admin = tc.admin
		_, v := CheckBind(env, tc.source)
		got := ""
		if v != nil {
			got = v.Code
		}
		if got != tc.code {
			t.Errorf("admin %s: CheckBind(%q) = %q, want %q", tc.admin, tc.source, got, tc.code)
		}
		if tc.code == "" {
			r := w.rules[tc.source]
			if want := (TrustRule{AdminUID: 1000, HasAdmin: true, AdminFrom: 2, NoSticky: true}); !reflect.DeepEqual(r, want) {
				t.Errorf("CheckBind(%q) walked with %+v, want %+v", tc.source, r, want)
			}
		}
	}

	env, _ := bindEnv(t)
	env.LoginDefs = LoginDefs{UIDMin: 1000, UIDMax: 999 + 1} // anna (1000) still inside
	if _, v := CheckBind(env, "/home/anna/x"); v != nil {
		t.Errorf("UID at the range edge: %v", v)
	}
	env.LoginDefs = LoginDefs{UIDMin: 1001, UIDMax: 60000}
	if _, v := CheckBind(env, "/home/anna/x"); v == nil || v.Code != CodeBindHomeOwner {
		t.Errorf("UID below UID_MIN: %v, want %s", v, CodeBindHomeOwner)
	}
	if !DefaultReadOnly("/home/anna/x") || DefaultReadOnly("/srv/x") {
		t.Error("DefaultReadOnly: want true only under /home")
	}
}

func TestTrustedRoots(t *testing.T) {
	host := mustTable(t, baseHost...)
	w := &fakeWalker{self: host, fail: map[string]string{"/mnt": CodeBindUntrustedPath}}
	var buf bytes.Buffer
	kept, dropped := TrustedRoots(slog.New(slog.NewTextHandler(&buf, nil)), []string{"/srv", "/mnt", "/media"}, w)
	if strings.Join(kept, ",") != "/srv,/media" || strings.Join(dropped, ",") != "/mnt" {
		t.Errorf("TrustedRoots = %v / %v", kept, dropped)
	}
	if !strings.Contains(buf.String(), "bind root dropped") || !strings.Contains(buf.String(), "root=/mnt") {
		t.Errorf("dropped root not logged: %q", buf.String())
	}
}

func TestCheckVolumeOptions(t *testing.T) {
	tests := []struct {
		driver string
		opts   map[string]string
		dev    string
		code   string
	}{
		{"local", nil, "", ""},
		{"local", map[string]string{"type": "none", "o": "bind", "device": "/etc"}, "/etc", ""},
		{"local", map[string]string{"type": "nfs", "o": "addr=1.2.3.4", "device": ":/x"}, "", CodeVolumeDriver},
		{"local", map[string]string{"type": "none", "o": "bind"}, "", CodeVolumeDriver},
		{"rclone", nil, "", CodeVolumeDriver},
	}
	for _, tc := range tests {
		dev, code := CheckVolumeOptions(tc.driver, tc.opts)
		if dev != tc.dev || code != tc.code {
			t.Errorf("CheckVolumeOptions(%s, %v) = %q, %q, want %q, %q", tc.driver, tc.opts, dev, code, tc.dev, tc.code)
		}
	}
	// A bind device of /etc must then fail the bind rules.
	env, _ := bindEnv(t)
	if _, v := CheckBind(env, "/etc"); v == nil {
		t.Error("volume device /etc accepted")
	}
}

func TestACLGrantsWrite(t *testing.T) {
	acl := func(entries ...[3]uint32) []byte {
		b := binary.LittleEndian.AppendUint32(nil, 2)
		for _, e := range entries {
			b = binary.LittleEndian.AppendUint16(b, uint16(e[0]))
			b = binary.LittleEndian.AppendUint16(b, uint16(e[1]))
			b = binary.LittleEndian.AppendUint32(b, e[2])
		}
		return b
	}
	tests := []struct {
		name string
		b    []byte
		want bool
		err  bool
	}{
		{"base only", acl([3]uint32{0x01, 7, 0}, [3]uint32{0x04, 5, 0}, [3]uint32{0x20, 5, 0}), false, false},
		{"named user rwx", acl([3]uint32{0x01, 7, 0}, [3]uint32{0x02, 7, 1000}), true, false},
		{"named group r-x", acl([3]uint32{0x08, 5, 100}), false, false},
		{"mask rw", acl([3]uint32{0x10, 6, 0}), true, false},
		{"other w (mode bits cover it)", acl([3]uint32{0x20, 2, 0}), false, false},
		{"bad version", []byte{1, 0, 0, 0}, false, true},
		{"truncated", acl([3]uint32{0x02, 7, 1})[:9], false, true},
	}
	for _, tc := range tests {
		got, err := aclGrantsWrite(tc.b)
		if got != tc.want || (err != nil) != tc.err {
			t.Errorf("%s: aclGrantsWrite = %v, %v, want %v, err=%v", tc.name, got, err, tc.want, tc.err)
		}
	}
}

func TestAccountsParsing(t *testing.T) {
	pw, err := ParsePasswd(strings.NewReader("root:x:0:0:root:/root:/bin/bash\nanna:x:1000:1000:Anna:/home/anna:/bin/bash\nbroken\nanna:x:1:1::/tmp:/bin/sh\n+nis::::::\n"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := pw.LookupAccount("anna")
	if err != nil || a.UID != 1000 || a.Home != "/home/anna" {
		t.Errorf("LookupAccount(anna) = %+v, %v", a, err)
	}
	if _, err := pw.LookupAccount("broken"); err == nil {
		t.Error("broken line produced an account")
	}
	d, err := ParseLoginDefs(strings.NewReader("# c\nUID_MIN\t 2000\nUID_MAX 3000\nGID_MIN 5\n"))
	if err != nil || d != (LoginDefs{2000, 3000}) {
		t.Errorf("ParseLoginDefs = %+v, %v", d, err)
	}
	if _, err := ParseLoginDefs(strings.NewReader("UID_MIN 5000\nUID_MAX 10\n")); err == nil {
		t.Error("inverted UID range accepted")
	}
}

// FuzzBindPath: no accepted source may, after Clean, lie under a deny path
// or above one — checked on the identity, which equals the path on a single
// root file system and is shifted by an alias bind of "/" under /mnt/host.
func FuzzBindPath(f *testing.F) {
	for _, s := range []string{"/srv/x", "/mnt/host/etc", "/mnt/host", "/home/anna/media", "/srv/../etc", "/media/a b", "/mnt/host/var/lib", "/mnt/host/home/anna/x"} {
		f.Add(s)
	}
	host := mustTable(f,
		"1 0 8:1 / / rw - ext4 /dev/sda1 rw",
		"2 1 8:1 / /mnt/host rw - ext4 /dev/sda1 rw",
	)
	env := &BindEnv{
		Host: host, Self: host, Roots: []string{"/srv", "/mnt", "/media", "/home"},
		Admin: "anna", Accounts: testAccounts, LoginDefs: DefaultLoginDefs, Walker: &fakeWalker{self: host},
		DockerRootDir: "/var/lib/docker", Resolve: noSymlinks,
	}
	mustPrepare(f, env)
	f.Fuzz(func(t *testing.T, src string) {
		res, v := CheckBind(env, src)
		if v != nil {
			return
		}
		if path.Clean(src) != src {
			t.Fatalf("unclean source %q accepted", src)
		}
		root := res.Identity.Root
		if root == "/" {
			t.Fatalf("source %q with identity / accepted", src)
		}
		for _, d := range append(HardDenyPaths(), "/home") {
			if d == "/home" && underPath(src, "/home") {
				if root == "/home" || root == "/home/anna" {
					t.Fatalf("whole home %q accepted", src)
				}
				continue
			}
			if underPath(root, d) || underPath(d, root) {
				t.Fatalf("source %q (identity %s) overlaps deny path %s", src, root, d)
			}
		}
	})
}

func TestPrepare(t *testing.T) {
	host := mustTable(t, baseHost...)
	tests := []struct {
		name    string
		rootDir string
		resolve func(string) (string, error)
		ok      bool
	}{
		{"ok", "/var/lib/docker", noSymlinks, true},
		{"missing deny path skipped", "/var/lib/docker", func(p string) (string, error) {
			if p == "/lib32" {
				return "", &fs.PathError{Op: "lstat", Path: p, Err: syscall.ENOENT}
			}
			return p, nil
		}, true},
		{"empty docker root", "", noSymlinks, false},
		{"unclean docker root", "/var/lib/docker/", noSymlinks, false},
		{"relative docker root", "docker", noSymlinks, false},
		{"resolve error", "/var/lib/docker", func(p string) (string, error) {
			return "", &fs.PathError{Op: "lstat", Path: p, Err: syscall.EACCES}
		}, false},
		{"resolve loop", "/var/lib/docker", func(p string) (string, error) {
			return "", &fs.PathError{Op: "lstat", Path: p, Err: syscall.ELOOP}
		}, false},
	}
	for _, tc := range tests {
		env := &BindEnv{Host: host, Self: host, Walker: &fakeWalker{self: host}, DockerRootDir: tc.rootDir, Resolve: tc.resolve}
		err := env.Prepare()
		if (err == nil) != tc.ok {
			t.Errorf("%s: Prepare() err = %v, want ok=%v", tc.name, err, tc.ok)
		}
		if err != nil && !errors.Is(err, ErrEditUnsupported) {
			t.Errorf("%s: Prepare() err = %v, want ErrEditUnsupported", tc.name, err)
		}
	}
	unprepared := &BindEnv{Host: host, Self: host, Roots: []string{"/srv"}, Walker: &fakeWalker{self: host}}
	if _, v := CheckBind(unprepared, "/srv/x"); v == nil || v.Code != CodeEditUnsupported {
		t.Errorf("unprepared env: CheckBind = %v, want %s", v, CodeEditUnsupported)
	}
}

func TestPrepareResolvesSymlinkedDenyPaths(t *testing.T) {
	// /etc is a symlink to /srv/sys-etc (root-controlled): both identities
	// are denied, so the real location cannot be bound either.
	env, _ := bindEnv(t)
	env.Resolve = func(p string) (string, error) {
		if p == "/etc" {
			return "/srv/sys-etc", nil
		}
		return p, nil
	}
	mustPrepare(t, env)
	for src, want := range map[string]string{"/srv/sys-etc/ssh": CodeBindDenied, "/srv": CodeBindDenied, "/srv/data": ""} {
		_, v := CheckBind(env, src)
		got := ""
		if v != nil {
			got = v.Code
		}
		if got != want {
			t.Errorf("CheckBind(%q) = %q, want %q", src, got, want)
		}
	}
}

func TestCheckBindPseudoFS(t *testing.T) {
	for _, fstype := range []string{"overlay", "rpc_pipefs", "nfsd", "ramfs", "proc"} {
		env, _ := bindEnv(t, "8 6 0:77 / /srv/x rw - "+fstype+" none rw")
		if _, v := CheckBind(env, "/srv/x/y"); v == nil || v.Code != CodeBindDenied {
			t.Errorf("%s as source: CheckBind = %v, want %s", fstype, v, CodeBindDenied)
		}
		if _, v := CheckBind(env, "/srv"); v == nil || v.Code != CodeBindDeniedSubmount {
			t.Errorf("%s as submount: CheckBind = %v, want %s", fstype, v, CodeBindDeniedSubmount)
		}
	}
}

// BenchmarkCheckBindLargeMountinfo pins F4: 20 000 mounts × 64 binds must
// stay far below the preview budget.
func BenchmarkCheckBindLargeMountinfo(b *testing.B) {
	lines := append([]string{}, baseHost...)
	for i := range maxMountinfoLines - len(baseHost) {
		lines = append(lines, fmt.Sprintf("%d 6 0:%d / /srv/m%d rw - ext4 /dev/x rw", 100+i, 100+i, i))
	}
	host := mustTable(b, lines...)
	env := &BindEnv{Host: host, Self: host, Roots: []string{"/srv"}, Walker: &fakeWalker{self: host}}
	mustPrepare(b, env)
	for b.Loop() {
		for i := range 64 {
			_, _ = CheckBind(env, fmt.Sprintf("/srv/m%d/data", i))
		}
	}
}
