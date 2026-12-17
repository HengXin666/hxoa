#!/bin/bash
# Screenshot panel routes against the mock API: scripts/shot.sh <route>... [themes] [WxH]
# THEMES=dark,light SIZE=1440x1000 OUT=web/ui/dev/shots; needs chromium; npm ci web/ui when its deps are missing or stale
set -eu
cd "$(dirname "$0")/.."
THEMES=${THEMES:-dark,light} SIZE=${SIZE:-1440x1000} OUT=${OUT:-web/ui/dev/shots} PORT=${SHOT_PORT:-5199}
# SHOT_PORT, not PORT: hxoad exports PORT=7071, which would shoot the live panel instead of the mock
[ $# -gt 0 ] || { echo "usage: scripts/shot.sh <route>..." >&2; exit 2; }
# use this checkout's own deps (a link to another checkout may carry an older @hx/ui); .npmrc allow-remote=root lets npm fetch the @hx/ui tgz
[ -L web/ui/node_modules ] && rm web/ui/node_modules
if [ ! -f web/ui/node_modules/.package-lock.json ] || [ web/ui/package-lock.json -nt web/ui/node_modules/.package-lock.json ]; then
  (cd web/ui && nice -n 19 npm ci --no-audit --no-fund >/tmp/hxoa-shot-npm.log 2>&1) || { echo "npm ci 失败, 见 /tmp/hxoa-shot-npm.log" >&2; exit 1; }
fi
CHROME=$(command -v chromium || command -v chromium-browser || command -v google-chrome) || { echo "需要 chromium" >&2; exit 1; }
mkdir -p "$OUT"
(cd web/ui && HXOA_MOCK=${HXOA_MOCK:-1} exec nice -n 19 node_modules/.bin/vite --host 127.0.0.1 --port "$PORT" --strictPort >/tmp/hxoa-shot-vite.log 2>&1) &
VITE=$!
trap 'kill $VITE 2>/dev/null' EXIT
for i in $(seq 1 60); do curl -s -o /dev/null "http://127.0.0.1:$PORT/" && break; sleep 0.5; done
for route in "$@"; do
  name=$(echo "${route#/}" | tr '/?=&' '----'); name=${name:-home}
  for theme in ${THEMES//,/ }; do
    scheme=1; [ "$theme" = dark ] && scheme=0
    "$CHROME" --headless=new --disable-gpu --hide-scrollbars --window-size="${SIZE/x/,}" \
      --blink-settings=preferredColorScheme=$scheme --virtual-time-budget=4000 \
      --screenshot="$PWD/$OUT/$name-$theme.png" "http://127.0.0.1:$PORT/${route#/}" >/tmp/hxoa-shot-chrome.log 2>&1 || true
    [ -s "$OUT/$name-$theme.png" ] || { echo "截图失败: $route $theme, 见 /tmp/hxoa-shot-chrome.log" >&2; exit 1; }
    echo "$OUT/$name-$theme.png"
  done
done
