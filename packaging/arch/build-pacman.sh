#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
DEFAULT_VERSION="$(tr -d '[:space:]' < "${REPO_ROOT}/VERSION" 2>/dev/null || echo 0.1.0)"
VERSION="${1:-${DEFAULT_VERSION}}"
INPUT_ARCH="${2:-amd64}"

case "${INPUT_ARCH}" in
    amd64|x86_64)
        GOARCH="amd64"
        PACMAN_ARCH="x86_64"
        ;;
    arm64|aarch64)
        GOARCH="arm64"
        PACMAN_ARCH="aarch64"
        ;;
    *)
        echo "Unsupported architecture: ${INPUT_ARCH}" >&2
        exit 1
        ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
STAGE_DIR="$(mktemp -d)"
OUT_DIR="${REPO_ROOT}/dist"
PKG_NAME="postcage-${VERSION}-1-${PACMAN_ARCH}.pkg.tar.zst"

cleanup() {
    rm -rf "${STAGE_DIR}"
}
trap cleanup EXIT

mkdir -p "${OUT_DIR}"
mkdir -p "${STAGE_DIR}/usr/bin"
mkdir -p "${STAGE_DIR}/usr/share/postcage"
mkdir -p "${STAGE_DIR}/etc/postcage"
mkdir -p "${STAGE_DIR}/usr/lib/systemd/system"

echo "Building Go binary (${GOARCH} -> ${PACMAN_ARCH})..."
(
    cd "${REPO_ROOT}"
    CGO_ENABLED=0 GOOS=linux GOARCH="${GOARCH}" go build -trimpath -ldflags="-s -w" -o "${STAGE_DIR}/usr/bin/postcage" ./cmd/server/
)
chmod 0755 "${STAGE_DIR}/usr/bin/postcage"

cp -r "${REPO_ROOT}/web" "${STAGE_DIR}/usr/share/postcage/web"
install -m 0644 "${REPO_ROOT}/packaging/deb/postcage.env" "${STAGE_DIR}/etc/postcage/postcage.env"
install -m 0644 "${REPO_ROOT}/packaging/deb/postcage.service" "${STAGE_DIR}/usr/lib/systemd/system/postcage.service"

PKG_SIZE="$(du -sb "${STAGE_DIR}/usr" "${STAGE_DIR}/etc" | awk '{sum += $1} END {print sum}')"
BUILD_DATE="$(date +%s)"

cat > "${STAGE_DIR}/.PKGINFO" <<EOF
pkgname = postcage
pkgbase = postcage
pkgver = ${VERSION}-1
pkgdesc = Self-hosted SMTP, IMAP, and Web UI email testing sandbox
url = https://github.com/baguse/email-sandbox
builddate = ${BUILD_DATE}
packager = Postcage Maintainers <noreply@localhost>
size = ${PKG_SIZE}
arch = ${PACMAN_ARCH}
license = MIT
backup = etc/postcage/postcage.env
EOF

tar --owner=0 --group=0 --zstd -cf "${OUT_DIR}/${PKG_NAME}" -C "${STAGE_DIR}" .PKGINFO usr etc
echo "Built ${OUT_DIR}/${PKG_NAME}"
