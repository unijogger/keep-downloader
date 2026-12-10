package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/adapters"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

func TestClassifyResource(t *testing.T) {
	for _, c := range []struct {
		ct, path string
		ok       bool
		classify string
		suffix   string
	}{
		{"image/jpeg", "/a/photo", true, "image", ".jpg"},
		{"image/jpeg", "/a/photo.JPEG", true, "image", ".jpeg"},
		{"image/webp; charset=binary", "/a.webp", true, "image", ".webp"},
		{"image/png", "/a.jpg", true, "image", ".png"}, // 扩展名与类型不符时按类型
		{"video/mp4", "/v/clip.m4v", true, "video", ".m4v"},
		{"audio/mpeg", "/song", true, "audio", ".mp3"},
		{"application/vnd.apple.mpegurl", "/live/index.m3u8", true, "video", ".m3u8"},
		{"application/pdf", "/paper", true, "document", ".pdf"},
		{"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "/x", true, "document", ".docx"},
		{"application/vnd.ms-excel", "/x.xls", true, "document", ".xls"},
		{"application/vnd.openxmlformats-officedocument.presentationml.presentation", "/x", true, "document", ".pptx"},
		{"application/octet-stream", "/files/movie.mp4", true, "video", ".mp4"},
		{"application/octet-stream", "/files/blob.bin", false, "", ""},
		{"text/html; charset=utf-8", "/page", false, "", ""},
		{"application/json", "/api", false, "", ""},
		{"image/x-icon", "/favicon.ico", false, "", ""},
		{"video/mp2t", "/seg-1.ts", false, "", ""},
		{"video/mp4", "/seg-1.m4s", false, "", ""},
		{"", "/x.mp4", false, "", ""},
	} {
		got, ok := classifyResource(c.ct, c.path)
		if ok != c.ok || got.classify != c.classify || got.suffix != c.suffix {
			t.Errorf("%q %q: got %+v %v", c.ct, c.path, got, ok)
		}
	}
}

// readSpy 记下正文有没有被读过。
type readSpy struct {
	io.Reader
	read bool
}

func (s *readSpy) Read(p []byte) (int, error) { s.read = true; return s.Reader.Read(p) }
func (s *readSpy) Close() error               { return nil }

func resourceResponse(rawURL, contentType, dest string, status int, body io.ReadCloser) *http.Response {
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	req.Header.Set("Sec-Fetch-Dest", dest)
	req.Header.Set("Referer", "https://site.example/post")
	resp := &http.Response{StatusCode: status, Header: http.Header{}, Request: req, Body: body, ContentLength: -1}
	resp.Header.Set("Content-Type", contentType)
	return resp
}

// newResourceApp 像 New 一样装好适配器: 一个认领 127.0.0.1 的专门适配器, 再是通用网页与其它资源。
func newResourceApp(t *testing.T) (*App, *resourcePlugin) {
	t.Helper()
	a := newTestApp(t)
	res := newResourcePlugin(append(adapters.All(), fakeAdapter{}), a.store, a.downloadClient)
	a.adapters = []sdk.Plugin{fakeAdapter{}, newWebpagePlugin(adapters.All()), res}
	for _, p := range a.adapters {
		p.SetBridge(a.bridge(p.Info()))
	}
	return a, res
}

func TestResourceCapture(t *testing.T) {
	a, res := newResourceApp(t)
	png := testPNG(t, 320, 200)
	imageURL := "https://img.example.com/a/%E7%85%A7%E7%89%87.png?w=800"

	// 专门适配器认领的请求与广告域名不看。
	if res.Matches("127.0.0.1", "/x.png") || res.Matches("stats.g.doubleclick.net", "/p.gif") || !res.Matches("img.example.com", "/a.png") {
		t.Error("Matches should skip claimed and ad hosts")
	}

	// 图片: 读出正文存下, 浏览器收到的内容不变; 页面加载的图片不算看过。
	resp := resourceResponse(imageURL, "image/png", "image", 200, io.NopCloser(bytes.NewReader(png)))
	if res.OnResponse(resp, nil) != nil {
		t.Fatal("resources must not take over the response")
	}
	if got, _ := io.ReadAll(resp.Body); !bytes.Equal(got, png) {
		t.Fatal("browser got different image bytes")
	}
	list := a.store.list()
	if len(list) != 1 {
		t.Fatalf("listed %d", len(list))
	}
	img := list[0]
	if img.Media.Classify != "image" || img.Media.Suffix != ".png" || img.Media.Size != float64(len(png)) ||
		img.Media.Domain != "site.example" || img.Media.Width != 320 || img.Media.Height != 200 || img.Played || !img.Preview || !img.Asset {
		t.Errorf("image entry: %+v", img)
	}
	if data, ok := a.store.preview(img.Media.Id); !ok || !bytes.Equal(data, png) {
		t.Error("image bytes not kept for the preview")
	}
	if !strings.Contains(img.Media.OtherData[sdk.OtherKeyHeaders], "site.example") {
		t.Error("request headers not kept for replay")
	}
	if entryTitle(img.Media) != "照片.png" || fileBase(img.Media, defaultFilenameLen, false) != "照片" {
		t.Errorf("title %q, file base %q", entryTitle(img.Media), fileBase(img.Media, defaultFilenameLen, false))
	}

	// 同一地址只列出一次。
	res.OnResponse(resourceResponse(imageURL, "image/png", "image", 200, io.NopCloser(bytes.NewReader(png))), nil)
	if len(a.store.list()) != 1 {
		t.Error("same address listed twice")
	}

	// 追踪像素与过小的图片不列出, 浏览器照常收到。
	tiny := []byte("GIF89a\x01\x00\x01\x00")
	resp = resourceResponse("https://img.example.com/pixel.gif", "image/gif", "image", 200, io.NopCloser(bytes.NewReader(tiny)))
	res.OnResponse(resp, nil)
	if got, _ := io.ReadAll(resp.Body); !bytes.Equal(got, tiny) || len(a.store.list()) != 1 {
		t.Error("tiny image listed or changed")
	}

	// 视频: 不读正文, 大小取自 Content-Range; 媒体元素在拉取, 算看过。
	spy := &readSpy{Reader: strings.NewReader("video bytes")}
	resp = resourceResponse("https://media.example.com/v/clip.mp4", "video/mp4", "video", 206, spy)
	resp.Header.Set("Content-Range", "bytes 0-10/52428800")
	res.OnResponse(resp, nil)
	if spy.read {
		t.Error("video body was read")
	}
	v := a.store.list()[0]
	if v.Media.Classify != "video" || v.Media.Size != 52428800 || !v.Played || v.Preview || v.Asset {
		t.Errorf("video entry: %+v", v)
	}

	// 专门适配器已经报出的地址 (同一个去重标记) 不再列出; 网页交给通用网页。
	a.store.mark(sdk.Md5("https://cdn.example.com/song.m4a"))
	res.OnResponse(resourceResponse("https://cdn.example.com/song.m4a", "audio/mp4", "audio", 200, io.NopCloser(strings.NewReader("x"))), nil)
	res.OnResponse(resourceResponse("https://news.example.com/", "text/html", "document", 200, io.NopCloser(strings.NewReader("<html>"))), nil)
	if len(a.store.list()) != 2 {
		t.Errorf("listed %d, want 2", len(a.store.list()))
	}

	// 直接打开的 PDF 算看过; m3u8 记作视频的播放列表。
	res.OnResponse(resourceResponse("https://docs.example.com/paper.pdf", "application/pdf", "document", 200, io.NopCloser(strings.NewReader("%PDF"))), nil)
	res.OnResponse(resourceResponse("https://media.example.com/hls/index.m3u8", "application/vnd.apple.mpegurl", "empty", 200, io.NopCloser(strings.NewReader("#EXTM3U"))), nil)
	list = a.store.list()
	if pl, pdf := list[0], list[1]; pl.Media.OtherData["media_kind"] != "m3u8" || pl.Played || pdf.Media.Classify != "document" || !pdf.Played || pdf.Media.Domain != "example.com" {
		t.Errorf("playlist %+v\npdf %+v", pl, pdf)
	}

	// 有适配器报出音视频的网站, 音视频不在这里列出, 不管认不认得出 CDN; 图片照常列出。
	n := len(a.store.list())
	resp = resourceResponse("https://sns-video-hw.xhscdn.com/stream/1.mp4", "video/mp4", "video", 206, io.NopCloser(strings.NewReader("x")))
	resp.Request.Header.Del("Referer")
	res.OnResponse(resp, nil)
	resp = resourceResponse("https://new-cdn.example.net/2.mp4", "video/mp4", "video", 206, io.NopCloser(strings.NewReader("x")))
	resp.Request.Header.Set("Referer", "https://www.xiaohongshu.com/")
	res.OnResponse(resp, nil)
	if len(a.store.list()) != n {
		t.Error("video from a site with its own adapter listed again")
	}

	// 本程序窗口里显示的封面不带来源页, 不算素材; 网页里的同一张图照常列出。
	a.store.add(sdk.MediaInfo{Id: "v", CoverUrl: "http://i.example.com/cover.png"}, true)
	for i, referer := range []string{"", "https://site.example/"} {
		resp = resourceResponse("https://i.example.com:443/cover.png", "image/png", "image", 200, io.NopCloser(bytes.NewReader(png)))
		resp.Request.Header.Set("Referer", referer)
		res.OnResponse(resp, nil)
		if got := len(a.store.list()); got != n+1+i {
			t.Errorf("cover with referer %q: %d listed, want %d", referer, got, n+1+i)
		}
	}

	// 清空「可下载」不动素材, 图片不会再列一遍; 清空素材时一并丢掉截下的图片, 之后可以重新列出。
	again := func() {
		res.OnResponse(resourceResponse(imageURL, "image/png", "image", 200, io.NopCloser(bytes.NewReader(png))), nil)
	}
	a.store.clear(false)
	again()
	if l := a.store.list(); len(l) != 2 || !l[0].Asset || !l[1].Asset {
		t.Errorf("after clearing downloads: %+v", l)
	}
	a.store.clear(true)
	if _, ok := a.store.preview(img.Media.Id); ok || len(a.store.list()) != 0 {
		t.Error("assets or previews survived clear")
	}
	again()
	if len(a.store.list()) != 1 {
		t.Error("image not listed again after clearing assets")
	}
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range m.Pix {
		m.Pix[i] = byte(i * 31 >> 3)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestImageSize(t *testing.T) {
	webp := func(kind string, data ...byte) []byte {
		return append([]byte("RIFF\x00\x00\x00\x00WEBP"+kind+"\x00\x00\x00\x00"), append(data, make([]byte, 16)...)...)
	}
	ispe := func(w, h byte) string {
		return "ispe\x00\x00\x00\x00\x00\x00" + string([]byte{w, 0}) + "\x00\x00" + string([]byte{h, 0})
	}
	for name, c := range map[string]struct {
		data []byte
		w, h int
	}{
		"png":       {testPNG(t, 30, 20), 30, 20},
		"webp vp8x": {webp("VP8X", 0, 0, 0, 0, 0x7f, 0x07, 0, 0x37, 0x04, 0), 1920, 1080},
		"webp vp8l": {webp("VP8L", 0x2f, 0x3f, 0xc1, 0x31, 0), 320, 200},
		"webp vp8":  {webp("VP8 ", 0, 0, 0, 0x9d, 0x01, 0x2a, 0x80, 0x02, 0xe0, 0x01), 640, 480},
		"avif":      {[]byte("\x00\x00\x00\x20ftypavif" + ispe(1, 1) + ispe(4, 3)), 1024, 768},
		"svg":       {[]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0, 0},
		"short":     {[]byte("RIFF"), 0, 0},
	} {
		if w, h := imageSize(c.data); w != c.w || h != c.h {
			t.Errorf("%s: %d×%d, want %d×%d", name, w, h, c.w, c.h)
		}
	}
}

// 图片再多也只挤掉图片, 不挤掉可下载的内容。
func TestAssetsHaveTheirOwnLimit(t *testing.T) {
	s := newStore()
	s.add(sdk.MediaInfo{Id: "video", Classify: "video"}, true)
	for i := range maxAssets + 5 {
		s.add(sdk.MediaInfo{Id: fmt.Sprint(i), Classify: "image", OtherData: map[string]string{sdk.OtherKeyAdapter: resourcesName}}, false)
	}
	if _, ok := s.get("video"); !ok || len(s.list()) != maxAssets+1 {
		t.Errorf("video kept %v, %d listed", ok, len(s.list()))
	}
	if _, ok := s.get("4"); ok {
		t.Error("oldest images not dropped")
	}
}

func TestResourceSave(t *testing.T) {
	var cookie string
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, "#EXTM3U\r\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\r\n#EXTINF:4,\r\nseg-1.ts\r\n#EXTINF:4,\r\n/abs/seg-2.ts\r\n")
	}))
	defer src.Close()
	a, _ := newResourceApp(t)

	// 截下了正文的图片直接写出, 不访问源站。
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 1000)...)
	a.store.savePreview("img", png)
	a.store.add(sdk.MediaInfo{Id: "img", Url: "http://127.0.0.1:1/gone.png", Classify: "image", Suffix: ".png",
		OtherData: map[string]string{sdk.OtherKeyAdapter: resourcesName}}, false)
	if err := a.startSave("img"); err != nil {
		t.Fatal(err)
	}
	if e := waitSaved(t, a, "img"); e.State != "saved" || filepath.Base(e.Path) != "gone.png" {
		t.Fatalf("image: %s %s %s", e.State, e.Error, e.Path)
	} else if got, _ := os.ReadFile(e.Path); !bytes.Equal(got, png) {
		t.Error("saved image differs from the captured bytes")
	}

	// m3u8: 带着当时的请求头重新取, 相对地址改成完整地址。
	headers, _ := json.Marshal(map[string][]string{"Cookie": {"sid=1"}, "Range": {"bytes=0-"}})
	a.store.add(sdk.MediaInfo{Id: "hls", Url: src.URL + "/hls/index.m3u8", Classify: "video", Suffix: ".m3u8",
		OtherData: map[string]string{sdk.OtherKeyAdapter: resourcesName, "media_kind": "m3u8", sdk.OtherKeyHeaders: string(headers)}}, false)
	if err := a.startSave("hls"); err != nil {
		t.Fatal(err)
	}
	e := waitSaved(t, a, "hls")
	if e.State != "saved" {
		t.Fatalf("playlist: %s %s", e.State, e.Error)
	}
	out, _ := os.ReadFile(e.Path)
	for _, want := range []string{`URI="` + src.URL + `/hls/key.bin"`, src.URL + "/hls/seg-1.ts", src.URL + "/abs/seg-2.ts", "#EXTINF:4,"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("saved playlist lacks %q:\n%s", want, out)
		}
	}
	if cookie != "sid=1" {
		t.Errorf("cookie not replayed: %q", cookie)
	}
}

// 截下的图片经 /api/items/{id}/preview 取; 经网络来的请求只接受回环地址。
func TestPreviewRoute(t *testing.T) {
	a := newTestApp(t)
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 600)...)
	a.store.savePreview("p", png)
	a.store.add(sdk.MediaInfo{Id: "p", Classify: "image", ContentType: "image/png"}, false)
	a.store.savePreview("fake", []byte("<html><script>alert(1)</script></html>"))
	a.store.add(sdk.MediaInfo{Id: "fake", Classify: "image", ContentType: "text/html"}, false)

	get := func(h http.Handler, remote, id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8866/api/items/"+id+"/preview", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := get(a.uiHandler(), "127.0.0.1:50000", "p")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), png) ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("preview: %d %v", rec.Code, rec.Header())
	}
	if rec := get(a.uiHandler(), "192.0.2.1:1234", "p"); rec.Code != http.StatusForbidden {
		t.Errorf("non-loopback: %d", rec.Code)
	}
	if rec := get(a.WindowHandler(), "192.0.2.1:1234", "p"); rec.Code != 200 {
		t.Errorf("window: %d", rec.Code)
	}
	if rec := get(a.uiHandler(), "127.0.0.1:50000", "fake"); rec.Code != http.StatusNotFound {
		t.Errorf("non-image content served: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := get(a.uiHandler(), "127.0.0.1:50000", "missing"); rec.Code != http.StatusNotFound {
		t.Errorf("missing: %d", rec.Code)
	}
}

// 截下的图片合计超出上限时先丢最早的, 条目的 Preview 随之更新; 条目被挤出列表时一并丢掉。
func TestPreviewBudget(t *testing.T) {
	prev := maxPreviewTotal
	maxPreviewTotal = 2500
	t.Cleanup(func() { maxPreviewTotal = prev })
	s := newStore()
	for _, id := range []string{"a", "b", "c"} {
		s.savePreview(id, bytes.Repeat([]byte{1}, 1000))
		s.add(sdk.MediaInfo{Id: id}, false)
	}
	if _, ok := s.preview("a"); ok {
		t.Error("oldest preview kept over the budget")
	}
	if e, _ := s.get("a"); e.Preview {
		t.Error("entry still claims a preview")
	}
	if e, _ := s.get("c"); !e.Preview || s.previewBytes != 2000 {
		t.Errorf("newest preview: %+v, total %d", e, s.previewBytes)
	}
	s.savePreview("big", make([]byte, maxPreviewBytes+1))
	if _, ok := s.preview("big"); ok {
		t.Error("oversized image kept")
	}
}

// 刚浏览的图集移到最前面并算看过; 「刚浏览」只留在最近一个上。
func TestStoreView(t *testing.T) {
	s := newStore()
	s.add(sdk.MediaInfo{Id: "g1"}, false)
	s.add(sdk.MediaInfo{Id: "v"}, false)
	s.view(sdk.MediaInfo{Id: "g1"})
	l := s.list()
	if l[0].Media.Id != "g1" || !l[0].Played || !l[0].JustViewed || len(l) != 2 {
		t.Fatalf("after first view: %+v", l)
	}
	ch := s.subscribe()
	defer s.unsubscribe(ch)
	s.view(sdk.MediaInfo{Id: "g2"}) // 还不在列表里的先加入
	l = s.list()
	if len(l) != 3 || l[0].Media.Id != "g2" || !l[0].JustViewed || l[1].Media.Id != "g1" || l[1].JustViewed || !l[1].Played {
		t.Fatalf("after second view: %+v", l)
	}
	// 先去掉 g1 的标记, 再告诉界面把 g2 移到最前面。
	if ev := <-ch; ev.Type != "entry" || ev.Data.(entry).Media.Id != "g1" {
		t.Errorf("first event: %+v", ev)
	}
	if ev := <-ch; ev.Type != "viewed" || ev.Data.(entry).Media.Id != "g2" {
		t.Errorf("second event: %+v", ev)
	}
}

// 看没看过由适配器判断, 外壳不再按类型推测; ReportViewed 的图集移到最前面。
func TestBridgeKeepsAdapterPlayed(t *testing.T) {
	a := newTestApp(t)
	b := a.bridge(sdk.Info{Name: "x"})
	b.Report(sdk.MediaInfo{Id: "art", Classify: "article"})
	b.Report(sdk.MediaInfo{Id: "song", Classify: "audio", Played: true})
	b.ReportViewed(sdk.MediaInfo{Id: "gal", Classify: "article", OtherData: map[string]string{"media_kind": "gallery"}})
	if e, _ := a.store.get("art"); e.Played {
		t.Error("article marked played without the adapter saying so")
	}
	if e, _ := a.store.get("song"); !e.Played {
		t.Error("adapter's Played dropped")
	}
	if l := a.store.list(); l[0].Media.Id != "gal" || !l[0].JustViewed || !l[0].Played {
		t.Errorf("viewed gallery: %+v", l[0])
	}
}

func TestListSwitchesAndBatchSave(t *testing.T) {
	a := newTestApp(t)
	h := a.WindowHandler()
	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://wails.localhost"+path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		return rec.Code, v
	}

	// 网页宽松存进设置文件, 其它设置照旧保存时不受影响。
	if c, v := post("/api/relax-webpage", `{"on":true}`); c != 200 || v["settings"].(map[string]any)["relax_webpage"] != true {
		t.Errorf("relax on: %d %v", c, v["settings"])
	}
	if c, _ := post("/api/settings", fmt.Sprintf(`{"save_dir":%q}`, a.cfg.get().SaveDir)); c != 200 {
		t.Errorf("settings: %d", c)
	}
	if cfg, err := loadConfig(a.dataDir); err != nil || !cfg.get().RelaxWebpage {
		t.Errorf("relax_webpage not persisted: %v", err)
	}

	// 批量下载报告开始与跳过的条数。
	a.store.add(sdk.MediaInfo{Id: "done", Classify: "video"}, true)
	a.store.update("done", func(e *entry) { e.State = "saved" })
	a.store.add(sdk.MediaInfo{Id: "new", Classify: "video", Title: "x"}, true)
	if c, v := post("/api/items/save-many", `{"ids":["done","new","gone"]}`); c != 200 || v["started"] != 1.0 || v["skipped"] != 1.0 {
		t.Errorf("save-many: %d %v", c, v)
	}
	waitSaved(t, a, "new")
}
