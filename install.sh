#!/usr/bin/env bash
# Install the media-curator CLI (mc) for Linux/macOS.
# Usage: curl -fsSL https://raw.githubusercontent.com/markmybytes/media-curator/main/install.sh | bash
#        curl -fsSL ... | bash -s -- v1.2.3
set -euo pipefail

REPO="markmybytes/media-curator"
BIN="mc"
VERSION="${1:-}"

fail() {
  echo "error: $*" >&2
  exit 1
}

OS="$(uname -s)"
case "$OS" in
  Linux) OS="linux" ;;
  Darwin) OS="darwin" ;;
  *)
    fail "unsupported OS: $OS. Windows: download mc_windows_amd64.exe from https://github.com/$REPO/releases or run: go install github.com/$REPO/cmd/mc@latest"
    ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64 | amd64) ARCH="amd64" ;;
  aarch64 | arm64) ARCH="arm64" ;;
  *) fail "unsupported architecture: $ARCH" ;;
esac

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

if [ -z "$VERSION" ]; then
  API="https://api.github.com/repos/$REPO/releases/latest"
else
  TAG="$VERSION"
  case "$TAG" in
    v*) ;;
    *) TAG="v$TAG" ;;
  esac
  API="https://api.github.com/repos/$REPO/releases/tags/$TAG"
fi

curl -fsSL "$API" -o "$TMP/release.json" || fail "could not query $API"
TAG="$(sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' "$TMP/release.json" | head -n 1)"
[ -n "$TAG" ] || fail "could not determine release tag from $API"

ASSET="${BIN}_${OS}_${ARCH}"
BASE="https://github.com/$REPO/releases/download/$TAG"
curl -fsSL "$BASE/$ASSET" -o "$TMP/$ASSET" ||
  fail "download failed: $BASE/$ASSET (release $TAG may not have this asset)"

# GitHub release API exposes each asset's digest as "sha256:<hex>" on its asset entry.
DIGEST="$(awk -v asset="$ASSET" '
  {
    line=$0
    if (line ~ /"name":[[:space:]]*"/) {
      n=line; sub(/^.*"name":[[:space:]]*"/, "", n); sub(/".*$/, "", n)
      current=n
    }
    if (current == asset && line ~ /"digest":[[:space:]]*"/) {
      d=line; sub(/^.*"digest":[[:space:]]*"/, "", d); sub(/".*$/, "", d); print d; exit
    }
  }
' "$TMP/release.json")"
case "$DIGEST" in
  "") fail "release $TAG lists no digest for $ASSET; refusing to install an unverified binary" ;;
  sha256:*) EXPECTED="${DIGEST#sha256:}" ;;
  *) fail "unexpected digest format for $ASSET: $DIGEST" ;;
esac
[ -n "$EXPECTED" ] || fail "empty sha256 digest for $ASSET in release $TAG"
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "$TMP/$ASSET" | awk '{print $1}')"
else
  ACTUAL="$(shasum -a 256 "$TMP/$ASSET" | awk '{print $1}')"
fi
[ "$EXPECTED" = "$ACTUAL" ] || fail "sha256 mismatch for $ASSET: expected $EXPECTED, got $ACTUAL"

chmod +x "$TMP/$ASSET"

install_to() {
  mkdir -p "$1" 2>/dev/null || return 1
  install -m 755 "$TMP/$ASSET" "$1/$BIN" 2>/dev/null
}

if install_to /usr/local/bin; then
  INSTALL_DIR="/usr/local/bin"
else
  INSTALL_DIR="$HOME/.local/bin"
  install_to "$INSTALL_DIR" || fail "could not write to /usr/local/bin or $INSTALL_DIR"
  case ":$PATH:" in
    *":$INSTALL_DIR:"*) ;;
    *) echo "warning: $INSTALL_DIR is not on PATH; add it: export PATH=\"$INSTALL_DIR:\$PATH\"" >&2 ;;
  esac
fi

"$INSTALL_DIR/$BIN" --version || fail "installed $INSTALL_DIR/$BIN but '$BIN --version' failed"
echo "installed $BIN $TAG to $INSTALL_DIR"
