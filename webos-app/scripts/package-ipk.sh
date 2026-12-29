#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="$ROOT_DIR/dist"
mkdir -p "$DIST_DIR"

# Keep the player synced from the Go server's static player folder.
for f in styles.css player.js cache.js; do
  cp "$ROOT_DIR/../internal/web/static/player/$f" "$ROOT_DIR/$f"
done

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
