package app

import (
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

// Linux 上 installCA 只把根证书导入 ~/.pki/nssdb; 导入之后 trusted 应为真, 「开启代理」才不会被拦住。
func TestLinuxTrustAfterNSSImport(t *testing.T) {
	a := newTestApp(t)
	if a.ca.systemTrusted() {
		t.Fatal("fresh CA trusted by the system verifier")
	}
	pemFile := filepath.Join(t.TempDir(), "ca.pem")
	_ = os.WriteFile(pemFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.ca.cert.Raw}), 0o644)
	certutil := fakeCertutil(t, nssHeader+caCommonName+"   C,,\n", pemFile)
	// 假 certutil 是 shell 脚本, 要靠 PATH 找到 cat: 放在系统 PATH 前面, 不能只留它一个目录。
	t.Setenv("PATH", filepath.Dir(certutil)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	if !a.ca.trusted() {
		t.Fatal("not trusted after importing into NSS")
	}
	if a.ca.systemTrusted() {
		t.Error("the system verifier sees the NSS database")
	}
	// 没有 certutil 时退回系统的证书校验。
	t.Setenv("PATH", t.TempDir())
	if a.ca.trusted() {
		t.Error("trusted without certutil and without the system store")
	}
}
