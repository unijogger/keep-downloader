package fetch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// 参考值来自 res-downloader 前端的 WASM 实现 (getDecryptionArray), 用 node 生成:
// 每个种子取完整 128 KiB 密钥流的前 16 字节与 SHA-256。
var wxKeystreamReference = []struct{ seed, head, sha string }{
	{"1", "e19ed5d2ca98af2da7a18d07cab39b52", "39d98f5b25cc52f0996f7ef9e1022156cb029901be6a11ebbdd7469c6ffd5839"},
	{"123456789", "9c87e6946a410182aee08a5a116f7cb9", "1f972db9d304b9c779a59f9830f1b03c98e247a4e1102d926996dd61b60d8e67"},
	{"4294967295", "2dcadb4a3bca7ffee2d5f6ea7e1766d2", "08f05e237b65b6091e4baabc7f6cb4508568372ee968c5075ed52df98a6515a4"},
	{"9007199254740993", "8d41a8453b2fbc42494b749b96a72579", "520917d54d3d8d27ec1fcd34479f0942376bbd4979039bf9315b22c9987149f1"},
	{"18446744073709551615", "7c38fd3a2e7cd8ad64081892c82430f3", "5afbffd76305e81467f97c6370fa07916e9b197611bf5c357a854eb92a6354a1"},
}

func TestWxKeystreamMatchesReference(t *testing.T) {
	for _, c := range wxKeystreamReference {
		seed, err := strconv.ParseUint(c.seed, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		ks := wxKeystream(seed, wxEncryptedPrefix)
		if got := hex.EncodeToString(ks[:16]); got != c.head {
			t.Errorf("seed %s: head %s, want %s", c.seed, got, c.head)
		}
		sum := sha256.Sum256(ks)
		if got := hex.EncodeToString(sum[:]); got != c.sha {
			t.Errorf("seed %s: sha256 %s, want %s", c.seed, got, c.sha)
		}
	}
}

func TestDecryptWxVideoRoundTrip(t *testing.T) {
	for _, size := range []int{100, wxEncryptedPrefix, wxEncryptedPrefix + 5000} {
		plain := bytes.Repeat([]byte("keep-downloader "), size/16+1)[:size]
		key := wxKeystream(123456789, wxEncryptedPrefix)
		enc := append([]byte(nil), plain...)
		for i := 0; i < len(enc) && i < len(key); i++ {
			enc[i] ^= key[i]
		}
		p := filepath.Join(t.TempDir(), "v.mp4")
		if err := os.WriteFile(p, enc, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := DecryptWxVideo(p, "123456789"); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(p)
		if !bytes.Equal(got, plain) {
			t.Errorf("size %d: decrypted content differs", size)
		}
	}
}

func TestDecryptWxVideoRejectsBadKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "v.mp4")
	_ = os.WriteFile(p, []byte("x"), 0o644)
	if err := DecryptWxVideo(p, "not-a-number"); err == nil {
		t.Error("expected error for non-numeric key")
	}
}
