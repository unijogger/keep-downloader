package adapters

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// shell 是测试用的外壳: 像真的外壳那样把请求与响应交给适配器, 记下它报出的条目与正文。
type shell struct {
	plugin sdk.Plugin

	mu       sync.Mutex
	items    []sdk.MediaInfo
	contents map[string]string // 键是条目的 Id
}

// newShell 装上适配器 p。
func newShell(p sdk.Plugin) *shell {
	s := &shell{plugin: p, contents: map[string]string{}}
	b := newTestBridge(nil)
	b.Report = func(m sdk.MediaInfo) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.items = append(s.items, sdk.Complete(m, p.Info()))
	}
	b.SaveContent = func(id string, data []byte) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.contents[id] = string(data)
	}
	p.SetBridge(b)
	return s
}

// get 模拟浏览器请求 url、网站返回 body。适配器不认领这个地址, 或者改动了浏览器收到的内容时, 测试失败。
func (s *shell) get(t *testing.T, url, contentType, body string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	if strings.HasPrefix(contentType, "text/html") {
		req.Header.Set("Sec-Fetch-Dest", "document")
	}
	if !s.plugin.Matches(req.Host, req.URL.Path) {
		t.Fatalf("%s 没有认领 %s", s.plugin.Info().Name, url)
	}
	s.plugin.OnRequest(req, nil)
	resp := &http.Response{Request: req, StatusCode: http.StatusOK, ContentLength: int64(len(body)),
		Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body))}
	s.plugin.OnResponse(resp, nil)
	if got, err := io.ReadAll(resp.Body); err != nil || string(got) != body {
		t.Errorf("%s: 浏览器收到的内容变了 (%d 字节, 原来 %d 字节): %v", url, len(got), len(body), err)
	}
}

// wait 等适配器报出 n 条, 返回它们; 多报了也算失败。适配器可以在后台报出条目。
func (s *shell) wait(t *testing.T, n int) []sdk.MediaInfo {
	t.Helper()
	count := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.items) }
	for end := time.Now().Add(3 * time.Second); count() < n && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) != n {
		t.Fatalf("报出了 %d 条, 应为 %d 条: %+v", len(s.items), n, s.items)
	}
	return append([]sdk.MediaInfo(nil), s.items...)
}

// newTestBridge 返回一个函数齐全的 Bridge: Report 的条目收集到 sink (可以为 nil), 去重标记照常工作,
// 其余的什么都不做。要检查的函数在测试里换掉。
func newTestBridge(sink *[]sdk.MediaInfo) *sdk.Bridge {
	var mu sync.Mutex
	marked := map[string]bool{}
	contents := map[string][]byte{}
	return &sdk.Bridge{
		Report: func(m sdk.MediaInfo) {
			mu.Lock()
			defer mu.Unlock()
			if sink != nil {
				*sink = append(*sink, m)
			}
		},
		ReportViewed: func(sdk.MediaInfo) {},
		MarkPlayed:   func(string) {},
		UpdateMedia:  func(sdk.MediaInfo) {},
		MediaIsMarked: func(k string) bool {
			mu.Lock()
			defer mu.Unlock()
			return marked[k]
		},
		MarkMedia: func(k string) {
			mu.Lock()
			defer mu.Unlock()
			marked[k] = true
		},
		SaveContent: func(id string, data []byte) {
			mu.Lock()
			defer mu.Unlock()
			contents[id] = data
		},
		GetContent: func(id string) ([]byte, bool) {
			mu.Lock()
			defer mu.Unlock()
			c, ok := contents[id]
			return c, ok
		},
		EnrichBySession: func(string, sdk.CommentEnrichment) {},
		SaveCookies:     func(string, string) {},
		GetResType:      func(string) (bool, bool) { return true, true },
		TypeSuffix: func(mime string) (string, string) {
			kind, _, _ := strings.Cut(mime, "/")
			return kind, ""
		},
		Log: func(string) {},
	}
}
