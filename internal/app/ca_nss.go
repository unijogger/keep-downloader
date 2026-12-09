package app

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os/exec"
	"strings"
)

// nssTrusted 判断 NSS 证书库 db (如 sql:/home/user/.pki/nssdb) 是否收录了 cert, 并信任它签发网站证书。
// certutil 是 NSS 的命令行工具。certutil 跑不起来、证书库不存在、没有这张证书都返回假。
//
// Linux 上 installCA 把根证书导入 Chrome 与 Chromium 使用的 NSS 证书库; Go 的 x509 只读系统证书库
// (/etc/ssl/certs 等), 看不到 NSS 里的证书, 所以要用 certutil 另外查一次。
func nssTrusted(certutil, db string, cert *x509.Certificate) bool {
	// 先看信任标记: 列表每行是「名称  SSL,邮件,代码签名」, SSL 一栏有 C 表示信任它签发网站证书。
	out, err := exec.Command(certutil, "-L", "-d", db).Output()
	if err != nil {
		return false
	}
	trusted := false
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		i := strings.LastIndexAny(line, " \t")
		if i < 0 || strings.TrimSpace(line[:i]) != caCommonName {
			continue
		}
		ssl, _, _ := strings.Cut(line[i+1:], ",")
		trusted = strings.Contains(ssl, "C")
	}
	if !trusted {
		return false
	}
	// 再核对是不是这一张: 删掉数据目录后会生成新的根证书, 同名的旧证书可能还在证书库里。
	out, err = exec.Command(certutil, "-L", "-d", db, "-n", caCommonName, "-a").Output()
	if err != nil {
		return false
	}
	for rest := out; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return false
		}
		if block.Type == "CERTIFICATE" && bytes.Equal(block.Bytes, cert.Raw) {
			return true
		}
	}
}
