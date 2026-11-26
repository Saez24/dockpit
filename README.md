# Dockpit

Schlankes, offenes Web-Cockpit für Linux-Server und Homeserver: Docker-Container, Systemauslastung,
Benutzer und SMB-Freigaben in einer Oberfläche. Gedacht als Lücke zwischen Portainer, Cockpit und
Unraid-ähnlichen Dashboards. **Arbeitstitel – Name ist noch nicht final.**

**Status:** Meilenstein 0.2.1 (Login, Ersteinrichtung, Verwaltungszugriff). Noch nicht für den Produktivbetrieb empfohlen:
systemd-Units und Paketierung sind ungetestet, Benutzer-/SMB-Verwaltung fehlt noch.

## Aufbau

- `backend/cmd/dockpitd` – unprivilegierter Web-Dienst (nur Standardbibliothek): API, Sessions, CSRF, TLS, Audit-Log.
- `backend/cmd/dockpit-helper` – kleiner Root-Dienst, prüft Passwörter über PAM (cgo, `libpam0g-dev`).
- `frontend/` – Angular-App (Standalone Components, Signals).
- `docs/ROADMAP.md` – Meilensteine und Sicherheitsleitplanken.

## Entwicklung

```bash
make build && make test
make dev        # zeigt die drei Startbefehle (Helper als root, Web-Dienst, ng serve)

cd /home/developer/projects/dockpit
VERSION=0.2.3 make deb
```

Installation auf einem Server (.deb, inkl. Docker + Compose): siehe `docs/INSTALL.md`.

## Sicherheit

Login über PAM (Linux-Konten, nur Gruppe `dockpit-admin`/`sudo`/`wheel`), Sessions mit HttpOnly/SameSite=Strict-Cookie,
CSRF-Token, Rate-Limit, Audit-Log, TLS (selbstsigniert oder eigenes Zertifikat). Ohne TLS lauscht der Dienst nur auf
`127.0.0.1`. Details und bekannte Grenzen: `docs/INSTALL.md`.

## Lizenz

Noch offen (Vorschlag: Apache-2.0, kompatibel mit dem Übernehmen von Code aus CasaOS und WUD).
