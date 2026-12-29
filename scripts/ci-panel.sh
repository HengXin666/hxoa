#!/usr/bin/env bash
# CI 备好 web/static 面板. 先用本仓库 (不是 fork) 的 run 按同一份 web/ui 内容编好上传的
# artifact panel-<内容哈希>: artifact 不分分支, PR 上编好的面板合入后 main 直接用, 不用再冷构建.
#   scripts/ci-panel.sh <内容哈希>   写 name=<artifact 名> 到 GITHUB_OUTPUT; 找到就解压到 web/static,
#                                  找不到再写 build=true, 由调用方构建并按 name 上传
set -euo pipefail

name=panel-${1:?缺内容哈希}
out=${GITHUB_OUTPUT:-/dev/null}
repo=${GITHUB_REPOSITORY:?}
echo "name=$name" >>"$out"

# 仓库里提交的 web/static 不一定和 web/ui 一致, 只用 artifact 或现编的.
rm -rf web/static
id=$(gh api "repos/$repo/actions/artifacts?name=$name&per_page=30" \
  --jq '[.artifacts[] | select(.expired | not) | select(.workflow_run.head_repository_id == .workflow_run.repository_id)][0].id // empty' || true)
if [ -n "$id" ]; then
  tmp=$(mktemp)
  if gh api "repos/$repo/actions/artifacts/$id/zip" >"$tmp" && unzip -q "$tmp" -d web/static; then
    rm -f "$tmp"
    echo "面板用 artifact $name (id $id)"
    exit 0
  fi
  rm -rf web/static "$tmp"
fi
echo "没有 $name, 现编"
echo "build=true" >>"$out"
