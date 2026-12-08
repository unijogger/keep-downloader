package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// 每个系统各自实现以下函数 (sysproxy_<系统>.go):
//
//	readSystemProxy() (sysProxyState, error)  读取当前的系统代理设置
//	(sysProxyState) endpoint() string         系统代理指向的 host:port, 没开代理时为空串
//	setSystemProxy(addr string) error          把系统代理指向 addr
//	restoreSystemProxy(sysProxyState) error    恢复成 readSystemProxy 读到的样子
//	installCA(certPath string) (string, error) 把根证书加入系统信任, 返回给用户看的补充说明
//	openBrowser(url string) error
//	revealPath(p string) error                 在文件管理器里显示 p

// errUnsupported 表示当前系统没法自动设置, 界面改为提示用户手动操作。
var errUnsupported error = unsupported{}

type unsupported struct{}

func (unsupported) Error() string {
	return lang.T("当前系统不支持自动设置", "not supported on this system")
}

// OtherProxyError 表示系统代理正指向别的程序。界面请用户决定: 取消, 或者接管系统代理、
// 并把原来的代理设为上游代理, 让流量继续经由它。
type OtherProxyError struct{ Endpoint string }

func (e *OtherProxyError) Error() string {
	return fmt.Sprintf(lang.T("系统代理正指向 %s", "The system proxy points to %s"), e.Endpoint)
}

// proxyBackup 是开启代理前的系统代理设置, 存在数据目录里; 程序异常退出后, 下次启动据此恢复。
type proxyBackup struct {
	Addr  string        `json:"addr"`  // 代理开启时系统代理指向的地址, 即本程序
	State sysProxyState `json:"state"` // 开启代理前的设置
}

// 系统代理的读写经由这几个变量, 测试里换成假的, 不碰真实的系统设置。
var (
	readProxy    = readSystemProxy
	setProxy     = setSystemProxy
	restoreProxy = restoreSystemProxy
)

type sysProxy struct {
	addr       string // 本程序的代理地址, 如 127.0.0.1:8866
	backupPath string
}

func newSysProxy(dataDir, addr string) *sysProxy {
	return &sysProxy{addr: addr, backupPath: filepath.Join(dataDir, "proxy-backup.json")}
}

// capturing 判断系统代理当前是否指向本程序。
func (p *sysProxy) capturing() bool {
	st, err := readProxy()
	return err == nil && sameEndpoint(st.endpoint(), p.addr)
}

// enable 把系统代理指向本程序。系统代理正指向别的程序且 force 为假时, 返回 *OtherProxyError。
func (p *sysProxy) enable(force bool) error {
	st, err := readProxy()
	if err != nil {
		return err
	}
	cur := st.endpoint()
	if sameEndpoint(cur, p.addr) {
		return nil
	}
	if cur != "" && !force {
		return &OtherProxyError{Endpoint: cur}
	}
	b, err := json.Marshal(proxyBackup{Addr: p.addr, State: st})
	if err != nil {
		return err
	}
	if err := os.WriteFile(p.backupPath, b, 0o600); err != nil {
		return err
	}
	if err := setProxy(p.addr); err != nil {
		_ = os.Remove(p.backupPath)
		return err
	}
	return nil
}

// disable 恢复开启代理前的系统代理。系统代理已经被别的程序改过时不动它。
func (p *sysProxy) disable() error {
	b, err := os.ReadFile(p.backupPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var bk proxyBackup
	if err := json.Unmarshal(b, &bk); err != nil {
		_ = os.Remove(p.backupPath)
		return err
	}
	cur, err := readProxy()
	if err != nil {
		return err
	}
	if sameEndpoint(cur.endpoint(), bk.Addr) {
		if err := restoreProxy(bk.State); err != nil {
			return err
		}
	}
	return os.Remove(p.backupPath)
}

// sameEndpoint 比较两个 host:port, 把 localhost 与 127.0.0.1 视为同一个地址。
func sameEndpoint(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	norm := func(s string) string {
		s = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "http://"), "https://")
		host, port, err := net.SplitHostPort(s)
		if err != nil {
			return s
		}
		if host == "localhost" || host == "::1" {
			host = "127.0.0.1"
		}
		return host + ":" + port
	}
	return norm(a) == norm(b)
}
