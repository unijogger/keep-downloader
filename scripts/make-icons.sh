#!/usr/bin/env bash
# 从 packaging/appicon.svg 生成各系统用的图标, 只能在 macOS 上运行 (用到 swiftc、sips、iconutil 与 Go)。
# 生成的文件提交进仓库, 打包时直接使用:
#   packaging/appicon.png                 1024 像素, 留有 macOS 图标的边距
#   packaging/darwin/appicon.icns         macOS 应用图标
#   packaging/windows/appicon.ico         Windows 程序与安装程序的图标, 去掉了边距
#   packaging/linux/keep-downloader.png   Linux 桌面图标, 去掉了边距
#   cmd/keep-downloader/appicon.png       程序内嵌: macOS「关于」窗口与 Linux 窗口图标
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

swiftc -O -o "$tmp/render-svg" "$root/scripts/render-svg.swift"
"$tmp/render-svg" "$root/packaging/appicon.svg" "$root/packaging/appicon.png" 1024
master="$root/packaging/appicon.png"

resize() { sips -z "$2" "$2" "$1" --out "$3" >/dev/null; }

# macOS: 各尺寸放进 iconset 再合成 icns。
set_dir="$tmp/appicon.iconset"
mkdir -p "$set_dir" "$root/packaging/darwin"
for s in 16 32 128 256 512; do
  resize "$master" "$s" "$set_dir/icon_${s}x${s}.png"
  resize "$master" "$((s * 2))" "$set_dir/icon_${s}x${s}@2x.png"
done
iconutil -c icns "$set_dir" -o "$root/packaging/darwin/appicon.icns"
resize "$master" 512 "$root/cmd/keep-downloader/appicon.png"

# Windows 与 Linux 的图标习惯填满方格: 先裁掉 macOS 图标四周的边距。
sips --cropToHeightWidth 860 860 "$master" --out "$tmp/full.png" >/dev/null
mkdir -p "$root/packaging/linux" "$root/packaging/windows"
resize "$tmp/full.png" 512 "$root/packaging/linux/keep-downloader.png"
pngs=()
for s in 16 24 32 48 64 128 256; do
  resize "$tmp/full.png" "$s" "$tmp/ico-$s.png"
  pngs+=("$tmp/ico-$s.png")
done
(cd "$root" && go run scripts/make-ico.go "$root/packaging/windows/appicon.ico" "${pngs[@]}")
echo "icons written"
