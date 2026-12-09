# 插件模式的接口协议（第 1 版）

> 本文说明插件包与装载它的程序（下称宿主）之间的接口。

---

## 1. 运行方式

插件包在宿主里以独立进程运行。宿主仍是唯一的代理，负责系统代理、根证书、TLS 解密和上游转发；插件只处理自己 `Match` 选中的请求与响应，用远程调用把结果交回宿主。宿主与插件之间的调用走 Go 标准库的 `net/rpc/jsonrpc`（JSON-RPC 1.0）。

## 2. 连接与握手

1. 宿主启动插件包里与当前系统对应的可执行文件，设置以下环境变量：

   | 变量 | 内容 |
   |---|---|
   | `PROXY_PLUGIN_PROTOCOL` | 宿主支持的协议版本，当前为 `1` |
   | `PROXY_PLUGIN_TOKEN` | 本次启动的随机令牌 |
   | `PROXY_PLUGIN_HOME` | 插件包的安装目录，插件不改写它 |
   | `PROXY_PLUGIN_DATA_DIR` | 插件自己的数据目录，移除插件包时由宿主删除。插件在其中的 `update/next/` 里准备新版本，见第 6 节 |

2. 插件监听 `127.0.0.1` 上的随机端口，向标准输出写一行 `PROXYPLUGIN 1 127.0.0.1:<端口>`。
3. 宿主连接两次，每条连接的第一行是 `<角色> <令牌>\n`，令牌不符时插件断开：
   - 角色为 `plugin` 的连接上，插件提供 `Plugin.*` 方法；
   - 角色为 `host` 的连接上，插件调用宿主的 `Host.*` 方法。
4. `plugin` 连接断开时，插件退出。
5. 插件的日志写到标准错误，宿主会记进它自己的日志。

## 3. 插件提供的方法

| 方法 | 参数 | 返回 |
|---|---|---|
| `Plugin.Describe` | `{protocol}` | `{protocol, plugins: [{name, title, category, fetch}]}` |
| `Plugin.Match` | `{host, path}` | `{names}` |
| `Plugin.OnRequest` | `{call_id, name, request}` | `{took_over, request, response}` |
| `Plugin.OnResponse` | `{call_id, name, request, response}` | `{took_over, response}` |
| `Plugin.Fetch` | `{job_id, media, dir, file_name}` | `{handled, path}` |

- **`Describe`** 列出本插件包里的每个适配器。`name` 是宿主用来启停的名字，`title` 是给用户看的名称，`category` 为 `specific` 或 `generic`。`fetch` 为真表示这个适配器实现了 `Fetch`，它报出的条目可能要由插件自己下载（视频号要解密，YouTube 与哔哩哔哩要用 yt-dlp）；为假时 `Fetch` 总是返回 `handled: false`。宿主据此决定下载这个适配器的条目时要不要先调用 `Fetch`、插件没在运行时能不能直接用通用下载器；为假的条目可以不经插件直接下载。
- **`Match`** 返回匹配的适配器名。结果只能取决于 host 与 path，宿主可以缓存。
- **`OnRequest` / `OnResponse`** 中的 `request` 为 `{method, url, host, header, body?}`，`response` 为 `{status, header, body?}`，`header` 是 `{名称: [值, ...]}`，`body` 用 base64 编码。
- **`Fetch`** 把一条条目下载到宿主给出的目录 `dir`。适配器能自己下载时返回 `handled: true` 和文件完整路径；不需要自己下载时返回 `handled: false`，宿主改用通用下载器。

## 4. 宿主提供的方法

| 方法 | 参数 | 返回 |
|---|---|---|
| `Host.Send` | `{type, data}` | — |
| `Host.MediaIsMarked` | `{key}` | `{marked}` |
| `Host.MarkMedia` | `{key}` | — |
| `Host.TypeSuffix` | `{mime}` | `{classify, suffix}` |
| `Host.GetResType` | `{key}` | `{value, ok}` |
| `Host.SaveContent` | `{id, data}` | — |
| `Host.GetContent` | `{id}` | `{data, ok}` |
| `Host.EnrichBySession` | `{external_id, enrichment}` | — |
| `Host.GetConfig` | `{key}` | `{value}` |
| `Host.ReadBody` | `{call_id, part}` | `{data}` |
| `Host.Progress` | `{job_id, message}` | — |

- **`Send`** 的 `type` 只能是 `newResources`、`videoPlayed`、`galleryViewed`。`newResources` 的 `data` 是一条 `MediaInfo`。
- **`GetConfig`** 只开放下表中的键。插件在每次用到时取，宿主没有给出的键回答 `null`，插件按默认值处理。数值也可以写成字符串，如 `"4"`。

  | 键 | 类型 | 含义 | `null` 或空时 |
  |---|---|---|---|
  | `upstream_proxy` | 字符串 | 上游代理地址，如 `http://127.0.0.1:7890`。宿主关掉了上游代理时回答空字符串 | 直连 |
  | `download_proxy` | 布尔 | 通用下载是否也经过上游代理；YouTube 相关域名不看这一项，有上游代理就经过它 | 否 |
  | `ffmpeg_path` | 字符串 | ffmpeg 的路径 | 用附带的或在 `PATH` 里找 |
  | `quality` | 整数 0–4 | 视频号画质：0 原画，1 超清，2 高清，3 标清，4 流畅 | 0 |
  | `user_agent` | 字符串 | 请求头里没有浏览器标识时补上的 User-Agent | 内置的浏览器标识 |
  | `use_headers` | 字符串 | 重放哪些记录下来的请求头：`default` 表示全部，否则是逗号分隔的名单，只发名单里的 | 全部 |
  | `segments` | 整数 | 通用下载一个文件分几段同时下载 | 4 |
- **`MediaInfo` 与 `CommentEnrichment`** 的 JSON 字段名与 [internal/sdk/sdk.go](../internal/sdk/sdk.go) 中结构体的字段名相同。适配器自己要用的数据放进 `OtherData`，宿主原样带回。
- **`OtherData`** 里有两类键。描述条目本身的键列在 `sdk.MetadataKeys` 中，宿主可以把它们与条目一起保存：

  | 键 | 含义 |
  |---|---|
  | `location` | 发布地点或 IP 属地 |
  | `author_bio` | 作者简介 |
  | `album`、`lyrics` | 专辑、歌词 |
  | `chapters`、`chapter_abstract` | 视频要点（JSON 数组，元素为 `{time_sec, title, detail}`）、整片摘要 |
  | `bgm_music_name`、`bgm_singer_name` | 背景音乐名与演唱者 |
  | `mentioned` | 正文提及的账号，多个之间用 `#` 分隔 |
  | `view_count`、`danmaku_count` | 播放量、弹幕数 |

  另有 `media_kind` 标明条目形态：`gallery` 是图集，`mv` 是音乐视频。其余的键是适配器下载时要用的参数，比如请求头和解密参数，宿主不要保存，也不要显示。

## 5. 正文按需传输

宿主调用 `OnRequest` 和 `OnResponse` 时不带正文。适配器读取正文时，插件一侧调用 `Host.ReadBody` 取回，`part` 为 `request` 或 `response`；适配器不读，正文就不跨进程传输。

返回规则：

- **`took_over`** 为 `true` 表示适配器接管，宿主不再调度后续插件。`OnRequest` 返回了 `response` 时，宿主直接用它应答。
- **`request` 与 `response` 总是带回处理之后的状态和头**，宿主用它们覆盖自己手里的对象。
- **`body` 只在适配器读过或替换过正文时出现**，宿主据此替换正文；不出现时宿主保留原正文。

## 6. 插件包格式与更新

插件包是一个扩展名为 `.proxyplugin` 的 zip 文件，每个系统一个，文件名为 `keep-downloader-<版本>-<系统>-<架构>.proxyplugin`，由 [scripts/package-plugin.sh](../scripts/package-plugin.sh) 生成。以 macOS Apple 芯片为例，内容如下：

```text
plugin.json
LICENSE、NOTICE
licenses/                    附带工具的许可证与 THIRD-PARTY-NOTICES.txt
bin/darwin-arm64/
  keep-downloader-plugin     插件程序，即 plugin.json 的 exec
  yt-dlp、ffmpeg、deno        插件调用的工具，Windows 上带 .exe
```

`plugin.json` 的内容：

```json
{
  "id": "keep-downloader",
  "name": "媒体下载插件",
  "version": "1.0.0",
  "author": "keep-downloader contributors",
  "protocol": 1,
  "exec": "keep-downloader-plugin",
  "tools": "3f9a0c1d2e4b5a67"
}
```

`tools` 是附带工具的标识，由 [scripts/tools.sh](../scripts/tools.sh) 按用到的 `third_party/tools.lock` 各行与第三方说明算出。宿主不认识这个字段，按协议忽略它。

宿主启动的是 `bin/<系统>-<架构>/` 下与 `exec` 同名的程序。从安装目录的副本启动时，副本可以只含插件程序：插件也会到 `PROXY_PLUGIN_HOME/bin/<系统>-<架构>/` 下找附带的工具。

**更新在下次启动时生效。** 插件包自己准备新版本，宿主在下次启动插件包前换上。以下约定属于第 1 版协议。

**插件的做法：**

- **检查。** 插件定期查询本项目的发布页，最多 24 小时一次，第一次在启动 2 分钟后。
- **位置。** 发现新版本后，插件在数据目录（`PROXY_PLUGIN_DATA_DIR`）下的 `update/next/` 里准备新版本。`next/` 是一份完整的插件包安装目录，内容与把新版插件包装好之后的安装目录完全相同，含 `plugin.json`。插件不改 `PROXY_PLUGIN_HOME`，进程照常运行旧版本，不退出。
- **准备方法。** 先下载只含插件程序的更新文件 `keep-downloader-plugin-update-<版本>-<系统>-<架构>.zip`，格式与插件包相同。它的 `tools` 与已安装的相同、安装目录里的工具也齐全时，把安装目录完整复制一份，再把更新文件装进副本；否则改为下载完整的插件包，装进空目录。两种文件都核对发布页 `SHA256SUMS` 里的 SHA-256。装完核对其中的 `plugin.json`：`id` 是本插件包的 id，`version` 是发布页上的版本。
- **原子性。** 新目录先在 `update/` 下的临时目录 `next.tmp-*` 里准备，核对通过后删掉旧的 `next/`，再把临时目录改名为 `next/`。宿主看到 `next/` 时，它一定是完整的。中途失败时插件删掉临时目录，原有的 `next/` 不动。
- **再次检查。** `next/` 已是发布页上的版本时不再下载。发布页又有更新的版本时，插件按同样方法替换 `next/`。

**宿主的做法：** 宿主启动一个插件包的进程之前，若它的数据目录下有 `update/next/plugin.json`，按在设置页安装插件包时的同样规则校验 `next/`：`id` 必须与已安装的相同，版本必须比已安装的新，其余检查同安装。通过就用 `next/` 替换安装目录，再删除 `next/`；不通过就记日志并删除 `next/`，照旧启动已安装的版本。

宿主只在启动插件包时检查 `next/`，所以新版本在宿主下次启动时生效，或者在设置页重新安装、移除后再装时生效。宿主不会因为插件包更新而在使用中途重启它。
