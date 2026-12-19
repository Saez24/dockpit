# Spezifikation: Container-Update-Check und Update per Klick

Status: **Entwurf, noch nicht von Elena geprüft; Umsetzung erst nach dem Secrets-Ordner.** Verfasst von Lars nach einem Architekturentwurf von Max, Stand 2026-12-18. Umsetzung: Gregor (Go), Kilian (Angular). Offene Nutzerentscheidungen stehen in §14, ungeprüfte Engine-Annahmen sind mit **[A-n]** markiert und in §13 einem VM-Nachweis zugeordnet.

Die Spezifikation löst F-7 aus [image-pull.md](image-pull.md) §16 ein: Der Update-Check bekommt eine eigene Spezifikation **mit** Vorschau und Nonce. Was nicht ausdrücklich abweicht, gilt aus [container-edit.md](container-edit.md) („Edit-Spec“), [image-pull.md](image-pull.md) („Pull-Spec“) und [stack-apply.md](stack-apply.md) („Stack-Spec“): Peer-Prüfung, Bearer-Token, Verwaltungszugriff, `Cache-Control: no-store`, „Bodies nie protokollieren“, generische Fehler an Clients.

Bezug: `docs/ROADMAP.md` („Container-Update-Check“), `linux-standards` §1, §4, §7, §9, `security-standards` §14.

---

## 1. Zweck und Umfang

**Im Umfang (V1):**

- Erkennen, dass es zum **selben Tag** in der Registry einen neuen Digest gibt. Regelmäßig im Helper und auf Knopfdruck.
- Anzeige in Containerliste, Stack-Liste und als Zähler im Dashboard.
- Manuelles Update eines Einzelcontainers und eines Dockpit-Stacks mit Vorschau, Namenseingabe, Journal und Rollback.

**Nicht im Umfang:**

- Neuere Tags (Semver), Plattform-Vergleich, Registry-Anmeldung, automatisches Update, externe Benachrichtigung (Mail, Push), Image-Aufräumen (`prune`, Löschen).
- Update fremder Compose-Projekte und von Swarm-Containern (nur Hinweis).
- Update digest-gepinnter oder lokal gebauter Images.
- Manuelles „Zurück auf die alte Version“ nach einem erfolgreichen Update.

## 2. Grundsätze

1. Nur der Helper spricht mit Docker, und nur dockerd spricht mit der Registry. Keine neuen Abhängigkeiten, keine neuen Verbindungen aus `dockpitd` oder dem Helper.
2. Der Check ist **rein lesend**: kein Pull, kein Tag, kein Container wird verändert.
3. Geladen wird **per Digest** (`repo@sha256:…`) über den bestehenden additiven Pull. Ein Tag wird erst verschoben, nachdem der Nutzer die Vorschau mit Namenseingabe bestätigt hat, und steht dann im Journal.
4. Den Ziel-Digest bestimmt der Helper aus seinem eigenen Prüfergebnis, nie aus einer freien Client-Angabe (CU-6).
5. **Wahrheit aus Docker** und **Absicht zuerst** (Edit-Spec §6.2, B4) gelten auch für das Verschieben eines Tags.
6. **Fail closed:** fehlende Policy, fehlende Docker-API, unklare Antwort → kein Check bzw. kein Update.

## 3. Sicherheitsanforderungen

| ID | Anforderung |
|---|---|
| CU-1 | Registry-Abfragen nur für Domains aus `policy.registries`. Vor jeder Abfrage `NormalizePullRef` inklusive Invariante (Pull-Spec §4.1) und die `IndexConfigs`-Prüfung (IP-12). |
| CU-2 | Docker-URLs nur über `url.URL`, `url.Values` und `url.PathEscape`; `SafeDockerParam` unmittelbar davor (IP-4). Transport mit `Proxy: nil`, keine Redirects, kein `X-Registry-Auth`. |
| CU-3 | Namen lokal gebauter Images verlassen den Host nicht (§5.3 Regel 4). |
| CU-4 | Registry-Antworten sind nicht vertrauenswürdig: Größe ≤ 64 KiB, `Descriptor.Digest` muss `^sha256:[a-f0-9]{64}$` erfüllen, leere oder unlesbare Antwort ist ein Fehler. Kein Rohtext an Clients, Status oder Audit. |
| CU-5 | Grenzen: ein Lauf zur Zeit, seriell, 30 s je Referenz, 1 s Pause, ≤ 256 Referenzen je Lauf, „Jetzt prüfen“ höchstens einmal in 10 Minuten **helperweit**. |
| CU-6 | `preview` nimmt `remoteDigest` nur als Erwartung an. Weicht er vom Prüfergebnis des Helpers ab, folgt `409 conflict`. |
| CU-7 | `apply` verlangt Nonce, Namenseingabe und Verwaltungszugriff (Edit-Spec §6.1). Die Nonce bindet `Kind`, Ziel-Image-ID, Ziel-Digest, Tag und alte Tag-Image-ID. |
| CU-8 | Jedes Verschieben eines Tags steht **vorher** mit alter und neuer Image-ID im Journal. |
| CU-9 | Beim Zurücksetzen wird ein Tag nur verändert, wenn er auf die vom Job gesetzte Image-ID zeigt oder fehlt (§8.3). Eine fremde Änderung wird nie überschrieben. |
| CU-10 | Die Tag-Operation ist keine eigene öffentliche Route. Sie läuft nur innerhalb eines Update-Jobs bzw. seiner Recovery. Ziel ist immer eine normalisierte Referenz mit Tag, Quelle immer eine volle Image-ID. |
| CU-11 | Status lesen und Polling verlängern die Erhöhung nicht (IP-1). |
| CU-12 | Destruktiv im Sinne `linux-standards` §9: Vorschau mit Aufrufliste, Namenseingabe, Rollback, Audit. |

## 4. Docker Engine API und Befunde zum Bestand

### 4.1 Neue Endpunkte (abschließend)

Präfix `/v1.44/` wie Edit-Spec §2.

| Zweck | Methode und Pfad |
|---|---|
| Digest in der Registry | `GET /distribution/{canonical}/json` |
| Tag setzen und zurücksetzen | `POST /images/{imageId}/tag?repo={repo}&tag={tag}` (Body leer, `201`) |

Alle übrigen Aufrufe sind die aus Edit-, Pull- und Stack-Spec.

Belege:

- API-Definition v1.33 (Context7, apis-guru-Spiegel der Engine-API): `/distribution/{name}/json` liefert `Descriptor{Digest, MediaType, Size}` und `Platforms[]`; `401` bedeutet „Anmeldung fehlgeschlagen **oder** Image nicht gefunden“. `/images/{name}/tag` kennt `repo`, `tag`, Antworten `201/400/404/409/500`. Die v1.44-Definition selbst wurde für diesen Entwurf nicht geprüft **[A-1]**.
- Quelltext `moby` v26.1.0, `api/server/router/distribution/distribution_routes.go`: dockerd löst den Tag auf und holt danach **das Manifest** (`Manifests().Get`), bei Schema-2-Einzelmanifesten zusätzlich den Config-Blob. Die Endpunkte kommen aus `LookupPullEndpoints`, `registry-mirrors` sind also beteiligt. Die Zusammenfassung des Quelltexts zeigt auch, dass bei einer leeren Endpunktliste keine Antwort geschrieben wird (daher CU-4).
- Docker-Hub-Doku (`docker/docs`, „pulls“): `HEAD` auf ein Manifest zählt nicht, `GET` zählt wie ein Pull; anonym 100 je 6 h je IPv4-Adresse bzw. IPv6-/64.

**Folge (Korrektur zum Architekturentwurf):** Jede Prüfung einer Docker-Hub-Referenz ist nach dem Quelltext ein Manifest-`GET` und verbraucht damit voraussichtlich Pull-Kontingent **[A-2]**. Die Grenzen aus CU-5 und §6 sind deshalb Teil der Funktion, nicht nur Schutz. `INSTALL.md` nennt den Verbrauch.

### 4.2 Befunde zum bestehenden Code (geprüft am Stand `e36a303`)

| Befund | Stelle | Folge |
|---|---|---|
| Pull per Digest ist **zulässig**: `name@sha256:…` ohne Tag ergibt `DockerTag = digest`; `verify` verlangt den Digest in `RepoDigests` | `dockeredit/pullref.go`, `imagepull/job.go` | Der bestehende Pull-Job wird unverändert benutzt |
| Liegt der Digest schon lokal, antwortet der Pull `409 image_present` | `imagepull/service.go` `prepare` | Für das Update ein Erfolg: direkt zur Vorschau |
| `NormalizePullRef` lehnt Referenzen ohne Tag ab (`ref_tag_required`); Container aus `docker run nginx` haben genau das in `Config.Image` | `pullref.go` | Nur im Check und Update wird `:latest` ergänzt, wenn weder Tag noch Digest da ist (§5.2). Die Pull-Regel bleibt |
| Großbuchstaben im Tag sind `ref_invalid` (IP-4) | `pullref.go` `SafeDockerParam` | Solche Images erhalten `unsupported_ref` und sind in V1 nicht aktualisierbar |
| Edit lehnt einen unveränderten Spec mit `no_changes` ab | `dockeredit/service.go` `checkSpecIn` | Neue Baseline-Art `KindUpdate` |
| Edit, Create und Stack lösen `spec.Image` beim Prüfen **lokal** auf | `service.go`, `stack_images.go` | Die Vorschau braucht einen Override „Referenz → Ziel-Image-ID“, weil der Tag noch nicht verschoben ist |
| Edit löst den Tag auch bei unveränderter Referenz neu auf; wurde der Tag verschoben, ersetzt ein beliebiges Bearbeiten das Image **ohne Hinweis** | `service.go` `checkSpecIn`, `executor.go` | Besteht heute schon (nach `docker pull` auf der Konsole) und wird durch Updates häufiger. S5 ergänzt in Edit-, Stack-Vorschau die Warnung `image_tag_moved` |
| Stack-Apply plant aus dem Entwurf `compose.yaml` | `stack_executor.go`, Stack-Spec §11.2 | Das Stack-Update plant ausschließlich aus `deployed.yaml` (§9) |
| Die Policy wird streng dekodiert (`decodeStrict`) | `dockeredit/policy.go` | Ein älterer Helper verwirft eine Policy mit `updateCheck` **ganz** (Edit aus). Downgrade-Hinweis in `INSTALL.md` |

## 5. Referenzen, Vergleich und Zustände

### 5.1 Grundlage je Container

Die Referenz kommt aus `Config.Image` des **Inspect**, nicht aus der Containerliste: Deren Feld `Image` zeigt nach dem Verschieben eines Tags die Image-ID **[A-3]**. Verglichen wird:

- `C` = Image-ID des Containers (`.Image`),
- `T` = Image-ID, auf die die Referenz jetzt lokal zeigt (fehlt sie: `T = ∅`),
- `RD(C)` = Digests aus `RepoDigests` von `C`, deren Eintrag nach `ParsePullRef` dieselbe `domain/path` hat (`index.docker.io`/kurz und lang gelten als gleich),
- `D` = `Descriptor.Digest` der Registry für `canonical`. Bei Multi-Arch-Images ist das der Index-Digest **[A-4]**.

`RepoDigests` kann je Repository **mehrere** Einträge tragen. Geprüft wird immer „`D` ∈ `RD(C)`“, nie „der erste Eintrag gleich `D`“.

### 5.2 Normalisierung im Check

1. `Config.Image` ist eine Image-ID (`sha256:…`) → `local`.
2. Mit `@sha256:` → `pinned` (bei `tag@digest` mit Hinweis, dass der Tag nicht verfolgt wird). Kein Registry-Aufruf.
3. Ohne Tag → `:latest` ergänzen.
4. `NormalizePullRef`: `registry_not_allowed` → `not_allowed`, `ref_invalid` → `unsupported_ref`.

`canonical` ist der Schlüssel für Dedupe und Cache.

### 5.3 Statusregeln (Reihenfolge verbindlich)

| # | Bedingung | Status |
|---|---|---|
| 1 | Label `com.docker.compose.project` ohne passenden Dockpit-Stack, oder Swarm-Label | `unmanaged_compose` |
| 2 | §5.2 Regel 1, 2, 4 | `local` · `pinned` · `not_allowed` · `unsupported_ref` |
| 3 | Check ausgeschaltet oder Referenz noch nicht geprüft | `unknown` |
| 4 | `RD(C)` leer **und** `T = C` (lokal gebaut oder geladen) | `local`, **kein** Registry-Aufruf (CU-3) |
| 5 | Letzter Versuch gescheitert und kein früheres `D` | `error` mit `code` |
| 6 | `D ∈ RD(C)` | `current`; bei `T ≠ C` Hinweis `tag_moved` |
| 7 | sonst | `update_available`; bei `T ≠ C` Hinweis `tag_moved` |

Regel 6 und 7 werden **beim Lesen** aus `D` (Cache) und dem aktuellen Docker-Stand berechnet. Nach Update, Rollback, `docker pull` oder Recreate stimmt der Status damit sofort, ohne neue Abfrage.

Regel 4 und `tag_moved`: Wurde der Tag auf der Konsole verschoben, kann das alte Image beim containerd-Store seine `RepoDigests` verlieren **[A-5]**. Dann ist `T ≠ C`, Regel 4 greift nicht, und der Container erscheint als `update_available`. Für die Abfrage zählt in diesem Fall `RD(T)`.

### 5.4 Bleibt `RepoDigests` nach Pull per Digest und Retag richtig?

Ja, nach dem Entwurfsmodell, mit VM-Nachweis **[A-6]**: Der Pull per Digest legt die Digest-Referenz `repo@D` an (`verify` in `job.go` setzt das schon voraus). Das spätere Taggen derselben Image-ID im selben Repository entfernt sie nicht. Damit gilt für den neuen Container `D ∈ RD(C)` → `current`.

Fällt [A-6] in einem der beiden Stores, meldet der Check dauerhaft „Update“. Dann darf S5 nicht ausgeliefert werden, bis eine Alternative spezifiziert ist (Merkliste „Image-ID → Digest“ im Helper-Zustand). Test CU-VM-3 ist deshalb Freigabebedingung.

**Index neu veröffentlicht, Plattform-Image unverändert:**

- Klassischer Store (overlay2): `update_available`; der Pull von `repo@D` ergibt dieselbe Image-ID `C` und ergänzt `D` in `RepoDigests`. Die Vorschau antwortet `422 no_update`, der Status ist danach `current`. Kein Container wird ersetzt **[A-7]**.
- containerd-Store: Die Image-ID ist der Ziel-Digest und damit neu. Das Update ersetzt den Container mit inhaltsgleichem Image. Akzeptiert, Hinweis in `INSTALL.md` **[A-7]**.

## 6. Check

### 6.1 Policy

Neuer Schlüssel in `/etc/dockpit/container-policy.json`:

```json
"updateCheck": { "intervalHours": 24 }
```

- `intervalHours`: Ganzzahl 6 bis 168. Andere Werte oder unbekannte Felder → ganze Policy ungültig (bestehendes Verhalten).
- Schlüssel fehlt → Check **aus**, auch „Jetzt prüfen“. Kein einkompilierter Standard (wie F-1).
- `registries` fehlt oder leer → Check aus.

### 6.2 Zeitplan und Ablauf

- Goroutine im Helper, kein Timer-Unit. Erster Lauf 10 Minuten nach Start, danach alle `intervalHours` mit ±1 h Zufall.
- Ein geplanter Lauf überspringt Referenzen, deren letzter Versuch jünger als `intervalHours` minus 1 h ist. So löst ein Helper-Neustart keinen Volllauf aus. „Jetzt prüfen“ überspringt nur Referenzen jünger als 1 h.
- Referenzen: alle Container inklusive gestoppter, ohne Sicherungscontainer aus `backups.json`, dedupliziert nach `canonical`, älteste Prüfung zuerst.
- Die Grenzen aus CU-5 gelten. Referenzen über 256 bleiben `unknown`, im Log mit Anzahl.
- `toomanyrequests`/`rate limit` → diese Registry bis zum nächsten geplanten Lauf auslassen, auch bei „Jetzt prüfen“.
- Fehlerklassen über die bestehende Klassifizierung (Pull-Spec §6.4) plus `401` → `image_not_found` („fehlt“ und „braucht Anmeldung“ sind nicht unterscheidbar). Codes im Cache: `image_not_found`, `registry_rate_limited`, `registry_unreachable`, `registry_insecure`, `timeout`, `check_failed`.
- Ein Fehler löscht ein früher ermitteltes `D` nicht. `checkedAt` des letzten Erfolgs wird mitgeliefert; ein `D` älter als 7 Tage gilt für die Anzeige als `error`, für die Vorschau als veraltet (`409 check_stale`).
- Der Check nimmt **nie** `jobs.run` oder die Pull-Sperre und endet bei SIGTERM sofort.

### 6.3 Cache

`/var/lib/dockpit-helper/update-check.json`, `0600`, atomar geschrieben wie `backups.json`, ≤ 256 KiB, `version: 1`. Einträge: `canonical`, `remoteDigest`, `checkedAt`, `attemptedAt`, `code`. Die Datei ist nur ein Cache: unlesbar oder zu groß → verwerfen, Log, neu aufbauen. Sie blockiert keine Jobs. Nicht mehr benutzte Referenzen werden beim Lauf entfernt. Ist das Zustandsverzeichnis unbrauchbar, ist der Check aus.

### 6.4 Ressourcen und Unit

Keine neuen Capabilities, `ReadWritePaths` oder Adressfamilien; die Registry-Verbindung baut dockerd auf. `RestrictAddressFamilies=AF_UNIX AF_NETLINK` bleibt. `systemd-analyze security dockpit-helper` bleibt voraussichtlich unverändert, der Wert wird nach der Umsetzung festgehalten. Ziel: Helper < 30 MB, < 1 % eines Kerns im Leerlauf.

## 7. Helper-Operationen und API

### 7.1 Helper-Socket

| Operation | Helper-Route | Wirkung | Erhöhung | Audit |
|---|---|---|---|---|
| `docker.update.list` | `GET /v1/docker/updates` | Status je Container und je Stack-Dienst | nein (nur Peer, wie die Containerliste) | – |
| `docker.update.check` | `POST /v1/docker/updates/check` | startet einen Lauf, `202` | ja, `use()` | `update_check_start` |
| `docker.container.update.preview` | `POST /v1/docker/containers/{id}/update/preview` | Plan und Nonce | ja, `use()` | `helper_docker_update_preview` |
| `docker.container.update.apply` | `POST /v1/docker/containers/{id}/update/apply` | Update-Job | ja, `use()` | `…_apply_start`, `…_apply_end` |
| `docker.stack.update.preview` | `POST /v1/docker/stacks/{name}/update/preview` | Plan und Nonce | ja, `use()` | `helper_docker_stack_update_preview` |
| `docker.stack.update.apply` | `POST /v1/docker/stacks/{name}/update/apply` | Update-Job | ja, `use()` | `…_apply_start`, `…_apply_end` |

Jobstatus über die bestehenden Routen `edit-jobs/{jobId}` und `stack-jobs/{jobId}` (`peek()`, nur derselbe Benutzer). `{id}`, `{name}`, `{jobId}` wie in Edit- und Stack-Spec.

**`docker.update.list`:**

```json
{
  "enabled": true, "reason": "",
  "running": false, "lastRunAt": "2026-12-18T03:10:00Z", "nextRunAt": "2026-12-19T03:40:00Z",
  "containers": [
    { "id": "<64 hex>", "name": "jellyfin", "stack": "", "service": "",
      "ref": "docker.io/jellyfin/jellyfin:latest", "status": "update_available",
      "code": "", "hints": [], "remoteDigest": "sha256:<64>", "checkedAt": "…" }
  ]
}
```

`reason` ∈ `""`, `not_configured`, `registries_not_set`, `unavailable`. Kein Registry-Aufruf; Docker-Inspects mit Single-Flight und Cache ≥ 10 s, ≤ 1024 Container.

**`docker.update.check`:** Body leer. `202 {"running": true}`, läuft schon ein Lauf ebenfalls `202`. `429 rate_limited` innerhalb von 10 Minuten, `422 update_check_disabled`.

**`container.update.preview`:** Request (≤ 1 KiB, strikt)

```json
{ "remoteDigest": "sha256:<64>", "waitSeconds": 30, "keepBackup": false }
```

Prüfungen in Reihenfolge: Erhöhung · Container mit allen Prüfungen aus Edit-Spec §3.1/§5 (Policy-Verletzung, Compose, Swarm, Zustand, Sperre) · Status nach §5 ist `update_available`, sonst `422 update_unsupported` bzw. `no_update` · Erwartung nach CU-6, Alter nach §6.2 · Referenz mit Tag existiert lokal (`T ≠ ∅`), sonst `422 image_missing` · `repo@D` lokal vorhanden, sonst `422 image_missing` mit `pullRef` · Plattform (`Os`, `Architecture`) wie `/version`, sonst `422 update_unsupported` · Ziel-ID `N ≠ C`, sonst `422 no_update`.

Dann `checkSpec` mit `KindUpdate`: Der Spec ist der normalisierte Spec des Containers **gegen das alte Image** (`Normalize`), unverändert. Das Image wird per Override als `N` aufgelöst. Damit gelten neue Image-Standardwerte (Env, Cmd, Entrypoint, Labels, Healthcheck, VOLUME); Werte, die der Container abweichend gesetzt hat, bleiben. `Config.Image` behält die bisherige Zeichenkette.

Antwort wie Edit-Spec §3.2, ohne `changes` zum Spec, zusätzlich:

```json
{
  "update": {
    "ref": "docker.io/jellyfin/jellyfin:latest",
    "oldImageId": "sha256:<64>", "tagImageId": "sha256:<64>", "newImageId": "sha256:<64>",
    "remoteDigest": "sha256:<64>",
    "sharedTag": { "containers": ["jellyfin-test"], "stacks": ["media"] }
  },
  "warnings": ["rollback_data_compat", "shared_tag"]
}
```

`impact` enthält `downtime`, `writableLayerBytes`, anonyme Volumes und `backupName`. `calls` beginnt an passender Stelle mit `POST /v1.44/images/<N>/tag?repo=…&tag=…`.

**`apply`:** wie Edit-Spec §3.3 und §6.1. Der Plan wird neu berechnet (Revision, `N`, `T`, Netzwerke, Volumes, Binds, Policy); jede Abweichung `409 conflict`.

### 7.2 `dockpitd`

| Route | Stufe |
|---|---|
| `GET /api/docker/updates` | angemeldet (wie Containerliste) |
| `POST /api/docker/updates/check` | Verwaltungszugriff + CSRF + Origin |
| `POST /api/docker/containers/{id}/update/preview`, `…/apply` | Verwaltungszugriff + CSRF + Origin |
| `POST /api/docker/stacks/{name}/update/preview`, `…/apply` | Verwaltungszugriff + CSRF + Origin |

Antworten werden typisiert projiziert, unbekannte Felder verworfen, Listen und Strings begrenzt.

### 7.3 Fehlercodes

| Code | HTTP | Bedeutung |
|---|---|---|
| `update_check_disabled` | 422 | Policy-Schlüssel fehlt, Registries leer oder Zustand unbrauchbar |
| `update_unsupported` | 422 | Container oder Image nicht aktualisierbar (mit `status`) |
| `no_update` | 422 | Ziel-Image ist das laufende Image |
| `check_stale` | 409 | Prüfergebnis fehlt oder ist zu alt |
| `stack_out_of_sync` | 409 | Stack weicht vom bereitgestellten Stand ab (§9) |

Weiterverwendet: `image_missing`, `conflict`, `busy`, `rate_limited`, `denied`/`elevation_required`, `not_found`, `policy_violation`, `edit_unsupported`, `port_in_use`, `invalid_input`, die Stack-Codes aus Stack-Spec §14. Job-Hinweise neu: `tag_restore_failed`, `tag_moved_externally`.

## 8. Update eines Einzelcontainers

### 8.1 Ablauf aus Sicht des Nutzers

1. „Aktualisieren“ → Pull `repo@D` über den bestehenden Pull-Job (Fortschritt, Abbruch, Limits wie Pull-Spec; zählt zum Kontingent). `409 image_present` gilt als Erfolg.
2. Vorschau (§7.1). `no_update` wird als „Bereits aktuell“ angezeigt.
3. Namenseingabe, `apply`.

Bricht der Nutzer nach Schritt 1 ab, bleibt nur ein ungetaggtes Image liegen; kein Tag und kein Container wurde verändert. `docker image prune` entfernt es; `apply` meldet dann `image_missing` bzw. `conflict`.

### 8.2 Schritte des Jobs

Edit-Spec §6.2 mit **einem** zusätzlichen Schritt. Abweichung vom Architekturentwurf (dort „Schritt 0“): Der Tag wird erst **nach dem Umbenennen und unmittelbar vor `create`** verschoben. So ist das Fenster, in dem der Tag verschoben, aber noch ungenutzt ist, so kurz wie möglich, und ein Fehler beim Stoppen berührt den Tag nie.

| # | Zustand danach | Aufruf |
|---|---|---|
| 1–3 | wie Edit | Restart-Policy aus, Stopp, Umbenennen |
| 3a | `old_renamed`, Intent `retag` | Tag jetzt lesen: muss gleich `T` aus dem Plan sein, sonst Rollback mit `image_changed`. Dann `POST /images/{N}/tag`, danach lesen: Tag = `N`, sonst Rollback. Timeout 10 s |
| 4–8 | wie Edit | Bind-Prüfung, `checkImageRef(Tag, N)` (M-4), `create`, `start`, Laufprüfung, Commit |

Bei einem gestoppten Container wird wie beim Bearbeiten nicht gestartet.

Verschiebt jemand den Tag zwischen 3a und `create`, greifen die bestehenden M-4-Prüfungen (vor und nach `create`) → Rollback mit `image_changed`. Die Engine-API kennt kein atomares „setze den Tag, wenn er noch X ist“; das Restfenster zwischen Lesen und Setzen in 3a ist akzeptiert.

### 8.3 Rollback

Edit-Spec §6.2 (`check_old`, `remove_new`, `rename_old`, `restore_restart`, `start_old`), danach **zuletzt** `restore_tag`. Der alte Container läuft ohnehin über seine Image-ID; das Zurücksetzen des Tags darf seinen Start nicht verzögern oder verhindern.

`restore_tag` nur, wenn das Journal den Intent `retag` erreicht hat:

| Tag zeigt auf | Aktion |
|---|---|
| `T` | nichts |
| `N` | `POST /images/{T}/tag` |
| nichts (fehlt) | `POST /images/{T}/tag` (dockerd kann beim containerd-Store zwischen Löschen und Neuanlegen gestorben sein, §8.5) |
| anderes Image | nichts, Hinweis `tag_moved_externally` |

Zurückgesetzt wird auf `T`, die ID **vor** dem Job, nicht auf `C`. War der Tag schon vorher extern verschoben, bleibt dieser Zustand erhalten.

Existiert `T` nicht mehr (`404`, etwa durch `docker image prune` während des Jobs): Hinweis `tag_restore_failed`, **kein** `rollback_failed`, Journal wird gelöscht. Meldung: „Der alte Container läuft wieder. Der Tag zeigt noch auf das neue Image.“ Die nächste Vorschau oder Bearbeitung zeigt `image_tag_moved`. Andere Docker-Fehler: Wiederholung wie jeder Rollback-Schritt, dann `rollback_failed`.

Endet der Rollback bei `check_old` (alter Container fehlt, der neue bleibt), wird der Tag **nicht** zurückgesetzt.

### 8.4 Geteilte Tags

Das Verschieben eines Tags ändert **keinen** anderen Container: Jeder läuft weiter mit seiner Image-ID. Es hat aber Folgen, die die Vorschau als `shared_tag` mit Namen nennt:

- Andere Container mit derselben Referenz zeigen danach `update_available` mit `tag_moved` (Regel 7). Ihr Update braucht keinen Download.
- Wird einer davon **bearbeitet** oder ein Stack mit dieser Referenz neu bereitgestellt, bekommt er das neue Image (`image_tag_moved` in der Vorschau, §4.2).
- `docker compose up` eines fremden Projekts legt betroffene Container neu an.
- Offene Vorschauen anderer Vorgänge scheitern mit `409 conflict`.

Gleichzeitige Updates gibt es nicht (`jobs.run`). Der Pull läuft unter eigener Sperre und ist additiv.

### 8.5 Journal und Recovery

- Datei `edit-journal/update-<jobId>.json`, **Version 4, `kind="update"`**: die Felder des Edit-Journals plus `tagRef`, `tagOldId` (`T`), `tagNewId` (`N`); neuer Intent `retag`. Strikt validiert, Kreuzkombinationen ungültig. Ein älterer Helper hält die Datei für fremd → `409 busy` (fail closed, `INSTALL.md`). Keine Env-/Label-Werte.
- `tagRef`, `tagOldId`, `tagNewId` stehen ab `prepared` im Journal (fsync vor dem ersten Docker-Schreibaufruf).

| Ausfall | Verhalten |
|---|---|
| Helper stirbt vor Intent `retag` | Recovery: normaler Rollback, Tag unberührt |
| Helper stirbt nach Intent, vor oder nach dem Tag-Aufruf | Recovery liest den Tag und entscheidet nach der Tabelle in §8.3 (Ist-Zustand, nicht Journal) |
| dockerd stirbt mitten im Job | Aufrufe scheitern → Rollback; ist Docker weg, bleibt das Journal offen, Versuch jede Minute, so lange `409 busy` (Edit-Spec §6.3) |
| dockerd stirbt im Tag-Aufruf | containerd-Store: `TagImage` in `moby` v26.1.0 löscht den bestehenden Eintrag und legt ihn neu an, ist also nicht atomar; der Tag kann fehlen → Zeile „fehlt“ in §8.3 **[A-8]** |
| Absturz nach `verified` | Commit abschließen, Tag bleibt auf `N`. Fehlt der neue Container, Rollback inklusive `restore_tag` |
| `rollback_failed` | Journal bleibt, Sperre wie Edit; `INSTALL.md` nennt `docker tag <tagOldId> <tagRef>` |

`keepBackup`: Die Sicherung behält das alte Image am Leben. Ohne `keepBackup` bleibt das alte Image ungetaggt liegen, bis der Admin aufräumt.

## 9. Update eines Dockpit-Stacks

**Grundlage ist der bereitgestellte Stand.** Die Vorschau plant aus `deployed.yaml`, nie aus dem Entwurf. `compose.yaml` und `deployed.yaml` werden nicht verändert. Weicht der Entwurf ab, sagt die Oberfläche, dass das Update ihn nicht bereitstellt.

**Zweistufige Planung:**

1. **Basisplan:** Jede Image-Referenz wird je Dienst als `deployedServices[].imageId` aufgelöst. Alle Dienste müssen `unchanged` oder `start` sein, sonst `409 stack_out_of_sync` („zuerst bereitstellen“). Damit kann ein Update nie nebenbei eine geänderte `.env`, `env_file`, Policy oder Host-Variable ausrollen.
2. **Zielplan:** Je ausgewählter Referenz wird die Auflösung durch `N` ersetzt. Ergebnis je Dienst: `replace` oder `unchanged`. Ein gestoppter Dienst, der `unchanged` bleibt, wird **nicht** gestartet; ein ersetzter gestoppter Dienst bleibt gestoppt.

**Auswahl:** je Referenz, nicht je Dienst. Alle Dienste eines Stacks mit derselben Referenz werden gemeinsam aktualisiert, weil der Tag nur auf ein Image zeigen kann. Request (≤ 4 KiB): `{"updates":[{"ref":"…","remoteDigest":"sha256:…"}], "waitSeconds":30, "keepBackup":false}`, höchstens 16 Einträge, keine Dubletten.

**Job** (Stack-Spec §11 mit Abweichungen):

- Phase `retag` vor `services`: je Referenz Intent ins Journal, lesen, taggen, prüfen (§8.2 3a). Netzwerke und Volumes werden nicht angelegt.

  Hier liegt der Tag-Wechsel bewusst vor allen Diensten: Mehrere Dienste brauchen ihn, und der Plan ist als Ganzes bestätigt.
- `services` wie Stack-Spec §11.3, nur `replace`.
- Commit: keine Datei umbenennen; Verzeichnis-Identität prüfen (ST-39), dann Read-Modify-Write von `stack.json` (`deployedServices[].imageId`/`configHash`, `lastJobId`, `lastOutcome`).
- **Rollback ganz oder gar nicht:** alle Dienste nach Stack-Spec §11.4, danach `restore_tag` je Referenz nach §8.3. Das Budget (ST-34) erhält 30 s je Referenz.
- Journal `stack-<jobId>.json`, **Version 5, `kind="stack_update"`**, zusätzlich `tags[{ref, oldId, newId, intent}]` (≤ 16). Älterer Helper → `busy`.
- Shutdown wie Stack-Spec §11.8.

Ein externer Tag-Wechsel während des Jobs löst bei dem betroffenen Dienst `image_changed` und den Rollback des ganzen Updates aus. Andere Stacks mit derselben Referenz erscheinen in `sharedTag.stacks`; sie werden nicht angefasst.

Antwort der Vorschau wie Stack-Spec §10.2, je Dienst mit `rollback_data_compat`, plus `updates[]` mit `ref`, `tagImageId`, `newImageId`, `remoteDigest`, `sharedTag`. `confirmName` ist der Stack-Name.

## 10. Zustände in der Oberfläche

| Status | Anzeige (Feinschliff Jelena) | Aktion |
|---|---|---|
| `current` | „Aktuell“ | – |
| `update_available` | „Update verfügbar“ | „Aktualisieren“ |
| `pinned` | „Auf Digest festgelegt“ | – |
| `local` | „Lokales Image“ | – |
| `not_allowed` | „Registry nicht freigegeben“ | – |
| `unsupported_ref` | „Image-Name wird nicht unterstützt“ | – |
| `unmanaged_compose` | „Wird außerhalb von Dockpit verwaltet“ | – |
| `unknown` | „Noch nicht geprüft“ | – |
| `error` | Text zum Code | – |

Stack: `update_available`, wenn mindestens ein Dienst das hat. Benachrichtigung nur in der Oberfläche (Liste, Stack-Liste, Dashboard-Zähler). `name` und `ref` nie als HTML. Status nie nur durch Farbe.

## 11. Audit

| Ereignis | Benutzer | Felder |
|---|---|---|
| `update_check_start` | Nutzer | Ergebnis (`started`, `already_running`, `rate_limited`, `denied`) |
| `update_check_run` | `system` | nur Zahlen: geprüft, verfügbar, Fehler, ausgelassen, Dauer. Keine Image-Namen |
| `update_preview` / `apply_start` / `apply_end` / `recover` | Nutzer / `system` | Felder aus Edit-Spec §7 bzw. Stack-Spec §16 plus `ref`, `remoteDigest`, alte, Tag- und neue Image-ID, Dienste, `rollback_data_compat`, Hinweise |

Jedes Setzen und Zurücksetzen eines Tags steht im Audit des Jobs. Keine Env-Werte, Token, Nonces oder Registry-Rohtexte.

## 12. Testplan

Unit-Tests mit Fake-Engine und Fake-Uhr, ohne Docker und ohne root.

| ID | Inhalt | Erwartung |
|---|---|---|
| CU-T-1 | Statusregeln §5.3, tabellengetrieben, inkl. mehrerer `RepoDigests` je Repo und kurzer/langer Hub-Schreibweise | genau ein Status je Fall |
| CU-T-2 | `nginx`, `redis:7`, `a@sha256:…`, `a:1@sha256:…`, `sha256:…`, fremde Registry, Port, Großbuchstaben-Tag | §5.2; kein Registry-Aufruf für gepinnt, lokal, nicht erlaubt |
| CU-T-3 | `RD(C)` leer und `T = C` | `local`, Fake zählt 0 Aufrufe (CU-3) |
| CU-T-4 | Antworten leer, > 64 KiB, falscher Digest, `401`, `429`, Timeout, `insecure` | Code aus §6.2, altes `D` bleibt, Registry-Pause nach `429` |
| CU-T-5 | Zeitplan: Start, Intervall, Neustart mit frischem Cache, 257 Referenzen, Dedupe, „Jetzt prüfen“ zweimal | Grenzen aus CU-5 |
| CU-T-6 | Policy ohne Schlüssel, `intervalHours` 5/169/Text, unbekanntes Feld | aus bzw. Policy ungültig |
| CU-T-7 | Cache kaputt, Zustand unbrauchbar, SIGTERM im Lauf | verworfen bzw. aus; keine Job-Blockade |
| CU-T-8 | Vorschau: alle Codes aus §7.3, `remoteDigest` abweichend (CU-6), falsche Plattform, `repo@D` fehlt | kein Docker-Schreibaufruf |
| CU-T-9 | `KindUpdate`: neue Image-Defaults greifen, eigene Env bleibt, `Config.Image` unverändert, anonyme Volumes erhalten | Create-Body geprüft |
| CU-T-10 | Erfolg mit und ohne `keepBackup`, gestoppter Container | Aufrufreihenfolge §8.2, Tag = `N`, Status `current` |
| CU-T-11 | Fehler in jedem Schritt, inklusive Tag-Aufruf | Rollback; Tag = `T` |
| CU-T-12 | Tag extern verschoben: vor `apply`, vor 3a, zwischen 3a und `create`, während Rollback | `409` bzw. `image_changed`; fremder Stand bleibt (CU-9) |
| CU-T-13 | Absturzpunkte vor und nach jedem Intent und Aufruf, Tag fehlt, `T` gelöscht | Recovery nach §8.5; `tag_restore_failed` ohne hängendes Journal |
| CU-T-14 | Zwei Container mit demselben Tag | `shared_tag` in Vorschau; zweiter `update_available` mit `tag_moved`, Update ohne Pull |
| CU-T-15 | Journal v4/v5 Parser, Kreuzkombinationen, fremde Datei | fail closed |
| CU-T-16 | Stack: `stack_out_of_sync` bei geänderter `.env`; zwei Dienste mit gleichem Tag; Fehler im zweiten Dienst; Absturz in `retag` und `committing`; Entwurf abweichend | ganz oder gar nicht, Tags zurück, YAML byte-gleich |
| CU-T-17 | Erhöhung: `apply` ohne, Polling über 16 min, falscher Name, Nonce eines Edit für Update und umgekehrt | `403`, keine Verlängerung |
| CU-T-18 | `dockpitd`: CSRF, Origin, Projektion, Limits | wie bestehende Routen |

Fuzz: Normalisierung im Check, Parser für Distribution-Antwort, Cache und Journal.

Frontend (Vitest): Statusanzeige, Zähler, Ablauf Pull → Vorschau → Bestätigung, `image_present` und `no_update` als Erfolg, `elevation_required`.

## 13. VM-Nachweise

Wegwerf-VM **Debian 13**, je einmal klassischer Store (overlay2) und containerd-Store. Nicht auf dem Entwicklerrechner. Debian 12 ist nur mit Docker CE ≥ 25 unterstützt und gilt ohne eigenen Nachweis als ungeprüft. Testregistry ist eine öffentliche Registry mit beweglichem Test-Tag, keine `insecure-registries`.

| ID | Nachweis | Annahme |
|---|---|---|
| CU-VM-1 | `/v1.44/distribution/…` mitschneiden: Antwortform, Fehlerformen für fehlend, privat, Limit, nicht erreichbar, mit `registry-mirrors` | A-1 |
| CU-VM-2 | Kontingent-Header vor und nach 10 Prüfungen (Docker Hub) | A-2 |
| CU-VM-3 | **Freigabebedingung:** Pull `repo@D` → Tag → Container ersetzen: `RepoDigests`, Status `current`, auch nach `systemctl restart docker` | A-6 |
| CU-VM-4 | `Descriptor.Digest` eines Multi-Arch-Images gegen `RepoDigests` nach Pull per Tag und per Digest | A-4 |
| CU-VM-5 | Tag per Konsole verschieben: Containerliste, Inspect, `RepoDigests` des alten Images | A-3, A-5 |
| CU-VM-6 | Zwei Index-Digests mit gleichem Plattform-Image | A-7 |
| CU-VM-7 | `systemctl kill -s KILL dockpit-helper` und `docker` in jedem Schritt, insbesondere um den Tag-Aufruf; Stack mit zwei Diensten | A-8 |
| CU-VM-8 | `systemd-analyze security dockpit-helper` vorher/nachher, RSS und CPU nach einem Lauf; `.deb`-Upgrade mit unveränderter und geänderter Policy | – |

Die Mitschnitte werden als Fixtures für die Fake-Engine übernommen.

## 14. Offene Nutzerentscheidungen

Alle **offen**. Die Spezifikation setzt die Empfehlung um.

| # | Frage | Empfehlung |
|---|---|---|
| O-1 | Prüfweg über dockerd oder eigener Registry-Client in `dockpitd` | dockerd (gleiche Vertrauens- und Proxy-Konfiguration wie Pull). Preis: Manifest-`GET` statt `HEAD` (§4.1) |
| O-2 | Check in der ausgelieferten Policy eingeschaltet | ja; ohne Schlüssel aus |
| O-3 | Intervall einstellbar, Untergrenze 6 h | ja, Standard 24 h |
| O-4 | „Jetzt prüfen“ nur mit Verwaltungszugriff | ja |
| O-5 | Tag im Job verschieben (`Config.Image` bleibt `repo:tag`) | ja. Verworfen: Pull von `repo:tag` (Tag verschöbe sich außerhalb von Bestätigung und Journal) |
| O-6 | Externe Benachrichtigung in V1 | nein |
| O-7 | Fremde Compose-Projekte | nur Hinweis |
| O-8 | Altes Image nach Erfolg | liegen lassen |
| O-9 | `keepBackup` beim Update standardmäßig an? | Max ohne Empfehlung. Vorschlag Lars: **aus** wie bei Edit und Stack; bei `rollback_data_compat` in der Oberfläche sichtbar anbieten |

## 15. Schritte

Je Schritt ein eigener PR von `main`, ein Bereich, Review durch Elena.

| Schritt | Bereich | Inhalt |
|---|---|---|
| S0 | Docs | Diese Spezifikation, Elenas Review, Entscheidungen §14 |
| S1 | Backend (Helper) | Policy `updateCheck`, `DistributionInspect`, Check, Cache, `update.list`/`check`, CU-T-1 bis 7. Danach CU-VM-1, 2, 4, 5 |
| S2 | Backend (`dockpitd`) | API-Routen, Projektion, CU-T-18. `API.md` **noch nicht**: der Frontend-Test prüft dessen Fehlercodes gegen `de.json` |
| S3 | Frontend | Anzeige und „Jetzt prüfen“, `de.json`, `API.md` für die Check-Codes |
| S4 | Packaging | Conffile-Schlüssel, `INSTALL.md` (Kontingent, Downgrade, containerd-Verhalten, Recovery), CU-VM-8 |
| S5 | Backend | `KindUpdate`, Tag-Operation, Journal v4, `image_tag_moved`, CU-T-8 bis 15, 17. Danach CU-VM-3, 6, 7 |
| S6 | Frontend | Update-Dialog Einzelcontainer, `de.json`, `API.md` |
| S7 | Backend | Stack-Update, Journal v5, CU-T-16 |
| S8 | Frontend | Stack-Update-Dialog, `de.json`, `API.md` |
| S9 | Abnahme | VM Debian 13 mit beiden Stores, alle CU-VM; Elenas Freigabe |

Kein Release, das S5 oder S7 ohne die zugehörige Oberfläche und CU-VM-3 enthält.

## Quellen

- `moby/moby` v26.1.0: `api/server/router/distribution/distribution_routes.go`, `daemon/containerd/image_tag.go`, `distribution/repository.go` (als Zusammenfassung abgerufen)
- Engine-API-Definition v1.33 (Context7)
- `docker/docs`, `content/manuals/docker-hub/usage/pulls.md` (Context7)
- Code-Stand `e36a303`: `backend/internal/{dockeredit,imagepull,helperapi,api}`
