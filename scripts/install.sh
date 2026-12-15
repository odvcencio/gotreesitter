#!/bin/sh
# Install prebuilt gotreesitter, grammargen, and tsquery binaries from GitHub Releases.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/odvcencio/gotreesitter/main/scripts/install.sh | sh
#   GOTREESITTER_VERSION=v1.0.0 GOTREESITTER_INSTALL_DIR=/usr/local/bin sh install.sh
set -eu

REPO="odvcencio/gotreesitter"
INSTALL_DIR="${GOTREESITTER_INSTALL_DIR:-$HOME/.local/bin}"
VERSION="${GOTREESITTER_VERSION:-}"

need_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "gotreesitter install: required command not found: $1" >&2
    exit 1
  fi
}

need_cmd curl
need_cmd tar

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  linux|darwin) ;;
  *)
    echo "gotreesitter install: unsupported OS: $OS" >&2
    exit 1
    ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *)
    echo "gotreesitter install: unsupported architecture: $ARCH" >&2
    exit 1
    ;;
esac

if [ -z "$VERSION" ]; then
  VERSION="$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
    | sed -n 's/.*"tag_name":[[:space:]]*"\([^"]*\)".*/\1/p' \
    | head -n 1)"
  if [ -z "$VERSION" ]; then
    echo "gotreesitter install: could not determine latest release tag; set GOTREESITTER_VERSION=vX.Y.Z" >&2
    exit 1
  fi
fi

case "$VERSION" in
  v*) TAG="$VERSION"; VER="${VERSION#v}" ;;
  *)  TAG="v$VERSION"; VER="$VERSION" ;;
esac

ARCHIVE="gotreesitter_${VER}_${OS}_${ARCH}.tar.gz"
BASE_URL="https://github.com/$REPO/releases/download/$TAG"

TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT

echo "Downloading $ARCHIVE ($TAG)..."
curl -fsSL "$BASE_URL/$ARCHIVE" -o "$TMPDIR/$ARCHIVE"
curl -fsSL "$BASE_URL/SHA256SUMS" -o "$TMPDIR/SHA256SUMS"

EXPECTED="$(awk -v f="$ARCHIVE" '$2 == f { print $1 }' "$TMPDIR/SHA256SUMS")"
if [ -z "$EXPECTED" ]; then
  echo "gotreesitter install: $ARCHIVE not found in SHA256SUMS" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "$TMPDIR/$ARCHIVE" | awk '{ print $1 }')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "$TMPDIR/$ARCHIVE" | awk '{ print $1 }')"
else
  echo "gotreesitter install: neither sha256sum nor shasum found" >&2
  exit 1
fi

if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "gotreesitter install: checksum mismatch for $ARCHIVE" >&2
  echo "  expected: $EXPECTED" >&2
  echo "  actual:   $ACTUAL" >&2
  exit 1
fi

tar -xzf "$TMPDIR/$ARCHIVE" -C "$TMPDIR"
BUNDLE_DIR="$TMPDIR/gotreesitter_${VER}_${OS}_${ARCH}"

mkdir -p "$INSTALL_DIR"
for bin in gotreesitter grammargen tsquery; do
  if [ ! -f "$BUNDLE_DIR/$bin" ]; then
    echo "gotreesitter install: expected binary missing from archive: $bin" >&2
    exit 1
  fi
  install -m 0755 "$BUNDLE_DIR/$bin" "$INSTALL_DIR/$bin"
done

echo "Installed gotreesitter ($TAG) to $INSTALL_DIR"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    echo "Add $INSTALL_DIR to your PATH, e.g.:"
    echo "  export PATH=\"$INSTALL_DIR:\$PATH\""
    ;;
esac
