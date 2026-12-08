package app

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// macOS 的系统代理按网络服务 (Wi-Fi、以太网……) 分别设置, 用 networksetup 读写。
// 写入需要管理员授权时, 改用系统的授权窗口执行, 本程序不接触密码。

type proxyEntry struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    int    `json:"port"`
}

type serviceProxy struct {
	Name       string     `json:"name"`
	Web        proxyEntry `json:"web"`
	Secure     proxyEntry `json:"secure"`
	PACEnabled bool       `json:"pac_enabled"`
}

type sysProxyState struct {
	Services []serviceProxy `json:"services"`
}

func networksetup(args ...string) (string, error) {
	out, err := exec.Command("networksetup", args...).CombinedOutput()
	return string(out), err
}

func networkServices() ([]string, error) {
	out, err := networksetup("-listallnetworkservices")
	if err != nil {
		return nil, fmt.Errorf("networksetup: %v: %s", err, strings.TrimSpace(out))
	}
	var names []string
	for i, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		// 第一行是说明文字; 带 * 的是停用的服务。
		if i == 0 || line == "" || strings.HasPrefix(line, "*") {
			continue
		}
		names = append(names, line)
	}
	return names, nil
}

func parseEntry(out string) proxyEntry {
	var e proxyEntry
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Enabled":
			e.Enabled = v == "Yes"
		case "Server":
			e.Server = v
		case "Port":
			e.Port, _ = strconv.Atoi(v)
		}
	}
	return e
}

func readSystemProxy() (sysProxyState, error) {
	names, err := networkServices()
	if err != nil {
		return sysProxyState{}, err
	}
	var st sysProxyState
	for _, name := range names {
		web, err1 := networksetup("-getwebproxy", name)
		secure, err2 := networksetup("-getsecurewebproxy", name)
		pac, err3 := networksetup("-getautoproxyurl", name)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		st.Services = append(st.Services, serviceProxy{
			Name:       name,
			Web:        parseEntry(web),
			Secure:     parseEntry(secure),
			PACEnabled: parseEntry(pac).Enabled,
		})
	}
	return st, nil
}

func (s sysProxyState) endpoint() string {
	for _, svc := range s.Services {
		for _, e := range []proxyEntry{svc.Secure, svc.Web} {
			if e.Enabled && e.Server != "" && e.Port > 0 {
				return net.JoinHostPort(e.Server, strconv.Itoa(e.Port))
			}
		}
	}
	return ""
}

func setSystemProxy(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	names, err := networkServices()
	if err != nil {
		return err
	}
	var cmds [][]string
	for _, name := range names {
		cmds = append(cmds,
			[]string{"-setwebproxy", name, host, port},
			[]string{"-setsecurewebproxy", name, host, port},
			[]string{"-setautoproxystate", name, "off"},
		)
	}
	return runNetworksetup(cmds)
}

func restoreSystemProxy(s sysProxyState) error {
	var cmds [][]string
	for _, svc := range s.Services {
		for _, p := range []struct {
			set, state string
			e          proxyEntry
		}{{"-setwebproxy", "-setwebproxystate", svc.Web}, {"-setsecurewebproxy", "-setsecurewebproxystate", svc.Secure}} {
			if p.e.Server != "" && p.e.Port > 0 {
				cmds = append(cmds, []string{p.set, svc.Name, p.e.Server, strconv.Itoa(p.e.Port)})
			}
			if !p.e.Enabled {
				cmds = append(cmds, []string{p.state, svc.Name, "off"})
			}
		}
		if svc.PACEnabled {
			cmds = append(cmds, []string{"-setautoproxystate", svc.Name, "on"})
		}
	}
	return runNetworksetup(cmds)
}

// runNetworksetup 依次执行; 有命令失败 (通常是需要管理员授权) 时, 经系统授权窗口整批重来一次。
func runNetworksetup(cmds [][]string) error {
	failed := false
	for _, c := range cmds {
		if _, err := networksetup(c...); err != nil {
			failed = true
			break
		}
	}
	if !failed {
		return nil
	}
	var script []string
	for _, c := range cmds {
		parts := []string{"/usr/sbin/networksetup"}
		for _, a := range c {
			parts = append(parts, shellQuote(a))
		}
		script = append(script, strings.Join(parts, " "))
	}
	return runAsAdmin(strings.Join(script, " && "))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func runAsAdmin(shell string) error {
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(shell)
	// 不写 with prompt 时, 授权窗口只说「osascript 想要进行更改」, 看不出是谁要改什么。
	prompt := lang.T("Keep Downloader 要更改系统代理设置。", "Keep Downloader wants to change the system proxy settings.")
	out, err := exec.Command("osascript", "-e", `do shell script "`+esc+`" with prompt "`+prompt+`" with administrator privileges`).CombinedOutput()
	if err != nil {
		return fmt.Errorf(lang.T("设置系统代理需要管理员授权: %s", "Changing the system proxy needs administrator approval: %s"), strings.TrimSpace(string(out)))
	}
	return nil
}

// installCA 把根证书加入当前用户的钥匙串并设为信任, 系统会弹窗请用户输入登录密码。
func installCA(certPath string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	keychain := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	out, err := exec.Command("security", "add-trusted-cert", "-r", "trustRoot", "-k", keychain, certPath).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf(lang.T("security add-trusted-cert 失败 (%v): %s", "security add-trusted-cert failed (%v): %s"), err, strings.TrimSpace(string(out)))
	}
	return "", nil
}

func openBrowser(url string) error {
	return exec.Command("open", url).Start()
}

// revealPath 在访达里显示 p。
func revealPath(p string) error {
	return exec.Command("open", "-R", p).Start()
}
