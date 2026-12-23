#!/usr/bin/env sh
set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

echo "Building email-sandbox..."
(
    cd "${REPO_ROOT}"
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /usr/bin/email-sandbox ./cmd/server/
)
chmod 0755 /usr/bin/email-sandbox

if ! getent group email-sandbox >/dev/null 2>&1; then
    addgroup -S email-sandbox
fi
if ! getent passwd email-sandbox >/dev/null 2>&1; then
    adduser -S -D -H -s /sbin/nologin -G email-sandbox email-sandbox
fi

mkdir -p /usr/share/email-sandbox /etc/email-sandbox /var/lib/email-sandbox /var/log/email-sandbox
rm -rf /usr/share/email-sandbox/web
cp -r "${REPO_ROOT}/web" /usr/share/email-sandbox/web

if [ ! -f /etc/email-sandbox/email-sandbox.env ]; then
    cp "${REPO_ROOT}/packaging/deb/email-sandbox.env" /etc/email-sandbox/email-sandbox.env
    chmod 0644 /etc/email-sandbox/email-sandbox.env
fi

chown -R email-sandbox:email-sandbox /var/lib/email-sandbox /var/log/email-sandbox
chmod 0750 /var/lib/email-sandbox /var/log/email-sandbox

install -m 0755 "${SCRIPT_DIR}/email-sandbox.initd" /etc/init.d/email-sandbox

echo "Installed. Enable and start with:"
echo "  rc-update add email-sandbox default"
echo "  rc-service email-sandbox start"
