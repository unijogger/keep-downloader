package fetch

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// wxEncryptedPrefix 是视频号加密视频被加密的开头长度: 只有前 128 KiB 与密钥流异或过。
const wxEncryptedPrefix = 131072

// DecryptWxVideo 原地解密视频号加密视频。decodeKey 是页面给出的十进制解密参数;
// 文件开头 128 KiB (文件更短时为整个文件) 与 wxKeystream(decodeKey) 逐字节异或。
func DecryptWxVideo(path, decodeKey string) error {
	seed, err := strconv.ParseUint(strings.TrimSpace(decodeKey), 10, 64)
	if err != nil {
		return fmt.Errorf(lang.T("解密参数无效: %w", "invalid decryption parameters: %w"), err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	head := make([]byte, wxEncryptedPrefix)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return err
	}
	key := wxKeystream(seed, wxEncryptedPrefix)
	for i := 0; i < n; i++ {
		head[i] ^= key[i]
	}
	if _, err := f.WriteAt(head[:n], 0); err != nil {
		return err
	}
	return nil
}
