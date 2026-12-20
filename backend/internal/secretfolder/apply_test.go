package secretfolder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// fakeUnit runs the real worker in process, on the temporary tree, in place of
// the transient unit.
type fakeUnit struct {
	e *testEnv
	// off makes changes unavailable; stuck keeps an earlier run open.
	off   error
	stuck bool
	// hook replaces a run; work runs the worker.
	hook  func(ctx context.Context, p workerPlan, work func() unitOutcome) unitOutcome
	plans []workerPlan
	// pending reports, per run, whether the pending file existed.
	pending []bool
}

func (f *fakeUnit) unavailable(_ context.Context, _ string, j *journal) error {
	return errors.Join(f.off, j.pendingErr, j.interruptedErr)
}
func (f *fakeUnit) open() bool   { return f.stuck }
func (f *fakeUnit) settle() bool { return !f.stuck }

func (f *fakeUnit) run(ctx context.Context, plan unitPlan) unitOutcome {
	p := plan.(workerPlan)
	f.plans = append(f.plans, p)
	_, err := os.Lstat(f.e.real(pendingFile))
	f.pending = append(f.pending, err == nil)
	work := func() unitOutcome { return f.work(f.e.worker(), p) }
	if f.hook != nil {
		return f.hook(ctx, p, work)
	}
	return work()
}

func (f *fakeUnit) work(w worker, p workerPlan) unitOutcome {
	in, err := json.Marshal(p)
	if err != nil {
		f.e.t.Fatal(err)
	}
	var out bytes.Buffer
	runErr := w.run(bytes.NewReader(in), &out)
	if err := readReady(&out); err != nil {
		f.e.t.Fatal(err)
	}
	result, err := readResult(&out)
	if err != nil {
		f.e.t.Fatal(err)
	}
	o := unitOutcome{result: result, sent: true, inactive: true}
	if runErr != nil {
		o.exit = errors.New("exit status 1")
	}
	return o
}

const (
	newRel  = "compose/new/deeper"
	looseIn = "/home/alice/compose/secrets"
)

// newChangeEnv has something to correct: the folder and its file are writable
// for the group.
func newChangeEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newEnv(t)
	e.chmod(looseIn, 0o770)
	e.chmod(secretFile, 0o660)
	return e
}

func (e *testEnv) plannedPreview(rel string, create bool, fix string) *PreviewResult {
	e.t.Helper()
	e.s.previews = dockeredit.PreviewLimiter{}
	out, err := e.s.Preview(e.t.Context(), "alice", grantA, PreviewRequest{Path: rel, Create: create, Fix: fix}, &AuditEvent{})
	if err != nil {
		e.t.Fatalf("Preview(%s, %v, %s) error = %v", rel, create, fix, err)
	}
	return out
}

// confirm applies the preview and returns the audit event of the apply.
func (e *testEnv) confirm(ctx context.Context, pre *PreviewResult) (*ApplyResult, *AuditEvent, error) {
	e.t.Helper()
	if pre.ConfirmNonce == "" {
		e.t.Fatalf("preview not releasable: %+v", pre.Findings)
	}
	ev := &AuditEvent{}
	out, err := e.s.Apply(ctx, "alice", grantA, ConfirmRequest{pre.ConfirmNonce, pre.Path}, ev, nil)
	return out, ev, err
}

// untouched is the state below /home without what an env file import needs.
func (e *testEnv) sameState(before map[string]fs.FileMode) {
	e.t.Helper()
	if got := e.state(); !maps.Equal(got, before) {
		e.t.Errorf("state = %v, want %v", got, before)
	}
}

func (e *testEnv) noJournal() {
	e.t.Helper()
	if p, i := e.content(pendingFile), e.content(interFile); p != "" || strings.Contains(i, "alice") {
		e.t.Errorf("journal left: pending %q, interrupted %q", p, i)
	}
}

func (e *testEnv) eventsOf(op string) []AuditEvent {
	var out []AuditEvent
	for _, ev := range e.events {
		if ev.Operation == op {
			out = append(out, ev)
		}
	}
	return out
}

// Step 9: a service of New offers create and fix if the host can run the
// folder unit, and refuses them if it cannot.
func TestChangesEnabledByNew(t *testing.T) {
	host := newFakeHost(t, "exit 0")
	bus := filepath.Join(host.dir, "bus")
	l, err := net.Listen("unix", bus)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for name, c := range map[string]struct {
		sdBooted string
		off      bool
	}{
		"systemd":    {host.dir, false},
		"no systemd": {filepath.Join(host.dir, "none"), true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.chmod(secretFile, 0o660)
			// start puts the fake in; take the control New built instead.
			u := newUnitControl(defaultHelperSocket, defaultDockerSocket)
			u.systemdRun, u.systemctl = host.systemdRun, host.systemctl
			u.sdBootedDir, u.busSocket = c.sdBooted, bus
			if _, ok := New(Config{}).unit.(*unitControl); !ok {
				t.Fatal("New did not build a unitControl")
			}
			e.s.unit = u
			list, err := e.s.List(t.Context(), "alice")
			if err != nil || list.ChangesUnavailable != c.off {
				t.Fatalf("List = %+v, %v; want changesUnavailable %t", list, err, c.off)
			}
			e.s.previews = dockeredit.PreviewLimiter{}
			pre, err := e.s.Preview(t.Context(), "alice", grantA, PreviewRequest{Path: rel, Fix: FixMinimal}, &AuditEvent{})
			if c.off {
				var fe *Error
				if !errors.As(err, &fe) || fe.Code != CodeUnavailable || !fe.ChangesUnavailable {
					t.Errorf("Preview = %v, want unavailable with changesUnavailable", err)
				}
				return
			}
			if err != nil || !pre.Releasable || pre.ConfirmNonce == "" || len(pre.Changes) != 1 {
				t.Errorf("Preview = %+v, %v; want one change and a nonce", pre, err)
			}
		})
	}
}

// SF-T-8, SF-T-39: success for create and fix.
func TestApplyChanges(t *testing.T) {
	for _, c := range []struct {
		name, rel string
		create    bool
		fix       string
		applied   []string
		undo      []string
	}{
		{"minimal", rel, false, FixMinimal,
			[]string{"chmod compose/secrets/app.env 0660>0640", "chmod compose/secrets 0770>0750"},
			[]string{"chmod 0660 -- '/home/alice/compose/secrets/app.env'", "chmod 0770 -- '/home/alice/compose/secrets'"}},
		{"strict", rel, false, FixStrict,
			[]string{"chmod compose/secrets/app.env 0660>0600", "chmod compose/secrets 0770>0700"},
			[]string{"chmod 0660 -- '/home/alice/compose/secrets/app.env'", "chmod 0770 -- '/home/alice/compose/secrets'"}},
		{"create", newRel, true, FixNone,
			[]string{"mkdir compose/new >0700", "mkdir compose/new/deeper >0700"},
			[]string{"rmdir -- '/home/alice/compose/new/deeper'", "rmdir -- '/home/alice/compose/new'"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(c.rel, c.create, c.fix)
			if pre.ChangesUnavailable || !strings.HasPrefix(pre.Commands[len(pre.Commands)-1], "# "+StoreName) ||
				len(pre.Commands) != len(pre.Changes)+1 {
				t.Errorf("preview = %+v", pre)
			}
			for i, ch := range pre.Changes {
				if pre.Commands[i] != ChangeCommand("alice", ch) {
					t.Errorf("command %d = %q", i, pre.Commands[i])
				}
			}
			out, ev, err := e.confirm(t.Context(), pre)
			if err != nil {
				t.Fatalf("Apply error = %v", err)
			}
			var applied []string
			for _, ch := range out.Applied {
				applied = append(applied, fmt.Sprintf("%s %s %s>%s", ch.Op, ch.Entry, ch.From, ch.To))
			}
			if !slices.Equal(applied, c.applied) || !slices.Equal(out.UndoCommands, c.undo) ||
				out.Create != c.create || out.Fix != c.fix || !out.Folder.Own || out.Folder.State != StateActive {
				t.Errorf("result = %q %q %+v", applied, out.UndoCommands, out)
			}
			made, changed := 0, 0
			for _, ch := range out.Applied {
				st, err := os.Stat(e.real("/home/alice/" + ch.Entry))
				if err != nil || fmt.Sprintf("%04o", st.Mode().Perm()) != ch.To {
					t.Errorf("%s: mode %v, %v", ch.Entry, st, err)
				}
				if ch.Op == opMkdir {
					made++
				} else {
					changed++
				}
			}
			if ev.Created != made || ev.Changed != changed || ev.RolledBack || ev.UnitStopped == nil || !*ev.UnitStopped ||
				ev.ID != out.Folder.ID {
				t.Errorf("audit = %+v", ev)
			}
			if !slices.Equal(e.unit.pending, []bool{true}) {
				t.Errorf("pending file at the runs = %v, want stored before the run", e.unit.pending)
			}
			if len(e.s.store.all()) != 1 {
				t.Errorf("stored %d folders", len(e.s.store.all()))
			}
			e.noJournal()
		})
	}
}

// Spec §7.6: the run leaves room for the stop inside the forward budget, and
// the rollback has a limit of its own, apart from the request.
func TestApplyDeadlines(t *testing.T) {
	e := newChangeEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	start := time.Now()
	e.unit.hook = func(run context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
		deadline, ok := run.Deadline()
		limit := forwardLimit - inactiveLimit
		if p.Rollback {
			limit = rollbackLimit
			if run.Err() != nil {
				t.Errorf("rollback context = %v", run.Err())
			}
		}
		if !ok || deadline.After(time.Now().Add(limit)) || deadline.Before(start) {
			t.Errorf("rollback %v: deadline in %v, limit %v", p.Rollback, time.Until(deadline), limit)
		}
		o := work()
		cancel() // the client is gone
		return o
	}
	before := e.state()
	_, ev, err := e.confirm(ctx, e.plannedPreview(rel, false, FixMinimal))
	checkFailed(t, err, true, false, FixMinimal)
	if ev.Reason != AbortCanceled || !ev.RolledBack || len(e.unit.plans) != 2 {
		t.Errorf("audit = %+v, %d runs", ev, len(e.unit.plans))
	}
	e.sameState(before)
	e.noJournal()
}

// checkFailed checks the fields every secret_folder_apply_failed needs.
func checkFailed(t *testing.T, err error, rolledBack, create bool, fix string) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeApplyFailed || e.RolledBack == nil || *e.RolledBack != rolledBack ||
		e.Create != create || e.Fix != fix || rolledBack && e.UndoCommands != nil {
		t.Fatalf("error = %v (%+v), want apply_failed rolledBack %v, create %v, fix %s", err, e, rolledBack, create, fix)
	}
	return e
}

// SF-T-7, SF-T-47: after the plan was sent every failure is rolled back.
func TestApplyRollback(t *testing.T) {
	type hook = func(e *testEnv, ctx context.Context, work func() unitOutcome) unitOutcome
	broken := func(err error) hook {
		return func(_ *testEnv, _ context.Context, work func() unitOutcome) unitOutcome {
			o := work()
			o.err, o.result = err, ""
			return o
		}
	}
	after := func(change func(*testEnv)) hook {
		return func(e *testEnv, _ context.Context, work func() unitOutcome) unitOutcome {
			o := work()
			change(e)
			return o
		}
	}
	addFolder := func(owner, rel string) func(*testEnv) {
		return func(e *testEnv) {
			if _, err := e.s.store.add(owner, aliceUID, rel, nil, time.Now()); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name, code, reason string
		run                hook
		stored             int
	}{
		{"half way", CodeApplyFailed, AbortUnitError, func(e *testEnv, _ context.Context, _ func() unitOutcome) unitOutcome {
			w := e.worker()
			w.before = func(i int) error {
				if i == 1 {
					return errors.New("disk full")
				}
				return nil
			}
			return e.unit.work(w, e.unit.plans[0])
		}, 0},
		{"worker says changed", CodeChanged, AbortChanged, func(*testEnv, context.Context, func() unitOutcome) unitOutcome {
			return unitOutcome{result: resultChanged, sent: true, inactive: true, exit: errors.New("exit status 1")}
		}, 0},
		{"worker says ok without doing", CodeApplyFailed, AbortVerifyFailed, func(*testEnv, context.Context, func() unitOutcome) unitOutcome {
			return unitOutcome{result: resultOK, sent: true, inactive: true}
		}, 0},
		{"timeout", CodeApplyFailed, AbortTimeout, broken(errUnitTimeout), 0},
		{"output", CodeApplyFailed, AbortOutputLimit, broken(errUnitOutput), 0},
		{"protocol", CodeApplyFailed, AbortUnitError, broken(errProtocol), 0},
		{"new finding outside the plan", CodeApplyFailed, AbortVerifyFailed,
			after(func(e *testEnv) {
				e.symlink("/etc", "/home/alice/compose/secrets/w")
				e.write(secretFile+".x", "", 0o666)
			}), 0},
		{"tree too large", CodeApplyFailed, AbortVerifyFailed, after(func(e *testEnv) {
			for i := range maxEntries {
				e.write(fmt.Sprintf("%s/f%03d", looseIn, i), "", 0o600)
			}
		}), 0},
		{"conflict", CodeApplyFailed, AbortStoreFailed, after(addFolder("alice", "compose")), 1},
		{"limit", CodeApplyFailed, AbortStoreFailed, after(func(e *testEnv) {
			for _, p := range []string{"a", "b", "c", "d"} {
				addFolder("alice", p)(e)
			}
		}), 4},
		{"store not writable", CodeApplyFailed, AbortStoreFailed,
			after(func(e *testEnv) { e.s.store.dir = e.real("/protected_hardlinks/x") }), 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(rel, false, FixMinimal)
			modes := e.state()
			e.unit.hook = func(ctx context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
				if p.Rollback {
					return work()
				}
				return c.run(e, ctx, work)
			}
			_, ev, err := e.confirm(t.Context(), pre)
			switch c.code {
			case CodeApplyFailed:
				checkFailed(t, err, true, false, FixMinimal)
			default:
				if codeOf(err) != c.code {
					t.Errorf("error = %v, want %s", err, c.code)
				}
			}
			if ev.Reason != c.reason || !ev.RolledBack || ev.Changed != 2 || len(e.unit.plans) != 2 || !e.unit.plans[1].Rollback {
				t.Errorf("audit = %+v, %d runs; want reason %s", ev, len(e.unit.plans), c.reason)
			}
			for p, mode := range modes {
				if got := e.state()[p]; got != mode {
					t.Errorf("%s = %v, want %v", p, got, mode)
				}
			}
			if n := len(e.s.store.all()); n != c.stored {
				t.Errorf("stored %d folders, want %d", n, c.stored)
			}
			e.noJournal()
		})
	}
}

// New folders must be without an ACL, and objects the same as planned.
func TestApplyVerifiesObjects(t *testing.T) {
	for name, change := range map[string]func(e *testEnv){
		"access ACL on a new folder": func(e *testEnv) {
			e.s.fs.aclState = func(fd int) (bool, bool, error) {
				var got, want syscall.Stat_t
				if err := errors.Join(syscall.Fstat(fd, &got), syscall.Stat(e.real("/home/alice/"+newRel), &want)); err != nil {
					return false, false, nil
				}
				return got.Ino == want.Ino, false, nil
			}
		},
		"new folder reopened": func(e *testEnv) { e.chmod("/home/alice/"+newRel, 0o750) },
		"parent mode":         func(e *testEnv) { e.chmod("/home/alice/compose", 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(newRel, true, FixNone)
			e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
				o := work()
				if !p.Rollback {
					change(e)
				}
				return o
			}
			_, ev, err := e.confirm(t.Context(), pre)
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != CodeApplyFailed || fe.RolledBack == nil || !fe.Create {
				t.Fatalf("error = %v (%+v)", err, fe)
			}
			if len(e.s.store.all()) != 0 || *fe.RolledBack != (name != "new folder reopened") {
				t.Errorf("rolledBack = %v, audit %+v, %d folders", *fe.RolledBack, ev, len(e.s.store.all()))
			}
		})
	}
}

// SF-T-41: the check after the run waits for the slot of the admin and ignores
// the global limit, so no other check causes a rollback.
func TestApplyVerifyWaitsForSlot(t *testing.T) {
	e := newChangeEnv(t)
	pre := e.plannedPreview(rel, false, FixMinimal)
	e.unit.hook = func(_ context.Context, _ workerPlan, work func() unitOutcome) unitOutcome {
		o := work()
		release, ok := e.s.acquireCheck("alice")
		if !ok {
			t.Fatal("slot taken")
		}
		for i := range maxChecks {
			e.s.acquireCheck(fmt.Sprintf("other%d", i))
		}
		time.AfterFunc(50*time.Millisecond, release)
		return o
	}
	if _, _, err := e.confirm(t.Context(), pre); err != nil {
		t.Fatalf("Apply error = %v", err)
	}
}

// SF-T-42: a failed rollback answers rolledBack false with the commands, and
// the pending plan moves to interrupted once the unit is inactive.
func TestApplyRollbackFails(t *testing.T) {
	undo := []string{"chmod 0660 -- '/home/alice/compose/secrets/app.env'", "chmod 0770 -- '/home/alice/compose/secrets'"}
	for _, c := range []struct {
		name string
		back unitOutcome
		kept bool // the pending file stays
	}{
		{"does nothing", unitOutcome{result: resultFailed, sent: true, inactive: true}, false},
		{"busy", unitOutcome{err: errUnitBusy}, true},
		{"not stopped", unitOutcome{sent: true, err: errUnitTimeout}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(rel, false, FixMinimal)
			e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
				if p.Rollback {
					return c.back
				}
				o := work()
				o.err = errUnitTimeout
				return o
			}
			_, ev, err := e.confirm(t.Context(), pre)
			fe := checkFailed(t, err, false, false, FixMinimal)
			if !slices.Equal(fe.UndoCommands, undo) || ev.Reason != AbortRollbackFailed || ev.RolledBack || ev.Changed != 2 {
				t.Errorf("undo = %q, audit %+v", fe.UndoCommands, ev)
			}
			if got := e.content(pendingFile) != ""; got != c.kept {
				t.Errorf("pending file kept = %v, want %v", got, c.kept)
			}
			if got := len(e.eventsOf(OpApplyInterrupted)); got == 0 != c.kept {
				t.Errorf("apply_interrupted events = %d", got)
			}
			if len(e.s.store.all()) != 0 {
				t.Error("release stored")
			}
		})
	}
}

// SF-T-24, SF-T-33: an unproven unit keeps the pending file, apply stays busy
// and revoke works; once proven the plan moves to interrupted.
func TestApplyUnitNotStopped(t *testing.T) {
	e := newChangeEnv(t)
	e.release("bob", rel)
	pre := e.plannedPreview(rel, false, FixMinimal)
	e.unit.hook = func(_ context.Context, _ workerPlan, work func() unitOutcome) unitOutcome {
		o := work()
		o.inactive, o.err = false, errUnitTimeout
		e.unit.stuck = true
		return o
	}
	_, ev, err := e.confirm(t.Context(), pre)
	checkFailed(t, err, false, false, FixMinimal)
	if len(e.unit.plans) != 1 || ev.UnitStopped == nil || *ev.UnitStopped || e.content(pendingFile) == "" ||
		e.content(interFile) != "" {
		t.Fatalf("runs %d, audit %+v; want no rollback and the pending file", len(e.unit.plans), ev)
	}
	pending := e.content(pendingFile)

	// Nothing that changes runs while the unit is not proven inactive.
	e.unit.hook = nil
	e.chmod(secretFile, 0o660)
	e.chmod(looseIn, 0o770)
	_, _, err = e.confirm(t.Context(), e.plannedPreview(rel, false, FixMinimal))
	if codeOf(err) != CodeBusy || len(e.unit.plans) != 1 || e.content(pendingFile) != pending {
		t.Errorf("second apply = %v, %d runs; want busy", err, len(e.unit.plans))
	}
	rp, err := e.s.RevokePreview("alice", grantA, e.s.store.all()[0].ID, &AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Revoke("alice", grantA, rp.ID, ConfirmRequest{rp.ConfirmNonce, rel}, &AuditEvent{}); err != nil {
		t.Errorf("Revoke error = %v", err)
	}

	// Proven inactive: the next apply transfers first, which changes what the
	// nonce binds.
	stale := e.plannedPreview(rel, false, FixMinimal)
	e.unit.stuck = false
	if _, _, err := e.confirm(t.Context(), stale); codeOf(err) != CodeChanged {
		t.Errorf("apply after transfer = %v, want changed", err)
	}
	got := e.eventsOf(OpApplyInterrupted)
	if e.content(pendingFile) != "" || len(got) != 1 || got[0].User != "alice" || got[0].Path != rel || got[0].Changed != 2 {
		t.Errorf("events = %+v", got)
	}

	// SF-T-32: only a success of the same admin removes the entry.
	list, err := e.s.List(t.Context(), "alice")
	if err != nil || len(list.Interrupted) != 1 || len(list.Interrupted[0].Changes) != 2 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if other, err := e.s.List(t.Context(), "bob"); err != nil || len(other.Interrupted) != 0 {
		t.Errorf("List(bob) = %+v, %v", other, err)
	}
	next := e.plannedPreview(rel, false, FixMinimal)
	if !slices.Contains(next.Warnings, WarnInterruptedCleared) {
		t.Errorf("warnings = %v", next.Warnings)
	}
	if _, _, err := e.confirm(t.Context(), next); err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	if _, ok := e.s.journal.entry("alice", aliceUID, rel); ok {
		t.Error("interrupted entry left")
	}
}

// SF-T-44: without a sent plan there is no interrupted entry, also if the unit
// is proven inactive only later.
func TestApplyPlanNotSent(t *testing.T) {
	for _, c := range []struct {
		name     string
		out      unitOutcome
		code     string
		rollback bool // rolledBack
		reason   string
	}{
		{"not ready", unitOutcome{inactive: true, err: errProtocol}, CodeApplyFailed, true, AbortUnitError},
		{"timeout", unitOutcome{inactive: true, err: errUnitTimeout}, CodeApplyFailed, true, AbortTimeout},
		{"busy", unitOutcome{err: errUnitBusy}, CodeBusy, false, ""},
		{"not stopped", unitOutcome{err: errProtocol}, CodeApplyFailed, false, AbortRollbackFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(rel, false, FixMinimal)
			before := e.state()
			e.unit.hook = func(context.Context, workerPlan, func() unitOutcome) unitOutcome { return c.out }
			_, ev, err := e.confirm(t.Context(), pre)
			if c.code == CodeApplyFailed {
				checkFailed(t, err, c.rollback, false, FixMinimal)
			} else if codeOf(err) != c.code {
				t.Errorf("error = %v, want %s", err, c.code)
			}
			if ev.Reason != c.reason || ev.Changed != 0 || len(e.unit.plans) != 1 {
				t.Errorf("audit = %+v, %d runs", ev, len(e.unit.plans))
			}
			e.sameState(before)
			if kept := e.content(pendingFile) != ""; kept == c.out.inactive {
				t.Errorf("pending file kept = %v", kept)
			}
			// The next apply discards it instead of transferring it.
			e.unit.hook = nil
			if _, _, err := e.confirm(t.Context(), e.plannedPreview(rel, false, FixMinimal)); err != nil {
				t.Fatalf("next apply = %v", err)
			}
			e.noJournal()
		})
	}
}

// SF-T-25, SF-T-51: a pending file that is not durable changes nothing.
func TestApplyPendingFails(t *testing.T) {
	for name, breakIt := range map[string]func(e *testEnv){
		"not durable":  func(e *testEnv) { e.s.journal.sync = func(string) error { return errors.New("io") } },
		"not writable": func(e *testEnv) { e.s.journal.dir = e.real("/protected_hardlinks/x") },
	} {
		t.Run(name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(newRel, true, FixNone)
			before := e.state()
			breakIt(e)
			_, ev, err := e.confirm(t.Context(), pre)
			checkFailed(t, err, true, true, FixNone)
			if ev.Reason != AbortPendingFailed || !ev.RolledBack || len(e.unit.plans) != 0 {
				t.Errorf("audit = %+v, %d runs", ev, len(e.unit.plans))
			}
			e.sameState(before)
			e.noJournal()
		})
	}
}

// SF-T-48: no room in interrupted stops before the first change.
func TestApplyInterruptedLimit(t *testing.T) {
	e := newChangeEnv(t)
	for i := range maxRecordsPerUID {
		abort(t, e.s.journal, planFor("alice", aliceUID, fmt.Sprintf("p%d", i)), t0)
	}
	_, _, err := e.confirm(t.Context(), e.plannedPreview(rel, false, FixMinimal))
	if codeOf(err) != CodeLimit || len(e.unit.plans) != 0 || e.content(pendingFile) != "" {
		t.Errorf("Apply = %v, %d runs; want limit", err, len(e.unit.plans))
	}
}

// SF-T-6, SF-T-40: a differing change list ends before the first change.
func TestApplyPlanChanged(t *testing.T) {
	for name, change := range map[string]func(e *testEnv){
		"new writable file": func(e *testEnv) { e.write(looseIn+"/new", "", 0o666) },
		"mode":              func(e *testEnv) { e.chmod(secretFile, 0o620) },
		"interrupted entry": func(e *testEnv) { abort(e.t, e.s.journal, planFor("alice", aliceUID, rel), t0) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(rel, false, FixMinimal)
			change(e)
			before := e.state()
			_, ev, err := e.confirm(t.Context(), pre)
			if codeOf(err) != CodeChanged || ev.Reason != AbortChanged || len(e.unit.plans) != 0 {
				t.Errorf("Apply = %v, audit %+v", err, ev)
			}
			e.sameState(before)
		})
	}
}

// Spec §7.4 step 1: confirmName is checked before apply_start; a refusal
// stores nothing and uses up the nonce.
func TestApplyWrongConfirmName(t *testing.T) {
	for name, c := range map[string]struct {
		env func(*testing.T) *testEnv
		fix string
	}{
		"changes":    {newChangeEnv, FixMinimal},
		"no changes": {newEnv, FixNone},
	} {
		t.Run(name, func(t *testing.T) {
			e := c.env(t)
			pre := e.plannedPreview(rel, false, c.fix)
			if (len(pre.Changes) > 0) != (c.fix != FixNone) {
				t.Fatalf("changes = %+v", pre.Changes)
			}
			before := e.state()
			started := 0
			apply := func(confirmName string) error {
				_, err := e.s.Apply(t.Context(), "alice", grantA, ConfirmRequest{pre.ConfirmNonce, confirmName},
					&AuditEvent{}, func(AuditEvent) { started++ })
				return err
			}
			if err := apply("compose"); codeOf(err) != CodeInvalid {
				t.Errorf("Apply(wrong name) = %v, want %s", err, CodeInvalid)
			}
			if err := apply(rel); codeOf(err) != CodeNonce {
				t.Errorf("Apply(reused nonce) = %v, want %s", err, CodeNonce)
			}
			if started != 0 || len(e.unit.plans) != 0 || len(e.s.store.all()) != 0 {
				t.Errorf("started %d, runs %d, stored %d; want none", started, len(e.unit.plans), len(e.s.store.all()))
			}
			if p, i := e.content(pendingFile), e.content(interFile); p != "" || i != "" {
				t.Errorf("journal: pending %q, interrupted %q", p, i)
			}
			e.sameState(before)
		})
	}
}

func TestApplyChangesUnavailable(t *testing.T) {
	e := newChangeEnv(t)
	pre := e.plannedPreview(rel, false, FixMinimal)
	e.unit.off = errChangesUnavailable
	_, _, err := e.confirm(t.Context(), pre)
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != CodeUnavailable || !fe.ChangesUnavailable || len(e.unit.plans) != 0 {
		t.Errorf("Apply = %v", err)
	}
	e.s.previews = dockeredit.PreviewLimiter{}
	_, err = e.s.Preview(t.Context(), "alice", grantA, PreviewRequest{Path: rel, Fix: FixStrict}, &AuditEvent{})
	if !errors.As(err, &fe) || !fe.ChangesUnavailable {
		t.Errorf("Preview = %v", err)
	}
	e.chmod(looseIn, 0o700)
	e.chmod(secretFile, 0o600)
	if out := e.plannedPreview(rel, false, FixNone); !out.ChangesUnavailable || !out.Releasable {
		t.Errorf("Preview none = %+v", out)
	}
}

// SF-T-37, SF-21.
func TestApplyCorrectsRelease(t *testing.T) {
	setup := func(t *testing.T) (*testEnv, Folder) {
		e := newEnv(t)
		f := e.release("alice", rel)
		e.chmod(secretFile, 0o660)
		return e, f
	}
	t.Run("same entry", func(t *testing.T) {
		e, f := setup(t)
		out, _, err := e.confirm(t.Context(), e.plannedPreview(rel, false, FixMinimal))
		if err != nil || out.Folder.ID != f.ID || !slices.Equal(e.s.store.all(), []Folder{f}) {
			t.Fatalf("Apply = %+v, %v", out, err)
		}
		e.s.previews = dockeredit.PreviewLimiter{}
		_, err = e.s.Preview(t.Context(), "alice", grantA, PreviewRequest{Path: rel, Fix: FixMinimal}, &AuditEvent{})
		if codeOf(err) != CodeConflict {
			t.Errorf("Preview without changes = %v, want conflict", err)
		}
	})
	t.Run("revoked before apply", func(t *testing.T) {
		e, f := setup(t)
		pre := e.plannedPreview(rel, false, FixMinimal)
		if _, err := e.s.store.remove(f.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.confirm(t.Context(), pre); codeOf(err) != CodeChanged || len(e.unit.plans) != 0 || len(e.s.store.all()) != 0 {
			t.Errorf("Apply = %v", err)
		}
	})
	t.Run("revoked during the run", func(t *testing.T) {
		e, f := setup(t)
		e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
			if !p.Rollback {
				if _, err := e.s.store.remove(f.ID); err != nil {
					t.Fatal(err)
				}
			}
			return work()
		}
		_, ev, err := e.confirm(t.Context(), e.plannedPreview(rel, false, FixMinimal))
		if codeOf(err) != CodeChanged || !ev.RolledBack || len(e.s.store.all()) != 0 {
			t.Errorf("Apply = %v, audit %+v", err, ev)
		}
		e.noJournal()
	})
	t.Run("failed run keeps the entry", func(t *testing.T) {
		e, f := setup(t)
		e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
			o := work()
			if !p.Rollback {
				o.err = errUnitTimeout
			}
			return o
		}
		_, _, err := e.confirm(t.Context(), e.plannedPreview(rel, false, FixMinimal))
		checkFailed(t, err, true, false, FixMinimal)
		if !slices.Equal(e.s.store.all(), []Folder{f}) {
			t.Errorf("folders = %+v", e.s.store.all())
		}
	})
}

// SF-T-25: a pending file at the start is closed in the background.
func TestStartWithPending(t *testing.T) {
	e := newChangeEnv(t)
	if err := e.s.journal.writePending(planFor("alice", aliceUID, rel), t0); err != nil {
		t.Fatal(err)
	}
	pending := e.content(pendingFile)

	// The unit is not proven inactive: the plan stays, apply answers busy.
	e.unit.stuck = true
	e.start()
	_, _, err := e.confirm(t.Context(), e.plannedPreview(rel, false, FixMinimal))
	if codeOf(err) != CodeBusy || e.content(pendingFile) != pending {
		t.Errorf("Apply = %v", err)
	}

	e.unit.stuck, e.events = false, nil
	e.start()
	if e.content(pendingFile) != "" || len(e.eventsOf(OpApplyInterrupted)) != 1 || len(e.unit.plans) != 0 {
		t.Errorf("events = %+v, %d runs; want the entry and no rollback", e.events, len(e.unit.plans))
	}
}

// SF-T-43: a rejected journal file switches only the changes off.
func TestStartRejectedJournal(t *testing.T) {
	for file, reason := range map[string]string{pendingFile: ReasonPendingInvalid, interFile: ReasonInterruptedInvalid} {
		e := newEnv(t)
		e.mkdir("/state", 0o700)
		e.write(file, "{", 0o600)
		e.events = nil
		e.start()
		if got := e.eventsOf(OpStoreRejected); len(got) != 1 || got[0].Reason != reason {
			t.Errorf("events = %+v", e.events)
		}
		list, err := e.s.List(t.Context(), "alice")
		if err != nil || !list.ChangesUnavailable {
			t.Errorf("List = %+v, %v", list, err)
		}
		e.release("alice", rel)
		if e.content(file) != "{" {
			t.Error("journal file touched")
		}
	}
}

// SF-T-33: while the unit is not proven inactive no apply runs, also none
// without changes. A failed transfer of an ended run does not stop those.
func TestApplyWithoutChangesAndOpenRun(t *testing.T) {
	e := newEnv(t)
	abort(t, e.s.journal, planFor("alice", aliceUID, rel), t0)
	pre := e.mustPreview("alice", rel)
	e.unit.stuck = true
	if _, _, err := e.confirm(t.Context(), pre); codeOf(err) != CodeBusy {
		t.Errorf("Apply = %v, want busy", err)
	}
	if _, ok := e.s.journal.entry("alice", aliceUID, rel); !ok || len(e.s.store.all()) != 0 {
		t.Errorf("entry kept = %v, %d folders", ok, len(e.s.store.all()))
	}

	e = newEnv(t)
	if err := e.s.journal.writePending(planFor("alice", aliceUID, "other"), t0); err != nil {
		t.Fatal(err)
	}
	e.s.journal.dir = e.real("/protected_hardlinks/x") // the transfer fails
	if _, _, err := e.confirm(t.Context(), e.mustPreview("alice", rel)); err != nil {
		t.Errorf("Apply after a failed transfer = %v", err)
	}
	if _, pending := e.s.journal.pendingPlan(); !pending || len(e.s.store.all()) != 1 {
		t.Errorf("pending = %v, %d folders", pending, len(e.s.store.all()))
	}
}

// SF-T-9, SF-T-46: a check after the run that hangs ends at its time limit. It
// keeps the slot of its admin only.
func TestApplyVerifyHangs(t *testing.T) {
	e := newChangeEnv(t)
	e.release("bob", rel)
	pre := e.plannedPreview(rel, false, FixMinimal)
	second := e.plannedPreview(rel, false, FixMinimal)
	e.s.timeout = 500 * time.Millisecond
	block := make(chan struct{})
	defer func() {
		close(block)
		e.waitChecks()
	}()
	e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
		o := work()
		if !p.Rollback {
			e.s.fs.aclState = func(int) (bool, bool, error) { <-block; return false, false, nil }
		}
		return o
	}
	_, ev, err := e.confirm(t.Context(), pre)
	checkFailed(t, err, false, false, FixMinimal)
	if ev.Reason != AbortRollbackFailed || len(e.unit.plans) != 2 {
		t.Errorf("audit = %+v, %d runs", ev, len(e.unit.plans))
	}
	if !e.s.applying.TryLock() {
		t.Fatal("applying is still held")
	}
	e.s.applying.Unlock()
	rp, err := e.s.RevokePreview("alice", grantA, e.s.store.all()[0].ID, &AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Revoke("alice", grantA, rp.ID, ConfirmRequest{rp.ConfirmNonce, rel}, &AuditEvent{}); err != nil {
		t.Errorf("Revoke = %v", err)
	}
	if _, _, err := e.confirm(t.Context(), second); codeOf(err) != CodeBusy {
		t.Errorf("second apply = %v, want busy", err)
	}
}

// SF-T-27: of two applies on the same folder one is busy.
func TestApplyParallel(t *testing.T) {
	e := newChangeEnv(t)
	first := e.plannedPreview(rel, false, FixMinimal)
	second := e.plannedPreview(rel, false, FixMinimal)
	running, goOn := make(chan struct{}), make(chan struct{})
	e.unit.hook = func(_ context.Context, _ workerPlan, work func() unitOutcome) unitOutcome {
		close(running) // a second forward run would panic
		<-goOn
		return work()
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, _, err := e.confirm(t.Context(), first); err != nil {
			t.Errorf("first apply = %v", err)
		}
	})
	<-running
	if _, _, err := e.confirm(t.Context(), second); codeOf(err) != CodeBusy {
		t.Errorf("second apply = %v, want busy", err)
	}
	close(goOn)
	wg.Wait()
	if len(e.s.store.all()) != 1 || len(e.unit.plans) != 1 {
		t.Errorf("%d folders, %d runs", len(e.s.store.all()), len(e.unit.plans))
	}
}

// §7.4 step 4: the release folder is compared by dev and ino also after
// changes, not only the objects of the plan.
func TestApplyVerifiesReleaseFolder(t *testing.T) {
	e := newChangeEnv(t)
	// Only the parent needs a change; the folder itself is not in the plan.
	e.chmod(looseIn, 0o700)
	e.chmod(secretFile, 0o600)
	e.chmod("/home/alice/compose", 0o770)
	pre := e.plannedPreview(rel, false, FixMinimal)
	e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
		o := work()
		if !p.Rollback {
			if err := os.Rename(e.real(looseIn), e.real(looseIn+".old")); err != nil {
				t.Fatal(err)
			}
			e.mkdir(looseIn, 0o700)
			e.write(secretFile, "A=other\n", 0o600)
		}
		return o
	}
	_, ev, err := e.confirm(t.Context(), pre)
	checkFailed(t, err, true, false, FixMinimal)
	if ev.Reason != AbortVerifyFailed || len(e.s.store.all()) != 0 {
		t.Errorf("audit = %+v, %d folders", ev, len(e.s.store.all()))
	}
	e.noJournal()
}

// §7.5: a missing new folder counts as removed only below the parent the plan
// recorded; a missing home or a moved parent proves nothing.
func TestApplyRollbackChecksParent(t *testing.T) {
	move := func(e *testEnv, from string) {
		if err := os.Rename(e.real(from), e.real(from+".moved")); err != nil {
			e.t.Fatal(err)
		}
	}
	for name, change := range map[string]func(e *testEnv){
		"parent moved": func(e *testEnv) { move(e, "/home/alice/compose") },
		"parent replaced": func(e *testEnv) {
			move(e, "/home/alice/compose")
			e.mkdir("/home/alice/compose", 0o750)
		},
		"home missing": func(e *testEnv) { move(e, "/home/alice") },
	} {
		t.Run(name, func(t *testing.T) {
			e := newChangeEnv(t)
			pre := e.plannedPreview(newRel, true, FixNone)
			e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
				if p.Rollback {
					change(e)
					return unitOutcome{result: resultFailed, sent: true, inactive: true}
				}
				o := work()
				o.err = errUnitTimeout
				return o
			}
			_, ev, err := e.confirm(t.Context(), pre)
			fe := checkFailed(t, err, false, true, FixNone)
			want := []string{"rmdir -- '/home/alice/compose/new/deeper'", "rmdir -- '/home/alice/compose/new'"}
			if !slices.Equal(fe.UndoCommands, want) || ev.Reason != AbortRollbackFailed || ev.RolledBack {
				t.Errorf("undo = %q, audit %+v", fe.UndoCommands, ev)
			}
			if _, ok := e.s.journal.entry("alice", aliceUID, newRel); !ok {
				t.Error("no interrupted entry")
			}
		})
	}
}

// New folders directly below the home have the home as their parent.
func TestApplyRollbackNewFolderInHome(t *testing.T) {
	e := newChangeEnv(t)
	pre := e.plannedPreview("fresh/secrets", true, FixNone)
	e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
		o := work()
		if !p.Rollback {
			o.err = errUnitTimeout
		}
		return o
	}
	before := e.state()
	_, ev, err := e.confirm(t.Context(), pre)
	checkFailed(t, err, true, true, FixNone)
	if !ev.RolledBack {
		t.Errorf("audit = %+v", ev)
	}
	e.sameState(before)
	e.noJournal()
}

// §7.5: a crash after the release was stored and before the pending file was
// removed keeps the release; interrupted is written nevertheless.
func TestCrashAfterStore(t *testing.T) {
	e := newChangeEnv(t)
	pre := e.plannedPreview(rel, false, FixMinimal)
	// The store syncs its directory after the rename: the release is on disk.
	e.s.store.sync = func(string) error { panic("crash") }
	func() {
		defer func() {
			if r := recover(); r != "crash" {
				t.Fatalf("recover() = %v, want the crash", r)
			}
		}()
		_, _, _ = e.confirm(t.Context(), pre)
	}()
	stored := e.content("/state/" + StoreName)
	if stored == "" || e.content(pendingFile) == "" || e.content(interFile) != "" {
		t.Fatalf("after the crash: store %q, pending %q", stored, e.content(pendingFile))
	}
	changed := e.state()

	e.events = nil
	e.start()
	if len(e.s.store.all()) != 1 || e.content("/state/"+StoreName) != stored {
		t.Errorf("release = %+v, want kept", e.s.store.all())
	}
	rec, ok := e.s.journal.entry("alice", aliceUID, rel)
	if !ok || len(rec.Changes) != 2 || e.content(pendingFile) != "" {
		t.Fatalf("interrupted = %+v, %v", rec, ok)
	}
	want := []AuditEvent{{Operation: OpApplyInterrupted, Outcome: "interrupted", User: "alice", Path: rel,
		ID: e.s.store.all()[0].ID, Owner: "alice", OwnerUID: aliceUID, Changed: 2}}
	if got := e.eventsOf(OpApplyInterrupted); !reflect.DeepEqual(got, want) {
		t.Errorf("apply_interrupted = %+v", got)
	}
	// No automatic rollback.
	if len(e.unit.plans) != 1 {
		t.Errorf("%d runs, want the forward run only", len(e.unit.plans))
	}
	e.sameState(changed)
}

// §7.4 step 5: whether the corrected release still exists is decided under the
// write lock of the store, after a revoke that is being written.
func TestKeepWaitsForRevoke(t *testing.T) {
	e := newEnv(t)
	f := e.release("alice", rel)
	writing, goOn := make(chan struct{}), make(chan struct{})
	e.s.store.sync = func(string) error {
		close(writing)
		<-goOn
		return nil
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := e.s.store.remove(f.ID); err != nil {
			t.Error(err)
		}
	})
	<-writing
	kept := make(chan error, 1)
	wg.Go(func() {
		_, err := e.s.keep("alice", rel, folderPlan{existing: &f}, &AuditEvent{})
		kept <- err
	})
	select {
	case err := <-kept:
		t.Errorf("keep during the write = %v, want it to wait", err)
	case <-time.After(50 * time.Millisecond):
		close(goOn)
		if err := <-kept; !errors.Is(err, errNotFound) {
			t.Errorf("keep = %v, want not found", err)
		}
		wg.Wait()
		return
	}
	close(goOn)
	wg.Wait()
}
