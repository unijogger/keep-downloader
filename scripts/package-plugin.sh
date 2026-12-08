#!/usr/bin/env bash
# 生成插件, 每个系统两个文件, 放在 dist/:
#   keep-downloader-<版本>-<系统>-<架构>.proxyplugin
#       完整的插件包, 供用户安装: plugin.json、bin/<系统>-<架构>/ 下的插件程序与 yt-dlp、ffmpeg、
#       deno, 以及 licenses/ 下的许可证。不联网也能装好就用。
#   keep-downloader-plugin-update-<版本>-<系统>-<架构>.zip
#       只有 plugin.json 与插件程序, 供已安装的插件自动更新。附带的工具没变时插件只下载它。
# 两者的 plugin.json 相同, 其中 tools 是附带工具的标识 (见 scripts/tools.sh)。
# 用法: scripts/package-plugin.sh [预期版本号]
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
version=$(<"$root/VERSION")
version="${version%$'\r'}"
if ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "VERSION 中的版本号应为 x.y.z: $version" >&2
  exit 1
fi
if [[ "${1:-$version}" != "$version" ]]; then
  echo "请求的版本 $1 与 VERSION 中的 $version 不一致" >&2
  exit 1
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$root/dist"

targets=(windows/amd64 darwin/arm64 darwin/amd64 linux/amd64)
for t in "${targets[@]}"; do
  goos="${t%/*}"
  goarch="${t#*/}"
  stage="$tmp/$goos-$goarch"
  bindir="$stage/bin/$goos-$goarch"
  exe="keep-downloader-plugin"
  [[ "$goos" == windows ]] && exe="$exe.exe"
  echo "build plugin $goos/$goarch"
  (cd "$root" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$bindir/$exe" ./cmd/keep-downloader-plugin)
  tools_id="$("$root/scripts/tools.sh" "$t" "$bindir" "$stage/licenses")"

  cat >"$stage/plugin.json" <<JSON
{
  "id": "keep-downloader",
  "name": "媒体下载插件",
  "version": "$version",
  "author": "keep-downloader contributors",
  "protocol": 1,
  "exec": "keep-downloader-plugin",
  "tools": "$tools_id"
}
JSON
  cp "$root/LICENSE" "$root/NOTICE" "$stage/"

  pkg="$root/dist/keep-downloader-$version-$goos-$goarch.proxyplugin"
  update="$root/dist/keep-downloader-plugin-update-$version-$goos-$goarch.zip"
  rm -f "$pkg" "$update"
  (cd "$stage" && zip -q -X -r "$pkg" plugin.json LICENSE NOTICE licenses bin)
  (cd "$stage" && zip -q -X -r "$update" plugin.json LICENSE NOTICE "bin/$goos-$goarch/$exe")
  echo "$pkg"
  echo "$update"
done
