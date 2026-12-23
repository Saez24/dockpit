# Spezifikation: Update-Prüfung immer an, Aktualisieren, Registry-Anmeldungen, Einstellungsseite

Status: **Elena: freigegeben mit Auflagen (S-1 bis S-19, eingearbeitet, §15). Restauflagen R-1 bis R-5 eingearbeitet. Nutzerentscheidungen N-1 bis N-13 getroffen (§14). Gebaut: R0 bis R6 und R6c (§13); die Release-Sperren (§12) gelten.** Verfasst von Lars, 2026-12-22. Stand des Codes: `main` `e4d3d1e`.

Baut auf [container-update.md](container-update.md) („CU“), [stack-compose.md](stack-compose.md) („SC“) und [image-pull.md](image-pull.md) („PL“) auf. Was hier nicht abweicht, gilt von dort (Peer-Prüfung, Verwaltungszugriff, CSRF, Origin, `no-store`, Bodies nie protokollieren, generische Fehler). Kennungen: Anforderungen **UR-n**, Unit-Tests **UR-T-n**, VM-Nachweise **UR-V-n**, Nutzerfragen **N-n** (§14), Elenas Befunde **S-n** (§15).

## 0. Vorgaben des Nutzers (entschieden)

| Nr. | Vorgabe |
|---|---|
| U-1 | Update-Prüfung immer an, auch direkt nach der Installation, ohne Freigabe „Prüfen erlauben“; täglich, Intervall in der Oberfläche einstellbar; „Jetzt prüfen“ bleibt. Dass lokal gebaute Image-Namen an die Registry gehen können, wurde genannt und akzeptiert |
| U-2 | Aktualisieren je Container (auch in Stacks) und „Alle aktualisieren“; fremde Compose-Container nur anzeigen. Ersetzt SC F-5 „nur ganzer Stack“ |
| U-3 | Dockpit lädt private Images selbst (Anmeldung in Dockpit) beim Bereitstellen, Prüfen, Aktualisieren und Image-Laden. Hebt das Nicht-Ziel „Registry-Anmeldung“ aus SC §1 und CU §1 auf |
| U-4 | Einstellungsseite: Anmeldungen anlegen, Token ersetzen, entfernen; Intervall; wenige weitere Einstellungen |

## 1. Was sich an bestehenden Regeln ändert

| Regel | Neu |
|---|---|
| CU §6.1: Schlüssel `updateCheck` fehlt → Check aus | Check an, 24 h (§5.1) |
| CU O-2: ausgeliefert „aus“, „an“ erst nach CU-VM-9 | **entfällt** (U-1); Ersatz §12 |
| CU §5.3 Regel 5, §5.5, O-10 = C: Nachweis nötig, `origins.set`, Zustimmungsdialog | Regel 5, Operation, Route und Dialog **entfallen**. An ihre Stelle tritt der Herkunftshinweis §6.4 |
| CU-3: ohne positiven Nachweis kein Registry-Aufruf | gilt nur noch für Regel 4 (`local`: keine `RepoDigests`) |
| CU-2, PL §3: nie `X-Registry-Auth` | genau nach §3 |
| CU-7, CU-12: Namenseingabe beim Update | entfällt für Update (Einzelcontainer und alte Dockpit-Stacks); Nonce, Verwaltungszugriff und Bestätigung jeder Warnung bleiben (§6.2). Entspricht `security.md`: Aktualisieren ist nicht destruktiv. Weil die beschreibbare Container-Schicht verloren geht, gilt `writable_layer` |
| CU O-9: `keepBackup` aus | **bleibt** (N-7): Das Ein-Klick-Update legt keine Sicherung an |
| CU §1: kein Sammel-Update | „Alle aktualisieren“ (§7). Weiterhin **kein** automatisches Update |
| SC F-5: „Aktualisieren“ nur ganzer Stack | zusätzlich Auswahl je Dienst (§6.3) |
| SC §5.2/§5.3: `DOCKER_CONFIG` leer | `config`-Unit bleibt leer; `up`-Unit erhält bei Treffern eine kurzlebige `config.json` (§4) |

`container-update.md` (CU-3, CU-7, CU-12, O-2, O-9, O-10, §15 Sperren) wird im selben Docs-PR als ersetzt bzw. bestätigt markiert (S-14, Schritt R0b, Lukas). Diese Datei ändert dort nichts.

**Widerspruch, offen benannt:** CU O-2 und die Sperre „kein Release mit S1 ohne CU-VM-9“ verlangen, dass für lokal gebaute Images keine Registry angesprochen wird. Im containerd-Store (Standard bei neuem Docker CE 29) trägt auch ein lokal gebautes Image `RepoDigests` (CU §4.2); ohne Zustimmung ist das dort nicht erfüllbar. Die Sperre ist neu gefasst (§12): „null Aufrufe“ gilt nur noch für den klassischen Store; im containerd-Store ist der Namensabfluss das von U-1 akzeptierte Verhalten.

**Zweite Folge:** Im containerd-Store kann ein fremdes gleichnamiges Image in der Registry als „Update“ erscheinen und das lokal gebaute ersetzen (Dependency Confusion). Gegenmaßnahme §6.4 (N-3: nicht vorausgewählt).

## 2. Registry-Anmeldungen: Ablage und Schutz

### 2.1 Datei

`/var/lib/dockpit-helper/registry-auth.json`, `root:root 0600` im Ordner `0700`, atomar mit fsync über das bestehende `dockeredit.StateFiles`. `version: 1`, ≤ 16 Einträge, ≤ 64 KiB, streng dekodiert, **eine Anmeldung je Registry**:

```json
{"version":1,"entries":[{"registry":"ghcr.io","username":"…","token":"…","updatedBy":"…","updatedAt":"…"}]}
```

| Feld | Prüfung |
|---|---|
| `registry` | genau `validRegistry` (`dockeredit/policy.go`): DNS-Name mit Punkt, klein, **kein Port**, kein IP-Literal, nicht `index.docker.io`; zusätzlich `registry-1.docker.io` abgelehnt. Docker Hub heißt `docker.io` (S-2, N-8) |
| `username` | 1–255 Byte, ohne Steuerzeichen, Leerraum und `:`; nicht gleich dem Token und nicht mit Präfix `ghp_`, `github_pat_`, `glpat-`, `dckr_pat_`, `gho_`, `ghu_`, `ghs_`, `ghr_`, `dckr_oat_` (S-15: Token im falschen Feld; E-R1-7) |
| `token` | 8–2048 Byte, nur `0x21`–`0x7E` (S-1, UR-9) |

Registries mit Port gibt es nicht: `ParsePullRef` lehnt jede solche Referenz mit `registry_not_allowed` ab, und dabei bleibt es (ein Gitea auf `:3000` ist damit nicht nutzbar).

Unlesbar oder ungültig → keine Anmeldung wird benutzt (`credentials_unavailable`); öffentliche Images laufen anonym weiter. Die Datei wird dann nicht überschrieben. Der Parse-Fehler wird **ohne** Inhalt, Feldnamen oder Position protokolliert (S-1).

**Keine Verschlüsselung auf der Platte:** Der Schlüssel läge daneben, der Helper läuft ohne Eingabe. Schutz sind die Dateirechte. Das steht in der Oberfläche und in `INSTALL.md`.

### 2.2 Anforderungen

| ID | Anforderung |
|---|---|
| UR-1 | Nur der Helper liest die Datei. Kein Endpunkt gibt einen Token zurück, auch nicht teilweise. Ersetzen heißt neu eingeben |
| UR-2 | Token nie in Log, Journal, Audit, Fehlertext, Jobstatus, argv, Unit-Property oder Prozessumgebung. Der Typ im Code gibt bei Formatierung und Logging nur `***` aus |
| UR-3 | Der Token läuft einmal Browser → `dockpitd` → Helper (TLS bzw. Loopback, Unix-Socket) im Body; `dockpitd` speichert ihn nicht |
| UR-4 | Eine Anmeldung wird nur bei exakt gleicher Domain der normalisierten Referenz mitgegeben. Kein Suffix- oder Teilvergleich |
| UR-5 | Für `docker.io` wird **keine** Anmeldung mitgegeben, wenn `/info` `RegistryConfig.Mirrors` nicht leer ist (§2.3). Die Oberfläche zeigt dazu `registry_auth_mirror` |
| UR-6 | Beim **Speichern**: Domain mit `Secure == false` in `IndexConfigs` oder mit einer Adresse in `InsecureRegistryCIDRs` (§2.3) → `registry_insecure`, nichts gespeichert. Beim **Senden** wird nur `IndexConfigs` geprüft (`registry_insecure`, nichts gesendet); Adressen werden dann nicht mehr verglichen (R-2) |
| UR-7 | Als Quelle gesperrt: bei **Bearbeiten, Anlegen und alten Stacks** ist `/run` und `/var/lib/dockpit-helper` bereits hart gesperrt (`dockeredit/bind.go`), Test UR-T-6. Bei **Compose** sperrt SC-12 `/var/lib/dockpit-helper`, `/run/dockpit-compose` und neu **ganz** `/run/credentials` (S-7). **Nicht geschützt:** Compose-Binds von `/`, `/var`, `/var/lib` oder `/run` bleiben Warnungen (SC C-2) und schließen die Token ein. VM-Messung UR-V-10 |
| UR-11 | **Antworten spiegeln (S-1):** Eine Registry kann Token im Fehlertext zurückgeben. Bei jedem Aufruf **mit** Anmeldung werden nur Statuscode und Fehlerklasse protokolliert, nie `message`: `imagepull/job.go` (`logRemote`, auch Fehler im Pull-Strom), `updatecheck/run.go` (`detail` der Abfrage), `/distribution`, `/auth`. Der Text wird nur zur Klassifizierung gelesen |

Die Anmeldung gilt für **alle** Admins mit Verwaltungszugriff (laden ja, Token über Dockpit lesen nein; praktisch sind sie ohnehin root). Die Oberfläche sagt das.

### 2.3 Falsche Registry, Redirects, Token-Realm

| Weg | Befund | Folge |
|---|---|---|
| Helper → dockerd | Header `X-Registry-Auth`: base64url von `{"username","password","serveraddress"}`; Anmeldung ist Sache des Clients (Engine-API v28.0.0 `swagger.yaml`). `/distribution` liest den Header (`distribution_routes.go`, v26.1.0) | Unix-Socket, keine Redirects. `serveraddress` = Domain, für Hub `https://index.docker.io/v1/` |
| Mirrors, klassischer Store | dockerd übergibt dieselbe `AuthConfig` an **jeden** Endpunkt, auch an Mirrors (`distribution/pull.go`, `registry/auth.go`, v28.0.0) | UR-5 |
| Mirrors, containerd-Store | Anmeldung nur, wenn der Host zu `serveraddress` passt (`daemon/containerd/resolver.go`, v28.0.0) | durch UR-5 einheitlich |
| `POST /auth` | schließt Mirrors aus (`registry/service.go`, v28.0.0) | Anmeldetest ohne Mirror |
| Token-Realm | Die Registry nennt den Realm, dockerd schickt Benutzer und Token dorthin, ohne den Host zu prüfen (`distribution` v2.8.3, `auth/session.go`) | **zu testen** auch mit `http://`-Realm (UR-V-3) |
| Blob-Redirect, CDN | Der Authorizer setzt Anmeldedaten nur für `/v2/`-Pfade von Hosts mit Challenge | **zu testen** UR-V-3 |

**Verbindungen (S-13):** Dockpit bestimmt nur die Domain. Welche Hosts dockerd dann kontaktiert (Realm, Blob-Redirects, CDN), legt die Registry fest; mit einer Anmeldung vertraut der Admin ihr vollständig, wie bei `docker login`. Der Helper öffnet selbst keine Verbindung.

**Namensprüfung beim Speichern (S-13):** `dockpitd` löst den Namen auf (A und AAAA) und gibt die Adressen mit; nicht auflösbar → `registry_unreachable`, nichts gespeichert. **Der Helper prüft `addresses[]` selbst (R-1):** nicht leer, höchstens 16, jede mit `netip.ParseAddr`, sonst `invalid_input`; IPv4-in-IPv6 wird vor dem Vergleich mit `InsecureRegistryCIDRs` entpackt (`Unmap`), Treffer → `registry_insecure`. In jedem Fehlerfall wird nichts gespeichert. Im Helper selbst geht das nicht, seine Unit erlaubt nur `AF_UNIX AF_NETLINK` (CU §8.6). Das ist eine Prüfung gegen Fehlkonfiguration, keine Grenze gegen ein übernommenes `dockpitd`. **Restrisiko:** Ein späterer DNS-Wechsel oder eine andere Auflösung in dockerd wird nicht erkannt. Liefert der Name mehr als 16 Adressen, stellt `dockpitd` Loopback-, private und link-lokale Adressen nach vorn; öffentliche Bereiche in `InsecureRegistryCIDRs` werden jenseits der 16 nicht geprüft.

### 2.4 Lebensdauer

- Entfernen löscht den Eintrag; kein sicheres Überschreiben (SSD, Journal-Dateisysteme). Die Oberfläche rät, den Token auch beim Anbieter zu widerrufen.
- `remove` behält, `purge` löscht (`/var/lib/dockpit-helper` steht schon in `postrm`).
- Backups des Systems enthalten den Token im Klartext: Hinweis in `INSTALL.md`.
- `LimitCORE=0` für `dockpit-helper.service` und die `up`-Unit, damit kein Core-Dump Token enthält (S-8).
- Downgrade: ein älterer Helper ignoriert die Datei.

### 2.5 Token-Arten

- **ghcr.io:** laut GitHub-Doku nur **classic** Personal Access Token; zum Laden `read:packages`. Der Token liest alle Pakete, die das Konto sehen darf; Empfehlung: eigener Token mit Ablaufdatum, nur dieser Scope.
- **Docker Hub:** Zugriffstoken, möglichst nur lesend. Mit Anmeldung sind abgefragte Namen, auch die lokal gebauter Images, dem Konto zuordenbar (S-19, `INSTALL.md`).
- **Andere:** Token mit Leserecht auf die Registry. Ungeprüft.

## 3. Weitergabe an die Engine API

| Aufruf | `X-Registry-Auth` |
|---|---|
| `POST /images/create` (Image laden, Update-Pull) | ja, nach UR-4 bis 6 |
| `GET /distribution/{ref}/json` (Prüfung, Vorschau) | ja, ebenso; unbeaufsichtigte Läufe benutzen den gespeicherten Token |
| `POST /auth` (beim Speichern und nach einer Ablehnung, **zu testen** UR-V-2) | Body mit denselben Feldern |
| alle anderen | nie |

Gewählt wird je Aufruf; eine vom Client genannte Anmeldung gibt es nicht. Ohne Anmeldung bleibt `unauthorized`/`denied` `image_not_found`. Kein zweiter Versuch ohne Anmeldung.

**Pause (S-12, Schutz vor Kontosperre):** Eine einzelne Ablehnung sagt nicht, ob das Token falsch ist oder nur dieses Image fehlt bzw. nicht lesbar ist. Deshalb fragt der Helper nach `unauthorized`/`denied` mit derselben Anmeldung `POST /auth` (eigenes Zeitlimit 8 s): abgelehnt → `registry_auth_failed` und **die Domain pausiert** für Abfragen und Pulls mit Anmeldung, bis die Anmeldung neu gespeichert wird; angenommen → keine Pause, `image_not_found` (Text „nicht gefunden oder kein Zugriff“); unklar → wie abgelehnt. Ein angenommenes Ergebnis gilt 10 min je Domain und wird beim Speichern und Entfernen verworfen. Die Pause liegt im Speicher und endet beim Helper-Neustart. UR-V-2 muss das Verhalten von `/auth` belegen.

### 3.1 Erlaubte Registries (N-1, S-9)

| Policy `registries` | Wirksame Liste |
|---|---|
| Liste mit Einträgen | Policy ∪ Domains mit Anmeldung |
| **fehlt** (ältere, lokal geänderte Policy) | nur Domains mit Anmeldung; ohne Anmeldung aus wie bisher |
| **`[]`** | leer. Bewusst abgeschaltet: Laden und Prüfung aus, Anmeldungen ändern daran nichts |
| Policy unlesbar | aus |

- Gilt für Image-Laden und Prüfung; für Compose bleibt `policy_registry` eine Warnung.
- Schaltet eine Anmeldung eine Domain frei, steht `registry_allowed` im Audit. `settings.get` nennt je Domain die Quelle `policy` oder `credential`.
- `imagepull.Service.Registries` und `updatecheck` halten die Liste heute statisch: beide lesen sie künftig je Aufruf. **Die erste Anmeldung muss den Prüfläufer ohne Neustart in Gang setzen (R-5):** `updatecheck.Start` kehrt heute bei ausgeschaltetem Check zurück; der Läufer startet künftig immer (bei brauchbarem Zustandsordner), „ein“ wird je Lauf entschieden, und das Speichern stößt einen Lauf an. `parseCache` verwirft heute den ganzen Cache, wenn eine Domain fehlt: künftig nur den Eintrag.

## 4. Weitergabe an Compose

1. `check` und der Deploy-Job bestimmen aus dem Modell die Domains der Images **der gewählten Dienste**, einschließlich `volumes[type=image].source`, und nehmen nur deren Anmeldungen (UR-4 bis 6). Bei `--pull never` keine.
2. **Ohne Treffer: keine `config.json`, kein zweites Credential**, Verhalten wie heute. Eine Datei `{"auths":{}}` wird nie geschrieben: `docker/cli` sucht dann trotzdem einen Credential-Helper (`ContainsAuth` verlangt mindestens einen Eintrag; `config.go`, `configfile/file.go`, v28.0.0) (S-5).
3. Mit Treffern schreibt der Helper `/run/dockpit-compose/<jobId>.auth` (`root 0600`): `{"auths":{"<Domain bzw. https://index.docker.io/v1/>":{"auth":"<base64 user:token>"}}}`.
4. Die Unit erhält `LoadCredential=config.json:<Datei>` und der Worker setzt `DOCKER_CONFIG=/run/credentials/dockpit-compose-up.service`; keine Kopie (S-8). Ob Compose mit dem nur lesbaren Ordner läuft: **zu testen** (UR-V-4). Sonst Kopie in `PrivateTmp`, neue Freigabe.
5. Datei löschen nach dem Job **und** beim Helper-Start (das bestehende Aufräumen erfasst auch `.auth`).

Compose liest `DOCKER_CONFIG/config.json` und reicht die Anmeldung beim Pull als `RegistryAuth` an die Engine (`pkg/compose/pull.go`, v2.30.2). Mit mindestens einem Eintrag in `auths` wird kein Credential-Helper gesucht.

| ID | Anforderung |
|---|---|
| UR-8 | **`use_api_socket` und Anmeldung schließen sich aus.** Compose kopiert bei diesem Schlüssel alle Anmeldungen der Client-Konfiguration in den Container (`pkg/compose/apiSocket.go`, v2.40.0). Würde ein Lauf eine Anmeldung erhalten und hat **irgendein** Dienst (nicht nur die gewählten) `use_api_socket` mit einem Wert ungleich `false`, Ablehnung `compose_api_socket_credentials` (`present` statt `isTrue`). Gilt für `source: file` und `deployed`, bei `check` **und** im Deploy-Job gegen denselben Anmeldungs-Schnappschuss. Die Menge der Registry-Namen ist Teil von Nonce und Plan-Hash (S-6) |
| UR-9 | Die Compose-Ausgabe maskiert Token, `base64(user:token)`, den ganzen `X-Registry-Auth`-Wert und `Bearer <…>`. `maxValue` (4 KiB, `compose/vars.go`) ist auch das Schnittfenster der Maskierung; JSON-Escapes können die base64-Form länger machen: Das Fenster ist die Länge der längsten Maskierform, und der Token ist auf 2048 Byte begrenzt (S-1) |

**Festlegungen der Umsetzung (R2):**

- Gesperrte Anmeldungen (Mirror bei `docker.io`, `Secure == false`, Pause nach Ablehnung, Datei unlesbar, `/info` ohne `RegistryConfig` oder nicht abfragbar) werden **weggelassen**: `up` läuft für diese Registry anonym, `check` lehnt nicht ab. Grund im Helper-Log (nur Registry-Name) und seit R2b in der Antwort von `check` (unten). `/info` wird nur gefragt, wenn zu einem Image eine Anmeldung gespeichert ist.
- Ein von `up` gemeldeter Anmeldefehler löst weder `/auth` noch eine Pause aus (die Ausgabe wird nicht ausgewertet).
- Die Menge der Registry-Namen ist Teil dessen, was die Nonce bindet; eine Änderung zwischen `check` und `deploy` ergibt `conflict` (mit `use_api_socket`: `compose_api_socket_credentials`).
- UR-8 gilt für jeden Wert außer dem booleschen `false` und leer (also auch `"false"`, `{}`, `0`). Dienste inaktiver Profile fehlen im Modell; für sie meldet der Config-Worker den Schlüssel samt „nicht literal `false`“ aus den Dateien.
- Maskiert werden zusätzlich jedes base64-kodierte JSON-Objekt (`eyJ…`, also der Header in beliebiger Feldreihenfolge) und die JSON-Schreibweise des Tokens, nur in Läufen mit Anmeldung.

**Antwort von `check` (R2b):** `dockpitd` reicht das Feld typisiert durch; es ist in jeder erfolgreichen Antwort vorhanden (bei einer Ablehnung wie `compose_invalid` oder `compose_api_socket_credentials` gibt es keine).

```json
"registryLogins": {
  "used": ["ghcr.io"],
  "skipped": [{"registry": "docker.io", "reason": "mirror"}],
  "storeUnreadable": false
}
```

- `used`, `skipped`: nie `null`, nach Name sortiert, jeder Name höchstens einmal. Nur Registries, zu deren Image (gewählte Dienste) eine Anmeldung gespeichert ist; sonst beide leer. Bei `--pull never` (`source: deployed` mit `pull: missing`) immer leer und `storeUnreadable: false`.
- `reason`: `mirror` (nur `docker.io`), `insecure`, `paused` (Registry hat die Anmeldung abgelehnt; neu speichern), `unavailable` (`/info` nicht abfragbar oder ohne `RegistryConfig`).
- `storeUnreadable: true`: Die Anmeldedatei ist unlesbar. Ob zu diesen Images Anmeldungen gespeichert sind, ist unbekannt, deshalb bleiben beide Listen leer. Nur, wenn das Modell Images mit Registry-Namen hat.
- Nonce und Plan-Hash binden weiter nur `used`. `skipped` und `storeUnreadable` sind Anzeige: Der Lauf ist für diese Registries in jedem Fall anonym, ein Wechsel des Grundes ändert nichts an dem, was ausgeführt wird; wird eine Anmeldung wieder benutzbar, ändert sich `used` → `conflict`.

Die `config`-Unit braucht keine Anmeldung (kein Netz). Sandbox und `RestrictAddressFamilies=` ändern sich nicht; neu sind das zweite Credential (nur bei Treffern) und `LimitCORE=0` (Schritt R2).

## 5. Update-Prüfung

### 5.1 Ein, Intervall

- Wirksames Intervall: Einstellung der Oberfläche → `updateCheck.intervalHours` der Policy → 24. Bereich 6–168.
- `/var/lib/dockpit-helper/settings.json` (`0600`, `{"version":1,"updateIntervalHours":24}`); ungültig → ignorieren, Log. Eine Änderung setzt den Zeitgeber sofort neu.
- Aus bleibt der Check nur, wenn er nicht arbeiten kann: Policy unlesbar, wirksame Registry-Liste leer (§3.1), Zustandsordner unbrauchbar. Einen Aus-Schalter gibt es nicht (U-1).
- **Direkt nach der Installation:** erster Lauf 2 Minuten nach Helper-Start, wenn der Cache leer ist, sonst wie bisher 10 Minuten.
- Unverändert: seriell, 1 s Pause, ≤ 256 Referenzen, „Jetzt prüfen“ mit Verwaltungszugriff höchstens alle 10 Minuten.

### 5.2 Fremde Compose-Container (N-2)

Sie werden geprüft und zeigen den Status mit Zusatz „außerhalb von Dockpit verwaltet“, ohne Knopf und nie in „Alle“. Umsetzung: Feld `managed: false` statt Status `unmanaged_compose`; Swarm bleibt ungeprüft. Der Stack `network` wird dadurch höchstens gelesen, nie verändert (E-3).

### 5.3 Rate-Limits

- Docker Hub: anonym 100 Pulls je 6 h je IPv4 bzw. IPv6-/64, angemeldet (Personal) 200; bezahlte Tarife unbegrenzt (`docs.docker.com/docker-hub/usage/`). Jede Prüfung zählt voraussichtlich als Pull (CU §4.1, CU-VM-2 offen).
- Nach `429` ruht die Registry bis zum nächsten geplanten Lauf, der alte Status bleibt mit Zeitstempel. Speichern einer Anmeldung hebt die Pause dieser Registry auf.
- Die Einstellungsseite empfiehlt bei mehr als etwa 25 Hub-Referenzen und 6 h Intervall eine Anmeldung oder ein längeres Intervall.

## 6. Aktualisieren je Container

### 6.1 Wege (vorhandene Jobs)

| Container | Weg | Rückweg |
|---|---|---|
| einzeln (ohne Compose) | Pull `repo@D` → `update/preview` → `update/apply` (CU §8) | automatisch im Job |
| alter Dockpit-Stack | CU §9, je Referenz (alle Dienste mit ihr). **Ohne Knopf** (Entscheidung zu R8, 2026-12-23): Die alte Stack-Seite ist nicht mehr geroutet, Schritt 5 entfernt den Weg | automatisch im Job |
| registrierter Compose-Stack | `check {source:"deployed", pull:"always", services:[…]}` → `deploy` | wie SC §8, kein automatischer |
| fremdes Compose, Swarm, `local`, `pinned` | keiner | – |

### 6.2 Ein Klick und Warnungen (S-3, S-4, N-7)

- `apply` verlangt `{confirmNonce, acknowledged[]}`. **Der Helper verlangt jede Warnung des Plans in `acknowledged`**, sonst `ack_required`, ohne Docker-Schreibaufruf. `ack_required` verbraucht die Nonce; vor dem nächsten Versuch ist eine neue Vorschau nötig. Gilt für Einzelcontainer und alte Stacks; Compose behält `compose_ack_required`. `confirmName` wird nur übergangsweise angenommen und ignoriert und entfällt mit dem Frontend-Schritt R6b.
- **`apply` misst neu (R-4).** Eine Warnung, die nicht im Plan stand, ergibt `conflict`, nichts wird geändert. In den Plan-Hash geht nur der Warncode ein, nicht Größe, Anzahl oder Pfadliste.
- **Compose (R-3):** `writable_layer`, `origin_unverified` und `inputs_changed` sind bei **jedem** Lauf zu bestätigen, auch wenn sie schon beim letzten Mal auftraten.
- Ohne Warnung wendet die Oberfläche nach der Vorschau sofort an; beim alten Dockpit-Stack nur, wenn genau ein Image-Ziel angeboten wird und der Entwurf nicht vom bereitgestellten Stand abweicht (sonst Dialog mit „Aktualisieren“; Nutzerentscheidung N-12). „Vorschau neu erstellen“ wendet nie ohne Klick an. Mit Warnungen (`image_user_root`, `image_new_published_ports`, `shared_tag`, `tag_points_elsewhere`, `rollback_data_compat`, `origin_unverified`, `writable_layer`, `inputs_changed`) zeigt sie diese mit „Trotzdem aktualisieren“, ohne Namenseingabe. Bei Compose-Stacks öffnet der Dialog nur, wenn `needsAck` nicht leer ist (oder nach `conflict`); Warnungen, die schon aus einem früheren Bereitstellen bekannt sind (`new: false`), halten den Ein-Klick-Weg nicht auf und stehen in der Job-Ansicht.
- **Keine Sicherung:** `keepBackup: false`; der alte Container wird nach Erfolg gelöscht. Die bestehende Option im Warnungsdialog bleibt, Standard aus (O-9). Die Sicherung zur Laufzeit des Jobs (Rollback) ist davon nicht betroffen.

**`writable_layer` (N-9 „Dateiliste prüfen“):** Grundlage ist `GET /containers/{id}/changes`, nicht `SizeRw`. Einzige neue Endpunkte gegenüber CU §4.1, PL §3 und SC (abschließend):

| Zweck | Methode und Pfad | Grenzen |
|---|---|---|
| Änderungen der Container-Schicht | `GET /v1.44/containers/{id}/changes` → `[{Path, Kind}]`, `Kind` 0 geändert, 1 neu, 2 gelöscht (Engine-API v28.0.0 `swagger.yaml`) | Antwort ≤ 4 MiB, ≤ 10 000 Einträge, 10 s |
| Anmeldung testen | `POST /v1.44/auth` (§3) | Antwort ≤ 64 KiB |

Die Mount-Ziele kommen aus dem vorhandenen Inspect (`Mounts[].Destination`, `HostConfig.Tmpfs`).

Regeln (Elena, verbindlich):

1. Bewertet werden nur **Blatt-Einträge**: Pfade, unter denen kein weiterer Eintrag der Liste liegt.
2. Ausgenommen sind nur die Mount-Ziele des Containers samt den dafür angelegten Elternordnern sowie `/run`, `/var/run` und `/tmp` (jeweils mit Inhalt). **Nicht** ausgenommen: `/var/log`, `/var/cache`, Endungsmuster. Es gibt keine pflegbare Liste. Einträge **unterhalb** eines Mount-Ziels zählen.
3. Löschungen (`Kind` 2) zählen; die Mount-Ausnahme gilt nur für `Kind` 0 und 1.
4. Nicht lesbar, abgeschnitten, unbekanntes `Kind`, ungültiger Pfad oder Grenze überschritten → Warnung (fail closed), ohne verlässliche Anzahl.
5. Vorschau und „Alle“-Liste liefern `changes {paths[] (≤ 50), total, complete}`; in der Vorschau heißt das Feld `impact.changes`. Die Pfade einer Antwort sind zusammen ≤ 64 KiB. Die Messung endet spätestens 3 s vor der Anfrage-Deadline; dann wird ohne Anzahl gewarnt. **Pfade bestimmt der Container:** Der Helper entfernt Steuer- und Bidi-Zeichen und kürzt je Pfad auf 200 Zeichen; die Oberfläche bindet sie nur als Text (kein `innerHTML`). Ins Audit und Log geht **nur die Anzahl**.

Bleibt ein Eintrag übrig, warnt `writable_layer`; in „Alle“ ist die Einheit abgewählt. Gilt für alle drei Wege, denn auch Compose ersetzt den Container. Bei Compose misst der Helper bei `check` (und erneut bei `deploy`) die Container der Dienste im Modell: mit `pull: always` alle; sonst, solange Dockpit den Stack noch nie erfolgreich bereitgestellt hat, ebenfalls alle (N-13, etwa von der Konsole aus demselben Ordner gestartet); danach nur die, deren Projektordner-Label nicht der Ordner des Stacks ist (N-11). Dazu zählen auch Container, deren Übernahme schon bestätigt ist: Scheitert `up`, bleiben sie bestehen und der nächste Lauf fragt erneut. Ein normales Deploy mit `pull: missing` eines bereits bereitgestellten Stacks bleibt ohne diese Warnung, auch wenn es wegen geänderter Konfiguration neu erstellt. Volumes, Binds und Logs des Logging-Treibers zählen nicht.

**Messung UR-V-9 (2026-12-23, nur containerd-Store, CE 29.10):**

| Container | Ergebnis nach den Regeln oben |
|---|---|
| postgres, redis, WUD, Portainer, whoami | keine Warnung |
| nginx | Warnung direkt nach dem Start (6 Einträge übrig) |
| linuxserver/nginx | Warnung direkt nach dem Start (14 übrig) |
| Paperless | 20 323 Einträge, 2,0 MB, 2,1–4,9 s; 18 475 übrig. Über der Grenze von 10 000, also Warnung ohne verlässliche Anzahl (N-10) |
| unberührt (nie gestartet) | 0 Einträge |

Offen: klassischer Store, `docker.io` 26.1.

Stack `network` (2026-12-23, R12 Block A, nur `docker diff` und Mount-Ziele gelesen, ausgewertet mit `judgeChanges`):

| Container | Einträge / übrig | Dauer `docker diff`, Größe als JSON | Ergebnis |
|---|---|---|---|
| Nginx Proxy Manager | 271 / 38 | 1,4 s, 18 KB | Warnung (beim Start erzeugte Konfiguration unter `/etc`) |
| Pi-hole | 20 / 7 | 0,2 s, 0,7 KB | Warnung (u. a. `/usr/bin/pihole-FTL`, Logs unter `/var/log/pihole`) |

Beide bleiben weit unter den Grenzen, die Anzahl ist verlässlich. Im containerd-Store vergleicht `moby` das ganze Dateisystem des Containers mit dem Image (`daemon/containerd/image_changes.go`, v26.1.0).

### 6.3 Dienst in einem Compose-Stack

- `services`: 1–64 Namen **aus dem bereitgestellten Modell**, `^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`, nur mit `source: deployed`; Teil von Nonce, Plan-Hash, `job.json` und Audit. Profile wie im Stand.
- argv (nur im Worker, nie in der Unit): `… -f - up -d --no-build --no-deps --pull always -- <dienst>…` (Flags in `cmd/compose/up.go`, v2.30.2). Kein `--force-recreate` für den ganzen Stack.
- **UR-10 Mitwählen (N-14):** Dienste, die über `network_mode`, `ipc` oder `pid` `service:<x>` oder über `volumes_from` an einem gewählten hängen (S-16) oder `depends_on.restart: true` darauf haben, kommen transitiv in die Auswahl, werden in der Vorschau genannt und **bekommen wie die gewählten ihr neues Image** (ein `up`-Lauf, Compose ordnet). Für sie gilt alles, was für die Auswahl gilt (Pull, Anmeldungen, `writable_layer`, `origin_unverified`, Erfolg).
- **`container:<name>`:** Zeigt ein `network_mode`, `ipc`, `pid` oder `volumes_from` mit `container:` auf den Container eines Dienstes der erweiterten Auswahl **desselben Stacks** (`container_name` bzw. `<projekt>-<dienst>-<n>`), gibt es kein Einzel-Update (Ablehnung, nichts geändert). Es bleibt der Knopf für den ganzen Stack. Ein Dienst, der selbst so auf einen **nicht** gewählten laufenden verweist, ist einzeln aktualisierbar.
- **Vorbedingung (`check` und `deploy`):** Ablehnung, wenn ein laufender Dienst der erweiterten Auswahl ein Namespace-Ziel (`network_mode`, `ipc`, `pid`) hat, das fehlt oder nicht läuft, oder ein `volumes_from`-Ziel, das fehlt. Ohne diese Prüfung ersetzt Compose den laufenden Container und lässt ihn auf `created` zurück.
- **Gestoppt je Dienst:** Läuft kein Container eines Dienstes (auch: keiner vorhanden), `up --no-start` statt `-d`; läuft mindestens ein Replikat, `-d` (startet alle Replikate). Gemischte Auswahl: erst `-d` für die laufenden, dann `--no-start` für die gestoppten, im selben Job; scheitert der erste, entfällt der zweite.
- Erfolg (SC-13) für die erweiterte Auswahl (gestoppte: neuer Container, nicht gestartet). Zusätzlich darf kein Container des Projekts, der vorher lief, danach nicht laufen. Der Exit-Code zählt nur als 0 oder ungleich 0.
- In `deployed.json` werden nur `imageId` und Image-Hash der erweiterten Auswahl fortgeschrieben. Secret-/Config-Hashes bleiben alt; weichen sie ab, Warnung `inputs_changed` und Neuerstellen nur für die Auswahl.
- `writable_layer`, `origin_unverified` und `inputs_changed` verlangt `deploy` bei jedem Lauf in `acknowledged` (R-3).
- Compose-Pfad ohne `imageChanges` und `shared_tag` (SC F-5); die Prüfung CU §7.4 gibt es hier nicht.
- Der Knopf „Images aktualisieren“ für den ganzen Stack bleibt; für ihn gelten `origin_unverified`, `writable_layer` und UR-8 ebenso.
- **Verweise von außen (N-15):** Nutzt ein Container, der **nicht** mit ersetzt wird (einzeln, anderer Stack, verwaist, inaktives Profil), über `network_mode`, `ipc` oder `pid` `container:<id|name>` einen Container, den der Lauf ersetzt, warnt `check` und nennt ihn; `deploy` verlangt die Warnung in `acknowledged`, bei jedem Lauf. Gilt beim Dienst-Update und beim Knopf für den ganzen Stack. Das Ergebnis bleibt Erfolg: Dockpit verändert diese Container nicht.

**Messung UR-V-5 (2026-12-23, CE 29.10, Compose 2.30.2 und 5.8.0, ohne die Sandbox der Unit):** `--no-deps` beschränkt Pull und Neuerstellung auf die genannten Dienste. Ist nur das Ziel genannt, meldet Compose Exit 0, während Abhängige ohne Netz (`network_mode`), beendet (`pid`) oder nicht neu startbar sind. Ziel und Abhängige in einem Lauf sind für die `service:`-Formen korrekt, für `container:` nicht (Exit 1 bzw. mit 5.8.0 Exit 0 ohne Netz). Ein fehlendes oder gestopptes Namespace-Ziel lässt den laufenden Abhängigen auf `created` zurück. `--no-start` lässt gestoppte Dienste gestoppt, hält aber auch laufende an, deshalb die Trennung je Dienst. Bei Replikaten werden alle neu erstellt. Nicht gemessen: `docker.io` 26.1, klassischer Store, `links`, anonyme Volumes, Lauf innerhalb der Unit.

### 6.4 Herkunftshinweis je Image (N-3, S-10)

- **containerd-Store** (`/info` `DriverStatus`, wie PL §6.3): belegt ist ein Image nur, wenn `RD(C)` einen Digest enthält, den Dockpit selbst geladen oder gesehen hat. Sonst `origin_unverified`.
- Belege: `/var/lib/dockpit-helper/update-proofs.json` (`0600`, atomar, `version: 1`, Einträge `canonical`, `digest`, `source` = `pulled`|`seen`, `at`; ≤ 512, ≤ 128 KiB, älteste weichen). Quellen: Dockpits Pull-Job (Digest-Referenz), erfolgreicher Compose-Lauf mit `pull: always` (`RepoDigests` der geladenen Images), und `seen`: Ein Prüflauf fand `D ∈ RD(C)`.
- Alte `consent`- und `pulled`-Einträge aus `update-origins.json` unterdrücken den Hinweis **nicht** (sie gelten je Name, nicht je Image). Die alte Datei wird nicht mehr gelesen.
- Liste unlesbar oder Store unklar → Hinweis. Klassischer Store: kein Hinweis (`RepoDigests` entstehen dort nur durch Pull oder Push).
- Wirkung: zu bestätigende Warnung in Vorschau und `check` mit `pull: always` (mit und ohne `services`); in „Alle“ abgewählt.
- Folge auf containerd-Hosts: Was beim ersten Lauf nach dem Upgrade schon veraltet ist, hat noch keinen Beleg und wird einmal bestätigt.

## 7. „Alle aktualisieren“

Ein **Job im Helper**, damit Schließen des Browsers, Ablauf des Verwaltungszugriffs oder das Aktualisieren des eigenen Reverse-Proxys den Lauf nicht abbrechen. Er ruft nur die vorhandenen internen Funktionen aus §6 auf; keine neuen Docker-Aufrufe.

**Ablauf**

1. `prepare` (Body leer): wählt alle `update_available` mit `managed`, gruppiert zu **Einheiten** (ein Einzelcontainer; alle betroffenen Dienste eines Stacks). Je Einheit Pull (nicht-Compose) und Vorschau bzw. `check`. Additiv: kein Tag, kein Container wird verändert. Die Antwort ist `202 {jobId}`; der Plan entsteht im Hintergrund (Phase `preparing` → `ready`) und steht im Status. Ergebnis: Plan mit Einheiten, Warnungen, Übersprungenen samt Grund und `confirmNonce` (15 min, an Benutzer und Erhöhung gebunden; der unveränderliche Plan bleibt im Speicher des Helpers). Die Nonce sieht nur, wer `prepare` gestartet hat, mit derselben Erhöhung.
2. **Die Oberfläche zeigt immer erst die Liste** (N-4, S-11), auch ohne Warnung. Compose-Einheiten tragen „ohne automatischen Rückweg“; bei `writable_layer` bis zu 50 Pfade und die Gesamtzahl. Abgewählt: Einheiten mit `origin_unverified` oder `writable_layer`. Keine Namenseingabe.
3. `apply {confirmNonce, units[], acknowledged[{unit, codes[]}]}`: nur Einheiten aus dem Plan; jede Warnung jeder gewählten Einheit muss **für diese Einheit** bestätigt sein, sonst `ack_required`, nichts startet. Der erste Versuch mit gültiger Nonce verbraucht sie, außer bei `busy`.

**Reihenfolge:** seriell, erst Compose-Stacks (nach Name), dann Einzelcontainer (nach Name). Keine geratenen Abhängigkeiten.

**Übersprungen** (mit Grund): fremd, `local`, `pinned`, `error`; alte Dockpit-Stacks (`dockpit_stack`; Entscheidung 2026-12-23: sie laufen nicht mit, wie beim Knopf je Zeile, §6.1); gestoppte Container (N-5); Einheiten, die eine Namenseingabe bräuchten (`takeover`, `foreign_draft`), deren Datei fehlt und nicht dem Admin gehört, oder mit Ablehnung (`policy_violation`, UR-8). Ebenso übersprungen: Einheiten, deren Dienstliste oder Liste zum gemeinsamen Tag länger als 64 ist (`too_many_services`, `too_many_shared`), denn bestätigt wird nur, was angezeigt wird. Sie bleiben einzeln aktualisierbar.

**Teilfehler:** Jede Einheit endet `updated`, `rolled_back`, `failed`, `skipped` oder `not_run`. Nach einem Fehler läuft die nächste, mit zwei Ausnahmen:

- **Nach dem ersten fehlgeschlagenen `verify` einer Compose-Einheit läuft keine weitere Compose-Einheit** (`not_run`); Einheiten mit Rückweg laufen weiter.
- Der ganze Lauf stoppt bei `docker_unavailable`, `insufficient_space` und `rollback_failed`.

Neue Warnungen oder abweichender Zustand bei der erneuten Prüfung → `skipped` (`conflict`).

**Berechtigung, Abbruch:**

- **Vor jeder Einheit** prüft der Helper mit `ElevateAuthorize`, ob der Benutzer noch in der Admingruppe ist; sonst `not_run`. Ablauf der Erhöhung bricht den Lauf nicht ab.
- `handleDropElevation` verwirft auch die Nonces von „Alle“ (ein laufender Job läuft weiter).
- **Jeder erhöhte Admin** darf den Status lesen und abbrechen (Audit nennt beide). Abbruch wirkt zwischen den Einheiten; die laufende wird zu Ende geführt bzw. im Pull abgebrochen.
- Helper-Neustart: die laufende Einheit folgt ihrer bestehenden Recovery, der Rest wird nicht fortgesetzt.

**Sperren und Grenzen:** `jobs.run` während `apply` (andere Änderungen `409 busy`); ein Lauf helperweit; ≤ 64 Einheiten; `prepare` ≤ 30 min, `apply` ≤ 2 h (keine neue Einheit nach Ablauf). Interne Vorschauen und Pulls verbrauchen nicht die Kontingente des Benutzers (`previewGate`, 3 Pulls je min); dafür ist `prepare` auf 3 je 10 min begrenzt. Läuft ein fremder Pull (`pull_busy`), wartet der Job höchstens 10 min, dann `skipped`. Pause nach `429` oder `registry_auth_failed` → übrige Einheiten dieser Registry `skipped`. Platzgrenzen je Pull wie PL §6.3. Alte Images bleiben liegen (CU O-8).

## 8. Helper-Operationen und HTTP-API

| Operation | Helper-Route | Stufe (Helper) | Audit |
|---|---|---|---|
| `settings.get` | `GET /v1/settings` | Peer; in `dockpitd` Sitzung | – |
| `settings.update.set` | `PUT /v1/settings/updates` `{intervalHours}` | `use` + `ElevateAuthorize` | `settings_update` (alt, neu) |
| `registry.credential.list` | `GET /v1/registries` | `peek` + `ElevateAuthorize` | nur `denied` |
| `registry.credential.set` | `PUT /v1/registries/{registry}` `{username, token, addresses[]}` | `use` + `ElevateAuthorize` | `registry_credential_set` (Registry, Benutzername, `created`/`replaced`, `registry_allowed`) |
| `registry.credential.delete` | `DELETE /v1/registries/{registry}` `{confirmName}` | ebenso | `registry_credential_delete` |
| `update.all.prepare` / `apply` | `POST /v1/docker/updates/all/{prepare,apply}` | ebenso | `update_all_prepare`, `update_all_start`, je Einheit die bestehenden Ereignisse, `update_all_end` |
| Status / Abbruch | `GET …/all` (aktueller Lauf), `GET …/all/{jobId}`, `POST …/all/{jobId}/cancel` | `peek` bzw. `use`, je + `ElevateAuthorize`, jeder Admin | Abbruch |
| entfällt | `POST /v1/docker/updates/origins` | – | – |

- **`set` und `delete` schreiben ihr Audit synchron vor der Änderung** (scheitert das, ändert sich nichts) und danach das Ergebnis. Audit von Prüflauf, Pull und Deploy nennt die benutzten Registries (nur Namen) (S-12).
- `dockpitd` spiegelt die Routen unter `/api/settings`, `/api/registries`, `/api/docker/updates/all/…` (CSRF + Origin bei Änderungen, typisierte Projektion; `addresses[]` ermittelt `dockpitd` selbst, nie der Browser). Bodies ≤ 8 KiB, strikt; Ausnahme `update/all/apply` ≤ 16 KiB (64 Einheiten mit allen Warnungen). `{registry}` nach §2.1.
- `set`: Felder, Adressen (UR-6), `POST /auth`; `401` → nichts gespeichert; `/auth` nicht erreichbar → gespeichert mit Hinweis `unverified`. 5 je Minute je Benutzer. Rückweg: entfernen (der alte Token ist nach dem Ersetzen weg).
- `delete`: `confirmName` = Registry. **Vorschau (S-18):** Die Listenantwort führt je Registry `usedBy` (Anzahl und bis zu 50 Namen aller Container mit Images dieser Domain, auch Stack-Dienste und fremde); der Dialog zeigt sie und sagt, dass deren nächster Pull ohne Anmeldung läuft und eine nur durch die Anmeldung freigeschaltete Registry wieder gesperrt ist.
- Dateien nur §2.1, §4, §5.1, §6.4. Keine neuen Capabilities, `ReadWritePaths` oder Adressfamilien.

**Antwort `list`:** `[{registry, username, updatedAt, updatedBy, lastError, usedBy}]`, `lastError` ∈ `""`, `registry_auth_failed`, `registry_auth_mirror`. **`settings.get`:** `{updateIntervalHours, source: "ui"|"policy"|"default", registries:[{name, source: "policy"|"credential"}], enabled, reason, lastRunAt, nextRunAt}`.

**Vorschau und `prepare`** liefern bei `writable_layer` zusätzlich `changes` (§6.2).

**Neue Codes:** `registry_auth_failed` 422 (im Prüfstatus auch als `code`), `registry_auth_mirror` (Hinweis), `credentials_unavailable` 503, `credentials_full` 409, `compose_api_socket_credentials` 422, `ack_required` 409. Wiederverwendet: `invalid_input`, `registry_insecure`, `registry_unreachable`, `busy`, `conflict`, `rate_limited`, `no_update`, `not_found`. Entfallen: `origin_list_full`, `origin_list_unavailable`, `origin_unconfirmed`. Neue Warnungen: `writable_layer`, `origin_unverified`, `inputs_changed`.

Der Frontend-Test `i18n-keys.spec.ts` prüft jeden Code aus `API.md` gegen `de.json`: **Backend-PRs ändern `API.md` nicht**, jeder Frontend-PR bringt `API.md` und `de.json` gemeinsam mit.

## 9. Oberfläche (Skizze; Feinschliff Isabel, Jelena)

Neue Route `/settings`, Menüpunkt „Einstellungen“. Kompakt wie Unraid.

```
Einstellungen
─ Registry-Anmeldungen ─────────────────────────────────
 ghcr.io    saez   3 Container   geändert 22.12.  [Token ersetzen] [Entfernen]
 docker.io  ⚠ Anmeldung fehlgeschlagen           [Token ersetzen] [Entfernen]
 [+ Anmeldung]   Registry [ghcr.io ▾/frei]  Benutzer [      ]  Token [••••]  [Speichern]
 Hinweis: ghcr.io braucht ein „classic“-Token mit read:packages. Gespeichert nur auf diesem
 Server (lesbar für root), nutzbar für alle Administratoren. Ohne Port.
─ Updates ──────────────────────────────────────────────
 Prüfen alle   [24 h ▾] (6 / 12 / 24 / 48 / 168)
 Zuletzt / nächste Prüfung   … / …                 [Jetzt prüfen]
─ Registries (nur Anzeige) ─────────────────────────────
 docker.io, ghcr.io, lscr.io, quay.io · gitea.example.org (durch Anmeldung)
```

- Token-Feld `type=password`, `autocomplete="new-password"`; der Wert bleibt im Formularfeld, **nicht** in Signals oder Diensten, und wird nach dem Absenden geleert, nie vorbefüllt (S-17). Ohne Verwaltungszugriff ist die Liste gesperrt.
- Containerliste und Stack-Seite: „Aktualisieren“ je Zeile; oben „Alle aktualisieren (n)“ mit Liste und Fortschritt je Einheit. Status nie nur durch Farbe.
- Warnungsdialog und „Alle“-Liste zeigen die geänderten Pfade (bis 50) und die Gesamtzahl, als reinen Text.
- Fehlt beim Laden die Anmeldung, verlinkt die Meldung auf die Einstellungen.
- Weitere Einstellungen: keine, nur Anzeige (N-6).

## 10. Migration

| Bestand | Verhalten nach dem Upgrade |
|---|---|
| Ausgelieferte Policy (ohne `updateCheck`) | Check an, 24 h. Die Policy ändert sich nicht, kein Conffile-Dialog |
| Policy mit `updateCheck` | dessen Intervall, bis in der Oberfläche eines gesetzt wird. Der Schlüssel bleibt gültig |
| Policy ohne `registries` | aus, bis eine Anmeldung angelegt ist (§3.1); der `postinst`-Hinweis wird in R11 angepasst |
| Policy mit `[]` | aus, auch mit Anmeldungen |
| `update-origins.json` | wird nicht mehr gelesen; Belege entstehen neu (§6.4) |
| `update-check.json` | bleibt; neue Referenzen kommen im ersten Lauf dazu (≤ 256, ein Mal Kontingent) |
| Anmeldungen auf der Konsole (`~/.docker/config.json`) | werden **nicht** gelesen; in Dockpit neu eintragen |

Release-Notes und `INSTALL.md` sagen deutlich: Nach dem Upgrade gehen ohne Zutun Image-Namen an die Registries.

## 11. Testplan

Unit-Tests mit Fake-Engine, Fake-Uhr, ohne root.

| ID | Inhalt |
|---|---|
| UR-T-1 | Datei: Rechte, atomar, Grenzen, unbekannte Felder, kaputt → anonym, nicht überschrieben, Log ohne Inhalt und Feldnamen |
| UR-T-2 | Domainregel (Schema, Pfad, Port, IP, `localhost`, Groß, `index.docker.io`, `registry-1.docker.io`, `ghcr.io.evil.example`); Benutzername = Token, Token-Präfixe; Fuzz |
| UR-T-3 | **Kein Token** in API-Antworten, Logs, Audit, Jobstatus, Fehlern, argv, Unit-Properties. **Fake-Registry, die Token, base64, Header und `Bearer` in Fehlern und Ausgabe zurückspiegelt**, durch Pull, Strom, Prüfung, `/auth` und Compose-Ausgabe, auch an der Schnittgrenze |
| UR-T-4 | Header nur bei exakter Domain; Mirror, `insecure`; `addresses[]` leer, 17, unlesbar, `::ffff:127.0.0.1`, Adresse in CIDR → nichts gespeichert; erste Anmeldung startet Prüflauf ohne Neustart; Pause nach `registry_auth_failed`; Golden-Test Header und `config.json`; §3.1 alle vier Fälle; Cache verliert nur den betroffenen Eintrag |
| UR-T-5 | `up`: Auswahl der Anmeldungen (gewählte Dienste, `type=image`), ohne Treffer keine Datei und kein Credential, `pull never`, UR-8 (`true`, `"false"`, Objekt, nicht gewählter Dienst, Anmeldung zwischen `check` und `deploy` geändert), Aufräumen |
| UR-T-6 | `registry-auth.json`, `/run/dockpit-compose`, `/run/credentials` als Bind/Secret bei Bearbeiten, Anlegen, altem und Compose-Stack abgelehnt |
| UR-T-7 | Policy mit/ohne Schlüssel, Vorrang Einstellung, Intervallgrenzen, Zeitgeber neu |
| UR-T-8 | Statusregeln ohne Regel 5; `local` weiter ohne Aufruf; `managed`; `origin_unverified` je Image und Store, `seen`, alte Zustimmung wirkt nicht |
| UR-T-9 | Dienstauswahl: freier Name, Mitziehen inkl. `container:`, gestoppt, `deployed.json` nur für Auswahl, `inputs_changed`, `writable_layer`, Pflicht-Bestätigung bei jedem Lauf, argv-Golden |
| UR-T-10 | `apply` ohne oder mit unvollständigem `acknowledged` (alle Wege); `changes`: Blatt-Regel, Mount-Ziele mit Eltern, `/run`, `/var/run`, `/tmp`, `/var/log` zählt, Löschung, unbekanntes `Kind`, zu groß, Zeitgrenze; Pfade mit Steuerzeichen und Überlänge, nur Anzahl im Audit; neue Warnung bei `apply` → `conflict`, geänderte Pfadliste allein nicht. „Alle“: Gruppierung, Reihenfolge, Vorauswahl, Teilfehler, Compose-Stopp nach `verify`, Stopp-Codes, Abbruch durch zweiten Admin, Gruppe entzogen, Nonce nach Drop, `pull_busy`, `-race` |
| UR-T-11 | Frontend: Token-Feld, ein Klick ohne/Dialog mit Warnungen, Liste immer zuerst, Vorauswahl, kein Knopf bei fremden |

**VM-Nachweise** (Wegwerf-VM Debian 13, Stände wie CU §13; private Testregistry per TLS und ein privates ghcr.io-Testpaket mit Wegwerf-Token):

| ID | Nachweis |
|---|---|
| UR-V-1 | Privates Image: Laden, Prüfen, Update einzeln, `compose up`; `docker.io` 26.1 (beide Stores) und CE 29 |
| UR-V-2 | `POST /auth`: richtig, falsch, fehlender Scope, nicht erreichbar, IdentityToken-Antwort (nicht gespeichert); richtige Anmeldung mit Ablehnung für ein einzelnes oder fehlendes Image → `/auth` nimmt an, keine Pause (§3) |
| UR-V-3 | Netzmitschnitt: an welche Hosts geht `Authorization` (Realm, **auch `http://`-Realm**, Redirect, CDN, Mirror); Ergebnis in `INSTALL.md` |
| UR-V-4 | `up`-Unit mit `DOCKER_CONFIG` im Credential-Ordner; **mit installiertem `docker-credential-pass` und `-secretservice`**, mit und ohne Anmeldung; keine Datei bleibt; Journal von dockerd (auch Debug) und Units ohne Token |
| UR-V-5 | `up --no-deps` und `--no-start` mit 2.30.2 und aktueller Version, inkl. `network_mode: service:`/`container:`, `depends_on`, Replikate |
| UR-V-6 | „Alle aktualisieren“ mit drei Einheiten, Fehler in der zweiten, Helper-Kill, Reboot; Dockpit hinter einem aktualisierten Proxy |
| UR-V-7 | Frische Installation und Upgrade: erster Lauf, Policy unverändert, `purge` löscht die Datei |
| UR-V-8 | `systemd-analyze security` für `dockpit-helper` und `dockpit-compose-up` (während eines Laufs); `LimitCORE=0` wirkt |
| UR-V-9 | `/changes` je Store (klassisch und containerd, **auch `docker.io` 26.1 mit containerd-Store**, CE 29): unberührter, gerade gestarteter und typische Container (nginx, postgres, ein linuxserver.io-Image, ein Image ohne Schreibzugriffe); wie viele warnen nach den Regeln §6.2, Dauer und Antwortgröße |
| UR-V-10 | Compose-Bind von `/`, `/run`, `/var/lib`: welche Token-Dateien sind im Container lesbar (erwartet: ja, nach Warnung) |
| UR-V-11 | containerd-Store: lokal gebautes Image, gleichnamiges in der Testregistry → `origin_unverified`, nicht vorausgewählt, ohne Bestätigung `ack_required` |

## 12. Release-Sperren

| Bisher (CU §15) | Neu |
|---|---|
| kein Release mit S1 ohne CU-VM-9 | **ersetzt:** CU-VM-9 nur klassischer Store (lokal gebaut → null Aufrufe) |
| kein Release mit S5/S7 ohne CU-VM-3, 6, 7, 8, 10 und Elena | **bleibt**; dringlicher, weil „Alle aktualisieren“ diese Wege vervielfacht |
| kein Release mit S5/S7 ohne Oberfläche | bleibt |
| – | Anmeldungen nicht ohne UR-V-1 bis 4, 10 und Elena |
| – | R4 nicht ohne Release-Notes und `INSTALL.md` (S-14) |
| – | R4 und R9 nicht ohne UR-V-11 (containerd-Store) |
| – | R6 und R6c nicht ohne Oberfläche (R6b) und S-3/S-4 |
| – | Dienst-Update nicht ohne UR-V-5; „Alle“ nicht ohne UR-V-6 und 9 |

Der Nutzer installiert Pakete aus `main`: „kein Release“ heißt auch kein Paket an den Zielserver, solange die Sperre gilt. **Befristete Ausnahme (Nutzerentscheidung 2026-12-23):** `debian-server` ist die Testmaschine des Nutzers, Pakete aus `main` dürfen bis zur R12-Abnahme dorthin; für Tags `v*` und Releases gilt die Sperre unverändert (ROADMAP „Release-Sperre (erweitert)“). CU-VM-1, 2, 4, 5 bleiben offen; fällt CU-VM-3, ist das Update nicht auslieferbar. O-6 (SC) und SC-V-4 sind unberührt. **Debian 12:** ohne VM ungeprüft; `docker.io` 20.10 kann weder laden noch prüfen (PL §3).

## 13. Umsetzungsplan

Je Schritt ein Bereich, ein PR von `main`, Review Elena; nach jedem Schritt anhalten. Lukas führt danach `ROADMAP.md` nach.

| Schritt | Bereich | Inhalt | Agent | Tests / VM | braucht |
|---|---|---|---|---|---|
| R0a | Docs | diese Spec | Lars | – | – |
| R0b | Docs (selber PR) | `container-update.md`: CU-3, CU-7, CU-12, O-2, O-9, O-10, Sperren markieren | Lukas | – | R0a |
| R1a | Packaging | `LimitCORE=0` in der Helper-Unit | Lars | UR-V-8 | R0 |
| R1 | Backend | Ablage, Credential-Operationen (Helper + `dockpitd` mit Namensauflösung), `/auth`, Header, wirksame Registries, Log-Regel UR-11 | Gregor | UR-T-1–4, 6; UR-V-2, 3 | R0 |
| R2 | Backend | Anmeldung für `compose up`, UR-8, UR-9, `LimitCORE=0` der `up`-Unit, `/run/credentials` in SC-12; aus dem R1-Review: `.tmp-<hex>` mit Token im Zustandsordner beim Öffnen entfernen (E-R1-5), ohne `RegistryConfig` in `/info` keine Anmeldung senden (E-R1-6), UR-T-3 auch für Betriebslogs, kaputten Body mit Token sowie Mirror/`insecure` im Prüflauf (E-R1-8); zusätzlich Präfixe `gho_`, `ghu_`, `ghs_`, `ghr_`, `dckr_oat_` als Benutzername ablehnen (E-R1-7), Ablauf der 10-Minuten-Frist mit `synctest` testen | Gregor | UR-T-5; UR-V-1, 4, 10 | R1 |
| R2b | Backend | aus dem R2-Review (N-3): `check` nennt benutzte und weggelassene Registries mit Grund (`mirror`, `insecure`, `paused`, `unavailable`) | Gregor | Unit-Tests | R2 |
| R3 | Frontend | Einstellungsseite Anmeldungen, `API.md`, `de.json`; aus dem R1-Review (E-R1-7): Benutzer- und Token-Feld klar trennen; Text zu `image_not_found` an die Spec angleichen; aus dem R2-Review (N-3, N-4): `compose_api_socket_credentials` in `API.md` und `de.json`, weggelassene Anmeldungen anzeigen; dazu aus R2b das `check`-Feld `registryLogins` samt `storeUnreadable` (leere Listen heißen dann nicht „keine Anmeldung nötig“) in `API.md` aufnehmen und anzeigen (§4) | Kilian, Isabel, Jelena | UR-T-11 | R1, R2, R2b |
| R4 | Backend | Prüfung immer an, Einstellungen, `origins`-Route weg, `managed`, Belege, `origin_unverified` | Gregor | UR-T-7, 8; CU-VM-9 (klassisch), UR-V-11 | R0 |
| R5 | Frontend | Intervall, Zustimmungsdialog weg, fremde anzeigen, `API.md` | Kilian | Vitest | R3, R4 |
| R6 | Backend | `acknowledged`, `ack_required`, `writable_layer` über `/changes`, ohne Namenseingabe (`confirmName` übergangsweise) | Gregor | UR-T-10; CU-VM-3, 6, 7, 8, 10 | R4 |
| R6b | Frontend | Update-Dialoge: bestätigen statt Name, nach `ack_required` neue Vorschau holen, `API.md` | Kilian | Vitest | R6 |
| R6c | Backend | `writable_layer` unabhängig von `pull` bei der Übernahme fremder Container (N-11, auch nach gescheitertem Lauf) und beim ersten Bereitstellen (N-13) | Gregor | Unit-Tests | R6; vor R12 |
| R7 | Backend | Dienst-Update im Compose-Stack | Gregor | UR-T-9; UR-V-5 (**vorab** als Messung) | R2, R6 |
| R8 | Frontend | „Aktualisieren“ je Container und Dienst, `API.md` | Kilian | UR-T-11 | R5, R6b, R7 |
| R9 | Backend | Job „Alle aktualisieren“ | Gregor | UR-T-10 | R7 |
| R10 | Frontend | Liste und Fortschritt, `API.md` | Kilian | UR-T-11, Sichttest | R8, R9 |
| R11 | Packaging | `INSTALL.md` (Namensabfluss, Token, Backup, Realm, Kontozuordnung, Kontingent; aus dem R2-Review: `compose up` pausiert bei Ablehnung nicht, ein abgelaufener Token wird je Deploy erneut versucht, in UR-V-2 mitmessen; aus R6c: Dateiverlust-Warnung bei Compose bei „Images neu laden“, beim ersten Bereitstellen durch Dockpit und für Container aus einem anderen Ordner (Übernahme), nicht beim späteren normalen Deploy), Release-Notes/Changelog (`build-deb.sh`), Manpage, Beispielpolicy, `postinst`-Hinweis | Lars | `lintian`; UR-V-7 | R4; Ergänzung nach R10 |
| R12 | Abnahme | alle VM-Nachweise Debian 13, Freigabe | Finn, Elena | §12 | alle |

UR-V-9 sollte **vor R6** gemessen werden (`docker diff` auf der Wegwerf-VM, ohne Dockpit-Code): Warnt fast jeder Container oder reichen die Grenzen nicht, wird der Nutzer vor dem Bau erneut gefragt. Für den containerd-Store geschehen (§6.2, N-10).

## 14. Nutzerentscheidungen

| Nr. | Frage | Entscheidung |
|---|---|---|
| N-1 | Anmeldung schaltet eine nicht gelistete Registry frei? | **Ja**; `[]` schaltet weiter ab (§3.1) |
| N-2 | Fremde Compose-Container prüfen? | **Ja**, Status ohne Knopf |
| N-3 | Unbekannte Herkunft in „Alle“ vorausgewählt? | **Nein** (Auflage Elena, nach Empfehlung übernommen) |
| N-4 | „Alle“: sofort oder Liste? | **Immer erst die Liste** |
| N-5 | Gestoppte Container bei „Alle“? | **Auslassen** (nach Empfehlung übernommen) |
| N-6 | Weitere Einstellungen? | **Nur Anzeige** (nach Empfehlung übernommen) |
| N-7 | Sicherung beim Ein-Klick-Update? | **Nein, löschen** |
| N-8 | Registries mit Port? | **Nein** |
| N-9 | Woran erkennt die Warnung eigene Änderungen im Container? | **Dateiliste prüfen** (`/changes`, Regeln §6.2) |
| N-10 | Grenze für `/changes` nach UR-V-9: 10 000 oder 50 000 Einträge? | **10 000 bleibt**; Paperless warnt ohne verlässliche Anzahl |
| N-11 | Compose warnt bisher nur bei `pull: always` (Spec-Lücke): wann zusätzlich? | **Immer bei der Übernahme fremder Container**, unabhängig von `pull`; normales Deploy mit `missing` ohne Warnung (R6c) |
| N-12 | Alter Stack ohne Warnung: auch bei mehreren Images oder abweichendem Entwurf sofort anwenden? | **Nein, dort anhalten** |
| N-13 | Stack von der Konsole aus demselben Ordner gestartet, dann erstmals mit Dockpit bereitgestellt: keine Übernahme, Compose kann die Container aber ersetzen. Auch warnen? | **Ja, auch beim ersten Bereitstellen warnen** (Nutzerentscheidung, R6c) |
| N-14 | Dienst-Update: Was geschieht mit Abhängigen (UR-V-5)? | **Mitwählen, ein Lauf** (mit eigenem neuem Image); bei `container:`-Verweisen kein Einzel-Update |
| N-15 | Container außerhalb des Laufs hängt per `container:` an einem ersetzten? | **Warnen und nennen** (§6.3), nicht ablehnen |

## 15. Elenas Auflagen

| S | Umgesetzt in |
|---|---|
| S-1 | UR-11, UR-9, Token ≤ 2048, §2.1, UR-T-3 |
| S-2 | §2.1 |
| S-3 | §6.2, §7 |
| S-4 | §6.2 (mit N-7) |
| S-5 | §4 Punkt 2, UR-V-4 |
| S-6 | UR-8 |
| S-7 | UR-7, UR-V-10 |
| S-8 | §4 Punkte 1, 4, 5; §2.4 |
| S-9 | §3.1 |
| S-10 | §6.4 |
| S-11 | §7 |
| S-12 | §3, §7, §8 |
| S-13 | §2.3, UR-V-3 |
| S-14 | §1, §12, R0b |
| S-15 | §2.1 |
| S-16 | UR-10 |
| S-17 | §9 |
| S-18 | §8 |
| S-19 | §2.5, R11 |
| R-1 | §2.3, §8, UR-T-4 |
| R-2 | UR-6 |
| R-3 | §6.2, §6.3 |
| R-4 | §6.2 |
| R-5 | §3.1; `LimitCORE=0` in R2 |

**Von Elena bestätigt (Delta-Prüfung 2026-12-22):** Auslegung von S-9 (fehlender Schlüssel lässt Anmeldungen zu, `[]` nicht; §3.1); Namensauflösung in `dockpitd` statt im Helper (§2.3, mit R-1).

## Quellen

- `moby/moby` v28.0.0: `api/swagger.yaml` (Authentication), `api/types/registry/authconfig.go`, `daemon/containerd/image_changes.go` (auch v26.1.0), `distribution/pull.go`, `registry/auth.go`, `registry/service.go`, `daemon/containerd/{resolver,service}.go`, `daemon/graphdriver/overlay2/overlay.go`, `internal/directory/directory_unix.go`; v26.1.0: `api/server/router/distribution/distribution_routes.go`
- `containerd` v2.0.0: `plugins/snapshots/overlay/overlay.go`; `containerd/continuity` v0.4.5: `fs/du_unix.go`
- `distribution/distribution` v2.8.3: `registry/client/auth/session.go`
- `docker/compose` v2.30.2: `pkg/compose/pull.go`, `cmd/compose/up.go`; v2.40.0: `pkg/compose/apiSocket.go`
- `docker/cli` v28.0.0: `cli/config/config.go`, `cli/config/configfile/file.go`
- docs.github.com „Working with the Container registry“; docs.docker.com: `docker-hub/usage/`, `engine/storage/drivers/`
- Aus SC übernommen, nicht neu nachgeschlagen: `LoadCredential=` unter systemd 252. Aussagen zu `dockerd` 26.1 und 29 beruhen überwiegend auf dem Quelltext v28.0.0 (UR-V-1, 3, 9).
