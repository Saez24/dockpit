# Frontend-Blueprint – Dashboard (Echtzeit)

Stand: 0.2.3 · Ergänzt `docs/API.md` (dort stehen Frame-Format, Endpunkte und Fehlercodes – bei Abweichung gilt `API.md`). Dieses Dokument beschreibt, **wie** das Frontend gebaut wird.

## 1. Ausgangslage und Ziel

Das Dashboard nutzt `GET /api/system/stream` (SSE), `GET /api/system/static`, `GET /api/system/drives` und `GET /api/docker/containers`. Die früheren Polling-Endpunkte `GET /api/system/metrics` und `GET /api/system/info` sind entfernt.

Leitlinie: Die Oberfläche soll genauso sparsam sein wie das Backend. Kein Polling im Sekundentakt, keine unnötigen Neuzeichnungen, nichts läuft im Hintergrund, wenn niemand hinsieht.

## 2. Architektur

```
MonitorService (root, Singleton)         Dashboard-Seite (Signals)
  EventSource /api/system/stream   --->   cpuTotal, threads, mem, net, power, uptime  (signals)
  staticInfo (einmal laden)                Verlaufspuffer (Ringpuffer je Kurve) + historyVersion
  Zustand: idle|connecting|live|reconnecting|expired|revoked|unavailable
```

- **Ordnerstruktur** (seit `7202c68`, unter `frontend/src/app/`):
  - `core/api/` (`api.service.ts`, `api-error.ts`, `retry-after.ts`, `types.ts`, `resources.ts`), `core/monitor/` (`monitor.service.ts`, `ring-buffer.ts`), `core/i18n/` (`LocaleService`, siehe §7), `core/auth/` (Auth-Service inkl. `probe()`, `auth.interceptor.ts` + Spec, `setup.service.ts`, `elevate-dialog-loader.ts`) – app-weite Services, nur hier `HttpClient`; Komponenten nutzen `HttpClient` nie direkt (seit `03cb3b3` auch `login`/`setup` nicht mehr)
  - `shared/` – wiederverwendbare Bausteine (`field-errors/`, `confirm-dialog/`, `row-list/`, seit `cc055df` `leave-dialog/`, seit `a29c04b` `format/` (Einheiten-Pipes), `sparkline/`, `bar/`, siehe §4)
  - `shell/` – `shell.ts/.html/.scss` (Rahmen, Navigation) und `elevate-dialog/`; `app.ts` rendert seit `b39e07e` nur `<app-shell/>` (später ggf. als Layout-Route)
  - `features/{dashboard,containers,login,setup}/` – je eine Seite. Unter `features/dashboard/tiles/` liegen die sechs eigenständigen Dashboard-Kacheln mit Signal-Inputs.
- **TypeScript/Templates:** `strict`, `strictTemplates`, `typeCheckHostBindings` sind an; Build muss mit 0 Fehlern laufen.
- **Formulare (seit `03cb3b3`):** Login, Setup und Elevate-Dialog nutzen **Signal Forms** aus `@angular/forms/signals` (`form`, `FormField`/`[formField]`, `required`, `validate`, `submit`; v22 publicApi) – kein `FormsModule`/`ngModel`.
  - Validierung **nur im Schema**: natives `required`/`disabled` an `[formField]`-Inputs ist nicht erlaubt (Compilerfehler NG8022).
  - Validator-`message` ist **immer ein i18n-Schlüssel** (z. B. `form.required`, `form.invalid`); Anzeige über `shared/field-errors/field-errors.ts` mit `aria-invalid` und `aria-describedby`. Server-Fehler stehen in einem `role="alert"`-Element.
  - Model leeren: zusätzlich `reset()` aufrufen, sonst zieht das DOM nicht mit (beobachtet, nicht offiziell dokumentiert).
  - `SetupService` (`core/auth/setup.service.ts`, `@Service()`): `GET /api/setup/status`, `POST /api/setup`.
  - Setup-Passwort „mindestens 12 Zeichen“ prüft derzeit nur das Backend (`422`); `minLength(12)` im Schema ist optional offen.
- **Dialoge (seit `b39e07e`):** `@angular/material` + `@angular/cdk` 22.3.0, minimales M3-Theme in `src/styles.scss` über `mat.theme` + `$overrides` auf die vorhandenen CSS-Variablen (`devteam:angular-standards` §5 nennt noch `mat.define-theme` – Abweichung, Standard per `/devteam:standards-refresh angular` nachziehen). Dialog-Buttons vorerst nativ, Material-Buttons im Design-Schritt.
  - **Elevate-Dialog** über `MatDialog`, lazy per `ELEVATE_DIALOG_LOADER` (`core/auth/elevate-dialog-loader.ts`, Muster wie `LOCALE_LOADER`). `AuthService` besitzt das geteilte Erhöhungs-Promise, die `Retry-After`-Sperre (`elevateLock`) und `openSeq` (kein Doppel-Öffnen). a11y: `mat-dialog-title` → `aria-labelledby`, `ariaDescribedBy: 'el-desc'`, `autoFocus` aufs Passwortfeld, `restoreFocus`.
  - **Bestätigung** `shared/confirm-dialog/` (lazy): `ConfirmService.ask(…)` → `Promise<boolean>`. Namenseingabe exakt (Groß-/Kleinschreibung), Befehlsvorschau `POST /containers/<id>/stop|restart` als Text in `<pre><code>` + `confirm.*PreviewNote`, Audit-Hinweis. Container Stop/Neustart nur nach Bestätigung, Start ohne. Lädt der Chunk nicht → `errors.unknown`, **kein** API-Aufruf.
  - Container-IDs gehen per `encodeURIComponent` in die URL (`api.service`).
- **Angular-Basis:** standalone, Signals, **zoneless** (kein `zone.js`, kein `NgZone.runOutsideAngular` nötig). `ChangeDetectionStrategy.OnPush` **nicht** annotieren – seit v22 Default.
- **`MonitorService`** (`core/monitor/monitor.service.ts`, seit `280a997`): Besitzt die einzige `EventSource` (über `EVENT_SOURCE_FACTORY`, in Tests austauschbar). Stellt bereit:
  - `frame = signal<Frame | null>(null)` – letzter Frame. Seit Schritt 8 (Elena I3) prüft `isFrame()` Pflichtfelder, Zahlen, optionale Felder und verschachtelte Kacheldaten. `FRAME_LIMITS` begrenzt SSE-Text vor dem Parsen auf 4.194.304 UTF-16-Codeeinheiten, Threads und Frequenzen auf je 8192, Netzwerkschnittstellen auf 512 und Energiequellen auf 256. Fehlende optionale Felder sind zulässig. `null` und unbekannte Energiequelltypen führen zur Ablehnung des gesamten Frames. `dockpitd` und Frontend werden gemeinsam ausgeliefert.
  - `state = signal<MonitorState>('idle')` mit `'idle'|'connecting'|'live'|'reconnecting'|'expired'|'revoked'|'unavailable'`
  - `staticInfo = signal<StaticInfo | null>(null)` – `GET /api/system/static`, einmal beim ersten Abo geladen
  - `history`: je ein `RingBuffer` (`core/monitor/ring-buffer.ts`, fest `HISTORY_SIZE` = 120 Werte ≈ 2 Min. bei 1 Hz) für `cpu`, `rx`, `tx`, `power`, `memPct`; in-place, **keine** wachsenden Arrays; fehlender Wert = `NaN`.
  - `historyVersion = signal(0)`: Der Ringpuffer wird in-place beschrieben, das allein löst keine Änderung aus. Nach jedem Schreiben `historyVersion.update(v => v + 1)`; Sparklines lesen `historyVersion()` in ihrem `computed`/`effect`.
  - `start(opts?: {every?: number}): MonitorLease` – jedes Abo bekommt ein eigenes, idempotentes `stop()` (**kein** globales `stop()`); Referenzzählung über die Abos, damit zwei Komponenten nicht zwei Streams öffnen. `every` 1–60 (ungültig → 1), bei mehreren Abos gewinnt das **kleinste**.
  - `reset()`: schließt alles, verwirft Frame, Verlauf, `staticInfo` und Abos. Läuft per `effect` bei Logout/Benutzerwechsel; ein Zustand `expired`/`revoked` bleibt für den Login-Hinweis erhalten.
- **Lebenszyklus:** Stream nur offen, solange es Abos gibt (Dashboard). Die Seite ruft `stop()` ihres Abos in `DestroyRef.onDestroy`. Bei `document.visibilityState === 'hidden'` wird der Stream geschlossen, State `idle` (**kein** eigener Pausen-Zustand); beim Zurückkehren neu geöffnet (der Server liefert sofort den letzten bekannten Frame).
- **Kein RxJS-Zwang:** `EventSource` direkt + Signals genügt. Kein `interval`, kein `HttpClient` für den Stream (der Auth-Interceptor greift bei `EventSource` nicht – Cookie genügt für GET, kein `withCredentials`). Den Grund eines abgelehnten Aufbaus klärt `AuthService.probe()` (`GET /api/auth/me`).
- **Disks, Docker-Summary, Container-Liste:** `httpResource` aus `core/api/resources.ts` (`disksResource`, `dockerSummaryResource`, `containersResource`); `reloadEvery(ms, …)` lädt nur bei sichtbarem Tab neu (nach Rückkehr sofort, wenn das Intervall verstrichen ist; keine gestapelten Anfragen). Dashboard: disks + summary alle **30 s**. Container-Seite: Liste alle 5 s, Stats per `resource()` mit bis zu vier gleichzeitigen Abfragen je Aktualisierung.
- **Container-Seite, Fehler:** dauerhafte `role="alert"`-Region (wird vom Refresh nicht geleert). Ein Aktionsfehler bleibt bis zur nächsten erfolgreichen Aktion oder bis „Meldung schließen“ (`containers.dismissError`), ein Ladefehler bis zum nächsten erfolgreichen Refresh.
- **Container-Seite, Status:** Bis zur ersten Antwort zeigt eine `role="status"`-Region „Lädt …“. Eine erfolgreich geladene leere Liste zeigt „Keine Container gefunden.“ Laufende Aktualisierungen nutzen die vorhandene Liste und die zuletzt geladenen Stats.

### TypeScript-Typen (Feldnamen exakt wie `docs/API.md`)
```ts
export interface Frame {
  t: number; dt: number; uptime: number;            // uptime in Sekunden seit Systemstart
  cpu: { total: number; user: number; system: number; iowait: number; steal: number;
         threads: number[]; freqMHz?: number[]; load: [number, number, number] };
  mem: { totalKB: number; usedKB: number; availKB: number; cachedKB: number;
         swapTotalKB: number; swapUsedKB: number };
  net: { rxBps: number; txBps: number;
         ifaces: { name: string; rxBps: number; txBps: number; physical: boolean; speedMbps?: number }[] };
  power: { available: boolean; note?: string; totalW?: number; totalSource?: string;
           sources?: { id: string; name: string; kind: 'rapl'|'hwmon'|'battery'; watts: number;
                       nested?: boolean; state?: string }[] };
}
export interface StaticInfo {
  hostname: string; osPrettyName: string; kernel: string;   // unbekannt = ""
  cpuModel: string; threads: number; cores: number; packages: number; memTotalKB: number;
  topology: { cpu: number; core: number; package: number }[];
}
export interface DiskInfo {
  mount: string; device: string; fsType: string;
  totalBytes: number; usedBytes: number; availBytes: number;
  state: 'ok' | 'timeout' | 'error';                        // bei timeout/error alle Größen 0
}
export interface DockerSummary { running: number; paused: number; stopped: number; unhealthy: number; total: number }
export interface ApiError { error: string; message?: string }  // message nur bei invalid_input
```

## 3. Fehler- und Sonderfälle (verbindlich)

**Grundregel:** Das Frontend verzweigt **nur über `error`-Codes**, nie über Texte. Angezeigte Texte kommen aus `de.json` (Schlüssel je Code, z. B. `errors.rate_limited`). Einzige Ausnahme: `invalid_input` → `message` wird angezeigt (als Text, nie als HTML).

| Situation | Erkennung | Verhalten |
|---|---|---|
| Nicht angemeldet / Session abgelaufen beim Aufbau | `onerror` bei `readyState` = CLOSED + `AuthService.probe()` → `401` | State `expired`, Daten leeren, zum Login, **kein** Reconnect |
| Session läuft während des Streams ab | Event `session`, Daten `expired` | `es.close()`, State `expired`, Daten leeren, zum Login (Hinweis „Sitzung abgelaufen“ auf der Login-Seite noch offen) |
| Abgemeldet (auch in anderem Tab) | Event `session`, Daten `revoked` | `es.close()`, State `revoked`, Daten leeren, sofort zum Login, **kein** Reconnect |
| Verbindung weg (Netz, Dienst-Neustart) | `onerror`, `readyState` = CONNECTING | State `reconnecting`; `EventSource` verbindet selbst neu (Server sendet `retry: 3000`) |
| Aufbau abgelehnt, Dienst nicht erreichbar | `onerror` bei CLOSED, `probe()` → Netzfehler/5xx/429 | State `reconnecting`, eigener Neuversuch mit Backoff 3 s → 30 s (verdoppelt, Reset beim ersten gültigen Frame) |
| Zu viele Streams (32 gesamt, **4 je Session**) | Aufbau schlägt fehl (`503 too_many_streams`), `probe()` ist 200 | `es.close()`, State `unavailable`, Hinweis `errors.too_many_streams`; **keine** Schleife – Rückkehr in den Tab = genau ein neuer Versuch (Retry-Button noch offen) |
| Login/Erhöhung zu oft falsch | `429 rate_limited` + Header `Retry-After` | Wartezeit (Sekunden) anzeigen, Button bis dahin deaktiviert (umgesetzt in Login, Setup, Elevate, siehe unten) |
| Erhöhung mit falschem Passwort | `401` im Elevate-Dialog | `elevate.invalidPassword` statt `errors.invalid_credentials` |
| Aktion ohne Verwaltungszugriff | `403 elevation_required` | Erhöhungsdialog öffnen, danach Aktion erneut anbieten |
| Verwaltungszugriff abgelaufen | `elevatedUntil` erreicht (max. 60 min absolut) | Anzeige zurücksetzen, nächste Aktion → Dialog |
| Keine Energiesensoren (VM) | `power.available === false` | Kachel zeigt neutralen Zustand mit `power.note`, **kein Fehler** |
| Thread offline | `threads[i] === -1` | Balken grau, Text „offline“ |
| Keine Frequenz | `freqMHz` fehlt bzw. Wert `0` | Frequenzanzeige ausblenden bzw. „–“ |
| Mount hängt | `disk.state` ist `timeout` oder `error` | Zeile mit Hinweis „antwortet nicht“ / „Fehler“, keine Prozentzahl |
| Docker nicht da | `503 docker_unavailable` / `502 docker_error` | Container-Kachel neutral mit Hinweis, Rest des Dashboards läuft weiter |

**`403 elevation_required` (zentral im Auth-Interceptor):** Die Ablehnung des Servers gilt mehr als die lokale Restlaufzeit. `AuthService.renewElevation()` zeigt den Passwortdialog, danach wird die Anfrage höchstens einmal wiederholt; eine zweite Ablehnung wird nur gemerkt. Bei Abbruch gilt die Erhöhung als beendet (`elevated()` = `false`, Seiten mit Entwurf verwerfen ihn wie beim Ablauf). Während der Dialog offen ist, bleibt `elevated()` stehen. Parallele Anfragen teilen sich einen Dialog; verspätete Antworten auf Anfragen von vor der Entscheidung übernehmen deren Ergebnis (`elevationRound()`). Andere `403` (`forbidden`, `denied`, `secret_folder_account` …) lösen weder Dialog noch Wiederholung aus.

**`Retry-After` (`core/api/retry-after.ts`, seit `03cb3b3`):** `retryAfterSeconds(err)` wertet den Header nur bei `429` aus, akzeptiert nur Ganzzahl-Sekunden, begrenzt auf 3600; `0`, HTTP-Datum und ungültige Werte werden ignoriert. `createCountdown()` zählt gegen eine feste Endzeit (kein Drift), Aufräumen per `DestroyRef`. Alle drei Formulare sperren Submit bis 0 und zeigen `common.retryIn`; der Countdown steht bewusst **nicht** in einer Live-Region, `errors.rate_limited` wird einmal in `role="alert"` angesagt. `LocaleService.errorText` nutzt denselben Helfer.

**Reconnect-Last (Elena K2, bewusst akzeptiert):** Fällt der Server aus, versucht jeder offene, sichtbare Tab die Verbindung alle ~3 s neu (Browser-Retry nach `retry: 3000`, sonst Backoff 3–30 s) – je Tab höchstens **eine** Verbindung, versteckte Tabs gar keine. Kein zusätzlicher Client-Backoff für den Browser-Retry.

Der Stream **verlängert die Session nicht**. Wer das Dashboard stundenlang offen lässt, wird nach 30 Min. Inaktivität abgemeldet. Das ist gewollt; die Oberfläche muss das sauber anzeigen und nicht in eine Fehlerschleife laufen.

## 4. Darstellung

**Design (wie DataForge):** Apple-Style, ruhig, viel Weißraum. Angular Material **M3 sparsam** (Buttons, Dialoge, Menüs, Tooltips, Form-Felder) mit **eigenen Design-Tokens** (Farben, Radien, Abstände als CSS-Custom-Properties, hell/dunkel). Schrift **DM Sans** (Text) und **DM Mono** (Zahlen, IDs), **Material-Icons** – alles **lokal gebündelt**, keine CDNs. Zahlen tabellarisch (`font-variant-numeric: tabular-nums`), damit nichts springt.

**Einheiten.** Die Standalone-Pipes unter `shared/format/` formatieren Größen (`bytes`, `kib`), Raten (`bytesPerSec`), Prozentwerte (`pct`), Leistung (`watt`), Laufzeit (`uptime`), Load Average (`num`) und Link-Geschwindigkeiten (`linkSpeed`). Größen verwenden IEC-Einheiten mit Faktor 1024 bis PiB. Bei gerundetem „1024,0 KiB“ wechselt die Anzeige zur nächsten Einheit. Zahlen werden über `Intl.NumberFormat` und `LOCALE_ID` lokalisiert. `de.json` liefert die Einheitentexte mit geschütztem Leerzeichen zwischen Zahl und Einheit. `null`, NaN, unendliche oder negative Werte erscheinen als „–“ (`common.noValue`). `shared/sparkline` zeichnet einen SVG-Pfad bei Änderungen der `historyVersion()` und stellt NaN als Lücke dar. `shared/bar` verwendet ein SVG-Rechteck mit `[attr.width]`, `role="meter"`, `aria-value*` und den Schwellen `warnAt`/`badAt`.

**Kopfzeile Dashboard:** `hostname`, `osPrettyName` · `kernel`, CPU-Modell (aus `static`), Laufzeit aus `frame.uptime` („3 Tg. 4 Std.“, Pipe `uptime`), Verbindungsstatus-Punkt (grün/gelb/rot + Text), Load Average.

**Kachel CPU**
- Große Zahl: `cpu.total` in %, darunter Aufschlüsselung (User/System/IOWait/Steal).
- Verlaufskurve (120 Werte).
- Standardansicht sind Threads, gruppiert nach `static.topology`. Bei SMT wechselt „Kerne | Threads“ zwischen logischen CPUs und dem Mittelwert je physischem Kern. Die Kernzählung beginnt bei 1, die logischen CPU-IDs stammen vom Host. Bei mehreren Sockeln erscheinen die Sockel-IDs. Bei fehlender oder ungültiger Topologie verwendet die Anzeige einzelne Threads. Ab 17 Balken blendet die kompakte Ansicht die Zahlen aus. „Details“ macht sie für Tastatur und Touch sichtbar.
- Frequenz je Thread nur anzeigen, wenn vorhanden.

**Kachel RAM:** gestapelter Balken `used` / `cached` / `frei`, Zahlen in GiB (Pipe `kib`); Swap nur zeigen, wenn `swapTotalKB > 0`. Verlaufskurve optional.

**Kachel Netzwerk:** Summe ↓/↑ (physisch) groß, darunter die beschriftete Empfangskurve und die Schnittstellenliste. Physische Schnittstellen erscheinen zuerst, virtuelle sind eingeklappt. Bei bekannter Link-Geschwindigkeit zeigt die Kachel die Auslastung der stärker ausgelasteten Richtung.

**Kachel Laufwerke** (`/api/system/disks`): je Mount Balken mit `used / (used + avail)` (wie `df`), Größen in GiB/TiB (Pipe `bytes`), `fsType` klein daneben; `timeout`/`error` als neutraler Hinweis.

**Kachel Energie**
- `available`: große Zahl `totalW` in Watt, Quelle beschriften (`rapl-package` = „CPU-Gehäuse“, `rapl-psys` = „Plattform“, `battery` = „Akku-Entladung“), Verlauf, Hochrechnung „≈ x kWh / Monat“ (`W × 24 × 30 / 1000`) mit Hinweis, dass es eine Schätzung ist.
- Unterzonen (`nested`) in der Detailliste zeigen, **nie** zur Summe addieren.
- `!available`: Kachel mit Erklärung (`note`), nicht rot.
- Bei RAPL-Gesamtmessungen erklärt ein sichtbarer Hinweis den Bezug zur Steckdosenleistung.

**Kachel Container** (`/api/docker/summary`): laufend / pausiert / gestoppt / unhealthy, Link zur Container-Seite. Die Container-Seite selbst bleibt vorerst bei der Liste + Stats-API.

## 5. CSP und Sicherheit im Frontend (verbindlich)

Der Server sendet `script-src 'self'` (ohne Nonce) und `style-src 'self' 'nonce-<N>'` (siehe `API.md` → Auslieferung).
- `index.html`: `<app-root ngCspNonce="__CSP_NONCE__"></app-root>` – der Server ersetzt den Platzhalter je Antwort. Angular/Material hängen ihre Laufzeit-`<style>`-Tags dann mit dieser Nonce an. **Gesetzt seit `b39e07e`.** Im Chromium-Test am Produktionsbuild über `dockpitd` trugen die Laufzeitstile die Nonce, sie wechselte beim Reload und offene Dialoge lösten keine CSP-Verletzung aus.
- **Auth-Interceptor:** CSRF-Header und 401/403-Behandlung nur für relative `/api/`-URLs (`isOwnApi`), nie für fremde Ursprünge – so gelangt das Token nicht an Dritte. `isPublicApi` trifft volle Pfade exakt oder als Unterpfad (seit `b39e07e`). Abgedeckt durch `core/auth/auth.interceptor.spec.ts`; Elena-Review freigegeben.
- `angular.json`: Produktion `optimization.styles.inlineCritical: false` (**gesetzt seit `b39e07e`**; sonst erzeugt der Build einen `onload`-Inline-Handler, den die CSP blockiert). Keine Inline-Skripte in `index.html`.
- **Keine `style="…"`-Attribute** in Templates oder `index.html`. Dynamische Werte über Klassen oder SVG `[attr.width]` (z. B. `shared/bar`); keine `[style.*]`-Bindings für Balken.
- Kein `[innerHTML]` mit Serverdaten; Sensor-/Schnittstellennamen und `message` nur als Text interpolieren.
- Keine CDNs, alle Assets (Schriften, Icons) im Bundle.

## 6. Performance-Regeln für das Frontend

1. Pro Browser-Tab genau ein Stream (Server-Limit: 4 je Session).
2. Stream schließen bei Routenwechsel und bei unsichtbarem Tab; bei Hintergrundbetrieb notfalls `?every=5`.
3. Verlauf als schlankes **SVG-`<path>`** (oder Canvas), **kein** Diagramm-Framework mit Animationen. Kurven ohne Übergangsanimation; Neuberechnung des `d`-Attributs über `historyVersion`.
4. Keine Arrays pro Frame neu bauen, wenn vermeidbar: Thread-Balken per Index binden (`@for ... track $index`).
5. Zahlen für die Anzeige runden; Signale nur setzen, wenn sich der gerundete Wert ändert (`equal`-Option), um unnötige Änderungserkennung zu sparen.
6. Keine Bibliothek nur für Formatierung von Bytes/Watt/Dauer; kleine Pipes selbst schreiben.
7. `disks` und `docker/summary` höchstens alle 30–60 s.
8. Barrierefreiheit: Farbe nie als einziger Träger (Zahl/Text dazu); `aria-live="off"` für sich ändernde Werte, Statuswechsel (verbunden/getrennt) mit `aria-live="polite"` – umgesetzt: im Dashboard steht **nur** der Statustext (`stream.ariaStatus` „Status: {state}“) in der Live-Region.

## 7. i18n

Nur Deutsch, aber vorbereitet: Runtime-`LocaleService` mit semantischen Punkt-Schlüsseln (DataForge-Muster, `devteam:angular-standards` §6), **kein** `@angular/localize`, kein `i18n="@@id"`. Stand `21b3b38`:

- **Wörterbuch.** `frontend/src/i18n/de.json` enthält 204 flache Schlüssel (Stand `ad65790`). Gruppen sind `common`, `nav`, `shell`, `login`, `setup`, `elevate`, `form`, `containers`, `dashboard`, `tiles.*`, `stream.*`, `confirm.*`, `units.*` und `errors.<code>`. `errors.*` deckt alle 17 API-Fehlercodes aus `API.md` ab und enthält zusätzlich `errors.rate_limited_wait` mit `{seconds}`, `errors.network` und `errors.unknown`. Jelena hat die Kacheltexte geprüft.
- **`LocaleService`** (`core/i18n/locale.service.ts`): `currentLang`-Signal, `t(key)`, `format(key, {name: …})` für Platzhalter `{name}`. Geladen per `provideAppInitializer` (`init()`), bevor die App rendert.
- **Lazy Chunk über Whitelist:** Jede Sprache ist ein eigener, mitgebündelter Chunk (kein Abruf zur Laufzeit von außen). Die erlaubten Sprachen stehen explizit in `DICTIONARIES` (`core/i18n/locale-messages.ts`) – **kein** Template-Literal im Importpfad, nur Codes aus dieser Liste werden geladen; ein unbekannter oder manipulierter Code (z. B. aus `localStorage`) fällt auf `de` zurück.
- `localStorage` speichert nur den Sprachcode (`dockpit-lang`); `<html lang>` wird gesetzt. `registerLocaleData(de)` + `LOCALE_ID` `'de'` für Zahlen/Datum.
- **Keine `TranslatePipe`:** Templates rufen `locale.t()` / `locale.format()` direkt auf (Signal-basiert, zoneless).
- **Fehlertexte:** `errorText(err)` verzweigt nur über den `error`-Code (Regexp-Whitelist, siehe §3): `invalid_input` → `message` als Text, `rate_limited` + `Retry-After` → `errors.rate_limited_wait` (Sekunden über `retryAfterSeconds`, siehe §3), Status `0` → `errors.network`, sonst `errors.<code>` bzw. `errors.unknown`. Typen in `core/api/api-error.ts` (`ApiError`, `isApiError`). Templates zeigen nie rohe Server-Codes.
- **Schlüssel-Prüfung:** `core/i18n/i18n-keys.spec.ts` scannt den Quelltext statisch – jeder verwendete Schlüssel und jeder Fehlercode aus `API.md` muss in `de.json` stehen.
- Weitere Sprache = neue `<lang>.json` + Eintrag in `DICTIONARIES`; sie muss **denselben Schlüsselsatz** wie `de.json` haben (derzeit gibt es nur `de.json`). ✅ Einheiten-Suffixe (`%`, `MB`, `W`, `↓`/`↑`) sind mit den Pipes aus dem Code gewandert (Schritt 7, `a29c04b`; Einheiten nur noch in `units.*`). Pure Pipes reagieren auf einen Sprachwechsel erst beim nächsten Wert (heute irrelevant, nur `de`).

## 8. Aufgabenliste (Reihenfolge)

Der zehnstufige Frontend-Umsetzungsplan ist abgeschlossen. Schritt 9 ergänzte den Ladezustand der Container-Seite (`1451eef`), Schritt 10 aktualisierte die Dokumentation. Container ohne Namen oder veröffentlichte Ports bleiben seit `b1ab786` bedienbar. Das letzte Frontend-Gate bestand mit Produktionsbuild und 282 Tests. Die initiale geschätzte Transfergröße betrug damals 83,28 kB. Heute sind es 93,94 kB (`feature/container-edit-page`, siehe §11 „Bundle“). Der statische Sicherheitsreview und der erweiterte Chromium-Test über `dockpitd` sind abgeschlossen. Die Ergebnisse und die noch offenen Browserfälle stehen unter „Frontend – Dashboard & Design“ in `docs/ROADMAP.md`.

1. Design-Grundlage: Tokens, Material-M3-Theme, DM Sans/DM Mono + Material-Icons lokal, `LocaleService` + `de.json`, CSP-Einstellungen aus §5.
2. `types.ts` mit `Frame`, `StaticInfo`, `DiskInfo`, `DockerSummary`, `ApiError`; Fehlerbehandlung über Codes (inkl. `Retry-After`).
3. `MonitorService` inkl. Ringpuffer + `historyVersion`, Referenzzählung, Sichtbarkeits-Logik, Zustandsautomat aus §3.
4. Kleine Bausteine: `Sparkline` (SVG-path), `Bar`, Pipes (`bytesPerSec`, `bytes`, `kib`, `watt`, `uptime`).
5. Kacheln CPU, RAM, Netzwerk, Laufwerke, Energie, Container als eigenständige Komponenten; Dashboard-Seite setzt sie zusammen.
6. Altes Polling im Dashboard entfernen.
7. Alte Polling-Endpunkte `/api/system/metrics` und `/api/system/info` im Backend entfernt.
8. Tests: `MonitorService` mit Fake-`EventSource` (Frames, `session` expired/revoked, Fehler → reconnecting, `too_many_streams` → unavailable, Referenzzählung, Ringpuffer-Überlauf + `historyVersion`); Komponententest Thread-Gruppierung mit `topology` (SMT 2 Threads/Kern, offline-Thread, ohne Frequenz); Fehlercode-Mapping inkl. 429.
9. Im Produktionsbuild wurden genau ein Stream, Reconnect nach TCP-Abbruch, Sitzungswiderruf im zweiten Browser-Tab und eine Konsole ohne CSP-Verletzung geprüft. In Chromium unter Xvfb schloss der echte Wechsel in einen anderen Tab den Stream. Die Rückkehr öffnete genau einen neuen Stream.

## 9. Abnahmekriterien

- Genau ein SSE-Request im sichtbaren Dashboard. Beim Tabwechsel schließt der Stream, bei Rückkehr öffnet er erneut. Die Daten kommen aus `stream`, `static`, `disks` und `docker/summary`. Die beiden letzten Requests laufen höchstens alle 30 s.
- Gesamtlast und alle Threads (inkl. Kern-Gruppierung) laufen flüssig im 1-Sekunden-Takt. Die Performance-Ziele gelten dem Server (CPU und RAM von `dockpitd` und Helper, siehe `ABNAHME-ZIELSERVER.md` Abschnitt 10), nicht dem Browser als Endgerät.
- Keine CSP-Verletzung in der Konsole (Build mit Produktionskonfiguration, ausgeliefert von `dockpitd`).
- VM ohne Sensoren: Energie-Kachel zeigt Erklärung, keinen Fehler.
- Ablauf der Session bzw. Logout in anderem Tab führt sauber zum Login, ohne Reconnect-Schleife.
- Dienst-Neustart: Anzeige wechselt auf „reconnecting“ und erholt sich selbst.
- Container-Seite: Lade-, Leer- und Fehlerzustand sind erkennbar. Bei einem vorübergehenden Listenfehler bleiben vorhandene Einträge sichtbar.

### Lokale Performance-Messung

> Hinweis (2026-12-17): Die Browser-Werte unten sind nur eine Beobachtung zum Endgerät und kein Abnahmekriterium. Maßgeblich sind die Server-Ziele.

Produktionsbuild über `dockpitd` und Loopback, Chromium unter Xvfb. Vom Navigationsstart bis zum ersten CPU-Wert im DOM dauerte ein normaler Reload im Median 379,8 ms (367,7–411,4 ms), mit Cache-Bypass 425,3 ms (416,4–446,8 ms), jeweils sieben Läufe. Das Ziel von etwa 300 ms wurde verfehlt. Der Sampler wartet beim ersten Abonnenten bereits 300 ms auf die zweite Messung für CPU- und Netzraten.

In der sichtbaren Thread-Ansicht beanspruchten alle Chromium-Prozesse über 20 Sekunden 4,85 % eines Kerns und der Hauptthread des Dashboard-Renderers 0,67 %. In der Kern-Ansicht lagen die Werte über 10 Sekunden bei 2,30 % und 0,59 %. Bei ausgeblendetem Tab sanken sie über 12 Sekunden auf 0,67 % und 0,01 %, der Stream war geschlossen. Das Ziel von unter 2 % für den ganzen Browser wurde in beiden sichtbaren Ansichten verfehlt. Die CPU-Kurve aktualisierte sich über 19 Intervalle in der Thread-Ansicht und neun in der Kern-Ansicht ungefähr einmal pro Sekunde. Der Browser meldete in diesen Zeitfenstern keine langen Tasks ab 50 ms.

## 10. Später (nicht Teil dieser Stufe)

- Container-Auslastung per eigenem Stream aus cgroup-Dateien (Backend-Aufgabe zuerst).
- Plattenlast (Durchsatz/IOPS), Temperaturen als weitere Kacheln im selben Stream.
- Einstellbares Intervall (250 ms–10 s) im UI, Anzeige „Aktualisierung alle x s“.
- Weitere Sprachen (zusätzliche `<lang>.json`).

## 11. Container bearbeiten – eigene Seite mit Formular (P1 `feature/container-edit-form`, Seite `feature/container-edit-page`, kompakt `feature/container-edit-compact`)

Design und Texte: `docs/specs/container-edit-form.md`. Backend-Vertrag: `docs/specs/container-edit.md` und `API.md`. Der Ablauf bleibt gleich: Vorschau, Auswirkungen und maskierte Änderungen, Namen eintippen, Apply-Job, Ergebnis oder Rollback. Das Formular ersetzt nur das JSON-Textfeld der Phase „Bearbeiten“. Seit `cc055df` ist die Bearbeitung eine eigene Seite und kein Dialog mehr.

- **Seite statt Dialog (seit `cc055df`):**
  - Lazy Route `/containers/:id/edit` hinter `authGuard`. Der Seitentitel kommt über den `Title`-Service. Bei `404` oder ungültiger ID zeigt die Seite einen Fehlerzustand.
  - `canDeactivate` mit `confirmLeave`: Bei ungesichertem Entwurf fragt der Leave-Dialog (`shared/leave-dialog`, Texte `edit.leave.*`), ob der Entwurf verworfen werden soll. Der erste Button ist „Bleiben“ und hat den Autofokus, Enter verwirft also nichts. Läuft ein Apply-Job, lautet er „Hier bleiben“ (`edit.leave.runningStay`). „Verwerfen“ ist als destruktive Aktion in `--bad` gesetzt, der Text in `--bg` erreicht 5,3:1 (`03cd988`). Beim Schließen oder Neuladen des Tabs warnt `beforeunload`.
  - Nach dem Laden liegt der Fokus auf der Seitenüberschrift `h2` (`tabindex="-1"`, ohne Ring). Der Containername wird über die vorhandene Live-Region angesagt.
  - `EditAvailability` merkt sich `edit_unsupported` bis zum Neuladen der App. Bei Wechsel der Rechte oder des Benutzers wird der Entwurf verworfen.
- **Layout der Seite (seit `a057c67`, Spaltenbreite und Polster seit `b5471bd` geändert, siehe „Kompaktes Layout“):** zentrierte Spalte `.edit-page` mit höchstens 960 px. So erreicht die Listenbreite (`app-row-list`) die 880 px des Mount-Rasters, die Container-Query misst `app-row-list`. Der Inhalt steht als Karte `.edit-body` (`--panel`, Radius `--r-lg`, Abschnittsabstand `--space-5`). Die Aktionsleiste `.edit-actions` klebt unten (`position: sticky`), mobil mit Safe Area. Unter 600 px steht der JSON-Schalter unter dem Titel. Die Konturen erreichen ≥ 3:1.
- **Bausteine (unter `features/containers/`):** `container-edit.ts` ist der Rahmen mit Titel, JSON-Schalter, Fehlerübersicht und Aktionen. Die Abschnitte sind eigene Komponenten (`app-edit-*`): Grunddaten (`edit-basics`), Netzwerk, Mounts, Ports (`edit-ports`), Variablen, Labels und Geräte. „Erweitert“ (`edit-advanced`) ist ein `@defer`-Chunk. `edit-section-head` liefert den Abschnittskopf mit Änderungszahl. Listen nutzen `shared/row-list` (Hinzufügen, Entfernen, Wiederherstellen, Fokus, Live-Region, Zähler).
- **Daten:** `ContainerEditService` kapselt `inspect`, `preview`, `apply` und `status`. Die Komponente nutzt kein `HttpClient` (`0639e14`). `EditSpec`-Typen stehen feldgleich zu `backend/internal/dockeredit/spec.go`. Ein Mapper überführt `EditSpec` in das Formularmodell und zurück. Client-Fehler tragen dasselbe Pfadformat wie Server-Verletzungen und lassen sich so den Feldern zuordnen (`dc4b39f`).
- **Modell:** Signal Forms (`form(model, schema)`) auf **einem** Entwurfsmodell, daneben ein eingefrorenes Original für Änderungsmarken und „Wiederherstellen“. `null` bedeutet „Wert aus dem Image“, `[]` bedeutet „ausdrücklich leer“. Beide bleiben beim Hin- und Rückweg erhalten. Die Client-Prüfung dient nur dem Komfort, der Server entscheidet. Beispiele sind Neustart-Wiederholungen 0–100 und Geräte nur aus `/dev/dri`, `/dev/dri/renderD<N>`, `/dev/dri/card<N>` und `/dev/net/tun`.
- **JSON-Expertenmodus (Sync-Regeln):** Formular → JSON serialisiert immer das aktuelle Modell. JSON → Formular ist nur bei gültigem JSON mit ausschließlich bekannten Schlüsseln möglich, sonst bleibt der Modus blockiert und der Fokus auf dem Schalter. Eine Vorschau aus dem JSON-Modus sendet den Rohtext. Der Schalter ist ein Button mit `aria-pressed` und sichtbarem Zustand (●/○).
- **Job-Polling und `403`:** Das Status-Polling läuft mit `NO_ELEVATION_PROMPT` und öffnet nie selbst den Passwortdialog. Bei `403 elevation_required` stoppt es und zeigt `edit.poll.elevation`. Erst „Status erneut abrufen“ fragt das Passwort ab (`requestElevation()`; der Interceptor hat die Ablehnung gemerkt, daher auch bei lokal noch gültiger Restlaufzeit) und setzt das Polling fort.
- **Maskierung:** Env-Werte kommen im Klartext aus `inspect`, das hinter dem Verwaltungszugriff liegt. Das Formular maskiert sie nur in der Anzeige und schließt Passwortmanager aus (`autocomplete="new-password"` u. a.). Der JSON-Modus zeigt alle Werte im Klartext, der Hilfetext weist darauf hin. Auch `createBody` in der Vorschau enthält Env im Klartext (Elena I-2). Labels, Command, Entrypoint und `healthcheck.test` erscheinen unmaskiert (Elena I-3 akzeptiert, Geheimnisse gehören in Env und nicht in Argumente). Preview-Anpassungen (`adjustments[]`) maskiert das Frontend nur über das Server-Feld `sensitive` (`EditAdjustment.sensitive`). Eine eigene Regex gibt es nicht mehr, der Server entscheidet nach derselben Regel wie bei `changes[].sensitive` (Elena I-1, `feature/edit-form-sensitive-adjustments`).
- **Reservierte Labels:** Schlüssel mit `com.docker.` oder `io.dockpit.` sind gesperrt. Gesperrt ist jeweils die erste Zeile mit diesem Schlüssel, abgeleitet aus dem Inhalt. Den Namen kann man ändern, die Bestätigung verlangt immer den aktuellen Namen. Seit L-2 blockiert der Server auch das Entfernen reservierter Labels (`label_reserved`).
- **Privilegierte Labels** (`traefik.`, `caddy`, `ofelia.`, `com.centurylinklabs.watchtower.`, `diun.`, `docker-volume-backup.`): Das Frontend kennt die Freigaben in `allowLabelPrefixes` nicht und sperrt diese Zeilen deshalb nicht. Hat das Original ein solches Label, zeigt der Abschnitt den Hinweis `edit.help.label.privileged`. Ob Ändern oder Entfernen erlaubt ist, entscheidet der Server (`label_privileged`).
- **Server-Befunde zu Labels:** `label_reserved` und `label_privileged` zu einer entfernten oder umbenannten Zeile haben im Formular keine Zeile mehr. Sie erscheinen als Abschnittsfehler der Labels mit Schlüsselname (`edit.validation.label.reservedRemoved` bzw. `privilegedRemoved`). Der Eintrag in der Fehlerübersicht springt zu `el-labels`. Der Fehler verschwindet bei jeder Label-Änderung, auch beim Zurücksetzen. Der JSON-Modus zeigt weiter den allgemeinen Text ohne Schlüssel (offen). Ebenfalls offen ist eine Härtung, die Label-Befunde anderer Codes ohne Zeile an die Liste hängt. Heute ist dieser Fall nicht erreichbar.
- **A11y:** Kontextlabels an Feldern und Zeilenaktionen, `aria-invalid`/`aria-describedby` je Feld, Fehlerübersicht in `role="alert"`, eine `aria-live="polite"`-Region je Seite, Fokusführung nach Spec §10. Der Fokusring nutzt `outline` statt `box-shadow`, damit er unter `forced-colors` sichtbar bleibt. Zielgröße 44 px bei Touch, 32 px im Kompaktmodus (siehe „Dichte und Raster“). Layout über Container-Queries (720/600 px). Seit `083f6bf` sind 44 px in Headless-Chromium gemessen (damals noch im Dialog). Offen sind die Prüfung unter `forced-colors` und die zugeklappten Checkboxen (Mounts „Nur lesen“, Erweitert) im Browser.
  - Seit `03cd988`: Die Aktionsleiste ist unter `forced-colors` und `prefers-reduced-transparency` opak. Die Fehlerübersicht zeigt den Fokusring am Kasten. `prefers-reduced-motion` gilt für die ganze Seite einschließlich der Select-Panels. `h2`/`h3` mit `tabindex="-1"` zeigen beim programmatischen Fokus keinen Ring.
  - Seit `d6d1fa6`: Die Änderungsmarke in `row-list` bleibt unter `forced-colors` sichtbar.
  - Mobil hält `scroll-padding-block-end` das Fokusziel frei von der sticky Leiste (WCAG 2.4.11), auch bei zweizeilig umbrechender Leiste.
- **`readOnly`-Standard unter `/home/` (R1, seit `63dbcbd`):** Neue Bind-Mounts mit einer Quelle unter `/home/` stehen standardmäßig auf „Nur lesen“. Das gilt nur für neue Zeilen. Solange der Nutzer das Kästchen nicht berührt hat, folgt es dem Standard in beide Richtungen. Eine Wahl des Nutzers bleibt erhalten. Der Server warnt bei Schreibzugriff weiter in der Vorschau.
- **Texte (seit `0a66457`, Jelena):** `edit.leave.*` für den Leave-Dialog, neu `edit.leave.runningStay` „Hier bleiben“. `applyUncertain` und `jobMissing` verweisen nicht mehr auf das „Audit-Log“. Die Begriffe „Protokoll“ und „Audit-Log“ sind in der Oberfläche noch uneinheitlich (z. B. `confirm.audit`), offen als Produktfrage in `ROADMAP.md`.
- **Scroll-Modell im Dialog (historisch, `083f6bf` bis `cc055df`; die Seite scrollt im Dokument):** Es gibt genau einen Scroller, `.edit-body`. Der Host `.edit-shell` ist eine Flex-Spalte, die Surface hat `overflow: hidden`, `.edit-body` hat `overscroll-behavior: contain`. Kopf und Aktionsleiste bleiben fixiert. Die Aktionsleiste hat eine Trennlinie, unter `forced-colors` in `CanvasText`. Die Desktop-Höhe ist fest `min(880px, 100dvh − 48px)`, unter 600 px bleibt das Vollbild unverändert. Vorher scrollten `mat-dialog-content` (65vh) und die Surface ineinander, der Host war kein Flex-Container und die visually-hidden-Live-Region dehnte die Surface. Dagegen hilft `position: relative` auf `.edit-body`. Die JSON-Textarea wächst mit dem Inhalt (`field-sizing: content`, Fallback per `@supports`). Messung in Headless-Chromium gegen ein Mock-Backend (1280×800 und 390×844): Nach 40 Wheel-Schritten hat die Surface `scrollTop` 0.
- **Dichte und Raster (seit `083f6bf`, Größen seit `1ec4ee9`, seit `b5471bd` drei Stufen, siehe „Kompaktes Layout“):** Die Größen hängen vom Zeigegerät ab, `form-field-density(-3)` gibt es nicht mehr. Die Modus-Variablen `--ed-*` (seit `cc055df` am Seitenrahmen statt am `.edit-dialog`) steuern Steuerhöhe und Schrift. Standard (Touch) sind 44 px Steuerhöhe und 16 px Feldtext, damit iOS nicht zoomt. Kompakt gilt nur unter `@media (pointer: fine) and (not (any-pointer: coarse))` mit 32 px und 13 px, Laptops mit Touchscreen bleiben damit bei 44 px. Die Media-Query schaltet nur die Variablen um. Alle Ziele sind ≥ 24 px (WCAG 2.5.8). Feld- und Buttonhöhe sind je Modus gleich, Zeilenaktionen stehen bündig. Das entspricht der Regel in `.claude/rules/angular.md` (seit 2026-11-28 auf Nutzerentscheid: coarse ≥ 44 px, fine ≥ 32 px, nie < 24 px). Ports, Labels und Mounts nutzen ein Spaltenraster. Mounts erst ab 880 px Listenbreite und nicht für tmpfs. Unter 600 px erscheinen die Zeilen als Karten. Der Kopf ist ein Grid mit Titel und JSON-Schalter in einer Zeile, unter 600 px steht der Schalter seit `a057c67` unter dem Titel. Die Label-Regel der Checkboxen traf vorher den `mdc-form-field`-Wrapper, jetzt ist das Label ausgerichtet. Offen: Auf Mobilgeräten ist der Kopf 119 px statt höchstens 96 px hoch, weil der Hinweis zum JSON-Modus dreizeilig umbricht. Die Lösung ist kürzere Copy (Jelena).
- **Bundle:** main 317,45 → 335,21 kB roh (+~5 kB Transfer durch geteilten Signal-Forms-Code und die `@defer`-Laufzeit). Chunk `container-edit` 63,10 kB, `edit-advanced` 7,76 kB Transfer. Gate: `ng build` grün, `ng test` 489/489. Nach der Folge zu L-2/I-1: `ng test` 549/549. Maskierung fail-closed: Einträge ohne `sensitive` gelten als vertraulich (Elena S-1). Stand `feature/container-edit-page`: initial 346,23 kB roh, 93,94 kB übertragen (`main` `d38c84c`: 93,62 kB), `ng build` ohne Budget-Warnung, `ng test` 582/582. Der Anstieg von etwa 83,3 auf 93,6 kB übertragen liegt vor diesem Branch (zwischen `b1ab786` und `d38c84c`), die Ursache ist noch nicht eingegrenzt (offen in `ROADMAP.md`).
- **Budget `anyComponentStyle` (seit `083f6bf`):** Die Warngrenze steigt von 4 auf 6 kB, die Fehlergrenze bleibt 8 kB. `container-edit.scss` hat 5,6 kB und wird nur im lazy Dialog-Chunk geladen. Gate: `ng build` ohne Warnung, `ng test` 553/553. Seit `1ec4ee9` bleibt die Grenze unverändert und alle Stylesheets liegen unter 6 kB: `container-edit` 5,4 kB, `container-edit-theme` 4,8 kB, `row-list` 2,3 kB. Gate: `ng build` ohne Warnung, `ng test` 556/556.
- **Apple-Stil im Edit-Dialog (seit `1ec4ee9`, Spezifikation Isabel, Umsetzung Kilian):** Anlass war das Nutzerfeedback „Apple-Style wie alles andere, Inputfelder und Schriften zu groß, alles kleiner.“
  - **Theme-Partial:** Die Material-Overrides liegen in `container-edit-theme.scss`, dem zweiten Eintrag in `styleUrls` von `ContainerEdit`. Sie werden lazy mit dem Chunk der Bearbeiten-Seite geladen (bis `cc055df` mit dem Dialog-Chunk) und decken form-field, select, checkbox, slide-toggle, button-toggle und Buttons ab. Die Overrides sitzen am `.edit-dialog` und zeigen auf `--ed-*`. Die Select-Panels erhalten über `MAT_SELECT_CONFIG` die `overlayPanelClass` `edit-select-panel`. Das gilt auch für die Unterkomponenten und das per `@defer` geladene „Erweitert“.
  - **Felder und Zustände:** Ruherand `#5f6b7c` auf der Feldfläche `--bg` (≥ 3:1, WCAG 1.4.11). Fokus mit 2 px Rand in `--accent` und Glow `--accent-glow`, Fehler in `--bad` mit `--danger-glow`.
  - **Typografie:** Titel 17/600, Abschnitte 15/600 (Touch 16), Labels 13/500 (Touch 15), Feldtext 13/20 (Touch 16/24), Hinweise 12/16 (Touch 13). Die Fließtextfarbe bleibt Materials `--muted` (Teamlead-Entscheidung).
  - **Buttons:** Pillenform. Primär filled, Sekundär (Schließen, Zurück) outlined, „+ hinzufügen“ tonal, Zeilenaktionen als Text-Buttons in `--muted`.
  - **Listen und Netzwerkmodus:** `row-list`-Zeilen liegen auf `--hover`. Zugeklappte Zeilen (`.is-collapsed`, ab 600 px) setzen Zusammenfassung und Aktionen auf eine Mittellinie. Der Netzwerkmodus erscheint unter 600 px als vertikale Liste über die volle Breite mit Trennern oben (iOS-Muster). Unter `forced-colors` erhält die Auswahl einen zusätzlichen Ring.
  - **Tokens:** Neu in `styles.scss` sind `--r-lg` 22px, `--accent-glow` und `--danger-glow`, ohne Wirkung auf den Rest der App. Bestehende Tokens, Radien und die Schrift bleiben unverändert, DM Sans fehlt weiterhin (eigener globaler Schritt, siehe `ROADMAP.md`).
  - **Gate:** `ng build` ohne Warnung, `ng test` 556/556, Headless-Chromium-Messung in beiden Größenmodi.
- **Kompaktes Layout (Branch `feature/container-edit-compact`, Spec `docs/specs/container-edit-form.md` §13, Spezifikation Isabel `d3386ed`, Texte Jelena `287efa1`/`322f8de`, Umsetzung Kilian):** Anlass war das Nutzerfeedback „alles zu groß, Felder zu breit, zu wenig Rand; wie lege ich eine eigene IP fest?“ mit Unraid als Referenz.
  - **Raster (`b5471bd`):** Die Spalte ist höchstens 880 px breit statt 960 px. Die Karten erhalten ihr Polster über `--ed-card-pb` und `--ed-card-px`. Labels stehen in einer rechtsbündigen Spalte von 12rem links neben dem Feld. Feldbreiten setzen die Klassen `.w-*`, Felder laufen nicht mehr über die volle Breite.
  - **Drei Dichtestufen (`b5471bd`):** Handy mit 16 px Feldtext (kein Zoom unter iOS), Touch-Laptop mit 44 px Steuerhöhe und 14 px, Maus mit 32 px und 13 px. Die Maus-Stufe gilt weiter nur unter `(pointer: fine) and (not (any-pointer: coarse))`. Meldet ein Browser `any-pointer: coarse`, erscheint die Touch-Laptop-Stufe mit 44 px. Das betrifft vermutlich auch den Browser des Nutzers.
  - **Drittes Stylesheet (`b5471bd`):** Die Formularregeln liegen in `container-edit-form.scss`, dem dritten Eintrag in `styleUrls` neben `container-edit.scss` und `container-edit-theme.scss`. So bleibt jedes Stylesheet unter der Warngrenze von 6 kB für `anyComponentStyle`. Das Budget ist unverändert.
  - **`row-list` (`3081f53`):** Haarlinien statt Flächen, kompaktere Zeilen, kein Zähler „0 / n“ bei leerer Liste. Der neue Modus `block` zeigt jeden Eintrag als offenen Block ohne Zuklappen.
  - **Ports (`b17f197`):** Der verwaiste Hinweis und das leere Label sind behoben. Die Zeilen heißen „Image-Ports“ und „Veröffentlichte Ports“.
  - **Netzwerk (`0d0930e`):** Je Netzwerk ein offener Block (`row-list` im Modus `block`) mit Name, IPv4, IPv6, MAC und Aliasen. Im Modus `custom` erscheint automatisch ein Block. Zu `bridge`, `host` und `none` stehen eigene Hinweise. „Eigenes Netzwerk verwenden“ beantwortet die Frage nach der festen IP.
  - **Netzwerkliste (`2e88aca`):** Die Auswahl lädt `GET /api/docker/networks` (Backend-Branch `feature/docker-networks-endpoint`, siehe `API.md`) und bietet nur bearbeitbare Netze an. Ein Name, der nicht in der Liste steht, bleibt mit Hinweis erhalten. Schlägt das Laden fehl, wird das Feld zu Freitext. Der Subnetz-Hinweis am IP-Feld kommt aus `ipam`. Der Server-Befund `ip_requires_subnet` erscheint als `edit.validation.network.noSubnet`.
  - **Gate:** `ng build` ohne Budget-Warnung, initial 93,88 kB übertragen, `ng test` 600/600.
  - **Offen:** Sichtprüfung im Browser durch den Nutzer, im Container fehlt Chrome. Optional eine Vorprüfung „Adresse im Subnetz“ im Client. Spec §13.7 Schritt 6 (Labels und Geräte nach „Weitere Einstellungen“).

## 12. Container anlegen und duplizieren (Branch `feature/container-create`)

Backend-Vertrag: `docs/specs/container-create.md` und `API.md` „Einzelcontainer anlegen“. Formular-Abweichungen: `docs/specs/container-edit-form.md` §13.8.

- **Route:** lazy `/containers/new` hinter `authGuard`, dieselbe Seite wie Bearbeiten im Modus `create`. Duplizieren über `/containers/new?from=<id>`: Die Seite lädt `GET …/{id}/edit` der Vorlage. Hat die Vorlage Policy-Befunde (außer `state_*`/`edit_in_progress`, auch `compose_managed`), wird nicht dupliziert und die Gründe stehen da. `duplicateOf` geht nur zu Audit-Zwecken mit `apply`.
- **Mapper `features/containers/edit/create-spec.ts`** (reine Funktionen ohne Angular, Vitest; `emptyCreateSpec()` für leeres Anlegen): leert Name, `hostname` (→ `null`), je Netzwerk IPv4/IPv6/MAC und `ports[].hostPort` (`hostIp` bleibt); entfernt Labels mit `com.docker.compose.` und `io.dockpit.` (ohne Groß-/Kleinschreibung) und Volume-Mounts mit 64-hex-Quelle (anonyme Volumes). Alles andere bleibt; andere `com.docker.*`-Labels zeigt das Formular vorab als gesperrt.
- **Formular:** Änderungsmarken aus, Zurücksetzen-Modus `template` (Duplizieren) bzw. `none` (leer). Namensvorschlag `<name>-2`, `-3` … per Button. Option „Nach dem Anlegen starten“ (Standard an), Wartezeit nur bei Start sichtbar. Nach Apply Fokus auf `#edit-job-status`.
- **Liste:** Button „Neu“ in der Container-Liste und Menüeintrag „Duplizieren“. „Neu“ ist gesperrt (fokussierbarer Button mit sichtbarem Grund `containers.newUnavailable`), wenn Bearbeiten auf dem Server nicht verfügbar ist (`availability.unavailable()`). „Duplizieren“ ist zusätzlich bei Compose-Containern und bei `edit_unsupported` für diesen Container gesperrt. Verwaltungszugriff wird erst bei der Vorschau verlangt; Policy-Befunde der Vorlage zeigt die Seite `/containers/new?from=` statt des Formulars. Gesperrte Menüeinträge nutzen `disabledInteractive`, bleiben also fokussierbar und tragen den Grund.
- **Erfolg:** Die Erfolgsmeldung nach dem Anlegen wird per Router-State übergeben, nicht über die URL (kein Text in Adresse oder Verlauf-URL).
- **Bundle:** initial ≈ 93,96 kB übertragen (geschätzt, vorher 93,84 kB), `main` roh 336,27 kB unverändert. Der Anlegen-Code liegt im lazy Chunk der Bearbeiten-Seite.

## 13. Image laden und geprüfter Start (Phase B, Branch `feature/image-pull`)

Backend-Vertrag: `docs/specs/image-pull.md` §9 und `API.md` „Image laden“ sowie „Geprüfter Start“. Commits `8e78ace` (Pull-Oberfläche), `61e9800` (Startergebnisse), `d8b6959` (Texte Jelena, `containers.restartStopTimeout`).

- **Komponente `app-image-pull`** (`features/containers/pull/`): per `@defer` unter dem Feld „Image“ in den Grunddaten (`EditBasics`), damit auf `/containers/new`, beim Duplizieren und beim Bearbeiten. Sie erscheint nur, wenn die Vorschau `image_missing` meldet. `GET …/pull/config` lädt erst dann (nicht beim Öffnen des Formulars, Abweichung von Spec §9 zugunsten weniger Requests). Bei `enabled: false` gibt es keinen Button, sondern `pull.disabled.policy` bzw. `pull.disabled.unavailable`.
- **Vorprüfung im Client:** eigener Normalisierungs-Mapper wie im Helper (nur Anzeige, der Helper entscheidet). Zeigt „Wird geladen: `docker.io/library/nginx:1.27` (Plattform des Servers)“. Ohne Tag/Digest ist der Button gesperrt (`pull.ref.ref_tag_required`), bei fremder Registry erscheint die Liste aus `config` (`pull.registries`). Bei `name:tag@digest` der Hinweis `pull.pinned`.
- **Ablauf:** kurze Bestätigung ohne Namenseingabe (additiv, `pull.start.question`), dann `POST …/pull`. Fortschritt mit Phase, „x von mindestens y“ bis `extracting`, Layer `done/total` (mit `cached`), `role="progressbar"` mit `aria-valuetext`, ohne `aria-valuenow`, solange `total` unsicher ist. Abbrechen mit Rückfrage (`pull.cancel.*`).
- **`ImagePullService`:** hält die laufende `jobId` je Sitzung als Signal und besitzt die `EventSource` auf `…/{jobId}/stream`. Verlassen und Wiederöffnen des Formulars nimmt den Stream wieder auf. Höchstens 5 Reconnects, danach `pull.stream.unavailable` mit „Erneut verbinden“. `event: error` mit `elevation_required` → `pull.stream.elevation`, nach erneuter Erhöhung neu verbinden; `not_found` bzw. Status `404` → `pull.stream.lost`.
- **Nach dem Laden:** Bei `pulled` oder `409 image_present` erstellt das Formular die **Vorschau** erneut (nie automatisch Anlegen oder Übernehmen), aber nur, wenn das Image-Feld seit dem Start unverändert ist. Ein Pull für eine alte Referenz bleibt sichtbar, wird aber nicht mehr zugeordnet. `failed`/`cancelled` zeigen `pull.code.<code>` (bei `platform_unavailable` zusätzlich `pull.code.imageKept`), der Button ist wieder aktiv.
- **Kein Pull im JSON-Modus:** Im JSON-Expertenmodus erscheint „Image laden“ nicht (offen in `ROADMAP.md`).
- **Containerliste (geprüfter Start):** `200 {"result":"unverified"}` → Warnung `containers.startUnverified`. `422 policy_violation` → „Start verweigert“ (`containers.startRefused`) mit den Befunden, `422 edit_unsupported` → `containers.startUnsupported`, mit Befund `restart_stop_timeout` → `containers.restartStopTimeout`. `503 start_check_unavailable` über `errors.start_check_unavailable`.
- **Texte:** `pull.*` und `containers.start*` von Jelena, neue Fehlertexte `errors.pull_unsupported`, `registry_insecure`, `insufficient_space`, `pull_busy`, `image_present`, `start_check_unavailable`. Job-Codes laufen über `pull.code.*`, nicht über `errors.*`. Keine Rohtexte, kein `[innerHTML]`.
- **Gate:** `ng build` grün, initial 93,89 kB übertragen (vorher 93,96), `main` roh 336,50 kB, `ng test` 749/749.
- **Offen:** Sichtprüfung im Browser (im Container fehlt Chrome), Pull aus dem JSON-Modus.

## 14. Einzelcontainer entfernen (Phase C, Branch `feature/container-remove`)

Backend-Vertrag: `docs/specs/container-remove.md` §12 und `API.md` „Einzelcontainer entfernen“. Commits `42cb657` (Service, Fehlerabbildung, Dialog), `5a1adc2` (Liste und Bearbeiten-Seite), `346f26d` (Texte Jelena), `0aa2fb9`, `bf25d57`, `a245dcd` (Design- und a11y-Abnahme Isabel D-1–D-19 ohne D-18).

- **`ContainerRemoveService`** (`core/api/container-remove.service.ts`, Typen in `core/api/container-remove.ts`): `preview(id)` sendet `POST …/{id}/remove/preview` **ohne Body** (sonst `400 bad_request`), `remove(id, {confirmNonce, confirmName})` sendet nur diese zwei Felder und erwartet `204`. JSON-Antworttyp, damit Fehlerkörper geparst ankommen. CSRF und `403 elevation_required` erledigt der Auth-Interceptor. `REMOVABLE_STATES` (`exited`, `created`, `dead`) und `REMOVE_WARNINGS` stehen ebenfalls dort.
- **`RemoveLauncher`** (`features/containers/remove/remove-launcher.ts`, `@Service()`): gemeinsamer Einstieg für Liste und Bearbeiten-Seite. Ohne Verwaltungszugriff öffnet er zuerst den Erhöhungsdialog (Abbruch → `cancelled`). Danach fordert er die erste Vorschau an und lädt **parallel** den Dialog-Chunk. Ergebnis ist ein `RemoveOutcome`: `removed`, `uncertain`, `gone`, `stop`, `failed` oder `cancelled`, Texte schon übersetzt. Scheitert die erste Vorschau (z. B. `remove_refused`, `container_not_stopped`), öffnet kein Dialog, der Aufrufer zeigt den Text.
- **Dialog `app-remove-dialog`** (`remove-dialog.ts`, lazy Chunk `remove-dialog` ≈ 5 kB übertragen, mit `remove-errors.ts`): `MatDialog` mit `role="alertdialog"`, `aria-labelledby` auf den Titel, `aria-describedby` auf die Zusammenfassung, Autofokus auf das Namensfeld, `restoreFocus`. Inhalt:
  - Kopf mit Image, Zustand (`remove.state.*`), Exit-Code, angelegt/beendet am.
  - Warnungen aus `warnings[]` in fester Reihenfolge (`remove.warning.*`, Größe über `formatBytes`, Namen der abhängigen Container, Sicherungsname bzw. `*_unnamed`-Varianten ohne Namen).
  - **„Bleibt erhalten“** mit benannten und anonymen Volumes (Marke „verwaist“), Host-Ordnern (Quelle → Ziel, „nur lesen“), Netzwerken und Image; gekürzte Listen über die `…Truncated`-Flags (`remove.truncated`). Fester Hinweis `remove.keepNote` „Volumes und Daten in Host-Ordnern bleiben erhalten.“
  - **„Geht verloren“** mit Container-Konfiguration und Container-Schicht (Größe oder „unbekannt“).
  - Befehlsvorschau `calls[0]` als Text in `<pre><code>` in einem eingeklappten `<details>`, dazu `remove.commandNote`.
  - Namenseingabe über Signal Forms. „Endgültig entfernen“ (destruktiv in `--bad`) ist nur bei **byte-genauer** Übereinstimmung mit `confirmName` aktiv, ohne Trimmen und ohne Toleranz bei Groß- und Kleinschreibung.
  - Alle Serverwerte (Namen, Pfade, Projekt) nur als Text gebunden, kein `[innerHTML]`. Während einer Anfrage sind Escape und Klick auf den Hintergrund gesperrt (`disableClose`).
- **Countdown und Nonce:** Restzeit aus `expiresAt` über `createCountdown` (`remove.expiresIn`, `aria-live="off"`). Liegt der Wert außerhalb von (0, 120 s] (Uhr des Browsers weicht ab), zählt der Dialog 115 s. Nach Ablauf ist der Button gesperrt, es erscheinen `remove.expired` und „Vorschau neu laden“. Jede Fehlerantwort auf `remove` gilt als verbrauchte Nonce: erst eine neue Vorschau macht den Dialog wieder bestätigbar.
- **Fehlerabbildung (`remove-errors.ts`):** verzweigt nur über Status und `error`, Server-`message` wird nie angezeigt.
  - `denied`, `conflict` → Vorschau automatisch neu laden, der Grund bleibt mit „Die Vorschau wurde neu geladen.“ stehen, der Name ist neu einzutippen.
  - `busy`, `rate_limited`, `too_many_confirmations` → „Vorschau neu laden (n s)“ nach `Retry-After` (nur Ganzzahl, höchstens 30 s, Standard 2 s). Bei `busy` bleibt der eingetippte Name, wenn der Name gleich bleibt.
  - `container_not_stopped` → Hinweis und Aktion „Container stoppen“ (nur in der Liste, eigener Klick mit der normalen Stopp-Bestätigung, nie automatisch). `state=paused` und `removing` haben eigene Texte.
  - `remove_refused` → Projektname nur nach der Regel `^[a-z0-9][a-z0-9_-]{0,62}$` als Text, sonst „Compose-Stack“ bzw. „Swarm-Dienst“.
  - `remove_timeout`, `504` oder keine Antwort bei `remove` → Dialog schließt, Liste lädt neu, Hinweis (`uncertain`). `not_found` → Dialog schließt, Liste lädt neu (`gone`).
  - Übrige Codes über `remove.error.<code>` bzw. `errors.<code>`.
- **Containerliste:** Menüeintrag „Entfernen …“ nur bei `exited`/`created`/`dead`, sonst gesperrt mit Grund („Entfernen · erst stoppen“). Compose-Container (`composeProject`) sind gesperrt („Entfernen · über den Stack“). Swarm-Container erkennt die Liste nicht, sie sperrt erst die Helper-Antwort `remove_refused`. Nach `removed` Meldung `containers.removedNotice` „Container „{name}“ wurde entfernt. Volumes bleiben erhalten.“ und neues Laden der Liste.
- **Bearbeiten-Seite:** Bereich „Gefahrenzone“ (`edit.danger.*`) am Seitenende mit Hinweis und Button „Container entfernen …“, gesperrt mit Grund bei nicht gestopptem Zustand oder Stack-Container. Nach Erfolg zurück zur Liste, der Name geht per Router-State mit (Docker-Namensregel geprüft, nicht über die URL). Eine Stopp-Aktion gibt es hier noch nicht (`canStop: false`).
- **Texte:** `remove.*`, `containers.remove*`, `edit.danger.*` (Jelena folgt mit dem Feinschliff); neue Fehlertexte `errors.container_not_stopped`, `remove_refused`, `remove_unsupported`, `remove_unavailable`, `remove_timeout` für den Abgleich mit `API.md` (`i18n-keys.spec`).
- **Design/a11y (Isabel):** Fokus startet auf dem Titel (`autoFocus: 'first-heading'`), Warnungen als eigener Abschnitt mit Überschrift in `aria-describedby`, Fokus nach Fehlern zurück aufs Namensfeld, einmalige Ansage 20 s vor Ablauf (`remove.expiresSoon`), Countdown m:ss (ab 30 s in `--warn`), getippter Name bleibt beim Neuladen nach Ablauf, Zielgrößen 44/32 px, Name in Monospace, Image nur unter „Bleibt erhalten“. Bearbeiten-Seite: bei `gone`/`uncertain` Entwurf verwerfen und Fehlerzustand mit Zurück-Link (`uncertain` in Warnfarbe); Hinweis `edit.danger.dirty` bei ungespeicherten Änderungen. Liste: Trennlinie vor „Entfernen …“, Fokus nach Erfolg auf `h2#containers-title`.
- **Gate:** `ng build` grün, initial 93,85 kB übertragen (vorher 93,95), lazy Chunk `remove-dialog` 5,53 kB, `ng test` 805/805.
- **Offen:** Sichtprüfung im Browser (im Container fehlt Chrome), Stopp-Aktion auf der Bearbeiten-Seite, Swarm-Kennzeichen in der Listen-API.

## 15. Stacks (Meilenstein 0.5, Phase D6)

Verträge: `docs/specs/stack-ui.md` (Design, Isabel), `docs/specs/stack-ui-copy.md` (Texte, Jelena), `docs/specs/stack-apply.md` §17/§18 und `API.md` „Stacks“. D6a umfasst Liste, Neuanlage und Editor. D6b ergänzt Bereitstellung, Verwerfen und die Verweise auf Stack-Editoren aus der Container-Oberfläche.

- **`StackService`** (`core/api/stack.service.ts`, `@Service()`, Typen und Prüfungen in `core/api/stack.ts`): alle zehn Routen (`list`, `status`, `get`, `save`, `validate`, `preview`, `apply`, `discardPreview`, `discard`, `job`). Gibt Promises zurück, **ohne Cache und ohne Signal-Zustand** (E5). Name (`^[a-z0-9][a-z0-9_-]{0,31}$`, ohne `-dockpit-bak-`) und Job-ID werden vor jeder Anfrage geprüft (`StackInputError`, keine Anfrage). Jede Antwort wird gegen die Form aus `API.md` geprüft (`StackResponseError` → `errors.unknown`), Befunde werden auf `code`, `path`, `line`, `column`, `service`, `relatedLine` reduziert, `message` des Jobstatus wird nicht übernommen. Bodies enthalten nur die vertraglichen Felder.
- **`NO_ELEVATION_PROMPT`** (`HttpContextToken` im Auth-Interceptor): `job()` setzt es, damit ein `403 elevation_required` beim Polling keinen Passwort-Dialog öffnet (D4-3, stack-ui.md D-12). Die Ablehnung merkt er sich trotzdem (`rejectElevation()`), ohne `elevated()` zu ändern: die nächste ausdrückliche Anforderung fragt das Passwort ab. Der Pull-Strom (`EventSource`, nicht über den Interceptor) meldet sie selbst.
- **Liste `/stacks`** (`features/stacks/stack-list`, lazy Chunk ≈ 3,7 kB übertragen): `stacksResource` (`httpResource` mit `parse: parseStackList`, nur E7-Daten), Neuladen alle 5 s nur bei sichtbarem Tab (`reloadEvery`), letzte Liste bleibt bei Fehlern stehen. Je Stack ein `article` mit Link, Marken (Ablage fehlerhaft, wird bereitgestellt, Entwurf nicht bereitgestellt) und Hinweisen (Entwurf weicht ab, letztes Ergebnis außer `applied`, verwaiste Dienste). Dienste mit `shared/container-status` (Form und Text, nie nur Farbe), Drift in `--warn`. Abschnitt „Nicht von Dockpit verwaltet“ als Text ohne Links. `stack_unavailable` sperrt „Stack anlegen“ fokussierbar mit sichtbarem Grund, `dockerUnavailable` blendet die Dienstzeilen aus.
- **Editor `/stacks/:name` und Neuanlage `/stacks/new`** (`features/stacks/stack-editor`, eine Seite, lazy Chunk ≈ 16,4 kB übertragen, `canDeactivate: [confirmLeave]`, `new` vor `:name`):
  - Natives `textarea` (Monospace, `spellcheck`/`autocorrect` aus, `wrap="off"`, feste Zeilenhöhe `--ed-mono-lh`). Tab/Umschalt+Tab rücken um zwei Leerzeichen ein bzw. aus (mehrzeilig je Zeile), über `execCommand('insertText')` mit Rückfall `setRangeText`. **Esc, dann Tab** verlässt das Feld; der Hinweis steht immer sichtbar darunter und wird nach Esc hervorgehoben (WCAG 2.1.2). Strg/Cmd+S speichert. Zeile:Spalte und Größe in UTF-8-Bytes, über 256 KiB sind Speichern und Prüfen gesperrt.
  - Reine Zeilenarithmetik in `yaml-text.ts` (kein YAML-Parser): Position, Zeilenbereich, Einrücken, `findServiceLine` für `?service=` (Dienstnamenregel aus `stackspec`, der Parameter wird danach per `replaceUrl` entfernt), Gerüst `scaffoldYaml`.
  - Speichern mit `baseRevision`; `stack_revision_conflict` zeigt „Neu laden“ (bei ungespeichertem Text erst die Rückfrage) und „Meine Fassung kopieren“. Prüfen sendet den ungespeicherten Text. Befundliste: Texte `stackFindings.<code>`, sonst Katalog der Bearbeiten-Seite (lazy), sonst `form.invalid`, nie der rohe Code; Klick wählt die Zeile ab der Spalte; Hinweis „veraltet“ nach Änderungen; Fehlerrahmen nur bei `yaml_invalid`, `stack_invalid`, `policy_violation` bzw. `valid: false`.
  - Neuanlage: Name per Signal Forms (`stack-name.ts`): Regel wie das Backend, „new“ gesperrt (F-1), Vorprüfung gegen Liste und `unmanagedProjects`, Server-Ablehnung `stack_exists`/`stack_name_foreign` am Feld. Das Gerüst ergibt kein `yaml_invalid` (F-3, am echten `stackspec` geprüft: nur `invalid_value` für das leere Image). Nach dem Anlegen Wechsel zum Editor mit `replaceUrl`; im Router-State gehen nur geprüfte Befunde mit, **nie** der YAML-Text.
  - Laden ohne Verwaltungszugriff: Abbruch des Erhöhungsdialogs zeigt „Verwaltungszugriff anfordern“, kein automatischer Loop. `state: broken` → Meldung, Textfeld schreibgeschützt, Aktionen gesperrt.
- **Vorschau und Bereitstellen:** Der Editor fordert die Vorschau für die gespeicherte Revision und eine Wartezeit von 10 bis 120 Sekunden an. Der lazy Dialog maskiert sensible Änderungen einzeln und setzt jede Aufdeckung beim Neuladen zurück (D5-6). `rollback_data_compat` steht zuerst beim betroffenen Dienst und im Kasten „Wichtig“ (E8). „Sicherungen behalten“ lädt eine neue Vorschau mit eigener Nonce. Countdown und exakte Namenseingabe steuern die Bestätigung.
- **Fehlende Images:** Die Pull-Kette lädt gleiche Referenzen zusammengefasst nacheinander. Nur bei unverändertem Entwurf fordert der Editor erneut eine Vorschau mit derselben Revision und Wartezeit an. Bleiben dieselben Images offen, erscheint ein Hinweis.
- **Job-Fortschritt:** `StackJobs` hält Job-IDs pro Stack nur im Speicher. Beim erneuten Öffnen des Editors kann das Polling weitergehen. `403 elevation_required` stoppt das Polling. Erst die Nutzeraktion fordert das Passwort an, auch bei lokal angezeigter Restlaufzeit (D4-3). Phase, Ergebnis und Rollback-Hinweise kommen aus dem i18n-Katalog. Der Parser verwirft den Servertext und erkennt die feste E8-Statusvariante für den Hinweis auf möglicherweise migrierte Daten.
- **Entwurf verwerfen:** Die Aktion erscheint für nicht bereitgestellte Stacks, auch für übernommene; hängen noch Container oder Netzwerke daran, meldet der Server `stack_deployed`. Der Dialog zeigt die gespeicherte Revision, verbleibende Volumes samt Namenswarnung und verlangt eine exakte Namenseingabe. Nach Erfolg leert der Editor den Entwurf. Die Liste zeigt die Rückmeldung und fokussiert ihre Überschrift.
- **Stack entfernen** (`docs/specs/stack-remove.md`, `features/stacks/stack-remove-dialog/`, lazy): „Stack entfernen …“ in der Gefahrenzone des Editors, sobald der Stack bereitgestellt oder übernommen ist oder ein `lastOutcome` hat, nicht bei `broken`.
  - Typen und Prüfung der Vorschau in `core/api/stack-remove.ts`, Routen `removePreview` und `remove` in `StackService`. `remove` setzt `NO_ELEVATION_PROMPT`, wird also nie automatisch wiederholt.
  - „Wird entfernt“ und „Bleibt erhalten“ (mit Grund), Warnungen ausgeklappt, `uncheckedStacks` auch ohne Volume-Wahl, Docker-Aufrufe aufklappbar, Countdown, byte-genaue Namenseingabe.
  - „Volumes dieses Stacks löschen“ ist standardmäßig aus. Umschalten holt eine neue Vorschau und leert die Eingabe. Bei `422 no_changes` öffnet der Dialog trotzdem, damit verbliebene Volumes noch gewählt werden können.
  - Eigene Fehlertexte `stacks.remove.error.<code>` (`shared/stack-remove-errors.ts`), sonst `errors.<code>`. Unklarer Ausgang (Netz, `502`, `504`): „Prüfe den Stack in der Liste“.
  - Fortschritt über `app-stack-job` (`kind: stack_remove`): Ergebnis je Container, Netzwerk und Volume, offene Objekte gelten nach dem Ende als „Nicht entfernt“. `StackJobs.kind()` merkt die Art bis zur ersten Antwort.
- **Container-Oberfläche:** Container-Liste, Bearbeiten-Seite und Hinweise nach verweigertem Entfernen verlinken nur bestätigte Stack-Listeneinträge mit gültigem Projektnamen. Beim Duplizieren zeigt die Oberfläche weiterhin den vorhandenen Sperrgrund.
- **E5:** Der Entwurf liegt nur in Signalen der Editor-Komponente; nichts in Storage, URL, `history.state` oder Titel. Beim Zerstören und bei Benutzerwechsel werden Signal und Textfeld geleert. Leave-Guard und `beforeunload` bei ungespeicherten Änderungen (`stacks.leave.*`).
- **Geteilt:** `shared/container-status` (Status und Health, aus der Container-Liste gezogen, Aussehen unverändert) und `shared/styles/_density.scss` (Mixin `density.vars` mit den `--ed-*`-Stufen, von Bearbeiten- und Stack-Seite eingebunden).
- **Texte und Prüfungen (2026-12-02):** Die zusätzlichen Schlüssel stehen in `stack-ui-copy.md`. Der i18n-Test prüft die Befund- und Fehlercodes aus `stack-apply.md` §14. `npx ng build` ohne Budgetwarnung (initial 347,62 kB roh, 94,09 kB übertragen), 979/979 Frontend-Tests in 54 Suiten, `make test` grün und `gofmt -l backend` leer. Elena hat D6a und D6b freigegeben. Finns sechs Chromium-Checks gegen eine lokale Mock-API sind auch am finalen Produktionsbuild grün. Firefox, echtes PAM und Docker waren nicht Teil des Browserlaufs. Die VM-Tests folgen in D7.
- **Import: gelesene Env-Dateien** (Phase P1b, SF-20, `features/stacks/stack-import-dialog/`): `parseImportResult` (`core/api/stack.ts`) liest `envFiles` und `envFilesTruncated`. Fehlende oder unerwartete Felder sind kein Fehler, weil der Stack dann schon gespeichert ist. Fehlt `envFiles` oder ist es kein Array, gilt die Liste als unvollständig (nie als „nichts gelesen“), ebenso bei verworfenen Einträgen; höchstens 512 werden angezeigt.
  - Ist die Liste nicht leer oder gekürzt, bleibt der Dialog offen und zeigt statt des Formulars Überschrift (mit Fokus), Erfolgsmeldung, gegebenenfalls den Kürzungshinweis, eine scrollbare, per Tastatur erreichbare Tabelle (Dienst, Datei, Quelle) und „Schließen“. Sonst schließt er wie bisher sofort.
  - Die Tabelle hat einen klebenden Kopf. Unter 600 px stehen die Zellen je Eintrag untereinander (Spaltenname aus `data-label`). Weil das CSS dabei `display` ändert, stehen die Tabellenrollen ausdrücklich im Template.
  - Nach gespeichertem Import meldet `openStackImport` bei jedem Schließweg (auch Escape und Backdrop) den Erfolg. Ein erneutes Absenden gibt es nicht.
  - Endet im Ergebnisschritt der Verwaltungszugriff oder wechselt der Benutzer gegenüber dem Import, werden die Namen verworfen und der Dialog schließt mit Erfolg. Nur der Übergang zählt, weil `elevated` nach einem langen Import bis zum `refresh()` veraltet sein kann.
  - Dateinamen erscheinen nur per Interpolation und werden weder in URL noch Browser-Storage abgelegt. Texte unter `stacks.import.read.*`.
- **Secrets-Ordner** (Phase P3, `docs/specs/stack-folders.md` §12, `features/stacks/secret-folders/`): Bereich `app-secret-folders` auf `/stacks` mit Liste, Prüfen, Freigeben und Widerrufen; seit P6 auch Anlegen fehlender Ordner und Korrigieren der Rechte.
  - `SecretFolderService` (`core/api/secret-folder.service.ts`, Typen und Parser in `core/api/secret-folder.ts`), Liste über `secretFoldersResource` nur mit Verwaltungszugriff und nur auf Anlass, kein Polling.
  - Anlegen und Korrigieren (P6): Checkbox „Fehlende Ordner anlegen“ und Radiogruppe `none`/`minimal`/`strict` (Vorgabe `minimal`), beide direkt sichtbar. Bei `changesUnavailable` fehlen sie, gesendet wird `create: false`, `fix: "none"`. Eine Vorschau gilt nur, solange Pfad und Optionen unverändert sind.
  - Vorschau, Bestätigung und Ergebnis zeigen die Änderungen alt → neu (`secret-folder-changes.ts`). Ohne `releasable` sind `changes` und `commands` als nicht ausführbar gekennzeichnet. Bei `strict` steht immer der Container-Hinweis, bei `interrupted_cleared` nennt die Bestätigung, dass der Eintrag entfällt.
  - Befehle zum Kopieren (`secret-folder-command.ts`) leiten den `sudo`- bzw. `mv`-Hinweis aus dem Befehl selbst ab.
  - Ausgang von `apply`: „Ordner prüfen“ (mit `undoCommands`, falls vorhanden) bei allem, was nicht belegt, dass nichts geändert blieb: `rolledBack` ungleich `true`, `502`, `500 internal`, Netzwerkfehler, Abbruch, unlesbare Antwort. Nie „nicht ausgeführt“. Der Hinweis hängt am auslösenden Benutzer, nicht am Verwaltungszugriff: Er bleibt samt Befehlen sichtbar, wenn der Zugriff während `apply` abläuft, und verfällt bei Benutzerwechsel. Weitere Aktionen löschen ihn nicht, nur „Schließen“ oder ein erfolgreiches `apply` desselben Pfads; er lebt nur in der Komponente (nicht über Seitenwechsel hinweg).
  - `interrupted[]` (`secret-folder-interrupted.ts`): Pfad, Zeitpunkt, Änderungen, Befehle, Hinweis bei `truncated`, „Erneut prüfen“, kein Verwerfen.
  - Nach einem Fehler der Liste gibt es keine automatische Wiederholung, nur „Erneut versuchen“.
  - Freigeben und Widerrufen laufen über eine Vorschau mit Nonce und einen lazy Bestätigungsdialog. Pfade liegen nur in der Komponente; bei Ablauf des Verwaltungszugriffs oder Benutzerwechsel werden Liste, Eingabe und Vorschau verworfen (Ausnahme: der Hinweis „Ordner prüfen“, unten).
  - Texte unter `secretFolders.*`. Unbekannte Befundcodes erscheinen als `secretFolders.code.unknown`, unklare Ausgänge als `secretFolders.error.uncertain`.
  - Offen: Screenreader-Prüfung, Lauf gegen ein echtes Backend; weitere Punkte in der [ROADMAP](ROADMAP.md) beim a11y-Durchgang.
- **Muster für Fokus und Ansagen** (Import-Dialog und Secrets-Ordner):
  - Verschwindet das fokussierte Element (Freischalten, Neuladen, Ergebnisschritt, entfernte Env-Zeile), geht der Fokus nach dem Rendern auf ein benanntes Ziel. Laufende oder wartende Buttons bleiben mit `disabledInteractive` fokussierbar, Felder mit `readOnly` bzw. `aria-disabled`.
  - Ansage-Regionen (`role="alert"`, `role="status"`) stehen dauerhaft im DOM, nur ihr Inhalt wechselt. Befundlisten liegen außerhalb der Alert-Region.
  - Eingabefehler im Import-Dialog stehen am Feld (`aria-invalid`, `aria-describedby`, Fokus aufs Feld). Die Alert-Region sagt denselben Text an, dann nur für Screenreader sichtbar; Env-Zeilen nennen ihre Nummer.
  - Wartezeit: Der gesperrte Button zeigt daneben `common.retryIn` (Secrets-Ordner nach `busy`, `rate_limited`, `too_many_confirmations`; „Erneut versuchen“ im Editor nach `busy`, `rate_limited`).
  - Sprung zu den Secrets-Ordnern: Der Import-Dialog schließt mit `'folders'`. Aus der Liste heraus fokussiert und scrollt sie den Abschnitt direkt (`focusTitle()`). Aus dem Editor navigiert er mit `secretFolders` im Router-State, die Liste springt dann erst, wenn sie geladen ist oder einen Ladefehler zeigt.
- **Projektordner und Env-Dateien** (`docs/specs/stack-env-folders.md` P1):
  - Der Editor hat das Feld „Projektordner“. `save` und `validate` senden immer den sichtbaren Wert; eine reine Änderung des Ordners gilt als ungespeichert. Der Vorschlag (Elternordner einer eigenen Freigabe plus Stack-Name, aus `secretFoldersResource`, nur mit Verwaltungszugriff und ohne gespeicherten Ordner) wird erst auf Klick ins Feld übernommen.
  - Beide Vorschauen zeigen Projektordner, Env-Dateien und aufgelöste Bind-Pfade (`shared/stack-preview-sources.ts`). Änderungen mit `kind` erscheinen ohne Werte und ohne „Anzeigen“.
  - Die Bereitstellungs-Vorschau zeigt neue Bind-Ordner (`foldersCreated`) mit dem Besitzerbefehl zum Kopieren und der Warnung zu Host-Konto/-Gruppe (`shared/stack-chown-command.ts`); nach `applied` stehen die Befehle noch einmal im Job-Ergebnis. Der Parser nimmt nur die vollständige Befehlsform an.
  - **`draft_foreign_author`:** eigene Checkbox mit Name und Zeitpunkt zusätzlich zur Namenseingabe; jede neue Vorschau setzt sie zurück. Der Parser verlangt Warnung und Autorenangaben gemeinsam und lehnt die Warnung in der Update-Vorschau ab.
  - **Nie automatisch speichern:** `save` läuft nur über „Speichern“, Strg/Cmd+S und „Erneut versuchen“, und nur bei Änderungen. Sonst würde der Speichernde zum Autor und die Warnung entfiele (Test „B-1“).

## 16. Update-Check (container-update.md §15, updates-registry-settings.md §13 R5)

Backend-Vertrag: `API.md` „Update-Check“ und „Einstellungen“. Die Prüfung ist immer an, ohne Zustimmung je Image. Der Dialog für Einzelcontainer steht in Abschnitt 17, der für Stacks in Abschnitt 18.

- **Daten:** `updatesResource` (`core/api/resources.ts`, Antwortprüfung `parseUpdateList` in `core/api/updates.ts`), Schreibzugriffe über `UpdateService`. `injectUpdates()` lädt alle 30 s, während eines Laufs alle 2 s; der letzte gute Stand bleibt bei Fehlern stehen.
- **Nicht verfügbar:** `enabled` wird zuerst ausgewertet (`reason`: `registries_not_set`, `unavailable`). Dann nur ein dezenter Hinweis über der Liste, keine Zeile je Container, Spaltenkopf „Version“, keine Zähler.
- **Liste:** Status als Text unter der Version (nie nur Farbe), Hinweise `tag_moved` und `tag_ignored`. „Jetzt prüfen“ nur für Konten mit Recht auf Verwaltungszugriff; den Passwort-Dialog öffnet der Auth-Interceptor.
- **Fremde Container** (`managed: false`): Status mit Zusatz „außerhalb von Dockpit verwaltet“, kein „Aktualisieren“, nicht in den Zählern (`availableUpdates`).
- **Herkunftshinweis** `origin_unverified`: Text in der Vorschau für Einzelcontainer und Stacks sowie im Bereitstellen-Dialog der Compose-Stacks (dort mit Image-Referenz; bestätigt über `needsAck`/`acknowledged`).
- **Einstellungen** (`features/settings/update-settings/`, `GET /api/settings`, `PUT /api/settings/updates`): Intervall (6, 12, 24, 48, 168 Stunden; ein anderer Wert der Richtlinie steht mit in der Liste), Quelle, letzte und nächste Prüfung, „Jetzt prüfen“, abgefragte Registries (nur Anzeige). Ohne Verwaltungszugriff nur Anzeige.
- **Zähler:** Container-Kachel des Dashboards und Marke je Stack in der Stack-Liste, jeweils nur bei `update_available`.
- **Offen:** Sichtprüfung im Browser.

## 17. Einzelcontainer aktualisieren (container-update.md §15, Schritt S6)

Backend-Vertrag: `API.md` „Einzelcontainer aktualisieren“.

- **Einstieg:** „Aktualisieren …“ unter dem Status, nur bei `update_available`, mit Recht auf Verwaltungszugriff und nicht für Compose- oder Stack-Container. Dienste eines Compose-Stacks: §19.
- **Ablauf** (`features/containers/update/update-dialog.ts`, lazy): Vorschau. Bei `image_missing` mit `pullRef` lädt die Pull-Komponente das Image (`image_present` zählt als Erfolg), danach erneut Vorschau. Ohne Warnung folgt `apply` direkt nach der Vorschau, ohne Klick. Mit Warnungen bestätigt „Trotzdem aktualisieren“. Keine Namenseingabe. Danach Job-Status.
- **Bestätigung:** `acknowledged` sind die angezeigten Warncodes der Vorschau (auch `diff_unavailable`). Reihenfolge der Anzeige: `rollback_data_compat`, `origin_unverified`, dann der Rest.
- **Nur per Klick:** Nach `ack_required` holt der Dialog eine neue Vorschau (die Nonce ist verbraucht) und wendet erst auf Klick an, auch ohne Warnung. „Vorschau neu erstellen“ wendet nie ohne Klick an.
- **Dateiliste** zur Warnung `writable_layer` (`features/containers/update/layer-changes.ts`, aus `impact.changes`): Pfade nur als Text (`shared/safe-text`). Bei `complete: false` steht keine Anzahl.
- **Optionen:** `keepBackup` ist aus, Wartezeit 30 s. Eine Änderung verlangt eine neue Vorschau. Der Dialog sagt, dass die Sicherung kein Datenbackup ist. Ohne Warnung wird mit diesen Vorgaben angewendet.
- **Kein Wiederholen von `apply`:** `apply` läuft mit `NO_ELEVATION_PROMPT`. Netzfehler, Status unter 400 oder ab 500 gelten als unklarer Ausgang („Container prüfen“).
- **Polling:** `403` öffnet keinen Dialog, sondern zeigt „Verwaltungszugriff anfordern“.
- **Bleibender Hinweis:** `UpdateNotice` hält unklare Ausgänge, offene Jobs, `rollback_failed` und `hints` je Container über Dialog, Ablauf des Verwaltungszugriffs und Seitenwechsel hinweg (nur für denselben Benutzer). Ein Neuladen des Browsers übersteht er nicht.
- **Offen:** Sichtprüfung im Browser.

## 18. Stack aktualisieren (container-update.md §15, Schritt S8)

Backend-Vertrag: `API.md` „Stack aktualisieren“.

- **Einstieg:** „Aktualisieren …“ in der Stack-Liste und auf der Stack-Seite, nur wenn `GET /api/docker/updates` für den Stack `update_available` meldet und Verwaltungszugriff möglich ist.
- **Dialog** (`features/stacks/stack-update/stack-update-dialog.ts`, lazy): Auswahl je Image-Referenz (vorausgewählt), Vorschau, fehlende Images über die Stack-Pull-Kette (nur mit dem erwarteten Digest, ein fehlender Tag wird nicht geladen), `apply`, ohne Namenseingabe. Hinweis, dass ein abweichender Entwurf nicht bereitgestellt wird.
- **Wann ohne Klick (N-12):** `apply` folgt der Vorschau nur ohne Warnung, bei genau einem Image-Ziel und unverändertem Entwurf. Sonst wartet der Dialog: ohne Warnung auf „Aktualisieren“, mit Warnungen auf „Trotzdem aktualisieren“. So bleiben Auswahl, Sicherung und Wartezeit bedienbar.
- **Bestätigung:** `acknowledged` sind alle angezeigten Codes, die Vereinigung aus `warnings` und `services[].warnings` (auch `diff_unavailable`). Die Dateiliste zu `writable_layer` steht wie in §17 nur als Text da, bei `complete: false` ohne Anzahl.
- **Nur per Klick:** Nach `ack_required` neue Vorschau, angewendet wird erst auf Klick. „Vorschau neu erstellen“ wendet nie ohne Klick an.
- **Vorschau-Dauer:** Die Registry-Abfrage kann bis 90 s dauern. Das Frontend setzt kein eigenes Zeitlimit; ein vorgeschalteter Reverse-Proxy braucht eines über 90 s.
- **Kein Wiederholen von `apply`:** wie beim Einzelcontainer (`NO_ELEVATION_PROMPT`, unklarer Ausgang „Stack prüfen“).
- **Fortschritt:** Nach `202` zeigt die Stack-Seite den Job mit `app-stack-job` (Texte je `kind`, Phase `retag`, `hints`). Aus der Liste führt der Dialog dorthin.
- **Bleibender Hinweis:** `UpdateNotice` mit dem Schlüssel `stack:<name>`; gesetzt beim Senden, gelöscht bzw. ersetzt, wenn die Stack-Seite das Ergebnis hat. Sichtbar in Stack-Liste und Stack-Seite (und in der Container-Ansicht).
- **Offen:** Sichtprüfung im Browser.


## 19. Compose-Stacks (stack-compose.md §14, Schritt 4, Teil 1)

Verträge: `API.md` „Stacks mit Docker Compose“, `specs/stack-compose-ui.md` (Layout, Isabel), `specs/stack-compose-ui-copy.md` (Texte, Jelena). Die Vorlagen sind älter als B4/B5; bei Abweichungen gilt `API.md`.

`/stacks`, `/stacks/new` und `/stacks/:name` zeigen die Compose-Oberfläche (`features/stacks/compose/`). Die Seiten aus §15 und §18 sind nicht mehr erreichbar, ihr Code und ihre Texte (`stacks.*`) bleiben bis Schritt 5. Die Abschnitte dazu beschreiben nur noch diesen Altbestand.

- **Daten:** `core/api/compose.ts` (Typen aus kleinen Prüfschemata in `compose-schema.ts`, falsche Form → `ComposeResponseError`), `compose.service.ts` (`@Service()`, kein Cache), `composeListResource` (alle 5 s).
- **Liste:** Verfügbarkeitsbanner, fremde Projekte mit „Übernehmen“, „Datei fehlt“, Hinweis C-4.
- **Anlegen:** Ordnervorschlag `home/compose/<name>`; registrieren, Variablen speichern, dann Wechsel auf die Stack-Seite. Im Router-State stehen nur `deploy`, `pull`, `wait`.
- **Stack-Seite:** „Bereitstellen“ speichert, prüft und stellt bereit. Dialog (`check-dialog`, lazy) nur bei `needsAck` oder wenn die Bestätigung nicht mehr galt (`conflict`, `compose_ack_required`, `denied`); nie automatisch erneut. Fehlende Netzwerke und Volumes (`missing`) werden mit der Nonce angelegt, dann neu geprüft.
- **Variablen:** `VarsDraft` je Seite. Anzeigen holt genau einen Wert und verwirft ihn bei Tabwechsel, Ende des Verwaltungszugriffs, Benutzerwechsel und Verlassen. Löschen nur nach Eintippen des Stack-Namens (`confirm-name-dialog`).
- **Job:** `job-poller` fragt `?from=<next>` ohne Passwortdialog ab; das Ende wird an `outcome` erkannt. Laufende Jobs werden über `lastJobId` wieder aufgenommen.
- **Fremde Zeichenketten (B2-5):** `shared/safe-text` ersetzt Steuer- und Formatzeichen durch sichtbare Marken (`U+202E`). Abgeschnittene Warnwerte (`…`, kein gültiges JSON) sind als gekürzt markiert, mit Sprung zur Zeile. Kein `innerHTML`.
- **Container-Oberfläche:** Links zeigen auf registrierte Projekte aus `GET /api/docker/compose` (ohne `?service=`). Einträge des Update-Checks mit `compose: true` bieten keine der alten Update-Aktionen an; „Aktualisieren“ führt von der Container-Liste auf die Stack-Seite und übergibt den Auftrag im Router-State `composeUpdate`.
- **Dienst aktualisieren** (updates-registry-settings.md §6.3, §9): `page/service-updates.ts` listet auf der Stack-Seite je verwaltetem Dienst mit `update_available` einen Knopf „Aktualisieren“ (mehrere Replikate nur einmal). `check` läuft mit `services`; `shared/selection.ts` zeigt aus der Antwort `selection` die gewählten, mitgewählten und gestoppten Dienste. Dialog nur bei `needsAck` oder nach `conflict`.
- **Vorheriger Stand und Aktualisieren:** `check {source: "deployed"}` (`pull: missing` bzw. `always`) und `deploy`, ohne zu speichern. Der Rückweg steht in der Hinweisbox und am Job-Ergebnis, wenn `lastOutcome` bzw. der Ausgang `failed`, `cancelled` oder `interrupted` ist und `deployed` existiert. Nach einem Job bleiben ungespeicherte Eingaben stehen.
- **Stoppen und Starten:** ein Klick, in der Liste (eine Aktion je Zeile) und auf der Stack-Seite (bei `partial` beide). Die Liste übergibt die Job-ID im Router-State. Abgelehntes Starten (`422 findings`) zeigt die Befunde; bei `failed`/`start` wird „Erneut starten“ angeboten.
- **Entfernen** (`remove-dialog`, lazy): Vorschau mit Docker-Aufrufen, Volumes-Häkchen (neue Vorschau), Namenseingabe. Ohne Volumes warnt der Dialog, dass der gespeicherte Stand verworfen wird.
- **Registrierung löschen:** nur Eigentümer bzw. bei möglicherweise verwaistem Konto (der Server entscheidet), gesperrt solange Container da sind, mit Namenseingabe.
- **`compose_file_unreadable`:** Stoppen, Starten, Entfernen (und ggf. Löschen) bleiben nutzbar.

## 20. Alle aktualisieren (updates-registry-settings.md §7, §9, Schritt R10)

Backend-Vertrag: `API.md` „Alle aktualisieren“.

- **Einstieg** (`features/updates/update-all-entry.ts`, Container- und Stack-Liste): „Alle aktualisieren (n)“ bei Verwaltungsrecht und n > 0, dann Hauptaktion („Neu“ wird `outlined`). n zählt Einheiten (Compose-Stack = 1, Einzelcontainer = 1, alte Dockpit-Stacks nicht). Gestoppte Container nennt `GET /api/docker/updates` nicht: Sie zählen mit und stehen in der Liste unter „Übersprungen“. „Update-Lauf anzeigen“ führt zurück zum Lauf.
- **Seite** `/updates` (lazy, ohne Menüpunkt; `features/updates/update-all.ts`, `update-unit.ts`, Typen `core/api/update-all.ts`). Beim Betreten immer zuerst der Status. `prepare` folgt nur dem Merker aus dem Klick (`UpdateAllService`, einmal verbraucht, nicht im Router-State) und nur ohne offenen Lauf. Die Liste eines anderen Administrators ist nur lesbar.
- **Bestätigung:** Vorauswahl des Helpers, je gewählter Einheit mit Warnungen eine eigene, nie vorausgehakte Checkbox. `apply` wird nie automatisch wiederholt; nach unklarer Antwort wird nur der Status gelesen.
- **Nachladen:** 2 s bei `preparing`/`applying`, 15 s bei `ready`, Ende bei `done`, beim Verlassen und bei Fehlern (dann „Status erneut abrufen“).
- **Gründe** (`features/updates/reason-text.ts`): `updateAll.reason.*`, sonst `errors.*`, sonst Ersatztext mit Code.

