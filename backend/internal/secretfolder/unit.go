package secretfolder

// The folder worker runs as a transient unit of the admin (spec §7.2). This
// file builds its one fixed command line, starts it, talks the worker protocol
// with it and proves that it ended (§7.6). Nothing here is a general way to run
// programs: the only variables are the checked admin name, the two configured
// socket paths and the plan, which goes over stdin.

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const (
	systemdRunPath = "/usr/bin/systemd-run"
	systemctlPath  = "/usr/bin/systemctl"
	// workerPath is the packaged helper, whatever binary runs this code.
	workerPath = "/usr/bin/dockpit-helper"
	// unitName is fixed, so systemd refuses a second run.
	unitName = "dockpit-folder"
	// dirUnitName is the unit that creates the bind folders of a stack.
	dirUnitName = "dockpit-stackdir"
	// sdBootedDir exists only if systemd is PID 1 (sd_booted(3)).
	sdBootedDir = "/run/systemd/system"
	systemBus   = "/run/dbus/system_bus_socket"

	defaultHelperSocket = "/run/dockpit/helper.sock"
	defaultDockerSocket = "/run/docker.sock"
)

// Time limits of spec §7.6.
const (
	unitRuntimeMax  = 10 * time.Second // RuntimeMaxSec of the unit
	unitStopTimeout = 3 * time.Second  // TimeoutStopSec of the unit
	// runLimit bounds "ready", result and end of systemd-run together.
	runLimit = 12 * time.Second
	// inactiveLimit bounds stop, the state of the unit and the EOF together.
	inactiveLimit = 5 * time.Second
	// The budgets of one apply: the orchestration puts them on its contexts.
	// The rollback has a limit of its own, apart from the request.
	forwardLimit  = 28 * time.Second
	rollbackLimit = runLimit + inactiveLimit
	applyLimit    = forwardLimit + rollbackLimit

	waitDelay    = time.Second
	busTimeout   = time.Second
	pollInterval = 50 * time.Millisecond
)

// Output limits: stdout holds the two protocol lines, checked by [readReady]
// and [readResult].
const (
	maxUnitStderr = 4 << 10
	maxShowOutput = 256
)

var reSocketPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

var (
	// errChangesUnavailable: create and fix cannot run on this host.
	errChangesUnavailable = errors.New("folder changes unavailable")
	// errUnitBusy: a run is going on, or an earlier one is not proven inactive.
	errUnitBusy = errors.New("folder unit busy")
	// errUnitTimeout: the run or the request ended before the result.
	errUnitTimeout = errors.New("folder unit: time limit or request ended")
	errUnitOutput  = errors.New("folder unit: too much output")
)

// unitControl starts and stops the folder unit. It is safe for concurrent use;
// only one operation runs at a time, the others fail at once.
type unitControl struct {
	// name is the unit, command the worker subcommand it runs.
	name, command string
	// helperSocket and dockerSocket come from the configuration of the helper,
	// never from a request.
	helperSocket, dockerSocket string

	// The host; tests replace them.
	systemdRun, systemctl   string
	sdBootedDir, busSocket  string
	runLimit, inactiveLimit time.Duration

	mu sync.Mutex
	// last is the run that is not proven inactive yet, or nil.
	last *unitRun
}

// unitRun is what stays of a run: eof is closed once its stdout reached EOF.
// The reader of the stdout owns the pipe and lives until then, at the latest
// until the helper ends.
type unitRun struct{ eof chan struct{} }

// unitPlan is what a worker gets on stdin, as the account it runs as.
type unitPlan interface {
	validate() error
	account() string
}

// unitOutcome is what a run left behind.
type unitOutcome struct {
	// result is the result line of the worker ([resultOK] and so on), or ""
	// without a valid one. It is only a hint for the cause (spec §7.4).
	result string
	// sent reports that the plan, or a part of it, may have reached the worker.
	sent bool
	// inactive reports that the unit is proven inactive (spec §7.6). Without
	// it nothing may follow: no check, rollback or release of the pending file.
	inactive bool
	// err is why the run was broken off or did not happen.
	err error
	// exit is the error of systemd-run; 1 is normal for "changed" and "failed".
	exit error
}

func newUnitControl(helperSocket, dockerSocket string) *unitControl {
	return &unitControl{
		name: unitName, command: "folder-worker",
		helperSocket: helperSocket, dockerSocket: dockerSocket,
		systemdRun: systemdRunPath, systemctl: systemctlPath,
		sdBootedDir: sdBootedDir, busSocket: systemBus,
		runLimit: runLimit, inactiveLimit: inactiveLimit,
	}
}

// inaccessible returns the paths the unit of user must not reach, or an error
// if a configured socket path is not on the positive list (spec §5).
func (u *unitControl) inaccessible(user string) ([]string, error) {
	for _, p := range []string{u.helperSocket, u.dockerSocket} {
		if !reSocketPath.MatchString(p) || path.Clean(p) != p {
			return nil, errors.New("socket path not allowed")
		}
	}
	defaultDir, helperDir := path.Dir(defaultHelperSocket), path.Dir(u.helperSocket)
	paths := []string{defaultDockerSocket, defaultDir}
	if u.dockerSocket != defaultDockerSocket {
		paths = append(paths, u.dockerSocket)
	}
	if u.helperSocket != defaultHelperSocket {
		paths = append(paths, u.helperSocket)
		if helperDir != defaultDir {
			paths = append(paths, helperDir)
		}
	}
	// Hiding one of these, or a directory above it, would hide the home or the
	// worker itself.
	for _, p := range append(slices.Clone(paths), helperDir) {
		for _, keep := range []string{homeOf(user), "/usr"} {
			if p == "/" || p == keep || strings.HasPrefix(keep, p+"/") {
				return nil, errors.New("socket directory not allowed")
			}
		}
	}
	return paths, nil
}

// args returns the arguments of systemd-run for the worker of user (spec
// §7.2). user is the name checked by SF-9.
func (u *unitControl) args(user string) ([]string, error) {
	// The name goes into unit properties, where "%" and ":" have a meaning,
	// and User=root would run the worker as root.
	if user == "root" || !dockeredit.ValidSecretOwnerName(user) {
		return nil, errors.New("invalid user")
	}
	hidden, err := u.inaccessible(user)
	if err != nil {
		return nil, err
	}
	args := []string{"--no-ask-password", "--unit=" + u.name, "--quiet", "--wait", "--collect", "--pipe"}
	property := func(p string) { args = append(args, "-p", p) }
	property("User=" + user)
	property("NoNewPrivileges=yes")
	property("CapabilityBoundingSet=")
	property("ProtectSystem=strict")
	property("ProtectHome=tmpfs")
	property("BindPaths=" + homeOf(user))
	property("PrivateTmp=yes")
	property("PrivateDevices=yes")
	property("PrivateNetwork=yes")
	// Empty: no socket family at all. systemd-run -p rejects "none".
	property("RestrictAddressFamilies=")
	for _, p := range hidden {
		property("InaccessiblePaths=-" + p)
	}
	property("ProtectProc=invisible")
	property("ProtectKernelTunables=yes")
	property("ProtectKernelModules=yes")
	property("ProtectKernelLogs=yes")
	property("ProtectControlGroups=yes")
	property("ProtectClock=yes")
	property("ProtectHostname=yes")
	property("RestrictNamespaces=yes")
	property("RestrictRealtime=yes")
	property("LockPersonality=yes")
	property("MemoryDenyWriteExecute=yes")
	property("SystemCallArchitectures=native")
	property("SystemCallFilter=@system-service")
	property("SystemCallFilter=~@privileged @resources @aio")
	property("SystemCallErrorNumber=EPERM")
	property("UMask=0077")
	property("TasksMax=32")
	property("MemoryMax=128M")
	property(fmt.Sprintf("RuntimeMaxSec=%d", int(unitRuntimeMax.Seconds())))
	property(fmt.Sprintf("TimeoutStopSec=%d", int(unitStopTimeout.Seconds())))
	// No RestrictSUIDSGID=: its filter refuses openat2, which SF-14 needs.
	return append(args, "--", workerPath, u.command), nil
}

// unavailable returns why changes for user cannot run on this host, wrapped in
// [errChangesUnavailable], or nil (spec §5).
func (u *unitControl) unavailable(ctx context.Context, user string, j *journal) error {
	if err := u.hostReady(ctx, user); err != nil {
		return err
	}
	if err := errors.Join(j.pendingErr, j.interruptedErr); err != nil {
		return fmt.Errorf("%w: %w", errChangesUnavailable, err)
	}
	return nil
}

// hostReady is the part of the check that concerns the host only.
func (u *unitControl) hostReady(ctx context.Context, user string) error {
	off := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{errChangesUnavailable}, a...)...)
	}
	if _, err := u.args(user); err != nil {
		return off("%w", err)
	}
	if info, err := os.Lstat(u.sdBootedDir); err != nil || !info.IsDir() {
		return off("systemd is not PID 1")
	}
	for _, p := range []string{u.systemdRun, u.systemctl} {
		if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return off("%s is missing", p)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, busTimeout)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", u.busSocket)
	if err != nil {
		return off("system bus: %w", err)
	}
	conn.Close() // nothing was sent
	return nil
}

// run runs the worker once with p and returns when the unit is proven inactive
// or the limit for that proof is over. ctx bounds "ready", result and the end
// of systemd-run, together with runLimit; stopping has a limit of its own.
func (u *unitControl) run(ctx context.Context, p unitPlan) unitOutcome {
	if !u.mu.TryLock() {
		return unitOutcome{err: errUnitBusy}
	}
	defer u.mu.Unlock()
	if u.last != nil {
		return unitOutcome{err: errUnitBusy}
	}
	// Nothing was started yet, so there is nothing to wait for.
	notStarted := func(err error) unitOutcome { return unitOutcome{inactive: true, err: err} }
	if err := p.validate(); err != nil {
		return notStarted(err)
	}
	plan, err := json.Marshal(p)
	if err != nil {
		return notStarted(fmt.Errorf("encode plan: %w", err))
	}
	if len(plan) > maxPlanBytes {
		return notStarted(errors.New("plan too large"))
	}
	args, err := u.args(p.account())
	if err != nil {
		return notStarted(err)
	}
	ctx, cancel := context.WithTimeout(ctx, u.runLimit)
	defer cancel()
	if ctx.Err() != nil {
		return notStarted(errUnitTimeout)
	}

	// Own pipes: exec must not close stdout after WaitDelay, only a real EOF
	// counts (spec §7.6).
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
	stderr := &limitedStderr{left: maxUnitStderr, over: make(chan struct{})}
	// Not CommandContext: killing systemd-run does not end the unit, so the
	// unit is stopped first and the process killed afterwards.
	cmd := exec.Command(u.systemdRun, args...)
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

	r := &unitRun{eof: make(chan struct{})}
	var sent atomic.Bool
	type answer struct {
		result string
		err    error
	}
	answered := make(chan answer, 1)
	go func() {
		var a answer
		if a.err = readReady(stdout); a.err == nil {
			sent.Store(true)
			_, werr := stdin.Write(plan)
			if werr = errors.Join(werr, stdin.Close()); werr != nil {
				a.err = fmt.Errorf("send plan: %w", werr)
			} else {
				a.result, a.err = readResult(stdout)
			}
		}
		answered <- a
		// Discard the rest up to EOF, whatever happened.
		if _, err := io.Copy(io.Discard, stdout); err == nil {
			stdout.Close()
			close(r.eof)
		}
	}()

	var out unitOutcome
	var gotAnswer, gotExit bool
	for out.err == nil && !(gotAnswer && gotExit) {
		select {
		case a := <-answered:
			gotAnswer, out.result, out.err = true, a.result, a.err
		case out.exit = <-exited:
			gotExit = true
		case <-stderr.over:
			out.err = errUnitOutput
		case <-ctx.Done():
			out.err = errUnitTimeout
		}
	}
	select {
	case <-stderr.over:
		out.err = errUnitOutput
	default:
	}
	// A worker without the whole plan changes nothing.
	stdin.Close()
	out.sent = sent.Load()

	stopCtx, stopCancel := context.WithTimeout(context.Background(), u.inactiveLimit)
	defer stopCancel()
	if out.err != nil || out.result != resultOK || out.exit != nil {
		u.stop(stopCtx)
	}
	if !gotExit {
		_ = cmd.Process.Kill() // it may have ended already
		select {
		case out.exit = <-exited:
		case <-stopCtx.Done():
		}
	}
	if out.inactive = u.awaitInactive(stopCtx, r); !out.inactive {
		u.last = r
	}
	return out
}

// open reports whether an earlier run is not proven inactive yet, or another
// operation runs.
func (u *unitControl) open() bool {
	if !u.mu.TryLock() {
		return true
	}
	defer u.mu.Unlock()
	return u.last != nil
}

// settle stops the unit and reports whether it is proven inactive, for a run
// that could not prove it and for a start of the helper with a pending file.
// After a restart there is no stdout left, so the state of the unit decides.
// It reports false while another operation runs.
func (u *unitControl) settle() bool {
	if !u.mu.TryLock() {
		return false
	}
	defer u.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), u.inactiveLimit)
	defer cancel()
	u.stop(ctx)
	if !u.awaitInactive(ctx, u.last) {
		if u.last == nil {
			eof := make(chan struct{})
			close(eof) // no stdout left, the state of the unit decides
			u.last = &unitRun{eof: eof}
		}
		return false
	}
	u.last = nil
	return true
}

// awaitInactive waits until the stdout of r, if any, reached EOF and systemd
// calls the unit inactive, and stops a unit that shows up late.
func (u *unitControl) awaitInactive(ctx context.Context, r *unitRun) bool {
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
		switch inactive := u.isInactive(ctx); {
		case inactive && ended:
			return true
		case !inactive:
			u.stop(ctx)
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// stop asks systemd to stop the unit. Its exit code does not matter, 5 means
// "not loaded": only [unitControl.isInactive] decides.
func (u *unitControl) stop(ctx context.Context) {
	cmd := exec.CommandContext(ctx, u.systemctl, "--no-ask-password", "stop", u.name+".service")
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.WaitDelay = waitDelay
	_ = cmd.Run()
}

// isInactive reports whether systemd says that the unit is inactive, failed
// or unknown (which shows as inactive). Every doubt is false.
func (u *unitControl) isInactive(ctx context.Context) bool {
	cmd := exec.CommandContext(ctx, u.systemctl, "--no-ask-password", "show", "-p", "ActiveState", u.name+".service")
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
		return 0, errUnitOutput
	}
	return b.buf.Write(p)
}

// limitedStderr counts the error output, which is untrusted and therefore
// never kept or logged (SF-16), and closes over once it exceeds left bytes.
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
