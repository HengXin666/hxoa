#!/usr/bin/env bash
# CI 测试: go vet 和 go test ./... 等价, 但把每个包的测试按名字分成 SHARDS 份,
# 用同一个编译好的测试二进制并行跑. 大头是 internal/server 里几百个各睡几百毫秒的测试,
# 串行要一分多钟, 分片后取最慢的一份.
set -euo pipefail

SHARDS=${SHARDS:-16}
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT

go vet ./... &
vet=$!

# 每个有测试的包编译出 <导入路径末段>.test; 没有测试的包不产出文件.
go test -c -o "$out/" ./... >/dev/null
wait "$vet"
echo "vet 和编译测试 ${SECONDS}s"

jobs=()
for pkg in $(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}|{{.Dir}}{{end}}' ./...); do
  IFS='|' read -r path dir <<<"$pkg"
  bin="$out/${path##*/}.test"
  [ -x "$bin" ] || { echo "没找到 $path 的测试二进制 $bin" >&2; exit 1; }
  mapfile -t tests < <(cd "$dir" && "$bin" -test.list '.*' | grep -E '^(Test|Example|Fuzz)')
  n=${#tests[@]}
  [ "$n" -gt 0 ] || continue
  k=$((n < SHARDS ? n : SHARDS))
  for ((s = 0; s < k; s++)); do
    names=()
    for ((i = s; i < n; i += k)); do names+=("${tests[i]}"); done
    re="^($(IFS='|'; echo "${names[*]}"))\$"
    jobs+=("$dir"$'\t'"$bin"$'\t'"$re"$'\t'"$path#$s")
  done
done

run() {
  IFS=$'\t' read -r dir bin re tag <<<"$1"
  local name tmp
  name=$(echo "$tag" | tr '/#' '__')
  log="$out/$name.log"
  # 每个分片用自己的 TMPDIR: 有的测试检查 /tmp 里有没有留下临时文件, 会看到别的分片的.
  # 路径要短: unix socket 路径不能超过 108 字节.
  tmp=$(mktemp -d "$out/t.XXXX")
  if (cd "$dir" && TMPDIR="$tmp" "$bin" -test.run "$re" -test.timeout 10m >"$log" 2>&1); then
    echo "ok   $tag"
  else
    echo "FAIL $tag"
    cat "$log"
    return 1
  fi
}
export -f run
export out
# 测试大多在等 (sleep, 超时), 所有分片同时跑.
t=$SECONDS rc=0
printf '%s\n' "${jobs[@]}" | xargs -d '\n' -P "${PAR:-0}" -I{} bash -c 'run "$1"' _ {} || rc=$?
echo "跑测试 $((SECONDS - t))s, 共 ${SECONDS}s"
exit $rc
