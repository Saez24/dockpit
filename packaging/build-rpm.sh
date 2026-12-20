#!/bin/sh
# Experimentell: baut dist/dockpit-<version>-*.x86_64.rpm aus bin/ und
# frontend/dist (vorher: make build). Braucht rpmbuild.
set -eu
cd "$(dirname "$0")/.."
if [ -z "${VERSION:-}" ]; then
    commit=$(git rev-parse --short HEAD)
    # Die Zahl der Commits steht vor dem Hash, damit dnf neuere Testpakete als
    # Update erkennt (Hashes allein haben keine Reihenfolge).
    count=$(git rev-list --count HEAD)
    suffix=
    if [ -n "$(GIT_OPTIONAL_LOCKS=0 git status --porcelain --untracked-files=no)" ]; then
        suffix=.dirty
    fi
    VERSION="0.0.1+git.$count.$commit$suffix"
fi
case "$VERSION" in
    [!0-9]*|*[!0-9A-Za-z.+~]*) echo "Ungültige Paketversion" >&2; exit 1 ;;
esac
TOP="$PWD/dist/rpm-build"
ROOT="$TOP/stage"
DOC="$ROOT/usr/share/doc/dockpit"
MAN="$ROOT/usr/share/man/man8"
rm -rf "$TOP"
mkdir -p "$ROOT/usr/bin" "$ROOT/usr/share/dockpit" "$ROOT/usr/lib/systemd/system" \
    "$ROOT/usr/lib/sysusers.d" "$ROOT/etc/pam.d" "$ROOT/etc/default" "$ROOT/etc/dockpit" \
    "$ROOT/var/lib/dockpit" "$ROOT/var/log/dockpit" "$ROOT/usr/share/selinux/packages" "$DOC/examples" "$MAN"
install -m 0755 bin/dockpitd bin/dockpit-helper "$ROOT/usr/bin/"
cp -r frontend/dist/frontend/browser "$ROOT/usr/share/dockpit/web"
install -m 0644 packaging/*.service "$ROOT/usr/lib/systemd/system/"
install -m 0644 packaging/rpm/dockpit.sysusers "$ROOT/usr/lib/sysusers.d/dockpit.conf"
install -m 0644 packaging/rpm/dockpit-socket.cil "$ROOT/usr/share/selinux/packages/"
install -m 0644 packaging/rpm/pam-dockpit "$ROOT/etc/pam.d/dockpit"
install -m 0644 packaging/default-dockpit "$ROOT/etc/default/dockpit"
install -m 0644 packaging/container-policy.json "$ROOT/etc/dockpit/container-policy.json"
install -m 0644 packaging/examples/container-policy.json "$DOC/examples/container-policy.json"
install -m 0644 packaging/deb/copyright "$DOC/copyright"
install -m 0644 LICENSE "$DOC/LICENSE"
install -m 0644 frontend/dist/frontend/3rdpartylicenses.txt "$DOC/"
for page in packaging/deb/dockpitd.8 packaging/deb/dockpit-helper.8; do
    gzip -n -9 < "$page" > "$MAN/${page##*/}.gz"
done
# Unabhängig von der umask des Build-Rechners.
chmod -R u=rwX,go=rX "$ROOT/usr/share"
rpmbuild -bb --target x86_64 --define "_topdir $TOP" --define "stage $ROOT" \
    --define "pkgversion $VERSION" packaging/rpm/dockpit.spec
cp "$TOP"/RPMS/x86_64/*.rpm dist/
