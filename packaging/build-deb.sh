#!/bin/sh
# Baut dist/dockpit_<version>_amd64.deb aus bin/ und frontend/dist (vorher: make build).
set -eu
cd "$(dirname "$0")/.."
VERSION="${VERSION:-0.2.2}"
ARCH=amd64
ROOT=dist/pkg
rm -rf "$ROOT" && mkdir -p "$ROOT/DEBIAN" "$ROOT/usr/bin" "$ROOT/usr/share/dockpit" \
    "$ROOT/lib/systemd/system" "$ROOT/etc/pam.d" "$ROOT/etc/default"
install -m 0755 bin/dockpitd bin/dockpit-helper "$ROOT/usr/bin/"
cp -r frontend/dist/frontend/browser "$ROOT/usr/share/dockpit/web"
install -m 0644 packaging/*.service "$ROOT/lib/systemd/system/"
install -m 0644 packaging/pam-dockpit "$ROOT/etc/pam.d/dockpit"
install -m 0644 packaging/default-dockpit "$ROOT/etc/default/dockpit"
install -m 0755 packaging/deb/postinst packaging/deb/prerm packaging/deb/postrm "$ROOT/DEBIAN/"
printf '/etc/pam.d/dockpit\n/etc/default/dockpit\n' > "$ROOT/DEBIAN/conffiles"
SIZE=$(du -sk "$ROOT" | cut -f1)
cat > "$ROOT/DEBIAN/control" <<CTL
Package: dockpit
Version: $VERSION
Architecture: $ARCH
Maintainer: Dockpit Contributors <noreply@example.invalid>
Installed-Size: $SIZE
Section: admin
Priority: optional
Depends: libc6 (>= 2.34), libpam0g, docker.io | docker-ce, docker-compose | docker-compose-v2 | docker-compose-plugin, passwd, adduser, smartmontools
Homepage: https://github.com/Saez24/dockpit
Description: Schlankes Web-Cockpit für Docker und Linux-Server
 Dashboard (CPU, RAM, Laufwerke, Netzwerk), Docker-Container-Verwaltung,
 Anmeldung über PAM. Benutzer- und SMB-Verwaltung folgen.
CTL
mkdir -p dist && dpkg-deb --root-owner-group -b "$ROOT" "dist/dockpit_${VERSION}_${ARCH}.deb"
