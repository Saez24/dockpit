package dockeredit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// PolicyPath is the root-owned host policy conffile (spec §5).
const PolicyPath = "/etc/dockpit/container-policy.json"

// maxPolicySize bounds the policy file.
const maxPolicySize = 64 << 10

// maxBindRoots bounds bindRoots in the policy.
const maxBindRoots = 16

// Policy holds the releases a host admin granted in the policy file. The
// zero value grants nothing. Hard bans are compiled in and not part of it.
type Policy struct {
	BindRoots           []string `json:"bindRoots"`
	AllowHostNetwork    bool     `json:"allowHostNetwork"`
	AllowCapAdd         []string `json:"allowCapAdd"`
	AllowDevices        []string `json:"allowDevices"`
	AllowLabelPrefixes  []string `json:"allowLabelPrefixes"`
	BackupRetentionDays int      `json:"backupRetentionDays"`
	// Registries lists the registry domains images may be pulled from
	// (image-pull spec §4.2). A pointer, so a missing key (nil) and an
	// empty list stay distinguishable; both keep pulling off (§4.3). There
	// is no compiled-in default.
	Registries *[]string `json:"registries"`
	// SecretRoots lists directories outside the Compose project directories
	// from which a stack import may read env files (relative env_file paths
	// that leave the project directory, such as ../secrets/app.env). Empty
	// or missing: only files inside the project directory are read. Entries
	// are valid per [ValidSecretRoot] and neither duplicate nor nested.
	SecretRoots []string `json:"secretRoots"`
	// SecretRootOwners names users (admins, UID >= 1000, home /home/<name>)
	// who may own the directories of a secret root below their home, for
	// roots such as /home/anna/compose/secrets. Everything above stays
	// root's. Empty or missing: secret roots are root-owned throughout.
	SecretRootOwners []string `json:"secretRootOwners"`
	// AllowUISecretRoots switches on the secret folders an admin releases in
	// the web UI (stack folders spec §4.3). Missing or false: the feature is
	// off and stored releases have no effect. Read at start only.
	AllowUISecretRoots bool `json:"allowUiSecretRoots"`
	// UpdateCheck switches on the image update check (container-update spec
	// §6.1). Missing: the check is off, there is no compiled-in default.
	UpdateCheck *UpdateCheckPolicy `json:"updateCheck"`
}

// UpdateCheckPolicy is the updateCheck key of the policy.
type UpdateCheckPolicy struct {
	// IntervalHours is the distance of scheduled checks, 6 to 168.
	IntervalHours int `json:"intervalHours"`
}

// Bounds of updateCheck.intervalHours.
const (
	minCheckInterval = 6
	maxCheckInterval = 168
)

// maxSecretRootOwners bounds secretRootOwners in the policy.
const maxSecretRootOwners = 4

// maxSecretRoots bounds secretRoots in the policy.
const maxSecretRoots = 8

// maxRegistries bounds registries in the policy (image-pull spec §4.2).
const maxRegistries = 16

// reRegistry is a lowercase DNS name with at least one dot, without port.
var reRegistry = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// reNumericLabel matches a purely numeric DNS label (IP literal check).
var reNumericLabel = regexp.MustCompile(`^[0-9]+$`)

// PullRegistries returns the registries images may be pulled from and
// whether the key is set at all. A nil policy, a missing key and an empty
// list all mean: pulling is off.
func (p *Policy) PullRegistries() (registries []string, set bool) {
	if p == nil || p.Registries == nil {
		return nil, false
	}
	return slices.Clone(*p.Registries), true
}

// validRegistry reports whether r may appear in registries: a DNS name with
// a dot, no port, no IP literal (last label numeric), not index.docker.io
// (only docker.io, see the normalisation in [NormalizePullRef]).
func validRegistry(r string) bool {
	if len(r) > 253 || !reRegistry.MatchString(r) || r == "index.docker.io" {
		return false
	}
	last := r[strings.LastIndexByte(r, '.')+1:]
	return !reNumericLabel.MatchString(last)
}

// DefaultPolicy returns a conservative baseline without /home for tests.
// It is never a runtime fallback: the helper only uses [LoadPolicy], and a
// missing or invalid policy file keeps the edit module off (fail closed). The
// shipped conffile additionally lists /home (spec §5, §5.2.1).
func DefaultPolicy() *Policy {
	return &Policy{BindRoots: []string{"/srv", "/mnt", "/media"}, BackupRetentionDays: 7}
}

// AllowableCaps is the fixed set of capabilities that allowCapAdd may name.
// Every other capability (ALL, SYS_ADMIN, SYS_MODULE, ...) is hard banned.
var AllowableCaps = map[string]bool{
	"NET_ADMIN": true, "NET_RAW": true, "NET_BIND_SERVICE": true, "CHOWN": true,
	"SETUID": true, "SETGID": true, "DAC_OVERRIDE": true, "FOWNER": true,
	"KILL": true, "SYS_NICE": true, "SYS_RESOURCE": true,
}

// AllowableDevices is the fixed set of entries allowDevices may contain.
var AllowableDevices = []string{"/dev/dri", "/dev/dri/renderD*", "/dev/dri/card*", "/dev/net/tun"}

var (
	reRenderNode = regexp.MustCompile(`^/dev/dri/renderD[0-9]{1,4}$`)
	reCardNode   = regexp.MustCompile(`^/dev/dri/card[0-9]{1,4}$`)
)

// deviceShape reports whether p is one of the device paths that can ever be
// released. by-path and other aliases are not.
func deviceShape(p string) bool {
	return p == "/dev/dri" || p == "/dev/net/tun" || reRenderNode.MatchString(p) || reCardNode.MatchString(p)
}

func (p *Policy) allowsCap(c string) bool { return slices.Contains(p.AllowCapAdd, c) }

func (p *Policy) allowsLabelPrefix(prefix string) bool {
	return slices.Contains(p.AllowLabelPrefixes, prefix)
}

// AllowsDevice reports whether the policy releases the host device dev.
func (p *Policy) AllowsDevice(dev string) bool { return p.allowsDevice(dev) }

func (p *Policy) allowsDevice(dev string) bool {
	has := func(e string) bool { return slices.Contains(p.AllowDevices, e) }
	switch {
	case dev == "/dev/dri":
		return has("/dev/dri")
	case dev == "/dev/net/tun":
		return has("/dev/net/tun")
	case reRenderNode.MatchString(dev):
		return has("/dev/dri") || has("/dev/dri/renderD*")
	case reCardNode.MatchString(dev):
		return has("/dev/dri") || has("/dev/dri/card*")
	}
	return false
}

// ErrPolicy reports a policy file that keeps the edit module off (fail closed).
var ErrPolicy = errors.New("container policy rejected")

// OwnerFunc returns the owner of a file. Tests inject a fake so the root:root
// requirement can be exercised unprivileged.
type OwnerFunc func(fi fs.FileInfo) (uid, gid uint32, ok bool)

// StatOwner reads the owner from the syscall.Stat_t of fi.
func StatOwner(fi fs.FileInfo) (uid, gid uint32, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return st.Uid, st.Gid, true
}

// LoadPolicy reads and validates the policy file at path (spec §5, §9.2). The
// file and its directory must not be symlinks, must be owned by root:root and
// not writable by group or others. Decoding is strict and every value is
// range-checked. Any error means: edit module off. The error is for the
// helper log only.
//
// The trusted-path check of each bind root (rule 3) is runtime state and is
// done separately by [TrustedRoots].
func LoadPolicy(path string, owner OwnerFunc) (*Policy, error) {
	if owner == nil {
		owner = StatOwner
	}
	if err := checkRootFile(filepath.Dir(path), true, owner); err != nil {
		return nil, err
	}
	if err := checkRootFile(path, false, owner); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: open: %w", ErrPolicy, err)
	}
	defer f.Close() // read-only; a close error changes nothing

	// The opened file must be the one that was checked.
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: stat: %w", ErrPolicy, err)
	}
	if err := checkRootInfo(path, fi, false, owner); err != nil {
		return nil, err
	}
	var p Policy
	if err := decodeStrict(f, maxPolicySize, &p); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPolicy, err)
	}
	if err := p.validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPolicy, err)
	}
	return &p, nil
}

func checkRootFile(path string, dir bool, owner OwnerFunc) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPolicy, err)
	}
	return checkRootInfo(path, fi, dir, owner)
}

func checkRootInfo(path string, fi fs.FileInfo, dir bool, owner OwnerFunc) error {
	m := fi.Mode()
	switch {
	case m&fs.ModeSymlink != 0:
		return fmt.Errorf("%w: %s is a symlink", ErrPolicy, path)
	case dir && !m.IsDir():
		return fmt.Errorf("%w: %s is not a directory", ErrPolicy, path)
	case !dir && !m.IsRegular():
		return fmt.Errorf("%w: %s is not a regular file", ErrPolicy, path)
	case m.Perm()&0o022 != 0:
		return fmt.Errorf("%w: %s is writable by group or others", ErrPolicy, path)
	}
	uid, gid, ok := owner(fi)
	if !ok || uid != 0 || gid != 0 {
		return fmt.Errorf("%w: %s is not owned by root:root", ErrPolicy, path)
	}
	return nil
}

func (p *Policy) validate() error {
	if len(p.BindRoots) > maxBindRoots {
		return errors.New("too many bindRoots")
	}
	for i, r := range p.BindRoots {
		// "/" as a root would make every non-denied path bindable.
		if !bindSourceForm(r) || r == "/" {
			return fmt.Errorf("bindRoots[%d] invalid", i)
		}
		if slices.Contains(p.BindRoots[:i], r) {
			return fmt.Errorf("bindRoots[%d] duplicate", i)
		}
	}
	if len(p.SecretRoots) > maxSecretRoots {
		return errors.New("too many secretRoots")
	}
	for i, r := range p.SecretRoots {
		if !ValidSecretRoot(r) {
			return fmt.Errorf("secretRoots[%d] invalid", i)
		}
		// Nested roots would make the root of a file ambiguous.
		for _, other := range p.SecretRoots[:i] {
			if underPath(r, other) || underPath(other, r) {
				return fmt.Errorf("secretRoots[%d] duplicate or nested", i)
			}
		}
	}
	if len(p.SecretRootOwners) > maxSecretRootOwners {
		return errors.New("too many secretRootOwners")
	}
	for i, n := range p.SecretRootOwners {
		if !ValidSecretOwnerName(n) || slices.Contains(p.SecretRootOwners[:i], n) {
			return fmt.Errorf("secretRootOwners[%d] invalid or duplicate", i)
		}
	}
	for i, c := range p.AllowCapAdd {
		if !AllowableCaps[c] || slices.Contains(p.AllowCapAdd[:i], c) {
			return fmt.Errorf("allowCapAdd[%d] invalid", i)
		}
	}
	for i, d := range p.AllowDevices {
		if !slices.Contains(AllowableDevices, d) || slices.Contains(p.AllowDevices[:i], d) {
			return fmt.Errorf("allowDevices[%d] invalid", i)
		}
	}
	for i, l := range p.AllowLabelPrefixes {
		if !slices.Contains(PrivilegedLabelPrefixes, l) || slices.Contains(p.AllowLabelPrefixes[:i], l) {
			return fmt.Errorf("allowLabelPrefixes[%d] invalid", i)
		}
	}
	if u := p.UpdateCheck; u != nil && (u.IntervalHours < minCheckInterval || u.IntervalHours > maxCheckInterval) {
		return errors.New("updateCheck.intervalHours out of range")
	}
	if p.BackupRetentionDays < 1 || p.BackupRetentionDays > 90 {
		return errors.New("backupRetentionDays out of range")
	}
	if p.Registries != nil {
		regs := *p.Registries
		if len(regs) > maxRegistries {
			return errors.New("too many registries")
		}
		for i, r := range regs {
			if !validRegistry(r) || slices.Contains(regs[:i], r) {
				return fmt.Errorf("registries[%d] invalid", i)
			}
		}
	}
	return nil
}

// underPath reports whether p equals root or lies below it, compared
// component-wise ("/srvx" is not under "/srv"). Both must be clean.
func underPath(p, root string) bool {
	if root == "/" {
		return strings.HasPrefix(p, "/")
	}
	return p == root || strings.HasPrefix(p, root+"/")
}
