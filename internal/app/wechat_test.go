package app

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/wxlite"
)

// 改了微信的配置时侧栏提示重启微信, 之后再查没有要改的也不清掉, 用户可以关掉;
// 没改成时说明原因, 之后改成了换成重启的提示, 不再需要改了就消失。
func TestWeChatNote(t *testing.T) {
	a := newTestApp(t)
	users := filepath.Join(t.TempDir(), "users")
	a.wechatUsers = users
	rel := filepath.Join("wxid_a", "xworker", "liteapp", "local", "packages", "p", "engineConfig", "1", "dist", "engineConfig.json")
	p := filepath.Join(users, rel)
	write := func(content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kind := func() string {
		if n := a.stateView().WeChatNote; n != nil {
			return n.Kind
		}
		return ""
	}
	const on, off = `{"featureSwitch":{"handleFinder":true}}`, `{"featureSwitch":{"handleFinder":false}}`

	a.checkWeChat() // 没有微信的配置
	if k := kind(); k != "" {
		t.Fatalf("note without WeChat: %q", k)
	}

	write(on)
	a.checkWeChat()
	if k := kind(); k != "changed" {
		t.Fatalf("after change: %q", k)
	}
	if b, err := os.ReadFile(filepath.Join(a.dataDir, wxlite.BackupDir, rel)); err != nil || string(b) != on {
		t.Errorf("backup: %q %v", b, err)
	}
	a.checkWeChat() // 已经是 false
	if k := kind(); k != "changed" {
		t.Errorf("a later check cleared the note: %q", k)
	}
	code, body := callWindow(t, a, http.MethodPost, "/api/wechat-note/dismiss", `{}`)
	if code != http.StatusOK || strings.Contains(string(body), "wechat_note") || kind() != "" {
		t.Errorf("dismiss: %d %s", code, body)
	}

	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		return // root 能写只读文件, 造不出失败
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
	fail := func() {
		t.Helper()
		write(on)
		if err := os.Chmod(p, 0o444); err != nil {
			t.Fatal(err)
		}
		a.checkWeChat()
		if n := a.stateView().WeChatNote; n == nil || n.Kind != "failed" || n.Detail == "" {
			t.Fatalf("after failure: %+v", n)
		}
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fail()
	a.checkWeChat() // 文件能写了
	if k := kind(); k != "changed" {
		t.Errorf("after retry: %q", k)
	}
	fail()
	write(off) // 别处改好了
	a.checkWeChat()
	if k := kind(); k != "" {
		t.Errorf("failure note stayed: %q", k)
	}
}
