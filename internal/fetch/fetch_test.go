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

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

func TestDownloadMultipartAndSingle(t *testing.T) {
	data := payload(5<<20 + 123)
	var (
		mu                    sync.Mutex
		gotReferer, gotCookie string
	)
	ranged := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotReferer, gotCookie = r.Header.Get("Referer"), r.Header.Get("Cookie")
		mu.Unlock()
		http.ServeContent(w, r, "v.mp4", time.Time{}, bytes.NewReader(data))
	}))
	defer ranged.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write(data)
	}))
	defer plain.Close()

	for name, srv := range map[string]*httptest.Server{"ranged": ranged, "plain": plain} {
		dir := t.TempDir()
		var last int64
		path, err := Download(context.Background(), srv.URL+"/v.mp4", filepath.Join(dir, "v.mp4"), Options{
			Headers:  map[string]string{"Cookie": "a=1", "Connection": "close", "Sec-Fetch-Mode": "cors"},
			Progress: func(done, total int64) { last = done },
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, _ := os.ReadFile(path)
		if !bytes.Equal(got, data) {
			t.Errorf("%s: content differs (%d vs %d bytes)", name, len(got), len(data))
		}
		if last != int64(len(data)) {
			t.Errorf("%s: progress ended at %d", name, last)
		}
	}
	if gotCookie != "a=1" || !strings.HasPrefix(gotReferer, ranged.URL) {
		t.Errorf("headers not replayed: cookie=%q referer=%q", gotCookie, gotReferer)
	}
}

func TestDownloadKeepsExistingFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload(2000))
	}))
	defer srv.Close()
	dir := t.TempDir()
	existing := filepath.Join(dir, "v.mp4")
	_ = os.WriteFile(existing, []byte("old"), 0o644)
	path, err := Download(context.Background(), srv.URL, existing, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "v(1).mp4") {
		t.Errorf("path = %s", path)
	}
	if b, _ := os.ReadFile(existing); string(b) != "old" {
		t.Error("existing file overwritten")
	}
}

func TestDownloadFailureRemovesFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Length", "10")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	path := filepath.Join(t.TempDir(), "v.mp4")
	if _, err := Download(ctx, srv.URL, path, Options{}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("partial file left behind")
	}
}

func TestCheckMediaFile(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "s.mp4")
	_ = os.WriteFile(small, []byte("tiny"), 0o644)
	if CheckMediaFile(small, "视频") == nil {
		t.Error("tiny file accepted")
	}
	html := filepath.Join(dir, "h.mp4")
	_ = os.WriteFile(html, []byte("<!DOCTYPE html><html>"+strings.Repeat(" ", 2000)), 0o644)
	if CheckMediaFile(html, "视频") == nil {
		t.Error("html page accepted")
	}
	if _, err := os.Stat(html); err == nil {
		t.Error("html page not removed")
	}
	ok := filepath.Join(dir, "ok.mp4")
	_ = os.WriteFile(ok, append([]byte("\x00\x00\x00\x18ftypmp42"), payload(2000)...), 0o644)
	if err := CheckMediaFile(ok, "视频"); err != nil {
		t.Errorf("mp4 rejected: %v", err)
	}
}

func TestWxVideoURL(t *testing.T) {
	raw := "https://finder.video.qq.com/251/20302/stodownload?encfilekey=EK&token=TK&idx=1&bizid=1023"
	if got := WxVideoURL(raw, "", 0); got != raw {
		t.Errorf("q0 = %s", got)
	}
	if got := WxVideoURL(raw, "", 1); got != "https://finder.video.qq.com/251/20302/stodownload?encfilekey=EK&token=TK" {
		t.Errorf("q1 = %s", got)
	}
	formats := "xWT111#xWT112#xWT113#xWT114"
	for q, want := range map[int]string{2: "xWT111", 3: "xWT113", 4: "xWT114"} {
		if got := WxVideoURL(raw, formats, q); got != raw+"&X-snsvideoflag="+want {
			t.Errorf("q%d = %s", q, got)
		}
	}
	if got := WxVideoURL("https://example.com/v.mp4?a=1", formats, 2); got != "https://example.com/v.mp4?a=1" {
		t.Errorf("non-qq rewritten: %s", got)
	}
}

func TestSaveCookies(t *testing.T) {
	sdk.SetDataDir(t.TempDir())
	defer sdk.SetDataDir("")
	SaveCookies("youtube", "SID=abc; HSID=def; bad; =x")
	path, _ := cookiesPath("youtube")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[2], ".youtube.com\tTRUE\t/\tTRUE\t") || !strings.HasSuffix(lines[2], "\tSID\tabc") {
		t.Errorf("cookies file:\n%s", b)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows 没有 Unix 权限位, Stat 一律报 0666。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
	args, cleanup := cookiesArgs("youtube")
	if len(args) != 2 || args[0] != "--cookies" || args[1] == path {
		t.Errorf("args = %v", args)
	}
	cleanup()
	if _, err := os.Stat(args[1]); err == nil {
		t.Error("temporary copy not removed")
	}
	if a, _ := cookiesArgs("bilibili"); a != nil {
		t.Errorf("missing cookies gave args %v", a)
	}
}

func TestChecksumFor(t *testing.T) {
	sums := []byte("ABCDEF  yt-dlp\n123456  yt-dlp.exe\n999 *yt-dlp_macos\n")
	if got := ChecksumFor(sums, "yt-dlp.exe"); got != "123456" {
		t.Errorf("exe = %q", got)
	}
	if got := ChecksumFor(sums, "yt-dlp_macos"); got != "999" {
		t.Errorf("macos = %q", got)
	}
	if got := ChecksumFor(sums, "yt-dlp_linux"); got != "" {
		t.Errorf("missing = %q", got)
	}
	if ytDlpAsset("windows", "arm64") != "" || ytDlpAsset("darwin", "arm64") != "yt-dlp_macos" {
		t.Error("asset mapping")
	}
}

func TestErrHints(t *testing.T) {
	if h := youtubeErrHint("ERROR: Sign in to confirm you’re not a bot"); !strings.Contains(h, "登录 YouTube") {
		t.Errorf("youtube hint = %s", h)
	}
	if h := bilibiliErrHint("ERROR: code -352"); !strings.Contains(h, "风控") {
		t.Errorf("bilibili hint = %s", h)
	}
	if h := lastErrorLine("line\nERROR: real reason\nmore"); h != "ERROR: real reason" {
		t.Errorf("last error = %s", h)
	}
}
