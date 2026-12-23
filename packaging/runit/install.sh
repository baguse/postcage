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
    groupadd -r email-sandbox
fi
if ! getent passwd email-sandbox >/dev/null 2>&1; then
    useradd -r -g email-sandbox -d /var/lib/email-sandbox -s /sbin/nologin email-sandbox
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

mkdir -p /etc/sv/email-sandbox/log
install -m 0755 "${SCRIPT_DIR}/run" /etc/sv/email-sandbox/run
install -m 0755 "${SCRIPT_DIR}/log/run" /etc/sv/email-sandbox/log/run

ln -sf /etc/sv/email-sandbox /var/service/email-sandbox

echo "Installed and enabled via runit. Check status with:"
echo "  sv status email-sandbox"
