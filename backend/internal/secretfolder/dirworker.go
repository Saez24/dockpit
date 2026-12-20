package secretfolder

// The stackdir worker creates the bind folders of a stack as the admin (spec
// stack-env-folders §5.2). Plan, protocol and transient unit are those of the
// folder worker; only the plan differs.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/fsbeneath"
)

// dirPlan is what the stackdir worker gets on stdin. Paths are absolute and
// below the home of User, parents before children.
type dirPlan struct {
	User     string                        `json:"user"`
	UID      uint32                        `json:"uid"`
	Rollback bool                          `json:"rollback"`
	Folders  []dockeredit.StackFolderEntry `json:"folders"`
}

func (p dirPlan) account() string { return p.User }

// validDirPath reports whether p may be created below home: no punctuation
// trick and no dot segment; ~/bin is on the PATH. The planner and the worker
// share this rule.
func validDirPath(home, p string) bool {
	rel, below := strings.CutPrefix(p, home+"/")
	return below && ValidPath(rel) && rel != "bin" && !strings.HasPrefix(rel, "bin/")
}

func (p dirPlan) validate() error {
	switch {
	case !dockeredit.ValidSecretOwnerName(p.User):
		return errors.New("plan: invalid user")
	case p.UID < minUID || p.UID > maxUID:
		return errors.New("plan: invalid uid")
	case len(p.Folders) == 0 || len(p.Folders) > dockeredit.MaxStackFolders:
		return errors.New("plan: invalid number of folders")
	}
	home := homeOf(p.User)
	seen := map[string]bool{}
	for i, f := range p.Folders {
		if !validDirPath(home, f.Path) || seen[f.Path] {
			return fmt.Errorf("plan: folder %d: invalid path", i)
		}
		seen[f.Path] = true
		if !p.Rollback && !seen[path.Dir(f.Path)] && (f.AnchorIno == 0 || f.AnchorMode&0o2000 != 0) {
			return fmt.Errorf("plan: folder %d: no parent", i)
		}
	}
	return nil
}

// RunDirWorker runs the stackdir worker of the calling account.
func RunDirWorker(in io.Reader, out io.Writer) error {
	return worker{uid: os.Getuid(), euid: os.Geteuid()}.runDirs(in, out)
}

func (w worker) runDirs(in io.Reader, out io.Writer) error {
	if w.euid == 0 || w.uid != w.euid {
		return errWorkerUser
	}
	if _, err := io.WriteString(out, workerReady); err != nil {
		return fmt.Errorf("write ready: %w", err)
	}
	var p dirPlan
	err := dockeredit.DecodeStrict(in, maxPlanBytes, &p)
	if err == nil {
		err = p.validate()
	}
	if err == nil && int64(p.UID) != int64(w.euid) {
		err = errWorkerUser
	}
	if err == nil {
		err = w.executeDirs(p)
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

func (w worker) executeDirs(p dirPlan) error {
	home, st, err := w.fs.openHome(p.User)
	if err != nil {
		return fmt.Errorf("open home: %w", err)
	}
	r := &workerRun{worker: w, p: workerPlan{User: p.User, UID: p.UID}, home: home, open: []int{home}}
	defer func() {
		for _, fd := range r.open {
			syscall.Close(fd) // read-only; every change is synced before
		}
	}()
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || w.fs.owner(homeOf(p.User), &st) != p.UID {
		return fmt.Errorf("home: %w", errWorkerChanged)
	}
	if p.Rollback {
		return r.removeDirs(p)
	}
	return r.makeDirs(p)
}

// relDir is the path below the home, "." for the home itself.
func relDir(user, p string) string {
	if p == homeOf(user) {
		return "."
	}
	return strings.TrimPrefix(p, homeOf(user)+"/")
}

// makeDirs checks every anchor before the first mkdir and creates the folders
// in the order of the plan.
func (r *workerRun) makeDirs(p dirPlan) error {
	planned := map[string]bool{}
	anchors := map[string]int{}
	for i, f := range p.Folders {
		parent := path.Dir(f.Path)
		planned[f.Path] = true
		if planned[parent] {
			continue
		}
		rel := relDir(p.User, parent)
		fd, err := r.openBelow(r.home, rel, dirFlags)
		if err != nil {
			return fmt.Errorf("folder %d: %w", i, err)
		}
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil {
			return fmt.Errorf("fstat: %w", err)
		}
		owner := r.fs.owner(parent, &st)
		if uint64(st.Dev) != f.AnchorDev || st.Ino != f.AnchorIno || st.Mode&0o7777 != f.AnchorMode ||
			owner != p.UID && owner != 0 || st.Mode&0o022 != 0 {
			return fmt.Errorf("folder %d: anchor: %w", i, errWorkerChanged)
		}
		if err := r.absent(fd, path.Base(f.Path)); err != nil {
			return err
		}
		anchors[parent] = fd
	}
	made := map[string]int{}
	for i, f := range p.Folders {
		parent, ok := made[path.Dir(f.Path)]
		if !ok {
			parent = anchors[path.Dir(f.Path)]
		}
		if r.before != nil {
			if err := r.before(i); err != nil {
				return err
			}
		}
		// mkdir sets the mode with fchmod and reopens the folder.
		fd, err := r.mkdir(parent, relDir(p.User, f.Path))
		if err != nil {
			return fmt.Errorf("folder %d: %w", i, err)
		}
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil {
			return fmt.Errorf("fstat: %w", err)
		}
		if r.fs.owner(f.Path, &st) != p.UID {
			return fmt.Errorf("folder %d: owner: %w", i, errWorkerChanged)
		}
		made[f.Path] = fd
	}
	return nil
}

// removeDirs removes, deepest first, the folders that still have their
// identity and are empty. Everything else stays.
func (r *workerRun) removeDirs(p dirPlan) error {
	var errs []error
	for i := len(p.Folders) - 1; i >= 0; i-- {
		f := p.Folders[i]
		if f.Ino == 0 {
			continue // identity never recorded
		}
		if err := r.removeDir(p.User, f); err != nil {
			errs = append(errs, fmt.Errorf("folder %d: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

func (r *workerRun) removeDir(user string, f dockeredit.StackFolderEntry) error {
	parent, err := r.openBelow(r.home, relDir(user, path.Dir(f.Path)), dirFlags)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	base := path.Base(f.Path)
	target, err := r.openBelow(parent, base, oPath|syscall.O_NOFOLLOW)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(target, &st); err != nil {
		return fmt.Errorf("fstat: %w", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || uint64(st.Dev) != f.Dev || st.Ino != f.Ino {
		return fmt.Errorf("not the new folder: %w", errWorkerChanged)
	}
	if err := fsbeneath.Rmdir(parent, base); err != nil { // fails unless empty
		return fmt.Errorf("rmdir: %w", err)
	}
	return fsync(parent)
}
