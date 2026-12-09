package app

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// caCommonName 是根证书的名称, 在系统的证书管理界面里按它找到这张证书。
const caCommonName = "keep-downloader Local CA"

// authority 是本机生成的根证书。私钥只存在数据目录里, 不随程序分发, 每台机器各不相同。
type authority struct {
	cert     *x509.Certificate
	tlsCert  tls.Certificate
	certPath string
}

// loadOrCreateCA 读取 dir 下的 ca.crt 与 ca.key; 不存在时生成一对新的。
func loadOrCreateCA(dir string) (*authority, error) {
	certPath, keyPath := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key")
	certPEM, err1 := os.ReadFile(certPath)
	keyPEM, err2 := os.ReadFile(keyPath)
	if err1 != nil || err2 != nil {
		if !errors.Is(err1, os.ErrNotExist) && err1 != nil {
			return nil, err1
		}
		if !errors.Is(err2, os.ErrNotExist) && err2 != nil {
			return nil, err2
		}
		var err error
		certPEM, keyPEM, err = generateCA(time.Now())
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
			return nil, err
		}
		if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
			return nil, err
		}
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("读取根证书: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	pair.Leaf = leaf
	return &authority{cert: leaf, tlsCert: pair, certPath: certPath}, nil
}

func generateCA(now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, nil, err
	}
	ski := sha1.Sum(pub)
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: caCommonName, Organization: []string{"keep-downloader"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		SubjectKeyId:          ski[:],
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}

// platformTrusted 是系统证书校验之外的信任判断, 没有时为 nil。Linux 上查 NSS 证书库
// (sysproxy_linux.go), 因为 installCA 把根证书装在那里, 而系统的证书校验看不到它。
var platformTrusted func(cert *x509.Certificate) bool

// trusted 判断系统是否信任这张根证书: 用它签一张测试用的网站证书, 交给系统的证书校验,
// 与浏览器打开 HTTPS 网站时的判断方式相同。Linux 上另外认 NSS 证书库里的信任 (platformTrusted)。
func (a *authority) trusted() bool {
	if platformTrusted != nil && platformTrusted(a.cert) {
		return true
	}
	return a.systemTrusted()
}

// systemTrusted 用系统的证书校验判断: macOS 是钥匙串, Windows 是证书存储, Linux 是 /etc/ssl/certs 等。
func (a *authority) systemTrusted() bool {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return false
	}
	const host = "trust-check.keep-downloader.invalid"
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.tlsCert.PrivateKey)
	if err != nil {
		return false
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return false
	}
	_, err = leaf.Verify(x509.VerifyOptions{DNSName: host})
	return err == nil
}
