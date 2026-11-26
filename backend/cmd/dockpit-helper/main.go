// dockpit-helper: kleiner privilegierter Dienst (läuft als root).
// Aktuell nur Passwortprüfung über PAM; spätere Systemaktionen (Benutzer, Samba,
// apt) kommen als fest definierte, validierte Operationen hinzu - nie als freie Shell.
package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/drivesmart"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/pam"
	"github.com/Saez24/dockpit/internal/rapl"
	"github.com/Saez24/dockpit/internal/setup"
	"github.com/Saez24/dockpit/internal/sysmon"
)

const (
	codeFile = "/run/dockpit/setup-code"
	certFile = "/var/lib/dockpit/tls/cert.pem"
)

func main() {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		os.Exit(cli(os.Args[1], os.Args[2:]))
	}
	sock := flag.String("socket", "/run/dockpit/helper.sock", "Unix-Socket")
	clientUser := flag.String("client-user", "dockpit", "Unix-Benutzer, der den Helper ansprechen darf")
	pamService := flag.String("pam-service", "dockpit", "PAM-Dienstname (/etc/pam.d/<name>)")
	groups := flag.String("allowed-groups", "dockpit-admin,sudo,wheel", "Gruppen, deren Mitglieder sich anmelden dürfen")
	elevGroups := flag.String("elevate-groups", "sudo,wheel", "Gruppen, deren Mitglieder Verwaltungszugriff anfordern dürfen")
	allowRoot := flag.Bool("allow-root-login", false, "Anmeldung als root zulassen (nicht empfohlen)")
	flag.Parse()

	if os.Geteuid() != 0 {
		log.Fatal("dockpit-helper muss als root laufen (PAM-Prüfung)")
	}
	cu, err := user.Lookup(*clientUser)
	if err != nil {
		log.Fatalf("client-user %q: %v", *clientUser, err)
	}
	uid, _ := strconv.ParseUint(cu.Uid, 10, 32)
	gid, _ := strconv.Atoi(cu.Gid)
	allowed := strings.Split(*groups, ",")
	elevate := strings.Split(*elevGroups, ",")
	su := setup.New(allowed, codeFile)

	srv := &helperapi.Server{
		ClientUID: uint32(uid),
		FailDelay: 500 * time.Millisecond,
		Auth:      func(u, p string) error { return pam.Authenticate(*pamService, u, p) },
		Authorize: func(name string) ([]string, bool) { return authorize(name, allowed, *allowRoot) },
		ElevateAuthorize: func(name string) bool {
			g, ok := authorize(name, allowed, *allowRoot)
			return ok && slices.ContainsFunc(g, func(x string) bool { return slices.Contains(elevate, x) })
		},
		Setup: su,
		Power: func() []rapl.Counter { return rapl.Read("/sys") },
		SMART: drivesmart.New(sysmon.DriveDevices).Read,
	}

	dir := filepath.Dir(*sock)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		log.Fatal(err)
	}
	_ = os.Chown(dir, 0, gid)
	_ = os.Remove(*sock)
	old := umaskSet(0o117)
	ln, err := net.Listen("unix", *sock)
	umaskSet(old)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.Chown(*sock, 0, gid); err != nil {
		log.Fatal(err)
	}
	if err := os.Chmod(*sock, 0o660); err != nil {
		log.Fatal(err)
	}
	log.Printf("dockpit-helper lauscht auf %s (Client: %s, uid %d)", *sock, *clientUser, uid)
	su.EnsureCode()
	go func() { // Code ablaufen lassen/entfernen, sobald ein Admin existiert
		for range time.Tick(time.Minute) {
			su.EnsureCode()
		}
	}()
	hs := &http.Server{Handler: srv.Handler(), ConnContext: helperapi.ConnContext, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(hs.Serve(ln))
}

func authorize(name string, allowed []string, allowRoot bool) ([]string, bool) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, false
	}
	if u.Uid == "0" && !allowRoot {
		return nil, false
	}
	gids, err := u.GroupIds()
	if err != nil {
		return nil, false
	}
	var names []string
	for _, id := range gids {
		if g, err := user.LookupGroupId(id); err == nil {
			names = append(names, g.Name)
		}
	}
	for _, n := range names {
		if slices.Contains(allowed, n) {
			return names, true
		}
	}
	return names, false
}

// cli: Kommandozeilen-Unterbefehle (nur als root).
func cli(cmd string, args []string) int {
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "Bitte als root ausführen (sudo).")
		return 1
	}
	switch cmd {
	case "setup-info":
		su := setup.New([]string{"dockpit-admin", "sudo", "wheel"}, codeFile)
		if !su.Needed() {
			fmt.Println("Dockpit ist bereits eingerichtet (es gibt einen Administrator).")
			return 0
		}
		code := setup.ReadCode(codeFile)
		for i := 0; i < 10 && code == ""; i++ { // Helper gerade erst gestartet
			time.Sleep(500 * time.Millisecond)
			code = setup.ReadCode(codeFile)
		}
		if code == "" {
			fmt.Println("Kein Einrichtungscode vorhanden - läuft dockpit-helper? (systemctl status dockpit-helper)")
			return 1
		}
		fmt.Printf("  Einrichtungscode:   %s\n", code)
		if fp := fingerprint(certFile); fp != "" {
			fmt.Printf("  Zertifikat SHA-256: %s\n", fp)
		}
		return 0
	case "add-admin":
		fs := flag.NewFlagSet("add-admin", flag.ExitOnError)
		sudo := fs.Bool("sudo", false, "Verwaltungszugriff (Gruppe sudo) erlauben")
		_ = fs.Parse(args)
		if fs.NArg() != 1 {
			fmt.Fprintln(os.Stderr, "Aufruf: dockpit-helper add-admin [--sudo] BENUTZERNAME")
			return 2
		}
		if err := setup.New([]string{"dockpit-admin", "sudo", "wheel"}, codeFile).AddAdmin(fs.Arg(0), *sudo); err != nil {
			fmt.Fprintln(os.Stderr, "Fehler:", err)
			return 1
		}
		pw := exec.Command("passwd", fs.Arg(0))
		pw.Stdin, pw.Stdout, pw.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := pw.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "Passwort konnte nicht gesetzt werden; Benutzer bleibt ohne Passwort gesperrt:", err)
			return 1
		}
		fmt.Printf("Administrator %q angelegt.\n", fs.Arg(0))
		return 0
	}
	fmt.Fprintln(os.Stderr, "Unbekannter Befehl. Verfügbar: setup-info, add-admin [--sudo] NAME")
	return 2
}

func fingerprint(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return ""
	}
	if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
		return ""
	}
	sum := sha256.Sum256(blk.Bytes)
	parts := make([]string, len(sum))
	for i, x := range sum {
		parts[i] = fmt.Sprintf("%02X", x)
	}
	return strings.Join(parts, ":")
}
