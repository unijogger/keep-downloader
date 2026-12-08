package fetch

import (
	"errors"

	"golang.org/x/sys/unix"
)

// clearQuarantine 去掉随程序分发的程序上的 com.apple.quarantine 属性。
//
// 从下载的 dmg 拷出应用、或用访达解压下载来的压缩包时, 系统给其中每个文件都打上这个属性。用户放行的只是
// keep-downloader 本身; 它再启动带这个属性的附带程序时, 系统会逐个检查, 没有公证的会被拦下。
// 这里只处理随程序分发的文件, 用户自己指定的程序不动。
func clearQuarantine(path string) {
	err := unix.Removexattr(path, "com.apple.quarantine")
	if err != nil && !errors.Is(err, unix.ENOATTR) {
		logf("clear quarantine on %s: %v", path, err)
	}
}
