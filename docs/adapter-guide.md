# 适配器开发指南

> 本文说明怎样为一个新网站写适配器：从找到数据，到写代码、测试，再到提交。适配器就是程序「设置」里「专用插件」列出的那些插件，每个对应一个来源。代码结构见 [design.md](design.md)，提交方式见 [CONTRIBUTING.md](../CONTRIBUTING.md)。

---

## 1. 适配器做什么

浏览器的请求与响应经过本机代理时，适配器从响应里认出用户正在看的内容，报出一条可以下载的条目。列表、下载、文件名和界面都由程序处理。

一次播放的经过：

1. 用户打开一个视频，网页向网站请求视频信息。
2. 代理用 `Matches` 问每个适配器要不要看这个请求。
3. 选中它的适配器在 `OnResponse` 里读出标题、作者与视频地址。
4. 适配器调用 `Report` 报出条目，用户在「可下载」里看到它。

适配器只读取用户自己打开的内容。它不主动请求网站的接口，不批量抓取，也不绕过付费或权限限制。

以文章为主的普通网站多半不用写适配器，通用网页已经能提取正文。先打开几篇文章看列表里有没有，读不出或读不全时再写。

## 2. 从示例开始

仓库里有一个能运行的示例，针对虚构的视频网站 `video.example`：

| 文件 | 内容 |
|---|---|
| [internal/adapters/example_adapter_test.go](../internal/adapters/example_adapter_test.go) | 适配器，约 100 行 |
| [internal/adapters/example_test.go](../internal/adapters/example_test.go) | 它的测试 |

需要 Go 1.25 或更新版本，不需要别的：

```bash
go test ./internal/adapters -run Example -v
```

写自己的适配器时，复制这两个文件，以下以 `mysite` 为例：

```bash
cd internal/adapters
cp example_adapter_test.go mysite.go
cp example_test.go mysite_test.go
```

然后改三处：

- 把 `ExamplePlugin`、`exampleInfo` 等名字换成自己的。
- 取消 `init` 那一行的注释。程序靠它用上这个适配器，不需要在别处登记。
- 把网站、字段与测试数据换成真实的结构。

## 3. 编写步骤

### 3.1 找到数据

在浏览器里打开目标网站，按 F12 看「网络」面板，播放一个视频或打开一篇内容，找到带有标题和媒体地址的响应。常见的有三种：

- **JSON 接口。** 最好处理，示例就是这一种。
- **网页里内嵌的 JSON。** 数据写在 HTML 的某个 `<script>` 里，参考 [zhihu.go](../internal/adapters/zhihu.go)。
- **媒体地址单独请求。** 视频信息与视频流是两个请求，先记下信息，视频流经过时再报出，参考 [douyin.go](../internal/adapters/douyin.go)。

从首页点进去和直接打开链接，网站用的接口可能不同，两种都要看。

### 3.2 说明自己：`Info`

| 字段 | 必填 | 内容 |
|---|---|---|
| `Name` | 是 | 唯一的名称，用小写字母、数字与下划线，定下后不要改 |
| `Title`、`Desc` | 是 | 设置里显示的名称，以及能下载什么，中英文都要写 |
| `Platform` | 是 | 条目的来源标签，多数与 `Name` 相同 |
| `Examples` | 是 | 应当选中的典型地址，每种接口一个，测试用它们检查适配器 |
| `Sites` | 是 | 网站的域名，通用网页会跳过它们，免得同一条内容列出两次 |
| `MediaSites` | 报出视频或音频时 | 网站与它的媒体 CDN 的域名，「其它资源」不再列出这些域名的视频与音频 |
| `Pages` | 读文章时 | 内容页的地址，适配器读不出时由通用网页兜底 |
| `PlainPaths` | 否 | `Sites` 里仍按普通网页处理的路径 |
| `Source` | 否 | 列表里显示的来源名，留空时与 `Title` 相同 |

域名都包含子域，写 `example.com` 即可。

### 3.3 选中请求：`Matches`

用 `sdk.OnSite` 比较域名，再按路径缩小到真正要读的接口。不要用 `strings.Contains` 判断域名，它会把 `example.com.evil.net` 也算进来。

`Matches` 对每个请求都会调用，只做字符串比较。

### 3.4 读响应：`OnRequest` 与 `OnResponse`

- **要读正文，先在 `OnRequest` 里调用 `sdk.AcceptGzip`。** 独立程序会自动解压，插件模式下收到的却可能是网站原来的压缩内容，而 `ReadBody` 只认得 gzip。
- **用 `sdk.ReadBody` 读正文。** 它负责解压，并保证浏览器收到的内容不变。直接读 `resp.Body` 会让用户看到空白网页。
- **不要读视频流的正文。** 一个视频可能有几百 MB，只看它的地址与请求头。
- **解析放进 `safeGo`。** 浏览器要等 `OnResponse` 返回才收到内容；`safeGo` 还能接住后台的崩溃，直接用 `go` 时，一次崩溃会让整个程序退出。
- **自己的状态要加锁。** 多个响应会同时到达。

返回值决定后面的适配器还看不看这个响应：返回 `nil` 表示继续，返回 `resp` 表示到此为止。读接口时返回 `nil`。读网页正文时，读出来了返回 `resp`，读不出返回 `nil`，通用网页才能兜底。

### 3.5 报出条目：`Report`

| `MediaInfo` 的字段 | 必填 | 内容 |
|---|---|---|
| `Url` | 是 | 下载地址；文章写网页地址 |
| `Classify` | 是 | `sdk.Video`、`sdk.Audio`、`sdk.Image`、`sdk.Article` 或 `sdk.Document` |
| `Suffix` | 是 | 扩展名，带点，如 `.mp4`；文章写 `.html` |
| `Played` | 是 | 用户是否已经打开或播放过。列表默认只显示看过的，网页预先加载的内容要填 `false` |
| `Title`、`Author`、`CoverUrl`、`CanonicalURL`、`Duration` | 尽量给 | 标题、作者、封面、可以分享的链接、时长（秒） |

`Id`、`UrlSign`、`Domain`、`Status` 与 `SourcePlatform` 由程序补上。其余字段见 [sdk.go](../internal/sdk/sdk.go) 里的注释。

**同一内容只报一次。** 报出前用 `claim(p.bridge, key)` 去重，第一次返回 `true`。`key` 用内容的编号，不要用媒体地址：同一个视频的地址每次都可能不同。

## 4. 常见情况

**下载时返回 403。** 媒体服务器多半在检查请求头。把浏览器播放时的请求头记进条目，下载时会照样发出：

```go
OtherData: map[string]string{sdk.OtherKeyHeaders: sdk.HeadersJSON(resp.Request.Header)},
```

**保存文章。** 自己生成 `Id`，先用 `SaveContent` 存下完整的 HTML，再报出条目。正文里的图片由程序下载，不用处理。完整的例子见 [zhihu.go](../internal/adapters/zhihu.go)。

```go
id := sdk.NewID()
p.bridge.SaveContent(id, []byte(html))
p.bridge.Report(sdk.MediaInfo{Id: id, Url: pageURL, Classify: sdk.Article, Suffix: ".html", Played: true, Title: title})
```

**视频与声音分开，或者地址不能直接下载。** 如果 [yt-dlp](https://github.com/yt-dlp/yt-dlp) 支持这个网站，为适配器加一个 `Fetch` 方法，调用 `fetch.DownloadPage`，把视频页交给它下载，参考 [fetchers.go](../internal/adapters/fetchers.go) 里的哔哩哔哩。需要登录才能下载时，用 `SaveCookies` 把浏览器的 Cookie 存在本机，供 yt-dlp 使用。

**预先加载的视频。** 先以 `Played: false` 报出，用户真正播放时再调用 `MarkPlayed`。

**内容陆续到达。** 报出以后又读到新的内容时，用相同的 `Id` 调用 `SaveContent` 与 `UpdateMedia`，参考 [linkedin.go](../internal/adapters/linkedin.go)。

## 5. 测试

### 5.1 自己写的测试

`newShell` 代替真实的程序，把响应交给适配器，再收集它报出的条目：

```go
s := newShell(&MySitePlugin{})
s.get(t, "https://www.mysite.com/api/detail?id=1", "application/json", detailJSON)
m := s.wait(t, 1)[0] // 等它报出一条
```

`get` 会检查适配器选中了这个地址，并且没有改动浏览器收到的内容。读文章时，保存的 HTML 在 `s.contents[m.Id]` 里。

至少测两件事：条目的字段正确，同一内容打开两次只报一条。

**测试数据要虚构。** 照着真实响应的结构写，把人名、文字、编号、地址与令牌全部换掉，不要提交自己的账号信息或别人的内容。数据长的放进 `internal/adapters/testdata/`。

### 5.2 自动进行的检查

[contract_test.go](../internal/adapters/contract_test.go) 对每个登记了的适配器做同样的检查，不用另写：

- `Info` 填写完整，名称不重复。
- 选中 `Examples` 里的每个地址，不选中别的网站。
- 收到错误状态、空内容、残缺的 JSON 或损坏的压缩数据时不崩溃，不报出条目，也不改动浏览器收到的内容。

```bash
go vet ./...
go test ./...
```

## 6. 在真实网站上试

先退出已经安装的 Keep Downloader，两者用同一个端口。然后在仓库根目录运行：

```bash
go run ./cmd/keep-downloader
```

在浏览器里打开 `http://127.0.0.1:8866/`，开启代理，再打开目标网站。第一次开启时，系统会询问是否信任本机生成的证书。日志直接显示在终端里。用完按 Ctrl+C 退出，程序会恢复原来的系统代理；不要强行结束进程。

| 现象 | 先查什么 |
|---|---|
| 列表里没有条目 | 在 `OnResponse` 开头写一行日志，看请求有没有经过。没有时检查 `Matches`，以及 `init` 里是否登记了 |
| 选中了却读不出正文 | `ReadBody` 的错误写了什么，以及响应是不是你在「网络」面板里看到的那一个 |
| 第二次打开就没有了 | 去重起了作用，在界面上清空列表再试 |
| 刷新后没有请求接口 | 浏览器用了缓存，按 Ctrl+Shift+R 重新加载；macOS 上是 Cmd+Shift+R |
| 同一视频出现两条 | 媒体域名没有写进 `MediaSites`，或者去重的键用了会变的地址 |
| 能列出但下载失败 | 见第 4 节「下载时返回 403」 |

提交前至少试过这些：从首页点进去，直接打开链接，连续看几个，下载后打开文件。

## 7. 日志

用 `p.bridge.Log` 写日志，开头写上方括号括起的适配器名。网站改版时用户只能提供日志，所以读不出内容的地方都要留一行，写明是哪一步没有认出。

日志会被用户贴到公开的 issue 里，不要写入 Cookie、令牌和正文。
