package secretfolder

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/fsbeneath"
)

// errWorkerChanged marks an object that differs from the plan.
var errWorkerChanged = errors.New("object differs from the plan")

var errWorkerUser = errors.New("folder worker: wrong user")

// Open flags of the worker. O_NONBLOCK keeps a FIFO from blocking; no file is
// ever read (SF-8).
const (
	objectFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	dirFlags    = objectFlags | syscall.O_DIRECTORY
)

type worker struct {
	fs        hostFS
	uid, euid int
	// before runs ahead of the i-th change of a forward run (tests).
	before func(i int) error
}

// RunWorker runs the folder worker: it changes folders in the home of the
// user it runs as, following the plan it reads from in (spec §7). It refuses
// to run as root or for a plan of another UID.
func RunWorker(in io.Reader, out io.Writer) error {
	return worker{uid: os.Getuid(), euid: os.Geteuid()}.run(in, out)
}

func (w worker) run(in io.Reader, out io.Writer) error {
	if w.euid == 0 || w.uid != w.euid {
		return errWorkerUser
	}
	if _, err := io.WriteString(out, workerReady); err != nil {
		return fmt.Errorf("write ready: %w", err)
	}
	p, err := decodeWorkerPlan(in)
	if err == nil && int64(p.UID) != int64(w.euid) {
		err = errWorkerUser
	}
	if err == nil {
		err = w.execute(p)
	}
	result := resultOK
	switch {
	case errors.Is(err, errWorkerChanged):
		result = resultChanged
	case err != nil:
		result = resultFailed
	}
	if _, werr := io.WriteString(out, resultLine(result)); werr != nil {
		return errors.Join(err, fmt.Errorf("write result: %w", werr))
	}
	return err
}

// workerRun is the run of one plan: the open home and the descriptors to close.
type workerRun struct {
	worker
	p    workerPlan
	home int
	open []int
}

func (w worker) execute(p workerPlan) error {
	home, st, err := w.fs.openHome(p.User)
	if err != nil {
		return fmt.Errorf("open home: %w", err)
	}
	r := &workerRun{worker: w, p: p, home: home, open: []int{home}}
	defer func() {
		for _, fd := range r.open {
			syscall.Close(fd) // read-only; every change is synced before
		}
	}()
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || w.fs.owner(homeOf(p.User), &st) != p.UID {
		return fmt.Errorf("home: %w", errWorkerChanged)
	}
	if p.Rollback {
		return r.rollback()
	}
	return r.forward()
}

// openBelow opens name below dirfd with openat2 and keeps the descriptor for
// the end of the run. An object that cannot be opened differs from the plan.
func (r *workerRun) openBelow(dirfd int, name string, flags int) (int, error) {
	fd, err := r.fs.beneath(dirfd, name, flags)
	switch {
	case err == nil:
		r.open = append(r.open, fd)
		return fd, nil
	case noOpenat2(err):
		return -1, fmt.Errorf("openat2: %w", err)
	}
	return -1, fmt.Errorf("%w: %w", errWorkerChanged, err)
}

// stat stats the object behind fd, found at rel, and checks what every object
// of a plan is: the user's own, a directory in the chain and as the folder,
// else a directory or a regular file, with one link in a forward run.
func (r *workerRun) stat(fd int, rel string) (syscall.Stat_t, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return st, fmt.Errorf("fstat: %w", err)
	}
	// A rollback only asks for the identity (spec §7.5), so a link added
	// since the change does not keep the old mode away.
	file := strings.HasPrefix(rel, r.p.Path+"/") && (st.Nlink == 1 || r.p.Rollback)
	switch typ := st.Mode & syscall.S_IFMT; {
	case typ == syscall.S_IFDIR:
	case typ == syscall.S_IFREG && file:
	default:
		return st, fmt.Errorf("type or links: %w", errWorkerChanged)
	}
	if r.fs.owner(path.Join(homeOf(r.p.User), rel), &st) != r.p.UID {
		return st, fmt.Errorf("owner: %w", errWorkerChanged)
	}
	return st, nil
}

// expect checks that fd is still the object of dev and ino with mode.
func (r *workerRun) expect(fd int, rel string, dev, ino uint64, mode uint32) error {
	st, err := r.stat(fd, rel)
	if err != nil {
		return err
	}
	if uint64(st.Dev) != dev || st.Ino != ino || st.Mode&0o7777 != mode {
		return fmt.Errorf("identity or mode: %w", errWorkerChanged)
	}
	return nil
}

// absent checks that nothing exists at base below dirfd: only ENOENT counts.
func (r *workerRun) absent(dirfd int, base string) error {
	fd, err := r.fs.beneath(dirfd, base, oPath|syscall.O_NOFOLLOW)
	switch {
	case errors.Is(err, syscall.ENOENT):
		return nil
	case err == nil:
		syscall.Close(fd) // O_PATH descriptor
		return fmt.Errorf("target exists: %w", errWorkerChanged)
	case noOpenat2(err):
		return fmt.Errorf("openat2: %w", err)
	}
	return fmt.Errorf("%w: %w", errWorkerChanged, err)
}

// forward checks all objects of the plan before the first change and then
// changes them in the order of the plan (spec §7.4). chmod goes to the very
// descriptor that was checked.
func (r *workerRun) forward() error {
	fds := make([]int, len(r.p.Changes)) // chmod: the object; mkdir: the existing parent
	for i, ch := range r.p.Changes {
		name := string(ch.Name)
		var err error
		switch {
		case ch.Op == opChmod:
			if fds[i], err = r.openBelow(r.home, name, objectFlags); err == nil {
				err = r.expect(fds[i], name, ch.Dev, ch.Ino, ch.OldMode)
			}
		case i == 0: // the topmost mkdir; those below share its parent
			parent := path.Dir(name)
			if fds[i], err = r.openBelow(r.home, parent, dirFlags); err == nil {
				err = r.expect(fds[i], parent, ch.Dev, ch.Ino, ch.OldMode)
			}
			if err == nil {
				err = r.absent(fds[i], path.Base(name))
			}
		}
		if err != nil {
			return fmt.Errorf("check change %d: %w", i, err)
		}
	}
	parent := fds[0] // of the next mkdir
	for i, ch := range r.p.Changes {
		if r.before != nil {
			if err := r.before(i); err != nil {
				return err
			}
		}
		var err error
		if ch.Op == opMkdir {
			parent, err = r.mkdir(parent, string(ch.Name))
		} else {
			err = r.chmod(fds[i], ch, ch.OldMode, ch.NewMode)
		}
		if err != nil {
			return fmt.Errorf("change %d: %w", i, err)
		}
	}
	return nil
}

// mkdir creates name in the directory parent and returns the new folder.
func (r *workerRun) mkdir(parent int, name string) (int, error) {
	base := path.Base(name)
	if err := syscall.Mkdirat(parent, base, newDirMode); err != nil {
		if errors.Is(err, syscall.EEXIST) {
			return -1, fmt.Errorf("target exists: %w", errWorkerChanged)
		}
		return -1, fmt.Errorf("mkdirat: %w", err)
	}
	fd, err := r.openBelow(parent, base, dirFlags)
	if err != nil {
		return -1, err
	}
	st, err := r.stat(fd, name)
	if err != nil {
		return -1, err
	}
	if st.Mode&0o7777 != newDirMode {
		return -1, fmt.Errorf("new folder mode: %w", errWorkerChanged)
	}
	return fd, errors.Join(fsync(fd), fsync(parent))
}

// chmod sets the mode of the object behind fd from "from" to "to", if it still
// is the object of ch, and syncs it and its directory.
func (r *workerRun) chmod(fd int, ch plannedChange, from, to uint32) error {
	name := string(ch.Name)
	if err := r.expect(fd, name, ch.Dev, ch.Ino, from); err != nil {
		return err
	}
	if err := syscall.Fchmod(fd, to); err != nil {
		return fmt.Errorf("fchmod: %w", err)
	}
	if err := r.expect(fd, name, ch.Dev, ch.Ino, to); err != nil {
		return err
	}
	if err := fsync(fd); err != nil || name == "." { // the parent of the home is not ours
		return err
	}
	parent, err := r.openBelow(r.home, path.Dir(name), dirFlags)
	if err != nil {
		return err
	}
	return fsync(parent)
}

func fsync(fd int) error {
	if err := syscall.Fsync(fd); err != nil {
		return fmt.Errorf("fsync: %w", err)
	}
	return nil
}

// rollback takes the plan back in reverse order, the only run that adds mode
// bits (SF-6, spec §7.5). What is not as this plan left it stays; one failure
// does not stop the others.
func (r *workerRun) rollback() error {
	// The nearest existing parent of the mkdirs, which come first.
	var anchor string
	if first := r.p.Changes[0]; first.Op == opMkdir {
		anchor = path.Dir(string(first.Name))
	}
	var errs []error
	for i := len(r.p.Changes) - 1; i >= 0; i-- {
		ch := r.p.Changes[i]
		var err error
		if ch.Op == opMkdir {
			err = r.unmkdir(anchor, ch)
		} else {
			err = r.restore(ch)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("roll back change %d: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

// restore sets the old mode again on the unchanged object that has the new
// one. An object that still has the old mode was never changed.
func (r *workerRun) restore(ch plannedChange) error {
	name := string(ch.Name)
	fd, err := r.openBelow(r.home, name, objectFlags)
	if err != nil {
		return err
	}
	if r.expect(fd, name, ch.Dev, ch.Ino, ch.OldMode) == nil {
		return nil
	}
	return r.chmod(fd, ch, ch.NewMode, ch.OldMode)
}

// unmkdir removes a folder of the plan, only if it is an empty directory of
// the user with exactly the mode dockpit gave it, below the unchanged anchor.
func (r *workerRun) unmkdir(anchor string, ch plannedChange) error {
	fd, err := r.openBelow(r.home, anchor, dirFlags)
	if err != nil {
		return err
	}
	st, err := r.stat(fd, anchor)
	if err != nil {
		return err
	}
	if uint64(st.Dev) != ch.Dev || st.Ino != ch.Ino {
		return fmt.Errorf("parent identity: %w", errWorkerChanged)
	}
	name := string(ch.Name)
	parent, err := r.openBelow(r.home, path.Dir(name), dirFlags)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	base := path.Base(name)
	target, err := r.openBelow(parent, base, oPath|syscall.O_NOFOLLOW)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if st, err = r.stat(target, name); err != nil {
		return err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || st.Mode&0o7777 != newDirMode {
		return fmt.Errorf("not the new folder: %w", errWorkerChanged)
	}
	if err := fsbeneath.Rmdir(parent, base); err != nil { // fails unless empty
		return fmt.Errorf("rmdir: %w", err)
	}
	return fsync(parent)
}
