package dockeredit

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// testGuard is the production deny list minus what contains the test's
// temporary directory (/tmp is denied in production).
func testGuard(t *testing.T, tmp string, secretRoots ...string) *hostEnvGuard {
	t.Helper()
	g := &hostEnvGuard{secretRoots: secretRoots, rootUID: uint32(os.Getuid()), anchor: tmp} // the test user plays root
	for _, d := range defaultHostEnvDenied() {
		if !underPath(tmp, d) {
			g.denied = append(g.denied, d)
		}
	}
	return g
}

// readFile runs the production path without the goroutine wrapper.
func readFile(g *hostEnvGuard, projectDir, rel string) (HostEnvFile, error) {
	target, _, err := g.resolve("", projectDir, rel)
	if err != nil {
		return HostEnvFile{}, err
	}
	contents, err := readHostEnvFile(g, target)
	if err != nil {
		return HostEnvFile{}, err
	}
	return HostEnvFile{Contents: contents, Name: target.name, Secret: target.secret}, nil
}

func mustWrite(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

type readCase struct {
	name     string
	dir, rel string
	want     error // nil = success
	contents string
	file     string // expected Name
}

func runReadCases(t *testing.T, g *hostEnvGuard, tests []readCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readFile(g, tt.dir, tt.rel)
			if tt.want == nil {
				if err != nil || got.Contents != tt.contents || got.Name != tt.file {
					t.Fatalf("read(%q, %q) = %q (%d bytes), %v; want %q, %q", tt.dir, tt.rel, got.Name, len(got.Contents), err, tt.file, tt.contents)
				}
				return
			}
			if !errors.Is(err, tt.want) || got != (HostEnvFile{}) {
				t.Errorf("read(%q, %q) = %+v, %v; want %v", tt.dir, tt.rel, got, err, tt.want)
			}
		})
	}
}

func TestReadHostEnvFileInProject(t *testing.T) {
	base := realTempDir(t)
	project := filepath.Join(base, "project")
	sibling := filepath.Join(base, "sibling")
	for _, d := range []string{filepath.Join(project, "sub"), filepath.Join(project, "dir"), sibling} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, filepath.Join(project, "ok.env"), "A=1\n")
	mustWrite(t, filepath.Join(project, "sub", "ok.env"), "B=2\n")
	mustWrite(t, filepath.Join(project, "big.env"), strings.Repeat("A=1\n", MaxHostEnvFileBytes/4+1))
	mustWrite(t, filepath.Join(project, "exact.env"), strings.Repeat("#", MaxHostEnvFileBytes))
	mustWrite(t, filepath.Join(project, "nul.env"), "A=1\x00\n")
	mustWrite(t, filepath.Join(project, "bin.env"), "A=\xff\xfe\n")
	mustWrite(t, filepath.Join(sibling, "x.env"), "X=1\n")
	mustWrite(t, filepath.Join(base, "outside.env"), "O=1\n")
	mustSymlink(t, filepath.Join(project, "ok.env"), filepath.Join(project, "link.env"))
	mustSymlink(t, filepath.Join(base, "outside.env"), filepath.Join(project, "out.env"))
	mustSymlink(t, sibling, filepath.Join(project, "siblinglink"))
	mustSymlink(t, "/proc", filepath.Join(project, "procdir"))
	mustSymlink(t, "..", filepath.Join(project, "up"))
	mustSymlink(t, project, filepath.Join(base, "projectlink"))
	// M1: a hard link to a file outside the project, and one inside it.
	if err := os.Link(filepath.Join(base, "outside.env"), filepath.Join(project, "hard.env")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(project, "ok.env"), filepath.Join(project, "hard-in.env")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(project, "fifo.env"), 0o600); err != nil {
		t.Fatal(err)
	}

	runReadCases(t, testGuard(t, base), []readCase{
		{"regular", project, "sub/ok.env", nil, "B=2\n", "sub/ok.env"},
		{"exactly the limit", project, "exact.env", nil, strings.Repeat("#", MaxHostEnvFileBytes), "exact.env"},
		{"too large", project, "big.env", ErrHostEnvRejected, "", ""},
		{"nul byte", project, "nul.env", ErrHostEnvRejected, "", ""},
		{"invalid utf-8", project, "bin.env", ErrHostEnvRejected, "", ""},
		{"symlink at end", project, "link.env", ErrHostEnvRejected, "", ""},
		{"symlink at end to outside", project, "out.env", ErrHostEnvRejected, "", ""},
		{"intermediate symlink to sibling dir", project, "siblinglink/x.env", ErrHostEnvRejected, "", ""},
		{"intermediate symlink into /proc", project, "procdir/self/status", ErrHostEnvRejected, "", ""},
		{"intermediate symlink upwards", project, "up/outside.env", ErrHostEnvRejected, "", ""},
		{"project directory is a symlink", filepath.Join(base, "projectlink"), "sub/ok.env", ErrHostEnvRejected, "", ""},
		{"hard link to a file outside", project, "hard.env", ErrHostEnvRejected, "", ""},
		{"hard link inside, both names refused", project, "hard-in.env", ErrHostEnvRejected, "", ""},
		{"original of a hard link", project, "ok.env", ErrHostEnvRejected, "", ""},
		{"dot dot escape, no secret root", project, "../outside.env", ErrHostEnvOutside, "", ""},
		{"dot dot into sibling, no secret root", project, "../sibling/x.env", ErrHostEnvOutside, "", ""},
		{"dot dot via subdir is not clean", project, "sub/../../outside.env", ErrHostEnvRejected, "", ""},
		{"absolute rel", project, filepath.Join(project, "ok.env"), ErrHostEnvRejected, "", ""},
		{"unclean rel", project, "sub/../ok.env", ErrHostEnvRejected, "", ""},
		{"fifo", project, "fifo.env", ErrHostEnvRejected, "", ""},
		{"directory", project, "dir", ErrHostEnvRejected, "", ""},
		{"project itself", project, "sub/..", ErrHostEnvRejected, "", ""},
		{"missing", project, "none.env", ErrHostEnvMissing, "", ""},
		{"missing project", filepath.Join(base, "nope"), "ok.env", ErrHostEnvRejected, "", ""},
		{"parent is a file", project, "bin.env/x", ErrHostEnvRejected, "", ""},
		{"relative project", "project", "ok.env", ErrHostEnvRejected, "", ""},
		{"unclean project", project + "/sub/..", "ok.env", ErrHostEnvRejected, "", ""},
		{"root project", "/", "etc/passwd", ErrHostEnvRejected, "", ""},
	})
}

func TestReadHostEnvFileSecretRoot(t *testing.T) {
	base := realTempDir(t)
	project := filepath.Join(base, "compose", "webapps")
	secrets := filepath.Join(base, "compose", "secrets")
	other := filepath.Join(base, "compose", "other")
	mustWrite(t, filepath.Join(project, "docker-compose.yml"), "x")
	mustWrite(t, filepath.Join(secrets, "finoro.env"), "TOKEN=1\n")
	mustWrite(t, filepath.Join(secrets, "nested", "n.env"), "N=1\n")
	mustWrite(t, filepath.Join(other, "x.env"), "X=1\n")
	mustWrite(t, filepath.Join(base, "compose", "secrets2", "x.env"), "X=1\n")
	mustSymlink(t, other, filepath.Join(secrets, "lnk"))
	mustSymlink(t, filepath.Join(secrets, "finoro.env"), filepath.Join(secrets, "alias.env"))
	if err := os.Link(filepath.Join(other, "x.env"), filepath.Join(secrets, "hard.env")); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, secrets, filepath.Join(base, "compose", "secretlink"))
	mustWrite(t, filepath.Join(project, "in.env"), "I=1\n")

	g := testGuard(t, base, secrets)
	runReadCases(t, g, []readCase{
		{"webapps example", project, "../secrets/finoro.env", nil, "TOKEN=1\n", "finoro.env"},
		{"nested below the root", project, "../secrets/nested/n.env", nil, "N=1\n", "nested/n.env"},
		{"project files still work", project, "in.env", nil, "I=1\n", "in.env"},
		{"missing in the root", project, "../secrets/none.env", ErrHostEnvMissing, "", ""},
		{"sibling directory is not approved", project, "../other/x.env", ErrHostEnvOutside, "", ""},
		{"textual prefix is not the root", project, "../secrets2/x.env", ErrHostEnvOutside, "", ""},
		{"the root itself", project, "../secrets", ErrHostEnvOutside, "", ""},
		{"above the root", project, "../../compose/x.env", ErrHostEnvOutside, "", ""},
		{"escape from the root via dot dot", project, "../secrets/../other/x.env", ErrHostEnvRejected, "", ""},
		{"escape from the root via symlink", project, "../secrets/lnk/x.env", ErrHostEnvRejected, "", ""},
		{"symlink at end in the root", project, "../secrets/alias.env", ErrHostEnvRejected, "", ""},
		{"hard link in the root", project, "../secrets/hard.env", ErrHostEnvRejected, "", ""},
		{"project directory in a symlinked tree", filepath.Join(base, "compose", "secretlink"), "finoro.env", ErrHostEnvRejected, "", ""},
	})

	// Roots not set: the same reference is outside.
	runReadCases(t, testGuard(t, base), []readCase{
		{"no roots configured", project, "../secrets/finoro.env", ErrHostEnvOutside, "", ""},
		{"no roots configured, project file", project, "in.env", nil, "I=1\n", "in.env"},
	})

	// A secret root that is a symlink is refused when it is opened.
	runReadCases(t, testGuard(t, base, filepath.Join(base, "compose", "secretlink")), []readCase{
		{"secret root is a symlink", project, "../secretlink/finoro.env", ErrHostEnvRejected, "", ""},
	})
}

func TestReadHostEnvFileOverlap(t *testing.T) {
	base := realTempDir(t)
	secrets := filepath.Join(base, "secrets")
	inner := filepath.Join(secrets, "app") // project inside the secret root
	mustWrite(t, filepath.Join(inner, "own.env"), "OWN=1\n")
	mustWrite(t, filepath.Join(secrets, "shared.env"), "SHARED=1\n")
	outer := filepath.Join(base, "proj") // secret root inside the project
	mustWrite(t, filepath.Join(outer, "sec", "x.env"), "X=1\n")

	runReadCases(t, testGuard(t, base, secrets), []readCase{
		{"project inside the root: own file via the project", inner, "own.env", nil, "OWN=1\n", "own.env"},
		{"project inside the root: shared file via the root", inner, "../shared.env", nil, "SHARED=1\n", "shared.env"},
	})
	// The project directory is tried first, so a root inside it changes nothing.
	runReadCases(t, testGuard(t, base, filepath.Join(outer, "sec")), []readCase{
		{"root inside the project: project wins", outer, "sec/x.env", nil, "X=1\n", "sec/x.env"},
	})
}

func TestResolveLongestRootWins(t *testing.T) {
	// Policy validation rejects nested roots; resolve stays unambiguous anyway.
	g := &hostEnvGuard{denied: defaultHostEnvDenied(), secretRoots: []string{"/mnt/s", "/mnt/s/deep"}}
	got, _, err := g.resolve("", "/mnt/p", "../s/deep/x.env")
	if err != nil || got != (hostEnvTarget{base: "/mnt/s/deep", name: "x.env", secret: true}) {
		t.Errorf("resolve() = %+v, %v; want the longest root", got, err)
	}
}

func TestHostEnvDeniedPaths(t *testing.T) {
	g := &hostEnvGuard{denied: defaultHostEnvDenied()}
	denied := []string{
		"/", "/proc", "/proc/self", "/sys/kernel", "/dev", "/dev/shm", "/run/dockpit", "/var/run/x", "/etc", "/etc/dockpit",
		"/etc/ssh", "/etc/credstore", "/boot", "/BOOT", "/Boot/config", "/usr", "/usr/local/emhttp", "/root", "/root/.ssh",
		"/var/lib", "/var/lib/dockpit", "/var/lib/dockpit-helper", "/var/lib/docker/volumes", "/var/lib/systemd",
		"/var/lib/private", "/var/lib/samba/private", "/var/backups", "/var/local/emhttp", "/var/local/emhttp/x",
		"/tmp", "/tmp/p", "/var/tmp/p", "/opt/p", "/bin", "/sbin/x", "/lib/x", "/lib64/x", "/lib32", "/libx32",
	}
	for _, dir := range denied {
		if _, _, err := g.resolve("", dir, "a.env"); !errors.Is(err, ErrHostEnvRejected) {
			t.Errorf("resolve(%q, a.env) error = %v, want %v", dir, err, ErrHostEnvRejected)
		}
	}
	// A project directory outside the list must not reach into it through rel.
	for _, p := range [][2]string{{"/mnt/p", "../../etc/shadow"}, {"/mnt/p", "../../usr/x"}, {"/mnt/p", "../../var/lib/x"}} {
		if _, _, err := g.resolve("", p[0], p[1]); !errors.Is(err, ErrHostEnvRejected) {
			t.Errorf("resolve(%q, %q) error = %v, want %v", p[0], p[1], err, ErrHostEnvRejected)
		}
	}
	for _, dir := range []string{"/mnt/user/appdata/compose/webapps", "/home/u/p", "/srv/p", "/runtime/p", "/etcetera/p", "/var/libx/p", "/boots/p", "/media/p"} {
		if _, _, err := g.resolve("", dir, "a/b.env"); err != nil {
			t.Errorf("resolve(%q) error = %v, want an allowed directory", dir, err)
		}
	}
}

func TestHostEnvRelValidation(t *testing.T) {
	g := &hostEnvGuard{denied: defaultHostEnvDenied()}
	for _, rel := range []string{
		"", ".", "/a", "a/..", "./a", "a//b", "a/", "a\x00b", "a\nb", "a\u202eb", "a\u200bb", "a\ufeffb",
		strings.Repeat("a", 4097), "a\xffb",
	} {
		if _, _, err := g.resolve("", "/mnt/p", rel); !errors.Is(err, ErrHostEnvRejected) {
			t.Errorf("resolve(/mnt/p, %q) error = %v, want %v", rel, err, ErrHostEnvRejected)
		}
	}
	for _, dir := range []string{"/mnt/p\u202e", "/mnt/p\x00", "/mnt/p\u2066x"} {
		if _, _, err := g.resolve("", dir, "a.env"); !errors.Is(err, ErrHostEnvRejected) {
			t.Errorf("resolve(%q) error = %v, want %v", dir, err, ErrHostEnvRejected)
		}
	}
}

func TestValidSecretRoot(t *testing.T) {
	for _, r := range []string{"/mnt/user/appdata/secrets", "/srv/secrets", "/home/u/secrets", "/mnt/user", "/media/disk"} {
		if !ValidSecretRoot(r) {
			t.Errorf("ValidSecretRoot(%q) = false, want true", r)
		}
	}
	for _, r := range []string{
		"", "/", "secrets", "/mnt", "/srv", "/media", "/home", "/home/u", "/home/u/.ssh", "/home/u/.config/s", "/home/.hidden/s", "/home/u/s/.git", "/a//b", "/a/../b", "/a/", "/a/./b", "/mnt/a:b", "/mnt/a,b", "/etc", "/etc/secrets", "/var", "/var/lib",
		"/var/lib/x", "/usr/local", "/tmp/s", "/BOOT/s", "/root", "/opt/s", "/proc", "/mnt/s\u202e", "/mnt/s\x00",
	} {
		if ValidSecretRoot(r) {
			t.Errorf("ValidSecretRoot(%q) = true, want false", r)
		}
	}
}

func TestPolicySecretRoots(t *testing.T) {
	check := func(roots ...string) error {
		p := DefaultPolicy()
		p.SecretRoots = roots
		return p.validate()
	}
	if err := check("/mnt/user/appdata/secrets", "/srv/secrets"); err != nil {
		t.Errorf("valid secretRoots rejected: %v", err)
	}
	if err := check(); err != nil {
		t.Errorf("empty secretRoots rejected: %v", err)
	}
	for name, roots := range map[string][]string{
		"duplicate":   {"/srv/s", "/srv/s"},
		"nested":      {"/srv/s", "/srv/s/deep"},
		"nested rev":  {"/srv/s/deep", "/srv/s"},
		"root":        {"/"},
		"denied":      {"/etc/dockpit"},
		"relative":    {"srv/s"},
		"unclean":     {"/srv/../s"},
		"ancestor":    {"/var"},
		"too many":    {"/a1", "/a2", "/a3", "/a4", "/a5", "/a6", "/a7", "/a8", "/a9"},
		"bidi":        {"/srv/s\u202e"},
		"temp":        {"/tmp/secrets"},
		"nested late": {"/srv/a", "/srv/ab", "/srv/a/b"},
		"colon":       {"/srv/a:b"},
		"parent dots": {"/srv/.."},
	} {
		if err := check(roots...); err == nil {
			t.Errorf("secretRoots %s %q accepted", name, roots)
		}
	}
	// Siblings with a common textual prefix do not nest.
	if err := check("/srv/a", "/srv/ab"); err != nil {
		t.Errorf("sibling roots rejected: %v", err)
	}
}

func FuzzHostEnvTarget(f *testing.F) {
	for _, s := range [][2]string{{"/p", "a.env"}, {"/etc", "shadow"}, {"/", "a"}, {"/p", "../x"}, {"/p", "../s/x"}, {"/p/../q", "a"}, {"/BOOT", "a"}, {"/p", "a\x00"}, {"/p", ".."}, {"/0", "."}} {
		f.Add(s[0], s[1])
	}
	g := &hostEnvGuard{denied: defaultHostEnvDenied(), secretRoots: []string{"/s"}}
	f.Fuzz(func(t *testing.T, dir, rel string) {
		got, _, err := g.resolve("", dir, rel)
		if err != nil {
			return
		}
		joined := path.Join(dir, rel)
		inProject := got.base == dir
		inRoot := got.base == "/s"
		if !(inProject || inRoot) || !path.IsAbs(dir) || dir == "/" || path.Clean(dir) != dir || path.Clean(rel) != rel ||
			path.IsAbs(rel) || path.Join(got.base, got.name) != joined || !filepath.IsLocal(got.name) ||
			g.isDenied(joined) || g.isDenied(dir) || g.isDenied(got.base) {
			t.Fatalf("resolve(%q, %q) = %+v accepted an unsafe target", dir, rel, got)
		}
	})
}

func TestHostEnvReaderHangingFileSystem(t *testing.T) {
	block := make(chan struct{})
	var calls atomic.Int32
	g := hostEnvGuard{denied: defaultHostEnvDenied()}
	r := newHostEnvReader(30*time.Millisecond, g, func(*hostEnvGuard, hostEnvTarget) (string, error) {
		calls.Add(1)
		<-block
		return "late", nil
	})
	if _, err := r.Read(t.Context(), "", "/srv/p", "a.env"); !errors.Is(err, ErrHostEnvRejected) {
		t.Fatalf("hanging read error = %v, want %v", err, ErrHostEnvRejected)
	}
	// The old read still hangs: the next one is refused at once, no new goroutine.
	start := time.Now()
	if _, err := r.Read(t.Context(), "", "/srv/p", "b.env"); !errors.Is(err, ErrHostEnvRejected) || time.Since(start) > 20*time.Millisecond {
		t.Errorf("second read error = %v after %v, want an immediate %v", err, time.Since(start), ErrHostEnvRejected)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("read started %d times while one hung, want 1", n)
	}
	close(block)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := r.Read(t.Context(), "", "/srv/p", "c.env"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slot never freed after the hung read ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestHostEnvReaderValidatesAndHonoursContext(t *testing.T) {
	var called atomic.Bool
	g := hostEnvGuard{denied: defaultHostEnvDenied(), secretRoots: []string{"/srv/s"}}
	r := newHostEnvReader(time.Second, g, func(*hostEnvGuard, hostEnvTarget) (string, error) {
		called.Store(true)
		return "x", nil
	})
	if _, err := r.Read(t.Context(), "", "/etc", "passwd"); !errors.Is(err, ErrHostEnvRejected) || called.Load() {
		t.Errorf("denied directory: error %v, read called %v", err, called.Load())
	}
	if _, err := r.Read(t.Context(), "", "/srv/p", "../x"); !errors.Is(err, ErrHostEnvOutside) || called.Load() {
		t.Errorf("escape outside every root: error %v, read called %v", err, called.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Read(ctx, "", "/srv/p", "a.env"); !errors.Is(err, context.Canceled) || called.Load() {
		t.Errorf("cancelled context: error %v, read called %v", err, called.Load())
	}
	got, err := r.Read(t.Context(), "", "/srv/p", "../s/a.env")
	if err != nil || got != (HostEnvFile{Contents: "x", Name: "a.env", Secret: true}) {
		t.Errorf("Read() = %+v, %v; want the name relative to the secret root", got, err)
	}

	blocked := make(chan struct{})
	defer close(blocked)
	r = newHostEnvReader(time.Minute, g, func(*hostEnvGuard, hostEnvTarget) (string, error) { <-blocked; return "", nil })
	ctx, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := r.Read(ctx, "", "/srv/p", "a.env"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("deadline during hung read: error = %v", err)
	}
}

func TestNewHostEnvReaderDeniesTemp(t *testing.T) {
	// The production list closes /tmp: a project below it is refused.
	read, _ := NewHostEnvReaders(nil, []string{filepath.Join(os.TempDir(), "secrets")}, nil, nil, nil, nil)
	if _, err := read(t.Context(), "", filepath.Join(os.TempDir(), "p"), "a.env"); !errors.Is(err, ErrHostEnvRejected) {
		t.Errorf("project below the temp directory: error = %v, want %v", err, ErrHostEnvRejected)
	}
}

func TestReadHostEnvFileHidesDetails(t *testing.T) {
	dir := realTempDir(t)
	mustWrite(t, filepath.Join(dir, "secret-sentinel.env"), "secret-sentinel\xff")
	r := newHostEnvReader(time.Second, *testGuard(t, dir), readHostEnvFile)
	_, err := r.Read(t.Context(), "", dir, "secret-sentinel.env")
	if err == nil || strings.Contains(err.Error(), "secret-sentinel") || strings.Contains(err.Error(), dir) {
		t.Fatalf("error %v leaks path or contents", err)
	}
}

func TestAuditBoundEnvFiles(t *testing.T) {
	ev := AuditEvent{Operation: "stack_import", EnvFiles: []string{"a.env", "a.env", "", "b\xff.env", strings.Repeat("x", 5000)}, EnvFilesRejected: -3, EnvFilesSecret: -1}
	ev.Bound()
	if len(ev.EnvFiles) != 3 || len(ev.EnvFiles[2]) > maxPathLen || ev.EnvFilesDropped != 0 || ev.EnvFilesRejected != 0 || ev.EnvFilesSecret != 0 {
		t.Errorf("Bound() EnvFiles = %q dropped %d rejected %d, want 3 bounded paths", ev.EnvFiles, ev.EnvFilesDropped, ev.EnvFilesRejected)
	}
	many := AuditEvent{Operation: "stack_import", EnvFilesRejected: 4}
	for i := range MaxAuditPaths + 5 {
		many.EnvFiles = append(many.EnvFiles, "f"+strconv.Itoa(i)+".env")
	}
	many.Bound()
	if len(many.EnvFiles) != MaxAuditPaths || many.EnvFilesDropped != 5 || many.EnvFilesRejected != 4 {
		t.Errorf("Bound() kept %d, dropped %d, rejected %d, want %d, 5 and 4", len(many.EnvFiles), many.EnvFilesDropped, many.EnvFilesRejected, MaxAuditPaths)
	}
}

func TestReadHostEnvFileSecretRootPermissions(t *testing.T) {
	base := realTempDir(t)
	me := uint32(os.Getuid())
	project := filepath.Join(base, "project")
	mustWrite(t, filepath.Join(project, "in.env"), "I=1\n")
	secrets := filepath.Join(base, "secrets")
	mustWrite(t, filepath.Join(secrets, "a.env"), "A=1\n")
	mustWrite(t, filepath.Join(secrets, "sub", "b.env"), "B=1\n")
	chmod := func(p string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	g := testGuard(t, base, secrets)

	runReadCases(t, g, []readCase{
		{"private root", project, "../secrets/a.env", nil, "A=1\n", "a.env"},
		{"private subdirectory", project, "../secrets/sub/b.env", nil, "B=1\n", "sub/b.env"},
	})

	// Permissions changed after the start check: the next read notices.
	chmod(secrets, 0o777)
	runReadCases(t, g, []readCase{{"root writable by others", project, "../secrets/a.env", ErrHostEnvRejected, "", ""}})
	chmod(secrets, 0o770)
	runReadCases(t, g, []readCase{{"root writable by the group", project, "../secrets/a.env", ErrHostEnvRejected, "", ""}})
	chmod(secrets, os.ModeSticky|0o777)
	runReadCases(t, g, []readCase{{"root with the sticky exception", project, "../secrets/a.env", ErrHostEnvRejected, "", ""}})
	chmod(secrets, 0o755)
	runReadCases(t, g, []readCase{{"root restored", project, "../secrets/a.env", nil, "A=1\n", "a.env"}})

	chmod(filepath.Join(secrets, "sub"), 0o777)
	runReadCases(t, g, []readCase{
		{"intermediate directory writable", project, "../secrets/sub/b.env", ErrHostEnvRejected, "", ""},
		{"files above it stay readable", project, "../secrets/a.env", nil, "A=1\n", "a.env"},
	})
	chmod(filepath.Join(secrets, "sub"), 0o700)

	// A foreign owner: the root must belong to the trusted UID.
	foreign := testGuard(t, base, secrets)
	foreign.rootUID = me + 1
	runReadCases(t, foreign, []readCase{
		{"root owned by another user", project, "../secrets/a.env", ErrHostEnvRejected, "", ""},
		{"project directory ownership is not checked", project, "in.env", nil, "I=1\n", "in.env"},
	})
}

func TestHostEnvFileSourceFlag(t *testing.T) {
	base := realTempDir(t)
	mustWrite(t, filepath.Join(base, "project", "in.env"), "I=1\n")
	mustWrite(t, filepath.Join(base, "secrets", "s.env"), "S=1\n")
	g := testGuard(t, base, filepath.Join(base, "secrets"))
	in, err1 := readFile(g, filepath.Join(base, "project"), "in.env")
	sec, err2 := readFile(g, filepath.Join(base, "project"), "../secrets/s.env")
	if err1 != nil || err2 != nil || in.Secret || !sec.Secret {
		t.Errorf("Secret flags: project %+v (%v), secret %+v (%v)", in, err1, sec, err2)
	}
}

func TestTrustedSecretRoots(t *testing.T) {
	w, _ := walkTree(t)
	me := uint32(os.Getuid())
	roots := []string{"/srv/data", "/srv/open", "/srv/gw", "/srv/sticky", "/srv/data/file", "/srv/missing", "/srv/link"}
	var buf bytes.Buffer
	kept, dropped := TrustedSecretRoots(slog.New(slog.NewTextHandler(&buf, nil)), roots, nil, w)
	if strings.Join(kept, ",") != "/srv/data" || len(dropped) != len(roots)-1 {
		t.Errorf("TrustedSecretRoots = %v / %v, want only /srv/data kept", kept, dropped)
	}
	if !strings.Contains(buf.String(), "secret root dropped") || strings.Contains(buf.String(), "bind root dropped") {
		t.Errorf("log text = %q, want %q", buf.String(), "secret root dropped")
	}
	// The same writable directories are fine as bind roots: only the leaf rule is new.
	bindKept, _ := TrustedRoots(nil, []string{"/srv/open", "/srv/gw"}, w)
	if len(bindKept) != 2 {
		t.Errorf("TrustedRoots kept %v, want the writable leaves (their ancestors are fine)", bindKept)
	}

	foreign := &FDWalker{Base: w.Base, RootUID: me + 1}
	if kept, _ := TrustedSecretRoots(nil, []string{"/srv/data"}, nil, foreign); len(kept) != 0 {
		t.Errorf("foreign owner kept: %v", kept)
	}
	acl := &FDWalker{Base: w.Base, RootUID: me, ACLWritable: func(int) (bool, error) { return true, nil }}
	if kept, _ := TrustedSecretRoots(nil, []string{"/srv/data"}, nil, acl); len(kept) != 0 {
		t.Errorf("write ACL kept: %v", kept)
	}
	errACL := &FDWalker{Base: w.Base, RootUID: me, ACLWritable: func(int) (bool, error) { return false, errors.New("unreadable") }}
	if kept, _ := TrustedSecretRoots(nil, []string{"/srv/data"}, nil, errACL); len(kept) != 0 {
		t.Errorf("unreadable ACL kept: %v", kept)
	}
}

const ownerHome = "/home/saez"

func ownerRule(at string, owners ...SecretOwner) TrustRule {
	return TrustRule{CheckLeaf: true, NoSticky: true, Owners: owners, at: at}
}

// dirStat fabricates the stat of a directory (the test user cannot chown).
func dirStat(uid uint32, mode uint32) *syscall.Stat_t {
	return &syscall.Stat_t{Uid: uid, Mode: syscall.S_IFDIR | mode}
}

func TestCheckDirOwners(t *testing.T) {
	saez := SecretOwner{Name: "saez", UID: 1000, Home: ownerHome}
	noACL := &FDWalker{RootUID: 0, ACLWritable: func(int) (bool, error) { return false, nil }}
	aclW := &FDWalker{RootUID: 0, ACLWritable: func(int) (bool, error) { return true, nil }}
	tests := []struct {
		name  string
		w     *FDWalker
		st    *syscall.Stat_t
		depth int
		rule  TrustRule
		ok    bool
	}{
		{"root owns everything", noACL, dirStat(0, 0o755), 4, ownerRule("/home/saez/c"), true},
		{"owner below the home", noACL, dirStat(1000, 0o755), 4, ownerRule("/home/saez/compose/secrets", saez), true},
		{"owner 0700", noACL, dirStat(1000, 0o700), 3, ownerRule("/home/saez/compose", saez), true},
		{"the home itself, depth 2", noACL, dirStat(1000, 0o755), 2, ownerRule(ownerHome, saez), true},
		{"/home owned by the owner (depth 1)", noACL, dirStat(1000, 0o755), 1, ownerRule("/home", saez), false},
		{"/ owned by the owner (depth 0)", noACL, dirStat(1000, 0o755), 0, ownerRule("/", saez), false},
		{"owner not configured", noACL, dirStat(1000, 0o755), 4, ownerRule("/home/saez/c"), false},
		{"another user", noACL, dirStat(1001, 0o755), 4, ownerRule("/home/saez/c", saez), false},
		{"owner outside the home", noACL, dirStat(1000, 0o755), 3, ownerRule("/mnt/user/secrets", saez), false},
		{"textual home prefix", noACL, dirStat(1000, 0o755), 3, ownerRule("/home/saezx/c", saez), false},
		{"another owner's home", noACL, dirStat(1000, 0o755), 3, ownerRule("/home/anna/c", saez), false},
		{"owner 0775", noACL, dirStat(1000, 0o775), 4, ownerRule("/home/saez/c", saez), false},
		{"owner 0757", noACL, dirStat(1000, 0o757), 4, ownerRule("/home/saez/c", saez), false},
		{"owner sticky 1777", noACL, dirStat(1000, 0o1777), 4, ownerRule("/home/saez/c", saez), false},
		{"owner with a write ACL", aclW, dirStat(1000, 0o755), 4, ownerRule("/home/saez/c", saez), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.w.checkDir(-1, tt.st, tt.depth, tt.st.Uid, tt.rule); (err == nil) != tt.ok {
				t.Errorf("checkDir() = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func TestTrustedSecretRootsOwnerTopLevelStaysRoot(t *testing.T) {
	// Every directory of the test tree belongs to the test user. Naming that
	// user as the owner must not help: "/" and "/srv" (depth < 2) are root's.
	w, _ := walkTree(t)
	me := uint32(os.Getuid())
	w.RootUID = me + 1
	owners := []SecretOwner{{Name: "x", UID: me, Home: "/srv"}}
	var buf bytes.Buffer
	kept, dropped := TrustedSecretRoots(slog.New(slog.NewTextHandler(&buf, nil)), []string{"/srv/data"}, owners, w)
	if len(kept) != 0 || len(dropped) != 1 || !strings.Contains(buf.String(), "owner") {
		t.Errorf("TrustedSecretRoots = %v / %v, log %q; want the root dropped for its owner", kept, dropped, buf.String())
	}
}

func fakeLookup(users map[string]SecretOwner) UserLookup {
	return func(name string) (uint32, string, error) {
		u, ok := users[name]
		if !ok {
			return 0, "", errors.New("unknown user " + name)
		}
		return u.UID, u.Home, nil
	}
}

func TestResolveSecretOwners(t *testing.T) {
	lookup := fakeLookup(map[string]SecretOwner{
		"saez": {UID: 1000, Home: "/home/saez"}, "anna": {UID: 1500, Home: "/home/anna"}, "zero": {UID: 0, Home: "/home/zero"},
		"sys": {UID: 999, Home: "/home/sys"}, "nobodyish": {UID: 65534, Home: "/home/nobodyish"}, "big": {UID: 1 << 20, Home: "/home/big"},
		"elsewhere": {UID: 1100, Home: "/srv/elsewhere"}, "other": {UID: 1200, Home: "/home/someone"}, "edge": {UID: 65533, Home: "/home/edge"},
		"plain": {UID: 1300, Home: "/home/plain"},
	})
	var buf bytes.Buffer
	got := ResolveSecretOwners(slog.New(slog.NewTextHandler(&buf, nil)),
		[]string{"saez", "zero", "sys", "nobodyish", "big", "elsewhere", "other", "ghost", "Anna", "nobody", "", "anna", "edge", "plain"}, lookup,
		func(n string) bool { return n != "plain" })
	want := []SecretOwner{{"saez", 1000, "/home/saez"}, {"anna", 1500, "/home/anna"}, {"edge", 65533, "/home/edge"}}
	if !slices.Equal(got, want) {
		t.Errorf("ResolveSecretOwners = %v, want %v", got, want)
	}
	for _, reason := range []string{"uid outside the user range", "lookup failed", "invalid name", "home is not", "not an admin group member"} {
		if !strings.Contains(buf.String(), reason) {
			t.Errorf("log lacks reason %q: %s", reason, buf.String())
		}
	}
	if got := ResolveSecretOwners(nil, nil, lookup, nil); len(got) != 0 {
		t.Errorf("no names resolved to %v", got)
	}
	// Without a group check nobody counts as an admin (fail closed).
	if got := ResolveSecretOwners(nil, []string{"saez"}, lookup, nil); len(got) != 0 {
		t.Errorf("no names resolved to %v", got)
	}
}

func TestRequireProtectedHardlinks(t *testing.T) {
	owners := []SecretOwner{{Name: "saez", UID: 1000, Home: "/home/saez"}}
	dir := t.TempDir()
	tests := []struct {
		name  string
		value *string // nil: the file does not exist
		keep  bool
	}{
		{"enabled", new("1\n"), true},
		{"disabled", new("0\n"), false},
		{"unexpected value", new("2\n"), false},
		{"empty", new(""), false},
		{"unreadable", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(dir, tt.name)
			if tt.value != nil {
				mustWrite(t, file, *tt.value)
			}
			var buf bytes.Buffer
			got := RequireProtectedHardlinks(slog.New(slog.NewTextHandler(&buf, nil)), owners, file)
			if kept := slices.Equal(got, owners); kept != tt.keep || (!tt.keep && len(got) != 0) {
				t.Errorf("RequireProtectedHardlinks = %v, want kept %t", got, tt.keep)
			}
			if logged := strings.Contains(buf.String(), "secret root owner dropped"); logged == tt.keep {
				t.Errorf("log = %q", buf.String())
			}
		})
	}
}

func TestLookupUserWithoutShell(t *testing.T) {
	// os/user reads the passwd database in-process; root exists everywhere
	// and is never accepted as an owner.
	uid, _, err := LookupUser("root")
	if err != nil || uid != 0 {
		t.Fatalf("LookupUser(root) = %d, %v", uid, err)
	}
	if got := ResolveSecretOwners(nil, []string{"root"}, LookupUser, func(string) bool { return true }); len(got) != 0 {
		t.Errorf("root accepted as owner: %v", got)
	}
	if _, _, err := LookupUser("no-such-user-zz"); err == nil {
		t.Error("LookupUser of an unknown name succeeded")
	}
}

func TestPolicySecretRootOwners(t *testing.T) {
	check := func(owners ...string) error {
		p := DefaultPolicy()
		p.SecretRootOwners = owners
		return p.validate()
	}
	if err := check("saez", "anna", "bob_1", "x-y"); err != nil {
		t.Errorf("valid owners rejected: %v", err)
	}
	if err := check(); err != nil {
		t.Errorf("no owners rejected: %v", err)
	}
	for name, owners := range map[string][]string{
		"duplicate": {"saez", "saez"}, "too many": {"a", "b", "c", "d", "e"}, "upper case": {"Anna"}, "empty": {""},
		"space": {"a b"}, "path": {"../x"}, "slash": {"a/b"}, "shell": {"a;b"}, "dollar": {"$(id)"}, "leading digit": {"1a"},
		"leading dash": {"-a"}, "too long": {strings.Repeat("a", 33)}, "service account": {"nobody"}, "dockpit": {"dockpit"},
		"newline": {"a\nb"}, "bidi": {"a‮b"}, "non ascii": {"josé"},
	} {
		if err := check(owners...); err == nil {
			t.Errorf("secretRootOwners %s %q accepted", name, owners)
		}
	}
}

func FuzzSecretOwnerName(f *testing.F) {
	for _, s := range []string{"saez", "root", "nobody", "", "Anna", "a b", "../x", "a\x00", "a‮b", strings.Repeat("a", 33), "_x-1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, n string) {
		if !ValidSecretOwnerName(n) {
			return
		}
		if len(n) == 0 || len(n) > 32 || serviceAccounts[n] {
			t.Fatalf("ValidSecretOwnerName(%q) accepted a bad name", n)
		}
		for i := 0; i < len(n); i++ {
			c := n[i]
			ok := c == '_' || c == '-' && i > 0 || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' && i > 0
			if !ok {
				t.Fatalf("ValidSecretOwnerName(%q) accepted byte %q at %d", n, c, i)
			}
		}
	})
}

// TestReadHostEnvFileOwnerHome plays the sudo admin: the test user owns every
// directory below the anchor, the "root" UID is another one, and the home is
// the one the owner list names.
func TestReadHostEnvFileOwnerHome(t *testing.T) {
	anchor := realTempDir(t)
	me := uint32(os.Getuid())
	home := filepath.Join(anchor, "home", "saez")
	project := filepath.Join(home, "compose", "webapps")
	secrets := filepath.Join(home, "compose", "secrets")
	mustWrite(t, filepath.Join(project, "docker-compose.yml"), "x")
	mustWrite(t, filepath.Join(secrets, "finoro.env"), "TOKEN=1\n") // owner:owner 0600
	mustWrite(t, filepath.Join(secrets, "open.env"), "T=1\n")
	if err := os.Chmod(filepath.Join(secrets, "open.env"), 0o666); err != nil {
		t.Fatal(err)
	}
	chmod := func(p string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	guard := func(owners ...SecretOwner) *hostEnvGuard {
		g := testGuard(t, anchor, secrets)
		g.rootUID, g.owners, g.anchor = me+1, owners, filepath.Join(anchor, "home")
		g.lookup = func(string) (uint32, string, error) { return me, home, nil }
		g.isAdmin = func(string) bool { return true }
		return g
	}
	saez := SecretOwner{Name: "saez", UID: me, Home: home}
	const rel = "../secrets/finoro.env"

	runReadCases(t, guard(saez), []readCase{
		{"owner-owned root, file saez:saez 0600", project, rel, nil, "TOKEN=1\n", "finoro.env"},
		{"file writable by others", project, "../secrets/open.env", ErrHostEnvRejected, "", ""},
	})
	runReadCases(t, guard(), []readCase{{"owner not configured", project, rel, ErrHostEnvRejected, "", ""}})
	runReadCases(t, guard(SecretOwner{Name: "saez", UID: me + 5, Home: home}), []readCase{{"directories belong to the wrong user", project, rel, ErrHostEnvRejected, "", ""}})
	runReadCases(t, guard(SecretOwner{Name: "saez", UID: me, Home: filepath.Join(anchor, "home", "anna")}), []readCase{{"outside the owner's home", project, rel, ErrHostEnvRejected, "", ""}})

	// Permissions changed after the start check, at each level.
	for _, dir := range []string{secrets, filepath.Join(home, "compose"), home} {
		chmod(dir, 0o775)
		runReadCases(t, guard(saez), []readCase{{"0775 on " + filepath.Base(dir), project, rel, ErrHostEnvRejected, "", ""}})
		chmod(dir, 0o755)
	}
	runReadCases(t, guard(saez), []readCase{{"restored", project, rel, nil, "TOKEN=1\n", "finoro.env"}})
}

// virtualOwners lets a test act as two users: files and directories named in
// rootNames belong to the "root" UID, everything else to the owner. The test
// user cannot chown.
func virtualOwners(rootUID, ownerUID uint32, rootNames ...string) func(os.FileInfo) (uint32, bool) {
	return func(info os.FileInfo) (uint32, bool) {
		if slices.Contains(rootNames, info.Name()) {
			return rootUID, true
		}
		return ownerUID, true
	}
}

func TestReadHostEnvFileOwnerChain(t *testing.T) {
	anchor := realTempDir(t)
	const rootUID, ownerUID = 7000, 7001
	home := filepath.Join(anchor, "home", "saez")
	project := filepath.Join(home, "compose", "webapps")
	secrets := filepath.Join(home, "compose", "secrets")
	mustWrite(t, filepath.Join(project, "docker-compose.yml"), "x")
	mustWrite(t, filepath.Join(secrets, "own.env"), "OWN=1\n")
	mustWrite(t, filepath.Join(secrets, "rootfile.env"), "R=1\n")
	mustWrite(t, filepath.Join(secrets, "rootsub", "x.env"), "X=1\n")
	mustWrite(t, filepath.Join(secrets, "ownsub", "rootsub", "y.env"), "Y=1\n")
	mustWrite(t, filepath.Join(secrets, "ownsub", "z.env"), "Z=1\n")
	owner := SecretOwner{Name: "saez", UID: ownerUID, Home: home}
	guard := func(rootNames ...string) *hostEnvGuard {
		g := testGuard(t, anchor, secrets)
		g.rootUID, g.owners, g.anchor = rootUID, []SecretOwner{owner}, filepath.Join(anchor, "home")
		g.uidOf = virtualOwners(rootUID, ownerUID, rootNames...)
		g.lookup = func(string) (uint32, string, error) { return ownerUID, home, nil }
		g.isAdmin = func(string) bool { return true }
		return g
	}

	runReadCases(t, guard("rootsub", "rootfile.env"), []readCase{
		{"owner file in an owner chain", project, "../secrets/own.env", nil, "OWN=1\n", "own.env"},
		{"owner subdirectory", project, "../secrets/ownsub/z.env", nil, "Z=1\n", "ownsub/z.env"},
		// L1: nothing root-owned below the first owner-owned directory.
		{"root-owned directory moved into the root", project, "../secrets/rootsub/x.env", ErrHostEnvRejected, "", ""},
		{"root-owned directory deeper down", project, "../secrets/ownsub/rootsub/y.env", ErrHostEnvRejected, "", ""},
		{"root-owned file, link count 1", project, "../secrets/rootfile.env", ErrHostEnvRejected, "", ""},
	})

	// A pure root chain is unchanged: root-owned files are fine, no lookup runs.
	pure := guard()
	pure.uidOf = func(os.FileInfo) (uint32, bool) { return rootUID, true }
	pure.lookup = func(string) (uint32, string, error) { t.Error("lookup ran for a root-owned chain"); return 0, "", nil }
	runReadCases(t, pure, []readCase{
		{"root chain, root file", project, "../secrets/rootfile.env", nil, "R=1\n", "rootfile.env"},
		{"root chain, root subdirectory", project, "../secrets/rootsub/x.env", nil, "X=1\n", "rootsub/x.env"},
	})
}

func TestReadHostEnvFileOwnerLookedUpAgain(t *testing.T) {
	anchor := realTempDir(t)
	const rootUID, ownerUID = 7000, 7001
	home := filepath.Join(anchor, "home", "saez")
	project := filepath.Join(home, "compose", "webapps")
	secrets := filepath.Join(home, "compose", "secrets")
	mustWrite(t, filepath.Join(project, "docker-compose.yml"), "x")
	mustWrite(t, filepath.Join(secrets, "own.env"), "OWN=1\n")
	var calls []string
	current := func() (uint32, string, error) { return ownerUID, home, nil }
	g := testGuard(t, anchor, secrets)
	g.rootUID, g.anchor = rootUID, filepath.Join(anchor, "home")
	g.owners = []SecretOwner{{Name: "saez", UID: ownerUID, Home: home}}
	g.uidOf = virtualOwners(rootUID, ownerUID)
	g.lookup = func(name string) (uint32, string, error) {
		calls = append(calls, name)
		return current()
	}
	admin := true
	g.isAdmin = func(name string) bool { return admin && name == "saez" }
	var logs bytes.Buffer
	g.log = slog.New(slog.NewTextHandler(&logs, nil))
	const rel = "../secrets/own.env"
	runReadCases(t, g, []readCase{{"unchanged account", project, rel, nil, "OWN=1\n", "own.env"}})
	runReadCases(t, g, []readCase{{"unchanged account, again", project, rel, nil, "OWN=1\n", "own.env"}})
	if !slices.Equal(calls, []string{"saez", "saez"}) {
		t.Errorf("lookups = %v, want one per read", calls)
	}
	current = func() (uint32, string, error) { return ownerUID + 1, home, nil } // UID reused by another account
	runReadCases(t, g, []readCase{{"UID changed", project, rel, ErrHostEnvRejected, "", ""}})
	current = func() (uint32, string, error) { return ownerUID, "/home/other", nil }
	runReadCases(t, g, []readCase{{"home changed", project, rel, ErrHostEnvRejected, "", ""}})
	current = func() (uint32, string, error) { return 0, "", errors.New("unknown user") }
	runReadCases(t, g, []readCase{{"account deleted", project, rel, ErrHostEnvRejected, "", ""}})
	current = func() (uint32, string, error) { return ownerUID, home, nil }
	admin = false // removed from the admin group after the start (L-A)
	runReadCases(t, g, []readCase{{"no longer an admin", project, rel, ErrHostEnvRejected, "", ""}})
	admin = true
	runReadCases(t, g, []readCase{{"admin again", project, rel, nil, "OWN=1\n", "own.env"}})
	g.isAdmin = nil
	runReadCases(t, g, []readCase{{"no group check available", project, rel, ErrHostEnvRejected, "", ""}})
	g.isAdmin = func(string) bool { return true }
	g.lookup = nil
	runReadCases(t, g, []readCase{{"no lookup available", project, rel, ErrHostEnvRejected, "", ""}})
	for _, reason := range []string{"uid changed", "home changed", "lookup failed", "not an admin group member", "no account check available"} {
		if want := `msg="secret root owner rejected" owner=saez reason="` + reason + `"`; !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %s: %s", want, logs.String())
		}
	}
	if strings.Contains(logs.String(), anchor) || strings.Contains(logs.String(), "own.env") {
		t.Errorf("log contains a path: %s", logs.String())
	}
}
