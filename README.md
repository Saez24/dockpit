# Dockpit

Schlankes Web-Cockpit für Linux-Server und Homeserver: eine Unraid-ähnliche Übersicht für ganz normale
Debian-Server. Docker-Container und Systemauslastung heute, Benutzer und SMB-Freigaben später – in einer
Oberfläche, ohne eigenes Betriebssystem.

> **Status: Vorabversion (0.2.x).** Referenzsystem ist Debian 12/13, getestet auf Debian 13 (amd64).
> Pakete gibt es derzeit nur als `.deb` für amd64; arm64, RPM-basierte Distributionen und Arch Linux sind
> geplant (siehe [`docs/ROADMAP.md`](docs/ROADMAP.md)). **Dockpit ist noch nicht
> für den Betrieb aus dem Internet gedacht** – nur im vertrauenswürdigen Netz betreiben (siehe
> [Sicherheitsmodell](#sicherheitsmodell)).

## Funktionen heute

**Dashboard (live per Server-Sent Events)**
- **CPU:** Gesamtlast, aufklappbare Aufschlüsselung (Benutzer, System, E/A-Wartezeit, Steal), Load Average,
  Topologie mit Sockeln und Kernen; P-Kerne gruppieren ihre HT-Threads, E-Kerne erscheinen einzeln.
- **RAM und Swap** als Ringdiagramme mit Zahlenlegende.
- **Netzwerk:** Durchsatz gesamt und je Schnittstelle, physische und virtuelle getrennt, mit Verlaufskurven.
- **Laufwerke:** ganze Geräte mit SMART-Status, Temperatur, Kapazität und Dateisystembelegung
  (SMART über `smartmontools`, nur lesend).
- **Mainboard und Firmware** aus DMI-Daten, sofern vorhanden.
- **Temperaturen und Leistungsaufnahme** (hwmon, Intel/AMD RAPL, Akku), sofern die Hardware sie liefert.
  In VMs fehlen diese Sensoren meist – das wird als normaler Zustand angezeigt.
- **Container-Kachel** mit Namen, Status und Filter auf laufende Container.
- **Anpassbare Kachelreihenfolge:** über das Schloss in der Kopfleiste, per Maus oder Tastatur, im Browser gespeichert.
- Der Stream läuft nur, solange jemand hinsieht: ausgeblendeter Tab = keine Messschleife.

**Container**
- Eigene Seite mit Suche, CPU-/RAM-Werten, aufklappbaren Ports und Metadaten (Netzwerke, Mounts).
- Start, Stopp und Neustart. Stopp und Neustart erst nach Bestätigung per Namenseingabe mit Vorschau
  des Aufrufs; jede Aktion landet im Audit-Log.

**Anmeldung und Rechte**
- Login mit dem Linux-Konto über PAM, nur für Mitglieder von `dockpit-admin` oder `sudo`. `root` kann sich bewusst nicht anmelden.
- Ersteinrichtung im Browser mit einmaligem Einrichtungscode (oder per CLI `dockpit-helper add-admin`).
- **Verwaltungszugriff:** Ändernde Aktionen erfordern eine erneute Passworteingabe (nur Gruppe `sudo`/`wheel`),
  gültig 15 Minuten gleitend, höchstens 60 Minuten.

Die Oberfläche ist derzeit nur auf Deutsch.

## Geplant

Kurzfassung, Details und Reihenfolge in [`docs/ROADMAP.md`](docs/ROADMAP.md):

- **Packaging/Helper-Härtung:** systemd-Hardening beider Units auf Debian 12/13, eigenes Rate-Limit und Audit im Helper, sauberere Maintainer-Skripte.
- **0.3 – Benutzer & Gruppen:** anlegen, ändern, löschen, Passwort setzen; Erhöhungs-Token vom Helper.
- **0.4 – SMB-Freigaben:** Samba-Freigaben und -Benutzer mit `testparm`-Prüfung vor dem Neuladen.
- **Vor 0.5 – Docker-Proxy** mit Endpunkt-Allowlist, damit der Web-Dienst keinen direkten Socket-Zugriff mehr braucht.
- **0.5 – Docker vertiefen:** Logs live, Compose-Stacks, Netzwerke, Volumes, Images, Update-Check.
- **0.6 – System:** apt-Updates mit Live-Ausgabe, Ordnerrechte und ACLs.

## Architektur in Kürze

```
 Browser (Angular-SPA)
        │  HTTPS, Session-Cookie + CSRF-Token, SSE-Stream
        ▼
 dockpitd  ── unprivilegiert, Go-Standardbibliothek, CGO_ENABLED=0
        │      API, Sessions, Audit-Log, TLS, liefert die SPA aus
        │  Unix-Socket /run/dockpit/helper.sock (0660 + SO_PEERCRED)
        ▼
 dockpit-helper  ── root, Go + cgo (PAM)
                    fester Operationskatalog, nie eine Shell
        │
        ▼
 Docker Engine API (/run/docker.sock)
```

- **`dockpitd`** liest `/proc`, `/sys` und Docker, hält die Sessions und liefert die Web-Oberfläche aus.
- **`dockpit-helper`** erledigt nur, was root braucht: PAM-Prüfung, Ersteinrichtung, RAPL-Energiewerte,
  SMART-Kurzstatus. Jede Operation ist eine feste Route mit typisierten, validierten Parametern – es gibt
  keinen Exec- oder Datei-Endpunkt. Der Katalog steht in [`docs/API.md`](docs/API.md#helper-operationen-unix-socket).
- **Web-Oberfläche:** Angular (standalone, Signals, zoneless), Material M3, alle Schriften und Icons lokal gebündelt.

## Sicherheitsmodell

- **Privilegientrennung:** Der Web-Dienst läuft als Benutzer `dockpit`, nie als root. Root-Arbeit nur im Helper,
  der ausschließlich Verbindungen von `dockpitd` annimmt (Dateirechte + `SO_PEERCRED`).
- **Befehle:** Eingaben gehen nie an eine Shell – nur feste Programme mit Argumentlisten und Whitelist-Prüfung;
  Passwörter über stdin, nie als Argument.
- **Anmeldung:** PAM nur für Admin-Gruppen; Session-Cookie `HttpOnly; Secure; SameSite=Strict`
  (Leerlauf 30 min, höchstens 12 h), CSRF-Token plus Origin-Prüfung, Rate-Limit mit Sperre je IP und
  wachsender Wartezeit je Benutzername.
- **Eingaben/Fehler:** strikte JSON-Dekodierung mit Größenlimit; Clients erhalten nur Fehlercodes, Details stehen im Server-Log.
- **Audit-Log** (JSON-Zeilen) für Logins und Container-Aktionen.
- **Transport:** TLS (selbstsigniert automatisch oder eigenes Zertifikat); unverschlüsseltes HTTP nur auf `127.0.0.1`.
- **Oberfläche:** Content-Security-Policy ohne Inline-Skripte (Nonce je Antwort), keine CDNs, keine externen Ressourcen.

Der Docker-Proxy im Helper erlaubt Containerliste, Statistik, Start, Stopp und Neustart. Der Web-Dienst verwendet den Helper-Socket. Details zum Upgrade stehen in [INSTALL.md](docs/INSTALL.md).

**Sicherheitslücken bitte vertraulich melden** – nicht als öffentliches Issue, sondern über
GitHub: Reiter „Security“ → „Report a vulnerability“ (Security Advisories).

## Installation (.deb)

Kurzfassung, vollständige Anleitung mit Ersteinrichtung, Optionen, Reverse-Proxy und Teststatus in
[`docs/INSTALL.md`](docs/INSTALL.md):

```bash
sudo apt install ./dockpit_<version>_amd64.deb
sudo dockpit-helper setup-info     # Einrichtungscode + Zertifikats-Fingerabdruck
```

`apt` zieht Docker, Docker Compose und `smartmontools` als Abhängigkeiten nach, legt den Benutzer `dockpit` an und
startet beide Dienste. Danach im Browser `https://<server-ip>:8443` öffnen (selbstsigniertes Zertifikat einmalig
bestätigen) und mit dem Einrichtungscode den ersten Administrator anlegen.

Fertige Pakete sollen künftig als GitHub-Releases erscheinen; bis dahin das Paket selbst bauen (Voraussetzungen siehe [Entwicklung](#entwicklung),
zusätzlich `dpkg-dev`):

```bash
VERSION=0.2.3 make deb     # Ergebnis: dist/dockpit_0.2.3_amd64.deb
```

## Entwicklung

**Voraussetzungen**
- Go ≥ 1.26 (`go.mod`: `go 1.26`, Toolchain `go1.27.4` – wird bei Bedarf automatisch geladen, sofern `GOTOOLCHAIN` es erlaubt)
- `gcc` und `libpam0g-dev` für den Helper (cgo/PAM); der Web-Dienst baut ohne cgo
- Node.js in der aktuellen LTS-Version mit npm (Frontend: Angular 22.3, TypeScript 6.0, Vitest). Node wird nur zum
  Entwickeln und Bauen gebraucht – auf dem Server liefert `dockpitd` die fertig gebaute Oberfläche aus.

**Bauen und Testen**

```bash
make build       # bin/dockpitd, bin/dockpit-helper und frontend/dist (npm ci + ng build)
make test        # go vet + go test im Backend
make dev         # zeigt die drei Startbefehle für die lokale Entwicklung
```

`make dev` startet nichts selbst, sondern gibt aus: Helper mit `sudo` auf einem eigenen Socket, `dockpitd` mit
`-helper-socket` auf diesen Socket, dazu `npx ng serve` im Frontend. Der Helper läuft dabei als root – am besten
in einer VM oder einem Testcontainer entwickeln, nicht auf dem eigenen Arbeitsrechner.

Frontend einzeln:

```bash
cd frontend
npx ng build
npx ng test
```

**Gate vor jedem Commit**

```bash
make test                          # go vet + go test
gofmt -l backend                   # Ausgabe muss leer sein
(cd backend && go test -race ./... && govulncheck ./...)
(cd frontend && npx ng build && npx ng test)
```

`govulncheck` wird separat installiert (`go install golang.org/x/vuln/cmd/govulncheck@v1.11.0`). Dieselbe Version läuft in der CI (Job `Go`, `.github/workflows/ci.yml`) bei Pull Requests, auf `main` und bei Release-Tags; bei erreichbaren Befunden schlägt der Lauf fehl und es wird nichts veröffentlicht. Die Version wird in beiden Dateien von Hand angehoben.

**Konventionen**
- Ein Hauptzweig `main`; gearbeitet wird auf kurzlebigen `feature/…`-Zweigen, Merge per Pull Request.
- Commit-Nachrichten nach [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`, `docs:`, `test(backend):` …).
- **Ein Bereich pro Commit und PR:** Backend, Frontend und Packaging werden nicht gemischt.
- Der Web-Dienst nutzt nur die Go-Standardbibliothek; neue Module brauchen eine Begründung.
- Jede neue privilegierte Helper-Operation braucht eine Spezifikation (Parameter, Befehle, Capabilities,
  Rollback, Audit) und ein Sicherheitsreview, bevor sie gemergt wird.

## Projektstruktur

| Bereich | Pfad | Hinweise |
|---|---|---|
| Web-Dienst (Go, unprivilegiert) | `backend/cmd/dockpitd`, `backend/internal/{api,auth,audit,docker,sysmon,system,tlsutil}` | nur Standardbibliothek, `CGO_ENABLED=0` |
| Root-Helper (Go + cgo/PAM) | `backend/cmd/dockpit-helper`, `backend/internal/{helperapi,pam,rapl,setup}` | fester Operationskatalog über Unix-Socket, nie eine Shell |
| Web-Oberfläche (Angular-SPA) | `frontend/` | standalone, Signals, zoneless; ausgeliefert von `dockpitd` |
| Packaging (.deb, systemd, PAM) | `packaging/` | Referenz Debian 12/13 |
| Dokumentation | `docs/` | siehe unten |

**Dokumentation**
- [`docs/INSTALL.md`](docs/INSTALL.md) – Installation, Ersteinrichtung, Betrieb, Optionen, Teststatus
- [`docs/API.md`](docs/API.md) – HTTP-API, SSE-Frame-Format, Fehlercodes, Helper-Operationen
- [`docs/FRONTEND.md`](docs/FRONTEND.md) – Aufbau der Web-Oberfläche, Datenfluss, Performance-Ziele
- [`docs/ROADMAP.md`](docs/ROADMAP.md) – Meilensteine, offene Punkte, Sicherheitsleitplanken

## Lizenz

Apache License 2.0 – siehe [`LICENSE`](LICENSE).
