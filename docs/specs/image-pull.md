# Spezifikation: Image laden und geprüfter Start (Meilenstein 0.5, Phase B)

Status: **freigegeben mit Auflagen (Elena, 2026-11-28), Auflagen IP-1–IP-15 eingearbeitet.** Verfasst von Lars, Umsetzung: Gregor (Go), Kilian (Angular). Benutzer-Eckpunkte in Abschnitt 15, Freigabevermerk, Auflagen und vorläufige Teamlead-Entscheidungen (F-x) in Abschnitt 16.

Diese Spezifikation beschreibt

- die neue Helper-Operation `docker.image.pull` (Teil A, §1–§9), mit der `dockpitd` ein **fehlendes** Image aus einer freigegebenen öffentlichen Registry laden lässt, und
- die prüfende Helper-Operation `docker.container.start` (Teil B, §10) für Container mit Dockpit-Job-Label (Entscheidung O3 aus [container-create.md](container-create.md) §12).

Was nicht ausdrücklich abweicht, gilt aus [container-edit.md](container-edit.md) („Edit-Spec“) und [container-create.md](container-create.md) („Create-Spec“): Peer-Prüfung, Bearer-Token, `elevations.use` + `ElevateAuthorize`, `Cache-Control: no-store`, „Bodies nie protokollieren“, generische Fehler an Clients.

Bezug: Edit-Spec §2, §3, §5, §6.2; Create-Spec §5.3, §9, §12 (O3); `docs/ROADMAP.md` „0.5 – Docker vertiefen“ (Phase B); `linux-standards` §1, §4, §7; `security-standards` §14.

---

## Teil A – Image laden

## 1. Zweck und Umfang

**Im Umfang:**

- Ein Image per Referenz (Tag **oder** Digest) aus einer Registry der Host-Policy laden, für die Host-Plattform, ohne Anmeldung.
- Fortschritt (Phase, Bytes, Layer) als Job im Helper; `dockpitd` pollt und liefert SSE an das Frontend.
- Abbruch durch den Nutzer.
- Einbindung in `/containers/new` und Bearbeiten: aus `image_missing` wird „Image laden“.

**Nicht im Umfang:**

- **Bereits vorhandene Referenzen erneut laden** (Tag-Update, „Update-Check“). Phase B ist rein **additiv**: Ist die Referenz lokal auflösbar, antwortet der Helper `409 image_present` (§2, Punkt 2). Tag-Verschiebung bekommt eine eigene Spezifikation mit Vorschau.
- Registry-Anmeldung (`X-Registry-Auth`), private oder selbst gehostete Registries ohne Policy-Eintrag, freie Plattformwahl.
- Images löschen, `prune`, Aufräumen von Resten eines abgebrochenen Pulls (§6.6).
- Signaturprüfung (Docker Content Trust ist eine reine CLI-Funktion und über die Engine-API nicht verfügbar).

## 2. Grundsätze und Entscheidung „kein Vorschau-Schritt“

1. Nur der Helper spricht mit Docker. `dockpitd` übergibt eine Zeichenkette; der Helper normalisiert, prüft gegen die Policy und baut die Docker-Anfrage selbst (§4).
2. **Additiv:** Der Pull darf keine bestehende Referenz umbiegen. Der Helper prüft vor dem Start mit `GET /images/{ref}/json`, dass die normalisierte Referenz **nicht** existiert. Damit verschiebt Phase B nie einen Tag, erzeugt keine `<none>`-Images aus bestehenden Tags und löst bei laufenden Bearbeiten-/Anlegen-Vorschauen kein `image_changed` aus.
3. **Kein Vorschau-/Nonce-Schritt (Begründung, Elena E-1):** Vorschau und Namensbestätigung schützen in Edit/Create vor zerstörenden oder privilegrelevanten Änderungen an Containern. Ein additiver Pull ändert keinen Container, keinen Tag und keine Host-Datei außerhalb des Docker-Speichers; die einzige Wirkung ist Platzverbrauch, der hart begrenzt ist (§6.3). Die „Vorschau“ ist die normalisierte Referenz, die das Frontend vor dem Absenden anzeigt (§9) und die der Helper in der Antwort zurückgibt. Es gilt aber: Verwaltungszugriff, CSRF, Origin, Rate-Limit, Audit (§5, §8, §11).
4. **Fail closed:** Fehlender oder leerer Policy-Schlüssel `registries`, zu alte Docker-API, unklare Speicherlage → kein Pull (§4.3, §6.3).
5. **Wahrheit aus Docker:** Erfolg heißt nicht „Stream ohne Fehler“, sondern „Stream ohne Fehler **und** `GET /images/{ref}/json` liefert ein Image der Host-Plattform“ (§6.5).
6. **Keine Roh-Registry-Texte** an `dockpitd` oder Clients. Der Helper klassifiziert in feste Codes (§6.4); Rohtexte nur gekürzt und bereinigt ins Helper-Log.

## 3. Docker Engine API

Version und Präfix `/v1.44/` wie Edit-Spec §2. Docker-API < 1.44 (Debian 12 `docker.io` 20.10) → `pull_unsupported`. Debian 13 `docker.io` 26.1 (API 1.45) und Docker CE von docker.com sind unterstützt.

Verwendete Endpunkte (abschließend):

| Zweck | Methode und Pfad |
|---|---|
| API-Version, Host-Plattform (`Os`, `Arch`) | `GET /version` |
| `DockerRootDir`, `Driver`, `DriverStatus` | `GET /info` |
| Existenz vorher, Prüfung nachher | `GET /images/{canonical}/json` |
| Laden | `POST /images/create?fromImage={repo}&tag={tag-oder-digest}` (Body leer) |

**Nicht** gesendet: `platform`, `fromSrc`, `repo`, `message`, `changes`, `X-Registry-Auth`. Kein `/images/search`, kein `/distribution/{name}/json`, kein `/auth`.

**URL-Bau (IP-4, verbindlich):** Docker-URLs entstehen nur über `url.URL` und `url.Values` (Query) bzw. `url.PathEscape` (Pfadsegment `{canonical}` bei `/images/{…}/json`), nie per String-Verkettung. Unmittelbar vor dem Bau prüft der Helper jeden eingesetzten Wert (`fromImage`, `tag`, `canonical`) erneut gegen `^[a-z0-9._/:@-]+$`, und `..` darf nicht vorkommen. Ein Verstoß ist ein Programmfehler → `pull_failed`, kein Aufruf. Der Pull-Transport setzt `Proxy: nil` (keine `HTTP(S)_PROXY`-Umgebung, Ziel ist ausschließlich der Unix-Socket).

**Registry-Vertrauen (IP-12):** Vor dem Pull liest der Helper `RegistryConfig.IndexConfigs` aus `/info`. Ist für die Domain `Secure == false` eingetragen (`insecure-registries` in `daemon.json`), wird der Pull mit `422 registry_insecure` verweigert. Auth-Realm (Token-Server der Registry), Blob-Redirects (CDN) und `registry-mirrors` folgen der Konfiguration von dockerd und gehören damit zum Vertrauen in die eingetragene Registry (Hinweis in `INSTALL.md`).

Fakten aus der API-Definition v1.44 (Quelle: `moby/moby`, `api/docs/v1.44.yaml`, Operation `ImageCreate`, und Definitionen `CreateImageInfo`, `ProgressDetail`, `ErrorDetail`):

- `fromImage`: „The name may include a tag or digest … **The pull is cancelled if the HTTP connection is closed.**“ → Abbruch = Kontext der Anfrage abbrechen (§6.2).
- `tag`: „Tag or digest. **If empty when pulling an image, this causes all tags for the given image to be pulled.**“ → Der Helper sendet `tag` **immer** nicht leer; `fromImage` immer **ohne** Tag/Digest. Ein leerer `tag` ist ein Programmfehler und wird vor dem Aufruf abgefangen (Test P-N3).
- `platform`: „If the option is not set, the host's native OS and Architecture are used.“ → nicht senden.
- Antwort `200` mit `application/json` als Strom von JSON-Objekten (`CreateImageInfo`: `id`, `status`, `progress`, `progressDetail{current,total}`, `error`, `errorDetail{code,message}`). Fehler während des Pulls kommen **nach** dem `200` als Objekt mit `error`/`errorDetail`. `404`/`500` vor dem Strom tragen `ErrorResponse{message}`.
- `DockerRootDir`: „Root directory of persistent Docker state. Defaults to `/var/lib/docker` on Linux.“

Abweichung von älterer Doku (Context7 lieferte nur v1.8–v1.23): Dort fehlt `platform`, und `tag` heißt nur „Tag“. Maßgeblich ist v1.44.

Zeilenformat (moby `jsonmessage`, nicht in der OpenAPI beschrieben, deshalb tolerant parsen): Objekte durch `\r\n` getrennt. Bekannte `status`-Werte bei Layern: `Pulling fs layer`, `Waiting`, `Downloading`, `Verifying Checksum`, `Download complete`, `Extracting`, `Pull complete`, `Already exists`; ohne Layer: `Pulling from …`, `Digest: …`, `Status: Downloaded newer image for …`. Unbekannte Werte werden ignoriert. **VM-Prüfung:** Beim containerd-Image-Store (Docker 29 Standard bei Neuinstallation) weichen Statuswerte und Layer-IDs ab; Fortschritt darf dann gröber sein, Limits (§6.3) müssen trotzdem greifen.

## 4. Referenz und Registry-Policy

### 4.1 Grammatik

Eingabe `ref` (≤ 255 Byte, keine Leer- oder Steuerzeichen):

1. Muss `reImageRef` aus `dockeredit/imageref.go` erfüllen. Die reine Image-ID-Form `sha256:<64hex>` ist **unzulässig** (`ref_invalid`).
2. Aufteilen in `domain?`, `path`, `tag?`, `digest?` wie `refByHand`.
3. **Domain-Erkennung** wie `distribution/reference` (`splitDockerDomain`): Die erste Komponente ist eine Domain, wenn sie `.` oder `:` enthält oder `localhost` ist; sonst `domain = docker.io`. **Abweichung (IP-3):** `distribution/reference` wertet eine erste Komponente mit Großbuchstaben auch ohne `.`/`:` als Domain (z. B. `Foo/app:1` → Host `Foo`, auflösbar über den DNS-Suchpfad im LAN). Dockpit lehnt jede erste Komponente mit Großbuchstaben ohne `.`/`:` mit `ref_invalid` ab. Eckige Klammern (IPv6-Literal, z. B. `[::1]/a:1`) → `ref_invalid` (IP-13).
4. Domain in Kleinbuchstaben. `index.docker.io` → `docker.io`. Bei `docker.io` und einkomponentigem `path` wird `library/` vorangestellt.
5. Port in der Domain → `registry_not_allowed` (Policy-Einträge haben nie einen Port).
6. Weder Tag noch Digest → `ref_tag_required`. **Kein implizites `latest`**; ein ausdrückliches `:latest` ist erlaubt.
7. Tag **und** Digest (`name:tag@sha256:…`): zulässig; geladen wird **nur per Digest** (Docker-Verhalten), der Tag wird nicht gesetzt. Die Antwort meldet `pinnedByDigest: true` (siehe F-3).
8. `domain` muss exakt in `policy.registries` stehen, sonst `registry_not_allowed`.
9. **Invariante (IP-3):** `canonical` wird nach der Normalisierung erneut mit denselben Regeln geparst. Die dabei abgeleitete Domain muss byte-gleich der Policy-Domain aus Punkt 8 sein und `fromImage`/`tag` müssen sich identisch ergeben, sonst `registry_not_allowed`. Der Fuzz-Test prüft genau diese Invariante: Für jede akzeptierte Eingabe liegt die Domain des erneut geparsten `canonical` in `registries`, und der Durchlauf ist idempotent.

Ergebnis: `canonical = <domain>/<path>[:<tag>][@<digest>]`, Docker-Parameter `fromImage = <domain>/<path>`, `tag = <digest>` falls vorhanden, sonst `<tag>`. Beispiele:

| Eingabe | canonical | Befund |
|---|---|---|
| `nginx:1.27` | `docker.io/library/nginx:1.27` | – |
| `linuxserver/jellyfin:10.10.3` | `docker.io/linuxserver/jellyfin:10.10.3` | – |
| `Index.Docker.io/library/redis@sha256:<64>` | `docker.io/library/redis@sha256:<64>` | – |
| `ghcr.io/home-assistant/home-assistant:stable` | unverändert | – |
| `nginx` | – | `ref_tag_required` |
| `registry.example.com:5000/app:1` | – | `registry_not_allowed` |
| `localhost/app:1`, `10.0.0.5/app:1` | – | `registry_not_allowed` |
| `Foo/app:1`, `[::1]/app:1` | – | `ref_invalid` |
| `sha256:<64>` | – | `ref_invalid` |

Umsetzung als eigene Funktion `NormalizePullRef(ref string, registries []string) (PullRef, []Violation)` in `dockeredit` mit Fuzz-Test gegen eine handgeschriebene Referenz (wie `FuzzImageRef`).

### 4.2 Policy-Schlüssel `registries`

Neuer Schlüssel in `/etc/dockpit/container-policy.json` (Conffile, `root:root 0644`):

```json
"registries": ["docker.io", "ghcr.io", "lscr.io", "quay.io"]
```

Validierung in `Policy.validate()` (fehlerhafter Wert = ganze Policy ungültig, wie bisher):

- höchstens 16 Einträge, keine Dubletten;
- jeder Eintrag `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$` (mindestens ein Punkt, kein Port, kein `localhost`);
- kein IP-Literal (letztes Label rein numerisch → ungültig);
- `index.docker.io` ist als Eintrag unzulässig (nur `docker.io`, Normalisierung §4.1 Punkt 4).

Hinweis für Elena (E-4): Ein Admin kann beliebige Hostnamen eintragen, auch interne. Das ist eine bewusste Root-Entscheidung am Conffile; Dockpit selbst bietet keine Oberfläche zum Ändern.

### 4.3 Fehlender Schlüssel (Entscheidung, Elena E-2 / Nutzer F-1)

`Policy.Registries` wird als `*[]string` dekodiert, damit „fehlt“ und „leer“ unterscheidbar sind:

| Zustand | Wirkung |
|---|---|
| Schlüssel fehlt | **Pull aus** (`pull_unsupported`, Hinweis im Log „registries not set“). Edit/Create bleiben **an**. Kein einkompilierter Standard. |
| `[]` | Pull bewusst aus, gleiche Wirkung |
| ungültiger Wert | ganze Policy ungültig → Edit-Modul aus (bestehendes Verhalten, fail closed) |

Begründung: Die Registry-Liste ist eine Freigabe des Admins. Ein einkompilierter Standard würde bei Admins, die das Conffile angepasst haben (dpkg behält dann ihre Fassung ohne Schlüssel), stillschweigend Pulls freischalten. Unveränderte Conffiles erhalten den Schlüssel beim Upgrade automatisch. Die Policy wird wie bisher nur beim Helper-Start gelesen.

## 5. Operationskatalog (Helper-Socket)

| Operation | Helper-Route | Wirkung | Erhöhung | Audit |
|---|---|---|---|---|
| `docker.image.pull.config` | `GET /v1/docker/images/pull/config` | `{enabled, registries[], reason?}` | ja | nur `denied` |
| `docker.image.pull` | `POST /v1/docker/images/pull` | prüft, startet Job, `202 {jobId, ref}` | ja | `helper_docker_image_pull` (Start, Ende) |
| Status | `GET /v1/docker/image-pulls/{jobId}` | Jobstatus (§7) | ja, nur derselbe Benutzer | nur `denied` |
| Abbruch | `POST /v1/docker/image-pulls/{jobId}/cancel` | bricht ab, `202` | ja, nur derselbe Benutzer | `helper_docker_image_pull_cancel` |

`{jobId}`: `^[A-Za-z0-9_-]{22}$` (16 Byte `crypto/rand`, base64url). Fremde oder unbekannte Job-ID → `404 not_found` (keine Unterscheidung).

**Erhöhung ohne Verlängerung (IP-1, verbindlich):** `elevationGrants.use()` verlängert die Freigabe bei jedem Aufruf um 15 min (bis zum Maximum von 60 min). Ein Polling alle 1 s hielte den Verwaltungszugriff damit dauerhaft offen. Deshalb:

- Neue Methode `elevationGrants.peek(token, now)`: liefert den Benutzer einer gültigen Freigabe **ohne** `expires` zu ändern. `config` und Status nutzen `peek()`; nur `pull` und `cancel` nutzen `use()`.
- In `dockpitd` analog: `GET …/pull/config`, `GET …/pull/{jobId}` und `…/stream` laufen hinter einer Variante von `RequireElevated` ohne Verlängerung (`RequireElevatedNoExtend`); der SSE-Poller prüft vor jedem Poll Sitzung und Erhöhung ohne Verlängerung.
- Test: Erhöhung erteilen, 16 min lang jede Sekunde Status/Stream abfragen (Fake-Uhr) → danach `403` bzw. `elevation_required`, sowohl im Helper als auch in `dockpitd`.

**Grenzen:**

| Element | Limit |
|---|---|
| Body `pull` | ≤ 1 KiB, strikt: `{"ref": "<string>"}` |
| Body `cancel` | leer (`Content-Length: 0`) |
| Gleichzeitige Pulls | helperweit **1**; eigene Sperre `pulls.run` (`TryLock`), **nicht** die Edit-Job-Sperre (§6.1) |
| Rate-Limit Start | 3 je Minute je Benutzer (Token-Bucket wie `previewGate`), `429 rate_limited`, `Retry-After: 10` |
| Aufbewahrte Jobs | 16 abgeschlossene, 1 h im Speicher (wie Edit) |
| Strom von Docker | Zeile ≤ 64 KiB, gesamt ≤ 64 MiB, ≤ 256 verschiedene Layer-IDs, sonst Abbruch `pull_failed`. Die 64 MiB sind ein Schätzwert; auf der VM mit einem großen Image (≥ 5 GiB, viele Layer) messen und bei Bedarf anpassen (IP-15) |

### 5.1 `pull` – Prüfungen in dieser Reihenfolge

| # | Prüfung | Fehler |
|---|---|---|
| 0 | Erhöhung, `Content-Type: application/json`, strikte Dekodierung | `403` + Audit `denied` · `415` · `400 invalid_input` |
| 1 | Rate-Limit | `429 rate_limited` |
| 2 | `policy.registries` gesetzt und nicht leer | `422 pull_unsupported` |
| 3 | `GET /version`: API ≥ 1.44; `Os`/`Arch` gelesen | `422 pull_unsupported` |
| 4 | `NormalizePullRef` inkl. Invariante §4.1 Punkt 9 | `422 invalid_input`, Befunde `ref_invalid` · `ref_tag_required` · `registry_not_allowed` an `ref` |
| 4a | `/info`: `RegistryConfig.IndexConfigs[domain].Secure == false` (IP-12) | `422 registry_insecure` |
| 5 | Pull-Sperre frei; läuft bereits ein Pull **desselben Benutzers für dieselbe canonical-Referenz**, wird dessen `jobId` mit `200` zurückgegeben (idempotent) | `409 pull_busy` |
| 6 | `GET /images/{canonical}/json` (URL-Bau nach IP-4, §3) → `404` erwartet; `200` → kein Pull | `409 image_present` mit `imageId` |
| 7 | Speicherlage ermitteln, Startreserve (§6.3) | `422 pull_unsupported` (Lage unklar) · `422 insufficient_space` |
| 8 | Job anlegen, Audit `pull_start`, `202 {"jobId", "ref": canonical, "pinnedByDigest"}` | – |

## 6. Job-Ablauf

### 6.1 Sperren und Parallelität

- Eigene helperweite Sperre für Pulls, **getrennt** von der Edit/Create-Job-Sperre: Ein Pull dauert Minuten und darf Bearbeiten nicht blockieren. Konflikte sind ausgeschlossen, weil der Pull additiv ist (§2) und Create/Edit die Image-ID ohnehin vor und nach `create` prüfen (Create-Spec M-4).
- Ein Pull helperweit (deckt „ein Pull je Referenz“ ab und hält die Platzrechnung einfach). Erweiterung auf 2 parallel ist möglich, sobald §6.3 die Reserve beider Jobs summiert (F-4).
- Kein Journal: Der Pull ändert keinen Container. Stirbt der Helper, schließt sich die Verbindung und dockerd bricht den Pull ab (API-Doku). Nach Neustart kennt der Helper den Job nicht mehr → Status `404`; das Frontend zeigt „Ladevorgang unbekannt“ und wiederholt die Vorschau (§9).

### 6.2 Docker-Aufruf und Abbruch

- Eigener HTTP-Client für den Pull **ohne** client-weites `Timeout`, `ResponseHeaderTimeout: 60 s`, Redirects aus (wie `HTTPEngine.write`), eigener `http.Transport` mit **`Proxy: nil`** und Unix-Dialer. Der Kontext des Jobs ist ein Kind des Helper-Kontexts (Shutdown bricht ab).
- **Gesamtzeit** 90 min, **Leerlauf** 120 s ohne gültige Stromzeile → Abbruch, Code `timeout`.
- Abbruch (Nutzer, Limit, Zeit, Shutdown) = `cancel(cause)` eines `context.WithCancelCause`-Kontexts. Damit schließt der Client die Verbindung, und dockerd bricht den Pull ab. Danach wird der Strom nicht weiter gelesen.
- **Ursache zuerst (IP-10):** Ist der Job-Kontext beendet, bestimmt `context.Cause(ctx)` den Code (`cancelled`, `shutdown`, `size_limit_exceeded`, `insufficient_space`, `timeout`), **bevor** irgendein Fehlertext klassifiziert wird. Die Textklassifizierung (§6.4) gilt nur für Fehler, die nicht aus einer eigenen Abbruchursache stammen.
- Parser: `bufio.Scanner` mit Puffer 64 KiB (`ScanLines` entfernt `\r`), je Zeile `json.Unmarshal` in eine Struktur mit genau den Feldern aus §3. Ungültiges JSON → `pull_failed`. `id` zählt nur als Layer, wenn sie `^[a-f0-9]{12}$` erfüllt (beim containerd-Store ggf. andere Form; dann nur Bytes über `progressDetail`, siehe VM-Prüfung §14).

### 6.3 Größen- und Platzlimit

**Messung der Downloadgröße:** je Layer-ID das größte `progressDetail.total` aus `Downloading`-Zeilen (komprimierte Blob-Größe aus dem Manifest; dockerd prüft Größe und Digest, ein Unterbieten scheitert an der Prüfung). `Already exists` zählt 0. `sumTotal` = Summe über alle Layer. `current` je Layer = größtes `progressDetail.current`, bei `Download complete`/`Pull complete` = `total`.

**Messung des freien Platzes:** `DockerRootDir` aus `/info` muss absolut und bereits bereinigt sein (`filepath.IsAbs` und `filepath.Clean(p) == p`, kein `..`), sonst `pull_unsupported` (IP-14). Beim Start öffnet der Helper `DockerRootDir` mit `O_PATH|O_DIRECTORY|O_CLOEXEC` und liest `fstatfs` (`Bavail × Bsize`). Meldet `/info` den containerd-Image-Store (`DriverStatus` enthält `["driver-type", "io.containerd.snapshotter.v1"]`), liegen Layer unter dem containerd-Root; dann zusätzlich `/var/lib/containerd` (Debian-Standard, **distributionsspezifisch**; Fedora/Arch identisch, ein abweichendes `root` in `/etc/containerd/config.toml` wird **nicht** gelesen) und es gilt das Minimum beider Werte. Fehlt der Pfad oder schlägt `fstatfs` fehl → `pull_unsupported` (fail closed, F-5).

**Reserve** `R = max(2 GiB, 5 % der Dateisystemgröße)`, höchstens 20 GiB.

| Zeitpunkt | Regel | Folge |
|---|---|---|
| vor dem Start | `avail ≥ R + 1 GiB` | sonst `422 insufficient_space`, kein Docker-Aufruf |
| bei jedem Anstieg von `sumTotal` | `sumTotal ≤ 10 GiB` | sonst Abbruch `size_limit_exceeded` |
| bei jedem Anstieg von `sumTotal` | `availStart ≥ R + 2,5 × sumTotal` (komprimiert + entpackt, Faustwert) | sonst Abbruch `insufficient_space` |
| alle 2 s während des Jobs (`fstatfs` auf die offenen Deskriptoren) | `avail ≥ R` | sonst Abbruch `insufficient_space` (schützt vor Entpack-Bomben und parallelem Platzverbrauch) |
| alle 2 s während des Jobs (IP-5) | `availStart − availNow ≤ 2,5 × 10 GiB` | sonst Abbruch `size_limit_exceeded` |

Die Verbrauchsregel (IP-5) gilt **immer** und ist maßgeblich, solange der VM-Mitschnitt nicht belegt, dass der containerd-Store `progressDetail.total` zuverlässig liefert. Fehlen die Totals, greift die 10-GiB-Grenze sonst gar nicht. Fremder Platzverbrauch auf demselben Dateisystem zählt mit; das ist gewollt (fail closed).

Faktor 2,5 und Reserve sind Faustwerte (E-3). 10 GiB als Konstante im Code, nicht in der Policy (F-2).

### 6.4 Fehlerklassifizierung

Nur wenn keine eigene Abbruchursache vorliegt (§6.2, IP-10), werden `error`/`errorDetail.message` aus dem Strom bzw. `ErrorResponse.message` vor dem Strom klassifiziert, und zwar **nur** im Helper (Teilstring, Kleinbuchstaben, in dieser Reihenfolge):

| Muster | Code |
|---|---|
| `toomanyrequests`, `rate limit` | `registry_rate_limited` |
| `manifest unknown`, `not found`, `pull access denied`, `repository does not exist`, `unauthorized`, `denied` | `image_not_found` (Docker unterscheidet „fehlt“ und „braucht Anmeldung“ nicht verlässlich) |
| `no matching manifest`, `platform` | `platform_unavailable` |
| `no space left on device` | `insufficient_space` |
| `dial tcp`, `i/o timeout`, `tls:`, `connection refused`, `no such host`, `temporary failure in name resolution`, `context deadline` | `registry_unreachable` |
| alles andere, auch HTTP-Status ≠ 200 ohne Muster | `pull_failed` |

Helper-Log: Code, canonical, HTTP-Status und Rohtext gekürzt auf 512 Byte, Steuerzeichen und Nicht-ASCII durch `?` ersetzt (Log-Injection durch eine bösartige Registry). Audit und Status erhalten **nur** den Code.

### 6.5 Abschluss und Prüfung

Strom endet ohne `error`:

1. `GET /images/{canonical}/json` muss `200` liefern, sonst `verify_failed`.
2. `Os` und `Architecture` des Images gleich `Os`/`Arch` aus `/version` (`Variant` wird nicht verglichen), sonst `platform_unavailable`. Das Image bleibt liegen (Löschen ist nicht Teil von Phase B); die Meldung sagt das.
3. Bei Digest-Referenz: `RepoDigests` enthält `<domain>/<path>@<digest>` (Docker kürzt `docker.io/` ggf. weg; Vergleich nach Normalisierung), sonst `verify_failed`.
4. Ergebnis `pulled` mit `imageId` (`^sha256:[a-f0-9]{64}$`) und `repoDigest` (erster passender Eintrag aus `RepoDigests`, sonst leer).

### 6.6 Reste nach Abbruch

Bei einem Abbruch verwirft dockerd unvollständige Downloads. Vollständig geladene Layer können im Speicher bleiben (beim containerd-Store als Content-Blobs). Phase B räumt nicht auf; `INSTALL.md` nennt `docker image prune` bzw. `docker system df` als manuelle Abhilfe.

## 7. Statusmodell

`GET /v1/docker/image-pulls/{jobId}`:

```json
{
  "jobId": "…", "kind": "pull", "ref": "docker.io/library/nginx:1.27", "pinnedByDigest": false,
  "phase": "downloading",
  "outcome": null,
  "code": "",
  "message": "",
  "bytes": { "current": 41943040, "total": 73400320 },
  "layers": { "total": 7, "done": 2, "cached": 1 },
  "imageId": null, "repoDigest": null,
  "startedAt": "2026-11-28T14:00:00Z", "updatedAt": "2026-11-28T14:00:12Z"
}
```

- `phase` ∈ `starting` (bis zur ersten Layer-Zeile), `downloading` (mindestens ein Layer lädt), `extracting` (alle bekannten Layer geladen, mindestens einer entpackt), `verifying` (§6.5), `done`.
- `outcome` ∈ `null`, `pulled`, `failed`, `cancelled`.
- `code`: bei `failed` einer aus §6.4 oder `size_limit_exceeded`, `timeout`, `verify_failed`; bei `cancelled` `cancelled` oder `shutdown` (Helper wird beendet).
- `bytes.total` ist die bisher bekannte Summe und kann wachsen (Layer-Größen kommen nacheinander); das Frontend zeigt bis `phase=extracting` keinen Prozentwert, sondern „x von mindestens y“.
- `layers.cached` = `Already exists`; `done` zählt `Pull complete` und `Already exists`.
- `message` aus festem Katalog (Deutsch, keine Rohtexte):

| Code | Meldung |
|---|---|
| `pulled` | „Image wurde geladen.“ |
| `cancelled` | „Laden abgebrochen. Bereits geladene Teile können Speicher belegen.“ |
| `shutdown` | „Laden abgebrochen, weil der Dockpit-Dienst beendet wurde.“ (nur im Audit sichtbar, da der Status danach verloren ist) |
| `image_not_found` | „Image nicht gefunden oder nicht öffentlich. Prüfe Name und Tag.“ |
| `registry_rate_limited` | „Die Registry begrenzt gerade Downloads. Versuche es später erneut.“ |
| `registry_unreachable` | „Registry nicht erreichbar. Prüfe die Netzwerkverbindung des Servers.“ |
| `platform_unavailable` | „Für diese Server-Plattform gibt es das Image nicht.“ (bei §6.5 Punkt 2 zusätzlich „Das geladene Image bleibt gespeichert.“) |
| `size_limit_exceeded` | „Das Image ist größer als 10 GiB. Laden abgebrochen.“ |
| `insufficient_space` | „Zu wenig freier Speicher für Docker. Laden abgebrochen.“ |
| `timeout` | „Laden dauert zu lange oder stockt. Abgebrochen.“ |
| `verify_failed`, `pull_failed` | „Laden fehlgeschlagen. Details stehen im Helper-Protokoll.“ |

Feinschliff der Texte: Jelena (UX-Copy).

## 8. `dockpitd`: öffentliche API und SSE

| Route | Stufe | Weiterleitung |
|---|---|---|
| `GET /api/docker/images/pull/config` | Verwaltungszugriff | `pull.config` |
| `POST /api/docker/images/pull` | Verwaltungszugriff + CSRF + Origin, Body ≤ 1 KiB `{ref}` | `pull` |
| `GET /api/docker/images/pull/{jobId}` | Verwaltungszugriff | Status |
| `GET /api/docker/images/pull/{jobId}/stream` | Verwaltungszugriff, SSE | Status (gepollt) |
| `POST /api/docker/images/pull/{jobId}/cancel` | Verwaltungszugriff + CSRF + Origin, leerer Body | `cancel` |

`jobId` wird in `dockpitd` gegen `^[A-Za-z0-9_-]{22}$` geprüft (`editJobID`). Weiterleitung als neu serialisiertes, typisiertes Objekt; Antworten des Helpers werden auf die Felder aus §7 projiziert (unbekannte Felder verworfen, Strings längenbegrenzt).

**SSE:**

- **Ein Poller je (Sitzung, jobId) (IP-2):** Jeder Poller fragt den Helper mit dem **eigenen** Bearer seiner Sitzung ab, nie mit dem Token einer anderen Sitzung; es gibt keinen geteilten Poller je jobId. Mehrere Tabs derselben Sitzung dürfen sich einen Poller teilen. Intervall 1 s, Ende nach terminalem `outcome`, ohne Abonnenten, bei Logout, Erhöhungsende oder Shutdown.
- Grenzen: 2 Pull-Streams je Sitzung, 8 gesamt → `503 too_many_streams` (bestehender Code). Damit höchstens 8 Helper-Abfragen je Sekunde.
- Ereignisse: `event: status` mit dem Status aus §7 nur bei Änderung, `: ping` alle 15 s, `event: done` mit dem Endstatus, danach schließt der Server. Schreibfenster, `X-Accel-Buffering: no`, Ende bei Client-Abbruch, Logout und Shutdown wie `systemStream`.
- **Verwaltungszugriff läuft ab:** Das Polling verlängert die Erhöhung **nicht** (IP-1, §5). Ist die Erhöhung der Sitzung abgelaufen oder antwortet der Helper `403`, sendet `dockpitd` `event: error` mit `{"error":"elevation_required"}` und schließt. Der Job läuft weiter; nach erneuter Erhöhung verbindet sich das Frontend neu (F-6).

Fehlercodes an Clients (vollständig für diese Routen): `invalid_input` (mit Befunden `ref_invalid`, `ref_tag_required`, `registry_not_allowed`), `pull_unsupported`, `registry_insecure`, `pull_busy`, `image_present`, `insufficient_space`, `rate_limited`, `denied`/`elevation_required`, `not_found`, `too_many_streams`, `internal`; im Jobstatus zusätzlich die Codes aus §7.

`API.md` (Lukas): Abschnitt „Image laden“ mit Routen, Status, SSE-Ereignissen und Codes.

## 9. Frontend-Einbindung (Kilian, Isabel, Jelena)

- Beim Öffnen von `/containers/new` und Bearbeiten lädt das Formular einmal `GET …/pull/config`. Bei `enabled=false` gibt es keinen Button; der Hinweis an `image_missing` nennt den Grund („Image-Laden ist auf diesem Server nicht freigegeben“).
- `422 image_missing` aus `create/preview` bzw. `edit/preview`: am Feld „Image“ (bestehende synthetische Verletzung) zusätzlich der Button **„Image laden“**.
  - Clientseitige Vorprüfung mit derselben Normalisierung (eigener Mapper, unit-getestet) zur Anzeige: „Wird geladen: `docker.io/library/nginx:1.27` (Plattform des Servers)“. Ohne Tag/Digest ist der Button deaktiviert mit Hinweis „Gib einen Tag an, z. B. `:1.27` oder `:latest`.“; fremde Registry → Hinweis mit der Liste aus `config`. Maßgeblich bleibt die Prüfung im Helper.
  - Bei `name:tag@digest` zeigt die Oberfläche: „Geladen wird per Digest. Der Tag `<tag>` wird nicht geprüft und nicht gesetzt.“ (F-3)
  - Klick → kurze Bestätigung (kein Namen-Eintippen, da additiv) → `POST …/pull` → Fortschrittszeile unter dem Feld (Phase, „x MB von mindestens y MB“, Layer `done/total`, Button „Abbrechen“ mit Rückfrage).
  - `pulled` → automatisch erneute **Vorschau** (nie automatisches Anlegen/Übernehmen). `409 image_present` → ebenfalls erneute Vorschau.
  - `failed`/`cancelled` → Meldung aus `message`, Button wieder aktiv.
- Die laufende `jobId` hält ein Service (Signal) je Sitzung, damit das Verlassen und Wiederöffnen des Formulars den Stream wieder aufnimmt. `404` auf den Status → „Ladevorgang unbekannt (Dienst neu gestartet?)“ und erneute Vorschau.
- Ändert der Nutzer das Image-Feld während eines Pulls, bleibt der Pull für die alte Referenz sichtbar, wird aber nicht mehr der Vorschau zugeordnet.
- Keine Rohtexte, kein `[innerHTML]`; Fortschritt mit `role="progressbar"` und `aria-valuetext`, solange `total` unsicher ist ohne `aria-valuenow`.

---

## Teil B – Geprüfter Start `docker.container.start`

## 10. Prüfender Start für Dockpit-Container (O3)

### 10.1 Zweck und Abgrenzung

Ein mit `start=false` angelegter oder später gestoppter Dockpit-Container wird heute über den Proxy ohne erneute Bind-Prüfung gestartet (Create-Spec §9, Restrisiko O3). Docker löst Bind-Quellen erst beim Start auf; zwischenzeitlich kann eine Quelle durch einen Symlink oder Mount ersetzt oder die Policy enger geworden sein.

- Gilt für **jeden** Container mit Label `io.dockpit.edit.job` (beliebiger Wert), also alle mit Dockpit angelegten oder bearbeiteten Container, für `start` **und** `restart`.
- Keine neue öffentliche Route: Der bestehende Helper-Pfad `POST /containers/{id}/start|restart` (`handleDocker`) leitet Container mit Label **zwingend** an `Edit.CheckedStart` statt an den Proxy. Ein ungeprüfter Weg für solche Container existiert damit nicht mehr. Container ohne Label: unverändert über den Proxy. `stop` bleibt ungeprüft.
- **Bleibendes Restrisiko:** Starts durch dockerd selbst (Restart-Policy beim Booten oder Daemon-Neustart) und durch `docker start` auf der Konsole umgehen den Helper. `INSTALL.md` vermerkt das.

### 10.2 Ablauf (synchron, kein Job)

| # | Schritt | Fehler |
|---|---|---|
| 0 | Erhöhung, volle ID (bestehend) | `403` + Audit `denied` |
| 1 | **Label-Erkennung unabhängig vom Edit-Modul (IP-6):** Inspect (5 s) über einen eigenen, schmalen Engine-Zugang in `helperapi` (nur `GET /v1.44/containers/{id}/json`, liest nur `Config.Labels` und `State`), der auch bei `s.Edit == nil` besteht. Heute überspringt `handleDocker` die Sperrprüfung bei `s.Edit == nil`; das entfällt. Inspect-Fehler oder Timeout → **kein** Proxy-Fallback | `503 start_check_unavailable` (Docker nicht erreichbar) bzw. `409` (Timeout, wie gesperrt) |
| 2 | Ohne Label → Proxy wie bisher (inkl. `LockedContainer`, wenn das Edit-Modul an ist) | – |
| 3 | Mit Label und Edit-Modul aus (`s.Edit == nil`, z. B. Policy ungültig) → **kein Start** (E-6). Mit Label und Edit-Modul an: `LockedContainer(id)` (ID- und Label-Sperre, S-3) | `503 start_check_unavailable` · `409 edit in progress`, Audit `locked` |
| 4 | Edit-Job-Sperre `TryLock` (verhindert, dass ein Edit-Job denselben Container währenddessen ersetzt); Freigabe am Ende | `409 busy` |
| 5 | `supported()` wie Edit | `422 edit_unsupported` |
| 6 | `start` und Container läuft bereits → `304` ohne weitere Schritte | – |
| 7 | Normalisieren zu `EditSpec` (wie `load()`); Verbotsprüfungen ohne Baseline-Ausnahmen, **ohne** Label- und Namensprüfungen (Labels und Name ändern sich beim Start nicht, das eigene Job-Label würde sonst `label_reserved` auslösen): Binds/Volumes mit frischem `bindEnv` (`CheckMounts`), Geräte, Caps, `securityOpt`, Netzwerkmodus, reservierte Ports. **Ports (IP-9):** nur reservierte Ports werden geprüft; `port_in_use` durch den Container selbst (bei `restart` läuft er noch) entsteht nicht, Belegung durch andere meldet Docker selbst. Nicht modellierte Felder → Befund wie bei `inspect` | `422 policy_violation` mit Befunden |
| 8 | Docker `start` bzw. `restart` (30 s) | Docker-Status wie Proxy (`404`, `502`) |
| 9 | Nach dem Start (≤ 10 s warten bis `Running` mit PID): `ContainerMounts(pid)` und Bind-Identitäten wie Edit-Spec §6.2 Schritt 6 gegen die Identitäten aus Schritt 7. Abweichung → sofort `stop` mit **t = 0** (SIGTERM, sofort danach SIGKILL durch Docker; kein eigenes `kill`, IP-8) | `422 policy_violation`, Befund `bind_identity_mismatch` |
| 10 | Container beendet sich vor Schritt 9 selbst → Start ist erfolgt (Docker-Semantik), die Prüfung nach dem Start fehlt: Ergebnis **`unverified`** (IP-7), Audit mit Warnstufe (`slog.LevelWarn`, Hinweis `exited_before_check`), Antwort `200 {"result":"unverified"}`; die Oberfläche zeigt „Gestartet, aber sofort beendet. Mounts konnten nicht geprüft werden.“ | `200` |

Antworten: `204` bzw. `304` wie bisher, `200` nur für `unverified`; Fehler-Body `{"error": "<code>", "violations": [...]}` mit `application/json`.

**Restart-Policy beim Daemon-Start (IP-9, VM-Test):** Container mit `start=false` angelegt und Restart-Policy `always` bzw. `unless-stopped`, danach `systemctl restart docker` (bzw. Neustart des Hosts). Die Docker-Doku beschreibt für `always` den Start beim Daemon-Start, für `unless-stopped` dasselbe außer nach ausdrücklichem Stopp. Ob das auch für **nie gestartete** Container gilt, ist nicht dokumentiert und wird gemessen. Startet dockerd ihn selbst, wird Create nachgezogen: Die Kombination `start=false` + `always`/`unless-stopped` wird mit Befund `restart_policy_requires_start` abgelehnt, oder es gibt mindestens die Warnung `binds_unverified_until_start` mit Zusatz „Docker startet den Container ggf. selbst ohne Prüfung“. Entscheidung nach dem VM-Ergebnis (Restpunkt). `dockpitd` (`containerAction`) übersetzt `422`/`503` typisiert an den Client; das Frontend zeigt in der Containerliste „Start verweigert“ mit den Befunden (Text: Jelena).

Folge für die Create-Spec: Die Warnung `binds_unverified_until_start` bleibt, Text wird zu „Bind-Mounts werden beim ersten Start geprüft.“ Restrisiko O3 in `INSTALL.md` auf §10.1 eingrenzen.

### 10.3 Unit

Keine Änderung: `/proc/<pid>/mountinfo` liest der Helper schon heute (Edit-Spec §8), `stop` ist bereits im Engine-Interface.

---

## 11. Audit

Helper (`EditAudit`-Senke, `AuditEvent.Kind`):

| Operation | Felder |
|---|---|
| `image_pull_start` | user, jobId, `ref` (canonical), `registry`, `pinnedByDigest`, bei `name:tag@digest` **Tag und Digest** (F-3), Ergebnis `started` oder Ablehnungscode (`invalid`, `registry_not_allowed`, `registry_insecure`, `image_present`, `pull_busy`, `insufficient_space`, `pull_unsupported`, `rate_limited`) |
| `image_pull_end` | user, jobId, ref, `outcome`, `code` (inkl. `shutdown`), `imageId`, `repoDigest`, `bytesTotal`, `layers`, `durationMs` |
| `image_pull_cancel` | user, jobId, ref, Ergebnis |
| `checked_start` | user, containerId, Name, Aktion (`start`/`restart`), Ergebnis (`success`, `not_modified`, `unverified` mit Warnstufe, `policy_violation`, `bind_identity_mismatch_stopped`, `unavailable`, `locked`, `busy`), Befundcodes, geprüfte Bind-Quellen (Pfade, keine Inhalte) |

**Abgelehnte Eingaben (IP-11):** Bei `invalid`/`ref_invalid` geht **nie** die Roh-Eingabe ins Audit, nur der Code. Bei `registry_not_allowed`/`ref_tag_required` darf die Referenz nur bereinigt (Zeichensatz `[a-z0-9._/:@-]`, sonst `?`) und auf 255 Byte gekürzt erscheinen. **Shutdown (IP-11):** Beim geordneten Beenden des Helpers schreibt jeder laufende Pull `image_pull_end` mit `outcome=cancelled`, `code=shutdown`, bevor der Prozess endet (`Service.Wait`). Bei einem Absturz fehlt der End-Eintrag; das ist ein akzeptiertes Restrisiko (ein Start ohne Ende ist im Audit erkennbar).

`dockpitd` auditiert mit Präfix `docker_image_pull_*` bzw. die bestehenden Lifecycle-Ereignisse. **Nie:** Registry-Rohtexte, Tokens, Bearer, Env-/Label-Werte.

## 12. Packaging, Unit, Doku

- `packaging/container-policy.json` erhält `"registries": ["docker.io", "ghcr.io", "lscr.io", "quay.io"]`. Conffile: Maintainer-Skripte ändern es nicht; dpkg fragt bei lokal geänderter Datei (bzw. behält sie mit `--force-confold`).
- **`INSTALL.md` (Lukas):** Schlüssel `registries` mit Standardwerten; Vertrauen in eine eingetragene Registry umfasst ihren Auth-Realm, Blob-Redirects (CDN) und die `registry-mirrors` aus `daemon.json`; Registries in `insecure-registries` werden verweigert (IP-12); fehlender Schlüssel = Pull aus (§4.3), nach Änderung `systemctl restart dockpit-helper`; Platzreserve und 10-GiB-Grenze; Reste nach Abbruch (§6.6); containerd-Store nutzt `/var/lib/containerd`, abweichendes containerd-`root` → Pull aus; geprüfter Start und verbleibendes Restrisiko (§10.1); Debian 12 `docker.io` 20.10 nicht unterstützt.
- **Unit:** keine neuen Capabilities, keine neuen `ReadWritePaths`, `RestrictAddressFamilies` unverändert. Der Helper spricht nicht selbst mit Registries; das tut dockerd. `fstatfs` gehört zu `@file-system` ⊂ `@system-service`. `/var/lib/docker` und `/var/lib/containerd` sind unter `ProtectSystem=strict` lesbar. `systemd-analyze security dockpit-helper` bleibt unverändert (4,5); Wert nach Umsetzung festhalten.
- `.deb`-Test: Upgrade mit unveränderter Policy (Schlüssel kommt hinzu) und mit geänderter Policy (`--force-confold`, Pull aus, Edit an), Debian 12 und 13 in VM/Container.

## 13. Sicherheitsabwägung

| Bedrohung | Gegenmaßnahme |
|---|---|
| Kompromittiertes `dockpitd` lädt Images aus beliebigen Quellen (Schadimage, internes Ziel als „Registry“ = SSRF durch dockerd) | Registry-Allowlist im Root-Conffile, keine Ports/IPs/`localhost`, Großbuchstaben-Hosts ohne Punkt abgelehnt, Invariante nach erneutem Parsen (IP-3), `insecure-registries` verweigert (IP-12); Pull allein startet nichts. Restrisiko: Auth-Realm, Blob-Redirects und `registry-mirrors` folgen dockerd (E-4) |
| Parameter-Injektion in die Docker-URL (`?`, `&`, `#`, `%`, `..`) | Nur `url.Values`/`url.PathEscape`, Zeichensatzprüfung unmittelbar davor (IP-4), `Proxy: nil` |
| Erhöhung bleibt durch Polling dauerhaft offen | `peek()` bzw. Prüfung ohne Verlängerung für Status/Stream (IP-1); Poller je Sitzung mit eigenem Bearer (IP-2) |
| Label-Container startet ungeprüft, weil Edit-Modul aus oder Inspect scheitert | Eigener Inspect-Zugang, kein Proxy-Fallback (IP-6) |
| Tag-Verschiebung unter laufender Vorschau, Austausch eines genutzten Images | Pull nur für lokal **fehlende** Referenzen (`image_present`); Create/Edit prüfen Image-ID vor/nach `create` (M-4) |
| „Alle Tags“ durch leeren `tag` | Tag/Digest Pflicht, `tag` nie leer, Test P-N3 |
| Plattenfüllung, Entpack-Bombe, endloser Strom | 10 GiB, Reserve mit Live-`fstatfs` alle 2 s, Verbrauchsgrenze auch ohne Totals (IP-5), Zeile/Strom/Layer-Grenzen, 90 min/120 s, 1 Pull helperweit, 3/min |
| Log-/UI-Injektion über Registry-Fehlertexte | Klassifizierung, Rohtext nur bereinigt und gekürzt im Helper-Log |
| Zugangsdaten im Spiel | Kein `X-Registry-Auth`, keine Credential-Felder; Hinweis: dockerd nutzt **keine** `~/.docker/config.json` (CLI-Datei) |
| Fremder Nutzer liest/bricht fremde Pulls ab | Status/Cancel nur für den Starter, sonst `404` |
| Bind-TOCTOU zwischen Anlegen und späterem Start | §10: Prüfung vor und nach jedem Start/Restart über Dockpit, zwingend für Label-Container |
| Start trotz enger gewordener Policy | §10 Schritt 7 prüft gegen die **aktuelle** Policy; Policy kaputt → `503`, kein Start |
| Ungeprüftes, manipuliertes Image | Keine Signaturprüfung möglich (Engine-API); Digest-Referenzen werden unterstützt und `repoDigest` angezeigt/auditiert (E-5) |

## 14. Testplan

Unit-Tests mit Fake-Engine (Strom als Fixture-Datei), ohne Docker, ohne root, tabellengetrieben. Erwartung jeweils Status, Code, Audit-Ereignis und ob `POST /images/create` aufgerufen wurde.

**Referenz und Policy:**

| # | Eingabe | Erwartung |
|---|---|---|
| P-N1 | `nginx`, `ghcr.io/a/b` (ohne Tag) | `ref_tag_required`, kein Aufruf |
| P-N2 | `registry.example.com/a:1`, `ghcr.io:443/a:1`, `localhost/a:1`, `10.0.0.5/a:1` | `registry_not_allowed` |
| P-N2a | `Foo/app:1`, `NAS/app:1`, `[::1]/a:1` (IP-3, IP-13) | `ref_invalid`, kein Aufruf |
| P-N3 | jede gültige Referenz | Fake prüft: `tag` nie leer, `fromImage` ohne `:`/`@` nach dem letzten `/`, kein `platform`, kein `X-Registry-Auth`, Transport ohne Proxy |
| P-N3a | Eingaben mit `?`, `&`, `#`, `%`, `..`, `%2e%2e`, `/../` an jeder Stelle (IP-4) | abgelehnt; die Fake-Engine protokolliert jede empfangene Roh-URL, keines dieser Zeichen bzw. `..` erreicht sie |
| P-N4 | `sha256:<64>`, `NGINX:1`, `nginx:1 `, `nginx:-x`, 256 Byte | `ref_invalid` bzw. `400`; Audit enthält keine Roh-Eingabe (IP-11) |
| P-N4a | `/info` mit `IndexConfigs["ghcr.io"].Secure=false` (IP-12) | `422 registry_insecure`, kein Aufruf |
| P-N5 | `index.docker.io/redis:7`, `redis:7`, `docker.io/redis:7` | alle → `docker.io/library/redis:7` |
| P-N6 | `nginx:1.27@sha256:<64>` | `fromImage=docker.io/library/nginx`, `tag=sha256:<64>`, `pinnedByDigest:true` |
| P-N7 | Policy ohne `registries`; `[]`; `["localhost"]`, `["1.2.3.4"]`, `["index.docker.io"]`, 17 Einträge, Dublette | `pull_unsupported` (Edit an); `pull_unsupported`; Policy ungültig |
| P-N8 | Referenz lokal vorhanden | `409 image_present`, kein Aufruf |
| P-N9 | zweiter Pull während laufendem; gleicher Nutzer + gleiche Referenz | `409 pull_busy`; `200` mit derselben `jobId` |
| P-N10 | 4. Start in einer Minute | `429` |
| P-N11 | Status/Cancel mit fremdem Benutzer, unbekannter ID | `404` |
| P-N12 | Body mit `platform`, `auth`, `tag` | `400 invalid_input` |
| P-N13 | Erhöhung erteilen, 16 min jede Sekunde Status und Stream (Fake-Uhr), Helper und `dockpitd` (IP-1) | Erhöhung läuft ab: `403` bzw. `event: error elevation_required`; `pull`/`cancel` verlängern weiterhin |
| P-N14 | Zwei Sitzungen verschiedener Benutzer abonnieren dieselbe `jobId` (IP-2) | Nur der Starter erhält Status; jeder Poller sendet den Bearer seiner eigenen Sitzung (Fake-Helper prüft das Token je Abfrage) |

**Job:** Erfolg mit Fixture (overlay2-Format) → `pulled`, Bytes/Layer korrekt, `imageId`; Fixture mit `Already exists`; `errorDetail` je Klasse aus §6.4 → richtiger Code, Rohtext nicht im Status/Audit; HTTP 404/500 vor dem Strom; `sumTotal` überschreitet 10 GiB in der 3. Layer-Zeile → Abbruch, Kontext des Fakes ist abgebrochen; `fstatfs`-Fake fällt unter `R` → `insufficient_space`; Fixture **ohne** `progressDetail.total`, `fstatfs`-Fake sinkt um mehr als 25 GiB → `size_limit_exceeded` (IP-5); Startreserve unterschritten → kein Aufruf; `DockerRootDir` relativ oder mit `..` → `pull_unsupported` (IP-14); Abbruch per Nutzer, während der Fake gleichzeitig einen Fehlertext mit `no space left on device` liefert → Code `cancelled`, nicht `insufficient_space` (IP-10); Shutdown → Audit `image_pull_end` mit `shutdown` (IP-11); Leerlauf 120 s (Fake-Uhr) → `timeout`; Zeile > 64 KiB, Strom > 64 MiB, 257 Layer → `pull_failed`; Nutzer-Abbruch → `cancelled`; nachher Image fehlt → `verify_failed`; falsche Architektur → `platform_unavailable`; Digest nicht in `RepoDigests` → `verify_failed`; Helper-Shutdown bricht ab.

**Geprüfter Start (§10):** Label-Container mit Bind unter `/srv` → Prüfung, `start`, mountinfo-Vergleich, `204`; Bind-Quelle inzwischen Symlink nach `/etc` → `422`, kein `start`; Policy ohne `/home`, Container mit `/home`-Bind → `422`; mountinfo nach Start weicht ab → `stop` mit `t=0` aufgerufen (kein `kill`), `422 bind_identity_mismatch` (IP-8); Container ohne Label → Proxy-Pfad unverändert; `s.Edit == nil` + Label → `503`; **`s.Edit == nil` + Inspect-Timeout → kein Start, kein Proxy-Aufruf (IP-6)**; Docker nicht erreichbar beim Label-Inspect → `503`, kein Proxy; Edit-Job läuft → `409 busy`; läuft schon → `304` ohne Prüfung; `restart` analog, eigener veröffentlichter Port erzeugt kein `port_in_use`, reservierter Port schon (IP-9); Container beendet sich vor der mountinfo-Prüfung → `200 unverified`, Audit Warnstufe (IP-7); eigenes Job-Label erzeugt **keinen** `label_reserved`-Befund.

**Fuzz:** `NormalizePullRef` gegen handgeschriebene Referenz **und** die Invariante aus §4.1 Punkt 9 (Domain des erneut geparsten `canonical` ∈ `registries`, Idempotenz, nur Zeichensatz `[a-z0-9._/:@-]`, kein `..`), Stromparser (`ParsePullLine`), `Policy` mit `registries`.

**Frontend (Vitest, Finn/Kilian):** Normalisierungs-Mapper wie P-N1/P-N2/P-N5; Button nur bei `image_missing` und `enabled`; Fortschritt ohne Prozent bei wachsendem `total`; nach `pulled` erneute Vorschau, kein Apply; Stream-Wiederaufnahme nach Navigation; `elevation_required` → Hinweis und Neuverbindung nach Erhöhung.

**Integration (Debian-12- und -13-VM, nicht auf dem Entwicklerrechner):** Pull `docker.io/library/alpine:3.20` mit overlay2 und mit containerd-Store (Statuswerte und Layer-IDs mitschneiden, Fixtures daraus ableiten); Abbruch per Button und per `systemctl kill -s KILL dockpit-helper` → `docker image ls` und `docker system df` vorher/nachher; kleines Dateisystem für `DockerRootDir` (Loop-Device) zum Test der Reserve; Stromgröße eines Images ≥ 5 GiB messen (IP-15); prüfen, ob der containerd-Store `progressDetail.total` liefert (IP-5); geprüfter Start nach Austausch einer Bind-Quelle durch einen Symlink; Create mit `start=false` + Restart-Policy `always`/`unless-stopped`, dann `systemctl restart docker` (IP-9).

## 15. Eckpunkte des Nutzers (2026-11-28, verbindlich)

Helper-Job `docker.image.pull` nach Job-Muster; nur öffentliche Registries aus `container-policy.json` (Standard docker.io, ghcr.io, lscr.io, quay.io); strikte Normalisierung; Tag oder Digest Pflicht; keine Registry-Anmeldung; Plattform = Host; Limit 10 GiB und freier Platz unter `DockerRootDir`; `dockpitd` pollt, SSE ans Frontend; Abbruch optional; Endpunkte mit Verwaltungszugriff, CSRF, Origin, Audit; „Image laden“ aus `image_missing`; prüfende Op `docker.container.start` für Label-Container.

## 16. Freigabe, Auflagen und Entscheidungen

**Freigabevermerk:** Elena, 2026-11-28: **freigegeben mit Auflagen.** MUSS IP-1 bis IP-6, SOLL IP-7 bis IP-12, KANN IP-13 bis IP-15 sowie „eigener Transport mit `Proxy=nil`“ sind eingearbeitet.

| # | Stufe | Auflage | Eingearbeitet in |
|---|---|---|---|
| IP-1 | MUSS | `use()` verlängert um 15 min; Status/Stream/Config nur über `peek()` bzw. ohne Verlängerung in `dockpitd`; nur `pull`/`cancel` mit `use()`; Test „Erhöhung läuft trotz Polling ab“ | §5, §8, P-N13 |
| IP-2 | MUSS | Poller je (Sitzung, jobId) mit eigenem Bearer, kein geteilter Poller je jobId | §8, P-N14 |
| IP-3 | MUSS | Erste Komponente mit Großbuchstaben ohne `.`/`:` → `ref_invalid`; `canonical` erneut parsen, Domain exakt Policy-Domain; Fuzz auf Invariante | §4.1 Punkte 3 und 9, P-N2a, Fuzz |
| IP-4 | MUSS | URLs nur über `url.Values`/`url.URL` + `PathEscape`, Zeichensatz unmittelbar davor erneut prüfen | §3, §5.1 Schritt 6, P-N3a |
| IP-5 | MUSS | Verbrauchsgrenze `availStart − availNow ≤ 2,5 × 10 GiB`, maßgeblich bis VM-Beleg der Totals | §6.3, Job-Tests, VM |
| IP-6 | MUSS | Label-Erkennung per eigenem Inspect unabhängig vom Edit-Modul, kein Proxy-Fallback | §10.2 Schritte 1–3, Tests §14 |
| IP-7 | SOLL | Vorzeitig beendet → `unverified`, Audit Warnstufe, UI-Hinweis | §10.2 Schritt 10, §11 |
| IP-8 | SOLL | Bei Abweichung `stop` mit `t=0`, kein `kill` | §10.2 Schritt 9 |
| IP-9 | SOLL | `restart`: Eigenport ausnehmen, nur reservierte Ports; VM-Test Restart-Policy beim Daemon-Start | §10.2 Schritt 7 und Absatz „Restart-Policy“, VM |
| IP-10 | SOLL | Eigene Abbruchursache über `context.Cause` vor Textklassifizierung | §6.2, §6.4 |
| IP-11 | SOLL | `image_pull_end` mit `shutdown`; Absturz = Restrisiko; keine Roh-Eingaben im Audit | §7, §11 |
| IP-12 | SOLL | `Secure == false` in `RegistryConfig.IndexConfigs` → verweigern; INSTALL-Hinweis zum Vertrauen | §3, §5.1 Schritt 4a, §12 |
| IP-13 | KANN | `[::1]/a:1` → `ref_invalid` | §4.1 Punkt 3, P-N2a |
| IP-14 | KANN | `DockerRootDir` absolut und bereinigt | §6.3 |
| IP-15 | KANN | 64-MiB-Stromlimit auf der VM messen | §5 Grenzen, VM |
| – | KANN | Eigener Transport mit `Proxy: nil` | §3, §6.2 |

Weitere Entscheidungen zur Prüfung (E-1 bis E-8, von der Freigabe abgedeckt): E-1 kein Vorschau-/Nonce-Schritt, weil additiv · E-2 fehlender Schlüssel = Pull aus, Edit an · E-3 Platz-Faustwerte · E-4 Auth-Realm, Redirects und Mirrors als Restrisiko · E-5 keine Signaturprüfung · E-6 Label-Container bei ausgeschaltetem Edit-Modul nicht starten · E-7 geprüfter Start zwingend, auch `restart` · E-8 Polling verlängert die Erhöhung nicht.

**Vorläufige Teamlead-Entscheidungen (2026-11-28, Nutzer kann ändern):**

| # | Frage | Entscheidung |
|---|---|---|
| F-1 | Fehlender `registries`-Schlüssel | fail closed: Pull aus, kein einkompilierter Standard (§4.3) |
| F-2 | 10-GiB-Grenze | fest im Code. Ein späterer Policy-Schlüssel darf nur **unterhalb** einer harten Obergrenze im Code liegen |
| F-3 | `name:tag@digest` | erlaubt, Digest maßgeblich; Oberfläche weist darauf hin, dass der Tag nicht geprüft wird; Audit enthält Tag und Digest (§4.1 Punkt 7, §9, §11) |
| F-4 | Parallele Pulls | einer helperweit (§6.1) |
| F-5 | containerd-Store mit abweichendem `root` | Pull aus (§6.3) |
| F-6 | Status ohne Verwaltungszugriff | nein; Neuverbindung nach erneuter Erhöhung (§8) |
| F-7 | Update-Check (Re-Pull vorhandener Tags) | eigene Spezifikation **mit** Vorschau und Nonce |

**Restpunkte:** VM-Mitschnitte (Stromformat overlay2 und containerd, Totals im containerd-Store, Stromgröße ≥ 5 GiB), VM-Test Restart-Policy beim Daemon-Start mit anschließender Entscheidung für Create (§10.2), Texte durch Jelena.

## Quellen

- Docker Engine API v1.44, `ImageCreate`, `CreateImageInfo`, `ProgressDetail`, `ErrorDetail`, `SystemInfo.DockerRootDir`: `https://raw.githubusercontent.com/moby/moby/master/api/docs/v1.44.yaml` (abgerufen 2026-11-28).
- Ältere Fassungen über Context7 `/docker/docs` (`_vendor/github.com/moby/moby/api/docs/v1.20.md`, `v1.23.md`): gleiches Stromformat, `tag` leer = alle Tags.
- Domain-Erkennung und `library/`-Präfix: `github.com/distribution/reference`, `normalize.go` (`splitDockerDomain`).
- `fstatfs(2)`, `open(2)` (`O_PATH`), `systemd.exec(5)` (`SystemCallFilter`-Gruppen).
