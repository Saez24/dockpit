package secretfolder

// The helper's own look at the objects of a plan, after a run and after a
// rollback (spec §7.4 step 4, §7.5). It reads metadata only.

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"syscall"
)

// openPlanned opens rel below the home of user without following anything
// ("." is the home) and stats it. The caller closes the descriptor.
func (h *hostFS) openPlanned(user, rel string) (int, syscall.Stat_t, error) {
	homeFD, st, err := h.openHome(user)
	if err != nil || rel == "." {
		return homeFD, st, err
	}
	defer syscall.Close(homeFD) // O_PATH descriptor
	return h.open2(homeFD, rel, oPath|syscall.O_NOFOLLOW)
}

// planned checks that rel is the user's object of dev and ino with mode.
func (h *hostFS) planned(user string, uid uint32, rel string, dev, ino uint64, mode uint32) error {
	fd, st, err := h.openPlanned(user, rel)
	if err != nil {
		return err
	}
	defer syscall.Close(fd) // O_PATH descriptor
	if uint64(st.Dev) != dev || st.Ino != ino || st.Mode&0o7777 != mode ||
		h.owner(path.Join(homeOf(user), rel), &st) != uid {
		return errWorkerChanged
	}
	return nil
}

// newFolder checks that rel is a folder of the user as the worker creates it:
// mode 0700 and without any ACL.
func (h *hostFS) newFolder(user string, uid uint32, rel string) error {
	fd, st, err := h.openPlanned(user, rel)
	if err != nil {
		return err
	}
	defer syscall.Close(fd) // O_PATH descriptor
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || st.Mode&0o7777 != newDirMode ||
		h.owner(path.Join(homeOf(user), rel), &st) != uid {
		return errWorkerChanged
	}
	present, _, err := h.acl(fd)
	if err != nil {
		return err
	}
	if present || h.inherits(fd) {
		return errors.New("new folder has an ACL")
	}
	return nil
}

// atNewState checks that every object of changes is as the plan leaves it,
// and the nearest existing parent of the new folders is still the same.
func (h *hostFS) atNewState(user string, uid uint32, changes []plannedChange) error {
	newMode := make(map[string]uint32, len(changes))
	for _, c := range changes {
		if c.Op == opChmod {
			newMode[string(c.Name)] = c.NewMode
		}
	}
	for i, c := range changes {
		name := string(c.Name)
		var err error
		switch {
		case c.Op == opChmod:
			err = h.planned(user, uid, name, c.Dev, c.Ino, c.NewMode)
		default:
			if i == 0 { // all mkdirs share the parent of the topmost one
				parent := path.Dir(name)
				mode, changed := newMode[parent]
				if !changed {
					mode = c.OldMode
				}
				err = h.planned(user, uid, parent, c.Dev, c.Ino, mode)
			}
			if err == nil {
				err = h.newFolder(user, uid, name)
			}
		}
		if err != nil {
			return fmt.Errorf("change %d: %w", i, err)
		}
	}
	return nil
}

// gone reports whether nothing exists at rel, looked up below the parent of
// the new folders of a plan, which must still be the recorded one: a missing
// home or a moved parent proves nothing.
func (h *hostFS) gone(user string, uid uint32, parent string, dev, ino uint64, rel string) bool {
	fd, st, err := h.openPlanned(user, parent)
	if err != nil {
		return false
	}
	defer syscall.Close(fd) // O_PATH descriptor
	if uint64(st.Dev) != dev || st.Ino != ino || h.owner(path.Join(homeOf(user), parent), &st) != uid {
		return false
	}
	if parent != "." {
		rel = strings.TrimPrefix(rel, parent+"/")
	}
	child, _, err := h.open2(fd, rel, oPath|syscall.O_NOFOLLOW)
	if err == nil {
		syscall.Close(child) // O_PATH descriptor
	}
	return errors.Is(err, syscall.ENOENT)
}

// notOldState returns the changes whose object is not in its old state: an
// object with its old identity and mode, a new folder that does not exist.
func (h *hostFS) notOldState(user string, uid uint32, changes []plannedChange) []plannedChange {
	var out []plannedChange
	var parent string // of the topmost new folder, shared by all of them
	for _, c := range changes {
		name := string(c.Name)
		old := false
		if c.Op == opChmod {
			old = h.planned(user, uid, name, c.Dev, c.Ino, c.OldMode) == nil
		} else {
			if parent == "" {
				parent = path.Dir(name)
			}
			old = h.gone(user, uid, parent, c.Dev, c.Ino, name)
		}
		if !old {
			out = append(out, c)
		}
	}
	return out
}
