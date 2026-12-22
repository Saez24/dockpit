// Package unitrun runs a worker of the helper as a transient systemd unit: it
// starts systemd-run with a fixed command line, hands the worker its plan on
// stdin after the ready line, and proves that the unit ended. It is no general
// way to run programs: the caller builds the whole command line from checked
// values.
package unitrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Paths of the host.
const (
	// SystemdRunPath and SystemctlPath are the programs that start and stop a
	// unit.
	SystemdRunPath = "/usr/bin/systemd-run"
	SystemctlPath  = "/usr/bin/systemctl"
	// WorkerPath is the packaged helper, whatever binary runs this code.
	WorkerPath = "/usr/bin/dockpit-helper"
	// sdBootedDir exists only if systemd is PID 1 (sd_booted(3)).
	sdBootedDir = "/run/systemd/system"
	systemBus   = "/run/dbus/system_bus_socket"

	// DefaultHelperSocket and DefaultDockerSocket are the sockets no worker may
	// reach, whatever is configured.
	DefaultHelperSocket = "/run/dockpit/helper.sock"
	DefaultDockerSocket = "/run/docker.sock"
)

// Ready is the line a worker writes before it reads its plan.
const Ready = "ready\n"

const (
	waitDelay    = time.Second
	busTimeout   = time.Second
	pollInterval = 50 * time.Millisecond
)

// Output limits: stderr is untrusted and only counted.
const (
	// MaxStderr is how much a unit may write to stderr.
	MaxStderr     = 4 << 10
	maxShowOutput = 256
)

var reSocketPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

var (
	// ErrBusy: a run is going on, or an earlier one is not proven inactive.
	ErrBusy = errors.New("unit busy")
	// ErrTimeout: the run or the request ended before the result.
	ErrTimeout = errors.New("unit: time limit or request ended")
	// ErrOutput: the unit wrote more than allowed.
	ErrOutput = errors.New("unit: too much output")
	// ErrProtocol: the worker did not keep to the protocol.
	ErrProtocol = errors.New("worker protocol violated")
)

// ReadReady reads exactly the ready line from the output of a worker, which is
// untrusted. It never reads past it.
func ReadReady(r io.Reader) error {
	buf := make([]byte, len(Ready))
	if _, err := io.ReadFull(r, buf); err != nil {
		return fmt.Errorf("read ready: %w", err)
	}
	if string(buf) != Ready {
		return ErrProtocol
	}
	return nil
}

// Host is what a transient unit needs of the machine; tests replace the paths.
type Host struct {
	SystemdRun, Systemctl  string
	SdBootedDir, BusSocket string
}

// DefaultHost returns the paths of a Debian or Fedora system.
func DefaultHost() Host {
	return Host{SystemdRun: SystemdRunPath, Systemctl: SystemctlPath, SdBootedDir: sdBootedDir, BusSocket: systemBus}
}

// HostReady returns why h cannot run transient units, or nil: systemd must be
// PID 1, both programs present and the system bus must accept connections.
func HostReady(ctx context.Context, h Host) error {
	if info, err := os.Lstat(h.SdBootedDir); err != nil || !info.IsDir() {
		return errors.New("systemd is not PID 1")
	}
	for _, p := range []string{h.SystemdRun, h.Systemctl} {
		if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return fmt.Errorf("%s is missing", p)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, busTimeout)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", h.BusSocket)
	if err != nil {
		return fmt.Errorf("system bus: %w", err)
	}
	conn.Close() // nothing was sent
	return nil
}

// Hidden returns the socket paths a unit must not reach: the default ones and
// the configured ones. It returns an error if a configured path is not on the
// positive list, or if hiding one would hide /usr or one of keep.
func Hidden(helperSocket, dockerSocket string, keep ...string) ([]string, error) {
	for _, p := range []string{helperSocket, dockerSocket} {
		if !reSocketPath.MatchString(p) || path.Clean(p) != p {
			return nil, errors.New("socket path not allowed")
		}
	}
	defaultDir, helperDir := path.Dir(DefaultHelperSocket), path.Dir(helperSocket)
	paths := []string{DefaultDockerSocket, defaultDir}
	if dockerSocket != DefaultDockerSocket {
		paths = append(paths, dockerSocket)
	}
	if helperSocket != DefaultHelperSocket {
		paths = append(paths, helperSocket)
		if helperDir != defaultDir {
			paths = append(paths, helperDir)
		}
	}
	// Hiding one of these, or a directory above it, would hide what the worker
	// needs or the worker itself.
	for _, p := range append(slices.Clone(paths), helperDir) {
		for _, k := range append(slices.Clone(keep), "/usr") {
			if p == "/" || p == k || strings.HasPrefix(k, p+"/") {
				return nil, errors.New("socket directory not allowed")
			}
		}
	}
	return paths, nil
}

// Config is one fixed unit and the limits of its runs.
type Config struct {
	// Name is the unit without ".service"; systemd refuses a second run.
	Name string
	// RunLimit bounds "ready", answer and end of systemd-run together.
	RunLimit time.Duration
	// InactiveLimit bounds stop, the state of the unit and the EOF together.
	InactiveLimit time.Duration
	// The programs, see [Host].
	SystemdRun, Systemctl string
}

// Outcome is what a run left behind.
type Outcome struct {
	// Answered reports that the answer function returned; only then may the
	// caller read what it stored.
	Answered bool
	// Sent reports that the plan, or a part of it, may have reached the worker.
	Sent bool
	// Inactive reports that the unit is proven inactive. Without it nothing may
	// follow the run.
	Inactive bool
	// Err is why the run was broken off or did not happen.
	Err error
	// Exit is the error of systemd-run.
	Exit error
}

// Unit is the state of one fixed unit; the zero value is ready for use. It is
// safe for concurrent use; only one operation runs at a time, the others fail
// at once.
type Unit struct {
	mu sync.Mutex
	// last is the run that is not proven inactive yet, or nil.
	last *run
}

// run is what stays of a run: eof is closed once its stdout reached EOF. The
// reader of the stdout owns the pipe and lives until then, at the latest until
// the helper ends.
type run struct{ eof chan struct{} }

// Run runs systemd-run with args once. After the ready line of the worker it
// writes plan to its stdin and lets answer read the rest of stdout; answer
// reports whether the worker succeeded, and without that the unit is stopped.
// Run returns when the unit is proven inactive or the limit for that proof is
// over. ctx bounds the run together with c.RunLimit; stopping has a limit of
// its own. answer runs in its own goroutine, which may outlive Run.
func (u *Unit) Run(ctx context.Context, c Config, args []string, plan []byte,
	answer func(stdout io.Reader) (ok bool, err error)) Outcome {
	if !u.mu.TryLock() {
		return Outcome{Err: ErrBusy}
	}
	defer u.mu.Unlock()
	if u.last != nil {
		return Outcome{Err: ErrBusy}
	}
	// Nothing was started yet, so there is nothing to wait for.
	notStarted := func(err error) Outcome { return Outcome{Inactive: true, Err: err} }
	ctx, cancel := context.WithTimeout(ctx, c.RunLimit)
	defer cancel()
	if ctx.Err() != nil {
		return notStarted(ErrTimeout)
	}

	// Own pipes: exec must not close stdout after WaitDelay, only a real EOF
	// counts.
	stdinR, stdin, err := os.Pipe()
	if err != nil {
		return notStarted(fmt.Errorf("stdin pipe: %w", err))
	}
	defer stdin.Close() // closed before on every path that started the unit
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		stdinR.Close()
		return notStarted(fmt.Errorf("stdout pipe: %w", err))
	}
	stderr := &limitedStderr{left: MaxStderr, over: make(chan struct{})}
	// Not CommandContext: killing systemd-run does not end the unit, so the
	// unit is stopped first and the process killed afterwards.
	cmd := exec.Command(c.SystemdRun, args...)
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdoutW, stderr
	cmd.WaitDelay = waitDelay
	err = cmd.Start()
	stdinR.Close() // the child has its own copies
	stdoutW.Close()
	if err != nil {
		stdout.Close()
		return notStarted(fmt.Errorf("start systemd-run: %w", err))
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	r := &run{eof: make(chan struct{})}
	var sent atomic.Bool
	type reply struct {
		ok  bool
		err error
	}
	answered := make(chan reply, 1)
	go func() {
		var a reply
		if a.err = ReadReady(stdout); a.err == nil {
			sent.Store(true)
			_, werr := stdin.Write(plan)
			if werr = errors.Join(werr, stdin.Close()); werr != nil {
				a.err = fmt.Errorf("send plan: %w", werr)
			} else {
				a.ok, a.err = answer(stdout)
			}
		}
		answered <- a
		// Discard the rest up to EOF, whatever happened.
		if _, err := io.Copy(io.Discard, stdout); err == nil {
			stdout.Close()
			close(r.eof)
		}
	}()

	var out Outcome
	var ok, gotExit bool
	for out.Err == nil && !(out.Answered && gotExit) {
		select {
		case a := <-answered:
			out.Answered, ok, out.Err = true, a.ok, a.err
		case out.Exit = <-exited:
			gotExit = true
		case <-stderr.over:
			out.Err = ErrOutput
		case <-ctx.Done():
			out.Err = ErrTimeout
		}
	}
	select {
	case <-stderr.over:
		out.Err = ErrOutput
	default:
	}
	// A worker without the whole plan changes nothing.
	stdin.Close()
	out.Sent = sent.Load()

	stopCtx, stopCancel := context.WithTimeout(context.Background(), c.InactiveLimit)
	defer stopCancel()
	if out.Err != nil || !ok || out.Exit != nil {
		stop(stopCtx, c)
	}
	if !gotExit {
		_ = cmd.Process.Kill() // it may have ended already
		select {
		case out.Exit = <-exited:
		case <-stopCtx.Done():
		}
	}
	if out.Inactive = awaitInactive(stopCtx, c, r); !out.Inactive {
		u.last = r
	}
	return out
}

// Open reports whether an earlier run is not proven inactive yet, or another
// operation runs.
func (u *Unit) Open() bool {
	if !u.mu.TryLock() {
		return true
	}
	defer u.mu.Unlock()
	return u.last != nil
}

// Settle stops the unit and reports whether it is proven inactive, for a run
// that could not prove it and for a start of the helper. After a restart there
// is no stdout left, so the state of the unit decides. It reports false while
// another operation runs.
func (u *Unit) Settle(c Config) bool {
	if !u.mu.TryLock() {
		return false
	}
	defer u.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), c.InactiveLimit)
	defer cancel()
	stop(ctx, c)
	if !awaitInactive(ctx, c, u.last) {
		if u.last == nil {
			eof := make(chan struct{})
			close(eof) // no stdout left, the state of the unit decides
			u.last = &run{eof: eof}
		}
		return false
	}
	u.last = nil
	return true
}

// awaitInactive waits until the stdout of r, if any, reached EOF and systemd
// calls the unit inactive, and stops a unit that shows up late.
func awaitInactive(ctx context.Context, c Config, r *run) bool {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		ended := r == nil
		if !ended {
			select {
			case <-r.eof:
				ended = true
			default:
			}
		}
		switch inactive := IsInactive(ctx, c); {
		case inactive && ended:
			return true
		case !inactive:
			stop(ctx, c)
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// stop asks systemd to stop the unit. Its exit code does not matter, 5 means
// "not loaded": only [IsInactive] decides.
func stop(ctx context.Context, c Config) {
	cmd := exec.CommandContext(ctx, c.Systemctl, "--no-ask-password", "stop", c.Name+".service")
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.WaitDelay = waitDelay
	_ = cmd.Run()
}

// IsInactive reports whether systemd says that the unit is inactive, failed or
// unknown (which shows as inactive). Every doubt is false.
func IsInactive(ctx context.Context, c Config) bool {
	cmd := exec.CommandContext(ctx, c.Systemctl, "--no-ask-password", "show", "-p", "ActiveState", c.Name+".service")
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.WaitDelay = waitDelay
	var stdout cappedBuffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return false
	}
	state := stdout.buf.String()
	return state == "ActiveState=inactive\n" || state == "ActiveState=failed\n"
}

// cappedBuffer keeps at most [maxShowOutput] bytes and fails beyond. The
// buffer is not embedded: its ReadFrom would get around the limit.
type cappedBuffer struct{ buf bytes.Buffer }

// Write implements [io.Writer].
func (b *cappedBuffer) Write(p []byte) (int, error) {
	if len(p) > maxShowOutput-b.buf.Len() {
		return 0, ErrOutput
	}
	return b.buf.Write(p)
}

// limitedStderr counts the error output, which is untrusted and therefore
// never kept or logged, and closes over once it exceeds left bytes.
type limitedStderr struct {
	left int
	over chan struct{}
}

// Write implements [io.Writer]. It keeps accepting, so the writer is not
// killed by a broken pipe before the unit is stopped.
func (s *limitedStderr) Write(p []byte) (int, error) {
	if s.left >= 0 {
		if s.left -= len(p); s.left < 0 {
			close(s.over)
		}
	}
	return len(p), nil
}
