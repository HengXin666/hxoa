#!/usr/bin/env bash
# release 前查版本号是否已被别的 run 用掉 (main 上各 run 并行编译, 只有 release 串行).
#   scripts/ci-release-race.sh <版本>   写 taken=true|false 到 GITHUB_OUTPUT
# tag 已在: 本提交已含在那个 tag 里就什么都不做; 不在就以 release=true 重新触发本 workflow,
# 新 run 在 main 最新提交上重新定版本 (这个版本号已有 tag, 补丁号会再加一).
set -euo pipefail

ver=${1:?缺版本号}
out=${GITHUB_OUTPUT:-/dev/null}

if ! git ls-remote --exit-code --tags origin "refs/tags/v$ver" >/dev/null; then
  echo "taken=false" >>"$out"
  exit 0
fi
echo "taken=true" >>"$out"
git fetch -q --depth=50 origin "refs/tags/v$ver:refs/tags/v$ver"
if git merge-base --is-ancestor "${GITHUB_SHA:-HEAD}" "v$ver"; then
  echo "v$ver 已由别的 run 发布, 且含本提交, 不再发布"
  exit 0
fi
echo "v$ver 已由别的 run 发布, 但不含本提交: 重新触发一次发布"
gh workflow run build.yml --ref main -f release=true -R "${GITHUB_REPOSITORY:?}"
