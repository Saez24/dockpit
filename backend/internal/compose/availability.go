package compose

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Saez24/dockpit/internal/unitrun"
)

const (
	versionTimeout = 5 * time.Second
	maxLinkHops    = 40
)

var (
	reVersion    = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)([+~-][0-9A-Za-z.+~-]*)?\n?$`)
	rePrerelease = regexp.MustCompile(`(?i)[-~](rc|alpha|beta)`)
	reSocket     = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// fileStat is what the checks look at.
type fileStat struct {
	mode     fs.FileMode
	uid, gid uint32
	dev, ino uint64
	mtime    time.Time
}

// checker proves that Compose can be run (spec §5.0). The fields besides
// dockerSocket are replaced by tests only. It serialises its checks.
type checker struct {
	dockerSocket string
	// base stands for "/" ("" = "/").
	base   string
	binary string
	// lstat stats a path without following a final link.
	lstat     func(p string) (fileStat, error)
	hostReady func(context.Context) error
	timeout   time.Duration

	mu     sync.Mutex
	cached *versionResult
}

type versionResult struct {
	dev, ino uint64
	mtime    time.Time
	version  string
	ok       bool
}

func newChecker(dockerSocket string) *checker {
	return &checker{
		dockerSocket: dockerSocket, binary: composeBinary, lstat: lstat, timeout: versionTimeout,
		hostReady: func(ctx context.Context) error { return unitrun.HostReady(ctx, unitrun.DefaultHost()) },
	}
}

func lstat(p string) (fileStat, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return fileStat{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileStat{}, errors.New("no file status")
	}
	return fileStat{mode: fi.Mode(), uid: st.Uid, gid: st.Gid, dev: uint64(st.Dev), ino: st.Ino, mtime: fi.ModTime()}, nil
}

func (c *checker) real(logical string) string { return filepath.Join("/", c.base, logical) }

// trusted resolves the absolute path p component by component: every
// directory and every link on the way belongs to root, and no directory is
// writable by group or others. The target itself is returned unchecked. A
// missing component is [fs.ErrNotExist].
func (c *checker) trusted(p string) (resolved string, target fileStat, err error) {
	check := func(logical string) (fileStat, error) {
		st, err := c.lstat(c.real(logical))
		switch {
		case err != nil:
			return st, err
		case st.uid != 0:
			return st, errors.New("not owned by root")
		}
		return st, nil
	}
	root, err := check("/")
	if err != nil {
		return "", root, err
	}
	if root.mode.Perm()&0o022 != 0 {
		return "", root, errors.New("root directory writable")
	}
	cur, hops := "/", 0
	todo := strings.Split(p, "/")
	target = root
	for len(todo) > 0 {
		name := todo[0]
		todo = todo[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = path.Dir(cur) // cur is resolved already
			continue
		}
		next := path.Join(cur, name)
		if len(todo) == 0 {
			st, err := c.lstat(c.real(next))
			if err != nil {
				return "", st, err
			}
			if st.mode&fs.ModeSymlink == 0 {
				return next, st, nil
			}
		}
		st, err := check(next)
		if err != nil {
			return "", st, err
		}
		if st.mode&fs.ModeSymlink != 0 {
			if hops++; hops > maxLinkHops {
				return "", st, errors.New("too many links")
			}
			link, err := os.Readlink(c.real(next))
			if err != nil {
				return "", st, err
			}
			if path.IsAbs(link) {
				cur = "/"
			}
			todo = append(strings.Split(link, "/"), todo...)
			continue
		}
		if !st.mode.IsDir() || st.mode.Perm()&0o022 != 0 {
			return "", st, errors.New("untrusted directory")
		}
		cur, target = next, st
	}
	return cur, target, nil
}

// check runs the conditions of spec §5.0 in their order; the first one that
// applies wins.
func (c *checker) check(ctx context.Context) Availability {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := Availability{MinVersion: MinVersion}
	off := func(reason string) Availability { out.Reason = reason; return out }

	resolved, st, err := c.trusted(c.binary)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return off(ReasonMissing)
	case err != nil, st.uid != 0, !st.mode.IsRegular(), st.mode.Perm()&0o022 != 0, st.mode.Perm()&0o111 == 0:
		return off(ReasonUntrusted)
	}
	v := c.cached
	if v == nil || v.dev != st.dev || v.ino != st.ino || !v.mtime.Equal(st.mtime) {
		version, ok, evaluated := c.version(ctx, c.real(resolved))
		v = &versionResult{dev: st.dev, ino: st.ino, mtime: st.mtime, version: version, ok: ok}
		// A timeout or a failed start is asked again next time.
		if evaluated {
			c.cached = v
		}
	}
	out.Version = v.version
	if !v.ok {
		return off(ReasonOutdated)
	}
	if err := c.hostReady(ctx); err != nil {
		return off(ReasonDBus)
	}
	if !c.socketUsable() {
		return off(ReasonDockerSocket)
	}
	out.OK = true
	return out
}

// version runs "<binary> version --short" with an empty environment. evaluated
// reports that the output had the form of a version.
func (c *checker) version(ctx context.Context, binary string) (version string, ok, evaluated bool) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version", "--short")
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	// A writer instead of a pipe: Run then ends after WaitDelay also if a
	// child of the binary keeps stdout open.
	out := &boundedWriter{max: maxVersionOutput + 1}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil || len(out.data) > maxVersionOutput {
		return "", false, false
	}
	return parseVersion(string(out.data))
}

// boundedWriter keeps the first max bytes and discards the rest.
type boundedWriter struct {
	data []byte
	max  int
}

// Write implements io.Writer.
func (w *boundedWriter) Write(p []byte) (int, error) {
	w.data = append(w.data, p[:min(len(p), w.max-len(w.data))]...)
	return len(p), nil
}

// parseVersion reports the version in out, whether it is at least
// [MinVersion] and whether out had the form of a release.
func parseVersion(out string) (version string, ok, evaluated bool) {
	m := reVersion.FindStringSubmatch(out)
	if m == nil || rePrerelease.MatchString(m[4]) {
		return "", false, false
	}
	var n [3]int
	for i := range n {
		if len(m[i+1]) > maxVersionComponent {
			return "", false, false
		}
		n[i], _ = strconv.Atoi(m[i+1]) // digits only
	}
	ok = n[0] > 2 || n[0] == 2 && (n[1] > 30 || n[1] == 30 && n[2] >= 2)
	return strings.TrimSuffix(out, "\n"), ok, true
}

// socketUsable checks the Docker socket (A-12): it resolves to a plain path of
// a socket of root with a group other than 0, writable for that group and not
// for others, below directories only root can change.
func (c *checker) socketUsable() bool {
	_, _, ok := c.socket()
	return ok
}

// socket returns the resolved Docker socket and its group for the up unit, if
// it is usable.
func (c *checker) socket() (string, uint32, bool) {
	if !path.IsAbs(c.dockerSocket) {
		return "", 0, false
	}
	resolved, st, err := c.trusted(c.dockerSocket)
	ok := err == nil && reSocket.MatchString(resolved) && st.mode&fs.ModeSocket != 0 &&
		st.uid == 0 && st.gid != 0 && st.mode.Perm()&0o020 != 0 && st.mode.Perm()&0o002 == 0
	if !ok {
		return "", 0, false
	}
	return resolved, st.gid, true
}
