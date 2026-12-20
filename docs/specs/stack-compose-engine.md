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
| C-4 | Dockpit ist eine Portainer-Alternative als Systemdienst. Es bekommt die Rechte, die Stacks dafür brauchen: im `dockpit-helper` (root, Docker-Socket). `dockpitd` bleibt ohne Rechte. |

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
- Compose v2 wird Paket-Abhängigkeit. Paketname (`docker-compose-plugin` bei docker-ce, `docker-compose` bei Debian) und Mindestversion legt der Probelauf fest, auch für Debian 12.

## Was wegfällt
Rückbau bei Fehlern mit Journal, Vorschau je Änderung, Ordnerfreigaben für `env_file` und vermutlich große Teile von P1 bis P3. Entfernt wird erst, wenn der neue Weg läuft.

## Vorgaben aus dem Review (Elena, 2026-12-20)
- `provider:`-Dienste werden abgelehnt (Programm auf dem Host, unter dem Helper als root). `build:` wird vorerst abgelehnt (`up` mit `--no-build`) und ist ein späterer Schritt.
- `include`/`extends` aus `oci://` oder Git sind abgeschaltet.
- Compose bekommt eine leere, feste Umgebung. Den Projektnamen setzt der Helper (`-p`), `name:` der Datei zählt nicht. Klären, ob `.env` automatisch gelesen wird.
- `up` erhält genau das geprüfte Modell, nie erneut die Originaldateien; `$` darf nicht zweimal interpoliert werden. root liest nichts, was der Admin nicht lesen darf.
- `/run/dockpit` und `/var/lib/dockpit*` bleiben für Stacks gesperrt (Ausnahme von C-2).
- Warnliste mindestens: `privileged`, `use_api_socket`, `devices`, `cap_add`, `pid`/`network`/`ipc: host`, `security_opt`, Volumes mit Bind-Optionen, Binds. Nicht bewertete Schlüssel sichtbar melden.
- `up` nie mit `--remove-orphans` oder `-V`.
- Entwurf eines anderen Admins: eigene Bestätigung, an die Revision gebunden.
- Der Helper prüft den Verwaltungszugriff selbst.
- Live-Ausgabe nur für erhöhte Admins, begrenzt, ohne ANSI-Folgen, nie ins Log. Festlegen: Ablage der Variablen (root, `0600`), ob die API sie zurückgibt, wann das aufgelöste Modell gelöscht wird.
- Audit: Akteur, Stack, Hash des Modells, Warnungen, Images, Ergebnis, ohne Werte.

## Offen für die Spezifikation
- Liest `config` als Admin alle Dateien (`env_file`, `include`, `extends`) nur mit dessen Rechten?
- `up` läuft mit root: Was bedeutet das für `secrets: file:` und Binds, die der Admin selbst nicht lesen darf? Was passiert, wenn sich Dateien zwischen `config` und `up` ändern?
- Übernahme der bisherigen Dockpit-Stacks.
- `build:` als späterer Schritt nach der Ablösung.
- Rückweg bei Fehlern, mindestens „vorherigen Stand erneut bereitstellen“.
- Anpassung der Regel „Name eintippen“ in `.claude/rules/security.md` und `CLAUDE.md` an C-3.

## Schritte
1. Probelauf auf der Debian-13-VM mit dem Stack `network` des Nutzers (`${…}`, `secrets`, `env_file`, Profile, macvlan).
2. Spezifikation, Review Elena.
3. Backend, 4. Oberfläche, 5. alten Code entfernen. Je ein eigener PR.

P4 und die offenen Stack-Punkte ruhen bis dahin. Wird vorher released, gelten für den alten Weg die Punkte „vor Release“ (N-1, VM-Nachweise) weiter.
