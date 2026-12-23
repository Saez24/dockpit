# Dockpit

Schlankes Web-Cockpit für Linux-Server und Homeserver: Docker-Container, Compose-Stacks und
Systemauslastung in einer Oberfläche, auf einem ganz normalen Debian. Dockpit ergänzt
[Cockpit](https://cockpit-project.org/) und ersetzt es nicht: Platten, Benutzer, SMB-Freigaben, Updates
und Systemverwaltung bleiben dort. Cockpit ist für Dockpit nicht erforderlich.

> **Status: Vorabversion (0.2.x).** Referenzsystem ist Debian 12/13. Geprüft wurde bisher nur Debian 13
> (amd64), und auch das nur teilweise; Debian 12 ist nicht geprüft
> (siehe [Teststatus](docs/INSTALL.md#teststatus)). Pakete gibt es nur als `.deb` für amd64.
> **Dockpit ist noch nicht für den Betrieb aus dem Internet gedacht** – nur im vertrauenswürdigen Netz
> betreiben (siehe [Sicherheitsmodell](#sicherheitsmodell)).

**Inhalt:** [Funktionen](#funktionen-heute) · [Installation](#installation) ·
[Sicherheitsmodell](#sicherheitsmodell) · [Entwicklung](#entwicklung)

## Dockpit aufrufen

Im Browser: **`https://<server-ip>:8443`** (mit `https`, z. B. `https://192.168.1.10:8443`).

Die IP-Adresse zeigt `hostname -I` auf dem Server. Zur Zertifikatswarnung und zur Anmeldung siehe
[Erste Anmeldung](#erste-anmeldung).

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
- Einzelcontainer anlegen, duplizieren, bearbeiten und (gestoppt) entfernen, mit Vorschau und Rückfall
  bei fehlgeschlagenem Ersetzen. Host-Pfade, Geräte und Capabilities begrenzt eine
  [Policy-Datei](docs/INSTALL.md#container-bearbeitung-konfigurieren).
- Images aus freigegebenen Registries laden, private über eine in Dockpit gespeicherte
  [Registry-Anmeldung](docs/INSTALL.md#registry-anmeldungen).
- Täglich nach neuen Images suchen und per Klick [aktualisieren](docs/INSTALL.md#image-updates), einzeln,
  je Compose-Dienst oder alle. Dabei gehen Image-Namen an die Registries.

**Compose-Stacks**
- Entwurf anlegen oder ein vorhandenes Compose-Projekt importieren, Vorschau prüfen, bereitstellen.
  Unterstützt wird eine [Teilmenge von Compose](docs/INSTALL.md#compose-stacks).

Bearbeiten, Entfernen, Image laden und Stacks brauchen die Docker-API 1.44 oder neuer
(siehe [Voraussetzungen](#voraussetzungen)).

**Anmeldung und Rechte**
- Login mit dem Linux-Konto über PAM, nur für Mitglieder von `dockpit-admin` oder `sudo`. `root` kann sich bewusst nicht anmelden.
- Ersteinrichtung im Browser mit einmaligem Einrichtungscode (oder per CLI `dockpit-helper add-admin`).
- **Verwaltungszugriff:** Ändernde Aktionen erfordern eine erneute Passworteingabe (nur Gruppe `sudo`/`wheel`),
  gültig 15 Minuten gleitend, höchstens 60 Minuten.

Die Oberfläche ist derzeit nur auf Deutsch.

## Geplant

Kurzfassung, Details und Reihenfolge in [`docs/ROADMAP.md`](docs/ROADMAP.md):

- Abnahme auf Debian 13 und 12, Härtung der systemd-Units im Laufzeittest.
- Docker-Netzwerke (inkl. macvlan/ipvlan), Images und Volumes verwalten, Container-Logs.
- Sparsamere Container-Statistik.
- arm64, RPM-basierte Distributionen und Arch Linux.

Benutzer, SMB-Freigaben und apt-Updates sind nicht mehr geplant, das übernimmt Cockpit.

## Architektur in Kürze

```
 Browser (Angular-SPA)
        │  HTTPS, Session-Cookie + CSRF-Token, SSE-Stream
        ▼
 dockpitd  ── unprivilegiert, Go, CGO_ENABLED=0
        │      API, Sessions, Audit-Log, TLS, liefert die SPA aus
        │  Unix-Socket /run/dockpit/helper.sock (0660 + SO_PEERCRED)
        ▼
 dockpit-helper  ── root, Go + cgo (PAM)
                    fester Operationskatalog, nie eine Shell
        │
        ▼
 Docker Engine API (/run/docker.sock)
```

- **`dockpitd`** liest `/proc` und `/sys`, hält die Sessions und liefert die Web-Oberfläche aus. Docker
  erreicht er nur über den Helper.
- **`dockpit-helper`** erledigt nur, was root braucht: PAM-Prüfung, Ersteinrichtung, RAPL-Energiewerte,
  SMART-Kurzstatus und alle Zugriffe auf Docker. Jede Operation ist eine feste Route mit typisierten, validierten Parametern – es gibt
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
- **Audit-Log** (JSON-Zeilen) für Logins und Docker-Aktionen.
- **Transport:** TLS (selbstsigniert automatisch oder eigenes Zertifikat); unverschlüsseltes HTTP nur auf `127.0.0.1`.
- **Oberfläche:** Content-Security-Policy ohne Inline-Skripte (Nonce je Antwort), keine CDNs, keine externen Ressourcen.

Zugriff auf den Docker-Socket bedeutet root auf dem Server. Deshalb spricht nur der Helper mit Docker;
die Unit von `dockpitd` sperrt den Socket, und der Benutzer `dockpit` gehört nicht in die Gruppe `docker`.

**Sicherheitslücken bitte vertraulich melden** – nicht als öffentliches Issue, sondern über
GitHub: Reiter „Security“ → „Report a vulnerability“ (Security Advisories).

## Installation

Die Befehle setzen `sudo` voraus. Ohne `sudo` führst du sie als root ohne das Präfix aus. Ausführliche
Anleitung mit Optionen, Betrieb und Störungsbehebung: [`docs/INSTALL.md`](docs/INSTALL.md).

### Voraussetzungen

| Was | Anforderung |
|---|---|
| Betriebssystem | Debian 13 (trixie) oder Debian 12 (bookworm) mit systemd |
| Architektur | amd64 (`dpkg --print-architecture`) |
| Netz | vertrauenswürdiges Netz, Port 8443/tcp frei |
| Docker | `docker.io` oder `docker-ce` |
| Weitere Pakete | `libc6` (ab 2.34), `libpam0g`, `passwd`, `adduser` |
| Empfohlen | `smartmontools` (ohne das Paket keine SMART-Werte), `docker-compose-plugin` ab 2.30.2 (ohne das Paket keine Compose-Stacks) |

Die Pakete musst du nicht vorab installieren: `apt` holt fehlende Abhängigkeiten selbst, empfohlene Pakete
in der Standardeinstellung ebenfalls. `docker-compose-plugin` gibt es im
[Docker-Repository](https://docs.docker.com/engine/install/debian/); richte es vor Dockpit ein, wenn du Stacks
nutzen willst. Das `docker-compose` aus den Debian-Quellen ist zu alt und vorher zu entfernen
(siehe [Docker Compose](docs/INSTALL.md#docker-compose)).

**Debian 12:** `docker.io` aus Debian 12 (Docker 20.10, API 1.41) ist für Bearbeiten, Entfernen, Image laden
und Stacks zu alt. Dashboard sowie Start, Stopp und Neustart sind davon nicht betroffen. Für den vollen
Umfang installierst du **vor** Dockpit `docker-ce` und `docker-compose-plugin` aus dem
[offiziellen Docker-Repository](https://docs.docker.com/engine/install/debian/)
(siehe [Docker-Versionen](docs/INSTALL.md#docker-versionen)).

### Vorher konfigurieren

**Nötig:** an Dockpit selbst nichts, die ausgelieferten Standardwerte funktionieren. Prüfe nur:

- Das Konto, mit dem du dich anmelden willst, braucht ein Linux-Passwort. `root` kann sich nicht anmelden.
- Dockpit lauscht nach der Installation sofort auf **allen Netzwerkschnittstellen**, Port 8443. Ist der Server
  auch aus nicht vertrauenswürdigen Netzen erreichbar, beschränke den Zugriff vorher an der Firewall.
  Ist eine Firewall aktiv, gib den Port für dein Netz frei (z. B. `sudo ufw allow 8443/tcp`).

**Optional**, auch nach der Installation möglich:

| Was | Wo |
|---|---|
| Port oder Listen-Adresse | `/etc/default/dockpit`: `-listen` in `DOCKPIT_ARGS` **und** `-reserved-ports` in `DOCKPIT_HELPER_ARGS`, danach beide Dienste neu starten |
| Eigenes TLS-Zertifikat | `-tls-cert` und `-tls-key` in `DOCKPIT_ARGS` (für den Benutzer `dockpit` lesbar, nicht unter `/home`) |
| Reverse-Proxy | [Hinweise in INSTALL.md](docs/INSTALL.md#optionen-von-dockpitd-auszug-vollständig-dockpitd--h) |
| Erlaubte Host-Pfade, Geräte, Capabilities, Registries | `/etc/dockpit/container-policy.json`, siehe [Container-Bearbeitung](docs/INSTALL.md#container-bearbeitung-konfigurieren). Standard: Bind-Mounts unter `/srv`, `/mnt`, `/media`, `/home` (unter `/home` nur im eigenen Heimatverzeichnis) |

### Paket beziehen

Die CI-Pipeline ist so eingerichtet, dass ein Versions-Tag (`vX.Y.Z`) auf `main` ein GitHub-Release mit
`dockpit_X.Y.Z_amd64.deb` und `SHA256SUMS` veröffentlicht. Liegt auf der
[Releases-Seite](https://github.com/Saez24/dockpit/releases) ein Paket, lade beide Dateien in denselben
Ordner und prüfe sie:

```bash
sha256sum --check SHA256SUMS
```

**Gibt es dort noch kein Release, baust du das Paket selbst.** Dafür brauchst du:

- ein amd64-System, am besten **Debian 12**: Die Pipeline baut dort, ein auf neuerem System gebauter Helper
  kann auf Debian 12 an der glibc-Version scheitern. Der Zielserver selbst muss nicht der Build-Rechner sein.
- `git make gcc libc6-dev libpam0g-dev dpkg-dev`
- Go ≥ 1.26 (die in `backend/go.mod` verlangte Toolchain lädt Go nach, sofern `GOTOOLCHAIN` das erlaubt)
- Node.js 26 (siehe `.nvmrc`) mit npm
- Internetzugang für Go-Modul und npm-Pakete

```bash
sudo apt install git make gcc libc6-dev libpam0g-dev dpkg-dev   # Go und Node.js separat installieren
git clone https://github.com/Saez24/dockpit.git   # privates Repo: GitHub-Zugang nötig
cd dockpit
make deb                                                        # Ergebnis: dist/dockpit_<version>_amd64.deb
```

Die Version ergibt sich aus dem Git-Tag, ohne Tag entsteht eine Entwicklungsversion (`0.0.0+git.…`).

**Eigene Version vergeben:** Mit `VERSION` bestimmst du Versionsnummer und Dateinamen selbst:

```bash
VERSION=0.2.7+pr1 make deb       # Ergebnis: dist/dockpit_0.2.7+pr1_amd64.deb
```

`VERSION` muss eine gültige Debian-Version sein und mit einer Ziffer beginnen. `_amd64.deb` hängt das
Build-Skript selbst an. Für ein Upgrade muss die neue Version höher sein als die installierte
(`dpkg-query -W dockpit`). Mehr unter [Paket selbst bauen](docs/INSTALL.md#paket-selbst-bauen).

### Installieren

Im Ordner mit dem Paket (beim Selbstbau `dist/`; das `./` ist wichtig):

```bash
sudo apt update
sudo apt install ./dockpit_<version>_amd64.deb
```

Das Paket legt den Systembenutzer `dockpit` und die Gruppe `dockpit-admin` an, startet die Dienste
`dockpit-helper` und `dockpitd` und zeigt die Adresse an. Führst du die Erstinstallation mit `sudo` aus,
wird dein Benutzer in `dockpit-admin` aufgenommen.

### Erste Anmeldung

Öffne `https://<server-ip>:8443`. Das Zertifikat ist selbstsigniert, der Browser warnt. Vergleiche vor dem
Bestätigen den SHA-256-Fingerabdruck:

```bash
sudo openssl x509 -in /var/lib/dockpit/tls/cert.pem -noout -fingerprint -sha256
```

Das Zertifikat entsteht beim ersten Start, gilt 825 Tage und wird nicht automatisch erneuert.

Wie es weitergeht, hängt davon ab, ob schon ein Administrator existiert. Als solcher zählt jedes Mitglied
von `dockpit-admin`, `sudo` oder `wheel` außer `root`.

**A) Es gibt schon einen (der Normalfall nach `sudo apt install`):** Melde dich mit diesem Linux-Benutzer
und seinem Passwort an. Es wird kein Einrichtungscode gebraucht.

**B) Es gibt noch keinen (z. B. Installation direkt als root auf frischem Debian):** Die Einrichtungsseite
erscheint. Den Code liest du auf dem Server:

```bash
sudo dockpit-helper setup-info     # Einrichtungscode + Zertifikats-Fingerabdruck
```

Vergib Benutzername und Passwort (mindestens 12 Zeichen) für ein **neues** Konto und wähle „sudo“, wenn es
ändern darf. Der Code gilt 60 Minuten und wird nach 5 Fehlversuchen erneuert. Ohne Browser:
`sudo dockpit-helper add-admin --sudo BENUTZER` (legt ebenfalls ein neues Konto an).

**Rechte:** Mitglieder von `dockpit-admin` können sich anmelden und ansehen. Für Änderungen schaltest du oben
rechts „Verwaltungszugriff“ mit deinem Passwort frei; das geht nur mit Mitgliedschaft in `sudo` (oder `wheel`).
Vorhandene Konten schaltest du so frei:

```bash
sudo usermod -aG dockpit-admin BENUTZER     # anmelden und ansehen
sudo usermod -aG sudo BENUTZER              # zusätzlich ändern (gibt auch volle sudo-Rechte auf dem Server)
```

### Prüfen

```bash
systemctl status dockpit-helper dockpitd          # beide "active (running)"
curl -k https://127.0.0.1:8443/api/health         # {"status":"ok"}
journalctl -u dockpitd -u dockpit-helper          # bei Problemen
```

(`-k`, weil das Zertifikat selbstsigniert ist; bei geändertem Port anpassen.)

### Aktualisieren

Neues Paket beziehen oder bauen und wie bei der Installation einspielen:

```bash
sudo apt install ./dockpit_<neue-version>_amd64.deb
```

Die Dienste werden neu gestartet, alle Sitzungen enden. Hast du Konfigurationsdateien geändert, kann `dpkg`
nachfragen, welche Fassung gelten soll. Behältst du deine, prüfe neue Einträge selbst
(siehe [Container-Bearbeitung](docs/INSTALL.md#container-bearbeitung-konfigurieren)).

### Deinstallieren

```bash
sudo apt remove dockpit    # Konfiguration, Zustand und Logs bleiben
sudo apt purge dockpit     # löscht auch diese, einschließlich aller Stack-Daten
```

`purge` löscht außerdem die Gruppe `dockpit-admin`. Sichere vorher benötigte Stack-YAMLs. Der Systembenutzer
`dockpit` bleibt gesperrt zurück, bei der Einrichtung angelegte Administratorkonten bleiben bestehen.
**Vorsicht mit `apt autoremove`:** Wurde Docker nur als Abhängigkeit von Dockpit installiert, kann `apt` es
danach mit entfernen. Prüfe die Liste, bevor du bestätigst.

## Entwicklung

**Voraussetzungen**
- Go ≥ 1.26 (`go.mod`: `go 1.26`, Toolchain `go1.27.5` – wird bei Bedarf automatisch geladen, sofern `GOTOOLCHAIN` es erlaubt)
- `gcc` und `libpam0g-dev` für den Helper (cgo/PAM); der Web-Dienst baut ohne cgo
- Node.js 26 (`.nvmrc`) mit npm (Frontend: Angular 22.3, TypeScript 6.0, Vitest). Node wird nur zum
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
| Root-Helper (Go + cgo/PAM) | `backend/cmd/dockpit-helper`, `backend/internal/{helperapi,pam,rapl,setup,dockerproxy,dockeredit,imagepull,stackspec,drivesmart}` | fester Operationskatalog über Unix-Socket, nie eine Shell; einzige Fremdabhängigkeit `go.yaml.in/yaml/v3` in `stackspec` |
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
