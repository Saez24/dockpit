# Spezifikation: Einzelcontainer entfernen (Meilenstein 0.5, Phase C)

Status: **freigegeben mit Auflagen (Elena, 2026-11-28), Auflagen RM-1–RM-17 eingearbeitet, RM-18 im eigenen Edit-PR erledigt. Code-Review (Elena, 2026-11-28) freigegeben mit Auflagen RC-1–RC-8; RC-1 bis RC-7 erledigt (Commits `45e49cc`, `16f025f`, `42b13a4`), RC-8 mit RM-18 erledigt (`cff0a9a`, `f0e2e28`, Elena 2026-11-30, §18).** Verfasst von Lars, Umsetzung: Gregor (Go), Kilian (Angular), Texte: Jelena. Benutzer-Eckpunkte in Abschnitt 16, Elenas Entscheidungen RM-E1–RM-E11 in Abschnitt 17, Freigabevermerk und Auflagen in Abschnitt 18.

Diese Spezifikation beschreibt die neuen Helper-Operationen `docker.container.remove.preview` und `docker.container.remove`, mit denen `dockpitd` einen einzelnen, **gestoppten** Container nach Vorschau und Namensbestätigung entfernen lässt. Volumes, Bind-Quellen, Images und Netzwerke bleiben immer erhalten.

Was nicht ausdrücklich abweicht, gilt aus [container-edit.md](container-edit.md) („Edit-Spec“), [container-create.md](container-create.md) („Create-Spec“) und [image-pull.md](image-pull.md) („Pull-Spec“): Peer-Prüfung mit `SO_PEERCRED`, Bearer-Token, `elevations.use` + `ElevateAuthorize`, `Cache-Control: no-store`, „Bodies nie protokollieren“, generische Fehler an Clients, feste Meldungskataloge statt Docker-Rohtexten.

Bezug: Edit-Spec §1, §3.2, §3.3, §6.1, §6.3, §6.4; Pull-Spec §3 (IP-4), §10 (geprüfter Start); `docs/ROADMAP.md` „0.5 – Docker vertiefen“ (Phase C); `linux-standards` §1, §7, §9; `security-standards` §14.

---

## 1. Zweck und Umfang

**Im Umfang:**

- Einen einzelnen Container über seine volle ID entfernen, wenn er im Zustand `exited`, `created` oder `dead` ist.
- Zweistufig: `preview` (Nonce, Name, Image, Zustand, betroffene Mounts, Volumes und Netzwerke als Information, die genaue Docker-Anfrage als Befehlsvorschau) → `remove` mit Nonce und eingetipptem Namen.
- Einbindung in Containerliste und Bearbeiten-Seite.
- Manuelles Entfernen von Sicherungscontainern (`<name>-dockpit-bak-<8hex>`), das die Edit-Spec §6.4 („Ein manuelles Entfernen kommt mit der Operation ‚Container entfernen‘“) angekündigt hat.

**Nicht im Umfang:**

- Entfernen laufender, pausierter oder neu startender Container (kein `force`, kein implizites Stoppen). Der Nutzer stoppt vorher selbst über die bestehende Aktion.
- Entfernen von Volumes (`v=true`), Images, Netzwerken; `prune` jeder Art.
- Entfernen mehrerer Container in einem Schritt (Mehrfachauswahl).
- Compose- und Swarm-Container (siehe §5.2). Stacks entfernen folgt mit Phase D.
- Sicherung der beschreibbaren Container-Schicht (`docker commit`, `export`).

## 2. Grundsätze

1. **Nur der Helper spricht mit Docker.** `dockpitd` löst Namen und ID-Präfixe zur vollen ID auf, entscheidet aber nichts. Der Helper prüft jede Bedingung selbst.
2. **Nie Daten außer der Container-Hülle löschen.** Die Docker-Anfrage ist fest `DELETE /v1.44/containers/{id}?force=false&v=false` (Query sortiert, wie `url.Values.Encode` sie erzeugt). Ein anderer Query-Wert existiert im Code nicht (eine Funktion `removeCall(id)`, §3).
3. **Zweistufig mit Bestätigung.** Die Nonce bindet Benutzer, Erhöhung, Container-ID und einen Fingerabdruck des Containerzustands (§6). `remove` übermittelt nur Nonce und Namen.
4. **Fail closed.** Unklarer Journalzustand, ausgeschaltetes Edit-Modul, nicht unterstützte Docker-Version, Inspect-Fehler oder Zeitüberschreitung bei der Sperrprüfung → kein Entfernen.
5. **Wahrheit aus Docker.** Vor dem Löschen wird der Zustand frisch gelesen und mit der Vorschau verglichen. Bei unklarem Ausgang (Timeout) entscheidet ein erneuter Inspect, was geschehen ist.
6. **Kein Journal, aber Sperren und Start-Audit.** Das Entfernen ist ein einzelner Docker-Aufruf ohne Zwischenzustand in Dockpit. Ein Absturz des Helpers hinterlässt entweder den Container oder keinen; beides ist konsistent. Das Audit-Ereignis `remove_start` unmittelbar vor dem `DELETE` (RM-2) macht einen Absturz im Audit erkennbar. Die Koordination mit Edit/Create-Jobs, Recovery, Aufräumlauf und geprüftem Start läuft über die bestehende helperweite Job-Sperre und die Sperrmenge (§7).

## 3. Docker Engine API

Version und Präfix `/v1.44/` wie Edit-Spec §2. Vorabprüfung `GET /version` über das bestehende `supported()`; API < 1.44 → `remove_unsupported` (Debian 12 `docker.io` 20.10 ist damit wie bei Edit nicht unterstützt; Debian 13 `docker.io` 26.1 und Docker CE 25+ sind unterstützt, **distributionsspezifisch**, für Fedora/RHEL gilt Docker CE aus `download.docker.com`, nicht Podman).

Verwendete Endpunkte (abschließend):

| Zweck | Methode und Pfad (alle mit `/v1.44`) | Wann |
|---|---|---|
| Versionsprüfung | `GET /version` | preview, remove |
| Container lesen | `GET /containers/{id}/json` | preview, remove (vorher), remove (Nachprüfung bei unklarem Ausgang) |
| Größe der beschreibbaren Schicht | `GET /containers/{id}/json?size=true` | nur preview, aus dem Restbudget (§8) |
| Abhängige Container (`NetworkMode=container:…`) | `GET /containers/json?all=true` | nur preview |
| Entfernen | `DELETE /containers/{id}?force=false&v=false` | nur remove |

**Nicht** gesendet: `v=true`, `force=true`, `link`. Kein `stop`, `kill`, `/volumes/*`, `/images/*`, `/networks/*`.

**Eine Quelle für Aufruf und Vorschau (RM-3):** Eine Funktion `removeCall(id) (call, error)` liefert `DELETE`, `/containers/<id>` und `url.Values{"force": {"false"}, "v": {"false"}}`. Bei ungültiger ID gibt sie den Sentinel `ErrInvalidID` zurück (immer zusammen mit `ErrEngine`), und es findet **kein** Docker-Aufruf statt (Programmfehler → Helper `500 internal` ohne Nachprüfung, RC-7). Aus dem `call` entstehen **beide**:

- der Engine-Aufruf der neuen Methode `ContainerRemoveKeepVolumes(ctx, id)` (keine weiteren Parameter), und
- `calls[0]` der Vorschau als `DELETE ` + `APIPrefix` + Pfad + `?` + `query.Encode()`, also byte-genau `DELETE /v1.44/containers/<id>?force=false&v=false`.

Ein Golden-Test vergleicht `calls[0]` byte-genau mit der Roh-URL, die die Fake-Engine empfängt (RT-23). Die bestehende `ContainerRemove(ctx, id, force bool)` bleibt dem Edit-Rollback vorbehalten und wird von dieser Operation **nicht** aufgerufen.

**Weitere Engine-Änderungen (Abweichung Gregor, von Elena akzeptiert):**

- `ContainerListMax(ctx, maxBytes)`: liest `GET /containers/json?all=true` mit Lesegrenze `min(maxBytes, 16 MiB)`. Die Abhängigkeitsprüfung (§5.4) ruft sie mit 8 MiB auf.
- `ErrStatus`: trägt den HTTP-Status einer Docker-Antwort ungleich Erfolg, damit `404`/`409` beim `DELETE` unterscheidbar sind. `ErrStatus` wird **immer zusammen mit** `ErrEngine` gemeldet (`errors.Is` auf beide wahr), bestehende Prüfungen auf `ErrEngine` bleiben gültig.

**Ausnahme zu IP-4 (Pull-Spec §3), ausdrücklich:** Das Pfadsegment `<id>` wird per String-Verkettung eingesetzt, nicht über `url.PathEscape`. Zulässig, weil `removeCall` und `ContainerRemoveKeepVolumes` die ID unmittelbar vorher mit `checkID` gegen `^[a-f0-9]{64}$` prüfen; ein Verstoß ist ein Programmfehler und führt zu keinem Aufruf. Die Query entsteht ausschließlich über `url.Values`. Transport wie `HTTPEngine.write`: Redirects aus, Unix-Dialer, `Proxy: nil`.

Fakten aus der API-Definition (`ContainerDelete`, moby `api/docs/v1.44.yaml`, über Context7 auch v1.56 geprüft):

- `v`: „Remove anonymous volumes associated with the container.“ Standard `false`. Mit `v=false` bleiben **anonyme** Volumes als verwaiste Volumes stehen; benannte Volumes werden von `DELETE` ohnehin nie entfernt.
- `force`: „If the container is running, kill it before removing it.“ Standard `false`.
- Antworten: `204` Erfolg, `400` falscher Parameter, `404` „No such container“, `409` Konflikt (Beispiel „You cannot remove a running container … Stop the container before attempting removal or force remove“; auch „removal already in progress“), `500` Serverfehler. Fehler tragen `ErrorResponse{message}`.

Folge: Selbst wenn ein Container zwischen der letzten Prüfung und dem `DELETE` von außen gestartet wird, entfernt Docker ihn wegen `force=false` nicht (`409`). Das ist die letzte, von Dockpit unabhängige Schutzschicht (§6.3).

## 4. Operationskatalog (Helper-Socket)

| Operation | Helper-Route | Wirkung | Erhöhung | Audit |
|---|---|---|---|---|
| `docker.container.remove.preview` | `POST /v1/docker/containers/{id}/remove/preview` | prüft, sammelt Auswirkungen, liefert Nonce | ja, `use()` | `helper_docker_remove_preview` |
| `docker.container.remove` | `POST /v1/docker/containers/{id}/remove` | prüft erneut, entfernt synchron | ja, `use()` | `helper_docker_remove_start` (unmittelbar vor `DELETE`), `helper_docker_remove` (Ende) |

`preview` ist `POST`, weil es Zustand anlegt (Nonce) und verbraucht (Rate-Limit). Beide Routen werden registriert, sobald `DockerProxy` gesetzt ist, **auch wenn `s.Edit == nil`**; sie antworten dann `503 remove_unavailable` direkt nach Schritt 0 (RM-1, §5.1, §6.3). So bekommt `dockpitd` einen festen Code statt eines Mux-`404`, und kein Pfad dereferenziert `s.Edit`, solange es `nil` ist.

**Pfadparameter:** `{id}` = `^[a-f0-9]{64}$` (volle ID; Namen und Präfixe nur in `dockpitd`, Auflage Elena aus Edit-Spec §6.1 „jede künftige ändernde Container-Operation akzeptiert nur volle IDs“). Andere Werte → `404` ohne Audit (wie `handleEditInspect`).

**Grenzen:**

| Element | Limit |
|---|---|
| Body `preview` | leer (`Content-Length: 0` oder kein Body); ein nicht leerer Body → `400 invalid_input` (in `dockpitd` schon vorher `400 bad_request`, RM-16) |
| Body `remove` | ≤ 1 KiB, strikt `{"confirmNonce": "<22>", "confirmName": "<name>"}` (bestehendes `DecodeApply`) |
| `Content-Type` `remove` | `application/json`, sonst `415` |
| Antwort `preview` | ≤ 1 MiB (`writeEdit`) |
| Docker-Inspect (gelesen) | ≤ 4 MiB (`MaxInspectSize`), sonst `remove_unsupported` |
| Containerliste (gelesen, nur preview) | ≤ 8 MiB, ≤ 4096 Einträge; darüber entfällt die Abhängigkeitsprüfung mit Warnung `dependents_unknown` (kein Abbruch) |
| Nonces | gemeinsamer `NonceStore` mit Edit/Create: je Benutzer 4, gesamt 32, 2 min, einmalig; `Plan.Kind = "remove"` |
| Vorschau-Parallelität und -Rate | eigene `previewGate`-Instanz `removeGate`: je Benutzer 1 gleichzeitig, helperweit 2, 6 je Minute je Benutzer → `429 rate_limited`, `Retry-After: 2` |
| Größenabfrage `?size=true` | nach einem Timeout für dieselbe ID 60 s ausgesetzt (RM-15); in dieser Zeit `writableLayerBytes: null` mit `writable_layer_unknown`. Merkliste im Speicher, höchstens 64 IDs, älteste zuerst verworfen |
| Rate `remove` | durch Nonce begrenzt (jede Entfernung braucht eine Vorschau); kein eigenes Limit |
| Gleichzeitige Entfernungen | helperweit 1 über die Job-Sperre `jobs.run` (`TryLock`) |

### 4.1 `preview` – Antwort `200`

```json
{
  "confirmNonce": "<22 Zeichen>",
  "expiresAt": "2026-11-28T10:02:00Z",
  "confirmName": "jellyfin",
  "id": "<64 hex>",
  "name": "jellyfin",
  "image": "jellyfin/jellyfin:10.10",
  "imageId": "sha256:<64 hex>",
  "state": "exited",
  "exitCode": 0,
  "createdAt": "2026-10-01T08:00:00Z",
  "finishedAt": "2026-11-28T09:58:12Z",
  "dockpitManaged": true,
  "backup": null,
  "orphanedBackup": "",
  "impact": {
    "writableLayerBytes": 1843200,
    "bindMounts": [{ "source": "/srv/media", "target": "/media", "readOnly": true }],
    "namedVolumes": [{ "name": "jellyfin-config", "target": "/config" }],
    "anonymousVolumes": [{ "name": "<64 hex>", "target": "/cache" }],
    "networks": [{ "name": "media", "id": "<64 hex>" }],
    "dependents": []
  },
  "warnings": ["writable_layer_lost", "anonymous_volumes_orphaned"],
  "calls": ["DELETE /v1.44/containers/<64 hex>?force=false&v=false"]
}
```

- `image` ist `Config.Image` (Referenz wie angelegt), `imageId` das `Image`-Feld des Inspects (`^sha256:[a-f0-9]{64}$`, sonst leer).
- `exitCode` nur bei `exited`, sonst weggelassen. `finishedAt` weggelassen, wenn Docker `0001-01-01T00:00:00Z` meldet.
- `dockpitManaged`: Label `io.dockpit.edit.job` vorhanden (nur Information; der Labelwert wird nicht ausgegeben).
- `backup`: gesetzt, wenn die ID als `backupId` in `backups.json` steht: `{"originalName": "…", "keepUntil": "…"}` (§5.3).
- `orphanedBackup`: Name der Sicherung, deren `newId` dieser Container ist (für die Warnung `backup_becomes_orphan`), sonst leer. Höchstens 84 Zeichen, muss `dockerNameRe` erfüllen, sonst leer. `dockpitd` prüft dieselbe Regel erneut; die Oberfläche bindet ihn nur als Text.
- `impact.bindMounts` / `namedVolumes` / `anonymousVolumes` aus `Mounts[]` des Inspects. Anonym = `Type=volume` mit 64-stelligem Hex-Namen, der nicht ausdrücklich in `HostConfig.Mounts`/`Binds` genannt ist (Logik aus Edit-Spec §6.5). Das Label `com.docker.volume.anonymous` wird nicht geprüft, weil dafür je Volume ein `/volumes/{name}`-Aufruf nötig wäre; die Einordnung ist reine Anzeige. Pfade werden **nie geöffnet und nie aufgelöst** (RM-E7), sie stammen unverändert aus dem Inspect.
- `impact.networks`: Name und ID aus `NetworkSettings.Networks`. Die Netzwerke bleiben bestehen; Docker trennt nur den Endpunkt. Netzwerke mit ungültigem Namen oder ungültiger ID werden weggelassen; der Helper schreibt ein Warn-Log mit der Anzahl (RC-5; optional zusätzlich Vorschaufeld `networksOmitted`).
- `impact.dependents`: Namen (ohne `/`) aller Container, deren `HostConfig.NetworkMode` `container:<id>` oder `container:<name>` ist (§5.4). Höchstens 32 Einträge (`MaxRemoveDependents`), Kürzung über `impact.dependentsTruncated`.
- **Listengrenzen (RC-6):** Im Objekt `impact` gibt es je Liste ein Boolean-Flag: `bindMountsTruncated`, `namedVolumesTruncated`, `anonymousVolumesTruncated`, `networksTruncated`, `dependentsTruncated`.
  - Das Flag erscheint **nur, wenn es `true` ist**; fehlt es, ist die Liste vollständig.
  - Gesetzt heißt: Die Liste wurde auf die Grenze gekürzt und hat **genau** so viele Einträge, nämlich 256 für `bindMounts`, `namedVolumes`, `anonymousVolumes` und `networks` (`MaxRemoveImpactList`) und 32 für `dependents` (`MaxRemoveDependents`).
  - Listen sind nie `null`, höchstens `[]`.
  - `dockpitd` antwortet `502 docker_error`, wenn ein Flag bei einer kürzeren Liste gesetzt ist oder eine Liste über ihrer Grenze liegt.
- `writableLayerBytes` aus `SizeRw` von `?size=true`; `null`, wenn nicht ermittelbar (Timeout, Aussetzung nach RM-15, §8).
- `calls`: genau ein Eintrag aus `removeCall(id)` (RM-3). Die Oberfläche zeigt ihn als Befehlsvorschau (`linux-standards` §9).
- **Keine** Env-Werte, Labelwerte, `Cmd`, `Entrypoint` in der Antwort.

**Warnungen** (feste Menge, Text in §9):

| Code | Bedingung |
|---|---|
| `writable_layer_lost` | `writableLayerBytes > 0` |
| `writable_layer_unknown` | `writableLayerBytes == null` |
| `anonymous_volumes_orphaned` | mindestens ein anonymes Volume. Text nennt, dass `docker volume prune` bzw. `docker system prune --volumes` unbenutzte anonyme Volumes löschen (RM-11) |
| `network_dependents` | `dependents` nicht leer |
| `dependents_unknown` | Containerliste nicht lesbar oder über der Grenze |
| `backup_becomes_orphan` | Die ID ist `newId` eines Eintrags in `backups.json`: Die Sicherung wird danach nie automatisch entfernt (`kept_orphan`, Edit-Spec §6.4 Bedingung 4) |
| `is_backup` | Die ID ist `backupId` in `backups.json` |
| `restart_policy_set` | `RestartPolicy.Name` ∈ {`always`, `unless-stopped`, `on-failure`}: nur Hinweis, dass der Container nach dem Entfernen auch beim Booten nicht mehr startet |

### 4.2 `remove` – Antwort

- `204` ohne Body – entfernt (Docker `204`).
- `404 {"error":"not_found"}` – Container existiert nicht mehr (schon vor dem `DELETE` oder Docker `404`); Audit `already_gone`.
- Fehler siehe §9.

## 5. Prüfungen

### 5.1 `preview` – in dieser Reihenfolge

Alle Schritte laufen unter einem Gesamtkontext `RemovePreviewBudget = 13 s` (RM-5, §8).

| # | Prüfung | Fehler |
|---|---|---|
| 0 | `{id}` volle ID; Erhöhung (`elevations.use`, `ElevateAuthorize`) | `404` ohne Audit · `403` + Audit `denied` |
| 1 | **`s.Edit != nil`** (Edit-Modul an, Policy gültig) – vor Body, Gate und Nonce (RM-1) | `503 remove_unavailable`, Audit `unavailable` |
| 2 | Body leer | `400 invalid_input`, Audit `invalid` |
| 3 | `removeGate` | `429 rate_limited`, Audit `rate_limited` |
| 4 | Zustandsverzeichnis/Journal lesbar (`!stateBroken()`) | `409 busy` |
| 5 | `supported()`: API ≥ 1.44 | `422 remove_unsupported`, Audit `unsupported` |
| 6 | `GET /containers/{id}/json` (eigene schmale Struktur `RemoveInspect`, §6.1), `Id` == `{id}`, `Name` erfüllt `^/[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$` | `404 not_found` · `422 remove_unsupported` (Dokument unbrauchbar) · `503 docker_unavailable`, Audit `failed` |
| 7 | Sperre: `Locked(id)` oder `LockedContainer(ctx, id)` (ID in der Sperrmenge, Job-Label eines laufenden Jobs oder offenen Journal-Eintrags, bei kaputtem Journal jedes gelabelte; Inspect-Fehler zählt als gesperrt) | `409 edit_in_progress`, Audit `locked` |
| 8 | Zustand `State.Status` ∈ {`exited`, `created`, `dead`} **und** `Running=false`, `Paused=false`, `Restarting=false` | `409 container_not_stopped` mit `state`, Audit `not_stopped` |
| 9 | Stack-Erkennung nach §5.2 (`StackManaged`) | `422 remove_refused` mit `violations`, Audit `refused` |
| 10 | Auswirkungen sammeln: `?size=true` (Restbudget, ggf. ausgesetzt nach RM-15), Containerliste für `dependents`, `backups.json` lesen (über `os.Root`, nur lesen) | Fehler hier führen nur zu Warnungen, nie zum Abbruch |
| 11 | Fingerabdruck berechnen (§6.1), Plan mit `Kind=remove` ausstellen | `429 too_many_confirmations` |
| 12 | Audit `remove_preview` `success`, `200` | – |

Die Vorschau nimmt **keine** Job-Sperre. Ein laufender Edit-Job kann sie also nicht blockieren, aber Schritt 7 meldet gesperrte Container.

### 5.2 Compose und Swarm (entschieden: sperren, RM-E1)

Gesperrt (`422 remove_refused`, Befund `compose_managed` bzw. `swarm_managed`), auch Reste von `docker compose run` (`com.docker.compose.oneoff=True`). Begründung:

1. **Konsistenz mit Bearbeiten:** Edit-Spec §3.1 setzt für dieselben Labels `editable=false`. Ein Container, den Dockpit nicht bearbeiten darf, soll es auch nicht stückweise entfernen.
2. **Keine dauerhafte Wirkung:** `docker compose up` legt einen entfernten Dienst-Container beim nächsten Lauf wieder an, Swarm sofort. Für den Nutzer sieht das wie ein Fehler aus.
3. **Stack-Zustand:** Phase D legt Stacks unter `/var/lib/dockpit-helper/stacks` ab. Ein am Stack vorbei entfernter Container erzeugt eine Abweichung, die der Stack-Editor erkennen und erklären müsste. Entfernen eines Stacks gehört in Phase E (siehe Roadmap und [stack-apply.md](stack-apply.md) §1).
4. **Abhilfe bleibt möglich:** Auf der Konsole mit `docker compose down`/`rm`. Die Oberfläche nennt das Projekt und verweist auf „Stacks“ (sobald vorhanden).

**Gemeinsame Erkennung (RM-7):** Eine Funktion `StackManaged(labels) (code, project string, ok bool)` in `dockeredit`, genutzt von Remove (preview und remove) **und** Edit-`inspect`:

- `compose_managed`: der Schlüssel `com.docker.compose.project` ist **vorhanden**, auch mit leerem Wert.
- `swarm_managed`: ein Schlüssel mit Präfix `com.docker.swarm.` oder der Schlüssel `com.docker.stack.namespace`.
- Compose hat Vorrang, wenn beides zutrifft.

Die Angleichung der Edit-Erkennung an diese Funktion ist **erledigt** (RM-18, eigener Edit-PR `cff0a9a`, `f0e2e28`, 2026-11-30): Edit-`inspect` nutzt dieselbe Regel (`stackLabel`/`StackManaged`); der Swarm-Pfad ist deterministisch (kleinster passender Schlüssel), `Project` nur bei gültigem Projektnamen (RM-4). Seitdem sind auch Container nur mit `com.docker.stack.namespace` nicht mehr bearbeitbar.

**Projektname (RM-4):** `project` wird in der Befundliste nur ausgegeben, wenn der Labelwert `^[a-z0-9][a-z0-9_-]{0,62}$` erfüllt (Compose-Projektnamensregel); sonst entfällt das Feld, die Ablehnung bleibt. `dockpitd` prüft dieselbe Regel erneut (§10). Die Oberfläche bindet den Namen nur als Text. Im Audit steht nur der Code `compose_managed`, nie der Projektname.

### 5.3 Dockpit-eigene Container und Sicherungen

- **Container mit Job-Label** (`io.dockpit.edit.job`): erlaubt, sobald kein Job und kein offener Journal-Eintrag ihn sperrt (Schritt 7). Nach Abschluss eines Jobs sind sie normale Container.
- **Sicherungscontainer** (`backupId` in `backups.json`): erlaubt, Warnung `is_backup`. Bereinigung der Liste nach Erfolg (RM-9, RM-E11):
  1. läuft unter der gehaltenen Job-Sperre `jobs.run`;
  2. liest `backups.json` **frisch** (nicht die Kopie aus der Vorschau);
  3. entfernt nur den Eintrag mit `backupId` byte-genau gleich der entfernten ID; Einträge, deren `newId` die ID ist, werden **nie** angefasst;
  4. schreibt atomar über das bestehende `putBackups` (`os.Root`, temporäre Datei, fsync, rename, fsync des Verzeichnisses);
  5. Lesefehler → nichts schreiben, Ergebnis bleibt `removed` mit Hinweis `backup_list_stale`; Schreibfehler ebenso. Der nächste Aufräumlauf findet dann `404` und entfernt den Eintrag als `already_gone` (Edit-Spec §6.4).

  Container, die nur dem Namensmuster entsprechen, aber nicht in der Liste stehen, sind normale Container.
- **`newId` einer gelisteten Sicherung:** erlaubt, nur Warnung `backup_becomes_orphan` (RM-E8). Die Sicherung bleibt dann bis zum manuellen Entfernen stehen (bewusst: sie ist danach die einzige Kopie der alten Konfiguration).
- **Container, die Dockpit selbst betreffen:** Dockpit läuft als Debian-Paket (`dockpitd`, `dockpit-helper` als systemd-Dienste), nicht in einem Container. Ein Container, in dem Dockpit liefe, wäre beim Entfernen ohnehin laufend und damit durch Schritt 8 geschützt. Eine zusätzliche Selbsterkennung (etwa über `/proc/self/cgroup`) entfällt. Falls später ein Container-Deployment unterstützt wird, braucht es eine eigene Regel (Restpunkt).
- **Reservierte Namen:** Der Name wird für das Entfernen nicht gegen `name_reserved` geprüft (Sicherungen sollen entfernbar sein).

### 5.4 Abhängige Container

Container mit `NetworkMode=container:<dieser>` teilen den Netzwerk-Namespace. Docker verhindert das Entfernen eines gestoppten Ziels nicht (VM-Prüfung, §15); der abhängige Container startet danach nicht mehr. Dockpit **warnt** nur (`network_dependents` mit Namen), weil die Abhängigkeit ohne Datenverlust behebbar ist. `VolumesFrom` und Legacy-Links werden nicht ermittelt (würde je Container einen Inspect kosten); `INSTALL.md` vermerkt das.

## 6. Bestätigung, Nonce und TOCTOU

### 6.1 Fingerabdruck

`RemoveInspect` liest nur:

`Id`, `Name`, `Created`, `Image`, `Config.Image`, `Config.Labels` (nur zur Prüfung, nicht ausgegeben), `State.{Status, Running, Paused, Restarting, Dead, Pid, ExitCode, StartedAt, FinishedAt}`, `RestartCount`, `HostConfig.{NetworkMode, RestartPolicy.Name, Binds, Mounts[].Source}`, `Mounts[].{Type, Name, Source, Destination, RW}`, `NetworkSettings.Networks{<name>: {NetworkID}}`.

`HostConfig.Binds` und `HostConfig.Mounts[].Source` dienen **nur** der Unterscheidung benannt/anonym (§4.1) und gehen **nicht** in den Fingerabdruck ein: Sie ändern sich nicht ohne neue Container-ID, und die wirksamen `Mounts` sind bereits Teil des Fingerabdrucks (Abweichung Gregor, von Elena akzeptiert).

Fingerabdruck = SHA-256 über die kanonische JSON-Serialisierung von:

`Id`, `Name`, `Created`, `Image`, `State.Status`, `State.StartedAt`, `State.FinishedAt`, `RestartCount`, sortierte `Mounts` (`Type`, `Name`, `Source`, `Destination`, `RW`), Hash der sortierten Label-Schlüssel und -Werte.

Damit erkennt `remove`:

| Änderung zwischen preview und remove | Erkennung |
|---|---|
| Container von außen gestartet (auch wieder gestoppt) | `StartedAt` / `State.Status` / `FinishedAt` |
| Umbenannt | `Name` |
| Entfernt und neu angelegt, auch mit gleichem Namen | andere `Id` → Inspect der alten ID `404`; die Nonce ist an die alte ID gebunden |
| Durch Dockpit-Edit ersetzt | alte ID ist danach die Sicherung bzw. entfernt; `Name` und Fingerabdruck weichen ab |
| Anderes Image (nicht möglich ohne Neuanlage) | `Image`, `Created` |

### 6.2 Nonce

- Ausstellung in `preview` über den bestehenden `NonceStore` mit `Plan{Kind: "remove", User, GrantHash, ContainerID, Name, Revision: <Fingerabdruck base64url>}`. Übrige Plan-Felder bleiben leer.
- `NonceStore.Take(nonce, user, grantHash, "remove", id, now)` verbraucht die Nonce **vor** jeder weiteren Prüfung außer Erhöhung und Edit-Modul (Edit-Spec §9.4, RM-1). Eine Edit- oder Create-Nonce ist für `remove` ungültig und umgekehrt (`Kind`-Vergleich).
- `elevate/drop` und das Ablaufen der Erhöhung machen sie ungültig (`DropGrant`, bestehend).
- Ablauf nach 2 min (`NonceTTL`). Abgelaufen, verbraucht, fremd → `403 denied`. Die Oberfläche lädt dann die Vorschau neu (§12).

### 6.3 `remove` – in dieser Reihenfolge

| # | Schritt | Fehler |
|---|---|---|
| 0 | `{id}` volle ID; Erhöhung **vor** der Nonce (F-2b) | `404` · `403` + Audit `denied` |
| 1 | **`s.Edit != nil`** – vor Body und Nonce (RM-1) | `503 remove_unavailable`, Audit `unavailable` |
| 2 | `Content-Type`, `DecodeApply` (≤ 1 KiB, strikt) | `415` · `400 invalid_input`, Audit `invalid` |
| 3 | `Nonces.Take(…, "remove", id)` – verbraucht | `403 denied` |
| 4 | `confirmName` byte-genau == `plan.Name` | `403 denied` (Audit-Hinweis `name_mismatch`) |
| 5 | `!stateBroken()` (bleibt nach `Take`, RM-1) | `409 busy` |
| 6 | Job-Sperre `jobs.run.TryLock()`; Freigabe per `defer` am Ende der synchronen Operation (wie `CheckedStart`, kein Job) | `409 busy`, `Retry-After: 2` |
| 7 | `Locked(id)` / `LockedContainer(ctx, id)` (fail closed bei Inspect-Fehler); danach **`tryLockID(id)`** (RM-8): prüft und setzt die ID atomar unter `jobs.mu`, liefert `false`, wenn sie schon gesperrt ist; das `defer` gibt nur eine selbst gesetzte Sperre frei | `409 edit_in_progress`, Audit `locked` |
| 8 | `supported()` | `422 remove_unsupported`, Audit `unsupported` |
| 9 | Frischer `RemoveInspect`; `404` → `not_found` (Audit `already_gone`). Fingerabdruck == `plan.Revision`, sonst `409 conflict`. Zustand (§5.1 Schritt 8) und `StackManaged` (§5.2) erneut | `404` · `409 conflict` · `409 container_not_stopped` · `422 remove_refused` |
| 10 | **Audit `remove_start`** (RM-2), synchron geschrieben, bevor Docker aufgerufen wird: Benutzer, Container, Name, `image_old`, `image_id_old`, `paths`, `codes` (Warnungen) | – |
| 11 | `ContainerRemoveKeepVolumes` auf **vom Request entkoppeltem** Kontext (`context.WithoutCancel` + 30 s): ein abbrechender Client hinterlässt nie einen unklaren Zustand ohne Audit | siehe Schritt 12 |
| 12 | Ausgang bestimmen: Docker `204` → `removed`. Docker `404` → `already_gone`. Docker `409` → `409 conflict` (Hinweis `docker_conflict`: inzwischen gestartet oder Entfernung läuft bereits). Docker `400`/`500`/sonst → `502 docker_error`. Timeout oder Transportfehler → Nachprüfung per Inspect (5 s, entkoppelt): `404` → `removed` mit Hinweis `verified_after_timeout`; Container besteht, `State.Status == "removing"` → `504 remove_timeout` (Hinweis `removal_in_progress`); besteht sonst → `504 remove_timeout`; Nachprüfung scheitert → `504 remove_timeout` (Hinweis `outcome_unknown`) | – |
| 13 | Bei `removed`/`already_gone` und `backupId` in `backups.json`: Bereinigung nach RM-9 (§5.3) | Hinweis `backup_list_stale` |
| 14 | Eigene ID-Sperre frei, Job-Sperre frei (beides `defer`), Audit `remove` mit Ergebnis, Antwort | – |

**Programmfehler vor dem Aufruf (RC-7):** Liefert `removeCall` `ErrInvalidID` (mit `ErrEngine`; ungültige ID trotz vorheriger Prüfung), antwortet der Helper `500 internal` **ohne** Nachprüfung per Inspect; es hat kein Docker-Aufruf stattgefunden. `dockpitd` bildet das über die Whitelist (§9) auf `502 docker_error` ab.

**Restfenster (RM-E6, akzeptiert):** Zwischen Schritt 9 und 11 kann nur ein Start **außerhalb** von Dockpit (CLI, dockerd-Restart-Policy) den Container verändern. Ein dazwischen gestarteter Container wird wegen `force=false` nicht entfernt (Docker `409`). Ein in diesem Fenster gestarteter **und wieder gestoppter** Container würde entfernt; er ist dann wieder in einem erlaubten Zustand, und der Nutzer hat genau diese ID bestätigt.

**Absturz:** Stirbt der Helper nach `remove_start`, fehlt das End-Ereignis. Ein `remove_start` ohne `remove` im Audit zeigt den Absturz an; der Ist-Zustand steht in Docker.

## 7. Sperren und Wechselwirkungen

Alle ändernden Schritte laufen unter `jobs.run` (RM-E3).

| Gegenspieler | Mechanik | Ergebnis |
|---|---|---|
| Edit-`apply`-Job (Ersetzen) | hält `jobs.run` bis zum Endzustand; alte und neue ID in der Sperrmenge | `remove` → `409 busy`; `preview` → `409 edit_in_progress` für die beteiligten IDs |
| Create-`apply`-Job | wie oben, neue ID und Job-Label gesperrt | wie oben |
| Offener Journal-Eintrag (`rollback_failed`, ausstehende Recovery) | `setJournals` sperrt `oldId`/`newId`; `LockedContainer` sperrt Container mit dem Job-Label (fail closed bei Inspect-Fehler) | `409 edit_in_progress` nur für diese Container; andere Container bleiben entfernbar (RM-E3) |
| Journal unlesbar (`broken`) | `stateBroken()` | `409 busy` für **alle** Entfernungen (fail closed) |
| Recovery-Lauf, Aufräumlauf der Sicherungen | halten `jobs.run` (Budget bis 5 min) | `remove` → `409 busy`, Oberfläche: „Gerade läuft eine andere Container-Aktion. Versuche es gleich noch einmal.“ |
| Geprüfter Start (`docker.container.start`) | hält `jobs.run` | gegenseitig ausgeschlossen |
| Start/Stop/Restart über den Proxy (Container ohne Label) | `handleDocker` prüft `LockedContainer` → durch `tryLockID(id)` in Schritt 7 | während des Entfernens `409 edit in progress`; danach `404` |
| Edit-/Create-Vorschau mit offener Nonce für denselben Container bzw. Namen | Edit-`apply` liest Revision neu (`404`/`conflict`); Create-`apply` prüft `name_in_use` erneut | kein Konflikt: Die Create-Vorschau hätte den belegten Namen schon abgelehnt; nach dem Entfernen ist der Name frei und eine **neue** Vorschau nötig |
| Image-Pull | eigene Sperre `pulls.run`, ändert keine Container; Entfernen löscht kein Image | keine Wechselwirkung |
| Aufräumlauf vs. entfernte Sicherung | Listeneintrag entfernt (RM-9) oder `404` → `already_gone` | konsistent |
| Aufräumlauf vs. entfernte `newId` | Bedingung 4 → `kept_orphan` | gewollt, Warnung `backup_becomes_orphan` |

**`tryLockID` (RM-8):** neue Methode neben `lockIDs`/`unlockIDs`. Sie erweitert die Bedeutung der Sperrmenge `ids` („volle IDs, für die ändernde Operationen verweigert werden“) um die Dauer einer Entfernung, ohne eine von einem Job oder Journal gesetzte Sperre derselben ID je freizugeben. Kein neuer Mechanismus.

## 8. Zeitbudget und Timeouts

| Phase | Timeout |
|---|---|
| **preview gesamt** (`RemovePreviewBudget`, ein Kontext für alle Schritte, RM-5) | **13 s** |
| darin: `supported()` + Inspect | je 5 s |
| darin: `LockedContainer`-Inspect (nur bei offenem Job/Journal) | 5 s (bestehend), aus dem Gesamtbudget |
| darin: Containerliste | 3 s |
| darin: `?size=true` | Rest des Budgets; nach Timeout 60 s für diese ID ausgesetzt (RM-15) |
| remove: `LockedContainer`-Inspect | 5 s |
| remove: `supported()` + Inspect | ≤ 8 s |
| remove: `DELETE` | 30 s, entkoppelt |
| remove: Nachprüfung bei Timeout | 5 s, entkoppelt |
| remove: Sicherungsliste lesen/schreiben | ≤ 1 s (lokal) |
| **remove gesamt** (`RemoveBudget`) | **≤ 49 s** |
| `dockpitd` Remove-Handler | Gesamtfrist **58 s ab Request** (Server-Feld `removeWait`); darin `ResolveID` ≤ 5 s |

Konstanten in `dockeredit` analog `CheckedStartBudget`. Tests (RT-25):

- `RemovePreviewBudget` (13 s) < 15 s Timeout des Edit-Helper-Clients in `dockpitd`.
- `5 s (ResolveID) + RemoveBudget + 2 s Reserve` ≤ 58 s Handler-Frist < 60 s `ServerWriteTimeout` des Helpers.
- Die neue Client-Methode `RemoveContainer` nutzt einen 55-s-Client (§10); `RemoveBudget` < 55 s.

Die 30 s für `DELETE` sind ein Schätzwert. **RM-12:** Misst die VM bei 5 GiB beschreibbarer Schicht auf HDD mehr als 20 s für `DELETE`, wird `remove` **vor dem Release** zum Job wie `apply` umgebaut (Spec-Nachtrag nötig).

## 9. Fehlercodes und Meldungen

**Feste Whitelist (RM-6).** `publicEditError` in `dockpitd` lässt für die Remove-Routen nur diese Paare aus Status und Code durch. Jede andere Kombination vom Helper wird zu `502 docker_error`. `state` wird nur mit einem Wert aus {`running`, `paused`, `restarting`, `removing`} weitergegeben, sonst weggelassen. `violations` nur bei `422 remove_refused` und nur mit Codes `compose_managed`/`swarm_managed` und `project` nach RM-4.

| HTTP | Code | Bedeutung | Meldung (Entwurf, Feinschliff Jelena) |
|---|---|---|---|
| 400 | `bad_request` (`dockpitd`) / `invalid_input` | Pfad oder Body ungültig | „Ungültige Anfrage.“ |
| 403 | `elevation_required` | kein Verwaltungszugriff | Erhöhungsdialog |
| 403 | `denied` | Nonce abgelaufen, verbraucht, fremd oder Name falsch | „Bestätigung ungültig oder abgelaufen. Lade die Vorschau neu.“ |
| 404 | `not_found` | Container unbekannt oder schon entfernt | „Container existiert nicht mehr.“ |
| 409 | `container_not_stopped` (+ `state`) | `running`, `paused`, `restarting`, `removing` | „Stoppe den Container zuerst. Nur gestoppte Container können entfernt werden.“ (`paused`: „Setze den Container zuerst fort und stoppe ihn.“) |
| 409 | `edit_in_progress` | Container durch Job oder offenes Journal gesperrt | „Der Container wird gerade bearbeitet oder wiederhergestellt.“ |
| 409 | `busy` | Job-Sperre belegt oder Journal unlesbar, `Retry-After: 2` | „Gerade läuft eine andere Container-Aktion. Versuche es gleich noch einmal.“ |
| 409 | `conflict` | Fingerabdruck weicht ab oder Docker meldet `409` | „Der Container hat sich seit der Vorschau verändert. Lade die Vorschau neu.“ |
| 422 | `remove_refused` (+ `violations`: `compose_managed` ggf. mit `project`, `swarm_managed`) | Stack-/Swarm-Container | „Dieser Container gehört zum Stack „{project}“. Entferne ihn über den Stack.“ (ohne `project`: „… gehört zu einem Compose-Stack …“) |
| 422 | `remove_unsupported` | Docker-API < 1.44 oder Inspect unbrauchbar | „Entfernen ist mit dieser Docker-Version nicht möglich.“ |
| 429 | `rate_limited`, `too_many_confirmations` | Vorschau-Limit, offene Nonces; `Retry-After: 2` | „Zu viele Vorschauen. Warte kurz.“ |
| 502 | `docker_error` | Docker `400`/`500`, unbekannte Helper-Antwort | „Docker konnte den Container nicht entfernen. Details stehen im Helper-Protokoll.“ |
| 502 | `helper_unavailable` | Socket | bestehend |
| 503 | `docker_unavailable` | Docker-Socket nicht erreichbar | bestehend |
| 503 | `remove_unavailable` | Edit-Modul aus (Policy ungültig, Zustandsverzeichnis fehlt) | „Entfernen ist derzeit nicht verfügbar. Details stehen im Helper-Protokoll.“ |
| 504 | `remove_timeout` | Ausgang nach Timeout unklar oder Entfernung läuft noch | „Docker braucht länger als erwartet. Lade die Liste neu, um das Ergebnis zu sehen.“ |
| 500 | `internal` | Programmfehler | bestehend |

Docker-Rohtexte (`ErrorResponse.message`) nur im Helper-Log, gekürzt auf 512 Byte, Steuerzeichen und Nicht-ASCII als `?` (wie Pull-Spec §6.4).

Warnungstexte (§4.1):

| Code | Text |
|---|---|
| `writable_layer_lost` | „Dateien, die im Container außerhalb von Volumes gespeichert wurden ({Größe}), gehen verloren.“ |
| `writable_layer_unknown` | „Ob im Container Dateien außerhalb von Volumes liegen, ließ sich nicht ermitteln.“ |
| `anonymous_volumes_orphaned` | „Anonyme Volumes bleiben erhalten, gehören danach aber zu keinem Container mehr. Achtung: `docker volume prune` und `docker system prune --volumes` löschen solche Volumes.“ (RM-11) |
| `network_dependents` | „Diese Container nutzen das Netzwerk dieses Containers und starten danach nicht mehr: {Namen}.“ |
| `dependents_unknown` | „Abhängige Container ließen sich nicht prüfen.“ |
| `backup_becomes_orphan` | „Zu diesem Container gibt es die Sicherung „{backupName}“. Sie wird danach nicht mehr automatisch entfernt.“ |
| `is_backup` | „Dies ist eine Dockpit-Sicherung von „{originalName}“ (automatisch entfernt am {keepUntil}).“ |
| `restart_policy_set` | „Der Container hat eine Neustart-Richtlinie. Nach dem Entfernen startet er auch beim Booten nicht mehr.“ |

## 10. `dockpitd`: öffentliche API

| Route | Stufe | Weiterleitung |
|---|---|---|
| `POST /api/docker/containers/{id}/remove/preview` | Verwaltungszugriff + CSRF + Origin, kein Body (nicht leer → `400 bad_request`, RM-16) | `preview` |
| `POST /api/docker/containers/{id}/remove` | Verwaltungszugriff + CSRF + Origin, `Content-Type: application/json`, Body ≤ 1 KiB `{confirmNonce, confirmName}` | `remove` |

- Registrierung über `registerEditRoutes` mit `editRoute("remove_preview", …)` bzw. `editRoute("remove", …)` (Audit-Korrelation, `RequireElevated` mit Verlängerung, da ändernd). Ist `s.edit == nil`, antwortet `editRoute` für diese beiden Routen `503 remove_unavailable` (RM-13), nicht `edit_unsupported`.
- `{id}`: `containerIDRe`, Auflösung zur vollen ID über `ResolveID` wie `editTarget`, mit eigener Frist ≤ 5 s. Der Helper bekommt nur die volle ID.
- **Client (RM-6):** eigene Methode `helperapi.Client.RemoveContainer(ctx, token, id, req)` auf einem 55-s-Client; erwartet bei Erfolg `204` **ohne** Body. Der Remove-Handler setzt eine Gesamtfrist von 58 s ab Request (RM-5). `preview` nutzt den bestehenden 15-s-Edit-Client.
- **Mux:** `{id}/remove` und `{id}/remove/preview` überschneiden sich nicht mit `{id}/start|stop|restart`, `{id}/edit/…` und `create/preview|apply` (unterschiedliche Segmentzahl bzw. Literal). Gregor sichert das mit einem Registrierungstest (ServeMux-Panik bei Konflikt).
- Body wird neu serialisiert weitergeleitet; die Nonce wird in `dockpitd` weder gespeichert noch protokolliert.
- **Projektion der Vorschau mit Prüfung (RM-10):** `dockpitd` übernimmt nur die Felder aus §4.1 und prüft sie; jede Abweichung → `502 docker_error` (Details nur im Log):
  - `id`, `networks[].id`: `^[a-f0-9]{64}$`; `id` muss der aufgelösten ID entsprechen;
  - `imageId`: `^sha256:[a-f0-9]{64}$` oder leer;
  - `name`, `confirmName`, `dependents[]`: Docker-Namensregel `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`; `confirmName == name`;
  - `warnings[]`: nur Codes aus der festen Menge in §4.1;
  - `calls`: genau ein Eintrag, exakt `^DELETE /v1\.44/containers/<id>\?force=false&v=false$` mit der aufgelösten ID;
  - Pfade (`bindMounts[].source/target`, Volume-Ziele): gültiges UTF-8, ≤ 4096 Byte, keine Steuerzeichen;
  - `project` (in `violations`): Regel aus RM-4, sonst Feld weglassen;
  - Listen ≤ 256 Einträge, `Cache-Control: no-store`, Body nie geloggt.
  - `orphanedBackup`: ≤ 84 Zeichen und `dockerNameRe`, sonst leer.
- Ein `403` vom Helper mit `elevation_required` ruft `RejectElevation` (wie `containerAction`).
- Fehler laufen durch die Whitelist aus §9 (RM-6).
- **Mux-`404` vom Helper** (Route fehlt, z. B. älterer Helper) → `503 remove_unavailable`.
- **Frist abgelaufen (RC-4):** Die Frist ist das Server-Feld `removeWait` (Standard 58 s). Läuft sie ab, antwortet `dockpitd` `504 remove_timeout`, Audit `timeout` mit Note `outcome_unknown`.
- **Erfolgs-Audit bei `204` (Abweichung Gregor, von Elena akzeptiert):** Weil `204` keinen Body hat, liefert der Helper das Audit-Ereignis im Header `X-Dockpit-Edit-Audit-Event`, und zwar nur, wenn die Anfrage `X-Dockpit-Edit-Audit: 1` trägt.
  - Kodierung base64url **ohne Padding** über das JSON-Ereignis; Ereignis ≤ 32 KiB (`MaxAuditEventBytes`), Header ≤ 64 KiB.
  - `dockpitd` prüft die Headerlänge **vor** dem Dekodieren, übernimmt `User`, `Operation` und `ContainerID` **nicht** aus dem Ereignis (die kommen aus Sitzung, Route und aufgelöster ID), wendet `Bound()` erneut an und reicht den Header **nie** an den Browser weiter.
  - Helper-Client: `MaxResponseHeaderBytes` 128 KiB (RC-2).

`API.md` (Lukas): Abschnitt „Einzelcontainer entfernen“ mit Routen, Antwortschema, Warnungen, Fehlertabelle; Übersichtstabelle ergänzen.

## 11. Audit

Helper (`EditAudit`-Senke, `AuditEvent.Kind = "remove"`), Ereignisnamen `helper_docker_remove_preview`, `helper_docker_remove_start` und `helper_docker_remove`; `dockpitd` (`audit.Edit`) nur `docker_remove_preview` und `docker_remove` (Ende), **kein** `docker_remove_start` (RM-2).

**Namensbildung (RM-13):** `opKind` liefert für `remove_preview`, `remove_start` und `remove` den Kind `remove`; `editEventName` nimmt diese Operationen (wie `create_*` und `checked_start`) ohne `edit_`-Präfix. Ein Regressionstest stellt sicher, dass alle bestehenden Ereignisnamen (`docker_edit_*`, `docker_create_*`, `docker_checked_start`, `helper_docker_*`) unverändert bleiben.

| Feld | Inhalt | Helper | `dockpitd` |
|---|---|---|---|
| Zeit, Benutzer, Request-ID | wie bisher | ja | ja |
| `container`, `name` | volle ID, Name | ja | ja |
| `image_old`, `image_id_old` | `Config.Image`, Image-ID | ja | ja |
| `outcome` | preview: `success`, `denied`, `invalid`, `rate_limited`, `locked`, `not_stopped`, `refused`, `unsupported`, `unavailable`, `busy`, `failed`. remove_start: `started`. remove: zusätzlich `removed`, `already_gone`, `conflict`, `timeout`, `docker_error` | ja | ja (ohne `started`) |
| `codes` | Befunde (`compose_managed`, `swarm_managed`, `state_<status>` nur aus dem festen Katalog `created`, `running`, `paused`, `restarting`, `removing`, `exited`, `dead`, sonst `state_other`, RC-8) und Warnungen aus §4.1; **nie** der Compose-Projektname (RM-4) | ja | ja |
| `mounts` | strukturiert (RM-17): Liste `{kind, source, target}` mit `kind` ∈ {`bind`, `volume`, `anon`}, `source` = Host-Pfad bzw. Volume-Name; begrenzt wie `paths` durch `Bound()` (Anzahl, Länge, Zeilenbudget, `truncated`) | ja (preview, remove_start, remove) | ja |
| `note` | `name_mismatch`, `docker_conflict`, `verified_after_timeout`, `removal_in_progress`, `outcome_unknown`, `backup_list_stale` | ja | ja |
| `backup` | `backupName`, wenn `is_backup` | ja | – |
| `duration_ms`, `step` | Dauer, fehlgeschlagener Schritt | ja | – |
| **Nie** | Env-/Labelwerte, `Cmd`, Nonce, Token, Docker-Rohtexte, eingetippter Name | – | – |

`remove_start` wird **synchron** geschrieben (Senke kehrt erst nach dem Schreiben zurück), damit es bei einem Absturz während `DELETE` vorliegt. Bei `invalid` geht nie die Roh-Eingabe ins Audit. Bei `denied` wegen falschem Namen nur `note=name_mismatch`.

## 12. Frontend (Kilian, Isabel, Jelena)

- **Einstieg:** Containerliste (Zeilenmenü „Entfernen…“) und Bearbeiten-Seite (Bereich „Gefahrenzone“ am Ende). Nur bei `exited`/`created`/`dead` aktiv; sonst deaktiviert mit Hinweis „Nur gestoppte Container können entfernt werden.“ Compose-/Swarm-Container: deaktiviert mit Hinweis auf den Stack (die Liste kennt die Labels bereits über den Proxy; maßgeblich bleibt der Helper).
- **Ohne Verwaltungszugriff:** Klick öffnet zuerst den Erhöhungsdialog.
- **Dialog** (`role="alertdialog"`, Fokus auf dem Namensfeld, `aria-describedby` auf die Zusammenfassung):
  - Kopf: Name, Image, Zustand, angelegt am, beendet am / Exit-Code.
  - **„Bleibt erhalten“:** benannte Volumes, anonyme Volumes (als „verwaist“ markiert, mit Prune-Hinweis aus RM-11), Bind-Quellen (Host-Pfad → Container-Pfad), Image, Netzwerke. Fester Hinweis: **„Volumes und Daten in Host-Ordnern bleiben erhalten.“**
  - **„Geht verloren“:** Container-Konfiguration, Dateien in der Container-Schicht mit Größe.
  - Warnungen aus `warnings[]` mit Texten aus §9.
  - Befehlsvorschau: `calls[0]` als Monospace-Text (aufklappbar, Standard eingeklappt).
  - Namenseingabe: „Gib zur Bestätigung den Namen ein: **{confirmName}**“. Button „Endgültig entfernen“ erst aktiv bei byte-genauer Übereinstimmung (kein Trimmen, keine Groß-/Kleinschreibungs-Toleranz).
  - Ablauf: Restzeit der Nonce aus `expiresAt`; nach Ablauf Button deaktiviert und „Vorschau neu laden“.
- **Nach Erfolg:** Dialog schließt, Meldung „Container „{name}“ wurde entfernt. Volumes bleiben erhalten.“, Liste neu laden; von der Bearbeiten-Seite zurück zur Liste.
- **Fehler:** `denied`/`conflict` → Vorschau automatisch neu laden mit Hinweis; `busy` → Hinweis mit erneutem Versuch nach `Retry-After`; `remove_timeout` → Liste neu laden und Hinweis; `container_not_stopped` → Hinweis „Stoppe den Container zuerst“ mit Aktion „Stoppen“ (eigener Klick, kein automatisches Stoppen); `remove_refused` → Projektname nur als Text gebunden (RM-4).
- Formular kompakt wie Unraid (Label-Spalte, schmale Felder). Kein `[innerHTML]`, alle Pfade und Namen als Text gebunden.

## 13. Unit, Packaging, Doku

- **Unit:** keine Änderung. Keine neuen Capabilities, keine neuen `ReadWritePaths` (`backups.json` liegt im bestehenden `StateDirectory=dockpit-helper`), `RestrictAddressFamilies` unverändert. `systemd-analyze security dockpit-helper` bleibt beim bisherigen Wert (4,5); nach Umsetzung bestätigen.
- **Policy:** kein neuer Schlüssel in `container-policy.json`.
- **`INSTALL.md` (Lukas):** Entfernen nur gestoppter Container; Volumes, Bind-Quellen, Images und Netzwerke bleiben; verwaiste anonyme Volumes mit `docker volume ls -f dangling=true` finden; **Warnung (RM-11):** `docker volume prune` und `docker system prune --volumes` löschen unbenutzte anonyme Volumes und damit deren Daten; Compose-/Swarm-Container werden nicht entfernt; `VolumesFrom`/Links werden nicht geprüft; Entfernen ist bei ungültiger Policy aus.
- **`API.md`**, **`FRONTEND.md`**, **`ROADMAP.md`** (Phase C; RM-18 inzwischen im eigenen Edit-PR erledigt) durch Lukas nach Umsetzung.

## 14. Sicherheitsabwägung

| Bedrohung | Gegenmaßnahme |
|---|---|
| Kompromittiertes `dockpitd` löscht Daten | Fest `force=false&v=false` aus `removeCall`, eigene Engine-Methode ohne Parameter; nur gestoppte Container; Volumes, Binds, Images bleiben. Verbleibender Verlust: Container-Konfiguration und beschreibbare Schicht. Erfordert Erhöhung (PAM-Passwort, Admin-Gruppe) und Vorschau/Nonce. |
| Entfernen eines laufenden Dienstes | Zustandsprüfung in preview und remove, `force=false` als letzte Schicht (Docker `409`) |
| Bestätigung für Container A, Entfernen von B (Name wiederverwendet, ID-Verwechslung) | Nonce an volle ID + Fingerabdruck inkl. `Created`, `Name`; nur volle IDs im Helper |
| TOCTOU zwischen Vorschau und Entfernen | frischer Inspect + Fingerabdruck unter Job-Sperre, `tryLockID` sperrt Dockpit-Starts, `force=false` gegen CLI-Starts; Restfenster §6.3 (RM-E6) |
| Entfernen mitten in Edit/Create, Zerstören der einzigen Kopie bei Rollback/Recovery | Job-Sperre, Sperrmenge, Label-Sperre (fail closed), `stateBroken` → alles gesperrt |
| Nil-Dereferenz bei ausgeschaltetem Edit-Modul | `s.Edit != nil` direkt nach Schritt 0 (RM-1) |
| Absturz während `DELETE` unbemerkt | `remove_start` synchron vor dem Aufruf (RM-2) |
| Abweichung zwischen gezeigtem und ausgeführtem Befehl | eine Quelle `removeCall`, Golden-Test byte-genau (RM-3) |
| Wiederholung der Bestätigung (Replay) | Nonce einmalig, vor allen weiteren Prüfungen verbraucht, an Erhöhungs-Token gebunden |
| CSRF / fremde Origin | bestehende Middleware (CSRF-Token, `CrossOriginProtection`, `SameSite=Strict`) |
| Ressourcenverbrauch durch `?size=true` / Containerliste | `removeGate`, Gesamtbudget 13 s, Aussetzen nach Timeout (RM-15), Lesegrenzen §4 |
| Pfad-/Query-Injektion | nur volle Hex-ID, `checkID` unmittelbar vor URL-Bau (Ausnahme zu IP-4 begründet, §3), Query aus festen Werten |
| Log-/UI-Injektion über Docker-Texte oder Labelwerte | feste Codes, Whitelist in `dockpitd` (RM-6), Projektname nur nach Regel (RM-4), Projektion geprüft (RM-10), Rohtext nur bereinigt im Helper-Log |
| Informationsabfluss in der Vorschau | keine Env-/Labelwerte; Bind-Pfade nur für Admins mit Erhöhung, nie geöffnet oder aufgelöst (RM-E7) |
| Stack-Inkonsistenz | Compose/Swarm gesperrt, gemeinsame Erkennung (§5.2, RM-7) |
| Datenverlust durch späteres Prune | Warnung und `INSTALL.md`-Hinweis (RM-11) |

## 15. Testplan

Unit-Tests mit Fake-Engine, ohne Docker, ohne root, tabellengetrieben. Erwartung jeweils Status, Code, Audit-Ereignis/Outcome und ob `DELETE` aufgerufen wurde (mit Roh-URL). Testfälle heißen RT-n (RM-14), damit sie nicht mit den Auflagen RM-n verwechselt werden.

| # | Fall | Erwartung |
|---|---|---|
| RT-1 | Container `exited` mit benanntem, anonymem Volume und Bind | preview `200`, alle drei in `impact`, Warnung `anonymous_volumes_orphaned`; remove `204` ohne Body; Fake sah byte-genau `DELETE /v1.44/containers/<id>?force=false&v=false`; Audit `remove_start` vor dem Fake-Aufruf, danach `remove` `removed` |
| RT-2 | Zustand `running`, `paused`, `restarting`, `removing` | `409 container_not_stopped` mit `state`, Audit `not_stopped`, kein `DELETE` |
| RT-3 | `created`, `dead` | erlaubt |
| RT-4 | Label `com.docker.compose.project=media`; Wert leer; Wert `Media!`; `oneoff=True`; `com.docker.swarm.service.id`; `com.docker.swarm.task`; `com.docker.stack.namespace` | `422 remove_refused`; `compose_managed` mit `project` / ohne `project` (leer, ungültig) / mit; `swarm_managed`; Audit nur Code; kein `DELETE` |
| RT-5 | Container in Sperrmenge; Job-Label eines offenen Journals; Journal kaputt; `LockedContainer`-Inspect scheitert | `409 edit_in_progress`; `409 edit_in_progress`; `409 busy` für jeden Container; `409 edit_in_progress` |
| RT-6 | `jobs.run` belegt (Edit-Job, Aufräumlauf, geprüfter Start) | remove `409 busy` mit `Retry-After`, Nonce verbraucht |
| RT-7 | Nonce: abgelaufen (Fake-Uhr 2 min + 1 s), anderer Benutzer, anderes Token, Edit-Nonce, Create-Nonce, andere ID, zweite Verwendung | `403 denied`, kein `DELETE`; Nonce ist danach weg |
| RT-8 | `confirmName` mit Leerzeichen, anderer Groß-/Kleinschreibung, mit führendem `/` | `403 denied`, Audit-Note `name_mismatch`, kein Rohtext im Audit |
| RT-9 | Zwischen preview und remove: gestartet+gestoppt (`StartedAt` neu), umbenannt, entfernt und gleichnamig neu angelegt | `409 conflict`; `409 conflict`; `404 not_found` (`already_gone`) |
| RT-10 | Docker-`DELETE` antwortet `409` (Fake simuliert CLI-Start) | `409 conflict`, Note `docker_conflict` |
| RT-11 | `DELETE` hängt (Fake-Uhr > 30 s), Nachprüfung `404` / `removing` / besteht / Fehler | `204` mit `verified_after_timeout` / `504` `removal_in_progress` / `504` / `504 outcome_unknown` |
| RT-12 | Client bricht während `DELETE` ab | `DELETE` läuft weiter (entkoppelter Kontext), End-Audit wird geschrieben |
| RT-13 | Sicherungscontainer aus `backups.json` | Warnung `is_backup`; nach `204` nur dieser Eintrag entfernt, frisch gelesen (Liste zwischen preview und remove durch Fake geändert → Änderung bleibt erhalten); Lesefehler → keine Schreiboperation, Note `backup_list_stale`; Schreibfehler → `204`, Note `backup_list_stale` |
| RT-14 | `newId` einer Sicherung | Warnung `backup_becomes_orphan`; Listeneintrag unverändert |
| RT-15 | Abhängiger Container mit `NetworkMode=container:<id>` und `container:<name>`; Liste > 4096 Einträge | `network_dependents` mit Namen; `dependents_unknown` |
| RT-16 | `?size=true` hängt; zweite Vorschau derselben ID innerhalb 60 s | erste `200` innerhalb 13 s, `writableLayerBytes: null`, `writable_layer_unknown`; zweite ohne `?size=true`-Aufruf (RM-15) |
| RT-17 | `s.Edit == nil`: preview ohne Body; remove mit gültigem Body und Nonce-Format | `503 remove_unavailable` in Helper und `dockpitd`, ohne Panik, kein Body gelesen, keine Nonce berührt (RM-1) |
| RT-18 | API 1.41 | `422 remove_unsupported` |
| RT-19 | Body in preview nicht leer (Helper und `dockpitd`); remove mit Zusatzfeld `force`, `v`, `volumes`; > 1 KiB; falscher Content-Type | `400` / `400` / `400` / `415` |
| RT-20 | 7. Vorschau in einer Minute; 2 parallele Vorschauen desselben Benutzers | `429 rate_limited` |
| RT-21 | Pfad-ID: Name, Kurz-ID, Großbuchstaben, 65 Zeichen | Helper `404` ohne Docker-Aufruf; `dockpitd` löst Namen/Präfix auf |
| RT-22 | Während `remove` (Fake blockiert in `DELETE`): Proxy-`start` derselben ID | `409 edit in progress` |
| RT-23 | Golden (RM-3): `calls[0]` aus preview byte-genau gleich der Roh-URL, die die Fake-Engine bei remove empfängt (mit Methode); kein Pfad dieser Operation ruft `ContainerRemove(…, true)` | – |
| RT-24 | `dockpitd`: `204`-Antwort ohne `X-Dockpit-Edit-Audit-Event` und `X-Dockpit-Edit-Audit` (RC-3, `TestRemoveRoutesFlow`); Mux-Registrierung ohne Konflikt; Projektion (RM-10) mit manipulierter Helper-Antwort je Feld (falsche ID, `calls` mit `v=true`, unbekannte Warnung, Name mit `/`, Pfad mit NUL, 5000-Byte-Pfad, `project` mit Großbuchstaben) → `502 docker_error`; Whitelist (RM-6): unbekannter Code, `state=exited`, `violations` bei `409` → `502` bzw. Feld entfernt; `Cache-Control: no-store`; Body nicht im Log | – |
| RT-25 | Budget-Konstanten (RM-5): `RemovePreviewBudget` < 15 s; `5 s + RemoveBudget + 2 s` ≤ 58 s < 60 s; `RemoveBudget` < 55 s | – |
| RT-26 | Crash-Seam nach `remove_start` (RM-2): Test-Hook beendet die Operation vor `DELETE` | Audit enthält `remove_start` ohne `remove`; kein `DELETE`; Sperren nach Neustart des Services frei |
| RT-27 | Audit-Namen (RM-13): `remove_preview`, `remove_start`, `remove` → `helper_docker_remove_*`, `docker_remove_*`, `kind=remove`; Regression aller bestehenden Namen; `dockpitd` schreibt kein `docker_remove_start` | – |
| RT-28 | `tryLockID` (RM-8): ID schon durch Job gesperrt → `false`, nach Ende der Entfernung bleibt die Job-Sperre bestehen; Panik im Fake während `DELETE` → eigene ID-Sperre und Job-Sperre frei | – |
| RT-29 | `mounts` im Audit (RM-17): strukturiert, begrenzt durch `Bound()`, `truncated` bei Überlauf | – |
| RT-30 | `StackManaged` gemeinsam (RM-7): dieselbe Tabelle wie RT-4 direkt gegen die Funktion | – |

**Race (`go test -race`):** zwei parallele `remove` mit derselben Nonce → genau einer erreicht `Take` erfolgreich; `remove` parallel zu Edit-`apply`, Aufräumlauf und `CheckedStart` auf derselben ID → nie zwei Docker-Schreibaufrufe gleichzeitig, kein `DELETE` auf gesperrte IDs; zwei `tryLockID` auf dieselbe ID → genau einer erhält sie.

**Fuzz:** `ParseRemoveInspect` (beliebiges JSON bis 4 MiB, nie Panik, Fingerabdruck deterministisch und unabhängig von Schlüssel- und Mount-Reihenfolge), `StackManaged` und Projektnamensregel, Abhängigkeitserkennung aus `NetworkMode`, `DecodeApply` (bestehend, mit Kind `remove` erweitern), Projektion in `dockpitd` (RM-10), Pfad-ID-Validierung in Helper und `dockpitd`.

**Frontend (Vitest, Finn/Kilian):** Button nur bei gestopptem Zustand aktiv; Bestätigen erst bei exaktem Namen; Ablauf der Nonce deaktiviert den Button; `conflict`/`denied` → Vorschau neu; Warnungen und „Volumes bleiben erhalten“ immer sichtbar; Projektname als Text; keine Werte über `[innerHTML]`.

**Integration (Debian-13-VM, Docker CE und `docker.io` 26.1; nicht auf dem Entwicklerrechner):**

- Container mit benanntem Volume, anonymem Volume und Bind entfernen → `docker volume ls` vorher/nachher (beide Volumes da, anonymes `dangling`), Bind-Quelle unverändert, Image vorhanden.
- Zwischen Vorschau und Bestätigung `docker start` auf der Konsole → `conflict`.
- Rennen erzwingen: `docker start` unmittelbar vor `DELETE` (Haltepunkt per Test-Build) → Docker `409`, Container läuft weiter.
- `paused`- und `restarting`-Container (Restart-Policy mit sofort endendem Befehl) → abgelehnt.
- `dead`-Zustand ist schwer herzustellen; falls möglich (z. B. blockiertes Unmount), Verhalten von `DELETE` ohne `force` dokumentieren.
- Abhängiger Container mit `--network container:<ziel>`: Entfernen des gestoppten Ziels gelingt? Verhalten des abhängigen Containers beim nächsten Start festhalten (§5.4).
- **RM-12:** Dauer von `DELETE` bei 5 GiB beschreibbarer Schicht auf HDD messen, overlay2 und containerd-Store. Über 20 s → vor dem Release Umbau zum Job.
- `systemctl kill -s KILL dockpit-helper` während `DELETE` → Container danach entweder vorhanden oder weg, Audit zeigt `remove_start` ohne Ende, Dockpit ohne offenen Zustand.
- Compose-Container aus einem Test-Stack und `compose run`-Rest → `remove_refused`.
- Sicherung nach Edit mit `keepBackup=true` manuell entfernen → Liste ohne Eintrag, nächster Aufräumlauf ohne Fehler.
- `systemd-analyze security dockpit-helper` unverändert.
- Debian 12 mit `docker.io` 20.10 → `remove_unsupported`; Debian 12 mit Docker CE → wie Debian 13.

## 16. Eckpunkte des Nutzers (2026-11-28, verbindlich)

Zweistufig: preview (Nonce, Name, Image, Zustand, betroffene Mounts/benannte Volumes/Netzwerke als Info, genaue Docker-Anfrage als Befehlsvorschau) → remove mit Nonce + `confirmName`. Docker-API `DELETE /containers/{id}` mit `v=false` und `force=false`, Volumes nie, kein Force. Nur gestoppte Container (`exited`/`created`/`dead`), sonst definierter Fehlercode. Kein Entfernen während Edit-/Create-Transaktion oder mit offenem Journal; Wechselwirkung mit Image-Pull und geprüftem Start betrachtet. Verwaltungszugriff, Rate-Limit, Audit in Helper und `dockpitd`. Neue feste Helper-Operationen, strikte Validierung, keine Shell. Öffentliche Routen mit CSRF/Origin. Sonderfälle Compose, Dockpit selbst, Nonce-Ablauf, TOCTOU, Namenswiederverwendung festgelegt. Frontend: Aktion in Liste/Bearbeiten, Dialog mit Vorschau, Namenseingabe, Hinweis „Volumes bleiben erhalten“.

## 17. Entscheidungen (Elena, 2026-11-28)

Alle Fragen RM-E1 bis RM-E11 sind **entschieden**.

| # | Frage | Entscheidung |
|---|---|---|
| RM-E1 | Compose-/Swarm-Container sperren oder mit Warnung erlauben? | **sperren**, auch `com.docker.compose.oneoff=True` (§5.2) |
| RM-E2 | Entfernen bei ausgeschaltetem Edit-Modul? | **`503 remove_unavailable`, fail closed**, geprüft direkt nach Schritt 0 (RM-1) |
| RM-E3 | Offene Journal-Einträge: nur Betroffene sperren oder alles? | **nur betroffene IDs/Labels**; `stateBroken` → `busy` für alle; `LockedContainer` fail closed; alle ändernden Schritte unter `jobs.run` (§7) |
| RM-E4 | Journal / Audit-Start? | kein Journal; **`remove_start` Pflicht** (RM-2, §6.3 Schritt 10, §11) |
| RM-E5 | `dead` ohne `force`? | **zulassen** |
| RM-E6 | Restfenster CLI-Start+Stopp zwischen Fingerabdruck und `DELETE` | **akzeptiert** (§6.3) |
| RM-E7 | Bind-Quellpfade in Vorschau und Audit | **ja**; nie öffnen, nie auflösen, Begrenzung über `Bound()` (§4.1, §11) |
| RM-E8 | `newId` einer Sicherung entfernen | **nur warnen** (`backup_becomes_orphan`) |
| RM-E9 | Synchron oder Job? | **synchron**, unter Vorbehalt der VM-Messung RM-12 (§8) |
| RM-E10 | Rate-Limits | **bleiben** (§4) |
| RM-E11 | `backups.json` direkt bereinigen | **ja, sofort**, nach den Regeln RM-9 (§5.3) |

## 18. Freigabe und Auflagen

**Freigabevermerk:** Elena, 2026-11-28: **freigegeben mit Auflagen.** MUSS RM-1 bis RM-6, SOLL RM-7 bis RM-13 und KANN RM-14 bis RM-17 sind eingearbeitet. RM-18 ist im eigenen Edit-PR erledigt (`cff0a9a`, `f0e2e28`; Elena 2026-11-30: freigegeben mit Auflagen SOLL-1–3 und KANN-1–3, alle geschlossen, Nachprüfung ohne neue Befunde).

| # | Stufe | Auflage | Eingearbeitet in | Status |
|---|---|---|---|---|
| RM-1 | MUSS | `s.Edit != nil` → `503 remove_unavailable` direkt nach Schritt 0, vor Body/Gate/Nonce; `stateBroken()` bleibt nach `Take` | §4, §5.1 Schritt 1, §6.3 Schritte 1 und 5, RT-17 | eingearbeitet |
| RM-2 | MUSS | Synchrones Audit `helper_docker_remove_start` unmittelbar vor `DELETE` (Benutzer, Container, Name, `image_old`, `image_id_old`, Mounts, Codes); End-Ereignis wie geplant; `dockpitd` nur Ende; Crash-Seam-Test | §2, §6.3 Schritt 10, §11, RT-1, RT-26 | eingearbeitet |
| RM-3 | MUSS | `removeCall(id)` als einzige Quelle für Engine-Aufruf und `calls[0]`, Query sortiert `?force=false&v=false`; Golden-Test byte-genau | §2, §3, §4.1, RT-23 | eingearbeitet |
| RM-4 | MUSS | `project` nur bei `^[a-z0-9][a-z0-9_-]{0,62}$`, sonst weglassen (Ablehnung bleibt); `dockpitd` prüft erneut; UI nur Text; Audit nur Code | §5.2, §9, §10, §11, §12, RT-4 | eingearbeitet |
| RM-5 | MUSS | `RemovePreviewBudget` = 13 s inkl. `LockedContainer`-Inspect, Größe aus dem Rest, Test < 15-s-Client; `dockpitd`-Remove-Handler 58 s ab Request, `ResolveID` ≤ 5 s; Test 5 s + `RemoveBudget` + Reserve < 60 s | §5.1, §8, §10, RT-25 | eingearbeitet |
| RM-6 | MUSS | Feste Whitelist Status+Code in `publicEditError`; `state` nur {running, paused, restarting, removing}; `violations` nur bei `422 remove_refused`; sonst `502 docker_error`; Audit-Ergebnisse `not_stopped`, `refused`, `locked`, `unsupported`, `unavailable`, `timeout`; eigene Client-Methode `RemoveContainer` (55 s, `204` ohne Body) | §9, §10, §11, RT-24 | eingearbeitet |
| RM-7 | SOLL | Gemeinsame Stack-Erkennung Edit/Remove: Präfix `com.docker.swarm.` + `com.docker.stack.namespace`; Compose: Schlüssel vorhanden reicht | §5.2, RT-4, RT-30 | eingearbeitet (Edit-Seite über RM-18 erledigt, `cff0a9a`) |
| RM-8 | SOLL | `tryLockID(id) bool` atomar unter `jobs.mu`, `defer` gibt nur Eigenes frei; Test Panik gibt Sperre frei | §6.3 Schritt 7, §7, RT-28, Race | eingearbeitet |
| RM-9 | SOLL | `backups.json`: unter `jobs.run`, frisch lesen, nur `backupId == id` byte-genau, atomar über `putBackups`; Lesefehler → nichts schreiben, `backup_list_stale`; `newId`-Einträge nie anfassen | §5.3, §6.3 Schritt 13, RT-13, RT-14 | eingearbeitet |
| RM-10 | SOLL | `dockpitd` validiert die Projektion (IDs, Image-ID, Namen, Warnungen, `calls[0]` exakt, Pfade UTF-8 ≤ 4096 B), sonst `502` | §10, RT-24, Fuzz | eingearbeitet |
| RM-11 | SOLL | Warnung `anonymous_volumes_orphaned` nennt `docker volume prune` / `system prune --volumes`; auch in `INSTALL.md` | §4.1, §9, §12, §13 | eingearbeitet (Text: Jelena) |
| RM-12 | SOLL | VM-Messung: `DELETE` bei 5 GiB auf HDD > 20 s → vor Release Job statt synchron | §8, §15 | offen bis VM-Messung |
| RM-13 | SOLL | `opKind`/`editEventName` → `docker_remove_*` / `helper_docker_remove_*`, `kind=remove`, bestehende Namen unverändert (Regressionstest); `editRoute` bei `s.edit == nil` → `503 remove_unavailable` | §10, §11, RT-27 | eingearbeitet |
| RM-14 | KANN | Testfälle zu RT-n umbenennen | §15 | eingearbeitet |
| RM-15 | KANN | Größenabfrage nach Timeout 60 s je ID aussetzen | §4, §8, RT-16 | eingearbeitet |
| RM-16 | KANN | `dockpitd` lehnt nicht leeren Preview-Body mit `400` ab | §4, §10, RT-19 | eingearbeitet |
| RM-17 | KANN | Mounts im Audit strukturiert `{kind, source, target}` | §11, RT-29 | eingearbeitet |
| RM-18 | KANN | Edit-Erkennung in `normalize.go:157` an `StackManaged` angleichen | §5.2 | erledigt (`cff0a9a`, `f0e2e28`) |
| – | – | Ausnahme zu IP-4: Pfadsegment per Verkettung, da ID vorher gegen `^[a-f0-9]{64}$` geprüft | §3 | benannt |

**Code-Review (Elena, 2026-11-28): freigegeben mit Auflagen RC-1 bis RC-8.**

| # | Stufe | Auflage | Fundstelle | Status |
|---|---|---|---|---|
| RC-1 | MUSS | Akzeptierte Abweichungen Gregors in der Spec nachtragen: `HostConfig.Binds`/`Mounts[].Source` nur zur Unterscheidung, nicht im Fingerabdruck; Vorschaufeld `orphanedBackup`; `removeCall` mit `(call, error)`; `ContainerListMax`, `ErrStatus` mit `ErrEngine`; Erfolgs-Audit im Header `X-Dockpit-Edit-Audit-Event`; Mux-`404` → `503`; ungültige Netzwerke weglassen; Docker nicht erreichbar → Audit `failed` | §3, §4.1, §5.1, §6.1, §10 | erledigt (diese Spec-Änderung) |
| RC-2 | SOLL vor Release | Helper-Client `MaxResponseHeaderBytes` 128 KiB für den Audit-Header | §10 | erledigt (`16f025f`) |
| RC-3 | SOLL vor Release | Regressionstest `TestRemoveRoutesFlow` in `backend/internal/api/remove_test.go`: Die `204`-Antwort von `dockpitd` enthält weder `X-Dockpit-Edit-Audit-Event` noch `X-Dockpit-Edit-Audit` (Header nie an den Browser) | §10, §15 | erledigt (`42b13a4`) |
| RC-4 | KANN | `dockpitd`-Frist (Server-Feld `removeWait`, Standard 58 s) abgelaufen → `504 remove_timeout`, Audit `timeout`, Note `outcome_unknown` | §8, §10 | erledigt (`42b13a4`) |
| RC-5 | KANN | `backend/internal/dockeredit/remove.go:644–649`: Netzwerke mit ungültigem Namen oder ungültiger ID fallen heute ohne Spur weg. Änderung: `s.log().Warn` mit der Anzahl, optional Vorschaufeld `networksOmitted` | §4.1 | erledigt (`45e49cc`) |
| RC-6 | KANN | Impact-Listen begrenzt (256 `MaxRemoveImpactList`, `dependents` 32 `MaxRemoveDependents`), Flags `…Truncated` je Liste in `impact` nur bei `true`; `dockpitd` prüft Flag und Grenze (sonst `502`) | §4.1 | erledigt (`45e49cc`, `42b13a4`) |
| RC-7 | KANN | Programmfehler vor dem Aufruf: Sentinel `ErrInvalidID` (mit `ErrEngine`) → Helper `500 internal` ohne Nachprüfung, `dockpitd` über Whitelist `502 docker_error` | §3, §6.3 | erledigt (`45e49cc`) |
| RC-8 | KANN | zusammen mit RM-18 (Angleichung der Edit-Erkennung); `StateCode` mit fester Zustandsliste, sonst `state_other` | §5.2, §11 | erledigt (`cff0a9a`, `f0e2e28`) |

**Restpunkte:** VM-Messungen (§15: Dauer von `DELETE` nach RM-12, Verhalten bei `NetworkMode=container:`, `dead`), Texte durch Jelena, Darstellung durch Isabel, Regel für ein künftiges Container-Deployment von Dockpit selbst (§5.3).

## Quellen

- Docker Engine API `ContainerDelete` (Parameter `v`, `force`, `link`; Antworten 204/400/404/409/500; Beispiel „You cannot remove a running container“): `moby/moby` `api/docs/v1.44.yaml`, über Context7 `/docker/docs` geprüft an `_vendor/github.com/moby/moby/api/docs/v1.56.yaml` und `v1.23.md` (abgerufen 2026-11-28).
- Go `net/url`: `Values.Encode` sortiert nach Schlüssel (daher `force` vor `v`).
- Bestehender Code: `backend/internal/dockeredit/{nonce.go,executor.go,start.go,engine_write.go,cleanup.go,normalize.go}`, `backend/internal/helperapi/{edit.go,startcheck.go,elevation.go}`, `backend/internal/api/{edit.go,api.go}`, `backend/internal/audit/audit.go`.
- `linux-standards` §1, §7, §9; `security-standards` §14.
