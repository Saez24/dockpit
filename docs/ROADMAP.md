# Roadmap

Zielsystem zuerst Debian (12/13), weitere Distributionen über eine Abstraktionsschicht (apt, dnf, pacman).

## 0.1 – Gerüst ✅
- System-Metriken (CPU, RAM, Laufwerke, Netzwerk), Container-Liste mit Start/Stop/Neustart, Angular-Shell.

## 0.2 – Absicherung ✅ (Kern fertig)
- ✅ Login über PAM, Sessions (Idle 30 min, max. 12 h), CSRF-Token + Origin-Prüfung, Rate-Limit
- ✅ HTTPS (selbstsigniert automatisch oder eigenes Zertifikat); Klartext nur auf Loopback
- ✅ Audit-Log (JSON-Zeilen) für Login und Docker-Aktionen
- ✅ Rechte-Trennung: Web-Dienst ohne Root, Helper per Unix-Socket (Dateirechte + SO_PEERCRED)
- ⏳ Offen: systemd-Units auf echtem System testen, Sessions persistent/mehrere Instanzen, Reverse-Proxy-Header, .deb

## 0.2.1 – Ersteinrichtung & Verwaltungszugriff ✅
- ✅ Einrichtungsseite mit einmaligem Code (nur root sichtbar), legt ersten Admin als Linux-Benutzer an; CLI `add-admin`/`setup-info`
- ✅ „Verwaltungszugriff“-Button (Passwort erneut, nur Gruppe sudo/wheel, 15 Min. gleitend), ändernde Aktionen erfordern ihn
- ⏳ Ab 0.3: Der Helper soll privilegierte Operationen zusätzlich nur mit einem vom Helper selbst ausgestellten Erhöhungs-Token ausführen
  (Verteidigung in der Tiefe, falls der Web-Dienst kompromittiert wird)

## 0.2.2 – Echtzeit-Systemmonitor ✅
- ✅ CPU gesamt + je Thread (+ Frequenz, Topologie), RAM/Swap, Netzwerk (physisch vs. virtuell), Energie (RAPL via Helper, hwmon, Batterie) als SSE-Stream
- ✅ Geteilter Sampler nur bei Zuschauern, 0 Allokationen pro Tick, API-Beschreibung in `docs/API.md`
- ⏳ Offen: Frontend für den Stream (Claude Code), Container-Auslastung effizient über cgroup-Dateien statt Docker-Stats-API, Plattenlast (IOPS/Durchsatz), Temperaturen

## 0.3 – Benutzer & Gruppen
- Anlegen, ändern, löschen, Gruppenzugehörigkeit, Passwort setzen (`useradd`, `usermod`, `chpasswd`)

## 0.4 – SMB-Freigaben
- Freigaben als Include-Datei unter `/etc/samba/conf.d/`, Samba-Benutzer (`smbpasswd`), `testparm`-Validierung vor Reload

## 0.5 – Docker vertiefen
- Logs live, Compose-Stacks, Netzwerke, Volumes, Images
- Container-Update-Check (Image-Digest gegen Registry), Benachrichtigung, Update per Klick

## 0.6 – System
- apt update/upgrade mit Live-Ausgabe, Reboot-Hinweis; Ordner-Rechte und ACLs

## Später
- Storage: SMART, Mounts, ext4/XFS/Btrfs/ZFS, mdadm-RAID, Snapshots, Quotas (zuerst nur lesend)
- Weitere Distributionen, .deb-Paket, Mehr-Host-Betrieb

## Leitplanken
- Destruktive Aktionen: Bestätigung per Namenseingabe, Vorschau der Befehle, Audit-Log
- Eingaben nie an eine Shell durchreichen, immer Argumentlisten und Whitelist-Validierung
- Code aus CasaOS (Apache-2.0) und WUD (MIT) nur mit Lizenzhinweis übernehmen
