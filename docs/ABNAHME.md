# Abnahmeprotokoll (Vorlage)

Dieses Dokument ist eine **Vorlage zum Ausfüllen**. Es enthält keine Ergebnisse. Jedes Ergebnisfeld steht auf
`offen`, bis jemand den Schritt auf der jeweiligen Maschine ausgeführt hat. Kein Eintrag gilt als bestanden,
solange er nicht von einem Tester mit Datum belegt ist.

Bezug: [ROADMAP.md](ROADMAP.md) (R2, K1, K2, D7, Offen (c) und (g)), [INSTALL.md](INSTALL.md),
[Stack-Spezifikation §22.3](specs/stack-apply.md#223-integration-wegwerf-vms-debian-13-mit-dockerio-261-und-debian-12-mit-docker-ce-29x-nicht-auf-dem-entwicklerrechner).

## Regeln für die Abnahme

- Abschnitte 1 bis 5, 7 und 8 laufen nur auf **Wegwerf-VMs** (frisch aus einem Snapshot, ohne Daten, die man behalten will).
  **Nie auf dem Entwicklerrechner.** Reihenfolge: zuerst Debian 13, danach Debian 12.
- Abschnitt 6 (Zielserver) steht in der eigenen Datei [ABNAHME-ZIELSERVER.md](ABNAHME-ZIELSERVER.md) mit eigenem Kopf und eigenen Regeln.
  Alle Schritte, die Stacks importieren, Container anlegen oder Docker verändern, laufen **nur hier auf den VMs**.
- Ergebnis je Schritt: `ok`, `nicht ok` oder `offen` (Vorgabe). Bei `nicht ok` gehört die Beobachtung ins Feld
  „Bemerkung“ (Ausgabe, Logzeile, Fehlercode). Fehlercodes ohne Text, keine Passwörter, keine Setup-Codes, keine
  Inhalte von Env-Dateien eintragen.
- „Messwert“ ist die gemessene Zahl oder der gemessene Zustand (z. B. Expositionswert, PID, Dauer). Ist nichts zu
  messen, bleibt das Feld leer.
- Abweichungen vom erwarteten Ergebnis werden nicht „passend gemacht“, sondern als Befund an Lars (Packaging),
  Gregor (Backend) oder Elena (Sicherheit) gemeldet.
- Alle Passwörter nur über Standardeingabe (`read -rs`), nie als Argument.
- Cookie-Jar für die `curl`-Aufrufe: `umask 077; JAR=$(mktemp)` einmal anlegen und weiterverwenden; am Ende der Abnahme
  `rm -f "$JAR"`.
- `docker` ohne `sudo` setzt voraus, dass der Tester in der Gruppe `docker` ist (sonst `sudo docker` verwenden).
- JSON-Bodies entstehen mit `printf '...%s...' "$PW" | curl --data @-` (`printf` ist ein Shell-Builtin, das Passwort
  erscheint nicht in `argv`). Passwörter mit `"` oder `\` ergeben dabei ungültiges JSON. Test-Passwörter ohne diese
  Zeichen wählen. **Nie** auf `jq --arg` umstellen: das legt das Passwort in `argv` ab.
- Bezeichner `$PAKET` steht für den Pfad zum getesteten `.deb`, `$VORPAKET` für die Vorversion beim Upgrade.

## Kopf je Prüfmaschine

### Debian 13 (trixie), Wegwerf-VM

| Feld | Eintrag |
|---|---|
| Datum | |
| Tester | |
| Paketversion (`dpkg-query -W -f='${Version}\n' dockpit`) | |
| Vorversion für Upgrade | |
| SHA-256 des `.deb` | |
| VM (Hypervisor, vCPU, RAM, Platten SATA/NVMe) | |
| Kernel (`uname -r`) | |
| systemd (`systemctl --version \| head -1`), erwartet 257 | |
| Docker-Paket und Version (erwartet `docker.io` 26.1) | |
| Gesamtergebnis | offen |

### Debian 12 (bookworm), Wegwerf-VM

| Feld | Eintrag |
|---|---|
| Datum | |
| Tester | |
| Paketversion (`dpkg-query -W -f='${Version}\n' dockpit`) | |
| Vorversion für Upgrade | |
| SHA-256 des `.deb` | |
| VM (Hypervisor, vCPU, RAM, Platten SATA/NVMe) | |
| Kernel (`uname -r`) | |
| systemd (`systemctl --version \| head -1`), erwartet 252 | |
| Docker-Paket und Version (erwartet `docker-ce` 29.x; zusätzlich `docker.io` 20.10 für ST-T-45) | |
| Gesamtergebnis | offen |

Darstellung der Schritte: Je Schritt steht je VM eine Zeile mit Kästchen. Das Kästchen wird abgehakt, wenn der
Schritt ausgeführt **und** das Ergebnisfeld ausgefüllt ist.

---

## 1. Install, Upgrade und Purge

Quelle: `packaging/deb/postinst`, `postrm`, `prerm`, `packaging/build-deb.sh`. Das Paket legt die Gruppe
`dockpit-admin` und den Systembenutzer `dockpit` (Home `/var/lib/dockpit`, `nologin`) an. Die Zustandsverzeichnisse
sind `/var/lib/dockpit` (`0750`, `dockpit:dockpit`), `/var/log/dockpit` (`0750`, `dockpit:dockpit`) und
`/var/lib/dockpit-helper` (von systemd verwaltet, `0700`). `/run/dockpit` legt systemd als `RuntimeDirectory` an
(`0750`).

### 1.1 Neuinstallation mit `smartmontools` (Standardverhalten von apt)

```bash
sudo apt update
sudo apt install "$PAKET"            # zieht Recommends mit (apt-Standard)
dpkg-query -W -f='${Version}\n' dockpit
dpkg -s dockpit | grep -E '^(Depends|Recommends):'
dpkg -l smartmontools | tail -1
```

Erwartet: Installation ohne Fehler und ohne Rückfragen. `Depends` enthält Docker (`docker.io | docker-ce`) und
Compose, `Recommends: smartmontools`. `smartmontools` ist installiert (`ii`). Am Ende steht die Adresse
`https://<ip>:8443` im Terminal.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.2 Benutzer, Gruppen, Verzeichnisse und Dienste nach der Installation

```bash
getent passwd dockpit                 # Home /var/lib/dockpit, Shell /usr/sbin/nologin
getent group dockpit dockpit-admin
id dockpit                            # nicht in sudo, nicht in docker
stat -c '%U:%G %a %n' /var/lib/dockpit /var/log/dockpit /var/lib/dockpit-helper /run/dockpit
ls -ld /etc/dockpit /etc/dockpit/container-policy.json /etc/default/dockpit
systemctl is-enabled dockpit-helper dockpitd
systemctl is-active dockpit-helper dockpitd
sudo ls -l /run/dockpit/
```

Erwartet: Benutzer `dockpit` mit `nologin`, Gruppen `dockpit` und `dockpit-admin` vorhanden. `dockpit` gehört nicht zu
`sudo` und nicht zu `docker`. Modi `0750` für `/var/lib/dockpit`, `/var/log/dockpit` und `/run/dockpit`, `0700` für
`/var/lib/dockpit-helper`. Beide Dienste `enabled` und `active`. In `/run/dockpit` liegt der Socket `helper.sock`
(und bis zur Ersteinrichtung `setup-code`, `0600`). Der Installationsbenutzer (`$SUDO_USER`, falls nicht root) ist
bei Erstinstallation Mitglied von `dockpit-admin`.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.3 Idempotenz: erneutes `configure`

```bash
sudo apt install --reinstall "$PAKET" 2>&1 | tail -5
id dockpit; getent group dockpit-admin
systemctl is-active dockpit-helper dockpitd
```

Erwartet: kein Fehler, keine doppelten Konten, Gruppenmitgliedschaften unverändert, Dienste `active`.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.4 Installation ohne `smartmontools` (`--no-install-recommends`)

Nur auf einer frischen VM oder nach `sudo apt purge dockpit smartmontools && sudo apt autoremove` (nur auf der
Wegwerf-VM).

```bash
sudo apt install --no-install-recommends "$PAKET"
dpkg -l smartmontools 2>&1 | tail -1          # nicht installiert
test -x /usr/sbin/smartctl; echo "smartctl vorhanden: $?"
systemctl is-active dockpit-helper dockpitd
sudo journalctl -u dockpit-helper -u dockpitd -b --no-pager | grep -i -E 'smart|panic|fatal' | tail
```

Erwartet: Installation ohne Fehler, `smartmontools` nicht installiert, beide Dienste `active`. Keine Panic und kein
Absturz im Journal. Das Verhalten der Oberfläche ohne `smartctl` prüft Schritt 5.2.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.5 `smartmontools` nachträglich installieren

```bash
sudo apt install smartmontools
test -x /usr/sbin/smartctl; echo "smartctl vorhanden: $?"
systemctl is-active dockpit-helper dockpitd     # kein Neustart von Dockpit nötig
```

Erwartet: Dockpit läuft weiter. Die SMART-Werte erscheinen spätestens nach Ablauf des 60-s-Caches (API.md,
`GET /v1/drives/smart`) ohne Neustart von Dockpit; die Prüfung der Werte selbst steht in 5.3.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.6 Upgrade von der Vorversion

Vorbereitung: Vorversion `$VORPAKET` installieren, Ersteinrichtung durchführen (siehe 2.1) und die PIDs von
`dockpit-helper` und `dockpitd` notieren. Ändere zusätzlich `/etc/default/dockpit` sichtbar (z. B. eine Kommentarzeile),
um die Behandlung lokal geänderter Conffiles zu prüfen.

```bash
sudo md5sum /etc/default/dockpit /etc/dockpit/container-policy.json > /tmp/conf.vorher
sudo apt install "$PAKET"                       # Upgrade; bei dpkg-Rückfrage zu Conffiles: "N" (behalten)
sudo md5sum -c /tmp/conf.vorher
sudo systemctl show -p MainPID --value dockpit-helper dockpitd
systemctl is-active dockpit-helper dockpitd
id "$SUDO_USER" 2>/dev/null; getent group dockpit-admin
sudo journalctl -u dockpit-helper -u dockpitd -b --no-pager | tail -20
```

Erwartet: Upgrade ohne Fehler. Lokal geänderte Conffiles bleiben unverändert (`md5sum -c` meldet `OK`). Beide Dienste
laufen mit neuen PIDs (`postinst` startet beim Upgrade neu). Das Upgrade vergibt **keine** zusätzlichen
Anmelderechte (keine neue Mitgliedschaft in `dockpit-admin` durch `$SUDO_USER`). Bestehende Anmeldung funktioniert
(2.1). Fehlt in einer lokal geänderten Policy der Schlüssel `registries`, erscheint der Hinweis aus `postinst` auf
stderr; die Policy bleibt unverändert.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.7 `apt remove`

```bash
sudo apt remove dockpit
systemctl is-active dockpit-helper dockpitd; systemctl is-enabled dockpit-helper dockpitd
ls -ld /etc/dockpit /etc/default/dockpit /var/lib/dockpit /var/lib/dockpit-helper /var/log/dockpit
ls /run/dockpit 2>&1
getent passwd dockpit; getent group dockpit dockpit-admin
```

Erwartet (nach `prerm`/`postrm`): Dienste gestoppt, Units maskiert (`masked`). `/etc/dockpit`, `/etc/default/dockpit`,
`/var/lib/dockpit`, `/var/lib/dockpit-helper` und `/var/log/dockpit` bleiben erhalten. `/run/dockpit` ist nach dem
Stoppen verschwunden. Benutzer und Gruppen bleiben bestehen.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.8 Neuinstallation nach `remove`

```bash
sudo apt install "$PAKET"
systemctl is-enabled dockpit-helper dockpitd; systemctl is-active dockpit-helper dockpitd
sudo ls /var/lib/dockpit-helper/            # Zustand (u. a. stacks/) noch da
```

Erwartet: Units sind wieder `unmasked`, `enabled` und `active`. Zustand und Anmelderechte bleiben erhalten (die
bestehende Anmeldung geht, keine neue Ersteinrichtung nötig). Stack-Daten siehe 4.9 (ST-T-48).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.9 `apt purge` und Neuinstallation danach

```bash
id dockpit                                        # UID/GID vor dem Purge notieren
sudo apt purge dockpit
ls -ld /etc/dockpit /etc/default/dockpit /var/lib/dockpit /var/lib/dockpit-helper /var/log/dockpit /run/dockpit 2>&1
getent passwd dockpit; getent group dockpit dockpit-admin
sudo passwd -S dockpit; sudo chage -l dockpit
systemctl list-unit-files 'dockpit*' 2>&1 | head
```

Erwartet: Conffiles unter `/etc/dockpit` und `/etc/default/dockpit` entfernt; `/var/lib/dockpit`,
`/var/lib/dockpit-helper` (einschließlich Stack-Daten) und `/var/log/dockpit` entfernt; keine Unit-Dateien und
keine Masken mehr. Benutzer und Gruppe `dockpit` bleiben mit derselben UID/GID bestehen, der Benutzer ist gesperrt
(`passwd -S` zeigt `L`) und abgelaufen (`chage -l`: Konto läuft am 01.01.1970 oder 02.01.1970 ab). Die Gruppe
`dockpit-admin` ist gelöscht (dokumentierte Ausnahme von `linux-standards` §5). Die Purge-Ausgabe enthält keinen
Hinweis, dass der Benutzer nicht gesperrt wurde.

Neuinstallation nach dem Purge:

```bash
sudo apt install "$PAKET"
id dockpit; sudo passwd -S dockpit; sudo chage -l dockpit
ls -ld /var/lib/dockpit /var/log/dockpit
systemctl is-active dockpit-helper dockpitd
```

Erwartet: Installation ohne Fehler; UID/GID wie vor dem Purge; das Ablaufdatum ist aufgehoben (`chage -l`: nie),
das Passwort bleibt gesperrt (`L`); beide Verzeichnisse gehören `dockpit:dockpit` (`0750`); beide Dienste sind
`active`. Die Anmeldegruppe `dockpit-admin` ist neu angelegt; frühere Mitgliedschaften sind weg, nur der per
`sudo` installierende Benutzer ist wieder Mitglied. Kein Hinweis zu zusätzlichen Gruppen von `dockpit`.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 1.10 Lintian und Paketinhalt (einmal, auf dem Build- oder Prüfrechner)

```bash
dpkg-deb -I "$PAKET" | sed -n '1,25p'
dpkg-deb -c "$PAKET" | grep -E 'dockpit(d|-helper)(\.service|\.8)|container-policy|pam.d|copyright'
lintian --profile debian --fail-on error,warning "$PAKET"
```

Erwartet: Lintian ohne Befund (Stand 2026-12-03 laut ROADMAP D7). Handbuchseiten, Units, `/etc/pam.d/dockpit`,
`container-policy.json` und `copyright` im Paket.

- [ ] Ergebnis: offen · Messwert: · Bemerkung:

### 1.11 Fremdes Konto `dockpit` mit anderem Home

Nur auf einer frischen VM ohne Konto und Gruppe `dockpit`; danach auf den Snapshot zurücksetzen.

```bash
sudo adduser --system --group --home /srv/fremd --no-create-home --shell /usr/sbin/nologin dockpit
getent passwd dockpit                             # Eintrag notieren
sudo apt install "$PAKET"; echo "Exit: $?"
getent passwd dockpit                             # unverändert
systemctl is-active dockpit-helper dockpitd
sudo apt install --reinstall "$PAKET"             # Hinweis erscheint erneut
sudo apt purge dockpit
getent passwd dockpit; sudo passwd -S dockpit; sudo chage -l dockpit
```

Erwartet: Installation mit Exit 0, beide Dienste `active`. Installation und erneutes `configure` melden, dass `dockpit`
das Home `/srv/fremd` statt `/var/lib/dockpit` hat. Der `passwd`-Eintrag bleibt unverändert. `purge` meldet, dass das
Konto wegen des anderen Home nicht gesperrt wurde; `chage -l` zeigt kein Ablaufdatum in der Vergangenheit. Bei der
Neuinstallation ohne fremdes Konto (1.1) erscheint der Hinweis nicht.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

---

## 2. PAM-Login

Voraussetzung: Dockpit läuft (1.1), Ersteinrichtung ist erfolgt. Die Ersteinrichtung selbst gehört zu diesem
Abschnitt (2.1). Für die Aufrufe mit `curl` gilt: `-k` nur, weil das Zertifikat selbstsigniert ist; Passwörter
kommen über `read -rs` und Standardeingabe.

Testkonten (nur auf der Wegwerf-VM anlegen):

| Konto | Zweck |
|---|---|
| `dpadmin` | Mitglied von `dockpit-admin` **und** `sudo` (Anmeldung und Verwaltungszugriff) |
| `dpview` | Mitglied nur von `dockpit-admin` (Anmeldung, kein Verwaltungszugriff) |
| `dpnone` | in keiner der beiden Gruppen (keine Anmeldung) |

### 2.1 Ersteinrichtung

```bash
sudo dockpit-helper setup-info                 # Code und Zertifikat-Fingerabdruck
# oder ohne Browser:
sudo dockpit-helper add-admin --sudo dpadmin
```

Erwartet: Mit dem Code lässt sich der erste Administrator im Browser anlegen (falscher Code und schwaches Passwort
werden abgewiesen, zweite Einrichtung scheitert, siehe INSTALL.md „Teststatus“). Der Fingerabdruck stimmt mit der
Browser-Anzeige überein. Danach ist die Einrichtungsseite gesperrt. `dpview` und `dpnone` anlegen:
`sudo adduser --disabled-password --gecos '' dpview` und Passwort mit `sudo passwd dpview`, Gruppen mit
`sudo usermod -aG dockpit-admin dpview`. `dpnone` entsprechend ohne Gruppen anlegen:
`sudo adduser --disabled-password --gecos '' dpnone` und `sudo passwd dpnone`. Hinweis: `--gecos` ist bei neueren
`adduser`-Versionen eventuell veraltet; dann `--comment ''` verwenden (nicht geprüft).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 2.2 Anmeldung mit Admin-Gruppe (ja)

```bash
umask 077; JAR=$(mktemp)    # einmal je Abnahme; am Ende rm -f "$JAR"
read -rs PW   # Passwort von dpadmin
printf '{"username":"dpadmin","password":"%s"}' "$PW" | curl -ksS -c "$JAR" -w '\nHTTP %{http_code}\n' \
  -H 'Content-Type: application/json' --data @- https://127.0.0.1:8443/api/auth/login
unset PW
```

Erwartet: `HTTP 200`, Antwort mit `"user":"dpadmin"`, `csrfToken`, `canElevate":true`, `"elevated":false`;
Cookie `dockpit_session` mit `HttpOnly` und `Secure` im Cookie-Jar `$JAR`. Bei `403` wegen fehlender Herkunft
zusätzlich `-H 'Origin: https://127.0.0.1:8443'` verwenden und das im Feld „Bemerkung“ festhalten.
Zusätzlich im Browser: Anmeldung an der Oberfläche, Dashboard erscheint.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 2.3 Anmeldung ohne Admin-Gruppe (nein) und root

```bash
read -rs PW   # korrektes Passwort von dpnone
printf '{"username":"dpnone","password":"%s"}' "$PW" | curl -ksS -w '\nHTTP %{http_code}\n' \
  -H 'Content-Type: application/json' --data @- https://127.0.0.1:8443/api/auth/login
unset PW
```

Erwartet: `HTTP 401` mit `{"error":"invalid_credentials"}`, obwohl das Passwort stimmt. Gleiches Ergebnis für
`root` mit richtigem Passwort („root kann sich bewusst nicht anmelden“). Die Antwort unterscheidet nicht zwischen
falschem Passwort und fehlender Berechtigung.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 2.4 Rate-Limit beim Login

API.md: harte Sperre je Client-IP für 15 min nach 5 Fehlversuchen; je Benutzername wachsende Wartezeit ab dem
5. Fehlversuch (1 s, 2 s, 4 s … höchstens 30 s). Nur auf der Wegwerf-VM, die IP ist danach 15 min gesperrt.

```bash
for i in 1 2 3 4 5 6 7; do
  printf '{"username":"dpadmin","password":"falsch-%s"}' "$i" | \
    curl -ksS -o /dev/null -D - -w 'Versuch '"$i"': HTTP %{http_code}\n' \
    -H 'Content-Type: application/json' --data @- https://127.0.0.1:8443/api/auth/login | grep -E 'HTTP|Retry-After'
done
```

Erwartet: Die ersten Fehlversuche ergeben `401 invalid_credentials`, danach `429 rate_limited` mit Header
`Retry-After: <Sekunden>`. Während der Sperre scheitert auch die Anmeldung mit **richtigem** Passwort mit `429`.
Nach Ablauf der Sperre (15 min) ist die Anmeldung wieder möglich.
Messwert: Nummer des ersten `429`, `Retry-After` in Sekunden.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 2.5 Verwaltungszugriff (Erhöhung)

```bash
# CSRF-Token aus der Login-Antwort (2.2) als $CSRF; am Ende der Abnahme: rm -f "$JAR"
read -rs PW
printf '{"password":"%s"}' "$PW" | curl -ksS -b "$JAR" -w '\nHTTP %{http_code}\n' \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" --data @- https://127.0.0.1:8443/api/auth/elevate
unset PW
```

Erwartet für `dpadmin`: `HTTP 200`, `"elevated":true`, `elevatedUntil` gesetzt. Für `dpview` (nur `dockpit-admin`):
Anmeldung `200`, `canElevate:false`, `elevate` ergibt `401 invalid_credentials` (kein Hinweis auf fehlende Rechte).
Falsches Passwort bei `dpadmin`: `401 invalid_credentials`. Eine ändernde Aktion (z. B. Container stoppen) ohne
Erhöhung wird abgewiesen, mit Erhöhung ausgeführt. `drop-elevation` setzt `elevated` zurück. Das Rate-Limit der
Erhöhung zählt getrennt vom Login.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 2.6 Sitzungsrechte nach Gruppenänderung (Debian-spezifisch, nur beobachten)

```bash
sudo gpasswd -d dpadmin sudo
# neue Anmeldung als dpadmin, dann Erhöhung versuchen
sudo usermod -aG sudo dpadmin
```

Erwartet: Nach dem Entzug von `sudo` kann `dpadmin` nach neuer Anmeldung nicht mehr erhöhen. Beobachtung für bereits
bestehende Sitzungen im Feld „Bemerkung“ festhalten (keine Vorgabe in der Doku).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

---

## 3. Docker-Anbindung

Der Helper ist der einzige Client des Docker-Sockets. Er bestimmt die PID von `dockerd` über `SO_PEERCRED` am
Socket. Bei Socket-Aktivierung (`docker.socket`) ist der Peer `systemd` (PID 1); dann liest der Helper
`/run/docker.pid`. Läuft `dockerd` direkt auf dem Socket, ist der Peer `dockerd` selbst. Die Container-Bearbeitung
verlangt, dass `dockerd` im Mount-Namespace von PID 1 läuft (C2).

### 3.1 Docker-Version

Debian 13: `docker.io` 26.1. Debian 12: `docker-ce` 29.x.

```bash
docker version --format 'Client {{.Client.Version}} / Server {{.Server.Version}} / API {{.Server.APIVersion}} / min {{.Server.MinAPIVersion}}'
dpkg-query -W -f='${Package} ${Version}\n' docker.io docker-ce docker-compose docker-compose-v2 docker-compose-plugin 2>/dev/null
docker compose version
```

Erwartet: Debian 13 Server 26.1.x mit API ≥ 1.44; Debian 12 Server 29.x mit API ≥ 1.44 (ROADMAP/Spec: Container-
Bearbeitung und Stacks brauchen API 1.44). Ist es anders, bitte tatsächliche Version eintragen und im Kopf
vermerken.

- [ ] Debian 13 – Ergebnis: offen · Messwert (Server/API): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (Server/API): · Bemerkung:

### 3.2 Socket-Aktivierung (Debian-Standard mit `docker.socket`)

```bash
systemctl is-active docker.socket docker.service
systemctl cat docker.service | grep -E '^(ExecStart|Requires|After)='
sudo ss -xlp | grep -E 'docker\.sock'
cat /run/docker.pid; pgrep -x dockerd
sudo readlink /proc/1/ns/mnt "/proc/$(pgrep -xo dockerd)/ns/mnt"
sudo journalctl -u dockpit-helper -b --no-pager | tail -20
```

Erwartet: `docker.socket` aktiv, `ExecStart` mit `-H fd://`. Der Helper findet `dockerd` über `/run/docker.pid`; beide
`readlink`-Ausgaben sind gleich (selber Mount-Namespace). In der Oberfläche sind Containerliste, Statistiken und
**„Bearbeiten“** verfügbar (kein `edit_unsupported`, vgl. INSTALL.md (c)). Keine wiederkehrenden Docker-Fehler im
Helper-Journal. Messwert: PID aus `/run/docker.pid`.

- [ ] Debian 13 – Ergebnis: offen · Messwert (PID): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (PID): · Bemerkung:

### 3.3 `dockerd` direkt auf dem Socket (ohne Socket-Aktivierung)

Nur auf der Wegwerf-VM. Die genaue `ExecStart`-Zeile steht in `systemctl cat docker.service` und unterscheidet sich je
Paket (`docker.io` und `docker-ce`). Ersetze darin `-H fd://` durch `-H unix:///run/docker.sock`, setze die
Abhängigkeit von `docker.socket` per Drop-in außer Kraft und sperre die Socket-Unit:

```bash
sudo systemctl stop docker.socket docker.service
sudo systemctl mask docker.socket
sudo systemctl edit docker.service        # Drop-in: [Unit] Requires= (leeren), [Service] ExecStart= (leeren, dann neu mit unix:///run/docker.sock)
sudo systemctl start docker.service
sudo ss -xlp | grep -E 'docker\.sock'     # Peer ist dockerd selbst
pgrep -x dockerd
sudo systemctl restart dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | tail -20
```

Erwartet: `dockerd` lauscht selbst auf `/run/docker.sock`. Der Helper bestimmt dessen PID direkt (nicht über
`/run/docker.pid`). Container-Liste und „Bearbeiten“ funktionieren wie in 3.2.
Rückbau danach: Drop-in löschen, `sudo systemctl unmask docker.socket`, Docker neu starten.

- [ ] Debian 13 – Ergebnis: offen · Messwert (PID): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (PID): · Bemerkung:

### 3.4 Neustart von Docker im laufenden Betrieb

```bash
sudo systemctl restart docker
sleep 10
systemctl is-active dockpit-helper dockpitd
sudo journalctl -u dockpit-helper -u dockpitd -b --no-pager | tail -20
```

Erwartet: Nach dem Neustart arbeitet Dockpit ohne Neustart weiter (PID wird neu ermittelt, C2 ein Wiederholungsversuch).
Fehler während des Neustarts sind erlaubt, danach nicht mehr.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 3.5 Kein Docker-Zugriff für `dockpitd`

```bash
id dockpit | grep -c docker                       # erwartet 0
sudo -u dockpit test -r /run/docker.sock; echo "lesbar: $?"      # erwartet: nicht lesbar (1)
sudo systemctl show -p InaccessiblePaths dockpitd
```

Erwartet: `dockpit` ist nicht in der Gruppe `docker` und kann den Socket nicht öffnen. `InaccessiblePaths` enthält
`-/run/docker.sock`.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

---

## 4. Stacks ST-T-40 bis ST-T-49

Quelle: [Stack-Spezifikation §22.3](specs/stack-apply.md#223-integration-wegwerf-vms-debian-13-mit-dockerio-261-und-debian-12-mit-docker-ce-29x-nicht-auf-dem-entwicklerrechner).
Bezeichner und Erwartungen sind unverändert aus der Spec übernommen. Wo die Spec nur „Verhalten festhalten“ verlangt,
gibt es keine vorgegebene Erwartung, und die Beobachtung gehört in „Bemerkung“. Die Spec nennt als Prüfumgebung
Debian 13 mit `docker.io` 26.1 und Debian 12 mit Docker CE 29.x. Alle Tests nur auf Wegwerf-VMs.

Allgemeine Vorbereitung: angemeldet als `dpadmin`, Verwaltungszugriff aktiv. Der Stack-Name ist frei wählbar, hier
`$STACK`. Die Compose-YAML-Dateien für die Tests stellt der Tester bereit und legt Datei und SHA-256 im Feld
„Bemerkung“ ab. Systemlabels laut Spec §7.2 (`com.docker.compose.project`, `…service`, `…config-hash`,
`io.dockpit.stack`).

### 4.1 ST-T-40 – Stack mit 3 Diensten, Compose-CLI auf der Konsole

Spec: Stack mit 3 Diensten bereitstellen; `docker compose ls`, `docker compose -p <name> ps`, `logs`, `stop`, `start`,
`down` auf der Konsole prüfen und Ergebnis festhalten (§7.2, ob `version`/`depends_on`-Labels fehlen dürfen).

```bash
docker compose ls -a
docker compose -p "$STACK" ps
docker compose -p "$STACK" logs --no-color | tail -20
docker compose -p "$STACK" stop
docker compose -p "$STACK" start
docker compose -p "$STACK" down       # entfernt auch Projektnetzwerke (Spec §7.4); danach neuer Apply legt sie neu an
```

Erwartet (Spec §7.4): `ls`, `ps`, `logs`, `stop`, `start` und `down` erkennen den Stack. Festzuhalten ist, ob sie
ohne die Labels `com.docker.compose.version` und `com.docker.compose.depends_on` funktionieren. Jeder Befehl mit
Ergebnis in der Bemerkung (je Befehl `ok` oder Fehlertext).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 4.2 ST-T-41 – defektes Image (Exit 1), Rollback

Spec: Dienst mit absichtlich defektem Image (Exit 1) → kompletter Rollback, andere Dienste unverändert und laufend.

```bash
docker ps -a --filter "label=io.dockpit.stack=$STACK" --format '{{.Names}}\t{{.Image}}\t{{.Status}}'
```

Erwartet: Job endet mit `rolled_back`, der defekte Dienst ist zurückgenommen, die anderen Dienste sind unverändert
(gleiche Container-IDs) und laufen. Vorher und nachher die Container-IDs vergleichen. Messwert: Container-IDs
vorher/nachher gleich ja/nein.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 4.3 ST-T-42 – `systemctl kill -s KILL dockpit-helper` in jeder Job-Phase, Recovery

Spec: `systemctl kill -s KILL dockpit-helper` in jeder Job-Phase → Recovery, Kontrolle per Label-Filter.
Phasen laut §11.3: `networks`, `volumes`, `services` (je Dienst `replace`/`create`/`start`), `committing`, `committed`.

```bash
sudo systemctl kill -s KILL dockpit-helper
sudo systemctl status dockpit-helper --no-pager | head -5       # Restart=on-failure
sudo ls /var/lib/dockpit-helper/edit-journal/ 2>&1
docker ps -a --filter "label=io.dockpit.stack=$STACK"
docker network ls --filter "label=io.dockpit.stack=$STACK"
docker volume ls --filter "label=io.dockpit.stack=$STACK"
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'recover' | tail
```

Erwartet: Der Helper startet neu und stellt per Recovery einen konsistenten Zustand her (Rollback bei Phase vor
`committing`, Abschluss bei `committing`, Spec §11.5). Das Journal ist danach leer, die Label-Filter zeigen keine
verwaisten Netzwerke, Volumes oder Sicherungs-Container (`…-dockpit-bak-…`). Je Phase eine Zeile in der Bemerkung
(Phase, Ergebnis, Befund).

- [ ] Debian 13 – Phase `networks`: Ergebnis: offen · Bemerkung:
- [ ] Debian 13 – Phase `volumes`: Ergebnis: offen · Bemerkung:
- [ ] Debian 13 – Phase `services`: Ergebnis: offen · Bemerkung:
- [ ] Debian 13 – Phase `committing`: Ergebnis: offen · Bemerkung:
- [ ] Debian 12 – Phase `networks`: Ergebnis: offen · Bemerkung:
- [ ] Debian 12 – Phase `volumes`: Ergebnis: offen · Bemerkung:
- [ ] Debian 12 – Phase `services`: Ergebnis: offen · Bemerkung:
- [ ] Debian 12 – Phase `committing`: Ergebnis: offen · Bemerkung:

### 4.4 ST-T-43 – Namensauflösung über den Dienst-Alias

Spec: Namensauflösung zwischen Diensten über den Alias `<dienst>` im Projektnetzwerk.

```bash
docker exec <container-dienst-a> getent hosts <dienst-b>
```

Erwartet: Der Dienstname `<dienst>` wird im Projektnetzwerk aufgelöst. Der Befehl nutzt ein Tool, das im Image
vorhanden ist (`getent`, `nslookup` oder `ping`); das gewählte Tool in der Bemerkung notieren.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 4.5 ST-T-44 – Health-Erkennung aus dem `Status`-Text (Docker 26 und 29)

Spec: Health-Erkennung aus dem `Status`-Text der Containerliste unter Docker 26 und 29.

```bash
docker ps --format '{{.Names}}\t{{.Status}}'
```

Erwartet: Dockpit zeigt `healthy`, `unhealthy`, `starting` oder `none` passend zum `Status`-Text (Spec §12). Prüfen mit
einem gesunden, einem ungesunden und einem startenden Dienst. Auf Debian 13 gilt Docker 26.1, auf Debian 12 Docker 29.x.
Abweichung des Textformats in der Bemerkung festhalten.

- [ ] Debian 13 (Docker 26.1) – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 (Docker 29.x) – Ergebnis: offen · Messwert: · Bemerkung:

### 4.6 ST-T-45 – Debian 12 mit `docker.io` 20.10 liefert `stack_unsupported`

Spec: Debian 12 `docker.io` 20.10 → `stack_unsupported`. Gilt nur für Debian 12 mit dem Paket `docker.io` (Docker 20.10,
API 1.41). Zusatzlauf auf einer eigenen Debian-12-VM oder nach Austausch des Docker-Pakets.

```bash
docker version --format '{{.Server.Version}} API {{.Server.APIVersion}}'
curl -ksS -b "$JAR" https://127.0.0.1:8443/api/docker/stacks | head -c 300
```

Erwartet: Die Stack-Funktion meldet `stack_unsupported` (Docker-API < 1.44, API.md `422`). Die Oberfläche zeigt die
Meldung, es entsteht kein Stack. (Der Pfad der Stack-Liste steht in API.md „Stacks“; bei Abweichung dort nachsehen.)

- [ ] Debian 13 – nicht anwendbar (Docker 26.1 hat API 1.44+)
- [ ] Debian 12 mit `docker.io` 20.10 – Ergebnis: offen · Messwert: · Bemerkung:

### 4.7 ST-T-46 – `docker compose up` nach einem Dockpit-Apply, Drift

Spec: `docker compose up` auf der Konsole nach einem Dockpit-Apply → Liste zeigt `drift`, Verhalten festhalten.
Nach Spec §7.4 ist `docker compose up` für einen Dockpit-Stack nicht unterstützt.

```bash
docker compose -p "$STACK" up -d      # nur zur Beobachtung, danach Stack-Liste in der Oberfläche prüfen
docker ps -a --filter "label=io.dockpit.stack=$STACK" --format '{{.Names}}\t{{.ID}}\t{{.Status}}'
```

Erwartet: Die Stack-Liste zeigt `drift` für betroffene Dienste. Container-IDs vorher/nachher und das tatsächliche
Verhalten von `up` (neu angelegt oder nicht) in der Bemerkung festhalten.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 4.8 ST-T-47 – Härtung unverändert, Abhängigkeitsgraph, Schwachstellen

Spec: `systemd-analyze security dockpit-helper` unverändert, `go list -deps ./cmd/dockpitd` ohne yaml, `govulncheck`.
Der Laufzeitwert der Unit steht in 5.1 (dort mit Vergleichswert). Die Go-Teile laufen auf dem **Build-Rechner mit
Quellbaum**, nicht auf der VM:

```bash
cd backend
go list -deps ./cmd/dockpitd | grep -i yaml; echo "yaml-Treffer: $?"      # erwartet: keine Zeile (Exit 1)
govulncheck ./...                                                          # erwartet: No vulnerabilities found
```

Erwartet: Kein YAML im Abhängigkeitsgraphen von `dockpitd`, `govulncheck` ohne erreichbare Befunde, die Helper-Unit im
Paket ist mit der im Repository identisch (`diff <(dpkg-deb --fsys-tarfile "$PAKET" | tar -xO ./lib/systemd/system/dockpit-helper.service) packaging/dockpit-helper.service`; Pfad im Paket ggf. anpassen).

- [ ] Build-Rechner – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 13 – Unit-Wert siehe 5.1 – Ergebnis: offen
- [ ] Debian 12 – Unit-Wert siehe 5.1 – Ergebnis: offen

### 4.9 ST-T-48 – install, Stack anlegen, `apt remove`, reinstall, `apt purge`

Spec: install → Stack anlegen → `apt remove` → reinstall: `stacks/` und Stack erhalten; `apt purge` entfernt sie (E9).

```bash
sudo ls -l /var/lib/dockpit-helper/stacks/            # nach dem Anlegen
sudo apt remove dockpit
sudo ls -l /var/lib/dockpit-helper/stacks/            # erhalten
sudo apt install "$PAKET"
# Oberfläche: Stack ist da (Entwurf und bereitgestellte Fassung)
sudo apt purge dockpit
sudo ls /var/lib/dockpit-helper 2>&1                  # entfernt
```

Erwartet: `stacks/` und der Stack bleiben nach `remove` und Neuinstallation erhalten; `purge` entfernt sie
(INSTALL.md: Stack-Daten vor einem Purge sichern).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 4.10 ST-T-49 – explizites LAN-Subnetz (SA-1)

Spec: VM mit LAN `192.168.178.0/24` und einer statischen Route; Stack mit `ipam.config.subnet` gleich dem LAN bzw.
unter der Route → Vorschau `network_subnet_host_overlap`; Stack ohne `ipam`, Docker-Pool auf das LAN gesetzt
(`default-address-pools` in `daemon.json`) → Netzwerk wird nach `create` erkannt und entfernt, Rollback, Host bleibt
erreichbar.

```bash
ip -4 addr show; ip -4 route show                       # LAN 192.168.178.0/24 und statische Route
sudo cat /etc/docker/daemon.json                        # für Teil b: default-address-pools auf das LAN
ping -c 3 <Gateway>                                     # Host erreichbar vor und nach dem Test
docker network ls --filter "label=io.dockpit.stack=$STACK"
```

Erwartet, Teil a: Die Vorschau meldet `network_subnet_host_overlap`, es wird nichts angelegt. Teil b: Das von Docker
zugeteilte Netzwerk wird nach `create` erkannt, sofort über die ID entfernt, der Job endet in einem Rollback
(Spec §11.3 Schritt 1), und der Host bleibt über das LAN erreichbar. `daemon.json` danach zurücksetzen und Docker
neu starten.

- [ ] Debian 13 – Teil a: Ergebnis: offen · Teil b: Ergebnis: offen · Bemerkung:
- [ ] Debian 12 – Teil a: Ergebnis: offen · Teil b: Ergebnis: offen · Bemerkung:

---

### 4.11 ÄNDERND – Stack-Import mit `env_file` und `secretRoots` (nur VM)

Quelle: INSTALL.md [Import mit `env_file` und `secretRoots`](INSTALL.md#import-mit-env_file-und-secretroots), Spec §7.5.1,
API.md (Import). Der Import setzt ein **vorhandenes Compose-Projekt mit Containern** voraus. Importierte Stacks
(adopted) lassen sich nicht verwerfen (`409 stack_deployed`); der Import läuft deshalb nur auf der Wegwerf-VM.
Alle Werte sind Dummy-Werte.

Zwei Wege sind zu unterscheiden: Ein Dienst **mit laufendem Container** wird aus Docker-Inspect aufgelöst (nicht vom
Host gelesen). Der **Host-Lesepfad** (Projektordner, `env_file`, relative Binds, `secretRoots`) ist nur mit einem Dienst
**ohne Container** belegbar. Deshalb hat jedes Testprojekt einen Dienst `web` (läuft) und einen Dienst `job`
(Container nach dem Start entfernt, ohne `profiles`).

**4.11.0 Vorbereitung (Ordner anlegen, Policy sichern, `secretRoots` setzen)**

Reihenfolge einhalten: **zuerst** Ordner und Dateien **als `dpadmin`** anlegen. Die Startprüfung des Helpers verwirft eine
fehlende Wurzel (`secret root dropped: untrusted path`), und root-eigene Ordner unter `/home/dpadmin` lehnt die
Owner-Kette ab. **Erst danach** Policy sichern, setzen und den Helper neu starten.

```bash
sudo -u dpadmin mkdir -p /home/dpadmin/compose/secrets /home/dpadmin/dockpit-abnahme/tp-home/data
sudo -u dpadmin install -m 0600 /dev/null /home/dpadmin/compose/secrets/job-secret.env
sudo -u dpadmin install -m 0600 /dev/null /home/dpadmin/dockpit-abnahme/tp-home/job.env
sudo -u dpadmin mkdir -p /tmp/dockpit-abnahme/tp-tmp/data
sudo -u dpadmin install -m 0600 /dev/null /tmp/dockpit-abnahme/tp-tmp/job.env
# Dummy-Werte danach per Editor eintragen (als dpadmin, Dateien bleiben 0600, Besitzer dpadmin)
sudo -u dpadmin ls -l /home/dpadmin/compose/secrets /home/dpadmin/dockpit-abnahme/tp-home

sudo cp -a /etc/dockpit/container-policy.json /root/container-policy.json.abnahme-411.bak
# in der Policy setzen (zusätzlich zum Bestand): "secretRoots": ["/home/dpadmin/compose/secrets"], "secretRootOwners": ["dpadmin"]
sudo systemctl restart dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | grep -c 'policy rejected'     # erwartet: 0
sudo journalctl -u dockpit-helper -b --no-pager | grep -i 'secret root'         # erwartet: keine Meldung
```

Testprojekte (zwei eigenständige Projekte, getrennte Namen, kein gemeinsamer Verzeichnisname):

| Projekt | Ordner | `-p` | Dienste |
|---|---|---|---|
| `tp-home` | `/home/dpadmin/dockpit-abnahme/tp-home` | `tp-home` | `web` (läuft), `job` mit `env_file` `./job.env` (Langform, `format: raw`), zweitem `env_file` `../../compose/secrets/job-secret.env` und relativem Bind `./data:/data` |
| `tp-tmp` | `/tmp/dockpit-abnahme/tp-tmp` | `tp-tmp` | `web` (läuft), `job` mit projektlokaler `./job.env` (Langform, `format: raw`) und relativem Bind `./data:/data` |

```bash
cd /home/dpadmin/dockpit-abnahme/tp-home && docker compose -p tp-home up -d    # als dpadmin (Gruppe docker) oder mit sudo
docker rm -f "$(docker compose -p tp-home ps -aq job)"     # Dienst job ohne Container; web läuft weiter
cd /tmp/dockpit-abnahme/tp-tmp && docker compose -p tp-tmp up -d
docker rm -f "$(docker compose -p tp-tmp ps -aq job)"
```

Hinweis: `docker compose` liest `env_file` clientseitig; die Dateien sind `0600` und gehören `dpadmin`. `compose up` daher
als `dpadmin` (Gruppe `docker`) oder mit `sudo docker compose` ausführen.

Erwartet: Beide Projekte erscheinen in der Oberfläche unter **Nicht von Dockpit verwaltet**; `job` hat keinen Container,
`web` läuft. Der Pfad `../../compose/secrets/…` zeigt von `tp-home` nach `/home/dpadmin/compose/secrets/…`.

- [ ] Debian 13 – Ergebnis: offen · Messwert (`policy rejected`-Zähler): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (`policy rejected`-Zähler): · Bemerkung:

**4.11.a `/home` und Host-Lesepfad (`tp-home`)**

In der Oberfläche `tp-home` **Importieren** (Verwaltungszugriff, YAML des Projekts hochladen). Erwartet: Der Dienst `web`
wird aus Docker-Inspect aufgelöst. Der Dienst `job` wird über den Projektordner vom Host gelesen (`/home` ist im Helper
schreibgeschützt sichtbar): die Werte aus `./job.env` und die relative Bind-Quelle stehen im Entwurf, kein
`required_missing`. Die Dummy-Werte im Entwurf sind der Beleg für den Host-Lesepfad.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

**4.11.b `/tmp` unsichtbar (`tp-tmp`)**

`tp-tmp` importieren. Erwartet: `web` wird aus Docker-Inspect aufgelöst, für `job` meldet der Import `required_missing`,
weil der Helper `/tmp` nicht sieht (`PrivateTmp`).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

**4.11.c `secretRoot` im Owner-Home**

Beim Import von `tp-home` (4.11.a) kommt das zweite `env_file` (`../../compose/secrets/job-secret.env`) aus der
`secretRoot` `/home/dpadmin/compose/secrets`. Erwartet: Die Dummy-Werte daraus stehen im Entwurf; das Audit
`stack_import` (`/var/log/dockpit/audit.log` bzw. `sudo journalctl -u dockpitd --no-pager | grep stack_import`) zeigt
`env_files_secret > 0`, ohne Pfade und Inhalte.

- [ ] Debian 13 – Ergebnis: offen · Messwert (`env_files_secret`): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (`env_files_secret`): · Bemerkung:

**4.11.d Außerhalb von Projekt und `secretRoot`**

Eine Kopie des YAML von `tp-home` mit einem `env_file` mit absolutem Pfad bzw. Ziel außerhalb von Projektordner und
`secretRoot` hochladen. Erwartet: Befund `env_file_outside_project`. Die Kurzform `env_file: .env` ergibt
`invalid_value`.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

**4.11.e Aufräumen dieses Schritts**

```bash
cd /
docker compose -p tp-home down; docker compose -p tp-tmp down
sudo cp -a /root/container-policy.json.abnahme-411.bak /etc/dockpit/container-policy.json
sudo systemctl restart dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | grep -c 'policy rejected'     # erwartet: 0
```

Importierte Stacks bleiben bestehen (kein `discard`, `409 stack_deployed`). Die VM wird am Ende des **gesamten
Durchlaufs** verworfen oder auf den Snapshot zurückgesetzt, nicht schon hier (5 und 7 folgen auf derselben VM).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

---

## 5. SMART (SATA und NVMe) und Härtung der Helper-Unit

Quellen: ROADMAP „Packaging/Helper-Härtung“ (K1, K2), R2, API.md `GET /v1/drives/smart`, `packaging/dockpit-helper.service`.

Die Unit setzt unter anderem `CapabilityBoundingSet=` mit `CAP_SYS_RAWIO` (SATA) und `CAP_SYS_ADMIN` (NVMe),
`DevicePolicy=closed`, `DeviceAllow=block-sd r`, `block-blkext r`, `char-nvme r`, `RestrictAddressFamilies=AF_UNIX AF_NETLINK`
und `SystemCallFilter=~@mount`. Unterstützt sind laut Whitelist nur `/dev/sdX` und `/dev/nvmeXnY`; `vd*`, `xvd*`,
`mmcblk*` bleiben `unknown`. Die VM braucht daher einen emulierten SATA/SCSI-Datenträger (`sd*`) und einen
NVMe-Datenträger (je nach Hypervisor z. B. ein NVMe-Gerät mit SMART-Log). Beides gehört in den Kopf (Platten).
Ohne vom Hypervisor bereitgestellte Laufwerksdaten bleibt SMART `unknown` (INSTALL.md); das ist dann **kein**
Befund, sondern eine Einschränkung der VM, die im Feld „Bemerkung“ steht.

**Vergleichswert (ROADMAP R2/K1/D7):** Offline-Expositionswert **4,5** für `dockpit-helper` (`systemd-analyze security
--offline=yes` unter systemd 255, Testpakete `0.2.3+review.1` und `0.0.0+d7.test`) und **1,3** für `dockpitd`. Die
K1-Härtung steht seit `51cfed2` (2026-11-27) in der Unit, die D7-Messung vom 2026-12-03 enthält sie also bereits,
`CAP_SYS_ADMIN` inbegriffen. Die Roadmap führt keinen Laufzeitwert; R2 verlangt ihn „vorher und nachher“.

### 5.1 `systemd-analyze security dockpit-helper.service` (Laufzeit und offline)

```bash
systemd-analyze --version | head -1
sudo systemctl status dockpit-helper --no-pager | head -5
systemd-analyze security dockpit-helper.service --no-pager | tail -5          # Laufzeitwert: "Overall exposure level"
systemd-analyze security --offline=yes /lib/systemd/system/dockpit-helper.service --no-pager | tail -3    # Offline-Wert
systemd-analyze security dockpitd.service --no-pager | tail -3
```

Erwartet: Beide Aufrufe liefern einen „Overall exposure level“. Der Vergleichswert 4,5 (Helper) und 1,3 (`dockpitd`)
gilt für systemd 255. Jede Abweichung nach oben ist ein Befund an Elena; `CAP_SYS_ADMIN` ist im Vergleichswert bereits
enthalten. Auf den VMs werden Offline- und Laufzeitwert **je Distribution mit der systemd-Version** (Debian 13 = 257,
Debian 12 = 252) als **neue Basislinie** festgehalten, denn die Bewertung der Direktiven hängt von der systemd-Version
ab. Für R2 zusätzlich der Wert „vorher“ (Zustand vor Aktivierung der Unit-Härtung, falls ein Vorgängerpaket zur
Verfügung steht) und „nachher“. ST-T-47 („unverändert“) heißt: Offline-Wert auf dem Build-Rechner (systemd 255) gleich 4,5.

- [ ] Debian 13 – Ergebnis: offen · Messwert (systemd-Version; Laufzeit / offline; Vergleich 4,5 und dockpitd 1,3): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (systemd-Version; Laufzeit / offline; Vergleich 4,5 und dockpitd 1,3): · Bemerkung:

### 5.2 Ohne `smartmontools` (Verhalten)

Voraussetzung: 1.4 (ohne Recommends installiert) oder `sudo apt remove smartmontools`.

```bash
test -x /usr/sbin/smartctl; echo "smartctl vorhanden: $?"
curl -ksS -b "$JAR" https://127.0.0.1:8443/api/system/drives | head -c 600
sudo journalctl -u dockpit-helper -b --no-pager | tail -20
```

Erwartet (API.md): Fehlt `/usr/sbin/smartctl`, liefert der Helper eine leere Map. `smart` ist `"unknown"` für alle
Laufwerke, die Temperatur kommt weiter aus hwmon, falls vorhanden. Dashboard und Laufwerksliste funktionieren, keine
Fehlerflut im Helper-Journal.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 5.3 Mit `smartmontools`, SATA und NVMe

```bash
sudo apt install smartmontools
lsblk -d -o NAME,TYPE,TRAN,MODEL
sudo smartctl -j -H -A -- /dev/sda | head -30                 # Referenz, direkt als root, ohne Sandbox
sudo smartctl -j -H -A -- /dev/nvme0n1 | head -30
sleep 65                                                     # Cache des Helpers: 60 s
curl -ksS -b "$JAR" https://127.0.0.1:8443/api/system/drives
sudo journalctl -u dockpit-helper -b --no-pager | tail -20
```

Erwartet: `smart` ist für das SATA- und das NVMe-Gerät `passed` oder `failed` (nicht `unknown`), sofern die
Referenz mit `smartctl` als root dasselbe liefert. `temperatureC` erscheint im Bereich −40…150 °C, falls
`smartctl` eine Temperatur liefert. Das API enthält keine Seriennummer, WWN oder Rohattribute. Messwert:
`smart`/`temperatureC` je Gerät.

- [ ] Debian 13 SATA (`/dev/sd…`) – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 13 NVMe (`/dev/nvme…n…`) – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 SATA (`/dev/sd…`) – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 NVMe (`/dev/nvme…n…`) – Ergebnis: offen · Messwert: · Bemerkung:

### 5.4 Die Härtung blockiert SMART nicht

Prüft, dass die Werte aus 5.3 **mit** aktiver Sandbox zustande kommen und die Rechte tatsächlich gesetzt sind.

```bash
PID=$(systemctl show -p MainPID --value dockpit-helper)
sudo systemctl show dockpit-helper -p DevicePolicy -p DeviceAllow -p CapabilityBoundingSet -p RestrictAddressFamilies -p SystemCallFilter
sudo grep -E '^(Cap(Bnd|Eff)|Seccomp)' "/proc/$PID/status"
sudo capsh --decode="$(sudo awk '/^CapBnd/ {print $2}' /proc/$PID/status)"
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'operation not permitted|permission denied|EPERM|EACCES' | tail
```

Gegenprobe mit **allen** Sandbox-Eigenschaften der Unit, **ausschließlich auf der Wegwerf-VM** (Eigenschaften aus
`packaging/dockpit-helper.service`; bei Änderungen der Unit nachziehen):

```bash
PROPS=(-p NoNewPrivileges=yes -p UMask=0077 -p PrivateTmp=yes -p ProtectHome=tmpfs -p BindReadOnlyPaths=-/home
  -p ProtectSystem=strict -p ReadWritePaths=/etc -p ProtectKernelTunables=yes -p ProtectKernelModules=yes
  -p ProtectKernelLogs=yes -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes
  -p RestrictRealtime=yes -p RestrictNamespaces=yes -p LockPersonality=yes -p MemoryDenyWriteExecute=yes
  -p SystemCallArchitectures=native -p 'SystemCallFilter=~@mount' -p SystemCallErrorNumber=EPERM
  -p 'RestrictAddressFamilies=AF_UNIX AF_NETLINK' -p DevicePolicy=closed
  -p 'DeviceAllow=block-sd r' -p 'DeviceAllow=block-blkext r' -p 'DeviceAllow=char-nvme r'
  -p 'CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER CAP_SETUID CAP_SETGID CAP_AUDIT_WRITE CAP_SYS_RAWIO CAP_SYS_ADMIN')
sudo systemd-run --wait --pipe --collect "${PROPS[@]}" /usr/sbin/smartctl -j -H -A -- /dev/sda
sudo systemd-run --wait --pipe --collect "${PROPS[@]}" /usr/bin/mount -o remount,rw /home
```

Erwartet: `CapBnd` enthält `cap_sys_rawio` und `cap_sys_admin`, `Seccomp: 2` (Filter aktiv), `DevicePolicy=closed` mit
den drei `DeviceAllow`-Zeilen. Im Helper-Journal keine `EPERM`/`EACCES`-Meldungen beim SMART-Lesen. Die Ausgabe der
ersten Gegenprobe stimmt mit der Referenz als root überein (Gesundheit und Temperatur). Der zweite Aufruf
(`mount -o remount,rw /home`) scheitert mit `Operation not permitted` (EPERM): `CAP_SYS_ADMIN` hebt die Mount-Sandbox
dank `SystemCallFilter=~@mount` nicht auf. Zeigt die VM trotz erfüllter Voraussetzungen `unknown`, `smartctl` als root
aber gültige Werte, ist die Härtung die Ursache; das ist ein Befund (`nicht ok`) für Lars.

Hinweis: `nsenter -t "$PID" -m` (siehe 5.5) läuft als voller root ohne Seccomp-Filter. Er belegt nur, dass der
Bind-Mount von `/home` schreibgeschützt ist, nicht dass die Sandbox einen Remount verhindert.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 5.5 R2 – Prüfpunkte der gehärteten Unit mit `/home` (Debian 13, danach Debian 12)

Quelle: ROADMAP R2 (Helper-Unit mit `/home`, Spec Container-Bearbeitung §8). Alle Befehle auf der Wegwerf-VM.

```bash
PID=$(systemctl show -p MainPID --value dockpit-helper)
sudo nsenter -t "$PID" -m ls /home                         # Heimatverzeichnisse, einschließlich Untermount
sudo nsenter -t "$PID" -m ls -A /root                      # leer
sudo nsenter -t "$PID" -m sh -c 'touch /home/.dockpit-probe'    # erwartet: Read-only file system (EROFS)
findmnt -T /home                                           # Untermount (falls /home eigenes Dateisystem), hier ebenso EROFS prüfen
```

Erwartet: `/home` ist im Namespace des Helpers sichtbar, `/root` ist leer, Schreiben unter `/home` scheitert mit
`EROFS` (der Bind-Mount ist schreibgeschützt), auch auf einem separaten `/home`-Dateisystem. Die Standard-Policy mit `/home` (`bindRoots`) ist noch nicht auf
einer VM geprüft: ein Container mit Bind-Quelle unter `/home/<benutzer>/…` lässt sich in der Vorschau prüfen
(Bearbeiten, Vorschau, Apply, erzwungener Rollback).
Debian 12 prüft diese Punkte zum ersten Mal; sonst bleibt der Teststatus in `INSTALL.md` „nicht geprüft“.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

---

## 6. Zielserver: `secretRoots` und Log-Meldungen

Eigene Datei mit eigenem Kopf und eigenen Regeln: **[ABNAHME-ZIELSERVER.md](ABNAHME-ZIELSERVER.md)**. Der Zielserver ist
produktiv. Dort laufen nur lesende Prüfungen, die Laufzeit-Fälle der `secretRoots` mit Testordnern und die
Log-Meldungen nach einem Neustart. Der Import selbst (Compose-Projekt, `env_file`, `/home`, `/tmp`, Owner-Home) wird
auf den VMs geprüft, siehe 4.11.

- [ ] Zielserver durchlaufen – Ergebnis: offen · Datum, Tester: · Bemerkung:

---

## 7. Sicherheits-Gate (nur Wegwerf-VM)

Für Elenas Freigabe (`security-standards` §14). Die Schritte laufen auf **Wegwerf-VMs** (Debian 13, danach Debian 12)
und nie auf dem Zielserver. Namen der Testkonten siehe Abschnitt 2.

### 7.1 Socket-Rechte

```bash
sudo stat -c '%U:%G %a %n' /run/dockpit /run/dockpit/helper.sock
```

Erwartet: `root:dockpit 750 /run/dockpit` und `root:dockpit 660 /run/dockpit/helper.sock`.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 7.2 Peer-Prüfung (`SO_PEERCRED`) am Helper-Socket

```bash
id dpnone                                  # Ausgangszustand: nicht in der Gruppe dockpit
# a) Benutzer ohne Gruppe dockpit
sudo -u dpnone curl -sS --unix-socket /run/dockpit/helper.sock http://h/v1/drives/smart; echo "curl exit: $?"
# b) dpnone vorübergehend in die Gruppe dockpit
sudo usermod -aG dockpit dpnone
sudo -u dpnone curl -sS -w '\nHTTP %{http_code}\n' --unix-socket /run/dockpit/helper.sock http://h/v1/drives/smart
# c) root (UID 0 ist nicht die erwartete UID des Web-Dienstes)
sudo curl -sS -w '\nHTTP %{http_code}\n' --unix-socket /run/dockpit/helper.sock http://h/v1/drives/smart
# d) Gegenprobe: der Web-Dienst selbst
sudo -u dockpit curl -sS -w '\nHTTP %{http_code}\n' --unix-socket /run/dockpit/helper.sock http://h/v1/drives/smart
# Rückbau
sudo gpasswd -d dpnone dockpit
id dpnone                                  # dockpit ist nicht mehr in der Gruppenliste
```

Erwartet: a) scheitert schon beim Verbinden; Kriterium ist der curl-Exit-Code (meist `7`, „Couldn't connect“, nicht
`0`), die Meldung kann `Permission denied` lauten. b) `403 forbidden` (Gruppe reicht nicht, die UID wird geprüft).
c) `403 forbidden`, auch für root. d) Antwort des Helpers (`200`, `smart`-Map, ggf. leer). Nach dem Rückbau ist
`dpnone` nicht mehr in der Gruppe `dockpit`.

- [ ] Debian 13 – Ergebnis: offen · Messwert (curl exit): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (curl exit): · Bemerkung:

### 7.3 Audit je privilegierter Operation

Reihenfolge (die Sperren zuletzt): `elevate_blocked` und `login_blocked` brauchen mehr als 5 Fehlversuche und lösen eine
Sperre von 15 min aus. Deshalb zuerst alle anderen Aktionen, dann die Sperren (2.4).

1. Ersteinrichtung im **Browser** mit falschem und richtigem Code. Das geht nur vor der Einrichtung: **bei 2.1 ausführen** und die
   Einträge hier nachtragen (oder eine frische VM verwenden). `sudo dockpit-helper add-admin` schreibt
   `helper_add_admin` ins Journal; prüfen mit `journalctl -t dockpit-helper _UID=0`.
2. Fehlgeschlagene Anmeldung und fehlgeschlagene Erhöhung (falsches Passwort).
3. Container starten, stoppen, neu starten (auch einen Fehlerfall).
4. Container-Entfernen (Vorschau und Ausführung), Stack bereitstellen (`apply`), Stack-Discard (Vorschau und Ausführung).
5. Zuletzt: 6 Fehlversuche für Login und für Erhöhung (Sperre).

```bash
sudo ls -l /var/log/dockpit/audit.log                                     # erwartet: 0600 dockpit
sudo grep -E 'login_failed|login_blocked|elevate_failed|elevate_blocked|setup_|docker_(start|stop|restart|remove|stack_)' \
  /var/log/dockpit/audit.log | tail -60
sudo journalctl -u dockpit-helper --no-pager | grep -E 'helper_(docker_|setup)' | tail -30
# Gegenprobe: weder Passwort noch Setup-Code noch Env-Wert im Log (NICHT grep "$PW": das legt es in argv ab)
umask 077; LOG=$(mktemp); sudo journalctl -u dockpitd -u dockpit-helper --no-pager > "$LOG"
read -rs PW
sudo grep -c -F -f /dev/stdin /var/log/dockpit/audit.log <<<"$PW"         # erwartet: 0
grep -c -F -f /dev/stdin "$LOG" <<<"$PW"                                  # erwartet: 0
unset PW; rm -f "$LOG"
```

Dieselbe Gegenprobe mit dem Setup-Code und mit einem Dummy-Env-Wert aus einem Teststack (je über `read -rs`).

Erwartete Einträge:

| Quelle | Einträge |
|---|---|
| `dockpitd` (`audit.log`, Journal) | `docker_start`, `docker_stop`, `docker_restart` (Fehlerfälle mit Suffix `_failed`), `docker_start_unverified`; `docker_remove_preview`, `docker_remove`; `docker_stack_apply_start`, `docker_stack_apply_end`, `docker_stack_discard_preview`, `docker_stack_discard`; `setup_admin_created`, `setup_bad_code`, `setup_blocked`, `setup_error`; `login_failed`, `login_blocked`, `elevate_failed`, `elevate_blocked` |
| Helper-Journal | `helper_docker_start`, `helper_docker_stop`, `helper_docker_remove_preview`, `helper_docker_remove_start`, `helper_docker_remove`, `helper_setup` |

Je Operation ein Eintrag mit Benutzer, Aktion und Ergebnis. Fehlende Einträge (und ob sie im Log anders heißen) in der
Bemerkung festhalten. Die Zähler der Gegenprobe sind `0`.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 7.4 Geheimnisse

```bash
sudo stat -c '%U:%G %a %n' /var/lib/dockpit/tls/key.pem
sudo stat -c '%U:%G %a %n' /run/dockpit/setup-code          # vor der Ersteinrichtung
sudo ls /run/dockpit/setup-code 2>&1                         # nach der Ersteinrichtung (bis zu 60 s warten)
```

Erwartet: `key.pem` mit Besitzer `dockpit:dockpit` und Modus `600`. `setup-code` vor der Einrichtung `root:… 600`,
**nach** der Einrichtung entfernt (`No such file or directory`); der Zustand „vor der Einrichtung“ lässt sich nur bei 2.1 (oder auf frischer VM) prüfen; das Verschwinden kann bis zu 60 s verzögert sein.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 7.5 Prozess und Transport

```bash
ps -o user= -C dockpitd                                           # erwartet: dockpit
grep CapEff "/proc/$(pgrep -x dockpitd)/status"                   # erwartet: 0000000000000000
sudo ss -tlnp                                                     # erwartet: Dockpit nur auf 8443 (TLS)
sudo ss -tlnp | grep -E ':237[56]'                                # erwartet: leer
systemctl cat docker.service | grep -c 'tcp://'                   # erwartet: 0 (ExecStart ohne tcp://)
sudo grep -s hosts /etc/docker/daemon.json                        # erwartet: kein tcp://
```

Erwartet wie jeweils angegeben: `dockpitd` läuft als `dockpit`, ohne wirksame Capabilities, Docker lauscht nicht per TCP
(kein Port 2375/2376).

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 7.6 Web-Schutz (CSRF, Origin, Cookie, Header, Logout)

```bash
umask 077; rm -f "${JAR:-}"; HDR=$(mktemp); BODY=$(mktemp); JAR=$(mktemp)
read -rs PW                                                         # Passwort von dpadmin
printf '{"username":"dpadmin","password":"%s"}' "$PW" | curl -ksS -D "$HDR" -o "$BODY" -c "$JAR" \
  -H 'Content-Type: application/json' --data @- https://127.0.0.1:8443/api/auth/login
unset PW
grep -i '^set-cookie' "$HDR"                                        # Cookie-Attribute (der Jar speichert sie nicht)
CSRF=$(sed -n 's/.*"csrfToken":"\([^"]*\)".*/\1/p' "$BODY")           # frisches Token aus dieser Anmeldung, nicht aus 2.2

# (i) gültiges Token + fremde Origin: Origin-Prüfung isoliert
curl -ksS -o /dev/null -w '(i) fremde Origin: HTTP %{http_code}\n' -b "$JAR" -H "X-CSRF-Token: $CSRF" \
  -H 'Origin: https://evil.example' -X POST https://127.0.0.1:8443/api/auth/drop-elevation
# (ii) gültiges Token + Sec-Fetch-Site: cross-site
curl -ksS -o /dev/null -w '(ii) cross-site: HTTP %{http_code}\n' -b "$JAR" -H "X-CSRF-Token: $CSRF" \
  -H 'Sec-Fetch-Site: cross-site' -X POST https://127.0.0.1:8443/api/auth/drop-elevation
# (iii) kein und falsches Token
curl -ksS -o /dev/null -w '(iii) ohne Token: HTTP %{http_code}\n' -b "$JAR" -X POST https://127.0.0.1:8443/api/auth/drop-elevation
curl -ksS -o /dev/null -w '(iii) falsches Token: HTTP %{http_code}\n' -b "$JAR" -H 'X-CSRF-Token: falsch' \
  -X POST https://127.0.0.1:8443/api/auth/drop-elevation
# Kontrolle: gültiges Token, kein Origin-/Fetch-Header
curl -ksS -o /dev/null -w 'Kontrolle gültig: HTTP %{http_code}\n' -b "$JAR" -H "X-CSRF-Token: $CSRF" \
  -X POST https://127.0.0.1:8443/api/auth/drop-elevation
# Sicherheits-Header
curl -ksSI https://127.0.0.1:8443/
# (iv) Logout mit gültigem Token, danach das alte Cookie weiterverwenden
curl -ksS -o /dev/null -w 'Logout: HTTP %{http_code}\n' -b "$JAR" -H "X-CSRF-Token: $CSRF" -X POST https://127.0.0.1:8443/api/auth/logout
curl -ksS -o /dev/null -w '(iv) nach Logout: HTTP %{http_code}\n' -b "$JAR" https://127.0.0.1:8443/api/auth/me
rm -f "$HDR" "$BODY" "$JAR"
```

Optional: das CSRF-Token nicht in `argv`, sondern über eine Headerdatei (`printf 'X-CSRF-Token: %s\n' "$CSRF" > "$HF"`,
dann `curl -H @"$HF"`, `HF` wie `HDR` per `mktemp` unter `umask 077` und am Ende löschen). Nicht auf der
`curl`-Version der VM geprüft; ohne Unterstützung bleibt `-H "X-CSRF-Token: …"` (das Token endet mit dem Logout).

Erwartet: `Set-Cookie: dockpit_session=…` mit `HttpOnly`, `Secure` und `SameSite=Strict`. (i) `403`, (ii) `403`, (iii) `403` für
fehlendes und für falsches Token; die Kontrolle mit gültigem Token ergibt `200`, sonst sind (i) bis (iii) nicht
aussagekräftig. Die Header laut API.md („Sicherheits-Header“) sind vorhanden (`Content-Security-Policy`,
`X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`, `Cross-Origin-Opener-Policy`, `X-Frame-Options`,
`Strict-Transport-Security`). (iv) Logout `204`, danach das alte Cookie `401`. Die Kontrolle läuft vor dem Logout und
beendet nur die Erhöhung.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 7.7 Destruktive Aktionen: Namensbestätigung

In der Oberfläche oder per API mit den Feldern `confirmNonce` (aus der jeweiligen Vorschau) und `confirmName` (falscher
Name): Stack-Apply (Namensprüfung `stack_executor.go`), Discard (Nonce aus `StackDiscardPreview.confirmNonce`,
`stack_discard.go`) und Entfernen eines Containers mit **falsch** eingegebenem Namen bestätigen.

Erwartet: jeweils `403` mit `denied`, die Aktion wird nicht ausgeführt, und im Audit steht der abgelehnte Versuch
(`outcome` `denied`). Mit richtigem Namen wird die Aktion ausgeführt.

- [ ] Debian 13 – Ergebnis: offen · Messwert: · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert: · Bemerkung:

### 7.8 Policy-Formfehler lehnen die ganze Policy ab

Nur auf der VM. Die Sicherung aus diesem Schritt gilt auch für 7.9 (dort wird sie zurückgespielt).

```bash
sudo cp -a /etc/dockpit/container-policy.json /root/container-policy.json.abnahme.bak
# je Zeile der Tabelle einen ungültigen secretRoots-Eintrag in die Policy schreiben, dann:
sudo systemctl restart dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'policy rejected|secret root'
# nach der Tabelle:
sudo cp -a /root/container-policy.json.abnahme.bak /etc/dockpit/container-policy.json
sudo systemctl restart dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | grep -c 'policy rejected'       # erwartet: 0
```

Erwartet für jede Zeile: `container edit and image pull disabled: policy rejected` im Helper-Journal, **nicht** nur
eine einzelne verworfene Wurzel. Die Funktionen sind insgesamt aus, mit diesen Fehlercodes:

| Funktion | Erwartet |
|---|---|
| Bearbeiten und Anlegen | `404 edit_unsupported` |
| Entfernen | `503 remove_unavailable` |
| Stacks | `503 stack_unavailable` |
| Image-Pull | Die Pull-Routen bleiben registriert: `GET /api/docker/images/pull/config` ergibt `200` mit `"enabled": false` und `"reason": "unavailable"`; ein Pull-Start ergibt `422 pull_unsupported` |

Nach dem Zurückspielen und Neustart arbeiten sie wieder.

| Testeintrag (Pfadform) | Erwartung | Ergebnis Debian 13 | Ergebnis Debian 12 |
|---|---|---|---|
| `/srv` oder `/mnt` oder `/home` oder `/home/<benutzer>` (zu flach) | Policy abgelehnt | offen | offen |
| Pfad mit Punkt-Segment unter `/home` (`/home/<benutzer>/.secrets`) | Policy abgelehnt | offen | offen |
| Pfad unter `/var/lib` | Policy abgelehnt | offen | offen |
| zwei Wurzeln, eine in der anderen | Policy abgelehnt | offen | offen |

- [ ] Debian 13 – Ergebnis: offen · Messwert (Fehlercodes): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (Fehlercodes): · Bemerkung:

### 7.9 Owner-Home auf der VM: `0775` und `0755`

**Setzt die Sicherung aus 7.8 voraus** (`/root/container-policy.json.abnahme.bak`). Auf der VM mit Testbenutzer
`dpadmin` (Mitglied von `sudo`), `secretRootOwners: ["dpadmin"]` und `secretRoots` auf `/home/dpadmin/compose/secrets`
(Ordner und Dummy-Dateien dort anlegen):

```bash
MODE=$(stat -c '%a' /home/dpadmin); echo "Ausgangsmodus: $MODE"     # festhalten (laut adduser.conf hier 0750; auf Debian 12/13 nicht geprüft)
sudo chmod 0775 /home/dpadmin
sudo systemctl restart dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | grep -i 'secret root'       # erwartet: verworfen, mit Grund
sudo chmod 0755 /home/dpadmin
sudo systemctl restart dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'secret root|policy rejected'   # erwartet: keine Meldung
sudo chmod "$MODE" /home/dpadmin                                               # ursprünglichen Modus zurückstellen
sudo cp -a /root/container-policy.json.abnahme.bak /etc/dockpit/container-policy.json
sudo systemctl restart dockpit-helper
```

Erwartet: Mit `0775` verwirft der Helper die Wurzel, mit `0755` bleibt sie gültig (INSTALL.md „Ubuntu“). Danach sind
Modus und Policy wie vorher.

- [ ] Debian 13 – Ergebnis: offen · Messwert (Ausgangsmodus): · Bemerkung:
- [ ] Debian 12 – Ergebnis: offen · Messwert (Ausgangsmodus): · Bemerkung:

---

## 8. Secrets-Ordner (nur Wegwerf-VM)

Quelle: [specs/stack-folders.md](specs/stack-folders.md) §14, [INSTALL.md](INSTALL.md#secrets-ordner-aus-der-oberfläche-allowuisecretroots).
Debian 12 ist ungeprüft und für P4 vorerst ausgenommen. Bereits bestandene Nachweise stehen in der
[ROADMAP](ROADMAP.md) („VM-Nachweise“).

### 8.1 SF-T-16 mit installiertem Helper

Anleitung: [vm/sf-t-16-24.md](vm/sf-t-16-24.md). Zusätzlich in der Oberfläche mit installiertem Paket Ordner anlegen
und Rechte korrigieren, mit `/home` als eigenem Dateisystem. Danach keine Unit-Reste. Zusätzlich die
`InaccessiblePaths` mit abweichenden Sockets prüfen. Die Unit lebt zu kurz für eine Abfrage, deshalb wird der
Aufruf `StartTransientUnit` mitgeschnitten.

1. `sudo ln -s /run/docker.sock /run/docker-alt.sock`
2. In `/etc/default/dockpit` an `DOCKPIT_HELPER_ARGS` anhängen: `--socket /run/dockpit/alt.sock --docker-socket /run/docker-alt.sock`,
   an `DOCKPIT_ARGS`: `-helper-socket /run/dockpit/alt.sock`. Dann `sudo systemctl restart dockpit-helper dockpitd`.
3. Mitschnitt starten, in der Oberfläche einen Ordner anlegen, mit Strg-C beenden:

```bash
sudo sh -c 'umask 077; busctl monitor org.freedesktop.systemd1 > /root/dockpit-bus.log'
sudo grep -A8 '"InaccessiblePaths"' /root/dockpit-bus.log
```

Erwartet: `-/run/docker.sock`, `-/run/dockpit`, `-/run/docker-alt.sock` und `-/run/dockpit/alt.sock`.
Danach `/etc/default/dockpit` zurücksetzen, beide Dienste neu starten, `sudo rm /run/docker-alt.sock /root/dockpit-bus.log`.

- [ ] Debian 13 – Ergebnis: offen · Messwert (`InaccessiblePaths`): · Bemerkung:

### 8.2 Paketierung (P5, SF-T-17)

```bash
lintian --profile debian --fail-on error,warning "$PAKET"
sudo apt install "$PAKET"            # Empfehlung default-dbus-system-bus | dbus-system-bus wird aufgelöst
man 8 dockpit-helper
```

Dazu SF-T-17 (Upgrade mit unveränderter und geänderter Policy, Downgrade, Purge; Spec §4.3) und das Verhalten ohne
System-D-Bus: Prüfen und Freigeben gehen, Anlegen und Korrigieren fehlen.

- [ ] Debian 13 – `lintian`, `apt install`, `man`: Ergebnis: offen · Bemerkung:
- [ ] Debian 13 – SF-T-17: Ergebnis: offen · Bemerkung:
- [ ] Debian 13 – ohne D-Bus: Ergebnis: offen · Bemerkung:

---

## Abschluss

| Feld | Eintrag |
|---|---|
| Debian 13 komplett durchlaufen (Datum, Tester) | |
| Debian 12 komplett durchlaufen (Datum, Tester) | |
| Zielserver durchlaufen (Datum, Tester; Protokoll in [ABNAHME-ZIELSERVER.md](ABNAHME-ZIELSERVER.md)) | |
| Befunde (Nummer, Schritt, Beschreibung, Zuständiger) | |
| Elena-Freigabe der Ergebnisse (Datum) | |
| ROADMAP/INSTALL „Teststatus“ aktualisiert (Lukas, Datum) | |
