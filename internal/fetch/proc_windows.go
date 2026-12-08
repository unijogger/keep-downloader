package fetch

import (
	"os/exec"
	"syscall"
)

// hideWindow 不让子进程 (yt-dlp、ffmpeg) 在 Windows 上弹出控制台窗口。
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
