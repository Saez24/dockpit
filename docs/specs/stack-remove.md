# Spezifikation: Bereitgestellte Stacks entfernen (Down und Aufräumen)

Status: **Entwurf** (Lars). E1–E5 vom Nutzer wie empfohlen entschieden (2026-12-20). Review Elena (2026-12-20): **freigegeben mit Auflagen** (H1–H3, M1–M4, N1–N7), alle unten eingearbeitet; endgültige Freigabe am PR. Umsetzung: Gregor (Go), Kilian (Angular), Texte: Jelena.

Was nicht abweicht, gilt aus [stack-apply.md](stack-apply.md) („Stack-Spec“) und [container-remove.md](container-remove.md) („Remove-Spec“).

## 0. Entscheidungen des Nutzers

| # | Frage | Entschieden (wie empfohlen) | Alternative |
|---|---|---|---|
| E1 | Was passiert mit der Stack-Definition? | **Behalten** als nicht bereitgestellter Entwurf. Löschen ist ein zweiter Schritt über „Entwurf verwerfen“ (§8) | im selben Dialog mitlöschen |
| E2 | Volumes löschen? | **Standard behalten**, ein Kontrollkästchen „Volumes dieses Stacks löschen“ (alle aufgelisteten oder keines) | in dieser Version nie löschen; oder Auswahl je Volume |
| E3 | Von der Compose-CLI neu angelegte Container (nur Projektlabel) | **Mit entfernen**, in der Vorschau markiert, nur für bekannte Dienste (§3) | ablehnen (`stack_name_foreign`), Aufräumen nur auf der Konsole |
| E4 | Aufbewahrte Sicherungs-Container (`…-dockpit-bak-…`) | **Mit entfernen** | behalten (dann bleiben Netzwerke und Volumes belegt) |
| E5 | Teilfehler oder Neustart während des Löschens | **Anhalten** und den Rest nennen. Weiter nur über neue Vorschau und Bestätigung | Recovery löscht selbstständig zu Ende |

## 1. Umfang

| Objekt | Verhalten |
|---|---|
| Container des Stacks (auch verwaiste Dienste) | stoppen und entfernen, `force=false`, `v=false` |
| Sicherungs-Container des Stacks | entfernen, Eintrag aus `backups.json` streichen (E4) |
| Vom Stack angelegte Netzwerke | entfernen, wenn danach **kein** Container mehr darauf verweist |
| Benannte Volumes des Stacks | behalten; nur mit E2-Auswahl entfernen |
| Anonyme Volumes, Bind-Quellen, Images | **nie** anfassen |
| Externe Netzwerke und Volumes | **nie** anfassen |
| `compose.yaml`, `stack.json` | bleiben (E1) |
| `deployed.yaml` | wird gelöscht, der Stack gilt als nicht bereitgestellt |

Anwendbar auf jeden Stack in Dockpit: bereitgestellt, importiert (auch vor der ersten Bereitstellung) oder mit Resten eines zurückgerollten Apply. Nicht importierte Compose-Projekte bleiben außen vor. Nicht enthalten: einzelne Dienste, `prune`, Image-Löschen, Stopp ohne Entfernen.

Hat der Stack keine entfernbare Ressource und ist nicht bereitgestellt → `422 no_changes`. Ist er bereitgestellt, aber ohne Ressourcen (`down` auf der Konsole), wird nur der Zustand zurückgesetzt.

## 2. Operationen

| Operation | Helper-Route | Body (≤ 1 KiB, strikt) | Antwort |
|---|---|---|---|
| `docker.stack.remove.preview` | `POST /v1/docker/stacks/{name}/remove/preview` | `{"deleteVolumes": bool}` | `200` Plan und Nonce |
| `docker.stack.remove` | `POST /v1/docker/stacks/{name}/remove` | `{"confirmNonce", "confirmName"}` | `202 {"jobId"}` |

Status über die bestehende Route `stack-jobs/{jobId}` (`peek()`, nur derselbe Benutzer). `dockpitd`: `POST /api/docker/stacks/{name}/remove/preview` und `…/remove`, Verwaltungszugriff + CSRF + Origin, Projektion mit Whitelist wie Stack-Spec §15. Helper: `stackElevated`, Name nach Regex, `stackGate` für die Vorschau (Budget 25 s).

- **Nonce:** `Kind=stack_remove`, gebunden an Benutzer, Grant, Name und Plan-Digest. Der Digest umfasst `deleteVolumes`, beide Revisionen und je Objekt ID bzw. Name, Klasse, Zustand, Stopp-Timeout sowie den Volume-Fingerabdruck.
- **Ausführen:** wie Stack-Spec §11.2: Nonce, Name byte-genau, `jobs.run.TryLock`, Plan neu berechnen, Digest vergleichen (`409 conflict`), Container sperren (`409 edit_in_progress`), Verzeichnis-Identität merken (ST-39), Journal, Audit, `202`.
- **Vom Client kommen nur** Name, `deleteVolumes`, Nonce und Bestätigung. IDs, Volume-Namen und Pfade bestimmt ausschließlich der Helper.
- Keine Policy-Prüfung: Ein Stack, der die aktuelle Policy verletzt, muss entfernbar bleiben. Ablagefehler des Stacks (`broken` in der Stack-Ablage) → `409 stack_storage_invalid`.
- **Sperren:** Offene Journale oder ein defekter Zustandsordner (`stateBroken`) → `409 busy`, auch in der Vorschau.
- **Statusantwort** für `kind=stack_remove`: Schritte aus §7, dazu die Objektliste mit Art, Name und Ergebnis (`removed`, `already_gone`, `kept`, `failed`). `checkStackJob` in `dockpitd` muss alle neuen Werte kennen, sonst lehnt es die Antwort ab.

## 3. Bestandsaufnahme (SR-1)

Gesucht wird wie ST-30 über `com.docker.compose.project=<name>` und `io.dockpit.stack=<name>`. `readStackInventoryWithAdoption` ist dafür zu streng (es bricht bei Compose-CLI-Containern und doppelten Diensten ab), das Entfernen braucht eine eigene Funktion.

**Container**

| Klasse | Merkmal | Ergebnis |
|---|---|---|
| `backup` | ID **und** Sicherungsname stehen in `backups.json`, Projektlabel = Name | entfernen (E4) |
| `dockpit` | beide Labels = Name | entfernen |
| `adopted` | ID in `adopted.containers`, Projektlabel = Name, kein `io.dockpit.stack` | entfernen |
| `recreated` | nur Projektlabel, Dienst in `deployedServices` oder `adopted.containers`, `com.docker.compose.oneoff=False` und `com.docker.compose.container-number=1` (wie `isPrimaryComposeContainer`) | entfernen, markiert (E3) |
| `unrelated` | alle übrigen mit Projektlabel (anderer Dienst, `oneoff` nicht `False`, andere Nummer) | bleibt, wird angezeigt |

- Die Klassen werden **in dieser Reihenfolge** geprüft, der erste Treffer gilt.
- Nach jedem entfernten Container wird ein `backups.json`-Eintrag mit dieser ID sofort gestrichen, unabhängig von der Klasse. `backups.json` nicht lesbar → `409 stack_storage_invalid`. Eine laufende Sicherung wird mit Zustand angezeigt.
- Die eigene Bestandsfunktion darf Sicherungs-Container **nicht** ausblenden (anders als das Stack-Inventar nach PR #72).
- `409 stack_state_ambiguous`: `io.dockpit.stack` ohne passendes Projektlabel oder mit anderem Wert, Swarm-Labels, mehr als 48 Container, mehr als 8 Netzwerke oder 32 Volumes.
- `409 stack_name_foreign`: Stack weder bereitgestellt noch importiert und nur Objekte ohne `io.dockpit.stack`.
- `paused`, `removing` → `409 stack_service_state`. `restarting` und `dead` sind erlaubt (ein Stack in der Neustartschleife muss entfernbar sein).

**Externe Ressourcen (SR-2):** `deployed.yaml` und `compose.yaml` werden nur geparst (ohne Policy, Parse-Semaphor). Jeder dort als `external: true` genannte Netzwerk- oder Volume-Name ist ausgeschlossen, auch wenn er Stack-Labels trägt. Lässt sich eine vorhandene Datei nicht parsen, werden **keine** Netzwerke und Volumes entfernt (`definition_unreadable`), Container trotzdem.

**Netzwerke** (Kandidaten nach Label, nie nach dem Namen aus dem YAML)

- Entfernbar: Projektlabel = Name und (`io.dockpit.stack` = Name, oder ID in `adopted.networks`, oder E3: mindestens ein zu entfernender Container hängt daran), nicht extern.
- Zusätzlich darf **kein** verbleibender Container darauf verweisen, auch kein gestoppter. Geprüft über die ungefilterte Containerliste (`all=true`), weil `Containers` im Network-Inspect gestoppte nicht zuverlässig nennt (VM prüfen). Sonst `network_kept`.
- Ein verbleibender Container verweist auf ein Netzwerk, wenn in `NetworkSettings.Networks` der Schlüssel gleich dem Netzwerknamen **oder** `NetworkID` gleich der ID ist, oder `HostConfig.NetworkMode` gleich Name oder ID ist. Fehlt `NetworkSettings` in der Antwort oder ist die Liste nicht lesbar (auch über der Größengrenze), wird **kein** Netzwerk entfernt. (`ContainerSummary` hat `NetworkSettings` noch nicht.)

**Volumes** (nur mit `deleteVolumes`)

- Entfernbar: nicht extern, Treiber `local`, keine `Options`, und entweder beide Labels = Name oder Name und Fingerabdruck wie in `adopted.volumes`.
- Von keinem verbleibenden Container gemountet (ungefilterte Liste, `Mounts[].Name`). Sonst bleibt es mit Grund `in_use`.
- Volumes mit nur dem Projektlabel und ohne Übernahme werden nie gelöscht (`not_owned`).

**Verweise anderer Dockpit-Stacks:** Auch `compose.yaml` und `deployed.yaml` aller anderen Stacks werden geparst (höchstens 64, ein Parse-Platz, im Vorschaubudget), sobald Netzwerke zur Wahl stehen oder `deleteVolumes` gesetzt ist. Ein dort als `external` genanntes **Netzwerk** bleibt immer mit Grund `external`, ein dort genanntes **Volume** nur bei `deleteVolumes` (ohne die Wahl bleiben Volumes ohnehin, Grund `keep`). Lässt sich eine dieser Dateien nicht parsen oder reicht das Budget nicht, erscheint die Warnung `references_unchecked` mit den betroffenen Stacknamen. Restrisiko: Verweise aus Compose-Projekten außerhalb von Dockpit werden nicht erkannt.

## 4. Vorschau

```json
{
  "name": "media", "deleteVolumes": false,
  "containers": [{"service":"app","name":"media-app-1","class":"dockpit","state":"running","stopTimeout":10}],   // recreated zusätzlich: "image", "workingDir"
  "networks":   [{"name":"media_default","remove":true,"reason":""}],
  "volumes":    [{"name":"media_data","remove":false,"reason":"keep"}],
  "warnings": [], "calls": [], "estimatedSeconds": 45,
  "confirmNonce": "…", "expiresAt": "…"
}
```

- `reason`: `keep`, `external`, `in_use`, `not_owned`, `definition_unreadable`.
- `warnings`: `recreated_containers`, `unrelated_containers`, `anonymous_volumes_orphaned`, `network_namespace_dependents` (fremder Container nutzt `NetworkMode=container:` eines Stack-Containers), `draft_differs_deployed` (die bereitgestellte Fassung geht verloren), `volumes_data_loss`, `imported_volumes_block_name` (§8), `references_unchecked` (§3), `container_data_lost` („Daten außerhalb von Volumes und Binds gehen mit dem Container verloren.“).
- Für `recreated` zeigt die Vorschau zusätzlich Image und Compose-Arbeitsverzeichnis (längenbegrenzt), damit ein gleichnamiges fremdes Projekt erkennbar ist.
- Namen und Labels von `unrelated`-Containern sind fremdgesteuert. Der Helper prüft jeden Wert gegen seine Regex; ein ungültiges Dienstlabel wird `""`, damit der Stack entfernbar bleibt. Felder von `ContainerSummary` und die Antwortgröße sind begrenzt.
- `estimatedSeconds`: Summe aus Stopp-Timeout + 45 s je Container und 30 s je Netzwerk und Volume. Über `StackJobBudgetSeconds` → `422 stack_budget_exceeded`.

**`calls`** (SR-3: Vorschau und Aufruf aus je einer Funktion, wie RM-3):

```
POST   /v1.44/containers/<id>/stop?t=<n>
DELETE /v1.44/containers/<id>?force=false&v=false
DELETE /v1.44/networks/<id>
DELETE /v1.44/volumes/<name>?force=false
```

`DELETE /volumes/<name>` ist eine **neue Fähigkeit** des Helpers und weicht von Stack-Spec §7.1 („nicht verwendet“) ab; dort nachtragen. Die neue Engine-Methode `VolumeRemove` prüft `reVolumeName`, bevor der Name in den URL-Pfad gelangt; `NetworkRemove` akzeptiert wie bisher nur 64-hex. `force=true`, `v=true` und `prune` kommen im Code nicht vor.

## 5. Ablauf des Jobs

| # | Phase | Inhalt |
|---|---|---|
| 1 | `stopping` | Laufende und `restarting` Container nacheinander stoppen, abhängige zuerst (`deployedServices` rückwärts, übrige davor). `304` = schon gestoppt. Restart-Policy bleibt unverändert. Intent vor jedem Stopp ins Journal |
| 2 | `removing` | **Ab hier nicht umkehrbar.** Container entfernen (`404` = erledigt), danach Netzwerke, danach Volumes. Intent vor jedem Löschen ins Journal; scheitert das Schreiben, unterbleibt der Aufruf |
| 3 | `committing` | Verzeichnis-Identität prüfen (ST-39). Unter `stacks.mu`: `stack.json` per Read-Modify-Write (`deployedRevision`, `deployedAt`, `deployedBy`, `deployedServices`, `deployedProfiles` leer, `lastJobId`, `lastOutcome=removed`), dann `deployed.yaml` löschen. `draft*` bleibt; `adopted` wird wie unten bereinigt |
| 4 | `committed` | Journal löschen, Sperren frei, Audit |

**Übernahme bereinigen:** Jedes erfolgreich entfernte (oder mit `404` bestätigte) Netzwerk und Volume wird unter `stacks.mu` per Read-Modify-Write aus `adopted.networks` bzw. `adopted.volumes` gestrichen, auch bei `remove_partial` und in der Recovery (Grundlage: Journal; bei offenem Intent klärt ein Inspect). Sonst scheitert jede spätere Vorschau an `network_name_conflict` bzw. `volume_name_conflict`. Behaltene Volumes behalten ihren Fingerabdruck. Sind alle drei Listen leer oder verweisen sie nur noch auf entfernte Container, wird `adopted` entfernt. `stackAdoption.valid()` erlaubt eine leere Containerliste, wenn Volumes oder Netzwerke eingetragen sind (Downgrade-Hinweis in `INSTALL.md`).

Unmittelbar vor jedem Löschen:

- Netzwerk: Inspect über die volle ID, ID byte-gleich, Projektlabel = Name, `Containers` leer, erneuter Verweis-Check (ST-29 ohne Job-Label, da das Netzwerk aus früheren Jobs oder aus dem Import stammt; eigene Funktion, `removeJobNetwork` bleibt unverändert).
- Volume: Inspect, Fingerabdruck gleich dem Wert aus der Vorschau (die API löscht nur über den Namen).

**Teilfehler**

| Fehler | Verhalten | Ergebnis |
|---|---|---|
| Stopp schlägt fehl (Phase 1) | die vom Job gestoppten wieder starten (geprüfter Start) | `rolled_back`; scheitert ein Start, `remove_partial` mit `restart_failed` |
| Container lässt sich nicht entfernen (z. B. `409`, läuft wieder) | sofort anhalten, keine Netzwerke und Volumes anfassen, Zustand in `stack.json` bleibt „bereitgestellt“ | `remove_partial` |
| Netzwerk oder Volume lässt sich nicht entfernen (alle Container sind weg) | mit dem nächsten Objekt weiter, Commit ausführen | `removed` mit Hinweis `network_kept` bzw. `volume_kept` |
| Commit scheitert (Ablage) | Journal bleibt, `409 busy` bis zur Recovery | `code=stack_storage_invalid` |

Bei `remove_partial` werden `lastJobId` und `lastOutcome` geschrieben, `deployed*` bleibt. `validate()` in `dockeredit/stack_store.go` und `stackLastOutcomes` in `api/stack_codes.go` kennen die neuen Werte. Nach `remove_partial` wird das Journal gelöscht. Eine neue Vorschau plant nur den Rest, auch Apply bleibt möglich (E5).

## 6. Abbruch, Shutdown, Neustart

- Kein Abbrechen aus der Oberfläche. Der Job läuft bei geschlossenem Browser weiter.
- SIGTERM: wie Stack-Spec §11.8. Der laufende Aufruf wird beendet, danach kein neuer Schritt, Ergebnis `interrupted`, Journal bleibt.
- Journal `edit-journal/stack-<jobId>.json`, **Version 6, `kind="stack_remove"`** (älterer Helper: `busy`, fail closed). Inhalt: `jobId`, `user`, `stack`, `planHash`, `phase`, `intent`, `startedAt`, `dirDev`, `dirIno`, Container (`id`, `name`, `wasRunning`, `stopped`, `removed`), Netzwerke (`id`, `name`), Volumes (`name`, `fingerprint`). Kein YAML, keine Env- oder Labelwerte. Alle Leser des Journalverzeichnisses (`stack_journal.go`, `journal.go`, `stack_discard.go`, `cleanup.go`) müssen die Version kennen.
- Version 6 wird strikt und mit Whitelists für jedes Feld geprüft (64-hex-IDs, `reNetworkName`, `reVolumeName`, Obergrenzen aus §3); die Pflichtfelder von Apply (`revision`, `services`) gelten hier nicht. `containerIDs()` liefert für Version 6 alle Container-IDs des Journals, damit sie bis zur Recovery gesperrt sind.
- Die Recovery verzweigt **zuerst nach `kind`**, dann nach Phase. Eine unbekannte Kombination ändert nichts: Journal bleibt, `409 busy`. Sie darf nie im Apply-Rollback landen. Metadaten liest sie mit `readStackMetadata`, nicht mit `load` (das zwischen `stack.json` und dem Löschen von `deployed.yaml` fehlschlägt).
- Recovery (Benutzer `system`, Audit `recover`):

| Phase im Journal | Aktion |
|---|---|
| `prepared`, `stopping` | vorher laufende, noch vorhandene Container starten → `rolled_back` |
| `removing` | **nichts löschen und nichts starten** → `remove_partial`, Journal löschen |
| `committing` | Schritt 3 idempotent abschließen, `broken` neu bewerten |
| `committed` | Journal löschen |

Docker nicht erreichbar → Journal bleibt, nächster Versuch wie bisher.

## 7. Fehlercodes und Texte

Keine neuen HTTP-Fehlercodes. Verwendet: `stack_not_found`, `stack_storage_invalid`, `stack_state_ambiguous`, `stack_service_state`, `stack_name_foreign`, `stack_budget_exceeded`, `stack_unavailable`, `stack_unsupported`, `no_changes`, `busy`, `conflict`, `edit_in_progress`, `denied`, `elevation_required`, `rate_limited`, `too_many_confirmations`, `docker_unavailable`.

Neu und in `dockpitd`-Whitelists, `API.md` und `de.json` nachzuziehen (Jelena):

- Jobausgänge `removed`, `remove_partial` (auch als `lastOutcome`; ein älterer Helper stuft solche Metadaten als `broken` ein, Downgrade-Hinweis in `INSTALL.md`).
- Hinweise `network_kept` (besteht), `volume_kept`, `restart_failed`; Gründe und Warnungen aus §4; Schritte `stop`, `container_remove`, `network_remove`, `volume_remove`, `commit`.
- `no_changes` braucht in diesem Dialog einen eigenen Text („Nichts zu entfernen“).

Textvorschläge: „Stack entfernen …“; „Volumes dieses Stacks löschen. Die Daten gehen unwiderruflich verloren.“; „Teilweise entfernt. Prüfen Sie den Rest und starten Sie das Entfernen erneut.“

**Oberfläche (Kilian):** Abschnitt „Gefahrenzone“ im Stack-Editor. Dialog `role="alertdialog"` mit „Wird entfernt“, „Bleibt erhalten“ (mit Grund), Warnungen, aufklappbaren `calls`, Countdown, Namenseingabe byte-genau, destruktivem Button. Kontrollkästchen standardmäßig aus; Umschalten holt eine neue Vorschau (neue Nonce, Eingabe leeren). Fortschritt über die bestehende Job-Komponente, danach Editor und Liste neu laden.

## 8. Änderung an „Entwurf verwerfen“ (Stack-Spec §8.4)

Ohne Anpassung wäre die Definition nach dem Entfernen nicht löschbar, weil behaltene Volumes und die Übernahme `stack_deployed` auslösen. Neu:

- `409 stack_deployed` nur noch bei `deployed.yaml`, `deployedRevision`, `applying.yaml`, offenem Journal oder vorhandenen **Containern oder Netzwerken** mit einem der beiden Labels.
- `adopted` und Volumes blockieren nicht mehr. Die Vorschau listet die verbleibenden Volumes; `discard` löscht sie nie.
- Volumes ohne `io.dockpit.stack` (aus dem Import) sperren danach den Namen (`stack_name_foreign`). Die Vorschau warnt mit `imported_volumes_block_name`.

Unverändert nutzbar: erneutes Bereitstellen eines entfernten Stacks mit den behaltenen Volumes, auch bei importierten (veraltete `adopted`-IDs dürfen nicht stören, Test SR-T-12).

## 9. Audit und Sicherheit

Ereignisse `docker_stack_remove_preview|remove_start|remove_end`, im Helper mit Präfix `helper_`; dazu `denied` und `recover`. `remove_start` wird synchron vor dem ersten Docker-Aufruf geschrieben (RM-2). Felder: Zeit, Benutzer, Request-ID, Stack, Job, `deleteVolumes`, je Container Name, ID, Klasse, je Netzwerk und Volume Name und Aktion, am Ende Ergebnis, Schritt, Hinweise, Dauer. Nie YAML, Env- oder Labelwerte, Nonces.

- `helper_docker_stack_remove_start` enthält jedes Objekt **ungekürzt**. Reicht die Größengrenze von `Bound()` nicht, wird auf mehrere Ereignisse derselben Job-ID aufgeteilt, oder es gibt je Löschung ein eigenes Ereignis.
- `remove_end` nennt je Objekt das Ergebnis (`removed`, `already_gone`, `kept`, `failed`).
- `dockpitd` schreibt für `kind=stack_remove` `docker_stack_remove_end`, nicht `apply_end`.

Für Elena:

| Risiko | Gegenmaßnahme |
|---|---|
| Datenverlust | Volumes Standard aus, nur eigene oder übernommene mit Fingerabdruck, nie `force`, Binds nie |
| Fremde Objekte über gleichen Projektnamen (E3) | nur bekannte Dienste, markiert, in der Nonce per ID festgeschrieben, Namensbestätigung. **Abweichung von ST-30, von Elena freigegeben** (Auflagen M2 in §3/§4) |
| Gestohlene Sitzung | Verwaltungszugriff, CSRF, Origin, Nonce, Audit |
| Zustand ändert sich zwischen Vorschau und Löschen | Digest-Vergleich, Prüfung je Objekt, `force=false` |

Unit und Packaging: keine neuen Capabilities, Pfade oder Exec-Aufrufe, Unit unverändert (`systemd-analyze security` bestätigen, Basiswert 4,5).

## 10. Tests

Unit (Fake-Engine; je Fall Status, Ergebnis, Audit und exakte Aufruffolge):

| # | Fall |
|---|---|
| SR-T-1 | Standardfall: Stopp-Reihenfolge, Container und Netzwerk weg, Volume bleibt, `deployed.yaml` fehlt, Metadaten gültig |
| SR-T-2 | `deleteVolumes`: eigenes und übernommenes Volume weg; extern, `not_owned`, `in_use`, mit `Options`, geänderter Fingerabdruck bleiben; `external` in einem anderen Stack bleibt, unlesbare fremde Definition → `references_unchecked` |
| SR-T-3 | externes Netzwerk/Volume mit Stack-Labels bleibt; unlesbare Definition → nur Container |
| SR-T-4 | Netzwerk mit fremdem, **gestopptem** oder nie gestartetem (`created`, leere `NetworkID`) Container → `network_kept`; fehlendes `NetworkSettings` → kein Netzwerk entfernt |
| SR-T-5 | Klassen aus §3 einschließlich `recreated`, `unrelated`, Sicherung (`backups.json` bereinigt), `stack_name_foreign`, `ambiguous` |
| SR-T-6 | Nonce, falscher Name, fremder Benutzer, ohne Erhöhung, Zustandsänderung → kein Schreibaufruf |
| SR-T-7 | Stopp-Fehler → Neustart; Lösch-Fehler → `remove_partial`; zweite Vorschau plant nur den Rest |
| SR-T-8 | Absturz je Phase und SIGTERM; Recovery löscht in `removing` nichts |
| SR-T-9 | Absturz zwischen `stack.json` und Löschen von `deployed.yaml`; ersetztes Verzeichnis (ST-39) |
| SR-T-10 | Golden-Test der `calls`; nie `force=true`, `v=true`, `prune` |
| SR-T-11 | `discard` nach §8, mit Volumes und Übernahme; mit Containern weiter `409` |
| SR-T-12 | Entfernen → erneutes Apply mit behaltenen Volumes, eigener und importierter Stack; importierter Stack mit Netzwerk, mit und ohne `deleteVolumes`, auch nach Teilfehler; `adopted` mit leerer Containerliste gültig |
| SR-T-13 | Maximalzahl (48 Container, 8 Netzwerke, 32 Volumes): nichts im Audit als „dropped“ gezählt |
| SR-T-14 | Journal v6: ungültige Felder und unbekannte Phase ändern nichts (`busy`), nie Apply-Rollback; Container bis zur Recovery gesperrt; Intent-Schreibfehler → kein Aufruf |

VM (Wegwerf-VM Debian 13, Docker 26.1 `docker.io` und Docker CE; zusätzlich Nutzertest auf Ubuntu Server 26 mit dort notierter Docker- und systemd-Version; nie auf dem Entwicklerrechner):

| # | Nachweis |
|---|---|
| SR-V-1 | Zwei Dienste mit Netzwerk, Volume, Bind: nach dem Entfernen `docker ps -a`, `network ls`, `volume ls`, Bind-Daten prüfen |
| SR-V-2 | Mit Volume-Löschung; externes Netzwerk und Volume bleiben |
| SR-V-3 | Fremder gestoppter und nie gestarteter (`created`) Container am Projektnetz: Inhalt von Network-Inspect und `DELETE`-Verhalten protokollieren |
| SR-V-4 | Importierter Stack vor und nach `docker compose up` auf der Konsole |
| SR-V-5 | Container in der Neustartschleife; `dead`, falls erzeugbar |
| SR-V-6 | `systemctl restart dockpit-helper` während Stopp und Löschen; Docker-Neustart während des Jobs |
| SR-V-7 | Entfernen, erneut bereitstellen (Daten vorhanden), dann verwerfen |

## 11. Nachzuziehen nach der Umsetzung

`API.md`, `FRONTEND.md`, `INSTALL.md` (Entfernen, Downgrade), `ROADMAP.md`, Stack-Spec §7.1, §8.4 und die Verweise auf „Phase E“.

**Voraussetzung:** Das Entfernen setzt auf PR #72 (`feature/stack-backup-inventory`: behaltene Sicherungen im Stack-Inventar ausblenden) auf.
