#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-0.1.0}"
ARCH="${2:-amd64}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
STAGE_DIR="$(mktemp -d)"
OUT_DIR="${REPO_ROOT}/dist"
PKG_NAME="email-sandbox_${VERSION}_${ARCH}.deb"

cleanup() {
    rm -rf "${STAGE_DIR}"
}
trap cleanup EXIT

mkdir -p "${OUT_DIR}"
mkdir -p "${STAGE_DIR}/DEBIAN"
mkdir -p "${STAGE_DIR}/usr/bin"
mkdir -p "${STAGE_DIR}/usr/share/email-sandbox"
mkdir -p "${STAGE_DIR}/etc/email-sandbox"
mkdir -p "${STAGE_DIR}/lib/systemd/system"

echo "Building Go binary (${ARCH})..."
(
    cd "${REPO_ROOT}"
    CGO_ENABLED=0 GOOS=linux GOARCH="${ARCH}" go build -trimpath -ldflags="-s -w" -o "${STAGE_DIR}/usr/bin/email-sandbox" ./cmd/server/
)
chmod 0755 "${STAGE_DIR}/usr/bin/email-sandbox"

cp -r "${REPO_ROOT}/web" "${STAGE_DIR}/usr/share/email-sandbox/web"
install -m 0644 "${SCRIPT_DIR}/email-sandbox.env" "${STAGE_DIR}/etc/email-sandbox/email-sandbox.env"
install -m 0644 "${SCRIPT_DIR}/email-sandbox.service" "${STAGE_DIR}/lib/systemd/system/email-sandbox.service"

install -m 0755 "${SCRIPT_DIR}/postinst" "${STAGE_DIR}/DEBIAN/postinst"
install -m 0755 "${SCRIPT_DIR}/prerm" "${STAGE_DIR}/DEBIAN/prerm"
install -m 0755 "${SCRIPT_DIR}/postrm" "${STAGE_DIR}/DEBIAN/postrm"

cat > "${STAGE_DIR}/DEBIAN/conffiles" <<'EOF'
/etc/email-sandbox/email-sandbox.env
EOF

cat > "${STAGE_DIR}/DEBIAN/control" <<EOF
Package: email-sandbox
Version: ${VERSION}
Section: net
Priority: optional
Architecture: ${ARCH}
Maintainer: Email Sandbox Maintainers <noreply@localhost>
Depends: systemd, adduser
Description: Self-hosted SMTP, IMAP, and Web UI email testing sandbox
 Local email testing sandbox with SMTP sink, IMAP4rev1+IDLE server,
 modern Web UI, REST API, WebSocket logs, and webhooks. Supports
 embedded SQLite out of the box or external PostgreSQL.
EOF

dpkg-deb --build --root-owner-group "${STAGE_DIR}" "${OUT_DIR}/${PKG_NAME}"
echo "Built ${OUT_DIR}/${PKG_NAME}"
