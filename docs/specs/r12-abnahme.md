# R12: Ablauf der Abnahme

Stand: 2026-12-23. Reihenfolge für die offenen VM-Nachweise. Was je Nachweis zu zeigen ist, steht unverändert in [updates-registry-settings.md](updates-registry-settings.md) §11–§13 (UR-V-*) und [container-update.md](container-update.md) §13 (CU-VM-*).

## 1. Testmaschine (nur gelesen, 2026-12-23)

`debian-server`: Debian 13, Paket `0.0.0+git.b73a5ae`, Docker CE 29.10 mit containerd-Store, Compose 5.8.0, `LiveRestore=false`, `LimitCORE=0` in der Helper-Unit gesetzt (Wirkung am Prozess noch zu prüfen). `docker-credential-pass` und `tcpdump` fehlen.

## 2. Entscheidungen des Nutzers

- Testregistry: eigene Registry auf `debian-server` **und** ein privates ghcr.io-Testpaket mit Wegwerf-Token.
- root: befristete Datei `/etc/sudoers.d/99-dockpit-r12` (NOPASSWD), die der Nutzer ab Block B anlegt und nach Block D löscht.
- Stack `network`: für UR-V-9 ist `docker diff` (nur lesen) erlaubt. Sonst wird er nicht angefasst.

## 3. Blöcke

| Block | Nachweise | Voraussetzung |
|---|---|---|
| A | UR-V-8 (Helper), CU-VM-8 (`systemd-analyze`, RSS, CPU), UR-V-9 für `network`, `govulncheck` im Dev-Container | – |
| B | Testregistry, Test-Images, Test-Stacks, ghcr.io-Testpaket | root, Token |
| C | UR-V-1 (CE 29), 2, 3, 4, 10 | B; `tcpdump`, Credential-Helper, `dockerd`-Debug per Reload |
| D | CU-VM-3 (ohne Docker-Neustart), 6, 7 (nur Helper-Kill), UR-V-6 (ohne Reboot), UR-V-11, R7-Prüfungen (unten), UR-V-8 (`up`-Unit während eines Laufs) | B; root für den Kill |
| E (zurückgestellt) | CU-VM-10, Reboot-Teil von UR-V-6, Docker-Neustart (CU-VM-3) und -Kill (CU-VM-7), CU-VM-9 (klassischer Store), UR-V-1 und 9 mit `docker.io` 26.1 | Klärung, weil diese Schritte auch `network` anhalten (E-3) |
| F (am Ende) | UR-V-7, CU-VM-8 (Upgrade mit unveränderter und geänderter Policy), Elenas Abnahme | `purge` löscht alle Dockpit-Daten auf dem Server: vorher eigene Bestätigung |

R7-Prüfungen: Dienst-Update innerhalb der Unit; gestoppter Abhängiger (`network_mode: service:`) mit unverändertem Image wird im `--no-start`-Lauf neu angebunden; Teil-`up` bei abweichender Netz- oder Volume-Konfiguration berührt keine anderen Container.

### Ergebnisse Block A (2026-12-23, Paket `0.0.0+git.b73a5ae`)

| Prüfung | Ergebnis |
|---|---|
| UR-V-8, Helper | `systemd-analyze security`: `dockpit-helper` 4,5 (wie Basiswert), `dockpitd` 1,3. `LimitCORE=0` wirkt am Helper-Prozess (Soft und Hard 0). Offen: `up`-Unit (Block D) |
| CU-VM-8, RSS | Helper 29,8–30,5 MiB (`VmRSS`, davon 15,4 MiB anonym), cgroup 17–18 MiB. Ziel „< 30 MB“ liegt genau an der Grenze, bei Zählung in MB (31–32) knapp darüber |
| CU-VM-8, CPU | Helper 0,23 % eines Kerns über 5 Minuten, dabei eine offene Verbindung zur Oberfläche. Ziel < 1 % erfüllt |
| CU-VM-8, offen | RSS und CPU nach einem Update-Lauf (Block D), Upgrade mit Policy (Block F) |
| UR-V-9, `network` | Beide Container warnen, Werte in [Spec §6.2](updates-registry-settings.md) |
| `govulncheck` v1.11.0 | keine Funde |

## 4. Testregistry (Block B)

Vorgaben aus Spec §2.1 und §2.3: DNS-Name mit Punkt, kein Port, kein IP-Literal, keine Adresse in `InsecureRegistryCIDRs`.

- Registry-Container mit eigener Adresse in einem eigenen Docker-Netz, TLS auf Port 443, kein veröffentlichter Host-Port.
- Name per `/etc/hosts`, CA unter `/etc/docker/certs.d/<name>/ca.crt`. Ungeprüft: ob `dockerd` 29 die CA ohne Neustart annimmt. Braucht es einen Neustart, wird vorher gefragt.
- Für UR-V-3 zusätzlich eine Antwort mit `http://`-Realm.
- Alle Test-Container, -Images und -Stacks tragen das Label `dockpit-test=1`.

### Stand Block B (2026-12-23)

Eigene Registry aufgebaut; das ghcr.io-Testpaket steht noch aus (braucht `docker login` durch den Nutzer).

| Baustein | Inhalt |
|---|---|
| Netz `dockpit-test-net` | `172.31.250.0/24` |
| `dockpit-test-registry` | `registry:3`, `172.31.250.10:443`, `htpasswd`, Benutzer `r12`; Name `registry.dockpit.test`. Geprüft: ohne Anmeldung 401, mit 200 |
| `dockpit-test-edge` | nginx, `172.31.250.11`: `realm.dockpit.test` (`http://`-Realm, Token-Ziel auf Port 80), `redirect.dockpit.test` (Blobs per 307 auf `cdn.dockpit.test`). Protokolliert nur, **ob** `Authorization` ankam. Geprüft: Realm-Antwort und Manifest über die Weiterleitung; der Weg durch `dockerd` ist Block C |
| Container | `dockpit-test-u1` (`app`), `-u2` (`broken`), `-u3` (`app2`), `-writer`, `-slow` (Version 2 erst nach 45 s gesund), `-local` (UR-V-11: lokal gebaut, gleicher Name in der Registry) |
| Compose-Ordner | `~/compose/dockpit-test-r12` (`web`, `worker`) und `~/compose/dockpit-test-r7` (`main`, `side` mit `network_mode: service:main`, `other` mit Volume) |
| Skripte | `~/dockpit-vmtest/r12` auf der VM: `setup.sh`, `images.sh`, `publish-next.sh`; dort auch Kennwort und CA |

- `dockerd` 29.10 nimmt die CA unter `/etc/docker/certs.d` ohne Neustart an.
- `:latest` ist Version 1, Version 2 liegt unter `:next`. `publish-next.sh` läuft erst nach Dockpits erstem Prüflauf, sonst gäbe es für alle Images `origin_unverified` (Spec §6.4). `r7-side` und `r7-other` haben keine Version 2.
- Aufräumen nach Block D zusätzlich: `/etc/hosts`-Zeilen mit `# dockpit-test`, `/etc/docker/certs.d/*.dockpit.test`, Netz, Volume `dockpit-test-registry-data`, die beiden Compose-Ordner, `~/dockpit-vmtest/r12`.

## 5. Schutz der Maschine

- `network` und `~/volumes/network` bleiben unberührt, ebenso die übrigen vorhandenen Stacks.
- `docker image prune` (CU-VM-7) nur mit `--filter label=dockpit-test=1`.
- Proxy-Fall in UR-V-6 mit eigenem Test-Proxy.
- Tokens gibt der Nutzer selbst ein (Dockpit-Oberfläche, `docker login` zum Befüllen des Testpakets). Sie stehen nie im Chat, in Protokollen oder im Repository.
- Nach Block D: `hosts`-Eintrag, CA, Test-Ressourcen, gespeicherte Anmeldungen und sudo-Datei entfernen.
