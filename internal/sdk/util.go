package sdk

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/net/publicsuffix"
)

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
