package compose

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

var errWorkerUser = errors.New("file worker: wrong user")

const (
	tempName    = ".dockpit-tmp-"
	newDirMode  = 0o750
	newFileMode = 0o640
)

// fileWorker reads and writes one compose file with the rights of the account
// it runs as (spec §5.1).
type fileWorker struct {
	fs        fsys
	uid, euid int
	// acl and chown are replaced by tests.
	acl   func(fd int) bool
	chown func(fd int, gid int) error
}

func newFileWorker() fileWorker {
	return fileWorker{
		uid: os.Getuid(), euid: os.Geteuid(),
		acl: func(fd int) bool {
			present, _, err := dockeredit.ACLState(fd)
			return present || err != nil // a doubt warns
		},
		chown: func(fd, gid int) error { return syscall.Fchown(fd, -1, gid) },
	}
}

// RunFileWorker runs the file worker: it announces itself on out, reads one
// plan from in and answers with one line. It refuses to run as root or for a
// plan of another UID. A nil error means that the answer was written, whatever
// its code.
func RunFileWorker(in io.Reader, out io.Writer) error { return newFileWorker().run(in, out) }

func (w fileWorker) run(in io.Reader, out io.Writer) error {
	if w.euid == 0 || w.uid != w.euid {
		return errWorkerUser
	}
	if _, err := io.WriteString(out, unitrun.Ready); err != nil {
		return fmt.Errorf("write ready: %w", err)
	}
	var p filePlan
	if err := dockeredit.DecodeStrict(in, maxPlan, &p); err != nil {
		return errors.New("decode plan")
	}
	if err := p.validate(); err != nil {
		return err
	}
	if int64(p.UID) != int64(w.euid) {
		return errWorkerUser
	}
	data, err := encodeJSON(w.execute(p))
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		return fmt.Errorf("write answer: %w", err)
	}
	return nil
}

func (w fileWorker) execute(p filePlan) fileAnswer {
	switch p.Op {
	case opRead:
		return w.read(p, MaxYAML)
	case opDotenv:
		return w.read(p, maxDotenvFile)
	case opWrite:
		return w.write(p)
	}
	return w.create(p)
}

func answer(code string) fileAnswer { return fileAnswer{Code: code} }

// classify maps a system error; denied is the code for missing rights.
func classify(err error, denied string) fileAnswer {
	switch {
	case errors.Is(err, errSymlink), errors.Is(err, errNotDirectory), errors.Is(err, syscall.ENOTDIR):
		return answer(answerDirInvalid)
	case errors.Is(err, fs.ErrNotExist):
		return answer(answerMissing)
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		return answer(denied)
	case errors.Is(err, syscall.ELOOP):
		return answer(answerInvalid)
	}
	return answer(answerFailed)
}

// oldFile is the content and status of an existing file.
type oldFile struct {
	data []byte
	st   syscall.Stat_t
	acl  bool
}

// readAt reads the regular file name below dirfd, never through a link and
// never blocking on a FIFO. The code is "ok" or why it failed.
func (w fileWorker) readAt(dirfd int, name string, limit int) (oldFile, string) {
	var old oldFile
	fd, err := syscall.Openat(dirfd, name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, syscall.ENXIO): // a socket
		return old, answerInvalid
	case err != nil:
		return old, classify(err, answerUnreadable).Code
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close() // read-only
	if err := syscall.Fstat(fd, &old.st); err != nil {
		return old, answerFailed
	}
	if old.st.Mode&syscall.S_IFMT != syscall.S_IFREG || old.st.Size > int64(limit) {
		return old, answerInvalid
	}
	if old.data, err = io.ReadAll(io.LimitReader(f, int64(limit)+1)); err != nil {
		return old, answerFailed
	}
	if len(old.data) > limit || !utf8.Valid(old.data) {
		return old, answerInvalid
	}
	old.acl = w.acl(fd)
	return old, answerOK
}

func (w fileWorker) read(p filePlan, limit int) fileAnswer {
	dir, _, err := w.fs.openDir(p.Dir)
	if err != nil {
		return classify(err, answerUnreadable)
	}
	defer syscall.Close(dir)
	old, code := w.readAt(dir, p.File, limit)
	if code != answerOK {
		return answer(code)
	}
	return fileAnswer{Code: answerOK, Content: old.data, ACL: old.acl}
}

// syncDir syncs the directory behind the O_PATH descriptor fd.
func syncDir(fd int) error {
	d, err := syscall.Openat(fd, ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(d) // read-only
	return syscall.Fsync(d)
}

// writeNew creates name below dirfd exclusively with data. finish sets owner
// and mode. On any error the file is removed again.
func writeNew(dirfd int, name string, data []byte, finish func(fd int) error) (err error) {
	fd, err := syscall.Openat(dirfd, name, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() {
		if err != nil {
			_ = syscall.Unlinkat(dirfd, name) // best effort, our own file
		}
	}()
	_, werr := f.Write(data)
	if werr == nil {
		werr = finish(fd)
	}
	if werr == nil {
		werr = f.Sync()
	}
	return errors.Join(werr, f.Close())
}

const maxTempScan = 10000

var reTempFile = regexp.MustCompile(`^\.dockpit-tmp-[0-9a-f]{16}$`)

// removeTemp deletes what a killed run left in the folder behind dirfd. The
// unit name is fixed, so no other worker writes now. Best effort.
func removeTemp(dirfd int, mine func(name string, st *syscall.Stat_t) bool) {
	fd, err := syscall.Openat(dirfd, ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	d := os.NewFile(uintptr(fd), "folder")
	defer d.Close() // read-only
	for seen := 0; seen < maxTempScan; {
		names, err := d.Readdirnames(256)
		for _, name := range names {
			if !reTempFile.MatchString(name) {
				continue
			}
			f, st, serr := statAt(dirfd, name)
			if serr != nil {
				continue
			}
			syscall.Close(f) // O_PATH descriptor
			if st.Mode&syscall.S_IFMT == syscall.S_IFREG && mine(name, &st) {
				_ = syscall.Unlinkat(dirfd, name)
			}
		}
		if err != nil {
			return
		}
		seen += len(names)
	}
}

func (w fileWorker) write(p filePlan) fileAnswer {
	dir, dst, err := w.fs.openDir(p.Dir)
	if err != nil {
		return classify(err, answerReadonly)
	}
	defer syscall.Close(dir)
	old, code := w.readAt(dir, p.File, MaxYAML)
	if code != answerOK {
		if code == answerUnreadable {
			code = answerReadonly
		}
		return answer(code)
	}
	// Checked again on the open objects: the helper looked before the run.
	me := uint32(w.euid)
	if w.fs.owner(p.Dir, &dst) != me || w.fs.owner(path.Join(p.Dir, p.File), &old.st) != me {
		return answer(answerOwnerChanged)
	}
	if revision(old.data) != p.BaseRevision {
		return answer(answerConflict)
	}
	removeTemp(dir, func(name string, st *syscall.Stat_t) bool {
		return w.fs.owner(path.Join(p.Dir, name), st) == me
	})
	var random [8]byte
	rand.Read(random[:])
	tmp := tempName + hex.EncodeToString(random[:])
	err = writeNew(dir, tmp, p.Content, func(fd int) error {
		// Never o+w, setuid, setgid or sticky.
		mode := old.st.Mode & 0o777 &^ 0o002
		if old.acl {
			// The group bits are the mask of the ACL, which is lost: they would
			// give the owning group rights it may never have had.
			mode &^= 0o070
		}
		if w.chown(fd, int(old.st.Gid)) != nil {
			// The group stays ours, so it gets nothing.
			mode &^= 0o070
		}
		return syscall.Fchmod(fd, mode)
	})
	if err != nil {
		return classify(err, answerReadonly)
	}
	if err := syscall.Renameat(dir, tmp, dir, p.File); err != nil {
		_ = syscall.Unlinkat(dir, tmp)
		return classify(err, answerReadonly)
	}
	// The new file is in effect; a failed sync only risks its durability.
	_ = syncDir(dir)
	return answer(answerOK)
}

// openFolder opens the project folder for create, making missing components
// below the home. created lists the folders made, also on an error.
func (w fileWorker) openFolder(p filePlan) (fd int, created []string, err error) {
	fd, _, err = w.fs.openDir(p.Home)
	if err != nil {
		return -1, nil, err
	}
	cur := p.Home
	for name := range strings.SplitSeq(strings.TrimPrefix(p.Dir, p.Home+"/"), "/") {
		cur = path.Join(cur, name)
		made := false
		next, st, err := statAt(fd, name)
		if errors.Is(err, fs.ErrNotExist) {
			switch merr := syscall.Mkdirat(fd, name, newDirMode); {
			case merr == nil:
				made = true
				created = append(created, cur)
			case !errors.Is(merr, syscall.EEXIST):
				syscall.Close(fd)
				return -1, created, merr
			}
			next, st, err = statAt(fd, name)
		}
		if err == nil {
			if err = dirError(&st); err == nil && made {
				err = errors.Join(chmodNewDir(fd, name), syncDir(fd))
			}
			if err != nil {
				syscall.Close(next)
			}
		}
		syscall.Close(fd) // O_PATH descriptor
		if err != nil {
			return -1, created, err
		}
		fd = next
	}
	return fd, created, nil
}

// chmodNewDir sets the mode of a new folder, which the umask reduced, and
// keeps an inherited setgid bit.
func chmodNewDir(parent int, name string) error {
	fd, err := syscall.Openat(parent, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		// A new folder has at least rwx for its owner, unless a default ACL
		// says otherwise.
		return err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	return syscall.Fchmod(fd, newDirMode|st.Mode&syscall.S_ISGID)
}

func (w fileWorker) create(p filePlan) fileAnswer {
	dir, created, err := w.openFolder(p)
	with := func(a fileAnswer) fileAnswer { a.Created = created; return a }
	if err != nil {
		return with(classify(err, answerReadonly))
	}
	defer syscall.Close(dir)
	var st syscall.Stat_t
	if err := syscall.Fstat(dir, &st); err != nil {
		return with(answer(answerFailed))
	}
	if w.fs.owner(p.Dir, &st) != uint32(w.euid) {
		return with(answer(answerReadonly))
	}
	for _, name := range fileNames {
		fd, _, err := statAt(dir, name)
		if err == nil {
			syscall.Close(fd)
			return with(answer(answerExists))
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return with(classify(err, answerReadonly))
		}
	}
	err = writeNew(dir, p.File, p.Content, func(fd int) error { return syscall.Fchmod(fd, newFileMode) })
	switch {
	case errors.Is(err, fs.ErrExist):
		return with(answer(answerExists))
	case err != nil:
		return with(classify(err, answerReadonly))
	}
	_ = syncDir(dir) // in effect, see write
	return with(answer(answerOK))
}
