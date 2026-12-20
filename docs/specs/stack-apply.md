# Spezifikation: Stacks anlegen, prüfen und bereitstellen (Meilenstein 0.5, Phase D)

Status: **von Elena am 2026-11-28 mit Bedingungen freigegeben, SA-1–SA-18 eingearbeitet. Nachprüfung Elena 2026-11-28: Freigabe, SA-19 und SA-1.1–SA-10.2 eingearbeitet.** Modell A ist freigegeben (E1). Verfasst von Lars. Umsetzung: Gregor (Go), Kilian (Angular), Gestaltung Isabel, Texte Jelena, Doku Lukas. Die Entscheidungen des Nutzers (U1–U7) stehen in §24.1, Elenas Antworten (E1–E9) in §24.2. Die Übersicht der Auflagen SA-n steht in §26, die Gates je Phase in §23.

Diese Spezifikation beschreibt die Helper-Operationen `docker.stack.*`. Mit ihnen legt `dockpitd` einen Compose-Stack aus einer **Compose-Teilmenge** an, speichert das YAML im Helper, prüft es, zeigt eine Vorschau und stellt den Stack bereit. Dazu kommen die öffentlichen Routen und der Vertrag für die Oberfläche (Hauptmenüpunkt „Stacks“).

Was nicht ausdrücklich abweicht, gilt aus [container-edit.md](container-edit.md) („Edit-Spec“), [container-create.md](container-create.md) („Create-Spec“), [container-remove.md](container-remove.md) („Remove-Spec“) und [image-pull.md](image-pull.md) („Pull-Spec“). Das betrifft Peer-Prüfung mit `SO_PEERCRED`, Bearer-Token, `elevations.use` + `ElevateAuthorize`, Policy-Datei, Bind-Regeln, Nonce-Speicher, Journal-Grundsätze („Absicht zuerst“, „Wahrheit aus Docker“), `Cache-Control: no-store`, „Bodies nie protokollieren“, feste Meldungskataloge.

Bezug: Edit-Spec §1–§9, Create-Spec §4.2 (Baseline, M-3), §5, Remove-Spec §5.2 (RM-7, `StackManaged`), Pull-Spec §5 (IP-1), §10; `docs/ROADMAP.md` „0.5 – Docker vertiefen“, Phasenplan D/E/F; `linux-standards` §1, §7, §9; `security-standards` §14.

Anforderungen tragen die Kennung **ST-n**, Testfälle **ST-T-n**.

---

## 1. Zweck und Umfang

**Im Umfang (Phase D):**

- Eigener Hauptmenüpunkt „Stacks“ neben „Container“, Liste `/stacks`, Editor `/stacks/:name`, Neuanlage `/stacks/new`.
- Stack **anlegen** (Name + erstes YAML), YAML **speichern** (Entwurf), **prüfen** (Validierung mit Befunden samt Zeile und Spalte), **Vorschau** (geplante Aktionen je Dienst, Unterbrechung, Daten, neue Netzwerke und Volumes, Aufrufliste), **bereitstellen** (Apply als Job mit Journal und Rollback).
- Stacks **auflisten** mit dem Status ihrer Dienste.
- Einen **nie bereitgestellten** Entwurf verwerfen (`discard`, Nutzerentscheidung U2, §8.4).
- Verweise zwischen Container-Seite, Bearbeiten und Stack-Editor.

**Nicht im Umfang (Abgrenzung):**

- **Phase E:** Übernahme vorhandener Compose-Projekte (§7.5); `down` und Aufräumen verwaister Ressourcen. Das Entfernen bereitgestellter Stacks beschreibt [stack-remove.md](stack-remove.md).
- **Phase F:** Verwaltung von Netzwerken außerhalb von Stacks, Registry-Anmeldung, CodeMirror als Editor.
- Image-Pull innerhalb des Apply-Jobs (die Oberfläche nutzt den bestehenden Pull-Job, §11.1), Tag-Updates (`pull_policy: always`), `build`.
- Ausführen von `docker compose` oder eines anderen Compose-Programms (Entscheidung §3).
- Kompatibilität mit `docker compose up` auf der Konsole für Dockpit-Stacks (§7.4).

**Abweichung zu einer älteren Spec:** Remove-Spec §5.2 Punkt 3 sagt „Entfernen eines Stacks gehört in Phase D“. Die Roadmap (Phasenplan D/E) und dieser Auftrag verschieben das Entfernen nach Phase E. Diese Spec folgt der Roadmap. Der Satz in der Remove-Spec ist korrigiert (Phase E).

## 2. Grundsätze

1. **ST-1 Nur der Helper spricht mit Docker und nur über die Engine-API.** Kein `docker`-CLI, kein `docker compose`, kein Compose-Plugin, keine Shell (`linux-standards` §7: „Use the Engine API over the socket, not the docker CLI“).
2. **ST-2 YAML wird nur im Helper geparst**, im neuen Paket `backend/internal/stackspec`, mit `go.yaml.in/yaml/v3` als einziger Fremdabhängigkeit. `dockpitd` behandelt das YAML als undurchsichtige Zeichenkette und prüft nur Größe und UTF-8. Ein Test stellt sicher, dass `go list -deps ./cmd/dockpitd` kein `go.yaml.in/yaml` enthält.
3. **ST-3 Gleiche Policy wie beim Einzelcontainer für Container.** Jeder Dienst wird in ein `EditSpec` (Edit-Spec §4) übersetzt und durchläuft dieselben Prüfungen (`Validate`, `checkSpec`, Bind-Identität, Geräte, Ports, Labels, Host-Policy). Für Container gibt es **keine** Freigabe, die ein Einzelcontainer nicht hat. Was das `EditSpec` nicht modelliert, ist in der Compose-Teilmenge nicht erlaubt. **Neue Fähigkeit (SA-1):** Stacks dürfen Docker-Netzwerke **anlegen**. Das kann kein bisheriger Vorgang. Ein Bridge-Netzwerk installiert Routen und NAT-Regeln auf dem Host und kann damit ein LAN-Subnetz oder eine Host-Route verdecken. Diese Fähigkeit hat eigene Regeln (§4.4, ST-20) und ist eng begrenzt: Treiber fest `bridge`, nur private Subnetze, keine Überschneidung mit Adressen und Routen des Hosts.
4. **ST-4 Allowlist.** Jeder YAML-Schlüssel, der in §4 nicht ausdrücklich steht, ergibt einen Befund mit Pfad, Zeile und Spalte. Nichts wird stillschweigend ignoriert (Ausnahme: `version`, §4.1).
5. **ST-5 Was gespeichert wird, ist die Wahrheit.** Vorschau und Apply arbeiten nur auf dem **gespeicherten** Entwurf, gebunden an seine Revision (SHA-256 der Bytes). Das YAML wird nie neu ausgegeben. Gespeichert bleiben die Bytes des Nutzers mit Kommentaren.
6. **ST-6 Zweistufig mit Bestätigung.** `preview` → Nonce → `apply` mit eingetipptem Stack-Namen. `apply` überträgt keine Konfiguration.
7. **ST-7 Wiederherstellbar.** Der Apply-Job schreibt vor jedem Docker-Aufruf seine Absicht ins Journal. Scheitert ein Schritt, macht der Job alle Änderungen dieses Jobs rückgängig (Ganz-oder-gar-nicht, §11.4). Volumes werden nie gelöscht.
8. **ST-8 Fail closed.** Edit-Modul aus (Policy ungültig, Zustandsverzeichnis unbrauchbar), API < 1.44, unklarer Journal- oder Ablagezustand → keine schreibende Stack-Operation.

## 3. Entscheidung: Ausführungsmodell

### 3.1 Varianten

- **A – Übersetzung im Helper:** `stackspec` übersetzt die Teilmenge in je ein `EditSpec` pro Dienst plus geplante Netzwerke und Volumes. `dockeredit` prüft mit dem bestehenden Kern, baut den Create-Body (`Build`) und setzt die Compose-Labels als Systemlabels. Der Job führt die Engine-Aufrufe selbst aus, nach dem Muster von Edit und Create.
- **B – `docker compose` per `exec`:** Der Helper prüft das YAML und ruft danach `/usr/libexec/docker/cli-plugins/docker-compose -p <name> -f <datei> up -d` auf, mit absolutem Pfad, Argumentliste und ohne Shell.

### 3.2 Bewertung

| Kriterium | A – Engine-API | B – `docker compose` |
|---|---|---|
| **Policy-Durchsetzung** | Dieselben Funktionen wie Edit und Create. Der Body enthält nur Allowlist-Felder (Edit-Spec §9 Punkt 1). Was geprüft wird, wird auch gesendet | **Parser-Differenz:** Dockpit prüft seine Lesart, Compose führt seine eigene aus (Interpolation, `extends`, `include`, Merge-Regeln, `!reset`/`!override`-Tags, Profile, Standardwerte). Jede Abweichung ist eine Umgehung der Policy. Abhilfe wäre, ein selbst erzeugtes YAML zu übergeben. Dann bleibt von Compose nur die Ausführung, und Variante A ist einfacher |
| **Fremdcode als root** | keiner | Ein Compose-Binary mit rund 60 MiB läuft als root im Helper. Dazu kommen Funktionen, die selbst Programme starten oder Rechte erweitern: `provider`-Dienste (externe Plugin-Binaries), Lifecycle-Hooks `post_start`/`pre_stop` mit `privileged`, `use_api_socket` (Docker-Socket und Anmeldedaten in den Container), Credential-Helper `docker-credential-*` aus `PATH`, CLI-Plugins. Das ist in der Wirkung ein generischer Interpreter für Nutzereingaben und widerspricht dem Grundsatz „feste Operationen, kein generischer Exec“ (`linux-standards` §1, `security-standards` §14) |
| **Umgebung** | keine | Compose liest `.env` im Projektverzeichnis, `COMPOSE_*` und `DOCKER_*` aus der Umgebung, `~/.docker/config.json`. Alles muss geleert werden. Neue Compose-Versionen bringen neue Umgebungsschalter |
| **Kompatibilität Debian 12** | `docker.io` 20.10 (API 1.41) ist ohnehin nicht unterstützt (Edit-Spec §2) | dasselbe. Zusätzlich liefert Debian 12 nur `docker-compose` 1.29 (Python, v1, andere Namen `proj_svc_1`) |
| **Kompatibilität Debian 13 / Docker CE** | unabhängig von der Compose-Version, Engine-API `/v1.44` fest | **distributionsspezifisch:** Debian 13 `docker-compose` 2.x unter `/usr/libexec/docker/cli-plugins/` (VM prüfen), Docker CE `docker-compose-plugin` mit jeweils neuester Version. Die Allowlist müsste pro Compose-Version stimmen. Fedora/RHEL: Docker CE, Pfad identisch; Arch: Paket `docker-compose`, Pfad identisch (VM nicht geprüft) |
| **Fortschritt, Fehler** | feste Codes je Schritt, Journal, Rollback wie Edit | Textausgabe von Compose parsen. Kein Rollback, Teilzustand nach Fehler |
| **Testbarkeit** | Fake-Engine wie bei Edit, Create und Remove, ohne Docker und ohne root | echtes Docker und Compose im Test nötig, Integration nur auf der VM |
| **Systemd-Härtung** | unverändert | zusätzlicher Exec-Pfad, `ExecPaths`/`NoExecPaths` und neue Prüfung der Unit |
| **Aufwand** | Reihenfolge nach `depends_on`, Netzwerk-Aliase, Benennung und Labels selbst umsetzen | gering für den Normalfall, hoch für Absicherung und Fehlerbehandlung |
| **Erkennung durch `docker compose`** | über gesetzte Labels: `ls`, `ps`, `logs`, `stop`, `start`, `down` (VM prüfen, §7.4). `up` von der Konsole erkennt Dockpit-Container als abweichend und legt sie neu an | vollständig |

### 3.3 Empfehlung

**Variante A (ST-9).** Der Helper übersetzt die Compose-Teilmenge selbst in Engine-API-Aufrufe und nutzt dafür den bestehenden Prüfkern aus `dockeredit` (`Validate`, `checkSpec` mit Baseline, `Build`, Journal und Rollback). Nur so greift die Policy nachweisbar genauso streng wie beim Einzelcontainer. Variante B bringt eine Parser-Differenz zwischen Prüfung und Ausführung mit sich und führt ein großes, versionsabhängiges Programm als root aus, das selbst weitere Programme startet. Damit wird es faktisch zu einem generischen Interpreter, den die Standards ausschließen. Die Kosten von A, also Reihenfolge, Aliase und Labels selbst umzusetzen, sind überschaubar und mit der Fake-Engine vollständig testbar. Dass `docker compose up` auf der Konsole Dockpit-Stacks neu anlegt, ist eine bewusste und dokumentierte Einschränkung.

## 4. Compose-Teilmenge (b)

Quelle der Bedeutung: Compose Specification (`compose-spec/compose-spec`, Abschnitte 02-model, 04-version-and-name, 05-services, 06-networks, 07-volumes, 12-interpolation) und `docker/compose` `pkg/api/labels.go`, abgerufen über Context7 am 2026-11-28. Die Teilmenge bildet eine **echte Teilmenge** der Compose Specification. Jede Datei, die Dockpit annimmt, ist auch für `docker compose config` gültig (Test ST-T-14).

### 4.1 Top-Level-Schlüssel

| Schlüssel | Regel |
|---|---|
| `services` | Pflicht, Mapping mit 1–16 Einträgen (`service_limit`) |
| `networks` | optional, ≤ 8 Einträge, §4.4 |
| `volumes` | optional, ≤ 32 Einträge, §4.5 |
| `name` | optional. Ist es gesetzt, muss es byte-genau dem Stack-Namen entsprechen, sonst `project_name_mismatch` |
| `version` | wird angenommen und ignoriert, Hinweis `version_obsolete` (Compose behandelt den Schlüssel ebenso als veraltet) |
| `x-*` | Erweiterungsfelder für wiederverwendbare YAML-Werte, ohne eigene Engine-Wirkung |
| `include`, `secrets`, `configs`, `models` und alle anderen | `key_unsupported` |

### 4.2 Dienst-Schlüssel (Allowlist) und Abbildung auf `EditSpec`

Dienstname: `^[a-z0-9][a-z0-9_-]{0,27}$` (`service_name_invalid`). Der Containername lautet `<stack>-<dienst>-1` (Compose-v2-Schema), höchstens 63 Zeichen. Das garantiert die Längengrenze aus Stack-Name (§6.1) und Dienstname.

| Compose-Schlüssel | Form | `EditSpec`-Feld / Regel |
|---|---|---|
| `image` | String, **Pflicht** (`required_missing`) | `image`, Grammatik Edit-Spec §4. Image muss lokal vorhanden sein (§11.1) |
| `container_name` | String | `name`. Regel Edit-Spec §4, `name_reserved` (`-dockpit-bak-`), eindeutig im Stack (`container_name_duplicate`). Ohne Angabe: `<stack>-<dienst>-1` |
| `command`, `entrypoint` | Liste von Strings. String-Form nur nach **ST-21** (SA-13): Sie muss `^[^ ]+( [^ ]+)*$` erfüllen, also Wörter mit genau einem Leerzeichen dazwischen, ohne führende oder abschließende Leerzeichen. Andere Whitespace-Zeichen (Tab, Zeilenumbruch, alle Unicode-Leerzeichen) sind ausgeschlossen, ebenso die Shell-Metazeichen `"`, `'`, `\`, `$`, `` ` ``, `;`, `&`, `\|`, `<`, `>`, `(`, `)`, `{`, `}`, `*`, `?`, `[`, `]`, `~`, `#`, `!` und `=`. Die Trennung erfolgt an den Leerzeichen. Sonst `command_string_unsupported`. Grund: Eine Shell-Wort-Zerlegung könnte von Compose abweichen | `command`, `entrypoint` |
| `working_dir`, `user`, `hostname` | String | gleichnamige Felder |
| `environment` | Mapping oder Liste `KEY=VALUE`, getrennt am **ersten** `=` (SA-5). Skalare Werte (String, Zahl, Bool) als **Quelltext** übernommen (`PUID: 1000` → `"1000"`). `KEY` ohne `=` bzw. Wert `null` (Durchreichen aus der Umgebung des Helpers) → `env_passthrough_unsupported`. Doppelter Name exakt verglichen, auch in der Listenform → `env_duplicate` | `env` |
| `labels` | Mapping oder Liste `key=value`, getrennt am ersten `=` | `labels`. `label_reserved` (`com.docker.`, `io.dockpit.`) und `label_privileged` wie Edit-Spec §4. Doppelte Schlüssel, auch in der Listenform → `label_duplicate`: exakt verglichen, bei privilegiert wirkenden und reservierten Präfixen zusätzlich ohne Rücksicht auf Groß- und Kleinschreibung (z. B. `Traefik.enable` neben `traefik.enable`) (SA-5) |
| `ports` | Kurz: `[HOST_IP:][HOST_PORT:]CONTAINER_PORT[/PROTO]`, IPv6 in `[…]`, keine Bereiche. Lang: `target`, `published`, `host_ip`, `protocol`; `mode` nur `ingress` oder fehlend; `name`, `app_protocol` → `key_unsupported` | `ports` |
| `networks` | Liste von Schlüsseln oder Mapping mit `aliases`, `ipv4_address`, `ipv6_address`, `mac_address` | `network.mode=custom`, `network.networks` (§4.4) |
| `network_mode` | `bridge`, `none`, `host` | `network.mode`; `host` nur mit `allowHostNetwork`. `service:*`, `container:*` → `network_mode_unsupported` |
| `volumes` | Kurz `QUELLE:ZIEL[:ro\|rw]`; Lang mit `type` (`bind`, `volume`, `tmpfs`), `source`, `target`, `read_only`, `bind.propagation` (nur `rprivate`), `bind.create_host_path` (nur `false`), `tmpfs.size`, `tmpfs.mode` | `mounts`, Regeln Edit-Spec §5.2. Quelle absolut → `bind`; Quelle ist Schlüssel aus `volumes:` → `volume`; relativ, `~` → `bind_relative`; nicht deklariertes Volume → `volume_unknown`; nur Ziel (anonym) → `anonymous_volume_unsupported`; Modi `z`, `Z` (SELinux-Umetikettierung von Host-Dateien), `nocopy`, `volume.subpath` → `key_unsupported` |
| `tmpfs` | String oder Liste absoluter Pfade | `mounts` mit `type=tmpfs` |
| `devices` | Kurz `HOST:CONTAINER[:r\|w\|rw]`, Host gleich Container | `devices`, `allowDevices` (Edit-Spec §5.1), `m` verboten |
| `restart` | `no`, `always`, `unless-stopped`, `on-failure[:N]` | `restartPolicy` |
| `mem_limit`, `mem_reservation`, `memswap_limit`, `cpus`, `cpu_shares`, `cpuset`, `pids_limit`, `shm_size` | Zahlen nach **ST-22** (SA-4, §5 Stufe 5): Größen `^[0-9]{1,13}(b\|k\|kb\|m\|mb\|g\|gb)?$` (Einheit ohne Rücksicht auf Groß- und Kleinschreibung); `cpus` nur `^[0-9]{1,3}(\.[0-9]{1,9})?$`; `memswap_limit` zusätzlich `-1` | `resources.*`, `shmSizeBytes` |
| `deploy` | nur `resources.limits.cpus`, `resources.limits.memory`, `resources.limits.pids`, `resources.reservations.memory`, `replicas: 1`. Alles andere, auch `replicas ≠ 1`, `devices`, `placement` → `key_unsupported` | `resources.*`. Doppelt mit `mem_limit` usw. → `value_conflict` |
| `logging` | `driver` (`json-file`, `local`, `none`), `options` nur `max-size`, `max-file` | `logging` |
| `healthcheck` | `test` (String → `["CMD-SHELL", s]`, Liste mit `NONE`/`CMD`/`CMD-SHELL`), `interval`, `timeout`, `start_period`, `start_interval`, `retries`, `disable` | `healthcheck` |
| `stop_signal`, `stop_grace_period` | Signal; Dauer nach ST-22 (höchstens 4 Bestandteile) | `stopSignal`, `stopTimeoutSeconds` (aufgerundet, 0–300) |
| `init`, `read_only`, `tty`, `stdin_open` | Bool (`true`/`false`, kein `yes`) | gleichnamige Felder |
| `cap_add`, `cap_drop` | Liste | Edit-Spec §5.1 |
| `security_opt` | nur `no-new-privileges[:true]` | `securityOpt` |
| `privileged` | nur `false` | `true` → `privileged_forbidden` (hart) |
| `extra_hosts` | Liste `host:ip` bzw. `host=ip` (Trennung am ersten `:` bzw. `=`), Mapping; `host-gateway`. Doppelter Host (ohne Rücksicht auf Groß- und Kleinschreibung, wie DNS) → `extra_host_duplicate` (SA-5) | `extraHosts` |
| `dns`, `dns_search`, `dns_opt` | String oder Liste | `dns`, `dnsSearch`, `dnsOptions` |
| `ulimits` | nur `nofile`, `nproc`; Zahl oder `{soft, hard}` | `ulimits` |
| `group_add` | Liste | `groupAdd` |
| `depends_on` | §4.3 | Reihenfolge, nicht im `EditSpec` |
| `pull_policy` | `missing`, `if_not_present`, `never` (alle: Image muss lokal sein) | – ; `always`, `build`, `daily`, `weekly`, `every_*` → `pull_policy_unsupported` |
| **alle anderen**, ausdrücklich auch `build`, `extends`, `secrets`, `configs`, `links`, `external_links`, `volumes_from`, `pid`, `ipc`, `uts`, `userns_mode`, `cgroup`, `cgroup_parent`, `sysctls`, `runtime`, `isolation`, `oom_kill_disable`, `oom_score_adj`, `device_cgroup_rules`, `gpus`, `storage_opt`, `annotations`, `platform`, `scale`, `expose`, `domainname`, `mac_address` (Dienst-Ebene), `blkio_config`, `mem_swappiness`, `label_file`, `attach`, `develop`, `provider`, `models`, `use_api_socket`, `post_start`, `pre_stop`, `pre_start`, `credential_spec` | `key_unsupported` mit Pfad. Bei `build`, `use_api_socket`, `provider`, `post_start`, `pre_stop`, `pre_start` zusätzlich ein eigener Hinweistext, warum Dockpit sie nie unterstützt |

**Hinweise:**

- Die Übersetzung erzeugt ein `EditSpec` **ohne** Systemlabels. Compose- und Dockpit-Labels kommen erst in `BuildStack` (§7.2) hinzu, nach allen Prüfungen.
- Netzwerk-Aliase (**ST-23**, SA-15): Jeder Dienst erhält den Alias `<dienst>` **nur in Projektnetzwerken** (`<stack>_<schlüssel>`), wie bei Compose, damit Dienste sich über den Namen erreichen. In `external`-Netzwerken setzt der Helper **nie** einen Alias, damit ein Stack in einem geteilten Netzwerk keine fremden Namen wie `db` überdecken kann. Dort gelten nur die ausdrücklich im YAML angegebenen `aliases`. Der erzeugte Alias erfüllt die Dienstnamen-Regel. Eigene `aliases` aus dem YAML unterliegen der Hostname-Regel aus Edit-Spec §4. Die Vorschau zeigt die Aliase je Dienst und Netzwerk (§10.2).
- Ohne `networks` und `network_mode` tritt ein Dienst dem Projektnetzwerk `<stack>_default` bei (Compose-Verhalten). Dockpit legt es nur an, wenn mindestens ein Dienst es nutzt.

### 4.2.1 Projektkontext und Profile

`prepare` ergänzt einen vom Administrator angegebenen absoluten
Projektordner und hochgeladene Env-Dateiinhalte. Relative Bind-Quellen
werden mit Linux-Pfadregeln aufgelöst und danach durch dieselbe
Bind-Policy wie absolute Quellen geprüft. `prepare` berührt das
Hostdateisystem nicht, der Helper liest dafür keine Hostdateien. Das gilt
nur für `prepare`: Der Import erkannter Compose-Projekte liest `env_file`
vom Host (§7.5.1). `env_file` wird in der Langform mit `path` und `format: raw`
unterstützt. Spätere Dateien überschreiben frühere Werte, explizite
`environment`-Einträge überschreiben die Dateiinhalte. Die normalisierte
Datei enthält diese Werte und wird wie ein vertraulicher Entwurf behandelt.

`profiles` enthält die Profilnamen eines Dienstes. Ohne Auswahl plant die
Vorschau ausschließlich Dienste ohne Profil. Ausgewählte Profile werden an
die Vorschau und Bestätigung gebunden und erst durch Apply bereitgestellt.
Abhängigkeiten auf inaktive Dienste blockieren die Vorschau. Inaktive
Dienste und ihre bestehenden Ressourcen werden erhalten.

### 4.3 `depends_on`

- Kurzform (Liste) = `condition: service_started`.
- Langform: `condition` ∈ {`service_started`, `service_healthy`}; `service_completed_successfully` → `depends_on_condition_unsupported`; `required` nur `true` oder fehlend; `restart` nur `false` oder fehlend.
- Unbekannter Dienst → `depends_on_unknown`, Selbstbezug oder Zyklus → `depends_on_cycle` (Pfad des ersten Dienstes im Zyklus).
- `service_healthy` verlangt beim Ziel einen Healthcheck (aus dem YAML oder dem Image, Prüfung in der Vorschau), sonst `depends_on_requires_healthcheck`.
- Die Reihenfolge ist eine stabile topologische Sortierung (bei gleichem Rang alphabetisch). Die Vorschau zeigt sie als `order`.

### 4.4 Netzwerke (`networks:` oben)

Phase D legt **Projektnetzwerke** an oder nutzt **bestehende** (`external`). Die allgemeine Netzwerkverwaltung folgt in Phase F. Das Anlegen ist eine **neue Fähigkeit** (ST-3, SA-1) mit den Regeln aus ST-20.

**Schlüssel (ST-24, SA-2):** Netzwerk- und Volume-Schlüssel erfüllen `^[a-z0-9][a-z0-9_.-]{0,31}$` (`network_key_invalid` bzw. `volume_key_invalid`). Der zusammengesetzte Name `<stack>_<schlüssel>` muss zusätzlich `reNetworkName` (`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`) bzw. für Volumes `reVolumeName` (`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`, `dockeredit/spec.go`) erfüllen. Dieselbe Prüfung gilt für `name` bei `external` mit den Regexen `reNetworkName` bzw. `reVolumeName`. Unicode-Zeichen, Leerzeichen sowie führende Punkte oder Bindestriche werden damit abgelehnt.

| Schlüssel | Regel |
|---|---|
| `external: true` | Netzwerk muss existieren, Regeln Edit-Spec §4 (`network.networks`), sonst `network_external_missing`. `name` erlaubt (tatsächlicher Name, ST-24) |
| `name` | nur zusammen mit `external: true`, sonst `key_unsupported` (Phase D benennt eigene Ressourcen immer `<stack>_<schlüssel>`) |
| `driver` | nur `bridge` oder fehlend (`network_driver_unsupported`; macvlan/ipvlan brauchen ein Host-Interface als Option, Phase F) |
| `internal`, `enable_ipv6` | Bool |
| `ipam.config[]` | ≤ 2 Einträge (höchstens einer je Adressfamilie) mit `subnet`, `gateway`, `ip_range` nach ST-20. `ipam.driver` nur `default`; `aux_addresses`, `ipam.options` → `key_unsupported` |
| `labels` | wie Dienst-Labels (reservierte Präfixe verboten) |
| `driver_opts`, `attachable` und alle anderen | `key_unsupported` |

**ST-20 Subnetze projekteigener Netzwerke (SA-1):**

1. **Form:** `subnet` besteht `netip.ParsePrefix` und ist bereits maskiert (`p == p.Masked()`, sonst `invalid_value`).
2. **IPv4:** nur RFC 1918 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), Präfixlänge /16 bis /29, sonst `network_subnet_not_private` bzw. `invalid_value`.
3. **IPv6:** nur ULA `fc00::/7`, Präfixlänge /48 bis /64. Ein globales Subnetz (GUA) oder `enable_ipv6: true` mit einem IPv6-Subnetz außerhalb von `fc00::/7` → `network_subnet_not_private`. `enable_ipv6: true` ohne IPv6-Eintrag in `ipam.config` → `network_ipv6_requires_subnet`. Sonst würde Docker aus seinem Standard-Pool zuteilen, und dieser Pool kann vom Admin auf GUA gesetzt sein (`default-address-pools`).
4. **Gateway und Bereich:** `gateway` liegt im Subnetz und ist weder Netzadresse noch (IPv4) Broadcast-Adresse. `ip_range` ist ein maskiertes Präfix innerhalb des Subnetzes. Sonst `invalid_value`.
5. **Keine Überschneidung mit dem Host:** Der Helper liest per Netlink (`AF_NETLINK`, in der Unit bereits erlaubt, Edit-Spec §4 `macvlan`) alle Adressen (`RTM_GETADDR`) und alle Routen aller Tabellen (`RTM_GETROUTE`, ohne Default-Routen `0.0.0.0/0` und `::/0`, ohne Routen von Docker-Bridges, die bereits über bestehende Docker-Netzwerke erfasst sind). Überschneidet sich das Subnetz mit einer Adresse oder Route → `network_subnet_host_overlap`. **Routen der Typen `blackhole`, `unreachable` und `prohibit`** (`RTN_BLACKHOLE`, `RTN_UNREACHABLE`, `RTN_PROHIBIT`) zählen ausdrücklich als Überschneidung (SA-1.1), denn der Admin hat das Präfix damit bewusst belegt. Kann Netlink nicht gelesen werden → `stack_unsupported` (fail closed).
6. **Keine Überschneidung mit Docker:** mit den IPAM-Subnetzen **aller** bestehenden Docker-Netzwerke, nicht nur denen des Stacks (ungefiltertes `GET /networks`, §7.1) → `network_subnet_overlap`. Ein nicht parsebares Subnetz in dieser Liste → `stack_unsupported` (fail closed, es könnte eine Überschneidung verdecken).
7. **Keine Überschneidung im Stack:** zwei Netzwerke desselben Stacks → `network_subnet_overlap`.
8. **Ohne `ipam.config`:** Docker teilt ein Subnetz aus seinem Pool zu, und dieses Subnetz ist erst nach dem Anlegen bekannt. Der Job liest das zugeteilte Subnetz unmittelbar nach `POST /networks/create` per `GET /networks/{id}` und prüft Regeln 2, 3, 5, 6 und 7 nachträglich. Regel 7 betrifft zwei Projektnetzwerke ohne `ipam`, deren zugeteilte Subnetze sich überschneiden, verglichen mit allen in diesem Job bereits angelegten Netzwerken. Bei einem Verstoß entfernt er das gerade angelegte Netzwerk sofort (Bedingungen aus §11.4, ST-29) und rollt zurück. Status und Audit tragen den **tatsächlichen** Code der verletzten Regel (SA-1.2): `network_subnet_not_private` (Regeln 2, 3), `network_subnet_host_overlap` (Regel 5) oder `network_subnet_overlap` (Regeln 6, 7).
9. **Digest und erneute Prüfung:** Ein SHA-256 über die sortierten, kanonisierten Präfixe der Adressen und Routen des Hosts geht in den Plan-Digest ein (`hostNetHash`). Nicht eingerechnet werden Werte, die sich ohne Bedeutung für Überschneidungen ändern: temporäre IPv6-Adressen (`IFA_F_TEMPORARY`), Link-Local-Präfixe (`169.254.0.0/16`, `fe80::/10`), Routen mit `RTM_F_CLONED` (IPv6-Exceptions und Routen-Cache), Multicast-Routen (`ff00::/8`, `224.0.0.0/4`, Typ `RTN_MULTICAST`), Lebensdauern, Metriken und Interface-Indizes. Doppelte Einträge (dasselbe Präfix aus mehreren Tabellen oder Interfaces) werden vor dem Hashen entfernt (SA-1.1). So bleibt der Digest stabil gegenüber Privacy-Adressen (SA-11). Für die Prüfung in Regel 5 gelten dieselben Ausschlüsse, außer dass `blackhole`/`unreachable`/`prohibit` immer zählen. **Unmittelbar vor jedem `POST /networks/create`** liest der Job Adressen und Routen erneut und prüft Regeln 5–7. Eine Abweichung des Hashes allein ist kein Fehler (Leases ändern sich), wohl aber ein neuer Verstoß → Rollback.

Hinweis: Regel 9 macht den Plan-Digest nicht instabil, weil `hostNetHash` in `apply` (§11.2 Schritt 3) neu berechnet und verglichen wird. Weicht er ab, folgt `409 conflict`, und der Nutzer lädt die Vorschau neu. Das ist gewollt: Ändern sich Adressen oder Routen des Hosts zwischen Vorschau und Bestätigung, soll der Nutzer die Vorschau sehen, die zum aktuellen Netz passt.

**Bestehende Projektnetzwerke (fail closed, Nachtrag 2026-11-29, Elena F1–F4 aus D3).** Ein Projektnetzwerk `<stack>_<schlüssel>`, das schon existiert, wird nur weiterverwendet, wenn alle drei Stufen bestehen. Geprüft wird in dieser Reihenfolge, der erste Verstoß beendet die Prüfung des Netzwerks:

1. **Identität → sonst `network_name_conflict`:** Die Systemlabels haben exakt die Werte `com.docker.compose.project=<stack>`, `com.docker.compose.network=<schlüssel>` und `io.dockpit.stack=<stack>` (byte-gleicher Vergleich). Es gibt kein Swarm-Label (`com.docker.swarm.*`, `com.docker.stack.namespace`), und `Id` erfüllt `^[a-f0-9]{64}$`. Weitere reservierte Labels (z. B. `io.dockpit.edit.job` des anlegenden Jobs, §7.1) werden **toleriert** und gehen nicht in den Vergleich ein. Sonst wäre ein von Dockpit selbst angelegtes Netzwerk nie wiederverwendbar.
2. **Konfiguration → sonst `network_config_changed`:** `Driver=bridge`, `Scope=local`, `internal` und `enable_ipv6` wie im YAML, **IPAM-Treiber leer oder `default`**, Nutzerlabels (alle Labels ohne reservierte Präfixe) exakt gleich den YAML-Labels, `Options` leer oder nur `com.docker.network.bridge.name`, Subnetze gleich den deklarierten (ohne `ipam.config` gilt jedes von Docker zugeteilte Subnetz als passend).
3. **Subnetze → sonst Code der Regel:** Die vorhandenen Subnetze erfüllen ST-20 Regeln 1–3, auch wenn sie von Docker zugeteilt wurden.

Ein bestehendes Projektnetzwerk wird gegen Regeln 5 und 6 nicht erneut geprüft (es ist selbst Teil der Docker-Liste), nimmt aber als Vergleich an Regel 7 für neu anzulegende Netzwerke teil. Ein geändertes Projektnetzwerk wird in Phase D **nicht** neu angelegt (Ersatz trennt alle Container, Phase E).

**`external`:** Projektschlüssel (`driver`, `internal`, `enable_ipv6`, `ipam`, `labels`) neben `external: true` → `key_unsupported` (Parser; der Helper prüft das als zweite Schicht erneut). Das Netzwerk muss die Regeln aus Edit-Spec §4 (`NetworkEditable`) erfüllen, sonst `network_unsupported`.

**Doppelte Engine-Namen (fail closed):** Bilden zwei Schlüssel auf denselben Engine-Namen ab, etwa `default` und ein `external`-Netzwerk mit `name: <stack>_default` oder zwei `external`-Einträge mit gleichem `name`, ist der Plan mehrdeutig. Der in sortierter Reihenfolge zweite Schlüssel ergibt `network_name_conflict` (Pfad `networks.<schlüssel>`) und wird nicht weiter geplant.

### 4.5 Volumes (`volumes:` oben)

| Schlüssel | Regel |
|---|---|
| `external: true` | Volume muss existieren, `Driver=local`, Optionen leer oder `type=none,o=bind,device=…` mit vollen Bind-Regeln (Edit-Spec §5.2), sonst `volume_external_missing` bzw. `volume_driver_unsupported`. `name` erlaubt (ST-24). Schlüssel nach ST-24 |
| `name` | nur mit `external: true` (sonst `key_unsupported`); ohne `name` ist der Engine-Name bei `external` der Schlüssel |
| `driver` | nur `local` oder fehlend, sonst `key_unsupported` |
| `labels` | wie Dienst-Labels; neben `external: true` → `key_unsupported` (Parser), im Helper als zweite Schicht `invalid_value` |
| `driver_opts` und alle anderen | `key_unsupported` |

Projekt-Volumes heißen `<stack>_<schlüssel>`. Existiert eines bereits, wird es nur weiterverwendet, wenn (Nachtrag 2026-11-29, Elena F1–F4 aus D3, fail closed):

- die Systemlabels exakt die Werte `com.docker.compose.project=<stack>`, `com.docker.compose.volume=<schlüssel>` und `io.dockpit.stack=<stack>` haben, kein Swarm-Label vorhanden ist (wie §4.4),
- `Driver=local` gilt und `Options` leer ist,
- die Nutzerlabels (ohne reservierte Präfixe) exakt den YAML-Labels entsprechen.

Jeder Verstoß ergibt `volume_name_conflict`. Anders als bei Netzwerken gibt es keinen eigenen Code für geänderte Konfiguration: Ein Volume lässt sich nicht ohne Datenverlust ersetzen, abweichende Labels sind daher ein Konflikt. Fehlende Projekt-Volumes legt der Job **vorab ausdrücklich** an (§11.3), damit sie die Labels tragen. Implizites Anlegen durch `containers/create` würde sie ohne Labels erzeugen.

**Doppelte Volume-Namen (fail closed, Nachtrag 2026-11-29):** Bilden zwei Top-Level-Schlüssel auf denselben Engine-Namen ab, etwa `data` und ein `external`-Volume mit `name: <stack>_data` oder zwei `external`-Einträge mit gleichem `name`, ergibt der in sortierter Reihenfolge zweite Schlüssel `volume_name_conflict` (Pfad `volumes.<schlüssel>`, Antwort `422 stack_invalid`) und wird nicht weiter geplant. Sonst könnte derselbe Engine-Name zugleich als Projekt- und als externes Volume mit unterschiedlichen Regeln gelten.

### 4.6 Interpolation, `.env`, `extends`, `include`

- **ST-10 Keine Interpolation in Phase D** (Nutzerentscheidung U4). Ein `$`, gefolgt von `{` oder `[A-Za-z_]`, in irgendeinem Wert **und in jedem Mapping-Schlüssel** (SA-14, z. B. ein Label- oder Env-Name `${X}`) ergibt `interpolation_unsupported` (Pfad, Zeile, Spalte). `$$` wird wie bei Compose zu einem `$` (Compose Spec §12: „`$$` … literal dollar sign“). Ein einzelnes `$` vor einem anderen Zeichen bleibt erhalten. Begründung: Mögliche Quellen wären die Umgebung des Helpers (root, Leck) oder eine `.env`-Datei, die eine eigene Ablage, Rechte und Prüfung bräuchte. Stack-Variablen über die Oberfläche kommen in einer späteren Phase mit eigener Ablage für Geheimnisse (U4).
- **Keine `.env`-Datei.** Im Stack-Verzeichnis liest der Helper nur seine eigenen Dateien (§6.2). `env_file` gibt es nur in der Langform mit `format: raw` und nur beim Übernehmen eines Projekts: bei `prepare` als hochgeladener Inhalt (§4.2.1), beim Import erkannter Compose-Projekte aus dem Projektordner auf dem Host (§7.5.1). Die Werte werden in den Entwurf eingefroren. Gespeicherte Entwürfe, Vorschau und Apply lesen nie eine `env_file`.
- `extends`, `include` → `key_unsupported`. Sie würden weitere Dateien laden.

## 5. YAML-Härtung (ST-11)

Reihenfolge im Parser `stackspec.Parse(raw []byte) (*Stack, []Finding)`. Die erste Stufe, die Befunde liefert, beendet die Verarbeitung, wenn sie strukturell ist (1–3). Ab Stufe 4 werden alle Befunde gesammelt (höchstens 200, danach `findings_truncated`).

1. **Bytes:** ≤ 256 KiB (`yaml_too_large`), gültiges UTF-8 (`yaml_encoding`), keine Steuerzeichen außer `\t`, `\n` und `\r` unmittelbar vor `\n`; Zeile ≤ 8 KiB. Leere Datei → `yaml_empty`.
   **ST-25 Unsichtbare und täuschende Zeichen (SA-3):** In der **ganzen Datei**, also auch in Kommentaren, Schlüsseln und Werten, ergeben diese Codepunkte `yaml_encoding` mit Zeile und Spalte des ersten Vorkommens:
   - C1-Steuerzeichen U+0080–U+009F
   - Zeilen- und Absatztrenner U+2028, U+2029
   - Nullbreite- und Richtungszeichen U+200B–U+200F, U+202A–U+202E, U+2060–U+2064, U+2066–U+2069
   - U+FEFF (BOM) an jeder Stelle, auch am Dateianfang

   Grund: Diese Zeichen machen Text in der Textarea anders lesbar, als er geparst wird (Trojan-Source-Muster), oder YAML-Parser behandeln sie als Zeilenumbruch.
2. **Vorab-Verschachtelung:** Ein linearer Scan zählt offene `[`/`{` außerhalb von Anführungszeichen und Kommentaren. Bei mehr als 32 folgt `yaml_too_deep`, bevor der Parser läuft. Das ist nur eine **billige Vorabprüfung** (SA-8). Maßgeblich ist der iterative Walker in Stufe 4. Die gepinnte Bibliothek begrenzt intern zusätzlich: In `go.yaml.in/yaml/v3` v3.0.6 gilt `scannerc.go` `max_flow_level = 10000` und `max_indents = 10000` („exceeded max depth of 10000“; im Quelltext bestätigt am 2026-11-28). Bei jedem Versionswechsel ist das erneut zu prüfen (Test, der die Fehlermeldung bei 10 001 Ebenen erwartet).
3. **Parsen** mit `yaml.NewDecoder` in einen `yaml.Node` (nie direkt in Go-Strukturen oder `map[any]any`). Genau **ein** Dokument: Ein zweiter `Decode` muss `io.EOF` liefern, sonst `yaml_multi_document`. Syntaxfehler → `yaml_syntax` mit Zeile (aus der Fehlermeldung von yaml/v3, nur die Zeilennummer, nie der Rohtext an Clients).
   **ST-26 Robustheit (SA-8):**
   - Jeder Parse-Pfad läuft hinter einem **helperweiten Semaphor mit 2 Plätzen**. Parse-Pfade sind genau `save`, `validate`, `preview` und der synchrone Prüfschritt von `apply` (§11.2). Der asynchrone Apply-Job, die Recovery, `discard`, `list` und `status` parsen **nicht**: Der Job arbeitet nur auf dem geprüften Plan, die Recovery nur auf dem Journal (SA-8.1). Ist der Semaphor belegt, wartet der Aufruf höchstens 2 s, danach folgt `429 rate_limited` mit `Retry-After: 2`.
   - **`apply` belegt seinen Platz vor dem Verbrauch der Nonce (SA-8.1, Entscheidung Lars):** direkt nach der Erhöhung (§11.2 Schritt 0a), gehalten bis zum Ende von Schritt 3. Ist kein Platz frei, antwortet `apply` mit `429 rate_limited`, und die Nonce bleibt **unverbraucht**, sodass der Nutzer ohne neue Vorschau erneut bestätigen kann. Einen eigenen, reservierten Platz für `apply` gibt es nicht. Begründung:
     - Mit einem dritten Platz stiege die Speicherspitze beim Parsen auf drei Eingaben (3 × 64 MiB nach dem Regressionstest).
     - Die Nonce bleibt bei Überlast erhalten. Damit fällt der Hauptnachteil weg, den ein reservierter Platz beheben soll.
     - Den Semaphor können nur erhöhte Admins füllen, und das auch nur im Rahmen der Rate-Limits von `save`, `validate` und `preview`. Eine Blockade von `apply` ist also kein Angriff von außen, sondern höchstens eine kurze Wartezeit unter Admins.
   - `stackspec.Parse` fängt Panics mit `recover()` ab und meldet `yaml_syntax` ohne Position. Der Stacktrace kommt nur ins Helper-Log.
   - Geparst wird **nie unter `jobs.run`**. Einzige Ausnahme ist der synchrone Prüfschritt von `apply` (§11.2 Schritt 3), der `jobs.run` ab Schritt 2 bereits hält. Der danach gestartete Job parst nicht mehr.
   - Regressionstest über den gesamten Fuzz-Korpus: Eine Eingabe mit 256 KiB wird in ≤ 200 ms und mit ≤ 64 MiB Allokation verarbeitet (`testing.AllocsPerRun` bzw. `runtime.MemStats`).
4. **Knotenprüfung** (eigener Walker über `yaml.Node`, iterativ mit expliziter Tiefe):
   - Tiefe ≤ 32 (`yaml_too_deep`), Knoten ≤ 20 000 (`yaml_too_many_nodes`), Einträge je Mapping/Liste ≤ 1024, Skalar ≤ 32 KiB.
   - **Anker und Aliase:** werden vor der Schemaübersetzung mit Zyklenerkennung aufgelöst. Die Expansion ist auf 20 000 Knoten, Tiefe 32 und 256 KiB Skalarinhalt begrenzt. Zyklische oder unauflösbare Verweise ergeben `yaml_alias`.
   - **Merge-Keys:** `<<` übernimmt eine Zuordnung oder eine Liste von Zuordnungen. Explizite Schlüssel haben Vorrang. Bei mehreren Quellen gewinnt die erste Zuordnung. Ungültige Merge-Werte ergeben `yaml_merge_key`. Doppelte explizite Schlüssel bleiben unzulässig.
   - **Tags:** jeder Knoten mit ausdrücklichem Tag (`Style & yaml.TaggedStyle`, etwa `!!binary`, `!!str`, `!reset`, `!override`, eigene Tags) → `yaml_tag`. Erlaubt sind nur die aufgelösten Standard-Tags `!!str`, `!!int`, `!!float`, `!!bool`, `!!null`, `!!map`, `!!seq`.
   - **Schlüssel:** nur einfache Skalare mit Tag `!!str` (kein `? `-Komplexschlüssel, kein `null`, keine Zahl als Schlüssel außer als Quelltext bei Labels/Env, dort als String) → `yaml_complex_key`. **Doppelte Schlüssel** auf jeder Ebene → `yaml_duplicate_key` mit beiden Zeilen. Verglichen wird der **dekodierte** String (`node.Value`), unabhängig vom Quoting: `a`, `"a"`, `'a'` und `"\x61"` sind gleich (SA-5). Der Vergleich ist exakt (YAML-Schlüssel sind schreibungsabhängig). Die zusätzlichen Regeln für Listenformen (Labels, Env, `extra_hosts`) stehen in §4.2.
5. **ST-22 Zahlen und Typen (SA-4):**
   - Bool nur `true`/`false` (yaml/v3 löst wie YAML 1.2 auf; `yes`, `on` sind Strings und ergeben bei Bool-Feldern `type_invalid`).
   - **Zahlen werden nie über die Auflösung von yaml/v3 gelesen**, sondern nur aus `node.Value` mit einer strengen Dezimal-Regex je Feld: Ganzzahlen `^[0-9]{1,N}$` (bei erlaubten negativen Werten wie `memswap_limit` genau `^-1$` zusätzlich). Abgelehnt werden `0x…`, `0o…`, `0b…`, führendes `+`, Unterstriche, Exponenten (`1e3`), `.nan`, `.inf`, führende Nullen bei Ganzzahlen außer `0`. Ausnahme Oktalfelder (`tmpfs.mode`): `^[0-7]{1,4}$`, als Oktalzahl gelesen. Verstoß → `invalid_value`.
   - `cpus`: `^[0-9]{1,3}(\.[0-9]{1,9})?$`, umgerechnet in `nanoCpus` als Ganzzahl über Vor- und Nachkommastellen (keine Gleitkommazahl).
   - Größen: Zahl und Einheit getrennt, Multiplikation mit Überlaufprüfung (`math/bits.Mul64` bzw. Vergleich gegen `MaxInt64 / Faktor` vor der Multiplikation). Überlauf → `invalid_value`.
   - Dauern (`interval`, `timeout`, `start_period`, `start_interval`, `stop_grace_period`): `^([0-9]{1,6}(h|m|s|ms|us)){1,4}$`, also **höchstens 4 Bestandteile**. Jeder Bestandteil wird einzeln mit Überlaufprüfung addiert. Die Feldgrenze (z. B. 1 h bei Healthcheck, 300 s bei `stop_grace_period`) wird während des Addierens geprüft, **vor** der Umrechnung in `time.Duration`. Kein `time.ParseDuration` auf dem Rohtext.
   - Für String-Felder werden Skalare mit `!!int`/`!!float`/`!!bool` als **Quelltext** (`node.Value`) übernommen, nie über die Go-Zahl (kein `1.10` → `1.1`).
   - Ergebnis jeder Umrechnung ist ≥ 0 (außer dem ausdrücklichen `-1`). Die Fuzz-Ziele `FuzzSize`/`FuzzDuration` prüfen genau das.
6. **Allowlist** §4 mit Pfaden wie `services.web.ports[0]`.
7. **Duplikate in Listenformen** (`environment`, `labels`, `extra_hosts`; §4.2, SA-5) und im ganzen Dienst: Kurz- und Langform derselben Einstellung (z. B. `mem_limit` und `deploy.resources.limits.memory`) → `value_conflict`.

Hinweis: Compose selbst parst mit yaml/v3. Dieselbe Bibliothek mindert Unterschiede in der Auflösung von Skalaren (etwa `22:22` als String, nicht wie bei YAML 1.1 als Sexagesimalzahl).

**Befund-Format** (für `validate`, `preview`, `save`): `{code, path, line, column, service?}`. Werte aus dem YAML erscheinen **nie** in Befunden (nur Pfad und Position), damit Geheimnisse aus `environment` nicht in Antworten, Logs oder Audit gelangen.

**ST-27 Pfade in Befunden (SA-9):** `path` ≤ 256 Zeichen. Er besteht aus festen Bestandteilen (`services`, `ports`, `environment` …) und Segmenten aus dem YAML. Ein Segment aus dem YAML wird nur übernommen, wenn es seine Regel erfüllt: allgemein `^[A-Za-z0-9_.-]{1,64}$`, bei Label-Schlüsseln `reLabelKey`, bei Env-Namen `reEnvName` (`dockeredit/spec.go`), jeweils zusätzlich höchstens 64 Zeichen. Sonst wird es durch `[#n]` ersetzt (0-basiert). Für `n` gilt (D3F-3, Elena 2026-11-29): Beim Parsen des YAML ist `n` die Position im Mapping. Bei Mapping-Schlüsseln, die als Go-Map ankommen (Labels von Diensten, Netzwerken und Volumes in den Befunden aus `dockeredit`), ist `n` die Position in den nach Bytes sortierten Schlüsseln. Bei Listen ist `n` der echte Index. Listeneinträge erscheinen **immer** per Index (`environment[3]`), nie mit ihrem Inhalt, weil `KEY=VALUE` in der Listenform den Wert enthält.

**Ausnahme: geprüfte Listenschlüssel (D3F-4, Elena 2026-11-29).** Befunde aus `dockeredit` nennen Listeneinträge über ihren Schlüssel: `mounts[<target>]`, `devices[<path>]`, `extraHosts[<host>]`, ebenso `network.networks[<name>]`, `capAdd`/`capDrop[<cap>]` und `ulimits[<name>]`. Das ist erlaubt. Der Schlüssel ist ein bereits geprüfter Teil ohne Wertanteil: Ziel im Container, Gerätepfad, Hostname, Name. Nie erscheinen Quelle eines Mounts, IP eines `extra_hosts`-Eintrags oder `KEY=VALUE`. Ist der Schlüssel länger als 64 Zeichen, steht `[#n]` mit dem Listenindex (F9). Code: `dockeredit/stack_paths.go` `stackServicePath`, `stackKeySegment`.

Damit kann ein Geheimnis, das als unbekannter Schlüssel oder als Listeneintrag geschrieben wurde, nicht über den Pfad abfließen.

**Abhängigkeit:** `go.yaml.in/yaml/v3`, derzeit v3.0.6 (Modul-Proxy, 2026-11-28), in `go.mod` gepinnt, `go.sum` eingecheckt, `govulncheck ./...` ohne erreichbare Befunde, nur von `internal/stackspec` importiert (ST-2). Lizenz (MIT und Apache-2.0) in `debian/copyright` (§20).

## 6. Stack-Name und Ablage

### 6.1 Name (ST-12)

- `^[a-z0-9][a-z0-9_-]{0,31}$`: Compose-Projektnamensregel (Compose Spec 02-model: „lowercase letters, decimal digits, dashes, and underscores, and must begin with a lowercase letter or decimal digit“), auf 32 Zeichen begrenzt, damit `<stack>-<dienst>-1` ≤ 63 bleibt. Damit erfüllt jeder Stack-Name auch RM-4.
- Nicht erlaubt: Namen, die `-dockpit-bak-` enthalten. Für die Neuanlage ist `new` wegen der Editor-Route `/stacks/new` reserviert (`400 invalid_input`). Bereits vorhandene Stacks mit diesem Namen bleiben per API verwaltbar.
- **Fremdes Compose-Projekt:** Gibt es einen Container, ein Netzwerk oder ein Volume mit `com.docker.compose.project=<name>` **ohne** `io.dockpit.stack=<name>`, ist der Name belegt (`stack_name_foreign`). Geprüft wird beim Anlegen (`save` ohne Basisrevision) und in jeder Vorschau. Die Übernahme erfolgt durch den Import (§7.5). Ist Docker beim Anlegen nicht erreichbar → `503 docker_unavailable` (fail closed).

### 6.2 Layout (ST-13)

```
/var/lib/dockpit-helper/            0700 root:root (StateDirectory, besteht)
  stacks/                           0700, legt der Helper beim Start an (os.Root.Mkdir)
    <name>/                         0700
      compose.yaml                  0600  Entwurf (zuletzt gespeichert)
      deployed.yaml                 0600  zuletzt erfolgreich bereitgestellt (fehlt vor dem ersten Apply)
      applying.yaml                 0600  nur während eines Apply-Jobs (§11.5)
      stack.json                    0600  Metadaten
  edit-journal/stack-<jobId>.json   0600  Journal des Apply-Jobs (§11.5)
```

- **ST-28 `stacks/` selbst (SA-16):** Beim Start prüft der Helper `stacks/` mit `Lstat` über den Root des Zustandsverzeichnisses: Es ist ein Verzeichnis, kein Symlink, gehört `root:root` und hat genau `0700`. Fehlt es, legt der Helper es mit `0700` an und prüft erneut. Jede Abweichung → Stack-Modul aus, alle Stack-Routen `503 stack_unavailable`, Ursache nur im Helper-Log. Die Wurzel wird nie mit `chmod` oder `chown` „repariert“, weil das einen Angriff verdecken würde.
- Zugriff ausschließlich über `os.Root` auf `stacks/` und darin `OpenRoot(<name>)`. Der Name wird **vor** jedem Zugriff gegen die Regex geprüft. Keine Symlinks: Jeder Eintrag wird mit `Lstat` im Root geprüft (reguläre Datei bzw. Verzeichnis, Besitzer root, keine Schreibrechte für Gruppe oder andere), sonst `stack_storage_invalid` für diesen Stack.
- **Atomar schreiben:** temporäre Datei `.tmp-<16 hex>` im selben Verzeichnis, `fsync`, `rename`, `fsync` des Verzeichnisses (wie Journal). **Aufräumen von Temp-Dateien (SA-16):** nur über den Root des jeweiligen Stack-Verzeichnisses, nur Einträge, die `^\.tmp-[0-9a-f]{16}$` erfüllen **und** laut `Lstat` reguläre Dateien sind. Alles andere bleibt liegen und wird gemeldet.
- `stack.json` (strikt dekodiert, Version 1): `version`, `name`, `createdAt`, `createdBy`, `draftRevision`, `draftSavedAt`, `draftSavedBy`, `deployedRevision`, `deployedAt`, `deployedBy`, `lastJobId`, `lastOutcome` und **`deployedServices`** (SA-7): Liste `{service, containerName, configHash (64 hex), imageId (sha256:<64 hex>), image (Referenz)}` der zuletzt bereitgestellten Dienste. Der Eintrag entsteht beim Commit und ist die einzige Grundlage für `list` und `status` (§12). Jedes Feld wird beim Lesen gegen seine Regex geprüft. Höchstens 16 Einträge. Revision = base64url(SHA-256 der YAML-Bytes). Ungültige Metadaten oder eine Revision, die nicht zur Datei passt → Stack `broken`, nur `get` und Liste (mit Zustand `broken`), alle anderen Operationen `409 stack_storage_invalid` (fail closed, Abhilfe von Hand in `INSTALL.md`).
- **Revisionsabgleich (Nachtrag 2026-11-29, Stand D3):** Die Ablageprüfung eines Stacks besteht aus vier Teilen: `stack.json` strikt dekodiert und validiert, `compose.yaml` lesbar, `deployed.yaml` vorhanden **genau dann**, wenn `deployedRevision` gesetzt ist (Größen ≤ 256 KiB, auch `applying.yaml`), und die Revisionen stimmen: SHA-256 von `compose.yaml` = `draftRevision` und, falls bereitgestellt, SHA-256 von `deployed.yaml` = `deployedRevision`. Jede Abweichung ist ein Ablagefehler, kein Revisionskonflikt.
  - **Wann geprüft:** beim Start des Helpers für jeden Stack und bei jeder Operation, die YAML liest (`get`, `save` mit und ohne Basisrevision, `discard`, `preview`, später der Prüfschritt von `apply`). Das Ergebnis wird je Stack gemerkt (`broken`), ein Wechsel invalidiert den Listen-Cache. `list` und `status` lesen nach SA-7 kein YAML und verlassen sich auf diesen gemerkten Zustand, eine Abweichung nach dem Start zeigen sie daher erst, nachdem eine YAML-lesende Operation sie bemerkt hat.
  - **Ergebnis je Operation:** `get` liefert `state=broken` mit dem gelesenen Entwurf (Revision = Hash der Datei), außer bei einem unsicheren Eintrag (Symlink, falscher Besitzer oder Modus) → `409 stack_storage_invalid`. `status` → `409 stack_storage_invalid`. `save` mit Basisrevision, `discard` und `preview` → `409 stack_storage_invalid`. `save` ohne Basisrevision auf einem vorhandenen, defekten Stack → `409 stack_storage_invalid` statt `stack_exists`.
  - **Abgebrochenes `save`:** `save` schreibt erst `compose.yaml`, dann `stack.json`. Ein Abbruch zwischen beiden Umbenennungen hinterlässt einen neuen Entwurf mit alter `draftRevision` und wird genau durch diesen Abgleich erkannt. Der Helper repariert das nicht selbst (wie ST-28), Abhilfe in `INSTALL.md`.
  - **Code in `preview` und `apply` (entschieden, Elena D3-F6, §25):** Passt der Hash von `compose.yaml` nicht zu `draftRevision`, melden beide `409 stack_storage_invalid` und markieren den Stack als `broken`. Das deutet auf einen Eingriff in die Ablage hin, nicht auf eine parallele Bearbeitung. Dasselbe gilt für eine abweichende `deployedRevision`. `stack_revision_conflict` bleibt dem Fall vorbehalten, dass die Revision des Clients nicht zu `draftRevision` passt.
- **Fremde Einträge** in `stacks/` (Name passt nicht zur Regex, Symlink, Datei statt Verzeichnis) werden in der Liste nicht gezeigt, einmal je Lauf im Helper-Log gemeldet und **nicht** angefasst. Anders als beim Journal blockieren sie nicht alles, denn sie steuern keine Wiederherstellung.
- **Grenzen** (Nutzerentscheidung U5): höchstens 64 Stacks (`stack_limit`), YAML ≤ 256 KiB je Datei. Belegter Platz damit ≤ 64 × 3 × 256 KiB. **Zählung (SA-16):** unter `stacks.mu`, gezählt werden **alle** Unterverzeichnisse von `stacks/`, auch solche ohne `stack.json` oder mit fremdem Namen. Ein halb angelegter Stack kann die Grenze also nicht umgehen.
- **Keine Revisionshistorie** (Nutzerentscheidung U1): nur Entwurf und bereitgestellte Fassung.
- Beim Purge des Pakets löscht `postrm` `/var/lib/dockpit-helper` und damit alle Stack-Dateien. Die Container laufen weiter. `remove` ohne Purge behält `stacks/`. `INSTALL.md` warnt davor, eine debconf-Rückfrage gibt es nicht (E9, §20).
- Rechte: `0700` für Verzeichnisse und `0600` für Dateien, zusätzlich `UMask=0077` der Helper-Unit (besteht). Stack-Dateien können Geheimnisse enthalten. Kein YAML in Logs, Journal oder Audit (E5).

## 7. Übersetzung in Engine-Aufrufe

### 7.1 Docker Engine API

Präfix `/v1.44/`, Vorabprüfung über `supported()` wie Edit-Spec §2. Debian 12 `docker.io` 20.10 (API 1.41) → `stack_unsupported`. Debian 13 `docker.io` 26.1 und Docker CE 25+ werden unterstützt (**distributionsspezifisch**, Fedora/RHEL: Docker CE aus `download.docker.com`, nicht Podman). Docker 29 hebt die Mindest-API des Daemons auf 1.44 an und entfernt `CheckDuplicate` aus `NetworkCreate` (Docker-29-Release-Notes, Context7 `/docker/docs`). Der feste Präfix `/v1.44` bleibt daher gültig, und `CheckDuplicate` wird nie gesendet.

Verwendete Endpunkte (abschließend), zusätzlich zu Edit und Create:

| Zweck | Methode und Pfad | Wann |
|---|---|---|
| Container des Projekts | `GET /containers/json?all=true&filters={"label":["com.docker.compose.project=<name>"]}` | list, status, preview, apply |
| Netzwerke/Volumes des Projekts, Kollision | `GET /networks?filters={"label":["com.docker.compose.project=<name>"]}`, `GET /volumes?filters={…}` | save (anlegen), preview, apply |
| Alle Netzwerke: Subnetz-Überschneidung (ST-20 Regel 6) und Bridge-Namen für Regel 5 (Nachtrag 2026-11-29) | `GET /networks` **ohne Filter** | validate, preview, apply (Prüfschritt §11.2 und vor jedem `create`) |
| Netzwerk lesen (Subnetze, Container, Labels) | `GET /networks/{name-oder-id}` | preview, apply (nach `create`, ST-20 Regel 8), Rollback |
| Netzwerke dieses Jobs finden (Recovery) | `GET /networks?filters={"label":["io.dockpit.edit.job=<jobId>","com.docker.compose.project=<name>"]}` | Recovery |
| Netzwerk anlegen | `POST /networks/create` | apply |
| Netzwerk entfernen | `DELETE /networks/{id}`, **im Rollback und beim Entfernen eines Stacks** ([stack-remove.md](stack-remove.md) §5). **ST-29 (SA-12 b):** `{id}` ist immer eine volle ID `^[a-f0-9]{64}$`, **nie** ein Name. Unmittelbar vorher liest ein `GET /networks/{id}` das Netzwerk: Es trägt `io.dockpit.edit.job=<jobId>` dieses Jobs und `com.docker.compose.project=<name>`, `Containers` ist leer, und `Id` ist byte-gleich. Sonst wird nichts entfernt, Hinweis `network_kept`. Die Funktion prüft die ID selbst mit `checkID` (wie RM-3) | Rollback |
| Volume anlegen | `POST /volumes/create` | apply |
| Volume entfernen | `DELETE /volumes/{name}?force=false`, **nur beim Entfernen eines Stacks** mit gewählten Volumes, unmittelbar nach dem Vergleich des Fingerabdrucks ([stack-remove.md](stack-remove.md) §4, §5) | remove |
| Container | wie Edit-Spec §2 und Create-Spec §3 (`update` nur `RestartPolicy`, `stop`, `rename`, `create`, `start`, `json`, `DELETE ?v=false`) | apply |

**Ungefiltertes `GET /networks` (Nachtrag 2026-11-29):** Der einzige Docker-Aufruf von Stacks ohne Label-Filter. Grund: ST-20 Regel 6 muss gegen **alle** Docker-Netzwerke prüfen, auch gegen fremde Projekte und von Hand angelegte Netze. Rein lesend, keine neue Fähigkeit. Antwort ≤ 16 MiB (`maxContainerList`), ausgewertet werden nur `Id`, `Name`, `Driver`, `Scope`, `Internal`, `EnableIPv6`, `Attachable`, `IPAM.Driver`, `IPAM.Config[]`, `Options` und `Labels`. Jedes nicht leere `IPAM.Config[].Subnet` muss `netip.ParsePrefix` bestehen, sonst `422 stack_unsupported` (fail closed). Docker nicht erreichbar → `503 docker_unavailable`. Aus derselben Liste stammen die Bridge-Interfaces der `bridge`-Netzwerke (`Options["com.docker.network.bridge.name"]`, sonst `br-<erste 12 Zeichen der ID>`): Ihre Host-Routen zählen nicht für Regel 5, weil ihre Subnetze schon über Regel 6 erfasst sind.

**Netlink (nicht Docker):** `RTM_GETADDR` und `RTM_GETROUTE` (alle Tabellen) über einen `AF_NETLINK`-Socket, nur lesend, für ST-20. Die Helper-Unit erlaubt `AF_NETLINK` bereits (`RestrictAddressFamilies=AF_UNIX AF_NETLINK`), Capabilities sind dafür nicht nötig.

**Nicht** verwendet: `DELETE /volumes/*` außerhalb des Entfernens, `force=true`, `/volumes/prune`, `/networks/prune`, `/networks/{id}/connect|disconnect`, `/images/*` außer Inspect, `/build`, `/exec`. `v=true` wird nie gesendet.

**Eigene Body-Strukturen (ST-14)**, Golden-Test der Schlüsselmenge wie Edit-Spec §9 Punkt 1:

- `NetworkCreate`: `Name`, `Driver` (fest `"bridge"`), `Internal`, `EnableIPv6`, `IPAM{Driver:"default", Config:[{Subnet, Gateway, IPRange}]}`, `Labels`. Kein `Options`, kein `Attachable`, kein `CheckDuplicate`, kein `ConfigFrom`.
- `VolumeCreate`: `Name`, `Driver` (fest `"local"`), `Labels`. Kein `DriverOpts`.

### 7.2 Systemlabels (ST-15)

`BuildStack(spec, jobID, netIDs, sys StackLabels)` erweitert `Build` und setzt **nach** allen Prüfungen diese Labels. Keines davon kann aus dem YAML kommen (`label_reserved`):

| Label | Wert |
|---|---|
| `com.docker.compose.project` | Stack-Name |
| `com.docker.compose.service` | Dienstname |
| `com.docker.compose.container-number` | `1` |
| `com.docker.compose.oneoff` | `False` |
| `com.docker.compose.config-hash` | Dockpit-Hash des Dienstplans (§7.3), 64 hex |
| `com.docker.compose.project.working_dir` | `/var/lib/dockpit-helper/stacks/<name>` |
| `com.docker.compose.project.config_files` | `/var/lib/dockpit-helper/stacks/<name>/deployed.yaml` |
| `io.dockpit.stack` | Stack-Name |
| `io.dockpit.edit.job` | Job-ID (bestehendes Job-Label, B4; damit gilt auch der geprüfte Start, Pull-Spec §10) |

**Fail closed in `BuildStack` (SA-6):** Bevor Systemlabels gesetzt werden, prüft `BuildStack` die Nutzerlabels des Specs erneut. Trägt ein Nutzerlabel ein reserviertes Präfix (`com.docker.`, `io.dockpit.`, ohne Rücksicht auf Groß- und Kleinschreibung) oder existiert ein Systemschlüssel schon in der Label-Map, bricht `BuildStack` mit einem Programmfehler ab (`500 internal`, kein Docker-Aufruf). Das ist die zweite Schicht hinter `label_reserved`. Die Werte der Systemlabels sind **nur Konstanten, der validierte Stack- und Dienstname, der berechnete Hash und die Job-ID** (E2).

Netzwerke erhalten `com.docker.compose.project`, `com.docker.compose.network=<schlüssel>`, `io.dockpit.stack` und `io.dockpit.edit.job=<jobId>` (Rollback-Suche). Volumes erhalten `com.docker.compose.project`, `com.docker.compose.volume=<schlüssel>` und `io.dockpit.stack`.

Begründung: `docker compose` erkennt Container nur, wenn `com.docker.compose.config-hash` vorhanden ist (Compose `getDefaultFilters`, Context7 `/docker/compose`, `AGENTS.md`). Weitere Compose-Labels (`com.docker.compose.version`, `com.docker.compose.depends_on`) setzt Dockpit nicht. Ob `ls`, `ps`, `logs`, `stop` und `down` ohne sie funktionieren, prüft die VM (ST-T-40).

### 7.3 Dienstplan und Konfigurations-Hash

Je Dienst entsteht ein `ServicePlan`: geprüftes `EditSpec` mit expandierten Geräten und erzeugten Aliasen, Image-ID, Netzwerknamen (nicht IDs, weil neue Netzwerke in der Vorschau noch keine ID haben), Volumenamen, Bind-Identitäten. `config-hash` = SHA-256 (hex) über die kanonische JSON-Serialisierung dieses Plans **ohne** Job-ID. Der Wert ist absichtlich nicht der Compose-eigene Hash.

### 7.4 Verhältnis zu `docker compose` auf der Konsole

- Zielt auf Erkennung: `docker compose ls`, `-p <name> ps`, `logs`, `stop`, `start`, `down`.
- Nicht unterstützt: `docker compose up` für einen Dockpit-Stack. Compose berechnet einen anderen Hash und legt die Container neu an, nach eigener Lesart der Datei. Danach meldet die Stack-Liste den Dienst als `drift` (§12). Dasselbe gilt für Werkzeuge, die Container automatisch neu anlegen, etwa Watchtower, Portainer und Dockge (E2). `INSTALL.md` beschreibt das.
- `down` von der Konsole entfernt auch Projektnetzwerke. Der nächste Apply legt sie neu an.

### 7.5 Import vorhandener Compose-Projekte

Der Import verwendet den Projektnamen aus der Stack-Liste und das vom
Administrator ausgewählte Compose-YAML. Die Datei wird mit derselben
Compose-Teilmenge und den Richtlinien des Planers geprüft. Docker-Labels
dienen der Inventarsuche und liefern den Projektordner (§7.5.1). Die
Compose-Datei selbst liest der Helper nie vom Host, sie kommt immer aus dem
Upload. Je deklariertem Dienst gibt es höchstens einen Container.

Dienste mit Live-Container übernehmen `env_file`-Werte und relative
Bind-Quellen aus den geprüften Docker-Inspect-Daten. Dienste ohne
Live-Container löst der Helper über den Projektordner auf (§7.5.1), ohne
Upload und ohne vom Client angegebenen Ordner.

Der Helper speichert den Anfangsentwurf zusammen mit den bestätigten
Identitäten der übernommenen Objekte. Für diese Ressourcen ergänzt die
gespeicherte Identität die Eigentumsprüfung aus ST-30. Bei Containern und
Netzen gilt die vollständige Engine-ID, bei lokalen Volumes ein
Fingerabdruck der Inspect-Metadaten. Änderungen der Ressourcenidentität
erfordern eine erneute Prüfung. Der Import ruft keine schreibende
Docker-Operation auf.

Liste und Detail kennzeichnen die Übernahme mit `imported: true`. Die
Dienstzustände sind bereits vor der ersten Bereitstellung durch Dockpit
sichtbar. Erst die bestätigte Bereitstellung setzt die Deployment-Revision.

### 7.5.1 Host-`env_file` und relative Binds beim Import (Nachtrag 2026-12-04)

**Projektordner.** Quelle ist ausschließlich das Docker-Label
`com.docker.compose.project.working_dir` der Projekt-Container, nie der
Client. Alle Container des Projekts müssen denselben Wert tragen. Der Wert
ist absolut und sauber (`path.Clean` ändert ihn nicht) und liegt nicht in
der Denylist (unten). Trägt das Image das Label selbst, ist die Herkunft
nicht eindeutig. Jede dieser Abweichungen ergibt `stack_state_ambiguous`
(fail closed).

**Relative Bind-Quellen** werden zu `path.Join(Projektordner, source)`. Die
Bind-Policy (Edit-Spec §5.2) prüft das Ergebnis danach unverändert.

**`env_file`.** Nur die Langform mit `path`, `format: raw` und optional
`required`, mit relativem oder absolutem Pfad. „Freigabe“ meint eine für den
handelnden Admin wirksame Freigabe aus der Oberfläche (unten):

| Form | Ergebnis |
|---|---|
| String-Form (`env_file: .env` oder Liste von Strings) | `invalid_value` |
| absoluter Pfad, nicht sauber (`path.Clean` ändert ihn) | `invalid_value` |
| Ziel im Projektordner | wird gelesen |
| Ziel außerhalb davon, unter einer `secretRoots`-Wurzel oder Freigabe | wird gelesen |
| Ziel außerhalb aller, oder die Wurzel selbst | `env_file_outside_project` |
| Datei fehlt oder ist für den Helper unsichtbar | `required_missing` |

Dienste mit Live-Container behalten die Werte aus Docker-Inspect. Gelesen
wird nur für Dienste ohne Live-Container. Die gelesenen Werte werden im
Entwurf eingefroren. Spätere Änderungen an der Datei auf dem Host wirken
nicht mehr. Neue Werte trägt der Admin im Entwurf ein.

**Oberflächen-Freigaben** ([stack-folders.md](stack-folders.md), SF-11,
SF-12). Neben den `secretRoots` der Policy kann ein Admin über die API
(`stack-folders`-Routen, Verwaltungszugriff) Ordner im eigenen Home freigeben.
Sie liegen getrennt in `/var/lib/dockpit-helper/secret-roots.json`, die Policy
wird nie beschrieben. Schalter: `allowUiSecretRoots`.

- **Akteur-Bindung:** Eine Freigabe gilt nur für Importe des Admins, der sie
  erteilt hat (Name und UID). Der Akteur stammt aus der Erhöhung; ein leerer
  Akteur sieht keine Freigabe. Ab `/home/<name>` gehören alle Verzeichnisse und
  Dateien ihm (keine root-Alternative), ohne Mountgrenze (`openat2`).
  Policy-Owner und Freigaben werden nie vermischt.
- **Leser-Signatur** (`dockeredit`):
  `HostEnvReader func(ctx context.Context, actor, projectDir, rel string) (HostEnvFile, error)`.
  Der Parser erhält die an den Akteur gebundene Form `ProjectEnvReader
  func(ctx, projectDir, rel)`.
- **Reihenfolge:** Projektordner, sonst wirksame Freigabe des Akteurs, sonst
  Policy-Wurzel. Freigabe und Widerruf wirken ab dem nächsten Lesevorgang.

**`secretRoots`** in `/etc/dockpit/container-policy.json` (vom Admin; die
Policy ist nie über die API änderbar):

- höchstens 8 Einträge, jeweils absolut und sauber, nicht in der Denylist,
  keine Verschachtelung untereinander,
- **Mindesttiefe 2:** ungültig sind `/mnt`, `/srv`, `/media`, `/home`,
  `/home/<benutzer>` und Pfade mit Punkt-Segmenten unter `/home`
  (z. B. `/home/anna/.secrets`),
- **Vertrauensregel für Verzeichnisse** (Wurzel, alle Vorfahren bis `/` und
  alle Zwischenverzeichnisse bis zur Datei):
  - `/` und `/home` gehören immer root.
  - Ohne `secretRootOwners` gehören alle Verzeichnisse root.
  - Mit `secretRootOwners` (Nachtrag 2026-12-04, unten) darf ein Verzeichnis
    ab Tiefe 2 root **oder** einem freigegebenen Owner gehören, aber nur
    unter `/home/<owner>`.
  - **Owner-Kette (Auflage L2):** Ab dem ersten Verzeichnis, das dem Owner
    gehört, müssen alle tieferen Verzeichnisse und die Dateien in der Wurzel
    ebenfalls dem Owner gehören. Root-eigene Ordner oder Dateien unter einer
    Owner-Wurzel werden abgelehnt, etwa von Docker als root angelegte
    Bind-Verzeichnisse.
  - Unverändert: kein Schreibrecht für Gruppe und andere (`0755`/`0700`),
    keine Ausnahme für Sticky-Verzeichnisse, kein Schreibrecht über ACLs,
    Symlink-, Realpath- und Denylist-Prüfungen.
- **Prüfung beim Start (`TrustedSecretRoots`):** Vertrauensregel für Wurzel
  und Vorfahren. Sonst wird der Eintrag verworfen, das Helper-Log meldet
  `secret root dropped` mit Grund (ohne Details an Clients).
- **Prüfung bei jedem Lesen:** dieselbe Regel erneut für alle Vorfahren bis
  `/` und jedes Zwischenverzeichnis bis zur Datei, sonst wird die Datei
  nicht gelesen.
- **Dateien in der Wurzel:** In einer root-Kette gehören sie root, in einer
  Owner-Kette dem Owner (z. B. `saez:saez 0600`). Empfohlen ist `0600` oder
  strenger, Pflicht sind `mode & 0o022 == 0` und `Nlink == 1`.
- Die Policy wird nur beim Start des Helpers gelesen. Änderungen wirken erst
  nach einem Neustart.

**`secretRootOwners`** (Nachtrag 2026-12-04, Auflagen L1–L3 eingearbeitet,
von Elena freigegeben am 2026-12-04), etwa `"secretRootOwners": ["saez"]`:

- höchstens 4 Benutzernamen nach `^[a-z_][a-z0-9_-]{0,31}$`, keine Duplikate,
  keine Dienstkonten `nobody` oder `dockpit`,
- **Beim Start:** Auflösung über `os/user.Lookup` (keine Shell). Die UID liegt
  in 1000…65533, das Home ist `/home/<name>`. **Auflage L1:** Der Owner muss
  Mitglied einer Verwaltungsgruppe des Helpers sein (`--elevate-groups`,
  Standard `sudo,wheel`, dieselbe Prüfung wie für den Verwaltungszugriff).
  Sonst wird der Owner verworfen, das Journal meldet
  `secret root owner dropped` mit Grund (bei fehlender Gruppe
  `not an admin group member`).
- **Bei jedem Lesen aus einer Owner-Kette (Auflage L3):** Der Benutzer wird
  erneut nachgeschlagen. Hat sich UID oder Home geändert, ist das Konto
  gelöscht oder schlägt der Lookup fehl, wird die Datei abgelehnt (fail
  closed).
- **L-A:** Die Mitgliedschaft in der Verwaltungsgruppe wird auch bei jedem
  Lesen geprüft. Ein Entzug wirkt sofort (Warnung `secret root owner rejected`
  mit Grund). Neue oder beim Start verworfene Owner wirken erst nach einem
  Neustart des Helpers.
- **Pflicht:** `fs.protected_hardlinks=1` (Standard auf Debian und Ubuntu).
  Der Helper prüft den Wert beim Start. Ist er nicht `1`, werden die Owner
  verworfen (`secret root owner dropped`).
- Homes mit `0775` (Ubuntu-Standard für neue Benutzer) bestehen die
  Vertrauensregel nicht. Die Wurzel darunter wird verworfen.

**Denylist** (ohne Rücksicht auf Groß- und Kleinschreibung):
`HardDenyPaths` der Bind-Policy, zusätzlich `/var/lib` und
`/var/local/emhttp`.

**Härtung des Lesers:**

- Öffnen über `os.OpenRoot` auf Projektordner bzw. `secretRoot`, jede Datei
  mit `O_NOFOLLOW`. Danach muss der Realpfad des geöffneten Deskriptors
  (über `/proc/self/fd`) dem erwarteten Pfad entsprechen.
- Nur reguläre Dateien mit `Nlink == 1`. Hardlinks werden abgelehnt, auch
  das Original.
- Höchstens 64 KiB je Datei, gültiges UTF-8 ohne NUL. Je Import höchstens
  32 Dateien und zusammen 256 KiB.
- Zeitgrenzen: 2 s je Datei, 5 s je Import. Ein Semaphor mit einem Platz
  begrenzt die Lesevorgänge. Hängt ein Dateisystem, werden weitere Reads
  sofort abgelehnt, statt sich aufzustauen.
- Der Inhalt wird nur von `parseRawEnv` ausgewertet. Pfade und Inhalte
  erscheinen nie in Befunden, Logs oder Audit.

**Audit `stack_import`:** zusätzlich `env_files` (Namen relativ zum
Projektordner bzw. zur `secretRoot`, ohne Dateien aus Freigaben), `env_files_secret` (Anzahl der aus einer `secretRoot` oder
Freigabe gelesenen Dateien, kein Pfad), `env_files_dropped` und
`env_files_rejected` (jeweils Anzahl), bei Freigaben zusätzlich `env_files_ui`
und `env_folder_ids` (nur Helper-Audit, stack-folders §11).

**Grenzen der Sichtbarkeit:**

- Die Helper-Unit setzt `ProtectHome=tmpfs` mit `BindReadOnlyPaths=-/home`
  und `PrivateTmp`. `/home` ist für den Helper lesbar. Verdeckt sind `/tmp`
  (`PrivateTmp`), `/root` und `/run/user`. Projekte dort ergeben
  `required_missing`.
- Auf Unraid gehören `/mnt/user`-Pfade `nobody:users` mit `0777`. Eine
  `secretRoot` dort scheitert an der Eigentümerprüfung und wird beim Start
  verworfen. Das ist eine Sicherheitsregel und wird nicht gelockert.
- Empfohlen ist `fs.protected_hardlinks=1`, damit Benutzer keine Hardlinks
  auf fremde Dateien in den Projektordner legen können. Für Owner-Wurzeln
  (`secretRootOwners`) ist es Pflicht.
- Liegt der Projektordner selbst in einer `secretRoot`, sind dessen
  Nachbarordner über `../` lesbar.

**Restrisiko:** Ein Admin mit Verwaltungszugriff kann über den Import
Env-Dateien aus dem Projektordner und den freigegebenen `secretRoots` in
einen Entwurf übernehmen und danach über `get` lesen. Das ist eine neue,
lesende Fähigkeit des Helpers. Sie ist auf vom Admin freigegebene Orte
begrenzt und über das Audit nachvollziehbar.

**Restrisiko `secretRootOwners`:** Ein Prozess, der als Owner läuft, kann
Dateien in der Wurzel ändern und so Werte in einen Import einschleusen. Der
Owner ist hier der Admin selbst, und Docker-Zugriff ist ohnehin root-gleich.
Das ist ein bewusst eingegrenztes Zugeständnis: nur ausdrücklich genannte
Benutzer aus einer Verwaltungsgruppe (L1), nur unter ihrem eigenen Home, mit
durchgehender Owner-Kette (L2), erneutem Lookup bei jedem Lesen (L3), ohne
Schreibrecht für andere und mit `fs.protected_hardlinks=1`.

**Status:** umgesetzt. Sicherheitsreview Host-Dateizugriff von Elena
freigegeben (2026-12-04, nach den Korrekturen N1 und M1).
`secretRootOwners`: umgesetzt, Auflagen L1–L3 eingearbeitet, von Elena
freigegeben (2026-12-04). Einschränkung: Die Mitgliedschaft in der
Verwaltungsgruppe wird nur beim Start geprüft, Änderungen wirken erst nach
einem Neustart des Helpers. Offen: L-A (Gruppenprüfung bei jedem Lesen),
L-B (Zeitbudget von `TestParserBudget` nach `race`/`norace` getrennt). Zielserver-Abnahme
offen.

## 8. Operationskatalog (Helper-Socket)

Alle Routen liegen hinter `peerCheck`. Schreibende Routen und `get` verlangen den Bearer-Token und prüfen `elevations.use` + `ElevateAuthorize`. Die Routen werden nur registriert, wenn `DockerProxy` gesetzt ist. Ist das Edit-Modul aus (`s.Edit == nil`), antworten alle Stack-Routen direkt nach Schritt 0 mit `503 stack_unavailable` (wie RM-1).

| Operation | Helper-Route | Wirkung | Erhöhung | Audit |
|---|---|---|---|---|
| `docker.stack.list` | `GET /v1/docker/stacks` | Stacks mit Dienststatus (§12) und Namen nicht verwalteter Compose-Projekte | nein (nur Peer, wie die Containerliste) | – |
| `docker.stack.status` | `GET /v1/docker/stacks/{name}/status` | Dienststatus eines Stacks (§12) | nein | – |
| `docker.stack.get` | `GET /v1/docker/stacks/{name}` | Entwurf, bereitgestellte Fassung, Metadaten | ja, `use()` | `helper_docker_stack_get` |
| `docker.stack.save` | `PUT /v1/docker/stacks/{name}` | Entwurf anlegen oder ändern | ja, `use()` | `helper_docker_stack_save` |
| `docker.stack.validate` | `POST /v1/docker/stacks/{name}/validate` | YAML aus dem Body prüfen, ohne zu speichern | ja, `use()` | `helper_docker_stack_validate` |
| `docker.stack.preview` | `POST /v1/docker/stacks/{name}/preview` | Plan für den gespeicherten Entwurf, Nonce | ja, `use()` | `helper_docker_stack_preview` |
| `docker.stack.apply` | `POST /v1/docker/stacks/{name}/apply` | Apply-Job starten | ja, `use()` | `helper_docker_stack_apply_start`, `…_apply_end` |
| `docker.stack.discard.preview` | `POST /v1/docker/stacks/{name}/discard/preview` | prüft, ob der Entwurf verworfen werden darf, liefert Nonce (§8.4) | ja, `use()` | `helper_docker_stack_discard_preview` |
| `docker.stack.discard` | `POST /v1/docker/stacks/{name}/discard` | verwirft einen **nie bereitgestellten** Entwurf (U2) | ja, `use()` | `helper_docker_stack_discard` |
| `docker.stack.job` | `GET /v1/docker/stack-jobs/{jobId}` | Jobstatus | ja, `peek()` (ohne Verlängerung, IP-1), nur derselbe Benutzer | nur `denied` |

`{name}`: Regex §6.1, sonst `404` ohne Audit. `{jobId}`: `^[A-Za-z0-9_-]{22}$`.

**Grenzen (ST-16):**

| Element | Limit |
|---|---|
| Body `save`, `validate` | ≤ 1600 KiB JSON (YAML ≤ 256 KiB nach dem Dekodieren; JSON-Escaping von `<`, `>`, `&` durch `encoding/json` kann bis zum Sechsfachen vergrößern), strikt, `Content-Type: application/json` |
| Body `preview` | ≤ 1 KiB: `{"revision": "<43>", "waitSeconds": 30, "keepBackup": false}` |
| Body `apply` | ≤ 1 KiB: `{"confirmNonce": "<22>", "confirmName": "<name>"}` |
| Antworten `get` | ≤ 1 MiB; `preview` ≤ 2 MiB; `validate`, `save` ≤ 256 KiB |
| Rate `save` | 20/min je Benutzer |
| Rate `validate` + `preview` (gemeinsames `stackGate`) | 1 gleichzeitig je Benutzer, 2 helperweit, 6/min je Benutzer → `429 rate_limited`, `Retry-After: 2` |
| Nonces | gemeinsamer `NonceStore` (4 je Benutzer, 32 gesamt, 2 min, einmalig), `Plan.Kind = "stack"` |
| Gleichzeitige Apply-Jobs | helperweit 1 über `jobs.run` (§13) |
| Dienste / Netzwerke / Volumes je Stack | 16 / 8 / 32 |
| Aufbewahrte Jobs | 16 abgeschlossene, 1 h im Speicher |
| `list`, `status` (SA-7) | helperweit höchstens **ein** gleichzeitiger `list`-Aufruf; weitere warten auf dessen Ergebnis (Single-Flight). Ergebnis-Cache mindestens 2 s, gemeinsam für `list` und `status`. Kein YAML-Parse, kein Host-Zugriff (mountinfo, `/proc/net`, Netlink), keine Job-Sperre |
| Parse-Semaphor (SA-8) | helperweit 2 Plätze für alle Parse-Pfade, Wartezeit ≤ 2 s |

**Sperren (E3):** `list`, `status`, `job`, `get` und `validate` nehmen **nie** `jobs.run`. Sie bleiben auch während eines laufenden Apply-Jobs verfügbar. `save` nimmt nur `stacks.mu`.

### 8.1 `save`

Request: `{"yaml": "<string>", "baseRevision": "<43 Zeichen oder leer>"}`

1. Erhöhung, `Content-Type`, strikte Dekodierung, Rate.
2. `!stateBroken()`, Ablage brauchbar.
3. Härtung und Teilmenge (§4, §5) **ohne** Host-Zugriff. Strukturelle Befunde aus §5 Stufen 1–3 → `422 yaml_invalid`, nichts wird gespeichert. Befunde ab Stufe 4 werden als `findings` zurückgegeben, gespeichert wird trotzdem (ein Entwurf darf unfertig sein).
4. `baseRevision` leer → Anlegen: Stack darf nicht existieren (`409 stack_exists`), `stack_limit`, `stack_name_foreign` (§6.1). Sonst muss `baseRevision` der aktuellen `draftRevision` entsprechen (`409 stack_revision_conflict`).
5. Atomar schreiben (`compose.yaml`, dann `stack.json`), unter dem Mutex `stacks.mu`.
6. Antwort `200 {"revision": "…", "findings": […]}`.

### 8.2 `get`

Antwort: `{"name", "draft": {"yaml", "revision", "savedAt", "savedBy"}, "deployed": {"revision", "deployedAt", "deployedBy"} | null, "draftDiffersFromDeployed": bool, "state": "ok|broken", "lastOutcome"}`. Das bereitgestellte YAML wird nicht mitgeliefert (Diff-Ansicht ist nicht Teil von D). `Cache-Control: no-store`.

### 8.3 `validate`

Request: `{"yaml": "<string>"}`. Volle Prüfung wie die Vorschau (§9) bis einschließlich Policy und Host-Zustand, aber ohne Nonce und ohne Speichern. Antwort `200 {"valid": bool, "findings": […], "missingImages": [{service, ref}]}`. Fehlende Images sind hier ein Hinweis, kein Fehler.

### 8.4 `discard` (Nutzerentscheidung U2)

Verwirft einen Entwurf, der **nicht bereitgestellt** ist: nie bereitgestellt oder wieder entfernt ([stack-remove.md](stack-remove.md) §8). Es gibt keinen Docker-Schreibaufruf. Ablauf zweistufig wie Remove (Nonce, Namenseingabe), weil die Datei danach weg ist:

- `discard.preview` (leerer Body) prüft: Stack existiert, `stack.json` gültig, **kein** `deployed.yaml`, `deployedRevision` leer, kein offenes Stack-Journal für diesen Namen, und **keine** Container oder Netzwerke mit `com.docker.compose.project=<name>` oder `io.dockpit.stack=<name>`. Volumes und eine Übernahme (`adopted`) blockieren nicht. Antwort: Name, Revision, Größe, `savedAt`, `savedBy`, verbleibende `volumes`, `warnings` (`imported_volumes_block_name`), Nonce (`Kind=stack_discard`, gebunden an Benutzer, Grant, Name, Revision).
- `discard` (`{confirmNonce, confirmName}`), **ST-38 (SA-19)**, in dieser Reihenfolge:
  1. Nonce entnehmen, Name byte-genau.
  2. **`jobs.run.TryLock()`**, sonst `409 busy` mit `Retry-After: 2`. Damit läuft `discard` nie parallel zu einem Apply-Job, einer Recovery oder einem anderen schreibenden Vorgang. Freigabe per `defer` am Ende der synchronen Operation.
  3. Unter `stacks.mu`: alle Bedingungen aus `discard.preview` erneut prüfen, die Revision vergleichen und zusätzlich sicherstellen, dass **weder `applying.yaml`** im Stack-Verzeichnis **noch ein offenes Stack-Journal** (`edit-journal/stack-*.json` mit diesem Stack-Namen, auch `rollback_failed` oder `interrupted`) existiert. Ein unlesbares Journalverzeichnis (`stateBroken`) ergibt `409 busy`. Sonst `409 stack_deployed`.
  4. Über den Root `compose.yaml`, `stack.json` und gegebenenfalls Temp-Dateien nach SA-16 entfernen, zuletzt das leere Verzeichnis. Ein unerwarteter Eintrag im Verzeichnis führt zu `409 stack_storage_invalid`, und nichts wird gelöscht.
- Fehler: `409 stack_deployed` *(neu)*, wenn eine Bedingung nicht erfüllt ist. Ganze Stacks mit Ressourcen entfernt [stack-remove.md](stack-remove.md).
- Audit: Name, Revision, Ergebnis; nie YAML.

## 9. Prüfungen in `preview` (Reihenfolge)

Gesamtbudget `StackPreviewBudget = 25 s` (die `dockpitd`-Frist für Stack-Vorschauen ist 28 s, eigener Client mit 30 s).

| # | Prüfung | Fehler |
|---|---|---|
| 0 | `{name}`, Erhöhung | `404` · `403` + Audit `denied` |
| 1 | `s.Edit != nil` | `503 stack_unavailable` |
| 2 | Body strikt, `waitSeconds` 10–120 | `400` · `422 invalid_input` |
| 3 | `stackGate` | `429 rate_limited` |
| 4 | `!stateBroken()`, Ablage und `stack.json` gültig | `409 busy` · `409 stack_storage_invalid` |
| 5 | `revision` (Client) == `draftRevision`. Eine Abweichung heißt: Der Entwurf wurde inzwischen geändert. Ein Datei-Hash ≠ `draftRevision` ist dagegen ein Ablagefehler nach §6.2 und fällt schon in Schritt 4 (`409 stack_storage_invalid`, Stack `broken`; Elena D3-F6, §25) | `409 stack_revision_conflict` |
| 6 | `supported()` (API, Rootless, `DockerRootDir`) | `422 stack_unsupported` |
| 7 | Parsen, Härtung, Teilmenge (§4, §5) | `422 stack_invalid` mit `findings` |
| 8 | Projektzustand lesen nach **ST-30** (SA-17): Container, Netzwerke und Volumes werden **zweimal** gesucht, mit dem Filter `com.docker.compose.project=<name>` und mit dem Filter `io.dockpit.stack=<name>`. Ein Dienstcontainer zählt nur, wenn `com.docker.compose.project`, `io.dockpit.stack` **beide** byte-gleich dem Stack-Namen sind **und** `com.docker.compose.service` einen gültigen Dienstnamen trägt. Ressourcen mit nur einem der beiden Labels, mit abweichendem Wert, ohne Service-Label oder mit Swarm-Labels → `stack_state_ambiguous`. Ressourcen mit Projektlabel und ganz ohne `io.dockpit.stack` → `stack_name_foreign`. Mehr als ein Container je Dienst → `stack_state_ambiguous` | `409` mit Code |
| 9 | Images lokal (`GET /images/{ref}/json`), Image-ID je Dienst | `422 image_missing` mit `missingImages` |
| 10 | Netzwerke und Volumes planen (§4.4, §4.5): bestehend und passend, neu anzulegen, Konflikt; Subnetzregeln ST-20 mit Netlink-Abfrage, `hostNetHash` | `422 stack_invalid` · `422 stack_unsupported` (Netlink nicht lesbar) |
| 11 | Je Dienst `checkSpec` mit **Baseline** (§9.1). Frisches `bindEnv` einmal für alle Dienste. Netzwerkprüfung mit geplanten Netzwerken (§9.2) | `422 policy_violation` / `invalid_input` mit Befunden je Dienst |
| 12 | Stack-weit: gleiche Host-Ports zweier Dienste, gleiche `container_name`, gleiche feste IP im selben Netzwerk | `409 port_in_use` · `422 stack_invalid` |
| 13 | `service_healthy`-Ziele haben einen Healthcheck (YAML oder Image) | `422 stack_invalid` |
| 14 | Aktion je Dienst bestimmen (§10.1). Alles `unchanged` und laufend → | `422 no_changes` |
| 15 | Auswirkungen sammeln (`?size=true` je zu ersetzendem Dienst aus dem Restbudget, sonst `null`) | nur Warnungen |
| 15a | **Worst-Case-Dauer** nach §11.7 (ST-31, SA-10) berechnen. Liegt sie über dem Job-Budget von 45 min → Ablehnung | `422 stack_budget_exceeded` mit `estimatedSeconds` und `budgetSeconds` |
| 16 | Plan, `planDigest`, Nonce | `429 too_many_confirmations` |

### 9.1 Baseline je Dienst (Create-Spec §4.2, M-3)

- **Neuer Dienst:** leere Baseline (wie Create).
- **Zu ersetzender Dienst:** Baseline aus dem bestehenden Dienstcontainer: `ContainerID`, `OldLabels`, `DockerRootDir`.
- **ST-32 Reservierte Labels in der Baseline (SA-6):** Vor dem Bau der Baseline entfernt der Stack-Pfad aus `OldLabels` **alle** Schlüssel mit reserviertem Präfix (`com.docker.` einschließlich `com.docker.compose.*`, und `io.dockpit.`, ohne Rücksicht auf Groß- und Kleinschreibung), nicht nur die Systemlabels aus §7.2. Für Stacks wird `label_reserved` **nie** durch `exempt` entfernt. Der Filter darf nur noch drei Befunde entfernen: `label_privileged` bei unverändertem Wert, den **eigenen** Host-Port dieses Containers (nicht reserviert) und den **eigenen** Namen. Ein Port, den ein anderer Dienst desselben Stacks heute hält, ist kein Eigenport.
- Die Verbotsprüfungen hängen wie bisher nie von der Baseline ab.

Für das Lesen des bestehenden Dienstcontainers nutzt der Stack-Pfad **nicht** `Edit.load()` (das Compose-Container ablehnt), sondern einen eigenen Inspect mit `normalize`. Den Befund `compose_managed` überspringt er **nur**, wenn `com.docker.compose.project` **und** `io.dockpit.stack` beide byte-gleich dem Stack-Namen sind (SA-6, ST-30). `swarm_managed` bleibt immer eine Ablehnung (`stack_state_ambiguous`). Scheitert die Normalisierung (`unsupported_field`), bleibt der Ersatz erlaubt, weil nur der neue Spec geprüft werden muss. Dann gilt aber die **Create-Baseline** (SA-6): Ausgenommen sind nur der eigene Name und der eigene Port, `OldLabels` ist leer, und auch `label_privileged` wird nicht ausgenommen. Die Vorschau zeigt statt `changes` die Warnung `diff_unavailable`.

### 9.2 Geplante Netzwerke in der Netzwerkprüfung

`checkNetworks` erhält eine Menge geplanter Netzwerke `{name, driver: bridge, subnets}`. Für sie gelten dieselben Adressregeln (`ip_requires_subnet`, `ip_outside_subnet`). Ein Projektnetzwerk ohne `ipam.config` hat kein bekanntes Subnetz, feste Adressen darin ergeben `ip_requires_subnet`.

## 10. Vorschau

### 10.1 Aktion je Dienst

| Aktion | Bedingung |
|---|---|
| `create` | kein Container mit `io.dockpit.stack=<name>` und `com.docker.compose.service=<dienst>` |
| `unchanged` | Container vorhanden, `config-hash` gleich dem geplanten Hash, `.Image` gleich der geplanten Image-ID, läuft |
| `start` | wie `unchanged`, aber gestoppt (`exited`, `created`). Start im Job als geprüfter Start (Pull-Spec §10) |
| `replace` | Container vorhanden, Hash oder Image-ID weicht ab |

Ein Container im Zustand `paused`, `restarting`, `removing` oder `dead` → `409 stack_service_state` mit Dienst und Zustand (der Nutzer klärt das zuerst).

### 10.2 Antwort `200`

```json
{
  "confirmNonce": "<22>", "expiresAt": "…", "confirmName": "media",
  "stack": "media", "revision": "<43>",
  "order": ["db", "app"],
  "services": [
    {
      "service": "db", "containerName": "media-db-1", "action": "unchanged",
      "image": "postgres:16", "imageId": "sha256:<64>"
    },
    {
      "service": "app", "containerName": "media-app-1", "action": "replace",
      "oldId": "<64 hex>", "image": "ghcr.io/x/app:2.1", "imageId": "sha256:<64>",
      "changes": [{ "path": "image", "old": "ghcr.io/x/app:2.0", "new": "ghcr.io/x/app:2.1", "sensitive": false }],
      "adjustments": [],
      "networks": [{ "name": "media_default", "project": true, "aliases": ["app"] },
                   { "name": "proxy", "project": false, "aliases": [] }],
      "impact": {
        "downtime": true, "writableLayerBytes": 0, "writableLayerLost": false,
        "anonymousVolumesKept": [], "anonymousVolumesDetached": []
      },
      "warnings": ["rollback_data_compat", "writable_bind_setuid"]
    }
  ],
  "keepBackup": false,
  "estimatedSeconds": 410, "budgetSeconds": 2700,
  "networksCreated": [{ "name": "media_default", "subnets": [] }],
  "volumesCreated": ["media_data"],
  "orphanedServices": [{ "service": "old", "containerId": "<64>", "name": "media-old-1" }],
  "warnings": ["orphaned_services"],
  "calls": ["POST /v1.44/networks/create  name=media_default", "…"]
}
```

- `changes`, `adjustments`, `sensitive` wie Edit-Spec §3.2 (M3). Bei `create` jedes gesetzte Feld mit `old: ""` (Create-Spec §4.1).
- `impact` je Dienst wie Edit-Spec §3.2 / §6.5. Anonyme Volumes des alten Containers werden wie beim Bearbeiten ausdrücklich wieder eingehängt.
- `networks` je Dienst (SA-15): Netzwerkname, `project` (Projektnetzwerk ja/nein) und die tatsächlich gesetzten Aliase. Erzeugte Aliase gibt es nur bei `project: true`.
- `rollback_data_compat` (E8): bei jedem `replace` mit benanntem Volume oder Bind. Die Oberfläche zeigt diese Warnung **je Dienst sichtbar im Dialog**, nicht nur aufklappbar.
- `keepBackup` (Nutzerentscheidung U7): aus dem Request, Standard `false`. `estimatedSeconds`/`budgetSeconds` aus ST-31.
- `orphanedServices`: Container mit `io.dockpit.stack=<name>`, deren Dienst im Entwurf fehlt. Sie werden in Phase D **nicht** angefasst (laufen weiter, Phase E). Warnung `orphaned_services`.
- `calls`: Aufrufliste aus derselben Quelle wie die Ausführung (eine Funktion je Aufruf, wie RM-3), ≤ 512 Zeilen. Create-Bodies werden nicht mitgeliefert (Größe). Die Aufrufliste zeigt je Dienst die Schritte.
- Keine Env- oder Labelwerte außer in `changes` mit `sensitive=true`.
- **Nonce-Bindung (ST-17):** Benutzer, SHA-256 des Erhöhungs-Tokens, `Kind=stack`, Stack-Name, Revision, Plan-Digest, `waitSeconds`, `keepBackup`. `elevate/drop` macht sie ungültig.
- **Plan-Digest (SA-11):** enthält nur Werte, die sich ohne echte Änderung nicht verschieben: alle `ServicePlan`s und Aktionen, `oldId` und Edit-Revision je bestehendem Container (Edit-Spec §3.1), Image-IDs, geplante und bestehende Netzwerke (ID, Treiber, Subnetze, Labels) und Volumes (Name, Treiber, Options-Hash, Labels), Bind-Identitäten, `hostNetHash` (ST-20 Regel 9). **Nicht** enthalten sind veränderliche Werte: Zeitstempel, `State.StartedAt`, `RestartCount`, Health, `writableLayerBytes`, Reihenfolgen aus Docker-Listen (alles sortiert), Nonce, Job-ID, `estimatedSeconds`.

## 11. Apply

### 11.1 Images

**ST-18:** Der Apply-Job lädt keine Images. Fehlen Images, liefert die Vorschau `422 image_missing` mit `missingImages`. Die Oberfläche lädt sie nacheinander über den bestehenden Pull-Job (`docker.image.pull`, additiv, Registries aus der Policy, 3/min je Benutzer) und ruft danach die Vorschau erneut auf. Gründe: Der Pull bleibt eine eigene, begrenzte und auditierte Operation. Der Plan bindet unveränderliche Image-IDs. `pull_policy: always` (Tag-Update) gehört zum Update-Check mit eigener Spec.

### 11.2 Prüfschritt (synchron in `apply`)

Wie Edit-Spec §6.1 mit diesen Abweichungen:

0. Erhöhung vor Nonce (F-2b). `s.Edit != nil`. Ist der Helper unterbrochen (SIGTERM empfangen, §11.8), antwortet `apply` mit `409 busy`, **ohne** die Nonce zu verbrauchen.
0a. Parse-Platz belegen (ST-26, SA-8.1), höchstens 2 s warten, sonst `429 rate_limited` **ohne** Nonce-Verbrauch. Der Platz wird nach Schritt 3 freigegeben, auf allen Pfaden per `defer`.
1. Nonce entnehmen (`Kind=stack`, Stack-Name), `confirmName` byte-genau gleich dem Stack-Namen, sonst `403 denied`. Die Namenseingabe ist **immer** Pflicht, auch ohne ersetzenden Dienst (wie Create).
2. `!stateBroken()`, `jobs.run.TryLock()` → sonst `409 busy`.
3. **ST-33 Ein Puffer (SA-11):** `compose.yaml` wird **einmal** unter `stacks.mu` vollständig in den Speicher gelesen (≤ 256 KiB, über den Root). Zuerst muss SHA-256 dieses Puffers `draftRevision` aus `stack.json` entsprechen, sonst `409 stack_storage_invalid` und Stack `broken` (Ablagefehler, §6.2, Elena D3-F6). Danach muss `draftRevision` der Revision der Nonce entsprechen, sonst `409 stack_revision_conflict` (Entwurf seit der Vorschau geändert). Plan und `applying.yaml` entstehen ausschließlich aus genau diesem Puffer. Der Job liest `compose.yaml` **nie wieder**. Danach wird der Plan aus dem Puffer und dem aktuellen Docker- und Host-Stand neu berechnet (alle Schritte aus §9 ab 6, Parse hinter dem Semaphor aus ST-26) und der Digest verglichen → `409 conflict`.
   Lässt sich der Plan-Digest nicht berechnen (Programm- oder Serialisierungsfehler), folgt `500 internal` ohne Docker-Schreibaufruf.
4. Alle `oldId` und gefundenen Projektcontainer gegen `Locked()`/`LockedContainer()` prüfen → `409 edit_in_progress`; danach in die Sperrmenge aufnehmen.
4a. **Verzeichnis-Identität (ST-39, SA-19):** Der Prüfschritt öffnet das Stack-Verzeichnis über den Root von `stacks/` und den Namen und hält `(st_dev, st_ino)` im Plan und im Journal (`dirDev`, `dirIno`).
5. `applying.yaml` atomar aus dem Puffer schreiben, Journal `prepared`, Audit `stack_apply_start` (nennt alle Dienste mit Aktion und die Dienste mit `rollback_data_compat`, E8), `202 {"jobId"}`.

### 11.3 Schritte des Jobs

„Absicht zuerst“ und „Wahrheit aus Docker“ (B4) gelten für jeden Schritt. Jeder Docker-Aufruf hat einen eigenen Timeout (Werte wie Edit-Spec §6.2).

| # | Phase | Inhalt |
|---|---|---|
| 1 | `networks` | Je fehlendem Projektnetzwerk: Netlink-Prüfung nach ST-20 Regeln 5–7 **unmittelbar davor**, Intent mit Netzwerkname ins Journal, `POST /networks/create`, ID ins Journal, dann `GET /networks/{id}` und Prüfung des tatsächlichen Subnetzes (ST-20 Regel 8). **Exakter Abgleich mit dem gesendeten Body (D4):** `Labels`, `Internal`, `EnableIPv6`, Treiber, `Scope`, IPAM (Treiber, Subnetze, Gateways, IP-Ranges) und `Options` (zulässig ist nur der von Docker gesetzte Schlüssel für den Bridge-Namen `br-<id12>`). Bei einer Abweichung: `network_config_changed`, das Netzwerk wird sofort über die ID entfernt (ST-29), danach Rollback |
| 2 | `volumes` | Je fehlendem Projekt-Volume: Intent, `POST /volumes/create`. Existiert es inzwischen ohne passende Labels → Fehler → Rollback |
| 3 | `services` | Dienste in `order`. `unchanged`: nichts. `start`: geprüfter Start (Bind-Prüfung vor/nach Start) und Laufprüfung wie Schritt 6 der Edit-Spec. `create`: Create-Spec §5.1 Schritte 1–3. `replace`: Edit-Spec §6.2 Schritte 1–6 (Restart-Policy aus, Stopp, Umbenennen in `<name>-dockpit-bak-<8hex>`, Image-ID erneut prüfen (M-4), `create`, `start`, Laufprüfung mit mountinfo). Ein Dienst gilt erst als fertig, wenn er `verified` ist. Ein abhängiger Dienst mit `service_healthy` startet erst danach, mit `service_started` sobald der Vorgänger läuft. **Warten auf `service_healthy` (SA-10.2):** höchstens `waitSeconds` des Ziel-Dienstes ab dessen Start, auch wenn sein `start_period` länger ist. Ist das Ziel bis dahin nicht `healthy`, folgt ein Rollback mit `msgNotReady` und dem Ziel-Dienst. Die Vorschau warnt mit `healthcheck_start_period_exceeds_wait`, wenn `start_period` > `waitSeconds` ist |
| 4 | `committing` | **Vor jedem Schreiben** in das Stack-Verzeichnis (`applying.yaml` löschen oder umbenennen, `deployed.yaml`, `stack.json`) öffnet der Job das Verzeichnis **neu** über den Root von `stacks/` und den Namen und vergleicht `(st_dev, st_ino)` mit `dirDev`/`dirIno` aus dem Prüfschritt (ST-39). Bei einer Abweichung oder einem fehlenden Verzeichnis folgt `stack_storage_invalid`: vor dem ersten Commit-Schreiben ein Rollback nach §11.4, danach kein weiterer Commit-Schritt; Ergebnis `rollback_failed` mit `code=stack_storage_invalid`, das Journal bleibt, und bis zur Prüfung durch den Admin gilt `409 busy` (Abhilfe in `INSTALL.md`). Dasselbe gilt für das Löschen von `applying.yaml` im Rollback und für die Recovery. Je ersetztem Dienst: Sicherung entfernen (`DELETE ?v=false&force=false`) bzw. mit `keepBackup` in `backups.json` (Edit-Spec §6.4). Dann unter `stacks.mu`: `applying.yaml` → `deployed.yaml` (rename), anschließend **Read-Modify-Write** von `stack.json` (frisch lesen, nur `deployed*`, `deployedServices`, `lastJobId`, `lastOutcome` ändern, atomar schreiben), damit ein paralleles `save` (`draft*`) nicht überschrieben wird (SA-11). Die Werte für `deployedServices` stehen im Journal (SA-12 c) |
| 5 | `committed` | Journal löschen, Sperren frei, Audit `stack_apply_end` `applied` |

Unterbrechung: Ein ersetzter Dienst ist von seinem Stopp bis `verified` nicht erreichbar. Abhängige Dienste laufen in dieser Zeit weiter und verlieren gegebenenfalls ihre Verbindung. Die Vorschau zeigt `downtime` je Dienst.

### 11.4 Teilfehler und Rollback (ST-19)

**Ganz oder gar nicht (Nutzerentscheidung U3):** Scheitert irgendein Schritt 1–3 (auch Kontextabbruch oder Überschreiten des Job-Budgets), macht der Job **alle** Änderungen dieses Jobs in umgekehrter Reihenfolge rückgängig. Beim Shutdown gilt §11.8. Die Sicherungen bleiben bis zum Commit erhalten. Das ermöglicht den Rollback auch für Dienste, die schon `verified` waren.

| Erledigte Aktion | Rollback |
|---|---|
| `replace` | Edit-Spec §6.2 Rollback ab `check_old`: neuen Container nur über `newId` + Job-Label entfernen, Sicherung zurückbenennen, Restart-Policy wiederherstellen, starten, wenn er lief |
| `create` | nur den eigenen Container (ID + Job-Label, bzw. genau ein Label-Treffer), Create-Spec §5.1 |
| `start` | wieder stoppen (`stop?t=<StopTimeout>`), weil er vorher gestoppt war |
| Netzwerk angelegt | `DELETE /networks/{id}` nur, wenn das Netzwerk das Job-Label dieses Jobs trägt und keine Container mehr angeschlossen sind; sonst stehen lassen, Hinweis `network_kept` |
| Volume angelegt | **nie löschen**, Hinweis `volumes_created_kept` (leer oder mit Daten aus der Laufprüfung) |

`applying.yaml` wird gelöscht, `deployed.yaml` und `stack.json` bleiben unverändert. Ergebnis `rolled_back` mit festem Text und dem auslösenden Dienst und Schritt. Scheitert der Rollback, gilt Edit-Spec §6.2 Punkte 5–6: `rollback_failed`, Journal bleibt, `409 busy` für alle Jobs bis zur Recovery, Wiederholung mit `force=false`.

**ST-34 Rollback-Kontext (SA-10):** Der Rollback läuft auf `context.WithoutCancel(jobCtx)` mit einem **eigenen Budget** `StackRollbackBudget`. Die Vorschau berechnet es aus dem Plan als Summe der Schritte je erledigter Aktion:
- `replace`: neuen Container mit `force=true` entfernen 30 s, umbenennen 10 s, Restart-Policy 10 s, starten 30 s, also 80 s
- `create`: 30 s
- `start`: Stopp-Timeout des Containers + 15 s
- je Netzwerk: 20 s

Zur Summe kommt ein Grundwert von 30 s (D4). Das Budget ist auf 30 min begrenzt. Liegt es darüber, lehnt die Vorschau mit `stack_budget_exceeded` ab (ST-31). Wird das Budget im Lauf überschritten, endet der Job mit `rollback_failed`, und das Journal bleibt für die Recovery stehen.

Bekanntes Risiko (E8, akzeptiert): Ein neuer Dienst kann während der Laufprüfung Daten in Volumes verändern, etwa durch eine Datenbankmigration. Der Rollback startet dann die alte Version auf migrierten Daten. Dasselbe gilt schon für Edit. Bei Stacks betrifft es mehrere Dienste. Gegenmaßnahmen:
- Die Vorschau zeigt bei `replace` mit benannten Volumes oder Binds die Warnung `rollback_data_compat` je Dienst gut sichtbar.
- Das Audit `stack_apply_start` nennt die betroffenen Dienste.
- Die Meldung bei `rolled_back` sagt ausdrücklich, dass Daten bereits migriert sein können (§11.6).
- Kein automatischer erneuter Versuch.
- `keepBackup` wird angeboten (U7).

### 11.5 Journal und Recovery

- Datei `edit-journal/stack-<jobId>.json` (`^stack-[A-Za-z0-9_-]{22}\.json$`), **Version 3, `kind="stack"`** Pflicht. `reJournalFile` wird erweitert. Kreuzkombinationen (v3 unter anderem Namen, `jobId` ungleich Dateiname) → ungültiger Eintrag → alle Jobs `409 busy` (M-1/M-2 sinngemäß). Ein älterer Helper sieht die Datei als fremd → `busy` (fail closed, Abhilfe in `INSTALL.md`).
- Inhalt (≤ 64 KiB, keine Env- oder Labelwerte, kein YAML): `version`, `kind`, `jobId`, `user`, `stack`, `revision`, `planHash`, `keepBackup`, `phase`, `intent`, `startedAt`, `networksCreated[{name,id}]` (der Name steht schon mit dem Intent, die ID nach dem Aufruf), `volumesCreated[]`, `services[{service, action, phase, intent, oldId, oldName, backupName, oldWasRunning, oldRestartPolicy, stopTimeout, newId, imageId, configHash, containerName, image}]`. Aus den letzten vier Feldern entsteht beim Commit `deployedServices` (SA-7, SA-12 c).
- Recovery zu denselben Zeitpunkten wie Edit-Spec §6.3: Phase vor `committing` → Rollback nach §11.4, jeder Schritt nach Ist-Zustand in Docker. `committing` → Commit idempotent abschließen. Audit `recover`, Benutzer `system`, `Kind=stack`.
- **ST-35 Recovery-Sonderfälle (SA-12):**
  - **(a) Netzwerk angelegt, ID nicht im Journal** (Absturz zwischen `POST /networks/create` und dem Journal-Schreiben): Die Recovery sucht über `GET /networks?filters=` mit `io.dockpit.edit.job=<jobId>` **und** `com.docker.compose.project=<stack>` und akzeptiert nur Treffer, deren Name gleich dem Namen aus dem Intent ist. Genau ein Treffer → wie ein angelegtes Netzwerk behandeln (entfernen nach ST-29). Mehrere Treffer → nichts entfernen, `rollback_failed`. Kein Treffer → nichts angelegt.
  - **(b) Netzwerk entfernen** nur nach ST-29: volle 64-hex-ID, vorheriger Inspect, eigenes Job-Label, keine Container, nie über den Namen.
  - **(c) Absturz zwischen `rename` nach `deployed.yaml` und dem Schreiben von `stack.json`:** Die Recovery erkennt `phase=committing`, `applying.yaml` fehlt, und `deployed.yaml` hat die Revision aus dem Journal. Dann schreibt sie `stack.json` per Read-Modify-Write aus dem Journal (`deployedRevision`, `deployedAt` = Zeit der Recovery, `deployedBy` = Benutzer aus dem Journal, `deployedServices`, `lastJobId`, `lastOutcome=applied`). Passt die Revision von `deployed.yaml` nicht, wird nichts geschrieben, der Stack wird `broken` (fail closed).
- `backups.json`, Aufräumlauf und Sicherungsnamen bleiben unverändert (Edit-Spec §6.4).

### 11.6 Status `GET /v1/docker/stack-jobs/{jobId}`

```json
{
  "jobId": "…", "kind": "stack", "stack": "media",
  "phase": "services", "outcome": null,
  "currentService": "app",
  "services": [{ "service": "db", "action": "unchanged", "phase": "verified" },
               { "service": "app", "action": "replace", "phase": "new_started" }],
  "code": "", "message": "", "step": "", "notes": []
}
```

`phase` ∈ `prepared`, `networks`, `volumes`, `services`, `committing`, `committed`, `rolling_back`. `outcome` ∈ `null`, `applied`, `rolled_back`, `rollback_failed`, `interrupted` (§11.8). Nach einem Rollback bleibt `phase=rolling_back` stehen, auch wenn `outcome` gesetzt ist. `currentService` nennt dann den Dienst, der den Rollback ausgelöst hat (leer, wenn kein Dienst beteiligt war).

**`step` (D4-6):** der fehlgeschlagene Schritt, leer ohne Fehler. Werte nur aus einem festen Katalog: alle Journal-Intents (§11.5) sowie `network_check`, `network_verify`, `check_binds`, `commit` und `unknown`. Dazu kommen die Phasennamen `networks`, `volumes` und `services`. Der Helper setzt sie, wenn er das Journal beim Phasenwechsel nicht schreiben kann (D5-3, von Elena am 2026-11-29 akzeptiert). Der Katalog bleibt fest und fail closed. Maßgeblich ist `backend/internal/dockeredit/stack_catalog.go`. `dockpitd` setzt `step` auf eine Whitelist (wie `code`, §14). Ein unbekannter Wert ergibt `502 docker_error`.

**Abfrage ohne Verlängerung:** Die Helper-Route `GET /v1/docker/stack-jobs/{jobId}` prüft die Erhöhung mit `peek()` und verlängert sie nicht (wie `RequireElevatedNoExtend` in `dockpitd`, §15). Ein unbekannter Job und der Job eines anderen Benutzers ergeben dieselbe Antwort `404 not_found`. Dienstphasen wie Edit-Spec §3.4 bzw. Create-Spec §5.1. `message` aus festem Katalog. Die Meldung bei `rolled_back` lautet sinngemäß: „Stack wurde nicht bereitgestellt, alle Dienste wurden zurückgesetzt. Neue Dienstversionen können Daten in Volumes bereits migriert haben. Prüfe die betroffenen Dienste.“ Sie wird nur angezeigt, wenn mindestens ein Dienst mit `rollback_data_compat` bereits gestartet war, sonst ohne den zweiten Satz (E8, Text Jelena). `notes` ⊂ {`backup_not_removed`, `backup_not_listed`, `network_kept`, `volumes_created_kept`, `image_changed`}. Bei Laufzeitfehlern `exitCode` und `lastState` des gescheiterten Dienstes wie Create-Spec §5.4.

### 11.7 Zeitbudget (ST-31, SA-10)

| Element | Wert |
|---|---|
| Je Dienst | Edit-Spec §6.2 (Stopp ≤ 315 s, `waitSeconds` ≤ 120 s, übrige Aufrufe ≤ 30 s) |
| Gesamter Job (vorwärts) | 45 min, danach Abbruch mit Rollback (Ergebnis `rolled_back` mit `code=timeout`, §16) |
| Rollback | eigenes Budget auf `context.WithoutCancel`: Grundwert 30 s **zusätzlich** zur ST-34-Summe, höchstens 30 min. Bei Überschreitung `rollback_failed`; danach wird nur noch mit `force=false` entfernt |
| `apply`-Prüfschritt | ≤ 25 s (wie Vorschau) |

**Worst-Case-Berechnung in der Vorschau:** Summe über alle Aktionen:
- `replace`: Restart-Policy 10 s + Stopp (`StopTimeout` des alten Containers, sonst 10 s, + 15 s) + Umbenennen 10 s + Image-Prüfung 5 s + `create` 30 s + `start` 30 s + `waitSeconds`
- `create`: `create` 30 s + `start` 30 s + `waitSeconds`
- `start`: 30 s + `waitSeconds`
- je Netzwerk 30 s, je Volume 30 s
- Commit 30 s je Sicherung

Liegt die Summe über 45 min oder das Rollback-Budget über 30 min → `422 stack_budget_exceeded`. Der Nutzer verkleinert dann `waitSeconds` oder teilt den Stack.

Der Job hält `jobs.run` bis zum Endzustand. Bearbeiten, Anlegen, Entfernen, geprüfter Start und Aufräumen erhalten in dieser Zeit `409 busy`. Das ist akzeptiert (E3). `list`, `status`, `job`, `get` und `validate` bleiben verfügbar.

### 11.8 Shutdown (SA-10)

Die Helper-Unit setzt `TimeoutStopSec=70s` (`packaging/dockpit-helper.service`), der Helper `ShutdownGrace` = 56 s (`helperapi/serve.go`). Ein vollständiger Rollback eines Stacks passt **nicht** in dieses Fenster. Deshalb gilt bei SIGTERM:

1. Der laufende Docker-Aufruf wird zu Ende geführt (er hat seinen eigenen Timeout ≤ 30 s). Ein laufender Stopp (bis 300 s) wird **nicht** auf `ShutdownGrace` gekürzt. Der Helper wartet höchstens 66 s ab SIGTERM (unter `TimeoutStopSec=70s`). Ist der Aufruf bis dahin nicht fertig, beendet systemd den Prozess, und die Recovery übernimmt über den Journal-Intent (§11.5). Nach der Unterbrechung antwortet `apply` mit `409 busy`, ohne die Nonce zu verbrauchen (§11.2 Schritt 0).
2. Danach beginnt **kein** neuer Schritt, weder vorwärts noch Rollback.
3. Das Ergebnis des letzten Aufrufs wird ins Journal geschrieben (fsync). Das Journal bleibt stehen, `outcome=interrupted`, Audit `stack_apply_end` mit `interrupted`.
4. Beim nächsten Start übernimmt die Recovery (§11.5): vor `committing` Rollback, in `committing` Abschluss.

**Recovery eines Stack-Journals (SA-10.1):**
- Dieselbe Regel gilt für die Recovery: Nach SIGTERM beginnt sie keinen neuen Schritt, und das Journal bleibt stehen.
- Die Recovery läuft mit dem Budget aus ST-34, berechnet aus dem Journal (Aktionen und Netzwerke).
- Ist das Budget überschritten, endet sie mit `rollback_failed`. Das Journal bleibt, und die nächste Wartungsrunde (nach 6 h oder beim nächsten Start) versucht es erneut. Entfernt wird dabei nur noch mit `force=false` (wie Edit-Spec §6.2 Punkt 6).
- Audit `recover` mit Ergebnis `rollback_failed` bzw. `interrupted`.

Bis dahin gilt `409 busy` für alle Jobs. Für Stack-Jobs ersetzt diese Regel die Formulierung „Rollback auch bei Kontextabbruch“ aus Edit-Spec §6.2, soweit der Abbruch vom Shutdown kommt. Für Edit und Create gilt weiter deren Spec.

## 12. Liste und Dienststatus

**ST-36 Billig und ohne Geheimnisse (SA-7, E7):** `list` und `status` lesen nur `stack.json` (strikt, inklusive `deployedServices`) und die Containerliste von Docker mit Label-Filter. Sie parsen **kein** YAML, greifen nicht auf mountinfo, `/proc/net` oder Netlink zu und nehmen keine Job-Sperre. Single-Flight und Cache ≥ 2 s nach §8.

`GET /v1/docker/stacks`:

```json
{
  "stacks": [
    {
      "name": "media", "state": "ok", "deployed": true, "draftDiffersFromDeployed": false,
      "lastOutcome": "applied", "applying": false,
      "services": [
        { "service": "app", "containerName": "media-app-1", "image": "ghcr.io/x/app:2.1",
          "state": "running", "health": "healthy", "sync": "in_sync" }
      ],
      "orphanedServices": 0
    }
  ],
  "unmanagedProjects": ["nextcloud"]
}
```

- **Ausgabe nur** (E7): Namen (Stack, Dienst, Container), Zustände, Health, `sync`, Anzahlen und Image-**Referenzen**. Keine Container-IDs, keine Image-IDs, keine Ports, Mounts, Labels oder Env.
- Dienste aus `deployedServices`. `state` ∈ `running`, `exited`, `created`, `paused`, `restarting`, `removing`, `dead`, `missing`. `health` ∈ `healthy`, `unhealthy`, `starting`, `none`, aus dem `Status`-Text der Containerliste nach festem Muster (VM prüfen, sonst `none`). Keine Docker-Rohtexte.
- `sync` ∈ `in_sync` (Label `com.docker.compose.config-hash` == `deployedServices[].configHash` **und** `.ImageID` == `deployedServices[].imageId`), `drift` (eines davon weicht ab, etwa nach `docker compose up` auf der Konsole oder nach Watchtower), `unknown` (Container fehlt oder Labels unvollständig). Ein Container zählt nur nach ST-30 (beide Labels gleich dem Stack-Namen, Service-Label vorhanden).
- `orphanedServices`: Anzahl der Container nach ST-30, deren Dienst nicht in `deployedServices` steht.
- `unmanagedProjects`: Projektnamen aus `com.docker.compose.project` ohne Dockpit-Stack, nur wenn sie RM-4 erfüllen, höchstens 64. Quelle für die Projektauswahl beim Import.
- Budget 5 s. Docker nicht erreichbar → Stacks mit `services: []` und `dockerUnavailable: true`.
- `GET /v1/docker/stacks/{name}/status` liefert denselben Eintrag für einen Stack aus demselben Cache.

## 13. Sperren und Wechselwirkungen

| Gegenspieler | Mechanik | Ergebnis |
|---|---|---|
| Edit-, Create-, Remove-Job, geprüfter Start, Recovery, Aufräumlauf | gemeinsame Job-Sperre `jobs.run` | höchstens ein schreibender Vorgang helperweit, sonst `409 busy` |
| Start/Stopp/Neustart über den Proxy | Sperrmenge (alte und neue IDs) und Label-Sperre S-3 (Job-Label) | `409 edit in progress` während des Jobs |
| Einzel-Bearbeiten eines Stack-Containers | `compose_managed` (Edit-Spec §3.1, RM-18) | nicht bearbeitbar, Oberfläche leitet zum Stack-Editor |
| Einzel-Entfernen eines Stack-Containers | `StackManaged` (RM-7) | `422 remove_refused` bleibt |
| Geprüfter Start eines Stack-Containers | Job-Label `io.dockpit.edit.job` | Start/Restart laufen über `CheckedStart` (Bind-Prüfung) |
| Image-Pull | eigene Sperre `pulls.run` | unabhängig. Ein Tag, der sich zwischen Vorschau und `create` ändert, ergibt `image_changed` → Rollback |
| `save` während eines Apply | Mutex `stacks.mu` nur für Dateien | erlaubt. Der Job arbeitet auf `applying.yaml`. Danach ist der Entwurf wieder „abweichend“ |
| Zwei Vorschauen desselben Stacks | `stackGate` | je Benutzer nur eine gleichzeitig. Die spätere Nonce bleibt gültig, bis eine verbraucht ist. Die zweite scheitert dann am Plan-Digest (`409 conflict`) |
| Offenes Stack-Journal | `stateBroken`/offene Einträge | `409 busy` für alle Jobs bis zur Recovery |
| `list`, `status`, `job`, `get`, `validate` während eines Jobs | nehmen `jobs.run` nicht (E3) | verfügbar; `list`/`status` aus dem Cache (ST-36) |

## 14. Fehlercodes

Feste Whitelist in `dockpitd` (wie RM-6). Jede andere Kombination wird zu `502 docker_error`. **Neue Codes** brauchen je einen Eintrag `errors.<code>` in `frontend/src/…/de.json`, Befundcodes je einen Eintrag `stackFindings.<code>` (Jelena).

| HTTP | Code | Bedeutung |
|---|---|---|
| 400 | `bad_request` / `invalid_input` | Pfad, Body, Content-Type (415) |
| 403 | `elevation_required`, `denied` | bestehend |
| 404 | `stack_not_found` *(neu)* | Stack existiert nicht |
| 409 | `stack_exists` *(neu)* | Anlegen eines vorhandenen Namens |
| 409 | `stack_revision_conflict` *(neu)* | Entwurf wurde inzwischen geändert: Die Revision des Clients (bzw. der Nonce) passt nicht zu `draftRevision` (parallele Bearbeitung) |
| 409 | `stack_name_foreign` *(neu)* | Compose-Projekt mit diesem Namen muss vor dem Bearbeiten importiert werden |
| 409 | `stack_state_ambiguous` *(neu)* | mehrere Container je Dienst |
| 409 | `stack_service_state` *(neu)*, + `service`, `state` | Dienst `paused`, `restarting`, `removing`, `dead` |
| 409 | `stack_storage_invalid` *(neu)* | Ablage des Stacks unbrauchbar (u. a. Hash des Entwurfs passt nicht zu `draftRevision` oder Hash von `deployed.yaml` nicht zu `deployedRevision`, §6.2), unerwarteter Eintrag bei `discard`, Stack-Verzeichnis während eines Jobs ersetzt (ST-39); im Jobstatus als `code` |
| 409 | `stack_deployed` *(neu)* | `discard` für einen Stack, der bereitgestellt wurde oder Docker-Ressourcen hat (§8.4) |
| 404 | `not_found` *(neu für Stack-Jobs)* | unbekannter Job bzw. Job eines anderen Benutzers, beides mit derselben Antwort (§11.6) |
| 409 | `busy`, `conflict`, `port_in_use` | bestehend; `busy` auch nach SIGTERM ohne Nonce-Verbrauch (§11.8) |
| 409 | `edit_in_progress` *(neu für Stacks)* | Container des Plans ist von einem anderen Vorgang gesperrt (§11.2 Schritt 4) |
| 500 | `internal` | Programmfehler, etwa Plan-Digest nicht berechenbar (§11.2 Schritt 3) oder Systemlabel in `BuildStack` (ST-T-57) |
| 422 | `yaml_invalid` *(neu)*, + `findings` | Größe, Kodierung, Syntax, Verschachtelung |
| 422 | `stack_invalid` *(neu)*, + `findings` | Teilmenge, Härtung ab Stufe 4, Bezüge, Netzwerke, Volumes |
| 422 | `stack_limit` *(neu)* | mehr als 64 Stacks |
| 422 | `stack_unsupported` *(neu)* | API < 1.44, Rootless, `dockerd` in fremdem Namespace, fehlgeschlagene Host-Prüfungen (z. B. Netlink nicht lesbar), unbrauchbare Image-Inspect-Antwort |
| 422 | `stack_budget_exceeded` *(neu)*, + `estimatedSeconds`, `budgetSeconds` | Worst-Case-Dauer des Jobs oder des Rollbacks über dem Budget (ST-31, SA-10) |
| 422 | `policy_violation`, `invalid_input`, `image_missing` (+ `missingImages`), `no_changes` | bestehend, `findings` je Dienst |
| 429 | `rate_limited`, `too_many_confirmations` | bestehend |
| 502 | `docker_error`, `helper_unavailable` | bestehend |
| 503 | `stack_unavailable` *(neu)* | Edit-Modul aus, `stacks/` unbrauchbar (ST-28) oder Route im Helper fehlt |
| 503 | `docker_unavailable` | bestehend |

**Neue Befundcodes** (in `findings`; jeder braucht `stackFindings.<code>`): `yaml_too_large`, `yaml_encoding` (auch für die Zeichen aus ST-25, mit Position), `yaml_empty`, `yaml_too_deep`, `yaml_syntax`, `yaml_multi_document`, `yaml_too_many_nodes`, `yaml_anchor`, `yaml_alias`, `yaml_merge_key`, `yaml_tag`, `yaml_complex_key`, `yaml_duplicate_key`, `findings_truncated`, `type_invalid`, `key_unsupported`, `required_missing`, `service_limit`, `service_name_invalid`, `project_name_mismatch`, `version_obsolete` (Hinweis), `container_name_duplicate`, `command_string_unsupported` (ST-21), `env_passthrough_unsupported`, `env_duplicate`, `label_duplicate`, `extra_host_duplicate`, `invalid_value`, `interpolation_unsupported`, `network_mode_unsupported`, `bind_relative`, `anonymous_volume_unsupported`, `volume_unknown`, `value_conflict`, `privileged_forbidden`, `pull_policy_unsupported`, `depends_on_unknown`, `depends_on_cycle`, `depends_on_condition_unsupported`, `depends_on_requires_healthcheck`, `network_unknown`, `network_external_missing`, `network_driver_unsupported`, `network_name_conflict`, `network_config_changed`, `network_subnet_overlap` (ST-20 Regeln 6, 7; auch als Jobstatus-`code` nach `create`, SA-1.2), `network_subnet_host_overlap` (ST-20 Regel 5; auch Jobstatus-`code`), `network_subnet_not_private`, `network_ipv6_requires_subnet`, `network_key_invalid`, `volume_key_invalid`, `volume_external_missing`, `volume_name_conflict`, `env_file_outside_project` (Import, §7.5.1: `env_file` absolut oder außerhalb von Projektordner und `secretRoots`). Dazu kommen alle bestehenden Codes aus `violation.go`.

**Neue Fehlercodes außerhalb von `findings`, die das Frontend als `errors.<code>` braucht:** `stack_not_found`, `stack_exists`, `stack_revision_conflict`, `stack_name_foreign`, `stack_state_ambiguous`, `stack_service_state`, `stack_storage_invalid`, `stack_deployed`, `yaml_invalid`, `stack_invalid`, `stack_limit`, `stack_unsupported`, `stack_budget_exceeded`, `stack_unavailable`, `edit_in_progress`, `not_found`. Jobstatus zusätzlich: `outcome=interrupted`, als `code` unter anderem `network_config_changed` (Abgleich nach `networks/create`, §11.3 Schritt 1), `timeout` (§11.7), die Netzwerkcodes aus SA-1.2 und `stack_storage_invalid`, dazu das Feld `step` (Katalog §11.6). `dockpitd` setzt `code` und `step` auf eine Whitelist; `de.json` braucht je Code und Schritt einen Eintrag.

**Neue Warnungen:** `orphaned_services`, `diff_unavailable`, `rollback_data_compat`, `healthcheck_start_period_exceeds_wait` (SA-10.2), sowie die bestehenden Warnungen aus Edit und Create je Dienst.

Docker-Rohtexte nur gekürzt und bereinigt im Helper-Log (Pull-Spec §6.4).

## 15. `dockpitd`: öffentliche API

Konvention wie die bestehenden Docker-Routen: Präfix **`/api/docker/stacks`**. Der Auftrag nennt `/api/v1/stacks`, die übrigen Routen von `dockpitd` haben aber kein `v1` (`/api/docker/containers/…`, `/api/docker/images/pull`). Diese Spec folgt der bestehenden Konvention (Abweichung gemeldet).

| Route | Stufe | Helper |
|---|---|---|
| `GET /api/docker/stacks` | Sitzung | `list` |
| `GET /api/docker/stacks/{name}/status` | Sitzung | `status` |
| `GET /api/docker/stacks/{name}` | Verwaltungszugriff | `get` |
| `PUT /api/docker/stacks/{name}` | Verwaltungszugriff + CSRF + Origin, Body ≤ 1600 KiB | `save` |
| `POST /api/docker/stacks/{name}/validate` | Verwaltungszugriff + CSRF + Origin, Body ≤ 1600 KiB | `validate` |
| `POST /api/docker/stacks/{name}/preview` | Verwaltungszugriff + CSRF + Origin, Body ≤ 1 KiB | `preview` |
| `POST /api/docker/stacks/{name}/apply` | Verwaltungszugriff + CSRF + Origin, Body ≤ 1 KiB | `apply` |
| `POST /api/docker/stacks/{name}/discard/preview` | Verwaltungszugriff + CSRF + Origin, leerer Body | `discard.preview` |
| `POST /api/docker/stacks/{name}/discard` | Verwaltungszugriff + CSRF + Origin, Body ≤ 1 KiB | `discard` |
| `GET /api/docker/stack-jobs/{jobId}` | Verwaltungszugriff **ohne Verlängerung** (`RequireElevatedNoExtend`, IP-1) | `job` |

- `dockpitd` prüft `{name}` gegen die Regex aus §6.1 und YAML-Feld auf ≤ 256 KiB und gültiges UTF-8. Bodies werden neu serialisiert weitergeleitet. Nonces werden weder gespeichert noch protokolliert. YAML-Inhalte erscheinen nie in Logs oder Audit von `dockpitd`.
- Eigener Helper-Client für Stack-Routen mit 30 s Timeout (Vorschau-Budget 25 s). `save`/`validate` brauchen ein eigenes Body-Limit, die globale Grenze von 4 KiB gilt hier nicht.
- **ST-37 Große Bodies (SA-18):**
  - Der `http.MaxBytesReader` mit 1600 KiB wird **erst nach** `Require` (Sitzung) und `RequireElevated` angewendet. Vorher gilt die globale Grenze von 4 KiB. Unangemeldete oder nicht erhöhte Anfragen können also keine großen Bodies einspeisen.
  - Höchstens **2** große Bodies (`save`, `validate`) werden in `dockpitd` gleichzeitig gelesen und dekodiert (Semaphor). Weitere erhalten sofort `429 rate_limited` mit `Retry-After: 2`.
  - Die Projektion von `get` prüft das YAML im Feld `draft.yaml`: gültiges UTF-8, ≤ 256 KiB, sonst `502 docker_error`.
  - `Cache-Control: no-store` auf `get` und `preview` (E5).
- **Projektion mit Prüfung** (wie RM-10): Codes nur aus §14; Namen, Dienstnamen und Containernamen nach ihren Regexen; IDs `^[a-f0-9]{64}$`; Image-IDs `^sha256:[a-f0-9]{64}$`; `findings[].path` ≤ 256 Byte, gültiges UTF-8 ohne Steuerzeichen, `line`/`column` Ganzzahlen ≥ 0; Listen innerhalb der Grenzen aus §8; `unmanagedProjects` nach RM-4. Abweichung → `502 docker_error`.
- Ein `403 elevation_required` vom Helper ruft `RejectElevation` auf. Ein Mux-`404` vom Helper ergibt `503 stack_unavailable`.
- Status-Polling: Die Oberfläche fragt `stack-jobs/{jobId}` jede Sekunde ab. Ein SSE-Stream ist in Phase D nicht vorgesehen.

## 16. Audit

Helper-Senke `EditAudit` mit `Kind="stack"`. `dockpitd` schreibt `docker_stack_get|save|validate|preview|apply_start|apply_end|discard_preview|discard`. Der Helper schreibt dieselben Namen mit dem Präfix `helper_` sowie `recover` und `denied`. Ein Regressionstest stellt sicher, dass alle bestehenden Ereignisnamen unverändert bleiben (RM-13).

| Feld | Inhalt |
|---|---|
| Zeit, Benutzer, Request-ID, Stack-Name | immer |
| `revision`, `deployedRevision` | `save`, `preview`, `apply_*` |
| `findings` | nur Codes und Pfade, nie Werte |
| je Dienst | Aktion, Containername, `oldId`/`newId`, Image-Referenz und Image-ID alt → neu, privilegrelevante Werte nach M3 (Mounts, `capAdd`/`capDrop`, Geräte, Netzwerkmodus und Netzwerke, Ports, `user`, `securityOpt`, `restartPolicy`, privilegiert wirkende Label-**Schlüssel**), begrenzt mit `Bound()` |
| Netzwerke/Volumes | angelegte Namen, Subnetze |
| Ergebnis | `success`, `denied`, `invalid`, `policy_violation`, `conflict`, `busy`, `rate_limited`, `unavailable`, `budget_exceeded`, `applied`, `rolled_back`, `rollback_failed`, `interrupted`, `discarded`. `timeout` ist **kein** eigenes Ergebnis: Überschreitet der Job sein Budget, lautet das Ergebnis `rolled_back` mit `code=timeout` (D4-6) |
| `apply_start` | zusätzlich die Liste der Dienste mit `rollback_data_compat` und `keepBackup` (E8); die Aktion je Dienst als `<dienst>:<aktion>`; alle geänderten Pfade als `services.<dienst>.<pfad>` (nur Pfade, Werte nur, wo sie nicht sensibel sind, nach M3) |
| `apply_end` | `jobId`, Dauer, fehlgeschlagener Dienst und Schritt (`step`, §11.6), `code`; je Dienst `services.<dienst>.container=[oldId,newId]`; je angelegtem Netzwerk `networks.<name>` mit den von Docker zugeteilten Subnetzen |
| **Nie** | YAML-Inhalt, Env- und Labelwerte, `command`, `entrypoint`, `healthcheck.test`, Token, Nonces |

`get` wird auditiert, weil der Entwurf Geheimnisse enthalten kann (wie Edit-`inspect`).

**Audit-Spur für `apply` (D5-2, Elena 2026-11-29):**
- Maßgeblich sind die Helper-Einträge `helper_docker_stack_apply_start` und `helper_docker_stack_apply_end`. Nur sie enthalten Plan, Dienste und Pfade nach der Tabelle oben.
- `dockpitd` kennt nur die Nonce, nicht den Plan. Es schreibt `docker_stack_apply_start` deshalb nur mit Name, `jobId` und Ergebnis.
- `docker_stack_apply_end` in `dockpitd` heißt „vom Browser gesehen“. Er entsteht einmal, wenn eine Statusabfrage einen Endzustand sieht. `dockpitd` merkt sich dafür die letzten 64 Job-IDs im Speicher. Felder: `job`, `outcome`, `step`, `codes`, `note`.
- Der Eintrag kann fehlen (Polling beendet) oder nach einem Neustart von `dockpitd` doppelt vorkommen. Zugeordnet wird über `jobId`.
- Statusabfragen auf `stack-jobs` werden in `dockpitd` nicht auditiert (D5-5, akzeptiert).

## 17. Frontend (Vertrag, Details Kilian, Isabel, Jelena)

- **Navigation:** Hauptmenüpunkt „Stacks“ neben „Container“. Routen `/stacks` (Liste), `/stacks/new` (Name + leeres YAML-Gerüst), `/stacks/:name` (Editor), lazy geladen.
- **Liste:** je Stack Name, Zustand, Dienste mit Status- und Health-Chip, Hinweis „Entwurf nicht bereitgestellt“, `drift` als Warnung („außerhalb von Dockpit geändert“), verwaiste Dienste als Anzahl. Ein eigener Abschnitt „Nicht von Dockpit verwaltet“ zeigt `unmanagedProjects` mit einer Importaktion je unterstütztem Projekt. Die Liste ist ohne Verwaltungszugriff sichtbar.
- **Geheimnisse im Browser (E5):** Der Entwurf liegt nur im Speicher der Editor-Komponente. Kein `localStorage`/`sessionStorage`/IndexedDB, nichts in URL oder Query, kein Autosave, kein Übernehmen in einen globalen Store. Beim Verlassen der Route wird der Inhalt verworfen.
- **Editor (Phase D):** `<textarea>` mit Monospace-Schrift, `spellcheck="false"`, Tab-Taste fügt zwei Leerzeichen ein, Zeilen-/Spaltenanzeige. CodeMirror folgt in Phase F. Öffnen verlangt Verwaltungszugriff (`get`). Buttons „Speichern“, „Prüfen“, „Vorschau und bereitstellen“. Ungespeicherte Änderungen: Rückfrage beim Verlassen. „Vorschau“ ist nur bei gespeichertem, unverändertem Entwurf aktiv.
- **Befunde:** Liste mit Code-Text, Pfad und `Zeile:Spalte`. Ein Klick setzt die Auswahl im Textfeld auf die Zeile. Befunde beim Speichern werden angezeigt, blockieren das Speichern aber nicht (§8.1).
- **Fehlende Images:** Bei `image_missing` je Image die bestehende Komponente `app-image-pull` nacheinander, danach automatisch erneute Vorschau.
- **Vorschau-/Bestätigungsdialog** (`role="alertdialog"`): Reihenfolge, je Dienst Aktion (Neu, Ersetzen, Starten, Unverändert) mit Änderungen (sensible Werte maskiert), Unterbrechung, „Geht verloren“ (beschreibbare Schicht) und „Bleibt erhalten“ (Volumes, Binds), neue Netzwerke und Volumes, verwaiste Dienste mit Hinweis auf Phase E, Warnungen, aufklappbare Aufrufliste, Countdown der Nonce, Namenseingabe byte-genau, Button „Bereitstellen“. `rollback_data_compat` steht **je Dienst sichtbar** und ist nicht eingeklappt (E8). Kontrollkästchen „Sicherungen behalten“ (`keepBackup`, Standard aus, U7). Aliase je Netzwerk (SA-15). Bei `stack_budget_exceeded` erscheint ein Hinweis mit geschätzter Dauer und Budget.
- **Entwurf verwerfen** (U2): nur bei nie bereitgestellten Stacks, Dialog mit Namenseingabe.
- **Fortschritt:** Jobstatus je Dienst, am Ende Meldung aus `message`. `rolled_back` zeigt Dienst und Schritt.
- Keine Werte über `[innerHTML]`, alles als Text gebunden. Formulare kompakt wie Unraid.

## 18. Integration mit Bestehendem

- **Container-Seite:** Für Container mit `com.docker.compose.project` zeigt die Liste den Projektnamen (besteht). Ist er ein Dockpit-Stack (aus `GET /api/docker/stacks`), wird er zum Link `/stacks/<name>`, sonst steht der Hinweis „nicht von Dockpit verwaltet“ daneben.
- **Bearbeiten:** `compose_managed` → statt des schreibgeschützten Formulars ein Hinweis mit dem Button „Im Stack-Editor öffnen“ (`/stacks/<name>?service=<dienst>`). Der Editor springt zur ersten Zeile von `services.<dienst>`. Voraussetzung RM-18 (Edit-Erkennung über `StackManaged`) ist erfüllt (`cff0a9a`, `f0e2e28`, Elena 2026-11-30): Edit-`inspect` liefert `compose_managed` mit `Project` nur bei gültigem Projektnamen (RM-4).
- **Entfernen:** RM-7 bleibt. Der Hinweistext verweist auf „Stacks“. Ganze Stacks entfernt „Stack entfernen“ ([stack-remove.md](stack-remove.md)).
- **Duplizieren:** Compose-Container bleiben ausgeschlossen (Create-Spec O6).
- **Policy:** in Phase D kein neuer Schlüssel in `container-policy.json`. Nachtrag 2026-12-04: `secretRoots` und `secretRootOwners` für das Lesen von `env_file` beim Import (§7.5.1).

## 19. Pflichten für die Implementierung (Gregor)

1. `stackspec` hat keine Docker- oder Dateisystemzugriffe. Eingabe sind Bytes, Ausgabe `Stack` (Dienste als `EditSpec` ohne Systemlabels, `DependsOn`, Netzwerke, Volumes) plus `[]Finding`. Nur dieses Paket importiert yaml/v3 (ST-2, Test der Abhängigkeitsgrenze).
2. Die Ausführung liegt in `dockeredit` (`stack_plan.go`, `stack_build.go`, `stack_executor.go`, `stack_journal.go`, `stack_store.go`) und teilt Nonces, Job-Sperre, Sperrmenge, `backups.json` und Journalverzeichnis.
3. `BuildStack` ist die einzige Stelle, an der Systemlabels entstehen. Golden-Test mit fester Schlüsselmenge des Create-Bodys, der Netzwerk- und der Volume-Bodys (ST-14, ST-15).
4. Aufrufliste der Vorschau und Engine-Aufrufe aus je einer Funktion (wie RM-3).
5. Engine-Interface wird um `NetworkCreate`, `NetworkRemove` (nur Rollback, prüft Job-Label und leere `Containers` selbst), `VolumeCreate`, `ContainersByLabel`, `NetworksByLabel`, `VolumesByLabel` erweitert. Label-Filter werden mit `url.Values` und JSON gebaut, Werte vorher gegen ihre Regex geprüft (IP-4).
6. `checkNetworks` erhält geplante Netzwerke (§9.2). Die Baseline bleibt ohne Netzwerkfeld (Create-Spec §4.2).
7. Ablage nur über `os.Root`, atomares Schreiben, strikter Parser für `stack.json` einschließlich `deployedServices` (SA-7), Prüfung von `stacks/` beim Start (ST-28).
8. Netlink-Leser als schmales Interface `HostNet` mit Fixture-Fake. Kein Fremdpaket: Im Modul gibt es kein `golang.org/x/sys`, und der Helper hat nur yaml/v3 als Fremdabhängigkeit. Adressen liefert wie bisher `net.InterfaceAddrs()` (`dockeredit/host_linux.go:267`, intern `RTM_GETADDR`). Routen aller Tabellen liest Gregor mit der Standardbibliothek: `syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_UNSPEC)`, `syscall.ParseNetlinkMessage` und `syscall.ParseNetlinkRouteAttr` (ST-20). Die Kennzeichnung temporärer IPv6-Adressen (`IFA_F_TEMPORARY`) liefert `net.InterfaceAddrs` nicht. Für ST-20 Regel 9 liest der Helper daher auch Adressen über `syscall.NetlinkRIB(syscall.RTM_GETADDR, …)`.
9. Semaphoren: Parse helperweit 2 (ST-26), große Bodies in `dockpitd` 2 (ST-37); Single-Flight und Cache für `list` (ST-36).
10. Zahlen-, Dauer- und Größenparser als eigene Funktionen ohne `strconv.ParseFloat` und `time.ParseDuration` auf Rohtext (ST-22).

## 20. Unit, Packaging, Doku

- **Unit:** keine Änderung. Keine neuen Capabilities, keine neuen `ReadWritePaths` (`stacks/` liegt im bestehenden `StateDirectory=dockpit-helper`), `RestrictAddressFamilies=AF_UNIX AF_NETLINK` unverändert (Netlink-Lesen für ST-20 ist damit bereits erlaubt), `UMask=0077` besteht, kein neuer Exec-Pfad. `systemd-analyze security dockpit-helper` nach Umsetzung bestätigen (Basiswert 4,5).
- **Packaging (Lars/Niko):** `debian/copyright` um `go.yaml.in/yaml/v3` (MIT und Apache-2.0) ergänzen. `lintian` sauber. `postrm purge` löscht Stack-Dateien (bestehendes Verhalten für `/var/lib/dockpit-helper`), Hinweis in `INSTALL.md`, keine debconf-Rückfrage (E9). Test auf der VM: install → Stack anlegen → `remove` → reinstall, `stacks/` ist erhalten (ST-T-48).
- **`INSTALL.md` (Lukas):** Compose-Teilmenge (was geht, was nicht, warum keine Interpolation), Speicherort und Sicherung der Stack-Dateien (**Backups von `/var/lib/dockpit-helper` enthalten Geheimnisse aus `environment`**, E5), `remove` behält die Stack-Dateien, Purge löscht sie (E9), Watchtower, Portainer und Dockge lösen `drift` aus (E2), Subnetzregeln für Projektnetzwerke (nur privat, keine Überschneidung mit LAN und Routen, ST-20), `docker compose up` auf der Konsole nicht für Dockpit-Stacks, Verhalten von `down` von der Konsole, Abhilfe bei `stack-*.json` im Journal und bei `stack_storage_invalid`, Debian 12 `docker.io` nicht unterstützt.
- **`API.md`**, **`FRONTEND.md`**, **`ROADMAP.md`** nach Umsetzung, Korrektur Remove-Spec §5.2 Punkt 3 (§1).

## 21. Sicherheitsabwägung

| Bedrohung | Gegenmaßnahme |
|---|---|
| Kompromittiertes `dockpitd` oder gestohlenes Erhöhungs-Token startet Root-Container über einen Stack | identische Policy wie Create/Edit je Dienst (ST-3), nicht modellierte Felder existieren nicht, Nonce + Namensbestätigung + Audit |
| **Neue Fähigkeit Netzwerk anlegen:** Bridge-Netzwerk mit LAN-Subnetz oder über einer Host-Route verdeckt Ziele im LAN, leitet Verkehr um oder schneidet den Host ab | Treiber fest `bridge`, keine `Options`, kein `Attachable`; nur RFC-1918- bzw. ULA-Subnetze in festen Präfixgrenzen; Abgleich mit Adressen und Routen des Hosts per Netlink in Vorschau, `apply` und unmittelbar vor `create`, Prüfung des von Docker zugeteilten Subnetzes nach `create`; `hostNetHash` im Plan-Digest (ST-20, SA-1). Löschen nur eigener, leerer Netzwerke im Rollback über die ID (ST-29) |
| Parser-Differenz zwischen Prüfung und Ausführung | kein Compose-Binary; geprüftes `EditSpec` wird direkt gebaut (ST-9) |
| YAML-Bomben, tiefe Verschachtelung, Speicher | Größe 256 KiB, Vorab-Scan, Tiefe/Knoten, Anker und Aliase verboten, Fuzz (ST-11) |
| Typ-Verwechslung, versteckte Schlüssel | doppelte Schlüssel, Tags, Merge-Keys, Komplexschlüssel abgelehnt; Allowlist mit Pfaden |
| Geheimnisse aus der Helper-Umgebung über `${VAR}` oder `environment: [KEY]` | keine Interpolation, kein Durchreichen (ST-10) |
| Pfad-Traversal über Stack-Namen | Regex vor Zugriff, `os.Root`, keine Symlinks, Prüfung von `stacks/` selbst (ST-12, ST-13, ST-28) |
| Unsichtbare Zeichen, Trojan Source in der Textarea | ST-25 |
| Zahlenüberlauf, negative Grenzwerte | ST-22 |
| Geheimnis über Befund-Pfade | ST-27 |
| Lastangriff auf Parser oder `list` | Parse-Semaphor, `recover`, Single-Flight-Cache, große Bodies erst nach Erhöhung und höchstens 2 gleichzeitig (ST-26, ST-36, ST-37) |
| Fremde Container mit gefälschtem Projektlabel werden ersetzt oder verdrängt | ST-30, ST-32 |
| Halber Zustand nach Shutdown | kein neuer Schritt nach SIGTERM, Journal, Recovery (§11.8) |
| Kapern eines fremden Compose-Projekts, Netzwerks oder Volumes | `stack_name_foreign`, Label-Prüfung bei Wiederverwendung, `name` nur bei `external` |
| Compose-Labels aus dem YAML (z. B. eigenes `config-hash`, fremdes Projekt) | `label_reserved` für `com.docker.`, Systemlabels nur in `BuildStack` |
| Docker-Socket im Container über `use_api_socket` oder Bind | `key_unsupported` bzw. Denylist (`/run`, `/var/run`) |
| Ausführung fremder Programme (`build`, `provider`, Hooks) | `key_unsupported`, kein Exec |
| TOCTOU zwischen Vorschau und Apply | Revision der Datei, Plan-Digest, Image-ID vor/nach `create`, Bind-Prüfung vor `create`/`start` und mountinfo nach dem Start |
| Teilzustand nach Fehler | Ganz-oder-gar-nicht-Rollback, Journal v3, Recovery |
| Datenverlust | `v=false` immer, Volumes nie gelöscht, Netzwerke nur eigene leere im Rollback |
| Informationsabfluss | `get` nur mit Erhöhung und Audit; Befunde ohne Werte; Liste ohne YAML |
| Ressourcen | Rate-Limits, Gate, ein Job helperweit, 64 Stacks, 16 Dienste |
| **Neue Fähigkeit Host-Lesen beim Import (§7.5.1):** Admin oder manipuliertes Docker-Label lässt den Helper als root beliebige Dateien lesen (Symlink, Hardlink, `../`, Gerätedatei, hängendes NFS) | Projektordner nur aus übereinstimmenden Container-Labels, nie vom Client, Image-Label → `stack_state_ambiguous`; Ziele nur im Projektordner oder in `secretRoots` (Vorfahren bis `/` und Zwischenverzeichnisse beim Start und bei jedem Lesen root-eigen, mit `secretRootOwners` ab Tiefe 2 unter `/home/<owner>` auch Owner-eigen, dann durchgehende Owner-Kette bis zu den Dateien (L2), Owner nur aus Verwaltungsgruppe (L1, beim Start und bei jedem Lesen geprüft, L-A), erneuter Lookup bei jedem Lesen (L3), `fs.protected_hardlinks=1` Pflicht und beim Start geprüft; von Elena freigegeben (2026-12-04); ohne Group/Other- und ACL-Schreibrecht, keine Sticky-Ausnahme, Neustart nötig); Denylist; `os.OpenRoot`, `O_NOFOLLOW`, Realpath-Gleichheit, `Nlink == 1`, nur reguläre Dateien, Größen-, Anzahl- und Zeitgrenzen, Semaphor mit einem Platz; Inhalt nur über `parseRawEnv`, nie in Befunden, Logs oder Audit |

Restrisiko: Ein Admin mit Verwaltungszugriff kann im Rahmen der Host-Policy beliebige Stacks bereitstellen. Das ist gewollt und durch das Audit nachvollziehbar. Die Stack-Dateien liegen im Klartext mit `0600 root` im Zustandsverzeichnis des Helpers, wie Env-Werte im Docker-Datenverzeichnis.

Restrisiko Import (§7.5.1): Ein Admin mit Verwaltungszugriff liest über den Import Env-Dateien aus dem Projektordner und den freigegebenen `secretRoots` in einen Entwurf. Liegt ein Projektordner in einer `secretRoot`, sind auch dessen Nachbarordner erreichbar. Das ist auf vom Admin freigegebene Orte begrenzt und im Audit (`env_files`, `env_files_secret`, `env_files_dropped`, `env_files_rejected`) nachvollziehbar. Von Elena akzeptiert mit der Freigabe vom 2026-12-04 (nach N1/M1). Zusätzlich mit `secretRootOwners` (Auflagen L1–L3 eingearbeitet, von Elena freigegeben am 2026-12-04; die Gruppenmitgliedschaft wird beim Start und bei jedem Lesen geprüft, L-A: Ein Entzug wirkt sofort, neue oder beim Start verworfene Owner brauchen einen Neustart): Ein Prozess, der als freigegebener Owner läuft, kann Dateien in dessen Wurzel ändern und so Werte in einen Import einschleusen. Der Owner ist der Admin, Docker-Zugriff ist root-gleich. Das ist ein bewusst eingegrenztes Zugeständnis.

## 22. Testplan

Unit-Tests ohne Docker und ohne root, tabellengetrieben, Fake-Engine. Alle mit `-race`.

### 22.1 `stackspec` (D1)

| # | Fall | Erwartung |
|---|---|---|
| ST-T-1 | Größe 256 KiB + 1, ungültiges UTF-8, BOM, NUL, `\r` allein, Zeile > 8 KiB, leere Datei | jeweils der Code aus §5 Stufe 1 |
| ST-T-2 | `[[[[…` mit 33 Ebenen, Block-Verschachtelung mit 33 Ebenen | `yaml_too_deep` (vor bzw. nach dem Parser) |
| ST-T-3 | Anker, Alias, Merge und zyklische oder exponentielle Verweise | Gültige Verweise auflösen, ungültige oder übergroße Expansion begrenzt ablehnen |
| ST-T-4 | `!!binary`, `!!str 1`, `!reset`, `!override`, `!custom` | `yaml_tag` |
| ST-T-5 | Doppelter Schlüssel auf Top-, Dienst- und Env-Ebene; `? [a]: b`; Schlüssel `1`; Schlüssel `null` | `yaml_duplicate_key` mit beiden Zeilen / `yaml_complex_key` |
| ST-T-6 | Zwei Dokumente; `---` am Anfang | `yaml_multi_document` / angenommen |
| ST-T-7 | Jeder Schlüssel der Negativliste §4.2 und §4.1 einzeln | `key_unsupported` mit Pfad, Zeile, Spalte |
| ST-T-8 | `${A}`, `$A`, `${A:-x}` in `image`, `environment`, `ports`; `$$A`; `a$`; `$1` | `interpolation_unsupported` / Literal `$A` / unverändert |
| ST-T-9 | `environment: [KEY]`, `{KEY: null}`, `{PUID: 1000}`, `{V: 1.10}`, `{X: yes}` | `env_passthrough_unsupported` ×2 / `"1000"` / `"1.10"` / `"yes"` |
| ST-T-10 | `read_only: yes`, `init: 1` | `type_invalid` |
| ST-T-11 | `ports`: `"8080:80"`, `80`, `127.0.0.1:8080:80/udp`, `[::1]:8080:80`, `8000-8010:80`, Langform mit `mode: host`, `name` | Port-Strukturen / Bereich → `invalid_value` / `key_unsupported` |
| ST-T-12 | `volumes`: `/srv/a:/a:ro`, `./a:/a`, `~/a:/a`, `data:/d` (deklariert / nicht), `/d`, `:z`, Langform `bind.create_host_path: true`, `tmpfs.mode: 1777` | Mounts / `bind_relative` ×2 / `volume` / `volume_unknown` / `anonymous_volume_unsupported` / `key_unsupported` / `invalid_value` / Oktal 01777 |
| ST-T-13 | `depends_on` Zyklus, Selbstbezug, unbekannter Dienst, `service_completed_successfully`, `required: false`, `restart: true` | Codes aus §4.3; Reihenfolge stabil |
| ST-T-14 | Positivkorpus (Jellyfin, Nextcloud+Postgres+Redis, Home Assistant mit `network_mode: host`, Vaultwarden) | Golden-`EditSpec` je Dienst; **zusätzlich auf der VM** `docker compose -f <datei> config -q` erfolgreich (Teilmengen-Eigenschaft) |
| ST-T-15 | `name` ≠ Stack-Name, `version: "3.8"`, `container_name` doppelt, Dienstname `Web`, Stack+Dienst > 63 Zeichen | `project_name_mismatch` / Hinweis / `container_name_duplicate` / `service_name_invalid` |
| ST-T-16 | `command: "sh -c 'x'"`, `command: "nginx -g daemon"` | `command_string_unsupported` / `["nginx","-g","daemon"]` |
| ST-T-17 | `privileged: true`, `cap_add: [SYS_ADMIN]`, `pid: host`, `use_api_socket: true`, Bind `/var/run/docker.sock` | jeweils Befund, kein Plan |
| ST-T-18 | Befunde enthalten nie einen YAML-Wert: Test sucht ein Geheimnis aus `environment` (Mapping- und Listenform), **als unbekannter Schlüssel** (`services.web.<geheimnis>: 1`, `labels: {"<geheimnis mit Leerzeichen>": x}`) und **als Listeneintrag** (`environment: ["PW=<geheimnis>"]` mit Duplikat, `ports: ["<geheimnis>"]`) in allen Befunden, Antworten, Logs und dem Audit-Puffer (SA-9) | nicht gefunden; Segmente als `[#n]`, Listen per Index |
| ST-T-19 | ST-25 (SA-3): je ein Zeichen aus U+0080–U+009F, U+2028, U+2029, U+200B–U+200F, U+202A–U+202E, U+2060–U+2064, U+2066–U+2069 und U+FEFF am Anfang, in einem Kommentar, in einem Schlüssel, in einem Wert in Anführungszeichen | `yaml_encoding` mit korrekter Zeile und Spalte |
| ST-T-50 | ST-22 (SA-4): `mem_limit: 0x10`, `0o7`, `+5`, `1_000`, `1e3`, `.inf`, `.nan`, `010`, `99999999999999g` (Überlauf); `cpus: 1.5`, `1000`, `0.0000000001`, `-1`; Dauer `1h1m1s1ms` (4 Teile), `1h1m1s1ms1us` (5 Teile), `999999h` (Grenze vor Umrechnung); `memswap_limit: -1`, `-2` | Ablehnungen mit `invalid_value`; `1.5` → 1 500 000 000 ns; kein negativer Wert |
| ST-T-51 | ST-21 (SA-13): `command: "a  b"`, `" a"`, `"a\tb"`, `"a b;c"`, `"a|b"`, `"a > b"`, `"a b"` | sechsmal `command_string_unsupported`, zuletzt `["a","b"]` |
| ST-T-52 | SA-14: Label-Schlüssel `${X}`, Env-Name `$X` in Mapping-Form, Netzwerkschlüssel `${N}` | `interpolation_unsupported` am Schlüssel |
| ST-T-53 | SA-5: `labels: ["a=1","a=2"]`, `["traefik.enable=true","Traefik.enable=false"]`, `environment: ["A=1","A=2"]`, `["A=b=c"]`, `extra_hosts: ["h:1.1.1.1","H=2.2.2.2"]`; Mapping `{a: 1, "a": 2}`, `{'a': 1, "\x61": 2}` | `label_duplicate` ×2 / `env_duplicate` / Wert `b=c` / `extra_host_duplicate` / `yaml_duplicate_key` ×2 |
| ST-T-54 | SA-2: Netzwerk-/Volume-Schlüssel `Net`, `nét`, `n et`, `.n`, `-n`, `n..x` (erlaubt, Regex), 33 Zeichen; `external.name` mit Leerzeichen, Unicode und führendem Punkt; längster Fall Stack (32) + `_` + Schlüssel (32) = 65 Zeichen erfüllt `reNetworkName` (≤ 128) | `network_key_invalid` / `volume_key_invalid` bzw. `invalid_value` für `external.name`; gültige Fälle angenommen |
| ST-T-55 | SA-8: Panik im Parser (Test-Hook) | `yaml_syntax`, Helper läuft weiter; 3 parallele Parses → dritter wartet bzw. `429` nach 2 s; 10 001 Flow-Ebenen ohne Vorab-Scan (Test-Schalter) → Fehler „exceeded max depth of 10000“ aus yaml/v3 |

**Fuzz:** `FuzzParseStack` (beliebige Bytes ≤ 256 KiB: keine Panik, Laufzeit begrenzt; angenommene Dateien ergeben gültige `EditSpec`s, die `Validate` ohne Panik durchlaufen; Parse ist deterministisch; Seeds mit allen Zeichen aus ST-25 an verschiedenen Positionen, mit Ankern, Tags, Merge-Keys und tiefer Verschachtelung), `FuzzPortShort`, `FuzzVolumeShort`, `FuzzInterpolationScan` (Werte **und** Schlüssel), `FuzzDuration` und `FuzzSize` (kein angenommener Wert negativ oder übergelaufen, Grenzen eingehalten), `FuzzCPUs`, `FuzzStackName`, `FuzzFindingPath` (kein Pfad enthält ein Segment außerhalb von ST-27). **Regression (SA-8):** Der gesamte Fuzz-Korpus läuft als normaler Test; jede Eingabe bis 256 KiB in ≤ 200 ms und ≤ 64 MiB Allokation.

### 22.2 Ablage und Operationen (D2–D4)

| # | Fall | Erwartung |
|---|---|---|
| ST-T-20 | `save` neu, erneut mit leerer Basis, mit veralteter Basis | `200` / `409 stack_exists` / `409 stack_revision_conflict` |
| ST-T-21 | Name `../x`, `A`, 33 Zeichen, `x-dockpit-bak-y`; Symlink als Stack-Verzeichnis; `compose.yaml` als Symlink; `stack.json` mit unbekanntem Feld | Helper `404` / `stack_storage_invalid`; Symlink-Ziel wird nie geöffnet |
| ST-T-22 | 65. Stack | `422 stack_limit` |
| ST-T-23 | Fremdes Projekt (Container, nur Netzwerk, nur Volume mit Projektlabel) | `409 stack_name_foreign` bei `save` und `preview` |
| ST-T-24 | Absturz zwischen temporärer Datei und `rename` | alte Fassung intakt, Temp-Datei wird beim Start entfernt |
| ST-T-25 | Vorschau: Revision veraltet; Image fehlt; Netzwerk-Konflikt; Subnetz überlappt; zwei Dienste gleicher Host-Port; Port eines anderen Dienstes desselben Stacks | Codes aus §9 |
| ST-T-26 | Baseline: Ersatz mit unverändertem `traefik.*`-Label (erlaubt), geändertem (abgelehnt), eigener Port (erlaubt), reservierter Port (abgelehnt); identische Befunde Create- vs. Edit-Baseline für alle Verbote (M-3) | wie Create-Spec §10 |
| ST-T-27 | Aktionen: unverändert+läuft, unverändert+gestoppt, anderer Hash, anderes Image, kein Container, `paused` | `unchanged` / `start` / `replace` / `replace` / `create` / `409 stack_service_state` |
| ST-T-28 | Nonce: zweimal, anderer Benutzer/Token, Edit-/Create-/Remove-Nonce an Stack-`apply` und umgekehrt, nach `elevate/drop`, falscher Name | `403` |
| ST-T-29 | Plan-Digest: Datei nach Vorschau geändert; Tag zeigt auf andere ID; Volume inzwischen angelegt; Container von außen ersetzt | `409 stack_revision_conflict` / `409 conflict` ×3 |
| ST-T-30 | Golden: Create-Body mit Systemlabels, Netzwerk- und Volume-Body (Schlüsselmenge fest, kein `CheckDuplicate`, kein `DriverOpts`); Aufrufliste byte-gleich mit der Fake-Engine | – |
| ST-T-31 | Job mit Fehlerinjektion in jedem Schritt (Netzwerk, Volume, je Dienst Schritte 1–6, Commit), 3 Dienste gemischt `unchanged`/`replace`/`create` | Ende `rolled_back`: alte Container mit Originalnamen und Restart-Policy, neue entfernt, eigenes leeres Netzwerk entfernt, Volumes vorhanden, `deployed.yaml` unverändert, nie `v=true` |
| ST-T-32 | Absturz nach jedem Journal-Schreiben, Recovery mit neuer Instanz | deterministischer Endzustand; `committing` → `applied` |
| ST-T-33 | Rollback-Netzwerk mit fremdem Container angeschlossen; ohne Job-Label | nicht entfernt, `network_kept` |
| ST-T-34 | Journal: v3 unter falschem Namen, `jobId` ≠ Dateiname, v3 ohne `kind` | `409 busy` für alle Jobs |
| ST-T-35 | Sperren: Edit-`apply` während Stack-Job; Proxy-Start eines Dienstcontainers während Job; Stack-`apply` während Aufräumlauf | `409 busy` / `409` / `409 busy` |
| ST-T-36 | `service_healthy`: Ziel wird nicht gesund | Rollback, Status nennt den Dienst |
| ST-T-37 | Liste: `drift` nach geändertem Hash-Label, `missing`, verwaiste Dienste, `unmanagedProjects` mit ungültigem Namen (weggelassen) | – |
| ST-T-38 | `s.Edit == nil` | alle Stack-Routen `503 stack_unavailable`, keine Panik |
| ST-T-56 | ST-20 (SA-1): Subnetz `192.168.178.0/24` bei Host-Adresse `192.168.178.20/24` (Netlink-Fixture), Subnetz unter einer statischen Route `10.8.0.0/16`, `8.8.8.0/24`, `100.64.0.0/24`, `10.0.0.0/8` (/8 zu groß), `10.1.0.0/30` (/30 zu klein), `fd00:1::/64`, `2001:db8::/64` mit `enable_ipv6`, `enable_ipv6` ohne IPv6-Subnetz, Gateway = Netzadresse, Gateway = Broadcast, `ip_range` außerhalb, zwei Netzwerke desselben Stacks überlappend, ohne `ipam` und Docker teilt ein überlappendes Subnetz zu (Fake), Route kommt zwischen Vorschau und `create` hinzu (Fake), Netlink nicht lesbar | `network_subnet_host_overlap` ×2 / `network_subnet_not_private` ×2 / `invalid_value` ×2 / angenommen / `network_subnet_not_private` / `network_ipv6_requires_subnet` / `invalid_value` ×3 / `network_subnet_overlap` / Netzwerk sofort entfernt + Rollback / Rollback vor `create` / `stack_unsupported`; Temporäre IPv6-Adresse wechselt → `hostNetHash` unverändert |
| ST-T-57 | SA-6: Altcontainer mit Nutzerlabel `com.docker.compose.foo=x` und `io.dockpit.bar=y`, neuer Spec mit denselben Labels | `label_reserved`, nie ausgenommen; `BuildStack` mit eingeschmuggeltem Systemschlüssel (Test-Hook) → `500 internal`, kein Docker-Aufruf; Altcontainer mit `unsupported_field` und `traefik.*`-Label → `label_privileged` (Create-Baseline) |
| ST-T-58 | SA-17/ST-30: Container mit nur `com.docker.compose.project=<name>`, mit nur `io.dockpit.stack=<name>`, mit beiden aber ohne Service-Label, mit abweichendem Wert, mit Swarm-Label | `stack_state_ambiguous` bzw. `stack_name_foreign` (nur Projektlabel) |
| ST-T-59 | SA-7: `list` mit 64 Stacks und 16 Diensten: kein Aufruf von `stackspec.Parse`, kein Netlink, kein mountinfo (Zähler im Fake); 10 parallele `list` → ein Docker-Aufruf; zweiter Aufruf innerhalb 2 s aus dem Cache; `stack.json` mit ungültigem `configHash` → `broken` | – |
| ST-T-60 | SA-10: Plan mit 16 Diensten, `waitSeconds: 120`, Stopp-Timeout 300 s | `422 stack_budget_exceeded` mit Schätzung; Rollback überschreitet sein Budget (Fake-Uhr) → `rollback_failed`, Journal bleibt; SIGTERM während `create` → Aufruf endet, kein weiterer Schritt, Journal `interrupted`, Recovery nach Neustart rollt zurück. **SA-10.1:** SIGTERM während der Recovery → kein neuer Schritt, Journal bleibt; Recovery über ST-34-Budget (Fake-Uhr) → `rollback_failed`, nächster Lauf entfernt nur mit `force=false`. **SA-10.2:** Ziel mit `service_healthy`, `start_period: 10m`, `waitSeconds: 30`, wird nie gesund → Rollback nach 30 s (Fake-Uhr), nicht nach 10 min; Vorschau-Warnung `healthcheck_start_period_exceeds_wait` |
| ST-T-61 | SA-11: `save` zwischen Vorschau und `apply` | `409 stack_revision_conflict`; `save` **während** des Jobs ändert `applying.yaml` und `deployed.yaml` nicht; Commit-Read-Modify-Write erhält `draft*` aus dem parallelen `save`; Plan-Digest gleich bei geänderter `StartedAt`/`RestartCount`/Health |
| ST-T-62 | SA-12 (a): Absturz nach `POST /networks/create` vor dem Journal-Schreiben | Recovery findet das Netzwerk über Name + Job-Label + Projektlabel und entfernt es über die ID; zwei Treffer → `rollback_failed`, nichts entfernt |
| ST-T-63 | SA-12 (b): `NetworkRemove` mit Namen, mit Kurz-ID, mit fremdem Job-Label, mit angeschlossenem Container | kein `DELETE`, `network_kept` bzw. Programmfehler bei ungültiger ID |
| ST-T-64 | SA-12 (c): Absturz zwischen `rename` nach `deployed.yaml` und `stack.json` | Recovery schreibt `stack.json` aus dem Journal; `deployed.yaml` mit falscher Revision → `broken`, nichts geschrieben |
| ST-T-65 | SA-16: `stacks/` als Symlink, mit `0755`, Besitzer ≠ root | `503 stack_unavailable`, keine Reparatur; Temp-Datei `.tmp-<16hex>` als Verzeichnis oder Symlink → bleibt liegen; 64 Verzeichnisse ohne `stack.json` → `stack_limit` |
| ST-T-66 | SA-15: Dienst in Projektnetzwerk und `external`-Netzwerk | Alias `<dienst>` nur im Projektnetzwerk; Vorschau zeigt Aliase je Netzwerk |
| ST-T-67 | SA-18: 1600-KiB-Body ohne Sitzung bzw. ohne Erhöhung | nach 4 KiB abgebrochen (`413`/`400`), Helper nie aufgerufen; drei gleichzeitige `save` → dritter `429`; `get` mit manipuliertem YAML (ungültiges UTF-8, 300 KiB) → `502` |
| ST-T-68 | `discard` (U2): nie bereitgestellt → entfernt; mit `deployed.yaml`, mit Container, Netzwerk oder Volume mit Projektlabel, mit fremder Datei im Verzeichnis, mit veralteter Revision | `204` / `409 stack_deployed` ×2 / `409 stack_storage_invalid` / `409 stack_revision_conflict` |
| ST-T-68a | SA-19: `discard` **während eines laufenden Apply-Jobs** desselben (erstmals bereitgestellten) Stacks; während eines Edit-Jobs; mit `applying.yaml` ohne Job (Absturzrest); mit offenem `stack-<jobId>.json` (`interrupted`) für den Namen; mit kaputtem Journalverzeichnis | `409 busy` / `409 busy` / `409 stack_deployed` / `409 stack_deployed` / `409 busy`; in keinem Fall wird eine Datei gelöscht |
| ST-T-68b | SA-19, ST-39: Test-Hook ersetzt das Stack-Verzeichnis während des Jobs (umbenennen + neu anlegen mit gleichem Namen) vor `committing` bzw. zwischen `rename` und `stack.json` | Abweichung von `(st_dev, st_ino)` → `stack_storage_invalid`; vor dem Commit Rollback, danach kein weiteres Schreiben, Journal bleibt; das neue Verzeichnis wird nicht beschrieben |
| ST-T-69 | SA-1.1: Netlink-Fixture mit `blackhole 10.50.0.0/16`, `unreachable fd12::/48`, `prohibit 192.168.50.0/24`; geklonte IPv6-Route (`RTM_F_CLONED`) und `ff00::/8`-Route kommen hinzu bzw. fallen weg; dasselbe Präfix in `main` und `local` | Überschneidung → `network_subnet_host_overlap` ×3; `hostNetHash` unverändert bei geklonten und Multicast-Routen und bei Dubletten |
| ST-T-70 | SA-1.2: Fake-Docker teilt nach `create` `100.64.0.0/24`, ein Host-Präfix, ein Subnetz eines bestehenden Netzwerks bzw. zweimal dasselbe Subnetz für zwei Projektnetzwerke ohne `ipam` zu | Jobstatus-`code` `network_subnet_not_private` / `network_subnet_host_overlap` / `network_subnet_overlap` / `network_subnet_overlap`; Netzwerk jeweils sofort entfernt, Rollback |
| ST-T-71 | SA-8.1: Parse-Semaphor voll (2 laufende `validate`), dann `apply` | `429 rate_limited` nach 2 s, Nonce unverbraucht; anschließendes `apply` mit derselben Nonce gelingt; Job und Recovery rufen `stackspec.Parse` nie auf (Zähler) |
| ST-T-72 | Elena D3-F6, §6.2: Stack bereitgestellt. (a) `compose.yaml` von Hand geändert, `draftRevision` alt; (b) `deployed.yaml` von Hand geändert, `deployedRevision` alt. Je Fall `preview` mit der Revision aus `get` und `apply` mit gültiger Nonce aus einer Vorschau vor der Änderung | `409 stack_storage_invalid` in allen vier Fällen, nie `stack_revision_conflict`; Stack danach `broken` (`get` liefert `state=broken`); `apply` schreibt weder `applying.yaml` noch ein Journal und ruft Docker nicht schreibend auf |
| ST-T-39 | `dockpitd`: Whitelist, Projektion mit manipulierten Helper-Antworten (ID, Pfad mit NUL, unbekannter Code), Body-Limits, `stack-jobs` ohne Verlängerung der Erhöhung (16 min Polling → `elevation_required`), YAML nie im Log, Mux ohne Konflikte | – |

### 22.3 Integration (Wegwerf-VMs Debian 13 mit `docker.io` 26.1 und Debian 12 mit Docker CE 29.x; nicht auf dem Entwicklerrechner)

- ST-T-40: Stack mit 3 Diensten bereitstellen; `docker compose ls`, `docker compose -p <name> ps`, `logs`, `stop`, `start`, `down` auf der Konsole prüfen und Ergebnis festhalten (§7.2, ob `version`/`depends_on`-Labels fehlen dürfen).
- ST-T-41: Dienst mit absichtlich defektem Image (Exit 1) → kompletter Rollback, andere Dienste unverändert und laufend.
- ST-T-42: `systemctl kill -s KILL dockpit-helper` in jeder Job-Phase → Recovery, Kontrolle per Label-Filter.
- ST-T-43: Namensauflösung zwischen Diensten über den Alias `<dienst>` im Projektnetzwerk.
- ST-T-44: Health-Erkennung aus dem `Status`-Text der Containerliste unter Docker 26 und 29.
- ST-T-45: Debian 12 `docker.io` 20.10 → `stack_unsupported`.
- ST-T-46: `docker compose up` auf der Konsole nach einem Dockpit-Apply → Liste zeigt `drift`, Verhalten festhalten.
- ST-T-47: `systemd-analyze security dockpit-helper` unverändert, `go list -deps ./cmd/dockpitd` ohne yaml, `govulncheck`.
- ST-T-48: install → Stack anlegen → `apt remove` → reinstall: `stacks/` und Stack erhalten; `apt purge` entfernt sie (E9).
- ST-T-49: **explizites LAN-Subnetz** (SA-1): VM mit LAN `192.168.178.0/24` und einer statischen Route; Stack mit `ipam.config.subnet` gleich dem LAN bzw. unter der Route → Vorschau `network_subnet_host_overlap`; Stack ohne `ipam`, Docker-Pool auf das LAN gesetzt (`default-address-pools` in `daemon.json`) → Netzwerk wird nach `create` erkannt und entfernt, Rollback, Host bleibt erreichbar.

## 23. Phasenaufteilung der Umsetzung

Jede Phase ist ein eigener PR-Abschnitt. Backend, Frontend und Packaging bleiben getrennt (CLAUDE.md, „One area at a time“).

| Phase | Bereich | Inhalt | Voraussetzung |
|---|---|---|---|
| **D1** | Backend | `internal/stackspec`: Härtung (§5), Teilmenge (§4), Übersetzung in `EditSpec`, `depends_on`-Sortierung, Befunde mit Position; Abhängigkeit yaml/v3 gepinnt, `govulncheck`, Test der Abhängigkeitsgrenze; Tests ST-T-1–18, Fuzz | Elena-Freigabe der Spec |
| **D2** | Backend | Ablage (`stack_store.go`), Helper-Ops `list`, `status`, `get`, `save`; Kollision `stack_name_foreign`; Audit; Engine `*ByLabel`; ST-T-20–24, 37, 38 | D1 |
| **D3** | Backend | `validate`, `preview`: Baseline je Dienst, geplante Netzwerke/Volumes, `BuildStack` mit Systemlabels, Hash, Aufrufliste, Nonce `Kind=stack`; ST-T-25–30 | D2 |
| **D4** | Backend | `apply`-Job: Journal v3, Executor (Netzwerke, Volumes, Dienste), Ganz-oder-gar-nicht-Rollback, Recovery, Commit, `job`-Status; Engine `NetworkCreate/Remove`, `VolumeCreate`; ST-T-31–36 | D3 |
| **D5** | Backend | `dockpitd`: Routen, Body-Limits, Projektion, Whitelist, Audit, Client; API.md (Lukas); ST-T-39 | D4 (Helper-Vertrag fest) |
| **D6** | Frontend | Navigation, Liste, Editor mit Befunden, Pull-Kette, Vorschau-/Bestätigungsdialog, Fortschritt, Verweise aus Container-Liste und Bearbeiten; Texte (Jelena), Gestaltung/a11y (Isabel), Vitest (Finn); FRONTEND.md | D5; RM-18 für den Bearbeiten-Verweis (erfüllt) |
| **D7** | Packaging/Doku | `debian/copyright`, `lintian`, INSTALL.md, ROADMAP.md, VM-Tests ST-T-40–49 | D6 |

RM-18 (Edit-Erkennung über `StackManaged`) ist als eigener Edit-PR vor D6 erledigt (`cff0a9a`, `f0e2e28`, Elena 2026-11-30).

**Gates (Elena, 2026-11-28):**

| Gate | Bedingung | Status |
|---|---|---|
| vor D1 | SA-3, SA-4, SA-5, SA-8, SA-9, SA-13, SA-14 in der Spec eingearbeitet | eingearbeitet (diese Fassung); im Code mit D1 nachzuweisen (ST-T-18, 19, 50–55) |
| vor D2 | SA-19 (`discard` unter `jobs.run`, ST-38; Verzeichnis-Identität ST-39 wird mit D4 umgesetzt) | in der Spec eingearbeitet (Nachprüfung); Nachweis ST-T-68a in D2, ST-T-68b in D4 |
| vor D3/D4 | SA-1, SA-2, SA-6, SA-7, SA-10, SA-11, SA-12, SA-17; aus der Nachprüfung SA-1.1, SA-1.2, SA-8.1, SA-10.1, SA-10.2 | in der Spec eingearbeitet; Nachweis mit D2–D4 (ST-T-54, 56–64, 69–71). In D4 nachgewiesen: SA-1, SA-10, SA-11, SA-12, SA-19, ST-T-68b (Elena-Freigabe 2026-11-29) |
| bis D5 | SA-15, SA-16, SA-18 | nachgewiesen: SA-15/SA-16 mit den Helper-Tests ST-T-66/65, SA-18 in D5 mit ST-T-67 (Elena 2026-11-29) |
| Release | `govulncheck` ohne erreichbare Befunde, Fuzz grün, VM-Tests ST-T-40 bis ST-T-49 | offen; `govulncheck` am 2026-11-29 ohne Befund, vor dem Release wiederholen |

Die Zuordnung SA-n → Abschnitt steht in §26. `discard` (U2) gehört zu D2 (Ablage), Test ST-T-68.

## 24. Entscheidungen

### 24.1 Nutzer (2026-11-28, entschieden)

| # | Frage | Entscheidung |
|---|---|---|
| U1 | Revisionen | nur Entwurf und bereitgestellte Fassung, kein Verlauf (§6.2) |
| U2 | Nie bereitgestellten Entwurf löschen | ja, `discard` kommt in Phase D (§8.4) |
| U3 | Teilfehler | ganz oder gar nicht (§11.4) |
| U4 | Variablen | in Phase D keine Interpolation und keine `.env` (ST-10). Stack-Variablen über die Oberfläche in einer späteren Phase mit eigener Ablage für Geheimnisse (eigene Spec) |
| U5 | Grenzen | 64 Stacks, 16 Dienste, 256 KiB bleiben |
| U6 | Verwaiste Dienste | bis Phase E nur anzeigen und weiterlaufen lassen |
| U7 | Sicherungen | `keepBackup`-Option, Standard aus (§10.2, §11.3) |

### 24.2 Elena (2026-11-28, entschieden)

| # | Frage | Entscheidung |
|---|---|---|
| E1 | Ausführungsmodell A | **freigegeben** unter SA-6, mit Golden-Test der Labelschlüssel (ST-T-30) |
| E2 | Compose-Labels durch den Helper | **akzeptiert**. Werte nur Konstanten, validierte Namen, Hash, Job-ID (§7.2). `INSTALL.md`: Watchtower, Portainer und Dockge können `drift` auslösen |
| E3 | Lange Job-Sperre | `jobs.run` bleibt gemeinsam, unter SA-10 (Budget, Shutdown). `list`, `status` und `job` nehmen die Sperre nicht (§8, §11.7) |
| E4 | Parser-Tiefe | siehe SA-8 (ST-26); Bibliotheksgrenze 10 000 in v3.0.6 bestätigt (§5) |
| E5 | Geheimnisse in der Ablage | **akzeptiert** mit `0600`/`0700` und `UMask=0077`, kein YAML in Logs, Journal oder Audit, `Cache-Control: no-store` für `get` und `preview`, Entwurf im Frontend nur im Komponentenspeicher (kein Storage, nichts in der URL, kein Autosave), `INSTALL.md`: Backups enthalten Geheimnisse |
| E6 | Netzwerke anlegen und im Rollback löschen | **freigegeben** unter SA-1 und SA-12: Treiber fest `bridge`, keine `Options`, kein `Attachable`; Löschen nur im Rollback, mit eigenem Job-Label, ohne Container, über die ID (ST-20, ST-29, ST-35) |
| E7 | `list`/`status` ohne Erhöhung | **akzeptiert** unter SA-7. Ausgabe nur Namen, Zustände, Health, `sync`, Anzahlen und Image-Referenzen (ST-36) |
| E8 | `rollback_data_compat` | **ausreichend**, wenn: Warnung je Dienst sichtbar im Dialog (nicht nur aufklappbar), Audit `apply_start` nennt die betroffenen Dienste, Meldung bei `rolled_back` nennt mögliche Migration, kein automatischer erneuter Versuch, `keepBackup` angeboten (§10.2, §11.2, §11.4, §11.6, §17) |
| E9 | Purge | nur `INSTALL.md`-Hinweis, kein debconf; `remove` ohne Purge behält `stacks/`, geprüft mit install → remove → reinstall (ST-T-48) |

## 25. Abweichungen und Hinweise zu Standards und Vorgaben

- **API-Pfad:** Auftrag `/api/v1/stacks`, bestehende Konvention `/api/docker/…` ohne Version. Die Spec folgt der Konvention (§15).
- **Phase D vs. E beim Entfernen:** Remove-Spec §5.2 Punkt 3 nennt Phase D, Roadmap und Auftrag nennen Phase E. Die Spec folgt der Roadmap (§1).
- **Compose-Semantik bewusst eingeschränkt:** Bei Kurzsyntax-Binds legt Compose fehlende Host-Pfade an (`create_host_path`), Dockpit nicht (`bind_source_missing`, wie Edit). Relative Pfade und Interpolation sind in Compose Standard, in Dockpit nicht erlaubt. Jede angenommene Datei ist trotzdem gültiges Compose (ST-T-14).
- **`linux-standards` §7** („Engine API, not the docker CLI“) stützt die Empfehlung A. Es gibt keinen Widerspruch zu einem devteam-Standard.
- **SA-1 und SA-11 zusammen:** SA-1 verlangt einen Hash der Routen und Adressen im Plan-Digest, SA-11 einen Digest ohne veränderliche Werte. Aufgelöst über die Kanonisierung in ST-20 Regel 9: nur Präfixe, ohne temporäre IPv6-Adressen, Link-Local, Lebensdauern und Metriken. Eine echte Änderung der Netze führt weiterhin zu `409 conflict`, und das ist gewollt.
- **Docker 29:** Mindest-API des Daemons 1.44 und `CheckDuplicate` entfernt. Beides ist mit dem festen Präfix `/v1.44` und der eigenen Body-Struktur verträglich.
- **Entschieden (Elena, 2026-11-29): Code des Revisionsabgleichs in `preview`.** Die Empfehlung von Lars gilt: §6.2 hat Vorrang, ein Datei-Hash ≠ `draftRevision` ergibt `409 stack_storage_invalid` (Stack `broken`), §9 Schritt 5 prüft nur noch `revision == draftRevision`. Umgesetzt mit D4 für `preview` und den Prüfschritt von `apply`. Ursprüngliche Beschreibung: §6.2 verlangt für eine `draftRevision`, die nicht zum Hash von `compose.yaml` passt, `409 stack_storage_invalid`. §9 Schritt 5 („== SHA-256 der Datei“ → `stack_revision_conflict`) widerspricht dem, und der D3-Code folgt §9 (`backend/internal/dockeredit/stack_preview.go:67`). Folge: Der Client lädt per `get` neu, erhält als Revision den Hash der Datei, und jede weitere Vorschau scheitert erneut mit `stack_revision_conflict`. Der Nutzer sieht also einen scheinbaren Fremdzugriff statt eines Ablagefehlers. Empfehlung Lars: §6.2 gilt, `preview` meldet `stack_storage_invalid`, §9 Schritt 5 prüft nur noch `revision == draftRevision` (die Übereinstimmung mit der Datei ist Teil von Schritt 4). Entscheidung Gregor/Elena, Umsetzung spätestens mit D4 (gleicher Pfad im Prüfschritt von `apply`).

## 26. Abgleich mit Elenas Review (2026-11-28)

Urteil: **freigegeben mit Bedingungen**, Modell A freigegeben. Korrektur: ST-3 und §21 hatten das Anlegen von Netzwerken nicht als neue Fähigkeit benannt. Das ist behoben.

| ID | Stufe | Auflage | Eingearbeitet in | Tests | Gate |
|---|---|---|---|---|---|
| SA-1 | HIGH | Subnetze nur privat (RFC 1918 /16–/29, ULA /48–/64), kein GUA, Gateway/`ip_range` im Subnetz, Abgleich mit Adressen und Routen per Netlink (`network_subnet_host_overlap`), keine Überschneidung im Stack, `hostNetHash` im Digest, erneute Prüfung vor `create`; ST-3 und §21 korrigiert | ST-3, §4.4 ST-20, §7.1, §9 Schritt 10, §11.3 Schritt 1, §21 | ST-T-56, ST-T-49 (VM) | D3/D4 |
| SA-2 | – | Netzwerk-/Volume-Schlüssel `^[a-z0-9][a-z0-9_.-]{0,31}$`, zusammengesetzter Name nach `reNetworkName`/`reVolumeName`, ebenso `external.name` | §4.4 ST-24, §4.5 | ST-T-54 | D3/D4 |
| SA-3 | – | C1, U+2028/2029, Nullbreite- und Richtungszeichen, U+FEFF überall → `yaml_encoding` mit Position | §5 Stufe 1 ST-25 | ST-T-19, Fuzz-Seeds | D1 |
| SA-4 | – | Zahlen nur aus `node.Value` mit strenger Regex, `cpus`-Regex, Überlaufprüfung, Dauern ≤ 4 Teile, Grenze vor Umrechnung | §4.2, §5 Stufe 5 ST-22 | ST-T-50, `FuzzSize`, `FuzzDuration`, `FuzzCPUs` | D1 |
| SA-5 | – | Duplikate in Listenformen (Labels exakt + Präfix ohne Schreibung, Env exakt, `extra_hosts` je Host), `KEY=VALUE` am ersten `=`, Mapping-Duplikate über dekodierten String | §4.2, §5 Stufen 4 und 7 | ST-T-53 | D1 |
| SA-6 | – | alle reservierten Präfixe aus `OldLabels` entfernen, `label_reserved` nie ausgenommen, `BuildStack` fail closed, Create-Baseline bei `unsupported_field`, `compose_managed` nur bei beiden Labels gleich dem Stack, Swarm abgelehnt | §7.2, §9.1 ST-32 | ST-T-57, ST-T-30 | D3/D4 |
| SA-7 | – | `configHash`/`imageId` je Dienst in `stack.json`, `list`/`status` ohne Parse und Host-Zugriff, Single-Flight, Cache ≥ 2 s | §6.2, §8, §12 ST-36, §11.5 | ST-T-59 | D3/D4 |
| SA-8 | – | Parse-Semaphor (2), `recover()`, nie unter `jobs.run` außer Apply-Prüfschritt, Korpus-Regression 200 ms/64 MiB, Bibliotheksgrenze 10 000 bestätigt, Vorab-Scan nur billig | §5 Stufen 2–3 ST-26, §8 | ST-T-55, Fuzz-Regression | D1 |
| SA-9 | – | Pfadsegmente nur nach Regex, sonst `[#n]`; Listen per Index, außer geprüften Listenschlüsseln ohne Wertanteil (D3F-4) | §5 ST-27 | ST-T-18 (erweitert), `FuzzFindingPath` | D1 |
| SA-10 | – | Worst-Case-Dauer in der Vorschau (`stack_budget_exceeded`), Rollback auf `WithoutCancel` mit eigenem Budget, nach SIGTERM keine neuen Schritte, Shutdown-Texte korrigiert (`TimeoutStopSec=70s`) | §9 Schritt 15a, §11.4 ST-34, §11.7 ST-31, §11.8 | ST-T-60 | D3/D4 |
| SA-11 | – | ein Puffer unter `stacks.mu`, Hash = Nonce-Revision, Job liest die Datei nie wieder; Commit-Read-Modify-Write; Digest ohne veränderliche Werte | §10.2, §11.2 ST-33, §11.3 Schritt 4, ST-20 Regel 9 | ST-T-61 | D3/D4 |
| SA-12 | – | Recovery: (a) Netzwerk ohne ID im Journal finden, (b) `DELETE` nur mit 64-hex-ID nach Inspect, (c) `stack.json` aus dem Journal | §7.1 ST-29, §11.5 ST-35 | ST-T-62, 63, 64 | D3/D4 |
| SA-13 | – | String-Form von `command`/`entrypoint` nur mit einzelnen Leerzeichen, ohne Metazeichen und anderen Whitespace | §4.2 ST-21 | ST-T-51, ST-T-16 | D1 |
| SA-14 | – | Interpolations-Scan auch über Mapping-Schlüssel | §4.6 ST-10 | ST-T-52, `FuzzInterpolationScan` | D1 |
| SA-15 | – | Alias `<dienst>` nur in Projektnetzwerken, Vorschau zeigt Aliase je Netzwerk | §4.2 ST-23, §10.2, §17 | ST-T-66 | D5: nachgewiesen (Helper-Test ST-T-66, Elena 2026-11-29) |
| SA-16 | – | `stacks/` beim Start prüfen (root, 0700, kein Symlink, sonst `stack_unavailable`), Temp-Dateien nur nach Regex und regulär, `stack_limit` unter `stacks.mu` über alle Verzeichnisse | §6.2 ST-28 | ST-T-65 | D5: nachgewiesen (Helper-Test ST-T-65, Elena 2026-11-29) |
| SA-17 | – | Dienstcontainer nur mit `project` **und** `io.dockpit.stack` gleich dem Stack-Namen und Service-Label, sonst `stack_state_ambiguous`; zusätzlicher Filter nach `io.dockpit.stack` | §9 Schritt 8 ST-30, §12 | ST-T-58 | D3/D4 |
| SA-18 | – | 1600-KiB-Limit erst nach `Require`/`RequireElevated`, höchstens 2 große Bodies gleichzeitig, Projektion von `get` prüft YAML | §15 ST-37 | ST-T-67 | D5: nachgewiesen in D5 (ST-T-67, Elena 2026-11-29) |

**Nachprüfung (Elena, 2026-11-28): Freigabe.** Die drei Präzisierungen aus §25 (kanonisierter `hostNetHash`, Prüfung des zugeteilten Subnetzes nach `create` mit `network_ipv6_requires_subnet`, selbst gesetzte Budgets) sind angenommen. Nachbesserungen:

| ID | Stufe | Auflage | Eingearbeitet in | Tests | Gate |
|---|---|---|---|---|---|
| SA-19 | MEDIUM | `discard` nimmt `jobs.run.TryLock()` (`409 busy`), prüft unter `stacks.mu` auf `applying.yaml` und offene Stack-Journale; der Job öffnet das Stack-Verzeichnis vor jedem Schreiben neu und vergleicht Gerät und Inode mit dem Prüfschritt (`stack_storage_invalid`, Rollback bzw. kein Commit) | §8.4 ST-38, §11.2 Schritt 4a ST-39, §11.3 Schritt 4, §14 | ST-T-68a, ST-T-68b | vor D2 |
| SA-1.1 | LOW | `RTM_F_CLONED` und Multicast-Routen nicht im Hash, Dubletten entfernt; `blackhole`/`unreachable`/`prohibit` zählen als Überschneidung | §4.4 ST-20 Regeln 5 und 9 | ST-T-69 | D3/D4 |
| SA-1.2 | LOW | Verstoß nach `create` mit tatsächlichem Code; Regel 7 auch nach `create` bei Netzwerken ohne `ipam` | §4.4 ST-20 Regel 8, §14 | ST-T-70 | D3/D4 |
| SA-8.1 | LOW | Parse-Platz von `apply`: **vor** dem Nonce-Verbrauch belegt, kein reservierter Platz (Begründung in ST-26); Widerspruch „Apply-Job parst“ behoben | §5 ST-26, §11.2 Schritt 0a | ST-T-71 | D3/D4 |
| SA-10.1 | LOW | Shutdown-Regel auch für die Recovery; Recovery mit ST-34-Budget, sonst `rollback_failed`, nächste Runde mit `force=false` | §11.8 | ST-T-60 (erweitert) | D3/D4 |
| SA-10.2 | LOW | Warten auf `service_healthy` höchstens `waitSeconds` des Ziels, auch bei längerem `start_period`; Vorschau-Warnung | §11.3 Schritt 3, §14 | ST-T-60 (erweitert) | D3/D4 |

**Nachträge 2026-11-29 (Abgleich mit dem D3-Code, Elena F1–F4 aus dem D3-Review):**

| Thema | Eingearbeitet in | Code |
|---|---|---|
| Ungefiltertes `GET /networks` für ST-20 Regel 6 und Bridge-Namen für Regel 5; nicht parsebares Subnetz → `stack_unsupported` | §4.4 Regel 6, §7.1 | `stack_engine.go` `NetworkList`, `stack_networks.go` `planStackNetworks` |
| Bestehende Projektnetzwerke nur bei exakt passenden Systemlabels (`network_name_conflict`) und passender Konfiguration inkl. IPAM-Treiber und Nutzerlabels (`network_config_changed`); doppelte Engine-Namen → `network_name_conflict` | §4.4 | `stack_networks.go` `planStackNetworks`, `planStackNetwork` |
| Bestehende Projekt-Volumes nur bei exakt passenden System- und Nutzerlabels, `local`, ohne Optionen; doppelte Engine-Namen → `volume_name_conflict` | §4.5 | `stack_volumes.go` `planStackVolume`, `stack_plan.go` `checkStack` Schritt 10 |
| Revisionsabweichung = Ablagefehler `stack_storage_invalid`, Zustand `broken`; Abweichung in `preview` entschieden (Elena 2026-11-29) | §6.2, §9 Schritt 5, §25 | `stack_store.go` `load`, `checkStackRevisions`; `stack_preview.go` `stackPreviewDraft` |

**Befundliste D3-Review (Elena, Stand 2026-11-29):**

| ID | Befund | Status |
|---|---|---|
| F1–F4 | Abgleich Spec mit D3-Code (Tabelle oben) | geschlossen in D3 |
| F5 | `StopTimeout` konservativ ansetzen | geschlossen in D4 |
| – | `docker_unavailable` statt `edit_unsupported` | geschlossen in D4 |
| – | Pfadkürzung | geschlossen in D4 |
| N1, N2 | Hinweise aus D3 | geschlossen in D4 |
| F6 | Datei-Hash ≠ `draftRevision` ergibt `409 stack_storage_invalid` statt `stack_revision_conflict` (§6.2, §9, §11.2, ST-T-72) | geschlossen in acfabe6 (D3-Nachtrag, Elena 2026-11-29) |
| F7 | Roher Netzwerkschlüssel im Befundpfad | geschlossen in acfabe6 (D3-Nachtrag, Elena 2026-11-29) |
| F8 | Ungültiger Volume-Schlüssel ergibt `volume_key_invalid` | geschlossen in acfabe6 (D3-Nachtrag, Elena 2026-11-29) |
| F9 | Pfadsegmente ≤ 64 Zeichen, sonst `[#n]` (ST-27) | geschlossen in acfabe6 (D3-Nachtrag, Elena 2026-11-29) |
| F10 | Fehler bei Docker-I/O ergeben `503 docker_unavailable` | geschlossen in acfabe6 (D3-Nachtrag, Elena 2026-11-29) |

Quelle F6–F10: Elenas D3-Reviewprotokoll vom 2026-11-29, aus einer früheren Sitzung wiedergefunden. Die frühere Einstufung „nicht nachweisbar“ ist damit aufgehoben.

**Nachprüfung D3-Nachtrag (Elena, 2026-11-29):**

| ID | Befund | Status |
|---|---|---|
| D3F-1 | Spec führte F6–F10 als „nicht nachweisbar“ | geschlossen (diese Fassung, §26) |
| D3F-2 | Unbrauchbare Image-Inspect-Antworten (defektes JSON, ungültige Image-ID) und fehlgeschlagene Host-Prüfungen liefern `422 stack_unsupported` (§14) | **geschlossen** |
| D3F-3 | Bedeutung von `n` in `[#n]`: sortierte Schlüssel bei Go-Maps, echter Index bei Listen | geschlossen (ST-27) |
| D3F-4 | Befundpfade mit `mounts[<target>]`, `devices[<path>]`, `extraHosts[<host>]` | geschlossen über die Ausnahme in ST-27, keine Codeänderung |

**Befundliste D4-Review (Elena, 2026-11-29), Urteil: D4 freigegeben:**

| ID | Befund | Status |
|---|---|---|
| D4-1, D4-2, D4-4, D4-5 | Review-Befunde | geschlossen (Fix-Commit 522e027) |
| D4-3 | Status-Polling nach 15 min Leerlauf der Erhöhung: `dockpitd` und Frontend beenden das Polling bei `403` und zeigen „Verwaltungszugriff abgelaufen“ | Backend-Teil erledigt in D5 (`RequireElevatedNoExtend`, Helper-`403` → `RejectElevation`, Test `TestStackJobPollingExpires`). Frontend-Teil (Polling beenden, „Verwaltungszugriff abgelaufen“) offen für D6 |
| D4-6 | Spec-Abgleich: `step` im Jobstatus, Audit `timeout`/`apply_start`/`apply_end`, Shutdown-Stopp, Rollback-Budget, neue Codes, Netzabgleich nach `create`, §9 Schritt 5, `peek()` | erledigt mit dieser Fassung (§9, §11.2, §11.3, §11.4, §11.6–§11.8, §14, §16, §25) |
| D4-7 | Hinweis: `stacks.mu` wird während der Docker-Prüfung bis 25 s gehalten | gewollt (ST-33), kein Handlungsbedarf |
| D4-8 | Reihenfolge der Audit-Pfade bei mehr als 256 Einträgen: die Zusammenfassung mit höchstens 42 Pfaden steht zuerst | geschlossen (`d072a74`; Elena 2026-11-29, ohne neue Befunde) |
| N-1 | Interrupt synchron vor `WaitStackJobs` | geschlossen (`d072a74`; Elena 2026-11-29, ohne neue Befunde) |

**Entscheidungen Elena (D4):**

- Weitere reservierte Labels an bestehenden Projektnetzen werden toleriert, das ist akzeptiert.
- Die Engine-Aufrufe `POST /networks/create`, `DELETE /networks/{id}` und `POST /volumes/create` sind freigegeben: fester Body, Löschen nur im Rollback und nur per ID nach Inspect (ST-29).

**Befundliste D5-Review (Elena, 2026-11-29), Urteil: D5 freigegeben mit Auflagen:**

| ID | Befund | Status |
|---|---|---|
| D5-1 | `largeBody` muss beim Erhöhungs-Token fail closed sein | geschlossen (`6ef092c`) |
| D5-2 | Audit-Spur für `apply`: maßgeblich sind die Helper-Einträge, `dockpitd` schreibt nur Name, `jobId`, Ergebnis und „vom Browser gesehen“ | in der Spec nachgezogen (§16) |
| D5-3 | `step` enthält auch `networks`, `volumes`, `services` (Journal beim Phasenwechsel nicht schreibbar) | akzeptiert, Spec nachgezogen (§11.6) |
| D5-4 | Request-ID an den Helper durchreichen | umgesetzt für alle Helper-Routen; Stack-Apply-Abschluss verwendet die ID des gestarteten Jobs |
| D5-5 | Statusabfragen auf `stack-jobs` werden in `dockpitd` nicht auditiert | akzeptiert (§16) |
| D5-6 | Auflage für D6: sensible `changes` standardmäßig maskiert, nur Text-Binding, nichts in Storage, URL oder globalem Store | offen, Pflicht in D6 |

## Quellen

- Compose Specification, `compose-spec/compose-spec` (02-model „Project names must contain only lowercase letters, decimal digits, dashes, and underscores…“; 04-version-and-name; workload_spec `depends_on` mit `condition`, `required`, `restart`; 12-interpolation `${VAR:-default}`, `$$`; `pre_start`), über Context7, abgerufen 2026-11-28.
- Docker Compose, `docker/compose` `pkg/api/labels.go` (Labels `project`, `service`, `config-hash`, `container-number`, `oneoff`, `project.working_dir`, `project.config_files`), `internal/projectloader/loader.go` (Labels je Dienst), `AGENTS.md` (Erkennung über `config-hash`), `pkg/compose/create.go`/`observed_state.go` (Volumes ohne Projektlabel), über Context7, abgerufen 2026-11-28.
- Docker Engine API `POST /networks/create` (`Name`, `Driver`, `Internal`, `IPAM`, `EnableIPv6`, `Options`, `Labels`), Context7 `/docker/docs` (`v1.23.md`); Docker-Engine-29-Release-Notes (Mindest-API 1.44, `CheckDuplicate` entfernt), abgerufen 2026-11-28. Feldnamen für v1.44 vor der Umsetzung gegen `api/docs/v1.44.yaml` abgleichen.
- `go.yaml.in/yaml/v3` v3.0.6 (Modul-Proxy, Quelltext gelesen am 2026-11-28): `scannerc.go` `max_flow_level = 10000`, `max_indents = 10000`; `decode.go` gibt beim Ziel `yaml.Node` den Baum ohne Alias-Auflösung zurück, `allowedAliasRatio` gilt nur für Go-Ziele; `yaml.go` `TaggedStyle`; doppelte Schlüssel meldet die Bibliothek nur beim Dekodieren in Maps/Strukturen („already defined“), daher die eigene Prüfung im Walker. Context7 `/yaml/go-yaml` (README).
- Linux Netlink `RTM_GETADDR`/`RTM_GETROUTE` (`man 7 rtnetlink`), RFC 1918 (private IPv4), RFC 4193 (ULA `fc00::/7`).
- Bestehender Code: `backend/internal/dockeredit/{engine.go,service.go,nonce.go,build.go,baseline.go,journal.go,remove.go,normalize.go}`, `backend/internal/helperapi/helperapi.go`, `backend/internal/api/{edit.go,pull.go}`, `backend/internal/auth/auth.go` (`RequireElevatedNoExtend`).
- `linux-standards` §1, §4, §7, §9; `security-standards` §12, §14.
