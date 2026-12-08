package app

import (
	"log"
	"os"
	"path/filepath"
)

// installRootCA 把根证书交给系统信任; 测试里换掉它, 免得改动这台电脑的证书库。
var installRootCA = installCA

// certAskedFile 记着第一次启动时已经自动安装过根证书, 在数据目录里。
const certAskedFile = "cert-install-asked"

// installCert 把根证书交给系统信任, 系统会弹出确认窗口。已经被信任时什么也不做。
func (a *App) installCert() (string, error) {
	a.certMu.Lock()
	defer a.certMu.Unlock()
	if a.ca.trusted() {
		a.refreshTrust()
		return "", nil
	}
	note, err := installRootCA(a.ca.certPath)
	a.refreshTrust()
	return note, err
}

// InstallCertOnFirstRun 在第一次打开窗口时安装根证书, 用户不用在界面里另外操作。
// 只自动安装一次: 用户在系统窗口里取消后, 不会每次启动都再弹出; 之后点「开启代理」时会再装。
func (a *App) InstallCertOnFirstRun() {
	marker := filepath.Join(a.dataDir, certAskedFile)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		log.Printf("record certificate install: %v", err)
	}
	if _, err := a.installCert(); err != nil {
		log.Printf("install root certificate: %v", err)
	}
}
