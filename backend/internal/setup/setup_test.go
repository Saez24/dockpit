package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/helperapi"
)

type rec struct {
	calls [][]string
	stdin []string
	fail  string
}

func (r *rec) run(stdin string, name string, args ...string) error {
	r.calls = append(r.calls, append([]string{name}, args...))
	r.stdin = append(r.stdin, stdin)
	if r.fail == name {
		return errors.New("fehler")
	}
	return nil
}

func newMgr(t *testing.T, groupLines string) (*Manager, *rec, *time.Time) {
	dir := t.TempDir()
	gf := filepath.Join(dir, "group")
	os.WriteFile(gf, []byte(groupLines), 0o644)
	r := &rec{}
	now := time.Unix(1_700_000_000, 0)
	m := New([]string{"dockpit-admin", "sudo", "wheel"}, filepath.Join(dir, "code"))
	m.GroupFile, m.Run = gf, r.run
	m.Now = func() time.Time { return now }
	return m, r, &now
}

const emptyGroups = "root:x:0:\nsudo:x:27:\ndockpit-admin:x:995:\nusers:x:100:bob\n"

func TestNeeded(t *testing.T) {
	m, _, _ := newMgr(t, emptyGroups)
	if !m.Needed() {
		t.Fatal("ohne Mitglieder muss Einrichtung nötig sein (Mitglied in users zählt nicht)")
	}
	m, _, _ = newMgr(t, "sudo:x:27:root\ndockpit-admin:x:995:\n")
	if !m.Needed() {
		t.Fatal("root als Mitglied zählt nicht")
	}
	m, _, _ = newMgr(t, "sudo:x:27:alex\n")
	if m.Needed() {
		t.Fatal("mit sudo-Mitglied nicht nötig")
	}
	m, _, _ = newMgr(t, "users:x:100:"+strings.Repeat("bob,", 20_000)+"\nsudo:x:27:alex\n")
	if m.Needed() {
		t.Fatal("bei Lesefehler darf das Setup nicht angeboten werden")
	}
}

func TestCreateFlow(t *testing.T) {
	m, r, _ := newMgr(t, emptyGroups)
	m.EnsureCode()
	code := ReadCode(m.CodeFile)
	if len(code) != 19 {
		t.Fatalf("Code-Datei: %q", code)
	}
	st, _ := os.Stat(m.CodeFile)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("Code-Datei muss 0600 sein: %v", st.Mode())
	}
	// Falscher Code
	if err := m.Create("AAAA-AAAA-AAAA-AAAA", "alex", "ein-langes-passwort", true); !errors.Is(err, helperapi.ErrBadCode) {
		t.Fatalf("falscher Code: %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatal("bei falschem Code darf nichts ausgeführt werden")
	}
	// Richtiger Code, Schreibweise egal
	if err := m.Create(strings.ToLower(strings.ReplaceAll(code, "-", " ")), "alex", "ein-langes-passwort", true); err != nil {
		t.Fatalf("Create: %v", err)
	}
	var useradd []string
	for _, c := range r.calls {
		if c[0] == "useradd" {
			useradd = c
		}
	}
	joined := strings.Join(useradd, " ")
	for _, want := range []string{"--shell /usr/sbin/nologin", "--groups dockpit-admin,sudo", "alex"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("useradd %q enthält nicht %q", joined, want)
		}
	}
	if r.stdin[len(r.stdin)-1] != "alex:ein-langes-passwort\n" {
		t.Fatalf("chpasswd stdin: %q", r.stdin[len(r.stdin)-1])
	}
	if _, err := os.Stat(m.CodeFile); err == nil {
		t.Fatal("Code-Datei muss nach Einrichtung gelöscht sein")
	}
}

func TestWithoutSudo(t *testing.T) {
	m, r, _ := newMgr(t, emptyGroups)
	m.EnsureCode()
	if err := m.Create(ReadCode(m.CodeFile), "alex", "ein-langes-passwort", false); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.calls {
		if c[0] == "useradd" && strings.Contains(strings.Join(c, " "), "sudo") {
			t.Fatalf("ohne sudo-Option darf keine sudo-Gruppe vergeben werden: %v", c)
		}
	}
}

func TestValidation(t *testing.T) {
	m, r, _ := newMgr(t, emptyGroups)
	m.EnsureCode()
	code := ReadCode(m.CodeFile)
	for _, c := range []struct{ user, pass string }{
		{"Root", "ein-langes-passwort"}, {"root", "ein-langes-passwort"}, {"a b", "ein-langes-passwort"},
		{"x;rm", "ein-langes-passwort"}, {"1abc", "ein-langes-passwort"}, {"-abc", "ein-langes-passwort"},
		{"alex", "kurz"}, {"alex", "ein-langes-passwort\nroot:hack"}, {"admin", "ein-langes-passwort"},
	} {
		err := m.Create(code, c.user, c.pass, false)
		if _, ok := errors.AsType[helperapi.InvalidInput](err); !ok {
			t.Fatalf("%q/%q: erwartet InvalidInput, war %v", c.user, c.pass, err)
		}
	}
	if len(r.calls) != 0 {
		t.Fatalf("bei Validierungsfehlern darf nichts ausgeführt werden: %v", r.calls)
	}
}

func TestCodeRotatesAfterBadAttemptsAndExpiry(t *testing.T) {
	m, _, now := newMgr(t, emptyGroups)
	m.EnsureCode()
	first := ReadCode(m.CodeFile)
	for range 5 {
		m.Create("FALSCH", "alex", "ein-langes-passwort", false)
	}
	second := ReadCode(m.CodeFile)
	if second == first {
		t.Fatal("Code muss nach 5 Fehlversuchen rotieren")
	}
	if err := m.Create(first, "alex", "ein-langes-passwort", false); !errors.Is(err, helperapi.ErrBadCode) {
		t.Fatal("alter Code darf nicht mehr gelten")
	}
	*now = now.Add(61 * time.Minute)
	if err := m.Create(second, "alex", "ein-langes-passwort", false); !errors.Is(err, helperapi.ErrBadCode) {
		t.Fatal("abgelaufener Code darf nicht gelten")
	}
	if ReadCode(m.CodeFile) == second {
		t.Fatal("nach Ablauf muss ein neuer Code erzeugt werden")
	}
}

func TestCodeFileReplacementKeepsRootOnlyMode(t *testing.T) {
	m, _, _ := newMgr(t, emptyGroups)
	if err := os.WriteFile(m.CodeFile, []byte("old code"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.EnsureCode()
	info, err := os.Stat(m.CodeFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("setup code mode = %04o, want 0600", got)
	}
	if got := ReadCode(m.CodeFile); len(got) != 19 {
		t.Fatal("setup code was not replaced")
	}
}

func TestAlreadySetUp(t *testing.T) {
	m, r, _ := newMgr(t, "sudo:x:27:alex\n")
	if err := m.Create("IRGENDWAS", "bob", "ein-langes-passwort", true); !errors.Is(err, helperapi.ErrAlreadySetup) {
		t.Fatalf("erwartet ErrAlreadySetup, war %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatal("nichts ausführen, wenn bereits eingerichtet")
	}
}

func TestRollbackWhenPasswordFails(t *testing.T) {
	m, r, _ := newMgr(t, emptyGroups)
	r.fail = "chpasswd"
	m.EnsureCode()
	if err := m.Create(ReadCode(m.CodeFile), "alex", "ein-langes-passwort", false); err == nil {
		t.Fatal("Fehler erwartet")
	}
	last := r.calls[len(r.calls)-1]
	if last[0] != "userdel" || last[1] != "alex" {
		t.Fatalf("Benutzer muss zurückgerollt werden: %v", last)
	}
	if _, err := os.Stat(m.CodeFile); err != nil {
		t.Fatal("Code muss nach fehlgeschlagener Einrichtung erhalten bleiben")
	}
}
