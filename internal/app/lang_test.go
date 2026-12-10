package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// 界面语言: 设置里没选时跟随系统; 选了中文或英文时用选的。页面的 lang、状态与服务端的提示都跟着变。
func TestLanguageSetting(t *testing.T) {
	t.Cleanup(func() { lang.Set(lang.Chinese) })
	a := newTestApp(t)
	a.sysLang = lang.English
	lang.Set(a.lang())
	h := a.WindowHandler()

	page := func() string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://wails.localhost/", nil))
		b, _ := io.ReadAll(rec.Body)
		return string(b)
	}
	setLang := func(l string) stateView {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"save_dir": a.cfg.get().SaveDir, "lang": l})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/settings", strings.NewReader(string(body))))
		var v stateView
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
			t.Fatalf("settings: %d %s", rec.Code, rec.Body)
		}
		return v
	}

	if p := page(); !strings.Contains(p, `<html lang="en"`) {
		t.Error("page is not marked English while the system is English")
	}
	if v := a.stateView(); v.Lang != lang.English || v.Settings.Lang != "" {
		t.Errorf("state: lang %q, setting %q", v.Lang, v.Settings.Lang)
	}
	if !strings.Contains(errNotDownloaded().Error(), "hasn't been downloaded") {
		t.Errorf("message not in English: %v", errNotDownloaded())
	}

	if v := setLang(lang.Chinese); v.Lang != lang.Chinese || v.Settings.Lang != lang.Chinese {
		t.Errorf("after choosing Chinese: %q %q", v.Lang, v.Settings.Lang)
	}
	if p := page(); !strings.Contains(p, `<html lang="zh-CN"`) {
		t.Error("page is not marked Chinese after choosing Chinese")
	}
	if !strings.Contains(errNotDownloaded().Error(), "还没有下载") {
		t.Errorf("message not in Chinese: %v", errNotDownloaded())
	}

	// 不认识的值按「跟随系统」存。
	if v := setLang("fr"); v.Lang != lang.English || v.Settings.Lang != "" {
		t.Errorf("after an unknown language: %q %q", v.Lang, v.Settings.Lang)
	}
}

// 网站不再有开关: 旧版本关掉的网站照常生效, 下次写设置时那一项被丢掉; 通用网页不列在专用插件里。
func TestOldSiteSwitchesIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"save_dir":"/tmp/x","disabled":{"fake":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.update(func(c *Config) { c.Quality = 2 }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if strings.Contains(string(b), "disabled") {
		t.Errorf("old switches were written back: %s", b)
	}

	a := newTestApp(t, fakeAdapter{}, newWebpagePlugin(nil))
	var names []string
	for _, p := range a.stateView().Adapters {
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "fake" {
		t.Errorf("site plugins listed: %v", names)
	}
}
