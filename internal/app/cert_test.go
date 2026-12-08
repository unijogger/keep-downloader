package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 第一次启动时自动安装根证书, 只装一次; 之后点「开启代理」走的安装不受这个限制。
func TestInstallCertOnFirstRun(t *testing.T) {
	calls := 0
	installRootCA = func(string) (string, error) {
		calls++
		return "", errors.New("用户取消了")
	}
	t.Cleanup(func() { installRootCA = installCA })

	a := newTestApp(t)
	a.InstallCertOnFirstRun()
	if calls != 1 {
		t.Fatalf("first run installed %d times, want 1", calls)
	}
	if _, err := os.Stat(filepath.Join(a.dataDir, certAskedFile)); err != nil {
		t.Fatalf("marker not written: %v", err)
	}
	a.InstallCertOnFirstRun()
	if calls != 1 {
		t.Fatalf("second run installed again (%d calls)", calls)
	}
	if c, body := callWindow(t, a, "POST", "/api/cert/install", "{}"); c != 500 || !strings.Contains(string(body), "用户取消了") {
		t.Fatalf("install from the interface = %d %s", c, body)
	}
	if calls != 2 {
		t.Fatalf("install from the interface did not ask the system (%d calls)", calls)
	}
}
