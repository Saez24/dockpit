# Installation auf Debian / Ubuntu

## Schnellstart (empfohlen): .deb-Paket

```bash
sudo apt install ./dockpit_0.2.2_amd64.deb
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
  Das dürfen nur Mitglieder der Gruppe `sudo` (oder `wheel`). Der Zugriff endet nach 15 Minuten Inaktivität oder per Klick.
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
Firewall: Port 8443/tcp freigeben, falls eine Firewall aktiv ist (z. B. `sudo ufw allow 8443/tcp`).
Deinstallieren: `sudo apt remove dockpit` (mit `purge` auch Zertifikat, Logs und Benutzer entfernen).

## Paket selbst bauen
Voraussetzungen: `golang` (≥ 1.24), `gcc`, `libpam0g-dev`, `nodejs`/`npm`, `dpkg-dev`.
```bash
make deb          # erzeugt dist/dockpit_<version>_amd64.deb
```

## Sicherheit in Kürze
- Der Web-Dienst läuft als `dockpit`, nur der Helper als root; der Helper akzeptiert ausschließlich diesen Unix-Benutzer (Dateirechte + SO_PEERCRED).
- Mitgliedschaft in der Gruppe `docker` entspricht root-Rechten. Das ist bei Docker-Verwaltung unvermeidbar, sollte aber bekannt sein.
- Hinter einem Reverse-Proxy: Dockpit wertet keine `X-Forwarded-For`-Header aus; das Rate-Limit sieht dann nur die Proxy-IP.
- Sessions liegen im Arbeitsspeicher: Ein Dienstneustart meldet alle ab.

## Teststatus
Geprüft (Ubuntu 24.04, amd64): Installation per `apt`, Ersteinrichtung mit Einrichtungscode (falscher Code, schwaches Passwort,
reservierter Name, zweite Einrichtung abgewiesen), Login über PAM, Verwaltungszugriff (ohne Rechte 403, falsches Passwort 401,
mit Rechten ok, Abgabe), Benutzer ohne `sudo` kann nicht erhöhen, TLS, Container-Liste/Statistiken/Start/Stop/Neustart gegen einen
echten Docker-Daemon, Betrieb als unprivilegierter Benutzer, Unit-Tests mit Race-Detector. Der Angular-Dialog und der Button wurden
gebaut, aber nicht im Browser angeschaut.
**Nicht geprüft:** das Verhalten der systemd-Units auf einem laufenden systemd (hier ohne systemd getestet) und Debian selbst.
Falls ein Dienst nicht startet: `journalctl -u dockpitd -u dockpit-helper`.
