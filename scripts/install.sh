#!/usr/bin/env sh
# Install the spell CLI on Linux or macOS.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/err0rgod/spell/master/scripts/install.sh | sh
#   ./install.sh [--version v1.0.0] [--dir /usr/local/bin]
#
# Environment:
#   SPELL_VERSION   release tag to install (default: latest)
#   SPELL_INSTALL_DIR  install directory (default: /usr/local/bin if writable,
#                      otherwise $HOME/.local/bin)
set -eu

REPO="err0rgod/spell"
VERSION="${SPELL_VERSION:-}"
INSTALL_DIR="${SPELL_INSTALL_DIR:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      VERSION="${2:-}"
      shift 2
      ;;
    --dir)
      INSTALL_DIR="${2:-}"
      shift 2
      ;;
    -h|--help)
      sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$os" in
  linux) os="linux" ;;
  darwin) os="darwin" ;;
  *)
    echo "spell: unsupported operating system: $os (use install.ps1 on Windows)" >&2
    exit 1
    ;;
esac

arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *)
    echo "spell: unsupported architecture: $arch" >&2
    exit 1
    ;;
esac

if [ -z "$VERSION" ]; then
  # Resolve the latest tag without requiring the API rate limit.
  VERSION="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's#.*/tag/##')"
fi
if [ -z "$VERSION" ] || [ "$VERSION" = "latest" ]; then
  echo "spell: could not resolve the latest release tag; pass --version vX.Y.Z" >&2
  exit 1
fi

asset="spell_${VERSION}_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/download/$VERSION"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset ($VERSION)..."
curl -fsSL "$base/$asset" -o "$tmp/$asset"
curl -fsSL "$base/SHA256SUMS.txt" -o "$tmp/SHA256SUMS.txt"

echo "Verifying checksum..."
expected="$(grep "  $asset\$" "$tmp/SHA256SUMS.txt" | awk '{print $1}')"
if [ -z "$expected" ]; then
  echo "spell: checksum for $asset is missing from SHA256SUMS.txt" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$tmp/$asset" | awk '{print $1}')"
else
  actual="$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')"
fi
if [ "$actual" != "$expected" ]; then
  echo "spell: checksum mismatch for $asset" >&2
  echo "  expected $expected" >&2
  echo "  actual   $actual" >&2
  exit 1
fi

tar -xzf "$tmp/$asset" -C "$tmp"
if [ -z "$INSTALL_DIR" ]; then
  if [ -w /usr/local/bin ] 2>/dev/null; then
    INSTALL_DIR="/usr/local/bin"
  else
    INSTALL_DIR="$HOME/.local/bin"
  fi
fi
mkdir -p "$INSTALL_DIR"
install -m 0755 "$tmp/spell" "$INSTALL_DIR/spell" 2>/dev/null || {
  cp "$tmp/spell" "$INSTALL_DIR/spell"
  chmod 0755 "$INSTALL_DIR/spell"
}

echo "Installed $INSTALL_DIR/spell ($VERSION)"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    echo "Add it to your PATH: export PATH=\"$INSTALL_DIR:\$PATH\""
    ;;
esac
echo "Next: spell list, then spell add gh docker aws"
