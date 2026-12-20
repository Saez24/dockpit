package dockeredit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxHostEnvFileBytes bounds one env file read from the host during a stack
// import. The caller (stackspec) additionally bounds the sum per import.
const MaxHostEnvFileBytes = 64 << 10

const (
	// hostEnvFileTimeout bounds one file read; a hung file system must not
	// hold an import (E2). The import as a whole is bounded by stackspec.
	hostEnvFileTimeout = 2 * time.Second
	maxHostPathBytes   = 4096
)

var (
	// ErrHostEnvMissing reports that the env file does not exist.
	ErrHostEnvMissing = errors.New("host env file missing")
	// ErrHostEnvRejected reports a path or file that must not be read. It
	// carries no detail on purpose: callers map it to a generic finding.
	ErrHostEnvRejected = errors.New("host env file rejected")
	// ErrHostEnvOutside reports a path that lies neither in the project
	// directory nor below an approved secret root.
	ErrHostEnvOutside = errors.New("host env file outside project")
	// ErrHostEnvBusy reports that the single read slot is taken; callers
	// answer rate_limited.
	ErrHostEnvBusy = fmt.Errorf("%w: reader busy", ErrHostEnvRejected)
)

// HostEnvFile is one env file read from the host. Name is the path relative
// to the directory the file was opened in (project directory or secret root,
// never the directory itself); it is what the audit records.
type HostEnvFile struct {
	Contents string
	Name     string
	// Secret reports that the file came from a secret root, not from the
	// project directory.
	Secret bool
	// FolderID is the ID of the UI release the file came from, "" for the
	// project directory and policy roots.
	FolderID string
	// ActorBound reports that only the acting admin could read this file:
	// a UI release or a secret root of that owner. Set by a
	// [SecretEnvReader] only.
	ActorBound bool
	// Inactive is the stored release this read had to discard, nil if none.
	// It is set together with an error too, for the audit.
	Inactive *InactiveRelease
}

// InactiveRelease is a stored UI release without effect at runtime (stack
// folders spec §11, release_inactive). Reason is one of a fixed catalogue.
type InactiveRelease struct {
	ID       string
	Owner    string
	OwnerUID uint32
	Reason   string
}

// UIRelease is the release of the acting admin that contains a read target.
type UIRelease struct {
	ID       string
	Owner    string
	OwnerUID uint32
	// Root is the released directory, absolute and clean.
	Root string
	// Inactive is the reason, known without touching the file system, why
	// the release has no effect; "" means Open decides.
	Inactive string
	// Open runs every check of the release (account and trust chain) and
	// returns the regular file name below Root, opened read-only, with its
	// metadata already verified. It is called inside the reader's time-bound
	// goroutine. A [ReleaseError] means the release itself has no effect.
	Open func(name string) (*os.File, error)
}

// UIReleaseSource returns the release of actor that contains target. It must
// not touch the file system and never returns releases of other admins.
type UIReleaseSource func(actor, target string) (UIRelease, bool)

// ReleaseError reports that a UI release has no effect for the reason given.
type ReleaseError struct{ Reason string }

// Error implements the error interface.
func (e *ReleaseError) Error() string { return "secret folder release inactive: " + e.Reason }

// HostEnvReader returns the raw contents of one env file of a Compose
// project. actor is the admin whose elevation runs the import; only that
// admin's UI releases are visible, and an empty actor sees none. rel is the clean path of the Compose file's env_file relative to
// the absolute project directory projectDir and may climb out of it with "..".
// The reader decides whether the target is acceptable (inside projectDir or
// below an approved secret root) and validates both arguments again. The
// caller owns budgeting across files and never reflects contents or paths in
// an error, log or audit entry.
type HostEnvReader func(ctx context.Context, actor, projectDir, rel string) (HostEnvFile, error)

// SecretEnvReader reads one env file for a draft written in the editor
// (EF-7). target is absolute and clean. Unlike [HostEnvReader] it knows no
// project directory: only the actor's UI releases and the policy's secret
// roots are read, and a root owned by a secretRootOwners user only for that
// user (EF-7b).
type SecretEnvReader func(ctx context.Context, actor, target string) (HostEnvFile, error)

// ProjectEnvReader is a [HostEnvReader] bound to the acting admin, the form
// the Compose parser gets.
type ProjectEnvReader func(ctx context.Context, projectDir, rel string) (HostEnvFile, error)

// hostEnvExtraDenied are denied in addition to [HardDenyPaths]: library state
// and the Unraid emhttp state. /usr (and with it /usr/local/emhttp) is part
// of the hard list.
var hostEnvExtraDenied = []string{"/var/lib", "/var/local/emhttp"}

// hostEnvGuard decides which paths are ever opened. denied are prefixes (whole
// path segments, compared case-folded so a case-insensitive /boot cannot be
// addressed as /BOOT); secretRoots are the approved directories outside a
// project directory.
type hostEnvGuard struct {
	denied      []string
	secretRoots []string
	// ui returns the actor's UI release for a target (nil: feature absent).
	ui UIReleaseSource
	// rootUID is the UID that must own secret roots (0 in production; tests
	// substitute their own UID); owners may own their directories from
	// depth 2 on, inside their home.
	rootUID uint32
	owners  []SecretOwner
	// lookup resolves an owner again at every read from an owner chain (L2);
	// nil rejects such reads.
	lookup UserLookup
	// isAdmin reports whether an owner is still a member of a Dockpit admin
	// group, asked at every read like lookup; nil rejects such reads.
	isAdmin func(name string) bool
	// log receives the reason when a configured owner is rejected at a read;
	// nil discards it. No path is logged.
	log *slog.Logger
	// uidOf returns the owner of a file or directory (nil: from its stat).
	// Tests cannot chown; production never sets it.
	uidOf func(os.FileInfo) (uint32, bool)
	// anchor, when set, limits the ancestor check at read time to the
	// directories below it (tests cannot make /tmp root-owned and quiet).
	anchor string
}

func defaultHostEnvDenied() []string {
	return append(HardDenyPaths(), hostEnvExtraDenied...)
}

func (g *hostEnvGuard) isDenied(p string) bool {
	p = strings.ToLower(p)
	for _, prefix := range g.denied {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

// ValidSecretRoot reports whether r may be a secretRoots entry of the policy:
// an absolute, clean directory name that is neither "/", nor denied, nor an
// ancestor of a denied path (so "/var" cannot stand for "/var/lib").
func ValidSecretRoot(r string) bool {
	if !bindSourceForm(r) || r == "/" || !plainPath(r) {
		return false
	}
	// Depth: /mnt, /srv or /media alone, /home and /home/<user> are far too
	// broad; below /home no hidden directory (dotfiles, .ssh, .config).
	parts := strings.Split(r[1:], "/")
	if len(parts) < 2 || (parts[0] == "home" && len(parts) < 3) {
		return false
	}
	if parts[0] == "home" && slices.ContainsFunc(parts[1:], func(c string) bool { return strings.HasPrefix(c, ".") }) {
		return false
	}
	g := hostEnvGuard{denied: defaultHostEnvDenied()}
	if g.isDenied(r) {
		return false
	}
	for _, d := range g.denied {
		if underPath(d, strings.ToLower(r)) {
			return false
		}
	}
	return true
}

func plainPath(p string) bool {
	return p != "" && len(p) <= maxHostPathBytes && utf8.ValidString(p) &&
		!strings.ContainsFunc(p, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

// hostEnvTarget is where a file is opened: base is the directory handed to
// os.OpenRoot, name the clean local path below it.
type hostEnvTarget struct {
	base, name string
	// secret is set when base is a secret root rather than the project
	// directory.
	secret bool
	// ui is set when base is a UI release instead.
	ui *UIRelease
	// onlyActor, when set, refuses a secret root owned by another user;
	// bound then reports that the root belongs to that user.
	onlyActor string
	bound     *bool
}

// resolve validates projectDir and rel and chooses the directory to open in:
// the project directory when the target lies below it, otherwise the single
// secret root containing it (secret roots never nest, see the policy) or the
// actor's UI release containing it. A target equal to a directory itself, or
// anywhere else, is outside. inactive is the actor's release that contains
// the target but has no effect.
func (g *hostEnvGuard) resolve(actor, projectDir, rel string) (t hostEnvTarget, inactive *InactiveRelease, err error) {
	if !plainPath(projectDir) || !path.IsAbs(projectDir) || path.Clean(projectDir) != projectDir ||
		projectDir == "/" || g.isDenied(projectDir) ||
		!plainPath(rel) || path.IsAbs(rel) || path.Clean(rel) != rel || rel == "." {
		return hostEnvTarget{}, nil, ErrHostEnvRejected
	}
	target := path.Join(projectDir, rel)
	if g.isDenied(target) {
		return hostEnvTarget{}, nil, ErrHostEnvRejected
	}
	if strings.HasPrefix(target, projectDir+"/") {
		return hostEnvTarget{base: projectDir, name: target[len(projectDir)+1:]}, nil, nil
	}
	return g.approved(actor, target)
}

// approved chooses the actor's UI release or the secret root containing
// target.
func (g *hostEnvGuard) approved(actor, target string) (t hostEnvTarget, inactive *InactiveRelease, err error) {
	if g.ui != nil && actor != "" {
		if u, ok := g.ui(actor, target); ok && strings.HasPrefix(target, u.Root+"/") {
			if u.Inactive == "" {
				return hostEnvTarget{base: u.Root, name: target[len(u.Root)+1:], secret: true, ui: &u}, nil, nil
			}
			inactive = u.inactive(u.Inactive)
		}
	}
	best := ""
	for _, r := range g.secretRoots {
		if strings.HasPrefix(target, r+"/") && len(r) > len(best) {
			best = r
		}
	}
	if best == "" {
		return hostEnvTarget{}, inactive, ErrHostEnvOutside
	}
	return hostEnvTarget{base: best, name: target[len(best)+1:], secret: true}, inactive, nil
}

func (u *UIRelease) inactive(reason string) *InactiveRelease {
	return &InactiveRelease{ID: u.ID, Owner: u.Owner, OwnerUID: u.OwnerUID, Reason: reason}
}

// hostEnvReader serializes host reads: at most one is in flight, so a hung
// file system can pin at most one goroutine (E2).
type hostEnvReader struct {
	slot    chan struct{}
	timeout time.Duration
	guard   hostEnvGuard
	read    func(g *hostEnvGuard, t hostEnvTarget) (string, error)
}

// resolveSecret is resolve without the project directory branch (EF-7).
func (g *hostEnvGuard) resolveSecret(actor, target string) (hostEnvTarget, *InactiveRelease, error) {
	if actor == "" || !plainPath(target) || !path.IsAbs(target) || path.Clean(target) != target ||
		target == "/" || g.isDenied(target) {
		return hostEnvTarget{}, nil, ErrHostEnvRejected
	}
	t, inactive, err := g.approved(actor, target)
	if err == nil {
		t.onlyActor = actor
	}
	return t, inactive, err
}

// NewHostEnvReaders returns the production [HostEnvReader] of the import and
// the [SecretEnvReader] of the editor; both share one read slot. secretRoots are the
// approved, already trusted (see [TrustedSecretRoots]) directories outside project
// directories, owners the users resolved at start (see [ResolveSecretOwners]), looked up
// again with lookup and isAdmin at every read below an owner's directories;
// invalid roots are ignored. ui returns the acting admin's releases made in
// the web UI (nil: none); they are bound to their own owner and never use
// the policy owners. It is safe for concurrent use.
// Each read runs in its own goroutine under a hard timeout; while a timed-out
// read still hangs in the kernel, every further call is rejected immediately
// instead of piling up goroutines. The hung goroutine ends with its system
// call.
func NewHostEnvReaders(log *slog.Logger, secretRoots []string, owners []SecretOwner, lookup UserLookup,
	isAdmin func(name string) bool, ui UIReleaseSource) (HostEnvReader, SecretEnvReader) {
	g := hostEnvGuard{denied: defaultHostEnvDenied(), owners: slices.Clone(owners),
		lookup: lookup, isAdmin: isAdmin, log: log, ui: ui}
	for _, r := range secretRoots {
		if ValidSecretRoot(r) {
			g.secretRoots = append(g.secretRoots, r)
		}
	}
	r := newHostEnvReader(hostEnvFileTimeout, g, readHostEnvFile)
	return r.Read, r.ReadSecret
}

func newHostEnvReader(timeout time.Duration, g hostEnvGuard, read func(*hostEnvGuard, hostEnvTarget) (string, error)) *hostEnvReader {
	return &hostEnvReader{slot: make(chan struct{}, 1), timeout: timeout, guard: g, read: read}
}

// Read implements [HostEnvReader].
func (r *hostEnvReader) Read(ctx context.Context, actor, projectDir, rel string) (HostEnvFile, error) {
	if err := ctx.Err(); err != nil {
		return HostEnvFile{}, err
	}
	t, inactive, err := r.guard.resolve(actor, projectDir, rel)
	if err != nil {
		return HostEnvFile{Inactive: inactive}, err
	}
	return r.run(ctx, t, inactive)
}

// ReadSecret implements [SecretEnvReader].
func (r *hostEnvReader) ReadSecret(ctx context.Context, actor, target string) (HostEnvFile, error) {
	if err := ctx.Err(); err != nil {
		return HostEnvFile{}, err
	}
	t, inactive, err := r.guard.resolveSecret(actor, target)
	if err != nil {
		return HostEnvFile{Inactive: inactive}, err
	}
	bound := t.ui != nil
	t.bound = &bound
	file, err := r.run(ctx, t, inactive)
	// bound is written before the read reports its result.
	if err == nil {
		file.ActorBound = bound
	}
	return file, err
}

// run reads t in the single slot under the hard timeout.
func (r *hostEnvReader) run(ctx context.Context, t hostEnvTarget, inactive *InactiveRelease) (HostEnvFile, error) {
	select {
	case r.slot <- struct{}{}:
	default:
		return HostEnvFile{}, ErrHostEnvBusy
	}
	type result struct {
		contents string
		err      error
	}
	done := make(chan result, 1)
	go func() {
		c, err := r.read(&r.guard, t)
		<-r.slot // free before the caller sees the result
		done <- result{c, err}
	}()
	timer := time.NewTimer(r.timeout)
	defer timer.Stop()
	select {
	case res := <-done:
		if res.err != nil {
			var re *ReleaseError
			if t.ui != nil && errors.As(res.err, &re) {
				return HostEnvFile{Inactive: t.ui.inactive(re.Reason)}, ErrHostEnvRejected
			}
			return HostEnvFile{Inactive: inactive}, res.err
		}
		file := HostEnvFile{Contents: res.contents, Name: t.name, Secret: t.secret, Inactive: inactive}
		if t.ui != nil {
			file.FolderID = t.ui.ID
		}
		return file, nil
	case <-ctx.Done():
		return HostEnvFile{}, ctx.Err()
	case <-timer.C:
		if t.ui != nil {
			return HostEnvFile{Inactive: t.ui.inactive("timeout")}, ErrHostEnvRejected
		}
		return HostEnvFile{}, ErrHostEnvRejected
	}
}

// readHostEnvFile is the only place where the import path touches the host
// file system:
//
//   - the file is opened below t.base with [os.Root] and O_NOFOLLOW (the
//     last segment is never followed), exactly once; everything after open
//     happens on the same descriptor;
//   - the real path of the descriptor (/proc/self/fd) must equal
//     t.base/t.name exactly, so a symlink in any directory, or in the base
//     itself, is rejected (B2), and so is a real path in the deny list;
//   - the file must have exactly one link (M1): a hard link planted below
//     the base to a file elsewhere passes the real path check, since the
//     link name is a path below the base, but its link count is above one;
//   - only regular files up to [MaxHostEnvFileBytes] with valid UTF-8 and no
//     NUL bytes are returned; FIFOs, devices and directories are rejected.
func readHostEnvFile(g *hostEnvGuard, t hostEnvTarget) (string, error) {
	if g.isDenied(t.base) || !filepath.IsLocal(t.name) {
		return "", ErrHostEnvRejected
	}
	if t.ui != nil {
		// Every file system check of a UI release lives in Open (openat2
		// from the owner's home, no mount crossing, no root alternative).
		f, err := t.ui.Open(t.name)
		if err != nil {
			return "", err
		}
		defer f.Close()
		return readEnvContent(f)
	}
	root, err := os.OpenRoot(t.base)
	if err != nil {
		return "", ErrHostEnvRejected
	}
	defer root.Close()
	var owner *SecretOwner
	if t.secret {
		var ok bool
		// EF-7b: another user's root is refused before anything below it is
		// looked at, so the answer does not tell which directories exist.
		if t.onlyActor != "" {
			if o, ok := secretChain(g, root, t.base, "."); ok && o != nil && o.Name != t.onlyActor {
				return "", ErrHostEnvOutside
			}
		}
		if owner, ok = secretChain(g, root, t.base, t.name); !ok {
			return "", ErrHostEnvRejected
		}
		// EF-7b: before anything is opened.
		if t.onlyActor != "" && owner != nil {
			if owner.Name != t.onlyActor {
				return "", ErrHostEnvOutside
			}
			*t.bound = true
		}
	}
	f, err := root.OpenFile(t.name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrHostEnvMissing
	}
	if err != nil {
		return "", ErrHostEnvRejected
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxHostEnvFileBytes {
		return "", ErrHostEnvRejected
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Nlink != 1 {
		return "", ErrHostEnvRejected
	}
	// The owner of a file in a secret root is not checked (it may be
	// owner:owner 0600); group or others must not be able to change it.
	if t.secret && info.Mode().Perm()&0o022 != 0 {
		return "", ErrHostEnvRejected
	}
	// Below an owner's directories the helper reads only what the owner could
	// read itself (L1): the file belongs to the owner, not to root.
	if owner != nil {
		if uid, ok := g.ownerOf(info); !ok || uid != owner.UID {
			return "", ErrHostEnvRejected
		}
	}
	real, err := openFileRealPath(f)
	if err != nil || real != path.Join(t.base, t.name) || g.isDenied(real) {
		return "", ErrHostEnvRejected
	}
	return readEnvContent(f)
}

// readEnvContent reads a verified env file: at most [MaxHostEnvFileBytes] of
// valid UTF-8 without NUL bytes.
func readEnvContent(f *os.File) (string, error) {
	data, err := io.ReadAll(io.LimitReader(f, MaxHostEnvFileBytes+1))
	if err != nil || len(data) > MaxHostEnvFileBytes || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return "", ErrHostEnvRejected
	}
	return string(data), nil
}

// openFileRealPath resolves the path the descriptor really points to,
// without changing the descriptor's blocking mode (File.Fd would).
func openFileRealPath(f *os.File) (string, error) {
	rc, err := f.SyscallConn()
	if err != nil {
		return "", err
	}
	var real string
	var linkErr error
	if err := rc.Control(func(fd uintptr) {
		real, linkErr = os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
	}); err != nil {
		return "", err
	}
	return real, linkErr
}

// dirTrusted applies the ownership and mode rule to one directory of a secret
// root: owned by root or, at depth 2 and below and inside the owner's home, by
// a configured owner; not writable by group or others (no sticky exception).
func (g *hostEnvGuard) dirTrusted(info os.FileInfo, dir string, depth int) bool {
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	uid, ok := g.ownerOf(info)
	return ok && (uid == g.rootUID || ownsAt(g.owners, uid, dir, depth))
}

func (g *hostEnvGuard) ownerOf(info os.FileInfo) (uint32, bool) {
	if g.uidOf != nil {
		return g.uidOf(info)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

func pathDepth(p string) int { return strings.Count(p, "/") }

// chainDir is one directory of the chain from "/" to the directory of a file.
type chainDir struct {
	path string
	info os.FileInfo
}

// secretChain checks, at every read, the whole chain of directories down to
// the file: the ancestors of the secret root, the root itself and each
// directory between it and the file (the rule of [TrustedSecretRoots], minus
// the ACL). Permissions and owners can change after the start check; anyone
// who can write to one of these directories could plant what is read.
//
// Confused deputy (L1): from the first directory an owner owns, every deeper
// directory must belong to that same owner. A root-owned directory below it,
// say one moved into the root, is refused, so the helper never reads with
// root's rights what only the owner could have reached. owner is that user,
// nil for a chain of root-owned directories. The owner is looked up again
// here (L2): a deleted or re-created account (another UID or home), or one
// that has left the admin groups (L-A), no longer inherits the root.
//
// The ancestors are addressed by path, the root and below through the open
// handle; the later real-path comparison pins the chain to symlink-free
// directories.
func secretChain(g *hostEnvGuard, root *os.Root, base, name string) (owner *SecretOwner, ok bool) {
	var chain []chainDir
	var ancestors []string
	for dir := path.Dir(base); ; dir = path.Dir(dir) {
		ancestors = append(ancestors, dir)
		if dir == "/" {
			break
		}
	}
	for _, dir := range slices.Backward(ancestors) {
		if g.anchor != "" && !strings.HasPrefix(dir, g.anchor+"/") {
			continue
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, false
		}
		chain = append(chain, chainDir{dir, info})
	}
	rels := []string{"."}
	if dir := path.Dir(name); dir != "." {
		parts := strings.Split(dir, "/")
		for i := range parts {
			rels = append(rels, strings.Join(parts[:i+1], "/"))
		}
	}
	for _, rel := range rels {
		info, err := root.Lstat(rel)
		if err != nil {
			return nil, false
		}
		chain = append(chain, chainDir{path.Join(base, rel), info})
	}

	var ownerUID uint32
	for _, d := range chain {
		depth := pathDepth(d.path) - btoi(d.path == "/")
		if !g.dirTrusted(d.info, d.path, depth) {
			return nil, false
		}
		uid, _ := g.ownerOf(d.info) // dirTrusted checked it
		switch {
		case owner == nil && uid != g.rootUID:
			o := g.ownerFor(uid, d.path, depth)
			if o == nil {
				return nil, false
			}
			owner, ownerUID = o, uid
		case owner != nil && uid != ownerUID:
			return nil, false
		}
	}
	if owner != nil && !g.ownerUnchanged(owner) {
		return nil, false
	}
	return owner, true
}

// ownerFor returns the configured owner of uid for a directory at dir.
func (g *hostEnvGuard) ownerFor(uid uint32, dir string, depth int) *SecretOwner {
	if depth < 2 {
		return nil
	}
	for i := range g.owners {
		if g.owners[i].UID == uid && underPath(dir, g.owners[i].Home) {
			return &g.owners[i]
		}
	}
	return nil
}

// ownerUnchanged looks the owner up again and compares UID and home with the
// state of the start (L2), and checks the admin group membership again (L-A).
// A rejection is logged with its reason.
func (g *hostEnvGuard) ownerUnchanged(o *SecretOwner) bool {
	reason := g.ownerRejection(o)
	if reason != "" && g.log != nil {
		g.log.Warn("secret root owner rejected", "owner", o.Name, "reason", reason)
	}
	return reason == ""
}

// ownerRejection returns why o no longer counts as an owner, or "".
func (g *hostEnvGuard) ownerRejection(o *SecretOwner) string {
	if g.lookup == nil || g.isAdmin == nil {
		return "no account check available"
	}
	uid, home, err := g.lookup(o.Name)
	switch {
	case err != nil:
		return "lookup failed"
	case uid != o.UID:
		return "uid changed"
	case home != o.Home:
		return "home changed"
	case !g.isAdmin(o.Name):
		return "not an admin group member"
	}
	return ""
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ValidSecretOwnerName reports whether n may appear in secretRootOwners: a
// plain account name (lowercase, digits, "_" and "-", at most 32 bytes) that
// is not a service account.
func ValidSecretOwnerName(n string) bool { return reHomeName.MatchString(n) && !serviceAccounts[n] }

// minSecretOwnerUID is the lowest UID of a human account; below it are
// system accounts and root.
const minSecretOwnerUID = 1000

// maxSecretOwnerUID excludes "nobody" (65534) and the reserved top range.
const maxSecretOwnerUID = 65533

// UserLookup resolves an account name to its UID and home directory.
type UserLookup func(name string) (uid uint32, home string, err error)

// LookupUser is the production [UserLookup]: os/user, which reads the passwd
// database in-process (pure Go without cgo, getpwnam_r with it) and never
// starts a program or a shell.
func LookupUser(name string) (uint32, string, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, "", err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return 0, "", err
	}
	return uint32(uid), u.HomeDir, nil
}

// ProtectedHardlinksPath is the sysctl file of fs.protected_hardlinks.
const ProtectedHardlinksPath = "/proc/sys/fs/protected_hardlinks"

// RequireProtectedHardlinks returns owners if the sysctl file at path reads 1.
// Without that protection an owner could link a file of another user into the
// own directories, so every owner is dropped and logged when the value is
// anything else or cannot be read. Roots that need an owner then fail their
// trust check; root-owned roots are unaffected.
func RequireProtectedHardlinks(log *slog.Logger, owners []SecretOwner, path string) []SecretOwner {
	if len(owners) == 0 {
		return owners
	}
	value, err := os.ReadFile(path)
	if err == nil && strings.TrimSpace(string(value)) == "1" {
		return owners
	}
	if log != nil {
		for _, o := range owners {
			log.Warn("secret root owner dropped", "owner", o.Name,
				"reason", "fs.protected_hardlinks is not 1 or unreadable", "error", err)
		}
	}
	return nil
}

// ResolveSecretOwners resolves the policy's secretRootOwners once, at start.
// A name that does not resolve, whose UID is below 1000 or above the user
// range (root and system accounts are never owners), whose home is not
// /home/<name>, or that is no member of a Dockpit admin group (isAdmin, the
// helper's own login/elevation rule; nil counts as no) is dropped and logged; roots that need that owner then fail
// their trust check (fail closed per root, not for the whole start).
func ResolveSecretOwners(log *slog.Logger, names []string, lookup UserLookup, isAdmin func(name string) bool) []SecretOwner {
	var owners []SecretOwner
	for _, n := range names {
		reason := ""
		uid, home, err := uint32(0), "", error(nil)
		switch {
		case !ValidSecretOwnerName(n):
			reason = "invalid name"
		default:
			uid, home, err = lookup(n)
			switch {
			case err != nil:
				reason = "lookup failed"
			case uid < minSecretOwnerUID || uid > maxSecretOwnerUID:
				reason = "uid outside the user range"
			case home != "/home/"+n:
				reason = "home is not /home/<name>"
			case isAdmin == nil || !isAdmin(n):
				reason = "not an admin group member"
			}
		}
		if reason != "" {
			if log != nil {
				log.Warn("secret root owner dropped", "owner", n, "reason", reason)
			}
			continue
		}
		owners = append(owners, SecretOwner{Name: n, UID: uid, Home: home})
	}
	return owners
}
