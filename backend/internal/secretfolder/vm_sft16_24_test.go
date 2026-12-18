//go:build vm && linux

package secretfolder

// VM test SF-T-16 and SF-T-24 (spec docs/specs/stack-folders.md §14, manual
// docs/vm/sf-t-16-24.md). It runs as root on a disposable VM only and uses the
// setup of vm_sft31_test.go.
//
// The production orchestration (Preview, Apply, unit control, journal) runs in
// a copy of this binary inside a unit with the sandbox of the shipped
// dockpit-helper.service. The folder unit is started by the production argv;
// only the worker behind "--" is a copy of this binary that runs the
// production worker code and, for the abort cases, stops in the middle of it.
// The lock on changes ([Service.changesEnabled]) is opened in the test binary.

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

var (
	vmUnitFile = flag.String("vm.unit", "", "the shipped packaging/dockpit-helper.service, copied to the VM")
	vmPhase    = flag.String("vm.phase", "", "set by the test itself inside its unit")
)

// Names under which the copies of this binary act.
const (
	vmRunPrefix = "sftsd-"        // stands in for systemd-run; the rest is the worker mode
	vmNoStop    = "sftctl-nostop" // systemctl whose "stop" fails
	vmWorkerBin = "dockpit-sft-worker"
)

// Fixed places of the replica of the helper unit. The shim has an empty
// environment and finds its log by these constants.
const (
	vmStateName = "dockpit-sft-helper"
	vmState     = "/var/lib/" + vmStateName
	vmCalls     = vmState + "/calls"
	vmUnit      = "dockpit-sft-helper.service"
	vmUnitPath  = "/run/systemd/system/" + vmUnit
	vmPackaged  = workerPath
)

// vmApplyRole turns a copy of the binary into a shim, a worker or the fixture
// tool. It returns only for other names.
func vmApplyRole(name string) {
	switch {
	case name == vmWorkerBin:
		os.Exit(vmWorkerMain(os.Args[1:]))
	case name == vmNoStop:
		os.Exit(vmCtlShim(os.Args[1:]))
	case strings.HasPrefix(name, vmRunPrefix):
		os.Exit(vmRunShim(strings.TrimPrefix(name, vmRunPrefix)))
	}
}

// vmNote appends one line to the call log of the run.
func vmNote(format string, a ...any) error {
	f, err := os.OpenFile(vmCalls, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, format+"\n", a...)
	return errors.Join(err, f.Close())
}

// vmActiveState is the ActiveState of the folder unit as systemctl says it.
func vmActiveState() string {
	out, err := exec.Command(systemctlPath, "--no-ask-password", "show", "-p", "ActiveState", "--value",
		unitName+".service").Output()
	if err != nil {
		return "unknown: " + err.Error()
	}
	return strings.TrimSpace(string(out))
}

// vmRunShim notes the start and execs systemd-run. Unless mode is "installed"
// it replaces the packaged worker with the copy beside it.
func vmRunShim(mode string) int {
	args := slices.Clone(os.Args[1:])
	n := len(args)
	if n < 3 || args[n-3] != "--" || args[n-2] != workerPath || args[n-1] != "folder-worker" {
		fmt.Fprintln(os.Stderr, "shim: unexpected end of the arguments")
		return 97
	}
	if err := vmNote("run unit_before=%s", vmActiveState()); err != nil {
		return 97
	}
	if mode != "installed" {
		args = append(args[:n-2], filepath.Join(filepath.Dir(os.Args[0]), vmWorkerBin), mode)
	}
	err := syscall.Exec(systemdRunPath, append([]string{systemdRunPath}, args...), []string{})
	fmt.Fprintln(os.Stderr, "shim: exec:", err)
	return 97
}

// vmCtlShim passes everything but "stop" to systemctl.
func vmCtlShim(args []string) int {
	if slices.Contains(args, "stop") {
		if err := vmNote("stop refused"); err != nil {
			return 97
		}
		return 1
	}
	err := syscall.Exec(systemctlPath, append([]string{systemctlPath}, args...), []string{})
	fmt.Fprintln(os.Stderr, "shim: exec:", err)
	return 97
}

// vmWorkerMain runs as the admin: the worker modes "real", "hang" and "flood",
// and "fixture" and "clean" for the folder of one case. Root never writes into
// the home.
func vmWorkerMain(args []string) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "vm worker:", err)
		return 1
	}
	if os.Geteuid() == 0 || len(args) == 0 {
		return fail(errWorkerUser)
	}
	if args[0] == "fixture" || args[0] == "clean" {
		if len(args) != 2 || !strings.HasPrefix(filepath.Base(args[1]), "dockpit-sft-") {
			return fail(errors.New("fixture: bad arguments"))
		}
		var err error
		if args[0] == "clean" {
			err = os.RemoveAll(args[1])
		} else {
			err = vmFixture(args[1])
		}
		if err != nil {
			return fail(err)
		}
		return 0
	}
	w := worker{uid: os.Getuid(), euid: os.Geteuid()}
	// before is called in forward runs only, so a rollback is never disturbed.
	w.before = func(i int) error {
		if i != 1 || args[0] == "real" {
			return nil
		}
		if args[0] == "flood" {
			if _, err := os.Stderr.Write(make([]byte, 2*maxUnitStderr)); err != nil {
				return err
			}
		}
		for {
			time.Sleep(time.Hour)
		}
	}
	if err := w.run(os.Stdin, os.Stdout); err != nil {
		return fail(err)
	}
	return 0
}

// vmFixture makes dir with the folder secrets and one file, all group
// writable, so that "minimal" has three modes to change.
func vmFixture(dir string) error {
	sub := filepath.Join(dir, "secrets")
	file := filepath.Join(sub, "app.env")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(sub, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte("A=1\n"), 0o600); err != nil {
		return err
	}
	return errors.Join(os.Chmod(file, 0o664), os.Chmod(sub, 0o775), os.Chmod(dir, 0o775))
}

func vmMode(path string) string {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return vmErr(err)
	}
	return fmt.Sprintf("%04o", st.Mode&0o7777)
}

// vmModes are the modes of the fixture: directory, folder, file.
func vmModes(dir string) string {
	return vmMode(dir) + " " + vmMode(dir+"/secrets") + " " + vmMode(dir+"/secrets/app.env")
}

const (
	vmOld     = "0775 0775 0664" // as made
	vmNew     = "0755 0755 0644" // after "minimal"
	vmPartial = "0775 0775 0644" // the worker stopped after the first change
)

func vmCheck(t *testing.T, ok bool, name, format string, a ...any) {
	t.Helper()
	line := name + ": " + fmt.Sprintf(format, a...)
	if ok {
		t.Log("PASS " + line)
	} else {
		t.Error("FAIL " + line)
	}
}

// ---- inside the replica of the helper unit ----

// vmApply is one prepared apply in the unit.
type vmApply struct {
	s     *Service
	unit  *unitControl
	actor string
	rel   string
	dir   string // the fixture
}

func vmService(t *testing.T) (*Service, *unitControl) {
	t.Helper()
	admin := *vmAdmin
	s := New(Config{
		StateDir: vmState, Policy: &dockeredit.Policy{AllowUISecretRoots: true},
		Lookup: dockeredit.LookupUser, IsAdmin: func(name string) bool { return name == admin },
		HelperSocket: defaultHelperSocket, DockerSocket: defaultDockerSocket,
		Log:   slog.New(slog.NewTextHandler(os.Stdout, nil)),
		Audit: func(e AuditEvent) { t.Logf("info audit %+v", e) },
	})
	s.changesEnabled = true // test binary only; the service stays locked
	unit, ok := s.unit.(*unitControl)
	if !ok {
		t.Fatal("New did not build a unitControl")
	}
	s.Start()
	s.startup.Wait()
	return s, unit
}

// vmConfirm runs the preview and returns the confirmation of its nonce.
func (a vmApply) vmConfirm(t *testing.T, create bool) ConfirmRequest {
	t.Helper()
	p, err := a.s.Preview(t.Context(), a.actor, [32]byte{1},
		PreviewRequest{Path: a.rel, Create: create, Fix: FixMinimal}, &AuditEvent{})
	if err != nil {
		t.Fatalf("preview: %v", errors.Join(err, errors.Unwrap(err)))
	}
	if !p.Releasable || p.ConfirmNonce == "" {
		t.Fatalf("preview not releasable: %+v", p.Findings)
	}
	t.Logf("info planned: %+v", p.Changes)
	return ConfirmRequest{ConfirmNonce: p.ConfirmNonce, ConfirmName: a.rel}
}

// vmDo applies and says how long it took.
func (a vmApply) vmDo(ctx context.Context, t *testing.T, req ConfirmRequest) (*ApplyResult, *Error, AuditEvent, time.Duration) {
	t.Helper()
	var ev AuditEvent
	start := time.Now()
	res, err := a.s.Apply(ctx, a.actor, [32]byte{1}, req, &ev, nil)
	took := time.Since(start)
	var e *Error
	if err != nil && !errors.As(err, &e) {
		t.Fatalf("apply: %v", err)
	}
	stopped := "none"
	if ev.UnitStopped != nil {
		stopped = fmt.Sprint(*ev.UnitStopped)
	}
	t.Logf("info apply took %s: error %v, reason %q, unit stopped %s", took.Round(10*time.Millisecond), err, ev.Reason, stopped)
	return res, e, ev, took
}

// vmRolledBack judges an apply that was broken off and taken back.
func (a vmApply) vmRolledBack(t *testing.T, e *Error, ev AuditEvent, reason string) {
	t.Helper()
	vmCheck(t, e != nil && e.Code == CodeApplyFailed && e.RolledBack != nil && *e.RolledBack,
		"answer", "%v (want %s, rolled back)", e, CodeApplyFailed)
	vmCheck(t, ev.Reason == reason, "reason", "%q (want %q)", ev.Reason, reason)
	vmCheck(t, vmModes(a.dir) == vmOld, "modes", "%s (want the old %s)", vmModes(a.dir), vmOld)
	_, pending := a.s.journal.pendingPlan()
	vmCheck(t, !pending && len(a.s.journal.own(a.actor, vmUID(t, a.actor))) == 0, "journal", "pending %t, no interrupted entry", pending)
	vmCheck(t, len(a.s.store.all()) == 0, "release", "%d stored (want none)", len(a.s.store.all()))
	// The rollback is a second run, started only after a stop and with the
	// first unit gone.
	calls, err := os.ReadFile(vmCalls)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	vmCheck(t, len(lines) == 2 && lines[1] == "run unit_before=inactive", "rollback_after_inactive",
		"starts of the unit: %q", lines)
}

func vmUID(t *testing.T, name string) uint32 {
	t.Helper()
	uid, _, err := dockeredit.LookupUser(name)
	if err != nil {
		t.Fatal(err)
	}
	return uid
}

// vmWaitModes waits until the fixture has the wanted modes.
func vmWaitModes(dir, want string) bool {
	for range 160 {
		if vmModes(dir) == want {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// TestVMInHelper is one case inside the unit; the outer test starts it.
func TestVMInHelper(t *testing.T) {
	phase := *vmPhase
	if phase == "" {
		t.Skip("VM test: started by TestVMFolderUnit only")
	}
	home := homeOf(*vmAdmin)
	name, _, _ := strings.Cut(phase, ".")
	a := vmApply{actor: *vmAdmin, rel: "dockpit-sft-" + name + "/secrets", dir: home + "/dockpit-sft-" + name}
	bin := filepath.Dir(os.Args[0])

	// The control: this process really is in the sandbox of the helper.
	got := vmCreate(home + "/dockpit-sft-probe")
	vmCheck(t, got == "EROFS", "helper_sandbox_home", "writing below the home: %s (want EROFS)", got)
	got = vmCreate("/usr/local/lib/dockpit-sft-probe")
	vmCheck(t, got == "EROFS", "helper_sandbox_system", "writing below /usr: %s (want EROFS)", got)

	if phase == "kill.recover" {
		before := vmActiveState()
		vmCheck(t, before == "active", "unit_survived_the_helper", "%s when the new helper starts (want active)", before)
	}
	a.s, a.unit = vmService(t)
	mode := map[string]string{"apply": "real", "installed": "installed", "output": "flood"}[name]
	if mode == "" {
		mode = "hang"
	}
	a.unit.systemdRun = filepath.Join(bin, vmRunPrefix+mode)

	switch phase {
	case "apply", "installed": // SF-T-16
		a.rel = "dockpit-sft-" + name + "/secrets/neu"
		// The new folder under create and, above it, two modes to fix.
		res, e, ev, _ := a.vmDo(t.Context(), t, a.vmConfirm(t, true))
		vmCheck(t, e == nil && res != nil, "answer", "%v", e)
		vmCheck(t, ev.UnitStopped != nil && *ev.UnitStopped, "unit_inactive", "proven")
		got := vmMode(a.dir) + " " + vmMode(a.dir+"/secrets") + " " + vmMode(a.dir+"/secrets/neu")
		vmCheck(t, got == "0755 0755 0700", "openat2_changes", "modes %s (want 0755 0755 0700, made with openat2 in the unit)", got)
		var st syscall.Stat_t
		err := syscall.Lstat(a.dir+"/secrets/neu", &st)
		vmCheck(t, err == nil && st.Uid == vmUID(t, a.actor), "new_folder_owner", "uid %d", st.Uid)
		_, pending := a.s.journal.pendingPlan()
		vmCheck(t, !pending && len(a.s.store.all()) == 1, "journal_and_release", "pending %t, %d releases", pending, len(a.s.store.all()))

	case "runtime": // SF-T-16, RuntimeMaxSec with the production limits
		_, e, ev, took := a.vmDo(t.Context(), t, a.vmConfirm(t, false))
		vmCheck(t, took >= unitRuntimeMax && took < a.unit.runLimit, "ended_by_the_unit",
			"after %s (want %s to %s, before the limit of the helper)", took, unitRuntimeMax, a.unit.runLimit)
		a.vmRolledBack(t, e, ev, AbortUnitError)

	case "timeout": // SF-T-24
		a.unit.runLimit = 3 * time.Second // below RuntimeMaxSec: the helper stops the unit
		_, e, ev, took := a.vmDo(t.Context(), t, a.vmConfirm(t, false))
		vmCheck(t, took < unitRuntimeMax, "stopped_by_the_helper", "after %s", took)
		a.vmRolledBack(t, e, ev, AbortTimeout)

	case "cancel": // SF-T-24
		req := a.vmConfirm(t, false)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		seen := make(chan bool, 1)
		go func() {
			seen <- vmWaitModes(a.dir, vmPartial)
			cancel()
		}()
		_, e, ev, took := a.vmDo(ctx, t, req)
		vmCheck(t, <-seen, "canceled_after_a_change", "the first mode was changed before")
		vmCheck(t, took < unitRuntimeMax, "stopped_by_the_helper", "after %s", took)
		a.vmRolledBack(t, e, ev, AbortCanceled)

	case "output": // SF-T-24
		_, e, ev, took := a.vmDo(t.Context(), t, a.vmConfirm(t, false))
		vmCheck(t, took < unitRuntimeMax, "stopped_by_the_helper", "after %s", took)
		a.vmRolledBack(t, e, ev, AbortOutputLimit)

	case "nostop": // SF-T-24, "systemctl stop" fails
		a.unit.systemctl = filepath.Join(bin, vmNoStop)
		// Shorter than production, so that the second apply still meets the
		// running unit before RuntimeMaxSec ends it.
		a.unit.runLimit, a.unit.inactiveLimit = 3*time.Second, 2*time.Second
		_, e, ev, _ := a.vmDo(t.Context(), t, a.vmConfirm(t, false))
		vmCheck(t, e != nil && e.Code == CodeApplyFailed && e.RolledBack != nil && !*e.RolledBack && len(e.UndoCommands) > 0,
			"answer", "%v (want not rolled back, with commands)", e)
		vmCheck(t, ev.UnitStopped != nil && !*ev.UnitStopped, "unit_not_proven_inactive", "audit")
		vmCheck(t, vmActiveState() == "active", "unit_still_runs", "%s", vmActiveState())
		vmCheck(t, vmModes(a.dir) == vmPartial, "nothing_followed", "modes %s (want %s: no rollback)", vmModes(a.dir), vmPartial)

		_, e, _, _ = a.vmDo(t.Context(), t, a.vmConfirm(t, false))
		vmCheck(t, e != nil && e.Code == CodeBusy, "second_apply", "%v (want busy)", e)
		vmCheck(t, vmActiveState() == "active", "busy_while_running", "%s", vmActiveState())
		_, pending := a.s.journal.pendingPlan()
		vmCheck(t, pending, "pending_stays", "%t", pending)
		calls, err := os.ReadFile(vmCalls)
		if err != nil {
			t.Fatal(err)
		}
		runs := strings.Count(string(calls), "run unit_before=")
		vmCheck(t, runs == 1 && strings.Contains(string(calls), "stop refused"), "no_second_run", "%d starts:\n%s", runs, calls)

		for range 200 { // RuntimeMaxSec ends the unit
			if s := vmActiveState(); s == "inactive" || s == "failed" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		a.s.applying.Lock()
		closed := a.s.closeEarlierRun()
		a.s.applying.Unlock()
		_, pending = a.s.journal.pendingPlan()
		n := len(a.s.journal.own(a.actor, vmUID(t, a.actor)))
		vmCheck(t, closed && !pending && n == 1, "closed_once_inactive", "closed %t, pending %t, %d interrupted", closed, pending, n)
		vmCheck(t, vmModes(a.dir) == vmPartial, "no_late_rollback", "modes %s", vmModes(a.dir))

	case "kill.run": // SF-T-24, the helper is killed during the run
		req := a.vmConfirm(t, false)
		go func() {
			if vmWaitModes(a.dir, vmPartial) {
				_ = vmNote("kill after a change")
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}()
		a.vmDo(t.Context(), t, req)
		t.Fatal("FAIL apply returned although the helper should have been killed")

	case "kill.recover":
		// Start has run: it stops the unit and moves the plan to interrupted.
		state := vmActiveState()
		vmCheck(t, state == "inactive" || state == "failed", "unit_stopped_at_start", "%s", state)
		_, pending := a.s.journal.pendingPlan()
		own := a.s.journal.own(a.actor, vmUID(t, a.actor))
		vmCheck(t, !pending && len(own) == 1 && len(own[0].Changes) == 3, "interrupted_entry", "pending %t, records %+v", pending, own)
		vmCheck(t, vmModes(a.dir) == vmPartial, "no_automatic_rollback", "modes %s (want %s)", vmModes(a.dir), vmPartial)
		vmCheck(t, len(a.s.store.all()) == 0, "release", "%d stored", len(a.s.store.all()))

	default:
		t.Fatalf("unknown phase %q", phase)
	}
}

// ---- outside, as root without a sandbox ----

// vmReplica is the unit file of the copy of the helper: every line of
// [Service] of the shipped unit, except what starts the helper and what would
// touch an installed Dockpit.
func vmReplica(t *testing.T, shipped []byte) (head, service string) {
	t.Helper()
	section, kept := "", []string{}
	for line := range strings.Lines(string(shipped)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		if section != "[Service]" || line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, `\`) {
			t.Fatalf("unit line with continuation: %s", line)
		}
		switch key, _, _ := strings.Cut(line, "="); key {
		case "EnvironmentFile", "ExecStart", "Restart":
		case "RuntimeDirectory":
			kept = append(kept, "RuntimeDirectory=dockpit-sft-run")
		case "StateDirectory":
			kept = append(kept, "StateDirectory="+vmStateName)
		default:
			kept = append(kept, line)
		}
	}
	for _, want := range []string{"ProtectSystem=strict", "ProtectHome=tmpfs", "BindReadOnlyPaths=-/home",
		"NoNewPrivileges=yes", "RestrictAddressFamilies=AF_UNIX AF_NETLINK", "StateDirectory=" + vmStateName} {
		if !slices.Contains(kept, want) {
			t.Fatalf("precondition: %s is not the shipped dockpit-helper.service: %q is missing", *vmUnitFile, want)
		}
	}
	return "[Unit]\nDescription=Dockpit VM test SF-T-16/-24\nRequiresMountsFor=/home\n\n[Service]\nType=oneshot\nTimeoutStartSec=90\n",
		strings.Join(kept, "\n") + "\n"
}

// vmLeftovers judges that nothing of the folder unit is left.
func vmLeftovers(t *testing.T) {
	t.Helper()
	show, err := exec.Command(systemctlPath, "show", "-p", "LoadState", "-p", "ActiveState", unitName+".service").Output()
	got := strings.Fields(string(show))
	slices.Sort(got)
	vmCheck(t, err == nil && slices.Equal(got, []string{"ActiveState=inactive", "LoadState=not-found"}),
		"no_unit_left", "%q %v", got, err)
	list, err := exec.Command(systemctlPath, "list-units", "--all", "--no-legend", unitName+"*").Output()
	vmCheck(t, err == nil && len(bytes.TrimSpace(list)) == 0, "no_unit_listed", "%q %v", list, err)
	_, err = os.Lstat("/sys/fs/cgroup/system.slice/" + unitName + ".service")
	vmCheck(t, errors.Is(err, fs.ErrNotExist), "no_cgroup_left", "%v", err)
	var procs []string
	cmdlines, err := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range cmdlines {
		data, rerr := os.ReadFile(p) // a process may end meanwhile
		if rerr == nil && (bytes.Contains(data, []byte(vmWorkerBin)) || bytes.Contains(data, []byte("folder-worker"))) {
			procs = append(procs, p)
		}
	}
	vmCheck(t, err == nil && len(procs) == 0, "no_worker_process_left", "%q", procs)
}

func TestVMFolderUnit(t *testing.T) {
	if *vmUnitFile == "" {
		t.Skip("VM test: needs -vm.admin and -vm.unit, see docs/vm/sf-t-16-24.md")
	}
	h := vmPrepare(t)
	shipped, err := os.ReadFile(*vmUnitFile)
	if err != nil {
		t.Fatalf("precondition: %v", err)
	}
	head, service := vmReplica(t, shipped)
	t.Logf("info sandbox of the replica:\n%s", service)
	for _, p := range []string{vmState, vmUnitPath} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("precondition: %s exists (rest of an aborted run, see the manual)", p)
		}
	}

	bin := vmTempDir(t, "/usr/local/lib", "dockpit-sft-*")
	self, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(bin, "sft.test")
	for _, name := range []string{"sft.test", vmWorkerBin, vmNoStop,
		vmRunPrefix + "real", vmRunPrefix + "installed", vmRunPrefix + "hang", vmRunPrefix + "flood"} {
		vmWrite(t, filepath.Join(bin, name), self, 0o755)
	}
	outDir := vmTempDir(t, "/run", "dockpit-sft-out-*")
	output := filepath.Join(outDir, "output")

	// asAdmin runs the fixture tool; root writes nothing into the home.
	asAdmin := func(t *testing.T, args ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, vmWorkerBin), args...)
		cmd.Env, cmd.Dir = []string{}, "/"
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: h.uid, Gid: h.gid, Groups: h.groups}}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("as %s: %v: %v: %s", *vmAdmin, args, err, out)
		}
	}
	systemctl := func(t *testing.T, args ...string) error {
		t.Helper()
		out, err := exec.Command(systemctlPath, args...).CombinedOutput()
		if len(out) > 0 {
			t.Logf("info systemctl %s: %s", strings.Join(args, " "), out)
		}
		return err
	}
	// start runs one phase in the replica and returns its output.
	start := func(t *testing.T, phase string) (string, error) {
		t.Helper()
		unit := head + service + fmt.Sprintf(
			"ExecStart=%s -test.run ^TestVMInHelper$$ -test.v -vm.admin %s -vm.phase %s\nStandardOutput=truncate:%s\nStandardError=inherit\n",
			inner, *vmAdmin, phase, output)
		if err := os.WriteFile(vmUnitPath, []byte(unit), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := systemctl(t, "daemon-reload"); err != nil {
			t.Fatal(err)
		}
		_ = systemctl(t, "reset-failed", vmUnit) // fails without an earlier failure
		err := systemctl(t, "start", vmUnit)
		out, rerr := os.ReadFile(output)
		if rerr != nil {
			t.Errorf("output of the unit: %v", rerr)
		}
		t.Logf("output of %s in the unit:\n%s", phase, out)
		return string(out), err
	}
	t.Cleanup(func() {
		_ = exec.Command(systemctlPath, "stop", vmUnit, unitName+".service").Run() // not loaded is fine
		if err := os.Remove(vmUnitPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("cleanup: %v", err)
		}
		if err := os.RemoveAll(vmState); err != nil {
			t.Errorf("cleanup: %v", err)
		}
		_ = exec.Command(systemctlPath, "daemon-reload").Run()
		_ = exec.Command(systemctlPath, "reset-failed", vmUnit).Run()
	})

	// one is a case of one phase; fixture says whether its folder is made.
	one := func(name string, fixture bool) {
		t.Run(name, func(t *testing.T) {
			dir := h.home + "/dockpit-sft-" + name
			if err := os.RemoveAll(vmState); err != nil {
				t.Fatal(err)
			}
			if fixture {
				asAdmin(t, "fixture", dir)
				t.Cleanup(func() { asAdmin(t, "clean", dir) })
			}
			out, err := start(t, name)
			vmCheck(t, err == nil && strings.Contains(out, "--- PASS: TestVMInHelper"), name, "in the unit: %v", err)
			vmLeftovers(t)
		})
	}

	t.Run("home_filesystem", func(t *testing.T) {
		var home, root syscall.Stat_t
		if err := errors.Join(syscall.Stat("/home", &home), syscall.Stat("/", &root)); err != nil {
			t.Fatal(err)
		}
		vmCheck(t, home.Dev != root.Dev, "home_own_filesystem", "device of /home %d, of / %d", home.Dev, root.Dev)
	})
	one("apply", true)
	if info, err := os.Stat(vmPackaged); err == nil && info.Mode().IsRegular() {
		one("installed", true)
	} else {
		t.Run("installed", func(t *testing.T) {
			t.Errorf("FAIL installed: %s is missing; install the package of this state first, see the manual", vmPackaged)
		})
	}
	since := fmt.Sprintf("@%d", time.Now().Unix())
	one("runtime", true)
	journal, err := exec.Command("/usr/bin/journalctl", "--no-pager", "--since", since, "-u", unitName+".service").CombinedOutput()
	vmCheck(t, err == nil && bytes.Contains(journal, []byte("runtime time limit")), "RuntimeMaxSec_in_journal",
		"%v\n%s", err, journal)
	for _, name := range []string{"timeout", "cancel", "output", "nostop"} {
		one(name, true)
	}

	t.Run("kill", func(t *testing.T) {
		dir := h.home + "/dockpit-sft-kill"
		if err := os.RemoveAll(vmState); err != nil {
			t.Fatal(err)
		}
		asAdmin(t, "fixture", dir)
		t.Cleanup(func() { asAdmin(t, "clean", dir) })
		out, err := start(t, "kill.run")
		vmCheck(t, !strings.Contains(out, "FAIL") && strings.Contains(out, "PASS helper_sandbox_home"), "before_the_kill",
			"no failed check in the unit")
		result, rerr := exec.Command(systemctlPath, "show", "-p", "Result", "--value", vmUnit).Output()
		vmCheck(t, err != nil && rerr == nil && strings.TrimSpace(string(result)) == "signal", "helper_killed",
			"start: %v, result %q", err, bytes.TrimSpace(result))
		state := vmActiveState()
		vmCheck(t, state == "active", "unit_outlives_the_helper", "%s (want active)", state)
		_, perr := os.Lstat(filepath.Join(vmState, pendingName))
		vmCheck(t, perr == nil, "pending_stays", "%v", perr)
		out, err = start(t, "kill.recover")
		vmCheck(t, err == nil && strings.Contains(out, "--- PASS: TestVMInHelper"), "recover", "in the unit: %v", err)
		vmLeftovers(t)
	})
}
