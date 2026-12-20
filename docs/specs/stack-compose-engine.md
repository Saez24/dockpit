# Stacks mit Docker Compose

Status: **Plan, Richtung vom Nutzer entschieden (2026-12-20).** Noch keine Spezifikation, kein Code.

## Warum
Dockpit liest Compose-Dateien mit einem eigenen Parser und baut die Container selbst. Er kennt nur einen Teil von Compose: Eine übliche Datei scheitert an `${…}`, `secrets:` oder relativen Pfaden, Befunde kommen stufenweise, `env_file` braucht Projektordner und Ordnerfreigabe. Ziel: Stacks so einfach wie in Portainer.

## Entscheidungen
| Nr. | Entscheidung |
|---|---|
| C-1 | Docker Compose löst die Datei auf und stellt bereit. Der eigene Parser wird nicht weiter ausgebaut. |
| C-2 | Riskante Optionen (z. B. `privileged`, Einbinden von `/`) **warnen**, sie blockieren nicht. |
| C-3 | Bereitstellen mit einem Klick. Den Namen tippt man nur noch bei zerstörenden Aktionen (Entfernen, Volumes löschen). |

Folge: Wer bereitstellen darf, hat praktisch root auf dem Server. Die Oberfläche sagt das. Verwaltungszugriff und Audit-Eintrag bleiben Pflicht.

## Ablauf in der Oberfläche
1. YAML einfügen oder vorhandene Datei übernehmen.
2. Variablen und Passwörter in einer Tabelle eintragen.
3. „Bereitstellen“, Ausgabe live.
4. Fehlende Netzwerke (auch macvlan) und Volumes mit „Anlegen“ beheben.

Meldungen nennen Dienst, Schlüssel und Zeile im Klartext.

## Technischer Ansatz (im Probelauf zu belegen)
- `docker compose config --format json` läuft als handelnder Admin, nicht als root, ohne Docker-Socket.
- Der Helper prüft das aufgelöste Modell (Warnungen nach C-2) und startet `docker compose up` mit fester Argumentliste, absolutem Pfad, ohne Shell. Kein freies Kommando.
- Das aufgelöste Modell enthält Geheimnisse: nie loggen, nicht ins Audit, Dateien nur `0600`.
- Das Compose-Plugin wird Paket-Abhängigkeit.

## Was wegfällt
Rückbau bei Fehlern mit Journal, Vorschau je Änderung, Ordnerfreigaben für `env_file` und vermutlich große Teile von P1 bis P3. Entfernt wird erst, wenn der neue Weg läuft.

## Offen für die Spezifikation
- Liest `config` als Admin alle Dateien (`env_file`, `include`, `extends`) nur mit dessen Rechten?
- `up` läuft mit root: Was bedeutet das für `secrets: file:` und Binds, die der Admin selbst nicht lesen darf? Was passiert, wenn sich Dateien zwischen `config` und `up` ändern?
- Entwurf eines anderen Admins: Reicht ein Hinweis?
- Übernahme der bisherigen Dockpit-Stacks.
- `build:` (vorerst nicht vorgesehen).
- Rückweg bei Fehlern, mindestens „vorherigen Stand erneut bereitstellen“.
- Anpassung der Regel „Name eintippen“ in `.claude/rules/security.md` und `CLAUDE.md` an C-3.

## Schritte
1. Probelauf auf der Debian-13-VM mit dem Stack `network` des Nutzers (`${…}`, `secrets`, `env_file`, Profile, macvlan).
2. Spezifikation, Review Elena.
3. Backend, 4. Oberfläche, 5. alten Code entfernen. Je ein eigener PR.

P4 und die offenen Stack-Punkte ruhen bis dahin.
