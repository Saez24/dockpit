# UI-Copy: Compose-Stacks (de und en, i18n-Keys)

[Jelena] Vorschlag. Nichts im Repository geändert.

Quellen: `docs/specs/stack-compose.md` §1, §4, §6, §8 bis §11, §14, §23; `docs/API.md` Abschnitt „Stacks mit Docker Compose“; Stilvorlage `docs/specs/stack-ui-copy.md`.

## Konventionen

- Präfix `compose.` für neue Texte. Befunde: `composeFindings.<code>`. Warnungen: `composeWarnings.<code>`. Fehlercodes bleiben `errors.compose_*` (in `de.json` vorhanden).
- Die Keys `stacks.*` gehören zum alten Weg (Schritt 5 entfernt sie). Dieser Vorschlag nutzt sie nicht neu, außer wo der Text identisch ist (Verweis je Abschnitt).
- Platzhalter: `{name}`, `{owner}`, `{path}`, `{names}`, `{n}`, `{service}`, `{state}`, `{code}`, `{key}`, `{line}`, `{column}`, `{time}`, `{seconds}`, `{version}`, `{minVersion}`, `{reason}`.
- Plurale: `.one` und `.other`. Die Komponente wählt den Key.
- Geschützte Leerzeichen (U+00A0) nur in neuen Keys mit Einheit, z. B. `{seconds} s`.
- Keine Gedankenstriche, Füllwörter (u. a. „alle“, „vollständig“) und Sätze über 15 Wörter.
- Keine Codes im sichtbaren Text. Codes sind nur Schlüssel.
- Verwaltungszugriff heißt „Verwaltungszugriff“ (de) und „administrative access“ (en). Anfordern: „Verwaltungszugriff anfordern“ / „Request administrative access“.
- `en.json` existiert im Repository noch nicht. Die Spalte „en“ ist der Vorschlag für die neue Datei; die Key-Menge muss identisch sein.

---

## 1. Liste und Verfügbarkeit

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.list.title | Stacks | Stacks | Seitentitel |
| compose.list.intro | Ein Stack ist eine Compose-Datei mit mehreren Diensten. Dockpit stellt sie mit Docker Compose bereit. | A stack is a Compose file with several services. Dockpit deploys it with Docker Compose. | Unter dem Titel |
| compose.list.warning | Wer Stacks bereitstellt, hat praktisch root auf diesem Server. | Whoever deploys stacks effectively has root on this server. | C-4, Banner auf der Liste und im Bereitstellen-Dialog |
| compose.list.colName | Name | Name | Spaltenkopf |
| compose.list.colOwner | Eigentümer | Owner | Spaltenkopf |
| compose.list.colFolder | Ordner | Folder | Spaltenkopf |
| compose.list.colState | Zustand | State | Spaltenkopf |
| compose.list.colContainers | Container | Containers | Spaltenkopf |
| compose.list.empty.title | Noch keine Stacks. | No stacks yet. | Leerzustand |
| compose.list.empty.body | Lege deinen ersten Stack an oder übernimm eine vorhandene Datei. | Create your first stack or adopt an existing file. | Leerzustand, zweiter Satz |
| compose.list.empty.action | Stack anlegen | Create stack | Button |
| compose.list.loading | Stacks werden geladen … | Loading stacks … | Live-Region `role="status"` |
| compose.list.error | Die Stacks konnten nicht geladen werden. | The stacks could not be loaded. | Fehlerzustand, dazu `common.retry` |
| compose.unavailable.title | Stacks sind auf diesem Server abgeschaltet. | Stacks are turned off on this server. | Banner bei `availability.ok = false` |
| compose.unavailable.hint | Die übrigen Seiten funktionieren weiter. | The other pages keep working. | Zweiter Satz im Banner |
| compose.unavailable.reason.compose_missing | Docker Compose fehlt. Installiere docker-compose-plugin ab 2.30.2 aus dem Docker-Repository. | Docker Compose is missing. Install docker-compose-plugin 2.30.2 or later from the Docker repository. | `compose_missing` |
| compose.unavailable.reason.compose_outdated | Docker Compose ist zu alt. Gefunden: {version}. Installiere Version 2.30.2 oder neuer. | Docker Compose is too old. Found: {version}. Install version 2.30.2 or later. | `compose_outdated` mit Version |
| compose.unavailable.reason.compose_outdatedUnknown | Die Version von Docker Compose lässt sich nicht lesen. Installiere Version 2.30.2 oder neuer. | The Docker Compose version cannot be read. Install version 2.30.2 or later. | `compose_outdated` ohne Version |
| compose.unavailable.reason.compose_untrusted | Docker Compose liegt an einem unsicheren Ort. Prüfe Besitzer und Rechte der Datei und der Ordner darüber. | Docker Compose is in an unsafe location. Check owner and permissions of the file and its folders. | `compose_untrusted` |
| compose.unavailable.reason.dbus_missing | Der System-D-Bus fehlt. Installiere das Paket dbus. | The system D-Bus is missing. Install the dbus package. | `dbus_missing` |
| compose.unavailable.reason.docker_socket_unusable | Der Docker-Socket hat unsichere Rechte oder liegt an einem unsicheren Ort. Prüfe ihn auf dem Server. | The Docker socket has unsafe permissions or location. Check it on the server. | `docker_socket_unusable` |
| compose.row.off | Abgeschaltet. Siehe Hinweis oben. | Turned off. See the notice above. | Zeile, wenn Verfügbarkeit fehlt |
| compose.list.state.not_deployed | Nicht bereitgestellt | Not deployed | Chip `not_deployed` |
| compose.list.state.running | Läuft | Running | Chip `running` |
| compose.list.state.partial | Teilweise aktiv | Partly running | Chip `partial` |
| compose.list.state.stopped | Gestoppt | Stopped | Chip `stopped` |
| compose.list.state.unknown | Unbekannt | Unknown | Chip `unknown`, Docker nicht erreichbar |
| compose.list.foreign | Fremd | Foreign | Kennzeichen für Projekte ohne Dockpit-Registrierung |
| compose.list.foreignHelp | Dieses Compose-Projekt verwaltet Dockpit nicht. Übernimm es oder ändere es mit Docker Compose. | Dockpit does not manage this Compose project. Adopt it or change it with Docker Compose. | Tooltip oder Hilfetext |
| compose.list.adopt | Übernehmen … | Adopt … | Button bei `adoptable` |
| compose.list.adoptFor | {name} übernehmen | Adopt {name} | aria-label |
| compose.list.fileMissing | Datei fehlt | File missing | Kennzeichen bei `fileState = missing` |
| compose.list.fileMissingHelp | Die Compose-Datei ist nicht mehr da. Stelle sie wieder her. Dienste laufen weiter. | The Compose file is gone. Restore it. Services keep running. | Hilfetext |
| compose.list.ownerOnly | Nur der Eigentümer kann diesen Stack ändern. | Only the owner can change this stack. | Hinweis bei Nicht-Eigentümer |
| compose.list.containers.one | {running} von {total} Container läuft | {running} of {total} container running | Zähler, Singular |
| compose.list.containers.other | {running} von {total} Containern laufen | {running} of {total} containers running | Zähler, Plural |
| compose.list.foreignContainers.one | {n} fremder Container mit diesem Projektnamen | {n} foreign container with this project name | Zeile |
| compose.list.foreignContainers.other | {n} fremde Container mit diesem Projektnamen | {n} foreign containers with this project name | Zeile |
| compose.list.lastOutcome | Zuletzt: {outcome} | Last: {outcome} | Zeile |

### Ausgang (`outcome`, `lastOutcome`)

| Schlüssel | de | en |
|---|---|---|
| compose.outcome.applied | bereitgestellt | deployed |
| compose.outcome.failed | fehlgeschlagen | failed |
| compose.outcome.cancelled | abgebrochen | cancelled |
| compose.outcome.interrupted | unterbrochen | interrupted |
| compose.outcome.removed | entfernt | removed |
| compose.outcome.remove_partial | teilweise entfernt | partly removed |

---

## 2. Neu anlegen

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.new.title | Stack anlegen | Create stack | Seitentitel |
| compose.new.name.label | Name | Name | Feldlabel |
| compose.new.name.help | Kleinbuchstaben, Ziffern, Bindestrich und Unterstrich. Höchstens 32 Zeichen. | Lowercase letters, digits, hyphen and underscore. At most 32 characters. | Hilfetext |
| compose.new.name.backup | „-dockpit-bak-“ ist für Sicherungen reserviert. | „-dockpit-bak-“ is reserved for backups. | Validierung |
| compose.new.name.taken | Einen Stack mit diesem Namen gibt es schon. Wähle einen anderen Namen. | A stack with this name already exists. Choose another name. | `stack_exists` |
| compose.new.folder.label | Ordner | Folder | Feldlabel |
| compose.new.folder.help | Absoluter Pfad im Home-Ordner. Fehlende Ordner legt Dockpit an. | Absolute path in your home folder. Dockpit creates missing folders. | Hilfetext |
| compose.new.folder.suggestion | Vorschlag übernehmen: {path} | Use suggestion: {path} | Button unter dem Feld |
| compose.new.mode.label | Quelle | Source | Gruppe |
| compose.new.mode.paste | Compose-Datei einfügen | Paste Compose file | Option |
| compose.new.mode.existing | Vorhandene Datei übernehmen | Adopt existing file | Option |
| compose.new.file.label | Dateiname | File name | Feldlabel |
| compose.new.file.help | Einer der vier Namen. Danach bleibt er fest. | One of the four names. It stays fixed afterwards. | Hilfetext |
| compose.new.yaml.label | Compose-Datei | Compose file | Feldlabel |
| compose.new.existing.help | Die Datei muss deinem Konto gehören. | The file must belong to your account. | Hilfetext bei Übernahme |
| compose.new.existing.exists | Im Ordner liegt schon eine Compose-Datei. Wähle „Vorhandene Datei übernehmen“. | A Compose file already exists in this folder. Choose „Adopt existing file“. | `compose_file_exists` |
| compose.new.submit | Stack anlegen | Create stack | Button |
| compose.new.submitExisting | Übernehmen | Adopt | Button |
| compose.new.submitBusy | Wird angelegt … | Creating … | Button im Ladezustand |
| compose.new.created | Stack {name} angelegt. | Stack {name} created. | Erfolg, Live-Region |

---

## 3. Editor

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.editor.title | Stack {name} | Stack {name} | Seitentitel |
| compose.editor.label | Compose-Datei | Compose file | Label, Bestand: `stacks.editor.label` |
| compose.editor.readonly.not_owner | Du kannst den Stack nur lesen. Den Entwurf speichert nur {owner}. Du kannst ihn bereitstellen. | You can only read this stack. {owner} saves the draft. You can deploy it. | `readonlyReason = not_owner` |
| compose.editor.readonly.owner_changed | Datei oder Ordner gehören jetzt einem anderen Konto. Speichern ist gesperrt. | The file or folder now belongs to another account. Saving is locked. | `owner_changed` |
| compose.editor.readonly.account | Das Home des Eigentümers enthält den Ordner nicht mehr. Lege den Stack neu an, wenn der Ordner umzieht. | The owner's home no longer contains this folder. Create the stack again if the folder moves. | `account` |
| compose.editor.fileMissing | Die Compose-Datei fehlt. Stelle sie wieder her, bevor du bereitstellst. | The Compose file is missing. Restore it before you deploy. | `fileState = missing` |
| compose.editor.changedOutside | Die Datei wurde außerhalb von Dockpit geändert. Bereitgestellt wird immer der geprüfte Stand. | The file changed outside Dockpit. Dockpit always deploys the checked version. | `changedOutside` |
| compose.editor.acl | Die Datei hat ACL-Einträge. Beim Speichern entfallen sie. Die Gruppe verliert dann ihren Zugriff. | The file has ACL entries. Saving removes them. The group then loses its access. | Hinweis bei `acl = true`, vor dem Speichern sichtbar |
| compose.editor.saved | Datei gespeichert. | File saved. | Erfolg, Live-Region |
| compose.editor.savedMeta | Gespeichert am {time} von {name} | Saved on {time} by {name} | Zeile unter dem Titel |
| compose.editor.checkOk | Die Prüfung hat keine Befunde gefunden. | The check found no findings. | Nach „Prüfen“ ohne Befunde |
| compose.editor.checkFailed | Die Prüfung ist fehlgeschlagen. Die Befunde zeigen, wo. | The check failed. The findings show where. | `compose_invalid` |
| compose.editor.findings.title | Befunde | Findings | Überschrift |
| compose.editor.findings.one | {n} Befund | {n} finding | Zähler |
| compose.editor.findings.other | {n} Befunde | {n} findings | Zähler |
| compose.editor.findings.blocking | Befunde blockieren das Bereitstellen. Behebe sie und prüfe erneut. | Findings block deployment. Fix them and check again. | Hinweis über der Liste |
| compose.editor.findings.stale | Die Datei hat sich seit der Prüfung geändert. Prüfe erneut. | The file changed since the check. Check again. | Nach Speichern oder Änderung |
| compose.editor.conflict | Die Datei wurde inzwischen geändert. Lade sie neu, bevor du speicherst. | The file has changed. Reload it before you save. | `stack_revision_conflict` |
| compose.editor.save | Speichern | Save | Button |
| compose.editor.check | Prüfen | Check | Button |
| compose.editor.checkAria | Stack prüfen, ohne bereitzustellen | Check stack without deploying | aria-label |
| compose.editor.checking | Wird geprüft … | Checking … | Button im Ladezustand |
| compose.editor.deploy | Bereitstellen | Deploy | Button; Prüfung und Bereitstellung in einem Schritt |
| compose.editor.deployDisabled | Speichere zuerst deine Änderungen. | Save your changes first. | Tooltip bei inaktivem Button |
| compose.editor.noChangesDeploy | Alles ist bereits so bereitgestellt. | Everything is already deployed as it is. | Hinweis, wenn Entwurf = Stand |

Übernommen aus dem alten Editor (gleicher Wortlaut): `stacks.editor.tabHint`, `stacks.editor.secretsHint`, `stacks.editor.position`, `stacks.editor.positionAria`, `stacks.editor.unsaved`, `stacks.editor.ariaEditor`. Dazu `stacks.editor.saveHint` für Strg+S und ⌘S.

### ACL-Hinweis (Zusatz zu §3.3)

Der Hinweis erscheint nur bei Dateien mit ACL. Er steht neben „Speichern“, nicht erst im Fehlerfall. Den Text oben nutzt die Oberfläche.

---

## 4. Variablen

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.vars.title | Variablen | Variables | Abschnittstitel |
| compose.vars.intro | Variablen füllen ${NAME} in der Compose-Datei. Dockpit speichert die Werte auf dem Server. | Variables fill ${NAME} in the Compose file. Dockpit stores the values on the server. | Einleitung |
| compose.vars.browserNote | Der Browser zeigt die Werte verdeckt. | The browser shows the values hidden. | Zweiter Satz |
| compose.vars.col.name | Name | Name | Spaltenkopf |
| compose.vars.col.value | Wert | Value | Spaltenkopf |
| compose.vars.hidden | Verborgen | Hidden | Platzhalter eines Werts |
| compose.vars.unset | Nicht gesetzt | Not set | Zustand |
| compose.vars.required | Pflicht, noch ohne Wert | Required, no value yet | Befund `variable_missing` in der Zeile |
| compose.vars.hasDefault | Hat Vorgabe | Has default | Zustand |
| compose.vars.reveal | Anzeigen | Show | Button je Zeile |
| compose.vars.revealAria | Wert von {name} anzeigen | Show value of {name} | aria-label |
| compose.vars.hide | Verbergen | Hide | Button |
| compose.vars.hideAria | Wert von {name} verbergen | Hide value of {name} | aria-label |
| compose.vars.revealNote | Dockpit protokolliert jede Anzeige ohne Wert. Der Wert verschwindet beim Verlassen der Seite. | Dockpit logs each display without the value. The value disappears when you leave the page. | Hilfetext |
| compose.vars.revealRate | Zu viele Anzeigen. Warte kurz. | Too many displays. Wait briefly. | `rate_limited` |
| compose.vars.add | Variable hinzufügen | Add variable | Button |
| compose.vars.name.label | Name | Name | Feldlabel |
| compose.vars.name.help | Buchstaben, Ziffern und Unterstrich. Der Name beginnt nicht mit einer Ziffer. | Letters, digits and underscore. The name does not start with a digit. | Hilfetext |
| compose.vars.value.label | Wert | Value | Feldlabel |
| compose.vars.value.help | Höchstens 4 KiB. Der Wert darf nicht auf \ enden. | At most 4 KiB. The value must not end with \. | Hilfetext |
| compose.vars.remove | Entfernen | Remove | Button je Zeile |
| compose.vars.removeAria | Variable {name} zum Löschen vormerken | Mark variable {name} for deletion | aria-label |
| compose.vars.pendingDelete.title | Zu löschende Variablen | Variables to delete | Abschnitt |
| compose.vars.pendingDelete.body | Beim Speichern werden diese Variablen gelöscht: {names}. | Saving deletes these variables: {names}. | Liste der Namen, nie Werte |
| compose.vars.undelete | Behalten | Keep | Button |
| compose.vars.saved | Variablen gespeichert. | Variables saved. | Erfolg |
| compose.vars.ownerOnly | Nur der Eigentümer ändert Variablen. | Only the owner changes variables. | Hinweis bei Nicht-Eigentümer |
| compose.vars.import | Aus .env übernehmen | Import from .env | Button |
| compose.vars.importHelp | Übernimmt Werte aus der .env im Projektordner. Vorhandene Variablen bleiben, außer du überschreibst sie. | Takes values from the .env in the project folder. Existing variables stay unless you overwrite them. | Hilfetext |
| compose.vars.importOverwrite | Vorhandene Werte überschreiben | Overwrite existing values | Kontrollkästchen |
| compose.vars.importDone.one | {n} Variable übernommen. | {n} variable imported. | Ergebnis |
| compose.vars.importDone.other | {n} Variablen übernommen. | {n} variables imported. | Ergebnis |
| compose.vars.importSkipped.one | {n} Zeile übersprungen. | {n} line skipped. | Ergebnis |
| compose.vars.importSkipped.other | {n} Zeilen übersprungen. | {n} lines skipped. | Ergebnis |
| compose.vars.skip.syntax | Die Zeile ist kein Name=Wert-Paar. | The line is not a name=value pair. | `skipped.reason = syntax` |
| compose.vars.skip.interpolation | Die Zeile nutzt ${…}. Trage den Wert direkt ein. | The line uses ${…}. Enter the value directly. | `interpolation` |
| compose.vars.skip.reserved_name | Dieser Name ist reserviert. | This name is reserved. | `reserved_name` |
| compose.vars.skip.invalid_value | Der Wert ist ungültig. | The value is invalid. | `invalid_value` |
| compose.vars.skip.exists | Die Variable gibt es schon. Wähle „Vorhandene Werte überschreiben“. | The variable already exists. Choose „Overwrite existing values“. | `exists` |
| compose.vars.skip.limit | Zu viele Zeilen. Übernimm den Rest von Hand. | Too many lines. Enter the rest manually. | `limit` |
| compose.vars.reserved | COMPOSE_, PATH, HOME, LANG, DOCKER_HOST und DOCKER_CONFIG sind reserviert. | COMPOSE_, PATH, HOME, LANG, DOCKER_HOST and DOCKER_CONFIG are reserved. | Hinweis unter dem Namensfeld |
| compose.vars.error.name | Der Name ist ungültig. | The name is invalid. | `compose_variable_invalid`, `name` |
| compose.vars.error.reserved | Dieser Name ist reserviert. | This name is reserved. | `reserved` |
| compose.vars.error.value | Der Wert ist ungültig. Er darf nicht auf \ enden und kein \' enthalten. | The value is invalid. It must not end with \ or contain \'. | `value` |
| compose.vars.error.limit | Zu viele Variablen oder zu viel Text. Entferne einige. | Too many variables or too much text. Remove some. | `limit` |
| compose.vars.error.unknown | Die Variable ist unbekannt. | The variable is unknown. | `unknown` |

Zu den Befunden `variable_missing`: `composeFindings.variable_missing` (siehe §6).

---

## 5. Netzwerke und Volumes anlegen

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.create.action | Anlegen | Create | Button in der Befundzeile |
| compose.create.network.title | Netzwerk {name} anlegen | Create network {name} | Dialogtitel |
| compose.create.network.body | Das externe Netzwerk fehlt auf dem Server. Lege es an, bevor du bereitstellst. | The external network is missing on the server. Create it before you deploy. | Dialogtext |
| compose.create.network.driver.label | Treiber | Driver | Feldlabel |
| compose.create.network.driver.bridge | Bridge | Bridge | Option |
| compose.create.network.driver.macvlan | macvlan (Anbindung ans LAN) | macvlan (LAN access) | Option |
| compose.create.network.parent.label | Netzwerkschnittstelle | Network interface | Feldlabel, nur macvlan |
| compose.create.network.parent.help | Eine Schnittstelle des Servers, etwa eth0 oder ein VLAN. | An interface of the server, such as eth0 or a VLAN. | Hilfetext |
| compose.create.network.subnet.label | Subnetz | Subnet | Feldlabel |
| compose.create.network.subnet.help | Zum Beispiel 192.168.1.0/24. Das Subnetz muss zu deinem LAN passen. | For example 192.168.1.0/24. The subnet must match your LAN. | Hilfetext |
| compose.create.network.gateway.label | Gateway | Gateway | Feldlabel |
| compose.create.network.gateway.help | Die Adresse deines Routers im Subnetz. | The address of your router in the subnet. | Hilfetext |
| compose.create.network.ipRange.label | Bereich für Container-Adressen (optional) | Address range for containers (optional) | Feldlabel |
| compose.create.network.ipRange.help | Wähle einen Bereich außerhalb des DHCP-Bereichs deines Routers. | Choose a range outside the DHCP range of your router. | Hilfetext |
| compose.create.network.macvlanNote | Der Server erreicht Container im macvlan-Netz nicht direkt. | The server cannot reach containers in the macvlan network directly. | Hinweis |
| compose.create.network.keep | Das Netzwerk bleibt beim Entfernen des Stacks erhalten. | The network stays when you remove the stack. | Hinweis |
| compose.create.network.submit | Netzwerk anlegen | Create network | Button |
| compose.create.network.submitBusy | Wird angelegt … | Creating … | Button im Ladezustand |
| compose.create.network.done | Netzwerk {name} angelegt. | Network {name} created. | Erfolg |
| compose.create.volume.title | Volume {name} anlegen | Create volume {name} | Dialogtitel |
| compose.create.volume.body | Das externe Volume fehlt auf dem Server. Dockpit legt ein leeres lokales Volume an. | The external volume is missing on the server. Dockpit creates an empty local volume. | Dialogtext |
| compose.create.volume.keep | Das Volume bleibt beim Entfernen des Stacks erhalten. | The volume stays when you remove the stack. | Hinweis |
| compose.create.volume.submit | Volume anlegen | Create volume | Button |
| compose.create.volume.done | Volume {name} angelegt. | Volume {name} created. | Erfolg |

---

## 6. Befunde (`composeFindings.<code>`)

Jeder Code aus `docs/API.md` hat einen Text mit Handlungsanweisung.

| Schlüssel | de | en |
|---|---|---|
| composeFindings.compose_key_unsupported | Dieser Schlüssel wird nicht unterstützt. Entferne ihn. | This key is not supported. Remove it. |
| composeFindings.provider_unsupported | Provider sind nicht erlaubt, weil sie Programme auf dem Server starten. Entferne den Schlüssel. | Providers are not allowed because they start programs on the server. Remove the key. |
| composeFindings.models_unsupported | Modelle sind nicht erlaubt, weil sie Programme auf dem Server starten. Entferne den Schlüssel. | Models are not allowed because they start programs on the server. Remove the key. |
| composeFindings.build_unsupported | Build aus dem Quellcode geht noch nicht. Verwende ein fertiges Image mit image. | Building from source is not supported yet. Use a ready image with image. |
| composeFindings.credential_spec_unsupported | credential_spec gilt nur für Windows. Entferne den Schlüssel. | credential_spec applies only to Windows. Remove the key. |
| composeFindings.seccomp_profile_unsupported | Eigene seccomp-Profile sind nicht erlaubt. Entferne den Eintrag aus security_opt. | Custom seccomp profiles are not allowed. Remove the entry from security_opt. |
| composeFindings.image_missing | Dieser Dienst hat kein image. Trage ein Image mit Tag ein. | This service has no image. Enter an image with a tag. |
| composeFindings.label_reserved | Die Präfixe com.docker.compose. und io.dockpit. sind reserviert. Entferne das Label. | The prefixes com.docker.compose. and io.dockpit. are reserved. Remove the label. |
| composeFindings.env_name_invalid | Dieser Name ist kein gültiger Variablenname. Erlaubt sind Buchstaben, Ziffern und Unterstrich. | This name is not a valid variable name. Letters, digits and underscore are allowed. |
| composeFindings.container_name_in_use | Der Containername {name} gehört schon einem anderen Container. Wähle einen anderen Namen. | The container name {name} already belongs to another container. Choose another name. |
| composeFindings.resource_name_invalid | Der Name von Netzwerk oder Volume ist ungültig. Erlaubt sind Kleinbuchstaben, Ziffern, Punkt, Unterstrich und Bindestrich. | The network or volume name is invalid. Lowercase letters, digits, dot, underscore and hyphen are allowed. |
| composeFindings.model_limit | Die Datei ist zu groß für die Prüfung. Verringere Dienste, Netzwerke, Volumes oder Ordner. | The file is too large to check. Reduce services, networks, volumes or folders. |
| composeFindings.config_timeout | Die Prüfung hat zu lange gedauert. Versuche es erneut. Bleibt es so, vereinfache die Datei. | The check took too long. Try again. If it persists, simplify the file. |
| composeFindings.config_failed | Docker Compose kann die Datei nicht lesen. Die Ausgabe darunter zeigt die Ursache. | Docker Compose cannot read the file. The output below shows the cause. |
| composeFindings.variable_missing | Die Variable {name} fehlt. Trage sie im Abschnitt Variablen ein. | The variable {name} is missing. Enter it in the Variables section. |
| composeFindings.profile_unknown | Das Profil {name} gibt es in der Datei nicht. Wähle ein vorhandenes Profil. | The profile {name} does not exist in the file. Choose an existing profile. |
| composeFindings.remote_source_disabled | Diese Quelle liegt im Netz. Dockpit lädt keine Dateien aus dem Netz. Lege sie lokal ab. | This source is on the network. Dockpit does not load files from the network. Store it locally. |
| composeFindings.include_too_deep | Die Einbindung ist zu tief verschachtelt. Ab Docker Compose 5.8.0 ist sie erlaubt. Flache sie ab. | The include is nested too deeply. Docker Compose 5.8.0 or later allows it. Flatten it. |
| composeFindings.include_project_directory_invalid | Das project_directory dieser Einbindung ist kein vorhandener Ordner. Lege ihn an oder korrigiere den Pfad. | The project_directory of this include is not an existing folder. Create it or fix the path. |
| composeFindings.include_cycle | Include oder extends verweist im Kreis auf sich selbst. Entferne einen der Verweise. | Include or extends refers to itself in a circle. Remove one of the references. |
| composeFindings.input_limit | Die Datei nutzt zu viele oder zu große Eingabedateien. Verringere sie. | The file uses too many or too large input files. Reduce them. |
| composeFindings.input_unsupported | Diese Angabe wird nicht unterstützt. Schreibe sie in einer einfacheren Form. | This entry is not supported. Write it in a simpler form. |
| composeFindings.input_unreadable | Dockpit kann die Datei {path} nicht lesen. Prüfe die Rechte. | Dockpit cannot read the file {path}. Check the permissions. |
| composeFindings.inputs_incomplete | Dockpit konnte nicht alle Eingabedateien erfassen. Prüfe {path}. | Dockpit could not record all input files. Check {path}. |
| composeFindings.path_invalid | Der Pfad {path} lässt sich nicht eindeutig auflösen. Schreibe ihn direkt, ohne $. | The path {path} cannot be resolved clearly. Write it directly, without $. |
| composeFindings.path_protected | Dockpit schützt den Pfad {path}. Wähle einen anderen Ordner. | Dockpit protects the path {path}. Choose another folder. |
| composeFindings.bind_source_unverifiable | Dockpit kann {path} nicht prüfen. Wähle einen Ordner außerhalb von /tmp, /var/tmp, /root und /run/user. Unterordner von /usr/lib/modules und /run/credentials sind ebenfalls gesperrt. | Dockpit cannot check {path}. Choose a folder outside /tmp, /var/tmp, /root and /run/user. Subfolders of /usr/lib/modules and /run/credentials are also blocked. |
| composeFindings.bind_source_missing | Der Quellordner {path} fehlt. Lege ihn an oder nutze den Befehl unten. Dockpit legt Ordner nur in deinem Home an. | The source folder {path} is missing. Create it or use the command below. Dockpit creates folders only in your home. |
| composeFindings.secret_file_unreadable | Die Datei {path} für ein Secret oder eine Konfiguration fehlt oder ist nicht lesbar. Prüfe Pfad und Rechte. | The file {path} for a secret or config is missing or unreadable. Check path and permissions. |
| composeFindings.volume_type_unsupported | Dieser Volume-Typ ist nicht erlaubt. Nutze ein gewöhnliches Volume oder einen Bind-Mount. | This volume type is not allowed. Use a normal volume or a bind mount. |
| composeFindings.network_missing | Das externe Netzwerk {name} fehlt auf dem Server. Lege es unten an. | The external network {name} is missing on the server. Create it below. |
| composeFindings.volume_missing | Das externe Volume {name} fehlt auf dem Server. Lege es unten an. | The external volume {name} is missing on the server. Create it below. |
| composeFindings.position | Zeile {line}, Spalte {column} | Line {line}, column {column} |

Hinweis: `bind_source_missing` zeigt den Befehl als Codeblock mit Kopierknopf (`secretFolders.command.copy`).

---

## 7. Warnungen (`composeWarnings.<code>`)

Warnungen blockieren nicht. Sie erscheinen im Bereitstellen-Dialog (F-2). Sichtbare Stufe „Hoch“ bei `level = high`.

| Schlüssel | de | en |
|---|---|---|
| compose.warning.level.high | Hoch | High |
| compose.warning.level.normal | Hinweis | Note |
| composeWarnings.privileged | Der Container läuft mit vollen Rechten auf dem Server. | The container runs with full privileges on the server. |
| composeWarnings.use_api_socket | Der Dienst erhält den Docker-Socket. Damit hat er root-Rechte auf dem Server. | The service gets the Docker socket. That gives it root rights on the server. |
| composeWarnings.devices | Der Dienst greift direkt auf Geräte des Servers zu. | The service accesses server devices directly. |
| composeWarnings.device_cgroup_rules | Der Dienst darf Geräte über Cgroup-Regeln ansprechen. | The service may address devices through cgroup rules. |
| composeWarnings.gpus | Der Dienst fordert eine GPU an. Das gelingt nur, wenn der Server eine hat. | The service requests a GPU. This works only if the server has one. |
| composeWarnings.cap_add | Der Dienst erhält zusätzliche Linux-Rechte (Capabilities). | The service gets extra Linux capabilities. |
| composeWarnings.volumes_from | Der Dienst übernimmt die Volumes eines anderen Containers. | The service takes over the volumes of another container. |
| composeWarnings.sysctls | Der Dienst ändert Kernel-Einstellungen. | The service changes kernel settings. |
| composeWarnings.cgroup_parent | Der Dienst läuft in einer anderen Cgroup. | The service runs in a different cgroup. |
| composeWarnings.runtime | Der Dienst nutzt eine andere Container-Laufzeit. | The service uses a different container runtime. |
| composeWarnings.group_add | Der Dienst erhält zusätzliche Gruppenrechte. | The service gets extra group rights. |
| composeWarnings.security_opt | Der Dienst nutzt eine Sicherheitsoption. Prüfe, ob sie nötig ist. | The service uses a security option. Check whether it is needed. |
| composeWarnings.pid | Der Dienst teilt den Prozessraum mit dem Server oder einem anderen Container. | The service shares the process space with the server or another container. |
| composeWarnings.ipc | Der Dienst teilt den IPC-Raum mit dem Server oder einem anderen Container. | The service shares the IPC space with the server or another container. |
| composeWarnings.uts | Der Dienst teilt den Hostnamen mit dem Server. | The service shares the host name with the server. |
| composeWarnings.cgroup | Der Dienst teilt die Cgroup mit dem Server oder einem anderen Container. | The service shares the cgroup with the server or another container. |
| composeWarnings.userns_mode | Der Dienst umgeht den Benutzernamensraum des Servers. | The service bypasses the server's user namespace. |
| composeWarnings.network_mode | Der Dienst nutzt das Netzwerk des Servers oder eines anderen Containers. | The service uses the network of the server or another container. |
| composeWarnings.post_start | Ein Hook führt beim Start einen Befehl im Container aus. Prüfe ihn. | A hook runs a command in the container at start. Check it. |
| composeWarnings.pre_stop | Ein Hook führt beim Stoppen einen Befehl im Container aus. Prüfe ihn. | A hook runs a command in the container at stop. Check it. |
| composeWarnings.bind | Der Dienst bindet einen Ordner des Servers ein. Prüfe Quelle und Ziel. | The service mounts a folder from the server. Check source and target. |
| composeWarnings.bind_docker_socket | Der Dienst bindet den Docker-Socket ein. Das gibt root-Rechte auf dem Server. | The service mounts the Docker socket. That gives root rights on the server. |
| composeWarnings.bind_option | Der Bind-Mount nutzt besondere Optionen. Prüfe sie. | The bind mount uses special options. Check them. |
| composeWarnings.bind_unreadable | Dein Konto kann {path} nicht lesen. Der Container erhält den Ordner trotzdem. Prüfe die Rechte. | Your account cannot read {path}. The container still gets the folder. Check the permissions. |
| composeWarnings.policy_bind_root | Der Bind-Mount liegt außerhalb der Ordner, die die Server-Richtlinie freigibt. | The bind mount lies outside the folders the server policy allows. |
| composeWarnings.bind_contains_project | Ein beschreibbarer Bind enthält die Compose-Datei. Der Container kann sie beim nächsten Bereitstellen ändern. | A writable bind contains the Compose file. The container can change it on the next deployment. |
| composeWarnings.bind_owner_manual | Die Benutzer-ID des Dienstes gehört nicht dir. Ändere den Besitzer des Ordners von Hand. Der Befehl unten hilft. | The service's user ID is not yours. Change the folder owner by hand. The command below helps. |
| composeWarnings.source_parent_writable | Ein Ordner über dieser Quelle ist für andere schreibbar. Andere können die Quelle austauschen. | A folder above this source is writable by others. They can replace the source. |
| composeWarnings.volume_driver_opts | Das Volume hat Treiberoptionen. Prüfe sie vor dem Bereitstellen. | The volume has driver options. Check them before you deploy. |
| composeWarnings.volume_config_diverged | Änderung wird nicht angewendet. Daten bleiben. | Change is not applied. Data stays. |
| composeWarnings.volume_driver | Das Volume nutzt einen anderen Treiber als local. | The volume uses a driver other than local. |
| composeWarnings.network_driver | Das Netzwerk nutzt den Treiber {driver}. Es verbindet den Stack mit dem Netz des Servers. | The network uses the driver {driver}. It connects the stack to the server's network. |
| composeWarnings.network_config_diverged | Die Netzeinstellungen weichen vom vorhandenen Netz ab. Das Bereitstellen kann den Stack angehalten zurücklassen. Ältere Compose-Versionen wenden die Änderung nicht an. | The network settings differ from the existing network. Deployment can leave the stack stopped. Older Compose versions do not apply the change. |
| composeWarnings.foreign_resource | Netzwerk oder Volume gehört zu einem anderen Projekt. Dein Stack nutzt es mit. | The network or volume belongs to another project. Your stack shares it. |
| composeWarnings.logging_remote | Die Logs verlassen den Server über den Treiber {driver}. | The logs leave the server through the driver {driver}. |
| composeWarnings.reserved_port | Der Port {port} ist für Dockpit reserviert. Prüfe, ob er frei sein soll. | The port {port} is reserved for Dockpit. Check whether it should be free. |
| composeWarnings.name_ignored | Der Name in der Datei wird ignoriert. Dockpit nutzt den Stack-Namen. | The name in the file is ignored. Dockpit uses the stack name. |
| composeWarnings.override_ignored | Dockpit wertet Override-Dateien im Ordner nicht aus. Übernimm wichtige Angaben in die Compose-Datei. | Dockpit does not read override files in the folder. Move important settings into the Compose file. |
| composeWarnings.dotenv_differs | Docker Compose auf der Konsole liest eine andere .env-Datei. Dockpit nutzt die Variablen dieses Stacks. | Docker Compose on the console reads another .env file. Dockpit uses the variables of this stack. |
| composeWarnings.orphaned_services | Diese Dienste gehören nicht mehr zum Stack. Sie laufen weiter: {names}. | These services no longer belong to the stack. They keep running: {names}. |
| composeWarnings.dotenv_included | Eine eingebundene Datei liest eine eigene .env. Dockpit prüft sie mit. | An included file reads its own .env. Dockpit checks it too. |
| composeWarnings.unreviewed_key | Dockpit hat den Schlüssel {path} noch nicht bewertet. Prüfe, was er bewirkt. | Dockpit has not reviewed the key {path} yet. Check what it does. |
| composeWarnings.policy_registry | Das Image stammt aus einer Registry, die die Server-Richtlinie nicht freigibt. | The image comes from a registry the server policy does not allow. |
| composeWarnings.policy_host_network | Die Server-Richtlinie erlaubt das Host-Netzwerk nicht. | The server policy does not allow the host network. |
| composeWarnings.policy_cap_add | Die Server-Richtlinie erlaubt diese Capability nicht. | The server policy does not allow this capability. |
| composeWarnings.policy_device | Die Server-Richtlinie erlaubt dieses Gerät nicht. | The server policy does not allow this device. |
| composeWarnings.policy_unreadable | Die Server-Richtlinie ist nicht lesbar. Dockpit kann sie nicht vergleichen. | The server policy is unreadable. Dockpit cannot compare against it. |

---

## 8. Bereitstellen-Dialog

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.deploy.title | Stack {name} bereitstellen? | Deploy stack {name}? | Dialogtitel, `role="alertdialog"` |
| compose.deploy.summary | Dockpit startet die Dienste dieser Datei. Container, die sich ändern, werden ersetzt. | Dockpit starts the services in this file. Containers that change are replaced. | Einleitung |
| compose.deploy.owner | Eigentümer: {owner} | Owner: {owner} | Metadaten |
| compose.deploy.at | Geprüft am {time} | Checked on {time} | Metadaten |
| compose.deploy.images | Images | Images | Abschnitt |
| compose.deploy.inputs | Eingabedateien und Binds | Input files and binds | Abschnitt |
| compose.deploy.resolvedPath | Aufgelöst: {path} | Resolved: {path} | Zeile je Eingabe, immer mit Zielpfad |
| compose.deploy.resolvedNote | Ein Symlink kann auf andere Dateien zeigen. Maßgeblich ist der aufgelöste Pfad. | A symlink can point to other files. The resolved path counts. | Hinweis |
| compose.deploy.commands | Befehle | Commands | Aufklapper |
| compose.deploy.forceRecreate | Alle Dienste werden neu erstellt. Ein Secret oder eine Konfiguration hat sich geändert. | All services are recreated. A secret or config has changed. | Bei `forceRecreate` |
| compose.deploy.warnings.title | Neue Hinweise | New notices | Abschnitt |
| compose.deploy.warnings.intro | Diese Hinweise sind neu oder haben sich geändert. Bestätige sie, um fortzufahren. | These notices are new or changed. Confirm them to continue. | Einleitung |
| compose.deploy.warnings.ack | Ich habe die Hinweise gelesen und bestätige sie. | I have read the notices and confirm them. | Kontrollkästchen |
| compose.deploy.takeover.title | Fremdes Projekt übernehmen | Take over foreign project | Abschnitt |
| compose.deploy.takeover.body | Die bisherigen Container werden ersetzt. Daten ziehen nicht mit um. Das frühere Werkzeug, etwa Portainer, darf den Stack dann nicht mehr bereitstellen. | The existing containers are replaced. Data does not move with them. The earlier tool, such as Portainer, may then no longer deploy the stack. | Dialogtext, Pflicht |
| compose.deploy.takeover.replaces | Wird ersetzt: {names} | Replaced: {names} | Liste |
| compose.deploy.takeover.emptyVolumes | Neue, leere Volumes: {names} | New, empty volumes: {names} | Liste |
| compose.deploy.takeover.origin | Bisheriger Ordner: {path} | Previous folder: {path} | Herkunft |
| compose.deploy.takeover.typeName | Zum Bestätigen „{name}“ eingeben | Type „{name}“ to confirm | Nutzt `confirm.typeName` |
| compose.deploy.foreignDraft.title | Andere können Eingaben ändern | Others can change the inputs | Abschnitt |
| compose.deploy.foreignDraft.body | Andere Admins können Dateien schreiben, die dieser Stack einliest. Prüfe Images, Pfade und Variablen. | Other admins can write files this stack reads. Check images, paths and variables. | Dialogtext |
| compose.deploy.foreignDraft.reasons | Gründe | Reasons | Überschrift |
| compose.deploy.foreignDraft.ack | Ich habe die Eingaben geprüft und stelle sie mit meinen Rechten bereit. | I have checked the inputs and deploy them with my rights. | Kontrollkästchen |
| compose.draft.reason.others_writable | Andere Admins können Eingabedateien oder deren Ordner schreiben. | Other admins can write input files or their folders. | `draft.reasons` |
| compose.draft.reason.not_owner | Du bist nicht der Eigentümer. Der Eigentümer ändert die Variablen. | You are not the owner. The owner changes the variables. | `not_owner` |
| compose.draft.reason.owner_changed | Der Eigentümer hat gewechselt. | The owner has changed. | `owner_changed` |
| compose.draft.reason.container_writable | Ein Container kann eine Eingabe beschreiben. | A container can write an input. | `container_writable` |
| compose.draft.reason.bind_contains_project | Ein beschreibbarer Bind enthält die Compose-Datei. | A writable bind contains the Compose file. | `bind_contains_project` |
| compose.deploy.pull.label | Images laden | Pull images | Feldlabel |
| compose.deploy.pull.missing | Nur fehlende laden | Pull missing only | Option, `missing` |
| compose.deploy.pull.always | Immer laden | Always pull | Option, `always` |
| compose.deploy.pull.help | Immer laden prüft jedes Image in der Registry. | Always pull checks each image in the registry. | Hilfetext |
| compose.deploy.wait.label | Wartezeit je Dienst | Wait time per service | Feldlabel |
| compose.deploy.wait.help | Dockpit wartet so lange, bis der Dienst läuft. Erlaubt sind 10 bis 600 Sekunden. | Dockpit waits until the service runs. Allowed are 10 to 600 seconds. | Hilfetext |
| compose.deploy.wait.unit | {seconds} s | {seconds} s | Einheit, mit U+00A0 |
| compose.deploy.expired | Die Prüfung ist abgelaufen. Prüfe den Stack erneut. | The check has expired. Check the stack again. | `denied` |
| compose.deploy.conflict | Seit der Prüfung hat sich etwas geändert. Prüfe den Stack erneut. | Something changed since the check. Check the stack again. | `conflict` |
| compose.deploy.submit | Bereitstellen | Deploy | Button |
| compose.deploy.submitBusy | Wird bereitgestellt … | Deploying … | Button im Ladezustand |
| compose.deploy.cancel | Abbrechen | Cancel | Nutzt `common.cancel` |

### Prüfergebnis (Plan)

| Schlüssel | de | en |
|---|---|---|
| compose.plan.title | Plan | Plan |
| compose.plan.services | Dienste: {names} | Services: {names} |
| compose.plan.exists | Vorhanden | Exists |
| compose.plan.missing | Fehlt | Missing |
| compose.plan.external | Extern | External |
| compose.plan.created | Wird angelegt | Will be created |
| compose.plan.check.file | Datei prüfen | Check file |
| compose.plan.check.deployed | Bereitgestellten Stand prüfen | Check deployed version |
| compose.plan.orphans | Verwaiste Dienste: {names} | Orphaned services: {names} |

---

## 9. Vorherigen Stand bereitstellen

| Schlüssel | de | en |
|---|---|---|
| compose.previous.button | Vorherigen Stand bereitstellen | Deploy previous version |
| compose.previous.help | Dockpit stellt den zuletzt erfolgreich bereitgestellten Stand wieder bereit. Daten in Volumes und Ordnern bleiben. | Dockpit deploys the last successfully deployed version again. Data in volumes and folders stays. |
| compose.previous.newServices | Neu hinzugekommene Dienste laufen weiter als verwaiste Dienste. | Newly added services keep running as orphaned services. |
| compose.previous.imageNote | Ein Image-Tag zeigt inzwischen auf ein anderes Image. Dockpit nutzt das gespeicherte Image. | An image tag now points to another image. Dockpit uses the saved image. |
| compose.previous.unavailable | Der vorherige Stand ist nicht verfügbar. Ein Image fehlt oder es gibt keinen gespeicherten Stand. | The previous version is unavailable. An image is missing or no version was saved. |

---

## 10. Aktualisieren, Starten, Stoppen

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.update.button | Aktualisieren | Update | Button |
| compose.update.help | Lädt die Images neu und ersetzt Container, deren Image sich ändert. Grundlage ist der bereitgestellte Stand. | Reloads the images and replaces containers whose image changes. The deployed version is the base. | Hilfetext |
| compose.update.notEffective | Seit dem letzten Bereitstellen geänderte Variablen und Dateien wirken nicht. | Variables and files changed since the last deployment do not take effect. | Warnung im Dialog, nie versteckt |
| compose.update.submit | Images aktualisieren | Update images | Button |
| compose.action.stop | Stoppen | Stop | Button |
| compose.action.start | Starten | Start | Button |
| compose.action.stopAria | Stack {name} stoppen | Stop stack {name} | aria-label |
| compose.action.startAria | Stack {name} starten | Start stack {name} | aria-label |
| compose.action.stopHelp | Dockpit stoppt die Container dieses Stacks. Fremde Container bleiben unberührt: {names}. | Dockpit stops the containers of this stack. Foreign containers stay untouched: {names}. | Tooltip; Liste nur bei Fremden |
| compose.action.startHelp | Dockpit startet die Container dieses Stacks in der richtigen Reihenfolge. | Dockpit starts the containers of this stack in the right order. | Tooltip |
| compose.action.done | Stack {name} gestoppt. | Stack {name} stopped. | Erfolg |
| compose.action.startedDone | Stack {name} gestartet. | Stack {name} started. | Erfolg |
| compose.action.busy | Ein anderer Vorgang läuft. Versuche es gleich noch einmal. | Another task is running. Try again shortly. | `busy` |

---

## 11. Fortschritt (Job-Ansicht)

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.job.title | Stack wird bereitgestellt | Deploying stack | Titel |
| compose.job.running | {name} wird bereitgestellt … | Deploying {name} … | Live-Region zu Beginn |
| compose.job.phase.folders | Ordner werden angelegt … | Creating folders … | `phase = folders` |
| compose.job.phase.up | Dienste werden bereitgestellt … | Deploying services … | `phase = up` |
| compose.job.phase.verify | Dienste werden geprüft … | Checking services … | `phase = verify` |
| compose.job.phase.done | Abgeschlossen. | Done. | `phase = done` |
| compose.job.outcome.applied | Stack bereitgestellt. | Stack deployed. | `outcome = applied` |
| compose.job.outcome.failed | Bereitstellen fehlgeschlagen. | Deployment failed. | `outcome = failed` |
| compose.job.outcome.cancelled | Abgebrochen. Container, die schon gestartet sind, bleiben. | Cancelled. Containers that already started remain. | `outcome = cancelled` |
| compose.job.outcome.interrupted | Unterbrochen. Der zuletzt erfolgreiche Stand bleibt gespeichert. | Interrupted. The last successful version stays saved. | `outcome = interrupted` |
| compose.job.reason.state | Dockpit konnte den Stand nicht speichern. Prüfe den Stack, bevor du es erneut versuchst. | Dockpit could not save the state. Check the stack before you try again. | `reason = state` |
| compose.job.reason.folders | Ein Bind-Ordner konnte nicht angelegt werden. Prüfe Rechte und Pfad. | A bind folder could not be created. Check permissions and path. | `reason = folders` |
| compose.job.reason.sandbox | Die Sicherung des Hintergrunddienstes ist fehlgeschlagen. Es wurde nichts ausgeführt. | The sandbox of the background service failed. Nothing was run. | `reason = sandbox` |
| compose.job.reason.unit | Der Hintergrunddienst ist nicht sauber beendet. Prüfe den Stack, bevor du es erneut versuchst. | The background service did not stop cleanly. Check the stack before you try again. | `reason = unit` |
| compose.job.reason.up | Docker Compose hat einen Fehler gemeldet. Die Ausgabe zeigt die Ursache. | Docker Compose reported an error. The output shows the cause. | `reason = up` |
| compose.job.reason.timeout | Das Bereitstellen hat 30 Minuten gedauert und wurde beendet. | Deployment took 30 minutes and was stopped. | `reason = timeout` |
| compose.job.reason.verify | Mindestens ein Dienst läuft nicht stabil. Die Dienste zeigen den Stand. | At least one service does not run stably. The services show the status. | `reason = verify` |
| compose.job.state.running | Läuft | Running | `services[].state` |
| compose.job.state.completed | Abgeschlossen | Completed | |
| compose.job.state.disabled | Deaktiviert (0 Replikate) | Disabled (0 replicas) | |
| compose.job.state.starting | Startet | Starting | |
| compose.job.state.unhealthy | Nicht gesund | Unhealthy | |
| compose.job.state.restarting | Startet ständig neu | Restarting repeatedly | |
| compose.job.state.exited | Beendet | Exited | |
| compose.job.state.created | Angelegt | Created | |
| compose.job.state.paused | Pausiert | Paused | |
| compose.job.state.dead | Defekt | Dead | |
| compose.job.state.missing | Fehlt | Missing | |
| compose.job.state.unknown | Noch offen | Still open | |
| compose.job.restarts.one | {n} Neustart | {n} restart | |
| compose.job.restarts.other | {n} Neustarts | {n} restarts | |
| compose.job.exitCode | Exit-Code {code} | Exit code {code} | |
| compose.job.lines | Ausgabe | Output | Abschnitt |
| compose.job.linesAria | Ausgabe von Docker Compose | Output from Docker Compose | aria-label |
| compose.job.cancel | Abbrechen | Cancel | Button, bei laufendem Job |
| compose.job.cancelHelp | Dockpit stoppt den laufenden Vorgang. Container, die schon gestartet sind, bleiben. | Dockpit stops the running task. Containers that already started remain. | Tooltip |
| compose.job.cancelling | Wird abgebrochen … | Cancelling … | Button im Ladezustand |
| compose.job.cancelFailed | Der Abbruch hat nicht geklappt. Prüfe den Stack. | Cancelling failed. Check the stack. | Fehler |
| compose.job.createdFolders | Dockpit hat diese Ordner angelegt: {path} | Dockpit created these folders: {path} | Liste |
| compose.job.statusAt | Stand {time} | Status at {time} | Zeitstempel |
| compose.job.elevationExpired | Der Verwaltungszugriff ist abgelaufen. Das Bereitstellen läuft auf dem Server weiter. | Administrative access has expired. The deployment keeps running on the server. | `elevation_required` beim Abfragen |
| compose.job.pollingStopped | Die Anzeige aktualisiert sich nicht mehr. Fordere den Zugriff erneut an, um den Stand zu sehen. | The display no longer updates. Request access again to see the status. | Zweiter Satz |
| compose.job.missing | Zu diesem Vorgang gibt es keinen Status mehr. Prüfe die Dienste in der Liste. | This task has no status any more. Check the services in the list. | `not_found` |
| compose.job.close | Schließen | Close | Button nach Ende |

---

## 12. Entfernen und Registrierung löschen (B5)

| Schlüssel | de | en | Kontext |
|---|---|---|---|
| compose.remove.button | Entfernen … | Remove … | Button |
| compose.remove.title | Stack {name} entfernen? | Remove stack {name}? | Dialogtitel |
| compose.remove.summary | Dockpit stoppt und entfernt Container und Netzwerke dieses Stacks. Das lässt sich nicht rückgängig machen. | Dockpit stops and removes the containers and networks of this stack. This cannot be undone. | Einleitung |
| compose.remove.keep | Die Compose-Datei und ihr Ordner bleiben immer auf dem Server. | The Compose file and its folder always stay on the server. | Hinweis |
| compose.remove.ownerOnly | Den gespeicherten Stand löscht nur der Eigentümer. | Only the owner deletes the saved version. | Hinweis bei Nicht-Eigentümer |
| compose.remove.containers | Container | Containers | Abschnitt |
| compose.remove.networks | Netzwerke | Networks | Abschnitt |
| compose.remove.volumes | Volumes | Volumes | Abschnitt |
| compose.remove.keptLabel | Bleibt erhalten | Stays | Abschnitt |
| compose.remove.none | Keine | None | Leerer Abschnitt |
| compose.remove.deleteVolumes | Volumes dieses Stacks löschen | Delete volumes of this stack | Kontrollkästchen |
| compose.remove.deleteVolumesHelp | Die Daten dieser Volumes gehen unwiderruflich verloren. | The data of these volumes is lost for good. | Hilfetext |
| compose.remove.reason.keep | Bleibt, weil Löschen nicht gewählt ist. | Stays, because deletion is not selected. | `keep` |
| compose.remove.reason.external | Extern. Dockpit fasst es nicht an. | External. Dockpit does not touch it. | `external` |
| compose.remove.reason.in_use | Noch von einem anderen Container genutzt. Bleibt erhalten. | Still used by another container. Stays. | `in_use` |
| compose.remove.reason.not_owned | Nicht eindeutig diesem Stack zugeordnet. Bleibt erhalten. | Not clearly assigned to this stack. Stays. | `not_owned` |
| compose.remove.reason.foreign | Gehört einem anderen Projekt. Bleibt erhalten. | Belongs to another project. Stays. | Fremdes Projekt |
| compose.remove.stopFirst | Dockpit stoppt laufende Container vor dem Entfernen. | Dockpit stops running containers before removal. | Hinweis |
| compose.remove.submit | Endgültig entfernen | Remove permanently | Button |
| compose.remove.submitBusy | Wird entfernt … | Removing … | Button im Ladezustand |
| compose.remove.done | Stack {name} entfernt. | Stack {name} removed. | Erfolg |
| compose.remove.partial | Teilweise entfernt. Prüfe den Rest und versuche es erneut. | Partly removed. Check the rest and try again. | `remove_partial` |
| compose.remove.uncertain | Unklar, ob das Entfernen gestartet ist. Prüfe den Stack in der Liste. | Unclear whether removal started. Check the stack in the list. | Keine Antwort |
| compose.unregister.button | Registrierung löschen … | Delete registration … | Button, nur Eigentümer |
| compose.unregister.title | Registrierung von {name} löschen? | Delete registration of {name}? | Dialogtitel |
| compose.unregister.body | Dockpit vergisst den Stack. Die Compose-Datei, ihr Ordner und die Container bleiben. | Dockpit forgets the stack. The Compose file, its folder and the containers stay. | Dialogtext |
| compose.unregister.deletes | Gespeicherte Variablen und der letzte Stand werden gelöscht. | Saved variables and the last version are deleted. | Liste |
| compose.unregister.exception | Das Konto des Eigentümers gibt es nicht mehr. Du löschst als Admin. Das Protokoll vermerkt den alten Eigentümer. | The owner's account no longer exists. You delete as admin. The log notes the former owner. | Nur Ausnahmefall N-2 |
| compose.unregister.blocked | Entferne zuerst die Container dieses Stacks. | Remove the containers of this stack first. | `busy` oder eigene Container vorhanden |
| compose.unregister.typeName | Zum Bestätigen „{name}“ eingeben | Type „{name}“ to confirm | Nutzt `confirm.typeName` |
| compose.unregister.submit | Registrierung löschen | Delete registration | Button |
| compose.unregister.submitBusy | Wird gelöscht … | Deleting … | Button im Ladezustand |
| compose.unregister.done | Registrierung von {name} gelöscht. | Registration of {name} deleted. | Erfolg |

---

## 13. Fehler mit Zusatzangaben

Die Codes `errors.compose_*` stehen in `de.json`. Hier die Texte für die `reason`-Werte. Die Tabelle der Fehler braucht keine neuen Codes.

| Schlüssel | de | en | Code |
|---|---|---|---|
| compose.error.file_unreadable.account | Dein Konto kann die Datei nicht lesen. Das Home des Eigentümers enthält den Ordner nicht mehr. | Your account cannot read the file. The owner's home no longer contains the folder. | `compose_file_unreadable`, `account` |
| compose.error.readonly.account | Das Konto oder das Home ist nicht mehr verwendbar. Der Stack bleibt nur lesbar. | The account or home is no longer usable. The stack stays read only. | `compose_file_readonly`, `account` |
| compose.error.readonly.owner | Ordner oder Datei gehören nicht dir. Nur der Eigentümer speichert. | The folder or file does not belong to you. Only the owner saves. | `compose_file_readonly`, `owner` |
| compose.error.dir.form | Der Pfad hat keine gültige Form. Gib einen absoluten Pfad an. | The path has no valid form. Enter an absolute path. | `compose_dir_invalid`, `form` |
| compose.error.dir.outside_home | Der Ordner liegt außerhalb deines Home-Ordners. | The folder is outside your home folder. | `outside_home` |
| compose.error.dir.hidden | Versteckte Ordner mit Punkt sind nicht erlaubt. | Hidden folders with a dot are not allowed. | `hidden` |
| compose.error.dir.symlink | Der Pfad enthält eine Verknüpfung. Gib den echten Pfad an. | The path contains a link. Enter the real path. | `symlink` |
| compose.error.dir.not_directory | Der Pfad ist kein Ordner. | The path is not a folder. | `not_directory` |
| compose.error.dir.in_use | Dieser Ordner gehört schon zu einem anderen Stack. | This folder already belongs to another stack. | `in_use` |
| compose.error.dir.dollar | Der Pfad darf kein $ enthalten. | The path must not contain $. | `compose_dir_invalid`, Ordnerregel |
| compose.error.unavailable.stack | Die Stack-Dateien sind auf diesem Server abgeschaltet. | Stack files are turned off on this server. | `compose_unavailable` |
| compose.error.owner_changed.hint | Prüfe die Besitzrechte auf dem Server. Der Eigentümer muss den Stack wieder übernehmen. | Check the ownership on the server. The owner must take the stack back. | `compose_owner_changed` |

---

## 14. Offene Punkte für Kilian, Isabel und Elena

1. `en.json` fehlt im Repository. Die neue Datei braucht dieselbe Key-Menge wie `de.json`. Vor dem Merge den i18n-Test ausführen.
2. Die Befund- und Warnungstexte `composeFindings.*` und `composeWarnings.*` brauchen einen eigenen Test. Er prüft, dass jeder Code aus `docs/API.md` einen Key hat.
3. `compose.error.*` und `compose.vars.error.*` sind Zusatztexte zu bestehenden Codes. Kilian entscheidet, ob sie als Reason-Map im Code liegen.
4. Die Warnung „Wer Stacks bereitstellt, hat praktisch root auf diesem Server.“ (C-4) steht nur hier. Elena prüft, ob sie auch auf der Liste erscheinen soll.
5. Die Pfadfehler nennen Ordner wie `/tmp` und `/usr/lib/modules` im Text. Das bleibt nötig, damit Nutzer den Grund verstehen.
6. Duzform durchgehend. Die Spec schreibt teilweise „Sie“. Dieser Vorschlag folgt der bestehenden `de.json`.
7. Geschützte Leerzeichen gelten nur für `compose.deploy.wait.unit` und künftige Einheiten. Bestandskeys bleiben unverändert.
8. Keine Anzahl-Angabe zu Keys in diesem Vorschlag. Kilian zählt beim Übernehmen.
