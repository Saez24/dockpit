package secretfolder

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// workerPlanFor plans rel of alice like the helper will.
func (e *testEnv) workerPlanFor(rel string, create bool, fix string) workerPlan {
	e.t.Helper()
	changes := e.plan(rel, create, fix).changes
	if len(changes) == 0 {
		e.t.Fatal("empty plan")
	}
	return workerPlan{User: "alice", UID: aliceUID, Path: rel, Changes: changes}
}

func (e *testEnv) worker() worker { return worker{fs: e.s.fs, uid: aliceUID, euid: aliceUID} }

// runWorker speaks the protocol with w and returns the result.
func runWorker(t *testing.T, w worker, p workerPlan) string {
	t.Helper()
	in, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	runErr := w.run(bytes.NewReader(in), &out)
	if err := readReady(&out); err != nil {
		t.Fatal(err)
	}
	result, err := readResult(&out)
	if err != nil {
		t.Fatal(err)
	}
	if (result == resultOK) != (runErr == nil) {
		t.Errorf("result %s, error %v", result, runErr)
	}
	return result
}

// state is type and mode of everything below "/".
func (e *testEnv) state() map[string]fs.FileMode {
	e.t.Helper()
	out := map[string]fs.FileMode{}
	err := filepath.WalkDir(e.real("/home"), func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		out[strings.TrimPrefix(p, e.base)] = st.Mode()
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func TestWorkerApplyAndRollback(t *testing.T) {
	for _, c := range []struct {
		name, rel string
		create    bool
		fix       string
		env       func(*testing.T) *testEnv
	}{
		{"strict", rel, false, FixStrict, looseTree},
		{"minimal", rel, false, FixMinimal, looseTree},
		{"create", "compose/new/deep", true, FixMinimal, func(t *testing.T) *testEnv {
			e := newEnv(t)
			e.chmod("/home/alice", 0o770)
			e.chmod("/home/alice/compose", 0o775)
			return e
		}},
		{"create in home", "new", true, FixNone, newEnv},
		{"odd names", rel, false, FixMinimal, func(t *testing.T) *testEnv {
			e := newEnv(t)
			for _, n := range []string{".env", "-x", "a b", "new\nline", "\xff\xfe"} {
				e.write(folderAbs+"/"+n, "", 0o660)
			}
			return e
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := c.env(t)
			before := e.state()
			p := e.workerPlanFor(c.rel, c.create, c.fix)
			if got := runWorker(t, e.worker(), p); got != resultOK {
				t.Fatalf("apply = %s", got)
			}
			after := e.state()
			for _, ch := range p.Changes {
				name := filepath.Join("/home/alice", string(ch.Name))
				if mode := after[name]; uint32(mode.Perm()) != ch.NewMode || ch.Op == opMkdir && !mode.IsDir() {
					t.Errorf("%q: mode %v, want %04o", name, mode, ch.NewMode)
				}
			}
			if s, err := e.s.inspect(t.Context(), "alice", c.rel); err != nil || !s.releasable {
				t.Errorf("after the changes releasable = %v, %v", s.releasable, err)
			}
			p.Rollback = true
			for range 2 { // a second run finds the old state and is fine with it
				if got := runWorker(t, e.worker(), p); got != resultOK {
					t.Fatalf("rollback = %s", got)
				}
				if got := e.state(); !maps.Equal(got, before) {
					t.Fatalf("after rollback %v, want %v", got, before)
				}
			}
		})
	}
}

// SF-T-3, SF-T-4, SF-T-6, SF-T-50: whatever differs from the plan stops the
// run before the first change.
func TestWorkerChanged(t *testing.T) {
	const appEnv = folderAbs + "/app.env"
	// replace keeps the old object so its inode is not reused.
	replace := func(e *testEnv, p string) {
		e.t.Helper()
		if err := os.Rename(e.real(p), e.real("/home/alice/kept-"+filepath.Base(p))); err != nil {
			e.t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		change func(*testEnv)
	}{
		{"mode", func(e *testEnv) { e.chmod(appEnv, 0o600) }},
		{"mode of the home", func(e *testEnv) { e.chmod("/home/alice", 0o750) }},
		{"inode", func(e *testEnv) { replace(e, appEnv); e.write(appEnv, "", 0o664) }},
		{"symlink as target", func(e *testEnv) { replace(e, appEnv); e.symlink("../../kept-app.env", appEnv) }},
		{"symlink in the chain", func(e *testEnv) {
			replace(e, "/home/alice/compose")
			e.symlink("kept-compose", "/home/alice/compose")
		}},
		{"fifo", func(e *testEnv) {
			replace(e, appEnv)
			if err := syscall.Mkfifo(e.real(appEnv), 0o664); err != nil {
				e.t.Fatal(err)
			}
		}},
		{"directory", func(e *testEnv) { replace(e, appEnv); e.mkdir(appEnv, 0o664) }},
		{"hardlink", func(e *testEnv) {
			if err := os.Link(e.real(appEnv), e.real("/home/alice/second")); err != nil {
				e.t.Fatal(err)
			}
		}},
		{"owner", func(e *testEnv) { e.setOwner(appEnv, bobUID) }},
		{"owner of the home", func(e *testEnv) { e.setOwner("/home/alice", bobUID) }},
		{"removed", func(e *testEnv) { replace(e, appEnv) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := looseTree(t)
			p := e.workerPlanFor(rel, false, FixStrict)
			c.change(e)
			before := e.state()
			if got := runWorker(t, e.worker(), p); got != resultChanged {
				t.Errorf("result = %s, want changed", got)
			}
			if got := e.state(); !maps.Equal(got, before) {
				t.Errorf("state %v, want %v", got, before)
			}
		})
	}

	const parent = "/home/alice/compose"
	for _, c := range []struct {
		name   string
		change func(*testEnv)
	}{
		{"parent mode", func(e *testEnv) { e.chmod(parent, 0o755) }},
		{"parent replaced", func(e *testEnv) { replace(e, parent); e.mkdir(parent, 0o750) }},
		{"target is a folder", func(e *testEnv) { e.mkdir(parent+"/new", 0o700) }},
		{"target is a file", func(e *testEnv) { e.write(parent+"/new", "", 0o600) }},
		{"target is a dangling link", func(e *testEnv) { e.symlink("nowhere", parent+"/new") }},
		{"parent is a file", func(e *testEnv) { replace(e, parent); e.write(parent, "", 0o750) }},
	} {
		t.Run("mkdir "+c.name, func(t *testing.T) {
			e := newEnv(t)
			e.chmod("/home/alice", 0o770) // a chmod that must not happen either
			p := e.workerPlanFor("compose/new/deep", true, FixMinimal)
			c.change(e)
			before := e.state()
			if got := runWorker(t, e.worker(), p); got != resultChanged {
				t.Errorf("result = %s, want changed", got)
			}
			if got := e.state(); !maps.Equal(got, before) {
				t.Errorf("state %v, want %v", got, before)
			}
		})
	}
}

// SF-T-3: a symlink put in place after the checks is not followed, the change
// stays on the checked object.
func TestWorkerSwapAfterCheck(t *testing.T) {
	e := looseTree(t)
	e.write("/home/alice/victim", "", 0o666)
	p := e.workerPlanFor(rel, false, FixStrict)
	w := e.worker()
	w.before = func(i int) error {
		if i == 0 {
			for _, name := range []string{"app.env", "sub"} {
				if err := os.Rename(e.real(folderAbs+"/"+name), e.real("/home/alice/moved-"+name)); err != nil {
					return err
				}
				e.symlink("../../victim", folderAbs+"/"+name)
			}
		}
		return nil
	}
	runWorker(t, w, p)
	if got := e.state()["/home/alice/victim"]; got != 0o666 {
		t.Errorf("victim has mode %v", got)
	}
}

// SF-T-7: a failure half way is taken back from the same plan.
func TestWorkerRollbackAfterFailure(t *testing.T) {
	for _, create := range []bool{false, true} {
		e := looseTree(t)
		target, n := rel, 0
		if create {
			target = "compose/new/deep"
		}
		p := e.workerPlanFor(target, create, FixStrict)
		for n = range len(p.Changes) {
			before := e.state()
			w := e.worker()
			w.before = func(i int) error {
				if i == n {
					return errors.New("injected")
				}
				return nil
			}
			if got := runWorker(t, w, p); got != resultFailed {
				t.Fatalf("create %v, stop at %d: %s", create, n, got)
			}
			back := p
			back.Rollback = true
			if got := runWorker(t, e.worker(), back); got != resultOK {
				t.Fatalf("create %v, rollback after %d: %s", create, n, got)
			}
			if got := e.state(); !maps.Equal(got, before) {
				t.Fatalf("create %v, after %d: %v, want %v", create, n, got, before)
			}
		}
	}
}

// SF-T-51: rollback leaves what is not as the plan left it, and does the rest.
func TestWorkerRollbackRefuses(t *testing.T) {
	const created = "/home/alice/compose/new"
	for _, c := range []struct {
		name   string
		change func(*testEnv)
	}{
		{"not empty", func(e *testEnv) { e.write(created+"/x", "", 0o600) }},
		{"other mode", func(e *testEnv) { e.chmod(created, 0o750) }},
		{"stricter mode", func(e *testEnv) { e.chmod(created, 0o500) }},
		{"foreign", func(e *testEnv) { e.setOwner(created, bobUID) }},
		{"symlink", func(e *testEnv) {
			if err := os.Remove(e.real(created)); err != nil {
				e.t.Fatal(err)
			}
			e.mkdir("/home/alice/empty", 0o700)
			e.symlink("../empty", created)
		}},
		{"parent replaced", func(e *testEnv) {
			if err := os.Rename(e.real("/home/alice/compose"), e.real("/home/alice/kept")); err != nil {
				e.t.Fatal(err)
			}
			e.mkdir(created, 0o700)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.chmod("/home/alice", 0o770)
			p := e.workerPlanFor("compose/new", true, FixMinimal)
			if got := runWorker(t, e.worker(), p); got != resultOK {
				t.Fatalf("apply = %s", got)
			}
			c.change(e)
			p.Rollback = true
			if got := runWorker(t, e.worker(), p); got == resultOK {
				t.Errorf("rollback = %s", got)
			}
			after := e.state()
			if _, ok := after[created]; !ok {
				t.Error("folder was removed")
			}
			if after["/home/alice"].Perm() != 0o770 {
				t.Errorf("home not restored: %v", after["/home/alice"])
			}
		})
	}

	// A mode that is neither old nor new, and a replaced object, stay.
	e := looseTree(t)
	p := e.workerPlanFor(rel, false, FixStrict)
	runWorker(t, e.worker(), p)
	e.chmod(folderAbs+"/app.env", 0o400)
	if err := os.Rename(e.real(folderAbs+"/sub/run"), e.real("/home/alice/kept")); err != nil {
		t.Fatal(err)
	}
	e.write(folderAbs+"/sub/run", "", 0o700)
	p.Rollback = true
	if got := runWorker(t, e.worker(), p); got != resultChanged {
		t.Errorf("rollback = %s", got)
	}
	after := e.state()
	if after[folderAbs+"/app.env"] != 0o400 || after[folderAbs+"/sub/run"] != 0o700 ||
		after["/home/alice"].Perm() != 0o775 {
		t.Errorf("state = %v", after)
	}
}

// SF-T-14, SF-T-29: never as root, only for the own UID.
func TestWorkerUser(t *testing.T) {
	e := looseTree(t)
	p := e.workerPlanFor(rel, false, FixStrict)
	in, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	before := e.state()
	for _, ids := range [][2]int{{0, 0}, {aliceUID, 0}, {0, aliceUID}, {bobUID, aliceUID}} {
		var out bytes.Buffer
		w := worker{fs: e.s.fs, uid: ids[0], euid: ids[1]}
		if err := w.run(bytes.NewReader(in), &out); !errors.Is(err, errWorkerUser) || out.Len() != 0 {
			t.Errorf("uid %d euid %d: %v, output %q", ids[0], ids[1], err, out.String())
		}
	}
	if got := runWorker(t, worker{fs: e.s.fs, uid: bobUID, euid: bobUID}, p); got != resultFailed {
		t.Errorf("plan of another uid: %s", got)
	}
	if got := e.state(); !maps.Equal(got, before) {
		t.Errorf("state changed: %v", got)
	}
}

// SF-T-44: without the whole plan nothing changes.
func TestWorkerCutPlan(t *testing.T) {
	e := looseTree(t)
	in, err := json.Marshal(e.workerPlanFor(rel, false, FixStrict))
	if err != nil {
		t.Fatal(err)
	}
	before := e.state()
	for _, n := range []int{0, 1, len(in) / 2, len(in) - 1} {
		var out bytes.Buffer
		if err := e.worker().run(bytes.NewReader(in[:n]), &out); err == nil ||
			out.String() != workerReady+resultLine(resultFailed) {
			t.Errorf("%d bytes: %v, output %q", n, err, out.String())
		}
	}
	if got := e.state(); !maps.Equal(got, before) {
		t.Errorf("state changed: %v", got)
	}
}

func validPlan() workerPlan {
	return workerPlan{User: "alice", UID: aliceUID, Path: "a/b", Changes: []plannedChange{
		{Op: opMkdir, Name: []byte("a"), Dev: 1, Ino: 2, OldMode: 0o750, NewMode: 0o700},
		{Op: opMkdir, Name: []byte("a/b"), Dev: 1, Ino: 2, OldMode: 0o750, NewMode: 0o700},
		{Op: opChmod, Name: []byte("."), Dev: 1, Ino: 2, OldMode: 0o770, NewMode: 0o750},
	}}
}

func TestDecodeWorkerPlan(t *testing.T) {
	encode := func(p workerPlan) string {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	good := encode(validPlan())
	if _, err := decodeWorkerPlan(strings.NewReader(good)); err != nil {
		t.Fatal(err)
	}
	chmod := func(name string, old, new uint32) func(*workerPlan) {
		return func(p *workerPlan) {
			p.Changes = []plannedChange{{Op: opChmod, Name: []byte(name), OldMode: old, NewMode: new}}
		}
	}
	for name, change := range map[string]func(*workerPlan){
		"user":            func(p *workerPlan) { p.User = "../x" },
		"service user":    func(p *workerPlan) { p.User = "dockpit" },
		"uid 0":           func(p *workerPlan) { p.UID = 0 },
		"system uid":      func(p *workerPlan) { p.UID = 999 },
		"path":            func(p *workerPlan) { p.Path = "a/../b" },
		"no changes":      func(p *workerPlan) { p.Changes = nil },
		"too many":        func(p *workerPlan) { p.Changes = slices.Repeat(p.Changes, 100) },
		"duplicate":       func(p *workerPlan) { p.Changes = append(p.Changes, p.Changes[2]) },
		"operation":       func(p *workerPlan) { p.Changes[2].Op = "chown" },
		"empty name":      chmod("", 0o770, 0o750),
		"absolute":        chmod("/etc", 0o770, 0o750),
		"parent":          chmod("..", 0o770, 0o750),
		"unclean":         chmod("a/b/", 0o770, 0o750),
		"dot dot":         chmod("a/b/../../..", 0o770, 0o750),
		"nul":             chmod("a/b/x\x00", 0o770, 0o750),
		"sibling":         chmod("a/c", 0o770, 0o750),
		"prefix sibling":  chmod("a/bc", 0o770, 0o750),
		"too deep":        chmod("a/b/1/2/3/4/5", 0o770, 0o750),
		"adds a bit":      chmod("a/b", 0o750, 0o755),
		"no change":       chmod("a/b", 0o750, 0o750),
		"owner bit":       chmod("a/b", 0o750, 0o350),
		"read above":      chmod("a", 0o755, 0o750),
		"setuid":          chmod("a/b", 0o4770, 0o750),
		"new setgid":      chmod("a/b", 0o770, 0o2750),
		"mode above 7777": chmod("a/b", 0o100770, 0o750),
		"mkdir mode":      func(p *workerPlan) { p.Changes[0].NewMode = 0o750 },
		"mkdir setgid":    func(p *workerPlan) { p.Changes[0].OldMode, p.Changes[1].OldMode = 0o2750, 0o2750 },
		"mkdir read only": func(p *workerPlan) { p.Changes[0].OldMode, p.Changes[1].OldMode = 0o550, 0o550 },
		"mkdir home":      func(p *workerPlan) { p.Changes[0].Name = []byte(".") },
		"mkdir gap":       func(p *workerPlan) { p.Changes = p.Changes[:1] },
		"mkdir parents":   func(p *workerPlan) { p.Changes[1].Ino = 3 },
		"mkdir order":     func(p *workerPlan) { slices.Reverse(p.Changes[:2]) },
		"mkdir last":      func(p *workerPlan) { slices.Reverse(p.Changes) },
		"chmod order": func(p *workerPlan) {
			p.Changes = []plannedChange{p.Changes[2], {Op: opChmod, Name: []byte("a"), OldMode: 0o770, NewMode: 0o750}}
		},
	} {
		p := validPlan()
		change(&p)
		if _, err := decodeWorkerPlan(strings.NewReader(encode(p))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, in := range map[string]string{
		"unknown field": strings.Replace(good, `{`, `{"x":1,`, 1),
		"duplicate key": strings.Replace(good, `{`, `{"uid":1000,`, 1),
		"trailing data": good + `{}`,
		"too large":     good + strings.Repeat(" ", maxPlanBytes),
		"invalid utf-8": strings.Replace(good, "alice", "al\xffce", 1),
		"not an object": `[]`,
	} {
		if _, err := decodeWorkerPlan(strings.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadWorkerOutput(t *testing.T) {
	for _, in := range []string{"", "ready", "ready\r\n", " ready\n", "READY\n"} {
		if err := readReady(strings.NewReader(in)); err == nil {
			t.Errorf("readReady(%q) accepted", in)
		}
	}
	r := strings.NewReader(workerReady + "rest")
	if err := readReady(r); err != nil || r.Len() != 4 {
		t.Errorf("readReady = %v, %d bytes left", err, r.Len())
	}
	ok := resultLine(resultOK)
	for _, in := range []string{"", "ok", ok[:len(ok)-1], ok + " ", ok + ok, `{"result":"done"}` + "\n",
		`{"Result":"ok"}` + "\n", strings.Repeat("a", 1<<20)} {
		if got, err := readResult(strings.NewReader(in)); err == nil {
			t.Errorf("readResult(%.30q) = %q", in, got)
		}
	}
}

// Whatever is accepted only removes bits from objects in chain or folder.
func FuzzDecodeWorkerPlan(f *testing.F) {
	seed, err := json.Marshal(validPlan())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte(`{"user":"alice","uid":1000,"path":"a","rollback":true,"changes":[` +
		`{"op":"chmod","name":"YS9m","dev":1,"ino":2,"oldMode":436,"newMode":384}]}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := decodeWorkerPlan(bytes.NewReader(data))
		if err != nil {
			return
		}
		if len(p.Changes) == 0 || len(p.Changes) > maxChanges || p.UID == 0 || !ValidPath(p.Path) {
			t.Fatalf("accepted %+v", p)
		}
		for _, ch := range p.Changes {
			name := string(ch.Name)
			full := filepath.Join("/h", name)
			folder := filepath.Join("/h", p.Path)
			if !overlaps(full, folder) && full != "/h" || full != "/h" && full != "/h/"+name {
				t.Fatalf("name %q of folder %q", name, p.Path)
			}
			if ch.NewMode&^0o777 != 0 || ch.Op == opChmod && ch.NewMode&^ch.OldMode != 0 ||
				ch.Op == opMkdir && ch.NewMode != newDirMode {
				t.Fatalf("change %+v", ch)
			}
		}
	})
}

func FuzzReadWorkerOutput(f *testing.F) {
	for _, r := range []string{resultOK, resultChanged, resultFailed} {
		f.Add([]byte(workerReady + resultLine(r)))
	}
	f.Add([]byte(`ready`))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := bytes.NewReader(data)
		if readReady(r) != nil {
			return
		}
		if result, err := readResult(r); err == nil && string(data) != workerReady+resultLine(result) {
			t.Fatalf("accepted %q as %q", data, result)
		}
	})
}
