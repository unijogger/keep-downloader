//go:build windows || darwin || linux

package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// config.json 里没有的项取默认值, 手动改坏的项换回默认值。
func TestConfigDefaultsAndFix(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"save_dir":"/tmp/x","upstream_proxy":"http://127.0.0.1:7890"}`))
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.get()
	if got.UpstreamEnabled || got.upstream() != "" {
		t.Errorf("upstream enabled without upstream_enabled: %+v", got)
	}
	if got.Port != DefaultPort || got.ListenHost != "127.0.0.1" || got.MITMRules != "*" || got.FilenameLen != 80 || got.Segments != 4 ||
		got.AutoCapture || got.FilenameTime || got.TranscodeHEVC || got.UserAgent != "" || got.UseHeaders != "" {
		t.Errorf("missing settings not at their defaults: %+v", got)
	}

	cfg, err = loadConfig(writeConfig(t, `{"save_dir":"/tmp/x","listen_host":"my-laptop","port":70000,"filename_len":-1,"segments":99}`))
	if err != nil {
		t.Fatal(err)
	}
	if c := cfg.get(); c.ListenHost != "127.0.0.1" || c.Port != DefaultPort || c.FilenameLen != 80 || c.Segments != 4 {
		t.Errorf("bad values kept: %+v", c)
	}
}

// 第一次运行时写出默认设置, 「端口被占用, 请在设置文件里改」指向的文件确实存在。
func TestConfigWrittenOnFirstRun(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadConfig(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("config.json not written: %v", err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if c.Port != DefaultPort || c.ListenHost != "127.0.0.1" || c.MITMRules != "*" || c.UpstreamEnabled {
		t.Errorf("written defaults: %+v", c)
	}
}

func TestListenAddresses(t *testing.T) {
	for _, c := range []struct {
		host, listen, local string
		exposed             bool
	}{
		{"127.0.0.1", "127.0.0.1:8866", "127.0.0.1:8866", false},
		{"localhost", "127.0.0.1:8866", "127.0.0.1:8866", false},
		{"::1", "[::1]:8866", "[::1]:8866", false},
		{"0.0.0.0", "0.0.0.0:8866", "127.0.0.1:8866", true},
		{"::", "[::]:8866", "127.0.0.1:8866", true},
		{"192.168.1.5", "192.168.1.5:8866", "192.168.1.5:8866", true},
	} {
		cfg := Config{ListenHost: c.host, Port: 8866}
		if got := cfg.listenAddr(); got != c.listen {
			t.Errorf("%s: listenAddr %q", c.host, got)
		}
		if got := cfg.localAddr(); got != c.local {
			t.Errorf("%s: localAddr %q", c.host, got)
		}
		if got := cfg.exposed(); got != c.exposed {
			t.Errorf("%s: exposed %v", c.host, got)
		}
	}
}

func postSettings(t *testing.T, a *App, body string) (int, stateView, string) {
	t.Helper()
	code, b := callWindow(t, a, http.MethodPost, "/api/settings", body)
	var v stateView
	if code == http.StatusOK {
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
	}
	return code, v, string(b)
}

// 设置一次只改给出的项; 写错的值给出明确的提示, 设置保持原样。
func TestSettingsValidation(t *testing.T) {
	a := newTestApp(t)
	a.listen = a.cfg.get().listenAddr()
	before := a.cfg.get()

	if code, v, b := postSettings(t, a, `{"filename_len":40,"filename_time":true,"segments":8,"transcode_hevc":true,"auto_capture":true}`); code != 200 ||
		v.Settings.FilenameLen != 40 || !v.Settings.FilenameTime || v.Settings.Segments != 8 || !v.Settings.TranscodeHEVC || !v.Settings.AutoCapture {
		t.Fatalf("partial update: %d %s", code, b)
	}
	if c := a.cfg.get(); c.SaveDir != before.SaveDir || c.Quality != before.Quality || c.MITMRules != "*" {
		t.Errorf("fields not in the request changed: %+v", c)
	}

	for body, want := range map[string]string{
		`{"listen_host":"my-laptop"}`:          "监听地址",
		`{"listen_host":"http://0.0.0.0"}`:     "监听地址",
		`{"port":0}`:                           "端口",
		`{"port":65536}`:                       "端口",
		`{"mitm_rules":"*\nhttps://x.com/a"}`:  "第 2 行",
		`{"mitm_rules":"# only a comment\n"}`:  "至少要有一条规则",
		`{"filename_len":0}`:                   "文件名长度",
		`{"segments":17}`:                      "分段数",
		`{"use_headers":"User-Agent, Ref er"}`: "Ref er",
		`{"user_agent":"a\nb"}`:                "浏览器标识",
	} {
		code, _, b := postSettings(t, a, body)
		if code != http.StatusBadRequest || !strings.Contains(b, want) {
			t.Errorf("%s: %d %s, want an error mentioning %q", body, code, b, want)
		}
	}
	if c := a.cfg.get(); c.ListenHost != "127.0.0.1" || c.Port != 8866 || c.MITMRules != "*" || c.Segments != 8 {
		t.Errorf("rejected values were saved: %+v", c)
	}

	// 请求头名单整理成逗号分隔; 监听地址与端口要重启才生效。
	code, v, b := postSettings(t, a, `{"use_headers":" User-Agent , Referer,, Cookie ","listen_host":"[::]","port":9000}`)
	if code != 200 || v.Settings.UseHeaders != "User-Agent,Referer,Cookie" || v.Settings.ListenHost != "::" || v.Settings.Port != 9000 {
		t.Fatalf("headers and listen: %d %s", code, b)
	}
	if !v.RestartNeeded || v.Listen != "127.0.0.1:8866" {
		t.Errorf("restart_needed %v, listen %q", v.RestartNeeded, v.Listen)
	}
}

// 解密规则保存后立即生效, 不用重启。
func TestMITMRulesTakeEffect(t *testing.T) {
	a := newTestApp(t)
	rules := compileMITMRules(a.cfg.get().MITMRules)
	a.mitm.Store(&rules)
	if !a.decrypt("bank.example") {
		t.Fatal("default rules don't decrypt everything")
	}
	if code, _, b := postSettings(t, a, `{"mitm_rules":"*\n!*.bank.example"}`); code != 200 {
		t.Fatalf("save rules: %d %s", code, b)
	}
	if a.decrypt("www.bank.example") || !a.decrypt("news.example") {
		t.Error("new rules not in effect")
	}
}

func TestParseMITMRules(t *testing.T) {
	rules, err := parseMITMRules("# 只解密这两个网站\nexample.com\n*.video.example\n\n!ads.video.example\n")
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{
		"example.com":       true,
		"EXAMPLE.COM.":      true,
		"www.example.com":   false, // 不带 *. 的只匹配它自己
		"video.example":     true,  // *. 也匹配它本身
		"a.b.video.example": true,
		"ads.video.example": false, // 后面的行覆盖前面的
		"notvideo.example":  false,
		"other.org":         false, // 没有规则匹配时不解密
	} {
		if got := rules.decrypt(host); got != want {
			t.Errorf("decrypt(%q) = %v, want %v", host, got, want)
		}
	}

	rules, _ = parseMITMRules("*\n!*.bank.example\n!192.168.1.1")
	for host, want := range map[string]bool{"anything.org": true, "bank.example": false, "www.bank.example": false, "192.168.1.1": false, "[::1]": true} {
		if got := rules.decrypt(host); got != want {
			t.Errorf("decrypt(%q) = %v, want %v", host, got, want)
		}
	}
	if rules, _ := parseMITMRules("!*"); rules.decrypt("example.com") {
		t.Error("!* still decrypts")
	}
	for _, bad := range []string{"", "  \n# x", "example.com:443", "*example.com", "*.", "!", "a b.com", "example.com/path", "*.*.example.com"} {
		if _, err := parseMITMRules(bad); err == nil {
			t.Errorf("parseMITMRules(%q) accepted", bad)
		}
	}
	// 文件被手动改坏时按默认规则解密全部。
	if !compileMITMRules("not a rule!").decrypt("example.com") {
		t.Error("broken rules from the file don't fall back to the default")
	}
}

// 上游代理关掉「启用」后, 代理转发与下载都直连; 接管别的程序的系统代理时自动启用。
func TestUpstreamSwitch(t *testing.T) {
	fakeSystem(t, "127.0.0.1:7890")
	a := newTestApp(t)
	if err := a.cfg.update(func(c *Config) { c.UpstreamProxy, c.UpstreamEnabled = "http://127.0.0.1:7891", false }); err != nil {
		t.Fatal(err)
	}
	if a.upstream() != nil || a.cfg.get().upstream() != "" {
		t.Fatal("disabled upstream still used")
	}
	if code, _, b := postSettings(t, a, `{"upstream_enabled":true}`); code != 200 {
		t.Fatalf("enable: %d %s", code, b)
	}
	if u := a.upstream(); u == nil || u.Host != "127.0.0.1:7891" {
		t.Fatalf("enabled upstream = %v", u)
	}
	if _, _, b := postSettings(t, a, `{"upstream_enabled":false}`); a.upstream() != nil {
		t.Fatalf("disable: %s", b)
	}

	code, b := callWindow(t, a, http.MethodPost, "/api/capture", `{"on":true,"use_upstream":true}`)
	if code != 200 {
		t.Fatalf("take over: %d %s", code, b)
	}
	if c := a.cfg.get(); c.UpstreamProxy != "http://127.0.0.1:7890" || !c.UpstreamEnabled {
		t.Errorf("after taking over: %q enabled=%v", c.UpstreamProxy, c.UpstreamEnabled)
	}
}

// 启动时开启代理: 只在根证书已被信任、系统代理没被别的程序占用时开启, 否则说明原因。
func TestAutoCapture(t *testing.T) {
	t.Run("untrusted", func(t *testing.T) {
		ep := fakeSystem(t, "")
		a := newTestApp(t)
		a.autoCapture(false)
		if *ep != "" {
			t.Fatal("system proxy changed while the certificate is untrusted")
		}
		if v := a.stateView(); v.Capturing || v.AutoSkip == nil || v.AutoSkip.Reason != "untrusted" {
			t.Errorf("state = %+v", v.AutoSkip)
		}
	})
	t.Run("other program", func(t *testing.T) {
		ep := fakeSystem(t, "127.0.0.1:7890")
		a := newTestApp(t)
		a.autoCapture(true)
		if *ep != "127.0.0.1:7890" {
			t.Fatal("took over another program's proxy without asking")
		}
		v := a.stateView()
		if v.AutoSkip == nil || v.AutoSkip.Reason != "other" || v.AutoSkip.Detail != "127.0.0.1:7890" {
			t.Fatalf("state = %+v", v.AutoSkip)
		}
		// 用户自己开关过后不再显示。
		if code, b := callWindow(t, a, http.MethodPost, "/api/capture", `{"on":true,"use_upstream":true}`); code != 200 {
			t.Fatalf("capture: %d %s", code, b)
		}
		if v := a.stateView(); v.AutoSkip != nil {
			t.Errorf("note kept after turning on by hand: %+v", v.AutoSkip)
		}
	})
	t.Run("free", func(t *testing.T) {
		ep := fakeSystem(t, "")
		a := newTestApp(t)
		a.autoCapture(true)
		v := a.stateView()
		if *ep != a.addr || !v.Capturing || v.CaptureSince == 0 || v.AutoSkip != nil {
			t.Errorf("not turned on: %q %+v", *ep, v)
		}
	})
	t.Run("error", func(t *testing.T) {
		fakeSystem(t, "")
		prev := setProxy
		setProxy = func(string) error { return errors.New("denied") }
		t.Cleanup(func() { setProxy = prev })
		a := newTestApp(t)
		a.autoCapture(true)
		if v := a.stateView(); v.AutoSkip == nil || v.AutoSkip.Reason != "error" || v.AutoSkip.Detail != "denied" {
			t.Errorf("state = %+v", v.AutoSkip)
		}
	})
}

// 监听地址不是回环地址时, 界面与接口只回应本机; 局域网设备经代理绕回本程序的请求被拒绝。
func TestExposedListen(t *testing.T) {
	a := newTestApp(t)
	h := a.uiHandler()
	do := func(remote string) int {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8866/api/state", nil)
		req.RemoteAddr = remote
		req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("192.168.1.5"), Port: 8866}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := do("192.168.1.20:5000"); c != 200 {
		t.Errorf("loopback-only listen rejected a request: %d", c)
	}
	a.exposed = true
	for remote, want := range map[string]int{
		"127.0.0.1:5000":    200,
		"[::1]:5000":        200,
		"192.168.1.5:5000":  200, // 本机的程序连本机的局域网地址
		"192.168.1.20:5000": 403,
	} {
		if c := do(remote); c != want {
			t.Errorf("from %s: %d, want %d", remote, c, want)
		}
	}

	lan := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8866/api/quit", nil)
	lan.RemoteAddr = "192.168.1.20:5000"
	local := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8866/", nil)
	local.RemoteAddr = "127.0.0.1:5000"
	for _, c := range []struct {
		r      *http.Request
		target string
		want   bool
	}{
		{lan, "127.0.0.1:8866", true},
		{lan, "localhost:8866", true},
		{lan, "[::1]:8866", true},
		{lan, "0.0.0.0:8866", true},
		{lan, "127.0.0.1:8080", false}, // 不是本程序的端口
		{lan, "203.0.113.9:8866", false},
		{local, "127.0.0.1:8866", false}, // 本机来的请求本来就能直接访问
	} {
		if got := a.refuseProxy(c.r, c.target); got != c.want {
			t.Errorf("refuseProxy(%s → %s) = %v", c.r.RemoteAddr, c.target, got)
		}
	}
	a.exposed = false
	if a.refuseProxy(lan, "127.0.0.1:8866") {
		t.Error("refused while listening on loopback only")
	}
}

// Host 头只认本机地址加本程序端口。
func TestLocalHost(t *testing.T) {
	a := newTestApp(t)
	for host, want := range map[string]bool{
		"127.0.0.1:8866": true, "localhost:8866": true, "LOCALHOST:8866": true, "[::1]:8866": true,
		"127.0.0.1:8867": false, "evil.example:8866": false, "192.168.1.5:8866": false, "127.0.0.1": false,
	} {
		if got := a.localHost(host); got != want {
			t.Errorf("localHost(%q) = %v", host, got)
		}
	}
	a.addr = "192.168.1.5:8866" // 监听某个局域网地址时, 本机用这个地址访问
	if !a.localHost("192.168.1.5:8866") {
		t.Error("own address rejected")
	}
}

func TestFileBaseOptions(t *testing.T) {
	m := sdk.MediaInfo{Title: "一二三四五六七八九十"}
	if got := fileBase(m, 4, false); got != "一二三四" {
		t.Errorf("length 4: %q", got)
	}
	stamped := fileBase(m, 80, true)
	if !regexp.MustCompile(`^一二三四五六七八九十_\d{14}$`).MatchString(stamped) {
		t.Errorf("with time: %q", stamped)
	}
	// 加上时间后整个名字仍不超过 maxBaseBytes 字节。
	long := sdk.MediaInfo{Title: strings.Repeat("长", 200)}
	if got := fileBase(long, 80, false); got != strings.Repeat("长", 80) {
		t.Errorf("default length changed: %d runes", utf8.RuneCountInString(got))
	}
	if got := fileBase(long, 80, true); len(got) > maxBaseBytes || !strings.HasPrefix(got, "长") {
		t.Errorf("long name with time: %d bytes", len(got))
	}
	if got := fileBase(sdk.MediaInfo{Id: "abc"}, 80, true); !strings.HasPrefix(got, "abc_") {
		t.Errorf("id with time: %q", got)
	}
}

func TestProgressKind(t *testing.T) {
	if progressKind("45%") != progressKind("100%") || progressKind("1.5 MB") != progressKind("12.0 MB") {
		t.Error("numbers make progress look different")
	}
	if progressKind("100%") == progressKind("转码中") {
		t.Error("a new step looks like a percentage")
	}
}

// 443 端口上, 解密规则排除的网站原样转发; 拒绝的请求不转发。
func TestProxyHooks(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("origin"))
	}))
	defer origin.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(origin.URL, "https://"))
	prev := mitmPorts
	mitmPorts = map[string]bool{port: true}
	t.Cleanup(func() { mitmPorts = prev })

	a := newTestApp(t)
	decrypt, refuse := true, false
	p := newProxy(a.ca, func() []sdk.Plugin { return nil }, a.uiHandler(), func() *url.URL { return nil }, proxyHooks{
		decrypt: func(host string) bool { return decrypt && host == "127.0.0.1" },
		refuse:  func(*http.Request, string) bool { return refuse },
	})
	pool := x509.NewCertPool()
	pool.AddCert(origin.Certificate())
	pool.AddCert(a.ca.cert)
	p.Tr.TLSClientConfig = &tls.Config{RootCAs: pool}
	srv := httptest.NewServer(p)
	defer srv.Close()
	proxyURL, _ := url.Parse(srv.URL)
	issuer := func() (string, error) {
		c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{RootCAs: pool}}}
		resp, err := c.Get(origin.URL)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		return resp.TLS.PeerCertificates[0].Issuer.CommonName, nil
	}
	if is, err := issuer(); err != nil || is != caCommonName {
		t.Fatalf("site chosen by the rules was not decrypted: %q %v", is, err)
	}
	decrypt = false
	if is, err := issuer(); err != nil || is == caCommonName {
		t.Errorf("excluded site was decrypted: %q %v", is, err)
	}
	refuse = true
	if _, err := issuer(); err == nil {
		t.Error("refused CONNECT went through")
	}
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}).Get("http://127.0.0.1:1/")
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("refused request: %v %v", resp, err)
	}
}
