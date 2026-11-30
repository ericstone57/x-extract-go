#!/usr/bin/env bash
# install-service.sh — install x-extract-server as a macOS LaunchAgent
# Usage: ./scripts/install-service.sh [--uninstall]
set -euo pipefail

LABEL="com.x-extract.server"
PLIST_SRC="$(cd "$(dirname "$0")/.." && pwd)/launchd/${LABEL}.plist"
PLIST_DST="$HOME/Library/LaunchAgents/${LABEL}.plist"
# Binary lives on local disk (not iCloud — see check below). ~/.local/bin is
# the XDG-standard user binary dir.
BINARY="$HOME/.local/bin/x-extract-server"
# Launchd stdout/stderr go under ~/Library/Logs/ — macOS TCC does NOT protect
# this path, whereas ~/Downloads / ~/Documents / ~/Desktop DO, which causes
# launchd to fail opening StandardOutPath/StandardErrorPath and reject the
# spawn with EX_CONFIG. App-level logs (slog) continue to use the user's
# configured download logs dir because the server itself runs with the
# user's TCC context once it's spawned.
LAUNCHD_LOGS_DIR="$HOME/Library/Logs/x-extract"

# ── Uninstall ──────────────────────────────────────────────────────────────────
if [[ "${1:-}" == "--uninstall" ]]; then
  echo "Stopping and unloading LaunchAgent..."
  launchctl bootout "gui/$(id -u)/${LABEL}" 2>/dev/null || true
  rm -f "$PLIST_DST"
  echo "Uninstalled. To remove the binary: rm $BINARY"
  exit 0
fi

# ── Pre-flight checks ──────────────────────────────────────────────────────────
if [[ "$(uname)" != "Darwin" ]]; then
  echo "Error: this script is macOS-only (launchd)." >&2
  exit 1
fi

if [[ ! -f "$BINARY" ]]; then
  echo "Error: binary not found at $BINARY — run 'make deploy' first." >&2
  exit 1
fi

# ── iCloud guard ──────────────────────────────────────────────────────────────
# If $BINARY resolves (via symlinks) into "~/Library/Mobile Documents" it lives
# in iCloud Drive. After reboot those files are dataless placeholders until
# iCloud fetches them, and launchd cannot exec placeholders — the job fails
# silently with EX_CONFIG. Bail out loudly rather than let the user hit a
# phantom "not auto-starting" bug later.
RESOLVED_BINARY="$(/usr/bin/python3 -c "import os,sys;print(os.path.realpath(sys.argv[1]))" "$BINARY" 2>/dev/null || echo "$BINARY")"
if [[ "$RESOLVED_BINARY" == *"/Library/Mobile Documents/"* ]]; then
  echo "Error: $BINARY resolves into iCloud Drive:" >&2
  echo "       $RESOLVED_BINARY" >&2
  echo "       launchd cannot exec iCloud files after reboot. Ensure \$BIN_DIR" >&2
  echo "       in the Makefile points to a local path (default: ~/.local/bin)" >&2
  echo "       and that ~/.local/bin is NOT a symlink into iCloud." >&2
  exit 1
fi

# ── Write plist ────────────────────────────────────────────────────────────────
mkdir -p "$HOME/Library/LaunchAgents"
mkdir -p "$LAUNCHD_LOGS_DIR"

sed \
  -e "s|__BINARY_PATH__|$BINARY|g" \
  -e "s|__LOGS_DIR__|$LAUNCHD_LOGS_DIR|g" \
  "$PLIST_SRC" > "$PLIST_DST"

echo "Wrote $PLIST_DST"

# ── Load (or reload) ───────────────────────────────────────────────────────────
# Unload existing instance quietly before reloading
launchctl bootout "gui/$(id -u)/${LABEL}" 2>/dev/null || true
sleep 1
launchctl bootstrap "gui/$(id -u)" "$PLIST_DST"

echo ""
echo "✓ x-extract-server is now running as a LaunchAgent."
echo "  It will start automatically on every login and restart on crash."
echo ""
echo "  Status:    launchctl print gui/\$(id -u)/${LABEL}"
echo "  Logs:      tail -f ${LAUNCHD_LOGS_DIR}/launchd-stderr.log"
echo "  Uninstall: make uninstall-service"
