#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="$ROOT_DIR/dist"
mkdir -p "$DIST_DIR"

# Keep styles.css and player.js synced from the Go server's static player folder.
cp "$ROOT_DIR/../internal/web/static/player/styles.css" "$ROOT_DIR/styles.css"
cp "$ROOT_DIR/../internal/web/static/player/player.js" "$ROOT_DIR/player.js"

if ! command -v ares-package >/dev/null 2>&1; then
  echo "Error: ares-package not found."
  echo "Install LG webOS CLI globally with:"
  echo "  npm install -g @webos-tools/cli"
  echo "Then re-run: $0"
  exit 1
fi

ares-package "$ROOT_DIR" -o "$DIST_DIR"
IPK_FILE="$(ls -t "$DIST_DIR"/*.ipk | head -n1)"
cp "$IPK_FILE" "$DIST_DIR/player.ipk"
echo "Built: $DIST_DIR/player.ipk"
