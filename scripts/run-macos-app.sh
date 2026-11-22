#!/usr/bin/env bash
# Build (if missing or requested) and launch the standalone Airlock.app.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ "$(uname -s)" != Darwin || "$(uname -m)" != arm64 ]]; then
  echo "cage-mygo requires Apple Silicon macOS (darwin/arm64)." >&2
  exit 1
fi

app="_output/dist/darwin-arm64/Airlock.app"

rebuild=false
for arg in "$@"; do
  case "$arg" in
    --rebuild|-f) rebuild=true ;;
    *) echo "Usage: bash scripts/run-macos-app.sh [--rebuild]" >&2; exit 2 ;;
  esac
done

if [[ ! -d "$app" || "$rebuild" == true ]]; then
  echo "Building standalone Airlock.app..."
  bash scripts/build-macos.sh
fi

echo "Launching $app..."
open -n "$app"
