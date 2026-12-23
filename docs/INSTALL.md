# Installation auf Debian

## Schnellstart (empfohlen): .deb-Paket

```bash
sudo apt install ./dockpit_<version>_amd64.deb
```
`apt` installiert dabei automatisch fehlende Abhängigkeiten, vor allem **Docker** (`docker.io` oder `docker-ce`).
**Docker Compose** ist keine Abhängigkeit, sondern eine Empfehlung (siehe [Docker Compose](#docker-compose)). Das Paket legt den Benutzer `dockpit` an, richtet beide
Dienste (`dockpit-helper`, `dockpitd`) ein und startet sie. Am Ende steht die Adresse im Terminal:

**`https://<server-ip>:8443`** (selbstsigniertes Zertifikat: Browser-Warnung einmalig bestätigen)

### Nach der Installation: Firewall und SSH-Port

**Firewall:** Ist `ufw` aktiv, ist `https://<server-ip>:8443` erst nach einer Freigabe erreichbar. Gib den Port nur für dein LAN frei
(`<LAN-Netz>` z. B. `192.168.1.0/24`):
```bash
sudo ufw allow from <LAN-Netz> to any port 8443 proto tcp
```

**SSH-Port:** `/etc/default/dockpit` enthält voreingestellt `DOCKPIT_HELPER_ARGS="-reserved-ports 22/tcp,8443/tcp"`. Dort muss dein echter
SSH-Port stehen. So prüfst du ihn:
```bash
sudo sshd -T | grep -i '^port '
```
Lautet er z. B. `4422`, ändere die Zeile in `DOCKPIT_HELPER_ARGS="-reserved-ports 4422/tcp,8443/tcp"` und starte den Helper neu:
```bash
sudo systemctl restart dockpit-helper
```
Die Liste nennt Host-Ports, die Container nicht belegen sollen: Beim Anlegen und Bearbeiten von Containern lehnt Dockpit sie ab, bei
Compose-Stacks warnt es nur. An SSH und Firewall ändert sie nichts. `22/tcp` gilt immer als reserviert, auch wenn es nicht in der Liste steht.
Die Datei ist ein Conffile: Die Paketskripte überschreiben sie nicht; hat sich beim Upgrade auch die Paketvorlage geändert, entscheidet
`dpkg` (Rückfrage), welche Fassung gilt.

### Ersteinrichtung (auf einem frischen Debian ohne weiteren Benutzer)
Beim ersten Aufruf erscheint die Einrichtungsseite, solange noch kein Administrator existiert.
Den **Einrichtungscode** liest du auf dem Dockpit-Server mit:
```bash
sudo dockpit-helper setup-info     # Code + SHA-256-Fingerabdruck des Zertifikats (mit der Browser-Anzeige vergleichen)
```
Dort legst du Benutzername und Passwort (mind. 12 Zeichen) fest. Der Helper erstellt einen echten Linux-Benutzer ohne Shell
(`nologin`, nur für Dockpit) in `dockpit-admin` – optional zusätzlich in `sudo` für den Verwaltungszugriff. Danach ist die Seite
gesperrt. Der Code liegt in `/run/dockpit/setup-code` mit Modus `0600`. Er ist 60 Minuten gültig und wird nach 5 Fehlversuchen erneuert. `setup-info` zeigt den aktuellen Code.
Ohne Browser: `sudo dockpit-helper add-admin --sudo BENUTZER`.

### Anmeldung und „Verwaltungszugriff“
- Anmelden dürfen Mitglieder der Gruppen `dockpit-admin` oder `sudo` (mit Linux-Passwort). **root kann sich bewusst nicht anmelden.**
- Ohne Zusatzrechte ist der Zugriff **eingeschränkt** (ansehen). Für ändernde Aktionen schaltet man oben rechts
  **„Verwaltungszugriff“** per erneuter Passworteingabe frei: Container starten, stoppen, neu starten, bearbeiten, anlegen und
  entfernen, Images laden und aktualisieren, Registry-Anmeldungen und Prüfintervall ändern sowie Stack-Entwürfe öffnen, speichern, importieren, bereitstellen, entfernen und verwerfen.
  Benutzer, Freigaben und System-Updates (apt) verwaltest du mit Cockpit.
  Das dürfen nur Mitglieder der Gruppe `sudo` (oder `wheel`). Der Zugriff endet nach 15 Minuten Inaktivität, spätestens nach
  60 Minuten oder per Klick.
- Weiteren Benutzer freischalten: `sudo usermod -aG dockpit-admin BENUTZER` (nur ansehen) bzw. zusätzlich `-aG sudo` (Verwaltungszugriff).

### Docker-Versionen
- Die Container-Bearbeitung benötigt Docker-API 1.44. Das `docker.io`-Paket auf Debian 12 (Docker 20.10, API 1.41) ist dafür zu alt. Verwende Docker CE oder Debian 13, wenn du Container bearbeiten möchtest. Dasselbe gilt für „Image laden“ (`pull_unsupported` auf Debian 12 mit `docker.io`) und „Container entfernen“ (`remove_unsupported`).

### Docker Compose

Compose-Stacks brauchen **Docker Compose ab 2.30.2** an der festen Stelle
`/usr/libexec/docker/cli-plugins/docker-compose` und den System-D-Bus (Paket `dbus`). Die Quelle ist
`docker-compose-plugin` aus dem [Docker-Repository](https://docs.docker.com/engine/install/debian/). Das
`docker-compose` aus den Debian-Quellen ist zu alt (Debian 13: 2.26.1, Debian 12: 1.29).

- **Neu installieren:** zuerst das Docker-Repository einrichten, dann Dockpit. `apt` installiert die Empfehlung mit.
- **Ohne Compose** (kein Docker-Repository, `dpkg -i`, `--no-install-recommends`) installiert und läuft Dockpit.
  Nur Compose-Stacks sind abgeschaltet; die Oberfläche nennt den Grund. Container, Netzwerke und Monitoring
  sind davon nicht betroffen. Eine spätere Installation wirkt ohne Neustart von Dockpit.
- **Debians `docker-compose` vorher entfernen**, wenn das Docker-Repository eingerichtet ist:

  ```bash
  dpkg -l docker-compose 2>/dev/null | grep ^ii && sudo apt remove docker-compose
  ```

  Beide Pakete liefern dieselbe Datei, ohne sich gegenseitig auszuschließen. `apt` bricht sonst beim
  Installieren oder Upgrade mit „trying to overwrite …/cli-plugins/docker-compose“ ab. Ist das passiert:
  `sudo apt remove docker-compose && sudo apt --fix-broken install`.
- **Nach einem Upgrade** prüfen, ob die Stacks aktiv sind:

  ```bash
  /usr/libexec/docker/cli-plugins/docker-compose version --short   # mindestens 2.30.2
  ```

  Fehlt die Datei: `sudo apt install docker-compose-plugin`.
- **Stack-Entwürfe der bisherigen Funktion** liegen unter `/var/lib/dockpit-helper/stacks/`. Die neuen
  Compose-Stacks lesen und ändern diesen Ordner nicht. Übernahme von Hand: das YAML in eine `compose.yaml`
  in einem Ordner unter deinem Home kopieren und dort registrieren.
- Ein Downgrade oder `apt remove` lässt `projects/` liegen; `apt purge` löscht Registrierungen, Variablen und
  bereitgestellte Stände. Projektdateien im Home und laufende Container bleiben in jedem Fall.
- Ungeprüft: Debian 12 (systemd 252).

### Betrieb
```bash
systemctl status dockpitd dockpit-helper      # Status
journalctl -u dockpitd -u dockpit-helper -f   # Logs
sudo nano /etc/default/dockpit                # Port/Optionen; danach: sudo systemctl restart dockpitd
sudo tail -f /var/log/dockpit/audit.log       # Audit-Log (Logins, Container-Aktionen)
```

### Audit: `add-admin` auf der Konsole
`sudo dockpit-helper add-admin` schreibt das Ereignis `helper_add_admin` über syslog ins Journal, nicht in `audit.log`. Es nennt den
aufrufenden Benutzer (`SUDO_USER`, sonst `root`), das Ziel, `sudo=true|false` und das Ergebnis (`created`, `ok`,
`failed stage=create|password`).

```bash
sudo journalctl -t dockpit-helper _UID=0 | grep helper_add_admin
```

Nicht mit `-u dockpit-helper` suchen, der Befehl läuft außerhalb der Unit. `_UID=0` nicht weglassen: Ohne den Filter kann jeder
lokale Benutzer mit `logger -t dockpit-helper` Einträge fälschen. Ist das Journal nicht erreichbar oder nicht beschreibbar, erscheint
der Eintrag nur auf stderr und der Admin wird trotzdem angelegt, damit die Wiederherstellung nicht blockiert (akzeptiertes Restrisiko).

### Alarm: volle Rate-Limit-Tabelle (`limit_table_full`)
Dockpit merkt sich Fehlversuche je Client-IP und Benutzername in begrenzten Tabellen. Ist eine Tabelle voll mit aktiven Sperren,
werden neue Clients mit `429` abgewiesen, **auch Administratoren**. Das deutet auf einen verteilten Angriff (Passwort- oder
Code-Raten von vielen Adressen) hin. Prüfe dann, ob Dockpit unbeabsichtigt aus dem Internet erreichbar ist, und sperre die Quellen
an Firewall oder Reverse-Proxy.

- Server-Log: Fehler `ALARM: rate limit table full …` mit `reason=limit_table_full`, `scope` (`login`, `elevate`, `setup`) und `suppressed`.
- Audit-Log: `<scope>_blocked` mit `limit_table_full suppressed=<n>`.
- Je Scope höchstens ein Eintrag pro Minute. `suppressed` zählt die seit dem letzten Eintrag nicht protokollierten Abweisungen und
  wird nach dem Ende einer Welle nachgereicht. In diesem Nachtrag sind IP, Benutzer und Request-ID leer.

```bash
journalctl -u dockpitd | grep limit_table_full
sudo grep limit_table_full /var/log/dockpit/audit.log
```

### Optionen von `dockpitd` (Auszug, vollständig: `dockpitd -h`)
| Flag | Default | Zweck |
|---|---|---|
| `-cookie-secure` | `true` | `Secure`-Attribut am Session-Cookie. Browser akzeptieren es auch auf `http://localhost`; `false` nur im Notfall (Warnung im Log), im Betrieb nie. |
| `-trusted-proxies` | leer (keiner) | Kommagetrennte IPs/CIDRs vertrauenswürdiger Reverse-Proxys, z. B. `127.0.0.1,10.0.0.0/24`. Nur von diesen wird `X-Forwarded-For` ausgewertet (echte Client-IP für Rate-Limit und Audit-Log). |
| `-log-level` | `info` | `debug`, `info`, `warn`, `error`; JSON-Logs ins Journal. Ungültiger Wert → Dienst startet nicht. |

**Hinter einem Reverse-Proxy** (nginx, Caddy, Traefik): Proxy per TLS zu Dockpit verbinden oder Dockpit nur auf `127.0.0.1`
lauschen lassen, und die Proxy-Adresse in `-trusted-proxies` eintragen – sonst zählt das Login-Rate-Limit alle Anfragen als eine
IP (die des Proxys). Der Proxy muss den `Host`-/`Origin`-Header unverändert durchreichen (Cross-Origin-Schutz) und darf
SSE nicht puffern (nginx: `proxy_buffering off` für `/api/system/stream`).

Bei einem abweichenden `-listen` in `/etc/default/dockpit` passe auch `-reserved-ports` in `DOCKPIT_HELPER_ARGS` an.
Beispiel für Port 8080: `DOCKPIT_HELPER_ARGS="-reserved-ports 22/tcp,8080/tcp"`. Starte danach beide Dienste neu.
Prüfe beim Upgrade einer angepassten Konfigurationsdatei, ob der neue Eintrag übernommen wurde.

Firewall und SSH-Port: siehe [Nach der Installation](#nach-der-installation-firewall-und-ssh-port); bei abweichendem `-listen` gib dort den gewählten Port frei.
Deinstallieren: `sudo apt remove dockpit` (mit `purge` auch Konfiguration, Zustand, Logs und die Gruppe `dockpit-admin` entfernen). Der Systembenutzer `dockpit` und seine Gruppe bleiben auch nach `purge` bestehen; der Benutzer wird gesperrt, damit seine UID nicht neu vergeben wird. Eine Neuinstallation verwendet ihn weiter. Kann `purge` das Konto nicht sperren (oder hat ein Konto `dockpit` ein anderes Home als `/var/lib/dockpit` und bleibt deshalb unangetastet), erscheint ein Hinweis.

Nach `apt purge` und Neuinstallation sind die Mitgliedschaften in `dockpit-admin` verloren. Automatisch wieder aufgenommen wird nur der Benutzer, der die Installation mit `sudo` ausführt; bei einer Installation direkt als root (z. B. nach `su -`) niemand. Alle anderen nimmst du erneut auf: `sudo usermod -aG dockpit-admin BENUTZER`.

Meldet die Installation oder ein Upgrade, dass der Benutzer `dockpit` ein anderes Home als `/var/lib/dockpit` hat: Ein vorhandenes Konto `dockpit` wird nicht neu angelegt und nicht verändert, der Webdienst `dockpitd` läuft aber darunter. Wer dieses Konto nutzt, kann den TLS-Schlüssel und das Audit-Log lesen und ohne Dockpit-Anmeldung Docker-Daten über den Helper abfragen. Starten, Stoppen und Ändern verlangen weiterhin den Verwaltungszugriff. Prüfe zuerst die Herkunft (`getent passwd dockpit`, `id dockpit`, `ps -u dockpit`).

- **Dockpits eigenes Konto, nur das Home wurde geändert:** `sudo systemctl stop dockpitd && sudo usermod --home /var/lib/dockpit dockpit && sudo systemctl start dockpitd`.
- **Fremdes Konto:** Es darf nicht zugleich Dockpits Dienstkonto sein. `sudo apt purge dockpit` (löscht Konfiguration und Zustand einschließlich der Stacks, also vorher sichern; das fremde Konto wird nicht gesperrt), dann das fremde Konto und seine Gruppe `dockpit` umbenennen (`sudo usermod --login NEUERNAME dockpit`, `sudo groupmod --new-name NEUERNAME dockpit`) und Dockpit neu installieren. Was den alten Namen verwendet (Cronjobs, Dienste, `sudoers`), passt du selbst an.

Meldet die Installation oder ein Upgrade, dass der Benutzer `dockpit` Mitglied zusätzlicher Gruppen ist: Dockpit vergibt ihm keine und benötigt keine, der Webdienst `dockpitd` erhält aber deren Rechte. Prüfe die Herkunft (`id dockpit`), entferne sie mit `sudo gpasswd -d dockpit GRUPPE` und starte den Dienst neu (`sudo systemctl restart dockpitd`).

`smartmontools` ist nur empfohlen (`Recommends`), damit apt den `smartd`-Daemon nicht erzwingt. Ohne das Paket zeigt Dockpit keine SMART-Werte. Nachinstallieren: `sudo apt install smartmontools`. Dockpit fragt unterstützte SATA- und NVMe-Geräte lesend über den Helper ab. Die VM benötigt vom Hypervisor bereitgestellte Laufwerksdaten, damit sie SMART-Werte anzeigen kann.

## Paket selbst bauen
Voraussetzungen: Go ≥ 1.26 (`go.mod` verlangt Toolchain go1.27.5; ältere Go-Versionen laden sie automatisch nach, sofern `GOTOOLCHAIN` das erlaubt), `gcc`, `libpam0g-dev`, Node.js (aktuelle LTS) mit `npm`, `dpkg-dev`. Node wird nur für den Build gebraucht, nicht auf dem Server.
```bash
make deb          # erzeugt dist/dockpit_<version>_amd64.deb
```

Auf einem sauberen Checkout mit Tag `vX.Y.Z` trägt das Paket die Version `X.Y.Z`. Ohne Tag entsteht eine lokale Entwicklungsversion. Für ein Testupgrade von einer bereits installierten höheren Version kannst du mit `VERSION=<Debian-Version> make deb` eine passende Version setzen.

Die GitHub-Pipeline prüft Go und Angular. Ein Release-Tag auf `main` stößt nach den Prüfungen den Debian-amd64-Build und die Veröffentlichung des Pakets mit `SHA256SUMS` an.

## Sicherheit in Kürze
- Der Web-Dienst läuft als `dockpit`, nur der Helper als root; der Helper akzeptiert ausschließlich diesen Unix-Benutzer (Dateirechte + SO_PEERCRED).
- Der Docker-Proxy läuft im Helper. Die Paket-Unit von `dockpitd` sperrt den Docker-Standardsocket und benötigt keine Mitgliedschaft in der Gruppe `docker`. Entferne bei einem Upgrade manuell eingerichtete Docker-Gruppenrechte und ACLs für `dockpit` sowie alte `-docker-socket`-Optionen in `/etc/default/dockpit`. Für einen abweichenden Engine-Socket setze `-docker-socket` am Helper und entziehe dem Webdienst auch für diesen Pfad den direkten Zugriff.
- Hinter einem Reverse-Proxy wird `X-Forwarded-For` nur von Adressen aus `-trusted-proxies` ausgewertet (siehe Optionen oben).
- Sessions liegen im Arbeitsspeicher: Ein Dienstneustart meldet alle ab.

## Container-Bearbeitung konfigurieren

Die Host-Policy liegt in `/etc/dockpit/container-policy.json` (`root:root`, `0644`). Für Host-Netzwerk, `NET_ADMIN` oder Grafikgeräte unter `/dev/dri` kannst du die benötigten Einträge aus `/usr/share/doc/dockpit/examples/container-policy.json` übernehmen. Kopiere die Beispieldatei nie als Ganzes, sondern übernimm nur die Einträge, die du wirklich brauchst. Starte nach einer Änderung `dockpit-helper` neu.

Standardmäßig sind Bind-Quellen unter `/srv`, `/mnt`, `/media` und `/home` vorgesehen. Alle Pfadkomponenten müssen die Eigentümer- und Schreibrechteprüfung des Helpers bestehen. Bei einem gemeinsam genutzten Elternverzeichnis mit Modus `0777` kannst du beispielsweise `chmod 1777` verwenden, wenn es für alle beschreibbar bleiben soll. Soll ausschließlich der Eigentümer schreiben können, ist `chmod 0755` eine Option.

### Bind-Quellen unter `/home`

Unter `/home` gelten engere Regeln als unter den übrigen Wurzeln:

- Erlaubt ist nur ein Pfad **im eigenen Heimatverzeichnis** des angemeldeten Administrators, frühestens eine Ebene darunter, also etwa `/home/<benutzer>/fotos`. `/home` selbst, `/home/<benutzer>` und die Heimatverzeichnisse anderer Benutzer werden abgelehnt.
- Pfadkomponenten, die mit `.` beginnen (`.ssh`, `.config`, `.docker` …), werden abgelehnt.
- Das Heimatverzeichnis und alle Verzeichnisse bis zur Quelle müssen dem Administrator oder root gehören und dürfen für Gruppe oder andere nicht beschreibbar sein.
- Lege solche Binds möglichst **nur lesend** an. Schreibzugriff ist möglich, die Vorschau warnt dann ausdrücklich.

Die Helper-Unit blendet dafür `/home` schreibgeschützt ein (`ProtectHome=tmpfs` mit `BindReadOnlyPaths=-/home`). Für Bind-Quellen prüft der Helper dort nur Besitzer, Rechte und ACLs und liest keine Dateiinhalte. Einzige Ausnahme sind `env_file`-Dateien beim Import von Compose-Projekten (siehe [Import mit `env_file`](#import-mit-env_file-und-secretroots)). `/root` und `/run/user` bleiben verdeckt.

Wer `/home` nicht freigeben will, entfernt den Eintrag `"/home"` aus `bindRoots` in `/etc/dockpit/container-policy.json` und startet den Helper neu:

```bash
sudo systemctl restart dockpit-helper
```

**Upgrade von einer älteren Version:** Die Policy-Datei ist ein Conffile. Hast du sie nie geändert, ersetzt dpkg sie beim Upgrade still durch die neue Fassung mit `/home`. Hast du sie geändert, fragt dpkg nach, welche Fassung gelten soll. Behältst du deine Fassung, bleibt `/home` gesperrt, bis du `"/home"` selbst in `bindRoots` einträgst und den Helper neu startest. Die neue Paketfassung liegt danach zum Vergleich in `/etc/dockpit/container-policy.json.dpkg-dist`. Das gilt ebenso für unbeaufsichtigte Upgrades mit `--force-confold` (z. B. `unattended-upgrades`): Dort fragt dpkg nicht, und eine geänderte Policy bleibt ohne `/home`. Prüfen kannst du das mit:

```bash
grep -n '"/home"' /etc/dockpit/container-policy.json
```

### Images laden: freigegebene Registries

Fehlt beim Anlegen oder Bearbeiten das Image, bietet die Oberfläche „Image laden“ an. Dockpit lädt nur aus freigegebenen Registries und nur für die Plattform des Servers. Dieselbe Liste gilt für die [Update-Prüfung](#image-updates). Die ausgelieferte Policy enthält:

```json
"registries": ["docker.io", "ghcr.io", "lscr.io", "quay.io"]
```

Eine [Anmeldung](#registry-anmeldungen) gibt ihre Registry zusätzlich frei:

| Schlüssel `registries` in der Policy | Wirksam |
|---|---|
| Liste mit Einträgen | die Liste und alle Registries mit Anmeldung |
| fehlt | nur Registries mit Anmeldung; ohne Anmeldung sind Laden und Prüfung aus |
| `[]` | für Laden und Prüfung nichts, auch nicht mit Anmeldung; `compose up` sendet gespeicherte Token weiter |
| Policy ungültig | nichts |

- Erlaubt sind höchstens 16 Hostnamen mit mindestens einem Punkt, ohne Port, ohne IP-Literal, ohne `localhost`. `index.docker.io` ist kein gültiger Eintrag (nur `docker.io`). Ein ungültiger Wert macht die ganze Policy ungültig, dann ist auch das Bearbeiten aus.
- Bearbeiten und Anlegen funktionieren auch ohne freigegebene Registry.
- **Upgrade mit geänderter Policy:** Hast du `container-policy.json` angepasst, behält dpkg deine Fassung (auch mit `--force-confold`), und der neue Schlüssel fehlt. `postinst` weist darauf hin, dass Laden und Update-Prüfung ohne Anmeldung aus sind. Trage `registries` dann selbst ein und starte den Helper neu. Die Policy wird nur beim Start des Helpers gelesen.

  ```bash
  grep -n '"registries"' /etc/dockpit/container-policy.json
  sudo systemctl restart dockpit-helper
  ```

- **Was du mit einem Eintrag freigibst:** Das Laden selbst führt dockerd aus, nicht Dockpit. Ein Eintrag umfasst deshalb auch den Token-Server (Auth-Realm) der Registry, ihre Weiterleitungen für Blobs (CDN) und die `registry-mirrors` aus `/etc/docker/daemon.json`. Trage nur Registries ein, denen du vertraust. Interne Hostnamen sind möglich, das ist eine bewusste Entscheidung von root.
- **Unsichere Registries:** Steht eine Registry in `insecure-registries` von `daemon.json`, verweigert Dockpit das Laden (`registry_insecure`).
- **Platz und Größe:** Dockpit misst den freien Platz unter `DockerRootDir` (Standard `/var/lib/docker`), beim containerd-Image-Store zusätzlich unter `/var/lib/containerd` (das Minimum zählt). Ein abweichendes `root` in `/etc/containerd/config.toml` liest Dockpit nicht, dann ist das Laden aus. Die Reserve beträgt `max(2 GiB, 5 % des Dateisystems)`, höchstens 20 GiB. Vor dem Start muss die Reserve plus 1 GiB frei sein. Ein Image darf höchstens 10 GiB groß sein (fest im Code). Unterschreitet der freie Platz während des Ladens die Reserve, bricht Dockpit ab.
- **Reste nach Abbruch:** Bereits vollständig geladene Layer bleiben im Docker-Speicher. Dockpit räumt sie nicht auf. Prüfen und aufräumen von Hand: `sudo docker system df` und `sudo docker image prune`.
- **Signaturen:** Die Docker-Engine-API bietet keine Signaturprüfung. Für feste Stände eine Digest-Referenz (`name@sha256:…`) verwenden.

Der Helper wartet beim Stoppen bis zu 70 s (`TimeoutStopSec=70s`), damit ein laufender geprüfter Start sein Zeitbudget abschließt und laufende Ladevorgänge ihren Abbruch ins Audit schreiben.

### Geprüfter Start

Container, die mit Dockpit angelegt oder bearbeitet wurden (Label `io.dockpit.edit.job`), startet Dockpit nur nach einer erneuten Prüfung: Bind-Mounts, Geräte, Capabilities und Netzwerkmodus gegen die **aktuelle** Policy, nach dem Start die tatsächlich eingehängten Bind-Quellen. Weicht eine Quelle ab (etwa ein inzwischen ersetzter Symlink), stoppt Dockpit den Container sofort und meldet „Start verweigert“. Ist die Policy ungültig oder Docker nicht erreichbar, startet Dockpit solche Container gar nicht (`start_check_unavailable`). Ein Neustart über Dockpit ist nur bei einer Stopp-Wartezeit bis 10 s möglich; bei längerer Wartezeit den Container stoppen und danach starten.

**Restrisiken:**

- Starts durch dockerd selbst (Restart-Policy beim Booten oder nach einem Daemon-Neustart) und `docker start` auf der Konsole umgehen die Prüfung.
- Beendet sich ein Container sofort nach dem Start, kann Dockpit die Mounts nicht prüfen (Meldung „ungeprüft“, Audit mit Warnstufe). Hat er eine Restart-Policy (`always`, `unless-stopped`, `on-failure`), startet Docker ihn danach selbst ohne Prüfung weiter neu. Prüfe solche Container und ihre Logs.

### Container entfernen

Dockpit entfernt nur **gestoppte** Einzelcontainer (`exited`, `created`, `dead`), nach Vorschau und Eingabe des Namens. Laufende, pausierte oder neu startende Container stoppst du vorher selbst; Dockpit stoppt nie automatisch und nutzt kein `force`. Entfernt werden nur der Container und seine Konfiguration samt Dateien in der Container-Schicht. **Volumes, Daten in Host-Ordnern (Bind-Quellen), Images und Netzwerke bleiben erhalten** (Docker-Aufruf fest mit `v=false`, wie `docker rm` ohne `-v`).

- **Achtung, anonyme Volumes:** Sie bleiben stehen, gehören danach aber zu keinem Container mehr. `docker volume prune` und `docker system prune --volumes` löschen solche unbenutzten Volumes **und damit ihre Daten**. Prüfe vor einem Prune, was betroffen ist:

  ```bash
  sudo docker volume ls -f dangling=true
  ```

- **Compose und Swarm:** Container mit dem Label `com.docker.compose.project` (auch Reste von `docker compose run`) oder mit Swarm-Labels entfernt Dockpit nicht (`remove_refused`). `docker compose up` bzw. Swarm würden sie sonst neu anlegen. Entferne sie über den Stack bzw. auf der Konsole mit `docker compose down`/`rm`.
- **Nicht geprüft:** Abhängigkeiten über `--volumes-from` und alte Links ermittelt Dockpit nicht. Container mit `--network container:<name>` nennt die Vorschau als Warnung; sie starten nach dem Entfernen nicht mehr.
- **Sicherungen:** Eine Dockpit-Sicherung (`<name>-dockpit-bak-<8 Zeichen>`) lässt sich so von Hand entfernen; der Helper streicht sie danach aus seiner Sicherungsliste. Entfernst du den Ersatzcontainer einer Sicherung, bleibt die Sicherung dauerhaft stehen.
- **Voraussetzungen:** Docker-API 1.44 wie beim Bearbeiten (`remove_unsupported` auf Debian 12 mit `docker.io`). Ist die Container-Policy ungültig oder das Zustandsverzeichnis unbrauchbar, ist auch das Entfernen aus (`remove_unavailable`). Läuft gerade eine Bearbeitung, ein Anlegen, ein Aufräumlauf oder ein geprüfter Start, meldet Dockpit `busy`.
- **Audit:** Der Helper schreibt `helper_docker_remove_preview`, `helper_docker_remove_start` (unmittelbar vor dem Docker-Aufruf) und `helper_docker_remove`, `dockpitd` schreibt `docker_remove_preview` und `docker_remove`. Steht im Audit ein `remove_start` ohne folgendes `remove`, wurde der Helper während des Aufrufs beendet; den tatsächlichen Zustand zeigt `sudo docker ps -a`.

  ```bash
  sudo grep docker_remove /var/log/dockpit/audit.log
  journalctl -u dockpit-helper | grep helper_docker_remove
  ```

Keine Paketänderung: Unit, Policy-Schlüssel und Rechte des Helpers bleiben unverändert.

## Container-Bearbeitung: Störungen beheben

Diese Anleitung gilt für die Container-Bearbeitung und das Anlegen von Containern. Der Helper legt seinen Zustand unter `/var/lib/dockpit-helper` ab (Flag `-state-dir`). Das Journal laufender Bearbeitungen liegt in `/var/lib/dockpit-helper/edit-journal/<container-id>.json`, das von Anlege-Jobs in `…/edit-journal/create-<jobId>.json`. Alle Schritte brauchen root auf dem Server.

### (a) Ersetzen und Rückgängigmachen sind fehlgeschlagen (`rollback_failed`)

Die Oberfläche und das Audit-Log melden `rollback_failed`. Der Helper hat dann bewusst nichts weiter verändert. Die betroffenen Container bleiben gesperrt, und weitere Bearbeitungen werden abgewiesen. Der Helper versucht es automatisch nach 6 Stunden oder beim nächsten Neustart erneut. Wer nicht warten will, räumt von Hand auf:

1. IDs aus dem Audit-Log holen: Der Eintrag `apply_end` mit `rollback_failed` enthält im Helper-Log die alte ID (`container=`), die neue ID (`new_id=`), den Namen (`name=`), die Job-ID (`job=`) und den fehlgeschlagenen Schritt (`rollback_step:<schritt>`).
   ```bash
   sudo grep rollback_failed /var/log/dockpit/audit.log
   sudo docker ps -a --no-trunc --filter "label=io.dockpit.edit.job=<jobId>"
   sudo docker ps -a --no-trunc --filter "name=<name>"
   ```
2. Entscheiden, welcher Container bleiben soll, und ihn in Ordnung bringen:
   - **Alter Container bleibt:** den neuen Container stoppen und entfernen (`docker rm <newId>`, ohne `-v`). Die Sicherung trägt den Namen `<name>-dockpit-bak-<8 Zeichen>`. Sie zurückbenennen (`docker rename <alte-id> <name>`), die Neustartrichtlinie wiederherstellen (`docker update --restart <richtlinie> <alte-id>`) und bei Bedarf starten.
   - **Neuer Container bleibt:** prüfen, dass er läuft und den Originalnamen trägt. Die Sicherung danach entfernen (`docker rm <alte-id>`, ohne `-v`) oder unter einem eigenen Namen behalten. Eine von Hand behaltene Sicherung räumt Dockpit nicht auf.
   - Nie `docker rm -v` verwenden, sonst gehen anonyme Volumes verloren.
3. Erst wenn genau ein Container mit dem Originalnamen übrig ist, das Journal löschen und den Helper neu starten:
   ```bash
   sudo rm /var/lib/dockpit-helper/edit-journal/<alte-id>.json
   sudo systemctl restart dockpit-helper
   ```

### (b) Alle Bearbeitungen melden „busy“ (blockiertes Journalverzeichnis)

Liegt in `/var/lib/dockpit-helper/edit-journal/` eine Datei, die der Helper nicht lesen kann oder nicht kennt, sperrt er aus Vorsicht **alle** Bearbeitungen (`busy`). Gültig sind nur Dateien mit dem Namen `<64 Hex-Zeichen>.json`, `create-<jobId>.json`, `update-<jobId>.json` oder `stack-<jobId>.json`, die der Helper selbst geschrieben hat und deren Inhalt zum Namen passt. Die Ursache steht im Log des Helpers.

```bash
journalctl -u dockpit-helper | grep -i journal
sudo ls -la /var/lib/dockpit-helper/edit-journal/
```

Die Datei prüfen. Gehört sie zu einem Container, für den eine Bearbeitung offen ist, zuerst wie in (a) vorgehen. Andernfalls die Datei entfernen (oder zur Analyse an einen anderen Ort verschieben) und den Helper neu starten: `sudo systemctl restart dockpit-helper`.

Seit dem Anlegen von Containern gibt es zusätzlich `create-<jobId>.json` (siehe (d)). Ein kaputtes Journal sperrt außerdem Start, Stopp und Neustart **aller** Container mit dem Label `io.dockpit.edit.job` (Antwort `409` „edit in progress“). Meldet ein solcher Container `409`, obwohl kein Vorgang läuft, ist meist das Journal die Ursache.

### (d) Anlegen ist fehlgeschlagen (`rollback_failed`) oder Downgrade

Ein Anlege-Job schreibt `/var/lib/dockpit-helper/edit-journal/create-<jobId>.json`. Scheitert das Entfernen des neuen Containers (`rollback_failed`, Meldung „Entfernen fehlgeschlagen. Prüfe den Container. Der Vorgang bleibt gesperrt.“), oder sieht ein älterer Helper ohne Anlege-Funktion diese Datei nach einem Downgrade, bleiben alle Bearbeitungen `busy`. Abhilfe von Hand:

```bash
sudo docker ps -a --no-trunc --filter "label=io.dockpit.edit.job=<jobId>"
```

1. Die Treffer prüfen: Name, Image und Zustand müssen zum abgebrochenen Anlegen passen (Audit-Log, `job=<jobId>`).
2. Den Container bei Bedarf entfernen: `sudo docker rm <id>` (ohne `-v`).
3. Die Journal-Datei löschen und den Helper neu starten:
   ```bash
   sudo rm /var/lib/dockpit-helper/edit-journal/create-<jobId>.json
   sudo systemctl restart dockpit-helper
   ```

**Kein automatisches Entfernen bei fremdem Label:** Findet die Recovery einen Container mit der gemerkten ID, der aber ein anderes Job-Label trägt (oder mehrere Label-Treffer), entfernt sie nichts und meldet `rollback_failed`. Der Container bleibt stehen. Prüfe ihn und gehe wie oben vor.

**„Nach dem Anlegen starten“ aus:** Dockpit prüft Bind-Mounts beim Anlegen und seit Phase B erneut bei jedem Start oder Neustart über die Oberfläche ([Geprüfter Start](#geprüfter-start)). Die Vorschau weist mit `binds_unverified_until_start` darauf hin. Offen bleibt der Fall, dass dockerd den Container selbst startet (Restart-Policy beim Daemon-Start); ob das auch für nie gestartete Container gilt, wird noch auf der VM geprüft.

### (c) „Bearbeiten“ ist deaktiviert (`edit_unsupported`)

Ist das Zustandsverzeichnis unbrauchbar, schaltet der Helper die Bearbeitung ab und schreibt den Grund ins Error-Log (`journalctl -u dockpit-helper -p err`). Dann prüfen:

- Die Helper-Unit enthält `StateDirectory=dockpit-helper` und `StateDirectoryMode=0700` (`systemctl cat dockpit-helper`). Ältere Pakete benötigen dafür ein Upgrade.
- Das Verzeichnis gehört root und hat die Rechte `0700`: `sudo stat -c '%U:%G %a' /var/lib/dockpit-helper /var/lib/dockpit-helper/edit-journal` muss `root:root 700` ergeben.
- Nach einer Korrektur den Helper neu starten: `sudo systemctl restart dockpit-helper`.

`edit_unsupported` hat auch andere Ursachen, etwa eine Docker-API älter als 1.44 (Debian 12 mit `docker.io` 20.10). Den genauen Grund nennt das Helper-Log.

## Compose-Stacks

Zum Bereitstellen von Stacks benötigt der Docker-Daemon die Engine-API 1.44
oder höher. Debian 12 mit `docker.io` 20.10 (API 1.41) meldet dafür
`stack_unsupported`. Für die Abnahme sind Debian 13 mit `docker.io` 26.1
und Debian 12 mit Docker CE 29.x vorgesehen.

Unter **Stacks** legst du einen Entwurf an, speicherst das Compose-YAML,
prüfst die Vorschau und bestätigst die Bereitstellung. Die Anwendung
unterstützt die in der [Stack-Spezifikation](specs/stack-apply.md#4-compose-teilmenge-b)
beschriebene Compose-Teilmenge. Änderungen desselben Projekts über die
Compose-CLI können in der Stack-Liste als Abweichung erscheinen (`drift`).

Vorhandene Compose-Projekte erscheinen unter **Nicht von Dockpit verwaltet**.
Wähle beim Projekt **Importieren** und lade das dazugehörige Compose-YAML
hoch. Der Import braucht Verwaltungszugriff und lässt die laufenden
Container beim Übernehmen in Betrieb. Öffne anschließend den Stack im
Editor. Vor dem Bereitstellen zeigt die Vorschau, welche Dienste ersetzt
werden und welche Ressourcen weiterverwendet werden.
YAML-Anker, Verweise und Merge-Schlüssel werden unterstützt.
Beim Import eines laufenden Compose-Projekts übernimmt Dockpit die wirksamen
Umgebungswerte und Host-Mounts der vorhandenen Dienste aus Docker Inspect.
Dienste ohne laufenden Container löst der Helper über den Projektordner auf
(siehe [Import mit `env_file`](#import-mit-env_file-und-secretroots)).
Dafür ist keine zusätzliche Dateiauswahl nötig. Der Entwurf enthält danach
die aufgelösten Werte und wird wie ein vertraulicher Stack-Entwurf behandelt.
Für einen neuen Stack ohne laufende Dienste erlaubt **Compose-Datei vorbereiten**
die Eingabe des absoluten Server-Projektordners und das gezielte Hochladen von
`env_file`-Dateien. Explizite Werte unter `environment` haben Vorrang.

Dienste mit `profiles` werden bei der Bereitstellung über die Profilauswahl
aktiviert. Wähle beispielsweise `migration`, prüfe die Vorschau und bestätige
die Bereitstellung. Das Speichern und Vorbereiten startet keine Container.
`include` und Variablenersetzung benötigen weiterhin eine angepasste Datei.

Der Import erwartet höchstens einen bestehenden Container pro Dienst
und prüft, ob die Ressourcen des Projekts zur Datei passen. Der Import
zeigt bereits den Status der übernommenen Dienste. Verwende für weitere Bereitstellungen des Projekts Dockpit, damit
Docker Compose oder ein anderer Stack-Manager keine Container außerhalb
der Vorschau neu anlegt.

### `env_file` und relative Pfade im Editor

Auch ein neuer Stack aus dem Editor darf `env_file` (Langform mit
`format: raw`) und relative Bind-Pfade nutzen:

1. Gib den Ordner mit den Env-Dateien unter **Stacks → Secrets-Ordner** frei
   (oder per `secretRoots` in der Policy).
2. Trage beim Stack den **Projektordner** ein, an dem relative Pfade hängen.
3. Vorschau prüfen und bereitstellen.

**Wer liest was:** Eine Oberflächen-Freigabe gilt nur für den Admin, der sie
angelegt hat. Eine `secretRoots`-Wurzel eines `secretRootOwners`-Benutzers gilt
nur für diesen Benutzer (beim Import gilt diese Einschränkung nicht). Eine durchgehend root gehörende `secretRoots`-Wurzel
gilt dagegen **für alle Admins**: Jeder kann ihre Env-Dateien über einen Stack
verwenden, auch Dateien darin, die `<benutzer>:<benutzer> 0600` gehören.

Dockpit liest die Dateien bei jeder Vorschau und Bereitstellung neu; eine
geänderte Datei wirkt also beim nächsten Bereitstellen. Die Werte stehen nicht
im Entwurf, aber wie bei `docker compose` in der Konfiguration der Container
(sichtbar für root, die Gruppe `docker` und Admins mit Verwaltungszugriff).
### Fehlende Bind-Ordner und externe Netzwerke

Beim Bereitstellen (nicht beim Update) legt Dockpit an, was fehlt:

- **Externe Netzwerke** aus dem YAML als `bridge`-Netzwerk mit Subnetz aus
  Dockers Pool. Ausnahmen (bestimmte Namen) stehen in [API.md](API.md).
- **Ordner für beschreibbare Binds** unter `/home/<dein Konto>`, als dein
  Konto und mit Modus `0700`. Dafür startet der Helper die transiente Unit
  `dockpit-stackdir.service`; der Host braucht systemd und den System-D-Bus.
  Die Regeln stehen in [API.md](API.md) unter „Fehlende Bind-Ordner“. Alles
  andere legst du weiterhin selbst an.

Läuft ein Dienst unter einer anderen UID, gehört der neue Ordner trotzdem dir.
Die Vorschau der API nennt den `chown`-Befehl nur, wo er sicher möglich ist
(numerische, nicht gesperrte UID, ein Benutzer je Ordner, kein beschreibbarer
Bind darüber, keine weitere Bind-Quelle darunter). Sonst gibt es keinen Befehl
und keinen Hinweis. Die Oberfläche zeigt neue Ordner und den Befehl noch nicht
an.

**Downgrade:** Stacks mit Projektordner hält eine ältere Version für defekt
(unbekannte Felder in `stack.json`). Entferne vorher den Projektordner und
stelle neu bereit, oder verwirf den Stack. Außerdem darf kein Stack-Job offen
sein (Journal-Versionen 7 und 8, mit neuem externem Netzwerk 9, mit neuen
Ordnern 10, sonst `busy`).

### Import mit `env_file` und `secretRoots`

Der Helper bestimmt den Projektordner aus dem Docker-Label
`com.docker.compose.project.working_dir` der Projekt-Container. Die
Oberfläche fragt ihn nicht ab. Relative Bind-Quellen setzt der Helper an
diesen Ordner an und prüft sie danach wie absolute Quellen gegen die Policy.

`env_file` liest der Helper beim Import nur für Dienste ohne laufenden
Container. Unterstützt ist nur die Langform mit `format: raw`, mit relativem
oder absolutem Pfad:

```yaml
env_file:
  - path: ./app.env
    format: raw
```

Die Kurzform `env_file: .env` meldet `invalid_value`. Ein absoluter Pfad muss
sauber geschrieben sein (ohne `..`, `.`, doppelte oder abschließende
Schrägstriche), sonst meldet der Import `invalid_value`. Liegt das Ziel weder
im Projektordner noch unter einer freigegebenen Wurzel (Secrets-Ordner der
Oberfläche oder `secretRoots`), meldet er `env_file_outside_project`; die
Wurzel selbst zählt nicht als Ziel. Die gelesenen Werte stehen danach fest im Entwurf. Spätere Änderungen an der
Datei auf dem Server übernimmt Dockpit nicht.

**Env-Dateien außerhalb des Projektordners:** Liegen Geheimnisse in einem
eigenen Ordner, den das YAML über `../` oder einen absoluten Pfad erreicht, gib diesen Ordner in
`/etc/dockpit/container-policy.json` frei:

```json
"secretRoots": ["/srv/compose/secrets"]
```

- Höchstens 8 Einträge. Jeder Eintrag ist ein absoluter Pfad ohne `..` und
  ohne abschließenden Schrägstrich, mindestens zwei Ebenen tief. Ungültig
  sind `/mnt`, `/srv`, `/media`, `/home`, `/home/<benutzer>` und Pfade mit
  Punkt-Segmenten unter `/home` (z. B. `/home/<benutzer>/.secrets`). Einträge
  dürfen nicht ineinander liegen und nicht unter Pfaden, die die Bind-Policy
  fest sperrt, sowie nicht unter `/var/lib` oder `/var/local/emhttp`.
- Der Ordner **und alle übergeordneten Verzeichnisse bis `/`** müssen root
  gehören (Ausnahme siehe `secretRootOwners` unten) und dürfen für Gruppe
  und andere nicht beschreibbar sein (`0755` oder `0700`). Ein Sticky-Bit
  (wie bei `/tmp`) gilt nicht als Ausnahme, und auch ACLs dürfen kein
  Schreibrecht geben. Der Helper prüft das beim Start und bei jedem Lesen
  erneut, auch für jedes Unterverzeichnis bis zur Datei:

  ```bash
  sudo chown root:root /srv/compose/secrets
  sudo chmod 0755 /srv/compose/secrets   # oder 0700
  namei -l /srv/compose/secrets          # Eigentümer und Rechte aller Ebenen
  getfacl -p /srv/compose/secrets        # keine Schreibrechte über ACLs
  ```

- Der Helper liest die Policy nur beim Start. Ungeeignete Einträge verwirft
  er und meldet `secret root dropped` im Log:

  ```bash
  sudo systemctl restart dockpit-helper
  journalctl -u dockpit-helper | grep 'secret root dropped'
  ```

- Liegt ein Projektordner selbst in einer `secretRoot`, kann der Import auch
  Dateien aus den Nachbarordnern lesen. Lege Projektordner deshalb nicht in
  eine `secretRoot`.

**Secrets im eigenen Home (`secretRootOwners`):** Soll die Wurzel unter deinem Home liegen und dir gehören, nenne
deinen Benutzer zusätzlich in `secretRootOwners`:

```json
{ "secretRoots": ["/home/<admin>/compose/secrets"], "secretRootOwners": ["<admin>"] }
```

- Höchstens 4 Benutzernamen (Kleinbuchstaben, Ziffern, `_` und `-`, bis 32
  Zeichen), keine Duplikate, nicht `nobody` oder `dockpit`.
- **Nur Admins:** Der Benutzer muss Mitglied einer Verwaltungsgruppe des
  Helpers sein (`--elevate-groups`, Standard `sudo,wheel`, dieselbe Prüfung
  wie für den Verwaltungszugriff). Die UID muss zwischen 1000 und 65533
  liegen, das Home muss `/home/<name>` sein. Sonst verwirft der Helper den
  Benutzer beim Start und meldet `secret root owner dropped` mit Grund im
  Journal, bei fehlender Gruppe `not an admin group member`.
- `/` und `/home` müssen weiter root gehören. Ab `/home/<name>` dürfen
  Verzeichnisse root oder dem Benutzer gehören, aber nur unter dessen eigenem
  Home. Gruppe und andere dürfen nicht schreiben.
- **Durchgehende Owner-Kette:** Ab dem ersten Ordner, der dir gehört, müssen
  alle tieferen Ordner und die Env-Dateien in der Wurzel ebenfalls dir
  gehören. Root-eigene Ordner oder Dateien darunter lehnt der Helper ab, etwa
  Bind-Verzeichnisse, die Docker als root angelegt hat. Korrigiere sie mit
  `sudo chown -R <admin>:<admin> /home/<admin>/compose/secrets`.
- Die Env-Dateien gehören dir, etwa `<admin>:<admin> 0600`. Nimm `0600` oder
  strenger. Sie dürfen für Gruppe und andere nicht beschreibbar sein und
  keine Hardlinks haben.
- **Pflicht:** `fs.protected_hardlinks=1` (Standard auf Debian und Ubuntu). Der Helper prüft das beim Start. Ist der
  Wert nicht `1`, verwirft er alle Owner und meldet `secret root owner dropped`. Nach dem Korrigieren den Helper neu starten.
- **Ubuntu:** Neue Homes haben dort oft `0775`. Solche Wurzeln verwirft der
  Helper. Setze das Home auf `0755` oder `0700`.
- Bei jedem Lesen schlägt der Helper den Benutzer erneut nach und prüft die
  Verwaltungsgruppe. Ist das Konto gelöscht, hat sich UID oder Home geändert,
  fehlt die Gruppe oder schlägt der Lookup fehl, lehnt er die Datei ab und
  warnt mit `secret root owner rejected`. Ein Gruppenentzug wirkt also sofort.
  Neue Owner und beim Start verworfene Owner (auch nach nachträglich
  vergebener Gruppe) wirken erst nach einem Neustart des Helpers.
- Ohne `secretRootOwners` müssen alle Verzeichnisse root gehören.

Prüfen:

```bash
id <admin>                                  # Mitglied von sudo oder wheel?
sysctl fs.protected_hardlinks            # erwartet: 1
namei -l /home/<admin>/compose/secrets      # Eigentümer und Rechte aller Ebenen
ls -l /home/<admin>/compose/secrets         # alle Dateien <admin>, 0600, Linkzahl 1
getfacl -p /home/<admin>/compose/secrets    # keine Schreibrechte über ACLs
sudo systemctl restart dockpit-helper
journalctl -u dockpit-helper | grep -i "secret root"   # keine "dropped"- oder "rejected"-Meldung erwartet
```

Restrisiko: Ein Prozess, der unter deinem Benutzer läuft, kann Dateien in
der Wurzel ändern und so Werte in einen späteren Import einschleusen. Gib
deshalb nur deinen eigenen Admin-Benutzer frei.

**Was der Helper liest:** nur reguläre Dateien ohne Symlink und ohne
Hardlink, höchstens 64 KiB je Datei, gültiges UTF-8 ohne NUL, höchstens 32
Dateien und 256 KiB je Import. Pfade und Inhalte erscheinen nicht im Log
oder Audit. Das Audit `stack_import` nennt nur die relativen Dateinamen
(`env_files`, ohne Dateien aus Oberflächen-Freigaben), die Anzahl der aus
einer `secretRoot` oder Oberflächen-Freigabe gelesenen Dateien
(`env_files_secret`, ohne Pfad) und die Anzahl verworfener und abgelehnter
Dateien (`env_files_dropped`, `env_files_rejected`). Bei Oberflächen-Freigaben
kommen `env_files_ui` (Anzahl) und `env_folder_ids` (Ordner-`id`) hinzu.

**Grenzen:**

- Die Helper-Unit blendet `/home` schreibgeschützt ein (`ProtectHome=tmpfs`
  mit `BindReadOnlyPaths=-/home`), Projekte unter `/home` sind also lesbar.
  Verdeckt sind `/tmp` (`PrivateTmp`), `/root` und `/run/user`. Projekte
  dort sieht der Helper nicht, der Import meldet `required_missing`. Lege
  Compose-Projekte z. B. unter `/srv` oder `/opt` ab.
- **Unraid:** Ordner unter `/mnt/user` gehören `nobody:users` mit `0777`.
  Eine `secretRoot` dort besteht die Eigentümerprüfung nicht, der Helper
  verwirft sie beim Start. Das ist eine
  Sicherheitsregel. Lege freigegebene Secrets-Ordner außerhalb der
  Benutzerfreigaben an.
- Empfohlen: `fs.protected_hardlinks=1` (auf Debian Standard). So können
  Benutzer keine Hardlinks auf fremde Dateien in einen Projektordner legen:

  ```bash
  sysctl fs.protected_hardlinks   # erwartet: 1
  ```

### Stack entfernen

**Stack entfernen** stoppt und löscht die Container des Stacks und seine
Netzwerke. Volumes bleiben. Nur wenn du „Volumes dieses Stacks löschen“
ankreuzt, werden eigene oder übernommene lokale Volumes samt ihren Daten
gelöscht; externe, fremd genutzte und veränderte bleiben auch dann. Netzwerke,
die ein anderer Stack als `external` nennt, bleiben ebenfalls. Bind-Verzeichnisse und Images rührt Dockpit nie an. Die
Vorschau nennt jedes Objekt, bestätigt wird mit dem Stack-Namen. Der Entwurf
bleibt erhalten; verwerfen kannst du ihn danach gesondert.

Bricht das Entfernen ab (Fehler oder Neustart des Helpers), bleibt ein Rest.
Der Helper löscht nach einem Neustart nichts von selbst weiter. Öffne die
Vorschau erneut, sie plant nur den Rest.

**Vor einem Downgrade** prüfen:

- Kein Entfernen darf offen sein. Ein älterer Helper kann das Journal
  (`stack-<jobId>.json`, Version 6) nicht lesen und meldet `busy`. Lass den Job
  mit der aktuellen Version zu Ende laufen (Helper neu starten).
- Stacks mit `lastOutcome` `removed` oder `remove_partial` in `stack.json` hält
  eine ältere Version für defekt (`stack_storage_invalid`). Stelle sie vorher
  neu bereit oder verwirf sie.
- Dasselbe gilt für **übernommene** Stacks, deren Container entfernt wurden,
  solange noch übernommene Netzwerke oder Volumes eingetragen sind. Neu
  bereitstellen reicht hier nicht: Entferne den Stack und verwirf ihn.

Der Helper speichert Entwürfe und den zuletzt bereitgestellten Stand unter
`/var/lib/dockpit-helper/stacks/`. `apt remove dockpit` erhält die Stack-Daten
für eine erneute Installation. `apt purge dockpit` löscht das gesamte
Helper-Zustandsverzeichnis samt Stack-Daten. Sichere benötigte Entwürfe und
bereitgestellte YAML-Dateien vor einem Purge. Der gesperrte Systembenutzer
`dockpit` bleibt erhalten (siehe „Deinstallieren“ oben).

Die [VM-Abnahme ST-T-40–49](specs/stack-apply.md#223-integration-wegwerf-vms-debian-13-mit-dockerio-261-und-debian-12-mit-docker-ce-29x-nicht-auf-dem-entwicklerrechner)
für Compose-CLI, Rollback, Recovery, Netzwerk, Health, Kompatibilität und
Paketlebenszyklus steht aus.

### Secrets-Ordner aus der Oberfläche: `allowUiSecretRoots`

Zusätzlich zu `secretRoots` kann ein Admin Ordner im eigenen Home für den Import von `env_file`-Dateien freigeben, ohne die Policy zu ändern und ohne den Helper neu zu starten. Eine solche Freigabe gilt nur für diesen Admin, beim Import und im Editor. Der Schalter dafür steht in `/etc/dockpit/container-policy.json`, die ausgelieferte Policy enthält:

```json
"allowUiSecretRoots": true
```

Unter **Stacks** gibt es dafür den Bereich „Secrets-Ordner“ (nur mit Verwaltungszugriff): prüfen, freigeben, fehlende Ordner anlegen, Rechte korrigieren und Freigaben widerrufen. Details: [Spezifikation](specs/stack-folders.md).

> **Debian 12 (systemd 252):** Anlegen und Korrigieren sind aktiv, aber **ungeprüft**. Getestet wurde nur Debian 13.

> **System-D-Bus:** Anlegen und Korrigieren brauchen ihn. Das Paket empfiehlt ihn nur (`Recommends`). Bei `apt install --no-install-recommends` oder `dpkg -i` fehlt er gegebenenfalls, dann: `sudo apt install dbus` (danach die Seite neu laden; fehlen die Optionen weiterhin, `sudo systemctl restart dockpit-helper`). Ohne D-Bus bleiben Prüfen und Freigeben nutzbar, Anlegen und Korrigieren nicht.

#### Prüfen und freigeben

1. Den Ordner relativ zum eigenen Home angeben, etwa `compose/secrets`: 1 bis 8 Ordnernamen, keiner beginnt mit Punkt oder Bindestrich. Das Home selbst lässt sich nicht freigeben.
2. **Prüfen** liest keine Dateiinhalte und ändert nichts. Die Befunde nennen, was die Freigabe verhindert. Zu manchen gibt es Befehle zum Kopieren; Dockpit führt sie nie aus. Prüfe jeden vor dem Ausführen, besonders solche mit `sudo`.
3. **Freigeben** und den Pfad zur Bestätigung eingeben. Höchstens 4 Freigaben je Admin, 16 insgesamt.

Die Freigabe wirkt ab dem nächsten Import bzw. der nächsten Vorschau, nur für die eigenen und nur für die Langform mit `format: raw` (siehe [Import mit `env_file`](#import-mit-env_file-und-secretroots)). Voraussetzungen am Konto: Mitglied von `sudo` oder `wheel`, UID 1000 bis 65533, Home `/home/<name>`, `fs.protected_hardlinks=1`.

#### Anlegen und Rechte korrigieren

Beides läuft beim Freigeben in einer kurzlebigen Unit (`dockpit-folder.service`) mit den Rechten des Admins, nie als root. Die Vorschau zeigt jede Änderung alt → neu.

- **Fehlende Ordner anlegen:** neue Ordner erhalten `0700`.
- **Nur unsichere Schreibrechte entfernen** (`minimal`, Vorgabe): entfernt das Schreibrecht für Gruppe und andere im Home, in den Zwischenordnern, im Ordner und darin. Leserechte bleiben; die Oberfläche warnt, wenn andere Benutzer etwas lesen können.
- **Zugriff für Gruppe und andere im Ordner ganz entfernen** (`strict`): entfernt im Ordner und darin alle Rechte für Gruppe und andere; darüber nur die Schreibrechte. **Container, die mit einer anderen UID laufen, können die Dateien danach nicht mehr lesen.**

Nie geändert werden Eigentümer (auch nicht bei root-eigenen Ordnern), ACLs, Symlinks, Hardlinks und Objekte mit setuid, setgid oder Sticky. Rechte werden nur entzogen. Die Ergebnisansicht zeigt Befehle zum Zurücknehmen. Ein schon freigegebener Ordner lässt sich durch erneutes Prüfen und Freigeben desselben Pfads korrigieren.

Die Optionen fehlen auch auf Systemen ohne systemd, bei ungewöhnlichen Pfaden in `--socket` oder `--docker-socket` und bei einer abgelehnten Journal-Datei (`journalctl -u dockpit-helper | grep store_rejected`).

#### Widerrufen

**Freigabe entfernen** wirkt ab dem nächsten Import, ohne Neustart. Jeder Admin mit Verwaltungszugriff kann jede Freigabe aus der Oberfläche entfernen. Ordner, Dateien und Rechte bleiben unverändert.

#### Unterbrochene Läufe

Scheitert ein Lauf und lässt sich der alte Zustand nicht sicher herstellen, oder wird der Helper während eines Laufs beendet (dann gibt es keinen automatischen Rückbau), zeigt die Oberfläche „Ordner prüfen“ oder eine unterbrochene Änderung mit Rücksetzbefehlen. Prüfe den Ordner und jeden Befehl, stelle die Rechte her und gib **denselben Ordner erneut frei**. Erst das entfernt den Eintrag; es gibt kein Verwerfen. Jeder Admin sieht nur seine eigenen Einträge, höchstens 4 je UID.

**Nur wenn sich der Pfad nicht mehr freigeben lässt** (dauerhaft blockiert, Konto gelöscht), entfernt root **genau diesen einen Eintrag** von Hand. Nie die ganze Datei löschen: Sie enthält auch die Rechte-Stände anderer Admins.

Der Stopp des Helpers stoppt auch `dockpitd`; die Oberfläche ist bis zum letzten Schritt nicht erreichbar.

```bash
sudo systemctl stop dockpit-helper
systemctl is-active dockpit-folder.service       # erwartet: inactive; sonst warten
sudo ls /var/lib/dockpit-helper/secret-folder-pending.json   # erwartet: „No such file or directory“
```

**Nur wenn die Pending-Datei existiert**, lässt du den Helper sie zuerst in die Liste übernehmen:

```bash
sudo systemctl start dockpit-helper
sleep 10
sudo ls /var/lib/dockpit-helper/secret-folder-pending.json   # erwartet: „No such file or directory“
sudo systemctl stop dockpit-helper
```

Ist die Datei danach noch da, brich hier ab, starte mit `sudo systemctl start dockpit-helper dockpitd` und prüfe `journalctl -u dockpit-helper -b`.

Liste sichern und anzeigen:

```bash
F=/var/lib/dockpit-helper/secret-folder-interrupted.json
sudo cp -a "$F" "$F.bak"
sudo python3 -I -c 'import json,sys
for i, r in enumerate(json.load(open(sys.argv[1]))["records"]):
    print(i, r["user"], r["uid"], r["path"])' "$F"
```

Die Nummer des betroffenen Eintrags notieren und in `NUMMER` einsetzen:

```bash
sudo python3 -I -c 'import json,os,sys,tempfile
p = sys.argv[1]
with open(p) as f:
    d = json.load(f)
del d["records"][int(sys.argv[2])]
fd, t = tempfile.mkstemp(prefix=".edit.", dir=os.path.dirname(p))
with os.fdopen(fd, "w") as f:
    json.dump(d, f, separators=(",", ":"))
    f.flush()
    os.fsync(f.fileno())
os.replace(t, p)
os.fsync(os.open(os.path.dirname(p), os.O_RDONLY))' "$F" NUMMER
sudo stat -c '%U:%G %a' "$F"                     # erwartet: root:root 600
sudo systemctl start dockpit-helper dockpitd
sleep 5
systemctl is-active dockpit-helper dockpitd      # erwartet: zweimal active
journalctl -u dockpit-helper --since "-1 min" | grep store_rejected   # erwartet: keine Zeile
```

Meldet der Helper `store_rejected`, stelle die Sicherung wieder her (`sudo cp -a "$F.bak" "$F"`) und führe `sudo systemctl restart dockpit-helper` aus. Die Sicherung enthält die alten Rechte-Stände, auch die des entfernten Eintrags; lösche sie erst, wenn du sie nicht mehr brauchst. Fehlt `python3`: `sudo apt install python3`.

#### Upgrade, Abschalten, Downgrade

- **Upgrade schaltet ein:** Hast du `container-policy.json` nie geändert, ersetzt dpkg sie beim Upgrade still durch die neue Fassung, und die Funktion ist danach an.
- **Upgrade mit geänderter Policy:** Behält dpkg deine Fassung (auch mit `--force-confold`), fehlt der Schlüssel und die Funktion bleibt aus. `postinst` weist darauf hin und ändert nichts. Zum Einschalten trägst du `"allowUiSecretRoots": true` selbst ein und startest den Helper neu.
- **Fehlender Schlüssel oder `false` = aus:** Gespeicherte Freigaben wirken dann nicht.
- **Abschalten:** `"allowUiSecretRoots": false` setzen und den Helper neu starten. Die Policy wird nur beim Start gelesen, ohne Neustart ändert sich nichts. Sofort wirkt nur der Widerruf einer einzelnen Freigabe.

  ```bash
  grep -n '"allowUiSecretRoots"' /etc/dockpit/container-policy.json
  sudo systemctl restart dockpit-helper
  ```

- **Vor einem Downgrade:** Entferne die Zeile mit `allowUiSecretRoots` (auf gültiges JSON achten, etwa kein Komma vor `}`). Eine ältere Version kennt den Schlüssel nicht und verwirft die ganze Policy; Container-Bearbeitung, Stacks und „Image laden“ wären dann aus.
- **`apt purge`** löscht mit `/var/lib/dockpit-helper` auch die gespeicherten Freigaben. Ordner und Dateien im Home bleiben.
- **Widerruf und Abschalten holen nichts zurück:** Werte, die schon in Entwürfe oder Container übernommen wurden, bleiben dort. Nach einem Leck musst du die Geheimnisse wechseln.

## Registry-Anmeldungen

Für private Images speichert Dockpit unter **Einstellungen → Registry-Anmeldung** je Registry einen Benutzernamen und ein Token (Verwaltungszugriff nötig). Dockpit benutzt sie beim „Image laden“, Prüfen, Aktualisieren und bei Compose-Stacks. Anmeldungen von der Konsole (`docker login`, `~/.docker/config.json`) liest Dockpit **nicht**; trage sie in Dockpit neu ein.

### Wo das Token liegt, Backup

- Datei `/var/lib/dockpit-helper/registry-auth.json`, `root:root 0600` in einem Ordner mit `0700`. Sie ist **nicht verschlüsselt**: Der Schlüssel läge daneben. Schutz sind nur die Dateirechte; wer root ist, liest das Token.
- **Jedes Backup des Systems oder dieses Ordners enthält das Token im Klartext.** Behandle Backups entsprechend oder nimm die Datei aus.
- Die Oberfläche zeigt das Token nie wieder an. Alle Admins mit Verwaltungszugriff können die Anmeldung **benutzen**.
- Entfernen löscht den Eintrag, überschreibt die alten Daten auf dem Datenträger aber nicht. Widerrufe das Token auch beim Anbieter. `apt remove` behält die Datei, `apt purge` löscht sie.
- Der Helper und die `compose up`-Unit sind auf `LimitCORE=0` gesetzt (ob das Core-Dumps auch bei einem Pipe-`core_pattern` verhindert, ist offen).
- **Compose-Stacks können die Datei lesen lassen:** Die Ordner `/var/lib/dockpit-helper` und `/run/credentials` selbst sind als Quelle gesperrt. Ein Bind eines **übergeordneten** Ordners (`/`, `/var`, `/var/lib`, `/run`) ist dagegen nur eine Warnung; ein solcher Container kann die Token lesen.

### Vertrauen in die Registry

Mit einer Anmeldung vertraust du der Registry vollständig, wie bei `docker login`. Dockpit bestimmt nur die Domain. Die Registry nennt dockerd den **Token-Server (Auth-Realm)**, und dockerd schickt Benutzername und Token dorthin, ohne den Host zu prüfen (Quelltext `distribution`; noch nicht per Netzmitschnitt nachgemessen, auch nicht für einen `http://`-Realm). Auch Weiterleitungen und CDN legt die Registry fest.

Dockpit gibt die Anmeldung nur mit, wenn die Domain der Referenz **genau** passt. Zusätzlich gilt:

- **Mirror:** Hat dockerd `registry-mirrors`, sendet Dockpit für `docker.io` **keine** Anmeldung (ein Mirror würde sie erhalten). Die Liste zeigt das an.
- **Unsichere Registry:** Steht die Domain in `insecure-registries` oder löst sie beim Speichern auf eine Adresse aus `InsecureRegistryCIDRs` auf, speichert Dockpit nichts (`registry_insecure`). Ein späterer DNS-Wechsel wird nicht erkannt.
- Registries mit Port sind nicht nutzbar. Docker Hub heißt `docker.io`. Höchstens 16 Anmeldungen, eine je Registry.

### Welches Token

- **ghcr.io:** laut GitHub-Dokumentation nur ein **classic** Personal Access Token, zum Laden mit dem Recht `read:packages`. Es liest alle Pakete, die das Konto sehen darf: eigenen Token mit Ablaufdatum und nur diesem Recht anlegen.
- **Docker Hub:** ein Zugriffstoken, möglichst nur lesend.
- **Andere Registries:** Token mit Leserecht. Ungeprüft.

Das Token hat 8 bis 2048 druckbare ASCII-Zeichen ohne Leerzeichen.

### Abgelehnte oder abgelaufene Token

- **Beim Speichern** testet Dockpit die Anmeldung. Lehnt die Registry sie ab, wird nichts gespeichert. Ist sie nicht erreichbar, speichert Dockpit und weist darauf hin, dass die Anmeldung ungeprüft ist.
- **Beim Prüfen, Laden und bei Einzelcontainern:** Lehnt die Registry einen Aufruf ab, fragt Dockpit mit derselben Anmeldung nach. Wird sie abgelehnt oder ist das nicht zu klären, **pausiert** Dockpit diese Registry (`registry_auth_failed`), bis du die Anmeldung neu speicherst oder der Helper neu startet. So soll das Konto beim Anbieter nicht gesperrt werden.
- **`docker compose up` pausiert nicht.** Dockpit wertet die Ausgabe von Compose nicht aus. **Ein abgelaufenes oder falsches Token wird bei jedem Bereitstellen und jedem Stack-Update erneut gesendet.** Ersetze oder entferne es bald, sonst kann der Anbieter das Konto sperren. Eine bereits bestehende Pause beachtet Compose: Der Lauf ist dann für diese Registry anonym.

### Compose-Stacks

Für `docker compose up` übergibt der Helper der Unit eine kurzlebige `config.json` mit den Anmeldungen der Registries, die in den Images der gewählten Dienste vorkommen, und löscht sie danach. Die Prüfung nennt benutzte und weggelassene Anmeldungen mit Grund; eine weggelassene lehnt den Lauf nicht ab, er ist für diese Registry anonym. **Ein Stack mit `use_api_socket`** bekommt mit Anmeldung eine Ablehnung (`compose_api_socket_credentials`), weil Compose die Anmeldungen sonst in den Container kopiert. Die Freigabeliste der Policy begrenzt Compose nicht; dort gibt es nur eine Warnung.

Ist die Anmeldedatei unlesbar oder beschädigt, benutzt Dockpit keine Anmeldung, öffentliche Images laufen weiter, und die Datei wird nicht überschrieben. Lösche sie dann als root und trage die Anmeldungen neu ein.

## Image-Updates

Dockpit prüft regelmäßig, ob es in der Registry zum **selben Tag** eines Container-Images einen neuen Digest gibt, und aktualisiert Container auf deinen Klick. Automatisch aktualisiert wird nichts. Neuere Versions-Tags (etwa `1.27` nach `1.26`) sucht Dockpit nicht. Details: [Spezifikation](specs/updates-registry-settings.md).

> **Die Prüfung ist immer an.** Nach der Installation und nach einem Upgrade gehen ohne dein Zutun **Image-Namen samt Tag an die Registries**, auch die Namen selbst gebauter Images (siehe unten). Einen Aus-Schalter in der Oberfläche gibt es nicht. Wer keine Namen senden will, setzt **vor** dem Upgrade `"registries": []` in der Server-Richtlinie; danach bleiben nur wenige Minuten bis zum ersten Lauf.

> **Noch ungeprüft:** Anmeldungen, Prüfung und Aktualisieren sind noch nicht vollständig auf Test-VMs abgenommen. Offen sind unter anderem private Registries gegen echtes Docker, das Verhalten beim Token-Realm, die Fehlerfälle beim Aktualisieren, der klassische Image-Store und Debian 12.

### Was nach außen geht

Abgefragt wird das Image jedes Containers, auch eines gestoppten und eines aus einem fremden Compose-Projekt, **außer**:

- Die Registry ist nicht freigegeben (siehe [Freigegebene Registries](#images-laden-freigegebene-registries)).
- Der Container gehört zu Swarm.
- Das Image ist per Digest (`name@sha256:…`) oder ID festgelegt.
- Das Image ist als lokal erkennbar: Es hat keinen Registry-Digest (`RepoDigests`). Das trifft selbst gebaute Images **nur im klassischen Image-Store**.

**Im [containerd-Image-Store](#containerd-image-store)** (Standard bei Neuinstallationen ab Docker Engine 29) hat auch ein nie veröffentlichtes, selbst gebautes Image `RepoDigests`. Sein Name geht deshalb an die Registry, ohne Domain also an Docker Hub. Gibt es dort ein fremdes Image gleichen Namens, erscheint es als Update; Dockpit warnt dann mit „Herkunft nicht belegt“ (siehe unten).

Hast du für eine Registry eine [Anmeldung](#registry-anmeldungen) gespeichert, laufen die Abfragen mit deinem Token. **Die abgefragten Namen, auch die selbst gebauter Images, sind dann deinem Konto zuordenbar.**

Die Verbindung baut dockerd auf, nicht Dockpit. Die Freigabeliste begrenzt die **Referenz**, nicht jede Verbindung. dockerd kontaktiert zusätzlich:

- die `registry-mirrors` aus `/etc/docker/daemon.json` (nur für Docker Hub). Ein Mirror sieht die Namen und bestimmt mit, welcher Digest zu einem Tag gehört. Du vertraust ihm also wie der Registry.
- den Token-Server (Auth-Realm), den die Registry nennt,
- gegebenenfalls weitere Hosts, etwa ein CDN.

Proxy- und TLS-Einstellungen sind die von dockerd.

**Unsichere Ziele:** Steht die Registry in `insecure-registries`, fragt Dockpit sie nicht an (`registry_insecure`). Für Docker Hub gilt das auch, wenn ein Mirror `http://` verwendet, als unsicher eingetragen ist oder `localhost` bzw. eine IP-Adresse aus `InsecureRegistryCIDRs` ist.

**Grenze dieser Prüfung:** Beim Abfragen löst Dockpit Hostnamen nicht auf. Zeigt der **Name** eines `https`-Mirrors oder einer Registry auf eine Adresse in `InsecureRegistryCIDRs`, spricht dockerd sie **ohne Zertifikatsprüfung** an, und Dockpit erkennt das nicht. `127.0.0.0/8` und `::1` gehören immer zu diesen Netzen. Prüfe, was bei dir gilt, und wohin die Namen auflösen:

```bash
sudo docker info --format '{{json .RegistryConfig}}'   # Mirrors, InsecureRegistryCIDRs, IndexConfigs
getent ahosts <hostname-des-mirrors-oder-der-registry>
```

### Zeitplan, Intervall, Abschalten

- Der erste Lauf startet 2 Minuten nach dem Helper, wenn noch keine Ergebnisse gespeichert sind, sonst nach 10 Minuten. Danach alle 24 Stunden mit bis zu einer Stunde Abweichung.
- Das **Intervall** (6 bis 168 Stunden) stellst du unter **Einstellungen → Updates** ein (mit Verwaltungszugriff). Es liegt in `/var/lib/dockpit-helper/settings.json` und hat Vorrang vor dem Policy-Schlüssel `updateCheck.intervalHours`; ohne beides gelten 24 Stunden.
- **„Jetzt prüfen“** braucht Verwaltungszugriff und geht höchstens einmal in 10 Minuten für alle Admins zusammen.
- Das Speichern einer Anmeldung stößt sofort einen Lauf an.

**Abschalten** lässt sich die Prüfung nur, indem in `/etc/dockpit/container-policy.json` die Registry-Liste **leer** gesetzt wird:

```json
"registries": []
```

```bash
python3 -I -m json.tool /etc/dockpit/container-policy.json >/dev/null && echo ok   # erwartet: ok
sudo systemctl restart dockpit-helper
journalctl -u dockpit-helper -b --since "-1 min" | grep -iE "update check|policy"
# erwartet: "update check off" mit reason "registries_not_set", keine Zeile "policy rejected"
```

Damit ist auch „Image laden“ aus, und gespeicherte Anmeldungen ändern daran nichts. **Compose-Stacks betrifft die leere Liste nicht:** `docker compose` lädt weiter, auch mit gespeicherten Anmeldungen. Schon gesendete Namen lassen sich nicht zurückholen.

Die Gründe in der Zeile `update check off`: `registries_not_set` (keine Registry freigegeben), `unavailable` (Policy abgelehnt oder Zustandsverzeichnis unbrauchbar). **Ein ungültiger Wert oder ein unbekanntes Feld macht die ganze Policy ungültig**, dann sind auch Container-Bearbeitung und „Image laden“ aus.

Die Abfrage braucht Docker-API 1.44 (nicht mit `docker.io` aus Debian 12). Debian 12 mit Docker CE ab Version 25 ist ungeprüft.

### Kontingent der Registry

Jede Prüfung ruft das Manifest ab. Bei Docker Hub **zählt das voraussichtlich wie ein Pull** (nach Docker-Dokumentation und Quelltext, nicht gemessen). Laut Docker sind dort anonym 100 Abrufe je 6 Stunden je IPv4-Adresse bzw. IPv6-/64-Netz möglich, mit Anmeldung (kostenloses Konto) 200. Das anonyme Kontingent teilen sich alle Geräte hinter derselben Adresse mit deinen eigenen Pulls.

Faustregel: je geprüfter Referenz ein Abruf pro Intervall. Bei mehr als etwa 25 Images von Docker Hub und 6 Stunden Intervall hilft eine Anmeldung oder ein längeres Intervall.

Dockpit begrenzt sich selbst:

- ein Lauf zur Zeit, Referenzen nacheinander mit 1 s Pause, höchstens 30 s je Referenz und 256 Referenzen je Lauf,
- ein geplanter Lauf überspringt Referenzen, die kürzlich erst versucht wurden, „Jetzt prüfen“ die der letzten Stunde,
- meldet eine Registry ein Limit, lässt Dockpit sie bis zum nächsten geplanten Lauf aus.

Ein Ergebnis, dessen letzte erfolgreiche Prüfung älter als 7 Tage ist, zeigt Dockpit als Fehler.

### Aktualisieren

Alle Wege brauchen den Verwaltungszugriff. Eine Namenseingabe gibt es beim Aktualisieren nicht. Ohne Warnung genügt ein Klick; Warnungen bestätigst du vorher.

| Was | Weg | Geht etwas schief |
|---|---|---|
| Einzelcontainer | „Aktualisieren“ in der Container-Liste: Image laden, Vorschau, Container ersetzen | Dockpit stellt alten Container und Tag automatisch wieder her |
| Dienst eines Compose-Stacks | „Aktualisieren“ am Dienst: `compose up` für diesen Dienst und die, die an ihm hängen | **kein automatischer Rückweg** |
| Ganzer Compose-Stack | „Aktualisieren“ → „Images aktualisieren“ (bereitgestellter Stand) | **kein automatischer Rückweg** |
| Mehreres zusammen | „Alle aktualisieren“ | je Einheit wie oben |

- **Kein Knopf** für Container fremder Compose-Projekte und Swarm (sie werden nur angezeigt bzw. gar nicht geprüft), für lokal erkannte und per Digest festgelegte Images und für Stacks der früheren Stack-Funktion.
- **Beim Dienst-Update** wählt Dockpit Abhängige mit (`network_mode`, `ipc`, `pid` mit `service:`, `volumes_from`, `depends_on` mit `restart: true`). Verweist ein solcher Dienst per `container:` auf den Stack, bleibt nur das Aktualisieren des ganzen Stacks. Ein gestoppter Dienst bekommt den neuen Container, wird aber nicht gestartet.
- **Keine Sicherung:** Der alte Container wird nach Erfolg gelöscht. Bei Einzelcontainern kannst du ihn im Warnungsdialog behalten (Standard aus). Alte Images bleiben liegen; Dockpit räumt sie nicht auf.
- **Volumes und Bind-Mounts sichert Dockpit nicht.** Ändert das neue Image Daten darin, macht auch ein Zurücksetzen das nicht rückgängig.

#### Dateien im Container gehen verloren

Ein neuer Container beginnt mit dem Stand des Images. Was **im Container selbst** geschrieben wurde (nicht in Volumes oder Bind-Mounts), ist danach weg. Dockpit prüft dafür die Änderungsliste des Containers und warnt mit den betroffenen Pfaden (ausgenommen: Mount-Ziele, `/run`, `/var/run`, `/tmp`). Lässt sich die Liste nicht vollständig lesen oder ist sie zu groß, warnt Dockpit ebenfalls. Manche Images warnen schon kurz nach dem Start, etwa nginx.

Wann Dockpit prüft:

- **Einzelcontainer:** bei jedem Aktualisieren.
- **Compose-Stack**, für alle Container der betroffenen Dienste:
  - beim Aktualisieren und beim Bereitstellen mit **„Immer laden“**,
  - beim **ersten Bereitstellen durch Dockpit**, auch wenn der Stack vorher von der Konsole aus demselben Ordner gestartet wurde.
- **Compose-Stack, später mit „Nur fehlende laden“:** nur für Container, die aus einem **anderen Ordner** stammen (Übernahme), auch wenn die Übernahme schon bestätigt war und `up` scheiterte.

Ein **normales erneutes Bereitstellen** eines schon bereitgestellten Stacks mit „Nur fehlende laden“ warnt **nicht**, auch wenn Compose wegen geänderter Konfiguration Container neu erstellt. Das gilt auch für einen Container, den das erste Bereitstellen unverändert gelassen hat.

#### „Herkunft nicht belegt“

Nur im containerd-Store: Dockpit kennt für das laufende Image keinen Digest, den es selbst geladen oder in der Registry gesehen hat. Das Update könnte ein selbst gebautes Image durch ein fremdes gleichen Namens ersetzen. Prüfe das vor dem Bestätigen. In „Alle aktualisieren“ ist die Einheit abgewählt. Nach einem Upgrade kann die Warnung für schon veraltete Images einmal erscheinen, auch wenn sie aus der Registry stammen.

Die Belege liegen in `/var/lib/dockpit-helper/update-proofs.json` (`root`, `0600`, höchstens 512 Einträge bzw. 128 KiB, die ältesten weichen). Die Zustimmungsliste früherer Versionen (`update-origins.json`) liest Dockpit nicht mehr; du kannst sie löschen.

#### „Alle aktualisieren“

- Zuerst zeigt Dockpit immer die Liste. **Schon beim Vorbereiten lädt es die neuen Images der Einzelcontainer**; verändert wird dabei nichts. Einheiten mit Dateiverlust oder „Herkunft nicht belegt“ sind abgewählt.
- Ausgelassen und mit Grund genannt werden unter anderem: fremde Compose-Projekte, lokale und festgelegte Images, gestoppte Container, Stacks, die eine Übernahme oder Bestätigung eines fremden Entwurfs bräuchten, und Stacks der früheren Stack-Funktion. Höchstens 64 Einheiten je Lauf.
- Die Bestätigung gilt 15 Minuten. Die Einheiten laufen nacheinander, erst Stacks, dann Einzelcontainer. Abhängigkeiten zwischen Stacks errät Dockpit nicht.
- Der Lauf läuft im Helper weiter, auch wenn du den Browser schließt oder der Verwaltungszugriff abläuft. Jeder Admin mit Verwaltungszugriff kann ihn abbrechen; das wirkt zwischen den Einheiten.
- Nach einem Fehler läuft die nächste Einheit. Scheitert die Prüfung nach einem Compose-Lauf, folgt **kein weiterer Stack**. Bei nicht erreichbarem Docker, vollem Speicher oder fehlgeschlagenem Zurücksetzen stoppt der ganze Lauf.
- Ein Neustart des Helpers setzt den Lauf nicht fort.
- Während des Laufs melden andere Änderungen „busy“.

### Audit

Der Helper protokolliert in seinem Journal, `dockpitd` in `/var/log/dockpit/audit.log`. Tokens stehen in keinem von beiden.

```bash
journalctl -u dockpit-helper | grep -E 'helper_docker_update|helper_docker_settings_update|helper_registry_credential'
sudo grep -E 'docker_update|docker_settings_update|registry_credential' /var/log/dockpit/audit.log
```

### containerd-Image-Store

Er ist bei Neuinstallationen ab Docker Engine 29 Standard.

- Auch lokal gebaute Images haben dort `RepoDigests`, ihre Namen gehen an die Registry, und ein Update trägt „Herkunft nicht belegt“ (siehe oben).
- Veröffentlicht eine Registry den Index neu, ohne das Image deiner Plattform zu ändern, meldet die Prüfung ein Update. Ein Aktualisieren würde den Container durch einen inhaltsgleichen ersetzen. Im klassischen Store (overlay2) wäre nichts zu ersetzen.

### Downgrade

Hast du `updateCheck` in der Policy, entferne den Eintrag nur vor einem Downgrade auf eine Version **ohne** Update-Prüfung: Sie kennt den Schlüssel nicht und verwirft die ganze Policy. Ein älterer Helper ignoriert `settings.json`, `registry-auth.json` und `update-proofs.json`; die Token bleiben also auf der Platte, bis du sie entfernst. Versionen mit der früheren Update-Prüfung prüfen nur mit `updateCheck` und erst nach einer Zustimmung je Referenz.

### Handreparatur nach einem Update: Tag zurücksetzen

Dieser Abschnitt gilt für Einzelcontainer und für Stacks der früheren Stack-Funktion, auch wenn „Alle aktualisieren“ das Update gestartet hat. **Compose-Stacks haben keinen automatischen Rückweg** und kein solches Journal. Ein Update verschiebt den Tag auf das neue Image. Scheitert auch das Zurücksetzen (`rollback_failed`), bleibt das Journal unter `/var/lib/dockpit-helper/edit-journal/` liegen, und der Helper versucht es nach 6 Stunden oder beim nächsten Neustart erneut. **Pflichtschritt, bevor du ein Journal löschst:** den Tag prüfen, sonst kann er auf dem neuen Image bleiben.

#### Einzelcontainer (`update-<jobId>.json`)

Den Container wie unter [(a)](#a-ersetzen-und-rückgängigmachen-sind-fehlgeschlagen-rollback_failed) in Ordnung bringen. Dann den Tag prüfen:

```bash
sudo cat /var/lib/dockpit-helper/edit-journal/update-<jobId>.json    # tagRef, tagOldId, tagNewId, tagWriteAttempted
sudo docker image inspect -f '{{.Id}}' <tagRef>
```

Ist `tagWriteAttempted` `true`, bleibt der alte Container, und zeigt der Tag auf `tagNewId` oder fehlt er, dann zurücksetzen:

```bash
sudo docker tag <tagOldId> <tagRef>
```

Erst danach `sudo rm /var/lib/dockpit-helper/edit-journal/update-<jobId>.json` und `sudo systemctl restart dockpit-helper`.

#### Stacks (`stack-<jobId>.json`)

Ein Stack-Journal beschreibt **mehrere** Dienste und Tags. Der Ablauf unter (a) gilt hier nur sinngemäß je Dienst. Dieser Abschnitt gilt nur für `kind` `stack_update` (beim Bereitstellen entsteht dieselbe Datei). Halte vor der Handarbeit den Helper an (`sudo systemctl stop dockpit-helper`), damit der 6-Stunden-Lauf nicht dazwischengeht. Die Weboberfläche kann so lange keine Helper-Aktionen ausführen.

```bash
sudo python3 -I -m json.tool /var/lib/dockpit-helper/edit-journal/stack-<jobId>.json
sudo docker ps -a --no-trunc --filter "label=com.docker.compose.project=<stack>"
```

**Zuerst `phase` oben im Journal prüfen.** Steht dort `committing` oder `committed`, sind die neuen Container geprüft und übernommen. Dann **nichts zurücksetzen** und keine Tags ändern: die Ursache im Log des Helpers beheben (`journalctl -u dockpit-helper`, meist das Stack-Verzeichnis) und den Helper neu starten (`sudo systemctl restart dockpit-helper`). Der Helper holt das Festschreiben nach. Bleibt der Fehler, die neuen Container behalten, das Journal löschen, den Helper neu starten und den Stack in Dockpit prüfen. Die Schritte unten gelten dann nicht.

`services[]` nennt je Dienst `service`, `action`, `phase`, `intent`, `oldId`, `oldName`, `backupName`, `oldWasRunning`, `oldRestartPolicy` und `newId`. **Unberührt bleiben** Dienste mit `action` `unchanged`, mit `phase` `rolled_back` und mit `phase` `prepared` bei leerem `intent` (noch nicht angefasst). Für jeden anderen Dienst mit `replace`:

1. Gibt es den alten Container (`oldId`) noch? Wenn nein, bleibt der neue: nichts entfernen und die Referenz dieses Dienstes unten **nicht** zurücktaggen.
2. Wenn ja: den neuen Container stoppen und entfernen (`docker stop <newId>`, `docker rm <newId>`, nie mit `-v`). Ist `newId` leer, suchst du ihn mit **beiden** Filtern und entfernst nur einen Treffer, der nicht `oldId` ist:
   `sudo docker ps -a --no-trunc --filter "label=io.dockpit.edit.job=<jobId>" --filter "label=com.docker.compose.service=<service>"`
   Ohne Treffer gibt es nichts zu entfernen.
3. Trägt der alte Container `backupName`, ihn zurückbenennen (`docker rename <oldId> <oldName>`). Die Neustartrichtlinie aus `oldRestartPolicy` wiederherstellen (`docker update --restart <Name> <oldId>`; leerer Name heißt `no`, bei `on-failure` mit `MaximumRetryCount` größer 0 `on-failure:<Anzahl>`). Nur starten, wenn `oldWasRunning` `true` ist.

Danach jede Referenz unter `tags` (`ref`, `oldId`, `newId`) mit `tagWriteAttempted` `true` prüfen. Zeigt sie auf `newId` oder fehlt sie, und hat jeder Dienst dieser Referenz wieder seinen alten Container (auch einen gestoppten), dann zurücksetzen:

```bash
sudo docker image inspect -f '{{.Id}}' <ref>
sudo docker tag <oldId> <ref>
```

Erst wenn jeder Dienst genau einen Container mit seinem Originalnamen hat und die Tags geprüft sind:

```bash
sudo rm /var/lib/dockpit-helper/edit-journal/stack-<jobId>.json
sudo systemctl start dockpit-helper
```

Prüfe danach den Stack in Dockpit. Sind neue Container geblieben, meldet er eine Abweichung (`drift`); stelle ihn dann neu bereit.

#### Tag auf einem dritten Image oder altes Image fehlt

Zeigt ein Tag auf ein drittes Image, hat ihn jemand anderes gesetzt; prüfe das, bevor du ihn änderst. Meldet Dockpit nur, dass ein Tag nicht zurückgesetzt werden konnte, existiert das alte Image nicht mehr; der alte Container läuft, der Tag zeigt auf das neue Image.

Ein **Downgrade bei offenem Update-Journal** vermeiden: Eine ältere Version kennt die Datei nicht und meldet für alle Bearbeitungen `busy`.

## Teststatus
Die Vorlagen zum Ausfüllen stehen in [ABNAHME.md](ABNAHME.md) (Wegwerf-VMs Debian 13 und 12, einschließlich Sicherheits-Gate) und in [ABNAHME-ZIELSERVER.md](ABNAHME-ZIELSERVER.md) (Zielserver, getrennt). Ergebnisse stehen erst nach dem Ausfüllen dort; dieser Abschnitt bleibt der Überblick.

Geprüft (Debian 13, amd64, VM; ältere Einzelprüfungen zusätzlich in einem Ubuntu-24.04-Container ohne systemd): Installation per `apt`, Ersteinrichtung mit Einrichtungscode (falscher Code, schwaches Passwort,
reservierter Name, zweite Einrichtung abgewiesen), Login über PAM, Verwaltungszugriff (ohne Rechte 403, falsches Passwort 401,
mit Rechten ok, Abgabe), Benutzer ohne `sudo` kann nicht erhöhen, TLS, Container-Liste/Statistiken/Start/Stop/Neustart gegen einen
echten Docker-Daemon, Betrieb als unprivilegierter Benutzer, Unit-Tests mit Race-Detector, Dashboard und Container-Seite im Browser
(Produktions-Build über `dockpitd`).
**Teilweise geprüft (Debian 13, VM-Abnahme 2026-11-28):** Die gehärtete Helper-Unit mit `/home`-Zugriff startet, Vorschau,
Bearbeitung und erzwungener Rollback eines Einzelcontainers funktionieren. Ein Protokoll der Einzelprüfungen fehlt noch: `/home`
mit Untermount sichtbar, `/root` leer, Schreiben unter `/home` scheitert mit `EROFS`, Laufzeitwert von `systemd-analyze security`.
Die Standard-Policy mit `/home` ist auf der VM noch nicht geprüft.
**Image-Updates und Registry-Anmeldungen** sind mit Unit-Tests und Testdoppeln geprüft; einzelne Messungen auf Debian 13 (Docker CE 29.10, containerd-Store) betreffen die Änderungsliste der Container und `compose up --no-deps`. Die VM-Nachweise zu privaten Registries, Token-Realm, „Alle aktualisieren“ mit Fehlerfällen, klassischem Image-Store und Paket-Upgrade stehen aus.
**Nicht geprüft:** Debian 12, Härtung der `dockpitd`-Unit zur Laufzeit, `systemd-analyze security` auf einem laufenden System
(bisher nur offline, siehe Meilenstein „Packaging/Helper-Härtung“), arm64 und andere Distributionen. Image laden und geprüfter
Start (Phase B) sind nur mit Unit-Tests und Testdoppeln geprüft: echte Pulls mit overlay2 und containerd-Store, Upgrade mit
geänderter Policy (`--force-confold`) und Restart-Policy beim Daemon-Neustart stehen aus. Container entfernen (Phase C) ist ebenfalls
nur mit Unit-Tests und Testdoppeln geprüft: Dauer des Entfernens bei großer Container-Schicht auf HDD, `--network container:` und
der Zustand `dead` stehen auf der VM aus.
Falls ein Dienst nicht startet: `journalctl -u dockpitd -u dockpit-helper`.
