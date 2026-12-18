package secretfolder

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const folderAbs = "/home/alice/compose/secrets"

var allFixes = []string{FixNone, FixMinimal, FixStrict}

// plan checks rel of alice and plans the changes for it.
func (e *testEnv) plan(rel string, create bool, fix string) changePlan {
	e.t.Helper()
	c, err := e.s.inspect(e.t.Context(), "alice", rel)
	if err != nil || c.account != "" {
		e.t.Fatalf("inspect(%q) = %q, %v", rel, c.account, err)
	}
	return planChanges("alice", c, create, fix)
}

// rawMode sets the mode including the special bits.
func (e *testEnv) rawMode(p string, mode uint32) {
	e.t.Helper()
	if err := syscall.Chmod(e.real(p), mode); err != nil {
		e.t.Fatal(err)
	}
}

// run executes a plan like the worker will, inside the temporary tree.
func (e *testEnv) run(p changePlan) {
	e.t.Helper()
	for _, ch := range p.changes {
		path := "/home/alice"
		if string(ch.Name) != "." {
			path += "/" + string(ch.Name)
		}
		if ch.Op == opMkdir {
			if err := os.Mkdir(e.real(path), 0o700); err != nil {
				e.t.Fatal(err)
			}
		}
		e.rawMode(path, ch.NewMode)
	}
}

func summary(p changePlan) []string {
	out := []string{}
	for _, ch := range p.changes {
		out = append(out, fmt.Sprintf("%s %s %04o>%04o", ch.Op, ch.Name, ch.OldMode, ch.NewMode))
	}
	return out
}

func found(p changePlan, code, entry string) (blocking, ok bool) {
	for _, f := range p.findings {
		if f.Code == code && f.Entry == entry {
			return true, true
		}
	}
	return false, false
}

// looseTree is alice's home with removable bits on every level.
func looseTree(t *testing.T) *testEnv {
	e := newEnv(t)
	e.chmod("/home/alice", 0o775)
	e.chmod("/home/alice/compose", 0o757)
	e.chmod(folderAbs, 0o775)
	e.chmod(folderAbs+"/app.env", 0o664)
	e.mkdir(folderAbs+"/sub", 0o710)
	e.write(folderAbs+"/sub/run", "", 0o701)
	return e
}

func TestPlanExisting(t *testing.T) {
	for _, c := range []struct {
		fix        string
		releasable bool
		want       []string
	}{
		{FixNone, false, []string{}},
		{FixMinimal, true, []string{
			"chmod compose/secrets/app.env 0664>0644", "chmod compose/secrets 0775>0755",
			"chmod compose 0757>0755", "chmod . 0775>0755",
		}},
		{FixStrict, true, []string{
			"chmod compose/secrets/sub/run 0701>0700", "chmod compose/secrets/app.env 0664>0600",
			"chmod compose/secrets/sub 0710>0700", "chmod compose/secrets 0775>0700",
			"chmod compose 0757>0755", "chmod . 0775>0755",
		}},
	} {
		t.Run(c.fix, func(t *testing.T) {
			e := looseTree(t)
			p := e.plan(rel, false, c.fix)
			if got := summary(p); !slices.Equal(got, c.want) || p.releasable != c.releasable {
				t.Fatalf("plan = %q, releasable %v; want %q, %v", got, p.releasable, c.want, c.releasable)
			}
			for _, ch := range p.changes {
				st, err := os.Lstat(e.real("/home/alice/" + string(ch.Name)))
				if err != nil {
					t.Fatal(err)
				}
				sys := st.Sys().(*syscall.Stat_t)
				if ch.Dev != uint64(sys.Dev) || ch.Ino != sys.Ino || ch.OldMode != sys.Mode&0o7777 {
					t.Errorf("change %s identifies %d/%d %04o, file is %d/%d %04o",
						ch.Name, ch.Dev, ch.Ino, ch.OldMode, sys.Dev, sys.Ino, sys.Mode&0o7777)
				}
			}
			if again := e.plan(rel, false, c.fix); !reflect.DeepEqual(again, p) {
				t.Errorf("second plan differs: %+v", again)
			}
			// SF-23: releasable is what the check says after all changes.
			e.run(p)
			after, err := e.s.inspect(t.Context(), "alice", rel)
			if err != nil || after.releasable != c.releasable {
				t.Errorf("after the changes releasable = %v, %v; want %v", after.releasable, err, c.releasable)
			}
		})
	}
}

func TestPlanViews(t *testing.T) {
	e := newEnv(t)
	e.chmod("/home/alice", 0o770)
	p := e.plan("compose/new/deep", true, FixMinimal)
	wantViews := []Change{
		{Op: opMkdir, Entry: "compose/new", To: "0700"},
		{Op: opMkdir, Entry: "compose/new/deep", To: "0700"},
		{Op: opChmod, Entry: ".", From: "0770", To: "0750"},
	}
	wantCommands := []string{
		"mkdir -m 0700 -- '/home/alice/compose/new'",
		"mkdir -m 0700 -- '/home/alice/compose/new/deep'",
		"chmod 0750 -- '/home/alice'",
	}
	if !slices.Equal(p.views, wantViews) || !slices.Equal(p.commands, wantCommands) || !p.releasable {
		t.Errorf("plan = %+v %q releasable %v", p.views, p.commands, p.releasable)
	}
	parent, err := os.Lstat(e.real("/home/alice/compose"))
	if err != nil {
		t.Fatal(err)
	}
	ino := parent.Sys().(*syscall.Stat_t).Ino
	for _, ch := range p.changes[:2] {
		if ch.Ino != ino || ch.OldMode != 0o750 || ch.NewMode != 0o700 {
			t.Errorf("mkdir %s: parent %d %04o, want %d 0750", ch.Name, ch.Ino, ch.OldMode, ino)
		}
	}
	if _, err := os.Lstat(e.real("/home/alice/compose/new")); !os.IsNotExist(err) {
		t.Errorf("planning created the folder: %v", err)
	}
	e.run(p)
	if after, err := e.s.inspect(t.Context(), "alice", "compose/new/deep"); err != nil || !after.releasable {
		t.Errorf("after the changes releasable = %v, %v", after.releasable, err)
	}
}

// SF-T-50, SF-T-38: mkdir only where the segment does not exist and nothing is
// inherited.
func TestPlanMkdirRefused(t *testing.T) {
	const target = "compose/new"
	for _, c := range []struct {
		name, rel string
		create    bool
		change    func(*testEnv)
		code      string
		entry     string
	}{
		{"without create", target, false, func(*testEnv) {}, FindMissing, target},
		{"file in place", target, true, func(e *testEnv) { e.write("/home/alice/compose/new", "", 0o600) }, FindMissing, target},
		{"file above", target + "/x", true, func(e *testEnv) { e.write("/home/alice/compose/new", "", 0o600) }, FindMissing, target},
		{"symlink", target, true, func(e *testEnv) { e.symlink("secrets", "/home/alice/compose/new") }, FindSymlink, target},
		{"setgid parent", target, true, func(e *testEnv) { e.rawMode("/home/alice/compose", 0o2750) }, FindSpecialBits, "compose"},
		{"default acl", target, true, func(e *testEnv) {
			e.s.fs.aclState = func(int) (bool, bool, error) { return true, false, nil }
			e.s.fs.defaultACL = func(int) (bool, error) { return true, nil }
		}, FindACL, "compose"},
		{"default acl unknown", target, true, func(e *testEnv) {
			e.s.fs.aclState = func(int) (bool, bool, error) { return true, false, nil }
			e.s.fs.defaultACL = func(int) (bool, error) { return false, syscall.EIO }
		}, FindACL, "compose"},
		{"parent not writable", target, true, func(e *testEnv) {
			e.chmod("/home/alice/compose", 0o550)
			e.t.Cleanup(func() { e.chmod("/home/alice/compose", 0o750) }) // lets TempDir remove it
		}, FindMissing, target},
		{"foreign parent", target, true, func(e *testEnv) { e.setOwner("/home/alice/compose", bobUID) }, FindForeignOwner, "compose"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			c.change(e)
			for _, fix := range allFixes {
				p := e.plan(c.rel, c.create, fix)
				if slices.ContainsFunc(p.changes, func(ch plannedChange) bool { return ch.Op == opMkdir }) || p.releasable {
					t.Errorf("fix %s: plan = %q, releasable %v", fix, summary(p), p.releasable)
				}
				if _, ok := found(p, c.code, c.entry); !ok {
					t.Errorf("fix %s: findings = %+v, want %s on %s", fix, p.findings, c.code, c.entry)
				}
			}
		})
	}
}

// An access ACL without a default ACL on the parent does not stop mkdir.
func TestPlanMkdirAccessACL(t *testing.T) {
	e := newEnv(t)
	e.s.fs.aclState = func(int) (bool, bool, error) { return true, false, nil }
	e.s.fs.defaultACL = func(int) (bool, error) { return false, nil }
	if p := e.plan("compose/new", true, FixMinimal); len(p.changes) != 1 || !p.releasable {
		t.Errorf("plan = %q, releasable %v", summary(p), p.releasable)
	}
}

// SF-T-38, SF-22: an object with a special bit is never changed.
func TestPlanSpecialBits(t *testing.T) {
	for _, bit := range []uint32{syscall.S_ISUID, syscall.S_ISGID, syscall.S_ISVTX} {
		for _, target := range []struct {
			path, entry string
		}{
			{"/home/alice", "."}, {"/home/alice/compose", "compose"}, {folderAbs, rel},
			{folderAbs + "/app.env", rel + "/app.env"},
		} {
			t.Run(fmt.Sprintf("%o %s", bit, target.entry), func(t *testing.T) {
				e := newEnv(t)
				e.rawMode(target.path, bit|0o770)
				for _, fix := range []string{FixMinimal, FixStrict} {
					p := e.plan(rel, false, fix)
					if len(p.changes) != 0 || p.releasable {
						t.Errorf("fix %s: plan = %q, releasable %v", fix, summary(p), p.releasable)
					}
					if _, ok := found(p, FindSpecialBits, target.entry); !ok {
						t.Errorf("fix %s: findings = %+v", fix, p.findings)
					}
				}
			})
		}
	}
	// Readable only: strict would change it, so it is named but does not block.
	e := newEnv(t)
	e.rawMode(folderAbs+"/app.env", syscall.S_ISGID|0o640)
	p := e.plan(rel, false, FixStrict)
	if _, ok := found(p, FindSpecialBits, rel+"/app.env"); !ok || len(p.changes) != 0 || !p.releasable {
		t.Errorf("plan = %q, releasable %v, findings %+v", summary(p), p.releasable, p.findings)
	}
	if p := e.plan(rel, false, FixMinimal); len(p.findings) != 1 || p.findings[0].Code != FindLooseMode {
		t.Errorf("minimal findings = %+v", p.findings)
	}
}

// SF-T-3, SF-T-4, SF-T-5, SF-T-28: what is never changed.
func TestPlanUntouched(t *testing.T) {
	e := newEnv(t)
	e.write(folderAbs+"/linked", "", 0o666)
	if err := os.Link(e.real(folderAbs+"/linked"), e.real("/home/alice/compose/other")); err != nil {
		t.Fatal(err)
	}
	e.symlink("app.env", folderAbs+"/link")
	if err := syscall.Mkfifo(e.real(folderAbs+"/fifo"), 0o666); err != nil {
		t.Fatal(err)
	}
	e.write(folderAbs+"/noread", "", 0o266)
	e.mkdir(folderAbs+"/nosearch", 0o677)
	e.mkdir(folderAbs+"/foreign", 0o777)
	e.write(folderAbs+"/foreign/inside", "", 0o666)
	e.setOwner(folderAbs+"/foreign", 0)
	e.write("/home/alice/compose/sibling", "", 0o666)
	for _, fix := range []string{FixMinimal, FixStrict} {
		p := e.plan(rel, false, fix)
		for _, ch := range p.changes {
			if fix == FixStrict && string(ch.Name) == rel+"/app.env" {
				continue
			}
			t.Errorf("fix %s: change %s %s", fix, ch.Op, ch.Name)
		}
		if p.releasable {
			t.Errorf("fix %s: releasable with unresolved findings %+v", fix, p.findings)
		}
	}

	e = newEnv(t)
	e.chmod(folderAbs, 0o777)
	e.s.fs.aclState = func(int) (bool, bool, error) { return true, true, nil }
	e.s.fs.defaultACL = func(int) (bool, error) { return false, nil }
	if p := e.plan(rel, false, FixStrict); len(p.changes) != 0 || p.releasable {
		t.Errorf("acl: plan = %q, releasable %v", summary(p), p.releasable)
	}
}

// SF-T-8, SF-6: no combination of create and fix adds a bit, and there is no
// operation besides mkdir and chmod.
func TestPlanNeverAddsBits(t *testing.T) {
	for mode := range uint32(0o10000) {
		c := checked{uid: aliceUID, rel: "a/b", objects: []object{
			{rel: ".", mode: mode}, {rel: "a", mode: mode},
			{rel: "a/b", mode: mode, inFolder: true}, {rel: "a/b/f", mode: mode, inFolder: true},
		}}
		for _, create := range []bool{false, true} {
			for _, fix := range allFixes {
				p := planChanges("alice", c, create, fix)
				for _, ch := range p.changes {
					above := !strings.HasPrefix(string(ch.Name), "a/b")
					if ch.Op != opChmod || ch.NewMode&^ch.OldMode != 0 || ch.OldMode != mode ||
						mode&0o7000 != 0 || fix == FixNone || above && mode&^ch.NewMode&^0o022 != 0 {
						t.Fatalf("mode %04o create %v fix %s: %s %s %04o>%04o",
							mode, create, fix, ch.Op, ch.Name, ch.OldMode, ch.NewMode)
					}
				}
				for _, cmd := range p.commands {
					if !strings.HasPrefix(cmd, "chmod 0") || strings.Contains(cmd, "-R") {
						t.Fatalf("command %q", cmd)
					}
				}
			}
		}
	}
}

// loose_mode describes the state after the changes, also for an object that
// was writable before (spec §7.3).
func TestPlanLooseModeAfter(t *testing.T) {
	const entry = rel + "/app.env"
	for _, c := range []struct {
		name           string
		mode           os.FileMode
		fix            string
		warned, listed bool
	}{
		{"writable to readable", 0o664, FixMinimal, true, true},
		{"writable, strict", 0o664, FixStrict, false, false},
		{"readable, strict keeps the finding", 0o644, FixStrict, false, true},
		{"readable, minimal", 0o644, FixMinimal, true, true},
		{"private after minimal", 0o620, FixMinimal, false, false},
		{"check only", 0o664, FixNone, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.chmod(folderAbs+"/app.env", c.mode)
			p := e.plan(rel, false, c.fix)
			_, listed := found(p, FindLooseMode, entry)
			if warned := slices.Contains(p.warnings, WarnLooseMode); warned != c.warned || listed != c.listed {
				t.Errorf("warned %v, listed %v; want %v, %v", warned, listed, c.warned, c.listed)
			}
		})
	}
}

// What is never changed stays readable, so strict warns about it too.
func TestPlanLooseModeUnchanged(t *testing.T) {
	for name, change := range map[string]func(*testEnv){
		"special bits": func(e *testEnv) { e.rawMode(folderAbs+"/app.env", syscall.S_ISGID|0o640) },
		"unreadable":   func(e *testEnv) { e.chmod(folderAbs+"/app.env", 0o044) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			change(e)
			if p := e.plan(rel, false, FixStrict); !slices.Contains(p.warnings, WarnLooseMode) {
				t.Errorf("warnings = %q, findings %+v", p.warnings, p.findings)
			}
		})
	}
}

// Without create and fix the plan says what the check says.
func TestPlanCheckOnly(t *testing.T) {
	e := looseTree(t)
	c, err := e.s.inspect(t.Context(), "alice", rel)
	if err != nil {
		t.Fatal(err)
	}
	p := planChanges("alice", c, false, FixNone)
	if len(p.changes) != 0 || p.releasable != c.releasable || !slices.Equal(p.findings, c.findings) ||
		!slices.Equal(p.warnings, c.warnings) {
		t.Errorf("plan = %+v, check = %+v", p, c)
	}
}

// SF-T-19, SF-T-39: names outside the segment pattern travel losslessly, are
// shown escaped and get no command.
func TestPlanUnsupportedNames(t *testing.T) {
	e := newEnv(t)
	names := []string{".env", "-x", "a'b", "a b", "new\nline", "\xff\xfe", "\x1b[2J", "\u202e"}
	for _, n := range names {
		e.write(folderAbs+"/"+n, "", 0o660)
	}
	p := e.plan(rel, false, FixMinimal)
	if len(p.changes) != len(names) || len(p.commands) != 0 || !p.releasable {
		t.Fatalf("plan = %q, commands %q, releasable %v", summary(p), p.commands, p.releasable)
	}
	raw, err := json.Marshal(p.changes)
	if err != nil {
		t.Fatal(err)
	}
	var back []plannedChange
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, p.changes) {
		t.Errorf("round trip = %+v, %v", back, err)
	}
	for _, v := range p.views {
		if strings.ContainsFunc(v.Entry, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
			t.Errorf("entry %q is not escaped", v.Entry)
		}
	}
}

// SF-T-9: a tree above the limits of the check is not changed at all.
func TestPlanTreeTooLarge(t *testing.T) {
	e := newEnv(t)
	for i := range maxEntries {
		e.write(fmt.Sprintf("%s/f%03d", folderAbs, i), "", 0o640)
	}
	p := e.plan(rel, false, FixStrict)
	if _, ok := found(p, FindTreeTooLarge, rel); !ok || len(p.changes) != 0 || len(p.commands) != 0 || !p.releasable {
		t.Errorf("plan = %d changes, releasable %v", len(p.changes), p.releasable)
	}
	e.chmod("/home/alice", 0o770)
	if p := e.plan(rel, false, FixMinimal); len(p.changes) != 0 || p.releasable {
		t.Errorf("writable chain: plan = %q, releasable %v", summary(p), p.releasable)
	}
}

// SF-23: a list above a limit is refused as a whole.
func TestPlanLimits(t *testing.T) {
	objects := func(n int, name func(i int) string) []object {
		out := make([]object, n)
		for i := range out {
			out[i] = object{rel: name(i), dev: 1, ino: 1, mode: 0o755, inFolder: true}
		}
		return out
	}
	short := func(i int) string { return fmt.Sprintf("a/f%03d", i) }
	long := func(width int, fill string) func(int) string {
		return func(i int) string { return fmt.Sprintf("a/%03d%s", i, strings.Repeat(fill, width)) }
	}
	for _, c := range []struct {
		name    string
		objects []object
		ok      bool
	}{
		{"200 changes", objects(maxChanges, short), true},
		{"201 changes", objects(maxChanges+1, short), false},
		{"name", objects(1, long(maxNameLen, "x")), false},
		{"shown name", objects(1, long(600, "\xff")), false},
		{"plan bytes", objects(maxChanges, long(250, "x")), false},
		{"answer bytes", objects(100, long(420, "<")), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := planChanges("alice", checked{uid: aliceUID, rel: "a", objects: c.objects}, false, FixStrict)
			_, tooLarge := found(p, FindTreeTooLarge, "a")
			if tooLarge == c.ok || p.releasable != c.ok {
				t.Fatalf("tree_too_large %v, releasable %v", tooLarge, p.releasable)
			}
			want := 0
			if c.ok {
				want = len(c.objects)
			}
			if len(p.changes) != want || len(p.views) != want || (!c.ok && len(p.commands) != 0) {
				t.Errorf("%d changes, %d views, %d commands, want %d", len(p.changes), len(p.views), len(p.commands), want)
			}
		})
	}
}

// The findings give way to the change list in the answer.
func TestPlanAnswerSize(t *testing.T) {
	c := checked{uid: aliceUID, rel: "a"}
	for i := range maxChanges {
		name := fmt.Sprintf("a/%03d%s", i, strings.Repeat("\xff", 120))
		c.objects = append(c.objects, object{rel: name, mode: 0o755, inFolder: true})
		shown, _ := display(name)
		c.items = append(c.items, item{Finding: Finding{Code: FindNameUnsupported, Entry: shown}, rel: name})
	}
	p := planChanges("alice", c, false, FixStrict)
	if len(p.changes) != maxChanges || len(p.findings) == 0 || len(p.findings) == maxChanges {
		t.Fatalf("%d changes, %d findings", len(p.changes), len(p.findings))
	}
	total := encodedLen(p.views) + encodedLen(p.commands) + encodedLen(p.findings)
	if total > maxAnswerBytes {
		t.Errorf("answer has %d bytes, limit %d", total, maxAnswerBytes)
	}
}
