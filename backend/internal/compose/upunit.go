package compose

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

// The transient unit of the up worker (spec §5.3, §22.1).
const (
	upRuntimeMax  = 30 * time.Minute
	upStopTimeout = 30 * time.Second
	upRunLimit    = upRuntimeMax + 30*time.Second
	// upInactiveLimit covers TimeoutStopSec and stays below the stop time of
	// the helper unit.
	upInactiveLimit = upStopTimeout + 5*time.Second
	// maxFrame bounds one line of the worker: a raw line, escaped.
	maxFrame = 64 << 10
)

// upRun is one run of the unit.
type upRun struct {
	plan upPlan
	// gid is the group of the Docker socket, envFile the source of the env
	// credential, authFile that of the registry logins, "" without any.
	gid      uint32
	envFile  string
	authFile string
}

// upResult is what a run left behind.
type upResult struct {
	// ended reports that the worker wrote its end; only then do exit and code
	// mean anything.
	ended bool
	exit  int
	code  string
	// inactive reports that the unit is proven inactive.
	inactive bool
	// notStarted reports that the worker provably never got the plan, so
	// Compose did not run.
	notStarted bool
	err        error
}

// upRunner runs one up; emit gets every line of output and may be called until
// the unit ended. Tests replace it.
type upRunner interface {
	Run(ctx context.Context, r upRun, emit func(line string, cut bool)) upResult
	Settle() bool
}

// upUnit runs the up worker as a transient unit with a dynamic user. There is
// no other way to run up: not as root and not as a child of the helper.
type upUnit struct {
	config unitrun.Config
	state  unitrun.Unit
}

func newUpUnit() *upUnit {
	return &upUnit{config: unitrun.Config{Name: upUnitName, RunLimit: upRunLimit, InactiveLimit: upInactiveLimit,
		SystemdRun: unitrun.SystemdRunPath, Systemctl: unitrun.SystemctlPath}}
}

// args returns the arguments of systemd-run. Stack, folder and profiles never
// appear in them; they go over stdin.
func (u *upUnit) args(r upRun) ([]string, error) {
	// The values go into unit properties, where "%" and ":" have a meaning.
	if r.gid == 0 || !reSocket.MatchString(r.plan.Socket) || !reSocket.MatchString(r.envFile) ||
		path.Clean(r.envFile) != r.envFile || path.Clean(r.plan.Socket) != r.plan.Socket ||
		r.plan.Auth != (r.authFile != "") ||
		r.authFile != "" && (!reSocket.MatchString(r.authFile) || path.Clean(r.authFile) != r.authFile) {
		return nil, errors.New("invalid unit values")
	}
	args := []string{"--no-ask-password", "--unit=" + u.config.Name, "--quiet", "--wait", "--collect", "--pipe"}
	property := func(p string) { args = append(args, "-p", p) }
	property("DynamicUser=yes")
	property("SupplementaryGroups=" + strconv.FormatUint(uint64(r.gid), 10))
	property("LoadCredential=env:" + r.envFile)
	if r.authFile != "" {
		property("LoadCredential=" + upAuthName + ":" + r.authFile)
	}
	// A core dump would hold the values and logins of the run (S-8).
	property("LimitCORE=0")
	property("NoNewPrivileges=yes")
	property("CapabilityBoundingSet=")
	property("ProtectSystem=strict")
	property("ProtectHome=yes")
	property("TemporaryFileSystem=/run:ro")
	property("BindPaths=" + r.plan.Socket)
	property("InaccessiblePaths=-" + webStateDir)
	property("InaccessiblePaths=-" + helperStateDir)
	property("PrivateTmp=yes")
	property("PrivateDevices=yes")
	property("PrivateNetwork=yes")
	property("RestrictAddressFamilies=AF_UNIX")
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
	property("TasksMax=64")
	property("MemoryMax=1G")
	property("RuntimeMaxSec=" + strconv.Itoa(int(upRuntimeMax.Seconds())))
	property("TimeoutStopSec=" + strconv.Itoa(int(upStopTimeout.Seconds())))
	return append(args, "--", unitrun.WorkerPath, UpWorkerCommand), nil
}

// Settle implements [upRunner].
func (u *upUnit) Settle() bool { return u.state.Settle(u.config) }

// Run implements [upRunner].
func (u *upUnit) Run(ctx context.Context, r upRun, emit func(line string, cut bool)) upResult {
	if u.state.Open() && !u.state.Settle(u.config) {
		return upResult{notStarted: true, err: unitrun.ErrBusy}
	}
	args, err := u.args(r)
	if err != nil {
		return upResult{inactive: true, notStarted: true, err: err}
	}
	plan, err := encodeJSON(r.plan)
	if err != nil || len(plan) > maxUpPlan {
		return upResult{inactive: true, notStarted: true, err: errors.New("plan too large")}
	}
	// The reader may outlive Run.
	var mu sync.Mutex
	var end upFrame
	out := u.state.Run(ctx, u.config, args, plan, func(stdout io.Reader) (bool, error) {
		last, err := readFrames(stdout, emit)
		mu.Lock()
		defer mu.Unlock()
		end = last
		return err == nil && last.End && last.Code == "" && last.Exit == 0, err
	})
	mu.Lock()
	defer mu.Unlock()
	res := upResult{inactive: out.Inactive, notStarted: out.Inactive && !out.Sent, err: out.Err}
	if end.End {
		res.ended, res.exit, res.code = true, end.Exit, end.Code
	}
	return res
}

// readFrames passes the lines of the worker to emit and returns the end frame.
func readFrames(r io.Reader, emit func(string, bool)) (upFrame, error) {
	br := bufio.NewReaderSize(r, maxFrame)
	for {
		data, err := br.ReadSlice('\n')
		if err != nil {
			// Also a frame longer than the buffer.
			return upFrame{}, unitrun.ErrProtocol
		}
		var f upFrame
		if dockeredit.DecodeStrict(bytes.NewReader(data), maxFrame, &f) != nil {
			return upFrame{}, unitrun.ErrProtocol
		}
		if f.End {
			if f.Code != "" && f.Code != upSandbox && f.Code != upFailed {
				return upFrame{}, unitrun.ErrProtocol
			}
			return f, nil
		}
		emit(f.Line, f.Cut)
	}
}
