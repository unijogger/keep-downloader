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
| 其它网站（仅独立程序） | 网页里的图片、视频、音频、m3u8 播放列表，以及 PDF、Word、Excel、PowerPoint 文档 |

评论、计数与歌词只在插件模式下交给宿主，独立程序不保存。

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
- **Linux：** Debian 与 Ubuntu 上运行 `sudo apt install ./keep-downloader_<版本>_amd64.deb`，所需的 GTK 与 WebKitGTK 会一并装上，之后在应用菜单里打开 Keep Downloader。其它发行版解压 tar.gz，运行其中的 `keep-downloader`，需要 glibc 2.35 或更新，并先装好 GTK 3 与 WebKitGTK 4.1（包名因发行版而异，如 Fedora 上是 `webkit2gtk4.1`）。自动设置系统代理只支持 GNOME 及沿用其设置的桌面，其它桌面上程序会提示你手动把系统的 HTTP 与 HTTPS 代理设为程序的地址（默认 `127.0.0.1:8866`）。安装证书要用到 `certutil`，Debian 与 Ubuntu 上装 `libnss3-tools` 包。证书装进 Chrome 与 Chromium 使用的证书库 `~/.pki/nssdb`，程序判断证书是否已被信任时也看这个证书库。Firefox 要在它自己的证书设置里导入数据目录下的 `ca.crt`。curl 等命令行程序读系统的证书文件，需要时自己导入：Debian 与 Ubuntu 上把 `ca.crt` 复制到 `/usr/local/share/ca-certificates/`，再运行 `sudo update-ca-certificates`。

### 使用

第一次打开程序时，它把根证书交给系统信任，系统会请你确认：macOS 上输入登录密码，Windows 上点「是」。读取 HTTPS 页面的内容必须有这张证书。证书在你的电脑上生成，私钥只存在本机，不随程序分发。当时取消了也没关系，点「开启代理」时程序会再请你确认一次。

1. **开启代理。** 点左上角的「开启代理」，程序把系统代理指向自己，macOS 可能要求输入管理员密码。开启期间那里亮着绿灯，旁边显示已经开启了多久。如果系统代理正被别的程序使用，比如上网用的代理，程序会先问你；同意接管后，原来的代理成为上游代理，网络照常经由它。
2. **打开想下载的内容。** 在浏览器或其它应用里照常浏览，能下载的内容出现在「可下载」里，网页里的图片出现在「素材」里。

**Windows 与 macOS 上的微信视频号。** 微信的一项设置（LiteApp 本地渲染）开着时，视频号改用电脑上的本地资源显示，不经过代理，视频号的视频就列不出来。程序启动时和每次开启代理时检查这项设置，需要时把它关掉，改之前把原文件备份到数据目录的 `wechat-backup/` 里。改过后侧栏提示「已修改微信设置，重启微信后视频号才能捕获」，重启微信即可；没能修改时侧栏写明原因，退出微信后重新开启代理就会再试。macOS 14 或更新的系统上第一次修改时，系统可能弹出窗口，询问是否允许 Keep Downloader 访问其他 App 的数据；不允许就改不了，侧栏同样写明原因。在 Mac 上关掉这项设置后视频号能否列出，还没有实际验证过。Linux 上不做这项检查。

上表以外的网站，打开的网页会用 [Readability](https://github.com/mozilla/readability) 提取正文：这是 Mozilla 的正文提取方法，Firefox 的阅读模式用的就是它。导航、广告和页脚去掉后列出；下载时存下的是排好版的正文，图片一并存到本地。提取不出正文的页面不列出，比如首页、列表页，以及正文在页面打开后才由脚本生成的网页，代理看到的只是这类网页的空壳。结构不像文章、因此没有列出的网页，可以打开列表上方的「网页宽松」再试：2 KB 以上的网页都会提取正文，条目会变多。这个开关会被记住。

这些网站的网页里的视频、音频、m3u8 播放列表和 PDF、Word、Excel、PowerPoint 文档也列在「可下载」里。m3u8 存下的是播放列表，可以交给播放器或 ffmpeg。

左侧的「素材」列出浏览过的网页里的图片，包括上表中各个网站的。点图片放大，按 Esc 关闭；勾选几张可以一起下载，存下的就是浏览时看到的那张。左侧可以按图片所在的网站筛选，上方可以按长边的尺寸筛选，默认只列出 200 px 以上的，图标和小头像不显示。「可下载」与「素材」各保留最近的 1000 条，分开清空。

在「可下载」里，左侧可以按文章、视频、音频、图集、文档筛选，也可以按来源筛选；顶部可以按标题、作者、来源或链接搜索。「看过的」只列出你真正播放或打开过的，「没看过」只列出页面预加载、你还没打开的，「全部」两者都有，并在每条上标出看没看过。列表右上方可以按时间、名称、大小、类型或来源排序。每条下面写着类型、扩展名、来源、大小和列出的时刻，指针停在时刻上显示完整日期；指针停在标题上显示完整地址，右边的链接按钮把它复制到剪贴板。刚在视频号里浏览的图集移到最前面，标着「刚浏览」。点「下载」，文件存到设置里的下载位置，默认是「下载」文件夹下的 `keep-downloader`；下载完成后可以直接「打开」，或点「所在位置」在文件夹里找到它。

想一次下载多条时，勾选条目前面的方框，再点列表上方的「下载 N 条」。按住 Shift 勾选可以连选一段，⌘A（Windows 和 Linux 上是 Ctrl+A）选中列表里所有还没下载的。开始后会提示开始了几条、跳过了几条已下载或正在下载的。程序同时下载三条，其余的显示「排队中」，按列表里的先后开始。

视频、音频、图片和文档存为文件，YouTube 与哔哩哔哩视频的字幕存成旁边的 `.srt`，播放器一般会自动加载同名的字幕。文章存为 `.html`，图片放在同名的 `_files` 文件夹里。

左侧的「已下载」列出下载过的内容和各自的大小，文章的大小连图片一起算。列表按今天、昨天、过去 7 天、过去 30 天和月份分组，可以按类型和来源筛选，按标题、作者、来源或链接搜索，点表头按名称、来源、作者、时长、大小或下载时间排序。双击一行打开文件；指针移到一行上时，还可以显示所在位置，或打开原网页。在文件夹里删掉、移走或改名的文件不再列出；换了下载位置后，以前下载的仍然列出。

左下角的「设置」里可以选择界面语言，更改下载位置、视频号画质，填写上游代理，改动立即生效。界面有简体中文与英文两种，默认跟随系统：系统语言是中文时用中文，其它语言用英文。「专用插件」列出上表中有专门插件的网站及各自能下载的内容；「关于」里有版本号、项目主页与数据目录。

设置里还有下面这些项：

- **启动时开启代理。** 打开后，程序启动时自动开启代理。根证书还没被信任、或系统代理正被别的程序使用时，程序不自动开启，也不弹出询问，只在侧栏的开关下面写明原因，等你自己点「开启代理」。
- **文件名。** 默认取标题的前 80 个字，可以改短或改长，也可以在后面加上下载时间，如 `_20260601093000`。
- **下载字幕。** 默认打开，下载 YouTube 与哔哩哔哩的视频时一并下载字幕。YouTube 下载原语言的自动字幕和简体中文字幕；YouTube 限制请求时字幕可能缺少，视频照常下载。哔哩哔哩的字幕要在浏览器里登录后才有。不想要旁边的 `.srt` 文件时关掉它。
- **HEVC 转为 H.264。** 有的视频是 HEVC（H.265）编码，一些播放器和浏览器放不了。打开后，下载的视频不是 H.264、VP8、VP9 编码时，程序用 ffmpeg 把它转成 H.264，列表里显示「转码中」，可能要几分钟。
- **分段数、浏览器标识、请求头。** 下载时默认把文件分 4 段同时下载，并重放打开内容时记录下的请求头。某个网站拒绝分段下载或某些请求头时，可以减少分段数，或在「请求头」里填逗号分隔的名单，如 `User-Agent,Referer,Cookie`，程序就只发名单里的请求头。
- **上游代理的「启用」。** 取消勾选后不再经过上游代理，地址留着下次再用。在空着的地址里填上代理、或接管别的程序的代理时，会自动勾上。
- **监听地址与端口。** 默认是 `127.0.0.1` 与 `8866`，只有本机能用这个代理。监听地址改成 `0.0.0.0` 后，同一局域网里的手机、平板也可以把代理设为这台电脑的局域网地址加端口；这些设备要读 HTTPS 内容，也得安装并信任数据目录下的 `ca.crt`。局域网里的任何设备都能用这个代理，只在你信任的网络里这样设置；界面仍然只有本机能打开。这两项要重启程序才生效。

关闭窗口就退出程序；还有下载没完成时，程序会先问你。关闭代理或退出程序时，系统代理恢复原样。如果系统代理在这期间已被其它程序改过，就不去动它。程序异常退出时，下次启动会先把系统代理恢复。

### 解密 HTTPS

开启代理后，程序在本机解密所有网站的 HTTPS 连接（443 端口），这样才读得到任意网页的内容。解密只在你的电脑上进行，内容不发往别处；关闭代理后，网络不再经过程序。其它端口上的连接原样转发。

浏览器使用系统的证书库，装好根证书后照常工作。自带证书库或固定了证书的程序，例如没有导入证书的 Firefox、一些命令行工具和客户端，在代理开启期间连不上 HTTPS 网站，关闭代理即恢复，也可以在解密规则里排除它们访问的网站。

「设置」的「解密 HTTPS」一组里可以指定解密哪些网站。每行一条：`*` 表示全部，`example.com` 只匹配它自己，`*.example.com` 匹配它和所有子域，前面加 `!` 表示不解密，`#` 开头的是注释；后面的行覆盖前面的，没有规则匹配的网站不解密。例如下面的规则解密全部网站，但不解密 `bank.example` 和它的子域：

```
*
!*.bank.example
```

不解密的网站原样转发，它们的内容不会列出。规则改完立即生效；写错时会指出第几行，「恢复默认」改回 `*`。

### 附带的工具

YouTube 与哔哩哔哩的视频要借助三个外部程序下载，安装包里都已附带，放在程序本身旁边：

| 程序 | 用途 |
|---|---|
| [yt-dlp](https://github.com/yt-dlp/yt-dlp) | 下载 YouTube 与哔哩哔哩的视频和字幕 |
| [ffmpeg](https://ffmpeg.org/) | 把分开下载的视频轨和音轨合并成一个文件；打开「HEVC 转为 H.264」时也用它转码 |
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

在支持 `.proxyplugin` 格式的程序里从文件安装，选中插件包并确认即可。插件包与独立程序用的是同一套适配器，只是不带代理、证书和界面，这些由装载它的程序提供。装载它的程序在设置里给了 ffmpeg 路径时，插件用那一个，否则用附带的。上游代理、视频号画质、浏览器标识、请求头与分段数也取装载它的程序的设置，没有给出的按默认值。

Windows 与 macOS 上的插件启动时也会检查上文所说的微信设置并在需要时关掉，备份放在装载它的程序给插件的数据目录里，结果写进那个程序的日志，改过后同样要重启微信。

安装后，插件每天最多检查一次新版本，并用发布页的 `SHA256SUMS` 校验下载的文件。附带的工具很少变，所以插件平时只下载约 4 MB 的 `keep-downloader-plugin-update-<版本>-<系统>-<架构>.zip`，它只含插件程序；附带的工具换了版本时，才下载完整的插件包。新版本准备好后放在插件的数据目录里，装载它的程序下次启动插件时换上；正在使用的插件不会因为更新而中途重启。更新文件只供插件自己使用，不要手动下载安装。接口协议见 [docs/plugin-protocol.md](docs/plugin-protocol.md)。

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
