#!/usr/bin/env bash
# Fast desktop development with macOS Guest: rebuild only stale embedded
# assets and the cage helper with VZ login view, then run mygo dev.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ "$(uname -s)" != Darwin || "$(uname -m)" != arm64 ]]; then
  echo "cage-mygo requires Apple Silicon macOS (darwin/arm64)." >&2
  exit 1
fi

# Ensure MicroVM dev flags are cleared so workbench loads macOS guest
unset AIRLOCK_MICROVM_DEV
unset AIRLOCK_MICROVM_IMAGE_DIR

export CLAUDE_CAGE_CONFIG="${AIRLOCK_MACOS_CONFIG:-$HOME/.claude-cage-macos-dev/config.json}"
export GOTOOLCHAIN=auto
export CGO_ENABLED=1
export MACOSX_DEPLOYMENT_TARGET=14.0
export CGO_CFLAGS="${CGO_CFLAGS:-} -mmacosx-version-min=14.0"
export CGO_LDFLAGS="${CGO_LDFLAGS:-} -mmacosx-version-min=14.0"

version="$(tr -d '\r\n' < VERSION)"
res=resources/darwin-arm64

# stale TARGET SOURCE...: TARGET is missing or any SOURCE is newer than it.
stale() {
  local target=$1
  shift
  [[ ! -e "$target" ]] || [[ -n "$(find "$@" -newer "$target" -print -quit 2>/dev/null)" ]]
}

needs_full_prepare=0
if [[ ! -x "$res/cage" || ! -x "$res/mihomo" || ! -x "$res/CageUpdateInstaller" || ! -d "$res/licenses" || ! -d "$res/guest-os" ]]; then
  needs_full_prepare=1
elif ! "$res/cage" verify-macos-guest >/dev/null 2>&1; then
  echo "Existing cage helper lacks virtual Mac login view. Rebuilding with full macOS guest support..."
  needs_full_prepare=1
fi

if [[ "$needs_full_prepare" == 1 ]]; then
  bash scripts/prepare-resources.sh
else
  web_rebuilt=0
  if stale internal/workbench/web/build-integrity.json web-surface third_party/novnc internal/cage/novnc-patch.py scripts/build-web-surface.mjs; then
    make web-surface
    web_rebuilt=1
  fi
  if stale internal/limaembed/assets/Darwin/lima-guestagent.Darwin-aarch64.gz internal/limaembed/lima-version go.mod third_party/lima/templates \
    || [[ ! -d internal/limaembed/assets/templates ]]; then
    make assets
  fi
  if stale internal/tailnetassets/assets/cage-tailnet-linux-arm64.gz tools/tailnet \
    || [[ ! -e internal/tailnetassets/assets/cage-tailnet-linux-amd64.gz ]]; then
    make tailnet-assets
  fi
  if [[ "$web_rebuilt" == 1 ]] || stale "$res/cage" cmd/cage internal go.mod go.sum VERSION; then
    bash scripts/guest-os/build-macos-guest-core.sh "$version"
    cp _output/bin/cage "$res/cage"
    codesign --force --entitlements third_party/lima/vz.entitlements --sign "${CAGE_SIGNING_IDENTITY:--}" "$res/cage"
    "$res/cage" verify-macos-guest
  fi
  if [[ "$web_rebuilt" == 1 ]]; then
    _output/bin/cage verify-web-assets
  fi
fi

# The development profile runs its own signed helper copy alongside sibling
# runtime resources (mihomo, guest-os kit, licenses) expected next to os.Executable().
helper_dir="$(dirname "$CLAUDE_CAGE_CONFIG")/bin"
mkdir -p "$helper_dir"
chmod 0700 "$(dirname "$CLAUDE_CAGE_CONFIG")"
helper_dir="$(cd "$helper_dir" && pwd -P)"
export CAGE_HELPER_BIN="$helper_dir/cage"
staged_tmp=""
trap 'rm -f "$staged_tmp"' EXIT

stage_helper_file() {
  local src=$1 dst=$2
  staged_tmp="$(mktemp "$helper_dir/.stage-XXXXXX")"
  cp "$src" "$staged_tmp"
  chmod 0755 "$staged_tmp"
  if [[ $# -ge 3 && "$3" == "sign-vz" ]]; then
    codesign -f --entitlements third_party/lima/vz.entitlements -s - "$staged_tmp"
    # Keep the installed binary's mtime when the signed contents are unchanged.
    if [[ -x "$dst" ]] && cmp -s "$staged_tmp" "$dst"; then
      rm -f "$staged_tmp"
      staged_tmp=""
      return
    fi
  fi
  mv -f "$staged_tmp" "$dst"
  staged_tmp=""
}

stage_helper_file "$res/cage" "$CAGE_HELPER_BIN" sign-vz
if [[ ! -x "$helper_dir/mihomo" ]] || ! cmp -s "$res/mihomo" "$helper_dir/mihomo"; then
  stage_helper_file "$res/mihomo" "$helper_dir/mihomo"
fi
if [[ -x "$res/CageUpdateInstaller" ]] && { [[ ! -x "$helper_dir/CageUpdateInstaller" ]] || ! cmp -s "$res/CageUpdateInstaller" "$helper_dir/CageUpdateInstaller"; }; then
  stage_helper_file "$res/CageUpdateInstaller" "$helper_dir/CageUpdateInstaller"
fi
rsync -a --delete "$res/guest-os/" "$helper_dir/guest-os/"
if [[ -d "$res/licenses" ]]; then
  rsync -a --delete "$res/licenses/" "$helper_dir/licenses/"
fi

stop_stale_helpers() {
  local LC_ALL=C TZ=UTC0
  export LC_ALL TZ
  local staged_at processes pid entry weekday month day clock year command started_at i
  staged_at="$(stat -f '%m' "$CAGE_HELPER_BIN")"
  processes="$(ps -ww -U "$(id -u)" -o pid=,lstart=,command=)"
  while read -r pid entry; do
    read -r weekday month day clock year command <<< "$entry"
    case "$command" in
      "$CAGE_HELPER_BIN serve"|"$CAGE_HELPER_BIN serve-desktop") ;;
      *) continue ;;
    esac
    started_at="$(date -j -f '%a %b %d %T %Y' "$weekday $month $day $clock $year" '+%s')"
    # ps reports whole seconds. Include the staging second to catch a
    # controller that started just before the atomic replacement.
    if (( started_at > staged_at )); then
      continue
    fi
    if [[ "$(ps -ww -p "$pid" -o lstart=,command=)" != "$entry" ]]; then
      continue
    fi
    echo "Stopping stale $command (PID $pid)..."
    kill -TERM "$pid" || [[ "$(ps -ww -p "$pid" -o lstart=,command=)" != "$entry" ]]
    for ((i=0; i<150; i++)); do
      if [[ "$(ps -ww -p "$pid" -o lstart=,command=)" != "$entry" ]]; then
        break
      fi
      sleep 0.1
    done
    if (( i == 150 )); then
      echo "Cage controller PID $pid has not exited after SIGTERM." >&2
      return 1
    fi
  done <<< "$processes"
}

# Only the HTTP controllers own the workbench locks. Their SIGTERM handler
# releases those locks and leaves the separate macOS hostagent running.
stop_stale_helpers

printf '\n=== Airlock macOS Guest Dev ===\n'
printf 'Profile config: %s\n' "$CLAUDE_CAGE_CONFIG"
printf 'Helper binary:  %s\n' "$CAGE_HELPER_BIN"
printf 'Starting desktop development mode with live reload...\n\n'

exec go tool mygo dev
