# Spezifikation: Stacks mit Docker Compose

Status: **Elena 2026-12-22: freigegeben mit Auflagen, A-1..A-11 eingearbeitet; up-Unit-Variante nach B0.** Review 1 (R-1 bis R-20) und die Auflagen stehen in §21. B0 und B1 sind frei, B2 setzt A-1 bis A-3 im Text voraus (erfüllt). F-1 bis F-7, N-1 und N-2 vom Nutzer entschieden (§0). Noch kein Code.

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
| F-5 | Aktualisieren läuft über Compose mit allen Images; Auswahl, Digest-Bindung, Image-Vergleich und automatischer Rückweg entfallen |
| F-6 | `docker-compose-plugin >= 2.30.0` ist **Recommends**, nicht Depends; der Helper prüft die Version. Fehlt Compose oder ist es zu alt, sind nur die Stacks abgeschaltet, mit klarer Meldung. E-1 (Mindestversion, v1 ausgeschlossen) gilt inhaltlich |
| F-7 | Die gespeicherten Variablen eines Stacks ändert nur der Eigentümer der Compose-Datei, wie bei der Datei selbst |
| N-1 | Erweitert F-2: Dialog `foreign_draft`, wenn andere in eingelesene Dateien oder Ordner schreiben können **und** sich die Eingaben seit dem letzten erfolgreichen Bereitstellen geändert haben. Private Dateien: ein Klick |
| N-2 | `unregister` nur durch den Eigentümer. Ausnahme: sein Konto existiert nicht mehr oder die UID passt nicht, dann jeder erhöhte Admin mit Namenseingabe und Audit. „Entfernen“ der Container bleibt für alle erhöhten Admins |

## 1. Zweck, Umfang, Nicht-Ziele

Dockpit stellt gewöhnliche Compose-Dateien mit Docker Compose bereit: YAML einfügen oder vorhandene Datei übernehmen, Variablen eintragen, ein Klick, Ausgabe live.

**Umfang:** registrieren, bearbeiten, prüfen, bereitstellen, vorherigen Stand bereitstellen, Images aktualisieren, stoppen, starten, entfernen, Registrierung löschen, fremde Projekte übernehmen, fehlende externe Netzwerke (bridge, macvlan) und Volumes anlegen.

**Nicht-Ziele:** `build:` (späterer Schritt), `provider`, `models`, OCI- und Git-`include`, Registry-Anmeldung (private Images vorher auf der Konsole laden), mehrere Compose-Dateien und Override-Dateien, eigene seccomp-Profildateien, `credential_spec`, `docker compose watch|run|exec`, Projektordner außerhalb von `/home`, Swarm, Zurücksetzen von Volume-Daten, Versionshistorie.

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
    deployed.json     0600  Modell des letzten erfolgreichen Bereitstellens (enthält Geheimnisse)
    deployed.env      0600  nur die Werte für secrets: environment: dieses Modells
    job.json          0600  nur während eines Jobs (ohne Werte)
/run/dockpit-compose/                        0750 root:root, Laufzeitdateien 0600
```

`deployed{}`: Zeit, Benutzer, Revision, `varsRevision`, Modell-Hash, Profile, je Dienst SHA-256 der Image-Referenz und `imageId`, je Secret/Config ein SHA-256 des Inhalts, `inputs[]` je Eingabedatei (Pfad, aufgelöster Pfad, SHA-256; §6), `warnings[]` (Code, Dienst, SHA-256 des Werts), Volume-Namen. **Kein Warnwert und keine Image-Referenz im Klartext**, beide können Geheimnisse enthalten; die Referenz für den Rückweg steht in `deployed.json`. In `project.json` bleibt es auch nach dem Pull beim Hash (Audit siehe §12). `takeover{containerIds[], by, at}`: die bei einer Übernahme bestätigten Container (§10). Regeln wie bisher (stack-apply §6.2): `os.Root`, Besitzer- und Moduskontrolle mit `Lstat`, keine Symlinks, atomar mit `fsync`, strikte Dekodierung. Höchstens 64 Projekte, `vars.json` ≤ 128 KiB, `deployed.json` ≤ 2 MiB.

`deployed.json` wird nur beim nächsten erfolgreichen Bereitstellen ersetzt und beim Entfernen des Stacks durch den Eigentümer (§11), beim Löschen der Registrierung und bei `purge` gelöscht.

### 3.3 Name, Ordner, Eigentum

- **Name** = Compose-Projektname (`-p`), Regel `^[a-z0-9][a-z0-9_-]{0,31}$` wie bisher. `name:` der Datei zählt nicht (Hinweis `name_ignored`, wenn abweichend).
- **Ordner** (nur beim Registrieren vom Client): absolut, `path.Clean`-gleich, ≤ 4096 Byte, ohne Steuerzeichen und **ohne `$`** (systemd ab 254 und Compose würden ihn ersetzen; Debian 12 = 252 kennt `--expand-environment` nicht), unter dem Home des handelnden Admins aus `passwd`, das selbst unter `/home/` liegen muss, mit mindestens einem Segment, keine Punkt-Segmente, keine Komponente ein Symlink. Ein Ordner gehört höchstens zu einem Stack.
- **Anlegen („YAML einfügen“):** der Datei-Worker (§5.1) legt fehlende Ordner (`0750`) und die Datei (`0640`, `O_EXCL`) als Admin an. Existiert eine der vier Dateien schon → `compose_file_exists`, die Oberfläche bietet „Vorhandene Datei übernehmen“ an.
- **Eigentümer** ist das Konto `ownerUid`/`ownerName` aus `project.json`. `register` setzt es auf den Handelnden und verlangt auch beim Übernehmen, dass Ordner und Datei seiner UID gehören.
- **Schreiben** (Datei und Variablen, F-4/F-7) nur, wenn UID **und** Name des Handelnden dem Eigentümer entsprechen und Ordner und Datei dieser UID gehören, sonst `compose_file_readonly`. Gehört die Datei oder der Ordner inzwischen einer anderen UID → fail closed `compose_owner_changed` (auch für den Eingetragenen); `check`/`deploy` bleiben möglich, dann **immer** mit `foreign_draft` (§6).
- **Schreibweg:** Temp-Datei im selben Ordner (`O_EXCL`), Gruppe der alten Datei per `fchown(-1, gid)`; gelingt das nicht, wird `g-w` entfernt. Modus der alten Datei ohne `o-w`, setuid, setgid und Sticky; `fsync`, `rename`, `fsync` des Ordners. ACLs der alten Datei gehen dabei verloren; die Oberfläche nennt das beim Speichern einer Datei mit ACL.
- **Lesen:** `O_NOFOLLOW|O_NONBLOCK` für jede Komponente unterhalb des Homes (ein FIFO blockiert so nicht; gilt auch für Secret- und Config-Dateien), reguläre Datei, ≤ 256 KiB, gültiges UTF-8. Symlink als Compose-Datei → `compose_file_invalid`.
- **Revision** = base64url(SHA-256 der Bytes). `save` verlangt `baseRevision`; weicht die Datei ab (Konsole, git) → `409 stack_revision_conflict`, die Oberfläche lädt neu. Das Zeitfenster zwischen Vergleich und `rename` bleibt (nur gegenüber Prozessen mit Schreibrecht im Ordner).
- **Externe Änderung:** kein Fehler. `get` zeigt `changedOutside`, wenn die Revision nicht `savedRevision` ist. Bereitgestellt wird immer, was geprüft wurde.
- **Fehlende Datei oder Ordner:** Zustand `file_missing`. Dann handelt nur `ownerUid`: „vorherigen Stand bereitstellen“, Aktualisieren und Starten bleiben für den Eigentümer möglich. Stoppen und Entfernen bleiben für alle erhöhten Admins (N-2). Ordner umziehen = Registrierung löschen und neu anlegen.
- **Anderer Admin:** die Liste zeigt jedem angemeldeten Benutzer Name, Ordner, Eigentümer und Containerstatus (ohne Dateizugriff). `get`, `check`, `vars` verlangen, dass der Handelnde die Datei lesen darf, sonst `403 compose_file_unreadable` (Debian-Homes sind üblicherweise `0700`).
- **Variablen** ändert und importiert ebenfalls nur der Eigentümer (F-7). Andere Admins mit Leserecht sehen, zeigen Werte an (S-3) und stellen bereit.
- **Override-Dateien** (`compose.override.yaml` u. ä.) und `.env` im Ordner wertet Dockpit nicht aus, die Konsole schon. Warnungen `override_ignored`, `dotenv_differs` (§6).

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

**Variablen:** Schlüssel `^[A-Za-z_][A-Za-z0-9_]{0,127}$`; abgelehnt (ohne Rücksicht auf Groß/Klein) Präfix `COMPOSE_` sowie `PATH`, `HOME`, `LANG`, `DOCKER_HOST`, `DOCKER_CONFIG` (die Prozessumgebung würde sie überdecken). Wert gültiges UTF-8 ohne NUL, CR, LF, ≤ 4 KiB (mehrzeilig: `secrets: file:`); ≤ 128 Einträge, zusammen ≤ 64 KiB. Variablendatei: `KEY='…'`, `'` als `\'` (PL §3); Wert mit abschließendem `\` oder `\'` **zu testen**, bis dahin Ablehnung.

**`vars.import` (E-2):** strenger Zeilenleser für `KEY=wert`, `KEY='wert'`, `KEY="wert"` ohne Escapes, Kommentare, Leerzeilen. Alles andere und gesperrte Namen landen in `skipped` (Zeile, Grund; nie der Wert). ≤ 64 KiB.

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
| `compose_outdated` | `docker-compose version --short` < 2.30.0, nicht auswertbar oder nicht in 5 s |
| `dbus_missing` | systemd nicht PID 1 (`/run/systemd/system`) oder `/run/dbus/system_bus_socket` fehlt (wie stack-folders §5) |

- Die Version ermittelt ein Kindprozess des Helpers mit fester argv und leerer Umgebung; erst nach der Besitzerprüfung. Das Ergebnis wird gemerkt, bis sich Gerät, Inode oder Änderungszeit des Binarys ändern. Nach der Installation ist kein Neustart nötig.
- Liegt ein Grund vor: `list` antwortet weiter (nur Anzeige) mit `availability {ok:false, reason, version, minVersion:"2.30.0"}`, **jede andere** `compose`-Operation mit `503 compose_unavailable`. Container, Netzwerke und Monitoring bleiben unberührt; einzelne Stack-Container lassen sich weiter starten und stoppen. Daten in `projects/` bleiben.
- Meldungen (Entwurf, Jelena): „Stacks sind abgeschaltet: Docker Compose fehlt. Installieren Sie `docker-compose-plugin` ab 2.30.0 aus dem Docker-Repository.“; bei `compose_outdated` mit gefundener Version; bei `dbus_missing` „… der System-D-Bus fehlt. Installieren Sie `dbus`.“

Alle Läufe sind transiente Units mit **festem** Namen (linux-standards §4); Protokoll, Ausgabegrenzen und Inaktiv-Nachweis wie stack-folders §7. Gemeinsame Eigenschaften (systemd 252 genügt): `NoNewPrivileges=yes`, `ProtectSystem=strict`, `PrivateTmp`, `PrivateDevices`, `PrivateNetwork=yes`, `ProtectProc=invisible`, `ProtectKernelTunables/Modules/Logs`, `ProtectControlGroups`, `ProtectClock`, `ProtectHostname`, `RestrictNamespaces`, `RestrictRealtime`, `LockPersonality`, `MemoryDenyWriteExecute`, `SystemCallArchitectures=native`, `SystemCallFilter=@system-service`, `SystemCallFilter=~@privileged @resources @aio` (`@aio` sperrt `io_uring`, das an `RestrictAddressFamilies=` vorbei Sockets öffnet), `SystemCallErrorNumber=EPERM`, `UMask=0077`, `TasksMax=64`. Ein Golden-Test hält jede argv vollständig fest.

`RestrictAddressFamilies=` bei diesen transienten Units: **leerer Wert** = keine Socket-Familie (über D-Bus wird die leere Allow-Liste zu `none`; `dbus-execute.c` v252 und v257, VM-Nachweis SF-T-31), sonst `AF_UNIX`. `systemd-run -p …=none` scheitert mit `Invalid argument`. `none` gilt nur in Unit-Dateien; dort hebt der leere Wert die Beschränkung auf.

**Pfade und argv:** systemd ersetzt `$VAR` in der argv einer transienten Unit. Ordner, Name, Profile und Dateiname stehen deshalb nie in der argv einer Unit, sondern kommen über stdin zum Worker.

### 5.1 Datei-Worker `dockpit-stackfile.service`

`/usr/bin/dockpit-helper stackfile-worker`, Auftrag (`read|write|create|dotenv`, Ordner, Dateiname, Revision, Inhalt) über stdin. `User=<admin>`, `CapabilityBoundingSet=`, `RestrictAddressFamilies=` (leer), `ProtectHome=tmpfs`, dazu `BindReadOnlyPaths=/home` (Lesen) bzw. `BindPaths=/home/<admin>` (Schreiben), `RuntimeMaxSec=10`, `MemoryMax=128M`. Zusätzlich nach der Sperrzeile `SystemCallFilter=fchown`: `@privileged` enthält `@chown`, ohne die Ausnahme scheitert der Gruppenerhalt aus §3.3 mit `EPERM` (Lockerung für Elena, **zu testen**).

### 5.2 `config` in `dockpit-stackconfig.service`

`User=<handelnder Admin>` (GID und Zusatzgruppen setzt systemd aus der Benutzerdatenbank), `CapabilityBoundingSet=`, `ProtectHome=tmpfs`, `BindReadOnlyPaths=/home`, `RestrictAddressFamilies=` (leer; B0 belegt, dass `config` ohne Socket läuft), `InaccessiblePaths=-` wie `inaccessible()` in `secretfolder/unit.go` (Positivliste, auch abweichende `--socket`/`--docker-socket`; die Funktion wird vor Schritt 5 gemeinsam nutzbar gemacht), dazu `/run/dockpit-compose`, `/var/lib/dockpit`, `/var/lib/dockpit-helper`, `RuntimeMaxSec=30`, `MemoryMax=512M`. `PrivateNetwork=yes` verhindert entfernte Abrufe auch dann, wenn ein Compose-Schalter versagt.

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

Zuvor `… config --profiles` und `… config --variables --format json` (fehlende Pflichtvariablen als Befund je Name). **Nur** `HOME` ist das des Eigentümers (`User=` bleibt der handelnde Admin), damit `~` und `${HOME}` wie auf dessen Konsole aufgelöst werden. `--env-file` steht **immer**, auch leer; damit liest Compose die `.env` des Ordners nicht (PL §1).

**SC-16 Die Worker-Ausgabe ist nicht vertrauenswürdig** (Compose läuft unter der UID des Admins und parst seine Datei). Modell, Ablehnungen, Sperrliste und Warnungen wertet **nur der Helper** aus: strikt dekodiert, Zahlen als `UseNumber`, Größengrenze vor dem Lesen (Modell ≤ 2 MiB), ein Überschreiten bricht ab. Der Worker liefert dazu nur Rohdaten: das Modell, die Liste der Eingabedateien und je Datei den Inhalts-Hash. Aufgelösten Pfad, UID, GID, Modus und ACL ermittelt der Helper **selbst** (nur Metadaten, SC-4).

**Zu testen:** `config -f -` mit `--project-directory` (relative `env_file`, `include`, `extends`; Ausweg: `-f <datei>` mit Revisionsvergleich davor und danach); ob `include` eine `.env` im eingebundenen Ordner liest oder `COMPOSE_*` übernimmt (dann ablehnen oder `env_file` erzwingen).

### 5.3 `up` in `dockpit-compose-up.service`

**SC-17 Die `up`-Unit liest den Inhalt keiner vom Modell benannten Datei.** Compose liest `security_opt: seccomp=<pfad>` clientseitig (`parseSecurityOpts`, `pkg/compose/create.go`, v2.30.0 und v5.0.0) und legt den Inhalt in die Container-Konfiguration (`docker inspect`). Deshalb lehnt §6 solche Werte ab. `env_file`, `label_file`, `include`, `extends` kommen im Modell nicht vor (SC-11); Secret- und Config-Dateien öffnet dockerd. B0 belegt die Invariante per `strace` mit 2.30.0 und der aktuellen Version; **je neuer Compose-Hauptversion wird sie erneut belegt**.

**Benutzer (Ziel, in B0 zu testen):** `DynamicUser=yes` mit `SupplementaryGroups=docker` statt root. Der Socket bleibt root-gleich, aber ein clientseitiges Lesen träfe keine root-Dateien. Die `.env`-Datei (`0600` root) erreicht die Unit dann über `LoadCredential=` (systemd ≥ 247) statt über den Pfad. Setzt voraus, dass der Socket `root:docker 0660` ist. Scheitert das, läuft die Unit als root mit zusätzlich `InaccessiblePaths=-/etc/shadow -/var/lib/docker`; Elena zeichnet die gewählte Variante ab.

Übrige Eigenschaften: `CapabilityBoundingSet=`, **`ProtectHome=yes`**, `RestrictAddressFamilies=AF_UNIX`, `InaccessiblePaths=-/run/dockpit -/var/lib/dockpit -/var/lib/dockpit-helper -/run/systemd -/run/dbus` (kein Weg zum Dienstmanager; **zu testen** zusammen mit `DynamicUser`), `RuntimeMaxSec=1800`, `TimeoutStopSec=30`, `MemoryMax=1G`. Images lädt dockerd, die Unit braucht kein Netz.

Programm: `/usr/bin/dockpit-helper compose-up-worker`. Eine transiente Unit erbt die Umgebung des Dienstmanagers (`DefaultEnvironment=`, `systemctl set-environment`); der Worker startet Compose deshalb mit **fester `cmd.Env`** wie §5.2, aber `HOME` leer, `DOCKER_HOST=unix://<-docker-socket des Helpers>`, zusätzlich `COMPOSE_REMOVE_ORPHANS=0`. Auftrag (Name, Ordner, Profile, `pull`, Modell, Pfad der `.env`) über stdin.

```
docker-compose --ansi never --progress plain -p <name> --project-directory <dir>
    --env-file <leere Datei | .env des Jobs> [--profile <p>]…
    -f - up -d --no-build --pull <missing|always|never> [--force-recreate]
```

- Modell über stdin, danach EOF. Eine Rückfrage von Compose (z. B. „Volume neu anlegen, Daten gehen verloren?“) bleibt so unbeantwortet, `-y` gibt es nicht (SC-8). **Zu testen:** Verhalten bei abweichender Volume- oder Netzkonfiguration (Ziel: Daten bleiben, Job endet, hängt nicht).
- Die `.env`-Datei (`/run/dockpit-compose/<jobId>.env`) enthält nur die von `secrets: environment:` und `configs: environment:` genannten Namen, nie als Prozessumgebung (PL §3), und wird nach dem Job und beim Helper-Start gelöscht. Jeder dieser Namen aus dem Modell muss die Schlüssel-Regex aus §4 samt Sperrnamen erfüllen, sonst Ablehnung (Zeileninjektion).
- **SC-10** Vor dem Start: Modell und Variablendatei ohne Schlüssel `COMPOSE_*`.
- **Zu testen:** `up` mit nicht sichtbarem `--project-directory` (Ausweg: `ProtectHome=tmpfs`, nur den Ordner lesend einbinden, `.env` per `InaccessiblePaths=` verdecken; SC-17 ist dann erneut zu belegen); ob Compose Secret- oder Bind-Quellen selbst prüft; `up -p <name>` über das Plugin ohne Docker-CLI. Scheitert die Unit grundsätzlich, Ausweg: Kindprozess des Helpers (dessen Sandbox, dann ohne `ProtectHome=yes`), neue Freigabe Elena.

## 6. Modellprüfung (`check`)

Ablehnungen, Sperrliste, Secret-Leserecht (als handelnder Admin) und Warnungen laufen bei **beiden** Quellen (`file` und `deployed`); bei `deployed` entfallen nur Datei lesen und `config`.

Reihenfolge: Erhöhung → Datei lesen → `config` → Modell dekodieren (≤ 2 MiB, ≤ 64 Dienste, 32 Netzwerke, 64 Volumes) → Ablehnungen → Pfade (§7) → Docker-Zustand (§9, §10) → Warnungen → Nonce. **Nie `--dry-run`** (fragt Registry und startet Provider-Suche).

**Ablehnungen** (Befund mit Dienst, Schlüssel, Zeile):

| Modell | Befund |
|---|---|
| `provider`, `models` (oben oder am Dienst) | startet Programme auf dem Host |
| `build` (auch neben `image`) | vorerst nicht unterstützt |
| entfernte `include`/`extends` | Fehler von `config` → `remote_source_disabled` |
| Label mit `io.dockpit.` oder `com.docker.compose.` an Dienst, Netzwerk, Volume | reserviert (`label_reserved`); Compose-Labels würden Eigentum und Übernahme fälschen |
| `security_opt` `seccomp` mit anderem Wert als `unconfined` oder `builtin` (Trenner wie Compose: erstes `=`, ohne `=` das erste `:`); `builtin` nur ab Compose 2.33.0, ältere lesen es als Dateinamen | `seccomp_profile_unsupported` (SC-17). Inline-JSON ist über Compose nicht möglich. Die Meldung sagt, dass eigene Profile nicht unterstützt werden; sie **rät nie zu `seccomp=unconfined`** |
| `credential_spec` | liest bzw. verweist auf Host-Dateien, nur Windows |
| Name in `secrets`/`configs: environment:` verletzt die Schlüssel-Regel aus §4 | `env_name_invalid` |
| Pfad mit `$` nach Entmaskieren oder nicht auflösbar (§7) | `path_invalid` |
| Sperrliste (§7) | `path_protected` |
| Dienst ohne `image`; `container_name` eines fremden Containers | |

**Änderungen am Modell (abschließend):** `label_file` je Dienst entfernen (die Labels stehen schon unter `labels`; PL Folge 4, einmalige Neuerstellung gegenüber der Konsole, Hinweis); aufgelöste Symlinks bei `secrets`/`configs file:` (§7); `name` = Stack-Name. Sonst bleibt das Modell byte-gleich, `$$` eingeschlossen. Jeder vom Helper eingesetzte String wird mit `$` → `$$` maskiert, weil `up` das Modell erneut interpoliert. **SC-18** Nach dem Ändern werden **alle** Pfade des fertigen Modells entmaskiert und erneut nach §7 geprüft. **SC-11** Nach der Änderung dürfen `label_file`, `env_file`, `extends`, `include`, `build`, `provider` nirgends vorkommen, sonst Abbruch `500`.

**Warnungen (C-2, blockieren nicht):** `privileged`, `use_api_socket`, `devices`, `device_cgroup_rules`, `gpus`, `cap_add`, `pid`/`ipc`/`uts`/`cgroup`/`userns_mode`/`network_mode: host`, `network_mode`/`pid: container:…`, `volumes_from`, `security_opt`, `sysctls`, `cgroup_parent`, `runtime`, `group_add`, privilegierte `post_start`/`pre_stop`, jeder Bind (eigene Stufe **hoch** für `/`, `/etc`, `/var`, `/var/lib`, `/run`, `/root`, `/home`, Docker-Socket, `/var/lib/docker`), Bind-Optionen (`propagation`, `selinux`, `recursive`), Volume mit `driver_opts` (besonders `o: bind`), `bind_unreadable`, `reserved_port`, `name_ignored`, `override_ignored`, `dotenv_differs`, `orphaned_services`, `volume_config_diverged`, dazu:

- `bind_contains_project` (**hoch**): beschreibbarer Bind oder beschreibbar eingebundenes Volume mit `device`, das die Compose-, eine Include-, `extends`- oder env-Datei umfasst (z. B. `./:/data`). Der Container kann das nächste Bereitstellen verändern; er zählt für `foreign_draft` als „andere“.
- `network_driver`: projektinternes Netz mit Treiber `macvlan`, `ipvlan`, `host` oder mit `driver_opts`.
- `foreign_resource`: nicht externes Volume oder Netz, dessen `name:` auf eine Ressource eines anderen Projekts zeigt.
- `logging_remote`: `logging.driver` außer `json-file`, `local`, `journald`, `none` (Logs verlassen den Host).

**Wert je Warncode** (kanonisches JSON, sortiert; Grundlage für Vergleich und Nonce):

| Code | Wert |
|---|---|
| Binds, `bind_unreadable`, `bind_contains_project`, `policy_bind_root` | Quelle (aufgelöst), Ziel, `ro`/`rw`, Bind-Optionen |
| `post_start`/`pre_stop` | Befehl, Benutzer, `privileged`, Umgebung des Hooks |
| Volume mit `driver_opts`, `network_driver`, `foreign_resource`, `volume_config_diverged` | Name, Treiber, alle Optionen |
| `logging_remote` | Treiber und Optionen |
| `reserved_port` | Host-IP, Port, Protokoll |
| `policy_registry` | Image-Referenz |
| übrige Dienstschlüssel | vollständiger Wert des Schlüssels |
| `name_ignored`, `override_ignored`, `dotenv_differs`, `orphaned_services`, `unreviewed_key` | Name aus der Datei, Dateinamen, abweichende Schlüsselnamen, Dienstnamen bzw. Pfad und Wert |

**Host-Policy (F-1), nur Warnungen:** `policy_bind_root` (Bind außerhalb `bindRoots`), `policy_registry` (Image aus nicht gelisteter Registry), `policy_host_network` (`allowHostNetwork: false`), `policy_cap_add` (nicht in `allowCapAdd`), `policy_device` (nicht in `allowDevices`), `policy_unreadable` (Policy fehlt oder ungültig, Vergleich entfällt). Keine davon lehnt ab; sie unterliegen F-2 wie alle Warnungen. Die Sperrliste (§7) ist keine Policy und gilt immer.

**Nicht bewertet:** Der Helper führt eine Liste harmloser und bewerteter Schlüssel je Ebene (`x-…` zählt als harmlos). Jeder andere erscheint sichtbar als `unreviewed_key` mit Pfad.

**Meldungen:** Zeilennummern bestimmt Dockpit selbst aus dem YAML (yaml.v3-Knoten zum Schlüsselpfad der obersten Datei; aus `include` ohne Zeile). Compose-Text steht zusätzlich in `composeOutput` (≤ 8 KiB, bereinigt, nur in der Antwort).

**Bestätigungen (`acknowledged`, C-3):** `check` liefert `needsAck`; ist es leer, ruft die Oberfläche `deploy` sofort auf.

| Wert | Wann |
|---|---|
| `warnings` | Warnungen, die nicht im letzten erfolgreichen Stand standen, neu oder mit geändertem Wert (Vergleich Code + Dienst + Wert). Beim ersten Bereitstellen sind alle neu; ohne Warnungen kein Dialog (F-2) |
| `takeover` | §10, zusätzlich `confirmName` (F-3) |
| `foreign_draft` | N-1, siehe unten |

**Eingabedateien** sind alle, die `config` liest (Hauptdatei, `include`, `extends`, `env_file`, `label_file`, die `.env` eines Includes, falls Compose sie liest) sowie `secrets`/`configs file:`. Der Worker liefert die Liste und je Datei den SHA-256, vor **und** nach `config`; eine Abweichung → `409 conflict`. Aufgelösten Pfad, UID, GID, Modus und ACL ermittelt der Helper selbst (SC-16). Die Liste stammt aus `config --no-env-resolution` (**zu testen** für 2.30.0; Ausweg: eigener YAML-Lauf über alle eingebundenen Dateien im Config-Worker). Ist sie nicht vollständig bestimmbar → Ablehnung.

**`foreign_draft` (N-1)** verlangt beides:

1. **Andere können schreiben:** eine Eingabedatei oder ein Ordner darüber (bis zum Home, außerhalb davon bis `/`; bei Symlinks Link- und Zielkette) gehört weder dem Handelnden noch root, oder ist für g oder o oder per ACL für andere schreibbar; oder ein vorhandener Container **irgendeines** Projekts (auch gestoppt) bindet eine Eingabedatei oder einen Ordner darüber beschreibbar ein (Engine-API, auch Volumes mit `device`); oder im eigenen Modell liegt `bind_contains_project` vor (Bind oder Volume mit `device`); oder der Handelnde ist nicht der Eigentümer (dieser ändert die Variablen).
2. **Die Eingaben haben sich geändert:** Menge, aufgelöster Pfad oder SHA-256 der Eingabedateien oder `varsRevision` weichen vom letzten erfolgreichen Bereitstellen ab, oder es gibt keines.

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
| unter `/tmp`, `/var/tmp`, `/root`, `/run/user`: geschrieben, aufgelöst **oder** als Zwischenziel eines Links | Ablehnung `bind_source_unverifiable` (Helper sieht eigene Ansicht) |

- **SC-12 Sperrliste:** Bind-Quelle, `driver_opts.device`, jeder absolute Pfad in `driver_opts.o` (insbesondere jeder Eintrag von `lowerdir`, `upperdir`, `workdir`) und `secrets`/`configs file:` werden abgelehnt, wenn sie gleich oder unter `/run/dockpit`, `/run/dockpit-compose`, `/var/lib/dockpit`, `/var/lib/dockpit-helper` liegen. **Alles unter `/proc/<Zahl|self|thread-self>` ist abgelehnt, einschließlich dieses Ordners selbst** (Magic-Links wie `/proc/1/root/…` umgehen jede Pfadprüfung). `/proc` selbst, seine nicht numerischen Einträge und `/sys/fs/cgroup` sind Warnung **hoch**. Übergeordnete Ordner (`/`, `/var`, `/run`, `/sys`) bleiben nach C-2 Warnung; der Text sagt, dass sie Dockpits Geheimnisse einschließen.
- **Auflösung:** durch den root-Helper, Komponente für Komponente, nur Metadaten (`Lstat`, `Readlink`), auch über Links in root-only-Ordnern und über `/var/run`. Bei noch fehlenden Quellen wird der vorhandene Teil aufgelöst und der Rest angehängt. Jeder andere Fehler (Schleife, toter Link, kein Zugriff) = Ablehnung `path_invalid`. Geprüft werden der geschriebene **und** der aufgelöste Pfad.
- **Bei jedem Schritt der Auflösung**, bevor einem Link gefolgt wird, gelten die `/proc`-Regel, die Sperrliste und `bind_source_unverifiable`, also auch für Zwischenlinks (z. B. `/dev/fd` → `/proc/self/fd`). procfs an anderer Stelle erkennt der Helper per `statfs`; dort gilt dieselbe Regel relativ zum Einhängepunkt. Ist nicht die procfs-Wurzel eingehängt (`mountinfo`), Ablehnung.
- **Volume-Optionen:** Bei `bind`, `rbind`, `none` und `overlay` müssen `device`, `lowerdir`, `upperdir` und `workdir` absolut sein, sonst Ablehnung `path_invalid`. NFS und CIFS bleiben unberührt. **B0 belegt** das Verhalten von dockerd, auch für den bei overlay üblichen Platzhalter `device: overlay`.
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

**Vorherigen Stand bereitstellen (E-6):** Knopf, wenn `lastOutcome` ∈ {`failed`, `cancelled`, `interrupted`} und `deployed.json` existiert. Ablauf `check {source:"deployed"}` → `deploy`, mit denselben Profilen, `--pull never`. Zeigt ein Image-Tag inzwischen auf eine andere ID als im Stand, setzt der Helper in diesem Lauf `image` auf die gespeicherte `sha256:…` (**zu testen**); fehlt das Image → `compose_previous_unavailable`. Neu hinzugekommene Dienste bleiben als Orphan laufen und werden genannt. Nicht zurückgesetzt: Daten in Volumes und Binds, Inhalte von Secret- und Config-Dateien.

**Images aktualisieren** (ersetzt `KindStackUpdate`, F-5): `check {source:"deployed", pull:"always"}` → `deploy`. Grundlage ist der bereitgestellte Stand, nie die Datei. Die Oberfläche sagt dabei, dass seither geänderte Variablen und Dateiänderungen **nicht** wirken. **Entfällt:** Auswahl je Image, Bindung an den geprüften Registry-Digest, `imageChanges` und `shared_tag` in der Vorschau, automatischer Rollback, `keepBackup`. Die Registry-Liste der Policy sperrt nicht mehr, sie warnt nur (F-1). Die Update-Anzeige (`GET /api/docker/updates`) bleibt. Der Stand enthält alte Image-IDs für den Rückweg, solange niemand die Images löscht.

**Profile:** Auswahl wird mit dem Stand gespeichert und bei `config`, `up`, Rückweg und Aktualisieren identisch übergeben (PL §4). Laufende Dienste nicht gewählter Profile bleiben und erscheinen als Orphan.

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

- **Stoppen/Starten:** Engine-API, **nur eigene Container** (SC-19); fremde mit gleichem Projektlabel werden genannt, nicht angefasst. Abhängige zuerst bzw. zuletzt (Label `com.docker.compose.depends_on`; zu testen). Ein Klick, Audit. Start prüft vorher Mounts und Volume-Optionen gegen die Sperrliste.
- **Entfernen (alle erhöhten Admins):** Logik aus stack-remove (Vorschau, Klassen, Journal, Teilfehler), ohne `compose down`. Nur eigene Container (SC-19), statt `io.dockpit.stack`. Netzwerke des Projekts nur, wenn kein fremder Container dran hängt; externe Netze und Volumes nie. Volumes nur mit Häkchen und nur, wenn sie im gespeicherten Stand stehen oder an eigenen Containern hängen; **nie** Volumes mit fremdem Projektlabel oder an fremden Containern. **Namen eintippen**. Danach löscht nur ein Entfernen durch den Eigentümer `deployed.*`; entfernt ein anderer Admin, bleiben sie erhalten. Datei und Ordner im Home bleiben immer.
- **Registrierung löschen (N-2):** nur der Eigentümer (UID und Name). Gibt es das Konto `ownerName` nicht mehr oder hat es eine andere UID, jeder erhöhte Admin. „Gibt es nicht mehr“ gilt nur bei der eindeutigen Antwort „unbekannter Benutzer“; ein Fehler der Namensauflösung (NSS, LDAP) führt zur Ablehnung. Immer nur ohne eigene Container und Netzwerke; löscht `vars.json` und Stand, **Namen eintippen**, Audit (bei der Ausnahme mit altem Eigentümer und Grund).
- Einzelne Stack-Container bleiben in Bearbeiten und Entfernen gesperrt (`compose_managed`), mit Verweis auf den Stack.

## 12. Audit

`compose_<op>` in `dockpitd`, `helper_compose_<op>` im Helper; auch `denied` und Recovery. Felder: Zeit, Akteur, Request-ID, Stack, Job, Ordner, Dateirevision, `source`, Modell-Hash (SHA-256), Profile, `pull`, `forceRecreate`, Warnungscodes mit Dienst, bestätigte Kategorien (`warnings`, `takeover`, `foreign_draft`; nie die Warnwerte), `draftAuthor`, Übernahme (Container-IDs, alter Ordner), Images (Dienst, SHA-256 der Referenz, `imageId`; nach erfolgreichem Pull zusätzlich `RepoTags`/`RepoDigests` zur `imageId` aus der Engine, ohne Image nur der Hash), angelegte Ordner/Netze/Volumes, Ergebnis, Dauer. `vars.*`: nur Variablennamen; `reveal`: Name, Ergebnis. `deploy_start` synchron **vor** dem ersten Schreibzugriff; scheitert es, gibt es kein `up`. `vars.reveal` wird **vor** der Antwort auditiert; scheitert das, wird kein Wert geliefert. **Nie** Werte, YAML, Modell, Compose-Ausgabe, Nonce.

## 13. Unit und Paket

**Abhängigkeiten (F-6; ersetzt „Compose wird Paket-Abhängigkeit“ aus dem Plan):**

| | `.deb` heute | `.deb` neu |
|---|---|---|
| Compose | `Depends: docker-compose \| docker-compose-v2 \| docker-compose-plugin` | **aus `Depends` entfernt**; `Recommends: docker-compose-plugin (>= 2.30.0)` |
| D-Bus | `Recommends: default-dbus-system-bus \| dbus-system-bus` | unverändert `Recommends`; fehlt er, `dbus_missing` |
| Docker | `Depends: docker.io \| docker-ce` | unverändert |

- `apt install` installiert Empfehlungen standardmäßig mit und übergeht eine unerfüllbare (kein Docker-Repository): Dockpit installiert sich, Stacks bleiben aus. Mit `dpkg -i` oder `--no-install-recommends` ebenso. Maßgeblich ist allein die Prüfung im Helper, nicht der Paketstand; kein Hinweis im `postinst` (die Reihenfolge der Konfiguration ist für Empfehlungen nicht zugesichert).
- **Zu testen (SC-V-9):** Debians `docker-compose` belegt denselben Pfad wie das Plugin. Ist es installiert und das Docker-Repository eingerichtet, darf die Empfehlung die Installation nicht an einem Dateikonflikt scheitern lassen. `INSTALL.md`: `docker-compose` vorher entfernen; bei bestehenden Installationen nach dem Upgrade nachsehen, ob die Stacks aktiv sind.
- **RPM** (nur `feature/rpm-test`, experimentell, nicht auf `main`): heute `Recommends: (docker-compose or docker-compose-plugin)`, künftig mit Version: `Recommends: (docker-compose-plugin >= 2.30.0 or docker-compose >= 2.30.0)`, dazu `Recommends: dbus` (bisher kein D-Bus-Eintrag). DNF übergeht unerfüllbare Empfehlungen; auch dort entscheidet der Helper am festen Pfad. Versionsschema der Docker-RPMs, Fedoras eigenes `docker-compose` und transiente Units unter SELinux sind ungeprüft; die Änderung zieht auf dem RPM-Branch nach.
- Changelog und `INSTALL.md` nennen Mindestversion, Quelle und das Verhalten ohne Compose.
- **Helper-Unit:** `RuntimeDirectory=dockpit dockpit-compose` mit Kommentar; Capabilities und übrige Härtung unverändert. Neue Lockerungen als Kommentar: `dockpit-stackfile` (samt `SystemCallFilter=fchown`), `dockpit-stackconfig`, `dockpit-compose-up` (samt `SupplementaryGroups=docker`, falls B0 `DynamicUser` trägt); keine wird von der Helper-Sandbox begrenzt. `systemd-analyze security` für `dockpit-helper.service` und, während eines Laufs, für die drei Units notieren.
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
| B0 | Spike auf der VM: alle „zu testen“ aus §4–§11, `up` in der Transient-Unit (`DynamicUser` und root) und zum Vergleich in der Helper-Sandbox; `strace` der `up`-Unit (SC-17); `config` ohne Socket-Familie; Maskierung von `$` durch `config` in Bind- und Secret-Pfaden. `device`-Regel bei `bind`/`none`/`overlay` (§7). Ergebnisse als Nachtrag hier | SC-V-1 |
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
| SC-T-5 | Golden-Tests aller argv und Umgebungen; nie die Flags aus SC-8; `SystemCallFilter=fchown` steht **nur** bei der Datei-Unit |
| SC-T-6 | Ablehnungen und Warnliste je Schlüssel; jede Policy-Warnung, nie Ablehnung, ungültige Policy `policy_unreadable`; unbekannter Schlüssel sichtbar; SC-11 |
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
| SC-T-18 | Compose fehlt, unsicher, 2.29.9, 2.30.0, unlesbare Version, D-Bus fehlt: `availability`, `503` je Route, `list` und Einzelcontainer gehen; Nachinstallation ohne Neustart erkannt |
| SC-T-19 | R-1: `seccomp=/pfad`, `seccomp:/pfad`, relativ, `builtin` unter 2.33.0 abgelehnt (beide Quellen); `unconfined`, `builtin` ab 2.33.0 erlaubt |
| SC-T-20 | R-2: Symlinkziel mit `${X:-..}` abgelehnt; eingesetzte Strings `$$`; Sperrliste auf dem fertigen, entmaskierten Modell |
| SC-T-21 | R-3, A-1: `/proc/1`, `/proc/1/root/…`, `/proc/self`, `/proc/thread-self` abgelehnt; `/proc`, `/proc/meminfo`, `/sys/fs/cgroup` Warnung hoch; Zwischenlink und `/dev/fd`; procfs an anderer Stelle; relatives `device`/`lowerdir` abgelehnt, NFS/CIFS frei; `volume.subpath`; aufgelöst oder als Zwischenziel unter `/root`, `/run/user`, `/tmp`; Link in root-only-Ordner; `lowerdir=` mit mehreren Pfaden; vorhandenes Volume mit gesperrten Optionen (auch `start`); nicht auflösbar |
| SC-T-22 | R-4, N-1: fremd beschreibbare Include-/env-Datei oder Elternordner: Dialog nur bei Änderung; private Datei geändert: kein Dialog; Symlinkziel gewechselt: Dialog; aufgelöster Pfad in der Liste; A-2: Container eines fremden Projekts (auch über Volume mit `device`) bindet Eingabeordner rw ein; A-3: Rechte und ACL aus dem Helper, gefälschte Worker-Angaben wirkungslos; A-9: bei `deployed` geänderte fremd beschreibbare Secret-Datei |
| SC-T-23 | R-5, N-2: gleiche UID mit anderem Namen, gewechselter Dateieigentümer (`compose_owner_changed`, immer Dialog), Home außerhalb `/home`; `unregister` durch Nicht-Eigentümer `403`, bei fehlendem Konto erlaubt; A-5: Fehler der Namensauflösung = Ablehnung; A-6: Entfernen durch Nicht-Eigentümer behält `deployed.*` |
| SC-T-24 | R-7 bis R-10: Golden-argv mit `@aio`, leerem `RestrictAddressFamilies=`, abweichenden Sockets, ohne Pfade in der argv; feste `cmd.Env`; Ordner mit `$` abgelehnt; übergroße oder unbekannte Worker-Ausgabe |
| SC-T-25 | R-11: fremdes `working_dir` bei `stop`/`start`/`remove` unberührt; neuer fremder Container nach Bestätigung; Übernahme bei `deployed`; fremdes Volume nicht löschbar (A-7: fremdes Projektlabel oder an fremdem Container); `com.docker.compose.*` abgelehnt |
| SC-T-26 | R-12: `./:/data` rw meldet `bind_contains_project` und löst bei geänderten Eingaben den Dialog aus; `ro` nicht |
| SC-T-27 | R-13: geänderter Warnwert zwischen `check` und `deploy` → `409`; je Warncode ein Wertfall |
| SC-T-28 | R-14 bis R-19: Prüfungen bei `deployed`; `configs: environment:` und Zeileninjektion; neue Warnungen aus R-16; `fchown`/`g-w`/FIFO; keine Werte oder Referenzen in `project.json`/Audit; `deploy_start`-Fehler, `busy` während Job |

VM (Debian 13 Test-VM mit docker-ce; Debian 12 als Wegwerf-VM vor dem Release):

| ID | Nachweis |
|---|---|
| SC-V-1 | B0; dazu `PrivateNetwork=yes` mit `include` aus Git/OCI: kein Verbindungsaufbau; `strace -f` der `up`-Unit mit 2.30.0 und aktueller Version: kein Öffnen vom Modell benannter Dateien; je Unit ein `socket()`-Versuch (nur `up` darf `AF_UNIX`) |
| SC-V-2 | Admin A/B mit Home `0700` und Gruppenordner `0775`; Symlink-Tausch während `save` |
| SC-V-3 | Stack `network` mit und ohne `migration`; `env_file: /etc/shadow` scheitert; `.env` mit `COMPOSE_REMOVE_ORPHANS=1` wirkungslos; `label_file`-Ergänzung nach `check` landet nicht im Container |
| SC-V-4 | Bereitstellen, danach `docker compose up` in der Konsole im selben Ordner: welche Dienste werden neu erstellt |
| SC-V-5 | fehlender Bind-Ordner gehört dem Admin, kein root-Ordner; Abbruch und Helper-Neustart während Pull |
| SC-V-6 | Portkonflikt v1→v2, danach vorheriger Stand |
| SC-V-7 | Übernahme eines Wegwerf-Portainer-Projekts; macvlan `lan-net` anlegen. `network` erst nach Datenumzug |
| SC-V-8 | Entfernen mit und ohne Volumes |
| SC-V-9 | `.deb` Installation/Upgrade/Purge auf Debian 12 und 13: ohne Docker-Repository installierbar, Stacks aus mit Meldung; mit Repository zieht `apt` das Plugin; mit installiertem Debian-`docker-compose` (Dateikonflikt); `--no-install-recommends`; ohne D-Bus; `lintian`, `systemd-analyze security` |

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
| `dockpit-compose-up` | `DynamicUser` + Gruppe `docker` (B0), sonst root ohne Capabilities; Docker-Socket = root | Modell mit beliebigen Containeroptionen (C-4) | festes Programm und argv, feste Umgebung, keine Homes, kein Netz, kein D-Bus, SC-17, Modellprüfung, Bestätigung, Audit |
| Versionsprüfung (§5.0) | Kindprozess des Helpers, root | Plugin-Binary wird ausgeführt | fester Pfad, nur root-eigen, feste argv, leere Umgebung, 5 s |
| `vars.reveal` | Helper | Geheimnis an den Browser | Verwaltungszugriff, ein Wert, Rate, Audit |
| `network.create` (macvlan) | Docker-Socket | Netz im LAN | nur im Modell verlangte Namen, geprüfte Parameter |

**Restrisiken:** Pfad-Zeitfenster (§7). Während `check` kann ein Prozess unter derselben UID die Variablendatei des Workers lesen. `deployed.json` hält Geheimnisse im Klartext (root, `0600`). Compose-Ausgabe kann Werte zeigen. Übergeordnete Binds erreichen Dockpits Dateien. Die Sperrliste gilt zum Zeitpunkt der Prüfung (siehe Restfenster §7).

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

## Quellen

systemd.exec(5); `src/core/dbus-execute.c` (v252, v257: leere Allow-Liste) und `src/shared/seccomp-util.c` (`@privileged` enthält `@chown`); `docker/compose` `pkg/compose/create.go` (`parseSecurityOpts`: v2.30.0 bis v2.32.4 ohne `builtin`-Ausnahme, ab v2.33.0 mit); `docker/compose` `docs/reference/compose.md`, `compose_up.md`, `pkg/compose/reconcile.go` (Rückfrage bei abweichendem Volume) und `docker/docs` (`--wait`), context7, 2026-12-22; RPM `Recommends` (`rpm-software-management/rpm`, `docs/manual/tags.md`) und `packaging/rpm/dockpit.spec` auf `feature/rpm-test`; sonst PL.
