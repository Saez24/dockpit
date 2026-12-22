package compose

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const yaml = "services:\n  app:\n    image: nginx:1\n"

func ptr(s string) *string { return &s }

// SC-T-1: names, folders and file names.
func TestRegisterRules(t *testing.T) {
	e := newEnv(t)
	e.mkdir("/home/alice/real/sub")
	e.file("/home/alice/plain", "x", 0o600)
	link := func(target, logical string) {
		t.Helper()
		if err := os.Symlink(target, e.real(logical)); err != nil {
			t.Fatal(err)
		}
	}
	link("real", "/home/alice/link")
	link("sub", "/home/alice/real/end")

	for _, name := range []string{"", "Web", strings.Repeat("a", 33), "x-dockpit-bak-0123abcd", "-a", "a.b", "a/b"} {
		_, err := e.register("alice", name, "/home/alice/x", ptr(yaml))
		wantCode(t, err, CodeNotFound)
		_, err = e.get("alice", name)
		wantCode(t, err, CodeNotFound)
	}
	for _, c := range []struct{ actor, dir, reason string }{
		{"alice", "/home/alice/a/../b", ReasonForm},
		{"alice", "/home/alice//a", ReasonForm},
		{"alice", "/home/alice/a/", ReasonForm},
		{"alice", "home/alice/a", ReasonForm},
		{"alice", "/home/alice/$x", ReasonForm},
		{"alice", "/home/alice/a\nb", ReasonForm},
		{"alice", "/home/alice/a\x7fb", ReasonForm},
		{"alice", "/home/alice/\xff", ReasonForm},
		{"alice", "/home/alice/" + strings.Repeat("a", 4096), ReasonForm},
		{"alice", "/home/alice" + strings.Repeat("/a", 40), ReasonForm},
		{"alice", "/home/bob/x", ReasonOutsideHome},
		{"alice", "/home/alice", ReasonOutsideHome},
		{"alice", "/home", ReasonOutsideHome},
		{"alice", "/etc", ReasonOutsideHome},
		{"a", "/home/ab/x", ReasonOutsideHome},
		{"alice", "/home/alice/.config/x", ReasonHidden},
		{"alice", "/home/alice/x/.y", ReasonHidden},
		{"alice", "/home/alice/link/x", ReasonSymlink},
		{"alice", "/home/alice/real/end", ReasonSymlink},
		{"alice", "/home/alice/plain/x", ReasonNotDirectory},
	} {
		e.s.changes = limiter{limit: changeRate}
		_, err := e.register(c.actor, "web", c.dir, ptr(yaml))
		t.Run(strconv.Quote(c.dir[:min(len(c.dir), 40)]), func(t *testing.T) { wantCode(t, err, CodeDirInvalid, c.reason) })
	}
	for _, actor := range []string{"colon", "pct", "srv", "low", "root", "nobody-here"} {
		_, err := e.register(actor, "web", "/home/alice/x", ptr(yaml))
		wantCode(t, err, CodeFileReadonly, ReasonAccount)
	}
	for _, file := range []string{"", "Compose.yaml", "../compose.yaml", "compose.override.yaml", "a/compose.yaml"} {
		_, err := e.s.Register(t.Context(), "alice", "web",
			RegisterRequest{Dir: "/home/alice/x", File: file, YAML: ptr(yaml)}, &AuditEvent{})
		wantCode(t, err, CodeBadRequest)
	}
	// The home as a link.
	if err := os.Remove(e.real("/home/bob")); err != nil {
		t.Fatal(err)
	}
	link("alice", "/home/bob")
	_, err := e.register("bob", "web", "/home/bob/x", ptr(yaml))
	wantCode(t, err, CodeDirInvalid, ReasonSymlink)

	e.project("web", yaml)
	_, err = e.register("alice", "web", "/home/alice/other", ptr(yaml))
	wantCode(t, err, CodeExists)
	_, err = e.register("alice", "web2", "/home/alice/compose/web", nil)
	wantCode(t, err, CodeDirInvalid, ReasonInUse)
}

// S-4: the old stacks directory is neither read nor changed.
func TestOldStacksUntouched(t *testing.T) {
	e := newEnv(t)
	old := e.state + "/stacks"
	if err := os.MkdirAll(old+"/web", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old+"/web/compose.yaml", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(old + "/web/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	e.project("web", yaml)
	if _, err := e.s.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(old + "/web/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(old + "/web/compose.yaml"); string(data) != "old" || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("old draft changed: %q %v", data, after.ModTime())
	}
}

// SC-T-1: the storage is strict, a defective project stays untouched.
func TestStorage(t *testing.T) {
	dir := func(e *env, rest string) string { return e.state + "/projects/web" + rest }
	for _, c := range []struct {
		name    string
		breakIt func(t *testing.T, e *env) error
	}{
		{"mode", func(_ *testing.T, e *env) error { return os.Chmod(dir(e, "/project.json"), 0o644) }},
		{"dir mode", func(_ *testing.T, e *env) error { return os.Chmod(dir(e, ""), 0o755) }},
		{"symlink", func(_ *testing.T, e *env) error {
			return errors.Join(os.Rename(dir(e, "/project.json"), dir(e, "/real")), os.Symlink("real", dir(e, "/project.json")))
		}},
		{"unknown field", func(t *testing.T, e *env) error {
			data, err := os.ReadFile(dir(e, "/project.json"))
			return errors.Join(err, os.WriteFile(dir(e, "/project.json"), []byte(strings.Replace(string(data), "{", `{"x":1,`, 1)), 0o600))
		}},
		{"other name", func(t *testing.T, e *env) error {
			data, err := os.ReadFile(dir(e, "/project.json"))
			return errors.Join(err, os.WriteFile(dir(e, "/project.json"), []byte(strings.Replace(string(data), `"name":"web"`, `"name":"db"`, 1)), 0o600))
		}},
		{"metadata missing", func(_ *testing.T, e *env) error {
			return errors.Join(os.Rename(dir(e, "/project.json"), dir(e, "/vars.json")))
		}},
		{"stored variable", func(_ *testing.T, e *env) error {
			return os.WriteFile(dir(e, "/vars.json"), []byte(`{"version":1,"varsRevision":"AAAAAAAAAAAAAAAAAAAAAA","changedBy":"alice","changedAt":"2026-12-22T00:00:00Z","vars":[{"k":"PATH","v":"x"}]}`), 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			rev := e.project("web", yaml)
			if err := c.breakIt(t, e); err != nil {
				t.Fatal(err)
			}
			_, err := e.get("alice", "web")
			wantCode(t, err, CodeStorage)
			_, err = e.save("alice", "web", "x", rev)
			wantCode(t, err, CodeStorage)
			_, err = e.register("alice", "web", "/home/alice/new", ptr(yaml))
			wantCode(t, err, CodeStorage)
			list, err := e.s.List(t.Context())
			if err != nil || len(list.Projects) != 1 || list.Projects[0].FileState != FileStorageInvalid || list.Projects[0].Dir != "" {
				t.Errorf("list = %+v, %v", list.Projects, err)
			}
			e.project("other", yaml) // the others stay usable
		})
	}
	t.Run("projects directory", func(t *testing.T) {
		e := newEnv(t)
		if err := os.Symlink(e.base, e.state+"/projects"); err != nil {
			t.Fatal(err)
		}
		_, err := e.s.List(t.Context())
		wantCode(t, err, CodeStorage)
		_, err = e.register("alice", "web", "/home/alice/web", ptr(yaml))
		wantCode(t, err, CodeStorage)
		_, err = e.get("alice", "web")
		wantCode(t, err, CodeStorage)
	})
	t.Run("leftovers count as free", func(t *testing.T) {
		e := newEnv(t)
		e.project("db", yaml)
		if err := errors.Join(os.Mkdir(e.state+"/projects/web", 0o700),
			os.WriteFile(e.state+"/projects/web/.tmp-ABCDEFGHIJKLMNOPQRSTUVWXYZ", nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		_, err := e.get("alice", "web")
		wantCode(t, err, CodeNotFound)
		e.s.Start()
		e.project("web", yaml)
		if _, err := os.Stat(e.state + "/projects/web/.tmp-ABCDEFGHIJKLMNOPQRSTUVWXYZ"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("temporary file left: %v", err)
		}
		for _, p := range []string{"", "/web", "/web/project.json"} {
			fi, err := os.Stat(e.state + "/projects" + p)
			if err != nil || fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("%q: %v %v", p, fi.Mode(), err)
			}
		}
	})
	t.Run("limit", func(t *testing.T) {
		e := newEnv(t)
		for i := range maxProjects {
			e.s.changes = limiter{limit: changeRate}
			e.project("p"+strconv.Itoa(i), yaml)
		}
		e.s.changes = limiter{limit: changeRate}
		_, err := e.register("alice", "one-more", "/home/alice/more", ptr(yaml))
		wantCode(t, err, CodeLimit)
	})
}

func (e *env) noTemp(t *testing.T, logical string) {
	t.Helper()
	list, err := os.ReadDir(e.real(logical))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		if strings.HasPrefix(f.Name(), tempName) {
			t.Errorf("temporary file %s left", f.Name())
		}
	}
}

const (
	webDir  = "/home/alice/compose/web"
	webFile = webDir + "/compose.yaml"
)

// SC-T-2: saving keeps the file intact and checks the owner.
func TestSave(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", yaml)
	for p, want := range map[string]fs.FileMode{"/home/alice/compose": 0o750, webDir: 0o750, webFile: 0o640} {
		fi, err := os.Stat(e.real(p))
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v, %v; want %v", p, fi.Mode(), err, want)
		}
	}
	_, err := e.save("alice", "web", "x", revision([]byte("stale")))
	wantCode(t, err, CodeRevision)
	if got := e.read(webFile); got != yaml {
		t.Errorf("file = %q after a conflict", got)
	}
	e.noTemp(t, webDir)

	ino := func() uint64 {
		fi, err := os.Stat(e.real(webFile))
		if err != nil {
			t.Fatal(err)
		}
		return fi.Sys().(*syscall.Stat_t).Ino
	}
	for _, c := range []struct {
		before   uint32
		chownErr error
		want     uint32
	}{
		{0o664, nil, 0o664},
		{0o666, nil, 0o664},
		{0o4755, nil, 0o755},
		{0o3660, nil, 0o660},
		{0o664, syscall.EPERM, 0o604}, // E-8: the group gets nothing
	} {
		e.chownErr = c.chownErr
		if err := syscall.Chmod(e.real(webFile), c.before); err != nil {
			t.Fatal(err)
		}
		was := ino()
		next := "rev: " + strconv.FormatUint(uint64(c.before), 8) + strconv.FormatBool(c.chownErr != nil)
		out, err := e.save("alice", "web", next, rev)
		if err != nil {
			t.Fatal(err)
		}
		rev = out.Revision
		var st syscall.Stat_t
		if err := syscall.Stat(e.real(webFile), &st); err != nil {
			t.Fatal(err)
		}
		if st.Mode&0o7777 != c.want || e.read(webFile) != next || st.Ino == was || rev != revision([]byte(next)) {
			t.Errorf("save over %o: mode %o, inode kept %t, want %o", c.before, st.Mode&0o7777, st.Ino == was, c.want)
		}
		e.noTemp(t, webDir)
	}
	e.chownErr = nil

	// A console change is no error; the next save needs its revision.
	e.file(webFile, "console", 0o640)
	got, err := e.get("alice", "web")
	if err != nil || !got.ChangedOutside || got.YAML != "console" || !got.Writable {
		t.Errorf("get = %+v, %v", got, err)
	}
	_, err = e.save("alice", "web", "x", rev)
	wantCode(t, err, CodeRevision)
	_, err = e.save("alice", "web", strings.Repeat("a", MaxYAML+1), got.Revision)
	wantCode(t, err, CodeFileInvalid)
	_, err = e.save("alice", "web", "\xff", got.Revision)
	wantCode(t, err, CodeFileInvalid)
}

// SC-T-2, F-4/F-7: only the owner changes, others may read.
func TestOwnership(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", yaml)
	for _, actor := range []string{"bob", "alias"} {
		e.s.changes = limiter{limit: changeRate}
		got, err := e.get(actor, "web")
		if err != nil || got.Writable || got.ReadonlyReason != ReadonlyNotOwner || got.YAML != yaml {
			t.Errorf("get as %s = %+v, %v", actor, got, err)
		}
		_, err = e.save(actor, "web", "x", rev)
		wantCode(t, err, CodeFileReadonly, "")
		_, err = e.setVars(actor, "web", map[string]string{"A": "1"}, "")
		wantCode(t, err, CodeFileReadonly, "")
		_, err = e.importEnv(actor, "web", false)
		wantCode(t, err, CodeFileReadonly, "")
	}
	if _, err := e.setVars("alice", "web", map[string]string{"A": "1"}, ""); err != nil {
		t.Fatal(err)
	}
	if out, err := e.reveal("bob", "web", "A"); err != nil || out.Value != "1" {
		t.Errorf("reveal by a reader = %+v, %v", out, err)
	}
	for _, p := range []string{webFile, webDir} {
		e.owners = map[string]uint32{p: 1001}
		_, err := e.save("alice", "web", "x", rev)
		wantCode(t, err, CodeOwnerChanged)
		_, err = e.save("bob", "web", "x", rev)
		wantCode(t, err, CodeOwnerChanged)
		_, err = e.setVars("alice", "web", map[string]string{"B": "1"}, "")
		wantCode(t, err, CodeOwnerChanged)
		got, err := e.get("alice", "web")
		if err != nil || got.Writable || got.FileState != FileOwnerChanged || got.ReadonlyReason != ReadonlyOwnerChanged {
			t.Errorf("get = %+v, %v", got, err)
		}
		if list, _ := e.s.List(t.Context()); list.Projects[0].FileState != FileOwnerChanged {
			t.Errorf("list = %+v", list.Projects)
		}
	}
	// The worker checks the owner on the open objects again.
	e.owners = map[string]uint32{}
	w := fileWorker{fs: e.s.fs, uid: 1001, euid: 1001, acl: func(int) bool { return false }, chown: func(int, int) error { return nil }}
	got := w.write(filePlan{Op: opWrite, Home: "/home/bob", Dir: webDir, File: "compose.yaml", BaseRevision: rev, UID: 1001})
	if got.Code != answerOwnerChanged || e.read(webFile) != yaml {
		t.Errorf("worker of another UID = %+v", got)
	}
}

// Files that are no plain compose files.
func TestFileKinds(t *testing.T) {
	for _, c := range []struct {
		name    string
		place   func(e *env, p string) error
		code    string
		missing bool
	}{
		{"symlink", func(e *env, p string) error { return os.Symlink("/etc/shadow", p) }, CodeFileInvalid, false},
		{"fifo", func(_ *env, p string) error { return syscall.Mkfifo(p, 0o600) }, CodeFileInvalid, false},
		{"directory", func(_ *env, p string) error { return os.Mkdir(p, 0o700) }, CodeFileInvalid, false},
		{"too large", func(_ *env, p string) error { return os.WriteFile(p, make([]byte, MaxYAML+1), 0o600) }, CodeFileInvalid, false},
		{"not utf-8", func(_ *env, p string) error { return os.WriteFile(p, []byte{0xff}, 0o600) }, CodeFileInvalid, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			rev := e.project("web", yaml)
			if err := errors.Join(os.Remove(e.real(webFile)), c.place(e, e.real(webFile))); err != nil {
				t.Fatal(err)
			}
			_, err := e.get("alice", "web")
			wantCode(t, err, c.code)
			// Links and special files are refused before the run, content by it.
			_, err = e.save("alice", "web", "x", rev)
			wantCode(t, err, c.code)
			e.noTemp(t, webDir)
			_, err = e.register("alice", "two", "/home/alice/two", nil)
			wantCode(t, err, CodeFileMissing)
		})
	}
	t.Run("folder replaced by a link", func(t *testing.T) {
		e := newEnv(t)
		rev := e.project("web", yaml)
		e.mkdir("/home/alice/elsewhere")
		if err := errors.Join(os.Rename(e.real(webDir), e.real(webDir+".old")),
			os.Symlink(e.real("/home/alice/elsewhere"), e.real(webDir))); err != nil {
			t.Fatal(err)
		}
		_, err := e.save("alice", "web", "x", rev)
		wantCode(t, err, CodeDirInvalid, ReasonSymlink)
		_, err = e.get("alice", "web")
		wantCode(t, err, CodeDirInvalid)
	})
}

// L-12: a missing file.
func TestFileMissing(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", yaml)
	if _, err := e.setVars("alice", "web", map[string]string{"A": "1"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(e.real(webDir)); err != nil {
		t.Fatal(err)
	}
	got, err := e.get("alice", "web")
	if err != nil || got.FileState != FileMissing || got.YAML != "" || got.Revision != "" || got.Writable {
		t.Errorf("get = %+v, %v", got, err)
	}
	_, err = e.get("bob", "web")
	wantCode(t, err, CodeFileUnreadable)
	_, err = e.save("alice", "web", "x", rev)
	wantCode(t, err, CodeFileMissing)
	if _, err := e.reveal("alice", "web", "A"); err != nil {
		t.Errorf("reveal by the owner: %v", err)
	}
	_, err = e.reveal("bob", "web", "A")
	wantCode(t, err, CodeFileUnreadable)
	_, err = e.register("alice", "two", "/home/alice/two", nil)
	wantCode(t, err, CodeFileMissing)
}

// Register: create refuses any existing compose file, adopting needs the
// owner.
func TestRegisterFiles(t *testing.T) {
	for _, name := range fileNames {
		e := newEnv(t)
		e.file("/home/alice/web/"+name, "there", 0o644)
		_, err := e.register("alice", "web", "/home/alice/web", ptr(yaml))
		wantCode(t, err, CodeFileExists)
		if e.read("/home/alice/web/"+name) != "there" {
			t.Error("existing file changed")
		}
	}
	e := newEnv(t)
	e.file("/home/alice/web/compose.yaml", "there", 0o644)
	e.owners = map[string]uint32{"/home/alice/web/compose.yaml": 1001}
	_, err := e.register("alice", "web", "/home/alice/web", nil)
	wantCode(t, err, CodeFileReadonly, ReasonOwner)
	e.owners = map[string]uint32{"/home/alice/web": 1001}
	_, err = e.register("alice", "web", "/home/alice/web", nil)
	wantCode(t, err, CodeFileReadonly, ReasonOwner)
	e.owners = map[string]uint32{"/home/alice/other": 1001}
	e.mkdir("/home/alice/other")
	_, err = e.register("alice", "web", "/home/alice/other", ptr(yaml))
	wantCode(t, err, CodeFileReadonly)
	e.owners = map[string]uint32{}
	out, err := e.register("alice", "web", "/home/alice/web", nil)
	if err != nil || out.Revision != revision([]byte("there")) {
		t.Errorf("adopt = %+v, %v", out, err)
	}
	// An empty YAML creates an empty file.
	if _, err := e.register("alice", "empty", "/home/alice/empty", ptr("")); err != nil || e.read("/home/alice/empty/compose.yaml") != "" {
		t.Errorf("empty create: %v", err)
	}
	ev := &AuditEvent{}
	if _, err := e.s.Register(t.Context(), "alice", "deep",
		RegisterRequest{Dir: "/home/alice/n/e/w", File: "compose.yaml", YAML: ptr(yaml)}, ev); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ev.CreatedDirs, " "); got != "/home/alice/n /home/alice/n/e /home/alice/n/e/w" {
		t.Errorf("created = %q", got)
	}
}

// An unclear write is reported as such and nothing else happens.
func TestUnknownOutcome(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", yaml)
	e.runErr = &Error{Code: CodeInternal, Unknown: true}
	e.plans = nil
	_, err := e.save("alice", "web", "x", rev)
	got, ok := errors.AsType[*Error](err)
	if !ok || !got.Unknown || got.Code != CodeInternal || len(e.plans) != 1 {
		t.Errorf("save = %v, %d runs", err, len(e.plans))
	}
	if p, _, err := e.s.store.load("web"); err != nil || p.SavedRevision != rev {
		t.Errorf("metadata changed: %v", err)
	}
}

func TestList(t *testing.T) {
	e := newEnv(t)
	e.project("web", yaml)
	e.project("db", yaml)
	c := func(project, dir, state string, extra ...string) dockeredit.StackContainer {
		labels := map[string]string{labelProject: project, labelWorkingDir: dir}
		for i := 0; i < len(extra); i += 2 {
			labels[extra[i]] = extra[i+1]
		}
		return dockeredit.StackContainer{State: state, Labels: labels}
	}
	e.containers = []dockeredit.StackContainer{
		c("web", webDir, "running"), c("web", webDir, "exited"), c("web", "/srv/x", "running"),
		c("web", webDir, "running", labelOneoff, "True"),
		c("zz.bad", "/x", "running"), c("old_one", "/x", "exited"), c(strings.Repeat("a", 40), "/x", "running"),
	}
	out, err := e.s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []Project{
		{Name: "db", Registered: true, Dir: "/home/alice/compose/db", File: "compose.yaml", Owner: "alice", State: StateNotDeployed, FileState: FileOK},
		{Name: "web", Registered: true, Dir: webDir, File: "compose.yaml", Owner: "alice", State: StatePartial, Containers: Containers{2, 1}, ForeignContainers: 1, FileState: FileOK},
		{Name: strings.Repeat("a", 40), State: StateRunning, Containers: Containers{1, 1}},
		{Name: "old_one", Adoptable: true, State: StateStopped, Containers: Containers{1, 0}},
	}
	if len(out.Projects) != len(want) {
		t.Fatalf("projects = %+v", out.Projects)
	}
	for i := range want {
		if out.Projects[i] != want[i] {
			t.Errorf("project %d = %+v, want %+v", i, out.Projects[i], want[i])
		}
	}
	e.engineErr = errors.New("down")
	out, err = e.s.List(t.Context())
	if err != nil || !out.DockerUnavailable || len(out.Projects) != 2 || out.Projects[0].State != StateUnknown {
		t.Errorf("without Docker = %+v, %v", out, err)
	}
}

func TestRates(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	e.s.now = func() time.Time { return now }
	e.project("web", yaml)
	if _, err := e.setVars("alice", "web", map[string]string{"A": "1"}, ""); err != nil {
		t.Fatal(err)
	}
	for range changeRate - 2 {
		if _, err := e.importEnv("alice", "web", false); err == nil {
			t.Fatal("import without .env")
		}
	}
	_, err := e.save("alice", "web", "x", revision([]byte(yaml)))
	got, ok := errors.AsType[*Error](err)
	if !ok || got.Code != CodeRateLimited || got.RetryAfter < 1 || got.RetryAfter > 61 {
		t.Errorf("21st change = %v", err)
	}
	for range revealRate {
		if _, err := e.reveal("alice", "web", "A"); err != nil {
			t.Fatal(err)
		}
	}
	_, err = e.reveal("alice", "web", "A")
	wantCode(t, err, CodeRateLimited)
	now = now.Add(time.Minute)
	if _, err := e.reveal("alice", "web", "A"); err != nil {
		t.Errorf("after a minute: %v", err)
	}
}

// The ACL is lost, and with it the group bits, which were its mask.
func TestSaveACL(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", "a: 1\n")
	const file = "/home/alice/compose/web/compose.yaml"
	if err := os.Chmod(e.real(file), 0o664); err != nil {
		t.Fatal(err)
	}
	e.acl = true
	if _, err := e.save("alice", "web", "a: 2\n", rev); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(e.real(file))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o604 {
		t.Errorf("mode = %o, want 604", got)
	}
}

// A failure to store the project after the file was written is no refusal.
func TestStoreFailsAfterWrite(t *testing.T) {
	e := newEnv(t)
	rev := e.project("web", "a: 1\n")
	// A folder that is not private is not written to.
	spoil := func(name string) func() {
		return func() {
			if err := os.Chmod(filepath.Join(e.state, "projects", name), 0o755); err != nil {
				t.Error(err)
			}
		}
	}
	unknown := func(err error) {
		t.Helper()
		wantCode(t, err, CodeInternal)
		if ce, ok := errors.AsType[*Error](err); !ok || !ce.Unknown {
			t.Errorf("outcome of %v is not unknown", err)
		}
	}

	e.afterRun = spoil("web")
	_, err := e.save("alice", "web", "a: 2\n", rev)
	unknown(err)
	if got := e.read("/home/alice/compose/web/compose.yaml"); got != "a: 2\n" {
		t.Errorf("file = %q", got)
	}

	e.afterRun = func() {
		if err := os.MkdirAll(filepath.Join(e.state, "projects", "new", projectFile), 0o700); err != nil {
			t.Error(err)
		}
	}
	yaml := "a: 1\n"
	_, err = e.register("alice", "new", "/home/alice/compose/new", &yaml)
	unknown(err)
}
