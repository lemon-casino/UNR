#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 2 ]]; then
  echo "Usage: $0 <version-tag> <out-dir>" >&2
  exit 1
fi

VERSION_TAG="$1"
OUT_DIR="$2"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${REPO_ROOT}"

mkdir -p "${OUT_DIR}"
OUT_DIR="$(cd "${OUT_DIR}" && pwd)"

STAGE_ROOT="$(mktemp -d)"
trap 'rm -rf "${STAGE_ROOT}"' EXIT

VER_PKG="github.com/lemon-casino/UNR/internal/version"
BIN_PATH="${STAGE_ROOT}/lemon-unr"

echo "==> Building Linux x86_64 Lemon-UNR (${VERSION_TAG}) with WebKit2GTK 4.1..."
CGO_ENABLED=1 GOOS=linux GOARCH=amd64 go build \
  -trimpath \
  -tags "desktop,production,webkit2_41" \
  -ldflags "-s -w -X ${VER_PKG}.Version=${VERSION_TAG}" \
  -o "${BIN_PATH}" .
chmod 0755 "${BIN_PATH}"

VER_OUT="$("${BIN_PATH}" version)"
echo "==> Smoke check binary: ${VER_OUT}"
if [[ "${VER_OUT}" != "lemon-unr "* ]]; then
  echo "ERROR: unexpected version output: ${VER_OUT}" >&2
  exit 1
fi

# 1. Portable .tar.gz archive
TAR_STEM="lemon-unr-${VERSION_TAG}-linux-amd64"
TAR_DIR="${STAGE_ROOT}/${TAR_STEM}"
mkdir -p "${TAR_DIR}"
install -m 0755 "${BIN_PATH}" "${TAR_DIR}/lemon-unr"
install -m 0644 packaging/linux/lemon-unr.desktop "${TAR_DIR}/lemon-unr.desktop"
install -m 0644 assets/logo.png "${TAR_DIR}/lemon-unr.png"
install -m 0644 LICENSE "${TAR_DIR}/LICENSE"
install -m 0644 NOTICE.md "${TAR_DIR}/NOTICE.md"
tar -C "${STAGE_ROOT}" -czf "${OUT_DIR}/${TAR_STEM}.tar.gz" "${TAR_STEM}"
echo "==> Built ${OUT_DIR}/${TAR_STEM}.tar.gz"

# 2. Debian/Ubuntu .deb package
RAW_VER="${VERSION_TAG#v}"
DEB_VER="${RAW_VER//-/\~}"
DEB_NAME="lemon-unr_${DEB_VER}_amd64.deb"
DEB_ROOT="${STAGE_ROOT}/debroot"
mkdir -p \
  "${DEB_ROOT}/DEBIAN" \
  "${DEB_ROOT}/usr/bin" \
  "${DEB_ROOT}/usr/share/applications" \
  "${DEB_ROOT}/usr/share/icons/hicolor/256x256/apps" \
  "${DEB_ROOT}/usr/share/doc/lemon-unr"

install -m 0755 "${BIN_PATH}" "${DEB_ROOT}/usr/bin/lemon-unr"
install -m 0644 packaging/linux/lemon-unr.desktop "${DEB_ROOT}/usr/share/applications/lemon-unr.desktop"
install -m 0644 assets/logo.png "${DEB_ROOT}/usr/share/icons/hicolor/256x256/apps/lemon-unr.png"
install -m 0644 LICENSE "${DEB_ROOT}/usr/share/doc/lemon-unr/LICENSE"
install -m 0644 NOTICE.md "${DEB_ROOT}/usr/share/doc/lemon-unr/NOTICE.md"

INSTALLED_KB="$(du -sk "${DEB_ROOT}/usr" | awk '{print $1}')"
cat > "${DEB_ROOT}/DEBIAN/control" <<EOF
Package: lemon-unr
Version: ${DEB_VER}
Section: utils
Priority: optional
Architecture: amd64
Installed-Size: ${INSTALLED_KB}
Depends: libc6 (>= 2.35), libgtk-3-0 | libgtk-3-0t64, libwebkit2gtk-4.1-0
Recommends: wl-clipboard | xclip, xdotool, wmctrl
Maintainer: Lemon-UNR Maintainers <https://github.com/lemon-casino/UNR>
Homepage: https://github.com/lemon-casino/UNR
Description: Zero-compile macOS, Linux, and Android VM desktop workstation
 Lemon-UNR is a desktop launcher and CLI workstation for hardware-accelerated
 macOS (reims-vgpu over Vulkan + KVM), Linux, and Android virtual machines.
EOF
chmod 0755 "${DEB_ROOT}/DEBIAN"
chmod 0644 "${DEB_ROOT}/DEBIAN/control"
dpkg-deb --root-owner-group --build "${DEB_ROOT}" "${OUT_DIR}/${DEB_NAME}"
echo "==> Built ${OUT_DIR}/${DEB_NAME}"

# 3. Portable self-updating Type-2 .AppImage (no FUSE required at build time)
APPDIR="${STAGE_ROOT}/AppDir"
mkdir -p \
  "${APPDIR}/usr/bin" \
  "${APPDIR}/usr/share/applications" \
  "${APPDIR}/usr/share/icons/hicolor/256x256/apps" \
  "${APPDIR}/usr/share/doc/lemon-unr"

install -m 0755 packaging/linux/AppRun "${APPDIR}/AppRun"
install -m 0755 "${BIN_PATH}" "${APPDIR}/usr/bin/lemon-unr"
install -m 0644 packaging/linux/lemon-unr.desktop "${APPDIR}/lemon-unr.desktop"
install -m 0644 packaging/linux/lemon-unr.desktop "${APPDIR}/usr/share/applications/lemon-unr.desktop"
install -m 0644 assets/logo.png "${APPDIR}/lemon-unr.png"
ln -sf lemon-unr.png "${APPDIR}/.DirIcon"
install -m 0644 assets/logo.png "${APPDIR}/usr/share/icons/hicolor/256x256/apps/lemon-unr.png"
install -m 0644 LICENSE "${APPDIR}/usr/share/doc/lemon-unr/LICENSE"
install -m 0644 NOTICE.md "${APPDIR}/usr/share/doc/lemon-unr/NOTICE.md"

RUNTIME_BIN="${STAGE_ROOT}/runtime-x86_64"
curl --retry 4 --retry-delay 2 -fsSL \
  "https://github.com/AppImage/type2-runtime/releases/download/continuous/runtime-x86_64" \
  -o "${RUNTIME_BIN}"
chmod 0755 "${RUNTIME_BIN}"

SQFS="${STAGE_ROOT}/appdir.squashfs"
mksquashfs "${APPDIR}" "${SQFS}" -root-owned -noappend -comp gzip >/dev/null

APPIMAGE_OUT="${OUT_DIR}/lemon-unr-${VERSION_TAG}-linux-amd64.AppImage"
cat "${RUNTIME_BIN}" "${SQFS}" > "${APPIMAGE_OUT}"
chmod 0755 "${APPIMAGE_OUT}"

APPIMAGE_VER="$("${APPIMAGE_OUT}" --appimage-extract-and-run version)"
echo "==> Smoke check AppImage: ${APPIMAGE_VER}"
if [[ "${APPIMAGE_VER}" != "${VER_OUT}" ]]; then
  echo "ERROR: AppImage version mismatch: ${APPIMAGE_VER} != ${VER_OUT}" >&2
  exit 1
fi
echo "==> Built ${APPIMAGE_OUT}"
