%global debug_package %{nil}

Name:           email-sandbox
Version:        %{_version}
Release:        1%{?dist}
Summary:        Self-hosted SMTP, IMAP, and Web UI email testing sandbox
License:        MIT
URL:            https://github.com/email-sandbox
Requires:       systemd
Requires(pre):  shadow-utils

%description
Local email testing sandbox with SMTP sink, IMAP4rev1+IDLE server,
modern Web UI, REST API, WebSocket logs, and webhooks. Supports
embedded SQLite out of the box or external PostgreSQL.

%install
mkdir -p %{buildroot}%{_bindir}
mkdir -p %{buildroot}%{_datadir}/email-sandbox
mkdir -p %{buildroot}%{_sysconfdir}/email-sandbox
mkdir -p %{buildroot}%{_unitdir}
mkdir -p %{buildroot}%{_sharedstatedir}/email-sandbox

install -m 0755 %{_sourcedir}/email-sandbox %{buildroot}%{_bindir}/email-sandbox
cp -r %{_sourcedir}/web %{buildroot}%{_datadir}/email-sandbox/web
install -m 0644 %{_sourcedir}/email-sandbox.env %{buildroot}%{_sysconfdir}/email-sandbox/email-sandbox.env
install -m 0644 %{_sourcedir}/email-sandbox.service %{buildroot}%{_unitdir}/email-sandbox.service

%pre
getent group email-sandbox >/dev/null || groupadd -r email-sandbox
getent passwd email-sandbox >/dev/null || \
    useradd -r -g email-sandbox -d %{_sharedstatedir}/email-sandbox -s /sbin/nologin \
    -c "Email Sandbox service user" email-sandbox
exit 0

%post
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload >/dev/null 2>&1 || true
    if [ "$1" -eq 1 ]; then
        systemctl enable --now email-sandbox.service >/dev/null 2>&1 || true
    elif [ "$1" -ge 2 ]; then
        systemctl try-restart email-sandbox.service >/dev/null 2>&1 || true
    fi
fi

%preun
if [ "$1" -eq 0 ] && [ -d /run/systemd/system ]; then
    systemctl stop email-sandbox.service >/dev/null 2>&1 || true
    systemctl disable email-sandbox.service >/dev/null 2>&1 || true
fi

%postun
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload >/dev/null 2>&1 || true
fi

%files
%{_bindir}/email-sandbox
%{_datadir}/email-sandbox/web
%config(noreplace) %{_sysconfdir}/email-sandbox/email-sandbox.env
%{_unitdir}/email-sandbox.service
%dir %attr(0750,email-sandbox,email-sandbox) %{_sharedstatedir}/email-sandbox
