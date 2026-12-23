#!/usr/bin/env sh
set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

echo "Building postcage..."
(
    cd "${REPO_ROOT}"
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /usr/bin/postcage ./cmd/server/
)
chmod 0755 /usr/bin/postcage

if ! getent group postcage >/dev/null 2>&1; then
    groupadd -r postcage
fi
if ! getent passwd postcage >/dev/null 2>&1; then
    useradd -r -g postcage -d /var/lib/postcage -s /sbin/nologin postcage
fi

mkdir -p /usr/share/postcage /etc/postcage /var/lib/postcage /var/log/postcage
rm -rf /usr/share/postcage/web
cp -r "${REPO_ROOT}/web" /usr/share/postcage/web

if [ ! -f /etc/postcage/postcage.env ]; then
    cp "${REPO_ROOT}/packaging/deb/postcage.env" /etc/postcage/postcage.env
    chmod 0644 /etc/postcage/postcage.env
fi

chown -R postcage:postcage /var/lib/postcage /var/log/postcage
chmod 0750 /var/lib/postcage /var/log/postcage

mkdir -p /etc/sv/postcage/log
install -m 0755 "${SCRIPT_DIR}/run" /etc/sv/postcage/run
install -m 0755 "${SCRIPT_DIR}/log/run" /etc/sv/postcage/log/run

ln -sf /etc/sv/postcage /var/service/postcage

echo "Installed and enabled via runit. Check status with:"
echo "  sv status postcage"
