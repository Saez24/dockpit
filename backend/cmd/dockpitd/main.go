// dockpitd: unprivilegierter Web-Dienst von Dockpit.
// Läuft als eigener Benutzer; privilegierte Aufgaben erledigt dockpit-helper.
package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Saez24/dockpit/internal/api"
	"github.com/Saez24/dockpit/internal/audit"
	"github.com/Saez24/dockpit/internal/auth"
	"github.com/Saez24/dockpit/internal/docker"
	"github.com/Saez24/dockpit/internal/helperapi"
	"github.com/Saez24/dockpit/internal/sysmon"
	"github.com/Saez24/dockpit/internal/tlsutil"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "Adresse für die HTTP(S)-API")
	sock := flag.String("docker-socket", "/var/run/docker.sock", "Pfad zum Docker-Socket")
	helperSock := flag.String("helper-socket", "/run/dockpit/helper.sock", "Socket des dockpit-helper")
	web := flag.String("web", "", "Verzeichnis mit dem gebauten Angular-Frontend (optional)")
	certFile := flag.String("tls-cert", "", "TLS-Zertifikat (PEM)")
	keyFile := flag.String("tls-key", "", "TLS-Schlüssel (PEM)")
	tlsDir := flag.String("tls-auto-dir", "", "Verzeichnis für ein automatisch erzeugtes, selbstsigniertes Zertifikat")
	insecure := flag.Bool("insecure-http", false, "Klartext-HTTP auch auf nicht-lokalen Adressen erlauben (NICHT empfohlen)")
	interval := flag.Duration("metrics-interval", time.Second, "Messintervall des Echtzeit-Monitors (250ms-10s)")
	maxStreams := flag.Int("max-streams", 32, "maximale Anzahl gleichzeitiger Monitor-Streams")
	maxStreamsSession := flag.Int("max-streams-per-session", 4, "maximale Anzahl gleichzeitiger Monitor-Streams je Session")
	auditFile := flag.String("audit-log", "", "Audit-Log zusätzlich in diese Datei schreiben")
	flag.Parse()

	// TLS bestimmen
	useTLS := false
	switch {
	case *certFile != "" && *keyFile != "":
		useTLS = true
	case *tlsDir != "":
		c, k, err := tlsutil.EnsureSelfSigned(*tlsDir)
		if err != nil {
			log.Fatalf("TLS-Zertifikat: %v", err)
		}
		*certFile, *keyFile, useTLS = c, k, true
	}
	if !useTLS && !isLoopback(*addr) && !*insecure {
		log.Fatalf("Verweigert: %s ist nicht lokal und TLS ist nicht aktiv. Nutze -tls-auto-dir, -tls-cert/-tls-key oder (nicht empfohlen) -insecure-http.", *addr)
	}

	al := audit.New(os.Stdout)
	if *auditFile != "" {
		f, err := audit.OpenFile(*auditFile)
		if err != nil {
			log.Fatalf("audit-log: %v", err)
		}
		al = audit.New(multi{os.Stdout, f})
	}

	helper := helperapi.NewClient(*helperSock)
	mgr := auth.New(helper, al, auth.Config{SecureCookie: useTLS})
	hub := sysmon.NewHub(sysmon.Config{Helper: helper}, *interval, *maxStreams, *maxStreamsSession)
	srv := &api.Server{Docker: docker.New(*sock), Auth: mgr, Audit: al, Helper: helper, Hub: hub}
	root := http.NewServeMux()
	root.Handle("/api/", srv.Routes())
	if *web != "" {
		root.Handle("/", spa(*web))
	}

	hs := &http.Server{Addr: *addr, Handler: root, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second}
	if useTLS {
		log.Printf("dockpitd lauscht auf https://%s", *addr)
		log.Fatal(hs.ListenAndServeTLS(*certFile, *keyFile))
	}
	log.Printf("dockpitd lauscht auf http://%s (Klartext)", *addr)
	log.Fatal(hs.ListenAndServe())
}

func isLoopback(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

type multi []interface{ Write([]byte) (int, error) }

func (m multi) Write(p []byte) (int, error) {
	for _, w := range m {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

// spa liefert statische Dateien und fällt für Angular-Routen auf index.html zurück.
func spa(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(dir, filepath.Clean("/"+strings.TrimPrefix(r.URL.Path, "/")))
		if _, err := os.Stat(p); err != nil {
			r.URL.Path = "/"
		}
		fs.ServeHTTP(w, r)
	})
}
