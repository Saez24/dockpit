# Spezifikation: Einzelcontainer anlegen und duplizieren (Meilenstein 0.5, Phase A)

Status: **freigegeben mit Auflagen (Elena, 2026-11-28), Auflagen M-1–M-4, S-1–S-4, K-1, K-2 eingearbeitet.** Verfasst von Lars, Umsetzung durch Gregor. Benutzer- und Teamlead-Entscheidungen stehen in Abschnitt 11 und 12.

Diese Spezifikation beschreibt zwei neue Helper-Operationen, mit denen `dockpitd` einen **neuen** Einzelcontainer ohne Compose-Bezug anlegt. Sie nutzt dieselben Bausteine, dieselbe Policy und denselben Job-Mechanismus wie [Einzelcontainer bearbeiten](container-edit.md). Hier steht **nur das Delta**. Was nicht ausdrücklich abweicht, gilt unverändert aus `container-edit.md` (im Folgenden „Edit-Spec“).

Bezug: Edit-Spec §1–§9, `docs/ROADMAP.md` „0.5 – Docker vertiefen“, `linux-standards` §1, §7, §9, `security-standards` §14.

---

## 1. Zweck und Umfang

**Im Umfang (Phase A):**

- Einen Einzelcontainer aus einem `EditSpec` (Edit-Spec §4) anlegen, optional sofort starten (Standard: ja) und prüfen.
- „Duplizieren“ eines bestehenden Containers als reine Funktion von Frontend und Mapper: `inspect` liefert den `EditSpec` der Vorlage, das Formular bereitet daraus einen Create-Entwurf auf (Abschnitt 7). Es gibt **keine** eigene Helper-Operation dafür.
- Vorschau mit Nonce, Bestätigung durch Eintippen des Namens, Audit in Helper und `dockpitd`.

**Nicht im Umfang:**

- Image-Pull. Das Image muss lokal vorhanden sein, sonst `image_missing`. Der Pull folgt in Phase B als eigene Operation (Edit-Spec §11).
- Compose-Stacks, Container entfernen, Container-Icon.
- Lockerungen der Policy. Create bekommt **keine** Freigabe, die Bearbeiten nicht hat.
- Eine Quote für die Anzahl angelegter Container (Abschnitt 10, O4).

## 2. Grundsätze (Delta zu Edit-Spec §1)

1. Die Prüfung erfolgt im Helper, Schema und Create-Body wie Edit-Spec §1 Punkte 1–3.
2. **Baseline statt Bestandscontainer.** `checkSpec` prüft gegen eine *Baseline*. Bei `create` ist sie leer: kein Diff, `OldLabels=nil`, keine eigene Container-ID, `DockerRootDir` aus `GET /info`. Die Baseline baut ausschließlich der Helper. Kein Feld der Anfrage fließt in die Baseline ein.
3. **Policy-Verbote hängen nie von der Baseline ab** (Abschnitt 4.2). Eine leere Baseline ist immer die strengste.
4. **Zweistufig mit Bestätigung:** `create.preview` → Nonce → `create.apply` mit Namenseingabe. `apply` überträgt keine Konfiguration.
5. **Wiederherstellbar:** Es gibt keinen Altzustand. Scheitert der Job, entfernt der Helper nur den Container, den genau dieser Job angelegt hat (Abschnitt 5).

## 3. Docker Engine API (Delta zu Edit-Spec §2)

Version, Präfix `/v1.44/`, Vorabprüfung und Distributionshinweise gelten unverändert. `edit_unsupported` gilt auch für das Anlegen (Debian 12 `docker.io` 20.10 wird nicht unterstützt, Oberfläche deaktiviert „Anlegen“ und „Duplizieren“ mit demselben Hinweis).

Verwendete Endpunkte (abschließend, alle mit `/v1.44`):

| Zweck | Methode und Pfad |
|---|---|
| Versionsprüfung, Datenverzeichnis, Rootless | `GET /version`, `GET /info` |
| Namensbelegung, Ports, Suche über das Job-Label | `GET /containers/json?all=true`, `…&filters={"label":["io.dockpit.edit.job=<jobId>"]}` |
| Image prüfen | `GET /images/{ref}/json` |
| Netzwerk, Volume prüfen | `GET /networks/{name}`, `GET /volumes/{name}` |
| Anlegen | `POST /containers/create?name={name}` |
| Starten | `POST /containers/{new}/start` |
| Prüfen | `GET /containers/{new}/json` |
| Entfernen (nur Rollback) | `DELETE /containers/{new}?v=false&force=true`, bei Wiederholung `force=false` |

**Nicht** verwendet: `update`, `stop`, `rename`, `?size=true`. `v=true` wird nie gesendet.

## 4. Operationskatalog (Helper-Socket)

Peer-Prüfung, Bearer-Token, `elevations.use` und `ElevateAuthorize` wie Edit-Spec §3.

| Operation | Helper-Route | Wirkung | Erhöhung | Audit |
|---|---|---|---|---|
| `docker.container.create.preview` | `POST /v1/docker/containers/create/preview` | prüft den Spec gegen die leere Baseline, liefert Einstellungen, Auswirkungen, Aufrufliste und Nonce | ja | `helper_docker_create_preview` |
| `docker.container.create.apply` | `POST /v1/docker/containers/create/apply` | startet das Anlegen als Job | ja | `helper_docker_create_apply` (Start und Ende) |
| Status | `GET /v1/docker/edit-jobs/{jobId}` (bestehend) | Jobstatus, zusätzlich Feld `kind` | ja, nur derselbe Benutzer | nur `denied` |

Routen-Hinweis: `create` ist ein fester Pfadteil. Er kollidiert nicht mit `{id}`-Routen, weil Helper-Routen nur volle IDs `^[a-f0-9]{64}$` annehmen und die Muster sich in der Segmentzahl bzw. im letzten Segment unterscheiden.

Größenlimits, Nonce-Grenzen (4 je Benutzer, 32 gesamt, 2 min), Vorschau-Gate (1 je Benutzer, 2 helperweit, 6/min) und die helperweite Job-Sperre (`TryLock`, 1 Job) gelten wie Edit-Spec §3 und werden **mit Bearbeiten geteilt**: Ein Anlege-Job und eine Ersetzung laufen nie parallel. `Cache-Control: no-store` und „Bodies nie protokollieren“ gelten ebenso.

### 4.1 `create.preview`

Request (≤ 256 KiB, strikt dekodiert wie `DecodePreview`; unbekannte Felder wie `revision`, `containerId`, `keepBackup` oder `duplicateOf` ergeben `400`):

```json
{ "spec": { "...": "EditSpec, Edit-Spec §4" }, "start": true, "waitSeconds": 30 }
```

- `start`: Standard `true`. Fehlt das Feld, gilt `true`.
- `waitSeconds`: 10–120, wie Edit-Spec §3.2. Wird auch bei `start=false` validiert.

**Prüfungen in dieser Reihenfolge** (erste fehlschlagende Stufe bestimmt die Antwort; innerhalb einer Stufe werden alle Befunde gesammelt):

| # | Prüfung | Fehler |
|---|---|---|
| 0 | Erhöhung (`elevated`), dann `Content-Type: application/json`, dann strikte Dekodierung | `403` mit Audit `denied` · `415` · `400 invalid_input` |
| 1 | Vorschau-Gate und Rate-Limit | `429 rate_limited`, `Retry-After: 2` |
| 2 | `waitSeconds` im Bereich | `422 invalid_input`, Befund `invalid_value` an `waitSeconds` |
| 3 | `supported()`: API-Version, Rootless, `DockerRootDir` gültig (Edit-Spec §5.2 Regel 6); Zustandsverzeichnis brauchbar (`stateBroken`) | `422 edit_unsupported` |
| 4 | Baseline bauen: `{Kind: create, ContainerID: "", Spec: nil, OldLabels: nil, DockerRootDir: info.DockerRootDir}` | – |
| 5 | `Validate(spec, {Policy: s.Policy, OldLabels: nil, NumCPU})` – alle Feldregeln und §5.1-Regeln; reservierte und privilegierte Labels greifen **voll** | `422 invalid_input` mit Befunden (`label_reserved`, `label_privileged`, `cap_forbidden`, `cap_not_allowed`, `network_host_not_allowed`, `device_not_allowed`, …) |
| 6 | **Reservierter Name:** `spec.name` enthält `-dockpit-bak-` an beliebiger Stelle, ohne Rücksicht auf Groß- und Kleinschreibung (K-1). Umgesetzt im Feld-Validator, Befund entsteht also schon in Stufe 5 (gilt damit auch für `inspect` und Bearbeiten) | `422 invalid_input`, Befund `name_reserved` an `name` |
| 7 | Einstellungsliste: `Diff(&EditSpec{}, spec)`. **Kein** `no_changes` | – |
| 8 | `ContainerList(all=true)`: Name exakt `"/"+name` bei irgendeinem Container, auch gestoppt, auch Sicherungen | `422 invalid_input`, Befund `name_in_use` an `name` |
| 9 | Image lokal vorhanden, Image-ID gültig | `422 image_missing` · `422 edit_unsupported` |
| 10 | Frisches `bindEnv` (mountinfo neu), `CheckMounts` inkl. Volumes, `ExpandDevices`, `checkNetworks(known=nil)` | `422 policy_violation` mit Befunden |
| 11 | `occupancy("", all)` + `CheckPorts`: **keine** Ausnahme für eigene Ports, reservierte Ports immer | `409 port_in_use` |
| 12 | `Build(spec, jobId, netIDs)` mit Label `io.dockpit.edit.job=<jobId>`, maskierter Body | `422 invalid_input` |
| 13 | Plan, `planDigest`, `Nonces.Issue` | `429 too_many_confirmations` |

Antwort `200` (gleiche Form wie Edit-Spec §3.2, damit das Frontend die Vorschau-Komponente wiederverwendet):

```json
{
  "confirmNonce": "<22 Zeichen>", "expiresAt": "…", "confirmName": "jellyfin-2",
  "changes": [ { "path": "image", "old": "", "new": "jellyfin/jellyfin:10.10", "sensitive": false } ],
  "adjustments": [],
  "impact": { "willStart": true, "namedVolumesCreated": ["jf2-config"], "imageVolumesCreated": ["/cache"] },
  "warnings": ["writable_bind_setuid", "shared_named_volume"],
  "calls": [
    "POST /v1.44/containers/create?name=jellyfin-2",
    "POST /v1.44/containers/<new>/start",
    "GET  /v1.44/containers/<new>/json  (bis zu 30 s)"
  ],
  "createBody": { "...": "Docker-Body, env- und label-Werte durch \"***\" ersetzt" }
}
```

- `changes`: jedes gesetzte Feld mit `old: ""`. `sensitive` nach derselben Regel wie Edit-Spec §3.2 (M3).
- `impact` entfällt bei create: `downtime`, `writableLayer*`, `anonymousVolumes*`, `backupName`.
- `impact.imageVolumesCreated`: Ziele aus `Config.Volumes` des Images ohne passenden Mount. Docker legt dafür anonyme Volumes an, die bei einem Rollback verwaist zurückbleiben (Abschnitt 5.3).
- Neue Warnung `shared_named_volume`: ein benanntes Volume oder eine Bind-Quelle wird bereits von einem anderen Container genutzt (Hinweis, kein Fehler; typischer Fall beim Duplizieren, Gefahr bei Datenbanken).
- Neue Warnung `binds_unverified_until_start`: `start=false` und mindestens ein Bind-Mount (auch Volume mit `o=bind`). Die Prüfung nach dem Start (Edit-Spec §5.2) entfällt; ein späterer Start über den Proxy prüft nicht erneut (Restrisiko, Abschnitt 9).
- **Nonce-Bindung:** Benutzer, SHA-256 des Erhöhungs-Tokens, `Kind=create`, Ziel-Name, Revision (4.3), Plan-Digest, `start`, `waitSeconds`. `elevate/drop` macht sie ungültig.

### 4.2 Baseline und Policy-Unabhängigkeit (verbindlich)

`checkSpec(ctx, user, b baseline, spec)` ersetzt die bisherige Signatur mit `id` und `cur`. Die Baseline enthält genau: `Kind`, `ContainerID`, `Spec` (alt, nil bei create), `OldLabels`, `DockerRootDir` (Umsetzung `backend/internal/dockeredit/baseline.go`). `KnownNetworkIDs` gehört **nicht** zur Baseline (umgesetzt, Elena SOLL 2): Der Netzwerkabgleich lief schon vorher mit `known=nil` und braucht kein Baseline-Feld. Bearbeiten baut sie aus `load()`, Anlegen aus `supported()`.

**Aufbau (M-3, verbindlich):**

1. **Verbotsprüfungen** sind eigene Funktionen mit der Signatur ausschließlich `(spec, policy, hostState)`: Caps, `securityOpt`, Geräte, Netzwerkmodus, Binds und Volumes, Denylist, reservierte Ports, Labels (voll, als gäbe es keinen Bestand), Name (Form, reserviert, belegt), Image-Grammatik, Größenlimits. Keine dieser Funktionen erhält Baseline, `ContainerID` oder `OldLabels` als Parameter, auch nicht indirekt über eine Struktur (im Review statisch prüfbar). `Privileged` und alle nicht modellierten Felder gibt es im Schema nicht.
   Die Verbotsprüfungen liefern den internen Typ `finding`: eine `Violation` plus die Fakten, die nur der Filter liest (neuer Label-Wert, Flag „entferntes Label“, Halter von Name bzw. Host-Port mit Laufstatus, Flag „reservierter Port“). Nach außen geht nur `[]Violation`.
2. **Baseline-Ausnahmen** wirken danach **nur subtraktiv** als Filter `exempt(baseline, []finding) []Violation` auf die Befundliste. Er darf genau diese Befunde entfernen und keine anderen:

| Befund | Entfernt nur wenn | Anlegen |
|---|---|---|
| `label_reserved`, `label_privileged` an `labels.<key>` | `OldLabels[key]` existiert und ist byte-gleich dem neuen Wert. **Entfernte** geschützte Labels bleiben Befunde (L-2) | Filter leer |
| `port_in_use` | der Port ist vom Container `ContainerID` selbst veröffentlicht und **nicht** reserviert (M2, C1) | Filter leer |
| `name_in_use` | der einzige Träger des Namens ist `ContainerID` | Filter leer |

   Für `port_in_use` gilt zusätzlich: Kein anderer **laufender** Container veröffentlicht den Port. Für `name_in_use`: Der Baseline-Container ist der **einzige** Halter.
3. **Einzige baseline-abhängige Prüfung:** `removedLabels(OldLabels, labels, policy)` erzeugt für jedes geschützte Label des Bestands, das der neue Spec nicht mehr trägt, einen Befund mit Flag „entfernt“ (L-2). Sie fügt **nur hinzu**, nie entfernen; bei leerer Baseline liefert sie nichts. Der Filter lässt diese Befunde immer stehen.
4. Außerhalb davon hängen von der Baseline nur Diff/`no_changes` ab (bei create Diff gegen leeren Spec, kein `no_changes`).

Folge für Bearbeiten: Die heutigen Ausnahmen in `Validate` (über `OldLabels`), `occupancy(id, …)` und der Namensprüfung wandern in den Filter. Das Verhalten beim Bearbeiten bleibt gleich; Edit-Tests müssen unverändert grün sein.

### 4.3 Revision und Plan-Digest bei create

- `revision` = SHA-256 über die kanonische Serialisierung von `{kind:"create", name, imageId, networkIds (sortiert), nameFree:true}`. Der Client erhält und sendet sie **nicht**; sie dient nur der Nonce-Bindung und dem Vergleich in 4.4.
- `planDigest` wie bisher über den kanonischen Plan (Spec mit expandierten Geräten, Image-ID, Netzwerk-IDs, Volumes, Bind-Identitäten, `start`, `waitSeconds`) plus `Kind`.
- `Plan` erhält das Feld `Kind` (`edit` | `create`) und `Start`. `NonceStore.Take` prüft `Kind` zusätzlich zu Benutzer, Grant und Container-ID (bei create `""`). Eine Edit-Nonce ist an `create.apply` ungültig und umgekehrt.

### 4.4 `create.apply`

Request (≤ 1 KiB): `{ "confirmNonce": "<22>", "confirmName": "jellyfin-2" }`

Prüfschritt synchron, Reihenfolge wie Edit-Spec §6.1 mit diesen Abweichungen:

0. Freigabe vor Nonce (F-2b).
1. Nonce entnehmen (verbraucht, auch bei Fehlschlag), Bindung inkl. `Kind=create` prüfen. `confirmName` byte-genau gleich `plan.Name`. Sonst `403`, Audit `denied`.
2. Job-Sperre (`409 busy`), offene oder fremde Journal-Einträge (`409 busy`).
3. Statt Revision des Altcontainers: `ContainerList` erneut – Name frei, sonst `409 conflict` mit Befund `name_in_use`.
4. Abhängigkeiten nach Identität (Image-ID, Netzwerk-IDs, Volumes) wie Edit-Spec §6.1 Punkt 4 → `409 conflict`.
5. Policy erneut (Binds, Geräte, Ports, Host-Policy) auf den gespeicherten Plan, 5a. Plan-Digest neu berechnen und vergleichen → `409 conflict`.
6. Journal `prepared` (Abschnitt 5) schreiben, dann `202 {"jobId":"…"}`.

## 5. Job, Journal und Recovery (Delta zu Edit-Spec §6)

### 5.1 Schritte

„Absicht zuerst“ und „Wahrheit aus Docker“ (B4) gelten unverändert.

| # | Zustand danach | Intent | Aufruf | Timeout |
|---|---|---|---|---|
| 1 | `new_created` | `create_new` | Bind-Prüfung (Edit-Spec §5.2) erneut. **Image-ID erneut abfragen** (`GET /images/{ref}/json`); weicht sie von `plan.ImageID` ab → Ende ohne Anlegen, `rolled_back`, Hinweis `image_changed` (M-4). Dann `create?name=<name>`; `Id` sofort ins Journal, ID in die Sperrmenge. **Danach** `GET /containers/{new}/json`: `.Image` muss `plan.ImageID` sein, sonst Rollback mit Hinweis `image_changed`. Docker `409` beim `create` → Ende ohne Rollback-Bedarf, Hinweis `name_in_use` | 30 s |
| 2 | `new_started` | `start_new` | nur bei `start=true`: Bind-Prüfung erneut, dann `start` | 30 s |
| 3 | `verified` | `verify_new` | bei `start=true` wie Edit-Spec §6.2 Schritt 6 (Laufprüfung, mountinfo aller Binds, Healthcheck). Bei `start=false`: Container existiert, trägt das Job-Label, Status `created`, Bind-Prüfung | `waitSeconds` |
| 4 | `committed` | `commit` | keine Docker-Aufrufe; Journal löschen, Sperre lösen, Audit `create_apply_end` mit `applied` | – |

**Rollback** (Fehler in 1–3, Kontextabbruch): Zustand `rolling_back`, **nur** `remove_new` nach `removeNew` (bestehende Funktion), also entfernt wird ausschließlich:
- der Container mit `Id == newId` aus dem Journal **und** Label `io.dockpit.edit.job=<jobId>`, oder
- ohne `newId` genau **ein** Treffer des Label-Filters. Mehr als ein Treffer → nichts entfernen, `rollback_failed`.
- Kein Treffer → nichts zu tun, Ergebnis `rolled_back`.

Es gibt kein `check_old`, kein Zurückbenennen und kein Wiederherstellen einer Restart-Policy. Erster Versuch `force=true`, Wiederholungen nach `rollback_failed` nur `force=false` (S-1). Ein Container, der nur den Zielnamen trägt, wird **nie** entfernt.

### 5.2 Journal

- Ablage im bestehenden Verzeichnis `edit-journal/`, Datei **`create-<jobId>.json`** (`^create-[A-Za-z0-9_-]{22}\.json$`), `0600`, atomar wie Edit-Spec §6.3. `reJournalFile` wird um dieses Muster erweitert; alles andere bleibt „fremde Datei → alles `409 busy`“.
- **Versionen (M-2):** Bearbeiten schreibt weiterhin **Version 1 ohne `kind`**. Nur create schreibt **Version 2** mit Pflichtfeld `kind="create"`. Version 2 mit `kind="edit"` oder einem anderen Wert ist ungültig.
- **Dateiname und Inhalt müssen zusammenpassen (M-1).** Akzeptiert werden genau zwei Kombinationen:

| Dateiname | Inhalt |
|---|---|
| `<64 hex>.json` | Version 1, kein `kind`, `oldId` gleich dem Namen ohne `.json` |
| `create-<jobId>.json` | Version 2, `kind="create"`, `jobId` gleich der `jobId` aus dem Dateinamen |

  Jede Kreuzkombination (v2 unter Hex-Namen, v1 unter `create-*`, abweichende `oldId`/`jobId`) ist ein ungültiger Eintrag → alle Jobs `409 busy`, bis der Admin ihn prüft.
- **Downgrade:** Ein Helper ohne create-Unterstützung sieht `create-*.json` als fremde Datei → `busy` (fail closed). **Doku-Auftrag `INSTALL.md` (Lukas):** Abhilfe von Hand: `docker ps -a --filter label=io.dockpit.edit.job=<jobId>` ausführen, den Treffer prüfen, bei Bedarf mit `docker rm <id>` entfernen, dann die Datei `/var/lib/dockpit-helper/edit-journal/create-<jobId>.json` löschen und den Helper neu starten.
- Inhalt bei `kind=create`: `version`, `kind`, `jobId`, `user`, `phase`, `intent`, `outcome`, `name` (neu), `start` (neu), `newId`, `imageId`, `networkIds`, `planHash`, `startedAt`. **Leer bzw. Nullwert sein müssen:** `oldId`, `oldName`, `backupName`, `oldWasRunning`, `oldRestartPolicy`, `stopTimeout`, `keepBackup`. `validate()` prüft das je `kind`; `name` erfüllt `reName` und enthält nicht `-dockpit-bak-`.
- Zulässige Phasen bei create: `prepared`, `new_created`, `new_started`, `verified`, `committed`, `rolling_back`. Andere Phasen → ungültiger Eintrag → `busy`.

### 5.3 Recovery nach Helper-Neustart

Zeitpunkte wie Edit-Spec §6.3 (Start, alle 6 h, vor jedem Job, Docker-Retry jede Minute). Je Eintrag mit `kind=create`:

| Journal | Handlung |
|---|---|
| `prepared`, Intent leer | Nichts wurde aufgerufen. Journal löschen, `rolled_back`, Hinweis `nothing_created` |
| `prepared` mit Intent `create_new`, `new_created`, `new_started`, Intent `start_new`/`verify_new` | Rollback nach 5.1 (Label-Suche, falls `newId` fehlt) |
| `verified` oder Intent `commit` | Mit `newId`: Container mit `Id == newId` **und** Label `io.dockpit.edit.job == jobId` → Journal löschen, `applied`. Ohne `newId`: Label-Suche mit **genau einem** Treffer → `applied`. Kein Treffer → `rolled_back`, Hinweis `new_gone`. Alles andere (ID ohne passendes Label, mehrere Treffer) → `rollback_failed`, nichts entfernt (S-4) |
| `committed` | Journal löschen |
| `rolling_back`, `outcome=rollback_failed` | `remove_new` mit `force=false` erneut |

Audit `recover` mit Benutzer `system`, `Kind=create`, ursprünglicher `jobId` und `TriggerUser`. Während ein Eintrag offen ist, bleibt `newId` gesperrt (Start/Stopp/Neustart → `409 edit in progress`), und neue Jobs erhalten `409 busy`.

**Sperre per Label (S-3, gilt für edit und create):** Der Proxy für `start|stop|restart` liest vor dem Docker-Aufruf `Config.Labels` des Ziels. Trägt es `io.dockpit.edit.job=<jobId>` eines **offenen** Journal-Eintrags oder laufenden Jobs, antwortet er `409` (`edit in progress`) mit Audit `locked`, auch wenn die ID (noch) nicht in der Sperrmenge steht, etwa zwischen `create` und dem Journal-Schreiben. **Fail closed (umgesetzt):** Ist das Journal kaputt (ungültiger oder fremder Eintrag), sind **alle** Container mit Label `io.dockpit.edit.job` für `start|stop|restart` gesperrt, weil offene Jobs nicht mehr feststellbar sind. Läuft das Inspect des Ziels in das Timeout von 5 s, gilt der Container ebenfalls als gesperrt. Bekannte Folge: Docker-eigene anonyme Volumes aus Image-`VOLUME` eines entfernten Containers bleiben verwaist (`v=false`).

### 5.4 Status

`GET /v1/docker/edit-jobs/{jobId}` erhält das Feld `kind`. Bei `create`: `containerId: ""`, `name` = Zielname, `newId` sobald bekannt, `outcome` ∈ `applied`, `rolled_back`, `rollback_failed`. `message` aus festem Katalog, neu (Stand Umsetzung):

- „Container wurde angelegt.“, „Container wurde angelegt, aber nicht gestartet.“
- „Name ist inzwischen vergeben.“
- „Image hat sich geändert. Der Container wurde nicht angelegt.“
- Image-, Bind- und Docker-Fehler jeweils in zwei Varianten: vor `create` mit Schluss „… Dockpit hat den Container nicht angelegt.“, nach `create` (Rollback) mit „… Der neue Container wurde entfernt.“
- „Neuer Container läuft nicht stabil und wurde entfernt.“, `msgNotReady`: „Neuer Container ist nicht rechtzeitig bereit.“
- `rollback_failed`: „Entfernen fehlgeschlagen. Prüfe den Container. Der Vorgang bleibt gesperrt.“

 Bei einem Laufzeitfehler enthält der Status zusätzlich `exitCode` (Ganzzahl oder `null`) und `lastState` (`created`, `exited`, `restarting`, `unhealthy`) des entfernten Containers, ohne Docker-Rohtexte (Entscheidung O2).

## 6. Autorisierung, Bestätigung, Audit

### 6.1 `dockpitd`, öffentliche API

| Route | Stufe | Weiterleitung |
|---|---|---|
| `POST /api/docker/containers/create/preview` | Verwaltungszugriff + CSRF + Origin, Body ≤ 256 KiB | `create.preview` |
| `POST /api/docker/containers/create/apply` | Verwaltungszugriff + CSRF + Origin, Body ≤ 1 KiB: `{confirmNonce, confirmName, duplicateOf?}` | `create.apply` (ohne `duplicateOf`) |
| `GET /api/docker/edit-jobs/{jobId}` | Verwaltungszugriff (bestehend) | `status` |

Weiterleitung als neu serialisiertes, typisiertes Objekt; Nonces werden weder gespeichert noch protokolliert (Edit-Spec §7). Neue Frontend-Fehlercodes: `name_in_use` und `name_reserved` als Befunde unter `invalid_input` bzw. `conflict`; sonst der bestehende Katalog. `API.md` (Lukas) erhält einen Abschnitt „Einzelcontainer anlegen“ und das Feld `kind` im Jobstatus.

### 6.2 Audit

Felder wie Edit-Spec §7 mit diesen Abweichungen:

| Feld | Wert bei create |
|---|---|
| Operation | `create_preview`, `create_apply_start`, `create_apply_end`, `recover` (mit `Kind=create`), `denied`-Ereignisse wie bisher |
| `Kind` (neues Feld in `AuditEvent`, `omitempty`) | `create` |
| `containerId` | leer; `newId` ab Schritt 1 |
| `name`, `jobId` | Zielname, Job-ID |
| Image | nur neu: Referenz **und** Image-ID |
| `Paths` | alle gesetzten Pfade |
| `Values` | privilegrelevante, nicht geheime Felder nach M3 mit `""` → neu (Mounts, `capAdd`, `capDrop`, Geräte, Netzwerkmodus/Netzwerke/IPs, Ports, `user`, `securityOpt`, `restartPolicy`, privilegierte Label-**Schlüssel**) |
| Ergebnis | wie Edit-Spec §7; zusätzlich Hinweis `name_in_use`, `nothing_created`, `new_gone` |
| **Nie** | Env-/Label-Werte, `command`, `entrypoint`, `healthcheck.test`, Token, Nonces |

**`duplicateOf` (S-1):** optionales Feld nur im öffentlichen `create/apply`-Request von `dockpitd`. Format `^[a-f0-9]{64}$`, sonst `400 invalid_input`; strikt dekodiert. Im Preview-Request ist es unzulässig (`400`). `dockpitd` auditiert es als `duplicateOfClaimed=<id>` mit `verified:false` und gibt es **nie** an den Helper weiter (der Helper-Request kennt das Feld nicht).

## 7. Duplizieren (nur Frontend und Mapper)

1. Frontend ruft `GET /api/docker/containers/{id}/edit` der Vorlage auf.
2. **Harte Fehler:** Hat die Vorlage `violations` aus der Policy (alle Codes außer `state_*` und `edit_in_progress`, also auch `compose_managed` und `swarm_managed`; Entscheidung O6), bietet die Oberfläche kein Duplizieren an und nennt die Gründe. Das ist Komfort; die Sicherheit liegt in 4.1/4.2, weil der Helper nur den neuen Spec gegen die leere Baseline sieht und eine Vorlage mit Verstößen damit nicht „waschen“ kann.
3. Mapper (Kilian), deterministisch und unit-getestet:
   - `name` leer; Vorschlag `<name>-2` usw., nie mit `-dockpit-bak-`.
   - `network.networks[].ipv4Address`, `ipv6Address`, `macAddress` leeren; `hostname` auf `null`. K-2: `domainname` und ein oberstes `macAddress` leert der Mapper ebenfalls, falls sie im Spec vorkommen. **Abweichung:** `EditSpec` (`backend/internal/dockeredit/spec.go`) hat derzeit keines der beiden Felder (MAC nur je Netzwerk, `Config.MacAddress` wird nach Edit-Spec §2 nicht verwendet); die Regel greift erst, wenn sie modelliert werden.
   - `ports[].hostPort` leeren (zufälliger Port), `hostIp` behalten.
   - Labels mit den Präfixen `com.docker.compose.` und `io.dockpit.` entfernen (Präfixvergleich ohne Rücksicht auf Groß- und Kleinschreibung, wie im Helper). Andere `com.docker.*`-Labels bleiben und werden vom Helper als `label_reserved` abgelehnt; der Mapper zeigt das vorab an.
   - Mounts `type=volume` mit 64-stelliger Hex-Quelle (anonyme Volumes der Vorlage) entfernen; Docker legt für Image-`VOLUME` neue an.
   - Alles andere (Image, Env, Binds, benannte Volumes, Geräte, Caps) bleibt; die Vorschau warnt bei geteilten Volumes und Binds (`shared_named_volume`).
4. Danach normaler Create-Ablauf (4.1, 4.4).

## 8. Helper-Unit und Berechtigungen

Keine Änderung. Keine neuen Capabilities, keine neuen `ReadWritePaths`; das Journal liegt im bestehenden `StateDirectory=dockpit-helper`. `systemd-analyze security`-Wert bleibt unverändert.

## 9. Sicherheitsabwägung und Bedrohungen

| Bedrohung | Gegenmaßnahme |
|---|---|
| Kompromittierter `dockpitd` oder gestohlenes Erhöhungs-Token legt einen Root-Container an (privileged, `/`-Bind, Docker-Socket, `pid=host`) | Identische Policy wie Bearbeiten, harte Verbote nicht freigebbar, nicht modellierte Felder existieren im Schema nicht; Nonce + Namensbestätigung + Audit |
| Lockerung über die Baseline (z. B. vorgetäuschte „unveränderte“ Labels) | Baseline nur im Helper, kein Request-Feld; bei create leer; Ausnahmen nur subtraktiv für drei Befundcodes (4.2, M-3) |
| Manipulierte oder vertauschte Journal-Datei lässt Recovery einen fremden Container entfernen | Dateiname und Inhalt müssen zusammenpassen, sonst `busy` (5.2, M-1/M-2); Entfernen nur mit ID + Label (5.1, S-4) |
| Start eines halbfertigen Containers über den Proxy während des Jobs | Sperre nach ID und nach Job-Label (S-3) |
| Policy-Wäsche über Duplizieren einer verletzenden Vorlage | Helper sieht nur den neuen Spec; Vorlage hat keinen Einfluss |
| Injiziertes `io.dockpit.edit.job=<fremde jobId>`, damit Recovery einen fremden Container entfernt | `label_reserved` (Präfix ohne Groß-/Kleinschreibung); Job-ID 128 bit Zufall; Entfernen nur bei passender `newId` + Label bzw. genau einem Treffer |
| Name eines Sicherungscontainers belegen und so Edit-Rollback stören | `name_reserved` für `-dockpit-bak-` überall im Namen, ohne Rücksicht auf Groß- und Kleinschreibung; gilt auch beim Umbenennen in Bearbeiten (S-2) |
| Namenswettlauf zwischen Vorschau und Anlegen | Prüfung in Vorschau und `apply`, Docker `409` im Job → Ende ohne Rollback; nur ein Job helperweit |
| Image-Tag wird zwischen `apply`-Prüfung und `create` umgebogen | Image-ID-Abgleich in 4.4, erneut unmittelbar vor `create` und `.Image` des neuen Containers danach (M-4, gilt auch für Bearbeiten) |
| Port eines Host-Dienstes oder von `dockpitd` kapern | reservierte Ports, `/proc/net/*`, keine Eigenausnahme |
| Bind-TOCTOU | Prüfung in Vorschau, `apply`, vor `create`, vor `start`, mountinfo nach Start. **Akzeptiertes Restrisiko (Elena, O3):** Bei `start=false` entfällt die Prüfung nach dem Start, ein späterer Start über den Proxy prüft Binds nicht erneut (wie bei gestoppten bearbeiteten Containern). Vorschau-Hinweis `binds_unverified_until_start`, Hinweis in `INSTALL.md`, Abhilfe in Phase B (Abschnitt 12) |
| Ressourcen-Erschöpfung durch Massenanlage | Vorschau-Rate-Limit 6/min, ein Job helperweit, Nonce-Limits; keine Quote (O4) |
| Datenverlust/-korruption durch geteilte Volumes beim Duplizieren | Warnung `shared_named_volume`; Mapper entfernt anonyme Volumes |

Restrisiko: Ein Admin mit Verwaltungszugriff kann im Rahmen der Host-Policy beliebige Container anlegen. Das ist gewollt und durch Audit nachvollziehbar.

## 10. Testfälle

Unit-Tests mit Fake-Engine (ohne Docker, ohne root), tabellengetrieben. Erwartung jeweils Status, Fehlercode, Befundcode/-pfad, **kein** `ContainerCreate`-Aufruf und ein Audit-Ereignis.

**Negativtests Policy (create.preview und create.apply):**

| # | Eingabe | Erwartung |
|---|---|---|
| N1 | `spec.privileged: true` | `400 invalid_input` (unbekanntes Feld) |
| N2 | `capAdd: ["SYS_ADMIN"]` | `422 invalid_input`, `cap_forbidden` an `capAdd[SYS_ADMIN]` |
| N3 | `capAdd: ["NET_ADMIN"]`, Policy ohne Freigabe | `cap_not_allowed`; mit `allowCapAdd:["NET_ADMIN"]` erlaubt |
| N4 | Bind `/etc`, `/var/run/docker.sock`, `/srvx/data`, `/mnt/host/etc` (Bind von `/`) | `422 policy_violation`: `bind_denied` bzw. `bind_not_under_root` bzw. `bind_denied` (Identität) |
| N5 | Gerät `/dev/sda`; `/dev/dri/card0` ohne `allowDevices`; Rechte `rwm` | `device_not_allowed` |
| N6 | `network.mode: "host"` ohne `allowHostNetwork` | `network_host_not_allowed` |
| N7 | `network.mode: "container:<id>"` | `422 invalid_input` an `network.mode` |
| N8 | Name eines bestehenden (auch gestoppten) Containers | `name_in_use`; in `apply` nach Belegung zwischen Vorschau und Apply: `409 conflict` |
| N9 | Docker `409` bei `create` im Job | Outcome `rolled_back`, Hinweis `name_in_use`, kein `DELETE` |
| N10 | Name `foo-dockpit-bak-1a2b3c4d`, `foo-dockpit-bak-x`, `a-dockpit-bak-b`, `a-DockPit-BAK-b` | `name_reserved` |
| N10a | Bearbeiten: Umbenennen auf dieselben Namen wie N10 (S-2) | `422 invalid_input`, `name_reserved` an `name` |
| N10b | `duplicateOf` im öffentlichen Preview-Request; `duplicateOf: "abc"` im Apply-Request (S-1) | `400 invalid_input`; gültiger Wert wird als `duplicateOfClaimed`, `verified:false` auditiert und nicht an den Helper gesendet |
| N11 | Nonce zweimal verwenden; Nonce anderer Benutzer/anderes Token; Nonce nach `elevate/drop`; Edit-Nonce an `create.apply` und Create-Nonce an `edit.apply` | `403`, Audit `denied`, Nonce beim ersten Versuch verbraucht |
| N12 | `confirmName` abweichend (auch nur Groß-/Kleinschreibung) | `403` |
| N13 | Label `io.dockpit.edit.job`, `IO.Dockpit.x`, `com.docker.compose.project` | `label_reserved` |
| N14 | Label `traefik.http.routers.x.rule` ohne `allowLabelPrefixes` | `label_privileged` |
| N15 | Host-Port 22/tcp oder `dockpitd`-Port; Port eines laufenden Containers | `409 port_in_use` |
| N16 | Image nicht lokal | `422 image_missing` |
| N17 | Request mit `revision`, `containerId` oder `keepBackup` | `400 invalid_input` |
| N18 | Docker API < 1.44 bzw. Rootless | `422 edit_unsupported` |

**Baseline-Unabhängigkeit (4.2, M-3):**
- Für jede Policy-Eingabe aus N2–N7, N10, N15 liefert `checkSpec` mit Create-Baseline **und** mit einer Edit-Baseline, deren alter Spec denselben Wert enthält, dieselben Befunde. Einzige erlaubte Unterschiede: die drei Filterfälle.
- Filtertest: `exempt` mit einer Edit-Baseline, die *alles* enthält (gleiche Labels, Ports, Name, Caps, Binds, Geräte), auf eine Befundliste mit **jedem** Code aus `violation.go` angewendet, entfernt nur `label_reserved`/`label_privileged` mit unverändertem Wert, Eigenport und Eigenname. Jeder andere Code bleibt erhalten. Ein reservierter Port bleibt auch als Eigenport ein Befund; ein entferntes geschütztes Label bleibt ein Befund.
- Edit-Baseline mit `OldLabels{"traefik.enable":"true"}` erlaubt das unveränderte Label, mit geändertem Wert nicht; Create-Baseline lehnt es ab.

**Journal-Zuordnung (5.2, M-1/M-2), jeweils Ergebnis `409 busy` für alle Jobs:** v2 `kind=create` unter `<64hex>.json`; v1 unter `create-<jobId>.json`; `create-<A>.json` mit `jobId=B`; `<hex>.json` mit abweichender `oldId`; v2 mit `kind=edit`; v2 ohne `kind`; v1 mit `kind`. Positiv: Bearbeiten schreibt v1 ohne `kind`, create schreibt v2.

**Image (M-4, edit und create):** Tag zeigt vor `create` auf eine andere ID → kein `ContainerCreate`, `rolled_back`/`image_changed`; Fake liefert nach `create` abweichendes `.Image` → neuer Container entfernt, `image_changed`.

**Job und Recovery** (Fake-Engine mit Crash-Punkten `crashAt`):
- Erfolg mit `start=true` und `start=false`; Outcome `applied`, Journal gelöscht, Sperre frei.
- Verify scheitert (Exit-Code, `RestartCount>0`, unhealthy, `bind_identity_mismatch`) → nur neuer Container entfernt, `rolled_back`.
- Crash nach Intent `create_new` vor `newId` → Recovery findet genau einen Label-Treffer und entfernt ihn; bei zwei Treffern `rollback_failed`, nichts entfernt; bei null `rolled_back`.
- Fremder Container mit Zielname ohne Label → wird nie entfernt.
- Container mit `newId`, aber anderem Label → nicht entfernt, `rollback_failed`.
- Crash in `verified` → `applied`; neuer Container fehlt → `rolled_back`/`new_gone`; Container mit `newId`, aber fremdem Label oder ohne `newId` zwei Label-Treffer → `rollback_failed` (S-4).
- Proxy-Start auf einen Container mit dem Label eines offenen Journals, dessen ID nicht in der Sperrmenge steht → `409`, Audit `locked` (S-3).
- `start=false` mit Bind → Warnung `binds_unverified_until_start`; ohne Bind keine Warnung.
- Laufzeitfehler → Status mit `exitCode` und `lastState`.
- `rollback_failed`-Wiederholung nutzt `force=false`.
- Journal v1-Datei (edit) wird weiter gelesen; `create-<jobId>.json` mit gesetztem `oldId` oder unbekannter Phase → `busy`; fremde Datei → `busy`.
- Sperre: `start/stop/restart` auf `newId` während des Jobs → `409`.
- Edit-Job läuft → `create.apply` erhält `409 busy` und umgekehrt.

**Mapper (Frontend, Vitest, Finn/Kilian):** Leeren von Name, IPs, MAC, Host-Ports, Hostname (und `domainname`/oberstem `macAddress`, sobald modelliert); Entfernen von `com.docker.compose.*` (auch abweichende Schreibweise), `io.dockpit.*` und anonymen 64-hex-Volumes; Vorlage mit Policy-Befund → kein Duplizieren.

**Fuzz:** `DecodeCreatePreview`, `ParseJournal` mit `kind=create`.

**Integration (Debian-13-VM, nicht auf dem Entwicklerrechner):** Anlegen mit Bind unter `/srv`, Neustart des Helpers in jedem Schritt (`systemctl kill -s KILL dockpit-helper`), Kontrolle mit `docker ps -a --filter label=io.dockpit.edit.job`.

## 11. Entscheidungen des Benutzers (2026-11-28)

Nur der Helper spricht mit Docker; neue Ops `create.preview`/`create.apply` mit denselben Bausteinen; `checkSpec` auf Baseline umgebaut; `Plan.Kind`; Journal `kind=create` mit Rollback nur des neuen Containers; Namensprüfung und reservierte Muster; Image lokal (Pull in Phase B); Vorschau, Nonce, Namensbestätigung, Audit, Verwaltungszugriff, CSRF, Rate-Limit wie Bearbeiten; Duplizieren nur im Frontend; Docker-API-Minimum wie Bearbeiten.

## 12. Entschiedene Punkte (2026-11-28)

| # | Thema | Entscheidung |
|---|---|---|
| O1 | Freigabe | Elena: freigegeben mit Auflagen M-1–M-4, S-1–S-4, K-1, K-2, alle eingearbeitet |
| O2 | Gescheiterter neuer Container | Entfernen; Status meldet `exitCode` und `lastState` (Teamlead, vorläufig, 5.4) |
| O3 | Binds bei `start=false` und späterem Proxy-Start | Restrisiko akzeptiert (Elena), Hinweis `binds_unverified_until_start`, `INSTALL.md`. **Roadmap Phase B:** prüfende Helper-Op `docker.container.start` für Container mit Dockpit-Job-Label |
| O4 | Quote | Keine in Phase A (Teamlead, vorläufig) |
| O5 | Image-Fenster vor `create` | M-4: Image-ID vor `create` erneut, `.Image` danach; **gilt auch für Bearbeiten** (Edit-Spec §6.2 Schritt 4 anpassen) |
| O6 | Compose-Container duplizieren | Nein in Phase A (Teamlead, vorläufig, §7) |
| O7 | `name_reserved` beim Umbenennen in Bearbeiten | Ja (S-2), eigener Commit **vor dem Release**, Test N10a |
| O8 | Doku (Lukas) | `API.md`: Abschnitt „Einzelcontainer anlegen“, Feld `kind`, `exitCode`/`lastState` im Jobstatus, `duplicateOf`. `INSTALL.md`: Abhilfe für `create-*.json` (5.2), `rollback_failed` bei create, Restrisiko O3. `ROADMAP.md`: Phase-B-Punkt aus O3 |

Folgeänderungen außerhalb von create, jeweils eigener Commit: Filter-Umbau in `checkSpec` (4.2, M-3), Image-Prüfung vor/nach `create` beim Bearbeiten (M-4), `name_reserved` beim Umbenennen (S-2), Label-Sperre im Proxy (S-3).

Abweichung (K-2): `domainname` und ein oberstes `macAddress` sind in `EditSpec` nicht modelliert; die Mapper-Regel ist vorsorglich (§7).

## 13. Genehmigte Abweichungen in der Umsetzung (2026-11-28)

| Thema | Umsetzung |
|---|---|
| Baseline-Filter (4.2, Elena SOLL 2) | interner Typ `finding` statt `[]Violation` im Filter; `exempt` entfernt nur; `removedLabels` fügt nur hinzu; Baseline ohne `KnownNetworkIDs` |
| `name_reserved` (4.1 Stufe 6) | entsteht im Feld-Validator (Stufe 5), damit auch bei `inspect` und Bearbeiten |
| `newId` (5.1 Schritt 1) | sofort in die Sperrmenge, ins Journal zusammen mit dem Phasenwechsel; das Fenster dazwischen deckt die Label-Suche (Recovery, S-3) |
| Rate-Limit | kein eigener Limiter in `dockpitd`; es greift das Vorschau-Limit des Helpers (1 je Benutzer, 2 global, 6/min → `429`) |
| Name belegt bei `apply` | `409 conflict` mit `violations` = `name_in_use` |
| Audit-Namen | `dockpitd`: `docker_create_*`, Helper: `helper_docker_create_*`; `recover` und `denied` behalten das Präfix `*_edit_*` und tragen `kind=create` |
| Oberfläche (Isabel) | Änderungsmarken im Anlegen-Modus aus, auch beim Duplizieren; Namensvorschlag `<name>-2`, `-3` … beim Duplizieren per Button, nicht automatisch |
