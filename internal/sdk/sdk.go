// Package sdk 定义适配器的接口: 适配器实现 Plugin, 通过 Bridge 使用外壳 (独立程序或宿主)
// 提供的能力, 用 MediaInfo 报出可以保存的条目。适配器不知道自己运行在哪个外壳里。
//
// MediaInfo 与 CommentEnrichment 的 JSON 字段名就是插件协议里的字段名 (docs/plugin-protocol.md),
// 改名会破坏与宿主的兼容。
package sdk

import (
	"context"
	"maps"
	"net/http"
	"regexp"

	"github.com/elazarl/goproxy"
)

// Plugin 是适配器的接口。怎样写一个适配器见 docs/adapter-guide.md。
//
// 外壳可能同时从多个 goroutine 调用 OnRequest 与 OnResponse, 适配器自己的状态要加锁。
type Plugin interface {
	// Info 是适配器对自己的说明, 每次返回的都相同。
	Info() Info
	// Matches 判断要不要看 host+path 的请求与响应。host 可能带端口, 用 OnSite 比较。
	// 结果只能取决于这两个参数, 外壳可以缓存。
	Matches(host, path string) bool
	// OnRequest 在请求发出前调用。一般返回 nil, nil, 需要时可以直接改 r 的请求头;
	// 返回非 nil 的请求表示接管, 后面的适配器不再看它; 返回非 nil 的响应则直接应答浏览器, 请求不再发出。
	OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response)
	// OnResponse 在响应交给浏览器前调用。只读不改时, 用 ReadBody 读正文, 浏览器收到的内容不变;
	// 视频流可能有几百 MB, 不要读它的正文。浏览器要等它返回才收到响应, 耗时的事另起 goroutine。
	//
	// 返回 resp 表示接管, 后面的适配器不再看它; 返回 nil 表示没有接管。读出内容的网页要接管, 免得再被当作
	// 普通网页列出一次; 读不出时返回 nil, 登记在 Info.Pages 里的网页由通用网页兜底。
	OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response
	// SetBridge 在启动时调用一次, 早于其它方法 (Info 除外)。
	SetBridge(b *Bridge)
}

// Text 是一段给用户看的文字。
type Text struct {
	ZH string `json:"zh"`
	EN string `json:"en"`
}

// Info 是适配器对自己的说明。界面上的名称、通用网页要避开的网站等都从这里取, 不用在别处登记。
type Info struct {
	Name  string // 唯一的名称: 小写字母、数字与下划线。会写进日志与已列出的条目, 定下后不要改
	Title Text   // 设置里的名称, 如「微信视频号」
	Desc  Text   // 设置里的说明: 能下载什么

	Platform string // 条目的来源标签 (MediaInfo.SourcePlatform), 多数与 Name 相同
	Source   Text   // 列表里显示的来源; 留空时与 Title 相同

	// Examples 是 Matches 应当认领的典型地址, 每种一个; 测试用它们检查适配器。
	Examples []string

	// Sites 是这个网站的域名, 含子域。通用网页不看它们, 免得同一条内容列出两次。
	Sites []string
	// PlainPaths 是 Sites 里适配器不管、仍当作普通网页提取的路径的开头, 如 LinkedIn 的 /pulse/。
	PlainPaths []string
	// MediaSites 是网站与它的媒体 CDN 的域名, 含子域。报出视频或音频的适配器要写: 播放时的地址常与报出的不同,
	// 按地址去重挡不住, 「其它资源」因此不看这些域名的视频与音频。
	MediaSites []string
	// Pages 是以文字为主的内容页。适配器读不出时 (多半是网站改版了), 由通用网页兜底提取正文。
	Pages []Page

	// Generic 表示不针对某个网站, 排在所有专门的适配器之后。
	Generic bool
}

// Page 是一类以文字为主的内容页。
type Page struct {
	Host        string         // 域名, 含子域
	Path        *regexp.Regexp // 内容页的路径; 首页与列表页不要写进来
	TitleSuffix *regexp.Regexp // 网页标题末尾的网站名, 兜底时去掉; nil 表示没有
}

// Bridge 是外壳提供给适配器的能力, 每个适配器各有一份。两种外壳都提供全部函数, 可以直接调用。
type Bridge struct {
	// Report 报出一条可以下载的条目。同一内容只报一次: 先用 MediaIsMarked 与 MarkMedia 去重。
	// 没有填的 Id、UrlSign、Domain、Status 与 SourcePlatform 由外壳补上。
	Report func(MediaInfo)
	// ReportViewed 报告用户正在浏览一个图集, 把它移到列表最前面; 还没有报出过的先列出。
	ReportViewed func(MediaInfo)
	// MarkPlayed 报告用户正在播放 mediaURL, 对应的条目记为看过。报出时还不知道看没看过的来源用。
	MarkPlayed func(mediaURL string)
	// UpdateMedia 换上已经报出的条目的新内容, 按 Id 对应。插件模式的协议里没有这一项, 调用了也不起作用。
	UpdateMedia func(MediaInfo)

	// MediaIsMarked 与 MarkMedia 是去重标记, 键一般用 Md5(地址或内容编号)。用户清空列表时标记一起清掉。
	MediaIsMarked func(key string) bool
	MarkMedia     func(key string)

	// SaveContent 存下文章的正文 (完整的 HTML), 在 Report 之前调用, id 与条目的 Id 相同。下载时直接写出,
	// 其中的图片由外壳下载。同一条目再存一次就换成新的。
	SaveContent func(id string, data []byte)
	GetContent  func(id string) ([]byte, bool)

	// EnrichBySession 把评论区里拿到的计数与首屏评论, 关联到 ExternalID 相同的条目。
	// 评论可以先于条目到达。独立程序不保存评论, 调用了也不起作用。
	EnrichBySession func(externalID string, e CommentEnrichment)

	// SaveCookies 把发往 domain 的 Cookie 请求头写进本地文件, 供 fetch.DownloadPage 调用 yt-dlp 时使用。
	// 只在登录状态下调用。不要把 Cookie 写进日志。
	SaveCookies func(domain, cookieHeader string)

	// GetResType 与 TypeSuffix 是宿主的资源类型设置: 某类资源是否开启, 以及 MIME 对应的类型与扩展名。
	GetResType func(key string) (value, ok bool)
	TypeSuffix func(mime string) (classify, suffix string)

	// Log 写一行日志。开头写上方括号括起的适配器名; 不要写 Cookie、令牌与正文。
	Log func(msg string)
}

// Fetcher 是可选接口: 适配器需要自己下载条目时实现, 例如要解密或要合并音视频分轨。
//
// Fetch 把 media 下载到 dir 目录, 文件名以 fileName 为基础 (可以改扩展名), 返回文件完整路径。
// handled=false 表示不需要自己下载, 外壳改用通用下载器。progress 用来报告进度文字。
type Fetcher interface {
	Fetch(ctx context.Context, media MediaInfo, dir, fileName string, progress func(string)) (path string, handled bool, err error)
}

// OtherData 中由外壳维护的键。
const (
	// OtherKeyAdapter 记录报出该条目的适配器名, 下载时据此把条目交回同一个适配器。
	OtherKeyAdapter = "adapter"
	// OtherKeyHeaders 记录播放该媒体时浏览器的请求头 (用 HeadersJSON 生成), 通用下载器重放时使用。
	OtherKeyHeaders = "headers"
)

// MetadataKeys 是 OtherData 中描述条目本身的键, 外壳可以把它们与条目一起保存。
// 值都是字符串; chapters 是 JSON 数组, mentioned 用 # 分隔多个名字。
// 其余的键 (请求头、解密参数等) 只供下载时使用, 不随条目保存。
var MetadataKeys = []string{
	"location",         // 发布地点或 IP 属地
	"author_bio",       // 作者简介
	"album",            // 专辑
	"lyrics",           // 歌词
	"chapters",         // 视频要点 [{time_sec, title, detail}]
	"chapter_abstract", // 整片摘要
	"bgm_music_name",   // 背景音乐名
	"bgm_singer_name",  // 背景音乐演唱者
	"mentioned",        // 正文提及的账号
	"view_count",       // 播放量
	"danmaku_count",    // 弹幕数
}

// MediaInfo.Classify 的取值。图集是 article, 另在 OtherData 里写 media_kind: gallery。
const (
	Video    = "video"
	Audio    = "audio"
	Image    = "image"
	Article  = "article"
	Document = "document"
)

// MediaInfo 是一条可以下载的条目。
//
// 适配器必须给出 Url、Classify、Suffix 与 Played, 尽量给出 Title、Author、CoverUrl、CanonicalURL 与 Duration;
// 其余的有就填。注明「外壳补上」的可以不填。
type MediaInfo struct {
	Id          string  // 条目的编号, 外壳补上; 要调用 SaveContent 或 UpdateMedia 时自己用 NewID 生成
	Url         string  // 下载地址; 文章写网页地址
	UrlSign     string  // Url 的 Md5, 外壳补上
	CoverUrl    string  // 封面
	Size        float64 // 字节数; 0 表示不知道
	Domain      string  // Url 的可注册域名, 外壳补上
	Classify    string  // 类型: Video、Audio、Image、Article 或 Document
	Suffix      string  // 扩展名, 带点, 如 ".mp4"; 文章写 ".html"
	SavePath    string  // 宿主使用, 适配器不填
	Status      string  // 外壳补上
	Description string  // 完整说明文字 (含话题标签)
	ContentType string  // MIME 类型
	// OtherData 放适配器自己下载时要用的数据, 外壳原样带回; 也放 MetadataKeys 列出的信息。
	OtherData map[string]string
	// Played 表示用户已经打开或播放过。只凭预加载的数据报出时填 false, 用户播放时再调用 MarkPlayed。
	Played         bool
	Author         string  // 作者显示名
	AuthorAvatar   string  // 平台头像地址 (可能过期)
	AuthorHandle   string  // 稳定的作者标识
	Duration       float64 // 时长 (秒)
	PublishTime    int64   // 发布时间 (epoch 秒)
	SourcePlatform string  // 来源标签, 外壳按 Info.Platform 补上

	ExternalID string // 平台侧主键, 与 SourcePlatform 组合可以去重
	// ContentKey 是内容不随地址变化的标识, 给同一内容会以不同地址再次报出的来源用。独立程序据此
	// 换上新的地址, 不再列一条。只在进程内使用, 不传给宿主: 每次报出的 Id 仍然不同。
	ContentKey   string `json:"-"`
	CanonicalURL string // 稳定的分享链接 (区别于抓取用的 CDN 链接 Url)
	// Title 平台给出的独立标题; 为空时外壳从 Description 派生。
	Title  string
	Topics []string // 作者打的话题标签
	Width  int
	Height int

	// 平台累计数; 0 表示未知。
	CommentCount int
	LikeCount    int
	ShareCount   int
	FavCount     int
}

// CommentEnrichment 是评论区嗅探的产物: 累计数与首屏评论。
//
// 只在用户自己点开评论区时产生, 适配器不主动拉取评论。任一计数为 nil 表示这次没有拿到,
// 外壳不应写入; Comments 为空切片表示确实没有评论, 为 nil 表示这次没拿到列表。
type CommentEnrichment struct {
	CommentCount *int
	LikeCount    *int
	ShareCount   *int
	FavCount     *int
	ReadCount    *int // 公众号文章的阅读数; 视频号没有这一项

	Comments []map[string]interface{}
}

// 条目状态。
const (
	DownloadStatusReady   string = "ready"
	DownloadStatusRunning string = "running"
	DownloadStatusError   string = "error"
	DownloadStatusDone    string = "done"
	DownloadStatusHandle  string = "handle"
)

// Complete 补上条目里适配器没有填的字段, 并记下报出它的适配器 (OtherKeyAdapter), 下载时据此交回同一个适配器。
// 由外壳在收到条目时调用。m 的 OtherData 不会被改动。
func Complete(m MediaInfo, info Info) MediaInfo {
	if m.UrlSign == "" && m.Url != "" {
		m.UrlSign = Md5(m.Url)
	}
	if m.Id == "" {
		m.Id = m.UrlSign
	}
	if m.Id == "" {
		m.Id = NewID()
	}
	if m.Status == "" {
		m.Status = DownloadStatusReady
	}
	if m.Domain == "" && m.Url != "" {
		m.Domain = GetTopLevelDomain(m.Url)
	}
	if m.SourcePlatform == "" {
		m.SourcePlatform = info.Platform
	}
	other := maps.Clone(m.OtherData)
	if other == nil {
		other = map[string]string{}
	}
	other[OtherKeyAdapter] = info.Name
	m.OtherData = other
	return m
}
