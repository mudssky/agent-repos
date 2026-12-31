#!/usr/bin/env bash
# Synced from modules/modules/release-scripts/installers; edit upstream and re-sync.
# install.sh 离线自测脚本（基于本地 file:// mock Release 目录，零网络依赖）
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
INSTALLER="${SCRIPT_DIR}/install.sh"

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "unsupported arch for test: $ARCH_RAW" >&2; exit 1 ;;
esac

RELEASE_DIR="${TMP_ROOT}/release"
INSTALL_DIR="${TMP_ROOT}/bin"
mkdir -p "$RELEASE_DIR" "$INSTALL_DIR"

# 构造假二进制并打包为 tar.gz
cat > "${TMP_ROOT}/demo" <<'EOF'
#!/usr/bin/env sh
echo "demo 1.2.3"
EOF
chmod +x "${TMP_ROOT}/demo"

ARCHIVE="demo-v1.2.3-${OS}-${ARCH}.tar.gz"
tar -czf "${RELEASE_DIR}/${ARCHIVE}" -C "$TMP_ROOT" demo
(cd "$RELEASE_DIR" && sha256sum "$ARCHIVE" > SHA256SUMS.txt)

# 1. 首次安装 + 别名软链
OUT1="$(
  BASE_URL_OVERRIDE="file://${RELEASE_DIR}" \
  bash "$INSTALLER" \
    --app demo \
    --repo example/demo \
    --version v1.2.3 \
    --install-dir "$INSTALL_DIR" \
    --alias dmo
)"
echo "$OUT1" | grep -q "Installed demo"
test -x "${INSTALL_DIR}/demo"
test -L "${INSTALL_DIR}/dmo"
test "$("${INSTALL_DIR}/dmo" --version)" = "demo 1.2.3"

# 2. 同版本幂等跳过
OUT2="$(
  BASE_URL_OVERRIDE="file://${RELEASE_DIR}" \
  bash "$INSTALLER" \
    --app demo \
    --repo example/demo \
    --version v1.2.3 \
    --install-dir "$INSTALL_DIR"
)"
echo "$OUT2" | grep -q "(skipped)"

# 3. 篡改 SHA256SUMS 必须拦截失败
echo "0000000000000000000000000000000000000000000000000000000000000000  ${ARCHIVE}" > "${RELEASE_DIR}/SHA256SUMS.txt"
rm -f "${INSTALL_DIR}/demo"
if BASE_URL_OVERRIDE="file://${RELEASE_DIR}" bash "$INSTALLER" --app demo --repo example/demo --version v1.2.3 --install-dir "$INSTALL_DIR" 2>/dev/null; then
  echo "expected checksum mismatch to fail!" >&2
  exit 1
fi

echo "install_test.sh: PASS"
