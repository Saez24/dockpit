# Abnahmeprotokoll Zielserver (Vorlage)

> Stand 2026-12-17: Der Zielserver wird ein Debian-Server (Umstieg von Unraid, siehe ROADMAP „Abgrenzung zu Cockpit“). Die Unraid-Hinweise und Schritt 6b gelten nur noch für den bisherigen Server und entfallen, sobald der Umstieg vollzogen ist.

Dieses Dokument ist eine **Vorlage zum Ausfüllen** für den **echten Zielserver**. Es ist getrennt vom VM-Protokoll
[ABNAHME.md](ABNAHME.md) und hat eigene Regeln. Es enthält keine Ergebnisse; jedes Ergebnisfeld steht auf `offen`, bis
jemand den Schritt ausgeführt und mit Datum belegt hat.

Bezug: [ROADMAP.md](ROADMAP.md) („Offen (c)“, „Nächste Schritte 2 (g)“), INSTALL.md
[Import mit `env_file` und `secretRoots`](INSTALL.md#import-mit-env_file-und-secretroots).

## Regeln für den Zielserver

- Der Zielserver ist produktiv. **Der Stack-Import selbst wird hier nicht ausgeführt.** Ein Import legt ein Compose-Projekt
  mit Containern voraus, und importierte Stacks lassen sich nie verwerfen (`409 stack_deployed`). Der Import mit
  `env_file`, `/home`, `/tmp` und Owner-Home läuft deshalb nur auf den Wegwerf-VMs (ABNAHME.md, 4.11).
- Hier laufen nur drei Arten von Schritten: **lesende** Prüfungen, **Laufzeit-Fälle der `secretRoots` mit Testordnern**
  und die **Log-Meldungen nach einem Neustart**.
- Schritte, die die Policy ändern, den Helper neu starten oder Rechte von Testordnern verändern, sind mit **ÄNDERND**
  markiert. Alle anderen Schritte sind lesend.
- Ein Neustart des Helpers hat Folgen (`dockpitd` hat `Requires=` auf den Helper): Sitzungen enden, laufende Jobs und Pulls
  werden nach 56 s abgebrochen. ÄNDERND-Schritte nur in einem **Wartungsfenster ohne laufende Jobs**.
- ÄNDERND-Schritte arbeiten ausschließlich mit **eigenen Testordnern** unter `/home/<admin>/dockpit-abnahme/…`
  (auf Unraid siehe Schritt 6b). Produktive Ordner, Env-Dateien und deren Rechte werden nie angefasst.
- Ins Protokoll gehören nur Fehlercodes und Gründe, **keine Pfade** (Platzhalter `<root1>`, `<root2>`) und keine
  Env-Werte.
- **Unraid** hat kein `systemd`/`journalctl`. Für Neustart des Helpers und Logquelle steht im Kopf, was der Tester
  einträgt; das ist hier **nicht belegt** und wird nicht erraten. Überall, wo unten `systemctl restart` oder
  `journalctl` steht, gilt auf Unraid der im Kopf eingetragene Weg.
- Ergebnis je Schritt: `ok`, `nicht ok` oder `offen` (Vorgabe). Abweichungen werden als Befund gemeldet und nicht
  passend gemacht.

## Kopf Zielserver

| Feld | Eintrag |
|---|---|
| Datum | |
| Tester | |
| Server (Hostname, Verwendung) | |
| Distribution und Version (`/etc/os-release`) | |
| Unraid-Version (falls zutreffend) | |
| Kernel (`uname -r`) | |
| Paketversion Dockpit | |
| Docker-Version | |
| `fs.protected_hardlinks` (`sysctl fs.protected_hardlinks`) | |
| Unraid: Neustart-Befehl des Helpers (vom Tester einzutragen, nicht belegt) | |
| Unraid: Logquelle der Helper-Meldungen (vom Tester einzutragen, nicht belegt) | |
| Wartungsfenster (von bis, keine laufenden Jobs bestätigt) | |
| Gesamtergebnis | offen |

## 1. Ausgangszustand (lesend)

```bash
sysctl fs.protected_hardlinks                     # erwartet: 1
systemctl show -p MainPID --value dockpit-helper
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'secret root|policy rejected' | tail
```

Zusätzlich den Host lesend erheben (nur Befunde festhalten, keine Pfade mit Geheimnissen):

```bash
findmnt -no FSTYPE,OPTIONS -T /home
getfacl -p /home /home/<admin>                 # Default-ACLs (Zeilen "default:") vorhanden?
getent -s files passwd <admin>                 # leer = Benutzer nicht aus lokalen Dateien (sssd/LDAP)
aa-status --enabled; echo "AppArmor: $?"       # bzw. getenforce (SELinux)
```

Auswertungsregel: Entspricht der Host der VM (lokales Dateisystem, Benutzer aus lokalen Dateien, keine Default-ACLs,
kein abweichendes Zugriffsmodell durch AppArmor/SELinux), gilt ROADMAP „Offen (c)“ und „Nächste Schritte 2 (g)“ mit
ABNAHME.md 4.11 und dieser Datei als erfüllt (Unraid ausgenommen). Weicht er ab (eigenes `/home`-Dateisystem wie
ZFS/NFS/Btrfs, Default-ACLs, sssd/LDAP-Benutzer, AppArmor/SELinux), bleibt der **Lesepfad auf dem echten Host offen**
bis zur geplanten Stufe „Prüfen“ des Verzeichnis-Assistenten (ROADMAP „Nächste Schritte“ 3, P1) und wird als Restrisiko
vermerkt (Lukas trägt es in die ROADMAP ein). 4.11 und die Log-Meldungen belegen nur die Prüfung beim Start auf der VM.

Erwartet: `fs.protected_hardlinks = 1`. Ausgangsbild der Log-Meldungen (nur Gründe, keine Pfade). Der Code prüft
`fs.protected_hardlinks` beim Start noch **nicht** (ROADMAP „Nächste Schritte“ 2 (c)); die Prüfung ist hier Handarbeit. Die
Policy wird nicht ausgegeben, damit keine Pfade ins Protokoll gelangen.

- [ ] Ergebnis: offen · Messwert (`protected_hardlinks`): · Bemerkung:

## 2. `/home` im Helper sichtbar (lesend)

```bash
PID=$(systemctl show -p MainPID --value dockpit-helper)
sudo nsenter -t "$PID" -m ls -ld /home /home/<admin>
sudo nsenter -t "$PID" -m ls -A /root
```

Erwartet (INSTALL.md „Grenzen“): `/home` ist im Namespace des Helpers sichtbar, `/root` ist leer. Der
Bind-Mount ist schreibgeschützt; das Schreiben wird hier **nicht** versucht (das prüft ABNAHME.md, 5.5, auf der VM).

- [ ] Ergebnis: offen · Messwert: · Bemerkung:

## 3. `/tmp` ist für den Helper nicht der Host-`/tmp` (lesend)

```bash
PID=$(systemctl show -p MainPID --value dockpit-helper)
sudo nsenter -t "$PID" -m ls -A /tmp | wc -l
ls -A /tmp | wc -l
```

Erwartet (INSTALL.md): `/tmp` ist durch `PrivateTmp` verdeckt, der Helper sieht ein eigenes `/tmp` (in der Regel leer). Der
Import eines Projekts unter `/tmp` (`required_missing`) wird auf der VM geprüft (ABNAHME.md, 4.11.b).

- [ ] Ergebnis: offen · Messwert (Anzahl Einträge Helper / Host): · Bemerkung:

## 4. ÄNDERND – Policy sichern, Testordner anlegen

```bash
sudo cp -a /etc/dockpit/container-policy.json /root/container-policy.json.abnahme.bak
sudo sha256sum /etc/dockpit/container-policy.json /root/container-policy.json.abnahme.bak
mkdir -p /home/<admin>/dockpit-abnahme/secrets     # eigener Testordner, nur Dummy-Dateien (Modus 0600)
```

Erwartet: Beide Prüfsummen sind gleich. Schritt 9 stellt die Policy wieder her.

- [ ] Ergebnis: offen · Messwert (Prüfsumme gleich ja/nein): · Bemerkung:

## 5. ÄNDERND – Owner-Home (`secretRootOwners`) mit Testordner

Voraussetzung: Admin-Benutzer `<admin>` ist Mitglied von `sudo` oder `wheel` (`id <admin>`), UID zwischen 1000 und
65533, Home `/home/<admin>`. Policy-Eintrag **nur für den Testordner** (zusätzlich zur bestehenden Policy):

```json
{ "secretRoots": ["/home/<admin>/dockpit-abnahme/secrets"], "secretRootOwners": ["<admin>"] }
```

```bash
id <admin>
namei -l /home/<admin>/dockpit-abnahme/secrets
ls -l /home/<admin>/dockpit-abnahme/secrets    # Dummy-Dateien <admin>, 0600, Linkzahl 1
getfacl -p /home/<admin>/dockpit-abnahme/secrets
sudo systemctl restart dockpit-helper          # Wartungsfenster
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'secret root|policy rejected'
```

Bei einem Home mit `0775` gilt statt der folgenden Erwartung die von 6a (Wurzel wird verworfen). Sonst erwartet:
`/` und `/home` gehören root. Ab `/home/<admin>` gehören Ordner root oder `<admin>` ohne Schreibrecht für Gruppe
und andere. Alle Dummy-Dateien gehören `<admin>`, `0600`, Linkzahl 1. Nach dem Neustart **keine** Meldung
`secret root dropped`, `secret root owner dropped` oder `policy rejected` für diesen Eintrag. Das tatsächliche Lesen
einer Env-Datei über einen Import prüft ABNAHME.md, 4.11.c, auf der VM.

Negativprobe (entfällt, wenn das Home schon `0775` hat: dann gilt die Erwartung aus 6a), **nur am Testordner**:
Gruppenschreibrecht setzen (`chmod g+w /home/<admin>/dockpit-abnahme/secrets`),
Helper neu starten, Meldung `secret root dropped` mit Grund festhalten, Recht zurücknehmen (`chmod g-w …`), Helper neu
starten und prüfen, dass die Meldung weg ist.

- [ ] Ergebnis: offen · Messwert: · Bemerkung:

## 6. Ubuntu-Home mit `0775` und Unraid `/mnt/user`

### 6a Ubuntu-Home mit `0775` (lesend, ÄNDERND nur über den Eintrag aus Schritt 5)

Nur auf einem Server mit Ubuntu-Standard-Home (`stat -c '%a %U:%G' /home/<admin>` zeigt `775`). Das Home wird **nicht**
verändert (die `0755`-Gegenprobe läuft auf der VM, ABNAHME.md 7.9).

```bash
stat -c '%a %U:%G' /home/<admin>
sudo journalctl -u dockpit-helper -b --no-pager | grep -i 'secret root'
```

Erwartet (INSTALL.md): Der Helper verwirft die Wurzel unter einem Home mit `0775` (`secret root dropped` bzw.
`secret root owner dropped`). Nur den Grund in die Bemerkung.

- [ ] Ergebnis (Home `0775`): offen · Messwert: · Bemerkung:

### 6b ÄNDERND – Unraid `/mnt/user`

Nur auf dem Unraid-Server. Referenz bleibt Debian. Ein Ordner **direkt** unter `/mnt/user` legt in Unraid eine neue
Freigabe an. Deshalb entweder einen Unterordner einer bestehenden **Testfreigabe** verwenden oder die angelegte
Freigabe danach in der Unraid-Oberfläche entfernen (am Gerät nicht geprüft, so zu behandeln).

```bash
mkdir -p /mnt/user/<testfreigabe>/dockpit-abnahme/secrets     # Unterordner einer bestehenden Testfreigabe
stat -c '%a %U:%G' /mnt/user /mnt/user/<testfreigabe>/dockpit-abnahme/secrets
# Policy-Eintrag secretRoots nur für diesen Testordner ergänzen, Helper im Wartungsfenster neu starten, Log prüfen
```

Erwartet (INSTALL.md „Grenzen“): Ordner unter `/mnt/user` gehören `nobody:users` mit `0777`. Eine `secretRoot` dort
besteht die Eigentümerprüfung nicht; der Helper verwirft sie beim Start mit `secret root dropped`. Das ist eine
Sicherheitsregel. Testordner und Policy-Eintrag danach entfernen (Schritt 9).

- [ ] Ergebnis (`secretRoot` unter `/mnt/user`, verworfen): offen · Messwert: · Bemerkung:

## 7. ÄNDERND – Laufzeit-Ablehnungen mit Testordnern

Nur Fälle, die der Helper zur Laufzeit **einzeln** verwirft. Testordner unter `/home/<admin>/dockpit-abnahme/`, je ein
Policy-Eintrag, Helper-Neustart im Wartungsfenster. Formfehler der Policy (zu flache Pfade, Punkt-Segmente,
`/var/lib`, ineinander liegende Wurzeln) gehören **nicht** hierher, sie lehnen die ganze Policy ab (ABNAHME.md 7.8, nur VM).

| Testordner | Erwartung | Ergebnis | Bemerkung (nur Grund) |
|---|---|---|---|
| Testordner mit Gruppenschreibrecht (`0775`) | `secret root dropped: untrusted path` | offen | |
| Testordner unter einem Sticky-Bit-Vorfahren (eigener Testordner mit `chmod +t`) | `secret root dropped: untrusted path` | offen | |

- [ ] Ergebnis: offen · Messwert: · Bemerkung:

## 8. Log-Meldungen nach Neustart

```bash
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'secret root|policy rejected' | tail -30
```

Erwartet: Für jeden verworfenen Testeintrag eine Zeile `secret root dropped` oder `secret root owner dropped` mit
Grund (z. B. `untrusted path`, `not an admin group member`, `invalid name`, `lookup failed`,
`uid outside the user range`, `home is not /home/<name>`); für gültige Einträge keine Meldung. Im Protokoll stehen nur
Grund und Datum, Pfade nur als `<root1>`, `<root2>`.

- [ ] Ergebnis: offen · Messwert: · Bemerkung:

## 9. ÄNDERND – Abschluss: Policy zurückspielen, Testordner abbauen

```bash
sudo cp -a /root/container-policy.json.abnahme.bak /etc/dockpit/container-policy.json
sudo sha256sum /etc/dockpit/container-policy.json      # gleich der Prüfsumme aus Schritt 4
sudo systemctl restart dockpit-helper                   # Wartungsfenster
sudo journalctl -u dockpit-helper -b --no-pager | grep -i -E 'policy rejected|secret root' | tail
rm -r /home/<admin>/dockpit-abnahme                     # nur der eigene Testordner
rm -r /mnt/user/<testfreigabe>/dockpit-abnahme          # nur Unraid: Testordner ausdrücklich entfernen (neu angelegte Freigabe in der Unraid-Oberfläche löschen)
sudo rm /root/container-policy.json.abnahme.bak
```

Erwartet: Prüfsumme wie in Schritt 4. Nach dem Neustart **kein** `policy rejected` und keine unerwartete
`secret root`-Meldung im Log. Es sind keine Entwürfe zu verwerfen, weil hier nicht importiert wird.

- [ ] Ergebnis: offen · Messwert (Prüfsumme gleich ja/nein): · Bemerkung:

## 10. Ressourcenverbrauch von Dockpit (lesend)

Ziel: so wenig Server-Ressourcen wie möglich. Die Werte sind **Obergrenzen**, Ergebnisse darunter sind besser. Maßgeblich
ist der Server, nicht der Browser. Referenzserver (Unraid, 2026-12-17): 8 Kerne, 29 GiB RAM, 18 laufende von 27 Containern,
Host zu 96 % im Leerlauf.

| Prozess | Zustand | Obergrenze |
|---|---|---|
| `dockpitd` | kein Zuschauer | 20 MB RSS, CPU nahe 0 |
| `dockpitd` | Dashboard offen | 30 MB RSS, unter 1 % eines Kerns |
| `dockpit-helper` | Container-Seite offen | 30 MB RSS, unter 1 % eines Kerns |
| Dockpit gesamt | Dashboard offen | unter 2 % eines Kerns, 60 MB RSS |

Jeweils 5 Minuten messen (Ruhe, Dashboard offen, Container-Seite offen). Unraid hat kein systemd, daher mit `ps`/`pidstat`:

```bash
for p in dockpitd dockpit-helper; do ps -C "$p" -o pid,rss,etimes,cputimes,comm; done   # vorher und nachher, CPU = Differenz von cputimes
pidstat -u -r -p "$(pgrep -d, -x 'dockpitd|dockpit-helper')" 5 60                        # falls sysstat vorhanden
```

Zusätzlich die Last des Docker-Daemons mit offener Container-Seite gegen die Ruhe vergleichen, denn dort entsteht bei den
Stats-Abfragen die meiste Arbeit: `ps -C dockerd -o pid,rss,cputimes`.

- [ ] Ergebnis: offen · Messwerte (RSS, CPU je Zustand, `dockerd`-Differenz): · Bemerkung:

## Abschluss

| Feld | Eintrag |
|---|---|
| Alle Schritte durchlaufen (Datum, Tester) | |
| Befunde (Nummer, Schritt, Beschreibung, Zuständiger) | |
| Elena-Freigabe der Ergebnisse (Datum) | |
| ROADMAP „Offen (c)“ und „Nächste Schritte 2 (g)“ aktualisiert (Lukas, Datum) | |
