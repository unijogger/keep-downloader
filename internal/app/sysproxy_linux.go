package app

import (
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// Linux 只支持 GNOME 及沿用其设置的桌面 (gsettings)。其它桌面环境返回 errUnsupported,
// 界面请用户手动把系统代理设为本程序的地址。

type sysProxyState struct {
	Mode      string `json:"mode"`
	HTTPHost  string `json:"http_host"`
	HTTPPort  int    `json:"http_port"`
	HTTPSHost string `json:"https_host"`
	HTTPSPort int    `json:"https_port"`
}

func gsettings(args ...string) (string, error) {
	if _, err := exec.LookPath("gsettings"); err != nil {
		return "", errUnsupported
	}
	out, err := exec.Command("gsettings", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gsettings: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.Trim(strings.TrimSpace(string(out)), "'"), nil
}

func readSystemProxy() (sysProxyState, error) {
	var st sysProxyState
	var err error
	if st.Mode, err = gsettings("get", "org.gnome.system.proxy", "mode"); err != nil {
		return st, err
	}
	st.HTTPHost, _ = gsettings("get", "org.gnome.system.proxy.http", "host")
	st.HTTPSHost, _ = gsettings("get", "org.gnome.system.proxy.https", "host")
	p, _ := gsettings("get", "org.gnome.system.proxy.http", "port")
	st.HTTPPort, _ = strconv.Atoi(p)
	p, _ = gsettings("get", "org.gnome.system.proxy.https", "port")
	st.HTTPSPort, _ = strconv.Atoi(p)
	return st, nil
}

func (s sysProxyState) endpoint() string {
	if s.Mode != "manual" {
		return ""
	}
	if s.HTTPSHost != "" && s.HTTPSPort > 0 {
		return net.JoinHostPort(s.HTTPSHost, strconv.Itoa(s.HTTPSPort))
	}
	if s.HTTPHost != "" && s.HTTPPort > 0 {
		return net.JoinHostPort(s.HTTPHost, strconv.Itoa(s.HTTPPort))
	}
	return ""
}

func applyGnome(s sysProxyState) error {
	steps := [][]string{
		{"set", "org.gnome.system.proxy.http", "host", s.HTTPHost},
		{"set", "org.gnome.system.proxy.http", "port", strconv.Itoa(s.HTTPPort)},
		{"set", "org.gnome.system.proxy.https", "host", s.HTTPSHost},
		{"set", "org.gnome.system.proxy.https", "port", strconv.Itoa(s.HTTPSPort)},
		{"set", "org.gnome.system.proxy", "mode", s.Mode},
	}
	for _, args := range steps {
		if _, err := gsettings(args...); err != nil {
			return err
		}
	}
	return nil
}

func setSystemProxy(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	p, _ := strconv.Atoi(port)
	return applyGnome(sysProxyState{Mode: "manual", HTTPHost: host, HTTPPort: p, HTTPSHost: host, HTTPSPort: p})
}

func restoreSystemProxy(s sysProxyState) error {
	if s.Mode == "" {
		s.Mode = "none"
	}
	return applyGnome(s)
}

// nssDB 是当前用户的 NSS 证书库, Chrome 与 Chromium 用它。
func nssDB() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pki", "nssdb"), nil
}

// Linux 上「根证书已被信任」指 NSS 证书库信任它, 或系统证书库信任它 (用户自己导入的)。
// 没有 certutil 时只看系统证书库。Firefox 等用自己证书库的程序不在判断之内。
func init() {
	platformTrusted = func(cert *x509.Certificate) bool {
		certutil, err := exec.LookPath("certutil")
		if err != nil {
			return false
		}
		dir, err := nssDB()
		if err != nil {
			return false
		}
		return nssTrusted(certutil, "sql:"+dir, cert)
	}
}

// installCA 把根证书导入当前用户的 NSS 证书库 (Chrome / Chromium 使用)。Firefox 与系统
// 证书库各有自己的导入方式, 返回的说明请用户手动导入。
func installCA(certPath string) (string, error) {
	manual := lang.T("Firefox 与系统证书库需要手动导入 ca.crt", "Import ca.crt into Firefox and the system certificate store by hand")
	if _, err := exec.LookPath("certutil"); err != nil {
		return "", fmt.Errorf(lang.T("没有找到 certutil (libnss3-tools), 请手动导入 %s: %w", "certutil (libnss3-tools) not found; import %s by hand: %w"), certPath, errUnsupported)
	}
	dir, err := nssDB()
	if err != nil {
		return "", err
	}
	db := "sql:" + dir
	if _, err := os.Stat(filepath.Join(dir, "cert9.db")); err != nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		if out, err := exec.Command("certutil", "-N", "--empty-password", "-d", db).CombinedOutput(); err != nil {
			return "", fmt.Errorf("certutil -N: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}
	out, err := exec.Command("certutil", "-A", "-d", db, "-t", "C,,", "-n", caCommonName, "-i", certPath).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("certutil -A: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return manual, nil
}

func openBrowser(url string) error {
	return exec.Command("xdg-open", url).Start()
}

// revealPath 打开 p 所在的文件夹。
func revealPath(p string) error {
	return exec.Command("xdg-open", filepath.Dir(p)).Start()
}
