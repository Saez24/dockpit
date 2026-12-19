# Spezifikation: Secrets-Ordner unter „Stacks“ prüfen, anlegen, korrigieren und freigeben

Status: **von Elena am 2026-12-18 mit Bedingungen freigegeben; B1–B3, M1–M7 eingearbeitet. Nachprüfung: freigegeben mit Restbedingungen (R1, R2, niedrige Punkte), diese sind eingearbeitet.** Verfasst von Lars. Umsetzung: Gregor (Go), Kilian (Angular), Gestaltung Isabel, Texte Jelena, Doku Lukas, Paketierung Lars. Die Entscheidungen des Nutzers (N-1 bis N-5, 2026-12-18) stehen in §16.

**P4-Nachtrag (2026-12-18, Lars): vom Nutzer freigegeben (N-6, §16), von Elena mit Bedingungen freigegeben; H1, M1–M4 und N1–N7 sind eingearbeitet.** Er betrifft Anlegen und Korrigieren (§4.1, §5 bis §15). Die Sperre für `create` und `fix` ist mit Schritt 9 (§15) entfernt (`22907a3`, gemergt mit PR #53); Elenas P4-Freigabe ist erteilt. Noch kein Release, die Release-Sperre (§14) gilt unverändert.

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

Die String-Form ergibt weiter `invalid_value`. Absolute Pfade wirken seit P1b (SF-20) beim Import, wenn sie im Projektordner oder in einer wirksamen Freigabe liegen; sonst ergeben sie `env_file_outside_project`.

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
- Höchstens 4 Freigaben je Admin, 16 insgesamt. Keine Verschachtelung oder Dublette mit anderen Freigaben desselben Admins oder mit Policy-`secretRoots` (`secret_folder_conflict`). Einzige Ausnahme ist SF-21.
- **SF-21 Freigegebenen Ordner korrigieren:** Derselbe Admin (Name **und** UID) darf für **exakt denselben Pfad** erneut `preview`/`apply` ausführen. Die `id` und `createdAt` bleiben, es entsteht kein neuer Eintrag, die Höchstzahlen zählen ihn nicht doppelt. Ist der Ordner freigebbar und die Änderungsliste leer, bleibt es bei `secret_folder_conflict`, außer für diesen Namen, diese UID und diesen Pfad liegt ein `interrupted`-Eintrag vor (§7.5). Ist er nicht freigebbar, liefert die Vorschau die Befunde ohne Nonce. Verschachtelte Pfade bleiben ein Konflikt. Die `id` ist Teil des Plans: Wurde der Eintrag nach der Vorschau widerrufen, legt `apply` ihn **nicht** neu an (`secret_folder_changed`; wurde der Plan schon gesendet, gilt §7.5). Scheitert ein Korrekturlauf, bleibt der bestehende Eintrag unverändert.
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
| `docker.stack.folder.apply` | `confirmNonce`, `confirmName` | Ordner, Rechte, Ablage, Pending- und Interrupted-Datei | verbraucht `secret_folder_apply` |
| `docker.stack.folder.revoke.preview` | `id` (16 Hex) | nichts | gibt Art `secret_folder_revoke` aus |
| `docker.stack.folder.revoke` | `id`, `confirmNonce`, `confirmName` | nur Ablage | verbraucht `secret_folder_revoke` |

- `create` (bool): fehlende Segmente anlegen.
- `fix`: `none` (nur prüfen und freigeben), `minimal` (Schreibrecht für Gruppe/andere entfernen), `strict` (entfernt im Freigabeordner und darin alle Rechte für Gruppe und andere, Eigentümerbits bleiben). Vorgabe `minimal`.
- `confirmName` ist der relative Pfad, exakt wie angezeigt.
- `preview` und `apply` wirken nur im Home des Admins der Erhöhung. `list` zeigt **alle** Einträge, `revoke` darf jeden Eintrag entfernen, jeweils nur mit Verwaltungszugriff (§9). Eine unbekannte `id` ergibt `secret_folder_not_found`.
- `list` liest die Erhöhung mit `elevations.peek` und verlängert sie nicht.
- Nonce: bestehender `NonceStore`, **getrennte Arten** `secret_folder_apply` und `secret_folder_revoke`, gebunden an handelnden Benutzer, Erhöhung und Plan bzw. `id`, 2 Minuten gültig. Eine Nonce der einen Art gilt nie für die andere Operation. Vorschauen laufen durch eine Ratenbegrenzung wie `previewGate`.
- Gleichzeitig läuft höchstens ein `apply` (`busy`). Der Prüf-Slot von `preview` und `apply` gilt **je Admin**, nicht global: Ein hängendes Home blockiert nur seinen Eigentümer. Insgesamt laufen oder hängen höchstens 16 Prüfungen gleichzeitig, darüber `busy`. Vor der ersten Änderung ergibt ein belegter Slot `busy`; die Nachprüfung nach Änderungen (§7.4) wartet innerhalb ihrer Zeitgrenze auf den Slot, damit eine parallele Vorschau keinen Rückbau auslöst. **`revoke` hängt nie am Zustand der transienten Unit, an einer Pending-Datei oder an einem laufenden `apply`.** Er braucht nur die Schreibsperre der Ablage, die `apply` allein für das Speichern hält, nie während eines Laufs oder des Wartens.

Benötigte Rechte: keine neuen Capabilities. Prüfen nutzt das vorhandene lesende `/home` des Helpers, Ändern die transiente Unit (§8).

Vorbedingungen für `create`/`fix`: systemd als PID 1, `/usr/bin/systemd-run`, erreichbarer System-D-Bus, gültige oder fehlende Pending- und Interrupted-Datei (§7.5) sowie zulässige Socket-Pfade (Positivliste): `--socket` und `--docker-socket` sind absolut, bereinigt (`path.Clean(p) == p`) und passen zu `^/[A-Za-z0-9._/-]+$`; das gesperrte Socket-Verzeichnis ist nicht `/` und weder gleich noch Vorfahr von `/home/<admin>` oder `/usr`. Sonst sind Änderungen aus (damit auch bei Leerzeichen und `%`). Fehlt etwas (Unraid, Container ohne systemd), bleiben Prüfen und Freigeben ohne Änderungen nutzbar: `list` und `preview` mit `create=false`, `fix=none` melden `changesUnavailable`; `create` oder `fix` ergeben `secret_folders_unavailable` mit `changesUnavailable`.

## 6. Prüfen (nur lesend, im Helper)

**SF-14** Alle Zugriffe über Deskriptoren: `/home/<name>` öffnen, darunter `openat2` mit `RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_XDEV | RESOLVE_NO_MAGICLINKS`, Verzeichnisse zunächst `O_PATH`. Keine Pfadoperation nach der Prüfung. `/` und `/home` werden wie in der Vertrauensregel geprüft. `openat2` wird als roher Syscall aufgerufen (keine neue Abhängigkeit, `CGO_ENABLED` des Helpers unverändert). Ohne `openat2` (Kernel < 5.6 oder durch Filter gesperrt) gibt es keinen Ersatzweg: fail closed.

**Grenzen:** im Ordner höchstens 4 Ebenen und 200 Einträge, Zeitgrenze 5 s, ein Lauf je Admin. Ist der Baum größer (Ebenen oder Einträge), meldet die Prüfung `tree_too_large`: **gar keine Änderungen** (weder im Ordner noch in der Kette, auch kein `mkdir`); die Freigabe ohne Änderungen bleibt möglich, wenn die Kette stimmt. Die zweite Art von `tree_too_large` (Änderungsliste über ihrer Grenze) ist dagegen nicht `releasable` (SF-23).

**SF-15** Beim **ersten Kettensegment, das nicht dem Admin gehört** (ab `/home/<name>`), bricht die Prüfung ab: Darunter wird nichts mehr geöffnet, abgefragt oder gemeldet. Im Ordner steigt sie in fremde Verzeichnisse nicht ab und listet ihren Inhalt nicht (kein Confused Deputy).

| Befund | Bedeutung | Blockiert Freigabe | Korrigierbar |
|---|---|---|---|
| `missing` | Ordner fehlt | ja | mit `create` |
| `group_or_other_writable` | Schreibrecht für g/o (Home, Kette, Ordner, Datei) | ja | `minimal`, `strict` |
| `loose_mode` | lesbar für g/o | nein | nur `strict` |
| `foreign_owner` | gehört nicht dem Admin (auch root) | ja in der Kette und für Ordner und Env-Dateien darin | **nein** |
| `acl_present` | ACL-Attribut (access oder default) | ja, wenn Schreibrecht; ja bei `mkdir` unter einem Elternordner mit Default-ACL | **nein** |
| `symlink` | Symlink in der Kette | ja | **nein** |
| `symlink_entry` | Symlink als Eintrag im Ordner | nein (wird nie gelesen) | **nein** |
| `hardlinked` | Datei mit `Nlink > 1` | nein (wird nie gelesen) | **nein** |
| `mount_boundary` | Mountpunkt unterhalb des Homes | ja (Kette), sonst nein | **nein** |
| `special_file` | FIFO, Socket, Gerät | nein | **nein** |
| `unreadable` | dem Eigentümer fehlt Lese- oder Suchrecht, oder das Öffnen scheitert | ja in der Kette, sonst nein | **nein** |
| `name_unsupported` | Name im Ordner passt nicht zur Segment-Regex (z. B. `.env`) | nein | Modus ja, aber ohne kopierbaren Befehl |
| `policy_overlap` | Überschneidung mit einer Policy-`secretRoot` | ja | **nein** |
| `special_bits` | setuid, setgid oder Sticky gesetzt und eine Korrektur nötig; oder `mkdir` unter einem setgid-Elternordner | wie der Anlass; bei `mkdir` ja | **nein** |
| `system_untrusted` | `/` oder `/home` verletzt die Regel | ja | **nein** |
| `contains_compose_files` | Compose-Projekte unter dem Ordner | nein, Warnung: Nachbarordner sind über `../` lesbar | nein |

**SF-22** Ein Objekt mit setuid, setgid oder Sticky wird **nie** geändert. `preview` blockiert außerdem jedes `mkdir`, dessen nächster vorhandener Elternordner setgid oder eine Default-ACL trägt, weil der neue Ordner beides erbt. Dafür gibt es keine neuen Befundcodes (`special_bits`, `acl_present`, jeweils am Elternordner).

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
  -p SystemCallErrorNumber=EPERM \
  -p UMask=0077 -p TasksMax=32 -p MemoryMax=128M \
  -p RuntimeMaxSec=10 -p TimeoutStopSec=3 \
  -- /usr/bin/dockpit-helper folder-worker
```

- `<admin>` ist der nach SF-9 geprüfte Name, sonst ist nichts variabel. Ein abweichender Docker-Socket (`--docker-socket`) **und ein abweichender Helper-Socket (`--socket`)** samt dessen Verzeichnis kommen ebenfalls in `InaccessiblePaths`; die Werte stammen aus der Konfiguration des Helpers, nie aus einem Request (Positivliste §5). Ein **Golden-Test** hält die vollständige argv fest.
- **`User=` übernimmt die Zusatzgruppen des Admins**, womöglich `docker`. Deshalb sind Docker- und Helper-Socket unzugänglich und `AF_UNIX` gesperrt. Beides ist Pflicht und wird getestet. `@aio` sperrt auch `io_uring`, über das sich Sockets an `RestrictAddressFamilies` vorbei öffnen ließen.
- **Die Sandbox ist nur Tiefenverteidigung.** Die Unit läuft als der Admin, der ohnehin mehr darf. Sicherheitsgrenze sind Katalog, Parameterprüfung und die eigene Nachprüfung des Helpers.
- Der Aufruf erfolgt mit **leerer Umgebung** (`cmd.Env = []string{}`), auch für `systemctl`. Für beide ist `cmd.WaitDelay` (1 s) gesetzt, damit ein offen gehaltener Ausgabekanal `Wait` nicht festhält. Ausgabe begrenzt: stdout höchstens die `ready`-Zeile plus eine Ergebniszeile (Worker-Protokoll unten), stderr höchstens 4 KiB; Überschreitung bricht den Lauf ab (§7.6). Auch dann wird stdout bis EOF gelesen und verworfen, bevor die Unit als inaktiv gilt. Die Leser begrenzen die Zeit nicht selbst, sie brauchen eine Zeitgrenze von außen.
- Der feste Unit-Name verhindert parallele Läufe.
- **`RestrictAddressFamilies=` (leerer Wert) sperrt alle Socket-Familien.** `none` gilt nur in Unit-Dateien; `systemd-run -p` lehnt den Wert mit `Invalid argument` ab (Vorprobe Debian 13, systemd 257). In Unit-Dateien hebt der leere Wert die Einschränkung dagegen auf; dort `none` verwenden.
- **`RestrictSUIDSGID=` wird bewusst nicht gesetzt.** Sein Filter sperrt `openat2` vollständig mit `ENOSYS`, und der Worker hat dafür keinen Ersatz (SF-14). Gemessen auf Debian 13; im Quelltext von systemd 252 steht dieselbe Sperre. Verzicht: siehe §13.
- Vorprobe des Nutzers am 2026-12-18: Debian 13 bestanden. **Debian 12 (systemd 252) ist ungeprüft** (keine VM vorhanden, für P4 vorerst ausgenommen, §14), das gilt auch für den leeren Wert oben. Fedora/Arch: gleiche Aufrufe, VM nicht geprüft.
- Debian 13 (Vorprobe): `systemd-run --wait --pipe` gelingt aus der gehärteten Helper-Unit ohne Änderung; `dbus` war installiert. Entscheidung (P5): `Recommends: default-dbus-system-bus | dbus-system-bus`, kein `Depends`. Ohne System-D-Bus bleiben Prüfen und Freigeben nutzbar, Anlegen und Korrigieren nicht (§5).
- Verhalten von `systemd-run` und `systemctl` (Debian 13): Ein fehlendes Programm endet mit Exit 1, nicht 203. Ein zweiter Start desselben Unit-Namens wird abgelehnt. Bei einer nicht geladenen Unit meldet `show` `ActiveState=inactive` (Exit 0), `stop` endet mit Exit 5; dieser Exit 5 ist kein Fehler, solange `show` die Inaktivität bestätigt und stdout EOF hat (§7.6).

**Worker-Protokoll (SF-16).** Der Worker meldet zuerst eine Zeile `ready` auf stdout. **Erst danach** schickt der Helper den Plan als JSON über stdin (höchstens 64 KiB; Felder `user`, `uid`, `path`, `rollback`, `changes`) und schließt stdin; das Ergebnis kommt über stdout und ist genau eine von drei festen Zeilen: `{"result":"ok"}`, `{"result":"changed"}` oder `{"result":"failed"}`, ohne Namen. Nie über Argumente oder Umgebung. Kommt `ready` nicht oder bricht der Lauf vorher ab, wird kein Plan gesendet; ein Worker ohne vollständigen Plan ändert nichts. Das schließt den Start-Wettlauf, bei dem ein `stop` eine noch nicht angelegte Unit trifft. Namen im Plan sind Base64 der rohen Bytes (Dateinamen müssen kein UTF-8 sein). `folder-worker` wird in `main` **vor** der bestehenden `euid == 0`-Prüfung der Unterbefehle (`cli`) verzweigt, sonst ließe er sich nicht als Admin starten. Er bricht seinerseits ab, wenn `euid == 0` oder die UID nicht zum Plan passt, und läuft mit `GOMAXPROCS=1`. **Seine Ausgabe gilt als nicht vertrauenswürdig** (andere Prozesse des Admins können ihn beeinflussen): begrenzt und nur bytegenau mit den festen Zeilen verglichen, nie in Logs durchgereicht, und der Helper prüft den Endzustand selbst (§7.4).

### 7.3 Was korrigiert wird und was nicht

**Korrigiert**, jeweils nur Modusbits entfernen:

- Home und Kettenverzeichnisse: nur `g-w,o-w`, auch bei `strict`. Ein Leserecht oberhalb des Ordners wird nie entzogen.
- Freigabeordner und darunter: `minimal` entfernt `g-w,o-w`; `strict` zusätzlich alle g/o-Bits.
- Nur reguläre Dateien und Verzeichnisse, die dem Admin gehören, ohne ACL, ohne setuid/setgid/Sticky (SF-22), `Nlink == 1` (Dateien), ohne Mountgrenze, innerhalb der Grenzen aus §6.

**Bewusst nicht korrigiert:**

- Nicht lesbare Objekte (`unreadable`).
- **Eigentümer.** Root-eigene Ordner (oft von Docker als Bind-Ziel angelegt) brauchen root; die Vorschau zeigt nur den Befehl (N-3).
- ACLs, Symlinks, Hardlinks, Spezialdateien, Objekte mit setuid/setgid/Sticky.
- Fehlende Rechte des Eigentümers werden nicht ergänzt: kein `mkdir` unter einem Elternordner ohne `u+w`.
- Nicht listbare Ordner werden nie geändert.
- `/`, `/home`, alles außerhalb des eigenen Homes, Geschwisterordner.

**Warnung `loose_mode`.** Sie richtet sich nach dem Zustand **nach** den Änderungen, auch bei `minimal` (z. B. `0664` → `0644`), und entfällt, wenn `strict` alle Rechte für Gruppe und andere entzieht. Bleibt etwas lesbar, steht in Vorschau und Ergebnis eine deutliche Warnung: Die genannten Dateien bleiben für andere Benutzer des Servers **lesbar**, soweit die Verzeichnisrechte darüber das zulassen; `strict` entzieht das (N-4).

`strict` kann Container stören, die Dateien aus dem Ordner per Bind als andere UID lesen. Diesen Hinweis zeigt die Oberfläche als festen Text, der Helper liefert dafür **keinen Warncode** (Pflicht für P6, §12).

**`mkdir` nur bei `ENOENT`.** Der Befund `missing` steht in `chain.go` auch für „dort liegt eine Datei“ und `ENOTDIR`. Der Planer plant ein `mkdir` nur, wenn das Öffnen des Segments `ENOENT` ergibt; in den anderen Fällen gibt es keine Änderung und keine Nonce mit `create`.

**SF-23 Änderungsliste, `releasable` und Nonce.** Mit `create`/`fix` ist `releasable` wahr, wenn nach Ausführung **aller** gelisteten Änderungen kein blockierender Befund bliebe. Die Liste ist vollständig oder sie ist nicht ausführbar: höchstens 200 Änderungen, Name je Objekt höchstens 2048 Byte (roh **und** in der escapten Anzeigeform), Plan höchstens 64 KiB, und `changes` samt `commands` (später `applied`, `undoCommands`) passen in die Antwortgrenze von 256 KiB (die Befundliste wird dafür zuerst gekürzt). Sonst Befund `tree_too_large`: **nicht `releasable`, keine Änderungen, keine Nonce** (anders als beim zu großen Baum, §6). Nichts wird stillschweigend abgeschnitten.

`preview` darf `changes[]` und `commands[]` auch ohne `releasable` liefern. Sie sind dann rein informativ und haben keine Nonce; die Oberfläche kennzeichnet sie als nicht ausführbar (P6).

Die Nonce bindet Akteur, UID, Pfad, `dev`/`ino` des Ordners, `create`, `fix`, die `id` einer bestehenden Freigabe (SF-21), die ganze Änderungsliste (je Objekt `op`, Name, `dev`, `ino`, alter und neuer Modus; je `mkdir` stattdessen `dev`, `ino` und Modus des **nächsten vorhandenen Elternordners**) und Existenz und Inhalt des `interrupted`-Eintrags dieses Akteurs (Name und UID) für den Pfad. `apply` prüft neu und bildet die Liste neu; jede Abweichung ergibt `secret_folder_changed`.

### 7.4 Ablauf von `apply`

1. Nonce verbrauchen, `confirmName`, Konto (SF-9) und Schalter prüfen. Audit `apply_start`. Ordner neu prüfen, Änderungsliste neu bilden und mit der Nonce vergleichen (SF-23). Bei Änderungen zusätzlich: keine Pending-Datei (sonst `busy`; die Inaktivität einer früheren Unit wird dabei erneut geprüft, §7.6), Platz in `interrupted` (§7.5, sonst `secret_folder_limit`).
2. **Plan persistieren (nur bei Änderungen), vor jeder Änderung:** `/var/lib/dockpit-helper/secret-folder-pending.json` (§7.5). Scheitert das Schreiben, ändert sich nichts (`secret_folder_apply_failed`, `rolledBack: true`, Grund `pending_failed`). Auch ein nicht gesichertes Schreiben (`errNotDurable`) ist ein Fehlschlag; die Datei wird wieder entfernt.
3. Worker (nur bei Änderungen, Protokoll §7.2). Er öffnet jedes Ziel erneut wie in SF-14 und vergleicht mit dem Plan: `dev`, `ino`, UID, Modus und Typ (Kette und Ordner: Verzeichnis; darunter Verzeichnis oder reguläre Datei mit `Nlink == 1`); je `mkdir` auch `dev`, `ino` und Modus des nächsten vorhandenen Elternordners, und das Ziel muss mit `ENOENT` fehlen. **Vor** der ersten Änderung muss alles passen, sonst `secret_folder_changed`. Anlegen mit `mkdirat` (Modus `0700`, „existiert schon“ ist eine Abweichung), Ändern mit `fchmod` auf dem geprüften Deskriptor (`O_NOFOLLOW | O_NONBLOCK`), von unten nach oben für Bestandsobjekte. Danach `fstat` und `fsync` der Elternverzeichnisse.
4. **Nachprüfung** durch den Helper, lesend und als root: die **volle** Prüfung aus §6 (Konto, Kette, Inhalt, ACL, Policy) muss `releasable` ergeben, und **jedes Objekt des Plans** wird geöffnet und per `fstat` verglichen: Bestandsobjekte mit gleichem `dev`/`ino`/UID und dem neuen Modus, neue Ordner als Verzeichnis des Admins mit `0700` und **ohne ACL** (sonst Rückbau), und je `mkdir` der nächste vorher vorhandene Elternordner mit gleichem `dev`/`ino` und dem erwarteten Modus (dem neuen, wenn er selbst im Plan steht). Ergibt die Nachprüfung nach Änderungen `tree_too_large`, gilt sie als nicht bestanden.
5. Erst wenn sie besteht: unter der Schreibsperre Konflikte, Höchstzahlen und bei SF-21 den Fortbestand der `id` erneut prüfen, Eintrag speichern (bei SF-21 wird nicht geschrieben; maßgeblich ist der Stand der Ablage unter ihrer Sperre), Schnappschuss neu laden. Danach die Pending-Datei löschen und einen `interrupted`-Eintrag dieses Akteurs (Name und UID) für diesen Pfad entfernen. Audit `apply` mit Ergebnis.

Bei leerer Änderungsliste entfallen Schritte 2 und 3 sowie der Vergleich der Planobjekte.

**Fehlschlag nach Senden des Plans.** Sobald der Plan an den Worker gesendet ist, gilt **jeder** Fehlschlag in Schritt 3 bis 5 als möglicherweise geändert, unabhängig von der Meldung des Workers. Es gilt §7.5. Fehler davor behalten ihren eigenen Code. Die Meldung des Workers allein (`failed`, `changed`) ist auch kein Fehlschlag: Es entscheidet die eigene vollständige Nachprüfung (Schritt 4). Scheitert der Lauf, bevor der Plan gesendet wurde, löscht der Helper die Pending-Datei, sobald die Unit inaktiv ist; es entsteht kein `interrupted`-Eintrag. Nach einem Helper-Neustart ist unbekannt, ob der Plan gesendet war, dort bleibt es bei der Überführung (§7.5).

### 7.5 Rollback, Pending- und Interrupted-Datei

**Dateien.** Beide liegen in `/var/lib/dockpit-helper` (`root:root 0600`), werden wie die Ablage geprüft (§4.1), strikt dekodiert, beim Laden vollständig validiert und atomar mit `fsync` geschrieben. Beide tragen `version: 1`; Zeiten sind UTC, auf Sekunden. `since` wird nicht gespeichert, es ist der älteste Objektzeitpunkt. Gelesen werden sie **nur beim Start des Helpers**; eine abgelehnte Datei bleibt bis zum Neustart abgelehnt.

- `secret-folder-pending.json`, höchstens 128 KiB: Akteur, UID, Pfad, Zeitpunkt und je Objekt `op`, `name` (Base64, relativ zum Home), `dev`, `ino`, **alter Modus**, neuer Modus; bei `mkdir` statt `dev`/`ino`/altem Modus `dev`, `ino` und Modus des nächsten vorhandenen Elternordners. Der Inhalt muss ein gültiger Worker-Plan sein (§7.2: Reihenfolge, höchstens 64 KiB).
- `secret-folder-interrupted.json`, höchstens 8 MiB (16 × 4 × 128 KiB): Liste solcher Datensätze mit Schlüssel **Name + UID + Pfad**, jeder Datensatz (auch zusammengeführt) höchstens 128 KiB kodiert und 200 Objekte, jedes Objekt mit eigenem Zeitpunkt. Die Zahl der UIDs ist nicht begrenzt; die Dateigrenze setzt die Platzprüfung durch.
- Validiert werden auch die Inhalte: Name relativ und bereinigt, ohne `..`, in Kette oder Ordner; `mkdir` nur in der Kette bis einschließlich Freigabeordner, nie darunter; neuer Modus entzieht nur Bits; bei `chmod` keine setuid/setgid/Sticky-Bits im alten und neuen Modus; bei `mkdir` keine im neuen Modus, der Elternmodus darf Sticky oder setuid tragen, nie setgid; Höchstzahlen.
- **Ungültige Datei:** nur **Änderungen** sind aus (`changesUnavailable`), Prüfen, Freigeben ohne Änderungen, Liste, Widerruf und Importe laufen weiter. Die Datei wird **nie überschrieben** oder gelöscht. Log und Audit `store_rejected` mit Grund `pending_invalid` bzw. `interrupted_invalid`.

**Rückbau.**

- Nach einem Fehlschlag nach Senden des Plans (§7.4) stellt ein zweiter Worker-Lauf aus dem persistierten Plan die alten Modi wieder her (nur bei unveränderter Identität und erwartetem neuen Modus; `Nlink` wird dabei nicht geprüft, beim Elternordner eines `mkdir` nur `dev`/`ino`) und entfernt neue Ordner (`unlinkat` mit `AT_REMOVEDIR`), **nur** wenn es ein Verzeichnis des Admins ist, leer und mit Modus **genau** `0700`. Das ist die einzige Ausnahme zu SF-6. Er startet erst, wenn die Unit nachweislich inaktiv ist (§7.6), und läuft unter einem eigenen Context mit **eigener Frist von 17 s**, nicht unter dem des Requests oder dem Rest des Vorwärtsbudgets.
- **Danach prüft der Helper jedes Planobjekt selbst per `fstat`.** Alter Zustand heißt: Bestandsobjekt mit gleichem `dev`/`ino`/UID und altem Modus; neuer Ordner nicht vorhanden (`ENOENT`).
- **Alle im alten Zustand:** Pending-Datei löschen, **kein** `interrupted`-Eintrag. Die Antwort trägt den Code der Ursache: `secret_folder_changed`, sonst `500 secret_folder_apply_failed` mit `rolledBack: true`.
- **Andernfalls, auch wenn die Ursache Widerruf, Konflikt oder Höchstzahl war: immer** `500 secret_folder_apply_failed` mit `rolledBack: false` und `undoCommands[]` (Regeln aus §6.1); es gibt **keinen** eigenen Fehlercode. Audit-Grund `rollback_failed`. Die Pending-Datei bleibt, bis sie überführt ist.
- **Kein neues `apply` mit Änderungen, solange eine Pending-Datei existiert.** Sie wird nie überschrieben. Sobald die Unit nachweislich inaktiv ist (§7.6) und kein Lauf sie mehr bearbeitet (nach gescheitertem Rückbau, Abbruch, Absturz oder Neustart), überführt der Helper sie nach `interrupted`; erst dann ist wieder ein solches `apply` möglich. Bis dahin `busy`. Beim Start geschieht das asynchron und verzögert den Helper-Socket nicht. Die Überführung schreibt **zuerst** `interrupted` samt `fsync` und löscht **dann** die Pending-Datei; scheitert das Schreiben (auch `errNotDurable`), bleibt Pending. Ein Absturz dazwischen führt nur zu einer erneuten, wirkungsgleichen Zusammenführung.
- **Nach einem Absturz oder Neustart** gibt es **keinen** automatischen Rückbau. Die Freigabe **kann** schon gespeichert sein (Absturz zwischen Speichern und Löschen der Pending-Datei); der Eintrag bleibt, `interrupted` wird trotzdem angelegt. Das Audit enthält `apply_interrupted`.

**`interrupted`.**

- **Höchstens 4 Einträge je UID** (gezählt nach UID, auch verwaiste). Gibt es den Schlüssel Name + UID + Pfad schon, wird zusammengeführt: Schlüssel je Objekt ist sein `name`. Ein vorhandener Objektdatensatz bleibt **vollständig** erhalten (`op`, `dev`, `ino`, alter und neuer Modus, Zeitpunkt, bei `mkdir` die Elternangaben), nur neue Namen kommen hinzu. `since` ist der älteste Zeitpunkt. Jedes Ergebnis einer Zusammenführung besteht die Ladeprüfung.
- Vor der ersten Änderung (§7.4 Schritt 1) wird geprüft, dass der Plan nach einem Abbruch noch Platz findet: ein vorhandener Schlüssel oder weniger als 4 Einträge dieser UID; gerechnet mit der **kodierten Größe nach Zusammenführung** höchstens 200 Objekte und 128 KiB je Datensatz und höchstens 8 MiB für die Datei. Sonst `secret_folder_limit`. So geht nie ein Eintrag verloren.
- **Keine Verwerfen-Operation.** Ein Eintrag wird **nur** gelöscht, wenn **derselbe Akteur** (Name **und** UID) für denselben Pfad erfolgreich `apply` ausführt, mit oder ohne Änderungen (SF-21). Die Vorschau meldet dann die Warnung `interrupted_cleared`, und die Bestätigung sagt, dass der Eintrag samt Rücksetzbefehlen entfällt; die Nonce bindet Existenz und Inhalt des Eintrags (SF-23). Widerruf und `apply` anderer Admins lassen ihn stehen.
- Anzeigen, Zusammenführen, Löschen und die Ausnahme aus SF-21 verlangen **Name und UID**. `list` zeigt die Einträge **nur dem betroffenen Admin** (Form §10.1); andere sehen davon nichts.
- Nach Erfolg nimmt Dockpit Änderungen nicht selbst zurück. Die Ergebnisansicht zeigt die alten Modi als `chmod`-Befehle (`undoCommands[]`), neue Ordner als `rmdir`.

### 7.6 Abbruch und Zeitgrenzen (SF-19)

Das Ende von `systemd-run` beendet die Unit **nicht**. Bei jedem Abbruch (Zeitgrenze, abgebrochener Request, Ausgabelimit, Fehler von `systemd-run`, Start des Helpers mit Pending-Datei) gilt:

1. `/usr/bin/systemctl --no-ask-password stop dockpit-folder.service` (eigener Context, nicht der des Requests).
2. Warten, bis die Unit nachweislich inaktiv ist: **EOF auf stdout** des Laufs **und** `systemctl show -p ActiveState` = `inactive`, `failed` oder Unit unbekannt. Ein von `WaitDelay` geschlossener Kanal ist kein EOF. Nach einem Neustart des Helpers gibt es keinen Kanal mehr; dann entscheidet `ActiveState` (ein nicht gesendeter Plan ändert nichts, §7.2).
3. **Vorher geschieht nichts:** keine Nachprüfung, kein Rückbau, kein Speichern, keine Freigabe der Sperre.

Auch ein regulär beendeter Lauf zählt erst nach EOF auf stdout als inaktiv. Ein nicht festgestellter Zustand wird beim nächsten `apply` erneut geprüft. Lässt sich die Inaktivität nicht feststellen, antwortet der Helper `secret_folder_apply_failed` mit `rolledBack: false` und `undoCommands[]`, behält die Pending-Datei und nimmt kein weiteres `apply` an (`busy`), bis die Unit inaktiv ist. **Die Sperre gilt nur für `apply`**; `revoke`, `list` und die Importe bleiben nutzbar.

| Grenze | Wert |
|---|---|
| `RuntimeMaxSec` / `TimeoutStopSec` der Unit | 10 s / 3 s |
| Warten des Helpers auf `ready`, Ergebnis und Ende von `systemd-run` zusammen | 12 s |
| Warten auf inaktiv (samt `stop` und EOF) | 5 s |
| Prüfung vorher / nachher | je 5 s |
| Gesamtbudget `apply` im Helper | höchstens 45 s: Vorwärtslauf höchstens 28 s, Rückbau **eigene Frist 17 s** |
| Client-Zeitgrenze von `dockpitd` für `apply` | ca. 55 s (eigener Wert, nicht die 30 s der übrigen Ordner-Routen) |
| `WriteTimeout` von `dockpitd` und Helper | 60 s |

Die Unit endet von selbst spätestens nach 13 s; der Helper verlässt sich darauf nicht, sondern verlangt den Nachweis. Ordnung der Zeitgrenzen: `RuntimeMaxSec` < Wartezeit des Helpers; Gesamtbudget (45 s) < Client-Zeitgrenze (55 s) < `WriteTimeout` von `dockpitd` (60 s); Gesamtbudget < `ShutdownGrace` des Helpers (56 s) < `ServerWriteTimeout` (60 s) < `TimeoutStopSec=70s`. Stoppt `dockpitd` während eines `apply`, bricht für den Helper der Request ab: Es gilt der Abbruchweg oben. Das Ergebnis steht dann **nur im Helper-Audit**.

## 8. systemd-Unit und Paket

**SF-17** `dockpit-helper.service` bleibt unverändert: `ProtectHome=tmpfs`, `BindReadOnlyPaths=-/home`, gleiche Capabilities. `/home` wird für den Helper **nicht** schreibbar. Neue Dateien sind über das Read-only-Bind sichtbar.

Die Lockerung liegt woanders und braucht Elenas Freigabe: Der Helper darf erstmals eine transiente Unit starten. Seine Sandbox begrenzt ihn dann nicht mehr; die Sicherheitsgrenze sind Operationskatalog und Parameterprüfung. Die Unit erhält dazu einen Kommentar. `systemd-analyze security` für `dockpit-helper.service` (Vergleich vorher/nachher) und für die laufende `dockpit-folder.service` auf der Debian-13-VM festhalten (Debian 12 nachholen, §14); Zielwert für die transiente Unit höchstens 3,0.

Paket: Unterbefehl `folder-worker` in der Manpage, `allowUiSecretRoots` in ausgelieferter Policy und Beispiel, Hinweis im `postinst`, gegebenenfalls Abhängigkeit (§7.2). Keine neuen Conffiles. Pending- und Interrupted-Datei liegen im `StateDirectory` und entfallen mit `apt purge`.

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

Element von `interrupted[]` (höchstens 4): `{path, since, changes:[{op,entry,from,to,command}], truncated}`. **Ohne `dev`, `ino` und UID.** Die Einträge stehen ältester zuerst. `changes` hat die Reihenfolge des Zurücksetzens: erst `chmod`, dann `rmdir` von unten nach oben. `entry` ist wie bei `findings` dargestellt (außerhalb der Segment-Regex escaped, dann `command` leer). `to` ist der geplante Modus, `from` der alte, bei `mkdir` leer; `command` setzt den alten Zustand zurück, bei `mkdir` ist es `rmdir`. Die ganze Liste ist höchstens 128 KiB groß, geteilt durch die Zahl der Einträge (ein einzelner Eintrag darf alles nutzen); passt ein Eintrag nicht in seinen Anteil, wird sein `changes` gekürzt und `truncated: true` gesetzt. Die `undoCommands[]` eines Laufs haben dieselbe Reihenfolge.

`preview` liefert: `path`, `findings[]` (`code`, relativer `entry`, `mode`, `manualCommand`), `changes[]` (`op` `mkdir`|`chmod`, `entry`, `from`, `to`), `commands[]`, `warnings[]` (neu: `interrupted_cleared`, §7.5), `releasable`, `confirmNonce`, `expiresAt`. Ohne `releasable` gibt es keine Nonce. Höchstens 200 Befunde und 200 Änderungen; Befunde dürfen gekürzt werden, Änderungen nie (SF-23). Namen außerhalb der Segment-Regex kommen escaped mit `name_unsupported` und ohne Befehl (§6.1). `commands` sind gleichwertige, korrekt gequotete Befehle zur Anzeige (`mkdir -m 0700 -- '…'`, `chmod 0700 -- '…'`) plus der Ablageeintrag; ausgeführt werden Systemaufrufe, keine Shell.

`apply` liefert `200` mit `folder`, `applied[]`, `undoCommands[]`, `warnings[]`, `create`, `fix`; `revoke` liefert `204`. Die Fehlerantwort `secret_folder_apply_failed` trägt `rolledBack`, `create`, `fix` und bei `rolledBack: false` auch `undoCommands[]`. `create` und `fix` kommen vom Helper, weil `dockpitd` sie beim `apply` sonst nicht kennt (§11). `dockpitd` projiziert alle diese Felder nach festen Formen und Grenzen.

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
| 500 | `secret_folder_apply_failed` | Änderung oder Rückbau gescheitert, Felder `rolledBack`, `undoCommands` |
| 503 | `secret_folders_disabled` | Schalter aus |
| 503 | `secret_folders_unavailable` | Ablage, Policy oder systemd nicht nutzbar |

Nach Senden des Plans bestimmt der festgestellte Zustand den Code (§7.5): Bleibt etwas vom alten Zustand abweichend, ist es immer `500 secret_folder_apply_failed` mit `rolledBack: false`, nie `secret_folder_changed`, `secret_folder_conflict` oder `secret_folder_limit`.

Clients erhalten nie Fehlertexte aus dem Worker oder aus Systemaufrufen.

Der i18n-Test prüft jeden Code aus `API.md` gegen `de.json`. Die `API.md`-Einträge kommen deshalb mit dem Frontend-PR.

## 11. Audit

Ereignisse `docker_stack_folder_{preview,apply_start,apply,revoke_preview,revoke,denied}` im Helper und in `dockpitd`: Benutzer, Ergebnis, `request_id`, relativer Pfad, `id`, `create`, `fix`, Anzahl angelegter und geänderter Objekte, Befundcodes, `rolled_back`. Zusätzlich:

- `owner` und `owner_uid` des betroffenen Eintrags (bei Widerruf durch einen anderen Admin verschieden von `user`).
- `apply`: `outcome`, Abbruchgrund als fester Code (`timeout`, `canceled`, `output_limit`, `unit_error`, `changed`, `verify_failed`, `store_failed`, `pending_failed`, `rollback_failed`), `rolled_back`, `unit_stopped`. Scheitert der Rückbau, ist der Grund `rollback_failed`; die erste Ursache steht im Helper-Log. `dockpitd` übernimmt `create`, `fix`, die Anzahlen und `rolled_back` aus der Antwort des Helpers; sein `apply_start` entsteht vor dem Aufruf und enthält sie nicht.
- Bei einem Fehlschlag stehen die Anzahlen und der Abbruchgrund **nur im Helper-Audit**; die Fehlerantwort trägt sie nicht, `dockpitd` protokolliert dort `create`, `fix` und `rolled_back`. Zugeordnet werden beide Einträge über `request_id`. Die Anzahlen nennen, was der Lauf anlegen und ändern sollte; ohne gesendeten Plan sind sie 0.
- **Abgelehnte Antwort des Helpers:** Kann `dockpitd` eine Antwort einer Ordner-Route nicht lesen oder besteht sie die Projektion nicht (Erfolg oder Fehler), ist das Ereignis `outcome: failed` mit Grund `answer_rejected`; die Operation kann trotzdem gewirkt haben. Verworfene `undoCommands[]` tragen denselben Grund. Bei `list` entsteht dafür `docker_stack_folder_denied`, weil `list` kein eigenes Ereignis hat. Der Text der Antwort, insbesondere ein Befehl, wird nicht protokolliert. Bei `apply` nennt das `dockpitd`-Ereignis dann als Pfad das `confirmName` der Anfrage (nur die Form geprüft, vom Helper nicht bestätigt). Ausnahme `revoke`: Ist nur die Owner-Angabe zu einem gelungenen Widerruf ungültig oder fehlt sie, bleibt es bei `204` und `outcome: success`; das Ereignis trägt `answer_rejected` ohne `owner` und `owner_uid`, und `dockpitd` warnt im Log ohne den Wert. Den Pfad nennt ein gelungener Widerruf immer aus `confirmName`, wenn die Form gültig ist; das `204` belegt, dass es zum gespeicherten Pfad passt.
- Eigene Ereignisse `apply_interrupted` (bei jeder Überführung nach `interrupted`) und `store_rejected` (beim Start; Gründe `pending_invalid`, `interrupted_invalid` für §7.5).
- `release_inactive` (Freigabe zur Laufzeit unwirksam): `id`, `owner`, `owner_uid`, fester Grund (`switch_off`, `account`, `uid_changed`, `policy_overlap`, `untrusted_owner`, `untrusted_mode`, `acl`, `mount_boundary`, `missing`, `timeout`). Ausgelöst, wenn ein Import oder der Start einen gespeicherten Eintrag verwirft, höchstens einmal je Eintrag und Import; `list`-Polling erzeugt keines.
- `stack_import`: Anzahl der aus Oberflächen-Freigaben gelesenen Dateien und deren Ordner-`id`, kein Dateipfad darüber hinaus. `env_files_ui` und `env_folder_ids` stehen nur im Helper-Audit. Maßgeblich ist die Quelle: Über den Projektordner gelesene Dateien erscheinen in `env_files` mit relativem Namen, auch wenn sie in einem freigegebenen Ordner liegen.
- **Einheitliches Ereignisschema:** Nicht zutreffende Felder bleiben leer. `rolled_back`, `create`, `fix` und die Zähler sind nur bei `apply` aussagekräftig (`rolled_back: false` bei `denied` oder `preview` heißt nicht „Rückbau gescheitert“).
- `apply_start` in `dockpitd` trägt keinen Pfad (`confirmName` ist dort ungeprüft; Zuordnung über `request_id`).
- `apply_interrupted` trägt kein `request_id`, `create` und `fix` (die Pending-Datei speichert sie nicht). `id` stammt aus der Ablage, falls ein Eintrag passt; `nameRelease` vergleicht Name und Pfad, nicht die UID.
- Ein SF-21-Fehlschlag nach einem Widerruf hat keine `id`.
- Bei einem Fehlschlag fehlen `id`, `owner` und `owner_uid` in `dockpitd`; maßgeblich ist das Helper-Audit.

Keine Dateinamen aus dem Ordner, keine Inhalte, keine Befehlsausgaben. Größen begrenzt wie bei `AuditEvent.Bound`.

## 12. Oberfläche (Kurzfassung, Details Isabel, Jelena, Kilian)

- Unter „Stacks“ ein Bereich **„Secrets-Ordner“** mit der Liste der Freigaben, Status und „Freigabe entfernen“.
- „Ordner hinzufügen“: Feld mit festem Präfix `/home/<admin>/`, Schalter „Fehlende Ordner anlegen“, Auswahl der Korrektur (Vorgabe „Nur unsichere Schreibrechte entfernen“), dann „Prüfen“.
- Liste mit allen Einträgen samt Owner; fremde sind als solche gekennzeichnet und widerrufbar.
- Ergebnis: Befunde als Text mit Symbol (nie nur Farbe), Änderungen alt → neu, Befehle, manuelle Befehle zum Kopieren, Warnungen. „Freigeben“ öffnet die Namensbestätigung.
- Import-Ergebnis mit der Liste der gelesenen Env-Dateien (SF-20).
- Deutliche Warnung bei `loose_mode` (§7.3).
- Bei Auswahl von `strict` fester Hinweistext, dass Container mit anderer UID die Dateien danach nicht mehr lesen können; er hängt an keinem Warncode (§7.3, Pflicht für P6).
- `changes` und `commands` ohne `releasable` sind als nicht ausführbar gekennzeichnet (SF-23, Pflicht für P6).
- Unterbrochene Läufe (`interrupted`) mit Pfad, Zeitpunkt, Änderungen und Befehlen, Hinweis bei `truncated`; kein „Verwerfen“, sondern „erneut prüfen“; bei `interrupted_cleared` nennt die Bestätigung, dass der Eintrag entfällt. Nach gescheitertem Rückbau die `undoCommands` anzeigen.
- Beim Importbefund `env_file_outside_project` ein Verweis auf diesen Bereich samt dem Hinweis aus SF-1.
- Feature aus: Bereich sichtbar mit Grund und Verweis auf die Policy.
- Kein `[innerHTML]`; Pfade nicht in URL oder Browser-Storage.

## 13. Sicherheitsabwägung

- **Neue Fähigkeit:** Ein Admin mit Verwaltungszugriff kann ohne `sudo`-Befehl und ohne Neustart Ordner im eigenen Home freigeben. Wer seine Sitzung samt Passwort übernimmt, kann das auch. Er ist über Docker ohnehin root-gleich; Audit und Abschalter bleiben.
- Wer als Admin Code ausführt, kann Werte in freigegebene Dateien einschleusen (wie beim bestehenden `secretRootOwners`-Restrisiko).
- Die Ordnerwahl ist weit (etwa `compose` statt `compose/secrets`). Die Warnung `contains_compose_files` mindert das.
- **Kompromittierter `dockpitd`:** Er hält die Erhöhungs-Token und kann während einer laufenden Erhöhung Vorschau, Nonce und Namen selbst liefern. Namenseingabe und Nonce schützen davor nicht. Er könnte im Home dieses Admins Ordner anlegen, Rechte einschränken, freigeben und danach über Import und `get` Werte lesen, außerdem Freigaben anderer widerrufen. Begrenzt wird das durch die Helper-Prüfungen, die Bindung an den Admin, SF-6 und das Helper-Audit. Wie bei den bestehenden Stack-Operationen ist das ein Restrisiko.
- Ohne Verwerfen-Operation belegt ein Pfad, der sich nicht mehr erfolgreich freigeben lässt (etwa dauerhaft blockiert), einen der 4 `interrupted`-Plätze, bis root bei gestopptem Helper **nur diesen einen Eintrag** aus der Datei entfernt, nicht die ganze Datei (`INSTALL.md`).
- **Verwaiste Einträge:** Nach Löschen oder Umbenennen eines Kontos sieht und löscht niemand seine Einträge. Sie belegen Platz in der Datei und zählen bei einem neuen Konto mit derselben UID zu dessen 4; Abhilfe wie oben.
- **Offen gehaltenes stdout:** Ein anderer Prozess des Admins kann den Ausgabekanal des Workers offen halten. Dann gilt der Lauf nicht als inaktiv, `apply` bleibt für alle Admins `busy` (die Inaktivität wird beim nächsten `apply` erneut geprüft), längstens bis zum Neustart des Helpers. `revoke`, `list` und Importe bleiben nutzbar.
- **Rückbau von `mkdir`:** Er kann einen von einem anderen Prozess desselben Admins angelegten, leeren `0700`-Ordner am Zielpfad entfernen (§7.5).
- **Rückbau eines Zwischenordners:** Verschiebt der Admin einen neu angelegten Zwischenordner innerhalb des unveränderten Elternordners, gilt er beim Rückbau als entfernt. Es bleiben `0700`-Ordner; Rechte werden nicht gelockert.
- Die kopierbaren `sudo chown`-Befehle behalten das Restrisiko aus §6.1.
- Die transiente Unit läuft mit den Gruppen des Admins; ohne die Socket-Sperren wäre `docker` erreichbar.
- **Ohne `RestrictSUIDSGID`** (§7.2, Freigabe Elena 2026-12-18) kann **übernommener** Worker-Code setuid-/setgid-Dateien im Home dieses Admins anlegen, setgid auch für eine seiner Zusatzgruppen (etwa `docker`). Eine solche Datei wirkt **außerhalb** der Unit: Wer das Home durchqueren darf (bei `0700` nur Admin und root, bei `0755` jeder lokale Benutzer), kann sie mit den Rechten des Admins bzw. der Gruppe ausführen. `NoNewPrivileges` verhindert das Anlegen nicht, nur die Wirkung bei Prozessen der Unit. Akzeptiert, weil jeder Prozess des Admins dasselbe ohnehin kann. Der reguläre Worker setzt nie ein Sonderbit: `mkdirat` fest mit `0700`, `fchmod` nur mit entzogenen Bits, Pläne mit Sonderbits lehnt er ab (§7.5, SF-22). Freigabeordner in Containern sind nicht betroffen: Der Worker legt keine Dateien an, und die Eigenschaft hätte Schreibzugriffe von Containern nie begrenzt. Ein Ersatz per seccomp ist nicht möglich, weil `openat2` den Modus in einer Struktur übergibt.
- Nicht belegt sind eigene `/home`-Dateisysteme (ZFS, NFS, Btrfs), Default-ACLs, sssd/LDAP, AppArmor/SELinux (ROADMAP, offener Punkt). NFS mit `root_squash`: Die Root-Prüfung scheitert, also keine Freigabe.

## 14. Testplan

Unit-Tests unprivilegiert; alles mit root, systemd oder fremden UIDs nur auf Wegwerf-VMs mit Debian 12 und 13, nie auf dem Entwicklerrechner. Debian 12 ist vorerst ausgenommen (siehe Release-Sperre unten).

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
| SF-T-9 | 201 Einträge, 5 Ebenen, hängendes Dateisystem; je mit `create`/`fix` | `tree_too_large` bzw. Zeitgrenze; keine Änderung, auch nicht in der Kette |
| SF-T-10 | Nonce doppelt, abgelaufen, fremde Erhöhung, falscher Name | abgelehnt |
| SF-T-11 | Admin B: `list` und `revoke` auf A's Eintrag; Import über A's Ordner | sichtbar und widerrufbar, Audit mit `user` und `owner` / `env_file_outside_project` |
| SF-T-12 | Freigabe, dann Import ohne Neustart; Widerruf, dann Import | wirkt / wirkt nicht |
| SF-T-13 | Ablage kaputt, Symlink, falscher Modus; Schalter fehlt/`false` | fail closed, Datei nicht überschrieben |
| SF-T-14 | Worker als root; übergroße oder gefälschte Ausgabe | Abbruch; Helper-Prüfung verhindert die Freigabe |
| SF-T-15 | VM: Testprogramm mit denselben Unit-Eigenschaften (gleiche argv-Erzeugung, anderes Programm): `/run/docker.sock`, `/run/dockpit`, fremdes Home, `/etc` schreiben, Netzwerk (Admin in Gruppe `docker`) | alles verweigert; `socket(AF_UNIX)` und `socket(AF_INET)` ergeben `EAFNOSUPPORT` |
| SF-T-16 | VM: Aufruf aus der gehärteten Helper-Unit, `openat2` in der transienten Unit, `/home` als eigenes Dateisystem, `RuntimeMaxSec`, Unit-Reste | läuft, `openat2` geht, keine Reste |
| SF-T-17 | VM: Upgrade mit unveränderter und geänderter Policy, Downgrade, Purge | wie §4.3 |
| SF-T-18 | Audit aller Wege, auch jede abgelehnte Antwort des Helpers | genau die Felder aus §11; Ablehnung ist `failed` mit `answer_rejected`, ohne Antworttext |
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
| SF-T-31 | VM, Testprogramm wie SF-T-15: `io_uring_setup`, abweichender `--socket` und `--docker-socket`; Umgebung des Aufrufs | verweigert; Umgebung leer |
| SF-T-32 | Pending-Datei vorhanden, dann `apply` mit Änderungen; Überführung; zweiter Abbruch desselben Pfads; 5. Pfad derselben UID und 1. einer anderen; Erfolg durch Akteur A und B; `list` durch beide | `busy`, Pending nie überschrieben; älteste Modi bleiben; `secret_folder_limit` vor der ersten Änderung, andere UID unberührt; nur Erfolg desselben Akteurs löscht; `interrupted[]` nur beim Betroffenen, ohne `dev`/`ino`/UID |
| SF-T-33 | Unit lässt sich nicht beenden, dann `revoke` | Widerruf gelingt und wirkt sofort; `apply` bleibt `busy` |
| SF-T-34 | absolute Pfade: `//`, `..`, abschließender `/`, Präfixnachbar (`/a/bc`), fremde UI-Wurzel, Wurzel selbst; gültiger Fall; derselbe Verweis außerhalb des Imports | abgelehnt / gelesen und in der Import-Vorschau genannt / unverändert |
| SF-T-35 | Policy-Überschneidung eines von mehreren Einträgen; Konflikt zwischen zwei Einträgen | nur der Eintrag unwirksam, Audit `release_inactive` / ganze Datei verworfen |
| SF-T-36 | `loose_mode` mit `minimal` | Warnung in Vorschau und Ergebnis |
| SF-T-37 | bestehende Freigabe: gleicher Pfad mit Änderungen; ohne Änderungen; anderer Admin; neue UID; Unterordner; Widerruf zwischen Vorschau und `apply`; Fehler im Lauf | gleiche `id`; `secret_folder_conflict`; eigene Regeln des anderen Admins; Konflikt; Konflikt; `secret_folder_changed`, nicht neu angelegt; Eintrag bleibt |
| SF-T-38 | setuid, setgid, Sticky an Kette, Ordner, Datei; `create` unter setgid- und unter Default-ACL-Eltern | nie geändert; Vorschau blockiert, keine Nonce |
| SF-T-39 | Namen mit ungültigem UTF-8, Zeilenumbruch, `'`; Plan, Antwort oder Änderungszahl über der Grenze | Base64 verlustfrei in Plan und Dateien; keine Nonce, nichts abgeschnitten |
| SF-T-40 | `create`, `fix`, Modus oder Eintrag der Änderungsliste weicht zwischen Vorschau und `apply` ab (auch neue Datei) | `secret_folder_changed`, nichts geändert |
| SF-T-41 | Nachprüfung: Planobjekt nach dem Lauf ersetzt oder Modus zurückgesetzt; neuer blockierender Befund außerhalb des Plans; parallele Vorschau desselben Admins | `verify_failed`, Rückbau; Vorschau löst keinen Rückbau aus |
| SF-T-42 | Rückbau scheitert | `500 secret_folder_apply_failed`, `rolledBack: false`, `undoCommands[]`, Audit `rollback_failed` |
| SF-T-43 | Pending- oder Interrupted-Datei ungültig, Symlink, falscher Modus | nur Änderungen aus, Datei byteweise unverändert, Freigeben und Widerruf gehen |
| SF-T-44 | Abbruch vor `ready`; Worker ohne oder mit halbem Plan; `systemctl stop` vor Anlage der Unit; stdout bleibt offen | kein Plan gesendet, keine Änderung; ohne EOF nicht „inaktiv“ |
| SF-T-45 | argv der transienten Unit; `--socket`/`--docker-socket` relativ, unbereinigt, mit Leerzeichen, `%`, `\`, Anführungszeichen; Socket-Verzeichnis `/`, `/home`, `/home/<admin>`, `/usr`; offen gehaltene Ausgabe | Golden-Test; Änderungen aus; `Wait` endet über `WaitDelay`, ohne EOF `busy` |
| SF-T-46 | hängendes Home von Admin A, `preview` durch B | B läuft, A `busy` |
| SF-T-47 | nach Senden des Plans: Worker meldet Erfolg, Fehler oder „nichts geändert“; Ursache Zeitgrenze, `changed`, Widerruf, Konflikt, Limit; je Rückbau vollständig und unvollständig | vollständig: Pending gelöscht, kein `interrupted`, `secret_folder_changed` bzw. `500` mit `rolledBack: true`; unvollständig: immer `500`, `rolledBack: false`, `undoCommands[]` |
| SF-T-48 | zwei Abbrüche desselben Pfads mit überlappenden Namen (auch erst `mkdir`, dann `chmod`); Absturz zwischen `interrupted`-Schreiben und Pending-Löschen; Datensatz bzw. Datei an der Grenze (128 KiB, 8 MiB, mehr als 16 UIDs) | alte Objektdatensätze unverändert, neue ergänzt; jedes Ergebnis besteht die Ladeprüfung; `secret_folder_limit` vor der ersten Änderung |
| SF-T-49 | gleiche UID mit anderem Namen, gleicher Name mit anderer UID: `list`, Zusammenführung, `apply`, SF-21-Ausnahme | fremder Eintrag unsichtbar und unverändert; zählt bei der UID mit |
| SF-T-50 | `mkdir`: Elternordner nach der Vorschau ersetzt oder Modus geändert (vor dem Worker und vor der Nachprüfung); Datei am Zielpfad, `ENOTDIR` | `secret_folder_changed` bzw. Rückbau; kein `mkdir` geplant |
| SF-T-51 | `interrupted`-Eintrag entsteht oder ändert sich zwischen Vorschau und `apply`; `errNotDurable` beim Pending-Schreiben; Rückbau bei nicht leerem Ordner oder Modus ungleich `0700` | `secret_folder_changed`; keine Änderung, keine Pending-Datei; Ordner bleibt, `rolledBack: false` |

**Release-Sperre (M7):** Kein Release, das P4 enthält, ohne bestandene SF-T-15, SF-T-16, SF-T-24 und SF-T-31 auf Debian 13. **Debian 12 ist für P4 vorerst ausgenommen** (Entscheidung des Nutzers, 2026-12-18; keine VM). Anlegen und Korrigieren sind dort **trotzdem aktiv**, es gibt keine technische Sperre. Unbelegt ist auf systemd 252: dass die Unit startet und `openat2` geht (SF-T-16), dass die Sandbox greift (Docker- und Helper-Socket, fremde Homes, Netzwerk, Socket-Familien, `io_uring`; SF-T-15, -31) und dass Abbruch, Inaktivitätsnachweis und Rückbau stimmen (SF-T-24). Ein Start- oder `openat2`-Fehler ändert nichts (fail closed). Eine nicht greifende Sandbox-Eigenschaft fiele dagegen **nicht auf**; die Unit hätte dann weniger Tiefenverteidigung, liefe aber weiter nur mit den Rechten des Admins, und die Nachprüfung des Helpers gilt unverändert. Ein Fehler im Abbruchweg kann Modi teilweise geändert zurücklassen. Sobald eine VM da ist, werden SF-T-15, -16, -24 und -31 nachgeholt. Das Release mit Schritt 9 nennt die Einschränkung in `INSTALL.md` und Changelog. **Kein Release mit Schritt 9 ohne P6** (die Oberfläche muss Änderungen, `interrupted` und `undoCommands` zeigen).

**Nachweisstand SF-T-16 und SF-T-24** (Anleitung `docs/vm/sf-t-16-24.md`): Der Lauf mit der nachgebauten Helper-Unit ist für **SF-T-16 nur ein Teilnachweis**. Bestanden ist SF-T-16 erst mit dem **installierten Helper** in Schritt 9: Anlegen und Korrigieren, `/home` als eigenes Dateisystem, keine Reste, dazu per `busctl` die Werte von `--socket` und `--docker-socket` in `InaccessiblePaths`. **SF-T-24** gilt mit einem bestandenen Lauf dieses VM-Tests; er wird wiederholt, wenn sich `unit.go`, `apply.go`, `worker.go` oder `dockpit-helper.service` im Ablauf ändern.

## 15. Phasen

Je PR ein Bereich. Jede neue privilegierte Operation reviewt Elena. **P1, P4 und P5 gibt Elena einzeln frei.** Die Release-Sperre aus §14 gilt ab P4.

| Phase | Bereich | Inhalt |
|---|---|---|
| P0 | Doku | diese Spec, Review Elena, Entscheidungen §16 (abgeschlossen) |
| P1 | Backend | Ablage, Policy-Schlüssel, Live-Reload, Eigentümerbindung, `list`, `preview`/`apply` nur `create=false` und `fix=none`, `revoke` |
| P1b | Backend | absolute `env_file`-Pfade beim Import, Liste der gelesenen Dateien (SF-20); eigene Freigabe Elenas |
| P2 | Paketierung | `allowUiSecretRoots` in Policy und Beispiel, `postinst`-Hinweis |
| P3 | Frontend | Prüfen, Freigeben, Widerrufen; `API.md`, `de.json` |
| P4 | Backend | `folder-worker`, transiente Unit, `create`, `fix`, Rollback (Schritte unten) |
| P5 | Paketierung | Unit-Kommentar, Manpage, ggf. Abhängigkeit; VM-Nachweise |
| P6 | Frontend | Anlegen und Korrigieren |
| P7 | Doku | `INSTALL.md`, `FRONTEND.md`, `ABNAHME.md`, ROADMAP; **`stack-apply.md` §7.5.1 anpassen** (Oberflächen-Freigaben, Akteur-Bindung, Leser-Signatur, „nie über die API“) |

**P4 in Schritten**, je ein PR mit Elenas Review. `create`/`fix` blieben bis Schritt 9 im Code gesperrt; Elenas P4-Freigabe erfolgt mit Schritt 9. Stand 2026-12-19: Schritt 9 ist gemergt (PR #53, `22907a3`), Elenas P4-Freigabe ist erteilt, noch kein Release.

1. Prüf-Slot von `preview`/`apply` je Admin.
2. Änderungsplaner, unverdrahtet.
3. Worker-Protokoll und Dateisystemänderungen (`openat2`, `mkdirat`, `fchmod`) samt Fuzz.
4. Pending- und Interrupted-Datei.
5. Transiente Unit (vorher VM-Vorprobe).
6. Orchestrierung `apply`, Rollback, Audit.
7. Projektion in `dockpitd` (`changes`, `commands`, `applied`, `undoCommands`, `interrupted`, `rolledBack`), Apply-Zeitgrenze ca. 55 s.
8. Unterbefehl `folder-worker`.
9. Einschalten.

P1 bis P3 lösen den Anlass, wenn die Rechte schon stimmen und die Compose-Datei SF-1 oder (mit P1b) SF-20 erfüllt. Die Anzeige der Dateiliste kommt mit P3, `INSTALL.md` und Changelog zum Einschalten beim Upgrade spätestens im selben Release wie P2.

## 16. Entscheidungen des Nutzers

Der Nutzer hat am 2026-12-18 im Chat allen fünf Empfehlungen zugestimmt (N-1 bis N-5) und den P4-Nachtrag freigegeben (N-6).

| Nr. | Entscheidung | Bedingungen aus dem Review |
|---|---|---|
| N-1 | **Absolute `env_file`-Pfade gelten**, wenn sie in einer wirksamen Freigabe oder im Projektordner liegen (eigene Phase P1b) | SF-20: `path.Clean(p) == p`, segmentweises Enthaltensein, nur beim Import, gelesene Dateien in der Import-Vorschau |
| N-2 | Ohne Schlüssel `allowUiSecretRoots` ist das Feature **aus**, ausgeliefert wird `true` | Changelog und `INSTALL.md` nennen das Einschalten beim Upgrade; wirkt erst nach Helper-Neustart; Downgrade-Hinweis |
| N-3 | Root-eigene Ordner werden **nicht** per Knopfdruck umgeschrieben; es gibt nur Befehle zum Kopieren | §6.1: bevorzugt ohne root, `sudo` nur `chown -h`, nie `-R`, mit Warnung |
| N-4 | Vorgabe der Korrektur ist **`minimal`**; `strict` nur auf Wunsch | Deutliche Warnung bei `loose_mode`; Rückbau nur aus den persistierten alten Modi |
| N-5 | Eine Freigabe gilt **nur für den Admin, der sie erteilt** (SF-11) | Lesen nur durch den Owner; Sehen und Widerrufen durch alle Admins mit Verwaltungszugriff |
| N-6 | **P4-Nachtrag:** Korrektur freigegebener Ordner (SF-21), `interrupted` je UID ohne Verwerfen, SF-22, SF-23, Ablauf und Zeitgrenzen in §7 | Von Elena mit Bedingungen freigegeben (H1, M1–M4, N1–N7), eingearbeitet |
