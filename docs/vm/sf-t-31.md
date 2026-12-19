# VM-Test SF-T-31 und SF-T-15 (Sandbox der Ordner-Unit)

Spec `docs/specs/stack-folders.md` §14. **Nur auf einer Wegwerf-VM mit Debian 13 als root ausführen.**

## Was geprüft wird

Die Unit `dockpit-folder.service` wird mit dem Produktionscode gestartet (`Config` → `New` → `unitControl.run`, argv aus `unitControl.args`). Ersetzt ist nur das Programm hinter `--`: statt `dockpit-helper folder-worker` läuft eine Probe (das Testbinary selbst). Dieselbe Probe läuft zum Vergleich ohne Sandbox als der Admin. Bei den Zugriffsprüfungen heißt `PASS`: ohne Sandbox möglich, in der Unit gesperrt. Ausnahme `write_etc`: In `/etc` darf der Admin auch ohne Sandbox nicht schreiben (`EACCES`); `PASS` heißt dort, dass die Unit stattdessen `EROFS` meldet, `/etc` also schreibgeschützt eingehängt ist.

Zwei Durchläufe: `default_sockets` (`/run/dockpit/helper.sock`, `/run/docker.sock`) und `other_sockets` (abweichende Sockets, vom Test selbst unter `/run` angelegt).

## Voraussetzungen auf der VM

Debian installiert `sudo` nicht immer mit (etwa wenn bei der Installation ein root-Passwort gesetzt wurde). Dann zuerst als root (`su -`) `apt update && apt install -y sudo && usermod -aG sudo <name>` und neu anmelden.

Ist Docker schon vorhanden (z. B. `docker-ce`), **kein** `apt install docker.io`; der Block installiert es nur, wenn `docker` fehlt.

```sh
sudo apt update && sudo apt install -y dbus
command -v docker >/dev/null || sudo apt install -y docker.io
sudo usermod -aG docker "$USER"   # der Admin; Home muss /home/<name> sein, UID >= 1000
```

Dockpit muss nicht installiert sein. Ohne Installation legt der Test `/run/dockpit` leer an und entfernt es wieder (Hinweiszeile `note:`).

## Bauen und übertragen (Entwicklerrechner, im Repo-Root, Branch `main`)

```sh
test -z "$(git status --porcelain)" &&
(cd backend && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 ~/.local/go-1.27.4/go/bin/go test -c -tags vm -o ../bin/sft31.test ./internal/secretfolder) &&
{ git rev-parse HEAD; sha256sum bin/sft31.test; } > bin/sft31-stand.txt &&
scp bin/sft31.test bin/sft31-stand.txt <benutzer>@<vm>:
```

Die erste Zeile bricht bei nicht sauberem Arbeitsbaum ab, ohne Meldung; dann wird auch nichts übertragen. Das Binary liegt in `bin/` (nicht versioniert). Testdateien mit Build-Tag `vm` kommen in kein Release-Binary und nicht ins `.deb`.

## Ausführen

Auf der VM, als der Admin angemeldet:

```sh
sudo ./sft31.test -test.run '^TestVMSandbox$' -test.v -vm.admin "$USER" 2>&1 | tee sft31.log
{ cat /etc/debian_version; uname -r; systemctl --version | head -1; findmnt -T /home
  sha256sum sft31.test; cat sft31-stand.txt; } | tee sft31-vm.txt
```

Ohne `-vm.admin` wird der Test übersprungen (`SKIP`); das ist kein Ergebnis.

## Erwartete Ausgabe

Bestanden:

```
--- PASS: TestVMSandbox
    --- PASS: TestVMSandbox/default_sockets
    --- PASS: TestVMSandbox/other_sockets
PASS
```

Darüber steht je Prüfung eine Zeile `PASS <name>: ...` oder `FAIL <name>: ...`, je Durchlauf:

| Zeilen | Erwartung in der Unit | Test |
|---|---|---|
| `io_uring_setup`, `_enter`, `_register` | `EPERM` | SF-T-31 |
| `node:` / `property:` je Socket-Pfad | verdeckt, in `InaccessiblePaths` | SF-T-31 (abweichende), SF-T-15 |
| `environment:...`, `environment_in_unit` | Aufrufe von `systemd-run` und `systemctl` mit leerer Umgebung | SF-T-31 |
| `socket_AF_UNIX`, `_INET`, `_INET6`, `_NETLINK`, `connect:` | `EAFNOSUPPORT` | SF-T-15 |
| `read_foreign_home`, `home_list`, `read_tmp` | `ENOENT`, nur das eigene Home | SF-T-15 |
| `write_etc`, `write_outside_home` | `EROFS` | SF-T-15 |
| `network_interfaces` | nur `lo` | SF-T-15 |
| `group_docker_inherited` | Gruppe `docker` ist in der Unit (deshalb die Sperren) | SF-T-15 |
| `argv`, `run`, `settle` | Produktions-argv, normaler Lauf, inaktiv | |
| `NoNewPrivs`, `Seccomp`, `Cap*` | `1`, `2`, `0000000000000000` | |

`info`-Zeilen sind keine Prüfung. Die Zeile `info systemd-analyze security ...` nennt den Wert, den Spec §8 festhalten will (Ziel höchstens 3,0).

## Zurückmelden

`sft31.log` und `sft31-vm.txt` vollständig, dazu den Commit (erste Zeile von `sft31-stand.txt`) nennen. Die beiden Prüfsummen von `sft31.test` in `sft31-vm.txt` müssen gleich sein. Bei `FAIL` zusätzlich:

```sh
sudo journalctl -u dockpit-folder.service -n 50 --no-pager
```

Ein Fehlschlag mit `precondition:` sagt, was auf der VM fehlt. Ist sonst ein Zugriff schon ohne Sandbox gesperrt (z. B. `kernel.io_uring_disabled` ungleich 0), ist die Zeile nicht aussagekräftig und deshalb `FAIL`.

Ist auf der VM für [sf-t-16-24.md](sf-t-16-24.md) eine Abbilddatei auf `/home` eingehängt, die Ergebnisdateien vor einem Neustart sichern (dort „Ergebnisse sichern“).

## Spuren und Aufräumen

Der Test ändert nichts Bestehendes. Er legt eigene Verzeichnisse `dockpit-sft31*` unter `/usr/local/lib`, `/home`, im Admin-Home, unter `/run` und `/tmp` an, dazu `/tmp/TestVMSandbox*`, und entfernt sie. Eine Datei `/etc/dockpit-sft31-*` entsteht nur, wenn die Sandbox versagt, und wird ebenfalls entfernt. Nach einem Abbruch (Strg-C) Reste so suchen:

```sh
sudo find /usr/local/lib /home /run /tmp /etc -maxdepth 2 \( -name 'dockpit-sft31*' -o -name 'TestVMSandbox*' \)
```

`/run/dockpit` legt der Test nur an, wenn es fehlt. **Nur ohne installiertes Dockpit** einen Rest mit `sudo rmdir /run/dockpit` entfernen (nie rekursiv). Schlägt `rmdir` fehl, die VM neu starten (`/run` liegt im Arbeitsspeicher). Mit installiertem Dockpit gehört das Verzeichnis dem Helper und bleibt.

## Was dieser Test nicht belegt (Verdrahtung der Socket-Flags)

- Belegt: Werte in `secretfolder.Config` gelangen über `New` in die argv und in die laufende Unit (VM: `other_sockets`; Unit-Test `TestConfigSocketsReachUnit`).
- Nicht belegt: dass der installierte Helper `--socket` und `--docker-socket` in `Config` einsetzt. Das ist eine Zeile in `backend/cmd/dockpit-helper/main.go` (`HelperSocket: *sock, DockerSocket: *dockerSocket`), geprüft nur durch Review. Vor Schritt 9 waren `create`/`fix` gesperrt und der Helper startete die Unit nie; mit einem Stand ab Schritt 9 ist es auf der VM beobachtbar.
- Noch offen (Teil von SF-T-16): Helper mit abweichenden Sockets starten, `sudo busctl monitor org.freedesktop.systemd1 > bus.log` mitlaufen lassen, einmal einen Ordner anlegen und in `bus.log` die `InaccessiblePaths` des Aufrufs `StartTransientUnit` prüfen.
- Ebenfalls nicht Teil: Aufruf aus der gehärteten Helper-Unit und `openat2` (SF-T-16), Abbruchwege (SF-T-24), Debian 12.
