package secretfolder

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

var update = flag.Bool("update", false, "rewrite testdata/dockpitd_contract.json")

// contractFile holds real answers of the helper; the tests of dockpitd run
// them through its projection (internal/api).
const contractFile = "testdata/dockpitd_contract.json"

type contract struct {
	Preview *PreviewResult `json:"preview"`
	Apply   *ApplyResult   `json:"apply"`
	// Failed are the fields of a secret_folder_apply_failed without a
	// rollback.
	Failed struct {
		RolledBack   *bool    `json:"rolledBack"`
		Create       bool     `json:"create"`
		Fix          string   `json:"fix"`
		UndoCommands []string `json:"undoCommands"`
	} `json:"failed"`
	List *ListResult `json:"list"`
	// Manual is a preview with every form of command of a finding below the
	// home.
	Manual *PreviewResult `json:"manual"`
}

// The answers of a correction with a name that has no command, of a failed
// rollback and of the list with the interrupted entry it leaves.
func TestContractAnswers(t *testing.T) {
	const id = "0123456789abcdef"
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	env := func() *testEnv {
		e := newChangeEnv(t)
		e.write(looseIn+"/with space", "", 0o660)
		e.s.now = func() time.Time { return at }
		return e
	}
	preview := func(e *testEnv) *PreviewResult {
		e.s.previews = dockeredit.PreviewLimiter{}
		out := e.plannedPreview(rel, false, FixStrict)
		return out
	}
	var got contract

	e := env()
	got.Preview = preview(e)
	out, _, err := e.confirm(t.Context(), got.Preview)
	if err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	out.Folder.ID, got.Apply = id, out
	nonce, expires := "AAAAAAAAAAAAAAAAAAAAAA", at.Add(dockeredit.NonceTTL)
	got.Preview.ConfirmNonce, got.Preview.ExpiresAt = nonce, &expires

	e = env()
	pre := preview(e)
	e.unit.hook = func(_ context.Context, p workerPlan, work func() unitOutcome) unitOutcome {
		if p.Rollback {
			return unitOutcome{result: resultFailed, sent: true, inactive: true}
		}
		o := work()
		o.err = errUnitTimeout
		return o
	}
	_, _, err = e.confirm(t.Context(), pre)
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != CodeApplyFailed {
		t.Fatalf("Apply error = %v", err)
	}
	got.Failed.RolledBack, got.Failed.Create, got.Failed.Fix = fe.RolledBack, fe.Create, fe.Fix
	got.Failed.UndoCommands = fe.UndoCommands
	if got.List, err = e.s.List(t.Context(), "alice"); err != nil || len(got.List.Interrupted) != 1 {
		t.Fatalf("List = %+v, %v", got.List, err)
	}

	got.Manual = manualPreview(t)

	data, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if *update {
		if err := os.WriteFile(contractFile, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(contractFile)
	if err != nil || string(want) != string(data) {
		t.Errorf("answers differ from %s (go test -run Contract -update): %v\n%s", contractFile, err, data)
	}
}

// manualPreview is a folder with a foreign subfolder, a readable and an
// unreadable foreign file and ACLs on the folder and on a file.
func manualPreview(t *testing.T) *PreviewResult {
	t.Helper()
	const dir = "/home/alice/compose/secrets"
	e := newEnv(t)
	e.mkdir(dir+"/sub", 0o700)
	e.setOwner(dir+"/sub", 0)
	e.write(dir+"/readable", "", 0o644)
	e.setOwner(dir+"/readable", 0)
	e.write(dir+"/unreadable", "", 0o600)
	e.setOwner(dir+"/unreadable", 0)
	var acl []uint64
	for _, p := range []string{dir, secretFile} {
		var st syscall.Stat_t
		if err := syscall.Stat(e.real(p), &st); err != nil {
			t.Fatal(err)
		}
		acl = append(acl, st.Ino)
	}
	e.s.fs.aclState = func(fd int) (bool, bool, error) {
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil {
			return false, false, err
		}
		return slices.Contains(acl, st.Ino), false, nil
	}
	out := e.mustPreview("alice", rel)
	commands := 0
	for _, f := range out.Findings {
		if f.ManualCommand != "" {
			commands++
		}
	}
	if commands != 5 || out.Releasable {
		t.Fatalf("%d commands, releasable %v: %+v", commands, out.Releasable, out.Findings)
	}
	return out
}

// A store failure without any change is an apply_failed with all fields.
func TestReleaseStoreFails(t *testing.T) {
	e := newEnv(t)
	pre := e.mustPreview("alice", rel)
	e.s.store.dir = e.real("/protected_hardlinks/x")
	ev := &AuditEvent{}
	_, err := e.s.Apply(t.Context(), "alice", grantA, ConfirmRequest{pre.ConfirmNonce, rel}, ev, nil)
	checkFailed(t, err, true, false, FixNone)
	if ev.Reason != AbortStoreFailed || !ev.RolledBack || len(e.unit.plans) != 0 {
		t.Errorf("audit = %+v", ev)
	}
}
