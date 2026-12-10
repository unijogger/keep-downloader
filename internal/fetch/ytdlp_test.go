package fetch

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 用一个脚本代替 yt-dlp: 记下每次的参数, 带字幕时报字幕限流, 不带时成功。
func TestDownloadPage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 shell 脚本代替 yt-dlp")
	}
	data, out := t.TempDir(), t.TempDir()
	sdk.SetDataDir(data)
	defer sdk.SetDataDir("")
	defer Setup(Env{})
	writeTool(t, filepath.Join(data, "bin"), "yt-dlp", `#!/bin/sh
echo "$@" >> "`+data+`/calls"
case "$*" in
*--write-subs*) echo "ERROR: Unable to download video subtitles: 429" >&2; exit 1;;
*broken*) echo "ERROR: broken video" >&2; exit 1;;
esac
echo video > "`+out+`/name.mp4"
`)
	if err := os.WriteFile(filepath.Join(data, "bin", "yt-dlp.checked"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(p Page) ([]string, error) {
		t.Helper()
		_ = os.Remove(filepath.Join(data, "calls"))
		p.Adapter, p.Dir, p.Name = "demo", out, "name"
		path, err := DownloadPage(context.Background(), p, nil)
		if err == nil && path != filepath.Join(out, "name.mp4") {
			t.Errorf("path = %s", path)
		}
		b, _ := os.ReadFile(filepath.Join(data, "calls"))
		return strings.Split(strings.TrimSpace(string(b)), "\n"), err
	}

	// 上游代理的地址原样交给 yt-dlp, 不带协议的也一样。
	Setup(Env{UpstreamProxy: func() string { return "127.0.0.1:7890" }})
	calls, err := run(Page{URL: "https://video.example/1", Subtitles: "en.*", SubtitleArgs: []string{"--sleep-subtitles", "1"}, Args: []string{"--extra"}})
	if err != nil || len(calls) != 2 {
		t.Fatalf("subtitles failed, the video should still be saved: %v %q", err, calls)
	}
	for i, call := range calls {
		if !strings.Contains(call, "--proxy 127.0.0.1:7890") || !strings.Contains(call, "--extra") || !strings.HasSuffix(call, " https://video.example/1") {
			t.Errorf("call %d: %s", i, call)
		}
		if got := strings.Contains(call, "--sub-langs en.*") && strings.Contains(call, "--sleep-subtitles 1"); got != (i == 0) {
			t.Errorf("call %d: subtitle arguments = %v: %s", i, got, call)
		}
	}
	if calls, err := run(Page{URL: "https://video.example/1", Direct: true}); err != nil || len(calls) != 1 || strings.Contains(calls[0], "--proxy") {
		t.Errorf("direct: %v %q", err, calls)
	}

	// 失败的原因先用适配器给的说明, 它认不出时用 yt-dlp 自己的。
	for hint, want := range map[string]string{"please sign in": "please sign in", "": "ERROR: broken video"} {
		if _, err := run(Page{URL: "https://video.example/broken", Hint: func(string) string { return hint }}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("hint %q: %v", hint, err)
		}
	}
	// 不是网址的内容不能成为 yt-dlp 的参数。
	if calls, err := run(Page{URL: "--exec=rm"}); err == nil || calls[0] != "" {
		t.Errorf("not a URL: %v %q", err, calls)
	}
}
