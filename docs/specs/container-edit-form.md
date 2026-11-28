# Spec: Formular auf der Seite „Container bearbeiten“

Stand: umgesetzt (Isabel, Kilian) · Seit `cc055df` (Branch `feature/container-edit-page`) ist die Bearbeitung eine eigene Seite und kein Dialog mehr. Ersetzt das JSON-Textfeld in `frontend/src/app/features/containers/container-edit.ts` durch ein Formular über `EditSpec` (`backend/internal/dockeredit/spec.go`). Ablauf bleibt: Vorschau → Auswirkungen/maskierte Änderungen → Namen eintippen → Apply-Job → Ergebnis/Rollback. Diese Spec betrifft **nur Phase „Bearbeiten“** der Seite. Der Abschnitt „Abnahme (Isabel)“ beschreibt den früheren Dialog-Stand.

Vorbild ist Unraids „Container aktualisieren“ (Beschriftung links, Feld rechts, Hilfetext darunter, Listenzeilen mit Bearbeiten/Entfernen). Übernommen wird nur der Aufbau, nicht das Aussehen.

## 1. Grundsätze

- **Ein Modell, zwei Ansichten.** `form(model, schema)` (Signal Forms) ist die Quelle. Der JSON-Modus serialisiert dasselbe Modell. Werte, die `null` sind („Wert aus dem Image“), bleiben im Modell `null`. Eine leere Liste `[]` bleibt `[]`.
- **Inline statt Unterdialog.** Listenzeilen werden an Ort und Stelle bearbeitet. Kein Dialog im Dialog.
- **Höchstens 3 Farben je Ansicht:** Neutraltöne (`--text`/`--muted`/`--border`/`--panel`), `--accent` (Fokus, Änderungsmarke, Hauptaktion), `--bad` (Fehler). `--warn`/`--ok` kommen im Formular nicht vor. Die Warnungen erscheinen erst in der Vorschau.
- **Client prüft vor, Server entscheidet.** Das Schema bildet einfache Regeln aus `spec.go` nach (Pflicht, Bereiche, Duplikate, einfache Muster). Server-Verletzungen werden auf Felder abgebildet (§6).

## 2. Tokens

Es gelten die vorhandenen Variablen aus `frontend/src/styles.scss`. Für das Formular kommen diese neuen Tokens in `:root` dazu (Kilian):

| Token | Wert | Verwendung |
|---|---|---|
| `--space-1` … `--space-6` | 4 / 8 / 12 / 16 / 24 / 32 px | Abstände (nur diese Stufen) |
| `--r-sm` | 8px | Eingabefelder, Icon-Buttons |
| `--r-md` | 12px | Listenzeilen, Karten (= `.card`) |
| `--font-mono` | `'DM Mono', ui-monospace, monospace` | Pfade, Image, Werte, JSON |
| `--field-outline` | `var(--muted)` | Rahmen der Eingabefelder (siehe §9, Kontrast) |

Die Inhaltskarte der Seite nutzt `--r-lg` 22px. Dialoge (Leave-Dialog, Bestätigung) behalten den Radius von 20px (`mat.dialog-overrides`). **Abweichung:** Die Rollenvorgabe nennt `--r-lg` 22px und Apple-Blau `#0071e3`. Das Projekt ist rein dunkel und verwendet `--accent: #4cc2ff`. Der Dialogradius steht nach `devteam:angular-standards` §5 bei 20px. Diese Spec folgt dem Projekt. Solange DM Sans/DM Mono noch nicht lokal gebündelt sind (FRONTEND.md §8, Schritt 1), greift der Fallback in `--font-mono`.

## 3. Layout-Raster und Breakpoints

Die Bearbeitung ist eine lazy Route `/containers/:id/edit` hinter `authGuard` (seit `cc055df`). Es gibt keinen Vollbild-Dialog mehr.

- **Spalte:** `.edit-page` ist zentriert und höchstens 960px breit. So erreicht die Listenbreite (`app-row-list`) die 880px des Mount-Rasters. Den Seitenrand liefert die Shell.
- **Karte:** Der Inhalt steht in `.edit-body` (`--panel`, `1px solid var(--border)`, Radius `--r-lg`, Polster `--space-5`, unter 600px `--space-4`).
- **Aktionsleiste:** `.edit-actions` klebt am unteren Rand (`position: sticky`), solange die Karte länger als der Viewport ist. Unter 600px liegt sie über der Safe Area und die Buttons teilen sich die Breite. Unter `forced-colors` und `prefers-reduced-transparency` ist sie opak.
- **Verlassen:** `canDeactivate` (`confirmLeave`) fragt bei ungesichertem Entwurf mit dem Leave-Dialog (`shared/leave-dialog`, Texte `edit.leave.*`) nach. Der erste Button „Bleiben“ hat den Fokus, bei laufendem Job lautet er „Hier bleiben“ (`edit.leave.runningStay`). „Verwerfen“ ist destruktiv in `--bad`. Beim Schließen oder Neuladen des Tabs warnt `beforeunload`. Bei Wechsel der Rechte oder des Benutzers wird der Entwurf verworfen.
- **Fehlerzustand:** Bei `404` oder ungültiger ID zeigt die Seite einen Fehlerzustand. `edit_unsupported` merkt sich `EditAvailability` bis zum Neuladen der App. Den Seitentitel setzt der `Title`-Service.

Die Breakpoints sind **Container-Queries** auf `.edit-form` (`container-type: inline-size`), weil die Spaltenbreite nicht der Viewport ist. Das Mount-Raster misst `app-row-list`.

```
┌ Titel: „Container bearbeiten: web“ ─────────── [JSON-Expertenmodus ○] ┐
│ [Fehlerübersicht, nur bei Fehlern]                                     │
│ ── Grunddaten ──────────────────────────────────────────── 1 Änderung │
│ Name          │ [web_______________________]                        ▌ │
│               │ Hilfetext (muted, small)                               │
│ Image         │ [nginx:1.27________________]                           │
│ Neustart      │ [unless-stopped ▾]                                     │
│ ── Mounts ────────────────────────────────────────────────────────── │
│ ┌ bind  /mnt/user/web → /usr/share/nginx/html · nur lesen   [✎] [🗑] ┐│
│ └───────────────────────────────────────────────────────────────────┘│
│ [+ Mount hinzufügen]                                                   │
│ ▸ Erweitert                                                            │
│ Optionen für das Anwenden: [☐ Sicherung behalten] [Wartezeit 30 s]     │
├────────────────────────────────────────────── [Schließen] [Vorschau] ┤
```

| Containerbreite | Raster einer Feldzeile | Listen |
|---|---|---|
| ≥ 720px | `grid-template-columns: 12rem minmax(0, 1fr)`, `column-gap: var(--space-5)` | Kompakte Zeilen mit Spalten (§5) |
| 600–719px | `10rem minmax(0, 1fr)` | wie oben, Host-IP/Host-Port umbrechen in zweite Zeile |
| < 600px | eine Spalte, Beschriftung über dem Feld, `row-gap: var(--space-1)` | **Zeilen werden Karten** (§5.3) |

- Unter einer Viewport-Breite von 600px füllt die Spalte die Breite, die Aktionsleiste bleibt unten sichtbar (sticky). Das frühere Vollbild des Dialogs (`edit-dialog--full`) entfällt.
- Feldzeile: Beschriftung (`<label for>`, `font-weight: 500`, oben bündig mit dem Feldtext, `padding-top: var(--space-3)`) | Feld. Darunter in Spalte 2 Hilfetext, darunter Fehler. Abstand zwischen Feldzeilen `var(--space-4)`.
- Feldbreiten: Kurze Werte (Ports, Zahlen, Einheiten, Rechte) höchstens `12ch`. Pfade, Image und Werte füllen die Spalte. Der Inhalt bleibt linksbündig, Zahlen stehen in `tabular-nums`.
- Abschnittskopf: `<h3>` (1rem, 600), rechts daneben die Änderungszahl (muted, small). Oben trennt `1px solid var(--border)`, Abstand `var(--space-5)` davor (seit `a057c67`, vorher `--space-6`).

## 4. Abschnitte (Reihenfolge)

Ein langer Scrollbereich ohne Tabs, damit kein Fehler versteckt liegt. Jeder Abschnitt ist ein `<section aria-labelledby>`.

1. **Grunddaten**: Name (editierbar, Hinweis darunter: Umbenennen ändert den Containernamen), Image (`--font-mono`), Neustartrichtlinie (`mat-select`: no/always/unless-stopped/on-failure). „Max. Wiederholungen“ erscheint **nur** bei on-failure. Beim Wechsel weg von on-failure wird der Wert auf 0 gesetzt.
2. **Netzwerk**: Modus als `mat-button-toggle-group` (bridge/none/custom/host). Nur bei `custom` erscheint die Liste „Netzwerke“ (Zeilen aufklappbar: Name, IPv4, IPv6, MAC, Aliase als eingebettete Unterliste). Bei `host` ist das Feld Hostname in „Erweitert“ gesperrt (§7).
3. **Mounts**: aufklappbare Zeilen. Typ (`mat-select` bind/volume/tmpfs) steuert die Felder:
   - bind: Host-Pfad, Ziel, Nur lesen. **Standard unter `/home/` (R1, Elena, seit `63dbcbd`):** Eine neue Bind-Zeile mit Host-Pfad unter `/home/` steht standardmäßig auf „Nur lesen“. Das gilt nur für neue Zeilen, nie für Zeilen aus dem Bestand. Solange der Nutzer das Kästchen nicht berührt hat, folgt es dem Standard in beide Richtungen. Danach bleibt seine Wahl erhalten. Den Schreibzugriff warnt weiter die Vorschau des Servers.
   - volume: Volume-Name, Ziel, Nur lesen
   - tmpfs: Ziel, Größe (MiB/GiB), Modus (oktal, z. B. `1777`)
   Nach einem Typwechsel bleiben die Eingaben der anderen Typen bis zum Verlassen der Seite im Speicher. Gesendet werden nur die Felder des gewählten Typs.
4. **Ports**: kompakte Zeilen mit Container-Port, Protokoll (tcp/udp/sctp), Host-IP (optional) und Host-Port (leer = zufällig). Darunter der Schalter `publishAllPorts`.
5. **Variablen**: kompakte Zeilen mit Name und Wert. Der Wert ist ein Passwortfeld mit Anzeigen-Schalter (§5.4).
6. **Labels**: kompakte Zeilen mit Schlüssel und Wert. Labels mit gesperrten Präfixen sind gesperrt (§7).
7. **Geräte**: kompakte Zeilen mit Host-Pfad und Rechten (r/w/rw).
8. **Erweitert**: `mat-expansion-panel`, anfangs zugeklappt. Der Inhalt wird beim Öffnen gerendert (`matExpansionPanelContent`). Unterabschnitte als `<h4>`:
   - **Befehl**: Entrypoint, Command (sortierbare Listen), Arbeitsverzeichnis, Benutzer
   - **Prozess**: Hostname, Init, TTY, Stdin offen, Stoppsignal, Stopp-Timeout (s)
   - **Ressourcen**: Speicher-Limit, Reservierung, Swap (MiB/GiB), CPUs (Dezimalzahl, intern `nanoCpus`), CPU-Anteile, CPU-Set, PID-Limit, Shared Memory (MiB)
   - **Healthcheck** (ganz nullable): Test-Art NONE/CMD/CMD-SHELL. CMD bekommt eine Argumentliste, CMD-SHELL ein Textfeld. Dazu Intervall, Timeout, Startphase, Startintervall (s) und Wiederholungen.
   - **Logging**: Treiber (json-file/local/none). Max. Größe und Dateianzahl erscheinen nicht bei `none`.
   - **Sicherheit**: Read-only-Rootfs, `no-new-privileges` (Schalter für `securityOpt`), Capabilities hinzufügen/entfernen, Zusatzgruppen
   - **DNS & Hosts**: DNS-Server, Suchdomänen, DNS-Optionen, Extra-Hosts
   - **Ulimits**: Liste mit höchstens 2 Zeilen, Name nofile/nproc, Soft und Hard
9. **Optionen für das Anwenden** (gehören nicht zu `EditSpec`, stehen in beiden Modi außerhalb der Abschnitte): „Sicherung behalten“ (`mat-checkbox`), Wartezeit 10–120 s.

**Nullable-Felder** (`workingDir`, `user`, `hostname`, `stopSignal`, `stopTimeoutSeconds`, `command`, `entrypoint`, `healthcheck`): Neben der Beschriftung steht ein `mat-checkbox` „Wert aus dem Image“. Ist es angehakt, wird das Feld ausgeblendet. An seiner Stelle steht ein muted Text, weil der Image-Wert nicht bekannt ist. Wird der Haken entfernt, erscheint das Feld mit dem zuletzt getippten Wert (sonst leer) und bekommt den Fokus.

**Einheiten:** Bytes erscheinen als Zahl plus Einheiten-Select (MiB/GiB). Beim Laden wird die größte ganzzahlige Einheit gewählt. 0 bedeutet „kein Limit“ (Platzhaltertext). Nanosekunden erscheinen als Sekunden, NanoCPUs als CPUs mit 2 Nachkommastellen. Die Umrechnung erfolgt nur an der Modellgrenze. Das Modell bleibt im `EditSpec`-Format.

## 5. Zeilenliste `shared/row-list/` (eine Komponente für alle Listen)

### 5.1 Anatomie

```
<section> Kopf: h3/h4 · Zähler „3 / 256“ (muted)
<ul role="list">
  <li> [Marke ▌] [Felder bzw. Zusammenfassung ............] [▲][▼] [✎/▾] [🗑] </li>
</ul>
[+ … hinzufügen]  (matButton="outlined", Icon add)
Leerzustand / Listenfehler
```

| Eingabe | Zweck |
|---|---|
| `items` (`FieldTree` eines Arrays) | Zeilen |
| `keyOf(row)` | Identität für Vergleich und Fehlerzuordnung: env→Name, labels→Schlüssel, ports→`cp/proto`, mounts→Ziel, devices→Pfad, networks→Name |
| `original` | Zeilen aus der Inspektion (Änderungsmarke) |
| `itemLabel(row, index)` | Kontexttext für Screenreader, z. B. „Variable TZ“, bei leerem Namen „Variable 4“ |
| `max` | Obergrenze aus `spec.go` (env/labels 256, ports 128, mounts 64, devices 16, networks 8, aliases 16, dns 8, ulimits 2 …) |
| `mode` | `compact` (Felder direkt in der Zeile) oder `expandable` (Zusammenfassung, aufklappbar) |
| `orderable` | Hoch/Runter-Buttons (nur Command, Entrypoint, Healthcheck-Argumente) |
| `newRow()` | Fabrik für eine leere Zeile |
| Templates | `rowEditor` (Pflicht), `rowSummary` (nur bei `expandable`) |

- **compact** gilt für Ports, Variablen, Labels, Geräte, DNS-Listen, Gruppen, Capabilities, Argumente, Extra-Hosts und Ulimits. Ab 600px stehen die Felder nebeneinander. Über der ersten Zeile steht eine sichtbare Spaltenkopfzeile (`aria-hidden="true"`, die Felder tragen eigene Labels, §9).
- **expandable** gilt für Mounts und Netzwerke. Die Zusammenfassung ist eine Zeile in `--font-mono`, z. B. `bind /mnt/user/web → /usr/share/nginx/html · nur lesen`. Der Bearbeiten-Button (`aria-expanded`, `aria-controls`) klappt den Editor **unter** der Zusammenfassung in derselben Zeile auf. Mehrere Zeilen dürfen gleichzeitig offen sein. Eine Zeile mit Fehler klappt automatisch auf.
- Zeile: `background: var(--panel)`, `border: 1px solid var(--border)`, `border-radius: var(--r-md)`, `padding: var(--space-3) var(--space-4)`, Abstand zwischen Zeilen `var(--space-2)`.
- Aktionen: `matIconButton`, 44×44px, rechts oben in der Zeile. Bei `compact` sind sie vertikal an der Feldmitte ausgerichtet.

### 5.2 Zeilenzustände

| Zustand | Darstellung |
|---|---|
| unverändert | Standard |
| neu | Marke links (3px `--accent`), Text „neu“ (muted) neben dem Zähler der Zeile, sr-Text |
| geändert | Marke links, sr-Text „geändert“, geänderte Einzelfelder ebenfalls markiert (§7) |
| entfernt (war im Original) | Zeile bleibt stehen. Inhalt durchgestrichen und muted, Felder `readonly`, Entfernen wird zu „Wiederherstellen“ (Icon undo). Wird nicht gesendet. |
| entfernt (war neu) | Zeile verschwindet sofort |
| Fehler | Rahmen `--bad`, Fehlertext unter dem betroffenen Feld. Bei Fehlern der ganzen Zeile steht er unter der Zeile. |
| gesperrt | Icon lock, Felder `readonly`, kein Bearbeiten. Begründung als Hilfetext. |

### 5.3 Unter 600px: Karten

Jede Zeile wird zur Karte: Felder untereinander mit **sichtbaren** Beschriftungen (Spaltenkopf entfällt), Aktionen in einer Fußleiste der Karte (rechtsbündig, 44px), Hoch/Runter links. Bei `expandable` steht die Zusammenfassung umbrochen oben.

### 5.4 Variablenwerte (Maskierung nur in der Anzeige)

- Der Wert ist `type="password"` mit `autocomplete="off"`, `spellcheck="false"` und `--font-mono`. Daneben steht ein Icon-Toggle (visibility/visibility_off) mit `aria-pressed` und dem Kontextlabel „Wert von TZ anzeigen“.
- Der Anzeigezustand gilt je Zeile, wird nicht gespeichert und springt beim Wechsel in den JSON-Modus, bei der Vorschau und beim Verlassen der Seite wieder auf „verborgen“.
- Werte mit Zeilenumbruch (laut `spec.go` erlaubt) passen nicht in ein Passwortfeld. Diese Zeile ist gesperrt, mit einem Hinweis auf den JSON-Modus.
- Im JSON-Modus sind alle Werte im Klartext sichtbar. Darauf weist ein Hilfetext am Umschalter hin.

## 6. Fehler

- **Feldfehler (Client)** aus dem Schema, Anzeige über `shared/field-errors` (`aria-invalid`, `aria-describedby`) nach Berührung oder Vorschau-Versuch. `message` ist immer ein i18n-Schlüssel.
- **Server-Verletzungen** (`violations[]` aus Vorschau oder Inspektion) werden über `path` zugeordnet. Für die Zuordnung zählt der **Wert zum Zeitpunkt der Vorschau**. Ändert man das Feld bzw. die Zeile, verschwindet der Server-Fehler.

| `path` | Ziel |
|---|---|
| `name`, `image`, `user`, `hostname`, `workingDir`, `stopSignal`, … | Feld |
| `restartPolicy.*`, `resources.*`, `logging.*`, `healthcheck.*`, `network.mode` | Feld |
| `env.<NAME>`, `labels.<KEY>` | Zeile mit diesem Schlüssel (Wertfeld; bei `duplicate` das Namensfeld) |
| `ports[<cp>/<proto>]`, `mounts[<ziel>]`(`.source`/`.type`), `devices[<pfad>]`(`.permissions`) | Zeile bzw. Feld |
| `network.networks[<name>].ipv4Address`/`.ipv6Address`/`.macAddress`/`.aliases` | Feld in der Netzwerkzeile |
| `capAdd[<CAP>]`, `capDrop[<CAP>]` | Zeile |
| Nur Sammelname (`env`, `ports`, `mounts`, `network.networks`, `dns`, …) | Listenfehler unter der Liste |
| Nicht zuordenbar (z. B. `HostConfig.Privileged`, `compose_managed`) | nur Fehlerübersicht |

- **Fehlerübersicht** oben im Inhalt (`role="alert"`, erscheint nach einer abgelehnten Vorschau): Überschrift mit Anzahl, Liste aus Buttons „Abschnitt · Feld/Zeile – Fehlertext“. Ein Klick klappt „Erweitert“ bzw. die Zeile auf, scrollt hin (`block: 'center'`) und fokussiert das Feld. Fehlercodes erscheinen nur als i18n-Text, nie roh.
- Bei Fehlern in „Erweitert“ klappt das Panel auf und der Panelkopf zeigt die Fehleranzahl. Gibt es Client-Fehler, bleibt „Vorschau“ aktiv. Ein Klick setzt alle Felder auf `touched`, zeigt die Übersicht und sendet nichts.

## 7. Änderungsmarke, gesperrt, deaktiviert

- **Geändert gegenüber dem Original** (Vergleich mit `inspection.spec`, Listen über `keyOf`): 3px-Balken `--accent` am linken Rand der Feldzeile bzw. Listenzeile, dazu ein `visually-hidden` Text „geändert“. Der Abschnittskopf zeigt „n Änderungen“. Ein Zurücksetzen je Feld gibt es nicht. Dafür hat jeder Abschnittskopf einen Textbutton „Zurücksetzen“, sichtbar nur bei Änderungen.
- **Gesperrt** (bleibt fokussierbar und lesbar, `readonly` statt `disabled`):
  - Hostname bei Netzwerkmodus `host`, mit Begründung als Hilfetext
  - Labels mit den Präfixen `com.docker.`/`io.dockpit.`
  - mehrzeilige Variablen (§5.4)
  - das ganze Formular bei `editable: false`: Ansicht nur lesend, keine Hinzufügen-/Entfernen-Buttons, Übersicht der Verletzungen oben, JSON-Modus nur lesend
- **Deaktiviert** während `pending()` (Laden, Vorschau): über das Schema mit `disabled(p, () => pending())`, **nicht** mit nativem `disabled` (NG8022). Zusätzlich setzt das Formular `aria-busy="true"`.
- **Leerzustand** einer Liste: eine muted Zeile ohne Rahmen über dem Hinzufügen-Button, z. B. „Keine Ports veröffentlicht“ (Text: Jelena). Ist `max` erreicht, bekommt der Hinzufügen-Button `aria-disabled="true"` (bleibt fokussierbar) und einen Hilfetext mit der Grenze.

## 8. JSON-Expertenmodus

- **Platz:** Schalter rechts in der Titelzeile (Grid: Titel links, Schalter rechts, Hinweis darunter über die volle Breite). Umgesetzt als Button mit `aria-pressed` und Glyphe ●/○ (Abnahme b). Unter 600px steht er unter dem Titel, linksbündig mit dem Titeltext (seit `a057c67`). Der Schalter hat `aria-describedby` auf seinen Hilfetext.
- **Formular → JSON:** immer erlaubt, auch bei Feldfehlern. Das Modell wird mit `JSON.stringify(spec, null, 2)` in ein `<textarea>` geschrieben: volle Breite, `--font-mono`, mindestens 20 Zeilen, `spellcheck="false"`, sichtbare Beschriftung.
- **JSON → Formular:** Vor dem Wechsel wird geparst und die Form grob geprüft (Objekt, bekannte Schlüssel, Typen je Feld). Schlägt die Prüfung fehl, bleibt der Schalter **an**. Unter dem Schalter erscheint eine Meldung in `role="alert"`, das Textfeld bekommt `aria-invalid` und `aria-describedby` auf die Meldung, der Fokus bleibt auf dem Schalter.
- „Vorschau“ funktioniert in beiden Modi. Im JSON-Modus werden Server-Verletzungen nur in der Fehlerübersicht gezeigt (ohne Sprung zum Feld).

## 9. Barrierefreiheit (WCAG 2.2 AA, Abnahmekriterien)

1. **Beschriftung mit Kontext:** Jedes Feld hat ein Label. In Listen nennt das zugängliche Label die Zeile, z. B. „Wert von TZ“, „Host-Port für 80/tcp“, „Ziel von Mount 2“. Gleiches gilt für Icon-Buttons: „Variable TZ entfernen“, „Mount /data bearbeiten“. Sichtbare Spaltenköpfe ersetzen das nicht.
2. **Zielgrößen (Nutzerentscheidung 2026-11-28):** Bei grobem Zeiger (Touch, auch Touch-Laptops) haben alle Buttons, Toggles, Icon-Buttons und Felder mindestens 44px Höhe. Kompakt mit 32px nur unter `@media (pointer: fine) and (not (any-pointer: coarse))`. Nie unter 24px (WCAG 2.5.8 einschließlich Abstand). Umgesetzt über die Modus-Variablen `--ed-*` und Material-Overrides in `container-edit-theme.scss`. Zwischen benachbarten Icon-Buttons liegen mindestens `var(--space-1)`.
3. **Fehler:** `aria-invalid` und `aria-describedby` (Hilfe-ID + Fehler-ID) an jedem Feld. Zeilenfehler werden über `aria-describedby` am ersten Feld der Zeile erreicht. Die Fehlerübersicht steht in `role="alert"`.
4. **Live-Region:** eine `aria-live="polite"`-Region je Seite (visually-hidden) für „Variable hinzugefügt (4 von 256)“, „Variable TZ entfernt“, „wiederhergestellt“ und „Modus gewechselt“. Nach dem Laden sagt sie den Containernamen an. Kein `aria-live` an Eingabefeldern.
5. **Kontrast:** Text `--text`/`--muted` auf `--panel` ≥ 5,8:1, `--bad` auf `--panel` ≈ 5,1:1. **Eingabegrenzen:** `--border` (#263040) erreicht auf `--panel` nur ≈ 1,3:1 und verfehlt damit 1.4.11. Rahmen von Feldern, Selects und Zeilen-Fokus verwenden daher `--field-outline` (= `--muted`, ≈ 5,8:1) über `mat.form-field-overrides` (outlined-outline-color). `--border` bleibt nur für dekorative Trenner.
6. **Fokus:** sichtbarer Fokusring `outline: 3px solid var(--accent)` und `outline-offset: 2px`, nicht `box-shadow`: `outline` bleibt auch unter `forced-colors` sichtbar (Isabel, Abnahme Pflicht 2). Material-Komponenten über `mat.strong-focus-indicators`. Der Fokus wird nie durch die sticky Aktionsleiste verdeckt (2.4.11): `scroll-padding-block-end` am Dokument, mobil für eine zweizeilige Leiste plus Safe Area. Programmatisch fokussierte `h2`/`h3` mit `tabindex="-1"` zeigen keinen Ring, die Fehlerübersicht zeigt ihn am Kasten. Die Kontur der Felder erreicht ≥ 3:1.
7. **Bedeutung nicht nur über Farbe:** Änderungs-, Neu-, Entfernt- und Fehlerzustände tragen immer Text oder Icon zusätzlich zur Farbe.
8. **Zoom und Umbruch:** Bei 200 % Zoom bzw. 320px Breite gibt es keinen horizontalen Scroll (Karten-Layout). Lange Pfade brechen mit `overflow-wrap: anywhere` um.
9. **Bewegung:** Auf- und Zuklappen nur mit Material-Standard. Unter `prefers-reduced-motion` ohne Animation, für die ganze Seite einschließlich Kopf, Aktionsleiste und Select-Panels.

## 10. Fokusführung

| Aktion | Fokus danach |
|---|---|
| Seite geladen | Seitenüberschrift `h2` (`tabindex="-1"`). Die Live-Region sagt den Containernamen an. (Im früheren Dialog: erstes Feld „Name“.) |
| Vorschau geladen | Überschrift der Vorschau (`tabindex="-1"`) |
| Seite verlassen mit Entwurf | Leave-Dialog, Fokus auf „Bleiben“. Nach „Bleiben“ zurück auf das auslösende Element. |
| Zeile hinzufügen | erstes Feld der neuen Zeile. Bei `expandable` ist die Zeile aufgeklappt. Ansage in der Live-Region. |
| Neue Zeile entfernen | erstes Feld der nächsten Zeile, sonst der vorherigen, sonst Hinzufügen-Button |
| Originalzeile entfernen | „Wiederherstellen“-Button derselben Zeile (Position bleibt) |
| Wiederherstellen | Entfernen-Button derselben Zeile |
| Hoch/Runter | bleibt auf dem gedrückten Button (an neuer Position). Am Rand ist der Button `aria-disabled`. |
| Zeile auf-/zuklappen | bleibt auf dem Bearbeiten-Button |
| „Wert aus dem Image“ abgehakt | das freigegebene Feld |
| Moduswechsel (erfolgreich oder blockiert) | bleibt auf dem Schalter |
| Vorschau abgelehnt (Fehler) | Überschrift der Fehlerübersicht (`tabindex="-1"`) |
| Zurück aus der Vorschau | „Vorschau“-Button. Scrollposition und aufgeklappte Zeilen bleiben erhalten. |

## 11. Material-Komponenten (einzeln importiert, kein Sammelmodul)

| Zweck | Import |
|---|---|
| Textfelder, Zahlen, JSON-Textarea | `MatFormFieldModule`, `MatInputModule` (`appearance="outline"`, `subscriptSizing="dynamic"`, Hilfe über `mat-hint`) |
| Auswahl (Neustart, Typ, Protokoll, Rechte, Einheit, Treiber) | `MatSelectModule` |
| Netzwerkmodus | `MatButtonToggleModule` (unter 600px `vertical`) |
| Ja/Nein-Werte, Expertenmodus | `MatSlideToggleModule` |
| „Wert aus dem Image“, Nur lesen, Sicherung behalten | `MatCheckboxModule` |
| „Erweitert“ | `MatExpansionModule` (lazy Inhalt) |
| Buttons | `MatButtonModule`: Hauptaktion `matButton="filled"`, Hinzufügen `matButton="outlined"`, Zurücksetzen `matButton` (Text), Zeilenaktionen `matIconButton` |
| Icons | `MatIconModule`, nur mit lokal gebündelter Icon-Schrift. Bis dahin Text-Buttons. |
| Dialog | `MatDialogModule` (vorhanden), nur noch für Leave-Dialog und Bestätigungen; die Bearbeitung selbst ist eine Seite |

**Abweichung:** Die Rollenvorgabe spricht von `mat-unelevated-button`. Diese Direktive gibt es in Angular Material nicht. Seit v20 heißt die flache M3-Variante `matButton="filled"` (früher `mat-flat-button`), siehe material.angular.dev/components/button. Die native Button-Gestaltung in `styles.scss` (`button {…}`) muss für Material-Buttons ausgenommen werden (z. B. `button:not(.mat-mdc-button-base)`), sonst überschreibt sie das Theme.

## 12. Offene Punkte

- **Max/Elena:** Darf man gesperrte Labels (`com.docker.`/`io.dockpit.`) entfernen? `validator.labels` prüft nur vorhandene Schlüssel. Bis zur Klärung gibt es keinen Entfernen-Button.
- **Elena:** Labels, Command/Entrypoint und `healthcheck.test` gelten im Backend als sensibel (`Sensitive()`), werden im Formular laut Freigabe aber nicht maskiert. Das bitte bestätigen.
- **Gregor:** Liste vorhandener Docker-Netzwerke für ein Select statt Freitext. Optional, eigener Endpunkt.
- **Kilian:** Komponente `shared/row-list/` mit eigener Spec (Hinzufügen/Entfernen/Wiederherstellen, Fokus, Live-Region, Zähler).

## Texte (Jelena)

_Platzhalter – Jelena ergänzt Labels, Hilfetexte, Leerzustände, Fehlermeldungen und Ansagen (`edit.form.*`)._

## Abnahme (Isabel)

Stand: Code-Review ohne Browser (Branch `feature/container-edit-form`, Commit 837aa39). Ergebnis: **Abnahme unter Vorbehalt**. Erst wenn die Pflichtkorrekturen erledigt sind, gilt die Abnahme. Geprüft sind Raster und Breakpoints, Zeilenliste, Änderungsmarken, Fehlerübersicht, Fokus und A11y, Tokens und die globale Button-Regel. Folgendes erfüllt die Spec bereits: die Container-Queries 720/600, die Tokens in `:root`, der Kontrast von `--field-outline` (#8b98a8 auf #161c24 ≈ 5,8:1, nachgerechnet), eine Live-Region je Dialog, die Fokusführung nach §10, Kontextlabels an Feldern und Zeilenaktionen, der Fokus auf „Name“ nach dem Laden und `prefers-reduced-motion`.

### Abweichungen – Entscheidung

| | Abweichung | Entscheidung |
|---|---|---|
| a | Abschnittskopf „Erweitert“ als `h3 > button[aria-expanded][aria-controls]` statt `mat-expansion-panel` | **Angenommen.** Das ist das Disclosure-Muster der APG, und Material-Expansion bleibt aus dem Chunk. §4.8 und §11 gelten entsprechend. |
| b | JSON-Schalter als Button mit `aria-pressed` statt `mat-slide-toggle` | **Angenommen mit Auflage:** Der gedrückte Zustand muss sichtbar sein und darf nicht nur über Farbe erkennbar sein (Pflicht 4). |
| c | `publishAllPorts` unter Ports | **Angenommen.** Das entspricht ohnehin §4.4. Es fehlt nur der sr-Text „geändert“ (Pflicht 9). |
| d | Shared Memory unter „Laufzeit“ | **Angenommen**, weil `/dev/shm` zur Laufzeit gehört. |
| d | Zusatzgruppen (`groupAdd`) unter „Limits“ | **Abgelehnt.** Zusatzgruppen sind Identität bzw. Rechte und kein Limit, und der Schlüssel heißt bereits `edit.form.security.groupAdd`. Sie gehören nach „Sicherheit“ (Pflicht 5). |
| e | Text-Buttons statt Icons | **Angenommen**, wie in §11 als Fallback vorgesehen. Gesperrt und Neu tragen eine Text-Marke statt eines Icons. Icons sind auch später nicht Pflicht. |
| f | `ViewEncapsulation.None` in der Shell | **Angenommen**, weil alle Regeln unter `.edit-title`/`.edit-body` gebunden sind (`.edit-dialog--full` hängt an der panelClass). Auflage: keine ungebundenen Selektoren nachziehen. |
| – | Vollbild per `matchMedia` statt `BreakpointObserver` (`containers.ts:352`) | **Angenommen.** Geprüft wird nur einmal beim Öffnen. |

### Pflichtkorrekturen

1. **Abschnittstrenner fehlen** – `container-edit.scss:89-98`: Jede `<section>` ist das einzige Kind ihres `app-edit-*`-Hosts. Dadurch trifft `section:first-of-type` auf alle Abschnitte (auch „Erweitert“), und Trenner bzw. 32px Abstand entfallen. Ersetzen durch `section { margin-top: var(--space-6); padding-top: var(--space-4); border-top: 1px solid var(--border); }` und `app-edit-basics > section { margin-top: 0; padding-top: 0; border-top: 0; }`.
2. **Globaler Fokusring fehlt (§9.6, 2.4.7)** – `styles.scss`: In `styles.scss` gibt es keine `:focus-visible`-Regel. Material-Buttons zeigen nur den Zustands-Layer (≈12 % Deckung), was auf Dunkel kaum sichtbar ist. Nach `.visually-hidden` ergänzen: `:where(button, a, summary, textarea, input, [tabindex]):not(.mat-mdc-input-element):focus-visible { outline: 3px solid var(--accent); outline-offset: 2px; }`. Im `html`-Block kommt `@include mat.strong-focus-indicators((border-color: var(--accent), border-width: 3px));` dazu (Token-Namen per context7 prüfen). **Spec-Korrektur §9.6:** `outline` statt `box-shadow`, weil `outline` auch in `forced-colors` sichtbar bleibt. `edit-section-head.ts:20` daran angleichen.
3. **Systemfarbe `outline` = `--border` (1,3:1)** – `styles.scss:159`: M3 verwendet `--mat-sys-outline` für den Rahmen von `matButton="outlined"` („+ … hinzufügen“) und `mat-button-toggle-group`. Ändern auf `outline: var(--field-outline), outline-variant: var(--border)`. Danach ist `outlined-outline-color` in Z. 170 doppelt, darf aber bleiben.
4. **JSON-Schalter ohne sichtbaren Zustand** – `container-edit.ts:96-99`: Vor den Text kommt `<span aria-hidden="true">{{ jsonMode() ? '●' : '○' }}</span>`. In `container-edit.scss` (`.json-toggle`) kommt `[aria-pressed='true'] { background: var(--accent-bg); color: var(--accent); }` dazu. Das Label bleibt fest, der Zustand kommt nur über `aria-pressed`.
5. **`groupAdd` verschieben** – `edit-advanced.html:569-590`: Den Block unverändert in die Gruppe „Sicherheit“ verschieben, direkt hinter die Capabilities-Listen (vor Z. 459 `</div>`).
6. **„Entfernt“ nur für Screenreader sichtbar** – `row-list.html:33`: Den Zustand wie „neu“ als sichtbare `<span class="badge">` ausgeben. `text-decoration` aus `.body` erreicht Eingabewerte nicht. Ergänzen in `row-list.scss:47`: `.row.is-removed .editor :is(input, .mat-mdc-select-value) { color: var(--muted); text-decoration: line-through; }`.
7. **Zeilenaktionen falsch ausgerichtet** – `row-list.scss:51-55`: Mit `align-items: center` landen die Aktionen bei einer aufgeklappten `expandable`-Zeile in der Zeilenmitte. Laut §5.1 gehören sie oben rechts hin. Ändern auf `.main { align-items: flex-start; }`. In `row-list.ts:122-127` kommt `host: { '[class.rl-compact]': "mode() === 'compact'" }` dazu, in der SCSS `:host(.rl-compact) .actions { margin-top: 6px; }`. Damit sitzt ein 44px-Button mittig zum 56px-Outline-Feld, auch wenn darunter ein Fehlertext steht.
8. **Protokoll-Select ohne Namen (4.1.2)** – `edit-ports.ts:46-47`: Das Host-Binding von `mat-select` überschreibt `[attr.aria-label]` und `[attr.aria-describedby]`. Ersetzen durch die Inputs `[aria-label]` und `[aria-describedby]`, wie in `edit-advanced.html:444`.
9. **sr-Text „geändert“ fehlt** an Feldzeilen mit Marke: `edit-basics.ts:60-72` (Neustart), `:74-86` (Wiederholungen), `edit-ports.ts:76-84` (`publishAllPorts`). Jeweils `@if (…) { <span class="visually-hidden">{{ changedText(…) }}</span> }` wie in Z. 44.
10. **Healthcheck-Argumente ohne Fehlerbezug (§9.3)** – `edit-advanced.html:299-304`: `[attr.aria-invalid]`, `aria-describedby` mit `v.rowId + '-value-err'` und `<app-edit-field-errors>` ergänzen, wie bei Command (Z. 26-33).
11. **Globale Button-Regel trifft `mat-menu-item`** – `styles.scss:89/97/100`: `.mat-mdc-menu-item` in die Ausnahmeliste aufnehmen und den Selektor in `:where(…)` setzen (Spezifität 0). Dann gewinnt jede Material- oder Komponentenregel. Danach den Workaround `containers.ts:73` löschen.
12. **44px für alle Buttons (§9.2)** – `styles.scss` (`html`-Block): Ergänzen um `@include mat.button-overrides((text-container-height: 44px, filled-container-height: 44px, outlined-container-height: 44px));` (Token-Namen per context7 prüfen). Betroffen sind der JSON-Schalter und die Dialogaktionen, die bisher 40px hoch sind. Die einzelnen `min-height: 44px` (`.reset`, `.add`, `.summary-link`, `.actions button`) dürfen danach entfallen.

### Optionaler Feinschliff

- `container-edit.scss:146`: Beschriftung mit `padding-top: var(--space-4)`, damit sie auf der Textlinie des 56px-Felds steht (§3).
- `row-list.scss:44`: Beim Fehler nur `border-block-color`/`border-inline-end-color` auf `--bad` setzen, damit die Änderungsmarke links erhalten bleibt.
- `row-list.scss:1-37`: Die Fallbacks in `var(--space-*, …)` entfernen, die Tokens stehen jetzt in `:root`. Den Kommentar in Z. 1 anpassen.
- `container-edit.scss:12-19`: Unter 600px den JSON-Schalter linksbündig setzen (`align-items: flex-start; text-align: start`).
- `container-edit.scss:199`: `.reveal { margin-top: 6px }` mit derselben Regel wie Pflicht 7 vereinheitlichen.
- Abschnitts-Hosts (`app-edit-*`): `:host { display: block; }`.
- Ports zwischen 600 und 719px: Host-IP/Host-Port in eine zweite Zeile umbrechen (§3). Das geht über ein eigenes `--row-cols` im Container-Query.
- Jelena: Schlüssel `edit.form.limits.shm.*` → `edit.form.runtime.shm.*` (passend zum Ort).
