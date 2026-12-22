# Spezifikation: Container-Update-Check und Update per Klick

Status: **freigegeben (Elena, 2026-12-19, Stand 4a97f07). Umsetzung erst nach dem Secrets-Ordner.** Verfasst von Lars nach einem Architekturentwurf von Max, Stand 2026-12-18. Umsetzung: Gregor (Go), Kilian (Angular). Entschiedene und offene Nutzerentscheidungen stehen in §14, ungeprüfte Engine-Annahmen sind mit **[A-n]** markiert und in §13 einem VM-Nachweis zugeordnet.

Die Spezifikation löst F-7 aus [image-pull.md](image-pull.md) §16 ein: Der Update-Check bekommt eine eigene Spezifikation **mit** Vorschau und Nonce. Was nicht ausdrücklich abweicht, gilt aus [container-edit.md](container-edit.md) („Edit-Spec“), [image-pull.md](image-pull.md) („Pull-Spec“) und [stack-apply.md](stack-apply.md) („Stack-Spec“): Peer-Prüfung, Bearer-Token, Verwaltungszugriff, `Cache-Control: no-store`, „Bodies nie protokollieren“, generische Fehler an Clients.

Bezug: `docs/ROADMAP.md` („Container-Update-Check“), `linux-standards` §1, §4, §7, §9, `security-standards` §14.

**Teilweise ersetzt (2026-12-22):** durch [updates-registry-settings.md](updates-registry-settings.md) („UR“). Betroffene Stellen sind mit „Ersetzt durch UR §…“ markiert, der alte Text bleibt stehen. Er beschreibt den gebauten Stand, bis der jeweilige UR-Schritt umgesetzt ist.

---

## 1. Zweck und Umfang

**Im Umfang (V1):**

- Erkennen, dass es zum **selben Tag** in der Registry einen neuen Digest gibt. Regelmäßig im Helper und auf Knopfdruck.
- Herkunftsnachweis je Referenz, mit Zustimmung durch den Nutzer (§5.5).
- Anzeige in Containerliste, Stack-Liste und als Zähler im Dashboard.
- Manuelles Update eines Einzelcontainers und eines Dockpit-Stacks mit Vorschau, Namenseingabe, Journal und Rollback.

**Nicht im Umfang:**

- Neuere Tags (Semver), Plattform-Vergleich, Registry-Anmeldung, automatisches Update, externe Benachrichtigung (Mail, Push), Image-Aufräumen (`prune`, Löschen). *Nur Registry-Anmeldung: Ersetzt durch UR §2–§4. Neu ist außerdem das Sammel-Update auf Knopfdruck (UR §7); automatisches Update bleibt ausgeschlossen.*
- Update fremder Compose-Projekte und von Swarm-Containern (nur Hinweis).
- Update digest-gepinnter oder lokal gebauter Images.
- Prüfung von Referenzen ohne Herkunftsnachweis (§5.5).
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
| CU-1 | Der Helper fragt nur Referenzen an, deren Domain in `policy.registries` steht. Vor jeder Abfrage `NormalizePullRef` inklusive Invariante (Pull-Spec §4.1), die `IndexConfigs`-Prüfung (IP-12) und die Mirror-Prüfung (CU-13). Die Liste begrenzt die **Referenz**, nicht jede Verbindung: dockerd kontaktiert zusätzlich die `registry-mirrors` (nur Docker Hub), den Token-Server der Registry und gegebenenfalls CDN-Hosts. |
| CU-2 | Docker-URLs nur über `url.URL`, `url.Values` und `url.PathEscape`; `SafeDockerParam` unmittelbar davor (IP-4). Transport mit `Proxy: nil`, keine Redirects, kein `X-Registry-Auth`. *Nur `X-Registry-Auth`: Ersetzt durch UR §3.* |
| CU-3 | Namen lokal gebauter Images verlassen den Host nicht. Abgefragt wird nur mit **positivem Herkunftsnachweis** (§5.5); `RepoDigests` allein ist keiner. Ohne Nachweis: kein Registry-Aufruf (fail closed). *Ersetzt durch UR §1 und §6.4: „Kein Aufruf“ gilt nur noch für §5.3 Regel 4 (`local`); sonst Herkunftshinweis statt Nachweis.* |
| CU-4 | Registry-Antworten sind nicht vertrauenswürdig: Größe ≤ 64 KiB, `Descriptor.Digest` muss `^sha256:[a-f0-9]{64}$` erfüllen, leere oder unlesbare Antwort ist ein Fehler. Kein Rohtext an Clients, Status oder Audit. Auch ein `registry-mirror` bestimmt die Zuordnung Tag → Digest und gehört damit zum Vertrauen (CU-13). |
| CU-5 | Grenzen: ein Lauf zur Zeit, seriell, 30 s je Referenz, 1 s Pause, ≤ 256 Referenzen je Lauf, „Jetzt prüfen“ höchstens einmal in 10 Minuten **helperweit**. |
| CU-6 | `preview` nimmt `remoteDigest` nur als Erwartung an. Weicht er vom Prüfergebnis des Helpers ab, folgt `409 conflict`. |
| CU-7 | `apply` verlangt Nonce, Namenseingabe und Verwaltungszugriff (Edit-Spec §6.1). Die Nonce bindet `Kind` (`update` bzw. `stack_update`), Ziel-Image-ID, Ziel-Digest, Tag und alte Tag-Image-ID. *Nur Namenseingabe: Ersetzt durch UR §6.2 (Bestätigung jeder Warnung); Nonce und Verwaltungszugriff bleiben.* |
| CU-8 | Jedes Verschieben eines Tags steht **vorher** mit alter und neuer Image-ID im Journal. |
| CU-9 | Beim Zurücksetzen wird ein Tag nur verändert, wenn er auf die vom Job gesetzte Image-ID zeigt oder fehlt (§8.3). Eine fremde Änderung wird nie überschrieben. |
| CU-10 | Die Tag-Operation ist keine eigene öffentliche Route. Sie läuft nur innerhalb eines Update-Jobs bzw. seiner Recovery. Ziel ist immer eine normalisierte Referenz mit Tag, Quelle immer eine volle Image-ID. |
| CU-11 | Status lesen und Polling verlängern die Erhöhung nicht (IP-1). |
| CU-12 | Destruktiv im Sinne `linux-standards` §9: Vorschau mit Aufrufliste, Namenseingabe, Rollback, Audit. *Ersetzt durch UR §6.2: Aktualisieren gilt als nicht destruktiv, keine Namenseingabe; Vorschau, Rollback und Audit bleiben.* |
| CU-13 | Steht für Docker Hub in `/info` `RegistryConfig.Mirrors` ein Mirror mit `http://`, mit einem Host, der in `IndexConfigs` `Secure == false` ist, oder mit `localhost` bzw. einer IP-Adresse aus `InsecureRegistryCIDRs`, gibt es für `docker.io` weder Check noch Update (`registry_insecure`). Hostnamen löst der Helper **nicht** auf (Restrisiko §8.6). |
| CU-14 | Ein neues Image darf keine reservierten oder privilegierten Labels unbemerkt einbringen; sicherheitsrelevante Änderungen der Image-Config stehen in der Vorschau (§7.4). |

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
| Im containerd-Store bildet `moby` `RepoDigests` aus jedem Tag und dem Target-Digest, auch für nie gepushte Images | `moby` v26.1.0 `daemon/containerd/image.go`, v28.0.0 `image_inspect.go` (`collectRepoTagsAndDigests`); Standard bei Neuinstallation ab Engine 29 (`docs.docker.com/engine/storage/containerd/`) | Kein Herkunftsnachweis (§5.5) |
| `Intent` ist ein Einzelfeld, das jeder Folgeschritt und der Rollback überschreiben | `dockeredit/executor.go` `step`, `rollback` | Eigenes Feld `tagWriteAttempted` (§8.5) |
| `retrySteps` bricht beim ersten gescheiterten Schritt ab; der Stack-Rollback beim ersten gescheiterten Dienst | `dockeredit/executor.go`, `stack_executor.go` | `restore_tag` läuft trotzdem (§8.3) |
| `stackService` startet jeden ersetzten Dienst, auch einen vorher gestoppten | `dockeredit/stack_executor.go` (`intentStart`) | Eigener Zweig für `stack_update` (§9) |
| `stackServiceImages` schlüsselt die Auflösung über die Referenz im Rohtext | `dockeredit/stack_images.go` | Override über `canonical` (§9) |
| `stackCommitFiles` baut `deployedServices` aus dem Journal neu auf | `dockeredit/stack_executor.go` | Das Update-Journal führt alle Dienste (§9) |
| Die Policy prüft den Spec, nicht die Image-Config; `Normalize` entfernt Labels, die dem Image-Standard gleichen | `dockeredit/normalize.go`, `spec.go` | Prüfung der neuen Image-Config (§7.4) |
| `/info` wird ohne `Mirrors` und `InsecureRegistryCIDRs` dekodiert; `registry-mirrors` wirken nur für Docker Hub | `imagepull/engine.go`; `moby` v26.1.0 `registry/service_v2.go` | CU-13 |
| `handleEditStatus` nutzte `elevated()` → `use()`: Jedes Polling verlängerte die Erhöhung. Behoben mit S4a: `peek()` wie `stack-jobs` und Pull | `helperapi/edit.go`, `stack.go`, `elevation.go` | ✅ S4a (§15) |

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
2. Mit `@sha256:` → `pinned` (bei `tag@digest` mit Hinweis `tag_ignored`: Der Tag wird nicht verfolgt). Kein Registry-Aufruf.
3. Ohne Tag → `:latest` ergänzen.
4. `NormalizePullRef`: `registry_not_allowed` → `not_allowed`, `ref_invalid` → `unsupported_ref`.

`canonical` ist der Schlüssel für Dedupe, Cache, Herkunftsnachweis und den Image-Override (§9). Eine Referenz wird nur abgefragt, wenn mindestens ein Container mit ihr die Regeln 1 bis 5 aus §5.3 passiert: `unmanaged_compose`, Swarm, `local` und `pinned` werden **vor** jeder Abfrage aussortiert.

### 5.3 Statusregeln (Reihenfolge verbindlich)

| # | Bedingung | Status |
|---|---|---|
| 1 | Label `com.docker.compose.project` ohne passenden Dockpit-Stack, oder Swarm-Label. *Nur fremdes Compose: Ersetzt durch UR §5.2 (wird geprüft, `managed: false`)* | `unmanaged_compose` |
| 2 | §5.2 Regel 1, 2, 4 | `local` · `pinned` · `not_allowed` · `unsupported_ref` |
| 3 | Check ausgeschaltet | `unknown` |
| 4 | `RD(C)` leer **und** (`T = C` **oder** `RD(T)` leer; `T = ∅` zählt als leer) | `local`, **kein** Registry-Aufruf (CU-3) |
| 5 | Kein Herkunftsnachweis für `canonical` (§5.5) | `unknown` mit `code` `origin_unconfirmed`, **kein** Registry-Aufruf (CU-3). *Ersetzt durch UR §1 und §6.4: Regel entfällt* |
| 6 | Letzter Versuch gescheitert und kein früheres `D` | `error` mit `code` |
| 7 | Referenz noch nicht geprüft | `unknown` |
| 8 | `D ∈ RD(C)` | `current`; bei `T ≠ C` Hinweis `tag_moved` |
| 9 | sonst | `update_available`; bei `T ≠ C` Hinweis `tag_moved` |

„Noch nicht geprüft“ steht bewusst **nach** den Regeln 4 und 5: Eine nie abgefragte Referenz soll `local` bzw. `origin_unconfirmed` zeigen, nicht dauerhaft „Noch nicht geprüft“.

Regel 8 und 9 werden **beim Lesen** aus `D` (Cache) und dem aktuellen Docker-Stand berechnet. Nach Update, Rollback, `docker pull` oder Recreate stimmt der Status damit sofort, ohne neue Abfrage.

Regel 4 und `tag_moved`: Im klassischen Store hat ein lokal gebautes, danach neu gebautes Image keine `RepoDigests`, weder am alten (`C`) noch am neuen (`T`); Regel 4 greift. Wurde der Tag eines Registry-Images auf der Konsole verschoben, kann das alte Image beim containerd-Store seine `RepoDigests` verlieren **[A-5]**; dann zählt für Regel 4 `RD(T)`.

### 5.4 Bleibt `RepoDigests` nach Pull per Digest und Retag richtig?

Ja, nach dem Entwurfsmodell, mit VM-Nachweis **[A-6]**: Der Pull per Digest legt die Digest-Referenz `repo@D` an (`verify` in `job.go` setzt das schon voraus). Das spätere Taggen derselben Image-ID im selben Repository entfernt sie nicht. Damit gilt für den neuen Container `D ∈ RD(C)` → `current`.

Fällt [A-6] in einem der beiden Stores, meldet der Check dauerhaft „Update“. Dann darf S5 nicht ausgeliefert werden, bis eine Alternative spezifiziert ist (Merkliste „Image-ID → Digest“ im Helper-Zustand). Test CU-VM-3 ist deshalb Freigabebedingung.

**Index neu veröffentlicht, Plattform-Image unverändert:**

- Klassischer Store (overlay2): `update_available`; der Pull von `repo@D` ergibt dieselbe Image-ID `C` und ergänzt `D` in `RepoDigests`. Die Vorschau antwortet `422 no_update`, der Status ist danach `current`. Kein Container wird ersetzt **[A-7]**.
- containerd-Store: Die Image-ID ist der Ziel-Digest und damit neu. Das Update ersetzt den Container mit inhaltsgleichem Image. Akzeptiert, Hinweis in `INSTALL.md` **[A-7]**.

### 5.5 Herkunftsnachweis (O-10: Option C)

*Ersetzt durch UR §1 und §6.4: Dieser Abschnitt, §5.3 Regel 5, die Operation `origins.set` mit Route und der Zustimmungsdialog entfallen.*

`RepoDigests` ist im containerd-Store **kein** Herkunftsnachweis (§4.2, am Quelltext belegt, VM-Nachweis **[A-9]**): Ein nie gepushtes Image trägt dort für jeden Tag einen Eintrag. Ohne weiteren Nachweis ginge der Name eines lokalen Images an die Registry, und ein fremdes gleichnamiges Image würde als Update angeboten (Dependency Confusion). Die Regel gilt für beide Stores; der Helper unterscheidet sie nicht.

Nachweis je `canonical`, geführt in `/var/lib/dockpit-helper/update-origins.json`:

1. **Selbst geladen:** Der Helper trägt jede Referenz ein, die sein eigener Pull-Job erfolgreich geladen hat **und** bei der `PinnedByDigest == false` ist (`source: "pulled"`); gespeichert wird `canonical` ohne Digest. Ein Pull von `name:tag@digest` setzt den Tag nicht und belegt deshalb nichts über `name:tag`. `409 image_present` ist kein Pull (das Image kann lokal gebaut sein) und trägt nichts ein. Pulls vor Einführung der Funktion und Pulls auf der Konsole zählen nicht.
2. **Ausdrückliche Zustimmung** (`source: "consent"`): Der Nutzer erlaubt die Prüfung einer Referenz. Die Oberfläche zeigt vorher den vollen Namen und die Registry und sagt, dass der Name dorthin gesendet wird und dass ein lokal gebautes Image so durch ein fremdes ersetzt werden könnte. Im Dialog ist **nichts vorausgewählt**, und es gibt **kein** „Alle erlauben“: Jede Referenz wird einzeln angehakt.

Datei: `0600`, atomar geschrieben und mit fsync, `version: 1`, ≤ 512 Einträge, ≤ 64 KiB; Felder `canonical`, `source`, `user`, `at`. Beim Laden jeder Wert streng, aber nur **syntaktisch** geprüft: `ParsePullRef(canonical)` gelingt, ergibt wieder `canonical`, mit Tag und ohne Digest; keine Dubletten, keine unbekannten Felder. `policy.registries` wird erst bei der **Nutzung** geprüft (CU-1), damit das Entfernen einer Registry nicht die ganze Liste ungültig macht. Unlesbar oder ungültig → keine Referenz hat einen Nachweis, Log. Voll → kein neuer Eintrag, Log. Sie ist kein Cache: Ein Verlust kostet Zustimmungen, öffnet aber nichts.

Schreiber sind der Pull-Job und `origins.set`. Beide nutzen **eine gemeinsame Sperre** um Lesen, Ändern und Schreiben, damit keiner den Eintrag oder die Rücknahme des anderen überschreibt.

Restrisiko: Der Nachweis gilt für den **Namen**. Baut jemand später lokal unter einem Namen mit Nachweis, wird dieser Name weiter abgefragt. Im klassischen Store greift dann Regel 4, im containerd-Store nicht.

## 6. Check

### 6.1 Policy

Neuer Schlüssel in `/etc/dockpit/container-policy.json`:

```json
"updateCheck": { "intervalHours": 24 }
```

- `intervalHours`: Ganzzahl 6 bis 168. Andere Werte oder unbekannte Felder → ganze Policy ungültig (bestehendes Verhalten).
- Schlüssel fehlt → Check **aus**, auch „Jetzt prüfen“. Kein einkompilierter Standard (wie F-1). *Ersetzt durch UR §5.1: Check an, 24 h.*
- `registries` fehlt oder leer → Check aus. *Nur „fehlt“: Ersetzt durch UR §3.1 (Anmeldungen schalten frei); `[]` bleibt aus.*
- Die ausgelieferte Policy enthält den Schlüssel erst, wenn CU-VM-9 bestanden ist (O-2). *Ersetzt durch UR §1 und §10 (O-2 entfällt).*

### 6.2 Zeitplan und Ablauf

- Goroutine im Helper, kein Timer-Unit. Erster Lauf 10 Minuten nach Start, danach alle `intervalHours` mit ±1 h Zufall.
- Ein geplanter Lauf überspringt Referenzen, deren letzter Versuch jünger als `intervalHours` minus 1 h ist. So löst ein Helper-Neustart keinen Volllauf aus. „Jetzt prüfen“ überspringt nur Referenzen jünger als 1 h.
- Referenzen: alle Container inklusive gestoppter, ohne Sicherungscontainer aus `backups.json`, nur solche nach §5.2 (Regeln 1 bis 5 aus §5.3 passiert), dedupliziert nach `canonical`, älteste Prüfung zuerst.
- Die Grenzen aus CU-5 gelten. Referenzen über 256 bleiben `unknown`, im Log mit Anzahl. Der Cache hält höchstens 256 Einträge: Bei mehr Referenzen verdrängt er die am längsten nicht versuchten, sie stehen dann wieder auf `unknown`.
- `toomanyrequests`/`rate limit` → diese Registry bis zum nächsten geplanten Lauf auslassen, auch bei „Jetzt prüfen“.
- Fehlerklassen über die bestehende Klassifizierung (Pull-Spec §6.4) plus `401` → `image_not_found` („fehlt“ und „braucht Anmeldung“ sind nicht unterscheidbar). Codes im Cache: `image_not_found`, `registry_rate_limited`, `registry_unreachable`, `registry_insecure`, `timeout`, `check_failed`.
- Ein Fehler löscht ein früher ermitteltes `D` nicht, **außer** `image_not_found`: Dann wird `D` verworfen (zurückgezogenes Image). `checkedAt` des letzten Erfolgs wird mitgeliefert; ein `D` älter als 7 Tage gilt für die Anzeige als `error`.
- Die Update-Vorschau verlässt sich nicht auf den Cache: Sie fragt jede betroffene Referenz **frisch** ab (§7.1).
- Der Check nimmt **nie** `jobs.run` oder die Pull-Sperre und endet bei SIGTERM sofort.

### 6.3 Cache

`/var/lib/dockpit-helper/update-check.json`, `0600`, atomar geschrieben wie `backups.json`, ≤ 256 KiB, `version: 1`. Einträge: `canonical`, `remoteDigest`, `checkedAt`, `attemptedAt`, `code`. Beim Laden wird jeder Eintrag streng geprüft: `canonical` = Ergebnis von `NormalizePullRef` mit den aktuellen `registries`, `remoteDigest` leer oder `^sha256:[a-f0-9]{64}$`, Zeiten gültig und nicht in der Zukunft, `code` aus der festen Liste, ≤ 256 Einträge, keine Dubletten, keine unbekannten Felder. Die Datei ist nur ein Cache: unlesbar, zu groß oder ungültig → ganz verwerfen, Log, neu aufbauen. Schreiber sind der Check-Lauf und die Update-Vorschau (frische Abfrage). Beide nutzen **eine gemeinsame Sperre** um Lesen, Ändern und Schreiben je Eintrag; sie wird nie während einer Registry-Abfrage gehalten. Sie blockiert keine Jobs. Nicht mehr benutzte Referenzen werden beim Lauf entfernt. Ist das Zustandsverzeichnis unbrauchbar, ist der Check aus.

### 6.4 Ressourcen und Unit

Keine neuen Capabilities, `ReadWritePaths` oder Adressfamilien; die Registry-Verbindung baut dockerd auf. `RestrictAddressFamilies=AF_UNIX AF_NETLINK` bleibt. `systemd-analyze security dockpit-helper` bleibt voraussichtlich unverändert, der Wert wird nach der Umsetzung festgehalten. Ziel: Helper < 30 MB, < 1 % eines Kerns im Leerlauf.

## 7. Helper-Operationen und API

### 7.1 Helper-Socket

| Operation | Helper-Route | Wirkung | Erhöhung | Audit |
|---|---|---|---|---|
| `docker.update.list` | `GET /v1/docker/updates` | Status je Container und je Stack-Dienst | nein (nur Peer, wie die Containerliste) | – |
| `docker.update.check` | `POST /v1/docker/updates/check` | startet einen Lauf, `202` | ja, `use()` | `update_check_start` |
| `docker.update.origins.set` | `POST /v1/docker/updates/origins` | Zustimmung je Referenz geben oder zurücknehmen (§5.5) | ja, `use()` | `update_origin_set` |
| `docker.container.update.preview` | `POST /v1/docker/containers/{id}/update/preview` | Plan und Nonce | ja, `use()` | `helper_docker_update_preview` |
| `docker.container.update.apply` | `POST /v1/docker/containers/{id}/update/apply` | Update-Job | ja, `use()` | `…_apply_start`, `…_apply_end` |
| `docker.stack.update.preview` | `POST /v1/docker/stacks/{name}/update/preview` | Plan und Nonce | ja, `use()` | `helper_docker_stack_update_preview` |
| `docker.stack.update.apply` | `POST /v1/docker/stacks/{name}/update/apply` | Update-Job | ja, `use()` | `…_apply_start`, `…_apply_end` |

Jobstatus über die bestehenden Routen `edit-jobs/{jobId}` und `stack-jobs/{jobId}` (nur derselbe Benutzer). `stack-jobs` liest die Erhöhung mit `peek()`. `edit-jobs` ebenso (seit S4a, CU-11). `{id}`, `{name}`, `{jobId}` wie in Edit- und Stack-Spec.

**`docker.update.list`:**

```json
{
  "enabled": true, "reason": "",
  "running": false, "lastRunAt": "2026-12-18T03:10:00Z", "nextRunAt": "2026-12-19T03:40:00Z",
  "containers": [
    { "id": "<64 hex>", "name": "jellyfin", "stack": "", "service": "",
      "ref": "docker.io/jellyfin/jellyfin:latest", "status": "update_available",
      "code": "", "origin": "consent", "hints": [], "remoteDigest": "sha256:<64>", "checkedAt": "…" }
  ]
}
```

`origin` ∈ `""`, `pulled`, `consent` (§5.5); damit bietet die Oberfläche das Zurücknehmen an. `reason` ∈ `""`, `not_configured`, `registries_not_set`, `unavailable`. Kein Registry-Aufruf; Docker-Inspects mit Single-Flight und Cache ≥ 10 s, ≤ 1024 Container.

**`docker.update.check`:** Body leer. `202 {"running": true}`, läuft schon ein Lauf ebenfalls `202`. `429 rate_limited` innerhalb von 10 Minuten, `422 update_check_disabled`.

**`docker.update.origins.set`:** Request (≤ 4 KiB, strikt) `{"refs":["docker.io/library/nginx:latest"], "allowed":true}`, 1 bis 32 Einträge, keine Dubletten.

- Vorbedingung: Beim Erlauben muss jede Referenz das `canonical` eines vorhandenen Containers mit `origin_unconfirmed` sein, beim Zurücknehmen ein vorhandener Eintrag. Nie ein freier Name; sonst `422 invalid_input`, nichts wird geschrieben.
- Datei: nur `update-origins.json`. Kein Docker-Schreibaufruf, keine neuen Capabilities oder Pfade.
- Vorschau: Dialog mit den vollen Namen, der Registry und dem Hinweis aus §5.5. Keine Nonce und keine Namenseingabe, weil nichts auf dem Host zerstört wird.
- Rollback: `allowed: false` beendet künftige Abfragen. Ein schon gesendeter Name lässt sich nicht zurückholen.
- Audit `update_origin_set`: Benutzer, Referenzen, `allowed`, Ergebnis.

**`container.update.preview`:** Request (≤ 1 KiB, strikt)

```json
{ "remoteDigest": "sha256:<64>", "waitSeconds": 30, "keepBackup": false }
```

Prüfungen in Reihenfolge: Erhöhung · `previewGate` (1 gleichzeitig je Benutzer, 2 global, 6 je Minute; vor jeder Docker- oder Registry-Abfrage, sonst `429 rate_limited`; gilt auch für die Stack-Update-Vorschau) · Container mit allen Prüfungen aus Edit-Spec §3.1/§5 (Policy-Verletzung, Compose, Swarm, Zustand, Sperre) · Status nach §5 ist `update_available`, sonst `422 update_unsupported` bzw. `no_update` · **frische Abfrage** der Referenz mit CU-1, CU-4, CU-13 und 30 s Grenze; das Ergebnis ersetzt den Cache-Eintrag; schlägt sie fehl (auch Registry-Pause nach `429`), `409 check_stale` mit `code`, bei `image_not_found` wird `D` verworfen · Erwartung nach CU-6 gegen das frische `D` · Referenz mit Tag existiert lokal (`T ≠ ∅`), sonst `422 image_missing` · `repo@D` lokal vorhanden, sonst `422 image_missing` mit `pullRef` · Plattform (`Os`, `Architecture`) wie `/version`, sonst `422 update_unsupported` · Ziel-ID `N ≠ C`, sonst `422 no_update` · Image-Config-Prüfung nach §7.4.

Zeigt der Tag auf ein drittes Image (`T ∉ {C, N}`), trägt die Antwort die Warnung `tag_points_elsewhere`: Jemand hat den Tag außerhalb dieses Vorgangs gesetzt, und das Update nimmt ihm den Namen.

Dann `checkSpec` mit `KindUpdate`: Der Spec ist der normalisierte Spec des Containers **gegen das alte Image** (`Normalize`), unverändert. Das Image wird per Override als `N` aufgelöst. Damit gelten neue Image-Standardwerte (Env, Cmd, Entrypoint, Labels, Healthcheck, VOLUME); Werte, die der Container abweichend gesetzt hat, bleiben. `Config.Image` behält die bisherige Zeichenkette.

Antwort wie Edit-Spec §3.2, ohne `changes` zum Spec, zusätzlich:

```json
{
  "update": {
    "ref": "docker.io/jellyfin/jellyfin:latest",
    "oldImageId": "sha256:<64>", "tagImageId": "sha256:<64>", "newImageId": "sha256:<64>",
    "remoteDigest": "sha256:<64>",
    "sharedTag": { "containers": ["jellyfin-test"], "stacks": ["media"] },
    "imageChanges": {
      "user": { "old": "1000", "new": "" },
      "exposedPorts": { "added": ["9000/tcp"], "removed": [] },
      "labelKeys": { "added": [], "changed": ["org.opencontainers.image.version"], "removed": [] },
      "envNames": { "added": [], "changed": ["PATH"], "removed": [] }
    }
  },
  "warnings": ["rollback_data_compat", "shared_tag", "image_user_root"]
}
```

`impact` enthält `downtime`, `writableLayerBytes`, anonyme Volumes und `backupName`. `calls` beginnt an passender Stelle mit `POST /v1.44/images/<N>/tag?repo=…&tag=…`.

**`apply`:** wie Edit-Spec §3.3 und §6.1. Der Plan wird neu berechnet (Revision, `N`, `T`, Netzwerke, Volumes, Binds, Policy); jede Abweichung `409 conflict`.

### 7.2 `dockpitd`

| Route | Stufe |
|---|---|
| `GET /api/docker/updates` | angemeldet (wie Containerliste) |
| `POST /api/docker/updates/check` | Verwaltungszugriff + CSRF + Origin |
| `POST /api/docker/updates/origins` | Verwaltungszugriff + CSRF + Origin |
| `POST /api/docker/containers/{id}/update/preview`, `…/apply` | Verwaltungszugriff + CSRF + Origin |
| `POST /api/docker/stacks/{name}/update/preview`, `…/apply` | Verwaltungszugriff + CSRF + Origin |

Antworten werden typisiert projiziert, unbekannte Felder verworfen, Listen und Strings begrenzt.

Die Routen entstehen erst im jeweiligen Schritt (§15), in Helper und `dockpitd` zugleich: `list`, `check`, `origins` in S1/S2, Container-`preview`/`apply` in S5, Stack-`preview`/`apply` in S7. Vorher sind sie nicht registriert; ein Feature-Gate gibt es nicht.

### 7.3 Fehlercodes

| Code | HTTP | Bedeutung |
|---|---|---|
| `update_check_disabled` | 422 | Policy-Schlüssel fehlt, Registries leer oder Zustand unbrauchbar |
| `update_unsupported` | 422 | Container oder Image nicht aktualisierbar (mit `status`) |
| `no_update` | 422 | Ziel-Image ist das laufende Image |
| `check_stale` | 409 | Die frische Abfrage der Vorschau ist gescheitert (mit `code`) |
| `stack_out_of_sync` | 409 | Stack weicht vom bereitgestellten Stand ab (§9) |
| `origin_list_full` | 409 | Herkunftsliste voll (§5.5); Zurücknehmen kann helfen, reicht aber nicht immer |
| `origin_list_unavailable` | 503 | Herkunftsliste unlesbar, ungültig oder nicht speicherbar; heißt nicht, dass der Check aus ist |
| `docker_unavailable` | 503 | Docker nicht erreichbar (`list`, `origins.set`) |

Weiterverwendet: `image_missing`, `conflict`, `busy`, `rate_limited`, `denied`/`elevation_required`, `not_found`, `policy_violation`, `edit_unsupported`, `port_in_use`, `invalid_input`, `registry_insecure`, die Stack-Codes aus Stack-Spec §14. Job-Hinweise neu: `tag_restore_failed`, `tag_moved_externally`. Warnungen neu: `tag_points_elsewhere`, `image_user_root`, `image_new_published_ports`.

### 7.4 Prüfung der neuen Image-Config (`update`, `stack_update`)

Die Policy-Prüfung des Specs sieht nicht, was das neue Image selbst mitbringt. Die Vorschau vergleicht deshalb die Config von `C` mit der von `N` und liefert `imageChanges`: `user`, `entrypoint`, `cmd`, `exposedPorts`, `volumes`, `healthcheck`, Label-**Schlüssel**, Env-**Namen** (nie Label- oder Env-Werte; Listen ≤ 64 Einträge, Strings begrenzt).

Bewertet wird, was im neuen Container **wirkt**: Ein Wert, den der Spec selbst setzt, überdeckt das Image.

| Fall | Folge |
|---|---|
| Label mit reserviertem Präfix (`com.docker.`, `io.dockpit.`, darunter `com.docker.compose.*` und `io.dockpit.stack`) neu, geändert oder entfernt, **außer** genau dem Schlüssel `com.docker.compose.version` | `422 policy_violation` (`label_reserved`, Pfad `labels.<key>`) |
| Label mit privilegiertem Präfix (`ofelia.`, `traefik.`, … wie `PrivilegedLabelPrefixes`) neu, geändert oder entfernt, Präfix nicht in `allowLabelPrefixes` | `422 policy_violation` (`label_privileged`) |
| Wirksamer Benutzer wird root. Von `Config.User` zählt nur der Teil vor `:`, alt und neu; root ist leer, `root` oder numerisch 0 (`0:0`, `root:root`, `0:1000`). Vorher nicht root, nachher root | Warnung `image_user_root` |
| `publishAllPorts` und neues `EXPOSE` | Warnung `image_new_published_ports` mit den Ports |
| Übrige Änderungen | Anzeige in `imageChanges`; neue `VOLUME` zusätzlich in `impact` |

`apply` rechnet die Prüfung mit dem Plan neu. Audit: geänderte Feldnamen, Label-Schlüssel, Env-Namen, Warnungen; bei Ablehnung die Codes. Keine Werte.

Ausgenommen ist nur der exakte Schlüssel `com.docker.compose.version` (keine Präfix-Ausnahme): Mit `docker compose build` erzeugte Images tragen ihn, sein Wert folgt der Compose-Version des Bauenden, und Dockpit wertet ihn nicht aus. Er steht weiter in `imageChanges` und im Audit. Andere reservierte Labels führen auch bei harmloser Änderung zur Ablehnung **[A-10]**.

**`com.docker.compose.project` aus dem Image:** Ein Image kann dieses Label selbst setzen. `docker compose build` setzt neben der Version auch `com.docker.compose.project` und `com.docker.compose.service` (`docker/compose` v2.32.0). dockerd übernimmt Image-Labels in den Container, wenn der Aufrufer den Schlüssel nicht selbst setzt (`moby` v28.0.0; für 26.1 und 29 nicht geprüft **[A-10]**). Folgen:

- Ein Einzelcontainer aus einem solchen Image trägt das Label, auch nach `docker run`. Dockpit entscheidet allein nach dem Schlüssel (`stackLabel`): Ohne passenden Dockpit-Stack zeigt er `unmanaged_compose` (§5.3 Regel 1), wird nicht geprüft und nicht aktualisiert, obwohl kein Compose-Projekt ihn verwaltet.
- Bringt erst das neue Image das Label mit, lehnt das Update mit `label_reserved` ab (Tabelle oben). Das gilt ebenso für `com.docker.compose.service`.
- Dockpit kann einen solchen Einzelcontainer auch weder bearbeiten noch entfernen (`compose_managed`). Das gilt auch, wenn er nach `label_reserved` per „Bearbeiten“ mit dem neuen Image neu erzeugt wird: Danach ist er nur noch über die Konsole zu ändern.
- Bei Stack-Diensten setzt Dockpit Projekt und Dienst selbst; diese Werte überdecken das Image.

Nach einer Ablehnung wegen eines reservierten oder privilegierten Labels gibt es aus Dockpit heraus keinen direkten Ausweg: Ein Pull des vorhandenen Tags antwortet `409 image_present`, „Bearbeiten“ ohne Änderung `no_changes`. Wer das Image trotzdem will, muss den Tag auf der Konsole laden (`docker pull`) und den Container bzw. Stack danach neu erzeugen (Bearbeiten mit einer echten Änderung, Stack neu bereitstellen oder Konsole). Diese Wege prüfen die Image-Labels nicht (§8.6).

## 8. Update eines Einzelcontainers

### 8.1 Ablauf aus Sicht des Nutzers

1. „Aktualisieren“ (nur mit Status `update_available`, also mit Herkunftsnachweis) → Pull `repo@D` über den bestehenden Pull-Job (Fortschritt, Abbruch, Limits wie Pull-Spec; zählt zum Kontingent). `409 image_present` gilt als Erfolg.
2. Vorschau (§7.1). `no_update` wird als „Bereits aktuell“ angezeigt.
3. Namenseingabe, `apply`. *Ersetzt durch UR §6.2: ohne Warnung sofort, mit Warnungen „Trotzdem aktualisieren“.*

Bricht der Nutzer nach Schritt 1 ab, bleibt nur ein ungetaggtes Image liegen; kein Tag und kein Container wurde verändert. `docker image prune` entfernt es; `apply` meldet dann `image_missing` bzw. `conflict`.

### 8.2 Schritte des Jobs

Edit-Spec §6.2 mit **einem** zusätzlichen Schritt. Abweichung vom Architekturentwurf (dort „Schritt 0“): Der Tag wird erst **nach dem Umbenennen und unmittelbar vor `create`** verschoben. So ist das Fenster, in dem der Tag verschoben, aber noch ungenutzt ist, so kurz wie möglich, und ein Fehler beim Stoppen berührt den Tag nie.

| # | Zustand danach | Aufruf |
|---|---|---|
| 1–3 | wie Edit | Restart-Policy aus, Stopp, Umbenennen |
| 3a | `old_renamed`, Intent `retag` | Tag jetzt lesen: muss gleich `T` aus dem Plan sein, sonst Rollback mit `image_changed`. **Erst nach bestandener Prüfung** `tagWriteAttempted = true` ins Journal (fsync), dann unmittelbar `POST /images/{N}/tag`, danach lesen: Tag = `N`, sonst Rollback. Timeout 10 s |
| 4–8 | wie Edit | Bind-Prüfung, `checkImageRef(Tag, N)` (M-4), `create`, `start`, Laufprüfung, Commit |

Bei einem gestoppten Container wird wie beim Bearbeiten nicht gestartet.

Verschiebt jemand den Tag zwischen 3a und `create`, greifen die bestehenden M-4-Prüfungen (vor und nach `create`) → Rollback mit `image_changed`. Die Engine-API kennt kein atomares „setze den Tag, wenn er noch X ist“; das Restfenster zwischen Lesen und Setzen in 3a ist akzeptiert.

### 8.3 Rollback

Edit-Spec §6.2 (`check_old`, `remove_new`, `rename_old`, `restore_restart`, `start_old`), danach **zuletzt** `restore_tag`. Der alte Container läuft ohnehin über seine Image-ID; das Zurücksetzen des Tags darf seinen Start nicht verzögern oder verhindern.

`retrySteps` bricht beim ersten gescheiterten Schritt ab. `restore_tag` läuft deshalb außerhalb dieser Kette auch dann, wenn `restore_restart` oder `start_old` gescheitert sind, mit eigenem Zeitlimit; das Ergebnis bleibt `rollback_failed`. Nach einem Fehler in `remove_new` oder `rename_old` läuft es ebenfalls: Der Tag soll unabhängig vom Zustand der Container wieder auf `T` zeigen. Nach einem Fehler in `check_old` läuft es **nicht**.

`restore_tag` nur, wenn das Journal `tagWriteAttempted = true` trägt. Der Intent taugt dafür nicht, weil Folgeschritte und der Rollback ihn überschreiben:

| Tag zeigt auf | Aktion |
|---|---|
| `T` | nichts |
| `N` | `POST /images/{T}/tag` |
| nichts (fehlt) | `POST /images/{T}/tag` (dockerd kann beim containerd-Store zwischen Löschen und Neuanlegen gestorben sein, §8.5) |
| anderes Image | nichts, Hinweis `tag_moved_externally` |

Zurückgesetzt wird auf `T`, die ID **vor** dem Job, nicht auf `C`. Die Zeile „`T` → nichts“ gilt zuerst (`T = N`, wenn ein geteilter Tag schon verschoben war). War der Tag schon vorher extern verschoben, bleibt dieser Zustand erhalten.

Existiert `T` nicht mehr (`404`, etwa durch `docker image prune` während des Jobs): Hinweis `tag_restore_failed`, Audit mit `Severity=warn`, **kein** `rollback_failed`, Journal wird gelöscht (außer ein anderer Schritt ist gescheitert). Meldung: „Der alte Container läuft wieder. Der Tag zeigt noch auf das neue Image.“ Die nächste Vorschau oder Bearbeitung zeigt `image_tag_moved`. Andere Docker-Fehler: Wiederholung wie jeder Rollback-Schritt, dann `rollback_failed`.

Endet der Rollback bei `check_old` (alter Container fehlt, der neue bleibt), wird der Tag **nicht** zurückgesetzt.

### 8.4 Geteilte Tags

Das Verschieben eines Tags ändert **keinen** anderen Container: Jeder läuft weiter mit seiner Image-ID. Es hat aber Folgen, die die Vorschau als `shared_tag` mit Namen nennt:

- Andere Container mit derselben Referenz zeigen danach `update_available` mit `tag_moved` (Regel 9). Ihr Update braucht keinen Download.
- Wird einer davon **bearbeitet** oder ein Stack mit dieser Referenz neu bereitgestellt, bekommt er das neue Image (`image_tag_moved` in der Vorschau, §4.2).
- `docker compose up` eines fremden Projekts legt betroffene Container neu an.
- Offene Vorschauen anderer Vorgänge scheitern mit `409 conflict`.

Gleichzeitige Updates gibt es nicht (`jobs.run`). Der Pull läuft unter eigener Sperre und ist additiv.

### 8.5 Journal und Recovery

- Datei `edit-journal/update-<jobId>.json`, **Version 4, `kind="update"`**: die Felder des Edit-Journals plus `tagRef`, `tagOldId` (`T`), `tagNewId` (`N`), `tagWriteAttempted` (bool); neuer Intent `retag`. Strikt validiert, Kreuzkombinationen ungültig. Ein älterer Helper hält die Datei für fremd → `409 busy` (fail closed, `INSTALL.md`). Keine Env-/Label-Werte.
- `tagRef`, `tagOldId`, `tagNewId` stehen ab `prepared` im Journal (fsync vor dem ersten Docker-Schreibaufruf).
- `tagWriteAttempted` wechselt nur von `false` auf `true` und wird nie zurückgesetzt (§8.2, 3a). Scheitert das Schreiben des Journals, wird der Tag nicht gesetzt.

| Ausfall | Verhalten |
|---|---|
| Helper stirbt, bevor `tagWriteAttempted` geschrieben ist | Recovery: normaler Rollback, Tag unberührt |
| Helper stirbt danach, vor oder nach dem Tag-Aufruf oder in einem späteren Schritt, auch mitten im Rollback | Recovery liest den Tag und entscheidet nach der Tabelle in §8.3 (Ist-Zustand, nicht Intent) |
| dockerd stirbt mitten im Job | Aufrufe scheitern → Rollback; ist Docker weg, bleibt das Journal offen, Versuch jede Minute, so lange `409 busy` (Edit-Spec §6.3) |
| dockerd stirbt im Tag-Aufruf | containerd-Store: `TagImage` in `moby` v26.1.0 löscht den bestehenden Eintrag und legt ihn neu an, ist also nicht atomar; der Tag kann fehlen → Zeile „fehlt“ in §8.3 **[A-8]** |
| Absturz nach `verified` | Commit abschließen, Tag bleibt auf `N`. Fehlt der neue Container, Rollback inklusive `restore_tag` |
| `rollback_failed` | Journal bleibt, Sperre wie Edit. `INSTALL.md` nennt `docker tag <tagOldId> <tagRef>` als **Pflichtschritt** jeder Handreparatur, weil der Tag sonst auf dem neuen Image bleiben kann |
| Neustart des Hosts mitten im Job | Recovery nach dem Start wie oben; Restart-Policy, Name, Tag aus Journal und Ist-Zustand |

`keepBackup`: Die Sicherung behält das alte Image am Leben. Ohne `keepBackup` bleibt das alte Image ungetaggt liegen, bis der Admin aufräumt.

### 8.6 Restrisiken

- Nur Stack (§9): Scheitert `check_old` dauerhaft (alter Container fehlt), bricht die Dienstschleife des Rollbacks ab. Die in der Reihenfolge früheren Dienste werden auch von der Recovery nie zurückgesetzt und laufen auf dem neuen Image weiter; ihre Tags zeigen trotzdem wieder auf `T`, außer die Referenz ist die des Dienstes mit dem fehlenden Container. Der Job bleibt `rollback_failed`.
- Setzt oder löscht jemand den Tag außerhalb des Jobs bewusst so, wie der Job ihn hinterlassen könnte (auf `N`, oder gelöscht), ist das nicht unterscheidbar. Nach `tagWriteAttempted` setzt der Rollback den Tag dann auf `T`.
- Zwischen Lesen und Setzen in 3a gibt es kein atomares Vergleichen-und-Setzen (§8.2).
- Bearbeiten, Anlegen und „Stack neu bereitstellen“ prüfen die Labels eines Images weiterhin nicht (bestehendes Verhalten); §7.4 gilt nur für Updates von Containern und Stacks. Wurde der Tag auf der Konsole neu geladen, ersetzt das Neubereitstellen den Dienst deshalb ohne diese Prüfung durch das neue Image.
- Herkunftsnachweis gilt je Name (§5.5).
- `moby` löst Hostnamen auf und vergleicht sie mit `InsecureRegistryCIDRs` (`registry/config.go`, `isCIDRMatch`, v28.0.0). Ein `https`-Mirror oder eine Registry, deren **Name** in ein solches Netz zeigt (`127.0.0.0/8` und `::1` gehören immer dazu), wird ohne Zertifikatsprüfung angesprochen; CU-13 und IP-12 erkennen das nicht. Akzeptiert statt Auflösung im Helper: Die Helper-Unit erlaubt nur `AF_UNIX AF_NETLINK`, DNS-Abfragen wären eine neue Lockerung und eine neue Netzverbindung (§2), und die Antwort, die der Helper bekäme, müsste nicht die von dockerd sein. Voraussetzung ist zudem Kontrolle über `daemon.json` oder die Namensauflösung des Hosts. `INSTALL.md` weist darauf hin. Ob Engine 29 (containerd-Store, `daemon/hosts.go`) sich gleich verhält, ist ungeprüft (CU-VM-1).

## 9. Update eines Dockpit-Stacks

**Grundlage ist der bereitgestellte Stand.** Die Vorschau plant aus `deployed.yaml`, nie aus dem Entwurf, mit `deployedProfiles` und den daraus folgenden `InactiveServices`; die Revision in Plan, Nonce und Journal ist `deployedRevision`. `apply` prüft `deployedRevision` und den Hash von `deployed.yaml` erneut (`409 conflict` bzw. Revisionsfehler der Stack-Spec). `compose.yaml` und `deployed.yaml` werden nicht verändert. Weicht der Entwurf ab, sagt die Oberfläche, dass das Update ihn nicht bereitstellt.

**Eigene Art `KindStackUpdate` (`stack_update`)** für Nonce, Plan, Journal und Audit: Eine Nonce aus Stack-Apply ist für das Update ungültig und umgekehrt.

**Prüfungen je ausgewählter Referenz** wie §7.1: `previewGate`, Status `update_available` bei mindestens einem Dienst, Herkunftsnachweis, frische Abfrage, CU-6, `T ≠ ∅`, `repo@D` lokal, Plattform, `N ≠ C` bei mindestens einem Dienst; je ersetztem Dienst §7.4. `tag_points_elsewhere` wie §7.1. Die Abfragen laufen seriell, zusammen höchstens 60 s, sonst `409 check_stale`.

**Zweistufige Planung:**

1. **Basisplan:** Jede Image-Referenz wird je Dienst als `deployedServices[].imageId` aufgelöst. Alle Dienste müssen `unchanged` oder `start` sein, und kein Netzwerk oder Volume darf anzulegen sein, sonst `409 stack_out_of_sync` („zuerst bereitstellen“). Damit kann ein Update nie nebenbei eine geänderte `.env`, `env_file`, Policy oder Host-Variable ausrollen. `buildStackPlan` meldet `no_changes`, wenn alles `unchanged` ist. Das ist hier der Normalfall und darf den Basisplan nicht scheitern lassen: Die `no_changes`-Regel gilt für den Basisplan nicht; ersetzt der **Zielplan** keinen Dienst, folgt `422 no_update`.
2. **Zielplan:** Je ausgewählter Referenz wird die Auflösung durch `N` ersetzt. Der Override ist über `canonical` (§5.2) geschlüsselt, nicht über den Rohtext: `nginx`, `nginx:latest` und `docker.io/library/nginx:latest` sind dieselbe Referenz. Sonst bliebe ein Dienst mit anderer Schreibweise still auf dem alten Image. Ergebnis je Dienst: `replace` oder `unchanged`; die Aktion `start` gibt es im Update nicht. Ein gestoppter Dienst, der nicht ersetzt wird, wird **nicht** gestartet. Ein ersetzter gestoppter Dienst wird neu angelegt und **nicht** gestartet: `stackService` überspringt dafür Start und Laufprüfung (heute startet es immer), die Bind-Prüfung bleibt.

**Abhängigkeiten (`service_healthy`):** Heute wartet `stackWaitDeps` auf jedes unveränderte Ziel und scheitert, wenn es nicht läuft. Im Apply kommt das nicht vor (ein gestoppter Dienst ist dort `start`), im Update schon. Für `stack_update` gilt:

- Wird der abhängige Dienst nicht gestartet (er war gestoppt), wird auf keine Abhängigkeit gewartet.
- Ist das Ziel `unchanged` und lief es laut Plan nicht (`oldWasRunning == false`, absichtlich gestoppt), wird nicht gewartet. Der abhängige Dienst wird wie zuvor gestartet, das Ziel bleibt gestoppt, und es gibt keinen Rollback.
- Lief das Ziel laut Plan, bleibt die Wartezeit mit Rollback unverändert.

**Quelle von „lief vorher“ bei unveränderten Diensten** ist `oldWasRunning` im Job-Journal. `apply` füllt das Feld aus dem Plan, den es selbst neu baut (eigener Inspect, `State.Running`; ist der Inspect nicht auswertbar, der Zustand `running` der Containerliste), und schreibt es vor dem ersten Schritt. Für unveränderte Dienste wird es danach nicht geändert. Die Angaben der Vorschau und eine neue Abfrage während des Wartens zählen nicht. Der Laufzustand geht weder in die Revision noch in den Plan-Hash ein: Wird das Ziel zwischen Vorschau und `apply` gestoppt, gilt es als nicht gelaufen, ohne `409 conflict`. Wird es erst nach der Prüfung in `apply` gestoppt, gilt es als gelaufen; die Wartezeit läuft ab und der Stack wird zurückgesetzt.

**Auswahl:** je Referenz, nicht je Dienst. Alle Dienste eines Stacks mit derselben Referenz werden gemeinsam aktualisiert, weil der Tag nur auf ein Image zeigen kann. Request (≤ 4 KiB): `{"updates":[{"ref":"…","remoteDigest":"sha256:…"}], "waitSeconds":30, "keepBackup":false}`, höchstens 16 Einträge, keine Dubletten.

**Job** (Stack-Spec §11 mit Abweichungen):

- Phase `retag` vor `services`: je Referenz Intent ins Journal, lesen (muss `T` sein), `tagWriteAttempted` für **diesen** Tag mit fsync, taggen, prüfen (§8.2 3a). Netzwerke und Volumes werden nicht angelegt.

  Hier liegt der Tag-Wechsel bewusst vor allen Diensten: Mehrere Dienste brauchen ihn, und der Plan ist als Ganzes bestätigt.
- `services` wie Stack-Spec §11.3, nur `replace`.
- Das Journal führt **alle** Dienste des Plans (auch `unchanged`, mit bisheriger `imageId` und `configHash`), `profiles` und `inactiveServices`, weil der Commit `deployedServices` daraus neu aufbaut.
- Commit: keine Datei umbenennen (es gibt kein `applying.yaml`, auch nicht in der Recovery); Verzeichnis-Identität prüfen (ST-39), `deployed.yaml` gegen die Revision prüfen, dann Read-Modify-Write von `stack.json` (`deployedServices[].imageId`/`configHash`, `lastJobId`, `lastOutcome`).
- **Rollback ganz oder gar nicht:** alle Dienste nach Stack-Spec §11.4 (gestartet wird nur, was vorher lief), danach `restore_tag` je Referenz mit `tagWriteAttempted` nach §8.3. `restore_tag` läuft auch, wenn die Dienstschleife an `restore_restart` oder `start_old` abgebrochen ist; nach einem Fehler in `check_old` bleibt der Tag der Referenz dieses Dienstes unangetastet (Restrisiko für die übrigen Dienste: §8.6). Das Budget (ST-34) erhält 30 s je Referenz; `restore_tag` hat ein eigenes Zeitlimit, damit ein verbrauchtes Budget es nicht überspringt.
- Journal `stack-<jobId>.json`, **Version 5, `kind="stack_update"`**, zusätzlich `tags[{ref, oldId, newId, intent, tagWriteAttempted}]` (≤ 16). `tagWriteAttempted` je Tag, nie zurückgesetzt. Älterer Helper → `busy`.
- Shutdown wie Stack-Spec §11.8.

Ein externer Tag-Wechsel während des Jobs löst bei dem betroffenen Dienst `image_changed` und den Rollback des ganzen Updates aus. Andere Stacks mit derselben Referenz erscheinen in `sharedTag.stacks`; sie werden nicht angefasst.

Antwort der Vorschau wie Stack-Spec §10.2, je Dienst mit `rollback_data_compat`, plus `updates[]` mit `ref`, `tagImageId`, `newImageId`, `remoteDigest`, `sharedTag`; je ersetztem Dienst `imageChanges` (§7.4). `confirmName` ist der Stack-Name.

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
| `unknown` + `origin_unconfirmed` | „Herkunft nicht bestätigt“ | „Prüfen erlauben“ (§5.5) |
| `error` | Text zum Code | – |

Stack: `update_available`, wenn mindestens ein Dienst das hat. Benachrichtigung nur in der Oberfläche (Liste, Stack-Liste, Dashboard-Zähler). `name`, `ref` und alle Werte aus `imageChanges` nie als HTML. Status nie nur durch Farbe.

## 11. Audit

| Ereignis | Benutzer | Felder |
|---|---|---|
| `update_check_start` | Nutzer | Ergebnis (`started`, `already_running`, `rate_limited`, `denied`; in `dockpitd` `accepted`, weil der Helper neuen und laufenden Lauf nicht unterscheidbar meldet) |
| `update_origin_set` | Nutzer | `ref`, `allowed`, Ergebnis |
| `update_check_run` | `system` | nur Zahlen: geprüft, verfügbar, Fehler, ausgelassen, Dauer. Keine Image-Namen |
| `update_preview` / `apply_start` / `apply_end` / `recover` | Nutzer / `system` | Felder aus Edit-Spec §7 bzw. Stack-Spec §16 plus `ref`, `remoteDigest`, alte, Tag- und neue Image-ID, Dienste, `rollback_data_compat`, Hinweise |

Ausnahme `recover`: Das Ereignis trägt weder `remoteDigest` noch die alte Container-Image-ID, weil das Journal sie nicht führt (§8.5, beim Stack §9). Der `remoteDigest` steht im `apply_start` desselben Jobs, beim Einzelcontainer auch die alte Container-Image-ID. Beim Stack führt `apply_start` je Dienst die alte Container-ID, aber nicht deren Image-ID.

Jedes Setzen und Zurücksetzen eines Tags steht im Audit des Jobs. `tag_restore_failed` und `tag_moved_externally` tragen `Severity=warn` (bestehendes Feld, Log auf Warn-Stufe). Bei Vorschau und Job zusätzlich die Angaben aus §7.4. Keine Env-Werte, Token, Nonces oder Registry-Rohtexte.

## 12. Testplan

Unit-Tests mit Fake-Engine und Fake-Uhr, ohne Docker und ohne root.

| ID | Inhalt | Erwartung |
|---|---|---|
| CU-T-1 | Statusregeln §5.3, tabellengetrieben, inkl. mehrerer `RepoDigests` je Repo, kurzer/langer Hub-Schreibweise, Regel 7 nach 4/5 | genau ein Status je Fall |
| CU-T-2 | `nginx`, `redis:7`, `a@sha256:…`, `a:1@sha256:…`, `sha256:…`, fremde Registry, Port, Großbuchstaben-Tag | §5.2; kein Registry-Aufruf für gepinnt, lokal, nicht erlaubt |
| CU-T-3 | `RD(C)` leer und `T = C`; `T ≠ C` mit `RD(T)` leer (klassischer Store, neu gebaut); containerd-Form (`RepoDigests` an lokalem Image) ohne Nachweis; `unmanaged_compose`, Swarm | `local`, `origin_unconfirmed` bzw. `unmanaged_compose`, Fake zählt 0 Aufrufe (CU-3) |
| CU-T-4 | Antworten leer, > 64 KiB, falscher Digest, `401`, `429`, Timeout, `insecure` | Code aus §6.2, altes `D` bleibt, Registry-Pause nach `429` |
| CU-T-5 | Zeitplan: Start, Intervall, Neustart mit frischem Cache, 257 Referenzen, Dedupe, „Jetzt prüfen“ zweimal | Grenzen aus CU-5 |
| CU-T-6 | Policy ohne Schlüssel, `intervalHours` 5/169/Text, unbekanntes Feld | aus bzw. Policy ungültig |
| CU-T-7 | Cache kaputt, Zustand unbrauchbar, SIGTERM im Lauf | verworfen bzw. aus; keine Job-Blockade |
| CU-T-8 | Vorschau: alle Codes aus §7.3, `remoteDigest` abweichend (CU-6), falsche Plattform, `repo@D` fehlt | kein Docker-Schreibaufruf |
| CU-T-9 | `KindUpdate`: neue Image-Defaults greifen, eigene Env bleibt, `Config.Image` unverändert, anonyme Volumes erhalten. §7.4: neue/geänderte/entfernte `ofelia.*`, `traefik.*`, `com.docker.compose.*`, `io.dockpit.stack`; nur `com.docker.compose.version` geändert (erlaubt), ähnlicher Schlüssel wie `com.docker.compose.version.x` (abgelehnt); Freigabe über `allowLabelPrefixes`; vom Spec überdecktes Label; USER wird root, auch `0:0`, `root:root`, `0:1000`, und `0:0` → `root` ohne Warnung; neues `EXPOSE` mit `publishAllPorts`; Entrypoint/Cmd/VOLUME/Healthcheck | Create-Body geprüft; `policy_violation` ohne Docker-Schreibaufruf; `imageChanges`, Warnungen und Audit ohne Werte |
| CU-T-10 | Erfolg mit und ohne `keepBackup`, gestoppter Container | Aufrufreihenfolge §8.2, Tag = `N`, Status `current` |
| CU-T-11 | Fehler in jedem Schritt, inklusive Tag-Aufruf | Rollback; Tag = `T` |
| CU-T-12 | Tag extern verschoben: vor `apply`, vor 3a (auch auf genau `N`), zwischen 3a und `create`, während Rollback | `409` bzw. `image_changed`; fremder Stand bleibt (CU-9); bei `N` vor 3a ist `tagWriteAttempted=false` und der Tag bleibt `N` |
| CU-T-13 | Absturzpunkte vor und nach jedem Intent und Aufruf, **Absturz im Rollback nach `create`** (Intent schon `rollback`), Journalschreiben vor dem Tag-POST scheitert, Tag fehlt, `T` gelöscht, Fehler in `restore_restart`/`start_old`/`check_old` | Recovery nach §8.5; Tag = `T` auch nach Absturz im Rollback; kein POST ohne Journal; `restore_tag` nach Fehler, nicht nach `check_old`; `tag_restore_failed` ohne hängendes Journal, `Severity=warn` |
| CU-T-14 | Zwei Container mit demselben Tag | `shared_tag` in Vorschau; zweiter `update_available` mit `tag_moved`, Update ohne Pull |
| CU-T-15 | Journal v4/v5 Parser, Kreuzkombinationen, fremde Datei | fail closed |
| CU-T-16 | Stack: `stack_out_of_sync` bei geänderter `.env`; zwei Dienste mit gleichem Tag; `nginx` und `nginx:latest`; Fehler im zweiten Dienst; Absturz in `retag`, `committing` und im Rollback; Entwurf abweichend; gestoppter ersetzter und gestoppter unveränderter Dienst; Profile und inaktive Dienste; `deployedRevision` zwischen Vorschau und `apply` geändert; Prüfungen aus §9 je Referenz; `service_healthy` auf ein unverändertes, gestopptes Ziel (abhängiger Dienst läuft bzw. ist gestoppt) und auf ein laufendes, nicht gesundes Ziel; Basisplan mit ausschließlich `unchanged`; fehlendes Volume oder Netzwerk; Zielplan ohne Ersetzung; unverändertes `service_healthy`-Ziel zwischen Vorschau und `apply` gestoppt | ganz oder gar nicht, Tags zurück, YAML byte-gleich, gestoppt bleibt gestoppt (auch bei Stopp nach der Vorschau: kein `409`, kein Rollback), `deployedServices` vollständig; kein Rollback wegen gestoppter Abhängigkeit; Basisplan ohne `no_changes`, `422 no_update` bzw. `stack_out_of_sync` |
| CU-T-17 | Erhöhung: `apply` ohne, Polling beider Job-Routen über 16 min, falscher Name; Kreuz-Nonce zwischen Edit, Update, Stack-Apply und Stack-Update in alle Richtungen | `403` bzw. `409`, keine Verlängerung |
| CU-T-18 | `dockpitd`: CSRF, Origin, Projektion, Limits; nicht registrierte apply-Routen vor S5/S7 | wie bestehende Routen; `404` |
| CU-T-19 | Herkunft: Eintrag durch Pull-Job nur bei `PinnedByDigest == false`; `name@digest`, `name:tag@digest`, gescheiterter Pull und `image_present` tragen nichts ein; Zustimmung geben/zurücknehmen, freier oder unbekannter Name, 33 Einträge, Datei kaputt oder voll; Registry aus der Policy entfernt; Pull-Job und `origins.set` gleichzeitig (mit `-race`) | nur mit Nachweis Registry-Aufrufe; sonst fail closed; übrige Einträge bleiben; kein Eintrag geht verloren |
| CU-T-20 | Frische Abfrage in der Vorschau: `D` geändert, zurück auf alt, `image_not_found`, `429`, Timeout; `T ∉ {C,N}`; `previewGate` | `409 conflict` bzw. `check_stale`, `D` verworfen, `tag_points_elsewhere`, `429` |
| CU-T-21 | Mirrors: `https`, `http`, unsicherer Host, `localhost`; andere Domain | CU-13; nur `docker.io` betroffen |
| CU-T-22 | Manipulierter Cache: fremde Domain, falscher Digest, unbekanntes Feld, Zukunftszeit; Cache-Digest, der nicht zur Registry passt | Datei verworfen; Vorschau richtet sich nach der frischen Abfrage |
| CU-T-23 | Image verschwindet während des Jobs (`prune`): `N` vor `create`, `T` vor `restore_tag` | Rollback bzw. `tag_restore_failed` |

Fuzz: Normalisierung im Check, Parser für Distribution-Antwort, Cache, Herkunftsliste und Journal.

Frontend (Vitest): Statusanzeige, Zähler, Ablauf Pull → Vorschau → Bestätigung, `image_present` und `no_update` als Erfolg, `elevation_required`, Zustimmungsdialog mit Name und Registry, ohne Vorauswahl und ohne „Alle erlauben“, Anzeige von `imageChanges` und Warnungen.

## 13. VM-Nachweise

Wegwerf-VM **Debian 13** mit zwei Engine-Ständen: Debian `docker.io` 26.1 (klassischer Store und containerd-Store) und Docker CE 29 (containerd-Store, Standard bei Neuinstallation). Nicht auf dem Entwicklerrechner. Debian 12 ist nur mit Docker CE ≥ 25 unterstützt und gilt ohne eigenen Nachweis als ungeprüft. Testregistry ist eine öffentliche Registry mit beweglichem Test-Tag, keine `insecure-registries`.

| ID | Nachweis | Annahme |
|---|---|---|
| CU-VM-1 | `/v1.44/distribution/…` mitschneiden: Antwortform, Fehlerformen für fehlend, privat, Limit, nicht erreichbar, mit `registry-mirrors` (`https` und `http`), Form von `/info` `Mirrors`; Netzmitschnitt, welche Hosts dockerd kontaktiert. Auch auf Engine 29 (`daemon/hosts.go` ungeprüft), dort zusätzlich `https`-Mirror mit einem Namen, der in `InsecureRegistryCIDRs` zeigt | A-1 |
| CU-VM-2 | Kontingent-Header vor und nach 10 Prüfungen (Docker Hub) | A-2 |
| CU-VM-3 | **Freigabebedingung:** Pull `repo@D` → Tag → Container ersetzen: `RepoDigests`, Status `current`, auch nach `systemctl restart docker` | A-6 |
| CU-VM-4 | `Descriptor.Digest` eines Multi-Arch-Images gegen `RepoDigests` nach Pull per Tag und per Digest | A-4 |
| CU-VM-5 | Tag per Konsole verschieben: Containerliste, Inspect, `RepoDigests` des alten Images | A-3, A-5 |
| CU-VM-6 | Zwei Index-Digests mit gleichem Plattform-Image | A-7 |
| CU-VM-7 | `systemctl kill -s KILL dockpit-helper` und `docker` in jedem Schritt, insbesondere um den Tag-Aufruf und im Rollback; Stack mit zwei Diensten (ab S7); `docker image prune` während des Jobs | A-8 |
| CU-VM-8 | `systemd-analyze security dockpit-helper` vorher/nachher, RSS und CPU nach einem Lauf; `.deb`-Upgrade mit unveränderter und geänderter Policy | – |
| CU-VM-9 | **Bedingung für S1:** lokal gebautes Image, auch neu gebaut bei altem Container, klassischer und containerd-Store: `RepoDigests` festhalten, Lauf und „Jetzt prüfen“ erzeugen **null** Registry-Aufrufe (Mitschnitt am Docker-Socket und im Netz) | A-9 |
| CU-VM-10 | Echter Reboot der VM mitten im Job, Einzelcontainer und (ab S7) Stack | – |
| CU-VM-11 | Image, mit `docker compose build` erzeugt und veröffentlicht: welche `com.docker.compose.*`-Labels es trägt und welche außer `com.docker.compose.version` sich je Build ändern | A-10 |

Die Mitschnitte werden als Fixtures für die Fake-Engine übernommen.

## 14. Nutzerentscheidungen

O-1, O-2 und O-10 sind **entschieden (2026-12-19)**. Alle anderen Punkte sind **offen**; für sie setzt die Spezifikation die Empfehlung um, wählt der Nutzer anders, werden die genannten Abschnitte angepasst.

| # | Frage | Entscheidung bzw. Empfehlung |
|---|---|---|
| O-1 | Prüfweg über dockerd oder eigener Registry-Client in `dockpitd` | **Entschieden (2026-12-19): dockerd** (gleiche Vertrauens- und Proxy-Konfiguration wie Pull), mit Auflage CU-13 und CU-1: Mirrors, Token- und CDN-Hosts werden mitkontaktiert, `INSTALL.md` sagt das. Preis: Manifest-`GET` statt `HEAD` (§4.1) |
| O-2 | Check in der ausgelieferten Policy eingeschaltet | **Entschieden (2026-12-19): vorerst „aus“**, „an“ erst nach bestandenem CU-VM-9; ohne Schlüssel aus. Mit „an“ sagen `INSTALL.md` und Release-Notes, dass ohne Zutun Image-Namen nach außen gehen. *Ersetzt durch UR §1 und §5.1: immer an; der Hinweis in `INSTALL.md` und Release-Notes bleibt (UR §10).* |
| O-3 | Intervall einstellbar, Untergrenze 6 h | ja, Standard 24 h |
| O-4 | „Jetzt prüfen“ nur mit Verwaltungszugriff | ja |
| O-5 | Tag im Job verschieben (`Config.Image` bleibt `repo:tag`) | ja. Verworfen: Pull von `repo:tag` (Tag verschöbe sich außerhalb von Bestätigung und Journal) |
| O-6 | Externe Benachrichtigung in V1 | nein |
| O-7 | Fremde Compose-Projekte | nur Hinweis |
| O-8 | Altes Image nach Erfolg | liegen lassen |
| O-9 | `keepBackup` beim Update standardmäßig an? | **aus** wie bei Edit und Stack; bei `rollback_data_compat` in der Oberfläche sichtbar anbieten. Die Oberfläche sagt klar: Die Sicherung ist der alte Container samt Image, **kein Datenbackup**; Volumes und Binds werden nicht gesichert. *Bestätigt durch UR §6.2 (N-7): Standard bleibt aus.* |
| O-10 | Womit wird die Herkunft einer Referenz nachgewiesen (§5.5)? Optionen unten | **Entschieden (2026-12-19): C**. *Ersetzt durch UR §1 und §6.4.* |

**O-10, Optionen:**

| Option | Inhalt | Folgen |
|---|---|---|
| A | Nur vom Helper selbst geladene Referenzen | Kein neuer Dialog, keine Fehlbedienung. Container, die per Konsole oder Compose entstanden sind (bei einer Bestandsinstallation die meisten), zeigen dauerhaft „Herkunft nicht bestätigt“, bis ihr Image einmal über Dockpit geladen wurde |
| B | Nur ausdrückliche Zustimmung je Referenz | Deckt Bestand ab; auch in Dockpit geladene Images brauchen einen Klick. Neue Operation, Route, Dialog. Wer ein lokales Image bestätigt, gibt den Namen preis |
| C | A und B zusammen | Geringster Aufwand für den Nutzer bei vollem Bestand. Gleicher Bau- und Prüfaufwand wie B plus Eintrag im Pull-Job; Restrisiko der Fehlbestätigung wie B |
| D | Zusätzlich zu C: im klassischen Store genügt `RepoDigests` | Kaum Klicks bei klassischem Store (dort entstehen Einträge nur durch Pull oder Push). Hängt an der Store-Erkennung über `/info`, zwei Verhaltensweisen, Stand nach einem Store-Wechsel anders. Von Elena nicht bewertet |

Gewählt ist C; A, B und D sind nicht umzusetzen.

## 15. Schritte

Je Schritt ein eigener PR von `main`, ein Bereich, Review durch Elena.

| Schritt | Bereich | Inhalt |
|---|---|---|
| S0 | Docs | Diese Spezifikation, Elenas Review, Entscheidungen §14 |
| S1 | Backend (Helper) | Policy `updateCheck`, `DistributionInspect`, Check, Cache, Herkunftsnachweis (§5.5, Eintrag im Pull-Job), CU-13, `update.list`/`check`/`origins.set`, CU-T-1 bis 7, 19, 21, 22. **Fertig erst mit CU-VM-9.** Danach CU-VM-1, 2, 4, 5 |
| S2 | Backend (`dockpitd`) | Routen `updates`, `updates/check`, `updates/origins`, Projektion, CU-T-18. Keine preview-/apply-Routen. `API.md` **noch nicht**: der Frontend-Test prüft dessen Fehlercodes gegen `de.json` |
| S3 | Frontend | Anzeige, „Jetzt prüfen“, Zustimmungsdialog, `de.json`, `API.md` für die Check-Codes |
| S4 | Packaging | Conffile-Schlüssel nach O-2, `INSTALL.md` (Kontingent, Mirrors/Token/CDN, ausgehende Namen, Downgrade, containerd-Verhalten, Recovery inklusive Tag-Befehl, Namen in `InsecureRegistryCIDRs` nach §8.6), CU-VM-8 |
| S4a | Backend (Helper) | Eigener Fix: `handleEditStatus` liest die Erhöhung mit `peek()` (CU-11), vor oder in S5, eigener PR. Vorher prüfen, wie die Oberfläche beim Bearbeiten und Anlegen auf `403` während des Pollings reagiert; eine nötige Anpassung ist ein eigener Frontend-PR |
| S5 | Backend (Helper und `dockpitd`) | `KindUpdate`, Tag-Operation, Journal v4, §7.4, frische Abfrage, `previewGate`, `image_tag_moved`, Container-`preview`/`apply` in beiden Diensten, CU-T-8 bis 15, 17, 18, 20, 23. Danach CU-VM-3, 6, 7, 8, 10, 11 |
| S6 | Frontend | Update-Dialog Einzelcontainer, `de.json`, `API.md` |
| S7 | Backend (Helper und `dockpitd`) | `KindStackUpdate`, Stack-Update, Journal v5, Stack-Routen, CU-T-16, 17. Danach CU-VM-7, 8, 10 mit Stack |
| S8 | Frontend | Stack-Update-Dialog, `de.json`, `API.md` |
| S9 | Abnahme | VM Debian 13 nach §13, alle CU-VM; Elenas Freigabe |

Release-Sperren (*neu gefasst und ergänzt in UR §12*):

- Kein Release mit S1 ohne CU-VM-9 (Nachweis, dass Check und „Jetzt prüfen“ für lokal gebaute Images keine Registry ansprechen). *Ersetzt durch UR §12: CU-VM-9 gilt nur noch für den klassischen Store.*
- Kein Release mit S5 oder S7 ohne CU-VM-3, 6, 7, 8, 10 und Elenas Freigabe.
- Kein Release mit S5 oder S7 ohne die zugehörige Oberfläche.

## Quellen

- `moby/moby` v26.1.0: `api/server/router/distribution/distribution_routes.go`, `daemon/containerd/image_tag.go`, `distribution/repository.go` (als Zusammenfassung abgerufen)
- `moby/moby` v26.1.0: `daemon/containerd/image.go`, `registry/service_v2.go`; v28.0.0: `daemon/containerd/image_inspect.go` (Quelltext gelesen)
- `moby/moby` v28.0.0: `registry/config.go` (`isSecureIndex`, `isCIDRMatch`; Quelltext gelesen)
- `moby/moby` v28.0.0: `daemon/create.go`, `daemon/commit.go` (`merge`, Image-Labels); `docker/compose` v2.32.0: `pkg/compose/build.go` (`getImageBuildLabels`), `pkg/api/labels.go` (als Zusammenfassung abgerufen)
- `docs.docker.com/engine/storage/containerd/` (containerd-Store als Standard ab Engine 29 bei Neuinstallation)
- Engine-API-Definition v1.33 (Context7)
- `docker/docs`, `content/manuals/docker-hub/usage/pulls.md` (Context7)
- Code-Stand `e36a303`: `backend/internal/{dockeredit,imagepull,helperapi,api}`
