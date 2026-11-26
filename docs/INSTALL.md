# Installation auf Debian

## Schnellstart (empfohlen): .deb-Paket

```bash
sudo apt install ./dockpit_<version>_amd64.deb
```
`apt` installiert dabei automatisch fehlende Abhängigkeiten: **Docker** (`docker.io` oder `docker-ce`) und **Docker Compose**
(`docker-compose`, `docker-compose-v2` oder `docker-compose-plugin`). Das Paket legt den Benutzer `dockpit` an, richtet beide
Dienste (`dockpit-helper`, `dockpitd`) ein und startet sie. Am Ende steht die Adresse im Terminal:

**`https://<server-ip>:8443`** (selbstsigniertes Zertifikat: Browser-Warnung einmalig bestätigen)

### Ersteinrichtung (auf einem frischen Debian ohne weiteren Benutzer)
Beim ersten Aufruf erscheint die Einrichtungsseite, solange noch kein Administrator existiert. Du brauchst den
**Einrichtungscode** aus der Ausgabe der Installation. Er lässt sich jederzeit erneut anzeigen:
```bash
sudo dockpit-helper setup-info     # Code + SHA-256-Fingerabdruck des Zertifikats (mit der Browser-Anzeige vergleichen)
```
Dort legst du Benutzername und Passwort (mind. 12 Zeichen) fest. Der Helper erstellt einen echten Linux-Benutzer ohne Shell
(`nologin`, nur für Dockpit) in `dockpit-admin` – optional zusätzlich in `sudo` für den Verwaltungszugriff. Danach ist die Seite
gesperrt. Der Code ist 60 Minuten gültig und wird nach 5 Fehlversuchen erneuert (steht dann im Journal und per `setup-info`).
Ohne Browser: `sudo dockpit-helper add-admin --sudo BENUTZER`.

### Anmeldung und „Verwaltungszugriff“
- Anmelden dürfen Mitglieder der Gruppen `dockpit-admin` oder `sudo` (mit Linux-Passwort). **root kann sich bewusst nicht anmelden.**
- Ohne Zusatzrechte ist der Zugriff **eingeschränkt** (ansehen). Für ändernde Aktionen (aktuell Container starten/stoppen, später
  Updates, Benutzer, Freigaben) schaltet man oben rechts **„Verwaltungszugriff“** per erneuter Passworteingabe frei.
  Das dürfen nur Mitglieder der Gruppe `sudo` (oder `wheel`). Der Zugriff endet nach 15 Minuten Inaktivität, spätestens nach
  60 Minuten oder per Klick.
- Weiteren Benutzer freischalten: `sudo usermod -aG dockpit-admin BENUTZER` (nur ansehen) bzw. zusätzlich `-aG sudo` (Verwaltungszugriff).

### Hinweise zu Docker-Compose-Versionen
- Debian 13 (trixie): `docker-compose` ist Compose v2.
- Debian 12 (bookworm): `docker-compose` aus den Debian-Quellen ist die alte Version 1.29. Wer Compose v2 möchte,
  installiert vorher Docker aus dem offiziellen Docker-Repository (`docker-ce` + `docker-compose-plugin`); dann wird nichts doppelt installiert.

### Betrieb
```bash
systemctl status dockpitd dockpit-helper      # Status
journalctl -u dockpitd -u dockpit-helper -f   # Logs
sudo nano /etc/default/dockpit                # Port/Optionen; danach: sudo systemctl restart dockpitd
sudo tail -f /var/log/dockpit/audit.log       # Audit-Log (Logins, Container-Aktionen)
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

Firewall: Port 8443/tcp freigeben, falls eine Firewall aktiv ist (z. B. `sudo ufw allow 8443/tcp`).
Deinstallieren: `sudo apt remove dockpit` (mit `purge` auch Zertifikat, Logs und Benutzer entfernen).

APT installiert bei Bedarf auch `smartmontools`. Dockpit fragt unterstützte SATA- und NVMe-Geräte lesend über den Helper ab. Die VM benötigt vom Hypervisor bereitgestellte Laufwerksdaten, damit sie SMART-Werte anzeigen kann.

## Paket selbst bauen
Voraussetzungen: Go ≥ 1.26 (`go.mod` verlangt Toolchain go1.27.4; ältere Go-Versionen laden sie automatisch nach, sofern `GOTOOLCHAIN` das erlaubt), `gcc`, `libpam0g-dev`, Node.js (aktuelle LTS) mit `npm`, `dpkg-dev`. Node wird nur für den Build gebraucht, nicht auf dem Server.
```bash
make deb          # erzeugt dist/dockpit_<version>_amd64.deb
```

## Sicherheit in Kürze
- Der Web-Dienst läuft als `dockpit`, nur der Helper als root; der Helper akzeptiert ausschließlich diesen Unix-Benutzer (Dateirechte + SO_PEERCRED).
- **Bekanntes, bewusst akzeptiertes Risiko:** Der Benutzer `dockpit` ist Mitglied der Gruppe `docker`. Zugriff auf den
  Docker-Socket entspricht faktisch root-Rechten – wer `dockpitd` übernimmt, kann über Docker den Host übernehmen. Gegenmaßnahme
  geplant vor 0.5: ein Docker-Proxy mit Endpunkt-Allowlist (siehe `docs/ROADMAP.md`). Bis dahin: Dockpit nicht ins Internet
  stellen, nur aus dem vertrauenswürdigen Netz erreichbar machen.
- Hinter einem Reverse-Proxy wird `X-Forwarded-For` nur von Adressen aus `-trusted-proxies` ausgewertet (siehe Optionen oben).
- Sessions liegen im Arbeitsspeicher: Ein Dienstneustart meldet alle ab.

## Teststatus
Geprüft (Debian 13, amd64, VM; ältere Einzelprüfungen zusätzlich in einem Ubuntu-24.04-Container ohne systemd): Installation per `apt`, Ersteinrichtung mit Einrichtungscode (falscher Code, schwaches Passwort,
reservierter Name, zweite Einrichtung abgewiesen), Login über PAM, Verwaltungszugriff (ohne Rechte 403, falsches Passwort 401,
mit Rechten ok, Abgabe), Benutzer ohne `sudo` kann nicht erhöhen, TLS, Container-Liste/Statistiken/Start/Stop/Neustart gegen einen
echten Docker-Daemon, Betrieb als unprivilegierter Benutzer, Unit-Tests mit Race-Detector, Dashboard und Container-Seite im Browser
(Produktions-Build über `dockpitd`).
**Nicht geprüft:** Debian 12, gehärtete systemd-Units (`systemd-analyze security`, siehe Meilenstein „Packaging/Helper-Härtung“),
arm64 und andere Distributionen.
Falls ein Dienst nicht startet: `journalctl -u dockpitd -u dockpit-helper`.
