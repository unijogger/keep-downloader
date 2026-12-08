package fetch

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// toolEnv 准备一个空的数据目录、一个随程序分发的目录和一个空的 PATH, 返回前两者。
func toolEnv(t *testing.T, configured *string) (dataBin, bundled string) {
	t.Helper()
	data := t.TempDir()
	sdk.SetDataDir(data)
	bundled = t.TempDir()
	t.Setenv("PATH", t.TempDir())
	Setup(Env{
		FFmpegPath: func() string { return *configured },
		ToolDirs:   []string{"", bundled},
		Logf:       t.Logf,
	})
	t.Cleanup(func() {
		sdk.SetDataDir("")
		Setup(Env{})
	})
	return filepath.Join(data, "bin"), bundled
}

func writeTool(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, exeName(name))
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFFmpegLookupOrder(t *testing.T) {
	configured := ""
	dataBin, bundled := toolEnv(t, &configured)

	if got := ffmpegPath(); got != "" {
		t.Errorf("nothing installed: got %q", got)
	}
	inBundle := writeTool(t, bundled, "ffmpeg", "bundled")
	if got := ffmpegPath(); got != inBundle {
		t.Errorf("bundled: got %q, want %q", got, inBundle)
	}
	inData := writeTool(t, dataBin, "ffmpeg", "user")
	if got := ffmpegPath(); got != inData {
		t.Errorf("data dir wins over bundled: got %q, want %q", got, inData)
	}
	configured = "  /opt/ffmpeg/bin/ffmpeg "
	if got := ffmpegPath(); got != "/opt/ffmpeg/bin/ffmpeg" {
		t.Errorf("configured path wins: got %q", got)
	}
}

func TestDenoLookup(t *testing.T) {
	configured := ""
	dataBin, bundled := toolEnv(t, &configured)

	if args := jsRuntimeArgs(); args != nil {
		t.Errorf("no deno: got %q", args)
	}
	inBundle := writeTool(t, bundled, "deno", "bundled")
	if args := jsRuntimeArgs(); len(args) != 2 || args[1] != "deno:"+inBundle {
		t.Errorf("bundled deno: got %q", args)
	}
	inData := writeTool(t, dataBin, "deno", "user")
	if args := jsRuntimeArgs(); len(args) != 2 || args[1] != "deno:"+inData {
		t.Errorf("data dir deno: got %q", args)
	}
}

func TestYtDlpInstallsBundledCopy(t *testing.T) {
	configured := ""
	dataBin, bundled := toolEnv(t, &configured)
	writeTool(t, bundled, "yt-dlp", "bundled yt-dlp")
	managed := filepath.Join(dataBin, exeName("yt-dlp"))
	// 已检查过更新: 测试里不运行 yt-dlp -U。
	if err := os.MkdirAll(dataBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(managed+".checked", nil, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ytDlp(context.Background(), nil)
	if err != nil || got != managed {
		t.Fatalf("ytDlp = %q, %v; want %q", got, err, managed)
	}
	b, err := os.ReadFile(managed)
	if err != nil || string(b) != "bundled yt-dlp" {
		t.Fatalf("managed copy = %q, %v", b, err)
	}
	if info, _ := os.Stat(managed); runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
		t.Errorf("managed copy not executable: %v", info.Mode())
	}

	// 数据目录里已有的 (可能已自我更新过) 不被附带的覆盖。
	if err := os.WriteFile(managed, []byte("updated yt-dlp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := ytDlp(context.Background(), nil); err != nil || got != managed {
		t.Fatalf("second ytDlp = %q, %v", got, err)
	}
	if b, _ := os.ReadFile(managed); string(b) != "updated yt-dlp" {
		t.Errorf("managed copy overwritten: %q", b)
	}
}
