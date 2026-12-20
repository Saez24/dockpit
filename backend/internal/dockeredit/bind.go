package dockeredit

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"
)

// TrustRule tells a PathWalker which owners are trusted (spec §5.2 rule 3,
// §5.2.1 rule 6).
type TrustRule struct {
	// AdminUID is the UID of the acting admin; valid when HasAdmin.
	AdminUID uint32
	HasAdmin bool
	// AdminFrom is the directory depth ("/" = 0, "/home" = 1, "/home/anna"
	// = 2) from which a directory may also be owned by the admin. 0 = never.
	AdminFrom int
	// NoSticky disables the C3 sticky-bit exception (paths under /home).
	NoSticky bool
	// CheckLeaf applies the owner, mode and ACL rules to the final
	// directory itself, which a bind source walk leaves unchecked (its
	// content is the point of the bind). Secret roots need it: whoever can
	// write to the root can plant the files that are read from it.
	CheckLeaf bool
	// Owners may own directories of depth 2 and deeper (below "/home"),
	// but only inside their own home. Everything above stays root's.
	Owners []SecretOwner
	// at is the path of the directory under check, set by the walker.
	at string
}

// SecretOwner is a user named in the policy (secretRootOwners) whose
// directories may be part of a secret root: name, UID and home directory as
// resolved at start. The name lets every read look the account up again.
type SecretOwner struct {
	Name string
	UID  uint32
	Home string
}

// ownsAt reports whether one of owners owns the directory dir with the
// given UID at a depth where non-root ownership is possible at all.
func ownsAt(owners []SecretOwner, uid uint32, dir string, depth int) bool {
	if depth < 2 {
		return false
	}
	for _, o := range owners {
		if o.UID == uid && underPath(dir, o.Home) {
			return true
		}
	}
	return false
}

// WalkResult describes the bind source after a successful walk.
type WalkResult struct {
	// Dev, Ino and Mode describe the object; DefaultACL is set for a
	// directory checked as a leaf.
	Dev, Ino   uint64
	Mode       uint32
	DefaultACL bool
	IsDir      bool
	// MntID is the mount ID of the opened source in the helper's own mount
	// namespace (from /proc/self/fdinfo), for the cross-check against
	// /proc/self/mountinfo. -1 when unknown.
	MntID int
}

// WalkError carries the violation code of a failed walk.
type WalkError struct {
	Code string
	Path string // component where the walk failed; for logs only
	Err  error
}

func (e *WalkError) Error() string {
	if e.Err != nil {
		return e.Code + " at " + e.Path + ": " + e.Err.Error()
	}
	return e.Code + " at " + e.Path
}

func (e *WalkError) Unwrap() error { return e.Err }

// PathWalker opens a path descriptor by descriptor without following
// symlinks and checks every ancestor directory against rule. Production uses
// [FDWalker]; fuzz tests inject a fake.
type PathWalker interface {
	Walk(p string, rule TrustRule) (WalkResult, error)
}

// hardDenyFull is the hard deny list of spec §5.2 rule 6 without "/" and "/home".
var hardDenyFull = []string{
	"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/opt", "/proc", "/root",
	"/run", "/sbin", "/sys", "/usr",
	"/var/run", "/var/log", "/var/backups", "/var/cache", "/var/mail", "/var/spool",
	"/var/lib/docker", "/var/lib/containerd", "/var/lib/dockpit", "/var/lib/dockpit-helper",
	"/var/lib/samba", "/var/lib/systemd", "/var/lib/sudo", "/var/lib/polkit-1", "/var/lib/dpkg",
	"/var/lib/apt",
	"/tmp", "/var/tmp",
}

// HardDenyPaths returns the compiled deny list of spec §5.2 rule 6 that
// overlaps in both directions. "/" and "/home" are handled separately (they
// only deny themselves and anything containing them).
func HardDenyPaths() []string { return append([]string(nil), hardDenyFull...) }

// pseudoFSTypes are kernel file systems that must never be bound into a
// container, wherever they are mounted. Separate proc/sysfs instances get
// their own device numbers, so identity matching alone does not catch them.
var pseudoFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "securityfs": true,
	"debugfs": true, "tracefs": true, "cgroup": true, "cgroup2": true, "bpf": true,
	"configfs": true, "efivarfs": true, "fusectl": true, "pstore": true, "mqueue": true,
	"binfmt_misc": true, "nsfs": true, "autofs": true, "hugetlbfs": true, "selinuxfs": true,
	"overlay": true, "rpc_pipefs": true, "nfsd": true, "ramfs": true,
}

// denyMode says how a deny identity matches.
type denyMode int

const (
	denyOverlap  denyMode = iota // equal, below or above
	denyContains                 // equal or above only ("/")
	denyHome                     // equal or above; below only via the literal /home path
)

type denyEntry struct {
	path string
	id   Identity
	mode denyMode
}

// BindEnv is the host state a bind check runs against. Build a fresh one for
// every check: mountinfo can change (spec §5.2 "Jede Prüfung liest
// mountinfo neu").
type BindEnv struct {
	// Host is /proc/<dockerd-pid>/mountinfo, verified equal to /proc/1 (C2).
	Host *MountTable
	// Self is /proc/self/mountinfo of the helper for the cross-check.
	// Nil means the cross-check cannot run and every bind fails closed.
	Self *MountTable
	// DockerRootDir from GET /info; denied like the hard list.
	DockerRootDir string
	// Roots are the trusted bindRoots (see [TrustedRoots]).
	Roots []string
	// Admin is the acting admin from the elevation token.
	Admin     string
	Accounts  Accounts
	LoginDefs LoginDefs
	Walker    PathWalker
	// folders, if set, accepts a missing source that can be created; it
	// applies only while creatable is true (a writable bind mount).
	folders   *folderPlanner
	creatable bool
	// Resolve resolves symlinks in a deny path. Nil means
	// filepath.EvalSymlinks; deny paths are root-controlled.
	Resolve func(string) (string, error)

	deny     []denyEntry // computed once by Prepare
	prepared bool
}

// ErrEditUnsupported reports host state under which the edit module must stay
// off (fail closed); it maps to edit_unsupported.
var ErrEditUnsupported = errors.New("edit unsupported on this host")

// Prepare computes the deny identities once per BindEnv (spec §5.2 rule 6).
// Each deny path is resolved lexically and, if it contains symlinks, also
// through Resolve; both identities are denied. DockerRootDir must be a clean
// absolute path. Any error other than a missing deny path returns
// ErrEditUnsupported. CheckBind refuses an unprepared env.
func (env *BindEnv) Prepare() error {
	if env.Host == nil {
		return fmt.Errorf("%w: no host mountinfo", ErrEditUnsupported)
	}
	if !cleanAbs(env.DockerRootDir) || env.DockerRootDir == "/" {
		return fmt.Errorf("%w: DockerRootDir %q not a clean absolute path", ErrEditUnsupported, env.DockerRootDir)
	}
	resolve := env.Resolve
	if resolve == nil {
		resolve = filepath.EvalSymlinks
	}
	var out []denyEntry
	addID := func(p string, mode denyMode) {
		if id, ok := env.Host.IdentityOf(p); ok {
			out = append(out, denyEntry{path: p, id: id, mode: mode})
		}
	}
	add := func(p string, mode denyMode) error {
		addID(p, mode)
		r, err := resolve(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil // absent on this host, e.g. /lib32
		case err != nil:
			return fmt.Errorf("%w: resolve %s: %w", ErrEditUnsupported, p, err)
		case !cleanAbs(r):
			return fmt.Errorf("%w: resolve %s: unusable result", ErrEditUnsupported, p)
		case r != p:
			addID(r, mode)
		}
		return nil
	}
	if err := add("/", denyContains); err != nil {
		return err
	}
	if err := add("/home", denyHome); err != nil {
		return err
	}
	for _, p := range append(HardDenyPaths(), env.DockerRootDir) {
		if err := add(p, denyOverlap); err != nil {
			return err
		}
	}
	env.deny, env.prepared = out, true
	return nil
}

// BindResult is the outcome of a successful bind check; the identity goes
// into the plan for the re-checks and the post-start mountinfo check.
type BindResult struct {
	Identity  Identity
	IsDir     bool
	UnderHome bool // preview warns when writable (§5.2.1 rule 7)
}

// reHomeName is the account name pattern of spec §5.2.1 rule 2.
var reHomeName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// serviceAccounts may never own a bindable home (§5.2.1 rule 2).
var serviceAccounts = map[string]bool{"nobody": true, "dockpit": true, "_dockpit": true}

// DefaultReadOnly reports whether a new bind of source defaults to read-only
// (true under /home, §5.2 rule 9).
func DefaultReadOnly(source string) bool { return underPath(source, "/home") }

// CheckBind applies spec §5.2 (and §5.2.1 under /home) to one bind source
// and returns the first violation. Lexical checks run before any file is
// opened, so paths outside the bind roots are never touched.
func CheckBind(env *BindEnv, source string) (BindResult, *Violation) {
	fail := func(code string) (BindResult, *Violation) {
		v := violation(code, "mounts.source")
		return BindResult{}, &v
	}
	if env == nil || env.Host == nil || env.Walker == nil || !env.prepared {
		return fail(CodeEditUnsupported)
	}
	// Rule 1: form.
	if !bindSourceForm(source) {
		return fail(CodeInvalidValue)
	}
	// Rule 4: under a trusted root.
	under := false
	for _, r := range env.Roots {
		if underPath(source, r) {
			under = true
			break
		}
	}
	if !under {
		return fail(CodeBindNotUnderRoot)
	}

	// §5.2.1 lexical and account rules.
	rule := TrustRule{}
	if admin, err := lookup(env.Accounts, env.Admin); err == nil {
		rule.AdminUID, rule.HasAdmin = admin.UID, true
	}
	home := underPath(source, "/home")
	if home {
		code, r := checkHome(env, source)
		if code != "" {
			return fail(code)
		}
		rule = r
	}

	// Rules 2 and 3: existence, type, symlinks, trusted path.
	wr, err := env.Walker.Walk(source, rule)
	if err != nil {
		var we *WalkError
		if !errors.As(err, &we) {
			return fail(CodeBindUntrustedPath)
		}
		planned := false
		if we.Code == CodeBindSourceMissing && env.creatable {
			wr, planned = env.folders.missing(source, rule)
		}
		if !planned {
			return fail(we.Code)
		}
	}

	// Identity (B1) and cross-check against the helper's view.
	srcMount, ok := env.Host.MountFor(source)
	if !ok {
		return fail(CodeBindIdentityMismatch)
	}
	id := identityIn(srcMount, source)
	if !crossCheck(env.Self, wr.MntID, source, id) {
		return fail(CodeBindIdentityMismatch)
	}
	if pseudoFSTypes[srcMount.FSType] {
		return fail(CodeBindDenied)
	}

	// Rules 5 and 6: deny identities.
	deny := env.deny
	if deniedBy(deny, id, home) {
		return fail(CodeBindDenied)
	}
	// Rule 7: submounts (Docker binds recursively).
	for _, sm := range env.Host.Submounts(source) {
		if pseudoFSTypes[sm.FSType] || deniedBy(deny, sm.Identity(), false) {
			return fail(CodeBindDeniedSubmount)
		}
	}
	return BindResult{Identity: id, IsDir: wr.IsDir, UnderHome: home}, nil
}

func lookup(a Accounts, name string) (Account, error) {
	if a == nil || name == "" {
		return Account{}, ErrNoAccount
	}
	return a.LookupAccount(name)
}

// checkHome applies §5.2.1 rules 1–4 and returns the trust rule for the walk.
func checkHome(env *BindEnv, source string) (string, TrustRule) {
	comps := strings.Split(strings.TrimPrefix(source, "/home"), "/")[1:] // [name, entry, ...]
	if len(comps) < 2 {
		return CodeBindHomeTooBroad, TrustRule{}
	}
	name := comps[0]
	if !reHomeName.MatchString(name) || serviceAccounts[name] {
		return CodeBindHomeOwner, TrustRule{}
	}
	acct, err := lookup(env.Accounts, name)
	if err != nil || acct.UID < env.LoginDefs.UIDMin || acct.UID > env.LoginDefs.UIDMax || acct.Home != "/home/"+name {
		return CodeBindHomeOwner, TrustRule{}
	}
	if name != env.Admin {
		return CodeBindHomeForeign, TrustRule{}
	}
	for _, c := range comps[1:] {
		if strings.HasPrefix(c, ".") {
			return CodeBindHomeDotfile, TrustRule{}
		}
	}
	return "", TrustRule{AdminUID: acct.UID, HasAdmin: true, AdminFrom: 2, NoSticky: true}
}

// deniedBy reports whether id hits a deny entry. literalHome is true when
// the source path itself lies under /home (then §5.2.1 governs paths below
// /home; aliases of /home content via other paths stay denied).
func deniedBy(deny []denyEntry, id Identity, literalHome bool) bool {
	for _, d := range deny {
		switch d.mode {
		case denyOverlap:
			if Overlaps(id, d.id) {
				return true
			}
		case denyContains:
			if contains(id, d.id) {
				return true
			}
		case denyHome:
			if contains(id, d.id) || (!literalHome && contains(d.id, id)) {
				return true
			}
		}
	}
	return false
}

// crossCheck verifies that the helper's own view of the opened source
// (mount ID from fdinfo) has the same identity as the host view (§5.2
// "Gegenprobe").
func crossCheck(self *MountTable, mntID int, source string, host Identity) bool {
	if self == nil || mntID < 0 {
		return false
	}
	m, ok := self.ByID(mntID)
	if !ok || !underPath(source, m.MountPoint) {
		return false
	}
	return identityIn(m, source) == host
}

// TrustedRoots returns the bind roots that pass rule 3 themselves (§5.2
// rule 4). Dropped roots are logged as warnings and returned as well.
func TrustedRoots(log *slog.Logger, roots []string, w PathWalker) (kept, dropped []string) {
	for _, r := range roots {
		res, err := w.Walk(r, TrustRule{})
		if err != nil || !res.IsDir {
			if log != nil {
				log.Warn("bind root dropped: untrusted path", "root", r, "error", err, "isDir", res.IsDir)
			}
			dropped = append(dropped, r)
			continue
		}
		kept = append(kept, r)
	}
	return kept, dropped
}

// TrustedSecretRoots returns the secret roots (policy secretRoots) that are
// trustworthy themselves: every ancestor and the root directory itself must
// be owned by root (or, from depth 2 on and inside its own home, by one of
// owners), not writable by group or others and without a write ACL. Dropped
// roots are logged with the reason (owner, mode, ACL) as warnings and
// returned as well.
func TrustedSecretRoots(log *slog.Logger, roots []string, owners []SecretOwner, w PathWalker) (kept, dropped []string) {
	for _, r := range roots {
		res, err := w.Walk(r, TrustRule{CheckLeaf: true, NoSticky: true, Owners: owners})
		if err != nil || !res.IsDir {
			if log != nil {
				log.Warn("secret root dropped: untrusted path", "root", r, "error", err, "isDir", res.IsDir)
			}
			dropped = append(dropped, r)
			continue
		}
		kept = append(kept, r)
	}
	return kept, dropped
}

// CheckVolumeOptions applies spec §5.2 to an existing named volume: driver
// local and either no options or exactly type=none,o=bind,device=<path>.
// It returns the bind device path ("" if none) or a violation code.
func CheckVolumeOptions(driver string, opts map[string]string) (device, code string) {
	if driver != "local" {
		return "", CodeVolumeDriver
	}
	if len(opts) == 0 {
		return "", ""
	}
	if len(opts) != 3 || opts["type"] != "none" || opts["o"] != "bind" || opts["device"] == "" {
		return "", CodeVolumeDriver
	}
	return opts["device"], ""
}

// VolumeLookup returns driver and options of an existing named volume
// (GET /volumes/{name}); exists is false for a volume Docker will create.
type VolumeLookup func(name string) (driver string, opts map[string]string, exists bool, err error)

// CheckMounts runs the host-side mount checks for every mount of s (F6):
// CheckBind for binds, CheckVolumeOptions and CheckBind of the bind device
// for existing named volumes. It returns the violations and the bind
// identities by target for the plan. inspect runs it on the existing
// container, so a container with a bad bind is never editable.
func CheckMounts(env *BindEnv, s *EditSpec, vol VolumeLookup) ([]Violation, map[string]Identity) {
	var out []Violation
	ids := map[string]Identity{}
	for _, m := range s.Mounts {
		p := "mounts[" + m.Target + "]"
		src := m.Source
		switch m.Type {
		case "bind":
		case "volume":
			if vol == nil {
				out = append(out, violation(CodeEditUnsupported, p))
				continue
			}
			driver, opts, exists, err := vol(m.Source)
			if err != nil {
				out = append(out, violation(CodeEditUnsupported, p))
				continue
			}
			if !exists {
				continue
			}
			dev, code := CheckVolumeOptions(driver, opts)
			if code != "" {
				out = append(out, violation(code, p))
				continue
			}
			if dev == "" {
				continue
			}
			src = dev
		default:
			continue
		}
		env.creatable = env.folders != nil && m.Type == "bind" && !m.ReadOnly
		if env.creatable {
			env.folders.pending = env.folders.pending[:0]
		}
		res, v := CheckBind(env, src)
		env.creatable = false
		if v != nil {
			out = append(out, violation(v.Code, p))
			continue
		}
		if env.folders != nil && m.Type == "bind" {
			env.folders.commit(env.folders.service)
		}
		ids[m.Target] = res.Identity
	}
	return out, ids
}
