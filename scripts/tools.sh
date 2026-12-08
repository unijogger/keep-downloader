#!/usr/bin/env bash
# 把 third_party/tools.lock 中属于一个目标的第三方程序与许可证放进打包目录:
# 程序 (yt-dlp、ffmpeg、deno) 放进 <程序目录>, 许可证与 THIRD-PARTY-NOTICES.txt 放进 <许可证目录>。
# 下载的文件按 SHA-256 缓存在 .cache/tools/ 下, 每次使用前都重新核对。
# 最后在标准输出打印这组文件的标识: 用到的 tools.lock 各行与 THIRD-PARTY-NOTICES.txt 的 SHA-256
# 前 16 位。插件包把它写进 plugin.json 的 tools, 插件更新时据此判断附带的工具变了没有。
# 用法: scripts/tools.sh <系统>/<架构> <程序目录> <许可证目录>
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "用法: $0 <系统>/<架构> <程序目录> <许可证目录>" >&2
  exit 2
fi
root="$(cd "$(dirname "$0")/.." && pwd)"
target="$1"
bindir="$2"
licdir="$3"
lock="$root/third_party/tools.lock"
cache="${KEEP_DOWNLOADER_TOOLS_CACHE:-$root/.cache/tools}"
mkdir -p "$cache" "$bindir" "$licdir"

sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }

# fetch 把 url 下载进缓存并核对 SHA-256, 打印缓存文件的路径。
fetch() {
  local url="$1" want="$2"
  local file="$cache/$want"
  if [[ -f "$file" && "$(sha256 "$file")" == "$want" ]]; then
    echo "$file"
    return
  fi
  echo "download $url" >&2
  curl -fsSL --proto '=https' --retry 3 -o "$file.part" "$url"
  local got
  got="$(sha256 "$file.part")"
  if [[ "$got" != "$want" ]]; then
    rm -f "$file.part"
    echo "$url 校验不符: $got, 应为 $want" >&2
    exit 1
  fi
  mv "$file.part" "$file"
  echo "$file"
}

used=""
while IFS= read -r line || [[ -n "$line" ]]; do
  line="${line%$'\r'}"
  [[ -z "${line// /}" || "$line" == \#* ]] && continue
  read -r dest plat sum url member <<<"$line"
  [[ "$plat" == "*" || "$plat" == "$target" ]] || continue
  if ! [[ "$sum" =~ ^[0-9a-f]{64}$ && "$url" == https://* ]]; then
    echo "tools.lock 中这一行格式不对: $line" >&2
    exit 1
  fi
  used+="$dest $plat $sum $url $member"$'\n'

  src="$(fetch "$url" "$sum")"
  case "$dest" in
    licenses/*) out="$licdir/${dest#licenses/}" mode=644 ;;
    *) out="$bindir/$dest" mode=755 ;;
  esac
  case "$url" in
    *.zip) unzip -p "$src" "$member" >"$out" ;;
    *.tar.xz) tar -xJOf "$src" "$member" >"$out" ;;
    *) cp "$src" "$out" ;;
  esac
  if [[ ! -s "$out" ]]; then
    echo "$url 中没有 $member" >&2
    exit 1
  fi
  chmod "$mode" "$out"
done <"$lock"

# 每个目标都必须带齐三个程序: 新增目标时漏写 tools.lock 会在这里失败, 而不是发出不完整的包。
exe=""
[[ "$target" == windows/* ]] && exe=".exe"
for tool in yt-dlp ffmpeg deno; do
  if [[ ! -x "$bindir/$tool$exe" ]]; then
    echo "tools.lock 里没有 $target 的 $tool" >&2
    exit 1
  fi
done
cp "$root/third_party/THIRD-PARTY-NOTICES.txt" "$licdir/"
{ printf '%s' "$used"; cat "$root/third_party/THIRD-PARTY-NOTICES.txt"; } | shasum -a 256 | cut -c1-16
