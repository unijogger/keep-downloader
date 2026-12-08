package app

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// Windows 的系统代理在当前用户的 Internet Settings 里。设了自动配置脚本 (PAC) 时它优先于
// 手动代理, 所以代理开启期间先去掉, 关闭代理时放回。
const inetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// 本机与局域网地址不经过代理。
const proxyBypass = "localhost;127.*;10.*;192.168.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;<local>"

type sysProxyState struct {
	Enable   uint32 `json:"enable"`
	Server   string `json:"server"`
	Override string `json:"override"`
	PAC      string `json:"pac"`
}

func readSystemProxy() (sysProxyState, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return sysProxyState{}, err
	}
	defer k.Close()
	var st sysProxyState
	if v, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		st.Enable = uint32(v)
	}
	st.Server, _, _ = k.GetStringValue("ProxyServer")
	st.Override, _, _ = k.GetStringValue("ProxyOverride")
	st.PAC, _, _ = k.GetStringValue("AutoConfigURL")
	return st, nil
}

func (s sysProxyState) endpoint() string {
	if s.Enable == 0 || s.Server == "" {
		return ""
	}
	// 形如 host:port, 或按协议分开写的 http=host:port;https=host:port。
	if !strings.Contains(s.Server, "=") {
		return s.Server
	}
	var http string
	for _, part := range strings.Split(s.Server, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.ToLower(k) {
		case "https":
			return v
		case "http":
			http = v
		}
	}
	return http
}

func setSystemProxy(addr string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue("ProxyServer", addr); err != nil {
		return err
	}
	if err := k.SetStringValue("ProxyOverride", proxyBypass); err != nil {
		return err
	}
	if err := deleteValue(k, "AutoConfigURL"); err != nil {
		return err
	}
	if err := k.SetDWordValue("ProxyEnable", 1); err != nil {
		return err
	}
	refreshInternetSettings()
	return nil
}

func restoreSystemProxy(s sysProxyState) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for name, v := range map[string]string{"ProxyServer": s.Server, "ProxyOverride": s.Override, "AutoConfigURL": s.PAC} {
		if v == "" {
			err = deleteValue(k, name)
		} else {
			err = k.SetStringValue(name, v)
		}
		if err != nil {
			return err
		}
	}
	if err := k.SetDWordValue("ProxyEnable", s.Enable); err != nil {
		return err
	}
	refreshInternetSettings()
	return nil
}

func deleteValue(k registry.Key, name string) error {
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// refreshInternetSettings 通知正在运行的程序重新读取代理设置。
func refreshInternetSettings() {
	proc := syscall.NewLazyDLL("wininet.dll").NewProc("InternetSetOptionW")
	const optionSettingsChanged, optionRefresh = 39, 37
	_, _, _ = proc.Call(0, optionSettingsChanged, 0, 0)
	_, _, _ = proc.Call(0, optionRefresh, 0, 0)
}

// installCA 把根证书加入当前用户的「受信任的根证书颁发机构」, 系统会弹窗请用户确认。
func installCA(certPath string) (string, error) {
	out, err := exec.Command("certutil", "-user", "-addstore", "Root", certPath).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf(lang.T("certutil 失败 (%v), 可能是在确认窗口里选了「否」: %s", "certutil failed (%v); No may have been chosen in the confirmation dialog: %s"), err, strings.TrimSpace(string(out)))
	}
	return "", nil
}

func openBrowser(url string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// revealPath 在文件管理器里显示 p。
func revealPath(p string) error {
	return exec.Command("explorer", "/select,", p).Start()
}
