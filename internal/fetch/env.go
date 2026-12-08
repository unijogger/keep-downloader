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
	// UpstreamProxy 返回上游代理地址 (如 http://127.0.0.1:7890), 空表示没有。
	// YouTube 下载与 yt-dlp 本身的下载总是走它; 通用下载只在 DownloadProxy 为真时走它。
	UpstreamProxy func() string
	DownloadProxy func() bool
	// FFmpegPath 返回设置里指定的 ffmpeg 路径, 空表示自动查找 (见 tools.go)。
	FFmpegPath func() string
	// ToolDirs 是随程序分发的 yt-dlp、ffmpeg、deno 所在的目录, 按顺序查找。
	ToolDirs []string
	// Quality 返回视频号画质档: 0 原画, 1 超清, 2 高清, 3 标清, 4 流畅。
	Quality func() int
	Logf    func(format string, args ...any)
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

// genericProxyURL 是通用下载使用的代理: 只有打开了 download_proxy (保存文件时也经由上游代理) 才用。
func genericProxyURL() *url.URL {
	if f := current().DownloadProxy; f != nil && f() {
		return upstreamProxyURL()
	}
	return nil
}

func quality() int {
	if f := current().Quality; f != nil {
		return f()
	}
	return 0
}
