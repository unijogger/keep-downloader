package fetch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 浏览器经代理访问网站时带着登录 cookie。要用 yt-dlp 下载的适配器把它交给 SaveCookies, 写成 yt-dlp 认识的
// Netscape cookies.txt, 放在数据目录里, 每个适配器一份, 权限 0600。cookie 只留在本机, 不进入任何条目。

var lastCookieHeader = struct {
	sync.Mutex
	seen map[string]string
}{seen: map[string]string{}}

func cookiesPath(adapter string) (string, error) {
	d, err := sdk.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, adapter+"_cookies.txt"), nil
}

// SaveCookies 把发往 domain (如 youtube.com) 的 Cookie 请求头 (name1=v1; name2=v2) 写成 adapter 的 cookies.txt,
// 对 domain 的子域也有效; 请求头没变且文件还在就不写。
func SaveCookies(adapter, domain, cookieHeader string) {
	domain = strings.TrimPrefix(domain, ".")
	cookieHeader = strings.TrimSpace(cookieHeader)
	if domain == "" || cookieHeader == "" {
		return
	}
	path, err := cookiesPath(adapter)
	if err != nil {
		return
	}
	lastCookieHeader.Lock()
	defer lastCookieHeader.Unlock()
	if lastCookieHeader.seen[adapter] == cookieHeader && fileExists(path) {
		return
	}
	if err := os.WriteFile(path, []byte(netscapeCookies("."+domain, cookieHeader, time.Now())), 0o600); err != nil {
		logf("cookies(%s): write failed: %v", adapter, err)
		return
	}
	lastCookieHeader.seen[adapter] = cookieHeader
}

func netscapeCookies(domain, cookieHeader string, now time.Time) string {
	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n# 从浏览器流量自动刷新, 请勿手改\n")
	exp := now.Add(365 * 24 * time.Hour).Unix()
	for _, pair := range strings.Split(cookieHeader, ";") {
		pair = strings.TrimSpace(pair)
		eq := strings.IndexByte(pair, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(pair[:eq])
		if name == "" {
			continue
		}
		// 域名  含子域  路径  仅 HTTPS  过期时间  名称  值
		fmt.Fprintf(&b, "%s\tTRUE\t/\tTRUE\t%d\t%s\t%s\n", domain, exp, name, strings.TrimSpace(pair[eq+1:]))
	}
	return b.String()
}

// cookiesArgs 返回 yt-dlp 的 --cookies 参数, 指向一份临时副本: yt-dlp 退出时会把它看到的
// cookie 写回 --cookies 文件, 直接给原文件会被改成残缺的版本 (下载失败时甚至丢掉登录 cookie),
// 而 SaveCookies 的去抖只比较请求头, 察觉不到文件被改。没有 cookie 时返回 nil。
func cookiesArgs(site string) (args []string, cleanup func()) {
	noop := func() {}
	path, err := cookiesPath(site)
	if err != nil {
		return nil, noop
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, noop
	}
	f, err := os.CreateTemp("", "keepdl_cookies_*.txt")
	if err != nil {
		return nil, noop
	}
	_, werr := f.Write(data)
	_ = f.Close()
	if werr != nil {
		_ = os.Remove(f.Name())
		return nil, noop
	}
	tmp := f.Name()
	return []string{"--cookies", tmp}, func() { _ = os.Remove(tmp) }
}
