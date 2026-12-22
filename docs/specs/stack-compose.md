# Spezifikation: Stacks mit Docker Compose

Status: **Elena 2026-12-22: freigegeben mit Auflagen. Nach B0 (§22) ist die up-Unit mit `DynamicUser` abgezeichnet, A-12 bis A-16 sind eingearbeitet.** Review 1 (R-1 bis R-20) und die Auflagen stehen in §21. B1 ist fertig und von Elena freigegeben (2026-12-22, siehe „Nachtrag B1“ am Ende). Die Spiegel-Include-Messung mit zwei Ebenen und `extends` ist durchgeführt (§22.9): Zwei Ebenen und `extends` bestehen, außerhalb davon gibt es Abweichungen. **SC-22 gilt mit K-1 bis K-6 (Elena 2026-12-22); B2 ist freigegeben.** F-1 bis F-7, N-1, N-2, V-1 und V-2 vom Nutzer entschieden (§0).

Grundlagen: [stack-compose-engine.md](stack-compose-engine.md) (C-1 bis C-4, Elenas Vorgaben), [stack-compose-probelauf.md](stack-compose-probelauf.md) („PL“, Befunde, Folgen 1–16, E-1 bis E-6). Wiederverwendet: [stack-env-folders.md](stack-env-folders.md) §5, [stack-remove.md](stack-remove.md), [stack-folders.md](stack-folders.md) §7 (Protokoll transienter Units), `linux-standards` §1, §4, §9, `security-standards` §14.

Kennungen: Anforderungen **SC-n**, Tests **SC-T-n** (Unit), **SC-V-n** (VM). „**zu testen**“ = Compose- oder systemd-Verhalten, das weder PL noch Dokumentation belegt; Nachweis in Schritt 3 (§16).

## 0. Entscheidungen des Nutzers (2026-12-22, zusätzlich zu C-1–C-4 und E-1–E-6)

| Nr. | Entscheidung |
|---|---|
| S-1 | Die maßgebliche Compose-Datei liegt im Projektordner unter dem Home des Admins (z. B. `~/compose/network`). Dockpit liest und schreibt sie **als Admin**. Konsole und git sehen dieselbe Datei. Admins ohne Leserecht können den Stack nicht bearbeiten |
| S-2 | E-4 gilt streng nur für `secrets: file:` und `configs: file:` (für den Admin unlesbar → ablehnen). Bei Binds nur deutliche Warnung (C-2), auch für unlesbare Quellen und `docker.sock`. `/run/dockpit` und `/var/lib/dockpit*` bleiben gesperrt. E-5 gilt weiter. Grund: `docker.sock` (`0660 root:docker`) und Datenordner mit Container-UID wären sonst nicht bereitstellbar |
| S-3 | Variablen und Passwörter: root, `0600`, beim Helper. Die Oberfläche zeigt sie verdeckt; „Anzeigen“ holt genau einen Wert, nur mit Verwaltungszugriff, Audit ohne Wert |
| S-4 | Keine Übernahme alter Dockpit-Stacks (kein Release, keine Git-Tags). Der alte Speicher bleibt unangetastet; `INSTALL.md` nennt das |
| F-1 | Die Host-Policy **warnt** bei Stacks nur, sie sperrt nicht. Für Einzelcontainer gilt sie unverändert |
| F-2 | Warndialog nur beim ersten Bereitstellen und bei neuen oder geänderten Warnungen, sonst ein Klick |
| F-3 | Übernahme eines fremden Projekts: Liste der Änderungen, dann Stack-Namen eintippen |
| F-4 | Nur der Eigentümer der Datei speichert; andere Admins mit Leserecht sehen und stellen bereit |
| F-5 | Aktualisieren läuft über Compose mit allen Images; Auswahl, Digest-Bindung, Image-Vergleich und automatischer Rückweg entfallen. *Nur „mit allen Images“ und „Auswahl entfällt“: Ersetzt durch [updates-registry-settings.md](updates-registry-settings.md) §6.3 (zusätzlich Auswahl je Dienst); der Rest gilt weiter* |
| F-6 | `docker-compose-plugin >= 2.30.2` ist **Recommends**, nicht Depends; der Helper prüft die Version. Fehlt Compose oder ist es zu alt, sind nur die Stacks abgeschaltet, mit klarer Meldung. E-1 (Mindestversion, v1 ausgeschlossen) gilt inhaltlich |
| F-7 | Die gespeicherten Variablen eines Stacks ändert nur der Eigentümer der Compose-Datei, wie bei der Datei selbst |
| N-1 | Erweitert F-2: Dialog `foreign_draft`, wenn andere in eingelesene Dateien oder Ordner schreiben können **und** sich die Eingaben seit dem letzten erfolgreichen Bereitstellen geändert haben. Private Dateien: ein Klick |
| N-2 | `unregister` nur durch den Eigentümer. Ausnahme: sein Konto existiert nicht mehr oder die UID passt nicht, dann jeder erhöhte Admin mit Namenseingabe und Audit. „Entfernen“ der Container bleibt für alle erhöhten Admins |
| V-1 | Compose-Mindestversion **2.30.2** (Nutzer 2026-12-22), ersetzt 2.30.0 aus F-6/E-1: erst ab 2.30.2 liest Compose `-f -` |
| V-2 | Variablen in Pfaden von `include`, `extends`, `env_file`, `label_file` funktionieren wie bei Compose/Portainer und werden nicht abgelehnt (Nutzer 2026-12-22; SC-22) |

## 1. Zweck, Umfang, Nicht-Ziele

Dockpit stellt gewöhnliche Compose-Dateien mit Docker Compose bereit: YAML einfügen oder vorhandene Datei übernehmen, Variablen eintragen, ein Klick, Ausgabe live.

**Umfang:** registrieren, bearbeiten, prüfen, bereitstellen, vorherigen Stand bereitstellen, Images aktualisieren, stoppen, starten, entfernen, Registrierung löschen, fremde Projekte übernehmen, fehlende externe Netzwerke (bridge, macvlan) und Volumes anlegen.

**Nicht-Ziele:** `build:` (späterer Schritt), `provider`, `models`, OCI- und Git-`include`, Registry-Anmeldung (private Images vorher auf der Konsole laden; *Ersetzt durch [updates-registry-settings.md](updates-registry-settings.md) §2–§4*), mehrere Compose-Dateien und Override-Dateien, eigene seccomp-Profildateien, `credential_spec`, `docker compose watch|run|exec`, Projektordner außerhalb von `/home`, Swarm, Zurücksetzen von Volume-Daten, Versionshistorie.

**Warnung der Oberfläche (C-4):** „Wer Stacks bereitstellt, hat praktisch root auf diesem Server.“

## 2. Grundsätze

- **SC-1** `dockpitd` bleibt ohne Rechte, ohne Docker-Socket, ohne YAML-Parser. Alles hier läuft im Helper.
- **SC-2** Nur benannte Operationen (§4). Der Client bestimmt nie Programm, Argument, Umgebungsvariable des Prozesses oder Dateinamen. Er liefert Stack-Name, Ordner (nur beim Registrieren, §3.3), YAML, Variablen, Profilnamen aus der gelesenen Liste und Netzwerkparameter.
- **SC-3** Der Helper prüft Verwaltungszugriff (`elevations.use` + `ElevateAuthorize`) und jeden Parameter selbst.
- **SC-4** root liest keinen Dateiinhalt, den der Admin nicht lesen darf. Dateien aus dem Home liest und schreibt ausschließlich ein Prozess mit UID, GID und Zusatzgruppen des Admins. root darf nur Metadaten prüfen (Existenz, aufgelöster Pfad).
- **SC-5** Geprüft = ausgeführt: `up` erhält genau das geprüfte Modell über stdin, nie die Originaldateien.
- **SC-6** Modell, Variablen und Compose-Ausgabe (stdout **und** stderr, auch von `config`) sind geheim: nie in Log, Journal, Audit oder Fehlertext von `dockpitd`.
- **SC-7** Fail closed: unbekannter Zustand, unbrauchbare Ablage, fehlendes oder zu altes Compose → keine schreibende Operation.
- **SC-8** Nie `--remove-orphans`, `-V`/`--renew-anon-volumes`, `-y`/`--yes`, `--build`, `down`, `prune`.

## 3. Ablage

### 3.1 Projektordner (im Home, gehört dem Admin)

`/home/<admin>/…/<ordner>/<datei>` mit `<datei>` aus `compose.yaml`, `compose.yml`, `docker-compose.yaml`, `docker-compose.yml` (beim Registrieren gewählt, danach fest). Dockpit legt dort sonst nichts ab: keine Metadaten, keine `.env`, keine Sicherungsdatei.

### 3.2 Registrierung und Zustand (beim Helper)

Neues Verzeichnis neben dem alten `stacks/` (S-4):

```
/var/lib/dockpit-helper/projects/            0700 root:root
  <name>/                                    0700
    project.json      0600  version, name, dir, file, ownerUid, ownerName, createdBy/At,
                            savedRevision, savedBy, savedAt, profiles[],
                            lastOutcome, lastJobId, takeover{…}, deployed{…}
    vars.json         0600  Variablen samt Werten, varsRevision, changedBy/At
    deployed-<jobId>.json 0600  Modell des letzten erfolgreichen Bereitstellens (enthält Geheimnisse)
    deployed-<jobId>.env  0600  nur die Werte für secrets: environment: dieses Modells
    job.json          0600  nur während eines Jobs (ohne Werte)
/run/dockpit-compose/                        0750 root:root, Laufzeitdateien 0600
```

`deployed{}`: Zeit, Benutzer, Revision, `varsRevision`, Modell-Hash, Profile, je Dienst SHA-256 der Image-Referenz und `imageId`, je Secret/Config ein SHA-256 des Inhalts, `inputs[]` je Eingabedatei SHA-256 des Pfads, des aufgelösten Pfads und des Inhalts, **kein Pfad im Klartext** (ein Variablenwert kann Teil des Pfads sein; §6). Der Dialog zeigt die aufgelösten Pfade nur in der Antwort, nie in Log oder Audit, `warnings[]` (Code, Dienst, SHA-256 des Werts), Volume-Namen. **Kein Warnwert und keine Image-Referenz im Klartext**, beide können Geheimnisse enthalten; die Referenz für den Rückweg steht in `deployed.json`. In `project.json` bleibt es auch nach dem Pull beim Hash (Audit siehe §12). `takeover{containerIds[], by, at}`: die bei einer Übernahme bestätigten Container (§10). Regeln wie bisher (stack-apply §6.2): `os.Root`, Besitzer- und Moduskontrolle mit `Lstat`, keine Symlinks, atomar mit `fsync`, strikte Dekodierung. Höchstens 64 Projekte, `vars.json` ≤ 128 KiB, `deployed.json` ≤ 2 MiB.

`deployed.json` wird nur beim nächsten erfolgreichen Bereitstellen ersetzt und beim Entfernen des Stacks durch den Eigentümer (§11), beim Löschen der Registrierung und bei `purge` gelöscht.

### 3.3 Name, Ordner, Eigentum

- **Name** = Compose-Projektname (`-p`), Regel `^[a-z0-9][a-z0-9_-]{0,31}$` wie bisher. `name:` der Datei zählt nicht (Hinweis `name_ignored`, wenn abweichend).
- **Ordner** (nur beim Registrieren vom Client): absolut, `path.Clean`-gleich, ≤ 4096 Byte, ohne Steuerzeichen und **ohne `$`** (systemd ab 254 und Compose würden ihn ersetzen; Debian 12 = 252 kennt `--expand-environment` nicht), unter dem Home des handelnden Admins aus `passwd`, das selbst unter `/home/` liegen muss, mit mindestens einem Segment, keine Punkt-Segmente, keine Komponente ein Symlink. Ein Ordner gehört höchstens zu einem Stack.
- **Anlegen („YAML einfügen“):** der Datei-Worker (§5.1) legt fehlende Ordner (`0750`) und die Datei (`0640`, `O_EXCL`) als Admin an. Existiert eine der vier Dateien schon → `compose_file_exists`, die Oberfläche bietet „Vorhandene Datei übernehmen“ an.
- **Eigentümer** ist das Konto `ownerUid`/`ownerName` aus `project.json`. `register` setzt es auf den Handelnden und verlangt auch beim Übernehmen, dass Ordner und Datei seiner UID gehören.
- **Schreiben** (Datei und Variablen, F-4/F-7) nur, wenn UID **und** Name des Handelnden dem Eigentümer entsprechen und Ordner und Datei dieser UID gehören, sonst `compose_file_readonly`. Gehört die Datei oder der Ordner inzwischen einer anderen UID → fail closed `compose_owner_changed` (auch für den Eingetragenen); `check`/`deploy` bleiben möglich, dann **immer** mit `foreign_draft` (§6).
- **Schreibweg:** Temp-Datei im selben Ordner (`O_EXCL`), Gruppe der alten Datei per `fchown(-1, gid)`; gelingt das nicht, wird `g-rwx` entfernt (die Gruppe ist dann die des Schreibenden und bekommt nichts). Modus der alten Datei ohne `o-w`, setuid, setgid und Sticky; `fsync`, `rename`, `fsync` des Ordners. ACLs der alten Datei gehen dabei verloren, und mit ihnen die Gruppenrechte: Bei einer Datei mit ACL sind die Gruppenbits die ACL-Maske, deshalb wird `g-rwx` gesetzt (strenger als vorher). Die Oberfläche nennt das beim Speichern einer Datei mit ACL.
- **Lesen:** `O_NOFOLLOW|O_NONBLOCK` für jede Komponente unterhalb des Homes (ein FIFO blockiert so nicht; gilt auch für Secret- und Config-Dateien), reguläre Datei, ≤ 256 KiB, gültiges UTF-8. Symlink als Compose-Datei → `compose_file_invalid`.
- **Revision** = base64url(SHA-256 der Bytes). `save` verlangt `baseRevision`; weicht die Datei ab (Konsole, git) → `409 stack_revision_conflict`, die Oberfläche lädt neu. Das Zeitfenster zwischen Vergleich und `rename` bleibt (nur gegenüber Prozessen mit Schreibrecht im Ordner).
- **Externe Änderung:** kein Fehler. `get` zeigt `changedOutside`, wenn die Revision nicht `savedRevision` ist. Bereitgestellt wird immer, was geprüft wurde.
- **Fehlende Datei oder Ordner:** Zustand `file_missing`. Dann handelt nur `ownerUid`: „vorherigen Stand bereitstellen“, Aktualisieren und Starten bleiben für den Eigentümer möglich. Stoppen und Entfernen bleiben für alle erhöhten Admins (N-2). Ordner umziehen = Registrierung löschen und neu anlegen.
- **Anderer Admin:** die Liste zeigt jedem angemeldeten Benutzer Name, Ordner, Eigentümer und Containerstatus (ohne Dateizugriff). `get`, `check`, `vars` verlangen, dass der Handelnde die Datei lesen darf, sonst `403 compose_file_unreadable` (Debian-Homes sind üblicherweise `0700`).
- **Variablen** ändert und importiert ebenfalls nur der Eigentümer (F-7). Andere Admins mit Leserecht sehen, zeigen Werte an (S-3) und stellen bereit.
- **Override-Dateien** (`compose.override.yaml` u. ä.) und `.env` im Ordner wertet Dockpit nicht aus, die Konsole schon (Ausnahme: ein `include` ohne `env_file` liest die `.env` neben der eingebundenen Datei, auch im Projektordner; §5.2). Warnungen `override_ignored`, `dotenv_differs` (§6).

## 4. Operationskatalog

Neue Routen neben den alten (beide laufen bis Schritt 5): Helper `/v1/docker/compose…`, öffentlich `/api/docker/compose…` mit denselben Pfaden. Öffentlich: Sitzung; alles außer Liste zusätzlich Verwaltungszugriff; POST/PUT/DELETE mit `X-CSRF-Token`, Origin, `application/json`, strikter Dekodierung; `Cache-Control: no-store`. `dockpitd` prüft Antworten gegen eine Feld-Whitelist. `{name}` nach §3.3, sonst `404`; `{jobId}` `^[A-Za-z0-9_-]{22}$`.

| Operation `compose.` | Route (relativ) | Body → Antwort | Body ≤ | Frist |
|---|---|---|---|---|
| `list` | `GET /` | registrierte und fremde Projekte mit Status; kein Dateizugriff | – | 10 s |
| `get` | `GET /{name}` | YAML, Revision, `changedOutside`, `writable`, Profile, Variablennamen (ohne Werte), letzter Stand | – | 15 s |
| `register` | `POST /{name}` | `{dir, file, yaml?}`; mit `yaml` anlegen, ohne übernehmen → Revision | 1,6 MiB | 15 s |
| `save` | `PUT /{name}` | `{yaml, baseRevision}` → Revision | 1,6 MiB | 15 s |
| `vars.save` | `PUT /{name}/vars` | `{set:{K:V}, delete:[K], baseVarsRevision}`; nur Eigentümer | 512 KiB | 10 s |
| `vars.reveal` | `POST /{name}/vars/reveal` | `{key}` → `{value}`; 30/min je Benutzer | 1 KiB | 5 s |
| `vars.import` | `POST /{name}/vars/import` | `{overwrite: bool}`, nur Eigentümer: `.env` als Admin lesen → `{imported[], skipped[]}` ohne Werte | 1 KiB | 15 s |
| `check` | `POST /{name}/check` | `{source, revision, profiles[], pull, waitSeconds}` → Befunde, Warnungen, Plan, Nonce | 4 KiB | 90 s |
| `deploy` | `POST /{name}/deploy` | `{confirmNonce, acknowledged[], confirmName?}` → `202 {jobId}` | 2 KiB | 60 s |
| `job` | `GET …/compose-jobs/{jobId}?from=<n>` (neben `compose`, nicht darunter) | Phase, Ergebnis, Dienststatus, Ausgabezeilen; `peek()`, nur derselbe Benutzer | – | 5 s |
| `job.cancel` | `POST …/compose-jobs/{jobId}/cancel` | bricht den laufenden `up` ab; Verwaltungszugriff und derselbe Benutzer | 1 KiB | 15 s |
| `network.create` | `POST /{name}/networks` | §9 | 2 KiB | 30 s |
| `volume.create` | `POST /{name}/volumes` | `{volume, confirmNonce}` | 1 KiB | 30 s |
| `stop`, `start` | `POST /{name}/stop`, `/start` | Engine-API, nur eigene Container (SC-19, §11) → Job | 1 KiB | Job |
| `remove.preview`, `remove` | `POST /{name}/remove/preview`, `/remove` | §11 | 1 KiB | wie stack-remove |
| `unregister` | `DELETE /{name}` | `{confirmName}`; nur Eigentümer (N-2, §11), nur ohne eigene Container und Netzwerke des Projekts | 1 KiB | 10 s |

`check`: `source` = `file` (Datei im Ordner) oder `deployed` (gespeichertes Modell; Profile aus dem Stand); `revision` nur bei `file`; `pull` = `missing` oder `always`; `profiles` ⊆ `config --profiles`, je `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`, ≤ 16; `waitSeconds` 10–600, Standard 60.

**Variablen:** Schlüssel `^[A-Za-z_][A-Za-z0-9_]{0,127}$`; abgelehnt (ohne Rücksicht auf Groß/Klein) Präfix `COMPOSE_` sowie `PATH`, `HOME`, `LANG`, `DOCKER_HOST`, `DOCKER_CONFIG` (die Prozessumgebung würde sie überdecken). Wert gültiges UTF-8 ohne NUL, CR, LF, ≤ 4 KiB (mehrzeilig: `secrets: file:`); ≤ 128 Einträge, zusammen ≤ 64 KiB. Variablendatei: `KEY='…'`, `'` als `\'` (PL §3); Werte, die auf `\` enden oder `\'` enthalten → `compose_variable_invalid`.

**`vars.import` (E-2):** Fehlt nur die `.env`, `404 compose_file_missing` mit `reason: "dotenv"`; fehlt Ordner oder Compose-Datei, ohne `reason`. Strenger Zeilenleser für `KEY=wert`, `KEY='wert'`, `KEY="wert"` ohne Escapes, Kommentare, Leerzeilen. Alles andere und gesperrte Namen landen in `skipped` (Zeile, Grund; nie der Wert). ≤ 64 KiB.

**Raten:** `check` 1 gleichzeitig je Benutzer, 2 helperweit, 6/min → `429`. `register`/`save`/`vars` 20/min. `deploy`, `stop`, `start`, `remove` halten `jobs.run` (helperweit 1, gemeinsam mit Bearbeiten, Anlegen, Entfernen) → `409 busy`. Läuft ein Job dieses Stacks, antworten auch `register`, `save`, `vars.save`, `vars.import` und `unregister` mit `409 busy`.

**Fehlercodes** (bestehende: `bad_request`, `invalid_input`, `elevation_required`, `denied`, `stack_not_found`, `stack_exists`, `stack_revision_conflict`, `stack_storage_invalid`, `stack_limit`, `stack_unavailable`, `conflict`, `busy`, `rate_limited`, `too_many_confirmations`, `docker_unavailable`). Neu, in `API.md` und `de.json` (Jelena):

| HTTP | Code | Bedeutung |
|---|---|---|
| 403 | `compose_file_unreadable`, `compose_file_readonly` | Rechte des Handelnden reichen nicht; `readonly` auch für Variablen |
| 403 | `compose_owner_changed` | Datei oder Ordner gehört nicht mehr dem eingetragenen Eigentümer (§3.3) |
| 404/409 | `compose_file_missing`, `compose_file_exists` | |
| 422 | `compose_file_invalid`, `compose_dir_invalid` | Symlink, zu groß, kein UTF-8; Ordnerregel |
| 503 | `compose_unavailable` + `reason` | Stacks abgeschaltet (§5.0) |
| 422 | `compose_invalid` + `findings[]`, `composeOutput` | `config` gescheitert oder Modell abgelehnt |
| 422 | `compose_variable_invalid` | Name oder Wert |
| 409 | `compose_ack_required` | `acknowledged` unvollständig |
| 409 | `compose_previous_unavailable` | kein Stand oder Image fehlt |

Jobausgänge: `applied`, `failed`, `cancelled`, `interrupted`, `removed`, `remove_partial`.

## 5. Aufrufe

Binary direkt, ohne Docker-CLI: `/usr/libexec/docker/cli-plugins/docker-compose` (Debian, docker-ce; Fedora/RHEL gleicher Pfad; Arch `/usr/lib/docker/cli-plugins/`, ungeprüft). **SC-9** Keine Suche in `PATH` oder `~/.docker`.

### 5.0 Verfügbarkeit (F-6)

**SC-15** Der Helper startet immer, auch ohne Compose. Er prüft beim ersten `list` und vor jeder anderen `compose`-Operation:

| `reason` | Bedingung |
|---|---|
| `compose_missing` | Binary fehlt am festen Pfad |
| `compose_untrusted` | Datei oder ein Elternordner gehört nicht root oder ist für g/o schreibbar |
| `compose_outdated` | `docker-compose version --short` < 2.30.2, nicht auswertbar oder nicht in 5 s |
| `dbus_missing` | systemd nicht PID 1 (`/run/systemd/system`) oder `/run/dbus/system_bus_socket` fehlt (wie stack-folders §5) |
| `docker_socket_unusable` | Der aufgelöste Pfad passt nicht zu `^/[A-Za-z0-9._/-]+$`, ist kein Socket, gehört nicht root, hat Gruppe 0, ist nicht `g+rw` oder ist `o+w`, oder ein Elternordner gehört nicht root bzw. ist für g/o schreibbar |

- Der aufgelöste Socket-Pfad gilt für `BindPaths=` und `DOCKER_HOST`, seine numerische GID für `SupplementaryGroups=`.
- Die Version ermittelt ein Kindprozess des Helpers mit fester argv und leerer Umgebung; erst nach der Besitzerprüfung. Das Ergebnis wird gemerkt, bis sich Gerät, Inode oder Änderungszeit des Binarys ändern. Nach der Installation ist kein Neustart nötig.
- Liegt ein Grund vor: `list` antwortet weiter (nur Anzeige) mit `availability {ok:false, reason, version, minVersion:"2.30.2"}`, **jede andere** `compose`-Operation mit `503 compose_unavailable`. Container, Netzwerke und Monitoring bleiben unberührt; einzelne Stack-Container lassen sich weiter starten und stoppen. Daten in `projects/` bleiben.
- Meldungen (Entwurf, Jelena): „Stacks sind abgeschaltet: Docker Compose fehlt. Installieren Sie `docker-compose-plugin` ab 2.30.2 aus dem Docker-Repository.“; bei `compose_outdated` mit gefundener Version; bei `dbus_missing` „… der System-D-Bus fehlt. Installieren Sie `dbus`.“

Alle Läufe sind transiente Units mit **festem** Namen (linux-standards §4); Protokoll, Ausgabegrenzen und Inaktiv-Nachweis wie stack-folders §7. Gemeinsame Eigenschaften (systemd 252 genügt): `NoNewPrivileges=yes`, `ProtectSystem=strict`, `PrivateTmp`, `PrivateDevices`, `PrivateNetwork=yes`, `ProtectProc=invisible`, `ProtectKernelTunables/Modules/Logs`, `ProtectControlGroups`, `ProtectClock`, `ProtectHostname`, `RestrictNamespaces`, `RestrictRealtime`, `LockPersonality`, `MemoryDenyWriteExecute`, `SystemCallArchitectures=native`, `SystemCallFilter=@system-service`, `SystemCallFilter=~@privileged @resources @aio` (`@aio` sperrt `io_uring`, das an `RestrictAddressFamilies=` vorbei Sockets öffnet), `SystemCallErrorNumber=EPERM`, `UMask=0077`, `TasksMax=64`. Ein Golden-Test hält jede argv vollständig fest.

`RestrictAddressFamilies=` bei diesen transienten Units: **leerer Wert** = keine Socket-Familie (über D-Bus wird die leere Allow-Liste zu `none`; `dbus-execute.c` v252 und v257, VM-Nachweis SF-T-31), sonst `AF_UNIX`. `systemd-run -p …=none` scheitert mit `Invalid argument`. `none` gilt nur in Unit-Dateien; dort hebt der leere Wert die Beschränkung auf.

**Pfade und argv:** systemd ersetzt `$VAR` in der argv einer transienten Unit. Ordner, Name, Profile und Dateiname stehen deshalb nie in der argv einer Unit, sondern kommen über stdin zum Worker.

### 5.1 Datei-Worker `dockpit-stackfile.service`

`/usr/bin/dockpit-helper stackfile-worker`, Auftrag (`read|write|create|dotenv`, Ordner, Dateiname, Revision, Inhalt) über stdin. `User=<admin>`, `CapabilityBoundingSet=`, `RestrictAddressFamilies=` (leer), `ProtectHome=tmpfs`, dazu `BindReadOnlyPaths=/home` (Lesen) bzw. `BindPaths=/home/<admin>` (Schreiben), `RuntimeMaxSec=10`, `MemoryMax=128M`. Zusätzlich nach der Sperrzeile `SystemCallFilter=fchown`: `@privileged` enthält `@chown`, ohne die Ausnahme scheitert der Gruppenerhalt aus §3.3 mit `EPERM` (in B0 belegt, von Elena abgezeichnet; nur diese Unit).

### 5.2 `config` in `dockpit-stackconfig.service`

`User=<handelnder Admin>` (GID und Zusatzgruppen setzt systemd aus der Benutzerdatenbank), `CapabilityBoundingSet=`, `ProtectHome=tmpfs`, `BindReadOnlyPaths=/home`, `RestrictAddressFamilies=` (leer; in B0 belegt, dass `config` ohne Socket läuft), `InaccessiblePaths=-` wie `inaccessible()` in `secretfolder/unit.go` (Positivliste, auch abweichende `--socket`/`--docker-socket`; die Funktion wird vor Schritt 5 gemeinsam nutzbar gemacht), dazu `/run/dockpit-compose`, `/var/lib/dockpit`, `/var/lib/dockpit-helper`, `RuntimeMaxSec=30`, `MemoryMax=512M`. `PrivateNetwork=yes` verhindert entfernte Abrufe auch dann, wenn ein Compose-Schalter versagt.

Programm: `/usr/bin/dockpit-helper stackconfig-worker`. Er bekommt Plan, YAML-Bytes (genau die der Revision) und Variablen über stdin, schreibt die Variablen in eine `0600`-Datei in seinem `PrivateTmp` und startet mit **leerer, fester Umgebung** (entspricht `env -i`):

```
PATH=/usr/sbin:/usr/bin:/sbin:/bin    LANG=C.UTF-8
HOME=<Home des Eigentümers>          DOCKER_CONFIG=<leerer Ordner in PrivateTmp>
DOCKER_HOST=unix:///nonexistent/docker.sock
COMPOSE_EXPERIMENTAL_GIT_REMOTE=0     COMPOSE_EXPERIMENTAL_OCI_REMOTE=0
COMPOSE_ANSI=never                    COMPOSE_MENU=false

docker-compose --ansi never --progress plain -p <name> --project-directory <dir>
    --env-file <vars> [--profile <p>]… -f - config --format json
```

Zuvor `… config --profiles` und `… config --variables --format json` (fehlende Pflichtvariablen als Befund je Name). **Nur** `HOME` ist das des Eigentümers (`User=` bleibt der handelnde Admin), damit `~` und `${HOME}` wie auf dessen Konsole aufgelöst werden. `--env-file` steht **immer**, auch leer; damit liest Compose die `.env` des Ordners nicht (PL §1), außer bei `include` ohne `env_file` (B0, §22.4).

**SC-16 Die Worker-Ausgabe ist nicht vertrauenswürdig** (Compose läuft unter der UID des Admins und parst seine Datei). Modell, Ablehnungen, Sperrliste und Warnungen wertet **nur der Helper** aus: strikt dekodiert, Zahlen als `UseNumber`, Größengrenze vor dem Lesen (Modell ≤ 2 MiB), ein Überschreiten bricht ab. Der Worker liefert dazu nur Rohdaten: das Modell, die Liste der Eingabedateien und je Datei den Inhalts-Hash. Aufgelösten Pfad, UID, GID, Modus und ACL ermittelt der Helper **selbst** (nur Metadaten, SC-4).

**`config -f -`** mit `--project-directory` löst relative `env_file`, `include`, `extends` und Binds richtig auf (B0, ab 2.30.2). **`include` ohne `env_file`** liest die `.env` neben der eingebundenen Datei trotz `--env-file`: Sie ist Eingabedatei und löst die Warnung `dotenv_included` aus. `--env-file`-Variablen haben Vorrang; `extends` liest keine `.env`.

**SC-22 Eingabedateien.** Dockpit interpoliert nie selbst. Variablen in `include` (`path`, `env_file`, `project_directory`), `extends` (`file`, `service`), `env_file` (auch `path`, `required`, `format`) und `label_file` sind erlaubt (V-2).

Ablauf im Config-Worker: zuerst das echte `config`. Scheitert es (auch an `${X:?…}`), wird dessen Meldung gezeigt und nichts weiter getan. Danach baut ein eigener YAML-Lauf die Liste, über alle Dokumente jeder Datei, mit Ankern, `<<` und `!reset`/`!override`, je Kontext in zwei Schritten:

1. **Zeichenketten auflösen.** Die Werte der genannten Schlüssel stehen unverändert als Label-Werte eines Sondendienstes, als JSON erzeugt. `config --format json` löst sie auf.
2. **Folgen.** Aus den Ergebnissen entstehen die Pfade und die nächsten Kontexte.

- **Kontexte:** Hauptprojekt (dieselbe argv, Umgebung, `--env-file`, `-p` und das Arbeitsverzeichnis nach K-1, nur `-f` zeigt auf die Sonde) und je `include`-Eintrag ein weiterer. Seine Sonde liegt in `PrivateTmp` und wird über eine Spiegelkette aus `include`-Einträgen geladen, eine Ebene je echter Ebene, mit dem aufgelösten `project_directory` und den aufgelösten `env_file`. Hat das Original kein `env_file`, hat auch der Spiegel keins, damit Compose dieselbe `.env` wählt. `extends` eröffnet keinen Kontext.
- **Arbeitsverzeichnis (K-1):** Der Config-Worker startet jeden Compose-Aufruf (`config` in allen Formen und jede Sonde) mit `cmd.Dir` = aufgelöster Projektordner. Er steht nicht in der Unit-argv und nicht als `WorkingDirectory=` an der Unit. Lässt er sich nicht setzen, Abbruch.
- **Include-Tiefe (K-2):** Die Hauptdatei hat Tiefe 0, eine von ihr eingebundene Datei Tiefe 1. Unter Compose < 5.8.0 führt jedes `include` in einer Datei der Tiefe 2 zur Ablehnung `include_too_deep`, unabhängig von seiner Form. Verglichen wird die bei der Verfügbarkeitsprüfung (§5.0) ermittelte Version numerisch nach Haupt-, Neben- und Patchstand; eine Vorabversion von 5.8.0 zählt als älter. Die Meldung nennt 5.8.0 als nötige Version. Ab 5.8.0 gilt nur die Grenze von 16 Kontexten. Die Mindestversion bleibt 2.30.2 (V-1).
- **`project_directory` (K-3):** Ist `include.project_directory` nach dem Auflösen nicht leer, muss es, gegen die Basis der deklarierenden Datei verbunden, ein vorhandener Ordner sein (Symlinks werden verfolgt). Fehlt er, ist er kein Ordner oder für den Admin nicht prüfbar, folgt die Ablehnung `include_project_directory_invalid`. Das gilt in jeder Tiefe, unter allen Versionen und in der Vorher- wie in der Nachher-Liste.
- Eingesetzte Zeichenketten sind mit `$` → `$$` maskiert. Vor jedem Dateizugriff wird entmaskiert.
- **Basisverzeichnisse:** `include.path`, `include.env_file` und `project_directory` relativ zum Verzeichnis, gegen das die deklarierende Datei auflöst. Pfade in einer eingebundenen Datei relativ zu deren Projektordner. Pfade in einer `extends`-Datei relativ zu deren Ordner. Ohne `project_directory` ist es der Ordner der ersten Datei aus `path`.
- **Menge:** Hauptdatei, alle `include`- und `extends`-Dateien, Include-env-Dateien und -`.env`, `env_file`, `label_file`, dazu `secrets`/`configs file:` aus dem Modell. Mögliche, aber fehlende Dateien (Include-`.env`, `env_file` mit `required: false`, Dienste inaktiver Profile) stehen als „fehlt“ in der Menge, ihre Ordner zählen für `foreign_draft`.
- **Grenzen:** 32 Dateien, 16 Include-Kontexte, Zyklen abgelehnt. Der Worker arbeitet höchstens 28 s; danach Befund `config_timeout`.
- **Fail closed:** unbekannte Form, scheiternde Sonde, leerer Pfad (außer leerem `project_directory` = nicht gesetzt) oder nach der Auflösung eine entfernte Quelle → Ablehnung.
- **Regeln auf den Ergebnissen:** Der root-Helper löst jeden Pfad selbst auf (nur Metadaten, §7), wendet die Sperrliste an und ermittelt Besitzer, Modus und ACL (SC-16). Ein Treffer der Sperrliste → `path_protected`.
- **Vorher und nachher:** Liste und Hashes werden vor und nach dem maßgeblichen `config` vollständig neu gebildet, gehasht werden die tatsächlich geparsten Bytes. Jede Abweichung → `409 conflict`.
- **Gegenprobe:** Ab Compose 2.35.0 muss jede Datei aus `config --no-env-resolution` (`env_file`, `label_file`) in der Liste stehen, sonst Ablehnung.

**Je neuer Compose-Version** (Haupt- und Nebenversion), die freigegeben werden soll, werden `paths/resolve.go` und `schema/compose-spec.json` des zugehörigen `compose-go` gegen SC-22 und die Schlüssellisten aus §6 abgeglichen und der Korpus SC-V-3 wiederholt.

Variablen geben keine neue Macht: `config` läuft als handelnder Admin ohne Netz und Socket. Wie bei Portainer zählen die in Dockpit gespeicherten Variablen; `${ENV_FILE:-.env}` kann auf der Konsole deshalb eine andere Datei wählen (`dotenv_differs`, „Aus .env übernehmen“).

### 5.3 `up` in `dockpit-compose-up.service`

**SC-17 Die `up`-Unit liest den Inhalt keiner vom Modell benannten Datei.** Compose liest `security_opt: seccomp=<pfad>` clientseitig (`parseSecurityOpts`, `pkg/compose/create.go`, v2.30.0 und v5.0.0) und legt den Inhalt in die Container-Konfiguration (`docker inspect`). Deshalb lehnt §6 solche Werte ab. `env_file`, `label_file`, `include`, `extends` kommen im Modell nicht vor (SC-11); Secret- und Config-Dateien öffnet dockerd. B0 hat die Invariante per `strace` mit 2.30.0 und 5.8.0 für Secrets, Configs, Binds und `security_opt` belegt (§22.2). B3 wiederholt den Nachweis mit dem echten Worker, Compose 2.30.2 und aktueller Version, mit einem Modell, das auch `use_api_socket`, `devices`, `gpus`, `deploy.resources.reservations.devices` und `…generic_resources` (K-6; Code `devices`, Wert ist der vollständige Wert des Schlüssels), `volumes_from`, `post_start`/`pre_stop`, `logging`, `blkio_config`, `sysctls` und Volumes vom Typ `image` enthält. **Je neuer Compose-Hauptversion wird sie erneut belegt**.

**Benutzer und Eigenschaften (B0, Elena 2026-12-22):** `DynamicUser=yes`, `SupplementaryGroups=<GID des Sockets>`, `LoadCredential=env:/run/dockpit-compose/<jobId>.env`, `TemporaryFileSystem=/run:ro`, `BindPaths=<aufgelöster Socket>`, `InaccessiblePaths=-/var/lib/dockpit -/var/lib/dockpit-helper`, `ProtectHome=yes`, `RestrictAddressFamilies=AF_UNIX`, `CapabilityBoundingSet=`, `RuntimeMaxSec=1800`, `TimeoutStopSec=30`, `MemoryMax=1G`, `LimitCORE=0`, dazu §5. Nur wenn eine Registry-Anmeldung passt, zusätzlich `LoadCredential=config.json:/run/dockpit-compose/<jobId>.auth` ([updates-registry-settings.md](updates-registry-settings.md) §4). Die `.env`-Quelle gibt es immer, ohne Werte leer. `--env-file` ist immer `/run/credentials/dockpit-compose-up.service/env`. Es gibt **keinen** Rückfall auf root und **keinen** Kindprozess des Helpers. Scheitert die Unit, endet der Job als `failed`. Jede Lockerung braucht eine neue Freigabe. Die Sandbox begrenzt nicht, was das Modell über den Docker-Socket tut (der Socket ist root); dafür gibt es §6, Bestätigung und Audit. Images lädt dockerd, die Unit braucht kein Netz.

**SC-20 Selbstprüfung:** Vor dem Start von Compose verlangt der Worker: effektive UID ≠ 0; `/run/dbus/system_bus_socket`, `/run/systemd/private` und der Helper-Socket (auch ein abweichend konfigurierter) liefern `ENOENT`; `/proc/self/net/dev` kennt nur `lo`; `/home` ist nicht lesbar. Sonst Abbruch (`sandbox_incomplete`), kein `up`. Der config-Worker verlangt entsprechend, dass `socket()` scheitert. Grund: systemd kann Sandboxing still weglassen.

Programm: `/usr/bin/dockpit-helper compose-up-worker`. Eine transiente Unit erbt die Umgebung des Dienstmanagers (`DefaultEnvironment=`, `systemctl set-environment`); der Worker startet Compose deshalb mit **fester `cmd.Env`** wie §5.2, aber `HOME` leer, `DOCKER_HOST=unix://<-docker-socket des Helpers>`, zusätzlich `COMPOSE_REMOVE_ORPHANS=0`. Auftrag (Name, Ordner, Profile, `pull`, Modell) über stdin. *`DOCKER_CONFIG` leer in der `up`-Unit: Ersetzt durch [updates-registry-settings.md](updates-registry-settings.md) §4, nur wenn eine Anmeldung passt.*

```
docker-compose --ansi never --progress plain -p <name> --project-directory <dir>
    --env-file /run/credentials/dockpit-compose-up.service/env [--profile <p>]…
    -f - up -d --no-build --pull <missing|always|never> [--force-recreate]
```

- Modell über stdin, danach EOF. Eine Rückfrage von Compose (z. B. „Volume neu anlegen, Daten gehen verloren?“) bleibt so unbeantwortet, `-y` gibt es nicht (SC-8). B0: Bei abweichender Volume- oder Netzkonfiguration bleiben die Daten und der Job hängt nicht; Netzabweichungen siehe `network_config_diverged` (§6).
- Die `.env`-Datei (`/run/dockpit-compose/<jobId>.env`) enthält nur die von `secrets: environment:` und `configs: environment:` genannten Namen, nie als Prozessumgebung (PL §3), und wird nach dem Job und beim Helper-Start gelöscht. Jeder dieser Namen aus dem Modell muss die Schlüssel-Regex aus §4 samt Sperrnamen erfüllen, sonst Ablehnung (Zeileninjektion).
- **SC-10** Vor dem Start: Modell und Variablendatei ohne Schlüssel `COMPOSE_*`.
- B0: `up -p <name>` über das Plugin-Binary ohne Docker-CLI und mit unsichtbarem `--project-directory` funktioniert; Compose prüft Bind-Quellen nicht und macht auf Secret-Quellen nur ein `stat`.

## 6. Modellprüfung (`check`)

Ablehnungen, Sperrliste, Secret-Leserecht (als handelnder Admin) und Warnungen laufen bei **beiden** Quellen (`file` und `deployed`); bei `deployed` entfallen nur Datei lesen und `config`.

Reihenfolge: Erhöhung → Datei lesen → `config` → Eingabeliste (SC-22) → Modell dekodieren (≤ 2 MiB, ≤ 64 Dienste, 32 Netzwerke, 64 Volumes) → Ablehnungen → Pfade (§7) → Docker-Zustand (§9, §10) → Warnungen → Nonce. **Nie `--dry-run`** (fragt Registry und startet Provider-Suche).

**Ablehnungen** (Befund mit Dienst, Schlüssel, Zeile):

| Modell | Befund |
|---|---|
| `provider`, `models` (oben oder am Dienst) | startet Programme auf dem Host |
| `build` (auch neben `image`) | vorerst nicht unterstützt |
| entfernte `include`/`extends` | Fehler von `config` → `remote_source_disabled` |
| Label mit `io.dockpit.` oder `com.docker.compose.` an Dienst, Netzwerk, Volume, auch `services.*.volumes[].volume.labels` | reserviert (`label_reserved`); Compose-Labels würden Eigentum und Übernahme fälschen |
| `security_opt` `seccomp` mit anderem Wert als `unconfined` oder `builtin` (Trenner wie Compose: erstes `=`, ohne `=` das erste `:`); `builtin` nur ab Compose 2.33.0, ältere lesen es als Dateinamen | `seccomp_profile_unsupported` (SC-17). Inline-JSON ist über Compose nicht möglich. Die Meldung sagt, dass eigene Profile nicht unterstützt werden; sie **rät nie zu `seccomp=unconfined`** |
| `credential_spec` | liest bzw. verweist auf Host-Dateien, nur Windows |
| Name in `secrets`/`configs: environment:` verletzt die Schlüssel-Regel aus §4 | `env_name_invalid` |
| Pfad mit `$` nach Entmaskieren oder nicht auflösbar (§7) | `path_invalid` |
| Sperrliste (§7) | `path_protected` |
| Dienst ohne `image`; `container_name` eines fremden Containers | |
| `services.*.pre_start` (K-4) | `compose_key_unsupported`: eigene Container-Angabe mit Binds, `env_file` und `label_file` |
| oberstes `jobs` (K-4) | `compose_key_unsupported` |
| unbekannter Schlüssel auf oberster Ebene oder Dienstebene (K-5) | `compose_key_unsupported` |

**K-4/K-5, Geltung:** Geprüft werden das Modell (beide Quellen; maßgeblich, weil nur der Helper es bewertet, SC-16) und im YAML-Lauf jede Datei der Eingabeliste: oberste Ebene jeder Datei, Dienstebene jedes Dienstes, den SC-22 auswertet. Schon das Vorkommen lehnt ab, auch leer, `null` oder an einem Dienst mit inaktivem Profil. `<<` wird vorher aufgelöst, per `!reset` entfernte Schlüssel zählen nicht.

**Bekannt (abschließend)** sind auf oberster Ebene `version`, `name`, `include`, `services`, `models`, `networks`, `volumes`, `secrets`, `configs`, `jobs` und `x-…`, auf Dienstebene die Schlüssel des Dienstschemas von `compose-go` 2.17.0 (Compose 5.8.0) und `x-…`. Für `models`, `jobs`, `build`, `provider` und `pre_start` gelten die Ablehnungen oben. Die Liste steht fest im Helper und wird nur nach Sicherheitsprüfung erweitert. „Bekannt“ heißt nicht „harmlos“: Ein bekannter, nicht bewerteter Schlüssel bleibt `unreviewed_key`.

**Änderungen am Modell (abschließend):** `label_file` je Dienst entfernen (die Labels stehen schon unter `labels`; PL Folge 4, einmalige Neuerstellung gegenüber der Konsole, Hinweis); aufgelöste Symlinks bei `secrets`/`configs file:` (§7); `name` = Stack-Name. Sonst bleibt das Modell byte-gleich, `$$` eingeschlossen. Jeder vom Helper eingesetzte String wird mit `$` → `$$` maskiert, weil `up` das Modell erneut interpoliert. **SC-18** Nach dem Ändern werden **alle** Pfade des fertigen Modells entmaskiert und erneut nach §7 geprüft. **SC-11** Nach der Änderung dürfen `label_file`, `env_file`, `extends`, `include`, `build`, `provider`, `pre_start` und oberstes `jobs` an den Compose-Positionen nirgends vorkommen, sonst Abbruch `500`.

**Warnungen (C-2, blockieren nicht):** `privileged`, `use_api_socket`, `devices`, `device_cgroup_rules`, `gpus`, `cap_add`, `pid`/`ipc`/`uts`/`cgroup`/`userns_mode`/`network_mode: host`, `network_mode`/`pid: container:…`, `volumes_from`, `security_opt`, `sysctls`, `cgroup_parent`, `runtime`, `group_add`, privilegierte `post_start`/`pre_stop`, jeder Bind (eigene Stufe **hoch** für `/`, `/etc`, `/var`, `/var/lib`, `/run`, `/root`, `/home`, Docker-Socket, `/var/lib/docker`), Bind-Optionen (`propagation`, `selinux`, `recursive`), Volume mit `driver_opts` (besonders `o: bind`), `bind_unreadable`, `reserved_port`, `name_ignored`, `override_ignored`, `dotenv_differs`, `orphaned_services`, `volume_config_diverged` („Änderung wird nicht angewendet, Daten bleiben“), `dotenv_included`, ein Volume-Treiber ungleich `local` (auch ohne `driver_opts`), dazu:

- `network_config_diverged` (**hoch**): explizit gesetzte Netzeigenschaften weichen vom vorhandenen Netz ab. Keine Ablehnung (Erkennung nur heuristisch). Text: Das Bereitstellen kann den Stack angehalten zurücklassen; ältere Compose-Versionen wenden die Änderung nicht an.

- `bind_contains_project` (**hoch**): beschreibbarer Bind oder beschreibbar eingebundenes Volume mit `device`, das die Compose-, eine Include-, `extends`- oder env-Datei umfasst (z. B. `./:/data`). Der Container kann das nächste Bereitstellen verändern; er zählt für `foreign_draft` als „andere“.
- `network_driver`: projektinternes Netz mit Treiber `macvlan`, `ipvlan`, `host` oder mit `driver_opts`.
- `foreign_resource`: nicht externes Volume oder Netz, dessen `name:` auf eine Ressource eines anderen Projekts zeigt.
- `logging_remote`: `logging.driver` außer `json-file`, `local`, `journald`, `none` (Logs verlassen den Host).

**Wert je Warncode** (kanonisches JSON, sortiert; Grundlage für Vergleich und Nonce):

| Code | Wert |
|---|---|
| Binds, `bind_unreadable`, `bind_contains_project`, `policy_bind_root` | Quelle (aufgelöst), Ziel, `ro`/`rw`, Bind-Optionen |
| `post_start`/`pre_stop` | Befehl, Benutzer, `privileged`, Umgebung des Hooks |
| Volume mit `driver_opts` oder fremdem Treiber, `network_driver`, `foreign_resource`, `volume_config_diverged` | Name, Treiber, alle Optionen |
| `network_config_diverged` | Name, Optionen, fremde Container |
| `dotenv_included` | Hash des Pfads und des Inhalts |
| `logging_remote` | Treiber und Optionen |
| `reserved_port` | Host-IP, Port, Protokoll |
| `policy_registry` | Image-Referenz |
| übrige Dienstschlüssel | vollständiger Wert des Schlüssels |
| `name_ignored`, `override_ignored`, `dotenv_differs`, `orphaned_services`, `unreviewed_key` | Name aus der Datei, Dateinamen, abweichende Schlüsselnamen, Dienstnamen bzw. Pfad und Wert |

**Host-Policy (F-1), nur Warnungen:** `policy_bind_root` (Bind außerhalb `bindRoots`), `policy_registry` (Image aus nicht gelisteter Registry), `policy_host_network` (`allowHostNetwork: false`), `policy_cap_add` (nicht in `allowCapAdd`), `policy_device` (nicht in `allowDevices`), `policy_unreadable` (Policy fehlt oder ungültig, Vergleich entfällt). Keine davon lehnt ab; sie unterliegen F-2 wie alle Warnungen. Die Sperrliste (§7) ist keine Policy und gilt immer.

**Nicht bewertet:** Der Helper führt eine Liste harmloser und bewerteter Schlüssel je Ebene (`x-…` zählt als harmlos). Jeder andere bekannte Schlüssel und jeder unbekannte Schlüssel unterhalb der Dienstebene oder in `networks`, `volumes`, `secrets`, `configs` erscheint sichtbar als `unreviewed_key` mit Pfad. Unbekannte Schlüssel auf oberster Ebene und Dienstebene werden abgelehnt (K-5).

**Meldungen:** Zeilennummern bestimmt Dockpit selbst aus dem YAML (yaml.v3-Knoten zum Schlüsselpfad der obersten Datei; aus `include` ohne Zeile). Compose-Text steht zusätzlich in `composeOutput` (≤ 8 KiB, bereinigt, nur in der Antwort). Der Worker erfasst bis 64 KiB von stderr; der Helper maskiert und kürzt danach. Ist die Erfassung voll, entfallen vorher die letzten 4 KiB, damit kein angeschnittener Wert bleibt.

**Zu viele Warnungen:** Mehr als 500 lassen sich nicht vollständig bestätigen → Ablehnung `model_limit`, nie eine gekürzte Liste.

**Bestätigungen (`acknowledged`, C-3):** `check` liefert `needsAck`; ist es leer, ruft die Oberfläche `deploy` sofort auf.

| Wert | Wann |
|---|---|
| `warnings` | Warnungen, die nicht im letzten erfolgreichen Stand standen, neu oder mit geändertem Wert (Vergleich Code + Dienst + Wert). Beim ersten Bereitstellen sind alle neu; ohne Warnungen kein Dialog (F-2) |
| `takeover` | §10, zusätzlich `confirmName` (F-3) |
| `foreign_draft` | N-1, siehe unten |

**Eingabedateien** bestimmt SC-22 (§5.2). Aufgelösten Pfad, UID, GID, Modus und ACL ermittelt der Helper selbst (SC-16). Ist die Liste nicht vollständig bestimmbar → Ablehnung.

**`foreign_draft` (N-1)** verlangt beides:

1. **Andere können schreiben:** eine Eingabedatei oder ein Ordner darüber (bis zum Home, außerhalb davon bis `/`; bei Symlinks Link- und Zielkette) gehört weder dem Handelnden noch root, oder ist für g oder o oder per ACL für andere schreibbar; oder ein vorhandener Container **irgendeines** Projekts (auch gestoppt) bindet eine Eingabedatei oder einen Ordner darüber beschreibbar ein (Engine-API, auch Volumes mit `device`); oder im eigenen Modell liegt `bind_contains_project` vor (Bind oder Volume mit `device`); oder der Handelnde ist nicht der Eigentümer (dieser ändert die Variablen).
2. **Die Eingaben haben sich geändert:** Menge, aufgelöster Pfad oder SHA-256 der Eingabedateien oder `varsRevision` **oder der Modell-Hash** weichen vom letzten erfolgreichen Bereitstellen ab, oder es gibt keines. Der Modell-Hash sichert gegen Parser-Abweichung und Hin-und-Zurück-Tausch.

Für Bedingung 1 und `bind_contains_project` zählt neben dem aufgelösten Pfad jeder Symlink auf dem Weg dorthin: Wer den Link oder seinen Ordner beschreiben kann, bestimmt, was gelesen wird. Dasselbe gilt für den Zustands-Digest der Nonce.

Bei `compose_owner_changed` (§3.3) erscheint der Dialog immer. Private Dateien: ein Klick. Bei `source: deployed` werden nur die Secret- und Config-Dateien gelesen: Der Dialog erscheint auch dann, wenn ein anderer Schreibberechtigter (Bedingung 1, auf diese Dateien angewandt) sie seit dem letzten erfolgreichen Bereitstellen geändert haben kann (Hash oder aufgelöster Pfad weicht ab).

Der Dialog zeigt Eigentümer, Zeitpunkt, Images und die Liste der Eingabedateien und Binds, **immer mit dem aufgelösten Zielpfad** (ein Symlink `./x.env` kann auf Geheimnisse des Handelnden zeigen, die so in Container gelangen).

**Nonce:** gebunden an Benutzer, SHA-256 des Erhöhungs-Tokens, Stack, `source`, Revision, `varsRevision`, Profile, `pull`, `waitSeconds`, Modell-Hash, **SHA-256 der vollständigen Warnliste (Code, Dienst, Wert)**, Eingabedateien-Hashes, Zustands-Digest (Projekt-Container samt IDs, Netzwerke, Volumes, Pfadbefunde, Container mit Schreibzugriff auf Eingaben) und `needsAck`; einmalig, 2 min. Ändert sich etwas davon → neue Bestätigung.

## 7. Pfade

`check` prüft Leserechte im Config-Worker **als handelnder Admin**, die Sperrliste prüft der root-Helper; beides bei beiden Quellen, `deploy` wiederholt alles.

| Quelle | Regel |
|---|---|
| `secrets: file:`, `configs: file:` | Muss als Admin zum Lesen zu öffnen sein, reguläre Datei, ≤ 1 MiB, sonst **Ablehnung** (S-2). Inhalt wird nur gehasht (§8). Führt ein Symlink woandershin, trägt das Modell den aufgelösten Pfad, mit `$` → `$$`; enthält er `$`, **Ablehnung** `path_invalid` |
| Bind, vorhanden, unlesbar (auch Elternordner) | Warnung `bind_unreadable` |
| Bind, vorhanden | Warnungen nach §6 |
| Bind fehlt, unter `/home/<Admin>/` | anlegen (E-5): Regeln EF-10/EF-11 und Unit `dockpit-stackdir` aus stack-env-folders §5 (inkl. Ausschlüsse `~/bin`, Name mit Punkt, `read_only`) |
| Bind fehlt, sonst | **Ablehnung** `bind_source_missing` mit Befehl zum Kopieren, wo sicher möglich |
| unter `/tmp`, `/var/tmp`, `/root`, `/run/user`: geschrieben, aufgelöst **oder** als Zwischenziel eines Links; **unterhalb** von `/usr/lib/modules` (auch über `/lib`; der Ordner selbst bleibt erlaubt, §24) | Ablehnung `bind_source_unverifiable` (Helper sieht eigene Ansicht) |

- **SC-12 Sperrliste:** Bind-Quelle, `driver_opts.device`, jeder absolute Pfad in `driver_opts.o` (insbesondere jeder Eintrag von `lowerdir`, `upperdir`, `workdir`) und `secrets`/`configs file:` werden abgelehnt, wenn sie gleich oder unter `/run/dockpit`, `/run/dockpit-compose`, `/run/credentials` (ganz, auch der Ordner selbst: dort liegen die Credentials der Units, darunter die Registry-Anmeldungen eines laufenden `up`; [updates-registry-settings.md](updates-registry-settings.md) UR-7), `/var/lib/dockpit`, `/var/lib/dockpit-helper` liegen. **Alles unter `/proc/<Zahl|self|thread-self>` ist abgelehnt, einschließlich dieses Ordners selbst** (Magic-Links wie `/proc/1/root/…` umgehen jede Pfadprüfung). `/proc` selbst, seine nicht numerischen Einträge und `/sys/fs/cgroup` sind Warnung **hoch**. Übergeordnete Ordner (`/`, `/var`, `/run`, `/sys`) bleiben nach C-2 Warnung; der Text sagt, dass sie Dockpits Geheimnisse einschließen.
- **Auflösung:** durch den root-Helper, Komponente für Komponente, nur Metadaten (`Lstat`, `Readlink`), auch über Links in root-only-Ordnern und über `/var/run`. Bei noch fehlenden Quellen wird der vorhandene Teil aufgelöst und der Rest angehängt. Jeder andere Fehler (Schleife, toter Link, kein Zugriff) = Ablehnung `path_invalid`. Geprüft werden der geschriebene **und** der aufgelöste Pfad.
- **Bei jedem Schritt der Auflösung**, bevor einem Link gefolgt wird, gelten die `/proc`-Regel, die Sperrliste und `bind_source_unverifiable`, also auch für Zwischenlinks (z. B. `/dev/fd` → `/proc/self/fd`). procfs an anderer Stelle erkennt der Helper per `statfs`; dort gilt dieselbe Regel relativ zum Einhängepunkt. Ist nicht die procfs-Wurzel eingehängt (`mountinfo`), Ablehnung.
- **Volume-Optionen (SC-21)** gelten für `driver: local`, im Modell und für vorhandene Volumes (auch `start`). `type` und die an `,` getrennten Teile von `o` werden exakt verglichen. `\` oder `"` in `o` oder `device` → `path_invalid`.
  1. `o` enthält `bind` oder `rbind`: `device` ist eine Bind-Quelle, unabhängig vom `type` (absolut, Sperrliste, Auflösung, Warnungen).
  2. Sonst nach `type`: `tmpfs`, `overlay`: `device` ist nur ein Name. `nfs`, `nfs4`, `cifs`: entfernte Quelle. `ext2`, `ext3`, `ext4`, `xfs`, `btrfs`, `vfat`, `exfat`: `device` absolut, Sperrliste und Auflösung, Warnung **hoch** (ganzer Datenträger). `zfs`: Datensatzname, Warnung **hoch**. Weder `type` noch `device`: gewöhnliches Volume.
  3. **Jede andere Kombination** → Ablehnung `volume_type_unsupported`, darunter `proc`, `sysfs`, `devtmpfs`, `debugfs`, `tracefs`, `cgroup`, `cgroup2`, `securityfs`, `bpf`, `efivarfs`, `binfmt_misc`, `mqueue`. Sie legen Kernel-Schnittstellen an der Sperrliste vorbei offen. Wer `/proc` oder `/sys` braucht, nutzt einen Bind mit Warnung.
  4. `lowerdir`, `lowerdir+`, `datadir+`, `upperdir`, `workdir`: jeder Eintrag (Trenner `:` und `::`) absolut, Sperrliste je Eintrag.
- **`volume.subpath`:** Bei Volumes mit `device` wird zusätzlich `device` plus `subpath` wie eine Bind-Quelle geprüft.
- **Vorhandene Volumes:** Für jedes Volume, das das Modell benutzt und das schon existiert (extern oder projekteigen), prüft der Helper die **tatsächlichen** Optionen aus der Engine-API, nicht nur das Modell. `start` prüft ebenso Mounts und Volume-Optionen der vorhandenen Container.
- Ob eine für den Admin unsichtbare Quelle existiert, prüft der root-Helper nur per `Lstat` (SC-4), damit dockerd keinen root-Ordner anlegt.
- Die Unit `dockpit-stackown` (Besitzerwechsel, P4) wird nicht verwendet; fehlt Schreibrecht für `user:`, bleibt die Warnung `bind_owner_manual` mit Befehl.
- **Restfenster (für Elena):** dockerd löst Pfade beim `up` und bei jedem Neustart als root auf. Wer danach Schreibrecht auf den Pfad hat, kann die Quelle durch einen Symlink ersetzen und so eine root-Datei einbinden. Für den bereitstellenden Admin ist das keine neue Macht (C-4); relevant ist es, wenn **andere** Konten oder Container in diesem Ordner schreiben dürfen (Warnung `source_parent_writable`).

## 8. `deploy`, Job, Erfolg

**Synchron (≤ 60 s):** Erhöhung → Nonce entnehmen → `acknowledged`/`confirmName` → `jobs.run.TryLock` → Datei lesen, `config`, §6, §7 erneut → Modell-Hash und Zustands-Digest vergleichen (`409 conflict`) → `job.json` → Audit `deploy_start` → `202`. Vom Client kommt kein Modell. Lässt sich `deploy_start` nicht schreiben, startet **kein** `up`.

**`source: deployed`:** kein `config`; Modell aus `deployed.json`. Ablehnungen, Sperrliste, Secret-Leserecht (handelnder Admin), Warnungen und die Übernahmeprüfung (§10) laufen wie bei `file`. Fehlt die Datei, handelt nur der Eigentümer (§3.3).

| Phase | Inhalt |
|---|---|
| `folders` | fehlende Bind-Ordner als Admin (kein Rückbau nach Fehler außer leeren, eigenen Ordnern) |
| `up` | §5.3 |
| `verify` | über die Engine-API, höchstens `waitSeconds` je Dienst |
| `done` | Stand speichern, Audit |

**`--force-recreate`:** Weicht der SHA-256 einer Secret-Datei, eines `configs.content`, einer Config-Datei oder eines `secrets: environment:`- bzw. `configs: environment:`-Werts vom letzten Stand ab, läuft `up` mit `--force-recreate` für den ganzen Stack (PL Folge 11). Die Vorschau sagt „alle Dienste werden neu erstellt“.

**SC-13 Erfolg** = Exit 0 **und** für jeden Dienst der gewählten Profile: alle Container vorhanden und entweder `running` (mit Healthcheck `healthy`) und 10 s ohne Neustart, oder mit Code 0 beendet und Restart-Policy `no`/`on-failure`. `deploy.replicas: 0` erwartet nichts. Kein `--wait` (Verhalten bei Einmal-Diensten versionsabhängig). Sonst `failed` mit Dienst und Zustand.

**Ausgabe:** stderr und stdout zeilenweise; ANSI- und Steuerzeichen entfernt, Zeile ≤ 1 KiB, Ringpuffer 500 Zeilen nur im Speicher, gespeicherte Werte ab 6 Zeichen maskiert (Hilfsschutz, keine Garantie). Abruf nur über `job` mit Verwaltungszugriff desselben Benutzers. Nach 1 h oder Neustart weg. Nie in Log, Journal, Audit.

**Ende ohne Erfolg:**

| Ereignis | Verhalten |
|---|---|
| Browser zu | Job läuft weiter |
| `cancel`, Zeitgrenze 30 min | `systemctl stop dockpit-compose-up.service`, Inaktiv-Nachweis → `cancelled` bzw. `failed` |
| SIGTERM am Helper (Upgrade) | dasselbe innerhalb `TimeoutStopSec=70s` → `interrupted`; kein neuer Schritt |
| Absturz, Reboot | Start: Units stoppen, `job.json` → `lastOutcome=interrupted`, Laufzeitdateien löschen. Kein automatisches `up` |

Nach jedem Ende ohne Erfolg bleibt `deployed.json`; die Antwort nennt den Zustand jedes Dienstes.

**Vorherigen Stand bereitstellen (E-6):** Knopf, wenn `lastOutcome` ∈ {`failed`, `cancelled`, `interrupted`} und `deployed.json` existiert. Ablauf `check {source:"deployed"}` → `deploy`, mit denselben Profilen, `--pull never`. Zeigt ein Image-Tag inzwischen auf eine andere ID als im Stand, setzt der Helper in diesem Lauf `image` auf die gespeicherte `sha256:…` (in B0 belegt; die Update-Anzeige muss mit dieser ID-Referenz umgehen, B4); fehlt das Image → `compose_previous_unavailable`. Neu hinzugekommene Dienste bleiben als Orphan laufen und werden genannt. Nicht zurückgesetzt: Daten in Volumes und Binds, Inhalte von Secret- und Config-Dateien.

**Images aktualisieren** (ersetzt `KindStackUpdate`, F-5; *ergänzt durch [updates-registry-settings.md](updates-registry-settings.md) §6.3 und §6.4: Auswahl je Dienst, Warnungen `origin_unverified` und `writable_layer`*): `check {source:"deployed", pull:"always"}` → `deploy`. Grundlage ist der bereitgestellte Stand, nie die Datei. Die Oberfläche sagt dabei, dass seither geänderte Variablen und Dateiänderungen **nicht** wirken. **Entfällt:** Auswahl je Image, Bindung an den geprüften Registry-Digest, `imageChanges` und `shared_tag` in der Vorschau, automatischer Rollback, `keepBackup`. Die Registry-Liste der Policy sperrt nicht mehr, sie warnt nur (F-1). Die Update-Anzeige (`GET /api/docker/updates`) bleibt. Der Stand enthält alte Image-IDs für den Rückweg, solange niemand die Images löscht.

**Profile:** Auswahl wird mit dem Stand gespeichert und bei `config`, `up`, Rückweg und Aktualisieren identisch übergeben (PL §4). Laufende Dienste nicht gewählter Profile bleiben und erscheinen als Orphan. Enthält das Modell keinen Dienst, lehnt `check` (beide Quellen) mit `compose_invalid` und `no_service_selected` ab, weil `up` sonst mit „no service selected“ scheitert; bei `file` ein Befund je verfügbarem Profil (`name`).

## 9. Fehlende Netzwerke, Volumes

`check` vergleicht externe Netzwerke und Volumes selbst mit Docker (PL Folge 15) und meldet `network_missing` / `volume_missing` mit Dienst, Schlüssel, Zeile. Projektinterne legt Compose an.

- **`network.create`** `{network, driver: "bridge"|"macvlan", parent?, subnet?, gateway?, ipRange?, confirmNonce}`. `network` muss ein im Modell dieser Nonce fehlendes externes Netz sein, `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`, nicht `bridge|host|none`, nicht ID-förmig. `bridge`: keine weiteren Felder. `macvlan`: `parent` aus den physischen, Bond-, Bridge- oder VLAN-Schnittstellen in `/sys/class/net`; `subnet` und `gateway` Pflicht, `gateway` und `ipRange` im Subnetz; keine Überschneidung mit anderen Docker-Netzen. Eigene Body-Struktur, keine freien `Options`. Die Nonce aus `check` wird nicht verbraucht, danach neues `check`. Hinweis: Host erreicht macvlan-Container nicht direkt; `ipRange` außerhalb des DHCP-Bereichs wählen.
- **`volume.create`**: Name aus dem Modell, Treiber `local`, keine Optionen.
- Beides bleibt beim Entfernen des Stacks stehen (extern).

## 10. Übernahme fremder Projekte (E-3)

Gibt es Container mit `com.docker.compose.project=<name>`, deren Label `working_dir` nicht der registrierte Ordner ist, meldet `check` `takeover` mit einer Gegenüberstellung je Dienst: ersetzte Container (Name alt → neu), Image, Mounts alt/neu (Volume ↔ Bind, Quelle), Netzwerke, Ports; Dienste, die fehlen (bleiben als Orphan); Volumes, die neu und **leer** entstehen oder nicht von Compose stammen; Herkunftsordner (z. B. Portainer `/data/compose/9`). Werte aus Inspect (Env, Labels) werden nicht angezeigt.

**SC-19** Die Prüfung läuft bei beiden Quellen. Die Bestätigung gilt für die **angezeigten Container-IDs**, nicht als Pauschal-Flag: sie stehen in der Nonce und danach in `project.json` (`takeover`). Kommt ein weiterer fremder Container dazu → neue Bestätigung. **Eigene Container** sind solche mit Projektlabel = Name und (`working_dir` = registrierter Ordner oder ID bestätigt).

Text: „Die bisherigen Container werden ersetzt. Daten ziehen nicht mit um. Das frühere Werkzeug (z. B. Portainer) darf den Stack nicht mehr bereitstellen.“ Für `network`: erst Daten aus `~/volumes/network` umziehen (E-3). Gelingt das erste `up` nicht, gibt es keinen gespeicherten Stand: Rückweg nur über das frühere Werkzeug, der Dialog sagt das. Alte Dockpit-Stacks erscheinen genauso als fremdes Projekt (S-4).

## 11. Stoppen, Starten, Entfernen (C-3)

- **Stoppen/Starten:** Engine-API, **nur eigene Container** (SC-19); fremde mit gleichem Projektlabel werden genannt, nicht angefasst. Abhängige zuerst bzw. zuletzt (Label `com.docker.compose.depends_on`, Format `dienst:bedingung:restart`, B0 §22.5; mehrere durch Komma getrennt ist nicht gemessen). Ein Klick, Audit. Start prüft vorher Mounts und Volume-Optionen gegen die Sperrliste.
- **Entfernen (alle erhöhten Admins):** Logik aus stack-remove (Vorschau, Klassen, Journal, Teilfehler), ohne `compose down`. Nur eigene Container (SC-19), statt `io.dockpit.stack`. Netzwerke des Projekts nur, wenn kein fremder Container dran hängt; externe Netze und Volumes nie. Volumes nur mit Häkchen und nur, wenn sie im gespeicherten Stand stehen oder an eigenen Containern hängen; **nie** Volumes mit fremdem Projektlabel oder an fremden Containern. **Namen eintippen**. Danach löscht nur ein Entfernen durch den Eigentümer `deployed.*`; entfernt ein anderer Admin, bleiben sie erhalten. Datei und Ordner im Home bleiben immer.
- **Registrierung löschen (N-2):** nur der Eigentümer (UID und Name). Gibt es das Konto `ownerName` nicht mehr oder hat es eine andere UID, jeder erhöhte Admin. „Gibt es nicht mehr“ gilt nur bei der eindeutigen Antwort „unbekannter Benutzer“; ein Fehler der Namensauflösung (NSS, LDAP) führt zur Ablehnung. Immer nur ohne eigene Container und Netzwerke; löscht `vars.json` und Stand, **Namen eintippen**, Audit (bei der Ausnahme mit altem Eigentümer und Grund). Grenze: Fällt LDAP/SSSD aus, kann die Namensauflösung fälschlich „unbekannter Benutzer“ statt eines Fehlers melden; dann darf ein anderer erhöhter Admin die Registrierung löschen (nie Datei, Ordner oder laufende Ressourcen).
- Einzelne Stack-Container bleiben in Bearbeiten und Entfernen gesperrt (`compose_managed`), mit Verweis auf den Stack.

## 12. Audit

`compose_<op>` in `dockpitd`, `helper_compose_<op>` im Helper; auch `denied` und Recovery. Felder: Zeit, Akteur, Request-ID, Stack, Job, Ordner, Dateirevision, `source`, Modell-Hash (SHA-256), Profile, `pull`, `forceRecreate`, Warnungscodes mit Dienst, bestätigte Kategorien (`warnings`, `takeover`, `foreign_draft`; nie die Warnwerte), `draftAuthor`, Übernahme (Container-IDs, alter Ordner), Images (Dienst, SHA-256 der Referenz, `imageId`; nach erfolgreichem Pull zusätzlich `RepoTags`/`RepoDigests` zur `imageId` aus der Engine, ohne Image nur der Hash), angelegte Ordner/Netze/Volumes, Ergebnis, Dauer. `vars.*`: nur Variablennamen; `reveal`: Name, Ergebnis. `deploy_start` synchron **vor** dem ersten Schreibzugriff; scheitert es, gibt es kein `up`. `vars.reveal` wird **vor** der Antwort auditiert; scheitert das, wird kein Wert geliefert. **Nie** Werte, YAML, Modell, Compose-Ausgabe, Nonce.

## 13. Unit und Paket

**Abhängigkeiten (F-6; ersetzt „Compose wird Paket-Abhängigkeit“ aus dem Plan):**

| | `.deb` heute | `.deb` neu |
|---|---|---|
| Compose | `Depends: docker-compose \| docker-compose-v2 \| docker-compose-plugin` | **aus `Depends` entfernt**; `Recommends: docker-compose-plugin (>= 2.30.2)` |
| D-Bus | `Recommends: default-dbus-system-bus \| dbus-system-bus` | unverändert `Recommends`; fehlt er, `dbus_missing` |
| Docker | `Depends: docker.io \| docker-ce` | unverändert |

- `apt install` installiert Empfehlungen standardmäßig mit und übergeht eine unerfüllbare (kein Docker-Repository): Dockpit installiert sich, Stacks bleiben aus. Mit `dpkg -i` oder `--no-install-recommends` ebenso. Maßgeblich ist allein die Prüfung im Helper, nicht der Paketstand; kein Hinweis im `postinst` (die Reihenfolge der Konfiguration ist für Empfehlungen nicht zugesichert).
- **Zu testen (SC-V-9):** Debians `docker-compose` belegt denselben Pfad wie das Plugin. Ist es installiert und das Docker-Repository eingerichtet, darf die Empfehlung die Installation nicht an einem Dateikonflikt scheitern lassen. `INSTALL.md`: `docker-compose` vorher entfernen; bei bestehenden Installationen nach dem Upgrade nachsehen, ob die Stacks aktiv sind.
- **RPM** (nur `feature/rpm-test`, experimentell, nicht auf `main`): heute `Recommends: (docker-compose or docker-compose-plugin)`, künftig mit Version: `Recommends: (docker-compose-plugin >= 2.30.2 or docker-compose >= 2.30.2)`, dazu `Recommends: dbus` (bisher kein D-Bus-Eintrag). DNF übergeht unerfüllbare Empfehlungen; auch dort entscheidet der Helper am festen Pfad. Versionsschema der Docker-RPMs, Fedoras eigenes `docker-compose` und transiente Units unter SELinux sind ungeprüft; die Änderung zieht auf dem RPM-Branch nach.
- Changelog und `INSTALL.md` nennen Mindestversion, Quelle und das Verhalten ohne Compose.
- **Helper-Unit:** `RuntimeDirectory=dockpit dockpit-compose` mit Kommentar; Capabilities und übrige Härtung unverändert. Neue Lockerungen als Kommentar: `dockpit-stackfile` (samt `SystemCallFilter=fchown`), `dockpit-stackconfig`, `dockpit-compose-up` (samt `SupplementaryGroups=<GID des Sockets>`); keine wird von der Helper-Sandbox begrenzt. `systemd-analyze security` für `dockpit-helper.service` und, während eines Laufs, für die drei Units notieren.
- **postrm purge** löscht `/var/lib/dockpit-helper` (inkl. `projects/`); Dateien im Home und Container bleiben.
- **S-4:** `stacks/` wird vom neuen Weg nie gelesen oder geändert. `INSTALL.md`: alte Entwürfe liegen dort, Übernahme von Hand (YAML kopieren).
- Arch: Paket `docker-compose`, anderer Plugin-Pfad, ungeprüft und kein Ziel.

## 14. Oberfläche (Kurzvertrag; Details Isabel, Jelena, Kilian in Schritt 4)

1. Liste: Status, Ordner, Eigentümer, Kennzeichen „fremd“, „Datei fehlt“. Bei `availability.ok = false` ein Hinweisbanner mit Grund, alle Stack-Aktionen aus.
2. Nicht-Eigentümer: Editor und Variablen nur lesend. Neu: Name, Ordner (Vorschlag `~/compose/<name>`), YAML einfügen **oder** vorhandene Datei.
3. Variablentabelle: aus `config --variables` vorbefüllt, verdeckt, „Anzeigen“ je Zeile (kein Zwischenspeichern, beim Verlassen verwerfen), „Aus .env übernehmen“, Profile als Kontrollkästchen.
4. „Bereitstellen“ = `check` + `deploy`; Dialog nur bei `needsAck` oder Befunden. Netze/Volumes mit „Anlegen“.
5. Live-Ausgabe als Text (nie `innerHTML`), „Abbrechen“, danach Dienststatus und ggf. „Vorherigen Stand bereitstellen“.
6. „Aktualisieren“, „Stoppen“, „Starten“ ein Klick; „Entfernen“ und „Registrierung löschen“ mit Namen; „Registrierung löschen“ nur für den Eigentümer (N-2). „Aktualisieren“ weist darauf hin, dass neue Variablen nicht wirken.

**Textvorschlag (C-3, Dateien jetzt nicht ändern).** `.claude/rules/security.md`, statt der Zeile „Destructive actions“:

> - **Destructive actions** (remove a container, stack, volume or stored variables, delete a user or share, take over a foreign Compose project): confirmation by typing the name, preview, audit-log entry. **Non-destructive changes** (deploy, update, stop, start a stack): one click for an elevated admin; show new risk warnings before running; audit-log entry.

`CLAUDE.md`, Zeile „Root helper“ im Layout ergänzen: „… never a shell; sole client of the Docker socket. Stacks: runs Docker Compose with fixed argument lists in transient units (`docs/specs/stack-compose.md`)“. `linux-standards` §9 und §7 („not the `docker` CLI“) weichen damit für dieses Projekt ab (C-1, C-3, C-4). **Elena 2026-12-22: Textvorschlag für `.claude/rules/security.md` abgezeichnet**; die Datei ist noch nicht geändert.

## 15. Schritt 5: was wegfällt, was bleibt

| Fällt weg | Bleibt |
|---|---|
| `internal/stackspec` (Teilmenge, Übersetzung), Stack-Plan/Apply/Rollback/Journal, `stack_update*`, Import, `env_file`-Leser für Stacks, `prepare`, alte Routen `/api/docker/stacks…` und `/api/docker/stack-folders…`, `secretfolder` (außer dem, was `stackdir` braucht), `dockpit-folder`/`dockpit-stackown` | Einzelcontainer bearbeiten, anlegen, entfernen, aktualisieren samt Policy und Journal; Netzwerkprüfung dafür; `dockpit-stackdir`; Entfernen-Logik (angepasst); Update-Check |

- **SC-14 Policy-Datei:** Alle Schlüssel werden weiter gelesen. `secretRoots`, `secretRootOwners`, `allowUiSecretRoots` werden ohne Wirkung akzeptiert, sonst lehnt der strikte Leser die unveränderte Conffile ab. Für Stacks erzeugt die Policy nur Warnungen (§6, F-1).
- Alte Journale: Vor dem Entfernen der Recovery-Pfade muss ein offenes `stack-*.json` weiter zu `409 busy` mit Abhilfe führen, nie stillschweigend ignoriert werden.
- `yaml.v3` bleibt (Zeilennummern, Schlüsselpfade), nur im Helper. Die Stack-Erkennung im Update-Check stellt von `io.dockpit.stack` auf die Registrierung um.
- Vor dem Entfernen: Tests der Einzelcontainer-Pfade grün; Code, den beide nutzen (Engine, `walker`, `mountinfo`, `nonce`), wird zuerst aus den `stack_*`-Dateien gelöst.

## 16. Schritt 3: Backend in prüfbaren Teilschritten

Je Teilschritt ein PR (nur Backend bzw. nur Paket). Vorher: Go im Container.

| Phase | Inhalt | Prüfung |
|---|---|---|
| B0 (erledigt, §22) | Spike auf der VM: alle „zu testen“ aus §4–§11, `up` in der Transient-Unit (`DynamicUser` und root) und zum Vergleich in der Helper-Sandbox; `strace` der `up`-Unit (SC-17); `config` ohne Socket-Familie; Maskierung von `$` durch `config` in Bind- und Secret-Pfaden. `device`-Regel bei `bind`/`none`/`overlay` (§7). Ergebnisse als Nachtrag hier | SC-V-1 |
| B1 | Verfügbarkeitsprüfung (§5.0), Ablage, Name/Ordner-Regeln, Datei-Worker, `list`/`get`/`register`/`save`, Variablen | SC-T-1–4, 18, SC-V-2 |
| B2 | Config-Worker, Modellprüfung, Pfade, `check` | SC-T-5–9, SC-V-3 |
| B3 | `deploy`, Job, Ausgabe, Erfolg, Ordner | SC-T-10–13, SC-V-4, 5 |
| B4 | Rückweg, Aktualisieren, Netze/Volumes, Übernahme | SC-T-14–16, SC-V-6, 7 |
| B5 | Stoppen, Starten, Entfernen, Registrierung löschen | SC-T-17, SC-V-8 |
| K1 | Paket und Unit | SC-V-9 |

## 17. Testplan

Unit (Fake-Engine, Fake-Runner; ohne root, ohne Docker):

| ID | Fall |
|---|---|
| SC-T-1 | Name/Ordner: `..`, fremdes Home, Punkt-Segment, Symlink, doppelter Ordner abgelehnt; `stacks/` unberührt |
| SC-T-2 | `save` mit veralteter Revision `409`; fremder Eigentümer bei `save`, `vars.save`, `vars.import` `compose_file_readonly`, `check`/`deploy` erlaubt; atomar, Modus erhalten |
| SC-T-3 | Variablen: gesperrte Namen, NUL/CR/LF, Grenzen; Fuzz für Quoting und `.env`-Leser |
| SC-T-4 | Werte nie in Antworten (außer `reveal`), Log, Audit, `project.json`, `job.json` |
| SC-T-5 | Golden-Tests aller argv und Umgebungen, auch der up-Unit; nie die Flags aus SC-8; `SystemCallFilter=fchown` steht **nur** bei der Datei-Unit; Negativtest je SC-20-Bedingung |
| SC-T-6 | Ablehnungen und Warnliste je Schlüssel; jede Policy-Warnung, nie Ablehnung, ungültige Policy `policy_unreadable`; SC-11 K-4/K-5: `pre_start` und `jobs` (auch leer, inaktives Profil, aus `include` und `extends`, Quelle `deployed`) und unbekannter Schlüssel oberste Ebene/Dienst → `compose_key_unsupported`; `x-…` erlaubt; unbekannter verschachtelter Schlüssel sichtbar; K-6 meldet `devices`. |
| SC-T-7 | Sperrliste über `/var/run`, Symlink, `driver_opts.device`; `/` nur Warnung |
| SC-T-8 | Secret unlesbar → Ablehnung; Bind unlesbar/`docker.sock` → Warnung; fehlend je nach Ort |
| SC-T-9 | ohne Erhöhung, ohne Gruppe: `403` je Route, kein Unit-Start |
| SC-T-10 | Nonce: Datei, Variablen, Profile, Docker-Zustand geändert → `409`; fehlendes `acknowledged`; Dialog nur beim ersten Mal und bei neuer oder geänderter Warnung |
| SC-T-11 | Erfolgskriterium: laufend, unhealthy, Neustartschleife, Einmal-Dienst |
| SC-T-12 | Ausgabe: ANSI, Überlänge, Ringpuffer, Maskierung, fremder Benutzer |
| SC-T-13 | Abbruch, SIGTERM, Start mit `job.json`; Stand bleibt |
| SC-T-14 | Rückweg nach Teilfehler, verschobener Tag, fehlendes Image |
| SC-T-15 | geändertes Secret → `--force-recreate` |
| SC-T-16 | `network.create` nur für fehlende Netze; macvlan-Parameter; Übernahme-Erkennung |
| SC-T-17 | Entfernen/Unregister: fremdes `working_dir`, externe Ressourcen, Namenseingabe |
| SC-T-18 | Compose fehlt, unsicher, 2.29.9 und 2.30.1 (abgelehnt), 2.30.2 (erlaubt), unlesbare Version, D-Bus fehlt: `availability`, `503` je Route, `list` und Einzelcontainer gehen; Nachinstallation ohne Neustart erkannt |
| SC-T-19 | R-1: `seccomp=/pfad`, `seccomp:/pfad`, relativ, `builtin` unter 2.33.0 abgelehnt (beide Quellen); `unconfined`, `builtin` ab 2.33.0 erlaubt |
| SC-T-20 | R-2: Symlinkziel mit `${X:-..}` abgelehnt; eingesetzte Strings `$$`; Sperrliste auf dem fertigen, entmaskierten Modell |
| SC-T-21 | R-3, A-1: `/proc/1`, `/proc/1/root/…`, `/proc/self`, `/proc/thread-self` abgelehnt; `/proc`, `/proc/meminfo`, `/sys/fs/cgroup` Warnung hoch; Zwischenlink und `/dev/fd`; procfs an anderer Stelle; relatives `device`/`lowerdir` abgelehnt, NFS/CIFS frei; jede Zeile von SC-21; `volume.subpath`; aufgelöst oder als Zwischenziel unter `/root`, `/run/user`, `/tmp`; Link in root-only-Ordner; `lowerdir=` mit mehreren Pfaden; vorhandenes Volume mit gesperrten Optionen (auch `start`); nicht auflösbar |
| SC-T-22 | R-4, N-1: fremd beschreibbare Include-/env-Datei oder Elternordner: Dialog nur bei Änderung; private Datei geändert: kein Dialog; Symlinkziel gewechselt: Dialog; aufgelöster Pfad in der Liste; A-2: Container eines fremden Projekts (auch über Volume mit `device`) bindet Eingabeordner rw ein; A-3: Rechte und ACL aus dem Helper, gefälschte Worker-Angaben wirkungslos; A-9: bei `deployed` geänderte fremd beschreibbare Secret-Datei; SC-22: Variable in jedem der Schlüssel, Wert mit `$`, `${X:?}`, aufgelöst zu gesperrtem Pfad, leer oder entfernter Quelle, kein Variablenwert in `project.json`, Log oder Audit K-1 Golden-Test `cmd.Dir`; K-2 Grenzfälle 2.30.2, 5.7.0, 5.8.0-rc, 5.8.0; K-3 fehlend, Datei, nicht prüfbar. |
| SC-T-23 | R-5, N-2: gleiche UID mit anderem Namen, gewechselter Dateieigentümer (`compose_owner_changed`, immer Dialog), Home außerhalb `/home`; `unregister` durch Nicht-Eigentümer `403`, bei fehlendem Konto erlaubt; A-5: Fehler der Namensauflösung = Ablehnung; A-6: Entfernen durch Nicht-Eigentümer behält `deployed.*` |
| SC-T-24 | R-7 bis R-10: Golden-argv mit `@aio`, leerem `RestrictAddressFamilies=`, abweichenden Sockets, ohne Pfade in der argv; feste `cmd.Env`; Ordner mit `$` abgelehnt; übergroße oder unbekannte Worker-Ausgabe |
| SC-T-25 | R-11: fremdes `working_dir` bei `stop`/`start`/`remove` unberührt; neuer fremder Container nach Bestätigung; Übernahme bei `deployed`; fremdes Volume nicht löschbar (A-7: fremdes Projektlabel oder an fremdem Container); `com.docker.compose.*` abgelehnt |
| SC-T-26 | R-12: `./:/data` rw meldet `bind_contains_project` und löst bei geänderten Eingaben den Dialog aus; `ro` nicht |
| SC-T-27 | R-13: geänderter Warnwert zwischen `check` und `deploy` → `409`; je Warncode ein Wertfall, auch `network_config_diverged` und `volume_config_diverged` |
| SC-T-28 | R-14 bis R-19: Prüfungen bei `deployed`; `configs: environment:` und Zeileninjektion; neue Warnungen aus R-16; `fchown`/`g-w`/FIFO; keine Werte oder Referenzen in `project.json`/Audit; `deploy_start`-Fehler, `busy` während Job |

VM (Debian 13 Test-VM mit docker-ce; Debian 12 als Wegwerf-VM vor dem Release):

| ID | Nachweis |
|---|---|
| SC-V-1 | B0; dazu `PrivateNetwork=yes` mit `include` aus Git/OCI: kein Verbindungsaufbau; `strace -f` der `up`-Unit mit 2.30.2 und aktueller Version: kein Öffnen vom Modell benannter Dateien; je Unit ein `socket()`-Versuch (nur `up` darf `AF_UNIX`) |
| SC-V-2 | Admin A/B mit Home `0700` und Gruppenordner `0775`; Symlink-Tausch während `save` |
| SC-V-3 | Stack `network` mit und ohne `migration`; `env_file: /etc/shadow` scheitert; `.env` mit `COMPOSE_REMOVE_ORPHANS=1` wirkungslos; `label_file`-Ergänzung nach `check` landet nicht im Container. Korpus für SC-22: Include-`env_file` mit Elternvorrang, Include-`.env`, zwei Include-Ebenen, `extends` über zwei Dateien, `${X:?}`, inaktive Profile, alle übrigen Konstrukte; unter `strace` steht jede von `config` geöffnete Projektdatei in der Liste (2.30.2 und aktuelle Version, erneut je Hauptversion). Include-`.env` mit `COMPOSE_EXPERIMENTAL_GIT_REMOTE=1` löst keinen Abruf aus D-1 bis D-4 sind Negativfälle. Ein Korpus mit allen übrigen Konstrukten läuft unter 2.30.2 und 5.8.0 ohne `compose_key_unsupported`. |
| SC-V-4 | Bereitstellen, danach `docker compose up` in der Konsole im selben Ordner: welche Dienste werden neu erstellt |
| SC-V-5 | fehlender Bind-Ordner gehört dem Admin, kein root-Ordner; Abbruch und Helper-Neustart während Pull |
| SC-V-6 | Portkonflikt v1→v2, danach vorheriger Stand |
| SC-V-7 | Übernahme eines Wegwerf-Portainer-Projekts; macvlan `lan-net` anlegen. `network` erst nach Datenumzug |
| SC-V-8 | Entfernen mit und ohne Volumes |
| SC-V-9 | `.deb` Installation/Upgrade/Purge auf Debian 12 und 13: ohne Docker-Repository installierbar, Stacks aus mit Meldung; mit Repository zieht `apt` das Plugin; mit installiertem Debian-`docker-compose` (Dateikonflikt); `--no-install-recommends`; ohne D-Bus; `lintian`, `systemd-analyze security`. **Release-Gate:** auf Debian 12 / systemd 252 die ganze up-Unit prüfen, besonders `LoadCredential=` mit `TemporaryFileSystem=/run`; scheitert es, bleiben Stacks dort aus |

## 18. Offene Nutzerfragen

Keine. F-1 bis F-7, N-1 und N-2 sind entschieden (§0).

## 19. Abgleich

| Nutzerentscheidung | § | Nutzerentscheidung | § |
|---|---|---|---|
| F-1 Policy warnt | 6, 8, 15 | F-4 nur Eigentümer | 3.3, 4, 6 |
| F-2, N-1 Dialog | 6, 14 | F-5 Aktualisieren | 8 |
| F-3 Übernahme | 6, 10 | F-6, E-1 Compose optional | 5.0, 13 |
| F-7 Variablen nur Eigentümer | 3.3, 4 | N-2 `unregister` | 11 |

| Vorgabe Elena (Plan) | § |
|---|---|
| `provider` und `build` ablehnen, `--no-build` | 6, 5.3 |
| `include`/`extends` aus OCI/Git aus | 5.2, 6 |
| leere feste Umgebung; `-p`, `name:` zählt nicht; `.env` geklärt | 5.2, 3.3, 4 |
| `up` nur geprüftes Modell, keine zweite Interpolation; root liest nichts Fremdes | SC-4, SC-5, 5.3, 6, 7 |
| `/run/dockpit`, `/var/lib/dockpit*` gesperrt | SC-12 |
| Warnliste, nicht bewertete Schlüssel sichtbar | 6 |
| nie `--remove-orphans`/`-V` | SC-8 |
| fremder Entwurf: eigene Bestätigung an Revision | 6 |
| Helper prüft Verwaltungszugriff selbst | SC-3 |
| Live-Ausgabe; Ablage der Variablen; Rückgabe per API; Löschen des Modells | 8, 3.2, 4 |
| Audit | 12 |
| offen: `config` liest nur mit Admin-Rechten | 5.2 |
| offen: `secrets: file:`/Binds, Änderungen zwischen `config` und `up` | 7, 8 |
| offen: Übernahme alter Stacks / `build` / Rückweg / Regel „Name eintippen“ | S-4 / 1 / 8 / 14 |

| PL-Folge | § | PL-Folge | § |
|---|---|---|---|
| 1 `config` als Admin | 5.2 | 9 fehlende Bind-Quellen | 7 |
| 2 `provider`, `build` | 6 | 10 `--profile` gleich | 8 |
| 3 Ausgaben geheim | SC-6 | 11 `--force-recreate` | 8 |
| 4 `label_file` entfernen | 6 | 12 Erfolg nicht nur Exit-Code | SC-13 |
| 5 `up` mit `--env-file`, stdin, `--no-build` | 5.3 | 13 vorheriges Modell | 3.2, 8 |
| 6 `COMPOSE_*` | 4, SC-10, 5.3 | 14 Übernahme anzeigen | 10 |
| 7 `secrets: environment:` | 5.3 | 15 Netze/Volumes vorab, Zeilen | 9, 6 |
| 8 eigene Pfadprüfung | 7 | 16 Sandbox | 5.3, 13, B0 |

## 20. Für die Sicherheitsprüfung (Elena)

| Neu | Rechte | Angriffsfläche | Begrenzung |
|---|---|---|---|
| `dockpit-stackfile` | Admin | Pfad beim Registrieren, YAML | §3.3, Sandbox, `O_NOFOLLOW` |
| `dockpit-stackconfig` | Admin | Compose parst Nutzerdatei | kein Netz, kein Socket, nur lesend |
| `dockpit-compose-up` | `DynamicUser` + Gruppe des Sockets; Docker-Socket = root | Modell mit beliebigen Containeroptionen (C-4) | festes Programm und argv, feste Umgebung, keine Homes, kein Netz, kein D-Bus, SC-17, Modellprüfung, Bestätigung, Audit |
| Versionsprüfung (§5.0) | Kindprozess des Helpers, root | Plugin-Binary wird ausgeführt | fester Pfad, nur root-eigen, feste argv, leere Umgebung, 5 s |
| `vars.reveal` | Helper | Geheimnis an den Browser | Verwaltungszugriff, ein Wert, Rate, Audit |
| `network.create` (macvlan) | Docker-Socket | Netz im LAN | nur im Modell verlangte Namen, geprüfte Parameter |

**Restrisiken:** Pfad-Zeitfenster (§7). Während `check` kann ein Prozess unter derselben UID die Variablendatei des Workers lesen. `deployed.json` hält Geheimnisse im Klartext (root, `0600`). Compose-Ausgabe kann Werte zeigen. Übergeordnete Binds erreichen Dockpits Dateien. Die Sperrliste gilt zum Zeitpunkt der Prüfung (siehe Restfenster §7). Ein Admin kann seinen eigenen Worker per ptrace fälschen (`kernel.yama.ptrace_scope=0`) und so `vars.reveal` ohne Leserecht an der Datei erhalten; bei sudo-Admins ohne Bedeutung, neu zu bewerten, falls Admins ohne root-Äquivalenz das Panel nutzen dürfen.

## 21. Review 1: Auflagen

| Auflage | Inhalt | § |
|---|---|---|
| R-1 (kritisch) | seccomp-Pfade, `up` liest keine benannte Datei, `DynamicUser` | 5.3 (SC-17), 6, 16 |
| R-2 | `$` in eingesetzten Pfaden | 6 (SC-18), 7 |
| R-3 | Sperrliste nicht umgehbar (Umfang nach A-1) | 7 |
| R-4 | `foreign_draft` über alle Eingaben | 6 |
| R-5 | Eigentümer eindeutig | 3.3 |
| R-6 | leeres `RestrictAddressFamilies=` sperrt alles; Befund am Bestand war falsch, gestrichen | 5, 5.1 |
| R-7 | `@aio` | 5 |
| R-8 | Config-Worker, Ausgabe nicht vertrauenswürdig | 5.2 (SC-16) |
| R-9 | feste Umgebung, kein D-Bus für `up` | 5.3 |
| R-10 | keine Pfade in der argv, kein `$` im Ordner | 3.3, 5 |
| R-11 | nur eigene Container, Übernahme mit IDs | 6, 10 (SC-19), 11 |
| R-12 | `bind_contains_project` | 6 |
| R-13 | Nonce bindet Warnungen | 6 |
| R-14 | Prüfungen bei beiden Quellen, fehlende Datei | 3.3, 5.2, 6, 8 |
| R-15 | `configs: environment:` | 5.3, 6, 8 |
| R-16 | weitere Warnungen, `credential_spec` | 6 |
| R-17 | Schreib- und Leseweg | 3.3, 5.1 |
| R-18 | keine Werte in Zustand und Audit | 3.2, 12 |
| R-19 | Audit vor Wirkung, `job.cancel`, `busy` | 4, 8, 12 |
| R-20 | Negativtests | 17 |

Auflagen der Freigabe (Elena 2026-12-22):

| Auflage | Inhalt | § |
|---|---|---|
| A-1 | `/proc`-Regel, Auflösung je Schritt, `device`-Pfade, `subpath` | 7 |
| A-2 | Container mit Schreibzugriff zählen als „andere“ | 6 |
| A-3 | Rechte ermittelt der Helper | 5.2, 6 |
| A-4 | Image-Namen aus der Engine ins Audit | 3.2, 12 |
| A-5 | nur eindeutig „unbekannter Benutzer“ | 11 |
| A-6 | `deployed.*` bleibt bei Nicht-Eigentümer | 3.2, 11 |
| A-7 | fremde Volumes nie löschen | 11 |
| A-8 | Operationstabelle angeglichen | 4 |
| A-9 | Dialog bei `deployed` | 6 |
| A-10 | root-Ausweg enger, SC-17 je Hauptversion | 5.3 |
| A-11 | Testfälle | 17 |
| A-12 | Version 2.30.2, `docker_socket_unusable`, Variablen mit `\` | 0, 4, 5.0, 13, 17 |
| A-13 | up-Unit mit `DynamicUser`, kein root-Rückfall, SC-20 | 5.3, 13, 17, 20 |
| A-14 | Erlaubnisliste der Volume-Typen (SC-21) | 7 |
| A-15 | Eingabeliste über Compose-Sonden (SC-22), Modell-Hash als Rückfallsicherung (Nutzer: Verhalten wie Compose/Portainer) | 3.2, 5.2, 6 |
| A-16 | `network_config_diverged`, `dotenv_included`, SC-17 in B3 erneut, Update-Anzeige mit ID-Referenz | 5.3, 6, 8 |

## 22. Nachtrag B0 (SC-V-1, 2026-12-22)

Gemessen auf der Test-VM: Debian 13, Kernel 6.12.118, systemd 257.13, Docker 29.10.0 (containerd-Image-Store), Compose 5.8.0 (Paket) und die offiziellen Release-Binaries 2.30.0 (SHA-256 geprüft, ebenso alle weiteren genannten Versionen). Nur Wegwerf-Ressourcen `dpb0-*`; `docker-compose` direkt als Unit-Programm (den Worker gibt es noch nicht). **Debian 12 / systemd 252 ist nicht geprüft.** Skripte und `strace`-Protokolle liegen auf der VM unter `~/dockpit-vmtest/b0/work/`.

Wo B0 der damaligen Fassung widersprach, steht unten „**Widerspruch**“ mit Vorschlag. **Alle sind eingearbeitet** (A-12 bis A-16, V-1, V-2); maßgeblich sind §0 bis §21, auch wo sie vom Vorschlag abweichen (Volume-Erlaubnisliste statt `proc`-Verbot, Eingabeliste nach SC-22).

### 22.1 Variante der `up`-Unit: Empfehlung `DynamicUser=yes`

`up` (neu anlegen und zweiter Lauf ohne Änderung; Secrets und Configs aus `file`, `environment`, `content`; Bind, Volume) lief mit `DynamicUser` und als root, jeweils mit 5.8.0, 2.30.3 und, mit `-f /dev/stdin`, 2.30.0 (dort nur Neuanlegen; `builtin` aus dem Modell genommen), in der Helper-Sandbox mit 5.8.0.

| Probe in der Unit (Python mit denselben Eigenschaften) | `DynamicUser` + `docker` | root (Ausweg aus §5.3, angepasst wie unten) | Helper-Sandbox |
|---|---|---|---|
| `socket()` | nur `AF_UNIX` | nur `AF_UNIX` | `AF_UNIX`, `AF_NETLINK` |
| Docker-Socket | erreichbar | erreichbar | erreichbar |
| D-Bus, `/run/systemd/private`, containerd | fehlt (`ENOENT`) | fehlt | **erreichbar** |
| `/etc/shadow` | nein | nein (nur durch `InaccessiblePaths=`) | **ja** |
| SSH-Host-Schlüssel (Beispiel für jede root-Datei) | nein | **ja** | **ja** |
| Homes, `/var/lib/docker` | nein | nein | **ja** |
| `io_uring_setup` | `EPERM` | `EPERM` | erlaubt |
| Capabilities (Effective) | keine | keine | Helper-Satz |
| `systemd-analyze security` während eines Laufs | **0.6** | 1.1 | – |

Empfehlung: **`DynamicUser`**. Die root-Variante verdeckt nur eine Negativliste, `DynamicUser` trifft bei einem clientseitigen Lesen gar keine root-Datei. Die Helper-Sandbox ist als Ort für `up` ungeeignet; der in §5.3 genannte Ausweg „Kindprozess des Helpers“ wird nicht gebraucht und sollte gestrichen werden. Elena zeichnet ab.

**Widerspruch (§5.3, blockierend): `InaccessiblePaths=-/run/systemd` startet keine Unit.** Jede Unit damit endet mit `226/NAMESPACE` („Failed to remount /run/systemd/incoming with MS_SLAVE: No such file or directory“), in beiden Varianten und auch ohne weitere Sandbox. Das `-` fängt das nicht ab. Statt dessen getestet und vorgeschlagen (Positivliste, strenger als bisher):

```
DynamicUser=yes
SupplementaryGroups=docker
LoadCredential=env:/run/dockpit-compose/<jobId>.env
TemporaryFileSystem=/run:ro
BindPaths=<Docker-Socket des Helpers, z. B. /run/docker.sock>
InaccessiblePaths=-/var/lib/dockpit -/var/lib/dockpit-helper
ProtectHome=yes   RestrictAddressFamilies=AF_UNIX   CapabilityBoundingSet=
RuntimeMaxSec=1800   TimeoutStopSec=30   MemoryMax=1G
+ die gemeinsamen Eigenschaften aus §5 (TasksMax=64)
```

- `InaccessiblePaths=` für `/run/dockpit`, `/run/systemd`, `/run/dbus` entfällt: in `/run` gibt es nur den Socket und die Credentials der Unit. `/etc/shadow` und `/var/lib/docker` sind für den dynamischen Benutzer schon durch Dateirechte gesperrt.
- `--env-file` ist immer `$CREDENTIALS_DIRECTORY/env` (hier `/run/credentials/dockpit-compose-up.service/env`, `0440 root:root` mit ACL, nicht schreibbar). Ohne Werte ist die Quelldatei leer; ein leeres Credential funktioniert. Damit entfällt „leere Datei | `.env` des Jobs“ in §5.3.
- Der Socket war `root:docker 0660`. Vorschlag: der Helper prüft das vor dem Start per `Lstat` (Gruppe ≠ 0, `g+rw`), nimmt die Gruppe von dort und meldet sonst einen Grund in §5.0. Ein root-Rückfall als zweiter Codepfad wird nicht empfohlen. Nicht getestet: abweichender `--docker-socket`, anderer Gruppenname.
- `up -p <name>` über das Plugin-Binary ohne Docker-CLI: funktioniert. Unsichtbares `--project-directory` (`ProtectHome=yes`): funktioniert, der Ausweg `ProtectHome=tmpfs` entfällt. Ein Pull (`--pull missing`) gelingt trotz `PrivateNetwork=yes`.
- 40 Dienste: 13 bzw. 14 Tasks, rund 27 MiB Spitze. `TasksMax=64` und `MemoryMax=1G` reichen.

### 22.2 SC-17: die `up`-Unit öffnet keine vom Modell benannte Datei (belegt)

`strace -f -e trace=%file`, an den angehaltenen Unit-Prozess gehängt, mit 2.30.0 und 5.8.0, beide Varianten; zusätzlich ohne Sandbox als Admin, damit alle Dateien sichtbar sind.

- Mit dem bereinigten Modell: **kein** `open` auf Secret-, Config-, Bind-, env-, Label- oder seccomp-Datei. Geöffnet werden nur das env-Credential, `$DOCKER_CONFIG/config.json`, das Programm, `/proc/self/*`, `cpu.max`, `hpage_pmd_size`, bei 2.30.0 `/dev/stdin` und `/etc/passwd`.
- Einziger Zugriff auf eine benannte Datei: **`stat` auf die Quelle von `secrets: file:`** (in der Unit `EACCES`, still). Bind-Quellen prüft Compose nicht. Fehlt die Secret-Datei, lehnt dockerd ab („bind source path does not exist“), es wird nichts angelegt.
- Gegenproben (Erkennung funktioniert): bleibt `security_opt: seccomp=<pfad>`, `env_file` oder `label_file` im Modell, öffnet Compose die Datei (`label_file` bei 5.8.0; 2.30.0 kennt den Schlüssel nicht). Die Regeln aus §6 (Ablehnung, Entfernen, SC-11) sind also nötig und ausreichend.
- `seccomp=builtin`: 2.30.3 und 2.32.4 lesen es als Dateinamen, 2.33.0 nicht. §6 ist bestätigt.

Nachtrag Elena: In der root-Variante versucht Compose 2.30.0 außerdem `/root/.kube/config` zu öffnen (`EACCES`). Die Ausgaben der Sonden aus §22.1 sind nicht gespeichert.

### 22.3 Worker-Units, `$`, Variablen

| Frage (§) | Befund | Folge |
|---|---|---|
| `config` ohne Socket-Familie (5.2) | Läuft mit 2.30.0, 2.30.3, 5.8.0. `env_file: /etc/shadow` → `permission denied` | wie spezifiziert |
| `socket()` je Unit (SC-V-1) | `dockpit-stackfile`, `dockpit-stackconfig`: `AF_UNIX`, `AF_INET`, `AF_INET6`, `AF_NETLINK` alle `EAFNOSUPPORT`, `io_uring` `EPERM`; nur `up` darf `AF_UNIX` | wie spezifiziert |
| `fchown` (5.1) | Ohne Ausnahme `EPERM`; mit `SystemCallFilter=fchown` nach der Sperrzeile gelingt `fchown(-1, gid)` | Lockerung nötig, für Elena |
| `PrivateNetwork` mit `include` aus Git/OCI (5.2) | Schalter `0`: von Compose abgelehnt. Schalter `1`: kein Verbindungsaufbau (Namensauflösung scheitert; mit leerem `RestrictAddressFamilies=` schon `socket()`) | wie spezifiziert |
| `$` in Bind- und Secret-Pfaden (6, 7) | `config` gibt jedes literale `$` als `$$` aus, auch aus Variablen und aufgelösten relativen Pfaden | SC-18 (Entmaskieren) bestätigt |
| `config -f -` mit `--project-directory` (5.2) | Relative `env_file`, `include`, `extends`, Binds werden richtig aufgelöst. **Erst ab 2.30.2** (siehe 22.4) | siehe 22.4 |
| Wert mit `\` (4) | Zeilenformat `KEY='…'`: Wert mit abschließendem einzelnem `\` oder mit `\'` darin → `config` bricht mit Fehler ab (2.30.3, 5.8.0); nie stille Verfälschung. `\\` am Ende, `\n`, `$`, `#`, Anführungszeichen, Randleerzeichen bleiben byte-genau | Regel fest: Werte, die auf `\` enden oder `\'` enthalten, ablehnen (`compose_variable_invalid`). Das „zu testen“ entfällt |

Gemerkt für B2: `create_host_path` steht bei Kurz-Syntax-Binds in 2.30.0 als `true` im Modell, in 5.8.0 nicht (`bind: {}`).

### 22.4 Abweichungen bei Compose-Versionen

**Widerspruch (§5.2, §5.3, F-6/E-1 „>= 2.30.0“): 2.30.0 und 2.30.1 können `-f -` nicht** (`config` und `up`: `open <cwd>/-: no such file or directory`). Behoben in 2.30.2.

- Weg A: `-f /dev/stdin` in allen Versionen (getestet: 2.30.0 `config` und `up`, 5.8.0 `config`). Bedingung: **der Worker legt die Pipe zu Compose selbst an.** Eine von root angelegte, durchgereichte Pipe ergibt unter anderem Benutzer `permission denied`. F-6 bleibt unverändert.
- Weg B: Mindestversion auf 2.30.2 heben und `-f -` behalten. Das ändert eine Nutzerentscheidung, also **nur nach Rückfrage**.
- Empfehlung: Weg B (ein dokumentierter Weg, keine Sonderbehandlung; 2.30.0/2.30.1 dürften kaum noch installiert sein, das ist eine Einschätzung). Ohne Zustimmung Weg A.

**Widerspruch (§6 „Änderungen am Modell“, PL Folge 4):** `label_file` gibt es erst ab **2.32.2**; 2.30.0 bis 2.32.1 lehnen die Compose-Datei ab (`Additional property label_file is not allowed`). Vorschlag: nur dokumentieren; die Meldung aus `composeOutput` reicht.

**Widerspruch (§6 „Eingabedateien“): Die Liste lässt sich nicht aus `config --no-env-resolution` gewinnen.**

- Den Schalter gibt es erst ab **2.35.0** (2.34.0: `unknown flag`).
- Auch dort enthält die Ausgabe nur `env_file`, `label_file`, Secrets, Configs. **`include`- und `extends`-Dateien fehlen** (auch mit `--no-interpolate`), ebenso die `.env` eines Includes.

Vorschlag: der in §6 genannte Ausweg wird der **einzige** Weg: eigener YAML-Lauf im Config-Worker über Hauptdatei, `include`, `extends` (rekursiv) mit `env_file`, `label_file` und Include-`.env`. Offen für Max/Elena: Pfade mit `$` in diesen Schlüsseln (Vorschlag: ablehnen, statt die Interpolation nachzubauen).

**Widerspruch (§5.2 „damit liest Compose die `.env` des Ordners nicht“, PL §1): gilt nicht für `include`.** Ein `include` ohne eigenes `env_file` liest die `.env` im Ordner der eingebundenen Datei (2.30.3, 5.8.0), auch wenn das der Projektordner ist und `--env-file` gesetzt ist; die Hauptdatei selbst sieht sie nicht. Vorrang: Variablen aus `--env-file` vor Include-`.env`; fehlende füllt die Include-`.env`. `include: {env_file: …}` ersetzt sie. `extends` liest **keine** `.env`. `COMPOSE_PROJECT_NAME` und `COMPOSE_PROFILES` aus einer Include-`.env` änderten weder Name noch Profile. Vorschlag: die Include-`.env` zählt als Eingabedatei (Hash, `foreign_draft`) und löst eine Warnung `dotenv_included` aus; `dotenv_differs` und §3.3 entsprechend präzisieren.

### 22.5 Verhalten von `up` (§5.3, §8, §11)

| Fall | 5.8.0 | 2.30.3 |
|---|---|---|
| Volume-Optionen oder -Labels weichen ab, stdin am Ende | Frage „Recreate (data will be lost)?“, EOF = nein; **Daten bleiben**, Exit 0, hängt nicht | keine Frage, Volume bleibt, Exit 0 |
| Netz weicht ab (`internal`) | Netz wird **entfernt und neu angelegt**, Container neu verbunden, Daten bleiben | Änderung wird **still nicht angewendet**, Exit 0 |
| wie oben, fremder Container am Netz | `has active endpoints`, Exit 1; **`web` und `db` bleiben gestoppt** | wie oben (Exit 0, alles läuft) |

Folgen (Vorschlag):

- Neue Warnung `network_config_diverged` (§6), bei fremden Containern am Netz Ablehnung oder Stufe **hoch** mit Containernamen: ein gescheitertes `up` kann sonst einen laufenden Stack anhalten.
- `volume_config_diverged` sagt: „Änderung wird nicht angewendet, Daten bleiben.“ „Erfolg“ (SC-13) heißt nicht, dass abweichende Volume- oder Netzoptionen wirken.
- **`image: sha256:<ID>` nach verschobenem Tag** (Rückweg, §8): funktioniert mit 2.30.0, 2.30.3, 5.8.0 und `--pull never`; der Container wird neu erstellt und zeigt `Config.Image = sha256:…`. `deployed.json` behält die ursprüngliche Referenz; die Update-Anzeige muss mit der ID-Referenz umgehen.
- **`com.docker.compose.depends_on`** (§11): Format `dienst:bedingung:restart` (gemessen `db:service_started:true`; dass mehrere durch Komma getrennt stehen, ist nicht gemessen), bei Diensten ohne Abhängigkeit leer. Für die Reihenfolge verwendbar.

### 22.6 Volume-Optionen von dockerd (§7, A-1c)

`dockerd` hat das Arbeitsverzeichnis `/`. Befunde mit `driver local`:

| Optionen | Befund |
|---|---|
| `type: none`, `o: bind` bzw. `rbind`, `device` relativ (`home/…`, `./etc`, `etc/apt`, `../../etc/apt`) | Bind **relativ zu `/`** |
| `o: bind` mit `type` `NONE`, `ext4`, `overlay`, `tmpfs`, `nfs`, `cifs` | **immer ein Bind**, der Typ wird ignoriert |
| `type: overlay`, `device: overlay`, ein Pfad oder beliebiger Text, ohne `bind` | `device` ist nur ein Name, wird nicht aufgelöst |
| `lowerdir`, `upperdir`, `workdir` relativ | wirken, relativ zu `/` |
| `lowerdir+=a,lowerdir+=b` und `lowerdir=a::b` (data-only) | wirken (Kernel 6.12) |
| `type: none`, `device: overlay`, `o: bind` | wird als Pfad `/overlay` gebunden (hier nicht vorhanden → Fehler) |
| `type: proc`, `sysfs`, `devtmpfs` | **wird eingehängt**: Host-procfs (mit `/proc/1` = systemd), `/sys`, Geräte im Volume |
| `type: bind` oder `none` ohne `o: bind` | Fehler `no such device` |

**Widerspruch (§7 „Volume-Optionen“):** Die Regel ist an zwei Stellen falsch: Der übliche Platzhalter `device: overlay` würde abgelehnt, und `o: bind` mit `nfs`/`cifs`/`ext4` wäre nicht erfasst. Vorschlag (ersetzt den Punkt):

> Enthält `o` die Option `bind` oder `rbind`, ist `device` eine Bind-Quelle, unabhängig vom `type`: absolut, sonst `path_invalid`; Sperrliste und Auflösung wie bei Binds. Ohne `bind`/`rbind` ist `device` bei `type: overlay` und `tmpfs` nur ein Name (keine Pfadprüfung), bei `nfs`/`cifs` die entfernte Quelle; bei **jedem anderen** `type` ein Pfad und muss absolut sein. `lowerdir`, `lowerdir+`, `datadir+`, `upperdir`, `workdir` müssen in jedem Eintrag absolut sein (Trenner `:` und `::`, `\:` beachten); Sperrliste je Eintrag.

**Neu für Elena (SC-12, A-1):** `type: proc` umgeht die `/proc`-Regel ohne jeden Pfad. Ein Standard-Container konnte im Test `/proc/1/root` nicht lesen; privilegierte Container und die übrigen Einträge wurden nicht geprüft. Vorschlag: `type: proc` → `path_protected`; `sysfs`, `devtmpfs` Warnung **hoch**. `ext4` o. ä. mit Gerätepfad (ganze Platte im Volume) folgt aus der Relativregel, wurde aber nicht ausprobiert.

### 22.7 Offen

- Debian 12 / systemd 252: `TemporaryFileSystem=` + `BindPaths=` des Sockets, `LoadCredential=`, `DynamicUser`, leeres `RestrictAddressFamilies=`, `SystemCallFilter=fchown` (vor Release, SC-V-9).
- Start der Units per D-Bus aus dem Helper heraus, `systemctl stop` während eines Pulls, `RuntimeMaxSec`, Helper-Neustart: B3, SC-V-5.
- Nicht gemessen: Compose zwischen den genannten Versionen, arm64, `--pull always`, `--force-recreate` in der Unit, Netzabweichung mit anderen Eigenschaften als `internal`.

### 22.8 Nachmessungen (2026-12-22)

- **2.30.2** (Release-Binary, SHA-256 geprüft): `config` und `up` über `-f -` laufen.
- **up-Sandbox** (`DynamicUser`, `TemporaryFileSystem=/run:ro`, `BindPaths=` des Sockets): Netz nur `lo`, `/proc/net/unix` leer, `/run` enthält nur `docker.sock` und ein leeres `systemd/incoming`. Die Socket-Suche im übrigen Dateisystem blieb unvollständig.
- **Spiegel-Include (SC-22)**, eine Ebene, 5.8.0 und 2.30.2: Die Sonde löst `${F}` zu `from-vars.env` auf, dieselbe Datei öffnet das echte `config` (`strace`). Zwei Ebenen und `extends` sind nachgemessen (§22.9); wegen der dort genannten Abweichungen wurde SC-22 korrigiert (K-1 bis K-6).

### 22.9 Spiegel-Include, zwei Ebenen und extends (2026-12-22)

Gemessen auf der Test-VM (Debian 13) mit 2.30.2, 2.32.4, 2.40.3, 5.7.0 (Release-Binaries, SHA-256 geprüft) und 5.8.0 (Paket): echtes `config` unter `strace -f -e trace=openat,chdir`, als Admin ohne Unit und ohne Socket. Dagegen ein Prototyp der SC-22-Regel (Python, PyYAML) mit echten Sonden; maßgeblich ist „jede geöffnete Projektdatei steht in der Liste“. Skript und Protokolle: `~/dockpit-vmtest/sc22/` (`dpb2_sc22.py`, `ergebnis.txt`). „Tiefe 2“ = Include in einem Include. Bei 2.30.2 ohne `label_file` (§22.4).

| Fall | < 5.8.0 | 5.8.0 |
|---|---|---|
| Tiefe 2, Variable in `include.path`/`project_directory`/`env_file`; Elternvorrang (`--env-file` vor Include-`env_file` Tiefe 1 vor Tiefe 2), `env_file`-Werte, die auf Elternvariablen verweisen | Liste vollständig | vollständig |
| Tiefe 2, Include-`.env` aus abweichendem `project_directory`; relative `project_directory` auf beiden Ebenen; leeres `project_directory` | vollständig, **nur mit Arbeitsverzeichnis = Projektordner** | vollständig |
| `extends` über zwei und drei Dateien und in derselben Datei, aus Haupt- und Include-Datei, Variablen in `file`, `service`, `env_file`, `label_file`; `include` und fremde Dienste der `extends`-Datei werden nicht gelesen | vollständig | vollständig |
| `${X:?}` erfüllt/unerfüllt, inaktives Profil, Anker, `<<`, `!override`, `!reset ${X:?}`, mehrere Dokumente, `..` hinter Symlink | vollständig | vollständig |
| **Tiefe 3** mit relativem `include.env_file` oder `project_directory` | **Abweichung** (D-1) | vollständig |
| relatives `project_directory`, das es nicht gibt (schon Tiefe 1) | **Abweichung** (D-2) | **Abweichung** |
| `pre_start[].env_file`/`label_file` | 2.30.2 bis 2.40.3: Schlüssel abgelehnt; 5.7.0 **Abweichung** (D-3) | **Abweichung** |
| `jobs.*.extends.file` | abgelehnt oder Fehler | **Abweichung** (D-4) |

**Abweichungen** (`config` endet mit 0 und öffnet eine Datei, die nicht in der Liste steht):

- **D-1** (< 5.8.0): Ab Tiefe 3 löst Compose relative Angaben gegen das Arbeitsverzeichnis statt gegen den Projektordner der deklarierenden Datei auf. Statt `l1/l2/e3.env` wird `l2/e3.env` gelesen; statt `l1/l2/l3/t.env` wird `l1/l2/l1/l2/l3/t.env` gelesen. Liegt dort nichts, scheitert `config` (wie auf der Konsole). Ursache: `compose-go` `loader/include.go`; `projectDirectory()` gibt es erst ab `compose-go` 2.17.0 (Compose 5.8.0; 5.7.0 nutzt 2.16.2).
- **D-2** (alle Versionen): `include: {path: l1/c1.yaml, project_directory: gibtsnicht}` mit `env_file: t.env` in `c1.yaml` liest `./t.env` der Hauptebene, nicht `gibtsnicht/t.env` (`localResourceLoader.Dir` nimmt bei fehlendem Ordner den Elternteil). In tieferen Ketten verschiebt das auch `extends.file`.
- **D-3** (5.7.0, 5.8.0): `pre_start` ist eine vollständige Container-Angabe. `env_file` und `label_file` darin werden gelesen; `label_file` **bleibt im Modell** (widerspricht SC-11). `pre_start[].volumes` sind außerdem Binds, die §6/§7 nicht kennt: Nach heutiger Fassung wäre `pre_start` nur `unreviewed_key`, die Sperrliste griffe nicht.
- **D-4** (5.8.0): `jobs` (neuer oberster Schlüssel) folgt `extends.file`; `env_file`-Pfade bleiben im Modell.

Dazu **Arbeitsverzeichnis** (< 5.8.0): Mit einem anderen Arbeitsverzeichnis scheitert `config` bei relativem `include.env_file` schon ab Tiefe 2 oder liest dort liegende Dateien. SC-22 verlangt nur „dasselbe“ Arbeitsverzeichnis, legt es aber nicht fest.

**Korrekturvorschläge** (Regel nicht geändert; Elena):

- **K-1** Arbeitsverzeichnis von `config` und jeder Sonde ist der aufgelöste Projektordner (`cmd.Dir`).
- **K-2** Compose < 5.8.0: Ein `include` in einer Datei der Tiefe 2 (also Tiefe 3) → Ablehnung. Ab 5.8.0 erlaubt, Grenze bleibt 16 Kontexte. Alternative: Mindestversion 5.8.0 (ändert E-1, nur nach Rückfrage).
- **K-3** Gesetztes, nicht leeres `include.project_directory`, das kein vorhandener Ordner ist → Ablehnung (alle Versionen, auch in der Nachher-Liste).
- **K-4** `pre_start` und oberstes `jobs` → Ablehnung (§6), in jeder Datei der YAML-Liste und im Modell; SC-11 um beide ergänzen. Je neuer Compose-Version die Pfadliste in `compose-go` `paths/resolve.go` gegen SC-22 abgleichen.

**Für den Bau der Sonden (B2):**

- argv und Umgebung wie §5.2: `docker-compose --ansi never --progress plain -p <name> --project-directory <dir> --env-file <vars> -f - config --format json`, `cwd=<dir>` (gemessen ohne `--profile`).
- Eine Sonde je geparster Datei: `{"services":{"dockpit-probe":{"image":"x","labels":{"k0":"<Rohwert>",…}}}}`. Rohwerte unverändert (kein `$$`), in der Ausgabe `$$` → `$`.
- Tiefe 0: Die Sonde geht über stdin. Tiefe n: stdin ist `{"include":[{"path":"<PrivateTmp>/m1.json","project_directory":"<abs>","env_file":["<abs>",…]}]}`, `m1.json` bindet ebenso `m2.json` ein, die letzte Datei enthält die Sonde. `env_file` nur, wenn das Original eines hat. Alle eingesetzten Strings mit `$` → `$$`.
- `project_directory` leer oder nicht gesetzt: Ordner der ersten `path`-Datei. Alle Dateien aus `path` haben diesen Ordner als Basis.
- `env_file`/`label_file` aller Dienste der Haupt- und Include-Dateien sammeln (auch inaktive Profile). In `extends`-Dateien nur die referenzierte Kette; Basis ist der Ordner der `extends`-Datei, Kontext (Variablen) der des Aufrufers; `include` darin nicht folgen.
- `!reset`-Knoten **vor** dem Sammeln entfernen (sonst scheitert die Sonde an `${X:?}`), `!override` behalten.
- Relative Pfade lexikalisch verbinden. Absolute Pfade **unbereinigt** öffnen und auflösen: `link/../c.yaml` ist für den Kernel eine andere Datei als nach `filepath.Clean`; der Projektordner daraus ist dagegen der bereinigte.

Nicht gemessen: Lauf in der Unit, Debian 12, übrige Versionen, `$` in Datei- und Ordnernamen im Spiegel, `env_file: /dev/null` am Include, Symlinks im Pfad des Projektordners.

**Elena 2026-12-22:** K-1 bis K-4 freigegeben (Wortlaut in §5.2 und §6), dazu K-5 (unbekannte Schlüssel auf oberster Ebene und Dienstebene ablehnen) und K-6 (Geräteanforderungen unter `deploy` warnen). SC-22 gilt mit diesen Korrekturen.

## 23. Nachtrag B1 (2026-12-22)

B1 fertig: `fb3e90e` (Lauf transienter Units nach `internal/unitrun`), `da22de2` (Verfügbarkeit, Ablage, Datei-Worker, Variablen), `24743a0` (Befunde der Sicherheitsprüfung); Frontend-Fehlertexte PR #88. Elena: freigegeben.

SC-V-2 auf Debian 13 (systemd 257, Compose 5.8.0): 74 PASS, 0 FAIL. `systemd-analyze security`: `dockpit-stackfile` 0.9, `dockpit-helper` 4.5. Debian 12 offen (SC-V-9).

Offen für B2:

| Punkt | Inhalt |
|---|---|
| E-6 (B1-Review) | `VarsSave` ohne Kontext; Audit-Seiten weichen ab |
| E-7 (B1-Review) | `get` ohne Rate |
| E-8 (B1-Review) | bei `fchown`-Fehler `g-rwx` statt `g-w` (§3.3) |
| E-10 (B1-Review) | 500 statt `readonly`/`account` |
| Register | Metadatenfehler nach `create` als `unknown` melden |
| VM | Datei-Worker: `InaccessiblePaths=-/run/lock -/dev/mqueue` |
| VM | `dockpitd`-Audit meldet bei unklarem `save` `failed` statt `unknown` (§12 klären) |
| VM | `.dockpit-tmp-*`-Reste nach Timeout/Kill aufräumen |

Offen für Schritt 4: UI-Hinweis „ACL und Gruppenrechte entfallen“; Anzeige der zu löschenden Variablennamen (L-17).

K-1 bis K-6 sind Teil von B2/B3 (§5.2, §6).

Nutzer 2026-12-22: B2 bis B5, K1 und Schritt 4 laufen am Stück bis zum Browser-Test mit neuem Test-Stack.

## 24. Nachtrag B2 (2026-12-22)

B2 gebaut: Config-Worker, Modell- und Pfadprüfung, `POST /{name}/check`.

**SC-V-3 auf Debian 13** (systemd 257.13, Kernel 6.12.118, Compose 5.8.0 und das Release-Binary 2.30.2), echter Helper und `dockpitd`, Units unter `/run`, Wegwerfkonten:

| Nachweis | Befund |
|---|---|
| Unit | `dockpit-stackconfig` startet aus dem Helper; argv ohne Stack-Name und Projektpfad; Compose läuft als Admin ohne Capability, `NoNewPrivs`, Seccomp, feste Umgebung, Arbeitsverzeichnis = Projektordner |
| Sandbox (Probe mit denselben Eigenschaften) | `socket()` für `AF_UNIX`, `AF_INET`, `AF_INET6`, `AF_NETLINK`, `AF_PACKET` `EAFNOSUPPORT`, `io_uring` `EPERM`, nur `lo`, nichts schreibbar, `/etc/shadow`, Dockpit-Zustand und Sockets nicht zu öffnen |
| SC-20 | Mit per Drop-in erlaubtem `AF_UNIX` bricht der Worker ab (`sandbox_incomplete`, `500`) |
| `systemd-analyze security` | `dockpit-stackconfig` 0.7, `dockpit-helper` 4.5 |
| Laufzeit | höchstens 1,3 s; eine blockierende Datei (FIFO als `env_file`) endet nach 28 s mit `config_failed`, die Unit ist danach inaktiv, ein zweiter Admin wartet so lange und bekommt sein Ergebnis |
| Fremde Dateien | `env_file` (auch über Variable und Symlink), `include`, `extends`, `label_file` auf `/etc/shadow`: `permission denied`; `secrets`/`configs file:` `secret_file_unreadable`; nie Inhalt in der Antwort |
| `.env` | `COMPOSE_REMOVE_ORPHANS`, `_PROJECT_NAME`, `_FILE`, `_PROFILES` ohne Wirkung, `dotenv_differs`. Entfernte `include` (Git, OCI, SSH), auch mit Schaltern in einer Include-`.env`: `remote_source_disabled` |
| SC-22 unter `strace` | Jede von Compose geöffnete Projektdatei steht in der Liste (beide Versionen). D-1: ab Tiefe 3 unter 2.30.2 `include_too_deep`, wo schon `config` scheitert `config_failed` wie auf der Konsole. D-2: `include_project_directory_invalid`. D-3, D-4: 5.8.0 `compose_key_unsupported`, 2.30.2 lehnt Compose die Schlüssel selbst ab |
| Alle übrigen Schlüssel | unter beiden Versionen ohne `compose_key_unsupported` (2.30.2 kennt `label_file`, `pull_refresh_after`, `umask`, `use_api_socket` nicht; `gpus` nur als Liste) |
| Pfade, Übernahme, Entwurf | Sperrliste, `/proc`, `volume_type_unsupported`, fehlende Ordner, Warnungen, `takeover`, `container_name_in_use`, `container_writable` (Bind und Volume mit `device`), zweiter Admin (`not_owner`, `compose_file_unreadable`) wie beschrieben; Variablenwerte nicht in Antwort, Journal oder Audit |

**Behoben:** `ProtectKernelModules=` verdeckt dem Helper `/usr/lib/modules`. Ein vorhandener Unterordner als Bind wurde als `bind_source_missing` gemeldet; jetzt `bind_source_unverifiable` (§7). `/lib/modules` selbst geht. Sonst sieht der Helper jeden geprüften Pfad wie der Host, auch nach seinem Start eingehängte Dateisysteme. Soll ein Unterordner erlaubt werden, braucht es eine Änderung der Helper-Unit (Elena).

**Abweichungen der Umsetzung:**

- `config --variables` nur nach bestem Wissen: Scheitert es (Variable in einem `include`-Pfad), bleibt die Liste leer und das echte `config` entscheidet. 2.30.2 ignoriert `--format json` und liefert eine Tabelle, die der Worker liest.
- Sonden laufen nur, wenn ein Rohwert `$` enthält; sonst ist der Wert schon das Ergebnis.
- Scheitert `fchown` beim Speichern, entfallen alle Gruppenrechte (`g-rwx`, §3.3 angepasst).
- `GET /{name}` hat eine Rate von 60/min je Benutzer.

**Nicht nachgewiesen:** Stack `network` mit und ohne `migration` (nicht angefasst); `label_file`-Ergänzung nach `check` gegen den Container (braucht `deploy`, B3); Inhalt der Variablenliste unter 2.30.2 auf der VM; Debian 12.

**Nach der Sicherheitsprüfung (B2-1 bis B2-4):** gekürzte Warnliste → `model_limit`; Symlinks der Eingabepfade zählen für Schreiber und `bind_contains_project`; Volume-Labels am Dienst sind reserviert; Maskieren vor dem Kürzen; abgelaufene Zeit → `config_timeout` (auf der VM noch nicht erneut gemessen).

## 25. Nachtrag B3 (2026-12-22)

B3 gebaut: `deploy`, Job, Ausgabe, Erfolg, fehlende Bind-Ordner. Die Punkte „Offen für B2“ aus §23 sind am Code erledigt.

**Abweichungen und Festlegungen der Umsetzung:**

- Angelegte Ordner werden nur zurückgebaut, solange `up` nicht gestartet wurde; danach können Container auf sie verweisen.
- `GET /{name}` liefert zusätzlich `lastJobId`, damit die Oberfläche einen Job nach dem Neuladen wiederfindet.
- Ungültige Nonce und falscher `confirmName`: `403 denied`; unbekannter oder fremder Job: `404 not_found`.
- Die bestätigten Container-IDs einer Übernahme werden vor `up` gespeichert, nicht erst beim Erfolg.
- Ist die `up`-Unit nicht nachweislich inaktiv: `failed` mit `reason: unit`; der nächste Lauf wird am Unit-Zustand abgewiesen.
- Ohne Bearbeiten-Modul hat der Weg eine eigene Job-Sperre, sonst die des Helpers.

**Nach der Sicherheitsprüfung (M-1, M-2, N-1 bis N-5):**

- Übernahme-IDs werden erst unmittelbar vor `up` gespeichert (nicht beim Jobstart, siehe oben) und zurückgenommen, wenn `up` nachweislich nicht lief (`sandbox_incomplete` oder Plan nie übergeben). Scheitert das Speichern, läuft kein `up`.
- Ist die Unit nicht nachweislich inaktiv, bleibt der Ausgang `failed`/`unit`, auch bei Abbruch oder SIGTERM.
- Der bereitgestellte Stand liegt je Job in `deployed-<jobId>.json` und `.env`; `project.json` nennt ihn (`deployed.state`). Sein atomares Schreiben schaltet den ganzen Stand um, nicht benannte Dateien werden danach und beim Start gelöscht. Wo §3 bis §11 `deployed.json` nennen, ist diese Datei gemeint.
- Scheitert beim Start der Inaktiv-Nachweis: Audit `recovery`/`failed`; `deploy` antwortet `busy`, bis ein neuer Versuch gelingt.
- Audit: `origin_dirs` bei Übernahme, `images` auch bei `failed`, `cancelled`, `interrupted`, teilweise angelegte Ordner unter `created_dirs`.
- `job.cancel` antwortet `{jobId, stack}`.

**Offen für K1:** Die Helper-Unit bekommt `RuntimeDirectory=dockpit-compose`. Die frühere Begründung (ohne sie scheitere `deploy` mit `reason: state`) ist auf Debian 13 widerlegt, siehe §26.

**Offen (VM):** siehe §26.

## 26. VM-Nachweis B3 (2026-12-22)

Debian 13 (systemd 257.13, Kernel 6.12.118, Docker 29.10.0, Compose 5.8.0 und das Release-Binary 2.30.2), Stand `93174e5`, echter Helper und `dockpitd`, Units unter `/run`, Wegwerfkonten, Rückbau vollständig. Langsame oder hängende Pulls kamen aus einer Test-Registry auf `127.0.0.1`.

| Nachweis | Befund |
|---|---|
| SC-V-5 Ordner | fehlende Bind-Ordner samt Zwischenordner gehören dem Admin (`0700`), nichts Neues im Home gehört root |
| SC-V-5 Abbruch beim Pull | `cancelled` nach 1,2 s, Unit inaktiv, kein Container, Pull läuft nicht weiter, Ordner bleiben, `.env`- und `job.json`-Datei weg |
| Helper-SIGTERM beim Pull und während `up` (`service_healthy`) | `interrupted`, weit unter 70 s; nach Neustart `lastOutcome: interrupted`, Job `404`. Bei SIGTERM während `up` bleiben erzeugte Container stehen |
| Helper-SIGKILL beim Pull | Start stoppt die `up`-Unit, `lastOutcome: interrupted`, Audit, Laufzeitdateien weg |
| SC-13 | laufend und Einmal-Dienst `applied`; unhealthy, Neustartschleife (Exit 0 und 1) und Exit 3 `failed`/`verify`, kein `deployed` |
| `label_file` nach `check` geändert | `deploy` `409`, kein Container; geändert während `up` läuft: nur die geprüften Labels im Container |
| `secrets`/`configs: environment:` | Wert im Container, nicht in dessen Umgebung; unverändert keine Neuerstellung; geändert: `forceRecreate`, alle Dienste neu |
| Werte | in Journal, Audit, Antworten, Job-Ausgabe und `project.json` nicht gefunden |
| `up`-Unit im Lauf | per D-Bus aus dem Helper gestartet, `DynamicUser`, Gruppe des Sockets, `CapEff`/`CapBnd` 0, `NoNewPrivs`, Seccomp, feste Umgebung, argv von Compose wie §5.3 |
| `systemd-analyze security` | `dockpit-compose-up` 0.6 (während des Laufs), `dockpit-helper` 4.5, `dockpitd` 1.3 |
| SC-20 | Drop-ins `PrivateNetwork=no`, `ProtectHome=no`, `BindPaths=/run/dockpit`, `BindPaths=/run/dbus`: je `reason: sandbox`; `DynamicUser=no`: `reason: unit`; nie ein Container |
| `socket()` je Unit (Sonde mit den übergebenen Eigenschaften) | nur `up` darf `AF_UNIX` (Docker-Socket erreichbar, Helper-Socket, D-Bus und systemd `ENOENT`); `stackfile`, `stackconfig`, `stackdir` `EAFNOSUPPORT`; überall kein `AF_INET`/`INET6`/`NETLINK`/`PACKET`, `io_uring` `EPERM`, nur `lo` |
| SC-17 unter `strace`, echter Worker, 5.8.0 und 2.30.2 | kein `open` auf eine vom Modell benannte Datei; einziger Zugriff `stat` auf die Quelle von `secrets: file:` (`EACCES`). Modell: `env_file`, `include`, `extends`, `label_file` und `use_api_socket` (nur 5.8.0), `secrets`/`configs`, `devices`, `volumes_from`, `post_start`/`pre_stop`, `logging`, `blkio_config`, `sysctls`, Volume `image` (nur 5.8.0) |
| SC-17, `gpus`, `deploy.resources` mit `devices`/`generic_resources` | ohne GPU scheitert der Start in dockerd (`reason: up`); bis dahin ebenfalls kein Öffnen |

**Abweichung von der Annahme in §25:** Im Mount-Namespace des Helpers ist `/run` trotz `ProtectSystem=strict` beschreibbar (`mountinfo`: `rw`). Ohne `RuntimeDirectory=dockpit-compose` legt der Helper den Ordner selbst an und `deploy` gelingt. systemd.exec(5) nennt als Ausnahmen von `strict` nur `/dev`, `/proc` und `/sys`. Für Elena: Die Sandbox der Helper-Unit begrenzt Schreibzugriffe unter `/run` nicht. K1 setzt die `RuntimeDirectory` trotzdem (Modus, Aufräumen beim Stoppen, Debian 12 nicht gemessen).

**Kleiner Punkt:** Der Audit-Eintrag `compose_job_cancel` von `dockpitd` hat einen leeren Stack; der Eintrag des Helpers nennt ihn.

**Offen:** SC-V-4 (Konsolen-`up` nach dem Bereitstellen) ist nicht gemessen: Die Auto-Mode-Prüfung der Arbeitssitzung hat den Lauf abgelehnt, er braucht die Freigabe des Nutzers. Außerdem Debian 12.

## 27. Nachtrag B4 (2026-12-22)

B4 gebaut: Quelle `deployed` (vorherigen Stand bereitstellen, Images aktualisieren), `network.create`, `volume.create`, Update-Anzeige für registrierte Projekte. Die Übernahme (§10, SC-19) war mit B2/B3 vollständig; sie läuft auch bei `deployed`. `deploy` nimmt jetzt erst die Job-Sperre und holt dann eine gescheiterte Bereinigung nach.

**Abweichungen und Festlegungen der Umsetzung:**

- Gespeichert wird immer das Modell mit den Image-Referenzen; die ID steht nur im Modell, das `up` bekommt. So bewertet der nächste Rückweg und das Aktualisieren wieder die Referenz.
- Bei `deployed` liest der Config-Worker ohne Compose-Lauf die Secret- und Config-Dateien und probiert die Bind-Quellen (`access` im Plan, argv unverändert).
- Die Datei muss auch bei `deployed` für den Handelnden lesbar sein (§3.3); fehlt sie oder ist sie unbrauchbar, handelt nur der Eigentümer.
- Werte für `secrets: environment:` kommen aus `deployed-<jobId>.env`. Die Warnungen, die nur das Lesen der Dateien findet (`name_ignored`, `dotenv_differs`, `dotenv_included`), und die Eingabe-Hashes werden in den neuen Stand übernommen.
- `bind_contains_project` prüft bei `deployed` die Secret-/Config-Dateien und die Compose-Datei, nicht die übrigen Eingabedateien (ihre Pfade sind nicht gespeichert).
- §4: `check` liefert zusätzlich `parentInterfaces` und `plan.services[].previousImage`, die Liste `home` (von `dockpitd`).
- §9: Ohne `parent` aus Bridges von Docker (`docker0`, `docker_gwbridge`, `br-<12 Hex>`). Adressen nur IPv4. Fehler als `invalid_input` + `reason`, `conflict` + `exists`; keine neuen Codes. Anlegen hält die Job-Sperre.
- §15: Der Update-Check erkennt registrierte Projekte (nur eigene Container) zusätzlich zu `io.dockpit.stack` und kennzeichnet sie mit `compose`.

**Befunde der Sicherheitsprüfung (B4-1 bis B4-4), behoben:**

- B4-1: `deployed.inputs` wächst beim Bereitstellen aus `deployed` nicht mehr. Die gelesenen Secret- und Config-Dateien ersetzen Einträge mit gleichem Pfad und geben Einträgen mit gleichem aufgelösten Pfad den Inhalt (B4-5); neue Pfade werden nicht angehängt. Secret- und Config-Dateien sind schon Eingaben des Datei-Checks. Secret-Änderungen verfolgt `deployed.secrets`.
- B4-2: Das Audit nennt den geprüften Ressourcennamen schon vor dem Helper-Aufruf; beide Audits nennen `gateway` und `ip_range`.
- B4-3: Das Audit der Bereitstellung nennt die wirksame Pull-Richtlinie (`never`).
- B4-4: Ein Stand ohne Image-ID ergibt `compose_previous_unavailable`, sobald die Referenz wieder ein Image benennt.

**VM (SC-V-6/7):** gemessen, siehe §28.

## 28. VM-Nachweis B4 (2026-12-22)

Debian 13 (systemd 257.13, Docker 29.10.0 mit containerd-Image-Store, Compose 5.8.0), Stand `306725b`, echter Helper und `dockpitd`, Units unter `/run`, Helper unter `/usr/bin/dockpit-helper` (`WorkerPath`), Wegwerfkonten, Rückbau vollständig.

| Nachweis | Befund |
|---|---|
| SC-V-6 Portkonflikt v1→v2 | `failed`/`up`, `deployed` bleibt v1; `check {source:"deployed"}` und `deploy` `applied` |
| Verschobener Tag | `previousImage` = alte ID, `up` mit `sha256:…` und `--pull never` `applied`; `Config.Image` ist die ID. Auch wenn das alte Image nur noch ohne Tag und ohne Container vorliegt (Container von v2 schon neu erstellt) |
| `sha256:` mit 2.30.2 | Release-Binary direkt (nicht in der `up`-Unit): `up --pull never` startet |
| containerd-Store | `ImageID` der Containerliste = `Id` von `image inspect` = gespeicherte `imageId` |
| Fehlendes Image | `409 compose_previous_unavailable`, auch wenn der Tag auf ein anderes Image zeigt; `pull: always` wird weiter geprüft |
| Aktualisieren | `pull: always` zieht das Image, Container neu mit der Tag-Referenz |
| Update-Liste | Container mit ID-Referenz erscheint mit `compose` und der Referenz des Stands; nach bestätigter Herkunft `current`, nach verschobenem lokalen Tag `update_available` mit `tag_moved` |
| `parentInterfaces` aus der Helper-Unit | die physische Schnittstelle und eine Wegwerf-Bridge; keine `docker0`, `br-…`, `veth…`, `lo` |
| `network.create` | bridge und macvlan angelegt; `lo`, `docker0` `parent`, belegtes Subnetz `overlap`, zweites Anlegen `exists`, fremder Name `name`. Docker 29 erlaubt ein zweites macvlan auf demselben Parent |
| `volume.create` | angelegt (`local`, ohne Optionen und Labels); `exists`, `name` |
| Nonce nach dem Anlegen | `deploy` `409 conflict`, neues `check` nötig |
| SC-V-7 Übernahme | Konsolen-Projekt mit anderem `working_dir`: `takeover` mit Gegenüberstellung, leeres Volume, `remaining`; keine Inspect-Werte; ohne oder mit falschem `confirmName` `403`; danach Container ersetzt, IDs in `project.json`; ein neuer fremder Container verlangt auch bei `deployed` eine neue Bestätigung |

**Beobachtungen:**

- Compose-Pulls belegen keine Herkunft: Container registrierter Stacks stehen in der Update-Liste auf `origin_unconfirmed`, bis ein Admin die Referenz erlaubt. Offen für Schritt 4. *Ersetzt durch [updates-registry-settings.md](updates-registry-settings.md) §1 und §6.4: Die Zustimmung je Referenz entfällt; Compose-Läufe mit `pull: always` liefern Belege.*
- Der Job meldet kurz `phase: done` bei leerem `outcome` (Stand wird gespeichert). Die Oberfläche richtet sich nach `outcome`.

**Nicht gemessen:** SC-V-4, Debian 12.

## 29. Nachtrag B5 (2026-12-22)

B5 gebaut: Stoppen, Starten, `remove.preview`/`remove`, `unregister`; dazu B4-5 (`mergeInputs` gleicht auch über den aufgelösten Pfad ab).

**Abweichungen und Festlegungen der Umsetzung:**

- Das Entfernen liegt in `internal/compose`. Aus `stack-remove` wiederverwendet: Engine-Aufrufe samt Vorschauzeilen, Stopp-Timeout, Volume-Fingerabdruck, Netzwerk-Verweise, Gründe und Warnungen, Prüfung je Objekt vor dem Löschen. Kein eigenes Journal je Schritt: `job.json` hält die Art des Jobs, `remove_start` alle Objekte. Nach Absturz wird nichts gelöscht **und nichts wieder gestartet**, Ausgang `remove_partial` (stack-remove §6 startet in der Stopp-Phase wieder). SIGTERM während des Stoppens: `interrupted`, während des Löschens: `remove_partial`.
- Volumes werden nur gelöscht, wenn ihr Projektlabel **gleich** dem Stack-Namen ist (strenger als §11 „nie fremdes Label“: auch ohne Label bleibt es), Treiber `local` ohne Optionen. Anonyme nie.
- Netzwerke: das Projektlabel allein genügt nicht; das Netz muss im bereitgestellten Modell stehen oder an einem zu entfernenden Container hängen. Als `external` in diesem oder einem anderen registrierten Stand genannte Netze und Volumes bleiben.
- Bleibt beim Entfernen durch den Eigentümer ein zu entfernendes Netz oder Volume übrig, bleibt auch der Stand, sonst wäre es nicht mehr entfernbar.
- `unregister` verlangt: keine eigenen Container und kein Netzwerk, das ein Entfernen jetzt löschen würde. Netze, an denen fremde Container hängen, sperren nicht.
- Starten wartet auf `service_healthy` und `service_completed_successfully` (höchstens 60 s); ein Erfolgsnachweis nach SC-13 findet nicht statt.
- Stoppen und Starten ändern `lastOutcome` nicht.
- Vor jedem gelöschten Netzwerk und Volume schreibt der Job synchron `network_remove_start` bzw. `volume_remove_start` (Job-ID, Name), erst nach den Prüfungen und direkt vor dem Aufruf. Lässt sich der Eintrag nicht schreiben, bleibt das Objekt (`kept`, `network_kept`/`volume_kept`).
- Starten prüft die Sperrliste vor dem Job für alle Container und im Job je Container noch einmal direkt vor dem Start; schlägt die zweite Prüfung an: `failed`/`start`. Pausierte Container bleiben pausiert (`unchanged`).
- Scheitert beim Entfernen ein Stopp, versucht der Wiederanlauf jeden gestoppten Container, auch wenn einer nicht startet.
- `unregister` antwortet `busy`, solange ein unterbrochener Job nicht beendet ist.
- Neue Werte: `no_changes` (422, bestehender Code), `conflict` mit `reason: resources`, Job-Felder `kind`, `objects`, `notes`.

**Nicht gemessen:** SC-V-8, `depends_on`-Label mit mehreren Einträgen (§22.5).

## 30. VM-Nachweis B5 (2026-12-22)

Debian 13 (systemd 257.13, Kernel 6.12.118, Docker 29.10.0, Compose 5.8.0), Stand `281fe9f`, echter Helper und `dockpitd`, Units unter `/run`, Wegwerfkonten `dpb5*`. 82 Prüfungen bestanden, kein Codefehler. Rückbau vollständig (Konten, Docker-Ressourcen, Images wie vorher; die übrigen Container liefen ohne Neustart weiter).

| Nachweis | Befund |
|---|---|
| Label `depends_on` mit mehreren Einträgen (§22.5) | `k-cache:service_started:false,m-migrate:service_completed_successfully:false,z-db:service_healthy:false` |
| Stoppen | durch zweiten Admin ohne Dateizugriff `applied`; abhängige Dienste zuerst, beendeter Einmal-Dienst `unchanged` |
| Starten | Abhängigkeiten zuerst; der abhängige Dienst erst nach `healthy` und Exit 0 der Abhängigkeiten; `unhealthy` und gescheiterter Einmal-Dienst: `failed`/`start`, Abhängige nicht gestartet; Admin ohne Dateizugriff `compose_file_unreadable` |
| Starten mit gesperrter Quelle | Bind auf `/root`, `/var/lib/dockpit-helper`, `/run/dockpit`, `/proc/1/root` und Volume-`device` auf `/root`, `/run/user`: `422 compose_invalid`, auch der freie Dienst startet nicht; wiederhergestellt: `applied` |
| Fremde und Einmal-Container mit Projektlabel | bei `stop`, `start`, `remove` unverändert (`kept`) |
| SC-V-8 ohne Volumes | nur eigene Container und das Netz `default`; Netz mit fremdem Container `in_use`, `external` eines anderen Stacks `external`, nur gelabeltes Netz `not_owned`; alle Volumes bleiben |
| SC-V-8 mit Volumes | nur das Volume mit eigenem Projektlabel gelöscht; ohne Label, fremdes Label, `external`, `driver_opts` bleiben |
| Vorschau und Nonce | falscher Name, zweite Verwendung, anderer Admin `403`; fremder Container neu an einem zu löschenden Netz `409` |
| Entfernen durch zweiten Admin | `keepsState`, `deployed.*` byte-gleich; der Eigentümer stellt daraus wieder bereit |
| Entfernen durch den Eigentümer | `deployed.*` weg; Datei und Ordner unverändert |
| `unregister` | mit eigenen Containern `409 resources`; Nicht-Eigentümer `403`; Konto gelöscht bzw. andere UID: zweiter Admin darf, Audit mit `old_owner` und `reason`; Datei und Ordner bleiben |
| ohne Verwaltungszugriff | `stop`, `start`, `remove/preview`, `DELETE` je `403` |

**Beobachtungen:**

- Starten prüft nur die Sperrliste (§11), nicht die Warnungen aus §6. Zeigt ein Bind nach dem Bereitstellen per Link auf `/`, startet der Container ohne neue Bestätigung. Bei `/var/run/docker.sock` lehnte im Versuch nur Docker ab (Socket auf vorhandenes Verzeichnis). Entspricht dem Restfenster aus §7; für die Sicherheitsprüfung.
- Ein nach der Vorschau neu angelegter fremder Container ändert den Plan nicht, wenn er kein Netz und Volume des Plans berührt: Er bleibt stehen (wie bei stack-remove).
- Entfernt der Eigentümer ohne Volumes, ist der Stand weg; eine zweite Vorschau mit Volumes meldet `no_changes`. Die Volumes sind danach nur noch außerhalb von Dockpit löschbar. Hinweis für Schritt 4.

**Nicht gemessen:** SIGTERM und Abbruch während `stop`/`start`/`remove`, Teilfehler der Engine beim Entfernen, Fehler der Namensauflösung bei `unregister`, SC-V-4, Debian 12.

## 31. Nachtrag K1: Paket und Unit, SC-V-9 (2026-12-22)

Debian 13 (systemd 257.13, Docker CE 29.10.0, Compose 5.8.0), Paket aus Stand `3af8e49`, installiert mit den Paket-Units, Wegwerfkonto `dpbkadm`. Rückbau: Pakete, Container, Images, Netzwerke und Volumes wie vorher, Docker und containerd nicht neu gestartet; es bleibt das gesperrte Systemkonto `dockpit` (linux-standards §5).

**Gebaut:** Compose nicht mehr in `Depends`, `Recommends: docker-compose-plugin (>= 2.30.2)`; `RuntimeDirectory=dockpit dockpit-compose`; Kommentare zu den Lockerungen; Changelog, `INSTALL.md`, `dockpit-helper(8)`; Paket fest mit `xz` (unter Ubuntu gebaut wäre es `zstd`). `postrm purge` löschte `projects/` schon.

| SC-V-9 | Ergebnis |
|---|---|
| Ohne Docker-Repository (`apt-get -s`, Status ohne Docker-Pakete) | installierbar mit `docker.io`, Plugin nur als Empfehlung genannt |
| Mit Repository (simuliert, Plugin fehlt) | `apt` nimmt `docker-compose-plugin` mit |
| **Mit Debians `docker-compose` und Repository** | **nicht erfüllt:** `apt` wählt das Plugin dazu (simuliert), `dpkg` scheitert mit „trying to overwrite …/cli-plugins/docker-compose“ (nachgestellt mit `dpkg --root`). Keines der beiden Pakete erklärt `Conflicts`/`Replaces` |
| `--no-install-recommends` | installiert und läuft |
| Ohne Compose bzw. ohne D-Bus (Pfad nur im Namespace des Helpers verdeckt) | `compose_missing` bzw. `dbus_missing`, `503` je Route, Containerliste `200`; nach Rückbau ohne Paketänderung wieder `ok` |
| Upgrade, Downgrade, `remove`, Neuinstallation, `purge` | je Exit 0; `remove` behält `projects/`, `purge` entfernt Zustand, Konfiguration und Laufzeitordner |
| `lintian` 2.122.0 | nur `aliased-location` für `lib/systemd/system` (schon vor K1, Pfad absichtlich stabil) |
| `systemd-analyze security` | `dockpit-helper` 4.5, `dockpitd` 1.3, `dockpit-stackfile` 0.7, `dockpit-stackconfig` 0.7, `dockpit-compose-up` 0.6 |

**Ablauf mit der Paket-Unit:** registrieren, Variable setzen, prüfen, bereitstellen (`applied`, fehlender Bind-Ordner gehört dem Admin, Secret aus Variable im Container), stoppen, starten, entfernen mit Volume, `unregister`: alles erfolgreich. Während `up` lag die `.env` (`0600 root:root`) in `/run/dockpit-compose` (`0750 root:root`), danach war der Ordner leer; in der `up`-Unit war von `/run` nur Socket und Credential sichtbar, `/run` `ro`. Vor dem Löschen standen `helper_compose_network_remove_start` und `helper_compose_volume_remove_start` mit Job-ID und Name im Journal, der Variablenwert weder in Journal noch Audit-Log.

**Pfadprüfung unter der Paket-Sandbox:** `/var/lib/dockpit-helper`, `/var/lib/dockpit/`, `/run/dockpit`, `/run/dockpit-compose`, `/var/run/dockpit-compose`, `/proc/1/root/etc` → `path_protected`; `/root`, `/run/user/1000`, `/tmp` → `bind_source_unverifiable`; `/etc`, `/` → Warnungen `bind`, `policy_bind_root`.

**Elenas Auflage, `/run` im Helper:** `/proc/<pid>/mountinfo` zeigt `/run` als `rw` (auch `/run/lock`); Schreiben nach `/run` gelingt, nach `/usr` nicht. Ursache: `ProtectKernelTunables=yes` und `ProtectControlGroups=yes` lassen `/run` auf systemd 257 trotz `ProtectSystem=strict` beschreibbar (je einzeln mit `systemd-run` gemessen; mit `strict` allein ist `/run` `ro`). Die Helper-Sandbox begrenzt Schreibzugriffe unter `/run` also nicht. Mit zusätzlich `ReadOnlyPaths=/run` war `/run` in einer Testunit `ro` und deren `RuntimeDirectory` `rw`; **nicht** in die Helper-Unit übernommen, weil ungeprüft ist, was der Helper und PAM unter `/run` sonst schreiben. Entscheidung Elena 2026-12-22: jetzt nicht übernehmen (keine zusätzliche Macht für den ohnehin als root laufenden Helper; ungetestet könnte die Sperre PAM oder die Anmeldung brechen). Eigener Härtungspunkt mit VM-Test.

**Offen:** Debian 12 samt Release-Gate aus SC-V-9 (keine VM); Dateikonflikt oben; `INSTALL.md` nennt bis dahin die Abhilfe.

## Quellen

systemd.exec(5); `src/core/dbus-execute.c` (v252, v257: leere Allow-Liste) und `src/shared/seccomp-util.c` (`@privileged` enthält `@chown`); `docker/compose` `pkg/compose/create.go` (`parseSecurityOpts`: v2.30.0 bis v2.32.4 ohne `builtin`-Ausnahme, ab v2.33.0 mit); `docker/compose` `docs/reference/compose.md`, `compose_up.md`, `pkg/compose/reconcile.go` (Rückfrage bei abweichendem Volume) und `docker/docs` (`--wait`), context7, 2026-12-22; RPM `Recommends` (`rpm-software-management/rpm`, `docs/manual/tags.md`) und `packaging/rpm/dockpit.spec` auf `feature/rpm-test`; sonst PL.
