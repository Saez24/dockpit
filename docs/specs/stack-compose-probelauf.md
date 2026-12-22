# Probelauf: Stacks mit Docker Compose

Schritt 1 aus [stack-compose-engine.md](stack-compose-engine.md). Stand 2026-12-22. Ergebnisse, keine Spezifikation. Keine echten Geheimwerte.

**Umgebung:** VM mit Debian 13, docker-ce 29.10.0, `docker-compose-plugin` 5.8.0. Zum Vergleich das Debian-Paket `docker-compose` 2.26.1-4, nur entpackt, nicht installiert. Alle Versuche als normaler Benutzer (Gruppe `docker`, kein root). Am echten Stack `network` nur `config` und `--dry-run`, alles andere in Wegwerf-Projekten `dpprobe*`.

## Die wichtigsten Befunde

1. `config` braucht weder Socket noch root, liest Dateien nur mit den Rechten des Aufrufers und liefert ein Modell, das `up` ohne zweite Interpolation übernimmt.
2. `up` liest trotz fertigem Modell noch Dateien: `label_file` (neue Einträge landen im Container) und `.env` im Projektordner.
3. `COMPOSE_*` aus `.env` und `--env-file` steuern Compose. `COMPOSE_REMOVE_ORPHANS=1` in einer Variablendatei hat beim `up` Container entfernt.
4. Ein `up -p network` mit der Datei des Nutzers würde beide Portainer-Container ersetzen, mit **anderen Daten** (benannte Volumes statt Binds).
5. Fehlermeldungen von Compose enthalten Variablenwerte.
6. Debians `docker-compose` 2.26.1 scheitert an der Datei des Nutzers (`format: raw`). Die heutige Paketabhängigkeit lässt unter Debian 12 auch Compose v1 zu.

## 1. `config` am echten Stack

```
env -i HOME=<leer> DOCKER_HOST=unix:///nonexistent/docker.sock /usr/bin/docker compose -f compose.yaml config --format json
```

rc=0, auch ohne `HOME` und direkt über `/usr/libexec/docker/cli-plugins/docker-compose -f …` (ohne Docker-CLI).

| Frage | Beobachtung |
|---|---|
| `env_file` | Werte stehen **im Klartext** unter `environment`, der Schlüssel `env_file` entfällt (hier u. a. `TUNNEL_TOKEN`, `CUPSPASSWORD` mit `--profile migration`) |
| `secrets: file:` | nur absoluter Pfad, kein Inhalt. Name `<projekt>_<secret>` |
| `secrets: environment:` | nur der Variablenname |
| `configs` | `content` interpoliert im Modell, `file` nur als Pfad |
| relative Pfade, `~` | absolut zum Projektordner bzw. `HOME`. Ohne `HOME`: Warnung „cannot expand '~'“ |
| `name:` | steht als `name` im Modell. `-p` überschreibt |
| `${VAR:-x}` | ersetzt |
| `$` | im Modell als `$$` (JSON und YAML), beim erneuten Einlesen wieder `$` |
| `extends`, `include` | aufgelöst, Schlüssel entfallen |
| `label_file` | Inhalt als `labels` übernommen, **Schlüssel `label_file` bleibt mit Pfad stehen** |
| `build`, `provider`, `post_start`, `use_api_socket` | stehen sichtbar im Modell. Git-`build.context` wird nicht geholt, das Provider-Programm nicht gestartet |

**Profile:** `config --profiles` liefert `migration`. Ohne `--profile` enthält das Modell nur `npm` und `pihole` (die übrigen Dienste samt `env_file` fehlen), mit `--profile migration` oder `'*'` alle fünf.

**Variablen:** `config --variables [--format json]` liefert Name, Pflicht, Vorgabe, Alternativwert. Für den Stack: `NPM_DATA_VOLUME_NAME`, `NPM_CERT_VOLUME_NAME`. Variablen aus `env_file`-Dateien und `secrets: environment:` gehören nicht dazu (letzteres nicht gesondert geprüft).

**`.env`:** wird automatisch gelesen, aus dem Ordner der Compose-Datei bzw. `--project-directory` (nicht aus dem Arbeitsordner). Sie kann `COMPOSE_PROJECT_NAME` (ohne `name:` geprüft) und `COMPOSE_PROFILES` setzen. Abschalten mit `--env-file /dev/null` oder `COMPOSE_DISABLE_ENV_FILE=1` (beides belegt).

## 2. Dateizugriffe, `include`, `provider`, `build`

`strace` (nur entpackt) zeigt: geöffnet werden Compose-Datei, `include`, `extends`, `env_file`, `label_file`.

| Datei | fehlt | `chmod 000` |
|---|---|---|
| Compose, `include`, `extends`, `env_file`, `label_file` | Fehler mit Pfad | `permission denied` |
| `secrets: file:`, `configs: file:`, Bind-Quelle | **rc=0** | **rc=0** |

- `env_file: /etc/shadow` und ein Symlink dorthin: `permission denied`. Es gilt nur das Recht des Aufrufers.
- `env_file: ../…` außerhalb des Projektordners wird gelesen. Compose begrenzt Pfade nicht.

**Entfernte Quellen** (Hosts `.invalid`):

| Quelle in `include`/`extends` | Standard 5.8.0 | `COMPOSE_EXPERIMENTAL_GIT_REMOTE=0`, `COMPOSE_EXPERIMENTAL_OCI_REMOTE=0` |
|---|---|---|
| `https://….git`, `git@host:…` | Verbindungsversuch | `git remote resource is disabled …` |
| `oci://…` (auch über `${REMOTE}`) | Verbindungsversuch | `OCI remote resource is disabled …` |
| `https://host/compose.yaml` | als lokaler Pfad behandelt | ebenso |

- Die Umgebungsvariable gewinnt gegen `.env`. Ohne gesetzte Variable ist beides in 5.8.0 **an**, in 2.26.1 **aus**.
- Der Compose-Quelltext v5.8.0 registriert nur die Loader Git und OCI.

## 3. `up` mit dem geprüften Modell

```
docker compose -p <name> --project-directory <dir> -f - up -d --no-build < model.json
```

| Versuch | Ergebnis |
|---|---|
| `$`, `$$`, `${x}` in `environment`, `command`, `env_file` raw, `configs.content`, Variablenwerten | **keine zweite Interpolation**, Container-Werte exakt |
| `config --hash` aus Dateien, stdin, 0600-Datei | identisch. `up` aus Dateien nach `up` aus Modell: `Running` |
| Label `config_files` bei stdin | `-` |
| `env_file` nach `config` geändert | ohne Wirkung |
| `label_file` nach `config` gelöscht | `up` scheitert |
| `label_file` nach `config` um `lk_new` ergänzt | **neues Label im Container**, `up` liest die Datei erneut |
| `label_file` aus dem Modell entfernen | anderer Config-Hash (einmalig Neuerstellung gegenüber CLI) |
| `.env` im Projektordner | wird auch mit `-f -` gelesen (hier Quelle für `secrets: environment:`) |
| Secret-Datei oder Datei im Bind `chmod 000` | `up` gelingt, Container liest beides. **dockerd liest, was der Admin nicht lesen darf** |
| Secret-Datei fehlt | Fehler `bind source path does not exist` |
| Bind-Quelle fehlt (Kurzform) | **Ordner wird als `root:root` angelegt** (Modell zeigt `"bind": {}`) |
| Secret-Datei | Live-Bind des Originalpfads, `ro`. Inhaltsänderung führt nicht zur Neuerstellung |

**Nicht geprüft:** Symlink als Secret-Quelle auf eine Root-Datei (hätte root-Inhalt über Docker gelesen). Da dockerd als root einbindet, ist davon auszugehen, dass der Symlink verfolgt wird.

**`secrets: environment:`**

- Der Wert kommt erst beim `up` aus Prozessumgebung, `--env-file` oder `.env`. Fehlt er, scheitert der Start **nach** dem Anlegen der Container.
- Geänderter Wert bei gleichem Modell: `Running`, der Container behält den alten Wert.
- Beliebige Namen werden akzeptiert (`LD_PRELOAD`, `DOCKER_HOST`). Ein Helper darf solche Variablen nie in die Prozessumgebung setzen. Über `--env-file` funktioniert es ebenfalls.
- Auch geändertes `configs.content` führte zu **keiner** Neuerstellung.

**Variablendatei** (`--env-file`):

- Werte in einfachen Anführungszeichen mit `\'` bleiben wörtlich (`$`, `"`, `#`, Backslash geprüft), in 2.26.1 und 5.8.0. Doppelte Anführungszeichen mit `\n` und `\$` ergeben Zeilenumbruch und `$`.
- `DOCKER_HOST` aus `.env`/`--env-file` änderte die Verbindung nicht. In die Prozessumgebung übernimmt 5.8.0 nur `COMPOSE_*` (Quelltext `setEnvWithDotEnv`).

## 4. `--dry-run` und Übernahme

Echter Stack mit `-p network` (Vorher-Nachher-Vergleich unverändert):

- ohne Profil: `Nginx-Proxy-Manager-Official Recreate`, `Pi-hole Recreate`, Start als `network-npm-1`, `network-pihole-1`
- mit `migration`: zusätzlich `cloudflared`, `unbound`, `Cups-Airprint` neu
- Warnung: Volume `network_pihole_data` existiert, wurde nicht von Compose angelegt
- Ergebnis aus Datei und aus Modell gleich, Hashes gleich, weichen aber von den laufenden ab

| Dienst | läuft (Portainer, `/data/compose/9`) | Datei in `~/compose/network` |
|---|---|---|
| `npm` | Binds unter `~/volumes/network/npm/`, Netze `lan-net`, `proxy-net` | Volumes `npm_data`, `npm_letsencrypt`, nur `proxy-net` |
| `pihole` (gestoppt) | Bind `~/volumes/network/pihole` | Volume `network_pihole_data`, würde gestartet |

Im Wegwerf-Projekt bestätigt: Übernahme ersetzt den Container mit festem `container_name` durch `<projekt>-<dienst>-1`, das neue Volume ist leer. Ein Dienst, der in der neuen Datei fehlt, bleibt als „orphan“ laufen.

**Profile:**

- `up` eines Modells mit Profildiensten **ohne** `--profile` lässt diese aus. Profile müssen auch beim `up` angegeben werden.
- Modell ohne Profil, während Profildienste laufen: Compose meldet sie als orphan. Mit den Originaldateien nicht.

**Grenzen von `--dry-run`:** Fehlendes externes Netz wird erkannt. Fehlende Images meldet er als „Pulled“, fragt aber die Registry (bei `.invalid` Fehler). Bei `provider:` versucht er das Programm zu finden. Portkonflikte und fehlende Binds kann er nicht zeigen (nicht gesondert geprüft).

## 5. Ausgabe und Fehler

- Fortschritt geht auf **stderr**, stdout bleibt leer. Ohne TTY keine ANSI-Folgen. `--progress json` liefert Zeilen `{"id","status","text","details"}`, Fehler `{"error":true,"message"}`. 2.26.1 kennt `json` nicht.
- Bei erfolgreichem `up` standen keine Variablenwerte in der Ausgabe.

| Fall | Meldung nennt |
|---|---|
| `${X:?text}` | Dienst, Schlüssel (`services.a.environment.X`), Variable, Text. Keine Zeile |
| YAML-Fehler | Zeile, kein Schlüssel |
| Schemafehler | Datei, Schlüsselpfad, keine Zeile. Bei zwei Fehlern nur einer |
| unbekanntes Netz (nicht deklariert) | Dienst, Netz |
| externes Netz fehlt | Netzname, kein Dienst. `config` merkt nichts, erst `up`/`--dry-run` |
| externes Volume fehlt | `external volume "…" not found`, kein Dienst |
| Image-Tag/Registry | Image, kein Dienst |
| Portkonflikt | Container, Adresse:Port |
| statische IP außerhalb des Subnetzes | Container, Netz, IP (erst beim Erstellen) |
| nur `build`, mit `--no-build` | `No such image: <projekt>-<dienst>:latest`, erst beim Erstellen |

- `build` **und** `image` mit `pull_policy: build` und `--no-build`: startet das vorhandene Image ohne Hinweis.
- `up -d` meldet rc=0, auch wenn der Container sofort endet. `--wait` meldet `exited (1)`.
- macvlan `lan-net` ohne feste IP: Container bekam `.248` aus der `ip-range`.

**Geheimnisse in Fehlermeldungen** (Fantasiewerte): `invalid hostPort: <wert>`, `invalid size: '<wert>'`, `parsing "<wert>"`, `unable to get image '<wert>'`, fehlerhafte Zeile einer `env_file` (ganze Zeile zitiert). Die Ausgabe von Compose ist also als vertraulich zu behandeln, schon die von `config`.

**Teilfehler** (v1 → v2 mit Portkonflikt):

- Image-Pull-Fehler: vorher nichts verändert.
- Portkonflikt: `a` und `b` schon neu erstellt und auf `created`, **der ganze Stack steht**. Neue Dienste bleiben liegen.
- `up` mit dem vorherigen Modell: `a`, `b` laufen wieder mit altem Stand und altem Config-Hash, anonymes Volume erhalten. Die neuen Dienste bleiben als orphan (ein gestarteter läuft weiter).
- Nicht zurückgesetzt werden Daten in Volumes und Binds (Migrationen neuer Images).

## 6. Paket und Version

| Quelle | Paket | Version | Geprüft |
|---|---|---|---|
| Debian 12 `main` | `docker-compose` | 1.29.2-3 (Compose v1, Python) | nur Paketindex |
| Debian 12 `docker-compose-v2`, bookworm-backports | keines | | Paketindex |
| Debian 13 `main` | `docker-compose` | 2.26.1-4 | ausgeführt |
| docker-ce bookworm | `docker-compose-plugin` | 2.15.1 bis 5.8.1 | nur Paketindex |
| docker-ce trixie | `docker-compose-plugin` | 2.35.0 bis 5.8.1 | 5.8.0 ausgeführt |

**2.26.1 an der Datei des Nutzers:** ohne Profil rc=0, mit `--profile migration` `unsupported env_file format "raw"`. `env_file.required: false` geht. `config --variables`, `--hash`, `--dry-run`, `--no-build`, `--wait` sind vorhanden. `config --environment`, `--no-env-resolution` und `--progress json` fehlen.

Laut Docker-Doku (context7, `docker/docs`): `env_file.required` ab 2.24.0, `env_file.format` ab **2.30.0**. 2.30.0 selbst wurde nicht ausgeführt. Belegt sind nur: 2.26.1 scheitert, 5.8.0 geht.

**Heutige Abhängigkeit** (`packaging/build-deb.sh`): `docker-compose | docker-compose-v2 | docker-compose-plugin`, ohne Version. Unter Debian 12 erfüllt Compose v1 sie.

## Folgen für die Spezifikation

**`config`**

1. Als Admin (UID, GID, Zusatzgruppen), `env -i`, festes `PATH`, festes `HOME`, beide Remote-Variablen auf `0`, `-p` vom Helper, `.env` ausdrücklich geregelt.
2. `provider`, `build` ablehnen (Modell prüfen, vor jedem `--dry-run`).
3. stdout und stderr sind geheim: nie ins Log oder Audit.

**Zwischen `config` und `up`**

4. `label_file` aus dem Modell entfernen.
5. `up` immer mit `--env-file` (`/dev/null` oder eigene 0600-Datei), Modell über stdin, `--no-build`.
6. Variablen mit Präfix `COMPOSE_` in Tabelle, `--env-file` und Modell ablehnen. `COMPOSE_REMOVE_ORPHANS=0` fest setzen (Wirkung nicht geprüft).
7. `secrets: environment:` nur über die Variablendatei, nie als Prozessumgebung.
8. `secrets: file:`, `configs: file:` und Binds prüft Compose beim `config` nicht. Der Helper prüft jeden Pfad selbst als Admin (Existenz, Leserecht, Symlinks, Sperrliste `/run/dockpit`, `/var/lib/dockpit*`). Ein Zeitfenster bleibt, weil dockerd den Pfad später und bei jedem Neustart auflöst.
9. Fehlende Bind-Quellen vor dem `up` behandeln, sonst entstehen root-Ordner.
10. `--profile` an `config` und `up` identisch.

**Betrieb**

11. Geänderte Secrets/`configs.content` brauchen `--force-recreate` (ganzer Stack oder betroffene Dienste).
12. Erfolg nicht allein am Exit-Code festmachen (`--wait` oder Zustand nachlesen).
13. Vorheriges Modell (0600, root) für „vorherigen Stand erneut bereitstellen“ aufbewahren. Neue Dienste bleiben ohne `--remove-orphans` liegen.
14. Vor dem ersten `up` eines fremden Projekts (Label `working_dir`/`config_files` passt nicht) Übernahme anzeigen: ersetzte Container, geänderte Volumes/Binds/Netze.
15. Fehlende externe Netze und Volumes selbst vorab prüfen, die Meldung nennt weder Dienst noch Zeile. Zeilennummern muss Dockpit selbst bestimmen.
16. Die Helper-Unit hat `ProtectHome=tmpfs` mit `/home` nur lesbar und `RestrictAddressFamilies=AF_UNIX AF_NETLINK`. Ob `compose up` darin läuft, ist nicht geprüft (Test in Schritt 3).

## Entscheidungen (Nutzer, 2026-12-22)

| Nr. | Frage | Entscheidung |
|---|---|---|
| E-1 | Mindestversion und Paketquelle | `docker-compose-plugin (>= 2.30.0)` aus dem Docker-Repository, v1 ausgeschlossen. Debians `docker.io` allein reicht nicht. **Seit 2026-12-22 gilt 2.30.2** (V-1 in [stack-compose.md](stack-compose.md) §0, Befund B0) |
| E-2 | `.env` neben der Datei | nicht automatisch nutzen, Werte in die Variablentabelle übernehmen, `COMPOSE_*` ablehnen |
| E-3 | Übernahme von `network` | die Datei aus `~/compose/network` gilt. Daten zieht der Nutzer selbst um |
| E-4 | Secret- oder Bind-Quelle, die der Admin nicht lesen darf | ablehnen |
| E-5 | Fehlende Bind-Ordner | als Admin anlegen, außerhalb des Home ablehnen |
| E-6 | Nach Teilfehler | Knopf „vorherigen Stand bereitstellen“, kein automatischer Rückweg |

## Aufräumen auf der VM

- Container, Netze, Volumes und das Image `busybox` aus dem Probelauf sind entfernt. Netze, Volumes und Images entsprechen dem Ausgangsstand.
- **Rest:** `/home/saez/dockpit-vmtest/probe-cfg` (nur Fantasiewerte). Eine Löschung darin wurde von der Sicherheitsprüfung abgelehnt, sie bleibt beim Nutzer.
- `Paperless-NGX` wurde während des Laufs um 10:23:57 MEZ gestoppt (Exit 0). Kein Kommando des Probelaufs hat den Container angesprochen.
