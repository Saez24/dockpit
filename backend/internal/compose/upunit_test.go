package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Saez24/dockpit/internal/unitrun"
)

var testUpPlan = upPlan{Name: "web", Dir: "/home/alice/compose/web", Profiles: []string{"extra"},
	Pull: PullMissing, Socket: "/run/docker.sock", HelperSocket: "/run/dockpit/helper.sock",
	Model: []byte(`{"name":"web"}`)}

// SC-T-5: the golden test of the up unit. A dynamic user, the Docker socket as
// the only reach, no stack, folder or profile on the command line.
func TestUpUnitArgs(t *testing.T) {
	args, err := newUpUnit().args(upRun{plan: testUpPlan, gid: 999, envFile: "/run/dockpit-compose/x.env"})
	if err != nil {
		t.Fatal(err)
	}
	want := `--no-ask-password
--unit=dockpit-compose-up
--quiet
--wait
--collect
--pipe
-p DynamicUser=yes
-p SupplementaryGroups=999
-p LoadCredential=env:/run/dockpit-compose/x.env
-p LimitCORE=0
-p NoNewPrivileges=yes
-p CapabilityBoundingSet=
-p ProtectSystem=strict
-p ProtectHome=yes
-p TemporaryFileSystem=/run:ro
-p BindPaths=/run/docker.sock
-p InaccessiblePaths=-/var/lib/dockpit
-p InaccessiblePaths=-/var/lib/dockpit-helper
-p PrivateTmp=yes
-p PrivateDevices=yes
-p PrivateNetwork=yes
-p RestrictAddressFamilies=AF_UNIX
-p ProtectProc=invisible
-p ProtectKernelTunables=yes
-p ProtectKernelModules=yes
-p ProtectKernelLogs=yes
-p ProtectControlGroups=yes
-p ProtectClock=yes
-p ProtectHostname=yes
-p RestrictNamespaces=yes
-p RestrictRealtime=yes
-p LockPersonality=yes
-p MemoryDenyWriteExecute=yes
-p SystemCallArchitectures=native
-p SystemCallFilter=@system-service
-p SystemCallFilter=~@privileged @resources @aio
-p SystemCallErrorNumber=EPERM
-p UMask=0077
-p TasksMax=64
-p MemoryMax=1G
-p RuntimeMaxSec=1800
-p TimeoutStopSec=30
--
/usr/bin/dockpit-helper
compose-up-worker`
	if got := strings.ReplaceAll(strings.Join(args, "\n"), "-p\n", "-p "); got != want {
		t.Errorf("args =\n%s\nwant\n%s", got, want)
	}
	for _, r := range []upRun{
		{plan: testUpPlan, gid: 0, envFile: "/run/x"},
		{plan: testUpPlan, gid: 999, envFile: "/run/a%h"},
		{plan: testUpPlan, gid: 999, envFile: "/run/a:b"},
		{plan: testUpPlan, gid: 999, envFile: "/run/../x"},
		{plan: upPlan{Socket: "/run/a b"}, gid: 999, envFile: "/run/x"},
	} {
		if _, err := newUpUnit().args(r); err == nil {
			t.Errorf("args(%d, %q, %q) accepted", r.gid, r.envFile, r.plan.Socket)
		}
	}
}

// UR-T-5: the second credential only with registry logins.
func TestUpUnitLogins(t *testing.T) {
	plan := testUpPlan
	plan.Auth = true
	args, err := newUpUnit().args(upRun{plan: plan, gid: 999, envFile: "/run/x.env", authFile: "/run/x.auth"})
	if err != nil || !slices.Contains(args, "LoadCredential=config.json:/run/x.auth") {
		t.Errorf("args = %v, %v", args, err)
	}
	for _, r := range []upRun{
		{plan: plan, gid: 999, envFile: "/run/x.env"},
		{plan: testUpPlan, gid: 999, envFile: "/run/x.env", authFile: "/run/x.auth"},
		{plan: plan, gid: 999, envFile: "/run/x.env", authFile: "/run/a:b"},
		{plan: plan, gid: 999, envFile: "/run/x.env", authFile: "/run/../x"},
	} {
		if _, err := newUpUnit().args(r); err == nil {
			t.Errorf("args with %q accepted", r.authFile)
		}
	}
	// DOCKER_CONFIG is the credential folder; without the file nothing runs.
	var env []string
	var missing error
	w := upWorker{sandbox: lockedView(),
		readFile: func(name string) ([]byte, error) {
			if name == "/run/credentials/dockpit-compose-up.service/config.json" {
				return nil, missing
			}
			return nil, nil
		},
		run: func(_ context.Context, _, e []string, _ []byte, _ io.Writer) (int, error) { env = e; return 0, nil }}
	serveUp(t, w, plan)
	if !slices.Contains(env, "DOCKER_CONFIG=/run/credentials/dockpit-compose-up.service") {
		t.Errorf("env = %v", env)
	}
	missing, env = fs.ErrNotExist, nil
	if got := serveUp(t, w, plan); len(got) != 1 || got[0].Code != upFailed || env != nil {
		t.Errorf("frames = %+v", got)
	}
	serveUp(t, w, testUpPlan)
	if slices.Contains(env, "DOCKER_CONFIG=/run/credentials/dockpit-compose-up.service") || env == nil {
		t.Errorf("env without logins = %v", env)
	}
}

// SC-T-5 and SC-T-19: the arguments and the environment of Compose.
func TestUpArgsAndEnvironment(t *testing.T) {
	want := "--ansi never --progress plain -p web --project-directory /home/alice/compose/web " +
		"--env-file /run/credentials/dockpit-compose-up.service/env --profile extra -f - up -d --no-build --pull missing"
	if got := strings.Join(upArgs(testUpPlan), " "); got != want {
		t.Errorf("args = %s", got)
	}
	force := testUpPlan
	force.ForceRecreate = true
	if got := upArgs(force); got[len(got)-1] != "--force-recreate" {
		t.Errorf("args = %v", got)
	}
	for _, a := range upArgs(force) {
		if slices.Contains([]string{"--remove-orphans", "--renew-anon-volumes", "-V", "--volumes", "--rmi", "--wait"}, a) {
			t.Errorf("forbidden argument %s", a)
		}
	}
	env := upEnvironment("/run/docker.sock", "/tmp/c")
	want = "PATH=/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 HOME= DOCKER_CONFIG=/tmp/c " +
		"DOCKER_HOST=unix:///run/docker.sock COMPOSE_EXPERIMENTAL_GIT_REMOTE=0 COMPOSE_EXPERIMENTAL_OCI_REMOTE=0 " +
		"COMPOSE_ANSI=never COMPOSE_MENU=false COMPOSE_REMOVE_ORPHANS=0"
	if got := strings.Join(env, " "); got != want {
		t.Errorf("env = %s", got)
	}
}

func lockedView() sandboxView {
	return sandboxView{
		euid:  61234,
		lstat: func(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist },
		readFile: func(string) ([]byte, error) {
			return []byte("Inter-|\n face |\n    lo: 0 0\n"), nil
		},
		readDir: func(string) ([]os.DirEntry, error) { return nil, fs.ErrPermission },
	}
}

// SC-20: every missing property refuses the run.
func TestSandboxView(t *testing.T) {
	const helper = "/run/other/helper.sock"
	if err := lockedView().check(helper); err != nil {
		t.Fatal(err)
	}
	visible := func(path string) func(string) (fs.FileInfo, error) {
		return func(p string) (fs.FileInfo, error) {
			if p == path {
				return nil, nil
			}
			return nil, fs.ErrNotExist
		}
	}
	for name, change := range map[string]func(v *sandboxView){
		"root":    func(v *sandboxView) { v.euid = 0 },
		"dbus":    func(v *sandboxView) { v.lstat = visible("/run/dbus/system_bus_socket") },
		"systemd": func(v *sandboxView) { v.lstat = visible("/run/systemd/private") },
		"helper":  func(v *sandboxView) { v.lstat = visible(helper) },
		"default helper": func(v *sandboxView) {
			v.lstat = visible(unitrun.DefaultHelperSocket)
		},
		"unknown": func(v *sandboxView) {
			v.lstat = func(string) (fs.FileInfo, error) { return nil, fs.ErrPermission }
		},
		"network": func(v *sandboxView) {
			v.readFile = func(string) ([]byte, error) { return []byte("a\nb\n lo: 0\n eth0: 0\n"), nil }
		},
		"no net": func(v *sandboxView) {
			v.readFile = func(string) ([]byte, error) { return nil, fs.ErrNotExist }
		},
		"home": func(v *sandboxView) {
			v.readDir = func(string) ([]os.DirEntry, error) { return nil, nil }
		},
	} {
		v := lockedView()
		change(&v)
		if v.check(helper) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func serveUp(t *testing.T, w upWorker, plan upPlan) []upFrame {
	t.Helper()
	in, err := encodeJSON(plan)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := w.serve(bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	rest, ok := strings.CutPrefix(out.String(), unitrun.Ready)
	if !ok {
		t.Fatal("no ready line")
	}
	var frames []upFrame
	for line := range strings.Lines(rest) {
		var f upFrame
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatal(err)
		}
		frames = append(frames, f)
	}
	return frames
}

func TestUpWorker(t *testing.T) {
	var model []byte
	runs := 0
	w := upWorker{sandbox: lockedView(),
		readFile: func(string) ([]byte, error) { return []byte("TOKEN='x'\n"), nil },
		run: func(_ context.Context, _, _ []string, stdin []byte, out io.Writer) (int, error) {
			runs++
			model = stdin
			io.WriteString(out, "one\rtwo\n\n"+strings.Repeat("a", maxRawLine+10)+"\nlast")
			return 3, nil
		}}
	frames := serveUp(t, w, testUpPlan)
	if len(frames) != 5 || frames[0].Line != "one" || frames[1].Line != "two" || !frames[2].Cut ||
		len(frames[2].Line) != maxRawLine || frames[3].Line != "last" || !frames[4].End || frames[4].Exit != 3 ||
		string(model) != string(testUpPlan.Model) {
		t.Errorf("frames = %d %+v", len(frames), frames[len(frames)-1])
	}
	// Nothing runs without the sandbox or with a variable of Compose.
	open := w
	open.sandbox.readDir = func(string) ([]os.DirEntry, error) { return nil, nil }
	steered := w
	steered.readFile = func(string) ([]byte, error) { return []byte("A='1'\ncompose_project_name=x\n"), nil }
	for code, w := range map[string]upWorker{upSandbox: open, upFailed: steered} {
		if got := serveUp(t, w, testUpPlan); len(got) != 1 || got[0].Code != code {
			t.Errorf("%s: frames = %+v", code, got)
		}
	}
	if runs != 1 {
		t.Errorf("%d runs", runs)
	}
	bad := testUpPlan
	bad.Name = "-x"
	in, _ := encodeJSON(bad)
	if err := w.serve(bytes.NewReader(in), io.Discard); err == nil {
		t.Error("invalid plan accepted")
	}
	root := w
	root.sandbox.euid = 0
	if err := root.serve(strings.NewReader("{}"), io.Discard); err == nil {
		t.Error("ran as root")
	}
}

func TestReadFrames(t *testing.T) {
	var lines []string
	end, err := readFrames(strings.NewReader(`{"line":"a"}`+"\n"+`{"end":true,"exit":1}`+"\n"),
		func(l string, _ bool) { lines = append(lines, l) })
	if err != nil || end.Exit != 1 || !slices.Equal(lines, []string{"a"}) {
		t.Errorf("end = %+v %v, lines %v", end, err, lines)
	}
	for _, bad := range []string{"", `{"line":"a"}`, "nonsense\n", `{"other":1}` + "\n", `{"end":true,"code":"x"}` + "\n",
		`{"line":"` + strings.Repeat("a", maxFrame) + `"}` + "\n"} {
		if _, err := readFrames(strings.NewReader(bad), func(string, bool) {}); !errors.Is(err, unitrun.ErrProtocol) {
			t.Errorf("readFrames(%.40q) = %v", bad, err)
		}
	}
}

func FuzzReadFrames(f *testing.F) {
	f.Add([]byte(`{"line":"a","cut":true}` + "\n" + `{"end":true}` + "\n"))
	f.Add([]byte("{\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		readFrames(bytes.NewReader(data), func(line string, cut bool) {
			maskLine(line, cut, map[string]string{"A": "secretvalue"}, true)
		})
	})
}
