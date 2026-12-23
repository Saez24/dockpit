#!/bin/sh
# Baut dist/dockpit_<version>_amd64.deb aus bin/ und frontend/dist (vorher: make build).
set -eu
cd "$(dirname "$0")/.."
if [ -z "${VERSION:-}" ]; then
    commit=$(git rev-parse --short HEAD)
    tag=$(git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*' \
        --exclude 'v*[!0-9.]*' --exclude 'v*.*.*.*' HEAD 2>/dev/null || true)
    suffix=
    if [ -n "$(GIT_OPTIONAL_LOCKS=0 git status --porcelain --untracked-files=no)" ]; then
        suffix=.dirty
    fi
    if [ -z "$tag" ]; then
        VERSION="0.0.0+git.$commit$suffix"
    else
        VERSION="${tag#v}"
        distance=$(git rev-list --count "refs/tags/$tag..HEAD")
        if [ "$distance" -gt 0 ] || [ -n "$suffix" ]; then
            VERSION="$VERSION+git.$distance.$commit$suffix"
        fi
    fi
fi
case "$VERSION" in
    [!0-9]*|*[!0-9A-Za-z.+~:-]*) echo "Ungültige Paketversion" >&2; exit 1 ;;
esac
dpkg --validate-version "$VERSION"
ARCH=amd64
ROOT=dist/pkg
DOC="$ROOT/usr/share/doc/dockpit"
MAN="$ROOT/usr/share/man/man8"
MAINTAINER='Dockpit Contributors <noreply@example.invalid>'
rm -rf "$ROOT" && mkdir -p "$ROOT/DEBIAN" "$ROOT/usr/bin" "$ROOT/usr/share/dockpit" \
    "$ROOT/usr/lib/systemd/system" "$ROOT/etc/pam.d" "$ROOT/etc/default" "$ROOT/etc/dockpit" \
    "$DOC/examples" "$MAN" "$ROOT/usr/share/lintian/overrides"
install -m 0755 bin/dockpitd bin/dockpit-helper "$ROOT/usr/bin/"
cp -r frontend/dist/frontend/browser "$ROOT/usr/share/dockpit/web"
# Canonical path (DEP17). Debian 12/13 are merged-/usr, /lib is a link to usr/lib.
install -m 0644 packaging/*.service "$ROOT/usr/lib/systemd/system/"
install -m 0644 packaging/pam-dockpit "$ROOT/etc/pam.d/dockpit"
install -m 0644 packaging/default-dockpit "$ROOT/etc/default/dockpit"
install -m 0644 packaging/container-policy.json "$ROOT/etc/dockpit/container-policy.json"
install -m 0644 packaging/examples/container-policy.json "$DOC/examples/container-policy.json"
install -m 0755 packaging/deb/postinst packaging/deb/prerm packaging/deb/postrm "$ROOT/DEBIAN/"
install -m 0644 packaging/deb/copyright "$DOC/copyright"
install -m 0644 frontend/dist/frontend/3rdpartylicenses.txt "$DOC/"
for page in packaging/deb/dockpitd.8 packaging/deb/dockpit-helper.8; do
    gzip -n -9 < "$page" > "$MAN/${page##*/}.gz"
done
install -m 0644 packaging/deb/lintian-overrides "$ROOT/usr/share/lintian/overrides/dockpit"
changelog_date=$(LC_ALL=C date -Ru)
cat <<CHANGELOG | gzip -n -9 > "$DOC/changelog.gz"
dockpit ($VERSION) unstable; urgency=medium

  * Build Dockpit from the upstream source. See the Git history for changes.
  * Container policy key "allowUiSecretRoots": administrators may release
    secret folders for stack imports in Dockpit. The shipped policy sets it to
    true, so upgrading from a version without this key with an unmodified
    /etc/dockpit/container-policy.json switches this feature on. A modified
    policy without the key keeps it off.
  * To switch it off, set "allowUiSecretRoots": false in that file and run
    "systemctl restart dockpit-helper".
  * Before downgrading, remove the key: versions that do not know it reject
    the whole policy, which disables container editing, stacks and image pulls.
  * When releasing secret folders, missing folders can now be created and
    permissions corrected, in a transient unit (dockpit-folder.service) running
    as the administrator.
    This is active but untested on Debian 12 (systemd 252); tests ran on
    Debian 13 only.
  * Recommend the system message bus, which creating and correcting secret
    folders needs. Without it these two actions are unavailable.
  * IMPORTANT: the image update check is now always on. After installing or
    upgrading, image names and tags are sent to their registries without any
    further action, also the names of locally built images in the containerd
    image store (the default of new Docker Engine 29 installations). Checks use
    up the pull limits of the registries. With a stored login the names can be
    attributed to that account. The interval (default 24 hours) is set on the
    new settings page.
  * The only way to switch the check off is "registries": [] in
    /etc/dockpit/container-policy.json, then "systemctl restart
    dockpit-helper". This also switches off loading images, but does not
    restrict Docker Compose.
  * The consent per image of the earlier update check is gone;
    update-origins.json is no longer read. In the containerd store an update of
    an image without proof of origin has to be confirmed.
  * Update with one click: single containers (automatic rollback), services and
    whole Compose stacks (no automatic rollback), and "update all". A warning
    lists files written inside a container, which are lost on replacement.
  * Registry logins for private images, stored unencrypted and readable by root
    only in /var/lib/dockpit-helper/registry-auth.json; backups contain the
    tokens. Logins of "docker login" are not read. "docker compose up" does not
    pause a refused login: an expired token is sent again on every deployment.
  * Before downgrading, remove "updateCheck" if you added it and the target
    version has no update check: it rejects the whole policy.
  * The registry logins and the update functions are not yet fully verified on
    test machines.
  * Compose stacks: the root helper can register, check, deploy, stop, start
    and remove projects with Docker Compose, in transient units. This needs
    Docker Compose 2.30.2 or later at
    /usr/libexec/docker/cli-plugins/docker-compose, as shipped by the package
    docker-compose-plugin of the Docker repository (download.docker.com), and
    the system message bus.
  * Compose is no longer a dependency but a recommendation. Without a usable
    Compose, Dockpit installs and runs; only Compose stacks are switched off
    and the web interface names the reason.
  * Remove Debian's docker-compose (2.26.1) before installing or upgrading if
    the Docker repository is configured: both packages ship the same file and
    apt stops with an error.
  * Drafts of the previous stack function stay in
    /var/lib/dockpit-helper/stacks and are not taken over; copy the YAML by
    hand.
  * Active but untested on Debian 12 (systemd 252); tests ran on Debian 13
    only.
  * The root helper no longer writes core dumps (LimitCORE=0), so that
    passwords in its memory do not end up on disk.
  * The systemd units are installed in /usr/lib/systemd/system instead of
    /lib/systemd/system, the same place on merged-/usr systems.

 -- $MAINTAINER  $changelog_date
CHANGELOG
printf '%s\n' /etc/pam.d/dockpit /etc/default/dockpit /etc/dockpit/container-policy.json > "$ROOT/DEBIAN/conffiles"
# Debian Policy counts each installed file in rounded KiB, regardless of the build filesystem.
SIZE=$(find "$ROOT" -path "$ROOT/DEBIAN" -prune -o -printf '%y %s\n' |
    awk '$1 == "f" || $1 == "l" { size += int(($2 + 1023) / 1024); next } { size++ } END { print size }')
cat > "$ROOT/DEBIAN/control" <<CTL
Package: dockpit
Version: $VERSION
Architecture: $ARCH
Maintainer: $MAINTAINER
Installed-Size: $SIZE
Section: admin
Priority: optional
Depends: libc6 (>= 2.34), libpam0g, docker.io | docker-ce, passwd, adduser
Recommends: docker-compose-plugin (>= 2.30.2), default-dbus-system-bus | dbus-system-bus, smartmontools
Homepage: https://github.com/Saez24/dockpit
Description: Web-Oberfläche für Docker und Systemauslastung
 Ergänzung zu Cockpit für Debian-Server: verwaltet Docker-Container und
 Compose-Stacks samt ihrer Netzwerkanbindung und zeigt Systemauslastung
 und SMART-Zustand der Laufwerke an. Die Anmeldung erfolgt über PAM.
 .
 Platten, Benutzer, SMB-Freigaben, Updates und System bleiben bei Cockpit.
CTL
mkdir -p dist && dpkg-deb --root-owner-group -Zxz -b "$ROOT" "dist/dockpit_${VERSION}_${ARCH}.deb"
