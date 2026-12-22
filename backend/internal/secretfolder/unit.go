package secretfolder

// The folder worker runs as a transient unit of the admin (spec §7.2). This
// file builds its one fixed command line, starts it, talks the worker protocol
// with it and proves that it ended (§7.6). Nothing here is a general way to run
// programs: the only variables are the checked admin name, the two configured
// socket paths and the plan, which goes over stdin.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

const (
	systemdRunPath = unitrun.SystemdRunPath
	systemctlPath  = unitrun.SystemctlPath
	// workerPath is the packaged helper, whatever binary runs this code.
	workerPath = unitrun.WorkerPath
	// unitName is fixed, so systemd refuses a second run.
	unitName = "dockpit-folder"
	// dirUnitName is the unit that creates the bind folders of a stack.
	dirUnitName = "dockpit-stackdir"

	defaultHelperSocket = unitrun.DefaultHelperSocket
	defaultDockerSocket = unitrun.DefaultDockerSocket
	// sdBootedDir and systemBus are those of [unitrun.DefaultHost].
	sdBootedDir = "/run/systemd/system"
	systemBus   = "/run/dbus/system_bus_socket"
	// maxUnitStderr is how much a unit may write to stderr (SF-16).
	maxUnitStderr = unitrun.MaxStderr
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
)

var (
	// errChangesUnavailable: create and fix cannot run on this host.
	errChangesUnavailable = errors.New("folder changes unavailable")
	// The errors of a run, see [unitrun].
	errUnitBusy    = unitrun.ErrBusy
	errUnitTimeout = unitrun.ErrTimeout
	errUnitOutput  = unitrun.ErrOutput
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

	// state is the run that is not proven inactive yet, if any.
	state unitrun.Unit
}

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

// config is the unit of u for [unitrun].
func (u *unitControl) config() unitrun.Config {
	return unitrun.Config{
		Name: u.name, RunLimit: u.runLimit, InactiveLimit: u.inactiveLimit,
		SystemdRun: u.systemdRun, Systemctl: u.systemctl,
	}
}

// inaccessible returns the paths the unit of user must not reach, or an error
// if a configured socket path is not on the positive list (spec §5).
func (u *unitControl) inaccessible(user string) ([]string, error) {
	return unitrun.Hidden(u.helperSocket, u.dockerSocket, homeOf(user))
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
	off := func(err error) error { return fmt.Errorf("%w: %w", errChangesUnavailable, err) }
	if _, err := u.args(user); err != nil {
		return off(err)
	}
	host := unitrun.Host{SystemdRun: u.systemdRun, Systemctl: u.systemctl, SdBootedDir: u.sdBootedDir, BusSocket: u.busSocket}
	if err := unitrun.HostReady(ctx, host); err != nil {
		return off(err)
	}
	return nil
}

// run runs the worker once with p and returns when the unit is proven inactive
// or the limit for that proof is over. ctx bounds "ready", result and the end
// of systemd-run, together with runLimit; stopping has a limit of its own.
func (u *unitControl) run(ctx context.Context, p unitPlan) unitOutcome {
	args, plan, err := u.prepare(p)
	if err != nil {
		if u.state.Open() {
			return unitOutcome{err: errUnitBusy}
		}
		// Nothing was started, so there is nothing to wait for.
		return unitOutcome{inactive: true, err: err}
	}
	var result string
	out := u.state.Run(ctx, u.config(), args, plan, func(stdout io.Reader) (bool, error) {
		var err error
		result, err = readResult(stdout)
		return result == resultOK, err
	})
	o := unitOutcome{sent: out.Sent, inactive: out.Inactive, err: out.Err, exit: out.Exit}
	if out.Answered {
		o.result = result
	}
	return o
}

// prepare checks p and returns the command line and the bytes of its run.
func (u *unitControl) prepare(p unitPlan) (args []string, plan []byte, err error) {
	if err := p.validate(); err != nil {
		return nil, nil, err
	}
	if plan, err = json.Marshal(p); err != nil {
		return nil, nil, fmt.Errorf("encode plan: %w", err)
	}
	if len(plan) > maxPlanBytes {
		return nil, nil, errors.New("plan too large")
	}
	args, err = u.args(p.account())
	return args, plan, err
}

// open reports whether an earlier run is not proven inactive yet, or another
// operation runs.
func (u *unitControl) open() bool { return u.state.Open() }

// settle stops the unit and reports whether it is proven inactive.
func (u *unitControl) settle() bool { return u.state.Settle(u.config()) }

// isInactive reports whether systemd says that the unit is inactive.
func (u *unitControl) isInactive(ctx context.Context) bool {
	return unitrun.IsInactive(ctx, u.config())
}
