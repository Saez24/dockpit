# Container-Bearbeitung: UX-Copy und i18n-Keys

Autor: Jelena (UX-Copy). Quelle der Regeln: `backend/internal/dockeredit/spec.go`.
Status: Vorschlag. `src/i18n/de.json` ist noch nicht geändert. Keys und Werte folgen dem Muster der bestehenden Datei (`containers.*`, `edit.*`, `errors.*`).

Konventionen:
- Platzhalter wie in `de.json`: `{name}`, `{n}`, `{max}`.
- Plurale: zwei Keys mit Suffix `.one` und `.other`. Der Component wählt den Key.
- Kommazahlen: deutsches Dezimalkomma (`1,5`).
- Einheiten `MiB`, `GiB`, `k`, `m`, `g` sind Literale im Code. Sie brauchen keinen Key.
- Felder ohne Wert setzen den Wert aus dem Image oder den Docker-Standard. Das steht im Hinweis.

## Grunddaten

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.basics | Grunddaten | Abschnittstitel |
| edit.form.name.label | Name | Feldlabel |
| edit.help.name | Andere Container und Verknüpfungen sprechen diesen Container über den Namen an. Zum Bestätigen zählt weiterhin der bisherige Name. | Zwei Sätze, Hinweis unter dem Feld. Bestätigung nutzt den aktuellen (alten) Namen. |
| edit.form.name.renamed | Der Name ändert sich beim Ersetzen. | Nur sichtbar, wenn der Name geändert ist. |
| edit.validation.name.format | Erlaubt sind Buchstaben, Ziffern, Punkt, Unterstrich und Bindestrich. Der Name hat 2 bis 63 Zeichen. | Entspricht `reName`. |
| edit.validation.name.backup | Namen mit „-dockpit-bak-“ sind für Sicherungscontainer reserviert. | Code `name_reserved`: `-dockpit-bak-` an beliebiger Stelle, ohne Groß-/Kleinschreibung (Stand 2026-11-28, gilt für Anlegen und Bearbeiten). |
| edit.image | Image | Bestehender Key, wiederverwenden. |
| edit.help.image | Das Image muss lokal vorhanden sein. | Ergänzt `errors.image_missing`. |
| edit.validation.image.format | Prüfe die Schreibweise des Image-Namens. | Client-seitige Prüfung. |
| edit.form.restart.label | Neustart-Richtlinie | Feldlabel |
| edit.form.restart.no | Nie | Option `no` |
| edit.form.restart.always | Immer | Option `always` |
| edit.form.restart.unlessStopped | Außer bei manuellem Stopp | Option `unless-stopped` |
| edit.form.restart.onFailure | Bei Fehler | Option `on-failure` |
| edit.help.restart | Legt fest, wann Docker den Container neu startet. | |
| edit.form.restart.retries.label | Wiederholungen | Nur sichtbar bei „Bei Fehler“. Bei anderen Richtlinien muss der Wert 0 sein. |
| edit.help.restart.retries | Anzahl der Neustartversuche. 0 bedeutet unbegrenzt. | Docker-Semantik. Mit Gregor bestätigen. |
| edit.validation.retries.range | Zwischen 0 und 100. | Auch für Healthcheck-Wiederholungen. |

## Netzwerk

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.network | Netzwerk | Abschnittstitel. Verwendet denselben Begriff wie `containers.colNetworks`. |
| edit.form.network.mode.label | Netzwerkmodus | Feldlabel |
| edit.form.network.mode.bridge | Bridge | Option `bridge` |
| edit.form.network.mode.none | Kein Netzwerk | Option `none` |
| edit.form.network.mode.custom | Eigene Netzwerke | Option `custom` |
| edit.form.network.mode.host | Host-Netzwerk | Option `host`. Nur verfügbar, wenn der Server es erlaubt. |
| edit.help.network.mode.bridge | Standardnetz von Docker. Der Container erhält eine eigene Adresse. | |
| edit.help.network.mode.none | Der Container hat keine Netzwerkverbindung. | |
| edit.help.network.mode.custom | Der Container hängt an mindestens einem Netzwerk. | |
| edit.help.network.mode.host | Der Container nutzt die Netzwerke des Servers direkt. | |
| edit.form.network.list.label | Netzwerke | Überschrift der Anhänge |
| edit.form.network.add | Netzwerk hinzufügen | Button |
| edit.form.network.empty | Noch kein Netzwerk. Füge mindestens eines hinzu. | Leerzustand bei „Eigene Netzwerke“ |
| edit.form.network.name.label | Netzwerkname | Feldlabel |
| edit.form.network.ipv4.label | IPv4-Adresse | Feldlabel |
| edit.form.network.ipv6.label | IPv6-Adresse | Feldlabel |
| edit.form.network.mac.label | MAC-Adresse | Feldlabel |
| edit.form.network.aliases.label | Aliase | Feldlabel |
| edit.form.network.alias.add | Alias hinzufügen | Button |
| edit.form.network.aliases.empty | Keine Aliase. | Leerzustand |
| edit.help.network.aliases | Weitere Namen, unter denen andere Container diesen erreichen. | |
| edit.help.network.ipv4 | Leer lassen, damit Docker eine Adresse vergibt. | |
| edit.help.network.ipv6 | Optional. Leer lassen für die Vorgabe von Docker. | |
| edit.help.network.mac | Optional. Kleinbuchstaben, z. B. 02:42:ac:11:00:02. | |
| edit.row.network.remove | Netzwerk {name} entfernen | Row-Action, aria-label |
| edit.row.alias.remove | Alias {alias} entfernen | Row-Action, aria-label |
| edit.validation.network.required | Wähle mindestens ein Netzwerk. | Bei „Eigene Netzwerke“ |
| edit.validation.network.max | Höchstens {max} Netzwerke sind erlaubt. | |
| edit.validation.network.name | Erlaubt sind Buchstaben, Ziffern, Punkt, Unterstrich und Bindestrich. Die Namen host, none, bridge und default sind reserviert. | |
| edit.validation.network.onlyCustom | Eigene Netzwerke gibt es nur im Modus „Eigene Netzwerke“. | Greift nur bei inkonsistentem Zustand. |
| edit.validation.network.duplicate | Dieses Netzwerk ist schon eingetragen. | |
| edit.validation.alias.format | Erlaubt sind Buchstaben, Ziffern und Bindestrich. Höchstens 63 Zeichen. | Entspricht `reHostLabel`. |
| edit.validation.alias.max | Höchstens {max} Aliase je Netzwerk. | |
| edit.validation.ipv4 | Gib eine gültige IPv4-Adresse an, z. B. 172.20.0.10. | |
| edit.validation.ipv6 | Gib eine gültige IPv6-Adresse an. IPv4-Adressen gehören ins IPv4-Feld. | |
| edit.validation.mac | Gib eine gültige MAC-Adresse an, z. B. 02:42:ac:11:00:02. Das erste Paar muss auf 0, 2, 4, 6, 8, a, c oder e enden. | Unicast-Regel aus `validUnicastMAC`. |

## Mounts

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.mounts | Mounts | Abschnittstitel. Die Art heißt „Bind-Mount“, wie in `containers.mounts`. |
| edit.form.mounts.add | Mount hinzufügen | Button |
| edit.form.mounts.empty | Keine Mounts. Füge einen Ordner, ein Volume oder tmpfs hinzu. | Leerzustand |
| edit.form.mount.type.label | Art | Feldlabel |
| edit.form.mount.type.bind | Bind-Mount | Option `bind` |
| edit.form.mount.type.volume | Volume | Option `volume` |
| edit.form.mount.type.tmpfs | tmpfs | Option `tmpfs`. Name bleibt klein. |
| edit.form.mount.source.bind | Pfad auf dem Server | Feldlabel bei `bind` |
| edit.form.mount.source.volume | Volume-Name | Feldlabel bei `volume` |
| edit.help.mount.source.bind | Absoluter Pfad auf dem Server, z. B. /srv/daten. | |
| edit.help.mount.source.volume | Name des Docker-Volumes, z. B. daten. | |
| edit.form.mount.target.label | Ziel im Container | Feldlabel |
| edit.help.mount.target | Absoluter Pfad im Container, z. B. /data. | |
| edit.form.mount.readOnly.label | Nur lesen | Toggle |
| edit.help.mount.readOnly | Der Container kann die Daten nur lesen. | |
| edit.form.mount.tmpfsSize.label | Größe | Feld bei `tmpfs`, Einheit MiB oder GiB |
| edit.help.mount.tmpfsSize | Höchstens 16 GiB. Leer lassen für die Vorgabe von Docker. | |
| edit.form.mount.tmpfsMode.label | Rechte | Feld bei `tmpfs` |
| edit.help.mount.tmpfsMode | Oktal, z. B. 1777 oder 0755. | Maximal 1777. |
| edit.row.mount.remove | Mount {target} entfernen | Row-Action, aria-label |
| edit.validation.mount.type | Diese Art von Mount ist nicht erlaubt. | Code `mount_type` |
| edit.validation.mount.target | Gib einen absoluten Zielpfad an, nicht „/“. Die Zeichen „:“ und „,“ sind nicht erlaubt. | |
| edit.validation.mount.targetDuplicate | Dieser Zielpfad ist schon belegt. | |
| edit.validation.mount.bindSource | Gib einen absoluten Pfad ohne „..“ an. Die Zeichen „:“ und „,“ sind nicht erlaubt. | |
| edit.validation.mount.volumeName | Erlaubt sind Buchstaben, Ziffern, Punkt, Unterstrich und Bindestrich. | |
| edit.validation.mount.tmpfsSize | Zwischen 0 und 16 GiB. | |
| edit.validation.mount.tmpfsMode | Gib die Rechte oktal an, höchstens 1777. | |

## Ports

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.ports | Ports | Abschnittstitel. Entspricht `containers.colPorts`. |
| edit.form.ports.add | Port hinzufügen | Button |
| edit.form.ports.empty | Keine Ports veröffentlicht. | Leerzustand |
| edit.form.port.container.label | Container-Port | Feldlabel |
| edit.form.port.protocol.label | Protokoll | Select: TCP, UDP, SCTP als Literale |
| edit.form.port.hostIp.label | Host-IP | Feldlabel |
| edit.form.port.hostPort.label | Host-Port | Feldlabel |
| edit.help.port.container | Zwischen 1 und 65535. | |
| edit.help.port.hostIp | Leer lassen für alle Adressen des Servers. | |
| edit.help.port.hostPort | Leer lassen oder 0 für einen zufälligen Port. | |
| edit.form.port.publishAll.label | Ports aus dem Image veröffentlichen | Toggle, entspricht `publishAllPorts` |
| edit.help.port.publishAll | Docker wählt für jeden Port einen freien Host-Port. | |
| edit.row.port.remove | Port {port} entfernen | `{port}` z. B. „8080/tcp“. Row-Action. |
| edit.validation.port.containerRange | Der Container-Port liegt zwischen 1 und 65535. | |
| edit.validation.port.hostRange | Der Host-Port liegt zwischen 0 und 65535. | |
| edit.validation.port.hostIp | Gib eine gültige IP-Adresse ohne %-Zusatz an. | |
| edit.validation.port.duplicate | Diese Port-Zuordnung gibt es schon. | |
| edit.validation.port.hostDuplicate | Dieser Host-Port ist mit diesem Protokoll schon vergeben. | Code `duplicate`, Host-Port-Fall. |
| edit.validation.port.hostNetwork | Im Host-Netzwerk entfallen Port-Zuordnungen. | Regel nicht in `spec.go` gefunden. Siehe offene Punkte. |

## Variablen

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.env | Variablen | Abschnittstitel. Begriff „Variable“ überall, siehe Terme. |
| edit.form.env.add | Variable hinzufügen | Button |
| edit.form.env.empty | Keine Variablen gesetzt. | Leerzustand |
| edit.form.env.name.label | Name | Feldlabel |
| edit.form.env.value.label | Wert | Feld als `type="password"` mit Toggle |
| edit.form.env.show | Anzeigen | Toggle-Label, Zustand „Wert verborgen“ |
| edit.form.env.hide | Verbergen | Toggle-Label, Zustand „Wert sichtbar“ |
| edit.row.env.show | Wert von {name} anzeigen | Toggle, aria-label |
| edit.row.env.hide | Wert von {name} verbergen | Toggle, aria-label |
| edit.row.env.remove | Variable {name} entfernen | Row-Action, aria-label |
| edit.help.env.name | Beginnt mit Buchstabe oder Unterstrich. Erlaubt sind Ziffern, Punkt und Bindestrich. | |
| edit.help.env.value | Die Vorschau zeigt den Wert nur maskiert. | |
| edit.validation.env.name | Gib einen gültigen Namen an. Er beginnt nicht mit einer Ziffer. | Backend meldet nur das Feld `env`. Client prüft je Zeile. |
| edit.validation.env.duplicate | Die Variable {name} gibt es schon. | |
| edit.validation.env.valueTooLong | Der Wert ist zu lang. Höchstens 32 KiB. | |
| edit.validation.env.total | Die Variablen sind insgesamt zu groß. Höchstens 128 KiB. | |

## Labels

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.labels | Labels | Abschnittstitel |
| edit.form.labels.add | Label hinzufügen | Button |
| edit.form.labels.empty | Keine Labels gesetzt. | Leerzustand |
| edit.form.label.key.label | Schlüssel | Feldlabel |
| edit.form.label.value.label | Wert | Feldlabel |
| edit.help.label.reserved | Die Präfixe com.docker. und io.dockpit. sind reserviert. | |
| edit.help.label.privileged | Dieses Label steuert andere Dienste mit erhöhten Rechten. | Präfixe: traefik., caddy, ofelia. u. a. |
| edit.row.label.remove | Label {key} entfernen | Row-Action, aria-label |
| edit.validation.label.key | Gib einen gültigen Schlüssel an, z. B. app.name. | |
| edit.validation.label.duplicate | Dieser Schlüssel ist schon vergeben. | |
| edit.validation.label.reserved | Dieses Präfix ist reserviert. Wähle einen anderen Schlüssel. | Code `label_reserved` |
| edit.validation.label.privileged | Der Server gibt dieses Präfix nicht frei. Wähle einen anderen Schlüssel. | Code `label_privileged` |
| edit.validation.label.value | Der Wert ist zu lang. Höchstens 4 KiB. | |

## Geräte

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.devices | Geräte | Abschnittstitel |
| edit.form.devices.add | Gerät hinzufügen | Button |
| edit.form.devices.empty | Keine Geräte hinzugefügt. | Leerzustand |
| edit.form.device.path.label | Pfad | Feldlabel |
| edit.form.device.permissions.label | Rechte | Select |
| edit.form.device.perm.r | Lesen | Option `r` |
| edit.form.device.perm.w | Schreiben | Option `w` |
| edit.form.device.perm.rw | Lesen und Schreiben | Option `rw` |
| edit.help.device.path | Nur freigegebene Geräte sind erlaubt. Der Pfad bleibt im Container gleich. | |
| edit.row.device.remove | Gerät {path} entfernen | Row-Action, aria-label |
| edit.validation.device.notAllowed | Dieses Gerät ist auf dem Server nicht freigegeben. | Code `device_not_allowed` |
| edit.validation.device.duplicate | Dieses Gerät ist schon eingetragen. | |

## Erweitert

Untergruppen: Start, Ressourcen, Protokolle, Healthcheck, Stoppen, Laufzeit, Sicherheit, Hosts und DNS, Limits.

| key | Text | Hinweis |
|---|---|---|
| edit.form.section.advanced | Erweitert | Abschnittstitel |
| edit.form.advanced.group.start | Start | Untertitel |
| edit.form.advanced.command.label | Befehl | |
| edit.help.command | Ersetzt den Standardbefehl des Images. Die Vorschau zeigt ihn maskiert. | |
| edit.form.advanced.entrypoint.label | Einstiegspunkt | |
| edit.help.entrypoint | Ersetzt den Einstiegspunkt des Images. Der Standardbefehl kann entfallen. | Ergänzt Warnung `edit.entrypoint_drops_image_cmd`. |
| edit.form.advanced.workingDir.label | Arbeitsverzeichnis | |
| edit.help.workingDir | Absoluter Pfad im Container, z. B. /app. | |
| edit.form.advanced.user.label | Benutzer | |
| edit.help.user | Name oder UID, optional mit Gruppe, z. B. 1000:1000. | |
| edit.form.advanced.hostname.label | Hostname | |
| edit.help.hostname | Nicht im Host-Netzwerk. | Nur deaktiviert anzeigen, wenn Modus „Host-Netzwerk“. |
| edit.form.args.add | Eintrag hinzufügen | Button für Listen (Befehl, Einstiegspunkt) |
| edit.row.listItem.remove | {value} entfernen | Generisch für einfache Listen. `{value}` ist der Eintrag. |
| edit.validation.arg.tooLong | Dieser Eintrag ist zu lang. Höchstens 4 KiB. | |
| edit.validation.args.total | Die Einträge sind insgesamt zu lang. Höchstens 64 KiB. | |
| edit.validation.hostname.format | Erlaubt sind Buchstaben, Ziffern und Bindestrich. Höchstens 63 Zeichen. | |
| edit.validation.hostname.hostNetwork | Im Host-Netzwerk ist kein Hostname möglich. | |
| edit.validation.user.format | Gib einen Namen oder eine UID an, z. B. 1000:1000. | |
| edit.validation.path.absolute | Gib einen absoluten Pfad an, z. B. /app. Ohne „..“ und ohne Schrägstrich am Ende. | Gilt für Arbeitsverzeichnis. |
| edit.form.inherit | Wert aus dem Image | Option für nullable Felder: Befehl, Einstiegspunkt, Arbeitsverzeichnis, Benutzer, Hostname, Stopp-Signal, Wartezeit, Healthcheck |
| edit.help.inherit | Dockpit übernimmt den Wert aus dem Image. | |
| edit.form.custom | Eigene Einträge | Option neben „Wert aus dem Image“ bei Listen |
| edit.form.resources.noLimit | Kein Limit | Platzhalter bei Ressourcen mit 0 |
| edit.form.resources.memory.label | Speicher-Limit | Feld, Einheit MiB oder GiB |
| edit.help.resources.memory | Zwischen 6 MiB und 1 TiB. Ohne Wert gibt es kein Limit. | |
| edit.form.resources.reservation.label | Speicher-Reservierung | |
| edit.help.resources.reservation | Richtwert für den Speicherbedarf. Darf das Limit nicht überschreiten. | |
| edit.form.resources.swap.label | Swap | Select |
| edit.form.resources.swap.default | Docker-Standard | Option (Wert 0) |
| edit.form.resources.swap.unlimited | Unbegrenzt | Option (Wert -1) |
| edit.help.resources.swap | Nur mit Speicher-Limit. Mindestens so groß wie das Limit, höchstens 2 TiB. | Option „Eigener Wert“ ist die Größe in MiB oder GiB. |
| edit.form.resources.cpus.label | CPUs | Dezimalzahl |
| edit.help.resources.cpus | Zum Beispiel 1,5. Höchstens {count} CPUs auf diesem Server. | `{count}` = NumCPU. |
| edit.form.resources.cpuShares.label | CPU-Gewichtung | |
| edit.help.resources.cpuShares | Relativer Anteil bei CPU-Last, 2 bis 262144. | |
| edit.form.resources.cpuset.label | CPU-Kerne | |
| edit.help.resources.cpuset | Zum Beispiel 0-3,5. Ohne Wert gibt es keine Einschränkung. | |
| edit.form.resources.pids.label | Prozesslimit | Feld |
| edit.help.resources.pids | -1 bedeutet unbegrenzt. Höchstens 4194304. | |
| edit.validation.memory.range | Zwischen 6 MiB und 1 TiB. | |
| edit.validation.memory.reservation | Die Reservierung darf das Speicher-Limit nicht überschreiten. | |
| edit.validation.memory.swap | Swap braucht ein Speicher-Limit. Er muss mindestens so groß sein. | |
| edit.validation.cpus.range | Zwischen 0 und {count} CPUs. | |
| edit.validation.cpuShares.range | Zwischen 2 und 262144. | |
| edit.validation.cpuset | Gib Kerne im Format 0-3,5 an. | |
| edit.validation.pids.range | Zwischen -1 und 4194304. | |
| edit.form.logging.driver.label | Treiber | Select |
| edit.form.logging.driver.jsonFile | JSON-Datei | Option `json-file` |
| edit.form.logging.driver.local | Lokal | Option `local` |
| edit.form.logging.driver.none | Keine Protokolle | Option `none` |
| edit.form.logging.maxSize.label | Maximale Dateigröße | Nur bei `json-file` und `local` |
| edit.help.logging.maxSize | Zahl mit k, m oder g, z. B. 10m für 10 MiB. | |
| edit.form.logging.maxFile.label | Anzahl Dateien | Nur bei `json-file` und `local` |
| edit.help.logging.maxFile | Zwischen 1 und 100. | |
| edit.help.logging.none | Ohne Protokollierung entfallen Größe und Anzahl. | |
| edit.validation.logging.maxSize | Format: Zahl mit k, m oder g, z. B. 10m. | |
| edit.validation.logging.maxFile | Zwischen 1 und 100. | |
| edit.form.healthcheck.label | Healthcheck | Feldgruppe |
| edit.form.healthcheck.none | Keine Prüfung | Option (Test `NONE`) |
| edit.form.healthcheck.custom | Eigene Prüfung | Option |
| edit.form.healthcheck.type.label | Art | Select |
| edit.form.healthcheck.type.cmd | Befehl (CMD) | Option `CMD` |
| edit.form.healthcheck.type.shell | Shell-Befehl (CMD-SHELL) | Option `CMD-SHELL` |
| edit.form.healthcheck.test.label | Befehl | |
| edit.help.healthcheck.test | Zum Beispiel curl -f http://localhost/. Die Vorschau zeigt den Befehl maskiert. | |
| edit.form.healthcheck.interval.label | Intervall | Sekunden |
| edit.form.healthcheck.timeout.label | Timeout | Sekunden |
| edit.form.healthcheck.startPeriod.label | Startphase | Sekunden |
| edit.form.healthcheck.startInterval.label | Intervall in der Startphase | Sekunden |
| edit.help.healthcheck.duration | In Sekunden, 1 bis 3600. Leer lassen für die Vorgabe von Docker. | |
| edit.help.healthcheck.startInterval | In Sekunden, mindestens 1. Leer lassen für die Vorgabe von Docker. | |
| edit.form.healthcheck.retries.label | Wiederholungen | |
| edit.validation.healthcheck.test | Gib den Befehl an. | |
| edit.validation.healthcheck.duration | Zwischen 1 und 3600 Sekunden. | |
| edit.validation.healthcheck.startInterval | Mindestens 1 Sekunde. | |
| edit.form.stop.signal.label | Stopp-Signal | Feld |
| edit.help.stop.signal | Zum Beispiel SIGTERM. Beginnt mit SIG. | |
| edit.validation.stop.signal | Gib ein Signal wie SIGTERM an. | |
| edit.form.stop.timeout.label | Wartezeit beim Stoppen | Sekunden |
| edit.help.stop.timeout | In Sekunden, 0 bis 300. Danach beendet Docker den Container. | |
| edit.validation.stop.timeout | Zwischen 0 und 300 Sekunden. | |
| edit.form.advanced.group.runtime | Laufzeit | Untertitel |
| edit.form.runtime.init.label | Init-Prozess verwenden | Toggle, Feld `init` |
| edit.help.runtime.init | Startet einen kleinen Init-Prozess, der beendete Kindprozesse aufräumt. | |
| edit.form.runtime.readOnlyRootfs.label | Dateisystem schreibgeschützt | Toggle, Feld `readOnlyRootfs` |
| edit.help.runtime.readOnlyRootfs | Der Container kann sein Dateisystem nicht ändern. Mounts sind nicht betroffen. | |
| edit.form.runtime.tty.label | Terminal zuweisen | Toggle, Feld `tty` |
| edit.help.runtime.tty | Für interaktive Programme mit Terminal-Ausgabe. | |
| edit.form.runtime.openStdin.label | Eingabe offen halten | Toggle, Feld `openStdin` |
| edit.help.runtime.openStdin | Hält die Standardeingabe des Containers offen. | |
| edit.form.advanced.group.security | Sicherheit | Untertitel |
| edit.form.security.capAdd.label | Capabilities hinzufügen | Liste, Feld `capAdd` |
| edit.form.security.capDrop.label | Capabilities entfernen | Liste, Feld `capDrop` |
| edit.help.security.capAdd | Nur freigegebene Capabilities, z. B. NET_ADMIN. Das Präfix CAP_ ist optional. | |
| edit.help.security.capDrop | Mit dem Wert ALL entfällt jede Capability. | ALL ist ein Docker-Wert und bleibt unverändert. |
| edit.form.security.securityOpt.label | Keine neuen Rechte | Toggle, schreibt `no-new-privileges` in `securityOpt` |
| edit.help.security.securityOpt | Verhindert, dass Programme über Setuid-Dateien mehr Rechte erhalten. | |
| edit.form.security.groupAdd.label | Zusatzgruppen | Liste, Feld `groupAdd` |
| edit.help.security.groupAdd | Gruppenname oder numerische ID, höchstens 16. | |
| edit.validation.capability.format | Gib einen Namen wie NET_ADMIN an. Das Präfix CAP_ ist optional. | |
| edit.validation.capability.forbidden | Diese Capability ist nicht erlaubt. | Code `cap_forbidden`. Harte Sperre. |
| edit.validation.capability.notAllowed | Diese Capability ist auf dem Server nicht freigegeben. | Code `cap_not_allowed` |
| edit.validation.capability.duplicate | Diese Capability steht schon in der Liste. | |
| edit.validation.securityOpt | Nur „no-new-privileges“ ist erlaubt. | Code `security_opt` |
| edit.validation.groupAdd | Gib einen Gruppennamen oder eine numerische ID an. | |
| edit.validation.tooMany | Höchstens {max} Einträge erlaubt. | Generisch für alle Listen. Code `too_many`. |
| edit.validation.tooLong | Der Eintrag ist zu lang. | Code `too_long`, generisch. |
| edit.form.advanced.group.hosts | Hosts und DNS | Untertitel |
| edit.form.dns.extraHosts.label | Host-Einträge | Liste, Feld `extraHosts` |
| edit.form.dns.extraHosts.add | Host-Eintrag hinzufügen | Button |
| edit.form.dns.host.label | Name | Feld Host im Eintrag |
| edit.form.dns.ip.label | IP-Adresse | Feld im Eintrag |
| edit.help.dns.ip | IP-Adresse oder host-gateway. | |
| edit.row.host.remove | Host-Eintrag {host} entfernen | Row-Action, aria-label |
| edit.form.dns.servers.label | DNS-Server | Liste, Feld `dns` |
| edit.form.dns.search.label | Suchdomänen | Liste, Feld `dnsSearch` |
| edit.form.dns.options.label | DNS-Optionen | Liste, Feld `dnsOptions` |
| edit.help.dns.servers | IP-Adressen, höchstens 8. | |
| edit.help.dns.search | Domänen, höchstens 8, z. B. intern.example. | |
| edit.help.dns.options | Zum Beispiel ndots:2 oder edns0. | |
| edit.validation.dns.ip | Gib IP-Adressen an, z. B. 192.168.1.1. | |
| edit.validation.dns.domain | Gib einen gültigen Domänennamen an. | |
| edit.validation.dns.option | Erlaubt sind ndots, timeout, attempts, rotate, edns0 und use-vc. | |
| edit.validation.host.name | Gib einen gültigen Hostnamen an. | |
| edit.validation.host.ip | Gib eine IP-Adresse oder host-gateway an. | |
| edit.form.advanced.group.limits | Limits | Untertitel |
| edit.form.limits.shm.label | Shared Memory (/dev/shm) | Feld `shmSizeBytes`, Einheit MiB oder GiB |
| edit.help.limits.shm | Zwischen 1 MiB und 16 GiB. Leer lassen für die Vorgabe von Docker. | |
| edit.validation.shm.range | Zwischen 1 MiB und 16 GiB. | |
| edit.form.limits.ulimits.label | Ressourcengrenzen | Liste, Feld `ulimits` |
| edit.form.limits.ulimit.name.label | Grenze | Select |
| edit.form.limits.ulimit.nofile | Offene Dateien (nofile) | Option |
| edit.form.limits.ulimit.nproc | Prozesse (nproc) | Option |
| edit.form.limits.ulimit.soft | Weich | Feld |
| edit.form.limits.ulimit.hard | Hart | Feld |
| edit.help.limits.ulimits | Höchstens 2 Grenzen. nofile bis 1048576, nproc bis 65535. | |
| edit.row.ulimit.remove | Grenze {name} entfernen | Row-Action, aria-label |
| edit.validation.ulimit.soft | Die weiche Grenze darf die harte nicht überschreiten. | |
| edit.validation.ulimit.max | Höchstens {max} für {name}. | |

## JSON-Expertenmodus

| key | Text | Hinweis |
|---|---|---|
| edit.json.enable | JSON-Expertenmodus | Toggle, `aria-pressed` |
| edit.help.json.enable | Bearbeitet alle Felder als JSON. Änderungen gelten wie im Formular. | |
| edit.json.toForm | Zum Formular wechseln | Button. Gesperrt bei Fehlern, siehe unten. |
| edit.json.label | JSON-Konfiguration | Label des Textfelds. Ersetzt `edit.json` (EditSpec). |
| edit.help.json | Dieselben Felder wie im Formular. Unbekannte Felder lehnt Dockpit ab. | |
| edit.json.blocked | Zum Formular geht es erst, wenn das JSON gültig ist. | Hinweis neben dem gesperrten Button. |
| edit.validation.json.invalid | Das JSON ist ungültig. Prüfe Klammern, Kommas und Anführungszeichen. | |
| edit.validation.json.unknownKeys | Unbekannte Felder: {keys}. Entferne sie oder korrigiere die Schreibweise. | `{keys}` als kommagetrennte Liste, z. B. „imag, foo“. |
| edit.form.status.jsonApplied | Änderungen aus dem JSON übernommen. | Live-Region nach Wechsel zurück |

## Zustände, Status und Änderungen

| key | Text | Hinweis |
|---|---|---|
| edit.form.changed.label | Geändert | Marker neben geändertem Feld |
| edit.form.changed.aria | {field}: geändert | Screen-Reader-Text am Marker |
| edit.help.changed | Geänderte Felder gelten nach dem Ersetzen. | Unter dem Formularkopf |
| edit.form.status.added | {item} hinzugefügt. | Live-Region (`role="status"`) nach Hinzufügen |
| edit.form.status.removed | {item} entfernt. | Live-Region nach Entfernen |
| edit.form.item.env | Variable {name} | Platzhalter `{item}` für Statusmeldungen |
| edit.form.item.label | Label {key} | |
| edit.form.item.port | Port {port} | |
| edit.form.item.network | Netzwerk {name} | |
| edit.form.item.alias | Alias {alias} | |
| edit.form.item.mount | Mount {target} | |
| edit.form.item.device | Gerät {path} | |
| edit.form.item.host | Host-Eintrag {host} | |
| edit.form.count.variables.one | {n} Variable | Beispiel für Plural. Gleiches Muster für andere Listen. |
| edit.form.count.variables.other | {n} Variablen | |

## Allgemeine Validierung

| key | Text | Hinweis |
|---|---|---|
| form.required | Bitte ausfüllen. | Bestehender Key, wiederverwenden. Kein eigener `edit.validation.required`. |
| form.invalid | Bitte prüfe diese Eingabe. | Bestehender Key, Fallback für Serverfehler ohne Feldtext. |

## Terme (standardisiert)

- **Variable** (nicht „Umgebungsvariable“): kurz, passt zur Oberfläche. Der Abschnitt heißt „Variablen“. Die Vorschau nutzt denselben Begriff.
- **Mount** als Oberbegriff. Arten: „Bind-Mount“, „Volume“, „tmpfs“. Das passt zu `containers.mounts`.
- **Netzwerk** für Modi und Anhänge. Modi: „Bridge“, „Kein Netzwerk“, „Eigene Netzwerke“, „Host-Netzwerk“.
- **Port**: „Container-Port“, „Host-IP“, „Host-Port“. Protokolle bleiben TCP, UDP, SCTP.
- **Label**, **Capability** (mit CAP_-Präfix-Hinweis), **Healthcheck**, **Image**, **Volume**: unverändert.
- **Wert aus dem Image** für alle Felder mit Tristate (Nil-Wert). Booleans haben diese Option nicht.
- **Ersetzen** statt „Neu erstellen“, passend zu `edit.apply`.
- **Sekunden**, **MiB**, **GiB** ausgeschrieben im Label. Im Feld selbst nur die Zahl.
- Kein „alle“, „vollständig“, „ausschließlich“, „keinerlei“. Ausnahme: der Docker-Wert `ALL`.

## Offene Punkte für Gregor, Lars und Kilian

1. **Ports im Host-Netzwerk**: Die Regel steht nicht in `spec.go`. Docker ignoriert Ports in diesem Modus. Entscheiden: Blocker (Validierung) oder nur Hinweis. Der Text `edit.validation.port.hostNetwork` gilt für beides.
2. **Nil statt leer**: Die Oberfläche muss bei Listen zwischen „Wert aus dem Image“ (nil) und „Eigene Einträge, leer“ (leeres Slice) unterscheiden. Sonst geht die Semantik verloren. Gilt für Befehl, Einstiegspunkt, Healthcheck und Listen wie `capAdd`.
3. **Retry-Wert 0**: Hinweis „0 bedeutet unbegrenzt“ folgt der Docker-Semantik. Bitte bestätigen.
4. **Gerätepfad**: Die Regel `deviceShape` ist nicht in `spec.go` sichtbar. Der Text nennt keine Form. Ergänzen, sobald bekannt.
5. **Violation-Codes**: Client-Keys sollten die Backend-Codes abbilden: `invalid_value`, `too_many`, `too_long`, `duplicate`, `label_reserved`, `label_privileged`, `network_host_not_allowed`, `device_not_allowed`, `cap_forbidden`, `cap_not_allowed`, `mount_type_forbidden`, `security_opt_forbidden`. (Korrigiert am 2026-11-27 nach `violation.go`. Die Codes `host_network`, `mount_type` und `security_opt` gibt es so nicht. `host_network` ist nur die Server-Warnung.) Der Key `edit.host_network` ist schon eine Warnung („Der Container verwendet das Netzwerk des Hosts.“). Daher heißt der Validierungstext `edit.validation.hostNetwork`. Hinweis: `edit.validation.host_network` wäre ebenfalls möglich, ist aber näher an der Warnung.
6. **Ersetzte Keys**: `edit.advanced`, `edit.json` und `edit.reveal` verlieren mit dem Formular ihre Funktion. Nicht sofort löschen. Kilian entscheidet, wann sie fallen.
7. **Eigene Keys je Feld**: Die Keys sind je Feld gewählt. Kilian kann sie kürzen, aber Schlüsselnamen sollten stabil bleiben.
8. **Sensible Werte**: Env-Werte, Labels, Befehl, Einstiegspunkt und Healthcheck-Test werden in der Vorschau maskiert. Die Hilfetexte nennen das.

## Fortsetzung

```
[Jelena] Copy fertig: docs/specs/container-edit-form-copy.md
Offen: Port-Regel bei Host-Netzwerk klären (Gregor), Nil-vs-leer bei Listen (Gregor), Violation-Code-Mapping (Kilian).
Regeln: keine Em-Dashes, max 15 Wörter je Satz, aktive Sprache, keine Füllwörter, de.json unverändert.
```

## Entscheidungen zu den offenen Punkten (Teamlead, 2026-11-27, aus dem Backend-Code)

1. **Ports bei Host-Netzwerk:** `spec.go` lehnt Ports bei `network.mode = host` nicht ab, nur `hostname` (`spec.go:370`); der Server meldet die Warnung `host_network` (`service.go:682`). → Im Formular nur **Hinweis**, kein Blocker. Hostname bei Host-Netzwerk ist dagegen ein Fehler (Spiegel der Server-Regel).
2. **`null` vs. leere Liste:** wird mit den TS-Typen in Schritt 3 (Kilian) festgelegt; „Wert aus dem Image“ = `null`, „eigene leere Liste“ = `[]`.
3. **Restart-Wiederholungen:** `Validate` erlaubt bei `on-failure` 0–100 (`spec.go:743`, maßgeblich für die Vorschau; `engine_write.go:23` ist mit 0–1000 nur die äußere Grenze); 0 bedeutet bei `on-failure` Docker-seitig „unbegrenzt“. Text so belassen.
4. **Geräte:** freigebbar sind nur `/dev/dri`, `/dev/dri/renderD<N>`, `/dev/dri/card<N>` und `/dev/net/tun` (`device.go`, `deviceShape`). → Formular bietet diese als Auswahl an; der Hilfetext darf sie nennen.
5. **Violation-Mapping:** Kilian bestätigt bei der Umsetzung.
6. **Obsolete Schlüssel** (`edit.advanced`, `edit.json`, `edit.reveal`): im selben Commit entfernen, in dem das Formular sie ersetzt.

## Ergänzung (Jelena, 2026-11-27): Validierungstexte für alle Server-Codes

Quellen: `violation.go`, `bind.go`, `device.go`, `service.go`, `spec.go`. Kilian trägt die Keys in `src/i18n/de.json` ein und ergänzt die Tabellen in `violationMessage` (`edit-spec.validators.ts`). Schlüsselnamen bleiben so.

### A. Server-Code → Key (neue Zuordnungen in `CODE_KEYS`)

| Code | Pfad | Key | Hinweis |
|---|---|---|---|
| `network_host_not_allowed` | `network.mode` | `edit.validation.hostNetwork` | Fehlte bisher in dieser Copy-Spec. Ergänzt. |
| `network_mode_forbidden` | `network.mode` | `edit.validation.network.modeForbidden` | |
| `name_in_use` | `name` | `edit.validation.name.inUse` | Aus `service.go`, nicht in `violation.go`. |
| `network_unsupported` | `network.networks[…]` | `edit.validation.network.unsupported` | Konstante `CodeNetworkUnsupported`, Definition außerhalb der gelesenen Dateien. Gregor bestätigt den Namen. |
| `namespace_forbidden` | | `edit.validation.namespace` | |
| `privileged` | | `edit.validation.privileged` | |
| `sysctls_forbidden` | | `edit.validation.sysctls` | |
| `runtime_forbidden` | | `edit.validation.runtime` | |
| `device_requests_forbidden` | | `edit.validation.deviceRequests` | |
| `device_type` | `devices` | `edit.validation.device.type` | Aus `CheckDevices`/`ExpandDevices`. |
| `masked_paths_modified` | | `edit.validation.maskedPaths` | |
| `bind_propagation_forbidden` | `mounts[Ziel]` | `edit.validation.mount.propagation` | |
| `volume_driver_unsupported` | `mounts[Ziel]` | `edit.validation.volume.driver` | |
| `unsupported_field` | | `edit.validation.unsupportedField` | |
| `swarm_managed` | | `errors.swarm_managed` | Muster wie `errors.compose_managed`. |
| `bind_*` (12 Codes) | `mounts[Ziel]` | `edit.validation.mount.bind.<name>` | Siehe Abschnitt C. |
| `state_*` | | `edit.validation.state.<zustand>` | Siehe Abschnitt D. |
| `no_changes` (Fehlercode) | | `errors.no_changes` | Antwort von `ErrCodeNoChanges`. |

Bereits vorhanden und ohne Änderung: `port_in_use`, `compose_managed`, `edit_unsupported`, `edit_in_progress`, `label_reserved`, `label_privileged`, `cap_forbidden`, `cap_not_allowed`, `device_not_allowed`, `mount_type_forbidden`, `security_opt_forbidden`.

### B. Pfad-Zuordnung für `invalid_value` und `duplicate` (Tabellen `INVALID_KEYS`, `DUPLICATE_KEYS`)

Heute fallen diese Fälle auf `form.invalid` zurück. Das ist zu allgemein.

| Code | Pfad (Regex) | Key | Hinweis |
|---|---|---|---|
| `invalid_value` | `^ulimits$` | `edit.validation.ulimit.name` | Unbekannte Grenze. |
| `invalid_value` | `^ulimits\[` | `edit.validation.ulimit.value` | Negativ, weich über hart, hart über Höchstwert. |
| `duplicate` | `^ulimits\[` | `edit.validation.ulimit.duplicate` | Heute `form.invalid`. |
| `duplicate` | `^groupAdd$` | `edit.validation.groupAdd.duplicate` | Heute `form.invalid`. |
| `invalid_value` | `^logging$` | `edit.validation.logging.none` | Größe oder Anzahl bei Treiber „none“. |
| `invalid_value` | `^ports\[` | `edit.validation.port.value` | Host-IP oder Host-Port. Der Pfad lässt das nicht unterscheiden. |
| `invalid_value` | `^(env\.|labels\.|command\[|entrypoint\[)` | `edit.validation.text.invalid` | Steuerzeichen oder ungültiges UTF-8. |
| `invalid_value` | `^mounts\[.*\]\.source$` | `edit.validation.mount.source` | Server kennt die Art nicht. Generischer Text. Der Client nutzt `bindSource` oder `volumeName`. |
| `invalid_value` | `^restartPolicy\.maximumRetryCount$` | `edit.validation.retries.range` | Gilt nur bei „Bei Fehler“. Bei anderen Richtlinien prüft der Client zuerst (Key unten). |

### C. Bind-Mounts (neue Keys, Pfad `mounts[Ziel]`)

Die Meldungen nennen keine Serverpfade und keine Kontodaten. Details stehen nur im Helper-Log (Sicherheitsregel).

| key | Text | Code |
|---|---|---|
| edit.validation.mount.bind.missing | Dieser Pfad existiert auf dem Server nicht. | `bind_source_missing` |
| edit.validation.mount.bind.type | Dieser Pfad ist kein Ordner und keine normale Datei. | `bind_source_type` |
| edit.validation.mount.bind.symlink | Der Pfad darf keine Verknüpfung sein. Gib den echten Pfad an. | `bind_symlink` |
| edit.validation.mount.bind.untrustedPath | Ein Ordner oberhalb dieses Pfads ist nicht sicher: Er muss root gehören (in deinem Home auch dir) und darf weder für Gruppe oder andere noch per ACL beschreibbar sein. | `bind_untrusted_path` |
| edit.validation.mount.bind.notUnderRoot | Nur freigegebene Ordner lassen sich einbinden. | `bind_not_under_root` |
| edit.validation.mount.bind.denied | Dieser Ordner ist für Mounts gesperrt. | `bind_denied` |
| edit.validation.mount.bind.deniedSubmount | Ein Unterordner dieses Pfads ist gesperrt. | `bind_denied_submount` |
| edit.validation.mount.bind.identityMismatch | Der Pfad hat sich während der Prüfung geändert. Prüfe ihn erneut. | `bind_identity_mismatch` |
| edit.validation.mount.bind.homeTooBroad | Wähle einen Ordner im Benutzerverzeichnis, nicht das Verzeichnis selbst. | `bind_home_too_broad` |
| edit.validation.mount.bind.homeOwner | Dieses Verzeichnis lässt sich nicht einbinden. | `bind_home_owner` |
| edit.validation.mount.bind.homeForeign | Nur dein eigenes Benutzerverzeichnis lässt sich einbinden. | `bind_home_foreign` |
| edit.validation.mount.bind.homeDotfile | Versteckte Ordner und Dateien (mit Punkt) sind nicht erlaubt. | `bind_home_dotfile` |

Hinweis: Bind-Fehler treten auch am bestehenden Container auf (`Inspect`). Die Texte gelten deshalb ohne Bezug auf die Eingabe.

### D. Zustand (`state_*`, neue Keys)

`StateCode` steht in einer Datei außerhalb der gelesenen Quellen. Gregor listet die Zustände, die einen Code auslösen. Bis dahin gilt die Tabelle mit Fallback.

| key | Text |
|---|---|
| edit.validation.state.paused | Pausierte Container lassen sich nicht bearbeiten. Setze den Container zuerst fort. |
| edit.validation.state.restarting | Der Container startet gerade neu. Warte kurz und prüfe erneut. |
| edit.validation.state.removing | Der Container wird gerade entfernt. |
| edit.validation.state.dead | Der Container ist defekt und lässt sich nicht bearbeiten. |
| edit.validation.state.generic | Im aktuellen Zustand lässt sich der Container nicht bearbeiten. |

`state_<unbekannt>` fällt auf `edit.validation.state.generic` zurück.

### E. Weitere Texte (neue Keys)

| key | Text | Hinweis |
|---|---|---|
| edit.validation.name.inUse | Dieser Name ist schon vergeben. | |
| edit.validation.hostNetwork | Der Server erlaubt das Host-Netzwerk nicht. | |
| edit.validation.network.modeForbidden | Dieser Netzwerkmodus ist auf dem Server nicht erlaubt. | |
| edit.validation.network.unsupported | Dieses Netzwerk fehlt oder hat sich geändert. | |
| edit.validation.namespace | Dieser Namensraum ist auf dem Server nicht erlaubt. | |
| edit.validation.privileged | Privilegierte Container sind auf dem Server nicht erlaubt. | |
| edit.validation.sysctls | Kernel-Einstellungen (sysctl) sind nicht erlaubt. | |
| edit.validation.runtime | Diese Laufzeit ist auf dem Server nicht erlaubt. | |
| edit.validation.deviceRequests | Gerätezugriffe über Docker sind nicht erlaubt. | |
| edit.validation.device.type | Das Gerät ist auf dem Server nicht verfügbar. | `device_type` |
| edit.validation.maskedPaths | Die geschützten Pfade des Containers lassen sich nicht ändern. | |
| edit.validation.mount.propagation | Diese Propagation ist für Mounts nicht erlaubt. | |
| edit.validation.mount.source | Gib einen gültigen Pfad oder Volume-Namen an. | Generisch, nur Server-Fallback. |
| edit.validation.volume.driver | Dieses Volume nutzt einen nicht unterstützten Treiber. Erlaubt sind lokale Volumes. | |
| edit.validation.unsupportedField | Dieses Feld wird nicht unterstützt. | |
| edit.validation.text.invalid | Der Wert enthält unzulässige Zeichen, etwa Steuerzeichen. | Ersetzt `form.invalid` bei Text. |
| edit.validation.port.value | Prüfe Host-IP und Host-Port. | |
| edit.validation.ulimit.name | Wähle nofile oder nproc. | |
| edit.validation.ulimit.value | Die Grenze liegt zwischen 0 und dem Höchstwert. Weich darf hart nicht überschreiten. | |
| edit.validation.ulimit.duplicate | Diese Grenze ist schon eingetragen. | |
| edit.validation.groupAdd.duplicate | Diese Gruppe ist schon eingetragen. | |
| edit.validation.logging.none | Bei „Keine Protokolle“ entfallen Größe und Anzahl. | |
| edit.validation.restart.onlyOnFailure | Wiederholungen gibt es nur bei „Bei Fehler“. Setze den Wert auf 0. | Client: `restart()` bei anderen Richtlinien mit Wert ungleich 0. |
| errors.swarm_managed | Dieser Container gehört zu einem Swarm-Dienst und lässt sich hier nicht ändern. | |
| errors.no_changes | Es gibt nichts zu ersetzen. Ändere mindestens ein Feld. | |

### F. Prüfung der Entwürfe von Kilian (`src/i18n/de.json`)

| key | Entwurf | Ergebnis | Text für de.json |
|---|---|---|---|
| edit.row.remove | Entfernen | Freigegeben | Entfernen |
| edit.row.restore | Wiederherstellen | Freigegeben | Wiederherstellen |
| edit.row.restoreItem | {item} wiederherstellen | Freigegeben | {item} wiederherstellen |
| edit.row.edit | Bearbeiten | Freigegeben | Bearbeiten |
| edit.row.editItem | {item} bearbeiten | Freigegeben | {item} bearbeiten |
| edit.row.moveUpItem | {item} nach oben verschieben | Freigegeben | {item} nach oben verschieben |
| edit.row.moveDownItem | {item} nach unten verschieben | Freigegeben | {item} nach unten verschieben |
| edit.row.count | {n} von {max} | **Korrektur** | `{n} von {max} Einträgen` (Kontext für Screenreader, passt zu `edit.validation.tooMany`) |
| edit.row.state.new | neu | **Korrektur** | `Neu` (Badge, wie „Geändert“ in `edit.form.changed.label`) |
| edit.row.state.changed | geändert | **Korrektur** | `Geändert` |
| edit.row.state.removed | entfernt | **Korrektur** | `Entfernt` |
| edit.row.state.locked | gesperrt | **Korrektur** | `Gesperrt`. Nur für Zeilen, die der Server unverändert lässt (z. B. reservierte Labels). Für andere Zeilen streichen. |
| edit.form.status.restored | {item} wiederhergestellt. | Freigegeben | {item} wiederhergestellt. |
| edit.form.status.moved | {item} steht jetzt an Position {n}. | Freigegeben | {item} steht jetzt an Position {n}. |

Hinweis: `edit.row.remove` (sichtbar) und `edit.row.listItem.remove` („{value} entfernen“) überschneiden sich. Sichtbares Label nutzt `edit.row.remove`. Das Aria-Label nutzt den spezifischen Key der Zeile.

### G. Offene Punkte nach dieser Ergänzung

1. **`state_*` (Gregor):** Welche Zustände lösen einen Code aus? Abschnitt D ist vorläufig.
2. **`network_unsupported` und `name_in_use` (Gregor):** Konstanten-Namen bestätigen, da die Definition nicht in den gelesenen Dateien steht.
3. **Restart bei anderen Richtlinien (Kilian):** Die Server-Meldung nennt nur den Pfad. Der Client prüft den Modus zuerst. Die Fallback-Zuordnung zeigt dann „Zwischen 0 und 100“.
4. **Doppelte Host-Netzwerk-Hinweise (Kilian):** Der Server-Warnung `host_network` (Vorschau, `edit.host_network`) und dem Client-Hinweis (`edit.validation.port.hostNetwork`) fehlt ein gemeinsamer Text. Beide gelten für denselben Zustand. Entscheidung bei der Umsetzung.

### Fortsetzung

```
[Jelena] Ergänzung fertig: docs/specs/container-edit-form-copy.md (Abschnitte A bis G)
Kilian: Keys aus A bis E in de.json übernehmen. Korrekturen aus F anwenden (edit.row.count, edit.row.state.*).
Offen: state_* Zustandsliste (Gregor), network_unsupported und name_in_use Konstanten (Gregor).
Regeln: keine Em-Dashes, max 15 Wörter je Satz, aktive Sprache, keine Füllwörter, de.json unverändert bis Kilian übernimmt.
```

### Klärung zu G (Teamlead, aus dem Code)
- `state_*` entsteht nur für `paused`, `restarting`, `removing`, `dead` (`normalize.go:96–98`); Abschnitt D ist damit vollständig, der generische Fallback bleibt für künftige Zustände.
- `CodeNetworkUnsupported = "network_unsupported"` (`network.go:12`) und `CodeNameInUse = "name_in_use"` (`service.go:54`) existieren.

## H. Netzwerk-Adressen: `ip_outside_subnet` und `ip_conflict` (Jelena, 2026-11-27)

Quelle: `backend/internal/dockeredit/network.go`, Funktion `CheckNetworkAttachment`. Pfad: `network.networks[<Name>].ipv4Address` bzw. `.ipv6Address`.

- `ip_outside_subnet`: Die statische Adresse liegt in keinem Subnetz des Netzwerks.
- `ip_conflict`: Nur bei `macvlan` und `ipvlan`. Die Adresse ist Gateway, Hilfsadresse oder Host-Adresse. Der Server nennt den Grund nicht.

Der Client prüft Format schon (`edit.validation.ipv4`, `edit.validation.ipv6`). Die Server-Codes greifen für Bereich und Reservierung. Beide Codes nutzen dieselben Keys für IPv4 und IPv6.

| Code | Pfad (Regex) | Key | Hinweis |
|---|---|---|---|
| `ip_outside_subnet` | `^network\.networks\[.*\]\.ipv[46]Address$` | `edit.validation.network.ipOutsideSubnet` | Subnetz unbekannt für den Client, daher Server-Code. |
| `ip_conflict` | `^network\.networks\[.*\]\.ipv[46]Address$` | `edit.validation.network.ipConflict` | Zeigt der Server nur bei macvlan/ipvlan. Die Meldung nennt keine Adressen. |

| key | Text | Hinweis |
|---|---|---|
| edit.validation.network.ipOutsideSubnet | Die Adresse liegt nicht im Subnetz des Netzwerks. Wähle eine Adresse aus dem Subnetz oder lass das Feld leer. | Leer lassen = Docker vergibt die Adresse (`edit.help.network.ipv4`). |
| edit.validation.network.ipConflict | Diese Adresse gehört dem Server oder ist vom Netzwerk reserviert. Wähle eine andere Adresse. | Deckt Gateway, Hilfsadresse und Host-Adresse ab. Der Text nennt den Grund nicht. |

Satzlängen: 8/11 bzw. 11/4 Wörter. Keine Gedankenstriche, aktive Sprache.

## I. Prüfung der Entwürfe von Kilian (Teamlead-Auftrag, Punkt 1)

| key | Entwurf | Ergebnis | Hinweis |
|---|---|---|---|
| edit.form.changes.one | {n} Änderung | Freigegeben | Singular bei n = 1. |
| edit.form.changes.other | {n} Änderungen | Freigegeben | Deutsch: 0 nutzt ebenfalls „other“. |
| edit.form.section.reset | Zurücksetzen | Freigegeben | Ein Wort, Button-tauglich. |
| edit.form.section.resetAria | {section} zurücksetzen | Freigegeben | Aria-Text mit Aktion und Ziel, passt zu `edit.row.*`. |
| edit.form.errors.title.one | {n} Fehler verhindert die Vorschau. | Freigegeben | Aktiv, kein Füllwort. |
| edit.form.errors.title.other | {n} Fehler verhindern die Vorschau. | Freigegeben | Plural korrekt. |
| edit.form.env.multiline | Der Wert hat mehrere Zeilen. Bearbeite ihn im JSON-Expertenmodus. | Freigegeben | Nutzt „JSON-Expertenmodus“ wie `edit.json.enable`. |

Keine Korrekturen bei diesen sieben Keys.

## J. Konsistenz-Prüfung der bestehenden `edit.*`-Texte in `de.json` (Teamlead-Auftrag, Punkt 3)

Geprüft: Terme (Variable, Mount, Netzwerk, Wert aus dem Image), Gedankenstriche, Satzlänge (max. 15 Wörter), aktive Sprache, Füllwörter.

**Korrektur:**

| key | Alt | Neu | Grund |
|---|---|---|---|
| edit.help.json.enable | Bearbeitet alle Felder als JSON. Änderungen gelten wie im Formular. | Bearbeitet die Konfiguration als JSON. Änderungen gelten wie im Formular. | „alle“ ist das Füllwort aus Regel 3 („all“). |

**Ohne Befund:** keine Gedankenstriche, keine Sätze über 15 Wörter, Terme konsistent. Zustandspassiv (z. B. `edit.validation.mount.bind.denied`, `edit.validation.network.name`) ist akzeptiert. Kein Vorgangspassiv gefunden.

**Hinweis (kein Korrekturbedarf im Text):** `edit.validation.port.hostNetwork` steht im Validierungs-Namespace. Laut Entscheidung 1 ist es nur ein Hinweis, kein Blocker. Der Text passt dazu.

## K. Neue Keys für Kilian (Zusammenfassung)

Neu aufzunehmen in `src/i18n/de.json` (zusätzlich zu A bis E):

- `edit.validation.network.ipOutsideSubnet`
- `edit.validation.network.ipConflict`

Zuordnung in `CODE_KEYS`: `ip_outside_subnet` und `ip_conflict` auf die Pfad-Regel aus Abschnitt H. Die Schlüssel bleiben so.

### Fortsetzung

```
[Jelena] Ergänzung fertig: docs/specs/container-edit-form-copy.md (Abschnitte H bis K)
Kilian: edit.validation.network.ipOutsideSubnet und edit.validation.network.ipConflict in de.json übernehmen.
Kilian: Korrektur aus J an edit.help.json.enable anwenden. Die Entwürfe aus I sind freigegeben.
Offen: state_* und Konstanten-Bestätigung (Gregor, siehe G).
Regeln: keine Em-Dashes, max 15 Wörter je Satz, aktive Sprache, keine Füllwörter, de.json unverändert bis Kilian übernimmt.
```

## L. Prüfung der Entwürfe von Kilian (Punkt 1) und CPU-Texte ohne {count} (Punkt 2)

Geprüft am 2026-11-27 gegen den Stand von `src/i18n/de.json`.

### L1. Entwürfe von Kilian

| key | Entwurf | Ergebnis | Hinweis |
|---|---|---|---|
| edit.form.advanced.group.resources | Ressourcen | Freigegeben | Untergruppe laut Abschnitt Erweitert. |
| edit.form.advanced.group.logging | Protokolle | Freigegeben | Entspricht dem Begriff im Abschnitt Erweitert. |
| edit.form.advanced.group.healthcheck | Healthcheck | Freigegeben | Begriff bleibt unverändert. |
| edit.form.advanced.group.stop | Stoppen | Freigegeben | Infinitiv passt als Gruppentitel. |
| edit.form.resources.swap.custom | Eigener Wert | Freigegeben | Option im Select Swap. |
| edit.form.advanced.errors.one | {n} Fehler | Freigegeben | Singular bei n = 1. |
| edit.form.advanced.errors.other | {n} Fehler | Freigegeben | Deutsch: 0 nutzt ebenfalls „other“. |
| edit.validation.json.invalidTypes | Falsche oder fehlende Felder: {keys}. Prüfe Schreibweise und Typ. | Freigegeben | Sätze mit 5 und 4 Wörtern. Passt zu `edit.validation.json.unknownKeys`. |

Keine Korrekturen bei diesen acht Keys.

### L2. CPU-Texte ohne {count}

Der Client kennt die Anzahl der Host-CPUs nicht. Beide Texte nennen sie deshalb nicht mehr. Die Serverprüfung bleibt generisch. Der Text `edit.validation.cpus.range` deckt auch die Serverantwort „Mehr CPUs als der Server hat.“ ab.

| key | Alt | Neu |
|---|---|---|
| edit.help.resources.cpus | Zum Beispiel 1,5. Höchstens {count} CPUs auf diesem Server. | Zum Beispiel 1,5. Höchstens so viele CPUs, wie der Server hat. |
| edit.validation.cpus.range | Zwischen 0 und {count} CPUs. | Mehr CPUs als der Server hat. Negative Werte sind nicht erlaubt. |

Satzlängen: 3 und 8 Wörter bzw. 6 und 5 Wörter. Keine Gedankenstriche, aktive Sprache, keine Füllwörter.

### Fortsetzung

```
[Jelena] Prüfung fertig: docs/specs/container-edit-form-copy.md (Abschnitt L)
Kilian: Entwürfe aus L1 übernehmen (alle freigegeben).
Kilian: edit.help.resources.cpus und edit.validation.cpus.range auf die Texte aus L2 setzen. Keine {count}-Platzhalter mehr.
Offen: frontend/src/i18n/en.json existiert nicht. Entscheidung, ob und wann die zweite Sprache das gleiche Key-Set bekommt.
Regeln: keine Em-Dashes, max 15 Wörter je Satz, aktive Sprache, keine Füllwörter, de.json unverändert bis Kilian übernimmt.
```

## M. Anlegen und Duplizieren (2026-11-28, Branch `feature/container-create`)

- Neue Texte für den Anlegen-Modus stehen unter dem Präfix `create.*` direkt in `src/i18n/de.json` (Seitentitel für Anlegen und Duplizieren, Option „Nach dem Anlegen starten“, Namensvorschlag-Button, Button „Neu“ in der Liste mit Sperrgründen, Erfolgsmeldung nach dem Anlegen). Diese Datei listet sie nicht einzeln, maßgeblich ist `de.json`.
- Geändert: `edit.validation.name.backup` (Abschnitt Grunddaten), jetzt mit dem Muster im Text.
- Jobmeldungen (z. B. „Name ist inzwischen vergeben.“) kommen aus dem festen Katalog des Helpers, nicht aus `de.json`: `docs/specs/container-create.md` §5.4.
