package secretfolder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

const secretFile = "/home/alice/compose/secrets/app.env"

func TestValidPath(t *testing.T) {
	long := strings.Repeat("a", 64)
	for _, c := range []struct {
		in   string
		want bool
	}{
		{"compose", true}, {rel, true}, {"a/b/c/d/e/f/g/h", true}, {"a_b.c-d", true},
		{"", false}, {"/abs", false}, {"a/", false}, {"a//b", false}, {"..", false}, {"a/../b", false},
		{".ssh", false}, {"a/.env", false}, {"a b", false}, {"a\n", false}, {"a\x00", false},
		{"a/b/c/d/e/f/g/h/i", false}, {long, true}, {long + "a", false},
		{long + "/" + long + "/" + long + "/" + long, false},
	} {
		if got := ValidPath(c.in); got != c.want {
			t.Errorf("ValidPath(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// SF-T-1: the body names a relative path only.
func TestDecodePreview(t *testing.T) {
	for _, body := range []string{
		`{"path":"../x"}`, `{"path":"/abs"}`, `{"path":".ssh"}`, `{"path":"a","user":"bob"}`,
		`{"path":"a","path":"b"}`, `{"path":"a","fix":"all"}`, `{"path":"a"}{}`, `{}`,
		`{"path":"` + strings.Repeat("a", MaxBody) + `"}`,
	} {
		if _, err := DecodePreview(strings.NewReader(body)); codeOf(err) != CodeInvalid {
			t.Errorf("DecodePreview(%.40q) error = %v, want invalid_input", body, err)
		}
	}
	req, err := DecodePreview(strings.NewReader(`{"path":"a"}`))
	if err != nil || req.Fix != FixMinimal {
		t.Errorf("DecodePreview default = %+v, %v; want fix minimal", req, err)
	}
}

// Where changes are unavailable, nothing that would change the file system is
// accepted.
func TestChangesRefused(t *testing.T) {
	e := newEnv(t)
	e.unit.off = errChangesUnavailable
	for _, req := range []PreviewRequest{
		{Path: rel, Fix: FixMinimal}, {Path: rel, Fix: FixStrict}, {Path: rel, Fix: FixNone, Create: true},
		{Path: "compose/new", Fix: FixMinimal, Create: true},
	} {
		_, err := e.s.Preview(t.Context(), "alice", grantA, req, &AuditEvent{})
		var fe *Error
		if !errors.As(err, &fe) || fe.Code != CodeUnavailable || !fe.ChangesUnavailable {
			t.Errorf("Preview(%+v) error = %v, want unavailable with changesUnavailable", req, err)
		}
	}
	if _, err := os.Lstat(e.real("/home/alice/compose/new")); !os.IsNotExist(err) {
		t.Errorf("folder was created: %v", err)
	}
}

// SF-T-2, SF-9.
func TestAccountRules(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		change       func(*testEnv)
	}{
		{"not admin", AccountNotAdmin, func(e *testEnv) { e.admins["alice"] = false }},
		{"system uid", AccountUID, func(e *testEnv) { e.uids["alice"] = 999 }},
		{"nobody uid", AccountUID, func(e *testEnv) { e.uids["alice"] = 65534 }},
		{"foreign home", AccountHomeOwner, func(e *testEnv) { e.setOwner("/home/alice", bobUID) }},
		{"hardlinks", AccountHardlinks, func(e *testEnv) { os.WriteFile(e.s.hardlinksPath, []byte("0\n"), 0o600) }},
		{"other home", AccountHome, func(e *testEnv) {
			e.s.lookup = func(string) (uint32, string, error) { return aliceUID, "/srv/x", nil }
		}},
		{"unknown", AccountLookup, func(e *testEnv) { delete(e.uids, "alice") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.release("alice", rel)
			c.change(e)
			e.s.previews = dockeredit.PreviewLimiter{}
			_, err := e.preview("alice", rel)
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != CodeAccount || fe.Reason != c.reason {
				t.Errorf("Preview error = %v (%+v), want account %s", err, fe, c.reason)
			}
			got, err := e.read("alice", secretFile)
			if !errors.Is(err, dockeredit.ErrHostEnvRejected) || got.Inactive == nil || got.Inactive.Reason != ReasonAccount {
				t.Errorf("read = %+v, %v; want inactive release", got.Inactive, err)
			}
		})
	}
}

// SF-T-12 and SF-T-11: effect without restart, bound to the owner.
func TestReleaseReadRevoke(t *testing.T) {
	e := newEnv(t)
	if _, err := e.read("alice", secretFile); !errors.Is(err, dockeredit.ErrHostEnvOutside) {
		t.Fatalf("read before release error = %v, want outside", err)
	}
	f := e.release("alice", rel)
	got, err := e.read("alice", secretFile)
	if err != nil || got.Contents != "A=alice\n" || got.Name != "app.env" || got.FolderID != f.ID || !got.Secret {
		t.Fatalf("read = %+v, %v", got, err)
	}
	// SF-T-20: nobody else, and no empty actor.
	for _, actor := range []string{"bob", ""} {
		if _, err := e.read(actor, secretFile); !errors.Is(err, dockeredit.ErrHostEnvOutside) {
			t.Errorf("read as %q error = %v, want outside", actor, err)
		}
	}

	list, err := e.s.List(t.Context(), "bob")
	if err != nil || len(list.Folders) != 1 || list.Folders[0].Own || list.Folders[0].Owner != "alice" ||
		list.Folders[0].State != StateActive {
		t.Fatalf("List(bob) = %+v, %v", list, err)
	}
	ev := &AuditEvent{}
	pre, err := e.s.RevokePreview("bob", grantB, f.ID, ev)
	if err != nil || pre.Own || pre.Owner != "alice" || ev.Owner != "alice" || ev.OwnerUID != aliceUID {
		t.Fatalf("RevokePreview = %+v, %v", pre, err)
	}
	if _, err := e.s.Revoke("bob", grantB, f.ID, ConfirmRequest{pre.ConfirmNonce, rel}, ev); err != nil {
		t.Fatalf("Revoke error = %v", err)
	}
	if _, err := e.read("alice", secretFile); !errors.Is(err, dockeredit.ErrHostEnvOutside) {
		t.Errorf("read after revoke error = %v, want outside", err)
	}
	if _, err := e.s.RevokePreview("bob", grantB, f.ID, ev); codeOf(err) != CodeNotFound {
		t.Errorf("second revoke error = %v, want not found", err)
	}
}

// Revoke works while an apply holds its lock, with the switch off and with a
// missing folder.
func TestRevokeIndependent(t *testing.T) {
	e := newEnv(t)
	f := e.release("alice", rel)
	e.policy.AllowUISecretRoots = false
	os.RemoveAll(e.real("/home/alice/compose"))
	e.s.applying.Lock()
	defer e.s.applying.Unlock()
	pre, err := e.s.RevokePreview("alice", grantA, f.ID, &AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Revoke("alice", grantA, f.ID, ConfirmRequest{pre.ConfirmNonce, rel}, &AuditEvent{}); err != nil {
		t.Errorf("Revoke error = %v", err)
	}
}

// SF-T-10 and SF-T-26.
func TestNonces(t *testing.T) {
	e := newEnv(t)
	nonce := func() string { return e.mustPreview("alice", rel).ConfirmNonce }

	for name, try := range map[string]func(n string) error{
		"wrong name": func(n string) error { _, err := e.apply("alice", n, "compose"); return err },
		"foreign grant": func(n string) error {
			_, err := e.s.Apply(t.Context(), "alice", grantB, ConfirmRequest{n, rel}, &AuditEvent{}, nil)
			return err
		},
		"other user": func(n string) error { _, err := e.apply("bob", n, rel); return err },
		"expired": func(n string) error {
			e.s.now = func() time.Time { return time.Now().Add(3 * time.Minute) }
			defer func() { e.s.now = time.Now }()
			_, err := e.apply("alice", n, rel)
			return err
		},
	} {
		n := nonce()
		if err := try(n); codeOf(err) != CodeNonce && codeOf(err) != CodeInvalid {
			t.Errorf("%s: error = %v, want refusal", name, err)
		}
		if _, err := e.apply("alice", n, rel); codeOf(err) != CodeNonce {
			t.Errorf("%s: reuse error = %v, want conflict", name, err)
		}
	}
	n := nonce()
	if _, err := e.s.Revoke("alice", grantA, "0123456789abcdef", ConfirmRequest{n, rel}, &AuditEvent{}); codeOf(err) != CodeNonce {
		t.Errorf("apply nonce for revoke: error = %v, want conflict", err)
	}
	f := e.release("alice", rel)
	pre, err := e.s.RevokePreview("alice", grantA, f.ID, &AuditEvent{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.apply("alice", pre.ConfirmNonce, rel); codeOf(err) != CodeNonce {
		t.Errorf("revoke nonce for apply: error = %v, want conflict", err)
	}
	if len(e.s.store.all()) != 1 {
		t.Errorf("folders = %d, want 1", len(e.s.store.all()))
	}
}

func TestPreviewFindings(t *testing.T) {
	dir := "/home/alice/compose/secrets"
	for _, c := range []struct {
		name       string
		change     func(*testEnv)
		want       []string
		releasable bool
	}{
		{"clean", func(*testEnv) {}, nil, true},
		{"missing", func(e *testEnv) { os.RemoveAll(e.real(dir)) }, []string{"missing " + rel}, false},
		{"home writable", func(e *testEnv) { e.chmod("/home/alice", 0o770) }, []string{"group_or_other_writable ."}, false},
		{"file writable", func(e *testEnv) { e.chmod(secretFile, 0o620) },
			[]string{"group_or_other_writable " + rel + "/app.env"}, false},
		{"setgid and writable", func(e *testEnv) { e.chmod(dir, 0o770|os.ModeSetgid) },
			[]string{"group_or_other_writable " + rel, "special_bits " + rel}, false},
		{"loose", func(e *testEnv) { e.chmod(secretFile, 0o644) }, []string{"loose_mode " + rel + "/app.env"}, true},
		{"foreign file", func(e *testEnv) { e.setOwner(secretFile, 0) }, []string{"foreign_owner " + rel + "/app.env"}, false},
		{"symlink in chain", func(e *testEnv) {
			os.RemoveAll(e.real(dir))
			e.symlink(e.real("/home/bob/compose/secrets"), dir)
		}, []string{"symlink " + rel}, false},
		{"symlink entry", func(e *testEnv) { e.symlink("/etc/passwd", dir+"/link") },
			[]string{"symlink_entry " + rel + "/link"}, true},
		{"hardlink", func(e *testEnv) { os.Link(e.real(secretFile), e.real(dir+"/copy")) },
			[]string{"hardlinked " + rel + "/app.env", "hardlinked " + rel + "/copy"}, true},
		{"fifo", func(e *testEnv) { syscall.Mkfifo(e.real(dir+"/pipe"), 0o600) },
			[]string{"special_file " + rel + "/pipe"}, true},
		{"unreadable file", func(e *testEnv) { e.chmod(secretFile, 0o000) }, []string{"unreadable " + rel + "/app.env"}, true},
		{"unsupported name", func(e *testEnv) { e.write(dir+"/.env", "", 0o600) }, []string{"name_unsupported " + rel + "/.env"}, true},
		{"compose", func(e *testEnv) { e.write(dir+"/compose.yaml", "", 0o600) },
			[]string{"contains_compose_files " + rel + "/compose.yaml"}, true},
		{"policy overlap", func(e *testEnv) { e.policy.SecretRoots = []string{"/home/alice/compose"} },
			[]string{"policy_overlap " + rel}, false},
		{"system", func(e *testEnv) { e.chmod("/home", 0o777) }, []string{"system_untrusted "}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			c.change(e)
			out := e.mustPreview("alice", rel)
			got := findings(out.Findings)
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("findings = %q, want %q", got, c.want)
			}
			if out.Releasable != c.releasable || (out.ConfirmNonce != "") != c.releasable {
				t.Errorf("releasable = %v, nonce %q; want %v", out.Releasable, out.ConfirmNonce, c.releasable)
			}
		})
	}
}

// SF-T-36.
func TestLooseModeWarning(t *testing.T) {
	e := newEnv(t)
	e.chmod(secretFile, 0o644)
	pre := e.mustPreview("alice", rel)
	out, err := e.apply("alice", pre.ConfirmNonce, rel)
	if err != nil || !slices.Contains(pre.Warnings, WarnLooseMode) || !slices.Contains(out.Warnings, WarnLooseMode) {
		t.Errorf("warnings = %v / %+v, %v", pre.Warnings, out, err)
	}
}

// SF-T-28: nothing below the first foreign segment is opened or reported.
func TestForeignSegmentStops(t *testing.T) {
	e := newEnv(t)
	e.setOwner("/home/alice/compose", 0)
	var opened []string
	e.s.fs.openBeneath = func(dirfd int, name string, flags int) (int, error) {
		opened = append(opened, name)
		return (&hostFS{}).beneath(dirfd, name, flags)
	}
	out := e.mustPreview("alice", rel)
	if got := findings(out.Findings); !slices.Equal(got, []string{"foreign_owner compose"}) {
		t.Errorf("findings = %q", got)
	}
	// Only the segment itself and the check that "compose.alt" is free.
	if !slices.Equal(opened, []string{"compose", "compose.alt"}) {
		t.Errorf("opened = %q", opened)
	}
}

// SF-T-5, SF-T-23: mounts and ACLs, faked because tests cannot create them.
func TestMountAndACL(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	mounted := func(at string) {
		e.s.fs.openBeneath = func(dirfd int, name string, flags int) (int, error) {
			if name == at {
				return -1, syscall.EXDEV
			}
			return (&hostFS{}).beneath(dirfd, name, flags)
		}
	}
	mounted(rel)
	got, err := e.read("alice", secretFile)
	if !errors.Is(err, dockeredit.ErrHostEnvRejected) || got.Contents != "" || got.Inactive == nil ||
		got.Inactive.Reason != ReasonMountBoundary {
		t.Errorf("read across mount = %+v, %v", got.Inactive, err)
	}
	mounted(rel + "/app.env") // mount on the file only
	if got, err := e.read("alice", secretFile); !errors.Is(err, dockeredit.ErrHostEnvRejected) || got.Inactive != nil {
		t.Errorf("read of mounted file = %+v, %v", got.Inactive, err)
	}
	e.s.fs.openBeneath = func(int, string, int) (int, error) { return -1, syscall.ENOSYS }
	if _, err := e.preview("alice", rel); codeOf(err) != CodeUnavailable {
		t.Errorf("without openat2: error = %v, want unavailable", err)
	}
	if _, err := e.read("alice", secretFile); !errors.Is(err, dockeredit.ErrHostEnvRejected) {
		t.Errorf("without openat2: read error = %v, want rejected", err)
	}
	e.s.fs.openBeneath = nil

	e.s.fs.aclState = func(int) (bool, bool, error) { return true, true, nil }
	// "/" already fails with a write ACL.
	if got, err := e.read("alice", secretFile); err == nil || got.Inactive == nil {
		t.Errorf("read with write ACL = %+v, %v", got.Inactive, err)
	}
	e.s.fs.aclState = func(int) (bool, bool, error) { return false, false, errors.New("boom") }
	if _, err := e.read("alice", secretFile); err == nil {
		t.Error("read with failing ACL check succeeded")
	}
}

// SF-T-21 and the file rules of the reader: no root alternative.
func TestReadRejects(t *testing.T) {
	dir := "/home/alice/compose/secrets"
	for _, c := range []struct {
		name     string
		change   func(*testEnv)
		target   string
		want     error
		inactive string
	}{
		{"root file", func(e *testEnv) { e.setOwner(secretFile, 0) }, "app.env", dockeredit.ErrHostEnvRejected, ""},
		{"root folder", func(e *testEnv) { e.setOwner(dir, 0) }, "app.env", dockeredit.ErrHostEnvRejected, ReasonUntrustedOwner},
		{"root parent", func(e *testEnv) { e.setOwner("/home/alice/compose", 0) }, "app.env", dockeredit.ErrHostEnvRejected, ReasonUntrustedOwner},
		{"root subfolder", func(e *testEnv) {
			e.mkdir(dir+"/sub", 0o700)
			e.write(dir+"/sub/a", "A=1", 0o600)
			e.setOwner(dir+"/sub", 0)
		}, "sub/a", dockeredit.ErrHostEnvRejected, ""},
		{"writable folder", func(e *testEnv) { e.chmod(dir, 0o770) }, "app.env", dockeredit.ErrHostEnvRejected, ReasonUntrustedMode},
		{"folder gone", func(e *testEnv) { os.RemoveAll(e.real(dir)) }, "app.env", dockeredit.ErrHostEnvRejected, ReasonMissing},
		{"writable file", func(e *testEnv) { e.chmod(secretFile, 0o602) }, "app.env", dockeredit.ErrHostEnvRejected, ""},
		{"owner cannot read", func(e *testEnv) { e.chmod(secretFile, 0o200) }, "app.env", dockeredit.ErrHostEnvRejected, ""},
		{"missing file", func(*testEnv) {}, "other.env", dockeredit.ErrHostEnvMissing, ""},
		{"symlink file", func(e *testEnv) { e.symlink(e.real("/home/bob/compose/secrets/app.env"), dir+"/l") }, "l", dockeredit.ErrHostEnvRejected, ""},
		{"symlink dir", func(e *testEnv) { e.symlink(e.real("/home/bob/compose/secrets"), dir+"/l") }, "l/app.env", dockeredit.ErrHostEnvRejected, ""},
		{"hardlink", func(e *testEnv) { os.Link(e.real("/home/bob/compose/secrets/app.env"), e.real(dir+"/h")) }, "h", dockeredit.ErrHostEnvRejected, ""},
		{"fifo", func(e *testEnv) { syscall.Mkfifo(e.real(dir+"/p"), 0o600) }, "p", dockeredit.ErrHostEnvRejected, ""},
		{"too large", func(e *testEnv) {
			e.write(dir+"/big", strings.Repeat("a", dockeredit.MaxHostEnvFileBytes+1), 0o600)
		}, "big", dockeredit.ErrHostEnvRejected, ""},
		{"not utf-8", func(e *testEnv) { e.write(dir+"/bin", "\xff", 0o600) }, "bin", dockeredit.ErrHostEnvRejected, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.release("alice", rel)
			c.change(e)
			got, err := e.read("alice", dir+"/"+c.target)
			reason := ""
			if got.Inactive != nil {
				reason = got.Inactive.Reason
			}
			if !errors.Is(err, c.want) || got.Contents != "" || reason != c.inactive {
				t.Errorf("read = %q, inactive %q, %v; want %v, inactive %q", got.Contents, reason, err, c.want, c.inactive)
			}
		})
	}
}

// SF-T-3 and SF-T-6: the folder is swapped or changed between preview and apply.
func TestApplyDetectsChange(t *testing.T) {
	dir := "/home/alice/compose/secrets"
	for _, c := range []struct {
		name, want string
		change     func(*testEnv)
	}{
		{"symlink swap", CodeChanged, func(e *testEnv) {
			os.Rename(e.real(dir), e.real(dir+".old"))
			e.symlink(e.real("/home/bob/compose/secrets"), dir)
		}},
		{"new inode", CodeChanged, func(e *testEnv) {
			os.Rename(e.real(dir), e.real(dir+".old"))
			e.mkdir(dir, 0o700)
		}},
		{"mode", CodeBlocked, func(e *testEnv) { e.chmod(dir, 0o777) }},
		{"new entry", CodeBlocked, func(e *testEnv) { e.write(dir+"/w", "", 0o666) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			pre := e.mustPreview("alice", rel)
			c.change(e)
			if _, err := e.apply("alice", pre.ConfirmNonce, rel); codeOf(err) != c.want {
				t.Errorf("Apply error = %v, want %s", err, c.want)
			}
			if n := len(e.s.store.all()); n != 0 {
				t.Errorf("stored %d folders", n)
			}
		})
	}
}

// SF-T-9.
func TestTreeLimits(t *testing.T) {
	dir := "/home/alice/compose/secrets"
	t.Run("entries", func(t *testing.T) {
		e := newEnv(t)
		for i := range maxEntries {
			e.write(fmt.Sprintf("%s/f%03d", dir, i), "", 0o600)
		}
		out := e.mustPreview("alice", rel)
		if !out.Releasable || !slices.Contains(findings(out.Findings), "tree_too_large "+rel) {
			t.Errorf("preview = %v %q", out.Releasable, findings(out.Findings))
		}
	})
	t.Run("depth", func(t *testing.T) {
		e := newEnv(t)
		for _, p := range []string{"/1", "/1/2", "/1/2/3", "/1/2/3/4"} {
			e.mkdir(dir+p, 0o700)
		}
		if out := e.mustPreview("alice", rel); len(out.Findings) != 0 {
			t.Errorf("four levels: %q", findings(out.Findings))
		}
		e.write(dir+"/1/2/3/4/f", "", 0o600)
		if out := e.mustPreview("alice", rel); !slices.Contains(findings(out.Findings), "tree_too_large "+rel) {
			t.Errorf("five levels: %q", findings(out.Findings))
		}
	})
}

// SF-T-9 and SF-T-23: a hanging file system ends at the time limit and pins
// one goroutine only.
func TestHangingCheck(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	block := make(chan struct{})
	e.s.fs.aclState = func(int) (bool, bool, error) { <-block; return false, false, nil }
	e.s.timeout = 20 * time.Millisecond
	e.s.previews = dockeredit.PreviewLimiter{}
	if _, err := e.preview("alice", rel); codeOf(err) != CodeUnavailable {
		t.Errorf("preview error = %v, want unavailable", err)
	}
	e.s.previews = dockeredit.PreviewLimiter{}
	if _, err := e.preview("alice", rel); codeOf(err) != CodeBusy {
		t.Errorf("second preview error = %v, want busy", err)
	}
	// The reader has its own two second limit.
	got, err := e.read("alice", secretFile)
	if !errors.Is(err, dockeredit.ErrHostEnvRejected) || got.Inactive == nil || got.Inactive.Reason != ReasonTimeout {
		t.Errorf("read = %+v, %v; want timeout", got.Inactive, err)
	}
	close(block)
}

// waitChecks waits until no check holds a slot.
func (e *testEnv) waitChecks() {
	e.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		e.s.slotMu.Lock()
		n := len(e.s.checks)
		e.s.slotMu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("%d check slots still taken", n)
		}
	}
}

// SF-T-46: a hung home blocks the checks of its owner only, and the slot stays
// taken after the time limit until the system call returns.
func TestHangingCheckPerAdmin(t *testing.T) {
	e := newEnv(t)
	block := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(block) })
	defer unblock()
	e.s.fs.uidOf = func(logical string, st *syscall.Stat_t) uint32 {
		if strings.HasPrefix(logical, "/home/alice") {
			<-block
		}
		return e.uidOf(logical, st)
	}
	e.s.timeout = 500 * time.Millisecond
	if _, err := e.preview("alice", rel); codeOf(err) != CodeUnavailable {
		t.Fatalf("Preview(alice) error = %v, want unavailable", err)
	}
	for range 3 {
		e.s.previews = dockeredit.PreviewLimiter{}
		if _, err := e.preview("alice", rel); codeOf(err) != CodeBusy {
			t.Fatalf("Preview(alice) while hung error = %v, want busy", err)
		}
	}
	e.release("bob", rel) // preview and apply

	unblock()
	e.waitChecks()
	e.release("alice", rel)
}

// Previews of different admins run side by side.
func TestParallelChecks(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for _, actor := range []string{"alice", "bob"} {
		wg.Go(func() {
			if _, err := e.preview(actor, rel); err != nil {
				t.Errorf("Preview(%s) error = %v", actor, err)
			}
		})
	}
	wg.Wait()
	e.waitChecks()
}

// One slot per admin, a bounded number in total, no entry left behind.
func TestAcquireCheck(t *testing.T) {
	s := New(Config{})
	releases := make([]func(), maxChecks)
	for i := range releases {
		release, ok := s.acquireCheck(fmt.Sprintf("admin%d", i))
		if !ok {
			t.Fatalf("acquireCheck(admin%d) failed", i)
		}
		releases[i] = release
	}
	for _, actor := range []string{"admin0", "onemore"} {
		if _, ok := s.acquireCheck(actor); ok {
			t.Errorf("acquireCheck(%q) with all slots taken succeeded", actor)
		}
	}
	releases[0]()
	release, ok := s.acquireCheck("onemore")
	if !ok {
		t.Fatal("acquireCheck(onemore) after a release failed")
	}
	release()
	for _, release := range releases[1:] {
		release()
	}
	if len(s.checks) != 0 {
		t.Errorf("checks = %v, want empty", s.checks)
	}
}

func TestConflictsAndLimits(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	for _, p := range []string{rel, "compose", rel + "/sub"} {
		e.mkdir("/home/alice/"+p, 0o700)
		e.s.previews = dockeredit.PreviewLimiter{}
		if _, err := e.preview("alice", p); codeOf(err) != CodeConflict {
			t.Errorf("Preview(%s) error = %v, want conflict", p, err)
		}
	}
	// Checked again at apply, under the write lock (SF-T-27).
	e.mkdir("/home/alice/x/y", 0o700)
	a := e.mustPreview("alice", "x")
	b := e.mustPreview("alice", "x/y")
	if _, err := e.apply("alice", a.ConfirmNonce, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.apply("alice", b.ConfirmNonce, "x/y"); codeOf(err) != CodeConflict {
		t.Errorf("nested apply error = %v, want conflict", err)
	}
	for _, p := range []string{"c", "d"} {
		e.mkdir("/home/alice/"+p, 0o700)
		e.release("alice", p)
	}
	e.mkdir("/home/alice/e", 0o700)
	e.s.previews = dockeredit.PreviewLimiter{}
	if _, err := e.preview("alice", "e"); codeOf(err) != CodeLimit {
		t.Errorf("fifth folder error = %v, want limit", err)
	}
}

// SF-T-13, SF-T-30: switch.
func TestSwitchOff(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	e.policy.AllowUISecretRoots = false
	e.events = nil
	e.start()
	if len(e.events) != 1 || e.events[0].Operation != OpReleaseInactive || e.events[0].Reason != ReasonSwitchOff {
		t.Errorf("start events = %+v", e.events)
	}
	if _, err := e.preview("alice", rel); codeOf(err) != CodeDisabled {
		t.Errorf("preview error = %v, want disabled", err)
	}
	got, err := e.read("alice", secretFile)
	if !errors.Is(err, dockeredit.ErrHostEnvOutside) || got.Inactive == nil || got.Inactive.Reason != ReasonSwitchOff {
		t.Errorf("read = %+v, %v", got.Inactive, err)
	}
	list, err := e.s.List(t.Context(), "alice")
	if err != nil || list.Enabled || len(list.Folders) != 1 || list.Folders[0].State != StateBlocked {
		t.Errorf("list = %+v, %v", list, err)
	}
}

// SF-T-22 and SF-T-35: a later policy overlap blocks that entry only.
func TestPolicyOverlapLater(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	e.release("bob", rel)
	e.policy.SecretRoots = []string{"/home/alice/compose"}
	e.events = nil
	e.start()
	if len(e.events) != 1 || e.events[0].Reason != ReasonPolicyOverlap || e.events[0].Owner != "alice" {
		t.Errorf("start events = %+v", e.events)
	}
	got, _ := e.read("alice", secretFile)
	if got.Contents != "" || got.Inactive == nil || got.Inactive.Reason != ReasonPolicyOverlap {
		t.Errorf("alice read = %+v", got)
	}
	if got, err := e.read("bob", "/home/bob/compose/secrets/app.env"); err != nil || got.Contents != "A=bob\n" {
		t.Errorf("bob read = %v", err)
	}
	list, err := e.s.List(t.Context(), "alice")
	if err != nil || len(list.Folders) != 3 || list.Folders[2].Source != SourcePolicy || list.Folders[2].Path != "compose" ||
		list.Folders[0].State != StateBlocked {
		t.Errorf("list = %+v, %v", list, err)
	}
}

func TestUIDChanged(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	e.uids["alice"] = 1234
	got, err := e.read("alice", secretFile)
	if err == nil || got.Inactive == nil || got.Inactive.Reason != ReasonUIDChanged {
		t.Errorf("read = %+v, %v", got.Inactive, err)
	}
}

// SF-T-13 and SF-T-27: a rejected store switches everything off and is never
// overwritten.
func TestStoreRejected(t *testing.T) {
	entry := func(id, owner string, uid int, p string) string {
		return fmt.Sprintf(`{"id":%q,"owner":%q,"uid":%d,"path":%q,"createdAt":"2026-12-18T10:00:00Z"}`, id, owner, uid, p)
	}
	id := func(i int) string { return fmt.Sprintf("%016x", i) }
	file := func(entries ...string) string { return `{"version":1,"folders":[` + strings.Join(entries, ",") + `]}` }
	var many []string
	for i := range maxFolders + 1 {
		many = append(many, entry(id(i), fmt.Sprintf("u%d", i), 1000, "a"))
	}
	name := "/state/" + StoreName
	for n, content := range map[string]string{
		"garbage": "{", "version": `{"version":2,"folders":[]}`, "unknown field": `{"version":1,"folders":[],"x":1}`,
		"dotdot": file(entry(id(1), "alice", 1000, "../x")), "system uid": file(entry(id(1), "alice", 0, "a")),
		"id":       file(entry("x", "alice", 1000, "a")),
		"same id":  file(entry(id(1), "alice", 1000, "a"), entry(id(1), "bob", 1001, "a")),
		"nested":   file(entry(id(1), "alice", 1000, "a"), entry(id(2), "alice", 1000, "a/b")),
		"too many": file(many...), "too large": file() + strings.Repeat(" ", maxStoreSize),
	} {
		t.Run(n, func(t *testing.T) {
			e := newEnv(t)
			e.mkdir("/state", 0o700)
			e.write(name, content, 0o600)
			e.events = nil
			e.start()
			if len(e.events) != 1 || e.events[0].Operation != OpStoreRejected {
				t.Errorf("events = %+v", e.events)
			}
			if _, err := e.preview("alice", rel); codeOf(err) != CodeUnavailable {
				t.Errorf("preview error = %v", err)
			}
			if _, err := e.s.List(t.Context(), "alice"); codeOf(err) != CodeUnavailable {
				t.Errorf("list error = %v", err)
			}
			if _, err := e.s.RevokePreview("alice", grantA, id(1), &AuditEvent{}); codeOf(err) != CodeUnavailable {
				t.Errorf("revoke error = %v", err)
			}
			if got, err := os.ReadFile(e.real(name)); err != nil || string(got) != content {
				t.Errorf("store overwritten: %v", err)
			}
		})
	}
	for n, prepare := range map[string]func(*testEnv){
		"symlink": func(e *testEnv) {
			e.write("/state/other", file(), 0o600)
			e.symlink(e.real("/state/other"), name)
		},
		"group writable": func(e *testEnv) { e.write(name, file(), 0o620) },
		"writable dir":   func(e *testEnv) { e.write(name, file(), 0o600); e.chmod("/state", 0o777) },
	} {
		t.Run(n, func(t *testing.T) {
			e := newEnv(t)
			e.mkdir("/state", 0o700)
			prepare(e)
			e.start()
			if !e.s.storeBroken {
				t.Error("store accepted")
			}
		})
	}
}

func TestStorePersists(t *testing.T) {
	e := newEnv(t)
	f := e.release("alice", rel)
	info, err := os.Stat(e.real("/state/" + StoreName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("store mode = %v, %v", info, err)
	}
	e.start()
	if got, ok := e.s.find(f.ID); !ok || got != f {
		t.Errorf("after restart = %+v, want %+v", got, f)
	}
	if entries, _ := os.ReadDir(e.real("/state")); len(entries) != 1 {
		t.Errorf("state directory holds %d entries", len(entries))
	}
}

// SF-T-19.
func TestCommands(t *testing.T) {
	dir := "/home/alice/compose/secrets"
	command := func(e *testEnv, code, entry string) (string, []string) {
		out := e.mustPreview("alice", rel)
		for _, f := range out.Findings {
			if f.Code == code && f.Entry == entry {
				// What the helper builds passes the check of dockpitd.
				w, ok := CheckManualCommand("alice", f.Code, f.Entry, f.ManualCommand)
				if !ok || w != "" && !slices.Contains(out.Warnings, w) {
					t.Errorf("CheckManualCommand(%q) = %q, %v with %v", f.ManualCommand, w, ok, out.Warnings)
				}
				return f.ManualCommand, out.Warnings
			}
		}
		t.Fatalf("no finding %s %s in %q", code, entry, findings(out.Findings))
		return "", nil
	}
	t.Run("foreign folder", func(t *testing.T) {
		e := newEnv(t)
		e.setOwner(dir, 0)
		got, warnings := command(e, FindForeignOwner, rel)
		want := "mv -n -T -- '" + dir + "' '" + dir + ".alt' && mkdir -m 0700 -- '" + dir + "'"
		if got != want || !slices.Contains(warnings, WarnRename) {
			t.Errorf("command = %q %v", got, warnings)
		}
		e.mkdir(dir+".alt", 0o700)
		if got, _ := command(e, FindForeignOwner, rel); got != "" {
			t.Errorf("command with existing .alt = %q", got)
		}
	})
	t.Run("readable foreign file", func(t *testing.T) {
		e := newEnv(t)
		e.chmod(secretFile, 0o644)
		e.setOwner(secretFile, 0)
		got, _ := command(e, FindForeignOwner, rel+"/app.env")
		p := "'" + secretFile + "'"
		want := "install -m 0600 -T -- " + p + " '" + secretFile + ".neu' && mv -T -- '" + secretFile + ".neu' " + p
		if got != want {
			t.Errorf("command = %q", got)
		}
	})
	t.Run("unreadable foreign file", func(t *testing.T) {
		e := newEnv(t)
		e.setOwner(secretFile, 0)
		got, warnings := command(e, FindForeignOwner, rel+"/app.env")
		if got != "sudo chown -h alice:alice -- '"+secretFile+"'" || !slices.Contains(warnings, WarnSudoChown) {
			t.Errorf("command = %q %v", got, warnings)
		}
	})
	t.Run("foreign home", func(t *testing.T) {
		e := newEnv(t)
		e.setOwner("/home/alice", 0)
		c, err := e.s.fs.walkChain("alice", 1000, strings.Split(rel, "/"))
		if c != nil {
			defer c.close()
		}
		if err != nil {
			t.Fatal(err)
		}
		warnings := e.s.fs.addCommands(c, "alice")
		f := c.items[0].Finding
		w, ok := CheckManualCommand("alice", f.Code, f.Entry, f.ManualCommand)
		if f.ManualCommand != "sudo chown -h alice:alice -- '/home/alice'" || !ok || w != WarnSudoChown ||
			!slices.Contains(warnings, w) {
			t.Errorf("finding %+v, warnings %v", f, warnings)
		}
	})
	t.Run("acl", func(t *testing.T) {
		e := newEnv(t)
		e.s.fs.aclState = func(fd int) (bool, bool, error) {
			var st syscall.Stat_t
			if err := syscall.Fstat(fd, &st); err != nil {
				return false, false, err
			}
			var want syscall.Stat_t
			syscall.Stat(e.real(dir), &want)
			return st.Ino == want.Ino, false, nil
		}
		if got, _ := command(e, FindACL, rel); got != "setfacl -P -b -k -- '"+dir+"'" {
			t.Errorf("command = %q", got)
		}
	})
	for _, name := range []string{"a'b", "a b", "a\nb", "a\x1b[2J", "-rf", ".hidden", "a‮b"} {
		t.Run(fmt.Sprintf("name %q", name), func(t *testing.T) {
			e := newEnv(t)
			e.write(dir+"/"+name, "", 0o666)
			e.setOwner(dir+"/"+name, 0)
			for _, f := range e.mustPreview("alice", rel).Findings {
				if f.ManualCommand != "" || strings.ContainsFunc(f.Entry, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
					t.Errorf("finding %+v: want no command and an escaped entry", f)
				}
			}
		})
	}
}

func FuzzValidPathAndDisplay(f *testing.F) {
	for _, s := range []string{rel, "../x", "a/.b", "a'b", "a\x1b", "a‮"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		shown, safe := display(s)
		if s != "" && s != "." && strings.ContainsFunc(shown, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
			t.Errorf("display(%q) = %q is not printable", s, shown)
		}
		if ValidPath(s) && (!safe || shown != s || strings.Contains(s, "'") || strings.Contains("/"+s+"/", "/../")) {
			t.Errorf("ValidPath(%q) accepted an unsafe path", s)
		}
	})
}

func FuzzDecodeStore(f *testing.F) {
	f.Add(`{"version":1,"folders":[{"id":"0123456789abcdef","owner":"alice","uid":1000,"path":"a","createdAt":"2026-12-18T10:00:00Z"}]}`)
	f.Add(`{"version":1,"folders":null}`)
	f.Fuzz(func(t *testing.T, s string) {
		folders, err := decodeStore(strings.NewReader(s))
		if err != nil {
			return
		}
		if len(folders) > maxFolders {
			t.Errorf("accepted %d folders", len(folders))
		}
		for _, f := range folders {
			if !validFolder(f.Owner, f.Path) || f.UID < minUID {
				t.Errorf("accepted %+v", f)
			}
		}
	})
}

// A hanging home must not delay the start of the helper; the release is
// reported once the time limit of its owner ran out.
func TestStartDoesNotWaitForHomes(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	e.release("bob", rel)
	block := make(chan struct{})
	defer close(block)
	events := make(chan AuditEvent, 4)
	s := New(Config{StateDir: e.real("/state"), Policy: e.policy, IsAdmin: func(string) bool { return true },
		Lookup: func(n string) (uint32, string, error) {
			if n == "alice" {
				<-block
			}
			return 0, "", errors.New("unknown")
		},
		Audit: func(ev AuditEvent) { events <- ev }})
	s.store.owner = e.s.store.owner
	s.ownerTimeout = 20 * time.Millisecond
	started := time.Now()
	s.Start()
	if d := time.Since(started); d > time.Second {
		t.Fatalf("Start took %v", d)
	}
	s.startup.Wait()
	first, second := <-events, <-events
	if first.Owner != "alice" || first.Reason != ReasonTimeout || second.Owner != "bob" || second.Reason != ReasonAccount {
		t.Errorf("events = %+v, %+v", first, second)
	}
}

// A hanging foreign home blocks its own entries only, at every call.
func TestListWithHangingForeignHome(t *testing.T) {
	e := newEnv(t)
	e.release("alice", rel)
	e.release("bob", rel)
	block := make(chan struct{})
	defer close(block)
	e.s.fs.uidOf = func(logical string, st *syscall.Stat_t) uint32 {
		if logical == "/home/bob" {
			<-block
		}
		return e.uidOf(logical, st)
	}
	e.s.ownerTimeout = 50 * time.Millisecond
	for range 2 {
		list, err := e.s.List(t.Context(), "alice")
		if err != nil || len(list.Folders) != 2 || list.Folders[0].State != StateActive ||
			list.Folders[1].State != StateBlocked || !slices.Equal(list.Folders[1].Codes, []string{ReasonTimeout}) {
			t.Fatalf("List = %+v, %v", list, err)
		}
	}
}

// A directory fsync that fails after the rename leaves the change in effect
// and is recorded as not_durable; a second attempt that works is not.
func TestStoreNotDurable(t *testing.T) {
	for _, c := range []struct {
		failures int
		reason   string
	}{{0, ""}, {1, ReasonNotDurable}} {
		e := newEnv(t)
		calls := 0
		e.s.store.sync = func(string) error {
			if calls++; calls <= c.failures {
				return errors.New("io error")
			}
			return nil
		}
		pre := e.mustPreview("alice", rel)
		ev := &AuditEvent{}
		out, err := e.s.Apply(t.Context(), "alice", grantA, ConfirmRequest{pre.ConfirmNonce, rel}, ev, nil)
		if err != nil || ev.Reason != c.reason || len(e.s.store.all()) != 1 {
			t.Fatalf("Apply with %d failures = %v, reason %q", c.failures, err, ev.Reason)
		}
		rp, err := e.s.RevokePreview("alice", grantA, out.Folder.ID, &AuditEvent{})
		if err != nil {
			t.Fatal(err)
		}
		calls, ev = 0, &AuditEvent{}
		_, err = e.s.Revoke("alice", grantA, out.Folder.ID, ConfirmRequest{rp.ConfirmNonce, rel}, ev)
		if err != nil || ev.Reason != c.reason || len(e.s.store.all()) != 0 {
			t.Errorf("Revoke with %d failures = %v, reason %q", c.failures, err, ev.Reason)
		}
	}
}

// Long escaped names are shortened and the findings bounded by size; what is
// left out never turns a blocked folder into a releasable one.
func TestFindingsBudget(t *testing.T) {
	for _, writable := range []bool{false, true} {
		e := newEnv(t)
		dir := "/home/alice/compose/secrets"
		long := strings.Repeat("\x01", 250)
		for range 3 {
			dir += "/" + long
			e.mkdir(dir, 0o700)
		}
		for i := range 150 {
			e.write(fmt.Sprintf("%s/%03d%s", dir, i, long[:240]), "", 0o600)
		}
		if writable {
			e.write(dir+"/zzz", "", 0o666)
		}
		out := e.mustPreview("alice", rel)
		raw, err := json.Marshal(out)
		if err != nil || len(raw) > 256<<10 {
			t.Fatalf("answer of %d bytes, %v", len(raw), err)
		}
		if len(out.Findings) == 0 || len(out.Findings) >= 150 {
			t.Errorf("findings = %d, want a bounded subset", len(out.Findings))
		}
		for _, f := range out.Findings {
			if len(f.Entry) > MaxEntryLen || len(f.ManualCommand) > MaxCommandLen {
				t.Fatalf("entry of %d bytes, command of %d", len(f.Entry), len(f.ManualCommand))
			}
		}
		if out.Releasable == writable || (out.ConfirmNonce == "") != writable {
			t.Errorf("writable %v: releasable = %v", writable, out.Releasable)
		}
	}
}

// Findings that do not fit are dropped from the answer only.
func TestBoundFindings(t *testing.T) {
	items := make([]item, maxEntries+5)
	for i := range items {
		items[i].Finding = Finding{Code: FindForeignOwner, Entry: strings.Repeat("a", MaxEntryLen+1),
			ManualCommand: strings.Repeat("c", MaxCommandLen+1)}
	}
	got := boundFindings(items, maxFindingsBytes)
	raw, err := json.Marshal(got)
	if err != nil || len(raw) > maxFindingsBytes+2 || len(got) == 0 || len(got[0].Entry) != MaxEntryLen || got[0].ManualCommand != "" {
		t.Errorf("boundFindings: %d findings, %d bytes, %v", len(got), len(raw), err)
	}
}
