# Spezifikation: Stacks mit Secrets-Ordner, Projektordner, Bind-Ordnern und externen Netzwerken

Status: **In Umsetzung (Entwurf Lars, 2026-12-20).** E-1 bis E-6 vom Nutzer wie empfohlen entschieden (2026-12-20). Review Elena (2026-12-20) eingearbeitet (H-1 bis H-4, M-1 bis M-6, Niedrig); H-1 bis H-4 in der Nachprüfung erledigt (Auflagen am Ende). **Stand:** P1 umgesetzt und gemergt (PR #75), P2 Backend (PR #77) und P3 Backend (PR #78) umgesetzt und gemergt; P3 Oberfläche und P4 offen. Umsetzung: Gregor (Go), Kilian (Angular), Jelena (Texte), Isabel (Gestaltung), Lukas (Doku), Lars (Paketierung).

Bezug: [stack-apply.md](stack-apply.md) (§4, §7.5.1, §10, §11), [stack-folders.md](stack-folders.md) (Freigaben, transiente Unit), [container-edit.md](container-edit.md) §5.2 (Bind-Policy), `linux-standards` §1, §4, §9, `security-standards` §14.

Anforderungen tragen die Kennung **EF-n**, Testfälle **EF-T-n**.

## 1. Ziel

Nutzerwunsch (2026-12-20): „Ich möchte, dass es einfach ist: dass sich Dockpit von da die Secrets holt, wenn ich den Ordner freigebe. Und auch, dass Volume-Ordner oder was ich benötige automatisch angelegt werden.“

Ausgangsfall: neuer Stack ohne Container, im Editor angelegt.

| Bestandteil | Beispiel | Heute | Danach |
|---|---|---|---|
| `env_file` (Langform, `format: raw`) | `../secrets/x.env` | `key_unsupported`, Freigabe wirkt nur beim Import | wird aus der Freigabe gelesen (§3) |
| relativer Bind | `../../volumes/webapps/…` | `bind_relative` | wird am Projektordner aufgelöst (§4) |
| fehlender Bind-Ordner (`create_host_path: false`) | dito | `bind_source_missing` | nach Vorschau angelegt (§5, §6) |
| fehlendes externes Netzwerk | `proxy-net` | `network_external_missing` | nach Vorschau angelegt (§7) |

Ablauf für den Nutzer: Secrets-Ordner einmal freigeben, YAML einfügen, Projektordner bestätigen, **Vorschau**, Stack-Namen eintippen, **Bereitstellen**.

**Projekt-Volumes** (`volumes:` mit benannten Volumes) legt Apply schon heute an. Neu sind nur die Ordner für Binds.

**Nicht im Umfang:** Interpolation und `.env`; String-Form und Dotenv-Format von `env_file`; externe Volumes; Ordner außerhalb des eigenen Homes; Anlegen von Dateien; private Registries (Dockpit sendet keine Registry-Anmeldung, private Images lädt der Admin vorher auf der Konsole); Änderungen am Import laufender Projekte.

## 2. Grundsätze

- **EF-1** Keine neue Operation für beliebige Pfade. Alle Ziele ergeben sich aus dem gespeicherten Entwurf und werden im Helper geprüft.
- **EF-2** Jede Änderung am Host steht vorher in der Vorschau, ist an die Nonce gebunden, wird mit dem Stack-Namen bestätigt und im Audit festgehalten.
- **EF-3** Akteur ist ausschließlich der Admin der Erhöhung.
- **EF-4** `validate`, `preview` und `save` ändern nichts am Host.
- **EF-5** Die Engine-Aufrufe behalten `create_host_path=false`. Ordner legt nur Dockpit nach Bestätigung an, nie Docker.

## 3. (a) `env_file` aus freigegebenen Ordnern

### 3.1 Verweis statt Kopie

| Variante | Klartext liegt | Folge |
|---|---|---|
| Werte beim Speichern in den Entwurf schreiben | Env-Datei, `compose.yaml`, `deployed.yaml`, Container | jeder Admin mit Verwaltungszugriff liest sie über `get`; umgeht die Admin-Bindung der Freigabe (N-5); Änderungen der Datei wirken nicht |
| **Verweis behalten, bei Vorschau und Bereitstellen lesen (empfohlen)** | Env-Datei, Container | Entwurf bleibt wie geschrieben; geänderte Datei wirkt beim nächsten Bereitstellen |

- **EF-6** Der Entwurf bleibt byte-gleich. Werte stehen nie in `compose.yaml`, `deployed.yaml`, `stack.json`, Journal, Audit, Log, Befund oder API-Antwort. Sie leben nur im Arbeitsspeicher eines Aufrufs bzw. des Apply-Jobs. Das gilt für **im Editor gespeicherte** Entwürfe. Importierte Entwürfe enthalten die beim Import aufgelösten Werte weiterhin (`stack_import.go`), `get` zeigt sie jedem Admin mit Verwaltungszugriff.
- **EF-6a** In Vorschau und Update-Vorschau leert der Helper `old` und `new` jeder `env.*`-Änderung und Anpassung von Diensten mit `env_file` (alle Env-Pfade des Dienstes, nicht nur die aus der Datei). Name, `sensitive` und die Art (neu, geändert, entfernt) bleiben; dafür bekommt `Change` ein eigenes Feld `kind`, weil zwei leere Werte die Art nicht mehr zeigen. Der Plan-Digest rechnet weiter mit den echten Werten. Variablennamen erscheinen in `changes` und in den Audit-Pfaden, Werte nie.
- **Sichtbar bleiben** die Werte in der Konfiguration des Containers: für root, die Gruppe `docker` und Admins mit Verwaltungszugriff (Inspect, Bearbeiten-Ansicht). Das ist bei `docker compose` ebenso. Die Oberfläche sagt das.
- Der `config-hash` enthält die Werte. Eine geänderte Datei ergibt in der Vorschau `replace`. Liste und Status lesen keine Dateien und zeigen die Änderung nicht an.

### 3.2 Wer liest was

- **EF-7** Gelesen wird **nur** unter einer wirksamen Oberflächen-Freigabe des handelnden Admins oder unter einer `secretRoots`-Wurzel der Policy. Der Projektordner (§4) ist **keine** Lesewurzel. Sonst könnte ein selbst eingetragener Projektordner den root-Helper beliebige Dateien lesen lassen. Dafür braucht der Leser eine Variante ohne den Projektordner-Zweig von `hostEnvGuard.resolve`; der Import nach §7.5.1 bleibt unverändert.
- Pfad: relativ zum Projektordner oder absolut und sauber (SF-20 gilt damit auch hier). Ein relativer Pfad ohne Projektordner ergibt `required_missing`.
- Alle Prüfungen aus stack-folders (Kette, Eigentümer, Modus, ACL, `Nlink == 1`, Größen) und die Grenzen aus §7.5.1 (32 Dateien, 64 KiB je Datei, 256 KiB, 5 s) gelten unverändert. `environment` überschreibt `env_file`; höchstens 256 Einträge je Dienst.
- `required: false` und Datei fehlt: übersprungen. Fehlende Freigabe ist kein „fehlt“, sondern `env_file_outside_project`.
- Gleiches Konto, gleiche Freigabe: Stellt ein anderer Admin den Stack bereit, braucht er eine eigene. Sonst Befund, kein Lesen.
- **EF-7a** Entwürfe gehören allen Admins, gelesen wird mit der Freigabe des Handelnden. Deshalb zeigt die Vorschau je Env-Datei den **absoluten Pfad** und die empfangenden Dienste mit Image. Wurde der Entwurf oder der Projektordner zuletzt von einem anderen Admin gespeichert (`draftSavedBy`) und liest die Vorschau Freigaben des Akteurs oder legt sie Ordner in seinem Home an, trägt sie die Warnung `draft_foreign_author` mit Name und Zeitpunkt. Die Oberfläche verlangt dafür eine eigene Bestätigung; das Audit hält `draft_saved_by` fest. `draftSavedBy` gehört in den Plan-Digest. Eine reine Änderung des Projektordners setzt `draftSavedBy` ebenfalls.
- **EF-7b** (`secretRoots`) Über den Editor (Prüfen, Vorschau, Bereitstellen, Update) gilt eine `secretRoots`-Wurzel, deren Kette einem `secretRootOwners`-Benutzer gehört, **nur für diesen Benutzer** (`secretChain` liefert den Eigentümer; er muss der Akteur sein). Wurzeln, die durchgehend root gehören, gelten für alle Admins; `INSTALL.md` und der Policy-Kommentar sagen das. Der Import bleibt unverändert.

### 3.3 Wege

| Weg | Liest Dateien |
|---|---|
| `save`, `get`, `discard`, `list`, `status`, Entfernen | nein; Modus *strukturell* (EF-6b) |
| `validate`, `preview` | ja |
| `apply` (synchroner Prüfschritt) | ja, neu; Plan-Digest weicht ab → `409`, neue Vorschau. Der Job nutzt nur diesen Plan und liest nicht erneut |
| Stack-Update (Images) | ja, für `deployed.yaml` mit `deployedProjectDirectory`; abweichende Werte → `stack_out_of_sync` (bestehend) |
| Recovery, Rollback | nein (alte Container werden per ID wiederhergestellt; sie parsen keine Definition) |

- **EF-6b** `save`, `get`, `list`, `status`, Verwerfen und Entfernen parsen im Modus **strukturell**: `env_file` und relative Bind-Quellen sind gültig, die externen Netzwerke und Volumes werden vollständig geliefert. Eine so erzeugte Definition ist als `unresolved` markiert; `checkStack` lehnt sie ab (fail closed), damit nie ohne die Env-Werte bereitgestellt wird. Sonst verlöre „Stack entfernen“ eines anderen Stacks die `external`-Verweise und löschte dessen Volume.

Umsetzungshinweise für Gregor: `StackParser` (`stack_definition.go`) kennt heute weder Akteur noch Projektordner; er bekommt einen Kontext (`Akteur`, `Projektordner`, `Leser` oder `nil`) an allen Aufrufstellen (`stack_preview`, `stack_executor`, `stack_update`) und führt die Werte in die Definition zusammen, ohne YAML neu zu schreiben. **Der Projektordner wird beim Prüfschritt einmal gelesen, in Plan-Digest und Journal aufgenommen und nur von dort committet.** Env-Dateien werden nie unter `stacks.mu` gelesen (sonst blockiert ein hängendes Dateisystem alle Stack-Operationen). Dateilesen belegt keinen der zwei Parse-Plätze (ST-26). Ein belegter Lese-Platz ergibt `429`, nicht wie heute `invalid_value`.

**Vorschau:** neues Feld `envFiles[]` (`service`, `image`, absoluter `path`, `source`), nie Inhalte (EF-7a).

**Audit** (`validate`, `preview`, `apply`, Update): `env_files_secret`, `env_files_ui`, `env_folder_ids`, `env_files_rejected` und `release_inactive` (heute nur beim Import); `preview` und `apply` zusätzlich `projectDirectory`. Keine Dateinamen aus Oberflächen-Freigaben (A-1).

## 4. (b) Projektordner ohne Container

Ohne Container gibt es kein Label `working_dir`. Die Compose-Datei selbst liest der Helper weiterhin nie vom Host.

- **EF-8** Der Stack bekommt das Feld **Projektordner** (absoluter Pfad). `save` nimmt es optional an, `stack.json` speichert `projectDirectory`, der Commit von Apply zusätzlich `deployedProjectDirectory`.
- **EF-9** Regeln (bei jedem Laden aus `stack.json` erneut geprüft; `validate` nimmt das Feld mit derselben Prüfung an; `save` auditiert alt und neu, weil sich die YAML-Revision dabei nicht ändert): absolut und sauber, gültige Zeichen, nicht in der Denylist, unter `/home/<benutzer>/` (mindestens ein Segment darunter, keine Punkt-Segmente) oder unter einer `bindRoots`-Wurzel. Er wird **nie geöffnet**; er dient nur der Pfadrechnung.
- Die Oberfläche schlägt ihn vor: Elternordner der Freigabe plus Stack-Name (Freigabe `/home/saez/compose/secrets`, Stack `webapps` → `/home/saez/compose/webapps`). Gespeichert wird nur, was sichtbar im Feld steht.
- Relative Bind-Quellen werden `path.Join(Projektordner, source)` und danach unverändert nach der Bind-Policy geprüft. `~` bleibt `bind_relative`.
- Die Vorschau zeigt die **aufgelösten absoluten Pfade**. Im Ausgangsfall führt `../../volumes/webapps` nach `/home/saez/volumes/webapps`, nicht unter `compose/`.
- Die Labels `working_dir` der erzeugten Container bleiben unverändert (ST-15).
- **Downgrade:** Eine ältere Version lehnt die unbekannten Felder ab und zeigt solche Stacks als `broken`. Changelog und `INSTALL.md` nennen das.

## 5. (c) Fehlende Bind-Ordner anlegen (als Admin)

### 5.1 Was angelegt wird

Ein fehlendes Ziel (`bind_source_missing`) wird nur dann zum Planpunkt `foldersCreated` statt zum Befund, wenn **alles** gilt:

- **EF-10** Mount vom Typ `bind`, **nicht** `read_only`, nicht das Gerät eines Volumes.
- **EF-11** Ziel unter dem Home des handelnden Admins, ohne Punkt-Segmente, ohne Überschneidung mit einer Freigabe oder `secretRoots`-Wurzel (in einen Secrets-Ordner legt kein Container Dateien).
- `/home/<admin>/bin` und alles darunter wird weder angelegt noch übergeben (Debians `~/.profile` nimmt es in den `PATH`; ein Container könnte dort ein falsches `sudo` ablegen).
- Der letzte Name enthält keinen Punkt (sonst vermutlich eine Datei wie `nginx.conf`).
- Alle vorhandenen Vorfahren bestehen die Vertrauensregel der Bind-Prüfung (Admin oder root, nicht für g/o schreibbar, kein Symlink, kein ACL-Schreibrecht, keine Mountgrenze unterhalb des Homes); der nächste vorhandene trägt weder setgid noch Default-ACL.
- Die lexikalische Bind-Policy (Denylist, `bindRoots`) besteht für den vollen Zielpfad.
- Höchstens 64 neue Ordner je Lauf.

Sonst bleibt der Befund, mit Befehl zum Kopieren nach stack-folders §6.1, wo einer sicher möglich ist.

Zwischenordner erhalten `0700`, der Zielordner `0700` (mit Besitzerwechsel nach §6: `0750`). Vorhandene Ordner werden nie geändert.

### 5.2 Ausführung

Wie stack-folders §7: transiente Unit mit `User=<admin>`, gleiche Eigenschaften und gleiches Protokoll wie dort §7.2, fester Name `dockpit-stackdir.service`, Programm `/usr/bin/dockpit-helper stackdir-worker`, Plan über stdin. Der Worker öffnet ab dem Home mit `openat2` (`RESOLVE_BENEATH|NO_SYMLINKS|NO_XDEV|NO_MAGICLINKS`), vergleicht `dev`/`ino`/Modus des nächsten Vorfahren mit dem Plan, legt mit `mkdirat` an („existiert schon“ ist eine Abweichung) und setzt den Modus mit `fchmod` auf dem Deskriptor. Die Helper-Unit bleibt unverändert.

- Protokoll wie stack-folders §7 **einschließlich des Inaktiv-Nachweises nach §7.6** (`secretfolder/unit.go`, `settle`): ohne Nachweis weder Rollback noch nächster Schritt.
- Die Recovery prüft Konto und UID des Journal-Benutzers neu, bevor sie die Unit als dieser startet.
- Die Laufzeit beider Units geht in `stackBudget` ein.
- Jeder neu angelegte Zwischenordner wird vor dem nächsten `mkdirat` per `openat2` neu geöffnet und auf den Eigentümer geprüft.

**Ablauf im Job** (vor jedem Stopp eines alten Containers): Plan ins Journal (neue Journalversion, ab 7; 1 bis 6 sind belegt) → Ordner anlegen → Identitäten ins Journal → Besitzer (§6) → **volle** Bind-Prüfung durch den Helper → weiter wie bisher.

**Rollback und Recovery:** `rmdir` durch denselben Worker, tiefste zuerst, nur im Journal genannte Ordner mit gleicher `dev`/`ino`, nur wenn leer. Kein rekursives Löschen. Sonst bleibt der Ordner, Hinweis `folder_kept`. Nach dem Commit bleiben Ordner; „Stack entfernen“ löscht sie nie.

**Voraussetzungen:** systemd und System-D-Bus wie stack-folders §5 (dnf/pacman: gleiche Aufrufe, ungeprüft). Debian 12 (systemd 252) ist ungeprüft. Fehlt etwas, bleibt `bind_source_missing` mit Befehlen.

**Vorschau:** je Ordner absoluter Pfad, Besitzer, Modus, Dienste. **Nonce:** der Plan-Digest enthält diese Liste samt Identität des nächsten Vorfahren. **Audit:** angelegte Pfade, Besitzer, Modus, Ergebnis, Rückbau.

## 6. (c) Besitzer für den Container-Benutzer

Ein Dienst mit `user: "99:100"` kann in einen Ordner des Admins (`0700`) nicht schreiben.

| Weg | root | Bewertung |
|---|---|---|
| Befehl zum Kopieren (`sudo chown -h 99:100 -- '<Pfad>'`) | der Nutzer | sicher, aber nicht automatisch |
| `0777` | nein | **abgelehnt** |
| ACL für UID 99 | nein | Admin bleibt Besitzer; hängt am Dateisystem, Images mit Besitzerprüfung scheitern. **Nicht empfohlen** |
| `chgrp` auf GID 100 | nein | nur wenn der Admin Mitglied ist, braucht setgid. **Nicht empfohlen** |
| **`chown` nur auf eben angelegte, leere Ordner (empfohlen)** | ja, eng begrenzt | automatisch, Bestand unberührt |

Ohne diesen Schritt (Phase P4) zeigt die Vorschau die Warnung `bind_owner_manual` mit Befehl.

- **EF-12** Ziel-UID/GID: aus `user:` des Dienstes, sonst aus `User` der Image-Konfiguration, **nur numerisch** und streng nach `^[1-9][0-9]*$`. Namen → keine Änderung, Warnung. Ohne GID bleibt die Gruppe. `PUID`/`PGID` werden nicht ausgewertet.
- **EF-13** Verboten: UID 0; UID eines anderen Anmeldekontos (ab `UID_MIN`) oder des Dockpit-Dienstbenutzers; GID 0 und die GIDs von `sudo`, `wheel`, `docker`, `adm`, `shadow`, `disk`, der Dockpit- und `--elevate-groups`-Gruppen; GIDs ab `GID_MIN`, die Primärgruppe eines anderen Anmeldekontos sind; UID und GID `65534`, `65535` und `4294967295` (bei `chown` „unverändert“). Host-Systemkonten (UID 1 bis `UID_MIN`−1, etwa `www-data`) bleiben erlaubt, mit sichtbarer Warnung; gehört die UID/GID einem Host-Konto oder einer Gruppe, nennt die Vorschau den Namen (GID 100 ist auf Debian `users`). `bind_owner_manual` gibt für gesperrte IDs **keinen** `sudo chown`-Befehl aus.
- **EF-14** Kein Besitzerwechsel, wenn unter dem Ordner eine weitere Bind-Quelle des Stacks liegt (die Bind-Prüfung verlangt Admin oder root als Besitzer der Vorfahren), wenn ein Dienst oder vorhandener Container einen Ordner **darüber** beschreibbar einbindet (er könnte einen Elternordner durch einen Symlink ersetzen, bevor der Befehl läuft; `chown -h` schützt nur die letzte Komponente) oder wenn Dienste mit verschiedenen Benutzern denselben Ordner nutzen.
- **EF-15** Nur Ordner, die dieser Job angelegt hat. Nie vorhandene, nie rekursiv.

**Ausführung:** zweite transiente Unit `dockpit-stackown.service`, `/usr/bin/dockpit-helper stackdir-owner`, Plan über stdin (höchstens 64 Objekte: Name, `dev`, `ino`, UID, GID).

```sh
/usr/bin/systemd-run --no-ask-password --unit=dockpit-stackown --quiet --wait --collect --pipe \
  -p NoNewPrivileges=yes \
  -p "CapabilityBoundingSet=CAP_CHOWN CAP_DAC_READ_SEARCH" \
  -p ProtectSystem=strict \
  -p ProtectHome=tmpfs \
  -p BindPaths=/home/<admin> \
  -p PrivateTmp=yes -p PrivateDevices=yes -p PrivateNetwork=yes \
  -p RestrictAddressFamilies= \
  -p InaccessiblePaths=-/run/docker.sock \
  -p InaccessiblePaths=-/run/dockpit \
  -p ProtectProc=invisible \
  -p ProtectKernelTunables=yes -p ProtectKernelModules=yes -p ProtectKernelLogs=yes \
  -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes \
  -p RestrictNamespaces=yes -p RestrictRealtime=yes \
  -p LockPersonality=yes -p MemoryDenyWriteExecute=yes \
  -p SystemCallArchitectures=native \
  -p SystemCallFilter=@system-service \
  -p "SystemCallFilter=~@privileged @resources @aio" \
  -p SystemCallFilter=@chown \
  -p SystemCallFilter=~open_by_handle_at \
  -p SystemCallErrorNumber=EPERM \
  -p UMask=0077 -p TasksMax=32 -p MemoryMax=128M \
  -p RuntimeMaxSec=10 -p TimeoutStopSec=3 \
  -- /usr/bin/dockpit-helper stackdir-owner
```

Ein **Golden-Test** hält diese argv vollständig fest; abweichende Socket-Pfade werden wie in stack-folders §7.2 zusätzlich gesperrt, leere Umgebung und Ausgabegrenzen wie dort. Ohne `RestrictSUIDSGID=` (wegen `openat2`). `@chown` steht nach dem Ausschluss von `@privileged`, weil diese Gruppe ihn enthält. `open_by_handle_at` ist zusätzlich gesperrt, weil `CAP_DAC_READ_SEARCH` den Aufruf sonst ermöglicht. **Auf der VM zu belegen:** `fchown` geht, `open_by_handle_at` scheitert.

**Der root-Worker vertraut dem Plan nicht:** Er lehnt UID/GID 0 und die Sperrliste aus EF-13 selbst ab und prüft den Admin-Namen wie `folder-worker` (nie root). **Die Recovery wiederholt nie ein `chown`.**

Je Objekt: mit `openat2` (wie §5.2) öffnen, `fstat`: Verzeichnis, gleiche `dev`/`ino`, Besitzer = Admin, Modus genau `0750`, leer. Erst wenn **alle** passen, `fchown` auf dem Deskriptor. Danach prüft der Helper jedes Objekt selbst.

**Restrisiko:** Die Unit läuft als root. Die Grenze sind EF-12 bis EF-15 und die Prüfung je Deskriptor: Verschiebt ein Prozess des Admins einen Ordner, ändert sich trotzdem nur der selbst angelegte, leere Inode. Der Admin kann danach in diesen Ordner nicht mehr schreiben; Container-Dateien liest er nur mit `sudo`.

## 7. (d) Fehlende externe Netzwerke

- **EF-16** Fehlt ein `external`-Netzwerk, wird es zum Planpunkt `networksCreated` mit `external: true`. Docker-Aufruf: Name wie im YAML, Treiber `bridge`, IPv4, Subnetz aus Dockers Pool, **keine** Optionen, nicht `internal`. Danach ST-20 Regel 8 (privat, keine Überschneidung), sonst entfernen und Rollback.
- Nicht angelegt (Befund bleibt): Namen `bridge`, `host`, `none`; Namen, die mit `<vorhandener Stack>_` beginnen.
- Nicht angelegt werden außerdem Namen, die wie eine ID aussehen (`^[0-9a-f]{12,64}$`), weil Docker ID-Präfixe auflöst.
- `StackJournalNetwork` bekommt das Merkmal `external` und eine neue Journalversion; sonst sucht die Recovery mit Projektlabel und ein älterer Helper deutet den Eintrag falsch. Ein Netz, das nach dem Anlegen ohne gespeicherte ID zurückbleibt, wird über das Job-Label gefunden.
- **EF-17** Kein Compose- und kein Stack-Label, nur `io.dockpit.edit.job=<jobId>`. Das Netzwerk gehört keinem Stack: „Stack entfernen“ lässt es stehen. Rollback und Recovery entfernen es nur per voller ID, mit passendem Job-Label und ohne Container (ST-29 ohne Projektlabel, eigene Suchabfrage).
- Kein automatischer Alias (ST-23 unverändert). Container erreichen sich dort über den Containernamen.
- Vorschau-Hinweis: „Neues, leeres Netzwerk. Dienste anderer Stacks (z. B. Datenbank) sind erst nach ihrem Beitritt erreichbar. Das Netzwerk hat Zugang nach außen.“
- `validate` meldet das Netzwerk als Hinweis, nicht als Fehler. Audit: Name, ID, Subnetz.

## 8. Fakten für die Sicherheitsprüfung (Elena)

| Neu | Rechte | Angriffsfläche | Begrenzung |
|---|---|---|---|
| root-Helper liest Env-Dateien außerhalb des Imports | vorhandenes lesendes `/home` | YAML bestimmt den Pfad | nur Freigaben des Akteurs und `secretRoots` (EF-7) |
| Projektordner vom Client | keine | Pfadrechnung | nie geöffnet (EF-9), Bind-Policy danach |
| `mkdir`/`rmdir` als Admin | keine Capability | YAML bestimmt Pfade | §5.1, Worker-Prüfungen |
| `chown` als root | `CAP_CHOWN`, `CAP_DAC_READ_SEARCH`, transiente Unit | Besitzerwechsel | EF-12 bis EF-15 |
| externe Netzwerke | Docker-Socket (vorhanden) | zusätzliches Netz | §7, ST-20 |

Elena zeichnet jede Operation und beide transienten Units ab.

## 9. Testplan (ohne Entwicklerrechner; VM = Wegwerf-VM Debian 13, Debian 12 offen)

| ID | Fall → Erwartung |
|---|---|
| EF-T-1 | `env_file` in Freigabe: Vorschau und Apply setzen Werte; `get`, `stack.json`, Journal, Audit und Log enthalten keinen |
| EF-T-2 | `env_file` im Projektordner ohne Freigabe, fremde Freigabe, `../` hinaus, Symlink, Hardlink → Befund, nichts gelesen |
| EF-T-3 | Datei zwischen Vorschau und Apply geändert → `409` |
| EF-T-4 | Projektordner `/etc`, unsauber, Punkt-Segment → abgelehnt; `../../volumes/…` korrekt aufgelöst |
| EF-T-5 | fehlender Ordner: angelegt; `read_only`, Name mit Punkt, fremdes Home, in Freigabe → Befund |
| EF-T-6 | Vorfahr nach der Vorschau durch Symlink ersetzt → nichts angelegt (VM) |
| EF-T-7 | Fehler nach dem Anlegen und Absturz im Job → nur leere eigene Ordner entfernt (VM) |
| EF-T-8 | `user: "99:100"` schreibt; UID 0, anderes Konto, GID `docker`, verschachtelte Binds → kein `chown`; argv als Golden-Test |
| EF-T-9 | Inode oder Inhalt vor `chown` geändert → nichts geändert (VM) |
| EF-T-10 | externes Netz fehlt → angelegt; Rollback entfernt nur das leere eigene; Stack entfernen lässt es stehen |
| EF-T-11 | Stack-Update mit `env_file`: unverändert läuft, geänderte Datei → `stack_out_of_sync` |
| EF-T-12 | Antworten von `preview` und `update/preview` enthalten keinen Env-Wert (`changes`, `adjustments`, `create` und `replace`); geänderter Wert ändert den Plan-Digest |
| EF-T-13 | Admin B, Freigabe von Admin A → nichts gelesen; fremde Policy-Wurzel mit Owner A → nichts gelesen; Entwurf von B, Vorschau von A → `draft_foreign_author` |
| EF-T-14 | Volume, das ein Stack mit `env_file` und relativem Bind als `external` führt, bleibt beim Entfernen eines anderen Stacks erhalten; `unresolved` wird von `checkStack` abgelehnt |
| EF-T-15 | Projektordner während des Jobs neu gespeichert → Commit und Recovery behalten den Wert aus dem Journal |
| EF-T-16 | `~/bin` wird weder angelegt noch übergeben; fremde private GID, `65534`, `4294967295`, führende Null → kein `chown`, kein Befehl |
| EF-T-17 | Netzname wie eine ID → Befund; Absturz nach dem Anlegen ohne ID → über Job-Label entfernt |

## 10. Phasen

Je Phase eigene PRs je Bereich (Backend, Frontend, Paketierung/Doku).

| Phase | Inhalt | Danach möglich |
|---|---|---|
| P1 | §3 und §4 (Backend, dann Editor-Feld, Texte, `API.md`) | Editor nimmt `env_file` und relative Pfade an; Ordner und Netze legt der Nutzer noch selbst an |
| P2 | §7 externe Netzwerke | Netze entstehen beim Bereitstellen |
| P3 | §5 Ordner als Admin | Ordner entstehen; für `99:100` Befehl zum Kopieren |
| P4 | §6 Besitzer (nach Elenas Freigabe, VM-Nachweise) | alles automatisch |

Nachzuziehen: stack-apply §4 und §7.5.1, stack-folders SF-1 und SF-20, `INSTALL.md` (Secrets-Ordner, Unit-Hinweis), Kommentar in `packaging/dockpit-helper.service` zu den neuen transienten Units.

## 11. Entscheidungen des Nutzers

| Nr. | Frage | Empfehlung | Konsequenz in einfacher Sprache |
|---|---|---|---|
| E-1 | Secrets in den Entwurf kopieren oder jedes Mal aus der Datei lesen? | Jedes Mal lesen | Du änderst nur die Datei und stellst neu bereit. Ohne Freigabe oder Datei geht das Bereitstellen nicht. |
| E-2 | Env-Dateien nur aus freigegebenen Ordnern? | Ja | Liegt eine `.env` neben der Compose-Datei, muss auch dieser Ordner freigegeben werden. |
| E-3 | Projektordner als Feld mit Vorschlag? | Ja | Du bestätigst einmal je Stack, wo er liegt. |
| E-4 | Ordner für Volumes ohne eigene Freigabe anlegen (nur in deinem Home)? | Ja | Kein Extra-Schritt; du siehst jeden Ordner vorher und bestätigst. Außerhalb deines Homes bekommst du nur Befehle. |
| E-5 | Darf Dockpit mit root-Rechten neue, leere Ordner dem Container-Benutzer (z. B. 99:100) übergeben? | Ja (P4) | Container können sofort schreiben. Du selbst kommst an diese Ordner dann nur mit `sudo`. Bei Nein kopierst du je Ordner einen Befehl. |
| E-6 | Fehlende externe Netzwerke automatisch anlegen? | Ja | Netze entstehen als normale Netze mit Internetzugang und bleiben beim Entfernen des Stacks bestehen. Abgeschottete Netze legst du selbst an. |

## Auflagen aus Elenas Nachprüfung (2026-12-20, verbindlich)

P1 und P2 sind freigegeben, P3 nach P1, P4 nach P3. Abnahme der Operationen und transienten Units am Code.

- **A-1 (zu EF-6a):** Gilt für Dienste, die im Entwurf **oder im bereitgestellten Stand** `env_file` haben.
- **A-2 (zu EF-7a):** Die Warnung `draft_foreign_author` erscheint auch, wenn die Vorschau eine `secretRoots`-Wurzel liest, die nur für den Akteur gilt. EF-T-13 um diesen Fall ergänzen.
- **A-3 (zu §3.3):** Nach dem erneuten Sperren von `stacks.mu` Revision, `draftSavedBy` und Projektordner vergleichen; bei Abweichung `409`, vor jedem Journal-Eintrag. Stack-Apply- und Update-Journale mit Projektordner erhalten schon in P1 neue Versionen ab 7. Beim Update stammt der Wert aus `deployedProjectDirectory`, nie aus dem Entwurfsfeld.
- **A-4 (zu EF-12):** IDs mit `strconv.ParseUint(s, 10, 32)` lesen; Überlauf → keine Änderung, kein Befehl. Der root-Worker prüft dasselbe. EF-T-16 um `4294967296` ergänzen.
