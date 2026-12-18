// Package setup implementiert die Ersteinrichtung: Solange sich noch niemand am Cockpit
// anmelden darf, kann über einen einmaligen Einrichtungscode in /run/dockpit/setup-code
// ein erster Administrator angelegt werden. Nur root kann diese Datei lesen.
package setup

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Saez24/dockpit/internal/helperapi"
)

const (
	codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // ohne 0/O/1/I
	codeTTL      = 60 * time.Minute
	maxBadCodes  = 5
	minPassword  = 12
)

var userRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ValidName reports whether name has the form of an account that setup and
// add-admin accept. It does not check the reserved names.
func ValidName(name string) bool { return userRe.MatchString(name) }

// Namen, die nie vergeben werden dürfen.
var reserved = map[string]bool{"root": true, "dockpit": true, "docker": true, "sudo": true, "wheel": true,
	"daemon": true, "bin": true, "sys": true, "nobody": true, "www-data": true, "admin": true}

type Manager struct {
	GroupFile   string   // Standard /etc/group
	AdminGroups []string // Gruppen, deren (Nicht-root-)Mitglieder Login-Berechtigte sind
	CodeFile    string   // z. B. /run/dockpit/setup-code
	Now         func() time.Time
	// Run führt einen Systembefehl aus (Test-Hook). stdin darf leer sein.
	Run func(stdin string, name string, args ...string) error

	mu     sync.Mutex
	code   string
	issued time.Time
	bad    int
}

func New(adminGroups []string, codeFile string) *Manager {
	return &Manager{GroupFile: "/etc/group", AdminGroups: adminGroups, CodeFile: codeFile,
		Now: time.Now, Run: runCmd}
}

// Needed: Es gibt noch keinen Nicht-root-Benutzer in einer der Admin-Gruppen.
func (m *Manager) Needed() bool {
	f, err := os.Open(m.GroupFile)
	if err != nil {
		return false // im Zweifel nicht anbieten
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Split(sc.Text(), ":")
		if len(p) < 4 || !contains(m.AdminGroups, p[0]) {
			continue
		}
		for mem := range strings.SplitSeq(p[3], ",") {
			if mem = strings.TrimSpace(mem); mem != "" && mem != "root" {
				return false
			}
		}
	}
	return sc.Err() == nil
}

// EnsureCode erzeugt (falls nötig) einen Code und schreibt ihn in die root-only Datei.
func (m *Manager) EnsureCode() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.Needed() {
		m.dropCodeLocked()
		return
	}
	if m.code == "" || m.Now().Sub(m.issued) > codeTTL {
		m.rotateLocked()
	}
}

func (m *Manager) rotateLocked() {
	code := newCode()
	if m.CodeFile != "" {
		if err := writeCode(m.CodeFile, code); err != nil {
			m.dropCodeLocked()
			log.Printf("Ersteinrichtung: Code-Datei konnte nicht geschrieben werden: %v", err)
			return
		}
	}
	m.code, m.issued, m.bad = code, m.Now(), 0
	log.Print("Ersteinrichtung: Code mit sudo dockpit-helper setup-info anzeigen.")
}

func writeCode(path, code string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".setup-code-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(code + "\n")
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (m *Manager) dropCodeLocked() {
	m.code = ""
	if m.CodeFile != "" {
		_ = os.Remove(m.CodeFile)
	}
}

func (m *Manager) Create(code, name, pass string, sudo bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.Needed() {
		m.dropCodeLocked()
		return helperapi.ErrAlreadySetup
	}
	if m.code == "" || m.Now().Sub(m.issued) > codeTTL {
		m.rotateLocked() // abgelaufen: Datei erneuern, dieser Versuch scheitert
		return helperapi.ErrBadCode
	}
	if subtle.ConstantTimeCompare([]byte(normalize(code)), []byte(normalize(m.code))) != 1 {
		if m.bad++; m.bad >= maxBadCodes {
			m.rotateLocked()
		}
		return helperapi.ErrBadCode
	}
	if err := validate(name, pass); err != nil {
		return err
	}
	if _, err := user.Lookup(name); err == nil {
		return helperapi.InvalidInput("Benutzername ist bereits vergeben")
	}
	groups := "dockpit-admin"
	_ = m.Run("", "groupadd", "--force", "--system", "dockpit-admin")
	if sudo {
		_ = m.Run("", "groupadd", "--force", "--system", "sudo")
		groups += ",sudo"
	}
	if err := m.Run("", "useradd", "--no-create-home", "--no-log-init", "--shell", "/usr/sbin/nologin",
		"--comment", "Dockpit-Administrator", "--groups", groups, name); err != nil {
		return fmt.Errorf("useradd: %w", err)
	}
	if err := m.Run(name+":"+pass+"\n", "chpasswd"); err != nil {
		_ = m.Run("", "userdel", name) // zurückrollen
		return fmt.Errorf("chpasswd: %w", err)
	}
	log.Printf("Ersteinrichtung abgeschlossen: Benutzer %q angelegt (sudo=%v)", name, sudo)
	m.dropCodeLocked()
	return nil
}

func validate(name, pass string) error {
	switch {
	case !userRe.MatchString(name):
		return helperapi.InvalidInput("Benutzername: 1-32 Zeichen, nur a-z, 0-9, _ und -, nicht mit Ziffer beginnen")
	case reserved[name]:
		return helperapi.InvalidInput("Dieser Benutzername ist reserviert")
	case len(pass) < minPassword:
		return helperapi.InvalidInput(fmt.Sprintf("Passwort: mindestens %d Zeichen", minPassword))
	case len(pass) > 256 || strings.ContainsAny(pass, "\r\n\x00"):
		return helperapi.InvalidInput("Passwort enthält ungültige Zeichen")
	}
	return nil
}

func normalize(c string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(c)))
}

func newCode() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	var sb strings.Builder
	for i, x := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(codeAlphabet[int(x)%len(codeAlphabet)])
	}
	return sb.String()
}

func contains(l []string, s string) bool {
	return slices.Contains(l, s)
}

func runCmd(stdin string, name string, args ...string) error {
	path := ""
	for _, d := range []string{"/usr/sbin", "/sbin", "/usr/bin", "/bin"} {
		if st, err := os.Stat(filepath.Join(d, name)); err == nil && !st.IsDir() {
			path = filepath.Join(d, name)
			break
		}
	}
	if path == "" {
		return fmt.Errorf("%s nicht gefunden", name)
	}
	cmd := exec.Command(path, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New(strings.TrimSpace(string(out)) + ": " + err.Error())
	}
	return nil
}

// ReadCode liest den aktuellen Code (für `dockpit-helper setup-info`).
func ReadCode(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// AddAdmin legt (ohne Einrichtungscode, nur für root auf der Konsole) einen Administrator an.
// Das Passwort setzt der Aufrufer anschließend interaktiv (passwd).
func (m *Manager) AddAdmin(name string, sudo bool) error {
	if !userRe.MatchString(name) || reserved[name] {
		return errors.New("ungültiger oder reservierter Benutzername")
	}
	if _, err := user.Lookup(name); err == nil {
		return errors.New("Benutzer existiert bereits")
	}
	groups := "dockpit-admin"
	_ = m.Run("", "groupadd", "--force", "--system", "dockpit-admin")
	if sudo {
		_ = m.Run("", "groupadd", "--force", "--system", "sudo")
		groups += ",sudo"
	}
	return m.Run("", "useradd", "--no-create-home", "--no-log-init", "--shell", "/usr/sbin/nologin",
		"--comment", "Dockpit-Administrator", "--groups", groups, name)
}
