package secretfolder

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func TestUnitArgsGolden(t *testing.T) {
	const want = `--no-ask-password
--unit=dockpit-folder
--quiet
--wait
--collect
--pipe
-p User=alice
-p NoNewPrivileges=yes
-p CapabilityBoundingSet=
-p ProtectSystem=strict
-p ProtectHome=tmpfs
-p BindPaths=/home/alice
-p PrivateTmp=yes
-p PrivateDevices=yes
-p PrivateNetwork=yes
-p RestrictAddressFamilies=
-p InaccessiblePaths=-/run/docker.sock
-p InaccessiblePaths=-/run/dockpit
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
-p TasksMax=32
-p MemoryMax=128M
-p RuntimeMaxSec=10
-p TimeoutStopSec=3
--
/usr/bin/dockpit-helper
folder-worker`
	u := newUnitControl(defaultHelperSocket, defaultDockerSocket)
	args, err := u.args("alice")
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	// One line per argument, "-p" joined with its value.
	got := strings.ReplaceAll(strings.Join(args, "\n"), "-p\n", "-p ")
	if got != want {
		t.Errorf("args(alice) =\n%s\nwant\n%s", got, want)
	}
	if u.systemdRun != "/usr/bin/systemd-run" || u.systemctl != "/usr/bin/systemctl" {
		t.Errorf("programs = %q, %q", u.systemdRun, u.systemctl)
	}
}

func TestUnitSockets(t *testing.T) {
	tests := []struct {
		name, helper, docker string
		want                 []string // nil: refused
	}{
		{"default", defaultHelperSocket, defaultDockerSocket, []string{"/run/docker.sock", "/run/dockpit"}},
		{"other", "/run/dockpit-dev/h.sock", "/var/run/docker.sock",
			[]string{"/run/docker.sock", "/run/dockpit", "/var/run/docker.sock", "/run/dockpit-dev/h.sock", "/run/dockpit-dev"}},
		{"other in default dir", "/run/dockpit/h.sock", defaultDockerSocket,
			[]string{"/run/docker.sock", "/run/dockpit", "/run/dockpit/h.sock"}},
		{"relative helper", "run/h.sock", defaultDockerSocket, nil},
		{"relative docker", defaultHelperSocket, "docker.sock", nil},
		{"unclean", "/run//dockpit/h.sock", defaultDockerSocket, nil},
		{"dot dot", defaultHelperSocket, "/run/x/../docker.sock", nil},
		{"trailing slash", defaultHelperSocket, "/run/docker.sock/", nil},
		{"space", "/run/a b/h.sock", defaultDockerSocket, nil},
		{"percent", defaultHelperSocket, "/run/%h.sock", nil},
		{"backslash", defaultHelperSocket, `/run/a\b.sock`, nil},
		{"quote", defaultHelperSocket, `/run/a"b.sock`, nil},
		{"newline", defaultHelperSocket, "/run/a.sock\n", nil},
		{"empty", "", defaultDockerSocket, nil},
		{"dir is root", "/h.sock", defaultDockerSocket, nil},
		{"dir is /home", "/home/h.sock", defaultDockerSocket, nil},
		{"dir is the home", "/home/alice/h.sock", defaultDockerSocket, nil},
		{"dir is /usr", "/usr/h.sock", defaultDockerSocket, nil},
		{"docker is the home", defaultHelperSocket, "/home/alice", nil},
		{"docker is /usr", defaultHelperSocket, "/usr", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newUnitControl(tt.helper, tt.docker).inaccessible("alice")
			if (err != nil) != (tt.want == nil) || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("inaccessible = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

// The configured sockets reach the unit through [Config] and [New] (SF-T-31;
// the flags of the helper are wired into Config in cmd/dockpit-helper).
func TestConfigSocketsReachUnit(t *testing.T) {
	s := New(Config{StateDir: t.TempDir(), HelperSocket: "/run/h/helper.sock", DockerSocket: "/run/d/docker.sock"})
	u, ok := s.unit.(*unitControl)
	if !ok {
		t.Fatalf("unit = %T, want *unitControl", s.unit)
	}
	args, err := u.args("alice")
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	for _, want := range []string{"InaccessiblePaths=-/run/h/helper.sock", "InaccessiblePaths=-/run/h", "InaccessiblePaths=-/run/d/docker.sock"} {
		if !slices.Contains(args, want) {
			t.Errorf("args = %q, want %q", args, want)
		}
	}
}

func TestUnitArgsUser(t *testing.T) {
	u := newUnitControl(defaultHelperSocket, defaultDockerSocket)
	for _, user := range []string{"", "root", "a b", "a%h", "a:b", "../x", "-x", "a\nb"} {
		if args, err := u.args(user); err == nil {
			t.Errorf("args(%q) = %q, want error", user, args)
		}
	}
}

// fakeHost is a unit control whose systemd-run and systemctl are shell
// scripts. They keep their files in dir.
type fakeHost struct {
	*unitControl
	dir string
}

// newFakeHost takes the body of the fake systemd-run. The fake systemctl logs
// its calls, shows the state in the file "state" and ends the process in
// "unitpid" on stop.
func newFakeHost(t *testing.T, run string) fakeHost {
	t.Helper()
	dir := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nd=${0%/*}\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	u := newUnitControl(defaultHelperSocket, defaultDockerSocket)
	u.systemdRun = script("systemd-run", run)
	u.systemctl = script("systemctl", `echo "$*" >>"$d/calls"
case "$2" in
stop) if [ -f "$d/unitpid" ]; then kill "$(cat "$d/unitpid")" 2>/dev/null; fi; exit 5 ;;
show) if [ -f "$d/state" ]; then cat "$d/state"; else echo ActiveState=inactive; fi ;;
esac`)
	u.runLimit, u.inactiveLimit = 5*time.Second, 2*time.Second
	f := fakeHost{u, dir}
	t.Cleanup(func() { f.killHolder() })
	return f
}

func (f fakeHost) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(f.dir, name))
	return string(data)
}

func (f fakeHost) killHolder() {
	for _, name := range []string{"unitpid", "holderpid"} {
		if pid, err := strconv.Atoi(strings.TrimSpace(f.read(name))); err == nil && pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

const stopCall = "--no-ask-password stop dockpit-folder.service\n"

func testPlan() workerPlan {
	return workerPlan{User: "alice", UID: 1000, Path: "compose/secrets", Changes: []plannedChange{
		{Op: opChmod, Name: []byte("compose/secrets"), Dev: 1, Ino: 2, OldMode: 0o775, NewMode: 0o755},
	}}
}

func TestUnitRun(t *testing.T) {
	const ready = `echo ready
cat >"$d/plan"
`
	tests := []struct {
		name, script string
		result       string
		sent         bool
		err          error // nil: none; errAny: any
		stopped      bool
	}{
		{"ok", ready + `echo '{"result":"ok"}'`, resultOK, true, nil, false},
		{"changed", ready + "echo '{\"result\":\"changed\"}'\nexit 1", resultChanged, true, nil, true},
		{"failed", ready + "echo '{\"result\":\"failed\"}'\nexit 1", resultFailed, true, nil, true},
		{"ok but exit 1", ready + "echo '{\"result\":\"ok\"}'\nexit 1", resultOK, true, nil, true},
		{"missing program", "echo 'Failed to find executable' >&2\nexit 1", "", false, errAny, true},
		{"not ready", `echo nope!!`, "", false, errProtocol, true},
		{"no result", ready, "", true, errProtocol, true},
		{"forged result", ready + `echo '{"result":"ok"}x'`, "", true, errProtocol, true},
		{"too much stdout", ready + `while :; do echo '{"result":"ok"}'; done 2>/dev/null`, "", true, errProtocol, true},
		{"too much stderr", ready + "head -c 5000 /dev/zero >&2\nexec sleep 30", "", true, errUnitOutput, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeHost(t, tt.script)
			if tt.name == "too much stdout" {
				// The writer only ends when stop closes it.
				f = newFakeHost(t, `echo $$ >"$d/unitpid"`+"\n"+tt.script)
			}
			out := f.run(t.Context(), testPlan())
			if out.result != tt.result || out.sent != tt.sent || !out.inactive {
				t.Errorf("run = result %q, sent %t, inactive %t; want %q, %t, true",
					out.result, out.sent, out.inactive, tt.result, tt.sent)
			}
			if tt.err == errAny && out.err == nil || tt.err != errAny && !errors.Is(out.err, tt.err) {
				t.Errorf("run error = %v, want %v", out.err, tt.err)
			}
			if got := strings.Contains(f.read("calls"), stopCall); got != tt.stopped {
				t.Errorf("stopped = %t, want %t (calls %q)", got, tt.stopped, f.read("calls"))
			}
		})
	}
}

var errAny = errors.New("any error")

func TestUnitRunCall(t *testing.T) {
	f := newFakeHost(t, `printf '%s\n' "$@" >"$d/args"
cat /proc/$$/environ >"$d/environ"
echo ready
cat >"$d/plan"
echo '{"result":"ok"}'`)
	plan := testPlan()
	if out := f.run(t.Context(), plan); out.err != nil || out.exit != nil {
		t.Fatalf("run = %v, exit %v", out.err, out.exit)
	}
	args, err := f.args("alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSuffix(f.read("args"), "\n"), "\n"); !slices.Equal(got, args) {
		t.Errorf("argv = %q, want %q", got, args)
	}
	if env := f.read("environ"); env != "" {
		t.Errorf("environment = %q, want none", env)
	}
	var sent workerPlan
	if err := json.Unmarshal([]byte(f.read("plan")), &sent); err != nil || !reflect.DeepEqual(sent, plan) {
		t.Errorf("plan on stdin = %+v, %v; want %+v", sent, err, plan)
	}
}

// A killed systemd-run leaves the unit running with the stdout: only stop ends
// it.
func TestUnitRunAbort(t *testing.T) {
	const unit = `sleep 30 2>&- &
echo $! >"$d/unitpid"
`
	tests := []struct {
		name, script string
		cancel       bool
		sent         bool
	}{
		{"time limit before ready", unit + "exec sleep 30 >&- 2>&-", false, false},
		{"time limit after ready", "echo ready\n" + unit + "cat >/dev/null\nexec sleep 30 >&- 2>&-", false, true},
		{"request cancelled", "echo ready\n" + unit + "exec sleep 30 >&- 2>&-", true, true},
		{"systemd-run killed", "echo ready\n" + unit + "cat >/dev/null\nkill -9 $$", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeHost(t, tt.script)
			f.runLimit = 500 * time.Millisecond
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancel {
				time.AfterFunc(200*time.Millisecond, cancel)
			}
			out := f.run(ctx, testPlan())
			if !errors.Is(out.err, errUnitTimeout) || out.sent != tt.sent || !out.inactive {
				t.Errorf("run = %v, sent %t, inactive %t; want timeout, %t, true", out.err, out.sent, out.inactive, tt.sent)
			}
			if !strings.Contains(f.read("calls"), stopCall) {
				t.Errorf("calls = %q, want stop", f.read("calls"))
			}
		})
	}
}

// Without EOF on stdout the unit is not inactive, whatever systemd says
// (SF-T-44, SF-T-45).
func TestUnitHeldOutput(t *testing.T) {
	f := newFakeHost(t, `sleep 30 &
echo $! >"$d/holderpid"
echo ready
cat >/dev/null
echo '{"result":"ok"}'`)
	f.runLimit, f.inactiveLimit = 300*time.Millisecond, 500*time.Millisecond
	out := f.run(t.Context(), testPlan())
	if out.inactive || out.err == nil || !out.sent {
		t.Fatalf("run = %v, sent %t, inactive %t; want error, true, false", out.err, out.sent, out.inactive)
	}
	if out := f.run(t.Context(), testPlan()); !errors.Is(out.err, errUnitBusy) || out.inactive {
		t.Errorf("second run = %v, inactive %t; want busy, false", out.err, out.inactive)
	}
	if f.settle() {
		t.Error("settle = true with stdout held open")
	}
	f.killHolder()
	if !f.settle() {
		t.Error("settle = false after EOF")
	}
}

func TestUnitState(t *testing.T) {
	for state, want := range map[string]bool{
		"ActiveState=inactive":     true,
		"ActiveState=failed":       true,
		"ActiveState=active":       false,
		"ActiveState=deactivating": false,
		"ActiveState=activating":   false,
		"":                         false,
		"ActiveState=inactive\nx":  false,
		"ActiveState=inactive" + strings.Repeat("x", 300): false,
	} {
		f := newFakeHost(t, "exit 1")
		if err := os.WriteFile(filepath.Join(f.dir, "state"), []byte(state+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.inactiveLimit = 300 * time.Millisecond
		// After a restart there is no run: the state decides.
		if got := f.settle(); got != want {
			t.Errorf("settle with %.40q = %t, want %t", state, got, want)
		}
		if !want {
			if out := f.run(t.Context(), testPlan()); !errors.Is(out.err, errUnitBusy) {
				t.Errorf("run after failed settle with %.40q = %v, want busy", state, out.err)
			}
		}
	}
	f := newFakeHost(t, "exit 1")
	f.systemctl = filepath.Join(f.dir, "none")
	f.inactiveLimit = 200 * time.Millisecond
	if f.settle() {
		t.Error("settle without systemctl = true")
	}
}

func TestUnitRunNotStarted(t *testing.T) {
	bad := testPlan()
	bad.User = "root"
	missing := newFakeHost(t, "exit 0")
	missing.systemdRun = filepath.Join(missing.dir, "none")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, out := range map[string]unitOutcome{
		"invalid plan": newFakeHost(t, "exit 0").run(t.Context(), bad),
		"no program":   missing.run(t.Context(), testPlan()),
		"cancelled":    newFakeHost(t, "exit 0").run(cancelled, testPlan()),
	} {
		if out.err == nil || out.sent || !out.inactive {
			t.Errorf("%s: run = %v, sent %t, inactive %t; want error, false, true", name, out.err, out.sent, out.inactive)
		}
	}
}

func TestUnitUnavailable(t *testing.T) {
	f := newFakeHost(t, "exit 0")
	f.sdBootedDir = f.dir
	f.busSocket = filepath.Join(f.dir, "bus")
	l, err := net.Listen("unix", f.busSocket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ok := func() *unitControl {
		u := newUnitControl(f.helperSocket, f.dockerSocket)
		u.systemdRun, u.systemctl, u.sdBootedDir, u.busSocket = f.systemdRun, f.systemctl, f.sdBootedDir, f.busSocket
		return u
	}
	none := filepath.Join(f.dir, "none")
	tests := []struct {
		name    string
		breakIt func(u *unitControl, j *journal)
		want    error
	}{
		{"all there", func(*unitControl, *journal) {}, nil},
		{"socket", func(u *unitControl, _ *journal) { u.dockerSocket = "/run/a b" }, errChangesUnavailable},
		{"no systemd", func(u *unitControl, _ *journal) { u.sdBootedDir = none }, errChangesUnavailable},
		{"no systemd-run", func(u *unitControl, _ *journal) { u.systemdRun = none }, errChangesUnavailable},
		{"no systemctl", func(u *unitControl, _ *journal) { u.systemctl = f.dir }, errChangesUnavailable},
		{"no bus", func(u *unitControl, _ *journal) { u.busSocket = none }, errChangesUnavailable},
		{"pending rejected", func(_ *unitControl, j *journal) { j.pendingErr = errJournalRejected }, errChangesUnavailable},
		{"interrupted rejected", func(_ *unitControl, j *journal) { j.interruptedErr = errJournalRejected }, errChangesUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, j := ok(), &journal{}
			tt.breakIt(u, j)
			if err := u.unavailable(t.Context(), "alice", j); !errors.Is(err, tt.want) {
				t.Errorf("unavailable = %v, want %v", err, tt.want)
			}
		})
	}
}

// The order of the limits of spec §7.6.
func TestUnitLimits(t *testing.T) {
	grace := dockeredit.CheckedStartBudget + 5*time.Second // helperapi.ShutdownGrace
	if unitRuntimeMax >= runLimit || unitRuntimeMax+unitStopTimeout < runLimit {
		t.Errorf("unit %v+%v does not fit runLimit %v", unitRuntimeMax, unitStopTimeout, runLimit)
	}
	if rollbackLimit != 17*time.Second || forwardLimit != 28*time.Second || applyLimit != 45*time.Second || applyLimit >= grace {
		t.Errorf("limits: rollback %v, forward %v, apply %v, grace %v", rollbackLimit, forwardLimit, applyLimit, grace)
	}
}

// A stop without effect leaves the unit active although stdout reached EOF: the
// run is not inactive and blocks the next one (SF-T-24).
func TestUnitStopFails(t *testing.T) {
	f := newFakeHost(t, `echo ready
cat >/dev/null
echo '{"result":"failed"}'
exit 1`)
	if err := os.WriteFile(filepath.Join(f.dir, "state"), []byte("ActiveState=active\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.inactiveLimit = 300 * time.Millisecond
	if out := f.run(t.Context(), testPlan()); out.inactive || !out.sent {
		t.Fatalf("run = inactive %t, sent %t; want false, true", out.inactive, out.sent)
	}
	if out := f.run(t.Context(), testPlan()); !errors.Is(out.err, errUnitBusy) {
		t.Errorf("second run = %v, want busy", out.err)
	}
}
