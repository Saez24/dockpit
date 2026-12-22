# UI-Spezifikation Schritt 4: Compose-Stacks (Isabel)

Quellen: `docs/specs/stack-compose.md` (§0, §1, §3.3, §4, §6, §8, §10, §11, §14, §23), `docs/API.md` „Stacks mit Docker Compose“, ROADMAP B2-5.
Die B4/B5-Routen (network/volume, stop, start, remove, unregister, `source: deployed`) stehen noch nicht in `API.md`. Kilian liest die Formen dort nach, sobald das Backend fertig ist. Alles dazu hier folgt nur Spec §4/§9/§11.

## 0. Leitlinien
- Einfügen, ein Klick. Dialog nur bei `needsAck` oder Bestätigung einer destruktiven Aktion. Warnen statt blockieren.
- Formular wie Unraid: Label-Spalte, schmale Felder, Optionen sichtbar (keine Aufklapper für Optionen, keine Selects für 2 bis 4 Werte).
- Je Ansicht höchstens drei Farben neben Neutraltönen: `--accent`, `--warn`, `--bad` (Containerstatus über `app-container-status` unverändert).
- Genau eine gefüllte Primäraktion je Ansicht (`matButton="filled"`), sonst `outlined`.

## 1. Routen, Ablösung
| Route | Seite |
|---|---|
| `/stacks` | Liste (neu, Compose-API) |
| `/stacks/new` | Anlegen (`data.mode='create'`; Vorbelegung per Query `?name=` für fremde Projekte, nach `compose`-Namensregel prüfen) |
| `/stacks/:name` | Stack-Seite |

`canDeactivate: [confirmLeave]` wie bisher. Die alten Stack-Routen werden ersetzt. Der alte Code bleibt bis Schritt 5 unerreichbar im Repo. `app-secret-folders`, `app-stack-update-*`, Import-Dialog und „Entwurf verwerfen“ entfallen in der neuen Oberfläche. Links aus Containerliste und Bearbeiten-Seite zeigen auf registrierte Projekte aus der neuen Liste.

Neue Ordner: `features/stacks/compose/{list,page,vars,check-dialog,missing,job}`, `core/api/compose.ts` (Typen, Parser) und `compose.service.ts` (`@Service()`).

## 2. Liste `/stacks`
Aufbau wie `stack-list.html`: `.page-head` (h2 und „Stack anlegen“), Alert- und Status-Regionen, Karte mit `article` je Stack. `httpResource` + `reloadEvery(5000)`.

```
Stacks                                               [ + Stack anlegen ]
┌──────────────────────────────────────────────────────────────────────┐
│ network                       ● Läuft 3/3                   [Stoppen]│
│ /home/alex/compose/network · alex                                    │
│ Letztes Bereitstellen fehlgeschlagen                                 │
└──────────────────────────────────────────────────────────────────────┘
Fremde Compose-Projekte
  paperless        Gestoppt 0/4                          [Übernehmen]
```
- Name ist der Link (`.stack-link`). Pfad in Monospace, `overflow-wrap:anywhere`.
- Zustand als Form und Text: `running`, `partial` (`--warn`), `stopped`, `not_deployed`, `unknown`.
- Marken: „Datei fehlt“ (`missing`, warn), „Eigentümer geändert“ (warn), „Ablage fehlerhaft“ (bad), „n fremde Container“ (warn).
- Zeilenaktion: genau eine, `Stoppen` oder `Starten` (B5), nur mit Elevations-Recht. Alles Weitere auf der Stack-Seite.
- Fremde Projekte: „Übernehmen“ führt nach `/stacks/new?name=x`, Umschalter auf „Vorhandene Datei“. Nicht `adoptable`: Text statt Button.
- `availability.ok=false`: Banner oben (Meldung je `reason`, bei `compose_outdated` mit gefundener Version). Alle Aktionen `disabledInteractive` mit `aria-describedby` auf das Banner, Links zur Stack-Seite als reiner Text.
- Leerzustand: „Compose-Datei einfügen und bereitstellen.“ und „Stack anlegen“.

## 3. Anlegen `/stacks/new`
Spalte ≤ 880 px, `.stack-card`, `density.vars`, sticky `.stack-actions` (Muster aus `stack-editor.scss`).

```
← Stacks
Stack anlegen
        Name  [network            ]
      Quelle  (•) YAML einfügen   ( ) Vorhandene Datei
      Ordner  [/home/alex/compose/network            ]
   Dateiname  (•) compose.yaml ( ) compose.yml ( ) docker-compose.yaml ( ) docker-compose.yml
compose.yaml                                             Zeile 1:1 · 0 KiB
┌──────────────────────────────────────────────────────────────────────┐
│                                                                      │
└──────────────────────────────────────────────────────────────────────┘
Variablen                                        [+ Variable]
      Images  (•) Nur fehlende laden  ( ) Immer neu laden
   Wartezeit  [60] s
Wer Stacks bereitstellt, hat praktisch root auf diesem Server.
                  [Abbrechen]  [Nur speichern]  [Bereitstellen]
```
- Feldbreiten: Name 20rem, Ordner 32rem, Wartezeit 8rem. Label-Spalte 9rem ab 600 px Containerbreite, sonst gestapelt.
- Ordnervorschlag `/home/<angemeldeter Benutzer>/compose/<name>`, folgt dem Namen, bis der Nutzer das Feld ändert.
- „Vorhandene Datei“: Textfeld und Variablen ausgeblendet, Hinweis „Ordner und Datei müssen dir gehören.“. Primärbutton „Übernehmen“ (nur registrieren, dann Stack-Seite). Kein Bereitstellen ungesehen.
- **Bereitstellen** = `register` → (falls Variablen) `vars.save` → `check` → `deploy`. Nach gelungenem `register` sofort per `replaceUrl` auf `/stacks/:name` wechseln und dort fortsetzen, damit ein Fehler danach nicht als „Name vergeben“ wiederkehrt. YAML nie in Router-State, URL oder Storage.
- `compose_file_exists`: Meldung am Ordnerfeld mit Button „Vorhandene Datei übernehmen“ (schaltet um, eingefügter Text bleibt im Speicher). `compose_dir_invalid.reason` je Grund am Ordnerfeld. `stack_exists` am Namen.

## 4. Stack-Seite `/stacks/:name`
```
← Stacks
network                                     [● Läuft 3/3]
/home/alex/compose/network/compose.yaml · Eigentümer alex
Bereitgestellt 22.12.2026, 14:03 von alex
[Hinweisbox: nur bei Bedarf]
[Aktualisieren] [Stoppen/Starten]   Aktualisieren nimmt den bereitgestellten Stand; neue Änderungen an Datei und Variablen wirken nicht.
── Karte ──  compose.yaml (Editor) · Befunde · Variablen · Profile · Images · Wartezeit
── Gefahrenzone ──  [Stack entfernen …]  [Registrierung löschen …]
── sticky ──  [Prüfen]  [Speichern]  [Speichern und bereitstellen]
```
- Editor: `textarea.yaml`, `yaml-text.ts`, Tab/Esc-Verhalten, Strg/Cmd+S, 256-KiB-Grenze unverändert übernehmen.
- Primärbutton: „Bereitstellen“, bei ungespeicherten Änderungen „Speichern und bereitstellen“. Ablauf: `save` → `vars.save` → `check` → `deploy`.
- „Prüfen“: wie oben ohne `deploy`, Ergebnis als Befundbereich. Es speichert vorher, deshalb bei Änderungen „Speichern und prüfen“.
- Profile: Kontrollkästchen aus `check.availableProfiles`, vorbelegt mit `get.profiles`. Ändern hat keine Sofortwirkung.

### Hinweisbox (Zustände, in dieser Reihenfolge)
| Zustand | Inhalt |
|---|---|
| `lastOutcome` ∈ failed/cancelled/interrupted und `deployed` | Text und `[Vorherigen Stand bereitstellen]` (`check {source:"deployed"}`, ohne `revision`/`profiles`). Zusatz: „Daten in Volumes, Bind-Ordnern und Secret-Dateien werden nicht zurückgesetzt.“ |
| `changedOutside` | „Die Datei wurde außerhalb von Dockpit geändert.“ (neutral) |
| `fileState=missing` | warn; Editor leer und gesperrt; Rückweg, Aktualisieren, Starten nur Eigentümer |
| `writable=false` | Editor und Variablen `readOnly`; Grund je `readonlyReason`. Prüfen/Bereitstellen bleiben. Speichern wird nicht angezeigt |
| `403 compose_file_unreadable` | Kein Editor, keine Variablen, kein Fehlerzustand: Kopf aus den Listendaten, Stoppen, Starten und Entfernen bleiben nutzbar |

### ACL-Hinweis (§23)
Bei `get.acl=true` und `writable`: dauerhafte Zeile direkt über der Aktionsleiste, `id="acl-note"`, warn mit Symbol und Text: „Diese Datei hat zusätzliche Zugriffsrechte (ACL). Beim Speichern entfallen ACL und Gruppenrechte.“ Alle speichernden Buttons referenzieren sie per `aria-describedby`. Kein Dialog. Nach dem Speichern die Antwort neu laden, die Zeile verschwindet.

### Konflikte
`stack_revision_conflict`: vorhandene Konfliktbox („Neu laden“, „Meine Fassung kopieren“). `compose_owner_changed`, `busy` (mit `Retry-After`-Countdown), `rate_limited` wie bisher.

## 5. Variablen (`app-compose-vars`)
Quellen der Zeilen: Vereinigung aus `get.variables` (gespeichert), `check.variables` und `findings[variable_missing].name`. Kein YAML-Parsen im Client.

```
Variablen                               [Aus .env übernehmen] [+ Variable]
Name              Wert                          Status
DB_PASSWORD       [••••••••] [Anzeigen]         gespeichert          [Entfernen]
TZ                [Europe/Berlin     ]          neu                  [Entfernen]
API_KEY           [                  ]          fehlt (Pflicht)
LOG_LEVEL         [                  ]          Vorgabe aus Datei
```
- Echte `<table>` mit sichtbarem Kopf, ab < 600 px je Zeile gestapelt (Rollen im Template ausdrücklich setzen, Muster Import-Tabelle). Name Monospace.
- Gespeicherter Wert: Platzhalter `••••••••` (keine Längeninfo), leer lassen = unverändert; Tippen ersetzt. „Anzeigen“ holt genau diesen Wert (`vars.reveal`), zeigt ihn schreibgeschützt, „Verbergen“ verwirft ihn. Verwerfen auch bei Blur der Seite (`visibilitychange`), Destroy, Ende der Elevation, Benutzerwechsel. Kein Cache.
- Neue Werte: `type="password"`, `autocomplete="new-password"`, Umschalter „Anzeigen“.
- „fehlt“: `aria-invalid` und warn-Text, blockiert den Button nicht (der Server entscheidet).
- Fehler `compose_variable_invalid` mit `key` an die Zeile, sonst in die Alert-Region.
- **Löschen (L-17):** „Entfernen“ streicht die Zeile durch (Marke „wird gelöscht“, „Rückgängig“). Über der Aktionsleiste steht live: „Beim Speichern werden gelöscht: A, B“. Vor `vars.save` mit nicht leerem `delete` ein Dialog: alle Namen als Liste (nie gekürzt, scrollbar), Eingabe des Stack-Namens, Button „Variablen löschen“ in `--bad`. Grund: Security-Regel „stored variables: type the name“. Abbruch stoppt die ganze Kette.
- „Aus .env übernehmen“ (nur Eigentümer, nur auf der Stack-Seite): kleiner Dialog mit Kontrollkästchen „Vorhandene Werte überschreiben“ (aus). Ergebnis: „Übernommen: …“, „Übersprungen: Zeile n – Grund“. Bei ungespeicherten Variablenänderungen gesperrt mit Grund.
- Nicht-Eigentümer: Felder `readOnly`, nur „Anzeigen“.

## 6. Prüfen und Bestätigen
Während `check` (bis 90 s): Primärbutton „Wird geprüft …“, `aria-busy`, Status-Region sagt es einmal.

Ergebnis:
1. `422 compose_invalid`: Befundbereich (bestehende `.findings`), Klick springt zur Zeile; Schlüssel `compose.finding.<code>`, unbekannt → allgemeiner Text, nie roher Code. Darunter `<details>` „Ausgabe von Compose“ (offen bei `config_failed`), `<pre>` als Text. `command` mit „Kopieren“.
2. `200` mit `findings` (Netz/Volume fehlt): Abschnitt „Vor dem Bereitstellen“ (§7). Kein `deploy`.
3. `needsAck` leer: sofort `deploy`, kein Dialog.
4. sonst `app-compose-check-dialog` (lazy, `MatDialog`, `role="alertdialog"`, Breite ≤ 640 px, unter 600 px Vollbild).

### Dialog
```
network bereitstellen?
[Übernahme]        nur bei takeover
[Fremder Entwurf]  nur bei foreign_draft
Neue Warnungen (2)
  ▲ Hoch  Privilegierter Container · web · Zeile 12        [neu]
          true
  ▲       Ordner vom Host · db · Zeile 20                  [neu]
          /home/alex/db → /var/lib/data (lesen/schreiben)
▸ Bereits bestätigte Warnungen (3)
▸ Dienste, Netzwerke, Volumes, Ordner
Gültig noch 1:54                         [Abbrechen] [Trotzdem bereitstellen]
```
- Reihenfolge: hoch vor normal, neu vor alt. „Hoch“ als Text und Symbol, nicht nur Farbe.
- Ein Button bestätigt alles (`acknowledged = needsAck`), keine Einzel-Häkchen. Ohne Warnabschnitt heißt er „Bereitstellen“.
- Fremder Entwurf: Eigentümer, `draft.reasons` als Sätze, Images aus `plan.services`, **alle** `inputs[].path` und `binds[]` mit aufgelöstem Ziel, ausgeklappt. `writableByOthers` markieren.
- Übernahme (F-3): je Dienst Gegenüberstellung alt/neu (Name, Image, Mounts, Netze, Ports), ab < 600 px untereinander; `remaining`, `emptyVolumes` („entsteht leer“, warn), `foreignVolumes`, `originDirs`. Fester Text aus §10. Feld „Stack-Namen eintippen“, Button bis zur exakten Übereinstimmung gesperrt.
- `plan.forceRecreate`: Zeile „Alle Dienste werden neu erstellt.“ `plan.folders`: „Diese Ordner werden angelegt“. `plan.orphans`: „Bleiben laufen“.
- Nonce: `createCountdown` auf `expiresAt` (`aria-live="off"`, Ansage 20 s vorher). Abgelaufen: „Neu prüfen“.
- `deploy` antwortet `409 conflict`/`compose_ack_required`/`403 denied`: einmal neu prüfen, Dialog mit Hinweis „Etwas hat sich geändert“; nie automatisch erneut bereitstellen.
- Initialfokus auf die Überschrift (`autoFocus:'first-heading'`), bei Übernahme nicht auf den Button; `restoreFocus`.

### Darstellung von Werten (B2-5, verbindlich)
Gemeinsame Funktion und Komponente `shared/safe-text/` (`app-safe-text`), für **alle** Zeichenketten aus Datei oder Compose: `value`, Pfade, Namen, Images, Befundfelder, `composeOutput`, Job-Zeilen, `inputs`, `binds`, `takeover`.
- Steuer- und Format-Zeichen (`\p{Cc}` außer Zeilenumbruch/Tab, `\p{Cf}`, U+2028, U+2029; umfasst alle Bidi- und Nullbreiten-Zeichen) werden **ersetzt**, nicht nur ergänzt, durch eine sichtbare Marke `U+202E` (Rahmen `--warn`, Monospace). Darüber je Wert einmal: „Enthält unsichtbare Steuerzeichen.“
- Container: `direction:ltr; unicode-bidi:isolate; white-space:pre-wrap; overflow-wrap:anywhere`.
- Abgeschnitten = `value` endet auf `…` und `JSON.parse` schlägt fehl: Rohtext zeigen, danach **eigene** Marke außerhalb des Codeblocks (Rahmen `--warn`): „… Wert gekürzt. Den Rest siehst du nur in der Datei (Zeile 20).“ Zeile als Button, schließt den Dialog und springt. Kein CSS-`text-overflow` und keine eigene Kürzung im Client.
- Gültiges JSON: je Code lesbar formatieren (Bind `Quelle → Ziel (nur lesen)`), sonst eingerücktes JSON.

## 7. Fehlende Netzwerke und Volumes (`app-compose-missing`)
Abschnitt in der Karte, Überschrift bekommt den Fokus.
- Volume: Name, `[Anlegen]`.
- Netzwerk: Name; Typ `(•) bridge ( ) macvlan` direkt sichtbar. Bei macvlan Label-Spalte: Schnittstelle (Textfeld, „z. B. eno1“), Subnetz und Gateway (Pflicht), IP-Bereich, je 14rem. Hinweis aus §9 sichtbar.
- Ein Klick „Anlegen“ (nicht destruktiv, mit der `confirmNonce`). Danach neu prüfen; fehlt nichts mehr, läuft die begonnene Bereitstellung weiter. Nonce abgelaufen: zuerst neu prüfen, Eingaben bleiben.

## 8. Job und Live-Ausgabe (`app-compose-job`)
Ersetzt die Karte (Muster `phase='job'`). `get.lastJobId` erlaubt den Wiedereinstieg; `404` = still zur normalen Ansicht.

```
network wird bereitgestellt                              [Abbrechen]
Ordner ✓ → Starten ● → Überprüfen → Fertig
Dienste   web   ● startet      db   ● läuft
┌ Ausgabe ─────────────────────────────────────────────┐
│ Container network-db-1  Started                      │
└──────────────────────────────────────────────────────┘
Du kannst die Seite verlassen, der Vorgang läuft weiter.
```
- Abfrage `?from=<next>` jede Sekunde, nur bei sichtbarem Tab, `NO_ELEVATION_PROMPT`; `403` → Button „Verwaltungszugriff anfordern“. Netzfehler: Zeilen behalten, erneut versuchen.
- Ausgabe: `<pre role="log" aria-live="off" tabindex="0" aria-label="Ausgabe">`, nur Textbindung (`app-safe-text`-Funktion), nie `innerHTML`. Höhe `min(360px, 45dvh)`, höchstens 500 Zeilen. Folgt dem Ende nur, wenn schon unten; sonst Button „Zum Ende“. Lücke (`from` größer als angefragt): „Ältere Zeilen fehlen.“ `ng-container` je Zeile, `track` über Zeilennummer.
- Phasenwechsel und Ergebnis in einer `role="status"`-Region. Nach Ende Fokus auf die Ergebnisüberschrift.
- „Abbrechen“ ein Klick, Hinweis daneben: „Schon erstellte Container bleiben.“
- Ergebnis: `applied` „Bereitgestellt“; sonst Text je `reason`, betroffene Dienste mit Zustand, Exitcode, Neustarts; Ausgabe bleibt. Bei Fehlschlag und vorhandenem Stand Primärbutton „Vorherigen Stand bereitstellen“, daneben „Zurück zur Datei“.
- `createdFolders` als Liste. Nicht-neue Warnungen als eingeklapptes `<details>` „Hinweise (n)“.

## 9. Aktualisieren, Stoppen, Starten, Entfernen, Löschen
- Aktualisieren: nur mit `deployed`; `check {source:"deployed", pull:"always", waitSeconds}` → §6. Erläuterung steht dauerhaft daneben (§4) und in der Job-Ansicht.
- Stoppen/Starten: ein Klick → Job-Ansicht. Fremde Container werden genannt.
- Entfernen: `stack-remove-dialog` als Vorlage (Vorschau „Wird entfernt“/„Bleibt erhalten“, „Volumes löschen“ aus, neue Vorschau beim Umschalten, Countdown, byte-genauer Name). Zusatz: „Datei und Ordner bleiben.“
- Registrierung löschen: allen Admins mit Verwaltungszugriff anzeigen; ob es erlaubt ist, entscheidet der Server (N-2, `403 compose_file_readonly`). Bei Containern `disabledInteractive` mit „Erst Stack entfernen.“ Dialog: was verloren geht (Registrierung, **Namen aller gespeicherten Variablen**, bereitgestellter Stand), was bleibt (Datei), Name eintippen.

## 10. A11y-Abnahme (WCAG 2.2 AA)
- Ziele 44 px (coarse), 32 px nur `(pointer:fine) and (not (any-pointer:coarse))`; über `--ed-ctl`. Auch für „Anzeigen“, „Entfernen“, Profile, Radios.
- Radiogruppen als `fieldset`/`legend`; die `legend` steht in der Label-Spalte.
- Alert- und Status-Regionen dauerhaft im DOM. Jeder Feldfehler mit `aria-invalid`, `aria-describedby`.
- Gesperrte Buttons `disabledInteractive` mit sichtbarem Grund.
- Verschwindet das fokussierte Element, Fokus auf ein benanntes Ziel (Muster FRONTEND.md §15).
- `forced-colors`, `prefers-reduced-transparency` wie in `stack-editor.scss`. 320 px ohne horizontales Seitenscrollen.
- Zeilenaktionen mit Kontextname („DB_PASSWORD anzeigen“).

## 11. Styles für Kilian
Keine neuen globalen Tokens. Aus `styles.scss`: `--panel`, `--bg`, `--hover`, `--border`, `--field-outline`, `--text`, `--muted`, `--accent`, `--accent-glow`, `--warn`, `--bad`, `--danger-glow`, `--space-1…6`, `--r-sm` (8), `--r-md` (12), `--r-lg` (22), `--font-mono`; dazu `--ed-*` aus `density.vars`.
- Karte `--r-lg`, Padding 16/24/32 px nach Containerbreite; Abschnittsabstand `--space-5`; Zeilenabstand `--space-4`.
- Aktionsleiste und Dialog-Fuß: `color-mix(in srgb, var(--panel) 85%, transparent)`, `backdrop-filter: blur(20px)` (Projektstand; nicht 24 px, damit alle Seiten gleich aussehen).
- `.field-row`, `.hint`, `.alert-box`, `.stack-actions`, `.findings` aus dem Stack-Editor in ein Partial `shared/styles/_stack-form.scss` ziehen. Budget 6 kB je Stylesheet beachten.
```scss
.ctl-chip { border: 1px solid var(--warn); border-radius: var(--r-sm); padding: 0 var(--space-1); font: 0.85em var(--font-mono); color: var(--warn); }
.log { block-size: min(360px, 45dvh); overflow: auto; margin: 0; padding: var(--space-3); background: var(--bg); border: 1px solid var(--border); border-radius: var(--r-md); font: var(--ed-mono)/var(--ed-mono-lh) var(--font-mono); white-space: pre-wrap; overflow-wrap: anywhere; }
```

## 12. Texte (Jelena)
Neue Schlüsselgruppen `compose.*`, darunter `compose.finding.<code>` und `compose.warning.<code>` für jeden Code aus `API.md`, `compose.draft.<reason>`, `compose.job.reason.<reason>`, `compose.availability.<reason>`. Ein Test prüft die Codelisten gegen `de.json`. Buttonnamen und Erfolgsmeldungen verwenden dasselbe Verb.

## 13. Tests (Finn), Schwerpunkte
Ein Klick ohne `needsAck`; Dialog je `needsAck`-Art; `…` und U+202E in `value`; Variablenlöschen nur nach Namenseingabe; aufgedeckter Wert wird verworfen; Job-Polling ohne Passwortdialog; `compose_file_unreadable` lässt Stoppen/Entfernen zu.

## 14. Offene Punkte mit Empfehlung
| Nr. | Frage | Empfehlung |
|---|---|---|
| O-1 | Kein Home-Pfad in der Compose-API für den Ordnervorschlag | Backend liefert `home` in der Liste; bis dahin `/home/<user>` |
| O-2 | macvlan: keine Schnittstellenliste | Textfeld; später Liste vom Helper |
| O-3 | Variablen erst nach `check` bekannt, auf `/stacks/new` nur von Hand | So lassen; fehlende Pflichtwerte erscheinen nach dem ersten Klick als Zeilen |
| O-4 | `vars.import` mit Überschreiben ohne Namensvorschau | Häkchen (aus) genügt; Elena bestätigt |
| O-5 | Ein Button statt Häkchen je `needsAck`-Art | Ein Button (F-2, „ein Klick“); Elena bestätigt |
| O-6 | Namenseingabe beim Variablenlöschen ist nur clientseitig | Beibehalten; Elena entscheidet, ob der Helper `confirmName` verlangen soll |
| O-7 | Update-Marke je Stack in Liste und Kachel | Erst anzeigen, wenn der Update-Check auf die Registrierung umgestellt ist |
| O-8 | YAML-Datei vom Rechner hochladen | Nicht in diesem Schritt; Einfügen reicht |
