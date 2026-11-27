// Dockpitd is the unprivileged web service of Dockpit. It runs as its own user;
// privileged work is done by dockpit-helper over a Unix socket.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Saez24/dockpit/internal/api"
	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/reqinfo"
	"github.com/Saez24/dockpit/internal/sysmon"
	"github.com/Saez24/dockpit/internal/tlsutil"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "dockpitd:", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("listen", "127.0.0.1:8080", "address of the HTTP(S) API")
	sock := flag.String("docker-socket", "", "override Docker proxy socket (defaults to the helper socket)")
	helperSock := flag.String("helper-socket", "/run/dockpit/helper.sock", "socket of dockpit-helper")
	webDir := flag.String("web", "", "directory of the built Angular frontend (optional)")
	certFile := flag.String("tls-cert", "", "TLS certificate (PEM)")
	keyFile := flag.String("tls-key", "", "TLS key (PEM)")
	tlsDir := flag.String("tls-auto-dir", "", "directory for an automatically created self-signed certificate")
	insecure := flag.Bool("insecure-http", false, "allow plain HTTP on non-loopback addresses (NOT recommended)")
	cookieSecure := flag.Bool("cookie-secure", true, "set the Secure attribute on the session cookie (browsers accept it on http://localhost too)")
	trusted := flag.String("trusted-proxies", "", "comma-separated IPs/CIDRs of reverse proxies whose X-Forwarded-For is trusted (default: none)")
	interval := flag.Duration("metrics-interval", time.Second, "sampling interval of the live monitor (250ms-10s)")
	maxStreams := flag.Int("max-streams", 32, "maximum number of concurrent monitor streams")
	maxStreamsSession := flag.Int("max-streams-per-session", 4, "maximum number of concurrent monitor streams per session")
	auditFile := flag.String("audit-log", "", "additionally append the audit log to this file")
	logLevel := flag.String("log-level", "info", "log level: debug, info, warn, error")
	flag.Parse()

	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(*logLevel)); err != nil {
		return fmt.Errorf("-log-level: %w", err)
	}
	log := slog.New(reqinfo.Handler{Handler: slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})})

	proxies, err := reqinfo.ParseProxies(*trusted)
	if err != nil {
		return fmt.Errorf("-trusted-proxies: %w", err)
	}

	useTLS := false
	switch {
	case *certFile != "" && *keyFile != "":
		useTLS = true
	case *tlsDir != "":
		c, k, err := tlsutil.EnsureSelfSigned(*tlsDir)
		if err != nil {
			return fmt.Errorf("tls certificate: %w", err)
		}
		*certFile, *keyFile, useTLS = c, k, true
	}
	if !useTLS && !reqinfo.IsLoopback(*addr) && !*insecure {
		return fmt.Errorf("refusing plain HTTP on non-loopback address %s: use -tls-auto-dir, -tls-cert/-tls-key or (not recommended) -insecure-http", *addr)
	}
	if !useTLS && !*cookieSecure {
		log.Warn("session cookie without Secure attribute (-cookie-secure=false)")
	}

	var auditOut io.Writer = os.Stdout
	if *auditFile != "" {
		f, err := audit.OpenFile(*auditFile)
		if err != nil {
			return fmt.Errorf("audit log: %w", err)
		}
		defer f.Close()
		auditOut = io.MultiWriter(os.Stdout, f)
	}
	al := audit.New(auditOut)

	deps := api.Deps{Audit: al, Logger: log, Proxies: proxies}
	if *webDir != "" {
		root, err := os.OpenRoot(*webDir)
		if err != nil {
			return fmt.Errorf("web directory: %w", err)
		}
		defer root.Close()
		deps.Web = root.FS()
	}

	if *sock == "" {
		*sock = *helperSock
	}
	helper := helperapi.NewClient(*helperSock)
	mgr := auth.New(helper, al, auth.Config{SecureCookie: *cookieSecure, Logger: log})
	sysCfg := sysmon.Config{Helper: helper}
	hub := sysmon.NewHub(sysCfg, *interval, *maxStreams, *maxStreamsSession)
	deps.Docker, deps.Auth, deps.Helper, deps.Hub = docker.New(*sock), mgr, helper, hub
	deps.Edit = helper
	deps.Disks, deps.Sysmon = sysmon.NewDiskReader(sysCfg, nil, 2*time.Second), sysCfg
	srv := api.New(deps)

	hs := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second, // SSE extends its deadline per event
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	hs.RegisterOnShutdown(srv.CloseStreams)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup
	defer wg.Wait()
	jctx, cancelJanitor := context.WithCancel(ctx)
	defer cancelJanitor()
	wg.Go(func() { mgr.Run(jctx) })

	errc := make(chan error, 1)
	go func() { // owner: run; ends when the server is shut down
		if useTLS {
			log.Info("dockpitd listening", "url", "https://"+*addr)
			errc <- hs.ListenAndServeTLS(*certFile, *keyFile)
			return
		}
		log.Info("dockpitd listening", "url", "http://"+*addr, "tls", false)
		errc <- hs.ListenAndServe()
	}()

	select {
	case err := <-errc:
		hub.Close()
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = hs.Shutdown(sctx)
	hub.Close()
	if serr := <-errc; !errors.Is(serr, http.ErrServerClosed) {
		log.Error("serve", "err", serr)
	}
	if err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
