package adapters

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 这里的检查对每个适配器都成立, 新加的适配器登记以后自动检查, 不用另写。

// checked 是要检查的适配器: 登记了的, 加上示例。
func checked() []sdk.Plugin { return append(All(), &ExamplePlugin{}) }

func TestAdapterInfo(t *testing.T) {
	names := map[string]bool{}
	for _, p := range checked() {
		info := p.Info()
		t.Run(info.Name, func(t *testing.T) {
			if !regexp.MustCompile(`^[a-z][a-z0-9_]*$`).MatchString(info.Name) {
				t.Errorf("Name %q: 只能用小写字母、数字与下划线", info.Name)
			}
			if names[info.Name] {
				t.Errorf("Name %q 与别的适配器重复", info.Name)
			}
			names[info.Name] = true
			if info.Generic {
				t.Error("这里登记的都是针对某个网站的适配器, Generic 应为 false")
			}
			texts := map[string]sdk.Text{"Title": info.Title, "Desc": info.Desc}
			if info.Source != (sdk.Text{}) {
				texts["Source"] = info.Source
			}
			for field, text := range texts {
				if text.ZH == "" || text.EN == "" {
					t.Errorf("%s 要有中文与英文: %+v", field, text)
				}
			}
			if info.Platform == "" || len(info.Sites) == 0 || len(info.Examples) == 0 {
				t.Error("Platform、Sites 与 Examples 都要写")
			}
			for _, site := range append(append([]string{}, info.Sites...), info.MediaSites...) {
				if !regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`).MatchString(site) {
					t.Errorf("域名 %q: 只写小写的域名, 不带协议、路径与开头的点", site)
				}
			}
			for _, page := range info.Pages {
				if page.Path == nil || !sdk.OnSite(page.Host, info.Sites...) {
					t.Errorf("Pages 里的 %q: 要有 Path, 域名要在 Sites 里", page.Host)
				} else if page.Path.MatchString("/") {
					t.Errorf("Pages 里的 %q: Path 不应包括首页", page.Host)
				}
			}
		})
	}
}

func TestAdapterMatches(t *testing.T) {
	for _, p := range checked() {
		info := p.Info()
		for _, example := range info.Examples {
			req := httptest.NewRequest(http.MethodGet, example, nil)
			if !p.Matches(req.Host, req.URL.Path) {
				t.Errorf("%s 没有认领自己的示例 %s", info.Name, example)
			}
			// 认错网站时, 别的网站的内容会记到这个适配器名下。
			for _, host := range []string{"www.example.com", req.Host + ".example.net"} {
				if p.Matches(host, req.URL.Path) {
					t.Errorf("%s 认领了别的网站: %s%s", info.Name, host, req.URL.Path)
				}
			}
		}
	}
}

// 网站返回什么都可能: 出错的页面、改版后的内容、传坏的数据。适配器不能崩溃、不能报出条目, 也不能改动浏览器收到的内容。
func TestAdapterToleratesBadResponses(t *testing.T) {
	bodies := map[string]string{
		"empty":            "",
		"text":             "not what the adapter expects",
		"truncated json":   `{"data":{"items":[{"id":`,
		"unexpected types": `{"data":[1,"x",null],"items":{"a":[]},"result":"x","videoDetails":7,"aweme_list":"x","comments":{}}`,
		"null":             `null`,
		"html":             `<!doctype html><html><head><title>x</title></head><body><p>请先登录</p></body></html>`,
		"corrupt gzip":     "\x1f\x8b\x08\x00broken",
	}
	contentTypes := []string{"application/json", "text/html; charset=utf-8", ""}
	statuses := []int{http.StatusOK, http.StatusNoContent, http.StatusNotModified, http.StatusForbidden, http.StatusInternalServerError}
	for _, p := range checked() {
		t.Run(p.Info().Name, func(t *testing.T) {
			// 后台 goroutine 里的 panic 由 safeGo 接住并记进日志, 从日志里看有没有。
			var logged syncBuffer
			log.SetOutput(&logged)
			defer log.SetOutput(os.Stderr)
			s := newShell(p)
			for _, example := range p.Info().Examples {
				for name, body := range bodies {
					for _, contentType := range contentTypes {
						for _, status := range statuses {
							req := httptest.NewRequest(http.MethodGet, example, nil)
							req.Header.Set("Sec-Fetch-Dest", "document")
							resp := &http.Response{Request: req, StatusCode: status, ContentLength: int64(len(body)),
								Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body))}
							if name == "corrupt gzip" {
								resp.Header.Set("Content-Encoding", "gzip")
							}
							if _, early := p.OnRequest(req, nil); early != nil {
								continue // 适配器自己应答的地址, 不会有网站的响应
							}
							if out := p.OnResponse(resp, nil); out != nil {
								resp = out
							}
							if status == http.StatusOK && strings.Contains(example, "virtual_svg-icons-register") {
								continue // 视频号在这个脚本末尾加上自己的代码, 内容本来就会变
							}
							if got, err := io.ReadAll(resp.Body); err != nil || string(got) != body || resp.StatusCode != status {
								t.Errorf("%s: %s (%d, %q): 浏览器收到 %d %q, %v", example, name, status, contentType, resp.StatusCode, got, err)
							}
						}
					}
				}
			}
			s.wait(t, 0)
			if strings.Contains(logged.String(), "panic") {
				t.Errorf("后台处理时崩溃:\n%s", logged.String())
			}
		})
	}
}

// syncBuffer 是可以同时写与读的缓冲区。
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
