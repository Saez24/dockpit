package composescan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/unitrun"
)

const (
	composeBinary = "/usr/libexec/docker/cli-plugins/docker-compose"
	// workLimit is below RuntimeMaxSec of the unit.
	workLimit = 28 * time.Second
	maxStdout = 8 << 20
	// noEnvResolution exists from this version on.
	noEnvVersion   = "2.35.0"
	probeService   = "dockpit-probe"
	maxSecretBytes = 1 << 20
	maxModelFiles  = 128
	maxDotenv      = 64 << 10
	accessRead     = 4 // R_OK
	accessExec     = 1 // X_OK
)

// errRun reports a Compose run that ended with an error; its stderr is in the
// result.
var errRun = errors.New("compose failed")

// runFunc runs the Compose binary with the arguments given, in dir and with
// exactly env.
type runFunc func(ctx context.Context, args, env []string, dir string, stdin []byte) (stdout, stderr []byte, err error)

type worker struct {
	uid, euid int
	// sandbox reports why the unit is not locked down (SC-20).
	sandbox func() error
	run     runFunc
}

func newWorker() worker {
	return worker{uid: os.Getuid(), euid: os.Geteuid(), sandbox: noSockets, run: execBinary(composeBinary)}
}

// noSockets requires that no socket can be made: systemd may leave sandboxing
// out without a word.
func noSockets() error {
	for _, family := range []int{syscall.AF_UNIX, syscall.AF_INET} {
		fd, err := syscall.Socket(family, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
		if err == nil {
			_ = syscall.Close(fd)
			return errors.New("socket() works")
		}
	}
	return nil
}

type capped struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

// Write implements [io.Writer]; it keeps the first max bytes.
func (c *capped) Write(p []byte) (int, error) {
	keep := min(len(p), c.max-c.buf.Len())
	c.buf.Write(p[:keep])
	c.overflow = c.overflow || keep < len(p)
	return len(p), nil
}

// execBinary runs binary, the absolute path of the Compose plugin.
func execBinary(binary string) runFunc {
	return func(ctx context.Context, args, env []string, dir string, stdin []byte) ([]byte, []byte, error) {
		return execCompose(ctx, binary, args, env, dir, stdin)
	}
}

func execCompose(ctx context.Context, binary string, args, env []string, dir string,
	stdin []byte) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = env
	// K-1: relative includes resolve against it; a start that cannot set it
	// fails.
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(stdin)
	stdout, stderr := &capped{max: maxStdout}, &capped{max: compose.MaxRawOutput}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if _, exited := errors.AsType[*exec.ExitError](err); exited {
		err = errRun
	}
	if err == nil && stdout.overflow {
		err = errors.New("compose output too large")
	}
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}

// RunConfigWorker runs the config worker: it announces itself on out, reads
// one plan from in and answers with one line. It refuses to run as root, for a
// plan of another UID or outside its sandbox. A nil error means that the
// answer was written, whatever its code.
func RunConfigWorker(in io.Reader, out io.Writer) error { return newWorker().serve(in, out) }

func (w worker) serve(in io.Reader, out io.Writer) error {
	if w.euid == 0 || w.uid != w.euid {
		return errors.New("config worker: wrong user")
	}
	if _, err := io.WriteString(out, unitrun.Ready); err != nil {
		return fmt.Errorf("write ready: %w", err)
	}
	var p compose.ConfigPlan
	if err := dockeredit.DecodeStrict(in, compose.MaxConfigPlan, &p); err != nil {
		return errors.New("decode plan")
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if int64(p.UID) != int64(w.euid) {
		return errors.New("config worker: wrong user")
	}
	var answer compose.ConfigAnswer
	if err := w.sandbox(); err != nil {
		answer = compose.ConfigAnswer{Code: compose.ConfigSandbox}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), workLimit)
		defer cancel()
		answer = w.bounded(ctx, p)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(answer); err != nil || buf.Len() > compose.MaxConfigAnswer {
		buf.Reset()
		buf.WriteString(`{"code":"` + compose.ConfigError + "\"}\n")
	}
	if _, err := out.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("write answer: %w", err)
	}
	return nil
}

// bounded is work within the time of ctx. A run that was stopped by it has no
// output that would say so.
func (w worker) bounded(ctx context.Context, p compose.ConfigPlan) compose.ConfigAnswer {
	work := w.work
	if p.Access != nil {
		work = access
	}
	answer := work(ctx, p)
	if answer.Code != compose.ConfigOK && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return compose.ConfigAnswer{Code: compose.ConfigRejected,
			Findings: []compose.Finding{{Code: compose.FindConfigTimeout}}}
	}
	return answer
}

// session is one plan with its private files.
type session struct {
	w    worker
	p    compose.ConfigPlan
	tmp  string
	env  []string
	vars string
	n    int // mirror files written
}

func newSession(w worker, p compose.ConfigPlan) (*session, error) {
	tmp, err := os.MkdirTemp("", "stackconfig-") // in PrivateTmp
	if err != nil {
		return nil, err
	}
	s := &session{w: w, p: p, tmp: tmp, vars: path.Join(tmp, "vars.env")}
	docker := path.Join(tmp, "docker")
	if err := errors.Join(os.Mkdir(docker, 0o700), os.WriteFile(s.vars, compose.EncodeEnv(p.Vars), 0o600)); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	s.env = environment(p.Home, docker)
	return s, nil
}

func (s *session) close() { _ = os.RemoveAll(s.tmp) } // PrivateTmp goes anyway

// environment is the whole environment of Compose (spec §5.2).
func environment(home, dockerConfig string) []string {
	return []string{
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG=C.UTF-8",
		"HOME=" + home,
		"DOCKER_CONFIG=" + dockerConfig,
		"DOCKER_HOST=unix:///nonexistent/docker.sock",
		"COMPOSE_EXPERIMENTAL_GIT_REMOTE=0",
		"COMPOSE_EXPERIMENTAL_OCI_REMOTE=0",
		"COMPOSE_ANSI=never",
		"COMPOSE_MENU=false",
	}
}

// args builds the argument list; tail follows "config".
func args(name, dir, vars string, profiles []string, tail ...string) []string {
	out := []string{"--ansi", "never", "--progress", "plain", "-p", name, "--project-directory", dir,
		"--env-file", vars}
	for _, p := range profiles {
		out = append(out, "--profile", p)
	}
	return append(append(out, "-f", "-", "config"), tail...)
}

func (s *session) config(ctx context.Context, stdin []byte, profiles []string, tail ...string) ([]byte, []byte, error) {
	return s.w.run(ctx, args(s.p.Name, s.p.Dir, s.vars, profiles, tail...), s.env, s.p.Dir, stdin)
}

// escape masks a string of a mirror file, which Compose interpolates.
func escape(v string) string { return strings.ReplaceAll(v, "$", "$$") }

// probe resolves raw values through a service of its own, loaded through one
// include per level of the context. Values without "$" are what they are.
func (s *session) probe(ctx context.Context, chain []level, raws []string) ([]string, error) {
	if !slices.ContainsFunc(raws, func(v string) bool { return strings.Contains(v, "$") }) {
		return raws, nil
	}
	labels := map[string]string{}
	for i, v := range raws {
		labels["k"+strconv.Itoa(i)] = v
	}
	stdin, err := json.Marshal(map[string]any{"services": map[string]any{
		probeService: map[string]any{"image": "x", "labels": labels}}})
	if err != nil {
		return nil, err
	}
	for _, l := range slices.Backward(chain) {
		s.n++
		file := path.Join(s.tmp, "m"+strconv.Itoa(s.n)+".json")
		if err := os.WriteFile(file, stdin, 0o600); err != nil {
			return nil, err
		}
		entry := map[string]any{"path": escape(file), "project_directory": escape(l.dir)}
		if len(l.envFiles) > 0 {
			env := make([]string, len(l.envFiles))
			for i, e := range l.envFiles {
				env[i] = escape(e)
			}
			entry["env_file"] = env
		}
		if stdin, err = json.Marshal(map[string]any{"include": []any{entry}}); err != nil {
			return nil, err
		}
	}
	stdout, stderr, err := s.config(ctx, stdin, nil, "--format", "json")
	if errors.Is(err, errRun) {
		return nil, &rejection{finding: compose.Finding{Code: compose.FindInputUnsupported}, output: stderr}
	}
	if err != nil {
		return nil, err
	}
	var out struct {
		Services map[string]struct {
			Labels map[string]string `json:"labels"`
		} `json:"services"`
	}
	if err := json.Unmarshal(stdout, &out); err != nil {
		return nil, errors.New("probe output not readable")
	}
	resolved := make([]string, len(raws))
	for i := range raws {
		v, ok := out.Services[probeService].Labels["k"+strconv.Itoa(i)]
		if !ok {
			return nil, errors.New("probe value missing")
		}
		resolved[i] = strings.ReplaceAll(v, "$$", "$")
	}
	return resolved, nil
}

// variables reads "config --variables"; default values stay here. Older
// versions ignore "--format json" and print a table.
func variables(stdout []byte) ([]compose.ConfigVariable, error) {
	found := map[string]compose.ConfigVariable{}
	if text := bytes.TrimSpace(stdout); len(text) > 0 && text[0] == '{' {
		var in map[string]struct {
			DefaultValue string
			Required     bool
		}
		if err := json.Unmarshal(text, &in); err != nil {
			return nil, errors.New("variables output not readable")
		}
		for name, v := range in {
			found[name] = compose.ConfigVariable{Name: name, Required: v.Required, HasDefault: v.DefaultValue != ""}
		}
	} else if err := variableTable(string(text), found); err != nil {
		return nil, err
	}
	out := []compose.ConfigVariable{}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if compose.ValidKeyForm(name) && len(out) < 512 {
			out = append(out, found[name])
		}
	}
	return out, nil
}

func variableTable(text string, into map[string]compose.ConfigVariable) error {
	header, rows, _ := strings.Cut(text, "\n")
	def, alt := strings.Index(header, "DEFAULT VALUE"), strings.Index(header, "ALTERNATE VALUE")
	if !strings.HasPrefix(header, "NAME") || def < 0 || alt < def {
		return errors.New("variables output not readable")
	}
	for row := range strings.SplitSeq(rows, "\n") {
		fields := strings.Fields(row)
		// Lines of a multi-line default are not rows.
		if len(fields) < 2 || fields[1] != "true" && fields[1] != "false" {
			continue
		}
		hasDefault := len(row) > def && strings.TrimSpace(row[def:min(alt, len(row))]) != ""
		into[fields[0]] = compose.ConfigVariable{Name: fields[0], Required: fields[1] == "true", HasDefault: hasDefault}
	}
	return nil
}

// access answers a plan for the deployed model: Compose does not run, only the
// files are read and the bind sources tried, as the admin (§6, §7).
func access(_ context.Context, p compose.ConfigPlan) compose.ConfigAnswer {
	out := compose.ConfigAnswer{Code: compose.ConfigOK}
	if err := checkAccess(&out, p.Access.Files, p.Access.Binds, nil); err != nil {
		r, ok := errors.AsType[*rejection](err)
		if !ok {
			return compose.ConfigAnswer{Code: compose.ConfigError}
		}
		return compose.ConfigAnswer{Code: compose.ConfigRejected, Findings: []compose.Finding{r.finding}}
	}
	return out
}

// work runs the steps of §5.2: the real config first, then the list of input
// files before and after the authoritative one.
func (w worker) work(ctx context.Context, p compose.ConfigPlan) compose.ConfigAnswer {
	out := compose.ConfigAnswer{Code: compose.ConfigError}
	s, err := newSession(w, p)
	if err != nil {
		return out
	}
	defer s.close()
	fail := func(stderr []byte, err error) compose.ConfigAnswer {
		if errors.Is(err, errRun) {
			out.Code, out.Output = compose.ConfigFailed, stderr
		}
		return out
	}
	// "--variables" does not interpolate and therefore fails on a variable in
	// an include path; the list is then empty and the real run decides.
	stdout, stderr, err := s.config(ctx, p.YAML, p.Profiles, "--variables", "--format", "json")
	switch {
	case errors.Is(err, errRun):
	case err != nil:
		return out
	default:
		if out.Variables, err = variables(stdout); err != nil {
			return out
		}
	}
	stdout, stderr, err = s.config(ctx, p.YAML, nil, "--profiles")
	if err != nil {
		return fail(stderr, err)
	}
	for _, name := range strings.Fields(string(stdout)) {
		if compose.ValidProfile(name) && len(out.Profiles) < 128 {
			out.Profiles = append(out.Profiles, name)
		}
	}
	for _, name := range p.Profiles {
		if !slices.Contains(out.Profiles, name) {
			out.Code = compose.ConfigRejected
			out.Findings = []compose.Finding{{Code: compose.FindProfileUnknown, Name: name}}
			return out
		}
	}
	if _, stderr, err = s.config(ctx, p.YAML, p.Profiles, "--format", "json"); err != nil {
		return fail(stderr, err)
	}
	list := func() (scanResult, error) { return scan(ctx, s.probe, p.Version, p.Dir, p.File, p.YAML) }
	rejected := func(err error) compose.ConfigAnswer {
		if r, ok := errors.AsType[*rejection](err); ok {
			out.Code, out.Findings, out.Output = compose.ConfigRejected, []compose.Finding{r.finding}, r.output
		}
		return out
	}
	before, err := list()
	if err != nil {
		return rejected(err)
	}
	stdout, stderr, err = s.config(ctx, p.YAML, p.Profiles, "--format", "json")
	if err != nil {
		return fail(stderr, err)
	}
	var model bytes.Buffer
	if json.Compact(&model, stdout) != nil {
		return out
	}
	if model.Len() > compose.MaxModel {
		out.Code, out.Findings = compose.ConfigRejected, []compose.Finding{{Code: compose.FindModelLimit}}
		return out
	}
	// Cross check: what Compose itself names must be in the list.
	var named []string
	if !compose.VersionBelow(p.Version, noEnvVersion) {
		stdout, stderr, err = s.config(ctx, p.YAML, p.Profiles, "--no-env-resolution", "--format", "json")
		if err != nil {
			return fail(stderr, err)
		}
		if named, err = namedFiles(stdout); err != nil {
			return out
		}
	}
	after, err := list()
	if err != nil {
		return rejected(err)
	}
	if !before.equal(after) {
		out.Code = compose.ConfigConflict
		return out
	}
	listed := map[string]bool{}
	for _, in := range after.inputs {
		listed[path.Clean(in.Path)] = true
	}
	for _, n := range named {
		if !listed[path.Clean(n)] {
			out.Code, out.Findings = compose.ConfigRejected,
				[]compose.Finding{{Code: compose.FindInputsIncomplete, Path: n}}
			return out
		}
	}
	out.Model = model.Bytes()
	out.Inputs, out.Keys, out.Lines, out.DeclaredName = after.inputs, after.keys, after.lines, after.declaredName
	if err := modelAccess(&out, p); err != nil {
		if r, ok := errors.AsType[*rejection](err); ok {
			return compose.ConfigAnswer{Code: compose.ConfigRejected, Findings: []compose.Finding{r.finding}}
		}
		return compose.ConfigAnswer{Code: compose.ConfigError}
	}
	if data, state := readRegular(path.Join(p.Dir, ".env"), maxDotenv); state == compose.FileReadOK {
		out.DotenvDiff = compose.DotenvDiff(data, p.Vars)
	}
	out.Code = compose.ConfigOK
	return out
}

// namedFiles returns env_file and label_file of every service of the model
// without env resolution.
func namedFiles(stdout []byte) ([]string, error) {
	var in struct {
		Services map[string]struct {
			EnvFile   any `json:"env_file"`
			LabelFile any `json:"label_file"`
		} `json:"services"`
	}
	if err := json.Unmarshal(stdout, &in); err != nil {
		return nil, errors.New("model not readable")
	}
	var out []string
	var add func(v any) error
	add = func(v any) error {
		switch x := v.(type) {
		case nil:
		case string:
			out = append(out, strings.ReplaceAll(x, "$$", "$"))
		case []any:
			for _, e := range x {
				if err := add(e); err != nil {
					return err
				}
			}
		case map[string]any:
			p, ok := x["path"].(string)
			if !ok {
				return errors.New("unknown form")
			}
			return add(p)
		default:
			return errors.New("unknown form")
		}
		return nil
	}
	for _, s := range in.Services {
		if err := errors.Join(add(s.EnvFile), add(s.LabelFile)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// modelPaths are the parts of the model whose files the admin must be able to
// read.
type modelPaths struct {
	Services map[string]struct {
		Volumes []struct {
			Type   string `json:"type"`
			Source string `json:"source"`
		} `json:"volumes"`
	} `json:"services"`
	Volumes map[string]struct {
		DriverOpts map[string]any `json:"driver_opts"`
	} `json:"volumes"`
	Secrets map[string]struct {
		File string `json:"file"`
	} `json:"secrets"`
	Configs map[string]struct {
		File string `json:"file"`
	} `json:"configs"`
}

// readable reports false only if the admin lacks the right to read p.
func readable(p string) bool {
	fi, err := os.Stat(p)
	if err != nil {
		return !errors.Is(err, syscall.EACCES)
	}
	mode := uint32(accessRead)
	if fi.IsDir() {
		mode |= accessExec
	}
	return syscall.Access(p, mode) == nil
}

// modelAccess checks as the admin the files the model hands to containers
// (§7): secrets and configs files are read and hashed, bind sources tried.
func modelAccess(out *compose.ConfigAnswer, p compose.ConfigPlan) error {
	var m modelPaths
	if err := json.Unmarshal(out.Model, &m); err != nil {
		return reject(compose.FindInputUnsupported, "")
	}
	unescape := func(v string) string { return strings.ReplaceAll(v, "$$", "$") }
	var files, binds []string
	for _, e := range m.Secrets {
		files = append(files, unescape(e.File))
	}
	for _, e := range m.Configs {
		files = append(files, unescape(e.File))
	}
	for _, s := range m.Services {
		for _, v := range s.Volumes {
			if v.Type == "bind" {
				binds = append(binds, unescape(v.Source))
			}
		}
	}
	for _, v := range m.Volumes {
		if device, ok := v.DriverOpts["device"].(string); ok && path.IsAbs(device) {
			binds = append(binds, unescape(device))
		}
	}
	listed := map[string]bool{path.Join(p.Dir, p.File): true}
	for _, in := range out.Inputs {
		listed[in.Path] = true
	}
	return checkAccess(out, files, binds, listed)
}

// checkAccess reads and hashes the files and tries the bind sources. With
// listed, files that are not inputs yet become inputs.
func checkAccess(out *compose.ConfigAnswer, files, binds []string, listed map[string]bool) error {
	slices.Sort(files)
	for _, name := range slices.Compact(files) {
		if !path.IsAbs(name) {
			continue
		}
		if len(out.Files) >= maxModelFiles {
			return reject(compose.FindInputLimit, name)
		}
		data, state := readRegular(name, maxSecretBytes)
		f := compose.ModelFile{Path: name, State: state}
		if state == compose.FileReadOK {
			f.SHA256 = sum(data)
		}
		out.Files = append(out.Files, f)
		if listed != nil && !listed[name] && (state == compose.FileReadOK || state == compose.FileReadMissing) {
			if len(out.Inputs) >= maxInputFiles {
				return reject(compose.FindInputLimit, name)
			}
			out.Inputs = append(out.Inputs, compose.InputFile{Path: name, SHA256: f.SHA256,
				Missing: state == compose.FileReadMissing})
			listed[name] = true
		}
	}
	slices.Sort(binds)
	for _, name := range slices.Compact(binds) {
		if path.IsAbs(name) && !readable(name) && len(out.Unreadable) < compose.MaxBinds {
			out.Unreadable = append(out.Unreadable, name)
		}
	}
	return nil
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
