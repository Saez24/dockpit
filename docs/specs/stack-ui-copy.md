# Stacks im Frontend: UX-Copy und i18n-Keys (Phase D6)

Autor: Jelena (UX-Copy). Quellen: `docs/specs/stack-apply.md` §11.6, §14, §15, §17, §18, `docs/API.md` Abschnitt „Stacks“, `backend/internal/dockeredit/stack_catalog.go`, `docs/specs/container-edit-form-copy.md`.
Status: Vorschlag. `frontend/src/i18n/de.json` ist **nicht** geändert. Kilian übernimmt die Keys. Die Gestaltung liegt in `docs/specs/stack-ui.md` (Isabel).

## Konventionen

- Keys: flach, Präfix `stacks.` für Stack-spezifische Texte. Neue Fehlercodes stehen als `errors.<code>` in `de.json`, wie bei Container-Fehlern.
- Platzhalter im Format der bestehenden `de.json`: `{name}`, `{n}`, `{service}`, `{state}`, `{step}`, `{line}`, `{column}`, `{path}`, `{subnet}`, `{seconds}`, `{estimated}`, `{budget}`, `{time}`, `{size}`, `{code}`, `{order}`. Die Ausgabe erfolgt über `locale.format()`.
- Plurale: Suffixe `.one` und `.other`. Der Component wählt den Key.
- Geschützte Leerzeichen (U+00A0) vor Einheiten: `{seconds} s`, `{n} Min.`, `{size} MiB`. In dieser Datei steht ein geschütztes Leerzeichen als „ “. Die bestehende `de.json` nutzt normale Leerzeichen. Siehe offene Punkte.
- Einheiten `MiB`, `KiB`, `GiB` sind Literale. Dezimalkomma in Zahlen (`1,5`).
- Keine Em-Dashes, keine Füllwörter, max. 15 Wörter je Satz, aktive Sprache.
- Keine rohen Server-Codes im sichtbaren Text. Codes dienen nur als Schlüssel.
- Fehler laufen über `errors.<code>` (API.md „Fehler“, Whitelist). Befunde laufen über `stackFindings.<code>`.
- Richtlinien-Befunde aus dem Einzelcontainer (`violation.go`) nutzen die bestehenden Keys aus `container-edit-form-copy.md` (Tabelle `CODE_KEYS`). Sie erscheinen nicht als `stackFindings.*`.

---

## 1. Navigation und Liste

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| nav.stacks | Stacks | Hauptmenüpunkt neben „Container“. Routen `/stacks`. |
| stacks.title | Stacks | Seitentitel. |
| stacks.docTitle | {title} · Dockpit | Dokumenttitel. Nutzt das Muster von `edit.page.docTitle`. |
| stacks.list.intro | Ein Stack fasst mehrere Container zusammen. Er wird aus einer Compose-Datei angelegt. | Unter dem Titel, nur bei Leerzustand oder als Kurzhinweis. |
| stacks.list.colName | Name | Spaltenkopf. |
| stacks.list.colState | Zustand | Spaltenkopf. |
| stacks.list.colServices | Dienste | Spaltenkopf. |
| stacks.list.services.one | {n} Dienst | Anzahl in der Liste. |
| stacks.list.services.other | {n} Dienste | Anzahl in der Liste. |
| stacks.list.emptyTitle | Noch keine Stacks. | Leerzustand. Erklärt, was fehlt. |
| stacks.list.emptyBody | Lege deinen ersten Stack an. Er bündelt Container aus einer Compose-Datei. | Leerzustand, zweiter Satz. |
| stacks.list.emptyAction | Stack anlegen | Button im Leerzustand. Verweist auf `/stacks/new`. |
| stacks.list.loading | Stacks werden geladen … | Ladezustand. Live-Region `role="status"`. |
| stacks.list.error | Die Stacks konnten nicht geladen werden. | Fehlerzustand. Dazu `common.retry`. |
| stacks.list.dockerUnavailable | Docker ist nicht erreichbar. Die Dienste werden gerade nicht angezeigt. | Banner über der Liste, wenn `dockerUnavailable`. |
| stacks.list.dockerUnavailableHint | Die übrigen Seiten funktionieren weiter. | Zweiter Satz im Banner. |
| stacks.list.notDeployed | Entwurf nicht bereitgestellt | Chip. Gilt, wenn `deployed` fehlt. |
| stacks.list.draftChanged | Der Entwurf unterscheidet sich vom bereitgestellten Stand. | Hinweis, wenn `draftDiffersFromDeployed`. |
| stacks.list.orphaned.one | {n} verwaister Dienst | Anzahl, wenn `orphanedServices` ≥ 1. |
| stacks.list.orphaned.other | {n} verwaiste Dienste | Anzahl, wenn `orphanedServices` ≥ 1. |
| stacks.list.orphanedHelp | Diese Container gehören nicht mehr zum Stack. Sie laufen weiter. | Tooltip oder Hilfetext zur Anzahl. Ein Satz. |
| stacks.list.lastOutcome | Zuletzt: {outcome} | Ergänzt den Zustand. `{outcome}` aus `stacks.outcome.*`. |
| stacks.state.ok | In Ordnung | Chip für `state: ok`. |
| stacks.state.broken | Fehlerhaft | Chip für `state: broken`. Mit Hinweis im Editor. |
| stacks.outcome.applied | bereitgestellt | Wert für `lastOutcome`. |
| stacks.outcome.rolled_back | zurückgesetzt | Wert für `lastOutcome`. |
| stacks.outcome.rollback_failed | Zurücksetzen fehlgeschlagen | Wert für `lastOutcome`. |
| stacks.outcome.interrupted | unterbrochen | Wert für `lastOutcome`. |
| stacks.sync.in_sync | Synchron | Chip je Dienst für `sync: in_sync`. |
| stacks.sync.drift | außerhalb von Dockpit geändert | Warnung je Dienst für `sync: drift`. Wortlaut laut Spec §17. |
| stacks.sync.unknown | Unbekannt | Chip für `sync: unknown`. |
| stacks.state.running | Läuft | Dienst-Chip, `state: running`. |
| stacks.state.exited | Beendet | Dienst-Chip, `state: exited`. |
| stacks.state.created | Angelegt | Dienst-Chip, `state: created`. |
| stacks.state.paused | Pausiert | Dienst-Chip, `state: paused`. Auch Wert für `{state}` in `errors.stack_service_state`. |
| stacks.state.restarting | Startet neu | Dienst-Chip, `state: restarting`. |
| stacks.state.removing | Wird entfernt | Dienst-Chip, `state: removing`. |
| stacks.state.dead | Defekt | Dienst-Chip, `state: dead`. |
| stacks.state.missing | Fehlt | Dienst-Chip, `state: missing`. Container existiert nicht mehr. |
| stacks.health.healthy | Gesund | Health-Chip, `health: healthy`. |
| stacks.health.unhealthy | Nicht gesund | Health-Chip, `health: unhealthy`. |
| stacks.health.starting | Startet | Health-Chip, `health: starting`. |
| stacks.health.none | Keine Prüfung | Health-Chip, `health: none`. |
| stacks.service.aria | {service}: {state}, {health} | aria-label je Dienst-Chip. Beispiel: „app: Läuft, Gesund“. |
| stacks.unmanaged.title | Nicht von Dockpit verwaltet | Abschnittstitel unter der Liste. |
| stacks.unmanaged.help | Diese Compose-Projekte hat Dockpit nicht angelegt. | Erklärt den Abschnitt. |
| stacks.unmanaged.importLater | Import folgt. | Hinweis zum Abschnitt. Ohne Phasenbezug. |
| stacks.unmanaged.item | {name} | Projektname als Text. Keine Aktion. |

---

### Listenrückmeldung

| Schlüssel | Text (de) |
|---|---|
| `stacks.list.discardedNotice` | Entwurf für {name} verworfen. |

## 2. Neu anlegen (`/stacks/new`)

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| stacks.new.title | Stack anlegen | Seitentitel und Button im Leerzustand. |
| stacks.new.name.label | Name | Feldlabel. |
| stacks.new.name.help | Erlaubt sind Kleinbuchstaben, Ziffern, Bindestrich und Unterstrich. | Hilfetext unter dem Feld, Satz 1. |
| stacks.new.name.helpLength | Höchstens 32 Zeichen. Der Name beginnt mit Buchstabe oder Ziffer. | Hilfetext, Satz 2. |
| stacks.new.name.helpExample | Zum Beispiel media oder nextcloud. | Hilfetext, Satz 3. Optional. |
| stacks.validation.name.format | Erlaubt sind Kleinbuchstaben, Ziffern, Bindestrich und Unterstrich. Höchstens 32 Zeichen. | Client-Prüfung, entspricht `^[a-z0-9][a-z0-9_-]{0,31}$`. |
| stacks.validation.name.backup | „-dockpit-bak-“ ist für Sicherungen reserviert. | Client-Prüfung. Gilt überall im Namen. |
| stacks.new.submit | Stack anlegen | Button. Erzeugt den Entwurf mit dem ersten YAML. |
| stacks.new.submitBusy | Wird angelegt … | Button im Ladezustand. |
| stacks.new.scaffoldComment | # Dienste hier eintragen. | Kommentar im Startentwurf. Teil des YAML, kein UI-Text. |
| stacks.new.created | Stack {name} angelegt. | Erfolgsmeldung, Live-Region. |
| stacks.new.cancel | Abbrechen | Verwendet `common.cancel`. Hier nur zur Vollständigkeit. |

---

## 3. Editor (`/stacks/:name`)

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| stacks.editor.title | Stack {name} | Seitentitel. |
| stacks.editor.loading | Entwurf wird geladen … | Ladezustand. Der Inhalt liegt nur im Speicher der Komponente. |
| stacks.editor.notFound | Diesen Stack gibt es nicht. | Fehlerzustand bei `stack_not_found`. Dazu Link zur Liste. |
| stacks.editor.back | Zur Stack-Liste | Link im Fehlerzustand. |
| stacks.editor.broken | Die Ablage dieses Stacks ist beschädigt. Du kannst ihn nicht bereitstellen. | Banner bei `state: broken`. |
| stacks.editor.label | Compose-Datei | Label des Textfelds. |
| stacks.editor.ariaEditor | Compose-Datei bearbeiten | aria-label des Textfelds. |
| stacks.editor.position | {line}:{column} | Sichtbare Zeilen- und Spaltenanzeige. |
| stacks.editor.positionAria | Zeile {line}, Spalte {column} | aria-label der Anzeige, Live-Region bei Änderung. |
| stacks.editor.unsaved | Ungespeichert | Marker neben dem Titel bei geänderter Datei. |
| stacks.editor.tabHint | Tab fügt zwei Leerzeichen ein. Drücke Esc, dann Tab, um das Feld zu verlassen. | Hinweis unter dem Textfeld. Sichtbar und für Screenreader. |
| stacks.editor.secretsHint | Dieser Entwurf kann Geheimnisse enthalten. Sie werden nicht im Browser gespeichert. | Hinweis unter dem Textfeld. Laut Spec E5. |
| stacks.editor.save | Speichern | Button. |
| stacks.editor.saveAria | Entwurf speichern | aria-label des Buttons. |
| stacks.editor.check | Prüfen | Button. Prüft ohne zu speichern. |
| stacks.editor.checkAria | Entwurf prüfen, ohne zu speichern | aria-label des Buttons. |
| stacks.editor.checking | Wird geprüft … | Button im Ladezustand. |
| stacks.editor.preview | Vorschau und bereitstellen | Button. Öffnet den Vorschau-Dialog. |
| stacks.editor.previewDisabled | Speichere zuerst deine Änderungen. | Tooltip, wenn der Button inaktiv ist. Ein Satz. |
| stacks.editor.discard | Entwurf verwerfen | Button. Nur bei nie bereitgestelltem Stack. |
| stacks.editor.discardAria | Entwurf von {name} verwerfen | aria-label des Buttons. |
| stacks.editor.saved | Entwurf gespeichert. | Erfolgsmeldung, Live-Region. |
| stacks.editor.savedWithFindings.one | Entwurf gespeichert. {n} Befund zeigt die Prüfung. | Erfolg mit Befunden. Befunde blockieren nicht. |
| stacks.editor.savedWithFindings.other | Entwurf gespeichert. {n} Befunde zeigen die Prüfung. | Erfolg mit Befunden. |
| stacks.editor.validOk | Der Entwurf ist gültig. | Erfolgsmeldung nach „Prüfen“ ohne Befunde. |
| stacks.editor.findingsNoBlock | Befunde verhindern das Speichern nicht. Vor dem Bereitstellen musst du sie beheben. | Hinweis über der Befundliste. |
| stacks.editor.findings.title | Befunde | Überschrift der Liste. |
| stacks.editor.findings.one | {n} Befund | Zähler über der Liste. |
| stacks.editor.findings.other | {n} Befunde | Zähler über der Liste. |
| stacks.editor.finding.goto | Zeile {line}, Spalte {column}: {message} | aria-label eines Befunds. Klick setzt die Auswahl auf die Zeile. |
| stackFindings.position | Zeile {line}:{column} | Sichtbare Position im Befund. |
| stackFindings.path | Pfad: {path} | Pfad unter der Befundmeldung. |
| stacks.editor.yamlInvalidHint | Korrigiere die markierte Stelle und speichere erneut. | Hinweis nach `yaml_invalid`. Ergänzt `errors.yaml_invalid`. |
| stacks.leave.title | Änderungen verwerfen? | Rückfrage bei ungespeicherter Datei. Titel. |
| stacks.leave.body | Dein Entwurf ist noch nicht gespeichert. Verlässt du die Seite, gehen die Änderungen verloren. | Rückfrage, Text. |
| stacks.leave.stay | Weiter bearbeiten | Button, bleibt im Editor. |
| stacks.leave.discard | Verwerfen | Button, verlässt die Seite. Verwendet denselben Begriff wie `edit.leave.discard`. |
| stacks.conflict.title | Der Entwurf hat sich geändert | Dialogtitel bei `stack_revision_conflict`. |
| stacks.conflict.body | Jemand anderes hat den Entwurf inzwischen geändert. Lade ihn neu, bevor du speicherst. | Dialogtext. Ergänzt `errors.stack_revision_conflict`. |
| stacks.conflict.reload | Neu laden | Button. Lädt den gespeicherten Stand. |
| stacks.conflict.copy | Meine Fassung kopieren | Button. Kopiert den eigenen Text in die Zwischenablage. |
| stacks.conflict.copied | Deine Fassung ist in der Zwischenablage. | Live-Region nach Kopieren. |
| stacks.images.title | Images fehlen | Abschnitt, wenn `image_missing` oder `missingImages` nicht leer. |
| stacks.images.body | Diese Images sind auf dem Server nicht vorhanden. Lade sie nacheinander. | Text im Abschnitt. |
| stacks.images.load | Image {ref} laden | Button je Image. Öffnet `app-image-pull`. |
| stacks.images.loadAria | Image {ref} laden, danach Vorschau erneut prüfen | aria-label des Buttons. |
| stacks.images.next | Dockpit prüft die Vorschau erneut, sobald alle Images geladen sind. | Hinweis, solange Images fehlen. |
| stacks.images.done | Alle Images sind geladen. Die Vorschau wird neu erstellt. | Erfolgsmeldung, Live-Region. |
| stacks.images.service | Dienst {service} | Zeile je fehlendem Image. |

---

### Ergänzende Schlüssel für Validierung, Anlage und Editor

| Schlüssel | Text (de) |
|---|---|
| `stacks.validation.name.reserved` | „new“ ist reserviert. Wähle einen anderen Namen. |
| `stacks.new.nameFirst` | Gib zuerst einen gültigen Namen ein. |
| `stacks.editor.size` | {size} von 256 KiB |
| `stacks.editor.saveHint` | Strg+S oder ⌘S speichert. |
| `stacks.editor.tabEscapes` | Tab verlässt das Feld. |
| `stacks.editor.noChanges` | Keine ungespeicherten Änderungen. |
| `stacks.editor.serviceNotFound` | Den Dienst {service} gibt es in der Datei nicht. |
| `stacks.editor.requestElevation` | Verwaltungszugriff anfordern |
| `stacks.editor.findings.showAll` | {n} weitere anzeigen |
| `stacks.editor.findings.stale` | Seit der Prüfung hat sich die Datei geändert. Zeilen können verschoben sein. |
| `stacks.editor.finding.related` | auch Zeile {line} |
| `stacks.editor.finding.note` | Hinweis |
| `stacks.editor.savedMeta` | Entwurf gespeichert am {time} von {name} |
| `stacks.editor.deployedMeta` | Bereitgestellt am {time} von {name} |
| `stacks.editor.revision` | Revision {revision} |
| `stacks.editor.missingImagesInfo` | Diese Images fehlen auf dem Server. Lade sie vor dem Bereitstellen. |

### Bereitstellungsoptionen, fehlende Images und Verlassen

| Schlüssel | Text (de) |
|---|---|
| `stacks.images.state.waiting` | Wartet |
| `stacks.editor.noChangesDeploy` | Alles ist bereits so bereitgestellt. |
| `stacks.editor.optionsTitle` | Optionen für das Bereitstellen |
| `stacks.editor.waitHelp` | Je Dienst wartet Dockpit so lange, bis er als gestartet gilt. Erlaubt sind 10 bis 120 Sekunden. |
| `stacks.editor.waitInvalid` | Gib eine Wartezeit zwischen 10 und 120 Sekunden ein. |
| `stacks.budget.toWait` | Zur Wartezeit |
| `stacks.leave.runningBody` | Stack {name} wird gerade bereitgestellt. Der Vorgang läuft auf dem Server weiter. Das Ergebnis siehst du dann in der Liste. |
| `stacks.budget.title` | Zeitbudget überschritten |
| `stacks.budget.duration` | Geschätzte Dauer {estimated} min, erlaubt {allowed} min. |
| `stacks.leave.pendingBody` | Die Anfrage läuft noch. Wenn du die Seite verlässt, siehst du die Antwort hier nicht mehr. |
| `stacks.images.loadAll` | Alle laden |
| `stacks.images.confirmAll` | Diese Images jetzt laden? Dockpit ändert dabei keinen Container. |
| `stacks.images.state.running` | Wird geladen … |
| `stacks.images.state.pulled` | Geladen |
| `stacks.images.state.present` | Schon vorhanden |
| `stacks.images.state.failed` | Fehlgeschlagen |
| `stacks.images.state.cancelled` | Abgebrochen |
| `stacks.images.state.rateLimited` | Wartet auf Freigabe ({seconds} s) |
| `stacks.images.stillMissing` | Die Images fehlen weiterhin. Prüfe sie auf dem Server. |
| `stacks.leave.pullBody` | Docker lädt die Images auf dem Server weiter. Dockpit startet die übrigen Downloads erst, wenn du sie erneut anforderst. |

## 4. Vorschau-Dialog (`role="alertdialog"`)

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| stacks.preview.title | Stack {name} bereitstellen? | Dialogtitel. |
| stacks.preview.order | Reihenfolge: {order} | Zeile unter dem Titel. `{order}` mit „ → “ verbunden. |
| stacks.preview.summary | Dockpit prüft jeden Dienst und ersetzt oder startet ihn. | Einleitung. |
| stacks.action.create | Neu | Aktion „create“. Dienst wird neu angelegt. |
| stacks.action.replace | Ersetzen | Aktion „replace“. Container wird ersetzt. |
| stacks.action.start | Starten | Aktion „start“. Gestoppter Container wird gestartet. |
| stacks.action.unchanged | Unverändert | Aktion „unchanged“. Kein Eingriff. |
| stacks.preview.action.create | Der Dienst wird neu angelegt. | Erklärung unter der Aktion. |
| stacks.preview.action.replace | Der Container wird ersetzt. Die Konfiguration ändert sich. | Erklärung unter der Aktion. |
| stacks.preview.action.start | Der Container war gestoppt und wird gestartet. | Erklärung unter der Aktion. |
| stacks.preview.action.unchanged | Dieser Dienst bleibt, wie er ist. | Erklärung unter der Aktion. |
| stacks.preview.changes | Änderungen | Überschrift je Dienst. |
| stacks.preview.changesNone | Keine Änderungen. | Wenn keine Einträge. |
| stacks.preview.sensitive | Wert verborgen | Platzhalter für sensible Werte. |
| stacks.preview.reveal | Anzeigen | Toggle für maskierten Wert. |
| stacks.preview.revealAria | Wert von {field} anzeigen | aria-label des Toggles. |
| stacks.preview.hide | Verbergen | Toggle, Zustand „Wert sichtbar“. |
| stacks.preview.downtime | {service} ist für den Austausch kurz nicht erreichbar. | Unterbrechung je Dienst mit `replace`. |
| stacks.preview.downtimeNone | Keine Unterbrechung. | Unterbrechung je Dienst ohne Austausch. |
| stacks.preview.lost | Geht verloren | Überschrift. Beschreibbare Schicht. |
| stacks.preview.lostHelp | Dateien außerhalb von Volumes gehen beim Ersetzen verloren. | Erklärung unter „Geht verloren“. |
| stacks.preview.lostSize | Dateien außerhalb von Volumes: {size} | Größe, wenn bekannt. |
| stacks.preview.lostUnknown | Dateien außerhalb von Volumes: Größe unbekannt | Größe nicht bekannt. |
| stacks.preview.kept | Bleibt erhalten | Überschrift. Volumes und Ordner. |
| stacks.preview.keptHelp | Volumes und Ordner auf dem Server bleiben unverändert. | Erklärung unter „Bleibt erhalten“. |
| stacks.preview.networksNew.one | {n} neues Netzwerk | Zähler. |
| stacks.preview.networksNew.other | {n} neue Netzwerke | Zähler. |
| stacks.preview.volumesNew.one | {n} neues Volume | Zähler. |
| stacks.preview.volumesNew.other | {n} neue Volumes | Zähler. |
| stacks.preview.networksHeading | Neue Netzwerke | Abschnittstitel. |
| stacks.preview.volumesHeading | Neue Volumes | Abschnittstitel. |
| stacks.preview.subnet | Subnetz {subnet} | Subnetz eines neuen Netzwerks. |
| stacks.preview.aliases | Aliase | Überschrift je Netzwerk. |
| stacks.preview.aliasesNone | Keine Aliase. | Wenn keine Aliase je Netzwerk. |
| stacks.preview.orphanedHeading | Verwaiste Dienste | Abschnittstitel. |
| stacks.preview.orphanedHelp | Diese Container gehören nicht mehr zum Stack. Sie laufen weiter und bleiben unverändert. | Erklärung. Ohne Phasenbezug. |
| stacks.preview.orphanedManual | Dockpit entfernt sie nicht. Entferne sie bei Bedarf selbst. | Zweiter Satz. |
| stacks.preview.warningsHeading | Hinweise | Abschnittstitel der Warnungen. |
| stacks.warning.orphaned_services | Es gibt verwaiste Dienste. Sie bleiben unverändert. | Warnung auf Stack-Ebene. |
| stacks.warning.diff_unavailable | Dockpit kann die Änderungen für diesen Dienst nicht vergleichen. | Warnung je Dienst. |
| stacks.warning.rollback_data_compat | Der neue Dienst kann Daten in Volumes verändern. Beim Zurücksetzen sind sie dann eventuell migriert. | Warnung je Dienst bei `replace` mit benannten Volumes oder Binds. Immer sichtbar, nicht eingeklappt (E8). |
| stacks.warning.healthcheck_start_period_exceeds_wait | Die Startphase ist länger als die Wartezeit. Der Dienst gilt sonst als fehlgeschlagen. | Warnung je Dienst (SA-10.2). |
| stacks.preview.callsTitle | Docker-Aufrufe | Aufklappbarer Bereich. |
| stacks.preview.calls.one | {n} Aufruf | Zähler im Aufklapper. |
| stacks.preview.calls.other | {n} Aufrufe | Zähler im Aufklapper. |
| stacks.preview.keepBackup | Alte Container als gestoppte Sicherung behalten | Kontrollkästchen. Standard aus. |
| stacks.preview.keepBackupHelp | Dockpit entfernt die Sicherung danach nicht automatisch. | Hilfetext unter dem Kontrollkästchen. |
| stacks.preview.expiresIn | Die Bestätigung gilt noch {time}. | Countdown. `{time}` wird formatiert. |
| stacks.preview.expiresSoon | Die Bestätigung läuft gleich ab. | Countdown unter 20 Sekunden. |
| stacks.preview.expired | Die Vorschau ist abgelaufen. Erstelle eine neue Vorschau. | Nach Ablauf der Nonce. Ergänzt `errors.denied`. |
| stacks.preview.budget | Geschätzte Dauer: {estimated} s. Zeitbudget: {budget} s. | Zeile mit Dauer und Budget. |
| stacks.preview.budgetOver | Das Bereitstellen dauert voraussichtlich zu lange. Verringere die Dienste oder die Wartezeit. | Hinweis bei `stack_budget_exceeded`. |
| stacks.preview.typeName | Zum Bestätigen „{name}“ eingeben | Label des Namensfelds. Byte-genauer Vergleich. Gleicher Text wie `confirm.typeName`. |
| stacks.preview.submit | Bereitstellen | Button. |
| stacks.preview.submitBusy | Wird bereitgestellt … | Button im Ladezustand. |
| stacks.preview.cancel | Abbrechen | Verwendet `common.cancel`. Hier nur zur Vollständigkeit. |
| stacks.preview.reload | Vorschau neu laden | Button bei abgelaufener Vorschau oder `stack_revision_conflict`. |

---

### Ergänzende Vorschau-Schlüssel

| Schlüssel | Text (de) |
|---|---|
| `stacks.preview.important` | Wichtig |
| `stacks.preview.actionCount` | {action}: {n} |
| `stacks.preview.refreshed` | Vorschau aktualisiert. |
| `stacks.preview.reloaded` | Die Vorschau wurde neu geladen. Gib den Namen erneut ein. |
| `stacks.preview.downtimeLabel` | Unterbrechung |
| `stacks.preview.durationUnderMinute` | Höchstdauer unter 1 min. |
| `stacks.preview.durationMinutes` | Höchstdauer ca. {minutes} min. |
| `stacks.preview.orderHeading` | Reihenfolge |
| `stacks.preview.adjustments` | Anpassungen |
| `stacks.preview.showAllEntries` | Alle {n} anzeigen |
| `stacks.preview.networkProject` | Projekt |
| `stacks.preview.subnetAuto` | Subnetz automatisch |
| `stacks.preview.volumesKept` | Dockpit behält diese Volumes auch beim Zurücksetzen. |
| `stacks.preview.reloadAfter` | Vorschau neu laden ({seconds} s) |

## 5. Fortschritt (Job-Status)

Das Feld `message` des Jobs zeigt die Oberfläche nicht an. Sie übersetzt aus `outcome`, `code` und `step` mit den Keys dieser Abschnitte (Teamlead, bestätigt).

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| stacks.job.title | Stack wird bereitgestellt | Titel des Fortschrittsbereichs. |
| stacks.job.running | {name} wird bereitgestellt … | Live-Region zu Beginn. |
| stacks.job.current | Aktueller Dienst: {service} | Zeile während `services`. |
| stacks.job.phase.prepared | Wird vorbereitet … | Job-Phase `prepared`. |
| stacks.job.phase.networks | Netzwerke werden angelegt … | Job-Phase `networks`. |
| stacks.job.phase.volumes | Volumes werden angelegt … | Job-Phase `volumes`. |
| stacks.job.phase.services | Dienste werden bereitgestellt … | Job-Phase `services`. |
| stacks.job.phase.committing | Wird abgeschlossen … | Job-Phase `committing`. |
| stacks.job.phase.committed | Abgeschlossen. | Job-Phase `committed`. |
| stacks.job.phase.rolling_back | Wird zurückgesetzt … | Job-Phase `rolling_back`. |
| stacks.job.servicePhase.prepared | Wird vorbereitet | Dienst-Phase `prepared`. |
| stacks.job.servicePhase.old_restart_disabled | Neustart-Richtlinie ausgesetzt | Dienst-Phase `old_restart_disabled`. |
| stacks.job.servicePhase.old_stopped | Alter Container gestoppt | Dienst-Phase `old_stopped`. |
| stacks.job.servicePhase.old_renamed | Alter Container umbenannt | Dienst-Phase `old_renamed`. |
| stacks.job.servicePhase.new_created | Neuer Container angelegt | Dienst-Phase `new_created`. |
| stacks.job.servicePhase.new_started | Neu gestartet | Dienst-Phase `new_started`. |
| stacks.job.servicePhase.verified | Geprüft | Dienst-Phase `verified`. |
| stacks.job.servicePhase.rolling_back | Wird zurückgesetzt | Dienst-Phase `rolling_back`. |
| stacks.job.servicePhase.rolled_back | Zurückgesetzt | Dienst-Phase `rolled_back`. |
| stacks.job.servicePhase.unknown | In Arbeit | Fallback für Dienst-Phasen ohne eigenen Text. |
| stacks.job.applied | Stack bereitgestellt. | Erfolg, `outcome: applied`. Live-Region. |
| stacks.job.rolledBack | Der Stack wurde nicht bereitgestellt. Alle Dienste sind zurückgesetzt. | `outcome: rolled_back`. Wortlaut laut Spec §11.6. |
| stacks.job.rolledBackAt | Fehler bei {service} im Schritt {step}. | Zeile unter `rolled_back`. Dienst und Schritt. |
| stacks.job.rolledBackData | Neue Dienste haben vielleicht schon Daten in Volumes migriert. Prüfe die betroffenen Dienste. | Zusatz, nur wenn ein Dienst mit `rollback_data_compat` gestartet war. |
| stacks.job.rollbackFailed | Zurücksetzen fehlgeschlagen. Prüfe die Dienste auf dem Server. | `outcome: rollback_failed`. |
| stacks.job.rollbackFailedNext | Dockpit wiederholt das Zurücksetzen beim nächsten Start. | Zweiter Satz bei `rollback_failed`. |
| stacks.job.interrupted | Der Vorgang wurde unterbrochen. Dockpit stellt den Stand beim nächsten Start wieder her. | `outcome: interrupted`. |
| stacks.job.failed | Bereitstellen fehlgeschlagen. | Titel bei Fehler ohne Ergebnis-Text. Ergänzt durch `stacks.job.code.*`. |
| stacks.job.lastStateLine | Letzter Zustand: {state}. | Zeile bei Laufzeitfehler. `{state}` aus `stacks.job.lastState.*`. |
| stacks.job.lastState.created | angelegt, nicht gestartet | Wert für `lastState: created`. Text wie `create.lastState.created`. |
| stacks.job.lastState.exited | beendet | Wert für `lastState: exited`. Text wie `create.lastState.exited`. |
| stacks.job.lastState.restarting | startet ständig neu | Wert für `lastState: restarting`. Text wie `create.lastState.restarting`. |
| stacks.job.lastState.unhealthy | Gesundheitsprüfung fehlgeschlagen | Wert für `lastState: unhealthy`. Text wie `create.lastState.unhealthy`. |
| stacks.job.lastState.unknown | unbekannt | Fallback für `lastState`. |
| stacks.job.exitCode | Exit-Code {code} | Zusatz zum letzten Zustand. |
| stacks.job.step.network_create | Netzwerk anlegen | Schritt. Fehlerzeile `{step}`. |
| stacks.job.step.volume_create | Volume anlegen | Schritt. |
| stacks.job.step.service | Dienst bereitstellen | Schritt. |
| stacks.job.step.commit_backups | Sicherungen festschreiben | Schritt. |
| stacks.job.step.commit_deployed | Bereitgestellten Stand speichern | Schritt. |
| stacks.job.step.commit_metadata | Stack-Daten speichern | Schritt. |
| stacks.job.step.commit | Abschluss | Schritt. |
| stacks.job.step.rollback | Zurücksetzen | Schritt. |
| stacks.job.step.disable_restart | Neustart-Richtlinie aussetzen | Schritt. |
| stacks.job.step.stop_old | Alten Container stoppen | Schritt. |
| stacks.job.step.rename_old | Alten Container umbenennen | Schritt. |
| stacks.job.step.create_new | Neuen Container anlegen | Schritt. |
| stacks.job.step.start_new | Neuen Container starten | Schritt. |
| stacks.job.step.start_existing | Container starten | Schritt. |
| stacks.job.step.verify_new | Neuen Container prüfen | Schritt. |
| stacks.job.step.network_check | Netzwerk prüfen | Schritt. |
| stacks.job.step.network_verify | Netzwerk nachprüfen | Schritt. |
| stacks.job.step.check_binds | Ordner prüfen | Schritt. |
| stacks.job.step.networks | Netzwerke | Phasenname bei Journal-Fehler. |
| stacks.job.step.volumes | Volumes | Phasenname bei Journal-Fehler. |
| stacks.job.step.services | Dienste | Phasenname bei Journal-Fehler. |
| stacks.job.step.unknown | Unbekannter Schritt | Fallback. |
| stacks.job.note.backup_not_removed | Die Sicherung wurde nicht entfernt. | Hinweis (`notes`). |
| stacks.job.note.backup_not_listed | Die Sicherung ist nicht mehr auffindbar. | Hinweis (`notes`). |
| stacks.job.note.network_kept | Ein Netzwerk bleibt erhalten, weil noch etwas angeschlossen ist. | Hinweis (`notes`). |
| stacks.job.note.volumes_created_kept | Angelegte Volumes bleiben erhalten. | Hinweis (`notes`). |
| stacks.job.note.image_changed | Das Image hat sich inzwischen geändert. | Hinweis (`notes`). |
| stacks.job.code.stack_storage_invalid | Die Ablage des Stacks ist beschädigt. | Job-`code`. |
| stacks.job.code.timeout | Der Vorgang hat zu lange gedauert. | Job-`code`. Ergebnis ist `rolled_back`. |
| stacks.job.code.network_subnet_overlap | Ein Subnetz überschneidet sich mit einem anderen Netzwerk. | Job-`code`. |
| stacks.job.code.network_subnet_host_overlap | Ein Subnetz überschneidet sich mit einer Adresse oder Route des Servers. | Job-`code`. |
| stacks.job.code.network_subnet_not_private | Das Netzwerk nutzt kein privates Subnetz. | Job-`code`. |
| stacks.job.code.network_ipv6_requires_subnet | IPv6 braucht ein festes Subnetz. | Job-`code`. |
| stacks.job.code.network_config_changed | Ein vorhandenes Netzwerk hat sich geändert. | Job-`code`. |
| stacks.job.code.invalid_value | Ein Wert ist ungültig. | Job-`code`. |
| stacks.job.elevationExpired | Der Verwaltungszugriff ist abgelaufen. Das Bereitstellen läuft auf dem Server weiter. | Bei `403 elevation_required` beim Polling. Ergänzt `elevate.expired`. |
| stacks.job.pollingStopped | Die Anzeige aktualisiert sich nicht mehr. Fordere den Zugriff erneut an, um den Stand zu sehen. | Zweiter Satz. Polling ist beendet (D4-3). |
| stacks.job.missing | Zu diesem Vorgang gibt es keinen Status mehr. Prüfe die Dienste in der Liste. | Bei `404 not_found` auf den Job. |
| stacks.job.close | Schließen | Button nach Ende des Vorgangs. Verwendet `common.close` (Kontext). |

---

### Ergänzende Fortschritts-Schlüssel

| Schlüssel | Text (de) |
|---|---|
| `stacks.job.applyUncertain` | Ob das Bereitstellen gestartet ist, ist unklar. Prüfe den Stack in der Liste. |
| `stacks.job.toEditor` | Zum Editor |
| `stacks.job.noExtend` | Diese Anzeige verlängert den Verwaltungszugriff nicht. |
| `stacks.job.statusUnavailable` | Der Status ist gerade nicht abrufbar. Das Bereitstellen läuft auf dem Server weiter. |
| `stacks.job.statusAt` | Stand {time} |

## 6. Verwerfen-Dialog (nur nie bereitgestellte Stacks, U2)

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| stacks.discard.title | Entwurf verwerfen? | Dialogtitel. `role="alertdialog"`. |
| stacks.discard.body | Der Entwurf von {name} wird gelöscht. Das lässt sich nicht rückgängig machen. | Dialogtext. |
| stacks.discard.note | Der Stack wurde nie bereitgestellt. Es läuft nichts, das entfernt werden müsste. | Erklärung. |
| stacks.discard.typeName | Zum Bestätigen „{name}“ eingeben | Verwendet `confirm.typeName`. Hier als eigener Key für Stabilität. |
| stacks.discard.submit | Entwurf verwerfen | Button. |
| stacks.discard.submitBusy | Wird verworfen … | Button im Ladezustand. |
| stacks.discard.deployedHint | Ein bereitgestellter Stack lässt sich hier nicht verwerfen. | Hinweis, wenn `deployed` gesetzt ist. Kein Button. |
| stacks.discard.done | Entwurf verworfen. | Erfolg. Danach zurück zur Liste. |
| stacks.discard.expired | Die Bestätigung ist abgelaufen. Lade die Vorschau neu. | Nach Ablauf der Nonce. |
| stacks.discard.cancel | Abbrechen | Verwendet `common.cancel`. |

---

### Ergänzende Verwerfen-Schlüssel

| Schlüssel | Text (de) |
|---|---|
| `stacks.discard.submitFinal` | Endgültig verwerfen |
| `stacks.discard.retryAfter` | Erneut versuchen ({seconds} s) |
| `stacks.discard.hint` | Du kannst den Entwurf verwerfen, solange der Stack noch nie bereitgestellt wurde. |
| `stacks.discard.dirty` | Ungespeicherte Änderungen gehen ebenfalls verloren. |
| `stacks.discard.revisionChanged` | Der Entwurf wurde seit dem Laden geändert. Verworfen wird der gespeicherte Stand. |

## 7. Integration mit bestehenden Seiten

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| stacks.integration.unmanaged | nicht von Dockpit verwaltet | Neben dem Projektnamen in der Container-Liste, wenn der Projekt kein Dockpit-Stack ist. |
| stacks.integration.stackLink | Stack {name} | Link-Text in der Container-Liste zu `/stacks/<name>`. |
| stacks.integration.stackLinkAria | Stack {name} im Editor öffnen | aria-label des Links. |
| stacks.integration.composeNotice | Dieser Container gehört zum Stack {name}. Bearbeite ihn im Stack-Editor. | Hinweis auf der Bearbeiten-Seite (`compose_managed`), statt des schreibgeschützten Formulars. |
| stacks.integration.openEditor | Im Stack-Editor öffnen | Button. Link auf `/stacks/<name>?service=<dienst>`. |
| stacks.integration.openEditorAria | {service} im Stack-Editor öffnen | aria-label des Buttons. |
| stacks.integration.composeNoticeNoName | Dieser Container gehört zu einem Compose-Projekt. Ändere ihn mit Docker Compose. | Variante ohne gültigen Projektnamen (RM-4). Nur Hinweis, kein Button. |
| stacks.integration.removeHint | Dieser Container gehört zu einem Stack. Ändere den Stack im Stack-Editor. | Hinweis im Entfernen-Dialog, wenn der Container zu einem Stack gehört. |
| stacks.integration.removeNotYet | Ganze Stacks lassen sich noch nicht entfernen. | Zweiter Satz im Hinweis. |
| stacks.integration.editorOpened | Stack-Editor geöffnet, bei {service}. | Live-Region nach Sprung. Optional. |

---

### Zusätzliche Container-Hinweise

| Schlüssel | Text (de) |
|---|---|
| `stacks.integration.composeNoticeService` | Dieser Container gehört zum Stack {name} (Dienst {service}). Bearbeite ihn im Stack-Editor. |
| `stacks.integration.composeNoticeForeign` | Dieser Container gehört zum Compose-Projekt {project}. Dockpit verwaltet es nicht. Ändere ihn mit Docker Compose. Import folgt. |
| `stacks.integration.composeNoticeUnknown` | Dieser Container gehört zum Compose-Projekt {project}. Ändere ihn mit Docker Compose oder im Stack-Editor. |

## 8. Befunde (`stackFindings.<code>`, Katalog Spec §14)

Alle Codes aus Spec §14, Abschnitt „Neue Befundcodes“ (Z. 731, 53 Codes). Die Texte nennen den Fehler und, wenn sinnvoll, die Lösung. Keine Server-Pfade, keine Werte.

**Regel für bestehende Codes aus `violation.go`:** Sie stehen in §14 unter „Dazu kommen alle bestehenden Codes aus `violation.go`“. Sie bekommen keinen `stackFindings.*`-Key. Hat `de.json` den Code schon unter `edit.*` (Tabelle `CODE_KEYS` in `container-edit-form-copy.md`), verweist die Oberfläche darauf. Fehlt der Key, mappt Kilian ihn nach derselben Tabelle. Ein Duplikat unter `stackFindings.*` gibt es nicht.

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| stackFindings.yaml_too_large | Die Datei ist zu groß. Höchstens 256 KiB sind erlaubt. | Befund. |
| stackFindings.yaml_encoding | Die Datei enthält unzulässige oder unsichtbare Zeichen. | Befund. Gilt auch für ST-25-Zeichen mit Position. |
| stackFindings.yaml_empty | Die Datei ist leer. | Befund. |
| stackFindings.yaml_too_deep | Die Verschachtelung ist zu tief. | Befund. |
| stackFindings.yaml_syntax | Die YAML-Syntax ist fehlerhaft. | Befund. |
| stackFindings.yaml_multi_document | Die Datei darf nur ein Dokument enthalten. | Befund. |
| stackFindings.yaml_too_many_nodes | Die Datei hat zu viele Elemente. | Befund. |
| stackFindings.yaml_anchor | Anker sind nicht erlaubt. Schreibe die Werte direkt hin. | Befund. |
| stackFindings.yaml_alias | Verweise sind nicht erlaubt. Schreibe die Werte direkt hin. | Befund. |
| stackFindings.yaml_merge_key | Der Merge-Schlüssel „<<“ ist nicht erlaubt. Schreibe die Werte direkt hin. | Befund. |
| stackFindings.yaml_tag | YAML-Tags sind nicht erlaubt. | Befund. |
| stackFindings.yaml_complex_key | Komplexe Schlüssel sind nicht erlaubt. | Befund. |
| stackFindings.yaml_duplicate_key | Dieser Schlüssel steht an dieser Stelle schon. | Befund. |
| stackFindings.findings_truncated | Es gibt mehr Befunde. Behebe die ersten und prüfe erneut. | Befund bei Abschneiden. |
| stackFindings.type_invalid | Der Wert hat den falschen Typ. | Befund. |
| stackFindings.key_unsupported | Dieser Schlüssel wird nicht unterstützt. Entferne ihn. | Befund. |
| stackFindings.required_missing | Dieses Feld fehlt. Ergänze es. | Befund. |
| stackFindings.service_limit | Höchstens 16 Dienste je Stack. | Befund. |
| stackFindings.service_name_invalid | Der Dienstname ist ungültig. Erlaubt sind Kleinbuchstaben, Ziffern, Bindestrich und Unterstrich. | Befund. |
| stackFindings.project_name_mismatch | Der Name in der Datei stimmt nicht mit dem Stack-Namen überein. | Befund. |
| stackFindings.version_obsolete | Die Angabe „version“ ist veraltet. Dockpit ignoriert sie. | Hinweis, kein Fehler. |
| stackFindings.container_name_duplicate | Dieser Containername ist im Stack schon vergeben. | Befund. |
| stackFindings.command_string_unsupported | Dieser Befehl lässt sich nicht eindeutig trennen. Schreibe ihn als Liste, ein Wort je Eintrag. | Befund. |
| stackFindings.env_passthrough_unsupported | Variablen ohne Wert kann Dockpit nicht übernehmen. Gib einen Wert an. | Befund. |
| stackFindings.env_file_outside_project | Diese env_file liegt außerhalb des Projektordners und jeder freigegebenen Secrets-Wurzel. Lege die Datei in den Projektordner oder bitte den Admin, den Ordner freizugeben. | Befund beim Import (Spec §7.5.1, Nachtrag 2026-12-04). Text aus `de.json` übernommen. Hinweis: „Admin“ und die Länge des ersten Satzes (13 Wörter) liegen im Rahmen; Jelena prüft die Duzform „bitte den Admin“. |
| stackFindings.env_duplicate | Diese Variable steht im Dienst schon. | Befund. |
| stackFindings.label_duplicate | Dieser Label-Schlüssel steht im Dienst schon. | Befund. |
| stackFindings.extra_host_duplicate | Dieser Host-Eintrag steht schon in der Liste. | Befund. |
| stackFindings.invalid_value | Der Wert ist ungültig. | Befund. |
| stackFindings.interpolation_unsupported | Platzhalter wie ${NAME} sind nicht erlaubt. Schreibe den Wert direkt hin. | Befund. |
| stackFindings.network_mode_unsupported | Dieser Netzwerkmodus wird nicht unterstützt. | Befund. |
| stackFindings.bind_relative | Relative Pfade sind nicht erlaubt. Gib einen absoluten Pfad an. | Befund. |
| stackFindings.anonymous_volume_unsupported | Anonyme Volumes sind nicht erlaubt. Gib einen Pfad oder einen Volume-Namen an. | Befund. |
| stackFindings.volume_unknown | Dieses Volume ist im Abschnitt „volumes“ nicht deklariert. | Befund. |
| stackFindings.value_conflict | Diese Angaben widersprechen sich. Entferne eine davon. | Befund. |
| stackFindings.privileged_forbidden | Privilegierte Container sind nicht erlaubt. | Befund. |
| stackFindings.pull_policy_unsupported | Diese Richtlinie zum Laden wird nicht unterstützt. Lade das Image vorab. | Befund. |
| stackFindings.depends_on_unknown | Der Dienst in „depends_on“ existiert nicht. | Befund. |
| stackFindings.depends_on_cycle | Die Abhängigkeiten bilden einen Kreis. | Befund. |
| stackFindings.depends_on_condition_unsupported | Diese Startbedingung wird nicht unterstützt. | Befund. |
| stackFindings.depends_on_requires_healthcheck | Der Dienst braucht eine Gesundheitsprüfung, damit diese Bedingung greift. | Befund. |
| stackFindings.network_unknown | Dieses Netzwerk ist im Abschnitt „networks“ nicht deklariert. | Befund. |
| stackFindings.network_external_missing | Das externe Netzwerk gibt es auf dem Server nicht. | Befund. |
| stackFindings.network_driver_unsupported | Dieser Netzwerktreiber wird nicht unterstützt. Erlaubt ist „bridge“. | Befund. |
| stackFindings.network_name_conflict | Ein Netzwerk mit diesem Namen gehört nicht zu diesem Stack. | Befund. |
| stackFindings.network_config_changed | Das vorhandene Netzwerk hat eine andere Konfiguration. | Befund. |
| stackFindings.network_subnet_overlap | Das Subnetz überschneidet sich mit einem anderen Netzwerk. | Befund. |
| stackFindings.network_subnet_host_overlap | Das Subnetz überschneidet sich mit einer Adresse oder Route des Servers. | Befund. |
| stackFindings.network_subnet_not_private | Nur private Subnetze sind erlaubt, etwa 192.168.0.0/16. | Befund. |
| stackFindings.network_ipv6_requires_subnet | IPv6 braucht ein festes IPv6-Subnetz. | Befund. |
| stackFindings.network_key_invalid | Der Netzwerkschlüssel ist ungültig. Erlaubt sind Kleinbuchstaben, Ziffern, Punkt, Unterstrich und Bindestrich. | Befund. |
| stackFindings.volume_key_invalid | Der Volume-Schlüssel ist ungültig. Erlaubt sind Kleinbuchstaben, Ziffern, Punkt, Unterstrich und Bindestrich. | Befund. |
| stackFindings.volume_external_missing | Das externe Volume gibt es auf dem Server nicht. | Befund. |
| stackFindings.volume_name_conflict | Ein Volume mit diesem Namen gehört nicht zu diesem Stack. | Befund. |

---

## 9. Fehler (`errors.<code>`, neue Stack-Codes)

Bestehend und wiederverwendet (unverändert): `errors.bad_request`, `errors.invalid_input`, `errors.elevation_required`, `errors.denied`, `errors.not_found`, `errors.busy`, `errors.conflict`, `errors.port_in_use`, `errors.edit_in_progress`, `errors.yaml_invalid`, `errors.policy_violation`, `errors.image_missing`, `errors.no_changes`, `errors.rate_limited`, `errors.too_many_confirmations`, `errors.internal`, `errors.docker_error`, `errors.helper_unavailable`, `errors.docker_unavailable`.

| Schlüssel | Text | Kontext / aria |
|---|---|---|
| errors.stack_not_found | Diesen Stack gibt es nicht. Lade die Liste neu. | 404. |
| errors.stack_exists | Einen Stack mit diesem Namen gibt es schon. Wähle einen anderen Namen. | 409 beim Anlegen. |
| errors.stack_revision_conflict | Der Entwurf wurde inzwischen geändert. Lade ihn neu, bevor du speicherst. | 409. Dialog siehe `stacks.conflict.*`. |
| errors.stack_name_foreign | Ein Compose-Projekt mit diesem Namen gibt es schon. Wähle einen anderen Namen. | 409. Projekt gehört nicht zu Dockpit. |
| errors.stack_state_ambiguous | Ein Dienst hat mehrere Container. Prüfe die Container auf dem Server. | 409. |
| errors.stack_service_state | Der Dienst {service} ist gerade {state}. Warte kurz und versuche es erneut. | 409. `{state}` aus `stacks.state.*`, Kleinschreibung im Satz. |
| errors.stack_storage_invalid | Die Ablage des Stacks ist beschädigt. Dockpit kann ihn nicht bereitstellen. | 409. Zustand wird `broken`. |
| errors.stack_deployed | Ein bereitgestellter Stack lässt sich hier nicht verwerfen. | 409 bei `discard`. |
| errors.stack_invalid | Der Entwurf verstößt gegen die Stack-Regeln. Die Befunde zeigen, wo. | 422 mit `findings`. |
| errors.stack_limit | Es gibt schon die maximale Anzahl an Stacks. Entferne oder verwerfe einen Stack. | 422. Höchstens 64 Stacks. |
| errors.stack_unsupported | Stacks sind mit dieser Docker-Version oder Konfiguration nicht verfügbar. | 422. API < 1.44, Rootless, Netlink. |
| errors.stack_budget_exceeded | Das Bereitstellen dauert voraussichtlich zu lange. Verringere die Dienste oder die Wartezeit. | 422. Zusätzlich `stacks.preview.budget`. |
| errors.stack_unavailable | Stacks sind auf diesem Server gerade nicht verfügbar. | 503. Edit-Modul oder Ablage aus. |

Hinweis: `errors.stack_service_state` braucht den Text des Zustands aus `stacks.state.*` (Großschreibung im Satz). Das übernimmt der Component.

---

## 10. Terme

- **Stack**: Begriff für das Gesamtprojekt. Der Hauptmenüpunkt heißt „Stacks“.
- **Dienst**: ein Eintrag im YAML und seine Container. Nicht „Service“.
- **Entwurf**: gespeicherte, noch nicht bereitgestellte Datei. Gegenteil: „bereitgestellt“.
- **Bereitstellen**: einziger Begriff für das Anwenden. Nicht „Anwenden“, nicht „Deployen“ in der UI.
- **Ersetzen** statt „Neu erstellen“ (wie `edit.apply`).
- **Verwaist**: Container eines Dienstes, den der Entwurf nicht mehr enthält.
- **Befund**: Meldung der Prüfung mit Zeile und Spalte. Nicht „Fehler“, außer für Blocker.

---

## Offene Punkte

1. **Präfix Befund-Keys (entschieden, Teamlead).** `stackFindings.<code>` gemäß API.md:626 und Spec §14. Umgesetzt. Offen: der i18n-Test prüft Befund-Keys heute nicht. Empfehlung: Test ergänzen, der jeden Code aus §14 abdeckt.
2. **Dienst-Phasen (erledigt).** Vollständiger Katalog aus `stack_journal.go` (`stackSvcPhases`, 9 Werte) mit je einem Key. `unknown` bleibt als Fallback.
3. **Job-Schritte und Intents (erledigt).** 22 Schritte gemäß Teamlead-Katalog, je ein Key, `unknown` als Fallback.
4. **Meldungen des Jobs (entschieden, Teamlead).** Das Feld `message` zeigt die Oberfläche nicht. Die Übersetzung erfolgt aus `outcome`, `code` und `step`.
4a. **Wert `image_changed` (offen, Prüfung nicht abgeschlossen).** Der Wert steht in Spec §11.6 als `image_changed`. Die Go-Konstante `noteImageChanged` habe ich in den genannten Dateien nicht gefunden. Lars oder Gregor bitte gegenprüfen.
5. **Geschützte Leerzeichen.** Neue Keys nutzen U+00A0 vor Einheiten. Die bestehende `de.json` nutzt normale Leerzeichen (z. B. `{seconds} s`). Entscheidung: Bestandsdaten nachziehen oder erst mit der Umstellung.
6. **Warnungen aus Edit und Create.** Sie nutzen die bestehenden Keys (`edit.host_network`, `edit.writable_home_bind`, `edit.writable_bind_setuid`, `edit.entrypoint_drops_image_cmd`, `create.shared_named_volume`, `create.binds_unverified_until_start`). Keine Duplikate.
5. **Rollback- und Polling-Texte (Elena, D6-Review).** `stacks.job.rolledBack`, `rolledBackData`, `elevationExpired` und `pollingStopped` liest Elena gegen.
6. **Warnungen aus Edit und Create.** Sie nutzen die bestehenden Keys (`edit.host_network`, `edit.writable_home_bind`, `edit.writable_bind_setuid`, `edit.entrypoint_drops_image_cmd`, `create.shared_named_volume`, `create.binds_unverified_until_start`). Keine Duplikate.
7. **Geschützte Leerzeichen (entschieden, Teamlead).** Neue Keys nutzen U+00A0 vor Einheiten. Bestehende `de.json`-Keys bleiben unangetastet.
8. **Leerzustand „Stack anlegen“.** Ist der Button im Leerzustand ein zweiter Eintrag zur Kopfzeile? Kilian entscheidet, ob beide Buttons nötig sind.
9. **Richtlinien-Befunde.** Kilian prüft, welche Codes aus `violation.go` noch keinen `edit.*`-Key haben, und mappt sie nach `CODE_KEYS`.
10. **Anzahl.** 325 Keys: 259 `stacks.*`, 53 `stackFindings.*`, 13 `errors.*`. Kilian gleicht die Zahl beim Übernehmen gegen die Tabellen ab.

---

## Fortsetzung

```
[Jelena] Copy fertig: docs/specs/stack-ui-copy.md
Entschieden (Teamlead): Präfix stackFindings.*, Katalog Dienst-Phasen und Schritte vollständig, message nicht anzeigen, NBSP nur in neuen Keys.
Offen: Wert noteImageChanged gegenprüfen (Lars/Gregor), Elena-Review der Rollback- und Polling-Texte.
Kilian: Keys aus den Abschnitten 1 bis 9 in de.json übernehmen. 325 Keys (259 stacks.*, 53 stackFindings.*, 13 errors.*).
Regeln: keine Em-Dashes, max 15 Wörter je Satz, aktive Sprache, keine Füllwörter, de.json unverändert.
```
