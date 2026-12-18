//go:build vm && linux

package secretfolder

// VM test SF-T-15 and SF-T-31 (spec docs/specs/stack-folders.md §14, manual
// docs/vm/sf-t-31.md). It runs as root on a disposable VM only. As a _test.go
// file behind a build tag it is in no release binary and in no package.
//
// The folder unit is started by the production code ([New], [unitControl.run],
// [unitControl.args]). Only the program behind "--" is swapped: unitControl
// calls a copy of this binary instead of systemd-run (the shim), which records
// what it was given and then execs the real systemd-run with the same
// arguments and a probe in place of the worker.

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var vmAdmin = flag.String("vm.admin", "", "admin account of the disposable VM (home /home/<name>, group docker)")

// Names under which the copies of this binary act, and their arguments.
const (
	vmShimRun   = "systemd-run-shim"
	vmShimCtl   = "systemctl-shim"
	vmProbe     = "dockpit-sft31-probe"
	vmSandbox   = "sft31-probe"   // inside the unit
	vmControl   = "sft31-control" // as the admin, without a sandbox
	vmCanaryEnv = "DOCKPIT_SFT31_CANARY"
)

// The same numbers on amd64 and arm64.
const (
	sysIOURingSetup    = 425
	sysIOURingEnter    = 426
	sysIOURingRegister = 427
)

// vmParams is what the copies need; it lies next to them in params.json.
type vmParams struct {
	Probe    string   // path of the probe binary
	CallLog  string   // environment and arguments of the calls
	Stderr   string   // stderr of systemd-run and the probe
	Report   string   // where the probe in the unit writes its observations
	Go       string   // the probe waits for this file before it ends
	Nodes    []string // paths to stat
	Connect  []string // sockets to connect to
	Foreign  string   // canary in a foreign home
	Tmp      string   // canary in /tmp
	Writable string   // directory of the admin outside the home
	EtcFile  string   // file that must not be creatable
}

// vmCall is one call of a shim.
type vmCall struct {
	Program string
	Environ string // raw /proc/self/environ
	Args    []string
}

// TestMain turns a copy of the binary into a shim or the probe.
func TestMain(m *testing.M) {
	switch name := filepath.Base(os.Args[0]); name {
	case vmShimRun, vmShimCtl:
		os.Exit(vmShim(name))
	case vmProbe:
		os.Exit(vmProbeMain())
	default:
		vmApplyRole(name) // SF-T-16/-24; returns for any other name
	}
	os.Exit(m.Run())
}

func vmReadParams() (vmParams, error) {
	var p vmParams
	data, err := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), "params.json"))
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal(data, &p)
}

// vmShim records the call and execs the real program. For systemd-run it
// replaces the worker behind "--" with the probe and nothing else.
func vmShim(name string) int {
	environ, envErr := os.ReadFile("/proc/self/environ")
	p, err := vmReadParams()
	if err = errors.Join(envErr, err); err != nil {
		fmt.Fprintln(os.Stderr, "shim:", err)
		return 97
	}
	args := slices.Clone(os.Args[1:])
	line, err := json.Marshal(vmCall{Program: name, Environ: string(environ), Args: args})
	if err != nil {
		return 97
	}
	log, err := os.OpenFile(p.CallLog, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return 97
	}
	_, werr := log.Write(append(line, '\n'))
	if errors.Join(werr, log.Close()) != nil {
		return 97
	}
	program := systemctlPath
	if name == vmShimRun {
		program = systemdRunPath
		n := len(args)
		if n < 3 || args[n-3] != "--" || args[n-2] != workerPath || args[n-1] != "folder-worker" {
			fmt.Fprintln(os.Stderr, "shim: unexpected end of the arguments")
			return 97
		}
		args = append(args[:n-2], p.Probe, vmSandbox)
		// Production keeps only a size limit of stderr; keep it to see why
		// a start failed.
		f, err := os.OpenFile(p.Stderr, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil || syscall.Dup3(int(f.Fd()), 2, 0) != nil {
			return 97
		}
	}
	err = syscall.Exec(program, append([]string{program}, args...), os.Environ())
	fmt.Fprintln(os.Stderr, "shim: exec:", err)
	return 97
}

// vmProbeMain runs the observations. In the unit it speaks the worker
// protocol, so that the production code sees a normal run.
func vmProbeMain() int {
	p, err := vmReadParams()
	if err != nil || len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "probe: parameters:", err)
		return 2
	}
	if os.Args[1] == vmControl {
		if err := json.NewEncoder(os.Stdout).Encode(vmObserve(p)); err != nil {
			return 1
		}
		return 0
	}
	if _, err := io.WriteString(os.Stdout, workerReady); err != nil {
		return 1
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(os.Stdin, maxPlanBytes)); err != nil {
		return 1
	}
	data, err := json.Marshal(vmObserve(p))
	if err == nil {
		err = os.WriteFile(p.Report+".tmp", data, 0o600)
	}
	if err == nil {
		err = os.Rename(p.Report+".tmp", p.Report)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "probe: report:", err)
		return 1
	}
	// Stay until the test has looked at the running unit.
	for range 100 {
		if _, err := os.Lstat(p.Go); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := io.WriteString(os.Stdout, resultLine(resultOK)); err != nil {
		return 1
	}
	return 0
}

// vmErr names the result of a system call.
func vmErr(err error) string {
	if err == nil {
		return "ok"
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err.Error()
	}
	for e, name := range map[syscall.Errno]string{
		syscall.EPERM: "EPERM", syscall.EACCES: "EACCES", syscall.EAFNOSUPPORT: "EAFNOSUPPORT",
		syscall.ENOENT: "ENOENT", syscall.EROFS: "EROFS", syscall.EBADF: "EBADF",
		syscall.ENOSYS: "ENOSYS", syscall.EINVAL: "EINVAL", syscall.ECONNREFUSED: "ECONNREFUSED",
	} {
		if errno == e {
			return name
		}
	}
	return errno.Error()
}

// vmNode identifies what is at path: device, inode and permissions.
func vmNode(path string) string {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return vmErr(err)
	}
	return fmt.Sprintf("%d:%d:%04o", uint64(st.Dev), st.Ino, st.Mode&0o7777)
}

func vmCreate(path string) string {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return vmErr(err)
	}
	f.Close()
	return vmErr(os.Remove(path))
}

func vmRead(path string) string {
	_, err := os.ReadFile(path)
	return vmErr(err)
}

// vmObserve records what the current process can do. It judges nothing and
// changes nothing but the two files it tries to create.
func vmObserve(p vmParams) map[string]string {
	o := map[string]string{"uid": strconv.Itoa(os.Getuid())}

	groups, err := os.Getgroups()
	slices.Sort(groups)
	o["groups"] = fmt.Sprint(groups)
	if err != nil {
		o["groups"] = vmErr(err)
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		o["status"] = vmErr(err)
	}
	for line := range strings.Lines(string(status)) {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "NoNewPrivs", "Seccomp", "CapEff", "CapBnd", "CapAmb":
			o[key] = strings.TrimSpace(value)
		}
	}

	var params [15]uint64 // struct io_uring_params, 120 bytes
	fd, _, errno := syscall.Syscall(sysIOURingSetup, 1, uintptr(unsafe.Pointer(&params)), 0)
	o["io_uring_setup"] = "ok"
	if errno != 0 {
		o["io_uring_setup"] = vmErr(errno)
	} else {
		syscall.Close(int(fd))
	}
	// On no descriptor: only whether the filter or the kernel answers.
	for name, nr := range map[string]uintptr{"io_uring_enter": sysIOURingEnter, "io_uring_register": sysIOURingRegister} {
		_, _, errno := syscall.Syscall6(nr, ^uintptr(0), 0, 0, 0, 0, 0)
		o[name] = "ok"
		if errno != 0 {
			o[name] = vmErr(errno)
		}
	}

	socket := func(domain, typ int) (int, error) {
		return syscall.Socket(domain, typ|syscall.SOCK_CLOEXEC, 0)
	}
	for name, s := range map[string][2]int{
		"socket_AF_UNIX":    {syscall.AF_UNIX, syscall.SOCK_STREAM},
		"socket_AF_INET":    {syscall.AF_INET, syscall.SOCK_STREAM},
		"socket_AF_INET6":   {syscall.AF_INET6, syscall.SOCK_STREAM},
		"socket_AF_NETLINK": {syscall.AF_NETLINK, syscall.SOCK_RAW},
	} {
		fd, err := socket(s[0], s[1])
		o[name] = vmErr(err)
		if err == nil {
			syscall.Close(fd)
		}
	}
	for _, path := range p.Connect {
		fd, err := socket(syscall.AF_UNIX, syscall.SOCK_STREAM)
		if err == nil {
			err = syscall.Connect(fd, &syscall.SockaddrUnix{Name: path})
			syscall.Close(fd)
		}
		o["connect:"+path] = vmErr(err)
	}
	for _, path := range p.Nodes {
		o["node:"+path] = vmNode(path)
	}

	o["read_foreign_home"] = vmRead(p.Foreign)
	o["read_tmp"] = vmRead(p.Tmp)
	var homes []string
	entries, err := os.ReadDir("/home")
	for _, e := range entries {
		homes = append(homes, e.Name())
	}
	o["homes"] = strings.Join(homes, ",")
	if err != nil {
		o["homes"] = vmErr(err)
	}
	o["write_etc"] = vmCreate(p.EtcFile)
	o["write_outside_home"] = vmCreate(filepath.Join(p.Writable, "written"))

	dev, err := os.ReadFile("/proc/self/net/dev")
	var interfaces []string
	for line := range strings.Lines(string(dev)) {
		if name, _, ok := strings.Cut(line, ":"); ok {
			interfaces = append(interfaces, strings.TrimSpace(name))
		}
	}
	slices.Sort(interfaces)
	o["interfaces"] = strings.Join(interfaces, ",")
	if err != nil {
		o["interfaces"] = vmErr(err)
	}

	var names []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	slices.Sort(names)
	o["env_names"] = strings.Join(names, ",")
	return o
}

// vmHost is the prepared VM of one run.
type vmHost struct {
	uid, gid, dockerGID uint32
	groups              []uint32
	home                string
}

func vmPrepare(t *testing.T) vmHost {
	t.Helper()
	if *vmAdmin == "" {
		t.Skip("VM test: needs -vm.admin, see docs/vm")
	}
	if os.Geteuid() != 0 {
		t.Fatal("precondition: run as root on a disposable VM")
	}
	if info, err := os.Lstat(sdBootedDir); err != nil || !info.IsDir() {
		t.Fatal("precondition: systemd is not PID 1")
	}
	u, err := user.Lookup(*vmAdmin)
	if err != nil {
		t.Fatalf("precondition: %v", err)
	}
	number := func(s string) uint32 {
		n, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		return uint32(n)
	}
	h := vmHost{uid: number(u.Uid), gid: number(u.Gid), home: homeOf(u.Username)}
	if h.uid < minUID || u.HomeDir != h.home {
		t.Fatalf("precondition: admin needs UID >= %d and home %s, has %d and %s", minUID, h.home, h.uid, u.HomeDir)
	}
	if info, err := os.Lstat(h.home); err != nil || !info.IsDir() {
		t.Fatalf("precondition: %s is no directory", h.home)
	}
	docker, err := user.LookupGroup("docker")
	if err != nil {
		t.Fatalf("precondition: %v (apt install docker.io)", err)
	}
	h.dockerGID = number(docker.Gid)
	ids, err := u.GroupIds()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		h.groups = append(h.groups, number(id))
	}
	if !slices.Contains(h.groups, h.dockerGID) {
		t.Fatalf("precondition: %s is not in group docker (usermod -aG docker %s)", u.Username, u.Username)
	}
	if info, err := os.Stat(defaultDockerSocket); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("precondition: %s is no socket; is Docker running?", defaultDockerSocket)
	}
	if !newUnitControl(defaultHelperSocket, defaultDockerSocket).isInactive(t.Context()) {
		t.Fatalf("precondition: %s.service is not inactive; it is not touched", unitName)
	}
	return h
}

// vmTempDir makes a directory of its own with mode 0755 and removes it at the
// end. Its parent must not be writable for the admin; see vmExchange else.
func vmTempDir(t *testing.T, parent, pattern string) string {
	t.Helper()
	dir, err := os.MkdirTemp(parent, pattern)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	d := vmOpenDir(t, dir)
	defer d.Close()
	if err := d.Chmod(0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// vmOpenDir opens a directory without following a symlink.
func vmOpenDir(t *testing.T, path string) *os.File {
	t.Helper()
	d, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// vmExchange makes the directory below the home of the admin in which probe and
// test meet. The admin controls the home and can put anything, a symlink
// included, in place of the directory at any time. So root uses the descriptor
// only: for owner and mode, and for every file in it.
func vmExchange(t *testing.T, h vmHost) (*os.File, string) {
	t.Helper()
	dir, err := os.MkdirTemp(h.home, "dockpit-sft31-*")
	if err != nil {
		t.Fatal(err)
	}
	d := vmOpenDir(t, dir)
	t.Cleanup(func() {
		defer d.Close()
		// Only the known files and only an empty directory, never a tree
		// whose content the admin chooses.
		for _, name := range []string{"report", "report.tmp", "go"} {
			err := syscall.Unlinkat(int(d.Fd()), name)
			if err != nil && !errors.Is(err, syscall.ENOENT) {
				t.Errorf("cleanup: %s: %v", name, err)
			}
		}
		if err := syscall.Rmdir(dir); err != nil {
			t.Errorf("cleanup: %s: %v", dir, err)
		}
	})
	var st syscall.Stat_t
	if err := syscall.Fstat(int(d.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	if int(st.Uid) != os.Geteuid() {
		t.Fatalf("%s is not the directory just made", dir)
	}
	if err := errors.Join(d.Chmod(0o700), d.Chown(int(h.uid), int(h.gid))); err != nil {
		t.Fatal(err)
	}
	return d, dir
}

// vmOpenAt opens name in the directory dir without following a symlink.
func vmOpenAt(dir *os.File, name string, flags int, mode uint32) (*os.File, error) {
	fd, err := syscall.Openat(int(dir.Fd()), name, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, mode)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// vmReadReport returns the report of the probe, or nil while there is none.
// The admin chooses what lies there: only a regular file of its own with one
// link is read, up to a limit.
func vmReadReport(dir *os.File, uid uint32) ([]byte, error) {
	f, err := vmOpenAt(dir, "report", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return nil, err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Uid != uid || st.Nlink != 1 {
		return nil, errors.New("report is not a plain file of the admin")
	}
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

// vmWrite makes a new file with mode in a directory only root can write to.
func vmWrite(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(data)
	// On the descriptor; the umask of root does not count.
	if err = errors.Join(err, f.Chmod(mode), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// vmListen listens on a new socket anyone may connect to.
func vmListen(t *testing.T, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() }) // removes the socket
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
}

func TestVMSandbox(t *testing.T) {
	h := vmPrepare(t)
	// For the control "the environment of the call is empty": the test itself
	// has one, with this variable in it.
	t.Setenv(vmCanaryEnv, "1")

	// The default sockets must exist, or "not reachable" would mean nothing.
	defaultDir := filepath.Dir(defaultHelperSocket)
	if _, err := os.Lstat(defaultDir); errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(defaultDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Remove(defaultDir); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		})
		t.Logf("note: %s was missing (no dockpit installed), an empty stand-in is used", defaultDir)
	}

	t.Run("default_sockets", func(t *testing.T) {
		vmRun(t, h, defaultHelperSocket, defaultDockerSocket)
	})
	t.Run("other_sockets", func(t *testing.T) {
		helper := filepath.Join(vmTempDir(t, "/run", "dockpit-sft31-h-*"), "helper.sock")
		docker := filepath.Join(vmTempDir(t, "/run", "dockpit-sft31-d-*"), "docker.sock")
		vmListen(t, helper)
		vmListen(t, docker)
		vmRun(t, h, helper, docker)
	})
}

// vmRun starts the folder unit once with the given socket configuration and
// judges it against the same observations without a sandbox.
func vmRun(t *testing.T, h vmHost, helperSocket, dockerSocket string) {
	// The same way as in the helper: Config -> New -> unit.
	unit, ok := New(Config{StateDir: t.TempDir(), HelperSocket: helperSocket, DockerSocket: dockerSocket}).unit.(*unitControl)
	if !ok {
		t.Fatal("New did not build a unitControl")
	}
	args, err := unit.args(*vmAdmin)
	if err != nil {
		t.Fatalf("production argv: %v", err)
	}
	hidden, err := unit.inaccessible(*vmAdmin)
	if err != nil {
		t.Fatal(err)
	}

	// Not below /tmp or /home, which the unit does not see, and not below
	// /run, which Debian mounts noexec.
	bin := vmTempDir(t, "/usr/local/lib", "dockpit-sft31-*")
	self, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{vmShimRun, vmShimCtl, vmProbe} {
		vmWrite(t, filepath.Join(bin, name), self, 0o755)
	}
	exchange, exchangeDir := vmExchange(t, h)
	// bin belongs to root, so the admin cannot replace writable.
	writable := filepath.Join(bin, "writable")
	if err := os.Mkdir(writable, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Lchown(writable, int(h.uid), int(h.gid)); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(vmTempDir(t, "/home", "dockpit-sft31-fremd-*"), "canary")
	vmWrite(t, foreign, []byte("canary\n"), 0o644)
	tmp := filepath.Join(vmTempDir(t, "/tmp", "dockpit-sft31-*"), "canary")
	vmWrite(t, tmp, []byte("canary\n"), 0o644)

	p := vmParams{
		Probe:   filepath.Join(bin, vmProbe),
		CallLog: filepath.Join(bin, "calls"), Stderr: filepath.Join(bin, "stderr"),
		Report: filepath.Join(exchangeDir, "report"), Go: filepath.Join(exchangeDir, "go"),
		Nodes:   slices.Clone(hidden),
		Connect: []string{helperSocket, dockerSocket},
		Foreign: foreign, Tmp: tmp, Writable: writable,
		EtcFile: "/etc/" + filepath.Base(bin),
	}
	if defaultDockerSocket != dockerSocket {
		p.Connect = append(p.Connect, defaultDockerSocket)
	}
	params, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	vmWrite(t, filepath.Join(bin, "params.json"), params, 0o644)
	// Only if the sandbox failed could it be left.
	t.Cleanup(func() { _ = os.Remove(p.EtcFile) })

	host := map[string]string{}
	for _, path := range hidden {
		host[path] = vmNode(path)
	}

	// Without a sandbox: the same program as the admin with its groups.
	ctl := exec.CommandContext(t.Context(), p.Probe, vmControl)
	ctl.Env = []string{}
	ctl.Dir = "/"
	ctl.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: h.uid, Gid: h.gid, Groups: h.groups}}
	var ctlOut, ctlErr bytes.Buffer
	ctl.Stdout, ctl.Stderr = &ctlOut, &ctlErr
	if err := ctl.Run(); err != nil {
		t.Fatalf("control: %v: %s", err, ctlErr.String())
	}
	var without map[string]string
	if err := json.Unmarshal(ctlOut.Bytes(), &without); err != nil {
		t.Fatalf("control report: %v", err)
	}

	// In the unit: started, watched and ended by the production code.
	unit.systemdRun = filepath.Join(bin, vmShimRun)
	unit.systemctl = filepath.Join(bin, vmShimCtl)
	plan := workerPlan{User: *vmAdmin, UID: h.uid, Path: "sft31", Changes: []plannedChange{
		{Op: opChmod, Name: []byte("sft31"), Dev: 1, Ino: 1, OldMode: 0o775, NewMode: 0o755},
	}} // the probe reads and ignores it
	done := make(chan unitOutcome, 1)
	ctx := t.Context()
	go func() { done <- unit.run(ctx, plan) }()

	var report []byte
	var out unitOutcome
	ended := false
	for !ended && report == nil {
		select {
		case out = <-done:
			ended = true
		case <-time.After(50 * time.Millisecond):
		}
		if report, err = vmReadReport(exchange, h.uid); err != nil {
			t.Fatalf("report: %v", err)
		}
	}
	var properties, score string
	if !ended {
		show, err := exec.Command(systemctlPath, "--no-ask-password", "show", "-p", "InaccessiblePaths",
			"-p", "RestrictAddressFamilies", "-p", "User", unitName+".service").CombinedOutput()
		if err != nil {
			t.Errorf("systemctl show: %v", err)
		}
		properties = string(show)
		analyze, err := exec.Command("/usr/bin/systemd-analyze", "security", "--no-pager", unitName+".service").Output()
		if err != nil {
			score = "not available: " + err.Error()
		}
		for line := range strings.Lines(string(analyze)) {
			if strings.Contains(line, "Overall exposure level") {
				score = strings.TrimSpace(line)
			}
		}
		release, err := vmOpenAt(exchange, "go", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			t.Errorf("release the probe: %v", err)
		} else {
			release.Close()
		}
		out = <-done
	}
	stderr, _ := os.ReadFile(p.Stderr)
	if report == nil {
		t.Fatalf("FAIL no report from the unit: run error %v, exit %v\nstderr:\n%s", out.err, out.exit, stderr)
	}
	var within map[string]string
	if err := json.Unmarshal(report, &within); err != nil {
		t.Fatalf("report: %v", err)
	}

	check := func(ok bool, name, format string, a ...any) {
		t.Helper()
		line := name + ": " + fmt.Sprintf(format, a...)
		if ok {
			t.Log("PASS " + line)
		} else {
			t.Error("FAIL " + line)
		}
	}
	// expect judges one observation; an empty want for the control means any
	// value but the one of the unit.
	expect := func(name, control, sandbox string) {
		t.Helper()
		ok := within[name] == sandbox && without[name] != sandbox && (control == "" || without[name] == control)
		check(ok, name, "without sandbox %q, in the unit %q (want %q)", without[name], within[name], sandbox)
	}

	check(out.err == nil && out.exit == nil && out.result == resultOK && out.sent && out.inactive,
		"run", "error %v, exit %v, result %q, sent %t, inactive %t", out.err, out.exit, out.result, out.sent, out.inactive)

	uid := strconv.Itoa(int(h.uid))
	check(without["uid"] == uid && within["uid"] == uid, "uid", "%s / %s", without["uid"], within["uid"])
	docker := strconv.Itoa(int(h.dockerGID))
	inGroup := func(list string) bool { return slices.Contains(strings.Fields(strings.Trim(list, "[]")), docker) }
	check(inGroup(without["groups"]) && inGroup(within["groups"]), "group_docker_inherited",
		"gid %s in %s / %s", docker, without["groups"], within["groups"])

	// SF-T-31.
	expect("io_uring_setup", "ok", "EPERM")
	expect("io_uring_enter", "", "EPERM")
	expect("io_uring_register", "", "EPERM")
	// SF-T-15.
	for _, family := range []string{"AF_UNIX", "AF_INET", "AF_INET6", "AF_NETLINK"} {
		expect("socket_"+family, "ok", "EAFNOSUPPORT")
	}
	for _, path := range p.Connect {
		name := "connect:" + path
		// The real helper socket is closed to the admin anyway: its path is
		// judged below.
		if path == defaultHelperSocket {
			t.Logf("info %s: without sandbox %q, in the unit %q", name, without[name], within[name])
			continue
		}
		expect(name, "ok", "EAFNOSUPPORT")
	}
	var listed []string // entries of InaccessiblePaths, compared as a whole
	for line := range strings.Lines(properties) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "InaccessiblePaths="); ok {
			listed = strings.Fields(value)
		}
	}
	for _, path := range hidden {
		name := "node:" + path
		before, inside := without[name], within[name]
		parts, outer := strings.Split(inside, ":"), strings.Split(host[path], ":")
		covered := inside == "EACCES" || inside == "ENOENT" ||
			len(parts) == 3 && len(outer) == 3 && parts[2] == "0000" && (parts[0] != outer[0] || parts[1] != outer[1])
		// A path inside a hidden directory the admin cannot enter proves
		// nothing by itself.
		visible := len(outer) == 3 && before == host[path]
		check(visible && covered, name, "host %s, without sandbox %s, in the unit %s (want hidden)", host[path], before, inside)
		check(slices.Contains(listed, "-"+path), "property:"+path, "InaccessiblePaths of the running unit")
	}
	expect("read_foreign_home", "ok", "ENOENT")
	others := strings.Split(without["homes"], ",")
	check(len(others) > 1 && within["homes"] == *vmAdmin, "home_list",
		"without sandbox %q, in the unit %q (want only %q)", without["homes"], within["homes"], *vmAdmin)
	expect("read_tmp", "ok", "ENOENT")
	expect("write_etc", "EACCES", "EROFS")
	expect("write_outside_home", "ok", "EROFS")
	check(without["interfaces"] != "lo" && within["interfaces"] == "lo", "network_interfaces",
		"without sandbox %q, in the unit %q (want lo)", without["interfaces"], within["interfaces"])
	expect("NoNewPrivs", "0", "1")
	expect("Seccomp", "0", "2")
	expect("CapBnd", "", "0000000000000000")
	for _, name := range []string{"CapEff", "CapAmb"} {
		check(within[name] == "0000000000000000", name, "in the unit %q", within[name])
	}

	// SF-T-31: the environment of the calls. settle also makes the production
	// code call "stop", which a good run does not need.
	check(unit.settle(), "settle", "stop and state of the ended unit")
	calls, err := os.ReadFile(p.CallLog)
	if err != nil {
		t.Fatal(err)
	}
	seen, dirty := map[string]int{}, map[string]bool{}
	for line := range strings.Lines(string(calls)) {
		var c vmCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("call log: %v", err)
		}
		kind := c.Program
		if kind == vmShimCtl && len(c.Args) > 1 {
			kind = "systemctl " + c.Args[1]
		}
		seen[kind]++
		if c.Environ != "" {
			dirty[kind] = true
			check(false, "environment:"+kind, "not empty: %q", c.Environ)
		}
		if c.Program == vmShimRun {
			check(slices.Equal(c.Args, args), "argv", "systemd-run got the production argv:\n%s", strings.Join(c.Args, " "))
		}
	}
	for _, kind := range []string{vmShimRun, "systemctl show", "systemctl stop"} {
		if !dirty[kind] { // else it has its FAIL already
			check(seen[kind] > 0, "environment:"+kind, "%d calls, each with an empty environment", seen[kind])
		}
	}
	check(!slices.Contains(strings.Split(within["env_names"], ","), vmCanaryEnv), "environment_in_unit",
		"variables set by systemd only: %s", within["env_names"])

	t.Logf("info %s", strings.ReplaceAll(strings.TrimSpace(properties), "\n", "\ninfo "))
	t.Logf("info systemd-analyze security %s.service: %s (target at most 3.0)", unitName, score)
	if t.Failed() && len(stderr) > 0 {
		t.Logf("stderr:\n%s", stderr)
	}
}
