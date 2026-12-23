# Dockpit API

Alle Endpunkte liegen unter `/api/…`, sprechen JSON und sind **same-origin** (die Angular-App wird von `dockpitd` selbst ausgeliefert). Alles außerhalb von `/api/` ist die Web-Oberfläche (siehe [Auslieferung der Oberfläche](#auslieferung-der-oberfläche)).

## Grundregeln

### Zugriffsstufen

| Stufe | Bedeutung |
|---|---|
| **öffentlich** | ohne Anmeldung erreichbar |
| **Session** | gültiges Session-Cookie `dockpit_session` (`HttpOnly; Secure; SameSite=Strict`, Pfad `/`) |
| **Verwaltungszugriff** | Session **und** erhöhter Zugriff über `POST /api/auth/elevate` (gleitend 15 min, absolut höchstens 60 min ab Freischaltung) |

Ohne gültige Session antwortet **jeder** nicht öffentliche Pfad unter `/api/` mit `401 {"error":"unauthorized"}` – auch unbekannte Pfade (keine Routen-Aufzählung ohne Login).

### Schreibende Anfragen (POST)

- **CSRF:** Mit Session braucht jede nicht-GET-Anfrage den Header `X-CSRF-Token: <csrfToken>` (aus `login`/`me`/`elevate`). Fehlt er oder ist er falsch → `403 forbidden`.
- **Cross-Origin-Schutz:** Browser-Anfragen mit `Sec-Fetch-Site: cross-site|same-site` oder fremdem `Origin` werden abgewiesen (`403 forbidden`), auch für öffentliche Endpunkte.
- **JSON-Bodies:** `Content-Type: application/json` ist Pflicht (`415 unsupported_media_type`), höchstens 4 KiB, genau ein JSON-Wert, **unbekannte Felder sind ein Fehler** (`400 bad_request`). Die 4-KiB-Grenze gilt global für jede Anfrage, bevor Sitzung oder Verwaltungszugriff geprüft sind. Größere Bodies gibt es nur nach beiden Prüfungen: Bearbeiten/Anlegen-Vorschau (256 KiB), Stack speichern und prüfen (1600 KiB, siehe [Stacks](#stacks)) sowie Compose-Stacks registrieren und speichern (1600 KiB) und Variablen speichern (512 KiB, siehe [Stacks mit Docker Compose](#stacks-mit-docker-compose)). Außerdem nehmen die Routen der [Registry-Anmeldungen](#registry-anmeldungen) nach beiden Prüfungen bis zu 8 KiB an.
- POSTs ohne Body (logout, drop-elevation, Container-Aktionen) senden keinen Body.

### Fehlerformat

Jeder Fehler hat denselben Aufbau; das Frontend verzweigt **nur über den Code**, nie über Texte:

```json
{ "error": "<code>" }
```

Nur bei `invalid_input` gibt es zusätzlich eine anzeigbare Meldung: `{"error":"invalid_input","message":"Benutzername ist bereits vergeben"}`. Technische Details stehen ausschließlich im Server-Log; jede Antwort trägt den Header `X-Request-ID`, über den sich der Log-Eintrag finden lässt.

| Status | `error` | Bedeutung |
|---|---|---|
| 400 | `bad_request` | Ungültige Anfrage/Parameter (z. B. Benutzername, Container-ID, `every`) |
| 401 | `unauthorized` | Keine oder abgelaufene Session → zum Login |
| 401 | `invalid_credentials` | Login bzw. Erhöhung: Passwort falsch oder keine Berechtigung |
| 403 | `forbidden` | CSRF-Token/Origin-Prüfung fehlgeschlagen |
| 403 | `elevation_required` | Aktion braucht Verwaltungszugriff → Erhöhungsdialog |
| 403 | `invalid_setup_code` | Einrichtungscode falsch oder abgelaufen |
| 404 | `not_found` | Unbekannte Route, Datei oder Container |
| 405 | `method_not_allowed` | Falsche Methode (Header `Allow`) |
| 409 | `already_set_up` | Ersteinrichtung bereits erfolgt |
| 415 | `unsupported_media_type` | Body ist nicht `application/json` |
| 422 | `invalid_input` | Validierung fehlgeschlagen, siehe `message` |
| 429 | `rate_limited` | Zu viele Versuche, Header `Retry-After` (Sekunden) |
| 500 | `internal` | Interner Fehler |
| 502 | `docker_error` | Docker hat mit einem Fehler geantwortet |
| 502 | `helper_unavailable` | Root-Helper nicht erreichbar |
| 503 | `docker_unavailable` | Docker-Socket nicht erreichbar |
| 503 | `too_many_streams` | Stream-Limit erreicht (gesamt 32, je Session 4) |

### Rate-Limits (429)

- **Login:** je Client-IP (IPv6: je /64) harte Sperre für 15 min nach 5 Fehlversuchen. Je **Benutzername** keine Sperre, sondern wachsende Wartezeit ab dem 5. Fehlversuch (1 s, 2 s, 4 s … höchstens 30 s) – ein Angreifer kann den Administrator so nicht aussperren.
- **Erhöhung** (`elevate`): dieselben Regeln, getrennt vom Login gezählt.
- **Ersteinrichtung:** je IP 5 falsche Codes / 15 min.
- Ist der Helper nicht erreichbar (`502`), zählt der Versuch nicht.
- Antwort: `429 {"error":"rate_limited"}` mit `Retry-After: <Sekunden>` – die UI sollte die Wartezeit anzeigen.
- Hinter einem Reverse-Proxy zählt nur dann die echte Client-IP, wenn der Proxy über `-trusted-proxies` eingetragen ist (sonst gilt die Proxy-Adresse).

### Sicherheits-Header (alle Antworten)

`Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self' 'nonce-<N>'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Permissions-Policy` (Sensoren, Kamera, Mikrofon, Payment, USB … aus), `Cross-Origin-Opener-Policy: same-origin`, `X-Frame-Options: DENY`, `Strict-Transport-Security` nur bei TLS. API-Antworten: `Cache-Control: no-store`.

---

## Endpunkte – Übersicht

| Methode & Pfad | Zugriff | Zweck |
|---|---|---|
| `GET /api/health` | öffentlich | Lebenszeichen |
| `GET /api/setup/status` | öffentlich | Ist eine Ersteinrichtung nötig? |
| `POST /api/setup` | öffentlich (+ Einrichtungscode) | Ersten Administrator anlegen |
| `POST /api/auth/login` | öffentlich | Anmelden |
| `POST /api/auth/logout` | Session | Abmelden (beendet auch laufende Streams) |
| `GET /api/auth/me` | Session | Sitzungsinfo + CSRF-Token |
| `POST /api/auth/elevate` | Session | Verwaltungszugriff anfordern |
| `POST /api/auth/drop-elevation` | Session | Verwaltungszugriff abgeben |
| `GET /api/system/static` | Session | Host- und Hardware-Infos |
| `GET /api/system/stream` | Session | Echtzeit-Messwerte (SSE) |
| `GET /api/system/disks` | Session | Dateisysteme mit Belegung |
| `GET /api/system/drives` | Session | Laufwerke mit Belegung, Temperatur und SMART |
| `GET /api/docker/summary` | Session | Container-Zähler |
| `GET /api/docker/containers` | Session | Container-Liste |
| `GET /api/docker/containers/{id}/stats` | Session | Ressourcen-Snapshot eines Containers |
| `GET /api/docker/networks` | Session | Docker-Netzwerke mit Subnetzen (Auswahl im Bearbeitungsformular) |
| `GET /api/docker/updates` | Session (verlängert den Verwaltungszugriff nicht) | Update-Check: Status je Container ([Abschnitt](#update-check)) |
| `POST /api/docker/updates/check` | Verwaltungszugriff | Update-Check: Lauf starten |
| `POST /api/docker/updates/all/prepare` | Verwaltungszugriff | Alle aktualisieren: Liste erstellen ([Abschnitt](#alle-aktualisieren)) |
| `GET /api/docker/updates/all`, `GET …/all/{jobId}` | Verwaltungszugriff (ohne Verlängerung) | Alle aktualisieren: Status des Laufs |
| `POST /api/docker/updates/all/apply` | Verwaltungszugriff | Alle aktualisieren: gewählte Einheiten starten |
| `POST /api/docker/updates/all/{jobId}/cancel` | Verwaltungszugriff | Alle aktualisieren: Lauf abbrechen |
| `GET /api/settings` | Session (verlängert den Verwaltungszugriff nicht) | Einstellungen lesen ([Abschnitt](#einstellungen)) |
| `PUT /api/settings/updates` | Verwaltungszugriff | Intervall der Update-Prüfung setzen |
| `POST /api/docker/containers/{id}/update/preview` | Verwaltungszugriff | Update eines Einzelcontainers: Vorschau mit Nonce ([Abschnitt](#einzelcontainer-aktualisieren)) |
| `POST /api/docker/containers/{id}/update/apply` | Verwaltungszugriff | Update eines Einzelcontainers: Job starten |
| `POST /api/docker/containers/{id}/start` | Verwaltungszugriff | Container starten |
| `POST /api/docker/containers/{id}/stop` | Verwaltungszugriff | Container stoppen |
| `POST /api/docker/containers/{id}/restart` | Verwaltungszugriff | Container neu starten |
| `POST /api/docker/containers/create/preview` | Verwaltungszugriff | Einzelcontainer anlegen: Vorschau ([Abschnitt](#einzelcontainer-anlegen)) |
| `POST /api/docker/containers/create/apply` | Verwaltungszugriff | Einzelcontainer anlegen: als Job starten |
| `POST /api/docker/containers/{id}/remove/preview` | Verwaltungszugriff | Einzelcontainer entfernen: Vorschau mit Nonce ([Abschnitt](#einzelcontainer-entfernen)) |
| `POST /api/docker/containers/{id}/remove` | Verwaltungszugriff | Einzelcontainer entfernen: gestoppten Container entfernen, Volumes bleiben |
| `GET /api/docker/images/pull/config` | Verwaltungszugriff (ohne Verlängerung) | Image laden: freigegeben? Registries ([Abschnitt](#image-laden)) |
| `POST /api/docker/images/pull` | Verwaltungszugriff | Image laden: Job starten |
| `GET /api/docker/images/pull/{jobId}` | Verwaltungszugriff (ohne Verlängerung) | Image laden: Jobstatus |
| `GET /api/docker/images/pull/{jobId}/stream` | Verwaltungszugriff (ohne Verlängerung) | Image laden: Fortschritt (SSE) |
| `POST /api/docker/images/pull/{jobId}/cancel` | Verwaltungszugriff | Image laden: abbrechen |
| `GET /api/registries` | Verwaltungszugriff (ohne Verlängerung) | Registry-Anmeldungen: Liste ohne Tokens ([Abschnitt](#registry-anmeldungen)) |
| `PUT /api/registries/{registry}` | Verwaltungszugriff | Registry-Anmeldung speichern oder Token ersetzen |
| `DELETE /api/registries/{registry}` | Verwaltungszugriff | Registry-Anmeldung entfernen |
| `GET /api/docker/stacks` | Session | Stacks: Liste mit Dienststatus und nicht verwalteten Compose-Projekten ([Abschnitt](#stacks)) |
| `GET /api/docker/stacks/{name}/status` | Session | Stacks: Dienststatus eines Stacks |
| `GET /api/docker/stacks/{name}` | Verwaltungszugriff | Stacks: Entwurf (YAML) und Metadaten laden |
| `PUT /api/docker/stacks/{name}` | Verwaltungszugriff | Stacks: Entwurf anlegen oder speichern |
| `POST /api/docker/stacks/{name}/prepare` | Verwaltungszugriff | Stacks: Compose-Datei mit hochgeladenen Env-Dateien vorbereiten ([Abschnitt](#stacks)) |
| `POST /api/docker/stacks/{name}/import` | Verwaltungszugriff | Stacks: bestehendes Compose-Projekt übernehmen ([Abschnitt](#stacks)) |
| `POST /api/docker/stacks/{name}/validate` | Verwaltungszugriff | Stacks: YAML prüfen, ohne zu speichern |
| `POST /api/docker/stacks/{name}/preview` | Verwaltungszugriff | Stacks: Vorschau des gespeicherten Entwurfs mit Nonce |
| `POST /api/docker/stacks/{name}/apply` | Verwaltungszugriff | Stacks: Bereitstellung als Job starten |
| `POST /api/docker/stacks/{name}/discard/preview` | Verwaltungszugriff | Stacks: Verwerfen eines nicht bereitgestellten Entwurfs prüfen, Nonce |
| `POST /api/docker/stacks/{name}/discard` | Verwaltungszugriff | Stacks: nicht bereitgestellten Entwurf verwerfen |
| `POST /api/docker/stacks/{name}/remove/preview` | Verwaltungszugriff | Stacks: Entfernen planen, Nonce ([Abschnitt](#stack-entfernen)) |
| `POST /api/docker/stacks/{name}/remove` | Verwaltungszugriff | Stacks: Entfernen als Job starten |
| `POST /api/docker/stacks/{name}/update/preview` | Verwaltungszugriff | Stack-Update: Vorschau mit Nonce ([Abschnitt](#stack-aktualisieren)) |
| `POST /api/docker/stacks/{name}/update/apply` | Verwaltungszugriff | Stack-Update: Job starten |
| `GET /api/docker/stack-jobs/{jobId}` | Verwaltungszugriff (ohne Verlängerung) | Stacks: Jobstatus |
| `GET /api/docker/stack-folders` | Verwaltungszugriff (ohne Verlängerung) | Secrets-Ordner: Liste der Freigaben ([Abschnitt](#secrets-ordner)) |
| `POST /api/docker/stack-folders/preview` | Verwaltungszugriff | Secrets-Ordner: Ordner prüfen, Nonce |
| `POST /api/docker/stack-folders/apply` | Verwaltungszugriff | Secrets-Ordner: freigeben |
| `POST /api/docker/stack-folders/{id}/revoke/preview` | Verwaltungszugriff | Secrets-Ordner: Widerruf prüfen, Nonce |
| `POST /api/docker/stack-folders/{id}/revoke` | Verwaltungszugriff | Secrets-Ordner: Freigabe entfernen |
| `GET /api/docker/compose` | Session | Compose-Stacks: Liste und Verfügbarkeit ([Abschnitt](#stacks-mit-docker-compose)) |
| `GET /api/docker/compose/{name}` | Verwaltungszugriff | Compose-Stack: Datei und Metadaten |
| `POST /api/docker/compose/{name}` | Verwaltungszugriff | Compose-Stack: registrieren (Datei anlegen oder übernehmen) |
| `PUT /api/docker/compose/{name}` | Verwaltungszugriff | Compose-Stack: Datei speichern |
| `PUT /api/docker/compose/{name}/vars` | Verwaltungszugriff | Compose-Stack: Variablen speichern |
| `POST /api/docker/compose/{name}/vars/reveal` | Verwaltungszugriff | Compose-Stack: einen Wert anzeigen |
| `POST /api/docker/compose/{name}/vars/import` | Verwaltungszugriff | Compose-Stack: `.env` des Projektordners übernehmen |
| `POST /api/docker/compose/{name}/check` | Verwaltungszugriff | Compose-Stack: Modell prüfen und Bestätigung ausstellen |
| `POST /api/docker/compose/{name}/deploy` | Verwaltungszugriff | Compose-Stack: bestätigtes Modell bereitstellen (`202`, Job) |
| `POST /api/docker/compose/{name}/networks` | Verwaltungszugriff | Compose-Stack: fehlendes externes Netzwerk anlegen |
| `POST /api/docker/compose/{name}/volumes` | Verwaltungszugriff | Compose-Stack: fehlendes externes Volume anlegen |
| `GET /api/docker/compose-jobs/{jobId}` | Verwaltungszugriff (ohne Verlängerung) | Compose-Stack: Stand und Ausgabe des Jobs |
| `POST /api/docker/compose-jobs/{jobId}/cancel` | Verwaltungszugriff | Compose-Stack: Job abbrechen |

`{id}`: Container-ID, eindeutiges ID-Präfix ab 12 Zeichen oder Name, `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$` (sonst `400`). Unbekannte oder mehrdeutige Angaben ergeben `404`. Andere Aktionen gibt es nicht (`404`).

---

## Allgemein & Ersteinrichtung

### `GET /api/health`
`200 {"status":"ok"}`

### `GET /api/setup/status`
`200 {"needed": true}` – `true`, solange kein Administrator existiert. Helper nicht erreichbar: `502 helper_unavailable`.

### `POST /api/setup`
```json
{ "code": "ABCD-EFGH", "username": "alex", "password": "…", "sudo": true }
```
`200 {"ok":true}` · `403 invalid_setup_code` · `409 already_set_up` · `422 invalid_input` (+ `message`) · `429 rate_limited` · `502 helper_unavailable`.

## Anmeldung & Sitzung

### `POST /api/auth/login`
```json
{ "username": "alex", "password": "…" }
```
Benutzername: 1–64 Zeichen `A–Z a–z 0–9 _ . @ -`, nicht mit `.`, `@` oder `-` beginnend; Passwort 1–1024 Byte. Verstöße → `400 bad_request` (zählen nicht zum Rate-Limit).

`200` setzt das Session-Cookie und liefert:
```json
{ "user": "alex", "csrfToken": "…", "canElevate": true, "elevated": false, "elevatedUntil": 0 }
```
Fehler: `401 invalid_credentials` · `429 rate_limited` · `502 helper_unavailable`.

Session: 30 min Inaktivität bzw. 12 h Gesamtdauer; je Benutzer höchstens 16 gleichzeitige Sessions (die älteste wird verdrängt).

### `GET /api/auth/me`
`200` wie Login-Antwort. `401 unauthorized` → Login.

### `POST /api/auth/logout`
`204`. Session wird serverseitig ungültig; offene Monitor-Streams dieser Session enden sofort mit `event: session` / `data: revoked`.

### `POST /api/auth/elevate`
```json
{ "password": "…" }
```
`200` wie Login-Antwort mit `"elevated": true, "elevatedUntil": <Unix-ms>`. Jede Aktion mit Verwaltungszugriff verlängert um 15 min, aber nie über 60 min nach der Freischaltung hinaus – danach erneut `elevate`. Fehler: `401 invalid_credentials` · `429 rate_limited` · `502 helper_unavailable`.

### `POST /api/auth/drop-elevation`
`200` wie Login-Antwort mit `"elevated": false`.

## System

### `GET /api/system/static` – Host- und Hardware-Infos (einmalig laden)
```json
{ "hostname": "nas", "osPrettyName": "Debian GNU/Linux 13 (trixie)", "kernel": "6.12.48+deb13-amd64",
  "cpuModel": "Intel(R) Xeon(R) ...", "threads": 8, "cores": 4, "packages": 1, "memTotalKB": 16384000,
  "topology": [ {"cpu":0,"core":0,"package":0}, {"cpu":1,"core":0,"package":0}, {"cpu":2,"core":1,"package":0} ] }
```
`topology` zeigt, welche Threads (logische CPUs) zu welchem **physischen Kern** gehören – für die Gruppierung der Kern-Anzeige (SMT/Hyper-Threading). Unbekannte Werte sind `""`.

Wenn Linux die Angaben über DMI bereitstellt, enthält die Antwort außerdem `boardVendor`, `boardName`, `boardVersion`, `biosVendor`, `biosVersion` und `biosDate`. Fehlende Angaben werden ausgelassen.

Bei Hybrid-CPUs kann jeder Topologieeintrag zusätzlich `coreType: "performance"` oder `coreType: "efficiency"` enthalten. Die Zuordnung stammt aus den vom Linux-Kernel gemeldeten CPU-Listen der Hybrid-PMUs. Ohne diese Information, etwa bei vielen VMs, fehlt das Feld.

### `GET /api/system/disks` – Dateisysteme
```json
[ { "mount": "/", "device": "/dev/nvme0n1p2", "fsType": "ext4",
    "totalBytes": 502468108288, "usedBytes": 120000000000, "availBytes": 357000000000, "state": "ok" },
  { "mount": "/mnt/nas", "device": "nas:/export", "fsType": "nfs4",
    "totalBytes": 0, "usedBytes": 0, "availBytes": 0, "state": "timeout" } ]
```
- `state`: `ok` · `timeout` (Mount antwortet nicht innerhalb von 2 s, z. B. hängender NFS/CIFS-Server – die Anfrage blockiert trotzdem nicht) · `error` (statfs fehlgeschlagen). Bei `timeout`/`error` sind die Größen `0`.
- `availBytes` = für normale Benutzer frei (ohne root-Reserve); daher gilt i. d. R. `used + avail < total`. Auslastung in % = `used / (used + avail)` (wie `df`).
- Ausgeblendet: Pseudo-Dateisysteme (proc, sysfs, tmpfs, overlay, cgroup, squashfs …), Pfade unter `/proc`, `/sys`, `/dev`, Docker-intern; Bind-Mounts desselben Geräts erscheinen nur einmal. Reihenfolge wie in der Mount-Tabelle (Root zuerst).
- Empfehlung: alle 30–60 s abfragen, nicht im Sekundentakt.

### `GET /api/system/drives` – Ganze Laufwerke

Liefert je vom Kernel als Datenträger erkanntem Blockgerät `device`, optional `model` und die Gerätegröße in `capacityBytes`. Partitionen erscheinen als Belegungsanteil ihres Laufwerks. `usedBytes` und `filesystemBytes` beziehen sich auf direkt zuordenbare, gemountete lokale Dateisysteme. Fehlt eine eindeutige Zuordnung oder Messung, bleiben die Belegungsfelder aus. Netzwerk-Mounts stehen weiterhin in `/api/system/disks`.

`smart` meldet `passed`, `failed` oder `unknown`. `temperatureC` ist optional. Virtuelle Laufwerke können sichtbar sein, ohne SMART oder eine Temperatur bereitzustellen.

### `GET /api/system/stream` – Echtzeit-Messwerte (Server-Sent Events)
Ein dauerhaft offener Request (`text/event-stream`), Standard **1 Bild pro Sekunde**. Optional `?every=N`: nur jedes N-te Bild (1–60, sonst `400`), z. B. `every=5` für eine Seite im Hintergrund.

Wenn Linux passende Sensoren meldet, enthält das Bild optional `temperatures.cpuC` (CPU-Paket bzw. CPU-Sensor) und `temperatures.boardC` (explizit als System/Mainboard beschrifteter Sensor), jeweils in °C. `temperatures.acpiC` ist die wärmste ACPI-Thermalzone (`acpitz`) ohne Label: Sie ist von der Firmware definiert, entspricht oft der CPU-Temperatur und wird nie als `boardC` gemeldet. Die Oberfläche zeigt sie nur als „Systemtemperatur (ACPI)“, wenn `boardC` fehlt.

```ts
const es = new EventSource('/api/system/stream');          // Cookie wird automatisch mitgesendet
es.onmessage = (e) => { const f = JSON.parse(e.data) as Frame; /* anzeigen */ };
es.addEventListener('session', (e) => { es.close(); /* e.data: "expired" | "revoked" -> zum Login */ });
// Bei Verbindungsabbruch verbindet EventSource automatisch neu (Server schlägt 3 s vor).
// Bei 401/503 schlägt der Aufbau fehl -> onerror: GET /api/auth/me prüfen, ggf. zum Login.
```

**SSE-Ereignisse**

| Ereignis | Inhalt | Bedeutung |
|---|---|---|
| `retry: 3000` | – | Wiederverbindungs-Vorschlag (einmalig zu Beginn) |
| `message` (ohne `event:`) | `data: <Frame-JSON>` | Messwerte |
| `: ping` | Kommentar | alle 15 s, hält Proxies offen (vom Browser ignoriert) |
| `event: session` | `data: expired` | Session abgelaufen (Inaktivität/Höchstdauer, geprüft alle 30 s) |
| `event: session` | `data: revoked` | Abgemeldet/widerrufen – sofort |

Der Server beendet den Stream außerdem beim Herunterfahren; `EventSource` verbindet dann selbst neu.

```jsonc
{
  "t": 1795637934502,            // Messzeitpunkt, Unix-Millisekunden
  "dt": 1000,                    // Messintervall dieses Bildes in ms (erstes Bild nach dem Verbinden ~300 ms)
  "uptime": 864000,              // Laufzeit seit dem Systemstart in Sekunden
  "cpu": {
    "total": 12.3,               // Gesamtlast in %, Mittel über alle Threads (0–100)
    "user": 8.1, "system": 3.9, "iowait": 0.2, "steal": 0.0,   // Anteile an der Gesamtzeit in %
    "threads": [3.0, 45.5, -1, 0.0],   // Last je Thread (logische CPU) in %; Index = CPU-Nummer; -1 = offline
    "freqMHz": [3400, 3612, 0, 800],   // nur vorhanden, wenn cpufreq verfügbar (auf VMs meist nicht); 0 = unbekannt
    "load": [0.52, 1.25, 3.07]         // Load Average 1/5/15 min
  },
  "mem": { "totalKB": 8216208, "usedKB": 432844, "availKB": 7783364, "cachedKB": 681588,
           "swapTotalKB": 0, "swapUsedKB": 0 },                  // used = total - available (wie `free`)
  "net": {
    "rxBps": 125000, "txBps": 250000,   // Summe der PHYSISCHEN Schnittstellen in Byte/s (kein Doppelzählen von Docker-Bridges)
    "ifaces": [ { "name":"eth0", "rxBps":125000, "txBps":250000, "physical":true, "speedMbps":1000 },
                { "name":"docker0", "rxBps":0, "txBps":0, "physical":false } ]   // lo und veth* sind ausgeblendet
  },
  "power": {
    "available": true,
    "totalW": 14.2, "totalSource": "rapl-package",   // nur wenn eine sinnvolle Summe existiert; sonst Felder fehlen
    "note": "…",                                       // Erklärung, wenn nichts verfügbar ist (z. B. in VMs)
    "sources": [ { "id":"intel-rapl:0", "name":"package-0", "kind":"rapl", "watts":14.2 },
                 { "id":"intel-rapl:0:0", "name":"core", "kind":"rapl", "watts":9.8, "nested":true },
                 { "id":"hwmon3/power1_average", "name":"PPT", "kind":"hwmon", "watts":42.0 },
                 { "id":"BAT0", "name":"BAT0", "kind":"battery", "watts":16.5, "state":"discharging" } ]
  }
}
```
Zeichenketten im Frame (Schnittstellen- und Sensornamen) sind gültiges UTF-8; Steuerzeichen werden escaped.

#### Hinweise für die Darstellung
- **Raten kommen fertig berechnet** (Prozent, Byte/s, Watt) – das Frontend muss keine Differenzen bilden.
- **Energie – was die Zahl bedeutet:** `rapl-package` = Leistung des CPU-Gehäuses (Intel/AMD RAPL), **nicht** die Steckdosenleistung; `rapl-psys` (Intel „Platform“) kommt der Gesamtplattform nahe; `battery` = Entladeleistung am Laptop ≈ Gesamtverbrauch. Unterzonen (`nested: true`: core, uncore, dram) nicht zur Summe addieren. In **virtuellen Maschinen gibt es meist gar keine Sensoren** (`available:false` + `note`) – die Oberfläche sollte das als normalen Zustand zeigen. Sinnvoll ist auch eine Hochrechnung in kWh/Monat aus `totalW`.
- **Threads vs. Kerne:** `threads[i]` gehört laut `static.topology` zu Kern `core`; man kann Kerne als Mittel ihrer Threads darstellen.
- Der **erste** Frame nach dem Verbinden kommt sofort (letzter bekannter Wert, falls jünger als ~3 s), der nächste echte nach ~300 ms.
- Der Stream **verlängert die Session nicht**: Nach 30 Min. Inaktivität (bzw. 12 h Gesamtdauer) sendet der Server `event: session` und beendet ihn.
- **Limits:** höchstens 32 Streams gesamt und **4 je Session** (`503 too_many_streams` darüber). Ein Stream je Tab genügt – Tabs im Hintergrund besser schließen oder `every` erhöhen.
- Frame-Größe ≈ 0,7 KB (2 Threads) bis ≈ 1,5 KB (16 Threads) → < 2 KB/s je Client.

## Docker

### `GET /api/docker/summary` – Kurzübersicht
```json
{ "running": 12, "paused": 0, "stopped": 3, "unhealthy": 1, "total": 15 }
```
Aus der Container-Liste berechnet (ohne Stats-API, billig). `stopped` = weder `running` noch `paused` (exited, created, dead …). `unhealthy` zählt Container mit fehlschlagendem Healthcheck (unabhängig vom Zustand). Fehler: `503 docker_unavailable` · `502 docker_error`.

### `GET /api/docker/containers`
```json
[ { "id": "3f2a…", "names": ["web"], "image": "nginx:1.27", "state": "running", "status": "Up 2 hours (healthy)",
    "created": 1795600000, "ports": [ { "ip": "0.0.0.0", "privatePort": 80, "publicPort": 8080, "type": "tcp" } ] } ]
```

Optionale Felder: `composeProject` enthält den Namen aus dem Docker-Label `com.docker.compose.project`. `networks` enthält Netzwerkname, IP und MAC, soweit Docker sie meldet. `mounts` enthält `source` (Volume-Name oder Host-Pfad eines Bind-Mounts) und `destination` im Container.

### `GET /api/docker/containers/{id}/stats`
`200 {"cpuPercent": 3.2, "memUsageBytes": 52428800, "memLimitBytes": 8589934592}` · `404 not_found` · `400 bad_request` (ID).

### `GET /api/docker/networks` – Netzwerke für das Bearbeitungsformular
Session genügt (nur lesend, wie die Container-Liste). Antwort nach `name` sortiert, höchstens 256 Einträge:
```json
[ { "id": "3c1e…(64 hex)", "name": "app_default", "driver": "bridge", "scope": "local",
    "internal": false, "attachable": false,
    "ipam": [ { "subnet": "172.20.0.0/16", "gateway": "172.20.0.1" }, { "subnet": "fd00:1::/64" } ],
    "editable": true, "fixedIpPossible": true },
  { "id": "9b0d…", "name": "bridge", "driver": "bridge", "scope": "local", "internal": false, "attachable": false,
    "ipam": [ { "subnet": "172.17.0.0/16", "gateway": "172.17.0.1" } ], "editable": false, "fixedIpPossible": false } ]
```

- `ipam`: IPv4- und IPv6-Subnetze in kanonischer Form (`netip`), aus den ersten 16 IPAM-Einträgen je Netzwerk. `gateway` fehlt, wenn Docker keins meldet oder es nicht im Subnetz liegt. Immer eine Liste, nie `null`.
- `editable`: Das Netzwerk ist im Modus `custom` von `EditSpec` zulässig ([Container-Edit-Spec §4](specs/container-edit.md#4-editspec--schema-und-validierung)): nicht `bridge`, `host`, `none` oder `default`, Treiber `bridge`, `macvlan`, `ipvlan` oder `overlay`, `scope` `local` oder `swarm` mit `attachable`. Die Regel ist dieselbe Funktion wie in der Prüfung von `preview` (`dockeredit.NetworkEditable`). Die Default-Netzwerke erscheinen in der Liste, aber mit `editable: false`.
- `fixedIpPossible`: `editable` und mindestens ein Subnetz in `ipam`. Ob eine Adresse einer bestimmten Familie möglich ist, ergibt sich aus `ipam` (IPv6 nur mit IPv6-Subnetz). Die Vorschau meldet sonst `ip_requires_subnet` (siehe [Einzelcontainer bearbeiten](#einzelcontainer-bearbeiten)).
- Docker zeigt in `IPAM.Config` auch automatisch vergebene Subnetze (Fallback auf die IPAM-Info in `buildIPAMResources`, moby `daemon/network.go`). Ob ein Subnetz vom Benutzer konfiguriert war, lässt sich daraus nicht erkennen. Das ist für Docker ≤ 28 und ab 29.0.4 auch nicht nötig: Docker nimmt eine feste Adresse an, sobald sie in einem Subnetz des Netzwerks liegt (moby PR #51577 bzw. Backport #51583). **Ausnahme:** Docker 29.0.0 bis 29.0.3 lehnt feste Adressen auf Netzwerken ohne ausdrücklich konfiguriertes Subnetz ab („user specified IP address is supported only when connecting to networks with user configured subnets“). Dort kann `fixedIpPossible: true` sein und `apply` trotzdem scheitern (Rollback).
- Einträge mit ungültigem Namen (`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`), ungültiger ID (64 hex), ungültigem Treiber oder Scope fehlen in der Liste. Keine Labels, Optionen oder Container-Listen.
- Fehler: `401 unauthorized` · `503 docker_unavailable` · `502 docker_error`.

### `POST /api/docker/containers/{id}/start|stop|restart`
Verwaltungszugriff + `X-CSRF-Token`. `204` bei Erfolg (auch wenn der Container schon im Zielzustand war). Fehler: `403 elevation_required` · `404 not_found` · `400 bad_request` · `409 edit_in_progress` (Bearbeitung oder Anlegen hält die Sperre, auch über das Label `io.dockpit.edit.job`; bei kaputtem Helper-Journal sind alle so gelabelten Container gesperrt) · `503 docker_unavailable` · `502 docker_error`. Jede Aktion (Erfolg und Fehlschlag) landet im Audit-Log.

**Geprüfter Start (Phase B, [Spec §10](specs/image-pull.md#10-prüfender-start-für-dockpit-container-o3)):** `start` und `restart` eines Containers mit dem Label `io.dockpit.edit.job` (mit Dockpit angelegt oder bearbeitet) leitet der Helper zwingend an den geprüften Start statt an den Proxy. Vor dem Docker-Aufruf prüft er Binds/Volumes, Geräte, Capabilities, `securityOpt`, Netzwerkmodus und reservierte Ports gegen die **aktuelle** Policy; nach dem Start vergleicht er die Bind-Identitäten aus `mountinfo`. Bei Abweichung stoppt er den Container sofort (`t=0`). Container ohne Label laufen unverändert über den Proxy, `stop` bleibt ungeprüft. Zusätzliche Antworten für Label-Container:

| HTTP | Antwort | Bedeutung |
|---|---|---|
| 200 | `{"result":"unverified"}` | Docker hat gestartet, der Container hat sich vor der Mount-Prüfung selbst beendet. Audit mit Warnstufe (`exited_before_check`, bei Restart-Policy mit Notiz `restart_policy`) |
| 422 | `policy_violation` | Befunde in `violations[]` (`{code, path}`), u. a. `bind_identity_mismatch` (nach dem Start abweichend, Container gestoppt) |
| 422 | `edit_unsupported` | Docker-Version nicht unterstützt; bei `restart` Befund `restart_stop_timeout`, wenn der Stopp-Timeout des Containers über 10 s liegt (dann stoppen und danach starten) |
| 409 | `busy` | Ein Bearbeiten- oder Anlegen-Job hält die Sperre |
| 409 | `edit_in_progress` | Container gesperrt (wie oben), auch bei Timeout der Label-Prüfung |
| 503 | `start_check_unavailable` | Docker beim Label-Inspect nicht erreichbar oder Edit-Modul im Helper aus (z. B. Policy ungültig). Kein Start, kein Proxy-Fallback |

Zeitbudget: höchstens 51 s im Helper (Label-Inspect 5 + Vorprüfungen 8 + Docker-Aufruf 20 + Prüfung nach dem Start 10 + Stopp 8) < 55 s Lifecycle-Budget in `dockpitd` < 60 s `WriteTimeout` des Helpers. Docker-Aufruf, Prüfung und Stopp laufen vom Request entkoppelt, ein abbrechender Client hinterlässt nie einen ungeprüft gestarteten Container. Starts durch dockerd selbst (Restart-Policy, Daemon-Neustart) und `docker start` auf der Konsole umgehen die Prüfung (siehe `INSTALL.md`).

### Einzelcontainer bearbeiten

Alle vier Routen verlangen Verwaltungszugriff. POST verlangt außerdem `X-CSRF-Token`, eine zulässige Origin und `Content-Type: application/json`. `{id}` akzeptiert den Namen, die volle ID oder ein eindeutiges ID-Präfix ab 12 Zeichen. `{jobId}` besteht aus 22 Base64url-Zeichen. Alle Antworten tragen `Cache-Control: no-store`.

| Route | Request | Erfolg |
|---|---|---|
| `GET /api/docker/containers/{id}/edit` | – | `200` mit `id`, `name`, `revision`, `state`, `editable`, `violations`, `imageId`, `spec`, `adjustments`, `impact` |
| `POST /api/docker/containers/{id}/edit/preview` | `{revision, spec, keepBackup, waitSeconds}`, max. 256 KiB | `200` mit `confirmNonce`, `expiresAt`, `confirmName`, `changes`, `adjustments`, `impact`, `warnings`, `calls`, `createBody` |
| `POST /api/docker/containers/{id}/edit/apply` | `{confirmNonce, confirmName}`, max. 1 KiB. `confirmName` muss exakt dem aktuellen Namen entsprechen. Der Helper verbraucht die Nonce vor dem Namensabgleich. | `202 {"jobId":"…"}` |
| `GET /api/docker/edit-jobs/{jobId}` | – | `200` mit `jobId`, `kind` (`edit` \| `create` \| `update`), `containerId`, `name`, `phase`, `outcome`, `newId`, `steps`, `message`, optional `exitCode`, `lastState` und `hints`. Der Helper prüft die Job-Zugehörigkeit. Gilt auch für Anlege-Jobs ([Einzelcontainer anlegen](#einzelcontainer-anlegen)) und Update-Jobs ([Einzelcontainer aktualisieren](#einzelcontainer-aktualisieren)). Die Abfrage **verlängert den Verwaltungszugriff nicht**; ist er abgelaufen: `403 elevation_required`. |

Die vollständigen Schemas stehen in [der Container-Edit-Spezifikation](specs/container-edit.md#3-operationskatalog-helper-socket). `inspect` kann bei `200` mit `editable: false` Befunde wie `compose_managed` oder `edit_unsupported` liefern. Stack-Erkennung wie beim Entfernen: `compose_managed` mit Pfad `labels.com.docker.compose.project`, sobald der Schlüssel existiert (auch leer), `project` nur bei gültigem Compose-Projektnamen; sonst `swarm_managed` bei einem Schlüssel mit Präfix `com.docker.swarm.` oder `com.docker.stack.namespace`, Pfad `labels.<Schlüssel>` mit dem lexikografisch kleinsten passenden Schlüssel; Compose hat Vorrang. Zustandsbefunde (Pfad `State.Status`) kommen aus einem festen Katalog: `state_paused`, `state_restarting`, `state_removing`, `state_dead`; ein unbekannter Docker-Zustand wird nie als Text übernommen, sondern zu `state_other`.

- **Warnung `image_tag_moved`:** `warnings` der Vorschau (Bearbeiten und Stack) enthält sie, wenn die unveränderte Image-Referenz inzwischen ein anderes Image benennt. Das Ersetzen verwendet dann dieses Image.
- **Maskierung:** Einträge in `changes[]` **und** `adjustments[]` (bei `inspect` und `preview`) tragen `sensitive: boolean`. Die Regel ist für beide gleich: `true` bei `env.*`, `labels.*`, `command`, `entrypoint`, `healthcheck.test` und `healthcheck` als Ganzes. Ist `sensitive` gesetzt, müssen Clients `old` und `new` maskieren und dürfen sie nur auf ausdrückliche Aktion zeigen. Clients leiten die Maskierung nur aus diesem Feld ab, nicht aus eigenen Pfadmustern.
- **Labels:** Hinzufügen, Ändern **oder Entfernen** eines Schlüssels mit reserviertem Präfix (`com.docker.`, `io.dockpit.`) ergibt den Befund `label_reserved`. Bei einem privilegierten Präfix (`traefik.`, `caddy`, `ofelia.`, `com.centurylinklabs.watchtower.`, `diun.`, `docker-volume-backup.`), der nicht in `allowLabelPrefixes` der Host-Policy freigegeben ist, lautet er `label_privileged`. Pfad jeweils `labels.<key>`; Fehlercode `invalid_input` mit den Befunden in `violations[]` (siehe Fehlertabelle). Präfixe werden ohne Rücksicht auf Groß- und Kleinschreibung verglichen, der Schlüssel selbst exakt. Unveränderte Bestandslabels bleiben erlaubt. Labels mit demselben Wert wie im Image und das Job-Label `io.dockpit.edit.job` sind nicht betroffen, weil die Normalisierung sie entfernt. Das Entfernen ist gesperrt, weil etwa das Löschen einer Traefik-Auth-Middleware oder von `com.centurylinklabs.watchtower.enable=false` die Angriffsfläche vergrößert.
- **Feste Adressen in Netzwerken:** Für `network.networks[<name>].ipv4Address` bzw. `.ipv6Address` (Pfad mit Netzwerk**name**, nicht Index) meldet die Prüfung in `preview` und `apply` diese Befunde (`invalid_input`, `violations[]`):

  | Befund | Bedeutung |
  |---|---|
  | `network_unsupported` | Netzwerk fehlt, ist ein Default-Netzwerk oder Treiber/Scope sind nicht zulässig (Pfad `network.networks[<name>]`) |
  | `ip_requires_subnet` | Das Netzwerk hat kein IPAM-Subnetz der Adressfamilie (z. B. IPv6-Adresse ohne IPv6-Subnetz). Docker würde die Adresse ablehnen. |
  | `ip_outside_subnet` | Es gibt ein Subnetz der Familie, aber die Adresse liegt in keinem davon |
  | `ip_conflict` | Bei `macvlan`/`ipvlan`: Gateway, reservierte Hilfsadresse oder Adresse des Hosts |

  Das Formular kann `ip_requires_subnet` vorab vermeiden: Die Subnetze liefert [`GET /api/docker/networks`](#get-apidockernetworks--netzwerke-für-das-bearbeitungsformular).

| HTTP | Fehlercode | Bedeutung |
|---|---|---|
| 400 | `bad_request`, `invalid_input` | Ungültiger Pfadparameter, ungültiger JSON-Body oder Größenlimit |
| 401 / 403 | `unauthorized`, `forbidden`, `elevation_required`, `denied` | Sitzung, CSRF, Origin, Verwaltungszugriff oder Bestätigung ungültig |
| 404 | `not_found` | Containerreferenz unbekannt oder mehrdeutig oder Job nicht sichtbar. Bei fehlendem Job lautet die Meldung „Vorgang wurde vom Helper abgeschlossen; Ergebnis im Audit-Log“. |
| 409 | `conflict`, `busy`, `port_in_use` | Vorschau veraltet, Job oder Recovery hält die Sperre oder Port belegt |
| 415 | `unsupported_media_type` | JSON-Medientyp erforderlich |
| 422 | `invalid_input`, `policy_violation`, `compose_managed`, `image_missing`, `edit_unsupported` | Spezifikation oder Host-Bedingung verhindert die Bearbeitung |
| 429 | `rate_limited`, `too_many_confirmations` | Limit für Vorschauen oder offene Bestätigungen, mit `Retry-After: 2` |
| 502 / 503 | `helper_unavailable`, `docker_error`, `docker_unavailable`, `edit_unsupported` | Socket oder Antwort fehlerhaft, Docker nicht erreichbar oder Edit-Modul im Helper nicht verfügbar |

Edit-Fehler verwenden `{"error":"<code>"}` mit optionaler `message`. `invalid_input`, `policy_violation`, `compose_managed` und `port_in_use` enthalten zusätzlich `violations` mit Einträgen `{code, path}`. `dockpitd` auditiert Inspect, Vorschau, Apply-Annahme oder -Ablehnung sowie verweigerten Jobstatus. Den asynchronen Abschluss, Recovery und Sicherungsbereinigung auditiert der Helper.

- **Audit-Felder zu Anpassungen:** Die Ereignisse `preview` und `apply_start` (Helper-Journal und `dockpitd`-Audit, slog-JSON) enthalten `adjustment_paths` und `adjustments_dropped`. `adjustment_paths` listet nur die Pfade serverseitiger Anpassungen (`adjustments[].path`), nie deren Werte. Die Liste ist dedupliziert, auf 64 Einträge begrenzt, jeder Eintrag ist UTF-8-sicher auf 1024 Byte gekürzt. `adjustments_dropped` zählt die Einträge über der Grenze. `dockpitd` begrenzt die Liste des Helpers erneut.
- **Grenzen der Edit-Audit-Ereignisse:** Der Helper begrenzt jedes Edit-Ereignis, das er zurückgibt oder auditiert (Inspect, Vorschau, Apply, Job-Ereignisse). `dockpitd` begrenzt es in seiner Audit-Senke noch einmal.
  - `paths` ist dedupliziert und auf 256 Einträge begrenzt. Jeder Eintrag ist UTF-8-sicher auf 1024 Byte gekürzt, leere Einträge entfallen. `paths_dropped` zählt die wegen der Anzahl ausgelassenen Pfade.
  - `codes` ist dedupliziert und auf 128 Einträge begrenzt, jeder Eintrag auf 64 Byte gekürzt. Zeichen außerhalb von `[A-Za-z0-9_.:-]` werden zu `_`. Codes, die dadurch gleich werden, werden ohne Hinweis zusammengefasst. `codes_dropped` zählt die wegen der Anzahl ausgelassenen Codes.
  - `values` enthält alte und neue Werte nur für Pfade, die unverändert in `paths` erhalten bleiben und nicht sensibel sind (siehe **Maskierung**). Jeder Wert ist auf 1024 Byte gekürzt. Ein gekürzter oder ausgelassener Pfad verliert seine Werte, damit kein Wert einem anderen Pfad zugeordnet wird.
  - `values_dropped` (int, nur bei > 0 vorhanden) zählt auditierbare Werte, die aus Größengründen entfallen sind: Pfad gekürzt, Zählerlimit von `paths` erreicht oder Zeilenbudget von 32 KiB überschritten. Zurückgehaltene sensible Werte zählen nicht mit. Der Zähler ist auf 2^20 gekappt und mehrfaches Begrenzen ändert ihn nicht. Der Helper liefert ihn im Envelope-Feld `ValuesDropped`, `dockpitd` übernimmt ihn ins eigene Audit.
  - Skalare Felder sind gültiges UTF-8 und werden an einer Zeichengrenze gekürzt. Grenzen in Byte: `operation` und `outcome` 32; `user`, `trigger_user` und `step` 64; Container-ID, neue ID, Job-ID, Image-ID alt/neu und `note` 128; `name` und `backup` 256; Image alt/neu 512.
  - **Gesamtgrenze:** Die ganze kodierte Audit-Zeile (JSON nach Escaping) ist höchstens 32 KiB groß und liegt damit unter journald `LineMax` (48 KiB). Ist sie größer, entfallen der Reihe nach `values`, dann `paths`, dann `adjustment_paths`. `codes` und skalare Felder entfallen nie. Wegen der Größe entfallene Werte zählt `values_dropped`. Für wegen der Größe entfallene Pfade gibt es keinen Zähler; dass gekürzt wurde, zeigt `truncated: true`.
  - `truncated` (bool) steht im Helper-Journal, im `dockpitd`-Audit und im Envelope vom Helper an `dockpitd`.
  - Die Zähler `paths_dropped`, `codes_dropped` und `adjustments_dropped` sättigen als Summe bei 2^20, `values_dropped` wird auf [0, 2^20] geklemmt. Vom Helper empfangene Zähler setzt `dockpitd` auf den Bereich 0 bis 2^20, bevor es die eigenen Auslassungen addiert.
  - Im ungünstigsten Fall (alle skalaren Felder an der Grenze und 128 Codes) passt neben den Pflichtfeldern nur noch etwa ein Pfad mit vielen zu maskierenden Zeichen in die Zeile.
- **Reservierte Namen:** Ein `name` mit `-dockpit-bak-` an beliebiger Stelle (ohne Rücksicht auf Groß- und Kleinschreibung) ergibt den Befund `name_reserved` an `name`, jetzt auch bei `inspect` und beim Umbenennen in `preview`.

### Einzelcontainer anlegen

Legt einen neuen Einzelcontainer ohne Compose-Bezug an, auch für „Duplizieren“ (das Frontend lädt die Vorlage über `GET …/{id}/edit`). Zugriff, CSRF, Origin, `Content-Type` und `Cache-Control: no-store` wie bei [Einzelcontainer bearbeiten](#einzelcontainer-bearbeiten). Policy, Prüfreihenfolge und Job-Ablauf: [Container-Create-Spec](specs/container-create.md). `create` ist ein fester Pfadteil und kollidiert nicht mit `{id}`.

| Route | Request | Erfolg |
|---|---|---|
| `POST /api/docker/containers/create/preview` | `{spec, start?, waitSeconds}`, max. 256 KiB, strikt dekodiert. `start` Standard `true`, `waitSeconds` 10–120 (auch bei `start=false` geprüft). Unbekannte Felder (z. B. `revision`, `containerId`, `keepBackup`, `duplicateOf`) → `400` | `200` mit `confirmNonce`, `expiresAt`, `confirmName`, `changes` (jedes gesetzte Feld mit `old: ""`, `sensitive` wie beim Bearbeiten), `adjustments`, `impact`, `warnings`, `calls`, `createBody` (maskiert) |
| `POST /api/docker/containers/create/apply` | `{confirmNonce, confirmName, duplicateOf?}`, max. 1 KiB. `confirmName` byte-genau der Name aus der Vorschau | `202 {"jobId":"…"}`; Status über `GET /api/docker/edit-jobs/{jobId}` |

- `impact`: `{willStart, namedVolumesCreated[], imageVolumesCreated[]}`. Die Felder des Bearbeitens (`downtime`, `writableLayer*`, `anonymousVolumes*`, `backupName`) entfallen.
- `warnings`: `writable_bind_setuid`, `shared_named_volume` (Volume oder Bind-Quelle wird schon von einem anderen Container genutzt), `binds_unverified_until_start` (`start=false` mit Bind-Mount: Die Binds werden erst beim ersten Start über Dockpit erneut geprüft, siehe „Geprüfter Start“).
- `duplicateOf` (optional, `^[a-f0-9]{64}$`, sonst `400 invalid_input`): nur Hinweis für das Audit. `dockpitd` protokolliert es als `duplicate_of_claimed` mit `verified=false` und gibt es **nie** an den Helper weiter.
- **Jobstatus bei `kind=create`:** `containerId` ist leer, `name` = Zielname, `newId` sobald bekannt, `outcome` ∈ `applied`, `rolled_back`, `rollback_failed`. Bei einem Laufzeitfehler zusätzlich `exitCode` (Ganzzahl oder `null`) und `lastState` (`created` \| `exited` \| `restarting` \| `unhealthy`) des entfernten Containers. `message` stammt aus dem festen Katalog des Helpers.
- **Rate-Limit:** `dockpitd` hat keinen eigenen Limiter; es gilt das Vorschau-Limit des Helpers (1 je Benutzer, 2 gesamt, 6/min), geteilt mit Bearbeiten. Ein Anlege- und ein Bearbeiten-Job laufen nie parallel.
- **Audit:** `dockpitd` schreibt `docker_create_*`, der Helper `helper_docker_create_*`. `recover` und `denied` behalten das Präfix `*_edit_*` und tragen `kind=create`.

| HTTP | Fehlercode | Bedeutung |
|---|---|---|
| 400 | `invalid_input` | Ungültiger oder zu großer Body, unbekanntes Feld, ungültiges `duplicateOf` |
| 401 | `unauthorized` | Keine Sitzung |
| 403 | `elevation_required`, `forbidden`, `denied` | Kein Verwaltungszugriff; CSRF/Origin; Nonce ungültig, verbraucht oder `confirmName` abweichend |
| 415 | `unsupported_media_type` | JSON-Medientyp erforderlich |
| 422 | `invalid_input` | Befunde in `violations[]`, u. a. `name_in_use`, `name_reserved`, `label_reserved`, `label_privileged`, `cap_forbidden`, `cap_not_allowed`, `network_host_not_allowed`, `device_not_allowed`, `invalid_value` an `waitSeconds` |
| 422 | `policy_violation` | Mounts, Geräte oder Netzwerke verletzen die Host-Policy (`violations[]`) |
| 422 | `image_missing`, `edit_unsupported` | Image nicht lokal; Docker-Version, Rootless oder Zustandsverzeichnis nicht unterstützt |
| 409 | `port_in_use` | Host-Port belegt oder reserviert (keine Eigenausnahme) |
| 409 | `conflict` | Bei `apply`: Name inzwischen belegt (`violations` mit `name_in_use`) oder Abhängigkeiten/Plan geändert |
| 409 | `busy` | Ein Job oder ein offener bzw. ungültiger Journal-Eintrag hält die Sperre |
| 429 | `rate_limited`, `too_many_confirmations` | Vorschau-Limit oder zu viele offene Bestätigungen, `Retry-After: 2` |
| 502 | `helper_unavailable`, `docker_error` | Helper nicht erreichbar oder fehlerhafte Antwort |
| 503 | `edit_unsupported` | Edit-/Create-Modul im Helper nicht verfügbar |

### Image laden

Lädt ein lokal **fehlendes** Image aus einer Registry der Host-Policy (`registries` in `/etc/dockpit/container-policy.json`, siehe `INSTALL.md`), für die Plattform des Servers. Gibt es für genau diese Registry eine [Anmeldung](#registry-anmeldungen), wird sie mitgegeben, sonst läuft der Pull anonym. Rein additiv: Ist die Referenz lokal auflösbar, gibt es keinen Pull (`image_present`), es wird nie ein Tag verschoben. Kein Vorschau-/Nonce-Schritt, weil kein Container geändert wird. Spec: [image-pull.md](specs/image-pull.md). Alle Routen verlangen Verwaltungszugriff; POST zusätzlich `X-CSRF-Token` und zulässige Origin. `{jobId}`: 22 Base64url-Zeichen (sonst `400 bad_request`). Alle Antworten `Cache-Control: no-store`.

| Route | Request | Erfolg |
|---|---|---|
| `GET /api/docker/images/pull/config` | – | `200 {"enabled": bool, "registries": [], "reason"?: "registries_not_set" \| "registries_empty" \| "unavailable"}` |
| `POST /api/docker/images/pull` | `{"ref": "<Referenz>"}`, ≤ 1 KiB, strikt dekodiert | `202 {"jobId", "ref", "pinnedByDigest"}`; läuft bereits ein Pull **desselben Benutzers** für dieselbe Referenz: `200` mit dessen `jobId` |
| `GET /api/docker/images/pull/{jobId}` | – | `200` Jobstatus (unten) |
| `GET /api/docker/images/pull/{jobId}/stream` | – | SSE (unten) |
| `POST /api/docker/images/pull/{jobId}/cancel` | leerer Body | `202 {}` |

- **Verlängerung:** `config`, Status und Stream verlängern den Verwaltungszugriff **nicht** (sonst hielte das Polling ihn dauerhaft offen); nur `pull` und `cancel` verlängern. Läuft er ab, endet der Stream, der Pull läuft weiter.
- **Referenz:** Tag oder Digest ist Pflicht (kein implizites `latest`). `ref` in der Antwort ist die normalisierte Form, z. B. `nginx:1.27` → `docker.io/library/nginx:1.27`. Bei `name:tag@sha256:…` wird nur per Digest geladen, der Tag wird weder geprüft noch gesetzt (`pinnedByDigest: true`). Ports, IP-Literale, `localhost` und erste Komponenten mit Großbuchstaben ohne `.`/`:` sind unzulässig.
- **`config`:** `enabled: false` mit `reason`: Schlüssel `registries` fehlt (`registries_not_set`), ist leer (`registries_empty`) oder der Helper hat kein Pull-Modul (`unavailable`). Das Frontend lädt `config` erst nach einem `image_missing`.
- **Grenzen:** ein Pull helperweit, 3 Starts je Minute und Benutzer, Downloadgröße höchstens 10 GiB, Platzreserve unter `DockerRootDir` (Details `INSTALL.md`), Gesamtzeit 90 min, Leerlauf 120 s.
- **Fremde Jobs:** Status und Abbruch nur für den Benutzer, der den Pull gestartet hat; fremde oder unbekannte `jobId` → `404 not_found`. Nach einem Helper-Neustart ist der Job unbekannt (`404`).

**Jobstatus:**

```json
{ "jobId": "…", "kind": "pull", "ref": "docker.io/library/nginx:1.27", "pinnedByDigest": false,
  "phase": "downloading", "outcome": null, "code": "", "message": "",
  "bytes": { "current": 41943040, "total": 73400320 }, "layers": { "total": 7, "done": 2, "cached": 1 },
  "imageId": null, "repoDigest": null, "startedAt": "2026-11-28T14:00:00Z", "updatedAt": "2026-11-28T14:00:12Z" }
```

- `phase`: `starting`, `downloading`, `extracting`, `verifying`, `done`. `outcome`: `null` (läuft), `pulled`, `failed`, `cancelled`.
- `bytes.total` ist die bisher bekannte Summe und kann wachsen; bis `extracting` zeigt die Oberfläche „x von mindestens y“. `layers.cached` zählt bereits vorhandene Layer, `done` enthält sie.
- `imageId` (`sha256:…`) und `repoDigest` nur bei `pulled`. Erfolg heißt: Strom ohne Fehler **und** das Image existiert danach mit Plattform des Servers (bei Digest-Referenz in `RepoDigests`).
- `message` ist ein fester deutscher Text ohne Registry-Rohtext. Das Frontend zeigt `pull.code.<code>` aus `de.json`.

Job-Codes (nur im Feld `code` des Jobstatus, keine HTTP-Fehlercodes):

| `outcome` | `code` | Bedeutung |
|---|---|---|
| `pulled` | – | Image geladen |
| `cancelled` | `cancelled` · `shutdown` | Abbruch durch den Nutzer · Helper wurde beendet (nur im Audit sichtbar) |
| `failed` | `image_not_found` | Image nicht gefunden oder kein Zugriff (Docker unterscheidet das nicht verlässlich) |
| `failed` | `registry_auth_failed` | Die Registry hat die gespeicherte Anmeldung abgelehnt; sie pausiert bis zum erneuten Speichern |
| `failed` | `registry_rate_limited` · `registry_unreachable` | Registry begrenzt Downloads · nicht erreichbar |
| `failed` | `platform_unavailable` | Kein Image für die Plattform des Servers; ein schon geladenes bleibt gespeichert |
| `failed` | `size_limit_exceeded` · `insufficient_space` | Über 10 GiB · Platzreserve unterschritten |
| `failed` | `timeout` | Gesamtzeit oder Leerlauf überschritten |
| `failed` | `verify_failed` · `pull_failed` | Prüfung nach dem Laden oder Strom fehlgeschlagen; Details nur im Helper-Log |

Bei einem Abbruch bleiben vollständig geladene Layer im Docker-Speicher; Dockpit räumt sie nicht auf.

**SSE** (`text/event-stream`, `retry: 3000`, `X-Accel-Buffering: no`): `dockpitd` pollt den Helper je Stream jede Sekunde mit dem Token der eigenen Sitzung und prüft vorher Sitzung und Verwaltungszugriff ohne Verlängerung. Höchstens 2 Pull-Streams je Sitzung und 8 gesamt (zusätzlich zu den System-Streams) → `503 too_many_streams`.

| Ereignis | Inhalt | Bedeutung |
|---|---|---|
| `event: status` | Jobstatus | nur bei Änderung |
| `event: done` | Endstatus | `outcome` gesetzt, danach schließt der Server |
| `event: error` | `{"error":"elevation_required"}` | Verwaltungszugriff abgelaufen; nach erneuter Erhöhung neu verbinden |
| `event: error` | `{"error":"not_found"}` | Job unbekannt (z. B. Helper neu gestartet) |
| `event: error` | `{"error":"helper_unavailable"}` | 5 Abfragen in Folge fehlgeschlagen |
| `event: session` | `revoked` | Abmeldung, Stream endet |
| `: ping` | Kommentar | alle 15 s |

**Fehler:**

| HTTP | Fehlercode | Bedeutung |
|---|---|---|
| 400 | `invalid_input` | Body ungültig, zu groß oder mit unbekannten Feldern; `cancel` mit Body |
| 400 | `bad_request` | Ungültige `jobId` |
| 403 | `elevation_required`, `forbidden` | Kein Verwaltungszugriff; CSRF/Origin |
| 404 | `not_found` | Job unbekannt oder fremd |
| 409 | `pull_busy` | Ein anderer Pull läuft |
| 409 | `image_present` | Referenz lokal vorhanden, zusätzlich `imageId`; das Frontend erstellt die Vorschau neu |
| 415 | `unsupported_media_type` | JSON-Medientyp erforderlich |
| 422 | `invalid_input` | Befunde in `violations[]` an `ref`: `ref_invalid`, `ref_tag_required`, `registry_not_allowed` |
| 422 | `pull_unsupported` | `registries` fehlt oder leer, Docker-API < 1.44 (Debian 12 `docker.io` 20.10), Speicherlage unklar |
| 422 | `registry_insecure` | Registry steht in Docker unter `insecure-registries` |
| 422 | `registry_auth_failed` | `422 registry_auth_failed`: die Anmeldung dieser Registry pausiert nach einer Ablehnung; neu speichern |
| 422 | `insufficient_space` | Startreserve unter `DockerRootDir` unterschritten, kein Docker-Aufruf |
| 429 | `rate_limited` | Mehr als 3 Starts je Minute, `Retry-After: 10` |
| 500 | `internal` | Unerwartete Helper-Antwort |
| 502 | `helper_unavailable` | Helper nicht erreichbar |
| 503 | `pull_unsupported` | Edit-Modul in `dockpitd` nicht verfügbar |
| 503 | `too_many_streams` | Stream-Limit erreicht |

**Audit:** `dockpitd` schreibt `docker_image_pull_*` (Start und Abbruch immer, `config`/Status nur bei `denied`; Ergebnisse u. a. `started`, `joined`, Ablehnungscode), der Helper `helper_docker_image_pull_*` (`start`, `end` mit `outcome`, `code`, `imageId`, `repoDigest`, Bytes, Layern, Dauer; `cancel`). Beim geordneten Beenden schreibt jeder laufende Pull `end` mit `code=shutdown`. Abgelehnte Eingaben erscheinen nie roh, bei `registry_not_allowed`/`ref_tag_required` nur bereinigt und gekürzt. Nie im Audit: Registry-Rohtexte, Tokens.

### Registry-Anmeldungen

Gespeicherte Anmeldungen für private Registries, eine je Registry, höchstens 16. Nur der Helper liest die Datei (`root 0600`, unverschlüsselt). **Keine Antwort enthält ein Token, auch nicht teilweise**; Ersetzen heißt neu eingeben. Spec: [updates-registry-settings.md](specs/updates-registry-settings.md). Alle drei Routen verlangen Verwaltungszugriff (die Liste verlängert ihn nicht); `PUT` und `DELETE` zusätzlich `X-CSRF-Token` und zulässige Origin. `PUT` und `DELETE` erwarten `Content-Type: application/json`, höchstens 8 KiB, strikt dekodiert.

`{registry}`: DNS-Name in Kleinbuchstaben mit Punkt, ohne Port, kein IP-Literal. Docker Hub heißt `docker.io` (`index.docker.io` und `registry-1.docker.io` sind unzulässig).

#### `GET /api/registries`

Antwort `200`, nach Registry sortiert:

```json
[{ "registry": "ghcr.io", "username": "alex", "updatedAt": "2026-12-22T10:00:00Z", "updatedBy": "alex",
   "lastError": "", "usedBy": { "count": 1, "names": ["web-app-1"], "complete": true } }]
```

- `lastError`: `""`, `registry_auth_failed` (abgelehnt, pausiert bis zum erneuten Speichern) oder `registry_auth_mirror` (nur `docker.io`: Docker hat Mirrors, die Anmeldung wird nie mitgesendet).
- `usedBy`: alle Container mit Images dieser Registry, auch Stack-Dienste und fremde. `names` enthält höchstens 50, `count` die Gesamtzahl. `complete: false`: nicht alle Container waren lesbar, die Angabe ist unvollständig.

#### `PUT /api/registries/{registry}`

```json
{ "username": "alex", "token": "…" }
```

`username`: 1 bis 255 Byte ohne Leerraum, Steuerzeichen und `:`, nicht gleich dem Token und nicht mit dem Präfix eines Tokens. `token`: 8 bis 2048 druckbare ASCII-Zeichen ohne Leerzeichen. `dockpitd` löst den Namen selbst auf und speichert nichts. Der Helper prüft die Anmeldung mit `POST /auth`; lehnt die Registry ab, wird nichts gespeichert. Antwort `200`:

```json
{ "registry": "ghcr.io", "result": "created", "unverified": false, "registryAllowed": false }
```

- `result`: `created` oder `replaced`.
- `unverified`: gespeichert, obwohl die Registry nicht gefragt werden konnte. Kein Fehlercode.
- `registryAllowed`: die Registry steht nicht in der Policy und ist erst durch die Anmeldung freigegeben.

#### `DELETE /api/registries/{registry}`

```json
{ "confirmName": "ghcr.io" }
```

`confirmName` muss gleich `{registry}` sein. Antwort `200 {}`. Der nächste Pull läuft ohne Anmeldung.

#### Fehler

| Fehler | Bedeutung |
|---|---|
| `400 invalid_input` | Body nicht lesbar, mit unbekannten Feldern oder über 8 KiB |
| `403 elevation_required` | Kein Verwaltungszugriff |
| `403 forbidden` | CSRF/Origin |
| `415 unsupported_media_type` | Body ist nicht `application/json` |
| `422 invalid_input` | Registry, Benutzername, Token oder `confirmName` unzulässig |
| `422 registry_unreachable` | `PUT`: Name nicht auflösbar, nichts gespeichert |
| `422 registry_insecure` | `PUT`: Docker führt die Registry als unsicher, nichts gespeichert |
| `422 registry_auth_failed` | `PUT`: Die Registry lehnt die Anmeldung ab, nichts gespeichert |
| `404 not_found` | `DELETE`: keine Anmeldung für diese Registry |
| `409 credentials_full` | Schon 16 Registries gespeichert |
| `429 rate_limited` | Mehr als 5 Speichervorgänge je Minute und Benutzer, `Retry-After: 60` |
| `503 credentials_unavailable` | Die Datei ist unlesbar oder ungültig (sie wird nicht überschrieben), oder der Helper hat das Modul nicht |
| `503 docker_unavailable` | Docker nicht erreichbar |
| `500 internal` | Unerwartete Helper-Antwort |
| `502 helper_unavailable` | Helper nicht erreichbar |

**Audit:** `dockpitd` schreibt `registry_credential_set` und `registry_credential_delete` (immer) und `registry_credential_list` (nur bei `denied`), der Helper dieselben Namen mit Präfix `helper_`; vor jeder Änderung steht dort ein Eintrag mit `requested` (lässt er sich nicht schreiben, ändert sich nichts). Felder: Ergebnis, Registry, Benutzername, `created`/`replaced`, `registry_allowed`, `unverified`. Nie ein Token.

### Einzelcontainer entfernen

Entfernt einen einzelnen, **gestoppten** Container (`exited`, `created` oder `dead`) nach Vorschau und Namensbestätigung. Volumes (benannt und anonym), Bind-Quellen, Images und Netzwerke bleiben immer erhalten; die Docker-Anfrage ist fest `DELETE /v1.44/containers/<id>?force=false&v=false`. Kein Stoppen, kein `force`, keine Mehrfachauswahl. Compose- und Swarm-Container sind gesperrt (Stacks folgen mit Phase D). Spec: [container-remove.md](specs/container-remove.md). Beide Routen verlangen Verwaltungszugriff (mit Verlängerung, da ändernd), `X-CSRF-Token` und eine zulässige Origin. `{id}` wie bei [Einzelcontainer bearbeiten](#einzelcontainer-bearbeiten) (Name, volle ID oder eindeutiges Präfix ab 12 Zeichen); `dockpitd` löst sie binnen 5 s zur vollen ID auf, der Helper bekommt nur die volle ID. Alle Antworten `Cache-Control: no-store`.

| Route | Request | Erfolg |
|---|---|---|
| `POST /api/docker/containers/{id}/remove/preview` | **kein Body** (`Content-Length: 0` oder leer); ein nicht leerer Body → `400 bad_request` | `200` Vorschau (unten) mit einmaliger Nonce |
| `POST /api/docker/containers/{id}/remove` | `Content-Type: application/json`, ≤ 1 KiB, strikt `{"confirmNonce": "<22 Zeichen>", "confirmName": "<name>"}`. `confirmName` byte-genau der Name aus der Vorschau (kein Trimmen, Groß-/Kleinschreibung zählt) | `204` ohne Body – entfernt |

**Vorschau (`200`):**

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

- `state` ∈ `exited`, `created`, `dead`. `exitCode` nur bei `exited`. `createdAt`/`finishedAt` RFC 3339 oder weggelassen. `image` ist die Referenz wie angelegt, `imageId` `sha256:<64 hex>` oder leer. `dockpitManaged`: Label `io.dockpit.edit.job` vorhanden (nur Information).
- `backup`: `{"originalName", "keepUntil"}`, wenn der Container eine Dockpit-Sicherung ist, sonst `null`. `orphanedBackup`: Name der Sicherung, deren Ersatzcontainer dieser Container ist (≤ 84 Zeichen, Docker-Namensregel), sonst leer.
- `impact`: Listen nie `null`, höchstens `[]`. `writableLayerBytes` ist `null`, wenn die Größe nicht ermittelbar war (Timeout; nach einem Timeout ist die Größenabfrage für dieselbe ID 60 s ausgesetzt). Netzwerke mit ungültigem Namen oder ungültiger ID fehlen. `dependents`: Namen von Containern mit `NetworkMode=container:<dieser>`.
- **Gekürzte Listen:** Je Liste gibt es in `impact` ein Flag `bindMountsTruncated`, `namedVolumesTruncated`, `anonymousVolumesTruncated`, `networksTruncated`, `dependentsTruncated`. Es erscheint nur mit `true`; dann hat die Liste genau ihre Grenze (256 Einträge, `dependents` 32). Fehlt es, ist die Liste vollständig.
- `calls`: genau ein Eintrag, byte-genau `DELETE /v1.44/containers/<id>?force=false&v=false` mit der aufgelösten ID. Die Oberfläche zeigt ihn als Befehlsvorschau.
- `expiresAt`: Ablauf der Nonce (2 min, einmalig, an Benutzer, Verwaltungszugriff, ID und einen Fingerabdruck des Containerzustands gebunden). Abgabe oder Ablauf des Verwaltungszugriffs macht sie ungültig. Edit- und Create-Nonces gelten hier nicht.
- **Nie** in der Vorschau: Env-Werte, Labelwerte, `Cmd`, `Entrypoint`.
- **Projektion:** `dockpitd` übernimmt nur diese Felder und prüft sie (IDs, Namen, Image-ID, Warnungscodes, `calls[0]` exakt, Pfade gültiges UTF-8 ≤ 4096 Byte ohne Steuerzeichen, Listengrenzen und Flags). Jede Abweichung → `502 docker_error`, Details nur im Log.

**Warnungen** (`warnings[]`, feste Menge, Texte `remove.warning.*` in `de.json`):

| Code | Bedingung |
|---|---|
| `writable_layer_lost` | `writableLayerBytes > 0`: Dateien in der Container-Schicht gehen verloren |
| `writable_layer_unknown` | `writableLayerBytes` ist `null` |
| `anonymous_volumes_orphaned` | mindestens ein anonymes Volume; es bleibt verwaist stehen, `docker volume prune` bzw. `docker system prune --volumes` löschen es |
| `network_dependents` | `dependents` nicht leer: diese Container starten danach nicht mehr |
| `dependents_unknown` | Containerliste nicht lesbar oder über 4096 Einträge |
| `backup_becomes_orphan` | Container ist Ersatz einer gelisteten Sicherung; die Sicherung wird danach nicht mehr automatisch entfernt |
| `is_backup` | Container ist eine Dockpit-Sicherung; nach dem Entfernen streicht der Helper sie aus der Sicherungsliste |
| `restart_policy_set` | Neustart-Richtlinie `always`, `unless-stopped` oder `on-failure` |

**Ablauf von `remove`:** Der Helper prüft Verwaltungszugriff, verbraucht dann die Nonce, vergleicht `confirmName`, nimmt die helperweite Job-Sperre, liest den Container frisch und vergleicht den Fingerabdruck (gestartet und wieder gestoppt, umbenannt, neu angelegt → `409 conflict` bzw. `404 not_found`). Unmittelbar vor dem `DELETE` schreibt er synchron das Audit `remove_start`. Der Docker-Aufruf läuft vom Request entkoppelt (30 s), ein abbrechender Client hinterlässt nie einen Zustand ohne Audit. Startet jemand den Container auf der Konsole noch kurz vor dem `DELETE`, lehnt Docker wegen `force=false` ab (`409 conflict`). Das Entfernen ist synchron (kein Job); die Gesamtfrist in `dockpitd` beträgt 58 s ab Request.

**Grenzen:**

- Vorschau: je Benutzer 1 gleichzeitig, helperweit 2, 6 je Minute und Benutzer → `429 rate_limited`, `Retry-After: 2`. Eigene Zählung, getrennt vom Vorschau-Limit für Bearbeiten und Anlegen.
- Nonces: gemeinsamer Speicher mit Bearbeiten/Anlegen, je Benutzer 4, gesamt 32 offen → `429 too_many_confirmations`, `Retry-After: 2`.
- `remove`: kein eigenes Limit (jede Entfernung braucht eine Vorschau); helperweit eine Entfernung zugleich, gegenseitig ausgeschlossen mit Bearbeiten-/Anlegen-Jobs, Recovery, Aufräumlauf und geprüftem Start (`409 busy`, `Retry-After: 2`). Während des Entfernens ergeben Start/Stopp/Neustart derselben ID `409` (Klartext `edit in progress`).

**Fehler** (feste Whitelist aus Status und Code; jede andere Helper-Antwort wird zu `502 docker_error`):

| HTTP | Fehlercode | Bedeutung |
|---|---|---|
| 400 | `bad_request` | Ungültige `{id}`; Vorschau mit nicht leerem Body |
| 400 | `invalid_input` | `remove`-Body ungültig, zu groß oder mit unbekannten Feldern (z. B. `force`, `v`) |
| 401 | `unauthorized` | Keine Sitzung |
| 403 | `forbidden` | CSRF-Token oder Origin ungültig |
| 403 | `elevation_required` | Kein Verwaltungszugriff → Erhöhungsdialog |
| 403 | `denied` | Nonce abgelaufen, verbraucht, fremd oder `confirmName` abweichend → neue Vorschau |
| 404 | `not_found` | Containerreferenz unbekannt oder mehrdeutig bzw. Container inzwischen entfernt (Audit `already_gone`) |
| 409 | `container_not_stopped` | Container läuft; zusätzlich `state` ∈ `running`, `paused`, `restarting`, `removing` (andere Werte entfallen) |
| 409 | `edit_in_progress` | Container durch einen Bearbeiten-/Anlegen-Job oder offenen Journal-Eintrag gesperrt |
| 409 | `busy` | Job-Sperre belegt oder Helper-Journal unlesbar, `Retry-After: 2` |
| 409 | `conflict` | Container hat sich seit der Vorschau verändert oder Docker meldet `409` |
| 415 | `unsupported_media_type` | `remove` ohne `application/json` |
| 422 | `remove_refused` | Compose- oder Swarm-Container, Befunde in `violations[]` (unten) |
| 422 | `remove_unsupported` | Docker-API < 1.44 (Debian 12 `docker.io` 20.10) oder Inspect unbrauchbar |
| 429 | `rate_limited`, `too_many_confirmations` | Vorschau-Limit bzw. zu viele offene Bestätigungen, `Retry-After: 2` |
| 502 | `docker_error` | Docker-Fehler (`400`/`500`), unbekannte oder ungültige Helper-Antwort, Programmfehler im Helper |
| 502 | `helper_unavailable` | Helper nicht erreichbar |
| 503 | `docker_unavailable` | Docker-Socket nicht erreichbar |
| 503 | `remove_unavailable` | Edit-Modul im Helper aus (Policy ungültig, Zustandsverzeichnis fehlt) oder älterer Helper ohne Entfernen-Route |
| 504 | `remove_timeout` | Ausgang unklar (Docker antwortet nicht rechtzeitig, Entfernung läuft noch oder 58-s-Frist von `dockpitd` abgelaufen); die Containerliste zeigt das Ergebnis |

Fehler haben die Form `{"error":"<code>","message":"…"}`; `message` ist ein fester deutscher Text ohne Docker-Rohtext, das Frontend verzweigt nur über `error`. Bei `remove_refused` enthält `violations[]` Einträge `{"code":"compose_managed","project":"media"}` oder `{"code":"swarm_managed"}`. `project` erscheint nur, wenn der Labelwert die Compose-Projektnamensregel `^[a-z0-9][a-z0-9_-]{0,62}$` erfüllt; die Ablehnung bleibt auch ohne `project`.

**Audit:** `dockpitd` schreibt `docker_remove_preview` und `docker_remove` (Ende), der Helper `helper_docker_remove_preview`, `helper_docker_remove_start` (synchron vor dem `DELETE`) und `helper_docker_remove`. Ein `remove_start` ohne zugehöriges `remove` zeigt einen Helper-Absturz während des Aufrufs an; der Ist-Zustand steht dann in Docker. Felder: Benutzer, Container-ID, Name, `image_old`, `image_id_old`, `mounts` (`{kind, source, target}` mit `kind` ∈ `bind`, `volume`, `anon`), `codes` (Befunde und Warnungen, nie der Compose-Projektname; Zustände als `state_<Status>` nur für die Docker-Zustände `created`, `running`, `paused`, `restarting`, `removing`, `exited`, `dead`, sonst `state_other`), `outcome` (u. a. `success`, `removed`, `already_gone`, `denied`, `not_stopped`, `refused`, `locked`, `busy`, `conflict`, `unsupported`, `unavailable`, `rate_limited`, `timeout`, `docker_error`), `note` (`name_mismatch`, `docker_conflict`, `verified_after_timeout`, `removal_in_progress`, `outcome_unknown`, `backup_list_stale`). Nie im Audit: Nonce, Token, eingetippter Name, Env-/Labelwerte, Docker-Rohtexte. Das Erfolgs-Audit des Helpers kommt bei `204` intern im Header `X-Dockpit-Edit-Audit-Event`; `dockpitd` reicht ihn nie an den Browser weiter.

### Stacks

Compose-Stacks anlegen, prüfen und bereitstellen (Meilenstein 0.5, Phase D). Spec: [stack-apply.md](specs/stack-apply.md) §15. `dockpitd` parst **kein** YAML: Es prüft Name, Größe und Kodierung, leitet strikt dekodierte Bodies neu serialisiert an den Helper weiter (eigener Helper-Client, Timeout 30 s) und prüft jede Antwort (Projektion). Alle Antworten `Cache-Control: no-store`. Schreibende Routen verlangen zusätzlich `X-CSRF-Token` und eine zulässige Origin.

`{name}`: `^[a-z0-9][a-z0-9_-]{0,31}$`, ohne `-dockpit-bak-` (Compose-Projektnamensregel, sonst `400 bad_request`, der Helper wird nicht gefragt). `{jobId}`: `^[A-Za-z0-9_-]{22}$` (sonst `400 bad_request`).

| Route | Zugriff | Request | Erfolg |
|---|---|---|---|
| `GET /api/docker/stacks` | Session | – | `200` Liste (unten) |
| `GET /api/docker/stacks/{name}/status` | Session | – | `200` ein Listeneintrag |
| `GET /api/docker/stacks/{name}` | Verwaltungszugriff | – | `200` Entwurf und Metadaten |
| `PUT /api/docker/stacks/{name}` | Verwaltungszugriff | ≤ 1600 KiB, `{"yaml": "<≤ 256 KiB>", "baseRevision": "<43 Zeichen oder leer>", "projectDirectory"?: "…"}` | `200 {"revision", "findings"}` |
| `POST /api/docker/stacks/{name}/validate` | Verwaltungszugriff | ≤ 1600 KiB, `{"yaml": "<≤ 256 KiB>", "projectDirectory"?: "…"}` | `200 {"valid", "findings", "missingImages"}` |
| `POST /api/docker/stacks/{name}/prepare` | Verwaltungszugriff | ≤ 3328 KiB, `{"yaml", "projectDirectory", "envFiles": {"<Compose-Pfad>": "<Inhalt>"}}` | `200 {"yaml", "availableProfiles", "findings"}` |
| `POST /api/docker/stacks/{name}/import` | Verwaltungszugriff | ≤ 1600 KiB, `{"yaml": "<≤ 256 KiB>"}` | `200 {"revision", "findings", "envFiles", "envFilesTruncated"}` (unten) |
| `POST /api/docker/stacks/{name}/preview` | Verwaltungszugriff | ≤ 1 KiB, `{"revision": "<43>", "waitSeconds": 10…120, "keepBackup": false, "profiles": ["migration"]}` | `200` Vorschau mit Nonce |
| `POST /api/docker/stacks/{name}/apply` | Verwaltungszugriff | ≤ 1 KiB, `{"confirmNonce": "<22>", "confirmName": "<name>"}` | `202 {"jobId"}` |
| `POST /api/docker/stacks/{name}/discard/preview` | Verwaltungszugriff | **kein Body** | `200 {"name", "revision", "size", "savedAt", "savedBy", "confirmNonce", "expiresAt", "volumes", "warnings"}` |
| `POST /api/docker/stacks/{name}/discard` | Verwaltungszugriff | ≤ 1 KiB, `{"confirmNonce": "<22>", "confirmName": "<name>"}` | `204` ohne Body |
| `POST /api/docker/stacks/{name}/remove/preview` | Verwaltungszugriff | ≤ 1 KiB, `{"deleteVolumes": false}` | `200` Plan und Nonce ([Stack entfernen](#stack-entfernen)) |
| `POST /api/docker/stacks/{name}/remove` | Verwaltungszugriff | ≤ 1 KiB, `{"confirmNonce": "<22>", "confirmName": "<name>"}` | `202 {"jobId"}` |
| `GET /api/docker/stack-jobs/{jobId}` | Verwaltungszugriff **ohne Verlängerung** | – | `200` Jobstatus |

**Bodies:** `Content-Type: application/json` (sonst `415`), genau ein JSON-Wert, keine unbekannten Felder, keine doppelten Schlüssel, gültiges UTF-8. Das YAML-Feld darf höchstens 256 KiB lang sein (nach dem Dekodieren). Verstöße → `400 invalid_input`. `waitSeconds` außerhalb 10…120 → `422 invalid_input` mit `findings: [{"code":"invalid_value","path":"request"}]`.

**Große Bodies (SA-18, ST-37):** Die Grenze von 1600 KiB für `save`, `validate` und `import` gilt erst **nach** Sitzungs- und Erhöhungsprüfung; davor gilt die globale Grenze von 4 KiB. Ohne Sitzung (`401`) oder ohne Verwaltungszugriff (`403`) wird der Body nicht gelesen. Höchstens **zwei** große Bodies werden in `dockpitd` gleichzeitig gelesen und an den Helper weitergereicht; jede weitere Anfrage mit großem Body erhält sofort `429 rate_limited` mit `Retry-After: 2`. Dazu kommen die Limits des Helpers (`save` 20/min je Benutzer, `validate` und `preview` gemeinsam 1 gleichzeitig je Benutzer, 6/min).

**Vorbereitung:** Für `prepare` gelten nach der Erhöhung höchstens 3328 KiB JSON-Body, 32 Env-Dateien mit je höchstens 64 KiB und zusammen höchstens 256 KiB. `prepare` löst relative Bind-Pfade gegen den angegebenen absoluten Linux-Projektordner auf. `envFiles` enthält gezielt hochgeladene Inhalte unter den exakten Referenzpfaden des YAML. Unterstützt wird die Langform von `env_file` mit `path`, `format: raw` und optional `required`. Die Werte werden mit `environment` zusammengeführt, wobei explizite Werte Vorrang haben. Die Antwort enthält selbstständiges YAML einschließlich der Env-Werte und benötigt dieselbe vertrauliche Behandlung wie der Entwurf. Die Operation liest keine Hostdateien und startet keine Container.

**`env_file`, Projektordner, relative Binds** ([Spec](specs/stack-env-folders.md) §3, §4):

- Im Editor gilt für `env_file` nur die Langform mit `path`, `format: raw` und optional `required`. Die Kurzform meldet `key_unsupported`, ein anderes Format `invalid_value`.
- `validate`, `preview`, `apply` und das Stack-Update lesen die Dateien vom Host, **nur** aus wirksamen Oberflächen-Freigaben des handelnden Admins oder aus `secretRoots`-Wurzeln (eine Wurzel eines `secretRootOwners`-Benutzers nur für diesen). Der Projektordner ist keine Lesewurzel. Grenzen: 32 Dateien, 64 KiB je Datei, 256 KiB, 256 Variablen je Dienst, 5 s. `environment` überschreibt `env_file`.
- Der Entwurf bleibt byte-gleich; Werte stehen nie in Ablage, Journal, Audit, Log oder Antwort.
- `projectDirectory` (≤ 512 Byte): absolut und sauber, ohne `\` und `:`, unter `/home/<benutzer>/` ohne Punkt-Segmente oder unter einer `bindRoots`-Wurzel. Bei `save` behält ein fehlendes Feld den Wert, `""` entfernt ihn. Ein unzulässiger Wert ergibt bei `save` `422 stack_invalid` mit Befund `{"code":"invalid_value","path":"projectDirectory"}`. Er wird nie geöffnet.
- Relative Bind-Quellen (`./`, `../`, Langform) werden am Projektordner aufgelöst und danach wie absolute geprüft. Ohne Projektordner: Befund `bind_relative` bzw. bei relativem `env_file` `required_missing`. `~` bleibt `bind_relative`.
- `GET /api/docker/stacks/{name}` liefert zusätzlich `projectDirectory` und `deployed.projectDirectory`. Das Stack-Update nutzt nur den bereitgestellten Ordner.
- Haben sich Env-Dateien, Entwurf oder Projektordner seit der Vorschau geändert, antwortet `apply` mit `409` (`conflict` bzw. `stack_revision_conflict`). Geänderte Werte beim Stack-Update ergeben `stack_out_of_sync`. Ein belegter Leser ergibt `429`.

**Profile:** Die Vorschau plant Dienste ohne Profil und Dienste aus den ausdrücklich ausgewählten `profiles`. Die Auswahl wird an die Bestätigungsnonce gebunden. Die Profilauswahl aktiviert keine abhängigen Dienste außerhalb dieser Auswahl. Abhängigkeiten auf inaktive Dienste werden als Befund zurückgegeben. Nicht ausgewählte Dienste werden durch die Bereitstellung erhalten.

**Import:** Übernimmt ein bestehendes Compose-Projekt anhand des hochgeladenen YAML und seines aktuellen Docker-Inventars. Bei laufenden Diensten können `env_file`-Werte und relative Bind-Quellen aus den zugehörigen Docker-Inspect-Daten aufgelöst werden. Für Dienste ohne laufenden Container löst der Helper relative Bind-Quellen gegen den Projektordner auf und liest `env_file` vom Host. Der Projektordner stammt ausschließlich aus dem Label `com.docker.compose.project.working_dir` der Projekt-Container, der Request enthält dafür kein Feld. Uneinheitliche oder ungültige Werte ergeben den bestehenden Code `stack_state_ambiguous`. Gelesen werden nur Dateien im Projektordner, unter einer für den angemeldeten Admin wirksamen Oberflächen-Freigabe ([Secrets-Ordner](#secrets-ordner)) oder unter einer in der Policy freigegebenen `secretRoots`-Wurzel (Langform mit `format: raw`, relativer oder absoluter Pfad, reguläre Datei ohne Symlink und Hardlink, ≤ 64 KiB, höchstens 32 Dateien und 256 KiB je Import). Verstöße erscheinen als Befunde (`findings`), darunter der neue Befundcode `env_file_outside_project` (`stackFindings.env_file_outside_project` in `de.json`). Die wirksamen Env-Werte werden Teil des gespeicherten Entwurfs und sind danach eingefroren. Das Audit `stack_import` enthält `env_files` (relative Namen, ohne Dateien aus Oberflächen-Freigaben), `env_files_secret` (Anzahl der aus einer `secretRoots`-Wurzel oder Oberflächen-Freigabe gelesenen Dateien), `env_files_dropped` und `env_files_rejected` (Anzahlen), nie Pfade oder Inhalte (Spec §7.5.1). Von Dateien aus Oberflächen-Freigaben stehen dort nur die Anzahl (`env_files_ui`) und die Ordner-`id` (`env_folder_ids`), keine Namen ([Spec Secrets-Ordner](specs/stack-folders.md) §11). Die Übernahme prüft die Ressourcenidentitäten erneut vor dem Speichern. Der Import schreibt den Entwurf und bindet die Identität der vorhandenen Ressourcen an den Stack. Er verändert keine Docker-Ressourcen. Änderungen werden über die reguläre Vorschau und Bereitstellung ausgeführt.

**Absolute `env_file`-Pfade (nur beim Import):** Der Pfad muss sauber geschrieben sein (`path.Clean(p) == p`), sonst Befund `invalid_value`; er wird nicht bereinigt. Er muss im Projektordner oder in einer wirksamen Oberflächen- oder Policy-Wurzel liegen (segmentweise verglichen, die Wurzel selbst zählt nicht), sonst `env_file_outside_project`. Im Übrigen gelten dieselben Prüfungen wie für relative Pfade. `prepare` und die übrigen Wege sind unverändert.

**Antwort des Imports:**

```json
{
  "revision": "…",
  "findings": [],
  "envFiles": [{ "service": "app", "name": "quittly.env", "source": "ui" }],
  "envFilesTruncated": false
}
```

- `envFiles` ist immer ein Array, `envFilesTruncated` ist immer vorhanden.
- `source` ∈ `project`, `ui`, `policy`. `name` ist relativ zum Projektordner (`project`) bzw. zur Wurzel (`ui`, `policy`), nie ein absoluter Pfad. Dateiinhalte erscheinen nie.
- Die Liste enthält nur tatsächlich vom Host gelesene Dateien, jede je Dienst einmal. Dienste mit laufendem Container und fehlende optionale Dateien (`required: false`) erscheinen nicht.
- Grenzen: 512 Einträge und zusammen 64 KiB Namen. Wird gekürzt, ist `envFilesTruncated: true`.

**Liste (`GET /api/docker/stacks`):**

```json
{
  "stacks": [
    {
      "name": "media", "state": "ok", "deployed": true, "draftDiffersFromDeployed": false,
      "lastOutcome": "applied", "applying": false,
      "services": [
        { "service": "app", "containerName": "media-app-1", "image": "ghcr.io/x/app:2.1",
          "state": "running", "health": "healthy", "sync": "in_sync" }
      ],
      "orphanedServices": 0
    }
  ],
  "unmanagedProjects": ["nextcloud"],
  "dockerUnavailable": true
}
```

- Nur Namen, Zustände, Anzahlen und Image-Referenzen; keine IDs, Ports, Mounts, Labels oder Env (E7). `dockerUnavailable` fehlt, wenn Docker erreichbar war; sonst haben alle Stacks `services: []`.
- `imported: true` kennzeichnet einen übernommenen Stack. Vor seiner ersten Bereitstellung durch Dockpit ist `deployed: false`; die Statusliste zeigt die übernommenen Dienste bereits an.
- `state` ∈ `ok`, `broken`. `lastOutcome` ∈ leer, `applied`, `rolled_back`, `rollback_failed`, `interrupted`, `removed`, `remove_partial`. Dienst-`state` ∈ `running`, `exited`, `created`, `paused`, `restarting`, `removing`, `dead`, `missing`; `health` ∈ `healthy`, `unhealthy`, `starting`, `none`; `sync` ∈ `in_sync`, `drift`, `unknown`. `image` ist leer, wenn nur eine lokale Image-ID bekannt ist.
- Höchstens 64 Stacks, 16 Dienste je Stack, 64 `unmanagedProjects` (Compose-Projektnamensregel RM-4).

**Entwurf (`GET /api/docker/stacks/{name}`):** Bei übernommenen Stacks enthält die Antwort zusätzlich `imported: true`. `{"name", "draft": {"yaml", "revision", "savedAt", "savedBy"}, "deployed": {"revision", "deployedAt", "deployedBy"} | null, "draftDiffersFromDeployed", "state", "lastOutcome"}`. Das bereitgestellte YAML wird nicht geliefert. `draft` kann bei `state: "broken"` fehlen. Der Entwurf kann Geheimnisse enthalten: Er bleibt im Speicher der Editor-Komponente, nie in `localStorage`, URL oder globalem Store (E5). `dockpitd` prüft das YAML der Antwort (gültiges UTF-8, ≤ 256 KiB), sonst `502 docker_error`.

**Befunde (`findings[]`):** `{"code", "path", "line", "column", "service"?, "relatedLine"?}`. `code` aus der festen Liste der Spec §14 (Texte `stackFindings.<code>` in `de.json`), `path` ≤ 256 Byte ohne Steuerzeichen, `line`/`column` ab 1, `0` ohne Position. Befunde beim Speichern blockieren nur bei `422 yaml_invalid` (Struktur, Stufen 1–3); spätere Befunde werden zurückgegeben, der Entwurf ist trotzdem gespeichert. `version_obsolete` und `network_external_create` sind Hinweise; sie machen `valid` nicht `false`.

**Fehlende externe Netzwerke** ([Spec §7](specs/stack-env-folders.md)): Fehlt ein `external`-Netzwerk, legt das Bereitstellen es als einfaches IPv4-Bridge-Netz mit einem Subnetz aus Dockers Pool an. `validate` meldet das als `network_external_create` (`path` `networks.<key>`), die Vorschau führt es in `networksCreated` mit `external: true` und leeren `subnets`. Das Netzwerk trägt keine Compose- oder Stack-Labels, gehört keinem Stack und bleibt beim Entfernen stehen; ein Rollback entfernt es nur, solange kein Container daran hängt. Nicht angelegt (Befund `network_external_missing`): `bridge`, `host`, `none`, Namen wie eine ID (12 bis 64 Hex-Zeichen), `default` und Namen, die mit `<stack>_` eines vorhandenen Stacks beginnen. Der Import legt nichts an und lehnt ein fehlendes externes Netzwerk mit `422 stack_invalid` (`network_external_missing`) ab.

**Fehlende Bind-Ordner** ([Spec §5](specs/stack-env-folders.md)): Fehlt die Quelle eines beschreibbaren Binds im Home des handelnden Admins, legt das Bereitstellen die Ordner als dieser Admin an (`0700`, höchstens 64 je Lauf), bevor es etwas anderes ändert. Nicht angelegt (`bind_source_missing` bleibt): schreibgeschützte Binds, `~/bin`, ein Zielname mit Punkt, Pfade außerhalb der Form für Secrets-Ordner (höchstens 8 Ebenen unter dem Home; Namen nur aus `A-Z a-z 0-9 . _ -`, ohne führenden Punkt oder Bindestrich, höchstens 64 Zeichen), Pfade in, über oder unter einem Secrets-Ordner, Vorfahren mit setgid, Default-ACL, fremdem Besitzer oder Mountgrenze, ein Host ohne systemd oder D-Bus. `validate` meldet für anlegbare Ordner keinen Befund, ein Update legt nichts an. Läuft ein Dienst mit anderer numerischer UID (`user` oder Image), nennt `chownCommand` den Befehl zum Kopieren (Warnung `bind_owner_manual`); für geschützte IDs und Namen gibt es keinen, ebenso wenig, wenn ein Dienst oder vorhandener Container einen Ordner darüber beschreibbar einbindet. Gehört die ID einem Host-Konto oder einer Host-Gruppe, stehen deren Namen in `chownAccount` und `chownGroup`; die Oberfläche warnt dann. Beim Rückbau verschwinden nur leere, selbst angelegte Ordner, sonst steht `folder_kept` in `notes`. Das Audit nennt die Pfade (`folders`).

**Vorschau (`200`):** wie Spec §10.2: `confirmNonce`, `expiresAt` (2 min, einmalig), `confirmName`, `stack`, `revision`, `order`, `services[]` mit `service`, `containerName`, `action` (`create`, `unchanged`, `start`, `replace`), `oldId` (64 hex, nicht bei `create`), `image`, `imageId`, `changes`, `adjustments`, `networks[{name, project, aliases}]`, `impact` (nur bei `replace`), `warnings`; dazu `keepBackup`, `estimatedSeconds`, `budgetSeconds`, `networksCreated[{name, subnets, external}]`, `volumesCreated`, `orphanedServices[{service, containerId, name}]`, `warnings` (`orphaned_services`) und `calls` (≤ 512 Zeilen). Dienst-Warnungen: `rollback_data_compat` (je Dienst sichtbar zeigen, E8), `healthcheck_start_period_exceeds_wait`, `diff_unavailable` sowie die Warnungen aus Bearbeiten und Anlegen. Sensible Werte stehen nur in `changes` mit `sensitive: true` und werden maskiert angezeigt.

**Zusätzliche Felder der Vorschau und Update-Vorschau** (jeweils nur, wenn vorhanden):

- `projectDirectory`; `relativeBinds[{service, target, path}]` mit dem aufgelösten absoluten Pfad.
- `envFiles[{service, image, path, source}]` mit absolutem Pfad und `source` ∈ `ui`, `policy`, nie Inhalte.
- Bei Diensten mit `env_file` (im Entwurf oder im bereitgestellten Stand) sind `old` und `new` aller `env`-Änderungen und -Anpassungen leer. `changes[]` trägt dann `kind` ∈ `added`, `changed`, `removed`.
- Warnung `draft_foreign_author` mit `draftSavedBy` und `draftSavedAt`: Ein anderer Admin hat Entwurf oder Projektordner gespeichert, und gelesen wird mit Rechten, die nur dem Handelnden gehören, oder es werden Ordner in seinem Home angelegt. Die Oberfläche verlangt dafür eine eigene Bestätigung. Nur in der Bereitstellungs-Vorschau.
- `foldersCreated[{path, owner, mode, services, chownCommand?, chownAccount?, chownGroup?}]` und Warnung `bind_owner_manual` (siehe unten); beides nur in der Bereitstellungs-Vorschau.

**Jobstatus (`GET /api/docker/stack-jobs/{jobId}`):**

```json
{
  "jobId": "…", "kind": "stack", "stack": "media",
  "phase": "services", "outcome": null, "currentService": "app",
  "services": [{ "service": "app", "action": "replace", "phase": "new_started" }],
  "code": "", "message": "Stack wird bereitgestellt.", "step": "", "notes": []
}
```

- `kind` ∈ `stack` (Bereitstellen), `stack_update` ([Stack aktualisieren](#stack-aktualisieren)), `stack_remove` ([Stack entfernen](#stack-entfernen), mit eigenen Werten).
- `phase` ∈ `prepared`, `networks`, `volumes`, `retag` (nur Update), `services`, `committing`, `committed`, `rolling_back`. `outcome` ∈ `null`, `applied`, `rolled_back`, `rollback_failed`, `interrupted`. Dienst-`phase` wie beim Bearbeiten, zusätzlich `rolled_back`.
- `step` (fehlgeschlagener Schritt, sonst leer oder fehlend) aus festem Katalog: `network_create`, `volume_create`, `service`, `commit_backups`, `commit_deployed`, `commit_metadata`, `commit`, `rollback`, `disable_restart`, `stop_old`, `rename_old`, `create_new`, `start_new`, `start_existing`, `verify_new`, `network_check`, `network_verify`, `check_binds`, `create_folders`, `retag`, `unknown`, außerdem `networks`, `volumes`, `services` (Journal beim Phasenwechsel nicht schreibbar). `code` ∈ leer, `stack_storage_invalid`, `timeout`, `network_subnet_overlap`, `network_subnet_host_overlap`, `network_subnet_not_private`, `network_ipv6_requires_subnet`, `network_config_changed`, `invalid_value`. `notes` ⊂ `backup_not_removed`, `backup_not_listed`, `network_kept`, `volumes_created_kept`, `image_changed`, `folder_kept`. `message` ist ein fester deutscher Text. Bei Laufzeitfehlern zusätzlich `exitCode` und `lastState` (`created`, `exited`, `restarting`, `unhealthy`).
- **Polling:** Die Oberfläche fragt jede Sekunde ab. Die Abfrage **verlängert den Verwaltungszugriff nicht** (IP-1). Läuft er ab (15 min ohne ändernde Aktion), antwortet die Route `403 elevation_required`, ohne den Helper zu fragen; lehnt der Helper die Freigabe ab, verwirft `dockpitd` sie lokal und antwortet ebenso. Die Oberfläche **beendet dann das Polling** und zeigt „Verwaltungszugriff abgelaufen“ (D4-3). Der Job läuft im Helper weiter; nach erneuter Erhöhung kann der Status wieder abgefragt werden, solange der Helper ihn aufbewahrt (16 Jobs, 1 h).
- Ein unbekannter Job und der Job eines anderen Benutzers ergeben dasselbe `404 not_found`.

**Projektion (wie RM-10):** `dockpitd` übernimmt nur bekannte Felder und prüft sie: Codes nur aus der Whitelist unten und aus der Befundliste, Stack-, Dienst- und Containernamen nach ihren Regeln, IDs `^[a-f0-9]{64}$`, Image-IDs `^sha256:[a-f0-9]{64}$`, Image-Referenzen nach der Referenzgrammatik, Subnetze als CIDR, Pfade und Aufrufzeilen gültiges UTF-8 ohne Steuerzeichen, Listen innerhalb der Grenzen der Spec §8 (16 Dienste, 8 Netzwerke, 32 Volumes, 512 Aufrufe, 1024 Befunde). Im Jobstatus werden `phase`, `outcome`, `code`, `step`, `message`, `notes`, Dienstphasen und Aktionen gegen feste Kataloge geprüft. Jede Abweichung → `502 docker_error`, Details nur im Server-Log.

**Fehler** (feste Whitelist, jede andere Kombination → `502 docker_error`):

| Status | `error` | Bedeutung |
|---|---|---|
| 400 | `bad_request` | `{name}` oder `{jobId}` ungültig |
| 400 | `invalid_input` | Body ungültig, zu groß oder YAML > 256 KiB / kein gültiges UTF-8 |
| 403 | `elevation_required` | Verwaltungszugriff fehlt oder abgelaufen (auch vom Helper; dann verwirft `dockpitd` die Freigabe) |
| 403 | `denied` | Bestätigung ungültig oder abgelaufen |
| 404 | `stack_not_found` | Stack existiert nicht |
| 404 | `not_found` | Job unbekannt oder gehört einem anderen Benutzer |
| 409 | `stack_exists` | Anlegen (`baseRevision` leer) eines vorhandenen Namens |
| 409 | `stack_revision_conflict` | Entwurf wurde inzwischen geändert |
| 409 | `stack_name_foreign` | Compose-Projekt dieses Namens muss vor dem Bearbeiten importiert werden |
| 409 | `stack_state_ambiguous` | Projekt nicht eindeutig bestimmbar: mehrere Container je Dienst, oder beim Import ein Container-Label `working_dir`, dem nicht zu trauen ist (Image trägt dasselbe Label oder ist nicht prüfbar) |
| 409 | `stack_service_state` | Dienst ist `paused`, `restarting`, `removing` oder `dead`; zusätzlich `service` und `state` |
| 409 | `stack_storage_invalid` | Ablage des Stacks unbrauchbar |
| 409 | `stack_deployed` | Verwerfen eines bereitgestellten Stacks oder eines Stacks mit Containern oder Netzwerken |
| 409 | `busy`, `conflict`, `port_in_use`, `edit_in_progress` | anderer Vorgang läuft (`busy` mit `Retry-After: 2`), Plan hat sich geändert, Port belegt, Container gesperrt |
| 422 | `yaml_invalid`, `stack_invalid` | Struktur- bzw. Inhaltsfehler, mit `findings` (Befundcode `env_file_outside_project`: `env_file` eines Dienstes ohne Container liegt weder im Projektordner noch unter einer wirksamen Oberflächen-Freigabe oder `secretRoots`-Wurzel) |
| 422 | `stack_limit`, `stack_unsupported` | mehr als 64 Stacks bzw. Docker-API < 1.44, Rootless oder Netlink nicht lesbar |
| 422 | `stack_budget_exceeded` | geschätzte Dauer über dem Budget; zusätzlich `estimatedSeconds`, `budgetSeconds` |
| 422 | `policy_violation`, `invalid_input`, `image_missing`, `no_changes` | Container-Richtlinie (mit `findings`), Eingabe, fehlende Images (mit `missingImages[{service, ref}]`), nichts zu tun |
| 429 | `rate_limited`, `too_many_confirmations` | Limit von `dockpitd` oder Helper, `Retry-After: 2` |
| 500 | `internal` | Programmfehler im Helper |
| 502 | `docker_error`, `helper_unavailable` | ungültige oder unbekannte Helper-Antwort bzw. Helper nicht erreichbar |
| 503 | `stack_unavailable` | Edit-Modul oder Stack-Ablage im Helper aus, oder älterer Helper ohne Stack-Routen |
| 503 | `docker_unavailable` | Docker nicht erreichbar |

Fehler haben die Form `{"error":"<code>"}` plus die genannten Zusatzfelder; es gibt keine `message`. Das Frontend verzweigt nur über `error` (Texte `errors.<code>` in `de.json`).

**Audit:** `dockpitd` schreibt `docker_stack_get`, `docker_stack_save`, `docker_stack_validate`, `docker_stack_preview`, `docker_stack_apply_start`, `docker_stack_apply_end`, `docker_stack_discard_preview` und `docker_stack_discard` mit Benutzer, Request-ID, Stack-Name (nur nach der Namensprüfung), `outcome` (`success`, `denied`, `invalid`, `policy_violation`, `conflict`, `busy`, `rate_limited`, `unavailable`, `budget_exceeded`, `discarded`, bei `apply_end` `applied`, `rolled_back`, `rollback_failed`, `interrupted`), `revision`/`deployed_revision` und Befunden als `codes` und `paths`. `preview` protokolliert je Dienst Aktion, Container und Image sowie die geänderten Pfade (Werte nur, wo sie nicht sensibel sind), angelegte Netzwerke mit Subnetzen und Volumes. `apply_start` trägt die Job-ID. `apply_end` schreibt `dockpitd` einmal je Job, sobald eine Statusabfrage einen Endzustand sieht, mit `job`, `outcome`, `step` (`<dienst>:<schritt>`), `codes` und `note`; Container-IDs, zugeteilte Subnetze und Dauer stehen im `helper_docker_stack_apply_end` des Helpers, der unabhängig vom Polling immer geschrieben wird. Statusabfragen selbst werden nicht protokolliert. Beim Import schreibt der Helper in `helper_docker_stack_import` zusätzlich `env_files` (Namen der vom Host gelesenen Env-Dateien, relativ zum Projektordner bzw. zur `secretRoots`-Wurzel; ohne Dateien aus Oberflächen-Freigaben; über den Projektordner gelesene Dateien erscheinen auch dann, wenn sie zugleich in einem freigegebenen Ordner liegen), `env_files_secret` (Anzahl der aus einer `secretRoots`-Wurzel oder Oberflächen-Freigabe gelesenen Dateien), `env_files_dropped` und `env_files_rejected` (jeweils Anzahl), bei Dateien aus Oberflächen-Freigaben außerdem `env_files_ui` (Anzahl) und `env_folder_ids` (Ordner-`id`); Host-Pfade und Dateiinhalte erscheinen nie. **Nie** im Audit oder Log: YAML, Env- und Labelwerte, `command`, `entrypoint`, `healthcheck.test`, Token, Nonces. Das Helper-Audit von `validate`, `preview`, `apply_start` und Stack-Update trägt zusätzlich `env_files_secret`, `env_files_ui`, `env_folder_ids`, `env_files_rejected` (ohne Dateinamen) und inaktive Freigaben, das von `save`, `preview` und `apply_start` `project_directory` (bei `save` mit `project_directory_old`), das von `preview` und `apply_start` bei fremdem Autor `draft_saved_by`.

### Stack entfernen

Entfernt einen bereitgestellten oder übernommenen Stack. Spec: [stack-remove.md](specs/stack-remove.md). Zugriff, Bodyregeln, Projektion und Fehlerform wie bei den [Stacks](#stacks). Der Client schickt nur Name, `deleteVolumes`, Nonce und Bestätigung.

**Vorschau (`POST /api/docker/stacks/{name}/remove/preview`, `200`):**

```json
{
  "name": "media", "deleteVolumes": false,
  "containers": [{ "service": "app", "name": "media-app-1", "class": "dockpit", "state": "running", "stopTimeout": 10 }],
  "networks": [{ "name": "media_default", "remove": true, "reason": "" }],
  "volumes": [{ "name": "media_data", "remove": false, "reason": "keep" }],
  "warnings": ["container_data_lost"],
  "uncheckedStacks": ["other"],
  "calls": ["POST /v1.44/containers/<id>/stop?t=10"],
  "estimatedSeconds": 85, "confirmNonce": "…", "expiresAt": "…"
}
```

- `containers` in Stopp-Reihenfolge. `class` ∈ `backup`, `dockpit`, `adopted`, `recreated`, `unrelated` (`unrelated` bleibt stehen). `image` und `workingDir` nur bei `recreated`. `state` ∈ `created`, `running`, `paused`, `restarting`, `removing`, `exited`, `dead`, `other`. `service` kann leer sein, `name` nur bei `unrelated`.
- `reason` ist bei `remove: true` leer, sonst ∈ `keep`, `external`, `in_use`, `not_owned`, `definition_unreadable`.
- `warnings` ⊂ `recreated_containers`, `unrelated_containers`, `anonymous_volumes_orphaned`, `network_namespace_dependents`, `draft_differs_deployed`, `volumes_data_loss`, `imported_volumes_block_name`, `references_unchecked`, `container_data_lost`.
- `uncheckedStacks` fehlt, wenn alle Definitionen lesbar waren. Netzwerke, die ein anderer Stack als `external` nennt, bleiben auch ohne `deleteVolumes` (`reason: external`); `references_unchecked` kann deshalb auch ohne die Wahl erscheinen.
- `calls` enthält nur Stoppen, `DELETE` von Containern (`force=false&v=false`), Netzwerken und Volumes (`force=false`).

**Ausführen (`POST …/remove`):** `202 {"jobId"}`. Der Plan wird neu berechnet; weicht er ab, `409 conflict`.

**Jobstatus:** `kind: "stack_remove"`, `services: []`, dazu `objects: [{"kind": "container|network|volume", "name", "result"}]`. `result` ∈ leer (offen), `removed`, `already_gone`, `kept`, `failed`. `phase` ∈ `prepared`, `stopping`, `removing`, `committing`, `committed`. `outcome` ∈ `null`, `removed`, `remove_partial`, `rolled_back`, `interrupted`. `step` ∈ leer, `stop`, `container_remove`, `network_remove`, `volume_remove`, `commit`. `notes` ⊂ `network_kept`, `volume_kept`, `restart_failed`. Nach `remove_partial` plant eine neue Vorschau nur den Rest.

**Fehler** wie bei den [Stacks](#stacks). Bedeutung hier:

| `error` | beim Entfernen |
|---|---|
| `stack_name_foreign` | nie bereitgestellt, nicht übernommen, nur fremde Ressourcen |
| `no_changes` | nichts zu entfernen |
| `stack_state_ambiguous` | widersprüchliche Labels, Swarm, mehr als 48 Container, 8 Netzwerke oder 32 Volumes, unbrauchbarer Containername |
| `stack_service_state` | ein zu entfernender Container ist `paused` oder `removing` |
| `stack_budget_exceeded` | geschätzte Dauer über 45 min |

**Verwerfen danach:** `discard` ist erlaubt, sobald kein `deployed.yaml`, keine `deployedRevision`, kein offenes Journal und keine Container oder Netzwerke mit den Labels des Stacks mehr da sind. Volumes und eine Übernahme blockieren nicht: Die Vorschau listet sie in `volumes`, `warnings` enthält `imported_volumes_block_name`, wenn eines davon ohne Dockpit-Label den Namen für eine neue Bereitstellung blockiert.

**Audit:** `docker_stack_remove_preview`, `docker_stack_remove_start`, `docker_stack_remove_end` (nicht `apply_end`), im Helper mit Präfix `helper_`, dazu `…_remove_denied` und `…_remove_recover`. Je Objekt ein Eintrag `containers.<name>`, `networks.<name>`, `volumes.<name>` in `values` (Klasse bzw. Aktion, am Ende Ergebnis). Große Stacks verteilen sich auf mehrere Ereignisse desselben Jobs, nichts wird gekürzt. `helper_docker_stack_remove_start` steht vor dem ersten Docker-Aufruf im Log.

### Secrets-Ordner

Ordner im eigenen Home, aus denen der Import `env_file`-Dateien lesen darf. Spec: [stack-folders.md](specs/stack-folders.md) §10. Vorhandene Ordner werden geprüft, freigegeben und widerrufen; auf Wunsch legt Dockpit fehlende Ordner an und entzieht Rechte, stets mit den Rechten des Admins, nie als root (Spec §7). `dockpitd` greift nie selbst auf `/home` zu, leitet strikt dekodierte Bodies neu serialisiert an den Helper weiter und prüft jede Antwort (Projektion).

Alle Routen verlangen Verwaltungszugriff; `GET` verlängert ihn **nicht**, die POSTs verlängern ihn und brauchen `X-CSRF-Token` und eine zulässige Origin. `{id}`: 16 Hex-Zeichen (sonst `400 invalid_input`). Alle Antworten `Cache-Control: no-store`.

| Route | Request | Erfolg |
|---|---|---|
| `GET /api/docker/stack-folders` | – | `200` Liste (unten) |
| `POST /api/docker/stack-folders/preview` | ≤ 1 KiB, `{"path": "compose/secrets", "create": false, "fix": "none"}` | `200` Prüfergebnis, bei `releasable` mit Nonce |
| `POST /api/docker/stack-folders/apply` | ≤ 1 KiB, `{"confirmNonce": "<22>", "confirmName": "<path>"}` | `200` Änderungen ausgeführt, Freigabe gespeichert |
| `POST /api/docker/stack-folders/{id}/revoke/preview` | **kein Body** | `200` Eintrag mit Nonce |
| `POST /api/docker/stack-folders/{id}/revoke` | ≤ 1 KiB, `{"confirmNonce": "<22>", "confirmName": "<path>"}` | `204` ohne Body |

- **Bodies:** `Content-Type: application/json` (sonst Status `415` mit `invalid_input`), strikt dekodiert, unbekannte Felder sind ein Fehler.
- **`path`:** relativ zum Home des angemeldeten Admins, 1 bis 8 Segmente nach `^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`, höchstens 255 Byte, ohne führenden oder abschließenden Schrägstrich. Ein Benutzername oder absoluter Pfad ist nicht Teil der Anfrage.
- **`create` und `fix`:** `create: true` legt fehlende Ordner des Pfads mit `0700` an. `fix` ∈ `none` (nur prüfen und freigeben), `minimal` (entfernt das Schreibrecht für Gruppe und andere), `strict` (entfernt im Freigabeordner und darin alle Rechte für Gruppe und andere). Rechte werden nie erweitert, Eigentümer nie geändert. `minimal` und `strict` entziehen auch dem Home und den Verzeichnissen auf dem Weg zum Freigabeordner das Schreibrecht für Gruppe und andere (`g-w,o-w`, Spec §7.3). `strict` kann Container aussperren, die mit einer anderen UID lesen. **`fix` immer ausdrücklich senden:** Fehlt es, gilt die Vorgabe `minimal`, und `apply` ändert Rechte.
- **Änderungen nicht verfügbar** (kein systemd als PID 1, `systemd-run`, `systemctl` oder System-D-Bus fehlt, unzulässiger Socket-Pfad des Helpers, ungültige Pending- oder Interrupted-Datei): `create: true`, `fix: "minimal"` oder `"strict"` → `503 secret_folders_unavailable` mit `"changesUnavailable": true`. Prüfen und Freigeben ohne Änderungen (`create: false`, `fix: "none"`) gehen weiter.
- **`confirmName`:** exakt der relative Pfad aus der Vorschau. Die Nonce gilt 2 Minuten, einmalig, gebunden an Benutzer, Verwaltungszugriff und entweder Freigabe oder Widerruf. Sie wird auch bei abweichendem Namen verbraucht.
- **Wirkung:** Eine Freigabe gilt nur für Importe des Admins, der sie erteilt hat. Sehen und widerrufen darf sie jeder Admin mit Verwaltungszugriff. Freigabe und Widerruf wirken ohne Helper-Neustart. Bereits in Entwürfe oder Container übernommene Werte bleiben.
- **Grenzen:** höchstens 4 Freigaben je Admin und 16 insgesamt, keine Dubletten oder Verschachtelungen je Admin. Je Admin läuft eine Prüfung zur Zeit (Zeitgrenze 5 s), insgesamt höchstens 16; es läuft höchstens ein `apply` zur Zeit. Für `preview` und `revoke/preview` gilt ein Vorschau-Limit (1 je Benutzer, 2 gesamt, 6/min).

**Liste (`GET`):**

```json
{
  "enabled": true, "changesUnavailable": false, "home": "/home/alex", "interrupted": [],
  "folders": [
    { "id": "9f2c1a7b4e0d5c36", "owner": "alex", "ownerUid": 1000, "own": true,
      "path": "compose/secrets", "source": "ui", "state": "active", "codes": [] }
  ]
}
```

- Nach einem Fehler von `GET` (besonders `502`) fragt die Oberfläche nicht von selbst erneut ab, nur auf Klick.
- `enabled`: `false`, wenn `allowUiSecretRoots` in der Policy fehlt oder `false` ist (auch bei verworfener Policy). `changesUnavailable`: `create` und `fix` sind auf diesem Host zurzeit nicht möglich (oben).
- `interrupted`: nur die eigenen Einträge zu abgebrochenen Läufen, höchstens 4, ältester zuerst: `{"path", "since", "changes": [{"op", "entry", "from", "to", "command"}], "truncated"}`. `command` stellt den alten Zustand her (bei `mkdir` `rmdir`, `from` ist leer; bei nicht passenden Namen ist `command` leer). `changes` steht in der Reihenfolge des Zurücksetzens. Ein Eintrag entfällt nur, wenn derselbe Admin denselben Pfad erfolgreich erneut anwendet.
- `home` ist leer, wenn das eigene Konto nicht zulässig ist oder nicht rechtzeitig geprüft werden kann; dann fehlen auch die Policy-Einträge.
- `ownerUid`: UID des Kontos, das die Freigabe erteilt hat (auch in `apply` und `revoke/preview`). Wurde das Konto mit anderer UID neu angelegt, ist der Eintrag unwirksam (`uid_changed`).
- `path` ist relativ zum Home des `owner`, bei `source: "policy"` relativ zum eigenen Home.
- `source` ∈ `ui`, `policy`. Policy-Einträge (nur Wurzeln unter dem eigenen Home) haben leere `id` und `owner`, `own: false` und sind nicht widerrufbar.
- `state` ∈ `active`, `blocked`, `missing`. `codes`: Befundcodes (unten) oder `switch_off`, `account`, `uid_changed`, `timeout`. Bei fremden Einträgen wird deren Home nicht durchsucht.

**Prüfergebnis (`preview`, `200`):**

```json
{
  "path": "compose/secrets", "changesUnavailable": false,
  "findings": [ { "code": "loose_mode", "entry": "compose/secrets/app.env", "mode": "0644" } ],
  "changes": [], "commands": [ "# <Ablageeintrag>: /home/alex/compose/secrets" ], "warnings": [ "loose_mode" ],
  "releasable": true, "confirmNonce": "<22>", "expiresAt": "2026-12-18T10:02:00Z"
}
```

- Ohne `releasable` fehlen `confirmNonce` und `expiresAt`. Die Antwort ist auch dann `200`. `changes` und `commands` können dann trotzdem gefüllt sein; sie sind nur Information und nicht ausführbar.
- `changes[]`: `{"op": "mkdir"|"chmod", "entry", "from", "to"}`, höchstens 200. Mit `create` oder `fix` heißt `releasable`: Nach Ausführung **aller** Änderungen bleibt kein blockierender Befund. `commands` zeigt je Änderung den gleichwertigen Befehl (keinen bei nicht passenden Namen), bei `releasable` zuletzt den Ablageeintrag. Ausgeführt werden Systemaufrufe, keine Shell.
- **Bestehende eigene Freigabe** desselben Pfads: `preview`/`apply` sind erneut erlaubt (Korrektur, `id` bleibt). Ist der Ordner freigebbar und nichts zu ändern, folgt `409 secret_folder_conflict`, außer für den Pfad liegt ein `interrupted`-Eintrag vor. Ist er nicht freigebbar, kommen die Befunde.
- `findings[]`: `code`, `entry`, optional `mode` (vier Oktalziffern) und `manualCommand` (Befehl zum Kopieren, Dockpit führt ihn nie aus). `entry` ist relativ zum Home (`.` = Home, `""` = `/` bzw. `/home`); unpassende Namen kommen escaped (nur ASCII). Höchstens 200 Befunde, blockierende zuerst.
- Befundcodes: `missing`, `group_or_other_writable`, `loose_mode`, `foreign_owner`, `acl_present`, `symlink`, `symlink_entry`, `hardlinked`, `mount_boundary`, `special_file`, `unreadable`, `name_unsupported`, `policy_overlap`, `special_bits`, `system_untrusted`, `contains_compose_files`, `tree_too_large`. Wann sie blockieren, steht in der Spec §6.
- `warnings` (in `preview` und `apply`): `loose_mode` (Dateien bleiben für andere lesbar), `contains_compose_files` (Nachbarordner sind über `../` lesbar), `sudo_chown` (ein Befehl läuft als root), `renamed_folder` (ein `mv`-Befehl; Container sehen nach Neustart den neuen leeren Ordner), `interrupted_cleared` (nur `preview`: Die Bestätigung entfernt den `interrupted`-Eintrag samt Rücksetzbefehlen).
- Die Warnungen zu `sudo` und `mv` leitet die Oberfläche je `manualCommand` aus dem Befehl selbst ab (beginnt mit `sudo ` bzw. `mv `), nicht aus `warnings`. So stehen sie auch bei `secret_folder_blocked`, dessen Antwort `findings`, aber keine `warnings` trägt. Clients machen es genauso.

**`apply` (`200`):** `{"folder": {…Listeneintrag…}, "applied": [], "undoCommands": [], "warnings": [], "create": false, "fix": "minimal"}`. `folder` hat `source: "ui"` und enthält `ownerUid`. `applied[]` hat die Form von `changes[]`; `undoCommands[]` nimmt genau diese Änderungen zurück (`chmod`, `rmdir`), Dockpit führt sie nie selbst aus. `warnings` wie bei `preview`; die Oberfläche zeigt sie auch nach der Freigabe. Ein `apply` kann bis zu 45 s dauern; `dockpitd` wartet bis zu 55 s.

**Fehlgeschlagene Änderungen:** `500 secret_folder_apply_failed` trägt `rolledBack`, `create`, `fix` und bei `rolledBack: false` `undoCommands[]`. `rolledBack: true`: Der alte Stand ist geprüft wiederhergestellt oder es wurde nichts geändert. `rolledBack: false` heißt **immer** „Ordner prüfen“, auch bei leerer oder unvollständiger `undoCommands`-Liste; die Befehle vor dem Ausführen prüfen, das Objekt kann ausgetauscht sein. Ebenso heißt `502 helper_unavailable` oder `502 docker_error` nach `apply` nicht „nicht ausgeführt“. Die Oberfläche zeigt „Ordner prüfen“ auch bei Netzwerkfehler, Abbruch, `500 internal`, einer Antwort ohne `error`-Code und einer unlesbaren Erfolgsantwort; nur ein `4xx` mit Code, `503 secret_folders_disabled`/`secret_folders_unavailable` und `rolledBack: true` belegen, dass nichts geändert blieb. Solange ein früherer Lauf nicht nachweislich beendet ist, antwortet `apply` mit `409 busy`.

**`revoke/preview` (`200`):** `{"id", "owner", "ownerUid", "own", "path", "createdAt", "confirmName", "confirmNonce", "expiresAt"}`. Weder Dateisystem noch Konto des Owners werden geprüft; Widerruf geht auch bei fehlendem Ordner und abgeschaltetem Feature.

**Fehler** (feste Whitelist aus Status und Code, jede andere Helper-Antwort → `502 docker_error`). Form `{"error":"<code>"}` plus die genannten Zusatzfelder, keine `message`:

| Antwort | Bedeutung |
|---|---|
| `400 invalid_input` | Body, `path`, `{id}` oder `confirmName` ungültig; Body bei `revoke/preview` |
| `403 elevation_required` | Verwaltungszugriff fehlt oder abgelaufen (auch vom Helper; dann verwirft `dockpitd` die Freigabe des Zugriffs) |
| `403 secret_folder_account` | Konto darf keine Ordner freigeben; zusätzlich `reason`: `name`, `lookup`, `uid`, `home`, `not_admin`, `protected_hardlinks`, `home_owner` |
| `404 secret_folder_not_found` | `id` unbekannt |
| `409 secret_folder_conflict` | Doppelt oder verschachtelt |
| `409 secret_folder_changed` | `apply`: Ordner weicht vom geprüften Stand ab; nach Änderungen ist der alte Stand wiederhergestellt |
| `409 conflict` | Nonce ungültig, abgelaufen oder verbraucht |
| `409 busy` | Eine Prüfung oder ein `apply` läuft, `Retry-After: 2` |
| `422 secret_folder_blocked` | `apply`: Vertrauensregel nicht erfüllt, mit `findings` |
| `422 secret_folder_limit` | Höchstzahl der Freigaben oder `interrupted`-Einträge erreicht |
| `429 rate_limited` | Vorschau-Limit, `Retry-After: 2` |
| `429 too_many_confirmations` | Zu viele offene Bestätigungen, `Retry-After: 2` |
| `500 secret_folder_apply_failed` | Ändern, Rückbau oder Speichern gescheitert (oben) |
| `500 internal` | Programmfehler im Helper |
| `502 docker_error` | Ungültige oder unbekannte Helper-Antwort |
| `502 helper_unavailable` | Helper nicht erreichbar |
| `503 secret_folders_disabled` | `preview`/`apply`: Schalter `allowUiSecretRoots` aus |
| `503 secret_folders_unavailable` | Ablage oder Policy unbrauchbar, Prüfung nicht abschließbar (Zeitgrenze), Helper-Modul fehlt oder Änderung angefordert (dann `changesUnavailable: true`) |

**Audit:** `dockpitd` und Helper protokollieren `docker_stack_folder_{preview,apply_start,apply,revoke_preview,revoke,denied}` (Spec §11). Die Liste protokolliert nur der Helper, und nur bei Ablehnung. Ein `GET` ohne Verwaltungszugriff weist `dockpitd` ohne Folder-Audit ab, der Helper wird dabei nicht erreicht.

### Stacks mit Docker Compose

Neuer Weg neben den bisherigen [Stacks](#stacks). Spec: [stack-compose.md](specs/stack-compose.md). Die Compose-Datei liegt im Projektordner unter dem Home eines Admins und wird mit dessen Rechten gelesen und geschrieben; Variablen samt Werten liegen beim Helper (root, `0600`).

**Zugriff:** `GET /api/docker/compose` braucht nur eine Session. Alle anderen Routen brauchen Verwaltungszugriff, schreibende zusätzlich `X-CSRF-Token`, eine zulässige Origin und `Content-Type: application/json`. `{name}`: `^[a-z0-9][a-z0-9_-]{0,31}$` ohne `-dockpit-bak-<8 Hex>`, sonst `404 stack_not_found`. Alle Antworten `Cache-Control: no-store`.

**Verfügbarkeit:** Fehlt eine Voraussetzung, antwortet die Liste weiter (`availability.ok: false`), jede andere Route mit `503 {"error":"compose_unavailable","reason":…}`. `reason`: `compose_missing`, `compose_untrusted`, `compose_outdated` (unter 2.30.2 oder nicht auswertbar), `dbus_missing`, `docker_socket_unusable`. Geprüft wird bei jeder Anfrage, nach einer Installation ist kein Neustart nötig.

| Route | Request (Grenze) | Erfolg `200` |
|---|---|---|
| `GET /api/docker/compose` | – | `{availability:{ok,reason,version,minVersion}, dockerUnavailable, home, projects[]}` |
| `GET /api/docker/compose/{name}` | – | Objekt unten |
| `POST /api/docker/compose/{name}` | `{dir, file, yaml?}` (1600 KiB) | `{revision}` |
| `PUT /api/docker/compose/{name}` | `{yaml, baseRevision}` (1600 KiB) | `{revision}` |
| `PUT /api/docker/compose/{name}/vars` | `{set:{K:V}, delete:[K], baseVarsRevision}` (512 KiB) | `{varsRevision, variables[]}` |
| `POST /api/docker/compose/{name}/vars/reveal` | `{key}` (1 KiB) | `{value}` |
| `POST /api/docker/compose/{name}/vars/import` | `{overwrite}` (1 KiB) | `{imported[], skipped[{line,reason}], varsRevision}` |
| `POST /api/docker/compose/{name}/check` | `{source, revision, profiles[], pull, waitSeconds, services[]?}` (16 KiB) | [Objekt unten](#prüfen-check) |
| `POST /api/docker/compose/{name}/deploy` | `{confirmNonce, acknowledged[], confirmName?}` (2 KiB) | **`202`** `{jobId}` ([unten](#bereitstellen-und-job)) |
| `POST /api/docker/compose/{name}/networks` | `{network, driver, parent?, subnet?, gateway?, ipRange?, confirmNonce}` (2 KiB) | `{network}` ([unten](#netzwerke-und-volumes-anlegen)) |
| `POST /api/docker/compose/{name}/volumes` | `{volume, confirmNonce}` (1 KiB) | `{volume}` |
| `POST /api/docker/compose/{name}/stop` | `{}` (1 KiB) | **`202`** `{jobId}` ([unten](#stoppen-starten-entfernen-registrierung-löschen)) |
| `POST /api/docker/compose/{name}/start` | `{}` (1 KiB) | **`202`** `{jobId}` |
| `POST /api/docker/compose/{name}/remove/preview` | `{deleteVolumes}` (1 KiB) | Vorschau ([unten](#stoppen-starten-entfernen-registrierung-löschen)) |
| `POST /api/docker/compose/{name}/remove` | `{confirmNonce, confirmName}` (1 KiB) | **`202`** `{jobId}` |
| `DELETE /api/docker/compose/{name}` | `{confirmName}` (1 KiB) | `{name}` |
| `GET /api/docker/compose-jobs/{jobId}?from=` | – | [Job-Objekt](#bereitstellen-und-job) |
| `POST /api/docker/compose-jobs/{jobId}/cancel` | `{}` (1 KiB) | `{jobId, stack}` |

**`projects[]`:** `{name, registered, adoptable, dir, file, owner, state, containers:{total,running}, foreignContainers, fileState, lastOutcome}`.

- `state`: `not_deployed`, `running`, `partial`, `stopped`, `unknown` (Docker nicht erreichbar).
- `fileState` registrierter Stacks: `ok`, `missing` (auch: keine reguläre Datei oder nicht ohne Symlink erreichbar), `owner_changed`, `storage_invalid` (dann `dir`, `file`, `owner` leer).
- `lastOutcome`: Ausgang des letzten Bereitstellens oder Entfernens: `""`, `applied`, `failed`, `cancelled`, `interrupted`, `removed`, `remove_partial`. Stoppen und Starten ändern ihn nicht.
- `foreignContainers`: Container mit dem Projektnamen, aber anderem Ordner; sie zählen nicht in `containers`.
- `home` ist das Home des angemeldeten Benutzers, wenn es unter `/home/` liegt, sonst `""`; nur für den Ordnervorschlag (`<home>/compose/<name>`). `dockpitd` liest es aus `/etc/passwd`; Konten nur aus LDAP o. ä. bekommen `""`.
- Fremde Compose-Projekte (`registered:false`): nur Name, Status und Zähler; `adoptable`, wenn der Name als Stack-Name taugt. Höchstens 200; Einmal-Container (`compose run`) zählen nicht.

**`GET /{name}`:** `{name, dir, file, owner, yaml, revision, changedOutside, fileState, writable, readonlyReason, acl, profiles[], variables[], varsRevision, lastOutcome, lastJobId, deployed}`. `variables` sind nur Namen. `readonlyReason`: `""`, `not_owner`, `owner_changed`, `account` (das Home des Eigentümers enthält den Ordner nicht mehr). `acl`: Die Datei hat eine POSIX-ACL, die beim Speichern verloren geht. `changedOutside`: Die Datei weicht vom zuletzt über Dockpit gespeicherten Stand ab. `profiles` sind die Profile des letzten erfolgreichen Bereitstellens, `deployed` ist `null` oder `{at, by, revision, varsRevision, profiles[]}` dieses Standes. `lastJobId` (`""` oder 22 Zeichen) benennt den letzten Job; abrufen kann ihn nur, wer ihn gestartet hat, und nur solange er im Speicher ist (1 h, nicht über einen Neustart). Fehlt die Datei, bekommt nur der Eigentümer `200` mit `fileState:"missing"` und leerem `yaml`/`revision`, andere `403 compose_file_unreadable`.

**Registrieren:** `file` ist `compose.yaml`, `compose.yml`, `docker-compose.yaml` oder `docker-compose.yml`. `dir` liegt unter dem eigenen Home (selbst unter `/home/`), absolut und bereinigt, ohne Steuerzeichen, `$` und Punkt-Ordner, höchstens 4096 Byte und 32 Ebenen, kein Symlink im Pfad, je Ordner ein Stack. Mit `yaml` (auch leer) legt Dockpit Ordner (`0750`) und Datei (`0640`) an; existiert dort schon eine der vier Dateien, `409 compose_file_exists`. Ohne `yaml` wird die vorhandene Datei übernommen; Ordner und Datei müssen dem Handelnden gehören.

**Schreiben** (Datei, Variablen, Import) darf nur der Eigentümer (Name und UID), und nur, solange Ordner und Datei ihm gehören. `revision` ist base64url(SHA-256) der Datei; weicht sie beim Speichern ab, `409 stack_revision_conflict`. `varsRevision` ist ein Zufallswert (`""`, solange nie gespeichert), kein Hash der Werte. Scheitert das Speichern mit `500 internal`, kann die Datei trotzdem geschrieben sein: neu laden.

**Variablen:** Name `^[A-Za-z_][A-Za-z0-9_]{0,127}$`, ohne Rücksicht auf Groß/Klein nicht `COMPOSE_*`, `PATH`, `HOME`, `LANG`, `DOCKER_HOST`, `DOCKER_CONFIG`. Wert: UTF-8 ohne NUL, CR, LF, höchstens 4 KiB, nicht auf `\` endend, ohne `\'`. Höchstens 128 Einträge, Namen und Werte zusammen 64 KiB, gespeichert höchstens 128 KiB. Ein Name darf nicht in `set` und `delete` zugleich stehen (`400 bad_request`).

**Import:** liest `.env` des Projektordners (höchstens 64 KiB) und übernimmt `KEY=wert`, `KEY='wert'`, `KEY="wert"`. `skipped[].reason`: `syntax`, `interpolation`, `reserved_name`, `invalid_value`, `exists` (ohne `overwrite`), `limit`; höchstens 200 Einträge, nie mit Inhalt der Zeile.

**Fehler**

| Status | `error` | Bedeutung, ggf. `reason` |
|---|---|---|
| 400 | `bad_request` | Body, `file` oder `baseRevision` ungültig (`415` bei falschem `Content-Type`) |
| 403 | `elevation_required` | Verwaltungszugriff fehlt |
| 403 | `denied` | `deploy`: Bestätigung unbekannt, abgelaufen, schon benutzt oder nicht zu diesem Stack und Zugriff; bei einer Übernahme `confirmName` nicht gleich dem Stack-Namen |
| 404 | `not_found` | Job unbekannt, abgelaufen oder von einem anderen Benutzer |
| 409 | `compose_ack_required` | Eine Angabe aus `needsAck` fehlt in `acknowledged` |
| 403 | `compose_file_unreadable` | Datei für den Handelnden nicht lesbar; `account`: Konto oder Home nicht verwendbar |
| 403 | `compose_file_readonly` | Nicht Eigentümer oder kein Schreibrecht; `account`, `owner` (Ordner oder Datei gehört beim Übernehmen nicht dem Handelnden) |
| 403 | `compose_owner_changed` | Datei oder Ordner gehört nicht mehr dem Eigentümer |
| 404 | `stack_not_found` | Stack nicht registriert oder Name ungültig |
| 404 | `compose_file_missing` | Compose-Datei oder Projektordner fehlt; mit `reason: "dotenv"` (nur `vars/import`) sind beide da und nur die `.env` fehlt |
| 409 | `compose_file_exists` | Im Zielordner liegt schon eine Compose-Datei |
| 409 | `stack_exists`, `stack_revision_conflict` | Name vergeben; Datei oder Variablen inzwischen geändert |
| 409 | `stack_storage_invalid` | Ablage des Helpers unbrauchbar (nur dieser Stack, sofern nicht das ganze Verzeichnis) |
| 409 | `busy` | Ein anderer Dateizugriff oder Job läuft (während eines Jobs auch: Registrieren, Speichern, Variablen und Import dieses Stacks), mit `Retry-After` |
| 422 | `stack_limit` | 64 Stacks erreicht |
| 422 | `compose_file_invalid` | Symlink, keine reguläre Datei, über 256 KiB oder kein UTF-8 |
| 422 | `compose_dir_invalid` | `form`, `outside_home`, `hidden`, `symlink`, `not_directory`, `in_use` |
| 422 | `compose_variable_invalid` | `name`, `reserved`, `value`, `limit`, `unknown`; `key` nur bei formgültigem Namen, nie der Wert |
| 429 | `rate_limited` | Je Benutzer und Minute 20 Änderungen (registrieren, speichern, Variablen, Import) bzw. 30 Anzeigen, mit `Retry-After`; außerdem 60 Lesezugriffe (`GET /{name}`); beim Prüfen ein Lauf je Benutzer, zwei insgesamt, 6 je Minute |
| 500 | `internal` | Interner Fehler, auch: Audit-Eintrag beim Anzeigen nicht schreibbar (dann kein Wert) |
| 502 | `docker_error`, `helper_unavailable` | Ungültige Helper-Antwort bzw. Helper nicht erreichbar |
| 503 | `compose_unavailable` | Siehe Verfügbarkeit |

#### Netzwerke und Volumes anlegen

Legt an, was die Prüfung als `network_missing` bzw. `volume_missing` gemeldet hat. `confirmNonce` ist die Nonce dieser Prüfung; sie wird **nicht** verbraucht. Danach neu prüfen (die alte Bestätigung führt beim Bereitstellen zu `409 conflict`). Beides ist extern und bleibt beim Entfernen des Stacks stehen.

- `driver: "bridge"`: keine weiteren Felder, Docker vergibt die Adressen.
- `driver: "macvlan"`: `parent` aus `parentInterfaces`, `subnet` (IPv4-CIDR, `/8` bis `/30`, Netzadresse) und `gateway` Pflicht, `ipRange` (CIDR im Subnetz) optional; keine Überschneidung mit anderen Docker-Netzen. Hinweis für die Oberfläche: Der Host erreicht macvlan-Container nicht direkt; `ipRange` außerhalb des DHCP-Bereichs wählen.
- Volume: Treiber `local`, keine Optionen.

| Status | `error` | `reason` |
|---|---|---|
| 403 | `denied` | Nonce unbekannt oder abgelaufen |
| 409 | `conflict` | `exists`: Netzwerk oder Volume gibt es inzwischen |
| 422 | `invalid_input` | `name` (wurde nicht als fehlend gemeldet oder unzulässig), `driver`, `parent`, `subnet`, `gateway`, `ip_range`, `overlap` |

Dazu `busy` (ein Job läuft), `rate_limited`, `docker_unavailable`, `compose_unavailable`.

**Audit:** `compose_{get,register,save,vars_save,vars_reveal,vars_import,check,deploy,job_cancel,network_create,volume_create,stop,start,remove_preview,remove,unregister,denied}`, im Helper mit Präfix `helper_`; ein Eintrag je Anfrage, die Liste nicht. Nie Werte, YAML oder `.env`-Zeilen. `network_create` und `volume_create` nennen den Ressourcennamen (auch bei Ablehnung durch den Helper), `network_create` dazu `driver`, `parent`, `subnet`, `gateway` und `ip_range`. `deploy` nennt als `pull` die wirksame Richtlinie (`never` beim Bereitstellen des vorherigen Stands). `vars_reveal` wird vor der Antwort geschrieben; scheitert das, wird kein Wert geliefert. Bleibt bei einem schreibenden Aufruf offen, ob er ausgeführt wurde (keine oder keine gültige Antwort), steht `outcome: "unknown"` im Audit. `check` protokolliert Quelle, Pull, Modell-Hash, Profile, Warn- und Befundcodes (mit Dienstname), `needsAck`, zu ersetzende Container-IDs und Dauer, nie Modell, Werte oder Compose-Ausgabe. Scheitert beim Start des Helpers die Bereinigung eines unterbrochenen Jobs, steht `helper_compose_recovery` im Audit und `deploy` antwortet `busy`. Der Helper schreibt `deploy_start` vor dem ersten Schreibzugriff (scheitert das, läuft nichts) und am Ende `deploy` mit `outcome` `success`, `failed`, `cancelled` oder `interrupted`, Job-ID, Modell-Hash, Autor eines fremden Entwurfs, angelegten Ordnern und Image-IDs mit Tags und Digests. Das Abrufen eines Jobs wird nicht protokolliert, nur eine Verweigerung.

#### Bereitstellen und Job

`deploy` wiederholt die Prüfung, die `confirmNonce` bestätigt hat, und startet den Job nur, wenn sich nichts geändert hat (`409 conflict`, auch bei geänderter Datei). Vom Client kommt kein Modell. Die Nonce gilt genau einmal, auch bei einer Ablehnung. `acknowledged` muss alle Einträge aus `needsAck` enthalten (höchstens 7 Werte: `warnings`, `takeover`, `foreign_draft`, `origin_unverified`, `writable_layer`, `inputs_changed`, `container_reference_external`); bei `takeover` ist `confirmName` der getippte Stack-Name. Die Anfrage kann bis zu 60 s dauern. Weitere Fehler wie bei `check`, dazu `503 compose_unavailable` mit `reason: "docker_socket_unusable"`.

**Job-Objekt:**

```
{
  "jobId": "<22>", "stack": "web",
  "kind": "deploy" | "stop" | "start" | "remove",
  "phase": "folders" | "up" | "verify" | "stopping" | "starting" | "removing" | "done",
  "outcome": "" | "applied" | "failed" | "cancelled" | "interrupted" | "removed" | "remove_partial",
  "reason":  "" | "state" | "folders" | "sandbox" | "unit" | "up" | "timeout" | "verify" | "stop" | "start" | "remove",
  "objects": [{ "kind": "container" | "network" | "volume", "name", "result" }],
  "notes": ["network_kept" | "volume_kept" | "restart_failed"],
  "forceRecreate": false,
  "services": [{ "name", "state", "ok", "expected", "containers", "exitCode", "restarts" }],
  "createdFolders": ["/home/…"],
  "lines": ["…"], "from": 0, "next": 0,
  "startedAt": "<RFC 3339>", "finishedAt": null | "<RFC 3339>"
}
```

- Der Job läuft, solange `outcome` leer ist; dann ist `finishedAt` gesetzt und `phase` `done`. Schließen des Browsers beendet ihn nicht.
- `reason` ist nur bei `failed` gesetzt: `state` (Stand nicht schreibbar), `folders` (Bind-Ordner nicht angelegt), `sandbox` (Unit nicht abgeriegelt, nichts ausgeführt), `unit` (Unit nicht zu Ende gelaufen), `up` (Compose mit Fehler, siehe `lines`), `timeout` (30 Minuten), `verify` (siehe `services`).
- `services[].state`: `running`, `completed`, `disabled` (0 Replikate), `starting`, `unhealthy`, `restarting`, `exited`, `created`, `paused`, `dead`, `missing`, `unknown`. Nur `running`, `completed` und `disabled` können `ok` sein; `running` mit `ok: false` läuft noch keine 10 s ohne Neustart. `exitCode` gilt für den ersten Container ohne `ok`. Vor der Phase `verify` steht `unknown`; nach einem Ende ohne Erfolg ist es der Stand beim Ende.
- Erfolg: `up` endet mit 0 und jeder Dienst hat alle Container `running` (mit Healthcheck `healthy`) seit 10 s ohne Neustart oder mit Code 0 beendet bei Restart-Policy `no`/`on-failure`. Gewartet wird höchstens `waitSeconds`, für Container, denen nur noch die 10 s fehlen, 10 s länger.
- `lines` sind die Zeilen ab Nummer `from`; die nächste Abfrage nimmt `?from=<next>` (höchstens 12 Ziffern, sonst `400`). Ist `from` größer als angefragt, fehlen ältere Zeilen (Ringpuffer 500, Zeile höchstens 1 KiB, ohne ANSI- und Steuerzeichen, gespeicherte Werte ab 6 Zeichen maskiert; Hilfsschutz, keine Garantie).
- `createdFolders` sind die angelegten Bind-Ordner. Sie werden nur entfernt, wenn der Job vor `up` endet und sie leer sind.
- Abbrechen und ein Ende des Helpers (`interrupted`) setzen nichts zurück: schon erstellte Container bleiben, der zuletzt erfolgreiche Stand bleibt gespeichert. `cancel` eines beendeten Jobs ändert nichts.

#### Stoppen, Starten, Entfernen, Registrierung löschen

Alle über die Engine-API, nie `compose stop|down`. Angefasst werden nur **eigene** Container: Projektlabel = Name und Arbeitsverzeichnis = Projektordner oder bei einer Übernahme bestätigte ID. Fremde und Einmal-Container (`compose run`) mit dem Projektnamen werden genannt (`kept`), nicht angefasst.

`stop`, `start` und `remove` sind Jobs (ein Job helperweit, `409 busy`); Abruf über `compose-jobs/{jobId}` wie beim Bereitstellen. `services`, `lines`, `createdFolders` sind dabei leer, der Fortschritt steht in `objects`. `result`: `""` (offen), `stopped`, `started`, `unchanged` (lief schon bzw. stand schon; beim Starten auch pausiert), `removed`, `already_gone`, `kept`, `failed`.

- **Stoppen:** abhängige Dienste zuerst (`depends_on`); jeder erhöhte Admin, ohne Dateizugriff. Ein Fehler hält die anderen nicht auf (`failed`, `reason: "stop"`).
- **Starten:** Abhängigkeiten zuerst; auf `service_healthy` und `service_completed_successfully` wird höchstens 60 s gewartet. Der Handelnde muss die Compose-Datei lesen dürfen (fehlt sie: nur der Eigentümer). Vorher werden Binds und Volume-Optionen gegen die Sperrliste geprüft: `422 compose_invalid` mit `findings` (`service`, `key: "volumes"`, `path`), dann startet nichts. Im Job wird je Container direkt vor dem Start erneut geprüft (`failed`, `reason: "start"`). Pausierte Container werden nicht fortgesetzt. Ein Fehler beendet den Job (`failed`, `reason: "start"`). Kein Erfolgsnachweis wie beim Bereitstellen.
- Abbrechen (`cancel`) geht bei `stop` und `start`, bei `remove` antwortet es `409 conflict`.

**Vorschau `remove/preview`** (jeder erhöhte Admin, die Bestätigung läuft ab):

```
{
  "name": "web", "deleteVolumes": false,
  "containers": [{ "service", "name", "class": "own"|"confirmed"|"foreign"|"oneoff", "state", "stopTimeout" }],
  "networks": [{ "name", "remove": true, "reason": "" }],
  "volumes":  [{ "name", "remove": false, "reason": "keep" }],
  "warnings": [], "uncheckedStacks": [], "calls": ["DELETE /v1.44/containers/…"],
  "keepsState": false, "confirmNonce": "…", "expiresAt": "<RFC 3339>"
}
```

- Entfernt werden nur `own` und `confirmed`. `state` wie bei Docker oder `other`.
- `reason` (nur bei `remove: false`): `keep` (Volumes nicht gewählt), `external`, `in_use` (ein anderer Container hängt daran, auch gestoppt), `not_owned`, `definition_unreadable`.
- `warnings`: `unrelated_containers` (fremde oder Einmal-Container bleiben), `anonymous_volumes_orphaned`, `network_namespace_dependents`, `volumes_data_loss`, `references_unchecked` (siehe `uncheckedStacks`), `container_data_lost`.
- `keepsState: true`: Der Handelnde ist nicht Eigentümer; der bereitgestellte Stand bleibt. Datei und Ordner bleiben immer.
- `422 no_changes`: nichts zu entfernen.

**`remove`:** `confirmName` = Stack-Name, sonst `403 denied` (wie eine unbekannte oder benutzte Nonce). Hat sich etwas geändert: `409 conflict`, neue Vorschau. Scheitert ein Stopp, werden die gestoppten wieder gestartet (jeder, auch wenn einer nicht startet) und nichts entfernt (`failed`, `reason: "stop"`; scheitert auch der Start: `remove_partial`, Hinweis `restart_failed`). Scheitert das Entfernen eines Containers: `remove_partial`, `reason: "remove"`, Netzwerke und Volumes bleiben unberührt. Bleibt nur ein Netzwerk oder Volume: `removed` mit `network_kept`/`volume_kept`. Weiter geht es immer über eine neue Vorschau.

**`DELETE /{name}`** löscht Registrierung, Variablen und Stand, nie Datei oder Ordner. Nur der Eigentümer (Name und UID) `403 compose_file_readonly` (`reason: "owner"`); jeder erhöhte Admin, wenn das Konto nicht mehr existiert oder eine andere UID hat (Fehler der Namensauflösung: `403`, `reason: "account"`). `409 conflict` mit `reason: "resources"`, solange eigene Container oder entfernbare Netzwerke da sind. `409 busy`, solange ein Job auf dem Stack läuft oder ein unterbrochener Job noch nicht beendet ist. Falscher Name: `403 denied`.

**Audit:** Vor dem ersten Docker-Aufruf synchron `stop_start`, `start_start` bzw. `remove_start` mit Container-IDs und Objekten, am Ende `stop`, `start`, `remove` mit Ergebnis je Objekt; dazu `delete_volumes`. Vor jedem gelöschten Netzwerk und Volume schreibt der Helper zusätzlich synchron `helper_compose_network_remove_start` bzw. `helper_compose_volume_remove_start` mit Job-ID und Name; scheitert das, bleibt das Objekt (`network_kept`/`volume_kept`). `unregister` wird vor dem Löschen geschrieben, bei der Ausnahme mit `old_owner` und `reason` (`owner_account_gone`, `owner_uid_changed`).

#### Prüfen (`check`)

Baut das Modell, das bereitgestellt würde, mit `docker-compose config` in einer eigenen Unit als handelnder Admin, prüft Modell und Pfade und stellt eine Bestätigung aus. Es wird nichts an Docker oder am Host geändert.

**Request:** `source` ist `file` oder `deployed`; bei `file` ist `revision` (aus `GET /{name}`) Pflicht, bei `deployed` sind `revision` und `profiles` verboten. `profiles`: höchstens 16, `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`, ohne Doppelte. `pull`: `missing` (Vorgabe) oder `always`. `waitSeconds`: 10 bis 600 (Vorgabe 60).

**`services` (Dienst-Update, Spec [updates-registry-settings.md](specs/updates-registry-settings.md) §6.3):** 1 bis 64 Dienstnamen ohne Doppelte, `^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`, nur mit `source: "deployed"` und `pull: "always"`, sonst `400`. Fehlt das Feld (oder `null`), gilt der ganze Stack; eine leere Liste ist ein Fehler. Aktualisiert werden die genannten Dienste und transitiv alle, die über `network_mode`, `ipc`, `pid` (`service:`), `volumes_from` oder `depends_on.restart: true` an ihnen hängen. Die Antwort nennt das in `selection`.

**Quelle `deployed`** (ohne `config`, ohne Dateiinhalt): Grundlage sind Modell, Variablenwerte, Profile und Image-IDs des letzten erfolgreichen Bereitstellens. Seither geänderte Dateien und Variablen wirken **nicht**. Die Datei muss für den Handelnden weiter lesbar sein; fehlt sie oder ist sie unbrauchbar, handelt nur der Eigentümer. Secret- und Config-Dateien werden mit ihrem heutigen Inhalt verwendet (`inputs` nennt nur diese). Die Antwort trägt `revision` und `profiles` des Standes, `variables` ist leer.

- `pull: "missing"` ist **„Vorherigen Stand bereitstellen“**: `up` läuft mit `--pull never`. Zeigt ein Image-Tag inzwischen auf ein anderes Image, verwendet der Lauf die gespeicherte ID und nennt sie in `plan.services[].previousImage`. Fehlt das Image: `409 compose_previous_unavailable`. Neuere Dienste bleiben laufen (`plan.orphans`); Daten in Volumes und Binds werden nicht zurückgesetzt. Die Oberfläche bietet das an, wenn `lastOutcome` `failed`, `cancelled` oder `interrupted` ist und `deployed` nicht `null`.
- `pull: "always"` ist **„Aktualisieren“**: dieselben Image-Referenzen werden neu geladen.

**Antwort `200`:**

```
{
  "source": "file", "revision": "<43>", "varsRevision": "<22 oder leer>",
  "modelHash": "<64 hex>", "profiles": [], "availableProfiles": [],
  "pull": "missing", "waitSeconds": 60,
  "variables": [{ "name", "required", "hasDefault", "set" }],
  "findings":  [{ "code", "service"?, "key"?, "line"?, "name"?, "path"?, "command"? }],
  "warnings":  [{ "code", "level", "service"?, "key"?, "line"?, "value", "new", "changes"?: { "paths", "total", "complete" } }],
  "needsAck":  ["warnings" | "takeover" | "foreign_draft" | "origin_unverified" | "writable_layer" | "inputs_changed" | "container_reference_external"],
  "selection": null | { "selected": [], "added": [], "stopped": [] },
  "plan": {
    "services": [{ "name", "image", "previousImage"?: "sha256:<64 hex>" }],
    "networks": [{ "key", "name", "external", "exists", "driver" }],
    "volumes":  [{ "key", "name", "external", "exists", "driver" }],
    "folders": [], "orphans": [], "forceRecreate": false
  },
  "inputs": [{ "path", "missing", "writableByOthers" }],
  "binds":  [{ "service", "source", "target", "readOnly", "exists" }],
  "takeover": null | {
    "originDirs": [], "remaining": [], "emptyVolumes": [], "foreignVolumes": [],
    "services": [{ "service", "replaced": [{ "id", "name" }], "newName",
      "old": { "image", "mounts": [{ "type", "source", "target" }], "networks": [], "ports": [] },
      "new": { … wie old } }]
  },
  "draft": null | { "owner", "reasons": [], "containers": [] },
  "parentInterfaces": [],
  "registryLogins": { "used": [], "skipped": [{ "registry", "reason" }], "storeUnreadable": false },
  "confirmNonce": "<22>", "expiresAt": "<RFC 3339>"
}
```

- `findings` in einer `200` enthält nur, was sich vor dem Bereitstellen beheben lässt: `network_missing`, `volume_missing`.
- `parentInterfaces` ist nur bei `network_missing` gefüllt: die Schnittstellen, die ein macvlan-Netz nutzen kann (physisch, Bond, Bridge, VLAN; ohne die Bridges von Docker).
- `warnings[].level`: `normal`, `high`. `value` ist kanonisches JSON als Zeichenkette, höchstens 2 KiB; ein längerer Wert ist mit `…` abgeschnitten und dann kein gültiges JSON. `new`: beim letzten erfolgreichen Bereitstellen nicht vorhanden.
- `needsAck`: welche Bestätigungen das Bereitstellen verlangen wird.
- `selection`: nur bei `services` gesetzt, sonst `null`; Listen sortiert und nie `null`. `selected`: die angefragten Dienste. `added`: die mitgewählten Abhängigen. `stopped`: Dienste aus beiden ohne laufenden Container; sie bekommen einen neuen Container, der nicht gestartet wird.
- `registryLogins`: welche gespeicherten [Anmeldungen](#registry-anmeldungen) das Bereitstellen für die Images der gewählten Dienste benutzen würde, nur Registry-Namen und feste Gründe, beide Listen sortiert und nie `null`. `used`: wird mitgegeben. `skipped`: gespeichert, aber nicht mitgegeben, `reason` ist `mirror`, `insecure`, `paused` oder `unavailable` (Docker nennt seine Registry-Konfiguration nicht). `storeUnreadable: true`: die Datei war nicht lesbar; dann sind beide Listen leer, obwohl es Anmeldungen geben kann. **Leere Listen heißen deshalb nicht „keine Anmeldung nötig“.** Bei `source: "deployed"` mit `pull: "missing"` wird nichts geladen und nichts mitgegeben. `skipped` und `storeUnreadable` sind nur Anzeige; ändert sich `used` zwischen `check` und `deploy`, folgt `409 conflict`.
- `draft.reasons`: `others_writable`, `not_owner`, `owner_changed`, `container_writable`, `bind_contains_project`.
- `confirmNonce` gilt 2 Minuten, für diesen Benutzer und Verwaltungszugriff; eine neue Prüfung desselben Stacks ersetzt die ältere.
- `variables` ist leer, wenn Compose sie nicht auflisten kann (etwa bei einer Variable in einem Include-Pfad).

**Ablehnung:** Status 422 mit `{"error":"compose_invalid","findings":[…],"composeOutput":"…"}`. `composeOutput` (der Anfang der Compose-Meldung, höchstens 8 KiB; gespeicherte Werte ab 6 Zeichen werden vor dem Kürzen maskiert) fehlt, wenn die Ablehnung nicht von Compose stammt.

**Weitere Fehler:**

| Status | `error` | Bedeutung |
|---|---|---|
| 409 | `conflict` | Eine Eingabedatei hat sich während der Prüfung geändert, oder zu viele zu ersetzende Container |
| 409 | `compose_previous_unavailable` | Kein bereitgestellter Stand vorhanden oder sein Image fehlt |
| 422 | `compose_api_socket_credentials` | `422 compose_api_socket_credentials`: Der Lauf bekäme eine Registry-Anmeldung, und ein Dienst setzt `use_api_socket`, das sie in den Container geben würde |
| 409 | `stack_storage_invalid` | Der gespeicherte Stand ist nicht vertrauenswürdig |
| 429 | `too_many_confirmations` | Zu viele offene Bestätigungen, mit `Retry-After` |
| 503 | `docker_unavailable` | Docker nicht erreichbar |

Dazu `stack_revision_conflict`, `busy`, `rate_limited` und die Fehler der Tabelle oben.

**Befundcodes** (`findings[].code`; `service`, `key`, `line` nur, wenn zuordenbar):

| Code | Zusatzfelder | Bedeutung |
|---|---|---|
| `compose_key_unsupported` | `service`, `key` | Unbekannter oder nicht unterstützter Schlüssel (auch `jobs`, `pre_start`) |
| `provider_unsupported`, `models_unsupported`, `build_unsupported` | `service`, `key` | `provider`, `models`, `build` |
| `credential_spec_unsupported`, `seccomp_profile_unsupported`, `image_missing` | `service`, `key` | `credential_spec`; eigenes seccomp-Profil; Dienst ohne `image` |
| `label_reserved` | `service`, `key`, `name` | Label mit `com.docker.compose.` oder `io.dockpit.`, auch unter `volumes[].volume.labels` eines Dienstes (`key: "volumes"`) |
| `env_name_invalid` | `key` | `environment:` eines Secrets oder Configs ist kein zulässiger Name |
| `container_name_in_use` | `service`, `key`, `name` | `container_name` gehört einem anderen Container |
| `resource_name_invalid` | `key`, `name` | Ungültiger Netzwerk- oder Volume-Name |
| `model_limit` | (`service`, `key`) | Zu viele Dienste, Netzwerke, Volumes, neue Ordner oder Warnungen (mehr als 500) oder Modell zu groß |
| `config_timeout` | – | Die Prüfung mit Compose lief länger als 28 s |
| `config_failed` | – | `docker-compose config` ist gescheitert, Ausgabe in `composeOutput` |
| `variable_missing` | `name` | Pflichtvariable ohne Wert (zusammen mit `config_failed`) |
| `profile_unknown` | `name` | Gewähltes Profil kommt nicht vor |
| `no_service_selected` | (`name`) | Mit dieser Profilauswahl bleibt kein Dienst, `up` würde scheitern. Ein Befund je verfügbarem Profil, `name` ist das Profil (die `422` hat kein `availableProfiles`); ohne `name`, wenn die Datei keine Profile hat oder bei `source: "deployed"`. Erscheint nur, wenn es keine anderen Befunde gibt |
| `remote_source_disabled` | `path` | Entfernte Quelle (Git, OCI, URL) |
| `include_too_deep` | `path` | Dritte Include-Ebene braucht Compose 5.8.0 |
| `include_project_directory_invalid` | `path` | `project_directory` ist kein Ordner |
| `include_cycle` | `path` | Zyklus in `include` oder `extends` |
| `input_limit`, `input_unsupported`, `input_unreadable` | `path` | Zu viele oder zu große Eingabedateien; nicht unterstützte Form; nicht lesbar |
| `inputs_incomplete` | `path` | Compose nennt eine Datei, die die Prüfung nicht erfasst hat |
| `path_invalid`, `path_protected`, `bind_source_unverifiable` | `service`, `key`, `name`, `path` | Pfad nicht auflösbar oder mit `$`; Geheimnisse von Dockpit oder `/proc`; unter `/tmp`, `/var/tmp`, `/root`, `/run/user`, unterhalb von `/usr/lib/modules` und `/run/credentials` |
| `bind_source_missing` | `service`, `key`, `name`, `path`, `command` | Quelle fehlt und wird nicht angelegt; `command` ist ein Befehl zum Kopieren |
| `secret_file_unreadable` | `key`, `path` | Datei eines Secrets oder Configs fehlt oder ist nicht lesbar |
| `volume_type_unsupported` | `service`, `key`, `name` | Mount-Typ oder Volume-Optionen nicht unterstützt |
| `network_missing`, `volume_missing` | `service`, `key`, `name` | Externes Netzwerk oder Volume fehlt (nur in einer `200`) |
| `service_unknown` | `name` | Nur bei `services`: der Dienst kommt im bereitgestellten Stand nicht vor |
| `service_container_reference` | `service`, `key`, `name` | Nur bei `services`: ein Dienst des Stacks verweist mit `container:` auf einen Container der Auswahl; kein Einzel-Update, nur der ganze Stack |
| `service_dependency_unavailable` | `service`, `key`, `name` | Nur bei `services`: Ein laufender Dienst der Auswahl braucht ein Namespace-Ziel, das fehlt oder nicht läuft, oder eine `volumes_from`-Quelle, die fehlt |

**Warncodes** (`warnings[].code`; in Klammern der Inhalt von `value`):

| Code | `value` |
|---|---|
| `privileged`, `use_api_socket` (hoch) | `true` |
| `devices`, `device_cgroup_rules`, `gpus`, `cap_add`, `volumes_from`, `sysctls`, `cgroup_parent`, `runtime`, `group_add`, `security_opt` | Wert des Schlüssels im Modell; `devices` aus `deploy.resources.reservations` als `{devices?, generic_resources?}` |
| `pid`, `ipc`, `uts`, `cgroup`, `userns_mode`, `network_mode` | Zeichenkette (`host` oder `container:…`) |
| `post_start`, `pre_stop` (hoch bei `privileged`) | Hook-Objekt, `environment` nur als Namensliste |
| `bind`, `bind_docker_socket`, `bind_option`, `bind_unreadable`, `policy_bind_root` | `{source, target, mode, options}`; `bind_unreadable` eines Volumes nur `{source}` |
| `bind_contains_project` (hoch) | `{source, target, mode}` |
| `bind_owner_manual` | `{source, user}` |
| `source_parent_writable` | `{source}` |
| `volume_driver_opts`, `volume_config_diverged` | `{name, driver, options}`, Passwörter in `o` maskiert; `key` ist das Volume |
| `volume_driver` | `{name, driver, options}`, Optionen nur als Namensliste |
| `network_driver` | `{name, driver, options}`; `key` ist das Netzwerk |
| `network_config_diverged` (hoch) | `{name, foreignContainers[]}` |
| `foreign_resource` | `{name, driver, options}`; `key` ist `networks.<k>` oder `volumes.<k>` |
| `logging_remote` | `{driver, options}`, Optionen nur als Namensliste |
| `reserved_port` | `{hostIp, port, protocol}` |
| `name_ignored` | Name aus der Datei |
| `override_ignored`, `dotenv_differs`, `orphaned_services` | Liste der Dateinamen, Variablennamen bzw. Dienste |
| `dotenv_included` | `{path}` |
| `inputs_changed` | `{"names"}` (`secrets/<name>`, `configs/<name>`): nur bei `services`; Inhalt weicht vom bereitgestellten Stand ab, die Auswahl wird neu erstellt. `service` ist gesetzt, `new: true`, eigene Angabe in `needsAck` |
| `container_reference_external` (hoch) | `{containers[], total, complete}`: Container außerhalb des Laufs, die per `container:` an einem ersetzten hängen (höchstens 20 Namen, `total` alle). `complete: false`: nicht vollständig prüfbar, dann auch ohne Namen möglich. `new: true`, eigene Angabe in `needsAck` |
| `unreviewed_key` | `{path}` |
| `policy_registry`, `policy_host_network`, `policy_cap_add`, `policy_device` | Image, `host`, Capability bzw. Gerätepfad |
| `policy_unreadable` | `null` |
| `origin_unverified` | `{"image"}`: nichts belegt, dass das vorhandene Image aus dieser Registry stammt (nur bei `pull: "always"`, nicht bei Digest- oder ID-Referenzen; Stufe `high`, immer `new: true`, eigene Angabe in `needsAck`) |
| `writable_layer` | `{"service"}`: Der Lauf ersetzt einen Container mit eigenen Änderungen in der Container-Schicht; `changes` wie bei [Container-Schicht](#container-schicht-changes) (bei `pull: "always"` für alle Container der Dienste im Modell; sonst vor der ersten erfolgreichen Bereitstellung durch Dockpit ebenfalls für alle, danach nur für solche aus einem anderen Projektordner, auch bereits übernommene; Stufe `high`, immer `new: true`, eigene Angabe in `needsAck`) |

### Update-Check

Prüft über dockerd, ob es zu den Images der Container neuere gibt (Spezifikation `specs/container-update.md`). Die Prüfung ist immer an, ohne Zustimmung je Image: Die Image-Namen aller geprüften Container gehen an ihre Registry. Einzelcontainer und Stacks lassen sich danach aktualisieren ([Einzelcontainer](#einzelcontainer-aktualisieren), [Stack](#stack-aktualisieren)). Intervall und abgefragte Registries stehen unter [Einstellungen](#einstellungen).

#### `GET /api/docker/updates`

Fragt keine Registry an. Antwort:

```json
{
  "enabled": true, "reason": "", "running": false,
  "lastRunAt": "2026-12-18T03:10:00Z", "nextRunAt": "2026-12-19T03:40:00Z",
  "containers": [
    { "id": "<64 hex>", "name": "jellyfin", "stack": "", "service": "",
      "ref": "docker.io/jellyfin/jellyfin:latest", "status": "update_available",
      "code": "", "managed": true, "hints": [], "remoteDigest": "sha256:<64>", "checkedAt": "2026-12-18T03:10:02Z" }
  ]
}
```

- **Zuerst `enabled` auswerten.** `reason`: `""`, `registries_not_set` (wirksame Registry-Liste leer), `unavailable` (Policy oder Zustand unbrauchbar, Helper-Modul fehlt). Ein fehlender Policy-Schlüssel `updateCheck` schaltet nichts ab. Ohne Helper-Modul ist `containers` leer.
- `lastRunAt`, `nextRunAt` und `checkedAt` fehlen, wenn es keinen Wert gibt.
- `compose: true` (sonst fehlt das Feld): Container eines registrierten [Compose-Stacks](#stacks-mit-docker-compose). `stack` und `service` sind gesetzt, aktualisiert wird er über `check` mit `source: "deployed"`, `pull: "always"`, **nicht** über die Routen der bisherigen Stacks. Läuft er mit einer festgehaltenen Image-ID, gilt `ref` die Referenz des bereitgestellten Standes.
- `managed`: `false` bei Swarm-Containern und fremden Compose-Projekten. Dockpit aktualisiert sie nie; die Oberfläche bietet dafür nichts an und zählt sie nicht als verfügbares Update.
- `status`: `current`, `update_available`, `pinned`, `local`, `not_allowed`, `unsupported_ref`, `unmanaged_compose`, `unknown`, `error`. `unmanaged_compose` liefert die Liste nur noch für Swarm-Container (sie werden nicht geprüft). Fremde Compose-Container tragen ihren echten Status mit `managed: false`.
- `code`: `""`, bei `error`: `image_not_found` (nicht gefunden oder kein Zugriff), `registry_auth_failed` (die Registry hat die gespeicherte Anmeldung abgelehnt), `registry_rate_limited`, `registry_unreachable`, `registry_insecure`, `timeout`, `check_failed`.
- `hints`: `tag_moved` (der Tag zeigt lokal auf ein anderes Image), `tag_ignored` (`tag@digest`, der Tag wird nicht verfolgt).
- `ref` ist die kanonische Referenz (mit Registry); `""`, wenn die Angabe des Containers keine Referenz ist. Höchstens 1024 Container.

| Fehler | Bedeutung |
|---|---|
| `500 internal` | Unerwartete Helper-Antwort |
| `502 helper_unavailable` | Helper nicht erreichbar |
| `503 docker_unavailable` | Docker nicht erreichbar |

#### `POST /api/docker/updates/check`

Ohne Body. Antwort `202 {"running": true}`, auch wenn schon ein Lauf läuft. Danach `GET /api/docker/updates` abfragen, bis `running` wieder `false` ist. Referenzen, die vor weniger als 1 h geprüft wurden, überspringt der Lauf.

| Fehler | Bedeutung |
|---|---|
| `400 invalid_input` | Anfrage hat einen Body |
| `403 elevation_required` | Kein Verwaltungszugriff |
| `422 update_check_disabled` | Check ausgeschaltet oder nicht verfügbar |
| `429 rate_limited` | Neuer Lauf frühestens 10 min nach dem letzten von Hand gestarteten (Header `Retry-After`: 600) |
| `500 internal`, `502 helper_unavailable` | wie oben |

**Audit:** `docker_update_check_start` (Benutzer, Ergebnis). `dockpitd` meldet beim Lauf `accepted`, der Helper `started` oder `already_running`.

---

### Einstellungen

Spezifikation `specs/updates-registry-settings.md` §5.1 und §8.

#### `GET /api/settings`

```json
{
  "updateIntervalHours": 24, "source": "default",
  "registries": [ { "name": "docker.io", "source": "policy" }, { "name": "gitea.example.org", "source": "credential" } ],
  "enabled": true, "reason": "",
  "lastRunAt": "2026-12-22T03:10:00Z", "nextRunAt": "2026-12-23T03:40:00Z"
}
```

- `updateIntervalHours`: 6 bis 168. Es gilt die Einstellung der Oberfläche, sonst `updateCheck.intervalHours` der Policy, sonst 24.
- `source`: `ui`, `policy`, `default`.
- `registries`: die Registries, die die Prüfung abfragen darf (höchstens 32), `source`: `policy` oder `credential` (durch eine Anmeldung freigegeben).
- `enabled`, `reason` wie bei `GET /api/docker/updates`.
- `lastRunAt` fehlt vor dem ersten Lauf, `nextRunAt` bei ausgeschalteter Prüfung.
- Ohne Helper-Modul: `200` mit 24, `default`, leerer Liste und `reason: "unavailable"`.

| Fehler | Bedeutung |
|---|---|
| `500 internal`, `502 helper_unavailable` | wie bei der Update-Liste |

#### `PUT /api/settings/updates`

```json
{ "intervalHours": 12 }
```

Höchstens 1 KiB, unbekannte Felder sind ein Fehler. Erlaubt ist jede ganze Zahl von 6 bis 168; die Oberfläche bietet 6, 12, 24, 48 und 168 an. Antwort `200` wie `GET /api/settings`. Der Zeitgeber wird sofort neu gesetzt; `nextRunAt` der Antwort kann noch den alten Termin zeigen.

| Fehler | Bedeutung |
|---|---|
| `400 invalid_input` | Body nicht lesbar, unbekanntes Feld oder zu groß |
| `415 unsupported_media_type` | Body ist nicht `application/json` |
| `422 invalid_input` | Wert außerhalb von 6 bis 168 |
| `403 elevation_required` | Kein Verwaltungszugriff |
| `422 update_check_disabled` | Prüfung nicht verfügbar |
| `500 internal`, `502 helper_unavailable` | wie oben |

**Audit:** `docker_settings_update` und im Helper `helper_docker_settings_update` (Benutzer, Ergebnis, `old_interval_hours` und `new_interval_hours`, soweit bekannt).

---

### Einzelcontainer aktualisieren

Beide Routen verlangen Verwaltungszugriff, `X-CSRF-Token`, eine zulässige Origin und `Content-Type: application/json`. `{id}` wie beim Bearbeiten. Compose- und Stack-Container sind ausgeschlossen.

#### `POST /api/docker/containers/{id}/update/preview`

Max. 1 KiB, unbekannte Felder sind ein Fehler:

```json
{ "remoteDigest": "sha256:<64>", "waitSeconds": 30, "keepBackup": false }
```

`remoteDigest` ist der Wert aus `GET /api/docker/updates` und nur eine Erwartung: Die Vorschau fragt die Registry neu ab. `waitSeconds` 10 bis 120. Die Vorschau lädt nichts und verändert nichts. Antwort `200`:

| Feld | Inhalt |
|---|---|
| `confirmNonce`, `expiresAt`, `confirmName` | Bestätigung wie beim Bearbeiten |
| `changes`, `adjustments`, `calls`, `createBody` | wie beim Bearbeiten; `changes` ist leer, `calls` enthält vor dem Anlegen das Setzen des Tags |
| `impact` | `downtime`, `willStart`, `writableLayerBytes`, `writableLayerLost`, `anonymousVolumesKept`, `anonymousVolumesDetached`, `namedVolumesCreated`, `backupName`, `imageVolumesCreated`; nur mit der Warnung `writable_layer` zusätzlich `changes` ([Container-Schicht](#container-schicht-changes)) |
| `warnings` | `rollback_data_compat`, `shared_tag`, `tag_points_elsewhere`, `image_user_root`, `image_new_published_ports`, `origin_unverified` (nichts belegt, dass das laufende Image aus dieser Registry stammt), `writable_layer` (beim Ersetzen gehen Änderungen in der Container-Schicht verloren) und die Warnungen der Bearbeitung |
| `update` | `ref`, `oldImageId`, `tagImageId`, `newImageId`, `remoteDigest`, `sharedTag{containers,stacks}`, `imageChanges` |

`imageChanges` enthält nur geänderte Felder: `user{old,new}`, `entrypoint`, `cmd`, `healthcheck` (je `{old[],new[]}`), `exposedPorts`, `volumes` (je `{added[],removed[]}`), `labelKeys`, `envNames` (je `{added[],changed[],removed[]}`, nur Namen).

#### `POST /api/docker/containers/{id}/update/apply`

`{confirmNonce, acknowledged[]}`, max. 2 KiB. Antwort `202 {"jobId":"…"}`. Die Registry wird nicht erneut gefragt. Bei `502` oder abgebrochener Verbindung ist offen, ob der Job läuft: nicht wiederholen, sondern den Container prüfen.

`acknowledged` (höchstens 32 Codes, `^[a-z_]{1,64}$`) muss **jeden** Code aus `warnings` der Vorschau enthalten, sonst `409 ack_required`, ohne Schreibzugriff auf Docker. Die Nonce ist dann verbraucht; vor dem nächsten Versuch ist eine neue Vorschau nötig. `apply` misst neu: Eine Warnung, die nicht in der Vorschau stand, ergibt `409 conflict`. Eine Namenseingabe gibt es nicht; `confirmName` wird übergangsweise noch angenommen und ignoriert. Die Oberfläche wendet ohne Warnung direkt nach der Vorschau an.

##### Container-Schicht (`changes`)

`{paths[], total, complete}`: die Dateien, die der Container außerhalb seiner Mounts (und außerhalb von `/run`, `/var/run`, `/tmp`) geändert, angelegt oder gelöscht hat. `paths` höchstens 50, je höchstens 200 Zeichen und ohne Steuer- und Bidi-Zeichen; der Container bestimmt sie, also nur als Text anzeigen. `complete: false`: nicht lesbar oder über den Grenzen; `total` ist dann `0`, `paths` leer und die Warnung gilt trotzdem.

Den Status liefert `GET /api/docker/edit-jobs/{jobId}` (`kind: "update"`). Scheitert der Job, wird der alte Container wiederhergestellt und der Tag zurückgesetzt. `hints`: `tag_restore_failed` (das alte Image fehlt, der Tag zeigt auf das neue), `tag_moved_externally` (der Tag wurde von außen geändert und bleibt so).

#### Fehler

| HTTP | Fehlercode | Bedeutung |
|---|---|---|
| 400 | `bad_request`, `invalid_input` | Pfadparameter, Body oder Größenlimit |
| 401 | `unauthorized` | Keine Sitzung |
| 403 | `forbidden`, `elevation_required`, `denied` | CSRF, Origin, Verwaltungszugriff oder Bestätigung |
| 404 | `not_found` | Container unbekannt |
| 409 | `conflict` | Zustand oder Digest weicht von der Erwartung bzw. Vorschau ab |
| 409 | `busy`, `port_in_use` | Anderer Vorgang hält die Sperre bzw. Port belegt |
| 409 | `check_stale` | Die Registry-Abfrage der Vorschau ist gescheitert; `code` wie bei `GET /api/docker/updates` |
| 409 | `ack_required` | `apply`: Eine Warnung fehlt in `acknowledged`; neue Vorschau nötig |
| 415 | `unsupported_media_type` | JSON erforderlich |
| 422 | `update_check_disabled` | Update-Check ausgeschaltet |
| 422 | `update_unsupported` | Nicht aktualisierbar; `status` nennt den Update-Status |
| 422 | `no_update` | Bereits aktuell |
| 422 | `image_missing` | Neues Image fehlt lokal: `pullRef` über [Image laden](#image-laden) holen, dann erneut Vorschau. Ohne `pullRef` fehlt der Tag selbst |
| 422 | `policy_violation` | Mit `violations`; aus dem neuen Image `label_reserved`, `label_privileged` |
| 422 | `compose_managed`, `edit_unsupported`, `invalid_input` | Wie beim Bearbeiten |
| 429 | `rate_limited`, `too_many_confirmations` | Mit `Retry-After` |
| 502 | `helper_unavailable`, `docker_error` | Helper oder Docker fehlerhaft |
| 503 | `edit_unsupported` | Modul im Helper nicht verfügbar |

---

### Stack aktualisieren

Aktualisiert Dienste eines bereitgestellten Dockpit-Stacks auf das neue Image ihres Tags. Grundlage ist der **bereitgestellte** Stand, nie der Entwurf. Beide Routen verlangen Verwaltungszugriff, `X-CSRF-Token`, eine zulässige Origin und `Content-Type: application/json`.

#### `POST /api/docker/stacks/{name}/update/preview`

Max. 4 KiB, unbekannte Felder sind ein Fehler:

```json
{ "updates": [{ "ref": "docker.io/library/nginx:latest", "remoteDigest": "sha256:<64>" }], "waitSeconds": 30, "keepBackup": false }
```

1 bis 16 verschiedene kanonische Referenzen mit Tag; `remoteDigest` aus `GET /api/docker/updates` ist nur eine Erwartung. Die Vorschau fragt die Registry neu ab und **kann bis zu 90 Sekunden dauern**. Sie lädt nichts und verändert nichts.

Antwort `200`: die Stack-Vorschau wie beim Bereitstellen ([Stacks](#stacks)) mit folgenden Abweichungen:

| Feld | Inhalt |
|---|---|
| `services[]` | `action` nur `replace` oder `unchanged`; bei `replace` zusätzlich `imageChanges` wie beim [Einzelcontainer](#einzelcontainer-aktualisieren); Warnungen zusätzlich `image_user_root`, `image_new_published_ports`, `origin_unverified`, `writable_layer` (dann `impact.changes`, siehe [Container-Schicht](#container-schicht-changes)) |
| `warnings` | `orphaned_services`, `shared_tag`, `tag_points_elsewhere` |
| `updates[]` | je verschobenem Tag `ref`, `tagImageId`, `newImageId`, `remoteDigest`, `sharedTag{containers,stacks}` |
| `networksCreated`, `volumesCreated` | leer (ein Update legt nichts an) |

#### `POST /api/docker/stacks/{name}/update/apply`

`{confirmNonce, acknowledged[]}`, max. 2 KiB. `acknowledged` muss jeden Code aus `warnings` **und** aus allen `services[].warnings` der Vorschau enthalten, sonst `409 ack_required`; Regeln wie beim [Einzelcontainer](#post-apidockercontainersidupdateapply), die Oberfläche wendet bei Stacks aber nur dann ohne Klick an, wenn genau ein Image-Ziel angeboten wird und der Entwurf nicht vom bereitgestellten Stand abweicht. Antwort `202 {"jobId":"…"}`. Die Registry wird nicht erneut gefragt. Bei `500`, `502`, `503` oder abgebrochener Verbindung ist offen, ob der Job läuft: nicht wiederholen, sondern den Stack prüfen. Die Nonce eines Bereitstellens gilt hier nicht und umgekehrt.

Den Status liefert `GET /api/docker/stack-jobs/{jobId}` mit `kind: "stack_update"`, der zusätzlichen Phase `retag` und dem Schritt `retag`. Zurückgesetzt wird ganz oder gar nicht, einschließlich der Tags. `notes` kann `image_changed` enthalten. `hints` (nur beim Update, sonst fehlend): `tag_restore_failed`, `tag_moved_externally`.

#### Fehler

Zusätzlich bzw. abweichend zu den Fehlern der [Stacks](#stacks):

| HTTP | Fehlercode | Bedeutung |
|---|---|---|
| 409 | `stack_out_of_sync` | Der Stack weicht vom bereitgestellten Stand ab (z. B. geänderte `.env`, fehlendes Netzwerk): zuerst bereitstellen |
| 409 | `check_stale` | Die Registry-Abfrage ist gescheitert; `code` wie bei `GET /api/docker/updates` |
| 409 | `conflict`, `stack_revision_conflict` | Zustand oder Digest weicht von der Erwartung bzw. Vorschau ab |
| 409 | `ack_required` | `apply`: Eine Warnung fehlt in `acknowledged`; neue Vorschau nötig |
| 422 | `update_check_disabled` | Update-Check ausgeschaltet |
| 422 | `update_unsupported` | Nicht aktualisierbar; `status` nennt den Update-Status (fehlt bei falscher Plattform) |
| 422 | `no_update` | Bereits aktuell |
| 422 | `image_missing` | `missingImages[{service, ref}]`: `ref` als `name@sha256:…` über [Image laden](#image-laden) holen, dann erneut Vorschau; ohne Digest fehlt der Tag selbst |
| 422 | `policy_violation` | Mit `findings`; aus dem neuen Image `label_reserved`, `label_privileged` |

---

### Alle aktualisieren

Spezifikation `specs/updates-registry-settings.md` §7 und §8. Ein Lauf im Helper, helperweit höchstens einer. Alle Routen verlangen Verwaltungszugriff; ändernde zusätzlich `X-CSRF-Token` und eine zulässige Origin. Jeder Administrator mit Verwaltungszugriff darf den Status lesen und abbrechen.

| Route | Body | Antwort |
|---|---|---|
| `POST /api/docker/updates/all/prepare` | leer | `202 {"jobId": "…"}`; die Liste entsteht im Hintergrund |
| `GET /api/docker/updates/all` | – | Status des aktuellen bzw. letzten Laufs |
| `GET /api/docker/updates/all/{jobId}` | – | Status dieses Laufs |
| `POST /api/docker/updates/all/apply` | siehe unten, höchstens 16 KiB, strikt | `202 {"jobId": "…"}` |
| `POST /api/docker/updates/all/{jobId}/cancel` | leer | `200 {"jobId": "…"}` |

#### Status

```json
{
  "jobId": "<22 Zeichen>", "phase": "ready", "outcome": "", "reason": "",
  "startedBy": "saez", "startedAt": "2026-12-23T12:00:00Z", "finishedAt": null,
  "confirmNonce": "<22 Zeichen>", "expiresAt": "2026-12-23T12:15:00Z",
  "units": [ { "id": "u1", "kind": "stack", "name": "paperless", "services": ["db","web"], "stoppedServices": ["db"],
    "selected": true, "acknowledge": ["inputs_changed"], "warnings": [], "step": "", "outcome": "", "reason": "", "jobId": "" } ],
  "skipped": [ { "kind": "container", "name": "alt", "reason": "dockpit_stack" } ]
}
```

- `phase`: `preparing`, `ready`, `applying`, `done`. `outcome` (erst bei `done`): `completed`, `failed`, `cancelled`, `interrupted`; `reason` nennt, warum der Lauf nicht vollständig war.
- `confirmNonce` und `expiresAt` (15 min) erhält nur, wer `prepare` gestartet hat, mit demselben Verwaltungszugriff, solange bestätigt werden kann.
- Einheit: `kind` `stack` (alle betroffenen Dienste eines Compose-Stacks, ohne automatischen Rückweg) oder `container`. `selected` ist die Vorauswahl. `acknowledge` sind die Codes, die `apply` für diese Einheit verlangt. Stack: `warnings` in der Form von [Prüfen](#prüfen-check), aber nur die neuen und die bei jedem Lauf zu bestätigenden (früher bereitgestellte fehlen). Container: `ref`, `changes`, `imageChanges`, `sharedTag` wie in der [Vorschau](#einzelcontainer-aktualisieren).
- `step`: `""`, `pull`, `check`, `update`. `outcome` je Einheit: `""`, `updated`, `rolled_back`, `failed`, `skipped`, `not_run`.
- Höchstens 64 Einheiten und 1024 Einträge in `skipped`. Die geänderten Pfade (`changes.paths`) aller Einheiten zusammen sind auf 64 KiB begrenzt: Danach bleibt die Liste kürzer oder leer, `total` gilt weiter. Ein beendeter Lauf bleibt eine Stunde abrufbar, ein Helper-Neustart verwirft ihn.

`reason`-Codes des Laufs, der Einheiten und der Übersprungenen: `unmanaged`, `local`, `pinned`, `error`, `dockpit_stack`, `stopped`, `unit_limit`, `takeover`, `foreign_draft`, `too_many_warnings`, `too_many_shared`, `too_many_services`, `no_service`, `not_selected`, `cancelled`, `timeout`, `shutdown`, `not_authorized`, `verify`, `update_unsupported`. Dazu kommen die Fehlercodes der Einzelvorgänge (Laden, Vorschau, `check`, Job) und deren Job-Gründe. Clients brauchen einen Ersatztext für unbekannte Codes.

#### `apply`

```json
{ "confirmNonce": "<22 Zeichen>", "units": ["u1","u3"], "acknowledged": [ { "unit": "u1", "codes": ["inputs_changed"] } ] }
```

Nur Einheiten aus der Liste; jede Warnung jeder gewählten Einheit muss für diese Einheit bestätigt sein. Der erste Versuch mit gültiger Nonce verbraucht sie, außer bei `busy`. Nie automatisch wiederholen.

#### Fehler

| Fehler | Bedeutung |
|---|---|
| `400 invalid_input`, `422 invalid_input` | Body nicht lesbar oder Einheit nicht in der Liste |
| `415 unsupported_media_type` | `apply` ohne `application/json` |
| `403 elevation_required` | Kein Verwaltungszugriff |
| `403 denied` | Bestätigung ungültig oder abgelaufen |
| `404 not_found` | Kein solcher Lauf |
| `409 busy` | Ein Lauf oder ein anderer ändernder Vorgang läuft (`Retry-After`: 5) |
| `409 ack_required` | Nicht jede Warnung bestätigt; nichts gestartet |
| `422 update_check_disabled` | Prüfung ausgeschaltet oder nicht verfügbar |
| `429 rate_limited` | Höchstens 3 `prepare` in 10 min (`Retry-After`: 600) |
| `503 docker_unavailable` | Docker nicht erreichbar |
| `500 internal`, `502 helper_unavailable` | wie bei der Update-Liste |

**Audit:** `update_all_prepare`, `update_all_start`, je Einheit die Ereignisse des Einzelvorgangs, `update_all_end`, Abbruch mit beiden Benutzern.

---

## Helper-Operationen (Unix-Socket)

Intern, nicht Teil der öffentlichen API. Nur `dockpitd` spricht `dockpit-helper` über `/run/dockpit/helper.sock` an (`0660`, Gruppe des Web-Dienstes). Jede Verbindung wird per `SO_PEERCRED` geprüft; nur die UID von `dockpitd` ist erlaubt, alle anderen bekommen `403`. Feste Routen ohne Exec- oder Datei-Endpunkt. JSON-Bodys: `MaxBytesReader` 4 KiB + `DisallowUnknownFields` (Registry-Anmeldungen: 8 KiB).

| Operation | Parameter | Wirkung | Erhöhung / Audit |
|---|---|---|---|
| `POST /v1/auth` | `username`, `password` | PAM-Prüfung, dann Gruppenfreigabe; abgelehnte Anmeldedaten ergeben `401` nach 500 ms | – / Helper-Audit im Journal |
| `POST /v1/elevate` | `username`, `password` | wie `auth` + Mitglied einer Erhöhungsgruppe, gibt `{"token":"…"}` zurück | – / Helper-Audit im Journal |
| `POST /v1/elevate/drop` | Bearer-Token | Widerruft den Nachweis (`204`) | – |
| `GET /containers/json?all=true` | keine | Docker-Containerliste | – |
| `GET /containers/{id}/stats?stream=false&one-shot=false` | Container-ID oder -Name | Ein Docker-Statistik-Snapshot | – |
| `GET /networks` | keine | Docker-Netzwerkliste, im Helper auf wenige Felder reduziert, siehe unten (Spec Lars-Format, Review Elena: freigegeben mit Auflagen (2026-11-28), A1 umgesetzt in 45d2cdc) | nur lesend: keine / kein Audit |
| `POST /containers/{id}/start\|stop\|restart` | volle Container-ID (`^[a-f0-9]{64}$`), Bearer-Token | Docker-Lifecycle-Aktion. Ist die ID durch eine laufende oder offene Bearbeitung gesperrt: `409` (Klartext `edit in progress`). `start`/`restart` von Containern mit Label `io.dockpit.edit.job` laufen über den geprüften Start (eigener Label-Inspect unabhängig vom Edit-Modul, kein Proxy-Fallback; siehe [Geprüfter Start](#post-apidockercontainersidstartstoprestart)) | PAM-Verwaltungsfreigabe / Helper-Audit im Journal, bei Sperre `locked`; geprüfter Start `checked_start` (`success`, `not_modified`, `unverified` mit Warnstufe, `policy_violation`, `bind_identity_mismatch_stopped`, `unavailable`, `locked`, `busy`) |
| `GET /v1/docker/containers/{id}/edit` | volle Container-ID, Bearer-Token | Bearbeiten: liest den Container als `EditSpec` mit Revision und Policy-Befund | PAM-Verwaltungsfreigabe / `helper_docker_edit_inspect` |
| `POST /v1/docker/containers/{id}/edit/preview` | volle Container-ID, `EditSpec`, Bearer-Token | Bearbeiten: prüft den Spec, liefert Änderungen, Auswirkungen, Aufrufliste und eine einmalige Nonce | PAM-Verwaltungsfreigabe / `helper_docker_edit_preview` |
| `POST /v1/docker/containers/{id}/edit/apply` | volle Container-ID, `confirmNonce`, `confirmName`, Bearer-Token | Bearbeiten: wiederholt alle Prüfungen und startet den Ersatz als Job, siehe unten | PAM-Verwaltungsfreigabe / `apply_start`, `apply_end` |
| `POST /v1/docker/containers/create/preview` | `{spec, start, waitSeconds}`, Bearer-Token | Anlegen: prüft den Spec gegen die leere Baseline, liefert Einstellungen, Auswirkungen, Aufrufliste und Nonce | PAM-Verwaltungsfreigabe / `helper_docker_create_preview` |
| `POST /v1/docker/containers/create/apply` | `confirmNonce`, `confirmName`, Bearer-Token (kein `duplicateOf`) | Anlegen: wiederholt die Prüfungen und startet das Anlegen als Job; Rollback entfernt nur den Container dieses Jobs | PAM-Verwaltungsfreigabe / `helper_docker_create_apply` (Start und Ende) |
| `POST /v1/docker/containers/{id}/remove/preview` | volle Container-ID, leerer Body, Bearer-Token | Entfernen: prüft Zustand, Sperren und Stack-Labels, sammelt Auswirkungen, liefert Nonce und `calls[0]` (Budget 13 s) | PAM-Verwaltungsfreigabe / `helper_docker_remove_preview` |
| `POST /v1/docker/containers/{id}/remove` | volle Container-ID, `confirmNonce`, `confirmName`, Bearer-Token | Entfernen: wiederholt die Prüfungen unter der Job-Sperre und ruft fest `DELETE /v1.44/containers/<id>?force=false&v=false` auf, synchron, `204` ohne Body. Ohne Edit-Modul beide Routen `503 remove_unavailable` | PAM-Verwaltungsfreigabe / `helper_docker_remove_start` (synchron vor `DELETE`), `helper_docker_remove` |
| `GET /v1/docker/edit-jobs/{jobId}` | `jobId` (`^[A-Za-z0-9_-]{22}$`), Bearer-Token | Bearbeiten und Anlegen: liest den Jobstatus (mit `kind`), nur für denselben Benutzer | PAM-Verwaltungsfreigabe ohne Verlängerung (`peek`) / nur `denied` |
| `GET /v1/docker/images/pull/config` | Bearer-Token | Image laden: `{enabled, registries[], reason?}` aus der Policy | PAM-Verwaltungsfreigabe ohne Verlängerung (`peek`) / nur `denied` |
| `POST /v1/docker/images/pull` | `{"ref"}` ≤ 1 KiB, Bearer-Token | Image laden: normalisiert, prüft Policy, `insecure-registries`, Existenz, Platz; startet den Job (`202 {jobId, ref, pinnedByDigest}`). Docker-URLs nur über `url.Values`/`PathEscape`, Transport ohne Proxy | PAM-Verwaltungsfreigabe / `helper_docker_image_pull` (Start, Ende) |
| `GET /v1/docker/image-pulls/{jobId}` | `jobId`, Bearer-Token | Image laden: Jobstatus, nur für denselben Benutzer | PAM-Verwaltungsfreigabe ohne Verlängerung / nur `denied` |
| `POST /v1/docker/image-pulls/{jobId}/cancel` | `jobId`, leerer Body, Bearer-Token | Image laden: bricht den Job ab (`202`) | PAM-Verwaltungsfreigabe / `helper_docker_image_pull_cancel` |
| `GET /v1/docker/stack-folders` | Bearer-Token | Secrets-Ordner: Liste ([Abschnitt](#secrets-ordner)) | PAM-Verwaltungsfreigabe ohne Verlängerung (`peek`) / nur `denied` |
| `POST /v1/docker/stack-folders/preview`, `…/apply` | wie öffentlich, Bearer-Token | Secrets-Ordner: prüfen bzw. Freigabe in der Ablage des Helpers speichern | PAM-Verwaltungsfreigabe / `helper_docker_stack_folder_*` |
| `POST /v1/docker/stack-folders/{id}/revoke/preview`, `…/revoke` | wie öffentlich, Bearer-Token | Secrets-Ordner: Widerruf prüfen bzw. Eintrag entfernen | PAM-Verwaltungsfreigabe / `helper_docker_stack_folder_*` |
| `GET /v1/registries` | Bearer-Token | Registry-Anmeldungen: Liste ohne Tokens ([Abschnitt](#registry-anmeldungen)) | PAM-Verwaltungsfreigabe ohne Verlängerung (`peek`) / nur `denied` |
| `PUT /v1/registries/{registry}` | `{username, token, addresses[]}`, Bearer-Token | Prüft Felder, Adressen und `POST /auth`, speichert die Anmeldung. `addresses[]` ermittelt `dockpitd` | PAM-Verwaltungsfreigabe / `helper_registry_credential_set` |
| `DELETE /v1/registries/{registry}` | `{confirmName}`, Bearer-Token | Entfernt die Anmeldung | PAM-Verwaltungsfreigabe / `helper_registry_credential_delete` |
| `GET /v1/power` | keine | liest RAPL `energy_uj` unter `/sys/class/powercap`, gemeinsam für 250 ms gecacht und auf 100.000 µJ abgerundet | nur lesend: keine / kein Audit |
| `GET /v1/drives/smart` | keine | SMART-Kurzstatus, siehe unten | nur lesend: keine / kein Audit |
| `GET /v1/setup/status` | keine | `{"needed":bool}` | – / – |
| `POST /v1/setup/create` | `code`, `username`, `password`, `sudo` | `groupadd --force --system dockpit-admin [sudo]`, `useradd --no-create-home --no-log-init --shell /usr/sbin/nologin --groups …`, `chpasswd` (Passwort über stdin). Rollback: `userdel` bei `chpasswd`-Fehler | Einrichtungscode / Helper-Audit im Journal |

PAM-Anfragen für Authentifizierung und Verwaltungszugriff teilen sich ein Limit von vier gleichzeitigen Prüfungen und acht Starts pro Sekunde mit einem Burst von 16. Bei Überlast antwortet der Helper mit `429` und `Retry-After: 1`. Das Helper-Audit protokolliert feste Operations- und Ergebniswerte. Bei Docker-Aktionen mit gültiger Freigabe enthält es den vom Helper ermittelten Benutzernamen und die Container-ID auch bei einem Aktionsfehler. Passwörter, Einrichtungscodes und Freigabe-Token gelangen nicht ins Audit.

Lifecycle-Aktionen und Bearbeiten nimmt der Helper nur mit der vollen 64-stelligen Container-ID an. `dockpitd` löst Namen und eindeutige ID-Präfixe ab 12 Zeichen vorher selbst über die Containerliste auf. Unbekannte oder mehrdeutige Angaben ergeben `404 not_found`. Ablauf, Grenzen und Policy der Bearbeitung beschreibt `docs/specs/container-edit.md`.

### Bearbeiten: `apply` und `status` (Helper, intern)


- **`apply`:** Body ≤ 1 KiB `{"confirmNonce":"…","confirmName":"…"}`. Der Helper prüft zuerst die Freigabe und verbraucht erst danach die Nonce. Dann wiederholt er alle Prüfungen aus `preview` und vergleicht den Digest des neu berechneten Plans mit dem Plan aus `preview`.
- **Antworten von `apply`:**

| Status | `error` | Bedeutung |
|---|---|---|
| 202 | – | `{"jobId":"…"}`, der Job läuft |
| 403 | – | Freigabe, Nonce, Benutzer oder `confirmName` passen nicht, Audit `denied` |
| 409 | `conflict` | Revision, Image-, Netzwerk- oder Volume-Identität oder Plan-Digest weichen von `preview` ab, oder die volle ID ist durch eine laufende oder offene Bearbeitung gesperrt |
| 409 | `busy` | Eine andere Ersetzung oder ein Aufräumlauf läuft, oder im Journalverzeichnis liegt ein offener, unlesbarer oder fremder Eintrag |
| 422 | `policy_violation` | Der Plan verletzt die Policy inzwischen |

- **`edit_unsupported`:** Ist das Zustandsverzeichnis des Helpers (`-state-dir`, Standard `/var/lib/dockpit-helper`) unbrauchbar, meldet bereits `inspect` `edit_unsupported`. Die Ursache steht nur im Error-Log des Helpers.
- **`status`:** `200` mit `jobId`, `containerId`, `name`, `phase`, `outcome` (`null`, `applied`, `rolled_back`, `rollback_failed`), `newId`, `steps` und einer festen deutschen `message` ohne Docker-Rohtext. Bei `applied` kann der Job die Hinweise `backup_not_listed` und `backup_not_removed` tragen, dann lautet die Meldung „Container wurde ersetzt. Die Sicherung wird nicht automatisch entfernt.“ Ein Job eines anderen Benutzers ist nicht sichtbar (`404 not_found`, wie eine unbekannte `jobId`). Nach einem Helper-Neustart ist der Job nicht mehr im Speicher (`404`), das Ergebnis steht im Audit-Log.
- **Sperre:** Während eines Jobs und solange ein Journal-Eintrag offen ist (etwa nach `rollback_failed`), sind die alte und die neue volle ID gesperrt. `start`, `stop` und `restart` auf einer gesperrten ID ergeben `409` (Klartext `edit in progress`, kein JSON-Fehlercode) mit Audit `locked`. Namen werden nicht gesperrt, deshalb nimmt der Helper jede ändernde Container-Operation nur mit voller ID an.
- **Audit:** `apply_start` (mit `adjustment_paths` und `adjustments_dropped`, siehe [Einzelcontainer bearbeiten](#einzelcontainer-bearbeiten)), `apply_end` (bei `rollback_failed` mit dem Hinweis `rollback_step:<schritt>`), `recover` und `backup_cleanup` mit dem Benutzer `system` und dem auslösenden Benutzer des ursprünglichen Jobs, `locked`.
- **Aufräumlauf der Sicherungen:** Bricht das Budget (5 min) oder ein Shutdown eine lesende Prüfung ab, zählt und auditiert der Helper das nicht als `failed`. Bei erschöpftem Budget schreibt er pro Lauf eine Warnung ins Log mit den Feldern `deferred` und `reason`. Ein bereits gestartetes Entfernen einer Sicherung läuft vom Budget entkoppelt (höchstens 30 s) zu Ende und wird immer als `backup_cleanup` auditiert.

`dockpitd` speichert das Token ausschließlich in der serverseitigen Sitzung. Der Helper speichert nur den Hash des Tokens mit einer gleitenden Laufzeit von 15 Minuten und einem absoluten Ablauf nach 60 Minuten. Bei einer automatisch verdrängten Sitzung oder einem fehlgeschlagenen Widerruf kann die Freigabe bis zu ihrem Ablauf einen Platz im Helper-Kontingent belegen. Der Proxy begrenzt Docker-Antworten auf 16 MiB und nimmt bis zu acht gleichzeitige Anfragen an. Bei fehlendem Docker-Daemon oder ausgelastetem Proxy meldet der Helper `503`.

### `GET /networks` – Netzwerkliste (Spec Lars-Format, Review Elena: freigegeben mit Auflagen (2026-11-28), A1 umgesetzt in 45d2cdc)

- **Zweck:** Daten für das Netzwerk-Select im Bearbeitungsformular (`GET /api/docker/networks`). Der Docker-Socket ist root-gleich, deshalb läuft auch dieses Lesen über die feste Whitelist des Helper-Proxys (`internal/dockerproxy`).
- **Methode und Pfad:** genau `GET /networks`, Request-Target byte-genau verglichen. Kein Query (auch kein `filters`), kein Versionspräfix, kein Body, kein `Upgrade`. `POST /networks/create`, `GET /networks/{id}`, `/networks/` und jede Abweichung ergeben `404`. Der Helper erzeugt die Anfrage an den Daemon selbst (`GET /networks`), ohne Header des Aufrufers.
- **Parameter:** keine. Der Aufrufer bestimmt weder Netzwerk noch Filter.
- **Größenlimits:** Daemon-Antwort für diese Operation ≤ 4 MiB (statt 16 MiB wie die übrigen Proxy-Lesezugriffe), Timeout 25 s, höchstens 8 gleichzeitige Proxy-Anfragen. Der Helper dekodiert die Liste Element für Element (`internal/jsonlist`). Mehr als 4096 Einträge ergeben `502` (harte Obergrenze: weit über den Docker-Standard-Adresspools mit einigen Dutzend Bridge-Netzen, rund 1 KiB je Eintrag bei 4 MiB). Je Netzwerk werden nur die ersten 16 IPAM-Einträge gelesen, die Subnetzliste bleibt bis dahin Rohtext. Ausgabe: höchstens 256 Netzwerke (nach Namen sortiert, der Rest entfällt). Einträge mit einem Textfeld über 256 Byte entfallen. Ist `IPAM.Config` eines Netzwerks kein Array, antwortet der Helper für die ganze Liste mit `502` (strenger als `dockpitd`, das bei direktem Socket-Zugriff nur dieses Netzwerk verwirft; sicherheitlich neutral). `dockpitd` liest die Antwort mit denselben Grenzen (4 MiB, 4096 Einträge, gestreamt), sonst `502 docker_error`.
- **Über die Rechtegrenze (nur diese Felder, Docker-Feldnamen):** `Name`, `Id`, `Driver`, `Scope`, `Internal`, `Attachable`, `IPAM.Config[].Subnet`, `IPAM.Config[].Gateway`. **Nicht** durchgereicht: `Containers` (Container-Zuordnung und deren Adressen), `Labels`, `Options` (z. B. `parent`-Interface), `IPAM.Options`, `IPAM.Driver`, `IPRange`, `AuxiliaryAddresses`, `ConfigFrom`, `Created`, `EnableIPv6`, `Ingress`, `ConfigOnly`. Der Helper dekodiert in einen festen Typ und kodiert neu; Rohdaten des Daemons gehen nie durch. Antwortet der Daemon mit etwas anderem als einer JSON-Liste, meldet der Helper `502` ohne Daemon-Text.
- **Validierung in `dockpitd`** (zweite Stufe, gilt auch bei direktem Socket): Name `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`, ID 64 hex, Treiber `^[a-zA-Z0-9][a-zA-Z0-9_./:-]{0,127}$`, Scope `^[a-z]{1,16}$`. Sonst entfällt der Eintrag. Subnetz über `netip.ParsePrefix` (kanonisiert), Gateway über `netip.ParseAddr`, ohne Zone und nur im Subnetz, sonst entfällt das Gateway bzw. das Subnetz.
- **Rechte:** Nur lesend, **keine Erhöhung** nötig. Begründung: Die Liste ändert nichts am Host. Die Felder (Netzwerknamen, Treiber, Subnetze) zeigt jede angemeldete Sitzung bereits teilweise über die Container-Liste (Netzwerkname, IP), und Subnetze sind keine Geheimnisse. Container-Zuordnungen, Labels und Treiberoptionen, die mehr verraten könnten, bleiben im Helper. Gleiche Einstufung wie `GET /containers/json?all=true`.
- **Rollback:** entfällt (nur lesend). **Audit:** keins, nur Änderungen werden auditiert. Fehler loggt der Helper als `docker proxy request failed`.

### `GET /v1/drives/smart` – SMART-Kurzstatus

- **Parameter:** keine. Der Aufrufer bestimmt weder Geräte noch Optionen. Der Helper ermittelt die Geräte selbst aus `/sys/class/block`: nur ganze Datenträger, deren Pfad unter `/sys/devices` nicht in `virtual/` liegt. Damit fallen loop, dm, md und zram weg (`sysmon.DriveDevices`).
- **Validierung je Gerät:** Whitelist `^/dev/(sd[a-z]{1,4}|nvme[0-9]{1,6}n[0-9]{1,6})$`. `os.Lstat` muss ein Blockgerät ergeben, Symlinks und Zeichengeräte werden abgelehnt. Andere Geräte (`vd*`, `xvd*`, `mmcblk*`, `nvmeXcYnZ`) bleiben `unknown`.
- **Befehl:** `/usr/sbin/smartctl -j -H -A [-n standby] -- /dev/<dev>`. `-n standby` gilt nur für `/dev/sd*` und weckt keine schlafenden Platten. Aufruf über `exec.CommandContext`, ohne Shell, Env nur `PATH=/usr/sbin:/usr/bin:/sbin:/bin`, `LANG=C`. stderr wird verworfen. Exit-Bits 0/1 (Aufruf-/Öffnungsfehler) verwerfen die Messung; die übrigen Bits sind Gesundheitsmeldungen, das JSON wird trotzdem ausgewertet.
- **Grenzen:** Ergebnis 60 s gecacht (gemeinsam für alle Clients, ab Scan-Beginn). Während eines Scans kommt der letzte Stand zurück. Nach Ablauf des 4-s-Budgets übernimmt der Cache erfolgreiche Teilergebnisse, solange der Aufrufer den Scan nicht abgebrochen hat. Der Helper wartet je Gerät höchstens 1,2 s. Ein hängender Prozess behält bis zum tatsächlichen Ende einen der vier parallelen Plätze und dasselbe Gerät wird übersprungen. Höchstens 64 zulässige Geräte pro Scan, stdout ≤ 128 KiB. Der Client wartet ≤ 5 s und liest die Antwort mit ≤ 64 KiB.
- **Über die Rechtegrenze:** nur `{"/dev/<dev>": {"passed": bool, "temperatureC": number}}`, beide Felder optional. Temperatur nur im Bereich −40…150 °C. Keine Seriennummer, keine WWN, kein Modell, keine Rohattribute.
- **Rechte (Kernel-Quelle):** `CAP_SYS_RAWIO` für SATA, denn ATA-Passthrough (`ATA_12`/`ATA_16`) über `SG_IO` steht nicht in der Liste von `scsi_cmd_allowed()` (`drivers/scsi/scsi_ioctl.c`). `CAP_SYS_ADMIN` für NVMe: `NVME_IOCTL_ADMIN_CMD` läuft auch auf `/dev/nvmeXnY` über den Controller-Pfad, und `nvme_admin_cmd_allowed()` (`drivers/nvme/host/ioctl.c`) lässt Get Log Page nur mit `CAP_SYS_ADMIN` zu. Der Helper nutzt `DevicePolicy=closed` + `DeviceAllow=block-sd r`, `block-blkext r`, `char-nvme r`. Der Filter `~@mount` sperrt Mount-Systemaufrufe.
- **Ohne smartctl, im Container oder in der VM:** Fehlt `/usr/sbin/smartctl`, kommt eine leere Map zurück. Ohne passende Geräte ebenfalls. `dockpitd` zeigt dann `smart: "unknown"`, und die Temperatur kommt weiter aus hwmon, falls vorhanden.
- **Rollback:** entfällt (nur lesend). **Audit:** keins, nur Änderungen werden auditiert.

---

## Auslieferung der Oberfläche

- Alles außerhalb von `/api/` liefert `dockpitd` aus dem Verzeichnis `-web` (über `os.Root`, Symlinks können nicht aus dem Verzeichnis heraus zeigen).
- **Kein Verzeichnislisting.** Dateien werden direkt geliefert; Pfade **ohne Dateiendung**, die keine Datei sind (Angular-Routen wie `/docker/containers`, auch Verzeichnisse), bekommen `index.html`. Unbekannte Pfade **mit** Endung → `404 not_found`. Dotfiles (`/.git/…`) → `404`. Nur `GET`/`HEAD`.
- **CSP-Nonce:** Jede Antwort hat eine frische Nonce im `style-src`. In `index.html` wird jedes Vorkommen von `__CSP_NONCE__` durch diese Nonce ersetzt – das Frontend setzt dafür `<app-root ngCspNonce="__CSP_NONCE__">`. `index.html` wird mit `Cache-Control: no-store` ausgeliefert; die gehashten Bundles normal (mit `Last-Modified`).
- `script-src 'self'` ohne Nonce: **keine Inline-Skripte** in `index.html` (auch nicht vom Build erzeugte: Angular-Option `optimization.styles.inlineCritical` muss aus sein, sonst blockiert die CSP den `onload`-Handler).

## Ressourcenverbrauch (Messung)
Ubuntu 24.04-VM mit 2 vCPUs, `dockpitd` ohne Docker-Daemon: **Leerlauf 0 ms CPU/10 s, ≈ 8 MB RSS**; mit 1 bzw. 5 offenen Streams (1 Hz) **< 1 ms CPU pro Sekunde** (unter der Messauflösung von 10 ms), ≈ 9 MB RSS. Ohne Zuschauer läuft keine Messschleife. Ein Sample inkl. JSON-Kodierung kostet ≈ 5 µs bei 0 Heap-Allokationen (Benchmark mit 16 Threads auf nachgebildeten /proc-Dateien; echte Kernel-Lesezeit kommt hinzu).
