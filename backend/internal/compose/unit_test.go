package compose

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/unitrun"
)

const goldenRead = `--no-ask-password
--unit=dockpit-stackfile
--quiet
--wait
--collect
--pipe
-p User=alice
-p NoNewPrivileges=yes
-p CapabilityBoundingSet=
-p ProtectSystem=strict
-p ProtectHome=tmpfs
-p BindReadOnlyPaths=/home
-p PrivateTmp=yes
-p PrivateDevices=yes
-p PrivateNetwork=yes
-p RestrictAddressFamilies=
-p InaccessiblePaths=-/run/docker.sock
-p InaccessiblePaths=-/run/dockpit
-p InaccessiblePaths=-/run/dockpit-compose
-p InaccessiblePaths=-/var/lib/dockpit
-p InaccessiblePaths=-/var/lib/dockpit-helper
-p InaccessiblePaths=-/run/lock
-p InaccessiblePaths=-/dev/mqueue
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
-p MemoryMax=128M
-p RuntimeMaxSec=10
-p TimeoutStopSec=3
--
/usr/bin/dockpit-helper
stackfile-worker`

// SC-T-5 (part): the whole argv of every operation.
func TestFileUnitArgs(t *testing.T) {
	bound := strings.Replace(goldenRead, "BindReadOnlyPaths=/home", "BindPaths=/home/alice", 1)
	chown := strings.Replace(bound, "@resources @aio\n", "@resources @aio\n-p SystemCallFilter=fchown\n", 1)
	u := newFileUnit(unitrun.DefaultHelperSocket, unitrun.DefaultDockerSocket)
	for op, want := range map[string]string{opRead: goldenRead, opDotenv: goldenRead, opCreate: bound, opWrite: chown} {
		args, err := u.args("alice", "/home/alice", op)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.ReplaceAll(strings.Join(args, "\n"), "-p\n", "-p "); got != want {
			t.Errorf("args(%s) =\n%s\nwant\n%s", op, got, want)
		}
	}
	other := newFileUnit("/run/h/helper.sock", "/run/d/docker.sock")
	args, err := other.args("alice", "/home/alice", opRead)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/run/d/docker.sock", "/run/h/helper.sock", "/run/h"} {
		if !strings.Contains(strings.Join(args, " "), "InaccessiblePaths=-"+p+" ") {
			t.Errorf("args lack %s: %q", p, args)
		}
	}
	for _, c := range [][2]string{{"root", "/home/alice"}, {"a%h", "/home/alice"}, {"alice", "/home/a:b"},
		{"alice", "/home/a b"}, {"alice", "/home/$x"}, {"alice", "/root"}, {"alice", "/home/alice/"}} {
		if _, err := u.args(c[0], c[1], opRead); err == nil {
			t.Errorf("args(%q, %q) accepted", c[0], c[1])
		}
	}
}

// scriptUnit is a file unit whose systemd-run and systemctl are shell scripts.
func scriptUnit(t *testing.T, run string) *fileUnit {
	t.Helper()
	dir := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	u := newFileUnit(unitrun.DefaultHelperSocket, unitrun.DefaultDockerSocket)
	u.config.SystemdRun = script("systemd-run", run)
	u.config.Systemctl = script("systemctl", `[ "$2" = show ] && echo ActiveState=inactive; exit 0`)
	u.config.RunLimit, u.config.InactiveLimit, u.wait = 2*time.Second, time.Second, 100*time.Millisecond
	return u
}

func TestFileUnitRun(t *testing.T) {
	const ready = "echo ready\ncat >/dev/null\n"
	read := filePlan{Op: opRead, Home: "/home/alice", Dir: "/home/alice/a", File: "compose.yaml", UID: 1000}
	write := read
	write.Op, write.BaseRevision = opWrite, revision(nil)
	for _, c := range []struct {
		name, script string
		plan         filePlan
		code         string
		unknown      bool
	}{
		{"ok", ready + `echo '{"code":"ok"}'`, read, "", false},
		{"classified", ready + `echo '{"code":"conflict"}'`, write, "", false},
		{"two lines", ready + `printf '{"code":"ok"}\n{"code":"ok"}\n'`, read, CodeInternal, false},
		{"unknown field", ready + `echo '{"code":"ok","x":1}'`, write, CodeInternal, true},
		{"silent write", ready + "exit 1", write, CodeInternal, true},
		{"hanging write", ready + "exec sleep 10 >&- 2>&-", write, CodeInternal, true},
		{"never ready", "exit 1", write, CodeInternal, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := scriptUnit(t, c.script)
			u.config.RunLimit = 500 * time.Millisecond
			got, err := u.Run(t.Context(), "alice", c.plan)
			if c.code == "" {
				if err != nil || got.Code == "" {
					t.Errorf("Run = %+v, %v", got, err)
				}
				return
			}
			e, ok := errors.AsType[*Error](err)
			if !ok || e.Code != c.code || e.Unknown != c.unknown {
				t.Errorf("Run = %v, want %s unknown %t", err, c.code, c.unknown)
			}
		})
	}
}

// L-5: one run at a time; others wait and then get busy.
func TestFileUnitBusy(t *testing.T) {
	u := scriptUnit(t, "exit 1")
	u.sem <- struct{}{}
	_, err := u.Run(t.Context(), "alice", filePlan{})
	wantCode(t, err, CodeBusy)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = u.Run(ctx, "alice", filePlan{})
	wantCode(t, err, CodeBusy)
}

func TestWorker(t *testing.T) {
	for _, w := range []fileWorker{{uid: 0, euid: 0}, {uid: 1000, euid: 0}, {uid: 1000, euid: 1001}} {
		var out bytes.Buffer
		if err := w.run(strings.NewReader("{}"), &out); !errors.Is(err, errWorkerUser) || out.Len() != 0 {
			t.Errorf("run as %d/%d = %v, %q", w.uid, w.euid, err, out.String())
		}
	}
	good := `{"op":"read","home":"/home/alice","dir":"/home/bob/x","file":"compose.yaml","baseRevision":"","uid":1001,"content":null}`
	for _, in := range []string{"", "{", good, // good: the UID of another account
		strings.Replace(good, `1001`, `1000,"x":1`, 1),
		strings.Replace(strings.Replace(good, "1001", "1000", 1), `"read"`, `"create"`, 1), // outside the home
		strings.Replace(strings.Replace(good, "1001", "1000", 1), `compose.yaml`, `.env`, 1),
	} {
		var out bytes.Buffer
		err := (fileWorker{uid: 1000, euid: 1000}).run(strings.NewReader(in), &out)
		if err == nil || out.String() != unitrun.Ready {
			t.Errorf("run(%q) = %v, %q", in, err, out.String())
		}
	}
}

func FuzzAnswer(f *testing.F) {
	for _, s := range []string{"/home/alice/a", "/home/alice", "/etc", "/home/alice/a/b"} {
		f.Add("ok", []byte("x"), s)
	}
	p := filePlan{Op: opCreate, Home: "/home/alice", Dir: "/home/alice/a/b", File: "compose.yaml", UID: 1000}
	f.Fuzz(func(t *testing.T, code string, content []byte, created string) {
		a := fileAnswer{Code: code, Content: content, Created: []string{created}}
		if a.check(p) != nil {
			return
		}
		if len(a.Content) != 0 || path.Clean(created) != created || !strings.HasPrefix(created, "/home/alice/") {
			t.Errorf("accepted %q %q", content, created)
		}
	})
}

func FuzzFolder(f *testing.F) {
	for _, s := range []string{"/home/alice/a", "/home/alice/../x", "/home/alice/.a", "/home/alice//a", "/home/alice/$"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, dir string) {
		if dirBelow("/home/alice", dir) != "" {
			return
		}
		if path.Clean(dir) != dir || !strings.HasPrefix(dir, "/home/alice/") || strings.Contains(dir, "/.") ||
			strings.ContainsAny(dir, "$\x00\n") {
			t.Errorf("accepted %q", dir)
		}
	})
}
