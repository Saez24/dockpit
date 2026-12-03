# Roadmap

Zielsystem zuerst Debian (12/13), weitere Distributionen über eine Abstraktionsschicht (apt, dnf, pacman).
Reihenfolge der nächsten Blöcke: **Backend-Härtung → Frontend → Packaging/Helper-Härtung**, je ein Bereich pro PR.

## 0.1 – Gerüst ✅
- System-Metriken (CPU, RAM, Laufwerke, Netzwerk), Container-Liste mit Start/Stop/Neustart, Angular-Shell.

## 0.2 – Absicherung ✅ (Kern fertig)
- ✅ Login über PAM, Sessions (Idle 30 min, max. 12 h), CSRF-Token + Origin-Prüfung, Rate-Limit
- ✅ HTTPS (selbstsigniert automatisch oder eigenes Zertifikat); Klartext nur auf Loopback
- ✅ Audit-Log (JSON-Zeilen) für Login und Docker-Aktionen
- ✅ Rechte-Trennung: Web-Dienst ohne Root, Helper per Unix-Socket (Dateirechte + SO_PEERCRED)
- ✅ Reverse-Proxy-Header (`-trusted-proxies`, siehe 0.2.3)
- ⏳ Offen: systemd-Units auf echtem Debian testen, .deb-Härtung (→ Packaging/Helper-Härtung), Sessions persistent/mehrere Instanzen (später)

## 0.2.1 – Ersteinrichtung & Verwaltungszugriff ✅
- ✅ Einrichtungsseite mit einmaligem Code (nur root sichtbar), legt ersten Admin als Linux-Benutzer an; CLI `add-admin`/`setup-info`
- ✅ „Verwaltungszugriff“-Button (Passwort erneut, nur Gruppe sudo/wheel, 15 min gleitend, höchstens 60 min), ändernde Aktionen erfordern ihn
- ⏳ Erhöhungs-Token vom Helper → siehe 0.3

## 0.2.2 – Echtzeit-Systemmonitor ✅ (Backend)
- ✅ CPU gesamt + je Thread (+ Frequenz, Topologie), RAM/Swap, Netzwerk (physisch vs. virtuell), Energie (RAPL via Helper, hwmon, Batterie) als SSE-Stream
- ✅ Geteilter Sampler nur bei Zuschauern, 0 Allokationen pro Tick, API-Beschreibung in `docs/API.md`
- ✅ Frontend auf den Stream umgestellt und die alten Endpunkte `/api/system/info` und `/api/system/metrics` entfernt.
- ⏳ Später: Container-Auslastung über cgroup-Dateien statt Docker-Stats-API, Plattenlast (IOPS/Durchsatz), Temperaturen

## 0.2.3 – Härtung (Review-Runde) ✅
Reviews Gregor, Lars, Elena, Kilian, Isabel auf Stand `c49bce9`; umgesetzt auf `feature/backend-hardening`.
- ✅ Go 1.26 / Toolchain go1.27.4, `log/slog`, Graceful Shutdown
- ✅ Security-Header, CSP mit Nonce pro Antwort (`__CSP_NONCE__` in `index.html`), `http.CrossOriginProtection`
- ✅ SPA-Auslieferung über `os.Root`, kein Verzeichnislisting, Dotfiles → 404
- ✅ Einheitliche Fehlercodes `{"error":"code"}` (+ `message` nur bei `invalid_input`), `X-Request-ID`
- ✅ Login: Backoff je Benutzer (keine Aussperrung), harte Sperre je IP (/64), begrenzte Maps
- ✅ Logout beendet SSE sofort (`event: session` / `revoked`); Verwaltungszugriff absolut max. 60 min; 4 Streams/Session
- ✅ Feste Docker-Routen `start|stop|restart`, `GET /api/docker/summary`, `GET /api/system/disks` (statfs mit Timeout)
- ✅ `static` um `hostname`/`osPrettyName`/`kernel`, Frame um `uptime`; UTF-8-Fix, Sampler-Race-Fix
- ✅ Neue Flags `-cookie-secure` (Default `true`), `-trusted-proxies`, `-log-level`
- Elena: **freigegeben** – ✅ L1 Rate-Limit-Verdrängung (aktive Sperren werden nie verdrängt, volle Tabelle → 429), ✅ L2 Benutzername im Setup-Audit geprüft
- ⏳ Vor Betrieb aus dem Internet (Elena): N1 eigener Log-/Audit-Grund `limit_table_full` bei voller Rate-Limit-Tabelle (rate-limitiert, Alarmhinweis); N2 Zugangsweg für Admins bei voller Tabelle (Reserve für Loopback/LAN oder SSH-Tunnel auf 127.0.0.1 in `INSTALL.md` dokumentieren)
- Docker-Risiko bewusst akzeptiert und dokumentiert: `dockpitd` in Gruppe `docker` = faktisch root (Gegenmaßnahme vor 0.5)

## Frontend – Dashboard & Design ⏳ Performance-Ziele offen (Schritte 1–10 fertig)
- Debian-VM-Abnahme durch den Nutzer bestätigt. Dort beobachtete Browser-CPU: 0–1 %. Weitere Performance-Messungen und der Test auf physischer Hardware folgen später.
- Design wie DataForge (Apple-Style, Angular Material M3 mit eigenen Tokens, DM Sans/DM Mono + Material-Icons lokal gebündelt)
- Dashboard auf SSE-Stream + `static` + `drives` + `docker/containers`; Fehler über Codes; CSP-konform (Nonce, kein Inline)
- Nur Deutsch, Runtime-i18n umgesetzt (`src/i18n/de.json`, `LocaleService`, siehe `FRONTEND.md` §7). Blueprint: `docs/FRONTEND.md`
- Umsetzung nach Kilians 10-Schritte-Plan auf `feature/frontend-dashboard`:
  - ✅ Schritt 1 – Strict Mode (`7202c68`): `strict` + `strictTemplates` + `typeCheckHostBindings` (0 Fehler); erste Spec `core/auth/auth.interceptor.spec.ts` (26 Tests, Vitest, zoneless TestBed). Security-Fix: CSRF-Token und 401/403-Logik nur für relative `/api/`-URLs (`isOwnApi`); `style=""`-Attribute entfernt.
  - ✅ Schritt 2 – Struktur (`7202c68`): `core/{api,auth}`, `shared/placeholder`, `shell/` (Shell + `elevate-dialog`), `features/{dashboard,containers,login,setup}`; `app.ts` rendert nur `<app-shell/>` + `<app-elevate-dialog/>`.
  - ✅ Schritt 3 – i18n (`21b3b38`): `src/i18n/de.json` flach (176 Schlüssel, Texte Jelena; inkl. `errors.<code>` für alle 17 API-Codes + `rate_limited_wait`, `network`, `unknown`); `core/i18n/locale.service.ts` (`t()`, `format()`, `provideAppInitializer`, lazy Chunk über Sprach-Whitelist, `LOCALE_ID 'de'`); `errorText(err)` nur über Codes, alle Templates ohne rohe Server-Codes (erledigt damit auch „Setup-Fehlercode mappen“); `core/api/api-error.ts`; Spec `core/i18n/i18n-keys.spec.ts`. Gate: `ng build` grün, `ng test` 54/54.
  - ✅ Schritt 4 – Login/Setup/Elevate (`03cb3b3`): Signal Forms aus `@angular/forms/signals` (`form`, `FormField`/`[formField]`, `required`, `validate`, `submit`; v22 publicApi) statt `FormsModule`/`ngModel`. Validierung nur im Schema (natives `required`/`disabled` an `[formField]` → NG8022); Validator-`message` immer i18n-Schlüssel, Anzeige über `shared/field-errors/field-errors.ts` (`aria-invalid`/`aria-describedby`), Server-Fehler in `role="alert"`. `core/auth/setup.service.ts` (`@Service()`, `GET /api/setup/status`, `POST /api/setup`) – keine Komponente nutzt `HttpClient` direkt. `core/api/retry-after.ts`: `retryAfterSeconds(err)` (nur 429, Ganzzahl-Sekunden, max. 3600, 0/Datum/ungültig ignoriert) + `createCountdown()` (feste Endzeit, Aufräumen per `DestroyRef`); alle drei Formulare sperren Submit bis 0 und zeigen `common.retryIn` (Countdown bewusst nicht in Live-Region, `errors.rate_limited` einmal in `role="alert"`); `LocaleService.errorText` nutzt denselben Helfer. Elevate 401 → `elevate.invalidPassword` (Jelena: abgenommen). Neue Keys `elevate.invalidPassword`, `common.retryIn`, `form.required`, `form.invalid` (de.json: 180). Gate: `ng build` grün, `ng test` 92/92 (vorher 54).
  - ✅ Schritt 5 – MatDialog (`b39e07e`): `@angular/material` + `@angular/cdk` 22.3.0; minimales M3-Theme in `src/styles.scss` über `mat.theme` + `$overrides` auf die vorhandenen CSS-Variablen. Dialog-Buttons noch nativ, Material-Buttons im Design-Schritt (Isabel).
    - Elevate-Dialog auf `MatDialog`, lazy über `core/auth/elevate-dialog-loader.ts` (`ELEVATE_DIALOG_LOADER`, Muster wie `LOCALE_LOADER`); `AuthService` besitzt das geteilte Erhöhungs-Promise, die `Retry-After`-Sperre (`elevateLock`) und die Öffnungsfolge `openSeq` (kein Doppel-Öffnen, Elena S1); `app.ts` rendert nur `<app-shell/>`. `mat-dialog-title` → `aria-labelledby`, `ariaDescribedBy` `el-desc`, `autoFocus` aufs Passwort, `restoreFocus`.
    - `shared/confirm-dialog/` (`ConfirmService.ask` → `Promise<boolean>`, lazy): Namenseingabe exakt (Groß-/Kleinschreibung), Vorschau `POST /containers/<id>/stop|restart` als Text in `<pre><code>` + `previewNote`, Audit-Hinweis; Container Stop/Neustart mit Bestätigung, Start ohne; Ladefehler → `errors.unknown`, kein API-Aufruf.
    - `api.service`: Container-ID per `encodeURIComponent`; `auth.interceptor`: `isPublicApi` trifft volle Pfade exakt oder als Unterpfad (Elena N1).
    - CSP: `ngCspNonce="__CSP_NONCE__"` an `<app-root>` und Produktion `inlineCritical: false` gesetzt.
    - i18n (Jelena): 179 Schlüssel; neu `confirm.stopPreviewNote`, `confirm.restartPreviewNote`; `confirm.audit` umformuliert; gestrichen `shell.elevation.requestAria`/`endAria`, `elevate.ariaDialog`.
    - Bundle: initial 341,40 → 296,70 kB roh, 91,04 → 79,86 kB Transfer; Lazy-Chunks `elevate-dialog` 1,56 kB, `confirm-dialog` 1,29 kB gzip, Material/CDK geteilt 17,75 kB.
    - Gate: `ng build` grün, `ng test` 124/124 (vorher 92). Elena: Schritt 5 **freigegeben**, `isOwnApi`-Fix freigegeben.
    - Abweichung Standard: `devteam:angular-standards` §5 nennt noch `mat.define-theme`, aktuelle Material-Doku (context7) nutzt `mat.theme` → per `/devteam:standards-refresh angular` nachziehen.
  - ⏳ Offen aus Schritt 5:
    - S1, Request-Grenzen und `closeOnNavigation` im Produktionsbrowser geprüft (Ergebnisse unten). Die direkte Prüfung von `dist/index.html` war durch Berechtigungen blockiert.
    - ✅ `npm audit --package-lock-only --omit=dev`: 0 gemeldete Schwachstellen in den Produktionsabhängigkeiten.
    - ✅ Fehlertext der Container-Seite wird vom nächsten 5-s-Refresh gelöscht → dauerhafte `role="alert"`-Region (Schritt 6)
  - ⏳ Offen aus Schritt 4:
    - ✅ Main-Chunk +~5 kB gzip durch Signal Forms im Elevate-Dialog → Dialog lazy (Schritt 5)
    - Setup-Passwort „mindestens 12 Zeichen“ nur im Backend (422) geprüft → optional `minLength(12)` im Schema mit eigenem Key
    - Model-Leeren braucht `reset()`, damit das DOM mitzieht (beobachtet, nicht dokumentiert) → bei Angular-Updates prüfen
    - Weitere Sprachdateien müssen denselben Key-Satz haben (derzeit nur `de.json`)
  - ⏳ Offen aus Schritt 3 (i18n):
    - ✅ `shell.elevation.requestAria`/`endAria` und `elevate.ariaDialog` gestrichen (Schritt 5, Jelena)
    - ✅ Elevate-Dialog bei 401: eigener Schlüssel `elevate.invalidPassword` (Schritt 4, Jelena abgenommen)
    - `login.subtitle` jetzt sichtbar; kleine Kompositionen (`tiles.net.title` · total, `setup.sudoHelp` + `sudoNote`) → Jelena/Isabel kurz prüfen
    - ✅ Einheiten-Suffixe (`%`, `MB`, `↓`/`↑`) noch im Code → Pipes (Schritt 7)
  - ✅ Vor Frontend-PR: Elena-Review des `isOwnApi`-Fixes (Schritt 1) – freigegeben (Schritt 5)
  - ✅ Schritt 6 – MonitorService (`280a997`, Fix `460f621`): `core/monitor/monitor.service.ts` + `ring-buffer.ts`, `core/api/{types,resources}.ts`, `AuthService.probe()` (`/api/auth/me`). Details: `FRONTEND.md` §2/§3.
    - API: `start(opts)` gibt ein Abo mit eigenem `stop()` zurück (kein globales `stop()`, `every` 1–60, kleinstes gewinnt); Signal `staticInfo`; `reset()` per `effect` bei Logout/Benutzerwechsel (behält `expired`/`revoked` für den Login-Hinweis); `isFrame()` verwirft ungültige Bilder.
    - Zustände: versteckter Tab → `idle`; Fehler bei CONNECTING → `reconnecting` (Browser-Retry, `retry: 3000`); Fehler bei CLOSED → `probe()`: 401 → `expired`, 200 → `unavailable` (z. B. `too_many_streams`, keine Schleife, Rückkehr in den Tab = ein Versuch), Netz/5xx/429 → Backoff 3–30 s; `expired`/`revoked` → Daten leeren, `/login`, kein Reconnect.
    - Dashboard: genau ein Stream, disks/summary per `httpResource` alle 30 s nur bei sichtbarem Tab, **keine** Requests mehr auf `/api/system/metrics|info`; `aria-live="polite"` nur für den Statustext.
    - Container-Seite: Liste `httpResource` alle 5 s (nur sichtbar), Stats je Container laufend anzeigen, offene Messrunde bei Listen-Refresh fortsetzen; dauerhafte `role="alert"`-Region (Aktionsfehler bis erfolgreiche Folgeaktion oder „Meldung schließen“ `containers.dismissError`, Ladefehler bis erfolgreicher Refresh).
    - i18n (Jelena: ok): 180 Schlüssel; geändert `stream.ariaStatus`, `stream.hint.revoked`, `stream.state.connecting`/`reconnecting`, `errors.too_many_streams`.
    - Bundle initial 79,86 → 82,45 kB Transfer. Gate: `ng build` grün, `ng test` 155/155 (vorher 124).
    - Elena: `280a997` und Nachprüfung `460f621` **freigegeben** (S1/K1 behoben, keine neue Schwachstelle). K2 (je Tab alle ~3 s Reconnect bei Serverausfall, max. eine Verbindung pro Tab) akzeptiert, dokumentiert in `FRONTEND.md` §3.
  - ⏳ Offen aus Schritt 6:
    - ✅ Elena I3 in Schritt 8 erledigt. `isFrame()` prüft die von den Kacheln benötigten verschachtelten Daten.
    - Elena I1 (optional): `monitor.reset()` zusätzlich synchron in `Shell.logout()`
    - Elena I2 (Funktion, fail-safe): Benutzerwechsel ohne Navigation (z. B. Login in anderem Tab) lässt das Dashboard bis zur nächsten Navigation in `idle` ohne Stream
    - Elena I4 (vorbestehend, Bedienung, keine Lücke): 401 einer Anfrage der alten Sitzung nach neuem Login beendet die neue Sitzung clientseitig (Interceptor)
    - Login-Seite zeigt den Hinweis bei `expired`/`revoked` noch nicht an
    - Kein Retry-Button bei `unavailable` (nur Rückkehr in den Tab)
    - `en.json` fehlt (Key-Parität, siehe Schritt 4)
    - ✅ Desktop-Tabwechsel in Chromium unter Xvfb geprüft: Ausblenden schließt den Stream, Rückkehr öffnet genau einen.
    - ✅ Backend: `/api/system/metrics` und `/api/system/info` entfernt.
  - ✅ Schritt 7 – Pipes/Sparkline/Bar (`a29c04b`): Details `FRONTEND.md` §4/§7.
    - `shared/format/{units.ts,unit-pipes.ts}`: pure standalone Pipes `bytes`, `kib`, `bytesPerSec`, `pct` (nicht `percent` – Angulars `percent` rechnet ×100), `watt`, `uptime`. Faktor 1024, `Intl.NumberFormat` mit `LOCALE_ID`, Einheiten nur aus `de.json` über `{value}`; `null`/NaN/±Inf/negativ → `common.noValue` „–“; Rundung „1024,0 KiB“ springt in die nächste Einheit; höchstens PiB.
    - `shared/sparkline`: SVG-`path`, `computed` liest `MonitorService.historyVersion()`; `role="img"` + `aria-label` `common.historyAria`; NaN = Lücke. Noch nicht im Dashboard verwendet.
    - `shared/bar`: SVG-`<rect [attr.width]>`, `role="meter"` + `aria-value*`, `warnAt`/`badAt` → `.warn`/`.bad`; kein `style`-Attribut.
    - Dashboard/Container nutzen die Pipes (`fmt()`, `mb()`, `toFixed`, harte `%`/`W`/`↓↑` entfernt); Zahlen jetzt deutsch formatiert, Container-RAM mit automatischer Einheit.
    - i18n (Jelena): 196 Schlüssel; neue Gruppe `units.*` (`bytes.*`, `rate.*`, `percent`, `watt`, `duration.*` – umbenannt von `dashboard.uptime.*`), `common.historyAria`, `tiles.net.rates`. Geschütztes Leerzeichen zwischen Zahl und Einheit, IEC KiB/MiB/GiB/TiB/PiB, „Tg.“ statt „T“.
    - Gate: `ng build` grün, initial 82,45 → 82,69 kB Transfer; `ng test` 214/214 (vorher 155).
  - ⏳ Offen aus Schritt 7:
    - ✅ alte `.bar` + `[style.width.%]` durch `<app-bar>` ersetzt, `.bar`-Regeln entfernt, Sparkline in Kacheln (Schritt 8)
    - ✅ Netz-Pfeile `aria-hidden` + `tiles.net.ratesAria` in `.visually-hidden` (Schritt 8)
    - ✅ Load Average über neue Pipe `num` („Last 0,50 / 1,25 / 3,07“) (Schritt 8)
    - ✅ Geschützte Leerzeichen in den genannten Schlüsseln gesetzt und von Jelena geprüft (Schritt 8)
    - Pure Pipes reagieren auf Sprachwechsel erst beim nächsten Wert (heute irrelevant, nur `de`)
  - ✅ Schritt 8 – Kacheln (`ad65790`, 2026-11-26). Produktionsbuild erfolgreich, 280/280 Tests in 20 Dateien. Initial 309,36 kB roh und 83,32 kB geschätzter Transfer, Lazy-Chunk `dashboard` 10,18 kB geschätzter Transfer.
    - Kilian hat sechs Standalone-Kacheln mit Signal-Inputs umgesetzt. Das Dashboard bündelt Kopfzeile, SSE und 30-s-Ressourcen. Die Pipes `num` und `linkSpeed` formatieren Load Average und Link-Geschwindigkeiten.
    - Isabels Review führte zum CPU-Detailschalter für Tastatur und Touch, zu sichtbaren Sockel-IDs, einer beschrifteten Empfangskurve und einem sichtbaren Hinweis bei RAPL-Gesamtmessung. Jelenas Textreview ist eingearbeitet. Die Schlüssel `tiles.net.ratesAria` und `tiles.disks.usageAria` beschreiben gesendete Raten und die Belegung je Mount. `de.json` enthält 204 Schlüssel.
    - Elena hat Schritte 7 und 8 statisch geprüft. I3 ist erledigt. `isFrame()` prüft Pflichtfelder einschließlich `t`/`dt`, verschachtelte Strukturen, Zahlen und optionale Felder. Obergrenzen greifen für SSE-Text, Arrays und Zeichenketten. Unbekannte Energiequelltypen und `null` führen zur Ablehnung des Frames. CPU-Werte über 100 bleiben bei Unstimmigkeiten der Kernel-Zähler zulässig.
  - ✅ Schritt 9 – Container-Seite (`1451eef`): sichtbarer Ladestatus bis zur ersten Antwort. Danach zeigt die Seite Einträge, den Leerzustand oder die bestehende Fehlermeldung. Gate: `ng build` grün, `ng test` 281/281.
  - ✅ Schritt 10 – Dokumentation: Frontend-Stand, Container-Zustände und ausstehende Abnahme in `FRONTEND.md` abgeglichen.
  - ✅ Statischer Abschlussreview durch Elena bis `e1babed`: kein neuer Freigabeblocker in den geprüften Quellpfaden für CSRF, Elevate, Docker-Autorisierung und CSP.
  - ✅ Chromium-Kurztest am Produktionsbuild über lokal gebautes `dockpitd` mit Helper-/Docker-Testdoppeln: Login/Logout, CSP ohne Verletzung, Stil-Nonces und Wechsel je Reload, Elevate einschließlich Autofokus und Fokusrückgabe, CSRF und Passwort im API-Request, ein Dashboard-SSE-Stream, Schließen beim Routenwechsel und Container-Leerzustand. Chromium meldete Hinweise zu den von ihm nicht erkannten `Permissions-Policy`-Direktiven `ambient-light-sensor` und `battery`.
  - ✅ Erweiterter Chromium-Test am Produktionsbuild über `dockpitd`: Ein echter TCP-Abbruch führt zu `reconnecting`, genau einem neuen Stream und anschließend `live`. Synthetische `visibilitychange`-Ereignisse schließen den Stream bei ausgeblendetem Dokument und öffnen beim Einblenden genau einen Stream. Tab und Umschalt+Tab bleiben im Elevate-Dialog, Escape schließt ihn und gibt den Fokus zurück. Bei blockiertem Elevate-Chunk bleibt der Dialog geschlossen, die Aktion unterbleibt und Logout funktioniert. Ein serverseitiger SSE-Widerruf nach Logout in einem anderen Browser-Tab leitet zum Login weiter und schließt alle SSE-Verbindungen.
  - ✅ Letztes Gate: Produktionsbuild erfolgreich, 281/281 Tests, initial 83,27 kB geschätzter Transfer.
  - ✅ Weitere Produktionsbrowser-Prüfungen: In Chromium unter Xvfb schließt ein nativer Tabwechsel den Stream und die Rückkehr öffnet genau einen. Bei etwa 700 ms verzögertem Lazy-Chunk und wiederholtem Klick öffnet sich genau ein Elevate-Dialog. Das Elevate-Testpasswort erscheint ausschließlich im Body des Elevate-Requests. Der CSRF-Header erschien auf zwei eigenen API-Requests und fehlte in allen 14 beobachteten Nicht-API-Requests. Browser-Zurück schließt die ausstehende Restart-Bestätigung, gibt den Aktionsknopf frei und löst keinen Container-Request zur Änderung aus.
  - ✅ Container-Regression behoben (`b1ab786`): `names: null` verwendet die Container-ID, `ports: null` lässt die Port-Spalte leer. Im Produktionsbrowser blieb die Zeile bei einem vorübergehenden Docker-Listenfehler bedienbar und der Fehler verschwand beim nächsten erfolgreichen Poll. Produktionsbuild grün, 282/282 Tests, initial 83,28 kB geschätzter Transfer.
  - ⏳ Bundle-Regression eingrenzen (Finn/Kilian): Der initiale Transfer stieg von etwa 83,3 kB (`b1ab786`) auf 93,62 kB (`main` `d38c84c`). Die Ursache liegt zwischen diesen Ständen und ist nicht eingegrenzt. Aktueller Stand mit `feature/container-edit-page`: 346,23 kB roh / 93,94 kB übertragen, ohne Budget-Warnung.
  - ⏳ Performance gemäß `FRONTEND.md` §9: Die Messung im lokalen Chromium/Xvfb-Aufbau hat die Ziele für Reload und gesamte Browser-CPU verfehlt. Die CPU-Anzeige aktualisierte sich im 1-Sekunden-Takt. Messaufbau und Werte stehen in `FRONTEND.md`.
  - ⏳ Offen, ohne festen Schritt (nächste passende Gelegenheit):
    - ✅ `login`/`setup` ohne direkten `HttpClient` → `SetupService` (Schritt 4)
    - ✅ `api.service`: Container-ID mit `encodeURIComponent` (Schritt 5)
    - ✅ `ngCspNonce="__CSP_NONCE__"` an `<app-root>` in `index.html` (Schritt 5)
    - Shell später ggf. als Layout-Route statt fest in `app.ts`
    - Design-Briefing (Hinweis Isabel, 2026-11-28): `styles.scss` nutzt noch `system-ui` und `--r-sm`/`--r-md` statt DM Sans und `--r-lg` 22px → angleichen (Isabel/Kilian). Teilweise erledigt: `--r-lg` 22px existiert seit `1ec4ee9` (bisher nur im Edit-Dialog genutzt). DM Sans fehlt noch → eigener globaler Schritt, Bundle-Größe mit Finn prüfen.
  - ⏳ Eigener Schritt, später (User): `.github/dependabot.yml` (npm + GitHub Actions) fehlt – über `/devteam:deps-update`, eigener Commit/PR

## Frontend – Dashboard-Anpassung nach VM-Test

- Responsive, höhenunabhängige Kachelspalten bis 1980 px. Die Hauptnavigation steht oben und markiert die aktive Seite. Das Schloss in der Kopfleiste schaltet das Anordnen ein und aus. Die Reihenfolge wird im Browser gespeichert und kann per Tastatur geändert werden.
- CPU: Gesamtlast als Balken, aufklappbare Aufschlüsselung nach Benutzer, System, E/A-Wartezeit und Steal. Erkannte P-Kerne gruppieren ihre HT-Threads mit getrennten Lastwerten. E-Kerne und logische CPUs ohne bestätigten Kerntyp erscheinen einzeln. RAM und Swap erhalten Ringdiagramme mit Zahlenlegenden.
- Mainboard und Firmware aus optionalen DMI-Daten. CPU- und Mainboard-Kacheln zeigen verfügbare Temperatur- und Leistungsdaten. Laufwerke zeigen ganze Geräte mit SMART-Status, Temperatur, Kapazität und direkt zuordenbarer Dateisystembelegung.
  - ✅ CPU-Temperatur auf AMD vor Ryzen (Familien 10h–16h, z. B. A6-6310): `k10temp` liefert `temp1` ohne Label und zählt jetzt als CPU-Sensor (gefunden auf echter Hardware, Acer EA70_BE, 2026-11-28). Ohne Super-I/O-Sensor (dort per `sensors-detect` bestätigt) zeigt die Mainboard-Kachel die ACPI-Thermalzone als „Systemtemperatur (ACPI)“ (`temperatures.acpiC`, Entscheidung Nutzer 2026-11-28); ein echter `boardC`-Sensor hat Vorrang. Die Zeile „Mainboard-Leistung“ erscheint nur noch mit Quelle.
  - ✅ CPU-Leistung auf AMD Familie 15h/16h ohne RAPL: Die CPU-Kachel zeigt die hwmon-Quelle `fam15h_power` (`power1_average`, Schätzung der CPU) als „CPU-Leistung (geschätzt)“, wenn keine RAPL-Paketquelle da ist. RAPL hat Vorrang.
- Dashboard-Containerkachel mit Namen, Status und Filter für laufende Container. Die separate Container-Seite bietet Suche, Ressourcenwerte und aufklappbare Ports und Metadaten. Container-Erstellung, Compose und Image-Updates folgen mit eigenen API- und Berechtigungsverträgen.

## Freigabe-Review vor PR nach `main` (Elena, 2026-11-26) ✅ mit Auflagen erfüllt
- Urteil: Freigabe mit Auflagen, keine Blocker. SMART-Operation entspricht dem festen Katalog (keine Parameter, feste Argumentliste, Whitelist + Lstat, nur lesend, ohne Erhöhung/Audit wie `/v1/power`). Frontend seit `57fb1d2` ohne Befunde.
- M1 ✅ Katalog „Helper-Operationen (Unix-Socket)“ in `API.md` (Lars; Capabilities gegen Kernel-Quelle master geprüft)
- M2 ✅ Bereichsmischung in `d9bbd02` (Backend + Packaging + Frontend) vom User als Ausnahme genehmigt, im PR vermerkt
- M3 ✅ Tests `104bc1a` (Whitelist, Peer-Credentials, FuzzParseReading ~2,4 Mio. Läufe)
- M4 ✅ `govulncheck ./...`: No vulnerabilities found (vom User ausgeführt)
- Spätere Punkte K1–K6: siehe „Packaging/Helper-Härtung“

## Packaging/Helper-Härtung ⏳ (nach dem Frontend; Lars, Review Elena)
- Setup-Code nicht mehr ins Journal/apt-Log – nur `/run/dockpit/setup-code` (0600) + Hinweis auf `dockpit-helper setup-info`
- Beide Units sind gehärtet. Für Upgrades auf Debian 12/13 bleiben die Paketpfade unter `/lib/systemd/system` erhalten. Laufzeittest auf Debian steht aus. Für die Helper-Unit liegt nur die Bestätigung der Debian-13-VM-Abnahme vom 2026-11-28 vor, ohne Messprotokoll (R2 in 0.5). Debian 12 und die `dockpitd`-Unit sind zur Laufzeit nicht geprüft.
- Helper-Unit: `/home` schreibgeschützt eingeblendet (`ProtectHome=tmpfs`, `BindReadOnlyPaths=-/home`, `RequiresMountsFor=/home`, seit `2b50020`). Kommentar zu fehlendem `PrivatePIDs=`/`ProtectProc=` und `ProcSubset=pid` (`91315ee`). `/home` steht seit `1ee7fa5` in der Standard-Policy.
- Helper: PAM-Semaphore, eigenes Rate-Limit und eigenes Audit; RAPL-Werte cachen/runden (PLATYPUS)
- Maintainer-Skripte: `deb-systemd-helper`, `adduser --system`, `$SUDO_USER` nur bei Erstinstallation; `/usr/bin/passwd` mit `--`; lintian sauber
- Unit-Flags `-cookie-secure` / `-trusted-proxies` in `/etc/default/dockpit` prüfen
- Helper-Unit für die Container-Bearbeitung: `StateDirectory=dockpit-helper` + `StateDirectoryMode=0700` (ohne → `apply` aus), dazu `EnvironmentFile`/`DOCKPIT_HELPER_ARGS` mit `-reserved-ports` und die `/home`-Änderung aus Spec §8
- Review am 27.11.2026: Elena hat die Korrekturen an Setup, PAM-Helper und Rate-Limit statisch nachgeprüft und den vorgesehenen Betrieb im vertrauenswürdigen Netz statisch freigegeben. Bei Lesefehlern der Gruppendatei bleibt das Setup geschlossen. Der Helper begrenzt HTTP-Anfragen, weist zusätzliche JSON-Daten zurück und verlangt für seinen Socket ein root-eigenes Verzeichnis direkt unter `/run`. Rate-Limit-Tickets ändern nur die von ihnen reservierten Einträge.
- Lokal geprüft: `gofmt`, `go vet`, Go-Tests einschließlich Race-Detector, `govulncheck` ohne Funde, Angular-Produktionsbuild, 289/289 Angular-Tests, npm-Produktionsaudit ohne Funde, Zizmor ohne gemeldeten Befund ab mittlerer Schwere und ShellCheck für die Paketskripte.
- Chromium-Smoke-Test mit aktuellem Produktionsbuild und Helper-/Docker-Testdoppeln bestanden. Geprüft wurden Anmeldung, Verwaltungszugriff, Abmeldung, CSP, Dashboard-Requests und SSE sowie Layout bei Desktop- und Mobilbreite. Die frühere Debian-VM-Abnahme mit beobachteten 0–1 % Browser-CPU gilt für den damaligen Stand.
- Lokales amd64-Testpaket `0.2.3+review.1` auf Ubuntu 24.04 gebaut. Architektur, Version, Unit-Pfade, Paketdateien und glibc-Symbolanforderung des Helpers bis `GLIBC_2.34` geprüft. `systemd-analyze security --offline=yes` unter systemd 255 ergab 4,5 für `dockpit-helper` und 1,3 für `dockpitd`.
- Lintian auf dem Testpaket ohne Fehler. Zwei Warnungen wegen fehlender Manpages bleiben. Das Paket enthält Lizenzhinweis und Changelog. Der Helper ist als PIE gebaut. Der statische Go-Webdienst hat einen gezielten Lintian-Override.
- Vor dem Release auf Debian 12/13 prüfen: Neuinstallation und Upgrade vom bisherigen Paket, Start beider Dienste, Setup-Code und Kontoanlage, echte PAM-Anmeldung, Verwaltungszugriff und Dashboard. Paketentfernung und Purge stehen ebenfalls aus. In der Review-Sitzung war keine Debian-VM erreichbar.
- SMART-Helper (`GET /v1/drives/smart`, Spec in `API.md`), offene Punkte aus Elenas Review:
  - K1 Helper-Unit härten: `CapabilityBoundingSet=` mit `CAP_SYS_RAWIO` (SATA) + `CAP_SYS_ADMIN` (NVMe), `DevicePolicy=closed` + `DeviceAllow=block-sd r`, `block-blkext r`, `char-nvme r`, `RestrictAddressFamilies=AF_UNIX AF_NETLINK`; `systemd-analyze security` festhalten; VM-Test mit SATA und NVMe
  - K2 `smartmontools` von `Depends` nach `Recommends` (zieht sonst den `smartd`-Daemon mit), Hinweis in `INSTALL.md`
  - K3–K6 umgesetzt und lokal mit dem Go-Gate geprüft. Helper-Fehler werden gedrosselt protokolliert. SMART filtert vor dem Gerätelimit, übernimmt Teilergebnisse innerhalb des Scan-Budgets und überspringt bereits hängende Geräte. Die Helper-Geräteerkennung liest keine hwmon-Temperaturen.
  - Standard: `linux-standards` §4 um `CAP_SYS_ADMIN` für NVMe ergänzen (`/devteam:standards-refresh linux`)
  - Die Blockgerät-Prüfung in `drivesmart` ist als `isBlockDevice` isoliert. Die Tests prüfen die Ablehnung regulärer Dateien und Symlinks. Echte SATA-/NVMe-Geräte bleiben Teil der Hardwareprüfung.
  - Regel-Konflikt: `.claude/rules/linux.md` verlangt Erhöhung + Audit für *jede* Helper-Operation, `linux-standards` §1 nur für ändernde → Regeldatei auf „jede ändernde Operation“ präzisieren (User-Entscheidung)

## 0.3 – Benutzer & Gruppen
- Anlegen, ändern, löschen, Gruppenzugehörigkeit, Passwort setzen (`useradd`, `usermod`, `chpasswd`)
- **Erhöhungs-Token vom Helper** (Verteidigung in der Tiefe, Design Lars):
  - ✅ `/v1/elevate` stellt für Docker-Lifecycle-Aktionen zufällige Token aus (Helper speichert SHA-256; 15 min gleitend / 60 min absolut; max. 4 je Benutzer, 64 gesamt)
  - `dockpitd` hält das Token nur serverseitig, jede ändernde Op schickt es mit; der Helper nimmt den Benutzer aus dem Token, nicht aus der Anfrage
  - Destruktive Ops zweistufig: `preview` → `confirmNonce` (2 min, einmalig) → `execute`; eigenes Helper-Audit
  - ✅ `/v1/elevate/drop` bei Logout und Abgabe

## 0.4 – SMB-Freigaben
- Freigaben als Include-Datei unter `/etc/samba/conf.d/`, Samba-Benutzer (`smbpasswd`), `testparm`-Validierung vor Reload

## Vor 0.5 – Docker-Proxy
- ✅ Docker-Proxy im Helper für Liste, Statistik, Start, Stopp und Neustart. `dockpitd` verwendet standardmäßig den Helper-Socket. Die Paket-Unit entfernt die Docker-Zusatzgruppe und sperrt den Standardsocket. Lifecycle-Aktionen brauchen eine vom Helper nach PAM ausgestellte Verwaltungsfreigabe und werden im Webdienst und Helper auditiert. Go-Prüfungen mit Race-Detector bestanden. Debian-Paketupgrade und Prüfung mit echtem Docker-Daemon stehen aus.
- Voraussetzung für neue Docker-Schreiboperationen: Direkten Socketzugriff des Webdienstes entfernen und die Schreiboperationen separat autorisieren, validieren und auditieren. Für Container-Erstellung und Compose muss die privilegierte Seite auch die Konfiguration prüfen, insbesondere Host-Mounts, Geräte und privilegierte Container. Eine Allowlist für Methoden und Pfade begrenzt diese Optionen im Request-Body nicht.

## 0.5 – Docker vertiefen
- ✅ Container-Übersicht mit Compose-Zuordnung, Netzwerk/IP/MAC, Image unter dem Namen, Version und CPU-Balken. CPU-Balken im Dashboard und in der Container-Übersicht wechseln bei 40 % auf Orange und bei 80 % auf Rot. Festplatten wechseln bei 60 % und 85 %. Das RAM-Diagramm zeigt freien Speicher grün und belegten Speicher orange, ab 80 % rot.
  - ✅ Versionsspalte der Container-Übersicht verbreitert (`0b4913c`, in `main` gemergt).
- ✅ Starten, Stoppen und Neustarten sind über das Menü am Initialen-Button erreichbar.
- ✅ Einzelcontainer bearbeiten, anlegen und entfernen (Phase C), siehe unten. Offen: Ein eigenes Container-Icon soll im Bearbeitungsdialog auswählbar werden. Beim Ersetzen eines Containers müssen Einstellungen, Daten und Wiederherstellung berücksichtigt werden.
- Offen: Compose-Stacks anlegen, importieren, bearbeiten, bereitstellen und entfernen.
- Reihenfolge nach Umsetzung der privilegierten Schreiboperationen und ihrer Konfigurationsprüfung: Zuerst Einzelcontainer aus der tatsächlichen Docker-Konfiguration bearbeiten und Compose-Container in den Editor ihres Stack-Dienstes führen. Vor einem Ersatz die geplanten Änderungen, Unterbrechung sowie Auswirkungen auf persistente Daten und die beschreibbare Container-Schicht anzeigen, per Namenseingabe bestätigen und eine Wiederherstellung bei Startfehler vorsehen. Danach Einzelcontainer mit demselben Formular anlegen und den Compose-YAML-Editor um Dateiimport, Validierung, Vorschau, Speichern und Bereitstellen ergänzen.
- ⏳ Einzelcontainer bearbeiten – Spezifikation `docs/specs/container-edit.md` (Lars), von Elena am 2026-11-27 mit Bedingungen freigegeben (C1–C3 eingearbeitet), Lücken in `fc88460` geschlossen (§13). Kernentscheidungen: eigenes `EditSpec` statt Durchreichen von Docker-JSON; Policy im Helper mit harten Verboten und root-eigener `/etc/dockpit/container-policy.json`; Bind-Wurzeln `/srv`, `/mnt`, `/media`, unter `/home` nur das eigene Home des handelnden Admins (mit Unit-Änderung); Ersatz mit Journal und Rollback; Docker-API ≥ 1.44, ältere Daemons (Debian 12 `docker.io` 20.10) → `edit_unsupported`.
  - ✅ Phase 1 (`1414973`, Gregor, von Elena freigegeben): Prüfkern `dockeredit` in reinem Go – `EditSpec`-Dekodierung, Policy-Loader, Normalisierung des Inspect-Ergebnisses, Create-Body, Prüfung von Binds, vertrauenswürdigen Pfaden, `mountinfo` und Geräten; Unit- und Fuzz-Tests.
  - ✅ Phase 2a (Gregor, von Elena freigegeben): Helper-Operationen edit inspect/preview mit Nonce, Grenzen und Audit; F6-Prüfungen auf dem Bestandscontainer. Echte, anonymisierte Fixtures von Docker 29.10/API 1.57 (G15 erledigt). G12 für Docker 29 bestätigt: Standardmenge mit 28+ `MaskedPaths`, `thermal_throttle` optional. M5: Lifecycle im Helper/Proxy nur mit voller Container-ID, `dockpitd` löst Namen und eindeutige Präfixe ab 12 Zeichen auf.
  - ✅ Phase 2b (`9e5f398`, Gregor, von Elena freigegeben): `apply` als Job im Helper (Freigabe vor Nonce, alle Prüfungen aus §6.1 wiederholt, Plan-Digest gegen `preview` → `409 conflict`), absturzsicheres Journal unter `-state-dir` (Standard `/var/lib/dockpit-helper/edit-journal/<volle-id>.json`, `0700`/`0600`, `os.Root`, strikter Parser, fail closed), Recovery beim Start und alle 6 h (ohne Docker jede Minute), Rollback ab `check_old`, Wiederholung mit `force=false`, Sperre `edit_in_progress` nach voller ID auch für start/stop/restart (`409`, Audit `locked`), Aufräumen der Sicherungen nach 7 Tagen (5-min-Budget, max. 1024 Einträge), Operation `status`. Abweichungen und Elenas Entscheidungen: Spec §13.1.
  - ✅ N-1 aus dem Review 2b (Backend, Branch `feature/edit-release-hardening`, Commit `e08b962`): Ein durch Budget-Ende oder Shutdown abgebrochener Aufräumlauf zählt und auditiert keinen Fehlschlag. Elena: Freigabe mit Hinweisen.
    - ✅ M2-1/M2-2 (Befunde aus Elenas Review zu N-1, Commit `628a435`): Bei erschöpftem Budget eine Warnung pro Lauf mit `deferred` und `reason`. Ein gestartetes `ContainerRemove` läuft vom Budget entkoppelt (`WithoutCancel` + 30 s) und wird immer auditiert; N-1 gilt nur noch für die lesenden Prüfungen. Elena: Freigabe.
  - ⏳ Offen aus dem Review 2b: N-2 Restfenster zwischen `check_old` und `remove_new` (akzeptiertes Restrisiko, nur beobachten).
  - ✅ N1 aus dem Review 2a (Backend, Branch `feature/edit-release-hardening`, Commit `b8121f7`, Spezifikation Lars, Umsetzung Gregor): C2 in `host_linux.go` vergleicht den Root-Mount-Schlüssel (ID, Major:Minor, Root des obersten `/`-Eintrags) statt `reflect.DeepEqual` über die ganze `mountinfo`. Bei Abweichung genau eine Wiederholung (100 ms, abbrechbar), dabei wird die PID neu gelesen. Kein `ns/mnt` (bräuchte `CAP_SYS_PTRACE`), Unit unverändert. Elena: Freigabe mit Hinweisen.
  - ⏳ Offen aus dem Review N1 (Elena, 2026-11-28):
    - H1-1 (LOW, schon vorher vorhanden): PID-Race zwischen `dockerdPID` und dem Lesen der `mountinfo` in `host_linux.go`; optional per `pidfd` oder erneutem `SO_PEERCRED` absichern.
    - ✅ H1-2 (INFO, Packaging, Lars, Branch `feature/policy-home-default`, Commit `91315ee`): Die Helper-Unit erklärt im Kommentar, warum `PrivatePIDs=` und `ProtectProc=` fehlen (C2 liest `/proc/1/mountinfo`) und warum `ProcSubset=pid` nicht gesetzt ist (es würde `/proc/net` verdecken).
  - ⏳ Offen aus dem Review 2a: N2 macvlan/ipvlan: aktuelle Endpoint-MAC standardmäßig als Preview-Anpassung übernehmen, vom Benutzer entfernbar (DHCP-Reservierungen).
  - ✅ N3 VM-Checkliste (dockerd-PID direkt und mit Socket-Aktivierung, C2, `/proc/net`, Interface-Adressen): mit der Debian-VM-Abnahme vom Nutzer bestätigt (2026-11-28).
  - ✅ Phase 3 (`ca8fc1b`, Gregor, von Elena freigegeben): Öffentliche Edit-Routen in `dockpitd` implementiert und in `API.md` dokumentiert. Verwaltungszugriff, CSRF, Namensbestätigung, Fehlerabbildung und Audit sind verdrahtet. VM-Tests folgen (Lesbarkeit von `mountinfo`, `ProtectHome=tmpfs`, `systemd-analyze security` gegen Basiswert 4,5).
  - ✅ Debian-Testpaket gebaut (`2b50020`). Helper-Unit mit persistentem Zustand (0700), separaten Helper-Flags und gehärtetem `/home`-Zugriff. Standard-Policy für `/srv`, `/mnt`, `/media`, getrennte Beispiel-Policy und Hinweise in `INSTALL.md`. Offline-Härtungswert 4,5.
  - ✅ Frontend (`edf6d4d`): „Bearbeiten“ für Einzelcontainer. Image und EditSpec ändern, Auswirkungen und maskierte Änderungen prüfen, Namen bestätigen und Job-Ergebnis einschließlich automatischem Rollback anzeigen.
  - ✅ Fehler aus Debian-Test behoben: Mountinfo akzeptiert Docker-Netzwerk-Namespaces (`nsfs`, `net:[…]`) im Wurzelfeld. Bind-Quellen auf `nsfs` bleiben gesperrt.
  - ✅ Debian-VM-Abnahme vom Nutzer bestätigt (2026-11-28, Stand `main` 58d283a): korrigiertes Testpaket installiert, gehärtete Helper-Unit mit `/home`-Zugriff gestartet (laut Nutzer zur Laufzeit geprüft, ohne festgehaltenes Protokoll der Prüfpunkte aus Spec §8 und ohne Laufzeitwert von `systemd-analyze security`, siehe R2 unten; Debian 12 nicht geprüft), Vorschau, Apply und erzwungener Rollback an einem separaten Einzelcontainer bestanden. Rückmeldung zur Bedienbarkeit des Edit-Dialogs siehe Layout-Eintrag unten.
  - ✅ `/home` in der Standard-Policy aktiviert (Packaging, Branch `feature/policy-home-default`, Spezifikation Lars, Review Elena 2026-11-28: Freigabe mit Auflagen). Die ausgelieferte `container-policy.json` und die Beispieldatei enthalten `/home` in `bindRoots` (`1ee7fa5`). `INSTALL.md` beschreibt die Regeln für Bind-Quellen unter `/home` und das Conffile-Upgrade (`811169d`). `d0652bd` korrigiert die Anleitung: keine Aussage „standardmäßig nur lesend“, Beispieldatei nie als Ganzes kopieren, Hinweis auf `--force-confold` mit `grep`-Prüfbefehl. Unit-Kommentar zu H1-2 in `91315ee`. Backend-Branch `feature/defaultpolicy-test-baseline` (`8cedc0a`): `DefaultPolicy` ist nur Testbasis und kein Fallback, das Test-Fixture enthält `/home`. Vor dem Merge erfüllt: Aufteilung nach Bereichen und INSTALL-Korrektur. Auflage 6 erfüllt: Zwischen Unit-Änderung (`2b50020`) und Policy liegt kein Tag.
    - ⏳ Offen vor dem Release-Tag:
      - R2 (Lars, VM): Protokoll der Debian-13-Prüfung nachtragen. `nsenter -t <helper-pid> -m ls /home` zeigt die Heimatverzeichnisse einschließlich Untermount, `ls -A /root` ist leer, Schreiben scheitert mit `EROFS` auch auf dem Untermount, `systemd-analyze security dockpit-helper` als Laufzeitwert vorher und nachher (Offline-Wert 4,5). Die Standard-Policy mit `/home` ist auf der VM noch nicht geprüft. Debian 12 prüfen oder in `INSTALL.md` „Teststatus“ weiter als „nicht geprüft“ führen.
      - ✅ R1 (Frontend, `readOnly`-Standard für neue Bind-Mounts unter `/home/`): im Branch `feature/container-edit-page` erledigt (`63dbcbd`).
    - Empfohlen:
      - L2 (Gregor): Die Schreibwarnung der Vorschau auch für `local`-Volumes zeigen, deren Bind-`device` unter `/home` liegt.
      - I2: Ein Bind-Mount im eigenen Home kann als Alias auf andere Pfade dienen. Akzeptiertes Restrisiko, Härtung optional.
  - ✅ Netzwerkliste `GET /api/docker/networks` + `ip_requires_subnet` (Backend, Branch `feature/docker-networks-endpoint`, Umsetzung Gregor, Review Elena; Details `API.md`):
    - `c78c279` (`dockeredit`): Hat das Zielnetz kein Subnetz der Adressfamilie, meldet die Prüfung einer festen IP `ip_requires_subnet` statt des irreführenden `ip_outside_subnet`. Die Default-Netzwerke `bridge`, `host`, `none` und `default` ergeben auch bei Angabe per ID `network_unsupported`. Vorher kam die Default-`bridge` per ID durch (laut Elena Spec-Abweichung ohne Rechtegewinn).
    - `f753f06`: `GET /api/docker/networks` mit Session über die neue lesende Helper-Proxy-Operation `GET /networks`. Die Antwort ist auf `Name`, `Id`, `Driver`, `Scope`, `Internal`, `Attachable` und IPAM `Subnet`/`Gateway` projiziert.
    - `45d2cdc` (Elena A1): Gestreamtes Dekodieren über `internal/jsonlist`, höchstens 4096 Einträge (darüber `502`), Antwort ≤ 4 MiB, höchstens 16 IPAM-Einträge je Netz. `dockpitd` prüft dieselben Grenzen erneut.
    - Doku: `591832e` (Endpunkt, Helper-Operation, `ip_requires_subnet`), `3d664b9` (Review und Grenzen aus A1), `8f3b7d7` (Kommentar zum Speicherbedarf im Helper, Verhalten bei fehlerhaftem `IPAM.Config`).
    - Elena: Freigabe mit Auflagen. A1 nachgeprüft und erfüllt, A2 (Doku-Status) erledigt.
  - ⏳ Offen aus der Netzwerkliste:
    - INFO (Max/Lars): `docker_gwbridge` als vordefiniertes Netz behandeln? Notiert in `docs/specs/container-edit.md` §12.
    - Restrisiko Docker 29.0.0–29.0.3: Eine feste IP in einem Netz ohne vom Benutzer konfiguriertes Subnetz lehnt Docker ab, der Ersatz endet im Rollback.
    - Optional: Docker-Version auswerten und den Fall vor dem Apply melden.
  - ✅ P1 „Formular statt JSON“ (Branch `feature/container-edit-form`, Specs `docs/specs/container-edit-form.md`, Details `FRONTEND.md` §11): Design- und Text-Specs (`a515220`, `985a930`, `ec5ef9f`, `d737a8a`, `644103d`), `EditSpec`-Typen + `ContainerEditService` ohne `HttpClient` in der Komponente (`0639e14`), `shared/row-list` (`2adbc3d`), Mapper und Client-Validatoren mit Server-Pfadformat (`dc4b39f`), Formular für Grunddaten, Netzwerk, Mounts, Ports, Variablen, Labels, Geräte (`275748e`), „Erweitert“ als `@defer`-Chunk und JSON-Expertenmodus (`837aa39`), Tests Finn (`c22689d`), Review-Korrekturen Elena/Isabel/Jelena (`92f4b0b`).
    - Entscheidungen: Signal Forms auf einem Entwurfsmodell mit eingefrorenem Original; `null` = „Wert aus dem Image“, `[]` = ausdrücklich leer. Env-Werte kommen im Klartext aus `inspect` (hinter Verwaltungszugriff) und werden nur in der Anzeige maskiert, Passwortmanager per `autocomplete="new-password"` ausgeschlossen. JSON-Modus und `createBody` der Vorschau zeigen Env im Klartext (Elena I-2, Hilfetext sagt es). Labels, Command, Entrypoint und `healthcheck.test` unmaskiert (Elena I-3 akzeptiert: Geheimnisse gehören in Env). Reservierte Labels `com.docker.`/`io.dockpit.` in der Oberfläche gesperrt. Name änderbar, Bestätigung immer mit dem aktuellen Namen. Client-Prüfung nur Komfort, der Server entscheidet.
    - Gate: `ng build` grün, `ng test` 489/489. Bundle: main 317,45 → 335,21 kB roh (+~5 kB Transfer, geteilter Signal-Forms-Code + `@defer`-Laufzeit), Chunk `container-edit` 63,10 kB, `edit-advanced` 7,76 kB Transfer.
  - ⏳ Offen aus P1:
    - ✅ L-2 (Backend, Branch `feature/edit-label-removal-sensitive-adjustments`, Commit `7930e73`): Auch das **Entfernen** reservierter (`com.docker.`, `io.dockpit.`) → `label_reserved` und nicht freigegebener privilegierter Labels (`traefik.`, `caddy`, `ofelia.`, `com.centurylinklabs.watchtower.`, `diun.`, `docker-volume-backup.`) → `label_privileged` ist gesperrt, Pfad `labels.<key>`. Entscheidung Benutzer 2026-11-27: Variante Lars (Entfernen einer Auth-Middleware oder von `watchtower.enable=false` erhöht die Angriffsfläche). Dokumentiert in `API.md` und Spec §4.
    - ✅ Elena I-1 (Backend, Branch `feature/edit-label-removal-sensitive-adjustments`, Commit `7930e73`): `adjustments[]` in `inspect` und `preview` tragen `sensitive` nach derselben Regel wie `changes[].sensitive`.
    - ✅ Frontend-Folge zu L-2/I-1 (Kilian, Branch `feature/edit-form-sensitive-adjustments`, in `main` gemergt `aaf44e6`; Details `FRONTEND.md` §11):
      - I-1: Eigene Maskierungs-Regex entfernt. `adjustments[]` der Vorschau werden nur noch über das Server-Feld `sensitive` maskiert (`EditAdjustment.sensitive`).
      - L-2: Reservierte Labels (`com.docker.`, `io.dockpit.`) bleiben gesperrt. Privilegierte Präfixe werden nicht gesperrt, weil das Frontend `allowLabelPrefixes` nicht kennt. Stattdessen erscheint der Hinweis `edit.help.label.privileged`, nur wenn das Original ein solches Label hat.
      - Server-Befunde `label_reserved`/`label_privileged` zu entfernten oder umbenannten Zeilen erscheinen als Abschnittsfehler der Labels mit Schlüsselname (`edit.validation.label.reservedRemoved`/`privilegedRemoved`). Die Fehlerübersicht springt zu `el-labels`. Der Fehler verschwindet bei jeder Label-Änderung, auch beim Zurücksetzen. Der JSON-Modus zeigt weiter den allgemeinen Text ohne Schlüssel.
      - Jelena: Texte zu reservierten und privilegierten Labels angeglichen. 60 neue Tests, `ng test` 549/549. Elena: Freigabe; S-1 umgesetzt (Maskierung fail-closed: fehlendes `sensitive` maskiert).
    - Härtung (Frontend, heute nicht erreichbar): Label-Befunde anderer Codes ohne zugehörige Zeile ebenfalls an die Label-Liste hängen, statt sie zu verlieren.
    - JSON-Modus: Server-Befunde zu Labels ohne Schlüsselnamen (nur allgemeiner Text) → Schlüssel aus dem Pfad `labels.<key>` anzeigen.
    - ✅ Elena S-2 (Backend, Branch `feature/audit-adjustment-paths`, Commit `0b14205`): Audit-Ereignisse `preview` und `apply_start` (Helper-Journal und `dockpitd`-Audit, slog-JSON) enthalten `adjustment_paths` (nur Pfade serverseitiger Anpassungen, nie Werte; dedupliziert, max. 64 Einträge, je max. 1024 Byte UTF-8-sicher gekürzt) und `adjustments_dropped` (Anzahl über der Grenze). `dockpitd` begrenzt die Liste des Helpers erneut. Elena: Freigabe mit Auflagen.
    - ✅ Elena A1: Invariante an `Adjustment.Path` dokumentiert (nur Bezeichner, nie Werte).
    - ✅ Elena A2 (Backend, Branch `feature/audit-path-limits`, Commit `ae5507d`): `(*AuditEvent).Bound()` (`backend/internal/dockeredit/auditbound.go`) begrenzt jedes Edit-Audit-Ereignis zentral: `paths` dedupliziert, max. 256 Einträge, je max. 1024 Byte UTF-8-sicher gekürzt; `codes` dedupliziert, max. 256 Einträge, je max. 64 Byte; `values` nur für behaltene, ungekürzte, nicht sensible Pfade, je Wert max. 1024 Byte. Neue Zähler `paths_dropped` und `codes_dropped` (Helper-Journal und `dockpitd`-Audit); empfangene Zähler werden auf [0, 2^20] gesättigt. Der Helper begrenzt jedes zurückgegebene oder auditierte Ereignis (Preview, Apply, Job-Ereignisse, Inspect), `dockpitd` begrenzt erneut in der Audit-Senke `audit.Logger.Edit`. `adjustment_paths` unverändert max. 64. Elena: Freigabe mit Auflagen.
      - Nachtrag (A3, `286d948`): `codes` jetzt max. 128 statt 256 Einträge, Zeichen außerhalb von `[A-Za-z0-9_.:-]` werden zu `_`. Von Elena freigegeben.
    - ✅ Elena A3 (MEDIUM, Backend, Branch `feature/audit-line-limit`, Commit `286d948`): Die ganze kodierte Edit-Audit-Zeile ist ≤ 32 KiB (unter journald `LineMax` 48 KiB). Kürzungsreihenfolge `values` → `paths` → `adjustment_paths`, `codes` und skalare Felder entfallen nie. Neues Bool-Feld `truncated` im Helper-Journal, im `dockpitd`-Audit und im Envelope Helper → `dockpitd`. Wegen der Größe entfallene Einträge werden nicht gezählt (Werte seit `de2eb32` über `values_dropped`, siehe A3-2). Skalare Felder UTF-8-sicher begrenzt (Elena L-2): `operation`/`outcome` 32, `user`/`trigger_user`/`step` 64, IDs und `note` 128, `name`/`backup` 256, Image alt/neu 512 Byte. Zähler sättigen als Summe bei 2^20. Worst Case (maximale Skalare + 128 Codes): nur noch etwa ein Pfad mit vielen Escapes passt. Details `API.md` „Einzelcontainer bearbeiten“. Elena: Freigabe mit Auflagen (2026-11-28).
    - ✅ Elena A4 (LOW, Backend, im Commit `286d948`): `helperapi.(*Server).editAudit` begrenzt das Ereignis jetzt selbst, die Senke im Helper ist damit begrenzt. Elena: Freigabe mit Auflagen (2026-11-28).
    - ✅ Erledigt aus dem Review A3/A4 (Backend, Branch `feature/edit-release-hardening`, Commit `de2eb32`, Elena: Freigabe):
      - ✅ A3-2 (LOW): Zähler `values_dropped` für wegen der Größe entfallene auditierbare Werte (gekürzter Pfad, Zählerlimit, Zeilenbudget 32 KiB), nicht für zurückgehaltene sensible Werte. Auf [0, 2^20] geklemmt, idempotent; Envelope-Feld `ValuesDropped` Helper → `dockpitd`; in der Audit-Zeile nur bei > 0. Details `API.md` „Einzelcontainer bearbeiten“.
      - ✅ A3-5 (INFO): Überflüssiger Aufruf von `ev.Bound()` im Inspect-Handler von `helperapi` entfernt.
      - ✅ A3-6 (INFO): `slices.Contains` in der Schleife über die Befunde in `api/edit.go` durch ein Set ersetzt.
    - ⏳ Hinweis Elena I-2 (Lars/Standards, weiter offen): `linux-standards` um die Regel „Audit-Zeile kodiert ≤ 32 KiB < journald `LineMax`, Kürzung gezählt/markiert“ ergänzen → offen für `/devteam:standards-refresh linux`.
    - ✅ `govulncheck` ist installiert (`~/go/bin/govulncheck`, im Container wie Go selbst von Hand installiert, geht bei einem Neuaufbau des Images verloren). `govulncheck ./...` lief am 2026-11-27 auf `feature/audit-path-limits` ohne Funde.
    - Elena H-1: Präfixliste privilegierter Labels in `edit-form.ts` mit `PrivilegedLabelPrefixes` (`backend/internal/dockeredit/spec.go`) synchron halten.
    - Elena H-2: sehr lange Label-Schlüssel im Abschnittsfehler umbrechen (`overflow-wrap: anywhere`).
    - Elena-Hinweis zu L-2 (MEDIUM-LOW, Lars/Max entscheiden): Image-Wechsel umgeht die Label-Sperre indirekt. Container-Labels gleich dem alten Image-Label fallen aus der Spec (`normalize.go`); ein neues lokales Image ohne sie entfernt sie, eines mit `traefik.*` o. ä. fügt sie ungeprüft hinzu. Vorschlag: `checkSpec` vergleicht bei Image-Wechsel die geschützten Labels von altem und neuem Image → `label_reserved`/`label_privileged`, alternativ Warnung in der Vorschau.
    - Dependabot-Konfiguration fehlt: `.github/dependabot.yml` für `github-actions` und `npm` anlegen (Nutzer: später über `/devteam:deps-update`).
    - ⏳ Browserprüfung Finn (Playwright): teilweise erledigt. 44-px-Ziele und Vollbild auf Mobilbreite sind seit `083f6bf` in Headless-Chromium gemessen, seit `1ec4ee9` beide Größenmodi (44/32 px). Offen sind der Fokusring unter `forced-colors` und die zugeklappten Checkboxen (Mounts „Nur lesen“, Erweitert). Playwright-MCP braucht Chrome im Container, das dort fehlt.
    - Isabels optionaler Feinschliff (Spec „Abnahme“); Jelena optional: `edit.form.limits.shm.*` → `edit.form.runtime.shm.*`
    - `en.json` fehlt (projektweite i18n-Frage); Coverage-Provider `@vitest/coverage-v8` nicht installiert
    - ✅ Spec-Abweichung korrigiert: `noCopy`, `oomScoreAdj`, `ipcMode` sind im Go-Struct nicht vorhanden und in `docs/specs/container-edit.md` als nicht unterstützt markiert
  - ✅ Layout des Edit-Dialogs nach Nutzerfeedback zur VM-Abnahme (Frontend, Branch `feature/edit-dialog-layout`, Commit `083f6bf`, Spezifikation Isabel, Umsetzung Kilian; Details `FRONTEND.md` §11). Die Edit-Funktion war in Ordnung, bemängelt wurden doppeltes Scrollen und zu große Felder.
    - Genau ein Scroller (`.edit-body`), Kopf und Aktionsleiste fixiert, Desktop-Höhe `min(880px, 100dvh − 48px)`, Vollbild unter 600 px unverändert. JSON-Textarea wächst mit dem Inhalt.
    - Felder 44 px hoch über `form-field-density(-3)` nur im Dialog, Schrift 16 px (seit `1ec4ee9` durch das Modell nach Zeigegerät ersetzt, siehe unten). Spaltenraster für Ports, Labels und Mounts, Kartenansicht unter 600 px. Titel und JSON-Schalter in einer Zeile, Checkbox-Label ausgerichtet.
    - Budget `anyComponentStyle`: Warngrenze 4 → 6 kB, Fehlergrenze bleibt 8 kB (`container-edit.scss` 5,6 kB, nur im lazy Dialog-Chunk).
    - Gate: `ng build` ohne Warnung, `ng test` 553/553. Headless-Chromium gegen ein Mock-Backend (1280×800, 390×844): Surface `scrollTop` 0 nach 40 Wheel-Schritten, Felder 44 px.
  - ⏳ Offen aus dem Dialog-Layout:
    - Kopf auf Mobilgeräten 119 px statt höchstens 96 px, weil der Hinweis zum JSON-Modus dreizeilig umbricht → kürzere Copy (Jelena).
    - Zugeklappte Checkboxen (Mounts „Nur lesen“, Erweitert) und `forced-colors` im Browser prüfen (siehe Browserprüfung Finn oben). Seit `1ec4ee9` gehört dazu auch der zusätzliche Auswahlring des Netzwerkmodus unter `forced-colors`.
  - ✅ Apple-Stil im Edit-Dialog nach Nutzerfeedback (Frontend, Branch `feature/edit-dialog-apple-style`, Commit `1ec4ee9`, Spezifikation Isabel, Umsetzung Kilian; Details `FRONTEND.md` §11). Feedback: „Apple-Style wie alles andere, Inputfelder und Schriften zu groß, alles kleiner.“
    - Größen nach Zeigegerät über die Modus-Variablen `--ed-*`: Standard (Touch) 44 px Steuerhöhe und 16 px Feldtext. Kompakt nur unter `@media (pointer: fine) and (not (any-pointer: coarse))` mit 32 px und 13 px. Laptops mit Touchscreen bleiben bei 44 px. Alle Ziele ≥ 24 px (WCAG 2.5.8), Feld- und Buttonhöhe je Modus gleich.
    - Material-Overrides im neuen Partial `container-edit-theme.scss` (zweiter Eintrag in `styleUrls` von `ContainerEdit`, lazy mit dem Dialog-Chunk) für form-field, select, checkbox, slide-toggle, button-toggle und Buttons. Sie ersetzen `form-field-density(-3)`. Select-Panels über `MAT_SELECT_CONFIG` mit `overlayPanelClass` `edit-select-panel`, auch in Unterkomponenten und im `@defer`-Chunk „Erweitert“.
    - Typografie Titel 17/600, Abschnitte 15/600 (Touch 16), Labels 13/500 (Touch 15), Feldtext 13/20 (Touch 16/24), Hinweise 12/16 (Touch 13). Fließtextfarbe bleibt `--muted` (Teamlead). Buttons als Pille: Primär filled, Sekundär outlined, „+ hinzufügen“ tonal, Zeilenaktionen als Text-Buttons.
    - Ruherand `#5f6b7c` auf `--bg` (≥ 3:1, WCAG 1.4.11), Fokus 2 px `--accent` mit `--accent-glow`, Fehler `--bad` mit `--danger-glow`. row-list-Zeilen auf `--hover`, zugeklappte Zeilen ab 600 px auf einer Mittellinie. Netzwerkmodus unter 600 px als vertikale Liste nach iOS-Muster.
    - Neue Tokens in `styles.scss` ohne Wirkung auf den Rest: `--r-lg` 22px, `--accent-glow`, `--danger-glow`. Bestehende Tokens, Radien und Schrift unverändert.
    - Budget nicht angehoben, alle Stylesheets < 6 kB (`container-edit` 5,4 kB, Theme-Partial 4,8 kB, `row-list` 2,3 kB). Gate: `ng build` ohne Warnung, `ng test` 556/556, Headless-Chromium-Messung in beiden Modi.
  - ✅ Nutzerentscheidung (2026-11-28): Die Zielgrößen-Regel in `.claude/rules/angular.md` lautet jetzt „coarse ≥ 44 px (auch Touch-Laptops), fine ≥ 32 px nur unter `(pointer: fine) and (not (any-pointer: coarse))`, nie < 24 px“. Der Kompaktmodus des Edit-Dialogs entspricht damit der Regel. Die Regeldatei ist lokal (`.claude/` ist gitignored).
  - ✅ Bearbeitung als eigene Seite statt Dialog (Frontend, Branch `feature/container-edit-page`, Spezifikation Isabel, Umsetzung Kilian, Texte Jelena; Details `FRONTEND.md` §11, Spec `docs/specs/container-edit-form.md` §3):
    - `cc055df`: Lazy Route `/containers/:id/edit` mit `authGuard`, `canDeactivate` (`confirmLeave`) mit Leave-Dialog in `shared/leave-dialog`, `beforeunload`, Fokus auf die `h2`, Seitentitel über den `Title`-Service, Fehlerzustand bei `404` oder ungültiger ID. `EditAvailability` merkt sich `edit_unsupported` bis zum Neuladen der App. Bei Wechsel der Rechte oder des Benutzers wird der Entwurf verworfen.
    - ✅ `63dbcbd` (Elena R1 aus dem Review zu `/home`): Neue Bind-Mounts unter `/home/` stehen standardmäßig auf „Nur lesen“. Nur neue Zeilen, die Wahl des Nutzers bleibt, solange unberührt folgt das Kästchen dem Standard in beide Richtungen.
    - `a057c67`: Spalte 960 px (das Mount-Raster ab 880 px misst `app-row-list`), JSON-Schalter unter 600 px unter dem Titel, mobiles `scroll-padding`, Konturen ≥ 3:1, Abschnittsabstand `--space-5`, Safe Area.
    - `d6d1fa6`: Änderungsmarke in `row-list` unter `forced-colors`.
    - `03cd988` (A11y): Aktionsleiste opak unter `forced-colors` und `prefers-reduced-transparency`, Fokusregel für `h2`/`h3[tabindex=-1]`, Ring an der Fehlerübersicht, Ansage des Namens nach dem Laden über die vorhandene Live-Region, `prefers-reduced-motion` für die ganze Seite, „Verwerfen“ im Leave-Dialog destruktiv in `--bad` (Text in `--bg`, 5,3:1).
    - `0a66457` (Texte): `edit.leave.*`, neu `edit.leave.runningStay` „Hier bleiben“, `applyUncertain`/`jobMissing` ohne Verweis auf das „Audit-Log“.
    - Gate: `ng build` grün ohne Budget-Warnung, initial 346,23 kB roh / 93,94 kB übertragen (`main` `d38c84c`: 93,62 kB), `ng test` 582/582.
  - ⏳ Offen aus der Bearbeiten-Seite:
    - Sichtprüfung im Browser (Isabel): „Verwerfen“ in `--bad`, `forced-colors`, JSON-Schalter mobil.
    - Produktfrage an den Nutzer: eigene Protokoll-/Audit-Seite in der Oberfläche? Die Begriffe „Protokoll“ und „Audit-Log“ sind uneinheitlich (z. B. `confirm.audit`).
    - Optional: globale Gewichtung der `h2`, Radius `.card` auf `--r-lg`, `scroll-state` der Aktionsleiste, Sonderfall iOS-Tastatur, Umbau von `row-list` (Editor über die volle Breite).
  - ✅ Kompaktes Layout der Bearbeitungsseite (Frontend, Branch `feature/container-edit-compact`, Spezifikation Isabel, Umsetzung Kilian, Texte Jelena; Details `FRONTEND.md` §11, Spec `docs/specs/container-edit-form.md` §13). Nutzerfeedback: „alles zu groß, Felder zu breit, zu wenig Rand; wie lege ich eine eigene IP fest?“ (Referenz Unraid).
    - `d3386ed` Spec §13 (Isabel), `287efa1` und `322f8de` Texte (Jelena, `322f8de` final).
    - `b5471bd` Tokens, Dichte und Raster: Spalte 880 px, Kartenpolster `--ed-card-pb`/`--ed-card-px`, Label-Spalte 12rem rechtsbündig, Feldbreiten `.w-*`. Drei Dichtestufen: Handy 16 px Feldtext, Touch-Laptop 44 px / 14 px, Maus 32 px / 13 px. Drittes Stylesheet `container-edit-form.scss` wegen des 6-kB-Budgets.
    - `3081f53` `row-list`: Haarlinien, kompakte Zeilen, kein „0 / n“ mehr, neuer Modus `block`.
    - `b17f197` Ports: verwaister Hinweis und leeres Label behoben, Zeilen „Image-Ports“ und „Veröffentlichte Ports“.
    - `0d0930e` Netzwerk: offener Block je Netzwerk mit Name, IPv4, IPv6, MAC und Aliasen, Auto-Block bei `custom`, Hinweise zu `bridge`/`host`/`none`, „Eigenes Netzwerk verwenden“.
    - `2e88aca` Netzwerk-Auswahl über `GET /api/docker/networks` (Backend-Branch `feature/docker-networks-endpoint`): nur bearbeitbare Netze, ein unbekannter Name bleibt mit Hinweis erhalten, bei Ladefehler Freitext. Subnetz-Hinweis aus `ipam`. `ip_requires_subnet` → `edit.validation.network.noSubnet`.
    - Gate: `ng build` ohne Budget-Warnung, initial 93,88 kB übertragen, `ng test` 600/600.
  - ⏳ Offen aus dem kompakten Layout:
    - Sichtprüfung im Browser durch den Nutzer (im Container fehlt Chrome). Der Browser des Nutzers meldet vermutlich `any-pointer: coarse` und zeigt dann die Touch-Laptop-Stufe mit 44 px.
    - Optional: Vorprüfung „Adresse im Subnetz“ im Client.
    - Spec §13.7 Schritt 6: Labels und Geräte nach „Weitere Einstellungen“ verschieben.
- ✅ **Einzelcontainer anlegen + Duplizieren** (Phase A, Stand 2026-11-28, Branch `feature/container-create`; Spec `docs/specs/container-create.md`, Lars; Umsetzung Gregor/Kilian; Review Elena; Details `API.md` „Einzelcontainer anlegen“, `FRONTEND.md` §12, Formular `docs/specs/container-edit-form.md` §13.8):
  - Helper-Ops `docker.container.create.preview|apply` gegen leere Baseline, `checkSpec` mit Filter `exempt` (nur subtraktiv) und `removedLabels` (nur additiv); Journal `create-<jobId>.json` (v2, `kind=create`), Rollback nur des eigenen Containers (ID + Job-Label); Label-Sperre im Proxy fail closed; Image-ID vor/nach `create` (M-4, auch Bearbeiten); `name_reserved` auch beim Umbenennen (S-2).
  - Frontend: Route `/containers/new`, Duplizieren `?from=<id>`, Mapper `create-spec.ts`, „Neu“ in der Liste, Änderungsmarken im Anlegen-Modus aus.
  - Genehmigte Abweichungen: Spec §13.
- ✅ **Image laden + geprüfter Start** (Phase B, Stand 2026-11-28, Branch `feature/image-pull`; Spec `docs/specs/image-pull.md`, Lars; Umsetzung Gregor/Kilian, Texte Jelena; Review Elena: Spec freigegeben mit Auflagen IP-1–IP-15, E-1–E-5 aus dem Code-Review umgesetzt; Details `API.md` „Image laden“ und „Geprüfter Start“, `INSTALL.md` „Images laden“, `FRONTEND.md` §13):
  - Spec `2ee2340`. Backend: Policy-Schlüssel `registries` + `NormalizePullRef` mit Fuzz-Invariante (`959f7b2`), Pull-Job `imagepull` (`8cbb4ec`), Helper-Ops `docker.image.pull.config|pull`, Status, Abbruch (`9a93b9f`), öffentliche Routen + SSE in `dockpitd` (`a05e8b1`), geprüfter Start `docker.container.start` für Container mit `io.dockpit.edit.job` (`48f5ea5`), typisierte Startergebnisse (`066fbf6`), Elena E-1/E-4 (`4e16f76`), E-2 (`34a41e0`), E-3 (`07283ae`), E-5 `ShutdownGrace` 56 s (`c4362ef`), Test-Fixture mit ausgelieferten Registries (`0b22e39`).
  - Pull: nur fehlende Referenzen (`image_present`), Tag oder Digest Pflicht, nur Registries aus der Policy (fail closed ohne Schlüssel), `insecure-registries` verweigert, ein Pull helperweit, 3/min je Benutzer, 10 GiB + Platzreserve mit Live-`fstatfs`, Status/Stream/Config ohne Verlängerung des Verwaltungszugriffs (IP-1), Poller je Sitzung mit eigenem Bearer (IP-2). Audit `helper_docker_image_pull_*` / `docker_image_pull_*` (u. a. `joined`, `shutdown`).
  - Geprüfter Start/Restart: eigener Label-Inspect ohne Proxy-Fallback (IP-6), Prüfung vor und nach dem Start, bei Abweichung `stop` mit `t=0`; `200 unverified` mit Warnstufe und `restart_policy`-Notiz, `restart_stop_timeout` bei Stopp-Wartezeit > 10 s. Budget 51 s < 55 s `dockpitd` < 60 s Helper-`WriteTimeout`.
  - Packaging (`aadbc7d`): `registries` in der ausgelieferten Policy (docker.io, ghcr.io, lscr.io, quay.io), `postinst`-Hinweis bei geänderter Policy ohne Schlüssel, Helper-Unit `TimeoutStopSec=70s`.
  - Frontend (`8e78ace`, `61e9800`, `d8b6959`): `app-image-pull` per `@defer` unter „Image“, Config erst bei `image_missing`, SSE im `ImagePullService` (max. 5 Reconnects), nach `pulled`/`image_present` erneute Vorschau; Containerliste mit „ungeprüft“ und „Start verweigert“ samt Befunden. Gate: `ng build` grün, initial 93,89 kB übertragen (vorher 93,96), `main` roh 336,50 kB, `ng test` 749.
  - Vorläufige Teamlead-Entscheidungen (Spec §16, Nutzer kann ändern): F-1 fehlender Schlüssel = Pull aus · F-2 10 GiB fest im Code · F-3 `name:tag@digest` erlaubt, Digest maßgeblich · F-4 ein Pull helperweit · F-5 abweichendes containerd-`root` = Pull aus · F-6 kein Status ohne Verwaltungszugriff · F-7 Update-Check als eigene Spec mit Vorschau und Nonce.
- ⏳ Offen aus Phase B:
  - VM-Mitschnitte des Stromformats mit overlay2 und containerd-Store, liefert containerd `progressDetail.total`? (IP-5); Stromgröße eines Images ≥ 5 GiB gegen das 64-MiB-Limit messen (IP-15).
  - VM-Test Restart-Policy beim Daemon-Start mit `start=false` + `always`/`unless-stopped` (IP-9), danach Entscheidung für Create (`restart_policy_requires_start` oder Warnung).
  - Install/Upgrade/Purge auf Debian 12/13, Upgrade mit geänderter Policy (`--force-confold`: Pull aus, Edit an), `systemd-analyze security dockpit-helper` (Basiswert 4,5).
  - Sichtprüfung im Browser (Isabel/Nutzer); Pull aus dem JSON-Modus.
  - `encoding/json/v2` für die Ablehnung doppelter JSON-Schlüssel prüfen; 10-GiB-Text im Meldungskatalog hart verdrahtet (an die Konstante koppeln).
- ✅ **Einzelcontainer entfernen** (Phase C, Stand 2026-11-28, Branch `feature/container-remove`; Spec `docs/specs/container-remove.md`, Lars; Umsetzung Gregor/Kilian, Texte Jelena (Feinschliff folgt); Review Elena: Spec freigegeben mit Auflagen RM-1–RM-18 (RM-1–RM-17 eingearbeitet, RM-18 im eigenen Edit-PR erledigt), Code-Review freigegeben mit Auflagen RC-1–RC-8 (RC-1–RC-7 erledigt, RC-8 mit RM-18 erledigt); Entscheidungen RM-E1–RM-E11 in Spec §17; Details `API.md` „Einzelcontainer entfernen“, `INSTALL.md` „Container entfernen“, `FRONTEND.md` §14):
  - Spec `e0ee1ce`, akzeptierte Abweichungen und Code-Review-Auflagen `c026b67`. Backend `9d1ee3e`, `5f3b0b9`, `21ed7b0`, `5b8e75d`, `45e49cc` (RC-5, RC-6, RC-7), `16f025f` (RC-2, Audit-Header mit expliziter Grenze), `42b13a4` (RC-3, RC-4, RC-6: `remove_timeout` bei abgelaufener Frist, Prüfung der Listenkürzung). Frontend `42cb657` (Service und Dialog), `5a1adc2` (Liste und Bearbeiten-Seite), Texte Jelena `346f26d`, Design-/a11y-Abnahme Isabel (D-1–D-19, D-18 verschoben) `0aa2fb9`, `bf25d57`, `a245dcd`.
  - Helper-Ops `docker.container.remove.preview|remove`: nur gestoppte Container (`exited`, `created`, `dead`), fest `DELETE /v1.44/containers/<id>?force=false&v=false` aus einer Quelle `removeCall` (RM-3, Golden-Test), Volumes, Binds, Images und Netzwerke bleiben. Nonce (2 min, einmalig) an Benutzer, Erhöhung, ID und Fingerabdruck gebunden, Name byte-genau. Compose/Swarm gesperrt über gemeinsames `StackManaged` (RM-7), Projektname nur nach Regel (RM-4). `s.Edit == nil` → `503 remove_unavailable` vor Body und Nonce (RM-1). Synchrones Audit `remove_start` vor dem `DELETE` (RM-2). Job-Sperre und `tryLockID` (RM-8), Bereinigung von `backups.json` (RM-9). Vorschau 6/min, 1 je Benutzer, 2 helperweit; Budget Vorschau 13 s, `dockpitd`-Frist 58 s (RM-5). Feste Fehler-Whitelist in `dockpitd` (RM-6), geprüfte Projektion (RM-10), Erfolgs-Audit im Header, nie an den Browser (RC-3).
  - Frontend: `RemoveLauncher` (Erhöhung, Vorschau parallel zum lazy Dialog-Chunk), `ContainerRemoveService`, Dialog mit „Bleibt erhalten“/„Geht verloren“, Warnungen, Befehlsvorschau, Countdown und exakter Namenseingabe; Listenaktion „Entfernen …“ und „Gefahrenzone“ auf der Bearbeiten-Seite. Gate: `ng build` grün, initial 93,85 kB übertragen (vorher 93,95), Chunk `remove-dialog` 5,53 kB, `ng test` 805.
  - Packaging: keine Änderung (Unit, Policy und Rechte unverändert).
- ⏳ Offen aus Phase C:
  - **RM-12 vor dem Release:** VM-Messung der Dauer von `DELETE` bei 5 GiB beschreibbarer Schicht auf HDD (overlay2 und containerd-Store). Über 20 s → `remove` vor dem Release zum Job umbauen (Spec-Nachtrag nötig).
  - VM-Prüfungen: Entfernen eines Ziels von `NetworkMode=container:` (Verhalten des abhängigen Containers), Zustand `dead` ohne `force`, Helper-`KILL` während `DELETE`, `systemd-analyze security dockpit-helper` unverändert (Basiswert 4,5).
  - ✅ **RM-18 + RC-8 als eigener Edit-PR** (2026-11-30, Branch `feature/edit-stack-detection`, `cff0a9a`, Review-Auflagen `f0e2e28`; Elena: freigegeben mit Auflagen SOLL-1–3 und KANN-1–3, alle geschlossen, Nachprüfung 2026-11-30 ohne neue Befunde). Edit-Erkennung nutzt die gemeinsame Regel (`stackLabel`/`StackManaged`): `compose_managed` bei vorhandenem `com.docker.compose.project` (auch leer), `swarm_managed` bei Präfix `com.docker.swarm.` oder `com.docker.stack.namespace`, Compose hat Vorrang. Swarm-Pfad deterministisch, `Project` nur bei gültigem Namen (RM-4). `StateCode` mit fester Liste, sonst `state_other` (RC-8, auch Remove-Audit `codes`). Neu gesperrt: Container nur mit `com.docker.stack.namespace`. Stack-Baseline: `hasSwarmLabel` einzige Swarm-Prüfung. Frontend unverändert (unbekannte `state_*` → `edit.validation.state.generic`).
  - Swarm-Kennzeichen in der Listen-API: Das Frontend sperrt Swarm-Container erst nach der Helper-Antwort `remove_refused`.
  - Stopp-Aktion auf der Bearbeiten-Seite fehlt (dort kein „Container stoppen“ im Dialog).
  - Sichtprüfung im Browser (Isabel/Nutzer, im Container fehlt Chrome).
  - Folgeaufgaben aus Isabels Abnahme: `shared/confirm-dialog/confirm-dialog.ts` Namensfeld wie D-2 (`font: inherit`, 44/32 px, `--field-outline`); D-18 Dialog-Buttons aller Dialoge auf `matButton` umstellen.
- ⏳ **Phasenplan Docker nach Phase A:**
  - ✅ **B Image-Pull** und geprüfter Start `docker.container.start` (O3), siehe oben.
  - ✅ **C Entfernen** von Einzelcontainern (Bestätigung, Vorschau, Audit), siehe oben.
  - ⏳ **D Stacks** – in Arbeit, D1–D6 fertig (Branches je Phase; Spec `docs/specs/stack-apply.md`, Lars; Review Elena 2026-11-28: freigegeben mit Bedingungen SA-1–SA-18, in der Spec eingearbeitet; Phasen §23, Entscheidungen U1–U7/E1–E9 §24): eigener Hauptmenüpunkt „Stacks“ neben „Container“; `/stacks` Liste, `/stacks/:name` YAML-Editor. Compose-Teilmenge (b), geparst mit `go.yaml.in/yaml/v3` nur im Helper; Ablage `/var/lib/dockpit-helper/stacks`.
    - Kernentscheidungen: Modell A – der Helper übersetzt die Teilmenge selbst in Engine-API-Aufrufe (je Dienst ein `EditSpec` mit denselben Prüfungen wie beim Einzelcontainer), kein `docker compose`-Binary. Keine Interpolation und keine `.env` in D; Apply ganz oder gar nicht mit Journal und Rollback. Grenzen 64 Stacks, 16 Dienste je Stack, 256 KiB YAML. Netzwerke nur Treiber `bridge`, Subnetz privat und ohne Überschneidung mit Host-Adressen und -Routen (SA-1); API unter `/api/docker/stacks`.
    - ✅ D1 Backend `internal/stackspec`: YAML-Härtung, Compose-Teilmenge, Übersetzung in `EditSpec`, Abhängigkeitsreihenfolge und Befunde mit Position. yaml/v3 v3.0.6 gepinnt und aus dem Abhängigkeitsgraphen von `dockpitd` ausgeschlossen. Elena-Review, Fuzz- und Korpus-Gates bestanden. Der Compose-Abgleich des Beispielkorpus bleibt Teil der VM-Prüfung.
    - ✅ D2 Backend: Stack-Ablage, Helper-Ops `list`, `status`, `get`, `save` und zweistufiges `discard`, Engine-Labelabfragen, Kollisionsschutz und Audit. Elena-Review bestanden. ST-T-68a prüft SA-19 über `jobs.run` mit echtem Edit-Job und modelliertem Apply-Job (D4) sowie mit Datei- und Journalresten.
    - ✅ D3 Backend (`bfaa84e`): Helper-Ops `validate` und `preview` (`POST /v1/docker/stacks/{name}/validate|preview`) mit Erhöhung, Body-Limits, strikter Dekodierung, festen Fehlercodes und Audit ohne YAML/Env. `BuildStack` schützt Systemlabels (SA-6/ST-15); Inventarprüfung (SA-17), lokale Image-Auflösung, Host-Präfixprüfung (SA-1.1) und Volume-Planung. Netzwerkplanung nur `bridge` mit privaten Subnetzen, Überschneidungsprüfung gegen Host-Routen, Docker-Netze und den eigenen Stack (fail closed). Dienstplanung mit Baseline und Aktionen `create`/`unchanged`/`start`/`replace`, Zeitbudget, Aufrufliste, deterministischer Plan-Digest, Nonce `Kind=stack`. Elena-Review: freigegeben; F1–F4 behoben (u. a. bestehende Projektnetze/-volumes nur bei exakt passenden Labels und IPAM-Treiber, doppelte Engine-Namen → Konflikt).
    - ✅ D4 Backend `apply`-Job (`b637217`, Fix-Commit `522e027`; Spec-Nachträge `330db42`): Helper-Op `apply` mit Prüfschritt (ein Puffer unter `stacks.mu`, Plan neu berechnet, Digest-Vergleich), Journal v3 (`kind=stack`), Executor für Netzwerke, Volumes und Dienste, Ganz-oder-gar-nicht-Rollback auf `WithoutCancel` mit eigenem Budget, Recovery einschließlich SA-12 (a)–(c), Commit per Read-Modify-Write mit Verzeichnis-Identität (ST-39), Jobstatus `GET /v1/docker/stack-jobs/{jobId}` über `peek()` ohne Verlängerung. Engine `NetworkCreate`/`NetworkRemove`/`VolumeCreate`; nach `networks/create` exakter Abgleich mit dem gesendeten Body (`network_config_changed`, Netz sofort entfernt). Elena-Auflagen A1–A3, F5, N1, N2 und ST-T-68b umgesetzt; Review-Befunde D4-1/2/4/5 im Fix-Commit geschlossen. Spec-Abgleich D4-6 (Feld `step`, Audit, Shutdown, Rollback-Budget, neue Codes) in `docs/specs/stack-apply.md` erledigt.
      - Elena: **D4 freigegeben** (2026-11-29). Entscheidungen: weitere reservierte Labels an bestehenden Projektnetzen toleriert; `POST /networks/create`, `DELETE /networks/{id}`, `POST /volumes/create` freigegeben (fester Body, Löschen nur im Rollback per ID nach Inspect).
      - Restpunkte: ✅ D4-8 (Reihenfolge der Audit-Pfade, die Zusammenfassung mit höchstens 42 Pfaden steht zuerst) und ✅ N-1 (Interrupt synchron vor `WaitStackJobs`) behoben im `d072a74`, von Elena am 2026-11-29 ohne neue Befunde geschlossen. D4-7 (`stacks.mu` bis 25 s während der Docker-Prüfung) ist gewollt (ST-33). D4-3: Backend-Teil in D5 erledigt, Frontend-Teil in D6.
      - ✅ **F6–F10 aus dem D3-Review geschlossen** (2026-11-29). Elenas D3-Reviewprotokoll wurde aus einer früheren Sitzung wiederhergestellt. F6 und F10 waren auf `main` schon behoben, F7 teilweise, F8 und F9 offen. Alle fünf sind in `acfabe6` (Gregor) mit Regressionstests geschlossen. Neu ist ST-T-72 (F6): Weicht der Datei-Hash von Entwurf oder Deployment von der Revision ab, folgt `stack_storage_invalid` und der Stack wird `broken`, bei Vorschau und Apply. Spec §6.2, §9, §11.2, §14, §22.2 und ST-27 von Lars angeglichen. Elena: F6–F10 geschlossen, `acfabe6` freigegeben.
      - ✅ **D3F-2 geschlossen.** Unbrauchbare Image-Inspect-Antworten und fehlgeschlagene Host-Prüfungen im Stack-Pfad liefern `422 stack_unsupported`. Docker-I/O-Fehler liefern weiterhin `503 docker_unavailable`. D3F-1, D3F-3 und D3F-4 (nur Spec) sind geschlossen.
    - ✅ D5 Backend `dockpitd` (`161be57`, Doku `37dda73`, Fix D5-1 `6ef092c`): 10 Stack-Routen unter `/api/docker/stacks` und `/api/docker/stack-jobs`. Globale 4-KiB-Body-Grenze als Middleware, einzige Ausnahme `largeBody` hinter der Erhöhung. Semaphor für 2 große Bodies. Whitelist und Projektion fail closed. Audit ohne YAML; maßgeblich für `apply` ist das Helper-Audit (Spec §16). `API.md` ergänzt.
      - Elena: **D5 freigegeben mit Auflagen** (2026-11-29). D5-1 (`largeBody` fail closed beim Erhöhungs-Token) geschlossen. D5-2 und D5-3 in der Spec nachgezogen (§16, §11.6). D5-5 akzeptiert. D5-6 ist Pflicht in D6.
      - D4-3: Backend-Teil erledigt (`RequireElevatedNoExtend`, Helper-`403` → `RejectElevation`, Test `TestStackJobPollingExpires`). Frontend-Teil in D6 erledigt.
      - ✅ **D5-4:** dockpitd reicht die Request-ID an alle Helper-Routen durch. Das Stack-Audit verwendet sie auch beim Abschluss eines Apply-Jobs.
      - CI-Fix `9061e62` (Merge `cbdded3`): `errors.yaml_invalid` in `de.json` ergänzt. Der i18n-Test im Frontend prüft jeden Fehlercode, den `API.md` nennt.
    - ✅ D6 Frontend (Stand 2026-12-02, [FRONTEND.md §15](FRONTEND.md#15-stacks-meilenstein-05-phase-d6)). D6a (`040c420`) umfasst Liste, Neuanlage und Editor. D6b ergänzt Vorschau, Bereitstellung, Pull-Kette, Job-Fortschritt, Verwerfen und die Integration in die Container-Oberfläche. Elena hat beide Teile freigegeben.
      - D5-6 und D4-3 erfüllt. Die Vorschau maskiert sensible Werte einzeln und bei jeder Neuvorschau. Das Polling endet bei `403` und wird erst nach erfolgreicher Anforderung des Verwaltungszugriffs fortgesetzt. Der i18n-Test deckt die Befund- und Fehlercodes aus Spec §14 ab.
      - Produktionsbuild grün, 979/979 Frontend-Tests in 54 Suiten, `make test` grün und `gofmt -l backend` leer. Sechs Chromium-Smoke-Checks am finalen Produktionsbuild mit lokaler Mock-API grün.
      - ✅ F-1. Helper und Editor reservieren den Stack-Namen `new` für die Neuanlage.
    - ⏳ D7 Packaging/Doku: [INSTALL.md](INSTALL.md#compose-stacks) beschreibt Stack-Voraussetzungen, Ablage und Paketlebenszyklus. Das amd64-Testpaket `0.0.0+d7.test` enthält die gegen `go.yaml.in/yaml/v3 v3.0.6` abgeglichenen Lizenzhinweise, die Frontend-Drittlizenzen und beide Handbuchseiten. Paketinhalt mit `dpkg-deb` geprüft. Lintian 2.117.0ubuntu1.6 mit Debian-Profil und `--fail-on error,warning` am 2026-12-03 ohne Befund. VM-Abnahme ST-T-40–49 offen. Lokal am 2026-12-03 für ST-T-47 geprüft: Helper-Unit im Paket identisch mit der unveränderten Unit im Repository, Offline-Expositionswert 4,5, kein YAML im Abhängigkeitsgraphen von `dockpitd`, `govulncheck ./...` ohne Befund. Der systemd-Laufzeitwert ist auf den Wegwerf-VMs zu bestätigen.
    - Gates (Elena): vor D1 SA-3/4/5/8/9/13/14 · D2 SA-19/ST-T-68a nachgewiesen; ST-T-68b in D4 · vor D3 SA-1.1/2/6 (Baseline)/7/15/17 und Nonce nachgewiesen; SA-1, SA-10, SA-11 teilweise (Vorschau-Anteil) · D4 SA-1, SA-10, SA-11, SA-12, SA-19 und ST-T-68b nachgewiesen · bis D5 SA-15/16/18 nachgewiesen (ST-T-65–67, Elena 2026-11-29) · Release: `govulncheck` ohne erreichbare Befunde (lief am 2026-11-29 ohne Befund, vor dem Release wiederholen), Fuzz grün, VM-Tests ST-T-40–49 · F6–F10 geschlossen (`acfabe6`, Elena 2026-11-29).
    - ✅ RM-18 + RC-8 vor D6 erledigt (siehe „Offen aus Phase C“); der Verweis von Bearbeiten auf den Stack ist damit möglich.
  - **E** Import und Down von Stacks.
  - **F später:** Netzwerke verwalten, Registry-Auth, CodeMirror als Editor.
- ⏳ Offen aus Anlegen:
  - Integrationstest auf der Debian-13-VM (Spec §10: Bind unter `/srv`, Helper-`KILL` in jedem Schritt, Kontrolle per Label-Filter).
  - Vorlage-Wechsel per URL auf `/containers/new` (neues `?from=` ohne Neuladen der Seite).
  - Bundle beobachten: initial 93,84 → 93,96 kB übertragen (geschätzt).
- Geplant (Formular): P2 Template-Metadaten, danach P3 Unraid-XML-Import in dasselbe Formular (je eigene Spec und eigener PR).
- Offen: Live-Logs, Verwaltung von Netzwerken, Volumes und Images.
- Offen: Container-Update-Check (Image-Digest gegen Registry), Benachrichtigung und Update per Klick.

## 0.6 – System
- apt update/upgrade mit Live-Ausgabe, Reboot-Hinweis; Ordner-Rechte und ACLs

## Releases & Plattformen ⏳ (Niko CI/Releases, Lars Paketierung)
- Paketversion aus dem Git-Tag (`vX.Y.Z`), mit Entwicklungsversion für lokale Builds und optionalem `VERSION`-Override.
- GitHub-Workflow für Go und Angular auf PRs und `main`. Tags auf `main` erzeugen nach den Gates ein Debian-amd64-Paket und `SHA256SUMS` für GitHub Releases. Erster Lauf auf GitHub (PR `feature/docker-proxy`, 2026-11-27) grün; Debian-Release-Job erst beim ersten Tag erprobt.
- arm64: `dockpitd` per `GOARCH=arm64` (ohne cgo), Helper mit cgo/PAM → Cross-Compiler oder nativer arm64-Runner; RAPL/hwmon/DMI auf ARM tolerant
- RPM (Fedora/RHEL-Familie): PAM-Stack, Gruppe `wheel` statt `sudo`, SELinux-Kontexte, `useradd`-Unterschiede
- Arch Linux: PKGBUILD (AUR), systemd-Units wiederverwenden
- Node.js: immer aktuelle LTS für Entwicklung/Build (nicht auf dem Server); in `package.json` `engines` + `.nvmrc` festhalten und per `/devteam:deps-update` pflegen
- Vor Veröffentlichung des Repos: „Private vulnerability reporting“ in den GitHub-Einstellungen aktivieren (README verweist darauf)

## Später
- Storage: SMART, Mounts, ext4/XFS/Btrfs/ZFS, mdadm-RAID, Snapshots, Quotas (zuerst nur lesend)
- Mehr-Host-Betrieb, persistente Sessions (weitere Distributionen: siehe „Releases & Plattformen“)

## Leitplanken
- Destruktive Aktionen: Bestätigung per Namenseingabe, Vorschau der Befehle, Audit-Log
- Eingaben nie an eine Shell durchreichen, immer Argumentlisten und Whitelist-Validierung
- Code aus CasaOS (Apache-2.0) und WUD (MIT) nur mit Lizenzhinweis übernehmen
