# Frontend-Blueprint – Dashboard (Echtzeit)

Stand: 0.2.2 · Ergänzt `docs/API.md` (dort steht das Frame-Format). Dieses Dokument beschreibt, **wie** das Frontend gebaut wird.

## 1. Ausgangslage und Ziel

Das aktuelle Dashboard (`frontend/src/app/pages/dashboard.ts`) pollt `GET /api/system/metrics` und `GET /api/system/info`. Das war eine bewusste Übergangslösung, weil sich der Backend-Stream erst danach ergab. **Ziel:** Dashboard komplett auf `GET /api/system/stream` (SSE) + `GET /api/system/static` umstellen, danach die alten Endpunkte im Backend entfernen.

Leitlinie: Die Oberfläche soll genauso sparsam sein wie das Backend. Kein Polling, keine unnötigen Neuzeichnungen, nichts läuft im Hintergrund, wenn niemand hinsieht.

## 2. Architektur

```
MonitorService (root, Singleton)         Dashboard-Seite (OnPush, Signals)
  EventSource /api/system/stream   --->   cpuTotal, threads, mem, net, power  (signals)
  static()  (einmal laden)                 Verlaufspuffer (Ringpuffer je Kurve)
  Zustand: connecting|live|reconnecting|expired|unavailable
```

- **`MonitorService`** (`core/monitor.service.ts`): Besitzt die einzige `EventSource`. Stellt bereit:
  - `frame = signal<Frame | null>(null)` – letzter Frame
  - `state = signal<'idle'|'connecting'|'live'|'reconnecting'|'expired'|'unavailable'>('idle')`
  - `static = signal<StaticInfo | null>(null)`
  - `history`: Ringpuffer (fest 120 Werte ≈ 2 Min. bei 1 Hz) für `cpu.total`, `net.rxBps`, `net.txBps`, `power.totalW`, `mem.used%`; als `Float32Array` + Schreibindex, **keine** wachsenden Arrays.
  - `start(opts?: {every?: number})` / `stop()`; Zähler für mehrere Verbraucher (Referenzzählung), damit zwei Komponenten nicht zwei Streams öffnen.
- **Lebenszyklus:** Stream nur öffnen, solange eine Seite ihn braucht (Dashboard sichtbar). Beim Verlassen der Route `stop()`. Bei `document.visibilityState === 'hidden'` Stream schließen und beim Zurückkehren neu öffnen (der Server liefert sofort den letzten bekannten Frame). Das spart Server- und Browserlast.
- **Außerhalb von Angulars Zonen:** Frames in `NgZone.runOutsideAngular` empfangen und nur das Signal setzen; Komponenten sind `ChangeDetectionStrategy.OnPush`.
- **Kein RxJS-Zwang:** `EventSource` direkt + Signals genügt. Kein `interval`, kein `HttpClient` für den Stream (der Auth-Interceptor greift bei `EventSource` nicht – Cookie genügt für GET).

### TypeScript-Typen (aus `docs/API.md`)
```ts
export interface Frame {
  t: number; dt: number;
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
  cpuModel: string; threads: number; cores: number; packages: number; memTotalKB: number;
  topology: { cpu: number; core: number; package: number }[];
}
```

## 3. Fehler- und Sonderfälle (verbindlich)

| Situation | Erkennung | Verhalten |
|---|---|---|
| Nicht angemeldet / Session abgelaufen beim Aufbau | `onerror` + `GET /api/auth/me` → 401 | zum Login (Interceptor-Logik wiederverwenden) |
| Session läuft während des Streams ab | Event `session` (Daten `expired`) | `es.close()`, State `expired`, Hinweis „Sitzung abgelaufen“, Weiterleitung zum Login |
| Verbindung weg (Netz, Neustart des Dienstes) | `onerror`, `readyState` = CONNECTING | State `reconnecting`, letzte Werte ausgegraut mit Hinweis; `EventSource` verbindet selbst neu |
| Zu viele Streams (32) | Aufbau schlägt mit 503 fehl, kein Auto-Reconnect-Erfolg | State `unavailable`, Hinweis „Zu viele offene Ansichten“ |
| Keine Energiesensoren (VM) | `power.available === false` | Kachel zeigt neutralen Zustand mit `power.note`, **kein Fehler** |
| Thread offline | `threads[i] === -1` | Balken grau, Text „offline“ |
| Keine Frequenz | `freqMHz` fehlt | Frequenzanzeige ausblenden |

Der Stream **verlängert die Session nicht**. Wer das Dashboard stundenlang offen lässt, wird nach 30 Min. Inaktivität (nur Stream, keine Klicks) abgemeldet. Das ist gewollt; die Oberfläche muss das sauber anzeigen und nicht in eine Fehlerschleife laufen.

## 4. Darstellung

**Kopfzeile Dashboard:** Hostname, CPU-Modell (aus `static`), Verbindungsstatus-Punkt (grün/gelb/rot), Load Average.

**Kachel CPU**
- Große Zahl: `cpu.total` in %, darunter Aufschlüsselung (User/System/IOWait/Steal).
- Verlaufskurve (120 Werte).
- **Threads/Kerne:** Raster, gruppiert nach `static.topology` (ein Kasten je physischem Kern, darin die Threads als Balken). Umschalter „Kerne | Threads“: Kerne = Mittelwert der zugehörigen Threads. Bei mehr als 16 Threads kompakte Darstellung (kleine Balken ohne Zahl, Zahl im Tooltip).
- Frequenz je Thread nur anzeigen, wenn vorhanden.

**Kachel RAM:** gestapelter Balken `used` / `cached` / `frei`, Zahlen in GiB; Swap nur zeigen, wenn `swapTotalKB > 0`. Verlaufskurve optional.

**Kachel Netzwerk:** Summe ↓/↑ (physisch) groß, darunter Liste der Schnittstellen. Physische zuerst, virtuelle (Docker-Bridges) eingeklappt. Einheit automatisch (B/s, KB/s, MB/s; Anzeige in Byte, nicht Bit, oder Umschalter). Auslastung relativ zu `speedMbps`, falls bekannt.

**Kachel Energie**
- `available`: große Zahl `totalW` in Watt, Quelle beschriften (`rapl-package` = „CPU-Gehäuse“, `rapl-psys` = „Plattform“, `battery` = „Akku-Entladung“), Verlauf, Hochrechnung „≈ x kWh / Monat“ (`W × 24 × 30 / 1000`) mit Hinweis, dass es eine Schätzung ist.
- Unterzonen (`nested`) in der Detailliste zeigen, **nie** zur Summe addieren.
- `!available`: Kachel mit Erklärung (`note`), nicht rot.
- Wichtig für Ehrlichkeit: RAPL ist **nicht** die Steckdosenleistung. Ein Info-Tooltip erklärt das.

**Kachel Container** bleibt vorerst bei der bestehenden Seite (Docker-Stats-API); wird später durch einen eigenen, günstigen Backend-Stream ersetzt.

## 5. Performance-Regeln für das Frontend

1. Pro Browser-Tab genau ein Stream.
2. Stream schließen bei Routenwechsel und bei unsichtbarem Tab; bei Hintergrundbetrieb notfalls `?every=5`.
3. Verlauf mit Canvas oder schlankem SVG-`<path>` zeichnen, **kein** Diagramm-Framework mit Animationen. Kurven ohne Übergangsanimation; ein `requestAnimationFrame` pro Frame genügt.
4. Keine Arrays pro Frame neu bauen, wenn vermeidbar: Thread-Balken per Index binden (`@for ... track $index`).
5. Zahlen für die Anzeige auf ganze Prozent bzw. eine Nachkommastelle runden; Signale nur setzen, wenn sich der gerundete Wert ändert, um unnötige Änderungserkennung zu sparen.
6. Keine Bibliothek nur für Formatierung von Bytes/Watt; kleine Pipes selbst schreiben.
7. Barrierefreiheit: Farbe nie als einziger Träger (Zahl/Text dazu); `aria-live="off"` für die sich ändernden Werte (kein Screenreader-Dauerfeuer), Statuswechsel (verbunden/getrennt) mit `aria-live="polite"`.

## 6. Aufgabenliste (Reihenfolge)

1. `types.ts` mit `Frame` und `StaticInfo`.
2. `MonitorService` inkl. Ringpuffer, Referenzzählung, Sichtbarkeits-Logik, Zustandsautomat aus Abschnitt 3.
3. Kleine Bausteine: `Sparkline`-Komponente (Canvas), `Bar`-Komponente, Pipes (`bytesPerSec`, `kib`, `watt`).
4. Kacheln CPU, RAM, Netzwerk, Energie als eigenständige OnPush-Komponenten; Dashboard-Seite setzt sie zusammen.
5. Altes Polling im Dashboard entfernen.
6. Backend-Aufräumen: `/api/system/metrics` und `/api/system/info` samt Code in `internal/system` entfernen, `docs/API.md` Abschnitt „Veraltet“ streichen.
7. Tests: `MonitorService` mit Fake-`EventSource` (Frames, `session`-Event, Fehler → reconnecting, Referenzzählung, Ringpuffer-Überlauf); Komponententest für Thread-Gruppierung mit `topology` (SMT 2 Threads/Kern, offline-Thread, ohne Frequenz).
8. Manuell prüfen: DevTools → Netzwerk zeigt genau **einen** offenen `stream`-Request; Tab wechseln schließt ihn; Reload zeigt innerhalb ~300 ms Werte.

## 7. Abnahmekriterien

- Genau ein SSE-Request im Dashboard, kein wiederkehrender `metrics`-Request mehr.
- Gesamtlast und alle Threads (inkl. Kern-Gruppierung) laufen flüssig im 1-Sekunden-Takt; Browser-CPU im Leerlauf des Tabs unter 2 %.
- VM ohne Sensoren: Energie-Kachel zeigt Erklärung, keinen Fehler.
- Ablauf der Session führt sauber zum Login, ohne Reconnect-Schleife.
- Dienst-Neustart: Anzeige wechselt auf „reconnecting“ und erholt sich selbst.

## 8. Später (nicht Teil dieser Stufe)

- Container-Auslastung per eigenem Stream aus cgroup-Dateien (Backend-Aufgabe zuerst).
- Plattenlast (Durchsatz/IOPS), Temperaturen als weitere Kacheln im selben Stream.
- Einstellbares Intervall (250 ms–10 s) im UI, Anzeige „Aktualisierung alle x s“.
