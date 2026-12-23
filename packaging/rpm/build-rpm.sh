#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
DEFAULT_VERSION="$(tr -d '[:space:]' < "${REPO_ROOT}/VERSION" 2>/dev/null || echo 0.1.0)"
VERSION="${1:-${DEFAULT_VERSION}}"
GO_ARCH="${2:-amd64}"

case "${GO_ARCH}" in
    amd64|x86_64)
        GO_ARCH="amd64"
        RPM_ARCH="x86_64"
        ;;
    arm64|aarch64)
        GO_ARCH="arm64"
        RPM_ARCH="aarch64"
        ;;
    *)
        echo "Unsupported arch: ${GO_ARCH} (use amd64 or arm64)" >&2
        exit 1
        ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
TOP_DIR="$(mktemp -d)"
OUT_DIR="${REPO_ROOT}/dist"

cleanup() {
    rm -rf "${TOP_DIR}"
}
trap cleanup EXIT

mkdir -p "${OUT_DIR}"
mkdir -p "${TOP_DIR}"/{BUILD,RPMS,SOURCES,SPECS,SRPMS}

echo "Building Go binary (${GO_ARCH})..."
(
    cd "${REPO_ROOT}"
    CGO_ENABLED=0 GOOS=linux GOARCH="${GO_ARCH}" go build -trimpath -ldflags="-s -w" -o "${TOP_DIR}/SOURCES/postcage" ./cmd/server/
)

cp -r "${REPO_ROOT}/web" "${TOP_DIR}/SOURCES/web"
cp "${REPO_ROOT}/packaging/deb/postcage.env" "${TOP_DIR}/SOURCES/postcage.env"
cp "${REPO_ROOT}/packaging/deb/postcage.service" "${TOP_DIR}/SOURCES/postcage.service"

rpmbuild -bb \
    --target "${RPM_ARCH}" \
    --define "_topdir ${TOP_DIR}" \
    --define "_version ${VERSION}" \
    --define "_unitdir /usr/lib/systemd/system" \
    --define "_sharedstatedir /var/lib" \
    "${SCRIPT_DIR}/postcage.spec"

RPM_FILE="$(find "${TOP_DIR}/RPMS" -name '*.rpm' | head -n 1)"
cp "${RPM_FILE}" "${OUT_DIR}/"
echo "Built ${OUT_DIR}/$(basename "${RPM_FILE}")"
