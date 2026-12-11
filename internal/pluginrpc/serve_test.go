package pluginrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/rpc"
	"net/rpc/jsonrpc"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elazarl/goproxy"
	"github.com/unijogger/keep-downloader/internal/adapters"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// fakeHost 在测试里扮演宿主的 Host.* 方法。
type fakeHost struct {
	mu       sync.Mutex
	sent     []map[string]json.RawMessage
	progress []string
	bodies   map[string][]byte // call_id/part → 正文
	reads    []string
	config   map[string]any // GetConfig 的回答, 没有的键回答 null
}

type FakeSendArgs struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}
type FakeReadBodyArgs struct {
	CallID string `json:"call_id"`
	Part   string `json:"part"`
}
type FakeReadBodyReply struct {
	Data []byte `json:"data"`
}
type FakeProgressArgs struct {
	JobID   string `json:"job_id"`
	Message string `json:"message"`
}
type Empty struct{}

func (h *fakeHost) Send(a *FakeSendArgs, _ *Empty) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sent = append(h.sent, map[string]json.RawMessage{"type": json.RawMessage(`"` + a.Type + `"`), "data": a.Data})
	return nil
}

func (h *fakeHost) ReadBody(a *FakeReadBodyArgs, r *FakeReadBodyReply) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reads = append(h.reads, a.CallID+"/"+a.Part)
	r.Data = h.bodies[a.CallID+"/"+a.Part]
	return nil
}

type FakeKeyArgs struct {
	Key string `json:"key"`
}
type FakeConfigReply struct {
	Value any `json:"value"`
}

func (h *fakeHost) GetConfig(a *FakeKeyArgs, r *FakeConfigReply) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	r.Value = h.config[a.Key]
	return nil
}

func (h *fakeHost) Progress(a *FakeProgressArgs, _ *Empty) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.progress = append(h.progress, a.JobID+":"+a.Message)
	return nil
}

// testAdapter 覆盖协议里每一种返回情形。
type testAdapter struct{ bridge *sdk.Bridge }

func (t *testAdapter) Info() sdk.Info {
	return sdk.Info{Name: "test", Title: sdk.Text{ZH: "测试", EN: "Test"}, Platform: "test"}
}
func (t *testAdapter) Matches(host, path string) bool { return host == "example.com" }
func (t *testAdapter) SetBridge(b *sdk.Bridge)        { t.bridge = b }
func (t *testAdapter) OnRequest(r *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	switch r.URL.Path {
	case "/answer":
		return r, goproxy.NewResponse(r, "text/plain", http.StatusOK, "answered")
	case "/header":
		r.Header.Set("X-Added", "1")
		return nil, nil
	}
	return nil, nil
}

func (t *testAdapter) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	switch resp.Request.URL.Path {
	case "/rewrite":
		b, _ := io.ReadAll(resp.Body)
		resp.Body = io.NopCloser(strings.NewReader(strings.ToUpper(string(b))))
		return resp
	case "/peek":
		b, _ := io.ReadAll(resp.Body)
		resp.Body = io.NopCloser(strings.NewReader(string(b)))
		t.bridge.Report(sdk.MediaInfo{Id: "m1", OtherData: map[string]string{"k": "v"}})
		return nil
	}
	resp.Header.Set("X-Seen", "1")
	return nil
}

func (t *testAdapter) Fetch(_ context.Context, m sdk.MediaInfo, dir, fileName string, progress func(string)) (string, bool, error) {
	progress("50%")
	switch m.Id {
	case "skip":
		return "", false, nil
	case "escape":
		return filepath.Join(dir, "..", "x"), true, nil
	}
	return filepath.Join(dir, fileName), true, nil
}

func startPlugin(t *testing.T, list []sdk.Plugin) (plugin *rpc.Client, h *fakeHost, addr string) {
	t.Helper()
	pr, pw := io.Pipe()
	go func() {
		err := Serve(Config{Token: "tok", Stdout: pw, ConnectTimeout: 5 * time.Second}, list)
		if err != nil {
			t.Logf("Serve: %v", err)
		}
	}()
	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var ver int
	if _, err := fmt.Sscanf(line, "PROXYPLUGIN %d %s", &ver, &addr); err != nil || ver != 1 {
		t.Fatalf("handshake line %q: %v", line, err)
	}

	dial := func(role string) net.Conn {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "%s tok\n", role)
		return c
	}
	h = &fakeHost{bodies: map[string][]byte{}}
	srv := rpc.NewServer()
	if err := srv.RegisterName("Host", h); err != nil {
		t.Fatal(err)
	}
	go srv.ServeCodec(jsonrpc.NewServerCodec(dial("host")))
	pc := dial("plugin")
	plugin = rpc.NewClientWithCodec(jsonrpc.NewClientCodec(pc))
	t.Cleanup(func() { plugin.Close() })
	return plugin, h, addr
}

func TestDescribeAndMatchRealAdapters(t *testing.T) {
	plugin, _, _ := startPlugin(t, adapters.All())
	var d DescribeReply
	if err := plugin.Call("Plugin.Describe", DescribeArgs{Protocol: 1}, &d); err != nil {
		t.Fatal(err)
	}
	if d.Protocol != 1 || len(d.Plugins) != 10 {
		t.Fatalf("describe = %+v", d)
	}
	titles := map[string]string{}
	// 自己下载条目的适配器 (实现了 sdk.Fetcher) 报 fetch: true, 宿主据此决定插件没运行时能否用通用下载器。
	fetchers := map[string]bool{"wx_video": true, "youtube": true, "bilibili": true, "linkedin_profile": true}
	for _, p := range d.Plugins {
		titles[p.Name] = p.Title
		if p.Category != "specific" {
			t.Errorf("%s category %q", p.Name, p.Category)
		}
		if p.Fetch != fetchers[p.Name] {
			t.Errorf("%s fetch = %v", p.Name, p.Fetch)
		}
	}
	if titles["wx_video"] != "微信视频号" || titles["youtube"] != "YouTube" || titles["linkedin_profile"] != "LinkedIn 个人主页" || titles["x"] != "X" {
		t.Errorf("titles = %v", titles)
	}

	var m MatchReply
	if err := plugin.Call("Plugin.Match", MatchArgs{Host: "channels.weixin.qq.com", Path: "/web/pages/feed"}, &m); err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.Names, ",") != "wx_video" {
		t.Errorf("match = %v", m.Names)
	}
	if err := plugin.Call("Plugin.Match", MatchArgs{Host: "cn.linkedin.com:443", Path: "/in/example/"}, &m); err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.Names, ",") != "linkedin_profile" {
		t.Errorf("LinkedIn profile match = %v", m.Names)
	}
	if err := plugin.Call("Plugin.Match", MatchArgs{Host: "x.com", Path: "/i/api/graphql/example/TweetDetail"}, &m); err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.Names, ",") != "x" {
		t.Errorf("X post match = %v", m.Names)
	}
	if err := plugin.Call("Plugin.Match", MatchArgs{Host: "example.org", Path: "/"}, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Names) != 0 {
		t.Errorf("unrelated host matched %v", m.Names)
	}
}

func req(path string) wireRequest {
	return wireRequest{Method: "GET", URL: "https://example.com" + path, Host: "example.com", Header: http.Header{"Accept": {"*/*"}}}
}

func TestOnRequest(t *testing.T) {
	plugin, h, _ := startPlugin(t, []sdk.Plugin{&testAdapter{}})

	var r OnRequestReply
	if err := plugin.Call("Plugin.OnRequest", OnRequestArgs{CallID: "c1", Name: "test", Request: req("/answer")}, &r); err != nil {
		t.Fatal(err)
	}
	if !r.TookOver || r.Response == nil || r.Response.Status != 200 || r.Response.Body == nil || string(*r.Response.Body) != "answered" {
		t.Fatalf("answer reply = %+v", r)
	}

	r = OnRequestReply{}
	if err := plugin.Call("Plugin.OnRequest", OnRequestArgs{CallID: "c2", Name: "test", Request: req("/header")}, &r); err != nil {
		t.Fatal(err)
	}
	if r.TookOver || r.Response != nil || r.Request.Header.Get("X-Added") != "1" || r.Request.Body != nil {
		t.Fatalf("header reply = %+v", r)
	}
	if len(h.reads) != 0 {
		t.Errorf("body fetched without being read: %v", h.reads)
	}
}

func TestOnResponseBodyOnlyWhenRead(t *testing.T) {
	plugin, h, _ := startPlugin(t, []sdk.Plugin{&testAdapter{}})
	h.bodies["c1/response"] = []byte("hello")
	h.bodies["c2/response"] = []byte("data")

	// 不读正文: 只改头, 正文不跨进程。
	var r OnResponseReply
	resp := wireResponse{Status: 200, Header: http.Header{"Content-Type": {"video/mp4"}}}
	if err := plugin.Call("Plugin.OnResponse", OnResponseArgs{CallID: "c0", Name: "test", Request: req("/video"), Response: resp}, &r); err != nil {
		t.Fatal(err)
	}
	if r.TookOver || r.Response.Body != nil || r.Response.Header.Get("X-Seen") != "1" {
		t.Fatalf("untouched reply = %+v", r)
	}

	// 读过并替换正文: 接管, 带回新正文。
	r = OnResponseReply{}
	if err := plugin.Call("Plugin.OnResponse", OnResponseArgs{CallID: "c1", Name: "test", Request: req("/rewrite"), Response: resp}, &r); err != nil {
		t.Fatal(err)
	}
	if !r.TookOver || r.Response.Body == nil || string(*r.Response.Body) != "HELLO" {
		t.Fatalf("rewrite reply = %+v", r)
	}

	// 读过、原样放回、不接管: 带回原正文, 报出的条目记着适配器名。
	r = OnResponseReply{}
	if err := plugin.Call("Plugin.OnResponse", OnResponseArgs{CallID: "c2", Name: "test", Request: req("/peek"), Response: resp}, &r); err != nil {
		t.Fatal(err)
	}
	if r.TookOver || r.Response.Body == nil || string(*r.Response.Body) != "data" {
		t.Fatalf("peek reply = %+v", r)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.sent) != 1 {
		t.Fatalf("sent = %v", h.sent)
	}
	var m sdk.MediaInfo
	if err := json.Unmarshal(h.sent[0]["data"], &m); err != nil {
		t.Fatal(err)
	}
	if m.Id != "m1" || m.OtherData["adapter"] != "test" || m.OtherData["k"] != "v" {
		t.Errorf("sent media = %+v", m)
	}
	if strings.Join(h.reads, ",") != "c1/response,c2/response" {
		t.Errorf("reads = %v", h.reads)
	}
}

func TestFetchRouting(t *testing.T) {
	plugin, h, _ := startPlugin(t, []sdk.Plugin{&testAdapter{}})
	dir := t.TempDir()
	media := func(id string) sdk.MediaInfo {
		return sdk.MediaInfo{Id: id, OtherData: map[string]string{"adapter": "test"}}
	}

	var r FetchReply
	if err := plugin.Call("Plugin.Fetch", FetchArgs{JobID: "j1", Media: media("ok"), Dir: dir, FileName: "a.mp4"}, &r); err != nil {
		t.Fatal(err)
	}
	if !r.Handled || r.Path != filepath.Join(dir, "a.mp4") {
		t.Fatalf("fetch reply = %+v", r)
	}

	r = FetchReply{}
	if err := plugin.Call("Plugin.Fetch", FetchArgs{JobID: "j2", Media: media("skip"), Dir: dir, FileName: "a.mp4"}, &r); err != nil || r.Handled {
		t.Fatalf("skip: %+v %v", r, err)
	}

	r = FetchReply{}
	if err := plugin.Call("Plugin.Fetch", FetchArgs{JobID: "j3", Media: media("escape"), Dir: dir, FileName: "a.mp4"}, &r); err == nil {
		t.Fatalf("path outside dir accepted: %+v", r)
	}

	r = FetchReply{}
	noAdapter := sdk.MediaInfo{Id: "ok"}
	if err := plugin.Call("Plugin.Fetch", FetchArgs{JobID: "j4", Media: noAdapter, Dir: dir, FileName: "a.mp4"}, &r); err != nil || r.Handled {
		t.Fatalf("no adapter: %+v %v", r, err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.Join(h.progress, ",") != "j1:50%,j2:50%,j3:50%" {
		t.Errorf("progress = %v", h.progress)
	}
}

func TestRejectsWrongTokenDuringHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		bad, _ := net.Dial("tcp", ln.Addr().String())
		fmt.Fprintf(bad, "plugin wrong\n")
		for _, role := range []string{"plugin", "host"} {
			c, _ := net.Dial("tcp", ln.Addr().String())
			fmt.Fprintf(c, "%s tok\n", role)
		}
	}()
	p, h, err := accept(ln, "tok", 5*time.Second)
	if err != nil || p == nil || h == nil {
		t.Fatalf("accept: %v", err)
	}
}

func TestInsideDir(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator), "data", "item")
	cases := map[string]bool{
		filepath.Join(dir, "a.mp4"):           true,
		filepath.Join(dir, "sub", "a.mp4"):    true,
		dir:                                   false,
		filepath.Join(dir, "..", "a.mp4"):     false,
		filepath.Join(dir+"x", "a.mp4"):       false,
		filepath.Join(dir, "..", "item", "b"): true,
	}
	for p, want := range cases {
		if got := insideDir(p, dir); got != want {
			t.Errorf("insideDir(%q) = %v, want %v", p, got, want)
		}
	}
}

// Describe 的 JSON 里每个适配器都带 fetch 字段。
func TestDescribeFetchField(t *testing.T) {
	plugin, _, _ := startPlugin(t, []sdk.Plugin{&testAdapter{}})
	var raw json.RawMessage
	if err := plugin.Call("Plugin.Describe", DescribeArgs{Protocol: 1}, &raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"fetch":true`) {
		t.Errorf("describe = %s", raw)
	}
}

// hostWith 连上一个只回答 GetConfig 的假宿主, 返回插件一侧的 host。
func hostWith(t *testing.T, config map[string]any) *host {
	t.Helper()
	srv := rpc.NewServer()
	if err := srv.RegisterName("Host", &fakeHost{config: config}); err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	go srv.ServeCodec(jsonrpc.NewServerCodec(a))
	h := newHost()
	c := rpc.NewClientWithCodec(jsonrpc.NewClientCodec(b))
	t.Cleanup(func() { c.Close() })
	h.attach(c)
	return h
}

// 插件模式的下载设置经 Host.GetConfig 向宿主取; 宿主不认识的键回答 null, 按默认值处理。
func TestHostEnv(t *testing.T) {
	env := hostEnv(hostWith(t, map[string]any{
		"upstream_proxy": "http://127.0.0.1:7890",
		"download_proxy": true,
		"ffmpeg_path":    "/opt/ffmpeg",
		"quality":        2,
		"user_agent":     "HostAgent/1",
		"use_headers":    "Cookie,Referer",
		"segments":       "6",
	}), []string{"/tools"})
	if env.UpstreamProxy() != "http://127.0.0.1:7890" || !env.DownloadProxy() || env.FFmpegPath() != "/opt/ffmpeg" {
		t.Errorf("proxy and ffmpeg: %q %v %q", env.UpstreamProxy(), env.DownloadProxy(), env.FFmpegPath())
	}
	if env.Quality() != 2 || env.UserAgent() != "HostAgent/1" || env.UseHeaders() != "Cookie,Referer" || env.Segments() != 6 {
		t.Errorf("download settings: %d %q %q %d", env.Quality(), env.UserAgent(), env.UseHeaders(), env.Segments())
	}
	if len(env.ToolDirs) != 1 || env.ToolDirs[0] != "/tools" {
		t.Errorf("tool dirs: %v", env.ToolDirs)
	}

	// 宿主没给的键回答 null, 取零值, fetch 再按默认值处理。
	unset := hostEnv(hostWith(t, map[string]any{"upstream_proxy": ""}), nil)
	if unset.UpstreamProxy() != "" || unset.DownloadProxy() || unset.Quality() != 0 || unset.UserAgent() != "" || unset.UseHeaders() != "" || unset.Segments() != 0 {
		t.Errorf("unset keys: %d %q %q %d", unset.Quality(), unset.UserAgent(), unset.UseHeaders(), unset.Segments())
	}
}
