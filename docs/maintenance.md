# 维护记录

> 本文记录各来源已知的接口变化、排查方法和兼容处理。代码结构见 [design.md](design.md)。

各平台的接口都没有公开约定，客户端或网页一升级就可能变。修适配器时先看日志和诊断文件，确认是哪一环变了，再改字段映射；不要凭记忆改。

## 1. 日志与诊断文件

插件模式下，适配器的日志写到标准错误，由宿主转进自己的日志；标准输出只用于握手。几处容易变的环节另外把最近一次的原始数据写进数据目录下的 `diag/`，插件模式的数据目录就是宿主给的 `PROXY_PLUGIN_DATA_DIR`。

| 文件 | 写入时机 | 用途 |
|---|---|---|
| `hook_installed.txt` | 视频号页面里注入的脚本开始执行 | 证明脚本确实在客户端里运行了 |
| `last_wxfinder.js`、`last_wxfinder_diag.txt` | 改写视频号页面脚本 | 看改写前的脚本和正则匹配情况 |
| `last_wxfinder_type2_hit.txt` | 收到评论接口的上报 | 证明评论通路走到了插件 |
| `last_objectdesc.json` | 收到视频元数据上报 | 核对标题、作者、视频地址、`decodeKey` 所在的层级 |
| `last_commentreq.json`、`last_commentres.json` | 收到评论接口的请求与响应 | 评论字段映射变化时先看这两份 |
| `last_linkedin_profile.html` | 打开 LinkedIn 个人主页，但没有解析出资料 | 对照收到的内容修解析；从站内点进的是流式格式，不是网页。含登录后的页面内容，只有本人可读，不要公开 |
| `invoke_trace.jsonl` | 页面每调用一种新的 `bridge.invoke` | 微信改了方法名或接口地址时，从这里直接看出新名字 |

**文字页面改版时先看 `[web]` 日志。** 「linkedin_profile 没有读出……可能是网站改版了」这样的一行，说明专门的适配器读不出、已由通用网页兜底，要修的是行首那个适配器。

**看诊断文件之前先核对修改时间。** 文件存在只说明某次运行写过它，不说明这一次也执行到了那里。

**LinkedIn 读到的内容少，先看 `[linkedin]` 日志。** 打开主页应有一行「列出……」，滚动时每取来一个栏目有一行「栏目……已读到……这次没有读的……」。没有「栏目」行，是没有滚动到，或者取栏目的接口换了地址（`linkedinComponent`）；「这次没有读的」里有该读的栏目，把方括号里的栏目名加进 `cardKinds`；「不属于列出的主页」，是顶部卡片没有读到，或者键的写法变了（`cardPrefix`）。现在的写法来自公开项目的抓取记录，其中没有技能与项目两个栏目，它们的键是推测的，认不出时靠标题。

## 2. 微信视频号

### 2.1 评论接口的演化

视频号网页暴露给页面的接口没有约定：接口名、响应结构、字段层级、调用入口都会随 PC 微信的版本变化。

- **第一版改写脚本里的函数体。** 用正则替换 `async finderGetCommentDetail(t){...}`，脚本一压缩或改版就失效。
- **现在劫持 `bridge.invoke`。** 拦截 `bridge.invoke('finderH5ExtTransfer', params, callback)`，不碰页面自己的代码。这是网页与微信客户端之间唯一稳定的通讯入口，跨版本最不容易变。
- **接口名和响应结构仍会变。** 2026 年 5 月前后，PC 微信把评论接口 `findergetcommentdetail` 拆成三个：`pc_findergetcommentlist` 只含评论，`pc_finderasyncgetcommentinfo` 给累计数，`pc_findergetbulletcomment` 给弹幕。响应里的 `data.object` 同时被拿掉，视频 id 改从请求的 `req_json.object_id` 取。请求用下划线命名，响应用驼峰命名，两边不要混用。

日志前缀 `【wx_video/comments】` 记录每次评论上报的命中情况、视频 id 的来源、评论条数，以及交给宿主补全时的结果。

### 2.2 LiteApp 本地渲染：页面注入入口消失

**脚本注入的前提是页面和脚本经过代理。** Windows 微信 4.2 上，账号配置启用 LiteApp 本地渲染（`featureSwitch.handleFinder=true`）时，视频号改用本机的资源包，旧的 `channels.weixin.qq.com/web/pages/home`、`/web/pages/feed` 和 `res.wx.qq.com/.../virtual_svg-icons-register.publish*.js` 不再请求。插件对页面和脚本的改写因此无从执行，元数据上报与 `hook_installed.txt` 也都不会出现。

这时视频流仍然经过代理，宿主仍会收到 `videoPlayed`。**看到视频流只能说明播放流量经过代理，不能说明元数据读取正常。** 没有标题、作者、视频地址和 `decodeKey`，就不会生成可以下载的视频条目。

两种配置的对照：

| 检查项 | `handleFinder=true` | 改为 `false`，重启微信后重新进入视频号 |
|---|---|---|
| 页面与脚本 | 播放时没有旧页面和脚本的请求 | `/web/pages/home` 与 `virtual_svg-icons-register.publish*.js` 重新经过代理 |
| 注入 | `hook_installed.txt`、`last_objectdesc.json` 没有更新 | 两个文件都更新，拿到视频地址与 `decodeKey` |
| 条目 | 只有 `videoPlayed` | 恢复 `newResources`，播放的视频出现在条目列表里 |

微信版本号和界面改版时间都不能单独判断是否受影响：同一版本下，不同账号的配置也可能不同，要看当前账号实际走的是哪个入口。

**再次遇到时按这个顺序查：**

1. 确认系统代理指向本程序、视频号适配器已启用，然后实际播放一条视频。
2. 看微信是否请求了旧的页面和脚本，再依次看 `hook_installed.txt`、`last_objectdesc.json`、`newResources`。只有 `videoPlayed`、没有旧页面请求，就是本节的情况。
3. 对照这次测试的时间看 `diag/` 里各文件的修改时间。用命令行下载公开页面时正则能匹配，不说明客户端加载并执行了这段脚本；正则匹配发生在改写阶段，`hook_installed.txt` 才是脚本执行的证据。
4. 看日志里 `【wx_video/liteapp】` 开头的记录：配置改过了但微信还没重启，还是文件因内容不合预期没有动、或者没改成。再检查当前账号的 `engineConfig.json` 和本地的 `pages/lite/feed.js` 等资源。路径、账号目录和资源版本号都会变，不要拿别的账号或旧版本的配置下结论。

**自动修改。** 配置文件在每个账号目录下的同一个位置，存放各账号的 `users` 目录因系统而异：

```text
Windows：%APPDATA%\Tencent\xwechat\radium\users\<账号目录>\xworker\liteapp\local\packages\<资源包>\engineConfig\<资源版本>\dist\engineConfig.json
macOS：~/Library/Containers/com.tencent.xinWeChat/Data/Documents/app_data/radium/users/<账号目录>/xworker/liteapp/local/packages/<资源包>/engineConfig/<资源版本>/dist/engineConfig.json
```

`<资源包>` 是 `packages` 下包含 `engineConfig` 的那个目录。程序在 Windows 与 macOS 上检查 `users` 下每个账号、每个资源版本的这份文件，把 `featureSwitch.handleFinder` 从 `true` 改成 `false`，其余配置不动，包括独立的 `handleFinderLive`。代码在 [internal/wxlite](../internal/wxlite)。Linux 上不检查。

- **何时检查。** 独立程序在代理开始监听后检查一次，之后每次开启代理时再查一次；插件在与宿主握手完成后检查一次。都在后台进行，不耽误启动和握手。
- **改什么。** 只在原文里把 `"handleFinder": true` 这一处的 `true` 换成 `false`，其余字节不动；带 UTF-8 BOM 的文件去掉 BOM 再解析，写回时保留。下面几种情况都不改，只记日志：JSON 解析失败；没有 `featureSwitch`；`handleFinder` 缺失或不是布尔值；原文里这种写法不是恰好一处；改完重新解析，与原内容的差别不只这一个值。已经是 `false` 的是正常情况，不改也不备份。
- **怎么写。** 先确认原文件能写，再写同一目录下的临时文件、改名替换原文件，保留原文件的权限。文件只读或被占用时报告失败，原文件保持原样，不留下临时文件。
- **macOS。** 在 macOS 12 上的微信 4.2.1 里核实过：登录后上面的 macOS 路径下有这份文件（例如资源包 `ilinkres_uzhblidb`、资源版本 `18`），`handleFinder` 与 `handleFinderLive` 都是 `true`，文件属于当前用户，没有 BOM，`users` 以下的结构与 Windows 相同。Mac 微信运行在沙盒里，这些文件在它的容器目录中。**在 Mac 上把 `handleFinder` 改为 `false` 后，视频号是否回到经过代理的网页通路，尚未实测**；本节前面的现象与对照都来自 Windows 微信。
- **macOS 的授权窗口。** macOS 14 及更新的系统上，程序第一次写入其它程序的数据目录时，系统可能弹出「访问其他 App 的数据」的授权窗口。用户不允许时访问被拒绝，按没改成处理：独立程序在侧栏说明原因，插件只记日志。被系统拒绝的访问一般报 `operation not permitted`（EPERM），这时侧栏的原因写作「系统不允许访问，可能是没有允许本程序访问其他 App 的数据」；普通的权限不足仍写作「没有访问权限，或文件正被占用」。`users` 目录本身没有权限读时，同样按没改成处理，不当作没有找到配置文件。
- **备份。** 改之前把原文件复制到数据目录的 `wechat-backup/` 下，按它在 `users` 下的相对路径存放。同一文件已有备份时不覆盖，留下最早的原件。备份不成就不改。插件的数据目录是宿主给的 `PROXY_PLUGIN_DATA_DIR`。
- **改后要重启微信。** 微信启动时读取这份配置，改了文件要重启微信才生效。独立程序在侧栏的代理开关下面提示「已修改微信设置，重启微信后视频号才能捕获」，这行留到用户关掉或程序退出；没改成时说明原因，请用户退出微信后重新开启代理，之后改成了就换成重启的提示。插件没有给宿主界面发提示的通道，结果只记日志，经标准错误进宿主的日志。
- **日志。** 前缀 `【wx_video/liteapp】`。找到配置文件或有没改成的时先记一行概况：检查了几个、改了几个、几个没改成、几个因内容不合预期没有动；再逐个记下文件路径、备份位置或原因。一个配置文件都没有、`users` 目录也读得出来时不记。
- **微信重新下发配置。** 微信更新或重新下发配置后，可能把这个值写回 `true`，也可能多出新的资源版本目录。下次检查时会再改，改后同样要重启微信。
- **回退。** 退出微信，把 `wechat-backup/` 下对应的文件复制回原来的位置，再启动微信。程序没有关掉这项检查的设置，下次启动或开启代理时仍会把它改成 `false`。

改完重启微信后，保持本程序运行，重新进入视频号，确认页面请求、`hook_installed.txt`、元数据和条目都恢复。

**这个办法依赖微信仍然保留旧的网页通路。** 程序只是让视频号回到经过代理的网页，没有适配 LiteApp 本地渲染。如果微信彻底移除旧通路：

- 先分清是页面和脚本不再加载，还是视频流也不再经过代理，两者不是同一层的问题。
- 插件只能处理经过代理的响应，本地资源包不经过代理。更新域名、脚本文件名或 `get media()` 的正则都不能让注入恢复执行；把视频流直接当作普通视频报出，也补不回元数据和解密参数。
- 只能另行设计新的读取通道，例如读取本地资源或客户端运行时，再接入现有的元数据与下载流程。新方案要验证元数据与视频的对应、解密、去重和条目显示，评论另行验证，不能只凭看到视频请求就算恢复。

**外部交叉证据：** [res-downloader #412](https://github.com/putyy/res-downloader/issues/412) 在 2026-11-07 说明了本地资源加载使页面注入失效；[wx_channels_download #604](https://github.com/ltaoo/wx_channels_download/issues/604) 记录了同版本不同账号的入口差异和 `handleFinder=false` 的复测；[PR #611](https://github.com/ltaoo/wx_channels_download/pull/611) 包含 LiteApp 适配与回退说明。本节结论以上面的对照测试为准，其他项目的实现不等于本项目已经具备的能力。

## 3. YouTube

YouTube 的视频流不能直接重放下载，一律交给 yt-dlp。

- **为什么不能重放。** 网页端现在使用 SABR 流，用 POST 和 UMP 协议传输，直接 GET 只能拿回几十字节；渐进式的 `itag 18` 地址对网页端返回 403；视频和音频是分开的两条轨道，需要 ffmpeg 合并。yt-dlp 处理了这些细节。发布文件附带的 yt-dlp 只是起点：第一次用到时复制进数据目录，之后每天检查一次更新，见 [design.md](design.md) 第 1 节。
- **只报已播放的视频。** 视频流 `*.googlevideo.com/videoplayback` 经过代理时，用地址里的 `id` 参数匹配已缓存的播放器元数据，再报出条目。用户真正播放过的视频才会出现。
- **登录状态。** 数据中心或代理出口的 IP 会触发 YouTube 的人机验证，yt-dlp 必须带登录后的 cookie。浏览器的 cookie 已加密，yt-dlp 读不出来，所以适配器从发往 `youtube.com` 的请求头里取 cookie，写成数据目录下的 `youtube_cookies.txt`。请求头里有 `__Secure-3PSID`、`LOGIN_INFO` 或 `SAPISID` 才算登录状态。**cookie 只写本地文件，不进条目，也不交给宿主。** 前提是用户在经过本程序代理的浏览器里登录过 YouTube。
- **网络。** `googlevideo.com`、`ytimg.com`、`ggpht.com` 在国内会被 DNS 污染，所以 YouTube 下载总是走宿主配置的上游代理，与浏览器播放走同一条路，不受 `download_proxy` 设置影响。封面、头像等由通用下载器下载的文件也一样：`fetch.ProxyFor` 对 `googlevideo.com`、`ytimg.com`、`ggpht.com`、`youtube.com`、`googleusercontent.com` 及其子域总是用上游代理。用户在设置里关掉上游代理后，外壳交给 `fetch` 的地址为空，这些下载都会直连；YouTube 下载失败、日志里是连接超时或 DNS 错误时，先看上游代理是不是关掉了。
- **JS 运行时。** yt-dlp 解 n 签名要用 deno。发布文件附带 deno，程序用 `--js-runtimes` 把它交给 yt-dlp；数据目录的 `bin/` 下另放一个 deno 时优先用那个。缺少 deno 时常见的报错是 `No video formats found`，从源代码运行时要自己装 deno。

**元数据来源。** YouTube 网页是单页应用，三处元数据来源覆盖的范围不同：

| 经过代理的请求 | 出现时机 | 拿到的内容 |
|---|---|---|
| `/youtubei/v1/player` | 站内点击视频和整页加载都有 | 标题、简介、作者名、时长、封面、视频流 `id`；没有头像和点赞数 |
| 观看页 HTML 里的 `ytInitialData` | 只在整页加载时有，即直接打开链接或刷新 | 频道头像、`@` 用户名、点赞数 |
| `/youtubei/v1/next` | 播放后滚动到评论区 | 评论和评论总数；没有头像和点赞数 |

**站内点击打开的视频没有头像和点赞数，这是数据来源的限制，不是缺陷。** `ytInitialData` 不会随站内跳转重新下发，`/youtubei/v1/next` 里也没有这些字段。直接打开链接或刷新页面后，头像和点赞数才能取到；视频文件和评论不受影响。

**评论的时序。** `/youtubei/v1/next` 常在条目报出之前就到了，而且响应里不带视频 id。适配器按最近一次播放的视频归属评论，交给宿主的 `EnrichBySession`；宿主先暂存，等条目报出后再补上。

## 4. 附带的工具

发布文件附带的 yt-dlp、ffmpeg、deno 由 [third_party/tools.lock](../third_party/tools.lock) 固定版本，每行写明一个文件的下载地址与 SHA-256。打包时 `scripts/tools.sh` 逐个下载并核对，不符就停下。版本不会自动跟进上游，需要维护者定期更换。

**什么时候换。** yt-dlp 在用户那里会自我更新，附带的版本只影响第一次使用和断网的情况，每次发版前换成最新版即可。ffmpeg 只用来合并音视频，以及在用户打开「HEVC 转为 H.264」时转码，没有问题不必追新版。deno 在 yt-dlp 提高版本要求时再换，yt-dlp 的更新说明会写明。

**更换步骤：**

1. 选定新版本，取得每个系统的文件地址。地址必须指向固定版本：yt-dlp 与 deno 用版本标签下的文件；Windows 的 ffmpeg 用 gyan.dev 在 GitHub 上按版本号发布的 essentials 构建；macOS 的 ffmpeg 用 Martin Riedl 带时间戳与版本号的下载地址；Linux 的 ffmpeg 用 FFmpeg-Builds 的月末构建，该项目只长期保留月末构建，日常构建过几周就会删除。
2. 核对 SHA-256。上游提供校验和时，用上游的值核对自己下载的文件：yt-dlp 的 `SHA2-256SUMS`、deno 的 `.sha256sum`、Martin Riedl 的 `.sha256`、FFmpeg-Builds 的 `checksums.sha256`、gyan.dev 在 GitHub 资产上标注的 digest。
3. 改 `tools.lock` 里对应的行，许可证文件的地址一并换成新版本的标签。
4. 同步改 [third_party/THIRD-PARTY-NOTICES.txt](../third_party/THIRD-PARTY-NOTICES.txt) 里的版本与来源。
5. 提交到一个分支并开拉取请求，release 工作流会在各系统上把安装包与插件包都打一遍。确认都成功后，下载工作流的产物，看一眼包里的文件。

改动 `tools.lock` 或 `THIRD-PARTY-NOTICES.txt` 会改变插件包 `plugin.json` 里的工具标识 `tools`。已安装的插件下次更新时看到标识不同，会下载完整的插件包，而不是只装更新文件。

**换 ffmpeg 构建时先看配置。** 构建信息里有 `--enable-nonfree` 的不能再分发，比如 Martin Riedl 的 Linux 构建，所以 Linux 改用 FFmpeg-Builds。Apple 芯片要求程序至少带临时签名，没有签名的 arm64 构建根本无法运行。

**上游删了文件时**，打包会因下载失败而停下。这时按上面的步骤换成仍然可以下载的版本，不要改成 `latest` 之类会变的地址。
