#!/usr/bin/env bash
# make-dmg.sh <应用包> <输出的 .dmg>: 做 macOS 的安装映像, 由 scripts/package-app.sh 调用。
#
# 打开映像后的窗口里左边是程序, 右边是「应用程序」文件夹的替身, 背景上用中英文写着把程序拖过去。
# 替身的名字是 Applications, 访达不会把它翻译成「应用程序」, 所以说明写在背景里。
# 背景是 packaging/darwin/dmg-background.tiff, 由同目录的 dmg-background.html 以 1 倍与 2 倍渲染后
# 用 tiffutil -cathidpicheck 合成; 图标的位置与大小要与背景对齐, 改一处要同时改另一处。
#
# 排版靠访达的 AppleScript: 先做可写的映像并挂载, 让访达设好背景与图标位置 (写进卷上的 .DS_Store),
# 再压缩成只读的映像。访达不能用时 (没有图形界面, 或没有允许终端控制访达), 照样做出映像,
# 只是没有背景与排版, 并打印警告。
set -euo pipefail

app="$1"
out="$2"
root="$(cd "$(dirname "$0")/.." && pwd)"
vol="Keep Downloader" # 背景图片的替身按卷名找图, 做映像与用户打开时的卷名必须相同

if [[ -e "/Volumes/$vol" ]]; then
  echo "已经挂载着名为「$vol」的卷, 请先推出它再打包" >&2
  exit 1
fi

work="$(mktemp -d)"
dev=""
cleanup() {
  if [[ -n "$dev" ]]; then hdiutil detach "$dev" -force -quiet || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

src="$work/src"
mkdir -p "$src/.background"
ditto "$app" "$src/$(basename "$app")"
ln -s /Applications "$src/Applications"
cp "$root/packaging/darwin/dmg-background.tiff" "$src/.background/background.tiff"

rw="$work/rw.dmg"
size=$(($(du -sm "$src" | cut -f1) + 20))
hdiutil create -quiet -volname "$vol" -srcfolder "$src" -fs HFS+ -format UDRW -size "${size}m" "$rw"
dev="$(hdiutil attach -readwrite -noverify -noautoopen "$rw" | awk '/Apple_HFS/ {print $1}')"
mnt="/Volumes/$vol"

# layout 让访达排好窗口。窗口内容 600×400 与背景一样大, 高度多给的是标题栏; 图标中心与背景上的箭头对齐。
layout() {
  osascript <<APPLESCRIPT
with timeout of 90 seconds
  tell application "Finder"
    tell disk "$vol"
      open
      set current view of container window to icon view
      set toolbar visible of container window to false
      set statusbar visible of container window to false
      set the bounds of container window to {200, 120, 800, 548}
      set opts to the icon view options of container window
      set arrangement of opts to not arranged
      set icon size of opts to 100
      set text size of opts to 13
      set background picture of opts to file ".background:background.tiff"
      set position of item "$(basename "$app")" of container window to {170, 210}
      set position of item "Applications" of container window to {430, 210}
      close
      open
      update without registering applications
      delay 2
      close
    end tell
  end tell
end timeout
APPLESCRIPT
}

# laid_out 判断访达是否已把图标视图的设置 (icvp) 写进 .DS_Store; 只挂载过的卷也会有 .DS_Store, 光看文件不够。
laid_out() {
  [[ -f "$mnt/.DS_Store" ]] && grep -qa icvp "$mnt/.DS_Store"
}

# 访达在自动化环境里偶尔响应慢, 失败时再试一次。
for _ in 1 2; do
  if layout; then
    for _ in $(seq 1 20); do
      laid_out && break
      sleep 0.5
    done
  fi
  laid_out && break
done
if ! laid_out; then
  msg="没能让访达排版 (需要图形界面, 并允许终端控制访达), $(basename "$out") 没有背景与排版"
  echo "警告: $msg" >&2
  # 在 GitHub Actions 里留下注释, 发布后不登录也能从接口查到。
  if [[ -n "${GITHUB_ACTIONS:-}" ]]; then echo "::warning title=dmg layout::$msg"; fi
fi

rm -rf "$mnt/.fseventsd"
sync
hdiutil detach "$dev" -quiet || { sleep 3; hdiutil detach "$dev" -force -quiet; }
dev=""
rm -f "$out"
hdiutil convert "$rw" -quiet -format UDZO -imagekey zlib-level=9 -o "$out"
