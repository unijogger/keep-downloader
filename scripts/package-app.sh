#!/usr/bin/env bash
# 生成独立程序 Keep Downloader 的安装包, 放在 dist/。一次打一个目标:
#   darwin/arm64   keep-downloader-<版本>-macos-apple-silicon.dmg
#   darwin/amd64   keep-downloader-<版本>-macos-intel.dmg
#   windows/amd64  keep-downloader-<版本>-windows-setup.exe
#   linux/amd64    keep-downloader_<版本>_amd64.deb 与 keep-downloader-<版本>-linux-amd64.tar.gz
# 安装包里都附带 yt-dlp、ffmpeg 与 deno (见 scripts/tools.sh)。对打包机器的要求:
#   macOS 的包要在 macOS 上打, 需要 Xcode 命令行工具;
#   Windows 的包在哪个系统上都能打, 需要 makensis;
#   Linux 的包要在 Linux 上打, 需要 C 编译器、GTK 3 与 WebKitGTK 4.1 的开发包、dpkg-deb。
#     程序要求的 glibc 不低于打包机器上的版本, 所以发布用的包在 Ubuntu 22.04 上打。
# 用法: scripts/package-app.sh <系统>/<架构> [预期版本号]
set -euo pipefail
umask 022

root="$(cd "$(dirname "$0")/.." && pwd)"
if [[ $# -lt 1 ]]; then
  echo "用法: $0 <系统>/<架构> [预期版本号]" >&2
  exit 2
fi
target="$1"
goos="${target%/*}"
goarch="${target#*/}"
version=$(<"$root/VERSION")
version="${version%$'\r'}"
if ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "VERSION 中的版本号应为 x.y.z: $version" >&2
  exit 1
fi
if [[ "${2:-$version}" != "$version" ]]; then
  echo "请求的版本 $2 与 VERSION 中的 $version 不一致" >&2
  exit 1
fi

dist="$root/dist"
mkdir -p "$dist"
stage="$(mktemp -d)"
syso="$root/cmd/keep-downloader/rsrc_windows_amd64.syso"
trap 'rm -rf "$stage" "$syso"' EXIT
ldflags="-s -w -X main.version=$version"

# build 编译应用, 输出到 $1; 其余参数原样交给 go build。不带 production 标签编出的程序打不开窗口。
build() {
  local out="$1"
  shift
  echo "build $target"
  (cd "$root" && GOOS="$goos" GOARCH="$goarch" go build -trimpath "$@" -o "$out" ./cmd/keep-downloader)
}

package_macos() {
  local label=apple-silicon
  [[ "$goarch" == amd64 ]] && label=intel
  local app="$stage/Keep Downloader.app"
  local contents="$app/Contents"
  mkdir -p "$contents/MacOS" "$contents/Resources"
  # 最低支持 macOS 12; 不指定时以打包机器的系统版本为最低要求。
  export CGO_ENABLED=1 CGO_CFLAGS="-mmacosx-version-min=12.0" CGO_LDFLAGS="-mmacosx-version-min=12.0"
  build "$contents/MacOS/keep-downloader" -tags production -ldflags "$ldflags"
  "$root/scripts/tools.sh" "$target" "$contents/MacOS" "$contents/Resources/licenses" >/dev/null
  sed "s/@VERSION@/$version/g" "$root/packaging/darwin/Info.plist" >"$contents/Info.plist"
  cp "$root/packaging/darwin/appicon.icns" "$root/LICENSE" "$root/NOTICE" "$contents/Resources/"

  # 没有开发者证书, 用临时签名 (ad-hoc)。附带的工具已有签名的保留原签名, 没有的补上临时签名,
  # 否则整个应用签不上。
  local f
  for f in "$contents/MacOS/"*; do
    [[ "$(basename "$f")" == keep-downloader ]] && continue
    codesign --verify "$f" 2>/dev/null || codesign --force --sign - "$f"
  done
  codesign --force --sign - "$app"
  codesign --verify --deep --strict "$app"

  local out="$dist/keep-downloader-$version-macos-$label.dmg"
  "$root/scripts/make-dmg.sh" "$app" "$out"
  echo "$out"
}

package_windows() {
  local files="$stage/files"
  mkdir -p "$files"
  # 图标、版本信息与清单 (高分屏、新版控件) 编进程序。生成的 .syso 只在编译时用, 退出时删除。
  (cd "$root" && go run github.com/tc-hib/go-winres@v0.3.3 simply \
    --arch amd64 --out cmd/keep-downloader/rsrc --manifest gui \
    --icon packaging/windows/appicon.ico \
    --product-name "Keep Downloader" --file-description "Keep Downloader" \
    --product-version "$version" --file-version "$version" \
    --copyright "Copyright 2026 keep-downloader contributors" \
    --original-filename keep-downloader.exe)
  export CGO_ENABLED=0
  build "$files/keep-downloader.exe" -tags production -ldflags "$ldflags -H windowsgui"
  rm -f "$syso"
  "$root/scripts/tools.sh" "$target" "$files" "$files/licenses" >/dev/null
  cp "$root/LICENSE" "$root/NOTICE" "$files/"

  # 安装与卸载都按这份清单逐个处理文件, 卸载时不会删到用户放进安装目录的其它东西。
  local install="$stage/install.nsh" uninstall="$stage/uninstall.nsh" rel dir
  : >"$install"
  : >"$uninstall"
  while IFS= read -r rel; do
    dir="$(dirname "$rel")"
    if [[ "$dir" == . ]]; then
      echo "SetOutPath \"\$INSTDIR\"" >>"$install"
    else
      echo "SetOutPath \"\$INSTDIR\\${dir//\//\\}\"" >>"$install"
    fi
    echo "File \"$files/$rel\"" >>"$install"
    echo "Delete \"\$INSTDIR\\${rel//\//\\}\"" >>"$uninstall"
  done < <(cd "$files" && find . -type f | sed 's|^\./||' | sort)
  while IFS= read -r rel; do
    echo "RMDir \"\$INSTDIR\\${rel//\//\\}\"" >>"$uninstall"
  done < <(cd "$files" && find . -mindepth 1 -type d | sed 's|^\./||' | sort -r)

  local out="$dist/keep-downloader-$version-windows-setup.exe"
  makensis -V2 -INPUTCHARSET UTF8 \
    "-DVERSION=$version" "-DICON=$root/packaging/windows/appicon.ico" \
    "-DINSTALL=$install" "-DUNINSTALL=$uninstall" \
    "-DSIZE_KB=$(du -sk "$files" | cut -f1)" "-DOUT=$out" \
    "$root/packaging/windows/installer.nsi"
  echo "$out"
}

package_linux() {
  local name="keep-downloader-$version-linux-amd64"
  local dir="$stage/$name"
  mkdir -p "$dir"
  export CGO_ENABLED=1
  build "$dir/keep-downloader" -tags production,webkit2_41 -ldflags "$ldflags"
  "$root/scripts/tools.sh" "$target" "$dir" "$dir/licenses" >/dev/null
  cp "$root/LICENSE" "$root/NOTICE" "$root/README.md" "$dir/"
  local tgz="$dist/$name.tar.gz"
  # 归档里不记录本机的用户名与用户组。
  tar -C "$stage" --owner=0 --group=0 --numeric-owner -czf "$tgz" "$name"
  echo "$tgz"

  # deb: 程序与附带的工具放在 /usr/lib/keep-downloader, /usr/bin 里是指向它的链接
  # (程序按解析链接后的位置找附带的工具)。
  local deb="$stage/deb"
  local lib="$deb/usr/lib/keep-downloader" doc="$deb/usr/share/doc/keep-downloader"
  install -d "$deb/DEBIAN" "$lib" "$deb/usr/bin" "$deb/usr/share/applications" \
    "$deb/usr/share/icons/hicolor/512x512/apps" "$doc"
  cp "$dir/keep-downloader" "$dir/yt-dlp" "$dir/ffmpeg" "$dir/deno" "$lib/"
  ln -s ../lib/keep-downloader/keep-downloader "$deb/usr/bin/keep-downloader"
  install -m 644 "$root/packaging/linux/keep-downloader.desktop" "$deb/usr/share/applications/"
  install -m 644 "$root/packaging/linux/keep-downloader.png" "$deb/usr/share/icons/hicolor/512x512/apps/"
  cp -r "$dir/licenses" "$dir/LICENSE" "$dir/NOTICE" "$doc/"
  cat >"$deb/DEBIAN/control" <<CONTROL
Package: keep-downloader
Version: $version
Architecture: amd64
Maintainer: keep-downloader contributors <https://github.com/unijogger/keep-downloader/issues>
Installed-Size: $(du -sk "$deb/usr" | cut -f1)
Depends: libgtk-3-0 | libgtk-3-0t64, libwebkit2gtk-4.1-0
Section: web
Priority: optional
Homepage: https://github.com/unijogger/keep-downloader
Description: Video, audio and article downloader
 Keep Downloader lists the videos, audio and articles you play or open in
 your browser, and saves the ones you pick to your computer. It works as a
 local proxy and bundles yt-dlp, ffmpeg and deno.
CONTROL
  local out="$dist/keep-downloader_${version}_amd64.deb"
  dpkg-deb --root-owner-group -Zxz --build "$deb" "$out" >/dev/null
  echo "$out"
}

case "$target" in
  darwin/arm64 | darwin/amd64) package_macos ;;
  windows/amd64) package_windows ;;
  linux/amd64) package_linux ;;
  *)
    echo "不支持的目标: $target (可选 darwin/arm64、darwin/amd64、windows/amd64、linux/amd64)" >&2
    exit 2
    ;;
esac
