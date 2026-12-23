package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

// The up worker runs "docker-compose up" with the checked model inside
// dockpit-compose-up.service (spec §5.3). It runs as a dynamic user whose only
// reach is the Docker socket.

const (
	// UpWorkerCommand is the subcommand of the helper that runs the up worker.
	UpWorkerCommand = "compose-up-worker"
	upUnitName      = "dockpit-compose-up"
	// upCredential is where systemd puts the env file of the unit.
	upCredentials = "/run/credentials/" + upUnitName + ".service"
	upCredential  = upCredentials + "/env"
	// upAuthName is the credential with the registry logins; Compose finds it
	// with DOCKER_CONFIG set to the folder of the credentials.
	upAuthName = "config.json"

	// maxUpPlan bounds the plan: the model in base64 and a few names.
	maxUpPlan = MaxModel/3*4 + 64<<10
	// PullNever is used when the deployed state is brought back.
	PullNever = "never"
)

// Codes of the last frame of the up worker.
const (
	upSandbox = "sandbox_incomplete"
	upFailed  = "failed"
)

// upPlan is what the up worker gets on stdin.
type upPlan struct {
	Name          string   `json:"name"`
	Dir           string   `json:"dir"`
	Profiles      []string `json:"profiles"`
	Pull          string   `json:"pull"`
	ForceRecreate bool     `json:"forceRecreate"`
	// Socket is the resolved Docker socket bound into the unit, HelperSocket
	// the one that must not be there.
	Socket       string `json:"socket"`
	HelperSocket string `json:"helperSocket"`
	Model        []byte `json:"model"`
	// Auth reports that the unit has the credential with registry logins.
	Auth bool `json:"auth,omitempty"`
	// Services and Stopped limit a service update: the first are brought up,
	// the second get a new container that is not started. Both empty means the
	// whole stack.
	Services []string `json:"services,omitempty"`
	Stopped  []string `json:"stopped,omitempty"`
}

// validServices reports whether a plan names its services correctly.
func (p upPlan) validServices() bool {
	all := slices.Concat(p.Services, p.Stopped)
	if len(all) == 0 {
		return true
	}
	slices.Sort(all)
	return p.Pull == PullAlways && len(all) <= maxSelection && len(slices.Compact(slices.Clone(all))) == len(all) &&
		!slices.ContainsFunc(all, func(s string) bool { return !ValidService(s) })
}

func (p upPlan) validate() error {
	switch {
	case !ValidName(p.Name) || dirBelow("/home", p.Dir) != "":
		return errors.New("plan: invalid stack")
	case !validProfiles(p.Profiles):
		return errors.New("plan: invalid profile")
	case p.Pull != PullMissing && p.Pull != PullAlways && p.Pull != PullNever:
		return errors.New("plan: invalid pull")
	case !p.validServices():
		return errors.New("plan: invalid services")
	case !reSocket.MatchString(p.Socket) || path.Clean(p.Socket) != p.Socket ||
		!reSocket.MatchString(p.HelperSocket) || path.Clean(p.HelperSocket) != p.HelperSocket:
		return errors.New("plan: invalid socket")
	case len(p.Model) == 0 || len(p.Model) > MaxModel || !json.Valid(p.Model):
		return errors.New("plan: invalid model")
	}
	return nil
}

// upFrame is one line of the worker: a line of output, or the end.
type upFrame struct {
	Line string `json:"line,omitempty"`
	// Cut reports that the line was longer.
	Cut  bool   `json:"cut,omitempty"`
	End  bool   `json:"end,omitempty"`
	Exit int    `json:"exit,omitempty"`
	Code string `json:"code,omitempty"`
}

// upCommands are the runs of docker-compose for p: one for the whole stack. A
// service update starts its running services and only creates its stopped
// ones; --no-start would stop a running one.
func upCommands(p upPlan) [][]string {
	if len(p.Services) == 0 && len(p.Stopped) == 0 {
		return [][]string{upArgs(p)}
	}
	var out [][]string
	for _, run := range []struct {
		mode     string
		services []string
	}{{"-d", p.Services}, {"--no-start", p.Stopped}} {
		if len(run.services) == 0 {
			continue
		}
		args := append(composeArgs(p), "up", run.mode, "--no-build", "--no-deps", "--pull", p.Pull)
		if p.ForceRecreate {
			args = append(args, "--force-recreate")
		}
		out = append(out, append(append(args, "--"), run.services...))
	}
	return out
}

// composeArgs are the arguments before the command.
func composeArgs(p upPlan) []string {
	args := []string{"--ansi", "never", "--progress", "plain", "-p", p.Name, "--project-directory", p.Dir,
		"--env-file", upCredential}
	for _, profile := range p.Profiles {
		args = append(args, "--profile", profile)
	}
	return append(args, "-f", "-")
}

// upArgs are the arguments of docker-compose for the whole stack. Nothing that
// removes or renews (SC-8) is ever among them.
func upArgs(p upPlan) []string {
	args := append(composeArgs(p), "up", "-d", "--no-build", "--pull", p.Pull)
	if p.ForceRecreate {
		args = append(args, "--force-recreate")
	}
	return args
}

// upEnvironment is the whole environment of Compose.
func upEnvironment(socket, dockerConfig string) []string {
	return []string{
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG=C.UTF-8",
		"HOME=",
		"DOCKER_CONFIG=" + dockerConfig,
		"DOCKER_HOST=unix://" + socket,
		"COMPOSE_EXPERIMENTAL_GIT_REMOTE=0",
		"COMPOSE_EXPERIMENTAL_OCI_REMOTE=0",
		"COMPOSE_ANSI=never",
		"COMPOSE_MENU=false",
		"COMPOSE_REMOVE_ORPHANS=0",
	}
}

// sandboxView is what the self check of the unit looks at.
type sandboxView struct {
	euid     int
	lstat    func(string) (fs.FileInfo, error)
	readFile func(string) ([]byte, error)
	readDir  func(string) ([]os.DirEntry, error)
}

// check requires every property of SC-20; systemd may leave sandboxing out
// without a word.
func (v sandboxView) check(helperSocket string) error {
	if v.euid == 0 {
		return errors.New("running as root")
	}
	hidden := []string{"/run/dbus/system_bus_socket", "/run/systemd/private", unitrun.DefaultHelperSocket}
	if !slices.Contains(hidden, helperSocket) {
		hidden = append(hidden, helperSocket)
	}
	for _, p := range hidden {
		if _, err := v.lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s is not hidden", p)
		}
	}
	dev, err := v.readFile("/proc/self/net/dev")
	if err != nil {
		return errors.New("network devices not readable")
	}
	// Two header lines, then one line per device.
	lines := strings.Split(strings.TrimSpace(string(dev)), "\n")
	if len(lines) != 3 || !strings.HasPrefix(strings.TrimSpace(lines[2]), "lo:") {
		return errors.New("network is not private")
	}
	if _, err := v.readDir("/home"); err == nil {
		return errors.New("/home is readable")
	}
	return nil
}

// upRunFunc runs Compose with the model on stdin and its whole output in out.
// It returns the exit code; an error means it did not run to an end.
type upRunFunc func(ctx context.Context, args, env []string, stdin []byte, out io.Writer) (int, error)

type upWorker struct {
	sandbox  sandboxView
	readFile func(string) ([]byte, error)
	run      upRunFunc
}

// RunUpWorker runs the up worker: it announces itself on out, reads one plan
// from in and writes one JSON line per output line and one for the end. A nil
// error means that the end was written, whatever it says.
func RunUpWorker(in io.Reader, out io.Writer) error {
	w := upWorker{
		sandbox:  sandboxView{euid: os.Geteuid(), lstat: os.Lstat, readFile: os.ReadFile, readDir: os.ReadDir},
		readFile: os.ReadFile,
		run:      execUp(composeBinary),
	}
	return w.serve(in, out)
}

// execUp runs binary, the absolute path of the Compose plugin.
func execUp(binary string) upRunFunc {
	return func(ctx context.Context, args, env []string, stdin []byte, out io.Writer) (int, error) {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = env
		// The project folder is not visible in the unit.
		cmd.Dir = "/"
		cmd.Stdin = bytes.NewReader(stdin)
		// One writer for both: exec then writes from one goroutine.
		cmd.Stdout, cmd.Stderr = out, out
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode(), nil
		}
		return 0, err
	}
}

func (w upWorker) serve(in io.Reader, out io.Writer) error {
	if w.sandbox.euid == 0 {
		return errors.New("up worker: must not run as root")
	}
	if _, err := io.WriteString(out, unitrun.Ready); err != nil {
		return fmt.Errorf("write ready: %w", err)
	}
	var p upPlan
	if err := dockeredit.DecodeStrict(in, maxUpPlan, &p); err != nil {
		return errors.New("decode plan")
	}
	if err := p.validate(); err != nil {
		return err
	}
	frames := &frameWriter{enc: json.NewEncoder(out)}
	frames.enc.SetEscapeHTML(false)
	end := w.up(p, frames)
	frames.flush()
	end.End = true
	frames.write(end)
	return frames.err
}

func (w upWorker) up(p upPlan, frames *frameWriter) upFrame {
	if err := w.sandbox.check(p.HelperSocket); err != nil {
		return upFrame{Code: upSandbox}
	}
	// SC-10: the env file must not steer Compose.
	env, err := w.readFile(upCredential)
	if err != nil {
		return upFrame{Code: upFailed}
	}
	for line := range strings.Lines(string(env)) {
		if strings.HasPrefix(strings.ToUpper(line), composePrefix) {
			return upFrame{Code: upFailed}
		}
	}
	var config string
	if p.Auth {
		// Without it Compose would run anonymously and nobody would know why.
		if _, err := w.readFile(path.Join(upCredentials, upAuthName)); err != nil {
			return upFrame{Code: upFailed}
		}
		config = upCredentials
	} else {
		config, err = os.MkdirTemp("", "compose-up-") // in PrivateTmp
		if err != nil {
			return upFrame{Code: upFailed}
		}
		defer os.RemoveAll(config) // PrivateTmp goes anyway
	}
	for _, args := range upCommands(p) {
		exit, err := w.run(context.Background(), args, upEnvironment(p.Socket, config), p.Model, frames)
		if err != nil {
			return upFrame{Code: upFailed}
		}
		if exit != 0 {
			return upFrame{Exit: exit}
		}
		frames.flush()
	}
	return upFrame{}
}

// frameWriter turns the output of Compose into one frame per line.
type frameWriter struct {
	enc *json.Encoder
	buf []byte
	cut bool
	err error
}

// Write implements [io.Writer]. It never fails, so Compose is not ended by a
// helper that went away; the unit is stopped then.
func (f *frameWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		switch {
		case b == '\n' || b == '\r':
			f.flush()
		case len(f.buf) < maxRawLine:
			f.buf = append(f.buf, b)
		default:
			f.cut = true
		}
	}
	return len(p), nil
}

func (f *frameWriter) flush() {
	if len(f.buf) > 0 {
		f.write(upFrame{Line: strings.ToValidUTF8(string(f.buf), ""), Cut: f.cut})
	}
	f.buf, f.cut = f.buf[:0], false
}

func (f *frameWriter) write(v upFrame) {
	if f.err == nil {
		f.err = f.enc.Encode(v)
	}
}
