package compose

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// probe is a checker below a temporary "/" in which everything belongs to root
// unless stats says otherwise.
type probe struct {
	*checker
	t     *testing.T
	stats map[string]func(*fileStat)
}

func newProbe(t *testing.T, versionScript string) *probe {
	t.Helper()
	base, err := os.MkdirTemp("", "c") // short: a socket path has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	p := &probe{t: t, stats: map[string]func(*fileStat){}}
	p.checker = newChecker("/run/docker.sock")
	p.base = base
	p.lstat = func(name string) (fileStat, error) {
		st, err := lstat(name)
		logical := "/" + strings.TrimPrefix(strings.TrimPrefix(name, base), "/")
		st.uid, st.gid = 0, 999
		if change := p.stats[logical]; change != nil {
			change(&st)
		}
		return st, err
	}
	p.hostReady = func(context.Context) error { return nil }
	for _, d := range []string{"usr/libexec/docker/cli-plugins", "run"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.install(composeBinary, versionScript)
	l, err := net.Listen("unix", p.real("/run/docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if err := os.Chmod(p.real("/run/docker.sock"), 0o660); err != nil {
		t.Fatal(err)
	}
	return p
}

// install writes a new file in place of the binary, as a package update does.
func (p *probe) install(logical, script string) {
	p.t.Helper()
	tmp := p.real(logical) + ".new"
	if err := os.WriteFile(tmp, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(tmp, 0o755), os.Rename(tmp, p.real(logical))); err != nil {
		p.t.Fatal(err)
	}
}

func prints(version string) string { return "echo '" + version + "'" }

// SC-T-18: versions.
func TestVersions(t *testing.T) {
	for out, want := range map[string]bool{
		"2.30.2": true, "v2.40.0": true, "5.8.0": true, "2.32.4+ds1-1": true, "3.0.0": true, "2.31.0": true,
		"2.30.2~ds1": true,
		"2.29.9":     false, "2.30.1": false, "1.29.2": false, "2.30.2-rc.1": false, "2.31.0-beta": false,
		"v2.31.0-alpha.1": false, "": false, "garbage": false, "2.30": false, "2.30.2 x": false,
		"2.30.2\nx": false, "99999999999999999999.0.0": false, strings.Repeat("2", 200): false,
	} {
		p := newProbe(t, "printf '%s\\n' '"+out+"'")
		got := p.check(t.Context())
		if got.OK != want || !want && got.Reason != ReasonOutdated {
			t.Errorf("version %q: %+v, want ok %t", out, got, want)
		}
	}
}

// SC-T-18: every condition, their order and the fixed environment.
func TestAvailability(t *testing.T) {
	ok := newProbe(t, `[ "$#$1$2" = "2version--short" ] && [ -z "$HOME$USER" ] && [ "$PWD" = / ] && echo 2.30.2`)
	if got := ok.check(t.Context()); got != (Availability{OK: true, Version: "2.30.2", MinVersion: "2.30.2"}) {
		t.Fatalf("check = %+v", got)
	}
	uid := func(st *fileStat) { st.uid = 1000 }
	perm := func(bits fs.FileMode) func(*fileStat) { return func(st *fileStat) { st.mode |= bits } }
	const (
		bin    = composeBinary
		dir    = "/usr/libexec/docker/cli-plugins"
		socket = "/run/docker.sock"
	)
	for _, c := range []struct {
		name, at string
		change   func(*fileStat)
		reason   string
	}{
		{"file owner", bin, uid, ReasonUntrusted},
		{"file group writable", bin, perm(0o020), ReasonUntrusted},
		{"file world writable", bin, perm(0o002), ReasonUntrusted},
		{"not executable", bin, func(st *fileStat) { st.mode = 0o644 }, ReasonUntrusted},
		{"directory owner", dir, uid, ReasonUntrusted},
		{"parent writable", "/usr/libexec", perm(0o020), ReasonUntrusted},
		{"root writable", "/", perm(0o002), ReasonUntrusted},
		{"socket owner", socket, uid, ReasonDockerSocket},
		{"socket group root", socket, func(st *fileStat) { st.gid = 0 }, ReasonDockerSocket},
		{"socket not group writable", socket, func(st *fileStat) { st.mode &^= 0o020 }, ReasonDockerSocket},
		{"socket world writable", socket, perm(0o002), ReasonDockerSocket},
		{"no socket", socket, func(st *fileStat) { st.mode &^= fs.ModeSocket }, ReasonDockerSocket},
		{"socket parent owner", "/run", uid, ReasonDockerSocket},
		{"socket parent writable", "/run", perm(0o002), ReasonDockerSocket},
	} {
		p := newProbe(t, prints("2.30.2"))
		p.stats[c.at] = c.change
		if got := p.check(t.Context()); got.OK || got.Reason != c.reason {
			t.Errorf("%s: %+v, want %s", c.name, got, c.reason)
		}
	}
	for path, reason := range map[string]string{"/run/none.sock": ReasonDockerSocket, "docker.sock": ReasonDockerSocket} {
		p := newProbe(t, prints("2.30.2"))
		p.dockerSocket = path
		if got := p.check(t.Context()); got.Reason != reason {
			t.Errorf("socket %q: %+v", path, got)
		}
	}

	p := newProbe(t, prints("2.30.2"))
	p.hostReady = func(context.Context) error { return errors.New("no bus") }
	p.dockerSocket = "/run/none.sock"
	if got := p.check(t.Context()); got.Reason != ReasonDBus {
		t.Errorf("without D-Bus = %+v", got)
	}
	p.install(composeBinary, prints("2.29.9"))
	if got := p.check(t.Context()); got.Reason != ReasonOutdated || got.Version != "2.29.9" {
		t.Errorf("outdated before D-Bus = %+v", got)
	}
	if err := os.Remove(p.real(composeBinary)); err != nil {
		t.Fatal(err)
	}
	if got := p.check(t.Context()); got.Reason != ReasonMissing || got.Version != "" {
		t.Errorf("missing = %+v", got)
	}

	// Links: relative and absolute ones are followed, their directory counts.
	p = newProbe(t, prints("2.30.2"))
	if err := os.MkdirAll(p.real("/opt/compose"), 0o755); err != nil {
		t.Fatal(err)
	}
	p.install("/opt/compose/bin", prints("2.31.0"))
	if err := errors.Join(os.Remove(p.real(composeBinary)), os.Symlink("/opt/compose/bin", p.real(composeBinary))); err != nil {
		t.Fatal(err)
	}
	if got := p.check(t.Context()); !got.OK || got.Version != "2.31.0" {
		t.Errorf("link = %+v", got)
	}
	p.stats["/opt/compose"] = perm(0o020)
	if got := p.check(t.Context()); got.Reason != ReasonUntrusted {
		t.Errorf("writable directory of the target = %+v", got)
	}
}

// SC-T-18, L-11: a new binary is asked again without a restart, a timeout is
// not remembered.
func TestVersionCache(t *testing.T) {
	p := newProbe(t, `echo x >>"$0.calls"; [ -e "$0.slow" ] && exec /bin/sleep 10; echo 2.30.2`)
	p.timeout = 2 * time.Second
	calls := func() int {
		data, _ := os.ReadFile(p.real(composeBinary) + ".calls")
		return strings.Count(string(data), "x")
	}
	if err := os.WriteFile(p.real(composeBinary)+".slow", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.timeout = 300 * time.Millisecond
	if got := p.check(t.Context()); got.Reason != ReasonOutdated {
		t.Errorf("timeout = %+v", got)
	}
	if err := os.Remove(p.real(composeBinary) + ".slow"); err != nil {
		t.Fatal(err)
	}
	p.timeout = 5 * time.Second
	for range 3 {
		if got := p.check(t.Context()); !got.OK {
			t.Errorf("after the timeout = %+v", got)
		}
	}
	if n := calls(); n != 2 {
		t.Errorf("binary ran %d times, want 2", n)
	}
	p.install(composeBinary, prints("2.29.0"))
	if got := p.check(t.Context()); got.Version != "2.29.0" || got.OK {
		t.Errorf("after an update = %+v", got)
	}
}

// A child that keeps stdout open does not outlast the deadline.
func TestVersionGrandchild(t *testing.T) {
	for name, script := range map[string]string{
		"binary ends":  "/bin/sleep 8 & echo 2.30.2",
		"binary hangs": "/bin/sleep 8; echo 2.30.2",
	} {
		p := newProbe(t, script)
		p.timeout = 500 * time.Millisecond
		start := time.Now()
		if got := p.check(t.Context()); got.OK {
			t.Errorf("%s: %+v", name, got)
		}
		if d := time.Since(start); d > 4*time.Second {
			t.Errorf("%s: check took %v", name, d)
		}
	}
}

func FuzzVersion(f *testing.F) {
	for _, s := range []string{"2.30.2\n", "v2.40.0", "5.8.0+ds1-1", "2.30.2-rc.1", "x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		version, ok, evaluated := parseVersion(s)
		if ok && !evaluated || !evaluated && version != "" || evaluated && version+"\n" != s && version != s {
			t.Errorf("parseVersion(%q) = %q, %t, %t", s, version, ok, evaluated)
		}
	})
}
