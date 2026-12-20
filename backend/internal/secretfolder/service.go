package secretfolder

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// checkTimeout bounds one check (spec §6); a hung file system must not hold a
// request. ownerTimeout bounds the account check of one owner where several
// owners are checked in a row (start and list).
const (
	checkTimeout = 5 * time.Second
	ownerTimeout = time.Second
)

// maxChecks bounds the preview and apply checks of all admins that run or
// hang at once, and with them the goroutines a hung file system can pin.
const maxChecks = 16

// Nonce kinds: one is never valid for the other operation (spec §5).
const (
	kindApply  = "secret_folder_apply"
	kindRevoke = "secret_folder_revoke"
)

// Config are the dependencies of [New].
type Config struct {
	// StateDir holds the store (production: /var/lib/dockpit-helper).
	StateDir string
	// Policy is nil when the host policy was rejected.
	Policy *dockeredit.Policy
	// TrustedPolicyRoots are the policy secretRoots that passed the start
	// check; the others are listed as blocked.
	TrustedPolicyRoots []string
	Lookup             dockeredit.UserLookup
	// IsAdmin is the helper's elevation rule.
	IsAdmin func(name string) bool
	Log     *slog.Logger
	// Audit receives the events the service records itself (start).
	Audit func(AuditEvent)
	// HelperSocket and DockerSocket are the configured sockets the folder
	// unit must not reach.
	HelperSocket, DockerSocket string
}

// Service implements the folder operations of the helper. It is safe for
// concurrent use.
type Service struct {
	store         store
	fs            hostFS
	policy        *dockeredit.Policy
	trustedRoots  []string
	lookup        dockeredit.UserLookup
	isAdmin       func(string) bool
	hardlinksPath string
	log           *slog.Logger
	audit         func(AuditEvent)
	storeBroken   bool

	unit                       folderUnit
	helperSocket, dockerSocket string
	// journal is replaced by [Service.Start].
	journal *journal
	// pendingDone says that the pending file needs no interrupted entry: its
	// plan was never sent, or its outcome is verified. applying guards it.
	pendingDone                 bool
	forwardLimit, rollbackLimit time.Duration

	nonces       dockeredit.NonceStore
	previews     dockeredit.PreviewLimiter
	applying     sync.Mutex
	timeout      time.Duration
	ownerTimeout time.Duration
	// ownerSlots holds one slot per owner, so a hung home pins one goroutine
	// and delays only the checks of that owner.
	slotMu     sync.Mutex
	ownerSlots map[string]chan struct{}
	// checks names the admins whose preview or apply check is running: one
	// per admin (spec §5), so a hung home blocks only its owner. An entry
	// exists only while its check runs; its channel is closed at the end.
	checks map[string]chan struct{}
	// startup holds the goroutines of [Service.Start].
	startup sync.WaitGroup
	now     func() time.Time
}

// New returns a Service. Call [Service.Start] before using it.
func New(c Config) *Service {
	log := c.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{
		store: store{dir: c.StateDir}, policy: c.Policy, trustedRoots: slices.Clone(c.TrustedPolicyRoots),
		lookup: c.Lookup, isAdmin: c.IsAdmin, hardlinksPath: dockeredit.ProtectedHardlinksPath,
		log: log, audit: c.Audit, timeout: checkTimeout, ownerTimeout: ownerTimeout, now: time.Now,
		ownerSlots: map[string]chan struct{}{},
		checks:     map[string]chan struct{}{},

		helperSocket: c.HelperSocket, dockerSocket: c.DockerSocket,
		unit:         newUnitControl(c.HelperSocket, c.DockerSocket),
		journal:      &journal{dir: c.StateDir},
		forwardLimit: forwardLimit, rollbackLimit: rollbackLimit,
	}
}

// Start loads the store and the journal and records the releases that have no
// effect. A rejected store switches every UI release off, a rejected journal
// file only the changes; the files stay as they are. A pending plan of an
// earlier process is moved to interrupted once the unit is proven inactive;
// until then apply answers busy.
//
// Only the state files are read before Start returns. The account checks touch the
// homes, which may hang (NFS), so they run in their own goroutine and must
// not delay the helper's socket; a check that never returns ends with the
// process.
func (s *Service) Start() {
	// The store comes first: closing a pending plan names its release.
	err := s.store.load()
	s.startJournal()
	if err != nil {
		s.storeBroken = true
		s.log.Error("secret folder store rejected", "error", err)
		s.record(AuditEvent{Operation: OpStoreRejected, Outcome: "unavailable"})
		return
	}
	folders := s.store.all()
	s.startup.Go(func() { s.reportInactive(folders) })
}

// startJournal reads the journal and closes a pending plan in the background,
// without an automatic rollback (spec §7.5).
func (s *Service) startJournal() {
	s.journal = openJournal(s.store.dir, s.store.owner)
	for _, f := range []struct {
		err    error
		reason string
	}{{s.journal.pendingErr, ReasonPendingInvalid}, {s.journal.interruptedErr, ReasonInterruptedInvalid}} {
		if f.err != nil {
			s.log.Error("secret folder journal rejected", "error", f.err)
			s.record(AuditEvent{Operation: OpStoreRejected, Outcome: "unavailable", Reason: f.reason})
		}
	}
	if _, pending := s.journal.pendingPlan(); !pending || !s.journal.changesAllowed() {
		return
	}
	s.applying.Lock()
	s.startup.Go(func() {
		defer s.applying.Unlock()
		if !s.closeEarlierRun() {
			s.log.Warn("secret folder pending plan is not closed yet")
		}
	})
}

// reportInactive records one release_inactive event per release of folders
// that has no effect, each owner check under its time limit.
func (s *Service) reportInactive(folders []Folder) {
	for _, f := range folders {
		reason := s.inactiveReason(f)
		if reason == "" {
			switch o := s.checkOwner(context.Background(), f.Owner); {
			case o.reason == ReasonTimeout:
				reason = ReasonTimeout
			case o.reason != "":
				reason = ReasonAccount
			case o.uid != f.UID:
				reason = ReasonUIDChanged
			}
		}
		if reason != "" {
			s.record(AuditEvent{Operation: OpReleaseInactive, Outcome: "inactive", ID: f.ID,
				Owner: f.Owner, OwnerUID: f.UID, Reason: reason})
		}
	}
}

// ownerCheck is the account check of one owner: uid, or why not.
type ownerCheck struct {
	uid uint32
	// reason is an account reason or [ReasonTimeout].
	reason string
}

// checkOwner runs [Service.account] for name under the owner's time limit.
func (s *Service) checkOwner(ctx context.Context, name string) ownerCheck {
	o, err := onOwner(ctx, s, name, func() ownerCheck {
		uid, reason := s.account(name)
		return ownerCheck{uid, reason}
	})
	if err != nil {
		return ownerCheck{reason: ReasonTimeout}
	}
	return o
}

// onOwner runs fn, which touches the home of name, in its own goroutine. It
// waits at most ownerTimeout, for the owner's slot included; the slot stays
// taken until fn returns.
func onOwner[T any](ctx context.Context, s *Service, name string, fn func() T) (T, error) {
	var zero T
	s.slotMu.Lock()
	slot := s.ownerSlots[name]
	if slot == nil {
		slot = make(chan struct{}, 1)
		s.ownerSlots[name] = slot
	}
	s.slotMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, s.ownerTimeout)
	defer cancel()
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return zero, errTimeout
	}
	done := make(chan T, 1)
	go func() {
		v := fn()
		<-slot // free before the caller sees the result
		done <- v
	}()
	select {
	case v := <-done:
		return v, nil
	case <-ctx.Done():
		return zero, errTimeout
	}
}

func (s *Service) record(e AuditEvent) {
	if s.audit != nil {
		s.audit(e)
	}
}

// DropGrant invalidates the confirmations of an elevation grant.
func (s *Service) DropGrant(grant [sha256.Size]byte) { s.nonces.DropGrant(grant) }

func (s *Service) enabled() bool { return s.policy != nil && s.policy.AllowUISecretRoots }

func (s *Service) policyRoots() []string {
	if s.policy == nil {
		return nil
	}
	return s.policy.SecretRoots
}

// reservedRoots are the secrets folders of the policy and of every admin. An
// unreadable store reserves everything.
func (s *Service) reservedRoots() []string {
	if s.storeBroken {
		return []string{"/"}
	}
	roots := slices.Clone(s.policyRoots())
	for _, f := range s.store.all() {
		roots = append(roots, f.abs())
	}
	return roots
}

// inactiveReason is why f has no effect without touching the file system.
func (s *Service) inactiveReason(f Folder) string {
	switch {
	case !s.enabled():
		return ReasonSwitchOff
	case slices.ContainsFunc(s.policyRoots(), func(r string) bool { return overlaps(r, f.abs()) }):
		return ReasonPolicyOverlap
	}
	return ""
}

// usable reports whether release operations may run at all.
func (s *Service) usable() error {
	switch {
	case s.storeBroken || s.policy == nil:
		return fail(CodeUnavailable, nil)
	case !s.enabled():
		return fail(CodeDisabled, nil)
	}
	return nil
}

var (
	errBusy    = errors.New("a check is running")
	errTimeout = errors.New("check timed out")
)

// acquireCheck takes the check slot of actor without waiting. It fails while a
// check of actor is running, or [maxChecks] checks of other admins are.
func (s *Service) acquireCheck(actor string) (release func(), ok bool) {
	s.slotMu.Lock()
	defer s.slotMu.Unlock()
	if _, running := s.checks[actor]; running || len(s.checks) >= maxChecks {
		return nil, false
	}
	return s.takeCheck(actor), true
}

// awaitCheck takes the check slot of actor, waiting until ctx ends. The global
// limit does not apply.
func (s *Service) awaitCheck(ctx context.Context, actor string) (release func(), err error) {
	for {
		s.slotMu.Lock()
		done, running := s.checks[actor]
		if !running {
			release = s.takeCheck(actor)
			s.slotMu.Unlock()
			return release, nil
		}
		s.slotMu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, errTimeout
		}
	}
}

// takeCheck marks the check of actor as running. The caller holds slotMu.
func (s *Service) takeCheck(actor string) (release func()) {
	done := make(chan struct{})
	s.checks[actor] = done
	return func() {
		s.slotMu.Lock()
		defer s.slotMu.Unlock()
		delete(s.checks, actor)
		close(done)
	}
}

// bounded runs fn in its own goroutine under a time limit. It calls release
// only when fn returns, so a hung system call keeps its slot and pins one
// goroutine only.
func bounded[T any](ctx context.Context, release func(), limit time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	ctx, cancel := context.WithTimeout(ctx, limit)
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer cancel()
		v, err := fn(ctx)
		release() // free before the caller sees the result
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		// A result that arrived together with the cancel still counts.
		select {
		case r := <-done:
			return r.v, r.err
		default:
			return zero, errTimeout
		}
	}
}

// checkError classifies a failed bounded run.
func checkError(err error) error {
	if errors.Is(err, errBusy) {
		return fail(CodeBusy, nil)
	}
	return fail(CodeUnavailable, err)
}

// checked is the result of one check of a folder.
type checked struct {
	account    string
	uid        uint32
	findings   []Finding
	warnings   []string
	releasable bool
	// reached reports that the folder itself could be opened; dev and ino
	// identify it.
	reached  bool
	dev, ino uint64
	// What the planner needs: the folder relative to the home, all findings
	// (findings above is bounded), the changeable objects and the level of
	// the first absent segment.
	rel     string
	items   []item
	objects []object
	absent  int
}

// inspect checks the folder rel of name: account, chain, content and policy
// overlap (spec §6). It only reads metadata.
func (s *Service) inspect(ctx context.Context, name, rel string) (checked, error) {
	var out checked
	uid, reason := s.account(name)
	if reason != "" {
		out.account = reason
		return out, nil
	}
	out.uid, out.rel = uid, rel
	c, err := s.fs.walkChain(name, uid, strings.Split(rel, "/"))
	if c != nil {
		defer c.close()
	}
	if err != nil {
		return out, err
	}
	if c.fd >= 0 {
		out.reached, out.dev, out.ino = true, uint64(c.st.Dev), c.st.Ino
		if err := s.fs.walkTree(ctx, c, name, uid, rel); err != nil {
			return out, err
		}
	}
	abs := path.Join(homeOf(name), rel)
	if slices.ContainsFunc(s.policyRoots(), func(r string) bool { return overlaps(r, abs) }) {
		c.add(FindPolicyOverlap, 0, rel, nil, true)
	}
	out.releasable = c.firstBlocking() == nil
	out.warnings = s.fs.addCommands(c, name)
	sortItems(c.items)
	// releasable is decided above from all findings, never from what fits
	// into the answer.
	out.findings = boundFindings(c.items, maxFindingsBytes)
	out.items, out.objects, out.absent = c.items, c.objects, c.absent
	for _, it := range c.items {
		if (it.Code == FindLooseMode || it.Code == FindContainsCompose) && !slices.Contains(out.warnings, it.Code) {
			out.warnings = append(out.warnings, it.Code)
		}
	}
	return out, nil
}

// sortItems puts the blocking findings first, so a bound never hides them.
func sortItems(items []item) {
	slices.SortStableFunc(items, func(a, b item) int {
		switch {
		case a.blocking == b.blocking:
			return 0
		case a.blocking:
			return -1
		}
		return 1
	})
}

// boundFindings returns the findings of items, in their order, as far as
// they fit into one answer: at most maxEntries and maxBytes encoded.
func boundFindings(items []item, maxBytes int) []Finding {
	out := []Finding{}
	size := 0
	for _, it := range items {
		f := it.Finding
		f.Entry = clip(f.Entry)
		if len(f.ManualCommand) > MaxCommandLen {
			f.ManualCommand = ""
		}
		b, err := json.Marshal(f) // escapes at least as much as any sink
		if err != nil {
			continue
		}
		if size += len(b) + 1; size > maxBytes || len(out) == maxEntries {
			break
		}
		out = append(out, f)
	}
	return out
}

func (s *Service) runCheck(ctx context.Context, actor, rel string) (checked, error) {
	release, ok := s.acquireCheck(actor)
	if !ok {
		return checked{}, checkError(errBusy)
	}
	out, err := bounded(ctx, release, s.timeout, func(ctx context.Context) (checked, error) {
		return s.inspect(ctx, actor, rel)
	})
	if err != nil {
		return checked{}, checkError(err)
	}
	if out.account != "" {
		return checked{}, &Error{Code: CodeAccount, Reason: out.account}
	}
	return out, nil
}

func nonceError(err error) error {
	if errors.Is(err, dockeredit.ErrNonceLimit) {
		return fail(CodeTooMany, nil)
	}
	return fail(CodeNonce, err)
}

func conflictError(err error) error {
	switch {
	case errors.Is(err, errConflict):
		return fail(CodeConflict, nil)
	case errors.Is(err, errLimit):
		return fail(CodeLimit, nil)
	}
	return err
}

func (s *Service) limit(actor string) (func(), error) {
	release, err := s.previews.Acquire(actor, s.now())
	if err != nil {
		return nil, fail(CodeRateLimited, nil)
	}
	return release, nil
}

// DecodePreview decodes the body of preview strictly and applies the default
// fix "minimal".
func DecodePreview(r io.Reader) (PreviewRequest, error) {
	var req PreviewRequest
	if err := dockeredit.DecodeStrict(r, MaxBody, &req); err != nil {
		return PreviewRequest{}, fail(CodeInvalid, err)
	}
	if req.Fix == "" {
		req.Fix = FixMinimal
	}
	if !ValidPath(req.Path) || !slices.Contains([]string{FixNone, FixMinimal, FixStrict}, req.Fix) {
		return PreviewRequest{}, fail(CodeInvalid, nil)
	}
	return req, nil
}

// MaxBody bounds every request body of the folder routes (spec §5).
const MaxBody = 1 << 10

// DecodeConfirm decodes the body of apply and revoke strictly.
func DecodeConfirm(r io.Reader) (ConfirmRequest, error) {
	var req ConfirmRequest
	if err := dockeredit.DecodeStrict(r, MaxBody, &req); err != nil {
		return ConfirmRequest{}, fail(CodeInvalid, err)
	}
	if !ValidNonce(req.ConfirmNonce) || req.ConfirmName == "" || len(req.ConfirmName) > MaxConfirmName {
		return ConfirmRequest{}, fail(CodeInvalid, nil)
	}
	return req, nil
}

// Preview serves docker.stack.folder.preview for the admin actor of the
// grant. It changes nothing. While changes are unavailable, create or a fix
// other than "none" is refused.
func (s *Service) Preview(ctx context.Context, actor string, grant [sha256.Size]byte, req PreviewRequest, ev *AuditEvent) (*PreviewResult, error) {
	ev.Create, ev.Fix = req.Create, req.Fix
	if !ValidPath(req.Path) {
		return nil, fail(CodeInvalid, nil)
	}
	ev.Path = req.Path
	s.nameRelease(ev, actor, req.Path)
	if err := s.usable(); err != nil {
		return nil, err
	}
	unavailable := s.unavailable(ctx, actor)
	if (req.Create || req.Fix != FixNone) && unavailable != nil {
		return nil, &Error{Code: CodeUnavailable, ChangesUnavailable: true, Err: unavailable}
	}
	// SF-10: the result must be a valid secret root.
	if !dockeredit.ValidSecretOwnerName(actor) {
		return nil, &Error{Code: CodeAccount, Reason: AccountName}
	}
	if !validFolder(actor, req.Path) {
		return nil, fail(CodeInvalid, nil)
	}
	release, err := s.limit(actor)
	if err != nil {
		return nil, err
	}
	defer release()
	p, err := s.planFolder(ctx, actor, req.Path, req.Create, req.Fix)
	if err != nil {
		return nil, err
	}
	if err := s.place(actor, req.Path, p); err != nil {
		return nil, err
	}
	ev.addCodes(p.findings)
	out := &PreviewResult{Path: req.Path, ChangesUnavailable: unavailable != nil, Findings: p.findings,
		Changes: p.views, Commands: p.commands, Warnings: p.warnings, Releasable: p.releasable}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	if !p.releasable {
		return out, nil
	}
	if p.entry != nil {
		out.Warnings = append(out.Warnings, WarnInterruptedCleared)
	}
	// The store entry comes last.
	out.Commands = append(out.Commands, "# "+StoreName+": "+path.Join(homeOf(actor), req.Path))
	nonce, exp, err := s.nonces.Issue(&dockeredit.Plan{Kind: kindApply, User: actor, GrantHash: grant,
		Name: req.Path, FolderCreate: req.Create, FolderFix: req.Fix, PlanHash: p.hash}, s.now())
	if err != nil {
		return nil, nonceError(err)
	}
	out.ConfirmNonce, out.ExpiresAt = nonce, &exp
	return out, nil
}

func (s *Service) find(id string) (Folder, bool) {
	all := s.store.all()
	i := slices.IndexFunc(all, func(f Folder) bool { return f.ID == id })
	if i < 0 {
		return Folder{}, false
	}
	return all[i], true
}

// nameEntry records the release f as the affected entry of ev.
func nameEntry(ev *AuditEvent, f Folder) {
	ev.ID, ev.Owner, ev.OwnerUID = f.ID, f.Owner, f.UID
}

// nameRelease records the stored release of actor for exactly rel, if there
// is one, as the affected entry of ev (spec §11).
func (s *Service) nameRelease(ev *AuditEvent, actor, rel string) {
	all := s.store.all()
	if i := slices.IndexFunc(all, func(f Folder) bool { return f.Owner == actor && f.Path == rel }); i >= 0 {
		nameEntry(ev, all[i])
	}
}

// RevokePreview serves docker.stack.folder.revoke.preview for any stored
// release. It looks neither at the file system nor at the owner's account and
// works with the switch off.
func (s *Service) RevokePreview(actor string, grant [sha256.Size]byte, id string, ev *AuditEvent) (*RevokePreviewResult, error) {
	if !ValidID(id) {
		return nil, fail(CodeNotFound, nil)
	}
	ev.ID = id
	if s.storeBroken {
		return nil, fail(CodeUnavailable, nil)
	}
	release, err := s.limit(actor)
	if err != nil {
		return nil, err
	}
	defer release()
	f, ok := s.find(id)
	if !ok {
		return nil, fail(CodeNotFound, nil)
	}
	ev.Path, ev.Owner, ev.OwnerUID = f.Path, f.Owner, f.UID
	nonce, exp, err := s.nonces.Issue(&dockeredit.Plan{Kind: kindRevoke, User: actor, GrantHash: grant,
		ContainerID: id, Name: f.Path}, s.now())
	if err != nil {
		return nil, nonceError(err)
	}
	return &RevokePreviewResult{ID: f.ID, Owner: f.Owner, OwnerUID: f.UID, Own: f.Owner == actor, Path: f.Path,
		CreatedAt: f.CreatedAt, ConfirmName: f.Path, ConfirmNonce: nonce, ExpiresAt: exp}, nil
}

// Revoke serves docker.stack.folder.revoke: it removes the entry, nothing
// else. It never waits for an apply or a check.
func (s *Service) Revoke(actor string, grant [sha256.Size]byte, id string, req ConfirmRequest, ev *AuditEvent) (Folder, error) {
	if !ValidID(id) {
		return Folder{}, fail(CodeNotFound, nil)
	}
	ev.ID = id
	if s.storeBroken {
		return Folder{}, fail(CodeUnavailable, nil)
	}
	// A refused revoke names the entry it was aimed at.
	if f, ok := s.find(id); ok {
		ev.Path = f.Path
		nameEntry(ev, f)
	}
	plan, err := s.nonces.Take(req.ConfirmNonce, actor, grant, kindRevoke, id, s.now())
	if err != nil {
		return Folder{}, nonceError(err)
	}
	ev.Path = plan.Name
	if req.ConfirmName != plan.Name {
		return Folder{}, fail(CodeInvalid, nil)
	}
	f, err := s.store.remove(id)
	if errors.Is(err, errNotDurable) {
		s.log.Warn("secret folder store", "error", err)
		ev.Reason, err = ReasonNotDurable, nil
	}
	if errors.Is(err, errNotFound) {
		return Folder{}, fail(CodeNotFound, nil)
	}
	if err != nil {
		return Folder{}, fail(CodeUnavailable, err)
	}
	ev.Owner, ev.OwnerUID = f.Owner, f.UID
	return f, nil
}

// ValidNonce reports whether n has the form of a confirmation nonce.
func ValidNonce(n string) bool {
	return len(n) == 22 && !strings.ContainsFunc(n, func(r rune) bool {
		return !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	})
}
