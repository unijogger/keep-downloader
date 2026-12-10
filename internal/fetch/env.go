// Package fetch 负责把条目下载成文件: 通用分段下载、视频号下载与解密、经 yt-dlp 下载
// YouTube 与哔哩哔哩视频。外壳在启动时用 Setup 交代下载需要的外部设定。
package fetch

import (
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Env 是下载需要的外部设定。函数字段为 nil 时按空值处理。
type Env struct {
	// UpstreamProxy 返回上游代理地址 (如 http://127.0.0.1:7890), 空表示没有; 外壳在用户关掉
	// 上游代理时返回空。YouTube 下载与 yt-dlp 本身的下载总是走它; 通用下载见 ProxyFor。
	UpstreamProxy func() string
	DownloadProxy func() bool
	// FFmpegPath 返回设置里指定的 ffmpeg 路径, 空表示自动查找 (见 tools.go)。
	FFmpegPath func() string
	// ToolDirs 是随程序分发的 yt-dlp、ffmpeg、deno 所在的目录, 按顺序查找。
	ToolDirs []string
	// Quality 返回视频号画质档: 0 原画, 1 超清, 2 高清, 3 标清, 4 流畅。
	Quality func() int
	// UserAgent 返回通用下载在请求头里没有浏览器标识时用的 User-Agent, 空表示用内置的 defaultUA。
	UserAgent func() string
	// UseHeaders 返回通用下载重放哪些请求头: 空或 default 表示记录下来的全部; 否则是逗号分隔的
	// 请求头名单, 只发名单里的 (见 headerAllowList)。
	UseHeaders func() string
	// Segments 返回通用下载的分段数, <=0 时取 4。
	Segments func() int
	// Subtitles 返回下载 YouTube 与哔哩哔哩视频时要不要一并下载字幕; nil 表示要。
	Subtitles func() bool
	Logf      func(format string, args ...any)
}

var (
	envMu sync.RWMutex
	env   Env
)

// Setup 设定下载的外部设定, 可以重复调用。
func Setup(e Env) {
	envMu.Lock()
	env = e
	envMu.Unlock()
}

func current() Env {
	envMu.RLock()
	defer envMu.RUnlock()
	return env
}

func logf(format string, args ...any) {
	if l := current().Logf; l != nil {
		l(format, args...)
		return
	}
	log.Printf(format, args...)
}

func upstreamProxy() string {
	if f := current().UpstreamProxy; f != nil {
		return strings.TrimSpace(f())
	}
	return ""
}

func upstreamProxyURL() *url.URL {
	up := upstreamProxy()
	if up == "" {
		return nil
	}
	u, err := url.Parse(up)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// ExternalClient 返回访问外部站点 (本项目与 yt-dlp 的发布页) 的客户端: 设了上游代理就经由它。
func ExternalClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{}
	if p := upstreamProxyURL(); p != nil {
		transport.Proxy = http.ProxyURL(p)
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

// upstreamHosts 是在国内被 DNS 污染、直连必然失败的域名 (连同子域): YouTube 的视频流、封面与头像。
// 浏览器播放时经由上游代理拿到它们, 下载也得走同一条路, 所以不看 download_proxy。
var upstreamHosts = []string{"googlevideo.com", "ytimg.com", "ggpht.com", "youtube.com", "googleusercontent.com"}

func needsUpstream(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	for _, d := range upstreamHosts {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// ProxyFor 返回通用下载访问 rawURL 时用的代理, nil 表示直连。upstreamHosts 里的域名只要有
// 上游代理就经由它; 其余只在打开了 download_proxy (下载时也经过上游代理) 时经由它。
func ProxyFor(rawURL string) *url.URL {
	up := upstreamProxyURL()
	if up == nil {
		return nil
	}
	if u, err := url.Parse(rawURL); err == nil && needsUpstream(u.Hostname()) {
		return up
	}
	if f := current().DownloadProxy; f != nil && f() {
		return up
	}
	return nil
}

func quality() int {
	if f := current().Quality; f != nil {
		if q := f(); q >= 0 && q <= 4 {
			return q
		}
	}
	return 0
}

// userAgent 是请求头里没有浏览器标识时用的 User-Agent。
func userAgent() string {
	if f := current().UserAgent; f != nil {
		if ua := strings.TrimSpace(f()); ua != "" {
			return ua
		}
	}
	return defaultUA
}

// headerAllowList 解出 use_headers 的请求头名单 (规范化的名称); 返回 nil 表示不限, 重放全部。
func headerAllowList() map[string]bool {
	raw := ""
	if f := current().UseHeaders; f != nil {
		raw = strings.TrimSpace(f())
	}
	if raw == "" || strings.EqualFold(raw, "default") {
		return nil
	}
	allow := map[string]bool{}
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			allow[http.CanonicalHeaderKey(name)] = true
		}
	}
	return allow
}

func wantSubtitles() bool {
	f := current().Subtitles
	return f == nil || f()
}

func segments() int {
	if f := current().Segments; f != nil {
		if n := f(); n > 0 {
			return n
		}
	}
	return 4
}
