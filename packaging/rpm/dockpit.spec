# Experimentelles Fedora-Paket zum Testen, kein Release. Gebaut wird mit
# packaging/build-rpm.sh aus fertigen Binärdateien (auch auf Nicht-Fedora),
# deshalb ohne systemd-/SELinux-Makros und ohne Nachbearbeitung der Binärdateien.
%global debug_package %{nil}
%global __os_install_post %{nil}
%global _build_id_links none
%global units dockpit-helper.service dockpitd.service

Name:           dockpit
Version:        %{pkgversion}
Release:        0.2.experimental.fc45
Summary:        Web-Oberfläche für Docker und Systemauslastung
License:        Apache-2.0 AND MIT
URL:            https://github.com/Saez24/dockpit
ExclusiveArch:  x86_64

# Die Bibliotheksabhängigkeiten (glibc, libpam) ergänzt rpmbuild selbst.
Requires:       pam
Requires:       shadow-utils
Requires:       /usr/bin/passwd
Requires:       systemd
# semodule für dockpit-socket.cil
Requires(post): policycoreutils
Requires(postun): policycoreutils
# Docker nicht erzwingen: moby-engine (Fedora) oder docker-ce (Docker-Repository).
Recommends:     (moby-engine or docker-ce)
Recommends:     (docker-compose or docker-compose-plugin)
Recommends:     smartmontools

%description
Ergänzung zu Cockpit: verwaltet Docker-Container und Compose-Stacks samt
ihrer Netzwerkanbindung und zeigt Systemauslastung und SMART-Zustand an.
Experimentelles Testpaket für Fedora; Referenzplattform ist Debian.

%install
cp -a %{stage}/. %{buildroot}/

%files
%attr(0755,root,root) /usr/bin/dockpitd
%attr(0755,root,root) /usr/bin/dockpit-helper
%attr(0644,root,root) /usr/lib/systemd/system/dockpit-helper.service
%attr(0644,root,root) /usr/lib/systemd/system/dockpitd.service
%attr(0644,root,root) /usr/lib/sysusers.d/dockpit.conf
%config(noreplace) %attr(0644,root,root) /etc/pam.d/dockpit
%config(noreplace) %attr(0644,root,root) /etc/default/dockpit
%dir %attr(0755,root,root) /etc/dockpit
%config(noreplace) %attr(0644,root,root) /etc/dockpit/container-policy.json
/usr/share/dockpit
%%attr(0644,root,root) /usr/share/selinux/packages/dockpit-socket.cil
/usr/share/doc/dockpit
%attr(0644,root,root) /usr/share/man/man8/dockpitd.8.gz
%attr(0644,root,root) /usr/share/man/man8/dockpit-helper.8.gz
%dir %attr(0750,dockpit,dockpit) /var/lib/dockpit
%dir %attr(0750,dockpit,dockpit) /var/log/dockpit

%post
# Ein "purge" gibt es bei RPM nicht; wer das Konto von Hand gesperrt hat,
# bekommt den Ablauf hier aufgehoben. Nur das eigene Konto (Home) anfassen.
case $(getent passwd dockpit) in
*:/var/lib/dockpit:*)
    usermod --expiredate '' dockpit ||
        echo "Hinweis: Ablaufdatum des Benutzers dockpit nicht aufgehoben." >&2
    ;;
*)
    echo "Hinweis: Benutzer dockpit hat ein anderes Home als /var/lib/dockpit." >&2
    echo "  Der Webdienst läuft trotzdem darunter. Herkunft prüfen: getent passwd dockpit; ps -u dockpit" >&2
    ;;
esac
extra=$(id -nG dockpit 2>/dev/null | tr ' ' '\n' | grep -vx dockpit | tr '\n' ' ') || extra=""
extra=${extra%% }
if [ -n "$extra" ]; then
    echo "Hinweis: Benutzer dockpit ist Mitglied zusätzlicher Gruppen: $extra" >&2
    echo "  Dockpit benötigt keine davon. Entfernen mit: gpasswd -d dockpit GRUPPE" >&2
fi
# Erlaubt systemd, den Docker-Socket für dockpitd zu verdecken (siehe die Datei).
# SELinux bleibt eingeschaltet. -X 200: Priorität für Pakete.
if [ -x /usr/sbin/semodule ] && [ -d /etc/selinux/targeted ]; then
    /usr/sbin/semodule -X 200 -i /usr/share/selinux/packages/dockpit-socket.cil ||
        echo "Hinweis: SELinux-Modul dockpit-socket nicht geladen - dockpitd startet dann nicht (226/NAMESPACE)." >&2
fi
# Fedora-Konvention: kein automatisches Aktivieren, nur die Presets anwenden.
if [ "$1" -eq 1 ]; then
    systemctl --no-reload preset %{units} >/dev/null 2>&1 || :
    cat <<'MSG'

  Dockpit ist installiert (experimentelles Fedora-Paket), aber noch nicht gestartet:
    sudo systemctl enable --now dockpit-helper dockpitd
    https://<server-ip>:8443   (selbstsigniertes Zertifikat)
  Anmelden können Mitglieder der Gruppe wheel (und dockpit-admin); root nicht.
  Gibt es noch keinen solchen Benutzer: sudo dockpit-helper setup-info
  Die Firewall wird nicht verändert.

MSG
fi
if [ -d /run/systemd/system ]; then systemctl daemon-reload >/dev/null 2>&1 || :; fi
exit 0

%preun
if [ "$1" -eq 0 ] && [ -d /run/systemd/system ]; then
    systemctl --no-reload disable --now dockpitd.service dockpit-helper.service >/dev/null 2>&1 || :
fi
exit 0

%postun
if [ "$1" -eq 0 ] && [ -x /usr/sbin/semodule ] && [ -d /etc/selinux/targeted ]; then
    /usr/sbin/semodule -X 200 -r dockpit-socket >/dev/null 2>&1 || :
fi
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload >/dev/null 2>&1 || :
    if [ "$1" -ge 1 ]; then systemctl try-restart %{units} >/dev/null 2>&1 || :; fi
fi
# Benutzer und Gruppen bleiben: eine freie UID/GID könnte neu vergeben werden.
exit 0
