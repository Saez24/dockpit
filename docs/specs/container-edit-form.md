# Spec: Formular auf der Seite „Container bearbeiten“

Stand: umgesetzt (Isabel, Kilian) · Seit `cc055df` (Branch `feature/container-edit-page`) ist die Bearbeitung eine eigene Seite und kein Dialog mehr. Ersetzt das JSON-Textfeld in `frontend/src/app/features/containers/container-edit.ts` durch ein Formular über `EditSpec` (`backend/internal/dockeredit/spec.go`). Ablauf bleibt: Vorschau → Auswirkungen/maskierte Änderungen → Namen eintippen → Apply-Job → Ergebnis/Rollback. Diese Spec betrifft **nur Phase „Bearbeiten“** der Seite. Der Abschnitt „Abnahme (Isabel)“ beschreibt den früheren Dialog-Stand.

**Neu 2026-11-28:** §13 „Kompaktes Layout“ (Nutzerfeedback „alles zu groß, Felder zu breit, zu wenig Rand, feste IP nicht auffindbar“). Umgesetzt bis auf §13.7 Schritt 6 (Kilian, `b5471bd` bis `2e88aca`). Bei Widerspruch gilt §13. Die betroffenen Stellen in §3, §4, §5 und §9 verweisen darauf.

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

- **Spalte:** `.edit-page` ist zentriert und höchstens **880px** breit (§13.1, vorher 960px). Den Seitenrand liefert die Shell.
- **Karte:** Der Inhalt steht in `.edit-body` (`--panel`, `1px solid var(--border)`, Radius `--r-lg`). Das Polster hängt von der Spaltenbreite ab: 32/48px, 24/32px bzw. 16px (§13.1, vorher `--space-5`).
- **Aktionsleiste:** `.edit-actions` klebt am unteren Rand (`position: sticky`), solange die Karte länger als der Viewport ist. Unter 600px liegt sie über der Safe Area und die Buttons teilen sich die Breite. Unter `forced-colors` und `prefers-reduced-transparency` ist sie opak.
- **Verlassen:** `canDeactivate` (`confirmLeave`) fragt bei ungesichertem Entwurf mit dem Leave-Dialog (`shared/leave-dialog`, Texte `edit.leave.*`) nach. Der erste Button „Bleiben“ hat den Fokus, bei laufendem Job lautet er „Hier bleiben“ (`edit.leave.runningStay`). „Verwerfen“ ist destruktiv in `--bad`. Beim Schließen oder Neuladen des Tabs warnt `beforeunload`. Bei Wechsel der Rechte oder des Benutzers wird der Entwurf verworfen.
- **Fehlerzustand:** Bei `404` oder ungültiger ID zeigt die Seite einen Fehlerzustand. `edit_unsupported` merkt sich `EditAvailability` bis zum Neuladen der App. Den Seitentitel setzt der `Title`-Service.

Die Breakpoints sind **Container-Queries** auf `.edit-form` (`container-type: inline-size`), weil die Spaltenbreite nicht der Viewport ist. Das Mount-Raster misst `app-row-list`. Die Skizze unten zeigt den alten Stand, die aktuelle steht in §13.2.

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

**Ersetzt durch §13.2/§13.3:** Das Raster (Beschriftung rechtsbündig in `--ed-label-w`), die Feldbreiten nach Feldtyp, die Hilfetextbreite und die Abstände stehen in §13. Weiter gilt aus diesem Abschnitt: Unter einer Viewport-Breite von 600px füllt die Spalte die Breite, die Aktionsleiste bleibt unten sichtbar (sticky), das frühere Vollbild des Dialogs (`edit-dialog--full`) entfällt. Zahlen stehen in `tabular-nums`.

## 4. Abschnitte (Reihenfolge)

Ein langer Scrollbereich ohne Tabs, damit kein Fehler versteckt liegt. Jeder Abschnitt ist ein `<section aria-labelledby>`.

1. **Grunddaten**: Name (editierbar, Hinweis darunter: Umbenennen ändert den Containernamen), Image (`--font-mono`), Neustartrichtlinie (`mat-select`: no/always/unless-stopped/on-failure). „Max. Wiederholungen“ erscheint **nur** bei on-failure. Beim Wechsel weg von on-failure wird der Wert auf 0 gesetzt.
2. **Netzwerk**: Modus als `mat-button-toggle-group` (bridge/none/custom/host). Bei `custom` steht je Netzwerk ein **offener Block** mit Name, IPv4, IPv6, MAC und Aliasen im Raster. Die Adressfelder sind direkt sichtbar und nicht aufklappbar (§13.4, ersetzt die aufklappbaren Zeilen). Bei bridge/host/none erklärt eine Zeile „IP-Adresse“, warum keine feste Adresse möglich ist. Bei `host` ist das Feld Hostname in „Erweitert“ gesperrt (§7).
3. **Mounts**: aufklappbare Zeilen. Typ (`mat-select` bind/volume/tmpfs) steuert die Felder:
   - bind: Host-Pfad, Ziel, Nur lesen. **Standard unter `/home/` (R1, Elena, seit `63dbcbd`):** Eine neue Bind-Zeile mit Host-Pfad unter `/home/` steht standardmäßig auf „Nur lesen“. Das gilt nur für neue Zeilen, nie für Zeilen aus dem Bestand. Solange der Nutzer das Kästchen nicht berührt hat, folgt es dem Standard in beide Richtungen. Danach bleibt seine Wahl erhalten. Den Schreibzugriff warnt weiter die Vorschau des Servers.
   - volume: Volume-Name, Ziel, Nur lesen
   - tmpfs: Ziel, Größe (MiB/GiB), Modus (oktal, z. B. `1777`)
   Nach einem Typwechsel bleiben die Eingaben der anderen Typen bis zum Verlassen der Seite im Speicher. Gesendet werden nur die Felder des gewählten Typs.
4. **Ports**: Zuerst die Feldzeile „Image-Ports“ mit dem Schalter `publishAllPorts`, darunter die Feldzeile „Veröffentlichte Ports“ mit kompakten Zeilen (Container-Port, Protokoll tcp/udp/sctp, Host-IP optional, Host-Port leer = zufällig). Siehe §13.5.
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
- **block** (neu, §13.4) gilt für Netzwerke: Jede Zeile ist ein offener Block aus Feldzeilen im Formularraster, ohne Zusammenfassung und ohne Aufklappen.
- **expandable** gilt für Mounts (Netzwerke seit §13.4 `block`). Die Zusammenfassung ist eine Zeile in `--font-mono`, z. B. `bind /mnt/user/web → /usr/share/nginx/html · nur lesen`. Der Bearbeiten-Button (`aria-expanded`, `aria-controls`) klappt den Editor **unter** der Zusammenfassung in derselben Zeile auf. Mehrere Zeilen dürfen gleichzeitig offen sein. Eine Zeile mit Fehler klappt automatisch auf.
- Zeile: **ersetzt durch §13.5.** Statt einzelner Karten (Fläche, Rahmen, Radius) gibt es eine Liste mit Haarlinien-Trennern. Nur eine aufgeklappte `expandable`-Zeile bekommt die Fläche `--hover`.
- Aktionen: Text- bzw. Icon-Buttons in der Höhe `--ed-ctl` (Touch 44px, Maus 32px), rechts in der Zeile und an der Feldzeile ausgerichtet.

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
- **Leerzustand** einer Liste: muted Text ohne Rahmen, **in einer Zeile mit** dem Hinzufügen-Button und ohne Zähler (§13.5), z. B. „Keine Ports veröffentlicht“ (Text: Jelena). Ist `max` erreicht, bekommt der Hinzufügen-Button `aria-disabled="true"` (bleibt fokussierbar) und einen Hilfetext mit der Grenze.

## 8. JSON-Expertenmodus

- **Platz:** Schalter rechts in der Titelzeile (Grid: Titel links, Schalter rechts, Hinweis darunter über die volle Breite). Umgesetzt als Button mit `aria-pressed` und Glyphe ●/○ (Abnahme b). Unter 600px steht er unter dem Titel, linksbündig mit dem Titeltext (seit `a057c67`). Der Schalter hat `aria-describedby` auf seinen Hilfetext.
- **Formular → JSON:** immer erlaubt, auch bei Feldfehlern. Das Modell wird mit `JSON.stringify(spec, null, 2)` in ein `<textarea>` geschrieben: volle Breite, `--font-mono`, mindestens 20 Zeilen, `spellcheck="false"`, sichtbare Beschriftung.
- **JSON → Formular:** Vor dem Wechsel wird geparst und die Form grob geprüft (Objekt, bekannte Schlüssel, Typen je Feld). Schlägt die Prüfung fehl, bleibt der Schalter **an**. Unter dem Schalter erscheint eine Meldung in `role="alert"`, das Textfeld bekommt `aria-invalid` und `aria-describedby` auf die Meldung, der Fokus bleibt auf dem Schalter.
- „Vorschau“ funktioniert in beiden Modi. Im JSON-Modus werden Server-Verletzungen nur in der Fehlerübersicht gezeigt (ohne Sprung zum Feld).

## 9. Barrierefreiheit (WCAG 2.2 AA, Abnahmekriterien)

1. **Beschriftung mit Kontext:** Jedes Feld hat ein Label. In Listen nennt das zugängliche Label die Zeile, z. B. „Wert von TZ“, „Host-Port für 80/tcp“, „Ziel von Mount 2“. Gleiches gilt für Icon-Buttons: „Variable TZ entfernen“, „Mount /data bearbeiten“. Sichtbare Spaltenköpfe ersetzen das nicht.
2. **Zielgrößen (Nutzerentscheidung 2026-11-28):** Bei grobem Zeiger (Touch, auch Touch-Laptops) haben alle Buttons, Toggles, Icon-Buttons und Felder mindestens 44px Höhe. Kompakt mit 32px nur unter `@media (pointer: fine) and (not (any-pointer: coarse))`. Nie unter 24px (WCAG 2.5.8 einschließlich Abstand). Umgesetzt über die Modus-Variablen `--ed-*` und Material-Overrides in `container-edit-theme.scss`. Zwischen benachbarten Icon-Buttons liegen mindestens `var(--space-1)`. Seit §13.3 gibt es drei Dichtestufen: Telefon/Tablet, Touch-Laptop und reine Maus. Die Zielgrößen bleiben dabei gleich, nur Schrift und Abstände unterscheiden sich.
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
- ✅ **Gregor (aufgewertet durch §13.4):** Endpunkt mit den vorhandenen Docker-Netzwerken, einschließlich IPAM-Subnetz und Gateway. Er liefert das Select statt Freitext und den Subnetz-Hinweis an den Adressfeldern. `GET …/edit` (`EditInspection`, `frontend/src/app/core/api/edit-spec.ts`) liefert für Netzwerke nur `name`, `aliases`, `ipv4Address`, `ipv6Address` und `macAddress`, also **weder Subnetz noch Gateway**. **Erledigt:** `GET /api/docker/networks` im Backend-Branch `feature/docker-networks-endpoint` (`f753f06`, Grenzen `45d2cdc`, dazu Befund `ip_requires_subnet` aus `c78c279`; Vertrag in `API.md`). Das Frontend nutzt ihn seit `2e88aca` (`FRONTEND.md` §11 „Kompaktes Layout“).
- **Kilian:** Komponente `shared/row-list/` mit eigener Spec (Hinzufügen/Entfernen/Wiederherstellen, Fokus, Live-Region, Zähler).

## 13. Kompaktes Layout (2026-11-28)

Auslöser ist das Nutzerfeedback mit Screenshots: „alles so groß, Input-Felder zu breit, links/rechts zu wenig Padding, wie lege ich meine eigene IP fest?“ Als Referenz für **Dichte und Struktur** dient Unraids „Container aktualisieren“. Die Optik wird nicht übernommen: keine Unterlinien-Felder, keine Doppelpunkte, keine Akzentfarbe für Hilfetexte. Der Apple-Stil, die Tokens `--ed-*` und die Zielgrößen (Entscheidung `d38c84c`: Touch 44px, Maus 32px, nie < 24px) bleiben.

**Diagnose:** Im Screenshot sind die Felder 44–48px hoch und die Beschriftungen ~15px groß. Das sind die Werte des **Touch-Modus**. Der Browser des Nutzers meldet also `any-pointer: coarse`, etwa wegen eines Touchscreens oder einer Remote-Desktop- bzw. Linux-Eingabe. Damit ist der Touch-Modus der Normalfall dieses Nutzers. Deshalb muss auch er dichter werden, nicht nur der Maus-Modus (§13.3). Finn bitte prüfen: `matchMedia('(any-pointer: coarse)').matches` im Browser des Nutzers. Außerdem ist zu klären, ob ein Feld wirklich 44px misst oder ob 48px herauskommen (Infix-`min-height` oder Select-Pfeil, siehe Kommentar in `container-edit-theme.scss:131`).

### 13.1 Seitenbreite, Rand, Karte

| Wert | Neu | Alt | Begründung |
|---|---|---|---|
| `.edit-page` `max-inline-size` | **880px** | 960px | Ergibt mit dem neuen Polster eine Feldspalte von ≈ 35rem. Lange Felder sind dann so breit wie in Unraid (~576px), ohne dass eine eigene Grenze greifen muss. |
| `.edit-body` Polster ab Seitenbreite 760px | `32px 48px` (block / inline) | 24px | Mehr Luft links und rechts, wie gewünscht. 48px ist kein `--space-*`-Wert, daher neuer Token `--ed-card-px`. |
| Polster 600–759px | `24px 32px` | 24px | |
| Polster < 600px | `16px` | 16px | unverändert |

- `.edit-page` bekommt `container: edit-page / inline-size`. Das Polster schaltet per `@container edit-page (…)`, weil die Shell-Breite (Seitenleiste) nicht dem Viewport entspricht.
- Neue Tokens an `.edit-page`: `--ed-card-pb` (32/24/16px) und `--ed-card-px` (48/32/16px). `.edit-body { padding: var(--ed-card-pb) var(--ed-card-px); }`.
- **Die Karte bleibt.** Begründung: (1) Die Felder haben die Fläche `--bg`. Ihr Rahmen erreicht ≥ 3:1 nur auf `--panel` bzw. bei einer Fläche, die sich vom Hintergrund absetzt. Ohne Karte lägen Felder `--bg` auf Seite `--bg` und wären nur noch über die Kontur erkennbar. (2) Die schwebende, mattierte Aktionsleiste braucht eine ruhige Fläche, über der sie liegt. (3) Eine einzige gruppierte Fläche ist Apples „inset grouped“-Muster. Mehrere Karten je Abschnitt wären das Baukasten-Muster, das wir vermeiden.
- Die Aktionsleiste hat dieselbe Breite wie die Karte (unverändert, sie liegt in `.edit-page`).
- Die Inhaltsbreite bei 880px ist 880 − 2 − 96 = **782px**. Davon gehen ab: Label-Spalte 12rem (192px) und Spaltenabstand 24px. Es bleibt eine **Feldspalte von 566px ≈ 35,4rem**.

### 13.2 Formularraster

```
┌ Karte (Polster 32/48) ───────────────────────────────────────────────────┐
│ Grunddaten                                               1 Änderung  ↺   │
│                 Name  [web______________________________]                │
│                       Umbenennen ändert den Containernamen. (≤ 60ch)     │
│                Image  [nginx:1.27_______________________]                │
│             Neustart  [Unless stopped ▾]                                 │
│ ──────────────────────────────────────────────────────────────────────── │
│ Netzwerk                                                                 │
│                Modus  [Bridge|Keins|Eigenes Netzwerk|Host]               │
│              Netzwerk [proxy-net_______]                     [Trennen]   │
│    IPv4-Adresse (opt.) [172.20.0.10_____]                                │
│                       Leer lassen für automatische Vergabe. …           │
│    IPv6-Adresse (opt.) [________________________]                        │
│     MAC-Adresse (opt.) [________________]                                │
│                 Aliase [+ Alias hinzufügen]                              │
│                       [+ Weiteres Netzwerk verbinden]                    │
│ ──────────────────────────────────────────────────────────────────────── │
│ Ports                                                                    │
│           Image-Ports ( ○) Automatisch veröffentlichen                   │
│ Veröffentlichte Ports  Container  Protokoll  Host-IP      Host-Port      │
│                       [80____]   [TCP ▾]    [________]   [8080__]  [✕]  │
│                       Host-IP leer = alle Adressen …                     │
│                       [+ Port hinzufügen]                                │
│ ──────────────────────────────────────────────────────────────────────── │
│ Variablen                                               (volle Breite)   │
│  Name             Wert                                                   │
│ [TZ_________]    [••••••••••••••••••••••••••••••]  [👁] [✕]              │
│ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─ ─  │
│ [+ Variable hinzufügen]                                                  │
│ ▸ Erweitert                                                              │
└──────────────────────────────────────────────────────────────────────────┘
```

**Entscheidung zur Beschriftung: rechtsbündig in einer festen Spalte, ohne Doppelpunkt.**
- Rechtsbündig hält Label und Feld dicht beieinander. Bei Feldern mit fester, schmaler Breite (§13.2 Feldbreiten) würde ein linksbündiges Label mit großer Lücke vor kurzen Feldern stehen, und das Auge müsste springen. So arbeiten auch macOS-Formulare und Unraid. Der Nachteil, ein flatternder linker Rand der Labels, ist bei kurzen Labels (≤ 3 Wörter) gering.
- Der Doppelpunkt fällt weg, denn Apple setzt in modernen Formularen keine. Raster und Abstand trennen Label und Wert genug.
- Die Änderungsmarke (3px `--accent`) bleibt am linken Rand der Feldzeile. Sie markiert die ganze Zeile, nicht das Label.

| Token / Regel | Wert |
|---|---|
| `--ed-label-w` | `12rem` (Container `.edit-form` ≥ 720px), `9rem` (600–719px) |
| `.field-row` | `grid-template-columns: var(--ed-label-w) minmax(0, 1fr)`, `column-gap: var(--space-5)` (24px) |
| Label (`> label`, `> .label`) | `text-align: end`, `text-wrap: balance`, `font-weight: 500`, Farbe `--text`, `padding-top: var(--ed-pad)`, `line-height: var(--ed-lh)` (unverändert, steht so auf der Textlinie des Felds) |
| `.field` | `min-width: 0`, `max-inline-size: 36rem` |
| Hilfetext `.hint` in `.field` | direkt unter dem Feld, `margin-top: var(--space-1)`, `max-inline-size: 60ch`, Farbe `--muted` (nicht Akzent, 3-Farben-Regel) |
| Fehler | unter dem Hilfetext, gleiche Breitengrenze |
| Abstand zwischen Feldzeilen | `--ed-gap`: Maus 8px, Touch 12px (unverändert) |
| < 600px (Container) | eine Spalte, Label **linksbündig** über dem Feld, `row-gap: var(--space-1)`, `padding-top: 0`. Feldbreiten nach Typ bleiben als `max-inline-size`, höchstens 100%. |

Feldbreiten nach Feldtyp: Klassen auf `mat-form-field`, alle als `inline-size: 100%` plus `max-inline-size`, damit sie auf schmalen Spalten schrumpfen.

| Klasse | `max-inline-size` | Felder |
|---|---|---|
| (Standard, `.w-long`) | `36rem` (= Feldspalte) | Name, Image, Pfade (Host-Pfad, Ziel, Arbeitsverzeichnis), CMD-SHELL, Befehl- und Argumentwerte, Variablenwert |
| `.w-mid` | `20rem` | Netzwerkname, Benutzer, Hostname, Volume-Name, Alias, Suchdomäne, Label-Schlüssel, Variablenname in Kartenform |
| `.w-select` | `16rem` | Neustart, Mount-Typ, Logging-Treiber, Healthcheck-Testart, Capabilities |
| `.w-addr` | `16rem` | IPv4, MAC, Host-IP, DNS-Server, Extra-Host-IP |
| `.w-addr6` | `24rem` | IPv6. Längste Form 39 Zeichen in DM Mono: ≈ 300px bei 13px, ≈ 375px bei 16px. |
| `.w-num` | `8rem` | Ports, Zahlen, Sekunden, Wiederholungen, Prozessanzahl, Rechte (`rw`), Signale (`SIGTERM`) |
| `.unit` | `7rem` (fest) | Einheiten-Select neben `.w-num` (unverändert) |

- Die vorhandenen Klassen gehen über: `.short` → `.w-num`, `.short-wide` → `.w-mid`. Die alte Regel `max-inline-size: 12ch` und `min-inline-size: 8rem` entfällt.
- **„Wert aus dem Image“** (nullable Felder) gehört in die Feldspalte, nicht neben das Label, weil das Label jetzt rechtsbündig ist. Ist der Haken gesetzt, steht nur die Checkbox da, darunter der muted Text. Ohne Haken stehen Feld und Checkbox in einer Zeile (`.inline`, Feld `.grow` mit der Breitenklasse, Checkbox `auto`). Die Feldspalte bietet dafür Platz, weil die Felder nicht mehr die volle Breite füllen.
- **Optionen für das Anwenden** kommen ebenfalls ins Raster: Feldzeile „Beim Anwenden“ mit der Checkbox „Sicherung behalten“, darunter Feldzeile „Wartezeit“ mit `.w-num` und dem Suffix „s“.

### 13.3 Typografie und Dichte

Es gibt **drei Dichtestufen** statt zwei. Die Zielgrößen bleiben unverändert, kleiner werden Schrift, Polster und Abstände.

| Variable | Telefon/Tablet (Standard, `hover: none`) | **Touch-Laptop** (neu: `(hover: hover) and (any-pointer: coarse)`) | Maus (`(pointer: fine) and (not (any-pointer: coarse))`) |
|---|---|---|---|
| `--ed-ctl` (Feld-/Buttonhöhe) | 44px | 44px | 32px |
| `--ed-pad` (Feldpolster vertikal) | 10px | 10px | 6px |
| `--ed-field-px` (neu, Feldpolster horizontal) | 14px | 12px | 10px |
| `--ed-fs` (Feldtext) | **16px** (bleibt: iOS zoomt bei Feldtext < 16px) | **14px** (vorher 16) | 13px |
| `--ed-lh` | 24px | 24px | 20px |
| `--ed-text` (Label, Fließtext, Buttons) | 15px | **14px** (vorher 15) | 13px |
| `--ed-h3` (Abschnittstitel) | 16px | **15px** | **14px** (vorher 15) |
| `--ed-hint` / `--ed-hint-lh` | 13 / 18px | **12 / 16px** | 12 / 16px |
| `--ed-gap` | 12px | 12px | 8px |
| `--ed-btn-px` | 18px | 16px | 14px |
| `--ed-cb-pad` | 10px | 10px | 6px |

- Reihenfolge in `container-edit-theme.scss`: zuerst die Standardwerte, dann `@media (hover: hover) and (any-pointer: coarse)`, dann die bestehende Maus-Query. Die beiden Queries schließen sich gegenseitig aus.
- `--ed-field-px` wirkt über `.edit-page .mdc-text-field--outlined { padding-inline: var(--ed-field-px); }`. Ob `mat.form-field-overrides` dafür inzwischen einen Token hat, bitte per context7 prüfen. Wenn ja, den Token verwenden.
- Feldtext in `--font-mono` (Name, Image, Pfade, Adressen) hat dieselbe Größe wie `--ed-fs`. DM Mono läuft breiter, deshalb sind die Breitenklassen darauf bemessen.
- Gewichte: Label 500, Abschnittstitel 600, Hilfetext 400. Keine Großbuchstaben-Labels.

### 13.4 Netzwerk: feste IP direkt sichtbar

Problem: IPv4, IPv6 und MAC stecken heute im aufklappbaren Editor der Netzwerkzeile (`edit-network.ts:45-84`, Felder `textFields` Z. 100-105). Die Zusammenfassung zeigt nur den Namen, und dass sich dahinter Adressfelder verbergen, sieht man nicht.

**Datenlage (geprüft):** `EditInspection` bzw. `NetworkAttachment` (`frontend/src/app/core/api/edit-spec.ts:57-68, 120-136`) liefert je Netzwerk nur `name`, `aliases`, `ipv4Address`, `ipv6Address` und `macAddress`. **Subnetz und Gateway kommen nicht mit**, und einen Endpunkt mit der Netzwerkliste gibt es nicht (§12). Bis dahin steht der Hinweis ohne Subnetz. Das Backend ist eine Folgeaufgabe (unten).

**Verhalten nach Modus**

| Modus | Unter dem Modus-Schalter |
|---|---|
| `custom` | je verbundenem Netzwerk ein offener Block (unten). Wechselt man auf `custom` und ist kein Netzwerk gemerkt (`stash` leer), wird automatisch **ein** leerer Block angelegt. Der Fokus geht auf dessen Feld „Netzwerk“. |
| `bridge` | Feldzeile **„IP-Adresse“**: Wert als Text „Automatisch“ (`.value`, `--text`), darunter der Hinweis „Eine feste IP-Adresse ist nur in einem eigenen Netzwerk möglich.“ Darunter ein Textbutton „Eigenes Netzwerk verwenden“ (`matButton`). Er setzt den Modus auf `custom`, ab da gilt das Verhalten der ersten Zeile. Nicht bei `readOnly`. |
| `host` | Feldzeile „IP-Adresse“: „Die des Servers“, Hinweis: „Im Host-Netzwerk nutzt der Container die Adressen des Servers.“ Kein Button. |
| `none` | Feldzeile „IP-Adresse“: „Keine“, Hinweis: „Ohne Netzwerk hat der Container keine Adresse.“ Kein Button. |

**Block je Netzwerk** (neuer `app-row-list`-Modus `block`):

- Ein Block besteht aus Feldzeilen im selben Raster wie das restliche Formular. Er hat keine eigene Fläche, keinen Rahmen und keine Zusammenfassung und kann nicht zugeklappt werden.
- `.row` im Modus `block`: `display: grid; grid-template-columns: minmax(0, 1fr) auto; column-gap: var(--space-3); padding: 0; background: none; border: 0; border-inline-start: 3px solid transparent` (die Änderungsmarke bleibt). Die Aktionen (Trennen / Wiederherstellen) stehen in Spalte 2, Zeile 1, also auf der Höhe des Felds „Netzwerk“.
- Ab zwei Blöcken trennt sie eine Haarlinie `1px solid var(--border)` mit `padding-top: var(--space-4)` und `margin-top: var(--space-4)`. Bei einem Block gibt es keinen Trenner.
- Die Label-Spalte im Block ist dieselbe `--ed-label-w` wie außen. Weil der Block kein Innenpolster hat, fluchten die Labels mit den übrigen Feldzeilen. Die Feldzeilen-Queries greifen innerhalb von `app-row-list` an dessen Container. Er ist um die Aktionsspalte schmaler, das Umschalten auf eine Spalte kommt dort also etwas früher. Das ist hinnehmbar.
- Zugänglichkeit: Jeder Block ist `role="group"` mit `aria-label` = `itemLabel` („Netzwerk proxy-net“, leer: „Netzwerk 2“). Entfernt/neu/geändert wie §5.2, die Badges stehen in der Label-Spalte der ersten Feldzeile unter dem Label. Fokusführung wie §10 (Hinzufügen → Feld „Netzwerk“ des neuen Blocks).

```html
<!-- edit-network.ts, ersetzt Z. 43–86 -->
@if (m.network.mode === 'custom') {
  <app-row-list mode="block" labelledBy="es-network" [items]="f.network.networks" …
      [addLabel]="locale.t(m.network.networks.length ? 'edit.form.network.addMore' : 'edit.form.network.add')"
      [emptyText]="locale.t('edit.form.network.empty')">
    <ng-template [appRowEditor]="f.network.networks" let-row let-v="value" let-describedBy="describedBy">
      <div class="field-row">
        <label [for]="v.rowId + '-name'">{{ locale.t('edit.form.network.name.label') }}</label>
        <div class="field">
          <mat-form-field class="w-mid" …><input matInput class="mono" [id]="v.rowId + '-name'" [formField]="row.name" …></mat-form-field>
          <app-edit-field-errors … />
        </div>
      </div>
      <div class="field-row">
        <label [for]="v.rowId + '-ipv4Address'">{{ locale.t('edit.form.network.ipv4.label') }}</label>
        <div class="field">
          <mat-form-field class="w-addr" …><input matInput class="mono" inputmode="decimal" placeholder="172.20.0.10" …></mat-form-field>
          <p class="hint" [id]="v.rowId + '-ipv4Address-help'">{{ ipHelp(v) }}</p>
          <app-edit-field-errors … />
        </div>
      </div>
      <!-- IPv6: .w-addr6, MAC: .w-addr, je mit Hilfe -->
      <div class="field-row">
        <span class="label" [id]="v.rowId + '-aliases'">{{ locale.t('edit.form.network.aliases.label') }}</span>
        <div class="field">
          <app-row-list [items]="row.aliases" [labelledBy]="v.rowId + '-aliases'" …>  <!-- compact, Feld .w-mid -->
          </app-row-list>
          <p class="hint">{{ locale.t('edit.help.network.aliases') }}</p>
        </div>
      </div>
    </ng-template>
  </app-row-list>
} @else {
  <div class="field-row">
    <span class="label" id="ef-network-ip-label">{{ locale.t('edit.form.network.fixedIp.label') }}</span>
    <div class="field" role="group" aria-labelledby="ef-network-ip-label" aria-describedby="ef-network-ip-help">
      <p class="value">{{ locale.t('edit.form.network.fixedIp.value.' + m.network.mode) }}</p>
      <p class="hint" id="ef-network-ip-help">{{ locale.t('edit.help.network.fixedIp.' + m.network.mode) }}</p>
      @if (m.network.mode === 'bridge' && !ro) {
        <button matButton type="button" (click)="useCustom()">{{ locale.t('edit.form.network.fixedIp.useCustom') }}</button>
      }
    </div>
  </div>
}
```

- `.value`: `padding-block: var(--ed-pad)`, `line-height: var(--ed-lh)`, `margin: 0`, damit der Text auf der Linie des Labels steht.
- `useCustom()` setzt `f.network.mode` auf `custom` und ruft `modeChanged('custom')` auf. Danach Fokus wie in der Tabelle oben, Ansage „Modus gewechselt“ (§9.4).
- Die Platzhalter sind nur Formatbeispiele und **ersetzen keine Labels**. Sie stehen in `--muted`: `172.20.0.10`, `fd00::10`, `02:42:ac:14:00:0a`.
- `ipHelp(v)`: Heute heißt der Text: „Leer lassen für automatische Vergabe. Die Adresse muss im Subnetz des Netzwerks liegen.“ Mit dem Backend-Endpunkt: „Subnetz {subnet}. Leer lassen für automatische Vergabe.“ (`edit.help.network.ipv4.subnet`).
- Fester Bestandteil des Hinweises bzw. der Fehlerzuordnung: Docker vergibt feste Adressen nur in Netzwerken mit **selbst festgelegtem Subnetz**. In einem eigenen Netzwerk ohne festgelegtes IPAM-Subnetz lehnt der Daemon die Adresse ab. Gregor bitte prüfen, mit welchem Code bzw. `path` diese Ablehnung heute in Vorschau oder Apply ankommt. Sie muss auf `network.networks[<name>].ipv4Address` abgebildet werden, Text durch Jelena.

**Backend-Folgeaufgabe (Gregor, Review Elena):** `GET /api/docker/networks` (nur lesend, Admin-Session) mit `name`, `driver`, `scope`, `internal` und `ipam[] { subnet, gateway }` je Adressfamilie. Das Frontend nutzt den Endpunkt für (1) ein `mat-select` „Netzwerk“ statt Freitext (`.w-select`; ein unbekannter Name aus dem Bestand bleibt als Option erhalten), (2) den Subnetz-Hinweis, (3) eine Vorprüfung „liegt im Subnetz“ (nur Hinweis, der Server entscheidet) und (4) den Hinweis „Dieses Netzwerk hat kein festgelegtes Subnetz, feste Adressen sind nicht möglich“ mit gesperrten Adressfeldern.

### 13.5 Ports und alle Zeilenlisten

**Bug: verwaister Hinweis** in `edit-ports.ts:74`. Der Absatz `<p class="hint">` steht ohne Bedingung **unter** der Liste und hängt die drei Feldhilfen (`edit.help.port.container` + `.hostIp` + `.hostPort`) aneinander. Er erscheint also auch bei leerer Liste („Keine Ports veröffentlicht.“). Er hat keine `id` und ist mit keinem Feld verknüpft: Die `aria-describedby` von Host-IP und Host-Port (Z. 59, 68) zeigen nur auf `-err`. Daneben trägt `edit-ports.ts:79` mit `<span class="label"></span>` ein **leeres Label**. Deshalb hängt der Schalter „Ports aus dem Image veröffentlichen“ eingerückt und ohne Beschriftung in der Feldspalte.

**Neue Anordnung des Abschnitts Ports:**

1. Hinweise (`hints()`, unverändert).
2. Feldzeile **„Image-Ports“**: Label `<span class="label" id="ef-publishAllPorts-label">`, im Feld `mat-slide-toggle` mit Text „Automatisch veröffentlichen“ (`<span id="ef-publishAllPorts-text">`) und `[aria-labelledby]="'ef-publishAllPorts-label ef-publishAllPorts-text'"`. Der Screenreader sagt dann „Image-Ports, Automatisch veröffentlichen, Schalter“. Darunter der Hilfetext (`ef-publishAllPorts-help`). Die Einstellung für den ganzen Abschnitt steht vorn, die Einzelheiten folgen.
3. Feldzeile **„Veröffentlichte Ports“** (`<span class="label" id="el-ports-label">`, `labelledBy="el-ports-label"` statt `es-ports`). Die Liste steht in der Feldspalte (566px). Darunter steht **nur bei mindestens einer Zeile** der Hinweis `<p class="hint" id="el-ports-help">` mit einem Text (`edit.help.ports.list`, Jelena). Host-IP und Host-Port nehmen `el-ports-help` in ihre `aria-describedby` auf. Der Bereich 1–65535 ist ein Validierungsfehler und gehört nicht in den Hinweis.
4. Listenfehler `el-ports-err` wie bisher.

Spalten der Port-Zeile in der Feldspalte: `columnTemplate="6rem 7rem minmax(8rem, 1fr) 6rem"`. Bei der Maus sind das 96 + 112 + ≥ 128 + 96 + 3 × 12 + Aktion 32 + 12 ≈ 512px und passen in 566px. Bei Touch mit der 44er-Aktion sind es ≈ 524px. Zwischen 600 und 719px brechen Host-IP und Host-Port in eine zweite Zeile um (§Abnahme, Feinschliff).

**Regel für alle Listen-Abschnitte:**
- Hat ein Abschnitt **neben der Liste weitere Felder** (Ports, Netzwerk-Aliase, Healthcheck-Argumente, Ulimits in „Erweitert“), steht die Liste als **Feldzeile mit Label** im Raster.
- Besteht ein Abschnitt **nur aus der Liste** (Mounts, Variablen, Labels, Geräte), nutzt sie die **volle Inhaltsbreite** (782px). Ihr Label ist der Abschnittstitel (`labelledBy` = Heading-ID, wie heute).
- Mount-Raster: Weil die volle Breite jetzt 782px statt 880px ist, schaltet `mount-cols` schon ab einer Listenbreite von **720px** (vorher 880px) und nutzt `7rem minmax(10rem, 1fr) minmax(10rem, 1fr) 7rem`.

**Kompakte Zeilen (`row-list.scss`, gilt für `compact` und zugeklappte `expandable`-Zeilen):**

| Eigenschaft | Neu | Alt |
|---|---|---|
| `.list` `gap` | `0` | 8px |
| `.row` Fläche, Rahmen, Radius | keine. Trenner `border-block-end: 1px solid var(--border)`, die erste Zeile zusätzlich `border-block-start`. | `--hover`, Rahmen, `--r-md` |
| `.row` Polster | `var(--space-1) 0 var(--space-1) var(--space-2)` (4 / 0 / 4 / 8px) | `--ed-row-pad` |
| Zeilenhöhe | `--ed-ctl` + 8px, also 40px (Maus) bzw. 52px (Touch) | 44 bzw. 56–60px + 8px Abstand |
| Änderungsmarke | `border-inline-start: 3px solid var(--accent)` (neu/geändert), unverändert | |
| Fehler | Marke links in `--bad` (Fehler schlägt Änderung), Fehlertext unter dem Feld. Der Rahmen um die Zeile entfällt. | Rahmen `--bad` |
| Aufgeklappte `expandable`-Zeile | Fläche `--hover`, Radius `--r-sm`, Polster `var(--space-3)` | |
| Spaltenkopf `.head` | 12px, `--muted`, 500, linkes Polster = 3px + `--space-2`, damit er mit den Feldern fluchtet | 13px |
| Aktionen | Textbuttons in `--muted` mit Höhe `--ed-ctl` (unverändert), Hover `--hover` statt `--border` (die Zeile hat keine Fläche mehr) | |

- **Leerzustand kompakt:** Bei leerer Liste entfällt der Zähler „0 / 128“. Leertext (muted) und „+ … hinzufügen“ stehen in **einer** Zeile (`display: flex; align-items: center; gap: var(--space-3); flex-wrap: wrap`). Der Zähler erscheint ab einer Zeile, rechts im Spaltenkopf (`margin-inline-start: auto`), und nicht mehr als eigene Zeile darüber.
- Der Hinzufügen-Button bleibt die tonale Pille (`.add`) und steht linksbündig mit den Feldern.
- Unter 600px bleiben die Karten (§5.3) unverändert. Dort sind Fläche und Rahmen sinnvoll, weil die Felder untereinander stehen.

### 13.6 Abschnitte

- Abschnittstitel `h3`: `--ed-h3` (14/15/16px), 600, `--text`, `letter-spacing: 0`. Keine Großbuchstaben.
- Trennung: `section { margin-top: var(--space-6); padding-top: var(--space-4); border-top: 1px solid var(--border); }` (32 / 16px, vorher 24 / 16). Der Abschnittskopf hat `margin-bottom: var(--space-3)` (vorher 8px). Der größere Abstand vor dem Trenner gliedert ruhiger als eine größere Schrift.
- Abschnittskopf (Titel, „n Änderungen“, „Zurücksetzen“) steht über die volle Breite, linksbündig an der Kartenkante und nicht in der Label-Spalte.
- `h4` in „Erweitert“ (Unterabschnitte): `--ed-text`, 600, `margin: var(--space-5) 0 var(--space-2)`. Die erste `h4` nach dem Panelkopf hat `margin-top: var(--space-3)`.
- **„Erweitert“ bleibt zugeklappt** (wie Unraids „Mehr Einstellungen zeigen …“), Disclosure nach Abnahme a. Der Titel lautet neu „Weitere Einstellungen“ (Jelena entscheidet).
- **Empfehlung, eigener Schritt nach §13.1–13.5:** **Labels** und **Geräte** ziehen als erste Unterabschnitte in „Weitere Einstellungen“ um, weil sie selten bearbeitet werden. Die Fehlerübersicht klappt das Panel bei Fehlern schon heute auf (§6). Die Änderungszahl des Panelkopfs zählt sie dann mit.

### 13.7 Umsetzungsreihenfolge (Kilian)

1. Tokens und Dichte: `container-edit-theme.scss` (drei Stufen, `--ed-field-px`, `--ed-label-w`, `--ed-card-*`).
2. Seite und Raster: `container-edit.scss` (880px, Kartenpolster, rechtsbündige Labels, Breitenklassen, `.hint` 60ch, Abschnittsabstände). Die Klassen in allen `edit-*`-Templates umstellen.
3. Zeilenliste: `shared/row-list/` (`.row` mit Haarlinien, Leerzustand in einer Zeile, Zähler im Kopf, Modus `block`).
4. Ports: `edit-ports.ts` (Bug Z. 74, Z. 79, neue Reihenfolge).
5. Netzwerk: `edit-network.ts` (Block-Modus, Zeile „IP-Adresse“ bei bridge/host/none, `useCustom()`, automatischer erster Block).
6. Optional: Labels und Geräte nach „Weitere Einstellungen“.

**Abnahme (Finn/Isabel):** Screenshots bei 1440 × 900 in beiden Zeigermodi (DevTools: Emulation `pointer: coarse`) und bei 390px. Die Feldspalte misst ≈ 566px, das Feld „Name“ ist ≤ 576px breit, Felder sind 32 bzw. 44px hoch (nicht 48). Kein verwaister Hinweis bei leeren Ports. Der Schalter „Image-Ports“ hat ein Label in der Label-Spalte. Die Felder IPv4, IPv6 und MAC sind bei `custom` ohne Klick sichtbar. Kein horizontaler Scroll bei 320px bzw. 200 % Zoom.

### 13.8 Anlegen-Modus (2026-11-28, Branch `feature/container-create`)

Dasselbe Formular dient für `/containers/new` (Anlegen und Duplizieren, `docs/specs/container-create.md` §7). Abweichungen zum Bearbeiten:

- **Änderungsmarken aus** (Isabel), auch beim Duplizieren: Es gibt kein Original, gegen das „geändert“ oder „neu“ sinnvoll wäre. Abschnittsköpfe zeigen keine „n Änderungen“.
- **Zurücksetzen-Modi:** `marks` (Bearbeiten, „Zurücksetzen“ nur bei Änderungen, wie §7), `template` (Duplizieren, setzt den Abschnitt auf den aufbereiteten Vorlagen-Entwurf zurück), `none` (leeres Anlegen, kein Zurücksetzen-Button).
- **Name beim Duplizieren:** leer; der Vorschlag `<name>-2`, `-3` … wird per Button übernommen, nie automatisch.
- **Optionen für das Anwenden:** statt „Sicherung behalten“ die Checkbox „Nach dem Anlegen starten“ (Standard an). Ist sie aus, ist die Feldzeile „Wartezeit“ ausgeblendet (der Wert wird weiter gesendet und vom Server validiert).
- **Fokus nach Apply:** auf den Jobstatus `#edit-job-status` (`tabindex="-1"`), wie beim Bearbeiten nach dem Start des Jobs.

## Texte (Jelena)

**Stand Jelena (2026-11-28).** Status: **neu** = Schlüssel fehlt in `de.json`. **geändert** = Wert ändert sich. **ersetzt** = Schlüssel entfällt. `de.json` bleibt unverändert, Kilian übernimmt die Werte.

| Schlüssel | Status | Entwurf (Isabel) | Final (Jelena) |
|---|---|---|---|
| `edit.form.network.fixedIp.label` | neu | IP-Adresse | IP-Adresse |
| `edit.form.network.fixedIp.value.bridge` | neu | Automatisch | Automatisch |
| `edit.form.network.fixedIp.value.host` | neu | Die des Servers | Die des Servers |
| `edit.form.network.fixedIp.value.none` | neu | Keine | Keine |
| `edit.help.network.fixedIp.bridge` | neu | Eine feste IP-Adresse ist nur in einem eigenen Netzwerk möglich. | Eine feste IP-Adresse ist nur in einem eigenen Netzwerk möglich. |
| `edit.help.network.fixedIp.host` | neu | Im Host-Netzwerk nutzt der Container die Adressen des Servers. | Im Host-Netzwerk nutzt der Container die Adressen des Servers. |
| `edit.help.network.fixedIp.none` | neu | Ohne Netzwerk hat der Container keine Adresse. | Ohne Netzwerk hat der Container keine Adresse. |
| `edit.form.network.fixedIp.useCustom` | neu | Eigenes Netzwerk verwenden | Eigenes Netzwerk verwenden |
| `edit.form.network.add` | geändert | Netzwerk verbinden | Netzwerk verbinden |
| `edit.form.network.addMore` | neu | Weiteres Netzwerk verbinden | Weiteres Netzwerk verbinden |
| `edit.form.network.detach` | neu (sichtbarer Button) | Trennen | Trennen |
| `edit.row.network.remove` | geändert (nur aria) | Trennen (aria: „Netzwerk {name} trennen“) | Netzwerk {name} trennen |
| `edit.form.network.name.label` | geändert | Netzwerk | Netzwerk |
| `edit.form.network.ipv4.label` | geändert | IPv4-Adresse (optional) | IPv4-Adresse (optional) |
| `edit.form.network.ipv6.label` | geändert | IPv6-Adresse (optional) | IPv6-Adresse (optional) |
| `edit.form.network.mac.label` | geändert | MAC-Adresse (optional) | MAC-Adresse (optional) |
| `edit.help.network.ipv4` | geändert | Leer lassen für automatische Vergabe. Die Adresse muss im Subnetz des Netzwerks liegen. | Leer lassen für automatische Vergabe. Eine feste Adresse braucht ein Netzwerk mit festgelegtem Subnetz. |
| `edit.help.network.ipv6` | geändert | Leer lassen für automatische Vergabe. Die Adresse muss im Subnetz des Netzwerks liegen. | Leer lassen für automatische Vergabe. Eine feste Adresse braucht ein Netzwerk mit festgelegtem Subnetz. |
| `edit.help.network.ipv4.subnet` / `.ipv6.subnet` | neu (erst mit Backend-Endpunkt) | Subnetz {subnet}. Leer lassen für automatische Vergabe. | Subnetz: {subnet}. Leer lassen für automatische Vergabe. |
| `edit.help.network.mac` | geändert | Leer lassen für eine zufällige Adresse. | Leer lassen für die automatische Vergabe. Beispiel: 02:42:ac:11:00:02. |
| `edit.form.network.empty` | geändert (nicht im Entwurf) | Noch kein Netzwerk. Füge mindestens eines hinzu. | Noch kein Netzwerk verbunden. Verbinde mindestens eines. |
| `edit.validation.network.noSubnet` | neu (Fehler für Netzwerk ohne Subnetz) | Dieses Netzwerk hat kein festgelegtes Subnetz. Feste Adressen sind darin nicht möglich. | Dieses Netzwerk hat kein festgelegtes Subnetz. Lass das Feld leer oder wähle ein Netzwerk mit festgelegtem Subnetz. |
| `edit.form.port.publishAll.group` | neu | Image-Ports | Image-Ports |
| `edit.form.port.publishAll.label` | geändert | Automatisch veröffentlichen | Automatisch veröffentlichen |
| `edit.help.port.publishAll` | geändert (nicht im Entwurf) | Docker wählt für jeden Port einen freien Host-Port. | Veröffentlicht die Ports aus dem Image. Docker wählt je einen freien Host-Port. |
| `edit.form.ports.list.label` | neu | Veröffentlichte Ports | Veröffentlichte Ports |
| `edit.help.ports.list` | neu | Host-IP leer: alle Adressen des Servers. Host-Port leer: zufälliger Port. | Ohne Host-IP gelten alle Adressen des Servers. Ohne Host-Port wählt Docker einen freien Port. |
| `edit.help.port.container` | ersetzt (Kette unter der Liste entfällt) | Zwischen 1 und 65535. | entfällt, der Bereich steht in der Validierung |
| `edit.help.port.hostIp` / `edit.help.port.hostPort` | ersetzt als Kette | Leer lassen für alle Adressen des Servers. / Leer lassen oder 0 für einen zufälligen Port. | Kilian prüft, ob sie als Feldhilfe bleiben. Die Kette entfällt. |
| `edit.form.apply.group` | neu | Beim Anwenden | Beim Anwenden |
| `edit.form.apply.wait.label` | neu | Wartezeit | Wartezeit |
| `edit.help.apply.wait` | neu (nicht im Entwurf) | (fehlt) | Dockpit prüft den neuen Container so lange nach dem Start. Erlaubt sind 10 bis 120 Sekunden. |
| `edit.wait` | ersetzt | (Entwurf: Wartezeit) | entfällt, ersetzt durch `edit.form.apply.wait.label` und `edit.help.apply.wait` |
| `edit.keepBackup` | geändert (nicht im Entwurf) | Ursprünglichen Container als gestoppte Sicherung behalten | Alten Container als gestoppte Sicherung behalten |
| `edit.form.section.advanced` | geändert | Weitere Einstellungen | Weitere Einstellungen |

**Hinweise zur Umsetzung:**
- **MAC-Hilfe:** Isabels „zufällige Adresse“ ist ersetzt. Docker vergibt die Adresse automatisch, nicht zufällig. Gregor bitte per context7 gegenprüfen.
- **Trennen:** Sichtbarer Text und Screenreader-Name haben getrennte Schlüssel. So nennt der Screenreader den Netzwerknamen.
- **Platzhalter {subnet}:** Die Subnetz-Schlüssel bleiben ungenutzt, bis der Endpunkt `GET /api/docker/networks` existiert (§13.4).
- **Prüfen (Kilian):** `edit.form.network.list.label` („Netzwerke“) und `edit.wait` sind nach dem Umbau vermutlich ohne Verwendung. Die Verwendung ist vor dem Entfernen zu prüfen.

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
