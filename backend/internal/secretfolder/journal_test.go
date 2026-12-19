package secretfolder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	t1 = t0.Add(time.Hour)
)

const (
	pendingFile = "/state/" + pendingName
	interFile   = "/state/" + interruptedName
)

func rootOwner(fs.FileInfo) (uint32, uint32, bool) { return 0, 0, true }

func (e *testEnv) journal() *journal {
	e.t.Helper()
	return openJournal(e.real("/state"), rootOwner)
}

func (e *testEnv) content(p string) string {
	e.t.Helper()
	data, err := os.ReadFile(e.real(p))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

func chmodOf(name string, ino uint64, from, to uint32) plannedChange {
	return plannedChange{Op: opChmod, Name: []byte(name), Dev: 1, Ino: ino, OldMode: from, NewMode: to}
}

// planFor is a plan of user that restricts the given objects.
func planFor(user string, uid uint32, path string, changes ...plannedChange) workerPlan {
	if len(changes) == 0 {
		changes = []plannedChange{chmodOf(path, 7, 0o775, 0o755)}
	}
	return workerPlan{User: user, UID: uid, Path: path, Changes: changes}
}

// abort writes p as pending and moves it to interrupted.
func abort(t *testing.T, j *journal, p workerPlan, now time.Time) interruptedRecord {
	t.Helper()
	if err := j.writePending(p, now); err != nil {
		t.Fatalf("writePending(%s) = %v", p.Path, err)
	}
	rec, done, err := j.transfer()
	if !done || err != nil {
		t.Fatalf("transfer(%s) = %v, %v", p.Path, done, err)
	}
	return rec
}

// admit asks the real way whether an apply of p may start: it stores the plan
// and, if that works, discards it again.
func admit(t *testing.T, j *journal, p workerPlan, now time.Time) error {
	t.Helper()
	if err := j.writePending(p, now); err != nil {
		return err
	}
	if err := j.discardPending(); err != nil {
		t.Fatalf("discardPending = %v", err)
	}
	return nil
}

// SF-T-25: after a restart the pending plan becomes an entry with the old
// modes; nothing below /home is touched.
func TestJournalRestart(t *testing.T) {
	e := looseTree(t)
	p := e.workerPlanFor(rel, false, FixStrict)
	before := e.state()
	if err := e.journal().writePending(p, t0.Add(time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(e.real(pendingFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("pending mode = %v, %v", fi, err)
	}
	j := e.journal()
	got, ok := j.pendingPlan()
	if !j.changesAllowed() || !ok || !reflect.DeepEqual(got.plan(false), p) || got.Time != t0 {
		t.Fatalf("after restart = %+v, %v, %v", got, j.pendingErr, j.interruptedErr)
	}
	rec, done, err := j.transfer()
	if !done || err != nil || len(rec.Changes) != len(p.Changes) || rec.since() != t0 {
		t.Fatalf("transfer = %+v, %v, %v", rec, done, err)
	}
	for i, ch := range rec.Changes {
		if !reflect.DeepEqual(ch.plannedChange, p.Changes[i]) {
			t.Errorf("change %d = %+v, want %+v", i, ch.plannedChange, p.Changes[i])
		}
	}
	if !reflect.DeepEqual(e.state(), before) {
		t.Error("tree changed")
	}
	j = e.journal()
	if _, ok := j.pendingPlan(); ok || e.content(pendingFile) != "" {
		t.Error("pending file left")
	}
	if got, ok := j.entry("alice", aliceUID, rel); !ok || !reflect.DeepEqual(got, rec) {
		t.Errorf("entry = %+v, %v", got, ok)
	}
	if _, done, err := j.transfer(); done || err != nil {
		t.Errorf("transfer without pending = %v, %v", done, err)
	}
	if entries, _ := os.ReadDir(e.real("/state")); len(entries) != 1 {
		t.Errorf("state directory holds %d entries", len(entries))
	}
}

// SF-T-25, SF-T-51: a pending file that cannot be written or synced leaves
// nothing behind.
func TestJournalPendingFails(t *testing.T) {
	e := newEnv(t)
	j := e.journal()
	calls := 0
	j.sync = func(string) error {
		if calls++; calls == 1 {
			return errors.New("io error")
		}
		return nil
	}
	p := planFor("alice", aliceUID, rel)
	if err := j.writePending(p, t0); !errors.Is(err, errNotDurable) {
		t.Fatalf("writePending = %v", err)
	}
	if _, ok := j.pendingPlan(); ok || e.content(pendingFile) != "" {
		t.Error("pending file left")
	}
	t.Run("read-only directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes despite chmod 0500")
		}
		e.chmod("/state", 0o500)
		t.Cleanup(func() { e.chmod("/state", 0o700) })
		if err := j.writePending(p, t0); err == nil {
			t.Error("writePending in a read-only directory succeeded")
		}
		if _, ok := j.pendingPlan(); ok {
			t.Error("pending after a failed write")
		}
	})
}

// A file that appeared behind the back of the journal is not replaced.
func TestJournalPendingNeverOverwritten(t *testing.T) {
	e := newEnv(t)
	j := e.journal()
	e.mkdir("/state", 0o700)
	e.write(pendingFile, "other", 0o600)
	if err := j.writePending(planFor("alice", aliceUID, rel), t0); !errors.Is(err, errPendingExists) {
		t.Errorf("writePending = %v", err)
	}
	if e.content(pendingFile) != "other" {
		t.Error("overwritten")
	}
}

// The interrupted file is written and synced before the pending file goes; a
// failure keeps the plan pending and a repetition has the same effect (SF-T-48).
func TestJournalTransferFails(t *testing.T) {
	e := newEnv(t)
	j := e.journal()
	p := planFor("alice", aliceUID, rel)
	if err := j.writePending(p, t0); err != nil {
		t.Fatal(err)
	}
	pending := e.content(pendingFile)
	j.sync = func(string) error { return errors.New("io error") }
	if _, done, err := j.transfer(); done || !errors.Is(err, errNotDurable) {
		t.Fatalf("transfer = %v, %v", done, err)
	}
	if _, ok := j.pendingPlan(); !ok || e.content(pendingFile) != pending {
		t.Fatal("pending plan lost")
	}
	// A crash between the two steps: both files exist.
	inter := e.content(interFile)
	j = e.journal()
	if _, done, err := j.transfer(); !done || err != nil {
		t.Fatalf("transfer = %v, %v", done, err)
	}
	if e.content(interFile) != inter || e.content(pendingFile) != "" {
		t.Error("repeated merge changed the file")
	}
}

// SF-T-32, SF-T-48: merging keeps every recorded object completely and only
// adds new names.
func TestJournalMerge(t *testing.T) {
	e := newEnv(t)
	j := e.journal()
	mk := plannedChange{Op: opMkdir, Name: []byte(rel), Dev: 1, Ino: 3, OldMode: 0o1755, NewMode: 0o700}
	first := abort(t, j, planFor("alice", aliceUID, rel, mk, chmodOf("compose", 2, 0o775, 0o755)), t1)
	// The clock went back in between: since is the oldest time.
	got := abort(t, j, planFor("alice", aliceUID, rel,
		chmodOf(rel+"/x\n'", 4, 0o644, 0o600), // new
		chmodOf(rel, 9, 0o750, 0o700),         // the new folder, recorded as mkdir
		chmodOf("compose", 8, 0o770, 0o750),   // recorded with another old mode
	), t0)
	want := append(slices.Clone(first.Changes), journalChange{chmodOf(rel+"/x\n'", 4, 0o644, 0o600), t0})
	if !reflect.DeepEqual(got.Changes, want) || got.since() != t0 {
		t.Errorf("merged = %+v", got.Changes)
	}
	if rec, ok := e.journal().entry("alice", aliceUID, rel); !ok || !reflect.DeepEqual(rec, got) {
		t.Errorf("reloaded = %+v", rec) // SF-T-39: raw names survive
	}
}

// SF-T-32, SF-T-49: four entries per UID, name and UID select an entry, and
// only the same admin removes it.
func TestJournalKeys(t *testing.T) {
	e := newEnv(t)
	j := e.journal()
	for i := range maxRecordsPerUID {
		abort(t, j, planFor("alice", aliceUID, fmt.Sprintf("p%d", i)), t0.Add(time.Duration(i)*time.Second))
	}
	fifth := planFor("alice", aliceUID, "p4")
	if err := j.writePending(fifth, t1); !errors.Is(err, errLimit) || e.content(pendingFile) != "" {
		t.Errorf("writePending = %v", err)
	}
	// Another name with the same UID counts, but shares nothing.
	if err := admit(t, j, planFor("carol", aliceUID, "p0"), t1); !errors.Is(err, errLimit) {
		t.Errorf("admit for the same UID = %v", err)
	}
	if err := admit(t, j, planFor("alice", aliceUID, "p0"), t1); err != nil {
		t.Errorf("admit for an existing key = %v", err)
	}
	abort(t, j, planFor("bob", bobUID, "p0"), t1)
	before := e.content(interFile)
	for _, k := range []struct {
		user string
		uid  uint32
		path string
	}{{"bob", aliceUID, "p1"}, {"alice", bobUID, "p1"}, {"alice", aliceUID, "p9"}} {
		if _, ok := j.entry(k.user, k.uid, k.path); ok {
			t.Errorf("entry(%v) found", k)
		}
		if removed, err := j.removeInterrupted(k.user, k.uid, k.path); removed || err != nil {
			t.Errorf("removeInterrupted(%v) = %v, %v", k, removed, err)
		}
	}
	if e.content(interFile) != before {
		t.Error("file rewritten")
	}
	if got := j.own("alice", aliceUID); len(got) != 4 || got[0].Path != "p0" || got[3].Path != "p3" {
		t.Errorf("own(alice) = %+v", got)
	}
	if got := j.own("bob", aliceUID); len(got) != 0 {
		t.Errorf("own(bob, alice's UID) = %+v", got)
	}
	if removed, err := j.removeInterrupted("alice", aliceUID, "p1"); !removed || err != nil {
		t.Fatalf("removeInterrupted = %v, %v", removed, err)
	}
	if j = e.journal(); len(j.own("alice", aliceUID)) != 3 || len(j.own("bob", bobUID)) != 1 {
		t.Error("wrong entries after removal")
	}
	if err := admit(t, j, fifth, t1); err != nil {
		t.Errorf("admit after removal = %v", err)
	}
}

// SF-T-32: nothing is written while a plan is pending.
func TestJournalPendingBlocks(t *testing.T) {
	e := newEnv(t)
	j := e.journal()
	if err := j.writePending(planFor("alice", aliceUID, "a"), t0); err != nil {
		t.Fatal(err)
	}
	before := e.content(pendingFile)
	for _, j := range []*journal{j, e.journal()} {
		p := planFor("bob", bobUID, "b")
		if err := j.writePending(p, t1); !errors.Is(err, errPendingExists) || e.content(pendingFile) != before {
			t.Errorf("writePending = %v", err)
		}
	}
	if err := j.discardPending(); err != nil || e.content(pendingFile) != "" || e.content(interFile) != "" {
		t.Errorf("discardPending = %v", err)
	}
	if err := j.discardPending(); err != nil {
		t.Errorf("second discardPending = %v", err)
	}
}

// bigChanges are n changes of long names in folder, starting at number from.
func bigChanges(folder string, from, n int) []plannedChange {
	out := []plannedChange{}
	for i := range n {
		out = append(out, chmodOf(fmt.Sprintf("%s/%s%04d", folder, strings.Repeat("x", 100), from+i),
			uint64(i), 0o644, 0o600))
	}
	return out
}

// SF-T-48: the limits of a record and of the file hold after merging, before
// the first change.
func TestJournalLimits(t *testing.T) {
	e := newEnv(t)
	j := e.journal()
	abort(t, j, planFor("alice", aliceUID, "a", bigChanges("a", 0, 150)...), t0)
	if err := admit(t, j, planFor("alice", aliceUID, "a", bigChanges("a", 100, 100)...), t1); err != nil {
		t.Errorf("admit for 200 objects = %v", err)
	}
	if err := admit(t, j, planFor("alice", aliceUID, "a", bigChanges("a", 150, 51)...), t1); !errors.Is(err, errLimit) {
		t.Errorf("admit for 201 objects = %v", err)
	}
	// Encoded size: names of 2000 bytes fill a record below 200 objects.
	long := func(from, n int) workerPlan {
		changes := bigChanges("b", from, n)
		for i := range changes {
			changes[i].Name = append(changes[i].Name, bytes.Repeat([]byte("y"), 1800)...)
		}
		return planFor("alice", aliceUID, "b", changes...)
	}
	abort(t, j, long(0, 20), t0)
	abort(t, j, long(20, 20), t0)
	if err := admit(t, j, long(40, 20), t1); !errors.Is(err, errLimit) {
		t.Errorf("admit above 128 KiB = %v", err)
	}

	// The file limit: more than 16 UIDs, each record close to 128 KiB.
	records := []interruptedRecord{}
	big := long(0, 20)
	var data []byte
	for i := 0; ; i++ {
		p := big
		p.UID = uint32(2000 + i)
		next, d, _, err := merged(records, newPending(p, t0))
		if errors.Is(err, errLimit) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		records, data = next, d
	}
	if len(records) <= 16 || len(data) > maxInterruptedSize {
		t.Fatalf("%d records, %d bytes", len(records), len(data))
	}
	if _, err := decodeInterrupted(bytes.NewReader(data)); err != nil {
		t.Errorf("full file does not load: %v", err)
	}
	e.write(interFile, string(data), 0o600)
	j = e.journal()
	p := big
	p.UID = 9000
	if err := j.writePending(p, t0); !errors.Is(err, errLimit) || e.content(pendingFile) != "" {
		t.Errorf("writePending on a full file = %v", err)
	}
}

// SF-T-43: an invalid file only switches changes off and stays as it is.
func TestJournalRejected(t *testing.T) {
	change := func(extra string) string {
		return `{"op":"chmod","name":"YQ==","dev":1,"ino":2,"oldMode":493,"newMode":448` + extra + `}`
	}
	pending := func(uid int, changes ...string) string {
		return fmt.Sprintf(`{"version":1,"user":"alice","uid":%d,"path":"a","time":"2026-12-18T10:00:00Z","changes":[%s]}`,
			uid, strings.Join(changes, ","))
	}
	record := func(path string, changes ...string) string {
		return fmt.Sprintf(`{"user":"alice","uid":1000,"path":%q,"changes":[%s]}`, path, strings.Join(changes, ","))
	}
	file := func(records ...string) string { return `{"version":1,"records":[` + strings.Join(records, ",") + `]}` }
	stamped := change(`,"time":"2026-12-18T10:00:00Z"`)
	cases := map[string]struct{ name, content string }{
		"pending garbage":   {pendingFile, "{"},
		"pending uid":       {pendingFile, pending(0, change(""))},
		"pending empty":     {pendingFile, pending(1000)},
		"pending twice":     {pendingFile, pending(1000, change(""), change(""))},
		"pending adds bits": {pendingFile, pending(1000, strings.Replace(change(""), "448", "509", 1))},
		"pending setgid":    {pendingFile, pending(1000, strings.Replace(strings.Replace(change(""), "493", "1517", 1), "448", "1472", 1))},
		"pending field":     {pendingFile, pending(1000, change(`,"x":1`))},
		"pending too large": {pendingFile, pending(1000, change("")) + strings.Repeat(" ", maxRecordSize)},
		"inter garbage":     {interFile, "null x"},
		"inter version":     {interFile, `{"version":2,"records":[]}`},
		"inter no time":     {interFile, file(record("a", change("")))},
		"inter dotdot":      {interFile, file(record("a", strings.Replace(stamped, "YQ==", "Li4=", 1)))},
		"inter key twice":   {interFile, file(record("a", stamped), record("a", stamped))},
		"inter five per uid": {interFile, file(record("a", stamped), record("a/a", strings.Replace(stamped, "YQ==", "YS9h", 1)),
			record("a/b", stamped), record("a/c", stamped), record("a/d", stamped))},
	}
	for n, c := range cases {
		t.Run(n, func(t *testing.T) {
			e := newEnv(t)
			e.mkdir("/state", 0o700)
			e.write(c.name, c.content, 0o600)
			checkRejected(t, e, c.name == pendingFile)
			if e.content(c.name) != c.content {
				t.Error("file changed")
			}
		})
	}
	for n, prepare := range map[string]func(*testEnv, string){
		"symlink": func(e *testEnv, name string) {
			e.write("/state/other", file(), 0o600)
			e.symlink(e.real("/state/other"), name)
		},
		"group writable": func(e *testEnv, name string) { e.write(name, file(), 0o620) },
		"fifo": func(e *testEnv, name string) {
			if err := syscall.Mkfifo(e.real(name), 0o600); err != nil {
				e.t.Fatal(err)
			}
		},
	} {
		for _, name := range []string{pendingFile, interFile} {
			t.Run(n+name, func(t *testing.T) {
				e := newEnv(t)
				e.mkdir("/state", 0o700)
				prepare(e, name)
				before, err := os.Lstat(e.real(name))
				if err != nil {
					t.Fatal(err)
				}
				checkRejected(t, e, name == pendingFile)
				after, err := os.Lstat(e.real(name))
				if err != nil || !os.SameFile(before, after) {
					t.Errorf("file replaced: %v", err)
				}
			})
		}
	}
	t.Run("owner", func(t *testing.T) {
		e := newEnv(t)
		e.mkdir("/state", 0o700)
		e.write(pendingFile, pending(1000, change("")), 0o600)
		j := openJournal(e.real("/state"), func(fi fs.FileInfo) (uint32, uint32, bool) {
			return map[bool]uint32{false: 1000}[fi.IsDir()], 0, true
		})
		if j.pendingErr == nil {
			t.Error("foreign file accepted")
		}
	})
}

// checkRejected checks that nothing writes or removes while a file is invalid.
func checkRejected(t *testing.T, e *testEnv, pending bool) {
	t.Helper()
	j := e.journal()
	if (j.pendingErr != nil) != pending || (j.interruptedErr != nil) == pending {
		t.Fatalf("errors = %v, %v", j.pendingErr, j.interruptedErr)
	}
	p := planFor("alice", aliceUID, "a")
	if err := j.writePending(p, t0); !errors.Is(err, errJournalRejected) {
		t.Errorf("writePending = %v", err)
	}
	if _, done, err := j.transfer(); done || !errors.Is(err, errJournalRejected) {
		t.Errorf("transfer = %v, %v", done, err)
	}
	err := j.discardPending()
	if pending != errors.Is(err, errJournalRejected) {
		t.Errorf("discardPending = %v", err)
	}
	_, err = j.removeInterrupted("alice", aliceUID, "a")
	if pending == errors.Is(err, errJournalRejected) {
		t.Errorf("removeInterrupted = %v", err)
	}
	// Releasing without changes goes on.
	e.release("alice", rel)
}

func TestInterruptedViews(t *testing.T) {
	mk := func(name string) plannedChange {
		return plannedChange{Op: opMkdir, Name: []byte(name), Dev: 1, Ino: 3, OldMode: 0o755, NewMode: 0o700}
	}
	rec := interruptedRecord{User: "alice", UID: aliceUID, Path: "a/b", Changes: []journalChange{
		{mk("a"), t1}, {mk("a/b"), t1}, {chmodOf(".", 2, 0o775, 0o755), t0},
		{chmodOf("a/b/\x1b'", 4, 0o644, 0o600), t1},
	}}
	got := interruptedViews("alice", []interruptedRecord{rec})
	want := []InterruptedView{{Path: "a/b", Since: t0, Changes: []InterruptedChange{
		{Op: opChmod, Entry: ".", From: "0775", To: "0755", Command: "chmod 0775 -- '/home/alice'"},
		{Op: opChmod, Entry: `a/b/\x1b'`, From: "0644", To: "0600"},
		{Op: opMkdir, Entry: "a/b", To: "0700", Command: "rmdir -- '/home/alice/a/b'"},
		{Op: opMkdir, Entry: "a", To: "0700", Command: "rmdir -- '/home/alice/a'"},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("views = %+v", got)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"dev"`, `"ino"`, `"uid"`, `"user"`} {
		if bytes.Contains(data, []byte(key)) {
			t.Errorf("view holds %s", key)
		}
	}

	// Full records are cut to their share of the budget and marked.
	big := interruptedRecord{User: "alice", UID: aliceUID, Path: "a"}
	for i := range maxChanges {
		big.Changes = append(big.Changes, journalChange{chmodOf(fmt.Sprintf("a/%s/%04d",
			strings.Repeat("\x01", 500), i), 1, 0o644, 0o600), t0})
	}
	kept := map[int]int{} // changes of one entry by number of entries
	for n := 1; n <= maxRecordsPerUID; n++ {
		views := interruptedViews("alice", slices.Repeat([]interruptedRecord{big}, n))
		if size := encodedLen(views); len(views) != n || size > maxInterruptedBytes {
			t.Fatalf("%d entries: %d views, %d bytes", n, len(views), size)
		}
		for _, v := range views {
			if !v.Truncated || len(v.Changes) == 0 {
				t.Errorf("%d entries: truncated = %v with %d changes", n, v.Truncated, len(v.Changes))
			}
		}
		kept[n] = len(views[0].Changes)
	}
	// A single entry may use the whole budget.
	if one := encodedLen(interruptedViews("alice", []interruptedRecord{big})); one <= maxInterruptedBytes*3/4 ||
		kept[1] < 3*kept[4] {
		t.Errorf("single entry: %d bytes, kept %v", one, kept)
	}
}

// The only new folders are those of the chain down to the folder itself.
func TestNoMkdirBelowFolder(t *testing.T) {
	mk := func(name string) plannedChange {
		return plannedChange{Op: opMkdir, Name: []byte(name), Dev: 1, Ino: 3, OldMode: 0o755, NewMode: newDirMode}
	}
	for _, name := range []string{"a", "a/b"} {
		if err := validChange("a/b", mk(name)); err != nil {
			t.Errorf("validChange(mkdir %q) = %v", name, err)
		}
	}
	for _, name := range []string{"a/b/c", "a/b/c/d"} {
		if err := validChange("a/b", mk(name)); err == nil {
			t.Errorf("validChange(mkdir %q) accepted", name)
		}
		rec := interruptedRecord{User: "alice", UID: aliceUID, Path: "a/b", Changes: []journalChange{{mk(name), t0}}}
		if err := rec.validate(); err == nil {
			t.Errorf("record with mkdir %q accepted", name)
		}
	}
}

func FuzzDecodePending(f *testing.F) {
	seed, _ := json.Marshal(newPending(validPlan(), t0))
	f.Add(seed)
	f.Add([]byte(`{"version":1}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		rec, err := decodePending(bytes.NewReader(data))
		if err != nil {
			return
		}
		// An accepted record can be rolled back by the worker and always
		// fits into an empty interrupted file.
		plan, err := json.Marshal(rec.plan(true))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeWorkerPlan(bytes.NewReader(plan)); err != nil {
			t.Fatalf("rollback plan rejected: %v", err)
		}
		_, out, merge, err := merged(nil, rec)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		if _, err := decodeInterrupted(bytes.NewReader(out)); err != nil {
			t.Fatalf("merged file rejected: %v", err)
		}
		interruptedViews(rec.User, []interruptedRecord{merge})
	})
}

func FuzzDecodeInterrupted(f *testing.F) {
	p := newPending(validPlan(), t0)
	_, seed, _, err := merged(nil, p)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte(`{"version":1,"records":[{}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		records, err := decodeInterrupted(bytes.NewReader(data))
		if err != nil {
			return
		}
		out, err := json.Marshal(interruptedFile{Version: journalVersion, Records: records})
		if err != nil {
			t.Fatal(err)
		}
		if len(out) <= maxInterruptedSize {
			if _, err := decodeInterrupted(bytes.NewReader(out)); err != nil {
				t.Fatalf("own encoding rejected: %v", err)
			}
		}
		// Merging keeps every recorded object.
		next, _, _, err := merged(records, p)
		if err != nil {
			return
		}
		for i, r := range records {
			if !reflect.DeepEqual(next[i].Changes[:len(r.Changes)], r.Changes) {
				t.Fatalf("record %d changed", i)
			}
		}
		for _, r := range records {
			for _, v := range interruptedViews(r.User, []interruptedRecord{r}) {
				for _, c := range v.Changes {
					if strings.ContainsFunc(c.Command+c.Entry, func(c rune) bool { return c < ' ' || c > '~' }) {
						t.Fatalf("view holds control or non-ASCII bytes: %q %q", c.Entry, c.Command)
					}
				}
			}
		}
	})
}
