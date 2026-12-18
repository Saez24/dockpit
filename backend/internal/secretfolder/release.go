package secretfolder

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// Release implements [dockeredit.UIReleaseSource]: the release of actor that
// contains target, from the current store snapshot. Releases of other admins
// are never returned (SF-11). It does not touch the file system.
func (s *Service) Release(actor, target string) (dockeredit.UIRelease, bool) {
	if actor == "" || s.storeBroken {
		return dockeredit.UIRelease{}, false
	}
	for _, f := range s.store.all() {
		if f.Owner != actor || !strings.HasPrefix(target, f.abs()+"/") {
			continue
		}
		return dockeredit.UIRelease{
			ID: f.ID, Owner: f.Owner, OwnerUID: f.UID, Root: f.abs(), Inactive: s.inactiveReason(f),
			Open: func(name string) (*os.File, error) { return s.openEnv(f, name) },
		}, true
	}
	return dockeredit.UIRelease{}, false
}

// releaseReason maps the first blocking finding of a chain to the fixed
// reason of release_inactive.
func releaseReason(code string) string {
	switch code {
	case FindMissing:
		return ReasonMissing
	case FindForeignOwner, FindSystemUntrusted:
		return ReasonUntrustedOwner
	case FindACL:
		return ReasonACL
	case FindMountBoundary:
		return ReasonMountBoundary
	}
	return ReasonUntrustedMode
}

// openEnv opens name below the release f for reading, after every check: the
// account anew, the chain from "/" through the release down to the directory
// of the file (owner exactly the admin, no root alternative, no write ACL, no
// mount below the home) and the file itself. No content is read here. A
// [dockeredit.ReleaseError] means the release has no effect; any other
// failure concerns the file only.
func (s *Service) openEnv(f Folder, name string) (*os.File, error) {
	uid, reason := s.account(f.Owner)
	switch {
	case reason != "":
		return nil, &dockeredit.ReleaseError{Reason: ReasonAccount}
	case uid != f.UID:
		return nil, &dockeredit.ReleaseError{Reason: ReasonUIDChanged}
	}
	if path.Clean(name) != name || path.IsAbs(name) || name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return nil, dockeredit.ErrHostEnvRejected
	}
	root := strings.Split(f.Path, "/")
	parts := strings.Split(name, "/")
	c, err := s.fs.walkChain(f.Owner, uid, slices.Concat(root, parts[:len(parts)-1]))
	defer c.close()
	if err != nil {
		s.log.Warn("secret folder check failed", "folder", f.ID, "error", err)
		return nil, dockeredit.ErrHostEnvRejected
	}
	if it := c.firstBlocking(); it != nil {
		switch {
		case it.level <= len(root):
			return nil, &dockeredit.ReleaseError{Reason: releaseReason(it.Code)}
		case it.Code == FindMissing:
			return nil, dockeredit.ErrHostEnvMissing
		}
		return nil, dockeredit.ErrHostEnvRejected
	}
	return s.fs.openFile(c.homeFD, path.Join(f.Path, name), homeOf(f.Owner), uid)
}

// openFile opens the regular file rel below the home. It is stated through an
// O_PATH descriptor first, so nothing else than a regular file is ever opened
// for reading; the read descriptor must be that very file.
func (h *hostFS) openFile(homeFD int, rel, home string, uid uint32) (*os.File, error) {
	check := func(flags int) (int, syscall.Stat_t, error) {
		fd, st, err := h.open2(homeFD, rel, flags)
		if errors.Is(err, syscall.ENOENT) {
			return -1, st, dockeredit.ErrHostEnvMissing
		}
		if err != nil {
			return -1, st, dockeredit.ErrHostEnvRejected
		}
		if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || st.Size > dockeredit.MaxHostEnvFileBytes ||
			st.Mode&0o022 != 0 || st.Mode&0o400 == 0 || h.owner(path.Join(home, rel), &st) != uid {
			syscall.Close(fd)
			return -1, st, dockeredit.ErrHostEnvRejected
		}
		return fd, st, nil
	}
	probe, want, err := check(oPath | syscall.O_NOFOLLOW)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(probe) // O_PATH descriptor
	fd, got, err := check(syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK)
	if err != nil {
		return nil, err
	}
	real, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if got.Dev != want.Dev || got.Ino != want.Ino || err != nil || real != h.real(path.Join(home, rel)) {
		syscall.Close(fd)
		return nil, dockeredit.ErrHostEnvRejected
	}
	return os.NewFile(uintptr(fd), rel), nil
}

// List serves docker.stack.folder.list for the admin actor: every stored
// release, and the policy roots below the actor's home. The home of another
// admin is not searched.
func (s *Service) List(ctx context.Context, actor string) (*ListResult, error) {
	if s.storeBroken {
		return nil, fail(CodeUnavailable, nil)
	}
	out, err := bounded(ctx, s.listSlot, s.timeout, func(context.Context) (*ListResult, error) {
		return s.list(actor), nil
	})
	if err != nil {
		return nil, checkError(err)
	}
	return out, nil
}

func (s *Service) list(actor string) *ListResult {
	out := &ListResult{Enabled: s.enabled(), ChangesUnavailable: true, Interrupted: []struct{}{}, Folders: []FolderView{}}
	uid, reason := s.account(actor)
	if reason == "" {
		out.Home = homeOf(actor)
	}
	accounts := map[string]string{actor: reason}
	uids := map[string]uint32{actor: uid}
	for _, f := range s.store.all() {
		why, seen := accounts[f.Owner]
		if !seen {
			uids[f.Owner], why = s.account(f.Owner)
			accounts[f.Owner] = why
		}
		v := FolderView{ID: f.ID, Owner: f.Owner, OwnerUID: f.UID, Own: f.Owner == actor, Path: f.Path,
			Source: SourceUI, State: StateActive, Codes: []string{}}
		switch inactive := s.inactiveReason(f); {
		case inactive != "":
			v.State, v.Codes = StateBlocked, []string{inactive}
		case why != "":
			v.State, v.Codes = StateBlocked, []string{ReasonAccount}
		case uids[f.Owner] != f.UID:
			v.State, v.Codes = StateBlocked, []string{ReasonUIDChanged}
		case v.Own:
			v.State, v.Codes = s.chainState(actor, f.UID, f.Path)
		}
		out.Folders = append(out.Folders, v)
	}
	if out.Home == "" {
		return out
	}
	for _, r := range s.policyRoots() {
		rel, ok := strings.CutPrefix(r, out.Home+"/")
		if !ok {
			continue
		}
		state := StateBlocked
		if slices.Contains(s.trustedRoots, r) {
			state = StateActive
		}
		shown, _ := display(rel)
		out.Folders = append(out.Folders, FolderView{Path: shown, Source: SourcePolicy, State: state, Codes: []string{}})
	}
	return out
}

// chainState is the state of an own release: only the chain decides whether
// the env reader uses it.
func (s *Service) chainState(name string, uid uint32, rel string) (state string, codes []string) {
	codes = []string{}
	c, err := s.fs.walkChain(name, uid, strings.Split(rel, "/"))
	defer c.close()
	if err != nil {
		return StateBlocked, codes
	}
	state = StateActive
	for _, it := range c.items {
		if !slices.Contains(codes, it.Code) {
			codes = append(codes, it.Code)
		}
		if it.blocking && state != StateMissing {
			state = StateBlocked
			if it.Code == FindMissing {
				state = StateMissing
			}
		}
	}
	return state, codes
}
