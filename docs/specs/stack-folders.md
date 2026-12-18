# Spezifikation: Secrets-Ordner unter „Stacks“ prüfen, anlegen, korrigieren und freigeben

Status: **von Elena am 2026-12-18 mit Bedingungen freigegeben; B1–B3, M1–M7 eingearbeitet. Nachprüfung: freigegeben mit Restbedingungen (R1, R2, niedrige Punkte), diese sind eingearbeitet.** Verfasst von Lars. Umsetzung: Gregor (Go), Kilian (Angular), Gestaltung Isabel, Texte Jelena, Doku Lukas, Paketierung Lars. Die Entscheidungen des Nutzers (N-1 bis N-5, 2026-12-18) stehen in §16.

Bezug: [stack-apply.md](stack-apply.md) §7.5.1 (Host-`env_file`, `secretRoots`, `secretRootOwners`), [container-edit.md](container-edit.md) §5.2 (Vertrauensregel) und §9 (Nonce), `docs/INSTALL.md` „Import mit `env_file` und `secretRoots`“, `docs/ROADMAP.md` „Verzeichnis-Assistent“, `linux-standards` §1, §4, §9, `security-standards` §14.

Anforderungen tragen die Kennung **SF-n**, Testfälle **SF-T-n**.

---

## 1. Zweck und Umfang

Heute gibt ein Admin einen Ordner außerhalb des Projektordners nur per `/etc/dockpit/container-policy.json` und Helper-Neustart frei. Künftig geht das unter „Stacks“.

**Nutzerentscheidungen (2026-12-18, verbindlich):**

- Umfang: prüfen, freigeben, **Ordner anlegen und Rechte korrigieren**.
- Lage: nur im eigenen Home des angemeldeten Admins, dort jeder Ordner darunter.

Das ersetzt den ROADMAP-Entwurf in zwei Punkten: nicht nur eine Ebene mit festen Namen `compose`/`secrets`/`volumes`, und Bestandsordner werden korrigiert statt nur gemeldet.

**Nicht im Umfang:**

- Inhalte von Env-Dateien lesen, anzeigen, schreiben oder hochladen.
- Freigaben für Bind-Quellen (`bindRoots`), Netzwerke oder Registries.
- Eigentümer ändern, ACLs ändern, Rechte erweitern (§7.3).
- Ordner außerhalb des eigenen Homes oder für andere Benutzer.

**Grenze, die die Oberfläche nennen muss (SF-1).** Eine Freigabe allein genügt nur, wenn die Compose-Datei die Langform mit **relativem** Pfad und `format: raw` nutzt (stack-apply §7.5.1):

```yaml
env_file:
  - path: ../secrets/quittly.env
    format: raw
```

Die String-Form ergibt weiter `invalid_value`. Ein absoluter Pfad ergibt heute auch nach der Freigabe `env_file_outside_project`; das ändert sich mit SF-20 (Phase P1b).

**Absolute Pfade (SF-20, N-1).**

- Nur beim **Import**. Alle anderen Wege bleiben unverändert.
- Der Pfad `p` muss absolut sein mit `path.Clean(p) == p`; sonst wird er abgelehnt, nicht bereinigt.
- Er muss **segmentweise** im Projektordner, in einer für den Akteur wirksamen Oberflächen-Wurzel oder in einer Policy-Wurzel liegen (`/a/bc` liegt nicht in `/a/b`). Die Wurzel selbst zählt nicht.
- Danach gelten dieselben Regeln wie bei relativen Pfaden: `format: raw`, Denylist, Paarung Wurzel/Owner (§4.2), Deskriptor-, Link-, Größen- und Zeitprüfungen.
- Die **Import-Vorschau** (Ergebnis des Imports vor dem Bereitstellen) listet die gelesenen Dateien: Dienst, Name relativ zum Projektordner bzw. zur Wurzel und Quelle (`project`, `ui`, `policy`). Nie Inhalte. Das gilt für relative wie absolute Verweise.

## 2. Grundsätze

1. **SF-2** Feste Operationen (§5), kein Datei- oder Exec-Endpunkt. Programm, Optionen und Unit-Eigenschaften sind im Helper fest verdrahtet.
2. **SF-3** Der Admin stammt ausschließlich aus der Erhöhung im Helper (`elevations.use` + `ElevateAuthorize`), nie aus dem Request. Der Request enthält nur einen Pfad **relativ zum eigenen Home**, weder Benutzernamen noch absolute Pfade.
3. **SF-4** Ändernde Operationen verlangen Verwaltungszugriff, Vorschau mit Befehlen, Nonce, Namenseingabe und Audit.
4. **SF-5** Dateisystemänderungen laufen **mit den Rechten des Admins**, nie als root (§7).
5. **SF-6** Rechte werden nur entzogen, nie erweitert. **Einzige Ausnahme** ist der Rückbau (§7.5): Er stellt genau die vor diesem Lauf persistierten Modi desselben Objekts wieder her.
6. **SF-7** Fail closed: unbekannter Dateisystemzustand, unlesbare Ablage, Policy ungültig oder Schalter aus → keine Freigabe wirkt und keine Änderung läuft.
7. **SF-8** Prüfen, Vorschau, Anlegen und Korrigieren lesen nie den Inhalt einer Datei. Der Worker darf eine Datei für `fchmod` mit `O_RDONLY` öffnen, ruft darauf aber nie `read` auf. Inhalte liest allein der Env-Leser beim Import (stack-apply §7.5.1).

## 3. Wer und wo

**Konto (SF-9).** Es gelten die Regeln von `ResolveSecretOwners` für den Benutzer der Erhöhung, bei jeder Anfrage neu: Name passt zum Muster, kein Dienstkonto, UID 1000–65533, Home exakt `/home/<name>`, Mitglied einer Verwaltungsgruppe, `fs.protected_hardlinks=1`, Home gehört dem Benutzer selbst. Sonst `secret_folder_account` mit festem Grundcode. Konten mit anderem Home (manche LDAP/sssd-Setups) sind nicht unterstützt.

**Pfad (SF-10).** Feld `path`, relativ zum Home, z. B. `compose/secrets`:

- 1 bis 8 Segmente, je Segment `^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$` (damit kein führender Punkt, kein `..`, kein `.ssh`),
- insgesamt höchstens 255 Bytes, kein führender oder abschließender Schrägstrich,
- das Ergebnis `/home/<name>/<path>` besteht `ValidSecretRoot`.

Das Home selbst ist nie freigebbar.

**Nur für den Eigentümer wirksam (SF-11).** Eine Freigabe aus der Oberfläche gilt nur für Importe, die derselbe Admin mit seiner Erhöhung ausführt. Admin B liest nicht über die Freigabe von Admin A, sieht sie aber und darf sie widerrufen (§9). Die `secretRoots` der Policy bleiben wie bisher global. Die in einen Entwurf übernommenen Werte kann weiterhin jeder Admin mit Verwaltungszugriff über `get` lesen (stack-apply §7.5.1, Restrisiko); der Freigabedialog nennt das.

## 4. Ablage, Live-Reload, Abschalter

### 4.1 Eigene Helper-Datei

`/var/lib/dockpit-helper/secret-roots.json`, `root:root 0600`. Die Conffile-Policy wird nie beschrieben.

```json
{
  "version": 1,
  "folders": [
    { "id": "9f2c1a7b4e0d5c36", "owner": "<admin>", "uid": 1000,
      "path": "compose/secrets", "createdAt": "2026-12-18T10:00:00Z" }
  ]
}
```

- Strikt dekodiert, höchstens 64 KiB. Vor dem Lesen wie die Policy geprüft (kein Symlink, `root:root`, nicht für Gruppe/andere schreibbar). Atomar geschrieben (temp + `fsync` + `rename` + `fsync` des Verzeichnisses), Schreibzugriffe serialisiert.
- Ungültige Datei: alle Oberflächen-Freigaben aus, Start-Log `secret folder store rejected`, Routen antworten `secret_folders_unavailable`. Die Datei wird nicht überschrieben. Policy-Wurzeln bleiben wirksam.
- Höchstens 4 Freigaben je Admin, 16 insgesamt. Keine Verschachtelung oder Dublette mit anderen Freigaben desselben Admins oder mit Policy-`secretRoots` (`secret_folder_conflict`).
- **Beim Laden wird jeder Eintrag neu validiert** wie eine Eingabe: `id`-Form und Eindeutigkeit, Name, UID, `path` nach SF-10, Zeitstempel, Höchstzahlen. Die ganze Datei wird nur bei Form- und Feldfehlern und bei **Konflikten zwischen Einträgen** (doppelte `id`, Dublette, Verschachtelung, Höchstzahl) verworfen. Eine Policy-Überschneidung zählt nicht dazu.
- Konflikt- und Höchstzahlprüfungen laufen beim Speichern erneut **unter der Schreibsperre**, nicht nur in der Vorschau.
- **Überschneidung mit der Policy:** Liegt eine gespeicherte Freigabe in, über oder gleich einer Policy-`secretRoot` (etwa nach einer späteren Policy-Änderung), ist **nur dieser Eintrag** unwirksam (`state: blocked`, `policy_overlap`); alle anderen bleiben wirksam.
- Ein Eintrag wirkt nur, wenn Name **und** UID noch zum Konto passen. Nach Löschen und Neuanlegen mit anderer UID ist er unwirksam.

### 4.2 Wirkung ohne Neustart

**SF-12** Der Env-Leser baut je Lesevorgang einen unveränderlichen Schnappschuss aus **Paaren von Wurzel und zulässigen Ownern**, nie aus zwei getrennten Listen:

- Policy-Wurzel mit den Policy-Ownern (`secretRootOwners`), Regeln unverändert, Stand vom Start.
- Oberflächen-Wurzel mit genau **einem** Owner, dem handelnden Admin. Einträge anderer Admins kommen nicht in den Schnappschuss. Ein Policy-Owner gilt nie für eine Oberflächen-Wurzel und umgekehrt.
- **Keine root-Alternative bei Oberflächen-Wurzeln:** `/` und `/home` gehören root; ab `/home/<name>` gehören alle Verzeichnisse und die gelesene Datei dem handelnden Admin. Root-eigene Objekte darunter werden abgelehnt.

Der handelnde Admin wird dem Leser **als eigener Parameter** übergeben (`HostEnvReader(ctx, actor, projectDir, rel)`), nicht als Context-Wert. Er stammt aus der Erhöhung; ein leerer `actor` sieht keine Oberflächen-Wurzel.

Vor der Nutzung einer Oberflächen-Wurzel laufen Kontoprüfung (SF-9) und dieselbe Vertrauensprüfung wie `TrustedSecretRoots` **inklusive ACL**, danach `secretChain`. Alle Dateisystemzugriffe, auch die ACL-Prüfung, laufen **in der Goroutine mit Zeitgrenze** des Lesers, damit ein hängendes Dateisystem den Request nicht festhält. Für Oberflächen-Wurzeln öffnet der Leser ab dem Home mit `openat2` und `RESOLVE_NO_XDEV`: **Auch beim Lesen wird keine Mountgrenze überschritten**, auch wenn ein Mount erst nach der Freigabe entstanden ist.

Semaphor und Zeitgrenzen bleiben eine gemeinsame Instanz. Freigabe und Widerruf wirken ab dem nächsten Lesevorgang. Änderungen an der Policy brauchen weiter einen Neustart.

### 4.3 Abschalter

**SF-13** Neuer Policy-Schlüssel `allowUiSecretRoots` (bool). Fehlt er oder ist er `false`, ist das Feature aus, und gespeicherte Freigaben wirken nicht (N-2). Die ausgelieferte Policy setzt `true`.

- Unveränderte Conffile: dpkg aktualisiert sie beim Upgrade.
- Lokal geänderte Conffile: `postinst` gibt nur einen Hinweis aus (wie bei `registries`) und ändert nichts.
- Der Schalter ist Teil der Policy und wird **nur beim Start des Helpers gelesen**. Ein- oder Ausschalten wirkt erst nach `systemctl restart dockpit-helper`. Sofort wirkt nur der Widerruf.
- **Upgrade schaltet ein:** Bei unveränderter Conffile ist das Feature nach dem Upgrade an. Paket-Changelog und `INSTALL.md` nennen das ausdrücklich, samt Abschalten (`false` und Helper-Neustart).
- **Downgrade:** Eine ältere Version dekodiert die Policy strikt und verwirft sie wegen des unbekannten Schlüssels; Bearbeiten, Stacks und Image-Laden wären aus. Vor einem Downgrade den Schlüssel entfernen. Gehört in `INSTALL.md`.

`apt purge` entfernt `/var/lib/dockpit-helper` und damit die Freigaben. Angelegte Ordner und korrigierte Rechte im Home bleiben.

## 5. Operationskatalog

Alle Operationen: Peer-Prüfung `SO_PEERCRED`, Bearer-Erhöhung, `Cache-Control: no-store`, strikte JSON-Dekodierung, Body höchstens 1 KiB.

| Operation | Parameter | Ändert | Nonce |
|---|---|---|---|
| `docker.stack.folder.list` | keine | nichts (Erhöhung per `peek`) | nein |
| `docker.stack.folder.preview` | `path`, `create`, `fix` | nichts | gibt Art `secret_folder_apply` aus |
| `docker.stack.folder.apply` | `confirmNonce`, `confirmName` | Ordner, Rechte, Ablage | verbraucht `secret_folder_apply` |
| `docker.stack.folder.revoke.preview` | `id` (16 Hex) | nichts | gibt Art `secret_folder_revoke` aus |
| `docker.stack.folder.revoke` | `id`, `confirmNonce`, `confirmName` | nur Ablage | verbraucht `secret_folder_revoke` |

- `create` (bool): fehlende Segmente anlegen.
- `fix`: `none` (nur prüfen und freigeben), `minimal` (Schreibrecht für Gruppe/andere entfernen), `strict` (Ordner zusätzlich auf höchstens `0700`, Dateien auf höchstens `0600`). Vorgabe `minimal`.
- `confirmName` ist der relative Pfad, exakt wie angezeigt.
- `preview` und `apply` wirken nur im Home des Admins der Erhöhung. `list` zeigt **alle** Einträge, `revoke` darf jeden Eintrag entfernen, jeweils nur mit Verwaltungszugriff (§9). Eine unbekannte `id` ergibt `secret_folder_not_found`.
- `list` liest die Erhöhung mit `elevations.peek` und verlängert sie nicht.
- Nonce: bestehender `NonceStore`, **getrennte Arten** `secret_folder_apply` und `secret_folder_revoke`, gebunden an handelnden Benutzer, Erhöhung und Plan bzw. `id`, 2 Minuten gültig. Eine Nonce der einen Art gilt nie für die andere Operation. Vorschauen laufen durch eine Ratenbegrenzung wie `previewGate`.
- Gleichzeitig läuft höchstens ein `apply` (`busy`). **`revoke` hängt nie am Zustand der transienten Unit, an einer Pending-Datei oder an einem laufenden `apply`.** Er braucht nur die Schreibsperre der Ablage, die `apply` allein für das Speichern hält, nie während eines Laufs oder des Wartens.

Benötigte Rechte: keine neuen Capabilities. Prüfen nutzt das vorhandene lesende `/home` des Helpers, Ändern die transiente Unit (§8).

Vorbedingungen für `create`/`fix`: systemd als PID 1, `/usr/bin/systemd-run`, erreichbarer System-D-Bus. Fehlt etwas (Unraid, Container ohne systemd), bleiben Prüfen und Freigeben nutzbar, die Vorschau meldet `changesUnavailable`.

## 6. Prüfen (nur lesend, im Helper)

**SF-14** Alle Zugriffe über Deskriptoren: `/home/<name>` öffnen, darunter `openat2` mit `RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_XDEV | RESOLVE_NO_MAGICLINKS`, Verzeichnisse zunächst `O_PATH`. Keine Pfadoperation nach der Prüfung. `/` und `/home` werden wie in der Vertrauensregel geprüft. `openat2` wird als roher Syscall aufgerufen (keine neue Abhängigkeit, `CGO_ENABLED` des Helpers unverändert). Ohne `openat2` (Kernel < 5.6 oder durch Filter gesperrt) gibt es keinen Ersatzweg: fail closed.

**Grenzen:** im Ordner höchstens 4 Ebenen und 200 Einträge, Zeitgrenze 5 s, ein Lauf zur Zeit. Darüber `tree_too_large`: keine Korrektur, die Freigabe bleibt möglich, wenn die Kette stimmt.

**SF-15** Beim **ersten Kettensegment, das nicht dem Admin gehört** (ab `/home/<name>`), bricht die Prüfung ab: Darunter wird nichts mehr geöffnet, abgefragt oder gemeldet. Im Ordner steigt sie in fremde Verzeichnisse nicht ab und listet ihren Inhalt nicht (kein Confused Deputy).

| Befund | Bedeutung | Blockiert Freigabe | Korrigierbar |
|---|---|---|---|
| `missing` | Ordner fehlt | ja | mit `create` |
| `group_or_other_writable` | Schreibrecht für g/o (Home, Kette, Ordner, Datei) | ja | `minimal`, `strict` |
| `loose_mode` | lesbar für g/o | nein | nur `strict` |
| `foreign_owner` | gehört nicht dem Admin (auch root) | ja in der Kette und für Ordner und Env-Dateien darin | **nein** |
| `acl_present` | ACL-Attribut (access oder default) | ja, wenn Schreibrecht | **nein** |
| `symlink` | Symlink in der Kette | ja | **nein** |
| `symlink_entry` | Symlink als Eintrag im Ordner | nein (wird nie gelesen) | **nein** |
| `hardlinked` | Datei mit `Nlink > 1` | nein (wird nie gelesen) | **nein** |
| `mount_boundary` | Mountpunkt unterhalb des Homes | ja (Kette), sonst nein | **nein** |
| `special_file` | FIFO, Socket, Gerät | nein | **nein** |
| `unreadable` | dem Eigentümer fehlt Lese- oder Suchrecht, oder das Öffnen scheitert | ja in der Kette, sonst nein | **nein** |
| `name_unsupported` | Name im Ordner passt nicht zur Segment-Regex (z. B. `.env`) | nein | Modus ja, aber ohne kopierbaren Befehl |
| `policy_overlap` | Überschneidung mit einer Policy-`secretRoot` | ja | **nein** |
| `special_bits` | setuid/setgid gesetzt und Korrektur nötig | wie der Anlass | **nein** |
| `system_untrusted` | `/` oder `/home` verletzt die Regel | ja | **nein** |
| `contains_compose_files` | Compose-Projekte unter dem Ordner | nein, Warnung: Nachbarordner sind über `../` lesbar | nein |

`mount_boundary` in der Kette blockiert auch Homes, deren Unterordner eigene Datasets oder Bind-Mounts sind. `/home` oder `/home/<name>` als eigenes Dateisystem ist erlaubt.

### 6.1 Kopierbare Befehle (SF-18)

Zu einem nicht korrigierbaren Befund kann die Vorschau Befehle zum Kopieren liefern. Dockpit führt sie nie aus. **Bevorzugt wird immer ein Weg ohne root.**

| Befund | Befehl | Bedingung |
|---|---|---|
| `foreign_owner`, **Ordner**, Elternordner gehört dem Admin | `mv -n -T -- '<Pfad>' '<Pfad>.alt' && mkdir -m 0700 -- '<Pfad>'` | ohne root; Umbenennen im selben Elternordner, nur wenn `<Pfad>.alt` nicht existiert. Inhalt bleibt unter `.alt`. Warnung: Container, die den Pfad binden, sehen nach Neustart den neuen leeren Ordner |
| `foreign_owner`, lesbare Datei in einem eigenen Ordner | `install -m 0600 -T -- '<Datei>' '<Datei>.neu' && mv -T -- '<Datei>.neu' '<Datei>'` | ohne root; nur wenn kein Objekt `<Datei>.neu` existiert |
| `acl_present`, Objekt gehört dem Admin | `setfacl -P -b -k -- '<Pfad>'` | **ohne sudo**, `-k` nur bei Verzeichnissen |
| `acl_present`, fremdes Objekt | keiner | |
| `foreign_owner` bei nicht lesbarer Datei oder beim Home selbst | `sudo chown -h <admin>:<admin> -- '<Pfad>'` | nur mit Warnung, siehe unten |

Regeln:

- Nach dem **ersten fremden Kettensegment** wird nichts mehr geöffnet oder abgefragt, auch nicht, ob es leer ist. Für diesen Ordner gibt es **nur den `mv`-Weg** (beim Home selbst, das sich nicht umbenennen lässt, nur `sudo chown -h`). Dasselbe gilt für fremde Ordner innerhalb der Freigabe.
- Jeder Befehl betrifft **genau ein Objekt**. **Nie `-R`**, keine Platzhalter, keine Sammelbefehle.
- `sudo` kommt nur in der Form `chown -h` vor, für nichts anderes.
- Befehle gibt es nur, wenn **jedes Segment** des Pfads zur Segment-Regex aus SF-10 passt. Andere Namen werden ausschließlich **escaped** angezeigt (ASCII mit `\x..`/`\u....`, wie `strconv.QuoteToASCII`), ohne Befehl und ohne Kopierknopf. Das gilt auch für `commands[]` und `undoCommands[]`.
- Pfade stehen in einfachen Anführungszeichen hinter `--`.
- **Warnung zu `sudo chown`** (sichtbar am Befehl): Zwischen Prüfung und Ausführung kann ein anderer Prozess unter deinem Konto den Pfad verändern. `-h` schützt nur das letzte Glied. Wird ein Zwischenverzeichnis durch einen Symlink ersetzt, ändert root den Eigentümer eines anderen Objekts. **Dieses Restrisiko bleibt.** Vorher mit `ls -ld -- '<Pfad>'` prüfen und keine fremden Programme unter dem Konto laufen lassen.

## 7. Anlegen und Korrigieren

### 7.1 Bewertung der Ausführung

| Variante | Bewertung |
|---|---|
| Im Helper als root, über Deskriptoren | `/home` müsste für den dauerhaft laufenden Root-Prozess mit `CAP_DAC_OVERRIDE`, `CAP_CHOWN`, `CAP_FOWNER` schreibbar werden. Ein Fehler in Pfad- oder Linkprüfung wirkt auf alle Homes. **Abgelehnt** |
| Eigener dauerhafter Dienst | zweite Unit, zweiter Socket, neue Vertrauensbeziehung für eine seltene Aktion. **Abgelehnt** |
| **Transiente Unit mit `User=<admin>`** | Der Kernel begrenzt jede Aktion auf das, was der Admin ohnehin darf. Symlink-, Hardlink- und TOCTOU-Angriffe im Home bringen keine zusätzlichen Rechte. Helper-Unit bleibt unverändert. Entspricht `linux-standards` §4 „Operations that do not fit the helper sandbox“. **Empfohlen** |

Ein `setuid`-Kindprozess des Helpers scheidet aus: Er erbt dessen Sandbox mit nur lesendem `/home`.

### 7.2 Aufruf

```sh
/usr/bin/systemd-run --no-ask-password --unit=dockpit-folder --quiet --wait --collect --pipe \
  -p User=<admin> \
  -p NoNewPrivileges=yes \
  -p CapabilityBoundingSet= \
  -p ProtectSystem=strict \
  -p ProtectHome=tmpfs \
  -p BindPaths=/home/<admin> \
  -p PrivateTmp=yes -p PrivateDevices=yes -p PrivateNetwork=yes \
  -p RestrictAddressFamilies=none \
  -p InaccessiblePaths=-/run/docker.sock \
  -p InaccessiblePaths=-/run/dockpit \
  -p ProtectProc=invisible \
  -p ProtectKernelTunables=yes -p ProtectKernelModules=yes -p ProtectKernelLogs=yes \
  -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes \
  -p RestrictNamespaces=yes -p RestrictRealtime=yes -p RestrictSUIDSGID=yes \
  -p LockPersonality=yes -p MemoryDenyWriteExecute=yes \
  -p SystemCallArchitectures=native \
  -p SystemCallFilter=@system-service \
  -p "SystemCallFilter=~@privileged @resources @aio" \
  -p SystemCallErrorNumber=EPERM \
  -p UMask=0077 -p TasksMax=32 -p MemoryMax=128M \
  -p RuntimeMaxSec=10 -p TimeoutStopSec=3 \
  -- /usr/bin/dockpit-helper folder-worker
```

- `<admin>` ist der nach SF-9 geprüfte Name, sonst ist nichts variabel. Ein abweichender Docker-Socket (`--docker-socket`) **und ein abweichender Helper-Socket (`--socket`)** samt dessen Verzeichnis kommen ebenfalls in `InaccessiblePaths`; die Werte stammen aus der Konfiguration des Helpers, nie aus einem Request.
- **`User=` übernimmt die Zusatzgruppen des Admins**, womöglich `docker`. Deshalb sind Docker- und Helper-Socket unzugänglich und `AF_UNIX` gesperrt. Beides ist Pflicht und wird getestet. `@aio` sperrt auch `io_uring`, über das sich Sockets an `RestrictAddressFamilies` vorbei öffnen ließen.
- **Die Sandbox ist nur Tiefenverteidigung.** Die Unit läuft als der Admin, der ohnehin mehr darf. Sicherheitsgrenze sind Katalog, Parameterprüfung und die eigene Nachprüfung des Helpers.
- Der Aufruf erfolgt mit **leerer Umgebung** (`cmd.Env = []string{}`), auch für `systemctl`. Ausgabe begrenzt: stdout höchstens 256 KiB, stderr höchstens 4 KiB; Überschreitung bricht den Lauf ab (§7.6).
- Der feste Unit-Name verhindert parallele Läufe.
- Alle Direktiven gibt es in systemd 252 (Debian 12) und 257 (Debian 13); `RestrictAddressFamilies=none` seit 249. Fedora/Arch: gleiche Aufrufe, VM nicht geprüft.
- `--wait`/`--pipe` nutzen nach heutigem Kenntnisstand den System-D-Bus. Auf Debian 12 und 13 prüfen, auch ob der Aufruf aus der gehärteten Helper-Unit ohne Änderung gelingt, und ob das Paket eine Abhängigkeit auf `dbus` braucht.

**Worker-Protokoll (SF-16).** Der Plan geht als JSON über stdin (höchstens 64 KiB), das Ergebnis über stdout. Nie über Argumente oder Umgebung. `folder-worker` wird in `main` **vor** der bestehenden `euid == 0`-Prüfung der Unterbefehle (`cli`) verzweigt, sonst ließe er sich nicht als Admin starten. Er bricht seinerseits ab, wenn `euid == 0` oder die UID nicht zum Plan passt. **Seine Ausgabe gilt als nicht vertrauenswürdig** (andere Prozesse des Admins können ihn beeinflussen): begrenzt und strikt dekodiert, nie in Logs durchgereicht, und der Helper prüft den Endzustand selbst (§7.4 Schritt 3).

### 7.3 Was korrigiert wird und was nicht

**Korrigiert**, jeweils nur Modusbits entfernen:

- Home und Kettenverzeichnisse: nur `g-w,o-w`, auch bei `strict`. Ein Leserecht oberhalb des Ordners wird nie entzogen.
- Freigabeordner und darunter: `minimal` entfernt `g-w,o-w`; `strict` zusätzlich alle g/o-Bits.
- Nur reguläre Dateien und Verzeichnisse, die dem Admin gehören, ohne ACL, `Nlink == 1` (Dateien), ohne Mountgrenze, innerhalb der Grenzen aus §6.

**Bewusst nicht korrigiert:**

- Nicht lesbare Objekte (`unreadable`).

- **Eigentümer.** Root-eigene Ordner (oft von Docker als Bind-Ziel angelegt) brauchen root; die Vorschau zeigt nur den Befehl (N-3).
- ACLs, Symlinks, Hardlinks, Spezialdateien, setuid/setgid/Sticky.
- Fehlende Rechte des Eigentümers werden nicht ergänzt.
- `/`, `/home`, alles außerhalb des eigenen Homes, Geschwisterordner.

**Bei `loose_mode` und der Vorgabe `minimal`** steht in Vorschau und Ergebnis eine deutliche Warnung: Die genannten Dateien bleiben für andere Benutzer des Servers **lesbar**, soweit die Verzeichnisrechte darüber das zulassen; `strict` entzieht das (N-4).

`strict` kann Container stören, die Dateien aus dem Ordner per Bind als andere UID lesen. Die Vorschau warnt davor.

### 7.4 Ablauf von `apply`

1. Nonce verbrauchen, `confirmName`, Konto (SF-9) und Schalter prüfen. Audit `apply_start`.
2. **Plan persistieren (nur bei Änderungen), vor jeder Änderung:** `/var/lib/dockpit-helper/secret-folder-pending.json` (`0600`, atomar mit `fsync`): Akteur, UID, Pfad und je Objekt `op`, relativer Name, `dev`, `ino`, **alter Modus**, neuer Modus. Scheitert das Schreiben, ändert sich nichts.
3. Worker (nur bei Änderungen). Er öffnet jedes Ziel erneut wie in SF-14 und vergleicht mit dem Plan: `dev`, `ino`, UID, Typ, Modus, `Nlink`. **Vor** der ersten Änderung muss alles passen, sonst `secret_folder_changed`. Anlegen mit `mkdirat` (Modus `0700`, „existiert schon“ ist eine Abweichung), Ändern mit `fchmod` auf dem geprüften Deskriptor (`O_NOFOLLOW | O_NONBLOCK`), von unten nach oben für Bestandsobjekte. Danach `fstat` und `fsync` der Elternverzeichnisse.
4. Der Helper prüft selbst, lesend und als root, die Vertrauensregel samt ACL für Kette und Ordner.
5. Erst wenn sie besteht: unter der Schreibsperre Konflikte und Höchstzahlen erneut prüfen, Eintrag speichern, Schnappschuss neu laden. Danach die Pending-Datei löschen. Audit `apply` mit Ergebnis.

Bei `fix=none` und `create=false` entfallen Schritte 2 und 3.

### 7.5 Rollback

- Scheitert Schritt 3, 4 oder 5, stellt ein zweiter Worker-Lauf aus dem persistierten Plan die alten Modi wieder her (nur bei unveränderter Identität und erwartetem neuen Modus) und entfernt selbst angelegte, noch leere Ordner (`unlinkat` mit `AT_REMOVEDIR`). Das ist die einzige Ausnahme zu SF-6. Er startet erst, wenn die Unit nachweislich inaktiv ist (§7.6). Gelingt er nicht, meldet die Antwort `rollback_failed` mit den Befehlen zum Zurücksetzen (Regeln aus §6.1) und die Pending-Datei bleibt.
- **Kein neues `apply` mit Änderungen, solange eine Pending-Datei existiert.** Sie wird nie überschrieben. Sobald die Unit nachweislich inaktiv ist (§7.6) und kein Lauf sie mehr bearbeitet (nach `rollback_failed`, Abbruch, Absturz oder Neustart), überführt der Helper sie nach `interrupted`; erst dann ist wieder ein solches `apply` möglich. Bis dahin `busy`.
- **Nach einem Absturz oder Neustart** gibt es **keinen** automatischen Rückbau. Die Freigabe ist nicht gespeichert, das Audit enthält `apply_interrupted`.
- **`interrupted`** liegt in `/var/lib/dockpit-helper/secret-folder-interrupted.json` (`0600`, atomar, beim Laden validiert). Es ist eine auf 16 Einträge begrenzte Liste mit Schlüssel **UID + Pfad**. Gibt es den Schlüssel schon, bleiben je Objekt die **ältesten** alten Modi erhalten. Ist die Liste voll, lehnt der Helper neue Änderungen ab (`secret_folder_limit`), damit nie ein Eintrag verloren geht.
- Ein Eintrag wird **nur** gelöscht, wenn **derselbe Akteur** (UID) für denselben Pfad erfolgreich `apply` ausführt. Widerruf und `apply` anderer Admins lassen ihn stehen.
- `list` zeigt Namen, alte Modi und Befehle **nur dem betroffenen Admin**; andere sehen davon nichts. Befehle nach §6.1.
- Nach Erfolg nimmt Dockpit Änderungen nicht selbst zurück. Die Ergebnisansicht zeigt die alten Modi als `chmod`-Befehle.

### 7.6 Abbruch und Zeitgrenzen (SF-19)

Das Ende von `systemd-run` beendet die Unit **nicht**. Bei jedem Abbruch (Zeitgrenze, abgebrochener Request, Ausgabelimit, Fehler von `systemd-run`, Start des Helpers mit Pending-Datei) gilt:

1. `/usr/bin/systemctl --no-ask-password stop dockpit-folder.service` (eigener Context, nicht der des Requests).
2. Warten, bis die Unit nachweislich inaktiv ist (`systemctl show -p ActiveState`: `inactive`, `failed` oder Unit unbekannt).
3. **Vorher geschieht nichts:** keine Nachprüfung, kein Rückbau, kein Speichern, keine Freigabe der Sperre.

Lässt sich die Inaktivität nicht feststellen, antwortet der Helper `secret_folder_apply_failed` mit `rolledBack: false`, behält die Pending-Datei und nimmt kein weiteres `apply` an (`busy`), bis die Unit inaktiv ist. **Die Sperre gilt nur für `apply`**; `revoke`, `list` und die Importe bleiben nutzbar.

| Grenze | Wert |
|---|---|
| `RuntimeMaxSec` / `TimeoutStopSec` der Unit | 10 s / 3 s |
| Warten des Helpers auf `systemd-run` | 12 s |
| Warten auf inaktiv nach `stop` | 5 s |
| Prüfung vorher / nachher | je 5 s |
| Gesamtbudget `apply` samt Rückbau | höchstens 45 s |

Die Unit endet von selbst spätestens nach 13 s; der Helper verlässt sich darauf nicht, sondern verlangt den Nachweis. Ordnung der Zeitgrenzen: `RuntimeMaxSec` < Wartezeit des Helpers, und Gesamtbudget < `ShutdownGrace` < `ServerWriteTimeout` (60 s) < `TimeoutStopSec=70s` des Helpers. Die Client-Zeitgrenze von `dockpitd` für `apply` liegt über 45 s (der Standard von 15 s reicht nicht).

## 8. systemd-Unit und Paket

**SF-17** `dockpit-helper.service` bleibt unverändert: `ProtectHome=tmpfs`, `BindReadOnlyPaths=-/home`, gleiche Capabilities. `/home` wird für den Helper **nicht** schreibbar. Neue Dateien sind über das Read-only-Bind sichtbar.

Die Lockerung liegt woanders und braucht Elenas Freigabe: Der Helper darf erstmals eine transiente Unit starten. Seine Sandbox begrenzt ihn dann nicht mehr; die Sicherheitsgrenze sind Operationskatalog und Parameterprüfung. Die Unit erhält dazu einen Kommentar. `systemd-analyze security` für `dockpit-helper.service` (Vergleich vorher/nachher) und für die laufende `dockpit-folder.service` auf beiden VMs festhalten; Zielwert für die transiente Unit höchstens 3,0.

Paket: Unterbefehl `folder-worker` in der Manpage, `allowUiSecretRoots` in ausgelieferter Policy und Beispiel, Hinweis im `postinst`, gegebenenfalls Abhängigkeit (§7.2). Keine neuen Conffiles.

## 9. Widerruf

**Jeder Admin mit Verwaltungszugriff sieht und widerruft alle Einträge**, auch die anderer und solcher Konten, die nicht mehr zulässig sind. `revoke.preview` zeigt Owner, Pfad, Zeitpunkt und die Folgen. `revoke` verlangt Namenseingabe und entfernt nur den Eintrag.

- Wirkt ab dem nächsten Lesevorgang, ohne Neustart. Ein laufender Lesevorgang darf enden.
- Ordner, Dateien und Rechte bleiben unverändert.
- **Bereits in Entwürfe oder Container übernommene Werte bleiben.** Die Oberfläche sagt das; nach einem Leck müssen Secrets gewechselt werden.
- Ein Widerruf geht auch, wenn der Ordner fehlt, und auch bei `allowUiSecretRoots=false`. Er prüft das Dateisystem und das Konto des Owners nicht.
- Freigaben aus der Policy entfernt die Oberfläche nicht.

## 10. API

### 10.1 Routen

| Öffentlich (`dockpitd`) | Helper |
|---|---|
| `GET /api/docker/stack-folders` | `GET /v1/docker/stack-folders` |
| `POST /api/docker/stack-folders/preview` | `POST /v1/docker/stack-folders/preview` |
| `POST /api/docker/stack-folders/apply` | `POST /v1/docker/stack-folders/apply` |
| `POST /api/docker/stack-folders/{id}/revoke/preview` | `POST /v1/docker/stack-folders/{id}/revoke/preview` |
| `POST /api/docker/stack-folders/{id}/revoke` | `POST /v1/docker/stack-folders/{id}/revoke` |

Alle Routen verlangen Verwaltungszugriff, auch `list`; `list` verlängert ihn nicht (`peek`, öffentlich `RequireElevatedNoExtend`). Öffentlich zusätzlich Sitzung, CSRF-Token und Origin-Prüfung wie bei Stacks. `dockpitd` greift nie selbst auf `/home` zu und projiziert jede Antwort auf die erlaubte Form (Status-Code-Whitelist wie `stackAllowed`).

`list` liefert: `enabled`, `changesUnavailable`, `home`, `interrupted[]` (nur eigene, §7.5), `folders[]` (`id`, `owner`, `ownerUid`, `own`, `path`, `source` `ui`|`policy`, `state` `active`|`blocked`|`missing`, Befundcodes). Auch `revoke.preview` liefert `ownerUid`. Oberflächen-Einträge erscheinen **alle** (M4). Für fremde Einträge gibt es `state` aus der Kontoprüfung, ohne deren Home zu durchsuchen. Policy-Wurzeln erscheinen nur, wenn sie unter dem eigenen Home liegen, und sind nicht widerrufbar.

`preview` liefert: `path`, `findings[]` (`code`, relativer `entry`, `mode`, `manualCommand`), `changes[]` (`op` `mkdir`|`chmod`, `entry`, `from`, `to`), `commands[]`, `warnings[]`, `releasable`, `confirmNonce`, `expiresAt`. Ohne `releasable` gibt es keine Nonce. Höchstens 200 Einträge. Namen außerhalb der Segment-Regex kommen escaped mit `name_unsupported` und ohne Befehl (§6.1). `commands` sind gleichwertige, korrekt gequotete Befehle zur Anzeige (`mkdir -m 0700 -- '…'`, `chmod 0700 -- '…'`) plus der Ablageeintrag; ausgeführt werden Systemaufrufe, keine Shell.

`apply` liefert `200` mit `folder`, `applied[]`, `undoCommands[]`; `revoke` liefert `204`.

### 10.2 Fehlercodes

| HTTP | Code | Anlass |
|---|---|---|
| 400 | `invalid_input` | Body, Pfadform, `confirmName` |
| 403 | `elevation_required` / `secret_folder_account` | keine Erhöhung / Konto nicht zulässig |
| 404 | `secret_folder_not_found` | `id` unbekannt |
| 409 | `secret_folder_conflict` | doppelt oder verschachtelt |
| 409 | `secret_folder_changed` | Zustand weicht vom Plan ab |
| 409 | `conflict` / `busy` | Nonce ungültig / Lauf aktiv |
| 422 | `secret_folder_blocked` | Vertrauensregel nicht erfüllt, mit `findings` |
| 422 | `secret_folder_limit` | Höchstzahl erreicht |
| 429 | `rate_limited` / `too_many_confirmations` | wie bei Stacks |
| 500 | `secret_folder_apply_failed` | Änderung gescheitert, Feld `rolledBack` |
| 503 | `secret_folders_disabled` | Schalter aus |
| 503 | `secret_folders_unavailable` | Ablage, Policy oder systemd nicht nutzbar |

Clients erhalten nie Fehlertexte aus dem Worker oder aus Systemaufrufen.

Der i18n-Test prüft jeden Code aus `API.md` gegen `de.json`. Die `API.md`-Einträge kommen deshalb mit dem Frontend-PR.

## 11. Audit

Ereignisse `docker_stack_folder_{preview,apply_start,apply,revoke_preview,revoke,denied}` im Helper und in `dockpitd`: Benutzer, Ergebnis, `request_id`, relativer Pfad, `id`, `create`, `fix`, Anzahl angelegter und geänderter Objekte, Befundcodes, `rolled_back`. Zusätzlich:

- `owner` und `owner_uid` des betroffenen Eintrags (bei Widerruf durch einen anderen Admin verschieden von `user`).
- `apply`: `outcome`, Abbruchgrund als fester Code (`timeout`, `canceled`, `output_limit`, `unit_error`, `changed`, `verify_failed`, `store_failed`), `rolled_back`, `unit_stopped`.
- Eigene Ereignisse `apply_interrupted` und `store_rejected` beim Start.
- `release_inactive` (Freigabe zur Laufzeit unwirksam): `id`, `owner`, `owner_uid`, fester Grund (`switch_off`, `account`, `uid_changed`, `policy_overlap`, `untrusted_owner`, `untrusted_mode`, `acl`, `mount_boundary`, `missing`, `timeout`). Ausgelöst, wenn ein Import oder der Start einen gespeicherten Eintrag verwirft, höchstens einmal je Eintrag und Import; `list`-Polling erzeugt keines.
- `stack_import`: Anzahl der aus Oberflächen-Freigaben gelesenen Dateien und deren Ordner-`id`, kein Dateipfad darüber hinaus.

Keine Dateinamen aus dem Ordner, keine Inhalte, keine Befehlsausgaben. Größen begrenzt wie bei `AuditEvent.Bound`.

## 12. Oberfläche (Kurzfassung, Details Isabel, Jelena, Kilian)

- Unter „Stacks“ ein Bereich **„Secrets-Ordner“** mit der Liste der Freigaben, Status und „Freigabe entfernen“.
- „Ordner hinzufügen“: Feld mit festem Präfix `/home/<admin>/`, Schalter „Fehlende Ordner anlegen“, Auswahl der Korrektur (Vorgabe „Nur unsichere Schreibrechte entfernen“), dann „Prüfen“.
- Liste mit allen Einträgen samt Owner; fremde sind als solche gekennzeichnet und widerrufbar.
- Ergebnis: Befunde als Text mit Symbol (nie nur Farbe), Änderungen alt → neu, Befehle, manuelle Befehle zum Kopieren, Warnungen. „Freigeben“ öffnet die Namensbestätigung.
- Import-Ergebnis mit der Liste der gelesenen Env-Dateien (SF-20).
- Deutliche Warnung bei `loose_mode` (§7.3).
- Beim Importbefund `env_file_outside_project` ein Verweis auf diesen Bereich samt dem Hinweis aus SF-1.
- Feature aus: Bereich sichtbar mit Grund und Verweis auf die Policy.
- Kein `[innerHTML]`; Pfade nicht in URL oder Browser-Storage.

## 13. Sicherheitsabwägung

- **Neue Fähigkeit:** Ein Admin mit Verwaltungszugriff kann ohne `sudo`-Befehl und ohne Neustart Ordner im eigenen Home freigeben. Wer seine Sitzung samt Passwort übernimmt, kann das auch. Er ist über Docker ohnehin root-gleich; Audit und Abschalter bleiben.
- Wer als Admin Code ausführt, kann Werte in freigegebene Dateien einschleusen (wie beim bestehenden `secretRootOwners`-Restrisiko).
- Die Ordnerwahl ist weit (etwa `compose` statt `compose/secrets`). Die Warnung `contains_compose_files` mindert das.
- **Kompromittierter `dockpitd`:** Er hält die Erhöhungs-Token und kann während einer laufenden Erhöhung Vorschau, Nonce und Namen selbst liefern. Namenseingabe und Nonce schützen davor nicht. Er könnte im Home dieses Admins Ordner anlegen, Rechte einschränken, freigeben und danach über Import und `get` Werte lesen, außerdem Freigaben anderer widerrufen. Begrenzt wird das durch die Helper-Prüfungen, die Bindung an den Admin, SF-6 und das Helper-Audit. Wie bei den bestehenden Stack-Operationen ist das ein Restrisiko.
- Die kopierbaren `sudo chown`-Befehle behalten das Restrisiko aus §6.1.
- Die transiente Unit läuft mit den Gruppen des Admins; ohne die Socket-Sperren wäre `docker` erreichbar.
- Nicht belegt sind eigene `/home`-Dateisysteme (ZFS, NFS, Btrfs), Default-ACLs, sssd/LDAP, AppArmor/SELinux (ROADMAP, offener Punkt). NFS mit `root_squash`: Die Root-Prüfung scheitert, also keine Freigabe.

## 14. Testplan

Unit-Tests unprivilegiert; alles mit root, systemd oder fremden UIDs nur auf Wegwerf-VMs mit Debian 12 und 13, nie auf dem Entwicklerrechner.

| ID | Fall | Erwartung |
|---|---|---|
| SF-T-1 | `path` mit `..`, `/abs`, `.ssh`, Leersegment, 9 Segmenten, Steuerzeichen; Body mit `user` | `400`, nichts geöffnet |
| SF-T-2 | Konto ohne Verwaltungsgruppe, UID < 1000, Home `/srv/x`, `protected_hardlinks=0`, Gruppe nachträglich entzogen | abgelehnt, bestehende Freigabe unwirksam |
| SF-T-3 | Symlink in Kette, im Ordner, als Ziel; Tausch gegen Symlink zwischen Vorschau und Apply | kein Folgen, `secret_folder_changed`, Ziel unverändert |
| SF-T-4 | Hardlink auf fremde und eigene Datei | kein `chmod` |
| SF-T-5 | root-eigener Unterordner, ACL, setgid, FIFO, Bind-Mount, tmpfs darunter | Befund, nicht geändert, nicht betreten |
| SF-T-6 | Modus, `ino` oder Eintrag nach der Vorschau geändert | Abbruch vor der ersten Änderung |
| SF-T-7 | Fehler nach der halben Änderung; Speichern scheitert | alte Modi, leere neue Ordner entfernt, keine Freigabe |
| SF-T-8 | jede Kombination `create`/`fix` | nie ein Bit hinzugefügt, `chown` nie aufgerufen |
| SF-T-9 | 201 Einträge, 5 Ebenen, hängendes Dateisystem | `tree_too_large` bzw. Zeitgrenze |
| SF-T-10 | Nonce doppelt, abgelaufen, fremde Erhöhung, falscher Name | abgelehnt |
| SF-T-11 | Admin B: `list` und `revoke` auf A's Eintrag; Import über A's Ordner | sichtbar und widerrufbar, Audit mit `user` und `owner` / `env_file_outside_project` |
| SF-T-12 | Freigabe, dann Import ohne Neustart; Widerruf, dann Import | wirkt / wirkt nicht |
| SF-T-13 | Ablage kaputt, Symlink, falscher Modus; Schalter fehlt/`false` | fail closed, Datei nicht überschrieben |
| SF-T-14 | Worker als root; übergroße oder gefälschte Ausgabe | Abbruch; Helper-Prüfung verhindert die Freigabe |
| SF-T-15 | VM: aus der transienten Unit `/run/docker.sock`, `/run/dockpit`, fremdes Home, `/etc` schreiben, Netzwerk (Admin in Gruppe `docker`) | alles verweigert |
| SF-T-16 | VM: Aufruf aus der gehärteten Helper-Unit, `/home` als eigenes Dateisystem, `RuntimeMaxSec`, Unit-Reste | läuft, keine Reste |
| SF-T-17 | VM: Upgrade mit unveränderter und geänderter Policy, Downgrade, Purge | wie §4.3 |
| SF-T-18 | Audit aller Wege | genau die Felder aus §11 |
| SF-T-19 | Befehle für jeden Befund; Namen mit `'`, Leerzeichen, Zeilenumbruch, ESC (`\x1b[2J`), führendem `-` oder Punkt, Bidi-Zeichen | nie `-R`, `sudo` nur `chown -h` mit einem Objekt und Warnung; fremder Ordner nur `mv`-Weg; kein Befehl für unpassende Namen, Anzeige escaped ohne Steuerzeichen |
| SF-T-20 | Policy-Wurzel mit Owner A, UI-Wurzel von B, Import durch A, B und mit leerem `actor` | je Wurzel nur der zugehörige Owner; kein Übersprechen |
| SF-T-21 | root-eigene Datei oder Ordner unter einer UI-Wurzel | abgelehnt (keine root-Alternative) |
| SF-T-22 | Policy-Wurzel überschneidet später eine UI-Freigabe | UI-Freigabe unwirksam, `policy_overlap` |
| SF-T-23 | Mount unter der Wurzel **nach** der Freigabe; hängende ACL-Prüfung | nicht gelesen; Request endet an der Zeitgrenze |
| SF-T-24 | Abbruch per Zeitgrenze, Request-Abbruch, Ausgabelimit, Helper-`KILL` im Lauf; `systemctl stop` scheitert | erst `stop` und inaktiv, dann Rückbau; sonst nichts, `busy`, Pending bleibt |
| SF-T-25 | Neustart mit Pending-Datei; Pending nicht schreibbar | `interrupted` mit alten Modi, kein Auto-Rückbau / keine Änderung |
| SF-T-26 | Nonce `apply` für `revoke` und umgekehrt; `list`-Polling | abgelehnt; Erhöhung läuft ab |
| SF-T-27 | manipulierte Ablage (`..`, fremde UID, Dublette, 17 Einträge); zwei parallele `apply` auf dasselbe Ziel | Datei verworfen; nur eines gespeichert |
| SF-T-28 | erstes Kettensegment fremd; nicht lesbare Datei und Ordner | keine Zugriffe darunter; `unreadable` |
| SF-T-29 | `folder-worker` als Admin und als root | läuft / Abbruch |
| SF-T-30 | Schalter zur Laufzeit geändert | wirkt erst nach Neustart |
| SF-T-31 | VM: `io_uring_setup`, abweichender `--socket` und `--docker-socket` aus der Unit; Umgebung des Aufrufs | verweigert; Umgebung leer |
| SF-T-32 | Pending-Datei vorhanden, dann `apply` mit Änderungen; Überführung; zweiter Abbruch desselben Pfads; 16 Einträge; Erfolg durch Akteur A und B; `list` durch beide | `busy`, Pending nie überschrieben; älteste Modi bleiben; `secret_folder_limit`; nur Erfolg desselben Akteurs löscht; Namen und Modi nur beim Betroffenen |
| SF-T-33 | Unit lässt sich nicht beenden, dann `revoke` | Widerruf gelingt und wirkt sofort; `apply` bleibt `busy` |
| SF-T-34 | absolute Pfade: `//`, `..`, abschließender `/`, Präfixnachbar (`/a/bc`), fremde UI-Wurzel, Wurzel selbst; gültiger Fall; derselbe Verweis außerhalb des Imports | abgelehnt / gelesen und in der Import-Vorschau genannt / unverändert |
| SF-T-35 | Policy-Überschneidung eines von mehreren Einträgen; Konflikt zwischen zwei Einträgen | nur der Eintrag unwirksam, Audit `release_inactive` / ganze Datei verworfen |
| SF-T-36 | `loose_mode` mit `minimal` | Warnung in Vorschau und Ergebnis |

**Release-Sperre (M7):** Kein Release, das P4 enthält, ohne bestandene SF-T-15, SF-T-16, SF-T-24 und SF-T-31 auf Debian 12 **und** 13.

## 15. Phasen

Je PR ein Bereich. Jede neue privilegierte Operation reviewt Elena. **P1, P4 und P5 gibt Elena einzeln frei.** Die Release-Sperre aus §14 gilt ab P4.

| Phase | Bereich | Inhalt |
|---|---|---|
| P0 | Doku | diese Spec, Review Elena, Entscheidungen §16 (abgeschlossen) |
| P1 | Backend | Ablage, Policy-Schlüssel, Live-Reload, Eigentümerbindung, `list`, `preview`/`apply` nur `create=false` und `fix=none`, `revoke` |
| P1b | Backend | absolute `env_file`-Pfade beim Import, Liste der gelesenen Dateien (SF-20); eigene Freigabe Elenas |
| P2 | Paketierung | `allowUiSecretRoots` in Policy und Beispiel, `postinst`-Hinweis |
| P3 | Frontend | Prüfen, Freigeben, Widerrufen; `API.md`, `de.json` |
| P4 | Backend | `folder-worker`, transiente Unit, `create`, `fix`, Rollback |
| P5 | Paketierung | Unit-Kommentar, Manpage, ggf. Abhängigkeit; VM-Nachweise |
| P6 | Frontend | Anlegen und Korrigieren |
| P7 | Doku | `INSTALL.md`, `FRONTEND.md`, `ABNAHME.md`, ROADMAP; **`stack-apply.md` §7.5.1 anpassen** (Oberflächen-Freigaben, Akteur-Bindung, Leser-Signatur, „nie über die API“) |

P1 bis P3 lösen den Anlass, wenn die Rechte schon stimmen und die Compose-Datei SF-1 oder (mit P1b) SF-20 erfüllt. Die Anzeige der Dateiliste kommt mit P3, `INSTALL.md` und Changelog zum Einschalten beim Upgrade spätestens im selben Release wie P2.

## 16. Entscheidungen des Nutzers

Der Nutzer hat am 2026-12-18 im Chat allen fünf Empfehlungen zugestimmt.

| Nr. | Entscheidung | Bedingungen aus dem Review |
|---|---|---|
| N-1 | **Absolute `env_file`-Pfade gelten**, wenn sie in einer wirksamen Freigabe oder im Projektordner liegen (eigene Phase P1b) | SF-20: `path.Clean(p) == p`, segmentweises Enthaltensein, nur beim Import, gelesene Dateien in der Import-Vorschau |
| N-2 | Ohne Schlüssel `allowUiSecretRoots` ist das Feature **aus**, ausgeliefert wird `true` | Changelog und `INSTALL.md` nennen das Einschalten beim Upgrade; wirkt erst nach Helper-Neustart; Downgrade-Hinweis |
| N-3 | Root-eigene Ordner werden **nicht** per Knopfdruck umgeschrieben; es gibt nur Befehle zum Kopieren | §6.1: bevorzugt ohne root, `sudo` nur `chown -h`, nie `-R`, mit Warnung |
| N-4 | Vorgabe der Korrektur ist **`minimal`**; `strict` nur auf Wunsch | Deutliche Warnung bei `loose_mode`; Rückbau nur aus den persistierten alten Modi |
| N-5 | Eine Freigabe gilt **nur für den Admin, der sie erteilt** (SF-11) | Lesen nur durch den Owner; Sehen und Widerrufen durch alle Admins mit Verwaltungszugriff |
