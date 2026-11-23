#!/bin/sh
# Minimal cage-open for the MicroVM development image. The full guest stack
# (browser-control service, cage-claude-open, desktop files, sudoers) is absent
# here, so this variant opens login and plain URLs in the in-VM Chromium via its
# CDP port and refuses anything it cannot handle honestly. A URL is never
# swallowed: when the browser is not running it is printed so the login flow
# stays completable by hand.
set -eu

login=""
if [ "${1:-}" = "--login-id" ]; then
  [ "$#" -ge 2 ] || { printf 'cage-open: missing login id\n' >&2; exit 2; }
  login="$2"
  case "$login" in ''|*[!a-f0-9]*) exit 2 ;; esac
  [ "${#login}" = 24 ] || exit 2
  shift 2
fi

if [ "${1:-}" = "--finish-login" ]; then
  # The login tracker is not part of this image; finishing without a URL has
  # nothing to close, which is a successful no-op.
  [ "$#" -ge 2 ] || exit 0
  shift
fi

target="${1:-}"
case "$target" in
  http://*|https://*|about:blank)
    ;;
  '')
    exit 0
    ;;
  *)
    printf 'cage-open: MicroVM 开发环境不支持打开 %s\n' "$target" >&2
    exit 1
    ;;
esac

encoded=$(python3 -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=""))' "$target")
if [ -f /run/airlock-browser-verified ] && curl -fsS -X PUT "http://127.0.0.1:9222/json/new?$encoded" >/dev/null 2>&1; then
  exit 0
fi
printf 'cage-open: 浏览器未就绪，请手动打开 %s\n' "$target" >&2
exit 0
