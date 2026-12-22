package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

// The transient unit of the file worker (spec §5, §5.1).
const (
	fileUnitName = "dockpit-stackfile"
	// WorkerCommand is the subcommand of the helper that runs the file worker.
	WorkerCommand  = "stackfile-worker"
	runtimeMax     = 10 * time.Second
	stopTimeout    = 3 * time.Second
	runLimit       = 12 * time.Second
	inactiveLimit  = 5 * time.Second
	busyWait       = 5 * time.Second
	composeRunDir  = "/run/dockpit-compose"
	webStateDir    = "/var/lib/dockpit"
	helperStateDir = "/var/lib/dockpit-helper"
)

// fileRunner runs one plan as user; the service validates the answer. Tests run
// the worker in process.
type fileRunner interface {
	Run(ctx context.Context, user string, p filePlan) (fileAnswer, error)
}

// fileUnit runs the file worker as a transient unit of the admin. Its name is
// fixed, so there is one run at a time; others wait up to wait.
type fileUnit struct {
	helperSocket, dockerSocket string
	config                     unitrun.Config
	wait                       time.Duration
	// sem is held during a run and by the settling at start.
	sem   chan struct{}
	state unitrun.Unit
}

func newFileUnit(helperSocket, dockerSocket string) *fileUnit {
	return &fileUnit{
		helperSocket: helperSocket, dockerSocket: dockerSocket, wait: busyWait, sem: make(chan struct{}, 1),
		config: unitrun.Config{Name: fileUnitName, RunLimit: runLimit, InactiveLimit: inactiveLimit,
			SystemdRun: unitrun.SystemdRunPath, Systemctl: unitrun.SystemctlPath},
	}
}

// args returns the arguments of systemd-run for one run of the worker. Folder,
// file and stack name never appear in them; they go over stdin.
func (u *fileUnit) args(user, home, op string) ([]string, error) {
	// Both values go into unit properties, where "%" and ":" have a meaning.
	if user == "root" || !dockeredit.ValidSecretOwnerName(user) || !validHome(home) {
		return nil, errors.New("invalid account")
	}
	hidden, err := unitrun.Hidden(u.helperSocket, u.dockerSocket, home)
	if err != nil {
		return nil, err
	}
	writes := filePlan{Op: op}.writes()
	extra := []string(nil)
	// Keeping the group of a saved file needs fchown, which @privileged holds.
	if op == opWrite {
		extra = append(extra, "SystemCallFilter=fchown")
	}
	mount := "BindReadOnlyPaths=/home"
	if writes {
		mount = "BindPaths=" + home
	}
	return adminUnitArgs(u.config.Name, user, mount, hidden, extra,
		unitLimits{memory: "128M", runtime: runtimeMax}, WorkerCommand), nil
}

// unitLimits are the limits that differ between the workers.
type unitLimits struct {
	memory  string
	runtime time.Duration
}

// adminUnitArgs returns the arguments of systemd-run for a worker that runs as
// the admin: no capability, no socket family, no network, read-only but for
// the mount given (spec §5). extra follows the system call filter.
func adminUnitArgs(unit, user, mount string, hidden, extra []string, limits unitLimits, command string) []string {
	args := []string{"--no-ask-password", "--unit=" + unit, "--quiet", "--wait", "--collect", "--pipe"}
	property := func(p string) { args = append(args, "-p", p) }
	property("User=" + user)
	property("NoNewPrivileges=yes")
	property("CapabilityBoundingSet=")
	property("ProtectSystem=strict")
	property("ProtectHome=tmpfs")
	property(mount)
	property("PrivateTmp=yes")
	property("PrivateDevices=yes")
	property("PrivateNetwork=yes")
	// Empty: no socket family at all.
	property("RestrictAddressFamilies=")
	for _, p := range append(hidden, composeRunDir, webStateDir, helperStateDir, "/run/lock", "/dev/mqueue") {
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
	for _, p := range extra {
		property(p)
	}
	property("SystemCallErrorNumber=EPERM")
	property("UMask=0077")
	property("TasksMax=64")
	property("MemoryMax=" + limits.memory)
	property(fmt.Sprintf("RuntimeMaxSec=%d", int(limits.runtime.Seconds())))
	property(fmt.Sprintf("TimeoutStopSec=%d", int(stopTimeout.Seconds())))
	return append(args, "--", unitrun.WorkerPath, command)
}

// start stops a unit an earlier helper may have left, in the background; runs
// wait for it.
func (u *fileUnit) start(done func()) {
	u.sem <- struct{}{}
	go func() {
		defer done()
		defer func() { <-u.sem }()
		u.state.Settle(u.config)
	}()
}

var errRun = errors.New("file worker run failed")

// Run implements [fileRunner].
func (u *fileUnit) Run(ctx context.Context, user string, p filePlan) (fileAnswer, error) {
	var none fileAnswer
	busy := &Error{Code: CodeBusy, RetryAfter: 2}
	wait := time.NewTimer(u.wait)
	defer wait.Stop()
	select {
	case u.sem <- struct{}{}:
		defer func() { <-u.sem }()
	case <-wait.C:
		return none, busy
	case <-ctx.Done():
		return none, busy
	}
	if u.state.Open() && !u.state.Settle(u.config) {
		return none, busy
	}
	args, err := u.args(user, p.Home, p.Op)
	if err != nil {
		return none, fail(CodeInternal, "", err)
	}
	plan, err := encodeJSON(p)
	if err != nil || len(plan) > maxPlan {
		return none, fail(CodeInternal, "", errors.New("plan too large"))
	}
	var got fileAnswer
	out := u.state.Run(ctx, u.config, args, plan, func(stdout io.Reader) (bool, error) {
		data, err := io.ReadAll(io.LimitReader(stdout, maxAnswer+1))
		if err != nil {
			return false, errRun
		}
		// Exactly one line.
		if len(data) > maxAnswer || bytes.IndexByte(data, '\n') != len(data)-1 ||
			dockeredit.DecodeStrict(bytes.NewReader(data), maxAnswer, &got) != nil {
			return false, unitrun.ErrProtocol
		}
		return got.Code == answerOK, nil
	})
	if errors.Is(out.Err, unitrun.ErrBusy) {
		return none, busy
	}
	if out.Err != nil {
		return none, &Error{Code: CodeInternal, Unknown: p.writes() && out.Sent,
			Err: errors.Join(out.Err, out.Exit)}
	}
	return got, nil
}
