// Package sdk 定义适配器的接口: 适配器实现 Plugin, 通过 Bridge 使用外壳 (独立程序或宿主)
// 提供的能力, 用 MediaInfo 报出可以保存的条目。适配器不知道自己运行在哪个外壳里。
//
// MediaInfo 与 CommentEnrichment 的 JSON 字段名就是插件协议里的字段名 (docs/plugin-protocol.md),
// 改名会破坏与宿主的兼容。
package sdk

import (
	"context"
	"net/http"

	"github.com/elazarl/goproxy"
)

// Bridge 是外壳提供给适配器的能力。字段为 nil 表示外壳不提供该能力, 适配器调用前应判空。
type Bridge struct {
	GetVersion    func() string
	GetResType    func(key string) (bool, bool)
	TypeSuffix    func(mime string) (string, string)
	MediaIsMarked func(key string) bool
	MarkMedia     func(key string)
	GetConfig     func(key string) interface{}
	Send          func(t string, data interface{})
	// SaveContent 存下条目的正文, 下载时直接写出; 同一条目再存一次就换成新的。
	SaveContent func(id string, data []byte)
	GetContent  func(id string) ([]byte, bool)
	// UpdateMedia 更新已经报出的条目, 按 Id 对应。只有独立程序有, 插件模式下为 nil。
	UpdateMedia func(MediaInfo)
	// EnrichBySession 把评论区里拿到的计数与首屏评论, 关联到 ExternalID 相同的条目。
	// 评论可能先于条目到达, 外壳可以先暂存, 等条目报出后再补上。
	EnrichBySession func(externalID string, e CommentEnrichment)

	// SaveYouTubeCookies / SaveBilibiliCookies 把经代理看到的登录 Cookie 写进本地 cookies 文件,
	// 供 yt-dlp 下载时使用。cookie 只落本地文件, 不进入 MediaInfo。
	SaveYouTubeCookies  func(cookieHeader string)
	SaveBilibiliCookies func(cookieHeader string)

	// Log 写一条诊断日志。nil 时适配器回退到标准库 log。
	Log func(msg string)
}

// Category 决定适配器在调度中的角色: Specific 先跑, 任一接管即返回; 都未接管才轮到 Generic。
type Category int

const (
	CategorySpecific Category = iota
	CategoryGeneric
)

// Plugin 是适配器的接口。外壳用 Matches 做快速筛选, 命中才调用 OnRequest / OnResponse;
// 返回非 nil 即表示接管。
type Plugin interface {
	// Name 唯一名称, 外壳按它启停。
	Name() string
	Category() Category
	// Matches 只能取决于 host 与 path, 外壳可以缓存结果。
	Matches(host, path string) bool
	OnRequest(*http.Request, *goproxy.ProxyCtx) (*http.Request, *http.Response)
	OnResponse(*http.Response, *goproxy.ProxyCtx) *http.Response
	SetBridge(*Bridge)
}

// Titled 是可选接口: 返回给用户看的适配器名称, 例如「微信视频号」。
type Titled interface {
	Title() string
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
	// OtherKeyHeaders 记录播放该媒体时浏览器的请求头 (JSON), 通用下载器重放时使用。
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

// MediaInfo 是一条可以保存的条目。
type MediaInfo struct {
	Id             string
	Url            string
	UrlSign        string
	CoverUrl       string
	Size           float64
	Domain         string
	Classify       string
	Suffix         string
	SavePath       string
	Status         string
	Description    string // 完整说明文字 (含话题标签)
	ContentType    string
	OtherData      map[string]string // 适配器自用的数据放这里, 外壳原样带回
	Played         bool
	Author         string  // 作者显示名
	AuthorAvatar   string  // 平台头像地址 (可能过期)
	AuthorHandle   string  // 稳定的作者标识
	Duration       float64 // 时长 (秒)
	PublishTime    int64   // 发布时间 (epoch 秒)
	SourcePlatform string  // 来源平台标签, 如 wechat / youtube / bilibili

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

// StampAdapter 在 MediaInfo 的 OtherData 副本里记下报出它的适配器 (OtherKeyAdapter);
// 不是 MediaInfo 的数据原样返回。外壳经 Bridge.Send 收到条目时调用, 保存时据此交回同一个适配器。
func StampAdapter(data interface{}, adapter string) interface{} {
	var m MediaInfo
	switch v := data.(type) {
	case MediaInfo:
		m = v
	case *MediaInfo:
		if v == nil {
			return data
		}
		m = *v
	default:
		return data
	}
	other := make(map[string]string, len(m.OtherData)+1)
	for k, val := range m.OtherData {
		other[k] = val
	}
	other[OtherKeyAdapter] = adapter
	m.OtherData = other
	return m
}
