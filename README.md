# keep-downloader · 媒体下载器

本项目 fork 自 [res-downloader](https://github.com/putyy/res-downloader)，已大幅改写：拆成按来源划分的适配器，增加了多个来源，并可以作为插件包装入其它程序。

## 支持的来源

| 来源 | 保存的内容 |
|---|---|
| 微信视频号 | 视频、图集，以及点开评论区时看到的评论与计数 |
| 微信公众号 | 文章正文与图片，阅读数与评论 |
| 抖音 | 播放过的视频 |
| 哔哩哔哩 | 播放过的视频与评论 |
| 小红书 | 打开过的图文笔记与视频笔记，以及评论 |
| YouTube | 播放过的视频、字幕与评论 |
| 知乎 | 打开过的回答与专栏文章 |
| LinkedIn | 打开过的个人主页中可从页面响应读取的简介、工作经历、教育经历与技能 |
| 网易云音乐 | 播放过的歌曲、歌词与 MV |
| 其它网站 | 打开过的网页，用 Readability 提取正文后保存 |

只保存你自己正在看、正在听的内容，不批量抓取，也不绕过付费或权限限制。各平台的接口没有公开约定，随时可能变化，某个来源失效时请提交 issue。

## 独立程序

Keep Downloader 是一个桌面应用。开启代理后，你在浏览器和其它应用里打开的内容，能下载的会列在窗口里，你挑想要的下载到电脑上。

### 安装

在[发布页](https://github.com/unijogger/keep-downloader/releases)下载对应系统的安装包：

| 系统 | 文件 |
|---|---|
| Windows 10、11 | `keep-downloader-<版本>-windows-setup.exe` |
| macOS 12 或更新，Apple 芯片 | `keep-downloader-<版本>-macos-apple-silicon.dmg` |
| macOS 12 或更新，Intel 处理器 | `keep-downloader-<版本>-macos-intel.dmg` |
| Debian 12、Ubuntu 22.04 或更新 | `keep-downloader_<版本>_amd64.deb` |
| 其它 Linux 发行版 | `keep-downloader-<版本>-linux-amd64.tar.gz` |

Mac 用的是哪种芯片，在苹果菜单的「关于本机」里看：写「芯片 Apple M…」的是 Apple 芯片，写「处理器 … Intel …」的是 Intel。

安装包是完整的，除程序本身外还附带 yt-dlp、ffmpeg 与 deno，不用另外安装，因此有 100 到 150 MB。各工具的用途见下文[附带的工具](#附带的工具)。

- **Windows：** 运行安装程序，安装界面按 Windows 的显示语言用中文或英文。程序装给当前用户，放在 `%LocalAppData%\Programs\Keep Downloader`，不需要管理员权限，开始菜单里有快捷方式；安装完成页上可以选择是否在桌面上也建一个，默认勾选。安装程序没有代码签名，Windows 可能弹出 SmartScreen 提示，点「更多信息」，再点「仍要运行」。窗口要用到系统的 WebView2，Windows 10 与 11 一般已经带有；没有时，第一次打开程序会提示下载安装。
- **macOS：** 打开 dmg，把 Keep Downloader 拖到窗口右边的 Applications（「应用程序」文件夹）上。程序没有经过苹果公证，第一次打开会被系统拦下：到「系统设置 → 隐私与安全性」，在页面下方点「仍要打开」。macOS 14 及更早的系统也可以在访达里按住 Control 点按程序，选「打开」。只需放行一次。
- **Linux：** Debian 与 Ubuntu 上运行 `sudo apt install ./keep-downloader_<版本>_amd64.deb`，所需的 GTK 与 WebKitGTK 会一并装上，之后在应用菜单里打开 Keep Downloader。其它发行版解压 tar.gz，运行其中的 `keep-downloader`，需要 glibc 2.35 或更新，并先装好 GTK 3 与 WebKitGTK 4.1（包名因发行版而异，如 Fedora 上是 `webkit2gtk4.1`）。自动设置系统代理只支持 GNOME 及沿用其设置的桌面，其它桌面上程序会提示你手动把系统的 HTTP 与 HTTPS 代理设为程序的地址（默认 `127.0.0.1:8866`）。安装证书要用到 `certutil`，Debian 与 Ubuntu 上装 `libnss3-tools` 包。证书装进 Chrome 与 Chromium 使用的证书库，Firefox 要在它自己的证书设置里导入数据目录下的 `ca.crt`。

### 使用

第一次打开程序时，它把根证书交给系统信任，系统会请你确认：macOS 上输入登录密码，Windows 上点「是」。读取 HTTPS 页面的内容必须有这张证书。证书在你的电脑上生成，私钥只存在本机，不随程序分发。当时取消了也没关系，点「开启代理」时程序会再请你确认一次。

1. **开启代理。** 点左上角的「开启代理」，程序把系统代理指向自己，macOS 可能要求输入管理员密码。开启期间那里亮着绿灯，旁边显示已经开启了多久。如果系统代理正被别的程序使用，比如上网用的代理，程序会先问你；同意接管后，原来的代理成为上游代理，网络照常经由它。
2. **打开想下载的内容。** 在浏览器或其它应用里照常浏览，能下载的内容出现在「可下载」里。

上表以外的网站，打开的网页会用 [Readability](https://github.com/mozilla/readability) 提取正文：这是 Mozilla 的正文提取方法，Firefox 的阅读模式用的就是它。导航、广告和页脚去掉后列出；下载时存下的是排好版的正文，图片一并存到本地。提取不出正文的页面不列出，比如首页、列表页，以及正文在页面打开后才由脚本生成的网页，代理看到的只是这类网页的空壳。

左侧可以按文章、视频、音频、图片、图集、文档筛选，也可以按来源筛选；顶部可以按标题、作者或来源搜索。「看过的」只列出你真正播放或打开过的，「全部」还包括页面预加载的内容。点「下载」，文件存到设置里的下载位置，默认是「下载」文件夹下的 `keep-downloader`；下载完成后可以直接「打开」，或点「所在位置」在文件夹里找到它。

想一次下载多条时，勾选条目前面的方框，再点列表上方的「下载 N 条」。按住 Shift 勾选可以连选一段，⌘A（Windows 和 Linux 上是 Ctrl+A）选中列表里所有还没下载的。程序同时下载三条，其余的显示「排队中」，按列表里的先后开始。

视频和音频存为文件，旁边有一个同名的 `.json`，记录标题、作者、链接、评论等信息。文章存为 `.html`，图片放在同名的 `_files` 文件夹里。

左侧的「已下载」列出下载位置里的内容，按今天、昨天、过去 7 天、过去 30 天和月份分组。可以按类型和来源筛选，按标题、作者或来源搜索，点表头按名称、来源、时长或下载时间排序。双击一行打开文件；指针移到一行上时，还可以显示所在位置，或打开原网页。这个列表是从各个文件旁边的 `.json` 读出来的：在文件夹里删掉或移走的文件，不会再列出；换了下载位置后，列出的是新位置里的内容。

左下角的「设置」里可以选择界面语言，更改下载位置、视频号画质，填写上游代理，改动立即生效。界面有简体中文与英文两种，默认跟随系统：系统语言是中文时用中文，其它语言用英文。「专用插件」列出上表中有专门插件的网站及各自能下载的内容；「关于」里有版本号、项目主页与数据目录。

关闭窗口就退出程序；还有下载没完成时，程序会先问你。关闭代理或退出程序时，系统代理恢复原样。如果系统代理在这期间已被其它程序改过，就不去动它。程序异常退出时，下次启动会先把系统代理恢复。

### 解密 HTTPS

开启代理后，程序在本机解密所有网站的 HTTPS 连接（443 端口），这样才读得到任意网页的内容。解密只在你的电脑上进行，内容不发往别处；关闭代理后，网络不再经过程序。其它端口上的连接原样转发。

浏览器使用系统的证书库，装好根证书后照常工作。自带证书库或固定了证书的程序，例如没有导入证书的 Firefox、一些命令行工具和客户端，在代理开启期间连不上 HTTPS 网站，关闭代理即恢复。

### 附带的工具

YouTube 与哔哩哔哩的视频要借助三个外部程序下载，安装包里都已附带，放在程序本身旁边：

| 程序 | 用途 |
|---|---|
| [yt-dlp](https://github.com/yt-dlp/yt-dlp) | 下载 YouTube 与哔哩哔哩的视频和字幕 |
| [ffmpeg](https://ffmpeg.org/) | 把分开下载的视频轨和音轨合并成一个文件 |
| [deno](https://deno.com/) | yt-dlp 解 YouTube 的签名时要运行网页里的 JavaScript |

**yt-dlp 会自动更新。** YouTube 经常改版，附带的版本过几周就可能失效。程序第一次用到 yt-dlp 时，把附带的这份复制进数据目录的 `bin/`，之后每天最多检查一次更新。附带的版本因此只是起点，断网时也能直接用。

想换成自己的版本时，把程序放进数据目录的 `bin/` 下即可，它比附带的优先。ffmpeg 还可以在设置文件里用 `ffmpeg_path` 指定。程序找 ffmpeg 与 deno 的顺序是：设置文件里的 `ffmpeg_path`（只对 ffmpeg 有效）、数据目录下的 `bin/`、程序所在的文件夹、系统的 `PATH`。

附带的程序各有自己的许可证，ffmpeg 为 GPLv3。版本、来源与源代码地址见 `licenses/THIRD-PARTY-NOTICES.txt`：Windows 上在安装目录里，macOS 上在应用包的 `Contents/Resources/` 下，deb 装在 `/usr/share/doc/keep-downloader/` 下，tar.gz 在解压出的文件夹里。

### 数据目录与卸载

设置、根证书、cookie 与 yt-dlp 都放在数据目录里，日志也写在这里的 `keep-downloader.log`。「设置」页的「关于」里可以直接打开它：

| 系统 | 数据目录 |
|---|---|
| Windows | `%AppData%\keep-downloader` |
| macOS | `~/Library/Application Support/keep-downloader` |
| Linux | `~/.config/keep-downloader` |

卸载程序：

- **Windows：** 在「设置 → 应用」里卸载 Keep Downloader。
- **macOS：** 把「应用程序」文件夹里的 Keep Downloader 移到废纸篓。
- **Linux：** 运行 `sudo apt remove keep-downloader`；tar.gz 版删掉解压出的文件夹即可。

卸载程序不会删除数据目录和保存下来的文件。不再使用时，删掉数据目录，再把根证书从系统里移除。证书名称是 `keep-downloader Local CA`：

- **Windows：** 运行 `certmgr.msc`，在「受信任的根证书颁发机构」下的「证书」里删除它。
- **macOS：** 打开「钥匙串访问」，在「登录」钥匙串里删除它。
- **Linux：** 运行 `certutil -d sql:$HOME/.pki/nssdb -D -n "keep-downloader Local CA"`。如果手动导入过系统证书库或 Firefox，也从那里删除。

## 插件包

插件包每个系统一个，与独立程序一样附带 yt-dlp、ffmpeg 与 deno，装好就能用，不需要再联网下载什么。在[发布页](https://github.com/unijogger/keep-downloader/releases)下载对应系统的插件包：

| 系统 | 文件 |
|---|---|
| Windows | `keep-downloader-<版本>-windows-amd64.proxyplugin` |
| macOS，Apple 芯片 | `keep-downloader-<版本>-darwin-arm64.proxyplugin` |
| macOS，Intel 处理器 | `keep-downloader-<版本>-darwin-amd64.proxyplugin` |
| Linux | `keep-downloader-<版本>-linux-amd64.proxyplugin` |

在支持 `.proxyplugin` 格式的程序里从文件安装，选中插件包并确认即可。插件包与独立程序用的是同一套适配器，只是不带代理、证书和界面，这些由装载它的程序提供。装载它的程序在设置里给了 ffmpeg 路径时，插件用那一个，否则用附带的。

安装后，插件会自动检查新版本，并用发布页的 `SHA256SUMS` 校验下载的文件。附带的工具很少变，所以插件平时只下载约 4 MB 的 `keep-downloader-plugin-update-<版本>-<系统>-<架构>.zip`，它只含插件程序；附带的工具换了版本时，才下载完整的插件包。更新文件只供插件自己使用，不要手动下载安装。接口协议见 [docs/plugin-protocol.md](docs/plugin-protocol.md)。

## 构建

需要 Go 1.25 或更新版本。程序窗口用 [Wails](https://wails.io/) 实现，带窗口编译时还需要：macOS 上装 Xcode 命令行工具；Linux 上装 C 编译器与 GTK 3、WebKitGTK 4.1 的开发包，Debian 与 Ubuntu 上是 `build-essential libgtk-3-dev libwebkit2gtk-4.1-dev`；Windows 上不需要别的。运行测试和不带窗口运行都不需要这些。

```bash
go test ./...                                   # 运行测试
go run ./cmd/keep-downloader                    # 不带窗口运行，在浏览器里打开 http://127.0.0.1:8866/ 操作
go run -tags production ./cmd/keep-downloader   # 带窗口运行；Linux 上标签写 production,webkit2_41
scripts/package-app.sh darwin/arm64             # 打一个系统的安装包，产物写入 dist/
scripts/package-plugin.sh                       # 打各系统的插件包，产物写入 dist/
```

安装包要在对应的系统上打：macOS 的在 macOS 上，Linux 的在 Linux 上，Windows 的在哪个系统上都行，但要装有 makensis。各目标的要求写在 `scripts/package-app.sh` 的开头。

打包时按 [third_party/tools.lock](third_party/tools.lock) 下载附带的 yt-dlp、ffmpeg、deno 与它们的许可证，逐个核对 SHA-256，所以需要联网。下载的文件缓存在 `.cache/tools/`，再次打包时不重复下载。更换这些工具的版本见 [docs/maintenance.md](docs/maintenance.md) 第 4 节。

正式版本号写在仓库根目录的 [VERSION](VERSION) 文件中。发布新版本时先更新并提交该文件，再给这个提交打上同版本的标签。例如 `VERSION` 为 `0.1.0` 时，运行 `git tag v0.1.0 && git push origin v0.1.0`。GitHub Actions 会运行测试，核对标签和 `VERSION`，在 macOS、Linux 上分别打出各系统的安装包与插件包，然后创建 Release。插件通过发布页检查更新。同一版本需要重发时，把标签移到新的提交并强制推送：`git tag -f v0.1.0 && git push -f origin v0.1.0`。各系统的包都打成功后，工作流会删掉原来的 Release，再用新打的包重建；打包失败时，原来的 Release 保持不变。

设计说明见 [docs/design.md](docs/design.md)。

## 许可证

[Apache License 2.0](LICENSE)。本项目包含源自 res-downloader 的代码，署名与改动说明见 [NOTICE](NOTICE)。

发布文件附带的 yt-dlp、ffmpeg、deno 是独立的程序，各按自己的许可证分发，ffmpeg 为 GPLv3。说明见 [third_party/THIRD-PARTY-NOTICES.txt](third_party/THIRD-PARTY-NOTICES.txt)，许可证全文在发布文件的 `licenses/` 文件夹里。
