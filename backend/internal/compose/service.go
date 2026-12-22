package compose

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/registryauth"
)

// Config wires a [Service] in the root helper.
type Config struct {
	// StateDir is the state directory of the helper.
	StateDir                   string
	HelperSocket, DockerSocket string
	Lookup                     dockeredit.UserLookup
	// IsAdmin reports whether a user may act with Verwaltungszugriff.
	IsAdmin func(name string) bool
	Engine  Engine
	// Proofs knows where images came from; nil means no origin hints and no
	// records.
	Proofs ImageProofs
	Log    *slog.Logger
	// Policy is the host policy, nil if it was rejected; for stacks it only
	// warns (F-1).
	Policy *dockeredit.Policy
	// Reserved are the host ports of Dockpit and SSH.
	Reserved dockeredit.PortSet
	// Folders creates the missing bind folders (E-5); nil creates none.
	Folders dockeredit.StackFolderMaker
	// JobLock takes the lock the helper shares between all changing jobs; nil
	// uses one of this service.
	JobLock func() (release func(), ok bool)
	// Audit receives the records of jobs, which end after their request.
	Audit func(AuditEvent)
	// AuditSync reports a failed write. Without it a removal keeps every
	// network and volume.
	AuditSync func(AuditEvent) error
	// Credentials are the stored registry logins; nil means none. Registries
	// reads which of them must not be sent; without it none is.
	Credentials *registryauth.Store
	Registries  RegistryInfo
	// Probe replaces the availability check (tests); nil checks the host.
	Probe func(context.Context) Availability
}

// Service implements the compose operations. It is safe for concurrent use.
// One lock serialises all changing operations, also across their worker run;
// reading ones work on snapshots of the files.
type Service struct {
	store   store
	lookup  dockeredit.UserLookup
	isAdmin func(string) bool
	engine  Engine
	proofs  ImageProofs
	log     *slog.Logger
	fs      fsys
	probe   func(context.Context) Availability
	runner  fileRunner
	now     func() time.Time
	// The parts of the check.
	config                               configRunner
	mounts                               func() ([]dockeredit.MountEntry, error)
	sysNet                               string // /sys/class/net
	policy                               *dockeredit.Policy
	reserved                             dockeredit.PortSet
	folders                              dockeredit.StackFolderMaker
	stateDir, helperSocket, dockerSocket string
	gate                                 dockeredit.PreviewGate
	nonces                               dockeredit.NonceStore

	credentials *registryauth.Store
	registries  RegistryInfo

	// The parts of a deployment.
	up     upRunner
	socket func() (string, uint32, bool)
	lock   func() (func(), bool)
	runDir string
	audit  func(AuditEvent)
	// auditSync writes a record that must exist before a job goes on.
	auditSync func(AuditEvent) error
	// recovering is set while a killed job is being ended.
	recovering atomic.Bool
	recoverMu  sync.Mutex

	// mu serialises changes and guards the fields below.
	mu sync.Mutex
	// jobs are the running and recent jobs, active the stack one works on.
	jobs     map[string]*job
	active   string
	stopping bool
	changes  limiter
	reveals  limiter
	gets     limiter
	wg       sync.WaitGroup
}

// New returns a Service. Call [Service.Start] before using it.
func New(c Config) *Service {
	log := c.Log
	if log == nil {
		log = slog.Default()
	}
	checks := newChecker(c.DockerSocket)
	probe := c.Probe
	if probe == nil {
		probe = checks.check
	}
	audit := c.Audit
	if audit == nil {
		audit = func(AuditEvent) {}
	}
	auditSync := c.AuditSync
	if auditSync == nil {
		auditSync = func(AuditEvent) error { return errors.New("no audit") }
	}
	lock := c.JobLock
	if lock == nil {
		var own sync.Mutex
		lock = func() (func(), bool) {
			if !own.TryLock() {
				return nil, false
			}
			return own.Unlock, true
		}
	}
	return &Service{
		up: newUpUnit(), socket: checks.socket, lock: lock, runDir: composeRunDir, audit: audit, auditSync: auditSync, jobs: map[string]*job{},
		store: store{stateDir: c.StateDir}, lookup: c.Lookup, isAdmin: c.IsAdmin, engine: c.Engine, proofs: c.Proofs, log: log,
		probe: probe, runner: newFileUnit(c.HelperSocket, c.DockerSocket), now: time.Now,
		config: newConfigUnit(c.HelperSocket, c.DockerSocket), mounts: readMounts, sysNet: "/sys/class/net", policy: c.Policy,
		reserved: c.Reserved, credentials: c.Credentials, registries: c.Registries, folders: c.Folders, stateDir: c.StateDir, helperSocket: c.HelperSocket,
		dockerSocket: c.DockerSocket,
		changes:      limiter{limit: changeRate}, reveals: limiter{limit: revealRate}, gets: limiter{limit: getRate},
	}
}

// Start removes temporary files of interrupted writes, stops the units an
// earlier process may have left and ends its jobs. The latter runs in the
// background.
func (s *Service) Start() {
	if err := s.store.clean(); err != nil {
		s.log.Warn("compose storage", "error", err)
	}
	if u, ok := s.runner.(*fileUnit); ok {
		s.wg.Add(1)
		u.start(s.wg.Done)
	}
	if u, ok := s.config.(*configUnit); ok {
		s.wg.Add(1)
		u.start(s.wg.Done)
	}
	// Before anything else, also if the up unit cannot be proven inactive.
	s.removeAuthFiles()
	s.recovering.Store(true)
	s.wg.Go(func() { s.recover() })
}

// Wait waits for the background work of [Service.Start] and the running jobs.
func (s *Service) Wait() { s.wg.Wait() }

// Availability reports whether Compose can be used; it is checked anew at every
// call.
func (s *Service) Availability(ctx context.Context) Availability { return s.probe(ctx) }

// account is an admin whose home may hold projects.
type account struct {
	name, home string
	uid        uint32
}

// account looks name up anew. code is the error for an account that cannot be
// used.
func (s *Service) account(name, code string) (account, error) {
	bad := func(why string) (account, error) {
		return account{}, fail(code, ReasonAccount, errors.New(why))
	}
	if name == "root" || !dockeredit.ValidSecretOwnerName(name) || s.lookup == nil {
		return bad("account name not usable")
	}
	uid, home, err := s.lookup(name)
	switch {
	case err != nil:
		return bad("account lookup failed")
	case uid < minUID || uid > maxUID:
		return bad("uid out of range")
	case !validHome(home):
		return bad("home not usable")
	case s.isAdmin == nil || !s.isAdmin(name):
		return bad("not an admin")
	}
	return account{name: name, home: home, uid: uid}, nil
}

// load returns a registration with the error codes of the operations.
func (s *Service) load(name string) (*project, *variables, error) {
	p, v, err := s.store.load(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, fail(CodeNotFound, "", nil)
	case err != nil:
		return nil, nil, fail(CodeStorage, "", err)
	}
	return p, v, nil
}

// run runs the worker as a and checks its answer.
func (s *Service) run(ctx context.Context, a account, p filePlan) (fileAnswer, error) {
	p.Home, p.UID = a.home, a.uid
	if err := p.validate(); err != nil {
		return fileAnswer{}, fail(CodeInternal, "", err)
	}
	got, err := s.runner.Run(ctx, a.name, p)
	if err != nil {
		return fileAnswer{}, err
	}
	if err := got.check(p); err != nil {
		return fileAnswer{}, &Error{Code: CodeInternal, Unknown: p.writes(), Err: err}
	}
	return got, nil
}

// answerError maps the code of a worker answer, nil for ok.
func answerError(p filePlan, code string) error {
	cause := fmt.Errorf("file worker %s: %s", p.Op, code)
	switch code {
	case answerOK:
		return nil
	case answerMissing:
		return fail(CodeFileMissing, "", cause)
	case answerExists:
		return fail(CodeFileExists, "", cause)
	case answerUnreadable:
		return fail(CodeFileUnreadable, "", cause)
	case answerReadonly:
		return fail(CodeFileReadonly, "", cause)
	case answerInvalid:
		return fail(CodeFileInvalid, "", cause)
	case answerDirInvalid:
		return fail(CodeDirInvalid, ReasonSymlink, cause)
	case answerConflict:
		return fail(CodeRevision, "", cause)
	case answerOwnerChanged:
		return fail(CodeOwnerChanged, "", cause)
	}
	return fail(CodeInternal, "", cause)
}

// metadata stats the files of p; a folder reached through a link is refused.
func (s *Service) metadata(dir, file string) (metadata, error) {
	m, err := s.fs.stat(dir, file)
	if reason := dirReason(err); reason != "" {
		return m, fail(CodeDirInvalid, reason, err)
	}
	if err != nil {
		return m, fail(CodeInternal, "", err)
	}
	return m, nil
}

// isOwner reports whether a is the registered owner of p.
func isOwner(a account, p *project) bool { return a.name == p.OwnerName && a.uid == p.OwnerUID }

// writable returns why a may not change p, or nil (spec §3.3, F-4, F-7). Both
// the folder and the file must exist and belong to the owner.
func (s *Service) writable(a account, p *project) error {
	m, err := s.metadata(p.Dir, p.File)
	switch {
	case err != nil:
		return err
	case !m.ownedBy(p.OwnerUID):
		return fail(CodeOwnerChanged, "", nil)
	case !isOwner(a, p):
		return fail(CodeFileReadonly, "", nil)
	case dirBelow(a.home, p.Dir) != "":
		// Not an internal error: the worker writes below the home only.
		return fail(CodeFileReadonly, ReasonAccount, nil)
	case m.irregular:
		return fail(CodeFileInvalid, "", nil)
	case !m.fileExists:
		return fail(CodeFileMissing, "", nil)
	}
	return nil
}

func newEvent(ev *AuditEvent, name string, p *project) {
	ev.Stack = name
	if p != nil {
		ev.Dir, ev.File, ev.OwnerUID = p.Dir, p.File, p.OwnerUID
	}
}

// Get returns the file and the metadata of a project, read as actor.
func (s *Service) Get(ctx context.Context, actor, name string, ev *AuditEvent) (GetResult, error) {
	var none GetResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	a, err := s.account(actor, CodeFileUnreadable)
	if err != nil {
		return none, err
	}
	if err := s.gets.allow(actor, s.now()); err != nil {
		return none, err
	}
	p, v, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	m, err := s.metadata(p.Dir, p.File)
	if err != nil {
		return none, err
	}
	out := GetResult{Name: name, Dir: p.Dir, File: p.File, Owner: p.OwnerName, FileState: FileOK,
		Profiles: append([]string{}, p.Profiles...), Variables: v.names(), VarsRevision: v.VarsRevision,
		LastOutcome: p.LastOutcome, LastJobID: p.LastJobID}
	if d := p.Deployed; d != nil {
		out.Deployed = &DeployedInfo{At: d.At, By: d.By, Revision: d.Revision, VarsRevision: d.VarsRevision,
			Profiles: append([]string{}, d.Profiles...)}
	}
	switch {
	case !m.ownedBy(p.OwnerUID):
		out.FileState, out.ReadonlyReason = FileOwnerChanged, ReadonlyOwnerChanged
	case !isOwner(a, p):
		out.ReadonlyReason = ReadonlyNotOwner
	case dirBelow(a.home, p.Dir) != "":
		// The home of the owner moved away from the folder.
		out.ReadonlyReason = ReadonlyAccount
	default:
		out.Writable = true
	}
	plan := filePlan{Op: opRead, Dir: p.Dir, File: p.File}
	got, err := s.run(ctx, a, plan)
	if err != nil {
		return none, err
	}
	if got.Code == answerMissing {
		// Only the owner learns that it is gone (L-12).
		if !isOwner(a, p) {
			return none, fail(CodeFileUnreadable, "", nil)
		}
		out.FileState, out.Writable = FileMissing, false
		return out, nil
	}
	if err := answerError(plan, got.Code); err != nil {
		return none, err
	}
	out.YAML, out.Revision, out.ACL = string(got.Content), got.Revision, got.ACL
	out.ChangedOutside = got.Revision != p.SavedRevision
	ev.Revision = got.Revision
	return out, nil
}

func validYAML(y string) error {
	if len(y) > MaxYAML || !utf8.ValidString(y) {
		return fail(CodeFileInvalid, "", errors.New("size or encoding"))
	}
	return nil
}

// Register adds a project: with YAML the file is created, without it an
// existing file of the actor is taken over.
func (s *Service) Register(ctx context.Context, actor, name string, in RegisterRequest, ev *AuditEvent) (RevisionResult, error) {
	var none RevisionResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	if !ValidFile(in.File) {
		return none, fail(CodeBadRequest, "", nil)
	}
	a, err := s.account(actor, CodeFileReadonly)
	if err != nil {
		return none, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return none, err
	}
	if reason := dirBelow(a.home, in.Dir); reason != "" {
		return none, fail(CodeDirInvalid, reason, nil)
	}
	ev.Dir, ev.File, ev.OwnerUID = in.Dir, in.File, a.uid
	if in.YAML != nil {
		if err := validYAML(*in.YAML); err != nil {
			return none, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.idle(name); err != nil {
		return none, err
	}
	if err := s.free(name, in.Dir); err != nil {
		return none, err
	}
	m, err := s.metadata(in.Dir, in.File)
	if err != nil {
		return none, err
	}
	foreign := fail(CodeFileReadonly, ReasonOwner, nil)
	plan := filePlan{Op: opRead, Dir: in.Dir, File: in.File}
	if in.YAML != nil {
		plan.Op, plan.Content = opCreate, []byte(*in.YAML)
	} else if !m.ownedBy(a.uid) {
		return none, foreign
	}
	got, err := s.run(ctx, a, plan)
	if err != nil {
		return none, err
	}
	ev.CreatedDirs = boundDirs(got.Created)
	if err := answerError(plan, got.Code); err != nil {
		return none, err
	}
	// The files are what the worker saw; root looks at their owner again. A
	// created file is there whatever happens now.
	after := func(err error) error {
		if plan.Op == opCreate {
			return written(err)
		}
		return err
	}
	if m, err = s.metadata(in.Dir, in.File); err != nil {
		return none, after(err)
	}
	if !m.dirExists || !m.fileExists || !m.ownedBy(a.uid) {
		return none, after(foreign)
	}
	ev.Revision = got.Revision
	now := s.now().UTC()
	p := project{Version: 1, Name: name, Dir: in.Dir, File: in.File, OwnerUID: a.uid, OwnerName: a.name,
		CreatedBy: a.name, CreatedAt: now, SavedRevision: got.Revision, SavedBy: a.name, SavedAt: now, Profiles: []string{}}
	if err := s.writeProject(&p); err != nil {
		return none, after(err)
	}
	return RevisionResult{Revision: got.Revision}, nil
}

// free checks that name and dir are not taken and the limit is not reached.
// The caller holds mu.
func (s *Service) free(name, dir string) error {
	switch _, _, err := s.store.load(name); {
	case err == nil:
		return fail(CodeExists, "", nil)
	case !errors.Is(err, fs.ErrNotExist):
		return fail(CodeStorage, "", err)
	}
	names, err := s.store.names()
	if err != nil {
		return fail(CodeStorage, "", err)
	}
	if len(names) >= maxProjects {
		return fail(CodeLimit, "", nil)
	}
	for _, other := range names {
		if p, _, err := s.store.load(other); err == nil && p.Dir == dir {
			return fail(CodeDirInvalid, ReasonInUse, nil)
		}
	}
	return nil
}

func (s *Service) writeProject(p *project) error {
	if err := p.validate(p.Name); err != nil {
		return fail(CodeInternal, "", err)
	}
	data, err := encodeJSON(p)
	if err == nil && len(data) > maxProjectFile {
		err = errors.New("project.json too large")
	}
	if err == nil {
		err = s.store.write(p.Name, projectFile, data)
	}
	if err != nil {
		return fail(CodeStorage, "", err)
	}
	return nil
}

// written reports a failure after the compose file was written: the change is
// there although the request failed, so the outcome is unknown and not a
// refusal.
func written(err error) error {
	return &Error{Code: CodeInternal, Unknown: true, Err: err}
}

// Save replaces the compose file if it still has the base revision.
func (s *Service) Save(ctx context.Context, actor, name string, in SaveRequest, ev *AuditEvent) (RevisionResult, error) {
	var none RevisionResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	if in.YAML == nil || !ValidRevision(in.BaseRevision) {
		return none, fail(CodeBadRequest, "", nil)
	}
	ev.BaseRevision = in.BaseRevision
	a, err := s.account(actor, CodeFileReadonly)
	if err != nil {
		return none, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return none, err
	}
	if err := validYAML(*in.YAML); err != nil {
		return none, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.idle(name); err != nil {
		return none, err
	}
	p, _, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	if err := s.writable(a, p); err != nil {
		return none, err
	}
	plan := filePlan{Op: opWrite, Dir: p.Dir, File: p.File, BaseRevision: in.BaseRevision, Content: []byte(*in.YAML)}
	got, err := s.run(ctx, a, plan)
	if err != nil {
		return none, err
	}
	if err := answerError(plan, got.Code); err != nil {
		return none, err
	}
	ev.Revision = got.Revision
	p.SavedRevision, p.SavedBy, p.SavedAt = got.Revision, a.name, s.now().UTC()
	if err := s.writeProject(p); err != nil {
		return none, written(err)
	}
	return RevisionResult{Revision: got.Revision}, nil
}

// storeVars replaces the variables of a project with next and returns them
// with a new revision, or old unchanged. The caller holds mu.
func (s *Service) storeVars(name, actor string, old *variables, next map[string]string) (*variables, error) {
	if maps.Equal(old.asMap(), next) {
		return old, nil
	}
	if err := checkVars(next); err != nil {
		return nil, err
	}
	v := &variables{Version: 1, VarsRevision: newVarsRevision(), ChangedBy: actor, ChangedAt: s.now().UTC(), Vars: []variable{}}
	for _, k := range slices.Sorted(maps.Keys(next)) {
		v.Vars = append(v.Vars, variable{K: k, V: next[k]})
	}
	data, err := encodeJSON(v)
	if err != nil {
		return nil, fail(CodeInternal, "", errors.New("encode variables"))
	}
	if len(data) > maxVarsFile {
		return nil, variableError(ReasonLimit, "")
	}
	if err := s.store.write(name, varsFile, data); err != nil {
		return nil, fail(CodeStorage, "", err)
	}
	return v, nil
}

// VarsSave sets and deletes variables of a project of the actor.
func (s *Service) VarsSave(ctx context.Context, actor, name string, in VarsSaveRequest, ev *AuditEvent) (VarsResult, error) {
	var none VarsResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	a, err := s.account(actor, CodeFileReadonly)
	if err != nil {
		return none, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return none, err
	}
	for _, k := range in.Delete {
		if _, both := in.Set[k]; both {
			return none, fail(CodeBadRequest, "", nil)
		}
		if !ValidKeyForm(k) {
			return none, variableError(ReasonName, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(in.Set)) {
		if reason := keyReason(k); reason != "" {
			return none, variableError(reason, k)
		}
		if !ValidValue(in.Set[k]) {
			return none, variableError(ReasonValue, k)
		}
	}
	// Both audit sides name what was asked for, also if it fails.
	ev.Vars, ev.Removed = slices.Sorted(maps.Keys(in.Set)), slices.Sorted(slices.Values(in.Delete))
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return none, &Error{Code: CodeBusy, RetryAfter: 2}
	}
	if err := s.idle(name); err != nil {
		return none, err
	}
	p, v, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	if err := s.writable(a, p); err != nil {
		return none, err
	}
	if in.BaseVarsRevision != v.VarsRevision {
		return none, fail(CodeRevision, "", nil)
	}
	next := maps.Clone(v.asMap())
	maps.Copy(next, in.Set)
	for _, k := range in.Delete {
		delete(next, k)
	}
	stored, err := s.storeVars(name, a.name, v, next)
	if err != nil {
		return none, err
	}
	return VarsResult{VarsRevision: stored.VarsRevision, Variables: stored.names()}, nil
}

// VarsReveal returns one value to an admin who may read the compose file.
// record is called with the successful event before the value is returned; if
// it fails, there is no value (spec §12).
func (s *Service) VarsReveal(ctx context.Context, actor, name, key string, ev *AuditEvent,
	record func(AuditEvent) error) (RevealResult, error) {
	var none RevealResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	a, err := s.account(actor, CodeFileUnreadable)
	if err != nil {
		return none, err
	}
	if err := s.reveals.allow(actor, s.now()); err != nil {
		return none, err
	}
	if !ValidKeyForm(key) {
		return none, variableError(ReasonName, key)
	}
	ev.Vars = []string{key}
	p, v, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	plan := filePlan{Op: opRead, Dir: p.Dir, File: p.File}
	got, err := s.run(ctx, a, plan)
	if err != nil {
		return none, err
	}
	switch {
	case got.Code == answerMissing && isOwner(a, p):
	case got.Code == answerMissing:
		return none, fail(CodeFileUnreadable, "", nil)
	default:
		if err := answerError(plan, got.Code); err != nil {
			return none, err
		}
	}
	value, ok := v.asMap()[key]
	if !ok {
		return none, variableError(ReasonUnknown, key)
	}
	done := *ev
	done.Outcome = OutcomeSuccess
	if err := record(done); err != nil {
		return none, fail(CodeInternal, "", fmt.Errorf("audit: %w", err))
	}
	ev.Outcome = OutcomeSuccess
	return RevealResult{Value: value}, nil
}

// VarsImport reads the .env file of the project folder as the owner and adds
// its variables.
func (s *Service) VarsImport(ctx context.Context, actor, name string, in ImportRequest, ev *AuditEvent) (ImportResult, error) {
	var none ImportResult
	if !ValidName(name) {
		return none, fail(CodeNotFound, "", nil)
	}
	ev.Stack = name
	a, err := s.account(actor, CodeFileReadonly)
	if err != nil {
		return none, err
	}
	if err := s.changes.allow(actor, s.now()); err != nil {
		return none, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.idle(name); err != nil {
		return none, err
	}
	p, v, err := s.load(name)
	if err != nil {
		return none, err
	}
	newEvent(ev, name, p)
	if err := s.writable(a, p); err != nil {
		return none, err
	}
	plan := filePlan{Op: opDotenv, Dir: p.Dir, File: dotenvName}
	got, err := s.run(ctx, a, plan)
	if err != nil {
		return none, err
	}
	// writable saw folder and compose file, so only the .env file is missing.
	if got.Code == answerMissing {
		return none, fail(CodeFileMissing, ReasonDotenv, errors.New("no .env file"))
	}
	if err := answerError(plan, got.Code); err != nil {
		return none, err
	}

	entries, skipped := parseDotenv(got.Content)
	next := v.asMap()
	total := 0
	for k, val := range next {
		total += len(k) + len(val)
	}
	out := ImportResult{Imported: []string{}}
	for _, e := range entries {
		old, exists := next[e.key]
		size := total + len(e.key) + len(e.value)
		if exists {
			size -= len(e.key) + len(old)
		}
		switch {
		case exists && !in.Overwrite:
			skipped = append(skipped, Skipped{Line: e.line, Reason: SkipExists})
		case !exists && len(next) >= maxVars, size > maxVarsTotal:
			skipped = append(skipped, Skipped{Line: e.line, Reason: SkipLimit})
		default:
			next[e.key], total = e.value, size
			out.Imported = append(out.Imported, e.key)
		}
	}
	stored, err := s.storeVars(name, a.name, v, next)
	if err != nil {
		return none, err
	}
	slices.Sort(out.Imported)
	slices.SortFunc(skipped, func(x, y Skipped) int { return x.Line - y.Line })
	ev.Vars, ev.Skipped = out.Imported, min(len(skipped), maxSkipped)
	out.Skipped = append([]Skipped{}, skipped[:min(len(skipped), maxSkipped)]...)
	out.VarsRevision = stored.VarsRevision
	return out, nil
}
