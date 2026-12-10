package app

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/unijogger/keep-downloader/internal/adapters"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// articleHTML 是一篇普通网站上的文章: 有导航、广告位和正文。
func articleHTML(title string) string {
	para := strings.Repeat("城市更新不必推倒重来。居民留下来了，老街也重新热闹起来，沿街的小店一家接一家开张。", 4)
	return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<title>` + title + ` - 示例周刊</title>
<meta property="og:title" content="` + title + `">
<meta property="og:image" content="/img/cover.jpg">
<meta property="og:site_name" content="示例周刊">
<meta name="author" content="林晓">
<meta name="description" content="三个老街区的改造案例。">
</head><body>
<nav><a href="/">首页</a> <a href="/about">关于</a></nav>
<div class="ad">广告</div>
<article><h1>` + title + `</h1>
<p>` + para + `</p><p>` + para + `</p><p>` + para + `</p>
<p><img src="/img/street.jpg" alt="老街"></p>
</article>
<footer>版权所有</footer>
</body></html>`
}

// webpageBridge 记下通用网页报出的条目与保存的页面。
type webpageBridge struct {
	sent     chan sdk.MediaInfo
	contents map[string][]byte
	marks    map[string]bool
}

func newWebpageBridge() (*webpageBridge, *sdk.Bridge) {
	wb := &webpageBridge{sent: make(chan sdk.MediaInfo, 4), contents: map[string][]byte{}, marks: map[string]bool{}}
	return wb, &sdk.Bridge{
		MediaIsMarked: func(k string) bool { return wb.marks[k] },
		MarkMedia:     func(k string) { wb.marks[k] = true },
		SaveContent:   func(id string, b []byte) { wb.contents[id] = b },
		Report:        func(m sdk.MediaInfo) { wb.sent <- m },
	}
}

func (wb *webpageBridge) next(t *testing.T) (sdk.MediaInfo, bool) {
	t.Helper()
	select {
	case m := <-wb.sent:
		return m, true
	case <-time.After(3 * time.Second):
		return sdk.MediaInfo{}, false
	}
}

func documentResponse(rawURL, contentType string, body []byte, hdr map[string]string) *http.Response {
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: req, Body: io.NopCloser(bytes.NewReader(body))}
	resp.Header.Set("Content-Type", contentType)
	return resp
}

func TestWebpageListsArticle(t *testing.T) {
	wb, bridge := newWebpageBridge()
	p := newWebpagePlugin(adapters.All())
	p.SetBridge(bridge)

	page := []byte(articleHTML("老街区的三个改造案例"))
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(page)
	_ = zw.Close()
	resp := documentResponse("https://news.example.com/2026/street.html", "text/html; charset=utf-8", gz.Bytes(), nil)
	resp.Header.Set("Content-Encoding", "gzip")

	out := p.OnResponse(resp, nil)
	if out == nil {
		t.Fatal("page was not handled")
	}
	// 浏览器拿到的仍是原样的压缩内容。
	if got, _ := io.ReadAll(out.Body); !bytes.Equal(got, gz.Bytes()) {
		t.Error("response body changed")
	}
	m, ok := wb.next(t)
	if !ok {
		t.Fatal("no item listed")
	}
	if m.Title != "老街区的三个改造案例" || m.Classify != "article" || m.Domain != "example.com" || m.SourcePlatform != "" {
		t.Errorf("item: %+v", m)
	}
	if m.Url != "https://news.example.com/2026/street.html" || m.CoverUrl != "https://news.example.com/img/cover.jpg" {
		t.Errorf("urls: %q %q", m.Url, m.CoverUrl)
	}
	if m.Author != "林晓" || m.Description != "三个老街区的改造案例。" {
		t.Errorf("author %q, description %q", m.Author, m.Description)
	}
	saved := string(wb.contents[m.Id])
	for _, want := range []string{"<h1>老街区的三个改造案例</h1>", "城市更新不必推倒重来", `<a href="https://news.example.com/2026/street.html">原网页</a>`, `src="https://news.example.com/img/street.jpg"`} {
		if !strings.Contains(saved, want) {
			t.Errorf("saved page is missing %q", want)
		}
	}
	for _, unwanted := range []string{"<nav", "广告", "版权所有"} {
		if strings.Contains(saved, unwanted) {
			t.Errorf("saved page still has %q", unwanted)
		}
	}

	// 同一网页再打开一次不重复列出。
	again := documentResponse("https://news.example.com/2026/street.html", "text/html", page, nil)
	if p.OnResponse(again, nil) != nil {
		t.Error("the same page was handled twice")
	}
}

func TestWebpageDecodesDeclaredCharset(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().String(strings.Replace(articleHTML("旧城散步路线"), `charset="utf-8"`, `charset="gbk"`, 1))
	if err != nil {
		t.Fatal(err)
	}
	m, page, ok := extractWebpage([]byte(gbk), "text/html", "https://www.example.cn/walk", nil)
	if !ok {
		t.Fatal("GBK page was not extracted")
	}
	if m.Title != "旧城散步路线" || !strings.Contains(string(page), "城市更新不必推倒重来") {
		t.Errorf("title %q", m.Title)
	}
}

func TestWebpageSkips(t *testing.T) {
	p := newWebpagePlugin(adapters.All())
	wb, bridge := newWebpageBridge()
	p.SetBridge(bridge)
	page := []byte(articleHTML("一篇文章"))

	for _, host := range []string{"mp.weixin.qq.com", "www.bilibili.com", "zhuanlan.zhihu.com", "www.linkedin.com", "www.youtube.com", "music.163.com", "stats.g.doubleclick.net"} {
		if p.Matches(host, "/") {
			t.Errorf("%s should be left to its own adapter or blocked", host)
		}
	}
	if p.Matches("www.google.com", "/search") || p.Matches("www.baidu.com", "/s") {
		t.Error("search result pages should be skipped")
	}
	// LinkedIn 的适配器只管个人主页, 文章当作普通网页。
	if !p.Matches("www.linkedin.com", "/pulse/some-article") || p.textSite("www.linkedin.com", "/pulse/some-article") != nil {
		t.Error("LinkedIn articles should be handled as ordinary pages")
	}
	// 专门适配器读不出时兜底的只有内容页。
	for path, want := range map[string]bool{
		"www.linkedin.com/in/example/": true, "www.linkedin.com/in/example/details/skills/": false, "www.linkedin.com/feed/": false,
		"www.zhihu.com/question/1/answer/2": true, "zhuanlan.zhihu.com/p/3": true, "www.zhihu.com/question/1": false, "www.zhihu.com/hot": false,
		"mp.weixin.qq.com/s": true, "mp.weixin.qq.com/s/AbC_1": true, "mp.weixin.qq.com/mp/profile_ext": false, "channels.weixin.qq.com/s": false,
	} {
		host, rest, _ := strings.Cut(path, "/")
		if p.Matches(host, "/"+rest) != want {
			t.Errorf("%s: want %v", path, want)
		}
	}
	for _, host := range []string{"news.qq.com", "www.example.com", "chat.example.ai"} {
		if !p.Matches(host, "/") {
			t.Errorf("%s should be handled", host)
		}
	}

	cases := map[string]*http.Response{
		"iframe":    documentResponse("https://a.example.com/1", "text/html", page, map[string]string{"Sec-Fetch-Dest": "iframe"}),
		"json":      documentResponse("https://a.example.com/2", "application/json", page, nil),
		"brotli":    documentResponse("https://a.example.com/3", "text/html", page, nil),
		"too short": documentResponse("https://a.example.com/4", "text/html", []byte("<html><body><p>hi</p></body></html>"), nil),
	}
	cases["brotli"].Header.Set("Content-Encoding", "br")
	for name, resp := range cases {
		if out := p.OnResponse(resp, nil); out != nil {
			if b, _ := io.ReadAll(out.Body); !bytes.Equal(b, page) && name != "too short" {
				t.Errorf("%s: body changed", name)
			}
		}
	}
	select {
	case m := <-wb.sent:
		t.Errorf("listed %q, want nothing", m.Url)
	case <-time.After(300 * time.Millisecond):
	}
}

// 经代理打开一个网页: 浏览器收到的内容不变, 网页出现在列表里, 下载后是提取出的正文。
func TestWebpageThroughProxy(t *testing.T) {
	page := []byte(articleHTML("在京都住了一个月"))
	var gotEncoding string
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEncoding = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if strings.Contains(gotEncoding, "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = zw.Write(page)
			_ = zw.Close()
			return
		}
		_, _ = w.Write(page)
	}))
	// 下载时取图片的客户端不信任测试证书, 握手失败是预期的, 不打印。
	origin.Config.ErrorLog = log.New(io.Discard, "", 0)
	origin.StartTLS()
	defer origin.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(origin.URL, "https://"))
	prev := mitmPorts
	mitmPorts = map[string]bool{port: true}
	t.Cleanup(func() { mitmPorts = prev })

	web := newWebpagePlugin(adapters.All())
	a := newTestApp(t, web)
	web.SetBridge(a.bridge(web.Info()))
	p := newProxy(a.ca, func() []sdk.Plugin { return a.adapters }, a.uiHandler(), func() *url.URL { return nil })
	pool := x509.NewCertPool()
	pool.AddCert(origin.Certificate())
	p.Tr.TLSClientConfig = &tls.Config{RootCAs: pool}
	srv := httptest.NewServer(p)
	defer srv.Close()

	proxyURL, _ := url.Parse(srv.URL)
	ours := x509.NewCertPool()
	ours.AddCert(a.ca.cert)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{RootCAs: ours}}}
	req, _ := http.NewRequest(http.MethodGet, origin.URL+"/kyoto", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	// 代理向源站要 gzip 并解压, 浏览器收到的是原文。
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, page) || gotEncoding != "gzip" {
		t.Errorf("browser got %d bytes, origin saw Accept-Encoding %q", len(got), gotEncoding)
	}

	var e entry
	for i := 0; i < 60; i++ {
		if list := a.store.list(); len(list) > 0 {
			e = list[0]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if e.Media.Title != "在京都住了一个月" || !e.Played || e.Media.OtherData[sdk.OtherKeyAdapter] != webpageName {
		t.Fatalf("listed: %+v", e)
	}

	// 下载: 存下的是提取出的正文, 记录里的来源是网站的域名。
	e.Media.CoverUrl = ""
	dir := t.TempDir()
	saved, err := a.saveEntry(t.Context(), e.Media, dir, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(saved)
	if !strings.Contains(string(b), "<h1>在京都住了一个月</h1>") || strings.Contains(string(b), "版权所有") {
		t.Error("saved page is not the extracted article")
	}
	if it := onlySaved(t, a); it.Kind != "article" || it.Source != "127.0.0.1" {
		t.Errorf("downloaded: %+v", it)
	}
}

// 「网页宽松」打开时, 2 KB 以上、结构不像文章的网页也提取正文; 关着时保持原来的判断。
func TestWebpageRelaxed(t *testing.T) {
	para := strings.Repeat("夜里值班的时候，窗外下着小雨，走廊的灯一盏一盏亮到天明，记下这一晚发生的几件小事。", 9)
	page := []byte(`<!doctype html><html><head><meta charset="utf-8"><title>值班手记</title></head><body>
<div class="nav">首页</div><div id="main"><h1>值班手记</h1><div class="text">` + para + `</div><div class="text">` + para + `</div></div></body></html>`)
	if len(page) < 2000 || looksLikeArticle(page, false) || !looksLikeArticle(page, true) {
		t.Fatalf("page of %d bytes: strict %v, relaxed %v", len(page), looksLikeArticle(page, false), looksLikeArticle(page, true))
	}
	if looksLikeArticle(bytes.Repeat([]byte("x"), 1999), true) {
		t.Error("pages under 2 KB should still be skipped")
	}

	relax := false
	p := newWebpagePlugin(adapters.All())
	p.relax = func() bool { return relax }
	wb, bridge := newWebpageBridge()
	p.SetBridge(bridge)
	p.OnResponse(documentResponse("https://notes.example.com/1", "text/html; charset=utf-8", page, nil), nil)
	select {
	case m := <-wb.sent:
		t.Fatalf("listed %q with the strict check", m.Url)
	case <-time.After(300 * time.Millisecond):
	}
	relax = true
	p.OnResponse(documentResponse("https://notes.example.com/2", "text/html; charset=utf-8", page, nil), nil)
	m, ok := wb.next(t)
	if !ok || m.Title != "值班手记" || !m.Played {
		t.Fatalf("relaxed page not listed: %v %+v", ok, m)
	}
}
