#!/usr/bin/env bash
# Synced from modules/modules/release-scripts/installers; edit upstream and re-sync.
# 参数化跨平台幂等安装器（Linux/macOS，Spec v1）
# 支持从 GitHub Releases 或本地 BASE_URL 安装单二进制/tar.gz，强制 SHA-256 校验与原子替换。
#
# 常用配置环境变量（业务仓可由极薄包装脚本预设后 exec）：
#   APP_NAME       二进制名称（必填，如 melo / agent-repos）
#   APP_REPO       GitHub 仓库（必填，如 owner/repo）
#   ASSET_TEMPLATE 资产名模板，占位符 {APP} {TAG} {VER} {OS} {ARCH}
#                  默认：{APP}-{TAG}-{OS}-{ARCH}.tar.gz
#   ARCHIVE_MODE   tar.gz（默认）或 raw（直接下载单二进制）
#   SUMS_FILE      校验和文件名（默认 SHA256SUMS.txt）
#   BIN_ALIAS      可选短别名软链接名称（如 repos）
#   INSTALL_DIR    安装目录（默认 $HOME/.local/bin）
#   VERSION        目标版本（空或 latest 表示取最新）
#   MIRROR         可选下载镜像前缀（如 https://gh-proxy.org/）
#   BASE_URL_OVERRIDE 测试或内网覆盖下载基址（设置后直接从该基址拉取）

set -euo pipefail

APP_NAME="${APP_NAME:-}"
APP_REPO="${APP_REPO:-}"
ASSET_TEMPLATE="${ASSET_TEMPLATE:-}"
if [[ -z "$ASSET_TEMPLATE" ]]; then
  ASSET_TEMPLATE='{APP}-{TAG}-{OS}-{ARCH}.tar.gz'
fi
ARCHIVE_MODE="${ARCHIVE_MODE:-tar.gz}"
SUMS_FILE="${SUMS_FILE:-SHA256SUMS.txt}"
BIN_ALIAS="${BIN_ALIAS:-}"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
VERSION="${VERSION:-}"
MIRROR="${MIRROR:-}"
BASE_URL_OVERRIDE="${BASE_URL_OVERRIDE:-}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --app) APP_NAME="${2:-}"; shift 2 ;;
    --repo) APP_REPO="${2:-}"; shift 2 ;;
    --version) VERSION="${2:-}"; shift 2 ;;
    --mirror) MIRROR="${2:-}"; shift 2 ;;
    --install-dir) INSTALL_DIR="${2:-}"; shift 2 ;;
    --asset-template) ASSET_TEMPLATE="${2:-}"; shift 2 ;;
    --archive-mode) ARCHIVE_MODE="${2:-}"; shift 2 ;;
    --sums-file) SUMS_FILE="${2:-}"; shift 2 ;;
    --alias) BIN_ALIAS="${2:-}"; shift 2 ;;
    -h|--help)
      echo "Usage: install.sh --app <name> --repo <owner/repo> [--version vX.Y.Z] [--mirror <prefix>] [--install-dir <dir>]"
      exit 0
      ;;
    *)
      echo "[install] Unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

if [[ -z "$APP_NAME" || -z "$APP_REPO" ]]; then
  echo "[install] APP_NAME and APP_REPO are required." >&2
  exit 1
fi

detect_os() {
  local os
  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$os" in
    linux) echo "linux" ;;
    darwin) echo "darwin" ;;
    *)
      echo "[${APP_NAME}-install] Unsupported OS: $os" >&2
      exit 1
      ;;
  esac
}

detect_arch() {
  local arch
  arch="$(uname -m)"
  case "$arch" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *)
      echo "[${APP_NAME}-install] Unsupported architecture: $arch" >&2
      exit 1
      ;;
  esac
}

with_mirror() {
  local url="$1"
  if [[ -n "$MIRROR" ]]; then
    echo "${MIRROR%/}/${url}"
  else
    echo "$url"
  fi
}

resolve_latest_tag() {
  local api_url="https://api.github.com/repos/${APP_REPO}/releases/latest"
  local tag
  tag="$(curl -fsSL "$api_url" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  if [[ -z "$tag" ]]; then
    echo "[${APP_NAME}-install] Failed to resolve latest release tag from ${api_url}" >&2
    exit 1
  fi
  echo "$tag"
}

sha256_file() {
  local file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    echo "[${APP_NAME}-install] Neither sha256sum nor shasum found." >&2
    exit 1
  fi
}

OS="$(detect_os)"
ARCH="$(detect_arch)"

if [[ -z "$VERSION" || "$VERSION" == "latest" ]]; then
  if [[ -n "$BASE_URL_OVERRIDE" ]]; then
    TAG="latest"
    CLEAN_VER="latest"
  else
    TAG="$(resolve_latest_tag)"
    CLEAN_VER="${TAG#v}"
  fi
else
  TAG="v${VERSION#v}"
  CLEAN_VER="${TAG#v}"
fi

# 幂等检查：已安装相同版本时直接跳过
if [[ "$CLEAN_VER" != "latest" && -x "${INSTALL_DIR}/${APP_NAME}" ]]; then
  INSTALLED_OUT="$("${INSTALL_DIR}/${APP_NAME}" --version 2>/dev/null || true)"
  if echo "$INSTALLED_OUT" | grep -Eq "(^|[^0-9])${CLEAN_VER//./\\.}([^0-9]|$)"; then
    echo "[${APP_NAME}-install] ${APP_NAME} ${CLEAN_VER} is already installed at ${INSTALL_DIR}/${APP_NAME} (skipped)."
    exit 0
  fi
fi

ASSET="$ASSET_TEMPLATE"
ASSET="${ASSET//\{APP\}/$APP_NAME}"
ASSET="${ASSET//\{TAG\}/$TAG}"
ASSET="${ASSET//\{VER\}/$CLEAN_VER}"
ASSET="${ASSET//\{OS\}/$OS}"
ASSET="${ASSET//\{ARCH\}/$ARCH}"

if [[ -n "$BASE_URL_OVERRIDE" ]]; then
  BASE_URL="${BASE_URL_OVERRIDE%/}"
  ASSET_URL="${BASE_URL}/${ASSET}"
  SUMS_URL="${BASE_URL}/${SUMS_FILE}"
else
  BASE_URL="https://github.com/${APP_REPO}/releases/download/${TAG}"
  ASSET_URL="$(with_mirror "${BASE_URL}/${ASSET}")"
  SUMS_URL="$(with_mirror "${BASE_URL}/${SUMS_FILE}")"
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "[${APP_NAME}-install] Downloading ${ASSET} (${TAG})..."
curl -fsSL "$ASSET_URL" -o "${TMP_DIR}/${ASSET}"
curl -fsSL "$SUMS_URL" -o "${TMP_DIR}/${SUMS_FILE}"

EXPECTED_SHA="$(awk -v f="$ASSET" '$2==f || $2=="*"f {print $1; exit}' "${TMP_DIR}/${SUMS_FILE}")"
if [[ -z "$EXPECTED_SHA" ]]; then
  echo "[${APP_NAME}-install] Missing checksum for ${ASSET} in ${SUMS_FILE}" >&2
  exit 1
fi
ACTUAL_SHA="$(sha256_file "${TMP_DIR}/${ASSET}")"
if [[ "${ACTUAL_SHA,,}" != "${EXPECTED_SHA,,}" ]]; then
  echo "[${APP_NAME}-install] SHA-256 mismatch! expected=${EXPECTED_SHA} actual=${ACTUAL_SHA}" >&2
  exit 1
fi

mkdir -p "$INSTALL_DIR"
case "$ARCHIVE_MODE" in
  tar.gz)
    tar -xzf "${TMP_DIR}/${ASSET}" -C "$TMP_DIR"
    SRC_BIN="${TMP_DIR}/${APP_NAME}"
    ;;
  raw)
    SRC_BIN="${TMP_DIR}/${ASSET}"
    ;;
  *)
    echo "[${APP_NAME}-install] Unsupported ARCHIVE_MODE: ${ARCHIVE_MODE}" >&2
    exit 1
    ;;
esac

if [[ ! -f "$SRC_BIN" ]]; then
  echo "[${APP_NAME}-install] Expected binary not found: ${SRC_BIN}" >&2
  exit 1
fi

install -m 0755 "$SRC_BIN" "${INSTALL_DIR}/${APP_NAME}.new"
mv -f "${INSTALL_DIR}/${APP_NAME}.new" "${INSTALL_DIR}/${APP_NAME}"

if [[ -n "$BIN_ALIAS" ]]; then
  if [[ -L "${INSTALL_DIR}/${BIN_ALIAS}" && "${INSTALL_DIR}/${BIN_ALIAS}" -ef "${INSTALL_DIR}/${APP_NAME}" ]]; then
    :
  elif [[ -e "${INSTALL_DIR}/${BIN_ALIAS}" || -L "${INSTALL_DIR}/${BIN_ALIAS}" ]]; then
    echo "[${APP_NAME}-install] Warning: existing ${INSTALL_DIR}/${BIN_ALIAS} left unchanged" >&2
  else
    ln -s "${APP_NAME}" "${INSTALL_DIR}/${BIN_ALIAS}"
  fi
fi

echo "[${APP_NAME}-install] Installed ${APP_NAME} (${TAG}) to ${INSTALL_DIR}/${APP_NAME}"
