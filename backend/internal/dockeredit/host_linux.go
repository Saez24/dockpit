//go:build linux

package dockeredit

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// c2RetryPause is the production pause before the single C2 retry.
const c2RetryPause = 100 * time.Millisecond

// LinuxHost is the production HostProbe: it reads /proc, /etc/passwd and
// /etc/login.defs and finds dockerd's mount namespace (spec §5.2, C2).
// The zero value apart from DockerSocket is ready for production use.
type LinuxHost struct {
	// DockerSocket is the Docker Unix socket; SO_PEERCRED on a connection
	// to it yields the dockerd PID.
	DockerSocket string

	// Test seams for checkC2; nil or zero selects the production default.
	resolvePID func(context.Context) (int, error) // default h.dockerdPID
	readMI     func(string) ([]MountEntry, error) // default readMountinfo
	retryPause time.Duration                      // 0: c2RetryPause; negative: no pause (tests only)
}

// Mounts implements HostProbe. It fails with ErrEditUnsupported unless
// dockerd shares PID 1's mount namespace (C2, see checkC2).
func (h *LinuxHost) Mounts(ctx context.Context) (host, self *MountTable, err error) {
	dockerd, err := h.checkC2(ctx)
	if err != nil {
		return nil, nil, err
	}
	own, err := readMountinfo("/proc/self/mountinfo")
	if err != nil {
		return nil, nil, err
	}
	return NewMountTable(dockerd), NewMountTable(own), nil
}

// checkC2 returns dockerd's mountinfo entries if dockerd runs in the mount
// namespace of PID 1 (spec §5.2, C2, N1). The criterion is the rootKey of
// the topmost "/" mount in /proc/<dockerd>/mountinfo and /proc/1/mountinfo;
// unrelated mounts may change between the two reads without failing the
// check. Reading /proc/<pid>/ns/mnt is not an option: readlink there needs
// CAP_SYS_PTRACE, which the helper does not have.
//
// If both keys are valid but differ, checkC2 waits retryPause and retries
// exactly once, re-resolving the PID (dockerd may have restarted). PID or
// read errors and a missing or ambiguous "/" fail closed at once.
func (h *LinuxHost) checkC2(ctx context.Context) ([]MountEntry, error) {
	resolve := h.resolvePID
	if resolve == nil {
		resolve = h.dockerdPID
	}
	read := h.readMI
	if read == nil {
		read = readMountinfo
	}
	pause := h.retryPause
	if pause == 0 {
		pause = c2RetryPause
	}
	for attempt := 0; ; attempt++ {
		es, same, err := c2Attempt(ctx, resolve, read)
		if err != nil {
			return nil, err
		}
		if same {
			return es, nil
		}
		if attempt > 0 {
			return nil, fmt.Errorf("%w: dockerd runs in another mount namespace", ErrEditUnsupported)
		}
		if err := waitCtx(ctx, pause); err != nil {
			return nil, err
		}
	}
}

// c2Attempt runs one C2 comparison. same reports whether both root keys
// are valid and equal; es holds dockerd's entries.
func c2Attempt(ctx context.Context, resolve func(context.Context) (int, error),
	read func(string) ([]MountEntry, error)) (es []MountEntry, same bool, err error) {
	pid, err := resolve(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", ErrEditUnsupported, err)
	}
	p := "/proc/" + strconv.Itoa(pid) + "/mountinfo"
	dockerd, err := read(p)
	if err != nil {
		return nil, false, err
	}
	pid1, err := read("/proc/1/mountinfo")
	if err != nil {
		return nil, false, err
	}
	dk, ok := rootMountKey(dockerd)
	if !ok {
		return nil, false, fmt.Errorf("%w: no unique root mount in %s", ErrEditUnsupported, p)
	}
	ik, ok := rootMountKey(pid1)
	if !ok {
		return nil, false, fmt.Errorf("%w: no unique root mount in /proc/1/mountinfo", ErrEditUnsupported)
	}
	return dockerd, dk == ik, nil
}

// waitCtx waits d (d <= 0: not at all) unless ctx ends first, in which
// case it returns ctx.Err().
func waitCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ContainerMounts implements HostProbe. The file is 0444 and needs no
// CAP_SYS_PTRACE; the caller guards against PID reuse.
func (h *LinuxHost) ContainerMounts(_ context.Context, pid int) (*MountTable, error) {
	if pid <= 1 {
		return nil, fmt.Errorf("%w: invalid container pid", ErrEditUnsupported)
	}
	es, err := readMountinfo("/proc/" + strconv.Itoa(pid) + "/mountinfo")
	if err != nil {
		return nil, err
	}
	return NewMountTable(es), nil
}

func readMountinfo(path string) ([]MountEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: open %s: %w", ErrEditUnsupported, path, err)
	}
	defer f.Close() // read-only
	es, err := ParseMountinfo(f)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrEditUnsupported, path, err)
	}
	return es, nil
}

// dockerdPID returns the PID of the process serving the Docker socket. With
// socket activation the peer is systemd (PID 1); then /run/docker.pid is
// used, which must be a root-owned regular file. The process must be named
// dockerd and run as UID 0.
func (h *LinuxHost) dockerdPID(ctx context.Context) (int, error) {
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "unix", h.DockerSocket)
	if err != nil {
		return 0, fmt.Errorf("dial docker socket: %w", err)
	}
	defer c.Close() // only used for SO_PEERCRED
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("docker socket is not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("docker socket: %w", err)
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || credErr != nil {
		return 0, fmt.Errorf("SO_PEERCRED: %w", errors.Join(err, credErr))
	}
	pid := int(cred.Pid)
	if pid == 1 {
		if pid, err = pidFile("/run/docker.pid"); err != nil {
			return 0, err
		}
	}
	if err := checkDockerd(pid); err != nil {
		return 0, err
	}
	return pid, nil
}

func pidFile(path string) (int, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, fmt.Errorf("pid file: %w", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || !ok || st.Uid != 0 || fi.Size() > 32 {
		return 0, errors.New("pid file not a small root-owned regular file")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return 0, errors.New("pid file content invalid")
	}
	return pid, nil
}

func checkDockerd(pid int) error {
	dir := "/proc/" + strconv.Itoa(pid)
	comm, err := os.ReadFile(dir + "/comm")
	if err != nil || !bytes.Equal(bytes.TrimSpace(comm), []byte("dockerd")) {
		return errors.New("peer process is not dockerd")
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("stat %s: %w", dir, err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
		return errors.New("dockerd does not run as root")
	}
	return nil
}

// Accounts implements HostProbe.
func (h *LinuxHost) Accounts() (Accounts, LoginDefs, error) {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return nil, LoginDefs{}, fmt.Errorf("open passwd: %w", err)
	}
	defer f.Close() // read-only
	pw, err := ParsePasswd(f)
	if err != nil {
		return nil, LoginDefs{}, err
	}
	defs := DefaultLoginDefs
	if ld, err := os.Open("/etc/login.defs"); err == nil {
		defer ld.Close() // read-only
		if defs, err = ParseLoginDefs(ld); err != nil {
			return nil, LoginDefs{}, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, LoginDefs{}, fmt.Errorf("open login.defs: %w", err)
	}
	return pw, defs, nil
}

// Groups implements GroupProbe.
func (h *LinuxHost) Groups() (map[string]uint32, error) {
	f, err := os.Open("/etc/group")
	if err != nil {
		return nil, fmt.Errorf("open group: %w", err)
	}
	defer f.Close() // read-only
	out := map[string]uint32{}
	sc := bufio.NewScanner(io.LimitReader(f, 1<<20))
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		fields := strings.Split(sc.Text(), ":")
		if len(fields) < 3 {
			continue
		}
		if gid, err := strconv.ParseUint(fields[2], 10, 32); err == nil {
			out[fields[0]] = uint32(gid)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read group: %w", err)
	}
	return out, nil
}

// Walker implements HostProbe.
func (h *LinuxHost) Walker() PathWalker { return &FDWalker{} }

// Ports implements HostProbe (host network namespace).
func (h *LinuxHost) Ports() (PortSet, error) { return ReadHostPorts(os.DirFS("/proc")) }

// Addrs implements HostProbe; the standard library reads them via netlink.
func (h *LinuxHost) Addrs() ([]netip.Addr, error) {
	as, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("interface addresses: %w", err)
	}
	var out []netip.Addr
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	return out, nil
}

// NumCPU implements HostProbe.
func (h *LinuxHost) NumCPU() int { return runtime.NumCPU() }

// Devices implements HostProbe.
func (h *LinuxHost) Devices() (DirLister, DeviceStatFunc) { return ListDir, LstatDevice }
