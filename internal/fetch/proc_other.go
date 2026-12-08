//go:build !windows

package fetch

import "os/exec"

// hideWindow 在 Windows 以外的系统上不需要做什么。
func hideWindow(cmd *exec.Cmd) {}
