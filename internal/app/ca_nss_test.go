//go:build !windows

package app

import (
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

// fakeCertutil 写一个假的 certutil: -L 列出 listing, -L -n 名称 -a 输出 pemFile 的内容。
func fakeCertutil(t *testing.T, listing, pemFile string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "listing"), []byte(listing), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$*" in
  *" -a") [ -f "` + pemFile + `" ] && exec cat "` + pemFile + `"; exit 255 ;;
  "-L -d "*) [ -s "${0%/*}/listing" ] || exit 255; exec cat "${0%/*}/listing" ;;
esac
exit 1
`
	p := filepath.Join(dir, "certutil")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const nssHeader = "\nCertificate Nickname                                         Trust Attributes\n" +
	"                                                             SSL,S/MIME,JAR/XPI\n\n"

// Linux 上根证书装在 NSS 证书库里, 系统的证书校验看不到; 要在 NSS 里找到同一张证书, 并且信任它签发网站证书。
func TestNSSTrusted(t *testing.T) {
	a := newTestApp(t)
	ours := filepath.Join(t.TempDir(), "ours.pem")
	_ = os.WriteFile(ours, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.ca.cert.Raw}), 0o644)
	other, err := loadOrCreateCA(t.TempDir()) // 删掉数据目录后重新生成的根证书, 名称相同
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(t.TempDir(), "old.pem")
	_ = os.WriteFile(old, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.cert.Raw}), 0o644)
	both := filepath.Join(t.TempDir(), "both.pem")
	ob, _ := os.ReadFile(old)
	nb, _ := os.ReadFile(ours)
	_ = os.WriteFile(both, append(ob, nb...), 0o644)

	trustedLine := nssHeader + "Some Other CA                                                CT,C,C\n" + caCommonName + "                                     C,,\n"
	for _, c := range []struct {
		name, listing, pem string
		want               bool
	}{
		{"imported and trusted", trustedLine, ours, true},
		{"same name listed twice", trustedLine, both, true},
		{"only an older certificate", trustedLine, old, false},
		{"valid CA but not trusted", nssHeader + caCommonName + "  c,,\n", ours, false},
		{"not imported", nssHeader + "Some Other CA   CT,C,C\n", ours, false},
		{"no database", "", ours, false},
	} {
		certutil := fakeCertutil(t, c.listing, c.pem)
		if got := nssTrusted(certutil, "sql:/nowhere", a.ca.cert); got != c.want {
			t.Errorf("%s: nssTrusted = %v, want %v", c.name, got, c.want)
		}
	}
	if nssTrusted(filepath.Join(t.TempDir(), "missing-certutil"), "sql:/nowhere", a.ca.cert) {
		t.Error("trusted without certutil")
	}
	// 系统的证书校验本身看不到 NSS 证书库: 只导入 NSS 时它仍为假。
	if a.ca.systemTrusted() {
		t.Error("fresh CA trusted by the system verifier")
	}
}
