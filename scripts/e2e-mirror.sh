#!/usr/bin/env bash
# 占位与懒同步端到端 (docs/SYNC.md): 本机起两台 hxoad, 一台当 VPS hub, 一台当客户端,
# 走真的 HTTP 上报, 占位, 新建, 第一次用到才克隆, 客户端自动跟着同步
# 用法: scripts/e2e-mirror.sh [hxoad 二进制]   需要 git, curl, jq, 能访问 github.com
set -euo pipefail
BIN=${1:-}
ROOT=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$ROOT"' EXIT
if [ -z "$BIN" ]; then
  BIN=$ROOT/hxoad
  go build -o "$BIN" ./cmd/hxoad
fi
HUB=http://127.0.0.1:17171 PC=http://127.0.0.1:27171
REPO=https://github.com/octocat/Hello-World.git
say() { printf '\n== %s\n' "$*"; }
wait_for() { # 秒数 描述 命令...
  local n=$1 what=$2; shift 2
  for _ in $(seq "$n"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done
  echo "超时: $what" >&2; exit 1
}

mkdir -p "$ROOT/hub" "$ROOT/pc" "$ROOT/hubws"
"$BIN" -data "$ROOT/hub" -agent 127.0.0.1:17170 -admin 127.0.0.1:17171 -panel-auth none -public-url http://127.0.0.1:17170 >"$ROOT/hub.log" 2>&1 &
"$BIN" -data "$ROOT/pc" -agent 127.0.0.1:27170 -admin 127.0.0.1:27171 -panel-auth none -public-url http://127.0.0.1:27170 >"$ROOT/pc.log" 2>&1 &
wait_for 20 "两台 hxoad 起来" curl -sf "$HUB/api/state"
wait_for 20 "客户端起来" curl -sf "$PC/api/state"

say "客户端: 一个允许映射的仓库 (有未提交改动), 一个禁止映射的目录"
git clone -q "$REPO" "$ROOT/pcws/hello"
echo "pc 上还没提交的改动" >>"$ROOT/pcws/hello/README"
echo "pc 上没跟踪的新文件" >"$ROOT/pcws/hello/pc-new.txt"
mkdir -p "$ROOT/pcws/secret" && echo "机密" >"$ROOT/pcws/secret/key.txt"
curl -sf -XPOST "$PC/api/workspaces" -d "{\"name\":\"hello\",\"path\":\"$ROOT/pcws/hello\"}" >/dev/null
SID=$(curl -sf -XPOST "$PC/api/workspaces" -d "{\"name\":\"secret\",\"path\":\"$ROOT/pcws/secret\"}" | jq -r .workspace.id)
curl -sf -XPATCH "$PC/api/workspaces/$SID" -d '{"map":false}' | jq -c '{name:.workspace.name,no_map:.workspace.no_map}'

say "hub 建管理令牌, 客户端连上它"
ADM=$(curl -sf -XPOST "$HUB/api/admin-tokens" -d '{"label":"pc"}' | jq -r .secret)
"$BIN" sync -data "$ROOT/hub" set mirror-root "$ROOT/hubws" >/dev/null
"$BIN" sync -data "$ROOT/pc" peer http://127.0.0.1:17170 "$ADM" >/dev/null

say "hub 列出占位 (最多等 40 秒的一次上报)"
wait_for 40 "占位出现" sh -c "curl -sf $HUB/api/state | jq -e '.placeholders|length>0'"
curl -sf "$HUB/api/state" | jq -c '.placeholders[] | {name, branch, remote, git}'
curl -sf "$HUB/api/state" | jq -e '[.placeholders[].name] == ["hello"]' >/dev/null && echo "禁止映射的 secret 不在占位里"

say "hub 从占位新建: 只有空目录"
WID=$(curl -sf -XPOST "$HUB/api/placeholders/hello" -d '{}' | jq -r .workspace.id)
curl -sf "$HUB/api/state" | jq -c ".workspaces[] | select(.id==\"$WID\") | {name, path, state: .mirror.state}"
echo "目录里的文件数: $(ls -A "$ROOT/hubws/hello" | wc -l)"

say "对方自己建连接令牌, 第一次用它 (触发懒同步)"
TOK=$(curl -sf -XPOST "$HUB/api/workspaces/$WID/tokens" -d '{"label":"agent"}' | jq -r .token.secret)
curl -s -H "Authorization: Bearer $TOK" "http://127.0.0.1:17170/v1/ls?path=." | jq -c '[.entries[]?.name] // .'
curl -sf "$HUB/api/state" | jq -c ".workspaces[] | select(.id==\"$WID\") | {state: .mirror.state, used: .mirror.used, workers, branch}"
echo "hub 克隆后 README 末行: $(tail -n1 "$ROOT/hubws/hello/README")"

say "客户端下一次上报拿到 want, 自动同步未提交的改动 (最多等 45 秒)"
wait_for 45 "改动到 hub" grep -q "pc 上还没提交的改动" "$ROOT/hubws/hello/README"
wait_for 15 "新文件到 hub" test -f "$ROOT/hubws/hello/pc-new.txt"
"$BIN" sync -data "$ROOT/pc" status
echo "hub README 末行: $(tail -n1 "$ROOT/hubws/hello/README")"
echo "hub pc-new.txt: $(cat "$ROOT/hubws/hello/pc-new.txt")"
echo "客户端 README 末行 (没被覆盖): $(tail -n1 "$ROOT/pcws/hello/README")"
test ! -e "$ROOT/hubws/secret" && echo "hub 上没有 secret"
say "通过"
