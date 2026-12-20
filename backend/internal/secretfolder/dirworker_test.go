package secretfolder

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func dirPlanFor(t *testing.T, e *testEnv, anchor string, folders ...string) dirPlan {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Stat(e.real(anchor), &st); err != nil {
		t.Fatal(err)
	}
	p := dirPlan{User: "alice", UID: aliceUID}
	for i, f := range folders {
		entry := dockeredit.StackFolderEntry{Path: f}
		if i == 0 {
			entry.AnchorDev, entry.AnchorIno, entry.AnchorMode = uint64(st.Dev), st.Ino, st.Mode&0o7777
		}
		p.Folders = append(p.Folders, entry)
	}
	return p
}

func runDirs(t *testing.T, w worker, p dirPlan) string {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_ = w.runDirs(bytes.NewReader(data), &out)
	return strings.TrimPrefix(out.String(), workerReady)
}

func TestDirWorker(t *testing.T) {
	const a, b = "/home/alice/volumes", "/home/alice/volumes/web"
	e := newEnv(t)
	p := dirPlanFor(t, e, "/home/alice", a, b)
	if got := runDirs(t, e.worker(), p); got != resultLine(resultOK) {
		t.Fatalf("make = %q", got)
	}
	for i, dir := range []string{a, b} {
		var st syscall.Stat_t
		if err := syscall.Stat(e.real(dir), &st); err != nil || st.Mode&0o7777 != 0o700 {
			t.Fatalf("%s: mode %o, %v", dir, st.Mode&0o7777, err)
		}
		p.Folders[i].Dev, p.Folders[i].Ino = uint64(st.Dev), st.Ino
	}
	// A second run finds the folders and changes nothing.
	if got := runDirs(t, e.worker(), p); got != resultLine(resultChanged) {
		t.Errorf("second make = %q", got)
	}
	p.Rollback = true
	e.write(b+"/data", "x", 0o600)
	if got := runDirs(t, e.worker(), p); got != resultLine(resultFailed) {
		t.Errorf("remove of a used folder = %q", got)
	}
	if _, err := os.Stat(e.real(b + "/data")); err != nil {
		t.Fatal("content was removed")
	}
	if err := os.Remove(e.real(b + "/data")); err != nil {
		t.Fatal(err)
	}
	if got := runDirs(t, e.worker(), p); got != resultLine(resultOK) {
		t.Fatalf("remove = %q", got)
	}
	if _, err := os.Stat(e.real(a)); !os.IsNotExist(err) {
		t.Errorf("folder still there: %v", err)
	}
}

func TestDirWorkerRefuses(t *testing.T) {
	const a = "/home/alice/volumes"
	for name, edit := range map[string]func(*testEnv, *dirPlan){
		"anchor changed": func(_ *testEnv, p *dirPlan) { p.Folders[0].AnchorIno++ },
		"anchor is a link": func(e *testEnv, p *dirPlan) {
			if err := os.Symlink("/tmp", e.real("/home/alice/link")); err != nil {
				e.t.Fatal(err)
			}
			p.Folders[0].Path = "/home/alice/link/x"
		},
		"other home": func(_ *testEnv, p *dirPlan) { p.Folders[0].Path = "/home/bob/x" },
		"own bin":    func(_ *testEnv, p *dirPlan) { p.Folders[0].Path = "/home/alice/bin" },
		"dot dot":    func(_ *testEnv, p *dirPlan) { p.Folders[0].Path = "/home/alice/../bob/x" },
		"root":       func(_ *testEnv, p *dirPlan) { p.User = "root" },
		"foreign":    func(_ *testEnv, p *dirPlan) { p.UID = bobUID },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			p := dirPlanFor(t, e, "/home/alice", a)
			edit(e, &p)
			if got := runDirs(t, e.worker(), p); got == resultLine(resultOK) {
				t.Fatal("plan accepted")
			}
			if _, err := os.Stat(e.real(a)); !os.IsNotExist(err) {
				t.Errorf("folder created: %v", err)
			}
		})
	}
}

func TestDirUnitArgs(t *testing.T) {
	m := (&Service{helperSocket: defaultHelperSocket, dockerSocket: defaultDockerSocket}).DirMaker()
	args, err := m.unit.args("alice")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := newUnitControl(defaultHelperSocket, defaultDockerSocket).args("alice")
	if err != nil {
		t.Fatal(err)
	}
	// Apart from name and subcommand it is the reviewed folder unit.
	want := strings.NewReplacer("--unit="+unitName+" ", "--unit="+dirUnitName+" ", " folder-worker", " stackdir-worker").
		Replace(strings.Join(folder, " "))
	if got := strings.Join(args, " "); got != want {
		t.Errorf("args = %s\nwant %s", got, want)
	}
}
