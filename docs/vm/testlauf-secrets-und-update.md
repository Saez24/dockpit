# Testlauf: Secrets-Ordner und Container-Update (Debian 13)

Installieren und Testen des Testpakets mit allen offenen VM-Nachweisen. **Nur auf einer Wegwerf-VM.** Kein Release, kein Tag. Quellen: [stack-folders.md](../specs/stack-folders.md) §14, [container-update.md](../specs/container-update.md) §13, [ABNAHME.md](../ABNAHME.md) §8, [INSTALL.md](../INSTALL.md).

## 0. Vorbereitung

- Zuerst die Dateien nach `/var/tmp/dockpit-test` auf der VM kopieren: `dockpit_0.3.0~test1_amd64.deb` (neu), `dockpit_0.2.9~alt1_amd64.deb` (Stand vor dem Schalter `allowUiSecretRoots`, nur für 2. und CU-VM-8), `SHA256SUMS`.
- **Erst danach den Snapshot anlegen.** Mehrere Schritte (D-Bus, Downgrade, Purge, Abschuss von Diensten) verändern die VM.
- **Vor jedem Zurücksetzen Ergebnisse, Mitschnitte und Journalzeilen von der VM herunterkopieren.**

```bash
sha256sum -c SHA256SUMS
cat /etc/debian_version; docker version --format '{{.Server.Version}}'; docker info --format '{{.Driver}} {{.DriverStatus}}'
NEU="$PWD/dockpit_0.3.0~test1_amd64.deb"; ALT="$PWD/dockpit_0.2.9~alt1_amd64.deb"
```

Reihenfolge: 1 → 3 → 4 → 5 → 6 → 7 → Ergebnisse sichern → 2 (setzt die VM zurück).

## 1. Installation, lintian, man (P5)

```bash
sudo apt install lintian man-db
lintian --profile debian --fail-on error,warning "$NEU"          # erwartet: keine Ausgabe
sudo apt install --allow-downgrades "$NEU"
dpkg -s dockpit | grep -E '^(Version|Recommends)'                # Recommends nennt default-dbus-system-bus | dbus-system-bus
systemctl is-active dockpit-helper dockpitd                      # zweimal active
MANWIDTH=80 man 8 dockpit-helper                                 # lesbar, Update-Check beschrieben, „/home/name ,“ korrekt
```

Oberfläche: `https://<vm>:8443`, anmelden, Verwaltungszugriff anfordern.

- [ ] lintian · [ ] Installation · [ ] man

## 2. SF-T-17: Upgrade, Downgrade, Purge

Je Fall vom Snapshot starten, danach jeweils `cd /var/tmp/dockpit-test` und die Zeile `NEU=…; ALT=…` aus Abschnitt 0 erneut ausführen.

**a) Unveränderte Policy**
```bash
sudo apt install --allow-downgrades "$ALT" && sudo apt install "$NEU"
grep -n allowUiSecretRoots /etc/dockpit/container-policy.json    # true, keine Rückfrage von dpkg
```

**b) Geänderte Policy**
```bash
sudo apt install --allow-downgrades "$ALT"
sudo sed -i 's|"/media"|"/media", "/srv/test"|' /etc/dockpit/container-policy.json   # oder von Hand einen Wert ändern
sudo apt -o Dpkg::Options::=--force-confold install "$NEU"
grep -c allowUiSecretRoots /etc/dockpit/container-policy.json    # 0, postinst weist darauf hin, Funktion aus
```

**c) Downgrade** (die neuen Schlüssel vorher entfernen, sonst lehnt der alte Helper die ganze Policy ab; siehe INSTALL „Upgrade, Abschalten, Downgrade“)
```bash
sudo apt install --allow-downgrades "$NEU"
sudo python3 -I -c 'import json;p="/etc/dockpit/container-policy.json";d=json.load(open(p));[d.pop(k,None) for k in("allowUiSecretRoots","updateCheck")];open(p,"w").write(json.dumps(d,indent=2)+"\n")'
sudo apt -o Dpkg::Options::=--force-confold install --allow-downgrades "$ALT"
systemctl is-active dockpit-helper dockpitd                      # zweimal active
journalctl -u dockpit-helper -b | grep -i "policy rejected"      # keine Zeile
```

**d) Purge:** Erst `$NEU` installieren und in der Oberfläche einen Secrets-Ordner anlegen und freigeben. Danach:
```bash
sudo apt purge dockpit
sudo ls /var/lib/dockpit-helper          # "No such file or directory"
ls -ld ~/<der-angelegte-Ordner>          # existiert weiterhin
```

- [ ] a · [ ] b · [ ] c · [ ] d

## 3. Secrets-Ordner in der Oberfläche

1. **Korrigieren (dein Testfall):** `/home/saez/compose` steht auf `0775`. „Stacks → Secrets-Ordner“, `compose/secrets`, Korrektur „Nur unsichere Schreibrechte entfernen“, Prüfen, Freigeben. Erwartet: Änderung `0775 → 0755`, Freigabe gespeichert, Befehl zum Zurücknehmen. Kontrolle: `stat -c '%a %U' ~/compose ~/compose/secrets`.
2. **Anlegen:** nicht vorhandener Pfad, „Fehlende Ordner anlegen“ → neue Ordner `0700`.
3. **strict:** fester Container-Hinweis erscheint; danach keine Rechte für Gruppe/andere im Ordner.
Vor 4. zwei Projekte anlegen (Dummy-Werte). `env_file` wird nur für Dienste **ohne** Container vom Host gelesen, und ein importierter Stack lässt sich nicht erneut importieren:
```bash
printf 'DUMMY=1\n' > ~/compose/secrets/job.env; chmod 0600 ~/compose/secrets/job.env
for p in imp1 imp2; do mkdir -p ~/imp/$p; cat > ~/imp/$p/compose.yaml <<EOF
services:
  web:
    image: nginx:alpine
  job:
    image: alpine:3
    command: sleep infinity
    env_file:
      - path: $HOME/compose/secrets/job.env
        format: raw
EOF
(cd ~/imp/$p && docker compose up -d && docker compose rm -sf job); done
```
4. `imp1` importieren. Erwartet: `DUMMY=1` steht im Entwurf.
5. Freigabe **widerrufen**, dann `imp2` importieren. Erwartet: `env_file_outside_project`.

- [ ] 1 · [ ] 2 · [ ] 3 · [ ] 4 · [ ] 5

## 4. SF-T-16 mit installiertem Helper (samt busctl)

`/home` muss ein eigenes Dateisystem sein (`findmnt /home` zeigt eine Zeile). Sonst nach [sf-t-16-24.md](sf-t-16-24.md) „/home als eigenes Dateisystem“ einhängen. **Vorher alle Container anhalten, die Ordner aus `/home` einbinden.**

**Achtung `/home`-Abbild:** Gibt es `/var/home.img` schon von einem früheren Lauf, ist der Inhalt veraltet: nicht einhängen, sondern `sudo mv /var/home.img /var/home.img.alt` und neu erzeugen. Der Mount ist nicht dauerhaft. Nach **jedem** Neustart `sudo mount /var/home.img /home`, neu anmelden und die Container neu starten, sonst scheint alles seither Angelegte zu fehlen.

1. Vorher `chmod 0775 ~/compose` (die Freigabe ist nach 3.5 widerrufen), dann 3.1 auf diesem `/home` wiederholen und 3.2 mit einem **neuen**, nicht vorhandenen Pfad. Danach keine Reste:
   ```bash
   systemctl list-units --all 'dockpit-folder*'; systemctl --failed
   ```
2. Sockets in `InaccessiblePaths` mit abweichenden Pfaden. Vorher `sudo cp -a /etc/default/dockpit /root/default-dockpit.orig`, dann [ABNAHME.md](../ABNAHME.md) §8.1 (Schritte 1–3).
   Erwartet: `-/run/docker.sock`, `-/run/dockpit`, `-/run/docker-alt.sock`, `-/run/dockpit/alt.sock`.
   **Danach zwingend zurücksetzen**, sonst erreicht der Helper Docker nach dem nächsten Neustart nicht mehr:
   ```bash
   sudo cp -a /root/default-dockpit.orig /etc/default/dockpit
   sudo systemctl restart dockpit-helper dockpitd
   sudo rm /run/docker-alt.sock /root/dockpit-bus.log
   ```

SF-T-24 muss nach Elenas Entscheidung nicht wiederholt werden.

- [ ] Anlegen/Korrigieren · [ ] keine Reste · [ ] busctl (Werte notieren)

## 5. Ohne D-Bus

```bash
sudo systemctl stop dbus.socket dbus.service
```
Seite neu laden. Erwartet: Prüfen und Freigeben (ohne Ändern) gehen, „Anlegen“ und die Korrektur fehlen. Danach `sudo reboot` oder `sudo systemctl start dbus.socket`. (Stoppt D-Bus sich nicht sauber, diesen Fall auf einer zweiten VM ohne `dbus` mit `apt install --no-install-recommends` prüfen.)

- [ ] ohne D-Bus

## 6. Update-Check und Update (CU-VM)

### Vorbereiten

```bash
sudo cp /etc/dockpit/container-policy.json /etc/dockpit/container-policy.json.orig
sudo nano /etc/dockpit/container-policy.json     # "updateCheck": { "intervalHours": 24 } ergänzen
python3 -I -m json.tool /etc/dockpit/container-policy.json >/dev/null && echo ok
# Docker-API-Mitschnitt
sudo test -f /etc/docker/daemon.json && sudo cp -a /etc/docker/daemon.json /root/daemon.json.orig
sudo nano /etc/docker/daemon.json        # "debug": true in das vorhandene Objekt aufnehmen
sudo dockerd --validate --config-file=/etc/docker/daemon.json    # erwartet: configuration OK
sudo systemctl restart docker dockpit-helper
journalctl -u dockpit-helper -b | grep -iE "update check|policy"   # keine Zeile "update check off"
```
Zwei weitere Terminals:
```bash
sudo journalctl -u docker -f | grep --line-buffered distribution     # Aufrufe am Docker-Socket
sudo tcpdump -ni any port 53                                          # Namensauflösung der Registries
```

### CU-VM-9 (zuerst; Bedingung für S1)

```bash
mkdir -p ~/cu9 && cd ~/cu9 && printf 'FROM alpine:3\nRUN echo eins > /x\n' > Dockerfile
docker build -t dockpit-local/cu9:latest . && docker run -d --name cu9 dockpit-local/cu9:latest sleep infinity
docker image inspect -f '{{json .RepoDigests}}' dockpit-local/cu9:latest    # festhalten
```
„Jetzt prüfen“. Dann mit `echo zwei` neu bauen (Container bleibt alt), **10 Minuten warten oder `sudo systemctl restart dockpit-helper`** und erneut prüfen. „Jetzt prüfen“ läuft nur einmal je 10 Minuten (gilt auch für CU-VM-3, 1 und 2). Beide Male muss `journalctl -u dockpit-helper | grep helper_docker_update_check_run` eine neue Zeile zeigen, und es darf keine Ablehnung erscheinen. Erwartet: **null** `distribution`-Aufrufe und keine DNS-Anfrage für `registry-1.docker.io` oder `auth.docker.io` (vorher darf kein anderer Container eine bestätigte Referenz haben). Positivkontrolle: CU-VM-3 muss in denselben Terminals Aufrufe zeigen, sonst ist CU-VM-9 ungültig. Im containerd-Store erscheint „Herkunft nicht bestätigt“ (nicht erlauben).

Auf beiden Stores wiederholen, am besten auf der zweiten VM: `"features": {"containerd-snapshotter": true}` bzw. `false` in `daemon.json`, mit `dockerd --validate` prüfen. **Nach dem Wechsel sind alle Images und Container des anderen Stores unsichtbar** (nicht gelöscht).

Als Beleg Mitschnitt und Journalzeilen aufheben, das gilt auch für SF-T-16.

- [ ] klassischer Store · [ ] containerd-Store · RepoDigests:

### CU-VM-3 (Freigabebedingung Update)

```bash
docker pull nginx:1.27-alpine && docker tag nginx:1.27-alpine nginx:alpine
docker run -d --name cu3 -p 8081:80 -v cu3-data:/data nginx:alpine
```
In Dockpit „Prüfen erlauben“, „Jetzt prüfen“ → „Update verfügbar“ → „Aktualisieren …“ (lädt `nginx@sha256:…`, Vorschau, Name eingeben). Danach:
```bash
docker inspect -f '{{.Config.Image}} {{.Image}}' cu3
docker image inspect -f '{{json .RepoDigests}}' nginx:alpine
curl -sI http://127.0.0.1:8081 | head -1
sudo systemctl restart docker
```
Erwartet: Status „aktuell“, auch nach dem Neustart; Volume `cu3-data` noch da.

- [ ] Ergebnis, RepoDigests:

### Sichtprüfung der Oberfläche

Die Dialoge wurden nur mit Unit-Tests geprüft, nie im Browser gesehen. Beim Testen auf Darstellung, Tastaturbedienung (Tab, Esc), helles und dunkles Design und eine schmale Fensterbreite achten.

- [ ] Secrets-Ordner · [ ] Update-Dialog Container · [ ] Update-Dialog Stack

### CU-VM-1, 2, 4, 5

1. **Antwortformen:** je einmal prüfen lassen: vorhandenes Image, nicht existierender Tag, privates Image, Registry nicht erreichbar (`sudo nft`-Sperre oder Netz trennen, **nur über die VM-Konsole, nicht per SSH**), `registry-mirrors` mit `https` und `http` (bei `http`: `registry_insecure`, kein Aufruf). Engine 29 zusätzlich: `https`-Mirror mit einem Namen, der in `InsecureRegistryCIDRs` zeigt. Danach `nft`-Regel und `registry-mirrors` wieder entfernen. Antworten mitschneiden:
   ```bash
   sudo curl -s --unix-socket /run/docker.sock http://localhost/v1.44/distribution/nginx:alpine/json
   sudo curl -s --unix-socket /run/docker.sock http://localhost/v1.44/info | python3 -I -c 'import json,sys;print(json.load(sys.stdin)["RegistryConfig"])'
   ```
2. **Kontingent:** messen, 10 Container mit 10 verschiedenen Docker-Hub-Tags anlegen und alle erlauben, **ein** Lauf „Jetzt prüfen“ (mindestens 1 h nach der letzten Prüfung dieser Tags), erneut messen:
   ```bash
   T=$(curl -s "https://auth.docker.io/token?service=registry.docker.io&scope=repository:ratelimitpreview/test:pull" | python3 -I -c 'import json,sys;print(json.load(sys.stdin)["token"])')
   curl -sI -H "Authorization: Bearer $T" https://registry-1.docker.io/v2/ratelimitpreview/test/manifests/latest | grep -i ratelimit
   ```
4. **Multi-Arch:** `docker pull alpine:3`, `RepoDigests` notieren und mit `Descriptor.Digest` aus 1. vergleichen; dasselbe nach `docker pull alpine@sha256:…`.
5. **Tag per Konsole verschieben:** `docker pull nginx:1.26-alpine && docker tag nginx:1.26-alpine nginx:alpine`, dann `docker ps`, `docker inspect cu3`, `RepoDigests` des alten Images, Dockpit-Anzeige („Der Tag zeigt lokal auf ein anderes Image.“).

- [ ] 1 · [ ] 2 · [ ] 4 · [ ] 5

### CU-VM-6

Braucht ein eigenes öffentliches Repository (Docker-Hub-Konto): zwei Index-Digests mit gleichem Plattform-Image veröffentlichen, etwa mit `docker buildx imagetools create` einmal mit und einmal ohne `--annotation "index:test=1"` (Befehl ungeprüft). Erwartet (containerd-Store): Update wird gemeldet, das Ersetzen ergibt einen inhaltsgleichen Container; klassisch: nichts zu ersetzen.

- [ ] Ergebnis:

### CU-VM-7 und CU-VM-10 (Abbrüche, erst Einzelcontainer, dann Stack)

Ausgang wie CU-VM-3 herstellen, im Dialog Wartezeit 120 s wählen. Während des Jobs, je Lauf ein anderer Zeitpunkt (vor/nach dem Tag-Schritt, beim Start, im Rollback). **Je Lauf genau einen dieser Befehle ausführen.** `docker image prune -af` löscht alle unbenutzten Images dieser VM, auch lokal gebaute.

CU-VM-7, Helper abschießen:
```bash
sudo systemctl kill -s KILL dockpit-helper
```
CU-VM-7, Docker abschießen:
```bash
sudo systemctl kill -s KILL docker
```
CU-VM-7, Images aufräumen:
```bash
docker image prune -af
```
CU-VM-10:
```bash
sudo reboot
```
Danach:
```bash
docker ps -a; docker image inspect -f '{{.Id}}' nginx:alpine
sudo ls /var/lib/dockpit-helper/edit-journal/
journalctl -u dockpit-helper -b | grep -E "update|recover|rollback" | tail -40
```
Erwartet: entweder vollständig neu oder vollständig alt (Container läuft, Tag passt), kein Journal übrig, sonst Handreparatur laut INSTALL. 
Rollback gezielt auslösen: `cu3` mit einem Healthcheck neu anlegen, den nur 1.27 besteht:
```bash
docker rm -f cu3; docker pull nginx:1.27-alpine && docker tag nginx:1.27-alpine nginx:alpine
docker run -d --name cu3 -p 8081:80 -v cu3-data:/data --health-cmd "nginx -v 2>&1 | grep -q 'nginx/1\.27'" --health-interval 5s --health-retries 3 nginx:alpine
```
Aktualisieren. Erwartet: neuer Container `unhealthy`, Rollback, alter Container läuft, Tag zeigt wieder auf 1.27.

Stack-Fall: in Dockpit einen Stack mit zwei Diensten (`nginx:alpine`, `redis:alpine`, beide wie oben auf alten Stand getaggt) bereitstellen und „Aktualisieren …“ (in der Stack-Liste oder auf der Stack-Seite). Endet ein Lauf mit „Update und Zurücksetzen fehlgeschlagen“: nach INSTALL.md „Handreparatur“, Unterabschnitt „Stacks“, vorgehen und jede Abweichung notieren. Dieser Ablauf ist noch nie auf einem Server erprobt worden.

- [ ] 7 Einzelcontainer · [ ] 7 Stack · [ ] 10 Einzelcontainer · [ ] 10 Stack

### CU-VM-8

```bash
systemd-analyze security dockpit-helper | tail -1
ps -o rss=,pcpu= -C dockpit-helper -C dockpitd
```
Vorher (Altpaket) und nachher, sowie nach einem Prüflauf. Die Altpaket-Werte auf einer zweiten VM oder erst nach Abschnitt 2 messen. Upgrade mit unveränderter und geänderter Policy ist Abschnitt 2.

- [ ] Werte:

### CU-VM-11

Image mit `docker compose build` bauen, in das eigene Repository pushen, neu bauen und wieder pushen; `docker image inspect -f '{{json .Config.Labels}}'` beider Stände vergleichen.

- [ ] Labels, die sich ändern:

### Zweiter Engine-Stand

CU-VM-1, 3, 9 zusätzlich mit Debian `docker.io` 26.1 (klassischer und containerd-Store) auf einer zweiten VM.

## 7. Aufräumen und Rückmeldung

```bash
sudo cp /etc/dockpit/container-policy.json.orig /etc/dockpit/container-policy.json
# daemon.json zurückspielen; gab es vorher keine, stattdessen: sudo rm /etc/docker/daemon.json
sudo cp -a /root/daemon.json.orig /etc/docker/daemon.json
sudo dockerd --validate --config-file=/etc/docker/daemon.json    # nur wenn die Datei existiert
sudo systemctl restart docker dockpit-helper
```
Kontrollieren: keine `registry-mirrors`, keine `nft`-Regeln, `/etc/default/dockpit` im Ausgangszustand.

Zurückmelden: diese Liste mit Ergebnissen, bei Fehlern `journalctl -u dockpit-helper -u dockpitd -b` und die Schrittnummer. Release-Sperren gelten weiter: kein `v*`-Tag, bevor SF-T-16 (4.), SF-T-17, lintian, `apt install`, man, der Fall ohne D-Bus und die CU-VM-Nachweise bestanden sind.
