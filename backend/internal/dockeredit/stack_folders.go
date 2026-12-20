package dockeredit

// Missing bind folders of a stack are planned here and created by a
// [StackFolderMaker] as the acting admin (spec stack-env-folders §5).

import (
	"context"
	"errors"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	// MaxStackFolders bounds the folders one job creates.
	MaxStackFolders = 64
	// stackFolderMode is the mode of every folder the job creates.
	stackFolderMode = "0700"

	// WarnBindOwnerManual: a service runs as another user than the owner of
	// a new folder; the preview shows the command to copy.
	WarnBindOwnerManual = "bind_owner_manual"
	noteFolderKept      = "folder_kept"

	stackFolderForwardSeconds  = 30
	stackFolderRollbackSeconds = 20
)

// StackFolderEntry is one folder of a job, parents before children. The
// anchor is the existing parent of a folder whose parent is not in the list;
// Dev and Ino are those of the created folder, zero until it is known.
type StackFolderEntry struct {
	Path       string `json:"path"`
	AnchorDev  uint64 `json:"anchorDev,omitempty"`
	AnchorIno  uint64 `json:"anchorIno,omitempty"`
	AnchorMode uint32 `json:"anchorMode,omitempty"`
	Dev        uint64 `json:"dev,omitempty"`
	Ino        uint64 `json:"ino,omitempty"`
}

// StackFolderID identifies a created folder.
type StackFolderID struct{ Dev, Ino uint64 }

// ErrFolderRunOpen reports that the folder worker is not proven inactive:
// nothing may follow, neither a check nor a rollback.
var ErrFolderRunOpen = errors.New("folder worker not proven inactive")

// StackFolderMaker creates and removes folders as the admin. Implementations
// trust neither the user nor the paths.
type StackFolderMaker interface {
	// Available reports why folders cannot be created for user.
	Available(ctx context.Context, user string) error
	// Creatable reports whether the worker accepts p as a folder of user.
	Creatable(user, p string) bool
	// Reserved reports whether p overlaps an approved secrets folder.
	Reserved(p string) bool
	// Make creates the folders and returns their identities in order.
	Make(ctx context.Context, user string, uid uint32, folders []StackFolderEntry) ([]StackFolderID, error)
	// Remove removes those of the folders that are empty and unchanged and
	// returns the paths that are still there.
	Remove(ctx context.Context, user string, uid uint32, folders []StackFolderEntry) (kept []string, err error)
	// Settle reports whether no earlier run is still active.
	Settle() bool
}

// StackPreviewFolder is one folder a deployment would create.
type StackPreviewFolder struct {
	Path     string   `json:"path"`
	Owner    string   `json:"owner"`
	Mode     string   `json:"mode"`
	Services []string `json:"services"`
	// ChownCommand hands the folder to the container user; empty if not
	// needed or not safely possible.
	ChownCommand string `json:"chownCommand,omitempty"`
	// ChownAccount and ChownGroup name the host account and group that the
	// IDs of the command belong to; the UI warns about them (EF-13).
	ChownAccount string `json:"chownAccount,omitempty"`
	ChownGroup   string `json:"chownGroup,omitempty"`
}

// stackFolderPlan is one folder of the plan; it enters the plan digest.
type stackFolderPlan struct {
	StackFolderEntry
	Services []string `json:"services"`
	// Target reports that the folder is a bind source, not only a parent.
	Target bool `json:"target"`

	chown chownPlan
}

// chownPlan is the offered command and the host names behind its IDs.
type chownPlan struct{ command, account, group string }

// folderPlanner collects the missing bind sources of one stack check.
type folderPlanner struct {
	env     *BindEnv
	maker   StackFolderMaker
	service string // the service being checked
	dirs    map[string]*stackFolderPlan
	// pending are the folders the last missing source needs.
	pending []stackFolderPlan
}

// missing decides whether the absent source can be created (EF-10, EF-11).
// rule is the trust rule of the admin's home. The result stands for the
// folder to be: the lexical bind policy of CheckBind still applies to it.
func (p *folderPlanner) missing(source string, rule TrustRule) (WalkResult, bool) {
	home := "/home/" + p.env.Admin
	if !rule.HasAdmin || !strings.HasPrefix(source, home+"/") || underPath(source, home+"/bin") ||
		strings.Contains(path.Base(source), ".") || !p.maker.Creatable(p.env.Admin, source) ||
		p.maker.Reserved(source) {
		return WalkResult{}, false
	}
	rule.CheckLeaf = true
	base, err := p.env.Walker.Walk(home, rule)
	if err != nil {
		return WalkResult{}, false
	}
	var chain []string
	dir := source
	var anchor WalkResult
	for {
		chain = append(chain, dir)
		dir = path.Dir(dir)
		anchor, err = p.env.Walker.Walk(dir, rule)
		if err == nil {
			break
		}
		var we *WalkError
		if dir == home || !errors.As(err, &we) || we.Code != CodeBindSourceMissing {
			return WalkResult{}, false
		}
	}
	// No mount boundary below the home; no setgid and no default ACL, which
	// new folders would inherit.
	if !anchor.IsDir || anchor.MntID < 0 || anchor.MntID != base.MntID || anchor.Mode&0o2000 != 0 || anchor.DefaultACL {
		return WalkResult{}, false
	}
	slices.Reverse(chain)
	added := 0
	p.pending = p.pending[:0]
	for i, d := range chain {
		f := stackFolderPlan{StackFolderEntry: StackFolderEntry{Path: d}, Target: d == source}
		if i == 0 {
			f.AnchorDev, f.AnchorIno, f.AnchorMode = anchor.Dev, anchor.Ino, anchor.Mode
		}
		if p.dirs[d] == nil {
			added++
		}
		p.pending = append(p.pending, f)
	}
	if len(p.dirs)+added > MaxStackFolders {
		return WalkResult{}, false
	}
	return WalkResult{IsDir: true, MntID: anchor.MntID}, true
}

// commit takes over the pending folders for service.
func (p *folderPlanner) commit(service string) {
	for _, f := range p.pending {
		have := p.dirs[f.Path]
		if have == nil {
			have = &f
			p.dirs[f.Path] = have
		}
		have.Target = have.Target || f.Target
		if !slices.Contains(have.Services, service) {
			have.Services = append(have.Services, service)
		}
	}
	p.pending = p.pending[:0]
}

// plan returns the folders, parents before children.
func (p *folderPlanner) plan() []stackFolderPlan {
	var out []stackFolderPlan
	for _, key := range slices.Sorted(maps.Keys(p.dirs)) {
		f := *p.dirs[key]
		slices.Sort(f.Services)
		out = append(out, f)
	}
	return out
}

var (
	reChownID   = regexp.MustCompile(`^[1-9][0-9]*$`)
	reChownPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// sensitiveGroups never receive a folder (EF-13).
var sensitiveGroups = []string{"sudo", "wheel", "docker", "adm", "shadow", "disk", "dockpit", "dockpit-admin"}

// chownID parses a numeric ID of a user field (EF-12, A-4).
func chownID(s string) (uint32, bool) {
	if !reChownID.MatchString(s) {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil || n == 65534 || n == 65535 || n == 4294967295 {
		return 0, false
	}
	return uint32(n), true
}

// GroupProbe lists the group database. Without it no chown command with a
// group is offered.
type GroupProbe interface {
	Groups() (map[string]uint32, error)
}

// chownCommand returns the command that hands dir to user ("uid[:gid]"), or
// nothing for names, the admin itself and protected IDs (EF-12, EF-13).
// protected are the further groups of this host that grant rights.
func chownCommand(env *BindEnv, groups map[string]uint32, protected []string, user, dir string) chownPlan {
	var none chownPlan
	u, g, hasGroup := strings.Cut(user, ":")
	uid, ok := chownID(u)
	if !ok || !reChownPath.MatchString(dir) {
		return none
	}
	accounts, ok := env.Accounts.(PasswdFile)
	if !ok || uid == accounts[env.Admin].UID {
		return none
	}
	var out chownPlan
	for _, name := range slices.Sorted(maps.Keys(accounts)) {
		if a := accounts[name]; a.UID == uid {
			if a.UID >= env.LoginDefs.UIDMin || serviceAccounts[a.Name] {
				return none
			}
			out.account = a.Name
		}
	}
	owner := u
	if hasGroup {
		gid, ok := chownID(g)
		if !ok || groups == nil {
			return none
		}
		for _, name := range slices.Sorted(maps.Keys(groups)) {
			if groups[name] != gid {
				continue
			}
			if slices.Contains(sensitiveGroups, name) || slices.Contains(protected, name) {
				return none
			}
			out.group = name
		}
		for _, a := range accounts {
			// GID_MIN equals UID_MIN on every supported distribution.
			if a.Name != env.Admin && a.GID == gid && gid >= env.LoginDefs.UIDMin {
				return none
			}
		}
		owner += ":" + g
	}
	out.command = "sudo chown -h " + owner + " -- '" + dir + "'"
	return out
}

// writableBinds lists the host paths a container can write to: those of the
// definition and of every existing container.
func writableBinds(def *StackDefinition, containers []ContainerSummary) []string {
	var out []string
	for _, svc := range def.Services {
		for _, m := range svc.Spec.Mounts {
			if m.Type == "bind" && !m.ReadOnly {
				out = append(out, m.Source)
			}
		}
	}
	for _, c := range containers {
		for _, m := range c.Mounts {
			if m.Type == "bind" && m.RW {
				out = append(out, m.Source)
			}
		}
	}
	return out
}

// planChown sets the chown command of every target folder that exactly one
// container user needs, that holds no other bind source (EF-14) and that lies
// below no writable one: there a container could swap a parent for a symlink
// before the admin runs the command.
func (s *Service) planChown(env *BindEnv, def *StackDefinition, images map[string]*ImageConfig, containers []ContainerSummary, folders []stackFolderPlan) {
	var groups map[string]uint32
	if p, ok := s.Host.(GroupProbe); ok {
		if g, err := p.Groups(); err == nil {
			groups = g
		}
	}
	writable := writableBinds(def, containers)
	for i := range folders {
		f := &folders[i]
		if !f.Target || slices.ContainsFunc(writable, func(src string) bool {
			return src != f.Path && underPath(f.Path, src)
		}) {
			continue
		}
		users := map[string]bool{}
		nested := false
		for name, svc := range def.Services {
			for _, m := range svc.Spec.Mounts {
				if m.Type != "bind" {
					continue
				}
				nested = nested || strings.HasPrefix(m.Source, f.Path+"/")
				if m.Source == f.Path {
					user := ""
					if svc.Spec.User != nil {
						user = *svc.Spec.User
					}
					if user == "" && images[name] != nil {
						user = images[name].User
					}
					users[user] = true
				}
			}
		}
		if len(users) == 1 && !nested {
			for user := range users {
				f.chown = chownCommand(env, groups, s.ProtectedGroups, user, f.Path)
			}
		}
	}
}
