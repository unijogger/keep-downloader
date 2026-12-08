; Keep Downloader 的 Windows 安装程序, 由 scripts/package-app.sh 调用 makensis 生成。
; 装给当前用户, 不需要管理员权限: 程序放在 %LOCALAPPDATA%\Programs\Keep Downloader,
; 在开始菜单建快捷方式, 桌面快捷方式由用户在完成页勾选 (默认勾上); 在「应用和功能」里登记卸载入口。
; 卸载只删除安装进去的文件; 设置、根证书与保存的文件都不动。
;
; makensis 需要以下定义 (-D):
;   VERSION    版本号 x.y.z
;   ICON       安装程序与卸载程序的图标
;   INSTALL    逐个安装各文件的语句所在的文件, 由打包脚本生成
;   UNINSTALL  逐个删除这些文件的语句所在的文件, 由打包脚本生成
;   SIZE_KB    安装后占用的空间 (KB)
;   OUT        生成的安装程序

Unicode true
SetCompressor /SOLID lzma
RequestExecutionLevel user
ManifestDPIAware true

!include "MUI2.nsh"
!include "LogicLib.nsh"

!define APP_NAME "Keep Downloader"
!define APP_EXE "keep-downloader.exe"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\KeepDownloader"

Name "${APP_NAME}"
OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\${APP_NAME}"
InstallDirRegKey HKCU "${UNINSTALL_KEY}" "InstallLocation"
BrandingText "${APP_NAME} ${VERSION}"

VIProductVersion "${VERSION}.0"
VIFileVersion "${VERSION}.0"
VIAddVersionKey /LANG=0 "ProductName" "${APP_NAME}"
VIAddVersionKey /LANG=0 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=0 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=0 "FileDescription" "${APP_NAME} Setup"
VIAddVersionKey /LANG=0 "LegalCopyright" "Copyright 2026 keep-downloader contributors"

!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_EXE}"
; 完成页的第二个勾选框借用「显示自述文件」的位置, 勾上时创建桌面快捷方式。静默安装不显示完成页, 不建。
!define MUI_FINISHPAGE_SHOWREADME ""
!define MUI_FINISHPAGE_SHOWREADME_TEXT "$(DesktopShortcut)"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION createDesktopShortcut

!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"

; pickLanguage 按 Windows 的显示语言选择安装界面的语言, 与程序界面的规则相同:
; 中文 (简体、繁体都算) 用简体中文, 其它语言用英文。只看主语言, 不看地区。
!macro pickLanguage
  System::Call 'kernel32::GetUserDefaultUILanguage() i .r0'
  IntOp $0 $0 & 0x3FF
  ${If} $0 = 0x04
    StrCpy $LANGUAGE ${LANG_SIMPCHINESE}
  ${Else}
    StrCpy $LANGUAGE ${LANG_ENGLISH}
  ${EndIf}
!macroend

Function .onInit
  !insertmacro pickLanguage
FunctionEnd

Function un.onInit
  !insertmacro pickLanguage
FunctionEnd

LangString DesktopShortcut ${LANG_ENGLISH} "Create a desktop shortcut"
LangString DesktopShortcut ${LANG_SIMPCHINESE} "创建桌面快捷方式"

Function createDesktopShortcut
  CreateShortcut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}"
FunctionEnd

; closeRunning 请正在运行的程序自己退出, 好让它恢复系统代理, 文件也才能被替换或删除。
; 程序没有运行时请求直接失败, 什么也不发生。用到 Windows 10 起自带的 curl。
!macro closeRunning
  nsExec::Exec '"$SYSDIR\curl.exe" -s -m 3 -X POST -H "X-Keep-Downloader: 1" -H "Content-Type: application/json" -d "{}" http://127.0.0.1:8866/api/quit'
  Pop $0
  ${If} $0 == 0
    Sleep 2500
  ${EndIf}
!macroend

Section "Install"
  !insertmacro closeRunning
  !include "${INSTALL}"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\uninstall.exe"

  CreateShortcut "$SMPROGRAMS\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}"

  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${APP_NAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "keep-downloader contributors"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\${APP_EXE}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "URLInfoAbout" "https://github.com/unijogger/keep-downloader"
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "EstimatedSize" ${SIZE_KB}
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  !insertmacro closeRunning
  !include "${UNINSTALL}"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"

  Delete "$SMPROGRAMS\${APP_NAME}.lnk"
  Delete "$DESKTOP\${APP_NAME}.lnk"
  DeleteRegKey HKCU "${UNINSTALL_KEY}"
SectionEnd
