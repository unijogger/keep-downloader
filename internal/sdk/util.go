package sdk

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	gonanoid "github.com/matoous/go-nanoid/v2"
	"golang.org/x/net/publicsuffix"
)

// NewID 生成条目的 Id。
func NewID() string { return gonanoid.Must() }

// OnSite 判断 host (可以带端口) 是不是 sites 之一或它们的子域。比 strings.Contains 可靠:
// example.com.evil.net 不算 example.com。
func OnSite(host string, sites ...string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	for _, s := range sites {
		if host == s || strings.HasSuffix(host, "."+s) {
			return true
		}
	}
	return false
}

// AcceptGzip 让网站只用 gzip 压缩响应。要读正文的请求在 OnRequest 里调用它: 独立程序的代理会自动解压,
// 插件模式下收到的可能是原来的压缩内容, 浏览器还接受 br 与 zstd, ReadBody 解不开。
func AcceptGzip(r *http.Request) {
	if r.Header == nil {
		r.Header = http.Header{}
	}
	r.Header.Set("Accept-Encoding", "gzip")
}

// ReadBody 读出响应解压后的正文, 最多 limit 字节。无论成功与否, 浏览器收到的内容都与原来一字节不差。
func ReadBody(resp *http.Response, limit int64) ([]byte, error) {
	if resp.Body == nil {
		return nil, nil
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("正文有 %d 字节, 超过 %d", resp.ContentLength, limit)
	}
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if encoding != "" && encoding != "identity" && encoding != "gzip" {
		return nil, fmt.Errorf("不认识的压缩方式 %q", encoding)
	}
	original := resp.Body
	raw, err := io.ReadAll(io.LimitReader(original, limit+1))
	if err != nil || int64(len(raw)) > limit {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(raw), original), original}
		if err == nil {
			err = fmt.Errorf("正文超过 %d 字节", limit)
		}
		return nil, err
	}
	_ = original.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	if encoding != "gzip" || len(raw) == 0 {
		return raw, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("解压: %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(zr, limit+1))
	if err != nil {
		return nil, fmt.Errorf("解压: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("解压后超过 %d 字节", limit)
	}
	return body, nil
}

// HeadersJSON 把浏览器的请求头写成 OtherData[OtherKeyHeaders] 的格式。
func HeadersJSON(h http.Header) string {
	b, _ := json.Marshal(h) // 字符串的 map, 不会出错
	return string(b)
}

// Md5 返回 data 的 MD5 十六进制串, 用作条目与去重标记的键。
func Md5(data string) string {
	sum := md5.Sum([]byte(data))
	return hex.EncodeToString(sum[:])
}

// GetTopLevelDomain 返回地址所属的可注册域名, 例如 a.b.example.com → example.com。
func GetTopLevelDomain(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err == nil && u.Host != "" {
		rawURL = u.Host
	}
	domain, err := publicsuffix.EffectiveTLDPlusOne(rawURL)
	if err != nil {
		return rawURL
	}
	return domain
}

var dataDir string

// SetDataDir 设定运行数据目录 (cookie、yt-dlp、诊断文件都放在这里), 由外壳在启动时调用。
func SetDataDir(dir string) { dataDir = dir }

// DataDir 返回运行数据目录, 不存在时创建; 外壳没有设定时返回错误。
func DataDir() (string, error) {
	if dataDir == "" {
		return "", errors.New("data dir not set")
	}
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return "", err
	}
	return dataDir, nil
}

// DiagDir 返回诊断文件目录 (数据目录下的 diag); 适配器拿不到时跳过写诊断文件。
func DiagDir() (string, error) {
	d, err := DataDir()
	if err != nil {
		return "", err
	}
	diag := filepath.Join(d, "diag")
	if err := os.MkdirAll(diag, 0o750); err != nil {
		return "", err
	}
	return diag, nil
}

// IsNavigation 判断请求是不是浏览器打开一个网页 (主文档)。网站用 Service Worker 转发网页时,
// Sec-Fetch-Dest 从 document 变成 empty, Sec-Fetch-Mode 仍是 navigate。不带这些头的旧客户端,
// 按 Accept 里有没有 text/html 判断。
func IsNavigation(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document":
		return true
	case "empty":
		return r.Header.Get("Sec-Fetch-Mode") == "navigate"
	case "":
		return strings.Contains(r.Header.Get("Accept"), "text/html")
	}
	return false
}
