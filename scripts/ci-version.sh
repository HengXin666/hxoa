#!/usr/bin/env bash
# CI 定版本号. RELEASE=true 且源码里的版本已有 tag 时, 补丁号加一 (跳过已有的 tag), 否则沿用源码版本.
#   scripts/ci-version.sh           只算版本, 写 version= 到 GITHUB_OUTPUT; 不改文件, 编译用 -ldflags -X 注入
#   scripts/ci-version.sh --commit <版本>
#                                   发布前把源码里的版本改成 <版本>, 提交并推回当前分支,
#                                   写 sha= (tag 指向的提交) 到 GITHUB_OUTPUT
set -euo pipefail

SERVER_FILE=internal/server/agent.go
CLIENT_FILE=internal/proto/activity.go
out=${GITHUB_OUTPUT:-/dev/null}

cur=$(sed -n 's/.*ServerVersion = "hxoad\/\([0-9.]*\)".*/\1/p' "$SERVER_FILE")
[ -n "$cur" ] || { echo "读不到 $SERVER_FILE 里的 ServerVersion" >&2; exit 1; }

if [ "${1:-}" = --commit ]; then
  ver=${2:?缺版本号}
  if [ "$ver" != "$cur" ]; then
    sed -i "s/ServerVersion = \"hxoad\/$cur\"/ServerVersion = \"hxoad\/$ver\"/" "$SERVER_FILE"
    sed -i "s/ClientVersion = \"$cur\"/ClientVersion = \"$ver\"/" "$CLIENT_FILE"
    grep -q "hxoad/$ver" "$SERVER_FILE" && grep -q "ClientVersion = \"$ver\"" "$CLIENT_FILE" || { echo "版本号替换失败" >&2; exit 1; }
    git config user.name "github-actions[bot]"
    git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
    git commit -qam "chore: v$ver"
    branch=${GITHUB_REF#refs/heads/}
    for i in 1 2 3; do
      git push -q origin "HEAD:$branch" && break
      [ "$i" = 3 ] && { echo "推送版本提交失败" >&2; exit 1; }
      git pull -q --rebase origin "$branch"
    done
  fi
  echo "发布 v$ver, 提交 $(git rev-parse HEAD)"
  echo "sha=$(git rev-parse HEAD)" >>"$out"
  exit 0
fi

ver=$cur
if [ "${RELEASE:-false}" = true ]; then
  # 浅克隆也能用: 只列远端 tag, 不拉历史.
  tags=$(git ls-remote --tags --refs origin 'v*' | sed 's#.*refs/tags/##')
  has() { grep -qx "v$1" <<<"$tags"; }
  if has "$cur"; then
    IFS=. read -r ma mi pa <<<"$cur"
    pa=$((pa + 1))
    while has "$ma.$mi.$pa"; do pa=$((pa + 1)); done
    ver="$ma.$mi.$pa"
  fi
fi
echo "版本 $ver, 发布 ${RELEASE:-false}"
echo "version=$ver" >>"$out"
