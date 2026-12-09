#!/bin/sh
# Install the velordp CLI on Linux or macOS.
#
#   curl -fsSL https://raw.githubusercontent.com/sexfrance/velordp-cli/main/install.sh | sh
#
# It downloads the release archive for your system from GitHub, checks it
# against the published SHA-256 checksums and puts the velordp binary in
# /usr/local/bin when that is writable (or you are root), otherwise in
# ~/.local/bin. Nothing else on the system is changed, and it never asks
# for sudo.
#
# Options (environment variables):
#   VELORDP_VERSION=v0.1.0        install that version instead of the latest
#   VELORDP_INSTALL_DIR=/opt/bin  install there
set -eu

REPO="sexfrance/velordp-cli"
VERSION="${VELORDP_VERSION:-latest}"
INSTALL_DIR="${VELORDP_INSTALL_DIR:-}"

say() { printf '%s\n' "$*"; }
fail() { printf 'velordp install: %s\n' "$*" >&2; exit 1; }

fetch() { # fetch URL FILE
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --proto '=https' --tlsv1.2 -o "$2" "$1"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$2" "$1"
  else
    fail "curl or wget is needed to download velordp."
  fi
}

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "this script is for Linux and macOS. On Windows, use install.ps1 or the .zip from https://github.com/$REPO/releases" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) fail "no build for $(uname -m) yet. Build from source: go install github.com/$REPO@latest" ;;
esac

if [ "$VERSION" = "latest" ]; then
  if command -v curl >/dev/null 2>&1; then
    url=$(curl -fsSLI --proto '=https' -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
      fail "no published release found at https://github.com/$REPO/releases (or GitHub could not be reached). Build from source: go install github.com/$REPO@latest"
  else
    url=$(wget -q -S --max-redirect=0 "https://github.com/$REPO/releases/latest" 2>&1 | sed -n 's/^ *[Ll]ocation: *//p' | tail -n 1 | tr -d '\r')
  fi
  tag=${url##*/}
  case "$tag" in
    v[0-9]*) ;;
    *) fail "no release is published yet. Build from source: go install github.com/$REPO@latest" ;;
  esac
else
  tag="v${VERSION#v}"
fi
version=${tag#v}

archive="velordp_${version}_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/download/$tag"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

say "Downloading velordp $version for $os/$arch..."
fetch "$base/$archive" "$tmp/$archive" || fail "could not download $base/$archive"
fetch "$base/checksums.txt" "$tmp/checksums.txt" || fail "could not download the checksums."

expected=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$expected" ] || fail "$archive is not in checksums.txt."
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$archive" | awk '{ print $1 }')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "$tmp/$archive" | awk '{ print $1 }')
else
  fail "sha256sum or shasum is needed to check the download."
fi
[ "$expected" = "$actual" ] || fail "checksum mismatch for $archive: the download is damaged or was changed. Nothing was installed."

tar -xzf "$tmp/$archive" -C "$tmp" velordp

if [ -z "$INSTALL_DIR" ]; then
  if [ -w /usr/local/bin ] || [ "$(id -u)" = "0" ]; then
    INSTALL_DIR=/usr/local/bin
  else
    INSTALL_DIR="$HOME/.local/bin"
  fi
fi
mkdir -p "$INSTALL_DIR"
install -m 0755 "$tmp/velordp" "$INSTALL_DIR/velordp" 2>/dev/null ||
  { cp "$tmp/velordp" "$INSTALL_DIR/velordp" && chmod 0755 "$INSTALL_DIR/velordp"; } ||
  fail "could not write to $INSTALL_DIR. Set VELORDP_INSTALL_DIR to a folder you can write to."

say "Installed velordp $version to $INSTALL_DIR/velordp"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) say "Add it to your PATH:  export PATH=\"$INSTALL_DIR:\$PATH\"" ;;
esac
say "Next: velordp login   (create a token at https://velordp.cloud/settings?tab=api)"
