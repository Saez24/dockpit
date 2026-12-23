// dockpit-helper: kleiner privilegierter Dienst (läuft als root).
// Aktuell nur Passwortprüfung über PAM; spätere Systemaktionen (Benutzer, Samba,
// apt) kommen als fest definierte, validierte Operationen hinzu - nie als freie Shell.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"log/syslog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/compose"
	"github.com/Saez24/dockpit/internal/composescan"
	"github.com/Saez24/dockpit/internal/dockeredit"
	"github.com/Saez24/dockpit/internal/dockerproxy"
	"github.com/Saez24/dockpit/internal/drivesmart"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/imagepull"
	"github.com/Saez24/dockpit/internal/pam"
	"github.com/Saez24/dockpit/internal/rapl"
	"github.com/Saez24/dockpit/internal/registryauth"
	"github.com/Saez24/dockpit/internal/secretfolder"
	"github.com/Saez24/dockpit/internal/setup"
	"github.com/Saez24/dockpit/internal/stackspec"
	"github.com/Saez24/dockpit/internal/sysmon"
	"github.com/Saez24/dockpit/internal/updateall"
	"github.com/Saez24/dockpit/internal/updatecheck"
)

const (
	codeFile = "/run/dockpit/setup-code"
	certFile = "/var/lib/dockpit/tls/cert.pem"
)

func main() {
	// First, so that nothing else is set up in the unprivileged worker and it
	// never reaches the root check of cli (spec stack-folders §7.2).
	if len(os.Args) > 1 && os.Args[1] == folderWorkerCommand {
		os.Exit(folderWorker(os.Args[2:], os.Stdin, os.Stdout, os.Stderr, secretfolder.RunWorker))
	}
	if len(os.Args) > 1 && os.Args[1] == stackdirWorkerCommand {
		os.Exit(folderWorker(os.Args[2:], os.Stdin, os.Stdout, os.Stderr, secretfolder.RunDirWorker))
	}
	if len(os.Args) > 1 && os.Args[1] == compose.WorkerCommand {
		os.Exit(runWorker(compose.WorkerCommand, os.Args[2:], os.Stdin, os.Stdout, os.Stderr, compose.RunFileWorker))
	}
	if len(os.Args) > 1 && os.Args[1] == compose.ConfigWorkerCommand {
		os.Exit(runWorker(compose.ConfigWorkerCommand, os.Args[2:], os.Stdin, os.Stdout, os.Stderr, composescan.RunConfigWorker))
	}
	if len(os.Args) > 1 && os.Args[1] == compose.UpWorkerCommand {
		os.Exit(runWorker(compose.UpWorkerCommand, os.Args[2:], os.Stdin, os.Stdout, os.Stderr, compose.RunUpWorker))
	}
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		os.Exit(cli(os.Args[1], os.Args[2:]))
	}
	sock := flag.String("socket", "/run/dockpit/helper.sock", "Unix-Socket in einem eigenen Verzeichnis direkt unter /run")
	dockerSocket := flag.String("docker-socket", "/run/docker.sock", "Unix-Socket des Docker-Daemons")
	clientUser := flag.String("client-user", "dockpit", "Unix-Benutzer, der den Helper ansprechen darf")
	pamService := flag.String("pam-service", "dockpit", "PAM-Dienstname (/etc/pam.d/<name>)")
	groups := flag.String("allowed-groups", "dockpit-admin,sudo,wheel", "Gruppen, deren Mitglieder sich anmelden dürfen")
	elevGroups := flag.String("elevate-groups", "sudo,wheel", "Gruppen, deren Mitglieder Verwaltungszugriff anfordern dürfen")
	allowRoot := flag.Bool("allow-root-login", false, "Anmeldung als root zulassen (nicht empfohlen)")
	reservedPorts := flag.String("reserved-ports", "", "immer belegte Host-Ports, z. B. 22/tcp,8443/tcp (Pflicht für Container bearbeiten)")
	policyPath := flag.String("container-policy", dockeredit.PolicyPath, "Host-Policy für Container bearbeiten")
	stateDir := flag.String("state-dir", "/var/lib/dockpit-helper", "Zustandsverzeichnis des Helpers (Journal, Sicherungsliste), 0700")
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
	// The same check serves the elevation (Verwaltungszugriff) and the
	// secret root owners.
	elevateAuthorize := func(name string) bool {
		g, ok := authorize(name, allowed, *allowRoot)
		return ok && slices.ContainsFunc(g, func(x string) bool { return slices.Contains(elevate, x) })
	}
	su := setup.New(allowed, codeFile)
	journalAudit := audit.New(os.Stderr)

	srv := &helperapi.Server{
		ClientUID:        uint32(uid),
		FailDelay:        500 * time.Millisecond,
		Auth:             func(u, p string) error { return pam.Authenticate(*pamService, u, p) },
		Authorize:        func(name string) ([]string, bool) { return authorize(name, allowed, *allowRoot) },
		ElevateAuthorize: elevateAuthorize,
		Setup:            su,
		DockerProxy:      dockerproxy.New(*dockerSocket, slog.New(slog.NewJSONHandler(os.Stderr, nil))),
		StartProbe:       helperapi.NewLabelProbe(*dockerSocket),
		Power:            rapl.ReduceResolution(func() []rapl.Counter { return rapl.Read("/sys") }),
		SMART:            drivesmart.New(sysmon.DriveDevices).Read,
		Audit: func(operation, outcome, user string) {
			journalAudit.Event(nil, user, "helper_"+operation, outcome)
		},
		DockerAudit: func(action, outcome, user, container string) {
			journalAudit.Event(nil, user, "helper_docker_"+action, outcome+" "+container)
		},
		EditAudit:   journalAudit.HelperEdit,
		FolderAudit: journalAudit.HelperFolder,
	}
	editLog := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	pol, polErr := dockeredit.LoadPolicy(*policyPath, nil)
	if polErr != nil {
		editLog.Warn("container edit and image pull disabled: policy rejected", "error", polErr)
	}
	// SIGTERM/SIGINT end the helper in order: running pulls are cancelled
	// and write their end audit record first (image-pull spec §11, IP-11).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	// sigterm receives the time of the signal; every shutdown wait is
	// measured from it (helperapi.StopDeadline).
	sigterm := make(chan time.Time, 1)
	go func() {
		<-ctx.Done()
		sigterm <- time.Now()
	}()
	// The secret folder operations exist even with a rejected policy: the
	// routes answer why they are off, and a release can still be revoked.
	var trustedSecretRoots []string
	var owners []dockeredit.SecretOwner
	if polErr == nil {
		// Owners are resolved here; every read from an owner's directory looks
		// the account and its admin group membership up again.
		owners = dockeredit.ResolveSecretOwners(editLog, pol.SecretRootOwners, dockeredit.LookupUser, elevateAuthorize)
		owners = dockeredit.RequireProtectedHardlinks(editLog, owners, dockeredit.ProtectedHardlinksPath)
		trustedSecretRoots, _ = dockeredit.TrustedSecretRoots(editLog, pol.SecretRoots, owners, &dockeredit.FDWalker{})
	}
	srv.Folders = secretfolder.New(secretfolder.Config{
		StateDir: *stateDir, Policy: pol, TrustedPolicyRoots: trustedSecretRoots,
		Lookup: dockeredit.LookupUser, IsAdmin: elevateAuthorize, Log: editLog, Audit: journalAudit.HelperFolder,
		HelperSocket: *sock, DockerSocket: *dockerSocket,
	})
	srv.Folders.Start()
	// Stacks with Docker Compose: independent of the policy, a rejected one
	// must not switch them off.
	stackPorts, portsErr := dockeredit.ParseReservedPorts(*reservedPorts)
	if portsErr != nil {
		editLog.Warn("compose: -reserved-ports missing or invalid, no port warnings", "error", portsErr)
	}
	credentials := registryauth.Open(*stateDir, nil, editLog)
	dockerLogin := registryauth.NewHTTPDaemon(*dockerSocket)
	credentials.Login = dockerLogin.CheckLogin
	pull := pullService(*dockerSocket, pol, polErr, editLog, journalAudit)
	pull.Credentials = credentials
	// Built before the pull service starts: its jobs record the origin proofs.
	updates := updatecheck.New(updatecheck.Config{
		Engine: updatecheck.NewHTTPEngine(*dockerSocket), Policy: pol, StateDir: *stateDir, Log: editLog,
		Audit: journalAudit.HelperUpdate, Credentials: credentials,
	})
	srv.Updates, srv.UpdateAudit = updates, journalAudit.HelperUpdate
	pull.Pulled = func(repoDigest string) { updates.RecordLoaded(repoDigest) }
	pull.Start(ctx)
	srv.Pull, srv.PullAudit = pull, journalAudit.HelperPull
	srv.Registry = &registryauth.Service{
		Store: credentials, Daemon: dockerLogin, Policy: pull.Registries,
		PolicyRejected: polErr != nil, Users: updates.Users, Changed: updates.CredentialChanged, Log: editLog,
		Audit: journalAudit.HelperRegistry, AuditSync: journalAudit.HelperRegistrySync,
	}
	if edit := editService(*dockerSocket, pol, polErr, *reservedPorts, editLog); edit != nil {
		edit.StateDir, edit.Audit = *stateDir, srv.EditAudit
		edit.Updates = updates
		edit.StackFolders = srv.Folders.DirMaker()
		edit.ProtectedGroups = slices.Concat(allowed, elevate)
		// Edit jobs are not cancelled on SIGTERM: they end with the process and
		// the journal recovers them on the next start.
		if err := edit.Start(context.Background()); err != nil {
			editLog.Error("container edit disabled: state directory unusable", "error", err)
		}
		srv.Edit = edit
		updates.Stacks = edit.ManagedStackNames
		gate := stackspec.NewGate(editLog)
		srv.StackParse, edit.StackParse, edit.StackAcquire = gate.Findings, gate.Definition, gate.Acquire
		srv.StackPrepare = stackspec.Prepare
		edit.StackPrepareImported = stackspec.PrepareImported
		// Sole host file access of import and editor; see dockeredit.NewHostEnvReaders.
		edit.StackReadHostEnv, edit.StackReadSecretEnv = dockeredit.NewHostEnvReaders(editLog, trustedSecretRoots, owners,
			dockeredit.LookupUser, elevateAuthorize, srv.Folders.Release)
		// SIGTERM: a stack apply job finishes its current Docker call and
		// starts no new step; its journal stays (stack spec §11.8).
		go func() {
			<-ctx.Done()
			edit.Interrupt()
		}()
	}

	composeConfig := compose.Config{
		StateDir: *stateDir, HelperSocket: *sock, DockerSocket: *dockerSocket,
		Lookup: dockeredit.LookupUser, IsAdmin: elevateAuthorize, Engine: dockeredit.NewHTTPEngine(*dockerSocket), Log: editLog,
		Policy: pol, Reserved: stackPorts, Folders: srv.Folders.DirMaker(), Audit: journalAudit.HelperCompose,
		AuditSync: journalAudit.HelperComposeSync, Credentials: credentials, Registries: dockerLogin,
		Proofs: updates,
	}
	// One lock for every changing job of the helper; without the edit module
	// the stacks have their own.
	if srv.Edit != nil {
		composeConfig.JobLock = srv.Edit.TryJobLock
	}
	stacks := compose.New(composeConfig)
	srv.Compose = stacks
	updates.Projects = func() map[string]updatecheck.ComposeProject {
		out := map[string]updatecheck.ComposeProject{}
		for name, r := range stacks.Registrations() {
			out[name] = updatecheck.ComposeProject(r)
		}
		return out
	}
	srv.ComposeAudit, srv.ComposeAuditSync = journalAudit.HelperCompose, journalAudit.HelperComposeSync
	stacks.Start()
	// SIGTERM: a running up is stopped at once and counts as interrupted
	// (stack-compose spec §8).
	go func() {
		<-ctx.Done()
		stacks.Interrupt()
	}()

	// "Alle aktualisieren" uses the single operations under one job lock.
	all := &updateall.Service{
		Updates: updates, Stacks: stacks, Lock: stacks.TryJobLock, Authorize: elevateAuthorize, Log: editLog,
		Audit: journalAudit.HelperUpdateAll, EditAudit: journalAudit.HelperEdit,
		ComposeAudit: journalAudit.HelperCompose, ComposeAuditSync: journalAudit.HelperComposeSync,
	}
	if srv.Edit != nil {
		all.Containers, all.Pulls = srv.Edit, pull
	}
	srv.UpdateAll, srv.UpdateAllAudit = all, journalAudit.HelperUpdateAll
	// SIGTERM: no further unit starts.
	go func() {
		<-ctx.Done()
		all.Interrupt()
	}()

	// After Stacks is set; ends with SIGTERM, also in the middle of a run.
	updates.Start(ctx)

	if err := prepareSocket(*sock, gid); err != nil {
		log.Fatal(err)
	}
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
	hs := &http.Server{
		Handler: srv.Handler(), ConnContext: helperapi.ConnContext,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      helperapi.ServerWriteTimeout, // above dockeredit.CheckedStartBudget
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	// SIGTERM: stop accepting, let running requests finish (a checked
	// start included, E-5), then wait for the pull jobs (E-2, IP-11).
	if err := helperapi.Serve(ctx, hs, ln, helperapi.ShutdownGrace); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			log.Fatal(err)
		}
		log.Print("shutdown grace expired; open requests were cut")
	}
	at := time.Now()
	if ctx.Err() != nil {
		at = <-sigterm // sent right after the signal
	}
	if srv.Edit != nil {
		// A running stack job finishes its current Docker call and writes
		// its interrupted journal entry; the wait ends at SIGTERM + 66 s,
		// below TimeoutStopSec=70s (§11.8).
		// Interrupt is idempotent; calling it here makes the D4-2 guarantee
		// independent of the signal goroutine's scheduling.
		srv.Edit.Interrupt()
		wctx, cancel := context.WithDeadline(context.Background(), helperapi.StopDeadline(at))
		if !srv.Edit.WaitStackJobs(wctx) {
			log.Print("stack job still running at exit; recovery takes over")
		}
		cancel()
	}
	pull.Wait()
	// As for Edit: independent of the signal goroutine's scheduling.
	stacks.Interrupt()
	srv.Compose.Wait()
	// The current unit of "Alle aktualisieren" ends within the same deadline;
	// otherwise the recovery of its job takes over.
	all.Interrupt()
	actx, acancel := context.WithDeadline(context.Background(), helperapi.StopDeadline(at))
	if !all.Wait(actx) {
		log.Print("update all still running at exit; recovery takes over")
	}
	acancel()
	updates.Wait()
	log.Print("dockpit-helper beendet")
}

// pullService builds the image pull module. Without a valid policy pulling
// stays off (fail closed, spec §4.3); without registries in it only a stored
// credential turns it on (registry spec §3.1). The config route reports why.
func pullService(dockerSocket string, pol *dockeredit.Policy, polErr error, logger *slog.Logger, a *audit.Logger) *imagepull.Service {
	s := &imagepull.Service{
		Engine: imagepull.NewHTTPEngine(dockerSocket), Space: imagepull.LinuxSpace{}, Log: logger, Audit: a.HelperPull,
	}
	if polErr != nil {
		s.PolicyRejected = true
		return s
	}
	s.Registries = pol.Registries
	if regs, set := pol.PullRegistries(); !set || len(regs) == 0 {
		logger.Info("image pull: registries not set in the container policy")
	}
	return s
}

func prepareSocket(socket string, gid int) error {
	dir := filepath.Dir(socket)
	if filepath.Clean(socket) != socket || filepath.Dir(dir) != "/run" {
		return fmt.Errorf("Socket braucht ein eigenes Verzeichnis direkt unter /run: %q", socket)
	}
	if err := os.Mkdir(dir, 0o750); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("Socket-Verzeichnis muss root gehören und darf für andere nicht schreibbar sein: %q", dir)
	}
	if err := os.Chown(dir, 0, gid); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		return err
	}
	info, err = os.Lstat(socket)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("Socket-Pfad ist durch eine andere Datei belegt: %q", socket)
	}
	return os.Remove(socket)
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
		add := setup.New([]string{"dockpit-admin", "sudo", "wheel"}, codeFile).AddAdmin
		return addAdmin(cliAudit(), cliActor(os.Getenv("SUDO_USER")), fs.Arg(0), *sudo, add, runPasswd)
	}
	fmt.Fprintln(os.Stderr, "Unbekannter Befehl. Verfügbar: setup-info, add-admin [--sudo] NAME")
	return 2
}

// addAdmin creates an administrator for the add-admin subcommand and audits
// it as helper_add_admin. The account is recorded as soon as it exists,
// because an interrupt at the password prompt ends the process before the
// final record. The password never passes through this process.
func addAdmin(a *audit.Logger, actor, name string, sudo bool,
	add func(name string, sudo bool) error, setPassword func(name string) error) int {
	target := name
	if !setup.ValidName(target) {
		target = "<invalid>" // e.g. a password typed in place of the name
	}
	record := func(outcome string) {
		a.Event(nil, actor, "helper_add_admin", fmt.Sprintf("%s target=%s sudo=%t", outcome, target, sudo))
	}
	if err := add(name, sudo); err != nil {
		record("failed stage=create")
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	record("created")
	if err := setPassword(name); err != nil {
		record("failed stage=password")
		fmt.Fprintln(os.Stderr, "Passwort konnte nicht gesetzt werden; Benutzer bleibt ohne Passwort gesperrt:", err)
		return 1
	}
	record("ok")
	fmt.Printf("Administrator %q angelegt.\n", name)
	return 0
}

// runPasswd lets passwd read the new password from the terminal.
func runPasswd(name string) error {
	pw := exec.Command("/usr/bin/passwd", "--", name)
	pw.Stdin, pw.Stdout, pw.Stderr = os.Stdin, os.Stdout, os.Stderr
	return pw.Run()
}

// cliAudit returns the audit log of a console command. The service writes
// audit lines to stderr, which systemd puts into the journal; on a terminal
// they would be lost, so they go to the local syslog socket (journald,
// identifier dockpit-helper). If the socket cannot be opened or written, they
// are printed, so that a broken log service neither loses the record nor
// blocks the recovery of an admin account.
func cliAudit() *audit.Logger {
	w, err := syslog.New(syslog.LOG_AUTHPRIV|syslog.LOG_INFO, "dockpit-helper")
	if err != nil {
		fmt.Fprintln(os.Stderr, "Warnung: Journal nicht erreichbar, Audit-Eintrag folgt auf stderr:", err)
		return audit.New(os.Stderr)
	}
	// The connection ends with the process.
	return audit.New(fallbackWriter{primary: w, fallback: os.Stderr})
}

// fallbackWriter writes to fallback what primary fails to take.
type fallbackWriter struct{ primary, fallback io.Writer }

// Write implements [io.Writer].
func (f fallbackWriter) Write(p []byte) (int, error) {
	if _, err := f.primary.Write(p); err != nil {
		fmt.Fprintln(f.fallback, "Warnung: Journal nicht beschreibbar, Audit-Eintrag folgt:", err)
		return f.fallback.Write(p)
	}
	return len(p), nil
}

// cliActor names who ran a console command: the sudo user if it is a
// plausible account name, otherwise root.
func cliActor(sudoUser string) string {
	if auth.ValidUsername(sudoUser) {
		return sudoUser
	}
	return "root"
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

// editService builds the container edit module. Any configuration error
// keeps it off (fail closed); the rest of the helper keeps running.
func editService(dockerSocket string, pol *dockeredit.Policy, polErr error, reserved string, logger *slog.Logger) *dockeredit.Service {
	if polErr != nil {
		return nil // logged by the caller
	}
	ports, err := dockeredit.ParseReservedPorts(reserved)
	if err != nil {
		logger.Warn("container edit disabled: -reserved-ports missing or invalid", "error", err)
		return nil
	}
	roots, _ := dockeredit.TrustedRoots(logger, pol.BindRoots, &dockeredit.FDWalker{})
	return &dockeredit.Service{
		Engine: dockeredit.NewHTTPEngine(dockerSocket), Host: &dockeredit.LinuxHost{DockerSocket: dockerSocket},
		Policy: pol, Roots: roots, Reserved: ports, Log: logger,
	}
}
