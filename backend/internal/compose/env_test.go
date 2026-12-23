package compose

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

// Accounts of the test host. bob shares no UID with anyone, alias has the UID
// of alice under another name.
var testUsers = map[string]struct {
	uid  uint32
	home string
}{
	"alice": {1000, "/home/alice"},
	"a":     {1002, "/home/a"},
	"bob":   {1001, "/home/bob"},
	"alias": {1000, "/home/alias"},
	"colon": {1003, "/home/co:lon"},
	"pct":   {1004, "/home/p%h"},
	"srv":   {1005, "/srv/srv"},
	"low":   {999, "/home/low"},
}

// env is a service whose worker runs in process below a temporary "/".
type env struct {
	t     *testing.T
	s     *Service
	base  string
	state string
	log   *bytes.Buffer
	// owners overrides the owner of a logical path; everything else belongs to
	// the home it is in.
	owners map[string]uint32
	// plans are the runs of the worker.
	plans []filePlan
	// chownErr and runErr make the worker fail.
	chownErr, runErr error
	// acl makes every file have an ACL; afterRun runs when the worker is done.
	acl        bool
	afterRun   func()
	containers []dockeredit.StackContainer
	engineErr  error
	// The rest of Docker: every container, networks and volumes by name,
	// inspects by ID.
	all      []dockeredit.ContainerSummary
	networks map[string]string
	volumes  map[string]string
	inspects map[string]string
	// answer is what the config worker returns; configPlans are its runs.
	answer      func(ConfigPlan) ConfigAnswer
	configErr   error
	configPlans []ConfigPlan
	mounted     []dockeredit.MountEntry
	// images are image inspects by reference.
	images map[string]string
	// changes are the answers of /changes by container ID, "[]" without one.
	changes map[string]string
	// The changes asked of Docker.
	netList     []dockeredit.StackNetworkInfo
	madeNets    []dockeredit.ExternalNetworkBody
	madeVolumes []string
	// calls are the other changes, fail their errors.
	calls []string
	fail  map[string]error
	// onCall runs before a change takes effect.
	onCall func(string)
}

func (e *env) NetworkList(context.Context) ([]dockeredit.StackNetworkInfo, error) {
	return e.netList, e.engineErr
}

func (e *env) ExternalNetworkCreate(_ context.Context, b *dockeredit.ExternalNetworkBody) error {
	e.madeNets = append(e.madeNets, *b)
	return e.engineErr
}

func (e *env) VolumeCreate(_ context.Context, b *dockeredit.VolumeCreateBody) (*dockeredit.VolumeInfo, error) {
	e.madeVolumes = append(e.madeVolumes, b.Name)
	return &dockeredit.VolumeInfo{Name: b.Name}, e.engineErr
}

func (e *env) ImageInspect(_ context.Context, ref string) ([]byte, error) {
	return inspect(e.images, ref)
}

func (e *env) ContainersByLabel(context.Context, ...string) ([]dockeredit.StackContainer, error) {
	return e.containers, e.engineErr
}

func (e *env) ContainerList(context.Context) ([]dockeredit.ContainerSummary, error) {
	return e.all, e.engineErr
}

func inspect(objects map[string]string, name string) ([]byte, error) {
	raw, ok := objects[name]
	if !ok {
		return nil, dockeredit.ErrNotFound
	}
	return []byte(raw), nil
}

func (e *env) ContainerInspect(_ context.Context, id string, _ bool) ([]byte, error) {
	return inspect(e.inspects, id)
}

func (e *env) ContainerChanges(_ context.Context, id string) ([]byte, error) {
	if raw, ok := e.changes[id]; ok {
		return []byte(raw), nil
	}
	return []byte("[]"), nil
}

func (e *env) NetworkInspect(_ context.Context, name string) ([]byte, error) {
	return inspect(e.networks, name)
}

func (e *env) VolumeInspect(_ context.Context, name string) ([]byte, error) {
	return inspect(e.volumes, name)
}

// The changes of stop, start and removal. calls records them in order, fail
// makes one of them fail, and each takes effect on the fake state.
func (e *env) call(c string) error {
	e.calls = append(e.calls, c)
	if e.onCall != nil {
		e.onCall(c)
	}
	return e.fail[c]
}

func (e *env) setState(id, state string) {
	for i := range e.containers {
		if e.containers[i].ID == id {
			e.containers[i].State = state
		}
	}
}

func (e *env) ContainerStart(_ context.Context, id string) error {
	err := e.call("start " + id[:1])
	if err == nil {
		e.setState(id, "running")
	}
	return err
}

func (e *env) ContainerStop(_ context.Context, id string, _ int) error {
	err := e.call("stop " + id[:1])
	if err == nil {
		e.setState(id, "exited")
	}
	return err
}

func (e *env) ContainerRemoveKeepVolumes(_ context.Context, id string) error {
	err := e.call("rm " + id[:1])
	if err == nil {
		e.containers = slices.DeleteFunc(e.containers, func(c dockeredit.StackContainer) bool { return c.ID == id })
		e.all = slices.DeleteFunc(e.all, func(c dockeredit.ContainerSummary) bool { return c.ID == id })
	}
	return err
}

func (e *env) NetworkRemove(_ context.Context, id string) error {
	err := e.call("rmnet " + id[:1])
	if err == nil {
		e.netList = slices.DeleteFunc(e.netList, func(n dockeredit.StackNetworkInfo) bool { return n.ID == id })
		delete(e.networks, id)
	}
	return err
}

func (e *env) VolumeRemove(_ context.Context, name string) error {
	err := e.call("rmvol " + name)
	if err == nil {
		delete(e.volumes, name)
	}
	return err
}

// configFake stands for the config worker.
type configFake struct{ e *env }

func (f configFake) Run(_ context.Context, _ string, p ConfigPlan) (ConfigAnswer, error) {
	f.e.configPlans = append(f.e.configPlans, p)
	if f.e.configErr != nil {
		return ConfigAnswer{}, f.e.configErr
	}
	return f.e.answer(p), nil
}

func (e *env) uidOf(logical string, _ *syscall.Stat_t) uint32 {
	if uid, ok := e.owners[logical]; ok {
		return uid
	}
	for _, u := range testUsers {
		if logical == u.home || strings.HasPrefix(logical, u.home+"/") {
			return u.uid
		}
	}
	return 0
}

// Run implements fileRunner with the real worker code and protocol.
func (e *env) Run(_ context.Context, user string, p filePlan) (fileAnswer, error) {
	e.plans = append(e.plans, p)
	if e.runErr != nil {
		return fileAnswer{}, e.runErr
	}
	uid := int(testUsers[user].uid)
	w := fileWorker{fs: e.s.fs, uid: uid, euid: uid,
		acl:   func(int) bool { return e.acl },
		chown: func(int, int) error { return e.chownErr }}
	in, err := encodeJSON(p)
	if err != nil {
		return fileAnswer{}, err
	}
	var out bytes.Buffer
	if err := w.run(bytes.NewReader(in), &out); err != nil {
		return fileAnswer{}, err
	}
	rest, ok := strings.CutPrefix(out.String(), unitrun.Ready)
	if !ok {
		return fileAnswer{}, errors.New("no ready line")
	}
	var got fileAnswer
	err = dockeredit.DecodeStrict(strings.NewReader(rest), maxAnswer, &got)
	if e.afterRun != nil {
		e.afterRun()
	}
	return got, err
}

func newEnv(t *testing.T) *env {
	t.Helper()
	old := syscall.Umask(0o077) // as in the unit
	t.Cleanup(func() { syscall.Umask(old) })
	e := &env{t: t, base: t.TempDir(), state: t.TempDir(), log: &bytes.Buffer{}, owners: map[string]uint32{}}
	for _, u := range testUsers {
		e.mkdir(u.home)
	}
	e.s = New(Config{
		StateDir: e.state, Engine: e,
		Lookup: func(name string) (uint32, string, error) {
			u, ok := testUsers[name]
			if !ok {
				return 0, "", errors.New("unknown")
			}
			return u.uid, u.home, nil
		},
		IsAdmin: func(string) bool { return true },
		Log:     slog.New(slog.NewTextHandler(e.log, nil)),
		Probe:   func(context.Context) Availability { return Availability{OK: true, MinVersion: MinVersion} },
	})
	e.s.fs = fsys{base: e.base, uidOf: e.uidOf}
	e.s.runner = e
	e.s.config = configFake{e}
	e.s.mounts = func() ([]dockeredit.MountEntry, error) { return e.mounted, nil }
	return e
}

func (e *env) real(logical string) string { return filepath.Join(e.base, logical) }

func (e *env) mkdir(logical string) {
	e.t.Helper()
	if err := os.MkdirAll(e.real(logical), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) file(logical, content string, mode os.FileMode) {
	e.t.Helper()
	e.mkdir(path.Dir(logical))
	if err := os.WriteFile(e.real(logical), []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Chmod(e.real(logical), mode); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) read(logical string) string {
	e.t.Helper()
	data, err := os.ReadFile(e.real(logical))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

func (e *env) register(actor, name, dir string, yaml *string) (RevisionResult, error) {
	return e.s.Register(e.t.Context(), actor, name, RegisterRequest{Dir: dir, File: "compose.yaml", YAML: yaml}, &AuditEvent{})
}

// project registers name for alice with yaml and returns its revision.
func (e *env) project(name, yaml string) string {
	e.t.Helper()
	out, err := e.register("alice", name, "/home/alice/compose/"+name, &yaml)
	if err != nil {
		e.t.Fatalf("register %s: %v", name, err)
	}
	return out.Revision
}

func (e *env) save(actor, name, yaml, base string) (RevisionResult, error) {
	return e.s.Save(e.t.Context(), actor, name, SaveRequest{YAML: &yaml, BaseRevision: base}, &AuditEvent{})
}

func (e *env) get(actor, name string) (GetResult, error) {
	return e.s.Get(e.t.Context(), actor, name, &AuditEvent{})
}

func (e *env) setVars(actor, name string, set map[string]string, base string, del ...string) (VarsResult, error) {
	return e.s.VarsSave(e.t.Context(), actor, name, VarsSaveRequest{Set: set, Delete: del, BaseVarsRevision: base}, &AuditEvent{})
}

func (e *env) reveal(actor, name, key string) (RevealResult, error) {
	return e.s.VarsReveal(e.t.Context(), actor, name, key, &AuditEvent{}, func(AuditEvent) error { return nil })
}

func (e *env) importEnv(actor, name string, overwrite bool) (ImportResult, error) {
	return e.s.VarsImport(e.t.Context(), actor, name, ImportRequest{Overwrite: overwrite}, &AuditEvent{})
}

// wantCode checks the code and, if given, the reason of err.
func wantCode(t *testing.T, err error, code string, reason ...string) {
	t.Helper()
	e, ok := errors.AsType[*Error](err)
	if code == "" {
		if err != nil {
			t.Errorf("error = %v, want none", err)
		}
		return
	}
	if !ok || e.Code != code || len(reason) > 0 && e.Reason != reason[0] {
		got := ""
		if ok {
			got = e.Reason
		}
		t.Errorf("error = %v (reason %q), want %s %v", err, got, code, reason)
	}
}
