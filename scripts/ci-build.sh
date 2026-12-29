#!/usr/bin/env bash
# CI 编译: scripts/ci-build.sh <版本> <目标>...  目标写 GOOS/GOARCH, arm 加 /GOARM, 文件名后缀加 :后缀,
# 如 linux/amd64 linux/arm/6:v6. 每个目标编 hxoa 和 hxoad 到 out/, 版本号用 -ldflags -X 注入
# (不用等版本提交推回), 所有目标在同一个 job 里并行编, 共用一份构建缓存.
set -euo pipefail

ver=$1
shift
mod=$(go list -m)
ldflags="-s -w -X $mod/internal/server.ServerVersion=hxoad/$ver -X $mod/internal/proto.ClientVersion=$ver"
mkdir -p out

build() {
  local t=${1%%:*} suffix=
  [[ $1 == *:* ]] && suffix=${1#*:}
  IFS=/ read -r goos goarch goarm <<<"$t"
  local name=$goos-$goarch$suffix
  for cmd in hxoa hxoad; do
    GOOS=$goos GOARCH=$goarch GOARM=$goarm CGO_ENABLED=0 \
      go build -trimpath -ldflags="$ldflags" -o "out/$cmd-$name" "./cmd/$cmd"
  done
  echo "编好 $name"
}

pids=()
for t in "$@"; do
  build "$t" &
  pids+=($!)
done
fail=0
for p in "${pids[@]}"; do wait "$p" || fail=1; done
exit $fail
