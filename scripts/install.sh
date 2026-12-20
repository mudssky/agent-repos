#!/usr/bin/env sh
# Install agent-repos (and short `repos` symlink) from GitHub Releases with SHA-256 verification.
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh | sh
#   VERSION=v0.3.1 INSTALL_DIR="$HOME/.local/bin" sh scripts/install.sh
set -eu

REPO="mudssky/agent-repos"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
VERSION="${VERSION:-latest}"

uname_os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$uname_os" in
  linux)  OS="linux" ;;
  darwin) OS="darwin" ;;
  *)
    echo "Unsupported OS: $uname_os (use scripts/install.ps1 on Windows)" >&2
    exit 1
    ;;
esac

uname_arch=$(uname -m)
case "$uname_arch" in
  x86_64|amd64)  ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *)
    echo "Unsupported architecture: $uname_arch" >&2
    exit 1
    ;;
esac

ASSET="agent-repos_${OS}_${ARCH}"
if [ "$VERSION" = "latest" ]; then
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi

TMP_DIR=$(mktemp -d)
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Downloading ${ASSET} from ${BASE_URL}..."
curl -fsSL -o "${TMP_DIR}/${ASSET}" "${BASE_URL}/${ASSET}"
curl -fsSL -o "${TMP_DIR}/SHA256SUMS" "${BASE_URL}/SHA256SUMS"

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$TMP_DIR" && grep " ${ASSET}\$" SHA256SUMS | sha256sum -c -)
elif command -v shasum >/dev/null 2>&1; then
  (cd "$TMP_DIR" && grep " ${ASSET}\$" SHA256SUMS | shasum -a 256 -c -)
else
  echo "Warning: sha256sum/shasum not found; skipping checksum verification" >&2
fi

mkdir -p "$INSTALL_DIR"
install -m 0755 "${TMP_DIR}/${ASSET}" "${INSTALL_DIR}/agent-repos"
if [ -L "$INSTALL_DIR/repos" ] && [ "$INSTALL_DIR/repos" -ef "$INSTALL_DIR/agent-repos" ]; then
  echo "Short alias already installed: $INSTALL_DIR/repos"
elif [ -e "$INSTALL_DIR/repos" ] || [ -L "$INSTALL_DIR/repos" ]; then
  echo "Warning: existing $INSTALL_DIR/repos left unchanged" >&2
elif ! ln -s agent-repos "$INSTALL_DIR/repos"; then
  echo "Warning: could not create $INSTALL_DIR/repos" >&2
fi

echo "Installed: ${INSTALL_DIR}/agent-repos"
"${INSTALL_DIR}/agent-repos" --version
