package compose

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

// The transient unit of the config worker (spec §5.2).
const (
	configUnitName = "dockpit-stackconfig"
	// ConfigWorkerCommand is the subcommand of the helper that runs the config
	// worker.
	ConfigWorkerCommand = "stackconfig-worker"
	configRuntimeMax    = 30 * time.Second
	configRunLimit      = 33 * time.Second
	// configBusyWait is how long a second check waits for the unit.
	configBusyWait = 35 * time.Second
)

// configRunner runs one plan as user; the service validates the answer.
type configRunner interface {
	Run(ctx context.Context, user string, p ConfigPlan) (ConfigAnswer, error)
}

// configUnit runs the config worker as a transient unit of the acting admin.
// Its name is fixed, so there is one run at a time.
type configUnit struct {
	helperSocket, dockerSocket string
	config                     unitrun.Config
	wait                       time.Duration
	sem                        chan struct{}
	state                      unitrun.Unit
}

func newConfigUnit(helperSocket, dockerSocket string) *configUnit {
	return &configUnit{
		helperSocket: helperSocket, dockerSocket: dockerSocket, wait: configBusyWait, sem: make(chan struct{}, 1),
		config: unitrun.Config{Name: configUnitName, RunLimit: configRunLimit, InactiveLimit: inactiveLimit,
			SystemdRun: unitrun.SystemdRunPath, Systemctl: unitrun.SystemctlPath},
	}
}

// args returns the arguments of systemd-run. Stack, folder, profiles and file
// name never appear in them; they go over stdin.
func (u *configUnit) args(user, home string) ([]string, error) {
	if user == "root" || !dockeredit.ValidSecretOwnerName(user) || !validHome(home) {
		return nil, errors.New("invalid account")
	}
	hidden, err := unitrun.Hidden(u.helperSocket, u.dockerSocket, home)
	if err != nil {
		return nil, err
	}
	return adminUnitArgs(u.config.Name, user, "BindReadOnlyPaths=/home", hidden, nil,
		unitLimits{memory: "512M", runtime: configRuntimeMax}, ConfigWorkerCommand), nil
}

// start stops a unit an earlier helper may have left, in the background.
func (u *configUnit) start(done func()) {
	u.sem <- struct{}{}
	go func() {
		defer done()
		defer func() { <-u.sem }()
		u.state.Settle(u.config)
	}()
}

// Run implements [configRunner]. The home in the plan is the one of the owner;
// the unit binds /home read-only as a whole.
func (u *configUnit) Run(ctx context.Context, user string, p ConfigPlan) (ConfigAnswer, error) {
	var none ConfigAnswer
	busy := &Error{Code: CodeBusy, RetryAfter: 5}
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
	args, err := u.args(user, p.Home)
	if err != nil {
		return none, fail(CodeInternal, "", err)
	}
	plan, err := encodeJSON(p)
	if err != nil || len(plan) > MaxConfigPlan {
		return none, fail(CodeInternal, "", errors.New("plan too large"))
	}
	var got ConfigAnswer
	out := u.state.Run(ctx, u.config, args, plan, func(stdout io.Reader) (bool, error) {
		data, err := io.ReadAll(io.LimitReader(stdout, MaxConfigAnswer+1))
		if err != nil {
			return false, errRun
		}
		// Exactly one line.
		if len(data) > MaxConfigAnswer || bytes.IndexByte(data, '\n') != len(data)-1 ||
			dockeredit.DecodeStrict(bytes.NewReader(data), MaxConfigAnswer, &got) != nil {
			return false, unitrun.ErrProtocol
		}
		return got.Code == ConfigOK, nil
	})
	if errors.Is(out.Err, unitrun.ErrBusy) {
		return none, busy
	}
	if out.Err != nil {
		// The error of the run never holds output of Compose.
		return none, fail(CodeInternal, "", errors.Join(out.Err, out.Exit))
	}
	return got, nil
}
