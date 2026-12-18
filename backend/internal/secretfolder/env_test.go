package secretfolder

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// The tests run unprivileged: a temporary directory stands for "/", owners
// are faked by path (root is 0) and the account database is a map.

const (
	aliceUID = 1000
	bobUID   = 1001
	rel      = "compose/secrets"
)

var (
	grantA = sha256.Sum256([]byte("a"))
	grantB = sha256.Sum256([]byte("b"))
)

type testEnv struct {
	t      *testing.T
	base   string
	s      *Service
	policy *dockeredit.Policy

	mu     sync.Mutex
	owners map[string]uint32 // overrides by logical path
	uids   map[string]uint32
	admins map[string]bool
	events []AuditEvent
	// unit stands for the folder unit; changes opens the lock on create and
	// fix for the services of start.
	unit    *fakeUnit
	changes bool
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	e := &testEnv{t: t, base: filepath.Join(t.TempDir(), "root"), owners: map[string]uint32{},
		uids:   map[string]uint32{"alice": aliceUID, "bob": bobUID},
		admins: map[string]bool{"alice": true, "bob": true},
		policy: &dockeredit.Policy{AllowUISecretRoots: true}}
	e.mkdir("/", 0o755)
	e.mkdir("/home", 0o755)
	for _, n := range []string{"alice", "bob"} {
		e.mkdir("/home/"+n, 0o750)
		e.mkdir("/home/"+n+"/compose", 0o750)
		e.mkdir("/home/"+n+"/compose/secrets", 0o700)
	}
	e.write("/home/alice/compose/secrets/app.env", "A=alice\n", 0o600)
	e.write("/home/bob/compose/secrets/app.env", "A=bob\n", 0o600)
	e.unit = &fakeUnit{e: e}
	e.start()
	return e
}

// start builds a fresh service on the same state directory, like a restart.
func (e *testEnv) start() {
	e.t.Helper()
	state := e.real("/state")
	e.s = New(Config{StateDir: state, Policy: e.policy, IsAdmin: func(n string) bool { return e.admins[n] },
		Lookup: func(n string) (uint32, string, error) {
			uid, ok := e.uids[n]
			if !ok {
				return 0, "", errors.New("unknown")
			}
			return uid, "/home/" + n, nil
		},
		Audit: func(ev AuditEvent) { e.events = append(e.events, ev) }})
	e.s.store.owner = func(fs.FileInfo) (uint32, uint32, bool) { return 0, 0, true }
	sysctl := e.real("/protected_hardlinks")
	if err := os.WriteFile(sysctl, []byte("1\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.s.hardlinksPath = sysctl
	e.s.fs = hostFS{base: e.base, uidOf: e.uidOf}
	e.s.unit, e.s.changesEnabled = e.unit, e.changes
	e.s.Start()
	e.s.startup.Wait()
}

func (e *testEnv) uidOf(logical string, _ *syscall.Stat_t) uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if uid, ok := e.owners[logical]; ok {
		return uid
	}
	if rest, ok := strings.CutPrefix(logical, "/home/"); ok {
		name, _, _ := strings.Cut(rest, "/")
		return e.uids[name]
	}
	return 0
}

func (e *testEnv) setOwner(logical string, uid uint32) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.owners[logical] = uid
}

func (e *testEnv) real(p string) string { return filepath.Join(e.base, p) }

func (e *testEnv) mkdir(p string, mode os.FileMode) {
	e.t.Helper()
	if err := os.MkdirAll(e.real(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	e.chmod(p, mode)
}

func (e *testEnv) chmod(p string, mode os.FileMode) {
	e.t.Helper()
	if err := os.Chmod(e.real(p), mode); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) write(p, content string, mode os.FileMode) {
	e.t.Helper()
	if err := os.WriteFile(e.real(p), []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.chmod(p, mode)
}

func (e *testEnv) symlink(target, p string) {
	e.t.Helper()
	if err := os.Symlink(target, e.real(p)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) preview(actor, p string) (*PreviewResult, error) {
	return e.s.Preview(e.t.Context(), actor, grantA, PreviewRequest{Path: p, Fix: FixNone}, &AuditEvent{})
}

func (e *testEnv) mustPreview(actor, p string) *PreviewResult {
	e.t.Helper()
	// Tests preview more often than the rate limit allows.
	e.s.previews = dockeredit.PreviewLimiter{}
	out, err := e.preview(actor, p)
	if err != nil {
		e.t.Fatalf("Preview(%s, %s) error = %v", actor, p, err)
	}
	return out
}

func (e *testEnv) apply(actor, nonce, name string) (*ApplyResult, error) {
	return e.s.Apply(e.t.Context(), actor, grantA, ConfirmRequest{ConfirmNonce: nonce, ConfirmName: name}, &AuditEvent{}, nil)
}

func (e *testEnv) release(actor, p string) Folder {
	e.t.Helper()
	pre := e.mustPreview(actor, p)
	if !pre.Releasable {
		e.t.Fatalf("Preview(%s, %s) not releasable: %+v", actor, p, pre.Findings)
	}
	out, err := e.apply(actor, pre.ConfirmNonce, p)
	if err != nil {
		e.t.Fatalf("Apply error = %v", err)
	}
	f, ok := e.s.find(out.Folder.ID)
	if !ok {
		e.t.Fatal("release not stored")
	}
	return f
}

// read imports one env file of project dir /home/<actor>/proj.
func (e *testEnv) read(actor, target string) (dockeredit.HostEnvFile, error) {
	read := dockeredit.NewHostEnvReader(nil, nil, nil, nil, nil, e.s.Release)
	project := "/home/alice/proj"
	r, err := filepath.Rel(project, target)
	if err != nil {
		e.t.Fatal(err)
	}
	return read(e.t.Context(), actor, path.Clean(project), r)
}

func codeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// findings renders findings as "code entry" strings.
func findings(list []Finding) []string {
	var out []string
	for _, f := range list {
		out = append(out, f.Code+" "+f.Entry)
	}
	return out
}
