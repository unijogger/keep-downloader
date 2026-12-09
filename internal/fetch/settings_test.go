package fetch

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

func setupEnv(t *testing.T, e Env) {
	t.Helper()
	Setup(e)
	t.Cleanup(func() { Setup(Env{}) })
}

// 浏览器标识、请求头名单与分段数来自设置; 没有设置时用内置的浏览器标识、重放全部请求头、分 4 段。
func TestDownloadSettings(t *testing.T) {
	data := payload(5<<20 + 7) // 每段至少 1 MiB, 够分 4 段
	var (
		mu     sync.Mutex
		seen   []http.Header
		ranges int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		if r.Method == http.MethodGet && strings.HasPrefix(r.Header.Get("Range"), "bytes=") && r.Header.Get("Range") != "bytes=0-0" {
			ranges++
		}
		mu.Unlock()
		http.ServeContent(w, r, "v.mp4", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	recorded := map[string]string{"Cookie": "a=1", "X-Token": "t", "Accept-Encoding": "gzip"}

	download := func() []http.Header {
		t.Helper()
		mu.Lock()
		seen, ranges = nil, 0
		mu.Unlock()
		p, err := Download(context.Background(), srv.URL+"/v.mp4", filepath.Join(t.TempDir(), "v.mp4"), Options{Headers: recorded})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(p); !bytes.Equal(got, data) {
			t.Fatal("content differs")
		}
		mu.Lock()
		defer mu.Unlock()
		return seen
	}

	// 没有设置: 内置的浏览器标识, 重放全部 (连接相关的除外), 分 4 段。
	setupEnv(t, Env{})
	for _, h := range download() {
		if h.Get("User-Agent") != defaultUA || h.Get("Cookie") != "a=1" || h.Get("X-Token") != "t" || h.Get("Accept-Encoding") == "gzip" {
			t.Fatalf("default headers: %v", h)
		}
	}
	if ranges != 4 {
		t.Errorf("default segments: %d ranged requests", ranges)
	}

	// default 与留空相同; 设置的浏览器标识只在记录里没有时用。
	setupEnv(t, Env{UseHeaders: func() string { return "default" }, UserAgent: func() string { return "MyAgent/1" }, Segments: func() int { return 2 }})
	for _, h := range download() {
		if h.Get("User-Agent") != "MyAgent/1" || h.Get("Cookie") != "a=1" {
			t.Fatalf("custom agent: %v", h)
		}
	}
	if ranges != 2 {
		t.Errorf("2 segments: %d ranged requests", ranges)
	}

	// 有名单时只发名单里的头, 补上的浏览器标识与 Referer 也一样; 名字不分大小写。
	setupEnv(t, Env{UseHeaders: func() string { return "cookie, Referer" }, UserAgent: func() string { return "MyAgent/1" }})
	for _, h := range download() {
		if h.Get("Cookie") != "a=1" || !strings.HasPrefix(h.Get("Referer"), srv.URL) {
			t.Fatalf("listed headers missing: %v", h)
		}
		if h.Get("X-Token") != "" || h.Get("User-Agent") != "" {
			t.Fatalf("unlisted headers sent: %v", h)
		}
	}
}

// YouTube 相关域名只要有上游代理就经由它; 其余只在打开了「下载时也经过上游代理」时经由它。
func TestProxyFor(t *testing.T) {
	up, downloadProxy := "http://127.0.0.1:7890", false
	setupEnv(t, Env{UpstreamProxy: func() string { return up }, DownloadProxy: func() bool { return downloadProxy }})
	for u, want := range map[string]bool{
		"https://rr1---sn-abc.googlevideo.com/videoplayback?id=1": true,
		"https://i.ytimg.com/vi/x/hqdefault.jpg":                  true,
		"https://yt3.ggpht.com/a.jpg":                             true,
		"https://www.youtube.com/watch?v=x":                       true,
		"https://lh3.googleusercontent.com/a":                     true,
		"https://notyoutube.com/a":                                false,
		"https://finder.video.qq.com/x":                           false,
	} {
		if got := ProxyFor(u) != nil; got != want {
			t.Errorf("ProxyFor(%s) = %v, want %v", u, got, want)
		}
	}
	downloadProxy = true
	if p := ProxyFor("https://finder.video.qq.com/x"); p == nil || p.Host != "127.0.0.1:7890" {
		t.Errorf("download_proxy on: %v", p)
	}
	up = "" // 没有或关掉了上游代理: 全部直连
	if ProxyFor("https://i.ytimg.com/a.jpg") != nil || ProxyFor("https://example.com/") != nil {
		t.Error("proxy used without an upstream")
	}
}

// fakeFFmpeg 写一个假的 ffmpeg: 读流信息时报 codec 编码, 转码时把输出文件写成 "h264"。
func fakeFFmpeg(t *testing.T, codec string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script stands in for ffmpeg")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
for last; do :; done
if [ "$last" = "-i" ] || [ "$#" -eq 3 ]; then
  echo "Input #0, mov,mp4,m4a,3gp,3g2,mj2, from 'x':" >&2
  echo "  Stream #0:0[0x1](und): Video: ` + codec + ` (Main) (hev1 / 0x31766568), yuv420p(tv), 720x1280" >&2
  echo "  Stream #0:1[0x2](und): Audio: aac (LC) (mp4a / 0x6134706D), 44100 Hz" >&2
  exit 1
fi
echo "$@" > "${0%/*}/args"
printf h264 > "$last"
`
	p := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTranscodeToH264(t *testing.T) {
	sdk.SetDataDir(t.TempDir())
	t.Cleanup(func() { sdk.SetDataDir("") })
	t.Setenv("PATH", t.TempDir())
	video := func() string {
		p := filepath.Join(t.TempDir(), "v.mp4")
		if err := os.WriteFile(p, []byte("hevc-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var steps []string
	progress := func(s string) { steps = append(steps, s) }

	// HEVC: 原地转码, 进度显示「转码中」。
	ffmpeg := fakeFFmpeg(t, "hevc")
	setupEnv(t, Env{FFmpegPath: func() string { return ffmpeg }})
	p := video()
	done, err := TranscodeToH264(context.Background(), p, progress)
	if err != nil || !done {
		t.Fatalf("hevc: %v %v", done, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "h264" {
		t.Errorf("file not replaced: %q", b)
	}
	if len(steps) != 1 || steps[0] != "转码中" {
		t.Errorf("progress = %v", steps)
	}
	args, _ := os.ReadFile(filepath.Join(filepath.Dir(ffmpeg), "args"))
	for _, want := range []string{"-c:v libx264", "-crf 23", "-pix_fmt yuv420p", "-c:a copy"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("ffmpeg args %q lack %q", args, want)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(p)); len(entries) != 1 {
		t.Errorf("temporary file left behind: %v", entries)
	}

	// 浏览器能播的编码不动。
	for _, codec := range []string{"h264", "vp9"} {
		ffmpeg = fakeFFmpeg(t, codec)
		p = video()
		if done, err := TranscodeToH264(context.Background(), p, progress); done || err != nil {
			t.Errorf("%s: transcoded (%v)", codec, err)
		}
		if b, _ := os.ReadFile(p); string(b) != "hevc-bytes" {
			t.Errorf("%s: file changed", codec)
		}
	}

	// 没有 ffmpeg 或不支持的容器: 跳过, 不报错。
	ffmpeg = ""
	if done, err := TranscodeToH264(context.Background(), video(), nil); done || err != nil {
		t.Errorf("without ffmpeg: %v %v", done, err)
	}
	ffmpeg = fakeFFmpeg(t, "hevc")
	webm := filepath.Join(t.TempDir(), "v.webm")
	_ = os.WriteFile(webm, []byte("x"), 0o644)
	if done, err := TranscodeToH264(context.Background(), webm, nil); done || err != nil {
		t.Errorf("webm: %v %v", done, err)
	}
}
