%global debug_package %{nil}

Name:           postcage
Version:        %{_version}
Release:        1%{?dist}
Summary:        Self-hosted SMTP, IMAP, and Web UI email testing sandbox
License:        MIT
URL:            https://github.com/postcage
Requires:       systemd
Requires(pre):  shadow-utils

%description
Local email testing sandbox with SMTP sink, IMAP4rev1+IDLE server,
modern Web UI, REST API, WebSocket logs, and webhooks. Supports
embedded SQLite out of the box or external PostgreSQL.

%install
mkdir -p %{buildroot}%{_bindir}
mkdir -p %{buildroot}%{_datadir}/postcage
mkdir -p %{buildroot}%{_sysconfdir}/postcage
mkdir -p %{buildroot}%{_unitdir}
mkdir -p %{buildroot}%{_sharedstatedir}/postcage

install -m 0755 %{_sourcedir}/postcage %{buildroot}%{_bindir}/postcage
cp -r %{_sourcedir}/web %{buildroot}%{_datadir}/postcage/web
install -m 0644 %{_sourcedir}/postcage.env %{buildroot}%{_sysconfdir}/postcage/postcage.env
install -m 0644 %{_sourcedir}/postcage.service %{buildroot}%{_unitdir}/postcage.service

%pre
getent group postcage >/dev/null || groupadd -r postcage
getent passwd postcage >/dev/null || \
    useradd -r -g postcage -d %{_sharedstatedir}/postcage -s /sbin/nologin \
    -c "Postcage service user" postcage
exit 0

%post
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload >/dev/null 2>&1 || true
    if [ "$1" -eq 1 ]; then
        systemctl enable --now postcage.service >/dev/null 2>&1 || true
    elif [ "$1" -ge 2 ]; then
        systemctl try-restart postcage.service >/dev/null 2>&1 || true
    fi
fi

%preun
if [ "$1" -eq 0 ] && [ -d /run/systemd/system ]; then
    systemctl stop postcage.service >/dev/null 2>&1 || true
    systemctl disable postcage.service >/dev/null 2>&1 || true
fi

%postun
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload >/dev/null 2>&1 || true
fi

%files
%{_bindir}/postcage
%{_datadir}/postcage/web
%config(noreplace) %{_sysconfdir}/postcage/postcage.env
%{_unitdir}/postcage.service
%dir %attr(0750,postcage,postcage) %{_sharedstatedir}/postcage
