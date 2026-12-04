# Spec: Stack-Oberfläche (Meilenstein 0.5, Phase D6)

Status: **Entwurf Isabel, 2026-11-30**, zur Umsetzung durch Kilian. Texte: Jelena in [stack-ui-copy.md](stack-ui-copy.md). Dort stehen die verbindlichen Werte. Die Schlüssel unten sind Platzhalter mit dem Präfix `stacks.`. Weicht Jelenas Datei bei einem Schlüsselnamen ab, gilt ihre Datei. Tests: Finn.

Vertrag: [stack-apply.md](stack-apply.md) §17 (Frontend), §18 (Integration), §10.2 (Vorschau), §11.6 (Jobstatus), §14 (Codes). API: `docs/API.md` Abschnitt „Stacks“. Pflichten aus Elenas Reviews: **E5** (Entwurf nur im Komponentenspeicher), **E8** (`rollback_data_compat` je Dienst sichtbar), **D4-3** (Polling bei `403` beenden), **D5-6** (sensible `changes` maskiert, nur Text-Binding, nichts in Storage, URL oder globalem Store).

Design-Grundlage (übernommen, nicht neu erfunden): [container-edit-form.md](container-edit-form.md) §2 (Tokens), §3 (Seite, Karte, sticky Aktionsleiste), §9 (a11y), §13 (kompakt, Label-Spalte, Feldbreiten, drei Dichtestufen); `docs/FRONTEND.md` §11–§14 (Bearbeiten-Seite, `app-image-pull`, Remove-Dialog mit Namenseingabe und Countdown).

---

## 1. Grundsätze

1. **Geheimnisse (E5, D5-6), verbindlich:**
   - YAML-Text, Vorschau und aufgedeckte Werte liegen nur in Signalen der jeweiligen Komponente (Editor-Seite bzw. Vorschau-Dialog).
   - Verboten sind: `localStorage`, `sessionStorage`, IndexedDB, Cookies, URL, Query, Fragment, `history.state`, `Title`, ein Root-Service mit Signal oder Cache, `httpResource` mit geteiltem Cache sowie Autosave.
   - Der `StackService` (`core/api/stack.service.ts`) gibt Promises zurück und speichert keine Antworten.
   - Beim Zerstören der Editor-Komponente werden Text-Signal und `textarea.value` auf `''` gesetzt. Das ist eine Schutzmaßnahme, kein Ersatz für die Regeln oben.
2. **Nur Text-Binding:** Alle Serverwerte (Namen, Pfade, Images, Werte, Aufrufzeilen, `message`) werden über `{{ }}` bzw. `[value]` gebunden. `[innerHTML]` gibt es nicht. Codes erscheinen nur als i18n-Text, nie roh.
3. **Kein YAML im Client:** Das Frontend parst kein YAML. Es gibt nur Zeilenarithmetik (Zeile:Spalte, Sprung zu einer Zeile) und eine einfache Textsuche für `?service=` (§5.7).
4. **Bestehendes Design:**
   - Tokens aus `styles.scss` (`--space-*`, `--r-sm/md/lg`, `--font-mono`, `--field-outline`) und die Dichtevariablen `--ed-*`.
   - Die `--ed-*` liegen heute in `container-edit-theme.scss` am Selektor `.edit-page`. Kilian zieht sie in einen Sass-Partial `shared/styles/_density.scss` (Mixin `density-vars`), den beide Chunks einbinden. Das Haupt-Bundle bleibt unverändert.
   - Seitenrahmen wie bei Bearbeiten: Spalte höchstens 880 px, Karte `--panel` mit `--r-lg`, sticky Aktionsleiste, Container-Queries 600/720/760 px.
5. **Schrift:** Wie auf der Bearbeiten-Seite gilt die App-Schrift (system-ui). DM Sans ist noch nicht global gebündelt (eigener Roadmap-Schritt). Die Stack-Chunks bringen **kein** eigenes `@font-face` mit, sonst würde die Schrift doppelt geladen. Monospace über `--font-mono` (DM Mono mit Fallback `ui-monospace`).
6. **Farben je Ansicht:** Neutraltöne plus höchstens drei Signalfarben. Editor: `--accent`, `--warn`, `--bad`. Dialog: `--accent`, `--warn`, `--bad`. Liste: `--ok`, `--warn`, `--bad`, dazu `--accent` nur für die Hauptaktion und den Fokus. Das ist eine bewusste Abweichung, begründet in §13 D-9.
7. **Buttons:** Hauptaktion `matButton="filled"`, Nebenaktionen `matButton="outlined"`, destruktiv `outlined` in `--bad`. `mat-unelevated-button` gibt es nicht mehr (Abweichung siehe container-edit-form §11). Pillenform und Größen wie die Bearbeiten-Seite: 44 px bei Touch, 32 px nur unter `(pointer: fine) and (not (any-pointer: coarse))`, nie unter 24 px.

## 2. Navigation und Routen

- **Shell** (`shell.ts`, Array `nav`): neuer Eintrag direkt nach Container: `{ path: '/stacks', labelKey: 'nav.stacks' }`. Der Schlüssel folgt dem bestehenden Muster `nav.*`, das ist die einzige Ausnahme vom Präfix `stacks.`. `routerLinkActive` markiert damit auch `/stacks/…`.
- **Routen** (`app.routes.ts`, unter dem `authGuard`-Zweig, Reihenfolge wichtig):

| Pfad | Komponente | Guard / Daten |
|---|---|---|
| `stacks` | `StackList` (`features/stacks/stack-list`) | – |
| `stacks/new` | `StackEditor` (`features/stacks/stack-editor`) | `canDeactivate: [confirmLeave]`, `data: { mode: 'create' }` |
| `stacks/:name` | `StackEditor` | `canDeactivate: [confirmLeave]` |

- Beide Seiten werden lazy geladen (`loadComponent`). Liste und Editor sind getrennte Chunks.
- **`:name`** wird vor jeder Anfrage gegen `^[a-z0-9][a-z0-9_-]{0,31}$` geprüft und darf `-dockpit-bak-` nicht enthalten. Ist der Name ungültig, zeigt die Seite einen Fehlerzustand mit Zurück-Link und stellt **keine** Anfrage (Muster `CONTAINER_REF`).
- **Seitentitel** über den `Title`-Service: `stacks.title.list`, `stacks.title.new`, `stacks.title.editor` (`{name}`). Der Titel enthält nie YAML.
- **Kollision `/stacks/new`:** „new“ erfüllt die Namensregel. Die Neuanlage lehnt den Namen deshalb im Client ab (`stacks.new.nameReserved`). Der Helper lehnt ihn ebenfalls ab (§14 F-1).

## 3. Stack-Liste `/stacks`

### 3.1 Aufbau

```
Stacks                                                     [+ Neuer Stack]
[role=alert: Ladefehler / stack_unavailable]   [role=status: Lädt … / Meldungen]
[Hinweis: Docker nicht erreichbar – Dienststatus unbekannt]   (dockerUnavailable)
┌ Karte (eine Gruppe, Haarlinien zwischen Stacks) ─────────────────────────┐
│ media                                  Bereitgestellt · Entwurf weicht ab │
│   ! Außerhalb von Dockpit geändert: 1 Dienst                            │
│   app      media-app-1     ghcr.io/x/app:2.1        > Läuft   (+) Gesund│
│   db       media-db-1      postgres:16              # Gestoppt          │
│   2 verwaiste Dienste laufen weiter. Aufräumen folgt mit Phase E.        │
│ ──────────────────────────────────────────────────────────────────────── │
│ test                                     Entwurf, nie bereitgestellt     │
│   Noch keine Dienste bereitgestellt.                                     │
└──────────────────────────────────────────────────────────────────────────┘
Nicht von Dockpit verwaltet                                    (h3)
  nextcloud                                                    [Importieren]
  immich                                                       [Importieren]
```

- **Kopf:** `h2#stacks-title` (`tabindex="-1"`) links, rechts `a[matButton="filled"]` „Neuer Stack“ (`/stacks/new`, Plus-Icon wie „Neu“ in der Container-Liste). Bei `stack_unavailable` wird daraus ein gesperrter, fokussierbarer Button (`disabledInteractive`) mit sichtbarem Grund `stacks.list.newUnavailable`, wie `containers.newUnavailable`.
- **Seitenrahmen:** Spalte höchstens 960 px (Liste, kein Formular). Eine Karte `.card` mit `--r-lg` und Polster `--space-4`/`--space-5`.
- **Je Stack** ein `<article aria-labelledby>`:
  - Zeile 1: `h3` mit `a[routerLink]="['/stacks', name]"`, Name in `--font-mono` 600. Rechts daneben die Zustandsmarken als Text (§3.2). Die Zeile ist **nicht** als Ganzes klickbar, es gibt keine verschachtelten interaktiven Elemente. Das Linkziel hat eine Mindesthöhe von `--ed-ctl`.
  - Darunter Hinweiszeilen (Drift, Ergebnis, Ablage), danach die Dienste.
- **Dienste** als `<ul role="list">` mit Spaltenraster ab 600 px (Container-Query auf der Karte): `Dienst (mono) | Container (muted) | Image (muted, mono, overflow-wrap:anywhere) | Status | Health`. Eine sichtbare Kopfzeile gibt es nicht. Jede Zeile trägt einen `visually-hidden`-Satz für Screenreader („Dienst app, Container media-app-1, läuft, gesund“).
- **Unter 600 px:** Je Dienst zwei Zeilen. Oben Dienstname, Status und Health, darunter Container und Image in muted.
- **„Nicht von Dockpit verwaltet“:** eigener Abschnitt unter der Karte (`section` + `h3`), nur wenn `unmanagedProjects` nicht leer ist. Die Namen stehen als Liste in mono. Unterstützte Projektnamen erhalten einen Button „Importieren“. Der Dialog wählt eine Compose-YAML-Datei aus und zeigt Befunde des Helpers an. Der Import braucht Verwaltungszugriff und aktualisiert nach Erfolg die Liste. Die Buttons der Liste verwenden die kompakte Dichte der Editor-Controls mit 44 px auf Touch-Geräten.

### 3.2 Zustände und Marken

Die Status-Darstellung wird aus `containers.ts` (`.status`, `.status-icon`, `.health`) in eine geteilte Komponente `shared/container-status` mit den Inputs `state` und `health` herausgezogen. Container- und Stack-Liste nutzen sie. Form **und** Text tragen die Bedeutung, nie die Farbe allein.

| Daten | Darstellung | Schlüssel |
|---|---|---|
| Dienst `running` | Dreieck `--ok` + „Läuft“ | `stacks.service.state.running` |
| `exited`, `created` | Quadrat `--bad` + „Gestoppt“ bzw. „Angelegt“ | `…state.exited`, `…state.created` |
| `paused`, `restarting`, `removing`, `dead` | Quadrat `--bad` + Text je Zustand | `…state.<state>` |
| `missing` | Quadrat nur als Kontur, muted, + „Fehlt“ | `…state.missing` |
| `health` `healthy` | Schild `--ok` (wie Container-Liste) + sr-Text | `…health.healthy` |
| `unhealthy` | Schild als Kontur `--bad` + Text „Nicht gesund“ | `…health.unhealthy` |
| `starting` | Text muted „Startet“ | `…health.starting` |
| `none` | nichts | – |
| `sync: drift` | unter dem Dienst `--warn` „Außerhalb von Dockpit geändert“; Stack-Zeile `! … n Dienste` | `stacks.list.drift`, `…driftCount` |
| `sync: unknown` | muted „Status unbekannt“ | `stacks.list.syncUnknown` |
| `deployed: false` | Marke „Entwurf, nie bereitgestellt“ (neutral, Kontur) | `stacks.list.neverDeployed` |
| `draftDiffersFromDeployed` | Marke „Entwurf weicht ab“ (neutral) | `stacks.list.draftDiffers` |
| `applying` | Marke „Wird bereitgestellt“ (Text, keine Animation) | `stacks.list.applying` |
| `lastOutcome: rolled_back` | Hinweiszeile `--warn` „Letzte Bereitstellung wurde zurückgesetzt“ | `stacks.list.outcome.rolled_back` |
| `lastOutcome: rollback_failed` | Hinweiszeile `--bad`, Verweis auf `INSTALL.md` | `…outcome.rollback_failed` |
| `lastOutcome: interrupted` | Hinweiszeile `--warn` | `…outcome.interrupted` |
| `state: broken` | Hinweiszeile `--bad` „Ablage fehlerhaft“ | `stacks.list.broken` |
| `orphanedServices > 0` | muted „n verwaiste Dienste laufen weiter. Aufräumen folgt.“ | `stacks.list.orphaned` (Plural) |
| `services: []`, bereitgestellt | muted „Keine Dienste gefunden“ | `stacks.list.noServices` |

**Marken** (Zustand rechts in Zeile 1) sind Text mit 1 px Kontur `--field-outline`, Radius `--r-sm` und Polster `2px 8px`. Sie sind kein Button. Unter `forced-colors` ist die Kontur `CanvasText`.

### 3.3 Laden, leer, Fehler, Aktualisierung

- **Laden:** `role="status"` mit „Lädt …“ (`common.loading`) bis zur ersten Antwort.
- **Leer** (`stacks: []`): Statt der Karte steht der Text `stacks.list.empty` mit einem zweiten Button „Neuer Stack“ darunter (Einladung zum Handeln). Gibt es `unmanagedProjects`, folgt deren Abschnitt trotzdem.
- **Fehler:** dauerhafte `role="alert"`-Region wie in der Container-Liste. Die zuletzt geladene Liste bleibt stehen. `stack_unavailable` → `errors.stack_unavailable`, „Neuer Stack“ gesperrt. `docker_unavailable` bzw. `dockerUnavailable: true` → Hinweis `stacks.list.dockerUnavailable`. Dienstzeilen entfallen dann, Marken und Hinweise aus `stack.json` bleiben.
- **Aktualisierung:** `reloadEvery(5000, …)` nur bei sichtbarem Tab (wie die Container-Liste). Kein Flackern: Die vorhandene Liste bleibt bis zur nächsten Antwort stehen.
- **Meldungen per Router-State** (nie über die URL): „Entwurf verworfen“ (§9). Nach einer solchen Meldung geht der Fokus auf `h2#stacks-title`.

## 4. Neuer Stack `/stacks/new`

Dieselbe Komponente wie der Editor im Modus `create`. Damit gibt es nur einen Seitenrahmen, ein Textfeld und dieselbe Tastaturbedienung.

```
< Stacks
Neuer Stack                                                       (h2)
┌ Karte ─────────────────────────────────────────────────────────────────┐
│          Name  [media___________]   (w-mid, mono)                      │
│                Kleinbuchstaben, Ziffern, - und _; höchstens 32 Zeichen │
│   compose.yaml  Zeile 1, Spalte 1 · 0,2 von 256 KiB                    │
│                ┌ textarea mit Gerüst ──────────────────────────────┐   │
│                └───────────────────────────────────────────────────┘   │
│                Tab rückt ein. Zum Verlassen: Esc, dann Tab.            │
│                [Befunde, falls vorhanden]                              │
└────────────────────────────────────────────────────────────────────────┘
                                      [Abbrechen] [Prüfen] [Anlegen]
```

- **Name:** Signal Forms, `[formField]`. Fehler werden nach Berührung bzw. beim Anlegen über `shared/field-errors` angezeigt:
  - Muster verletzt → `stacks.new.nameInvalid`.
  - `-dockpit-bak-` → `stacks.new.nameInvalid`.
  - „new“ → `stacks.new.nameReserved`.
  - Name schon in der Liste → `stacks.new.nameExists`.
  - Name in `unmanagedProjects` → `stacks.new.nameForeign`.
  - Die Liste lädt die Seite einmal per `GET /api/docker/stacks`. Scheitert das Laden, entfällt die Vorprüfung. Der Server entscheidet ohnehin (`stack_exists`, `stack_name_foreign`, `stack_limit`).
  - Keine automatische Kleinschreibung: Eingaben werden nicht umgeschrieben.
  - Attribute: `autocomplete="off"`, `autocapitalize="off"`, `spellcheck="false"`.
- **Gerüst:** Das Textfeld ist vorbefüllt mit `stacks.new.scaffold` (Kommentarzeilen von Jelena) und der Struktur `services:` → `app:` → `image:`. Kilian prüft mit einem Test gegen `stackspec`, dass das Gerüst **nicht** `422 yaml_invalid` ergibt. Befunde ab Stufe 4 (etwa ein leeres `image`) sind gewollt und blockieren das Speichern nicht.
- **Dirty** heißt hier: Name nicht leer oder Text ≠ Gerüst. Dann gilt der Leave-Guard (§5.8).
- **Buttons:** „Abbrechen“ (outlined, → `/stacks`), „Prüfen“ (outlined, `validate`), „Anlegen“ (filled, `PUT` mit `baseRevision: ""`). „Vorschau und bereitstellen“ gibt es hier nicht.
- **Prüfen vor dem Anlegen:** Der Name ist Teil der Route, `validate` braucht also einen Namen. Ohne gültigen Namen ist „Prüfen“ gesperrt (`aria-disabled`, Grund `stacks.new.nameFirst`).
- **Nach dem Anlegen (`200`):** `router.navigate(['/stacks', name], { replaceUrl: true, state: { created: true, findings } })`. Der Editor lädt per `get` neu und sagt „Stack angelegt“ an. Die Befunde aus `save` gehen über den Router-State mit. Das ist zulässig: Befunde enthalten nach ST-27 nie Werte. Der Router-State wird vor der Übernahme geprüft (Codes nach Muster, Zeilen als Zahlen). Der YAML-Text geht **nie** in den State.
- **Fehler:** `stack_exists`, `stack_name_foreign` → Feldfehler am Namen. `yaml_invalid` → Befundliste. `stack_limit` → `role="alert"` oben.

## 5. Editor `/stacks/:name`

### 5.1 Aufbau

```
< Stacks
media                                       [Bereitgestellt] [Entwurf weicht ab]
Entwurf gespeichert 30.11.2026, 14:02 von admin · Revision 3f9a1c0e
Bereitgestellt 29.11.2026, 09:15 von admin · Revision 77b0d2aa
┌ Karte ─────────────────────────────────────────────────────────────────┐
│ [role=alert: Fehler] [Hinweis Ergebnis/Ablage]                         │
│ compose.yaml                     Zeile 14, Spalte 5 · 3,1 von 256 KiB  │
│ ┌ textarea ──────────────────────────────────────────────────────────┐ │
│ │services:                                                           │ │
│ │  app:                                                              │ │
│ └────────────────────────────────────────────────────────────────────┘ │
│ Tab rückt ein. Zum Verlassen: Esc, dann Tab. Strg+S speichert.         │
│ ── Befunde (3) ─────────────────────────── Stand: gespeichert 14:02 ── │
│ [Z 12:5] services.web.ports[#0] – Port-Angabe ungültig                 │
│ ── Optionen für das Bereitstellen ──────────────────────────────────── │
│       Wartezeit  [30] s   Hilfetext                                    │
│ ── Gefahrenzone (nur nie bereitgestellt) ────────────────────────────  │
│       Entwurf   [Entwurf verwerfen …]                                  │
└────────────────────────────────────────────────────────────────────────┘
              [Zurück] [Prüfen] [Speichern] [Vorschau und bereitstellen]   (sticky)
```

- **Rahmen:** `.edit-page`-Muster (880 px, Karte, sticky Aktionsleiste, `scroll-padding-block-end`). Eigene Klasse `.stack-page`, die Regeln stehen im eigenen Stylesheet. Jedes Stylesheet bleibt unter 6 kB.
- **Kopf:** Zurück-Link „Stacks“ (Chevron wie Bearbeiten), `h2#stack-heading` (`tabindex="-1"`) mit dem Namen in mono, Marken wie in der Liste (§3.2), darunter zwei Metazeilen in `--ed-hint` muted.
  - Datum per `DatePipe` (`dd.MM.yyyy, HH:mm`).
  - Revision als erste 8 Zeichen in mono. Die volle Revision steht im `title` und als `visually-hidden`-Text.
  - Ohne `deployed` lautet die zweite Zeile `stacks.editor.neverDeployed`.
  - `lastOutcome` erscheint als Hinweiszeile wie in der Liste.
- **`state: broken`:** `role="alert"` `errors.stack_storage_invalid` mit Verweis auf `INSTALL.md`. Fehlt `draft`, ist das Textfeld leer und `readonly`, alle Aktionen außer „Zurück“ sind gesperrt.

### 5.2 Textfeld

| Eigenschaft | Wert |
|---|---|
| Element | natives `<textarea id="stack-yaml">`, sichtbares `<label for>` „compose.yaml“ (`stacks.editor.label`) |
| Attribute | `spellcheck="false"`, `autocomplete="off"`, `autocapitalize="off"`, `autocorrect="off"`, `wrap="off"`, `aria-describedby="stack-yaml-hint stack-yaml-status"` (bei Fehlern zusätzlich die ID der Befundüberschrift) |
| Schrift | `--font-mono`, Größe `--ed-mono` (Handy 16 px, Touch-Laptop 14 px, Maus 12 px), **feste** `line-height` je Stufe 24/20/18 px (nötig für den Zeilensprung) |
| Layout | volle Kartenbreite (keine Label-Spalte, YAML braucht Breite). `tab-size: 2`, `white-space: pre`, horizontaler Scroll im Feld. Höhe `min(70dvh, 40lh)`, mindestens `16lh`, `resize: vertical`. Kein `field-sizing: content`, weil 256 KiB die Seite sprengen würden |
| Fläche/Rahmen | Fläche `--bg`, Rahmen `--ed-outline` (3,2:1), Radius `--r-sm`, Polster `--space-3`. Fokus: globaler Ring `outline 3px --accent`. Fehlerzustand nach abgelehntem Speichern: Rahmen `--bad`, `aria-invalid="true"` |
| Statuszeile | rechts über dem Feld (`#stack-yaml-status`, `aria-live="off"`, `tabular-nums`): „Zeile 14, Spalte 5“ (`stacks.editor.position`) und „3,1 von 256 KiB“ (`stacks.editor.size`). Größe in UTF-8-Bytes über `TextEncoder`, nach dem Tippen per `requestAnimationFrame` gebündelt. Über 256 KiB steht die Größe in `--bad`, „Speichern“ und „Prüfen“ sind gesperrt (Grund `stacks.editor.tooLarge`) |
| Position | aus `selectionStart` per Zeilenzählung, aktualisiert bei `selectionchange`/`input`/`keyup`/`click`, gebündelt per `requestAnimationFrame` |
| Hinweis | `#stack-yaml-hint` unter dem Feld, **immer sichtbar**: `stacks.editor.tabHint` („Tab rückt ein. Zum Verlassen: Esc, dann Tab.“) und `stacks.editor.saveHint` (Strg/Cmd+S) |
| Sperre | während `pending()` und während eines Jobs `readonly` (nicht `disabled`, damit Lesen und Kopieren gehen) |

### 5.3 Tastatur im Textfeld

| Taste | Wirkung |
|---|---|
| Tab | fügt an der Einfügemarke 2 Leerzeichen ein. Bei einer Auswahl über mehrere Zeilen rückt jede Zeile um 2 ein |
| Umschalt+Tab | entfernt bis zu 2 führende Leerzeichen jeder ausgewählten Zeile (bzw. der aktuellen) |
| Esc | setzt den einmaligen Modus „Tab verlässt das Feld“. Die nächste Tab- bzw. Umschalt+Tab-Taste bewegt den Fokus normal (Browser-Standard). Jede andere Taste, ein Klick oder `blur` hebt den Modus auf. Beim Setzen sagt die Live-Region `stacks.editor.tabEscapes` an, und der Hinweis unter dem Feld wird hervorgehoben (Schriftgewicht 600, Farbe `--text`). Esc schließt sonst nichts und verwirft nichts |
| Strg/Cmd+S | speichert wie der Button (`preventDefault`). Bei gesperrtem Speichern passiert nichts außer einer Ansage des Grundes |

- Einfügen über `document.execCommand('insertText')`, solange der Browser es kann, damit die Rückgängig-Historie erhalten bleibt. Rückfall: `setRangeText` und ein `input`-Event. Kilian prüft das Verhalten in Chromium und Firefox.
- Kein Auto-Einrücken bei Enter, keine Klammerergänzung (kommt mit CodeMirror in Phase F).
- WCAG 2.1.2 (keine Tastaturfalle): erfüllt, weil der Weg hinaus (Esc, dann Tab) sichtbar am Feld steht und auch Umschalt+Tab nach Esc funktioniert.

### 5.4 Aktionsleiste und Zustände

Reihenfolge: „Zurück“ (outlined) · „Prüfen“ (outlined) · „Speichern“ (outlined) · „Vorschau und bereitstellen“ (filled). Es gibt **eine** gefüllte Hauptaktion. Gesperrte Buttons bleiben fokussierbar (`disabledInteractive`) und nennen den Grund über `aria-describedby` auf eine sichtbare Zeile in der Leiste.

| Zustand | Prüfen | Speichern | Vorschau und bereitstellen |
|---|---|---|---|
| geladen, unverändert | aktiv | gesperrt (`stacks.editor.noChanges`) | aktiv |
| Text geändert (dirty) | aktiv | aktiv | gesperrt, Grund `stacks.editor.saveFirst` („Erst speichern“) |
| > 256 KiB | gesperrt | gesperrt | gesperrt |
| `pending()` (Anfrage läuft) | gesperrt | gesperrt | gesperrt, `aria-busy` an der Karte |
| Job läuft (§8) | ausgeblendet | ausgeblendet | ausgeblendet; die Leiste zeigt nur „Zurück“ bzw. „Status erneut abfragen“ |
| `state: broken` | gesperrt | gesperrt | gesperrt |

- **Speichern** (`PUT`, `baseRevision` = geladene Revision):
  - `200` → neue Revision und Metadaten (`savedAt` = jetzt, `savedBy` = Benutzer, bis zum nächsten `get`). Befunde in die Liste, Live-Ansage `stacks.editor.saved` bzw. `…savedWithFindings` (mit Anzahl).
  - `422 yaml_invalid` → nicht gespeichert, Befunde, Fokus auf die Befundüberschrift.
- **Prüfen** (`validate` mit dem **aktuellen** Text, ungespeichert):
  - `valid: true` ohne Befunde → Status `stacks.editor.valid`.
  - `missingImages` → Info-Liste `stacks.editor.missingImagesInfo` („wird beim Bereitstellen geladen“), kein Fehler.
- **Vorschau und bereitstellen:** `preview` mit `{revision, waitSeconds, keepBackup: false}`. Den Dialog-Chunk lädt die Seite parallel (Muster `RemoveLauncher`). `200` → Dialog (§7). Fehler → §5.9.
- **Zurück:** → `/stacks` (Leave-Guard greift).

### 5.5 Befunde

```
Befunde (3)                                    Stand: gespeichert 14:02
[Zeile 12:5]  Dienst web · services.web.ports[#0]
              Port-Angabe ungültig.
[Zeile 4:3]   services.web.environment.DB_PASS          auch [Zeile 2:3]
              Schlüssel doppelt.
 Hinweis      version – Angabe „version“ ist veraltet und wird ignoriert.
```

- **Abschnitt** `section` mit `h3#stack-findings-title` (`tabindex="-1"`) und Anzahl. Liste `<ul role="list">`, Haarlinien wie `row-list`.
- **Zeile:**
  - Ein `button[matButton]` (Textbutton, linksbündig, Mindesthöhe `--ed-ctl`), Text „Zeile 12, Spalte 5“ (`stacks.findings.position`). Sichtbar steht die Kurzform `Z 12:5` in mono mit `tabular-nums`, das zugängliche Label ist die Langform.
  - Daneben Pfad (mono, `overflow-wrap: anywhere`), bei `service` vorangestellt „Dienst web“, darunter der Text.
  - **Text:** `stackFindings.<code>`, sonst die vorhandenen Verletzungstexte der Bearbeiten-Seite für die Codes aus `violation.go`, sonst `stacks.findings.unknown`. Nie der rohe Code.
- **`line` = 0:** kein Button, nur Pfad und Text.
- **`relatedLine`:** zweiter Textbutton „auch Zeile n“ (`stacks.findings.related`).
- **Hinweise** (`version_obsolete`, weitere Hinweis-Codes nach Jelena): Marke „Hinweis“ in muted statt Fehlerstil. Sie zählen nicht als Fehler.
- **Klick:**
  - Fokus ins Textfeld, Auswahl von Spaltenbeginn (`column − 1`) bis Zeilenende, ohne Zeilenumbruch.
  - Scroll im Feld: `scrollTop = (line − 1) · lineHeight − clientHeight / 3`. Bei Spalten jenseits der sichtbaren Breite zusätzlich `scrollLeft`.
  - Die Statuszeile aktualisiert sich. Mit Esc und Tab kommt man zurück zur Liste.
- **Veraltet:** Ändert sich der Text nach dem Befundstand, erscheint über der Liste `stacks.findings.stale` („Seit der Prüfung geändert, Zeilen können verschoben sein“). Die Buttons bleiben aktiv.
- **Menge:** Zuerst 50 Einträge, dann der Button „Alle n anzeigen“ (`stacks.findings.showAll`). `findings_truncated` erscheint als letzte Zeile mit Hinweis.
- **Quelle und Stand:** rechts in der Überschrift „Stand: gespeichert 14:02“ bzw. „Stand: geprüft 14:05“ bzw. „Stand: Vorschau 14:06“ (`stacks.findings.source.*`).
- **Fehlerstil:** Ist mindestens ein Fehler-Befund vorhanden (nicht nur Hinweise) und kommt er aus `yaml_invalid`, `stack_invalid` oder `policy_violation`, hat der Abschnitt einen Rahmen `--bad` wie `.error-summary`, und `h3` steht in `--bad`. Befunde aus einem erfolgreichen `save` sind keine Blockade: kein roter Rahmen, Überschrift in `--text`.

### 5.6 Optionen für das Bereitstellen

Ein Abschnitt im Formularraster der Bearbeiten-Seite (Label-Spalte rechtsbündig, §13.2):

- **Wartezeit** `.w-num` 10–120 s, Standard 30 (wie Bearbeiten), Hilfe `stacks.editor.waitHelp` („je Dienst, bis er als gestartet gilt“). Ungültig → Feldfehler, „Vorschau“ sendet nicht.
- **„Sicherungen behalten“** steht **nicht** hier, sondern im Dialog, wie in §17 verlangt (§7.5).

### 5.7 Sprung über `?service=<dienst>`

- Der Parameter wird gegen die Dienstnamenregel aus `stackspec` geprüft (Kilian übernimmt die Regex aus `backend/internal/stackspec`, Befund `service_name_invalid`). Ist er ungültig, wird er ignoriert, ohne Meldung.
- **Suche im geladenen Text, ohne YAML-Parser:**
  1. Erste Zeile, die genau `services:` (optional mit Kommentar) in Spalte 1 trägt.
  2. Danach die erste Zeile mit Einrückung > 0 der Form `<einrückung><dienst>:` bzw. `"<dienst>":` / `'<dienst>':`, bevor wieder ein Schlüssel in Spalte 1 kommt.
- **Treffer:**
  - Auswahl wie bei Befunden (ganze Zeile) und Fokus ins Textfeld statt auf `h2`.
  - Live-Ansage `stacks.editor.jumpedToService` („Stack media geöffnet, Dienst app in Zeile 14“).
- **Kein Treffer:** Fokus auf `h2`, Hinweis `stacks.editor.serviceNotFound` in `role="status"`.
- Danach wird der Parameter per `router.navigate([], { queryParams: {}, replaceUrl: true })` entfernt, damit ein Neuladen nicht erneut springt. Der Parameter enthält nur den Dienstnamen und ist kein Geheimnis.

### 5.8 Verlassen und Lebensdauer des Entwurfs

- **Leave-Guard:** `LeaveGuarded` + `confirmLeave` (vorhanden). Der Guard fragt bei dirty Text, bei laufender Anfrage und bei laufendem Job.
  - Texte `stacks.leave.*`, ersatzweise `edit.leave.*`, nach Jelena.
  - Erster Button „Bleiben“ mit Autofokus, beim Job „Hier bleiben“.
  - Zusätzlich `beforeunload`.
- **Beim Verlassen** wird der Inhalt verworfen (E5). Es gibt keine Wiederherstellung.
- **Logout oder Benutzerwechsel:** Text sofort leeren (`effect` auf den Benutzer, wie bei Bearbeiten).
- **Ablauf oder Abgabe des Verwaltungszugriffs:** Der Text **bleibt** im Speicher, er ist ohnehin schon im Browser. Die nächste ändernde Aktion löst über den Interceptor den Erhöhungsdialog aus. Das ist kein Konflikt mit E5, weil nichts den Speicher der Komponente verlässt.
- **Öffnen ohne Verwaltungszugriff:** `get` liefert `403`, der Interceptor öffnet den Erhöhungsdialog. Bei Abbruch zeigt die Seite den Zustand `stacks.editor.elevationNeeded` mit dem Button „Verwaltungszugriff anfordern“ (filled). Nach Erfolg folgt `get` erneut. Es gibt keinen automatischen Wiederholungs-Loop.

### 5.9 Fehler (Editor)

Die Seite verzweigt nur über `error`. Texte kommen aus `errors.<code>`, Feinheiten aus `stacks.error.<code>`. Fehler stehen in einer dauerhaften `role="alert"`-Region oben in der Karte. Nach einem Fehler geht der Fokus dorthin (`tabindex="-1"`), außer bei Befunden (Fokus auf die Befundüberschrift).

| Code | Darstellung / Aktion |
|---|---|
| `stack_not_found` (get) | Fehlerzustand mit Zurück-Link, kein Formular |
| `stack_revision_conflict` (save, preview) | Alert „Der Entwurf wurde inzwischen geändert“ + Button „Aktuellen Stand laden“. Bei dirty Text vorher der Leave-Dialog („Deine Änderungen gehen verloren“). Tipp im Text: eigenen Text vorher kopieren |
| `yaml_invalid`, `stack_invalid`, `policy_violation` | Befundliste (§5.5) |
| `image_missing` | Pull-Kette (§6) |
| `no_changes` | **kein** Fehler: `role="status"` `stacks.editor.noChangesDeploy` („Alles ist bereits so bereitgestellt“) |
| `stack_budget_exceeded` | Hinweis-Kasten in `--warn` (Rahmen und Überschrift): „Geschätzte Dauer 52 min, erlaubt 45 min“ aus `estimatedSeconds`/`budgetSeconds`, gerundet auf Minuten. Rat: Wartezeit verkleinern oder Stack teilen. Der Kasten hat den Link „Zur Wartezeit“, der das Feld fokussiert (`stacks.budget.*`) |
| `stack_service_state` | `errors.stack_service_state` mit `service` und `state` (Zustandstext aus §3.2) |
| `busy`, `rate_limited` | Text + Button „Erneut versuchen (n s)“ nach `Retry-After` (Ganzzahl, höchstens 30, Standard 2) |
| `stack_name_foreign`, `stack_state_ambiguous`, `edit_in_progress`, `port_in_use`, `conflict`, `stack_storage_invalid`, `stack_unsupported`, `stack_unavailable`, `stack_limit`, `docker_unavailable`, `docker_error`, `helper_unavailable`, `internal`, `invalid_input` | `errors.<code>` |
| `elevation_required` | Interceptor (Erhöhungsdialog). Bei Abbruch `stacks.editor.elevationNeeded` |

## 6. Fehlende Images

Auslöser: `preview` → `422 image_missing` mit `missingImages[{service, ref}]`.

```
Fehlende Images (2)                                              (h3)
Vor dem Bereitstellen müssen diese Images auf dem Server liegen.
 1  app     ghcr.io/x/app:2.1        Geladen
 2  worker  ghcr.io/x/worker:2.1     Wird geladen …  [app-image-pull: Fortschritt, Abbrechen]
 3  db      postgres:16              Wartet
                                          [Alle laden] / [Erneut versuchen]
```

- **Panel** in der Karte über dem Textfeld (kein Dialog), `section` + `h3#stack-pull-title`, Fokus darauf beim Erscheinen. Die Liste ist eine echte Abfolge, deshalb nummeriert (`<ol>`).
- **Gleiche Refs** mehrerer Dienste werden zusammengefasst („app, web“). Eine Ref wird nur einmal geladen.
- **Ein Start für alle:** „Alle laden“ (filled) mit **einer** kurzen Bestätigung für die ganze Liste (`stacks.pull.confirmAll`, alle Refs als Text). Danach laufen die Pulls nacheinander über `app-image-pull`, ohne Einzelbestätigung.
  - Kilian ergänzt `app-image-pull` um einen Input `ref` (heute kommt die Ref aus dem Image-Feld) und um `confirm = false`. Der `PullHost` wird auf der Stack-Seite bereitgestellt.
  - `ImagePullService` hält ohnehin nur einen Job, das passt zur Abfolge.
- **Status je Zeile** als Text: Wartet / Wird geladen / Geladen / Schon vorhanden (`409 image_present`) / Fehlgeschlagen / Abgebrochen (`stacks.pull.state.*`). Den Fortschritt zeigt nur die laufende Zeile, über die vorhandene `app-image-pull`-Darstellung.
- **`rate_limited`** (3/min je Benutzer): Die Zeile zeigt „Wartet auf Freigabe (n s)“ und fährt danach selbst fort.
- **`failed`/`cancelled`:** Die Kette hält an, die folgenden Zeilen bleiben „Wartet“. Der Button „Erneut versuchen“ setzt bei der gescheiterten Zeile an. Texte `pull.code.<code>`.
- **Policy `enabled: false`:** kein Button, Text `pull.disabled.policy` bzw. `…unavailable`. Hinweis, die Images auf der Konsole zu laden.
- **Fertig:** Sind alle Zeilen „Geladen“ oder „Schon vorhanden“, folgt **automatisch** eine neue Vorschau mit unveränderter Revision und Wartezeit (§17). Meldet diese erneut `image_missing` für dieselben Refs, gibt es keine Schleife: Die Seite zeigt `stacks.pull.stillMissing` und stoppt. Ändert sich der Text während der Kette, wird nicht automatisch neu angefragt, und es erscheint `stacks.editor.saveFirst`.
- **Verlassen** während eines Pulls: Der Leave-Guard greift. Der Pull läuft serverseitig weiter (additiv, Pull-Spec).

## 7. Vorschau- und Bestätigungsdialog

### 7.1 Rahmen

- `MatDialog`, lazy Chunk `stack-preview-dialog`, `role="alertdialog"`, `aria-labelledby` auf den Titel, `aria-describedby` auf die Zusammenfassung **und** den Block „Wichtig“ (§7.2 Punkt 2). `autoFocus: 'first-heading'` wie der Remove-Dialog, `restoreFocus` auf „Vorschau und bereitstellen“.
- **Größe:**
  - ≥ 600 px: Breite `min(880px, 100vw − 32px)`, Höhe höchstens `100dvh − 48px`. Kopf und Aktionsleiste fest, nur `mat-dialog-content` scrollt (`overscroll-behavior: contain`).
  - < 600 px: Vollbild (`maxWidth: 100vw`, `height: 100dvh`, Radius 0), Aktionsleiste über der Safe Area.
- Radius 20 px (`mat.dialog-overrides`), Fläche `--panel`, Dichtevariablen `--ed-*` wie auf der Seite.
- Während einer Anfrage sind Esc und Klick auf den Hintergrund gesperrt (`disableClose`). Sonst schließt Esc wie „Abbrechen“.
- Die Vorschau-Antwort lebt nur in dieser Dialog-Komponente (`MatDialog`-Daten → Signal). Beim Schließen ist sie weg. Aufgedeckte Werte werden nie zurückgegeben.

### 7.2 Aufbau (Reihenfolge, verbindlich)

```
Stack „media“ bereitstellen                                    (h2, Titel)
3 Dienste: 1 neu, 1 ersetzen, 1 unverändert. Höchstdauer ca. 7 min. (Zusammenfassung)
┌ Wichtig (nur wenn vorhanden, Rahmen --warn) ───────────────────────────┐
│ ! Rollback auf migrierte Daten möglich: app, db  → Sprunglinks          │
│ ! 2 verwaiste Dienste laufen weiter (Phase E)                           │
└─────────────────────────────────────────────────────────────────────────┘
Reihenfolge             1 db   2 app   3 worker                  (ol, inline)
Dienste                                                          (h3)
  [Dienstblock db]  [Dienstblock app]  [Dienstblock worker]
Neue Netzwerke          media_default  (Subnetz automatisch)
Neue Volumes            media_data
Verwaiste Dienste       old (media-old-1) – läuft weiter, Aufräumen folgt mit Phase E
Weitere Warnungen       …
▸ Docker-Aufrufe (128)                                           (details, zu)
Diese Aktion wird protokolliert.                                 (confirm.audit)
──────────────────────────────────────────────────────────────────────────────
[ ] Sicherungen behalten        Hilfetext                        (§7.5)
Gültig noch 1:42                                                 (Countdown)
Zum Bestätigen „media“ eintippen  [__________]                    (mono)
                                           [Abbrechen] [Bereitstellen]
```

1. **Titel** `h2` mit `stacks.preview.title` (`{name}`).
2. **Zusammenfassung** (`#stack-preview-summary`): Anzahl je Aktion und „Höchstdauer ca. n min“ aus `estimatedSeconds`. Gerundet wird **auf** volle Minuten, unter 60 s steht „unter 1 min“.
3. **„Wichtig“** (`#stack-preview-important`), nur wenn mindestens einer dieser Punkte zutrifft: Dienste mit `rollback_data_compat` (Liste der Namen als Sprunglinks zu den Dienstblöcken), verwaiste Dienste, ein ersetzter Dienst mit `writableLayerLost`. Rahmen `1px --warn`, Radius `--r-md`, Überschrift mit Warn-Icon und Text. Das ist eine Zusammenfassung **zusätzlich** zur Anzeige je Dienst (E8).
4. **Reihenfolge** aus `order` als `<ol>` mit Dienstnamen in mono. Die Nummerierung ist berechtigt: Es ist die Startreihenfolge.
5. **Dienstblöcke** in der Reihenfolge von `order` (§7.3).
6. **Neue Netzwerke** (`networksCreated`): Name, Subnetze bzw. `stacks.preview.subnetAuto`. **Neue Volumes** (`volumesCreated`): Namen, Hinweis `stacks.preview.volumesKept` („werden nie gelöscht“).
7. **Verwaiste Dienste** (`orphanedServices`): Dienst und Containername, Hinweis `stacks.preview.orphanedHint` (laufen weiter, Phase E). Die Container-ID wird nicht angezeigt.
8. **Weitere Warnungen** auf Stack-Ebene (`warnings` außer `orphaned_services`, das schon in Punkt 3/7 steht).
9. **Docker-Aufrufe:** `<details>` geschlossen, `summary` mit Anzahl, Inhalt `<pre><code>` mit `calls.join('\n')`, mono, `--ed-hint`, `white-space: pre-wrap`. Gerendert wird erst beim Öffnen (wie die sensiblen Werte).
10. **Protokoll-Hinweis** `confirm.audit` (vorhanden).
11. **Bestätigungsbereich** (§7.5, §7.6) und Aktionsleiste.

### 7.3 Dienstblock

```
┌──────────────────────────────────────────────────────────────── Ersetzen ┐
│ app                                                               (h4)   │
│ media-app-1 · ghcr.io/x/app:2.1                                (muted)   │
│ ! Rollback-Hinweis: Startet die neue Version und schlägt danach ein     │
│   Schritt fehl, läuft die alte Version auf bereits geänderten Daten.     │
│ ! Schreibbarer Bind enthält setuid-Dateien.                              │
│ Unterbrechung      ja, von Stopp bis Prüfung                             │
│ Änderungen (3)                                                           │
│   image            ghcr.io/x/app:2.0 → ghcr.io/x/app:2.1                 │
│   env.DB_PASSWORD  ••••••••   [Anzeigen]                                 │
│ Anpassungen        …                                                     │
│ Netzwerke          media_default (Projekt) · Aliase: app                 │
│                    proxy · keine Aliase                                  │
│ Geht verloren      beschreibbare Schicht, 12 MB                          │
│ Bleibt erhalten    Volumes und Host-Ordner; anonyme Volumes: /data …     │
└──────────────────────────────────────────────────────────────────────────┘
```

- **Gestalt:**
  - `section` mit `aria-labelledby` auf `h4` (Dienstname, mono, 600) und `id="svc-<dienst>"` als Sprungziel.
  - Trennung durch Haarlinie, **nicht** als Einzelkarte (inset grouped, kein Karten-Baukasten).
  - Inhalt im Label-Raster (Label-Spalte `9rem` im Dialog, unter 600 px gestapelt).
- **Aktion** als Marke rechts (Text, Kontur): Neu / Ersetzen / Starten / Unverändert (`stacks.preview.action.<action>`).
- **`unchanged`** zeigt nur die Kopfzeile (Name, Marke, Image). Ohne Inhalt bleibt der Block eine Zeile hoch.
- **Warnungen des Dienstes** stehen direkt unter dem Kopf, **immer ausgeklappt**, je eine Zeile mit Warn-Icon und Text in `--warn` (`stacks.preview.warning.<code>`, für die bekannten Codes ersatzweise die vorhandenen Texte `edit.*`/`create.*`).
  - **`rollback_data_compat` steht immer an erster Stelle** und ist nie Teil eines `details` (E8).
  - `diff_unavailable` → statt „Änderungen“ der Hinweis `stacks.preview.diffUnavailable`.
- **Unterbrechung:** nur bei `replace` und `impact.downtime`.
- **Änderungen** (`changes`): Pfad in mono. Bei `create` nur der neue Wert, sonst `alt → neu`. Sensible Werte siehe §7.4. Mehr als 20 Änderungen: die ersten 20, dann „Alle n anzeigen“.
- **Anpassungen** (`adjustments`): wie Bearbeiten. Maskiert nur über das Server-Feld `sensitive`, fehlt es, gilt der Wert als sensibel (Elena S-1).
- **Netzwerke:** Name, Marke „Projekt“ bei `project: true`, Aliase als Liste bzw. „keine Aliase“ (SA-15).
- **„Geht verloren“** (`--bad` mit Icon und Text) nur bei `writableLayerLost`, mit Größe über `formatBytes`. Bei `writableLayerBytes: null` steht „Größe unbekannt“. **„Bleibt erhalten“** in neutral: fester Satz `stacks.preview.keptNote` plus `anonymousVolumesKept`. `anonymousVolumesDetached` erscheint in `--warn` mit Ziel und Name.

### 7.4 Maskierung sensibler Werte (Entscheidung D-3)

Gleiches Verhalten wie im bestehenden Bearbeiten-Ablauf (`container-edit.ts`, `<details>` mit `edit.reveal`): **Aufdecken nur per Klick, je Wert einzeln.**

- Ein Eintrag mit `sensitive !== false` (fehlendes Feld = sensibel, fail-closed) zeigt Pfad und die feste Maske `••••••••`. Die Maske hat immer 8 Zeichen und verrät keine Länge.
- Daneben ein Textbutton „Anzeigen“ mit `aria-pressed` und Kontextlabel `stacks.preview.revealAria` („Wert von env.DB_PASSWORD anzeigen“). Gedrückt wird daraus „Verbergen“.
- Der Klartext wird **erst nach dem Klick** gerendert (`@if (revealed())`) und beim Verbergen wieder aus dem DOM entfernt. Er wird nur per Interpolation gebunden.
- **Kein** „Alle anzeigen“. Der Aufdeckzustand gilt je Wert und Dialog-Instanz und springt bei jeder neuen Vorschau (z. B. nach `keepBackup`) auf verborgen. Er wird nirgends gespeichert.
- Unter dem Button bleibt Kopieren möglich, ein eigener Kopier-Button wird **nicht** angeboten.
- Die Aufrufliste (`calls`) enthält nach Spec keine Werte. Einen Create-Body gibt es bei Stacks nicht (anders als beim Bearbeiten, Elena I-2).

### 7.5 „Sicherungen behalten“ (`keepBackup`, U7)

- `mat-checkbox` im Bestätigungsbereich, Standard **aus**, Hilfetext `stacks.preview.keepBackupHelp`. Sichtbar nur, wenn mindestens ein Dienst `replace` ist, sonst entfällt das Kästchen.
- `keepBackup` ist an die Nonce gebunden (ST-17). Eine Änderung löst deshalb **sofort eine neue Vorschau** mit derselben Revision und Wartezeit aus:
  - Während der Anfrage ist das Kästchen gesperrt, die Inhalte bleiben stehen, `aria-busy` am Inhalt.
  - Danach: neue Nonce, Countdown neu, aufgedeckte Werte wieder verborgen, **eingetippter Name bleibt**.
  - Live-Ansage `stacks.preview.refreshed`.
  - Bei einem Fehler (etwa `conflict`) siehe §7.7. Das Kästchen springt auf den alten Wert zurück.

### 7.6 Countdown, Namenseingabe, Bereitstellen

- **Countdown** wie im Remove-Dialog (`createCountdown`):
  - Anzeige m:ss mit `aria-live="off"`, ab 30 s in `--warn`, eine Ansage 20 s vor Ablauf (`stacks.preview.expiresSoon`).
  - Liegt `expiresAt` außerhalb von (0, 120 s], zählt der Dialog 115 s.
  - Nach Ablauf: „Bereitstellen“ gesperrt, Text `stacks.preview.expired`, Button „Vorschau neu laden“ (outlined). Der eingetippte Name bleibt.
- **Namenseingabe:** Label `stacks.preview.typeName` (`{name}`), Eingabe mono, `autocomplete="off"`, `autocapitalize="off"`, `spellcheck="false"`. Vergleich **byte-genau** mit `confirmName`, ohne Trimmen. Signal Forms wie im Remove-Dialog.
- **„Bereitstellen“** (`matButton="filled"`, `--accent`): aktiv nur bei Übereinstimmung und gültiger Nonce. Der Button ist nicht rot, weil Bereitstellen nichts löscht. Volumes bleiben, die Wiederherstellung ist automatisch. Vorbild ist der Übernehmen-Button beim Bearbeiten.
- **`202 {jobId}`** → Dialog schließt mit `jobId`, die Seite wechselt in die Fortschrittsansicht (§8).

### 7.7 Fehler im Dialog

| Code (`apply` bzw. neue Vorschau) | Verhalten |
|---|---|
| `denied`, `conflict` | Vorschau automatisch neu laden. Der Grund bleibt mit `stacks.preview.reloaded` stehen, der Name muss neu eingetippt werden (wie Remove) |
| `busy`, `rate_limited`, `too_many_confirmations` | „Vorschau neu laden (n s)“ nach `Retry-After`. Bei `busy` bleibt der Name |
| `stack_revision_conflict` | Dialog schließt, Fehler auf der Seite (§5.9) |
| `edit_in_progress`, `stack_service_state`, `port_in_use`, `stack_state_ambiguous` | Text im Dialog (`role="alert"` über dem Bestätigungsbereich), „Bereitstellen“ gesperrt, „Vorschau neu laden“ angeboten |
| `elevation_required` | Interceptor. Nach erneuter Erhöhung ist die Nonce ungültig (gebunden an den Token-Hash), also neue Vorschau |
| keine Antwort / `502`/`504` bei `apply` | Dialog schließt. Die Seite zeigt `stacks.job.applyUncertain` und den Link zur Liste (Zustand `applying` prüfen). Kein automatischer erneuter Versuch |

Jede Fehlerantwort auf `apply` gilt als verbrauchte Nonce. Erst eine neue Vorschau macht den Dialog wieder bestätigbar. Nach einem Fehler geht der Fokus auf das Namensfeld bzw. auf die Fehlermeldung, wenn das Feld gesperrt ist.

### 7.8 Budget

`stack_budget_exceeded` kommt aus `preview`, bevor es eine Nonce gibt. Der Hinweis steht deshalb auf der Seite (§5.9), nicht im Dialog. Im Dialog erscheint nur die normale „Höchstdauer“ in der Zusammenfassung. Bei einer neuen Vorschau aus dem Dialog (§7.5) mit `stack_budget_exceeded` schließt der Dialog, und die Seite zeigt den Hinweis.

## 8. Fortschritt und Ergebnis

### 8.1 Ansicht

Nach `202` ersetzt die Fortschrittsansicht in der Karte Textfeld, Befunde und Optionen. Der Text bleibt im Speicher, aber verborgen. Der Fokus geht auf `h3#stack-job-title` (`tabindex="-1"`).

```
Stack „media“ wird bereitgestellt                                   (h3)
Phase: Dienste                                   [role=status, polite]
 1  db       Unverändert    [ok] Fertig
 2  app      Ersetzen       [>]  Neuer Container gestartet   (aktuell)
 3  worker   Neu            [ ]  Wartet
Der Verwaltungszugriff wird durch diese Abfrage nicht verlängert.  (muted)
```

- **Phase** (`stacks.job.phase.<phase>`) in einer `role="status"`-Region. Angesagt werden **nur Wechsel** von Phase oder aktuellem Dienst, nicht jede Sekunde. Wiederholte gleiche Texte erzeugen keine Ansage.
- **Dienstliste** als `<ol>` in `order` (aus der Vorschau, sonst aus `services`), mit `aria-live="off"`:
  - je Zeile Dienst (mono), Aktion (Marke) und Dienstphase (`stacks.job.servicePhase.<phase>`, Basis sind die Phasen von Bearbeiten und Anlegen, dazu `rolled_back`)
  - davor ein Zustandszeichen, immer mit Text: Kontur-Kreis „wartet“, gefüllter Kreis `--accent` „läuft“, Haken „fertig“, Pfeil zurück „zurückgesetzt“
  - der `currentService` trägt `aria-current="step"`, eine Fläche `--hover` und den sr-Text „aktuell“
- **Hinweis** `stacks.job.noExtend` (muted): Der Status verlängert den Verwaltungszugriff nicht. Die Shell zeigt die Restminuten.
- **Aktionsleiste** während des Jobs: nur „Zur Übersicht“ (outlined), mit Leave-Guard „Hier bleiben“. Der Job läuft im Helper weiter, auch wenn man geht.
- **Polling:** `GET /api/docker/stack-jobs/{jobId}` jede Sekunde. Nie zwei Anfragen gleichzeitig: Die nächste startet erst eine Sekunde nach der Antwort. Bei verborgenem Tab pausiert das Polling, bei Rückkehr wird sofort abgefragt. Die Anfrage setzt ein `HttpContext`-Flag, damit der Auth-Interceptor bei `403` **keinen** Erhöhungsdialog öffnet (sonst jede Sekunde ein Dialog).
- **Wiederaufnahme (Soll):** Die zuletzt gestartete `jobId` je Stack liegt in einem schlanken Root-Signal (`StackJobs`), nur im Speicher, ohne YAML, Vorschau oder Werte. Öffnet man den Editor bei laufendem Job erneut, erscheint die Fortschrittsansicht wieder. Das ist mit E5 vereinbar: Die `jobId` ist kein Geheimnis.

### 8.2 Abbruch des Pollings

| Antwort | Verhalten |
|---|---|
| `403 elevation_required` (D4-3) | Polling **endet sofort**. In `role="alert"`: `stacks.job.elevationExpired` („Verwaltungszugriff abgelaufen. Die Bereitstellung läuft weiter.“) + Button „Verwaltungszugriff anfordern“ (filled). Nach Erfolg wird **einmal** sofort abgefragt und das Polling fortgesetzt. Bei Abbruch bleibt der Zustand. Die Dienstliste bleibt mit dem letzten Stand stehen und ist als „Stand hh:mm:ss“ gekennzeichnet |
| `404 not_found` | Polling endet. `stacks.job.lost` („Status nicht mehr verfügbar, das Ergebnis steht in der Stack-Liste“) + Link „Zur Übersicht“ |
| Netzfehler, `502`, `503` | bis zu 5 Fehlversuche in Folge mit 2 s Abstand still weiter. Danach endet das Polling, `stacks.job.statusUnavailable` + „Status erneut abfragen“ (wie `edit.retryStatus`) |
| `outcome` ≠ `null` | Polling endet, Ergebnis (§8.3) |

### 8.3 Ergebnis

Der Fokus geht auf die Ergebnisüberschrift (`h3`, `tabindex="-1"`), das Ergebnis wird einmal angesagt.

| `outcome` | Darstellung |
|---|---|
| `applied` | Überschrift `stacks.job.outcome.applied`, Haken in `--ok`. Je Ergebnis erscheint nur eine Signalfarbe (`--ok`, `--warn` oder `--bad`), der Akzent des aktuellen Schritts entfällt mit dem Ende. Die Regel von höchstens drei Farben bleibt damit gewahrt. Darunter `message`, `notes` als Liste (`stacks.job.note.<note>`) |
| `rolled_back` | Überschrift in `--warn` `stacks.job.outcome.rolled_back`, darunter `message` (der feste Text des Servers nennt bei Bedarf die mögliche Datenmigration, E8), dann „Ausgelöst durch: Dienst app, Schritt: Neuen Container starten“ (`stacks.job.trigger`, Schritt aus `stacks.job.step.<step>`, `code` aus `stacks.job.code.<code>`), bei Laufzeitfehlern `exitCode` und `lastState`. **Kein** Button „Erneut versuchen“ (E8). Angeboten werden „Zum Editor“ und „Zur Übersicht“ |
| `rollback_failed` | Überschrift in `--bad`, `message`, Dienst und Schritt, fester Hinweis `stacks.job.rollbackFailedHelp`: Vorgänge sind gesperrt, bis die Wiederherstellung durchgelaufen ist (`INSTALL.md`). Kein Button zum Wiederholen |
| `interrupted` | Überschrift in `--warn`, `message`, Hinweis `stacks.job.interruptedHelp` (Helper wurde beendet, die Wiederherstellung läuft beim nächsten Start) |

- **„Zum Editor“** (filled bei `applied`, sonst outlined): blendet die Fortschrittsansicht aus, lädt per `get` die Metadaten neu und behält den Text im Speicher. Weicht `draft.revision` vom lokalen Stand ab, gilt §5.9 `stack_revision_conflict`.
- `step` und `code` werden nur über i18n-Schlüssel angezeigt. Ein fehlender Schlüssel ergibt `stacks.job.step.unknown`.

## 9. Entwurf verwerfen

- **Ort:** Abschnitt „Gefahrenzone“ am Ende der Karte (Muster `edit.danger`). Sichtbar nur bei `deployed === null`. Button „Entwurf verwerfen …“ (`matButton="outlined"`, Text in `--bad`). Hinweis `stacks.discard.hint`, bei dirty Text zusätzlich `stacks.discard.dirty` („ungespeicherte Änderungen gehen ebenfalls verloren“).
- **Ablauf:** `discard/preview` (kein Body) → lazy Dialog `stack-discard-dialog`, `role="alertdialog"`, gleicher Aufbau wie der Remove-Dialog:
  - Titel `stacks.discard.title` (`{name}`).
  - „Geht verloren“: Entwurf mit Größe (`formatBytes`), gespeichert am/von, Revision kurz. Weicht die Revision vom geladenen Stand ab, Hinweis `stacks.discard.revisionChanged`.
  - „Bleibt erhalten“: fester Satz, dass es keine Docker-Ressourcen gibt.
  - Countdown, Namenseingabe byte-genau, „Endgültig verwerfen“ (destruktiv `--bad`, Text in `--bg`, 5,3:1 wie im Remove-Dialog).
  - Fokus auf den Titel, `restoreFocus`.
- **Erfolg `204`:** Leave-Guard umgehen (Entwurf ist bewusst weg), Text leeren, `router.navigate(['/stacks'], { state: { discarded: name } })`. Die Liste zeigt `stacks.list.discardedNotice` und fokussiert `h2`.
- **Fehler:** `stack_deployed` → Dialog schließt, Text auf der Seite, Bereich wird ausgeblendet (neu laden per `get`). `denied` → neue Vorschau wie Remove. `busy` → „Erneut versuchen (n s)“. `stack_storage_invalid` → `errors.stack_storage_invalid`.

## 10. Integration in Bestehendes

### 10.1 Container-Liste (`containers.ts`)

- Die Seite lädt zusätzlich `GET /api/docker/stacks`: beim Öffnen und danach alle 30 s, nur bei sichtbarem Tab. Daraus entstehen eine Menge der Dockpit-Stack-Namen, eine Zuordnung `containerName → {stack, service}` aus `services[]` und die Menge `unmanagedProjects`.
- **Spalte „Stack“:**

| Fall | Darstellung |
|---|---|
| `composeProject` ist ein Dockpit-Stack | `a[routerLink]="['/stacks', p]"` mit dem Namen (Unterstreichung, Farbe `--text`, Fokusring global) |
| `composeProject` in `unmanagedProjects` oder sonst nicht in der Stack-Liste | Name als Text, darunter muted `stacks.containers.unmanaged` („nicht von Dockpit verwaltet“) |
| Stack-Liste nicht geladen (Fehler, `stack_unavailable`) | Name als Text **ohne** Hinweis. Ohne Wissen wird nichts behauptet |
| kein Projekt | `common.noValue` (wie heute) |

- **Menü „Bearbeiten“:** Bei einem Dockpit-Stack-Container wird der heute gesperrte Eintrag `containers.editCompose` zu einem aktiven Eintrag „Im Stack-Editor öffnen“ (`stacks.containers.openInEditor`). Ziel ist `/stacks/<p>?service=<dienst>` (Dienst aus der Zuordnung, ohne Treffer ohne `?service`). Für fremde Compose-Container bleibt der Eintrag gesperrt mit Grund.
- **„Duplizieren“** bleibt für alle Compose-Container gesperrt (Create-Spec O6). **„Entfernen“** bleibt gesperrt (RM-7), der Text verweist auf Stacks (`containers.removeCompose`, Feinschliff Jelena: „Entfernen · über Stacks, ab einer späteren Version“).

### 10.2 Bearbeiten-Seite (`compose_managed`)

Liefert `inspect` die Verletzung `compose_managed`, ersetzt ein Hinweisblock das schreibgeschützte Formular (§18). Die Gefahrenzone bleibt mit dem gesperrten Entfernen sichtbar.

```
┌ Karte ─────────────────────────────────────────────────────────────────┐
│ Dieser Container gehört zum Stack „media“ (Dienst app).          (h3) │
│ Stack-Container änderst du im Stack-Editor. So bleiben alle Dienste   │
│ des Stacks stimmig.                                                    │
│                                       [Im Stack-Editor öffnen]         │
└────────────────────────────────────────────────────────────────────────┘
```

| Fall | Hinweis | Aktion |
|---|---|---|
| `project` vorhanden **und** in der Stack-Liste (Dockpit-Stack) | `stacks.editRedirect.managed` (`{stack}`, `{service}`) | `a[matButton="filled"]` „Im Stack-Editor öffnen“ → `['/stacks', project]` mit `queryParams: { service }`. Dienst aus dem Label `com.docker.compose.service` der Inspektion, nur wenn er die Dienstnamenregel erfüllt, sonst ohne `?service` |
| `project` vorhanden, aber nicht in der Stack-Liste (fremdes Compose-Projekt) | `stacks.editRedirect.foreign` (`{project}`): Import über die Stack-Übersicht | Textlink „Zur Stack-Übersicht“ → `/stacks` (dort steht das Projekt unter „Nicht von Dockpit verwaltet“) |
| `project` vorhanden, Stack-Liste nicht ladbar | `stacks.editRedirect.unknown` (`{project}`) | Textlink „Stacks öffnen“ → `/stacks` |
| **`project` fehlt** (ungültiger Projektname, offener Punkt von Lukas) | `stacks.editRedirect.invalidProject`: gehört zu einem Compose-Projekt, dessen Namen Dockpit nicht verwalten kann. Ändern über die Konsole | **kein Button, kein Link zu Stacks**. Nur der vorhandene Zurück-Link. Begründung in §13 D-1 |

Der Fokus nach dem Laden liegt wie bisher auf `h2`. Der Hinweisblock steht direkt darunter und wird über die vorhandene Live-Region mit angesagt.

### 10.3 Entfernen

- Liste und Gefahrenzone: Der Sperrgrund für Stack-Container verweist auf „Stacks“ (`containers.removeCompose`, `edit.danger.*`). Ganze Stacks entfernen kommt mit Phase E, ein Button dafür entsteht jetzt **nicht**.
- Remove-Dialog bei `remove_refused` mit `compose_managed`: Der vorhandene Text nennt das Projekt. Ist es ein Dockpit-Stack, kommt der Textlink „Im Stack-Editor öffnen“ dazu (gleiche Regel wie §10.2, ohne Button-Gewicht).

## 11. Barrierefreiheit (WCAG 2.2 AA)

### 11.1 Fokusführung

| Ereignis | Fokus |
|---|---|
| Liste geladen / Rückkehr mit Meldung | `h2#stacks-title` nur bei Meldung, sonst kein Fokusraub |
| Editor geladen | `h2#stack-heading`. Mit gültigem `?service`-Treffer das Textfeld (§5.7). Die Live-Region sagt den Stack-Namen an |
| `/stacks/new` geladen | Namensfeld |
| Speichern ok | bleibt am auslösenden Element (Button bzw. Textfeld bei Strg+S), Ansage |
| Speichern/Vorschau mit Befunden als Fehler | `h3#stack-findings-title` |
| Befund angeklickt | Textfeld, Zeile ausgewählt |
| Fehler (Alert) | Alert-Element (`tabindex="-1"`) |
| Pull-Panel erscheint | `h3#stack-pull-title` |
| Dialog geöffnet | Titel (`first-heading`). Esc schließt (außer bei `pending`) und gibt den Fokus an „Vorschau und bereitstellen“ zurück |
| `keepBackup` geändert, neue Vorschau | bleibt auf dem Kästchen |
| Fehler beim Bereitstellen im Dialog | Namensfeld, bzw. Meldung bei gesperrtem Feld |
| Job gestartet | `h3#stack-job-title` |
| Ergebnis da | Ergebnisüberschrift |
| `403` beim Polling | Alert mit dem Button „Verwaltungszugriff anfordern“ |
| Verwerfen-Dialog geschlossen ohne Aktion | Button „Entwurf verwerfen …“ |

### 11.2 Live-Regionen

- Eine `aria-live="polite"`-Region je Seite (visually-hidden, Muster `EditLiveRegion` mit Wechselzeichen gegen verschluckte Wiederholungen). Inhalte: geöffnet, gespeichert (mit Anzahl Befunde), geprüft, Sprung zum Dienst, Tab-Modus, Pull-Fortschritt je Image (nur Start und Ende), Vorschau aktualisiert.
- Fehler über `role="alert"`, Job-Phase über die eigene `role="status"`-Region (§8.1).
- **Nicht live:** Zeile:Spalte, Größe, Countdown (bis auf die eine Ansage), Dienstliste im Fortschritt.

### 11.3 Tastatur (Übersicht)

| Element | Tab | Enter/Leertaste | Esc |
|---|---|---|---|
| Textfeld | fügt 2 Leerzeichen ein (§5.3) | Zeilenumbruch | danach verlässt Tab das Feld |
| Befund-Button | erreichbar | springt zur Zeile | – |
| Dialog | Fokus bleibt im Dialog (CDK-Falle, gewollt bei modalem Dialog) | – | schließt (außer `pending`) |
| „Anzeigen“ bei sensiblem Wert | erreichbar | schaltet um (`aria-pressed`) | – |
| `details` Docker-Aufrufe | `summary` erreichbar | klappt auf | – |

### 11.4 Kontrast (auf `--panel` #161c24, nachgerechnet)

| Vordergrund | Verhältnis | Einsatz |
|---|---|---|
| `--text` #e6edf3 | > 12:1 | Fließtext |
| `--muted` #8b98a8 | ≈ 5,8:1 | Metazeilen, Hinweise |
| `--accent` #4cc2ff | ≈ 8,6:1 | Fokus, aktueller Schritt |
| `--ok` #3fb950 | ≈ 6,8:1 | Läuft, Ergebnis ok |
| `--warn` #d29922 | ≈ 6,8:1 | Warnungen, Countdown |
| `--bad` #f85149 | ≈ 5,1:1 | Fehler, Gestoppt |
| `--ed-outline` #5f6b7c (Rahmen) | ≈ 3,2:1 | Textfeld, Eingaben (1.4.11) |
| Markenkontur `--field-outline` | ≈ 5,8:1 | Marken |

Auf `--bg` (Textfeldfläche) liegen alle Werte gleich hoch oder höher.

### 11.5 `forced-colors`, Bewegung, Zoom

- **`forced-colors: active`:**
  - Statuszeichen (Dreieck, Quadrat, Schild, Schrittkreise) bekommen eine Kontur `1px solid CanvasText`. Flächenfarben verschwinden, die Form bleibt.
  - Marken, Rahmen von „Wichtig“, Pull-Panel, Befundrahmen und Aktionsleiste stehen in `CanvasText`, die Aktionsleiste ist opak.
  - Der aktuelle Schritt hat zusätzlich `outline: 2px solid Highlight`.
  - Die Maske `••••••••` ist Text und bleibt sichtbar.
- **`prefers-reduced-motion`:** keine Übergänge, auch nicht im Dialog. Es gibt ohnehin keine eigene Animation, auch keinen Spinner. Laufendes wird über Text gezeigt.
- **200 % Zoom und 320 px Breite:** Liste und Dialog ohne horizontalen Seitenscroll (gestapelte Zeilen, `overflow-wrap: anywhere` für Images, Pfade und Aufrufzeilen). Das Textfeld scrollt horizontal **in sich**. Das ist für Code nach WCAG 1.4.10 als zweidimensionaler Inhalt zulässig.
- **Zielgrößen:** alle Buttons, Links in Zeilen, Befund-Buttons, „Anzeigen“ und Checkboxen haben `--ed-ctl` (44/32 px). Zwischen benachbarten Textbuttons liegt mindestens `--space-1`.

## 12. Technik und Bundle

- **Ordner:** `features/stacks/` mit `stack-list/`, `stack-editor/` (einschließlich `/new`), `stack-preview-dialog/`, `stack-discard-dialog/`, `stack-job/` (Fortschritt als Kindkomponente des Editors), `stack-pull-chain/`.
- **Services:**
  - `core/api/stack.service.ts` (`@Service()`) kapselt alle Routen und gibt Promises zurück, ohne Cache und ohne Signal-Zustand.
  - `stacksResource` für die Liste (`httpResource`, enthält nur E7-Daten ohne Geheimnisse, darf geteilt werden).
  - Typen in `core/api/stack.ts`, feldgleich zu `API.md`.
- **Lazy:** Liste und Editor als eigene Routen-Chunks, Dialoge als eigene Chunks per `import()`, `app-image-pull` per `@defer` erst im Pull-Panel. `shared/container-status` ist klein und liegt im Chunk der Container- bzw. Stack-Liste.
- **Keine neuen Pakete:** kein CodeMirror (Phase F), kein YAML-Parser, kein Diff-Paket. Das Haupt-Bundle wächst nur um den Nav-Eintrag und die Routen-Definitionen. Gate: initial übertragen höchstens +0,5 kB gegenüber `main`.
- **Styles:** je Stylesheet < 6 kB (`anyComponentStyle`). Die `--ed-*` kommen aus dem gemeinsamen Partial (§1.4). Die Bearbeiten-Seite wird darauf umgestellt, ohne sichtbare Änderung (Finn prüft mit den vorhandenen Tests).
- **CSP:** keine Inline-Skripte, kein `[innerHTML]`. Styles nur über die Komponenten-Stylesheets, die nach der bestehenden `ngCspNonce`-Regel ausgeliefert werden.
- **Gate:** `npx ng build` ohne Budget-Warnung, `npx ng test` grün. Der i18n-Test (`i18n-keys.spec`) deckt die neuen `errors.*`- und `stackFindings.*`-Schlüssel aus `API.md` bzw. Spec §14 ab.

## 13. Entscheidungen

| # | Entscheidung | Begründung |
|---|---|---|
| **D-1** | **`compose_managed` ohne `project`: kein Button „Im Stack-Editor öffnen“, nur Hinweis, kein Link zu Stacks.** Vorschlag von Lukas angenommen, mit einer Präzisierung: auch **kein** Link zur Stack-Übersicht | (1) Ohne geprüften Projektnamen gibt es kein sicheres Ziel. Der Link aus dem rohen Labelwert zu bauen, würde die Prüfung RM-4 umgehen. (2) Ein Name, der RM-4 verfehlt, verfehlt auch die strengere Stack-Regel (≤ 32 Zeichen), kann also nie ein Dockpit-Stack sein. (3) Die Stack-Liste führt solche Projekte auch nicht unter „Nicht von Dockpit verwaltet“ (ebenfalls RM-4). Ein Link dorthin wäre eine Sackgasse. Der Hinweis nennt deshalb den einzigen Weg: die Konsole |
| D-2 | Button nur bei **bestätigtem** Dockpit-Stack (Projekt in `GET /api/docker/stacks`), sonst Hinweis mit Textlink | Ein gültiger Projektname heißt nicht, dass es ein Dockpit-Stack ist. Der Editor würde sonst bei `stack_not_found` landen |
| **D-3** | Sensible Werte: **maskiert, Aufdecken per Klick je Wert**, Klartext erst nach dem Klick im DOM, kein „Alle anzeigen“, kein Kopier-Button | Gleiches Verhalten wie der freigegebene Bearbeiten-Ablauf (`edit.reveal`), D5-6 verlangt „standardmäßig maskiert“, nicht „nie sichtbar“. Ein Admin mit Verwaltungszugriff sieht dieselben Werte ohnehin im Textfeld. Wer gar nicht aufdeckt, könnte nicht prüfen, ob er das richtige Geheimnis ersetzt |
| D-4 | `keepBackup` im Dialog, Änderung löst eine neue Vorschau aus | §17 verlangt das Kästchen im Dialog, `keepBackup` ist aber an die Nonce gebunden (ST-17) |
| D-5 | Wartezeit auf der Seite, nicht im Dialog | `stack_budget_exceeded` kommt ohne Nonce aus `preview`. Der Nutzer muss die Wartezeit **vor** dem Dialog ändern können |
| D-6 | Escape-Weg aus dem Textfeld: **Esc, dann Tab**, Hinweis dauerhaft sichtbar | Verbreitetes Muster (u. a. CodeMirror, VS Code „Tab moves focus“), erfüllt 2.1.2 mit Hinweis. Ein Umschalter wäre ein weiteres Bedienelement |
| D-7 | Eine Bestätigung für die ganze Pull-Kette statt je Image | Pull ist additiv. Fünf gleiche Rückfragen hintereinander erziehen zum Wegklicken |
| D-8 | Fortschritt auf der Seite statt im Dialog | wie Bearbeiten. Der Job kann bis 45 min dauern, ein modaler Dialog würde die App blockieren |
| D-9 | Liste mit `--ok`/`--bad` für den Dienststatus **und** `--warn` für Drift und Hinweise (Abweichung von „höchstens 3 Farben“, wenn man `--accent` mitzählt) | Die Statuszeichen müssen denen der Container-Liste gleichen (gleiche Daten, gleiche Form). Drift ist kein Fehler und darf nicht rot sein. `--accent` steht nur an der Hauptaktion und am Fokus, nicht im Inhalt |
| D-10 | `/stacks/new` lehnt den Namen „new“ ab | Routenkollision mit `/stacks/:name` (§2) |
| D-11 | Befunde nach dem Anlegen über den Router-State | Befunde enthalten keine Werte (ST-27). Der YAML-Text geht nie in den State |
| D-12 | Polling mit `HttpContext`-Flag ohne Auto-Erhöhung | Sonst würde der Interceptor bei `403` jede Sekunde den Erhöhungsdialog öffnen. D4-3 verlangt Abbruch und Hinweis |

## 14. Offene Punkte

| # | An | Punkt |
|---|---|---|
| F-1 | Lars/Gregor | Geschlossen. Client (D-10) und Helper reservieren `new` für die Neuanlage unter `/stacks/new`. |
| F-2 | Kilian | `app-image-pull` braucht die Inputs `ref` und `confirm` (§6). Bitte prüfen, ob der Umbau die Bearbeiten-Seite unberührt lässt (Tests in `pull/`) |
| F-3 | Kilian | Prüfen, dass das Gerüst (§4) kein `yaml_invalid` ergibt, Test gegen das Verhalten von `stackspec` (Fixture aus dem Backend-Test) |
| F-4 | Jelena | Alle `stacks.*`-Schlüssel dieser Spec, `nav.stacks`, `stackFindings.<code>` (Spec §14), `errors.<code>` für die neuen Codes, die Texte `stacks.job.step.<step>`, `…phase.<phase>`, `…servicePhase.<phase>`, `…note.<note>`, `…code.<code>`, Gerüst-Kommentare, Feinschliff `containers.removeCompose` |
| F-5 | Finn | Abnahme: Fokus-Tabelle §11.1, Tastatur §5.3 (Esc/Tab, Umschalt+Tab, Rückgängig nach Tab), Maskierung (Klartext nicht im DOM vor dem Klick), keine Daten in `localStorage`/`sessionStorage`/URL/`history.state` außer §4/§9 (Test über Spies), Polling-Abbruch bei `403`, keine Pull-Schleife, 44/32 px |

Keine Frage an den Nutzer offen: Alle Punkte lassen sich im Team klären.
