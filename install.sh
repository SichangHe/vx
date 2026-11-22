#!/bin/sh
# VX installer.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/SichangHe/vx/main/install.sh | sh
#
# What it does:
#   1. Verifies the system is macOS on Apple Silicon (arm64); exits otherwise.
#   2. Downloads the latest release binary (vx_darwin_arm64) from GitHub Releases.
#   3. If the download fails and Go is installed, falls back to
#      `go install github.com/SichangHe/vx@latest`.
#   4. Installs `vx` into /usr/local/bin if writable, otherwise $HOME/.local/bin
#      (and tells you to add it to PATH).
#   5. Prints a success message and a reminder that VX needs SIP disabled and
#      must only be used on your own data.
#
# Override the install directory with VX_INSTALL_DIR=/some/dir.

set -eu

REPO="SichangHe/vx"
BASE_URL="https://github.com/${REPO}/releases/latest/download"
ASSET="vx_darwin_arm64"

err() { printf 'error: %s\n' "$*" >&2; exit 1; }
info() { printf '%s\n' "$*"; }

[ "$(uname -s)" = "Darwin" ] || err "VX supports macOS only (detected $(uname -s))."
if [ "$(uname -m)" = "arm64" ]; then
  :
elif [ "$(uname -m)" = "x86_64" ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = "1" ]; then
  : # Apple Silicon running under a Rosetta (x86_64) shell — the arm64 binary still runs
else
  err "VX supports Apple Silicon (arm64) only (detected $(uname -m))."
fi

command -v curl >/dev/null 2>&1 || err "curl is required but not found."

TMP="$(mktemp -d 2>/dev/null || mktemp -d -t vx)" || err "could not create temp dir."
trap 'rm -rf "$TMP"' EXIT INT TERM

# Pick install dir.
if [ -n "${VX_INSTALL_DIR:-}" ]; then
  DEST="$VX_INSTALL_DIR"
elif [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
  DEST="/usr/local/bin"
else
  DEST="$HOME/.local/bin"
fi
mkdir -p "$DEST" || err "cannot create $DEST."

BIN="$TMP/vx"
if curl -fsSL "${BASE_URL}/${ASSET}" -o "$BIN"; then
  info "Downloaded ${ASSET}."
  chmod +x "$BIN"
else
  info "Release download failed."
  if command -v go >/dev/null 2>&1; then
    info "Falling back to: go install github.com/${REPO}@latest"
    GOBIN="$TMP/gobin" go install "github.com/${REPO}@latest" || err "go install failed."
    [ -f "$TMP/gobin/vx" ] || err "go install did not produce a vx binary."
    BIN="$TMP/gobin/vx"
  else
    err "download failed and Go is not installed. Install Go (https://go.dev/dl/) or check https://github.com/${REPO}/releases."
  fi
fi

cp "$BIN" "$DEST/vx" || err "cannot write to $DEST/vx (try VX_INSTALL_DIR=\$HOME/.local/bin)."
chmod +x "$DEST/vx"

info ""
info "VX installed to $DEST/vx"
case ":$PATH:" in
  *":$DEST:"*) ;;
  *) info "Note: $DEST is not on your PATH. Add it, e.g.:"
     info "  export PATH=\"$DEST:\$PATH\"" ;;
esac
info ""
info "Reminder: VX needs System Integrity Protection (SIP) disabled to read the"
info "app's memory, which lowers your Mac's security. Use it only on your own data."
info "Get started: vx key && vx server --auto-decrypt"
