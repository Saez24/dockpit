package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// mainEnv makes the test binary run main instead of the tests.
const mainEnv = "DOCKPIT_HELPER_TEST_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(mainEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestFolderWorker(t *testing.T) {
	old := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })
	secret := &fs.PathError{Op: "open", Path: "/home/anna/secret-name", Err: syscall.EACCES}
	tests := []struct {
		name    string
		args    []string
		err     error
		code    int
		ran     bool
		wantErr string
	}{
		{"success", nil, nil, 0, true, ""},
		{"argument", []string{"secret-name"}, nil, 2, false, "keine Argumente"},
		{"flag", []string{"--help"}, nil, 2, false, "keine Argumente"},
		{"empty argument", []string{""}, nil, 2, false, "keine Argumente"},
		{"system error", nil, secret, 1, true, "fehlgeschlagen: permission denied\n"},
		{"other error", nil, errors.New("unknown field secret-name"), 1, true, "fehlgeschlagen\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime.GOMAXPROCS(2)
			var out, errOut bytes.Buffer
			ran := false
			code := folderWorker(tt.args, strings.NewReader("plan"), &out, &errOut, func(in io.Reader, w io.Writer) error {
				ran = true
				if n := runtime.GOMAXPROCS(0); n != 1 {
					t.Errorf("GOMAXPROCS = %d, want 1", n)
				}
				if _, err := io.Copy(w, in); err != nil {
					t.Fatal(err)
				}
				return tt.err
			})
			if code != tt.code || ran != tt.ran {
				t.Errorf("folderWorker(%q) = %d, ran %t; want %d, %t", tt.args, code, ran, tt.code, tt.ran)
			}
			want := ""
			if tt.ran {
				want = "plan"
			}
			if out.String() != want {
				t.Errorf("out = %q, want %q", out.String(), want)
			}
			got := errOut.String()
			if tt.wantErr == "" && got != "" || !strings.Contains(got, tt.wantErr) || strings.Contains(got, "secret-name") {
				t.Errorf("stderr = %q, want %q without names", got, tt.wantErr)
			}
		})
	}
}

// TestFolderWorkerCommand runs main itself: the subcommand is taken before the
// root check of the console commands, which stays for the others.
func TestFolderWorkerCommand(t *testing.T) {
	root := os.Geteuid() == 0
	run := func(t *testing.T, stdin string, args ...string) (stdout, stderr string, code int) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
		cmd.Env = []string{mainEnv + "=1"}
		cmd.Stdin = strings.NewReader(stdin)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		if _, ok := errors.AsType[*exec.ExitError](err); err != nil && !ok {
			t.Fatal(err)
		}
		return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
	}

	t.Run("worker", func(t *testing.T) {
		// Not a plan: the worker answers without touching anything.
		out, errOut, code := run(t, `{"secret-name":1}`, "folder-worker")
		want := "ready\n" + `{"result":"failed"}` + "\n"
		if root {
			want = ""
		}
		if out != want || code != 1 || errOut != "dockpit-helper folder-worker: fehlgeschlagen\n" {
			t.Errorf("folder-worker = %q, %q, %d; want %q and a fixed message, 1", out, errOut, code, want)
		}
	})
	t.Run("argument", func(t *testing.T) {
		out, _, code := run(t, "", "folder-worker", "x")
		if out != "" || code != 2 {
			t.Errorf("folder-worker x = %q, %d; want no output, 2", out, code)
		}
	})
	t.Run("console command", func(t *testing.T) {
		if root {
			t.Skip("needs an unprivileged user")
		}
		out, errOut, code := run(t, "", "setup-info")
		if out != "" || code != 1 || !strings.Contains(errOut, "als root") {
			t.Errorf("setup-info = %q, %q, %d; want the root check", out, errOut, code)
		}
	})
}
