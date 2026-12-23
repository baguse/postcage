#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-0.1.0}"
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
    CGO_ENABLED=0 GOOS=linux GOARCH="${GO_ARCH}" go build -trimpath -ldflags="-s -w" -o "${TOP_DIR}/SOURCES/email-sandbox" ./cmd/server/
)

cp -r "${REPO_ROOT}/web" "${TOP_DIR}/SOURCES/web"
cp "${REPO_ROOT}/packaging/deb/email-sandbox.env" "${TOP_DIR}/SOURCES/email-sandbox.env"
cp "${REPO_ROOT}/packaging/deb/email-sandbox.service" "${TOP_DIR}/SOURCES/email-sandbox.service"

rpmbuild -bb \
    --target "${RPM_ARCH}" \
    --define "_topdir ${TOP_DIR}" \
    --define "_version ${VERSION}" \
    --define "_unitdir /usr/lib/systemd/system" \
    --define "_sharedstatedir /var/lib" \
    "${SCRIPT_DIR}/email-sandbox.spec"

RPM_FILE="$(find "${TOP_DIR}/RPMS" -name '*.rpm' | head -n 1)"
cp "${RPM_FILE}" "${OUT_DIR}/"
echo "Built ${OUT_DIR}/$(basename "${RPM_FILE}")"
