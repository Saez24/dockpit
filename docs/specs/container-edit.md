# Spezifikation: Einzelcontainer bearbeiten (Meilenstein 0.5, Schritt 1)

Status: **freigegeben mit Bedingungen (Elena, 2026-11-27), C1–C3 eingearbeitet**. Lücken aus Gregors Phase 1 und Elenas Code-Review sind in Abschnitt 13 geschlossen und von Elena am 2026-11-27 entschieden. Offen ist nur G15, die echten Fixtures; sie sind vor Phase 2 Pflicht. Verfasst von Lars, Umsetzung durch Gregor. Stand 2026-11-27. Benutzerentscheidungen vom 2026-11-27 sind eingearbeitet (Abschnitt 11). Elenas Review vom 2026-11-27 (freigegeben mit Auflagen, IDs B1–B4, M1–M6) ist eingearbeitet. `/home`: freigegeben mit Auflagen (Elena, 2026-11-27). Phase 2b (`9e5f398`, apply-Job, Journal, Rollback, Aufräumen der Sicherungen) ist umgesetzt und freigegeben. Gregors Abweichungen und Elenas Entscheidungen stehen in Abschnitt 13.1, die betroffenen Stellen in 3.3, 6.1–6.4 sind angepasst.

Diese Spezifikation beschreibt die privilegierten Helper-Operationen, mit denen `dockpitd` einen einzelnen Container ohne Compose-Bezug aus seiner tatsächlichen Docker-Konfiguration bearbeiten und ersetzen kann. Dazu gehört die Konfigurationsprüfung im Helper. Container-Anlage, Entfernen und Compose folgen in späteren Schritten und nutzen dieselbe Policy.

Bezug: `docs/ROADMAP.md` Abschnitte „Vor 0.5 – Docker-Proxy“ und „0.5 – Docker vertiefen“, `linux-standards` §1, §7, §9, `security-standards` §14.

---

## 1. Grundsätze

1. **Die Prüfung erfolgt im Helper.** `dockpitd` validiert zusätzlich, entscheidet aber nichts. Der Helper prüft jedes Feld selbst und vertraut keiner Vorprüfung.
2. **Kein Durchreichen von Docker-JSON.** Der Client schickt ein eigenes, kleines Dockpit-Schema (`EditSpec`). Erst der Helper baut daraus den Body für `POST /containers/create`. Felder aus Anfragen werden nie in den Docker-Request kopiert. Die bestehende Methoden- und Pfad-Allowlist in `internal/dockerproxy` bleibt unverändert und erhält **keine** Body-Weiterleitung.
3. **Allowlist statt Denylist.** Bekannte Felder werden modelliert. Ein unbekanntes Feld in der Anfrage ist ein Fehler (`DisallowUnknownFields`). Unbekannte oder nicht modellierte Docker-Felder mit einem Wert ungleich dem Standard führen beim Bestandscontainer dazu, dass er nicht bearbeitbar ist.
4. **Zweistufig mit Bestätigung.** Ablauf: `inspect` → `preview` (liefert einmalige Bestätigungs-Nonce) → `apply` mit Namenseingabe. Der Helper speichert den geprüften Plan unter der Nonce. `apply` übermittelt keine Konfiguration mehr.
5. **Wiederherstellbar.** Der alte Container wird erst nach erfolgreicher Prüfung des neuen entfernt. Jeder Schritt steht vorher im Journal auf der Platte. Nach einem Absturz setzt der Helper den Vorgang deterministisch fort oder macht ihn rückgängig.

## 2. Docker Engine API

### Version

- Quelle: Docker-Dokumentation über context7 (`/docker/docs`, „Engine API version matrix“). Docker Engine 29.x unterstützt API 1.40 bis 1.5x. Docker 29.0–29.2 verlangt mindestens 1.44.
- **Festgelegt:** Alle Aufrufe dieser Operationen nutzen den festen Pfadpräfix **`/v1.44/`**. So bleiben Request- und Inspect-Format stabil, auch wenn der Daemon neuer ist. API 1.44 bringt `MacAddress` je Netzwerk-Endpunkt in `EndpointsConfig` und mehrere Netzwerke direkt bei `create`. Das container-weite `Config.MacAddress` ist seit 1.44 veraltet und ab 1.52 wirkungslos. Es wird nicht verwendet.
- Vorabprüfung: `GET /version`. Ist `ApiVersion` < 1.44 oder `MinAPIVersion` > 1.44, meldet der Helper `edit_unsupported` und die Oberfläche deaktiviert „Bearbeiten“ mit Hinweis.
- **Distributionsspezifisch:**
  - Debian 12 `docker.io` 20.10.24 (API 1.41): wird **nicht** unterstützt (Entscheidung 2026-11-27). Der Helper meldet `edit_unsupported`, und die Oberfläche zeigt „Bearbeiten“ deaktiviert mit Hinweis. Abhilfe ist Docker CE aus `download.docker.com` oder Debian 13. Für `INSTALL.md` ist ein Hinweis vorgesehen (Lukas).
  - Debian 13 `docker.io` 26.1 (API 1.45): wird unterstützt.
  - Docker CE 25+ wird auf allen Distributionen unterstützt. Für Fedora oder RHEL gilt Docker CE aus `download.docker.com`, nicht Podman, denn die Podman-Compat-API ist hier nicht getestet.

### Verwendete Endpunkte (abschließend)

| Zweck | Methode und Pfad (alle mit `/v1.44`) |
|---|---|
| Versionsprüfung | `GET /version` |
| Docker-Datenverzeichnis für die Denylist | `GET /info` (nur `DockerRootDir`) |
| Container lesen | `GET /containers/{id}/json` und einmal `?size=true` für `SizeRw` in der Vorschau |
| Image-Standardwerte | `GET /images/{ref}/json` |
| Netzwerk prüfen | `GET /networks/{name}` |
| Volume prüfen | `GET /volumes/{name}` |
| Belegte Host-Ports, Suche über das Job-Label | `GET /containers/json?all=true` und `GET /containers/json?all=true&filters={"label":["io.dockpit.edit.job=<jobId>"]}` (nur in Recovery und Rollback) |
| Neustartrichtlinie des alten Containers setzen und wiederherstellen | `POST /containers/{id}/update` mit dem Body `{"RestartPolicy":…}`, ausschließlich diesem Feld |
| Stoppen | `POST /containers/{id}/stop?t={n}` |
| Umbenennen | `POST /containers/{id}/rename?name={name}` |
| Anlegen | `POST /containers/create?name={name}` |
| Starten | `POST /containers/{id}/start` |
| Entfernen | `DELETE /containers/{id}?v=false&force=false` (Commit) bzw. `?v=false&force=true` (nur den **neuen** Container beim Rollback) |

`v=true` wird **nie** gesendet. Image-Pull, `exec`, `attach`, `commit`, `archive` und `networks/connect` sind nicht Teil dieses Schritts. Der Image-Pull folgt als eigene Operation mit dem Update-Check (Abschnitt 11).

Query-Werte (`name`, `t`) werden mit `url.Values` kodiert, nachdem sie validiert wurden. Container werden immer über die volle 64-stellige ID angesprochen, nie über den Namen.

## 3. Operationskatalog (Helper-Socket)

Alle Endpunkte liegen am bestehenden Helper-Socket hinter `peerCheck` mit `SO_PEERCRED`. Alle verlangen `Authorization: Bearer <Erhöhungs-Token>`. Der Helper ermittelt daraus den Benutzer mit `elevations.use` und prüft erneut `ElevateAuthorize`. Wie bei `handleDocker` gilt: ohne gültige Freigabe `403`, mit Audit `denied`.

Auch `inspect` verlangt eine Freigabe, obwohl es nur liest. Die Antwort enthält Umgebungsvariablen und Labels, die häufig Geheimnisse enthalten.

| Operation | Helper-Route | Wirkung | Erhöhung | Audit |
|---|---|---|---|---|
| `docker.container.edit.inspect` | `GET /v1/docker/containers/{id}/edit` | liest den Container und liefert `EditSpec`, Revision und Policy-Befund | ja | `helper_docker_edit_inspect` |
| `docker.container.edit.preview` | `POST /v1/docker/containers/{id}/edit/preview` | prüft den Spec, erstellt Diff, Auswirkungen und Aufrufliste und liefert eine Nonce | ja | `helper_docker_edit_preview` |
| `docker.container.edit.apply` | `POST /v1/docker/containers/{id}/edit/apply` | startet den Ersatz als Job | ja | `helper_docker_edit_apply` (Start und Ende) |
| `docker.container.edit.status` | `GET /v1/docker/edit-jobs/{jobId}` | liest den Jobstatus | ja, nur derselbe Benutzer | nur `denied` (13.1, Punkt 7) |

### Pfadparameter

- `{id}`: `^[a-f0-9]{64}$` ist die volle Container-ID. Namen und Kurz-IDs sind hier **nicht** zulässig, anders als bei start/stop.
- `{jobId}`: `^[A-Za-z0-9_-]{22}$` (16 Byte aus `crypto/rand`, base64url).

### Größenlimits

| Element | Limit |
|---|---|
| Body `preview` | 256 KiB, genau ein JSON-Wert, unbekannte Felder werden abgewiesen (`httpjson.Decode`) |
| Body `apply` | 1 KiB |
| Antwort von `inspect` und `preview` | ≤ 1 MiB |
| Docker-Inspect-Antwort (gelesen) | ≤ 4 MiB, sonst `edit_unsupported` |
| Offene Nonces | je Benutzer höchstens 4, insgesamt 32, gültig 2 Minuten, nur einmal verwendbar |
| Gleichzeitige Ersetzungen | helperweit **1** (`TryLock`). Ein zweiter Auftrag erhält `409 busy` |
| Gleichzeitige Vorschauen | je Benutzer 1, helperweit 2. Darüber `429` mit `Retry-After: 2` (M6) |
| Rate-Limit Vorschau | 6 pro Minute je Benutzer, Token-Bucket wie `pamGate`. Grund: `?size=true` und das Lesen von mountinfo sind teuer (M6) |
| mountinfo | ≤ 4 MiB und ≤ 20 000 Zeilen je Datei, sonst fail closed (M6) |
| `/proc/net/{tcp,tcp6,udp,udp6}` | je ≤ 8 MiB, sonst fail closed |
| Aufbewahrte Jobs | höchstens 16 abgeschlossene Jobs, 1 Stunde im Speicher. Das Journal auf der Platte ist davon unabhängig |

Antworten von `inspect` und `preview` tragen `Cache-Control: no-store`, im Helper und in `dockpitd`. `dockpitd` protokolliert ihre Bodies nie.

`dockpitd` braucht für die neuen API-Routen ein eigenes Body-Limit von 256 KiB statt der globalen 4 KiB, nur für `…/edit/preview`.

### 3.1 `inspect`

Antwort `200`:

```json
{
  "id": "<64 hex>",
  "name": "jellyfin",
  "revision": "<base64url sha256>",
  "state": "running",
  "editable": true,
  "violations": [],
  "imageId": "sha256:<64 hex>",
  "spec": { "...": "EditSpec, siehe 4" },
  "impact": {
    "anonymousVolumes": [{ "name": "<64 hex>", "target": "/config" }],
    "writableLayerBytes": null
  }
}
```

- `revision` = SHA-256 über die kanonisch serialisierten, für die Bearbeitung relevanten Inspect-Felder (`Id`, `Name`, `Config`, `HostConfig`, `NetworkSettings.Networks` ohne Laufzeitwerte, `Mounts`, `Image`). Damit erkennt `apply` Änderungen von außen.
- `editable=false` mit `violations`, siehe 5.3. `spec` wird dann trotzdem geliefert, damit die Oberfläche die Konfiguration schreibgeschützt anzeigen kann.
- Compose-Container mit dem Label `com.docker.compose.project` erhalten `editable=false` und `violations: [{"code":"compose_managed","project":"<name>"}]`. Die Oberfläche leitet dann zum Stack-Editor weiter. Dasselbe gilt für Swarm-Labels (`com.docker.swarm.*`, Code `swarm_managed`).
- Zustände `paused`, `restarting`, `removing` und `dead` erhalten `editable=false` mit dem Code `state_<zustand>`.
- Ein Container, der gerade als Sicherung eines laufenden Jobs dient oder einen offenen Journal-Eintrag hat, erhält `editable=false` mit dem Code `edit_in_progress`.

### 3.2 `preview`

Request:

```json
{ "revision": "<aus inspect>", "spec": { "...": "EditSpec" }, "keepBackup": false, "waitSeconds": 30 }
```

- `waitSeconds`: Ganzzahl von 10 bis 120. So lange prüft der Helper nach dem Start, ob der neue Container läuft.
- `keepBackup`: Standard `false` (Entscheidung 2026-11-27). Ist der Wert `true`, wird der alte Container nach Erfolg nicht sofort entfernt. Er bleibt gestoppt mit `RestartPolicy=no` und dem Sicherungsnamen erhalten und wird nach `backupRetentionDays` automatisch aufgeräumt. Siehe 6.4 und 6.5.

Antwort `200`:

```json
{
  "confirmNonce": "<22 Zeichen>",
  "expiresAt": "2026-11-27T10:02:00Z",
  "confirmName": "jellyfin",
  "changes": [
    { "path": "image", "old": "jellyfin/jellyfin:10.9", "new": "jellyfin/jellyfin:10.10", "sensitive": false },
    { "path": "env.TZ", "old": "UTC", "new": "Europe/Berlin", "sensitive": true },
    { "path": "ports[8096/tcp]", "old": "0.0.0.0:8096", "new": "127.0.0.1:8096", "sensitive": false }
  ],
  "impact": {
    "downtime": true,
    "willStart": true,
    "writableLayerBytes": 1843200,
    "writableLayerLost": true,
    "anonymousVolumesKept": [{ "name": "<64 hex>", "target": "/cache" }],
    "anonymousVolumesDetached": [],
    "namedVolumesCreated": [],
    "backupName": "jellyfin-dockpit-bak-1a2b3c4d"
  },
  "calls": [
    "POST /v1.44/containers/<old>/update  RestartPolicy=no",
    "POST /v1.44/containers/<old>/stop?t=10",
    "POST /v1.44/containers/<old>/rename?name=jellyfin-dockpit-bak-1a2b3c4d",
    "POST /v1.44/containers/create?name=jellyfin",
    "POST /v1.44/containers/<new>/start",
    "GET  /v1.44/containers/<new>/json  (bis zu 30 s)",
    "DELETE /v1.44/containers/<old>?v=false&force=false"
  ],
  "createBody": { "...": "Docker-Body, Werte von env und labels durch \"***\" ersetzt" }
}
```

- `changes` vergleicht das normalisierte `EditSpec` aus `inspect` Feld für Feld mit dem neuen `EditSpec`. Bei Werten aus `env.*`, `labels.*`, `command`, `entrypoint` und `healthcheck.test` ist `sensitive=true` gesetzt (M3). Die Oberfläche maskiert sie standardmäßig und zeigt sie nur auf Klick.
- `adjustments` (in `inspect` und `preview`) tragen nach derselben Regel ebenfalls `sensitive` (`env.*`, `labels.*`, `command`, `entrypoint`, `healthcheck.test`, `healthcheck` als Ganzes; Elena I-1). Clients maskieren `old` und `new` ausschließlich anhand dieses Felds und verwenden keine eigenen Pfadmuster.
- Ohne Änderungen antwortet der Helper mit `422 invalid_input` und `no_changes`.
- Die Nonce ist gebunden an: Benutzer, SHA-256 des Erhöhungs-Tokens, Container-ID, Revision, SHA-256 des kanonischen Plans, `keepBackup` und `waitSeconds`. Der Plan enthält die geprüfte Image-ID, die Netzwerk-IDs, die Volume-Angaben und die Bind-Identitäten. `elevate/drop` macht alle Nonces dieser Freigabe ungültig. Der Helper speichert den vollständigen geprüften Plan im Speicher.

### 3.3 `apply`

Request:

```json
{ "confirmNonce": "<22 Zeichen>", "confirmName": "jellyfin" }
```

- `confirmNonce` muss zum Muster `^[A-Za-z0-9_-]{22}$` passen. Sie gehört zu genau demselben Benutzer, der aus dem Bearer-Token ermittelt wird, und zur `{id}` im Pfad. Sie wird beim ersten Versuch verbraucht, auch wenn der Versuch scheitert.
- `confirmName` muss byte-genau dem aktuellen Containernamen ohne führenden `/` entsprechen.
- Vor dem Start wiederholt der Helper im Prüfschritt (6.1) alle Prüfungen. Er vergleicht dabei auch den Digest des neu berechneten Plans mit dem Plan aus `preview`.

Antworten:
- `202 {"jobId":"…"}` – der Job läuft.
- `409 {"error":"conflict"}` – Revision, Abhängigkeiten oder Plan-Digest weichen von `preview` ab, oder die volle ID des Containers ist gesperrt (6.1).
- `409 {"error":"busy"}` – eine andere Ersetzung oder ein Aufräumlauf läuft, oder im Journalverzeichnis liegt ein offener, unlesbarer oder fremder Eintrag (6.3).
- `403` – Freigabe, Nonce, Benutzer oder Name passen nicht. Das Audit verzeichnet `denied`.
- Ist das Zustandsverzeichnis des Helpers unbrauchbar, meldet schon `inspect` `edit_unsupported` (6.3). `apply` ist dann nicht erreichbar.

### 3.4 `status`

```json
{
  "jobId": "…", "containerId": "<alt>", "name": "jellyfin",
  "phase": "verifying",
  "outcome": null,
  "newId": "<64 hex>|null",
  "steps": [{ "step": "stop_old", "ok": true, "at": "…" }],
  "message": "Neuer Container läuft nicht stabil (Exit-Code 1)"
}
```

`phase` hat einen dieser Werte: `prepared`, `old_restart_disabled`, `old_stopped`, `old_renamed`, `new_created`, `new_started`, `verified`, `committed`, `rolling_back`. Diese Werte entsprechen den Journal-Zuständen in 6.

`outcome` hat einen dieser Werte: `null` (der Job läuft noch), `applied`, `rolled_back`, `rollback_failed`.

`message` ist ein fester, deutscher Text aus einem Katalog und enthält keine Docker-Rohfehler. Rohfehler landen nur im Helper-Log.

## 4. `EditSpec` – Schema und Validierung

Der Spec enthält **nur Überschreibungen gegenüber dem Image**. Die Normalisierung beim `inspect` funktioniert so:

- `Env`: Einträge, die Schlüssel **und** Wert im Image-`Config.Env` haben, gelten als Image-Standard und fehlen im Spec. Sonst würden alte Image-Werte wie `PATH` oder `APP_VERSION` nach einem Imagewechsel fest im Container stehen.
- `Labels`: Labels aus dem Image-`Config.Labels` mit gleichem Wert fehlen im Spec.
- `Cmd`, `Entrypoint`, `WorkingDir`, `User`, `Healthcheck`, `StopSignal`, `ExposedPorts`, `Volumes`: Entspricht der Wert dem Image, wird `null` eingetragen und der Wert vom Image übernommen.
- Docker-Semantik: Setzt der Spec `entrypoint`, übernimmt Docker das `Cmd` des Images **nicht**. Der Helper sendet dann `Cmd` ausdrücklich mit, entweder aus dem Spec oder als leere Liste. Die Vorschau weist darauf hin.

Gemeinsame Regeln:
- Alle Strings sind gültiges UTF-8 und enthalten weder NUL noch andere Steuerzeichen außer `\t`. In `env` und `labels` ist zusätzlich `\n` erlaubt.
- Listen haben die angegebenen Obergrenzen. Doppelte Schlüssel sind ein Fehler. Das gilt für Einträge in Listen wie `env` und `ports` **und** für doppelte JSON-Objektschlüssel auf jeder Ebene, die ausdrücklich erkannt und mit `400` abgelehnt werden (G14). Die Erkennung arbeitet **ohne Rücksicht auf Groß- und Kleinschreibung** (Unicode-Case-Folding wie in `encoding/json` v1), denn v1 ordnet `"Name"` und `"name"` demselben Feld zu.
- Ungültiges UTF-8 im Body wird mit `400` abgelehnt und nicht stillschweigend durch U+FFFD ersetzt (G14). Die Prüfung erfolgt mit `utf8.Valid` auf dem Rohbody vor dem Dekodieren.

| Feld | Typ | Regel |
|---|---|---|
| `name` | string | `^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,62}$`. Nicht erlaubt ist ein Name, der auf `-dockpit-bak-[0-9a-f]{8}` endet. Ein geänderter Name darf von keinem anderen Container belegt sein |
| `image` | string | ≤ 255 Zeichen, Referenzgrammatik siehe unten. Das Image muss **lokal vorhanden** sein (`GET /images/{ref}/json` liefert 200), sonst `image_missing` |
| `command`, `entrypoint` | `string[]` oder `null` | je ≤ 256 Einträge, jeder ≤ 4 KiB, zusammen ≤ 64 KiB |
| `workingDir` | string oder null | absolut, `filepath.Clean`, ≤ 1024 Zeichen |
| `user` | string oder null | `^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31}(:[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,31})?$` (Name oder UID, optional Gruppe) |
| `hostname` | string oder null | RFC 1123, `^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`. Nur ohne Netzwerkmodus `container:` |
| `env` | `[{name,value}]` | ≤ 256 Einträge. `name`: `^[A-Za-z_][A-Za-z0-9_.-]{0,254}$`. `value` ≤ 32 KiB. Alle Einträge zusammen ≤ 128 KiB |
| `labels` | `{key: value}` | ≤ 256 Einträge. `key`: `^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,254}$`. `value` ≤ 4 KiB. **Reserviert** (M1): `com.docker.` und `io.dockpit.`. Neue, geänderte oder **entfernte** Schlüssel mit diesen Präfixen werden abgelehnt (`label_reserved`, Pfad `labels.<key>`; L-2, Entscheidung 2026-11-27). Unveränderte Bestandslabels sind erlaubt, Compose- und Swarm-Container bleiben aber nicht bearbeitbar. `io.dockpit.edit.job` wird bei der Normalisierung entfernt (6.2). **Privilegiert wirkende Labels** (M1): Schlüssel mit den Präfixen `traefik.`, `caddy` (einschließlich `caddy_0`, `caddy.`), `ofelia.`, `com.centurylinklabs.watchtower.`, `diun.` und `docker-volume-backup.` steuern andere, oft privilegierte Container. Hinzufügen, Ändern **und Entfernen** ist nur erlaubt, wenn der Präfix in `allowLabelPrefixes` der Host-Policy steht, sonst `label_privileged` (Pfad `labels.<key>`). Präfixe werden ohne Rücksicht auf Groß- und Kleinschreibung verglichen, auch bei den reservierten Präfixen `com.docker.` und `io.dockpit.`; der Schlüssel selbst wird exakt verglichen. Unveränderte Bestandslabels sind erlaubt. Labels mit demselben Wert wie im Image und `io.dockpit.edit.job` sind nicht betroffen, weil die Normalisierung sie entfernt. Grund für die Sperre beim Entfernen (L-2, Variante Lars, Benutzerentscheidung 2026-11-27): Das Löschen etwa einer Traefik-Auth-Middleware oder von `com.centurylinklabs.watchtower.enable=false` vergrößert die Angriffsfläche. Das Icon kommt später über ein eigenes Feld |
| `ports` | `[{containerPort, protocol, hostIp, hostPort}]` | ≤ 128 Einträge. `containerPort` 1–65535. `protocol` ist `tcp`, `udp` oder `sctp`. `hostIp` ist leer oder eine gültige Adresse (`netip.ParseAddr`) ohne Zone. `hostPort` ist leer (zufälliger Port) oder 1–65535. Portbereiche sind in diesem Schritt nicht möglich. **Belegte Ports** (M2) ergeben `port_in_use`. Als belegt gilt: (a) ein Port anderer laufender Container, (b) ein Port, auf dem auf dem Host gelauscht wird. Grundlage ist `/proc/net/tcp` und `tcp6` mit Status `0A`/LISTEN sowie `udp` und `udp6` mit gebundenem lokalem Port. **SCTP-Host-Ports werden nicht gegen Host-Dienste geprüft**, weil `/proc/net/sctp` nur mit geladenem Modul existiert und hier nicht gelesen wird. Geprüft werden nur Kollisionen mit anderen Containern. Die Vorschau weist bei SCTP darauf hin. Der Helper liest die Dateien im Host-Netz-Namespace, weil die Unit kein `PrivateNetwork` setzt. Der Vergleich erfolgt nur über Port und Protokoll, unabhängig von der IP. Ausgenommen sind die Ports, die der zu ersetzende Container selbst veröffentlicht, etwa über `docker-proxy`, weil er vorher gestoppt wird. (c) **Immer reserviert** sind 22/tcp und die Ports von `dockpitd`, über das Flag `-reserved-ports` (C1). Regeln dafür: Der Wert kommt nur aus der root-eigenen Konfiguration. Die Helper-Unit erhält `EnvironmentFile=-/etc/default/dockpit` und die eigene Variable `DOCKPIT_HELPER_ARGS="-reserved-ports 22/tcp,8443/tcp"`, die in `ExecStart=/usr/bin/dockpit-helper $DOCKPIT_HELPER_ARGS` eingesetzt wird. Der Helper wertet `DOCKPIT_ARGS` nie aus und nimmt den Wert nie über den Socket an. Format: `^[0-9]{1,5}/(tcp\|udp\|sctp)(,[0-9]{1,5}/(tcp\|udp\|sctp)){0,31}$`, Ports 1–65535. 22/tcp ist immer enthalten, auch wenn es fehlt. Ist der Wert leer oder fehlt das Flag, bleibt das Edit-Modul aus (fail closed, G11, Elena 2026-11-27). Das Paket liefert den Wert immer mit. Bei einem Parse-Fehler bleibt das Edit-Modul aus (fail closed). Die reservierte Liste hat Vorrang vor der Ausnahme für die Ports des alten Containers: Hat der alte Container einen reservierten Port veröffentlicht, ist der Container trotzdem nicht bearbeitbar, solange der Port bleibt. `INSTALL.md` erhält den Hinweis: Wer `-listen` von `dockpitd` ändert, muss auch `-reserved-ports` anpassen |
| `publishAllPorts` | bool | – |
| `network.mode` | enum | `bridge`, `none`, `custom` oder `host` (G4). `host` ist nur mit `allowHostNetwork` erlaubt, sonst `policy_violation`. Im Modus `host` sind `ports`, `publishAllPorts`, `hostname`, `network.networks` und `macAddress` nicht erlaubt (`invalid_input`), weil Docker sie dort ignoriert oder ablehnt. `container:` siehe 5 |
| `network.networks` | `[{name, aliases, ipv4Address, ipv6Address, macAddress}]` | Nur bei `custom`, 1–8 Einträge. `name`: `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`. Das Netzwerk muss existieren und mit dem Treiber `bridge`, `macvlan`, `ipvlan` oder `overlay` arbeiten. Erlaubt sind lokale Netzwerke mit `Scope` gleich `local` oder `swarm` mit `Attachable`. `aliases` ≤ 16 Einträge mit Hostname-Regex. Adressen müssen `netip` bestehen und im IPAM-Subnetz des Netzwerks liegen. Hat das Netzwerk kein Subnetz der Adressfamilie, lautet der Befund `ip_requires_subnet`, sonst `ip_outside_subnet`. Default-Netzwerke (`bridge`, `host`, `none`, `default`) sind auch per ID nicht zulässig (`network_unsupported`). `macAddress` hat das Format `^([0-9a-f]{2}:){5}[0-9a-f]{2}$` und muss Unicast sein (niedrigstes Bit im ersten Oktett ist 0). Bei `macvlan` und `ipvlan` darf die Adresse weder dem Gateway des Netzwerks noch einer Adresse des Hosts entsprechen. Die Host-Adressen liest der Helper per Netlink (`AF_NETLINK` ist erlaubt), sonst meldet er `ip_conflict`. Es wird die Netzwerk-**ID** gespeichert (M4) |
| `network.networks[].macAddress` – Übernahme aus dem Bestand (G5) | – | API 1.44 meldet in `NetworkSettings.Networks[].MacAddress` auch automatisch vergebene MACs und kennzeichnet nicht, welche Adresse der Benutzer gesetzt hat. Die Normalisierung übernimmt deshalb eine MAC in den Spec, wenn **eine** dieser Bedingungen gilt: (a) `Config.MacAddress` entspricht der Endpunkt-MAC (veraltetes Spiegelfeld bei `--mac-address`), (b) der Netzwerktreiber ist `macvlan` oder `ipvlan`. Dort ist eine stabile MAC für DHCP-Reservierungen und Router-Regeln üblich, deshalb wird sie immer übernommen. (c) Bei `bridge` und `overlay` ohne (a) entfällt die MAC, und Docker vergibt eine neue. Die Vorschau zeigt in den Fällen (b) und (c) einen Hinweis: „MAC-Adresse wird übernommen“ bzw. „MAC-Adresse wird neu vergeben“. Im Formular kann der Benutzer jede MAC ausdrücklich setzen oder entfernen |
| `mounts` | `[{type, source, target, readOnly, tmpfsSizeBytes, tmpfsMode}]` | ≤ 64 Einträge. `type` ist `bind`, `volume` oder `tmpfs`. `target` ist absolut, `Clean` und eindeutig, aber nicht `/`. Für die Quelle gilt die Policy in 5.2. **`noCopy` wird nicht unterstützt:** Das Feld fehlt im Go-Struct `EditSpec` (`backend/internal/dockeredit/spec.go`) und wird als unbekanntes Feld abgelehnt (Grundsatz 3; Korrektur 2026-11-27) |
| `devices` | `[{path, permissions}]` | ≤ 16 Einträge (G1). Gültige Pfade siehe 5.1 (`allowDevices`). `permissions` ist `r`, `w` oder `rw`. **`m` (mknod) ist nicht erlaubt.** Der Container-Pfad entspricht immer dem Host-Pfad. (freigegeben, Elena 2026-11-27) |
| ~~`oomScoreAdj`~~ | – | **Nicht unterstützt:** fehlt im Go-Struct `EditSpec` und wird als unbekanntes Feld abgelehnt (Grundsatz 3; Korrektur 2026-11-27). Ursprünglich geplant: 0–1000 (G3) |
| ~~`ipcMode`~~ | – | **Nicht unterstützt:** fehlt im Go-Struct `EditSpec` und wird als unbekanntes Feld abgelehnt (Grundsatz 3; Korrektur 2026-11-27). Ursprünglich geplant: `private`, `shareable`, `none` (G3) |
| `restartPolicy` | `{name, maximumRetryCount}` | `name` ist `no`, `always`, `unless-stopped` oder `on-failure`. `maximumRetryCount` liegt bei 0–100 und ist nur mit `on-failure` erlaubt |
| `resources` | Objekt | `memoryBytes` ist 0 oder 6 MiB bis 1 TiB. `memoryReservationBytes` ≤ `memoryBytes`. `memorySwapBytes` ist −1, 0 oder ≥ `memoryBytes`. `nanoCpus` ≤ Anzahl CPUs × 1e9. `cpuShares` ist 0 oder 2–262144. `cpusetCpus` hat das Format `^[0-9]{1,4}(-[0-9]{1,4})?(,[0-9]{1,4}(-[0-9]{1,4})?){0,63}$`. `pidsLimit` ist 0, −1 oder 1–4194304 |
| `logging` | `{driver, maxSize, maxFile}` | `driver` ist `json-file`, `local` oder `none`. `maxSize` hat das Format `^[1-9][0-9]{0,4}[kmg]$`. `maxFile` liegt bei 1–100. Andere Optionen sind nicht erlaubt |
| `healthcheck` | Objekt oder null | `test` ist `["NONE"]`, `["CMD", …]` oder `["CMD-SHELL", s]`, mit ≤ 64 Einträgen und zusammen ≤ 8 KiB. `intervalNs`, `timeoutNs` und `startPeriodNs` liegen jeweils bei 0 oder 1 s bis 1 h. `startIntervalNs` ist 0 oder ≥ 1 s. `retries` liegt bei 0–100 |
| `stopSignal` | string oder null | `^SIG[A-Z0-9+-]{2,10}$` |
| `stopTimeoutSeconds` | int oder null | 0–300 |
| `init`, `readOnlyRootfs`, `tty`, `openStdin` | bool | – |
| `capAdd` | `string[]` | siehe 5.1 |
| `capDrop` | `string[]` | `^(ALL\|[A-Z_]{2,32})$`, ≤ 41 Einträge. Ein Drop beschränkt nur, ist aber trotzdem typgeprüft |
| `securityOpt` | `string[]` | nur `no-new-privileges` oder `no-new-privileges:true` |
| `extraHosts` | `[{host, ip}]` | ≤ 64 Einträge. `host` erfüllt die Hostname-Regex, auch mit Punkten. `ip` besteht `netip` oder ist der Wert `host-gateway` |
| `dns`, `dnsSearch`, `dnsOptions` | `string[]` | je ≤ 8 Einträge. `dns` enthält gültige IP-Adressen. `dnsSearch` erfüllt die Domain-Regex. `dnsOptions` hat das Format `^(ndots:[0-9]{1,2}\|timeout:[0-9]{1,2}\|attempts:[0-9]\|rotate\|edns0\|use-vc)$` |
| `shmSizeBytes` | int | 0 oder 1 MiB bis 16 GiB |
| `ulimits` | `[{name, soft, hard}]` | Erlaubt sind nur `nofile` mit ≤ 1048576 und `nproc` mit ≤ 65535. Es muss `soft` ≤ `hard` gelten |
| `groupAdd` | `string[]` | ≤ 16 Einträge, Benutzername-Regex oder Zahl |

Image-Referenz (vereinfachte Grammatik aus `distribution/reference`, gesamte Länge ≤ 255):

```
^(?:(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*(?::[0-9]{1,5})?)/)?
 [a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*
 (?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[a-f0-9]{64})?$
```

(Leerzeichen und Zeilenumbrüche dienen nur der Lesbarkeit.) Alternativ ist auch eine reine Image-ID `^sha256:[a-f0-9]{64}$` zulässig.

## 5. Konfigurations-Policy im Helper

Die Policy hat zwei Stufen:

- **Harte Regeln:** Diese Regeln sind fest einkompiliert und lassen sich nicht abschalten.
- **Freigaben durch den Host-Admin:** Diese Freigaben stehen in `/etc/dockpit/container-policy.json`. Die Datei ist ein Conffile, gehört `root:root`, hat die Rechte `0644` und wird beim Start des Helpers streng dekodiert. Unbekannte Felder führen zu einem Startfehler des Edit-Moduls, die übrigen Helper-Funktionen laufen weiter. Die Weboberfläche kann diese Datei **nicht** ändern. Eine Lockerung braucht also Root-Zugriff auf den Host.

Ausgelieferte Standardwerte:

```json
{
  "bindRoots": ["/srv", "/mnt", "/media", "/home"],
  "allowHostNetwork": false,
  "allowCapAdd": [],
  "allowDevices": [],
  "allowLabelPrefixes": [],
  "backupRetentionDays": 7
}
```

- `/home` ist **freigegeben mit Auflagen (Elena, 2026-11-27)**. Stand 2026-11-28:
  - Die Unit-Änderung aus Abschnitt 8 ist seit `2b50020` ausgeliefert. Seit Branch `feature/policy-home-default` (`1ee7fa5`) steht `/home` in den Standardwerten und in der Beispieldatei. Zwischen beiden Änderungen liegt kein Release-Tag (Auflage 6).
  - Die Debian-13-VM-Abnahme vom 2026-11-28 hat die Aktivierung freigegeben. Das Protokoll der Prüfpunkte aus Abschnitt 8 steht noch aus und ist vor dem Release-Tag nachzutragen (R2).
  - Pakete vor `2b50020` laufen mit `ProtectHome=yes`. Dort sieht der Helper `/home` leer, jede Quelle meldet `bind_source_missing`, auch wenn ein Admin `/home` von Hand einträgt.
  - Hat ein Admin die Policy-Datei geändert und behält sie beim Upgrade, fehlt `/home` in `bindRoots`, bis er es selbst einträgt (Conffile, siehe `INSTALL.md`).
  - `DefaultPolicy` im Go-Code ist nur Testbasis und kein Fallback (`8cedc0a`). Ohne gültige Policy-Datei bleibt das Edit-Modul aus.
- Host-Netz, `/dev/dri` und `NET_ADMIN` sind ab Werk aus (Entscheidung 2026-11-27). Das Paket liefert nur eine Beispieldatei `/usr/share/doc/dockpit/examples/container-policy.json` mit, in der diese Werte gesetzt sind. Wer sie braucht, übernimmt die Einträge als root in `/etc/dockpit/container-policy.json`. Danach muss der Helper neu gestartet werden.
- `allowLabelPrefixes`: nur Werte aus der festen Menge in Abschnitt 4 (`traefik.`, `caddy`, `ofelia.`, `com.centurylinklabs.watchtower.`, `diun.`, `docker-volume-backup.`). Standard: leer.
- Die Policy-Datei wird geladen wie in Abschnitt 9 beschrieben: kein Symlink, Besitzer `root:root`, nicht für Gruppe oder andere beschreibbar, jeder Wert bereichsgeprüft.
- **Fehlerbehandlung beim Laden** (G9, freigegeben Elena 2026-11-27):
  - Syntaxfehler, unbekannte Felder, Werte außerhalb des Bereichs und `/` als Wurzel in `bindRoots`: Das ganze Edit-Modul bleibt aus (fail closed).
  - Eine Wurzel, die syntaktisch gültig ist, aber die Prüfung des vertrauenswürdigen Pfads (5.2 Regel 3) oder der Denylist-Identität nicht besteht oder fehlt: Nur diese Wurzel wird verworfen und mit dem Code im Helper-Log gemeldet. Die übrigen Wurzeln bleiben aktiv.
- `backupRetentionDays` (1–90, Standard 7) gilt nur für Sicherungen, die mit `keepBackup=true` behalten werden. Siehe 6.4.

### 5.1 Felder

| Docker-Feld | Regel |
|---|---|
| `HostConfig.Privileged` | **hart verboten** |
| `HostConfig.Devices`, `DeviceRequests`, `DeviceCgroupRules` | Standardmäßig verboten. In `allowDevices` dürfen nur Einträge aus der festen Menge `/dev/dri`, `/dev/dri/renderD*`, `/dev/dri/card*` und `/dev/net/tun` stehen. Jedes gesendete Gerät muss ein echtes Zeichengerät mit der erwarteten Nummer sein: `226:*` für `/dev/dri/card*` und `/dev/dri/renderD*`, `10:200` für `/dev/net/tun`. Geprüft wird per `Lstat`, ohne Symlinks. Pfade wie `/dev/dri/by-path/*` sind nicht erlaubt.

**Verzeichnis `/dev/dri`** (G2, freigegeben Elena 2026-11-27): Steht `/dev/dri` als Verzeichnis im Bestand oder im Formular, **expandiert** der Helper es in der Vorschau zu den einzelnen Zeichengeräten `card*` und `renderD*` mit der Nummer `226:*`. Gesendet werden nur diese Einzelgeräte, nie das Verzeichnis. Die Vorschau zeigt die Liste. Folge: Später hinzugefügte GPUs erscheinen erst nach einer erneuten Bearbeitung.

**Rechte** (G1, freigegeben Elena 2026-11-27): Erlaubt sind `r`, `w` und `rw`. `m` ist nicht erlaubt: Zusammen mit dem Standard-Capability `CAP_MKNOD` könnte der Container sonst Gerätedateien für dieses Gerät anlegen, auch in beschreibbaren Binds, wo sie auf dem Host für andere Benutzer erreichbar wären. Bestandscontainer mit Dockers Standard `rwm` bleiben **bearbeitbar**. Die Normalisierung setzt `rwm` auf `rw`, die Vorschau zeigt das als eigene Änderung `devices[<pfad>].permissions: rwm → rw`, und der Benutzer bestätigt es mit dem Namen. Andere Rechte als `r`, `w`, `rw` oder `rwm` im Bestand ergeben `unsupported_field`. `DeviceRequests` (GPU) und `DeviceCgroupRules` sind in Schritt 1 hart verboten (Entscheidung 2026-11-27) |
| `HostConfig.CapAdd` | Erlaubt sind nur Einträge aus `allowCapAdd`. Mögliche Werte für `allowCapAdd` sind `NET_ADMIN`, `NET_RAW`, `NET_BIND_SERVICE`, `CHOWN`, `SETUID`, `SETGID`, `DAC_OVERRIDE`, `FOWNER`, `KILL`, `SYS_NICE` und `SYS_RESOURCE`. **Hart verboten** sind unter anderem `ALL`, `SYS_ADMIN`, `SYS_MODULE`, `SYS_PTRACE`, `SYS_RAWIO`, `SYS_BOOT`, `SYS_TIME`, `DAC_READ_SEARCH`, `BPF`, `PERFMON`, `MAC_ADMIN`, `MAC_OVERRIDE`, `AUDIT_CONTROL`, `SYSLOG`, `LINUX_IMMUTABLE`, `CHECKPOINT_RESTORE` sowie alle anderen nicht genannten Capabilities. Namen mit dem Präfix `CAP_` werden vor dem Vergleich normalisiert |
| `HostConfig.SecurityOpt` | nur `no-new-privileges[:true]`. **Hart verboten** sind `seccomp=*`, `apparmor=*`, `label=*` und `systempaths=unconfined` |
| `HostConfig.MaskedPaths`, `ReadonlyPaths` | Im Bestand müssen sie **genau** dem Docker-Standard des laufenden Daemons entsprechen. Andernfalls ist der Container nicht bearbeitbar (`unsupported_field`, G12, freigegeben Elena 2026-11-27). Das gilt auch für eine Obermenge, also eine *strengere* Maskierung: Weil Dockpit diese Felder nicht sendet, würde ein neu erzeugter Container die zusätzliche Maskierung verlieren und damit unbemerkt schwächer werden. Im Create-Body von Dockpit **existieren diese Felder nicht** (Abschnitt 9) |
| `HostConfig.NetworkMode` | `bridge`, `default`, `none` oder benutzerdefiniert. `host` ist nur mit `allowHostNetwork` erlaubt. Hinweis: Host-Netz gibt dem Container Zugriff auf Dienste, die nur auf Loopback lauschen, und auf abstrakte Unix-Sockets des Hosts, etwa von D-Bus-Diensten oder X11. Die Vorschau warnt davor. **Hart verboten** sind `container:*` und `ns:*` |
| `PidMode`, `UTSMode`, `UsernsMode` | nur leer. `host` oder `container:*` sind **hart verboten** |
| `IpcMode` | leer, `private`, `shareable` oder `none`, über das Feld `ipcMode` (G3). `host` und `container:*` sind **hart verboten** |
| `CgroupnsMode` | leer oder `private`. `host` ist hart verboten |
| `Cgroup`, `CgroupParent` | nur leer |
| `Sysctls` | nur leer, **hart verboten** in Schritt 1 (Entscheidung 2026-11-27). Eine Allowlist für `net.*` folgt frühestens in einem späteren Schritt |
| `Runtime` | leer oder `runc`. Andere Laufzeitumgebungen wie `nvidia` sind in Schritt 1 hart verboten |
| `Isolation` | leer oder `default` |
| `OomKillDisable` | nur `false` |
| `OomScoreAdj` | 0 bis 1000 über das Feld `oomScoreAdj` (G3). Negative Werte sind verboten |
| `VolumesFrom`, `Links` | nur leer, sonst würden fremde Mounts übernommen |
| `StorageOpt`, `Annotations` | nur leer |
| `AutoRemove` | nur `false`, weil der Rollback den alten Container braucht |
| `BlkioWeightDevice`, `BlkioDeviceRead*`, `BlkioDeviceWrite*` | nur leer, weil diese Felder Gerätepfade enthalten |
| `LogConfig` | über das Feld `logging` in Abschnitt 4 (G3). `json-file`, `local` und `none` sind möglich, mit den Optionen `max-size` und `max-file`. Andere Treiber oder Optionen ergeben `unsupported_field` |
| `Binds`, `Mounts`, `Tmpfs` | siehe 5.2. Der Helper sendet **nur** `HostConfig.Mounts`, nie `Binds`, und übersetzt den Bestand entsprechend |
| `Config.Volumes` | Ziele aus dem Image bleiben erhalten. Zusätzliche Einträge sind nur als modellierte Mounts erlaubt |
| `Config.AttachStdin`, `AttachStdout`, `AttachStderr`, `StdinOnce` | werden nicht übernommen und als `false` gesendet |
| alle übrigen Felder | Beim Bestand gilt: Ein Wert ungleich dem Standard ergibt `unsupported_field:<Pfad>`. Ein neues Feld in einer Anfrage ist im Schema nicht vorhanden und wird deshalb abgewiesen |

### 5.2 Mounts

Für Bind-Mounts mit `type=bind` gelten die folgenden Regeln. Dieselben Regeln gelten für `device=` von Volumes mit `o=bind`. Die Policy prüft die **Dateisystem-Identität**, nicht die Pfad-Zeichenkette (Elena B1).

**Begriffe:**

- *Identität* eines Pfads ist das Paar `(major:minor, Wurzelpfad im Dateisystem)`. Sie wird aus **`/proc/<dockerd-pid>/mountinfo`** ermittelt, also aus der Sicht des Mount-Namespace, in dem `dockerd` die Quelle tatsächlich auflöst, und nicht aus dem eigenen Namespace des Helpers (C2). Ermittlung der PID:
  - Die PID von `dockerd` liefert `SO_PEERCRED` auf der Verbindung zum Docker-Socket.
  - Ist das Ergebnis PID 1 (Socket-Aktivierung über `docker.socket`, dann hat systemd den Socket angelegt), dient `/run/docker.pid` als Ersatz. Die Datei muss `root` gehören. `/proc/<pid>/comm` muss `dockerd` sein, und `/proc/<pid>` muss UID 0 haben. Sonst meldet der Helper `edit_unsupported`.
  - Weicht `/proc/<dockerd-pid>/mountinfo` inhaltlich von `/proc/1/mountinfo` ab (anderer Mount-Namespace, etwa Snap), meldet der Helper `edit_unsupported`. In der Praxis sind beide also gleich, und die folgenden Verweise auf `/proc/1/mountinfo` meinen diese geprüfte Sicht.

  Verfahren: Für den Pfad wird der längste passende Mountpoint in `/proc/1/mountinfo` gesucht. Die Identität ergibt sich dann aus `major:minor` dieses Eintrags und `root` dieses Eintrags + dem Rest des Pfads relativ zum Mountpoint. Weil vorher ausgeschlossen wird, dass der Pfad Symlinks enthält (Regel 3), ist diese lexikalische Ableitung zulässig. Bei Btrfs ist die `major:minor` aus mountinfo für alle Subvolumes gleich, und `root` enthält den Subvolume-Pfad. Deshalb wird nicht `st_dev` aus `stat` verglichen.
- *Gegenprobe:* Der Helper bestimmt für das geöffnete Ziel `statx(STATX_MNT_ID)` und sucht den zugehörigen Eintrag in `/proc/self/mountinfo`. `major:minor` und der abgeleitete Wurzelpfad müssen mit der Host-Identität übereinstimmen, sonst meldet er `bind_identity_mismatch`. Das deckt Unterschiede zwischen dem Namespace des Helpers und dem Host-Namespace ab.
- *Denylist-Identitäten:* Für jeden Eintrag der Denylist aus Regel 6 berechnet der Helper die Identität ebenfalls aus `/proc/1/mountinfo`. Zusätzlich löst er jeden Denylist-Pfad per `filepath.EvalSymlinks` auf und nimmt die Identität des aufgelösten Pfads ebenfalls in die Denylist auf. So erfasst er etwa `/var/run → /run` oder ein per Symlink verlegtes `/var/lib/docker`. `ENOENT` bedeutet, dass der Eintrag übersprungen wird. Jeder andere Fehler schaltet das Edit-Modul ab (Elena 2026-11-27). Das geschieht beim Start des Edit-Moduls und erneut vor jeder Prüfung, weil sich mountinfo ändern kann.
- *Beziehung:* Zwei Identitäten *überschneiden* sich, wenn `major:minor` gleich ist und ein Wurzelpfad gleich dem anderen ist, darunter liegt oder darüber liegt. Der Vergleich erfolgt komponentenweise.

**Reihenfolge der Auswertung** (G10): Zuerst laufen alle rein lexikalischen Prüfungen ohne Dateisystemzugriff: Regel 1, Regel 4, die Pfadregeln für `/home` aus 5.2.1 und ein schneller Abgleich mit den Denylist-Pfaden. Erst danach öffnet der Helper Pfade (Regeln 2 und 3) und bestimmt die Identität (Regeln 5–7). Die Nummerierung unten ist eine Gliederung, keine Ausführungsreihenfolge.

**Regeln:**

1. **Form:** `source` ist absolut, gleich `filepath.Clean(source)`, ≤ 1024 Zeichen und enthält weder `..` noch `:` noch `,` noch Steuerzeichen.
2. **Existenz und Typ:** Der Pfad existiert. Mounts über die API legen anders als `-v` keine fehlenden Verzeichnisse an, deshalb meldet der Helper sonst `bind_source_missing`. Erlaubt sind nur Verzeichnisse und reguläre Dateien. Sockets, FIFOs, Zeichen- und Blockgeräte sowie Symlinks ergeben `bind_source_type`.
3. **Pfad Deskriptor für Deskriptor durchlaufen** (Elena B2, Umsetzung in Abschnitt 9): Der Helper öffnet `/` und danach jede Komponente mit `openat2(…, O_PATH|O_NOFOLLOW|O_CLOEXEC, RESOLVE_NO_SYMLINKS|RESOLVE_NO_MAGICLINKS)` bzw. `os.Root`. Dabei gilt:
   - Ist eine Komponente ein Symlink, meldet er `bind_symlink`.
   - Für jedes *Verzeichnis* von `/` bis zum Elternverzeichnis der Quelle wird `fstat` am Deskriptor ausgeführt. Das Verzeichnis muss `root` gehören. Unter `/home/<name>` muss es dem handelnden Admin oder `root` gehören (siehe 5.2.1). **Außerhalb von `/home`** zählt der Admin als Besitzer nur für die *nächste Komponente* nach einem Sticky-Verzeichnis (C3). Alle Vorgängerverzeichnisse selbst müssen dort `root` gehören (G8).
   - Keines dieser Verzeichnisse darf für Gruppe oder andere beschreibbar sein (`mode & 0o022 == 0`). **Einzige Ausnahme (C3):** Ein beschreibbares Vorgängerverzeichnis ist zulässig, wenn es das **Sticky-Bit** hat **und** die nächste Pfadkomponente `root` oder dem handelnden Admin gehört. Begründung wie bei `fs.protected_symlinks`: In einem Sticky-Verzeichnis kann ein Fremder einen Eintrag eines anderen Besitzers weder umbenennen noch löschen, also auch nicht gegen einen Symlink tauschen.
   - Ein Verzeichnis mit `0777` ohne Sticky-Bit, etwa Unraid-typisch `/mnt/user` mit `nobody:users 0777`, ergibt `bind_untrusted_path`. In Schritt 1 gibt es dafür **keine** Freigabe über die Policy. Jede spätere Freigabe braucht eine eigene Spezifikation und Elenas Freigabe. `INSTALL.md` erhält ein Beispiel zur Abhilfe: `chmod 1777` (Sticky-Bit) oder `chmod 0755` auf das gemeinsame Elternverzeichnis.
   - Keines darf eine POSIX-ACL (`system.posix_acl_access`) mit einem Eintrag `ACL_USER`, `ACL_GROUP` oder `ACL_MASK` mit Schreibrecht haben. Gelesen wird über einen frisch geöffneten Deskriptor mit `O_RDONLY|O_DIRECTORY|O_NOFOLLOW`, der per `openat` relativ zum Elternverzeichnis-Deskriptor geöffnet wird. Bevorzugt ist `fgetxattr` direkt auf diesem Deskriptor. Zulässig ist auch `getxattr` auf `/proc/self/fd/<N>` desselben Deskriptors (G13, freigegeben Elena 2026-11-27). Ein Test legt `O_PATH = 0x200000` für amd64 und arm64 fest. Das verweist auf dieselbe geöffnete Datei und löst den Pfad nicht erneut auf. Vorher muss `fstat` dieses Deskriptors dieselbe `dev`/`ino` liefern wie der `O_PATH`-Deskriptor. Es werden keine Dateiinhalte gelesen und kein `getdents` ausgeführt.
   - Ist eine dieser Bedingungen verletzt, meldet der Helper `bind_untrusted_path`.
   - Damit kann zwischen Prüfung und Start kein unprivilegierter lokaler Benutzer eine Komponente gegen einen Symlink tauschen (TOCTOU).
4. **Wurzel:** Die Quelle ist gleich einer Wurzel aus `bindRoots` oder liegt darunter. Der Vergleich erfolgt komponentenweise auf dem Pfad, sodass `/srvx` nicht als Pfad unter `/srv` gilt. Die Wurzeln selbst müssen beim Laden der Policy Regel 3 erfüllen, sonst wird die Wurzel verworfen und im Log gemeldet.
5. **Identität der Quelle:** Die Identität der Quelle darf sich mit keiner Denylist-Identität überschneiden (`bind_denied`). Beispiele, die abgelehnt werden müssen:
   - `/` ist per Bind unter `/mnt/host` eingehängt. Die Quelle `/mnt/host/etc` hat dann die Identität `(rootfs, /etc)` und überschneidet sich mit `/etc`.
   - Btrfs-Pool unter `/mnt/pool` mit dem Root-Subvolume `@`. Die Quelle `/mnt/pool/@/etc` hat die Identität `(btrfs, /@/etc)` und überschneidet sich mit `/etc`, das als `(btrfs, /@/etc)` eingehängt ist.
   - `/mnt/run` ist per Bind von `/run` eingehängt. Die Identität `(tmpfs-run, /)` überschneidet sich mit `/run`.
6. **Harte Denylist** (Pfade, deren Identität geprüft wird; sie lässt sich durch `bindRoots` nicht überschreiben):
   - `/` nur als **exakte Übereinstimmung** (Elena B3). Pfade darunter sind nicht schon deshalb verboten. Die Regel „übergeordnet“ aus 5 macht aber jede Quelle unmöglich, die `/etc` oder einen anderen Denylist-Eintrag enthält.
   - `/bin`, `/boot`, `/dev`, `/etc`, `/lib`, `/lib32`, `/lib64`, `/libx32`, `/opt`, `/proc`, `/root`, `/run`, `/sbin`, `/sys`, `/usr`
   - `/var/run`, `/var/log`, `/var/backups`, `/var/cache`, `/var/mail`, `/var/spool`
   - `/var/lib/docker`, `/var/lib/containerd`, `/var/lib/dockpit`, `/var/lib/dockpit-helper`, `/var/lib/samba`, `/var/lib/systemd`, `/var/lib/sudo`, `/var/lib/polkit-1`, `/var/lib/dpkg`, `/var/lib/apt`
   - `/tmp` und `/var/tmp`: Wegen `PrivateTmp=yes` des Helpers sind sie nicht verlässlich prüfbar und sind ohnehin für alle beschreibbar.
   - `/home` (G6, freigegeben Elena 2026-11-27): `/home` selbst und jede Quelle, deren Identität `/home` **enthält** (Vorgänger oder gleich), sind verboten. Pfade *unterhalb* von `/home` sind nur erlaubt, wenn die Quelle **wörtlich** mit `/home/<name>/…` beginnt und 5.2.1 vollständig besteht. Wer dieselben Daten über einen anderen Pfad erreicht, etwa über einen Bind von `/home` nach `/mnt/homes`, wird abgelehnt: Die Identität liegt unterhalb von `/home`, ohne über den wörtlichen `/home`-Pfad geprüft zu sein (`bind_denied`). Ganze Heimatverzeichnisse `/home/<name>` sind nach 5.2.1 Regel 1 verboten.
   - `DockerRootDir` aus `GET /info`, falls es verlegt wurde, etwa nach `/mnt/docker`. Ist der Wert leer, nicht absolut oder ungleich `filepath.Clean`, meldet der Helper `edit_unsupported` (Elena 2026-11-27).
   - Fehlt ein Eintrag auf dem Host, etwa `/lib32`, wird er übersprungen.
6a. **Pseudo-Dateisysteme** (G7, freigegeben Elena 2026-11-27): Liegt die Quelle oder einer ihrer Untermounts auf einem dieser Dateisystemtypen (Feld `fstype` in mountinfo), wird sie unabhängig von der Identität abgelehnt (`bind_denied_fstype`): `proc`, `sysfs`, `devtmpfs`, `devpts`, `cgroup`, `cgroup2`, `securityfs`, `debugfs`, `tracefs`, `bpf`, `configfs`, `fusectl`, `mqueue`, `hugetlbfs`, `pstore`, `efivarfs`, `binfmt_misc`, `autofs`, `nsfs`, `selinuxfs`, `rpc_pipefs`, `nfsd`, `overlay` und `ramfs`. Bei `overlay` gehören dazu die Dateisysteme von Containern und Images.
7. **Untermounts:** Docker hängt Binds rekursiv ein (`rbind`). Deshalb wird jeder Eintrag in `/proc/1/mountinfo`, dessen Mountpoint unterhalb der Quelle liegt, ebenfalls gegen die Denylist-Identitäten geprüft, mit dem Ergebnis `bind_denied_submount`. Beispiel: Unter `/srv/data/p` ist `proc` eingehängt.
8. **Propagation:** `bind.propagation` ist leer oder `rprivate`. `shared`, `rshared`, `slave` und `rslave` sind hart verboten. `bind.nonRecursive` ist nur `false`, und `CreateMountpoint` ist nur `false`.
9. `readOnly` ist frei wählbar. Unter `/home` ist es standardmäßig `true`.

**Wann geprüft wird:**

- in `preview`
- in `apply` im Prüfschritt (6.1)
- im Job **unmittelbar vor `create`** (Schritt 4)
- im Job **unmittelbar vor `start`** (Schritt 5)

Jede Prüfung liest mountinfo neu.

**Prüfung nach dem Start** (für **alle** Bind-Mounts, abgeschlossen vor `verified`):

- Der Helper liest `/proc/<State.Pid>/mountinfo` des neuen Containers und sucht für jedes Bind-Ziel den Eintrag.
- Schutz gegen wiederverwendete PIDs: Nach dem Lesen von mountinfo ruft der Helper `GET /containers/{new}/json` erneut auf. `State.Pid` und `State.StartedAt` müssen unverändert sein und `Running=true`, sonst wird die Prüfung wiederholt, bis `waitSeconds` erreicht ist, und dann folgt ein Rollback.
- `major:minor` und `root` müssen der geplanten Identität entsprechen, sonst meldet er `bind_identity_mismatch` und rollt zurück.
- Das gilt auch für die Bind-Quellen aus Volumes mit `o=bind`.

**Grenzen beim Lesen von mountinfo:** höchstens 4 MiB und 20 000 Zeilen je Datei, sonst `edit_unsupported` (fail closed). Die Oktal-Escapes `\040`, `\011`, `\012` und `\134` werden dekodiert.

**Nicht unterstützt:** Rootless-Docker (`rootless` in `SecurityOptions` aus `GET /info`) und jeder `dockerd` in einem anderen Mount-Namespace als PID 1, etwa per Snap. Letzteres wird nach C2 erkannt, nicht nur über das Rootless-Kennzeichen. In beiden Fällen meldet der Helper `edit_unsupported`.

Hinweis: Root im Container kann in beschreibbaren Binds Dateien mit setuid-Bit anlegen, weil Docker `CAP_FSETID` standardmäßig vergibt. Für den Host ist das nur relevant, wenn dieselben Dateien dort ausgeführt werden. Die Vorschau weist bei beschreibbaren Binds darauf hin. Eine Abhilfe ist `capDrop: ["FSETID"]`.

#### 5.2.1 Zusatzregeln für `/home` (freigegeben mit Auflagen, Elena, 2026-11-27)

Diese Regeln gelten zusätzlich zu 5.2, sobald eine Quelle unter `/home` liegt:

1. **Tiefe:** Die Quelle ist mindestens `/home/<name>/<eintrag>`. `/home` und `/home/<name>` selbst ergeben `bind_home_too_broad`.
2. **Konto:**
   - `<name>` erfüllt `^[a-z_][a-z0-9_-]{0,31}$`.
   - Das Konto existiert, und seine UID liegt zwischen `UID_MIN` und `UID_MAX` aus `/etc/login.defs` (Standard 1000–60000). Es ist nicht `nobody` und keines der Dienstkonten `dockpit` oder `_dockpit`.
   - Das Heimatverzeichnis in `passwd` ist **genau** `/home/<name>`.
   - Sonst meldet der Helper `bind_home_owner`. Gelesen wird über `os/user` bzw. `/etc/passwd`.
3. **Nur das eigene Heimatverzeichnis** (Auflage 1): `<name>` muss der **handelnde Admin** sein, also der Benutzer aus dem Erhöhungs-Token. Pfade unter den Heimatverzeichnissen anderer Benutzer ergeben `bind_home_foreign`.
4. **Keine Punkt-Komponenten:** Keine Komponente unterhalb von `/home/<name>` darf mit `.` beginnen (`bind_home_dotfile`). Damit sind unter anderem `.ssh`, `.gnupg`, `.config`, `.local`, `.docker`, `.kube`, `.aws` und `.bashrc` ausgeschlossen.
5. **Symlinks:** Regel 3 aus 5.2 gilt auch für `/home` selbst. Ist `/home` ein Symlink, wird die Quelle abgelehnt. Symlinks *innerhalb* des eingehängten Verzeichnisses löst der Container in seinem eigenen Namespace auf. Für den Host sind sie deshalb unkritisch.
6. **Vertrauenswürdiger Pfad** (Auflage 2):
   - `/` und `/home` gehören root.
   - `/home/<name>` und jede Komponente darunter bis zum Elternverzeichnis der Quelle gehören dem handelnden Admin oder root.
   - Keine dieser Komponenten ist für Gruppe oder andere beschreibbar, auch nicht per ACL.
   - Sonst meldet der Helper `bind_untrusted_path`.
7. **Schreibzugriff:** Standardmäßig gilt `readOnly=true`. Schreibzugriff ist möglich, die Vorschau warnt dann aber ausdrücklich.
8. **Nur Metadaten:** Unter `/home` öffnet der Helper Pfade ausschließlich mit `O_PATH`. Für die ACL-Prüfung ist das Öffnen von Verzeichnissen mit `O_RDONLY|O_DIRECTORY` erlaubt, aber ohne `getdents`. Dateiinhalte liest er nie.
9. **Auslieferung** (Auflage 6): `/home` steht nur in derselben Paketversion in den Standard-`bindRoots`, mit der auch die Unit-Änderung aus Abschnitt 8 ausgeliefert wird. Vorher ist die VM-Prüfung aus Abschnitt 8 nötig (Auflage 5).

Für benannte Volumes mit `type=volume` gilt:

- `source` hat das Format `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`.
- Existiert das Volume, muss `Driver` gleich `local` sein. Erlaubte `Options` sind entweder keine oder genau `{"type":"none","o":"bind","device":<Pfad>}`. Für `device` gelten **alle** Regeln aus 5.2 einschließlich Identität, vertrauenswürdigem Pfad und Untermounts. NFS- und CIFS-Optionen sowie andere Treiber ergeben `volume_driver_unsupported`.
- Der Plan speichert Name, Treiber und den Hash der Optionen. `apply` prüft diese Angaben erneut (M4).
- Existiert das Volume nicht, legt Docker es beim `create` mit dem Treiber `local` ohne Optionen an. Die Vorschau führt es unter `namedVolumesCreated` auf. Existiert es bei `apply` inzwischen doch, endet der Vorgang mit `409 conflict`.
- `VolumeOptions` (DriverConfig, Labels) werden nicht gesendet. `NoCopy` ist erlaubt. `Subpath` gibt es erst ab API 1.45 und ist deshalb nicht möglich.

Für `type=tmpfs` gilt: `tmpfsSizeBytes` liegt bei 0 bis 16 GiB, `tmpfsMode` bei 0 bis 0o1777. `source` bleibt leer.

Typen `npipe`, `cluster` und `image` sind hart verboten.

### 5.3 Bestandscontainer, die die Policy schon verletzen

**Empfehlung: Bearbeitung ablehnen, nur ansehen.** Hat ein Container eine harte Verletzung oder eine Abweichung, die die Host-Policy nicht abdeckt, gilt:

- `inspect` liefert `editable=false` mit einer Liste `violations` aus `{code, path}`.
- Die Oberfläche zeigt die Konfiguration schreibgeschützt und nennt die Gründe.
- `preview` und `apply` weisen den Container mit `422 policy_violation` ab.

Begründung: Eine Ausnahme für „unveränderte“ Verletzungen ist nicht sicher. Wer bei einem privilegierten Container, einem Container mit `/`-Bind oder einem Container mit Docker-Socket nur Image, Befehl oder Umgebung ändert, führt beliebigen Code als Host-root aus. Ein gestohlenes Erhöhungs-Token oder ein kompromittierter `dockpitd` könnte genau das nutzen. Die Grenze zwischen Webdienst und root, für die der Helper existiert, wäre damit aufgehoben.

Ausweg für berechtigte Fälle wie Host-Netz bei Home Assistant oder `/dev/dri` bei Jellyfin: Der Admin gibt sie bewusst in `/etc/dockpit/container-policy.json` frei, und dazu braucht er root am Host. Harte Verbote wie `Privileged`, `SYS_ADMIN`, Socket-Binds oder `pid=host` lassen sich nie freigeben. Solche Container bleiben in Dockpit schreibgeschützt und werden per CLI oder Compose gepflegt.

## 6. Ablauf beim Ersetzen

### 6.1 Prüfschritt vor dem Job (synchron in `apply`)

0. **Freigabe zuerst** (F-2b): `elevations.use` mit dem aktuellen Token-Hash läuft **vor** `Nonces.Take`. Ohne gültige Freigabe wird keine Nonce verbraucht, und die Antwort ist `403` mit Audit `denied`.
1. **Nonce:**
   - Schlüssel in der Nonce-Map ist SHA-256 der Nonce. Der Eintrag wird unter der Sperre **zuerst entnommen** (verbraucht), erst danach folgen alle weiteren Prüfungen.
   - Die Nonce ist gebunden an:
     - Benutzer
     - SHA-256 des Erhöhungs-Tokens (M4)
     - Container-ID
     - Revision
     - Plan-Hash
   - `POST /v1/elevate/drop` und das Ablaufen der Freigabe machen alle Nonces dieser Freigabe ungültig.
   - `confirmName` muss byte-genau übereinstimmen.
2. **Sperre:**
   - Die helperweite Job-Sperre wird mit `TryLock` genommen. Ist sie belegt, folgt `409 busy`. Sie wird erst im Endzustand des Jobs freigegeben (`applied`, `rolled_back` oder `rollback_failed`).
   - Liegt im Journalverzeichnis ein offener Eintrag, ein unlesbarer Eintrag oder eine fremde Datei, folgt ebenfalls `409 busy` (6.3).
   - Zusätzlich gibt es eine Sperrmenge `edit_in_progress`, die **nur volle Container-IDs** enthält: die alte ID, die zugleich die ID der Sicherung ist, und die neue ID, sobald sie bekannt ist. Namen werden nicht gesperrt (13.1, Punkt 2). `inspect`/`preview` melden für einen gesperrten Container `edit_in_progress`, `apply` antwortet mit `409 conflict`.
   - **Auflage (Elena):** Jede künftige ändernde Container-Operation akzeptiert nur volle IDs `^[a-f0-9]{64}$` und prüft vor jedem Docker-Aufruf `Locked()`. Eine Sperre nach Namen ist damit nicht nötig.
3. **Revision:** `GET /containers/{id}/json` erneut aufrufen und die Revision vergleichen. Bei einer Abweichung folgt `409 conflict`.
4. **Abhängigkeiten nach Identität** (M4). Bei jeder Abweichung folgt `409 conflict`:
   - Die Image-**ID** aus `GET /images/{ref}/json` muss der Image-ID im Plan entsprechen. Ein Tag, der inzwischen auf ein anderes Image zeigt, ergibt einen Konflikt.
   - Jedes Netzwerk muss dieselbe Netzwerk-**ID** wie in der Vorschau haben. `EndpointsConfig` wird mit der Netzwerk-ID als Schlüssel gebaut, nicht mit dem Namen.
   - Jedes Volume muss in Existenz, Treiber und Options-Hash dem Plan entsprechen.
5. **Policy erneut** auf den gespeicherten Plan anwenden: Bind-Identitäten und vertrauenswürdiger Pfad (5.2), belegte Ports (Abschnitt 4, M2) und die Host-Policy.
5a. **Plan-Digest:** Der Helper berechnet den Plan aus dem aktuellen Stand neu und vergleicht seinen Digest mit dem Plan aus `preview`. Bei einer Abweichung folgt `409 conflict`.
6. Journal-Eintrag `prepared` anlegen (6.3), dann `202` senden.

**Start, Stopp und Neustart über den bestehenden Proxy** (M5):

- Der Helper akzeptiert für `POST /containers/{id}/start|stop|restart` nur noch die volle ID `^[a-f0-9]{64}$`. Ist `{id}` in der Sperrmenge, antwortet er mit `409` (Klartext `edit in progress`) und schreibt das Audit-Ereignis `locked`.
- `dockpitd` ermittelt die volle ID aus seiner Containerliste. Lesende Proxy-Routen dürfen weiterhin Namen verwenden.
- Das ändert die Schnittstelle zwischen Helper und `dockpitd`. `API.md` muss angepasst werden (Lukas).

### 6.2 Schritte

Für jeden Schritt gilt (Elena B4):

- **Absicht zuerst:** Vor jedem Docker-Aufruf schreibt der Helper `intent=<schritt>` ins Journal (fsync). Erst danach ruft er Docker auf. Nach dem Aufruf schreibt er das Ergebnis, zum Beispiel `phase=<zustand>` und gegebenenfalls `newId`.
- **Wahrheit aus Docker:** Bei Wiederholung oder Recovery bestimmt der Ist-Zustand in Docker, was geschehen ist, nicht das Journal. Das Journal sagt nur, was geschehen *sein könnte*. Jeder Schritt ist idempotent.
- Jeder Docker-Aufruf hat einen eigenen Kontext-Timeout. Der Proxy-Client mit 25 s reicht nicht.

| # | Zustand danach | Aufruf | Timeout |
|---|---|---|---|
| 1 | `old_restart_disabled` | `update` mit `RestartPolicy={"Name":"no"}`. Die ursprüngliche Richtlinie steht im Journal | 10 s |
| 2 | `old_stopped` | `stop?t=<StopTimeout des alten Containers, sonst 10, höchstens 300>`, nur wenn er lief. Ob er läuft, liest der Helper in diesem Schritt **live aus Docker** und nicht aus dem Plan (S-2). Das Ergebnis steht als `oldWasRunning` im Journal | t + 15 s |
| 3 | `old_renamed` | `rename?name=<name>-dockpit-bak-<8 hex>`. Der Sicherungsname steht schon in `prepared` | 10 s |
| 4 | `new_created` | Bind-Prüfung (5.2) erneut. **Image-ID erneut abfragen** (`GET /images/{ref}/json`); weicht sie von der Image-ID im Plan ab, folgt ohne `create` ein Rollback mit Hinweis `image_changed` (M-4, [container-create.md](container-create.md) §5.1, O5). Dann `create?name=<name>`. Der Body enthält das Label **`io.dockpit.edit.job=<jobId>`**. Die `Id` kommt sofort in die Sperrmenge und mit der Phase ins Journal (ein Absturz dazwischen wird über die Label-Suche abgedeckt). **Danach** `GET /containers/{new}/json`: `.Image` muss die Image-ID des Plans sein, sonst Rollback (neuer Container wird entfernt) mit Hinweis `image_changed`. Statusmeldung: „Image hat sich geändert. Der alte Container wurde wiederhergestellt.“ | 30 s |
| 5 | `new_started` | Bind-Prüfung (5.2) erneut. Dann `start`, nur wenn der alte Container lief. Sonst weiter mit Schritt 7, ohne Laufprüfung, aber mit Bind-Prüfung vor dem Commit | 30 s |
| 6 | `verified` | Abfrage von `GET /containers/{new}/json` jede Sekunde bis `waitSeconds`. Erfolg bedeutet: `State.Running=true`, `Restarting=false`, `RestartCount` gleich 0, die **mountinfo-Prüfung aller Bind-Mounts** (5.2) bestanden, und bei aktivem Healthcheck `Health.Status=healthy`. Ohne Healthcheck muss der Container die letzten 10 s durchgehend laufen. Andernfalls folgt ein Rollback | `waitSeconds` |
| 7 | `committed` | Die Sicherung in die Sicherungsliste eintragen (6.4). Ohne `keepBackup`: `DELETE /containers/{old}?v=false&force=false` und den Eintrag wieder entfernen. Mit `keepBackup`: Die Sicherung bleibt gestoppt mit `RestartPolicy=no` und `keepUntil = jetzt + backupRetentionDays` | 30 s |
| 8 | – | Journal löschen, Audit `applied`, Job-Sperre freigeben | – |

Scheitert das Entfernen in Schritt 7, lautet das Ergebnis trotzdem `applied` mit Hinweis. Das Audit vermerkt `backup_not_removed`, der Listeneintrag erhält `keepUntil = jetzt`, und der nächste Aufräumlauf (6.4) entfernt die Sicherung.

Ist die Sicherungsliste nicht schreibbar, lautet das Ergebnis ebenfalls `applied`, mit dem Hinweis `backup_not_listed` (13.1, Punkt 5). Der Helper entfernt die Sicherung dann nie automatisch. Die Hinweise `backup_not_listed` und `backup_not_removed` können zusammen auftreten. Der Job meldet dann beide und die feste Meldung „Container wurde ersetzt. Die Sicherung wird nicht automatisch entfernt.“

**Rollback** bei Fehlern in den Schritten 1–6, auch bei Kontextabbruch. Zustand `rolling_back`:

0. **`check_old`** (M-1): Zuerst prüft der Helper über die alte ID, ob der alte Container noch existiert. Fehlt er, entfernt der Helper **nichts**, auch nicht den neuen Container, denn dieser wäre dann die einzige Kopie. Das Ergebnis lautet `rollback_failed`. Akzeptiertes Restrisiko: Zwischen `check_old` und `remove_new` bleibt ein kurzes Fenster, in dem der alte Container von außen entfernt werden kann (ROADMAP N-2).
1. **Neuen Container entfernen** mit `DELETE /containers/{new}?v=false&force=true`, aber **nur**, wenn eine dieser Bedingungen gilt:
   - Die ID entspricht der `newId` im Journal.
   - Oder es gibt im Journal keine `newId` (Absturz zwischen `create` und Journal-Schreiben), und der Container trägt das Label `io.dockpit.edit.job=<jobId>` dieses Jobs. Er wird über `GET /containers/json?all=true&filters={"label":["io.dockpit.edit.job=<jobId>"]}` gefunden. Gibt es mehr als einen Treffer, wird nichts entfernt und das Ergebnis lautet `rollback_failed`.
   - Ein Container, der nur den Originalnamen trägt, wird **nie** entfernt.
2. Trägt der alte Container (geprüft über die ID) den Sicherungsnamen, wird er auf den Originalnamen zurückbenannt.
3. Die ursprüngliche `RestartPolicy` wird wiederhergestellt.
4. Lief der alte Container vorher, wird er gestartet.
5. Ergebnis `rolled_back`, Journal löschen, Sperre freigeben. Scheitert ein Schritt, folgen bis zu 3 Wiederholungen mit Backoff, danach `rollback_failed`. Das Journal bleibt dann bestehen, das Audit erhält `apply_end` mit `rollback_failed` und dem Hinweis `rollback_step:<schritt>`, und die Oberfläche zeigt feste Textbausteine mit den IDs. Die Sperre bleibt bis zum erfolgreichen Recovery bestehen.
6. **Erneuter Versuch nach `rollback_failed`** (13.1, Punkt 3): Der nächste automatische Versuch kommt mit dem Recovery-Lauf nach 6 Stunden oder beim nächsten Helper-Start. Er beginnt wieder mit `check_old`. Der neue Container wird beim Wiederholen nur noch mit `force=false` entfernt (S-1). Läuft er, schlägt das Entfernen fehl, und der Eintrag bleibt offen. Bis dahin antwortet `apply` mit `409 busy`. Die Abhilfe von Hand beschreibt `INSTALL.md` („Container-Bearbeitung: Störungen beheben“).

**Label `io.dockpit.edit.job`:**

- `normalize` entfernt das Label bei späteren Bearbeitungen stillschweigend. Es ist keine Verletzung und erscheint nicht im Spec.
- Ein neuer Plan setzt das Label mit der neuen `jobId`.

### 6.3 Journal und Absturzsicherheit

- **Ablage:** Zustandsverzeichnis des Helpers über das Flag `-state-dir`, Standard `/var/lib/dockpit-helper`. Darin liegt das Journal unter `edit-journal/<volle-alte-id>.json` mit den Rechten `0600`, Verzeichnisse `0700`. Neu in der Helper-Unit: `StateDirectory=dockpit-helper` mit `StateDirectoryMode=0700` (kommt mit dem Packaging-PR). Das Verzeichnis ist getrennt von `/var/lib/dockpit` des Webdienstes. Zugriff nur über `os.Root` auf dem State-Verzeichnis (Abschnitt 9).
- **Zustandsverzeichnis unbrauchbar** (fehlt, falscher Besitzer oder falsche Rechte, nicht beschreibbar): Bearbeiten ist aus. `inspect` meldet `edit_unsupported`, die Ursache steht nur im Error-Log des Helpers.
- **Atomar schreiben:** temporäre Datei im selben Verzeichnis, `fsync`, `rename`, `fsync` des Verzeichnisses.
- **Strikter Parser, fail closed:** Jede Datei im Journalverzeichnis wird streng dekodiert. Eine unlesbare Datei, ein ungültiger Eintrag oder eine fremde Datei, die nicht dem Muster `<64 hex>.json` entspricht, blockiert **alle** Bearbeitungen (`409 busy`), bis der Admin sie geprüft und entfernt hat (13.1, Punkt 6, Anleitung in `INSTALL.md`).
- **Inhalt:**
  - `version`, `jobId`, `user`, `phase`, `intent`. Einen `grantHash` enthält das Journal **nicht** (13.1, Punkt 1): Recovery läuft als `system` und braucht keine Freigabe.
  - `oldId`, `oldName`, `backupName`, `oldWasRunning`, `oldRestartPolicy`
  - `newId`, `imageId`, `networkIds`, `planHash`, `keepBackup`, `startedAt`
  - **keine** Env- oder Label-Werte
- **Recovery** beim Start des Helpers, danach alle 6 Stunden und vor jedem neuen Job. Ist Docker nicht erreichbar, wiederholt der Helper den Lauf jede Minute. Für jeden Eintrag gilt:
  1. Ist-Zustand erheben:
     - alter Container über `oldId`: Name, Status und Restart-Policy
     - neuer Container über `newId`, sonst über den Label-Filter mit `jobId`
  2. Liegt `phase` vor `verified`, folgt ein Rollback nach 6.2. Jeder Schritt richtet sich nach dem Ist-Zustand. Zum Beispiel wird der Name nur zurückbenannt, wenn der alte Container noch den Sicherungsnamen trägt.
  3. Bei `phase` gleich `verified` wird Schritt 7 abgeschlossen. Fehlt der neue Container inzwischen, folgt stattdessen ein Rollback.
  4. Bei `phase` gleich `committed` wird nur das Journal gelöscht.
  5. Ist Docker nicht erreichbar, versucht der Helper es jede Minute erneut. Solange Einträge offen sind, nimmt er keine neuen Jobs an (`409 busy`).
- Recovery wird als Ereignis `recover` mit dem Benutzer `system` und der ursprünglichen `jobId` auditiert.
- Ein Helper-Neustart beendet laufende HTTP-Verbindungen. `dockpitd` erhält auf `status` dann `404` und zeigt „Vorgang wurde vom Helper abgeschlossen; Ergebnis im Audit-Log“.

### 6.4 Automatisches Aufräumen der Sicherungen (Entscheidung 2026-11-27)

**Sicherungsliste:** `/var/lib/dockpit-helper/backups.json` mit den Rechten `0600`, atomar geschrieben wie das Journal. Ein Eintrag besteht aus `backupId` (64 hex), `backupName`, `originalName`, `jobId`, `newId`, `committedAt`, `keepUntil` und `user`. Nur der Helper legt Einträge an, nämlich in Schritt 7 eines erfolgreich abgeschlossenen Jobs. Die Liste hat höchstens 1024 Einträge. Ab 80 % Füllstand schreibt der Helper eine Warnung ins Log. Ist die Liste nicht schreibbar, gilt der Hinweis `backup_not_listed` aus 6.2.

**Wann aufgeräumt wird:**
- direkt nach jedem Job mit dem Ergebnis `applied`
- nach dem Abgleich des Journals beim Start des Helpers
- danach alle 6 Stunden

Jeder Lauf hat ein Zeitbudget von 5 Minuten. Was am Ende des Budgets noch offen ist, bleibt für den nächsten Lauf. Bekannte Schwäche: Ein durch das Budget-Ende abgebrochener Aufruf wird derzeit als `failed` gezählt und auditiert (ROADMAP N-1).

**Eine Sicherung wird nur entfernt, wenn alle Bedingungen erfüllt sind:**
1. Für die ID gibt es einen Eintrag in der Sicherungsliste, und `keepUntil` ist erreicht. Container, die nur dem Namensmuster `<name>-dockpit-bak-<8hex>` entsprechen, aber nicht in der Liste stehen, rührt der Helper **nie** an. Sie könnten per CLI angelegt worden sein. Solche Container werden einmal je Lauf im Helper-Log gemeldet, ohne Audit.
2. **Kein offener Journal-Eintrag** verweist auf diese ID, weder als `oldId` noch als `newId`. Solange ein Journal-Eintrag offen ist (`rollback_failed` oder eine ausstehende Wiederherstellung), entfällt der Lauf für die betroffenen IDs vollständig.
3. Der Inspect-Aufruf passt zur Liste:
   - Die `Id` ist gleich.
   - Der Name ist weiterhin genau der `backupName`.
   - `State.Status` ist `exited` oder `created`. Läuft die Sicherung, hat sie jemand von Hand gestartet, und sie bleibt stehen.
   - `RestartPolicy.Name` ist `no`.
4. Der neue Container `newId` existiert noch. Fehlt er, wurde er von außen entfernt, und die Sicherung ist dann die einzige Kopie. In diesem Fall bleibt sie erhalten, und das Audit erhält `backup_cleanup` mit dem Ergebnis `kept_orphan`.

**Aufruf:** `DELETE /v1.44/containers/{backupId}?v=false&force=false`, nie mit `force=true`. Danach wird der Eintrag aus der Liste entfernt.
- `404` gilt als erledigt, der Eintrag wird entfernt und das Ergebnis lautet `already_gone`.
- Andere Fehler: Der Eintrag bleibt, der nächste Lauf versucht es erneut. Nach 5 Fehlversuchen wird nur noch einmal täglich im Audit gemeldet.

**Audit:** Operation `backup_cleanup` mit dem Benutzer `system`. Dazu kommen `backupId`, `backupName`, `originalName`, `jobId`, das Ergebnis (`removed`, `already_gone`, `kept_running`, `kept_orphan`, `kept_mismatch`, `failed`) und der auslösende Benutzer des ursprünglichen Jobs (`TriggerUser`). Ergebnisse `kept_*` werden je Eintrag höchstens einmal am Tag auditiert (13.1, Punkt 4).

**Sperren:** Der Aufräumlauf nutzt dieselbe helperweite Job-Sperre wie `apply`. Er läuft also nie parallel zu einer Ersetzung.

Die Oberfläche zeigt behaltene Sicherungen in der Containerliste mit dem Hinweis „Sicherung, wird am <Datum> entfernt“. Ein manuelles Entfernen kommt mit der Operation „Container entfernen“ in einem späteren Schritt.

### 6.5 Daten

- **Benannte Volumes und Bind-Mounts** bleiben unverändert, denn der Helper löscht nie mit `v=true`.
- **Anonyme Volumes** erkennt der Helper an `Mounts[].Type=volume`, einem 64-stelligen Hex-Namen, der nicht aus einem `Mounts` oder `Binds` des Specs stammt, oder am Label `com.docker.volume.anonymous` ab Docker 23. Sie werden beim neuen Container **ausdrücklich** als `type=volume, source=<name>` am selben Ziel eingehängt. So gehen die Daten nicht verloren, wie es sonst bei `docker run` ohne `--volumes-from` passiert. Entfernt der Benutzer das Ziel, bleibt das Volume verwaist erhalten und die Vorschau führt es unter `anonymousVolumesDetached` auf. Folge: Das Volume ist danach ausdrücklich eingehängt und wird von einem späteren `docker rm -v` nicht mehr entfernt. Das steht so in der Dokumentation.
- **Beschreibbare Container-Schicht:**
  - Dateien, die außerhalb von Volumes im Container geschrieben wurden, gehen beim Ersetzen verloren.
  - Die Vorschau zeigt `SizeRw` aus `?size=true`. Ist der Wert > 0, steht dort ein deutlicher Hinweis. Ist der Wert nicht ermittelbar, etwa nach einem Timeout von 10 s, zeigt sie `null` mit dem Hinweis „unbekannt“.
  - Mit `keepBackup=true` bleibt die Schicht im gestoppten Sicherungscontainer erhalten.
  - `docker commit` wird nicht angeboten.
- **Unterbrechung:** Ein laufender Container ist von Schritt 2 bis Schritt 6 nicht erreichbar. Die Vorschau zeigt `downtime=true`.

## 7. Autorisierung, Bestätigung, Audit

### `dockpitd`, öffentliche API (Umsetzung durch Gregor, Doku durch Lukas)

| Route | Stufe | Weiterleitung an den Helper |
|---|---|---|
| `GET /api/docker/containers/{id}/edit` | Verwaltungszugriff | `inspect` |
| `POST /api/docker/containers/{id}/edit/preview` | Verwaltungszugriff + CSRF, Body ≤ 256 KiB | `preview` |
| `POST /api/docker/containers/{id}/edit/apply` | Verwaltungszugriff + CSRF | `apply` |
| `GET /api/docker/edit-jobs/{jobId}` | Verwaltungszugriff | `status` |

- `dockpitd` prüft das Schema strikt vor. Den Body leitet es als **neu serialisiertes** typisiertes Objekt weiter, nicht als Rohbytes.
- `dockpitd` speichert Bestätigungs-Nonces nicht und protokolliert sie nicht.
- Ein eigener Helper-Client mit 15 s Timeout genügt, weil `apply` asynchron läuft. `preview` mit `?size=true` kann bis zu 10 s brauchen.
- Fehlercodes für das Frontend: `policy_violation`, `edit_unsupported`, `compose_managed`, `image_missing`, `port_in_use`, `conflict`, `busy` und `invalid_input` mit Meldung. Bei `policy_violation` und `invalid_input` kommt eine Liste `{code, path}` dazu. Die Codes stammen aus einem festen Katalog und enthalten keine Docker-Rohtexte.

### Audit

Die bestehende Signatur `DockerAudit(action, outcome, user, container)` reicht nicht aus. Für Edit-Events braucht es strukturierte Felder (Aufgabe für Gregor: neue Funktion `DockerEditAudit(Event)`).

| Feld | Helper | `dockpitd` |
|---|---|---|
| Zeit, Benutzer (Helper: aus dem Token), Request-ID | ja | ja |
| Operation (`inspect`, `preview`, `apply_start`, `apply_end`, `recover`, `backup_cleanup`, `locked`; `status` nur bei `denied`) | ja | ja |
| Ergebnis (`success`, `denied`, `invalid`, `policy_violation`, `conflict`, `busy`, `applied`, `rolled_back`, `rollback_failed`) | ja | ja |
| `containerId` (alt), `newId`, `name`, `jobId` | ja | ja |
| Image alt → neu: Referenz **und Image-ID** | ja | ja |
| geänderte Feldpfade, z. B. `env.TZ`, `mounts[/config]`, `capAdd` | ja | ja |
| **Werte** privilegierelevanter, nicht geheimer Felder (M3), jeweils alt → neu: Mounts (`type`, `source`, `target`, `readOnly`, Volume-Name), `capAdd`, `capDrop`, Geräte, Netzwerkmodus und Netzwerke (Name und ID, IP-Adressen), Ports (`hostIp:hostPort->containerPort/proto`), `user`, `securityOpt`, `restartPolicy`, privilegiert wirkende Label-**Schlüssel** aus M1 | ja | ja |
| Policy-Codes bei Ablehnung | ja | ja |
| Dauer, fehlgeschlagener Schritt | ja | – |
| **Nie:** Env-Werte, Label-Werte, `command`, `entrypoint`, `healthcheck.test` (als vertraulich eingestuft, nur der Pfad wird protokolliert), Token, Nonces | – | – |

## 8. Helper-Unit und Berechtigungen

- Es werden keine neuen Capabilities gebraucht. Der Zugriff auf den Docker-Socket ergibt sich daraus, dass der Prozess als root läuft.
- **Reservierte Ports (C1):** Die Unit erhält die folgenden Zeilen. `/etc/default/dockpit` ist ein Conffile mit `root:root` und `0644`. Die Variable `DOCKPIT_ARGS` des Webdienstes liest der Helper nicht.

  ```ini
  # Root-eigene Konfiguration, z. B. DOCKPIT_HELPER_ARGS="-reserved-ports 22/tcp,8443/tcp"
  EnvironmentFile=-/etc/default/dockpit
  ExecStart=/usr/bin/dockpit-helper $DOCKPIT_HELPER_ARGS
  ```

- `StateDirectory=dockpit-helper` und `StateDirectoryMode=0700` für das Journal. Wegen `ProtectSystem=strict` ist kein eigener `ReadWritePaths`-Eintrag nötig, weil `StateDirectory` den Pfad beschreibbar macht. Ab systemd 252 verfügbar, also Debian 12/13.
- **`/home` prüfbar machen (freigegeben mit Auflagen, Elena, 2026-11-27):** Statt `ProtectHome=yes` gilt:

  ```ini
  # /home nur lesbar einblenden, damit der Helper Bind-Quellen unter /home prüfen kann
  # (O_PATH, Besitzer, Modus, ACL, keine Punkt-Komponenten). Er liest dort keine Dateiinhalte.
  ProtectHome=tmpfs
  # Host-/home inklusive Untermounts schreibgeschützt über das leere tmpfs legen.
  # "-" = kein Startfehler, wenn /home fehlt. /root und /run/user bleiben leer.
  BindReadOnlyPaths=-/home
  # Erst starten, wenn /home (z. B. eigene Partition, NFS) eingehängt ist,
  # sonst sähe der Helper ein leeres Verzeichnis.
  RequiresMountsFor=/home
  ```

  - `ProtectHome=tmpfs` gibt es ab systemd 242, `BindReadOnlyPaths=` ab 233 und `RequiresMountsFor=` (Abschnitt `[Unit]`) schon länger. Debian 12 hat systemd 252, Debian 13 hat 257. `ProtectHome=read-only` ist ausdrücklich nicht gewählt, weil es `/root` und `/run/user` lesbar machen würde.
  - `SystemCallFilter=~@mount` bleibt. Die Mounts richtet systemd vor dem Start des Dienstes ein.
  - `/proc/1/mountinfo` und `/proc/<pid>/mountinfo` des Containers muss der Helper ohne `CAP_SYS_PTRACE` lesen können. `/proc/1/root` wird nicht benutzt. Auf der VM ist zu prüfen, dass das Lesen unter `CapabilityBoundingSet=` ohne Ptrace-Capability gelingt. `mountinfo` anderer Prozesse hat die Rechte `0444` und braucht kein `CAP_SYS_PTRACE`. Gelingt das Lesen nicht, sind zuerst `hidepid=` an `/proc` und `ProtectProc=` der Unit zu prüfen. `CAP_SYS_PTRACE` ist **von Elena abgelehnt**. Ohne Zugriff bleibt das Edit-Modul aus (fail closed).
  - Folge für 0.3: `useradd -m` aus dem Helper kann weiterhin keine Heimatverzeichnisse anlegen. Das ist eine eigene Entscheidung.
  - **VM-Prüfung auf Debian 12 und 13** (Auflage 5), nicht auf dem Entwicklerrechner:
    - `nsenter -t <helper-pid> -m ls /home` zeigt die Host-Heimatverzeichnisse einschließlich Untermounts, etwa eine eigene Partition unter `/home/anna/media`.
    - `nsenter -t <helper-pid> -m ls -A /root` ist leer.
    - Schreiben unter `/home` schlägt mit `EROFS` fehl.
    - Das Lesen von `/proc/1/mountinfo` gelingt.
    - `systemd-analyze security dockpit-helper` vorher und nachher ausführen und beide Werte festhalten. Ausgangswert: 4,5.
    - **Status (2026-11-28):** Debian 13 hat der Nutzer in der VM-Abnahme bestätigt, die einzelnen Prüfpunkte und der Laufzeitwert sind aber nicht protokolliert. Debian 12 ist nicht geprüft. Beides ist vor dem Release-Tag nachzutragen oder in `INSTALL.md` als „nicht geprüft“ zu führen (R2).
  - Die Unit-Änderung und `/home` in den Standard-`bindRoots` werden zusammen in **derselben** Paketversion ausgeliefert (Auflage 6). Erfüllt: Unit in `2b50020`, Policy in `1ee7fa5`, kein Tag dazwischen.
  - Die Unit setzt bewusst kein `PrivatePIDs=` und kein `ProtectProc=`, weil C2 `/proc/1/mountinfo` liest. `ProcSubset=pid` fehlt ebenfalls, weil es `/proc/net` verdecken würde. Ein Kommentar in der Unit hält das fest (H1-2, `91315ee`).
- `PrivateTmp=yes` bleibt, deshalb stehen `/tmp` und `/var/tmp` auf der Denylist.
- Das Conffile `/etc/dockpit/container-policy.json` wird mit den Standardwerten ausgeliefert, `root:root` mit `0644`. Die Maintainer-Skripte verändern es nicht.
- Nach der Unit-Änderung `systemd-analyze security dockpit-helper` erneut ausführen und das Ergebnis festhalten. Der bisherige Wert ist 4,5.

## 9. Pflichten für die Implementierung (Gregor, Auflagen Elena)

1. **Eigene Create-Struktur:** Der Create-Body ist eine Dockpit-eigene Go-Struktur, die nur die Felder der Allowlist enthält. Typen aus dem Docker-SDK werden nicht verwendet. `MaskedPaths`, `ReadonlyPaths`, `Privileged`, `Binds`, `Devices` (außer dem typisierten Allowlist-Feld), `Sysctls`, `CgroupParent`, `SecurityOpt` (außer der festen Menge) und Ähnliches **existieren als Felder nicht**. Ein Golden-Test serialisiert die Struktur und prüft die Schlüsselmenge gegen eine feste Liste.
2. **Policy-Datei:**
   - `Lstat` stellt sicher, dass die Datei kein Symlink ist.
   - Sie muss eine reguläre Datei sein, `root:root` gehören und darf nicht für Gruppe oder andere beschreibbar sein. Das Verzeichnis `/etc/dockpit` muss dieselben Bedingungen erfüllen.
   - Sie wird strikt dekodiert, unbekannte Felder sind ein Fehler.
   - Jeder Wert wird auf seinen Bereich geprüft: Wurzeln absolut und mit gültiger Identität, feste Mengen für Capabilities, Geräte und Label-Präfixe, `backupRetentionDays` 1–90.
   - Bei jedem Fehler bleibt das Edit-Modul aus (fail closed). Der Fehler wird nur im Helper-Log gemeldet.
3. **Geräte:** Jedes Gerät in `allowDevices` wird per `Lstat` geprüft. Es muss ein Zeichengerät mit der erwarteten `major:minor` sein (`226:*` bzw. `10:200`). Symlinks und `by-path`-Pfade sind verboten.
4. **Nonces:**
   - Die Map verwendet SHA-256 der Nonce als Schlüssel.
   - Die Nonce wird unter der Sperre **verbraucht, bevor** andere Prüfungen laufen.
   - Der Vergleich der gebundenen Werte erfolgt mit `subtle.ConstantTimeCompare`, wo Geheimnisse beteiligt sind.
5. **Job-Sperre:** `sync.Mutex.TryLock`. Freigabe nur im Endzustand des Jobs, nie per `defer` im HTTP-Handler.
6. **Dateien im State-Verzeichnis:** Journal und Sicherungsliste nur über `os.Root` auf `/var/lib/dockpit-helper`, atomar schreiben (temporäre Datei, fsync, rename, fsync des Verzeichnisses).
7. **Pfadprüfung:** `openat` mit `O_PATH|O_NOFOLLOW` je Komponente, bevorzugt `openat2` mit `RESOLVE_NO_SYMLINKS` (ab Kernel 5.6). Keine String-Prüfungen per `Lstat` auf zusammengesetzten Pfaden.
8. **mountinfo-Parser:** Er dekodiert `\040`, `\011`, `\012` und `\134`, berücksichtigt die optionalen Felder bis `-` und die Grenzen aus Abschnitt 3. Er hat ein eigenes Fuzz-Ziel.
9. **Antworten:** `inspect` und `preview` tragen `Cache-Control: no-store` in Helper und `dockpitd`. `dockpitd` protokolliert ihre Bodies nie, auch nicht im Debug-Modus.
10. **`inspect` prüft den Bestand vollständig** (Pflicht für Phase 2, Elena 2026-11-27): Bevor `editable=true` gemeldet wird, laufen `CheckBind`, `CheckVolumeOptions` und `CheckDevices` auf allen Mounts, Volumes und Geräten des **bestehenden** Containers. Jede Verletzung führt zu `editable=false` mit den Codes.
11. **Echte Fixtures vor Phase 2** (Elena 2026-11-27): Phase 2 (Routen, Executor, Verdrahtung) wird erst angebunden, wenn die echten, anonymisierten Fixtures von API 1.44 (G15) die synthetischen ersetzt haben und die Tests damit grün sind.

## 9a. Hinweise (Elena)

- `allowHostNetwork` gibt den Containern Zugriff auf Loopback-Dienste des Hosts und auf abstrakte Unix-Sockets.
- Adressen in `macvlan` und `ipvlan` dürfen nicht dem Gateway oder einer Host-Adresse entsprechen (Abschnitt 4).
- Root im Container kann in beschreibbaren Binds setuid-Dateien anlegen (`CAP_FSETID`). Siehe 5.2.
- `kept_orphan` nach einer Kette von Bearbeitungen ist akzeptiert. Eine Sicherung bleibt stehen, wenn der Container, der sie ersetzt hat, später erneut ersetzt wurde. Sie wird dann manuell entfernt.
- Das automatische Aufräumen der Sicherungen (6.4) ist unverändert freigegeben.
- Folge von B2 und C3 für die Praxis: Ein Elternverzeichnis, das nicht root gehört oder ohne Sticky-Bit für Gruppe oder andere beschreibbar ist, wird abgelehnt (`bind_untrusted_path`). Ein Beispiel ist Unraid-typisch `/mnt/user` mit `0777`. Die Quelle selbst darf beschreibbar sein. In Schritt 1 gibt es dafür keine Freigabe. `INSTALL.md` zeigt `chmod 1777` oder `0755` als Abhilfe (Lukas).

## 9b. Codeaufteilung (Vorschlag)

- `backend/internal/dockeredit/` (nur im Helper, ohne cgo):
  - `spec.go`: Typen und Validierung
  - `policy.go`: harte Regeln und Host-Policy
  - `normalize.go`: Inspect und Image zu Spec
  - `build.go`: Spec zu Create-Body
  - `diff.go`
  - `plan.go`
  - `executor.go`: Zustandsautomat
  - `journal.go`
  - `engine.go`: schmales Interface `Engine` mit den Methoden aus Abschnitt 2
- Die Implementierung des `Engine`-Interfaces nutzt einen eigenen HTTP-Client am Docker-Socket mit dem festen Präfix `/v1.44`.
- `helperapi` bekommt nur Routen und die Verdrahtung von Erhöhung und Audit. `dockerproxy` bleibt unverändert, abgesehen von der Prüfung der Sperrmenge in `handleDocker`.

## 10. Testplan

### Unit-Tests (Fake-Engine, ohne Docker)

- **Validierung:** Tabellentests je Feld für die Grenzwerte (Länge, Anzahl, Bereich), ungültiges UTF-8, NUL, doppelte Schlüssel, unbekannte JSON-Felder und reservierte Labels.
- **Policy:**
  - Jedes harte Verbot einzeln: Privileged, jede verbotene Capability, `CAP_SYS_ADMIN`-Schreibweise, `seccomp=unconfined`, `pid=host`, `container:x`, Sysctls, Devices, `VolumesFrom`.
  - Host-Policy mit und ohne Freigaben, Verhalten bei unbekannten Feldern in der Policy-Datei.
- **`/home`-Regeln** auf einem temporären Baum mit einem eingespeisten Kontenverzeichnis:
  - `/home` und `/home/anna` als Quelle werden abgelehnt, `/home/anna/media` wird für den Admin `anna` angenommen. Für den Admin `ben` wird es abgelehnt (`bind_home_foreign`).
  - Abgelehnt werden: UID > `UID_MAX`, ein `passwd`-Heimatverzeichnis ungleich `/home/<name>` und ein für die Gruppe beschreibbares `/home/anna/media`-Elternverzeichnis.
  - Abgelehnt werden `/home/anna/.ssh`, `/home/anna/media/.git` und `/home/anna/.config/app`.
  - Abgelehnt wird ein Heimatverzeichnis eines Dienstkontos mit UID < 1000, ebenso ein verwaistes Heimatverzeichnis ohne Konto und `/home` als Symlink.
  - Standardmäßig wird `readOnly=true` gesetzt.
  - Die Prüfung über `mountinfo` nach dem Start (Fake) erkennt ein abweichendes Gerät und löst einen Rollback aus.
- **Aufräumen der Sicherungen:**
  - Nur Einträge aus der Liste werden entfernt. Ein Container, der nur dem Namensmuster entspricht, bleibt.
  - Ein offener Journal-Eintrag blockiert das Aufräumen.
  - Eine laufende Sicherung bleibt (`kept_running`). Fehlt der neue Container, ergibt das `kept_orphan`. Ein Namens- oder ID-Wechsel ergibt `kept_mismatch`. `404` ergibt `already_gone`.
  - `keepUntil` wird mit einer Fake-Uhr geprüft.
  - Ein Absturz zwischen Listeneintrag und `DELETE` führt beim nächsten Lauf zum Entfernen.
  - `v=true` wird nie gesendet. Das Audit erhält immer den Benutzer `system`.
- **Identität (B1)** mit eingespeisten mountinfo-Fixtures für Host und Helper:
  - `/` per Bind unter `/mnt/host` eingehängt: `/mnt/host/etc` wird abgelehnt.
  - Btrfs mit `@` als Root-Subvolume: `/mnt/pool/@/etc` wird abgelehnt.
  - `/mnt/run` von `/run` eingehängt: wird abgelehnt.
  - Untermount `proc` unter `/srv/data/p`: wird abgelehnt.
  - `/` als Quelle wird abgelehnt, `/srv/x` wird angenommen.
  - Für alle neuen Denylist-Einträge aus B3 gibt es je einen Fall.
  - Ein Socket, eine FIFO oder ein Gerät als Quelle wird abgelehnt.
  - Weicht die Gegenprobe über `STATX_MNT_ID` ab, folgt `bind_identity_mismatch`.
- **Vertrauenswürdiger Pfad (B2)** auf einem temporären Baum. Die Tests für Besitzer laufen nur in einem Wegwerf-Container als root:
  - Ein Elternverzeichnis gehört einem anderen Benutzer: abgelehnt.
  - Ein Elternverzeichnis ist für die Gruppe beschreibbar: abgelehnt.
  - Ein Elternverzeichnis hat eine ACL mit Schreibrecht: abgelehnt.
  - Elternverzeichnis `1777` mit root- oder admin-eigener nächster Komponente: angenommen. Gehört die nächste Komponente einem Fremden: abgelehnt. `0777` ohne Sticky-Bit: abgelehnt.
  - `dockerd`-PID über `SO_PEERCRED` und als Ersatz `/run/docker.pid`. Eine abweichende `dockerd`-mountinfo ergibt `edit_unsupported` (C2).
  - PID-Wiederverwendung: Ändern sich `State.Pid` oder `StartedAt` nach dem Lesen von mountinfo, wird die Prüfung nicht als bestanden gewertet.
  - `-reserved-ports`: Parse-Fehler schalten das Edit-Modul ab. Reservierte Ports haben Vorrang vor den Ports des alten Containers (C1).
  - Ein Symlink-Tausch zwischen Vorschau und `create` wird durch die erneute Prüfung erkannt.
  - Die Prüfung über mountinfo nach dem Start erkennt ein vertauschtes Gerät oder eine vertauschte Wurzel und löst einen Rollback aus.
- **Job-Label (B4):**
  - Absturz zwischen `create` und Journal-Eintrag: Recovery findet den Container über das Label und entfernt ihn.
  - Ein fremder Container mit dem Originalnamen, aber ohne Label oder mit fremder `jobId`, wird **nicht** entfernt.
  - Mehrere Treffer ergeben `rollback_failed`.
  - Die Normalisierung entfernt `io.dockpit.edit.job`.
- **M1–M6:**
  - Reservierte Präfixe `com.docker.*` und privilegiert wirkende Labels mit und ohne `allowLabelPrefixes`; unveränderte Bestandslabels sind erlaubt.
  - Belegte Ports aus `/proc/net`-Fixtures, 22 und Ports von `dockpitd` sind reserviert, eigene Ports des alten Containers sind ausgenommen.
  - Audit-Werte nach M3 vorhanden, `command` und `env` fehlen.
  - Imagewechsel hinter demselben Tag, neu angelegtes Netzwerk mit gleichem Namen und geändertes Volume führen jeweils zu `409`.
  - Nonce nach `elevate/drop` ungültig, Nonce mit fremdem Token ungültig.
  - Lifecycle mit Namen oder Kurz-ID ergibt `404`.
  - Vorschau: Begrenzung der Gleichzeitigkeit und Rate-Limit.
- **Policy-Datei:** Symlink, falscher Besitzer, für Gruppe beschreibbar, unbekanntes Feld oder Wert außerhalb des Bereichs schalten das Edit-Modul ab. Geräte mit falscher `major:minor` oder als Symlink werden abgelehnt.
- **Bind-Pfade** auf einem temporären Dateibaum mit Wurzeln, die per Testparameter übergeben werden:
  - `/srv/../etc`, `/srvx`, Symlink in einer Komponente, übergeordneter Pfad einer Denylist-Wurzel (`/var`), verlegtes `DockerRootDir`
  - `docker.sock` als Dateiname, nicht existierende Quelle, Volume mit `o=bind,device=/etc`
- **Normalisierung:**
  - Image-Env und Image-Labels werden herausgefiltert.
  - Entrypoint-Überschreibung sendet `Cmd`.
  - Ein Imagewechsel übernimmt keine alten Image-Env-Werte.
  - Anonyme Volumes werden erkannt und erneut eingehängt.
  - `Binds` werden in `Mounts` übersetzt.
  - Ein unbekanntes Inspect-Feld ungleich dem Standard ergibt `unsupported_field`.
- **Golden-Tests:** Create-Body für typische Container wie Jellyfin, Nginx und Postgres. Die Fixtures stammen aus echten `inspect`-Ausgaben von API 1.44 und sind anonymisiert.
- **Diff:** Feldpfade und `sensitive`-Kennzeichnung. Prüfen, dass Env-Werte nicht im Audit-String landen. Der Test sucht dazu im Audit-Puffer nach den Werten.
- **Nonce:** Ablauf nach 2 Minuten, nur einmal verwendbar, an Benutzer, Container und Plan gebunden, Begrenzung je Benutzer und insgesamt, falscher `confirmName`.
- **Executor mit Fehlerinjektion** in der Fake-Engine bei jedem Schritt (1–7):
  - erwarteter Endzustand `applied`, `rolled_back` oder `rollback_failed`
  - der alte Container trägt am Ende den Originalnamen und die ursprüngliche Restart-Policy
  - `v=true` wird nie gesendet
  - der neue Container wird nur mit `force` entfernt
- **Absturz:** Executor nach jedem Journal-Schreiben abbrechen, Recovery mit neuer Instanz starten und Endzustand prüfen. Dazu kommt Recovery bei nicht erreichbarem Docker.
- **Sperren:** Ein paralleles `apply` ergibt `busy`. Start und Stopp auf einer gesperrten ID ergeben `409`. Alle Tests laufen mit `-race`.
- **HTTP-Ebene** (`helperapi`): ohne oder mit falschem Token `403` und Audit `denied`, falsche Peer-UID, Body-Limit, `{id}` keine 64-stellige Hex-ID.

### Fuzz-Ziele (`go test -fuzz`)

- `FuzzValidateSpec`: beliebige Bytes über JSON-Decode und Validierung. Die Prüfung darf keine Panik auslösen. Ein angenommener Spec muss die Policy erneut bestehen. Das ist die Idempotenz von `Validate(Build(spec))`.
- `FuzzImageRef`: Regex gegen eine Referenzimplementierung mit fester Testliste aus `distribution/reference`.
- `FuzzBindPath`: Kein angenommener Pfad darf nach `Clean` unter einer Denylist-Wurzel liegen oder ihr übergeordnet sein.
- `FuzzMountinfo`: beliebige Zeilen ohne Panik, mit Escapes. Parsen und Ausgeben ergibt wieder dieselben Felder. Die Größengrenzen greifen.
- `FuzzProcNet`: `/proc/net/tcp`-Zeilen ohne Panik.
- `FuzzNormalizeInspect`: beliebiges Inspect-JSON ≤ 64 KiB ohne Panik. `editable=true` nur dann, wenn kein Feld außerhalb der Allowlist gesetzt ist.

### Integration (nicht auf dem Entwicklerrechner)

- Wegwerf-VMs mit Debian 13 (`docker.io` 26.1) und Docker CE 29.x unter Debian 12.
- Szenarien:
  - Jellyfin-ähnlicher Container mit Bind unter `/srv`, anonymem Volume und Healthcheck: Ändern von Image-Tag, Port und Env
  - absichtlich defektes Image (Exit 1) führt zu einem Rollback
  - Neustart des Helpers mit `kill -9` in jedem Schritt
  - Neustart des Docker-Daemons während `old_stopped` mit `RestartPolicy=always`
  - Debian 12 `docker.io` 20.10 meldet `edit_unsupported`

## 11. Entscheidungen des Benutzers (2026-11-27)

1. **Bind-Wurzeln:** `/srv`, `/mnt` und `/media` sind Standard. `/home` kommt dazu, mit der Unit-Änderung aus Abschnitt 8 und den Regeln aus 5.2.1. Status: **freigegeben mit Auflagen (Elena, 2026-11-27)**.
2. **Host-Netz, `/dev/dri`, `NET_ADMIN`:** ab Werk aus. Es gibt nur eine Beispieldatei unter `/usr/share/doc/dockpit/examples/container-policy.json`, siehe 5.
3. **Images:** Schritt 1 verwendet nur lokal vorhandene Images (`image_missing`). Der Image-Pull wird eine eigene Operation (`docker.image.pull`) zusammen mit dem Update-Check und bekommt eine eigene Spezifikation.
4. **Sicherungen:** `keepBackup` ist standardmäßig aus. Sicherungen werden automatisch aufgeräumt, und zwar nur, wenn sie in der Sicherungsliste stehen, nie bei einem offenen Journal-Eintrag und immer mit Audit. Siehe 6.4.
5. **Sysctls und GPU:** `Sysctls`, `DeviceRequests` und andere Laufzeitumgebungen bleiben in Schritt 1 hart verboten.
6. **Debian 12 mit `docker.io` 20.10:** Bearbeitung nicht verfügbar (`edit_unsupported`). Ein Hinweis in `INSTALL.md` ist vorgesehen.

## 12. Offene Punkte

- Testfixtures (G15): Die synthetischen Inspect-, Image-, Netzwerk- und Volume-Fixtures aus Phase 1 werden durch anonymisierte echte Ausgaben von API 1.44 ersetzt. Sie stammen von der Debian-13-VM (`docker.io` 26.1) und von Docker CE 29.x und umfassen Jellyfin mit `/dev/dri` und `rwm`, Nginx, Postgres, einen Container mit macvlan und einen mit `--network host`. Anonymisiert werden Env-Werte, Hostnamen und IPs.
- VM-Prüfung auf Debian 12 und 13 (Abschnitt 8):
  - `/home` mit Untermounts im Helper sichtbar, `/root` leer
  - `/proc/1/mountinfo`, `/proc/<dockerd-pid>/mountinfo` und die mountinfo des Containers ohne `CAP_SYS_PTRACE` lesbar (die Dateien haben die Rechte `0444`). Ist das blockiert, zuerst `hidepid=` und `ProtectProc=` prüfen. `CAP_SYS_PTRACE` ist von Elena abgelehnt, es gilt fail closed.
  - `dockerd`-PID über `SO_PEERCRED` mit und ohne `docker.socket`-Aktivierung
  - `systemd-analyze security` vorher und nachher
- Lukas:
  - `API.md`: Lifecycle-Aufrufe zwischen Helper und `dockpitd` nur noch mit voller ID, neue Edit-Routen
  - `INSTALL.md`: Debian 12 mit `docker.io`, Regeln zum vertrauenswürdigen Pfad mit Beispiel (`chmod 1777`/`0755`), Beispiel-Policy, `DOCKPIT_HELPER_ARGS` und `-reserved-ports` bei geändertem `-listen` anpassen
- Elena: Abnahme der Implementierung gegen diese Spezifikation, insbesondere B1–B4 und Abschnitt 9.
- Max/Elena (INFO-1 aus dem Review `GET /networks`, 2026-11-28): Soll `docker_gwbridge` (Swarm-Gateway-Bridge, Treiber `bridge`, Scope `local`) wie `bridge`/`host`/`none`/`default` als vordefiniertes Netzwerk gelten (`network_unsupported`, `editable: false`)? Heute ist es zulässig. Spec-Entscheidung, noch nicht umgesetzt.

## 13. Abgleich mit der Implementierung Phase 1 (Gregor, 2026-11-27)

| ID | Lücke | Festlegung | Status |
|---|---|---|---|
| G1 | Feld `devices` fehlte, Recht `m` | Feld in Abschnitt 4. Erlaubt sind `r`, `w` und `rw`. Kein `m`. Bestand mit `rwm` bleibt bearbeitbar, `rwm` wird zu `rw`, und die Vorschau zeigt die Änderung (5.1) | freigegeben, Elena 2026-11-27 |
| G2 | `/dev/dri` ist ein Verzeichnis | Expansion zu einzelnen Zeichengeräten `card*` und `renderD*` mit `226:*`. Das Verzeichnis wird nie gesendet (5.1) | freigegeben, Elena 2026-11-27 |
| G3 | `OomScoreAdj`, `IpcMode`, `NoCopy`, `LogConfig` ohne Felder | Felder `oomScoreAdj`, `ipcMode` und `mounts[].noCopy` ergänzt. `logging` gab es schon in Abschnitt 4 und gilt auch für `LogConfig` | festgelegt |
| G4 | `network.mode=host` | in Abschnitt 4 aufgenommen. Nur mit `allowHostNetwork`, schließt Ports, Hostname, Netzwerke und MAC aus | festgelegt (Policy bereits freigegeben) |
| G5 | MAC-Übernahme | Regeln (a)–(c) in Abschnitt 4. Bei macvlan und ipvlan wird die MAC immer übernommen, bei bridge nur über das Spiegelfeld. Die Vorschau zeigt jeweils einen Hinweis | festgelegt |
| G6 | `/home` in der Denylist | `/home` und alles, was es enthält, ist verboten. Tiefere Pfade nur über den wörtlichen Pfad `/home/<name>/…` mit 5.2.1. Andere Wege zu denselben Daten sind verboten (5.2 Regel 6) | freigegeben, Elena 2026-11-27 |
| G7 | Pseudo-Dateisysteme | Abgelehnt nach `fstype`, als Quelle und als Untermount, ergänzt um `overlay`, `rpc_pipefs`, `nfsd` und `ramfs` (5.2 Regel 6a) | freigegeben, Elena 2026-11-27 |
| G8 | Besitzer der Vorgängerverzeichnisse außerhalb von `/home` | `root`. Der Admin zählt nur für die nächste Komponente nach C3 | festgelegt (präzisiert C3) |
| G9 | Wurzel verwerfen oder fail closed | Syntax, Bereich und `/` als Wurzel → Edit-Modul aus. Nicht vertrauenswürdige oder fehlende Wurzel → nur diese verwerfen, immer mit Log-Eintrag (5) | freigegeben, Elena 2026-11-27 |
| G10 | Prüfreihenfolge | erst lexikalisch, dann Zugriff auf das Dateisystem (5.2) | festgelegt |
| G11 | `-reserved-ports` leer | **Leer oder fehlend → Edit-Modul aus** (fail closed). Das Paket liefert den Wert immer mit. Gregors Variante „nur 22/tcp“ ist abgelehnt | entschieden, Elena 2026-11-27 |
| G12 | `MaskedPaths`/`ReadonlyPaths` als Obermenge | **abweichend von Gregor:** nicht bearbeitbar. Nur genau der Standard ist erlaubt, weil ein neu erzeugter Container die strengere Maskierung sonst unbemerkt verlöre (5.1) | freigegeben, Elena 2026-11-27 |
| G13 | ACL über `/proc/self/fd/N` | zulässig nach `fstat`-Abgleich von `dev`/`ino`. Ein Test legt `O_PATH=0x200000` für amd64 und arm64 fest. `fgetxattr` bleibt bevorzugt (5.2 Regel 3) | freigegeben, Elena 2026-11-27 |
| G14 | doppelte JSON-Schlüssel, ungültiges UTF-8 | ausdrücklich `400`, auch bei doppelten Schlüsseln, die sich nur in Groß- und Kleinschreibung unterscheiden (Abschnitt 4) | entschieden, Elena 2026-11-27 |
| G15 | synthetische Fixtures | durch echte anonymisierte Ausgaben von API 1.44 von der VM ersetzen (Abschnitt 12) | offen. Vor Phase 2 Pflicht, Elena 2026-11-27 |
| R1 | Denylist und Symlinks (Code-Review) | Denylist-Pfade zusätzlich per `EvalSymlinks` auflösen, Identität aufnehmen. Fehler ungleich `ENOENT` → Edit-Modul aus (5.2) | entschieden, Elena 2026-11-27 |
| R2 | `DockerRootDir` leer oder nicht bereinigt | `edit_unsupported` (5.2 Regel 6) | entschieden, Elena 2026-11-27 |
| R3 | Label-Präfixe | Vergleich ohne Rücksicht auf Groß- und Kleinschreibung (Abschnitt 4) | entschieden, Elena 2026-11-27 |
| R4 | SCTP-Host-Ports | werden nicht gegen Host-Dienste geprüft. Dokumentiert, Hinweis in der Vorschau (Abschnitt 4) | entschieden, Elena 2026-11-27 |
| R5 | Prüfung des Bestands in `inspect` | Pflicht für Phase 2 (Abschnitt 9, Punkt 10) | entschieden, Elena 2026-11-27 |

### 13.1 Abgleich Phase 2b (Gregor, Commit `9e5f398`, Entscheidungen Elena 2026-11-27)

Phase 2b setzt `apply` als Job, das Journal, Recovery, Rollback, die Sperre `edit_in_progress`, das Aufräumen der Sicherungen und `status` im Helper um. Die öffentlichen Routen in `dockpitd` folgen in Phase 3.

| Nr. | Abweichung von Gregor | Entscheidung Elena | Angepasst in |
|---|---|---|---|
| 1 | Das Journal enthält keinen `grantHash` | akzeptiert. Recovery läuft als `system` und braucht keine Freigabe | 6.3 |
| 2 | Die Sperrliste enthält nur volle IDs, keine Container- oder Sicherungsnamen | akzeptiert **mit Auflage**: Jede künftige ändernde Container-Operation akzeptiert nur volle IDs und prüft `Locked()` | 6.1 |
| 3 | Ein offenes Journal ergibt für `apply` `409 busy`. Nach `rollback_failed` kommt der nächste automatische Versuch nach 6 Stunden oder beim Helper-Neustart | akzeptiert **nur zusammen** mit `check_old` als erstem Rollback-Schritt (M-1) und `force=false` beim Wiederholen (S-1) | 6.2, 6.3 |
| 4 | Ergebnisse `kept_*` des Aufräumlaufs werden je Eintrag höchstens einmal am Tag auditiert | akzeptiert | 6.4 |
| 5 | Ist die Sicherungsliste nicht schreibbar, lautet das Ergebnis `applied` mit dem Hinweis `backup_not_listed` und einer eigenen Meldung | akzeptiert | 6.2, 6.4 |
| 6 | Eine unlesbare oder fremde Datei im Journalverzeichnis blockiert alle Bearbeitungen (`busy`) | akzeptiert, Admin-Doku ist Pflicht (S-5, `INSTALL.md`) | 6.3 |
| 7 | `status` auditiert nur `denied` | akzeptiert | 3, 7 |

Weitere Festlegungen aus dem Review:

- **S-2 Laufzustand live:** Schritt 2 liest aus Docker, ob der alte Container läuft, und verlässt sich nicht auf den Stand aus `preview` (6.2).
- **M-1 `check_old`:** Der Rollback beginnt mit der Prüfung, ob der alte Container noch existiert. Fehlt er, wird nichts entfernt, und das Ergebnis lautet `rollback_failed` (6.2).
- **Zeitbudget beim Aufräumen:** 5 Minuten je Lauf, höchstens 1024 Einträge in der Sicherungsliste, Warnung ab 80 % Füllstand, Entfernen nur mit `force=false` (6.4).
- **Freigabe vor Nonce (F-2b):** `elevations.use` läuft vor `Nonces.Take`. Alle Prüfungen aus 6.1 werden wiederholt, dazu kommt der Vergleich des Plan-Digests mit `preview` (`409 conflict`).
- **Zustandsverzeichnis:** Flag `-state-dir`, Standard `/var/lib/dockpit-helper`. Ist es unbrauchbar, meldet `inspect` `edit_unsupported`. Ohne `StateDirectory=dockpit-helper` und `StateDirectoryMode=0700` in der Unit bleibt `apply` deshalb aus. Die Unit-Änderung kommt mit dem Packaging-PR (Abschnitt 8).
- **Audit:** `apply_start`, `apply_end` (bei `rollback_failed` mit dem Hinweis `rollback_step:<schritt>`), `recover`, `backup_cleanup` (Benutzer `system` und `TriggerUser`), `locked` bei gesperrten Lifecycle-Aufrufen.

Offene Nachbesserungen (keine Freigabeblocker, ROADMAP):

- **N-1:** Der Aufräumlauf zählt einen durch das Budget-Ende abgebrochenen Kontext als `failed`. Abhilfe: In `failed()` bei `ctx.Err() != nil` weder zählen noch auditieren.
- **N-2:** Zwischen `check_old` und `remove_new` bleibt ein kurzes Restfenster. Das Restrisiko ist akzeptiert.
