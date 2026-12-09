package fetch

// 外部程序 yt-dlp、ffmpeg、deno 的查找。发布文件把它们放在可执行文件旁边 (Env.ToolDirs),
// 用户也可以换成自己的。查找顺序:
//
//  1. 设置里指定的路径 (只有 ffmpeg 有这项设置);
//  2. 数据目录的 bin/: 用户自己放进去的, 以及由程序维护、每天检查更新的 yt-dlp;
//  3. 随程序分发的目录;
//  4. 系统的 PATH。
//
// yt-dlp 不在随程序分发的目录里直接运行: 第一次用到时复制进数据目录的 bin/, 之后在那里自我更新。
// 程序所在的目录可能不可写, 插件的安装目录还会在更新插件时被宿主整个换掉。

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ExecutableDir 返回当前程序所在的目录 (已解析符号链接), 取不到时返回空串。
func ExecutableDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return filepath.Dir(exe)
}

// managedTool 返回数据目录 bin/ 下的 name, 没有时返回空串。
func managedTool(name string) string {
	dir, err := binDir()
	if err != nil {
		return ""
	}
	if p := filepath.Join(dir, exeName(name)); isFile(p) {
		return p
	}
	return ""
}

// bundledTool 返回随程序分发的 name, 没有时返回空串。
func bundledTool(name string) string {
	for _, dir := range current().ToolDirs {
		if dir == "" {
			continue
		}
		if p := filepath.Join(dir, exeName(name)); isFile(p) {
			clearQuarantine(p)
			return p
		}
	}
	return ""
}

// ffmpegPath 返回交给 yt-dlp 的 ffmpeg, 按本文件开头的顺序查找; 都没有时返回空串。
func ffmpegPath() string {
	if f := current().FFmpegPath; f != nil {
		if p := strings.TrimSpace(f()); p != "" {
			return p
		}
	}
	if p := managedTool("ffmpeg"); p != "" {
		return p
	}
	if p := bundledTool("ffmpeg"); p != "" {
		return p
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

// denoPath 返回交给 yt-dlp 的 deno; 空表示让 yt-dlp 自己在 PATH 上找。
func denoPath() string {
	if p := managedTool("deno"); p != "" {
		return p
	}
	return bundledTool("deno")
}

// copyExecutable 把 src 复制为可执行文件 dst: 先写临时文件再改名, 不留下写了一半的文件。
// 复制出的文件不带 macOS 的隔离属性。
func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".copy"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}
