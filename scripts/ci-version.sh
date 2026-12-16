#!/usr/bin/env bash
# CI 定版本号: 输出 version, sha, release 到 GITHUB_OUTPUT。
# RELEASE=true 且源码版本已有 tag 时, 补丁号加一, 提交并推回当前分支。
set -euo pipefail

SERVER_FILE=internal/server/agent.go
CLIENT_FILE=internal/proto/activity.go

cur=$(sed -n 's/.*ServerVersion = "hxoad\/\([0-9.]*\)".*/\1/p' "$SERVER_FILE")
[ -n "$cur" ] || { echo "读不到 $SERVER_FILE 里的 ServerVersion" >&2; exit 1; }
ver=$cur
sha=$(git rev-parse HEAD)

if [ "${RELEASE:-false}" = true ]; then
  git fetch --tags --force --quiet
  if git rev-parse -q --verify "refs/tags/v$cur" >/dev/null; then
    IFS=. read -r ma mi pa <<<"$cur"
    pa=$((pa + 1))
    while git rev-parse -q --verify "refs/tags/v$ma.$mi.$pa" >/dev/null; do pa=$((pa + 1)); done
    ver="$ma.$mi.$pa"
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
    sha=$(git rev-parse HEAD)
  fi
fi

echo "版本 $ver, 提交 $sha, 发布 ${RELEASE:-false}"
{
  echo "version=$ver"
  echo "sha=$sha"
  echo "release=${RELEASE:-false}"
} >>"$GITHUB_OUTPUT"
