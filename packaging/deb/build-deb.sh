#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
DEFAULT_VERSION="$(tr -d '[:space:]' < "${REPO_ROOT}/VERSION" 2>/dev/null || echo 0.1.0)"
VERSION="${1:-${DEFAULT_VERSION}}"
ARCH="${2:-amd64}"
STAGE_DIR="$(mktemp -d)"
OUT_DIR="${REPO_ROOT}/dist"
PKG_NAME="postcage_${VERSION}_${ARCH}.deb"

cleanup() {
    rm -rf "${STAGE_DIR}"
}
trap cleanup EXIT

mkdir -p "${OUT_DIR}"
mkdir -p "${STAGE_DIR}/DEBIAN"
mkdir -p "${STAGE_DIR}/usr/bin"
mkdir -p "${STAGE_DIR}/usr/share/postcage"
mkdir -p "${STAGE_DIR}/etc/postcage"
mkdir -p "${STAGE_DIR}/lib/systemd/system"

echo "Building Go binary (${ARCH})..."
(
    cd "${REPO_ROOT}"
    CGO_ENABLED=0 GOOS=linux GOARCH="${ARCH}" go build -trimpath -ldflags="-s -w" -o "${STAGE_DIR}/usr/bin/postcage" ./cmd/server/
)
chmod 0755 "${STAGE_DIR}/usr/bin/postcage"

cp -r "${REPO_ROOT}/web" "${STAGE_DIR}/usr/share/postcage/web"
install -m 0644 "${SCRIPT_DIR}/postcage.env" "${STAGE_DIR}/etc/postcage/postcage.env"
install -m 0644 "${SCRIPT_DIR}/postcage.service" "${STAGE_DIR}/lib/systemd/system/postcage.service"

install -m 0755 "${SCRIPT_DIR}/postinst" "${STAGE_DIR}/DEBIAN/postinst"
install -m 0755 "${SCRIPT_DIR}/prerm" "${STAGE_DIR}/DEBIAN/prerm"
install -m 0755 "${SCRIPT_DIR}/postrm" "${STAGE_DIR}/DEBIAN/postrm"

cat > "${STAGE_DIR}/DEBIAN/conffiles" <<'EOF'
/etc/postcage/postcage.env
EOF

cat > "${STAGE_DIR}/DEBIAN/control" <<EOF
Package: postcage
Version: ${VERSION}
Section: net
Priority: optional
Architecture: ${ARCH}
Maintainer: Postcage Maintainers <noreply@localhost>
Depends: systemd, adduser
Description: Self-hosted SMTP, IMAP, and Web UI email testing sandbox
 Local email testing sandbox with SMTP sink, IMAP4rev1+IDLE server,
 modern Web UI, REST API, WebSocket logs, and webhooks. Supports
 embedded SQLite out of the box or external PostgreSQL.
EOF

dpkg-deb --build --root-owner-group "${STAGE_DIR}" "${OUT_DIR}/${PKG_NAME}"
echo "Built ${OUT_DIR}/${PKG_NAME}"
