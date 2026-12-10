package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elazarl/goproxy"

	"github.com/unijogger/keep-downloader/internal/adapters"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

func newTestApp(t *testing.T, plugins ...sdk.Plugin) *App {
	t.Helper()
	dir := t.TempDir()
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.update(func(c *Config) { c.SaveDir = filepath.Join(dir, "saved") }); err != nil {
		t.Fatal(err)
	}
	ca, err := loadOrCreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	a := &App{
		version: "1.0.0", dataDir: dir, addr: "127.0.0.1:8866", cfg: cfg, store: newStore(), ca: ca,
		ctx: ctx, stop: stop, jobs: map[string]context.CancelFunc{}, adapters: plugins,
		saves: newSaveQueue(maxSaves), library: newLibrary(filepath.Join(dir, libraryFile)),
	}
	a.sysProxy = newSysProxy(dir, a.addr)
	return a
}

// 各适配器认领的典型地址都要有适配器认领, 并且会被解密; 解密按端口决定, 与网站无关。
func TestMITMCoversAdapters(t *testing.T) {
	samples := [][2]string{
		{"channels.weixin.qq.com", "/web/pages/feed"},
		{"finder.video.qq.com", "/251/20302/stodownload"},
		{"res.wx.qq.com", "/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.publish.js"},
		{"mp.weixin.qq.com", "/s/abc"},
		{"www.douyin.com", "/aweme/v1/web/aweme/detail/"},
		{"v26-web.douyinvod.com", "/video/tos/x"},
		{"www.bilibili.com", "/video/BV1xx411c7mD"},
		{"api.bilibili.com", "/x/web-interface/view"},
		{"upos-sz-mirrorcos.bilivideo.com", "/upgcxcode/1/2/3.m4s"},
		{"upos-hz-mirrorakam.akamaized.net", "/upgcxcode/1/2/3.m4s"},
		{"www.xiaohongshu.com", "/explore/abc"},
		{"www.youtube.com", "/youtubei/v1/player"},
		{"youtubei.googleapis.com", "/youtubei/v1/player"},
		{"rr1---sn-abc.googlevideo.com", "/videoplayback"},
		{"www.zhihu.com", "/question/1/answer/2"},
		{"zhuanlan.zhihu.com", "/p/123"},
		{"www.linkedin.com", "/in/example/"},
		{"music.163.com", "/weapi/song/enhance/player/url"},
	}
	all := adapters.All()
	for _, s := range samples {
		claimed := false
		for _, p := range all {
			if p.Matches(s[0], s[1]) {
				claimed = true
			}
		}
		if !claimed {
			t.Errorf("no adapter claims %s%s (sample out of date?)", s[0], s[1])
		}
		if !needsMITM(s[0] + ":443") {
			t.Errorf("%s is claimed by an adapter but not decrypted", s[0])
		}
	}
	for host, want := range map[string]bool{
		"www.example.com:443": true, "news.qq.com:443": true, "www.example.com": true,
		"www.example.com:8443": false, "mail.example.com:993": false, "git.example.com:22": false,
	} {
		if got := needsMITM(host); got != want {
			t.Errorf("needsMITM(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestSaveLinkedInProfile(t *testing.T) {
	adapter := &adapters.LinkedInPlugin{}
	if adapter.Matches("www.linkedin.com", "/company/example/") ||
		adapter.Matches("www.linkedin.com", "/in/example/details/experience/") {
		t.Fatal("LinkedIn profile adapter matches other pages")
	}
	a := newTestApp(t, adapter)
	adapter.SetBridge(a.bridge(adapter.Name()))
	req := httptest.NewRequest(http.MethodGet, "https://cn.linkedin.com:443/in/example/?trk=sample", nil)
	req.Header.Set("Accept-Encoding", "br")
	req.Header.Set("Sec-Fetch-Dest", "empty") // 经 Service Worker 转发的主页
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	adapter.OnRequest(req, nil)
	if req.Header.Get("Accept-Encoding") != "gzip" {
		t.Fatal("profile navigation did not request supported compression")
	}

	fixture, err := os.ReadFile("../adapters/linkedinprofile/testdata/profile.html")
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write(fixture); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		resp := &http.Response{Request: req, StatusCode: http.StatusOK, Header: http.Header{
			"Content-Type": {"text/html; charset=utf-8"}, "Content-Encoding": {"gzip"},
		}, ContentLength: int64(compressed.Len()), Body: io.NopCloser(bytes.NewReader(compressed.Bytes()))}
		if adapter.OnResponse(resp, nil) != resp {
			t.Fatal("profile response was not captured")
		}
		forwarded, err := io.ReadAll(resp.Body)
		if err != nil || !bytes.Equal(forwarded, compressed.Bytes()) || resp.Header.Get("Content-Encoding") != "gzip" {
			t.Fatal("profile response changed on the way to the browser")
		}
	}
	items := a.store.list()
	if len(items) != 1 || !items[0].Played {
		t.Fatalf("opened profile should appear once: %+v", items)
	}
	entry := items[0].Media
	if entry.Title != "示例用户" || entry.SourcePlatform != "linkedin" ||
		entry.CanonicalURL != "https://www.linkedin.com/in/example/" || entry.OtherData["location"] != "上海, 中国" {
		t.Fatalf("unexpected profile metadata: %+v", entry)
	}
	saved, err := a.saveEntry(t.Context(), entry, t.TempDir(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`<meta charset="utf-8">`, "<h2>工作经历</h2>", "<h2>教育经历</h2>", "<h2>技能</h2>"} {
		if !bytes.Contains(page, []byte(text)) {
			t.Errorf("saved page is missing %q", text)
		}
	}
}

// fakeAdapter 认领 127.0.0.1: /hook 由它直接应答, /page 的正文被它改写。
type fakeAdapter struct{}

func (fakeAdapter) Name() string                { return "fake" }
func (fakeAdapter) Category() sdk.Category      { return sdk.CategorySpecific }
func (fakeAdapter) SetBridge(*sdk.Bridge)       {}
func (fakeAdapter) Matches(host, _ string) bool { return host == "127.0.0.1" }
func (fakeAdapter) OnRequest(r *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if r.URL.Path == "/hook" {
		return r, goproxy.NewResponse(r, "text/plain", http.StatusOK, "hooked")
	}
	return nil, nil
}
func (fakeAdapter) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	if resp.Request.URL.Path != "/page" {
		return nil
	}
	b, _ := io.ReadAll(resp.Body)
	b = bytes.ReplaceAll(b, []byte("origin"), []byte("rewritten"))
	resp.Body = io.NopCloser(bytes.NewReader(b))
	resp.ContentLength = int64(len(b))
	resp.Header.Del("Content-Length")
	return resp
}

func TestProxyDecryptsHTTPSPorts(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "origin "+r.URL.Path)
	}))
	defer origin.Close()
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "other "+r.URL.Path)
	}))
	defer other.Close()

	// 测试服务器不在 443 端口上: 把 origin 的端口当作 HTTPS 端口, other 的不算。
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(origin.URL, "https://"))
	prev := mitmPorts
	mitmPorts = map[string]bool{port: true}
	t.Cleanup(func() { mitmPorts = prev })

	a := newTestApp(t, fakeAdapter{})
	p := newProxy(a.ca, func() []sdk.Plugin { return a.adapters }, a.uiHandler(), func() *url.URL { return nil })
	originPool := x509.NewCertPool()
	originPool.AddCert(origin.Certificate())
	originPool.AddCert(other.Certificate())
	p.Tr.TLSClientConfig = &tls.Config{RootCAs: originPool}
	srv := httptest.NewServer(p)
	defer srv.Close()

	proxyURL, _ := url.Parse(srv.URL)
	ours := x509.NewCertPool()
	ours.AddCert(a.ca.cert)
	client := &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{RootCAs: ours},
	}}
	get := func(c *http.Client, u string) (string, *http.Response) {
		t.Helper()
		resp, err := c.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b), resp
	}

	// HTTPS 端口上的连接: 证书由本机根证书签发, 适配器能应答和改写。
	if body, _ := get(client, origin.URL+"/hook"); body != "hooked" {
		t.Errorf("hook: %q", body)
	}
	if body, _ := get(client, origin.URL+"/page"); body != "rewritten /page" {
		t.Errorf("page: %q", body)
	}

	// 其它端口: 原样转发, 客户端看到的是源站自己的证书。
	tunnelClient := &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{RootCAs: originPool, ServerName: "example.com"},
	}}
	body, resp := get(tunnelClient, other.URL+"/page")
	if body != "other /page" {
		t.Errorf("tunnel body: %q", body)
	}
	if issuer := resp.TLS.PeerCertificates[0].Issuer.CommonName; issuer == caCommonName {
		t.Error("connection on another port was decrypted")
	}
}

func TestUIRejectsForeignRequests(t *testing.T) {
	a := newTestApp(t)
	h := a.uiHandler()
	do := func(method, host, path string, hdr map[string]string, body string) int {
		req := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
		req.Host = host
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := do("GET", "127.0.0.1:8866", "/api/ping", nil, ""); c != 200 {
		t.Errorf("ping: %d", c)
	}
	if c := do("GET", "localhost:8866", "/", nil, ""); c != 200 {
		t.Errorf("index via localhost: %d", c)
	}
	if c := do("GET", "evil.example:8866", "/api/items", nil, ""); c != 403 {
		t.Errorf("rebinding host: %d", c)
	}
	if c := do("POST", "127.0.0.1:8866", "/api/items/clear", nil, "{}"); c != 403 {
		t.Errorf("post without header: %d", c)
	}
	if c := do("POST", "127.0.0.1:8866", "/api/items/clear", map[string]string{"X-Keep-Downloader": "1", "Origin": "https://evil.example"}, "{}"); c != 403 {
		t.Errorf("foreign origin: %d", c)
	}
	if c := do("POST", "127.0.0.1:8866", "/api/items/clear", map[string]string{"X-Keep-Downloader": "1", "Origin": "http://127.0.0.1:8866"}, "{}"); c != 200 {
		t.Errorf("own origin: %d", c)
	}
}

func TestStore(t *testing.T) {
	s := newStore()
	ch := s.subscribe()
	defer s.unsubscribe(ch)
	s.add(sdk.MediaInfo{Id: "a", Url: "https://finder.video.qq.com/x?encfilekey=KEY1&token=t"}, false)
	s.add(sdk.MediaInfo{Id: "a"}, false) // 重复的 Id 不再加入
	// 同一条视频换了签名地址: 仍是一条, 播放按新地址认。
	s.add(sdk.MediaInfo{Id: "c", ContentKey: "v", Url: "https://finder.video.qq.com/x?encfilekey=OLD"}, false)
	s.add(sdk.MediaInfo{Id: "c2", ContentKey: "v", Url: "https://finder.video.qq.com/x?encfilekey=NEW"}, false)
	s.markPlayed("https://finder.video.qq.com/x?encfilekey=NEW&t=1")
	if e, _ := s.get("c"); !e.Played || len(s.list()) != 2 {
		t.Errorf("refreshed entry: %+v, %d listed", e, len(s.list()))
	}
	s.update("c", func(e *entry) { e.State = "saving" })
	s.add(sdk.MediaInfo{Id: "c3", ContentKey: "v", Url: "https://finder.video.qq.com/x?encfilekey=THIRD"}, false)
	if e, _ := s.get("c"); !strings.Contains(e.Media.Url, "NEW") {
		t.Error("address replaced while downloading")
	}
	s.update("c", func(e *entry) { e.State = "" })
	s.add(sdk.MediaInfo{Id: "b", UrlSign: "SIGN"}, false)
	if got := len(s.list()); got != 3 {
		t.Fatalf("len = %d", got)
	}
	s.markPlayed("https://finder.video.qq.com/x?encfilekey=KEY1&other=1")
	if e, _ := s.get("a"); !e.Played {
		t.Error("encfilekey match")
	}
	if e, _ := s.get("b"); e.Played {
		t.Error("b marked by mistake")
	}
	s.mark("k")
	s.update("b", func(e *entry) { e.State = "saving" })
	s.clear(false)
	if l := s.list(); len(l) != 1 || l[0].Media.Id != "b" {
		t.Errorf("clear kept %+v", l)
	}
	if s.marked("k") {
		t.Error("marks survived clear")
	}
	if len(ch) == 0 {
		t.Error("no events published")
	}
}

func waitSaved(t *testing.T, a *App, id string) entry {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if e, _ := a.store.get(id); e.State == "saved" || e.State == "error" {
			return e
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("save did not finish")
	return entry{}
}

// onlySaved 是「已下载」里唯一的一项。
func onlySaved(t *testing.T, a *App) savedItem {
	t.Helper()
	items, err := a.library.list()
	if err != nil || len(items) != 1 {
		t.Fatalf("downloaded: %+v %v", items, err)
	}
	return items[0]
}

// onlyFiles 检查下载位置里只有 want 这些, 没有用户没要的文件。
func onlyFiles(t *testing.T, a *App, want ...string) {
	t.Helper()
	ents, err := os.ReadDir(a.cfg.get().SaveDir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("download folder has %q, want %q", got, want)
	}
}

func TestSaveArticleLocalizesImages(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfake-image-bytes")
	var mu sync.Mutex
	var referers []string
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		referers = append(referers, r.Header.Get("Referer"))
		mu.Unlock()
		if r.URL.Path == "/bad" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>login</html>")
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer img.Close()

	a := newTestApp(t)
	page := `<html><head><script>track()</script></head><body>
<img data-src="` + img.URL + `/a.png?x=1&amp;y=2" class="lazy">
<img src="` + img.URL + `/b.png">
<img src="` + img.URL + `/bad">
</body></html>`
	m := sdk.MediaInfo{Id: "art", Url: "https://mp.weixin.qq.com/s/abc", Classify: "article", Suffix: ".html",
		Title: "标题: 测试/文章", Author: "作者", SourcePlatform: "wechat", ExternalID: "ext1"}
	a.store.add(m, true)
	a.store.saveContent("art", []byte(page))

	if err := a.startSave("art"); err != nil {
		t.Fatal(err)
	}
	e := waitSaved(t, a, "art")
	if e.State != "saved" {
		t.Fatalf("state %s: %s", e.State, e.Error)
	}
	if filepath.Base(e.Path) != "标题 测试 文章.html" {
		t.Errorf("file name %q", filepath.Base(e.Path))
	}
	out, _ := os.ReadFile(e.Path)
	html := string(out)
	if strings.Contains(html, "<script") {
		t.Error("scripts kept")
	}
	if strings.Contains(html, img.URL+"/a.png") || strings.Contains(html, img.URL+"/b.png") {
		t.Errorf("images not localized:\n%s", html)
	}
	if !strings.Contains(html, img.URL+"/bad") {
		t.Error("failed image should keep its address")
	}
	files, _ := os.ReadDir(strings.TrimSuffix(e.Path, ".html") + "_files")
	if len(files) != 2 {
		t.Errorf("image files: %d", len(files))
	}
	for _, r := range referers {
		if r != "https://mp.weixin.qq.com/" {
			t.Errorf("referer %q", r)
		}
	}
	// 大小连图片一起算。
	want := int64(len(out) + 2*len(png))
	if it := onlySaved(t, a); it.Title != "标题: 测试/文章" || it.Author != "作者" || it.Path != e.Path || it.Size != want {
		t.Errorf("downloaded %+v, want size %d", it, want)
	}
	onlyFiles(t, a, "标题 测试 文章.html", "标题 测试 文章_files")
}

func TestSaveMediaWithGenericDownloader(t *testing.T) {
	video := bytes.Repeat([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p'}, 512)
	var gotHeader string
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Token")
		http.ServeContent(w, r, "v.mp4", time.Time{}, bytes.NewReader(video))
	}))
	defer src.Close()

	a := newTestApp(t)
	headers, _ := json.Marshal(map[string][]string{"X-Token": {"secret-token"}, "Accept-Encoding": {"gzip"}})
	a.store.add(sdk.MediaInfo{Id: "v", Url: src.URL + "/v.mp4", Classify: "video", Suffix: ".mp4",
		Description: "第一行标题\n第二行", OtherData: map[string]string{sdk.OtherKeyHeaders: string(headers)}}, true)
	if err := a.startSave("v"); err != nil {
		t.Fatal(err)
	}
	e := waitSaved(t, a, "v")
	if e.State != "saved" {
		t.Fatalf("state %s: %s", e.State, e.Error)
	}
	if filepath.Base(e.Path) != "第一行标题.mp4" {
		t.Errorf("file %q", e.Path)
	}
	if got, _ := os.ReadFile(e.Path); !bytes.Equal(got, video) {
		t.Error("content differs")
	}
	if gotHeader != "secret-token" {
		t.Errorf("replayed header %q", gotHeader)
	}
	onlyFiles(t, a, "第一行标题.mp4")
	if it := onlySaved(t, a); it.Title != "第一行标题" || it.Size != int64(len(video)) {
		t.Errorf("downloaded %+v", it)
	}
	b, err := os.ReadFile(filepath.Join(a.dataDir, libraryFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("secret-token")) || bytes.Contains(b, []byte("X-Token")) {
		t.Error("request headers written to the list")
	}
}

func TestSaveRejectsWebPage(t *testing.T) {
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, strings.Repeat("<html><body>please log in</body></html>", 100))
	}))
	defer src.Close()
	a := newTestApp(t)
	a.store.add(sdk.MediaInfo{Id: "v", Url: src.URL, Classify: "video", Suffix: ".mp4", Title: "x"}, true)
	_ = a.startSave("v")
	if e := waitSaved(t, a, "v"); e.State != "error" {
		t.Errorf("state %s", e.State)
	}
}

func TestFileBase(t *testing.T) {
	long := strings.Repeat("长", 100)
	for _, c := range []struct {
		m    sdk.MediaInfo
		want string
	}{
		{sdk.MediaInfo{Title: `a/b\c:d*e?f"g<h>i|j`}, "a b c d e f g h i j"},
		{sdk.MediaInfo{Description: "  第一行 \n第二行"}, "第一行"},
		{sdk.MediaInfo{Id: "id1"}, "id1"},
		{sdk.MediaInfo{Title: long}, strings.Repeat("长", 80)},
		{sdk.MediaInfo{Title: "..", Id: "id2"}, "id2"},
	} {
		if got := fileBase(c.m, defaultFilenameLen, false); got != c.want {
			t.Errorf("fileBase(%+v) = %q, want %q", c.m.Title, got, c.want)
		}
	}
}

func TestCATrustCheckRunsWithoutInstall(t *testing.T) {
	a := newTestApp(t)
	// 新生成的根证书没有装进系统, 不应被判为已信任。
	if a.ca.trusted() {
		t.Error("fresh CA reported as trusted")
	}
	// 重新读取同一目录得到同一张证书。
	again, err := loadOrCreateCA(a.dataDir)
	if err != nil || !again.cert.Equal(a.ca.cert) {
		t.Fatalf("reload CA: %v", err)
	}
	info, err := os.Stat(filepath.Join(a.dataDir, "ca.key"))
	if err != nil {
		t.Fatalf("ca.key: %v", err)
	}
	// Windows 没有 Unix 权限位, 文件权限由用户目录的 ACL 保证, Stat 一律报 0666。
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Errorf("ca.key permissions: %v", info.Mode())
	}
}

// 应用窗口的请求不经过网络, 不需要本地网页那几道检查; 窗口独有的选择文件夹也只在这里可用。
func TestWindowHandler(t *testing.T) {
	a := newTestApp(t)
	call := func(h http.Handler, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://wails.localhost"+path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		return rec.Code, v
	}

	// 网页版没有选择文件夹窗口, 状态里也如实说明。
	if c, _ := call(a.WindowHandler(), "/api/folder/choose", "{}"); c != http.StatusNotImplemented {
		t.Errorf("choose without a window: %d", c)
	}
	if c, v := call(a.WindowHandler(), "/api/cert/check", "{}"); c != 200 || v["choose_dir"] != false || v["os"] != runtime.GOOS {
		t.Errorf("state without a window: %d %v", c, v)
	}

	start := ""
	a.chooseDir = func(s string) (string, error) { start = s; return "/picked", nil }
	h := a.WindowHandler()
	if c, v := call(h, "/api/folder/choose", "{}"); c != 200 || v["path"] != "/picked" {
		t.Errorf("choose: %d %v", c, v)
	}
	if start != a.cfg.get().SaveDir {
		t.Errorf("dialog starts at %q, want the save dir", start)
	}
	if _, v := call(h, "/api/cert/check", "{}"); v["choose_dir"] != true {
		t.Errorf("state choose_dir: %v", v["choose_dir"])
	}

	// 打开已保存的文件前先确认它还在。
	a.store.add(sdk.MediaInfo{Id: "gone", Classify: "video", Title: "t"}, true)
	if c, _ := call(h, "/api/items/open", `{"id":"gone"}`); c != http.StatusBadRequest {
		t.Errorf("open unsaved: %d", c)
	}
	a.store.update("gone", func(e *entry) { e.State, e.Path = "saved", filepath.Join(t.TempDir(), "moved.mp4") })
	if c, v := call(h, "/api/items/open", `{"id":"gone"}`); c != http.StatusBadRequest || !strings.Contains(fmt.Sprint(v["error"]), "不在原来的位置") {
		t.Errorf("open moved file: %d %v", c, v)
	}
	if c, _ := call(h, "/api/reveal", `{"what":"elsewhere"}`); c != http.StatusInternalServerError {
		t.Errorf("reveal unknown place: %d", c)
	}
}

// 代理开启的时间随状态一起给出, 界面据此显示已开启多久; 关闭后清零。
func TestCaptureSince(t *testing.T) {
	a := newTestApp(t)
	fakeSystem(t, "")
	h := a.WindowHandler()
	capture := func(on bool) stateView {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/capture", strings.NewReader(fmt.Sprintf(`{"on":%v}`, on)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("capture %v: %d %s", on, rec.Code, rec.Body)
		}
		var v stateView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := time.Now().UnixMilli()
	if v := capture(true); !v.Capturing || v.CaptureSince < before || v.CaptureSince > time.Now().UnixMilli() {
		t.Errorf("capturing: %+v", v)
	}
	if v := capture(false); v.Capturing || v.CaptureSince != 0 {
		t.Errorf("stopped: capturing=%v since=%d", v.Capturing, v.CaptureSince)
	}
}

// 条目列出后又读到新内容: 列表换上新的; 已经下载或正在下载的, 可以再下载一次。
func TestRefreshListedItem(t *testing.T) {
	started, release := make(chan struct{}, 9), make(chan struct{})
	image := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-release
		http.NotFound(w, nil)
	}))
	defer image.Close()

	a := newTestApp(t)
	b := a.bridge("linkedin_profile")
	m := sdk.MediaInfo{Id: "p", Url: "https://www.linkedin.com/in/example/", Title: "示例用户", Classify: "article", Suffix: ".html"}
	b.SaveContent("p", []byte(`<p>first</p><img src="`+image.URL+`/a.png">`))
	b.Send("newResources", m)

	if err := a.startSave("p"); err != nil {
		t.Fatal(err)
	}
	<-started // 第一次下载停在取图片
	m.OtherData = map[string]string{"sections": "工作经历"}
	b.SaveContent("p", []byte("<p>second</p>"))
	b.UpdateMedia(m)
	close(release)
	finished := func() entry {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if e, _ := a.store.get("p"); e.State != "saving" {
				return e
			}
		}
		t.Fatal("still saving")
		return entry{}
	}
	e := finished()
	if page, err := os.ReadFile(e.Path); err != nil || !bytes.Contains(page, []byte("first")) {
		t.Fatalf("first download: %q %v", page, err)
	}
	if e.State != "" || e.Media.OtherData["sections"] != "工作经历" || e.Media.OtherData[sdk.OtherKeyAdapter] != "linkedin_profile" {
		t.Errorf("refreshed while saving: %+v", e)
	}

	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		a.jobsMu.Lock()
		_, busy := a.jobs["p"]
		a.jobsMu.Unlock()
		if !busy {
			break
		}
	}
	if err := a.startSave("p"); err != nil {
		t.Fatal(err)
	}
	e = finished()
	if page, err := os.ReadFile(e.Path); err != nil || !bytes.Contains(page, []byte("second")) || e.State != "saved" {
		t.Errorf("second download: %q %v, state %q", page, err, e.State)
	}
	b.UpdateMedia(m)
	if e, _ := a.store.get("p"); e.State != "" || len(a.store.list()) != 1 {
		t.Errorf("refreshed after saving: %+v", e)
	}
}
